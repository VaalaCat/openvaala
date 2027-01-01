// Package runtimeprotocol 是 serve 与客户端共用的 OpenVaala 线上协议类型、方法表和通知表。
package runtimeprotocol

import (
	"github.com/VaalaCat/openvaala/pkg/workspace"
	"reflect"

	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/externalagent"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/skill"
	"github.com/VaalaCat/openvaala/pkg/world"
	"github.com/VaalaCat/openvaala/pkg/worldprotocol"
)

// ProtocolVersion 是 OpenVaala 协议版本，initialize 双方必须一致。
const ProtocolVersion = "6"

// InitializeMethod 是建立连接后的第一个请求。
const InitializeMethod = "initialize"

// PingMethod 检查 Runtime 连接是否仍能收发消息。
const PingMethod = "server/ping"

// Method 是一个请求方法的名字和参数、结果类型。
type Method struct {
	Name   string
	Params reflect.Type
	Result reflect.Type
}

// NewMethod 用 P、R 的类型登记一个请求方法。
func NewMethod[P any, R any](name string) Method {
	// 1. 记录方法名和 P、R 的类型。
	return Method{
		Name:   name,
		Params: reflect.TypeFor[P](),
		Result: reflect.TypeFor[R](),
	}
}

// Methods 是全部请求方法，包括 initialize。P 是参数结构体（服务端处理函数收到 *P），
// R 与处理函数的返回类型完全相同：多数是指针，skill/list 是 []skill.SkillInfo。
var Methods = []Method{
	NewMethod[EmptyParams, *EmptyResult](PingMethod),
	NewMethod[EmptyParams, *ResetTokenResult]("server/resetToken"),
	NewMethod[EmptyParams, *world.NodeStatus]("world/getStatus"),
	NewMethod[EmptyParams, *world.ListPeersResult]("world/listPeers"),
	NewMethod[world.SendMessageRequest, *world.WorldMessage]("world/sendMessage"),
	NewMethod[world.InspectNodeRequest, *world.InspectNodeResult]("world/inspectPeer"),
	NewMethod[world.ReadConversationRequest, *world.ReadConversationResult]("world/readConversation"),
	NewMethod[world.InterruptSessionRequest, *world.InterruptSessionResult]("world/interruptSession"),
	NewMethod[world.ForwardRequest, *world.WorldMessage]("world/forward"),
	NewMethod[world.ListMessagesParams, *world.MessagePage]("world/listMessages"),
	NewMethod[WorldMessageParams, *world.WorldMessage]("world/cancelMessage"),
	NewMethod[world.ListThreadsParams, *world.ThreadPage]("world/listThreads"),
	NewMethod[EmptyParams, *EmptyResult]("world/subscribe"),
	NewMethod[EmptyParams, *EmptyResult]("world/unsubscribe"),
	NewMethod[EmptyParams, *worldprotocol.ListUsersResult]("world/admin/listUsers"),
	NewMethod[worldprotocol.GetACLMatrixRequest, *worldprotocol.ACLMatrix]("world/admin/getACLMatrix"),
	NewMethod[EmptyParams, []worldprotocol.AdminNode]("world/admin/listNodes"),
	NewMethod[WorldNodeParams, *EmptyResult]("world/admin/revokeNode"),
	NewMethod[WorldOwnerParams, *EmptyResult]("world/admin/revokeOwner"),
	NewMethod[EmptyParams, []worldprotocol.JoinTokenInfo]("world/admin/listTokens"),
	NewMethod[worldprotocol.CreateJoinTokenRequest, *worldprotocol.CreateJoinTokenResponse]("world/admin/createToken"),
	NewMethod[WorldTokenParams, *EmptyResult]("world/admin/revokeToken"),
	NewMethod[EmptyParams, *worldprotocol.ListDomainsResult]("world/admin/listDomains"),
	NewMethod[worldprotocol.AddDomainRequest, *worldprotocol.PeerDomain]("world/admin/addDomain"),
	NewMethod[WorldDomainParams, *EmptyResult]("world/admin/acceptDomain"),
	NewMethod[WorldDomainParams, *EmptyResult]("world/admin/rejectDomain"),
	NewMethod[WorldDomainParams, *EmptyResult]("world/admin/deleteDomain"),
	NewMethod[EmptyParams, []worldprotocol.ACLRule]("world/admin/getACL"),
	NewMethod[[]worldprotocol.ACLRule, *EmptyResult]("world/admin/replaceACL"),

	NewMethod[runtime.AgentOptionsRequest, *defs.ExternalOptions]("agent/getOptions"),
	NewMethod[runtime.ExternalSessionsRequest, *runtime.ExternalSessionsResult]("agent/listSessions"),
	NewMethod[runtime.ExternalSessionRequest, *externalagent.ExternalSessionPreview]("agent/previewSession"),
	NewMethod[SetSessionOptionParams, *EmptyResult]("session/setOption"),
	NewMethod[SessionParams, *EmptyResult]("session/reload"),
	NewMethod[runtime.ImportSessionRequest, *ConversationResult]("session/import"),
	NewMethod[SessionParams, *ConversationResult]("session/detach"),
	NewMethod[SpawnSessionParams, *conversation.SpawnAgentResult]("session/spawn"),
	NewMethod[SendSessionParams, *SendSessionResult]("session/send"),
	NewMethod[WaitSessionParams, *conversation.WaitAgentResult]("session/wait"),
	NewMethod[StopSessionParams, *StopSessionResult]("session/stop"),
	NewMethod[UpdateSessionParams, *SessionResult]("session/update"),
	NewMethod[runtime.ListFilesParams, *runtime.ListFilesResult]("file/list"),
	NewMethod[runtime.ReadFileParams, *runtime.ReadFileResult]("file/read"),
	NewMethod[runtime.WriteFileParams, *runtime.WriteFileResult]("file/write"),
	NewMethod[runtime.GitStatusParams, *runtime.GitStatusResult]("git/status"),
	NewMethod[runtime.ExecutorExecRequest, *runtime.ExecutorExecResult]("executor/exec"),
	NewMethod[runtime.ExecutorCopyFileRequest, *workspace.FileCopyResult]("executor/copyFile"),
	NewMethod[InitializeParams, *InitializeResult](InitializeMethod),
	NewMethod[CreateConversationParams, *ConversationResult]("conversation/create"),
	NewMethod[OpenConversationParams, *ConversationResult]("conversation/open"),
	NewMethod[ConversationParams, *ConversationResult]("conversation/read"),
	NewMethod[ListConversationsParams, *ListConversationsResult]("conversation/list"),
	NewMethod[ListProjectsParams, *ListProjectsResult]("project/list"),
	NewMethod[ProjectParams, *Project]("project/create"),
	NewMethod[SetProjectNameParams, *EmptyResult]("project/setName"),
	NewMethod[ProjectParams, *EmptyResult]("project/delete"),
	NewMethod[SetConversationTitleParams, *EmptyResult]("conversation/setTitle"),
	NewMethod[ForkConversationParams, *ConversationResult]("conversation/fork"),
	NewMethod[SetConversationArchivedParams, *ConversationResult]("conversation/setArchived"),
	NewMethod[ConversationParams, *EmptyResult]("conversation/delete"),
	NewMethod[SetExecutorSettingsParams, *ConversationResult]("conversation/setExecutorSettings"),
	NewMethod[SubmitInputParams, *SubmitInputResult]("conversation/submitInput"),
	NewMethod[UploadAttachmentChunkParams, *UploadAttachmentChunkResult]("attachment/uploadChunk"),
	NewMethod[SteerInputParams, *EmptyResult]("conversation/steerInput"),
	NewMethod[InterruptTurnWithInputParams, *EmptyResult]("conversation/interruptTurnWithInput"),
	NewMethod[WithdrawInputParams, *WithdrawInputResult]("conversation/withdrawInput"),
	NewMethod[AppendContextItemsParams, *EmptyResult]("conversation/appendContextItems"),
	NewMethod[ConversationParams, *InterruptTurnResult]("conversation/interruptTurn"),
	NewMethod[ConversationParams, *CompactContextResult]("conversation/compact"),
	NewMethod[GetSessionParams, *SessionResult]("session/get"),
	NewMethod[ListSessionsParams, *ListSessionsResult]("session/list"),
	NewMethod[ListTurnsParams, *ListTurnsResult]("session/turns/list"),
	NewMethod[GetTurnsParams, *GetTurnsResult]("session/turns/get"),
	NewMethod[ListItemsParams, *ListItemsResult]("session/items/list"),
	NewMethod[ReadSessionHistoryParams, *ListItemsResult]("session/history"),
	NewMethod[SessionParams, *runtime.SessionContextUsage]("session/contextUsage"),
	NewMethod[SessionParams, *conversation.SessionDetails]("session/details"),
	NewMethod[SetSessionAgentParams, *SessionResult]("session/setAgent"),
	NewMethod[SetSessionModelParams, *SessionResult]("session/setModel"),
	NewMethod[ListModelsParams, *runtime.ModelList]("model/list"),
	NewMethod[EmptyParams, *ListAgentsResult]("agent/list"),
	NewMethod[AgentNameParams, *defs.AgentConfig]("agent/get"),
	NewMethod[SetAgentParams, *runtime.SetDefinitionsResult]("agent/set"),
	NewMethod[AgentNameParams, *runtime.SetDefinitionsResult]("agent/delete"),
	NewMethod[ListExecutorsParams, *ListExecutorsResult]("executor/list"),
	NewMethod[ExecutorStatusParams, *ExecutorStatusUpdatedParams]("executor/subscribe"),
	NewMethod[ExecutorStatusParams, *EmptyResult]("executor/unsubscribe"),
	NewMethod[CallExecutorToolParams, *defs.ToolResult]("executor/tool"),
	NewMethod[ResolveDirectoryParams, *ResolveDirectoryResult]("executor/resolveDirectory"),
	NewMethod[ListDirectoriesParams, *conversation.WorkspaceDirectories]("executor/listDirectories"),
	NewMethod[EmptyParams, *ListExecutorConfigsResult]("executor/config/list"),
	NewMethod[GetExecutorConnectCommandsParams, *GetExecutorConnectCommandsResult]("executor/getConnectCommands"),
	NewMethod[SetExecutorParams, *runtime.SetDefinitionsResult]("executor/set"),
	NewMethod[SetLocalDesktopParams, *runtime.SetDefinitionsResult]("executor/setLocalDesktop"),
	NewMethod[DeleteExecutorParams, *runtime.SetDefinitionsResult]("executor/delete"),
	NewMethod[TestSSHExecutorParams, *TestSSHExecutorResult]("executor/test"),
	NewMethod[EmptyParams, *ListSSHConfigHostsResult]("executor/sshConfigHosts"),
	NewMethod[EmptyParams, *ListProvidersResult]("provider/list"),
	NewMethod[SetProviderParams, *runtime.SetDefinitionsResult]("provider/set"),
	NewMethod[ProviderIDParams, *runtime.SetDefinitionsResult]("provider/delete"),
	NewMethod[ProviderParams, *ProviderModelsResult]("provider/fetchModels"),
	NewMethod[SetDefaultModelParams, *runtime.SetDefinitionsResult]("config/setDefaultModel"),
	NewMethod[EmptyParams, *GetWorldResult]("config/getWorld"),
	NewMethod[SetWorldParams, *SetWorldResult]("config/setWorld"),
	NewMethod[EmptyParams, *runtime.SetDefinitionsResult]("config/reload"),
	NewMethod[EmptyParams, *ListCatalogProvidersResult]("catalog/providers/list"),
	NewMethod[EmptyParams, *ListAgentPresetsResult]("catalog/agents/list"),
	NewMethod[ProviderIDParams, *ProviderModelsResult]("catalog/models/list"),
	NewMethod[ListSkillsParams, []skill.SkillInfo]("skill/list"),
	NewMethod[GetSkillParams, *GetSkillResult]("skill/get"),
	NewMethod[SetSkillDisabledParams, *runtime.SetDefinitionsResult]("skill/setDisabled"),
	NewMethod[EmptyParams, *ListHooksResult]("hook/list"),
	NewMethod[ConversationParams, *ListMCPServersResult]("mcpServer/list"),
	NewMethod[SetClientExecutorParams, *EmptyResult]("conversation/setClientExecutor"),
	NewMethod[ConversationParams, *SubscribeConversationResult]("conversation/subscribe"),
	NewMethod[ConversationParams, *EmptyResult]("conversation/unsubscribe"),
	NewMethod[EmptyParams, *runtime.RunningConversations]("conversation/running/subscribe"),
	NewMethod[EmptyParams, *EmptyResult]("conversation/running/unsubscribe"),
	NewMethod[SessionParams, *SubscribeSessionResult]("session/subscribe"),
	NewMethod[SessionParams, *EmptyResult]("session/unsubscribe"),
	NewMethod[runtime.ListBrowserSessionsParams, *runtime.ListBrowserSessionsResult]("browser/list"),
	NewMethod[runtime.AttachBrowserParams, *BrowserAttachResult]("browser/attach"),
	NewMethod[BrowserPickParams, *runtime.BrowserElementInfo]("browser/pick"),
	NewMethod[BrowserDetachParams, *EmptyResult]("browser/detach"),
	NewMethod[runtime.ControlBrowserParams, *EmptyResult]("browser/control"),
	NewMethod[runtime.AttachDesktopParams, *DesktopAttachResult]("desktop/attach"),
	NewMethod[JoinDesktopParams, *EmptyResult]("desktop/join"),
	NewMethod[DesktopDetachParams, *EmptyResult]("desktop/detach"),
	NewMethod[TerminalOpenParams, *TerminalOpenResult]("terminal/open"),
	NewMethod[TerminalAttachParams, *TerminalAttachResult]("terminal/attach"),
	NewMethod[TerminalInputParams, *EmptyResult]("terminal/input"),
	NewMethod[TerminalParams, *EmptyResult]("terminal/close"),
	NewMethod[TerminalCaptureParams, *TerminalCaptureResult]("terminal/capture"),
	NewMethod[TerminalParams, *EmptyResult]("terminal/reset"),
	NewMethod[EmptyParams, *TerminalListResult]("terminal/subscribe"),
	NewMethod[EmptyParams, *EmptyResult]("terminal/unsubscribe"),
}

