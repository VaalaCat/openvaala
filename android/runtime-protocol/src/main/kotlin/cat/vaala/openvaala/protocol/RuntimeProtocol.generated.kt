// 由 internal/protocolgen 生成，不要手改

@file:OptIn(ExperimentalSerializationApi::class)

package cat.vaala.openvaala.protocol

import kotlinx.serialization.EncodeDefault
import kotlinx.serialization.ExperimentalSerializationApi
import kotlinx.serialization.KSerializer
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.SerializationException
import kotlinx.serialization.builtins.ListSerializer
import kotlinx.serialization.builtins.MapSerializer
import kotlinx.serialization.builtins.nullable
import kotlinx.serialization.builtins.serializer
import kotlinx.serialization.descriptors.PrimitiveKind
import kotlinx.serialization.descriptors.PrimitiveSerialDescriptor
import kotlinx.serialization.descriptors.SerialDescriptor
import kotlinx.serialization.descriptors.buildClassSerialDescriptor
import kotlinx.serialization.descriptors.nullable
import kotlinx.serialization.encoding.Decoder
import kotlinx.serialization.encoding.Encoder
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonDecoder
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonEncoder
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.JsonUnquotedLiteral
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive

// RuntimeJson 与 Go encoding/json 对齐：非 omit 的空值写 null，omit 字段为空时省略，忽略未知字段。
val RuntimeJson: Json = Json {
    encodeDefaults = true
    explicitNulls = true
    ignoreUnknownKeys = true
}

class RPCMethod<P, R>(val name: String, val params: KSerializer<P>, val reply: KSerializer<R>)

// ULongAsJsonNumberSerializer 按 JSON 数字原文读写无符号整数，不经过 Double 或 Long。
object ULongAsJsonNumberSerializer : KSerializer<ULong> {
    override val descriptor: SerialDescriptor =
        PrimitiveSerialDescriptor("cat.vaala.openvaala.protocol.ULongAsJsonNumber", PrimitiveKind.LONG)

    override fun deserialize(decoder: Decoder): ULong {
        val value = (decoder as JsonDecoder).decodeJsonElement() as? JsonPrimitive
        if (value == null || value.isString) throw SerializationException("expected an unsigned JSON number")
        return value.content.toULongOrNull() ?: throw SerializationException("expected an unsigned JSON number")
    }

    override fun serialize(encoder: Encoder, value: ULong) {
        (encoder as JsonEncoder).encodeJsonElement(JsonUnquotedLiteral(value.toString()))
    }
}

// PresentJsonElementSerializer 让可选任意 JSON 区分缺键（Kotlin null）和显式 null（JsonNull）。
object PresentJsonElementSerializer : KSerializer<JsonElement?> {
    override val descriptor: SerialDescriptor = JsonElement.serializer().descriptor.nullable

    override fun deserialize(decoder: Decoder): JsonElement = (decoder as JsonDecoder).decodeJsonElement()

    override fun serialize(encoder: Encoder, value: JsonElement?) {
        if (value == null) encoder.encodeNull() else (encoder as JsonEncoder).encodeJsonElement(value)
    }
}

// Base64ByteArraySerializer 与 Go []byte 一致，使用带填充的标准 Base64。
object Base64ByteArraySerializer : KSerializer<ByteArray> {
    override val descriptor: SerialDescriptor =
        PrimitiveSerialDescriptor("cat.vaala.openvaala.protocol.Base64ByteArray", PrimitiveKind.STRING)

    override fun deserialize(decoder: Decoder): ByteArray = java.util.Base64.getDecoder().decode(decoder.decodeString())

    override fun serialize(encoder: Encoder, value: ByteArray) {
        encoder.encodeString(java.util.Base64.getEncoder().encodeToString(value))
    }
}

const val runtimeProtocolVersion = "6"

object RuntimeMethods {
    val agentDelete = RPCMethod("agent/delete", AgentNameParams.serializer(), SetDefinitionsResult.serializer())
    val agentGet = RPCMethod("agent/get", AgentNameParams.serializer(), AgentConfig.serializer())
    val agentGetOptions = RPCMethod("agent/getOptions", AgentOptionsRequest.serializer(), ExternalOptions.serializer())
    val agentList = RPCMethod("agent/list", EmptyParams.serializer(), ListAgentsResult.serializer())
    val agentListSessions = RPCMethod("agent/listSessions", ExternalSessionsRequest.serializer(), ExternalSessionsResult.serializer())
    val agentPreviewSession = RPCMethod("agent/previewSession", ExternalSessionRequest.serializer(), ExternalSessionPreview.serializer())
    val agentSet = RPCMethod("agent/set", SetAgentParams.serializer(), SetDefinitionsResult.serializer())
    val attachmentUploadChunk = RPCMethod("attachment/uploadChunk", UploadAttachmentChunkParams.serializer(), UploadAttachmentChunkResult.serializer())
    val browserAttach = RPCMethod("browser/attach", AttachBrowserParams.serializer(), BrowserAttachResult.serializer())
    val browserControl = RPCMethod("browser/control", ControlBrowserParams.serializer(), EmptyResult.serializer())
    val browserDetach = RPCMethod("browser/detach", BrowserDetachParams.serializer(), EmptyResult.serializer())
    val browserList = RPCMethod("browser/list", ListBrowserSessionsParams.serializer(), ListBrowserSessionsResult.serializer())
    val browserPick = RPCMethod("browser/pick", BrowserPickParams.serializer(), BrowserElementInfo.serializer())
    val catalogAgentsList = RPCMethod("catalog/agents/list", EmptyParams.serializer(), ListAgentPresetsResult.serializer())
    val catalogModelsList = RPCMethod("catalog/models/list", ProviderIDParams.serializer(), ProviderModelsResult.serializer())
    val catalogProvidersList = RPCMethod("catalog/providers/list", EmptyParams.serializer(), ListCatalogProvidersResult.serializer())
    val configGetWorld = RPCMethod("config/getWorld", EmptyParams.serializer(), GetWorldResult.serializer())
    val configReload = RPCMethod("config/reload", EmptyParams.serializer(), SetDefinitionsResult.serializer())
    val configSetDefaultModel = RPCMethod("config/setDefaultModel", SetDefaultModelParams.serializer(), SetDefinitionsResult.serializer())
    val configSetWorld = RPCMethod("config/setWorld", SetWorldParams.serializer(), SetWorldResult.serializer())
    val conversationAppendContextItems = RPCMethod("conversation/appendContextItems", AppendContextItemsParams.serializer(), EmptyResult.serializer())
    val conversationCompact = RPCMethod("conversation/compact", ConversationParams.serializer(), CompactContextResult.serializer())
    val conversationCreate = RPCMethod("conversation/create", CreateConversationParams.serializer(), ConversationResult.serializer())
    val conversationDelete = RPCMethod("conversation/delete", ConversationParams.serializer(), EmptyResult.serializer())
    val conversationFork = RPCMethod("conversation/fork", ForkConversationParams.serializer(), ConversationResult.serializer())
    val conversationInterruptTurn = RPCMethod("conversation/interruptTurn", ConversationParams.serializer(), InterruptTurnResult.serializer())
    val conversationInterruptTurnWithInput = RPCMethod("conversation/interruptTurnWithInput", InterruptTurnWithInputParams.serializer(), EmptyResult.serializer())
    val conversationList = RPCMethod("conversation/list", ListConversationsParams.serializer(), ListConversationsResult.serializer())
    val conversationOpen = RPCMethod("conversation/open", OpenConversationParams.serializer(), ConversationResult.serializer())
    val conversationRead = RPCMethod("conversation/read", ConversationParams.serializer(), ConversationResult.serializer())
    val conversationRunningSubscribe = RPCMethod("conversation/running/subscribe", EmptyParams.serializer(), RunningConversations.serializer())
    val conversationRunningUnsubscribe = RPCMethod("conversation/running/unsubscribe", EmptyParams.serializer(), EmptyResult.serializer())
    val conversationSetArchived = RPCMethod("conversation/setArchived", SetConversationArchivedParams.serializer(), ConversationResult.serializer())
    val conversationSetClientExecutor = RPCMethod("conversation/setClientExecutor", SetClientExecutorParams.serializer(), EmptyResult.serializer())
    val conversationSetExecutorSettings = RPCMethod("conversation/setExecutorSettings", SetExecutorSettingsParams.serializer(), ConversationResult.serializer())
    val conversationSetTitle = RPCMethod("conversation/setTitle", SetConversationTitleParams.serializer(), EmptyResult.serializer())
    val conversationSteerInput = RPCMethod("conversation/steerInput", SteerInputParams.serializer(), EmptyResult.serializer())
    val conversationSubmitInput = RPCMethod("conversation/submitInput", SubmitInputParams.serializer(), SubmitInputResult.serializer())
    val conversationSubscribe = RPCMethod("conversation/subscribe", ConversationParams.serializer(), SubscribeConversationResult.serializer())
    val conversationUnsubscribe = RPCMethod("conversation/unsubscribe", ConversationParams.serializer(), EmptyResult.serializer())
    val conversationWithdrawInput = RPCMethod("conversation/withdrawInput", WithdrawInputParams.serializer(), WithdrawInputResult.serializer())
    val desktopAttach = RPCMethod("desktop/attach", AttachDesktopParams.serializer(), DesktopAttachResult.serializer())
    val desktopDetach = RPCMethod("desktop/detach", DesktopDetachParams.serializer(), EmptyResult.serializer())
    val desktopJoin = RPCMethod("desktop/join", JoinDesktopParams.serializer(), EmptyResult.serializer())
    val executorConfigList = RPCMethod("executor/config/list", EmptyParams.serializer(), ListExecutorConfigsResult.serializer())
    val executorCopyFile = RPCMethod("executor/copyFile", ExecutorCopyFileRequest.serializer(), FileCopyResult.serializer())
    val executorDelete = RPCMethod("executor/delete", DeleteExecutorParams.serializer(), SetDefinitionsResult.serializer())
    val executorExec = RPCMethod("executor/exec", ExecutorExecRequest.serializer(), ExecutorExecResult.serializer())
    val executorGetConnectCommands = RPCMethod("executor/getConnectCommands", GetExecutorConnectCommandsParams.serializer(), GetExecutorConnectCommandsResult.serializer())
    val executorList = RPCMethod("executor/list", ListExecutorsParams.serializer(), ListExecutorsResult.serializer())
    val executorListDirectories = RPCMethod("executor/listDirectories", ListDirectoriesParams.serializer(), WorkspaceDirectories.serializer())
    val executorResolveDirectory = RPCMethod("executor/resolveDirectory", ResolveDirectoryParams.serializer(), ResolveDirectoryResult.serializer())
    val executorSet = RPCMethod("executor/set", SetExecutorParams.serializer(), SetDefinitionsResult.serializer())
    val executorSetLocalDesktop = RPCMethod("executor/setLocalDesktop", SetLocalDesktopParams.serializer(), SetDefinitionsResult.serializer())
    val executorSshConfigHosts = RPCMethod("executor/sshConfigHosts", EmptyParams.serializer(), ListSSHConfigHostsResult.serializer())
    val executorSubscribe = RPCMethod("executor/subscribe", ExecutorStatusParams.serializer(), ExecutorStatusUpdatedParams.serializer())
    val executorTest = RPCMethod("executor/test", TestSSHExecutorParams.serializer(), TestSSHExecutorResult.serializer())
    val executorTool = RPCMethod("executor/tool", CallExecutorToolParams.serializer(), ToolResult.serializer())
    val executorUnsubscribe = RPCMethod("executor/unsubscribe", ExecutorStatusParams.serializer(), EmptyResult.serializer())
    val fileList = RPCMethod("file/list", ListFilesParams.serializer(), ListFilesResult.serializer())
    val fileRead = RPCMethod("file/read", ReadFileParams.serializer(), ReadFileResult.serializer())
    val fileWrite = RPCMethod("file/write", WriteFileParams.serializer(), WriteFileResult.serializer())
    val gitStatus = RPCMethod("git/status", GitStatusParams.serializer(), GitStatusResult.serializer())
    val hookList = RPCMethod("hook/list", EmptyParams.serializer(), ListHooksResult.serializer())
    val initialize = RPCMethod("initialize", InitializeParams.serializer(), InitializeResult.serializer())
    val mcpServerList = RPCMethod("mcpServer/list", ConversationParams.serializer(), ListMCPServersResult.serializer())
    val modelList = RPCMethod("model/list", ListModelsParams.serializer(), ModelList.serializer())
    val projectCreate = RPCMethod("project/create", ProjectParams.serializer(), Project.serializer())
    val projectDelete = RPCMethod("project/delete", ProjectParams.serializer(), EmptyResult.serializer())
    val projectList = RPCMethod("project/list", ListProjectsParams.serializer(), ListProjectsResult.serializer())
    val projectSetName = RPCMethod("project/setName", SetProjectNameParams.serializer(), EmptyResult.serializer())
    val providerDelete = RPCMethod("provider/delete", ProviderIDParams.serializer(), SetDefinitionsResult.serializer())
    val providerFetchModels = RPCMethod("provider/fetchModels", ProviderParams.serializer(), ProviderModelsResult.serializer())
    val providerList = RPCMethod("provider/list", EmptyParams.serializer(), ListProvidersResult.serializer())
    val providerSet = RPCMethod("provider/set", SetProviderParams.serializer(), SetDefinitionsResult.serializer())
    val serverPing = RPCMethod("server/ping", EmptyParams.serializer(), EmptyResult.serializer())
    val serverResetToken = RPCMethod("server/resetToken", EmptyParams.serializer(), ResetTokenResult.serializer())
    val sessionContextUsage = RPCMethod("session/contextUsage", SessionParams.serializer(), SessionContextUsage.serializer())
    val sessionDetach = RPCMethod("session/detach", SessionParams.serializer(), ConversationResult.serializer())
    val sessionDetails = RPCMethod("session/details", SessionParams.serializer(), SessionDetails.serializer())
    val sessionGet = RPCMethod("session/get", GetSessionParams.serializer(), SessionResult.serializer())
    val sessionHistory = RPCMethod("session/history", ReadSessionHistoryParams.serializer(), ListItemsResult.serializer())
    val sessionImport = RPCMethod("session/import", ImportSessionRequest.serializer(), ConversationResult.serializer())
    val sessionItemsList = RPCMethod("session/items/list", ListItemsParams.serializer(), ListItemsResult.serializer())
    val sessionList = RPCMethod("session/list", ListSessionsParams.serializer(), ListSessionsResult.serializer())
    val sessionReload = RPCMethod("session/reload", SessionParams.serializer(), EmptyResult.serializer())
    val sessionSend = RPCMethod("session/send", SendSessionParams.serializer(), SendSessionResult.serializer())
    val sessionSetAgent = RPCMethod("session/setAgent", SetSessionAgentParams.serializer(), SessionResult.serializer())
    val sessionSetModel = RPCMethod("session/setModel", SetSessionModelParams.serializer(), SessionResult.serializer())
    val sessionSetOption = RPCMethod("session/setOption", SetSessionOptionParams.serializer(), EmptyResult.serializer())
    val sessionSpawn = RPCMethod("session/spawn", SpawnSessionParams.serializer(), SpawnAgentResult.serializer())
    val sessionStop = RPCMethod("session/stop", StopSessionParams.serializer(), StopSessionResult.serializer())
    val sessionSubscribe = RPCMethod("session/subscribe", SessionParams.serializer(), SubscribeSessionResult.serializer())
    val sessionTurnsGet = RPCMethod("session/turns/get", GetTurnsParams.serializer(), GetTurnsResult.serializer())
    val sessionTurnsList = RPCMethod("session/turns/list", ListTurnsParams.serializer(), ListTurnsResult.serializer())
    val sessionUnsubscribe = RPCMethod("session/unsubscribe", SessionParams.serializer(), EmptyResult.serializer())
    val sessionUpdate = RPCMethod("session/update", UpdateSessionParams.serializer(), SessionResult.serializer())
    val sessionWait = RPCMethod("session/wait", WaitSessionParams.serializer(), WaitAgentResult.serializer())
    val skillGet = RPCMethod("skill/get", GetSkillParams.serializer(), GetSkillResult.serializer())
    val skillList = RPCMethod("skill/list", ListSkillsParams.serializer(), ListSerializer(SkillInfo.serializer()).nullable)
    val skillSetDisabled = RPCMethod("skill/setDisabled", SetSkillDisabledParams.serializer(), SetDefinitionsResult.serializer())
    val terminalAttach = RPCMethod("terminal/attach", TerminalAttachParams.serializer(), TerminalAttachResult.serializer())
    val terminalCapture = RPCMethod("terminal/capture", TerminalCaptureParams.serializer(), TerminalCaptureResult.serializer())
    val terminalClose = RPCMethod("terminal/close", TerminalParams.serializer(), EmptyResult.serializer())
    val terminalInput = RPCMethod("terminal/input", TerminalInputParams.serializer(), EmptyResult.serializer())
    val terminalOpen = RPCMethod("terminal/open", TerminalOpenParams.serializer(), TerminalOpenResult.serializer())
    val terminalReset = RPCMethod("terminal/reset", TerminalParams.serializer(), EmptyResult.serializer())
    val terminalSubscribe = RPCMethod("terminal/subscribe", EmptyParams.serializer(), TerminalListResult.serializer())
    val terminalUnsubscribe = RPCMethod("terminal/unsubscribe", EmptyParams.serializer(), EmptyResult.serializer())
    val worldAdminAcceptDomain = RPCMethod("world/admin/acceptDomain", WorldDomainParams.serializer(), EmptyResult.serializer())
    val worldAdminAddDomain = RPCMethod("world/admin/addDomain", AddDomainRequest.serializer(), PeerDomain.serializer())
    val worldAdminCreateToken = RPCMethod("world/admin/createToken", CreateJoinTokenRequest.serializer(), CreateJoinTokenResponse.serializer())
    val worldAdminDeleteDomain = RPCMethod("world/admin/deleteDomain", WorldDomainParams.serializer(), EmptyResult.serializer())
    val worldAdminGetACL = RPCMethod("world/admin/getACL", EmptyParams.serializer(), ListSerializer(ACLRule.serializer()).nullable)
    val worldAdminGetACLMatrix = RPCMethod("world/admin/getACLMatrix", GetACLMatrixRequest.serializer(), ACLMatrix.serializer())
    val worldAdminListDomains = RPCMethod("world/admin/listDomains", EmptyParams.serializer(), ListDomainsResult.serializer())
    val worldAdminListNodes = RPCMethod("world/admin/listNodes", EmptyParams.serializer(), ListSerializer(AdminNode.serializer()).nullable)
    val worldAdminListTokens = RPCMethod("world/admin/listTokens", EmptyParams.serializer(), ListSerializer(JoinTokenInfo.serializer()).nullable)
    val worldAdminListUsers = RPCMethod("world/admin/listUsers", EmptyParams.serializer(), ListUsersResult.serializer())
    val worldAdminRejectDomain = RPCMethod("world/admin/rejectDomain", WorldDomainParams.serializer(), EmptyResult.serializer())
    val worldAdminReplaceACL = RPCMethod("world/admin/replaceACL", ListSerializer(ACLRule.serializer()).nullable, EmptyResult.serializer())
    val worldAdminRevokeNode = RPCMethod("world/admin/revokeNode", WorldNodeParams.serializer(), EmptyResult.serializer())
    val worldAdminRevokeOwner = RPCMethod("world/admin/revokeOwner", WorldOwnerParams.serializer(), EmptyResult.serializer())
    val worldAdminRevokeToken = RPCMethod("world/admin/revokeToken", WorldTokenParams.serializer(), EmptyResult.serializer())
    val worldCancelMessage = RPCMethod("world/cancelMessage", WorldMessageParams.serializer(), WorldMessage.serializer())
    val worldForward = RPCMethod("world/forward", ForwardRequest.serializer(), WorldMessage.serializer())
    val worldGetStatus = RPCMethod("world/getStatus", EmptyParams.serializer(), NodeStatus.serializer())
    val worldInspectPeer = RPCMethod("world/inspectPeer", InspectNodeRequest.serializer(), InspectNodeResult.serializer())
    val worldInterruptSession = RPCMethod("world/interruptSession", InterruptSessionRequest.serializer(), InterruptSessionResult.serializer())
    val worldListMessages = RPCMethod("world/listMessages", ListMessagesParams.serializer(), MessagePage.serializer())
    val worldListPeers = RPCMethod("world/listPeers", EmptyParams.serializer(), ListPeersResult.serializer())
    val worldListThreads = RPCMethod("world/listThreads", ListThreadsParams.serializer(), ThreadPage.serializer())
    val worldReadConversation = RPCMethod("world/readConversation", ReadConversationRequest.serializer(), ReadConversationResult.serializer())
    val worldSendMessage = RPCMethod("world/sendMessage", SendMessageRequest.serializer(), WorldMessage.serializer())
    val worldSubscribe = RPCMethod("world/subscribe", EmptyParams.serializer(), EmptyResult.serializer())
    val worldUnsubscribe = RPCMethod("world/unsubscribe", EmptyParams.serializer(), EmptyResult.serializer())
}

@Serializable(with = ServerNotification.Serializer::class)
sealed interface ServerNotification {
    val method: String

    data class BrowserClosed(val params: cat.vaala.openvaala.protocol.BrowserClosedParams) : ServerNotification {
        override val method: String get() = "browser/closed"
    }

    data class BrowserEvent(val params: cat.vaala.openvaala.protocol.BrowserMessageParams) : ServerNotification {
        override val method: String get() = "browser/event"
    }

    data class ClientMCPConnect(val params: cat.vaala.openvaala.protocol.ClientMCPConnectParams) : ServerNotification {
        override val method: String get() = "clientMCP/connect"
    }

    data class ClientMCPDisconnect(val params: cat.vaala.openvaala.protocol.ClientMCPDisconnectParams) : ServerNotification {
        override val method: String get() = "clientMCP/disconnect"
    }

    data class ClientMCPMessage(val params: cat.vaala.openvaala.protocol.ClientMCPMessageParams) : ServerNotification {
        override val method: String get() = "clientMCP/message"
    }

    data class ConversationRunningChanged(val params: cat.vaala.openvaala.protocol.RunningConversations) : ServerNotification {
        override val method: String get() = "conversation/runningChanged"
    }

    data class ConversationRunningClosed(val params: cat.vaala.openvaala.protocol.RunningConversationsClosedParams) : ServerNotification {
        override val method: String get() = "conversation/runningClosed"
    }

    data class ConversationTitleUpdated(val params: cat.vaala.openvaala.protocol.ConversationTitleUpdatedParams) : ServerNotification {
        override val method: String get() = "conversation/titleUpdated"
    }

