package runtimeclient

import (
	"context"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/VaalaCat/openvaala/internal/desktopwire"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
)

// desktopPreview 合并一次桌面接入的专用连接；满时放弃已到达的小图。
type desktopPreview struct {
	*desktopwire.PreviewInbox
	ctx    context.Context
	cancel context.CancelFunc
	tasks  sync.WaitGroup
}

func (c *clientImpl) startDesktopPreview(ctx context.Context, desktopID string, receivedBytes *atomic.Uint64) *desktopPreview {
	ctx, cancel := context.WithCancel(ctx)
	p := &desktopPreview{ctx: ctx, cancel: cancel, PreviewInbox: desktopwire.NewPreviewInbox(ctx, receivedBytes)}
	for range desktopwire.PreviewConnections {
		p.tasks.Go(func() {
			attempt := 0
			for ctx.Err() == nil {
				if c.runDesktopPreview(p, desktopID) {
					attempt = 0
				}
				attempt++
				timer := time.NewTimer(getReconnectDelay(attempt))
				select {
				case <-timer.C:
				case <-ctx.Done():
					timer.Stop()
					return
				}
			}
		})
	}
	return p
}

// runDesktopPreview 复用主连接拨号、登录和心跳；返回是否曾加入桌面。
func (c *clientImpl) runDesktopPreview(p *desktopPreview, desktopID string) bool {
	ctx := p.ctx
	conn, _, err := c.peerDialer.DialRPC(ctx, c.opt.URL, c.opt.Token, c.opt.WorldTarget)
	if err != nil {
		return false
	}
	connection := newClientConnection(ctx, conn, nil)
	connection.desktopPreview = p
	setup, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	if _, err := connection.initialize(setup, c.opt.WorldTarget != nil, c.opt.Token); err != nil {
		connection.cancelConnection(err)
		_ = conn.Close()
		return false
	}
	done := make(chan struct{})
	go func() { defer close(done); _ = connection.Run() }()
	defer func() { connection.cancelConnection(io.ErrClosedPipe); <-done }()
	if err := connection.call(setup, "desktop/join", &runtimeprotocol.JoinDesktopParams{DesktopID: desktopID}, nil); err != nil {
		return false
	}
	select {
	case <-ctx.Done():
	case <-done:
	}
	return true
}

func (*desktopPreview) MaxDatagramSize() int { return desktopwire.MaxPreviewPayload }
func (*desktopPreview) TrySend([]byte) bool  { return false }
func (p *desktopPreview) WaitSend(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-p.ctx.Done():
		return p.ctx.Err()
	}
}
func (p *desktopPreview) Close() error {
	p.cancel()
	p.tasks.Wait()
	return nil
}
