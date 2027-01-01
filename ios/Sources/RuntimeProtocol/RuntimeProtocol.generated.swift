// 由 internal/protocolgen 生成，不要手改

import Foundation

public struct RPCMethod<Params: Codable & Sendable, Reply: Codable & Sendable>: Sendable {
    public let name: String
}

public enum JSONValue: Codable, Sendable, Equatable {
    case null
    case bool(Bool)
    case integer(Int64)
    case unsignedInteger(UInt64)
    case decimal(Decimal)
    case number(Double)
    case string(String)
    case array([JSONValue])
    case object([String: JSONValue])

    public init(from decoder: Decoder) throws {
        // 1. 先读取布尔值、字符串和完整的 64 位整数。
        let value = try decoder.singleValueContainer()
        if value.decodeNil() { self = .null }
        else if let bool = try? value.decode(Bool.self) { self = .bool(bool) }
        else if let string = try? value.decode(String.self) { self = .string(string) }
        else if let integer = try? value.decode(Int64.self) { self = .integer(integer) }
        else if let integer = try? value.decode(UInt64.self) { self = .unsignedInteger(integer) }
        // 2. 再读取其他数字及嵌套 JSON。
        else if let decimal = try? value.decode(Decimal.self) { self = .decimal(decimal) }
        else if let number = try? value.decode(Double.self) { self = .number(number) }
        else if let array = try? value.decode([JSONValue].self) { self = .array(array) }
        else { self = .object(try value.decode([String: JSONValue].self)) }
    }

    public func encode(to encoder: Encoder) throws {
        // 1. 将值按原来的 JSON 类型写回。
        var value = encoder.singleValueContainer()
        switch self {
        case .null: try value.encodeNil()
        case .bool(let bool): try value.encode(bool)
        case .integer(let integer): try value.encode(integer)
        case .unsignedInteger(let integer): try value.encode(integer)
        case .decimal(let decimal): try value.encode(decimal)
        case .number(let number): try value.encode(number)
        case .string(let string): try value.encode(string)
        case .array(let array): try value.encode(array)
        case .object(let object): try value.encode(object)
        }
    }
}

public let runtimeProtocolVersion = "6"

public enum RuntimeMethods {
    public static let agentDelete = RPCMethod<AgentNameParams, SetDefinitionsResult>(name: "agent/delete")
    public static let agentGet = RPCMethod<AgentNameParams, AgentConfig>(name: "agent/get")
    public static let agentGetOptions = RPCMethod<AgentOptionsRequest, ExternalOptions>(name: "agent/getOptions")
    public static let agentList = RPCMethod<EmptyParams, ListAgentsResult>(name: "agent/list")
    public static let agentListSessions = RPCMethod<ExternalSessionsRequest, ExternalSessionsResult>(name: "agent/listSessions")
    public static let agentPreviewSession = RPCMethod<ExternalSessionRequest, ExternalSessionPreview>(name: "agent/previewSession")
    public static let agentSet = RPCMethod<SetAgentParams, SetDefinitionsResult>(name: "agent/set")
    public static let attachmentUploadChunk = RPCMethod<UploadAttachmentChunkParams, UploadAttachmentChunkResult>(name: "attachment/uploadChunk")
    public static let browserAttach = RPCMethod<AttachBrowserParams, BrowserAttachResult>(name: "browser/attach")
    public static let browserControl = RPCMethod<ControlBrowserParams, EmptyResult>(name: "browser/control")
    public static let browserDetach = RPCMethod<BrowserDetachParams, EmptyResult>(name: "browser/detach")
    public static let browserList = RPCMethod<ListBrowserSessionsParams, ListBrowserSessionsResult>(name: "browser/list")
    public static let browserPick = RPCMethod<BrowserPickParams, BrowserElementInfo>(name: "browser/pick")
    public static let catalogAgentsList = RPCMethod<EmptyParams, ListAgentPresetsResult>(name: "catalog/agents/list")
    public static let catalogModelsList = RPCMethod<ProviderIDParams, ProviderModelsResult>(name: "catalog/models/list")
    public static let catalogProvidersList = RPCMethod<EmptyParams, ListCatalogProvidersResult>(name: "catalog/providers/list")
    public static let configGetWorld = RPCMethod<EmptyParams, GetWorldResult>(name: "config/getWorld")
    public static let configReload = RPCMethod<EmptyParams, SetDefinitionsResult>(name: "config/reload")
    public static let configSetDefaultModel = RPCMethod<SetDefaultModelParams, SetDefinitionsResult>(name: "config/setDefaultModel")
    public static let configSetWorld = RPCMethod<SetWorldParams, SetWorldResult>(name: "config/setWorld")
    public static let conversationAppendContextItems = RPCMethod<AppendContextItemsParams, EmptyResult>(name: "conversation/appendContextItems")
    public static let conversationCompact = RPCMethod<ConversationParams, CompactContextResult>(name: "conversation/compact")
    public static let conversationCreate = RPCMethod<CreateConversationParams, ConversationResult>(name: "conversation/create")
    public static let conversationDelete = RPCMethod<ConversationParams, EmptyResult>(name: "conversation/delete")
    public static let conversationFork = RPCMethod<ForkConversationParams, ConversationResult>(name: "conversation/fork")
    public static let conversationInterruptTurn = RPCMethod<ConversationParams, InterruptTurnResult>(name: "conversation/interruptTurn")
    public static let conversationInterruptTurnWithInput = RPCMethod<InterruptTurnWithInputParams, EmptyResult>(name: "conversation/interruptTurnWithInput")
    public static let conversationList = RPCMethod<ListConversationsParams, ListConversationsResult>(name: "conversation/list")
    public static let conversationOpen = RPCMethod<OpenConversationParams, ConversationResult>(name: "conversation/open")
    public static let conversationRead = RPCMethod<ConversationParams, ConversationResult>(name: "conversation/read")
    public static let conversationRunningSubscribe = RPCMethod<EmptyParams, RunningConversations>(name: "conversation/running/subscribe")
    public static let conversationRunningUnsubscribe = RPCMethod<EmptyParams, EmptyResult>(name: "conversation/running/unsubscribe")
    public static let conversationSetArchived = RPCMethod<SetConversationArchivedParams, ConversationResult>(name: "conversation/setArchived")
    public static let conversationSetClientExecutor = RPCMethod<SetClientExecutorParams, EmptyResult>(name: "conversation/setClientExecutor")
    public static let conversationSetExecutorSettings = RPCMethod<SetExecutorSettingsParams, ConversationResult>(name: "conversation/setExecutorSettings")
    public static let conversationSetTitle = RPCMethod<SetConversationTitleParams, EmptyResult>(name: "conversation/setTitle")
    public static let conversationSteerInput = RPCMethod<SteerInputParams, EmptyResult>(name: "conversation/steerInput")
    public static let conversationSubmitInput = RPCMethod<SubmitInputParams, SubmitInputResult>(name: "conversation/submitInput")
    public static let conversationSubscribe = RPCMethod<ConversationParams, SubscribeConversationResult>(name: "conversation/subscribe")
    public static let conversationUnsubscribe = RPCMethod<ConversationParams, EmptyResult>(name: "conversation/unsubscribe")
    public static let conversationWithdrawInput = RPCMethod<WithdrawInputParams, WithdrawInputResult>(name: "conversation/withdrawInput")
    public static let desktopAttach = RPCMethod<AttachDesktopParams, DesktopAttachResult>(name: "desktop/attach")
    public static let desktopDetach = RPCMethod<DesktopDetachParams, EmptyResult>(name: "desktop/detach")
    public static let desktopJoin = RPCMethod<JoinDesktopParams, EmptyResult>(name: "desktop/join")
    public static let executorConfigList = RPCMethod<EmptyParams, ListExecutorConfigsResult>(name: "executor/config/list")
    public static let executorCopyFile = RPCMethod<ExecutorCopyFileRequest, FileCopyResult>(name: "executor/copyFile")
    public static let executorDelete = RPCMethod<DeleteExecutorParams, SetDefinitionsResult>(name: "executor/delete")
    public static let executorExec = RPCMethod<ExecutorExecRequest, ExecutorExecResult>(name: "executor/exec")
    public static let executorGetConnectCommands = RPCMethod<GetExecutorConnectCommandsParams, GetExecutorConnectCommandsResult>(name: "executor/getConnectCommands")
    public static let executorList = RPCMethod<ListExecutorsParams, ListExecutorsResult>(name: "executor/list")
    public static let executorListDirectories = RPCMethod<ListDirectoriesParams, WorkspaceDirectories>(name: "executor/listDirectories")
    public static let executorResolveDirectory = RPCMethod<ResolveDirectoryParams, ResolveDirectoryResult>(name: "executor/resolveDirectory")
    public static let executorSet = RPCMethod<SetExecutorParams, SetDefinitionsResult>(name: "executor/set")
    public static let executorSetLocalDesktop = RPCMethod<SetLocalDesktopParams, SetDefinitionsResult>(name: "executor/setLocalDesktop")
    public static let executorSshConfigHosts = RPCMethod<EmptyParams, ListSSHConfigHostsResult>(name: "executor/sshConfigHosts")
    public static let executorSubscribe = RPCMethod<ExecutorStatusParams, ExecutorStatusUpdatedParams>(name: "executor/subscribe")
    public static let executorTest = RPCMethod<TestSSHExecutorParams, TestSSHExecutorResult>(name: "executor/test")
    public static let executorTool = RPCMethod<CallExecutorToolParams, ToolResult>(name: "executor/tool")
    public static let executorUnsubscribe = RPCMethod<ExecutorStatusParams, EmptyResult>(name: "executor/unsubscribe")
    public static let fileList = RPCMethod<ListFilesParams, ListFilesResult>(name: "file/list")
    public static let fileRead = RPCMethod<ReadFileParams, ReadFileResult>(name: "file/read")
    public static let fileWrite = RPCMethod<WriteFileParams, WriteFileResult>(name: "file/write")
    public static let gitStatus = RPCMethod<GitStatusParams, GitStatusResult>(name: "git/status")
    public static let hookList = RPCMethod<EmptyParams, ListHooksResult>(name: "hook/list")
    public static let initialize = RPCMethod<InitializeParams, InitializeResult>(name: "initialize")
    public static let mcpServerList = RPCMethod<ConversationParams, ListMCPServersResult>(name: "mcpServer/list")
    public static let modelList = RPCMethod<ListModelsParams, ModelList>(name: "model/list")
    public static let projectCreate = RPCMethod<ProjectParams, Project>(name: "project/create")
    public static let projectDelete = RPCMethod<ProjectParams, EmptyResult>(name: "project/delete")
    public static let projectList = RPCMethod<ListProjectsParams, ListProjectsResult>(name: "project/list")
    public static let projectSetName = RPCMethod<SetProjectNameParams, EmptyResult>(name: "project/setName")
    public static let providerDelete = RPCMethod<ProviderIDParams, SetDefinitionsResult>(name: "provider/delete")
    public static let providerFetchModels = RPCMethod<ProviderParams, ProviderModelsResult>(name: "provider/fetchModels")
    public static let providerList = RPCMethod<EmptyParams, ListProvidersResult>(name: "provider/list")
    public static let providerSet = RPCMethod<SetProviderParams, SetDefinitionsResult>(name: "provider/set")
    public static let serverPing = RPCMethod<EmptyParams, EmptyResult>(name: "server/ping")
    public static let serverResetToken = RPCMethod<EmptyParams, ResetTokenResult>(name: "server/resetToken")
    public static let sessionContextUsage = RPCMethod<SessionParams, SessionContextUsage>(name: "session/contextUsage")
    public static let sessionDetach = RPCMethod<SessionParams, ConversationResult>(name: "session/detach")
    public static let sessionDetails = RPCMethod<SessionParams, SessionDetails>(name: "session/details")
    public static let sessionGet = RPCMethod<GetSessionParams, SessionResult>(name: "session/get")
    public static let sessionHistory = RPCMethod<ReadSessionHistoryParams, ListItemsResult>(name: "session/history")
    public static let sessionImport = RPCMethod<ImportSessionRequest, ConversationResult>(name: "session/import")
    public static let sessionItemsList = RPCMethod<ListItemsParams, ListItemsResult>(name: "session/items/list")
    public static let sessionList = RPCMethod<ListSessionsParams, ListSessionsResult>(name: "session/list")
    public static let sessionReload = RPCMethod<SessionParams, EmptyResult>(name: "session/reload")
    public static let sessionSend = RPCMethod<SendSessionParams, SendSessionResult>(name: "session/send")
    public static let sessionSetAgent = RPCMethod<SetSessionAgentParams, SessionResult>(name: "session/setAgent")
    public static let sessionSetModel = RPCMethod<SetSessionModelParams, SessionResult>(name: "session/setModel")
    public static let sessionSetOption = RPCMethod<SetSessionOptionParams, EmptyResult>(name: "session/setOption")
    public static let sessionSpawn = RPCMethod<SpawnSessionParams, SpawnAgentResult>(name: "session/spawn")
    public static let sessionStop = RPCMethod<StopSessionParams, StopSessionResult>(name: "session/stop")
    public static let sessionSubscribe = RPCMethod<SessionParams, SubscribeSessionResult>(name: "session/subscribe")
    public static let sessionTurnsGet = RPCMethod<GetTurnsParams, GetTurnsResult>(name: "session/turns/get")
    public static let sessionTurnsList = RPCMethod<ListTurnsParams, ListTurnsResult>(name: "session/turns/list")
    public static let sessionUnsubscribe = RPCMethod<SessionParams, EmptyResult>(name: "session/unsubscribe")
    public static let sessionUpdate = RPCMethod<UpdateSessionParams, SessionResult>(name: "session/update")
    public static let sessionWait = RPCMethod<WaitSessionParams, WaitAgentResult>(name: "session/wait")
    public static let skillGet = RPCMethod<GetSkillParams, GetSkillResult>(name: "skill/get")
    public static let skillList = RPCMethod<ListSkillsParams, [SkillInfo]?>(name: "skill/list")
    public static let skillSetDisabled = RPCMethod<SetSkillDisabledParams, SetDefinitionsResult>(name: "skill/setDisabled")
    public static let terminalAttach = RPCMethod<TerminalAttachParams, TerminalAttachResult>(name: "terminal/attach")
    public static let terminalCapture = RPCMethod<TerminalCaptureParams, TerminalCaptureResult>(name: "terminal/capture")
    public static let terminalClose = RPCMethod<TerminalParams, EmptyResult>(name: "terminal/close")
    public static let terminalInput = RPCMethod<TerminalInputParams, EmptyResult>(name: "terminal/input")
    public static let terminalOpen = RPCMethod<TerminalOpenParams, TerminalOpenResult>(name: "terminal/open")
    public static let terminalReset = RPCMethod<TerminalParams, EmptyResult>(name: "terminal/reset")
    public static let terminalSubscribe = RPCMethod<EmptyParams, TerminalListResult>(name: "terminal/subscribe")
    public static let terminalUnsubscribe = RPCMethod<EmptyParams, EmptyResult>(name: "terminal/unsubscribe")
    public static let worldAdminAcceptDomain = RPCMethod<WorldDomainParams, EmptyResult>(name: "world/admin/acceptDomain")
    public static let worldAdminAddDomain = RPCMethod<AddDomainRequest, PeerDomain>(name: "world/admin/addDomain")
    public static let worldAdminCreateToken = RPCMethod<CreateJoinTokenRequest, CreateJoinTokenResponse>(name: "world/admin/createToken")
    public static let worldAdminDeleteDomain = RPCMethod<WorldDomainParams, EmptyResult>(name: "world/admin/deleteDomain")
    public static let worldAdminGetACL = RPCMethod<EmptyParams, [ACLRule]?>(name: "world/admin/getACL")
    public static let worldAdminGetACLMatrix = RPCMethod<GetACLMatrixRequest, ACLMatrix>(name: "world/admin/getACLMatrix")
    public static let worldAdminListDomains = RPCMethod<EmptyParams, ListDomainsResult>(name: "world/admin/listDomains")
    public static let worldAdminListNodes = RPCMethod<EmptyParams, [AdminNode]?>(name: "world/admin/listNodes")
    public static let worldAdminListTokens = RPCMethod<EmptyParams, [JoinTokenInfo]?>(name: "world/admin/listTokens")
    public static let worldAdminListUsers = RPCMethod<EmptyParams, ListUsersResult>(name: "world/admin/listUsers")
    public static let worldAdminRejectDomain = RPCMethod<WorldDomainParams, EmptyResult>(name: "world/admin/rejectDomain")
    public static let worldAdminReplaceACL = RPCMethod<[ACLRule]?, EmptyResult>(name: "world/admin/replaceACL")
    public static let worldAdminRevokeNode = RPCMethod<WorldNodeParams, EmptyResult>(name: "world/admin/revokeNode")
    public static let worldAdminRevokeOwner = RPCMethod<WorldOwnerParams, EmptyResult>(name: "world/admin/revokeOwner")
    public static let worldAdminRevokeToken = RPCMethod<WorldTokenParams, EmptyResult>(name: "world/admin/revokeToken")
    public static let worldCancelMessage = RPCMethod<WorldMessageParams, WorldMessage>(name: "world/cancelMessage")
    public static let worldForward = RPCMethod<ForwardRequest, WorldMessage>(name: "world/forward")
    public static let worldGetStatus = RPCMethod<EmptyParams, NodeStatus>(name: "world/getStatus")
    public static let worldInspectPeer = RPCMethod<InspectNodeRequest, InspectNodeResult>(name: "world/inspectPeer")
    public static let worldInterruptSession = RPCMethod<InterruptSessionRequest, InterruptSessionResult>(name: "world/interruptSession")
    public static let worldListMessages = RPCMethod<ListMessagesParams, MessagePage>(name: "world/listMessages")
    public static let worldListPeers = RPCMethod<EmptyParams, ListPeersResult>(name: "world/listPeers")
    public static let worldListThreads = RPCMethod<ListThreadsParams, ThreadPage>(name: "world/listThreads")
    public static let worldReadConversation = RPCMethod<ReadConversationRequest, ReadConversationResult>(name: "world/readConversation")
    public static let worldSendMessage = RPCMethod<SendMessageRequest, WorldMessage>(name: "world/sendMessage")
    public static let worldSubscribe = RPCMethod<EmptyParams, EmptyResult>(name: "world/subscribe")
    public static let worldUnsubscribe = RPCMethod<EmptyParams, EmptyResult>(name: "world/unsubscribe")
}

public enum ServerNotification: Codable, Sendable {
    case browserClosed(BrowserClosedParams)
    case browserEvent(BrowserMessageParams)
    case clientMCPConnect(ClientMCPConnectParams)
    case clientMCPDisconnect(ClientMCPDisconnectParams)
    case clientMCPMessage(ClientMCPMessageParams)
    case conversationRunningChanged(RunningConversations)
    case conversationRunningClosed(RunningConversationsClosedParams)
    case conversationTitleUpdated(ConversationTitleUpdatedParams)
    case desktopClosed(DesktopClosedParams)
    case desktopHostVersionMismatch(DesktopHostVersionMismatchParams)
    case executorCopyFileProgress(ExecutorCopyFileProgressParams)
    case executorStatusUpdated(ExecutorStatusUpdatedParams)
    case hookCompleted(HookRunParams)
    case hookStarted(HookRunParams)
    case itemCompleted(ItemEventParams)
    case itemDelta(ItemEventParams)
    case itemInterrupted(ItemEventParams)
    case itemStarted(ItemEventParams)
    case itemToolProgress(ItemEventParams)
    case itemsSaved(ItemsSavedParams)
    case sessionExternalStateUpdated(SessionExternalStateUpdatedParams)
    case sessionPendingInputsUpdated(SessionPendingInputsUpdatedParams)
    case sessionStarted(SessionStartedParams)
    case sessionStatusUpdated(SessionStatusUpdatedParams)
    case sessionStopped(SessionStoppedParams)
    case subscriptionClosed(SubscriptionClosedParams)
    case terminalExited(TerminalExitedParams)
    case terminalListChanged(TerminalListResult)
    case terminalListClosed(TerminalsClosedParams)
    case terminalOutput(TerminalOutputParams)
    case turnFinished(TurnFinishedParams)
    case turnStarted(TurnStartedParams)
    case worldMessageUpdated(NodeNotification)
    case worldMessageUpdatedClosed(WorldMessageUpdatedClosedParams)
    case unknown(method: String, params: JSONValue?)

    private enum CodingKeys: String, CodingKey {
        case method = "method"
        case params = "params"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        let method = try fields.decode(String.self, forKey: .method)
        switch method {
        case "browser/closed": self = .browserClosed(try fields.decode(BrowserClosedParams.self, forKey: .params))
        case "browser/event": self = .browserEvent(try fields.decode(BrowserMessageParams.self, forKey: .params))
        case "clientMCP/connect": self = .clientMCPConnect(try fields.decode(ClientMCPConnectParams.self, forKey: .params))
        case "clientMCP/disconnect": self = .clientMCPDisconnect(try fields.decode(ClientMCPDisconnectParams.self, forKey: .params))
        case "clientMCP/message": self = .clientMCPMessage(try fields.decode(ClientMCPMessageParams.self, forKey: .params))
        case "conversation/runningChanged": self = .conversationRunningChanged(try fields.decode(RunningConversations.self, forKey: .params))
        case "conversation/runningClosed": self = .conversationRunningClosed(try fields.decode(RunningConversationsClosedParams.self, forKey: .params))
        case "conversation/titleUpdated": self = .conversationTitleUpdated(try fields.decode(ConversationTitleUpdatedParams.self, forKey: .params))
        case "desktop/closed": self = .desktopClosed(try fields.decode(DesktopClosedParams.self, forKey: .params))
        case "desktop/host_version_mismatch": self = .desktopHostVersionMismatch(try fields.decode(DesktopHostVersionMismatchParams.self, forKey: .params))
        case "executor/copyFileProgress": self = .executorCopyFileProgress(try fields.decode(ExecutorCopyFileProgressParams.self, forKey: .params))
        case "executor/statusUpdated": self = .executorStatusUpdated(try fields.decode(ExecutorStatusUpdatedParams.self, forKey: .params))
        case "hook/completed": self = .hookCompleted(try fields.decode(HookRunParams.self, forKey: .params))
        case "hook/started": self = .hookStarted(try fields.decode(HookRunParams.self, forKey: .params))
        case "item/completed": self = .itemCompleted(try fields.decode(ItemEventParams.self, forKey: .params))
        case "item/delta": self = .itemDelta(try fields.decode(ItemEventParams.self, forKey: .params))
        case "item/interrupted": self = .itemInterrupted(try fields.decode(ItemEventParams.self, forKey: .params))
        case "item/started": self = .itemStarted(try fields.decode(ItemEventParams.self, forKey: .params))
        case "item/toolProgress": self = .itemToolProgress(try fields.decode(ItemEventParams.self, forKey: .params))
        case "items/saved": self = .itemsSaved(try fields.decode(ItemsSavedParams.self, forKey: .params))
        case "session/externalStateUpdated": self = .sessionExternalStateUpdated(try fields.decode(SessionExternalStateUpdatedParams.self, forKey: .params))
        case "session/pendingInputsUpdated": self = .sessionPendingInputsUpdated(try fields.decode(SessionPendingInputsUpdatedParams.self, forKey: .params))
        case "session/started": self = .sessionStarted(try fields.decode(SessionStartedParams.self, forKey: .params))
        case "session/statusUpdated": self = .sessionStatusUpdated(try fields.decode(SessionStatusUpdatedParams.self, forKey: .params))
        case "session/stopped": self = .sessionStopped(try fields.decode(SessionStoppedParams.self, forKey: .params))
        case "subscription/closed": self = .subscriptionClosed(try fields.decode(SubscriptionClosedParams.self, forKey: .params))
        case "terminal/exited": self = .terminalExited(try fields.decode(TerminalExitedParams.self, forKey: .params))
        case "terminal/listChanged": self = .terminalListChanged(try fields.decode(TerminalListResult.self, forKey: .params))
        case "terminal/listClosed": self = .terminalListClosed(try fields.decode(TerminalsClosedParams.self, forKey: .params))
        case "terminal/output": self = .terminalOutput(try fields.decode(TerminalOutputParams.self, forKey: .params))
        case "turn/finished": self = .turnFinished(try fields.decode(TurnFinishedParams.self, forKey: .params))
        case "turn/started": self = .turnStarted(try fields.decode(TurnStartedParams.self, forKey: .params))
        case "world/messageUpdated": self = .worldMessageUpdated(try fields.decode(NodeNotification.self, forKey: .params))
        case "world/messageUpdatedClosed": self = .worldMessageUpdatedClosed(try fields.decode(WorldMessageUpdatedClosedParams.self, forKey: .params))
        default:
            let params = fields.contains(.params) ? try fields.decode(JSONValue.self, forKey: .params) : nil
            self = .unknown(method: method, params: params)
        }
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        switch self {
        case .browserClosed(let params):
            try fields.encode("browser/closed", forKey: .method)
            try fields.encode(params, forKey: .params)
        case .browserEvent(let params):
            try fields.encode("browser/event", forKey: .method)
            try fields.encode(params, forKey: .params)
        case .clientMCPConnect(let params):
            try fields.encode("clientMCP/connect", forKey: .method)
            try fields.encode(params, forKey: .params)
        case .clientMCPDisconnect(let params):
            try fields.encode("clientMCP/disconnect", forKey: .method)
            try fields.encode(params, forKey: .params)
        case .clientMCPMessage(let params):
            try fields.encode("clientMCP/message", forKey: .method)
            try fields.encode(params, forKey: .params)
        case .conversationRunningChanged(let params):
            try fields.encode("conversation/runningChanged", forKey: .method)
            try fields.encode(params, forKey: .params)
        case .conversationRunningClosed(let params):
            try fields.encode("conversation/runningClosed", forKey: .method)
            try fields.encode(params, forKey: .params)
        case .conversationTitleUpdated(let params):
            try fields.encode("conversation/titleUpdated", forKey: .method)
            try fields.encode(params, forKey: .params)
        case .desktopClosed(let params):
            try fields.encode("desktop/closed", forKey: .method)
            try fields.encode(params, forKey: .params)
        case .desktopHostVersionMismatch(let params):
            try fields.encode("desktop/host_version_mismatch", forKey: .method)
            try fields.encode(params, forKey: .params)
        case .executorCopyFileProgress(let params):
            try fields.encode("executor/copyFileProgress", forKey: .method)
            try fields.encode(params, forKey: .params)
        case .executorStatusUpdated(let params):
            try fields.encode("executor/statusUpdated", forKey: .method)
            try fields.encode(params, forKey: .params)
        case .hookCompleted(let params):
            try fields.encode("hook/completed", forKey: .method)
            try fields.encode(params, forKey: .params)
        case .hookStarted(let params):
            try fields.encode("hook/started", forKey: .method)
            try fields.encode(params, forKey: .params)
        case .itemCompleted(let params):
            try fields.encode("item/completed", forKey: .method)
            try fields.encode(params, forKey: .params)
        case .itemDelta(let params):
            try fields.encode("item/delta", forKey: .method)
            try fields.encode(params, forKey: .params)
        case .itemInterrupted(let params):
            try fields.encode("item/interrupted", forKey: .method)
            try fields.encode(params, forKey: .params)
        case .itemStarted(let params):
            try fields.encode("item/started", forKey: .method)
            try fields.encode(params, forKey: .params)
        case .itemToolProgress(let params):
            try fields.encode("item/toolProgress", forKey: .method)
            try fields.encode(params, forKey: .params)
        case .itemsSaved(let params):
            try fields.encode("items/saved", forKey: .method)
            try fields.encode(params, forKey: .params)
        case .sessionExternalStateUpdated(let params):
            try fields.encode("session/externalStateUpdated", forKey: .method)
            try fields.encode(params, forKey: .params)
        case .sessionPendingInputsUpdated(let params):
            try fields.encode("session/pendingInputsUpdated", forKey: .method)
            try fields.encode(params, forKey: .params)
        case .sessionStarted(let params):
            try fields.encode("session/started", forKey: .method)
            try fields.encode(params, forKey: .params)
        case .sessionStatusUpdated(let params):
            try fields.encode("session/statusUpdated", forKey: .method)
            try fields.encode(params, forKey: .params)
        case .sessionStopped(let params):
            try fields.encode("session/stopped", forKey: .method)
            try fields.encode(params, forKey: .params)
        case .subscriptionClosed(let params):
            try fields.encode("subscription/closed", forKey: .method)
            try fields.encode(params, forKey: .params)
        case .terminalExited(let params):
            try fields.encode("terminal/exited", forKey: .method)
            try fields.encode(params, forKey: .params)
        case .terminalListChanged(let params):
            try fields.encode("terminal/listChanged", forKey: .method)
            try fields.encode(params, forKey: .params)
        case .terminalListClosed(let params):
            try fields.encode("terminal/listClosed", forKey: .method)
            try fields.encode(params, forKey: .params)
        case .terminalOutput(let params):
            try fields.encode("terminal/output", forKey: .method)
            try fields.encode(params, forKey: .params)
        case .turnFinished(let params):
            try fields.encode("turn/finished", forKey: .method)
            try fields.encode(params, forKey: .params)
        case .turnStarted(let params):
            try fields.encode("turn/started", forKey: .method)
            try fields.encode(params, forKey: .params)
        case .worldMessageUpdated(let params):
            try fields.encode("world/messageUpdated", forKey: .method)
            try fields.encode(params, forKey: .params)
        case .worldMessageUpdatedClosed(let params):
            try fields.encode("world/messageUpdatedClosed", forKey: .method)
            try fields.encode(params, forKey: .params)
        case .unknown(let method, let params):
            try fields.encode(method, forKey: .method)
            try fields.encodeIfPresent(params, forKey: .params)
        }
    }
}

public enum ClientNotification: Codable, Sendable {
    case browserSend(BrowserMessageParams)
    case clientMCPClosed(ClientMCPClosedParams)
    case clientMCPMessage(ClientMCPMessageParams)
    case terminalInput(TerminalInputParams)
    case terminalResize(TerminalResizeParams)
    case unknown(method: String, params: JSONValue?)

    private enum CodingKeys: String, CodingKey {
        case method = "method"
        case params = "params"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        let method = try fields.decode(String.self, forKey: .method)
        switch method {
        case "browser/send": self = .browserSend(try fields.decode(BrowserMessageParams.self, forKey: .params))
        case "clientMCP/closed": self = .clientMCPClosed(try fields.decode(ClientMCPClosedParams.self, forKey: .params))
        case "clientMCP/message": self = .clientMCPMessage(try fields.decode(ClientMCPMessageParams.self, forKey: .params))
        case "terminal/input": self = .terminalInput(try fields.decode(TerminalInputParams.self, forKey: .params))
        case "terminal/resize": self = .terminalResize(try fields.decode(TerminalResizeParams.self, forKey: .params))
        default:
            let params = fields.contains(.params) ? try fields.decode(JSONValue.self, forKey: .params) : nil
            self = .unknown(method: method, params: params)
        }
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        switch self {
        case .browserSend(let params):
            try fields.encode("browser/send", forKey: .method)
            try fields.encode(params, forKey: .params)
        case .clientMCPClosed(let params):
            try fields.encode("clientMCP/closed", forKey: .method)
            try fields.encode(params, forKey: .params)
        case .clientMCPMessage(let params):
            try fields.encode("clientMCP/message", forKey: .method)
            try fields.encode(params, forKey: .params)
        case .terminalInput(let params):
            try fields.encode("terminal/input", forKey: .method)
            try fields.encode(params, forKey: .params)
        case .terminalResize(let params):
            try fields.encode("terminal/resize", forKey: .method)
            try fields.encode(params, forKey: .params)
        case .unknown(let method, let params):
            try fields.encode(method, forKey: .method)
            try fields.encodeIfPresent(params, forKey: .params)
        }
    }
}

public struct ProviderData: Codable, Sendable {
    public var `protocol`: `Protocol`
    public var models: [String]?
    public var fields: [String: JSONValue]?

    public init(`protocol`: `Protocol`, models: [String]? = nil, fields: [String: JSONValue]? = nil) {
        self.`protocol` = `protocol`
        self.models = models
        self.fields = fields
    }

    private enum CodingKeys: String, CodingKey {
        case `protocol` = "protocol"
        case models = "models"
        case fields = "fields"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.`protocol` = try fields.decode(`Protocol`.self, forKey: .`protocol`)
        self.models = try fields.decodeIfPresent([String].self, forKey: .models)
        self.fields = try fields.decodeIfPresent([String: JSONValue].self, forKey: .fields)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.`protocol`, forKey: .`protocol`)
        try fields.encodeIfPresent(self.models, forKey: .models)
        try fields.encode(self.fields, forKey: .fields)
    }
}

public enum ReasoningContext: RawRepresentable, Codable, Sendable, Equatable {
    case empty
    case allTurns
    case currentTurn
    case unknownValue(String)

    public init(rawValue: String) {
        switch rawValue {
        case "": self = .empty
        case "all_turns": self = .allTurns
        case "current_turn": self = .currentTurn
        default: self = .unknownValue(rawValue)
        }
    }

    public var rawValue: String {
        switch self {
        case .empty: ""
        case .allTurns: "all_turns"
        case .currentTurn: "current_turn"
        case .unknownValue(let value): value
        }
    }

    public init(from decoder: Decoder) throws {
        self.init(rawValue: try decoder.singleValueContainer().decode(String.self))
    }

    public func encode(to encoder: Encoder) throws {
        var value = encoder.singleValueContainer()
        try value.encode(rawValue)
    }
}

public enum Role: RawRepresentable, Codable, Sendable, Equatable {
    case assistant
    case developer
    case system
    case tool
    case user
    case unknownValue(String)

    public init(rawValue: String) {
        switch rawValue {
        case "assistant": self = .assistant
        case "developer": self = .developer
        case "system": self = .system
        case "tool": self = .tool
        case "user": self = .user
        default: self = .unknownValue(rawValue)
        }
    }

    public var rawValue: String {
        switch self {
        case .assistant: "assistant"
        case .developer: "developer"
        case .system: "system"
        case .tool: "tool"
        case .user: "user"
        case .unknownValue(let value): value
        }
    }

    public init(from decoder: Decoder) throws {
        self.init(rawValue: try decoder.singleValueContainer().decode(String.self))
    }

    public func encode(to encoder: Encoder) throws {
        var value = encoder.singleValueContainer()
        try value.encode(rawValue)
    }
}

public enum `Protocol`: RawRepresentable, Codable, Sendable, Equatable {
    case claude
    case gemini
    case openaiChat
    case openaiResponses
    case unknown
    case unknownValue(String)

    public init(rawValue: String) {
        switch rawValue {
        case "claude": self = .claude
        case "gemini": self = .gemini
        case "openai_chat": self = .openaiChat
        case "openai_responses": self = .openaiResponses
        case "unknown": self = .unknown
        default: self = .unknownValue(rawValue)
        }
    }

    public var rawValue: String {
        switch self {
        case .claude: "claude"
        case .gemini: "gemini"
        case .openaiChat: "openai_chat"
        case .openaiResponses: "openai_responses"
        case .unknown: "unknown"
        case .unknownValue(let value): value
        }
    }

    public init(from decoder: Decoder) throws {
        self.init(rawValue: try decoder.singleValueContainer().decode(String.self))
    }

    public func encode(to encoder: Encoder) throws {
        var value = encoder.singleValueContainer()
        try value.encode(rawValue)
    }
}

public struct WorldNodeSettings: Codable, Sendable {
    public var enabled: Bool
    public var name: String
    public var domain: String
    public var serverURL: String
    public var directURLs: [String]?
    public var defaultTarget: String
    public var advertiseTargets: [AdvertisedTarget]?

    public init(enabled: Bool, name: String, domain: String, serverURL: String, directURLs: [String]? = nil, defaultTarget: String, advertiseTargets: [AdvertisedTarget]? = nil) {
        self.enabled = enabled
        self.name = name
        self.domain = domain
        self.serverURL = serverURL
        self.directURLs = directURLs
        self.defaultTarget = defaultTarget
        self.advertiseTargets = advertiseTargets
    }

    private enum CodingKeys: String, CodingKey {
        case enabled = "enabled"
        case name = "name"
        case domain = "domain"
        case serverURL = "server_url"
        case directURLs = "direct_urls"
        case defaultTarget = "default_target"
        case advertiseTargets = "advertise_targets"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.enabled = try fields.decode(Bool.self, forKey: .enabled)
        self.name = try fields.decode(String.self, forKey: .name)
        self.domain = try fields.decode(String.self, forKey: .domain)
        self.serverURL = try fields.decode(String.self, forKey: .serverURL)
        self.directURLs = try fields.decodeIfPresent([String].self, forKey: .directURLs)
        self.defaultTarget = try fields.decode(String.self, forKey: .defaultTarget)
        self.advertiseTargets = try fields.decodeIfPresent([AdvertisedTarget].self, forKey: .advertiseTargets)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.enabled, forKey: .enabled)
        try fields.encode(self.name, forKey: .name)
        try fields.encode(self.domain, forKey: .domain)
        try fields.encode(self.serverURL, forKey: .serverURL)
        try fields.encode(self.directURLs, forKey: .directURLs)
        try fields.encode(self.defaultTarget, forKey: .defaultTarget)
        try fields.encode(self.advertiseTargets, forKey: .advertiseTargets)
    }
}

