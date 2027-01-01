package world

import (
	"context"
	"encoding/json"

	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/executor"
)

type sendToolArgs struct {
	*MessageRunOptions
	To       string `json:"to" jsonschema:"description=目标地址，来自 list_world_peers（节点地址或节点下的开放目标）；沿 thread_id 追问时仍须填对应目标"`
	Message  string `json:"message" jsonschema:"description=发送给远端的消息正文（非空）"`
	ThreadID string `json:"thread_id,omitempty" jsonschema:"description=可选；填入已有 thread_id 以在原远端对话继续追问，省略时开启新线程"`
	Subject  string `json:"subject,omitempty" jsonschema:"description=可选；新线程的简短主题"`
	Wait     bool   `json:"wait,omitempty" jsonschema:"default=true,description=是否在本轮等待远端回复，默认 true；设为 false 立即返回，后续用 get_world_message 查状态"`
}

type getToolArgs struct {
	MessageID string `json:"message_id,omitempty" jsonschema:"description=单条消息 ID（来自 send_world_message）；与 thread_id 至少填一个，同时传入时优先"`
	ThreadID  string `json:"thread_id,omitempty" jsonschema:"description=线程 ID；未传 message_id 时返回本对话在该线程发出的全部消息"`
}

type listPeersTool struct {
	*executor.BaseTool[struct{}]
	node *worldNodeImpl
}
type sendMessageTool struct {
	*executor.BaseTool[sendToolArgs]
	node           *worldNodeImpl
	conversationID string
}
type getMessageTool struct {
	*executor.BaseTool[getToolArgs]
	node           *worldNodeImpl
	conversationID string
}

type inspectPeerTool struct {
	*executor.BaseTool[InspectNodeRequest]
	node *worldNodeImpl
}

type readConversationTool struct {
	*executor.BaseTool[readConversationToolArgs]
	node           *worldNodeImpl
	conversationID defs.ConversationID
}

type interruptSessionTool struct {
	*executor.BaseTool[interruptSessionToolArgs]
	node           *worldNodeImpl
	conversationID defs.ConversationID
}

type readConversationToolArgs struct {
	ThreadID       string              `json:"thread_id,omitempty" jsonschema:"description=定位方式 1：本对话与远端通信产生的 thread_id（自动定位该线程绑定的远端会话，session_id 不生效）"`
	To             string              `json:"to,omitempty" jsonschema:"description=定位方式 2：远端节点地址（须与 conversation_id 同传）"`
	ConversationID defs.ConversationID `json:"conversation_id,omitempty" jsonschema:"description=定位方式 2：远端对话 ID（来自 inspect_world_peer，须与 to 同传）"`
	SessionID      defs.SessionID      `json:"session_id,omitempty" jsonschema:"description=可选；仅在按 to + conversation_id 定位时生效，指定要读取的远端 SessionID，省略时读主会话"`
	Cursor         uint64              `json:"cursor,omitempty" jsonschema:"description=分页游标；省略或 0 从最新历史开始，续读传入上次返回的 next_cursor"`
	Limit          int                 `json:"limit,omitempty" jsonschema:"description=每页最多返回的 Item 条数"`
}

type interruptSessionToolArgs struct {
	ThreadID       string              `json:"thread_id,omitempty" jsonschema:"description=定位方式 1：本对话与远端通信产生的 thread_id（中断该线程绑定的远端会话，session_id 不生效）"`
	To             string              `json:"to,omitempty" jsonschema:"description=定位方式 2：远端节点地址（须与 conversation_id 同传）"`
	ConversationID defs.ConversationID `json:"conversation_id,omitempty" jsonschema:"description=定位方式 2：远端对话 ID（来自 inspect_world_peer，须与 to 同传）"`
	SessionID      defs.SessionID      `json:"session_id,omitempty" jsonschema:"description=可选；仅在按 to + conversation_id 定位时生效，指定要中断的远端 SessionID，省略时中断主会话"`
}

