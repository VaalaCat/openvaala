package runtimeserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/VaalaCat/openvaala/internal/desktopwire"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/mcpclient"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/telemetry"
	"github.com/VaalaCat/openvaala/pkg/utils/syncmap"
	"github.com/VaalaCat/openvaala/pkg/world"
	"github.com/VaalaCat/openvaala/pkg/worldprotocol"
	"github.com/google/uuid"
)

// serverConnection 是已认证的 RPC 连接在服务端的运行记录，生命周期与连接相同：
// 读任务是唯一读连接的任务，把帧交给请求主循环串行处理；writer 是唯一写连接的任务；订阅转发任务把 Runtime 事件翻译为通知交给 writer。
type serverConnection struct {
	server                  *runtimeServerImpl
	token                   string
	disconnectAfterResponse context.CancelFunc
	conn                    RuntimeMessageConn
	runtime                 runtime.Runtime
	configuration           Configuration
	worldRunning            runtimeprotocol.WorldRunning
	worldNode               world.WorldNode
	worldServer             worldprotocol.Admin
	worldIdentityPath       string
	restartRequests         chan<- ServeRestartRequest
	restartAfterResponse    *ServeRestartRequest
	worldConfigWrite        chan struct{}
	modelCatalog            ModelCatalog
	// serverID 是 initialize 返回给客户端的 serve 标识。
	serverID string
	// sessionCaller 是会话 Token 绑定的身份；操作者连接为空。
	sessionCaller *sessionCaller

	// outgoingByPriority 保存待写消息，同一级按入队顺序写出。
	outgoingByPriority [4]chan outgoingFrame
	// isInitialized 这个连接是否已经 initialize 成功？只由请求主循环读写。
	isInitialized bool
	// tasksAfterResponse 保存当前请求登记的订阅转发和延后回复任务；普通响应先入队。
	tasksAfterResponse []func()
	// subscriptions 是本连接的订阅：键包含种类；目标订阅包含对话与 Session，全局订阅不带目标。
	subscriptions syncmap.SyncMap[subscriptionKey, *connectionSubscription]
	// connectionCtx 是 Run 的 ctx，即连接的生命周期；转发给客户端的 MCP 消息没有调用方 ctx，用它发送，连接结束时发送立即返回。
	// 由 Run 在启动任何任务之前设置，之后只读。
	connectionCtx    context.Context
	cancelConnection context.CancelCauseFunc
	connectionID     string
	// clientExecutors 记录本连接在每个对话登记的 Executor ID。各对话的请求在同一队列，Run 等请求退出后注销。
	clientExecutors syncmap.SyncMap[defs.ConversationID, string]
	// requestTails 保存每个排队键的最后一个请求完成信号。
	requestTails syncmap.SyncMap[requestOrderKey, chan struct{}]
	// clientMCPStreams 是还没结束的转发流：stream_id 对应所属 server 的转发传输，客户端发来的消息按它分发；
	// 流由 clientMCPSender 在连接和断开时登记与移除，客户端发来 clientMCP/closed 或连接结束时也移除。
	clientMCPStreams syncmap.SyncMap[string, mcpclient.RelayTransport]
	// terminalAttachments 是本连接接入的终端，键是 terminal_id：terminal/open 和 terminal/attach 登记，终端结束或被新的接入替换时移除；
	// 接入的 ctx 派生自 connectionCtx，转发任务在 tasks 里，连接结束时随之取消并由 Run 等待，终端进程不受影响。
	terminalAttachments syncmap.SyncMap[string, *terminalAttachment]
	// browserAttachments 按接入 ID 保存本连接的浏览器串流。
	browserAttachments syncmap.SyncMap[string, *browserAttachment]
	// desktopStreams 按流号登记本连接的桌面接入。
	desktopStreams syncmap.SyncMap[uint32, *desktopStream]
	desktopPreview atomic.Pointer[desktopwire.PreviewConnection]
	// nextStreamID 由请求主循环为每次浏览器或桌面接入递增。
	nextStreamID uint32
	// tasks 是读任务、writer、各订阅转发任务与终端接入转发任务；Run 返回前等待。
	tasks sync.WaitGroup
}

