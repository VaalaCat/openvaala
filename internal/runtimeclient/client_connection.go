package runtimeclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/telemetry"
	"github.com/VaalaCat/openvaala/pkg/utils/syncmap"
	"github.com/VaalaCat/openvaala/pkg/world"
	"github.com/coder/websocket"
)

const (
	// dialTimeout 是一次拨号的超时。
	dialTimeout = 10 * time.Second
	// maxFrameBytes 是 Client 读取单帧的上限：一页历史通常是 4 MiB 加最后 1 条 Item，远小于它；
	// 单条 Item 极大（例如超过 28 MiB 的工具输出）时一页仍可能超过，读取失败后连接断开，Client 自动重连。
	maxFrameBytes = 32 << 20
	// maxRequestFrameBytes 是 serve 的单帧读取上限，与 pkg/runtimeserver 的 maxFrameBytes 一致。
	// 编码后的请求超过上限时，客户端直接返回错误，不发送、不重试。
	maxRequestFrameBytes = 32 << 20
)

var (
	// ConnectionPingInterval 和 ConnectionPingTimeout 是上行静默间隔和单次心跳等待时间。
	ConnectionPingInterval = 15 * time.Second
	ConnectionPingTimeout  = 10 * time.Second
	connectionPingLateBy   = 2 * time.Second
)

// clientConnection 是一条已建立的 WebSocket 连接：为请求分配 id 并配对响应，把通知交给 Client 事件循环。
type clientConnection struct {
	conn             world.SecureChannel
	connectionCtx    context.Context
	cancelConnection context.CancelCauseFunc
	outgoing         chan outgoingClientFrame
	writingFrame     atomic.Bool
	lastSentOffset   atomic.Int64
	receivedFrames   atomic.Uint64
	heartbeatWake    chan struct{}
	// 调试采样出口由 Client 创建，连接只尽力投递，不拥有记录。
	rpcConnectionID uint64
	rpcSamples      chan<- RPCFrame
	rpcDropped      *atomic.Uint64
	rpcDropWake     chan<- struct{}
	rpcLogPaused    *atomic.Bool
	// loopInputs 是 Client 事件循环的入口，读循环把通知交给它。
	loopInputs chan<- clientLoopInput
	// nextID 是上一个分配出去的请求 id。
	nextID atomic.Int64
	// pendingCalls 是已发出、等待响应的请求：读循环收到响应时取出并回复。
	pendingCalls syncmap.SyncMap[int64, pendingClientCall]
	// browserStreams 将本连接的浏览器流号对应到接入标识。
	browserStreams syncmap.SyncMap[uint32, string]
	// closed 在读循环结束、连接关闭后关闭；等待中的请求随之返回 ErrConnectionLost。
	closed chan struct{}
}

// outgoingClientFrame 由请求或心跳提交给写循环，written 报告是否写出了完整帧。
type outgoingClientFrame struct {
	// method 是待写入的请求或通知名称。
	method     string
	requestCtx context.Context
	payload    []byte
	minIdle    time.Duration
	written    chan bool
}

// initialize 在连接读写任务启动前完成认证及初始化。
func (c *clientConnection) initialize(ctx context.Context, worldConnection bool, token string) (runtimeprotocol.InitializeResult, error) {
	// 1. World 下连续发送令牌和 initialize，直连只发送 initialize。
	var result runtimeprotocol.InitializeResult
	if worldConnection {
		data, _ := json.Marshal(struct {
			Token string `json:"token"`
		}{token})
		if err := c.conn.WriteMessage(ctx, data); err != nil {
			return result, err
		}
	}
	id := c.nextID.Add(1)
	payload, _ := json.Marshal(&wireRequest{
		ID:     id,
		Method: runtimeprotocol.InitializeMethod,
		Params: &runtimeprotocol.InitializeParams{
			ClientInfo:      runtimeprotocol.ClientInfo{Name: "openvaala-tui"},
			ProtocolVersion: runtimeprotocol.ProtocolVersion,
		},
	})
	c.observeRPCFrame(RPCSent, runtimeprotocol.InitializeMethod, payload)
	if err := c.conn.WriteMessage(ctx, payload); err != nil {
		return result, err
	}
	// 2. 先确认 World 认证，令牌错误直接停止重连。
	if worldConnection {
		data, err := c.conn.ReadMessage(ctx)
		if err != nil {
			return result, err
		}
		var auth struct {
			OK    bool   `json:"ok"`
			Error string `json:"error"`
		}
		if err := json.Unmarshal(data, &auth); err != nil {
			return result, err
		}
		if auth.Error == "unauthorized" {
			return result, &serverRuntimeError{message: "unauthorized", sentinel: ErrUnauthorized}
		}
		if !auth.OK {
			return result, errors.New("invalid World authentication response")
		}
	}
	// 3. 获取 initialize 回执，成功后由正常读循环处理后续消息。
	data, err := c.conn.ReadMessage(ctx)
	if err != nil {
		return result, err
	}
	c.observeRPCFrame(RPCReceived, runtimeprotocol.InitializeMethod, data)
	var response wireMessage
	if err := json.Unmarshal(data, &response); err != nil {
		return result, err
	}
	if string(response.ID) != strconv.FormatInt(id, 10) {
		return result, errors.New("invalid initialize response id")
	}
	if response.Error != nil {
		return result, fmt.Errorf("%w: %w", ErrInitializeRejected, getResponseError(runtimeprotocol.InitializeMethod, response.Error))
	}
	err = json.Unmarshal(response.Result, &result)
	return result, err
}