public struct WorldRemoteAccessConfig: Codable, Sendable {
    public var enabled: Bool
    public var name: String?

    public init(enabled: Bool, name: String? = nil) {
        self.enabled = enabled
        self.name = name
    }

    private enum CodingKeys: String, CodingKey {
        case enabled = "enabled"
        case name = "name"
    }
}

public struct WorldServerSettings: Codable, Sendable {
    public var enabled: Bool
    public var domain: String
    public var isDatabaseCreated: Bool

    public init(enabled: Bool, domain: String, isDatabaseCreated: Bool) {
        self.enabled = enabled
        self.domain = domain
        self.isDatabaseCreated = isDatabaseCreated
    }

    private enum CodingKeys: String, CodingKey {
        case enabled = "enabled"
        case domain = "domain"
        case isDatabaseCreated = "is_database_created"
    }
}

public struct WorldSettings: Codable, Sendable {
    public var remoteAccess: WorldRemoteAccessConfig
    public var relays: [String]?
    public var relayMode: String
    public var webURL: String
    public var node: WorldNodeSettings
    public var server: WorldServerSettings

    public init(remoteAccess: WorldRemoteAccessConfig, relays: [String]? = nil, relayMode: String, webURL: String, node: WorldNodeSettings, server: WorldServerSettings) {
        self.remoteAccess = remoteAccess
        self.relays = relays
        self.relayMode = relayMode
        self.webURL = webURL
        self.node = node
        self.server = server
    }

    private enum CodingKeys: String, CodingKey {
        case remoteAccess = "remote_access"
        case relays = "relays"
        case relayMode = "relay_mode"
        case webURL = "web_url"
        case node = "node"
        case server = "server"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.remoteAccess = try fields.decode(WorldRemoteAccessConfig.self, forKey: .remoteAccess)
        self.relays = try fields.decodeIfPresent([String].self, forKey: .relays)
        self.relayMode = try fields.decode(String.self, forKey: .relayMode)
        self.webURL = try fields.decode(String.self, forKey: .webURL)
        self.node = try fields.decode(WorldNodeSettings.self, forKey: .node)
        self.server = try fields.decode(WorldServerSettings.self, forKey: .server)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.remoteAccess, forKey: .remoteAccess)
        try fields.encode(self.relays, forKey: .relays)
        try fields.encode(self.relayMode, forKey: .relayMode)
        try fields.encode(self.webURL, forKey: .webURL)
        try fields.encode(self.node, forKey: .node)
        try fields.encode(self.server, forKey: .server)
    }
}

public struct DesktopError: Codable, Sendable {
    public var code: DesktopErrorCode
    public var message: String
    public var installCommand: String?

    public init(code: DesktopErrorCode, message: String, installCommand: String? = nil) {
        self.code = code
        self.message = message
        self.installCommand = installCommand
    }

    private enum CodingKeys: String, CodingKey {
        case code = "code"
        case message = "message"
        case installCommand = "install_command"
    }
}

public enum DesktopErrorCode: RawRepresentable, Codable, Sendable, Equatable {
    case connectFailed
    case connectionLost
    case envdMissing
    case environmentMissing
    case notSupported
    case passwordRejected
    case permissionRequired
    case versionMismatch
    case unknownValue(String)

    public init(rawValue: String) {
        switch rawValue {
        case "connect_failed": self = .connectFailed
        case "connection_lost": self = .connectionLost
        case "envd_missing": self = .envdMissing
        case "environment_missing": self = .environmentMissing
        case "not_supported": self = .notSupported
        case "password_rejected": self = .passwordRejected
        case "permission_required": self = .permissionRequired
        case "version_mismatch": self = .versionMismatch
        default: self = .unknownValue(rawValue)
        }
    }

    public var rawValue: String {
        switch self {
        case .connectFailed: "connect_failed"
        case .connectionLost: "connection_lost"
        case .envdMissing: "envd_missing"
        case .environmentMissing: "environment_missing"
        case .notSupported: "not_supported"
        case .passwordRejected: "password_rejected"
        case .permissionRequired: "permission_required"
        case .versionMismatch: "version_mismatch"
        case .unknownValue(let value): value
        }
    }

    public init(from decoder: Decoder) throws {
        self.init(rawValue: try decoder.singleValueContainer().decode(String.self))
    }

    public func encode(to encoder: Encoder) throws {
        var value = encoder.singleValueContainer()
        try value.encode(rawValue)
    }
}

public struct AgentItemDelta: Codable, Sendable {
    public var text: String?
    public var reasoningSummary: [String]?
    public var reasoningContent: [String]?
    public var arguments: String?

    public init(text: String? = nil, reasoningSummary: [String]? = nil, reasoningContent: [String]? = nil, arguments: String? = nil) {
        self.text = text
        self.reasoningSummary = reasoningSummary
        self.reasoningContent = reasoningContent
        self.arguments = arguments
    }

    private enum CodingKeys: String, CodingKey {
        case text = "text"
        case reasoningSummary = "summary"
        case reasoningContent = "content"
        case arguments = "arguments"
    }
}

public struct AgentPreset: Codable, Sendable {
    public var name: String
    public var displayName: String
    public var description: String
    public var command: String
    public var args: [String]?
    public var env: [String: String]?
    public var ephemeralParamOverwrite: [String: [String: JSONValue]?]?
    public var icon: String

    public init(name: String, displayName: String, description: String, command: String, args: [String]? = nil, env: [String: String]? = nil, ephemeralParamOverwrite: [String: [String: JSONValue]?]? = nil, icon: String) {
        self.name = name
        self.displayName = displayName
        self.description = description
        self.command = command
        self.args = args
        self.env = env
        self.ephemeralParamOverwrite = ephemeralParamOverwrite
        self.icon = icon
    }

    private enum CodingKeys: String, CodingKey {
        case name = "name"
        case displayName = "display_name"
        case description = "description"
        case command = "command"
        case args = "args"
        case env = "env"
        case ephemeralParamOverwrite = "ephemeral_param_overwrite"
        case icon = "icon"
    }
}

public struct AgentToolProgress: Codable, Sendable {
    public var callID: String
    public var stream: ExecutionStreamType
    public var content: JSONValue

    public init(callID: String, stream: ExecutionStreamType, content: JSONValue) {
        self.callID = callID
        self.stream = stream
        self.content = content
    }

    private enum CodingKeys: String, CodingKey {
        case callID = "call_id"
        case stream = "stream"
        case content = "content"
    }
}

public enum ContextCategory: RawRepresentable, Codable, Sendable, Equatable {
    case agentChange
    case agentMessage
    case assistantText
    case executorsChange
    case instruction
    case modelChange
    case modelError
    case reasoning
    case summary
    case toolCall
    case toolResult
    case turnInterrupted
    case userInput
    case unknownValue(String)

    public init(rawValue: String) {
        switch rawValue {
        case "agent_change": self = .agentChange
        case "agent_message": self = .agentMessage
        case "assistant_text": self = .assistantText
        case "executors_change": self = .executorsChange
        case "instruction": self = .instruction
        case "model_change": self = .modelChange
        case "model_error": self = .modelError
        case "reasoning": self = .reasoning
        case "summary": self = .summary
        case "tool_call": self = .toolCall
        case "tool_result": self = .toolResult
        case "turn_interrupted": self = .turnInterrupted
        case "user_input": self = .userInput
        default: self = .unknownValue(rawValue)
        }
    }

    public var rawValue: String {
        switch self {
        case .agentChange: "agent_change"
        case .agentMessage: "agent_message"
        case .assistantText: "assistant_text"
        case .executorsChange: "executors_change"
        case .instruction: "instruction"
        case .modelChange: "model_change"
        case .modelError: "model_error"
        case .reasoning: "reasoning"
        case .summary: "summary"
        case .toolCall: "tool_call"
        case .toolResult: "tool_result"
        case .turnInterrupted: "turn_interrupted"
        case .userInput: "user_input"
        case .unknownValue(let value): value
        }
    }

    public init(from decoder: Decoder) throws {
        self.init(rawValue: try decoder.singleValueContainer().decode(String.self))
    }

    public func encode(to encoder: Encoder) throws {
        var value = encoder.singleValueContainer()
        try value.encode(rawValue)
    }
}

public struct ItemTokens: Codable, Sendable {
    public var itemID: ItemID
    public var turnID: TurnID
    public var category: ContextCategory
    public var tokens: Int

    public init(itemID: ItemID, turnID: TurnID, category: ContextCategory, tokens: Int) {
        self.itemID = itemID
        self.turnID = turnID
        self.category = category
        self.tokens = tokens
    }

    private enum CodingKeys: String, CodingKey {
        case itemID = "item_id"
        case turnID = "turn_id"
        case category = "category"
        case tokens = "tokens"
    }
}

public struct ExecutorDetails: Codable, Sendable {
    public var id: String
    public var kind: ExecutorKind
    public var description: String?
    public var workspaceDirectory: String?
    public var pathStyle: PathStyle
    public var status: EnvdStatus?
    public var capabilities: [ExecutorCapability]?

    public init(id: String, kind: ExecutorKind, description: String? = nil, workspaceDirectory: String? = nil, pathStyle: PathStyle, status: EnvdStatus? = nil, capabilities: [ExecutorCapability]? = nil) {
        self.id = id
        self.kind = kind
        self.description = description
        self.workspaceDirectory = workspaceDirectory
        self.pathStyle = pathStyle
        self.status = status
        self.capabilities = capabilities
    }

    private enum CodingKeys: String, CodingKey {
        case id = "id"
        case kind = "kind"
        case description = "description"
        case workspaceDirectory = "workspace_directory"
        case pathStyle = "path_style"
        case status = "status"
        case capabilities = "capabilities"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.id = try fields.decode(String.self, forKey: .id)
        self.kind = try fields.decode(ExecutorKind.self, forKey: .kind)
        self.description = try fields.decodeIfPresent(String.self, forKey: .description)
        self.workspaceDirectory = try fields.decodeIfPresent(String.self, forKey: .workspaceDirectory)
        self.pathStyle = try fields.decode(PathStyle.self, forKey: .pathStyle)
        self.status = try fields.decodeIfPresent(EnvdStatus.self, forKey: .status)
        self.capabilities = try fields.decodeIfPresent([ExecutorCapability].self, forKey: .capabilities)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.id, forKey: .id)
        try fields.encode(self.kind, forKey: .kind)
        try fields.encodeIfPresent(self.description, forKey: .description)
        try fields.encodeIfPresent(self.workspaceDirectory, forKey: .workspaceDirectory)
        try fields.encode(self.pathStyle, forKey: .pathStyle)
        try fields.encodeIfPresent(self.status, forKey: .status)
        try fields.encode(self.capabilities, forKey: .capabilities)
    }
}

public struct ListAgentsParam: Codable, Sendable {
    public var sessionID: SessionID?
    public var statuses: [SessionState]?
    public var cwd: String?
    public var sinceHours: Int?
    public var labels: [String: String]?
    public var all: Bool?
    public var limit: Int?

    public init(sessionID: SessionID? = nil, statuses: [SessionState]? = nil, cwd: String? = nil, sinceHours: Int? = nil, labels: [String: String]? = nil, all: Bool? = nil, limit: Int? = nil) {
        self.sessionID = sessionID
        self.statuses = statuses
        self.cwd = cwd
        self.sinceHours = sinceHours
        self.labels = labels
        self.all = all
        self.limit = limit
    }

    private enum CodingKeys: String, CodingKey {
        case sessionID = "session_id"
        case statuses = "statuses"
        case cwd = "cwd"
        case sinceHours = "since_hours"
        case labels = "labels"
        case all = "all"
        case limit = "limit"
    }
}

public struct MCPServerInfo: Codable, Sendable {
    public var executorID: String
    public var serverID: String
    public var state: ConnectionState
    public var required: Bool
    public var tools: [ConnectionTool]?
    public var error: String?
    public var pluginName: String?

    public init(executorID: String, serverID: String, state: ConnectionState, required: Bool, tools: [ConnectionTool]? = nil, error: String? = nil, pluginName: String? = nil) {
        self.executorID = executorID
        self.serverID = serverID
        self.state = state
        self.required = required
        self.tools = tools
        self.error = error
        self.pluginName = pluginName
    }

    private enum CodingKeys: String, CodingKey {
        case executorID = "executor_id"
        case serverID = "server_id"
        case state = "state"
        case required = "required"
        case tools = "tools"
        case error = "error"
        case pluginName = "plugin_name"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.executorID = try fields.decode(String.self, forKey: .executorID)
        self.serverID = try fields.decode(String.self, forKey: .serverID)
        self.state = try fields.decode(ConnectionState.self, forKey: .state)
        self.required = try fields.decode(Bool.self, forKey: .required)
        self.tools = try fields.decodeIfPresent([ConnectionTool].self, forKey: .tools)
        self.error = try fields.decodeIfPresent(String.self, forKey: .error)
        self.pluginName = try fields.decodeIfPresent(String.self, forKey: .pluginName)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.executorID, forKey: .executorID)
        try fields.encode(self.serverID, forKey: .serverID)
        try fields.encode(self.state, forKey: .state)
        try fields.encode(self.required, forKey: .required)
        try fields.encode(self.tools, forKey: .tools)
        try fields.encodeIfPresent(self.error, forKey: .error)
        try fields.encodeIfPresent(self.pluginName, forKey: .pluginName)
    }
}

public struct SessionDetails: Codable, Sendable {
    public var mcpServers: [String]?
    public var capabilities: ExternalCapabilities?
    public var conversationID: ConversationID
    public var title: String
    public var session: Session
    public var model: ModelDefinition?
    public var compactModel: ModelDefinition?
    public var executors: [ExecutorDetails]?
    public var skills: [String]?
    public var tools: [ToolDefinition]?

    public init(mcpServers: [String]? = nil, capabilities: ExternalCapabilities? = nil, conversationID: ConversationID, title: String, session: Session, model: ModelDefinition? = nil, compactModel: ModelDefinition? = nil, executors: [ExecutorDetails]? = nil, skills: [String]? = nil, tools: [ToolDefinition]? = nil) {
        self.mcpServers = mcpServers
        self.capabilities = capabilities
        self.conversationID = conversationID
        self.title = title
        self.session = session
        self.model = model
        self.compactModel = compactModel
        self.executors = executors
        self.skills = skills
        self.tools = tools
    }

    private enum CodingKeys: String, CodingKey {
        case mcpServers = "mcp_servers"
        case capabilities = "capabilities"
        case conversationID = "conversation_id"
        case title = "title"
        case session = "session"
        case model = "model"
        case compactModel = "compact_model"
        case executors = "executors"
        case skills = "skills"
        case tools = "tools"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.mcpServers = try fields.decodeIfPresent([String].self, forKey: .mcpServers)
        self.capabilities = try fields.decodeIfPresent(ExternalCapabilities.self, forKey: .capabilities)
        self.conversationID = try fields.decode(ConversationID.self, forKey: .conversationID)
        self.title = try fields.decode(String.self, forKey: .title)
        self.session = try fields.decode(Session.self, forKey: .session)
        self.model = try fields.decodeIfPresent(ModelDefinition.self, forKey: .model)
        self.compactModel = try fields.decodeIfPresent(ModelDefinition.self, forKey: .compactModel)
        self.executors = try fields.decodeIfPresent([ExecutorDetails].self, forKey: .executors)
        self.skills = try fields.decodeIfPresent([String].self, forKey: .skills)
        self.tools = try fields.decodeIfPresent([ToolDefinition].self, forKey: .tools)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encodeIfPresent(self.mcpServers, forKey: .mcpServers)
        try fields.encodeIfPresent(self.capabilities, forKey: .capabilities)
        try fields.encode(self.conversationID, forKey: .conversationID)
        try fields.encode(self.title, forKey: .title)
        try fields.encode(self.session, forKey: .session)
        try fields.encode(self.model, forKey: .model)
        try fields.encode(self.compactModel, forKey: .compactModel)
        try fields.encode(self.executors, forKey: .executors)
        try fields.encode(self.skills, forKey: .skills)
        try fields.encode(self.tools, forKey: .tools)
    }
}

public struct SpawnAgentResult: Codable, Sendable {
    public var inputItemID: ItemID
    public var sessionID: SessionID
    public var taskName: String
    public var status: String

    public init(inputItemID: ItemID, sessionID: SessionID, taskName: String, status: String) {
        self.inputItemID = inputItemID
        self.sessionID = sessionID
        self.taskName = taskName
        self.status = status
    }

    private enum CodingKeys: String, CodingKey {
        case inputItemID = "input_item_id"
        case sessionID = "session_id"
        case taskName = "task_name"
        case status = "status"
    }
}

public struct WaitAgentMessage: Codable, Sendable {
    public var from: SessionID
    public var taskName: String?
    public var status: TurnStatus?
    public var text: String

    public init(from: SessionID, taskName: String? = nil, status: TurnStatus? = nil, text: String) {
        self.from = from
        self.taskName = taskName
        self.status = status
        self.text = text
    }

    private enum CodingKeys: String, CodingKey {
        case from = "from"
        case taskName = "task_name"
        case status = "status"
        case text = "text"
    }
}

public struct WaitAgentResult: Codable, Sendable {
    public var detachedSessionID: SessionID?
    public var text: String?
    public var detachedConversationID: ConversationID?
    public var hint: String?
    public var reason: String
    public var from: [SessionID]?
    public var messages: [WaitAgentMessage]?

    public init(detachedSessionID: SessionID? = nil, text: String? = nil, detachedConversationID: ConversationID? = nil, hint: String? = nil, reason: String, from: [SessionID]? = nil, messages: [WaitAgentMessage]? = nil) {
        self.detachedSessionID = detachedSessionID
        self.text = text
        self.detachedConversationID = detachedConversationID
        self.hint = hint
        self.reason = reason
        self.from = from
        self.messages = messages
    }

    private enum CodingKeys: String, CodingKey {
        case detachedSessionID = "detached_session_id"
        case text = "text"
        case detachedConversationID = "detached_conversation_id"
        case hint = "hint"
        case reason = "reason"
        case from = "from"
        case messages = "messages"
    }
}

public struct WorkspaceDirectories: Codable, Sendable {
    public var directory: String
    public var directories: [String]?

    public init(directory: String, directories: [String]? = nil) {
        self.directory = directory
        self.directories = directories
    }

    private enum CodingKeys: String, CodingKey {
        case directory = "directory"
        case directories = "directories"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.directory = try fields.decode(String.self, forKey: .directory)
        self.directories = try fields.decodeIfPresent([String].self, forKey: .directories)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.directory, forKey: .directory)
        try fields.encode(self.directories, forKey: .directories)
    }
}

public struct ConversationListEntry: Codable, Sendable {
    public var conversation: Conversation
    public var rootSession: Session

    public init(conversation: Conversation, rootSession: Session) {
        self.conversation = conversation
        self.rootSession = rootSession
    }

    private enum CodingKeys: String, CodingKey {
        case conversation = "conversation"
        case rootSession = "root_session"
    }
}

public struct RecordCursorConversationID: Codable, Sendable {
    public var id: ConversationID
    public var updatedAt: Int64?

    public init(id: ConversationID, updatedAt: Int64? = nil) {
        self.id = id
        self.updatedAt = updatedAt
    }

    private enum CodingKeys: String, CodingKey {
        case id = "id"
        case updatedAt = "updated_at"
    }
}

public struct RecordCursorSessionID: Codable, Sendable {
    public var id: SessionID
    public var updatedAt: Int64?

    public init(id: SessionID, updatedAt: Int64? = nil) {
        self.id = id
        self.updatedAt = updatedAt
    }

    private enum CodingKeys: String, CodingKey {
        case id = "id"
        case updatedAt = "updated_at"
    }
}

public struct RecordCursorString: Codable, Sendable {
    public var id: String
    public var updatedAt: Int64?

    public init(id: String, updatedAt: Int64? = nil) {
        self.id = id
        self.updatedAt = updatedAt
    }

    private enum CodingKeys: String, CodingKey {
        case id = "id"
        case updatedAt = "updated_at"
    }
}

public struct RecordCursorTurnID: Codable, Sendable {
    public var id: TurnID
    public var updatedAt: Int64?

    public init(id: TurnID, updatedAt: Int64? = nil) {
        self.id = id
        self.updatedAt = updatedAt
    }

    private enum CodingKeys: String, CodingKey {
        case id = "id"
        case updatedAt = "updated_at"
    }
}

public struct ACPCommand: Codable, Sendable {
    public var command: String
    public var args: [String]?
    public var env: [String: String]?
    public var paramOverwrite: [String: [String: JSONValue]?]?
    public var ephemeralParamOverwrite: [String: [String: JSONValue]?]?

    public init(command: String, args: [String]? = nil, env: [String: String]? = nil, paramOverwrite: [String: [String: JSONValue]?]? = nil, ephemeralParamOverwrite: [String: [String: JSONValue]?]? = nil) {
        self.command = command
        self.args = args
        self.env = env
        self.paramOverwrite = paramOverwrite
        self.ephemeralParamOverwrite = ephemeralParamOverwrite
    }

    private enum CodingKeys: String, CodingKey {
        case command = "command"
        case args = "args"
        case env = "env"
        case paramOverwrite = "param_overwrite"
        case ephemeralParamOverwrite = "ephemeral_param_overwrite"
    }
}

public struct Address: Codable, Sendable {
    public var kind: IdentityKind
    public var id: String

    public init(kind: IdentityKind, id: String) {
        self.kind = kind
        self.id = id
    }

    private enum CodingKeys: String, CodingKey {
        case kind = "kind"
        case id = "id"
    }
}

public struct AgentChange: Codable, Sendable {
    public var previousAgent: String
    public var agent: String
    public var handoffSummary: String?

    public init(previousAgent: String, agent: String, handoffSummary: String? = nil) {
        self.previousAgent = previousAgent
        self.agent = agent
        self.handoffSummary = handoffSummary
    }

    private enum CodingKeys: String, CodingKey {
        case previousAgent = "previous_agent"
        case agent = "agent"
        case handoffSummary = "handoff_summary"
    }
}

public struct AgentConfig: Codable, Sendable {
    public var name: String
    public var type: AgentType?
    public var description: String?
    public var instructions: String?
    public var rootInstructions: String?
    public var model: AgentModelConfig?
    public var compactModel: AgentModelConfig?
    public var tools: [String]?
    public var skills: [String]?
    public var mcpServers: OptionalStringList?
    public var codeMode: Bool?
    public var maxSteps: Int?
    public var acp: ACPCommand?

    public init(name: String, type: AgentType? = nil, description: String? = nil, instructions: String? = nil, rootInstructions: String? = nil, model: AgentModelConfig? = nil, compactModel: AgentModelConfig? = nil, tools: [String]? = nil, skills: [String]? = nil, mcpServers: OptionalStringList? = nil, codeMode: Bool? = nil, maxSteps: Int? = nil, acp: ACPCommand? = nil) {
        self.name = name
        self.type = type
        self.description = description
        self.instructions = instructions
        self.rootInstructions = rootInstructions
        self.model = model
        self.compactModel = compactModel
        self.tools = tools
        self.skills = skills
        self.mcpServers = mcpServers
        self.codeMode = codeMode
        self.maxSteps = maxSteps
        self.acp = acp
    }

    private enum CodingKeys: String, CodingKey {
        case name = "name"
        case type = "type"
        case description = "description"
        case instructions = "instructions"
        case rootInstructions = "root_instructions"
        case model = "model"
        case compactModel = "compact_model"
        case tools = "tools"
        case skills = "skills"
        case mcpServers = "mcp_servers"
        case codeMode = "code_mode"
        case maxSteps = "max_steps"
        case acp = "acp"
    }
}

public struct AgentHandoff: Codable, Sendable {
    public var changeID: ItemID?
    public var previousAgent: String
    public var previousModel: ModelSelection?
    public var previousExternal: ExternalSession?

    public init(changeID: ItemID? = nil, previousAgent: String, previousModel: ModelSelection? = nil, previousExternal: ExternalSession? = nil) {
        self.changeID = changeID
        self.previousAgent = previousAgent
        self.previousModel = previousModel
        self.previousExternal = previousExternal
    }

    private enum CodingKeys: String, CodingKey {
        case changeID = "change_id"
        case previousAgent = "previous_agent"
        case previousModel = "previous_model"
        case previousExternal = "previous_external"
    }
}

public struct AgentModelConfig: Codable, Sendable {
    public var provider: String
    public var model: String?

    public init(provider: String, model: String? = nil) {
        self.provider = provider
        self.model = model
    }

    private enum CodingKeys: String, CodingKey {
        case provider = "provider"
        case model = "model"
    }
}

public enum AgentRelation: RawRepresentable, Codable, Sendable, Equatable {
    case ancestor
    case child
    case sibling
    case unknownValue(String)

    public init(rawValue: String) {
        switch rawValue {
        case "ancestor": self = .ancestor
        case "child": self = .child
        case "sibling": self = .sibling
        default: self = .unknownValue(rawValue)
        }
    }

    public var rawValue: String {
        switch self {
        case .ancestor: "ancestor"
        case .child: "child"
        case .sibling: "sibling"
        case .unknownValue(let value): value
        }
    }

    public init(from decoder: Decoder) throws {
        self.init(rawValue: try decoder.singleValueContainer().decode(String.self))
    }

    public func encode(to encoder: Encoder) throws {
        var value = encoder.singleValueContainer()
        try value.encode(rawValue)
    }
}

public struct AgentSender: Codable, Sendable {
    public var detachedConversationID: ConversationID?
    public var detachedSessionID: SessionID?
    public var taskName: String?
    public var relation: AgentRelation

    public init(detachedConversationID: ConversationID? = nil, detachedSessionID: SessionID? = nil, taskName: String? = nil, relation: AgentRelation) {
        self.detachedConversationID = detachedConversationID
        self.detachedSessionID = detachedSessionID
        self.taskName = taskName
        self.relation = relation
    }

    private enum CodingKeys: String, CodingKey {
        case detachedConversationID = "detached_conversation_id"
        case detachedSessionID = "detached_session_id"
        case taskName = "task_name"
        case relation = "relation"
    }
}

public enum AgentType: RawRepresentable, Codable, Sendable, Equatable {
    case acp
    case native
    case unknownValue(String)

    public init(rawValue: String) {
        switch rawValue {
        case "acp": self = .acp
        case "native": self = .native
        default: self = .unknownValue(rawValue)
        }
    }

    public var rawValue: String {
        switch self {
        case .acp: "acp"
        case .native: "native"
        case .unknownValue(let value): value
        }
    }

    public init(from decoder: Decoder) throws {
        self.init(rawValue: try decoder.singleValueContainer().decode(String.self))
    }

    public func encode(to encoder: Encoder) throws {
        var value = encoder.singleValueContainer()
        try value.encode(rawValue)
    }
}

public struct AgentsInstruction: Codable, Sendable {
    public var executor: String
    public var path: String
    public var text: String
    public var isGlobal: Bool?

    public init(executor: String, path: String, text: String, isGlobal: Bool? = nil) {
        self.executor = executor
        self.path = path
        self.text = text
        self.isGlobal = isGlobal
    }

    private enum CodingKeys: String, CodingKey {
        case executor = "executor"
        case path = "path"
        case text = "text"
        case isGlobal = "is_global"
    }
}

public struct BrowserElementLocation: Codable, Sendable {
    public var executorID: String
    public var sessionName: String
    public var selector: String
    public var component: String?

    public init(executorID: String, sessionName: String, selector: String, component: String? = nil) {
        self.executorID = executorID
        self.sessionName = sessionName
        self.selector = selector
        self.component = component
    }

    private enum CodingKeys: String, CodingKey {
        case executorID = "executor_id"
        case sessionName = "session_name"
        case selector = "selector"
        case component = "component"
    }
}

public struct CatalogProvider: Codable, Sendable {
    public var id: String
    public var name: String
    public var `protocol`: String
    public var baseURL: String
    public var modelCount: Int

    public init(id: String, name: String, `protocol`: String, baseURL: String, modelCount: Int) {
        self.id = id
        self.name = name
        self.`protocol` = `protocol`
        self.baseURL = baseURL
        self.modelCount = modelCount
    }

    private enum CodingKeys: String, CodingKey {
        case id = "id"
        case name = "name"
        case `protocol` = "protocol"
        case baseURL = "base_url"
        case modelCount = "model_count"
    }
}

public struct ClientInstruction: Codable, Sendable {
    public var text: String

    public init(text: String) {
        self.text = text
    }

    private enum CodingKeys: String, CodingKey {
        case text = "text"
    }
}

public enum Content: Codable, Sendable {
    case file(FileRef?)
    case image(ImageContent?)
    case reference(ReferenceContent?)
    case text(TextContent?)
    case unknown(kind: String, fields: [String: JSONValue])

    public var kind: ContentKind {
        switch self {
        case .file: .file
        case .image: .image
        case .reference: .reference
        case .text: .text
        case .unknown(let kind, _): .unknownValue(kind)
        }
    }

    private enum CodingKeys: String, CodingKey {
        case kind = "kind"
        case file = "file"
        case image = "image"
        case reference = "reference"
        case text = "text"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        switch try fields.decode(ContentKind.self, forKey: .kind) {
        case .file: self = .file(try fields.decodeIfPresent(FileRef.self, forKey: .file))
        case .image: self = .image(try fields.decodeIfPresent(ImageContent.self, forKey: .image))
        case .reference: self = .reference(try fields.decodeIfPresent(ReferenceContent.self, forKey: .reference))
        case .text: self = .text(try fields.decodeIfPresent(TextContent.self, forKey: .text))
        case .unknownValue(let kind):
            var original = try [String: JSONValue](from: decoder)
            original.removeValue(forKey: "kind")
            self = .unknown(kind: kind, fields: original)
        }
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        switch self {
        case .file(let payload):
            try fields.encodeIfPresent(payload, forKey: .file)
        case .image(let payload):
            try fields.encodeIfPresent(payload, forKey: .image)
        case .reference(let payload):
            try fields.encodeIfPresent(payload, forKey: .reference)
        case .text(let payload):
            try fields.encodeIfPresent(payload, forKey: .text)
        case .unknown(_, let original): try original.encode(to: encoder)
        }
        try fields.encode(kind, forKey: .kind)
    }
}

public enum ContentKind: RawRepresentable, Codable, Sendable, Equatable {
    case file
    case image
    case reference
    case text
    case unknownValue(String)

    public init(rawValue: String) {
        switch rawValue {
        case "file": self = .file
        case "image": self = .image
        case "reference": self = .reference
        case "text": self = .text
        default: self = .unknownValue(rawValue)
        }
    }

    public var rawValue: String {
        switch self {
        case .file: "file"
        case .image: "image"
        case .reference: "reference"
        case .text: "text"
        case .unknownValue(let value): value
        }
    }

    public init(from decoder: Decoder) throws {
        self.init(rawValue: try decoder.singleValueContainer().decode(String.self))
    }

    public func encode(to encoder: Encoder) throws {
        var value = encoder.singleValueContainer()
        try value.encode(rawValue)
    }
}

public struct ContextSummary: Codable, Sendable {
    public var text: String
    public var coveredThroughItemID: ItemID

    public init(text: String, coveredThroughItemID: ItemID) {
        self.text = text
        self.coveredThroughItemID = coveredThroughItemID
    }

    private enum CodingKeys: String, CodingKey {
        case text = "text"
        case coveredThroughItemID = "covered_through_item_id"
    }
}

public struct Conversation: Codable, Sendable {
    public var id: ConversationID
    public var executorSettings: ExecutorSettings
    public var updatedAt: Int64?
    public var title: String?
    public var rootSessionID: SessionID
    public var messageCount: Int?
    public var forkedFromID: ConversationID?
    public var archivedAt: Int64?
    public var source: ConversationSource?

    public init(id: ConversationID, executorSettings: ExecutorSettings, updatedAt: Int64? = nil, title: String? = nil, rootSessionID: SessionID, messageCount: Int? = nil, forkedFromID: ConversationID? = nil, archivedAt: Int64? = nil, source: ConversationSource? = nil) {
        self.id = id
        self.executorSettings = executorSettings
        self.updatedAt = updatedAt
        self.title = title
        self.rootSessionID = rootSessionID
        self.messageCount = messageCount
        self.forkedFromID = forkedFromID
        self.archivedAt = archivedAt
        self.source = source
    }

    private enum CodingKeys: String, CodingKey {
        case id = "id"
        case executorSettings = "executor_settings"
        case updatedAt = "updated_at"
        case title = "title"
        case rootSessionID = "root_session_id"
        case messageCount = "message_count"
        case forkedFromID = "forked_from_id"
        case archivedAt = "archived_at"
        case source = "source"
    }
}

public typealias ConversationID = String

public enum ConversationSource: RawRepresentable, Codable, Sendable, Equatable {
    case local
    case world
    case unknownValue(String)

    public init(rawValue: String) {
        switch rawValue {
        case "local": self = .local
        case "world": self = .world
        default: self = .unknownValue(rawValue)
        }
    }

    public var rawValue: String {
        switch self {
        case .local: "local"
        case .world: "world"
        case .unknownValue(let value): value
        }
    }

    public init(from decoder: Decoder) throws {
        self.init(rawValue: try decoder.singleValueContainer().decode(String.self))
    }

    public func encode(to encoder: Encoder) throws {
        var value = encoder.singleValueContainer()
        try value.encode(rawValue)
    }
}

public struct DesktopConfig: Codable, Sendable {
    public var vncAddress: String
    public var vncPassword: String?

    public init(vncAddress: String, vncPassword: String? = nil) {
        self.vncAddress = vncAddress
        self.vncPassword = vncPassword
    }

    private enum CodingKeys: String, CodingKey {
        case vncAddress = "vnc_address"
        case vncPassword = "vnc_password"
    }
}

public enum EnvdEnvironment: RawRepresentable, Codable, Sendable, Equatable {
    case docker
    case go
    case linux
    case mac
    case openvaala
    case windows
    case unknownValue(String)

    public init(rawValue: String) {
        switch rawValue {
        case "docker": self = .docker
        case "go": self = .go
        case "linux": self = .linux
        case "mac": self = .mac
        case "openvaala": self = .openvaala
        case "windows": self = .windows
        default: self = .unknownValue(rawValue)
        }
    }

    public var rawValue: String {
        switch self {
        case .docker: "docker"
        case .go: "go"
        case .linux: "linux"
        case .mac: "mac"
        case .openvaala: "openvaala"
        case .windows: "windows"
        case .unknownValue(let value): value
        }
    }

    public init(from decoder: Decoder) throws {
        self.init(rawValue: try decoder.singleValueContainer().decode(String.self))
    }

    public func encode(to encoder: Encoder) throws {
        var value = encoder.singleValueContainer()
        try value.encode(rawValue)
    }
}

public struct EnvdExecutorConfig: Codable, Sendable {
    public var shell: String?
    public var offlineKeep: String?
    public var offlineWait: String?
    public var machine: EnvdMachineInfo?

    public init(shell: String? = nil, offlineKeep: String? = nil, offlineWait: String? = nil, machine: EnvdMachineInfo? = nil) {
        self.shell = shell
        self.offlineKeep = offlineKeep
        self.offlineWait = offlineWait
        self.machine = machine
    }

    private enum CodingKeys: String, CodingKey {
        case shell = "shell"
        case offlineKeep = "offline_keep"
        case offlineWait = "offline_wait"
        case machine = "machine"
    }
}

public struct EnvdMachineInfo: Codable, Sendable {
    public var pathStyle: PathStyle
    public var homeDirectory: String
    public var shells: [String]?

    public init(pathStyle: PathStyle, homeDirectory: String, shells: [String]? = nil) {
        self.pathStyle = pathStyle
        self.homeDirectory = homeDirectory
        self.shells = shells
    }

    private enum CodingKeys: String, CodingKey {
        case pathStyle = "path_style"
        case homeDirectory = "home_directory"
        case shells = "shells"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.pathStyle = try fields.decode(PathStyle.self, forKey: .pathStyle)
        self.homeDirectory = try fields.decode(String.self, forKey: .homeDirectory)
        self.shells = try fields.decodeIfPresent([String].self, forKey: .shells)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.pathStyle, forKey: .pathStyle)
        try fields.encode(self.homeDirectory, forKey: .homeDirectory)
        try fields.encode(self.shells, forKey: .shells)
    }
}

public enum EnvdStatus: RawRepresentable, Codable, Sendable, Equatable {
    case neverConnected
    case offline
    case online
    case unknownValue(String)

    public init(rawValue: String) {
        switch rawValue {
        case "never_connected": self = .neverConnected
        case "offline": self = .offline
        case "online": self = .online
        default: self = .unknownValue(rawValue)
        }
    }

    public var rawValue: String {
        switch self {
        case .neverConnected: "never_connected"
        case .offline: "offline"
        case .online: "online"
        case .unknownValue(let value): value
        }
    }