// GetTools 为调用方对话绑定联系人、发信与查询工具。
func (n *worldNodeImpl) GetTools(_ context.Context, conversationID defs.ConversationID) ([]executor.Tool, error) {
	// 1. 由参数结构生成工具 schema，来源对话只从绑定信息取得。
	list, err := executor.NewBaseTool[struct{}](&executor.BaseToolOpt{
		Name:          "list_world_peers",
		CodeModeUsage: defs.CodeModeDisabled,
		Description:   "列出当前 World 网络中可见的远程联系人（其他 OpenVaala 节点或桥接的外部 Agent）、在线状态和开放目标说明。",
	})
	if err != nil {
		return nil, err
	}
	send, err := executor.NewBaseTool[sendToolArgs](&executor.BaseToolOpt{
		Name:          "send_world_message",
		CodeModeUsage: defs.CodeModeDisabled,
		Description:   "向远程联系人（节点或节点下的开放目标）发送消息、沿 thread_id 继续追问或转发任务。默认等待回复，对方离线时立即返回 pending_offline。",
	})
	if err != nil {
		return nil, err
	}
	get, err := executor.NewBaseTool[getToolArgs](&executor.BaseToolOpt{
		Name:          "get_world_message",
		CodeModeUsage: defs.CodeModeDisabled,
		Description:   "按 message_id 或 thread_id 查询本对话发往远程联系人的消息状态和回复；两项至少填一个，同时传入时优先按 message_id 返回单条记录，仅传 thread_id 返回该线程发出的消息列表。",
	})
	if err != nil {
		return nil, err
	}
	// 2. 把查询和中断工具绑定到来源对话。
	inspect, err := executor.NewBaseTool[InspectNodeRequest](&executor.BaseToolOpt{
		Name:          "inspect_world_peer",
		CodeModeUsage: defs.CodeModeDisabled,
		Description:   "查询有控制权限的在线节点上的 Agent、模型、默认目录和本地对话。",
	})
	if err != nil {
		return nil, err
	}
	read, err := executor.NewBaseTool[readConversationToolArgs](&executor.BaseToolOpt{
		Name:          "read_world_conversation",
		CodeModeUsage: defs.CodeModeDisabled,
		Description:   "按本对话的 thread_id，或按远端 to 与 conversation_id，读取在线节点的会话与过程历史（两套定位方式二选一）。从最新向更早分页，传非零 next_cursor 继续。",
	})
	if err != nil {
		return nil, err
	}
	interrupt, err := executor.NewBaseTool[interruptSessionToolArgs](&executor.BaseToolOpt{
		Name:          "interrupt_world_session",
		CodeModeUsage: defs.CodeModeDisabled,
		Description:   "按本对话的 thread_id，或按远端 to 与 conversation_id，中断在线节点上指定 Session 的活动轮次。",
	})
	if err != nil {
		return nil, err
	}
	return []executor.Tool{
		&listPeersTool{list, n}, &sendMessageTool{send, n, string(conversationID)}, &getMessageTool{get, n, string(conversationID)},
		&inspectPeerTool{inspect, n}, &readConversationTool{read, n, conversationID}, &interruptSessionTool{interrupt, n, conversationID},
	}, nil
}

func (t *listPeersTool) Execute(ctx context.Context, call *defs.Item, _ chan<- *executor.ExecutionProgressEvent) *executor.ToolExecutionResult {
	// 1. 从节点循环读取当前可见的联系人。
	if _, err := t.ParseArguments(call.ToolCall.Arguments); err != nil {
		return toolResult(call, nil, &worldError{"invalid_arguments", err.Error()})
	}
	result, err := t.node.ListPeers(ctx)
	return toolResult(call, result, err)
}

func (t *sendMessageTool) Execute(ctx context.Context, call *defs.Item, _ chan<- *executor.ExecutionProgressEvent) *executor.ToolExecutionResult {
	// 1. 在绑定的来源对话下发送，移交等待时保留异步唤醒责任。
	args, err := t.ParseArguments(call.ToolCall.Arguments)
	if err != nil {
		return toolResult(call, nil, &worldError{"invalid_arguments", err.Error()})
	}
	outboundMessage, err := t.node.sendMessage(ctx, SendMessageRequest{
		To:                   args.To,
		Message:              args.Message,
		Subject:              args.Subject,
		ThreadID:             args.ThreadID,
		Wait:                 args.Wait,
		SourceConversationID: t.conversationID,
		SourceSessionID:      string(defs.GetSessionCtxMeta(ctx).SessionID),
		RunOptions:           args.MessageRunOptions,
	}, true)
	return toolResult(call, toolMessage(outboundMessage), err)
}