// dialConnection 建立普通 WebSocket 或 World 加密通道；World 通道同时返回本次命中的路径。
func (c *clientImpl) dialConnection(ctx context.Context, url, token string, target *world.RemoteAccessTarget) (world.SecureChannel, world.PeerRoute, error) {
	if target != nil {
		return c.peerDialer.DialPeer(ctx, *target, nil, world.ChannelPurposeRPC)
	}
	// 1. 设置 Bearer token，按拨号超时建立连接。
	header := http.Header{}
	if token != "" {
		header.Set("Authorization", "Bearer "+token)
	}
	dialCtx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	conn, response, err := websocket.Dial(dialCtx, url, &websocket.DialOptions{
		HTTPHeader:           header,
		CompressionMode:      websocket.CompressionContextTakeover,
		CompressionThreshold: runtimeprotocol.WebSocketCompressionThreshold,
	})
	// 2. 将 401 转为 ErrUnauthorized，其他拨号错误隐藏地址中的认证信息。
	if err != nil {
		if response != nil && response.StatusCode == http.StatusUnauthorized {
			return nil, world.PeerRoute{}, ErrUnauthorized
		}
		return nil, world.PeerRoute{}, redactDialError(err)
	}
	// 3. 设置单帧读取上限并返回连接。
	conn.SetReadLimit(maxFrameBytes)
	return runtimeprotocol.WebSocketMessages{Conn: conn}, world.PeerRoute{}, nil
}

// newClientConnection 保存 WebSocket 和客户端事件入口。
func newClientConnection(ctx context.Context, conn world.SecureChannel, loopInputs chan<- clientLoopInput) *clientConnection {
	// 1. 保存连接和事件入口，创建连接结束通知。
	connectionCtx, cancel := context.WithCancelCause(ctx)
	return &clientConnection{
		conn:             conn,
		connectionCtx:    connectionCtx,
		cancelConnection: cancel,
		outgoing:         make(chan outgoingClientFrame),
		heartbeatWake:    make(chan struct{}, 1),
		loopInputs:       loopInputs,
		closed:           make(chan struct{}),
	}
}

// Run 维持连接心跳，读取消息并交付响应和通知。
func (c *clientConnection) Run() error {
	// 1. 启动写循环和心跳，连接结束后等待两个任务退出。
	ctx := c.connectionCtx
	openedAt := time.Now()
	var tasks sync.WaitGroup
	tasks.Go(func() { c.cancelConnection(c.writeOutgoing(openedAt)) })
	tasks.Go(func() { c.cancelConnection(c.runHeartbeat(openedAt)) })
	defer func() {
		c.cancelConnection(nil)
		c.conn.Close()
		close(c.closed)
		tasks.Wait()
	}()
	// 2. 持续读取并解码消息，读取或解码失败时返回错误。
	for {
		frame, err := c.conn.ReadMessage(ctx)
		if err != nil {
			if cause := context.Cause(ctx); cause != nil {
				return cause
			}
			return err
		}
		c.receivedFrames.Add(1)
		if len(frame) == 0 {
			continue
		}
		switch frame[0] {
		case runtimeprotocol.MuxVersion:
			if err := c.handleBrowserMuxFrame(ctx, frame); err != nil {
				return err
			}
			continue
		case '{':
		default:
			continue
		}
		var message wireMessage
		err = json.Unmarshal(frame, &message)
		c.observeRPCFrame(RPCReceived, message.Method, frame)
		if err != nil {
			return fmt.Errorf("decode frame: %w", err)
		}
		// 3. 将通知交给客户端事件循环。
		if len(message.ID) == 0 {
			select {
			case c.loopInputs <- &notificationReceived{
				connection: c,
				message:    &message,
			}:
			case <-ctx.Done():
				return context.Cause(ctx)
			}
			continue
		}
		// 4. 按请求 ID 交付响应；忽略 id 为 null 等无法关联的响应。
		id, err := strconv.ParseInt(string(message.ID), 10, 64)
		if err != nil {
			continue
		}
		if pending, found := c.pendingCalls.LoadAndDelete(id); found {
			if pending.method == "browser/attach" && message.Error == nil {
				var result runtimeprotocol.BrowserAttachResult
				if json.Unmarshal(message.Result, &result) == nil {
					c.browserStreams.Store(result.StreamID, result.AttachmentID)
				}
			}
			pending.reply <- &message
		}
	}
}