    public init(from decoder: Decoder) throws {
        self.init(rawValue: try decoder.singleValueContainer().decode(String.self))
    }

    public func encode(to encoder: Encoder) throws {
        var value = encoder.singleValueContainer()
        try value.encode(rawValue)
    }
}

public enum ExecutorCapability: RawRepresentable, Codable, Sendable, Equatable {
    case browser
    case command
    case desktop
    case file
    case terminal
    case unknownValue(String)

    public init(rawValue: String) {
        switch rawValue {
        case "browser": self = .browser
        case "command": self = .command
        case "desktop": self = .desktop
        case "file": self = .file
        case "terminal": self = .terminal
        default: self = .unknownValue(rawValue)
        }
    }

    public var rawValue: String {
        switch self {
        case .browser: "browser"
        case .command: "command"
        case .desktop: "desktop"
        case .file: "file"
        case .terminal: "terminal"
        case .unknownValue(let value): value
        }
    }

    public init(from decoder: Decoder) throws {
        self.init(rawValue: try decoder.singleValueContainer().decode(String.self))
    }

    public func encode(to encoder: Encoder) throws {
        var value = encoder.singleValueContainer()
        try value.encode(rawValue)
    }
}

public struct ExecutorConfig: Codable, Sendable {
    public var id: String
    public var kind: ExecutorKind
    public var description: String?
    public var workspaceDirectory: String?
    public var ssh: SSHExecutorConfig?
    public var desktop: DesktopConfig?
    public var capabilities: [ExecutorCapability]?
    public var envd: EnvdExecutorConfig?

    public init(id: String, kind: ExecutorKind, description: String? = nil, workspaceDirectory: String? = nil, ssh: SSHExecutorConfig? = nil, desktop: DesktopConfig? = nil, capabilities: [ExecutorCapability]? = nil, envd: EnvdExecutorConfig? = nil) {
        self.id = id
        self.kind = kind
        self.description = description
        self.workspaceDirectory = workspaceDirectory
        self.ssh = ssh
        self.desktop = desktop
        self.capabilities = capabilities
        self.envd = envd
    }

    private enum CodingKeys: String, CodingKey {
        case id = "id"
        case kind = "kind"
        case description = "description"
        case workspaceDirectory = "workspace_directory"
        case ssh = "ssh"
        case desktop = "desktop"
        case capabilities = "capabilities"
        case envd = "envd"
    }
}

public struct ExecutorConnectOption: Codable, Sendable {
    public var environment: EnvdEnvironment
    public var installCommand: String?
    public var connectCommand: String
    public var autoStartConnectCommand: String?

    public init(environment: EnvdEnvironment, installCommand: String? = nil, connectCommand: String, autoStartConnectCommand: String? = nil) {
        self.environment = environment
        self.installCommand = installCommand
        self.connectCommand = connectCommand
        self.autoStartConnectCommand = autoStartConnectCommand
    }

    private enum CodingKeys: String, CodingKey {
        case environment = "environment"
        case installCommand = "install_command"
        case connectCommand = "connect_command"
        case autoStartConnectCommand = "auto_start_connect_command"
    }
}

public enum ExecutorKind: RawRepresentable, Codable, Sendable, Equatable {
    case client
    case envd
    case local
    case memory
    case ssh
    case virtual
    case unknownValue(String)

    public init(rawValue: String) {
        switch rawValue {
        case "client": self = .client
        case "envd": self = .envd
        case "local": self = .local
        case "memory": self = .memory
        case "ssh": self = .ssh
        case "virtual": self = .virtual
        default: self = .unknownValue(rawValue)
        }
    }

    public var rawValue: String {
        switch self {
        case .client: "client"
        case .envd: "envd"
        case .local: "local"
        case .memory: "memory"
        case .ssh: "ssh"
        case .virtual: "virtual"
        case .unknownValue(let value): value
        }
    }

    public init(from decoder: Decoder) throws {
        self.init(rawValue: try decoder.singleValueContainer().decode(String.self))
    }

    public func encode(to encoder: Encoder) throws {
        var value = encoder.singleValueContainer()
        try value.encode(rawValue)
    }
}

public struct ExecutorSettings: Codable, Sendable {
    public var defaultExecutorID: String?
    public var executorIDs: [String]?
    public var workspaceDirectories: [String: String]?

    public init(defaultExecutorID: String? = nil, executorIDs: [String]? = nil, workspaceDirectories: [String: String]? = nil) {
        self.defaultExecutorID = defaultExecutorID
        self.executorIDs = executorIDs
        self.workspaceDirectories = workspaceDirectories
    }

    private enum CodingKeys: String, CodingKey {
        case defaultExecutorID = "default_executor_id"
        case executorIDs = "executor_ids"
        case workspaceDirectories = "workspace_directories"
    }
}

public struct ExecutorsChange: Codable, Sendable {
    public var previousExecutors: [TurnExecutor]?
    public var executors: [TurnExecutor]?

    public init(previousExecutors: [TurnExecutor]? = nil, executors: [TurnExecutor]? = nil) {
        self.previousExecutors = previousExecutors
        self.executors = executors
    }

    private enum CodingKeys: String, CodingKey {
        case previousExecutors = "previous_executors"
        case executors = "executors"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.previousExecutors = try fields.decodeIfPresent([TurnExecutor].self, forKey: .previousExecutors)
        self.executors = try fields.decodeIfPresent([TurnExecutor].self, forKey: .executors)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.previousExecutors, forKey: .previousExecutors)
        try fields.encode(self.executors, forKey: .executors)
    }
}

public struct ExternalCapabilities: Codable, Sendable {
    public var supportsSteer: Bool
    public var supportsEphemeralSession: Bool

    public init(supportsSteer: Bool, supportsEphemeralSession: Bool) {
        self.supportsSteer = supportsSteer
        self.supportsEphemeralSession = supportsEphemeralSession
    }

    private enum CodingKeys: String, CodingKey {
        case supportsSteer = "supports_steer"
        case supportsEphemeralSession = "supports_ephemeral_session"
    }
}

public struct ExternalCommand: Codable, Sendable {
    public var name: String
    public var description: String?
    public var inputHint: String?

    public init(name: String, description: String? = nil, inputHint: String? = nil) {
        self.name = name
        self.description = description
        self.inputHint = inputHint
    }

    private enum CodingKeys: String, CodingKey {
        case name = "name"
        case description = "description"
        case inputHint = "input_hint"
    }
}

public struct ExternalOptionChoice: Codable, Sendable {
    public var value: String
    public var label: String
    public var description: String?

    public init(value: String, label: String, description: String? = nil) {
        self.value = value
        self.label = label
        self.description = description
    }

    private enum CodingKeys: String, CodingKey {
        case value = "value"
        case label = "label"
        case description = "description"
    }
}

public struct ExternalOptionGroup: Codable, Sendable {
    public var kind: String
    public var id: String
    public var label: String
    public var currentValue: String
    public var options: [ExternalOptionChoice]?

    public init(kind: String, id: String, label: String, currentValue: String, options: [ExternalOptionChoice]? = nil) {
        self.kind = kind
        self.id = id
        self.label = label
        self.currentValue = currentValue
        self.options = options
    }

    private enum CodingKeys: String, CodingKey {
        case kind = "kind"
        case id = "id"
        case label = "label"
        case currentValue = "current_value"
        case options = "options"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.kind = try fields.decode(String.self, forKey: .kind)
        self.id = try fields.decode(String.self, forKey: .id)
        self.label = try fields.decode(String.self, forKey: .label)
        self.currentValue = try fields.decode(String.self, forKey: .currentValue)
        self.options = try fields.decodeIfPresent([ExternalOptionChoice].self, forKey: .options)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.kind, forKey: .kind)
        try fields.encode(self.id, forKey: .id)
        try fields.encode(self.label, forKey: .label)
        try fields.encode(self.currentValue, forKey: .currentValue)
        try fields.encode(self.options, forKey: .options)
    }
}

public struct ExternalOptionSelection: Codable, Sendable {
    public var kind: String
    public var id: String?
    public var value: String

    public init(kind: String, id: String? = nil, value: String) {
        self.kind = kind
        self.id = id
        self.value = value
    }

    private enum CodingKeys: String, CodingKey {
        case kind = "kind"
        case id = "id"
        case value = "value"
    }
}

public struct ExternalOptions: Codable, Sendable {
    public var mode: ExternalOptionGroup?
    public var model: ExternalOptionGroup?
    public var thought: ExternalOptionGroup?
    public var others: [ExternalOptionGroup]?

    public init(mode: ExternalOptionGroup? = nil, model: ExternalOptionGroup? = nil, thought: ExternalOptionGroup? = nil, others: [ExternalOptionGroup]? = nil) {
        self.mode = mode
        self.model = model
        self.thought = thought
        self.others = others
    }

    private enum CodingKeys: String, CodingKey {
        case mode = "mode"
        case model = "model"
        case thought = "thought"
        case others = "others"
    }
}

public struct ExternalSession: Codable, Sendable {
    public var agentType: AgentType
    public var executorID: String?
    public var sessionID: String?
    public var cwd: String?
    public var metadata: [String: JSONValue]?
    public var optionSelections: [ExternalOptionSelection]?

    public init(agentType: AgentType, executorID: String? = nil, sessionID: String? = nil, cwd: String? = nil, metadata: [String: JSONValue]? = nil, optionSelections: [ExternalOptionSelection]? = nil) {
        self.agentType = agentType
        self.executorID = executorID
        self.sessionID = sessionID
        self.cwd = cwd
        self.metadata = metadata
        self.optionSelections = optionSelections
    }

    private enum CodingKeys: String, CodingKey {
        case agentType = "agent_type"
        case executorID = "executor_id"
        case sessionID = "session_id"
        case cwd = "cwd"
        case metadata = "metadata"
        case optionSelections = "option_selections"
    }
}

public struct FileLocation: Codable, Sendable {
    public var conversationID: ConversationID
    public var sessionID: SessionID
    public var executorID: String?
    public var path: String

    public init(conversationID: ConversationID, sessionID: SessionID, executorID: String? = nil, path: String) {
        self.conversationID = conversationID
        self.sessionID = sessionID
        self.executorID = executorID
        self.path = path
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case sessionID = "session_id"
        case executorID = "executor_id"
        case path = "path"
    }
}

public struct FileRef: Codable, Sendable {
    public var name: String
    public var mime: String
    public var size: Int64
    public var path: String

    public init(name: String, mime: String, size: Int64, path: String) {
        self.name = name
        self.mime = mime
        self.size = size
        self.path = path
    }

    private enum CodingKeys: String, CodingKey {
        case name = "name"
        case mime = "mime"
        case size = "size"
        case path = "path"
    }
}

public enum HarnessToolProfile: RawRepresentable, Codable, Sendable, Equatable {
    case codex
    case `default`
    case unknownValue(String)

    public init(rawValue: String) {
        switch rawValue {
        case "codex": self = .codex
        case "default": self = .`default`
        default: self = .unknownValue(rawValue)
        }
    }

    public var rawValue: String {
        switch self {
        case .codex: "codex"
        case .`default`: "default"
        case .unknownValue(let value): value
        }
    }

    public init(from decoder: Decoder) throws {
        self.init(rawValue: try decoder.singleValueContainer().decode(String.self))
    }

    public func encode(to encoder: Encoder) throws {
        var value = encoder.singleValueContainer()
        try value.encode(rawValue)
    }
}

public enum HookEventName: RawRepresentable, Codable, Sendable, Equatable {
    case postToolUse
    case preToolUse
    case sessionStart
    case stop
    case subagentStart
    case subagentStop
    case userPromptSubmit
    case unknownValue(String)

    public init(rawValue: String) {
        switch rawValue {
        case "PostToolUse": self = .postToolUse
        case "PreToolUse": self = .preToolUse
        case "SessionStart": self = .sessionStart
        case "Stop": self = .stop
        case "SubagentStart": self = .subagentStart
        case "SubagentStop": self = .subagentStop
        case "UserPromptSubmit": self = .userPromptSubmit
        default: self = .unknownValue(rawValue)
        }
    }

    public var rawValue: String {
        switch self {
        case .postToolUse: "PostToolUse"
        case .preToolUse: "PreToolUse"
        case .sessionStart: "SessionStart"
        case .stop: "Stop"
        case .subagentStart: "SubagentStart"
        case .subagentStop: "SubagentStop"
        case .userPromptSubmit: "UserPromptSubmit"
        case .unknownValue(let value): value
        }
    }

    public init(from decoder: Decoder) throws {
        self.init(rawValue: try decoder.singleValueContainer().decode(String.self))
    }

    public func encode(to encoder: Encoder) throws {
        var value = encoder.singleValueContainer()
        try value.encode(rawValue)
    }
}

public struct HookRun: Codable, Sendable {
    public var id: HookRunID
    public var event: HookEventName
    public var callID: String?
    public var executorID: String
    public var sourcePath: String
    public var handler: String
    public var displayOrder: Int
    public var status: HookRunStatus
    public var startedAt: Int64
    public var completedAt: Int64?
    public var blockedInputItemID: ItemID?
    public var blockReason: String?
    public var updatedToolArguments: String?
    public var additionalContext: String?
    public var stopReason: String?
    public var systemMessage: String?
    public var errorMessage: String?

    public init(id: HookRunID, event: HookEventName, callID: String? = nil, executorID: String, sourcePath: String, handler: String, displayOrder: Int, status: HookRunStatus, startedAt: Int64, completedAt: Int64? = nil, blockedInputItemID: ItemID? = nil, blockReason: String? = nil, updatedToolArguments: String? = nil, additionalContext: String? = nil, stopReason: String? = nil, systemMessage: String? = nil, errorMessage: String? = nil) {
        self.id = id
        self.event = event
        self.callID = callID
        self.executorID = executorID
        self.sourcePath = sourcePath
        self.handler = handler
        self.displayOrder = displayOrder
        self.status = status
        self.startedAt = startedAt
        self.completedAt = completedAt
        self.blockedInputItemID = blockedInputItemID
        self.blockReason = blockReason
        self.updatedToolArguments = updatedToolArguments
        self.additionalContext = additionalContext
        self.stopReason = stopReason
        self.systemMessage = systemMessage
        self.errorMessage = errorMessage
    }

    private enum CodingKeys: String, CodingKey {
        case id = "id"
        case event = "event"
        case callID = "call_id"
        case executorID = "executor_id"
        case sourcePath = "source_path"
        case handler = "handler"
        case displayOrder = "display_order"
        case status = "status"
        case startedAt = "started_at"
        case completedAt = "completed_at"
        case blockedInputItemID = "blocked_input_item_id"
        case blockReason = "block_reason"
        case updatedToolArguments = "updated_tool_arguments"
        case additionalContext = "additional_context"
        case stopReason = "stop_reason"
        case systemMessage = "system_message"
        case errorMessage = "error_message"
    }
}

public typealias HookRunID = String

public enum HookRunStatus: RawRepresentable, Codable, Sendable, Equatable {
    case blocked
    case completed
    case failed
    case running
    case stopped
    case unknownValue(String)

    public init(rawValue: String) {
        switch rawValue {
        case "blocked": self = .blocked
        case "completed": self = .completed
        case "failed": self = .failed
        case "running": self = .running
        case "stopped": self = .stopped
        default: self = .unknownValue(rawValue)
        }
    }

    public var rawValue: String {
        switch self {
        case .blocked: "blocked"
        case .completed: "completed"
        case .failed: "failed"
        case .running: "running"
        case .stopped: "stopped"
        case .unknownValue(let value): value
        }
    }

    public init(from decoder: Decoder) throws {
        self.init(rawValue: try decoder.singleValueContainer().decode(String.self))
    }

    public func encode(to encoder: Encoder) throws {
        var value = encoder.singleValueContainer()
        try value.encode(rawValue)
    }
}

public enum IdentityKind: RawRepresentable, Codable, Sendable, Equatable {
    case agent
    case user
    case unknownValue(String)

    public init(rawValue: String) {
        switch rawValue {
        case "agent": self = .agent
        case "user": self = .user
        default: self = .unknownValue(rawValue)
        }
    }

    public var rawValue: String {
        switch self {
        case .agent: "agent"
        case .user: "user"
        case .unknownValue(let value): value
        }
    }

    public init(from decoder: Decoder) throws {
        self.init(rawValue: try decoder.singleValueContainer().decode(String.self))
    }

    public func encode(to encoder: Encoder) throws {
        var value = encoder.singleValueContainer()
        try value.encode(rawValue)
    }
}

public struct ImageContent: Codable, Sendable {
    public var dataURL: String
    public var alt: String?

    public init(dataURL: String, alt: String? = nil) {
        self.dataURL = dataURL
        self.alt = alt
    }

    private enum CodingKeys: String, CodingKey {
        case dataURL = "data_url"
        case alt = "alt"
    }
}

public typealias InputID = String

public enum Item: Codable, Sendable {
    case agentChange(Metadata, AgentChange?)
    case agentsInstruction(Metadata, AgentsInstruction?)
    case clientInstruction(Metadata, ClientInstruction?)
    case contextSummary(Metadata, ContextSummary?)
    case encryptedReasoningRejected(Metadata)
    case executorsChange(Metadata, ExecutorsChange?)
    case hookRun(Metadata, HookRun?)
    case memoryIndex(Metadata, MemoryIndex?)
    case message(Metadata, Message?)
    case modelCallResult(Metadata)
    case modelChange(Metadata, ModelChange?)
    case modelError(Metadata, ModelError?)
    case reasoning(Metadata, Reasoning?)
    case sessionFork(Metadata, SessionFork?)
    case skillInstruction(Metadata, SkillInstruction?)
    case toolCall(Metadata, ToolCall?)
    case toolResult(Metadata, ToolResult?)
    case turnInterrupted(Metadata)
    case unknown(kind: String, fields: [String: JSONValue])

    public var kind: ItemKind {
        switch self {
        case .agentChange: .agentChange
        case .agentsInstruction: .agentsInstruction
        case .clientInstruction: .clientInstruction
        case .contextSummary: .contextSummary
        case .encryptedReasoningRejected: .encryptedReasoningRejected
        case .executorsChange: .executorsChange
        case .hookRun: .hookRun
        case .memoryIndex: .memoryIndex
        case .message: .message
        case .modelCallResult: .modelCallResult
        case .modelChange: .modelChange
        case .modelError: .modelError
        case .reasoning: .reasoning
        case .sessionFork: .sessionFork
        case .skillInstruction: .skillInstruction
        case .toolCall: .toolCall
        case .toolResult: .toolResult
        case .turnInterrupted: .turnInterrupted
        case .unknown(let kind, _): .unknownValue(kind)
        }
    }

    public var metadata: Metadata? {
        switch self {
        case .agentChange(let metadata, _): metadata
        case .agentsInstruction(let metadata, _): metadata
        case .clientInstruction(let metadata, _): metadata
        case .contextSummary(let metadata, _): metadata
        case .encryptedReasoningRejected(let metadata): metadata
        case .executorsChange(let metadata, _): metadata
        case .hookRun(let metadata, _): metadata
        case .memoryIndex(let metadata, _): metadata
        case .message(let metadata, _): metadata
        case .modelCallResult(let metadata): metadata
        case .modelChange(let metadata, _): metadata
        case .modelError(let metadata, _): metadata
        case .reasoning(let metadata, _): metadata
        case .sessionFork(let metadata, _): metadata
        case .skillInstruction(let metadata, _): metadata
        case .toolCall(let metadata, _): metadata
        case .toolResult(let metadata, _): metadata
        case .turnInterrupted(let metadata): metadata
        case .unknown: nil
        }
    }

    public struct Metadata: Codable, Sendable {
        public var id: ItemID
        public var updatedAt: Int64?
        public var turnID: TurnID
        public var modelCallID: ModelCallID?
        public var modelCallResult: ModelCallResult?
        public var modelCallUsage: TurnContextUsage?
        public var handedOffInputItemID: ItemID?
    
    public init(id: ItemID, updatedAt: Int64? = nil, turnID: TurnID, modelCallID: ModelCallID? = nil, modelCallResult: ModelCallResult? = nil, modelCallUsage: TurnContextUsage? = nil, handedOffInputItemID: ItemID? = nil) {
            self.id = id
            self.updatedAt = updatedAt
            self.turnID = turnID
            self.modelCallID = modelCallID
            self.modelCallResult = modelCallResult
            self.modelCallUsage = modelCallUsage
            self.handedOffInputItemID = handedOffInputItemID
        }
    
    private enum CodingKeys: String, CodingKey {
            case id = "id"
            case updatedAt = "updated_at"
            case turnID = "turn_id"
            case modelCallID = "model_call_id"
            case modelCallResult = "model_call_result"
            case modelCallUsage = "model_call_usage"
            case handedOffInputItemID = "handed_off_input_item_id"
        }
    }

    private enum CodingKeys: String, CodingKey {
        case kind = "kind"
        case agentChange = "agent_change"
        case agentsInstruction = "agents_instruction"
        case clientInstruction = "client_instruction"
        case contextSummary = "context_summary"
        case executorsChange = "executors_change"
        case hookRun = "hook_run"
        case memoryIndex = "memory_index"
        case message = "message"
        case modelChange = "model_change"
        case modelError = "model_error"
        case reasoning = "reasoning"
        case sessionFork = "session_fork"
        case skillInstruction = "skill_instruction"
        case toolCall = "tool_call"
        case toolResult = "tool_result"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        switch try fields.decode(ItemKind.self, forKey: .kind) {
        case .agentChange: self = .agentChange(try Metadata(from: decoder), try fields.decodeIfPresent(AgentChange.self, forKey: .agentChange))
        case .agentsInstruction: self = .agentsInstruction(try Metadata(from: decoder), try fields.decodeIfPresent(AgentsInstruction.self, forKey: .agentsInstruction))
        case .clientInstruction: self = .clientInstruction(try Metadata(from: decoder), try fields.decodeIfPresent(ClientInstruction.self, forKey: .clientInstruction))
        case .contextSummary: self = .contextSummary(try Metadata(from: decoder), try fields.decodeIfPresent(ContextSummary.self, forKey: .contextSummary))
        case .encryptedReasoningRejected: self = .encryptedReasoningRejected(try Metadata(from: decoder))
        case .executorsChange: self = .executorsChange(try Metadata(from: decoder), try fields.decodeIfPresent(ExecutorsChange.self, forKey: .executorsChange))
        case .hookRun: self = .hookRun(try Metadata(from: decoder), try fields.decodeIfPresent(HookRun.self, forKey: .hookRun))
        case .memoryIndex: self = .memoryIndex(try Metadata(from: decoder), try fields.decodeIfPresent(MemoryIndex.self, forKey: .memoryIndex))
        case .message: self = .message(try Metadata(from: decoder), try fields.decodeIfPresent(Message.self, forKey: .message))
        case .modelCallResult: self = .modelCallResult(try Metadata(from: decoder))
        case .modelChange: self = .modelChange(try Metadata(from: decoder), try fields.decodeIfPresent(ModelChange.self, forKey: .modelChange))
        case .modelError: self = .modelError(try Metadata(from: decoder), try fields.decodeIfPresent(ModelError.self, forKey: .modelError))
        case .reasoning: self = .reasoning(try Metadata(from: decoder), try fields.decodeIfPresent(Reasoning.self, forKey: .reasoning))
        case .sessionFork: self = .sessionFork(try Metadata(from: decoder), try fields.decodeIfPresent(SessionFork.self, forKey: .sessionFork))
        case .skillInstruction: self = .skillInstruction(try Metadata(from: decoder), try fields.decodeIfPresent(SkillInstruction.self, forKey: .skillInstruction))
        case .toolCall: self = .toolCall(try Metadata(from: decoder), try fields.decodeIfPresent(ToolCall.self, forKey: .toolCall))
        case .toolResult: self = .toolResult(try Metadata(from: decoder), try fields.decodeIfPresent(ToolResult.self, forKey: .toolResult))
        case .turnInterrupted: self = .turnInterrupted(try Metadata(from: decoder))
        case .unknownValue(let kind):
            var original = try [String: JSONValue](from: decoder)
            original.removeValue(forKey: "kind")
            self = .unknown(kind: kind, fields: original)
        }
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        switch self {
        case .agentChange(let metadata, let payload):
            try metadata.encode(to: encoder)
            try fields.encodeIfPresent(payload, forKey: .agentChange)
        case .agentsInstruction(let metadata, let payload):
            try metadata.encode(to: encoder)
            try fields.encodeIfPresent(payload, forKey: .agentsInstruction)
        case .clientInstruction(let metadata, let payload):
            try metadata.encode(to: encoder)
            try fields.encodeIfPresent(payload, forKey: .clientInstruction)
        case .contextSummary(let metadata, let payload):
            try metadata.encode(to: encoder)
            try fields.encodeIfPresent(payload, forKey: .contextSummary)
        case .encryptedReasoningRejected(let metadata):
            try metadata.encode(to: encoder)
        case .executorsChange(let metadata, let payload):
            try metadata.encode(to: encoder)
            try fields.encodeIfPresent(payload, forKey: .executorsChange)
        case .hookRun(let metadata, let payload):
            try metadata.encode(to: encoder)
            try fields.encodeIfPresent(payload, forKey: .hookRun)
        case .memoryIndex(let metadata, let payload):
            try metadata.encode(to: encoder)
            try fields.encodeIfPresent(payload, forKey: .memoryIndex)
        case .message(let metadata, let payload):
            try metadata.encode(to: encoder)
            try fields.encodeIfPresent(payload, forKey: .message)
        case .modelCallResult(let metadata):
            try metadata.encode(to: encoder)
        case .modelChange(let metadata, let payload):
            try metadata.encode(to: encoder)
            try fields.encodeIfPresent(payload, forKey: .modelChange)
        case .modelError(let metadata, let payload):
            try metadata.encode(to: encoder)
            try fields.encodeIfPresent(payload, forKey: .modelError)
        case .reasoning(let metadata, let payload):
            try metadata.encode(to: encoder)
            try fields.encodeIfPresent(payload, forKey: .reasoning)
        case .sessionFork(let metadata, let payload):
            try metadata.encode(to: encoder)
            try fields.encodeIfPresent(payload, forKey: .sessionFork)
        case .skillInstruction(let metadata, let payload):
            try metadata.encode(to: encoder)
            try fields.encodeIfPresent(payload, forKey: .skillInstruction)
        case .toolCall(let metadata, let payload):
            try metadata.encode(to: encoder)
            try fields.encodeIfPresent(payload, forKey: .toolCall)
        case .toolResult(let metadata, let payload):
            try metadata.encode(to: encoder)
            try fields.encodeIfPresent(payload, forKey: .toolResult)
        case .turnInterrupted(let metadata):
            try metadata.encode(to: encoder)
        case .unknown(_, let original): try original.encode(to: encoder)
        }
        try fields.encode(kind, forKey: .kind)
    }
}

public typealias ItemID = String

public enum ItemKind: RawRepresentable, Codable, Sendable, Equatable {
    case agentChange
    case agentsInstruction
    case clientInstruction
    case contextSummary
    case encryptedReasoningRejected
    case executorsChange
    case hookRun
    case memoryIndex
    case message
    case modelCallResult
    case modelChange
    case modelError
    case reasoning
    case sessionFork
    case skillInstruction
    case toolCall
    case toolResult
    case turnInterrupted
    case unknownValue(String)

    public init(rawValue: String) {
        switch rawValue {
        case "agent_change": self = .agentChange
        case "agents_instruction": self = .agentsInstruction
        case "client_instruction": self = .clientInstruction
        case "context_summary": self = .contextSummary
        case "encrypted_reasoning_rejected": self = .encryptedReasoningRejected
        case "executors_change": self = .executorsChange
        case "hook_run": self = .hookRun
        case "memory_index": self = .memoryIndex
        case "message": self = .message
        case "model_call_result": self = .modelCallResult
        case "model_change": self = .modelChange
        case "model_error": self = .modelError
        case "reasoning": self = .reasoning
        case "session_fork": self = .sessionFork
        case "skill_instruction": self = .skillInstruction
        case "tool_call": self = .toolCall
        case "tool_result": self = .toolResult
        case "turn_interrupted": self = .turnInterrupted
        default: self = .unknownValue(rawValue)
        }
    }

    public var rawValue: String {
        switch self {
        case .agentChange: "agent_change"
        case .agentsInstruction: "agents_instruction"
        case .clientInstruction: "client_instruction"
        case .contextSummary: "context_summary"
        case .encryptedReasoningRejected: "encrypted_reasoning_rejected"
        case .executorsChange: "executors_change"
        case .hookRun: "hook_run"
        case .memoryIndex: "memory_index"
        case .message: "message"
        case .modelCallResult: "model_call_result"
        case .modelChange: "model_change"
        case .modelError: "model_error"
        case .reasoning: "reasoning"
        case .sessionFork: "session_fork"
        case .skillInstruction: "skill_instruction"
        case .toolCall: "tool_call"
        case .toolResult: "tool_result"
        case .turnInterrupted: "turn_interrupted"
        case .unknownValue(let value): value
        }
    }

    public init(from decoder: Decoder) throws {
        self.init(rawValue: try decoder.singleValueContainer().decode(String.self))
    }

    public func encode(to encoder: Encoder) throws {
        var value = encoder.singleValueContainer()
        try value.encode(rawValue)
    }
}

public struct MemoryIndex: Codable, Sendable {
    public var path: String
    public var project: String?
    public var text: String
    public var isTruncated: Bool?

    public init(path: String, project: String? = nil, text: String, isTruncated: Bool? = nil) {
        self.path = path
        self.project = project
        self.text = text
        self.isTruncated = isTruncated
    }

    private enum CodingKeys: String, CodingKey {
        case path = "path"
        case project = "project"
        case text = "text"
        case isTruncated = "is_truncated"
    }
}

public struct Message: Codable, Sendable {
    public var from: Address?
    public var to: Address?
    public var content: [Content?]?
    public var agentSender: AgentSender?
    public var subagentNotification: SubagentNotification?

    public init(from: Address? = nil, to: Address? = nil, content: [Content?]? = nil, agentSender: AgentSender? = nil, subagentNotification: SubagentNotification? = nil) {
        self.from = from
        self.to = to
        self.content = content
        self.agentSender = agentSender
        self.subagentNotification = subagentNotification
    }

    private enum CodingKeys: String, CodingKey {
        case from = "from"
        case to = "to"
        case content = "content"
        case agentSender = "agent_sender"
        case subagentNotification = "subagent_notification"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.from = try fields.decodeIfPresent(Address.self, forKey: .from)
        self.to = try fields.decodeIfPresent(Address.self, forKey: .to)
        self.content = try fields.decodeIfPresent([Content?].self, forKey: .content)
        self.agentSender = try fields.decodeIfPresent(AgentSender.self, forKey: .agentSender)
        self.subagentNotification = try fields.decodeIfPresent(SubagentNotification.self, forKey: .subagentNotification)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.from, forKey: .from)
        try fields.encode(self.to, forKey: .to)
        try fields.encode(self.content, forKey: .content)
        try fields.encodeIfPresent(self.agentSender, forKey: .agentSender)
        try fields.encodeIfPresent(self.subagentNotification, forKey: .subagentNotification)
    }
}

public typealias ModelCallID = String

public enum ModelCallResult: RawRepresentable, Codable, Sendable, Equatable {
    case reply
    case toolsRejected
    case unknownValue(String)

    public init(rawValue: String) {
        switch rawValue {
        case "reply": self = .reply
        case "tools_rejected": self = .toolsRejected
        default: self = .unknownValue(rawValue)
        }
    }

    public var rawValue: String {
        switch self {
        case .reply: "reply"
        case .toolsRejected: "tools_rejected"
        case .unknownValue(let value): value
        }
    }

    public init(from decoder: Decoder) throws {
        self.init(rawValue: try decoder.singleValueContainer().decode(String.self))
    }

    public func encode(to encoder: Encoder) throws {
        var value = encoder.singleValueContainer()
        try value.encode(rawValue)
    }
}

public struct ModelCapabilities: Codable, Sendable {
    public var input: [ModelInput]?

    public init(input: [ModelInput]? = nil) {
        self.input = input
    }

    private enum CodingKeys: String, CodingKey {
        case input = "input"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.input = try fields.decodeIfPresent([ModelInput].self, forKey: .input)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.input, forKey: .input)
    }
}

public struct ModelChange: Codable, Sendable {
    public var previousModel: ModelRef
    public var model: ModelRef

    public init(previousModel: ModelRef, model: ModelRef) {
        self.previousModel = previousModel
        self.model = model
    }

    private enum CodingKeys: String, CodingKey {
        case previousModel = "previous_model"
        case model = "model"
    }
}

public struct ModelDefaults: Codable, Sendable {
    public var contextWindow: Int
    public var maxOutputTokens: Int
    public var thinking: Bool
    public var reasoningEfforts: [String]?
    public var defaultReasoningEffort: String
    public var mergeMessageRoles: [String]?
    public var capabilities: ProviderModelCapabilities

    public init(contextWindow: Int, maxOutputTokens: Int, thinking: Bool, reasoningEfforts: [String]? = nil, defaultReasoningEffort: String, mergeMessageRoles: [String]? = nil, capabilities: ProviderModelCapabilities) {
        self.contextWindow = contextWindow
        self.maxOutputTokens = maxOutputTokens
        self.thinking = thinking
        self.reasoningEfforts = reasoningEfforts
        self.defaultReasoningEffort = defaultReasoningEffort
        self.mergeMessageRoles = mergeMessageRoles
        self.capabilities = capabilities
    }

    private enum CodingKeys: String, CodingKey {
        case contextWindow = "context_window"
        case maxOutputTokens = "max_output_tokens"
        case thinking = "thinking"
        case reasoningEfforts = "reasoning_efforts"
        case defaultReasoningEffort = "default_reasoning_effort"
        case mergeMessageRoles = "merge_message_roles"
        case capabilities = "capabilities"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.contextWindow = try fields.decode(Int.self, forKey: .contextWindow)
        self.maxOutputTokens = try fields.decode(Int.self, forKey: .maxOutputTokens)
        self.thinking = try fields.decode(Bool.self, forKey: .thinking)
        self.reasoningEfforts = try fields.decodeIfPresent([String].self, forKey: .reasoningEfforts)
        self.defaultReasoningEffort = try fields.decode(String.self, forKey: .defaultReasoningEffort)
        self.mergeMessageRoles = try fields.decodeIfPresent([String].self, forKey: .mergeMessageRoles)
        self.capabilities = try fields.decode(ProviderModelCapabilities.self, forKey: .capabilities)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.contextWindow, forKey: .contextWindow)
        try fields.encode(self.maxOutputTokens, forKey: .maxOutputTokens)
        try fields.encode(self.thinking, forKey: .thinking)
        try fields.encode(self.reasoningEfforts, forKey: .reasoningEfforts)
        try fields.encode(self.defaultReasoningEffort, forKey: .defaultReasoningEffort)
        try fields.encode(self.mergeMessageRoles, forKey: .mergeMessageRoles)
        try fields.encode(self.capabilities, forKey: .capabilities)
    }
}

public struct ModelDefinition: Codable, Sendable {
    public var ref: ModelRef
    public var displayName: String
    public var icon: String?
    public var description: String?
    public var harnessToolProfile: HarnessToolProfile
    public var contextWindow: Int
    public var maxOutputTokens: Int
    public var thinkingEnabled: Bool
    public var reasoningEfforts: [String]?
    public var defaultReasoningEffort: String?
    public var mergeMessageRoles: [Role]?
    public var reasoningContext: ReasoningContext?
    public var capabilities: ModelCapabilities
    public var clearReasoningOnErrors: [String]?

    public init(ref: ModelRef, displayName: String, icon: String? = nil, description: String? = nil, harnessToolProfile: HarnessToolProfile, contextWindow: Int, maxOutputTokens: Int, thinkingEnabled: Bool, reasoningEfforts: [String]? = nil, defaultReasoningEffort: String? = nil, mergeMessageRoles: [Role]? = nil, reasoningContext: ReasoningContext? = nil, capabilities: ModelCapabilities, clearReasoningOnErrors: [String]? = nil) {
        self.ref = ref
        self.displayName = displayName
        self.icon = icon
        self.description = description
        self.harnessToolProfile = harnessToolProfile
        self.contextWindow = contextWindow
        self.maxOutputTokens = maxOutputTokens
        self.thinkingEnabled = thinkingEnabled
        self.reasoningEfforts = reasoningEfforts
        self.defaultReasoningEffort = defaultReasoningEffort
        self.mergeMessageRoles = mergeMessageRoles
        self.reasoningContext = reasoningContext
        self.capabilities = capabilities
        self.clearReasoningOnErrors = clearReasoningOnErrors
    }