const (
	// maxFrameBytes 是服务端单帧读取上限，容纳 4 MiB 文件经 JSON 转义后的保存请求。
	// prompt 中的 <、>、& 经 JSON 转义后可能变长，超过上限的请求由 runtimeclient 拒绝。
	maxFrameBytes = 32 << 20
	// incomingBufferSize 是读任务已读、请求主循环还没取走的帧数上限；满了读任务就停在交帧上，不再读新帧。
	incomingBufferSize       = 4
	serverMessageIdleTimeout = 60 * time.Second
	// clientExecutorReleaseTimeout 是连接结束时向 Runtime 注销客户端执行环境的等待上限，所有对话共用。
	clientExecutorReleaseTimeout = 5 * time.Second
)

// newServerConnection 创建协议连接的处理实例。
func newServerConnection(conn RuntimeMessageConn, server *runtimeServerImpl, caller *sessionCaller) *serverConnection {
	// 1. 填入连接配置，创建发送队列、连接 ID 和客户端执行环境登记表。
	opt := &server.opt
	return &serverConnection{
		server:            server,
		conn:              conn,
		runtime:           opt.Runtime,
		configuration:     opt.Configuration,
		worldRunning:      opt.WorldRunning,
		worldNode:         opt.WorldNode,
		worldServer:       opt.WorldServer,
		worldIdentityPath: opt.WorldIdentityPath,
		restartRequests:   opt.RestartRequests,
		worldConfigWrite:  server.worldConfigWrite,
		modelCatalog:      opt.ModelCatalog,
		serverID:          opt.ServerID,
		sessionCaller:     caller,
		outgoingByPriority: [4]chan outgoingFrame{
			make(chan outgoingFrame, 32),
			make(chan outgoingFrame, 16),
			make(chan outgoingFrame, 4),
			make(chan outgoingFrame, 4),
		},

		connectionID: uuid.NewString(),
	}
}

// Run 运行连接的读写和请求处理，返回连接结束的原因。
func (c *serverConnection) Run(ctx context.Context) (closeReason error) {
	// 1. 创建带结束原因的连接上下文；退出时取消连接，等请求与转发收尾，再注销客户端执行环境。
	ctx, cancel := context.WithCancelCause(ctx)
	c.connectionCtx = ctx
	c.cancelConnection = cancel
	defer func() {
		cancel(closeReason)
		c.browserAttachments.Range(func(id string, a *browserAttachment) bool {
			c.browserAttachments.Delete(id)
			_ = a.stream.Close()
			return true
		})
		c.desktopStreams.Range(func(id uint32, stream *desktopStream) bool {
			c.desktopStreams.Delete(id)
			c.server.desktopStreams.Delete(stream.desktopID)
			return true
		})
		c.tasks.Wait()
		c.releaseClientExecutors(ctx)
	}()
	// 2. 启动写出和读帧任务；返回第一个使连接结束的原因。
	c.tasks.Go(func() {
		cancel(c.writeOutgoing(ctx))
	})
	frames := make(chan receivedFrame, incomingBufferSize)
	c.tasks.Go(func() {
		defer close(frames)
		cancel(c.readFrames(ctx, frames))
	})
	// 3. 串行处理请求，返回最先发生的取消原因；没有取消原因时返回读错误。
	readErr := c.handleRequest(ctx, frames)
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	return readErr
}

// handleRequest 按帧到达顺序串行处理请求。
func (c *serverConnection) handleRequest(ctx context.Context, frames <-chan receivedFrame) error {
	// 1. 处理请求并入队响应，入队失败时返回取消原因。
	for frame := range frames {
		response := c.handleFrame(ctx, &frame)
		if c.restartAfterResponse != nil || c.disconnectAfterResponse != nil {
			written := make(chan struct{})
			select {
			case c.outgoingByPriority[0] <- outgoingFrame{message: response, written: written}:
				select {
				case <-written:
				case <-ctx.Done():
				}
			case <-ctx.Done():
			}
			if c.disconnectAfterResponse != nil {
				c.disconnectAfterResponse()
			} else {
				c.restartRequests <- *c.restartAfterResponse
			}
			return nil
		}
		var written chan struct{}
		if response != nil {
			if frame.request.Method == "desktop/attach" || frame.request.Method == "desktop/join" {
				written = make(chan struct{})
			}
			select {
			case c.outgoingByPriority[0] <- outgoingFrame{message: response, written: written}:
			case <-ctx.Done():
				return context.Cause(ctx)
			}
		}
		// 2. 桌面任务等回复写出再开始；请求循环继续读取。
		for _, task := range c.tasksAfterResponse {
			if written == nil {
				c.tasks.Go(task)
				continue
			}
			c.tasks.Go(func() {
				select {
				case <-written:
					task()
				case <-ctx.Done():
				}
			})
		}
		c.tasksAfterResponse = nil
	}
	// 3. 读帧通道关闭（读任务因 ctx 结束退出，没交出读错误）时返回连接取消原因。
	return context.Cause(ctx)
}