    data class DesktopClosed(val params: cat.vaala.openvaala.protocol.DesktopClosedParams) : ServerNotification {
        override val method: String get() = "desktop/closed"
    }

    data class DesktopHostVersionMismatch(val params: cat.vaala.openvaala.protocol.DesktopHostVersionMismatchParams) : ServerNotification {
        override val method: String get() = "desktop/host_version_mismatch"
    }

    data class ExecutorCopyFileProgress(val params: cat.vaala.openvaala.protocol.ExecutorCopyFileProgressParams) : ServerNotification {
        override val method: String get() = "executor/copyFileProgress"
    }

    data class ExecutorStatusUpdated(val params: cat.vaala.openvaala.protocol.ExecutorStatusUpdatedParams) : ServerNotification {
        override val method: String get() = "executor/statusUpdated"
    }

    data class HookCompleted(val params: cat.vaala.openvaala.protocol.HookRunParams) : ServerNotification {
        override val method: String get() = "hook/completed"
    }

    data class HookStarted(val params: cat.vaala.openvaala.protocol.HookRunParams) : ServerNotification {
        override val method: String get() = "hook/started"
    }

    data class ItemCompleted(val params: cat.vaala.openvaala.protocol.ItemEventParams) : ServerNotification {
        override val method: String get() = "item/completed"
    }

    data class ItemDelta(val params: cat.vaala.openvaala.protocol.ItemEventParams) : ServerNotification {
        override val method: String get() = "item/delta"
    }

    data class ItemInterrupted(val params: cat.vaala.openvaala.protocol.ItemEventParams) : ServerNotification {
        override val method: String get() = "item/interrupted"
    }

    data class ItemStarted(val params: cat.vaala.openvaala.protocol.ItemEventParams) : ServerNotification {
        override val method: String get() = "item/started"
    }

    data class ItemToolProgress(val params: cat.vaala.openvaala.protocol.ItemEventParams) : ServerNotification {
        override val method: String get() = "item/toolProgress"
    }

    data class ItemsSaved(val params: cat.vaala.openvaala.protocol.ItemsSavedParams) : ServerNotification {
        override val method: String get() = "items/saved"
    }

    data class SessionExternalStateUpdated(val params: cat.vaala.openvaala.protocol.SessionExternalStateUpdatedParams) : ServerNotification {
        override val method: String get() = "session/externalStateUpdated"
    }

    data class SessionPendingInputsUpdated(val params: cat.vaala.openvaala.protocol.SessionPendingInputsUpdatedParams) : ServerNotification {
        override val method: String get() = "session/pendingInputsUpdated"
    }

    data class SessionStarted(val params: cat.vaala.openvaala.protocol.SessionStartedParams) : ServerNotification {
        override val method: String get() = "session/started"
    }

    data class SessionStatusUpdated(val params: cat.vaala.openvaala.protocol.SessionStatusUpdatedParams) : ServerNotification {
        override val method: String get() = "session/statusUpdated"
    }

    data class SessionStopped(val params: cat.vaala.openvaala.protocol.SessionStoppedParams) : ServerNotification {
        override val method: String get() = "session/stopped"
    }

    data class SubscriptionClosed(val params: cat.vaala.openvaala.protocol.SubscriptionClosedParams) : ServerNotification {
        override val method: String get() = "subscription/closed"
    }

    data class TerminalExited(val params: cat.vaala.openvaala.protocol.TerminalExitedParams) : ServerNotification {
        override val method: String get() = "terminal/exited"
    }

    data class TerminalListChanged(val params: cat.vaala.openvaala.protocol.TerminalListResult) : ServerNotification {
        override val method: String get() = "terminal/listChanged"
    }

    data class TerminalListClosed(val params: cat.vaala.openvaala.protocol.TerminalsClosedParams) : ServerNotification {
        override val method: String get() = "terminal/listClosed"
    }

    data class TerminalOutput(val params: cat.vaala.openvaala.protocol.TerminalOutputParams) : ServerNotification {
        override val method: String get() = "terminal/output"
    }

    data class TurnFinished(val params: cat.vaala.openvaala.protocol.TurnFinishedParams) : ServerNotification {
        override val method: String get() = "turn/finished"
    }

    data class TurnStarted(val params: cat.vaala.openvaala.protocol.TurnStartedParams) : ServerNotification {
        override val method: String get() = "turn/started"
    }

    data class WorldMessageUpdated(val params: cat.vaala.openvaala.protocol.NodeNotification) : ServerNotification {
        override val method: String get() = "world/messageUpdated"
    }

    data class WorldMessageUpdatedClosed(val params: cat.vaala.openvaala.protocol.WorldMessageUpdatedClosedParams) : ServerNotification {
        override val method: String get() = "world/messageUpdatedClosed"
    }

    data class Unknown(override val method: String, val params: JsonElement?) : ServerNotification

    object Serializer : KSerializer<ServerNotification> {
        override val descriptor: SerialDescriptor = buildClassSerialDescriptor("cat.vaala.openvaala.protocol.ServerNotification")

        override fun deserialize(decoder: Decoder): ServerNotification {
            val json = (decoder as JsonDecoder).json
            val fields = decoder.decodeJsonElement().jsonObject
            val method = fields["method"]?.jsonPrimitive?.content ?: throw SerializationException("ServerNotification has no method")
            return when (method) {
                "browser/closed" -> BrowserClosed(json.decodeFromJsonElement(cat.vaala.openvaala.protocol.BrowserClosedParams.serializer(), fields["params"] ?: JsonNull))
                "browser/event" -> BrowserEvent(json.decodeFromJsonElement(cat.vaala.openvaala.protocol.BrowserMessageParams.serializer(), fields["params"] ?: JsonNull))
                "clientMCP/connect" -> ClientMCPConnect(json.decodeFromJsonElement(cat.vaala.openvaala.protocol.ClientMCPConnectParams.serializer(), fields["params"] ?: JsonNull))
                "clientMCP/disconnect" -> ClientMCPDisconnect(json.decodeFromJsonElement(cat.vaala.openvaala.protocol.ClientMCPDisconnectParams.serializer(), fields["params"] ?: JsonNull))
                "clientMCP/message" -> ClientMCPMessage(json.decodeFromJsonElement(cat.vaala.openvaala.protocol.ClientMCPMessageParams.serializer(), fields["params"] ?: JsonNull))
                "conversation/runningChanged" -> ConversationRunningChanged(json.decodeFromJsonElement(cat.vaala.openvaala.protocol.RunningConversations.serializer(), fields["params"] ?: JsonNull))
                "conversation/runningClosed" -> ConversationRunningClosed(json.decodeFromJsonElement(cat.vaala.openvaala.protocol.RunningConversationsClosedParams.serializer(), fields["params"] ?: JsonNull))
                "conversation/titleUpdated" -> ConversationTitleUpdated(json.decodeFromJsonElement(cat.vaala.openvaala.protocol.ConversationTitleUpdatedParams.serializer(), fields["params"] ?: JsonNull))
                "desktop/closed" -> DesktopClosed(json.decodeFromJsonElement(cat.vaala.openvaala.protocol.DesktopClosedParams.serializer(), fields["params"] ?: JsonNull))
                "desktop/host_version_mismatch" -> DesktopHostVersionMismatch(json.decodeFromJsonElement(cat.vaala.openvaala.protocol.DesktopHostVersionMismatchParams.serializer(), fields["params"] ?: JsonNull))
                "executor/copyFileProgress" -> ExecutorCopyFileProgress(json.decodeFromJsonElement(cat.vaala.openvaala.protocol.ExecutorCopyFileProgressParams.serializer(), fields["params"] ?: JsonNull))
                "executor/statusUpdated" -> ExecutorStatusUpdated(json.decodeFromJsonElement(cat.vaala.openvaala.protocol.ExecutorStatusUpdatedParams.serializer(), fields["params"] ?: JsonNull))
                "hook/completed" -> HookCompleted(json.decodeFromJsonElement(cat.vaala.openvaala.protocol.HookRunParams.serializer(), fields["params"] ?: JsonNull))
                "hook/started" -> HookStarted(json.decodeFromJsonElement(cat.vaala.openvaala.protocol.HookRunParams.serializer(), fields["params"] ?: JsonNull))
                "item/completed" -> ItemCompleted(json.decodeFromJsonElement(cat.vaala.openvaala.protocol.ItemEventParams.serializer(), fields["params"] ?: JsonNull))
                "item/delta" -> ItemDelta(json.decodeFromJsonElement(cat.vaala.openvaala.protocol.ItemEventParams.serializer(), fields["params"] ?: JsonNull))
                "item/interrupted" -> ItemInterrupted(json.decodeFromJsonElement(cat.vaala.openvaala.protocol.ItemEventParams.serializer(), fields["params"] ?: JsonNull))
                "item/started" -> ItemStarted(json.decodeFromJsonElement(cat.vaala.openvaala.protocol.ItemEventParams.serializer(), fields["params"] ?: JsonNull))
                "item/toolProgress" -> ItemToolProgress(json.decodeFromJsonElement(cat.vaala.openvaala.protocol.ItemEventParams.serializer(), fields["params"] ?: JsonNull))
                "items/saved" -> ItemsSaved(json.decodeFromJsonElement(cat.vaala.openvaala.protocol.ItemsSavedParams.serializer(), fields["params"] ?: JsonNull))
                "session/externalStateUpdated" -> SessionExternalStateUpdated(json.decodeFromJsonElement(cat.vaala.openvaala.protocol.SessionExternalStateUpdatedParams.serializer(), fields["params"] ?: JsonNull))
                "session/pendingInputsUpdated" -> SessionPendingInputsUpdated(json.decodeFromJsonElement(cat.vaala.openvaala.protocol.SessionPendingInputsUpdatedParams.serializer(), fields["params"] ?: JsonNull))
                "session/started" -> SessionStarted(json.decodeFromJsonElement(cat.vaala.openvaala.protocol.SessionStartedParams.serializer(), fields["params"] ?: JsonNull))
                "session/statusUpdated" -> SessionStatusUpdated(json.decodeFromJsonElement(cat.vaala.openvaala.protocol.SessionStatusUpdatedParams.serializer(), fields["params"] ?: JsonNull))
                "session/stopped" -> SessionStopped(json.decodeFromJsonElement(cat.vaala.openvaala.protocol.SessionStoppedParams.serializer(), fields["params"] ?: JsonNull))
                "subscription/closed" -> SubscriptionClosed(json.decodeFromJsonElement(cat.vaala.openvaala.protocol.SubscriptionClosedParams.serializer(), fields["params"] ?: JsonNull))
                "terminal/exited" -> TerminalExited(json.decodeFromJsonElement(cat.vaala.openvaala.protocol.TerminalExitedParams.serializer(), fields["params"] ?: JsonNull))
                "terminal/listChanged" -> TerminalListChanged(json.decodeFromJsonElement(cat.vaala.openvaala.protocol.TerminalListResult.serializer(), fields["params"] ?: JsonNull))
                "terminal/listClosed" -> TerminalListClosed(json.decodeFromJsonElement(cat.vaala.openvaala.protocol.TerminalsClosedParams.serializer(), fields["params"] ?: JsonNull))
                "terminal/output" -> TerminalOutput(json.decodeFromJsonElement(cat.vaala.openvaala.protocol.TerminalOutputParams.serializer(), fields["params"] ?: JsonNull))
                "turn/finished" -> TurnFinished(json.decodeFromJsonElement(cat.vaala.openvaala.protocol.TurnFinishedParams.serializer(), fields["params"] ?: JsonNull))
                "turn/started" -> TurnStarted(json.decodeFromJsonElement(cat.vaala.openvaala.protocol.TurnStartedParams.serializer(), fields["params"] ?: JsonNull))
                "world/messageUpdated" -> WorldMessageUpdated(json.decodeFromJsonElement(cat.vaala.openvaala.protocol.NodeNotification.serializer(), fields["params"] ?: JsonNull))
                "world/messageUpdatedClosed" -> WorldMessageUpdatedClosed(json.decodeFromJsonElement(cat.vaala.openvaala.protocol.WorldMessageUpdatedClosedParams.serializer(), fields["params"] ?: JsonNull))
                else -> Unknown(method, fields["params"])
            }
        }

        override fun serialize(encoder: Encoder, value: ServerNotification) {
            val json = (encoder as JsonEncoder).json
            val params: JsonElement? = when (value) {
                is BrowserClosed -> json.encodeToJsonElement(cat.vaala.openvaala.protocol.BrowserClosedParams.serializer(), value.params)
                is BrowserEvent -> json.encodeToJsonElement(cat.vaala.openvaala.protocol.BrowserMessageParams.serializer(), value.params)
                is ClientMCPConnect -> json.encodeToJsonElement(cat.vaala.openvaala.protocol.ClientMCPConnectParams.serializer(), value.params)
                is ClientMCPDisconnect -> json.encodeToJsonElement(cat.vaala.openvaala.protocol.ClientMCPDisconnectParams.serializer(), value.params)
                is ClientMCPMessage -> json.encodeToJsonElement(cat.vaala.openvaala.protocol.ClientMCPMessageParams.serializer(), value.params)
                is ConversationRunningChanged -> json.encodeToJsonElement(cat.vaala.openvaala.protocol.RunningConversations.serializer(), value.params)
                is ConversationRunningClosed -> json.encodeToJsonElement(cat.vaala.openvaala.protocol.RunningConversationsClosedParams.serializer(), value.params)
                is ConversationTitleUpdated -> json.encodeToJsonElement(cat.vaala.openvaala.protocol.ConversationTitleUpdatedParams.serializer(), value.params)
                is DesktopClosed -> json.encodeToJsonElement(cat.vaala.openvaala.protocol.DesktopClosedParams.serializer(), value.params)
                is DesktopHostVersionMismatch -> json.encodeToJsonElement(cat.vaala.openvaala.protocol.DesktopHostVersionMismatchParams.serializer(), value.params)
                is ExecutorCopyFileProgress -> json.encodeToJsonElement(cat.vaala.openvaala.protocol.ExecutorCopyFileProgressParams.serializer(), value.params)
                is ExecutorStatusUpdated -> json.encodeToJsonElement(cat.vaala.openvaala.protocol.ExecutorStatusUpdatedParams.serializer(), value.params)
                is HookCompleted -> json.encodeToJsonElement(cat.vaala.openvaala.protocol.HookRunParams.serializer(), value.params)
                is HookStarted -> json.encodeToJsonElement(cat.vaala.openvaala.protocol.HookRunParams.serializer(), value.params)
                is ItemCompleted -> json.encodeToJsonElement(cat.vaala.openvaala.protocol.ItemEventParams.serializer(), value.params)
                is ItemDelta -> json.encodeToJsonElement(cat.vaala.openvaala.protocol.ItemEventParams.serializer(), value.params)
                is ItemInterrupted -> json.encodeToJsonElement(cat.vaala.openvaala.protocol.ItemEventParams.serializer(), value.params)
                is ItemStarted -> json.encodeToJsonElement(cat.vaala.openvaala.protocol.ItemEventParams.serializer(), value.params)
                is ItemToolProgress -> json.encodeToJsonElement(cat.vaala.openvaala.protocol.ItemEventParams.serializer(), value.params)
                is ItemsSaved -> json.encodeToJsonElement(cat.vaala.openvaala.protocol.ItemsSavedParams.serializer(), value.params)
                is SessionExternalStateUpdated -> json.encodeToJsonElement(cat.vaala.openvaala.protocol.SessionExternalStateUpdatedParams.serializer(), value.params)
                is SessionPendingInputsUpdated -> json.encodeToJsonElement(cat.vaala.openvaala.protocol.SessionPendingInputsUpdatedParams.serializer(), value.params)
                is SessionStarted -> json.encodeToJsonElement(cat.vaala.openvaala.protocol.SessionStartedParams.serializer(), value.params)
                is SessionStatusUpdated -> json.encodeToJsonElement(cat.vaala.openvaala.protocol.SessionStatusUpdatedParams.serializer(), value.params)
                is SessionStopped -> json.encodeToJsonElement(cat.vaala.openvaala.protocol.SessionStoppedParams.serializer(), value.params)
                is SubscriptionClosed -> json.encodeToJsonElement(cat.vaala.openvaala.protocol.SubscriptionClosedParams.serializer(), value.params)
                is TerminalExited -> json.encodeToJsonElement(cat.vaala.openvaala.protocol.TerminalExitedParams.serializer(), value.params)
                is TerminalListChanged -> json.encodeToJsonElement(cat.vaala.openvaala.protocol.TerminalListResult.serializer(), value.params)
                is TerminalListClosed -> json.encodeToJsonElement(cat.vaala.openvaala.protocol.TerminalsClosedParams.serializer(), value.params)
                is TerminalOutput -> json.encodeToJsonElement(cat.vaala.openvaala.protocol.TerminalOutputParams.serializer(), value.params)
                is TurnFinished -> json.encodeToJsonElement(cat.vaala.openvaala.protocol.TurnFinishedParams.serializer(), value.params)
                is TurnStarted -> json.encodeToJsonElement(cat.vaala.openvaala.protocol.TurnStartedParams.serializer(), value.params)
                is WorldMessageUpdated -> json.encodeToJsonElement(cat.vaala.openvaala.protocol.NodeNotification.serializer(), value.params)
                is WorldMessageUpdatedClosed -> json.encodeToJsonElement(cat.vaala.openvaala.protocol.WorldMessageUpdatedClosedParams.serializer(), value.params)
                is Unknown -> value.params
            }
            encoder.encodeJsonElement(JsonObject(buildMap {
                put("method", JsonPrimitive(value.method))
                params?.let { put("params", it) }
            }))
        }
    }
}

@Serializable(with = ClientNotification.Serializer::class)
sealed interface ClientNotification {
    val method: String

    data class BrowserSend(val params: cat.vaala.openvaala.protocol.BrowserMessageParams) : ClientNotification {
        override val method: String get() = "browser/send"
    }

    data class ClientMCPClosed(val params: cat.vaala.openvaala.protocol.ClientMCPClosedParams) : ClientNotification {
        override val method: String get() = "clientMCP/closed"
    }

    data class ClientMCPMessage(val params: cat.vaala.openvaala.protocol.ClientMCPMessageParams) : ClientNotification {
        override val method: String get() = "clientMCP/message"
    }

    data class TerminalInput(val params: cat.vaala.openvaala.protocol.TerminalInputParams) : ClientNotification {
        override val method: String get() = "terminal/input"
    }

    data class TerminalResize(val params: cat.vaala.openvaala.protocol.TerminalResizeParams) : ClientNotification {
        override val method: String get() = "terminal/resize"
    }

    data class Unknown(override val method: String, val params: JsonElement?) : ClientNotification

    object Serializer : KSerializer<ClientNotification> {
        override val descriptor: SerialDescriptor = buildClassSerialDescriptor("cat.vaala.openvaala.protocol.ClientNotification")

        override fun deserialize(decoder: Decoder): ClientNotification {
            val json = (decoder as JsonDecoder).json
            val fields = decoder.decodeJsonElement().jsonObject
            val method = fields["method"]?.jsonPrimitive?.content ?: throw SerializationException("ClientNotification has no method")
            return when (method) {
                "browser/send" -> BrowserSend(json.decodeFromJsonElement(cat.vaala.openvaala.protocol.BrowserMessageParams.serializer(), fields["params"] ?: JsonNull))
                "clientMCP/closed" -> ClientMCPClosed(json.decodeFromJsonElement(cat.vaala.openvaala.protocol.ClientMCPClosedParams.serializer(), fields["params"] ?: JsonNull))
                "clientMCP/message" -> ClientMCPMessage(json.decodeFromJsonElement(cat.vaala.openvaala.protocol.ClientMCPMessageParams.serializer(), fields["params"] ?: JsonNull))
                "terminal/input" -> TerminalInput(json.decodeFromJsonElement(cat.vaala.openvaala.protocol.TerminalInputParams.serializer(), fields["params"] ?: JsonNull))
                "terminal/resize" -> TerminalResize(json.decodeFromJsonElement(cat.vaala.openvaala.protocol.TerminalResizeParams.serializer(), fields["params"] ?: JsonNull))
                else -> Unknown(method, fields["params"])
            }
        }

        override fun serialize(encoder: Encoder, value: ClientNotification) {
            val json = (encoder as JsonEncoder).json
            val params: JsonElement? = when (value) {
                is BrowserSend -> json.encodeToJsonElement(cat.vaala.openvaala.protocol.BrowserMessageParams.serializer(), value.params)
                is ClientMCPClosed -> json.encodeToJsonElement(cat.vaala.openvaala.protocol.ClientMCPClosedParams.serializer(), value.params)
                is ClientMCPMessage -> json.encodeToJsonElement(cat.vaala.openvaala.protocol.ClientMCPMessageParams.serializer(), value.params)
                is TerminalInput -> json.encodeToJsonElement(cat.vaala.openvaala.protocol.TerminalInputParams.serializer(), value.params)
                is TerminalResize -> json.encodeToJsonElement(cat.vaala.openvaala.protocol.TerminalResizeParams.serializer(), value.params)
                is Unknown -> value.params
            }
            encoder.encodeJsonElement(JsonObject(buildMap {
                put("method", JsonPrimitive(value.method))
                params?.let { put("params", it) }
            }))
        }
    }
}

@Serializable
@JvmInline
value class Protocol(val rawValue: String) {
    companion object {
        val Claude = Protocol("claude")
        val Gemini = Protocol("gemini")
        val OpenaiChat = Protocol("openai_chat")
        val OpenaiResponses = Protocol("openai_responses")
        val Unknown = Protocol("unknown")
    }
}

@Serializable
data class ProviderData(
    @SerialName("protocol") val protocol: Protocol,
    @SerialName("models") @EncodeDefault(EncodeDefault.Mode.NEVER) val models: List<String>? = null,
    @SerialName("fields") val fields: Map<String, JsonElement>? = null,
)

@Serializable
@JvmInline
value class ReasoningContext(val rawValue: String) {
    companion object {
        val Empty = ReasoningContext("")
        val AllTurns = ReasoningContext("all_turns")
        val CurrentTurn = ReasoningContext("current_turn")
    }
}

@Serializable
@JvmInline
value class Role(val rawValue: String) {
    companion object {
        val Assistant = Role("assistant")
        val Developer = Role("developer")
        val System = Role("system")
        val Tool = Role("tool")
        val User = Role("user")
    }
}

