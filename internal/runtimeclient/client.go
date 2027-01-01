// Package runtimeclient 是 OpenVaala 协议的 Go 客户端：保持一条到 Runtime Server 的 WebSocket 连接，
// 断线后退避重连，并为打开的对话补齐断线期间的内容。
package runtimeclient

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/VaalaCat/openvaala/pkg/workspace"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/VaalaCat/go-desktop/protocol/session"
	"github.com/VaalaCat/openvaala/pkg/agent"
	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/dao"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/externalagent"
	"github.com/VaalaCat/openvaala/pkg/hook"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/skill"
	"github.com/VaalaCat/openvaala/pkg/storage"
	"github.com/VaalaCat/openvaala/pkg/telemetry"
	"github.com/VaalaCat/openvaala/pkg/world"
	worldpeer "github.com/VaalaCat/openvaala/pkg/world/peer"
	"github.com/google/uuid"
)

// Client 是 OpenVaala 协议的客户端：保持一条 WebSocket 连接，断线后退避重连，并恢复已打开对话的订阅与续传。
type Client interface {
	GetWorldStatus(context.Context) (world.NodeStatus, error)
	ListWorldPeers(context.Context) (world.ListPeersResult, error)
	SendWorldMessage(context.Context, world.SendMessageRequest) (world.WorldMessage, error)
	InspectWorldPeer(context.Context, world.InspectNodeRequest) (world.InspectNodeResult, error)
	ReadWorldConversation(context.Context, world.ReadConversationRequest) (world.ReadConversationResult, error)
	InterruptWorldSession(context.Context, world.InterruptSessionRequest) (world.InterruptSessionResult, error)
	ForwardWorldConversation(context.Context, world.ForwardRequest) (world.WorldMessage, error)
	ListWorldMessages(context.Context, world.ListMessagesParams) (world.MessagePage, error)
	CancelWorldMessage(context.Context, string) (world.WorldMessage, error)
	ListWorldThreads(context.Context, world.ListThreadsParams) (world.ThreadPage, error)
	SubscribeWorld(context.Context) error
	UnsubscribeWorld(context.Context) error
	GetWorldSettings(context.Context) (runtimeprotocol.GetWorldResult, error)
	SetWorldSettings(context.Context, runtimeprotocol.SetWorldParams) (runtimeprotocol.SetWorldResult, error)
	// Run 连接并保持连接直到 ctx 结束；返回前关闭 Events。只能调用一次。
	// 认证失败（ErrUnauthorized）与 initialize 被拒绝时返回错误，不再重连；其他断线按退避重连。
	Run(ctx context.Context) error
	// Events 是按发生顺序交付的事件；调用方需持续读取到关闭。
	Events() <-chan ClientEvent
	// Reconnect 跳过普通断线的退避等待；正在连接或已经连接时不额外拨号。
	Reconnect(ctx context.Context) (err error)
	// WakeHeartbeat 提前探测已建立的连接；未连上或探测已在等待回复时不操作。
	WakeHeartbeat(ctx context.Context)
	// SubscribeRunningConversations 启用全局运行集合订阅及断线恢复；初始集合和错误经 Events 交付，重复调用合并。
	SubscribeRunningConversations(ctx context.Context) (err error)
	// SubscribeTerminals 启用运行中终端的订阅及断线恢复；初始列表和错误经 Events 交付，重复调用合并。
	SubscribeTerminals(ctx context.Context) (err error)
	// UnsubscribeTerminals 取消终端列表订阅及其断线恢复，不影响终端进程、输出和运行中对话订阅。
	UnsubscribeTerminals(ctx context.Context) (err error)
	// GetRPCFrames 返回有界调试记录的独立副本，并允许下一次日志变化通知。
	GetRPCFrames(ctx context.Context) (frames []RPCFrame, err error)
	// ClearRPCFrames 清空记录和拥塞丢帧计数，保留暂停状态和递增序号。
	ClearRPCFrames(ctx context.Context) (err error)
	// SetRPCLogPaused 暂停或恢复采集；不停止业务连接和事件。
	SetRPCLogPaused(ctx context.Context, paused bool) (err error)

	// SpawnSession 提交子会话的首条输入。
	SpawnSession(ctx context.Context, params *runtimeprotocol.SpawnSessionParams) (conversation.SpawnAgentResult, error)
	// SendSession 向目标会话提交消息。
	SendSession(ctx context.Context, params *runtimeprotocol.SendSessionParams) (runtimeprotocol.SendSessionResult, error)
	// WaitSession 等待来源会话收到消息。
	WaitSession(ctx context.Context, params *runtimeprotocol.WaitSessionParams) (conversation.WaitAgentResult, error)
	// StopSession 中断目标会话当前轮。
	StopSession(ctx context.Context, params *runtimeprotocol.StopSessionParams) (runtimeprotocol.StopSessionResult, error)
	// UpdateSession 更新会话名称、标签或后台状态。
	UpdateSession(ctx context.Context, params *runtimeprotocol.UpdateSessionParams) (runtimeprotocol.SessionResult, error)
	// DetachSession 将会话转为独立对话。
	DetachSession(ctx context.Context, params *runtimeprotocol.SessionParams) (runtimeprotocol.ConversationResult, error)
	// ImportSession 按外部会话 ID 导入。
	ImportSession(ctx context.Context, params *runtime.ImportSessionRequest) (runtimeprotocol.ConversationResult, error)
	// ListExternalSessions 查询外部会话目录。
	ListExternalSessions(ctx context.Context, params *runtime.ExternalSessionsRequest) (runtime.ExternalSessionsResult, error)
	// GetAgentOptions 读取指定工作位置和选择下的 ACP 选项。
	GetAgentOptions(ctx context.Context, params *runtime.AgentOptionsRequest) (defs.ExternalOptions, error)
	// PreviewExternalSession 读取待导入会话的首末用户消息。
	PreviewExternalSession(ctx context.Context, params *runtime.ExternalSessionRequest) (externalagent.ExternalSessionPreview, error)
	// UploadAttachmentChunk 上传附件分片；连接丢失时等待重连后重试同一片，直至 ctx 取消。
	UploadAttachmentChunk(ctx context.Context, params *runtimeprotocol.UploadAttachmentChunkParams) (runtimeprotocol.UploadAttachmentChunkResult, error)
	// ListFiles 列出会话目录中的文件和子目录。
	ListFiles(ctx context.Context, params *runtime.ListFilesParams) (runtime.ListFilesResult, error)
	// ReadFile 读取会话文件及其保存基线。
	ReadFile(ctx context.Context, params *runtime.ReadFileParams) (runtime.ReadFileResult, error)
	// WriteFile 比较磁盘基线并保存文本。
	WriteFile(ctx context.Context, params *runtime.WriteFileParams) (runtime.WriteFileResult, error)
	// GetGitStatus 列出会话工作目录的 Git 改动。
	GetGitStatus(ctx context.Context, params *runtime.GitStatusParams) (runtime.GitStatusResult, error)
	// Exec 在选定 Executor 上执行命令。
	Exec(ctx context.Context, params *runtime.ExecutorExecRequest) (runtime.ExecutorExecResult, error)
	// CopyExecutorFile 请求 Runtime 在两个 Executor 之间复制文件。
	CopyExecutorFile(ctx context.Context, params *runtime.ExecutorCopyFileRequest) (workspace.FileCopyResult, error)
	// CaptureTerminal 读取近期终端纯文本。
	CaptureTerminal(ctx context.Context, params *runtimeprotocol.TerminalCaptureParams) (runtimeprotocol.TerminalCaptureResult, error)
	// GetSkill 读取 Skill 正文。
	GetSkill(ctx context.Context, params *runtimeprotocol.GetSkillParams) (runtimeprotocol.GetSkillResult, error)
	// SubscribeSession 直接订阅单个会话。
	SubscribeSession(ctx context.Context, params *runtimeprotocol.SessionParams) (runtimeprotocol.SubscribeSessionResult, error)
	// ReloadSession 重载外部会话。
	ReloadSession(ctx context.Context, params *runtimeprotocol.SessionParams) error
	// SetSessionOption 设置外部会话选项。
	SetSessionOption(ctx context.Context, params *runtimeprotocol.SetSessionOptionParams) error

	// CreateConversation 新建对话；Model 为零值时使用 Agent 的默认模型。
	CreateConversation(ctx context.Context, request *CreateConversationRequest) (defs.Conversation, error)
	// ListModels 返回模型目录（不含连接参数）与 agentName 的默认模型；agentName 为空时不返回默认模型。
	ListModels(ctx context.Context, request *runtime.ListModelsRequest) (runtime.ModelList, error)
	// GetSkills 返回已有对话或草稿 Agent 的 Skill 目录，默认仅包含启用项。
	GetSkills(ctx context.Context, request *GetSkillsRequest) ([]skill.SkillInfo, error)
	// SetSkillDisabled 按名称启用或禁用 Skill，返回等待应用新配置的对话 ID。
	SetSkillDisabled(ctx context.Context, name string, isDisabled bool) (result runtime.SetDefinitionsResult, err error)
	// GetHooks 调 hook/list，返回 serve 当前配置的全部 hook，按配置顺序；没有 hook 时返回空。
	GetHooks(ctx context.Context) ([]*hook.HookInfo, error)
	// ResolveWorkspaceDirectory 调 executor/resolveDirectory，在 Executor 所在的机器上把用户写的目录解析成绝对路径并确认它是目录。
	ResolveWorkspaceDirectory(ctx context.Context, request *ResolveWorkspaceDirectoryRequest) (string, error)
	// GetWorkspaceDirectories 调 executor/listDirectories，返回解析后的目录及其普通直接子目录。
	GetWorkspaceDirectories(ctx context.Context, request *GetWorkspaceDirectoriesRequest) (directories *conversation.WorkspaceDirectories, err error)
	// ListAgents 调 agent/list，返回配置里的全部 Agent 名、说明和默认模型，按配置顺序。
	ListAgents(ctx context.Context) ([]runtime.AgentInfo, error)
	// ListAgentPresets 读取 Agent 设置可用的 ACP 预设。
	ListAgentPresets(ctx context.Context) ([]agent.AgentPreset, error)
	// GetAgent 读取 Agent 的配置原文。
	GetAgent(ctx context.Context, name string) (defs.AgentConfig, error)
	// SetAgent 保存完整 Agent 配置。
	SetAgent(ctx context.Context, definition defs.AgentConfig) (runtime.SetDefinitionsResult, error)
	// DeleteAgent 删除 Agent 配置。
	DeleteAgent(ctx context.Context, name string) (runtime.SetDefinitionsResult, error)
	// ListConversationExecutors 返回对话的执行环境和默认项。
	ListConversationExecutors(ctx context.Context, params *runtimeprotocol.ListExecutorsParams) (runtimeprotocol.ListExecutorsResult, error)
	// CallExecutorTool 调用来源会话的执行工具。
	CallExecutorTool(ctx context.Context, params *runtimeprotocol.CallExecutorToolParams) (defs.ToolResult, error)
	// ListExecutors 调 executor/list，返回全部 Executor 和它们的默认根目录。
	ListExecutors(ctx context.Context) ([]conversation.ExecutorDetails, error)
	// ListMCPServers 调 mcpServer/list，返回已打开的对话里各 Executor 上的 MCP 连接情况，读取不等待连接；
	// 没有连接时返回空；对话在 serve 里没打开时返回错误。
	ListMCPServers(ctx context.Context, conversationID defs.ConversationID) ([]conversation.MCPServerInfo, error)
	// SetClientExecutor 为已打开的对话登记本机执行环境，MCPServerIDs 为空时注销。
	// Client 为每条 MCP 转发流发出 ClientMCPConnectRequested、ClientMCPMessageReceived 与 ClientMCPDisconnectRequested，
	// 调用方用 SendClientMCPMessage、SendClientMCPClosed 回复。连接断开后需用同一 ExecutorID 重新登记以恢复工具路由。
	SetClientExecutor(ctx context.Context, request *SetClientExecutorRequest) error
	// SendClientMCPMessage 发出 clientMCP/message 通知，把本机 MCP server 在 streamID 这条流上发来的一条完整 JSON-RPC 消息交给 serve；
	// 写出后返回，不等待 serve 处理。当前没有已连接的连接时立即返回 ErrConnectionLost，不等重连：转发流属于发出它的那条连接，
	// 连接断开后 serve 已结束它，重连后的新连接不认识旧的 streamID。
	// ctx 在写出过程中取消会关闭整条连接，所有转发流和请求随之中断重连；调用方应传会话级 ctx。
	SendClientMCPMessage(ctx context.Context, streamID string, message json.RawMessage) error
	// SendClientMCPClosed 发出 clientMCP/closed 通知，告知 serve streamID 这条流已结束：连不上本机 MCP server 或它退出了；
	// err 是失败原因，nil 表示正常结束。送达规则与 ctx 的要求同 SendClientMCPMessage。
	SendClientMCPClosed(ctx context.Context, streamID string, err error) error
	// ListBrowserSessions 查询对话执行器上的浏览器会话。
	ListBrowserSessions(ctx context.Context, params *runtime.ListBrowserSessionsParams) (result *runtime.ListBrowserSessionsResult, err error)
	// AttachBrowser 接入浏览器串流并返回接入标识。
	AttachBrowser(ctx context.Context, params *runtime.AttachBrowserParams) (result *runtimeprotocol.BrowserAttachResult, err error)
	// PickBrowserElement 获取当前接入画面中点击的元素。
	PickBrowserElement(ctx context.Context, params *runtimeprotocol.BrowserPickParams) (element *runtime.BrowserElementInfo, err error)
	// DetachBrowser 断开本连接指定的浏览器接入。
	DetachBrowser(ctx context.Context, params *runtimeprotocol.BrowserDetachParams) (err error)
	// ControlBrowser 在指定浏览器会话执行导航或标签页操作。
	ControlBrowser(ctx context.Context, params *runtime.ControlBrowserParams) (err error)
	// SendBrowser 通过单向通知发送浏览器输入或帧确认。
	SendBrowser(ctx context.Context, params *runtimeprotocol.BrowserMessageParams) (err error)
	// AttachDesktop 打开 Executor 的双向桌面流，调用方用 Close 断开。
	AttachDesktop(ctx context.Context, executorID string, previewBytes *atomic.Uint64) (attachment DesktopAttachment, err error)
	// OpenTerminal 调 terminal/open，在 Executor 上新开一个终端并返回它的 ID、实际 Executor 和起始目录，本连接自动接入。
	// 输出和结束分别经 Events 交付 TerminalOutput 与 TerminalExited；终端属于 serve，连接断开后继续运行，
	// 重连后用 AttachTerminal 从已收到的位置接回。virtual Executor 不支持终端，返回错误。
	OpenTerminal(ctx context.Context, request *TerminalOpenRequest) (result *runtimeprotocol.TerminalOpenResult, err error)
	// AttachTerminal 调 terminal/attach，把本连接接入 serve 上已有的终端，输出从 cursor 起经 Events 交付 TerminalOutput，
	// 返回 PTY 当前尺寸；终端已经结束但记录还在时同样成功，补完输出后交付 TerminalExited。
	// 终端不存在时返回的错误可用 errors.As 取出 *ResponseError，Code 为 runtimeprotocol.ErrorCodeTerminalNotFound。
	AttachTerminal(ctx context.Context, terminalID string, cursor uint64) (result *runtimeprotocol.TerminalAttachResult, err error)
	// CloseTerminal 调 terminal/close，结束终端进程；终端已经结束或不存在时成功。结束后 Events 交付 TerminalExited。
	CloseTerminal(ctx context.Context, terminalID string) (err error)
	// ResetTerminal 调 terminal/reset，丢掉 serve 保留的输出，已接入的连接经 TerminalOutput 收到清屏序列；
	// 终端不存在时返回 *ResponseError，Code 为 runtimeprotocol.ErrorCodeTerminalNotFound。
	ResetTerminal(ctx context.Context, terminalID string) (err error)
	// WriteTerminal 发出 terminal/input 通知，把键盘或粘贴的字节原样写进终端；写出后返回，不等待 serve 处理。
	// 当前没有已连接的连接时立即返回 ErrConnectionLost，不等重连。
	WriteTerminal(terminalID string, data []byte) (err error)
	// SendTerminalInput 等待 serve 将输入写进终端。
	SendTerminalInput(ctx context.Context, terminalID string, data []byte) error
	// ResizeTerminal 发出 terminal/resize 通知，修改终端的行列数；送达规则同 WriteTerminal。
	ResizeTerminal(terminalID string, rows, cols uint16) (err error)
	// ListProviders 调 provider/list，返回 serve 配置里的全部 Provider（带 API key 原文）和模型配置的默认模型：models.default_model，
	// 没写时是排序后的第一个模型，没有模型时是零值；defaults 是同次加载的模型默认配置。Agent 自己写了 model 时，它新建对话用的不是这个默认模型。
	ListProviders(ctx context.Context) (providers []defs.ProviderConfig, defaultModel defs.ModelRef, defaults defs.ModelDefaults, err error)
	// SetProvider 调 provider/set，写入整份 Provider 并让 serve 重新加载配置；defaultModel 不是零值时同一次写入还把默认模型改成它。
	// 返回 Runtime 替换目录的结果，加载失败时 serve 的文件和 Runtime 都不变，错误是加载错误原文。
	SetProvider(ctx context.Context, provider defs.ProviderConfig, defaultModel defs.ModelRef) (runtime.SetDefinitionsResult, error)
	// DeleteProvider 调 provider/delete，删除 Provider 并让 serve 重新加载配置；返回值同 SetProvider。
	DeleteProvider(ctx context.Context, providerID string) (runtime.SetDefinitionsResult, error)
	// SetDefaultModel 调 config/setDefaultModel，改 serve 配置里的默认模型并重新加载配置；返回值同 SetProvider。
	SetDefaultModel(ctx context.Context, ref defs.ModelRef) (runtime.SetDefinitionsResult, error)
	// ReloadConfig 调 config/reload，让 serve 不改文件、重新加载整份配置；返回值同 SetProvider。
	ReloadConfig(ctx context.Context) (runtime.SetDefinitionsResult, error)
	// ListExecutorConfigs 调 executor/config/list，返回执行器配置和 local 的桌面配置。
	ListExecutorConfigs(ctx context.Context) (runtimeprotocol.ListExecutorConfigsResult, error)
	// GetExecutorConnectCommands 读取机器连接链接和各环境的命令。
	GetExecutorConnectCommands(ctx context.Context, executorID, serverURL string) (runtimeprotocol.GetExecutorConnectCommandsResult, error)
	// SubscribeExecutorStatus 订阅机器的在线状态并返回当前值。
	SubscribeExecutorStatus(ctx context.Context, executorID string) (defs.EnvdStatus, error)
	// UnsubscribeExecutorStatus 停止接收指定机器的在线状态。
	UnsubscribeExecutorStatus(ctx context.Context, executorID string) error
	// SetLocalDesktop 调 executor/setLocalDesktop，保存 local 桌面并重新加载。
	SetLocalDesktop(ctx context.Context, desktop *defs.DesktopConfig) (runtime.SetDefinitionsResult, error)
	// SetExecutor 调 executor/set，原子写入 Executor 配置并重新加载。
	SetExecutor(ctx context.Context, executor defs.ExecutorConfig) (runtime.SetDefinitionsResult, error)
	// DeleteExecutor 调 executor/delete，删除 Executor 配置并重新加载。
	DeleteExecutor(ctx context.Context, executorID string) (runtime.SetDefinitionsResult, error)
	// TestSSHExecutor 调 executor/test，测试 SSH 连通性与远端目录，返回规范后的绝对目录。
	TestSSHExecutor(ctx context.Context, sshCfg defs.SSHExecutorConfig, workspaceDirectory string) (string, error)
	// ListSSHConfigHosts 调 executor/sshConfigHosts，读取 serve 本机 ~/.ssh/config 的非通配符主机列表。
	ListSSHConfigHosts(ctx context.Context) ([]defs.SSHConfigHost, error)
	// ListCatalogProviders 调 catalog/providers/list，返回模型目录里可选的模型服务；目录拿不到时返回错误。
	ListCatalogProviders(ctx context.Context) ([]defs.CatalogProvider, error)
	// ListCatalogModels 调 catalog/models/list，返回模型目录里一个服务的全部模型，key 是写进配置文件的模型 id。
	ListCatalogModels(ctx context.Context, catalogProviderID string) (map[string]*defs.ProviderModelConfig, error)
	// FetchProviderModels 调 provider/fetchModels，让 serve 从 Provider 的上游 /models 拉模型并补字段；上游请求失败时返回错误。
	FetchProviderModels(ctx context.Context, provider defs.ProviderConfig) (map[string]*defs.ProviderModelConfig, error)
	// GetContextUsage 返回对话内一个 Session 已有的上下文占用详情，不调用模型。
	GetContextUsage(ctx context.Context, conversationID defs.ConversationID, sessionID defs.SessionID) (runtime.SessionContextUsage, error)
	// GetSessionDetails 返回对话内一个 Session 的静态配置：所选模型与摘要模型、Executor、skills、工具名。
	GetSessionDetails(ctx context.Context, conversationID defs.ConversationID, sessionID defs.SessionID) (conversation.SessionDetails, error)
	// SetSessionAgent 更换空闲会话的执行 Agent，保留会话身份。
	SetSessionAgent(ctx context.Context, params *runtimeprotocol.SetSessionAgentParams) (defs.Session, error)
	// SetSessionModel 保存 Session 所选的模型与推理强度，从下一个 Turn 开始生效，返回保存后的记录；成功后服务端推送 session/statusUpdated。
	SetSessionModel(ctx context.Context, request *SetSessionModelRequest) (defs.Session, error)
	// ListConversations 返回一页对话记录：Archived 为 true 时只列归档的，否则只列没归档的；NextCursor 非零时可作为下一页的 Cursor。
	ListConversations(ctx context.Context, request *ListConversationsRequest) (ListConversationsResult, error)
	// ListProjects 返回全部项目，source 只影响最近活跃时间。
	ListProjects(ctx context.Context, source string) (projects []runtimeprotocol.Project, err error)
	// CreateProject 创建项目；工作位置已登记时返回已有项目。
	CreateProject(ctx context.Context, location defs.WorkLocation) (project runtimeprotocol.Project, err error)
	// SetProjectName 修改指定工作位置的项目名称。
	SetProjectName(ctx context.Context, location defs.WorkLocation, name string) (err error)
	// DeleteProject 删除没有未归档对话的项目。
	DeleteProject(ctx context.Context, location defs.WorkLocation) (err error)
	// ForkConversation 调 conversation/fork，把对话复制到截取点为止并在服务端打开新对话，返回新对话的记录；原对话不变。
	// 截取点之前一轮都没有时服务端新建一个空对话。两个截取点都给、轮次不在根 Session 里时，分别返回可用 errors.Is 识别的
	// conversation.ErrForkBoundaryConflict、ErrForkTurnNotFound。
	ForkConversation(ctx context.Context, request *ForkConversationRequest) (defs.Conversation, error)
	// SetConversationArchived 调 conversation/setArchived，归档或取消归档，返回保存后的记录；不打开也不停止对话，
	// 已经是这个状态时什么都不改。
	SetConversationArchived(ctx context.Context, request *SetConversationArchivedRequest) (defs.Conversation, error)
	// DeleteConversation 调 conversation/delete，删除对话、全部 Session 和历史；有 Session 在执行 Turn 时返回可用 errors.Is 识别的
	// session.ErrSessionBusy，什么都不删。打开着这个对话的 Client 随后重新同步失败，交付 ConversationSyncFailed。
	DeleteConversation(ctx context.Context, request *DeleteConversationRequest) error
	// GetConversation 调 conversation/read，读对话记录，不打开对话。
	GetConversation(ctx context.Context, conversationID defs.ConversationID) (defs.Conversation, error)
	// GetSessionByID 调 session/get，只凭 SessionID 读 Session 记录（含所属对话），不打开对话；找不到时返回可用 errors.Is 识别的
	// runtime.ErrSessionNotFound。
	GetSessionByID(ctx context.Context, sessionID defs.SessionID) (defs.Session, error)
	// ListSessions 调 session/list，分页列出对话内的 Session 记录。
	ListSessions(ctx context.Context, request *ListSessionsRequest) (ListSessionsResult, error)
	// ReadSessionHistory 读取后代的本地历史。
	ReadSessionHistory(ctx context.Context, params *runtimeprotocol.ReadSessionHistoryParams) (runtimeprotocol.ListItemsResult, error)
	// ListItems 调 session/items/list，分页读取一个 Session 的日志。
	ListItems(ctx context.Context, request *ListItemsRequest) (ListItemsResult, error)
	// ListTurns 调 session/turns/list，按 TurnID 分页列出一个 Session 的 Turn。
	ListTurns(ctx context.Context, request *ListTurnsRequest) (ListTurnsResult, error)
	// GetTurns 调 session/turns/get，按 TurnIDs 的顺序返回一个 Session 里找到的 Turn 记录，跳过不存在的。
	GetTurns(ctx context.Context, request *GetTurnsRequest) ([]defs.Turn, error)
	// SetConversationTitle 保存对话标题，空串表示清空。
	SetConversationTitle(ctx context.Context, conversationID defs.ConversationID, title string) error
	// SetConversationExecutorSettings 调 conversation/setExecutorSettings，让对话换上完整的新设置，返回保存后的记录；
	// 有 Session 在执行 Turn 时返回可用 errors.Is 识别的 session.ErrSessionBusy。打开着这个对话的 Client 随后自动重新同步，
	// ConversationSynced 带上新记录。
	SetConversationExecutorSettings(ctx context.Context, conversationID defs.ConversationID, settings defs.ExecutorSettings) (defs.Conversation, error)
	// SubmitInput 以用户身份向对话根 Session 提交内容：为本次提交生成 InputID，请求发出后断线时在重连后用同一 InputID 重发，
	// 直到得到结果或 ctx 结束；服务端按 InputID 判重。DisableSubmitInputRetry 为 true 时直接返回断线错误。
	SubmitInput(ctx context.Context, request *SubmitInputRequest) (defs.ItemID, error)
	// InterruptTurn 中断根 Session 的 Turn，返回 Turn ID。
	InterruptTurn(ctx context.Context, conversationID defs.ConversationID) (defs.TurnID, error)
	// SteerInput 将已排队用户输入移入指定轮，断线不重发。
	SteerInput(ctx context.Context, conversationID defs.ConversationID, itemID defs.ItemID, turnID defs.TurnID) error
	// InterruptTurnWithInput 置顶已排队用户输入并取消指定轮，断线不重发。
	InterruptTurnWithInput(ctx context.Context, conversationID defs.ConversationID, turnID defs.TurnID, itemID defs.ItemID) error
	// WithdrawInput 原子取走用户输入；returnContent 为 true 时返回完整用户消息内容，断线不重发。
	WithdrawInput(ctx context.Context, conversationID defs.ConversationID, itemID defs.ItemID, returnContent bool) ([]*defs.Content, error)
	// AppendContextItems 调 conversation/appendContextItems，把 Item 交给对话根 Session，下一轮 Turn 开始时写在本轮输入之前，不启动 Turn；
	// 对话没打开、Item 无效或对话已开始停止时返回错误，断线不重发。
	AppendContextItems(ctx context.Context, request *AppendContextItemsRequest) (err error)
	// CompactContext 调 conversation/compact，让根 Session 开一个只压缩的 Turn，返回它的 TurnID；
	// 根 Session 忙时返回可用 errors.Is 识别的 session.ErrSessionBusy。
	CompactContext(ctx context.Context, conversationID defs.ConversationID) (defs.TurnID, error)
	// OpenConversation 打开一个对话，首次同步完成后返回：之前交付 ConversationSynced 与 SessionSynced（跟随的 Session 的全部历史与
	// 生成中 Item 列表；SkipHistory 时不含历史），之后交付它的实时事件，重连后自动补齐，每次同步都带上请求的环境变量
	// （服务端重启后按记录里的 Executor 设置冷打开）。跟随的 Session 由请求的 SessionID 指定，为空时是根 Session，
	// 对话换配置后的重新同步仍跟随同一个 Session。
	// 重新同步时服务端拒绝打开对话，交付 ConversationSyncFailed 并放弃这个对话。
	// 同一时刻只打开一个对话，打开新对话后旧对话的事件不再交付。
	OpenConversation(ctx context.Context, request *OpenConversationRequest) (defs.Conversation, error)
	// OpenConversationSession 打开或追加同一对话中的会话订阅，不替换其他会话。
	OpenConversationSession(ctx context.Context, request *OpenConversationRequest) (conversation defs.Conversation, err error)
	// CloseConversationSession 释放指定会话的内容订阅，不影响共享对话信息。
	CloseConversationSession(ctx context.Context, conversationID defs.ConversationID, sessionID defs.SessionID) (err error)
	// CloseConversation 清除阅读目标并退订对话及所跟随的 Session，不停止 Turn 或运行中对话订阅。
	CloseConversation(ctx context.Context) (err error)
}