    private enum CodingKeys: String, CodingKey {
        case ref = "ref"
        case displayName = "display_name"
        case icon = "icon"
        case description = "description"
        case harnessToolProfile = "harness_tool_profile"
        case contextWindow = "context_window"
        case maxOutputTokens = "max_output_tokens"
        case thinkingEnabled = "thinking_enabled"
        case reasoningEfforts = "reasoning_efforts"
        case defaultReasoningEffort = "default_reasoning_effort"
        case mergeMessageRoles = "merge_message_roles"
        case reasoningContext = "reasoning_context"
        case capabilities = "capabilities"
        case clearReasoningOnErrors = "clear_reasoning_on_errors"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.ref = try fields.decode(ModelRef.self, forKey: .ref)
        self.displayName = try fields.decode(String.self, forKey: .displayName)
        self.icon = try fields.decodeIfPresent(String.self, forKey: .icon)
        self.description = try fields.decodeIfPresent(String.self, forKey: .description)
        self.harnessToolProfile = try fields.decode(HarnessToolProfile.self, forKey: .harnessToolProfile)
        self.contextWindow = try fields.decode(Int.self, forKey: .contextWindow)
        self.maxOutputTokens = try fields.decode(Int.self, forKey: .maxOutputTokens)
        self.thinkingEnabled = try fields.decode(Bool.self, forKey: .thinkingEnabled)
        self.reasoningEfforts = try fields.decodeIfPresent([String].self, forKey: .reasoningEfforts)
        self.defaultReasoningEffort = try fields.decodeIfPresent(String.self, forKey: .defaultReasoningEffort)
        self.mergeMessageRoles = try fields.decodeIfPresent([Role].self, forKey: .mergeMessageRoles)
        self.reasoningContext = try fields.decodeIfPresent(ReasoningContext.self, forKey: .reasoningContext)
        self.capabilities = try fields.decode(ModelCapabilities.self, forKey: .capabilities)
        self.clearReasoningOnErrors = try fields.decodeIfPresent([String].self, forKey: .clearReasoningOnErrors)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.ref, forKey: .ref)
        try fields.encode(self.displayName, forKey: .displayName)
        try fields.encodeIfPresent(self.icon, forKey: .icon)
        try fields.encodeIfPresent(self.description, forKey: .description)
        try fields.encode(self.harnessToolProfile, forKey: .harnessToolProfile)
        try fields.encode(self.contextWindow, forKey: .contextWindow)
        try fields.encode(self.maxOutputTokens, forKey: .maxOutputTokens)
        try fields.encode(self.thinkingEnabled, forKey: .thinkingEnabled)
        try fields.encode(self.reasoningEfforts, forKey: .reasoningEfforts)
        try fields.encodeIfPresent(self.defaultReasoningEffort, forKey: .defaultReasoningEffort)
        try fields.encodeIfPresent(self.mergeMessageRoles, forKey: .mergeMessageRoles)
        try fields.encodeIfPresent(self.reasoningContext, forKey: .reasoningContext)
        try fields.encode(self.capabilities, forKey: .capabilities)
        try fields.encodeIfPresent(self.clearReasoningOnErrors, forKey: .clearReasoningOnErrors)
    }
}

public struct ModelError: Codable, Sendable {
    public var code: String?
    public var message: String

    public init(code: String? = nil, message: String) {
        self.code = code
        self.message = message
    }

    private enum CodingKeys: String, CodingKey {
        case code = "code"
        case message = "message"
    }
}

public enum ModelInput: RawRepresentable, Codable, Sendable, Equatable {
    case audio
    case image
    case pdf
    case text
    case video
    case unknownValue(String)

    public init(rawValue: String) {
        switch rawValue {
        case "audio": self = .audio
        case "image": self = .image
        case "pdf": self = .pdf
        case "text": self = .text
        case "video": self = .video
        default: self = .unknownValue(rawValue)
        }
    }

    public var rawValue: String {
        switch self {
        case .audio: "audio"
        case .image: "image"
        case .pdf: "pdf"
        case .text: "text"
        case .video: "video"
        case .unknownValue(let value): value
        }
    }

    public init(from decoder: Decoder) throws {
        self.init(rawValue: try decoder.singleValueContainer().decode(String.self))
    }

    public func encode(to encoder: Encoder) throws {
        var value = encoder.singleValueContainer()
        try value.encode(rawValue)
    }
}

public struct ModelRef: Codable, Sendable {
    public var providerID: String
    public var modelID: String

    public init(providerID: String, modelID: String) {
        self.providerID = providerID
        self.modelID = modelID
    }

    private enum CodingKeys: String, CodingKey {
        case providerID = "provider_id"
        case modelID = "model_id"
    }
}

public struct ModelSelection: Codable, Sendable {
    public var ref: ModelRef
    public var reasoningEffort: String?

    public init(ref: ModelRef, reasoningEffort: String? = nil) {
        self.ref = ref
        self.reasoningEffort = reasoningEffort
    }

    private enum CodingKeys: String, CodingKey {
        case ref = "ref"
        case reasoningEffort = "reasoning_effort"
    }
}

public typealias OptionalStringList = [String]

public enum PathStyle: RawRepresentable, Codable, Sendable, Equatable {
    case posix
    case windows
    case unknownValue(String)

    public init(rawValue: String) {
        switch rawValue {
        case "posix": self = .posix
        case "windows": self = .windows
        default: self = .unknownValue(rawValue)
        }
    }

    public var rawValue: String {
        switch self {
        case .posix: "posix"
        case .windows: "windows"
        case .unknownValue(let value): value
        }
    }

    public init(from decoder: Decoder) throws {
        self.init(rawValue: try decoder.singleValueContainer().decode(String.self))
    }

    public func encode(to encoder: Encoder) throws {
        var value = encoder.singleValueContainer()
        try value.encode(rawValue)
    }
}

public struct ProviderConfig: Codable, Sendable {
    public var id: String
    public var `protocol`: String?
    public var harnessToolProfile: String?
    public var baseURL: String
    public var endpoints: [String: String]?
    public var apiKey: String
    public var headers: [String: String]?
    public var models: [String: ProviderModelConfig?]?
    public var clearReasoningOnErrors: [String]?

    public init(id: String, `protocol`: String? = nil, harnessToolProfile: String? = nil, baseURL: String, endpoints: [String: String]? = nil, apiKey: String, headers: [String: String]? = nil, models: [String: ProviderModelConfig?]? = nil, clearReasoningOnErrors: [String]? = nil) {
        self.id = id
        self.`protocol` = `protocol`
        self.harnessToolProfile = harnessToolProfile
        self.baseURL = baseURL
        self.endpoints = endpoints
        self.apiKey = apiKey
        self.headers = headers
        self.models = models
        self.clearReasoningOnErrors = clearReasoningOnErrors
    }

    private enum CodingKeys: String, CodingKey {
        case id = "id"
        case `protocol` = "protocol"
        case harnessToolProfile = "harness_tool_profile"
        case baseURL = "base_url"
        case endpoints = "endpoints"
        case apiKey = "api_key"
        case headers = "headers"
        case models = "models"
        case clearReasoningOnErrors = "clear_reasoning_on_errors"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.id = try fields.decode(String.self, forKey: .id)
        self.`protocol` = try fields.decodeIfPresent(String.self, forKey: .`protocol`)
        self.harnessToolProfile = try fields.decodeIfPresent(String.self, forKey: .harnessToolProfile)
        self.baseURL = try fields.decode(String.self, forKey: .baseURL)
        self.endpoints = try fields.decodeIfPresent([String: String].self, forKey: .endpoints)
        self.apiKey = try fields.decode(String.self, forKey: .apiKey)
        self.headers = try fields.decodeIfPresent([String: String].self, forKey: .headers)
        self.models = try fields.decodeIfPresent([String: ProviderModelConfig?].self, forKey: .models)
        self.clearReasoningOnErrors = try fields.decodeIfPresent([String].self, forKey: .clearReasoningOnErrors)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.id, forKey: .id)
        try fields.encodeIfPresent(self.`protocol`, forKey: .`protocol`)
        try fields.encodeIfPresent(self.harnessToolProfile, forKey: .harnessToolProfile)
        try fields.encode(self.baseURL, forKey: .baseURL)
        try fields.encodeIfPresent(self.endpoints, forKey: .endpoints)
        try fields.encode(self.apiKey, forKey: .apiKey)
        try fields.encodeIfPresent(self.headers, forKey: .headers)
        try fields.encode(self.models, forKey: .models)
        try fields.encodeIfPresent(self.clearReasoningOnErrors, forKey: .clearReasoningOnErrors)
    }
}

public struct ProviderModelCapabilities: Codable, Sendable {
    public var input: OptionalStringList?

    public init(input: OptionalStringList? = nil) {
        self.input = input
    }

    private enum CodingKeys: String, CodingKey {
        case input = "input"
    }
}

public struct ProviderModelConfig: Codable, Sendable {
    public var harnessToolProfile: String?
    public var `protocol`: String?
    public var upstreamModel: String?
    public var displayName: String?
    public var description: String?
    public var contextWindow: Int?
    public var maxOutputTokens: Int?
    public var thinking: Bool?
    public var reasoningEfforts: OptionalStringList?
    public var defaultReasoningEffort: String?
    public var mergeMessageRoles: OptionalStringList?
    public var reasoningContext: String?
    public var capabilities: ProviderModelCapabilities?
    public var clearReasoningOnErrors: [String]?

    public init(harnessToolProfile: String? = nil, `protocol`: String? = nil, upstreamModel: String? = nil, displayName: String? = nil, description: String? = nil, contextWindow: Int? = nil, maxOutputTokens: Int? = nil, thinking: Bool? = nil, reasoningEfforts: OptionalStringList? = nil, defaultReasoningEffort: String? = nil, mergeMessageRoles: OptionalStringList? = nil, reasoningContext: String? = nil, capabilities: ProviderModelCapabilities? = nil, clearReasoningOnErrors: [String]? = nil) {
        self.harnessToolProfile = harnessToolProfile
        self.`protocol` = `protocol`
        self.upstreamModel = upstreamModel
        self.displayName = displayName
        self.description = description
        self.contextWindow = contextWindow
        self.maxOutputTokens = maxOutputTokens
        self.thinking = thinking
        self.reasoningEfforts = reasoningEfforts
        self.defaultReasoningEffort = defaultReasoningEffort
        self.mergeMessageRoles = mergeMessageRoles
        self.reasoningContext = reasoningContext
        self.capabilities = capabilities
        self.clearReasoningOnErrors = clearReasoningOnErrors
    }

    private enum CodingKeys: String, CodingKey {
        case harnessToolProfile = "harness_tool_profile"
        case `protocol` = "protocol"
        case upstreamModel = "upstream_model"
        case displayName = "display_name"
        case description = "description"
        case contextWindow = "context_window"
        case maxOutputTokens = "max_output_tokens"
        case thinking = "thinking"
        case reasoningEfforts = "reasoning_efforts"
        case defaultReasoningEffort = "default_reasoning_effort"
        case mergeMessageRoles = "merge_message_roles"
        case reasoningContext = "reasoning_context"
        case capabilities = "capabilities"
        case clearReasoningOnErrors = "clear_reasoning_on_errors"
    }
}

public struct Reasoning: Codable, Sendable {
    public var status: ReasoningStatus
    public var summary: [String]?
    public var content: [String]?
    public var encrypted: String?
    public var rawJSON: JSONValue?

    public init(status: ReasoningStatus, summary: [String]? = nil, content: [String]? = nil, encrypted: String? = nil, rawJSON: JSONValue? = nil) {
        self.status = status
        self.summary = summary
        self.content = content
        self.encrypted = encrypted
        self.rawJSON = rawJSON
    }

    private enum CodingKeys: String, CodingKey {
        case status = "status"
        case summary = "summary"
        case content = "content"
        case encrypted = "encrypted"
        case rawJSON = "raw_json"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.status = try fields.decode(ReasoningStatus.self, forKey: .status)
        self.summary = try fields.decodeIfPresent([String].self, forKey: .summary)
        self.content = try fields.decodeIfPresent([String].self, forKey: .content)
        self.encrypted = try fields.decodeIfPresent(String.self, forKey: .encrypted)
        self.rawJSON = fields.contains(.rawJSON) ? try fields.decode(JSONValue.self, forKey: .rawJSON) : nil
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.status, forKey: .status)
        try fields.encodeIfPresent(self.summary, forKey: .summary)
        try fields.encodeIfPresent(self.content, forKey: .content)
        try fields.encodeIfPresent(self.encrypted, forKey: .encrypted)
        try fields.encodeIfPresent(self.rawJSON, forKey: .rawJSON)
    }
}

public enum ReasoningStatus: RawRepresentable, Codable, Sendable, Equatable {
    case completed
    case interrupted
    case unknownValue(String)

    public init(rawValue: String) {
        switch rawValue {
        case "completed": self = .completed
        case "interrupted": self = .interrupted
        default: self = .unknownValue(rawValue)
        }
    }

    public var rawValue: String {
        switch self {
        case .completed: "completed"
        case .interrupted: "interrupted"
        case .unknownValue(let value): value
        }
    }

    public init(from decoder: Decoder) throws {
        self.init(rawValue: try decoder.singleValueContainer().decode(String.self))
    }

    public func encode(to encoder: Encoder) throws {
        var value = encoder.singleValueContainer()
        try value.encode(rawValue)
    }
}

public struct ReferenceContent: Codable, Sendable {
    public var source: ReferenceSource
    public var excerpt: String
    public var comment: String

    public init(source: ReferenceSource, excerpt: String, comment: String) {
        self.source = source
        self.excerpt = excerpt
        self.comment = comment
    }

    private enum CodingKeys: String, CodingKey {
        case source = "source"
        case excerpt = "excerpt"
        case comment = "comment"
    }
}

public struct ReferenceSource: Codable, Sendable {
    public var kind: String
    public var location: FileLocation?
    public var browserElement: BrowserElementLocation?
    public var logLevel: String?
    public var sourceURL: String?
    public var column: Int?
    public var uri: String?
    public var startLine: Int?
    public var endLine: Int?
    public var ref: String?
    public var conversationID: ConversationID?
    public var sessionID: SessionID?
    public var itemID: ItemID?

    public init(kind: String, location: FileLocation? = nil, browserElement: BrowserElementLocation? = nil, logLevel: String? = nil, sourceURL: String? = nil, column: Int? = nil, uri: String? = nil, startLine: Int? = nil, endLine: Int? = nil, ref: String? = nil, conversationID: ConversationID? = nil, sessionID: SessionID? = nil, itemID: ItemID? = nil) {
        self.kind = kind
        self.location = location
        self.browserElement = browserElement
        self.logLevel = logLevel
        self.sourceURL = sourceURL
        self.column = column
        self.uri = uri
        self.startLine = startLine
        self.endLine = endLine
        self.ref = ref
        self.conversationID = conversationID
        self.sessionID = sessionID
        self.itemID = itemID
    }

    private enum CodingKeys: String, CodingKey {
        case kind = "kind"
        case location = "location"
        case browserElement = "browser_element"
        case logLevel = "log_level"
        case sourceURL = "source_url"
        case column = "column"
        case uri = "uri"
        case startLine = "start_line"
        case endLine = "end_line"
        case ref = "ref"
        case conversationID = "conversation_id"
        case sessionID = "session_id"
        case itemID = "item_id"
    }
}

public struct SSHConfigHost: Codable, Sendable {
    public var alias: String
    public var address: String
    public var identityFile: String?

    public init(alias: String, address: String, identityFile: String? = nil) {
        self.alias = alias
        self.address = address
        self.identityFile = identityFile
    }

    private enum CodingKeys: String, CodingKey {
        case alias = "alias"
        case address = "address"
        case identityFile = "identity_file"
    }
}

public struct SSHExecutorConfig: Codable, Sendable {
    public var address: String
    public var identityFile: String?

    public init(address: String, identityFile: String? = nil) {
        self.address = address
        self.identityFile = identityFile
    }

    private enum CodingKeys: String, CodingKey {
        case address = "address"
        case identityFile = "identity_file"
    }
}

public struct Session: Codable, Sendable {
    public var id: SessionID
    public var updatedAt: Int64?
    public var conversationID: ConversationID
    public var agentName: String
    public var taskName: String?
    public var parentSessionID: SessionID?
    public var parentTurnID: TurnID?
    public var parentCallID: String?
    public var model: ModelSelection?
    public var external: ExternalSession?
    public var agentHandoff: AgentHandoff?
    public var labels: [String: String]?
    public var background: Bool?
    public var detachedConversationID: ConversationID?
    public var detachedFromConversationID: ConversationID?
    public var detachedFromSessionID: SessionID?
    public var suppressFinishReport: Bool?

    public init(id: SessionID, updatedAt: Int64? = nil, conversationID: ConversationID, agentName: String, taskName: String? = nil, parentSessionID: SessionID? = nil, parentTurnID: TurnID? = nil, parentCallID: String? = nil, model: ModelSelection? = nil, external: ExternalSession? = nil, agentHandoff: AgentHandoff? = nil, labels: [String: String]? = nil, background: Bool? = nil, detachedConversationID: ConversationID? = nil, detachedFromConversationID: ConversationID? = nil, detachedFromSessionID: SessionID? = nil, suppressFinishReport: Bool? = nil) {
        self.id = id
        self.updatedAt = updatedAt
        self.conversationID = conversationID
        self.agentName = agentName
        self.taskName = taskName
        self.parentSessionID = parentSessionID
        self.parentTurnID = parentTurnID
        self.parentCallID = parentCallID
        self.model = model
        self.external = external
        self.agentHandoff = agentHandoff
        self.labels = labels
        self.background = background
        self.detachedConversationID = detachedConversationID
        self.detachedFromConversationID = detachedFromConversationID
        self.detachedFromSessionID = detachedFromSessionID
        self.suppressFinishReport = suppressFinishReport
    }

    private enum CodingKeys: String, CodingKey {
        case id = "id"
        case updatedAt = "updated_at"
        case conversationID = "conversation_id"
        case agentName = "agent_name"
        case taskName = "task_name"
        case parentSessionID = "parent_session_id"
        case parentTurnID = "parent_turn_id"
        case parentCallID = "parent_call_id"
        case model = "model"
        case external = "external"
        case agentHandoff = "agent_handoff"
        case labels = "labels"
        case background = "background"
        case detachedConversationID = "detached_conversation_id"
        case detachedFromConversationID = "detached_from_conversation_id"
        case detachedFromSessionID = "detached_from_session_id"
        case suppressFinishReport = "suppress_finish_report"
    }
}

public struct SessionFork: Codable, Sendable {
    public var sourceSessionID: SessionID
    public var sourceConversationID: ConversationID?
    public var sourceEndOrdinal: Int64?

    public init(sourceSessionID: SessionID, sourceConversationID: ConversationID? = nil, sourceEndOrdinal: Int64? = nil) {
        self.sourceSessionID = sourceSessionID
        self.sourceConversationID = sourceConversationID
        self.sourceEndOrdinal = sourceEndOrdinal
    }

    private enum CodingKeys: String, CodingKey {
        case sourceSessionID = "source_session_id"
        case sourceConversationID = "source_conversation_id"
        case sourceEndOrdinal = "source_end_ordinal"
    }
}

public typealias SessionID = String

public struct SkillInstruction: Codable, Sendable {
    public var inputItemID: ItemID
    public var name: String
    public var path: String
    public var executor: String
    public var text: String

    public init(inputItemID: ItemID, name: String, path: String, executor: String, text: String) {
        self.inputItemID = inputItemID
        self.name = name
        self.path = path
        self.executor = executor
        self.text = text
    }

    private enum CodingKeys: String, CodingKey {
        case inputItemID = "input_item_id"
        case name = "name"
        case path = "path"
        case executor = "executor"
        case text = "text"
    }
}

public struct SubagentNotification: Codable, Sendable {
    public var sourceTurnID: TurnID
    public var status: TurnStatus

    public init(sourceTurnID: TurnID, status: TurnStatus) {
        self.sourceTurnID = sourceTurnID
        self.status = status
    }

    private enum CodingKeys: String, CodingKey {
        case sourceTurnID = "source_turn_id"
        case status = "status"
    }
}

public struct TextContent: Codable, Sendable {
    public var text: String
    public var isContext: Bool?

    public init(text: String, isContext: Bool? = nil) {
        self.text = text
        self.isContext = isContext
    }

    private enum CodingKeys: String, CodingKey {
        case text = "text"
        case isContext = "is_context"
    }
}

public struct TokenUsage: Codable, Sendable {
    public var input: Int
    public var output: Int
    public var cacheRead: Int
    public var cacheWrite: Int
    public var reasoning: Int

    public init(input: Int, output: Int, cacheRead: Int, cacheWrite: Int, reasoning: Int) {
        self.input = input
        self.output = output
        self.cacheRead = cacheRead
        self.cacheWrite = cacheWrite
        self.reasoning = reasoning
    }

    private enum CodingKeys: String, CodingKey {
        case input = "input"
        case output = "output"
        case cacheRead = "cache_read"
        case cacheWrite = "cache_write"
        case reasoning = "reasoning"
    }
}

public struct ToolCall: Codable, Sendable {
    public var callID: String
    public var name: String
    public var arguments: String
    public var status: ToolCallStatus?
    public var providerData: ProviderData?

    public init(callID: String, name: String, arguments: String, status: ToolCallStatus? = nil, providerData: ProviderData? = nil) {
        self.callID = callID
        self.name = name
        self.arguments = arguments
        self.status = status
        self.providerData = providerData
    }

    private enum CodingKeys: String, CodingKey {
        case callID = "call_id"
        case name = "name"
        case arguments = "arguments"
        case status = "status"
        case providerData = "provider_data"
    }
}

public enum ToolCallStatus: RawRepresentable, Codable, Sendable, Equatable {
    case interrupted
    case ready
    case unknownValue(String)

    public init(rawValue: String) {
        switch rawValue {
        case "interrupted": self = .interrupted
        case "ready": self = .ready
        default: self = .unknownValue(rawValue)
        }
    }

    public var rawValue: String {
        switch self {
        case .interrupted: "interrupted"
        case .ready: "ready"
        case .unknownValue(let value): value
        }
    }

    public init(from decoder: Decoder) throws {
        self.init(rawValue: try decoder.singleValueContainer().decode(String.self))
    }

    public func encode(to encoder: Encoder) throws {
        var value = encoder.singleValueContainer()
        try value.encode(rawValue)
    }
}

public struct ToolDefinition: Codable, Sendable {
    public var name: String
    public var description: String
    public var inputSchema: JSONValue
    public var mcpServerID: String?

    public init(name: String, description: String, inputSchema: JSONValue, mcpServerID: String? = nil) {
        self.name = name
        self.description = description
        self.inputSchema = inputSchema
        self.mcpServerID = mcpServerID
    }

    private enum CodingKeys: String, CodingKey {
        case name = "name"
        case description = "description"
        case inputSchema = "input_schema"
        case mcpServerID = "mcp_server_id"
    }
}

public struct ToolError: Codable, Sendable {
    public var code: String
    public var message: String

    public init(code: String, message: String) {
        self.code = code
        self.message = message
    }

    private enum CodingKeys: String, CodingKey {
        case code = "code"
        case message = "message"
    }
}

public struct ToolResult: Codable, Sendable {
    public var callID: String?
    public var executor: String?
    public var content: JSONValue?
    public var images: [ImageContent?]?
    public var error: ToolError?
    public var truncated: Bool?
    public var notice: String?

    public init(callID: String? = nil, executor: String? = nil, content: JSONValue? = nil, images: [ImageContent?]? = nil, error: ToolError? = nil, truncated: Bool? = nil, notice: String? = nil) {
        self.callID = callID
        self.executor = executor
        self.content = content
        self.images = images
        self.error = error
        self.truncated = truncated
        self.notice = notice
    }

    private enum CodingKeys: String, CodingKey {
        case callID = "call_id"
        case executor = "executor"
        case content = "content"
        case images = "images"
        case error = "error"
        case truncated = "truncated"
        case notice = "notice"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.callID = try fields.decodeIfPresent(String.self, forKey: .callID)
        self.executor = try fields.decodeIfPresent(String.self, forKey: .executor)
        self.content = fields.contains(.content) ? try fields.decode(JSONValue.self, forKey: .content) : nil
        self.images = try fields.decodeIfPresent([ImageContent?].self, forKey: .images)
        self.error = try fields.decodeIfPresent(ToolError.self, forKey: .error)
        self.truncated = try fields.decodeIfPresent(Bool.self, forKey: .truncated)
        self.notice = try fields.decodeIfPresent(String.self, forKey: .notice)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encodeIfPresent(self.callID, forKey: .callID)
        try fields.encodeIfPresent(self.executor, forKey: .executor)
        try fields.encodeIfPresent(self.content, forKey: .content)
        try fields.encodeIfPresent(self.images, forKey: .images)
        try fields.encodeIfPresent(self.error, forKey: .error)
        try fields.encodeIfPresent(self.truncated, forKey: .truncated)
        try fields.encodeIfPresent(self.notice, forKey: .notice)
    }
}

public struct Turn: Codable, Sendable {
    public var id: TurnID
    public var updatedAt: Int64?
    public var conversationID: ConversationID
    public var sessionID: SessionID
    public var status: TurnStatus
    public var isCompactOnly: Bool?
    public var finalModelCallID: ModelCallID?
    public var error: String?
    public var itemsRange: TurnItemRange?
    public var usage: TokenUsage?
    public var contextUsage: TurnContextUsage?
    public var model: ModelSelection?
    public var executors: [TurnExecutor]?

    public init(id: TurnID, updatedAt: Int64? = nil, conversationID: ConversationID, sessionID: SessionID, status: TurnStatus, isCompactOnly: Bool? = nil, finalModelCallID: ModelCallID? = nil, error: String? = nil, itemsRange: TurnItemRange? = nil, usage: TokenUsage? = nil, contextUsage: TurnContextUsage? = nil, model: ModelSelection? = nil, executors: [TurnExecutor]? = nil) {
        self.id = id
        self.updatedAt = updatedAt
        self.conversationID = conversationID
        self.sessionID = sessionID
        self.status = status
        self.isCompactOnly = isCompactOnly
        self.finalModelCallID = finalModelCallID
        self.error = error
        self.itemsRange = itemsRange
        self.usage = usage
        self.contextUsage = contextUsage
        self.model = model
        self.executors = executors
    }

    private enum CodingKeys: String, CodingKey {
        case id = "id"
        case updatedAt = "updated_at"
        case conversationID = "conversation_id"
        case sessionID = "session_id"
        case status = "status"
        case isCompactOnly = "is_compact_only"
        case finalModelCallID = "final_model_call_id"
        case error = "error"
        case itemsRange = "items_range"
        case usage = "usage"
        case contextUsage = "context_usage"
        case model = "model"
        case executors = "executors"
    }
}

public struct TurnContextUsage: Codable, Sendable {
    public var modelCallID: ModelCallID
    public var inputThroughItemID: ItemID
    public var usage: TokenUsage?
    public var reasoningContext: ReasoningContext?

    public init(modelCallID: ModelCallID, inputThroughItemID: ItemID, usage: TokenUsage? = nil, reasoningContext: ReasoningContext? = nil) {
        self.modelCallID = modelCallID
        self.inputThroughItemID = inputThroughItemID
        self.usage = usage
        self.reasoningContext = reasoningContext
    }

    private enum CodingKeys: String, CodingKey {
        case modelCallID = "model_call_id"
        case inputThroughItemID = "input_through_item_id"
        case usage = "usage"
        case reasoningContext = "reasoning_context"
    }
}

public struct TurnExecutor: Codable, Sendable {
    public var id: String
    public var workspaceDirectory: String?
    public var description: String?
    public var isDynamic: Bool?

    public init(id: String, workspaceDirectory: String? = nil, description: String? = nil, isDynamic: Bool? = nil) {
        self.id = id
        self.workspaceDirectory = workspaceDirectory
        self.description = description
        self.isDynamic = isDynamic
    }

    private enum CodingKeys: String, CodingKey {
        case id = "id"
        case workspaceDirectory = "workspace_directory"
        case description = "description"
        case isDynamic = "is_dynamic"
    }
}

public typealias TurnID = String

public struct TurnItemRange: Codable, Sendable {
    public var firstOrdinal: UInt64
    public var lastOrdinal: UInt64

    public init(firstOrdinal: UInt64, lastOrdinal: UInt64) {
        self.firstOrdinal = firstOrdinal
        self.lastOrdinal = lastOrdinal
    }

    private enum CodingKeys: String, CodingKey {
        case firstOrdinal = "first_ordinal"
        case lastOrdinal = "last_ordinal"
    }
}

public enum TurnStatus: RawRepresentable, Codable, Sendable, Equatable {
    case completed
    case failed
    case interrupted
    case running
    case unknownValue(String)

    public init(rawValue: String) {
        switch rawValue {
        case "completed": self = .completed
        case "failed": self = .failed
        case "interrupted": self = .interrupted
        case "running": self = .running
        default: self = .unknownValue(rawValue)
        }
    }

    public var rawValue: String {
        switch self {
        case .completed: "completed"
        case .failed: "failed"
        case .interrupted: "interrupted"
        case .running: "running"
        case .unknownValue(let value): value
        }
    }

    public init(from decoder: Decoder) throws {
        self.init(rawValue: try decoder.singleValueContainer().decode(String.self))
    }

    public func encode(to encoder: Encoder) throws {
        var value = encoder.singleValueContainer()
        try value.encode(rawValue)
    }
}

public enum ExecutionStreamType: RawRepresentable, Codable, Sendable, Equatable {
    case fileCopy
    case terminal
    case unknownValue(String)

    public init(rawValue: String) {
        switch rawValue {
        case "file_copy": self = .fileCopy
        case "terminal": self = .terminal
        default: self = .unknownValue(rawValue)
        }
    }

    public var rawValue: String {
        switch self {
        case .fileCopy: "file_copy"
        case .terminal: "terminal"
        case .unknownValue(let value): value
        }
    }

    public init(from decoder: Decoder) throws {
        self.init(rawValue: try decoder.singleValueContainer().decode(String.self))
    }

    public func encode(to encoder: Encoder) throws {
        var value = encoder.singleValueContainer()
        try value.encode(rawValue)
    }
}

public struct ExternalSessionInfo: Codable, Sendable {
    public var sessionID: String
    public var cwd: String
    public var title: String
    public var updatedAt: Int64

    public init(sessionID: String, cwd: String, title: String, updatedAt: Int64) {
        self.sessionID = sessionID
        self.cwd = cwd
        self.title = title
        self.updatedAt = updatedAt
    }

    private enum CodingKeys: String, CodingKey {
        case sessionID = "session_id"
        case cwd = "cwd"
        case title = "title"
        case updatedAt = "updated_at"
    }
}

public struct ExternalSessionPreview: Codable, Sendable {
    public var firstUserMessage: String
    public var lastUserMessage: String

    public init(firstUserMessage: String, lastUserMessage: String) {
        self.firstUserMessage = firstUserMessage
        self.lastUserMessage = lastUserMessage
    }

    private enum CodingKeys: String, CodingKey {
        case firstUserMessage = "first_user_message"
        case lastUserMessage = "last_user_message"
    }
}

public struct HookInfo: Codable, Sendable {
    public var key: String
    public var event: HookEventName
    public var matcher: String?
    public var handler: String
    public var timeoutSeconds: Int
    public var sourcePath: String
    public var displayOrder: Int
    public var currentHash: String
    public var pluginName: String?

    public init(key: String, event: HookEventName, matcher: String? = nil, handler: String, timeoutSeconds: Int, sourcePath: String, displayOrder: Int, currentHash: String, pluginName: String? = nil) {
        self.key = key
        self.event = event
        self.matcher = matcher
        self.handler = handler
        self.timeoutSeconds = timeoutSeconds
        self.sourcePath = sourcePath
        self.displayOrder = displayOrder
        self.currentHash = currentHash
        self.pluginName = pluginName
    }

    private enum CodingKeys: String, CodingKey {
        case key = "key"
        case event = "event"
        case matcher = "matcher"
        case handler = "handler"
        case timeoutSeconds = "timeout_seconds"
        case sourcePath = "source_path"
        case displayOrder = "display_order"
        case currentHash = "current_hash"
        case pluginName = "plugin_name"
    }
}

public enum ConnectionState: RawRepresentable, Codable, Sendable, Equatable {
    case connected
    case connecting
    case failed
    case unknownValue(String)

    public init(rawValue: String) {
        switch rawValue {
        case "connected": self = .connected
        case "connecting": self = .connecting
        case "failed": self = .failed
        default: self = .unknownValue(rawValue)
        }
    }

    public var rawValue: String {
        switch self {
        case .connected: "connected"
        case .connecting: "connecting"
        case .failed: "failed"
        case .unknownValue(let value): value
        }
    }

    public init(from decoder: Decoder) throws {
        self.init(rawValue: try decoder.singleValueContainer().decode(String.self))
    }

    public func encode(to encoder: Encoder) throws {
        var value = encoder.singleValueContainer()
        try value.encode(rawValue)
    }
}

public struct ConnectionTool: Codable, Sendable {
    public var name: String
    public var originalName: String
    public var description: String?
    public var inputSchema: JSONValue

    public init(name: String, originalName: String, description: String? = nil, inputSchema: JSONValue) {
        self.name = name
        self.originalName = originalName
        self.description = description
        self.inputSchema = inputSchema
    }

    private enum CodingKeys: String, CodingKey {
        case name = "name"
        case originalName = "original_name"
        case description = "description"
        case inputSchema = "input_schema"
    }
}

public struct AgentInfo: Codable, Sendable {
    public var name: String
    public var type: AgentType
    public var description: String?
    public var icon: String?
    public var defaultModel: ModelRef?

    public init(name: String, type: AgentType, description: String? = nil, icon: String? = nil, defaultModel: ModelRef? = nil) {
        self.name = name
        self.type = type
        self.description = description
        self.icon = icon
        self.defaultModel = defaultModel
    }

    private enum CodingKeys: String, CodingKey {
        case name = "name"
        case type = "type"
        case description = "description"
        case icon = "icon"
        case defaultModel = "default_model"
    }
}

public struct AgentOptionsRequest: Codable, Sendable {
    public var agentName: String
    public var executorID: String?
    public var cwd: String?
    public var selections: [ExternalOptionSelection]?
    public var refresh: Bool?

    public init(agentName: String, executorID: String? = nil, cwd: String? = nil, selections: [ExternalOptionSelection]? = nil, refresh: Bool? = nil) {
        self.agentName = agentName
        self.executorID = executorID
        self.cwd = cwd
        self.selections = selections
        self.refresh = refresh
    }

    private enum CodingKeys: String, CodingKey {
        case agentName = "agent_name"
        case executorID = "executor_id"
        case cwd = "cwd"
        case selections = "selections"
        case refresh = "refresh"
    }
}

public struct AttachBrowserParams: Codable, Sendable {
    public var conversationID: ConversationID
    public var executorID: String
    public var sessionName: String
    public var openURL: String?
    public var config: JSONValue?
    public var quality: Int?

    public init(conversationID: ConversationID, executorID: String, sessionName: String, openURL: String? = nil, config: JSONValue? = nil, quality: Int? = nil) {
        self.conversationID = conversationID
        self.executorID = executorID
        self.sessionName = sessionName
        self.openURL = openURL
        self.config = config
        self.quality = quality
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case executorID = "executor_id"
        case sessionName = "session_name"
        case openURL = "open_url"
        case config = "config"
        case quality = "quality"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.conversationID = try fields.decode(ConversationID.self, forKey: .conversationID)
        self.executorID = try fields.decode(String.self, forKey: .executorID)
        self.sessionName = try fields.decode(String.self, forKey: .sessionName)
        self.openURL = try fields.decodeIfPresent(String.self, forKey: .openURL)
        self.config = fields.contains(.config) ? try fields.decode(JSONValue.self, forKey: .config) : nil
        self.quality = try fields.decodeIfPresent(Int.self, forKey: .quality)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.conversationID, forKey: .conversationID)
        try fields.encode(self.executorID, forKey: .executorID)
        try fields.encode(self.sessionName, forKey: .sessionName)
        try fields.encodeIfPresent(self.openURL, forKey: .openURL)
        try fields.encodeIfPresent(self.config, forKey: .config)
        try fields.encodeIfPresent(self.quality, forKey: .quality)
    }
}

public struct AttachDesktopParams: Codable, Sendable {
    public var executorID: String
    public var protocolVersion: UInt32

    public init(executorID: String, protocolVersion: UInt32) {
        self.executorID = executorID
        self.protocolVersion = protocolVersion
    }

    private enum CodingKeys: String, CodingKey {
        case executorID = "executor_id"
        case protocolVersion = "protocol_version"
    }
}

public enum BrowserAction: RawRepresentable, Codable, Sendable, Equatable {
    case back
    case close
    case forward
    case `open`
    case reload
    case tabClose
    case tabNew
    case tabSelect
    case viewport
    case unknownValue(String)

    public init(rawValue: String) {
        switch rawValue {
        case "back": self = .back
        case "close": self = .close
        case "forward": self = .forward
        case "open": self = .`open`
        case "reload": self = .reload
        case "tab_close": self = .tabClose
        case "tab_new": self = .tabNew
        case "tab_select": self = .tabSelect
        case "viewport": self = .viewport
        default: self = .unknownValue(rawValue)
        }
    }

