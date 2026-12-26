package desktopwire

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

const (
	PreviewAck         byte = 0
	PreviewConnections      = 4
	PreviewInFlight         = 2
	previewAckTimeout       = 5 * time.Second
)

// DesktopPreview 是采集端或转发端可用的小图发送能力。
type DesktopPreview interface {
	TakeSendCredits(ctx context.Context) (delta int, connected bool, err error)
	ForwardPreview(data []byte)
}

// PreviewMessageConn 是已加入桌面的独立消息连接。
type PreviewMessageConn interface {
	ReadMessage(ctx context.Context) ([]byte, error)
	WriteMessageRaw(ctx context.Context, data []byte) error
}

// RunLane 在一条小图连接上收发，返回本次扣过额度的小图总数。
func (p *PreviewSender) RunLane(ctx context.Context, conn PreviewMessageConn) uint64 {
	ctx, cancel := context.WithCancel(ctx)
	queue := make(chan []byte, PreviewInFlight)
	lane := p.NewConnection(ctx, func(data []byte) bool {
		select {
		case queue <- data:
			return true
		default:
			return false
		}
	})
	var tasks sync.WaitGroup
	defer func() { cancel(); tasks.Wait() }()
	tasks.Go(func() {
		defer cancel()
		for {
			data, err := conn.ReadMessage(ctx)
			if err != nil || len(data) != 1 || data[0] != PreviewAck {
				return
			}
			lane.Acknowledge()
		}
	})
	tasks.Go(func() {
		defer cancel()
		for {
			select {
			case data := <-queue:
				if conn.WriteMessageRaw(ctx, data) != nil {
					return
				}
			case <-ctx.Done():
				return
			}
		}
	})
	_ = lane.Run()
	return lane.queued
}

// IsPreviewPayload 是一张可交付的小图吗？
func IsPreviewPayload(data []byte) bool { return len(data) > 0 && len(data) <= MaxPreviewPayload }

// PreviewInbox 合并同一次桌面的各条小图连接，队列满时放弃已到达的小图。
type PreviewInbox struct {
	ctx           context.Context
	inbound       chan []byte
	receivedBytes *atomic.Uint64
}

func NewPreviewInbox(ctx context.Context, receivedBytes *atomic.Uint64) *PreviewInbox {
	return &PreviewInbox{ctx: ctx, inbound: make(chan []byte, PreviewInFlight*PreviewConnections), receivedBytes: receivedBytes}
}

// AcceptPreview 交付一张小图；即使本机来不及显示，也要确认已经收到了吗？
func (p *PreviewInbox) AcceptPreview(data []byte) bool {
	if !IsPreviewPayload(data) {
		return false
	}
	if p.receivedBytes != nil {
		p.receivedBytes.Add(uint64(len(data)))
	}
	select {
	case p.inbound <- data:
	default:
	}
	return true
}

func (p *PreviewInbox) Receive(ctx context.Context) ([]byte, error) {
	select {
	case data := <-p.inbound:
		return data, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.ctx.Done():
		return nil, p.ctx.Err()
	}
}

// PreviewSender 保存一次桌面的并发小图连接和 envd 尚未取走的额度变化。
type PreviewSender struct {
	ctx             context.Context
	tasks           sync.WaitGroup
	mu              sync.Mutex
	connections     []*PreviewConnection
	wake            chan struct{}
	creditDelta     int
	creditsDirty    bool
	restrictCredits bool
	remoteCredits   int
	remoteConnected bool
	pipeCredits     int
}

// PreviewConnection 保存一条专用连接上尚未确认的小图发送时间。
// 发出、确认和下线与同一次桌面的额度共用一把锁。
type PreviewConnection struct {
	desktop *PreviewSender
	ctx     context.Context
	queue   func([]byte) bool
	wake    chan struct{}
	sent    []time.Time
	queued  uint64
}

// NewPreviewSender 管理一次桌面的一段小图发送连接。
func NewPreviewSender(ctx context.Context) *PreviewSender {
	return &PreviewSender{ctx: ctx, wake: make(chan struct{})}
}

// NewForwardingPreviewSender 只在本段及下一段都有额度时允许采集小图。
func NewForwardingPreviewSender(ctx context.Context) *PreviewSender {
	p := NewPreviewSender(ctx)
	p.restrictCredits = true
	return p
}

// AddRemoteCredits 应用下一段的额度变化。
func (p *PreviewSender) AddRemoteCredits(delta int, connected bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.remoteCredits += delta
	p.remoteConnected = connected
	p.changeCredits(0)
}