// clientImpl 的连接和打开的对话只由 Run 的事件循环读写，调用方取连接、打开对话的请求和后台任务的结果都经 loopInputs 交给它。
type clientImpl struct {
	peerDialer worldpeer.PeerDialer
	opt        ClientOpt
	// rpcSamples 只接收尽力采集的调试帧，队列拥塞只增加丢帧计数；网络任务不等待消费。
	rpcSamples  chan RPCFrame
	rpcDropped  atomic.Uint64
	rpcDropWake chan struct{}
	// 调试记录由 Run 循环改写；暂停值同时供网络采样任务读取。
	rpcFrames          []RPCFrame
	rpcNextIndex       int
	rpcSequence        uint64
	rpcLogPaused       atomic.Bool
	rpcLogDirty        bool
	rpcLogNotified     bool
	rpcReportedDropped uint64
	// reconnectTimer 保存下一次拨号的等待，isConnecting 表示唯一拨号任务正在执行。
	reconnectTimer   *time.Timer
	isConnecting     bool
	connectionNumber uint64
	// runningSubscription、terminalsSubscription 是两种全局订阅：运行中的对话、运行中的终端。
	runningSubscription   *globalSubscription[runtime.RunningConversations]
	terminalsSubscription *globalSubscription[runtimeprotocol.TerminalListResult]

	// events 是交给调用方的事件，Run 返回前关闭。
	events chan ClientEvent
	// loopInputs 是交给事件循环的调用方请求和后台任务结果。
	loopInputs chan clientLoopInput
	// started 是 Run 只能调用一次的令牌。
	started chan struct{}
	// stopped 在 Run 返回前关闭，之后的调用返回 ErrClientStopped。
	stopped chan struct{}
	// tasks 是拨号、连接读循环与同步任务，Run 返回前等待。
	tasks sync.WaitGroup

	// 以下字段只由 Run 的事件循环读写。

	// connection 是当前连上的连接，断开后为 nil。
	connection *clientConnection
	// connectionWaiters 是在等下一次连上的调用。
	connectionWaiters []chan *clientConnection
	// failedConnectAttempts 是连续连接失败的次数，决定下次重连等多久；initialize 成功时清零。
	failedConnectAttempts int
	// conversationUnsubscribeDone 在最近一次对话退订任务结束时关闭。
	conversationUnsubscribeDone <-chan struct{}
	// openedConversation 是当前打开的对话，没有时为 nil。
	openedConversation *openedConversation
}

// openedConversation 持有当前对话的共享订阅和需要恢复的各会话订阅。
type openedConversation struct {
	id                    defs.ConversationID
	environment           []string
	openRequest           uint64
	isMultiSessionReading bool
	snapshot              ConversationSynced
	subscribeStarted      bool
	sync                  *readingSync
	sessions              []*conversationSessionSubscription
}

// conversationSessionSubscription 保存一个会话的首次打开请求、内容快照同步和续传位置。
type conversationSessionSubscription struct {
	request          OpenConversationRequest
	openReplies      []chan conversationOpenResult
	lastSavedOrdinal storage.Ordinal
	historySource    string
	restoring        bool
	subscribed       bool
	subscribeStarted bool
	sync             *readingSync
}

// readingSync 在订阅请求期间暂存该目标的通知，任务结束或目标关闭时取消。
type readingSync struct {
	cancel  context.CancelFunc
	pending []*receivedNotification
}

// ClientOpt 保存连接地址与 token，构造后只读。
type ClientOpt struct {
	// WorldTarget 是从远程访问链接解析出的节点。
	WorldTarget *worldpeer.RemoteAccessTarget
	// URL 是 OpenVaala 协议的 WebSocket 地址，例如 ws://127.0.0.1:8790/api/v1/openvaala。
	URL string
	// Token 非空时以 Authorization: Bearer 携带；URL 自带 ?token= 时可为空。
	Token string
	// Telemetry 是遥测管道，用于重连与通知丢弃的日志；nil 时使用全局兜底。
	Telemetry *telemetry.Telemetry
	// FailRequestsWhenDisconnected 为 true 时业务请求不等待连接；零值沿用等待重连。
	FailRequestsWhenDisconnected bool
	// DisableSubmitInputRetry 为 true 时提交后断线直接返回，不重发同一 InputID。
	DisableSubmitInputRetry bool
	// RPCFrameCapacity 是调试记录的帧数上限；0 关闭采集。
	RPCFrameCapacity int
}