// readFrames 读取连接消息，就地回复心跳，其余帧交给请求循环。
func (c *serverConnection) readFrames(ctx context.Context, frames chan<- receivedFrame) error {
	lastReceivedAt := time.Now()
	for {
		// 1. 从上一条完整消息开始计时，到期结束连接。
		readCtx, cancel := context.WithDeadline(ctx, lastReceivedAt.Add(serverMessageIdleTimeout))
		payload, err := c.conn.ReadMessage(readCtx)
		cancel()
		if err != nil {
			return fmt.Errorf("read frame: %w", err)
		}
		lastReceivedAt = time.Now()
		// 2. 桌面段直接投递；非法段和未知流不进入 JSON 解析。
		if len(payload) != 0 && payload[0] == runtimeprotocol.MuxVersion {
			frame, err := runtimeprotocol.DecodeMuxFrame(payload)
			if err == nil && frame.Kind == runtimeprotocol.StreamKindDesktop && frame.StreamID != 0 &&
				len(frame.Payload) > 0 && len(frame.Payload) <= runtimeprotocol.MaxDesktopStreamPayload {
				if stream, ok := c.desktopStreams.Load(frame.StreamID); ok {
					stream.deliver(frame.Payload)
				}
			} else if err == nil && frame.Kind == runtimeprotocol.StreamKindDesktopPreview && frame.StreamID == 1 && len(frame.Payload) == 0 {
				if preview := c.desktopPreview.Load(); preview != nil {
					preview.Acknowledge()
				}
			}
			continue
		}
		// 3. 已鉴权连接的心跳直接进入写队列，不占用业务请求循环。
		var frame receivedFrame
		frame.decodeErr = json.Unmarshal(payload, &frame.request)
		if frame.decodeErr == nil && frame.request.Method == runtimeprotocol.PingMethod {
			if len(frame.request.ID) != 0 && !c.send(ctx, &runtimeprotocol.JSONRPCMessage{ID: frame.request.ID, Result: &runtimeprotocol.EmptyResult{}}) {
				return context.Cause(ctx)
			}
			continue
		}
		// 4. 按顺序交出业务帧，上下文结束时停止交付。
		select {
		case frames <- frame:
		case <-ctx.Done():
			return context.Cause(ctx)
		}
	}
}

// handleFrame 分发请求或通知，生成响应。
func (c *serverConnection) handleFrame(ctx context.Context, frame *receivedFrame) *runtimeprotocol.JSONRPCMessage {
	// 1. JSON 解析失败时返回协议错误。
	if frame.decodeErr != nil {
		return newErrorResponse(nullID, newJSONRPCError(runtimeprotocol.ErrorCodeParse, "parse error"))
	}
	request := &frame.request
	// 2. 没有 ID 且带方法时按通知处理；其他缺 ID 或方法的帧返回无效请求。
	if len(request.ID) == 0 && request.Method != "" {
		c.handleNotification(ctx, request)
		return nil
	}
	if len(request.ID) == 0 || request.Method == "" {
		id := request.ID
		if len(id) == 0 {
			id = nullID
		}
		return newErrorResponse(id, newJSONRPCError(runtimeprotocol.ErrorCodeInvalidRequest, "request requires id and method"))
	}
	// 3. 创建 RPC 遥测，分发方法并返回带原请求 ID 的结果或协议错误。
	ctx, recorder := telemetry.StartRPCServer(ctx, c.getTelemetryMethod(request.Method), request.Method, getRPCRequestID(request.ID))
	response := func(result any, err error) *runtimeprotocol.JSONRPCMessage {
		if err != nil {
			protocolErr := getJSONRPCError(err)
			recorder.End(protocolErr.Code, err)
			return &runtimeprotocol.JSONRPCMessage{ID: request.ID, Error: protocolErr}
		}
		recorder.End(0, nil)
		return &runtimeprotocol.JSONRPCMessage{ID: request.ID, Result: result}
	}
	result, err := c.dispatchRequest(ctx, request.Method, request.Params)
	var deferred orderedResponse
	switch result := result.(type) {
	case orderedResponse:
		deferred = result
	case deferredResponse:
		deferred.wait = result
	default:
		return response(result, err)
	}
	c.startRequestTask(ctx, deferred.key, func() func() {
		result, err := deferred.wait()
		if followed, ok := result.(responseWithForwarder); ok {
			c.send(ctx, response(followed.result, err))
			return followed.forward
		}
		c.send(ctx, response(result, err))
		return nil
	})
	return nil
}