@Serializable
data class WorldNodeSettings(
    @SerialName("enabled") val enabled: Boolean,
    @SerialName("name") val name: String,
    @SerialName("domain") val domain: String,
    @SerialName("server_url") val serverURL: String,
    @SerialName("direct_urls") val directURLs: List<String>? = null,
    @SerialName("default_target") val defaultTarget: String,
    @SerialName("advertise_targets") val advertiseTargets: List<AdvertisedTarget>? = null,
)

@Serializable
data class WorldRemoteAccessConfig(
    @SerialName("enabled") val enabled: Boolean,
    @SerialName("name") @EncodeDefault(EncodeDefault.Mode.NEVER) val name: String? = null,
)

@Serializable
data class WorldServerSettings(
    @SerialName("enabled") val enabled: Boolean,
    @SerialName("domain") val domain: String,
    @SerialName("is_database_created") val isDatabaseCreated: Boolean,
)

@Serializable
data class WorldSettings(
    @SerialName("remote_access") val remoteAccess: WorldRemoteAccessConfig,
    @SerialName("relays") val relays: List<String>? = null,
    @SerialName("relay_mode") val relayMode: String,
    @SerialName("web_url") val webURL: String,
    @SerialName("node") val node: WorldNodeSettings,
    @SerialName("server") val server: WorldServerSettings,
)

@Serializable
data class DesktopError(
    @SerialName("code") val code: DesktopErrorCode,
    @SerialName("message") val message: String,
    @SerialName("install_command") @EncodeDefault(EncodeDefault.Mode.NEVER) val installCommand: String? = null,
)

@Serializable
@JvmInline
value class DesktopErrorCode(val rawValue: String) {
    companion object {
        val ConnectFailed = DesktopErrorCode("connect_failed")
        val ConnectionLost = DesktopErrorCode("connection_lost")
        val EnvdMissing = DesktopErrorCode("envd_missing")
        val EnvironmentMissing = DesktopErrorCode("environment_missing")
        val NotSupported = DesktopErrorCode("not_supported")
        val PasswordRejected = DesktopErrorCode("password_rejected")
        val PermissionRequired = DesktopErrorCode("permission_required")
        val VersionMismatch = DesktopErrorCode("version_mismatch")
    }
}

@Serializable
data class AgentItemDelta(
    @SerialName("text") @EncodeDefault(EncodeDefault.Mode.NEVER) val text: String? = null,
    @SerialName("summary") @EncodeDefault(EncodeDefault.Mode.NEVER) val reasoningSummary: List<String>? = null,
    @SerialName("content") @EncodeDefault(EncodeDefault.Mode.NEVER) val reasoningContent: List<String>? = null,
    @SerialName("arguments") @EncodeDefault(EncodeDefault.Mode.NEVER) val arguments: String? = null,
)

@Serializable
data class AgentPreset(
    @SerialName("name") val name: String,
    @SerialName("display_name") val displayName: String,
    @SerialName("description") val description: String,
    @SerialName("command") val command: String,
    @SerialName("args") @EncodeDefault(EncodeDefault.Mode.NEVER) val args: List<String>? = null,
    @SerialName("env") @EncodeDefault(EncodeDefault.Mode.NEVER) val env: Map<String, String>? = null,
    @SerialName("ephemeral_param_overwrite") @EncodeDefault(EncodeDefault.Mode.NEVER) val ephemeralParamOverwrite: Map<String, Map<String, JsonElement>?>? = null,
    @SerialName("icon") val icon: String,
)

@Serializable
data class AgentToolProgress(
    @SerialName("call_id") val callID: String,
    @SerialName("stream") val stream: ExecutionStreamType,
    @SerialName("content") val content: JsonElement,
)

@Serializable
@JvmInline
value class ContextCategory(val rawValue: String) {
    companion object {
        val AgentChange = ContextCategory("agent_change")
        val AgentMessage = ContextCategory("agent_message")
        val AssistantText = ContextCategory("assistant_text")
        val ExecutorsChange = ContextCategory("executors_change")
        val Instruction = ContextCategory("instruction")
        val ModelChange = ContextCategory("model_change")
        val ModelError = ContextCategory("model_error")
        val Reasoning = ContextCategory("reasoning")
        val Summary = ContextCategory("summary")
        val ToolCall = ContextCategory("tool_call")
        val ToolResult = ContextCategory("tool_result")
        val TurnInterrupted = ContextCategory("turn_interrupted")
        val UserInput = ContextCategory("user_input")
    }
}

@Serializable
data class ItemTokens(
    @SerialName("item_id") val itemID: ItemID,
    @SerialName("turn_id") val turnID: TurnID,
    @SerialName("category") val category: ContextCategory,
    @SerialName("tokens") val tokens: Long,
)

@Serializable
data class ExecutorDetails(
    @SerialName("id") val id: String,
    @SerialName("kind") val kind: ExecutorKind,
    @SerialName("description") @EncodeDefault(EncodeDefault.Mode.NEVER) val description: String? = null,
    @SerialName("workspace_directory") @EncodeDefault(EncodeDefault.Mode.NEVER) val workspaceDirectory: String? = null,
    @SerialName("path_style") val pathStyle: PathStyle,
    @SerialName("status") @EncodeDefault(EncodeDefault.Mode.NEVER) val status: EnvdStatus? = null,
    @SerialName("capabilities") val capabilities: List<ExecutorCapability>? = null,
)