    public var rawValue: String {
        switch self {
        case .back: "back"
        case .close: "close"
        case .forward: "forward"
        case .`open`: "open"
        case .reload: "reload"
        case .tabClose: "tab_close"
        case .tabNew: "tab_new"
        case .tabSelect: "tab_select"
        case .viewport: "viewport"
        case .unknownValue(let value): value
        }
    }

    public init(from decoder: Decoder) throws {
        self.init(rawValue: try decoder.singleValueContainer().decode(String.self))
    }

    public func encode(to encoder: Encoder) throws {
        var value = encoder.singleValueContainer()
        try value.encode(rawValue)
    }
}

public struct BrowserElementInfo: Codable, Sendable {
    public var url: String
    public var title: String
    public var selector: String
    public var component: String?
    public var text: String
    public var rect: BrowserRect
    public var viewportWidth: Int
    public var viewportHeight: Int

    public init(url: String, title: String, selector: String, component: String? = nil, text: String, rect: BrowserRect, viewportWidth: Int, viewportHeight: Int) {
        self.url = url
        self.title = title
        self.selector = selector
        self.component = component
        self.text = text
        self.rect = rect
        self.viewportWidth = viewportWidth
        self.viewportHeight = viewportHeight
    }

    private enum CodingKeys: String, CodingKey {
        case url = "url"
        case title = "title"
        case selector = "selector"
        case component = "component"
        case text = "text"
        case rect = "rect"
        case viewportWidth = "viewport_width"
        case viewportHeight = "viewport_height"
    }
}

public struct BrowserRect: Codable, Sendable {
    public var x: Double
    public var y: Double
    public var width: Double
    public var height: Double

    public init(x: Double, y: Double, width: Double, height: Double) {
        self.x = x
        self.y = y
        self.width = width
        self.height = height
    }

    private enum CodingKeys: String, CodingKey {
        case x = "x"
        case y = "y"
        case width = "width"
        case height = "height"
    }
}

public struct BrowserSessionInfo: Codable, Sendable {
    public var sessionName: String
    public var enabled: Bool
    public var connected: Bool
    public var screencasting: Bool

    public init(sessionName: String, enabled: Bool, connected: Bool, screencasting: Bool) {
        self.sessionName = sessionName
        self.enabled = enabled
        self.connected = connected
        self.screencasting = screencasting
    }

    private enum CodingKeys: String, CodingKey {
        case sessionName = "session_name"
        case enabled = "enabled"
        case connected = "connected"
        case screencasting = "screencasting"
    }
}

public struct ContextUsage: Codable, Sendable {
    public var window: Int
    public var tokens: Int
    public var source: ContextUsageSource

    public init(window: Int, tokens: Int, source: ContextUsageSource) {
        self.window = window
        self.tokens = tokens
        self.source = source
    }

    private enum CodingKeys: String, CodingKey {
        case window = "window"
        case tokens = "tokens"
        case source = "source"
    }
}

public enum ContextUsageSource: RawRepresentable, Codable, Sendable, Equatable {
    case actual
    case estimated
    case unknown
    case unknownValue(String)

    public init(rawValue: String) {
        switch rawValue {
        case "actual": self = .actual
        case "estimated": self = .estimated
        case "unknown": self = .unknown
        default: self = .unknownValue(rawValue)
        }
    }

    public var rawValue: String {
        switch self {
        case .actual: "actual"
        case .estimated: "estimated"
        case .unknown: "unknown"
        case .unknownValue(let value): value
        }
    }

    public init(from decoder: Decoder) throws {
        self.init(rawValue: try decoder.singleValueContainer().decode(String.self))
    }

    public func encode(to encoder: Encoder) throws {
        var value = encoder.singleValueContainer()
        try value.encode(rawValue)
    }
}

public struct ControlBrowserParams: Codable, Sendable {
    public var conversationID: ConversationID
    public var executorID: String
    public var sessionName: String
    public var action: BrowserAction
    public var tabID: String?
    public var url: String?
    public var width: Int?
    public var height: Int?

    public init(conversationID: ConversationID, executorID: String, sessionName: String, action: BrowserAction, tabID: String? = nil, url: String? = nil, width: Int? = nil, height: Int? = nil) {
        self.conversationID = conversationID
        self.executorID = executorID
        self.sessionName = sessionName
        self.action = action
        self.tabID = tabID
        self.url = url
        self.width = width
        self.height = height
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case executorID = "executor_id"
        case sessionName = "session_name"
        case action = "action"
        case tabID = "tab_id"
        case url = "url"
        case width = "width"
        case height = "height"
    }
}

public struct ExecutorCopyFileRequest: Codable, Sendable {
    public var conversationID: ConversationID?
    public var sourceExecutor: String
    public var sourcePath: String
    public var targetExecutor: String
    public var targetPath: String
    public var cwd: String?
    public var overwrite: Bool?
    public var reportProgress: Bool?

    public init(conversationID: ConversationID? = nil, sourceExecutor: String, sourcePath: String, targetExecutor: String, targetPath: String, cwd: String? = nil, overwrite: Bool? = nil, reportProgress: Bool? = nil) {
        self.conversationID = conversationID
        self.sourceExecutor = sourceExecutor
        self.sourcePath = sourcePath
        self.targetExecutor = targetExecutor
        self.targetPath = targetPath
        self.cwd = cwd
        self.overwrite = overwrite
        self.reportProgress = reportProgress
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case sourceExecutor = "source_executor"
        case sourcePath = "source_path"
        case targetExecutor = "target_executor"
        case targetPath = "target_path"
        case cwd = "cwd"
        case overwrite = "overwrite"
        case reportProgress = "report_progress"
    }
}

public struct ExecutorExecRequest: Codable, Sendable {
    public var conversationID: ConversationID?
    public var executorID: String
    public var cwd: String?
    public var command: String
    public var args: [String]?

    public init(conversationID: ConversationID? = nil, executorID: String, cwd: String? = nil, command: String, args: [String]? = nil) {
        self.conversationID = conversationID
        self.executorID = executorID
        self.cwd = cwd
        self.command = command
        self.args = args
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case executorID = "executor_id"
        case cwd = "cwd"
        case command = "command"
        case args = "args"
    }
}

public struct ExecutorExecResult: Codable, Sendable {
    public var exitCode: Int
    public var stdout: String
    public var stderr: String

    public init(exitCode: Int, stdout: String, stderr: String) {
        self.exitCode = exitCode
        self.stdout = stdout
        self.stderr = stderr
    }

    private enum CodingKeys: String, CodingKey {
        case exitCode = "exit_code"
        case stdout = "stdout"
        case stderr = "stderr"
    }
}

public struct ExternalSessionRequest: Codable, Sendable {
    public var agentName: String
    public var executorID: String?
    public var cwd: String?
    public var externalSessionID: String

    public init(agentName: String, executorID: String? = nil, cwd: String? = nil, externalSessionID: String) {
        self.agentName = agentName
        self.executorID = executorID
        self.cwd = cwd
        self.externalSessionID = externalSessionID
    }

    private enum CodingKeys: String, CodingKey {
        case agentName = "agent_name"
        case executorID = "executor_id"
        case cwd = "cwd"
        case externalSessionID = "external_session_id"
    }
}

public struct ExternalSessionsRequest: Codable, Sendable {
    public var agentName: String
    public var executorID: String?
    public var cwd: String?
    public var query: String?
    public var cursor: String?

    public init(agentName: String, executorID: String? = nil, cwd: String? = nil, query: String? = nil, cursor: String? = nil) {
        self.agentName = agentName
        self.executorID = executorID
        self.cwd = cwd
        self.query = query
        self.cursor = cursor
    }

    private enum CodingKeys: String, CodingKey {
        case agentName = "agent_name"
        case executorID = "executor_id"
        case cwd = "cwd"
        case query = "query"
        case cursor = "cursor"
    }
}

public struct ExternalSessionsResult: Codable, Sendable {
    public var sessions: [ExternalSessionInfo]?
    public var nextCursor: String?

    public init(sessions: [ExternalSessionInfo]? = nil, nextCursor: String? = nil) {
        self.sessions = sessions
        self.nextCursor = nextCursor
    }

    private enum CodingKeys: String, CodingKey {
        case sessions = "sessions"
        case nextCursor = "next_cursor"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.sessions = try fields.decodeIfPresent([ExternalSessionInfo].self, forKey: .sessions)
        self.nextCursor = try fields.decodeIfPresent(String.self, forKey: .nextCursor)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.sessions, forKey: .sessions)
        try fields.encodeIfPresent(self.nextCursor, forKey: .nextCursor)
    }
}

public struct FileEntry: Codable, Sendable {
    public var name: String
    public var isDirectory: Bool

    public init(name: String, isDirectory: Bool) {
        self.name = name
        self.isDirectory = isDirectory
    }

    private enum CodingKeys: String, CodingKey {
        case name = "name"
        case isDirectory = "is_directory"
    }
}

public struct FileImage: Codable, Sendable {
    public var mime: String
    public var data: Data?

    public init(mime: String, data: Data? = nil) {
        self.mime = mime
        self.data = data
    }

    private enum CodingKeys: String, CodingKey {
        case mime = "mime"
        case data = "data"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.mime = try fields.decode(String.self, forKey: .mime)
        self.data = try fields.decodeIfPresent(Data.self, forKey: .data)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.mime, forKey: .mime)
        try fields.encode(self.data, forKey: .data)
    }
}

public struct GitFileChange: Codable, Sendable {
    public var path: String
    public var oldPath: String?
    public var kind: String

    public init(path: String, oldPath: String? = nil, kind: String) {
        self.path = path
        self.oldPath = oldPath
        self.kind = kind
    }

    private enum CodingKeys: String, CodingKey {
        case path = "path"
        case oldPath = "old_path"
        case kind = "kind"
    }
}

public struct GitStatusParams: Codable, Sendable {
    public var location: FileLocation

    public init(location: FileLocation) {
        self.location = location
    }

    private enum CodingKeys: String, CodingKey {
        case location = "location"
    }
}

public struct GitStatusResult: Codable, Sendable {
    public var executorID: String
    public var cwd: String
    public var isRepository: Bool
    public var branch: String
    public var files: [GitFileChange]?

    public init(executorID: String, cwd: String, isRepository: Bool, branch: String, files: [GitFileChange]? = nil) {
        self.executorID = executorID
        self.cwd = cwd
        self.isRepository = isRepository
        self.branch = branch
        self.files = files
    }

    private enum CodingKeys: String, CodingKey {
        case executorID = "executor_id"
        case cwd = "cwd"
        case isRepository = "is_repository"
        case branch = "branch"
        case files = "files"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.executorID = try fields.decode(String.self, forKey: .executorID)
        self.cwd = try fields.decode(String.self, forKey: .cwd)
        self.isRepository = try fields.decode(Bool.self, forKey: .isRepository)
        self.branch = try fields.decode(String.self, forKey: .branch)
        self.files = try fields.decodeIfPresent([GitFileChange].self, forKey: .files)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.executorID, forKey: .executorID)
        try fields.encode(self.cwd, forKey: .cwd)
        try fields.encode(self.isRepository, forKey: .isRepository)
        try fields.encode(self.branch, forKey: .branch)
        try fields.encode(self.files, forKey: .files)
    }
}

public struct ImportSessionRequest: Codable, Sendable {
    public var agentName: String
    public var executorID: String?
    public var cwd: String?
    public var externalSessionID: String
    public var title: String?

    public init(agentName: String, executorID: String? = nil, cwd: String? = nil, externalSessionID: String, title: String? = nil) {
        self.agentName = agentName
        self.executorID = executorID
        self.cwd = cwd
        self.externalSessionID = externalSessionID
        self.title = title
    }

    private enum CodingKeys: String, CodingKey {
        case agentName = "agent_name"
        case executorID = "executor_id"
        case cwd = "cwd"
        case externalSessionID = "external_session_id"
        case title = "title"
    }
}

public struct LastRequestUsage: Codable, Sendable {
    public var modelCallID: ModelCallID
    public var model: ModelRef
    public var usage: TokenUsage
    public var estimatedTokens: Int

    public init(modelCallID: ModelCallID, model: ModelRef, usage: TokenUsage, estimatedTokens: Int) {
        self.modelCallID = modelCallID
        self.model = model
        self.usage = usage
        self.estimatedTokens = estimatedTokens
    }

    private enum CodingKeys: String, CodingKey {
        case modelCallID = "model_call_id"
        case model = "model"
        case usage = "usage"
        case estimatedTokens = "estimated_tokens"
    }
}

public struct ListBrowserSessionsParams: Codable, Sendable {
    public var conversationID: ConversationID
    public var executorID: String

    public init(conversationID: ConversationID, executorID: String) {
        self.conversationID = conversationID
        self.executorID = executorID
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case executorID = "executor_id"
    }
}

public struct ListBrowserSessionsResult: Codable, Sendable {
    public var executorID: String
    public var defaultSessionName: String
    public var sessions: [BrowserSessionInfo]?

    public init(executorID: String, defaultSessionName: String, sessions: [BrowserSessionInfo]? = nil) {
        self.executorID = executorID
        self.defaultSessionName = defaultSessionName
        self.sessions = sessions
    }

    private enum CodingKeys: String, CodingKey {
        case executorID = "executor_id"
        case defaultSessionName = "default_session_name"
        case sessions = "sessions"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.executorID = try fields.decode(String.self, forKey: .executorID)
        self.defaultSessionName = try fields.decode(String.self, forKey: .defaultSessionName)
        self.sessions = try fields.decodeIfPresent([BrowserSessionInfo].self, forKey: .sessions)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.executorID, forKey: .executorID)
        try fields.encode(self.defaultSessionName, forKey: .defaultSessionName)
        try fields.encode(self.sessions, forKey: .sessions)
    }
}

public struct ListFilesParams: Codable, Sendable {
    public var location: FileLocation

    public init(location: FileLocation) {
        self.location = location
    }

    private enum CodingKeys: String, CodingKey {
        case location = "location"
    }
}

public struct ListFilesResult: Codable, Sendable {
    public var executorID: String
    public var cwd: String
    public var entries: [FileEntry]?

    public init(executorID: String, cwd: String, entries: [FileEntry]? = nil) {
        self.executorID = executorID
        self.cwd = cwd
        self.entries = entries
    }

    private enum CodingKeys: String, CodingKey {
        case executorID = "executor_id"
        case cwd = "cwd"
        case entries = "entries"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.executorID = try fields.decode(String.self, forKey: .executorID)
        self.cwd = try fields.decode(String.self, forKey: .cwd)
        self.entries = try fields.decodeIfPresent([FileEntry].self, forKey: .entries)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.executorID, forKey: .executorID)
        try fields.encode(self.cwd, forKey: .cwd)
        try fields.encode(self.entries, forKey: .entries)
    }
}

public struct ModelList: Codable, Sendable {
    public var models: [ModelDefinition?]?
    public var agentDefaultModel: ModelRef?

    public init(models: [ModelDefinition?]? = nil, agentDefaultModel: ModelRef? = nil) {
        self.models = models
        self.agentDefaultModel = agentDefaultModel
    }

    private enum CodingKeys: String, CodingKey {
        case models = "models"
        case agentDefaultModel = "agent_default_model"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.models = try fields.decodeIfPresent([ModelDefinition?].self, forKey: .models)
        self.agentDefaultModel = try fields.decodeIfPresent(ModelRef.self, forKey: .agentDefaultModel)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.models, forKey: .models)
        try fields.encodeIfPresent(self.agentDefaultModel, forKey: .agentDefaultModel)
    }
}

public struct ReadFileParams: Codable, Sendable {
    public var location: FileLocation
    public var ref: String?

    public init(location: FileLocation, ref: String? = nil) {
        self.location = location
        self.ref = ref
    }

    private enum CodingKeys: String, CodingKey {
        case location = "location"
        case ref = "ref"
    }
}

public struct ReadFileResult: Codable, Sendable {
    public var image: FileImage?
    public var executorID: String
    public var cwd: String
    public var readOnly: Bool
    public var content: String
    public var isBinary: Bool
    public var tooLarge: Bool
    public var revision: String

    public init(image: FileImage? = nil, executorID: String, cwd: String, readOnly: Bool, content: String, isBinary: Bool, tooLarge: Bool, revision: String) {
        self.image = image
        self.executorID = executorID
        self.cwd = cwd
        self.readOnly = readOnly
        self.content = content
        self.isBinary = isBinary
        self.tooLarge = tooLarge
        self.revision = revision
    }

    private enum CodingKeys: String, CodingKey {
        case image = "image"
        case executorID = "executor_id"
        case cwd = "cwd"
        case readOnly = "read_only"
        case content = "content"
        case isBinary = "is_binary"
        case tooLarge = "too_large"
        case revision = "revision"
    }
}

public struct RunningConversations: Codable, Sendable {
    public var conversationIDs: [ConversationID]?

    public init(conversationIDs: [ConversationID]? = nil) {
        self.conversationIDs = conversationIDs
    }

    private enum CodingKeys: String, CodingKey {
        case conversationIDs = "conversation_ids"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.conversationIDs = try fields.decodeIfPresent([ConversationID].self, forKey: .conversationIDs)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.conversationIDs, forKey: .conversationIDs)
    }
}

public struct SessionContextUsage: Codable, Sendable {
    public var window: Int
    public var thresholdTokens: Int
    public var nextRequest: ContextUsage
    public var lastRequest: LastRequestUsage?
    public var systemTokens: Int
    public var toolTokens: Int
    public var items: [ItemTokens]?

    public init(window: Int, thresholdTokens: Int, nextRequest: ContextUsage, lastRequest: LastRequestUsage? = nil, systemTokens: Int, toolTokens: Int, items: [ItemTokens]? = nil) {
        self.window = window
        self.thresholdTokens = thresholdTokens
        self.nextRequest = nextRequest
        self.lastRequest = lastRequest
        self.systemTokens = systemTokens
        self.toolTokens = toolTokens
        self.items = items
    }

    private enum CodingKeys: String, CodingKey {
        case window = "window"
        case thresholdTokens = "threshold_tokens"
        case nextRequest = "next_request"
        case lastRequest = "last_request"
        case systemTokens = "system_tokens"
        case toolTokens = "tool_tokens"
        case items = "items"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.window = try fields.decode(Int.self, forKey: .window)
        self.thresholdTokens = try fields.decode(Int.self, forKey: .thresholdTokens)
        self.nextRequest = try fields.decode(ContextUsage.self, forKey: .nextRequest)
        self.lastRequest = try fields.decodeIfPresent(LastRequestUsage.self, forKey: .lastRequest)
        self.systemTokens = try fields.decode(Int.self, forKey: .systemTokens)
        self.toolTokens = try fields.decode(Int.self, forKey: .toolTokens)
        self.items = try fields.decodeIfPresent([ItemTokens].self, forKey: .items)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.window, forKey: .window)
        try fields.encode(self.thresholdTokens, forKey: .thresholdTokens)
        try fields.encode(self.nextRequest, forKey: .nextRequest)
        try fields.encodeIfPresent(self.lastRequest, forKey: .lastRequest)
        try fields.encode(self.systemTokens, forKey: .systemTokens)
        try fields.encode(self.toolTokens, forKey: .toolTokens)
        try fields.encode(self.items, forKey: .items)
    }
}

public struct SessionRuntimeInfo: Codable, Sendable {
    public var session: Session
    public var state: SessionState
    public var activeTurnID: TurnID?
    public var lastTurnID: TurnID?
    public var lastTurnStatus: TurnStatus?
    public var activeTurnModel: ModelSelection?
    public var context: ContextUsage
    public var usage: TokenUsage

    public init(session: Session, state: SessionState, activeTurnID: TurnID? = nil, lastTurnID: TurnID? = nil, lastTurnStatus: TurnStatus? = nil, activeTurnModel: ModelSelection? = nil, context: ContextUsage, usage: TokenUsage) {
        self.session = session
        self.state = state
        self.activeTurnID = activeTurnID
        self.lastTurnID = lastTurnID
        self.lastTurnStatus = lastTurnStatus
        self.activeTurnModel = activeTurnModel
        self.context = context
        self.usage = usage
    }

    private enum CodingKeys: String, CodingKey {
        case session = "session"
        case state = "state"
        case activeTurnID = "active_turn_id"
        case lastTurnID = "last_turn_id"
        case lastTurnStatus = "last_turn_status"
        case activeTurnModel = "active_turn_model"
        case context = "context"
        case usage = "usage"
    }
}

public struct SetDefinitionsResult: Codable, Sendable {
    public var pendingConversationIDs: [ConversationID]?

    public init(pendingConversationIDs: [ConversationID]? = nil) {
        self.pendingConversationIDs = pendingConversationIDs
    }

    private enum CodingKeys: String, CodingKey {
        case pendingConversationIDs = "pending_conversation_ids"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.pendingConversationIDs = try fields.decodeIfPresent([ConversationID].self, forKey: .pendingConversationIDs)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.pendingConversationIDs, forKey: .pendingConversationIDs)
    }
}

public struct WriteFileParams: Codable, Sendable {
    public var location: FileLocation
    public var content: String
    public var baseRevision: String

    public init(location: FileLocation, content: String, baseRevision: String) {
        self.location = location
        self.content = content
        self.baseRevision = baseRevision
    }

    private enum CodingKeys: String, CodingKey {
        case location = "location"
        case content = "content"
        case baseRevision = "base_revision"
    }
}

public struct WriteFileResult: Codable, Sendable {
    public var revision: String

    public init(revision: String) {
        self.revision = revision
    }

    private enum CodingKeys: String, CodingKey {
        case revision = "revision"
    }
}

public struct AgentNameParams: Codable, Sendable {
    public var name: String

    public init(name: String) {
        self.name = name
    }

    private enum CodingKeys: String, CodingKey {
        case name = "name"
    }
}

public struct AppendContextItemsParams: Codable, Sendable {
    public var conversationID: ConversationID
    public var items: [Item?]?

    public init(conversationID: ConversationID, items: [Item?]? = nil) {
        self.conversationID = conversationID
        self.items = items
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case items = "items"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.conversationID = try fields.decode(ConversationID.self, forKey: .conversationID)
        self.items = try fields.decodeIfPresent([Item?].self, forKey: .items)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.conversationID, forKey: .conversationID)
        try fields.encode(self.items, forKey: .items)
    }
}

public struct BrowserAttachResult: Codable, Sendable {
    public var attachmentID: String
    public var streamID: UInt32

    public init(attachmentID: String, streamID: UInt32) {
        self.attachmentID = attachmentID
        self.streamID = streamID
    }

    private enum CodingKeys: String, CodingKey {
        case attachmentID = "attachment_id"
        case streamID = "stream_id"
    }
}

public struct BrowserClosedParams: Codable, Sendable {
    public var attachmentID: String
    public var reason: String

    public init(attachmentID: String, reason: String) {
        self.attachmentID = attachmentID
        self.reason = reason
    }

    private enum CodingKeys: String, CodingKey {
        case attachmentID = "attachment_id"
        case reason = "reason"
    }
}

public struct BrowserDetachParams: Codable, Sendable {
    public var attachmentID: String

    public init(attachmentID: String) {
        self.attachmentID = attachmentID
    }

    private enum CodingKeys: String, CodingKey {
        case attachmentID = "attachment_id"
    }
}

public struct BrowserMessageParams: Codable, Sendable {
    public var attachmentID: String
    public var payload: JSONValue

    public init(attachmentID: String, payload: JSONValue) {
        self.attachmentID = attachmentID
        self.payload = payload
    }

    private enum CodingKeys: String, CodingKey {
        case attachmentID = "attachment_id"
        case payload = "payload"
    }
}

public struct BrowserPickParams: Codable, Sendable {
    public var attachmentID: String
    public var x: Int
    public var y: Int

    public init(attachmentID: String, x: Int, y: Int) {
        self.attachmentID = attachmentID
        self.x = x
        self.y = y
    }

    private enum CodingKeys: String, CodingKey {
        case attachmentID = "attachment_id"
        case x = "x"
        case y = "y"
    }
}

public struct CallExecutorToolParams: Codable, Sendable {
    public var conversationID: ConversationID
    public var sourceSessionID: SessionID?
    public var name: String
    public var arguments: JSONValue?

    public init(conversationID: ConversationID, sourceSessionID: SessionID? = nil, name: String, arguments: JSONValue? = nil) {
        self.conversationID = conversationID
        self.sourceSessionID = sourceSessionID
        self.name = name
        self.arguments = arguments
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case sourceSessionID = "source_session_id"
        case name = "name"
        case arguments = "arguments"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.conversationID = try fields.decode(ConversationID.self, forKey: .conversationID)
        self.sourceSessionID = try fields.decodeIfPresent(SessionID.self, forKey: .sourceSessionID)
        self.name = try fields.decode(String.self, forKey: .name)
        self.arguments = fields.contains(.arguments) ? try fields.decode(JSONValue.self, forKey: .arguments) : nil
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.conversationID, forKey: .conversationID)
        try fields.encodeIfPresent(self.sourceSessionID, forKey: .sourceSessionID)
        try fields.encode(self.name, forKey: .name)
        try fields.encodeIfPresent(self.arguments, forKey: .arguments)
    }
}

public struct ClientInfo: Codable, Sendable {
    public var name: String
    public var version: String?

    public init(name: String, version: String? = nil) {
        self.name = name
        self.version = version
    }

    private enum CodingKeys: String, CodingKey {
        case name = "name"
        case version = "version"
    }
}

public struct ClientMCPClosedParams: Codable, Sendable {
    public var streamID: String
    public var error: String?

    public init(streamID: String, error: String? = nil) {
        self.streamID = streamID
        self.error = error
    }

    private enum CodingKeys: String, CodingKey {
        case streamID = "stream_id"
        case error = "error"
    }
}

public struct ClientMCPConnectParams: Codable, Sendable {
    public var streamID: String
    public var serverID: String

    public init(streamID: String, serverID: String) {
        self.streamID = streamID
        self.serverID = serverID
    }

    private enum CodingKeys: String, CodingKey {
        case streamID = "stream_id"
        case serverID = "server_id"
    }
}

public struct ClientMCPDisconnectParams: Codable, Sendable {
    public var streamID: String

    public init(streamID: String) {
        self.streamID = streamID
    }

    private enum CodingKeys: String, CodingKey {
        case streamID = "stream_id"
    }
}

public struct ClientMCPMessageParams: Codable, Sendable {
    public var streamID: String
    public var message: JSONValue

    public init(streamID: String, message: JSONValue) {
        self.streamID = streamID
        self.message = message
    }

    private enum CodingKeys: String, CodingKey {
        case streamID = "stream_id"
        case message = "message"
    }
}

public struct CompactContextResult: Codable, Sendable {
    public var turnID: TurnID

    public init(turnID: TurnID) {
        self.turnID = turnID
    }

    private enum CodingKeys: String, CodingKey {
        case turnID = "turn_id"
    }
}

public struct ConversationParams: Codable, Sendable {
    public var conversationID: ConversationID

    public init(conversationID: ConversationID) {
        self.conversationID = conversationID
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
    }
}

public struct ConversationResult: Codable, Sendable {
    public var conversation: Conversation

    public init(conversation: Conversation) {
        self.conversation = conversation
    }

    private enum CodingKeys: String, CodingKey {
        case conversation = "conversation"
    }
}

public struct ConversationTitleUpdatedParams: Codable, Sendable {
    public var conversationID: ConversationID
    public var sessionID: SessionID
    public var subscription: SubscriptionKind
    public var title: String

    public init(conversationID: ConversationID, sessionID: SessionID, subscription: SubscriptionKind, title: String) {
        self.conversationID = conversationID
        self.sessionID = sessionID
        self.subscription = subscription
        self.title = title
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case sessionID = "session_id"
        case subscription = "subscription"
        case title = "title"
    }
}

public struct CreateConversationParams: Codable, Sendable {
    public var conversationID: ConversationID?
    public var initialOptions: [ExternalOptionSelection]?
    public var agentName: String
    public var model: ModelSelection?
    public var executorSettings: ExecutorSettings
    public var environment: [String]?
    public var ephemeral: Bool?
    public var withoutExecutors: Bool?

    public init(conversationID: ConversationID? = nil, initialOptions: [ExternalOptionSelection]? = nil, agentName: String, model: ModelSelection? = nil, executorSettings: ExecutorSettings, environment: [String]? = nil, ephemeral: Bool? = nil, withoutExecutors: Bool? = nil) {
        self.conversationID = conversationID
        self.initialOptions = initialOptions
        self.agentName = agentName
        self.model = model
        self.executorSettings = executorSettings
        self.environment = environment
        self.ephemeral = ephemeral
        self.withoutExecutors = withoutExecutors
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case initialOptions = "initial_options"
        case agentName = "agent_name"
        case model = "model"
        case executorSettings = "executor_settings"
        case environment = "environment"
        case ephemeral = "ephemeral"
        case withoutExecutors = "without_executors"
    }
}

public struct DeleteExecutorParams: Codable, Sendable {
    public var executorID: String

    public init(executorID: String) {
        self.executorID = executorID
    }

    private enum CodingKeys: String, CodingKey {
        case executorID = "executor_id"
    }
}

public struct DesktopAttachResult: Codable, Sendable {
    public var streamID: UInt32
    public var desktopID: String

    public init(streamID: UInt32, desktopID: String) {
        self.streamID = streamID
        self.desktopID = desktopID
    }

    private enum CodingKeys: String, CodingKey {
        case streamID = "stream_id"
        case desktopID = "desktop_id"
    }
}

public struct DesktopClosedParams: Codable, Sendable {
    public var streamID: UInt32
    public var error: DesktopError

    public init(streamID: UInt32, error: DesktopError) {
        self.streamID = streamID
        self.error = error
    }

    private enum CodingKeys: String, CodingKey {
        case streamID = "stream_id"
        case error = "error"
    }
}

public struct DesktopDetachParams: Codable, Sendable {
    public var streamID: UInt32

    public init(streamID: UInt32) {
        self.streamID = streamID
    }

    private enum CodingKeys: String, CodingKey {
        case streamID = "stream_id"
    }
}

public struct DesktopHostVersionMismatchParams: Codable, Sendable {
    public var streamID: UInt32
    public var envdVersion: String
    public var serveVersion: String
    public var upgradeCommand: String?

    public init(streamID: UInt32, envdVersion: String, serveVersion: String, upgradeCommand: String? = nil) {
        self.streamID = streamID
        self.envdVersion = envdVersion
        self.serveVersion = serveVersion
        self.upgradeCommand = upgradeCommand
    }

    private enum CodingKeys: String, CodingKey {
        case streamID = "stream_id"
        case envdVersion = "envd_version"
        case serveVersion = "serve_version"
        case upgradeCommand = "upgrade_command"
    }
}

public struct EmptyParams: Codable, Sendable {
    public init() {}
}

public struct EmptyResult: Codable, Sendable {
    public init() {}
}

public struct ExecutorCopyFileProgressParams: Codable, Sendable {
    public var bytes: Int64
    public var total: Int64

    public init(bytes: Int64, total: Int64) {
        self.bytes = bytes
        self.total = total
    }

    private enum CodingKeys: String, CodingKey {
        case bytes = "bytes"
        case total = "total"
    }
}

public struct ExecutorStatusParams: Codable, Sendable {
    public var executorID: String

    public init(executorID: String) {
        self.executorID = executorID
    }

    private enum CodingKeys: String, CodingKey {
        case executorID = "executor_id"
    }
}

public struct ExecutorStatusUpdatedParams: Codable, Sendable {
    public var executorID: String
    public var status: EnvdStatus

    public init(executorID: String, status: EnvdStatus) {
        self.executorID = executorID
        self.status = status
    }

    private enum CodingKeys: String, CodingKey {
        case executorID = "executor_id"
        case status = "status"
    }
}

public struct ForkConversationParams: Codable, Sendable {
    public var sourceSessionID: SessionID?
    public var conversationID: ConversationID
    public var beforeTurnID: TurnID?
    public var lastTurnID: TurnID?
    public var agentName: String?
    public var initialOptions: [ExternalOptionSelection]?
    public var model: ModelSelection?
    public var executorSettings: ExecutorSettings
    public var environment: [String]?
    public var ephemeral: Bool?

    public init(sourceSessionID: SessionID? = nil, conversationID: ConversationID, beforeTurnID: TurnID? = nil, lastTurnID: TurnID? = nil, agentName: String? = nil, initialOptions: [ExternalOptionSelection]? = nil, model: ModelSelection? = nil, executorSettings: ExecutorSettings, environment: [String]? = nil, ephemeral: Bool? = nil) {
        self.sourceSessionID = sourceSessionID
        self.conversationID = conversationID
        self.beforeTurnID = beforeTurnID
        self.lastTurnID = lastTurnID
        self.agentName = agentName
        self.initialOptions = initialOptions
        self.model = model
        self.executorSettings = executorSettings
        self.environment = environment
        self.ephemeral = ephemeral
    }

    private enum CodingKeys: String, CodingKey {
        case sourceSessionID = "source_session_id"
        case conversationID = "conversation_id"
        case beforeTurnID = "before_turn_id"
        case lastTurnID = "last_turn_id"
        case agentName = "agent_name"
        case initialOptions = "initial_options"
        case model = "model"
        case executorSettings = "executor_settings"
        case environment = "environment"
        case ephemeral = "ephemeral"
    }
}

public struct GetExecutorConnectCommandsParams: Codable, Sendable {
    public var executorID: String
    public var serverURL: String

    public init(executorID: String, serverURL: String) {
        self.executorID = executorID
        self.serverURL = serverURL
    }

    private enum CodingKeys: String, CodingKey {
        case executorID = "executor_id"
        case serverURL = "server_url"
    }
}

public struct GetExecutorConnectCommandsResult: Codable, Sendable {
    public var link: String
    public var isLoopback: Bool
    public var options: [ExecutorConnectOption]?

    public init(link: String, isLoopback: Bool, options: [ExecutorConnectOption]? = nil) {
        self.link = link
        self.isLoopback = isLoopback
        self.options = options
    }

    private enum CodingKeys: String, CodingKey {
        case link = "link"
        case isLoopback = "is_loopback"
        case options = "options"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.link = try fields.decode(String.self, forKey: .link)
        self.isLoopback = try fields.decode(Bool.self, forKey: .isLoopback)
        self.options = try fields.decodeIfPresent([ExecutorConnectOption].self, forKey: .options)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.link, forKey: .link)
        try fields.encode(self.isLoopback, forKey: .isLoopback)
        try fields.encode(self.options, forKey: .options)
    }
}

public struct GetSessionParams: Codable, Sendable {
    public var sessionID: SessionID

    public init(sessionID: SessionID) {
        self.sessionID = sessionID
    }

    private enum CodingKeys: String, CodingKey {
        case sessionID = "session_id"
    }
}

public struct GetSkillParams: Codable, Sendable {
    public var file: String?
    public var name: String
    public var conversationID: ConversationID?
    public var agentName: String?
    public var executorSettings: ExecutorSettings?

    public init(file: String? = nil, name: String, conversationID: ConversationID? = nil, agentName: String? = nil, executorSettings: ExecutorSettings? = nil) {
        self.file = file
        self.name = name
        self.conversationID = conversationID
        self.agentName = agentName
        self.executorSettings = executorSettings
    }

    private enum CodingKeys: String, CodingKey {
        case file = "file"
        case name = "name"
        case conversationID = "conversation_id"
        case agentName = "agent_name"
        case executorSettings = "executor_settings"
    }
}

public struct GetSkillResult: Codable, Sendable {
    public var content: String

    public init(content: String) {
        self.content = content
    }

    private enum CodingKeys: String, CodingKey {
        case content = "content"
    }
}

public struct GetTurnsParams: Codable, Sendable {
    public var conversationID: ConversationID
    public var sessionID: SessionID
    public var turnIDs: [TurnID]?

    public init(conversationID: ConversationID, sessionID: SessionID, turnIDs: [TurnID]? = nil) {
        self.conversationID = conversationID
        self.sessionID = sessionID
        self.turnIDs = turnIDs
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case sessionID = "session_id"
        case turnIDs = "turn_ids"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.conversationID = try fields.decode(ConversationID.self, forKey: .conversationID)
        self.sessionID = try fields.decode(SessionID.self, forKey: .sessionID)
        self.turnIDs = try fields.decodeIfPresent([TurnID].self, forKey: .turnIDs)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.conversationID, forKey: .conversationID)
        try fields.encode(self.sessionID, forKey: .sessionID)
        try fields.encode(self.turnIDs, forKey: .turnIDs)
    }
}

public struct GetTurnsResult: Codable, Sendable {
    public var turns: [Turn]?

    public init(turns: [Turn]? = nil) {
        self.turns = turns
    }

    private enum CodingKeys: String, CodingKey {
        case turns = "turns"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.turns = try fields.decodeIfPresent([Turn].self, forKey: .turns)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.turns, forKey: .turns)
    }
}

public struct GetWorldResult: Codable, Sendable {
    public var settings: WorldSettings
    public var running: WorldRunning

    public init(settings: WorldSettings, running: WorldRunning) {
        self.settings = settings
        self.running = running
    }

    private enum CodingKeys: String, CodingKey {
        case settings = "settings"
        case running = "running"
    }
}