// startRequestTask 按键串行执行请求；转发事件不占用请求队列。
func (c *serverConnection) startRequestTask(ctx context.Context, key requestOrderKey, task func() func()) {
	// 1. 主循环按收帧顺序登记各键的最后一个任务。
	var previous, finished chan struct{}
	if key != (requestOrderKey{}) {
		finished = make(chan struct{})
		previous, _ = c.requestTails.Swap(key, finished)
	}
	c.tasks.Go(func() {
		// 2. 在连接任务中等待前一项，完成后释放下一项并删除空队列。
		forward := func() func() {
			if finished != nil {
				defer func() {
					close(finished)
					c.requestTails.DeleteIf(key, func(tail chan struct{}) bool { return tail == finished })
				}()
			}
			if previous != nil {
				select {
				case <-previous:
				case <-ctx.Done():
					return nil
				}
			}
			if ctx.Err() != nil && finished != nil {
				return nil
			}
			return task()
		}()
		if forward != nil {
			forward()
		}
	})
}

// handleNotification 将客户端通知交给本连接的 MCP、浏览器或终端接入。
func (c *serverConnection) handleNotification(ctx context.Context, request *runtimeprotocol.JSONRPCRequest) {
	if c.sessionCaller != nil && (request.Method != "terminal/input" || c.authorizeSessionMethod(ctx, request.Method, request.Params) != nil) {
		return
	}
	// 1. 按方法解析并交付；流已结束或本连接没有接入该终端时丢弃通知，未知方法和无效参数记 Warn。
	switch request.Method {
	case "browser/send":
		var params runtimeprotocol.BrowserMessageParams
		if json.Unmarshal(request.Params, &params) != nil {
			return
		}
		if a, ok := c.browserAttachments.Load(params.AttachmentID); ok {
			_ = a.stream.Send(ctx, params.Payload)
		}
	case "clientMCP/message":
		var params runtimeprotocol.ClientMCPMessageParams
		if err := json.Unmarshal(request.Params, &params); err != nil {
			telemetry.GetLogger(ctx).Warn("notification dropped", "rpc.method", request.Method, "error", err)
			return
		}
		if transport, found := c.clientMCPStreams.Load(params.StreamID); found {
			transport.DeliverMessage(params.StreamID, params.Message)
		}
	case "clientMCP/closed":
		var params runtimeprotocol.ClientMCPClosedParams
		if err := json.Unmarshal(request.Params, &params); err != nil {
			telemetry.GetLogger(ctx).Warn("notification dropped", "rpc.method", request.Method, "error", err)
			return
		}
		transport, found := c.clientMCPStreams.LoadAndDelete(params.StreamID)
		if !found {
			return
		}
		var reason error
		if params.Error != "" {
			reason = errors.New(params.Error)
		}
		transport.DeliverClosed(params.StreamID, reason)
	case "terminal/input":
		var params runtimeprotocol.TerminalInputParams
		if err := json.Unmarshal(request.Params, &params); err != nil {
			telemetry.GetLogger(ctx).Warn("notification dropped", "rpc.method", request.Method, "error", err)
			return
		}
		if attachment, found := c.terminalAttachments.Load(params.TerminalID); found {
			attachment.handleInput(params.Data)
		}
	case "terminal/resize":
		var params runtimeprotocol.TerminalResizeParams
		if err := json.Unmarshal(request.Params, &params); err != nil {
			telemetry.GetLogger(ctx).Warn("notification dropped", "rpc.method", request.Method, "error", err)
			return
		}
		if attachment, found := c.terminalAttachments.Load(params.TerminalID); found {
			attachment.handleResize(params.Rows, params.Cols)
		}
	default:
		telemetry.GetLogger(ctx).Warn("notification dropped", "rpc.method", request.Method, "reason", "unsupported method")
	}
}