const (
	// eventBufferSize 是 events 通道的容量。
	eventBufferSize = 256
	// historyPageSize 是同步时补齐日志每页读的条数。
	historyPageSize = 50
)

// NewClientOpt 设置服务端地址和 token。
func NewClientOpt(url, token string) *ClientOpt {
	// 1. 保存地址和认证 token。
	return &ClientOpt{
		URL:   url,
		Token: token,
	}
}

// NewClient 校验连接地址并创建客户端。
func NewClient(opt *ClientOpt) (Client, error) {
	// 1. 检查服务端地址和采集容量。
	if opt == nil || opt.URL == "" {
		return nil, errors.New("runtime client requires a URL")
	}
	if opt.RPCFrameCapacity < 0 {
		return nil, errors.New("RPC frame capacity must not be negative")
	}
	// 2. 保存配置，创建事件通道、采样通道和生命周期通知。
	var samples chan RPCFrame
	if opt.RPCFrameCapacity > 0 {
		samples = make(chan RPCFrame, min(opt.RPCFrameCapacity, 256))
	}
	c := &clientImpl{
		rpcSamples:  samples,
		rpcDropWake: make(chan struct{}, 1),
		opt:         *opt,
		events:      make(chan ClientEvent, eventBufferSize),
		loopInputs:  make(chan clientLoopInput),
		started:     make(chan struct{}, 1),
		stopped:     make(chan struct{}),
	}
	if opt.WorldTarget == nil && strings.Contains(opt.URL, "#world=") {
		target, err := worldpeer.ParseRemoteAccessURL(opt.URL)
		if err != nil {
			return nil, err
		}
		c.opt.WorldTarget = &target
	}
	if t := c.opt.WorldTarget; t != nil && t.Token != "" {
		c.opt.Token = t.Token
	}
	c.runningSubscription = newGlobalSubscription(c, globalSubscriptionOpt[runtime.RunningConversations]{
		SubscribeMethod:   "conversation/running/subscribe",
		UnsubscribeMethod: "conversation/running/unsubscribe",
		ChangedMethod:     "conversation/runningChanged",
		ClosedMethod:      "conversation/runningClosed",
		NewEvent:          newRunningConversationsChanged,
	})
	c.terminalsSubscription = newGlobalSubscription(c, globalSubscriptionOpt[runtimeprotocol.TerminalListResult]{
		SubscribeMethod:   "terminal/subscribe",
		UnsubscribeMethod: "terminal/unsubscribe",
		ChangedMethod:     "terminal/listChanged",
		ClosedMethod:      "terminal/listClosed",
		NewEvent:          newTerminalsChanged,
	})
	return c, nil
}

// Events 返回客户端按发生顺序交付事件的通道。
func (c *clientImpl) Events() <-chan ClientEvent {
	// 1. 返回事件通道。
	return c.events
}

// Run 运行连接和对话同步事件循环。
func (c *clientImpl) Run(ctx context.Context) error {
	// 1. 登记本次运行，重复调用时返回错误。
	select {
	case c.started <- struct{}{}:
	default:
		return errors.New("client Run can only be called once")
	}
	// 2. 设置运行上下文，登记取消、等待任务和关闭通知的收尾操作。
	ctx = telemetry.ContextWithTelemetry(ctx, c.opt.Telemetry)
	ctx, cancel := context.WithCancel(ctx)
	defer func() {
		cancel()
		if c.reconnectTimer != nil {
			c.reconnectTimer.Stop()
		}
		c.runningSubscription.stopRetryTimer()
		c.terminalsSubscription.stopRetryTimer()
		c.tasks.Wait()
		close(c.stopped)
		close(c.events)
	}()
	// 3. 发出连接中事件，开始连接并处理循环输入。
	c.emit(ctx, &ConnectionChanged{State: ConnectionConnecting})
	c.startConnecting(ctx, 0)
	for {
		var retry <-chan time.Time
		if c.reconnectTimer != nil {
			retry = c.reconnectTimer.C
		}
		var logEvents chan ClientEvent
		if c.rpcLogDirty && !c.rpcLogNotified {
			logEvents = c.events
		}
		logChanged := &RPCLogChanged{DroppedFrames: c.rpcDropped.Load(), Paused: c.rpcLogPaused.Load()}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-retry:
			c.reconnectTimer = nil
			c.startConnecting(ctx, 0)
		case <-c.runningSubscription.getRetryTimer():
			c.runningSubscription.handleRetryTimerElapsed(ctx)
		case <-c.terminalsSubscription.getRetryTimer():
			c.terminalsSubscription.handleRetryTimerElapsed(ctx)
		case frame := <-c.rpcSamples:
			c.appendRPCFrame(frame)
		case <-c.rpcDropWake:
			c.rpcLogDirty = true
		case logEvents <- logChanged:
			c.rpcLogNotified = true
			c.rpcReportedDropped = logChanged.DroppedFrames
		case input := <-c.loopInputs:
			if err := c.handleLoopInput(ctx, input); err != nil {
				return err
			}
		}
	}
}

// handleLoopInput 按输入类型处理连接、对话打开、通知和同步结果。
func (c *clientImpl) handleLoopInput(ctx context.Context, input clientLoopInput) error {
	// 1. 分派输入，不可恢复的连接错误交给 Run 返回。
	switch input := input.(type) {
	case *reconnectRequested:
		if c.connection == nil && !c.isConnecting {
			if c.reconnectTimer != nil {
				c.reconnectTimer.Stop()
				c.reconnectTimer = nil
			}
			c.emit(ctx, &ConnectionChanged{State: ConnectionReconnecting, Attempt: c.failedConnectAttempts})
			c.startConnecting(ctx, 0)
		}
		input.reply <- struct{}{}
	case *globalSubscribeRequested[runtime.RunningConversations]:
		input.subscription.handleSubscribeRequested(ctx, input)
	case *globalSubscriptionPrepared[runtime.RunningConversations]:
		input.subscription.handlePrepared(input)
	case *globalSubscribed[runtime.RunningConversations]:
		input.subscription.handleSubscribed(ctx, input)
	case *globalSubscribeRequested[runtimeprotocol.TerminalListResult]:
		input.subscription.handleSubscribeRequested(ctx, input)
	case *terminalsUnsubscribeRequested:
		c.terminalsSubscription.handleUnsubscribeRequested(ctx, input.reply)
	case *globalSubscriptionPrepared[runtimeprotocol.TerminalListResult]:
		input.subscription.handlePrepared(input)
	case *globalSubscribed[runtimeprotocol.TerminalListResult]:
		input.subscription.handleSubscribed(ctx, input)
	case *rpcLogRequested:
		c.handleRPCLogRequested(input)
	case *connectionRequested:
		c.handleConnectionRequested(input)
	case *conversationOpenRequested:
		c.handleConversationOpenRequested(ctx, input)
	case *conversationCloseRequested:
		c.handleConversationCloseRequested(ctx, input)
	case *connectionReady:
		c.handleConnectionReady(ctx, input)
	case *connectionFailed:
		return c.handleConnectionFailed(ctx, input)
	case *connectionLost:
		c.handleConnectionLost(ctx, input)
	case *notificationReceived:
		c.handleNotificationReceived(ctx, input)
	case *browserFrameReceived:
		if input.connection == c.connection {
			c.emit(ctx, input.frame)
		}
	case *browserStreamDisconnected:
		if input.connection == c.connection {
			if _, removed := input.connection.browserStreams.LoadAndDelete(input.streamID); removed {
				c.tasks.Go(func() {
					_ = input.connection.call(ctx, "browser/detach", &runtimeprotocol.BrowserDetachParams{AttachmentID: input.attachmentID}, &runtimeprotocol.EmptyResult{})
				})
				c.emit(ctx, &BrowserClosedEvent{AttachmentID: input.attachmentID, Reason: runtime.ErrBrowserStreamDisconnected.Error()})
			}
		}
	case *readingSubscriptionsReleased:
		if c.conversationUnsubscribeDone == input.done {
			c.conversationUnsubscribeDone = nil
		}
	case *readingSubscriptionStarting:
		c.handleReadingSubscriptionStarting(input)
	case *readingConversationOpened:
		c.handleReadingConversationOpened(ctx, input)
	case *conversationSubscriptionSynced:
		c.handleConversationSubscriptionSynced(ctx, input)
	case *sessionSubscriptionSynced:
		c.handleSessionSubscriptionSynced(ctx, input)
	default:
		panic(fmt.Sprintf("unsupported Client loop input %T", input))
	}
	return nil
}

// CreateConversation 请求服务端创建对话，返回对话记录。
func (c *clientImpl) CreateConversation(ctx context.Context, request *CreateConversationRequest) (defs.Conversation, error) {
	// 1. 提交 Agent、模型、Executor、环境变量，以及是否临时、是否不装配 Executor，返回新对话。
	var result runtimeprotocol.ConversationResult
	err := c.call(ctx, "conversation/create", &runtimeprotocol.CreateConversationParams{
		ConversationID:   request.ConversationID,
		AgentName:        request.AgentName,
		InitialOptions:   request.InitialOptions,
		Model:            request.Model,
		ExecutorSettings: request.ExecutorSettings,
		Environment:      request.Environment,
		Ephemeral:        request.Ephemeral,
		WithoutExecutors: request.WithoutExecutors,
	}, &result)
	return result.Conversation, err
}

// ListModels 读取模型目录和 Agent 的默认模型。
func (c *clientImpl) ListModels(ctx context.Context, request *runtime.ListModelsRequest) (runtime.ModelList, error) {
	// 1. 请求模型列表并返回解码结果。
	var result runtime.ModelList
	err := c.call(ctx, "model/list", request, &result)
	return result, err
}

// GetHooks 读取服务端配置的 hook 列表。
func (c *clientImpl) GetHooks(ctx context.Context) ([]*hook.HookInfo, error) {
	// 1. 请求 hook 列表并返回记录。
	var result runtimeprotocol.ListHooksResult
	err := c.call(ctx, "hook/list", nil, &result)
	return result.Hooks, err
}

// ResolveWorkspaceDirectory 请求 Executor 解析工作目录，返回绝对路径。
func (c *clientImpl) ResolveWorkspaceDirectory(ctx context.Context, request *ResolveWorkspaceDirectoryRequest) (string, error) {
	// 1. 提交 Executor、目录和相对路径起点，返回解析后的目录。
	var result runtimeprotocol.ResolveDirectoryResult
	err := c.call(ctx, "executor/resolveDirectory", &runtimeprotocol.ResolveDirectoryParams{
		ExecutorID:    request.ExecutorID,
		Directory:     request.Directory,
		BaseDirectory: request.BaseDirectory,
	}, &result)
	return result.WorkspaceDirectory, err
}

