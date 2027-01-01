package conversation

import (
	"context"
	"errors"
	"sync/atomic"

	"github.com/VaalaCat/openvaala/pkg/agent"
	"github.com/VaalaCat/openvaala/pkg/dao"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/executor"
	"github.com/VaalaCat/openvaala/pkg/externalagent"
	"github.com/VaalaCat/openvaala/pkg/hook"
	"github.com/VaalaCat/openvaala/pkg/mcpclient"
	"github.com/VaalaCat/openvaala/pkg/session"
	"github.com/VaalaCat/openvaala/pkg/skill"
	"github.com/VaalaCat/openvaala/pkg/storage"

	"github.com/VaalaCat/openvaala/pkg/workspace"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ── Conversation 分叉错误 ──

var (
	// ErrForkBoundaryConflict 是 BeforeTurnID 和 LastTurnID 同时给了时 ForkConversation 返回的错误。
	ErrForkBoundaryConflict = errors.New("fork accepts at most one of before turn and last turn")
	// ErrForkTurnNotFound 是指定的轮次不在来源根 Session 里时 ForkConversation 返回的错误。
	ErrForkTurnNotFound = errors.New("fork turn was not found in the root session")
	// ErrNothingToFork 是截取点之前没有可复制的轮次时 ForkConversation 返回的错误。
	ErrNothingToFork = errors.New("nothing to fork before the requested turn")
)

// ── Conversation 配置错误 ──

// ErrInvalidExecutorSettings 是 Executor 设置或目录不合法时返回的错误：设置里新加了配置中没有的 Executor、
// 默认 Executor 不在 executor_ids 里、解析出的目录不存在或不是目录、要给 virtual Executor 换目录。
var ErrInvalidExecutorSettings = errors.New("invalid executor settings")

// ErrNoModelConfigured 是原生会话没有可选本机模型时返回的错误。
var ErrNoModelConfigured = errors.New("no model is configured; run openvaala to set up a model provider")

// ── Conversation 换配置错误 ──

var (
	// errConversationReconfiguring 是换配置时 Run 取消旧配置下 Session 共用 ctx 的原因；根 Session 因它退出时，对话不停止。
	errConversationReconfiguring = errors.New("conversation is reconfiguring")
	// errConfigChanged 是装配新配置期间对话已经换过一套配置时 Run 的回复；调用方收到后按最新的配置重新装配。
	errConfigChanged = errors.New("conversation config changed while the new one was assembled")
)

// ── Conversation 配置参数 ──

// ConversationDefinitions 保存本对话可用的 Agent、模型、Executor、MCP、hook 和共享 Skill 定义。
type ConversationDefinitions struct {
	// Revision 是 Runtime 发布这份定义的次序。
	Revision uint64
	// Agents 是本对话可使用的全部 Agent 定义；每个 Session 按持久化的 AgentName 选择其中一项。
	Agents []*agent.AgentDefinition
	// Models 是模型目录；各 Agent 的默认模型和摘要模型必须在其中。
	Models []*defs.ModelDefinition
	// MCPServers 是全部 MCP server 定义；对话只给本对话 Agent 会用到的建连接。
	MCPServers []*mcpclient.ServerDefinition
	// Hooks 是只读共享的 hook 定义；每套对话配置创建自己的运行实例。
	Hooks []*hook.HookDefinition
	// Executors 决定本对话能用哪些 Executor，不能为 nil，由 Runtime 保证；对话按自己的 Executor 设置从中选出可用的建执行环境。
	Executors executor.ExecutorProvider
	// ExtraTools 按对话提供不绑执行环境的附加 Agent 侧工具；nil 时不追加。
	ExtraTools executor.ToolProvider
	// Skills 是所有对话共用的 skill；和项目目录、主目录里的 skill 同名时，项目目录的优先，其次是这里的，主目录的最后。
	Skills []*skill.Skill
	// DisabledSkillNames 是全局关闭的 Skill 名称，包含尚未发现的名称。
	DisabledSkillNames []string
}

// ClientExecutorRegistration 是对话中一条连接登记的客户端执行环境；Servers 为空表示注销。
type ClientExecutorRegistration struct {
	ConnectionID string
	ExecutorID   string
	Description  string
	Servers      []ClientMCPServer
}

// ClientMCPServer 是客户端登记的一个 MCP server；客户端 MCP 一律是弱依赖，超时取 mcpclient 的默认值。
type ClientMCPServer struct {
	// ID 是这个 MCP server 的 ID，工具名里也用它。
	ID string
	// Transport 把请求转发给客户端那边的 MCP server。
	Transport mcp.Transport
}

// ── Conversation 输入参数 ──

// ErrSessionNotFound 表示指定的 Session 不属于此对话或不存在。
var ErrSessionNotFound = errors.New("session not found")

// ConversationInput 是应用交给对话内一个 Session 的输入。
type ConversationInput struct {
	// SessionID 为空时提交给根 Session。
	SessionID defs.SessionID
	// Mode 是提交方式，含义见 session.SessionInputMode。
	Mode session.SessionInputMode
	// From 是发送方，必须是用户或 Agent。
	From *defs.Address
	// Content 是消息内容，HandleInput 会复制一份。
	Content []*defs.Content
	// InputID 可选：目标 Session 重复接收同一 InputID 时返回首次的 ItemID。
	InputID defs.InputID
}

// ── Conversation 对外事件 ──

// ConversationEvent 是 Conversation.Run 发给调用方的事件，覆盖对话内全部 Session。
type ConversationEvent interface{ isConversationEvent() }

// ConversationSessionStarted 由 Conversation 在启动一个 Session 实例前发出：Run 启动根 Session、换配置后重启根 Session、
// spawn_agent 创建子 Session，或向已停止的 Session 投递消息时重启它。同一 Session 的其他事件都在它之后。
type ConversationSessionStarted struct {
	Restoring bool
	Session   defs.Session
	// LastSavedOrdinal 是启动前读到的这个 Session 日志的最新序号，之后写入的 Item 都以 SessionItemsSaved 到达。
	LastSavedOrdinal storage.Ordinal
}

func (*ConversationSessionStarted) isConversationEvent() {}

// ConversationSessionEvent 由 Conversation 在读取某个 Session 的事件流时逐条转发。
type ConversationSessionEvent struct {
	SessionID defs.SessionID
	Event     session.SessionEvent
}

func (*ConversationSessionEvent) isConversationEvent() {}

// ConversationSessionStopped 由 Conversation 在某个 Session.Run 返回、它的事件全部转发之后发出。
type ConversationSessionStopped struct {
	SessionID defs.SessionID
	// Err 是 Session.Run 的返回值。
	Err error
}

func (*ConversationSessionStopped) isConversationEvent() {}

// ConversationReconfigured 由 Conversation 在替换设置或定义、重启根 Session 成功后发出。
type ConversationReconfigured struct {
	// Models 是新配置的模型目录。
	Models map[defs.ModelRef]*defs.ModelDefinition
	// AgentDefaultModels 以 Agent 名为键，值是这个 Agent 的默认模型。
	AgentDefaultModels map[string]defs.ModelRef
	// ExecutorSettings 是新配置的 Executor 设置，已补上 local 目录。
	ExecutorSettings defs.ExecutorSettings
}

func (*ConversationReconfigured) isConversationEvent() {}

// ── Conversation 会话打开请求 ──

// sessionOpenRequested 由派活、投递或首次读取历史的调用方提交，让对话循环在当前配置下启动会话。
type sessionOpenRequested struct {
	record defs.Session
	spawn  *SpawnAgentParam
	reply  chan sessionOpenReply
}
type sessionOpenReply struct {
	instance session.Session
	err      error
}

// ── Conversation 运行状态 ──

// conversationExternalSession 随驱动实例持有首次恢复结果和已上报的详情；ready 由事件转发任务关闭。
type conversationExternalSession struct {
	// detaching 在取消单个驱动前设置；stopped 在两条父回报路径都已退出后关闭。
	detaching atomic.Bool
	cancel    context.CancelFunc
	stopped   chan struct{}
	externalagent.ExternalSession
	ready      chan struct{}
	restoreErr error
	state      atomic.Pointer[session.SessionExternalStateUpdated]
}

// conversationConfig 保存一套对话设置、定义、执行环境和 Skill，替换配置时整份换掉。
// Run 在启动这套配置的 Session 前填写 sessionsCtx、stopSessions，之后由 Run 和 Session 任务读取。
type conversationConfig struct {
	// hooks 保存本套配置使用的 hook 及工作区脚本拷贝记录。
	hooks hook.Hooks
	// settings 是这套配置的 Executor 设置，已补上 local 目录；换定义时沿用。
	settings defs.ExecutorSettings
	// definitions 是这套配置的定义；改设置时沿用。
	definitions *ConversationDefinitions
	// agentDefinitions 是按名称索引的 Agent 目录，这套配置下的全部 Session 共用。
	agentDefinitions map[string]*agent.AgentDefinition
	// models 是按引用索引的模型目录，这套配置下的全部 Session 共用。
	models map[defs.ModelRef]*defs.ModelDefinition
	// environments 是按 settings 建出的执行环境，第一个为默认，这套配置下的全部 Session 共用；
	// 它们的 MCP 连接由 Run 在换上这套配置时启动，换走或 Run 返回前停止。
	environments []executor.ExecutionEnvironment
	// executors 是装配时 GetExecutors 返回的列表，Session 详情从这里取种类。
	executors []executor.Executor
	// extraTools 是装配时加载的附加 Agent 侧工具，这套配置下的全部 Session 共用。
	extraTools []executor.Tool
	// workspaces 是这套配置建的全部工作区，只属于本对话；停掉这套执行环境后关闭，没换上就被丢弃的配置由丢弃方关闭。
	workspaces []workspace.Workspace
	// skills 是项目目录、definitions.Skills、主目录三段去重、排序后的全量 Skill，包含标记为禁用的项。
	skills []*skill.Skill
	// skillsSkippedOffline 表示装配时略过了断线的默认执行器。
	skillsSkippedOffline bool
	// sessionsCtx 是这套配置下全部 Session 共用的 ctx，派生自 Run 的 ctx。
	sessionsCtx context.Context
	// stopSessions 取消 sessionsCtx；换配置时以 errConversationReconfiguring 为原因调用。
	stopSessions context.CancelCauseFunc
}

// ── Conversation Run 请求 ──

// executorWorkspaceBorrowRequested 由 Executor 命令调用方提交，登记命令并借用当前配置的工作区。
type executorWorkspaceBorrowRequested struct {
	executorID string
	// isStream 是否是随对话关闭取消的串流？
	isStream bool
	reply    chan executorWorkspaceBorrowReply
}

type executorWorkspaceBorrowReply struct {
	work workspace.Workspace
	err  error
}

// configBaseRequested 由配置 setter 查询下一次装配使用的配置。
type configBaseRequested struct {
	reply chan *conversationConfig
}

// configChange 由 SetExecutorSettings 或 SetDefinitions 在新配置装配完成后交给 Run。
type configChange struct {
	// base 是装配时的最新配置；Run 收到时已有更新的配置，就回复 errConfigChanged 并关闭 next 的工作区。
	base *conversationConfig
	// next 是装配好的新配置。
	next *conversationConfig
	// deferIfBusy 为 true 时等待全部 Session 空闲再应用。
	deferIfBusy bool
	// reply 收 Run 的应用或暂存结果。
	reply chan configChangeReply
}

// configChangeReply 是 Run 对已装配配置的接收结果。
type configChangeReply struct {
	isPending bool
	err       error
}

// clientMCPChange 由 SetClientExecutor 提交给 Run，以更新客户端环境并返回实际登记结果。
type clientMCPChange struct {
	registration ClientExecutorRegistration
	reply        chan error
}

// ── Conversation 客户端环境运行状态 ──

type clientExecutorRun struct {
	connectionID string
	cancel       context.CancelFunc
}

// ── 协作工具参数 ──

// SpawnAgentParam 是 spawn_agent 的模型参数，创建一个直接子 Agent 并提交首个任务。
type SpawnAgentParam struct {
	InitialOptions  []defs.ExternalOptionSelection `json:"initial_options,omitempty" jsonschema_description:"外部子会话首次启动时选择的选项"`
	Labels          map[string]string              `json:"labels,omitempty" jsonschema_description:"会话标签的键值对"`
	Background      bool                           `json:"background,omitempty" jsonschema_description:"是否在默认会话列表中隐藏"`
	ExecutorID      string                         `json:"executor_id,omitempty" jsonschema_description:"外部子会话的执行位置"`
	Cwd             string                         `json:"cwd,omitempty" jsonschema_description:"外部子会话的工作目录"`
	NotifyOnFinish  *bool                          `json:"notify_on_finish,omitempty" jsonschema_description:"结束时是否通知父会话，默认为 true"`
	TaskName        string                         `json:"task_name" jsonschema:"description=用于识别子任务的简短名称,minLength=1"`
	Message         string                         `json:"message" jsonschema:"description=子任务目标、必要背景和预期交付物；父方活动 Turn 不会被继承，所需材料应写在这里,minLength=1"`
	ForkTurns       string                         `json:"fork_turns,omitempty" jsonschema:"description=继承已结束历史的范围：none 不继承；all 继承有效历史；正整数字符串最多选择最近 n 个 Turn。达到 n 后停止；先遇摘要则带上整份摘要并停止,default=none"`
	AgentName       string                         `json:"agent_name,omitempty" jsonschema:"description=子 Agent 使用的 Agent 名称，可选值见工具说明；省略时与当前 Agent 相同"`
	Model           string                         `json:"model,omitempty" jsonschema:"description=子 Agent 使用的模型，格式 provider_id/model_id，可选值见工具说明；省略时同一 Agent 继承你当前的模型，不同 Agent 使用它的默认模型"`
	ReasoningEffort string                         `json:"reasoning_effort,omitempty" jsonschema:"description=推理强度，必须是所选模型支持的取值；省略时沿用继承的强度或模型默认值"`
}

// SendMessageParam 是 send_message 的模型参数，向后代、直接父方或兄弟提交一次输入。
type SendMessageParam struct {
	SessionID defs.SessionID           `json:"session_id" jsonschema:"description=接收方 SessionID；可以是自己的后代、直接父方，或同一父 Agent 下的兄弟（list_agents 可查）,minLength=1"`
	Message   string                   `json:"message" jsonschema:"description=发送给接收方的任务、补充要求或信息,minLength=1"`
	Mode      session.SessionInputMode `json:"mode,omitempty" jsonschema:"description=normal 安排新 Turn，忙碌时排队；steer 补充活动 Turn，在模型边界读入，无可接收 Turn 时自动按 normal 安排,enum=normal,enum=steer,default=normal"`
	// Model 和 ReasoningEffort 只能用于后代；任一非空时先替换接收方的模型选择，再提交输入。
	Model           string `json:"model,omitempty" jsonschema:"description=只能给后代用：接收方改用的模型，格式 provider_id/model_id，可选值见 spawn_agent 的工具说明；省略时沿用它当前的模型"`
	ReasoningEffort string `json:"reasoning_effort,omitempty" jsonschema:"description=只能给后代用：推理强度，必须是接收方所用模型支持的取值；省略时沿用它当前的强度或模型默认值"`
}

// WaitAgentParam 是 wait_agent 的模型参数，等待当前 Turn 收到新的补充输入。
type WaitAgentParam struct {
	// WaitFor 为 subagent_result 时先检查运行后代；省略时沿用普通等待。
	WaitFor        string `json:"wait_for,omitempty" jsonschema:"description=派出子 Agent 后等它们时建议设为 subagent_result；若无未读补充且无后代正在运行则立即返回,enum=subagent_result"`
	TimeoutSeconds int    `json:"timeout_seconds,omitempty" jsonschema:"description=等待秒数；省略或 0 为 30。子任务耗时较长时可设大一些，最多 600 秒；超时不取消子任务，可以再等,minimum=0,maximum=600,default=30"`
}

// interruptAgentParam 是 interrupt_agent 的模型参数，指定要取消哪个后代 Session 的活动 Turn。
type interruptAgentParam struct {
	SessionID defs.SessionID `json:"session_id" jsonschema:"description=要中断当前 Turn 的后代 SessionID,minLength=1"`
}

// ListAgentsParam 指定会话列表过滤；SinceHours 为零时包括全部时间。
type ListAgentsParam struct {
	SessionID  defs.SessionID         `json:"session_id,omitempty" jsonschema_description:"指定会话 ID"`
	Statuses   []session.SessionState `json:"statuses,omitempty" jsonschema_description:"会话运行状态筛选，可选值：idle、running、stopping、stopped"`
	Cwd        string                 `json:"cwd,omitempty" jsonschema_description:"会话工作目录；列表过滤时 * 表示全部目录"`
	SinceHours *int                   `json:"since_hours,omitempty" jsonschema_description:"最近更新的小时数，省略为 24，0 表示不限"`
	Labels     map[string]string      `json:"labels,omitempty" jsonschema_description:"会话标签的键值对"`
	All        bool                   `json:"all,omitempty" jsonschema_description:"是否包括后台会话"`
	Limit      int                    `json:"limit,omitempty" jsonschema_description:"返回条数，默认 20，最多 100"`
}

// SessionUpdate 指定要替换的会话元数据；省略的字段保留原值。
type SessionUpdate struct {
	detachedConversationID defs.ConversationID
	TaskName               *string           `json:"task_name,omitempty"`
	Labels                 map[string]string `json:"labels,omitempty" jsonschema_description:"会话标签的键值对"`
	Background             *bool             `json:"background,omitempty" jsonschema_description:"是否在默认会话列表中隐藏"`
}

// SessionHistoryParam 是 read_session_history 的模型参数，从新到旧分页读取后代 fork 之后的历史。
type SessionHistoryParam struct {
	SessionID defs.SessionID  `json:"session_id" jsonschema:"description=要读取本地执行历史的后代 SessionID,minLength=1"`
	Cursor    storage.Ordinal `json:"cursor,omitempty" jsonschema:"description=省略或 0 从最新历史开始；读取更早一页使用返回的非零 next_cursor，不能越过 fork 分界,minimum=0"`
	Limit     int             `json:"limit,omitempty" jsonschema:"description=每页最多读取的 Item 数量；默认 20，范围 1–100,minimum=1,maximum=100,default=20"`
}

// ErrSendPermissionDenied 表示发送目标或发送动作超出来源会话的权限。
var ErrSendPermissionDenied = errors.New("permission denied")

// ── 协作工具唤醒原因 ──

// wait_agent 的唤醒原因：同时收到几种消息时按 user_steer、subagent_result、agent_message 的顺序取第一个；
// 等到超时也没有消息时为 timeout。
const (
	waitReasonUserSteer          = "user_steer"
	waitReasonSubagentResult     = "subagent_result"
	waitReasonAgentMessage       = "agent_message"
	waitReasonTimeout            = "timeout"
	waitReasonNoRunningSubagents = "no_running_subagents"
	waitReasonNoActiveTurn       = "no_active_turn"
)

// ── 协作工具结果 ──

// SpawnAgentResult 是 spawn_agent 的结果：Status 为 accepted 表示子 Session 已创建、首个任务已放进它的收件箱，子任务还没做完；
// Session 已保存但首个任务没被接收时，工具返回错误，SessionID 写在错误消息里。
type SpawnAgentResult struct {
	InputItemID defs.ItemID    `json:"input_item_id"`
	SessionID   defs.SessionID `json:"session_id"`
	TaskName    string         `json:"task_name"`
	Status      string         `json:"status"`
}

// sendMessageResult 是 send_message 的结果：Status 为 accepted 表示消息已放进目标收件箱，Mode 原样返回调用参数里的提交方式。
type sendMessageResult struct {
	InputItemID defs.ItemID              `json:"input_item_id"`
	SessionID   defs.SessionID           `json:"session_id"`
	Mode        session.SessionInputMode `json:"mode"`
	Status      string                   `json:"status"`
}

// WaitAgentResult 说明唤醒原因与 Agent 发送方，并携带已完成子任务的最终正文。
type WaitAgentResult struct {
	DetachedSessionID      defs.SessionID      `json:"detached_session_id,omitempty"`
	Text                   string              `json:"text,omitempty"`
	DetachedConversationID defs.ConversationID `json:"detached_conversation_id,omitempty"`
	// Hint 在没有运行后代时提示如何查阅现状；其他原因时为空。
	Hint   string           `json:"hint,omitempty"`
	Reason string           `json:"reason"`
	From   []defs.SessionID `json:"from,omitempty"`
	// Messages 是外部 Agent 本次读走的消息，读走后不会再送达。
	Messages []WaitAgentMessage `json:"messages,omitempty"`
}

// WaitAgentMessage 是一条读走的 Agent 消息或子 Agent 完成通知。
type WaitAgentMessage struct {
	From     defs.SessionID `json:"from"`
	TaskName string         `json:"task_name,omitempty"`
	// Status 只有完成通知才有。
	Status defs.TurnStatus `json:"status,omitempty"`
	Text   string          `json:"text"`
}

// interruptAgentResult 是 interrupt_agent 的结果：Status 为 cancel_requested 时 TurnID 是被请求取消的活动 Turn，
// 为 no_active_turn 时目标未运行或空闲；不等待取消完成。
type interruptAgentResult struct {
	SessionID defs.SessionID `json:"session_id"`
	TurnID    defs.TurnID    `json:"turn_id,omitempty"`
	Status    string         `json:"status"`
}

// SessionInfo 保存一个 Session 的记录、查询时的状态、已保存用量和所选模型窗口。
type SessionInfo struct {
	Session defs.Session `json:"session"`
	// Status 是查询时的状态；Session 没在运行时取最近保存的 Turn。
	Status session.SessionStatus `json:"status"`
	// Usage 是这个 Session 已保存的全部 Turn 的用量之和，不含正在运行的 Turn。
	Usage defs.TokenUsage `json:"usage"`
	// ContextWindow 是这个 Session 所选模型的上下文窗口，模型不在目录里时为 0。
	ContextWindow int `json:"context_window"`
}

// ListAgentsResult 包含本页会话、实际过滤条件和截断前的匹配数。
type ListAgentsResult struct {
	Agents        []SessionInfo   `json:"agents"`
	AppliedFilter ListAgentsParam `json:"applied_filter"`
	TotalMatched  int             `json:"total_matched"`
	Truncated     bool            `json:"truncated"`
	Hint          string          `json:"hint"`
}

// sessionHistoryResult 是 read_session_history 返回的一页历史。
type sessionHistoryResult struct {
	SessionID defs.SessionID `json:"session_id"`
	// Items 按时间正序，只含 fork 记录之后这个 Session 自己的历史。
	Items []*defs.Item `json:"items"`
	// NextCursor 非零时用来读更早一页；为 0 表示已经读到 fork 记录，没有更早的本地历史。
	NextCursor storage.Ordinal `json:"next_cursor"`
}

// ── Conversation 查询结果 ──

// WorkspaceDirectories 是 Executor 上解析后的目录及其普通直接子目录名称。
type WorkspaceDirectories struct {
	Directory   string   `json:"directory"`
	Directories []string `json:"directories"`
}

// SessionDetails 保存对话里一个 Session 的记录、模型、Executor、Skill 和工具信息。
type SessionDetails struct {
	MCPServers     []string                   `json:"mcp_servers,omitempty"`
	Capabilities   *defs.ExternalCapabilities `json:"capabilities,omitempty"`
	ConversationID defs.ConversationID        `json:"conversation_id"`
	// Title 由 Runtime 按已保存的对话记录填写，GetSessionDetails 留空。
	Title   string       `json:"title"`
	Session defs.Session `json:"session"`
	// Model 是 Session 使用的模型定义（不含连接参数）；所选模型不在模型目录里时为空。
	Model *defs.ModelDefinition `json:"model"`
	// CompactModel 是压缩使用的模型，Agent 没有单独配置时与 Model 相同；Model 为空时它也为空。
	CompactModel *defs.ModelDefinition `json:"compact_model"`
	// Executors 按配置顺序，第一个是默认 Executor。
	Executors []ExecutorDetails `json:"executors"`
	// Skills 是这个 Agent 可用的 Skill 名。
	Skills []string `json:"skills"`
	// Tools 是模型可见的工具定义，包括协作工具。
	Tools []defs.ToolDefinition `json:"tools"`
}

// ExecutorDetails 是一个 Executor 的展示字段：ID、种类、说明和工作区根目录。
type ExecutorDetails struct {
	ID string `json:"id"`
	// Kind 是 Executor 的种类；界面选默认 Executor 时用它去掉 memory。
	Kind               defs.ExecutorKind `json:"kind"`
	Description        string            `json:"description,omitempty"`
	WorkspaceDirectory string            `json:"workspace_directory,omitempty"`
	// PathStyle 是执行器所用的路径写法，即使没有工作区根目录也会返回。
	PathStyle defs.PathStyle `json:"path_style"`
	// Status 是 envd 的连接状态；其他执行器不填。
	Status defs.EnvdStatus `json:"status,omitempty"`
	// Capabilities 是这个 Executor 允许的操作。
	Capabilities []defs.ExecutorCapability `json:"capabilities"`
}

// MCPServerInfo 是对话里一个执行环境上的一个 MCP 连接。
type MCPServerInfo struct {
	ExecutorID string `json:"executor_id"`
	mcpclient.ConnectionInfo
}

// SetSessionAgentRequest 指定要接管既有会话的 Agent 及首次启动选项。
type SetSessionAgentRequest struct {
	ConversationID defs.ConversationID            `json:"conversation_id"`
	SessionID      defs.SessionID                 `json:"session_id"`
	AgentName      string                         `json:"agent_name"`
	Model          defs.ModelSelection            `json:"model,omitzero"`
	InitialOptions []defs.ExternalOptionSelection `json:"initial_options,omitempty"`
	ExecutorID     string                         `json:"executor_id,omitempty"`
	Cwd            string                         `json:"cwd,omitempty"`
}

// sessionAgentRequested 由操作者提交到对话循环，切换期间循环继续接收输入。
type sessionAgentRequested struct {
	request SetSessionAgentRequest
	reply   chan sessionAgentReply
}
type sessionAgentReply struct {
	record defs.Session
	err    error
}

// sessionAgentReady 是单个实例启动或回滚结束的结果。
type sessionAgentReady struct {
	reply    chan error
	id       defs.SessionID
	instance session.Session
}

// sessionInputRequested 统一用户输入、Agent 来信和任务结果的投递顺序。
type sessionInputRequested struct {
	ctx    context.Context
	id     defs.SessionID
	input  *session.SessionInput
	action *SendMessageParam
	reply  chan sessionInputReply
}
type sessionInputReply struct {
	id  defs.ItemID
	err error
}

// sessionExecution 只管理单个运行实例的取消、退出和换岗期间的启停。
type sessionExecution struct {
	cancel    context.CancelCauseFunc
	done      chan struct{}
	replacing atomic.Bool
}

// sessionHandoffHistory 仅在前任历史仍可见时持有其只读内存库。
type sessionHandoffHistory struct {
	query   dao.Query
	close   func() error
	summary string
}