// getTelemetryMethod 返回遥测使用的方法名。
func (c *serverConnection) getTelemetryMethod(method string) string {
	// 1. 已注册方法返回原名，其他方法归入 RPCMethodOther。
	if _, found := openvaalaMethods[method]; !found {
		return telemetry.RPCMethodOther
	}
	return method
}

// dispatchRequest 检查初始化状态，再按方法表调用请求处理函数。
func (c *serverConnection) dispatchRequest(ctx context.Context, method string, params json.RawMessage) (any, error) {
	// 1. 拒绝重复初始化或初始化前的其他方法。
	if method == runtimeprotocol.InitializeMethod && c.isInitialized {
		return nil, newJSONRPCError(runtimeprotocol.ErrorCodeInvalidRequest, "already initialized")
	}
	if method != runtimeprotocol.InitializeMethod && !c.isInitialized {
		return nil, newJSONRPCError(runtimeprotocol.ErrorCodeInvalidRequest, "not initialized")
	}
	// 2. 会话连接先检查授权，再查找处理函数。
	if c.sessionCaller != nil {
		if err := c.authorizeSessionMethod(ctx, method, params); err != nil {
			return nil, err
		}
	}
	handler, found := openvaalaMethods[method]
	if !found {
		return nil, newJSONRPCError(runtimeprotocol.ErrorCodeMethodNotFound, "method not found: "+method)
	}
	// 3. 调用处理函数，initialize 成功后记录已初始化。
	result, err := handler.handle(ctx, c, params)
	if err == nil && method == runtimeprotocol.InitializeMethod {
		c.isInitialized = true
	}
	if protocolErr, ok := err.(*runtimeprotocol.JSONRPCError); ok &&
		protocolErr.Code == runtimeprotocol.ErrorCodeInvalidParams && protocolErr.Data == nil &&
		strings.HasPrefix(method, "world/") {
		protocolErr.Data = &runtimeprotocol.JSONRPCErrorData{Code: "invalid_arguments"}
	}
	return result, err
}

// authorizeSessionMethod 检查方法、绑定对话和目标会话。
func (c *serverConnection) authorizeSessionMethod(ctx context.Context, method string, params json.RawMessage) error {
	if method == "config/getWorld" || method == "config/setWorld" {
		return errors.New("world settings require operator token")
	}

	// 1. 每次调用都按来源记录确认身份，转出后已连接的客户端也收到跳转错误。
	source, err := c.runtime.GetSession(ctx, c.sessionCaller.conversationID, c.sessionCaller.sessionID)
	if err != nil {
		return errSessionPermissionDenied
	}
	if source.DetachedConversationID != "" {
		target, err := c.runtime.GetConversation(ctx, &runtime.GetConversationRequest{ConversationID: source.DetachedConversationID})
		if err != nil {
			return err
		}
		return conversation.NewSessionDetachedError(target)
	}
	// 2. 查方法授权范围，拒绝未放行的方法。
	scope, found := scopedOpenVaalaMethods[method]
	if !found {
		return errSessionPermissionDenied
	}
	if scope == sessionMethodGlobal {
		return nil
	}
	// 3. 核对对话；可省略对话的方法使用令牌绑定的对话。
	var target runtimeprotocol.SessionParams
	if len(params) > 0 {
		if err := json.Unmarshal(params, &target); err != nil {
			return newJSONRPCError(runtimeprotocol.ErrorCodeInvalidParams, err.Error())
		}
	}
	if scope == sessionMethodBoundConversation && target.ConversationID == "" {
		return nil
	}
	if target.ConversationID != c.sessionCaller.conversationID {
		if method == "session/send" {
			return source.WithDetachOriginHint(errSessionPermissionDenied)
		}
		return errSessionPermissionDenied
	}
	if scope == sessionMethodConversation || scope == sessionMethodBoundConversation {
		return nil
	}
	// 4. 检查目标是否是调用会话的后代。
	allowed, err := c.runtime.IsSessionDescendant(ctx, target.ConversationID, c.sessionCaller.sessionID, target.SessionID)
	if err != nil {
		return err
	}
	if !allowed {
		return errSessionPermissionDenied
	}
	return nil
}

