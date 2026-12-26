package cat.vaala.openvaala

import android.util.Base64
import cat.vaala.openvaala.client.RuntimeTransport
import cat.vaala.openvaala.client.RuntimeTransportException
import cat.vaala.openvaala.protocol.Address
import cat.vaala.openvaala.protocol.AgentInfo
import cat.vaala.openvaala.protocol.AgentItemDelta
import cat.vaala.openvaala.protocol.AgentOptionsRequest
import cat.vaala.openvaala.protocol.AgentRelation
import cat.vaala.openvaala.protocol.AgentSender
import cat.vaala.openvaala.protocol.AgentType
import cat.vaala.openvaala.protocol.CompactContextResult
import cat.vaala.openvaala.protocol.ConnectionState
import cat.vaala.openvaala.protocol.Content
import cat.vaala.openvaala.protocol.ContextUsage
import cat.vaala.openvaala.protocol.ContextUsageSource
import cat.vaala.openvaala.protocol.Conversation
import cat.vaala.openvaala.protocol.ConversationListEntry
import cat.vaala.openvaala.protocol.ConversationResult
import cat.vaala.openvaala.protocol.CreateConversationParams
import cat.vaala.openvaala.protocol.EmptyResult
import cat.vaala.openvaala.protocol.ExecutorDetails
import cat.vaala.openvaala.protocol.PathStyle
import cat.vaala.openvaala.protocol.ExecutorKind
import cat.vaala.openvaala.protocol.ExecutorSettings
import cat.vaala.openvaala.protocol.ExternalCapabilities
import cat.vaala.openvaala.protocol.ExternalOptionChoice
import cat.vaala.openvaala.protocol.ExternalOptionGroup
import cat.vaala.openvaala.protocol.ExternalOptions
import cat.vaala.openvaala.protocol.ExternalSessionInfo
import cat.vaala.openvaala.protocol.ExternalSessionPreview
import cat.vaala.openvaala.protocol.ExternalSessionsResult
import cat.vaala.openvaala.protocol.FileLocation
import cat.vaala.openvaala.protocol.FileRef
import cat.vaala.openvaala.protocol.ForkConversationParams
import cat.vaala.openvaala.protocol.GetTurnsParams
import cat.vaala.openvaala.protocol.GetTurnsResult
import cat.vaala.openvaala.protocol.HarnessToolProfile
import cat.vaala.openvaala.protocol.IdentityKind
import cat.vaala.openvaala.protocol.ImageContent
import cat.vaala.openvaala.protocol.ImportSessionRequest
import cat.vaala.openvaala.protocol.InitializeResult
import cat.vaala.openvaala.protocol.InterruptTurnResult
import cat.vaala.openvaala.protocol.Item
import cat.vaala.openvaala.protocol.ItemEventParams
import cat.vaala.openvaala.protocol.ItemsSavedParams
import cat.vaala.openvaala.protocol.LastRequestUsage
import cat.vaala.openvaala.protocol.ListAgentsResult
import cat.vaala.openvaala.protocol.ListConversationsParams
import cat.vaala.openvaala.protocol.ListConversationsResult
import cat.vaala.openvaala.protocol.ListDirectoriesParams
import cat.vaala.openvaala.protocol.ListExecutorsResult
import cat.vaala.openvaala.protocol.ListItemsParams
import cat.vaala.openvaala.protocol.ListItemsResult
import cat.vaala.openvaala.protocol.ListMCPServersResult
import cat.vaala.openvaala.protocol.ListModelsParams
import cat.vaala.openvaala.protocol.ListProjectsResult
import cat.vaala.openvaala.protocol.LoggedItem
import cat.vaala.openvaala.protocol.MCPServerInfo
import cat.vaala.openvaala.protocol.Message
import cat.vaala.openvaala.protocol.ModelCapabilities
import cat.vaala.openvaala.protocol.ModelDefinition
import cat.vaala.openvaala.protocol.ModelList
import cat.vaala.openvaala.protocol.ModelRef
import cat.vaala.openvaala.protocol.Project
import cat.vaala.openvaala.protocol.Reasoning
import cat.vaala.openvaala.protocol.ReasoningStatus
import cat.vaala.openvaala.protocol.RecordCursorConversationID
import cat.vaala.openvaala.protocol.ReferenceContent
import cat.vaala.openvaala.protocol.ReferenceSource
import cat.vaala.openvaala.protocol.ResolveDirectoryParams
import cat.vaala.openvaala.protocol.ResolveDirectoryResult
import cat.vaala.openvaala.protocol.RunningConversations
import cat.vaala.openvaala.protocol.RuntimeJson
import cat.vaala.openvaala.protocol.RuntimeMethods
import cat.vaala.openvaala.protocol.ServerInfo
import cat.vaala.openvaala.protocol.ServerNotification
import cat.vaala.openvaala.protocol.Session
import cat.vaala.openvaala.protocol.SessionContextUsage
import cat.vaala.openvaala.protocol.SessionExternalStateUpdatedParams
import cat.vaala.openvaala.protocol.SessionParams
import cat.vaala.openvaala.protocol.SessionPendingInputs
import cat.vaala.openvaala.protocol.SessionPendingInputsUpdatedParams
import cat.vaala.openvaala.protocol.SessionResult
import cat.vaala.openvaala.protocol.SessionRuntimeInfo
import cat.vaala.openvaala.protocol.SessionState
import cat.vaala.openvaala.protocol.SetExecutorSettingsParams
import cat.vaala.openvaala.protocol.SetSessionModelParams
import cat.vaala.openvaala.protocol.SetSessionOptionParams
import cat.vaala.openvaala.protocol.SkillInfo
import cat.vaala.openvaala.protocol.SubagentNotification
import cat.vaala.openvaala.protocol.SubmitInputParams
import cat.vaala.openvaala.protocol.SubmitInputResult
import cat.vaala.openvaala.protocol.SubscribeConversationResult
import cat.vaala.openvaala.protocol.SubscribeSessionResult
import cat.vaala.openvaala.protocol.SubscriptionKind
import cat.vaala.openvaala.protocol.TerminalListResult
import cat.vaala.openvaala.protocol.TextContent
import cat.vaala.openvaala.protocol.TokenUsage
import cat.vaala.openvaala.protocol.ToolCall
import cat.vaala.openvaala.protocol.ToolCallStatus
import cat.vaala.openvaala.protocol.ToolError
import cat.vaala.openvaala.protocol.ToolResult
import cat.vaala.openvaala.protocol.Turn
import cat.vaala.openvaala.protocol.TurnStatus
import cat.vaala.openvaala.protocol.UploadAttachmentChunkParams
import cat.vaala.openvaala.protocol.UploadAttachmentChunkResult
import cat.vaala.openvaala.protocol.WithdrawInputParams
import cat.vaala.openvaala.protocol.WithdrawInputResult
import cat.vaala.openvaala.protocol.WorkspaceDirectories
import cat.vaala.openvaala.protocol.TerminalOpenResult
import cat.vaala.openvaala.protocol.TerminalAttachResult
import cat.vaala.openvaala.protocol.TerminalOpenParams
import cat.vaala.openvaala.protocol.TerminalOutputParams
import java.io.IOException
import java.util.concurrent.CopyOnWriteArrayList
import kotlinx.coroutines.channels.Channel
import kotlinx.serialization.KSerializer
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.JsonUnquotedLiteral
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive

