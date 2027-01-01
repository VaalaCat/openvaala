package runtimeserver

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/VaalaCat/openvaala/internal/desktopwire"

	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/telemetry"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
)

// handleDesktopAttach 登记双向流，响应写出后运行桌面接入。
func handleDesktopAttach(_ context.Context, c *serverConnection, p *runtime.AttachDesktopParams) (*runtimeprotocol.DesktopAttachResult, error) {
	// 1. 分配连接内的流号并登记入站队列。
	started := time.Now()
	c.nextStreamID++
	streamID := c.nextStreamID
	outgoing := c.outgoingByPriority[2]
	stream := newDesktopStream(c.connectionCtx, streamID, outgoing)
	stream.desktopID = uuid.NewString()
	c.desktopStreams.Store(streamID, stream)
	c.server.desktopStreams.Store(stream.desktopID, stream)

	// 2. 接入结束且没有收到 detach 时，把结束通知排在最后一段之后。
	c.startAfterResponse(func() {
		ctx := telemetry.ContextWithAttrs(stream.ctx, attribute.String("desktop_id", stream.desktopID))
		telemetry.GetLogger(ctx).Debug("desktop attach sent", "attach_ms", time.Since(started).Milliseconds())
		err := c.runtime.RunDesktop(ctx, p, stream, stream.preview)
		_ = stream.Close()
		c.server.desktopStreams.Delete(stream.desktopID)
		stream.preview.Wait()
		if _, ok := c.desktopStreams.LoadAndDelete(streamID); !ok || c.connectionCtx.Err() != nil {
			return
		}
		closed := runtimeprotocol.DesktopClosedParams{StreamID: streamID}
		var desktopErr *desktopwire.DesktopError
		if errors.As(context.Cause(stream.ctx), &desktopErr) || errors.As(err, &desktopErr) {
			closed.Error = *desktopErr
		} else if err != nil {
			closed.Error = desktopwire.DesktopError{Code: desktopwire.DesktopErrorConnectionLost, Message: err.Error()}
		}
		if closed.Error.Code != "" {
			telemetry.GetLogger(ctx).Warn("desktop host session ended", "executor", p.ExecutorID, "error", closed.Error.Message)
		}
		select {
		case outgoing <- outgoingFrame{message: &runtimeprotocol.JSONRPCMessage{Method: "desktop/closed", Params: closed}}:
		case <-c.connectionCtx.Done():
		}
	})
	return &runtimeprotocol.DesktopAttachResult{StreamID: streamID, DesktopID: stream.desktopID}, nil
}

// handleDesktopJoin 将新连接加入正在运行的桌面，回应写出后才开始发小图。
func handleDesktopJoin(_ context.Context, c *serverConnection, p *runtimeprotocol.JoinDesktopParams) (*runtimeprotocol.EmptyResult, error) {
	if c.desktopPreview.Load() != nil || c.nextStreamID != 0 {
		return nil, errors.New("desktop preview requires a separate connection")
	}
	stream, ok := c.server.desktopStreams.Load(p.DesktopID)
	if !ok || stream.ctx.Err() != nil {
		return nil, errors.New("desktop not found")
	}
	connection := stream.preview.NewConnection(c.connectionCtx, func(data []byte) bool {
		select {
		case c.outgoingByPriority[2] <- outgoingFrame{payload: runtimeprotocol.EncodeDesktopPreview(data)}:
			return true
		default:
			return false
		}
	})
	c.desktopPreview.Store(connection)
	c.startAfterResponse(func() {
		if err := connection.Run(); err != nil {
			c.cancelConnection(fmt.Errorf("desktop preview: %w", err))
		}
	})
	return &runtimeprotocol.EmptyResult{}, nil
}

// handleDesktopDetach 取消本连接的一条桌面流，不等待来源收尾。
func handleDesktopDetach(_ context.Context, c *serverConnection, p *runtimeprotocol.DesktopDetachParams) (*runtimeprotocol.EmptyResult, error) {
	// 1. 先删除登记再关闭流，不再发送结束通知。
	if stream, ok := c.desktopStreams.LoadAndDelete(p.StreamID); ok {
		c.server.desktopStreams.Delete(stream.desktopID)
		_ = stream.Close()
	}
	return &runtimeprotocol.EmptyResult{}, nil
}