// send 把消息加入发送队列，返回是否入队。
func (c *serverConnection) send(ctx context.Context, message *runtimeprotocol.JSONRPCMessage) bool {
	// 1. 入队成功返回 true，ctx 先结束时返回 false。
	select {
	case c.outgoingByPriority[0] <- outgoingFrame{message: message}:
		return true
	case <-ctx.Done():
		return false
	}
}

// sendNotification 使用连接上下文将通知加入发送队列。
func (c *serverConnection) sendNotification(method string, params any) error {
	// 1. 先检查连接是否结束，再发送通知；取消或入队失败时返回带连接结束原因的错误。
	if c.connectionCtx.Err() != nil || !c.send(c.connectionCtx, &runtimeprotocol.JSONRPCMessage{
		Method: method,
		Params: params,
	}) {
		return fmt.Errorf("send %s: %w", method, context.Cause(c.connectionCtx))
	}
	return nil
}

// startAfterResponse 登记当前响应入队后启动的后台任务。
func (c *serverConnection) startAfterResponse(task func()) {
	// 1. 将任务追加到当前请求的响应后任务列表。
	c.tasksAfterResponse = append(c.tasksAfterResponse, task)
}

// writeOutgoing 按优先级逐条写出消息，并通知等待写入的调用方。
func (c *serverConnection) writeOutgoing(ctx context.Context) error {
	for {
		// 1. 按优先级取一条待发消息，队列全空时等待。
		if ctx.Err() != nil {
			return nil
		}
		var frame outgoingFrame
		for _, queue := range c.outgoingByPriority {
			select {
			case frame = <-queue:
				goto writeFrame
			default:
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case frame = <-c.outgoingByPriority[0]:
		case frame = <-c.outgoingByPriority[1]:
		case frame = <-c.outgoingByPriority[2]:
		case frame = <-c.outgoingByPriority[3]:
		}
	writeFrame:
		// 2. 编码消息；通知无法编码时记 Warn 并丢弃，响应无法编码时改为 -32000 错误响应。
		message := frame.message
		payload := frame.payload
		var err error
		if payload == nil {
			payload, err = json.Marshal(message)
		}
		if err != nil {
			if message.ID == nil {
				telemetry.GetLogger(ctx).Warn("notification dropped", "rpc.method", message.Method, "error", err)
				continue
			}
			payload, _ = json.Marshal(newErrorResponse(message.ID, err))
		}
		// 3. 按多路头标记选择传输方式，并通知等待写入的调用方。
		if payload[0] == runtimeprotocol.MuxVersion && payload[1]&runtimeprotocol.MuxFlagNoCompress != 0 {
			err = c.conn.WriteMessageRaw(ctx, payload)
		} else {
			err = c.conn.WriteMessage(ctx, payload)
		}
		if err != nil {
			return fmt.Errorf("write message: %w", err)
		}
		if frame.written != nil {
			close(frame.written)
		}
	}
}

// registerSubscription 登记连接内的订阅，返回订阅上下文和登记记录。
func (c *serverConnection) registerSubscription(ctx context.Context, key subscriptionKey) (context.Context, *connectionSubscription, error) {
	// 1. 从连接上下文创建可取消订阅和转发完成通道。
	subscriptionCtx, cancel := context.WithCancel(ctx)
	registration := &connectionSubscription{
		cancel:        cancel,
		forwarderDone: make(chan struct{}),
	}
	// 2. 按目标登记，重复订阅时取消新上下文并返回 already subscribed。
	if _, loaded := c.subscriptions.LoadOrStore(key, registration); loaded {
		cancel()
		return nil, nil, newJSONRPCError(runtimeprotocol.ErrorCodeInvalidRequest, "already subscribed")
	}
	return subscriptionCtx, registration, nil
}

// cancelSubscription 取消已启动转发的订阅，等待转发任务结束。
func (c *serverConnection) cancelSubscription(ctx context.Context, key subscriptionKey) {
	// 1. 移除订阅登记，不存在时直接返回。
	registration, found := c.subscriptions.LoadAndDelete(key)
	if !found {
		return
	}
	// 2. 取消订阅，等待转发任务将剩余通知和 subscription/closed 入队后结束；连接结束时停止等待。
	registration.cancel()
	select {
	case <-registration.forwarderDone:
	case <-ctx.Done():
	}
}

// removeSubscription 移除指定登记并取消订阅。
func (c *serverConnection) removeSubscription(key subscriptionKey, registration *connectionSubscription) {
	// 1. 仅删除仍为该订阅的登记，保留同目标的新订阅，再取消旧上下文，不等待转发任务。
	c.subscriptions.DeleteIf(key, func(registered *connectionSubscription) bool { return registered == registration })
	registration.cancel()
}

// newClientMCPTransport 创建经本连接转发指定客户端 MCP server 消息的传输。
func (c *serverConnection) newClientMCPTransport(serverID string) mcpclient.RelayTransport {
	// 1. 创建消息发送者和转发传输，发送者在连接时登记 stream_id。
	sender := &clientMCPSender{connection: c}
	sender.transport = mcpclient.NewRelayTransport(mcpclient.NewRelayTransportOpt(serverID, sender))
	return sender.transport
}

// releaseClientExecutors 释放本连接的 MCP 转发并注销客户端执行环境。
func (c *serverConnection) releaseClientExecutors(ctx context.Context) {
	// 1. 以连接取消原因为错误，移除并结束全部转发流，使进行中的工具调用失败。
	reason := fmt.Errorf("client connection closed: %w", context.Cause(ctx))
	c.clientMCPStreams.Range(func(streamID string, transport mcpclient.RelayTransport) bool {
		c.clientMCPStreams.Delete(streamID)
		transport.DeliverClosed(streamID, reason)
		return true
	})
	// 2. 创建不随连接取消的限时上下文，所有对话共用移除时限。
	removeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), clientExecutorReleaseTimeout)
	defer cancel()
	// 3. 逐个注销本连接登记的执行环境；Runtime 停止和对话未打开的错误忽略，其余记 Warn。
	c.clientExecutors.Range(func(conversationID defs.ConversationID, executorID string) bool {
		err := c.runtime.SetClientExecutor(removeCtx, &runtime.SetClientExecutorRequest{
			ConversationID: conversationID,
			ConnectionID:   c.connectionID,
			ExecutorID:     executorID,
		})
		if err != nil && !errors.Is(err, runtime.ErrConversationNotOpen) && !errors.Is(err, runtime.ErrRuntimeStopped) {
			telemetry.GetLogger(ctx).Warn("remove client executor failed", "gen_ai.conversation.id", string(conversationID), "executor_id", executorID, "error", err)
		}
		return true
	})
}

