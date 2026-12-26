package runtimeserver

import (
	"context"
	"encoding/json"
	"reflect"

	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
)

// ── ServerConnection 运行记录 ──

// sessionCaller 保存握手验签后绑定到连接的会话身份。
type sessionCaller struct {
	conversationID defs.ConversationID
	sessionID      defs.SessionID
}

// ── ServerConnection 方法授权 ──

// sessionMethodScope 指定会话 Token 调用方法时允许的目标范围。
type sessionMethodScope string

const (
	sessionMethodGlobal            sessionMethodScope = "global"
	sessionMethodConversation      sessionMethodScope = "conversation"
	sessionMethodBoundConversation sessionMethodScope = "bound_conversation"
	sessionMethodDescendant        sessionMethodScope = "descendant"
)

// ── ServerConnection 接收帧与方法 ──

// receivedFrame 由连接读任务在收到非心跳帧时交给请求循环。
type receivedFrame struct {
	request   runtimeprotocol.JSONRPCRequest
	decodeErr error
}

// deferredResponse 在请求的串行操作完成后等待最终结果。
type deferredResponse func() (any, error)

// requestOrderKey 区分对话、文件、附件上传和终端的请求队列。
type requestOrderKey struct {
	conversationID defs.ConversationID
	fileExecutorID string
	filePath       string
	uploadID       string
	terminalID     string
}

type orderedResponse struct {
	key  requestOrderKey
	wait deferredResponse
}

// responseWithForwarder 保留响应先于该接入的通知入队的顺序。
type responseWithForwarder struct {
	result  any
	forward func()
}

// methodHandler 是一个方法的参数、结果类型和处理函数；类型与 runtimeprotocol.Methods 里同名方法登记的一致。
type methodHandler struct {
	// params 是方法参数结构体的类型，处理函数收到它的指针。
	params reflect.Type
	// result 是线上响应中的结果类型。
	result reflect.Type
	// handle 处理一个已通过初始化检查的请求，返回结果、延后回复任务或错误。
	handle func(ctx context.Context, connection *serverConnection, params json.RawMessage) (any, error)
}

// subscriptionKind 标识连接内的目标订阅、全局运行集合订阅或运行中终端列表订阅。
type subscriptionKind string

const (
	subscriptionKindTarget               subscriptionKind = "target"
	subscriptionKindRunningConversations subscriptionKind = "running_conversations"
	subscriptionKindTerminals            subscriptionKind = "terminals"
	subscriptionKindExecutor             subscriptionKind = "executor"
	subscriptionKindWorld                subscriptionKind = "world"
)

// subscriptionKey 标识连接内的订阅种类和目标：对话订阅的 sessionID 为空。
type subscriptionKey struct {
	kind           subscriptionKind
	conversationID defs.ConversationID
	sessionID      defs.SessionID
	executorID     string
}

// connectionSubscription 是一个订阅在连接里的登记。
type connectionSubscription struct {
	// cancel 取消订阅 ctx，Runtime 随之退订并关闭事件流。
	cancel context.CancelFunc
	// forwarderDone 在该订阅的转发任务结束时关闭；正常退订时，剩余通知与 subscription/closed 已入队。
	forwarderDone chan struct{}
}

// ── 本地 MCP 工具参数 ──

type setAgentOptionToolParams struct {
	SessionID defs.SessionID `json:"session_id" jsonschema:"要修改的后代外部会话 ID；来自 list_agents"`
	Kind      string         `json:"kind" jsonschema:"选项类型；来自 get_agent_options"`
	ID        string         `json:"id,omitempty" jsonschema:"后端的选项组 ID；kind 为 model 时可省略"`
	Value     string         `json:"value" jsonschema:"要设置的值；可选值来自 get_agent_options"`
}

type terminalOpenToolParams struct {
	ExecutorID string `json:"executor_id,omitempty" jsonschema:"终端使用的 Executor ID；省略时使用 local，不支持 virtual 和 memory"`
	Directory  string `json:"directory,omitempty" jsonschema:"终端工作目录；省略时使用所选 Executor 的默认目录"`
	Rows       uint16 `json:"rows,omitempty" jsonschema:"终端初始行数；省略时使用默认值"`
	Cols       uint16 `json:"cols,omitempty" jsonschema:"终端初始列数；省略时使用默认值"`
}

type terminalSendKeysToolParams struct {
	TerminalID string `json:"terminal_id" jsonschema:"目标终端 ID；来自 terminal_open 或 terminal_list"`
	Keys       string `json:"keys" jsonschema:"原样写入终端的按键文本；执行命令请在文本中包含换行"`
}

type terminalCaptureToolParams struct {
	TerminalID string `json:"terminal_id" jsonschema:"目标终端 ID；来自 terminal_open 或 terminal_list"`
	Lines      int    `json:"lines,omitempty" jsonschema:"读取最近的行数；省略或为 0 时读取全部保留输出"`
}

type searchSkillsToolParams struct {
	Query string `json:"query" jsonschema:"按不区分大小写的子串匹配名称和说明；传空字符串时返回全部 Skill"`
}

type getSkillToolParams struct {
	Name string `json:"name" jsonschema:"Skill 名称；来自 list_skills 或 search_skills"`
	File string `json:"file,omitempty" jsonschema:"Skill 目录内的相对文件路径，不能是符号链接；省略时读取 SKILL.md"`
}

// ServeRestartRequest 由已提交 World 设置的连接在写出响应后通知 serve 重启。
type ServeRestartRequest struct{ ArchiveWorldServer bool }

// outgoingFrame 是连接 writer 待写的帧，保存 World 设置的响应需要等待写出。
type outgoingFrame struct {
	// payload 是已编码并检查大小的浏览器事件。
	payload []byte
	message *runtimeprotocol.JSONRPCMessage
	written chan struct{}
}