// GetWorkspaceDirectories 请求指定 Executor 的目录候选。
func (c *clientImpl) GetWorkspaceDirectories(ctx context.Context, request *GetWorkspaceDirectoriesRequest) (*conversation.WorkspaceDirectories, error) {
	// 1. 提交 Executor、目录和相对路径基准，读取解析后的目录和候选。
	var result conversation.WorkspaceDirectories
	if err := c.call(ctx, "executor/listDirectories", &runtimeprotocol.ListDirectoriesParams{
		ExecutorID:    request.ExecutorID,
		Directory:     request.Directory,
		BaseDirectory: request.BaseDirectory,
	}, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// ListAgents 读取全部 Agent 的公开说明。
func (c *clientImpl) ListAgents(ctx context.Context) ([]runtime.AgentInfo, error) {
	// 1. 请求 Agent 列表并返回。
	var result runtimeprotocol.ListAgentsResult
	err := c.call(ctx, "agent/list", nil, &result)
	return result.Agents, err
}

// ListAgentPresets 读取 Agent 设置可用的 ACP 预设。
func (c *clientImpl) ListAgentPresets(ctx context.Context) ([]agent.AgentPreset, error) {
	var result runtimeprotocol.ListAgentPresetsResult
	err := c.call(ctx, "catalog/agents/list", nil, &result)
	return result.Presets, err
}

func (c *clientImpl) GetAgent(ctx context.Context, name string) (defs.AgentConfig, error) {
	return callResult[defs.AgentConfig](ctx, c, "agent/get", &runtimeprotocol.AgentNameParams{Name: name})
}

func (c *clientImpl) SetAgent(ctx context.Context, definition defs.AgentConfig) (runtime.SetDefinitionsResult, error) {
	return callResult[runtime.SetDefinitionsResult](ctx, c, "agent/set", &runtimeprotocol.SetAgentParams{Definition: definition})
}

func (c *clientImpl) DeleteAgent(ctx context.Context, name string) (runtime.SetDefinitionsResult, error) {
	return callResult[runtime.SetDefinitionsResult](ctx, c, "agent/delete", &runtimeprotocol.AgentNameParams{Name: name})
}

// ListConversationExecutors 读取对话中已装配的执行环境及其默认项。
func (c *clientImpl) ListConversationExecutors(ctx context.Context, params *runtimeprotocol.ListExecutorsParams) (runtimeprotocol.ListExecutorsResult, error) {
	return callResult[runtimeprotocol.ListExecutorsResult](ctx, c, "executor/list", params)
}

// CallExecutorTool 调用来源会话的执行工具。
func (c *clientImpl) CallExecutorTool(ctx context.Context, params *runtimeprotocol.CallExecutorToolParams) (defs.ToolResult, error) {
	return callResult[defs.ToolResult](ctx, c, "executor/tool", params)
}

// ListExecutors 读取全部 Executor 及其默认根目录。
func (c *clientImpl) ListExecutors(ctx context.Context) ([]conversation.ExecutorDetails, error) {
	// 1. 请求 Executor 列表并返回详情。
	var result runtimeprotocol.ListExecutorsResult
	err := c.call(ctx, "executor/list", nil, &result)
	return result.Executors, err
}

// ListMCPServers 读取对话中各 Executor 的 MCP 连接信息。
func (c *clientImpl) ListMCPServers(ctx context.Context, conversationID defs.ConversationID) ([]conversation.MCPServerInfo, error) {
	// 1. 提交对话 ID，返回 MCP server 列表。
	var result runtimeprotocol.ListMCPServersResult
	err := c.call(ctx, "mcpServer/list", map[string]any{"conversation_id": conversationID}, &result)
	return result.Servers, err
}

// SetClientExecutor 登记或注销本连接为对话提供的执行环境。
func (c *clientImpl) SetClientExecutor(ctx context.Context, request *SetClientExecutorRequest) error {
	serverIDs := request.MCPServerIDs
	if serverIDs == nil {
		serverIDs = []string{}
	}
	return c.call(ctx, "conversation/setClientExecutor", &runtimeprotocol.SetClientExecutorParams{
		ConversationID: request.ConversationID,
		ExecutorID:     request.ExecutorID,
		Description:    request.Description,
		MCPServerIDs:   serverIDs,
	}, nil)
}

// SendClientMCPMessage 将本机 MCP server 的一条消息转发给 serve。
func (c *clientImpl) SendClientMCPMessage(ctx context.Context, streamID string, message json.RawMessage) error {
	// 1. 按转发流 ID 写出消息通知。
	return c.notify(ctx, "clientMCP/message", &runtimeprotocol.ClientMCPMessageParams{
		StreamID: streamID,
		Message:  message,
	})
}

// SendClientMCPClosed 通知 serve 本机 MCP 转发流已结束。
func (c *clientImpl) SendClientMCPClosed(ctx context.Context, streamID string, err error) error {
	// 1. 填写转发流 ID 和结束错误，写出关闭通知。
	params := &runtimeprotocol.ClientMCPClosedParams{StreamID: streamID}
	if err != nil {
		params.Error = err.Error()
	}
	return c.notify(ctx, "clientMCP/closed", params)
}

// ListBrowserSessions 查询对话执行器上的浏览器会话。
func (c *clientImpl) ListBrowserSessions(ctx context.Context, params *runtime.ListBrowserSessionsParams) (*runtime.ListBrowserSessionsResult, error) {
	// 1. 请求并解码服务端结果。
	return callResult[*runtime.ListBrowserSessionsResult](ctx, c, "browser/list", params)
}

// AttachBrowser 接入浏览器串流并返回接入标识。
func (c *clientImpl) AttachBrowser(ctx context.Context, params *runtime.AttachBrowserParams) (*runtimeprotocol.BrowserAttachResult, error) {
	// 1. 请求并解码服务端结果。
	return callResult[*runtimeprotocol.BrowserAttachResult](ctx, c, "browser/attach", params)
}

// PickBrowserElement 请求服务端在已接入的浏览器中拾取网页元素。
func (c *clientImpl) PickBrowserElement(ctx context.Context, params *runtimeprotocol.BrowserPickParams) (*runtime.BrowserElementInfo, error) {
	// 1. 发送接入标识与坐标并解码元素信息。
	return callResult[*runtime.BrowserElementInfo](ctx, c, "browser/pick", params)
}

// DetachBrowser 断开本连接指定的浏览器接入。
func (c *clientImpl) DetachBrowser(ctx context.Context, params *runtimeprotocol.BrowserDetachParams) error {
	// 1. 取得连接，停止本地收图并等待服务端释放接入。
	connection, err := c.getConnection(ctx, !c.opt.FailRequestsWhenDisconnected)
	if err != nil {
		return err
	}
	removeAttachmentStream(&connection.browserStreams, params.AttachmentID)
	return connection.call(ctx, "browser/detach", params, nil)
}

// ControlBrowser 在指定浏览器会话执行导航或标签页操作。
func (c *clientImpl) ControlBrowser(ctx context.Context, params *runtime.ControlBrowserParams) error {
	// 1. 提交操作并等待服务端完成。
	return c.call(ctx, "browser/control", params, nil)
}

// SendBrowser 通过单向通知发送浏览器输入或帧确认。
func (c *clientImpl) SendBrowser(ctx context.Context, params *runtimeprotocol.BrowserMessageParams) error {
	// 1. 写出通知，不等待服务端响应。
	return c.notify(ctx, "browser/send", params)
}

// DesktopAttachment 提供一次桌面接入的通道和可能收到的版本提示。
type DesktopAttachment struct {
	session.Lanes
	DesktopID           string
	HostVersionMismatch <-chan runtimeprotocol.DesktopHostVersionMismatchParams
}

// AttachDesktop 打开 Executor 的 GDS1 流，连接切换时本流结束。
func (c *clientImpl) AttachDesktop(ctx context.Context, executorID string, previewBytes *atomic.Uint64) (DesktopAttachment, error) {
	// 1. 在当前连接发送接入请求，返回读循环已登记的流。
	connection, err := c.getConnection(ctx, !c.opt.FailRequestsWhenDisconnected)
	if err != nil {
		return DesktopAttachment{}, err
	}
	var stream *desktopStream
	if err := connection.call(ctx, "desktop/attach", &runtime.AttachDesktopParams{ExecutorID: executorID, ProtocolVersion: session.Version}, &stream); err != nil {
		return DesktopAttachment{}, err
	}
	stream.preview = c.startDesktopPreview(stream.ctx, stream.desktopID, previewBytes)
	return DesktopAttachment{Lanes: session.Lanes{Control: stream, Preview: stream.preview}, DesktopID: stream.desktopID, HostVersionMismatch: stream.hostVersionMismatch}, nil
}

// OpenTerminal 请求 serve 为本连接新开一个终端。
func (c *clientImpl) OpenTerminal(ctx context.Context, request *TerminalOpenRequest) (*runtimeprotocol.TerminalOpenResult, error) {
	// 1. 提交 Executor、起始目录、初始行列数、客户端环境变量和打开终端的对话，返回终端信息。
	var result runtimeprotocol.TerminalOpenResult
	err := c.call(ctx, "terminal/open", &runtimeprotocol.TerminalOpenParams{
		ExecutorID:     request.ExecutorID,
		Directory:      request.Directory,
		Rows:           request.Rows,
		Cols:           request.Cols,
		Environment:    request.Environment,
		ConversationID: request.ConversationID,
	}, &result)
	if err != nil {
		return nil, err
	}
	return &result, nil
}

// AttachTerminal 请求 serve 把本连接接入已有终端。
func (c *clientImpl) AttachTerminal(ctx context.Context, terminalID string, cursor uint64) (*runtimeprotocol.TerminalAttachResult, error) {
	// 1. 提交终端 ID 和开始发送输出的位置，返回终端信息和 PTY 当前尺寸。
	var result runtimeprotocol.TerminalAttachResult
	err := c.call(ctx, "terminal/attach", &runtimeprotocol.TerminalAttachParams{TerminalID: terminalID, Cursor: cursor}, &result)
	if err != nil {
		return nil, err
	}
	return &result, nil
}

// ResetTerminal 请求 serve 丢掉终端保留的输出。
func (c *clientImpl) ResetTerminal(ctx context.Context, terminalID string) error {
	// 1. 按终端 ID 提交重置请求。
	return c.call(ctx, "terminal/reset", &runtimeprotocol.TerminalParams{TerminalID: terminalID}, nil)
}

// CloseTerminal 请求 serve 结束一个终端进程。
func (c *clientImpl) CloseTerminal(ctx context.Context, terminalID string) error {
	// 1. 按终端 ID 提交关闭请求。
	return c.call(ctx, "terminal/close", &runtimeprotocol.TerminalParams{TerminalID: terminalID}, nil)
}

// WriteTerminal 把输入字节写给 serve 上的终端。
func (c *clientImpl) WriteTerminal(terminalID string, data []byte) error {
	// 1. 写出输入通知，不等待 serve 处理；没有 ctx 可取消，连接断开时写出返回错误。
	return c.notify(context.Background(), "terminal/input", &runtimeprotocol.TerminalInputParams{
		TerminalID: terminalID,
		Data:       data,
	})
}

// SendTerminalInput 请求写入终端并等待 serve 响应。
func (c *clientImpl) SendTerminalInput(ctx context.Context, terminalID string, data []byte) error {
	return c.call(ctx, "terminal/input", &runtimeprotocol.TerminalInputParams{TerminalID: terminalID, Data: data}, nil)
}

// ResizeTerminal 把新的行列数告知 serve 上的终端。
func (c *clientImpl) ResizeTerminal(terminalID string, rows, cols uint16) error {
	// 1. 写出尺寸通知，不等待 serve 处理。
	return c.notify(context.Background(), "terminal/resize", &runtimeprotocol.TerminalResizeParams{
		TerminalID: terminalID,
		Rows:       rows,
		Cols:       cols,
	})
}

// ListProviders 读取 Provider 配置、默认模型和模型默认配置。
func (c *clientImpl) ListProviders(ctx context.Context) (providers []defs.ProviderConfig, defaultModel defs.ModelRef, defaults defs.ModelDefaults, err error) {
	// 1. 读取 Provider 列表、默认模型字符串和模型默认配置。
	var result runtimeprotocol.ListProvidersResult
	if err := c.call(ctx, "provider/list", nil, &result); err != nil {
		return nil, defs.ModelRef{}, defs.ModelDefaults{}, err
	}
	// 2. 默认模型为空时返回零值，否则解析后返回。
	if result.DefaultModel == "" {
		return result.Providers, defs.ModelRef{}, result.Defaults, nil
	}
	defaultModel, err = defs.ParseModelRef(result.DefaultModel)
	if err != nil {
		return nil, defs.ModelRef{}, defs.ModelDefaults{}, fmt.Errorf("provider/list: default_model: %w", err)
	}
	return result.Providers, defaultModel, result.Defaults, nil
}

// SetProvider 保存 Provider 配置和可选的默认模型，返回重新加载结果。
func (c *clientImpl) SetProvider(ctx context.Context, provider defs.ProviderConfig, defaultModel defs.ModelRef) (runtime.SetDefinitionsResult, error) {
	// 1. 提交完整 Provider 和非零值的默认模型。
	params := map[string]any{"provider": provider}
	if defaultModel != (defs.ModelRef{}) {
		params["default_model"] = defaultModel.String()
	}
	var result runtime.SetDefinitionsResult
	err := c.call(ctx, "provider/set", params, &result)
	return result, err
}

// DeleteProvider 删除 Provider，返回重新加载结果。
func (c *clientImpl) DeleteProvider(ctx context.Context, providerID string) (runtime.SetDefinitionsResult, error) {
	// 1. 提交 Provider ID，返回服务端结果。
	var result runtime.SetDefinitionsResult
	err := c.call(ctx, "provider/delete", map[string]any{"provider_id": providerID}, &result)
	return result, err
}

// SetDefaultModel 保存默认模型，返回重新加载结果。
func (c *clientImpl) SetDefaultModel(ctx context.Context, ref defs.ModelRef) (runtime.SetDefinitionsResult, error) {
	// 1. 提交模型引用，返回服务端结果。
	var result runtime.SetDefinitionsResult
	err := c.call(ctx, "config/setDefaultModel", map[string]any{"model": ref.String()}, &result)
	return result, err
}

// ReloadConfig 请求服务端重新加载配置。
func (c *clientImpl) ReloadConfig(ctx context.Context) (runtime.SetDefinitionsResult, error) {
	// 1. 发出重新加载请求并返回结果。
	var result runtime.SetDefinitionsResult
	err := c.call(ctx, "config/reload", nil, &result)
	return result, err
}

// ListExecutorConfigs 读取执行器配置和 local 的桌面配置。
func (c *clientImpl) ListExecutorConfigs(ctx context.Context) (runtimeprotocol.ListExecutorConfigsResult, error) {
	var result runtimeprotocol.ListExecutorConfigsResult
	err := c.call(ctx, "executor/config/list", nil, &result)
	return result, err
}

func (c *clientImpl) GetExecutorConnectCommands(ctx context.Context, executorID, serverURL string) (runtimeprotocol.GetExecutorConnectCommandsResult, error) {
	var result runtimeprotocol.GetExecutorConnectCommandsResult
	err := c.call(ctx, "executor/getConnectCommands", runtimeprotocol.GetExecutorConnectCommandsParams{ExecutorID: executorID, ServerURL: serverURL}, &result)
	return result, err
}

func (c *clientImpl) SubscribeExecutorStatus(ctx context.Context, executorID string) (defs.EnvdStatus, error) {
	var result runtimeprotocol.ExecutorStatusUpdatedParams
	err := c.call(ctx, "executor/subscribe", runtimeprotocol.ExecutorStatusParams{ExecutorID: executorID}, &result)
	return result.Status, err
}

func (c *clientImpl) UnsubscribeExecutorStatus(ctx context.Context, executorID string) error {
	return c.call(ctx, "executor/unsubscribe", runtimeprotocol.ExecutorStatusParams{ExecutorID: executorID}, nil)
}

// SetLocalDesktop 保存 local 桌面配置，返回重新加载结果。
func (c *clientImpl) SetLocalDesktop(ctx context.Context, desktop *defs.DesktopConfig) (runtime.SetDefinitionsResult, error) {
	var result runtime.SetDefinitionsResult
	err := c.call(ctx, "executor/setLocalDesktop", runtimeprotocol.SetLocalDesktopParams{Desktop: desktop}, &result)
	return result, err
}

// SetExecutor 保存 Executor 配置并热重载，返回重新加载结果。
func (c *clientImpl) SetExecutor(ctx context.Context, executor defs.ExecutorConfig) (runtime.SetDefinitionsResult, error) {
	var result runtime.SetDefinitionsResult
	err := c.call(ctx, "executor/set", runtimeprotocol.SetExecutorParams{Executor: executor}, &result)
	return result, err
}

// DeleteExecutor 删除 Executor 配置并热重载，返回重新加载结果。
func (c *clientImpl) DeleteExecutor(ctx context.Context, executorID string) (runtime.SetDefinitionsResult, error) {
	var result runtime.SetDefinitionsResult
	err := c.call(ctx, "executor/delete", runtimeprotocol.DeleteExecutorParams{ExecutorID: executorID}, &result)
	return result, err
}

// TestSSHExecutor 测试 SSH 连接与远端工作目录，返回规范后的绝对路径。
func (c *clientImpl) TestSSHExecutor(ctx context.Context, sshCfg defs.SSHExecutorConfig, workspaceDirectory string) (string, error) {
	var result runtimeprotocol.TestSSHExecutorResult
	err := c.call(ctx, "executor/test", runtimeprotocol.TestSSHExecutorParams{
		SSH:                sshCfg,
		WorkspaceDirectory: workspaceDirectory,
	}, &result)
	return result.ResolvedDirectory, err
}

// ListSSHConfigHosts 读取 serve 本机 ~/.ssh/config 里的主机列表。
func (c *clientImpl) ListSSHConfigHosts(ctx context.Context) ([]defs.SSHConfigHost, error) {
	var result runtimeprotocol.ListSSHConfigHostsResult
	err := c.call(ctx, "executor/sshConfigHosts", nil, &result)
	return result.Hosts, err
}

// ListCatalogProviders 读取模型目录中的服务列表。
func (c *clientImpl) ListCatalogProviders(ctx context.Context) ([]defs.CatalogProvider, error) {
	// 1. 请求目录服务列表，返回记录。
	var result runtimeprotocol.ListCatalogProvidersResult
	err := c.call(ctx, "catalog/providers/list", nil, &result)
	return result.Providers, err
}

// ListCatalogModels 读取目录中一个服务的模型。
func (c *clientImpl) ListCatalogModels(ctx context.Context, catalogProviderID string) (map[string]*defs.ProviderModelConfig, error) {
	// 1. 提交目录服务 ID，返回按模型 ID 索引的配置。
	var result runtimeprotocol.ProviderModelsResult
	err := c.call(ctx, "catalog/models/list", map[string]any{"provider_id": catalogProviderID}, &result)
	return result.Models, err
}

// FetchProviderModels 请求服务端从 Provider 上游读取模型。
func (c *clientImpl) FetchProviderModels(ctx context.Context, provider defs.ProviderConfig) (map[string]*defs.ProviderModelConfig, error) {
	// 1. 提交 Provider 配置，返回补全字段后的模型。
	var result runtimeprotocol.ProviderModelsResult
	err := c.call(ctx, "provider/fetchModels", map[string]any{"provider": provider}, &result)
	return result.Models, err
}

// GetContextUsage 读取对话内 Session 的上下文占用。
func (c *clientImpl) GetContextUsage(ctx context.Context, conversationID defs.ConversationID, sessionID defs.SessionID) (runtime.SessionContextUsage, error) {
	// 1. 提交对话和 Session ID，返回占用详情。
	var result runtime.SessionContextUsage
	err := c.call(ctx, "session/contextUsage", map[string]any{"conversation_id": conversationID, "session_id": sessionID}, &result)
	return result, err
}

// GetSessionDetails 读取对话内 Session 的模型、Executor、Skill 和工具配置。
func (c *clientImpl) GetSessionDetails(ctx context.Context, conversationID defs.ConversationID, sessionID defs.SessionID) (conversation.SessionDetails, error) {
	// 1. 提交对话和 Session ID，返回配置详情。
	var result conversation.SessionDetails
	err := c.call(ctx, "session/details", map[string]any{"conversation_id": conversationID, "session_id": sessionID}, &result)
	return result, err
}

// SetSessionAgent 返回切换后的记录；历史来源由订阅快照决定。
func (c *clientImpl) SetSessionAgent(ctx context.Context, params *runtimeprotocol.SetSessionAgentParams) (defs.Session, error) {
	result, err := callResult[runtimeprotocol.SessionResult](ctx, c, "session/setAgent", params)
	return result.Session, err
}

// SetSessionModel 保存 Session 模型和推理强度，返回更新后的记录。
func (c *clientImpl) SetSessionModel(ctx context.Context, request *SetSessionModelRequest) (defs.Session, error) {
	// 1. 提交 Session 的模型选择，返回保存结果。
	var result runtimeprotocol.SessionResult
	err := c.call(ctx, "session/setModel", map[string]any{
		"conversation_id": request.ConversationID,
		"session_id":      request.SessionID,
		"model":           request.Model,
	}, &result)
	return result.Session, err
}

// ListConversations 按筛选条件分页读取对话。
func (c *clientImpl) ListConversations(ctx context.Context, request *ListConversationsRequest) (ListConversationsResult, error) {
	// 1. 填写排序、页大小、归档状态和非空筛选条件。
	params := map[string]any{"order": request.Order, "limit": request.Limit, "archived": request.Archived}
	if len(request.Directories) > 0 {
		params["directories"] = request.Directories
	}
	if request.Project != nil {
		params["project"] = (*runtimeprotocol.ProjectParams)(request.Project)
	}
	if request.SearchTerm != "" {
		params["search_term"] = request.SearchTerm
	}
	if request.Source != "" {
		params["source"] = request.Source
	}
	if request.Cursor != (dao.RecordCursor[defs.ConversationID]{}) {
		params["cursor"] = request.Cursor
	}
	// 2. 请求对话列表，返回记录和下一页游标。
	var result runtimeprotocol.ListConversationsResult
	err := c.call(ctx, "conversation/list", params, &result)
	return ListConversationsResult{
		Conversations: result.Conversations,
		NextCursor:    result.NextCursor,
	}, err
}

// ListProjects 请求全部项目并返回解码后的项目列表。
func (c *clientImpl) ListProjects(ctx context.Context, source string) (projects []runtimeprotocol.Project, err error) {
	// 1. 按指定来源请求项目并解码结果。
	var result runtimeprotocol.ListProjectsResult
	err = c.call(ctx, "project/list", &runtimeprotocol.ListProjectsParams{Source: source}, &result)
	return result.Projects, err
}

// CreateProject 提交项目工作位置并返回项目记录。
func (c *clientImpl) CreateProject(ctx context.Context, location defs.WorkLocation) (project runtimeprotocol.Project, err error) {
	// 1. 发送工作位置并解码项目。
	params := runtimeprotocol.ProjectParams(location)
	err = c.call(ctx, "project/create", &params, &project)
	return project, err
}

// SetProjectName 提交指定项目的新名称。
func (c *clientImpl) SetProjectName(ctx context.Context, location defs.WorkLocation, name string) (err error) {
	// 1. 发送项目位置和名称，返回服务端错误。
	return c.call(ctx, "project/setName", &runtimeprotocol.SetProjectNameParams{
		ProjectParams: runtimeprotocol.ProjectParams(location),
		Name:          name,
	}, nil)
}

// DeleteProject 请求删除指定工作位置的项目。
func (c *clientImpl) DeleteProject(ctx context.Context, location defs.WorkLocation) (err error) {
	// 1. 发送项目位置，返回服务端错误。
	params := runtimeprotocol.ProjectParams(location)
	return c.call(ctx, "project/delete", &params, nil)
}

// ForkConversation 按截取点复制对话，返回新对话记录。
func (c *clientImpl) ForkConversation(ctx context.Context, request *ForkConversationRequest) (defs.Conversation, error) {
	// 1. 提交来源、截取点、模型、Executor 和环境变量设置，以及是否临时，返回新对话。
	var result runtimeprotocol.ConversationResult
	err := c.call(ctx, "conversation/fork", &runtimeprotocol.ForkConversationParams{
		SourceSessionID:  request.SourceSessionID,
		ConversationID:   request.ConversationID,
		BeforeTurnID:     request.BeforeTurnID,
		LastTurnID:       request.LastTurnID,
		Model:            request.Model,
		ExecutorSettings: request.ExecutorSettings,
		Environment:      request.Environment,
		Ephemeral:        request.Ephemeral,
	}, &result)
	return result.Conversation, err
}

// SetConversationArchived 保存对话归档状态，返回对话记录。
func (c *clientImpl) SetConversationArchived(ctx context.Context, request *SetConversationArchivedRequest) (defs.Conversation, error) {
	// 1. 提交对话 ID 和归档状态，返回保存结果。
	var result runtimeprotocol.ConversationResult
	err := c.call(ctx, "conversation/setArchived", map[string]any{"conversation_id": request.ConversationID, "archived": request.Archived}, &result)
	return result.Conversation, err
}

// DeleteConversation 请求删除对话及其 Session 和历史。
func (c *clientImpl) DeleteConversation(ctx context.Context, request *DeleteConversationRequest) error {
	// 1. 提交要删除的对话 ID，返回删除结果。
	return c.call(ctx, "conversation/delete", map[string]any{"conversation_id": request.ConversationID}, nil)
}

// GetConversation 读取已保存的对话记录。
func (c *clientImpl) GetConversation(ctx context.Context, conversationID defs.ConversationID) (defs.Conversation, error) {
	// 1. 提交对话 ID，返回服务端记录。
	var result runtimeprotocol.ConversationResult
	err := c.call(ctx, "conversation/read", map[string]any{"conversation_id": conversationID}, &result)
	return result.Conversation, err
}

// GetSessionByID 按 Session ID 读取记录。
func (c *clientImpl) GetSessionByID(ctx context.Context, sessionID defs.SessionID) (defs.Session, error) {
	// 1. 提交 Session ID，返回记录或查询错误。
	var result runtimeprotocol.SessionResult
	err := c.call(ctx, "session/get", map[string]any{"session_id": sessionID}, &result)
	return result.Session, err
}

// ListSessions 分页读取对话内的 Session。
func (c *clientImpl) ListSessions(ctx context.Context, request *ListSessionsRequest) (ListSessionsResult, error) {
	// 1. 提交分页条件，返回 Session 记录和下一页游标。
	var result runtimeprotocol.ListSessionsResult
	err := c.call(ctx, "session/list", &runtimeprotocol.ListSessionsParams{
		ConversationID:  request.ConversationID,
		Filter:          request.Filter,
		SourceSessionID: request.SourceSessionID,
		Order:           request.Order,
		Cursor:          request.Cursor,
		Limit:           request.Limit,
	}, &result)
	return ListSessionsResult{
		Sessions:      result.Sessions,
		AppliedFilter: result.AppliedFilter, TotalMatched: result.TotalMatched, Truncated: result.Truncated, Hint: result.Hint,
		NextCursor: result.NextCursor,
	}, err
}

// ReadSessionHistory 读取后代在 fork 之后的本地历史。
func (c *clientImpl) ReadSessionHistory(ctx context.Context, params *runtimeprotocol.ReadSessionHistoryParams) (runtimeprotocol.ListItemsResult, error) {
	return callResult[runtimeprotocol.ListItemsResult](ctx, c, "session/history", params)
}

// ListItems 分页读取 Session 日志。
func (c *clientImpl) ListItems(ctx context.Context, request *ListItemsRequest) (ListItemsResult, error) {
	// 1. 提交对话、Session 和分页条件，返回 Item 及下一页流水号。
	var result runtimeprotocol.ListItemsResult
	err := c.call(ctx, "session/items/list", &runtimeprotocol.ListItemsParams{
		ConversationID: request.ConversationID,
		SessionID:      request.SessionID,
		Order:          request.Order,
		Cursor:         request.Cursor,
		Limit:          request.Limit,
	}, &result)
	return ListItemsResult{
		Items:      result.Items,
		NextCursor: result.NextCursor,
	}, err
}

// ListTurns 分页读取 Session 的 Turn。
func (c *clientImpl) ListTurns(ctx context.Context, request *ListTurnsRequest) (ListTurnsResult, error) {
	// 1. 提交对话、Session 和分页条件，返回 Turn 记录和下一页游标。
	var result runtimeprotocol.ListTurnsResult
	err := c.call(ctx, "session/turns/list", &runtimeprotocol.ListTurnsParams{
		ConversationID: request.ConversationID,
		SessionID:      request.SessionID,
		Order:          request.Order,
		Cursor:         request.Cursor,
		Limit:          request.Limit,
	}, &result)
	return ListTurnsResult{
		Turns:      result.Turns,
		NextCursor: result.NextCursor,
	}, err
}

// GetTurns 按 ID 顺序读取 Session 中的 Turn。
func (c *clientImpl) GetTurns(ctx context.Context, request *GetTurnsRequest) ([]defs.Turn, error) {
	// 1. 提交 Turn ID 列表，返回服务端找到的记录。
	var result runtimeprotocol.GetTurnsResult
	err := c.call(ctx, "session/turns/get", &runtimeprotocol.GetTurnsParams{
		ConversationID: request.ConversationID,
		SessionID:      request.SessionID,
		TurnIDs:        request.TurnIDs,
	}, &result)
	return result.Turns, err
}

// SetConversationTitle 保存对话标题。
func (c *clientImpl) SetConversationTitle(ctx context.Context, conversationID defs.ConversationID, title string) error {
	// 1. 提交对话 ID 和标题，返回保存结果。
	return c.call(ctx, "conversation/setTitle", map[string]any{"conversation_id": conversationID, "title": title}, nil)
}

// SetConversationExecutorSettings 替换对话的完整 Executor 设置。
func (c *clientImpl) SetConversationExecutorSettings(ctx context.Context, conversationID defs.ConversationID, settings defs.ExecutorSettings) (defs.Conversation, error) {
	// 1. 提交新设置，返回保存后的对话记录。
	var result runtimeprotocol.ConversationResult
	err := c.call(ctx, "conversation/setExecutorSettings", &runtimeprotocol.SetExecutorSettingsParams{
		ConversationID:   conversationID,
		ExecutorSettings: settings,
	}, &result)
	return result.Conversation, err
}

// SubmitInput 向根 Session 提交用户输入。
func (c *clientImpl) SubmitInput(ctx context.Context, request *SubmitInputRequest) (defs.ItemID, error) {
	// 1. 沿用调用方的输入编号，未指定时为本次调用分配一次。
	inputID := request.InputID
	if inputID == "" {
		inputID = defs.InputID(uuid.NewString())
	}
	params := map[string]any{
		"conversation_id": request.ConversationID,
		"input_id":        inputID,
		"mode":            request.Mode,
		"content":         request.Content,
	}
	// 2. 首次发送前按配置取得连接，未发送的拒绝不进入重试。
	connection, err := c.getConnection(ctx, !c.opt.FailRequestsWhenDisconnected)
	if err != nil {
		return "", err
	}
	// 3. 已发送后断线且允许重试时等待恢复，用同一 InputID 再次提交。
	for {
		var result runtimeprotocol.SubmitInputResult
		err = connection.call(ctx, "conversation/submitInput", params, &result)
		if c.opt.DisableSubmitInputRetry || !errors.Is(err, ErrConnectionLost) {
			return result.ItemID, err
		}
		connection, err = c.getConnection(ctx, true)
		if err != nil {
			return "", err
		}
	}
}

// InterruptTurn 请求中断对话根 Session 的 Turn。
func (c *clientImpl) InterruptTurn(ctx context.Context, conversationID defs.ConversationID) (defs.TurnID, error) {
	// 1. 提交对话 ID，返回被中断的 Turn ID。
	var result runtimeprotocol.InterruptTurnResult
	err := c.call(ctx, "conversation/interruptTurn", map[string]any{"conversation_id": conversationID}, &result)
	return result.TurnID, err
}

// CompactContext 请求根 Session 运行一次上下文压缩。
func (c *clientImpl) CompactContext(ctx context.Context, conversationID defs.ConversationID) (defs.TurnID, error) {
	// 1. 提交对话 ID，返回压缩 Turn 的 ID。
	var result runtimeprotocol.CompactContextResult
	err := c.call(ctx, "conversation/compact", map[string]any{"conversation_id": conversationID}, &result)
	return result.TurnID, err
}

// OpenConversation 请求切换并同步对话，返回首次同步结果。
func (c *clientImpl) OpenConversation(ctx context.Context, request *OpenConversationRequest) (defs.Conversation, error) {
	// 1. 用本次目标替换之前跟随的会话。
	return c.openReading(ctx, request, false)
}

// OpenConversationSession 在指定对话内追加会话，等待首次同步。
func (c *clientImpl) OpenConversationSession(ctx context.Context, request *OpenConversationRequest) (defs.Conversation, error) {
	// 1. 保留同对话中已有的订阅。
	return c.openReading(ctx, request, true)
}

// openReading 提交阅读意图并等待首份快照或取消。
func (c *clientImpl) openReading(ctx context.Context, request *OpenConversationRequest, appendSession bool) (defs.Conversation, error) {
	// 1. 将打开请求交给事件循环。
	reply := make(chan conversationOpenResult, 1)
	if err := c.sendFromCaller(ctx, &conversationOpenRequested{
		request:       request,
		appendSession: appendSession,
		reply:         reply,
	}); err != nil {
		return defs.Conversation{}, err
	}
	// 2. 等待首次同步结果、调用取消或客户端停止。
	select {
	case result := <-reply:
		return result.conversation, result.err
	case <-ctx.Done():
		return defs.Conversation{}, ctx.Err()
	case <-c.stopped:
		return defs.Conversation{}, ErrClientStopped
	}
}

// CloseConversation 请求释放阅读目标，等待退订完成。
func (c *clientImpl) CloseConversation(ctx context.Context) (err error) {
	// 1. 归还整个对话的订阅。
	return c.closeReading(ctx, nil)
}

// CloseConversationSession 归还一个会话的内容订阅。
func (c *clientImpl) CloseConversationSession(ctx context.Context, conversationID defs.ConversationID, sessionID defs.SessionID) error {
	// 1. 指定要归还的会话。
	return c.closeReading(ctx, &runtimeprotocol.SessionParams{ConversationID: conversationID, SessionID: sessionID})
}

// closeReading 提交退订请求并等待退订完成。
func (c *clientImpl) closeReading(ctx context.Context, target *runtimeprotocol.SessionParams) error {
	// 1. 将关闭请求交给事件循环。
	reply := make(chan error, 1)
	if err := c.sendFromCaller(ctx, &conversationCloseRequested{reply: reply, target: target}); err != nil {
		return err
	}
	// 2. 等待退订结果、调用取消或客户端停止。
	select {
	case err := <-reply:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-c.stopped:
		return ErrClientStopped
	}
}

// call 等待可用连接，发出请求并返回响应结果。
func (c *clientImpl) call(ctx context.Context, method string, params any, result any) error {
	// 1. 向事件循环请求连接，未连接时按调用方策略等待或立即失败。
	connection, err := c.getConnection(ctx, !c.opt.FailRequestsWhenDisconnected)
	if err != nil {
		return err
	}
	// 2. 通过取得的连接发送请求并等待响应。
	return connection.call(ctx, method, params, result)
}

// callResult 返回已解码的 RPC 结果和调用错误。
func callResult[T any](ctx context.Context, c *clientImpl, method string, params any) (T, error) {
	var result T
	err := c.call(ctx, method, params, &result)
	return result, err
}

// notify 在已连接的连接上写出通知。
func (c *clientImpl) notify(ctx context.Context, method string, params any) error {
	// 1. 请求可用连接，不等待重连，未连接时返回 ErrConnectionLost。
	connection, err := c.getConnection(ctx, false)
	if err != nil {
		return err
	}
	// 2. 在取得的连接上写出通知。
	return connection.notify(ctx, method, params)
}

// getConnection 向事件循环取得连接，按参数选择是否等待重连。
func (c *clientImpl) getConnection(ctx context.Context, isWaitingForReconnect bool) (*clientConnection, error) {
	// 1. 提交连接请求和等待选项。
	reply := make(chan *clientConnection, 1)
	if err := c.sendFromCaller(ctx, &connectionRequested{
		reply:                 reply,
		isWaitingForReconnect: isWaitingForReconnect,
	}); err != nil {
		return nil, err
	}
	// 2. 返回连接，或返回未连接、调用取消、客户端停止错误。
	select {
	case connection := <-reply:
		if connection == nil {
			return nil, ErrConnectionLost
		}
		return connection, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.stopped:
		return nil, ErrClientStopped
	}
}

// sendFromCaller 将调用方请求交给事件循环。
func (c *clientImpl) sendFromCaller(ctx context.Context, input clientLoopInput) error {
	// 1. 发送请求，调用取消或客户端停止时返回错误。
	select {
	case c.loopInputs <- input:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-c.stopped:
		return ErrClientStopped
	}
}

// sendFromTask 将后台任务结果交给事件循环。
func (c *clientImpl) sendFromTask(ctx context.Context, input clientLoopInput) {
	// 1. 发送任务结果，运行上下文结束时放弃发送并返回。
	select {
	case c.loopInputs <- input:
	case <-ctx.Done():
	}
}

// emit 向调用方交付一个事件。
func (c *clientImpl) emit(ctx context.Context, event ClientEvent) {
	// 1. 将事件写入事件通道，运行上下文结束时放弃发送并返回。
	select {
	case c.events <- event:
	case <-ctx.Done():
	}
}

// startConnecting 启动延迟连接任务，将连接结果交回事件循环。
func (c *clientImpl) startConnecting(ctx context.Context, delay time.Duration) {
	// 1. 延迟由循环计时，已有拨号时不启动第二次尝试。
	if c.isConnecting {
		return
	}
	if delay > 0 {
		c.reconnectTimer = time.NewTimer(delay)
		return
	}
	c.isConnecting = true
	c.connectionNumber++
	connectionNumber := c.connectionNumber
	// 2. 拨号和初始化在任务中执行，结果交回循环。
	c.tasks.Go(func() {
		ready, err := c.connect(ctx, connectionNumber)
		if err != nil {
			c.sendFromTask(ctx, &connectionFailed{err: err})
			return
		}
		c.sendFromTask(ctx, ready)
	})
}

// connect 建立并初始化连接，返回连接、拨号路径和服务端身份。
func (c *clientImpl) connect(ctx context.Context, connectionNumber uint64) (*connectionReady, error) {
	// 1. 使用地址和 token 拨号。
	conn, worldRoute, err := c.peerDialer.DialRPC(ctx, c.opt.URL, c.opt.Token, c.opt.WorldTarget)
	if err != nil {
		return nil, err
	}
	initializeCtx, stopInitialize := context.WithTimeout(ctx, dialTimeout)
	defer stopInitialize()
	// 2. 完成认证及初始化，再启动正常读写循环。
	connection := newClientConnection(ctx, conn, c.loopInputs)
	connection.rpcConnectionID = connectionNumber
	connection.rpcSamples = c.rpcSamples
	connection.rpcDropped = &c.rpcDropped
	connection.rpcDropWake = c.rpcDropWake
	connection.rpcLogPaused = &c.rpcLogPaused
	result, err := connection.initialize(initializeCtx, c.opt.WorldTarget != nil, c.opt.Token)
	if err != nil {
		connection.cancelConnection(err)
		_ = conn.Close()
		return nil, err
	}
	c.tasks.Go(func() {
		err := connection.Run()
		c.sendFromTask(ctx, &connectionLost{
			connection: connection,
			err:        err,
		})
	})
	return &connectionReady{connection: connection, worldRoute: worldRoute, InitializeResult: result}, nil
}

// handleConnectionRequested 回复可用连接，或登记等待重连的调用。
func (c *clientImpl) handleConnectionRequested(input *connectionRequested) {
	// 1. 当前连接仍在读取时立即回复。
	if c.connection != nil && !c.connection.isClosed() {
		input.reply <- c.connection
		return
	}
	// 2. 未连接时按参数回复 nil，或登记等待下一次连接。
	if !input.isWaitingForReconnect {
		input.reply <- nil
		return
	}
	c.connectionWaiters = append(c.connectionWaiters, input.reply)
}

// handleConnectionReady 启用新连接，唤醒调用并同步已打开的对话。
func (c *clientImpl) handleConnectionReady(ctx context.Context, input *connectionReady) {
	// 1. 结束本次尝试，新连接已关闭时安排重连。
	c.isConnecting = false
	failedAttempts := c.failedConnectAttempts
	c.failedConnectAttempts = 0
	if input.connection.isClosed() {
		c.scheduleReconnect(ctx, ErrConnectionLost)
		return
	}
	// 2. 保存连接，交付连接成功事件并回复等待的调用。
	c.connection = input.connection
	if failedAttempts > 0 {
		telemetry.GetLogger(ctx).Info("runtime connection restored", "failed_attempts", failedAttempts)
	}
	c.emit(ctx, &ConnectionChanged{
		State:      ConnectionConnected,
		ServerID:   input.ServerID,
		ServerInfo: input.ServerInfo,
		WorldRoute: input.worldRoute,
	})
	for _, waiter := range c.connectionWaiters {
		waiter <- c.connection
	}
	c.connectionWaiters = nil
	// 3. 恢复全局订阅和已打开的对话。
	c.runningSubscription.start(ctx)
	c.terminalsSubscription.start(ctx)
	if c.openedConversation == nil {
		return
	}
	c.startConversationSync(ctx, c.openedConversation)
}

// handleConnectionFailed 处理连接失败并决定是否重连。
func (c *clientImpl) handleConnectionFailed(ctx context.Context, input *connectionFailed) error {
	// 1. 结束本次尝试；认证失败和 initialize 被拒绝时返回错误，其他失败安排退避重连。
	c.isConnecting = false
	if errors.Is(input.err, worldpeer.ErrUnauthorized) || errors.Is(input.err, ErrInitializeRejected) {
		return input.err
	}
	c.scheduleReconnect(ctx, input.err)
	return nil
}

// handleConnectionLost 处理当前连接断开，安排重连。
func (c *clientImpl) handleConnectionLost(ctx context.Context, input *connectionLost) {
	// 1. 忽略旧连接的结束通知，清除当前连接并安排重连。
	if input.connection != c.connection {
		return
	}
	c.connection = nil
	if open := c.openedConversation; open != nil {
		if open.sync != nil {
			open.sync.cancel()
			open.sync = nil
		}
		open.snapshot = ConversationSynced{}
		open.subscribeStarted = false
		for _, s := range open.sessions {
			if s.sync != nil {
				s.sync.cancel()
				s.sync = nil
			}
			if open.isMultiSessionReading && s.subscribed {
				c.emit(ctx, &SessionSyncing{ConversationID: open.id, SessionID: s.request.SessionID})
			}
			s.subscribed = false
			s.subscribeStarted = false
		}
	}
	c.runningSubscription.handleConnectionLost(ctx, input.err)
	c.terminalsSubscription.handleConnectionLost(ctx, input.err)
	c.scheduleReconnect(ctx, input.err)
}

// scheduleReconnect 记录连接失败，交付重连事件并安排下次连接。
func (c *clientImpl) scheduleReconnect(ctx context.Context, reason error) {
	// 1. 累计失败次数，计算延迟并记录断开原因。
	c.failedConnectAttempts++
	delay := getReconnectDelay(c.failedConnectAttempts)
	if c.failedConnectAttempts == 1 {
		telemetry.GetLogger(ctx).Warn("runtime connection lost, reconnecting", "error", reason, "attempt", c.failedConnectAttempts, "retry_in_ms", delay.Milliseconds())
	}
	// 2. 交付重连次数和等待时长，启动延迟连接任务。
	c.emit(ctx, &ConnectionChanged{
		State:   ConnectionReconnecting,
		Err:     reason,
		Attempt: c.failedConnectAttempts,
		RetryIn: delay,
	})
	c.startConnecting(ctx, delay)
}

// handleConversationOpenRequested 替换阅读目标或追加会话，在共享订阅就绪后同步内容。
func (c *clientImpl) handleConversationOpenRequested(ctx context.Context, input *conversationOpenRequested) {
	// 1. 离线立即失败时保留原阅读目标。
	if c.opt.FailRequestsWhenDisconnected && (c.connection == nil || c.connection.isClosed()) {
		input.reply <- conversationOpenResult{err: ErrConnectionLost}
		return
	}
	req := *input.request
	open := c.openedConversation
	if open != nil && (!input.appendSession || open.id != req.ConversationID) {
		c.releaseReading(ctx, open, nil, errors.New("another conversation was opened"), nil)
		open = nil
	}
	// 2. 建立对话意图，已有相同会话时共享首次打开结果。
	if open == nil {
		open = &openedConversation{
			id:          req.ConversationID,
			environment: slices.Clone(req.Environment),
			openRequest: req.OpenRequest,
		}
		c.openedConversation = open
	}
	open.isMultiSessionReading = input.appendSession
	req.SessionID = cmp.Or(req.SessionID, open.snapshot.Conversation.RootSessionID)
	if session := open.getSessionSubscription(req.SessionID); session != nil {
		if session.subscribed && len(session.openReplies) == 0 {
			input.reply <- conversationOpenResult{conversation: open.snapshot.Conversation}
		} else {
			session.openReplies = append(session.openReplies, input.reply)
		}
		return
	}
	session := &conversationSessionSubscription{request: req, openReplies: []chan conversationOpenResult{input.reply}}
	open.sessions = append(open.sessions, session)
	// 3. 首个目标启动共享同步；已打开对话只同步新增会话。
	if c.connection != nil && open.sync == nil {
		if open.snapshot.ConversationID == "" {
			c.startConversationSync(ctx, open)
		} else {
			c.startSessionSync(ctx, open, session, false, nil, nil)
		}
	}
}

// getSessionSubscription 查找对话中登记的内容订阅。
func (o *openedConversation) getSessionSubscription(id defs.SessionID) *conversationSessionSubscription {
	// 1. 按跟随的会话返回订阅。
	for _, session := range o.sessions {
		if session.request.SessionID == id {
			return session
		}
	}
	return nil
}

// handleConversationCloseRequested 归还指定范围的订阅，不改变其他阅读目标。
func (c *clientImpl) handleConversationCloseRequested(ctx context.Context, input *conversationCloseRequested) {
	// 1. 确认仍跟随请求指定的目标。
	open := c.openedConversation
	if open == nil || input.target != nil && open.id != input.target.ConversationID {
		input.reply <- nil
		return
	}
	var session *conversationSessionSubscription
	if input.target != nil {
		session = open.getSessionSubscription(input.target.SessionID)
		if session == nil {
			input.reply <- nil
			return
		}
	}
	// 2. 清除意图并在退订结束后回复。
	c.releaseReading(ctx, open, session, errors.New("reading target was closed"), input.reply)
}

// releaseReading 移除一个会话或整个对话，归还订阅后回复尚在等待的调用。
func (c *clientImpl) releaseReading(ctx context.Context, open *openedConversation, session *conversationSessionSubscription, reason error, reply chan error) {
	// 1. 从阅读集合移除目标，并取消仍在进行的同步。
	sessions := open.sessions
	if session == nil {
		c.openedConversation = nil
		if open.sync != nil {
			open.sync.cancel()
		}
	} else {
		sessions = []*conversationSessionSubscription{session}
		open.sessions = slices.DeleteFunc(open.sessions, func(s *conversationSessionSubscription) bool { return s == session })
	}
	var ids []defs.SessionID
	var waiters []chan conversationOpenResult
	for _, s := range sessions {
		if s.sync != nil {
			s.sync.cancel()
			s.sync = nil
		}
		if s.subscribeStarted {
			ids = append(ids, s.request.SessionID)
		}
		waiters = append(waiters, s.openReplies...)
		s.openReplies = nil
	}
	// 2. 按顺序归还连接上的目标，打开失败时先释放服务端订阅再返回原错误。
	releaseConversation := session == nil && open.subscribeStarted
	connection := c.connection
	previous := c.conversationUnsubscribeDone
	done := make(chan struct{})
	c.conversationUnsubscribeDone = done
	c.tasks.Go(func() {
		defer close(done)
		var err error
		if connection != nil && !connection.isClosed() {
			if previous != nil {
				<-previous
			}
			callCtx, cancel := context.WithTimeout(ctx, dialTimeout)
			defer cancel()
			if releaseConversation {
				err = connection.call(callCtx, "conversation/unsubscribe", &runtimeprotocol.ConversationParams{ConversationID: open.id}, nil)
			}
			for _, id := range ids {
				err = errors.Join(err, connection.call(callCtx, "session/unsubscribe", &runtimeprotocol.SessionParams{ConversationID: open.id, SessionID: id}, nil))
			}
		}
		c.sendFromTask(ctx, &readingSubscriptionsReleased{done: done})
		for _, waiter := range waiters {
			waiter <- conversationOpenResult{err: reason}
		}
		if reply != nil {
			reply <- err
		}
	})
}

// startConversationSync 打开对话，取得共享标题和会话树。
func (c *clientImpl) startConversationSync(ctx context.Context, open *openedConversation) {
	// 1. 替换该对话的同步任务，记录此次连接和上次退订的结束信号。
	if open.sync != nil {
		open.sync.cancel()
	}
	syncCtx, cancel := context.WithCancel(ctx)
	sync := &readingSync{cancel: cancel}
	open.sync = sync
	connection, previous := c.connection, c.conversationUnsubscribeDone
	replace := open.snapshot.ConversationID != ""
	params := runtimeprotocol.OpenConversationParams{ConversationID: open.id, Environment: open.environment}
	c.tasks.Go(func() {
		// 2. 读取记录并登记共享订阅，订阅时的标题优先于打开结果。
		event := &conversationSubscriptionSynced{conversation: open, sync: sync}
		if previous != nil {
			<-previous
		}
		var record runtimeprotocol.ConversationResult
		event.err = connection.call(syncCtx, "conversation/open", &params, &record)
		if event.err == nil {
			sessionInfos := make(chan []runtime.SessionRuntimeInfo, 1)
			sessionSubscribed := make(chan struct{})
			c.sendFromTask(syncCtx, &readingConversationOpened{
				conversation:      open,
				sync:              sync,
				rootSession:       record.Conversation.RootSessionID,
				sessionInfos:      sessionInfos,
				sessionSubscribed: sessionSubscribed,
			})
			target := runtimeprotocol.ConversationParams{ConversationID: params.ConversationID}
			if replace {
				event.err = connection.call(syncCtx, "conversation/unsubscribe", &target, nil)
				if event.err != nil {
					c.sendFromTask(syncCtx, event)
					return
				}
			}
			c.sendFromTask(syncCtx, &readingSubscriptionStarting{conversation: open, sync: sync})
			var status runtimeprotocol.SubscribeConversationResult
			event.err = connection.call(syncCtx, "conversation/subscribe", &target, &status)
			// 3. 两个订阅都已应答后发布共享结果，再允许会话读取历史。
			if event.err == nil {
				select {
				case <-sessionSubscribed:
				case <-syncCtx.Done():
					return
				}
			}
			record.Conversation.Title = status.Title
			event.snapshot = ConversationSynced{
				ConversationID: open.id,
				OpenRequest:    open.openRequest,
				Conversation:   record.Conversation,
				SessionInfos:   status.Sessions,
			}
			c.sendFromTask(syncCtx, event)
			sessionInfos <- status.Sessions
			return
		}
		c.sendFromTask(syncCtx, event)
	})
}

// handleReadingSubscriptionStarting 记录需要退订的请求，并丢弃旧订阅通知。
func (c *clientImpl) handleReadingSubscriptionStarting(input *readingSubscriptionStarting) {
	// 1. 只登记仍在执行的订阅操作。
	open := input.conversation
	if c.openedConversation != open {
		return
	}
	subscription := "conversation"
	if s := input.session; s != nil {
		if s.sync != input.sync {
			return
		}
		s.subscribeStarted = true
		subscription = "session"
	} else {
		if open.sync != input.sync {
			return
		}
		open.subscribeStarted = true
	}
	input.sync.pending = slices.DeleteFunc(input.sync.pending, func(n *receivedNotification) bool { return n.params.Subscription == subscription })
}

// handleReadingConversationOpened 解析根会话并并行启动首个内容订阅。
func (c *clientImpl) handleReadingConversationOpened(ctx context.Context, input *readingConversationOpened) {
	// 1. 当前同步才可启动订阅，根会话身份同时用于此后退订。
	open := input.conversation
	if c.openedConversation != open || open.sync != input.sync {
		return
	}
	var first *conversationSessionSubscription
	for _, session := range open.sessions {
		session.request.SessionID = cmp.Or(session.request.SessionID, input.rootSession)
		if first == nil && session.sync == nil && (!session.subscribed || !open.isMultiSessionReading) {
			first = session
		}
	}
	if first == nil {
		close(input.sessionSubscribed)
		return
	}
	c.startSessionSync(ctx, open, first, first.subscribed, input.sessionInfos, input.sessionSubscribed)
}

// handleConversationSubscriptionSynced 发布共享快照，并独立启动各会话的内容同步。
func (c *clientImpl) handleConversationSubscriptionSynced(ctx context.Context, input *conversationSubscriptionSynced) {
	// 1. 仅接受该订阅本次同步的结果；断线后由重连重新同步。
	open := input.conversation
	if c.openedConversation != open || open.sync != input.sync {
		return
	}
	open.sync.cancel()
	open.sync = nil
	if input.err != nil {
		if errors.Is(input.err, ErrConnectionLost) {
			return
		}
		c.failReading(ctx, open, nil, input.err)
		return
	}
	// 2. 保存共享记录；多会话立即公布，单会话随首次内容快照交付。
	open.snapshot = input.snapshot
	if open.isMultiSessionReading {
		snapshot := open.snapshot
		c.emit(ctx, &snapshot)
	}
	for _, session := range open.sessions {
		session.request.SessionID = cmp.Or(session.request.SessionID, open.snapshot.Conversation.RootSessionID)
		if session.sync == nil && (!session.subscribed || !open.isMultiSessionReading) {
			c.startSessionSync(ctx, open, session, session.subscribed, nil, nil)
		}
	}
	for _, notification := range input.sync.pending {
		c.handleReadingNotification(ctx, open, notification)
	}
}

// startSessionSync 按会话订阅快照，并补齐这个会话的历史。
func (c *clientImpl) startSessionSync(ctx context.Context, open *openedConversation, session *conversationSessionSubscription, replace bool, sharedSessionInfos <-chan []runtime.SessionRuntimeInfo, sessionSubscribed chan<- struct{}) {
	// 1. 读取该会话的已交付位置、首屏选项和外部历史标记。
	syncCtx, cancel := context.WithCancel(ctx)
	sync := &readingSync{cancel: cancel}
	session.sync = sync
	req, from, source := session.request, session.lastSavedOrdinal, session.historySource
	sessionInfos := open.snapshot.SessionInfos
	connection, previous := c.connection, c.conversationUnsubscribeDone
	c.tasks.Go(func() {
		// 2. 只登记目标内容，失败或尚待恢复时交付对应结果。
		if previous != nil {
			<-previous
		}
		params := runtimeprotocol.SessionParams{ConversationID: req.ConversationID, SessionID: req.SessionID}
		event := &sessionSubscriptionSynced{conversation: open, session: session, sync: sync}
		if replace {
			event.err = connection.call(syncCtx, "session/unsubscribe", &params, nil)
			if event.err != nil {
				if sessionSubscribed != nil {
					close(sessionSubscribed)
				}
				c.sendFromTask(syncCtx, event)
				return
			}
		}
		c.sendFromTask(syncCtx, &readingSubscriptionStarting{conversation: open, session: session, sync: sync})
		var content runtimeprotocol.SubscribeSessionResult
		event.err = connection.call(syncCtx, "session/subscribe", &params, &content)
		// 3. 共享订阅返回后识别外部会话，再选择历史的读取方式。
		if sharedSessionInfos != nil {
			close(sessionSubscribed)
			select {
			case sessionInfos = <-sharedSessionInfos:
			case <-syncCtx.Done():
				return
			}
		}
		var record defs.Session
		for _, info := range sessionInfos {
			if info.Session.ID == req.SessionID {
				record = info.Session
				break
			}
		}
		external := record.External != nil
		var rpcErr *ResponseError
		if external && errors.As(event.err, &rpcErr) && !errors.Is(event.err, ErrExternalSessionRestore) {
			event.err = fmt.Errorf("%w: %w", ErrExternalSessionRestore, event.err)
		}
		snapshot := SessionSynced{
			ConversationID:   req.ConversationID,
			SessionID:        req.SessionID,
			External:         external,
			HistorySource:    content.HistorySource,
			Restoring:        content.Restoring,
			LastSavedOrdinal: content.LastSavedOrdinal,
			PendingInputs:    content.PendingInputs,
			StreamingItems:   content.StreamingItems,
			Options:          content.Options,
			Capabilities:     content.Capabilities,
			Commands:         content.Commands,
		}
		// 4. 零轮交接沿用前任历史；换源后旧序号失效，普通外部回放也须替换同序号内容。
		changed := source != "" && source != content.HistorySource
		limit := historyPageSize
		if content.Restoring {
			snapshot.HistoryAction = HistoryWait
		} else if changed || external && record.AgentHandoff == nil {
			snapshot.HistoryAction = HistoryReplace
			from = 0
			if !changed && !req.WaitForHistory {
				limit = 50
				from = content.LastSavedOrdinal - min(content.LastSavedOrdinal, storage.Ordinal(limit))
			}
		}
		if event.err == nil && !content.Restoring && !req.SkipHistory && content.LastSavedOrdinal > from {
			snapshot.Items, event.err = listItemsBetween(syncCtx, connection, params, from, content.LastSavedOrdinal, limit)
		}
		event.snapshot = snapshot
		c.sendFromTask(syncCtx, event)
	})
}

// handleSessionSubscriptionSynced 发布内容快照、回复打开请求并交付该会话暂存的通知。
func (c *clientImpl) handleSessionSubscriptionSynced(ctx context.Context, input *sessionSubscriptionSynced) {
	// 1. 忽略已关闭目标的结果；一个会话失败只放弃该阅读目标。
	open, session := input.conversation, input.session
	if c.openedConversation != open || session.sync != input.sync {
		return
	}
	session.sync.cancel()
	session.sync = nil
	if input.err != nil {
		if errors.Is(input.err, ErrConnectionLost) {
			return
		}
		c.failReading(ctx, open, session, input.err)
		return
	}
	// 2. 保存续传位置，遵守等待外部完整历史的打开选项。
	snapshot := &input.snapshot
	session.restoring = snapshot.Restoring
	session.subscribed = true
	if !snapshot.Restoring {
		session.historySource = snapshot.HistorySource
		session.lastSavedOrdinal = snapshot.LastSavedOrdinal
	}
	if !session.request.WaitForHistory || !snapshot.Restoring {
		if !open.isMultiSessionReading {
			shared := open.snapshot
			c.emit(ctx, &shared)
		}
		c.emit(ctx, snapshot)
		if snapshot.HistoryAction == HistoryAppend {
			session.request.SkipHistory = false
		}
		session.request.WaitForHistory = false
		for _, reply := range session.openReplies {
			reply <- conversationOpenResult{conversation: open.snapshot.Conversation}
		}
		session.openReplies = nil
	}
	// 3. 发布同步期间的内容；关闭通知按其作用范围恢复订阅。
	for _, n := range input.sync.pending {
		c.handleReadingNotification(ctx, open, n)
		if !session.subscribed || c.openedConversation != open || open.sync != nil || session.sync != nil {
			break
		}
	}
}

// failReading 回复首次打开错误，或通知已打开目标恢复失败，然后归还其订阅。
func (c *clientImpl) failReading(ctx context.Context, open *openedConversation, session *conversationSessionSubscription, err error) {
	// 1. 已打开的目标通过 Events 接收错误；首次打开通过等待的调用返回错误。
	failed := &ConversationSyncFailed{ConversationID: open.id, OpenRequest: open.openRequest, Err: err}
	var hadOpened bool
	if session != nil {
		failed.SessionID = session.request.SessionID
		failed.OpenRequest = session.request.OpenRequest
		hadOpened = len(session.openReplies) == 0
	} else {
		hadOpened = slices.ContainsFunc(open.sessions, func(s *conversationSessionSubscription) bool { return len(s.openReplies) == 0 })
	}
	if hadOpened {
		var rpcErr *ResponseError
		var runtimeErr *serverRuntimeError
		if !open.isMultiSessionReading && !errors.As(err, &rpcErr) && !errors.As(err, &runtimeErr) {
			_ = c.connection.conn.Close()
			return
		}
		c.emit(ctx, failed)
	}
	// 2. 单目标入口总是结束整个阅读；追加入口保留其他订阅。
	if !open.isMultiSessionReading {
		session = nil
	}
	c.releaseReading(ctx, open, session, err, nil)
}

// handleReadingNotification 把通知交给共享对话或指定会话；同步未完成时按目标暂存。
func (c *clientImpl) handleReadingNotification(ctx context.Context, open *openedConversation, n *receivedNotification) {
	// 1. 区分两类订阅，只暂存各自快照尚未完成的通知。
	var session *conversationSessionSubscription
	switch n.params.Subscription {
	case "session":
		session = open.getSessionSubscription(n.params.SessionID)
		if session == nil {
			return
		}
		if session.sync != nil {
			session.sync.pending = append(session.sync.pending, n)
			return
		}
		if !session.subscribed || !open.isMultiSessionReading && open.sync != nil {
			return
		}
	case "conversation":
		if open.sync != nil {
			open.sync.pending = append(open.sync.pending, n)
			return
		}
		if !open.isMultiSessionReading && len(open.sessions) == 1 && open.sessions[0].sync != nil {
			sessionSync := open.sessions[0].sync
			sessionSync.pending = append(sessionSync.pending, n)
			return
		}
	default:
		return
	}
	// 2. 正常通知直接交付；恢复期间服务端报告的失败只终止对应目标。
	if n.method != "subscription/closed" {
		if session != nil {
			c.deliverContentNotification(ctx, n, &session.lastSavedOrdinal)
		} else {
			c.deliverStatusNotification(ctx, open, n)
		}
		return
	}
	if session != nil && session.restoring && n.params.Reason != runtime.ErrSessionHistoryRestored.Error() {
		c.failReading(ctx, open, session, &serverRuntimeError{message: n.params.Reason, sentinel: ErrExternalSessionRestore})
		return
	}
	// 3. 单目标恢复时重新打开对话记录；多目标仅重建收到关闭通知的订阅。
	if session != nil && open.isMultiSessionReading {
		c.emit(ctx, &SessionSyncing{ConversationID: open.id, SessionID: session.request.SessionID})
		session.subscribed = false
		c.startSessionSync(ctx, open, session, true, nil, nil)
	} else {
		c.startConversationSync(ctx, open)
	}
}

// handleNotificationReceived 接收当前连接通知，直接交付 MCP 消息和终端通知，暂存或交付对话通知。
func (c *clientImpl) handleNotificationReceived(ctx context.Context, input *notificationReceived) {
	// 1. 忽略旧连接通知，解码当前连接消息。
	if input.connection != c.connection {
		return
	}
	if input.message.Method == "executor/copyFileProgress" {
		var progress ExecutorCopyFileProgress
		if json.Unmarshal(input.message.Params, &progress) == nil {
			c.emit(ctx, &progress)
		}
		return
	}
	if input.message.Method == "executor/statusUpdated" {
		var update ExecutorStatusChanged
		if err := json.Unmarshal(input.message.Params, &update); err != nil {
			telemetry.GetLogger(ctx).Warn("notification dropped", "rpc.method", input.message.Method, "error", err)
			return
		}
		c.emit(ctx, &update)
		return
	}
	if input.message.Method == "world/messageUpdated" {
		var update world.NodeNotification
		if err := json.Unmarshal(input.message.Params, &update); err != nil {
			telemetry.GetLogger(ctx).Warn("notification dropped", "rpc.method", input.message.Method, "error", err)
			return
		}
		c.emit(ctx, &WorldMessageUpdated{Notification: update})
		return
	}
	notification := &receivedNotification{method: input.message.Method}
	if err := json.Unmarshal(input.message.Params, &notification.params); err != nil {
		telemetry.GetLogger(ctx).Warn("notification dropped", "rpc.method", input.message.Method, "error", err)
		return
	}
	// 2. MCP、浏览器和终端通知直接交付给调用方。
	switch params := notification.params; notification.method {
	case "browser/event":
		c.emit(ctx, &BrowserEventReceived{AttachmentID: params.AttachmentID, Payload: params.Payload})
		return
	case "browser/closed":
		removeAttachmentStream(&input.connection.browserStreams, params.AttachmentID)
		c.emit(ctx, &BrowserClosedEvent{AttachmentID: params.AttachmentID, Reason: params.Reason})
		return
	case "clientMCP/connect":
		c.emit(ctx, &ClientMCPConnectRequested{
			StreamID: params.StreamID,
			ServerID: params.ServerID,
		})
		return
	case "clientMCP/message":
		c.emit(ctx, &ClientMCPMessageReceived{
			StreamID: params.StreamID,
			Message:  params.Message,
		})
		return
	case "clientMCP/disconnect":
		c.emit(ctx, &ClientMCPDisconnectRequested{StreamID: params.StreamID})
		return
	case "terminal/output":
		c.emit(ctx, &TerminalOutput{
			TerminalID: params.TerminalID,
			Data:       params.Data,
			NextCursor: params.NextCursor,
			Truncated:  params.Truncated,
			HasMore:    params.HasMore,
		})
		return
	case "terminal/exited":
		c.emit(ctx, &TerminalExited{
			TerminalID: params.TerminalID,
			ExitCode:   params.ExitCode,
			Error:      params.Error,
		})
		return
	}
	// 3. 全局集合不依赖已打开的对话。
	switch notification.method {
	case c.runningSubscription.opt.ChangedMethod, c.runningSubscription.opt.ClosedMethod:
		c.runningSubscription.handleNotification(ctx, notification.method, input.message.Params)
		return
	case c.terminalsSubscription.opt.ChangedMethod, c.terminalsSubscription.opt.ClosedMethod:
		c.terminalsSubscription.handleNotification(ctx, notification.method, input.message.Params)
		return
	}
	// 4. 忽略其他对话通知，同步期间按接收顺序暂存通知。
	open := c.openedConversation
	if open == nil && c.conversationUnsubscribeDone == nil && notification.params.Subscription == "session" {
		params := notification.params
		switch notification.method {
		case "subscription/closed":
			c.emit(ctx, &SessionSubscriptionClosed{SessionID: params.SessionID, Reason: params.Reason})
		default:
			c.deliverContentNotification(ctx, notification, nil)
		}
		return
	}
	if open == nil || notification.params.ConversationID != open.id {
		return
	}
	c.handleReadingNotification(ctx, open, notification)
}

// deliverContentNotification 将跟随 Session 的内容通知转换为客户端事件。
func (c *clientImpl) deliverContentNotification(ctx context.Context, notification *receivedNotification, lastSavedOrdinal *storage.Ordinal) {
	// 1. 将 Item 开始、增量、完成和中断通知转为 ItemChanged。
	params := notification.params
	if eventType, found := itemEventTypes[notification.method]; found {
		c.emit(ctx, &ItemChanged{SessionID: params.SessionID,
			ConversationID: params.ConversationID,
			Type:           eventType,
			TurnID:         params.TurnID,
			ItemIndex:      params.ItemIndex,
			Item:           params.Item,
			Delta:          params.Delta,
		})
		return
	}
	// 2. 交付未发送过的已保存 Item、工具进度、hook 和 Turn 事件。
	switch notification.method {
	case "session/externalStateUpdated":
		c.emit(ctx, &SessionExternalStateChanged{
			NotificationTarget: runtimeprotocol.NotificationTarget{Subscription: runtimeprotocol.SubscriptionKindSession, ConversationID: params.ConversationID, SessionID: params.SessionID},
			Options:            params.Options, Capabilities: params.Capabilities, Commands: params.Commands,
		})
	case "session/pendingInputsUpdated":
		c.emit(ctx, &SessionPendingInputsChanged{SessionID: params.SessionID, ConversationID: params.ConversationID, PendingInputs: params.PendingInputs})
	case "items/saved":
		items := params.Items
		if lastSavedOrdinal != nil {
			items = nil
			for _, logged := range params.Items {
				if logged.Ordinal > *lastSavedOrdinal {
					items = append(items, logged)
					*lastSavedOrdinal = logged.Ordinal
				}
			}
		}
		if len(items) > 0 {
			c.emit(ctx, &ItemsSaved{SessionID: params.SessionID,
				ConversationID: params.ConversationID,
				TurnID:         params.TurnID,
				Items:          items,
			})
		}
	case "item/toolProgress":
		if params.ToolProgress != nil {
			c.emit(ctx, &ToolProgress{SessionID: params.SessionID,
				ConversationID: params.ConversationID,
				TurnID:         params.TurnID,
				ItemIndex:      params.ItemIndex,
				Progress:       *params.ToolProgress,
			})
		}
	case "hook/started", "hook/completed":
		if params.HookRun != nil {
			c.emit(ctx, &HookRunChanged{SessionID: params.SessionID,
				ConversationID: params.ConversationID,
				TurnID:         params.TurnID,
				Run:            params.HookRun,
			})
		}
	case "turn/started":
		c.emit(ctx, &TurnStarted{SessionID: params.SessionID,
			ConversationID: params.ConversationID,
			TurnID:         params.TurnID,
		})
	case "turn/finished":
		c.emit(ctx, &TurnFinished{SessionID: params.SessionID,
			ConversationID: params.ConversationID,
			TurnID:         params.TurnID,
			Status:         params.Status,
			InputItemIDs:   params.InputItemIDs,
			Error:          params.Error,
		})
	}
}

// deliverStatusNotification 将对话状态通知转换为标题和 Session 状态事件。
func (c *clientImpl) deliverStatusNotification(ctx context.Context, open *openedConversation, notification *receivedNotification) {
	// 1. 按通知方法交付标题或完整 Session 运行信息。
	switch notification.method {
	case "conversation/titleUpdated":
		open.snapshot.Conversation.Title = notification.params.Title
		c.emit(ctx, &ConversationTitleChanged{
			ConversationID: open.id,
			Title:          notification.params.Title,
		})
	case "session/statusUpdated":
		if info := notification.params.Info; info != nil {
			infos := slices.Clone(open.snapshot.SessionInfos)
			if i := slices.IndexFunc(infos, func(previous runtime.SessionRuntimeInfo) bool { return previous.Session.ID == info.Session.ID }); i >= 0 {
				infos[i] = *info
			} else {
				infos = append(infos, *info)
			}
			open.snapshot.SessionInfos = infos
			c.emit(ctx, &SessionStatusChanged{
				ConversationID: open.id,
				Info:           *notification.params.Info,
			})
		}
	}
}

// listItemsBetween 按流水号正序读取 from 之后、到 to 为止的 Session 日志。
func listItemsBetween(ctx context.Context, connection *clientConnection, target runtimeprotocol.SessionParams, from, to storage.Ordinal, limit int) ([]runtimeprotocol.LoggedItem, error) {
	// 1. 从起点之后分页读取日志。
	items := []runtimeprotocol.LoggedItem{}
	for cursor := from; cursor < to; {
		var page runtimeprotocol.ListItemsResult
		params := map[string]any{
			"conversation_id": target.ConversationID,
			"session_id":      target.SessionID,
			"cursor":          cursor,
			"limit":           limit,
		}
		if err := connection.call(ctx, "session/items/list", params, &page); err != nil {
			return nil, err
		}
		// 2. 空页时结束，按顺序收集不超过终点的 Item 并推进游标。
		if len(page.Items) == 0 {
			break
		}
		for _, logged := range page.Items {
			if logged.Ordinal > to {
				return items, nil
			}
			items = append(items, logged)
			cursor = logged.Ordinal
		}
	}
	return items, nil
}

// GetSkills 读取已有对话或草稿 Agent 的 Skill 目录。
func (c *clientImpl) GetSkills(ctx context.Context, request *GetSkillsRequest) ([]skill.SkillInfo, error) {
	// 1. 提交查询范围与管理列表选项，返回 Skill 列表。
	var result []skill.SkillInfo
	err := c.call(ctx, "skill/list", &runtimeprotocol.ListSkillsParams{
		ConversationID:   request.ConversationID,
		AgentName:        request.AgentName,
		Query:            request.Query,
		ExecutorSettings: request.ExecutorSettings,
		IncludeDisabled:  request.IncludeDisabled,
	}, &result)
	return result, err
}

// SetSkillDisabled 请求服务端按名称启用或禁用 Skill 并应用配置。
func (c *clientImpl) SetSkillDisabled(ctx context.Context, name string, isDisabled bool) (runtime.SetDefinitionsResult, error) {
	// 1. 提交名称和开关状态，读取等待应用新配置的对话 ID。
	var result runtime.SetDefinitionsResult
	err := c.call(ctx, "skill/setDisabled", &runtimeprotocol.SetSkillDisabledParams{
		Name:     name,
		Disabled: isDisabled,
	}, &result)
	return result, err
}

// SteerInput 提交排队输入转补充操作。
func (c *clientImpl) SteerInput(ctx context.Context, conversationID defs.ConversationID, itemID defs.ItemID, turnID defs.TurnID) error {
	// 1. 发送一次操作请求并返回结果。
	return c.call(ctx, "conversation/steerInput", &runtimeprotocol.SteerInputParams{
		ConversationID: conversationID,
		ItemID:         itemID,
		TurnID:         turnID,
	}, nil)
}

// InterruptTurnWithInput 提交优先输入和指定轮。
func (c *clientImpl) InterruptTurnWithInput(ctx context.Context, conversationID defs.ConversationID, turnID defs.TurnID, itemID defs.ItemID) error {
	// 1. 发送一次操作请求并返回结果。
	return c.call(ctx, "conversation/interruptTurnWithInput", &runtimeprotocol.InterruptTurnWithInputParams{
		ConversationID: conversationID,
		ItemID:         itemID,
		TurnID:         turnID,
	}, nil)
}

// WithdrawInput 提交原子取回或撤回操作。
func (c *clientImpl) WithdrawInput(ctx context.Context, conversationID defs.ConversationID, itemID defs.ItemID, returnContent bool) ([]*defs.Content, error) {
	// 1. 发送一次请求并返回用户消息内容。
	var result runtimeprotocol.WithdrawInputResult
	err := c.call(ctx, "conversation/withdrawInput", &runtimeprotocol.WithdrawInputParams{
		ConversationID: conversationID,
		ItemID:         itemID,
		ReturnContent:  returnContent,
	}, &result)
	return result.Content, err
}

// AppendContextItems 提交要注入下一轮上下文的 Item。
func (c *clientImpl) AppendContextItems(ctx context.Context, request *AppendContextItemsRequest) (err error) {
	// 1. 发送一次请求并返回结果。
	return c.call(ctx, "conversation/appendContextItems", &runtimeprotocol.AppendContextItemsParams{
		ConversationID: request.ConversationID,
		Items:          request.Items,
	}, nil)
}

// Reconnect 跳过普通断线的等待，由 Run 合并正在进行的连接尝试。
func (c *clientImpl) Reconnect(ctx context.Context) error {
	// 1. 交给循环决定是否立即拨号。
	reply := make(chan struct{}, 1)
	if err := c.sendFromCaller(ctx, &reconnectRequested{reply: reply}); err != nil {
		return err
	}
	// 2. 等待循环接收或调用结束。
	select {
	case <-reply:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-c.stopped:
		return ErrClientStopped
	}
}

// WakeHeartbeat 通知现有连接提前探测。
func (c *clientImpl) WakeHeartbeat(ctx context.Context) {
	// 1. 不等待重连，合并尚未处理的唤醒。
	connection, err := c.getConnection(ctx, false)
	if err == nil {
		select {
		case connection.heartbeatWake <- struct{}{}:
		default:
		}
	}
}

// SubscribeRunningConversations 登记全局订阅意图，初始集合和后续变化经 Events 交付。
func (c *clientImpl) SubscribeRunningConversations(ctx context.Context) error {
	// 1. 交给运行中对话的订阅登记。
	return c.runningSubscription.subscribe(ctx)
}

// SubscribeTerminals 登记终端列表订阅意图，初始列表和后续变化经 Events 交付。
func (c *clientImpl) SubscribeTerminals(ctx context.Context) error {
	// 1. 交给运行中终端的订阅登记。
	return c.terminalsSubscription.subscribe(ctx)
}

// UnsubscribeTerminals 请求释放终端列表订阅，等待退订完成。
func (c *clientImpl) UnsubscribeTerminals(ctx context.Context) (err error) {
	// 1. 将退订请求交给事件循环。
	reply := make(chan error, 1)
	if err := c.sendFromCaller(ctx, &terminalsUnsubscribeRequested{reply: reply}); err != nil {
		return err
	}
	// 2. 等待退订结果、调用取消或客户端停止。
	select {
	case err := <-reply:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-c.stopped:
		return ErrClientStopped
	}
}

// SpawnSession 提交子会话的首条输入。
func (c *clientImpl) SpawnSession(ctx context.Context, params *runtimeprotocol.SpawnSessionParams) (conversation.SpawnAgentResult, error) {
	return callResult[conversation.SpawnAgentResult](ctx, c, "session/spawn", params)
}

// SendSession 向目标会话提交消息。
func (c *clientImpl) SendSession(ctx context.Context, params *runtimeprotocol.SendSessionParams) (runtimeprotocol.SendSessionResult, error) {
	return callResult[runtimeprotocol.SendSessionResult](ctx, c, "session/send", params)
}

// WaitSession 等待来源会话收到消息。
func (c *clientImpl) WaitSession(ctx context.Context, params *runtimeprotocol.WaitSessionParams) (conversation.WaitAgentResult, error) {
	return callResult[conversation.WaitAgentResult](ctx, c, "session/wait", params)
}

// StopSession 中断目标会话当前轮。
func (c *clientImpl) StopSession(ctx context.Context, params *runtimeprotocol.StopSessionParams) (runtimeprotocol.StopSessionResult, error) {
	return callResult[runtimeprotocol.StopSessionResult](ctx, c, "session/stop", params)
}

// UpdateSession 更新会话名称、标签或后台状态。
func (c *clientImpl) UpdateSession(ctx context.Context, params *runtimeprotocol.UpdateSessionParams) (runtimeprotocol.SessionResult, error) {
	return callResult[runtimeprotocol.SessionResult](ctx, c, "session/update", params)
}

// DetachSession 将会话转为独立对话。
func (c *clientImpl) DetachSession(ctx context.Context, params *runtimeprotocol.SessionParams) (runtimeprotocol.ConversationResult, error) {
	return callResult[runtimeprotocol.ConversationResult](ctx, c, "session/detach", params)
}

// ImportSession 按外部会话 ID 导入。
func (c *clientImpl) ImportSession(ctx context.Context, params *runtime.ImportSessionRequest) (runtimeprotocol.ConversationResult, error) {
	return callResult[runtimeprotocol.ConversationResult](ctx, c, "session/import", params)
}

// ListExternalSessions 查询外部会话目录。
func (c *clientImpl) ListExternalSessions(ctx context.Context, params *runtime.ExternalSessionsRequest) (runtime.ExternalSessionsResult, error) {
	return callResult[runtime.ExternalSessionsResult](ctx, c, "agent/listSessions", params)
}

// GetAgentOptions 读取 ACP 草稿的选项。
func (c *clientImpl) GetAgentOptions(ctx context.Context, params *runtime.AgentOptionsRequest) (defs.ExternalOptions, error) {
	return callResult[defs.ExternalOptions](ctx, c, "agent/getOptions", params)
}

// PreviewExternalSession 读取外部会话预览。
func (c *clientImpl) PreviewExternalSession(ctx context.Context, params *runtime.ExternalSessionRequest) (externalagent.ExternalSessionPreview, error) {
	return callResult[externalagent.ExternalSessionPreview](ctx, c, "agent/previewSession", params)
}

// UploadAttachmentChunk 发送一片附件，并在连接丢失时重试当前分片。
func (c *clientImpl) UploadAttachmentChunk(ctx context.Context, params *runtimeprotocol.UploadAttachmentChunkParams) (runtimeprotocol.UploadAttachmentChunkResult, error) {
	// 1. 等待连接，只在网络断开时重发同一偏移。
	for {
		connection, err := c.getConnection(ctx, true)
		if err != nil {
			return runtimeprotocol.UploadAttachmentChunkResult{}, err
		}
		var result runtimeprotocol.UploadAttachmentChunkResult
		err = connection.call(ctx, "attachment/uploadChunk", params, &result)
		if !errors.Is(err, ErrConnectionLost) {
			return result, err
		}
	}
}

// Exec 在选定 Executor 上执行命令。
func (c *clientImpl) Exec(ctx context.Context, params *runtime.ExecutorExecRequest) (runtime.ExecutorExecResult, error) {
	return callResult[runtime.ExecutorExecResult](ctx, c, "executor/exec", params)
}

// CopyExecutorFile 请求 Runtime 在两个 Executor 之间复制文件。
func (c *clientImpl) CopyExecutorFile(ctx context.Context, params *runtime.ExecutorCopyFileRequest) (workspace.FileCopyResult, error) {
	// 1. 提交复制请求并等待最终结果。
	return callResult[workspace.FileCopyResult](ctx, c, "executor/copyFile", params)
}

// CaptureTerminal 读取近期终端纯文本。
func (c *clientImpl) CaptureTerminal(ctx context.Context, params *runtimeprotocol.TerminalCaptureParams) (runtimeprotocol.TerminalCaptureResult, error) {
	return callResult[runtimeprotocol.TerminalCaptureResult](ctx, c, "terminal/capture", params)
}

// GetSkill 读取 Skill 正文。
func (c *clientImpl) GetSkill(ctx context.Context, params *runtimeprotocol.GetSkillParams) (runtimeprotocol.GetSkillResult, error) {
	return callResult[runtimeprotocol.GetSkillResult](ctx, c, "skill/get", params)
}

// SubscribeSession 直接订阅单个会话。
func (c *clientImpl) SubscribeSession(ctx context.Context, params *runtimeprotocol.SessionParams) (runtimeprotocol.SubscribeSessionResult, error) {
	return callResult[runtimeprotocol.SubscribeSessionResult](ctx, c, "session/subscribe", params)
}

// ReloadSession 重载外部会话。
func (c *clientImpl) ReloadSession(ctx context.Context, params *runtimeprotocol.SessionParams) error {
	return c.call(ctx, "session/reload", params, nil)
}

// SetSessionOption 设置外部会话选项。
func (c *clientImpl) SetSessionOption(ctx context.Context, params *runtimeprotocol.SetSessionOptionParams) error {
	return c.call(ctx, "session/setOption", params, nil)
}

func (c *clientImpl) GetWorldSettings(ctx context.Context) (runtimeprotocol.GetWorldResult, error) {
	return callResult[runtimeprotocol.GetWorldResult](ctx, c, "config/getWorld", &runtimeprotocol.EmptyParams{})
}
func (c *clientImpl) SetWorldSettings(ctx context.Context, p runtimeprotocol.SetWorldParams) (runtimeprotocol.SetWorldResult, error) {
	return callResult[runtimeprotocol.SetWorldResult](ctx, c, "config/setWorld", &p)
}

func (c *clientImpl) GetWorldStatus(ctx context.Context) (world.NodeStatus, error) {
	return callResult[world.NodeStatus](ctx, c, "world/getStatus", &runtimeprotocol.EmptyParams{})
}

func (c *clientImpl) ListWorldPeers(ctx context.Context) (world.ListPeersResult, error) {
	return callResult[world.ListPeersResult](ctx, c, "world/listPeers", &runtimeprotocol.EmptyParams{})
}

func (c *clientImpl) SendWorldMessage(ctx context.Context, params world.SendMessageRequest) (world.WorldMessage, error) {
	return callResult[world.WorldMessage](ctx, c, "world/sendMessage", &params)
}

// InspectWorldPeer 查询对端的 Agent、模型和本地对话。
func (c *clientImpl) InspectWorldPeer(ctx context.Context, params world.InspectNodeRequest) (world.InspectNodeResult, error) {
	// 1. 请求指定对端的目录与对话摘要。
	return callResult[world.InspectNodeResult](ctx, c, "world/inspectPeer", &params)
}

// ReadWorldConversation 读取远端 Session 的一页历史。
func (c *clientImpl) ReadWorldConversation(ctx context.Context, params world.ReadConversationRequest) (world.ReadConversationResult, error) {
	// 1. 返回会话历史、Session 列表与下一页游标。
	return callResult[world.ReadConversationResult](ctx, c, "world/readConversation", &params)
}

// InterruptWorldSession 请求中断远端 Session 的活动 Turn。
func (c *clientImpl) InterruptWorldSession(ctx context.Context, params world.InterruptSessionRequest) (world.InterruptSessionResult, error) {
	// 1. 提交中断并返回对端受理状态。
	return callResult[world.InterruptSessionResult](ctx, c, "world/interruptSession", &params)
}

func (c *clientImpl) ForwardWorldConversation(ctx context.Context, params world.ForwardRequest) (world.WorldMessage, error) {
	return callResult[world.WorldMessage](ctx, c, "world/forward", &params)
}

func (c *clientImpl) ListWorldMessages(ctx context.Context, params world.ListMessagesParams) (world.MessagePage, error) {
	return callResult[world.MessagePage](ctx, c, "world/listMessages", &params)
}

func (c *clientImpl) CancelWorldMessage(ctx context.Context, params string) (world.WorldMessage, error) {
	return callResult[world.WorldMessage](ctx, c, "world/cancelMessage", &runtimeprotocol.WorldMessageParams{MessageID: params})
}

func (c *clientImpl) ListWorldThreads(ctx context.Context, params world.ListThreadsParams) (world.ThreadPage, error) {
	return callResult[world.ThreadPage](ctx, c, "world/listThreads", &params)
}

func (c *clientImpl) SubscribeWorld(ctx context.Context) error {
	return c.call(ctx, "world/subscribe", &runtimeprotocol.EmptyParams{}, nil)
}

func (c *clientImpl) UnsubscribeWorld(ctx context.Context) error {
	return c.call(ctx, "world/unsubscribe", &runtimeprotocol.EmptyParams{}, nil)
}

// ListFiles 列出会话目录中的文件和子目录。
func (c *clientImpl) ListFiles(ctx context.Context, p *runtime.ListFilesParams) (runtime.ListFilesResult, error) {
	return callResult[runtime.ListFilesResult](ctx, c, "file/list", p)
}

// ReadFile 读取会话文件及其保存基线。
func (c *clientImpl) ReadFile(ctx context.Context, p *runtime.ReadFileParams) (runtime.ReadFileResult, error) {
	return callResult[runtime.ReadFileResult](ctx, c, "file/read", p)
}

// WriteFile 比较磁盘基线并保存文本。
func (c *clientImpl) WriteFile(ctx context.Context, p *runtime.WriteFileParams) (runtime.WriteFileResult, error) {
	return callResult[runtime.WriteFileResult](ctx, c, "file/write", p)
}

// GetGitStatus 列出会话工作目录的 Git 改动。
func (c *clientImpl) GetGitStatus(ctx context.Context, p *runtime.GitStatusParams) (runtime.GitStatusResult, error) {
	return callResult[runtime.GitStatusResult](ctx, c, "git/status", p)
}
