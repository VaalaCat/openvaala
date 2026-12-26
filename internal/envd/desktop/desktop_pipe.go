package desktop

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"sync"

	"github.com/VaalaCat/go-desktop/desktop"
	"github.com/VaalaCat/go-desktop/protocol/session"
	"github.com/VaalaCat/go-desktop/transport/stdio"
	"github.com/VaalaCat/openvaala/internal/desktopwire"
)

// runDesktopPipe 同时接收控制段和额度，发送清晰画面和小图，采集结束时关闭管道。
func runDesktopPipe(ctx context.Context, server *session.Server, source desktop.Source, stdin io.ReadCloser, stdout io.WriteCloser) error {
	stream, err := stdio.New(stdin, stdout)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancelCause(ctx)
	in, pipe := io.Pipe()
	control := &desktopPipeControl{in: in, stream: stream, writer: &desktopwire.Writer{Out: stream}}
	preview := &desktopPipePreview{ctx: ctx, wake: make(chan struct{}), outgoing: make(chan []byte, 8)}
	var tasks sync.WaitGroup
	defer func() {
		cancel(nil)
		_ = control.Close()
		tasks.Wait()
	}()
	tasks.Go(func() {
		defer pipe.Close()
		for {
			kind, data, err := desktopwire.Read(stream)
			if errors.Is(err, io.EOF) {
				return
			}
			if err != nil {
				cancel(err)
				return
			}
			switch kind {
			case desktopwire.Control:
				if _, err := pipe.Write(data); err != nil {
					cancel(err)
					return
				}
			case desktopwire.Credits:
				preview.mu.Lock()
				preview.credits += int(int32(binary.BigEndian.Uint32(data)))
				preview.connected = data[4] == 1
				preview.signal()
				preview.mu.Unlock()
			default:
				cancel(errors.New("unexpected desktop input segment"))
				return
			}
		}
	})
	tasks.Go(func() {
		for {
			select {
			case data := <-preview.outgoing:
				if err := control.writer.WriteSegment(desktopwire.Preview, data); err != nil {
					cancel(err)
					return
				}
				preview.mu.Lock()
				preview.signal()
				preview.mu.Unlock()
			case <-ctx.Done():
				return
			}
		}
	})
	tasks.Go(func() {
		for ctx.Err() == nil {
			_, changed, err := desktop.ReadPixels(ctx, source)
			if err != nil {
				cancel(err)
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-changed:
			}
		}
	})
	err = server.ServeLanes(ctx, session.Lanes{Control: control, Preview: preview})
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	return err
}

type desktopPipeControl struct {
	in     *io.PipeReader
	stream *stdio.Stream
	writer *desktopwire.Writer
}

func (c *desktopPipeControl) Read(p []byte) (int, error)  { return c.in.Read(p) }
func (c *desktopPipeControl) Write(p []byte) (int, error) { return c.writer.Write(p) }
func (c *desktopPipeControl) Close() error {
	_ = c.in.Close()
	return c.stream.Close()
}

// desktopPipePreview 持有 serve 发放和收回的发送额度。
type desktopPipePreview struct {
	ctx       context.Context
	mu        sync.Mutex
	credits   int
	connected bool
	wake      chan struct{}
	outgoing  chan []byte
}

func (p *desktopPipePreview) signal() {
	close(p.wake)
	p.wake = make(chan struct{})
}
func (p *desktopPipePreview) MaxDatagramSize() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.connected {
		return 0
	}
	return desktopwire.MaxPreviewPayload
}
func (p *desktopPipePreview) WaitSend(ctx context.Context) error {
	for {
		p.mu.Lock()
		ready, wake := p.connected && p.credits > 0 && len(p.outgoing) < cap(p.outgoing), p.wake
		p.mu.Unlock()
		if ready {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-p.ctx.Done():
			return p.ctx.Err()
		case <-wake:
		}
	}
}
func (p *desktopPipePreview) TrySend(data []byte) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.connected || p.credits <= 0 || len(p.outgoing) == cap(p.outgoing) || p.ctx.Err() != nil {
		return false
	}
	p.outgoing <- bytes.Clone(data)
	p.credits--
	return true
}
func (p *desktopPipePreview) Receive(ctx context.Context) ([]byte, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.ctx.Done():
		return nil, p.ctx.Err()
	}
}
func (*desktopPipePreview) Close() error { return nil }