// clientMCPSender 保存一次客户端 MCP server 登记对应的连接和传输，向客户端发送转发通知。
// 同一 server 可在多个对话登记，各次登记分别保存 sender；每次连接的 stream_id 对应各自的传输。
type clientMCPSender struct {
	connection *serverConnection
	transport  mcpclient.RelayTransport
}

// SendMCPConnect 登记转发流并通知客户端连接 MCP server。
func (s *clientMCPSender) SendMCPConnect(streamID, serverID string) error {
	// 1. 先登记 stream_id 对应传输，再发送连接通知；发送失败时撤销登记。
	s.connection.clientMCPStreams.Store(streamID, s.transport)
	err := s.connection.sendNotification("clientMCP/connect", &runtimeprotocol.ClientMCPConnectParams{
		StreamID: streamID,
		ServerID: serverID,
	})
	if err != nil {
		s.connection.clientMCPStreams.Delete(streamID)
	}
	return err
}

// SendMCPMessage 将转发流的一条 MCP 消息通知客户端。
func (s *clientMCPSender) SendMCPMessage(streamID string, message json.RawMessage) error {
	// 1. 发送 stream_id 和完整 MCP JSON 消息。
	return s.connection.sendNotification("clientMCP/message", &runtimeprotocol.ClientMCPMessageParams{
		StreamID: streamID,
		Message:  message,
	})
}

// SendMCPDisconnect 移除转发流登记并通知客户端断开。
func (s *clientMCPSender) SendMCPDisconnect(streamID string) error {
	// 1. 移除 stream_id，发送断开通知；后续迟到消息丢弃。
	s.connection.clientMCPStreams.Delete(streamID)
	return s.connection.sendNotification("clientMCP/disconnect", &runtimeprotocol.ClientMCPDisconnectParams{StreamID: streamID})
}