@Serializable
data class ListAgentsParam(
    @SerialName("session_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val sessionID: SessionID? = null,
    @SerialName("statuses") @EncodeDefault(EncodeDefault.Mode.NEVER) val statuses: List<SessionState>? = null,
    @SerialName("cwd") @EncodeDefault(EncodeDefault.Mode.NEVER) val cwd: String? = null,
    @SerialName("since_hours") @EncodeDefault(EncodeDefault.Mode.NEVER) val sinceHours: Long? = null,
    @SerialName("labels") @EncodeDefault(EncodeDefault.Mode.NEVER) val labels: Map<String, String>? = null,
    @SerialName("all") @EncodeDefault(EncodeDefault.Mode.NEVER) val all: Boolean? = null,
    @SerialName("limit") @EncodeDefault(EncodeDefault.Mode.NEVER) val limit: Long? = null,
)

@Serializable
data class MCPServerInfo(
    @SerialName("executor_id") val executorID: String,
    @SerialName("server_id") val serverID: String,
    @SerialName("state") val state: ConnectionState,
    @SerialName("required") val required: Boolean,
    @SerialName("tools") val tools: List<ConnectionTool>? = null,
    @SerialName("error") @EncodeDefault(EncodeDefault.Mode.NEVER) val error: String? = null,
    @SerialName("plugin_name") @EncodeDefault(EncodeDefault.Mode.NEVER) val pluginName: String? = null,
)

@Serializable
data class SessionDetails(
    @SerialName("mcp_servers") @EncodeDefault(EncodeDefault.Mode.NEVER) val mcpServers: List<String>? = null,
    @SerialName("capabilities") @EncodeDefault(EncodeDefault.Mode.NEVER) val capabilities: ExternalCapabilities? = null,
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("title") val title: String,
    @SerialName("session") val session: Session,
    @SerialName("model") val model: ModelDefinition? = null,
    @SerialName("compact_model") val compactModel: ModelDefinition? = null,
    @SerialName("executors") val executors: List<ExecutorDetails>? = null,
    @SerialName("skills") val skills: List<String>? = null,
    @SerialName("tools") val tools: List<ToolDefinition>? = null,
)

@Serializable
data class SpawnAgentResult(
    @SerialName("input_item_id") val inputItemID: ItemID,
    @SerialName("session_id") val sessionID: SessionID,
    @SerialName("task_name") val taskName: String,
    @SerialName("status") val status: String,
)

@Serializable
data class WaitAgentMessage(
    @SerialName("from") val from: SessionID,
    @SerialName("task_name") @EncodeDefault(EncodeDefault.Mode.NEVER) val taskName: String? = null,
    @SerialName("status") @EncodeDefault(EncodeDefault.Mode.NEVER) val status: TurnStatus? = null,
    @SerialName("text") val text: String,
)

@Serializable
data class WaitAgentResult(
    @SerialName("detached_session_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val detachedSessionID: SessionID? = null,
    @SerialName("text") @EncodeDefault(EncodeDefault.Mode.NEVER) val text: String? = null,
    @SerialName("detached_conversation_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val detachedConversationID: ConversationID? = null,
    @SerialName("hint") @EncodeDefault(EncodeDefault.Mode.NEVER) val hint: String? = null,
    @SerialName("reason") val reason: String,
    @SerialName("from") @EncodeDefault(EncodeDefault.Mode.NEVER) val from: List<SessionID>? = null,
    @SerialName("messages") @EncodeDefault(EncodeDefault.Mode.NEVER) val messages: List<WaitAgentMessage>? = null,
)

@Serializable
data class WorkspaceDirectories(
    @SerialName("directory") val directory: String,
    @SerialName("directories") val directories: List<String>? = null,
)

@Serializable
data class ConversationListEntry(
    @SerialName("conversation") val conversation: Conversation,
    @SerialName("root_session") val rootSession: Session,
)

@Serializable
data class RecordCursorConversationID(
    @SerialName("id") val id: ConversationID,
    @SerialName("updated_at") @EncodeDefault(EncodeDefault.Mode.NEVER) val updatedAt: Long? = null,
)

@Serializable
data class RecordCursorSessionID(
    @SerialName("id") val id: SessionID,
    @SerialName("updated_at") @EncodeDefault(EncodeDefault.Mode.NEVER) val updatedAt: Long? = null,
)

@Serializable
data class RecordCursorString(
    @SerialName("id") val id: String,
    @SerialName("updated_at") @EncodeDefault(EncodeDefault.Mode.NEVER) val updatedAt: Long? = null,
)

@Serializable
data class RecordCursorTurnID(
    @SerialName("id") val id: TurnID,
    @SerialName("updated_at") @EncodeDefault(EncodeDefault.Mode.NEVER) val updatedAt: Long? = null,
)

@Serializable
data class ACPCommand(
    @SerialName("command") val command: String,
    @SerialName("args") @EncodeDefault(EncodeDefault.Mode.NEVER) val args: List<String>? = null,
    @SerialName("env") @EncodeDefault(EncodeDefault.Mode.NEVER) val env: Map<String, String>? = null,
    @SerialName("param_overwrite") @EncodeDefault(EncodeDefault.Mode.NEVER) val paramOverwrite: Map<String, Map<String, JsonElement>?>? = null,
    @SerialName("ephemeral_param_overwrite") @EncodeDefault(EncodeDefault.Mode.NEVER) val ephemeralParamOverwrite: Map<String, Map<String, JsonElement>?>? = null,
)

@Serializable
data class Address(
    @SerialName("kind") val kind: IdentityKind,
    @SerialName("id") val id: String,
)

@Serializable
data class AgentChange(
    @SerialName("previous_agent") val previousAgent: String,
    @SerialName("agent") val agent: String,
    @SerialName("handoff_summary") @EncodeDefault(EncodeDefault.Mode.NEVER) val handoffSummary: String? = null,
)

@Serializable
data class AgentConfig(
    @SerialName("name") val name: String,
    @SerialName("type") @EncodeDefault(EncodeDefault.Mode.NEVER) val type: AgentType? = null,
    @SerialName("description") @EncodeDefault(EncodeDefault.Mode.NEVER) val description: String? = null,
    @SerialName("instructions") @EncodeDefault(EncodeDefault.Mode.NEVER) val instructions: String? = null,
    @SerialName("root_instructions") @EncodeDefault(EncodeDefault.Mode.NEVER) val rootInstructions: String? = null,
    @SerialName("model") @EncodeDefault(EncodeDefault.Mode.NEVER) val model: AgentModelConfig? = null,
    @SerialName("compact_model") @EncodeDefault(EncodeDefault.Mode.NEVER) val compactModel: AgentModelConfig? = null,
    @SerialName("tools") @EncodeDefault(EncodeDefault.Mode.NEVER) val tools: List<String>? = null,
    @SerialName("skills") @EncodeDefault(EncodeDefault.Mode.NEVER) val skills: List<String>? = null,
    @SerialName("mcp_servers") @EncodeDefault(EncodeDefault.Mode.NEVER) val mcpServers: OptionalStringList? = null,
    @SerialName("code_mode") @EncodeDefault(EncodeDefault.Mode.NEVER) val codeMode: Boolean? = null,
    @SerialName("max_steps") @EncodeDefault(EncodeDefault.Mode.NEVER) val maxSteps: Long? = null,
    @SerialName("acp") @EncodeDefault(EncodeDefault.Mode.NEVER) val acp: ACPCommand? = null,
)

@Serializable
data class AgentHandoff(
    @SerialName("change_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val changeID: ItemID? = null,
    @SerialName("previous_agent") val previousAgent: String,
    @SerialName("previous_model") @EncodeDefault(EncodeDefault.Mode.NEVER) val previousModel: ModelSelection? = null,
    @SerialName("previous_external") @EncodeDefault(EncodeDefault.Mode.NEVER) val previousExternal: ExternalSession? = null,
)

@Serializable
data class AgentModelConfig(
    @SerialName("provider") val provider: String,
    @SerialName("model") @EncodeDefault(EncodeDefault.Mode.NEVER) val model: String? = null,
)

@Serializable
@JvmInline
value class AgentRelation(val rawValue: String) {
    companion object {
        val Ancestor = AgentRelation("ancestor")
        val Child = AgentRelation("child")
        val Sibling = AgentRelation("sibling")
    }
}

@Serializable
data class AgentSender(
    @SerialName("detached_conversation_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val detachedConversationID: ConversationID? = null,
    @SerialName("detached_session_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val detachedSessionID: SessionID? = null,
    @SerialName("task_name") @EncodeDefault(EncodeDefault.Mode.NEVER) val taskName: String? = null,
    @SerialName("relation") val relation: AgentRelation,
)

@Serializable
@JvmInline
value class AgentType(val rawValue: String) {
    companion object {
        val Acp = AgentType("acp")
        val Native = AgentType("native")
    }
}

@Serializable
data class AgentsInstruction(
    @SerialName("executor") val executor: String,
    @SerialName("path") val path: String,
    @SerialName("text") val text: String,
    @SerialName("is_global") @EncodeDefault(EncodeDefault.Mode.NEVER) val isGlobal: Boolean? = null,
)

@Serializable
data class BrowserElementLocation(
    @SerialName("executor_id") val executorID: String,
    @SerialName("session_name") val sessionName: String,
    @SerialName("selector") val selector: String,
    @SerialName("component") @EncodeDefault(EncodeDefault.Mode.NEVER) val component: String? = null,
)

@Serializable
data class CatalogProvider(
    @SerialName("id") val id: String,
    @SerialName("name") val name: String,
    @SerialName("protocol") val protocol: String,
    @SerialName("base_url") val baseURL: String,
    @SerialName("model_count") val modelCount: Long,
)

@Serializable
data class ClientInstruction(
    @SerialName("text") val text: String,
)

@Serializable(with = Content.Serializer::class)
sealed interface Content {
    val kind: cat.vaala.openvaala.protocol.ContentKind

    data class File(val payload: cat.vaala.openvaala.protocol.FileRef?) : Content {
        override val kind: cat.vaala.openvaala.protocol.ContentKind get() = cat.vaala.openvaala.protocol.ContentKind.File
    }

    data class Image(val payload: cat.vaala.openvaala.protocol.ImageContent?) : Content {
        override val kind: cat.vaala.openvaala.protocol.ContentKind get() = cat.vaala.openvaala.protocol.ContentKind.Image
    }

    data class Reference(val payload: cat.vaala.openvaala.protocol.ReferenceContent?) : Content {
        override val kind: cat.vaala.openvaala.protocol.ContentKind get() = cat.vaala.openvaala.protocol.ContentKind.Reference
    }

    data class Text(val payload: cat.vaala.openvaala.protocol.TextContent?) : Content {
        override val kind: cat.vaala.openvaala.protocol.ContentKind get() = cat.vaala.openvaala.protocol.ContentKind.Text
    }

    data class Unknown(val rawKind: String, val fields: JsonObject) : Content {
        override val kind: cat.vaala.openvaala.protocol.ContentKind get() = cat.vaala.openvaala.protocol.ContentKind(rawKind)
    }

    object Serializer : KSerializer<Content> {
        override val descriptor: SerialDescriptor = buildClassSerialDescriptor("cat.vaala.openvaala.protocol.Content")

        override fun deserialize(decoder: Decoder): Content {
            val json = (decoder as JsonDecoder).json
            val fields = decoder.decodeJsonElement().jsonObject
            val rawKind = fields["kind"]?.jsonPrimitive?.content ?: throw SerializationException("Content has no kind")
            return when (rawKind) {
                "file" -> File(fields["file"]?.let { json.decodeFromJsonElement(cat.vaala.openvaala.protocol.FileRef.serializer().nullable, it) })
                "image" -> Image(fields["image"]?.let { json.decodeFromJsonElement(cat.vaala.openvaala.protocol.ImageContent.serializer().nullable, it) })
                "reference" -> Reference(fields["reference"]?.let { json.decodeFromJsonElement(cat.vaala.openvaala.protocol.ReferenceContent.serializer().nullable, it) })
                "text" -> Text(fields["text"]?.let { json.decodeFromJsonElement(cat.vaala.openvaala.protocol.TextContent.serializer().nullable, it) })
                else -> Unknown(rawKind, JsonObject(fields - "kind"))
            }
        }

        override fun serialize(encoder: Encoder, value: Content) {
            val json = (encoder as JsonEncoder).json
            val fields: Map<String, JsonElement> = when (value) {
                is File -> buildMap {
                    value.payload?.let { put("file", json.encodeToJsonElement(cat.vaala.openvaala.protocol.FileRef.serializer(), it)) }
                }
                is Image -> buildMap {
                    value.payload?.let { put("image", json.encodeToJsonElement(cat.vaala.openvaala.protocol.ImageContent.serializer(), it)) }
                }
                is Reference -> buildMap {
                    value.payload?.let { put("reference", json.encodeToJsonElement(cat.vaala.openvaala.protocol.ReferenceContent.serializer(), it)) }
                }
                is Text -> buildMap {
                    value.payload?.let { put("text", json.encodeToJsonElement(cat.vaala.openvaala.protocol.TextContent.serializer(), it)) }
                }
                is Unknown -> value.fields
            }
            encoder.encodeJsonElement(JsonObject(fields + ("kind" to JsonPrimitive(value.kind.rawValue))))
        }
    }
}

@Serializable
@JvmInline
value class ContentKind(val rawValue: String) {
    companion object {
        val File = ContentKind("file")
        val Image = ContentKind("image")
        val Reference = ContentKind("reference")
        val Text = ContentKind("text")
    }
}

@Serializable
data class ContextSummary(
    @SerialName("text") val text: String,
    @SerialName("covered_through_item_id") val coveredThroughItemID: ItemID,
)

@Serializable
data class Conversation(
    @SerialName("id") val id: ConversationID,
    @SerialName("executor_settings") val executorSettings: ExecutorSettings,
    @SerialName("updated_at") @EncodeDefault(EncodeDefault.Mode.NEVER) val updatedAt: Long? = null,
    @SerialName("title") @EncodeDefault(EncodeDefault.Mode.NEVER) val title: String? = null,
    @SerialName("root_session_id") val rootSessionID: SessionID,
    @SerialName("message_count") @EncodeDefault(EncodeDefault.Mode.NEVER) val messageCount: Long? = null,
    @SerialName("forked_from_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val forkedFromID: ConversationID? = null,
    @SerialName("archived_at") @EncodeDefault(EncodeDefault.Mode.NEVER) val archivedAt: Long? = null,
    @SerialName("source") @EncodeDefault(EncodeDefault.Mode.NEVER) val source: ConversationSource? = null,
)

typealias ConversationID = String

@Serializable
@JvmInline
value class ConversationSource(val rawValue: String) {
    companion object {
        val Local = ConversationSource("local")
        val World = ConversationSource("world")
    }
}

@Serializable
data class DesktopConfig(
    @SerialName("vnc_address") val vncAddress: String,
    @SerialName("vnc_password") @EncodeDefault(EncodeDefault.Mode.NEVER) val vncPassword: String? = null,
)

@Serializable
@JvmInline
value class EnvdEnvironment(val rawValue: String) {
    companion object {
        val Docker = EnvdEnvironment("docker")
        val Go = EnvdEnvironment("go")
        val Linux = EnvdEnvironment("linux")
        val Mac = EnvdEnvironment("mac")
        val Openvaala = EnvdEnvironment("openvaala")
        val Windows = EnvdEnvironment("windows")
    }
}

@Serializable
data class EnvdExecutorConfig(
    @SerialName("shell") @EncodeDefault(EncodeDefault.Mode.NEVER) val shell: String? = null,
    @SerialName("offline_keep") @EncodeDefault(EncodeDefault.Mode.NEVER) val offlineKeep: String? = null,
    @SerialName("offline_wait") @EncodeDefault(EncodeDefault.Mode.NEVER) val offlineWait: String? = null,
    @SerialName("machine") @EncodeDefault(EncodeDefault.Mode.NEVER) val machine: EnvdMachineInfo? = null,
)

@Serializable
data class EnvdMachineInfo(
    @SerialName("path_style") val pathStyle: PathStyle,
    @SerialName("home_directory") val homeDirectory: String,
    @SerialName("shells") val shells: List<String>? = null,
)

@Serializable
@JvmInline
value class EnvdStatus(val rawValue: String) {
    companion object {
        val NeverConnected = EnvdStatus("never_connected")
        val Offline = EnvdStatus("offline")
        val Online = EnvdStatus("online")
    }
}

@Serializable
@JvmInline
value class ExecutorCapability(val rawValue: String) {
    companion object {
        val Browser = ExecutorCapability("browser")
        val Command = ExecutorCapability("command")
        val Desktop = ExecutorCapability("desktop")
        val File = ExecutorCapability("file")
        val Terminal = ExecutorCapability("terminal")
    }
}

@Serializable
data class ExecutorConfig(
    @SerialName("id") val id: String,
    @SerialName("kind") val kind: ExecutorKind,
    @SerialName("description") @EncodeDefault(EncodeDefault.Mode.NEVER) val description: String? = null,
    @SerialName("workspace_directory") @EncodeDefault(EncodeDefault.Mode.NEVER) val workspaceDirectory: String? = null,
    @SerialName("ssh") @EncodeDefault(EncodeDefault.Mode.NEVER) val ssh: SSHExecutorConfig? = null,
    @SerialName("desktop") @EncodeDefault(EncodeDefault.Mode.NEVER) val desktop: DesktopConfig? = null,
    @SerialName("capabilities") @EncodeDefault(EncodeDefault.Mode.NEVER) val capabilities: List<ExecutorCapability>? = null,
    @SerialName("envd") @EncodeDefault(EncodeDefault.Mode.NEVER) val envd: EnvdExecutorConfig? = null,
)

@Serializable
data class ExecutorConnectOption(
    @SerialName("environment") val environment: EnvdEnvironment,
    @SerialName("install_command") @EncodeDefault(EncodeDefault.Mode.NEVER) val installCommand: String? = null,
    @SerialName("connect_command") val connectCommand: String,
    @SerialName("auto_start_connect_command") @EncodeDefault(EncodeDefault.Mode.NEVER) val autoStartConnectCommand: String? = null,
)

@Serializable
@JvmInline
value class ExecutorKind(val rawValue: String) {
    companion object {
        val Client = ExecutorKind("client")
        val Envd = ExecutorKind("envd")
        val Local = ExecutorKind("local")
        val Memory = ExecutorKind("memory")
        val Ssh = ExecutorKind("ssh")
        val Virtual = ExecutorKind("virtual")
    }
}

@Serializable
data class ExecutorSettings(
    @SerialName("default_executor_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val defaultExecutorID: String? = null,
    @SerialName("executor_ids") @EncodeDefault(EncodeDefault.Mode.NEVER) val executorIDs: List<String>? = null,
    @SerialName("workspace_directories") @EncodeDefault(EncodeDefault.Mode.NEVER) val workspaceDirectories: Map<String, String>? = null,
)

@Serializable
data class ExecutorsChange(
    @SerialName("previous_executors") val previousExecutors: List<TurnExecutor>? = null,
    @SerialName("executors") val executors: List<TurnExecutor>? = null,
)

@Serializable
data class ExternalCapabilities(
    @SerialName("supports_steer") val supportsSteer: Boolean,
    @SerialName("supports_ephemeral_session") val supportsEphemeralSession: Boolean,
)

@Serializable
data class ExternalCommand(
    @SerialName("name") val name: String,
    @SerialName("description") @EncodeDefault(EncodeDefault.Mode.NEVER) val description: String? = null,
    @SerialName("input_hint") @EncodeDefault(EncodeDefault.Mode.NEVER) val inputHint: String? = null,
)

@Serializable
data class ExternalOptionChoice(
    @SerialName("value") val value: String,
    @SerialName("label") val label: String,
    @SerialName("description") @EncodeDefault(EncodeDefault.Mode.NEVER) val description: String? = null,
)

@Serializable
data class ExternalOptionGroup(
    @SerialName("kind") val kind: String,
    @SerialName("id") val id: String,
    @SerialName("label") val label: String,
    @SerialName("current_value") val currentValue: String,
    @SerialName("options") val options: List<ExternalOptionChoice>? = null,
)

@Serializable
data class ExternalOptionSelection(
    @SerialName("kind") val kind: String,
    @SerialName("id") @EncodeDefault(EncodeDefault.Mode.NEVER) val id: String? = null,
    @SerialName("value") val value: String,
)

@Serializable
data class ExternalOptions(
    @SerialName("mode") @EncodeDefault(EncodeDefault.Mode.NEVER) val mode: ExternalOptionGroup? = null,
    @SerialName("model") @EncodeDefault(EncodeDefault.Mode.NEVER) val model: ExternalOptionGroup? = null,
    @SerialName("thought") @EncodeDefault(EncodeDefault.Mode.NEVER) val thought: ExternalOptionGroup? = null,
    @SerialName("others") @EncodeDefault(EncodeDefault.Mode.NEVER) val others: List<ExternalOptionGroup>? = null,
)

@Serializable
data class ExternalSession(
    @SerialName("agent_type") val agentType: AgentType,
    @SerialName("executor_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val executorID: String? = null,
    @SerialName("session_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val sessionID: String? = null,
    @SerialName("cwd") @EncodeDefault(EncodeDefault.Mode.NEVER) val cwd: String? = null,
    @SerialName("metadata") @EncodeDefault(EncodeDefault.Mode.NEVER) val metadata: Map<String, JsonElement>? = null,
    @SerialName("option_selections") @EncodeDefault(EncodeDefault.Mode.NEVER) val optionSelections: List<ExternalOptionSelection>? = null,
)

@Serializable
data class FileLocation(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("session_id") val sessionID: SessionID,
    @SerialName("executor_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val executorID: String? = null,
    @SerialName("path") val path: String,
)

@Serializable
data class FileRef(
    @SerialName("name") val name: String,
    @SerialName("mime") val mime: String,
    @SerialName("size") val size: Long,
    @SerialName("path") val path: String,
)

@Serializable
@JvmInline
value class HarnessToolProfile(val rawValue: String) {
    companion object {
        val Codex = HarnessToolProfile("codex")
        val Default = HarnessToolProfile("default")
    }
}

@Serializable
@JvmInline
value class HookEventName(val rawValue: String) {
    companion object {
        val PostToolUse = HookEventName("PostToolUse")
        val PreToolUse = HookEventName("PreToolUse")
        val SessionStart = HookEventName("SessionStart")
        val Stop = HookEventName("Stop")
        val SubagentStart = HookEventName("SubagentStart")
        val SubagentStop = HookEventName("SubagentStop")
        val UserPromptSubmit = HookEventName("UserPromptSubmit")
    }
}

@Serializable
data class HookRun(
    @SerialName("id") val id: HookRunID,
    @SerialName("event") val event: HookEventName,
    @SerialName("call_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val callID: String? = null,
    @SerialName("executor_id") val executorID: String,
    @SerialName("source_path") val sourcePath: String,
    @SerialName("handler") val handler: String,
    @SerialName("display_order") val displayOrder: Long,
    @SerialName("status") val status: HookRunStatus,
    @SerialName("started_at") val startedAt: Long,
    @SerialName("completed_at") @EncodeDefault(EncodeDefault.Mode.NEVER) val completedAt: Long? = null,
    @SerialName("blocked_input_item_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val blockedInputItemID: ItemID? = null,
    @SerialName("block_reason") @EncodeDefault(EncodeDefault.Mode.NEVER) val blockReason: String? = null,
    @SerialName("updated_tool_arguments") @EncodeDefault(EncodeDefault.Mode.NEVER) val updatedToolArguments: String? = null,
    @SerialName("additional_context") @EncodeDefault(EncodeDefault.Mode.NEVER) val additionalContext: String? = null,
    @SerialName("stop_reason") @EncodeDefault(EncodeDefault.Mode.NEVER) val stopReason: String? = null,
    @SerialName("system_message") @EncodeDefault(EncodeDefault.Mode.NEVER) val systemMessage: String? = null,
    @SerialName("error_message") @EncodeDefault(EncodeDefault.Mode.NEVER) val errorMessage: String? = null,
)

typealias HookRunID = String

@Serializable
@JvmInline
value class HookRunStatus(val rawValue: String) {
    companion object {
        val Blocked = HookRunStatus("blocked")
        val Completed = HookRunStatus("completed")
        val Failed = HookRunStatus("failed")
        val Running = HookRunStatus("running")
        val Stopped = HookRunStatus("stopped")
    }
}

@Serializable
@JvmInline
value class IdentityKind(val rawValue: String) {
    companion object {
        val Agent = IdentityKind("agent")
        val User = IdentityKind("user")
    }
}

@Serializable
data class ImageContent(
    @SerialName("data_url") val dataURL: String,
    @SerialName("alt") @EncodeDefault(EncodeDefault.Mode.NEVER) val alt: String? = null,
)

typealias InputID = String

@Serializable(with = Item.Serializer::class)
sealed interface Item {
    val kind: cat.vaala.openvaala.protocol.ItemKind
    val metadata: Metadata?

    data class AgentChange(override val metadata: Metadata, val payload: cat.vaala.openvaala.protocol.AgentChange?) : Item {
        override val kind: cat.vaala.openvaala.protocol.ItemKind get() = cat.vaala.openvaala.protocol.ItemKind.AgentChange
    }

    data class AgentsInstruction(override val metadata: Metadata, val payload: cat.vaala.openvaala.protocol.AgentsInstruction?) : Item {
        override val kind: cat.vaala.openvaala.protocol.ItemKind get() = cat.vaala.openvaala.protocol.ItemKind.AgentsInstruction
    }

    data class ClientInstruction(override val metadata: Metadata, val payload: cat.vaala.openvaala.protocol.ClientInstruction?) : Item {
        override val kind: cat.vaala.openvaala.protocol.ItemKind get() = cat.vaala.openvaala.protocol.ItemKind.ClientInstruction
    }

    data class ContextSummary(override val metadata: Metadata, val payload: cat.vaala.openvaala.protocol.ContextSummary?) : Item {
        override val kind: cat.vaala.openvaala.protocol.ItemKind get() = cat.vaala.openvaala.protocol.ItemKind.ContextSummary
    }

    data class EncryptedReasoningRejected(override val metadata: Metadata) : Item {
        override val kind: cat.vaala.openvaala.protocol.ItemKind get() = cat.vaala.openvaala.protocol.ItemKind.EncryptedReasoningRejected
    }

    data class ExecutorsChange(override val metadata: Metadata, val payload: cat.vaala.openvaala.protocol.ExecutorsChange?) : Item {
        override val kind: cat.vaala.openvaala.protocol.ItemKind get() = cat.vaala.openvaala.protocol.ItemKind.ExecutorsChange
    }

    data class HookRun(override val metadata: Metadata, val payload: cat.vaala.openvaala.protocol.HookRun?) : Item {
        override val kind: cat.vaala.openvaala.protocol.ItemKind get() = cat.vaala.openvaala.protocol.ItemKind.HookRun
    }

    data class MemoryIndex(override val metadata: Metadata, val payload: cat.vaala.openvaala.protocol.MemoryIndex?) : Item {
        override val kind: cat.vaala.openvaala.protocol.ItemKind get() = cat.vaala.openvaala.protocol.ItemKind.MemoryIndex
    }

    data class Message(override val metadata: Metadata, val payload: cat.vaala.openvaala.protocol.Message?) : Item {
        override val kind: cat.vaala.openvaala.protocol.ItemKind get() = cat.vaala.openvaala.protocol.ItemKind.Message
    }

    data class ModelCallResult(override val metadata: Metadata) : Item {
        override val kind: cat.vaala.openvaala.protocol.ItemKind get() = cat.vaala.openvaala.protocol.ItemKind.ModelCallResult
    }

    data class ModelChange(override val metadata: Metadata, val payload: cat.vaala.openvaala.protocol.ModelChange?) : Item {
        override val kind: cat.vaala.openvaala.protocol.ItemKind get() = cat.vaala.openvaala.protocol.ItemKind.ModelChange
    }

    data class ModelError(override val metadata: Metadata, val payload: cat.vaala.openvaala.protocol.ModelError?) : Item {
        override val kind: cat.vaala.openvaala.protocol.ItemKind get() = cat.vaala.openvaala.protocol.ItemKind.ModelError
    }

    data class Reasoning(override val metadata: Metadata, val payload: cat.vaala.openvaala.protocol.Reasoning?) : Item {
        override val kind: cat.vaala.openvaala.protocol.ItemKind get() = cat.vaala.openvaala.protocol.ItemKind.Reasoning
    }

    data class SessionFork(override val metadata: Metadata, val payload: cat.vaala.openvaala.protocol.SessionFork?) : Item {
        override val kind: cat.vaala.openvaala.protocol.ItemKind get() = cat.vaala.openvaala.protocol.ItemKind.SessionFork
    }

    data class SkillInstruction(override val metadata: Metadata, val payload: cat.vaala.openvaala.protocol.SkillInstruction?) : Item {
        override val kind: cat.vaala.openvaala.protocol.ItemKind get() = cat.vaala.openvaala.protocol.ItemKind.SkillInstruction
    }

    data class ToolCall(override val metadata: Metadata, val payload: cat.vaala.openvaala.protocol.ToolCall?) : Item {
        override val kind: cat.vaala.openvaala.protocol.ItemKind get() = cat.vaala.openvaala.protocol.ItemKind.ToolCall
    }

    data class ToolResult(override val metadata: Metadata, val payload: cat.vaala.openvaala.protocol.ToolResult?) : Item {
        override val kind: cat.vaala.openvaala.protocol.ItemKind get() = cat.vaala.openvaala.protocol.ItemKind.ToolResult
    }

    data class TurnInterrupted(override val metadata: Metadata) : Item {
        override val kind: cat.vaala.openvaala.protocol.ItemKind get() = cat.vaala.openvaala.protocol.ItemKind.TurnInterrupted
    }

    data class Unknown(val rawKind: String, val fields: JsonObject) : Item {
        override val kind: cat.vaala.openvaala.protocol.ItemKind get() = cat.vaala.openvaala.protocol.ItemKind(rawKind)
        override val metadata: Metadata? get() = null
    }

    @Serializable
    data class Metadata(
        @SerialName("id") val id: cat.vaala.openvaala.protocol.ItemID,
        @SerialName("updated_at") @EncodeDefault(EncodeDefault.Mode.NEVER) val updatedAt: Long? = null,
        @SerialName("turn_id") val turnID: cat.vaala.openvaala.protocol.TurnID,
        @SerialName("model_call_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val modelCallID: cat.vaala.openvaala.protocol.ModelCallID? = null,
        @SerialName("model_call_result") @EncodeDefault(EncodeDefault.Mode.NEVER) val modelCallResult: cat.vaala.openvaala.protocol.ModelCallResult? = null,
        @SerialName("model_call_usage") @EncodeDefault(EncodeDefault.Mode.NEVER) val modelCallUsage: cat.vaala.openvaala.protocol.TurnContextUsage? = null,
        @SerialName("handed_off_input_item_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val handedOffInputItemID: cat.vaala.openvaala.protocol.ItemID? = null,
    )

    object Serializer : KSerializer<Item> {
        override val descriptor: SerialDescriptor = buildClassSerialDescriptor("cat.vaala.openvaala.protocol.Item")

        override fun deserialize(decoder: Decoder): Item {
            val json = (decoder as JsonDecoder).json
            val fields = decoder.decodeJsonElement().jsonObject
            val rawKind = fields["kind"]?.jsonPrimitive?.content ?: throw SerializationException("Item has no kind")
            return when (rawKind) {
                "agent_change" -> AgentChange(json.decodeFromJsonElement(Metadata.serializer(), fields), fields["agent_change"]?.let { json.decodeFromJsonElement(cat.vaala.openvaala.protocol.AgentChange.serializer().nullable, it) })
                "agents_instruction" -> AgentsInstruction(json.decodeFromJsonElement(Metadata.serializer(), fields), fields["agents_instruction"]?.let { json.decodeFromJsonElement(cat.vaala.openvaala.protocol.AgentsInstruction.serializer().nullable, it) })
                "client_instruction" -> ClientInstruction(json.decodeFromJsonElement(Metadata.serializer(), fields), fields["client_instruction"]?.let { json.decodeFromJsonElement(cat.vaala.openvaala.protocol.ClientInstruction.serializer().nullable, it) })
                "context_summary" -> ContextSummary(json.decodeFromJsonElement(Metadata.serializer(), fields), fields["context_summary"]?.let { json.decodeFromJsonElement(cat.vaala.openvaala.protocol.ContextSummary.serializer().nullable, it) })
                "encrypted_reasoning_rejected" -> EncryptedReasoningRejected(json.decodeFromJsonElement(Metadata.serializer(), fields))
                "executors_change" -> ExecutorsChange(json.decodeFromJsonElement(Metadata.serializer(), fields), fields["executors_change"]?.let { json.decodeFromJsonElement(cat.vaala.openvaala.protocol.ExecutorsChange.serializer().nullable, it) })
                "hook_run" -> HookRun(json.decodeFromJsonElement(Metadata.serializer(), fields), fields["hook_run"]?.let { json.decodeFromJsonElement(cat.vaala.openvaala.protocol.HookRun.serializer().nullable, it) })
                "memory_index" -> MemoryIndex(json.decodeFromJsonElement(Metadata.serializer(), fields), fields["memory_index"]?.let { json.decodeFromJsonElement(cat.vaala.openvaala.protocol.MemoryIndex.serializer().nullable, it) })
                "message" -> Message(json.decodeFromJsonElement(Metadata.serializer(), fields), fields["message"]?.let { json.decodeFromJsonElement(cat.vaala.openvaala.protocol.Message.serializer().nullable, it) })
                "model_call_result" -> ModelCallResult(json.decodeFromJsonElement(Metadata.serializer(), fields))
                "model_change" -> ModelChange(json.decodeFromJsonElement(Metadata.serializer(), fields), fields["model_change"]?.let { json.decodeFromJsonElement(cat.vaala.openvaala.protocol.ModelChange.serializer().nullable, it) })
                "model_error" -> ModelError(json.decodeFromJsonElement(Metadata.serializer(), fields), fields["model_error"]?.let { json.decodeFromJsonElement(cat.vaala.openvaala.protocol.ModelError.serializer().nullable, it) })
                "reasoning" -> Reasoning(json.decodeFromJsonElement(Metadata.serializer(), fields), fields["reasoning"]?.let { json.decodeFromJsonElement(cat.vaala.openvaala.protocol.Reasoning.serializer().nullable, it) })
                "session_fork" -> SessionFork(json.decodeFromJsonElement(Metadata.serializer(), fields), fields["session_fork"]?.let { json.decodeFromJsonElement(cat.vaala.openvaala.protocol.SessionFork.serializer().nullable, it) })
                "skill_instruction" -> SkillInstruction(json.decodeFromJsonElement(Metadata.serializer(), fields), fields["skill_instruction"]?.let { json.decodeFromJsonElement(cat.vaala.openvaala.protocol.SkillInstruction.serializer().nullable, it) })
                "tool_call" -> ToolCall(json.decodeFromJsonElement(Metadata.serializer(), fields), fields["tool_call"]?.let { json.decodeFromJsonElement(cat.vaala.openvaala.protocol.ToolCall.serializer().nullable, it) })
                "tool_result" -> ToolResult(json.decodeFromJsonElement(Metadata.serializer(), fields), fields["tool_result"]?.let { json.decodeFromJsonElement(cat.vaala.openvaala.protocol.ToolResult.serializer().nullable, it) })
                "turn_interrupted" -> TurnInterrupted(json.decodeFromJsonElement(Metadata.serializer(), fields))
                else -> Unknown(rawKind, JsonObject(fields - "kind"))
            }
        }

        override fun serialize(encoder: Encoder, value: Item) {
            val json = (encoder as JsonEncoder).json
            val fields: Map<String, JsonElement> = when (value) {
                is AgentChange -> buildMap {
                    putAll(json.encodeToJsonElement(Metadata.serializer(), value.metadata).jsonObject)
                    value.payload?.let { put("agent_change", json.encodeToJsonElement(cat.vaala.openvaala.protocol.AgentChange.serializer(), it)) }
                }
                is AgentsInstruction -> buildMap {
                    putAll(json.encodeToJsonElement(Metadata.serializer(), value.metadata).jsonObject)
                    value.payload?.let { put("agents_instruction", json.encodeToJsonElement(cat.vaala.openvaala.protocol.AgentsInstruction.serializer(), it)) }
                }
                is ClientInstruction -> buildMap {
                    putAll(json.encodeToJsonElement(Metadata.serializer(), value.metadata).jsonObject)
                    value.payload?.let { put("client_instruction", json.encodeToJsonElement(cat.vaala.openvaala.protocol.ClientInstruction.serializer(), it)) }
                }
                is ContextSummary -> buildMap {
                    putAll(json.encodeToJsonElement(Metadata.serializer(), value.metadata).jsonObject)
                    value.payload?.let { put("context_summary", json.encodeToJsonElement(cat.vaala.openvaala.protocol.ContextSummary.serializer(), it)) }
                }
                is EncryptedReasoningRejected -> buildMap {
                    putAll(json.encodeToJsonElement(Metadata.serializer(), value.metadata).jsonObject)
                }
                is ExecutorsChange -> buildMap {
                    putAll(json.encodeToJsonElement(Metadata.serializer(), value.metadata).jsonObject)
                    value.payload?.let { put("executors_change", json.encodeToJsonElement(cat.vaala.openvaala.protocol.ExecutorsChange.serializer(), it)) }
                }
                is HookRun -> buildMap {
                    putAll(json.encodeToJsonElement(Metadata.serializer(), value.metadata).jsonObject)
                    value.payload?.let { put("hook_run", json.encodeToJsonElement(cat.vaala.openvaala.protocol.HookRun.serializer(), it)) }
                }
                is MemoryIndex -> buildMap {
                    putAll(json.encodeToJsonElement(Metadata.serializer(), value.metadata).jsonObject)
                    value.payload?.let { put("memory_index", json.encodeToJsonElement(cat.vaala.openvaala.protocol.MemoryIndex.serializer(), it)) }
                }
                is Message -> buildMap {
                    putAll(json.encodeToJsonElement(Metadata.serializer(), value.metadata).jsonObject)
                    value.payload?.let { put("message", json.encodeToJsonElement(cat.vaala.openvaala.protocol.Message.serializer(), it)) }
                }
                is ModelCallResult -> buildMap {
                    putAll(json.encodeToJsonElement(Metadata.serializer(), value.metadata).jsonObject)
                }
                is ModelChange -> buildMap {
                    putAll(json.encodeToJsonElement(Metadata.serializer(), value.metadata).jsonObject)
                    value.payload?.let { put("model_change", json.encodeToJsonElement(cat.vaala.openvaala.protocol.ModelChange.serializer(), it)) }
                }
                is ModelError -> buildMap {
                    putAll(json.encodeToJsonElement(Metadata.serializer(), value.metadata).jsonObject)
                    value.payload?.let { put("model_error", json.encodeToJsonElement(cat.vaala.openvaala.protocol.ModelError.serializer(), it)) }
                }
                is Reasoning -> buildMap {
                    putAll(json.encodeToJsonElement(Metadata.serializer(), value.metadata).jsonObject)
                    value.payload?.let { put("reasoning", json.encodeToJsonElement(cat.vaala.openvaala.protocol.Reasoning.serializer(), it)) }
                }
                is SessionFork -> buildMap {
                    putAll(json.encodeToJsonElement(Metadata.serializer(), value.metadata).jsonObject)
                    value.payload?.let { put("session_fork", json.encodeToJsonElement(cat.vaala.openvaala.protocol.SessionFork.serializer(), it)) }
                }
                is SkillInstruction -> buildMap {
                    putAll(json.encodeToJsonElement(Metadata.serializer(), value.metadata).jsonObject)
                    value.payload?.let { put("skill_instruction", json.encodeToJsonElement(cat.vaala.openvaala.protocol.SkillInstruction.serializer(), it)) }
                }
                is ToolCall -> buildMap {
                    putAll(json.encodeToJsonElement(Metadata.serializer(), value.metadata).jsonObject)
                    value.payload?.let { put("tool_call", json.encodeToJsonElement(cat.vaala.openvaala.protocol.ToolCall.serializer(), it)) }
                }
                is ToolResult -> buildMap {
                    putAll(json.encodeToJsonElement(Metadata.serializer(), value.metadata).jsonObject)
                    value.payload?.let { put("tool_result", json.encodeToJsonElement(cat.vaala.openvaala.protocol.ToolResult.serializer(), it)) }
                }
                is TurnInterrupted -> buildMap {
                    putAll(json.encodeToJsonElement(Metadata.serializer(), value.metadata).jsonObject)
                }
                is Unknown -> value.fields
            }
            encoder.encodeJsonElement(JsonObject(fields + ("kind" to JsonPrimitive(value.kind.rawValue))))
        }
    }
}

typealias ItemID = String

@Serializable
@JvmInline
value class ItemKind(val rawValue: String) {
    companion object {
        val AgentChange = ItemKind("agent_change")
        val AgentsInstruction = ItemKind("agents_instruction")
        val ClientInstruction = ItemKind("client_instruction")
        val ContextSummary = ItemKind("context_summary")
        val EncryptedReasoningRejected = ItemKind("encrypted_reasoning_rejected")
        val ExecutorsChange = ItemKind("executors_change")
        val HookRun = ItemKind("hook_run")
        val MemoryIndex = ItemKind("memory_index")
        val Message = ItemKind("message")
        val ModelCallResult = ItemKind("model_call_result")
        val ModelChange = ItemKind("model_change")
        val ModelError = ItemKind("model_error")
        val Reasoning = ItemKind("reasoning")
        val SessionFork = ItemKind("session_fork")
        val SkillInstruction = ItemKind("skill_instruction")
        val ToolCall = ItemKind("tool_call")
        val ToolResult = ItemKind("tool_result")
        val TurnInterrupted = ItemKind("turn_interrupted")
    }
}

@Serializable
data class MemoryIndex(
    @SerialName("path") val path: String,
    @SerialName("project") @EncodeDefault(EncodeDefault.Mode.NEVER) val project: String? = null,
    @SerialName("text") val text: String,
    @SerialName("is_truncated") @EncodeDefault(EncodeDefault.Mode.NEVER) val isTruncated: Boolean? = null,
)

@Serializable
data class Message(
    @SerialName("from") val from: Address? = null,
    @SerialName("to") val to: Address? = null,
    @SerialName("content") val content: List<Content?>? = null,
    @SerialName("agent_sender") @EncodeDefault(EncodeDefault.Mode.NEVER) val agentSender: AgentSender? = null,
    @SerialName("subagent_notification") @EncodeDefault(EncodeDefault.Mode.NEVER) val subagentNotification: SubagentNotification? = null,
)

typealias ModelCallID = String

@Serializable
@JvmInline
value class ModelCallResult(val rawValue: String) {
    companion object {
        val Reply = ModelCallResult("reply")
        val ToolsRejected = ModelCallResult("tools_rejected")
    }
}

@Serializable
data class ModelCapabilities(
    @SerialName("input") val input: List<ModelInput>? = null,
)

@Serializable
data class ModelChange(
    @SerialName("previous_model") val previousModel: ModelRef,
    @SerialName("model") val model: ModelRef,
)

@Serializable
data class ModelDefaults(
    @SerialName("context_window") val contextWindow: Long,
    @SerialName("max_output_tokens") val maxOutputTokens: Long,
    @SerialName("thinking") val thinking: Boolean,
    @SerialName("reasoning_efforts") val reasoningEfforts: List<String>? = null,
    @SerialName("default_reasoning_effort") val defaultReasoningEffort: String,
    @SerialName("merge_message_roles") val mergeMessageRoles: List<String>? = null,
    @SerialName("capabilities") val capabilities: ProviderModelCapabilities,
)

@Serializable
data class ModelDefinition(
    @SerialName("ref") val ref: ModelRef,
    @SerialName("display_name") val displayName: String,
    @SerialName("icon") @EncodeDefault(EncodeDefault.Mode.NEVER) val icon: String? = null,
    @SerialName("description") @EncodeDefault(EncodeDefault.Mode.NEVER) val description: String? = null,
    @SerialName("harness_tool_profile") val harnessToolProfile: HarnessToolProfile,
    @SerialName("context_window") val contextWindow: Long,
    @SerialName("max_output_tokens") val maxOutputTokens: Long,
    @SerialName("thinking_enabled") val thinkingEnabled: Boolean,
    @SerialName("reasoning_efforts") val reasoningEfforts: List<String>? = null,
    @SerialName("default_reasoning_effort") @EncodeDefault(EncodeDefault.Mode.NEVER) val defaultReasoningEffort: String? = null,
    @SerialName("merge_message_roles") @EncodeDefault(EncodeDefault.Mode.NEVER) val mergeMessageRoles: List<Role>? = null,
    @SerialName("reasoning_context") @EncodeDefault(EncodeDefault.Mode.NEVER) val reasoningContext: ReasoningContext? = null,
    @SerialName("capabilities") val capabilities: ModelCapabilities,
    @SerialName("clear_reasoning_on_errors") @EncodeDefault(EncodeDefault.Mode.NEVER) val clearReasoningOnErrors: List<String>? = null,
)

@Serializable
data class ModelError(
    @SerialName("code") @EncodeDefault(EncodeDefault.Mode.NEVER) val code: String? = null,
    @SerialName("message") val message: String,
)

@Serializable
@JvmInline
value class ModelInput(val rawValue: String) {
    companion object {
        val Audio = ModelInput("audio")
        val Image = ModelInput("image")
        val Pdf = ModelInput("pdf")
        val Text = ModelInput("text")
        val Video = ModelInput("video")
    }
}

@Serializable
data class ModelRef(
    @SerialName("provider_id") val providerID: String,
    @SerialName("model_id") val modelID: String,
)

@Serializable
data class ModelSelection(
    @SerialName("ref") val ref: ModelRef,
    @SerialName("reasoning_effort") @EncodeDefault(EncodeDefault.Mode.NEVER) val reasoningEffort: String? = null,
)

typealias OptionalStringList = List<String>

@Serializable
@JvmInline
value class PathStyle(val rawValue: String) {
    companion object {
        val Posix = PathStyle("posix")
        val Windows = PathStyle("windows")
    }
}

@Serializable
data class ProviderConfig(
    @SerialName("id") val id: String,
    @SerialName("protocol") @EncodeDefault(EncodeDefault.Mode.NEVER) val protocol: String? = null,
    @SerialName("harness_tool_profile") @EncodeDefault(EncodeDefault.Mode.NEVER) val harnessToolProfile: String? = null,
    @SerialName("base_url") val baseURL: String,
    @SerialName("endpoints") @EncodeDefault(EncodeDefault.Mode.NEVER) val endpoints: Map<String, String>? = null,
    @SerialName("api_key") val apiKey: String,
    @SerialName("headers") @EncodeDefault(EncodeDefault.Mode.NEVER) val headers: Map<String, String>? = null,
    @SerialName("models") val models: Map<String, ProviderModelConfig?>? = null,
    @SerialName("clear_reasoning_on_errors") @EncodeDefault(EncodeDefault.Mode.NEVER) val clearReasoningOnErrors: List<String>? = null,
)

@Serializable
data class ProviderModelCapabilities(
    @SerialName("input") @EncodeDefault(EncodeDefault.Mode.NEVER) val input: OptionalStringList? = null,
)

@Serializable
data class ProviderModelConfig(
    @SerialName("harness_tool_profile") @EncodeDefault(EncodeDefault.Mode.NEVER) val harnessToolProfile: String? = null,
    @SerialName("protocol") @EncodeDefault(EncodeDefault.Mode.NEVER) val protocol: String? = null,
    @SerialName("upstream_model") @EncodeDefault(EncodeDefault.Mode.NEVER) val upstreamModel: String? = null,
    @SerialName("display_name") @EncodeDefault(EncodeDefault.Mode.NEVER) val displayName: String? = null,
    @SerialName("description") @EncodeDefault(EncodeDefault.Mode.NEVER) val description: String? = null,
    @SerialName("context_window") @EncodeDefault(EncodeDefault.Mode.NEVER) val contextWindow: Long? = null,
    @SerialName("max_output_tokens") @EncodeDefault(EncodeDefault.Mode.NEVER) val maxOutputTokens: Long? = null,
    @SerialName("thinking") @EncodeDefault(EncodeDefault.Mode.NEVER) val thinking: Boolean? = null,
    @SerialName("reasoning_efforts") @EncodeDefault(EncodeDefault.Mode.NEVER) val reasoningEfforts: OptionalStringList? = null,
    @SerialName("default_reasoning_effort") @EncodeDefault(EncodeDefault.Mode.NEVER) val defaultReasoningEffort: String? = null,
    @SerialName("merge_message_roles") @EncodeDefault(EncodeDefault.Mode.NEVER) val mergeMessageRoles: OptionalStringList? = null,
    @SerialName("reasoning_context") @EncodeDefault(EncodeDefault.Mode.NEVER) val reasoningContext: String? = null,
    @SerialName("capabilities") @EncodeDefault(EncodeDefault.Mode.NEVER) val capabilities: ProviderModelCapabilities? = null,
    @SerialName("clear_reasoning_on_errors") @EncodeDefault(EncodeDefault.Mode.NEVER) val clearReasoningOnErrors: List<String>? = null,
)

@Serializable
data class Reasoning(
    @SerialName("status") val status: ReasoningStatus,
    @SerialName("summary") @EncodeDefault(EncodeDefault.Mode.NEVER) val summary: List<String>? = null,
    @SerialName("content") @EncodeDefault(EncodeDefault.Mode.NEVER) val content: List<String>? = null,
    @SerialName("encrypted") @EncodeDefault(EncodeDefault.Mode.NEVER) val encrypted: String? = null,
    @SerialName("raw_json") @EncodeDefault(EncodeDefault.Mode.NEVER) val rawJSON: @Serializable(with = PresentJsonElementSerializer::class) JsonElement? = null,
)

@Serializable
@JvmInline
value class ReasoningStatus(val rawValue: String) {
    companion object {
        val Completed = ReasoningStatus("completed")
        val Interrupted = ReasoningStatus("interrupted")
    }
}

@Serializable
data class ReferenceContent(
    @SerialName("source") val source: ReferenceSource,
    @SerialName("excerpt") val excerpt: String,
    @SerialName("comment") val comment: String,
)

@Serializable
data class ReferenceSource(
    @SerialName("kind") val kind: String,
    @SerialName("location") @EncodeDefault(EncodeDefault.Mode.NEVER) val location: FileLocation? = null,
    @SerialName("browser_element") @EncodeDefault(EncodeDefault.Mode.NEVER) val browserElement: BrowserElementLocation? = null,
    @SerialName("log_level") @EncodeDefault(EncodeDefault.Mode.NEVER) val logLevel: String? = null,
    @SerialName("source_url") @EncodeDefault(EncodeDefault.Mode.NEVER) val sourceURL: String? = null,
    @SerialName("column") @EncodeDefault(EncodeDefault.Mode.NEVER) val column: Long? = null,
    @SerialName("uri") @EncodeDefault(EncodeDefault.Mode.NEVER) val uri: String? = null,
    @SerialName("start_line") @EncodeDefault(EncodeDefault.Mode.NEVER) val startLine: Long? = null,
    @SerialName("end_line") @EncodeDefault(EncodeDefault.Mode.NEVER) val endLine: Long? = null,
    @SerialName("ref") @EncodeDefault(EncodeDefault.Mode.NEVER) val ref: String? = null,
    @SerialName("conversation_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val conversationID: ConversationID? = null,
    @SerialName("session_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val sessionID: SessionID? = null,
    @SerialName("item_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val itemID: ItemID? = null,
)

@Serializable
data class SSHConfigHost(
    @SerialName("alias") val alias: String,
    @SerialName("address") val address: String,
    @SerialName("identity_file") @EncodeDefault(EncodeDefault.Mode.NEVER) val identityFile: String? = null,
)

@Serializable
data class SSHExecutorConfig(
    @SerialName("address") val address: String,
    @SerialName("identity_file") @EncodeDefault(EncodeDefault.Mode.NEVER) val identityFile: String? = null,
)

@Serializable
data class Session(
    @SerialName("id") val id: SessionID,
    @SerialName("updated_at") @EncodeDefault(EncodeDefault.Mode.NEVER) val updatedAt: Long? = null,
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("agent_name") val agentName: String,
    @SerialName("task_name") @EncodeDefault(EncodeDefault.Mode.NEVER) val taskName: String? = null,
    @SerialName("parent_session_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val parentSessionID: SessionID? = null,
    @SerialName("parent_turn_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val parentTurnID: TurnID? = null,
    @SerialName("parent_call_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val parentCallID: String? = null,
    @SerialName("model") @EncodeDefault(EncodeDefault.Mode.NEVER) val model: ModelSelection? = null,
    @SerialName("external") @EncodeDefault(EncodeDefault.Mode.NEVER) val external: ExternalSession? = null,
    @SerialName("agent_handoff") @EncodeDefault(EncodeDefault.Mode.NEVER) val agentHandoff: AgentHandoff? = null,
    @SerialName("labels") @EncodeDefault(EncodeDefault.Mode.NEVER) val labels: Map<String, String>? = null,
    @SerialName("background") @EncodeDefault(EncodeDefault.Mode.NEVER) val background: Boolean? = null,
    @SerialName("detached_conversation_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val detachedConversationID: ConversationID? = null,
    @SerialName("detached_from_conversation_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val detachedFromConversationID: ConversationID? = null,
    @SerialName("detached_from_session_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val detachedFromSessionID: SessionID? = null,
    @SerialName("suppress_finish_report") @EncodeDefault(EncodeDefault.Mode.NEVER) val suppressFinishReport: Boolean? = null,
)

@Serializable
data class SessionFork(
    @SerialName("source_session_id") val sourceSessionID: SessionID,
    @SerialName("source_conversation_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val sourceConversationID: ConversationID? = null,
    @SerialName("source_end_ordinal") @EncodeDefault(EncodeDefault.Mode.NEVER) val sourceEndOrdinal: Long? = null,
)

typealias SessionID = String

@Serializable
data class SkillInstruction(
    @SerialName("input_item_id") val inputItemID: ItemID,
    @SerialName("name") val name: String,
    @SerialName("path") val path: String,
    @SerialName("executor") val executor: String,
    @SerialName("text") val text: String,
)

@Serializable
data class SubagentNotification(
    @SerialName("source_turn_id") val sourceTurnID: TurnID,
    @SerialName("status") val status: TurnStatus,
)

@Serializable
data class TextContent(
    @SerialName("text") val text: String,
    @SerialName("is_context") @EncodeDefault(EncodeDefault.Mode.NEVER) val isContext: Boolean? = null,
)

@Serializable
data class TokenUsage(
    @SerialName("input") val input: Long,
    @SerialName("output") val output: Long,
    @SerialName("cache_read") val cacheRead: Long,
    @SerialName("cache_write") val cacheWrite: Long,
    @SerialName("reasoning") val reasoning: Long,
)

@Serializable
data class ToolCall(
    @SerialName("call_id") val callID: String,
    @SerialName("name") val name: String,
    @SerialName("arguments") val arguments: String,
    @SerialName("status") @EncodeDefault(EncodeDefault.Mode.NEVER) val status: ToolCallStatus? = null,
    @SerialName("provider_data") @EncodeDefault(EncodeDefault.Mode.NEVER) val providerData: ProviderData? = null,
)

@Serializable
@JvmInline
value class ToolCallStatus(val rawValue: String) {
    companion object {
        val Interrupted = ToolCallStatus("interrupted")
        val Ready = ToolCallStatus("ready")
    }
}

@Serializable
data class ToolDefinition(
    @SerialName("name") val name: String,
    @SerialName("description") val description: String,
    @SerialName("input_schema") val inputSchema: JsonElement,
    @SerialName("mcp_server_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val mcpServerID: String? = null,
)

@Serializable
data class ToolError(
    @SerialName("code") val code: String,
    @SerialName("message") val message: String,
)

@Serializable
data class ToolResult(
    @SerialName("call_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val callID: String? = null,
    @SerialName("executor") @EncodeDefault(EncodeDefault.Mode.NEVER) val executor: String? = null,
    @SerialName("content") @EncodeDefault(EncodeDefault.Mode.NEVER) val content: @Serializable(with = PresentJsonElementSerializer::class) JsonElement? = null,
    @SerialName("images") @EncodeDefault(EncodeDefault.Mode.NEVER) val images: List<ImageContent?>? = null,
    @SerialName("error") @EncodeDefault(EncodeDefault.Mode.NEVER) val error: ToolError? = null,
    @SerialName("truncated") @EncodeDefault(EncodeDefault.Mode.NEVER) val truncated: Boolean? = null,
    @SerialName("notice") @EncodeDefault(EncodeDefault.Mode.NEVER) val notice: String? = null,
)

@Serializable
data class Turn(
    @SerialName("id") val id: TurnID,
    @SerialName("updated_at") @EncodeDefault(EncodeDefault.Mode.NEVER) val updatedAt: Long? = null,
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("session_id") val sessionID: SessionID,
    @SerialName("status") val status: TurnStatus,
    @SerialName("is_compact_only") @EncodeDefault(EncodeDefault.Mode.NEVER) val isCompactOnly: Boolean? = null,
    @SerialName("final_model_call_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val finalModelCallID: ModelCallID? = null,
    @SerialName("error") @EncodeDefault(EncodeDefault.Mode.NEVER) val error: String? = null,
    @SerialName("items_range") @EncodeDefault(EncodeDefault.Mode.NEVER) val itemsRange: TurnItemRange? = null,
    @SerialName("usage") @EncodeDefault(EncodeDefault.Mode.NEVER) val usage: TokenUsage? = null,
    @SerialName("context_usage") @EncodeDefault(EncodeDefault.Mode.NEVER) val contextUsage: TurnContextUsage? = null,
    @SerialName("model") @EncodeDefault(EncodeDefault.Mode.NEVER) val model: ModelSelection? = null,
    @SerialName("executors") @EncodeDefault(EncodeDefault.Mode.NEVER) val executors: List<TurnExecutor>? = null,
)

@Serializable
data class TurnContextUsage(
    @SerialName("model_call_id") val modelCallID: ModelCallID,
    @SerialName("input_through_item_id") val inputThroughItemID: ItemID,
    @SerialName("usage") @EncodeDefault(EncodeDefault.Mode.NEVER) val usage: TokenUsage? = null,
    @SerialName("reasoning_context") @EncodeDefault(EncodeDefault.Mode.NEVER) val reasoningContext: ReasoningContext? = null,
)

@Serializable
data class TurnExecutor(
    @SerialName("id") val id: String,
    @SerialName("workspace_directory") @EncodeDefault(EncodeDefault.Mode.NEVER) val workspaceDirectory: String? = null,
    @SerialName("description") @EncodeDefault(EncodeDefault.Mode.NEVER) val description: String? = null,
    @SerialName("is_dynamic") @EncodeDefault(EncodeDefault.Mode.NEVER) val isDynamic: Boolean? = null,
)

typealias TurnID = String

@Serializable
data class TurnItemRange(
    @SerialName("first_ordinal") val firstOrdinal: @Serializable(with = ULongAsJsonNumberSerializer::class) ULong,
    @SerialName("last_ordinal") val lastOrdinal: @Serializable(with = ULongAsJsonNumberSerializer::class) ULong,
)

@Serializable
@JvmInline
value class TurnStatus(val rawValue: String) {
    companion object {
        val Completed = TurnStatus("completed")
        val Failed = TurnStatus("failed")
        val Interrupted = TurnStatus("interrupted")
        val Running = TurnStatus("running")
    }
}

@Serializable
@JvmInline
value class ExecutionStreamType(val rawValue: String) {
    companion object {
        val FileCopy = ExecutionStreamType("file_copy")
        val Terminal = ExecutionStreamType("terminal")
    }
}

@Serializable
data class ExternalSessionInfo(
    @SerialName("session_id") val sessionID: String,
    @SerialName("cwd") val cwd: String,
    @SerialName("title") val title: String,
    @SerialName("updated_at") val updatedAt: Long,
)

@Serializable
data class ExternalSessionPreview(
    @SerialName("first_user_message") val firstUserMessage: String,
    @SerialName("last_user_message") val lastUserMessage: String,
)

@Serializable
data class HookInfo(
    @SerialName("key") val key: String,
    @SerialName("event") val event: HookEventName,
    @SerialName("matcher") @EncodeDefault(EncodeDefault.Mode.NEVER) val matcher: String? = null,
    @SerialName("handler") val handler: String,
    @SerialName("timeout_seconds") val timeoutSeconds: Long,
    @SerialName("source_path") val sourcePath: String,
    @SerialName("display_order") val displayOrder: Long,
    @SerialName("current_hash") val currentHash: String,
    @SerialName("plugin_name") @EncodeDefault(EncodeDefault.Mode.NEVER) val pluginName: String? = null,
)

@Serializable
@JvmInline
value class ConnectionState(val rawValue: String) {
    companion object {
        val Connected = ConnectionState("connected")
        val Connecting = ConnectionState("connecting")
        val Failed = ConnectionState("failed")
    }
}

@Serializable
data class ConnectionTool(
    @SerialName("name") val name: String,
    @SerialName("original_name") val originalName: String,
    @SerialName("description") @EncodeDefault(EncodeDefault.Mode.NEVER) val description: String? = null,
    @SerialName("input_schema") val inputSchema: JsonElement,
)

@Serializable
data class AgentInfo(
    @SerialName("name") val name: String,
    @SerialName("type") val type: AgentType,
    @SerialName("description") @EncodeDefault(EncodeDefault.Mode.NEVER) val description: String? = null,
    @SerialName("icon") @EncodeDefault(EncodeDefault.Mode.NEVER) val icon: String? = null,
    @SerialName("default_model") @EncodeDefault(EncodeDefault.Mode.NEVER) val defaultModel: ModelRef? = null,
)

@Serializable
data class AgentOptionsRequest(
    @SerialName("agent_name") val agentName: String,
    @SerialName("executor_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val executorID: String? = null,
    @SerialName("cwd") @EncodeDefault(EncodeDefault.Mode.NEVER) val cwd: String? = null,
    @SerialName("selections") @EncodeDefault(EncodeDefault.Mode.NEVER) val selections: List<ExternalOptionSelection>? = null,
    @SerialName("refresh") @EncodeDefault(EncodeDefault.Mode.NEVER) val refresh: Boolean? = null,
)

@Serializable
data class AttachBrowserParams(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("executor_id") val executorID: String,
    @SerialName("session_name") val sessionName: String,
    @SerialName("open_url") @EncodeDefault(EncodeDefault.Mode.NEVER) val openURL: String? = null,
    @SerialName("config") @EncodeDefault(EncodeDefault.Mode.NEVER) val config: @Serializable(with = PresentJsonElementSerializer::class) JsonElement? = null,
    @SerialName("quality") @EncodeDefault(EncodeDefault.Mode.NEVER) val quality: Long? = null,
)

@Serializable
data class AttachDesktopParams(
    @SerialName("executor_id") val executorID: String,
    @SerialName("protocol_version") val protocolVersion: @Serializable(with = ULongAsJsonNumberSerializer::class) ULong,
)

@Serializable
@JvmInline
value class BrowserAction(val rawValue: String) {
    companion object {
        val Back = BrowserAction("back")
        val Close = BrowserAction("close")
        val Forward = BrowserAction("forward")
        val Open = BrowserAction("open")
        val Reload = BrowserAction("reload")
        val TabClose = BrowserAction("tab_close")
        val TabNew = BrowserAction("tab_new")
        val TabSelect = BrowserAction("tab_select")
        val Viewport = BrowserAction("viewport")
    }
}

@Serializable
data class BrowserElementInfo(
    @SerialName("url") val url: String,
    @SerialName("title") val title: String,
    @SerialName("selector") val selector: String,
    @SerialName("component") @EncodeDefault(EncodeDefault.Mode.NEVER) val component: String? = null,
    @SerialName("text") val text: String,
    @SerialName("rect") val rect: BrowserRect,
    @SerialName("viewport_width") val viewportWidth: Long,
    @SerialName("viewport_height") val viewportHeight: Long,
)

@Serializable
data class BrowserRect(
    @SerialName("x") val x: Double,
    @SerialName("y") val y: Double,
    @SerialName("width") val width: Double,
    @SerialName("height") val height: Double,
)

@Serializable
data class BrowserSessionInfo(
    @SerialName("session_name") val sessionName: String,
    @SerialName("enabled") val enabled: Boolean,
    @SerialName("connected") val connected: Boolean,
    @SerialName("screencasting") val screencasting: Boolean,
)

@Serializable
data class ContextUsage(
    @SerialName("window") val window: Long,
    @SerialName("tokens") val tokens: Long,
    @SerialName("source") val source: ContextUsageSource,
)

@Serializable
@JvmInline
value class ContextUsageSource(val rawValue: String) {
    companion object {
        val Actual = ContextUsageSource("actual")
        val Estimated = ContextUsageSource("estimated")
        val Unknown = ContextUsageSource("unknown")
    }
}

@Serializable
data class ControlBrowserParams(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("executor_id") val executorID: String,
    @SerialName("session_name") val sessionName: String,
    @SerialName("action") val action: BrowserAction,
    @SerialName("tab_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val tabID: String? = null,
    @SerialName("url") @EncodeDefault(EncodeDefault.Mode.NEVER) val url: String? = null,
    @SerialName("width") @EncodeDefault(EncodeDefault.Mode.NEVER) val width: Long? = null,
    @SerialName("height") @EncodeDefault(EncodeDefault.Mode.NEVER) val height: Long? = null,
)

@Serializable
data class ExecutorCopyFileRequest(
    @SerialName("conversation_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val conversationID: ConversationID? = null,
    @SerialName("source_executor") val sourceExecutor: String,
    @SerialName("source_path") val sourcePath: String,
    @SerialName("target_executor") val targetExecutor: String,
    @SerialName("target_path") val targetPath: String,
    @SerialName("cwd") @EncodeDefault(EncodeDefault.Mode.NEVER) val cwd: String? = null,
    @SerialName("overwrite") @EncodeDefault(EncodeDefault.Mode.NEVER) val overwrite: Boolean? = null,
    @SerialName("report_progress") @EncodeDefault(EncodeDefault.Mode.NEVER) val reportProgress: Boolean? = null,
)

@Serializable
data class ExecutorExecRequest(
    @SerialName("conversation_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val conversationID: ConversationID? = null,
    @SerialName("executor_id") val executorID: String,
    @SerialName("cwd") @EncodeDefault(EncodeDefault.Mode.NEVER) val cwd: String? = null,
    @SerialName("command") val command: String,
    @SerialName("args") @EncodeDefault(EncodeDefault.Mode.NEVER) val args: List<String>? = null,
)

@Serializable
data class ExecutorExecResult(
    @SerialName("exit_code") val exitCode: Long,
    @SerialName("stdout") val stdout: String,
    @SerialName("stderr") val stderr: String,
)

@Serializable
data class ExternalSessionRequest(
    @SerialName("agent_name") val agentName: String,
    @SerialName("executor_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val executorID: String? = null,
    @SerialName("cwd") @EncodeDefault(EncodeDefault.Mode.NEVER) val cwd: String? = null,
    @SerialName("external_session_id") val externalSessionID: String,
)

@Serializable
data class ExternalSessionsRequest(
    @SerialName("agent_name") val agentName: String,
    @SerialName("executor_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val executorID: String? = null,
    @SerialName("cwd") @EncodeDefault(EncodeDefault.Mode.NEVER) val cwd: String? = null,
    @SerialName("query") @EncodeDefault(EncodeDefault.Mode.NEVER) val query: String? = null,
    @SerialName("cursor") @EncodeDefault(EncodeDefault.Mode.NEVER) val cursor: String? = null,
)

@Serializable
data class ExternalSessionsResult(
    @SerialName("sessions") val sessions: List<ExternalSessionInfo>? = null,
    @SerialName("next_cursor") @EncodeDefault(EncodeDefault.Mode.NEVER) val nextCursor: String? = null,
)

@Serializable
data class FileEntry(
    @SerialName("name") val name: String,
    @SerialName("is_directory") val isDirectory: Boolean,
)

@Serializable
data class FileImage(
    @SerialName("mime") val mime: String,
    @SerialName("data") val data: @Serializable(with = Base64ByteArraySerializer::class) ByteArray? = null,
)

@Serializable
data class GitFileChange(
    @SerialName("path") val path: String,
    @SerialName("old_path") @EncodeDefault(EncodeDefault.Mode.NEVER) val oldPath: String? = null,
    @SerialName("kind") val kind: String,
)

@Serializable
data class GitStatusParams(
    @SerialName("location") val location: FileLocation,
)

@Serializable
data class GitStatusResult(
    @SerialName("executor_id") val executorID: String,
    @SerialName("cwd") val cwd: String,
    @SerialName("is_repository") val isRepository: Boolean,
    @SerialName("branch") val branch: String,
    @SerialName("files") val files: List<GitFileChange>? = null,
)

@Serializable
data class ImportSessionRequest(
    @SerialName("agent_name") val agentName: String,
    @SerialName("executor_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val executorID: String? = null,
    @SerialName("cwd") @EncodeDefault(EncodeDefault.Mode.NEVER) val cwd: String? = null,
    @SerialName("external_session_id") val externalSessionID: String,
    @SerialName("title") @EncodeDefault(EncodeDefault.Mode.NEVER) val title: String? = null,
)

@Serializable
data class LastRequestUsage(
    @SerialName("model_call_id") val modelCallID: ModelCallID,
    @SerialName("model") val model: ModelRef,
    @SerialName("usage") val usage: TokenUsage,
    @SerialName("estimated_tokens") val estimatedTokens: Long,
)

@Serializable
data class ListBrowserSessionsParams(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("executor_id") val executorID: String,
)

@Serializable
data class ListBrowserSessionsResult(
    @SerialName("executor_id") val executorID: String,
    @SerialName("default_session_name") val defaultSessionName: String,
    @SerialName("sessions") val sessions: List<BrowserSessionInfo>? = null,
)

@Serializable
data class ListFilesParams(
    @SerialName("location") val location: FileLocation,
)

@Serializable
data class ListFilesResult(
    @SerialName("executor_id") val executorID: String,
    @SerialName("cwd") val cwd: String,
    @SerialName("entries") val entries: List<FileEntry>? = null,
)

@Serializable
data class ModelList(
    @SerialName("models") val models: List<ModelDefinition?>? = null,
    @SerialName("agent_default_model") @EncodeDefault(EncodeDefault.Mode.NEVER) val agentDefaultModel: ModelRef? = null,
)

@Serializable
data class ReadFileParams(
    @SerialName("location") val location: FileLocation,
    @SerialName("ref") @EncodeDefault(EncodeDefault.Mode.NEVER) val ref: String? = null,
)

@Serializable
data class ReadFileResult(
    @SerialName("image") @EncodeDefault(EncodeDefault.Mode.NEVER) val image: FileImage? = null,
    @SerialName("executor_id") val executorID: String,
    @SerialName("cwd") val cwd: String,
    @SerialName("read_only") val readOnly: Boolean,
    @SerialName("content") val content: String,
    @SerialName("is_binary") val isBinary: Boolean,
    @SerialName("too_large") val tooLarge: Boolean,
    @SerialName("revision") val revision: String,
)

@Serializable
data class RunningConversations(
    @SerialName("conversation_ids") val conversationIDs: List<ConversationID>? = null,
)

@Serializable
data class SessionContextUsage(
    @SerialName("window") val window: Long,
    @SerialName("threshold_tokens") val thresholdTokens: Long,
    @SerialName("next_request") val nextRequest: ContextUsage,
    @SerialName("last_request") @EncodeDefault(EncodeDefault.Mode.NEVER) val lastRequest: LastRequestUsage? = null,
    @SerialName("system_tokens") val systemTokens: Long,
    @SerialName("tool_tokens") val toolTokens: Long,
    @SerialName("items") val items: List<ItemTokens>? = null,
)

@Serializable
data class SessionRuntimeInfo(
    @SerialName("session") val session: Session,
    @SerialName("state") val state: SessionState,
    @SerialName("active_turn_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val activeTurnID: TurnID? = null,
    @SerialName("last_turn_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val lastTurnID: TurnID? = null,
    @SerialName("last_turn_status") @EncodeDefault(EncodeDefault.Mode.NEVER) val lastTurnStatus: TurnStatus? = null,
    @SerialName("active_turn_model") @EncodeDefault(EncodeDefault.Mode.NEVER) val activeTurnModel: ModelSelection? = null,
    @SerialName("context") val context: ContextUsage,
    @SerialName("usage") val usage: TokenUsage,
)

@Serializable
data class SetDefinitionsResult(
    @SerialName("pending_conversation_ids") val pendingConversationIDs: List<ConversationID>? = null,
)

@Serializable
data class WriteFileParams(
    @SerialName("location") val location: FileLocation,
    @SerialName("content") val content: String,
    @SerialName("base_revision") val baseRevision: String,
)

@Serializable
data class WriteFileResult(
    @SerialName("revision") val revision: String,
)

@Serializable
data class AgentNameParams(
    @SerialName("name") val name: String,
)

@Serializable
data class AppendContextItemsParams(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("items") val items: List<Item?>? = null,
)

@Serializable
data class BrowserAttachResult(
    @SerialName("attachment_id") val attachmentID: String,
    @SerialName("stream_id") val streamID: @Serializable(with = ULongAsJsonNumberSerializer::class) ULong,
)

@Serializable
data class BrowserClosedParams(
    @SerialName("attachment_id") val attachmentID: String,
    @SerialName("reason") val reason: String,
)

@Serializable
data class BrowserDetachParams(
    @SerialName("attachment_id") val attachmentID: String,
)

@Serializable
data class BrowserMessageParams(
    @SerialName("attachment_id") val attachmentID: String,
    @SerialName("payload") val payload: JsonElement,
)

@Serializable
data class BrowserPickParams(
    @SerialName("attachment_id") val attachmentID: String,
    @SerialName("x") val x: Long,
    @SerialName("y") val y: Long,
)

@Serializable
data class CallExecutorToolParams(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("source_session_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val sourceSessionID: SessionID? = null,
    @SerialName("name") val name: String,
    @SerialName("arguments") @EncodeDefault(EncodeDefault.Mode.NEVER) val arguments: @Serializable(with = PresentJsonElementSerializer::class) JsonElement? = null,
)

@Serializable
data class ClientInfo(
    @SerialName("name") val name: String,
    @SerialName("version") @EncodeDefault(EncodeDefault.Mode.NEVER) val version: String? = null,
)

@Serializable
data class ClientMCPClosedParams(
    @SerialName("stream_id") val streamID: String,
    @SerialName("error") @EncodeDefault(EncodeDefault.Mode.NEVER) val error: String? = null,
)

@Serializable
data class ClientMCPConnectParams(
    @SerialName("stream_id") val streamID: String,
    @SerialName("server_id") val serverID: String,
)

@Serializable
data class ClientMCPDisconnectParams(
    @SerialName("stream_id") val streamID: String,
)

@Serializable
data class ClientMCPMessageParams(
    @SerialName("stream_id") val streamID: String,
    @SerialName("message") val message: JsonElement,
)

@Serializable
data class CompactContextResult(
    @SerialName("turn_id") val turnID: TurnID,
)

@Serializable
data class ConversationParams(
    @SerialName("conversation_id") val conversationID: ConversationID,
)

@Serializable
data class ConversationResult(
    @SerialName("conversation") val conversation: Conversation,
)

@Serializable
data class ConversationTitleUpdatedParams(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("session_id") val sessionID: SessionID,
    @SerialName("subscription") val subscription: SubscriptionKind,
    @SerialName("title") val title: String,
)

@Serializable
data class CreateConversationParams(
    @SerialName("conversation_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val conversationID: ConversationID? = null,
    @SerialName("initial_options") @EncodeDefault(EncodeDefault.Mode.NEVER) val initialOptions: List<ExternalOptionSelection>? = null,
    @SerialName("agent_name") val agentName: String,
    @SerialName("model") @EncodeDefault(EncodeDefault.Mode.NEVER) val model: ModelSelection? = null,
    @SerialName("executor_settings") val executorSettings: ExecutorSettings,
    @SerialName("environment") @EncodeDefault(EncodeDefault.Mode.NEVER) val environment: List<String>? = null,
    @SerialName("ephemeral") @EncodeDefault(EncodeDefault.Mode.NEVER) val ephemeral: Boolean? = null,
    @SerialName("without_executors") @EncodeDefault(EncodeDefault.Mode.NEVER) val withoutExecutors: Boolean? = null,
)

@Serializable
data class DeleteExecutorParams(
    @SerialName("executor_id") val executorID: String,
)

@Serializable
data class DesktopAttachResult(
    @SerialName("stream_id") val streamID: @Serializable(with = ULongAsJsonNumberSerializer::class) ULong,
    @SerialName("desktop_id") val desktopID: String,
)

@Serializable
data class DesktopClosedParams(
    @SerialName("stream_id") val streamID: @Serializable(with = ULongAsJsonNumberSerializer::class) ULong,
    @SerialName("error") val error: DesktopError,
)

@Serializable
data class DesktopDetachParams(
    @SerialName("stream_id") val streamID: @Serializable(with = ULongAsJsonNumberSerializer::class) ULong,
)

@Serializable
data class DesktopHostVersionMismatchParams(
    @SerialName("stream_id") val streamID: @Serializable(with = ULongAsJsonNumberSerializer::class) ULong,
    @SerialName("envd_version") val envdVersion: String,
    @SerialName("serve_version") val serveVersion: String,
    @SerialName("upgrade_command") @EncodeDefault(EncodeDefault.Mode.NEVER) val upgradeCommand: String? = null,
)

@Serializable
data object EmptyParams

@Serializable
data object EmptyResult

@Serializable
data class ExecutorCopyFileProgressParams(
    @SerialName("bytes") val bytes: Long,
    @SerialName("total") val total: Long,
)

@Serializable
data class ExecutorStatusParams(
    @SerialName("executor_id") val executorID: String,
)

@Serializable
data class ExecutorStatusUpdatedParams(
    @SerialName("executor_id") val executorID: String,
    @SerialName("status") val status: EnvdStatus,
)

@Serializable
data class ForkConversationParams(
    @SerialName("source_session_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val sourceSessionID: SessionID? = null,
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("before_turn_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val beforeTurnID: TurnID? = null,
    @SerialName("last_turn_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val lastTurnID: TurnID? = null,
    @SerialName("agent_name") @EncodeDefault(EncodeDefault.Mode.NEVER) val agentName: String? = null,
    @SerialName("initial_options") @EncodeDefault(EncodeDefault.Mode.NEVER) val initialOptions: List<ExternalOptionSelection>? = null,
    @SerialName("model") @EncodeDefault(EncodeDefault.Mode.NEVER) val model: ModelSelection? = null,
    @SerialName("executor_settings") val executorSettings: ExecutorSettings,
    @SerialName("environment") @EncodeDefault(EncodeDefault.Mode.NEVER) val environment: List<String>? = null,
    @SerialName("ephemeral") @EncodeDefault(EncodeDefault.Mode.NEVER) val ephemeral: Boolean? = null,
)

@Serializable
data class GetExecutorConnectCommandsParams(
    @SerialName("executor_id") val executorID: String,
    @SerialName("server_url") val serverURL: String,
)

@Serializable
data class GetExecutorConnectCommandsResult(
    @SerialName("link") val link: String,
    @SerialName("is_loopback") val isLoopback: Boolean,
    @SerialName("options") val options: List<ExecutorConnectOption>? = null,
)

@Serializable
data class GetSessionParams(
    @SerialName("session_id") val sessionID: SessionID,
)

@Serializable
data class GetSkillParams(
    @SerialName("file") @EncodeDefault(EncodeDefault.Mode.NEVER) val file: String? = null,
    @SerialName("name") val name: String,
    @SerialName("conversation_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val conversationID: ConversationID? = null,
    @SerialName("agent_name") @EncodeDefault(EncodeDefault.Mode.NEVER) val agentName: String? = null,
    @SerialName("executor_settings") @EncodeDefault(EncodeDefault.Mode.NEVER) val executorSettings: ExecutorSettings? = null,
)

@Serializable
data class GetSkillResult(
    @SerialName("content") val content: String,
)

@Serializable
data class GetTurnsParams(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("session_id") val sessionID: SessionID,
    @SerialName("turn_ids") val turnIDs: List<TurnID>? = null,
)

@Serializable
data class GetTurnsResult(
    @SerialName("turns") val turns: List<Turn>? = null,
)

@Serializable
data class GetWorldResult(
    @SerialName("settings") val settings: WorldSettings,
    @SerialName("running") val running: WorldRunning,
)

@Serializable
data class HookRunParams(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("session_id") val sessionID: SessionID,
    @SerialName("subscription") val subscription: SubscriptionKind,
    @SerialName("turn_id") val turnID: TurnID,
    @SerialName("hook_run") val hookRun: HookRun? = null,
)

@Serializable
data class InitializeParams(
    @SerialName("client_info") val clientInfo: ClientInfo,
    @SerialName("protocol_version") val protocolVersion: String,
)

@Serializable
data class InitializeResult(
    @SerialName("server_info") val serverInfo: ServerInfo,
    @SerialName("protocol_version") val protocolVersion: String,
    @SerialName("server_id") val serverID: String,
)

@Serializable
data class InterruptTurnResult(
    @SerialName("turn_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val turnID: TurnID? = null,
)

@Serializable
data class InterruptTurnWithInputParams(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("item_id") val itemID: ItemID,
    @SerialName("turn_id") val turnID: TurnID,
)

@Serializable
data class ItemEventParams(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("session_id") val sessionID: SessionID,
    @SerialName("subscription") val subscription: SubscriptionKind,
    @SerialName("turn_id") val turnID: TurnID,
    @SerialName("item_index") val itemIndex: Long,
    @SerialName("item") @EncodeDefault(EncodeDefault.Mode.NEVER) val item: Item? = null,
    @SerialName("delta") @EncodeDefault(EncodeDefault.Mode.NEVER) val delta: AgentItemDelta? = null,
    @SerialName("tool_progress") @EncodeDefault(EncodeDefault.Mode.NEVER) val toolProgress: AgentToolProgress? = null,
)

@Serializable
data class ItemsSavedParams(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("session_id") val sessionID: SessionID,
    @SerialName("subscription") val subscription: SubscriptionKind,
    @SerialName("turn_id") val turnID: TurnID,
    @SerialName("items") val items: List<LoggedItem>? = null,
)

@Serializable
data class JSONRPCError(
    @SerialName("code") val code: Long,
    @SerialName("message") val message: String,
    @SerialName("data") @EncodeDefault(EncodeDefault.Mode.NEVER) val data: JSONRPCErrorData? = null,
)

@Serializable
data class JSONRPCErrorData(
    @SerialName("code") val code: String,
)

@Serializable
data class JSONRPCMessage(
    @SerialName("id") @EncodeDefault(EncodeDefault.Mode.NEVER) val id: @Serializable(with = PresentJsonElementSerializer::class) JsonElement? = null,
    @SerialName("method") @EncodeDefault(EncodeDefault.Mode.NEVER) val method: String? = null,
    @SerialName("params") @EncodeDefault(EncodeDefault.Mode.NEVER) val params: @Serializable(with = PresentJsonElementSerializer::class) JsonElement? = null,
    @SerialName("result") @EncodeDefault(EncodeDefault.Mode.NEVER) val result: @Serializable(with = PresentJsonElementSerializer::class) JsonElement? = null,
    @SerialName("error") @EncodeDefault(EncodeDefault.Mode.NEVER) val error: JSONRPCError? = null,
)

@Serializable
data class JSONRPCRequest(
    @SerialName("id") val id: JsonElement,
    @SerialName("method") val method: String,
    @SerialName("params") val params: JsonElement,
)

@Serializable
data class JoinDesktopParams(
    @SerialName("desktop_id") val desktopID: String,
)

@Serializable
data class ListAgentPresetsResult(
    @SerialName("presets") val presets: List<AgentPreset>? = null,
)

@Serializable
data class ListAgentsResult(
    @SerialName("agents") val agents: List<AgentInfo>? = null,
)

@Serializable
data class ListCatalogProvidersResult(
    @SerialName("providers") val providers: List<CatalogProvider>? = null,
)

@Serializable
data class ListConversationsParams(
    @SerialName("directories") @EncodeDefault(EncodeDefault.Mode.NEVER) val directories: List<String>? = null,
    @SerialName("project") @EncodeDefault(EncodeDefault.Mode.NEVER) val project: ProjectParams? = null,
    @SerialName("search_term") @EncodeDefault(EncodeDefault.Mode.NEVER) val searchTerm: String? = null,
    @SerialName("source") @EncodeDefault(EncodeDefault.Mode.NEVER) val source: String? = null,
    @SerialName("order") @EncodeDefault(EncodeDefault.Mode.NEVER) val order: Order? = null,
    @SerialName("cursor") @EncodeDefault(EncodeDefault.Mode.NEVER) val cursor: RecordCursorConversationID? = null,
    @SerialName("limit") @EncodeDefault(EncodeDefault.Mode.NEVER) val limit: Long? = null,
    @SerialName("archived") @EncodeDefault(EncodeDefault.Mode.NEVER) val archived: Boolean? = null,
)

@Serializable
data class ListConversationsResult(
    @SerialName("conversations") val conversations: List<ConversationListEntry>? = null,
    @SerialName("next_cursor") @EncodeDefault(EncodeDefault.Mode.NEVER) val nextCursor: RecordCursorConversationID? = null,
)

@Serializable
data class ListDirectoriesParams(
    @SerialName("executor_id") val executorID: String,
    @SerialName("directory") val directory: String,
    @SerialName("base_directory") @EncodeDefault(EncodeDefault.Mode.NEVER) val baseDirectory: String? = null,
)

@Serializable
data class ListExecutorConfigsResult(
    @SerialName("executors") val executors: List<ExecutorConfig>? = null,
    @SerialName("local_desktop") @EncodeDefault(EncodeDefault.Mode.NEVER) val localDesktop: DesktopConfig? = null,
)

@Serializable
data class ListExecutorsParams(
    @SerialName("refresh_tools") @EncodeDefault(EncodeDefault.Mode.NEVER) val refreshTools: Boolean? = null,
    @SerialName("conversation_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val conversationID: ConversationID? = null,
)

@Serializable
data class ListExecutorsResult(
    @SerialName("default_executor_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val defaultExecutorID: String? = null,
    @SerialName("executors") val executors: List<ExecutorDetails>? = null,
)

@Serializable
data class ListHooksResult(
    @SerialName("hooks") val hooks: List<HookInfo?>? = null,
)

@Serializable
data class ListItemsParams(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("session_id") val sessionID: SessionID,
    @SerialName("order") @EncodeDefault(EncodeDefault.Mode.NEVER) val order: Direction? = null,
    @SerialName("cursor") @EncodeDefault(EncodeDefault.Mode.NEVER) val cursor: @Serializable(with = ULongAsJsonNumberSerializer::class) Ordinal? = null,
    @SerialName("limit") @EncodeDefault(EncodeDefault.Mode.NEVER) val limit: Long? = null,
)

@Serializable
data class ListItemsResult(
    @SerialName("items") val items: List<LoggedItem>? = null,
    @SerialName("next_cursor") @EncodeDefault(EncodeDefault.Mode.NEVER) val nextCursor: @Serializable(with = ULongAsJsonNumberSerializer::class) Ordinal? = null,
)

@Serializable
data class ListMCPServersResult(
    @SerialName("servers") val servers: List<MCPServerInfo>? = null,
)

@Serializable
data class ListModelsParams(
    @SerialName("agent_name") @EncodeDefault(EncodeDefault.Mode.NEVER) val agentName: String? = null,
    @SerialName("conversation_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val conversationID: ConversationID? = null,
    @SerialName("session_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val sessionID: SessionID? = null,
    @SerialName("executor_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val executorID: String? = null,
    @SerialName("cwd") @EncodeDefault(EncodeDefault.Mode.NEVER) val cwd: String? = null,
)

@Serializable
data class ListProjectsParams(
    @SerialName("source") @EncodeDefault(EncodeDefault.Mode.NEVER) val source: String? = null,
)

@Serializable
data class ListProjectsResult(
    @SerialName("projects") val projects: List<Project>? = null,
)

@Serializable
data class ListProvidersResult(
    @SerialName("providers") val providers: List<ProviderConfig>? = null,
    @SerialName("default_model") val defaultModel: String,
    @SerialName("defaults") val defaults: ModelDefaults,
)

@Serializable
data class ListSSHConfigHostsResult(
    @SerialName("hosts") val hosts: List<SSHConfigHost>? = null,
)

@Serializable
data class ListSessionsParams(
    @SerialName("source_session_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val sourceSessionID: SessionID? = null,
    @SerialName("filter") @EncodeDefault(EncodeDefault.Mode.NEVER) val filter: ListAgentsParam? = null,
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("order") @EncodeDefault(EncodeDefault.Mode.NEVER) val order: Order? = null,
    @SerialName("cursor") @EncodeDefault(EncodeDefault.Mode.NEVER) val cursor: RecordCursorSessionID? = null,
    @SerialName("limit") @EncodeDefault(EncodeDefault.Mode.NEVER) val limit: Long? = null,
)

@Serializable
data class ListSessionsResult(
    @SerialName("applied_filter") @EncodeDefault(EncodeDefault.Mode.NEVER) val appliedFilter: ListAgentsParam? = null,
    @SerialName("total_matched") @EncodeDefault(EncodeDefault.Mode.NEVER) val totalMatched: Long? = null,
    @SerialName("truncated") @EncodeDefault(EncodeDefault.Mode.NEVER) val truncated: Boolean? = null,
    @SerialName("hint") @EncodeDefault(EncodeDefault.Mode.NEVER) val hint: String? = null,
    @SerialName("sessions") val sessions: List<Session>? = null,
    @SerialName("next_cursor") @EncodeDefault(EncodeDefault.Mode.NEVER) val nextCursor: RecordCursorSessionID? = null,
)

@Serializable
data class ListSkillsParams(
    @SerialName("query") @EncodeDefault(EncodeDefault.Mode.NEVER) val query: String? = null,
    @SerialName("conversation_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val conversationID: ConversationID? = null,
    @SerialName("agent_name") @EncodeDefault(EncodeDefault.Mode.NEVER) val agentName: String? = null,
    @SerialName("executor_settings") @EncodeDefault(EncodeDefault.Mode.NEVER) val executorSettings: ExecutorSettings? = null,
    @SerialName("include_disabled") @EncodeDefault(EncodeDefault.Mode.NEVER) val includeDisabled: Boolean? = null,
)

@Serializable
data class ListTurnsParams(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("session_id") val sessionID: SessionID,
    @SerialName("order") @EncodeDefault(EncodeDefault.Mode.NEVER) val order: Order? = null,
    @SerialName("cursor") @EncodeDefault(EncodeDefault.Mode.NEVER) val cursor: RecordCursorTurnID? = null,
    @SerialName("limit") @EncodeDefault(EncodeDefault.Mode.NEVER) val limit: Long? = null,
)

@Serializable
data class ListTurnsResult(
    @SerialName("turns") val turns: List<Turn>? = null,
    @SerialName("next_cursor") @EncodeDefault(EncodeDefault.Mode.NEVER) val nextCursor: RecordCursorTurnID? = null,
)

@Serializable
data class LoggedItem(
    @SerialName("ordinal") val ordinal: @Serializable(with = ULongAsJsonNumberSerializer::class) Ordinal,
    @SerialName("item") val item: Item? = null,
)

@Serializable
data class OpenConversationParams(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("environment") @EncodeDefault(EncodeDefault.Mode.NEVER) val environment: List<String>? = null,
)

@Serializable
data class Project(
    @SerialName("executor_id") val executorID: String,
    @SerialName("directory") val directory: String,
    @SerialName("name") val name: String,
    @SerialName("latest_updated_at") val latestUpdatedAt: Long,
    @SerialName("created_at") val createdAt: Long,
    @SerialName("has_conversations") val hasConversations: Boolean,
)

@Serializable
data class ProjectParams(
    @SerialName("executor_id") val executorID: String,
    @SerialName("directory") val directory: String,
)

@Serializable
data class ProviderIDParams(
    @SerialName("provider_id") val providerID: String,
)

@Serializable
data class ProviderModelsResult(
    @SerialName("models") val models: Map<String, ProviderModelConfig?>? = null,
)

@Serializable
data class ProviderParams(
    @SerialName("provider") val provider: ProviderConfig,
)

@Serializable
data class ReadSessionHistoryParams(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("source_session_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val sourceSessionID: SessionID? = null,
    @SerialName("session_id") val sessionID: SessionID,
    @SerialName("cursor") @EncodeDefault(EncodeDefault.Mode.NEVER) val cursor: @Serializable(with = ULongAsJsonNumberSerializer::class) Ordinal? = null,
    @SerialName("limit") @EncodeDefault(EncodeDefault.Mode.NEVER) val limit: Long? = null,
)

@Serializable
data class ResetTokenResult(
    @SerialName("token") val token: String,
)

@Serializable
data class ResolveDirectoryParams(
    @SerialName("executor_id") val executorID: String,
    @SerialName("directory") val directory: String,
    @SerialName("base_directory") @EncodeDefault(EncodeDefault.Mode.NEVER) val baseDirectory: String? = null,
)

@Serializable
data class ResolveDirectoryResult(
    @SerialName("workspace_directory") val workspaceDirectory: String,
)

@Serializable
data class RunningConversationsClosedParams(
    @SerialName("reason") val reason: String,
)

@Serializable
data class SendSessionParams(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("source_session_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val sourceSessionID: SessionID? = null,
    @SerialName("session_id") val sessionID: SessionID,
    @SerialName("message") val message: String,
    @SerialName("mode") @EncodeDefault(EncodeDefault.Mode.NEVER) val mode: SessionInputMode? = null,
    @SerialName("model") @EncodeDefault(EncodeDefault.Mode.NEVER) val model: String? = null,
    @SerialName("reasoning_effort") @EncodeDefault(EncodeDefault.Mode.NEVER) val reasoningEffort: String? = null,
    @SerialName("interrupt") @EncodeDefault(EncodeDefault.Mode.NEVER) val interrupt: Boolean? = null,
)

@Serializable
data class SendSessionResult(
    @SerialName("input_item_id") val inputItemID: ItemID,
)

@Serializable
data class ServerInfo(
    @SerialName("name") val name: String,
)

@Serializable
data class SessionExternalStateUpdatedParams(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("session_id") val sessionID: SessionID,
    @SerialName("subscription") val subscription: SubscriptionKind,
    @SerialName("options") val options: ExternalOptions,
    @SerialName("capabilities") val capabilities: ExternalCapabilities,
    @SerialName("commands") val commands: List<ExternalCommand>? = null,
)

@Serializable
data class SessionParams(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("session_id") val sessionID: SessionID,
)

@Serializable
data class SessionPendingInputsUpdatedParams(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("session_id") val sessionID: SessionID,
    @SerialName("subscription") val subscription: SubscriptionKind,
    @SerialName("pending_inputs") val pendingInputs: SessionPendingInputs,
)

@Serializable
data class SessionResult(
    @SerialName("session") val session: Session,
)

@Serializable
data class SessionStartedParams(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("session_id") val sessionID: SessionID,
    @SerialName("subscription") val subscription: SubscriptionKind,
    @SerialName("session") val session: Session,
    @SerialName("last_saved_ordinal") val lastSavedOrdinal: @Serializable(with = ULongAsJsonNumberSerializer::class) Ordinal,
)

@Serializable
data class SessionStatusUpdatedParams(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("session_id") val sessionID: SessionID,
    @SerialName("subscription") val subscription: SubscriptionKind,
    @SerialName("info") val info: SessionRuntimeInfo,
)

@Serializable
data class SessionStoppedParams(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("session_id") val sessionID: SessionID,
    @SerialName("subscription") val subscription: SubscriptionKind,
    @SerialName("error") @EncodeDefault(EncodeDefault.Mode.NEVER) val error: String? = null,
)

@Serializable
data class SetAgentParams(
    @SerialName("definition") val definition: AgentConfig,
)

@Serializable
data class SetClientExecutorParams(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("executor_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val executorID: String? = null,
    @SerialName("description") @EncodeDefault(EncodeDefault.Mode.NEVER) val description: String? = null,
    @SerialName("mcp_server_ids") val mcpServerIDs: List<String>? = null,
)

@Serializable
data class SetConversationArchivedParams(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("archived") val archived: Boolean,
)

@Serializable
data class SetConversationTitleParams(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("title") val title: String,
)

@Serializable
data class SetDefaultModelParams(
    @SerialName("model") val model: String,
)

@Serializable
data class SetExecutorParams(
    @SerialName("executor") val executor: ExecutorConfig,
)

@Serializable
data class SetExecutorSettingsParams(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("executor_settings") val executorSettings: ExecutorSettings,
)

@Serializable
data class SetLocalDesktopParams(
    @SerialName("desktop") val desktop: DesktopConfig? = null,
)

@Serializable
data class SetProjectNameParams(
    @SerialName("executor_id") val executorID: String,
    @SerialName("directory") val directory: String,
    @SerialName("name") val name: String,
)

@Serializable
data class SetProviderParams(
    @SerialName("provider") val provider: ProviderConfig,
    @SerialName("default_model") @EncodeDefault(EncodeDefault.Mode.NEVER) val defaultModel: String? = null,
)

@Serializable
data class SetSessionAgentParams(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("session_id") val sessionID: SessionID,
    @SerialName("agent_name") val agentName: String,
    @SerialName("model") @EncodeDefault(EncodeDefault.Mode.NEVER) val model: ModelSelection? = null,
    @SerialName("initial_options") @EncodeDefault(EncodeDefault.Mode.NEVER) val initialOptions: List<ExternalOptionSelection>? = null,
    @SerialName("executor_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val executorID: String? = null,
    @SerialName("cwd") @EncodeDefault(EncodeDefault.Mode.NEVER) val cwd: String? = null,
)

@Serializable
data class SetSessionModelParams(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("session_id") val sessionID: SessionID,
    @SerialName("model") val model: ModelSelection,
)

@Serializable
data class SetSessionOptionParams(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("session_id") val sessionID: SessionID,
    @SerialName("kind") val kind: String,
    @SerialName("id") @EncodeDefault(EncodeDefault.Mode.NEVER) val id: String? = null,
    @SerialName("value") val value: String,
)

@Serializable
data class SetSkillDisabledParams(
    @SerialName("name") val name: String,
    @SerialName("disabled") val disabled: Boolean,
)

@Serializable
data class SetWorldParams(
    @SerialName("settings") val settings: WorldSettings,
    @SerialName("join") @EncodeDefault(EncodeDefault.Mode.NEVER) val join: WorldJoinParams? = null,
)

@Serializable
data class SetWorldResult(
    @SerialName("restarting") val restarting: Boolean,
    @SerialName("remote_access_url") @EncodeDefault(EncodeDefault.Mode.NEVER) val remoteAccessURL: String? = null,
)

@Serializable
data class SpawnSessionParams(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("source_session_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val sourceSessionID: SessionID? = null,
    @SerialName("initial_options") @EncodeDefault(EncodeDefault.Mode.NEVER) val initialOptions: List<ExternalOptionSelection>? = null,
    @SerialName("labels") @EncodeDefault(EncodeDefault.Mode.NEVER) val labels: Map<String, String>? = null,
    @SerialName("background") @EncodeDefault(EncodeDefault.Mode.NEVER) val background: Boolean? = null,
    @SerialName("executor_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val executorID: String? = null,
    @SerialName("cwd") @EncodeDefault(EncodeDefault.Mode.NEVER) val cwd: String? = null,
    @SerialName("notify_on_finish") @EncodeDefault(EncodeDefault.Mode.NEVER) val notifyOnFinish: Boolean? = null,
    @SerialName("task_name") val taskName: String,
    @SerialName("message") val message: String,
    @SerialName("fork_turns") @EncodeDefault(EncodeDefault.Mode.NEVER) val forkTurns: String? = null,
    @SerialName("agent_name") @EncodeDefault(EncodeDefault.Mode.NEVER) val agentName: String? = null,
    @SerialName("model") @EncodeDefault(EncodeDefault.Mode.NEVER) val model: String? = null,
    @SerialName("reasoning_effort") @EncodeDefault(EncodeDefault.Mode.NEVER) val reasoningEffort: String? = null,
)

@Serializable
data class SteerInputParams(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("item_id") val itemID: ItemID,
    @SerialName("turn_id") val turnID: TurnID,
)

@Serializable
data class StopSessionParams(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("source_session_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val sourceSessionID: SessionID? = null,
    @SerialName("session_id") val sessionID: SessionID,
)

@Serializable
data class StopSessionResult(
    @SerialName("turn_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val turnID: TurnID? = null,
)

@Serializable
data class StreamingItem(
    @SerialName("item_index") val itemIndex: Long,
    @SerialName("item") val item: Item? = null,
)

@Serializable
data class SubmitInputParams(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("input_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val inputID: InputID? = null,
    @SerialName("mode") @EncodeDefault(EncodeDefault.Mode.NEVER) val mode: SessionInputMode? = null,
    @SerialName("content") val content: List<Content?>? = null,
)

@Serializable
data class SubmitInputResult(
    @SerialName("item_id") val itemID: ItemID,
)

@Serializable
data class SubscribeConversationResult(
    @SerialName("title") val title: String,
    @SerialName("sessions") val sessions: List<SessionRuntimeInfo>? = null,
)

@Serializable
data class SubscribeSessionResult(
    @SerialName("restoring") @EncodeDefault(EncodeDefault.Mode.NEVER) val restoring: Boolean? = null,
    @SerialName("options") @EncodeDefault(EncodeDefault.Mode.NEVER) val options: ExternalOptions? = null,
    @SerialName("capabilities") @EncodeDefault(EncodeDefault.Mode.NEVER) val capabilities: ExternalCapabilities? = null,
    @SerialName("commands") @EncodeDefault(EncodeDefault.Mode.NEVER) val commands: List<ExternalCommand>? = null,
    @SerialName("history_source") val historySource: String,
    @SerialName("last_saved_ordinal") val lastSavedOrdinal: @Serializable(with = ULongAsJsonNumberSerializer::class) Ordinal,
    @SerialName("streaming_items") val streamingItems: List<StreamingItem>? = null,
    @SerialName("pending_inputs") val pendingInputs: SessionPendingInputs,
)

@Serializable
data class SubscriptionClosedParams(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("session_id") val sessionID: SessionID,
    @SerialName("subscription") val subscription: SubscriptionKind,
    @SerialName("reason") val reason: String,
)

@Serializable
@JvmInline
value class SubscriptionKind(val rawValue: String) {
    companion object {
        val Conversation = SubscriptionKind("conversation")
        val Session = SubscriptionKind("session")
    }
}

@Serializable
data class TerminalAttachParams(
    @SerialName("terminal_id") val terminalID: String,
    @SerialName("cursor") val cursor: @Serializable(with = ULongAsJsonNumberSerializer::class) ULong,
)

@Serializable
data class TerminalAttachResult(
    @SerialName("executor_id") val executorID: String,
    @SerialName("directory") val directory: String,
    @SerialName("rows") val rows: @Serializable(with = ULongAsJsonNumberSerializer::class) ULong,
    @SerialName("cols") val cols: @Serializable(with = ULongAsJsonNumberSerializer::class) ULong,
)

@Serializable
data class TerminalCaptureParams(
    @SerialName("terminal_id") val terminalID: String,
    @SerialName("lines") @EncodeDefault(EncodeDefault.Mode.NEVER) val lines: Long? = null,
)

@Serializable
data class TerminalCaptureResult(
    @SerialName("text") val text: String,
)

@Serializable
data class TerminalExitedParams(
    @SerialName("terminal_id") val terminalID: String,
    @SerialName("exit_code") val exitCode: Long,
    @SerialName("error") @EncodeDefault(EncodeDefault.Mode.NEVER) val error: String? = null,
)

@Serializable
data class TerminalInputParams(
    @SerialName("terminal_id") val terminalID: String,
    @SerialName("data") val data: @Serializable(with = Base64ByteArraySerializer::class) ByteArray? = null,
)

@Serializable
data class TerminalItem(
    @SerialName("terminal_id") val terminalID: String,
    @SerialName("executor_id") val executorID: String,
    @SerialName("directory") val directory: String,
    @SerialName("started_at") val startedAt: String,
    @SerialName("conversation_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val conversationID: ConversationID? = null,
)

@Serializable
data class TerminalListResult(
    @SerialName("terminals") val terminals: List<TerminalItem>? = null,
)

@Serializable
data class TerminalOpenParams(
    @SerialName("executor_id") val executorID: String,
    @SerialName("directory") val directory: String,
    @SerialName("rows") val rows: @Serializable(with = ULongAsJsonNumberSerializer::class) ULong,
    @SerialName("cols") val cols: @Serializable(with = ULongAsJsonNumberSerializer::class) ULong,
    @SerialName("environment") @EncodeDefault(EncodeDefault.Mode.NEVER) val environment: List<String>? = null,
    @SerialName("conversation_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val conversationID: ConversationID? = null,
)

@Serializable
data class TerminalOpenResult(
    @SerialName("terminal_id") val terminalID: String,
    @SerialName("executor_id") val executorID: String,
    @SerialName("directory") val directory: String,
)

@Serializable
data class TerminalOutputParams(
    @SerialName("terminal_id") val terminalID: String,
    @SerialName("data") val data: @Serializable(with = Base64ByteArraySerializer::class) ByteArray? = null,
    @SerialName("next_cursor") val nextCursor: @Serializable(with = ULongAsJsonNumberSerializer::class) ULong,
    @SerialName("truncated") val truncated: Boolean,
    @SerialName("has_more") val hasMore: Boolean,
)

@Serializable
data class TerminalParams(
    @SerialName("terminal_id") val terminalID: String,
)

@Serializable
data class TerminalResizeParams(
    @SerialName("terminal_id") val terminalID: String,
    @SerialName("rows") val rows: @Serializable(with = ULongAsJsonNumberSerializer::class) ULong,
    @SerialName("cols") val cols: @Serializable(with = ULongAsJsonNumberSerializer::class) ULong,
)

@Serializable
data class TerminalsClosedParams(
    @SerialName("reason") val reason: String,
)

@Serializable
data class TestSSHExecutorParams(
    @SerialName("ssh") val ssh: SSHExecutorConfig,
    @SerialName("workspace_directory") val workspaceDirectory: String,
)

@Serializable
data class TestSSHExecutorResult(
    @SerialName("resolved_directory") val resolvedDirectory: String,
)

@Serializable
data class TurnFinishedParams(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("session_id") val sessionID: SessionID,
    @SerialName("subscription") val subscription: SubscriptionKind,
    @SerialName("turn_id") val turnID: TurnID,
    @SerialName("status") @EncodeDefault(EncodeDefault.Mode.NEVER) val status: TurnStatus? = null,
    @SerialName("input_item_ids") val inputItemIDs: List<ItemID>? = null,
    @SerialName("final_model_call_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val finalModelCallID: ModelCallID? = null,
    @SerialName("error") @EncodeDefault(EncodeDefault.Mode.NEVER) val error: String? = null,
)

@Serializable
data class TurnStartedParams(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("session_id") val sessionID: SessionID,
    @SerialName("subscription") val subscription: SubscriptionKind,
    @SerialName("turn_id") val turnID: TurnID,
)

@Serializable
data class UpdateSessionParams(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("session_id") val sessionID: SessionID,
    @SerialName("task_name") @EncodeDefault(EncodeDefault.Mode.NEVER) val taskName: String? = null,
    @SerialName("labels") @EncodeDefault(EncodeDefault.Mode.NEVER) val labels: Map<String, String>? = null,
    @SerialName("background") @EncodeDefault(EncodeDefault.Mode.NEVER) val background: Boolean? = null,
)

@Serializable
data class UploadAttachmentChunkParams(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("executor_id") val executorID: String,
    @SerialName("upload_id") val uploadID: String,
    @SerialName("file_name") val fileName: String,
    @SerialName("mime_type") val mimeType: String,
    @SerialName("offset") val offset: Long,
    @SerialName("data") val data: @Serializable(with = Base64ByteArraySerializer::class) ByteArray? = null,
    @SerialName("final") val final: Boolean,
)

@Serializable
data class UploadAttachmentChunkResult(
    @SerialName("received_size") val receivedSize: Long,
    @SerialName("attachment") @EncodeDefault(EncodeDefault.Mode.NEVER) val attachment: FileRef? = null,
)

@Serializable
data class WaitSessionParams(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("source_session_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val sourceSessionID: SessionID? = null,
    @SerialName("wait_for") @EncodeDefault(EncodeDefault.Mode.NEVER) val waitFor: String? = null,
    @SerialName("timeout_seconds") @EncodeDefault(EncodeDefault.Mode.NEVER) val timeoutSeconds: Long? = null,
)

@Serializable
data class WithdrawInputParams(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("item_id") val itemID: ItemID,
    @SerialName("return_content") val returnContent: Boolean,
)

@Serializable
data class WithdrawInputResult(
    @SerialName("content") @EncodeDefault(EncodeDefault.Mode.NEVER) val content: List<Content?>? = null,
)

@Serializable
data class WorldDomainParams(
    @SerialName("domain") val domain: String,
)

@Serializable
data class WorldJoinParams(
    @SerialName("invite_code") val inviteCode: String,
)

@Serializable
data class WorldMessageParams(
    @SerialName("message_id") val messageID: String,
)

@Serializable
data class WorldMessageUpdatedClosedParams(
    @SerialName("reason") val reason: String,
)

@Serializable
data class WorldNodeParams(
    @SerialName("node_id") val nodeID: String,
)

@Serializable
data class WorldOwnerParams(
    @SerialName("owner") val owner: String,
)

@Serializable
data class WorldRunning(
    @SerialName("remote_access_enabled") @EncodeDefault(EncodeDefault.Mode.NEVER) val remoteAccessEnabled: Boolean? = null,
    @SerialName("node_enabled") val nodeEnabled: Boolean,
    @SerialName("server_enabled") val serverEnabled: Boolean,
)

@Serializable
data class WorldTokenParams(
    @SerialName("id") val id: String,
)

@Serializable
data class PendingInput(
    @SerialName("item_id") val itemID: ItemID,
    @SerialName("preview") val preview: String,
    @SerialName("image_count") val imageCount: Long,
    @SerialName("is_steer") val isSteer: Boolean,
)

@Serializable
@JvmInline
value class SessionInputMode(val rawValue: String) {
    companion object {
        val IdleOnly = SessionInputMode("idle_only")
        val Interrupt = SessionInputMode("interrupt")
        val Normal = SessionInputMode("normal")
        val Steer = SessionInputMode("steer")
    }
}

@Serializable
data class SessionPendingInputs(
    @SerialName("steer_turn_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val steerTurnID: TurnID? = null,
    @SerialName("inputs") val inputs: List<PendingInput>? = null,
)

@Serializable
@JvmInline
value class SessionState(val rawValue: String) {
    companion object {
        val Idle = SessionState("idle")
        val Running = SessionState("running")
        val Stopped = SessionState("stopped")
        val Stopping = SessionState("stopping")
    }
}

@Serializable
data class SkillInfo(
    @SerialName("name") val name: String,
    @SerialName("description") val description: String,
    @SerialName("path") val path: String,
    @SerialName("executor") val executor: String,
    @SerialName("disabled") @EncodeDefault(EncodeDefault.Mode.NEVER) val disabled: Boolean? = null,
)

@Serializable
@JvmInline
value class Direction(val rawValue: String) {
    companion object {
        val Asc = Direction("asc")
        val Desc = Direction("desc")
    }
}

@Serializable
data class Order(
    @SerialName("by") @EncodeDefault(EncodeDefault.Mode.NEVER) val by: OrderBy? = null,
    @SerialName("direction") @EncodeDefault(EncodeDefault.Mode.NEVER) val direction: Direction? = null,
)

@Serializable
@JvmInline
value class OrderBy(val rawValue: String) {
    companion object {
        val Key = OrderBy("key")
        val UpdatedAt = OrderBy("updated_at")
    }
}

typealias Ordinal = ULong

@Serializable
data class FileCopyResult(
    @SerialName("target_path") val targetPath: String,
    @SerialName("bytes") val bytes: Long,
    @SerialName("overwritten") val overwritten: Boolean,
)

@Serializable
data class ForwardRequest(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("to") val to: String,
    @SerialName("item_ids") @EncodeDefault(EncodeDefault.Mode.NEVER) val itemIDs: List<ItemID>? = null,
    @SerialName("note") @EncodeDefault(EncodeDefault.Mode.NEVER) val note: String? = null,
)

@Serializable
data class InspectNodeRequest(
    @SerialName("to") val to: String,
    @SerialName("agent_name") @EncodeDefault(EncodeDefault.Mode.NEVER) val agentName: String? = null,
    @SerialName("search") @EncodeDefault(EncodeDefault.Mode.NEVER) val search: String? = null,
    @SerialName("cwd") @EncodeDefault(EncodeDefault.Mode.NEVER) val cwd: String? = null,
    @SerialName("limit") @EncodeDefault(EncodeDefault.Mode.NEVER) val limit: Long? = null,
)

@Serializable
data class InspectNodeResult(
    @SerialName("agents") val agents: List<AgentInfo>? = null,
    @SerialName("models") val models: List<ModelDefinition?>? = null,
    @SerialName("agent_default_model") @EncodeDefault(EncodeDefault.Mode.NEVER) val agentDefaultModel: ModelRef? = null,
    @SerialName("default_cwd") val defaultCwd: String,
    @SerialName("conversations") val conversations: List<RemoteConversationSummary>? = null,
)

@Serializable
data class InterruptSessionRequest(
    @SerialName("thread_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val threadID: String? = null,
    @SerialName("to") @EncodeDefault(EncodeDefault.Mode.NEVER) val to: String? = null,
    @SerialName("conversation_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val conversationID: ConversationID? = null,
    @SerialName("session_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val sessionID: SessionID? = null,
    @SerialName("source_conversation_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val sourceConversationID: ConversationID? = null,
)

@Serializable
data class InterruptSessionResult(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("session_id") val sessionID: SessionID,
    @SerialName("turn_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val turnID: TurnID? = null,
    @SerialName("status") val status: String,
)

@Serializable
data class ListMessagesParams(
    @SerialName("direction") @EncodeDefault(EncodeDefault.Mode.NEVER) val direction: String? = null,
    @SerialName("peer_addr") @EncodeDefault(EncodeDefault.Mode.NEVER) val peerAddresses: List<String>? = null,
    @SerialName("kind") @EncodeDefault(EncodeDefault.Mode.NEVER) val kind: String? = null,
    @SerialName("status") @EncodeDefault(EncodeDefault.Mode.NEVER) val status: String? = null,
    @SerialName("conversation_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val conversationID: String? = null,
    @SerialName("thread_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val threadID: String? = null,
    @SerialName("limit") @EncodeDefault(EncodeDefault.Mode.NEVER) val limit: Long? = null,
    @SerialName("cursor_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val cursorID: String? = null,
)

@Serializable
data class ListPeersResult(
    @SerialName("recent") val recent: List<RecentContact>? = null,
    @SerialName("peers") val peers: List<WorldPeer>? = null,
)

@Serializable
data class ListThreadsParams(
    @SerialName("conversation_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val conversationID: String? = null,
    @SerialName("limit") @EncodeDefault(EncodeDefault.Mode.NEVER) val limit: Long? = null,
    @SerialName("cursor_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val cursorID: String? = null,
    @SerialName("cursor_updated_at") @EncodeDefault(EncodeDefault.Mode.NEVER) val cursorUpdatedAt: Long? = null,
)

@Serializable
data class MessagePage(
    @SerialName("items") val items: List<WorldMessage>? = null,
    @SerialName("next_cursor") @EncodeDefault(EncodeDefault.Mode.NEVER) val nextCursor: RecordCursorString? = null,
)

@Serializable
data class MessageRunOptions(
    @SerialName("conversation_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val conversationID: String? = null,
    @SerialName("session_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val sessionID: String? = null,
    @SerialName("mode") @EncodeDefault(EncodeDefault.Mode.NEVER) val mode: String? = null,
    @SerialName("model") @EncodeDefault(EncodeDefault.Mode.NEVER) val model: String? = null,
    @SerialName("reasoning_effort") @EncodeDefault(EncodeDefault.Mode.NEVER) val reasoningEffort: String? = null,
    @SerialName("cwd") @EncodeDefault(EncodeDefault.Mode.NEVER) val cwd: String? = null,
    @SerialName("initial_options") @EncodeDefault(EncodeDefault.Mode.NEVER) val initialOptions: List<ExternalOptionSelection>? = null,
)

@Serializable
data class NodeNotification(
    @SerialName("event") val event: String,
    @SerialName("data") val data: JsonElement,
)

@Serializable
data class NodeStatus(
    @SerialName("revoked") val revoked: Boolean,
    @SerialName("enabled") val enabled: Boolean,
    @SerialName("admin_enabled") val adminEnabled: Boolean,
    @SerialName("node_addr") val nodeAddr: String,
    @SerialName("server_url") val serverURL: String,
    @SerialName("connected") val connected: Boolean,
    @SerialName("pending_outbox_count") val pendingOutboxCount: Long,
    @SerialName("remote_access_local_only") @EncodeDefault(EncodeDefault.Mode.NEVER) val remoteAccessLocalOnly: Boolean? = null,
    @SerialName("remote_access_relays") @EncodeDefault(EncodeDefault.Mode.NEVER) val remoteAccessRelays: List<RelayStatus>? = null,
    @SerialName("remote_access_url") @EncodeDefault(EncodeDefault.Mode.NEVER) val remoteAccessURL: String? = null,
    @SerialName("relay_attachments") @EncodeDefault(EncodeDefault.Mode.NEVER) val relayAttachments: List<RelayStatus>? = null,
)

@Serializable
data class ReadConversationRequest(
    @SerialName("thread_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val threadID: String? = null,
    @SerialName("to") @EncodeDefault(EncodeDefault.Mode.NEVER) val to: String? = null,
    @SerialName("conversation_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val conversationID: ConversationID? = null,
    @SerialName("session_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val sessionID: SessionID? = null,
    @SerialName("source_conversation_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val sourceConversationID: ConversationID? = null,
    @SerialName("cursor") @EncodeDefault(EncodeDefault.Mode.NEVER) val cursor: @Serializable(with = ULongAsJsonNumberSerializer::class) ULong? = null,
    @SerialName("limit") @EncodeDefault(EncodeDefault.Mode.NEVER) val limit: Long? = null,
)

@Serializable
data class ReadConversationResult(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("session_id") val sessionID: SessionID,
    @SerialName("title") val title: String,
    @SerialName("cwd") val cwd: String,
    @SerialName("sessions") val sessions: List<RemoteSessionSummary>? = null,
    @SerialName("items") val items: List<LoggedItem>? = null,
    @SerialName("next_cursor") val nextCursor: @Serializable(with = ULongAsJsonNumberSerializer::class) ULong,
)

@Serializable
data class RecentContact(
    @SerialName("address") val address: String,
    @SerialName("thread_id") val threadID: String,
)

@Serializable
data class RelayStatus(
    @SerialName("url") val url: String,
    @SerialName("implicit") val implicit: Boolean,
    @SerialName("connected") val connected: Boolean,
)

@Serializable
data class RemoteConversationSummary(
    @SerialName("conversation_id") val conversationID: ConversationID,
    @SerialName("root_session_id") val rootSessionID: SessionID,
    @SerialName("title") val title: String,
    @SerialName("cwd") val cwd: String,
    @SerialName("updated_at") val updatedAt: Long,
    @SerialName("running") val running: Boolean,
)

@Serializable
data class RemoteSessionSummary(
    @SerialName("session_id") val sessionID: SessionID,
    @SerialName("parent_session_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val parentSessionID: SessionID? = null,
    @SerialName("task_name") @EncodeDefault(EncodeDefault.Mode.NEVER) val taskName: String? = null,
    @SerialName("agent_name") val agentName: String,
    @SerialName("model") @EncodeDefault(EncodeDefault.Mode.NEVER) val model: ModelSelection? = null,
    @SerialName("running") val running: Boolean,
)

@Serializable
data class SendMessageRequest(
    @SerialName("to") val to: String,
    @SerialName("message") val message: String,
    @SerialName("subject") @EncodeDefault(EncodeDefault.Mode.NEVER) val subject: String? = null,
    @SerialName("thread_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val threadID: String? = null,
    @SerialName("source_conversation_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val sourceConversationID: String? = null,
    @SerialName("source_session_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val sourceSessionID: String? = null,
    @SerialName("run_options") @EncodeDefault(EncodeDefault.Mode.NEVER) val runOptions: MessageRunOptions? = null,
    @SerialName("wait") @EncodeDefault(EncodeDefault.Mode.NEVER) val wait: Boolean? = null,
)

@Serializable
data class ThreadBinding(
    @SerialName("peer_domain") val peerDomain: String,
    @SerialName("target") val target: String,
    @SerialName("thread_id") val threadID: String,
    @SerialName("conversation_id") val conversationID: String,
    @SerialName("peer_addr") val peerAddr: String,
    @SerialName("direction") val direction: String,
    @SerialName("target_session_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val targetSessionID: String? = null,
    @SerialName("requires_control") @EncodeDefault(EncodeDefault.Mode.NEVER) val requiresControl: Boolean? = null,
    @SerialName("remaining_hops") val remainingHops: Long,
    @SerialName("created_at") val createdAt: Long,
)

@Serializable
data class ThreadPage(
    @SerialName("items") val items: List<ThreadBinding>? = null,
    @SerialName("next_cursor") @EncodeDefault(EncodeDefault.Mode.NEVER) val nextCursor: RecordCursorString? = null,
)

@Serializable
data class WorldMessage(
    @SerialName("message_id") val messageID: String,
    @SerialName("thread_id") val threadID: String,
    @SerialName("direction") val direction: WorldMessageDirection,
    @SerialName("peer_addr") val peerAddr: String,
    @SerialName("target") @EncodeDefault(EncodeDefault.Mode.NEVER) val target: String? = null,
    @SerialName("kind") val kind: String,
    @SerialName("conversation_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val conversationID: String? = null,
    @SerialName("source_session_id") @EncodeDefault(EncodeDefault.Mode.NEVER) val sourceSessionID: String? = null,
    @SerialName("run_options") @EncodeDefault(EncodeDefault.Mode.NEVER) val runOptions: MessageRunOptions? = null,
    @SerialName("subject") @EncodeDefault(EncodeDefault.Mode.NEVER) val subject: String? = null,
    @SerialName("body") val body: String,
    @SerialName("in_reply_to") @EncodeDefault(EncodeDefault.Mode.NEVER) val inReplyTo: String? = null,
    @SerialName("hop_limit") val hopLimit: Long,
    @SerialName("status") val status: WorldMessageStatus,
    @SerialName("reply_body") @EncodeDefault(EncodeDefault.Mode.NEVER) val replyBody: String? = null,
    @SerialName("error_code") @EncodeDefault(EncodeDefault.Mode.NEVER) val errorCode: String? = null,
    @SerialName("error_text") @EncodeDefault(EncodeDefault.Mode.NEVER) val errorText: String? = null,
    @SerialName("notify_conversation") val notifyConversation: Boolean,
    @SerialName("received_sequence") @EncodeDefault(EncodeDefault.Mode.NEVER) val receivedSequence: @Serializable(with = ULongAsJsonNumberSerializer::class) ULong? = null,
    @SerialName("created_at") val createdAt: Long,
    @SerialName("updated_at") val updatedAt: Long,
)

@Serializable
@JvmInline
value class WorldMessageDirection(val rawValue: String) {
    companion object {
        val Inbound = WorldMessageDirection("inbound")
        val Outbound = WorldMessageDirection("outbound")
    }
}

@Serializable
@JvmInline
value class WorldMessageStatus(val rawValue: String) {
    companion object {
        val Accepted = WorldMessageStatus("accepted")
        val Cancelled = WorldMessageStatus("cancelled")
        val Completed = WorldMessageStatus("completed")
        val Failed = WorldMessageStatus("failed")
        val PendingOffline = WorldMessageStatus("pending_offline")
        val RemoteRunning = WorldMessageStatus("remote_running")
        val Replied = WorldMessageStatus("replied")
        val Running = WorldMessageStatus("running")
        val Sending = WorldMessageStatus("sending")
        val Unknown = WorldMessageStatus("unknown")
    }
}

@Serializable
data class WorldPeer(
    @SerialName("address") val address: String,
    @SerialName("node_name") val nodeName: String,
    @SerialName("online") val online: Boolean,
    @SerialName("can_control") val canControl: Boolean,
    @SerialName("description") @EncodeDefault(EncodeDefault.Mode.NEVER) val description: String? = null,
    @SerialName("targets") val targets: List<AdvertisedTarget>? = null,
)

@Serializable
data class ACLMatrix(
    @SerialName("nodes") val nodes: List<ACLMatrixNode>? = null,
    @SerialName("cells") val cells: List<List<ACLMatrixCell>?>? = null,
)

@Serializable
data class ACLMatrixCell(
    @SerialName("allowed") val allowed: Boolean,
    @SerialName("rule_index") val ruleIndex: Long,
)

@Serializable
data class ACLMatrixNode(
    @SerialName("name") val name: String,
    @SerialName("owner") val owner: String,
    @SerialName("tags") val tags: List<String>? = null,
)

@Serializable
data class ACLRule(
    @SerialName("priority") val priority: Long,
    @SerialName("from") val from: List<String>? = null,
    @SerialName("to") val to: List<String>? = null,
    @SerialName("action") val action: String,
    @SerialName("capabilities") @EncodeDefault(EncodeDefault.Mode.NEVER) val capabilities: List<String>? = null,
)

@Serializable
data class AddDomainRequest(
    @SerialName("card") val card: String,
)

@Serializable
data class AdminNode(
    @SerialName("node_id") val nodeID: String,
    @SerialName("node_name") val nodeName: String,
    @SerialName("owner") val owner: String,
    @SerialName("tags") val tags: List<String>? = null,
    @SerialName("sign_public") val signPublic: @Serializable(with = Base64ByteArraySerializer::class) ByteArray? = null,
    @SerialName("box_public") val boxPublic: @Serializable(with = Base64ByteArraySerializer::class) ByteArray? = null,
    @SerialName("revoked_at") val revokedAt: Long,
    @SerialName("created_at") val createdAt: Long,
    @SerialName("domain") val domain: String,
    @SerialName("online") val online: Boolean,
    @SerialName("targets") val targets: List<AdvertisedTarget>? = null,
)

@Serializable
data class AdvertisedTarget(
    @SerialName("name") val name: String,
    @SerialName("description") @EncodeDefault(EncodeDefault.Mode.NEVER) val description: String? = null,
    @SerialName("visibility") val visibility: String,
)

@Serializable
data class CreateJoinTokenRequest(
    @SerialName("owner") val owner: String,
    @SerialName("tags") val tags: List<String>? = null,
    @SerialName("reusable") val reusable: Boolean,
    @SerialName("expires_at") val expiresAt: Long,
)

@Serializable
data class CreateJoinTokenResponse(
    @SerialName("id") val id: String,
    @SerialName("owner") val owner: String,
    @SerialName("tags") val tags: List<String>? = null,
    @SerialName("reusable") val reusable: Boolean,
    @SerialName("used_count") val usedCount: Long,
    @SerialName("expires_at") val expiresAt: Long,
    @SerialName("revoked_at") val revokedAt: Long,
    @SerialName("created_at") val createdAt: Long,
    @SerialName("token") val token: String,
)

@Serializable
data class GetACLMatrixRequest(
    @SerialName("rules") @EncodeDefault(EncodeDefault.Mode.NEVER) val rules: List<ACLRule>? = null,
)

@Serializable
data class JoinTokenInfo(
    @SerialName("id") val id: String,
    @SerialName("owner") val owner: String,
    @SerialName("tags") val tags: List<String>? = null,
    @SerialName("reusable") val reusable: Boolean,
    @SerialName("used_count") val usedCount: Long,
    @SerialName("expires_at") val expiresAt: Long,
    @SerialName("revoked_at") val revokedAt: Long,
    @SerialName("created_at") val createdAt: Long,
)

@Serializable
data class ListDomainsResult(
    @SerialName("domain") val domain: String,
    @SerialName("domains") val domains: List<PeerDomain>? = null,
    @SerialName("self_card") val selfCard: String,
)

@Serializable
data class ListUsersResult(
    @SerialName("users") val users: List<WorldUser>? = null,
)

@Serializable
data class PeerDomain(
    @SerialName("status") @EncodeDefault(EncodeDefault.Mode.NEVER) val status: String? = null,
    @SerialName("domain") val domain: String,
    @SerialName("public_key") val publicKey: @Serializable(with = Base64ByteArraySerializer::class) ByteArray? = null,
    @SerialName("entries") val entries: PeerEntries,
    @SerialName("added_at") @EncodeDefault(EncodeDefault.Mode.NEVER) val addedAt: Long? = null,
)

@Serializable
data class PeerEntries(
    @SerialName("direct_urls") val directURLs: List<String>? = null,
    @SerialName("relays") val relays: List<String>? = null,
)

@Serializable
data class WorldUser(
    @SerialName("owner") val owner: String,
    @SerialName("node_count") val nodeCount: Long,
    @SerialName("online_count") val onlineCount: Long,
    @SerialName("token_count") val tokenCount: Long,
    @SerialName("rule_count") val ruleCount: Long,
)

