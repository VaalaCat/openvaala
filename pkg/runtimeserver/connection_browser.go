package runtimeserver

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/google/uuid"
)

// browserAttachment 是本连接登记的一次浏览器串流。
type browserAttachment struct {
	// stream 负责上游读写和帧确认。
	stream runtime.BrowserAttachment
	// streamID 标识本连接内的二进制画面。
	streamID uint32
	// cancel 取消串流和等待入队的事件。
	cancel context.CancelFunc
	// done 在转发和上游读写都结束后关闭。
	done chan struct{}
}

// handleBrowserList 查询指定对话执行器上的浏览器会话。
func handleBrowserList(ctx context.Context, c *serverConnection, p *runtime.ListBrowserSessionsParams) (*runtime.ListBrowserSessionsResult, error) {
	// 1. 读取可公开的会话列表。
	return c.runtime.ListBrowserSessions(ctx, p)
}

// handleBrowserControl 执行浏览器操作并返回空响应。
func handleBrowserControl(ctx context.Context, c *serverConnection, p *runtime.ControlBrowserParams) (*runtimeprotocol.EmptyResult, error) {
	// 1. 在请求指定的工作区执行操作。
	return &runtimeprotocol.EmptyResult{}, c.runtime.ControlBrowser(ctx, p)
}

// handleBrowserAttach 建立串流，在接入标识入队后启动事件转发。
func handleBrowserAttach(_ context.Context, c *serverConnection, p *runtime.AttachBrowserParams) (any, error) {
	// 1. 按请求顺序分配流号，连接上游时不占用请求循环。
	c.nextStreamID++
	streamID := c.nextStreamID
	return deferredResponse(func() (any, error) {
		ctx, cancel := context.WithCancel(c.connectionCtx)
		stream, err := c.runtime.AttachBrowser(ctx, p)
		if err != nil {
			cancel()
			return nil, err
		}
		// 2. 响应先于该接入的任何事件入队。
		id := uuid.NewString()
		a := &browserAttachment{stream: stream, streamID: streamID, cancel: cancel, done: make(chan struct{})}
		c.browserAttachments.Store(id, a)
		return responseWithForwarder{
			result:  &runtimeprotocol.BrowserAttachResult{AttachmentID: id, StreamID: streamID},
			forward: func() { c.forwardBrowser(ctx, id, a) },
		}, nil
	}), nil
}

// handleBrowserPick 查找本连接的接入，在连接任务中等待元素拾取。
func handleBrowserPick(ctx context.Context, c *serverConnection, p *runtimeprotocol.BrowserPickParams) (any, error) {
	// 1. 只允许拾取本连接仍在转发的接入。
	a, ok := c.browserAttachments.Load(p.AttachmentID)
	if !ok {
		return nil, newJSONRPCError(runtimeprotocol.ErrorCodeInvalidParams, "invalid browser attachment")
	}
	// 2. 拾取期间连接继续处理帧确认和其他请求。
	return deferredResponse(func() (any, error) {
		return a.stream.PickElement(ctx, &runtime.PickBrowserElementParams{X: p.X, Y: p.Y})
	}), nil
}

// handleBrowserDetach 移除本连接的接入并等待转发退出。
func handleBrowserDetach(_ context.Context, c *serverConnection, p *runtimeprotocol.BrowserDetachParams) (*runtimeprotocol.EmptyResult, error) {
	// 1. 接入仍存在时取消并等待收尾。
	if a, ok := c.browserAttachments.LoadAndDelete(p.AttachmentID); ok {
		a.cancel()
		<-a.done
	}
	return &runtimeprotocol.EmptyResult{}, nil
}

// forwardBrowser 运行串流、转发限长事件并向本连接报告异常结束。
func (c *serverConnection) forwardBrowser(ctx context.Context, id string, a *browserAttachment) {
	// 1. 上游退出时取消等待入队的事件。
	defer close(a.done)
	finished := make(chan error, 1)
	go func() { err := a.stream.Run(ctx); a.cancel(); finished <- err }()
	// 2. 编码画面或通知，按优先级排入连接的发送队列。
	var reason error
forward:
	for event := range a.stream.GetEvents() {
		var data []byte
		var err error
		var priority byte
		switch event := event.(type) {
		case runtime.BrowserFrameEvent:
			data, err = runtimeprotocol.EncodeBrowserFrame(a.streamID, runtimeprotocol.BrowserFrameMetadata{Seq: event.Seq, Metadata: event.Metadata}, event.JPEG)
			if err == nil {
				priority = (data[1] >> 1) & 3
			}
		case runtime.BrowserJSONEvent:
			message := &runtimeprotocol.JSONRPCMessage{Method: "browser/event", Params: &runtimeprotocol.BrowserMessageParams{AttachmentID: id, Payload: event.Payload}}
			data, err = json.Marshal(message)
			if event.Type == "frame_clear" {
				priority = runtimeprotocol.MuxPriorityP2 >> 1
			}
		}
		if err != nil || len(data) > maxFrameBytes {
			reason = runtime.ErrBrowserFrameTooLarge
			a.cancel()
			break
		}
		select {
		case c.outgoingByPriority[priority] <- outgoingFrame{payload: data}:
		case <-ctx.Done():
			break forward
		}
	}
	// 3. 等待上游退出，仅报告仍登记在本连接上的异常结束。
	err := <-finished
	if _, ok := c.browserAttachments.LoadAndDelete(id); !ok || c.connectionCtx.Err() != nil {
		return
	}
	if reason == nil {
		switch {
		case errors.Is(err, runtime.ErrBrowserFrameTooLarge):
			reason = runtime.ErrBrowserFrameTooLarge
		case errors.Is(err, runtime.ErrBrowserInputOverloaded):
			reason = runtime.ErrBrowserInputOverloaded
		case errors.Is(err, runtime.ErrBrowserSessionEnded), errors.Is(err, context.Canceled):
			reason = runtime.ErrBrowserSessionEnded
		default:
			reason = runtime.ErrBrowserStreamDisconnected
		}
	}
	_ = c.sendNotification("browser/closed", &runtimeprotocol.BrowserClosedParams{AttachmentID: id, Reason: reason.Error()})
}