// handleBrowserMuxFrame 确认图片后交付给客户端循环，坏帧报告接入断开。
func (c *clientConnection) handleBrowserMuxFrame(ctx context.Context, data []byte) error {
	// 1. 解析多路头并查找本连接的接入。
	muxFrame, err := runtimeprotocol.DecodeMuxFrame(data)
	if err != nil {
		return nil
	}
	attachmentID, found := c.browserStreams.Load(muxFrame.StreamID)
	if !found {
		return nil
	}
	// 2. 确认已解析的序号，或交付坏帧事件。
	meta, jpeg, err := runtimeprotocol.DecodeBrowserFrame(muxFrame.Payload)
	var input clientLoopInput
	if err != nil {
		input = &browserStreamDisconnected{connection: c, streamID: muxFrame.StreamID, attachmentID: attachmentID}
	} else {
		payload := fmt.Appendf(nil, `{"type":"ack","seq":%d}`, meta.Seq)
		if err := c.notify(ctx, "browser/send", &runtimeprotocol.BrowserMessageParams{AttachmentID: attachmentID, Payload: payload}); err != nil {
			return err
		}
		input = &browserFrameReceived{connection: c, frame: &BrowserFrameReceived{AttachmentID: attachmentID, Metadata: meta.Metadata, JPEG: jpeg}}
	}
	// 3. 与文本通知使用同一个事件入口。
	select {
	case c.loopInputs <- input:
		return nil
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}

// removeBrowserStream 移除接入对应的流号。
func (c *clientConnection) removeBrowserStream(attachmentID string) {
	// 1. 从本连接的流表找到并移除该接入。
	c.browserStreams.Range(func(streamID uint32, id string) bool {
		if id != attachmentID {
			return true
		}
		c.browserStreams.Delete(streamID)
		return false
	})
}

// runHeartbeat 在上行静默时探测，连续两次没有下行消息时结束连接。
func (c *clientConnection) runHeartbeat(openedAt time.Time) error {
	// 1. 等待上行静默间隔或前台唤醒。
	ctx := c.connectionCtx
	interval, timeout, lateBy := ConnectionPingInterval, ConnectionPingTimeout, connectionPingLateBy
	lastReceived := c.receivedFrames.Load()
	timer := time.NewTimer(time.Until(openedAt.Add(interval)))
	defer timer.Stop()
	failures := 0
	pingPending := false
	for {
		var deadline time.Time
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case deadline = <-timer.C:
		case <-c.heartbeatWake:
		}
		// 2. 任意来帧清除失败次数和待确认的心跳。
		now := time.Now()
		if received := c.receivedFrames.Load(); received != lastReceived {
			lastReceived = received
			failures = 0
			pingPending = false
		}
		// 3. 心跳到期时统计失败；仍在写或定时器迟到时跳过本轮。
		if pingPending {
			if deadline.IsZero() {
				continue
			}
			pingPending = false
			if !c.writingFrame.Load() && now.Sub(deadline) < lateBy {
				failures++
				if failures == 2 {
					telemetry.GetLogger(ctx).Warn("runtime heartbeat timed out", "failures", failures)
					return fmt.Errorf("server heartbeat timed out: %w", ErrConnectionLost)
				}
				deadline = time.Time{}
			}
		}
		// 4. 普通探测等待上行静默；前台唤醒和首次有效超时立即探测。
		nextPing := openedAt.Add(time.Duration(c.lastSentOffset.Load()) + interval)
		if !deadline.IsZero() && now.Before(nextPing) {
			timer.Reset(time.Until(nextPing))
			continue
		}
		var minIdle time.Duration
		if !deadline.IsZero() {
			minIdle = interval
		}
		payload, _ := json.Marshal(&wireRequest{ID: c.nextID.Add(1), Method: runtimeprotocol.PingMethod, Params: &runtimeprotocol.EmptyParams{}})
		sent, err := c.writeFrame(ctx, runtimeprotocol.PingMethod, payload, minIdle)
		if err != nil {
			return err
		}
		if !sent {
			timer.Reset(time.Until(openedAt.Add(time.Duration(c.lastSentOffset.Load()) + interval)))
			continue
		}
		pingPending = true
		timer.Reset(timeout)
	}
}