func (t *getMessageTool) Execute(ctx context.Context, call *defs.Item, _ chan<- *executor.ExecutionProgressEvent) *executor.ToolExecutionResult {
	// 1. 只返回绑定对话发出的消息。
	args, err := t.ParseArguments(call.ToolCall.Arguments)
	if err != nil {
		return toolResult(call, nil, &worldError{"invalid_arguments", err.Error()})
	}
	if args.MessageID != "" {
		outboundMessage, err := t.node.getMessage(ctx, args.MessageID, &t.conversationID)
		return toolResult(call, toolMessage(outboundMessage), err)
	}
	if args.ThreadID == "" {
		return toolResult(call, nil, &worldError{"invalid_arguments", "message_id or thread_id is required"})
	}
	outboundMessages, err := listRecords[WorldMessage](ctx, t.node.opt.Records, worldMessages, matchField("thread_id", args.ThreadID), matchField("conversation_id", t.conversationID), matchField("direction", string(WorldMessageDirectionOutbound)))
	return toolResult(call, outboundMessages, err)
}

func (t *inspectPeerTool) Execute(ctx context.Context, call *defs.Item, _ chan<- *executor.ExecutionProgressEvent) *executor.ToolExecutionResult {
	// 1. 按指定节点查询并返回同步结果。
	args, err := t.ParseArguments(call.ToolCall.Arguments)
	if err != nil {
		return toolResult(call, nil, &worldError{"invalid_arguments", err.Error()})
	}
	result, err := t.node.InspectPeer(ctx, *args)
	return toolResult(call, result, err)
}

func (t *readConversationTool) Execute(ctx context.Context, call *defs.Item, _ chan<- *executor.ExecutionProgressEvent) *executor.ToolExecutionResult {
	// 1. 将来源对话和分页位置交给节点查询。
	args, err := t.ParseArguments(call.ToolCall.Arguments)
	if err != nil {
		return toolResult(call, nil, &worldError{"invalid_arguments", err.Error()})
	}
	result, err := t.node.ReadConversation(ctx, ReadConversationRequest{
		ThreadID: args.ThreadID, To: args.To, ConversationID: args.ConversationID, SessionID: args.SessionID,
		Cursor: args.Cursor, Limit: args.Limit, SourceConversationID: t.conversationID,
	})
	return toolResult(call, result, err)
}

func (t *interruptSessionTool) Execute(ctx context.Context, call *defs.Item, _ chan<- *executor.ExecutionProgressEvent) *executor.ToolExecutionResult {
	// 1. 以来源对话定位线程，向目标 Session 请求中断。
	args, err := t.ParseArguments(call.ToolCall.Arguments)
	if err != nil {
		return toolResult(call, nil, &worldError{"invalid_arguments", err.Error()})
	}
	result, err := t.node.InterruptSession(ctx, InterruptSessionRequest{
		ThreadID: args.ThreadID, To: args.To, ConversationID: args.ConversationID, SessionID: args.SessionID,
		SourceConversationID: t.conversationID,
	})
	return toolResult(call, result, err)
}

func toolMessage(outboundMessage WorldMessage) map[string]string {
	// 1. 返回可继续追问的标识、状态与回复。
	result := map[string]string{"message_id": outboundMessage.MessageID, "thread_id": outboundMessage.ThreadID, "status": string(outboundMessage.Status)}
	if outboundMessage.Status == WorldMessageStatusReplied {
		result["reply"] = outboundMessage.ReplyBody
	}
	if outboundMessage.ErrorText != "" {
		result["error"] = outboundMessage.ErrorText
		result["error_code"] = outboundMessage.ErrorCode
	}
	return result
}

func toolResult(call *defs.Item, value any, err error) *executor.ToolExecutionResult {
	// 1. 保留工具调用标识并编码响应。
	result := &defs.ToolResult{CallID: call.ToolCall.CallID}
	if err == nil {
		result.Content, err = json.Marshal(value)
	}
	if err != nil {
		result.Error = &defs.ToolError{Code: ErrorCode(err), Message: err.Error()}
	}
	return &executor.ToolExecutionResult{Result: result}
}