// ReconcileRemoteCredits 用 serve 的累计收图数归还本槽断线时真丢失的小图额度。
func (p *PreviewSender) ReconcileRemoteCredits(queued, received uint64) bool {
	if received > queued || queued-received > PreviewInFlight {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.remoteCredits += int(queued - received)
	p.changeCredits(0)
	return true
}

func (p *PreviewSender) availableCredits() int {
	if !p.remoteConnected {
		return 0
	}
	free := 0
	for _, c := range p.connections {
		if c.ctx.Err() == nil {
			free += PreviewInFlight - len(c.sent)
		}
	}
	return min(max(p.remoteCredits, 0), free)
}

// NewConnection 配置一条小图连接的非阻塞发送函数。
func (p *PreviewSender) NewConnection(ctx context.Context, queue func([]byte) bool) *PreviewConnection {
	return &PreviewConnection{desktop: p, ctx: ctx, queue: queue, wake: make(chan struct{}, 1)}
}

// Wait 等待已经取消的桌面小图连接退出。
func (p *PreviewSender) Wait() {
	p.mu.Lock()
	p.mu.Unlock()
	p.tasks.Wait()
}

// Run 登记连接并处理最早的待确认小图的超时。
func (c *PreviewConnection) Run() error {
	p := c.desktop
	p.mu.Lock()
	if p.ctx.Err() != nil || c.ctx.Err() != nil || len(p.connections) == PreviewConnections {
		p.mu.Unlock()
		return errors.New("desktop preview unavailable")
	}
	p.connections = append(p.connections, c)
	p.tasks.Add(1)
	p.changeCredits(PreviewInFlight)
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		p.connections = slices.DeleteFunc(p.connections, func(joined *PreviewConnection) bool { return joined == c })
		p.changeCredits(len(c.sent) - PreviewInFlight)
		c.sent = nil
		p.mu.Unlock()
		p.tasks.Done()
	}()

	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		var deadline <-chan time.Time
		p.mu.Lock()
		if len(c.sent) > 0 {
			left := time.Until(c.sent[0].Add(previewAckTimeout))
			if left <= 0 {
				p.mu.Unlock()
				return errors.New("desktop preview acknowledgement timed out")
			}
			timer.Reset(left)
			deadline = timer.C
		}
		p.mu.Unlock()
		select {
		case <-p.ctx.Done():
			return p.ctx.Err()
		case <-c.ctx.Done():
			return c.ctx.Err()
		case <-c.wake:
		case <-deadline:
		}
	}
}

func (c *PreviewConnection) Acknowledge() {
	p := c.desktop
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(c.sent) != 0 {
		c.sent = c.sent[1:]
		p.changeCredits(1)
		c.wakeDeadline()
	}
}

func (c *PreviewConnection) wakeDeadline() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// changeCredits 更新额度并唤醒等可用连接或额度的发送者。调用方持有 mu。
func (p *PreviewSender) changeCredits(delta int) {
	if p.restrictCredits {
		available := p.availableCredits()
		delta = available - p.pipeCredits
		p.pipeCredits = available
	}
	p.creditDelta += delta
	p.creditsDirty = true
	close(p.wake)
	p.wake = make(chan struct{})
}

func (p *PreviewSender) MaxDatagramSize() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.connections) == 0 {
		return 0
	}
	return MaxPreviewPayload
}

func (p *PreviewSender) WaitSend(ctx context.Context) error {
	for {
		p.mu.Lock()
		for _, c := range p.connections {
			if c.ctx.Err() == nil && len(c.sent) < PreviewInFlight {
				p.mu.Unlock()
				return nil
			}
		}
		wake := p.wake
		p.mu.Unlock()
		if err := p.wait(ctx, wake); err != nil {
			return err
		}
	}
}

func (p *PreviewSender) TrySend(data []byte) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.send(data)
}

// ForwardPreview 转发已花掉 envd 一个额度的小图；未发出时归还额度。
func (p *PreviewSender) ForwardPreview(data []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.restrictCredits {
		p.pipeCredits--
		if p.availableCredits() > 0 && p.send(data) {
			p.remoteCredits--
		}
		p.changeCredits(0)
		return
	}
	if !p.send(data) {
		p.changeCredits(1)
	}
}

func (p *PreviewSender) send(data []byte) bool {
	if len(data) == 0 || len(data) > MaxPreviewPayload || p.ctx.Err() != nil {
		return false
	}
	for _, c := range p.connections {
		if c.ctx.Err() != nil || len(c.sent) == PreviewInFlight {
			continue
		}
		if c.queue(data) {
			c.sent = append(c.sent, time.Now())
			c.queued++
			c.wakeDeadline()
			return true
		}
	}
	return false
}

func (p *PreviewSender) TakeSendCredits(ctx context.Context) (int, bool, error) {
	for {
		p.mu.Lock()
		delta, dirty, connected, wake := p.creditDelta, p.creditsDirty, len(p.connections) != 0 && (!p.restrictCredits || p.remoteConnected), p.wake
		p.creditDelta, p.creditsDirty = 0, false
		p.mu.Unlock()
		if dirty {
			return delta, connected, nil
		}
		if err := p.wait(ctx, wake); err != nil {
			return 0, false, err
		}
	}
}

func (p *PreviewSender) wait(ctx context.Context, wake <-chan struct{}) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-p.ctx.Done():
		return p.ctx.Err()
	case <-wake:
		return nil
	}
}

func (p *PreviewSender) Receive(ctx context.Context) ([]byte, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.ctx.Done():
		return nil, p.ctx.Err()
	}
}

// Close 由桌面主流统一管理专用连接。
func (*PreviewSender) Close() error { return nil }