// call 发出请求并等待响应，解码请求结果。
func (c *clientConnection) call(ctx context.Context, method string, params any, result any) error {
	// 1. 分配请求 ID，登记等待响应的通道。
	id := c.nextID.Add(1)
	reply := make(chan *wireMessage, 1)
	c.pendingCalls.Store(id, pendingClientCall{method: method, reply: reply})
	defer c.pendingCalls.Delete(id)
	// 2. 编码并写出请求。
	payload, err := json.Marshal(&wireRequest{
		ID:     id,
		Method: method,
		Params: params,
	})
	if err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	if _, err := c.writeFrame(ctx, method, payload, 0); err != nil {
		return err
	}
	// 3. 等待响应并解码到 result（result 为 nil 时不解码）；服务端错误经 getResponseError 转换，
	// 连接断开时返回 ErrConnectionLost，调用取消时返回取消错误。
	select {
	case message := <-reply:
		if message.Error != nil {
			return getResponseError(method, message.Error)
		}
		if result == nil {
			return nil
		}
		return json.Unmarshal(message.Result, result)
	case <-c.closed:
		return fmt.Errorf("%s: %w", method, ErrConnectionLost)
	case <-ctx.Done():
		return ctx.Err()
	}
}

// notify 写出一条 WebSocket 通知。
func (c *clientConnection) notify(ctx context.Context, method string, params any) error {
	// 1. 编码并写出通知后返回，不等待服务端响应；连接断开时返回 ErrConnectionLost。
	payload, err := json.Marshal(&wireNotification{
		Method: method,
		Params: params,
	})
	if err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	_, err = c.writeFrame(ctx, method, payload, 0)
	return err
}

// writeFrame 提交一帧并等待写入完成、请求取消或连接结束。
func (c *clientConnection) writeFrame(ctx context.Context, method string, payload []byte, minIdle time.Duration) (bool, error) {
	// 1. 拒绝超过 serve 读取上限的消息。
	if len(payload) > maxRequestFrameBytes {
		return false, fmt.Errorf("%s: request frame is %d bytes, over the %d byte limit of the runtime server", method, len(payload), maxRequestFrameBytes)
	}
	// 2. 等待写循环接收；连接和调用方都能结束等待。
	written := make(chan bool, 1)
	frame := outgoingClientFrame{
		method:     method,
		requestCtx: ctx,
		payload:    payload,
		minIdle:    minIdle,
		written:    written,
	}
	select {
	case c.outgoing <- frame:
	case <-ctx.Done():
		return false, ctx.Err()
	case <-c.connectionCtx.Done():
		return false, fmt.Errorf("%s: %w", method, ErrConnectionLost)
	}
	// 3. 请求提前结束不取消已经开始的写入。
	select {
	case sent := <-written:
		return sent, ctx.Err()
	case <-ctx.Done():
		return false, ctx.Err()
	case <-c.connectionCtx.Done():
		return false, fmt.Errorf("%s: %w", method, ErrConnectionLost)
	}
}

// writeOutgoing 按接收顺序写出完整帧，跳过已取消的请求。
func (c *clientConnection) writeOutgoing(openedAt time.Time) error {
	ctx := c.connectionCtx
	for {
		// 1. 不写已取消的请求，也不写上行已恢复的自动心跳。
		var frame outgoingClientFrame
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case frame = <-c.outgoing:
		}
		if frame.requestCtx.Err() != nil {
			continue
		}
		if frame.minIdle > 0 && time.Since(openedAt)-time.Duration(c.lastSentOffset.Load()) < frame.minIdle {
			frame.written <- false
			continue
		}
		// 2. 只用连接上下文写出，记录最后一次成功发送并回复调用方。
		c.writingFrame.Store(true)
		c.observeRPCFrame(RPCSent, frame.method, frame.payload)
		err := c.conn.WriteMessage(ctx, frame.payload)
		if err == nil {
			c.lastSentOffset.Store(int64(time.Since(openedAt)))
		}
		c.writingFrame.Store(false)
		if err != nil {
			return err
		}
		frame.written <- true
	}
}

// isClosed 连接的读循环是否已经结束？
func (c *clientConnection) isClosed() bool {
	// 1. 检查读循环结束通知是否已关闭。
	select {
	case <-c.closed:
		return true
	default:
		return false
	}
}