class FixtureSettingsFailure(val code: Int, message: String) : Exception(message)

data class RecordedRpcCall(
    val method: String,
    val params: JsonElement?,
)

// FixtureRuntime 实现 RuntimeTransport，为仪器测试和截图提供真实的 v6 JSON-RPC 服务端剧本。
class FixtureRuntime(
    @Volatile var serverId: String = "fixture-server",
    val acceptedToken: String = "fixture",
    val hostLabel: String = "west.example.com",
    var rejectList: Boolean = false,
    var failExternalOptions: Boolean = false,
    var dropFirstSubmitReply: Boolean = false,
    var beforeSubmitReply: (suspend () -> Unit)? = null,
    var conversations: MutableList<ConversationListEntry> = defaultConversations(),
    var archivedConversations: MutableList<ConversationListEntry> = defaultArchivedConversations(),
    var projects: MutableList<Project> = defaultProjects(),
    var runningIds: List<String> = emptyList(),
    var initialItems: MutableList<LoggedItem> = defaultConversationItems(),
    var earlierItems: List<LoggedItem> = defaultEarlierItems(),
    var turns: MutableMap<String, Turn> = defaultTurns(),
    var sessions: MutableList<SessionRuntimeInfo> = defaultSessions(),
    var onSubscribeSession: (suspend (FixtureRuntime) -> Unit)? = null,
    @Volatile var pendingInputs: SessionPendingInputs = SessionPendingInputs(),
    val skills: List<SkillInfo> = emptyList(),
    val failFirstUploadNamed: String? = null,
    val sessionExternalOptions: MutableMap<String, ExternalOptions> = mutableMapOf(),
    val rejectsTargetIdentity: Boolean = false,
    val settingsRpc: (suspend (String, JsonElement?) -> JsonElement?)? = null,
) : RuntimeTransport {
    @Volatile
    var terminalListReply: (suspend (respond: (TerminalListResult) -> Unit) -> Unit)? = null
    val calls = CopyOnWriteArrayList<RecordedRpcCall>()
    private val sideConversations = mutableMapOf<String, Conversation>()
    private val sideItems = mutableMapOf<String, MutableList<LoggedItem>>()
    var sideReplies: Map<String, String> = emptyMap()
    var terminalReplay: List<TerminalOutputParams> = emptyList()
    @Volatile
    var acceptConnections = true
    @Volatile
    var openCount: Int = 0
        private set

    private var inbound = Channel<String>(Channel.UNLIMITED)
    @Volatile
    private var opened = false
    private var failedSubmitOnce = false
    private var failedUploadOnce = false
    private var activeToken: String = acceptedToken

    fun setTokenForSession(token: String) {
        activeToken = token
    }

    override suspend fun open() {
        openCount += 1
        if (!acceptConnections) throw IOException("测试传输断开")
        if (rejectsTargetIdentity) throw RuntimeTransportException.UntrustedTarget()
        if (activeToken == "offline") throw IOException("离线测试错误")
        if (activeToken != acceptedToken) throw RuntimeTransportException.Unauthorized()
        inbound = Channel(Channel.UNLIMITED)
        opened = true
    }

    override suspend fun close() {
        opened = false
        inbound.close()
    }

    override suspend fun receiveText(): String {
        if (!opened) throw IOException("传输已关闭")
        return try {
            inbound.receive()
        } catch (_: Throwable) {
            throw IOException("传输已关闭")
        }
    }

    override suspend fun sendText(json: String) {
        val obj = RuntimeJson.parseToJsonElement(json).jsonObject
        val id = (obj["id"] as? JsonPrimitive)?.content?.toULongOrNull()
        val method = (obj["method"] as? JsonPrimitive)?.content ?: return
        val params = obj["params"]
        calls.add(RecordedRpcCall(method = method, params = params))
        if (id != null) handleRpc(id, method, params)
    }

    suspend fun pushNotification(notification: ServerNotification) {
        if (!opened) return
        val encoded = RuntimeJson.encodeToString(ServerNotification.Serializer, notification)
        inbound.trySend(encoded)
    }

    // 推送根会话最新的待发队列。
    suspend fun pushPendingInputs(inputs: SessionPendingInputs) {
        // 1. 保存快照并发送订阅通知。
        pendingInputs = inputs
        pushNotification(
            ServerNotification.SessionPendingInputsUpdated(
                SessionPendingInputsUpdatedParams("conv-1", "root", SubscriptionKind.Session, inputs),
            ),
        )
    }

    private suspend fun handleRpc(id: ULong, method: String, params: JsonElement?) {
        try {
            settingsRpc?.invoke(method, params)?.let { result ->
                reply(id, JsonElement.serializer(), result)
                return
            }
        } catch (error: FixtureSettingsFailure) {
            replyError(id, error.code, error.message.orEmpty())
            return
        }
        when (method) {
            "server/ping" -> reply(id, EmptyResult.serializer(), EmptyResult)
            "initialize" -> reply(
                id,
                InitializeResult.serializer(),
                InitializeResult(
                    serverInfo = ServerInfo(name = hostLabel),
                    protocolVersion = "6",
                    serverID = serverId,
                ),
            )
            "conversation/list" -> {
                if (rejectList) {
                    replyError(id, -32000, "列表暂时不可用")
                    return
                }
                val req = params?.let { RuntimeJson.decodeFromJsonElement(ListConversationsParams.serializer(), it) }
                val sourcePool = if (req?.archived == true) archivedConversations else conversations
                val term = req?.searchTerm?.trim().orEmpty()
                val filtered = sourcePool.filter { entry ->
                    val matchesTerm = term.isEmpty() || (entry.conversation.title ?: "").contains(term, ignoreCase = true)
                    val matchesSource = when (req?.source) {
                        "world" -> entry.conversation.source?.rawValue == "world"
                        "local" -> entry.conversation.source?.rawValue != "world"
                        else -> true
                    }
                    matchesTerm && matchesSource
                }
                reply(
                    id,
                    ListConversationsResult.serializer(),
                    ListConversationsResult(conversations = filtered, nextCursor = null),
                )
            }
            "project/list" -> reply(
                id,
                ListProjectsResult.serializer(),
                ListProjectsResult(projects = projects.toList()),
            )
            "conversation/running/subscribe" -> reply(
                id,
                RunningConversations.serializer(),
                RunningConversations(conversationIDs = runningIds),
            )
            "terminal/subscribe" -> {
                val respond: (TerminalListResult) -> Unit = { reply(id, TerminalListResult.serializer(), it) }
                val script = terminalListReply
                if (script == null) respond(TerminalListResult()) else script(respond)
            }
            "terminal/open" -> {
                val open = RuntimeJson.decodeFromJsonElement(TerminalOpenParams.serializer(), checkNotNull(params))
                reply(id, TerminalOpenResult.serializer(), TerminalOpenResult("pty-1", open.executorID, open.directory))
                terminalReplay.forEach { pushNotification(ServerNotification.TerminalOutput(it)) }
            }
            "terminal/attach" -> {
                reply(id, TerminalAttachResult.serializer(), TerminalAttachResult("local", "/repo", 24uL, 80uL))
                terminalReplay.forEach { pushNotification(ServerNotification.TerminalOutput(it)) }
            }
            "terminal/reset" -> {
                reply(id, EmptyResult.serializer(), EmptyResult)
                pushNotification(ServerNotification.TerminalOutput(TerminalOutputParams(
                    (params as JsonObject).getValue("terminal_id").jsonPrimitive.content,
                    "\u001b[3J\u001b[2J\u001b[H".encodeToByteArray(), 1001uL, false, false,
                )))
            }
            "terminal/close", "terminal/unsubscribe",
            "conversation/running/unsubscribe",
            "conversation/unsubscribe",
            "session/unsubscribe",
            "session/reload",
            "conversation/setTitle",
            "conversation/delete",
            "project/setName",
            "project/delete",
            "conversation/steerInput",
            "conversation/interruptTurnWithInput",
            -> reply(id, EmptyResult.serializer(), EmptyResult)
            "conversation/interruptTurn" -> reply(id, InterruptTurnResult.serializer(), InterruptTurnResult(sessions.firstOrNull()?.activeTurnID))
            "conversation/setArchived" -> {
                val conv = conversations.firstOrNull()?.conversation ?: defaultConversation()
                reply(id, ConversationResult.serializer(), ConversationResult(conversation = conv))
            }
            "conversation/open", "conversation/read" -> {
                val convId = (params as? JsonObject)?.get("conversation_id")?.jsonPrimitive?.content
                val found = sideConversations[convId] ?: (conversations + archivedConversations).firstOrNull { it.conversation.id == convId }?.conversation
                    ?: defaultConversation(convId ?: "conv-1")
                reply(id, ConversationResult.serializer(), ConversationResult(conversation = found))
            }
            "conversation/subscribe" -> {
                val convId = (params as? JsonObject)?.get("conversation_id")?.jsonPrimitive?.content ?: "conv-1"
                val found = sideConversations[convId] ?: (conversations + archivedConversations).firstOrNull { it.conversation.id == convId }?.conversation
                reply(
                    id,
                    SubscribeConversationResult.serializer(),
                    SubscribeConversationResult(
                        title = found?.title ?: "发布检查",
                        sessions = sideConversations[convId]?.let { side -> listOf(sessions.first().let { it.copy(session = it.session.copy(id = side.rootSessionID)) }) } ?: sessions.toList(),
                    ),
                )
            }
            "session/subscribe" -> {
                val sessionId = (params as? JsonObject)?.get("session_id")?.jsonPrimitive?.content
                val options = sessionExternalOptions[sessionId]
                val session = sessions.firstOrNull { it.session.id == sessionId }?.session
                val convId = (params as? JsonObject)?.get("conversation_id")?.jsonPrimitive?.content
                val tail = (sideItems[convId] ?: initialItems).maxOfOrNull { it.ordinal } ?: 0uL
                reply(
                    id,
                    SubscribeSessionResult.serializer(),
                    SubscribeSessionResult(
                        historySource = session?.external?.let {
                            "external:${session.agentName}:${it.executorID.orEmpty()}:${it.sessionID.orEmpty()}"
                        } ?: "native:$sessionId",
                        lastSavedOrdinal = tail,
                        pendingInputs = pendingInputs,
                        options = options,
                        capabilities = options?.let { ExternalCapabilities(false, true) },
                    ),
                )
                onSubscribeSession?.invoke(this)
            }
            "session/items/list" -> {
                val req = params?.let { RuntimeJson.decodeFromJsonElement(ListItemsParams.serializer(), it) }
                val initialItems = sideItems[req?.conversationID] ?: initialItems
                val earlierItems = if (req?.conversationID in sideItems) emptyList() else earlierItems
                if (req?.order?.rawValue == "asc") {
                    val after = req.cursor ?: 0uL
                    val newer = initialItems.filter { it.ordinal > after }.sortedBy { it.ordinal }
                    reply(id, ListItemsResult.serializer(), ListItemsResult(items = newer, nextCursor = null))
                } else if (req?.cursor != null) {
                    reply(id, ListItemsResult.serializer(), ListItemsResult(items = earlierItems.sortedByDescending { it.ordinal }, nextCursor = null))
                } else {
                    val hasEarlier = earlierItems.isNotEmpty()
                    val lowest = initialItems.minOfOrNull { it.ordinal }
                    reply(
                        id,
                        ListItemsResult.serializer(),
                        ListItemsResult(
                            items = initialItems.sortedByDescending { it.ordinal },
                            nextCursor = if (hasEarlier) lowest else null,
                        ),
                    )
                }
            }
            "session/turns/get" -> {
                val req = params?.let { RuntimeJson.decodeFromJsonElement(GetTurnsParams.serializer(), it) }
                val matched = (req?.turnIDs ?: emptyList()).mapNotNull { turns[it] }
                reply(id, GetTurnsResult.serializer(), GetTurnsResult(turns = matched))
            }
            "session/setModel" -> {
                val req = RuntimeJson.decodeFromJsonElement(SetSessionModelParams.serializer(), requireNotNull(params))
                val index = sessions.indexOfFirst { it.session.id == req.sessionID }
                val info = sessions[index]
                val updated = info.session.copy(model = req.model)
                sessions[index] = info.copy(session = updated)
                reply(id, SessionResult.serializer(), SessionResult(updated))
            }
            "session/setOption" -> {
                val req = RuntimeJson.decodeFromJsonElement(SetSessionOptionParams.serializer(), requireNotNull(params))
                val options = sessionExternalOptions.getValue(req.sessionID)
                fun updated(group: ExternalOptionGroup?): ExternalOptionGroup? =
                    group?.let { if (it.kind == req.kind && it.id == req.id) it.copy(currentValue = req.value) else it }
                val next = options.copy(mode = updated(options.mode), model = updated(options.model),
                    thought = updated(options.thought), others = options.others?.mapNotNull(::updated))
                sessionExternalOptions[req.sessionID] = next
                reply(id, EmptyResult.serializer(), EmptyResult)
                pushNotification(ServerNotification.SessionExternalStateUpdated(SessionExternalStateUpdatedParams(
                    req.conversationID, req.sessionID, SubscriptionKind.Session, next, ExternalCapabilities(false, true),
                )))
            }
            "session/detach" -> {
                val req = RuntimeJson.decodeFromJsonElement(SessionParams.serializer(), requireNotNull(params))
                val index = sessions.indexOfFirst { it.session.id == req.sessionID }
                val info = sessions[index]
                val detached = Conversation(
                    id = "detached-${req.sessionID}",
                    executorSettings = defaultConversation().executorSettings,
                    rootSessionID = "detached-root-${req.sessionID}",
                    title = info.session.taskName,
                )
                sessions[index] = info.copy(session = info.session.copy(detachedConversationID = detached.id))
                reply(id, ConversationResult.serializer(), ConversationResult(detached))
            }
            "session/contextUsage" -> {
                val req = RuntimeJson.decodeFromJsonElement(SessionParams.serializer(), requireNotNull(params))
                val info = sessions.first { it.session.id == req.sessionID }
                reply(id, SessionContextUsage.serializer(), SessionContextUsage(
                    window = info.context.window,
                    thresholdTokens = 100_000L,
                    nextRequest = info.context,
                    lastRequest = LastRequestUsage("model-call-1", ModelRef("local", "small"), info.usage, info.context.tokens),
                    systemTokens = 1_800L,
                    toolTokens = 4_200L,
                    items = null,
                ))
            }
            "conversation/compact" -> reply(id, CompactContextResult.serializer(), CompactContextResult("compact-turn"))
            "conversation/setExecutorSettings" -> {
                val req = RuntimeJson.decodeFromJsonElement(SetExecutorSettingsParams.serializer(), requireNotNull(params))
                val index = conversations.indexOfFirst { it.conversation.id == req.conversationID }
                val entry = conversations[index]
                val updated = entry.conversation.copy(executorSettings = req.executorSettings)
                conversations[index] = entry.copy(conversation = updated)
                reply(id, ConversationResult.serializer(), ConversationResult(updated))
            }
            "mcpServer/list" -> reply(id, ListMCPServersResult.serializer(), ListMCPServersResult(
                listOf(MCPServerInfo("local", "workspace", ConnectionState("connected"), required = false)),
            ))
            "session/get" -> {
                val sess = sessions.firstOrNull()?.session
                    ?: Session(id = "root", conversationID = "conv-1", agentName = "default")
                reply(id, SessionResult.serializer(), SessionResult(session = sess))
            }
            "agent/list" -> reply(
                id,
                ListAgentsResult.serializer(),
                ListAgentsResult(
                    agents = listOf(
                        AgentInfo(name = "default", type = AgentType.Native),
                        AgentInfo(name = "studio", type = AgentType.Acp),
                    ),
                ),
            )
            "executor/list" -> reply(
                id,
                ListExecutorsResult.serializer(),
                ListExecutorsResult(
                    defaultExecutorID = "local",
                    executors = listOf(
                        ExecutorDetails(id = "local", kind = ExecutorKind.Local, workspaceDirectory = "/workspace/demo", pathStyle = PathStyle.Posix),
                        ExecutorDetails(id = "remote", kind = ExecutorKind.Ssh, workspaceDirectory = "/srv/root", pathStyle = PathStyle.Posix),
                    ),
                ),
            )
            "model/list" -> {
                val req = params?.let { RuntimeJson.decodeFromJsonElement(ListModelsParams.serializer(), it) }
                val external = req?.agentName == "studio"
                val ref = ModelRef(providerID = if (external) "studio" else "local", modelID = "small")
                val model = ModelDefinition(
                    ref = ref,
                    displayName = if (external) "Studio Small" else "Local Small",
                    harnessToolProfile = HarnessToolProfile.Default,
                    contextWindow = 128_000L,
                    maxOutputTokens = 8_192L,
                    thinkingEnabled = !external,
                    reasoningEfforts = if (external) null else listOf("low", "medium", "high"),
                    defaultReasoningEffort = if (external) null else "medium",
                    capabilities = ModelCapabilities(),
                )
                reply(id, ModelList.serializer(), ModelList(models = listOf(model), agentDefaultModel = ref))
            }
            "agent/getOptions" -> {
                if (failExternalOptions) {
                    replyError(id, -32000, "外部 Agent 选项服务不可用")
                    return
                }
                val req = params?.let { RuntimeJson.decodeFromJsonElement(AgentOptionsRequest.serializer(), it) }
                val currentMode = req?.selections?.firstOrNull { it.id == "workflow" }?.value ?: "plan"
                reply(
                    id,
                    ExternalOptions.serializer(),
                    ExternalOptions(
                        mode = ExternalOptionGroup(
                            kind = "mode",
                            id = "workflow",
                            label = "工作模式",
                            currentValue = currentMode,
                            options = listOf(
                                ExternalOptionChoice(value = "plan", label = "Plan"),
                                ExternalOptionChoice(value = "code", label = "Code"),
                            ),
                        ),
                        model = ExternalOptionGroup(
                            kind = "model",
                            id = "model",
                            label = "模型",
                            currentValue = "small",
                            options = listOf(
                                ExternalOptionChoice(value = "small", label = "Studio Small"),
                                ExternalOptionChoice(value = "pro", label = "Studio Pro"),
                            ),
                        ),
                    ),
                )
            }
            "executor/listDirectories" -> {
                val req = params?.let { RuntimeJson.decodeFromJsonElement(ListDirectoriesParams.serializer(), it) }
                val dir = req?.directory?.ifEmpty { null }
                    ?: if (req?.executorID == "remote") "/srv/root" else "/workspace/demo"
                if (dir.contains("invalid")) {
                    replyError(id, -32000, "目录不存在或不可访问")
                    return
                }
                val children = when (dir) {
                    "/workspace/demo" -> listOf("android", "ios", "pkg")
                    "/srv/root" -> listOf("project", "staging")
                    else -> emptyList()
                }
                reply(id, WorkspaceDirectories.serializer(), WorkspaceDirectories(directory = dir, directories = children))
            }
            "executor/resolveDirectory" -> {
                val req = params?.let { RuntimeJson.decodeFromJsonElement(ResolveDirectoryParams.serializer(), it) }
                val raw = req?.directory.orEmpty()
                if (raw.contains("invalid")) {
                    replyError(id, -32000, "目录不存在")
                    return
                }
                val resolved = if (raw.startsWith("/")) raw else "/workspace/demo/$raw"
                reply(id, ResolveDirectoryResult.serializer(), ResolveDirectoryResult(workspaceDirectory = resolved))
            }
            "agent/listSessions" -> {
                val now = System.currentTimeMillis()
                reply(
                    id,
                    ExternalSessionsResult.serializer(),
                    ExternalSessionsResult(
                        sessions = listOf(
                            ExternalSessionInfo(sessionID = "ext-1", cwd = "/workspace/demo", title = "构建结果复核", updatedAt = now),
                            ExternalSessionInfo(sessionID = "ext-2", cwd = "/workspace/demo", title = "整理升级笔记", updatedAt = now - 3_600_000L),
                        ),
                    ),
                )
            }
            "agent/previewSession" -> reply(
                id,
                ExternalSessionPreview.serializer(),
                ExternalSessionPreview(
                    firstUserMessage = "复核本次发布构建的验收结果。",
                    lastUserMessage = "确认暂存环境的发布记录。",
                ),
            )
            "session/import" -> {
                val req = params?.let { RuntimeJson.decodeFromJsonElement(ImportSessionRequest.serializer(), it) }
                val imported = Conversation(
                    id = "imported-conv",
                    executorSettings = ExecutorSettings(
                        defaultExecutorID = req?.executorID ?: "local",
                        workspaceDirectories = mapOf((req?.executorID ?: "local") to (req?.cwd ?: "/workspace/demo")),
                    ),
                    updatedAt = System.currentTimeMillis(),
                    title = req?.title ?: "导入的外部会话",
                    rootSessionID = "root-imported",
                )
                reply(id, ConversationResult.serializer(), ConversationResult(conversation = imported))
            }
            "conversation/create" -> {
                val req = params?.let { RuntimeJson.decodeFromJsonElement(CreateConversationParams.serializer(), it) }
                val created = Conversation(
                    id = "created-conv",
                    executorSettings = req?.executorSettings ?: ExecutorSettings(defaultExecutorID = "local"),
                    updatedAt = System.currentTimeMillis(),
                    title = "新对话",
                    rootSessionID = "root-created",
                )
                reply(id, ConversationResult.serializer(), ConversationResult(conversation = created))
            }
            "conversation/fork" -> {
                val req = params?.let { RuntimeJson.decodeFromJsonElement(ForkConversationParams.serializer(), it) }
                val forked = Conversation(
                    id = if (req?.ephemeral == true) "side-${sideConversations.size + 1}" else "forked-conv",
                    executorSettings = req?.executorSettings ?: ExecutorSettings(defaultExecutorID = "local"),
                    updatedAt = System.currentTimeMillis(),
                    title = "分叉对话",
                    rootSessionID = if (req?.ephemeral == true) "side-root-${sideConversations.size + 1}" else "root-forked",
                    forkedFromID = req?.conversationID,
                )
                if (req?.ephemeral == true) {
                    sideConversations[forked.id] = forked
                    sideItems[forked.id] = initialItems.toMutableList()
                }
                reply(id, ConversationResult.serializer(), ConversationResult(conversation = forked))
            }
            "conversation/appendContextItems" -> {
                val req = RuntimeJson.decodeFromJsonElement(cat.vaala.openvaala.protocol.AppendContextItemsParams.serializer(), requireNotNull(params))
                val items = sideItems.getValue(req.conversationID)
                for (item in req.items.orEmpty()) {
                    items.add(LoggedItem(ordinal = (items.lastOrNull()?.ordinal ?: 0uL) + 1uL, item = item))
                }
                reply(id, EmptyResult.serializer(), EmptyResult)
            }
            "skill/list" -> reply(id, RuntimeMethods.skillList.reply, skills)
            "attachment/uploadChunk" -> {
                val req = RuntimeJson.decodeFromJsonElement(UploadAttachmentChunkParams.serializer(), requireNotNull(params))
                if (req.fileName == failFirstUploadNamed && !failedUploadOnce) {
                    failedUploadOnce = true
                    replyError(id, -32000, "附件上传未成功")
                    return
                }
                val receivedSize = req.offset + requireNotNull(req.data).size
                val attachment = if (req.final) FileRef(
                    name = req.fileName,
                    mime = req.mimeType,
                    size = receivedSize,
                    path = "/workspace/demo/.attachments/${req.fileName}",
                ) else null
                reply(id, UploadAttachmentChunkResult.serializer(), UploadAttachmentChunkResult(receivedSize, attachment))
            }
            "conversation/withdrawInput" -> {
                val req = RuntimeJson.decodeFromJsonElement(WithdrawInputParams.serializer(), requireNotNull(params))
                val preview = pendingInputs.inputs?.firstOrNull { it.itemID == req.itemID }?.preview
                val content = if (req.returnContent && preview != null) listOf(Content.Text(TextContent(text = preview))) else null
                reply(id, WithdrawInputResult.serializer(), WithdrawInputResult(content = content))
            }
            "conversation/submitInput" -> {
                if (dropFirstSubmitReply && !failedSubmitOnce) {
                    failedSubmitOnce = true
                    close()
                    return
                }
                beforeSubmitReply?.invoke()
                val req = RuntimeJson.decodeFromJsonElement(SubmitInputParams.serializer(), requireNotNull(params))
                val side = sideConversations[req.conversationID]
                if (side != null) {
                    val items = sideItems.getValue(side.id)
                    val ordinal = (items.lastOrNull()?.ordinal ?: 0uL) + 1uL
                    val turnId = "side-turn-$ordinal"
                    val saved = mutableListOf(LoggedItem(ordinal = ordinal, item = Item.Message(
                        Item.Metadata(id = "side-input-$ordinal", turnID = turnId),
                        Message(from = Address(kind = IdentityKind.User, id = "user"), content = req.content),
                    )))
                    val question = req.content?.filterIsInstance<Content.Text>()?.singleOrNull()?.payload?.text
                    sideReplies[question]?.let { answer ->
                        saved.add(LoggedItem(ordinal = ordinal + 1uL, item = Item.Message(
                            Item.Metadata(id = "side-reply-$ordinal", turnID = turnId),
                            Message(from = Address(kind = IdentityKind.Agent, id = side.rootSessionID),
                                content = listOf(Content.Text(TextContent(text = answer)))),
                        )))
                        turns[turnId] = Turn(id = turnId, conversationID = side.id, sessionID = side.rootSessionID, status = TurnStatus.Completed)
                    }
                    items.addAll(saved)
                    pushNotification(ServerNotification.ItemsSaved(ItemsSavedParams(
                        conversationID = side.id, sessionID = side.rootSessionID, subscription = SubscriptionKind.Session,
                        turnID = turnId, items = saved,
                    )))
                }
                reply(id, SubmitInputResult.serializer(), SubmitInputResult(itemID = "input-1"))
            }
            else -> replyError(id, -32601, "Fixture 未处理 $method")
        }
    }

    private fun <T> reply(id: ULong, serializer: KSerializer<T>, result: T) {
        val frame = JsonObject(
            mapOf(
                "id" to JsonUnquotedLiteral(id.toString()),
                "result" to RuntimeJson.encodeToJsonElement(serializer, result),
            ),
        )
        inbound.trySend(RuntimeJson.encodeToString(JsonObject.serializer(), frame))
    }

    private fun replyError(id: ULong, code: Int, message: String) {
        val frame = JsonObject(
            mapOf(
                "id" to JsonUnquotedLiteral(id.toString()),
                "error" to JsonObject(
                    mapOf(
                        "code" to JsonUnquotedLiteral(code.toString()),
                        "message" to JsonPrimitive(message),
                    ),
                ),
            ),
        )
        inbound.trySend(RuntimeJson.encodeToString(JsonObject.serializer(), frame))
    }

    companion object {
        // 合法的 World v2 链接 fixture（测试专用 32 字节公钥 + 入口 + token）。
        val SAMPLE_WORLD_LINK: String by lazy {
            val pkBytes = ByteArray(32) { (it + 1).toByte() }
            val pkB64 = Base64.encodeToString(pkBytes, Base64.NO_WRAP)
            val json = """{"name":"工作室主机","node":"studio-node","public_key":"$pkB64","entries":{"direct_urls":["https://192.168.1.20:8790"],"relays":["https://relay.example.com"]}}"""
            val payload = Base64.encodeToString(json.toByteArray(Charsets.UTF_8), Base64.URL_SAFE or Base64.NO_PADDING or Base64.NO_WRAP)
            "https://relay.example.com/web/v1/#world=$payload&token=fixture"
        }

        val SAMPLE_WORLD_FINGERPRINT: String by lazy {
            val pkBytes = ByteArray(32) { (it + 1).toByte() }
            Base64.encodeToString(pkBytes, Base64.URL_SAFE or Base64.NO_PADDING or Base64.NO_WRAP).take(8)
        }

        const val SAMPLE_IMAGE_DATA_URL =
            "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAKAAAABkCAIAAACO1KzYAAACEUlEQVR4nO3ZMU7DQBBAUZ+GO6TkHByK83AT9zRUVEi0FBGRRSDEu7Oe8feXXkNBYvZrkx12enh8EtiU/gQaysBwBoYzMJyB4QwMZ2A4A8MZGM7AcAaGMzCcgeEMDGdgOAPDGRjOwHAGhjMw3DS/vgnMwHAGhjMwnIHhDAxnYLjp/eNTYO5gOAPDGbiE08vzxfnHqFc2cAnLwNd6XtnAJRgYzsBwBj6QyznLwPqfgRuNGGlGMHCjX78pC8Y2cKPbx6L+784oBm50T+AK+9vbpEZrAy+df32b53QHd7keadqMe0IDh+mJPe6pDDyQgdOWe978yHN7f49734MGrhZ73HsZuOj8GsXARefXKAaGxz5Q4KWekWZfH+MHDbzUFjv9se9UOnDWUho4baHnAiONgSMXt9SRZxk7fXHuVPo2ae334pa3NHux4x1cbX/XVDrwWU/mPX5rxtpB4KW2kcbAu7Q2dvoDpwgOnLugt5Onr3WKgYHrjDQGjlxWPzBLSQvsSLONEoGNPc7AU3RIbHXaaExaO9IYOEraHGzgbZT4R8df+zv9wQDK3Sadvi+FTt4LRSixgzVOe2BHml3oCuz8Wl9YYI9FNRkYzsBwXafo6/k1/e/RD2FjknVrcg6GMzCcgeEMDGdguHK3SYrlDoYzMJyB4QwMZ2A4A8MZGM7AcAaGMzCcgeEMDGdgOG+T4NzBcF83Yz73XDc61AAAAABJRU5ErkJggg=="

        fun defaultConversation(id: String = "conv-1"): Conversation = Conversation(
            id = id,
            executorSettings = ExecutorSettings(
                defaultExecutorID = "local",
                workspaceDirectories = mapOf("local" to "/workspace/demo"),
            ),
            updatedAt = System.currentTimeMillis(),
            title = "发布前检查",
            rootSessionID = "root",
        )

        fun defaultConversations(): MutableList<ConversationListEntry> {
            val now = System.currentTimeMillis()
            return mutableListOf(
                ConversationListEntry(
                    conversation = Conversation(
                        id = "conv-1",
                        executorSettings = ExecutorSettings(
                            defaultExecutorID = "local",
                            workspaceDirectories = mapOf("local" to "/workspace/demo"),
                        ),
                        updatedAt = now,
                        title = "发布前检查",
                        rootSessionID = "root",
                    ),
                    rootSession = Session(id = "root", conversationID = "conv-1", agentName = "default"),
                ),
                ConversationListEntry(
                    conversation = Conversation(
                        id = "conv-2",
                        executorSettings = ExecutorSettings(
                            defaultExecutorID = "local",
                            workspaceDirectories = mapOf("local" to "/workspace/demo"),
                        ),
                        updatedAt = now - 3_600_000L,
                        title = "Android 主题和抽屉实现",
                        rootSessionID = "root-2",
                    ),
                    rootSession = Session(id = "root-2", conversationID = "conv-2", agentName = "default"),
                ),
                ConversationListEntry(
                    conversation = Conversation(
                        id = "conv-3",
                        executorSettings = ExecutorSettings(
                            defaultExecutorID = "local",
                            workspaceDirectories = mapOf("local" to "/workspace/docs"),
                        ),
                        updatedAt = now - 90_000_000L,
                        title = "部署记录汇总",
                        rootSessionID = "root-3",
                    ),
                    rootSession = Session(id = "root-3", conversationID = "conv-3", agentName = "default"),
                ),
            )
        }

        fun defaultArchivedConversations(): MutableList<ConversationListEntry> {
            val archivedAt = System.currentTimeMillis() - 604_800_000L
            return mutableListOf(
                ConversationListEntry(
                    conversation = Conversation(
                        id = "arch-1",
                        executorSettings = ExecutorSettings(
                            defaultExecutorID = "local",
                            workspaceDirectories = mapOf("local" to "/workspace/demo"),
                        ),
                        updatedAt = archivedAt,
                        title = "上周发布归档",
                        rootSessionID = "root-arch-1",
                        archivedAt = archivedAt,
                    ),
                    rootSession = Session(id = "root-arch-1", conversationID = "arch-1", agentName = "default"),
                ),
            )
        }

        fun defaultProjects(): MutableList<Project> {
            val now = System.currentTimeMillis()
            return mutableListOf(
                Project(
                    executorID = "local",
                    directory = "/workspace/demo",
                    name = "演示项目",
                    latestUpdatedAt = now,
                    createdAt = now - 86_400_000L,
                    hasConversations = true,
                ),
                Project(
                    executorID = "local",
                    directory = "/workspace/docs",
                    name = "文档仓库",
                    latestUpdatedAt = now - 90_000_000L,
                    createdAt = now - 180_000_000L,
                    hasConversations = true,
                ),
            )
        }

        fun defaultSessions(): MutableList<SessionRuntimeInfo> = mutableListOf(
            SessionRuntimeInfo(
                session = Session(id = "root", conversationID = "conv-1", agentName = "default"),
                state = SessionState.Idle,
                lastTurnID = "turn-1",
                lastTurnStatus = TurnStatus.Completed,
                context = ContextUsage(window = 128_000L, tokens = 18_400L, source = ContextUsageSource.Estimated),
                usage = TokenUsage(input = 12_432L, output = 804L, cacheRead = 4_096L, cacheWrite = 0L, reasoning = 0L),
            ),
            SessionRuntimeInfo(
                session = Session(
                    id = "worker-1",
                    conversationID = "conv-1",
                    agentName = "default",
                    taskName = "核对测试结果",
                    parentSessionID = "root",
                ),
                state = SessionState.Running,
                context = ContextUsage(window = 128_000L, tokens = 3_200L, source = ContextUsageSource.Estimated),
                usage = TokenUsage(input = 2_100L, output = 420L, cacheRead = 0L, cacheWrite = 0L, reasoning = 0L),
            ),
        )

        fun defaultTurns(): MutableMap<String, Turn> = linkedMapOf(
            "turn-1" to Turn(
                id = "turn-1",
                conversationID = "conv-1",
                sessionID = "root",
                status = TurnStatus.Completed,
                usage = TokenUsage(input = 12_432L, output = 804L, cacheRead = 4_096L, cacheWrite = 0L, reasoning = 0L),
            ),
        )

        fun defaultConversationItems(): MutableList<LoggedItem> {
            val baseTime = System.currentTimeMillis() - 15_000L
            return mutableListOf(
                LoggedItem(
                    ordinal = 10uL,
                    item = Item.Message(
                        metadata = Item.Metadata(id = "item-user-1", turnID = "turn-1", updatedAt = baseTime),
                        payload = Message(
                            from = Address(kind = IdentityKind.User, id = "user"),
                            content = listOf(
                                Content.Text(TextContent(text = "请整理本次发布验证记录。")),
                                Content.Text(TextContent(text = "附带上下文：上个版本的检查说明。", isContext = true)),
                                Content.Reference(
                                    ReferenceContent(
                                        source = ReferenceSource(
                                            kind = "file",
                                            location = FileLocation("conv-1", "root", "local", "docs/release-checks.md"),
                                        ),
                                        excerpt = "发布前的自动化测试与人工确认清单。",
                                        comment = "",
                                    ),
                                ),
                            ),
                        ),
                    ),
                ),
                LoggedItem(
                    ordinal = 11uL,
                    item = Item.Reasoning(
                        metadata = Item.Metadata(id = "item-reason-1", turnID = "turn-1", updatedAt = baseTime + 1_000L),
                        payload = Reasoning(
                            status = ReasoningStatus.Completed,
                            summary = listOf("检查构建配置、测试结果与发布检查表。"),
                        ),
                    ),
                ),
                LoggedItem(
                    ordinal = 12uL,
                    item = Item.ToolCall(
                        metadata = Item.Metadata(id = "item-tool-1", turnID = "turn-1", updatedAt = baseTime + 2_000L),
                        payload = ToolCall(
                            callID = "call-1",
                            name = "read_file",
                            arguments = """{"path":"notes.md"}""",
                            status = ToolCallStatus.Ready,
                        ),
                    ),
                ),
                LoggedItem(
                    ordinal = 13uL,
                    item = Item.ToolResult(
                        metadata = Item.Metadata(id = "item-result-1", turnID = "turn-1", updatedAt = baseTime + 3_000L),
                        payload = ToolResult(
                            callID = "call-1",
                            content = JsonPrimitive("1: 两项检查已通过。\n2: 可以准备发布。"),
                        ),
                    ),
                ),
                LoggedItem(
                    ordinal = 14uL,
                    item = Item.Message(
                        metadata = Item.Metadata(id = "item-agent-msg", turnID = "turn-1", updatedAt = baseTime + 4_000L),
                        payload = Message(
                            from = Address(kind = IdentityKind.Agent, id = "worker-1"),
                            content = listOf(Content.Text(TextContent(text = "测试矩阵全部通过，已确认构建产物无异常。"))),
                            agentSender = AgentSender(taskName = "核对测试结果", relation = AgentRelation.Child),
                            subagentNotification = SubagentNotification(sourceTurnID = "turn-1", status = TurnStatus.Completed),
                        ),
                    ),
                ),
                LoggedItem(
                    ordinal = 15uL,
                    item = Item.Message(
                        metadata = Item.Metadata(id = "item-reply-1", turnID = "turn-1", modelCallID = "mc-1", updatedAt = baseTime + 6_000L),
                        payload = Message(
                            from = Address(kind = IdentityKind.Agent, id = "root"),
                            content = listOf(
                                Content.Text(
                                    TextContent(
                                        text = """
                                        ## 发布报告

                                        本次验证已经完成，核心检查项如下：

                                        - 配置检查通过
                                          - 依赖锁定与零 GMS 验证通过
                                        - 测试检查通过

                                        ```kotlin
                                        val status = "ready"
                                        println(status)
                                        ```

                                        | 检查项 | 环境 | 状态 |
                                        | --- | --- | --- |
                                        | 协议往返 | Linux JVM | 通过 |
                                        | 界面截图 | API 35 | 通过 |

                                        [查看发布文档](https://example.com/release)
                                        """.trimIndent(),
                                    ),
                                ),
                            ),
                        ),
                    ),
                ),
            )
        }

        fun defaultEarlierItems(): List<LoggedItem> = (1..5).map { idx ->
            LoggedItem(
                ordinal = idx.toULong(),
                item = Item.Message(
                    metadata = Item.Metadata(id = "earlier-$idx", turnID = "turn-earlier"),
                    payload = Message(
                        from = Address(kind = if (idx % 2 == 1) IdentityKind.User else IdentityKind.Agent, id = "u"),
                        content = listOf(Content.Text(TextContent(text = "更早的历史消息 $idx"))),
                    ),
                ),
            )
        }
    }
}