// Notification 是一种通知的名字和参数类型。
type Notification struct {
	Name   string
	Params reflect.Type
}

// NewNotification 用 P 的类型登记一种通知。
func NewNotification[P any](name string) Notification {
	// 1. 记录通知名和 P 的类型。
	return Notification{
		Name:   name,
		Params: reflect.TypeFor[P](),
	}
}

// ServerNotifications 是 serve 发给客户端的通知。
var ServerNotifications = []Notification{
	NewNotification[ExecutorStatusUpdatedParams]("executor/statusUpdated"),
	NewNotification[ExecutorCopyFileProgressParams]("executor/copyFileProgress"),
	NewNotification[world.NodeNotification]("world/messageUpdated"),
	NewNotification[WorldMessageUpdatedClosedParams]("world/messageUpdatedClosed"),
	NewNotification[runtime.RunningConversations]("conversation/runningChanged"),
	NewNotification[RunningConversationsClosedParams]("conversation/runningClosed"),
	NewNotification[SubscriptionClosedParams]("subscription/closed"),
	NewNotification[SessionExternalStateUpdatedParams]("session/externalStateUpdated"),
	NewNotification[SessionPendingInputsUpdatedParams]("session/pendingInputsUpdated"),
	NewNotification[SessionStatusUpdatedParams]("session/statusUpdated"),
	NewNotification[ConversationTitleUpdatedParams]("conversation/titleUpdated"),
	NewNotification[SessionStartedParams]("session/started"),
	NewNotification[SessionStoppedParams]("session/stopped"),
	NewNotification[TurnStartedParams]("turn/started"),
	NewNotification[TurnFinishedParams]("turn/finished"),
	NewNotification[ItemsSavedParams]("items/saved"),
	NewNotification[ItemEventParams]("item/started"),
	NewNotification[ItemEventParams]("item/delta"),
	NewNotification[ItemEventParams]("item/completed"),
	NewNotification[ItemEventParams]("item/interrupted"),
	NewNotification[ItemEventParams]("item/toolProgress"),
	NewNotification[HookRunParams]("hook/started"),
	NewNotification[HookRunParams]("hook/completed"),
	NewNotification[ClientMCPConnectParams]("clientMCP/connect"),
	NewNotification[ClientMCPMessageParams]("clientMCP/message"),
	NewNotification[ClientMCPDisconnectParams]("clientMCP/disconnect"),
	NewNotification[BrowserMessageParams]("browser/event"),
	NewNotification[BrowserClosedParams]("browser/closed"),
	NewNotification[DesktopClosedParams]("desktop/closed"),
	NewNotification[DesktopHostVersionMismatchParams]("desktop/host_version_mismatch"),
	NewNotification[TerminalOutputParams]("terminal/output"),
	NewNotification[TerminalExitedParams]("terminal/exited"),
	NewNotification[TerminalListResult]("terminal/listChanged"),
	NewNotification[TerminalsClosedParams]("terminal/listClosed"),
}

// ClientNotifications 是客户端发给 serve 的通知。
var ClientNotifications = []Notification{
	NewNotification[ClientMCPMessageParams]("clientMCP/message"),
	NewNotification[ClientMCPClosedParams]("clientMCP/closed"),
	NewNotification[BrowserMessageParams]("browser/send"),
	NewNotification[TerminalInputParams]("terminal/input"),
	NewNotification[TerminalResizeParams]("terminal/resize"),
}