public struct HookRunParams: Codable, Sendable {
    public var conversationID: ConversationID
    public var sessionID: SessionID
    public var subscription: SubscriptionKind
    public var turnID: TurnID
    public var hookRun: HookRun?

    public init(conversationID: ConversationID, sessionID: SessionID, subscription: SubscriptionKind, turnID: TurnID, hookRun: HookRun? = nil) {
        self.conversationID = conversationID
        self.sessionID = sessionID
        self.subscription = subscription
        self.turnID = turnID
        self.hookRun = hookRun
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case sessionID = "session_id"
        case subscription = "subscription"
        case turnID = "turn_id"
        case hookRun = "hook_run"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.conversationID = try fields.decode(ConversationID.self, forKey: .conversationID)
        self.sessionID = try fields.decode(SessionID.self, forKey: .sessionID)
        self.subscription = try fields.decode(SubscriptionKind.self, forKey: .subscription)
        self.turnID = try fields.decode(TurnID.self, forKey: .turnID)
        self.hookRun = try fields.decodeIfPresent(HookRun.self, forKey: .hookRun)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.conversationID, forKey: .conversationID)
        try fields.encode(self.sessionID, forKey: .sessionID)
        try fields.encode(self.subscription, forKey: .subscription)
        try fields.encode(self.turnID, forKey: .turnID)
        try fields.encode(self.hookRun, forKey: .hookRun)
    }
}

public struct InitializeParams: Codable, Sendable {
    public var clientInfo: ClientInfo
    public var protocolVersion: String

    public init(clientInfo: ClientInfo, protocolVersion: String) {
        self.clientInfo = clientInfo
        self.protocolVersion = protocolVersion
    }

    private enum CodingKeys: String, CodingKey {
        case clientInfo = "client_info"
        case protocolVersion = "protocol_version"
    }
}

public struct InitializeResult: Codable, Sendable {
    public var serverInfo: ServerInfo
    public var protocolVersion: String
    public var serverID: String

    public init(serverInfo: ServerInfo, protocolVersion: String, serverID: String) {
        self.serverInfo = serverInfo
        self.protocolVersion = protocolVersion
        self.serverID = serverID
    }

    private enum CodingKeys: String, CodingKey {
        case serverInfo = "server_info"
        case protocolVersion = "protocol_version"
        case serverID = "server_id"
    }
}

public struct InterruptTurnResult: Codable, Sendable {
    public var turnID: TurnID?

    public init(turnID: TurnID? = nil) {
        self.turnID = turnID
    }

    private enum CodingKeys: String, CodingKey {
        case turnID = "turn_id"
    }
}

public struct InterruptTurnWithInputParams: Codable, Sendable {
    public var conversationID: ConversationID
    public var itemID: ItemID
    public var turnID: TurnID

    public init(conversationID: ConversationID, itemID: ItemID, turnID: TurnID) {
        self.conversationID = conversationID
        self.itemID = itemID
        self.turnID = turnID
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case itemID = "item_id"
        case turnID = "turn_id"
    }
}

public struct ItemEventParams: Codable, Sendable {
    public var conversationID: ConversationID
    public var sessionID: SessionID
    public var subscription: SubscriptionKind
    public var turnID: TurnID
    public var itemIndex: Int
    public var item: Item?
    public var delta: AgentItemDelta?
    public var toolProgress: AgentToolProgress?

    public init(conversationID: ConversationID, sessionID: SessionID, subscription: SubscriptionKind, turnID: TurnID, itemIndex: Int, item: Item? = nil, delta: AgentItemDelta? = nil, toolProgress: AgentToolProgress? = nil) {
        self.conversationID = conversationID
        self.sessionID = sessionID
        self.subscription = subscription
        self.turnID = turnID
        self.itemIndex = itemIndex
        self.item = item
        self.delta = delta
        self.toolProgress = toolProgress
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case sessionID = "session_id"
        case subscription = "subscription"
        case turnID = "turn_id"
        case itemIndex = "item_index"
        case item = "item"
        case delta = "delta"
        case toolProgress = "tool_progress"
    }
}

public struct ItemsSavedParams: Codable, Sendable {
    public var conversationID: ConversationID
    public var sessionID: SessionID
    public var subscription: SubscriptionKind
    public var turnID: TurnID
    public var items: [LoggedItem]?

    public init(conversationID: ConversationID, sessionID: SessionID, subscription: SubscriptionKind, turnID: TurnID, items: [LoggedItem]? = nil) {
        self.conversationID = conversationID
        self.sessionID = sessionID
        self.subscription = subscription
        self.turnID = turnID
        self.items = items
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case sessionID = "session_id"
        case subscription = "subscription"
        case turnID = "turn_id"
        case items = "items"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.conversationID = try fields.decode(ConversationID.self, forKey: .conversationID)
        self.sessionID = try fields.decode(SessionID.self, forKey: .sessionID)
        self.subscription = try fields.decode(SubscriptionKind.self, forKey: .subscription)
        self.turnID = try fields.decode(TurnID.self, forKey: .turnID)
        self.items = try fields.decodeIfPresent([LoggedItem].self, forKey: .items)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.conversationID, forKey: .conversationID)
        try fields.encode(self.sessionID, forKey: .sessionID)
        try fields.encode(self.subscription, forKey: .subscription)
        try fields.encode(self.turnID, forKey: .turnID)
        try fields.encode(self.items, forKey: .items)
    }
}

public struct JSONRPCError: Codable, Sendable {
    public var code: Int
    public var message: String
    public var data: JSONRPCErrorData?

    public init(code: Int, message: String, data: JSONRPCErrorData? = nil) {
        self.code = code
        self.message = message
        self.data = data
    }

    private enum CodingKeys: String, CodingKey {
        case code = "code"
        case message = "message"
        case data = "data"
    }
}

public struct JSONRPCErrorData: Codable, Sendable {
    public var code: String

    public init(code: String) {
        self.code = code
    }

    private enum CodingKeys: String, CodingKey {
        case code = "code"
    }
}

public struct JSONRPCMessage: Codable, Sendable {
    public var id: JSONValue?
    public var method: String?
    public var params: JSONValue?
    public var result: JSONValue?
    public var error: JSONRPCError?

    public init(id: JSONValue? = nil, method: String? = nil, params: JSONValue? = nil, result: JSONValue? = nil, error: JSONRPCError? = nil) {
        self.id = id
        self.method = method
        self.params = params
        self.result = result
        self.error = error
    }

    private enum CodingKeys: String, CodingKey {
        case id = "id"
        case method = "method"
        case params = "params"
        case result = "result"
        case error = "error"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.id = fields.contains(.id) ? try fields.decode(JSONValue.self, forKey: .id) : nil
        self.method = try fields.decodeIfPresent(String.self, forKey: .method)
        self.params = fields.contains(.params) ? try fields.decode(JSONValue.self, forKey: .params) : nil
        self.result = fields.contains(.result) ? try fields.decode(JSONValue.self, forKey: .result) : nil
        self.error = try fields.decodeIfPresent(JSONRPCError.self, forKey: .error)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encodeIfPresent(self.id, forKey: .id)
        try fields.encodeIfPresent(self.method, forKey: .method)
        try fields.encodeIfPresent(self.params, forKey: .params)
        try fields.encodeIfPresent(self.result, forKey: .result)
        try fields.encodeIfPresent(self.error, forKey: .error)
    }
}

public struct JSONRPCRequest: Codable, Sendable {
    public var id: JSONValue
    public var method: String
    public var params: JSONValue

    public init(id: JSONValue, method: String, params: JSONValue) {
        self.id = id
        self.method = method
        self.params = params
    }

    private enum CodingKeys: String, CodingKey {
        case id = "id"
        case method = "method"
        case params = "params"
    }
}

public struct JoinDesktopParams: Codable, Sendable {
    public var desktopID: String

    public init(desktopID: String) {
        self.desktopID = desktopID
    }

    private enum CodingKeys: String, CodingKey {
        case desktopID = "desktop_id"
    }
}

public struct ListAgentPresetsResult: Codable, Sendable {
    public var presets: [AgentPreset]?

    public init(presets: [AgentPreset]? = nil) {
        self.presets = presets
    }

    private enum CodingKeys: String, CodingKey {
        case presets = "presets"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.presets = try fields.decodeIfPresent([AgentPreset].self, forKey: .presets)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.presets, forKey: .presets)
    }
}

public struct ListAgentsResult: Codable, Sendable {
    public var agents: [AgentInfo]?

    public init(agents: [AgentInfo]? = nil) {
        self.agents = agents
    }

    private enum CodingKeys: String, CodingKey {
        case agents = "agents"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.agents = try fields.decodeIfPresent([AgentInfo].self, forKey: .agents)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.agents, forKey: .agents)
    }
}

public struct ListCatalogProvidersResult: Codable, Sendable {
    public var providers: [CatalogProvider]?

    public init(providers: [CatalogProvider]? = nil) {
        self.providers = providers
    }

    private enum CodingKeys: String, CodingKey {
        case providers = "providers"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.providers = try fields.decodeIfPresent([CatalogProvider].self, forKey: .providers)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.providers, forKey: .providers)
    }
}

public struct ListConversationsParams: Codable, Sendable {
    public var directories: [String]?
    public var project: ProjectParams?
    public var searchTerm: String?
    public var source: String?
    public var order: Order?
    public var cursor: RecordCursorConversationID?
    public var limit: Int?
    public var archived: Bool?

    public init(directories: [String]? = nil, project: ProjectParams? = nil, searchTerm: String? = nil, source: String? = nil, order: Order? = nil, cursor: RecordCursorConversationID? = nil, limit: Int? = nil, archived: Bool? = nil) {
        self.directories = directories
        self.project = project
        self.searchTerm = searchTerm
        self.source = source
        self.order = order
        self.cursor = cursor
        self.limit = limit
        self.archived = archived
    }

    private enum CodingKeys: String, CodingKey {
        case directories = "directories"
        case project = "project"
        case searchTerm = "search_term"
        case source = "source"
        case order = "order"
        case cursor = "cursor"
        case limit = "limit"
        case archived = "archived"
    }
}

public struct ListConversationsResult: Codable, Sendable {
    public var conversations: [ConversationListEntry]?
    public var nextCursor: RecordCursorConversationID?

    public init(conversations: [ConversationListEntry]? = nil, nextCursor: RecordCursorConversationID? = nil) {
        self.conversations = conversations
        self.nextCursor = nextCursor
    }

    private enum CodingKeys: String, CodingKey {
        case conversations = "conversations"
        case nextCursor = "next_cursor"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.conversations = try fields.decodeIfPresent([ConversationListEntry].self, forKey: .conversations)
        self.nextCursor = try fields.decodeIfPresent(RecordCursorConversationID.self, forKey: .nextCursor)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.conversations, forKey: .conversations)
        try fields.encodeIfPresent(self.nextCursor, forKey: .nextCursor)
    }
}

public struct ListDirectoriesParams: Codable, Sendable {
    public var executorID: String
    public var directory: String
    public var baseDirectory: String?

    public init(executorID: String, directory: String, baseDirectory: String? = nil) {
        self.executorID = executorID
        self.directory = directory
        self.baseDirectory = baseDirectory
    }

    private enum CodingKeys: String, CodingKey {
        case executorID = "executor_id"
        case directory = "directory"
        case baseDirectory = "base_directory"
    }
}

public struct ListExecutorConfigsResult: Codable, Sendable {
    public var executors: [ExecutorConfig]?
    public var localDesktop: DesktopConfig?

    public init(executors: [ExecutorConfig]? = nil, localDesktop: DesktopConfig? = nil) {
        self.executors = executors
        self.localDesktop = localDesktop
    }

    private enum CodingKeys: String, CodingKey {
        case executors = "executors"
        case localDesktop = "local_desktop"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.executors = try fields.decodeIfPresent([ExecutorConfig].self, forKey: .executors)
        self.localDesktop = try fields.decodeIfPresent(DesktopConfig.self, forKey: .localDesktop)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.executors, forKey: .executors)
        try fields.encodeIfPresent(self.localDesktop, forKey: .localDesktop)
    }
}

public struct ListExecutorsParams: Codable, Sendable {
    public var refreshTools: Bool?
    public var conversationID: ConversationID?

    public init(refreshTools: Bool? = nil, conversationID: ConversationID? = nil) {
        self.refreshTools = refreshTools
        self.conversationID = conversationID
    }

    private enum CodingKeys: String, CodingKey {
        case refreshTools = "refresh_tools"
        case conversationID = "conversation_id"
    }
}

public struct ListExecutorsResult: Codable, Sendable {
    public var defaultExecutorID: String?
    public var executors: [ExecutorDetails]?

    public init(defaultExecutorID: String? = nil, executors: [ExecutorDetails]? = nil) {
        self.defaultExecutorID = defaultExecutorID
        self.executors = executors
    }

    private enum CodingKeys: String, CodingKey {
        case defaultExecutorID = "default_executor_id"
        case executors = "executors"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.defaultExecutorID = try fields.decodeIfPresent(String.self, forKey: .defaultExecutorID)
        self.executors = try fields.decodeIfPresent([ExecutorDetails].self, forKey: .executors)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encodeIfPresent(self.defaultExecutorID, forKey: .defaultExecutorID)
        try fields.encode(self.executors, forKey: .executors)
    }
}

public struct ListHooksResult: Codable, Sendable {
    public var hooks: [HookInfo?]?

    public init(hooks: [HookInfo?]? = nil) {
        self.hooks = hooks
    }

    private enum CodingKeys: String, CodingKey {
        case hooks = "hooks"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.hooks = try fields.decodeIfPresent([HookInfo?].self, forKey: .hooks)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.hooks, forKey: .hooks)
    }
}

public struct ListItemsParams: Codable, Sendable {
    public var conversationID: ConversationID
    public var sessionID: SessionID
    public var order: Direction?
    public var cursor: Ordinal?
    public var limit: Int?

    public init(conversationID: ConversationID, sessionID: SessionID, order: Direction? = nil, cursor: Ordinal? = nil, limit: Int? = nil) {
        self.conversationID = conversationID
        self.sessionID = sessionID
        self.order = order
        self.cursor = cursor
        self.limit = limit
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case sessionID = "session_id"
        case order = "order"
        case cursor = "cursor"
        case limit = "limit"
    }
}

public struct ListItemsResult: Codable, Sendable {
    public var items: [LoggedItem]?
    public var nextCursor: Ordinal?

    public init(items: [LoggedItem]? = nil, nextCursor: Ordinal? = nil) {
        self.items = items
        self.nextCursor = nextCursor
    }

    private enum CodingKeys: String, CodingKey {
        case items = "items"
        case nextCursor = "next_cursor"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.items = try fields.decodeIfPresent([LoggedItem].self, forKey: .items)
        self.nextCursor = try fields.decodeIfPresent(Ordinal.self, forKey: .nextCursor)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.items, forKey: .items)
        try fields.encodeIfPresent(self.nextCursor, forKey: .nextCursor)
    }
}

public struct ListMCPServersResult: Codable, Sendable {
    public var servers: [MCPServerInfo]?

    public init(servers: [MCPServerInfo]? = nil) {
        self.servers = servers
    }

    private enum CodingKeys: String, CodingKey {
        case servers = "servers"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.servers = try fields.decodeIfPresent([MCPServerInfo].self, forKey: .servers)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.servers, forKey: .servers)
    }
}

public struct ListModelsParams: Codable, Sendable {
    public var agentName: String?
    public var conversationID: ConversationID?
    public var sessionID: SessionID?
    public var executorID: String?
    public var cwd: String?

    public init(agentName: String? = nil, conversationID: ConversationID? = nil, sessionID: SessionID? = nil, executorID: String? = nil, cwd: String? = nil) {
        self.agentName = agentName
        self.conversationID = conversationID
        self.sessionID = sessionID
        self.executorID = executorID
        self.cwd = cwd
    }

    private enum CodingKeys: String, CodingKey {
        case agentName = "agent_name"
        case conversationID = "conversation_id"
        case sessionID = "session_id"
        case executorID = "executor_id"
        case cwd = "cwd"
    }
}

public struct ListProjectsParams: Codable, Sendable {
    public var source: String?

    public init(source: String? = nil) {
        self.source = source
    }

    private enum CodingKeys: String, CodingKey {
        case source = "source"
    }
}

public struct ListProjectsResult: Codable, Sendable {
    public var projects: [Project]?

    public init(projects: [Project]? = nil) {
        self.projects = projects
    }

    private enum CodingKeys: String, CodingKey {
        case projects = "projects"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.projects = try fields.decodeIfPresent([Project].self, forKey: .projects)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.projects, forKey: .projects)
    }
}

public struct ListProvidersResult: Codable, Sendable {
    public var providers: [ProviderConfig]?
    public var defaultModel: String
    public var defaults: ModelDefaults

    public init(providers: [ProviderConfig]? = nil, defaultModel: String, defaults: ModelDefaults) {
        self.providers = providers
        self.defaultModel = defaultModel
        self.defaults = defaults
    }

    private enum CodingKeys: String, CodingKey {
        case providers = "providers"
        case defaultModel = "default_model"
        case defaults = "defaults"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.providers = try fields.decodeIfPresent([ProviderConfig].self, forKey: .providers)
        self.defaultModel = try fields.decode(String.self, forKey: .defaultModel)
        self.defaults = try fields.decode(ModelDefaults.self, forKey: .defaults)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.providers, forKey: .providers)
        try fields.encode(self.defaultModel, forKey: .defaultModel)
        try fields.encode(self.defaults, forKey: .defaults)
    }
}

public struct ListSSHConfigHostsResult: Codable, Sendable {
    public var hosts: [SSHConfigHost]?

    public init(hosts: [SSHConfigHost]? = nil) {
        self.hosts = hosts
    }

    private enum CodingKeys: String, CodingKey {
        case hosts = "hosts"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.hosts = try fields.decodeIfPresent([SSHConfigHost].self, forKey: .hosts)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.hosts, forKey: .hosts)
    }
}

public struct ListSessionsParams: Codable, Sendable {
    public var sourceSessionID: SessionID?
    public var filter: ListAgentsParam?
    public var conversationID: ConversationID
    public var order: Order?
    public var cursor: RecordCursorSessionID?
    public var limit: Int?

    public init(sourceSessionID: SessionID? = nil, filter: ListAgentsParam? = nil, conversationID: ConversationID, order: Order? = nil, cursor: RecordCursorSessionID? = nil, limit: Int? = nil) {
        self.sourceSessionID = sourceSessionID
        self.filter = filter
        self.conversationID = conversationID
        self.order = order
        self.cursor = cursor
        self.limit = limit
    }

    private enum CodingKeys: String, CodingKey {
        case sourceSessionID = "source_session_id"
        case filter = "filter"
        case conversationID = "conversation_id"
        case order = "order"
        case cursor = "cursor"
        case limit = "limit"
    }
}

public struct ListSessionsResult: Codable, Sendable {
    public var appliedFilter: ListAgentsParam?
    public var totalMatched: Int?
    public var truncated: Bool?
    public var hint: String?
    public var sessions: [Session]?
    public var nextCursor: RecordCursorSessionID?

    public init(appliedFilter: ListAgentsParam? = nil, totalMatched: Int? = nil, truncated: Bool? = nil, hint: String? = nil, sessions: [Session]? = nil, nextCursor: RecordCursorSessionID? = nil) {
        self.appliedFilter = appliedFilter
        self.totalMatched = totalMatched
        self.truncated = truncated
        self.hint = hint
        self.sessions = sessions
        self.nextCursor = nextCursor
    }

    private enum CodingKeys: String, CodingKey {
        case appliedFilter = "applied_filter"
        case totalMatched = "total_matched"
        case truncated = "truncated"
        case hint = "hint"
        case sessions = "sessions"
        case nextCursor = "next_cursor"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.appliedFilter = try fields.decodeIfPresent(ListAgentsParam.self, forKey: .appliedFilter)
        self.totalMatched = try fields.decodeIfPresent(Int.self, forKey: .totalMatched)
        self.truncated = try fields.decodeIfPresent(Bool.self, forKey: .truncated)
        self.hint = try fields.decodeIfPresent(String.self, forKey: .hint)
        self.sessions = try fields.decodeIfPresent([Session].self, forKey: .sessions)
        self.nextCursor = try fields.decodeIfPresent(RecordCursorSessionID.self, forKey: .nextCursor)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encodeIfPresent(self.appliedFilter, forKey: .appliedFilter)
        try fields.encodeIfPresent(self.totalMatched, forKey: .totalMatched)
        try fields.encodeIfPresent(self.truncated, forKey: .truncated)
        try fields.encodeIfPresent(self.hint, forKey: .hint)
        try fields.encode(self.sessions, forKey: .sessions)
        try fields.encodeIfPresent(self.nextCursor, forKey: .nextCursor)
    }
}

public struct ListSkillsParams: Codable, Sendable {
    public var query: String?
    public var conversationID: ConversationID?
    public var agentName: String?
    public var executorSettings: ExecutorSettings?
    public var includeDisabled: Bool?

    public init(query: String? = nil, conversationID: ConversationID? = nil, agentName: String? = nil, executorSettings: ExecutorSettings? = nil, includeDisabled: Bool? = nil) {
        self.query = query
        self.conversationID = conversationID
        self.agentName = agentName
        self.executorSettings = executorSettings
        self.includeDisabled = includeDisabled
    }

    private enum CodingKeys: String, CodingKey {
        case query = "query"
        case conversationID = "conversation_id"
        case agentName = "agent_name"
        case executorSettings = "executor_settings"
        case includeDisabled = "include_disabled"
    }
}

public struct ListTurnsParams: Codable, Sendable {
    public var conversationID: ConversationID
    public var sessionID: SessionID
    public var order: Order?
    public var cursor: RecordCursorTurnID?
    public var limit: Int?

    public init(conversationID: ConversationID, sessionID: SessionID, order: Order? = nil, cursor: RecordCursorTurnID? = nil, limit: Int? = nil) {
        self.conversationID = conversationID
        self.sessionID = sessionID
        self.order = order
        self.cursor = cursor
        self.limit = limit
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case sessionID = "session_id"
        case order = "order"
        case cursor = "cursor"
        case limit = "limit"
    }
}

public struct ListTurnsResult: Codable, Sendable {
    public var turns: [Turn]?
    public var nextCursor: RecordCursorTurnID?

    public init(turns: [Turn]? = nil, nextCursor: RecordCursorTurnID? = nil) {
        self.turns = turns
        self.nextCursor = nextCursor
    }

    private enum CodingKeys: String, CodingKey {
        case turns = "turns"
        case nextCursor = "next_cursor"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.turns = try fields.decodeIfPresent([Turn].self, forKey: .turns)
        self.nextCursor = try fields.decodeIfPresent(RecordCursorTurnID.self, forKey: .nextCursor)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.turns, forKey: .turns)
        try fields.encodeIfPresent(self.nextCursor, forKey: .nextCursor)
    }
}

public struct LoggedItem: Codable, Sendable {
    public var ordinal: Ordinal
    public var item: Item?

    public init(ordinal: Ordinal, item: Item? = nil) {
        self.ordinal = ordinal
        self.item = item
    }

    private enum CodingKeys: String, CodingKey {
        case ordinal = "ordinal"
        case item = "item"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.ordinal = try fields.decode(Ordinal.self, forKey: .ordinal)
        self.item = try fields.decodeIfPresent(Item.self, forKey: .item)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.ordinal, forKey: .ordinal)
        try fields.encode(self.item, forKey: .item)
    }
}

public struct OpenConversationParams: Codable, Sendable {
    public var conversationID: ConversationID
    public var environment: [String]?

    public init(conversationID: ConversationID, environment: [String]? = nil) {
        self.conversationID = conversationID
        self.environment = environment
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case environment = "environment"
    }
}

public struct Project: Codable, Sendable {
    public var executorID: String
    public var directory: String
    public var name: String
    public var latestUpdatedAt: Int64
    public var createdAt: Int64
    public var hasConversations: Bool

    public init(executorID: String, directory: String, name: String, latestUpdatedAt: Int64, createdAt: Int64, hasConversations: Bool) {
        self.executorID = executorID
        self.directory = directory
        self.name = name
        self.latestUpdatedAt = latestUpdatedAt
        self.createdAt = createdAt
        self.hasConversations = hasConversations
    }

    private enum CodingKeys: String, CodingKey {
        case executorID = "executor_id"
        case directory = "directory"
        case name = "name"
        case latestUpdatedAt = "latest_updated_at"
        case createdAt = "created_at"
        case hasConversations = "has_conversations"
    }
}

public struct ProjectParams: Codable, Sendable {
    public var executorID: String
    public var directory: String

    public init(executorID: String, directory: String) {
        self.executorID = executorID
        self.directory = directory
    }

    private enum CodingKeys: String, CodingKey {
        case executorID = "executor_id"
        case directory = "directory"
    }
}

public struct ProviderIDParams: Codable, Sendable {
    public var providerID: String

    public init(providerID: String) {
        self.providerID = providerID
    }

    private enum CodingKeys: String, CodingKey {
        case providerID = "provider_id"
    }
}

public struct ProviderModelsResult: Codable, Sendable {
    public var models: [String: ProviderModelConfig?]?

    public init(models: [String: ProviderModelConfig?]? = nil) {
        self.models = models
    }

    private enum CodingKeys: String, CodingKey {
        case models = "models"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.models = try fields.decodeIfPresent([String: ProviderModelConfig?].self, forKey: .models)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.models, forKey: .models)
    }
}

public struct ProviderParams: Codable, Sendable {
    public var provider: ProviderConfig

    public init(provider: ProviderConfig) {
        self.provider = provider
    }

    private enum CodingKeys: String, CodingKey {
        case provider = "provider"
    }
}

public struct ReadSessionHistoryParams: Codable, Sendable {
    public var conversationID: ConversationID
    public var sourceSessionID: SessionID?
    public var sessionID: SessionID
    public var cursor: Ordinal?
    public var limit: Int?

    public init(conversationID: ConversationID, sourceSessionID: SessionID? = nil, sessionID: SessionID, cursor: Ordinal? = nil, limit: Int? = nil) {
        self.conversationID = conversationID
        self.sourceSessionID = sourceSessionID
        self.sessionID = sessionID
        self.cursor = cursor
        self.limit = limit
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case sourceSessionID = "source_session_id"
        case sessionID = "session_id"
        case cursor = "cursor"
        case limit = "limit"
    }
}

public struct ResetTokenResult: Codable, Sendable {
    public var token: String

    public init(token: String) {
        self.token = token
    }

    private enum CodingKeys: String, CodingKey {
        case token = "token"
    }
}

public struct ResolveDirectoryParams: Codable, Sendable {
    public var executorID: String
    public var directory: String
    public var baseDirectory: String?

    public init(executorID: String, directory: String, baseDirectory: String? = nil) {
        self.executorID = executorID
        self.directory = directory
        self.baseDirectory = baseDirectory
    }

    private enum CodingKeys: String, CodingKey {
        case executorID = "executor_id"
        case directory = "directory"
        case baseDirectory = "base_directory"
    }
}

public struct ResolveDirectoryResult: Codable, Sendable {
    public var workspaceDirectory: String

    public init(workspaceDirectory: String) {
        self.workspaceDirectory = workspaceDirectory
    }

    private enum CodingKeys: String, CodingKey {
        case workspaceDirectory = "workspace_directory"
    }
}

public struct RunningConversationsClosedParams: Codable, Sendable {
    public var reason: String

    public init(reason: String) {
        self.reason = reason
    }

    private enum CodingKeys: String, CodingKey {
        case reason = "reason"
    }
}

public struct SendSessionParams: Codable, Sendable {
    public var conversationID: ConversationID
    public var sourceSessionID: SessionID?
    public var sessionID: SessionID
    public var message: String
    public var mode: SessionInputMode?
    public var model: String?
    public var reasoningEffort: String?
    public var interrupt: Bool?

    public init(conversationID: ConversationID, sourceSessionID: SessionID? = nil, sessionID: SessionID, message: String, mode: SessionInputMode? = nil, model: String? = nil, reasoningEffort: String? = nil, interrupt: Bool? = nil) {
        self.conversationID = conversationID
        self.sourceSessionID = sourceSessionID
        self.sessionID = sessionID
        self.message = message
        self.mode = mode
        self.model = model
        self.reasoningEffort = reasoningEffort
        self.interrupt = interrupt
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case sourceSessionID = "source_session_id"
        case sessionID = "session_id"
        case message = "message"
        case mode = "mode"
        case model = "model"
        case reasoningEffort = "reasoning_effort"
        case interrupt = "interrupt"
    }
}

public struct SendSessionResult: Codable, Sendable {
    public var inputItemID: ItemID

    public init(inputItemID: ItemID) {
        self.inputItemID = inputItemID
    }

    private enum CodingKeys: String, CodingKey {
        case inputItemID = "input_item_id"
    }
}

public struct ServerInfo: Codable, Sendable {
    public var name: String

    public init(name: String) {
        self.name = name
    }

    private enum CodingKeys: String, CodingKey {
        case name = "name"
    }
}

public struct SessionExternalStateUpdatedParams: Codable, Sendable {
    public var conversationID: ConversationID
    public var sessionID: SessionID
    public var subscription: SubscriptionKind
    public var options: ExternalOptions
    public var capabilities: ExternalCapabilities
    public var commands: [ExternalCommand]?

    public init(conversationID: ConversationID, sessionID: SessionID, subscription: SubscriptionKind, options: ExternalOptions, capabilities: ExternalCapabilities, commands: [ExternalCommand]? = nil) {
        self.conversationID = conversationID
        self.sessionID = sessionID
        self.subscription = subscription
        self.options = options
        self.capabilities = capabilities
        self.commands = commands
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case sessionID = "session_id"
        case subscription = "subscription"
        case options = "options"
        case capabilities = "capabilities"
        case commands = "commands"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.conversationID = try fields.decode(ConversationID.self, forKey: .conversationID)
        self.sessionID = try fields.decode(SessionID.self, forKey: .sessionID)
        self.subscription = try fields.decode(SubscriptionKind.self, forKey: .subscription)
        self.options = try fields.decode(ExternalOptions.self, forKey: .options)
        self.capabilities = try fields.decode(ExternalCapabilities.self, forKey: .capabilities)
        self.commands = try fields.decodeIfPresent([ExternalCommand].self, forKey: .commands)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.conversationID, forKey: .conversationID)
        try fields.encode(self.sessionID, forKey: .sessionID)
        try fields.encode(self.subscription, forKey: .subscription)
        try fields.encode(self.options, forKey: .options)
        try fields.encode(self.capabilities, forKey: .capabilities)
        try fields.encode(self.commands, forKey: .commands)
    }
}

public struct SessionParams: Codable, Sendable {
    public var conversationID: ConversationID
    public var sessionID: SessionID

    public init(conversationID: ConversationID, sessionID: SessionID) {
        self.conversationID = conversationID
        self.sessionID = sessionID
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case sessionID = "session_id"
    }
}

public struct SessionPendingInputsUpdatedParams: Codable, Sendable {
    public var conversationID: ConversationID
    public var sessionID: SessionID
    public var subscription: SubscriptionKind
    public var pendingInputs: SessionPendingInputs

    public init(conversationID: ConversationID, sessionID: SessionID, subscription: SubscriptionKind, pendingInputs: SessionPendingInputs) {
        self.conversationID = conversationID
        self.sessionID = sessionID
        self.subscription = subscription
        self.pendingInputs = pendingInputs
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case sessionID = "session_id"
        case subscription = "subscription"
        case pendingInputs = "pending_inputs"
    }
}

public struct SessionResult: Codable, Sendable {
    public var session: Session

    public init(session: Session) {
        self.session = session
    }

    private enum CodingKeys: String, CodingKey {
        case session = "session"
    }
}

public struct SessionStartedParams: Codable, Sendable {
    public var conversationID: ConversationID
    public var sessionID: SessionID
    public var subscription: SubscriptionKind
    public var session: Session
    public var lastSavedOrdinal: Ordinal

    public init(conversationID: ConversationID, sessionID: SessionID, subscription: SubscriptionKind, session: Session, lastSavedOrdinal: Ordinal) {
        self.conversationID = conversationID
        self.sessionID = sessionID
        self.subscription = subscription
        self.session = session
        self.lastSavedOrdinal = lastSavedOrdinal
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case sessionID = "session_id"
        case subscription = "subscription"
        case session = "session"
        case lastSavedOrdinal = "last_saved_ordinal"
    }
}

public struct SessionStatusUpdatedParams: Codable, Sendable {
    public var conversationID: ConversationID
    public var sessionID: SessionID
    public var subscription: SubscriptionKind
    public var info: SessionRuntimeInfo

    public init(conversationID: ConversationID, sessionID: SessionID, subscription: SubscriptionKind, info: SessionRuntimeInfo) {
        self.conversationID = conversationID
        self.sessionID = sessionID
        self.subscription = subscription
        self.info = info
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case sessionID = "session_id"
        case subscription = "subscription"
        case info = "info"
    }
}

public struct SessionStoppedParams: Codable, Sendable {
    public var conversationID: ConversationID
    public var sessionID: SessionID
    public var subscription: SubscriptionKind
    public var error: String?

    public init(conversationID: ConversationID, sessionID: SessionID, subscription: SubscriptionKind, error: String? = nil) {
        self.conversationID = conversationID
        self.sessionID = sessionID
        self.subscription = subscription
        self.error = error
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case sessionID = "session_id"
        case subscription = "subscription"
        case error = "error"
    }
}

public struct SetAgentParams: Codable, Sendable {
    public var definition: AgentConfig

    public init(definition: AgentConfig) {
        self.definition = definition
    }

    private enum CodingKeys: String, CodingKey {
        case definition = "definition"
    }
}

public struct SetClientExecutorParams: Codable, Sendable {
    public var conversationID: ConversationID
    public var executorID: String?
    public var description: String?
    public var mcpServerIDs: [String]?

    public init(conversationID: ConversationID, executorID: String? = nil, description: String? = nil, mcpServerIDs: [String]? = nil) {
        self.conversationID = conversationID
        self.executorID = executorID
        self.description = description
        self.mcpServerIDs = mcpServerIDs
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case executorID = "executor_id"
        case description = "description"
        case mcpServerIDs = "mcp_server_ids"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.conversationID = try fields.decode(ConversationID.self, forKey: .conversationID)
        self.executorID = try fields.decodeIfPresent(String.self, forKey: .executorID)
        self.description = try fields.decodeIfPresent(String.self, forKey: .description)
        self.mcpServerIDs = try fields.decodeIfPresent([String].self, forKey: .mcpServerIDs)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.conversationID, forKey: .conversationID)
        try fields.encodeIfPresent(self.executorID, forKey: .executorID)
        try fields.encodeIfPresent(self.description, forKey: .description)
        try fields.encode(self.mcpServerIDs, forKey: .mcpServerIDs)
    }
}

public struct SetConversationArchivedParams: Codable, Sendable {
    public var conversationID: ConversationID
    public var archived: Bool

    public init(conversationID: ConversationID, archived: Bool) {
        self.conversationID = conversationID
        self.archived = archived
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case archived = "archived"
    }
}

public struct SetConversationTitleParams: Codable, Sendable {
    public var conversationID: ConversationID
    public var title: String

    public init(conversationID: ConversationID, title: String) {
        self.conversationID = conversationID
        self.title = title
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case title = "title"
    }
}

public struct SetDefaultModelParams: Codable, Sendable {
    public var model: String

    public init(model: String) {
        self.model = model
    }

    private enum CodingKeys: String, CodingKey {
        case model = "model"
    }
}

public struct SetExecutorParams: Codable, Sendable {
    public var executor: ExecutorConfig

    public init(executor: ExecutorConfig) {
        self.executor = executor
    }

    private enum CodingKeys: String, CodingKey {
        case executor = "executor"
    }
}

public struct SetExecutorSettingsParams: Codable, Sendable {
    public var conversationID: ConversationID
    public var executorSettings: ExecutorSettings

    public init(conversationID: ConversationID, executorSettings: ExecutorSettings) {
        self.conversationID = conversationID
        self.executorSettings = executorSettings
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case executorSettings = "executor_settings"
    }
}

public struct SetLocalDesktopParams: Codable, Sendable {
    public var desktop: DesktopConfig?

    public init(desktop: DesktopConfig? = nil) {
        self.desktop = desktop
    }

    private enum CodingKeys: String, CodingKey {
        case desktop = "desktop"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.desktop = try fields.decodeIfPresent(DesktopConfig.self, forKey: .desktop)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.desktop, forKey: .desktop)
    }
}

public struct SetProjectNameParams: Codable, Sendable {
    public var executorID: String
    public var directory: String
    public var name: String

    public init(executorID: String, directory: String, name: String) {
        self.executorID = executorID
        self.directory = directory
        self.name = name
    }

    private enum CodingKeys: String, CodingKey {
        case executorID = "executor_id"
        case directory = "directory"
        case name = "name"
    }
}

public struct SetProviderParams: Codable, Sendable {
    public var provider: ProviderConfig
    public var defaultModel: String?

    public init(provider: ProviderConfig, defaultModel: String? = nil) {
        self.provider = provider
        self.defaultModel = defaultModel
    }

