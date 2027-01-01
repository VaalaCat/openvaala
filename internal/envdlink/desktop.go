package envdlink

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"sync"

	"github.com/VaalaCat/openvaala/internal/desktopwire"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/telemetry"
	"github.com/google/uuid"
)

// DesktopRequest 指定 envd 即将启动的采集进程及它的小图连接标识。
type DesktopRequest struct {
	DesktopID       string
	ProtocolVersion uint32
}

type envdDesktop struct {
	ctx     context.Context
	preview desktopwire.DesktopPreview
	lanes   [desktopwire.PreviewConnections]envdDesktopPreviewLane
}

// envdDesktopPreviewLane 跨重连保存固定槽的累计收到数；交接时等待旧读方结束。
type envdDesktopPreviewLane struct {
	mu       sync.Mutex
	cancel   context.CancelFunc
	done     chan struct{}
	received uint64
}

func (c *envdConnectionImpl) RunDesktop(ctx context.Context, version uint32, app io.ReadWriteCloser, preview desktopwire.DesktopPreview) error {
	// 1. 在现有在线 Link 上分配一次性桌面和不可续接的流。
	c.mu.Lock()
	if !slices.Contains(c.config.Capabilities, defs.ExecutorCapabilityDesktop) {
		c.mu.Unlock()
		return &desktopwire.DesktopError{Code: desktopwire.DesktopErrorNotSupported, Message: "executor does not support desktop access"}
	}
	if !c.connected || c.closed {
		c.mu.Unlock()
		return &desktopwire.DesktopError{Code: desktopwire.DesktopErrorConnectFailed, Message: "desktop machine is offline"}
	}
	link := c.link
	buildVersion := c.buildVersion
	stream := link.OpenStream(StreamOpt{Priority: P2, IsResumable: false})
	c.mu.Unlock()
	if reporter, ok := app.(desktopwire.DesktopHostVersionReporter); ok {
		reporter.ReportDesktopHostVersion(buildVersion, "")
	}
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(stream.GetResetContext(), cancel)
	defer stop()
	id := uuid.NewString()
	desktop := &envdDesktop{ctx: ctx, preview: preview}
	if preview != nil {
		c.desktops.Store(id, desktop)
		defer c.desktops.Delete(id)
	}
	var tasks sync.WaitGroup
	defer func() {
		cancel()
		_ = stream.Close()
		_ = app.Close()
		tasks.Wait()
	}()

	// 2. 同时转发清晰画面、输入和 App 小图额度。
	input := &desktopwire.Writer{Out: stream}
	tasks.Go(func() { _, _ = io.Copy(input, app); cancel() })
	outputDone := make(chan struct{})
	tasks.Go(func() {
		defer close(outputDone)
		if _, err := io.Copy(app, stream); err != nil {
			cancel()
		}
	})
	if preview != nil {
		tasks.Go(func() { _ = input.WritePreviewCredits(ctx, preview) })
	}

	// 3. 接收进程退出结果；正常结束时读取最后一段清晰画面。
	params, _ := json.Marshal(DesktopRequest{DesktopID: id, ProtocolVersion: version})
	telemetry.GetLogger(ctx).Debug("desktop start request sent", "envd_desktop_id", id)
	reply, err := link.Call(ctx, &Request{Method: "desktop", Params: params, Streams: []Stream{stream}})
	if err != nil {
		return &desktopwire.DesktopError{Code: desktopwire.DesktopErrorConnectionLost, Message: "desktop connection lost"}
	}
	select {
	case <-outputDone:
	case <-ctx.Done():
	}
	var desktopErr desktopwire.DesktopError
	if json.Unmarshal(reply.Body, &desktopErr) == nil && desktopErr.Code != "" {
		desktopErr.SanitizeInstallCommand()
		return &desktopErr
	}
	return nil
}

// runDesktopPreview 只接纳当前机器名下尚未关闭的桌面；单独连接不进 Link。
func (c *envdConnectionImpl) runDesktopPreview(ctx, handshake context.Context, conn Conn, token string, hello *Hello) error {
	c.mu.Lock()
	allowed := !c.closed && c.token == token
	c.mu.Unlock()
	if !allowed {
		return writeHelloError(handshake, conn, &HelloError{Code: "removed"})
	}
	desktop, ok := c.desktops.Load(hello.DesktopID)
	if !ok || desktop.ctx.Err() != nil || hello.PreviewLane >= desktopwire.PreviewConnections || hello.LinkID != "" || hello.Received != 0 {
		return writeHelloError(handshake, conn, &HelloError{Code: "desktop_unavailable"})
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(desktop.ctx, cancel)
	defer stop()
	lane := &desktop.lanes[hello.PreviewLane]
	lane.mu.Lock()
	if lane.done != nil {
		lane.cancel()
		<-lane.done
	}
	done := make(chan struct{})
	lane.done, lane.cancel = done, cancel
	lane.mu.Unlock()
	defer close(done)
	if ctx.Err() != nil || handshake.Err() != nil {
		return context.Canceled
	}
	reply, _ := json.Marshal(HelloReply{Received: lane.received})
	deadline, _ := handshake.Deadline()
	setup, cancelSetup := context.WithDeadline(ctx, deadline)
	defer cancelSetup()
	if err := conn.WriteMessage(setup, reply); err != nil {
		return err
	}
	cancelSetup()
	for {
		data, err := conn.ReadMessage(ctx)
		if err != nil {
			return err
		}
		if !desktopwire.IsPreviewPayload(data) {
			return errors.New("invalid envd desktop preview")
		}
		desktop.preview.ForwardPreview(data)
		lane.received++
		if err := conn.WriteMessage(ctx, []byte{desktopwire.PreviewAck}); err != nil {
			return err
		}
	}
}