    private enum CodingKeys: String, CodingKey {
        case provider = "provider"
        case defaultModel = "default_model"
    }
}

public struct SetSessionAgentParams: Codable, Sendable {
    public var conversationID: ConversationID
    public var sessionID: SessionID
    public var agentName: String
    public var model: ModelSelection?
    public var initialOptions: [ExternalOptionSelection]?
    public var executorID: String?
    public var cwd: String?

    public init(conversationID: ConversationID, sessionID: SessionID, agentName: String, model: ModelSelection? = nil, initialOptions: [ExternalOptionSelection]? = nil, executorID: String? = nil, cwd: String? = nil) {
        self.conversationID = conversationID
        self.sessionID = sessionID
        self.agentName = agentName
        self.model = model
        self.initialOptions = initialOptions
        self.executorID = executorID
        self.cwd = cwd
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case sessionID = "session_id"
        case agentName = "agent_name"
        case model = "model"
        case initialOptions = "initial_options"
        case executorID = "executor_id"
        case cwd = "cwd"
    }
}

public struct SetSessionModelParams: Codable, Sendable {
    public var conversationID: ConversationID
    public var sessionID: SessionID
    public var model: ModelSelection

    public init(conversationID: ConversationID, sessionID: SessionID, model: ModelSelection) {
        self.conversationID = conversationID
        self.sessionID = sessionID
        self.model = model
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case sessionID = "session_id"
        case model = "model"
    }
}

public struct SetSessionOptionParams: Codable, Sendable {
    public var conversationID: ConversationID
    public var sessionID: SessionID
    public var kind: String
    public var id: String?
    public var value: String

    public init(conversationID: ConversationID, sessionID: SessionID, kind: String, id: String? = nil, value: String) {
        self.conversationID = conversationID
        self.sessionID = sessionID
        self.kind = kind
        self.id = id
        self.value = value
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case sessionID = "session_id"
        case kind = "kind"
        case id = "id"
        case value = "value"
    }
}

public struct SetSkillDisabledParams: Codable, Sendable {
    public var name: String
    public var disabled: Bool

    public init(name: String, disabled: Bool) {
        self.name = name
        self.disabled = disabled
    }

    private enum CodingKeys: String, CodingKey {
        case name = "name"
        case disabled = "disabled"
    }
}

public struct SetWorldParams: Codable, Sendable {
    public var settings: WorldSettings
    public var join: WorldJoinParams?

    public init(settings: WorldSettings, join: WorldJoinParams? = nil) {
        self.settings = settings
        self.join = join
    }

    private enum CodingKeys: String, CodingKey {
        case settings = "settings"
        case join = "join"
    }
}

public struct SetWorldResult: Codable, Sendable {
    public var restarting: Bool
    public var remoteAccessURL: String?

    public init(restarting: Bool, remoteAccessURL: String? = nil) {
        self.restarting = restarting
        self.remoteAccessURL = remoteAccessURL
    }

    private enum CodingKeys: String, CodingKey {
        case restarting = "restarting"
        case remoteAccessURL = "remote_access_url"
    }
}

public struct SpawnSessionParams: Codable, Sendable {
    public var conversationID: ConversationID
    public var sourceSessionID: SessionID?
    public var initialOptions: [ExternalOptionSelection]?
    public var labels: [String: String]?
    public var background: Bool?
    public var executorID: String?
    public var cwd: String?
    public var notifyOnFinish: Bool?
    public var taskName: String
    public var message: String
    public var forkTurns: String?
    public var agentName: String?
    public var model: String?
    public var reasoningEffort: String?

    public init(conversationID: ConversationID, sourceSessionID: SessionID? = nil, initialOptions: [ExternalOptionSelection]? = nil, labels: [String: String]? = nil, background: Bool? = nil, executorID: String? = nil, cwd: String? = nil, notifyOnFinish: Bool? = nil, taskName: String, message: String, forkTurns: String? = nil, agentName: String? = nil, model: String? = nil, reasoningEffort: String? = nil) {
        self.conversationID = conversationID
        self.sourceSessionID = sourceSessionID
        self.initialOptions = initialOptions
        self.labels = labels
        self.background = background
        self.executorID = executorID
        self.cwd = cwd
        self.notifyOnFinish = notifyOnFinish
        self.taskName = taskName
        self.message = message
        self.forkTurns = forkTurns
        self.agentName = agentName
        self.model = model
        self.reasoningEffort = reasoningEffort
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case sourceSessionID = "source_session_id"
        case initialOptions = "initial_options"
        case labels = "labels"
        case background = "background"
        case executorID = "executor_id"
        case cwd = "cwd"
        case notifyOnFinish = "notify_on_finish"
        case taskName = "task_name"
        case message = "message"
        case forkTurns = "fork_turns"
        case agentName = "agent_name"
        case model = "model"
        case reasoningEffort = "reasoning_effort"
    }
}

public struct SteerInputParams: Codable, Sendable {
    public var conversationID: ConversationID
    public var itemID: ItemID
    public var turnID: TurnID

    public init(conversationID: ConversationID, itemID: ItemID, turnID: TurnID) {
        self.conversationID = conversationID
        self.itemID = itemID
        self.turnID = turnID
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case itemID = "item_id"
        case turnID = "turn_id"
    }
}

public struct StopSessionParams: Codable, Sendable {
    public var conversationID: ConversationID
    public var sourceSessionID: SessionID?
    public var sessionID: SessionID

    public init(conversationID: ConversationID, sourceSessionID: SessionID? = nil, sessionID: SessionID) {
        self.conversationID = conversationID
        self.sourceSessionID = sourceSessionID
        self.sessionID = sessionID
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case sourceSessionID = "source_session_id"
        case sessionID = "session_id"
    }
}

public struct StopSessionResult: Codable, Sendable {
    public var turnID: TurnID?

    public init(turnID: TurnID? = nil) {
        self.turnID = turnID
    }

    private enum CodingKeys: String, CodingKey {
        case turnID = "turn_id"
    }
}

public struct StreamingItem: Codable, Sendable {
    public var itemIndex: Int
    public var item: Item?

    public init(itemIndex: Int, item: Item? = nil) {
        self.itemIndex = itemIndex
        self.item = item
    }

    private enum CodingKeys: String, CodingKey {
        case itemIndex = "item_index"
        case item = "item"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.itemIndex = try fields.decode(Int.self, forKey: .itemIndex)
        self.item = try fields.decodeIfPresent(Item.self, forKey: .item)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.itemIndex, forKey: .itemIndex)
        try fields.encode(self.item, forKey: .item)
    }
}

public struct SubmitInputParams: Codable, Sendable {
    public var conversationID: ConversationID
    public var inputID: InputID?
    public var mode: SessionInputMode?
    public var content: [Content?]?

    public init(conversationID: ConversationID, inputID: InputID? = nil, mode: SessionInputMode? = nil, content: [Content?]? = nil) {
        self.conversationID = conversationID
        self.inputID = inputID
        self.mode = mode
        self.content = content
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case inputID = "input_id"
        case mode = "mode"
        case content = "content"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.conversationID = try fields.decode(ConversationID.self, forKey: .conversationID)
        self.inputID = try fields.decodeIfPresent(InputID.self, forKey: .inputID)
        self.mode = try fields.decodeIfPresent(SessionInputMode.self, forKey: .mode)
        self.content = try fields.decodeIfPresent([Content?].self, forKey: .content)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.conversationID, forKey: .conversationID)
        try fields.encodeIfPresent(self.inputID, forKey: .inputID)
        try fields.encodeIfPresent(self.mode, forKey: .mode)
        try fields.encode(self.content, forKey: .content)
    }
}

public struct SubmitInputResult: Codable, Sendable {
    public var itemID: ItemID

    public init(itemID: ItemID) {
        self.itemID = itemID
    }

    private enum CodingKeys: String, CodingKey {
        case itemID = "item_id"
    }
}

public struct SubscribeConversationResult: Codable, Sendable {
    public var title: String
    public var sessions: [SessionRuntimeInfo]?

    public init(title: String, sessions: [SessionRuntimeInfo]? = nil) {
        self.title = title
        self.sessions = sessions
    }

    private enum CodingKeys: String, CodingKey {
        case title = "title"
        case sessions = "sessions"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.title = try fields.decode(String.self, forKey: .title)
        self.sessions = try fields.decodeIfPresent([SessionRuntimeInfo].self, forKey: .sessions)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.title, forKey: .title)
        try fields.encode(self.sessions, forKey: .sessions)
    }
}

public struct SubscribeSessionResult: Codable, Sendable {
    public var restoring: Bool?
    public var options: ExternalOptions?
    public var capabilities: ExternalCapabilities?
    public var commands: [ExternalCommand]?
    public var historySource: String
    public var lastSavedOrdinal: Ordinal
    public var streamingItems: [StreamingItem]?
    public var pendingInputs: SessionPendingInputs

    public init(restoring: Bool? = nil, options: ExternalOptions? = nil, capabilities: ExternalCapabilities? = nil, commands: [ExternalCommand]? = nil, historySource: String, lastSavedOrdinal: Ordinal, streamingItems: [StreamingItem]? = nil, pendingInputs: SessionPendingInputs) {
        self.restoring = restoring
        self.options = options
        self.capabilities = capabilities
        self.commands = commands
        self.historySource = historySource
        self.lastSavedOrdinal = lastSavedOrdinal
        self.streamingItems = streamingItems
        self.pendingInputs = pendingInputs
    }

    private enum CodingKeys: String, CodingKey {
        case restoring = "restoring"
        case options = "options"
        case capabilities = "capabilities"
        case commands = "commands"
        case historySource = "history_source"
        case lastSavedOrdinal = "last_saved_ordinal"
        case streamingItems = "streaming_items"
        case pendingInputs = "pending_inputs"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.restoring = try fields.decodeIfPresent(Bool.self, forKey: .restoring)
        self.options = try fields.decodeIfPresent(ExternalOptions.self, forKey: .options)
        self.capabilities = try fields.decodeIfPresent(ExternalCapabilities.self, forKey: .capabilities)
        self.commands = try fields.decodeIfPresent([ExternalCommand].self, forKey: .commands)
        self.historySource = try fields.decode(String.self, forKey: .historySource)
        self.lastSavedOrdinal = try fields.decode(Ordinal.self, forKey: .lastSavedOrdinal)
        self.streamingItems = try fields.decodeIfPresent([StreamingItem].self, forKey: .streamingItems)
        self.pendingInputs = try fields.decode(SessionPendingInputs.self, forKey: .pendingInputs)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encodeIfPresent(self.restoring, forKey: .restoring)
        try fields.encodeIfPresent(self.options, forKey: .options)
        try fields.encodeIfPresent(self.capabilities, forKey: .capabilities)
        try fields.encodeIfPresent(self.commands, forKey: .commands)
        try fields.encode(self.historySource, forKey: .historySource)
        try fields.encode(self.lastSavedOrdinal, forKey: .lastSavedOrdinal)
        try fields.encode(self.streamingItems, forKey: .streamingItems)
        try fields.encode(self.pendingInputs, forKey: .pendingInputs)
    }
}

public struct SubscriptionClosedParams: Codable, Sendable {
    public var conversationID: ConversationID
    public var sessionID: SessionID
    public var subscription: SubscriptionKind
    public var reason: String

    public init(conversationID: ConversationID, sessionID: SessionID, subscription: SubscriptionKind, reason: String) {
        self.conversationID = conversationID
        self.sessionID = sessionID
        self.subscription = subscription
        self.reason = reason
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case sessionID = "session_id"
        case subscription = "subscription"
        case reason = "reason"
    }
}

public enum SubscriptionKind: RawRepresentable, Codable, Sendable, Equatable {
    case conversation
    case session
    case unknownValue(String)

    public init(rawValue: String) {
        switch rawValue {
        case "conversation": self = .conversation
        case "session": self = .session
        default: self = .unknownValue(rawValue)
        }
    }

    public var rawValue: String {
        switch self {
        case .conversation: "conversation"
        case .session: "session"
        case .unknownValue(let value): value
        }
    }

    public init(from decoder: Decoder) throws {
        self.init(rawValue: try decoder.singleValueContainer().decode(String.self))
    }

    public func encode(to encoder: Encoder) throws {
        var value = encoder.singleValueContainer()
        try value.encode(rawValue)
    }
}

public struct TerminalAttachParams: Codable, Sendable {
    public var terminalID: String
    public var cursor: UInt64

    public init(terminalID: String, cursor: UInt64) {
        self.terminalID = terminalID
        self.cursor = cursor
    }

    private enum CodingKeys: String, CodingKey {
        case terminalID = "terminal_id"
        case cursor = "cursor"
    }
}

public struct TerminalAttachResult: Codable, Sendable {
    public var executorID: String
    public var directory: String
    public var rows: UInt16
    public var cols: UInt16

    public init(executorID: String, directory: String, rows: UInt16, cols: UInt16) {
        self.executorID = executorID
        self.directory = directory
        self.rows = rows
        self.cols = cols
    }

    private enum CodingKeys: String, CodingKey {
        case executorID = "executor_id"
        case directory = "directory"
        case rows = "rows"
        case cols = "cols"
    }
}

public struct TerminalCaptureParams: Codable, Sendable {
    public var terminalID: String
    public var lines: Int?

    public init(terminalID: String, lines: Int? = nil) {
        self.terminalID = terminalID
        self.lines = lines
    }

    private enum CodingKeys: String, CodingKey {
        case terminalID = "terminal_id"
        case lines = "lines"
    }
}

public struct TerminalCaptureResult: Codable, Sendable {
    public var text: String

    public init(text: String) {
        self.text = text
    }

    private enum CodingKeys: String, CodingKey {
        case text = "text"
    }
}

public struct TerminalExitedParams: Codable, Sendable {
    public var terminalID: String
    public var exitCode: Int
    public var error: String?

    public init(terminalID: String, exitCode: Int, error: String? = nil) {
        self.terminalID = terminalID
        self.exitCode = exitCode
        self.error = error
    }

    private enum CodingKeys: String, CodingKey {
        case terminalID = "terminal_id"
        case exitCode = "exit_code"
        case error = "error"
    }
}

public struct TerminalInputParams: Codable, Sendable {
    public var terminalID: String
    public var data: Data?

    public init(terminalID: String, data: Data? = nil) {
        self.terminalID = terminalID
        self.data = data
    }

    private enum CodingKeys: String, CodingKey {
        case terminalID = "terminal_id"
        case data = "data"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.terminalID = try fields.decode(String.self, forKey: .terminalID)
        self.data = try fields.decodeIfPresent(Data.self, forKey: .data)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.terminalID, forKey: .terminalID)
        try fields.encode(self.data, forKey: .data)
    }
}

public struct TerminalItem: Codable, Sendable {
    public var terminalID: String
    public var executorID: String
    public var directory: String
    public var startedAt: String
    public var conversationID: ConversationID?

    public init(terminalID: String, executorID: String, directory: String, startedAt: String, conversationID: ConversationID? = nil) {
        self.terminalID = terminalID
        self.executorID = executorID
        self.directory = directory
        self.startedAt = startedAt
        self.conversationID = conversationID
    }

    private enum CodingKeys: String, CodingKey {
        case terminalID = "terminal_id"
        case executorID = "executor_id"
        case directory = "directory"
        case startedAt = "started_at"
        case conversationID = "conversation_id"
    }
}

public struct TerminalListResult: Codable, Sendable {
    public var terminals: [TerminalItem]?

    public init(terminals: [TerminalItem]? = nil) {
        self.terminals = terminals
    }

    private enum CodingKeys: String, CodingKey {
        case terminals = "terminals"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.terminals = try fields.decodeIfPresent([TerminalItem].self, forKey: .terminals)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.terminals, forKey: .terminals)
    }
}

public struct TerminalOpenParams: Codable, Sendable {
    public var executorID: String
    public var directory: String
    public var rows: UInt16
    public var cols: UInt16
    public var environment: [String]?
    public var conversationID: ConversationID?

    public init(executorID: String, directory: String, rows: UInt16, cols: UInt16, environment: [String]? = nil, conversationID: ConversationID? = nil) {
        self.executorID = executorID
        self.directory = directory
        self.rows = rows
        self.cols = cols
        self.environment = environment
        self.conversationID = conversationID
    }

    private enum CodingKeys: String, CodingKey {
        case executorID = "executor_id"
        case directory = "directory"
        case rows = "rows"
        case cols = "cols"
        case environment = "environment"
        case conversationID = "conversation_id"
    }
}

public struct TerminalOpenResult: Codable, Sendable {
    public var terminalID: String
    public var executorID: String
    public var directory: String

    public init(terminalID: String, executorID: String, directory: String) {
        self.terminalID = terminalID
        self.executorID = executorID
        self.directory = directory
    }

    private enum CodingKeys: String, CodingKey {
        case terminalID = "terminal_id"
        case executorID = "executor_id"
        case directory = "directory"
    }
}

public struct TerminalOutputParams: Codable, Sendable {
    public var terminalID: String
    public var data: Data?
    public var nextCursor: UInt64
    public var truncated: Bool
    public var hasMore: Bool

    public init(terminalID: String, data: Data? = nil, nextCursor: UInt64, truncated: Bool, hasMore: Bool) {
        self.terminalID = terminalID
        self.data = data
        self.nextCursor = nextCursor
        self.truncated = truncated
        self.hasMore = hasMore
    }

    private enum CodingKeys: String, CodingKey {
        case terminalID = "terminal_id"
        case data = "data"
        case nextCursor = "next_cursor"
        case truncated = "truncated"
        case hasMore = "has_more"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.terminalID = try fields.decode(String.self, forKey: .terminalID)
        self.data = try fields.decodeIfPresent(Data.self, forKey: .data)
        self.nextCursor = try fields.decode(UInt64.self, forKey: .nextCursor)
        self.truncated = try fields.decode(Bool.self, forKey: .truncated)
        self.hasMore = try fields.decode(Bool.self, forKey: .hasMore)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.terminalID, forKey: .terminalID)
        try fields.encode(self.data, forKey: .data)
        try fields.encode(self.nextCursor, forKey: .nextCursor)
        try fields.encode(self.truncated, forKey: .truncated)
        try fields.encode(self.hasMore, forKey: .hasMore)
    }
}

public struct TerminalParams: Codable, Sendable {
    public var terminalID: String

    public init(terminalID: String) {
        self.terminalID = terminalID
    }

    private enum CodingKeys: String, CodingKey {
        case terminalID = "terminal_id"
    }
}

public struct TerminalResizeParams: Codable, Sendable {
    public var terminalID: String
    public var rows: UInt16
    public var cols: UInt16

    public init(terminalID: String, rows: UInt16, cols: UInt16) {
        self.terminalID = terminalID
        self.rows = rows
        self.cols = cols
    }

    private enum CodingKeys: String, CodingKey {
        case terminalID = "terminal_id"
        case rows = "rows"
        case cols = "cols"
    }
}

public struct TerminalsClosedParams: Codable, Sendable {
    public var reason: String

    public init(reason: String) {
        self.reason = reason
    }

    private enum CodingKeys: String, CodingKey {
        case reason = "reason"
    }
}

public struct TestSSHExecutorParams: Codable, Sendable {
    public var ssh: SSHExecutorConfig
    public var workspaceDirectory: String

    public init(ssh: SSHExecutorConfig, workspaceDirectory: String) {
        self.ssh = ssh
        self.workspaceDirectory = workspaceDirectory
    }

    private enum CodingKeys: String, CodingKey {
        case ssh = "ssh"
        case workspaceDirectory = "workspace_directory"
    }
}

public struct TestSSHExecutorResult: Codable, Sendable {
    public var resolvedDirectory: String

    public init(resolvedDirectory: String) {
        self.resolvedDirectory = resolvedDirectory
    }

    private enum CodingKeys: String, CodingKey {
        case resolvedDirectory = "resolved_directory"
    }
}

public struct TurnFinishedParams: Codable, Sendable {
    public var conversationID: ConversationID
    public var sessionID: SessionID
    public var subscription: SubscriptionKind
    public var turnID: TurnID
    public var status: TurnStatus?
    public var inputItemIDs: [ItemID]?
    public var finalModelCallID: ModelCallID?
    public var error: String?

    public init(conversationID: ConversationID, sessionID: SessionID, subscription: SubscriptionKind, turnID: TurnID, status: TurnStatus? = nil, inputItemIDs: [ItemID]? = nil, finalModelCallID: ModelCallID? = nil, error: String? = nil) {
        self.conversationID = conversationID
        self.sessionID = sessionID
        self.subscription = subscription
        self.turnID = turnID
        self.status = status
        self.inputItemIDs = inputItemIDs
        self.finalModelCallID = finalModelCallID
        self.error = error
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case sessionID = "session_id"
        case subscription = "subscription"
        case turnID = "turn_id"
        case status = "status"
        case inputItemIDs = "input_item_ids"
        case finalModelCallID = "final_model_call_id"
        case error = "error"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.conversationID = try fields.decode(ConversationID.self, forKey: .conversationID)
        self.sessionID = try fields.decode(SessionID.self, forKey: .sessionID)
        self.subscription = try fields.decode(SubscriptionKind.self, forKey: .subscription)
        self.turnID = try fields.decode(TurnID.self, forKey: .turnID)
        self.status = try fields.decodeIfPresent(TurnStatus.self, forKey: .status)
        self.inputItemIDs = try fields.decodeIfPresent([ItemID].self, forKey: .inputItemIDs)
        self.finalModelCallID = try fields.decodeIfPresent(ModelCallID.self, forKey: .finalModelCallID)
        self.error = try fields.decodeIfPresent(String.self, forKey: .error)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.conversationID, forKey: .conversationID)
        try fields.encode(self.sessionID, forKey: .sessionID)
        try fields.encode(self.subscription, forKey: .subscription)
        try fields.encode(self.turnID, forKey: .turnID)
        try fields.encodeIfPresent(self.status, forKey: .status)
        try fields.encode(self.inputItemIDs, forKey: .inputItemIDs)
        try fields.encodeIfPresent(self.finalModelCallID, forKey: .finalModelCallID)
        try fields.encodeIfPresent(self.error, forKey: .error)
    }
}

public struct TurnStartedParams: Codable, Sendable {
    public var conversationID: ConversationID
    public var sessionID: SessionID
    public var subscription: SubscriptionKind
    public var turnID: TurnID

    public init(conversationID: ConversationID, sessionID: SessionID, subscription: SubscriptionKind, turnID: TurnID) {
        self.conversationID = conversationID
        self.sessionID = sessionID
        self.subscription = subscription
        self.turnID = turnID
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case sessionID = "session_id"
        case subscription = "subscription"
        case turnID = "turn_id"
    }
}

public struct UpdateSessionParams: Codable, Sendable {
    public var conversationID: ConversationID
    public var sessionID: SessionID
    public var taskName: String?
    public var labels: [String: String]?
    public var background: Bool?

    public init(conversationID: ConversationID, sessionID: SessionID, taskName: String? = nil, labels: [String: String]? = nil, background: Bool? = nil) {
        self.conversationID = conversationID
        self.sessionID = sessionID
        self.taskName = taskName
        self.labels = labels
        self.background = background
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case sessionID = "session_id"
        case taskName = "task_name"
        case labels = "labels"
        case background = "background"
    }
}

public struct UploadAttachmentChunkParams: Codable, Sendable {
    public var conversationID: ConversationID
    public var executorID: String
    public var uploadID: String
    public var fileName: String
    public var mimeType: String
    public var offset: Int64
    public var data: Data?
    public var final: Bool

    public init(conversationID: ConversationID, executorID: String, uploadID: String, fileName: String, mimeType: String, offset: Int64, data: Data? = nil, final: Bool) {
        self.conversationID = conversationID
        self.executorID = executorID
        self.uploadID = uploadID
        self.fileName = fileName
        self.mimeType = mimeType
        self.offset = offset
        self.data = data
        self.final = final
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case executorID = "executor_id"
        case uploadID = "upload_id"
        case fileName = "file_name"
        case mimeType = "mime_type"
        case offset = "offset"
        case data = "data"
        case final = "final"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.conversationID = try fields.decode(ConversationID.self, forKey: .conversationID)
        self.executorID = try fields.decode(String.self, forKey: .executorID)
        self.uploadID = try fields.decode(String.self, forKey: .uploadID)
        self.fileName = try fields.decode(String.self, forKey: .fileName)
        self.mimeType = try fields.decode(String.self, forKey: .mimeType)
        self.offset = try fields.decode(Int64.self, forKey: .offset)
        self.data = try fields.decodeIfPresent(Data.self, forKey: .data)
        self.final = try fields.decode(Bool.self, forKey: .final)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.conversationID, forKey: .conversationID)
        try fields.encode(self.executorID, forKey: .executorID)
        try fields.encode(self.uploadID, forKey: .uploadID)
        try fields.encode(self.fileName, forKey: .fileName)
        try fields.encode(self.mimeType, forKey: .mimeType)
        try fields.encode(self.offset, forKey: .offset)
        try fields.encode(self.data, forKey: .data)
        try fields.encode(self.final, forKey: .final)
    }
}

public struct UploadAttachmentChunkResult: Codable, Sendable {
    public var receivedSize: Int64
    public var attachment: FileRef?

    public init(receivedSize: Int64, attachment: FileRef? = nil) {
        self.receivedSize = receivedSize
        self.attachment = attachment
    }

    private enum CodingKeys: String, CodingKey {
        case receivedSize = "received_size"
        case attachment = "attachment"
    }
}

public struct WaitSessionParams: Codable, Sendable {
    public var conversationID: ConversationID
    public var sourceSessionID: SessionID?
    public var waitFor: String?
    public var timeoutSeconds: Int?

    public init(conversationID: ConversationID, sourceSessionID: SessionID? = nil, waitFor: String? = nil, timeoutSeconds: Int? = nil) {
        self.conversationID = conversationID
        self.sourceSessionID = sourceSessionID
        self.waitFor = waitFor
        self.timeoutSeconds = timeoutSeconds
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case sourceSessionID = "source_session_id"
        case waitFor = "wait_for"
        case timeoutSeconds = "timeout_seconds"
    }
}

public struct WithdrawInputParams: Codable, Sendable {
    public var conversationID: ConversationID
    public var itemID: ItemID
    public var returnContent: Bool

    public init(conversationID: ConversationID, itemID: ItemID, returnContent: Bool) {
        self.conversationID = conversationID
        self.itemID = itemID
        self.returnContent = returnContent
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case itemID = "item_id"
        case returnContent = "return_content"
    }
}

public struct WithdrawInputResult: Codable, Sendable {
    public var content: [Content?]?

    public init(content: [Content?]? = nil) {
        self.content = content
    }

    private enum CodingKeys: String, CodingKey {
        case content = "content"
    }
}

public struct WorldDomainParams: Codable, Sendable {
    public var domain: String

    public init(domain: String) {
        self.domain = domain
    }

    private enum CodingKeys: String, CodingKey {
        case domain = "domain"
    }
}

public struct WorldJoinParams: Codable, Sendable {
    public var inviteCode: String

    public init(inviteCode: String) {
        self.inviteCode = inviteCode
    }

    private enum CodingKeys: String, CodingKey {
        case inviteCode = "invite_code"
    }
}

public struct WorldMessageParams: Codable, Sendable {
    public var messageID: String

    public init(messageID: String) {
        self.messageID = messageID
    }

    private enum CodingKeys: String, CodingKey {
        case messageID = "message_id"
    }
}

public struct WorldMessageUpdatedClosedParams: Codable, Sendable {
    public var reason: String

    public init(reason: String) {
        self.reason = reason
    }

    private enum CodingKeys: String, CodingKey {
        case reason = "reason"
    }
}

public struct WorldNodeParams: Codable, Sendable {
    public var nodeID: String

    public init(nodeID: String) {
        self.nodeID = nodeID
    }

    private enum CodingKeys: String, CodingKey {
        case nodeID = "node_id"
    }
}

public struct WorldOwnerParams: Codable, Sendable {
    public var owner: String

    public init(owner: String) {
        self.owner = owner
    }

    private enum CodingKeys: String, CodingKey {
        case owner = "owner"
    }
}

public struct WorldRunning: Codable, Sendable {
    public var remoteAccessEnabled: Bool?
    public var nodeEnabled: Bool
    public var serverEnabled: Bool

    public init(remoteAccessEnabled: Bool? = nil, nodeEnabled: Bool, serverEnabled: Bool) {
        self.remoteAccessEnabled = remoteAccessEnabled
        self.nodeEnabled = nodeEnabled
        self.serverEnabled = serverEnabled
    }

    private enum CodingKeys: String, CodingKey {
        case remoteAccessEnabled = "remote_access_enabled"
        case nodeEnabled = "node_enabled"
        case serverEnabled = "server_enabled"
    }
}

public struct WorldTokenParams: Codable, Sendable {
    public var id: String

    public init(id: String) {
        self.id = id
    }

    private enum CodingKeys: String, CodingKey {
        case id = "id"
    }
}

public struct PendingInput: Codable, Sendable {
    public var itemID: ItemID
    public var preview: String
    public var imageCount: Int
    public var isSteer: Bool

    public init(itemID: ItemID, preview: String, imageCount: Int, isSteer: Bool) {
        self.itemID = itemID
        self.preview = preview
        self.imageCount = imageCount
        self.isSteer = isSteer
    }

    private enum CodingKeys: String, CodingKey {
        case itemID = "item_id"
        case preview = "preview"
        case imageCount = "image_count"
        case isSteer = "is_steer"
    }
}

public enum SessionInputMode: RawRepresentable, Codable, Sendable, Equatable {
    case idleOnly
    case interrupt
    case normal
    case steer
    case unknownValue(String)

    public init(rawValue: String) {
        switch rawValue {
        case "idle_only": self = .idleOnly
        case "interrupt": self = .interrupt
        case "normal": self = .normal
        case "steer": self = .steer
        default: self = .unknownValue(rawValue)
        }
    }

    public var rawValue: String {
        switch self {
        case .idleOnly: "idle_only"
        case .interrupt: "interrupt"
        case .normal: "normal"
        case .steer: "steer"
        case .unknownValue(let value): value
        }
    }

    public init(from decoder: Decoder) throws {
        self.init(rawValue: try decoder.singleValueContainer().decode(String.self))
    }

    public func encode(to encoder: Encoder) throws {
        var value = encoder.singleValueContainer()
        try value.encode(rawValue)
    }
}

public struct SessionPendingInputs: Codable, Sendable {
    public var steerTurnID: TurnID?
    public var inputs: [PendingInput]?

    public init(steerTurnID: TurnID? = nil, inputs: [PendingInput]? = nil) {
        self.steerTurnID = steerTurnID
        self.inputs = inputs
    }

    private enum CodingKeys: String, CodingKey {
        case steerTurnID = "steer_turn_id"
        case inputs = "inputs"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.steerTurnID = try fields.decodeIfPresent(TurnID.self, forKey: .steerTurnID)
        self.inputs = try fields.decodeIfPresent([PendingInput].self, forKey: .inputs)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encodeIfPresent(self.steerTurnID, forKey: .steerTurnID)
        try fields.encode(self.inputs, forKey: .inputs)
    }
}

public enum SessionState: RawRepresentable, Codable, Sendable, Equatable {
    case idle
    case running
    case stopped
    case stopping
    case unknownValue(String)

    public init(rawValue: String) {
        switch rawValue {
        case "idle": self = .idle
        case "running": self = .running
        case "stopped": self = .stopped
        case "stopping": self = .stopping
        default: self = .unknownValue(rawValue)
        }
    }

    public var rawValue: String {
        switch self {
        case .idle: "idle"
        case .running: "running"
        case .stopped: "stopped"
        case .stopping: "stopping"
        case .unknownValue(let value): value
        }
    }

    public init(from decoder: Decoder) throws {
        self.init(rawValue: try decoder.singleValueContainer().decode(String.self))
    }

    public func encode(to encoder: Encoder) throws {
        var value = encoder.singleValueContainer()
        try value.encode(rawValue)
    }
}

public struct SkillInfo: Codable, Sendable {
    public var name: String
    public var description: String
    public var path: String
    public var executor: String
    public var disabled: Bool?

    public init(name: String, description: String, path: String, executor: String, disabled: Bool? = nil) {
        self.name = name
        self.description = description
        self.path = path
        self.executor = executor
        self.disabled = disabled
    }

    private enum CodingKeys: String, CodingKey {
        case name = "name"
        case description = "description"
        case path = "path"
        case executor = "executor"
        case disabled = "disabled"
    }
}

public enum Direction: RawRepresentable, Codable, Sendable, Equatable {
    case asc
    case desc
    case unknownValue(String)

    public init(rawValue: String) {
        switch rawValue {
        case "asc": self = .asc
        case "desc": self = .desc
        default: self = .unknownValue(rawValue)
        }
    }

    public var rawValue: String {
        switch self {
        case .asc: "asc"
        case .desc: "desc"
        case .unknownValue(let value): value
        }
    }

    public init(from decoder: Decoder) throws {
        self.init(rawValue: try decoder.singleValueContainer().decode(String.self))
    }

    public func encode(to encoder: Encoder) throws {
        var value = encoder.singleValueContainer()
        try value.encode(rawValue)
    }
}

public struct Order: Codable, Sendable {
    public var by: OrderBy?
    public var direction: Direction?

    public init(by: OrderBy? = nil, direction: Direction? = nil) {
        self.by = by
        self.direction = direction
    }

    private enum CodingKeys: String, CodingKey {
        case by = "by"
        case direction = "direction"
    }
}

public enum OrderBy: RawRepresentable, Codable, Sendable, Equatable {
    case key
    case updatedAt
    case unknownValue(String)

    public init(rawValue: String) {
        switch rawValue {
        case "key": self = .key
        case "updated_at": self = .updatedAt
        default: self = .unknownValue(rawValue)
        }
    }

    public var rawValue: String {
        switch self {
        case .key: "key"
        case .updatedAt: "updated_at"
        case .unknownValue(let value): value
        }
    }

    public init(from decoder: Decoder) throws {
        self.init(rawValue: try decoder.singleValueContainer().decode(String.self))
    }

    public func encode(to encoder: Encoder) throws {
        var value = encoder.singleValueContainer()
        try value.encode(rawValue)
    }
}

public typealias Ordinal = UInt64

public struct FileCopyResult: Codable, Sendable {
    public var targetPath: String
    public var bytes: Int64
    public var overwritten: Bool

    public init(targetPath: String, bytes: Int64, overwritten: Bool) {
        self.targetPath = targetPath
        self.bytes = bytes
        self.overwritten = overwritten
    }

    private enum CodingKeys: String, CodingKey {
        case targetPath = "target_path"
        case bytes = "bytes"
        case overwritten = "overwritten"
    }
}

public struct ForwardRequest: Codable, Sendable {
    public var conversationID: ConversationID
    public var to: String
    public var itemIDs: [ItemID]?
    public var note: String?

    public init(conversationID: ConversationID, to: String, itemIDs: [ItemID]? = nil, note: String? = nil) {
        self.conversationID = conversationID
        self.to = to
        self.itemIDs = itemIDs
        self.note = note
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case to = "to"
        case itemIDs = "item_ids"
        case note = "note"
    }
}

public struct InspectNodeRequest: Codable, Sendable {
    public var to: String
    public var agentName: String?
    public var search: String?
    public var cwd: String?
    public var limit: Int?

    public init(to: String, agentName: String? = nil, search: String? = nil, cwd: String? = nil, limit: Int? = nil) {
        self.to = to
        self.agentName = agentName
        self.search = search
        self.cwd = cwd
        self.limit = limit
    }

    private enum CodingKeys: String, CodingKey {
        case to = "to"
        case agentName = "agent_name"
        case search = "search"
        case cwd = "cwd"
        case limit = "limit"
    }
}

public struct InspectNodeResult: Codable, Sendable {
    public var agents: [AgentInfo]?
    public var models: [ModelDefinition?]?
    public var agentDefaultModel: ModelRef?
    public var defaultCwd: String
    public var conversations: [RemoteConversationSummary]?

    public init(agents: [AgentInfo]? = nil, models: [ModelDefinition?]? = nil, agentDefaultModel: ModelRef? = nil, defaultCwd: String, conversations: [RemoteConversationSummary]? = nil) {
        self.agents = agents
        self.models = models
        self.agentDefaultModel = agentDefaultModel
        self.defaultCwd = defaultCwd
        self.conversations = conversations
    }

    private enum CodingKeys: String, CodingKey {
        case agents = "agents"
        case models = "models"
        case agentDefaultModel = "agent_default_model"
        case defaultCwd = "default_cwd"
        case conversations = "conversations"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.agents = try fields.decodeIfPresent([AgentInfo].self, forKey: .agents)
        self.models = try fields.decodeIfPresent([ModelDefinition?].self, forKey: .models)
        self.agentDefaultModel = try fields.decodeIfPresent(ModelRef.self, forKey: .agentDefaultModel)
        self.defaultCwd = try fields.decode(String.self, forKey: .defaultCwd)
        self.conversations = try fields.decodeIfPresent([RemoteConversationSummary].self, forKey: .conversations)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.agents, forKey: .agents)
        try fields.encode(self.models, forKey: .models)
        try fields.encodeIfPresent(self.agentDefaultModel, forKey: .agentDefaultModel)
        try fields.encode(self.defaultCwd, forKey: .defaultCwd)
        try fields.encode(self.conversations, forKey: .conversations)
    }
}

public struct InterruptSessionRequest: Codable, Sendable {
    public var threadID: String?
    public var to: String?
    public var conversationID: ConversationID?
    public var sessionID: SessionID?
    public var sourceConversationID: ConversationID?

    public init(threadID: String? = nil, to: String? = nil, conversationID: ConversationID? = nil, sessionID: SessionID? = nil, sourceConversationID: ConversationID? = nil) {
        self.threadID = threadID
        self.to = to
        self.conversationID = conversationID
        self.sessionID = sessionID
        self.sourceConversationID = sourceConversationID
    }

    private enum CodingKeys: String, CodingKey {
        case threadID = "thread_id"
        case to = "to"
        case conversationID = "conversation_id"
        case sessionID = "session_id"
        case sourceConversationID = "source_conversation_id"
    }
}

public struct InterruptSessionResult: Codable, Sendable {
    public var conversationID: ConversationID
    public var sessionID: SessionID
    public var turnID: TurnID?
    public var status: String

    public init(conversationID: ConversationID, sessionID: SessionID, turnID: TurnID? = nil, status: String) {
        self.conversationID = conversationID
        self.sessionID = sessionID
        self.turnID = turnID
        self.status = status
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case sessionID = "session_id"
        case turnID = "turn_id"
        case status = "status"
    }
}

public struct ListMessagesParams: Codable, Sendable {
    public var direction: String?
    public var peerAddresses: [String]?
    public var kind: String?
    public var status: String?
    public var conversationID: String?
    public var threadID: String?
    public var limit: Int?
    public var cursorID: String?

    public init(direction: String? = nil, peerAddresses: [String]? = nil, kind: String? = nil, status: String? = nil, conversationID: String? = nil, threadID: String? = nil, limit: Int? = nil, cursorID: String? = nil) {
        self.direction = direction
        self.peerAddresses = peerAddresses
        self.kind = kind
        self.status = status
        self.conversationID = conversationID
        self.threadID = threadID
        self.limit = limit
        self.cursorID = cursorID
    }

    private enum CodingKeys: String, CodingKey {
        case direction = "direction"
        case peerAddresses = "peer_addr"
        case kind = "kind"
        case status = "status"
        case conversationID = "conversation_id"
        case threadID = "thread_id"
        case limit = "limit"
        case cursorID = "cursor_id"
    }
}

public struct ListPeersResult: Codable, Sendable {
    public var recent: [RecentContact]?
    public var peers: [WorldPeer]?

    public init(recent: [RecentContact]? = nil, peers: [WorldPeer]? = nil) {
        self.recent = recent
        self.peers = peers
    }

    private enum CodingKeys: String, CodingKey {
        case recent = "recent"
        case peers = "peers"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.recent = try fields.decodeIfPresent([RecentContact].self, forKey: .recent)
        self.peers = try fields.decodeIfPresent([WorldPeer].self, forKey: .peers)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.recent, forKey: .recent)
        try fields.encode(self.peers, forKey: .peers)
    }
}

public struct ListThreadsParams: Codable, Sendable {
    public var conversationID: String?
    public var limit: Int?
    public var cursorID: String?
    public var cursorUpdatedAt: Int64?

    public init(conversationID: String? = nil, limit: Int? = nil, cursorID: String? = nil, cursorUpdatedAt: Int64? = nil) {
        self.conversationID = conversationID
        self.limit = limit
        self.cursorID = cursorID
        self.cursorUpdatedAt = cursorUpdatedAt
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case limit = "limit"
        case cursorID = "cursor_id"
        case cursorUpdatedAt = "cursor_updated_at"
    }
}

public struct MessagePage: Codable, Sendable {
    public var items: [WorldMessage]?
    public var nextCursor: RecordCursorString?

    public init(items: [WorldMessage]? = nil, nextCursor: RecordCursorString? = nil) {
        self.items = items
        self.nextCursor = nextCursor
    }

    private enum CodingKeys: String, CodingKey {
        case items = "items"
        case nextCursor = "next_cursor"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.items = try fields.decodeIfPresent([WorldMessage].self, forKey: .items)
        self.nextCursor = try fields.decodeIfPresent(RecordCursorString.self, forKey: .nextCursor)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.items, forKey: .items)
        try fields.encodeIfPresent(self.nextCursor, forKey: .nextCursor)
    }
}

public struct MessageRunOptions: Codable, Sendable {
    public var conversationID: String?
    public var sessionID: String?
    public var mode: String?
    public var model: String?
    public var reasoningEffort: String?
    public var cwd: String?
    public var initialOptions: [ExternalOptionSelection]?

    public init(conversationID: String? = nil, sessionID: String? = nil, mode: String? = nil, model: String? = nil, reasoningEffort: String? = nil, cwd: String? = nil, initialOptions: [ExternalOptionSelection]? = nil) {
        self.conversationID = conversationID
        self.sessionID = sessionID
        self.mode = mode
        self.model = model
        self.reasoningEffort = reasoningEffort
        self.cwd = cwd
        self.initialOptions = initialOptions
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case sessionID = "session_id"
        case mode = "mode"
        case model = "model"
        case reasoningEffort = "reasoning_effort"
        case cwd = "cwd"
        case initialOptions = "initial_options"
    }
}

public struct NodeNotification: Codable, Sendable {
    public var event: String
    public var data: JSONValue

    public init(event: String, data: JSONValue) {
        self.event = event
        self.data = data
    }

    private enum CodingKeys: String, CodingKey {
        case event = "event"
        case data = "data"
    }
}

public struct NodeStatus: Codable, Sendable {
    public var revoked: Bool
    public var enabled: Bool
    public var adminEnabled: Bool
    public var nodeAddr: String
    public var serverURL: String
    public var connected: Bool
    public var pendingOutboxCount: Int
    public var remoteAccessLocalOnly: Bool?
    public var remoteAccessRelays: [RelayStatus]?
    public var remoteAccessURL: String?
    public var relayAttachments: [RelayStatus]?

    public init(revoked: Bool, enabled: Bool, adminEnabled: Bool, nodeAddr: String, serverURL: String, connected: Bool, pendingOutboxCount: Int, remoteAccessLocalOnly: Bool? = nil, remoteAccessRelays: [RelayStatus]? = nil, remoteAccessURL: String? = nil, relayAttachments: [RelayStatus]? = nil) {
        self.revoked = revoked
        self.enabled = enabled
        self.adminEnabled = adminEnabled
        self.nodeAddr = nodeAddr
        self.serverURL = serverURL
        self.connected = connected
        self.pendingOutboxCount = pendingOutboxCount
        self.remoteAccessLocalOnly = remoteAccessLocalOnly
        self.remoteAccessRelays = remoteAccessRelays
        self.remoteAccessURL = remoteAccessURL
        self.relayAttachments = relayAttachments
    }

    private enum CodingKeys: String, CodingKey {
        case revoked = "revoked"
        case enabled = "enabled"
        case adminEnabled = "admin_enabled"
        case nodeAddr = "node_addr"
        case serverURL = "server_url"
        case connected = "connected"
        case pendingOutboxCount = "pending_outbox_count"
        case remoteAccessLocalOnly = "remote_access_local_only"
        case remoteAccessRelays = "remote_access_relays"
        case remoteAccessURL = "remote_access_url"
        case relayAttachments = "relay_attachments"
    }
}

public struct ReadConversationRequest: Codable, Sendable {
    public var threadID: String?
    public var to: String?
    public var conversationID: ConversationID?
    public var sessionID: SessionID?
    public var sourceConversationID: ConversationID?
    public var cursor: UInt64?
    public var limit: Int?

    public init(threadID: String? = nil, to: String? = nil, conversationID: ConversationID? = nil, sessionID: SessionID? = nil, sourceConversationID: ConversationID? = nil, cursor: UInt64? = nil, limit: Int? = nil) {
        self.threadID = threadID
        self.to = to
        self.conversationID = conversationID
        self.sessionID = sessionID
        self.sourceConversationID = sourceConversationID
        self.cursor = cursor
        self.limit = limit
    }

    private enum CodingKeys: String, CodingKey {
        case threadID = "thread_id"
        case to = "to"
        case conversationID = "conversation_id"
        case sessionID = "session_id"
        case sourceConversationID = "source_conversation_id"
        case cursor = "cursor"
        case limit = "limit"
    }
}

public struct ReadConversationResult: Codable, Sendable {
    public var conversationID: ConversationID
    public var sessionID: SessionID
    public var title: String
    public var cwd: String
    public var sessions: [RemoteSessionSummary]?
    public var items: [LoggedItem]?
    public var nextCursor: UInt64

    public init(conversationID: ConversationID, sessionID: SessionID, title: String, cwd: String, sessions: [RemoteSessionSummary]? = nil, items: [LoggedItem]? = nil, nextCursor: UInt64) {
        self.conversationID = conversationID
        self.sessionID = sessionID
        self.title = title
        self.cwd = cwd
        self.sessions = sessions
        self.items = items
        self.nextCursor = nextCursor
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case sessionID = "session_id"
        case title = "title"
        case cwd = "cwd"
        case sessions = "sessions"
        case items = "items"
        case nextCursor = "next_cursor"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.conversationID = try fields.decode(ConversationID.self, forKey: .conversationID)
        self.sessionID = try fields.decode(SessionID.self, forKey: .sessionID)
        self.title = try fields.decode(String.self, forKey: .title)
        self.cwd = try fields.decode(String.self, forKey: .cwd)
        self.sessions = try fields.decodeIfPresent([RemoteSessionSummary].self, forKey: .sessions)
        self.items = try fields.decodeIfPresent([LoggedItem].self, forKey: .items)
        self.nextCursor = try fields.decode(UInt64.self, forKey: .nextCursor)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.conversationID, forKey: .conversationID)
        try fields.encode(self.sessionID, forKey: .sessionID)
        try fields.encode(self.title, forKey: .title)
        try fields.encode(self.cwd, forKey: .cwd)
        try fields.encode(self.sessions, forKey: .sessions)
        try fields.encode(self.items, forKey: .items)
        try fields.encode(self.nextCursor, forKey: .nextCursor)
    }
}

public struct RecentContact: Codable, Sendable {
    public var address: String
    public var threadID: String

    public init(address: String, threadID: String) {
        self.address = address
        self.threadID = threadID
    }

    private enum CodingKeys: String, CodingKey {
        case address = "address"
        case threadID = "thread_id"
    }
}

public struct RelayStatus: Codable, Sendable {
    public var url: String
    public var implicit: Bool
    public var connected: Bool

    public init(url: String, implicit: Bool, connected: Bool) {
        self.url = url
        self.implicit = implicit
        self.connected = connected
    }

    private enum CodingKeys: String, CodingKey {
        case url = "url"
        case implicit = "implicit"
        case connected = "connected"
    }
}

public struct RemoteConversationSummary: Codable, Sendable {
    public var conversationID: ConversationID
    public var rootSessionID: SessionID
    public var title: String
    public var cwd: String
    public var updatedAt: Int64
    public var running: Bool

    public init(conversationID: ConversationID, rootSessionID: SessionID, title: String, cwd: String, updatedAt: Int64, running: Bool) {
        self.conversationID = conversationID
        self.rootSessionID = rootSessionID
        self.title = title
        self.cwd = cwd
        self.updatedAt = updatedAt
        self.running = running
    }

    private enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case rootSessionID = "root_session_id"
        case title = "title"
        case cwd = "cwd"
        case updatedAt = "updated_at"
        case running = "running"
    }
}

public struct RemoteSessionSummary: Codable, Sendable {
    public var sessionID: SessionID
    public var parentSessionID: SessionID?
    public var taskName: String?
    public var agentName: String
    public var model: ModelSelection?
    public var running: Bool

    public init(sessionID: SessionID, parentSessionID: SessionID? = nil, taskName: String? = nil, agentName: String, model: ModelSelection? = nil, running: Bool) {
        self.sessionID = sessionID
        self.parentSessionID = parentSessionID
        self.taskName = taskName
        self.agentName = agentName
        self.model = model
        self.running = running
    }

    private enum CodingKeys: String, CodingKey {
        case sessionID = "session_id"
        case parentSessionID = "parent_session_id"
        case taskName = "task_name"
        case agentName = "agent_name"
        case model = "model"
        case running = "running"
    }
}

public struct SendMessageRequest: Codable, Sendable {
    public var to: String
    public var message: String
    public var subject: String?
    public var threadID: String?
    public var sourceConversationID: String?
    public var sourceSessionID: String?
    public var runOptions: MessageRunOptions?
    public var wait: Bool?

    public init(to: String, message: String, subject: String? = nil, threadID: String? = nil, sourceConversationID: String? = nil, sourceSessionID: String? = nil, runOptions: MessageRunOptions? = nil, wait: Bool? = nil) {
        self.to = to
        self.message = message
        self.subject = subject
        self.threadID = threadID
        self.sourceConversationID = sourceConversationID
        self.sourceSessionID = sourceSessionID
        self.runOptions = runOptions
        self.wait = wait
    }

    private enum CodingKeys: String, CodingKey {
        case to = "to"
        case message = "message"
        case subject = "subject"
        case threadID = "thread_id"
        case sourceConversationID = "source_conversation_id"
        case sourceSessionID = "source_session_id"
        case runOptions = "run_options"
        case wait = "wait"
    }
}

public struct ThreadBinding: Codable, Sendable {
    public var peerDomain: String
    public var target: String
    public var threadID: String
    public var conversationID: String
    public var peerAddr: String
    public var direction: String
    public var targetSessionID: String?
    public var requiresControl: Bool?
    public var remainingHops: Int
    public var createdAt: Int64

    public init(peerDomain: String, target: String, threadID: String, conversationID: String, peerAddr: String, direction: String, targetSessionID: String? = nil, requiresControl: Bool? = nil, remainingHops: Int, createdAt: Int64) {
        self.peerDomain = peerDomain
        self.target = target
        self.threadID = threadID
        self.conversationID = conversationID
        self.peerAddr = peerAddr
        self.direction = direction
        self.targetSessionID = targetSessionID
        self.requiresControl = requiresControl
        self.remainingHops = remainingHops
        self.createdAt = createdAt
    }

    private enum CodingKeys: String, CodingKey {
        case peerDomain = "peer_domain"
        case target = "target"
        case threadID = "thread_id"
        case conversationID = "conversation_id"
        case peerAddr = "peer_addr"
        case direction = "direction"
        case targetSessionID = "target_session_id"
        case requiresControl = "requires_control"
        case remainingHops = "remaining_hops"
        case createdAt = "created_at"
    }
}

public struct ThreadPage: Codable, Sendable {
    public var items: [ThreadBinding]?
    public var nextCursor: RecordCursorString?

    public init(items: [ThreadBinding]? = nil, nextCursor: RecordCursorString? = nil) {
        self.items = items
        self.nextCursor = nextCursor
    }

    private enum CodingKeys: String, CodingKey {
        case items = "items"
        case nextCursor = "next_cursor"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.items = try fields.decodeIfPresent([ThreadBinding].self, forKey: .items)
        self.nextCursor = try fields.decodeIfPresent(RecordCursorString.self, forKey: .nextCursor)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.items, forKey: .items)
        try fields.encodeIfPresent(self.nextCursor, forKey: .nextCursor)
    }
}

public struct WorldMessage: Codable, Sendable {
    public var messageID: String
    public var threadID: String
    public var direction: WorldMessageDirection
    public var peerAddr: String
    public var target: String?
    public var kind: String
    public var conversationID: String?
    public var sourceSessionID: String?
    public var runOptions: MessageRunOptions?
    public var subject: String?
    public var body: String
    public var inReplyTo: String?
    public var hopLimit: Int
    public var status: WorldMessageStatus
    public var replyBody: String?
    public var errorCode: String?
    public var errorText: String?
    public var notifyConversation: Bool
    public var receivedSequence: UInt64?
    public var createdAt: Int64
    public var updatedAt: Int64

    public init(messageID: String, threadID: String, direction: WorldMessageDirection, peerAddr: String, target: String? = nil, kind: String, conversationID: String? = nil, sourceSessionID: String? = nil, runOptions: MessageRunOptions? = nil, subject: String? = nil, body: String, inReplyTo: String? = nil, hopLimit: Int, status: WorldMessageStatus, replyBody: String? = nil, errorCode: String? = nil, errorText: String? = nil, notifyConversation: Bool, receivedSequence: UInt64? = nil, createdAt: Int64, updatedAt: Int64) {
        self.messageID = messageID
        self.threadID = threadID
        self.direction = direction
        self.peerAddr = peerAddr
        self.target = target
        self.kind = kind
        self.conversationID = conversationID
        self.sourceSessionID = sourceSessionID
        self.runOptions = runOptions
        self.subject = subject
        self.body = body
        self.inReplyTo = inReplyTo
        self.hopLimit = hopLimit
        self.status = status
        self.replyBody = replyBody
        self.errorCode = errorCode
        self.errorText = errorText
        self.notifyConversation = notifyConversation
        self.receivedSequence = receivedSequence
        self.createdAt = createdAt
        self.updatedAt = updatedAt
    }

    private enum CodingKeys: String, CodingKey {
        case messageID = "message_id"
        case threadID = "thread_id"
        case direction = "direction"
        case peerAddr = "peer_addr"
        case target = "target"
        case kind = "kind"
        case conversationID = "conversation_id"
        case sourceSessionID = "source_session_id"
        case runOptions = "run_options"
        case subject = "subject"
        case body = "body"
        case inReplyTo = "in_reply_to"
        case hopLimit = "hop_limit"
        case status = "status"
        case replyBody = "reply_body"
        case errorCode = "error_code"
        case errorText = "error_text"
        case notifyConversation = "notify_conversation"
        case receivedSequence = "received_sequence"
        case createdAt = "created_at"
        case updatedAt = "updated_at"
    }
}

public enum WorldMessageDirection: RawRepresentable, Codable, Sendable, Equatable {
    case inbound
    case outbound
    case unknownValue(String)

    public init(rawValue: String) {
        switch rawValue {
        case "inbound": self = .inbound
        case "outbound": self = .outbound
        default: self = .unknownValue(rawValue)
        }
    }

    public var rawValue: String {
        switch self {
        case .inbound: "inbound"
        case .outbound: "outbound"
        case .unknownValue(let value): value
        }
    }

    public init(from decoder: Decoder) throws {
        self.init(rawValue: try decoder.singleValueContainer().decode(String.self))
    }

    public func encode(to encoder: Encoder) throws {
        var value = encoder.singleValueContainer()
        try value.encode(rawValue)
    }
}

public enum WorldMessageStatus: RawRepresentable, Codable, Sendable, Equatable {
    case accepted
    case cancelled
    case completed
    case failed
    case pendingOffline
    case remoteRunning
    case replied
    case running
    case sending
    case unknown
    case unknownValue(String)

    public init(rawValue: String) {
        switch rawValue {
        case "accepted": self = .accepted
        case "cancelled": self = .cancelled
        case "completed": self = .completed
        case "failed": self = .failed
        case "pending_offline": self = .pendingOffline
        case "remote_running": self = .remoteRunning
        case "replied": self = .replied
        case "running": self = .running
        case "sending": self = .sending
        case "unknown": self = .unknown
        default: self = .unknownValue(rawValue)
        }
    }

    public var rawValue: String {
        switch self {
        case .accepted: "accepted"
        case .cancelled: "cancelled"
        case .completed: "completed"
        case .failed: "failed"
        case .pendingOffline: "pending_offline"
        case .remoteRunning: "remote_running"
        case .replied: "replied"
        case .running: "running"
        case .sending: "sending"
        case .unknown: "unknown"
        case .unknownValue(let value): value
        }
    }

    public init(from decoder: Decoder) throws {
        self.init(rawValue: try decoder.singleValueContainer().decode(String.self))
    }

    public func encode(to encoder: Encoder) throws {
        var value = encoder.singleValueContainer()
        try value.encode(rawValue)
    }
}

public struct WorldPeer: Codable, Sendable {
    public var address: String
    public var nodeName: String
    public var online: Bool
    public var canControl: Bool
    public var description: String?
    public var targets: [AdvertisedTarget]?

    public init(address: String, nodeName: String, online: Bool, canControl: Bool, description: String? = nil, targets: [AdvertisedTarget]? = nil) {
        self.address = address
        self.nodeName = nodeName
        self.online = online
        self.canControl = canControl
        self.description = description
        self.targets = targets
    }

    private enum CodingKeys: String, CodingKey {
        case address = "address"
        case nodeName = "node_name"
        case online = "online"
        case canControl = "can_control"
        case description = "description"
        case targets = "targets"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.address = try fields.decode(String.self, forKey: .address)
        self.nodeName = try fields.decode(String.self, forKey: .nodeName)
        self.online = try fields.decode(Bool.self, forKey: .online)
        self.canControl = try fields.decode(Bool.self, forKey: .canControl)
        self.description = try fields.decodeIfPresent(String.self, forKey: .description)
        self.targets = try fields.decodeIfPresent([AdvertisedTarget].self, forKey: .targets)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.address, forKey: .address)
        try fields.encode(self.nodeName, forKey: .nodeName)
        try fields.encode(self.online, forKey: .online)
        try fields.encode(self.canControl, forKey: .canControl)
        try fields.encodeIfPresent(self.description, forKey: .description)
        try fields.encode(self.targets, forKey: .targets)
    }
}

public struct ACLMatrix: Codable, Sendable {
    public var nodes: [ACLMatrixNode]?
    public var cells: [[ACLMatrixCell]?]?

    public init(nodes: [ACLMatrixNode]? = nil, cells: [[ACLMatrixCell]?]? = nil) {
        self.nodes = nodes
        self.cells = cells
    }

    private enum CodingKeys: String, CodingKey {
        case nodes = "nodes"
        case cells = "cells"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.nodes = try fields.decodeIfPresent([ACLMatrixNode].self, forKey: .nodes)
        self.cells = try fields.decodeIfPresent([[ACLMatrixCell]?].self, forKey: .cells)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.nodes, forKey: .nodes)
        try fields.encode(self.cells, forKey: .cells)
    }
}

public struct ACLMatrixCell: Codable, Sendable {
    public var allowed: Bool
    public var ruleIndex: Int

    public init(allowed: Bool, ruleIndex: Int) {
        self.allowed = allowed
        self.ruleIndex = ruleIndex
    }

    private enum CodingKeys: String, CodingKey {
        case allowed = "allowed"
        case ruleIndex = "rule_index"
    }
}

public struct ACLMatrixNode: Codable, Sendable {
    public var name: String
    public var owner: String
    public var tags: [String]?

    public init(name: String, owner: String, tags: [String]? = nil) {
        self.name = name
        self.owner = owner
        self.tags = tags
    }

    private enum CodingKeys: String, CodingKey {
        case name = "name"
        case owner = "owner"
        case tags = "tags"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.name = try fields.decode(String.self, forKey: .name)
        self.owner = try fields.decode(String.self, forKey: .owner)
        self.tags = try fields.decodeIfPresent([String].self, forKey: .tags)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.name, forKey: .name)
        try fields.encode(self.owner, forKey: .owner)
        try fields.encode(self.tags, forKey: .tags)
    }
}

public struct ACLRule: Codable, Sendable {
    public var priority: Int
    public var from: [String]?
    public var to: [String]?
    public var action: String
    public var capabilities: [String]?

    public init(priority: Int, from: [String]? = nil, to: [String]? = nil, action: String, capabilities: [String]? = nil) {
        self.priority = priority
        self.from = from
        self.to = to
        self.action = action
        self.capabilities = capabilities
    }

    private enum CodingKeys: String, CodingKey {
        case priority = "priority"
        case from = "from"
        case to = "to"
        case action = "action"
        case capabilities = "capabilities"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.priority = try fields.decode(Int.self, forKey: .priority)
        self.from = try fields.decodeIfPresent([String].self, forKey: .from)
        self.to = try fields.decodeIfPresent([String].self, forKey: .to)
        self.action = try fields.decode(String.self, forKey: .action)
        self.capabilities = try fields.decodeIfPresent([String].self, forKey: .capabilities)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.priority, forKey: .priority)
        try fields.encode(self.from, forKey: .from)
        try fields.encode(self.to, forKey: .to)
        try fields.encode(self.action, forKey: .action)
        try fields.encodeIfPresent(self.capabilities, forKey: .capabilities)
    }
}

public struct AddDomainRequest: Codable, Sendable {
    public var card: String

    public init(card: String) {
        self.card = card
    }

    private enum CodingKeys: String, CodingKey {
        case card = "card"
    }
}

public struct AdminNode: Codable, Sendable {
    public var nodeID: String
    public var nodeName: String
    public var owner: String
    public var tags: [String]?
    public var signPublic: Data?
    public var boxPublic: Data?
    public var revokedAt: Int64
    public var createdAt: Int64
    public var domain: String
    public var online: Bool
    public var targets: [AdvertisedTarget]?

    public init(nodeID: String, nodeName: String, owner: String, tags: [String]? = nil, signPublic: Data? = nil, boxPublic: Data? = nil, revokedAt: Int64, createdAt: Int64, domain: String, online: Bool, targets: [AdvertisedTarget]? = nil) {
        self.nodeID = nodeID
        self.nodeName = nodeName
        self.owner = owner
        self.tags = tags
        self.signPublic = signPublic
        self.boxPublic = boxPublic
        self.revokedAt = revokedAt
        self.createdAt = createdAt
        self.domain = domain
        self.online = online
        self.targets = targets
    }

    private enum CodingKeys: String, CodingKey {
        case nodeID = "node_id"
        case nodeName = "node_name"
        case owner = "owner"
        case tags = "tags"
        case signPublic = "sign_public"
        case boxPublic = "box_public"
        case revokedAt = "revoked_at"
        case createdAt = "created_at"
        case domain = "domain"
        case online = "online"
        case targets = "targets"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.nodeID = try fields.decode(String.self, forKey: .nodeID)
        self.nodeName = try fields.decode(String.self, forKey: .nodeName)
        self.owner = try fields.decode(String.self, forKey: .owner)
        self.tags = try fields.decodeIfPresent([String].self, forKey: .tags)
        self.signPublic = try fields.decodeIfPresent(Data.self, forKey: .signPublic)
        self.boxPublic = try fields.decodeIfPresent(Data.self, forKey: .boxPublic)
        self.revokedAt = try fields.decode(Int64.self, forKey: .revokedAt)
        self.createdAt = try fields.decode(Int64.self, forKey: .createdAt)
        self.domain = try fields.decode(String.self, forKey: .domain)
        self.online = try fields.decode(Bool.self, forKey: .online)
        self.targets = try fields.decodeIfPresent([AdvertisedTarget].self, forKey: .targets)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.nodeID, forKey: .nodeID)
        try fields.encode(self.nodeName, forKey: .nodeName)
        try fields.encode(self.owner, forKey: .owner)
        try fields.encode(self.tags, forKey: .tags)
        try fields.encode(self.signPublic, forKey: .signPublic)
        try fields.encode(self.boxPublic, forKey: .boxPublic)
        try fields.encode(self.revokedAt, forKey: .revokedAt)
        try fields.encode(self.createdAt, forKey: .createdAt)
        try fields.encode(self.domain, forKey: .domain)
        try fields.encode(self.online, forKey: .online)
        try fields.encode(self.targets, forKey: .targets)
    }
}

public struct AdvertisedTarget: Codable, Sendable {
    public var name: String
    public var description: String?
    public var visibility: String

    public init(name: String, description: String? = nil, visibility: String) {
        self.name = name
        self.description = description
        self.visibility = visibility
    }

    private enum CodingKeys: String, CodingKey {
        case name = "name"
        case description = "description"
        case visibility = "visibility"
    }
}

public struct CreateJoinTokenRequest: Codable, Sendable {
    public var owner: String
    public var tags: [String]?
    public var reusable: Bool
    public var expiresAt: Int64

    public init(owner: String, tags: [String]? = nil, reusable: Bool, expiresAt: Int64) {
        self.owner = owner
        self.tags = tags
        self.reusable = reusable
        self.expiresAt = expiresAt
    }

    private enum CodingKeys: String, CodingKey {
        case owner = "owner"
        case tags = "tags"
        case reusable = "reusable"
        case expiresAt = "expires_at"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.owner = try fields.decode(String.self, forKey: .owner)
        self.tags = try fields.decodeIfPresent([String].self, forKey: .tags)
        self.reusable = try fields.decode(Bool.self, forKey: .reusable)
        self.expiresAt = try fields.decode(Int64.self, forKey: .expiresAt)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.owner, forKey: .owner)
        try fields.encode(self.tags, forKey: .tags)
        try fields.encode(self.reusable, forKey: .reusable)
        try fields.encode(self.expiresAt, forKey: .expiresAt)
    }
}

public struct CreateJoinTokenResponse: Codable, Sendable {
    public var id: String
    public var owner: String
    public var tags: [String]?
    public var reusable: Bool
    public var usedCount: Int
    public var expiresAt: Int64
    public var revokedAt: Int64
    public var createdAt: Int64
    public var token: String

    public init(id: String, owner: String, tags: [String]? = nil, reusable: Bool, usedCount: Int, expiresAt: Int64, revokedAt: Int64, createdAt: Int64, token: String) {
        self.id = id
        self.owner = owner
        self.tags = tags
        self.reusable = reusable
        self.usedCount = usedCount
        self.expiresAt = expiresAt
        self.revokedAt = revokedAt
        self.createdAt = createdAt
        self.token = token
    }

    private enum CodingKeys: String, CodingKey {
        case id = "id"
        case owner = "owner"
        case tags = "tags"
        case reusable = "reusable"
        case usedCount = "used_count"
        case expiresAt = "expires_at"
        case revokedAt = "revoked_at"
        case createdAt = "created_at"
        case token = "token"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.id = try fields.decode(String.self, forKey: .id)
        self.owner = try fields.decode(String.self, forKey: .owner)
        self.tags = try fields.decodeIfPresent([String].self, forKey: .tags)
        self.reusable = try fields.decode(Bool.self, forKey: .reusable)
        self.usedCount = try fields.decode(Int.self, forKey: .usedCount)
        self.expiresAt = try fields.decode(Int64.self, forKey: .expiresAt)
        self.revokedAt = try fields.decode(Int64.self, forKey: .revokedAt)
        self.createdAt = try fields.decode(Int64.self, forKey: .createdAt)
        self.token = try fields.decode(String.self, forKey: .token)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.id, forKey: .id)
        try fields.encode(self.owner, forKey: .owner)
        try fields.encode(self.tags, forKey: .tags)
        try fields.encode(self.reusable, forKey: .reusable)
        try fields.encode(self.usedCount, forKey: .usedCount)
        try fields.encode(self.expiresAt, forKey: .expiresAt)
        try fields.encode(self.revokedAt, forKey: .revokedAt)
        try fields.encode(self.createdAt, forKey: .createdAt)
        try fields.encode(self.token, forKey: .token)
    }
}

public struct GetACLMatrixRequest: Codable, Sendable {
    public var rules: [ACLRule]?

    public init(rules: [ACLRule]? = nil) {
        self.rules = rules
    }

    private enum CodingKeys: String, CodingKey {
        case rules = "rules"
    }
}

public struct JoinTokenInfo: Codable, Sendable {
    public var id: String
    public var owner: String
    public var tags: [String]?
    public var reusable: Bool
    public var usedCount: Int
    public var expiresAt: Int64
    public var revokedAt: Int64
    public var createdAt: Int64

    public init(id: String, owner: String, tags: [String]? = nil, reusable: Bool, usedCount: Int, expiresAt: Int64, revokedAt: Int64, createdAt: Int64) {
        self.id = id
        self.owner = owner
        self.tags = tags
        self.reusable = reusable
        self.usedCount = usedCount
        self.expiresAt = expiresAt
        self.revokedAt = revokedAt
        self.createdAt = createdAt
    }

    private enum CodingKeys: String, CodingKey {
        case id = "id"
        case owner = "owner"
        case tags = "tags"
        case reusable = "reusable"
        case usedCount = "used_count"
        case expiresAt = "expires_at"
        case revokedAt = "revoked_at"
        case createdAt = "created_at"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.id = try fields.decode(String.self, forKey: .id)
        self.owner = try fields.decode(String.self, forKey: .owner)
        self.tags = try fields.decodeIfPresent([String].self, forKey: .tags)
        self.reusable = try fields.decode(Bool.self, forKey: .reusable)
        self.usedCount = try fields.decode(Int.self, forKey: .usedCount)
        self.expiresAt = try fields.decode(Int64.self, forKey: .expiresAt)
        self.revokedAt = try fields.decode(Int64.self, forKey: .revokedAt)
        self.createdAt = try fields.decode(Int64.self, forKey: .createdAt)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.id, forKey: .id)
        try fields.encode(self.owner, forKey: .owner)
        try fields.encode(self.tags, forKey: .tags)
        try fields.encode(self.reusable, forKey: .reusable)
        try fields.encode(self.usedCount, forKey: .usedCount)
        try fields.encode(self.expiresAt, forKey: .expiresAt)
        try fields.encode(self.revokedAt, forKey: .revokedAt)
        try fields.encode(self.createdAt, forKey: .createdAt)
    }
}

public struct ListDomainsResult: Codable, Sendable {
    public var domain: String
    public var domains: [PeerDomain]?
    public var selfCard: String

    public init(domain: String, domains: [PeerDomain]? = nil, selfCard: String) {
        self.domain = domain
        self.domains = domains
        self.selfCard = selfCard
    }

    private enum CodingKeys: String, CodingKey {
        case domain = "domain"
        case domains = "domains"
        case selfCard = "self_card"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.domain = try fields.decode(String.self, forKey: .domain)
        self.domains = try fields.decodeIfPresent([PeerDomain].self, forKey: .domains)
        self.selfCard = try fields.decode(String.self, forKey: .selfCard)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.domain, forKey: .domain)
        try fields.encode(self.domains, forKey: .domains)
        try fields.encode(self.selfCard, forKey: .selfCard)
    }
}

public struct ListUsersResult: Codable, Sendable {
    public var users: [WorldUser]?

    public init(users: [WorldUser]? = nil) {
        self.users = users
    }

    private enum CodingKeys: String, CodingKey {
        case users = "users"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.users = try fields.decodeIfPresent([WorldUser].self, forKey: .users)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.users, forKey: .users)
    }
}

public struct PeerDomain: Codable, Sendable {
    public var status: String?
    public var domain: String
    public var publicKey: Data?
    public var entries: PeerEntries
    public var addedAt: Int64?

    public init(status: String? = nil, domain: String, publicKey: Data? = nil, entries: PeerEntries, addedAt: Int64? = nil) {
        self.status = status
        self.domain = domain
        self.publicKey = publicKey
        self.entries = entries
        self.addedAt = addedAt
    }

    private enum CodingKeys: String, CodingKey {
        case status = "status"
        case domain = "domain"
        case publicKey = "public_key"
        case entries = "entries"
        case addedAt = "added_at"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.status = try fields.decodeIfPresent(String.self, forKey: .status)
        self.domain = try fields.decode(String.self, forKey: .domain)
        self.publicKey = try fields.decodeIfPresent(Data.self, forKey: .publicKey)
        self.entries = try fields.decode(PeerEntries.self, forKey: .entries)
        self.addedAt = try fields.decodeIfPresent(Int64.self, forKey: .addedAt)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encodeIfPresent(self.status, forKey: .status)
        try fields.encode(self.domain, forKey: .domain)
        try fields.encode(self.publicKey, forKey: .publicKey)
        try fields.encode(self.entries, forKey: .entries)
        try fields.encodeIfPresent(self.addedAt, forKey: .addedAt)
    }
}

public struct PeerEntries: Codable, Sendable {
    public var directURLs: [String]?
    public var relays: [String]?

    public init(directURLs: [String]? = nil, relays: [String]? = nil) {
        self.directURLs = directURLs
        self.relays = relays
    }

    private enum CodingKeys: String, CodingKey {
        case directURLs = "direct_urls"
        case relays = "relays"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        self.directURLs = try fields.decodeIfPresent([String].self, forKey: .directURLs)
        self.relays = try fields.decodeIfPresent([String].self, forKey: .relays)
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(self.directURLs, forKey: .directURLs)
        try fields.encode(self.relays, forKey: .relays)
    }
}

public struct WorldUser: Codable, Sendable {
    public var owner: String
    public var nodeCount: Int
    public var onlineCount: Int
    public var tokenCount: Int
    public var ruleCount: Int

    public init(owner: String, nodeCount: Int, onlineCount: Int, tokenCount: Int, ruleCount: Int) {
        self.owner = owner
        self.nodeCount = nodeCount
        self.onlineCount = onlineCount
        self.tokenCount = tokenCount
        self.ruleCount = ruleCount
    }

    private enum CodingKeys: String, CodingKey {
        case owner = "owner"
        case nodeCount = "node_count"
        case onlineCount = "online_count"
        case tokenCount = "token_count"
        case ruleCount = "rule_count"
    }
}

