package cat.vaala.openvaala

import android.content.SharedPreferences
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import cat.vaala.openvaala.client.ConnectionEvent
import cat.vaala.openvaala.client.ConnectionStatus
import cat.vaala.openvaala.client.ConversationScreen
import cat.vaala.openvaala.client.DirectTransport
import cat.vaala.openvaala.client.NotificationScope
import cat.vaala.openvaala.client.RelayTransport
import cat.vaala.openvaala.client.RuntimeConnection
import cat.vaala.openvaala.client.RuntimeTransport
import cat.vaala.openvaala.client.ServerEndpoint
import cat.vaala.openvaala.client.ServerProfile
import cat.vaala.openvaala.client.WorldRoute
import cat.vaala.openvaala.client.WorldTarget
import cat.vaala.openvaala.protocol.ClientInfo
import cat.vaala.openvaala.protocol.Conversation
import cat.vaala.openvaala.protocol.ConversationID
import cat.vaala.openvaala.protocol.ConversationListEntry
import cat.vaala.openvaala.protocol.Direction
import cat.vaala.openvaala.protocol.EmptyParams
import cat.vaala.openvaala.protocol.ListConversationsParams
import cat.vaala.openvaala.protocol.ListProjectsParams
import cat.vaala.openvaala.protocol.Order
import cat.vaala.openvaala.protocol.OrderBy
import cat.vaala.openvaala.protocol.Project
import cat.vaala.openvaala.protocol.RecordCursorConversationID
import cat.vaala.openvaala.protocol.RuntimeJson
import cat.vaala.openvaala.protocol.RuntimeMethods
import cat.vaala.openvaala.protocol.ServerNotification
import cat.vaala.openvaala.protocol.Session
import cat.vaala.openvaala.protocol.SessionID
import cat.vaala.openvaala.protocol.TerminalItem
import cat.vaala.openvaala.protocol.TurnStatus
import java.util.Calendar
import java.util.UUID
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.async
import kotlinx.coroutines.cancel
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.serialization.Serializable
import kotlinx.serialization.builtins.ListSerializer
import kotlinx.serialization.builtins.SetSerializer
import kotlinx.serialization.builtins.serializer
import okhttp3.OkHttpClient

enum class AppearanceMode(val storageKey: String, val title: String) {
    System("system", "跟随系统"),
    Light("light", "浅色"),
    Dark("dark", "深色"),
}

enum class ServerListSource(val rawValue: String, val title: String) {
    Local("local", "本地"),
    World("world", "World"),
    All("all", "全部");

    companion object {
        fun fromRaw(raw: String): ServerListSource = entries.firstOrNull { it.rawValue == raw } ?: Local
    }
}

data class ServerListFilter(
    val search: String = "",
    val source: String = ServerListSource.Local.rawValue,
    val archived: Boolean = false,
)

data class ServerListKey(
    val profileId: String,
    val filter: ServerListFilter,
)

data class ConversationPages(
    val rows: List<ConversationListEntry> = emptyList(),
    val nextCursor: RecordCursorConversationID? = null,
    val error: String? = null,
    internal val requestId: String? = null,
    internal val hasLoaded: Boolean = false,
) {
    val canLoadNext: Boolean get() = nextCursor != null && error == null
}

sealed interface ServerListStatus {
    data object Inactive : ServerListStatus
    data object Loading : ServerListStatus
    data object Connected : ServerListStatus
    data object Reconnecting : ServerListStatus
    data object Unauthorized : ServerListStatus
    data object UntrustedTarget : ServerListStatus
    data object Incompatible : ServerListStatus
    data object Disconnected : ServerListStatus
    data class CredentialsUnavailable(val message: String) : ServerListStatus
    data class ListFailed(val message: String) : ServerListStatus

    val title: String
        get() = when (this) {
            Inactive -> "未激活"
            Loading -> "正在加载"
            Connected -> "已连接"
            Reconnecting -> "正在重连"
            Unauthorized -> "令牌无效"
            UntrustedTarget -> "无法验证目标身份，请重新核对链接"
            Incompatible -> "协议不兼容"
            Disconnected -> "未连接"
            is CredentialsUnavailable -> "无法读取令牌"
            is ListFailed -> "列表读取失败"
        }

    val editsCredentials: Boolean
        get() = this is Unauthorized || this is CredentialsUnavailable
}

@Serializable
data class ConversationEnvironment(
    val agentName: String? = null,
    val executorId: String,
    val directory: String? = null,
)

enum class ConversationGrouping(val title: String) {
    Project("按项目"),
    Time("按时间"),
}

@Serializable
data class ConversationRoute(
    val serverId: String,
    val profileId: String,
    val conversationId: ConversationID,
    val sessionId: SessionID,
    val executorId: String,
    val title: String,
    val workspaceExecutorId: String,
    val workspaceDirectory: String? = null,
    val agentName: String? = null,
    val projectName: String? = null,
    val archived: Boolean? = null,
) {
    companion object {
        fun fromConversation(
            serverId: String,
            profileId: String,
            conversation: Conversation,
            root: Session?,
            projectName: String? = null,
        ): ConversationRoute {
            val workspaceExecutor = conversation.executorSettings.defaultExecutorID?.ifEmpty { null } ?: "local"
            return ConversationRoute(
                serverId = serverId,
                profileId = profileId,
                conversationId = conversation.id,
                sessionId = conversation.rootSessionID,
                executorId = root?.external?.executorID?.ifEmpty { null } ?: workspaceExecutor,
                title = conversation.title ?: "",
                workspaceExecutorId = workspaceExecutor,
                workspaceDirectory = conversation.executorSettings.workspaceDirectories?.get(workspaceExecutor),
                agentName = root?.agentName,
                projectName = projectName,
                archived = conversation.archivedAt != null,
            )
        }
    }
}

data class ConversationRow(
    val id: ConversationRoute,
    val serverName: String,
    val entry: ConversationListEntry,
    val isRunning: Boolean?,
    val lastResult: TurnStatus? = null,
) {
    val profileId: String get() = id.profileId

    val title: String
        get() = entry.conversation.title?.takeIf { it.isNotEmpty() } ?: "未命名对话"

    val statusLabel: String?
        get() = when {
            isRunning == null -> null
            isRunning -> "运行中"
            lastResult == TurnStatus.Failed -> "失败"
            lastResult == TurnStatus.Interrupted -> "已中断"
            else -> null
        }
}

data class ConversationSection(
    val id: Id,
    val title: String,
    val detail: String?,
    val rows: List<ConversationRow>,
    val project: Project? = null,
) {
    sealed interface Id {
        data class Project(val profileId: String, val executorId: String, val directory: String) : Id
        data class Time(val bucket: Int) : Id
    }

    val storageKey: String
        get() = when (val sectionId = id) {
            is Id.Project -> "${sectionId.profileId}\u0000${sectionId.executorId}\u0000${sectionId.directory}"
            is Id.Time -> "time:${sectionId.bucket}"
        }
}

class ServerProfileException(message: String) : Exception(message)

// ServerLibrary 管理本机档案、最多 3 台并发连接、全局运行状态与独立分页游标。
class ServerLibrary(
    private val prefs: SharedPreferences,
    private val tokens: ServerTokenStore,
    private val http: OkHttpClient,
    private val makeTransport: (ServerProfile, String) -> RuntimeTransport = { profile, token ->
        when (val ep = profile.endpoint) {
            is ServerEndpoint.Direct -> DirectTransport(
                address = ep.address,
                token = token,
                allowsLocalPlaintext = profile.allowsLocalPlaintext,
                http = http,
            )
            is ServerEndpoint.World -> RelayTransport(
                target = ep.target,
                token = token,
                allowsLocalPlaintext = profile.allowsLocalPlaintext,
                http = http,
            )
        }
    },
) {
    var profiles by mutableStateOf<List<ServerProfile>>(emptyList())
        private set
    var selectedProfileId by mutableStateOf<String?>(null)
        private set
    var filter by mutableStateOf(ServerListFilter())
        private set
    var pages by mutableStateOf<Map<ServerListKey, ConversationPages>>(emptyMap())
        private set
    var hiddenProfiles by mutableStateOf<Set<String>>(emptySet())
        private set
    var collapsedProjects by mutableStateOf<Set<String>>(emptySet())
        private set
    var appearanceMode by mutableStateOf(AppearanceMode.System)
        private set
    var markdownFonts by mutableStateOf(MarkdownFonts())
        private set

    var lastRoute: ConversationRoute?
        get() = lastRouteState
        set(value) {
            lastRouteState = value
            if (value == null) {
                prefs.edit().remove(KEY_LAST_ROUTE).commit()
            } else {
                val json = RuntimeJson.encodeToString(ConversationRoute.serializer(), value)
                prefs.edit().putString(KEY_LAST_ROUTE, json).commit()
            }
        }

    private var lastRouteState by mutableStateOf<ConversationRoute?>(null)
    private var serverStates by mutableStateOf<Map<String, ServerSnapshot>>(emptyMap())
    private var serverIds by mutableStateOf<Map<String, String>>(emptyMap())
    private var projects by mutableStateOf<Map<ProjectKey, List<Project>>>(emptyMap())
    private var conversationResults by mutableStateOf<Map<String, Map<ConversationID, TurnStatus>>>(emptyMap())
    private var credentialsErrors by mutableStateOf<Map<String, String>>(emptyMap())
    private var connectionErrors by mutableStateOf<Set<String>>(emptySet())

    // 已创建对话的首条原稿与目标随服务器保留，切页不启动新的创建请求。
    internal val pendingFirstSubmissions = mutableStateMapOf<String, PendingFirstSubmission>()
    private val servers = LinkedHashMap<String, ServerEntry>()
    private val reconnectProfiles = HashSet<String>()
    private val worldTargetRevisions = HashMap<String, String>()
    private var poolSignal: Channel<Unit>? = null
    private var runScope: CoroutineScope? = null
    private var isRunning = false

    private val connectionProfiles: List<ServerProfile>
        get() = (profiles.filter { it.id == selectedProfileId } + profiles.filter { it.id != selectedProfileId }).take(MAX_CONNECTIONS)

    val visibleProfiles: List<ServerProfile>
        get() = if (profiles.size <= 1) profiles else profiles.filter { !hiddenProfiles.contains(it.id) }

    init {
        hiddenProfiles = decodeStringSet(prefs.getString(KEY_HIDDEN_SERVERS, null))
        collapsedProjects = decodeStringSet(prefs.getString(KEY_COLLAPSED_PROJECTS, null))
        profiles = prefs.getString(KEY_PROFILES, null)?.let { raw ->
            runCatching { RuntimeJson.decodeFromString(ListSerializer(ServerProfile.Serializer), raw) }.getOrNull()
        } ?: emptyList()
        val savedSelection = prefs.getString(KEY_SELECTION, null)
        selectedProfileId = profiles.firstOrNull { it.id == savedSelection }?.id ?: profiles.firstOrNull()?.id
        lastRouteState = prefs.getString(KEY_LAST_ROUTE, null)?.let { raw ->
            runCatching { RuntimeJson.decodeFromString(ConversationRoute.serializer(), raw) }.getOrNull()
        }
        appearanceMode = AppearanceMode.entries.firstOrNull {
            it.storageKey == prefs.getString(KEY_APPEARANCE, null)
        } ?: AppearanceMode.System
        markdownFonts = MarkdownFonts(
            body = MarkdownFont.fromStorageKey(prefs.getString(KEY_BODY_FONT, null)),
            heading = MarkdownFont.fromStorageKey(prefs.getString(KEY_HEADING_FONT, null)),
        )
    }

    // run 维护连接池并跟随档案和选择变化；取消时退订并等待所有连接任务结束。
    suspend fun run() {
        if (isRunning) return
        isRunning = true
        val signals = Channel<Unit>(Channel.CONFLATED)
        val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)
        poolSignal = signals
        runScope = scope
        signals.trySend(Unit)
        try {
            for (signal in signals) {
                reconcileConnections(scope)
            }
        } finally {
            withContext(NonCancellable + Dispatchers.Main.immediate) {
                poolSignal = null
                val stopped = servers.values.toList()
                servers.clear()
                serverStates = emptyMap()
                stopConnections(stopped)
                scope.cancel()
                runScope = null
                signals.close()
                isRunning = false
            }
        }
    }

    fun select(profileId: String) {
        if (profiles.none { it.id == profileId }) return
        selectedProfileId = profileId
        prefs.edit().putString(KEY_SELECTION, profileId).commit()
        poolSignal?.trySend(Unit)
    }

    // 保存档案与可选令牌；同一 World 目标重扫时合并入口并保留已有名称与凭据。
    fun save(profile: ServerProfile, token: String?) {
        // 1. 先保存有效令牌，新建档案必须提供非空令牌。
        val existingIndex = profiles.indexOfFirst { it.id == profile.id }
        val replacement = token?.trim().orEmpty()
        if (replacement.isNotEmpty()) {
            if (tokens.get(profile.id) != replacement) {
                tokens.set(profile.id, replacement)
                if (existingIndex != -1) reconnectProfiles.add(profile.id)
            }
        } else if (existingIndex == -1) {
            throw ServerProfileException("请输入访问令牌。")
        }

        // 2. 更新档案列表并合并同一 World 公钥的直连与中继入口。
        val nextProfiles = profiles.toMutableList()
        if (existingIndex != -1) {
            val saved = nextProfiles[existingIndex]
            var updated = profile
            if (profile.endpoint is ServerEndpoint.World && saved.endpoint is ServerEndpoint.World) {
                val incoming = (profile.endpoint as ServerEndpoint.World).target
                val previous = (saved.endpoint as ServerEndpoint.World).target
                if (incoming != previous) {
                    val mergedDirect = (incoming.entries.directUrls + previous.entries.directUrls).distinct()
                    val mergedRelays = (incoming.entries.relays + previous.entries.relays).distinct()
                    val target = incoming.copy(
                        entries = WorldTarget.Entries(directUrls = mergedDirect, relays = mergedRelays),
                    )
                    updated = ServerProfile(
                        worldTarget = target,
                        name = profile.name,
                        allowsLocalPlaintext = profile.allowsLocalPlaintext,
                    )
                }
            }
            if (saved.allowsLocalPlaintext != profile.allowsLocalPlaintext) {
                reconnectProfiles.add(profile.id)
            }
            nextProfiles[existingIndex] = updated
        } else {
            nextProfiles.add(profile)
        }
        if (profile.endpoint is ServerEndpoint.World) {
            worldTargetRevisions[profile.id] = UUID.randomUUID().toString()
        }
        profiles = nextProfiles
        persistProfiles()
        if (existingIndex == -1) {
            select(profile.id)
        } else {
            poolSignal?.trySend(Unit)
        }
    }

    fun remove(profileId: String) {
        tokens.remove(profileId)
        profiles = profiles.filterNot { it.id == profileId }
        pendingFirstSubmissions.entries.removeAll { it.value.route.profileId == profileId }
        serverIds = serverIds - profileId
        worldTargetRevisions.remove(profileId)
        credentialsErrors = credentialsErrors - profileId
        connectionErrors = connectionErrors - profileId
        reconnectProfiles.remove(profileId)
        pages = pages.filterKeys { it.profileId != profileId }
        projects = projects.filterKeys { it.profileId != profileId }
        hiddenProfiles = hiddenProfiles - profileId
        persistStringSet(KEY_HIDDEN_SERVERS, hiddenProfiles)
        if (lastRouteState?.profileId == profileId) {
            lastRoute = null
        }
        if (selectedProfileId == profileId) {
            selectedProfileId = profiles.firstOrNull()?.id
            prefs.edit().putString(KEY_SELECTION, selectedProfileId).commit()
        }
        persistProfiles()
        poolSignal?.trySend(Unit)
    }

    // 更新并保存本机外观。
    fun updateAppearanceMode(mode: AppearanceMode) {
        // 1. 更新可观察偏好并立即写入本机。
        appearanceMode = mode
        prefs.edit().putString(KEY_APPEARANCE, mode.storageKey).commit()
    }

    fun updateMarkdownFonts(fonts: MarkdownFonts) {
        markdownFonts = fonts
        prefs.edit()
            .putString(KEY_BODY_FONT, fonts.body.storageKey)
            .putString(KEY_HEADING_FONT, fonts.heading.storageKey)
            .commit()
    }

    // 单独握手并返回首个明确连接结论，不加入连接池，结束后取消并等待退出。
    suspend fun testConnection(profile: ServerProfile, token: String): ConnectionStatus {
        val trimmed = token.trim()
        val effectiveToken = if (trimmed.isNotEmpty()) {
            trimmed
        } else {
            val hasExisting = profiles.any { it.id == profile.id }
            if (!hasExisting) throw ServerProfileException("请输入访问令牌。")
            tokens.get(profile.id) ?: throw ServerProfileException("无法读取本机保存的访问令牌。")
        }
        val transport = makeTransport(profile, effectiveToken)
        val connection = RuntimeConnection(
            transport = transport,
            clientInfo = ClientInfo(name = "openvaala-android", version = BuildConfig.VERSION_NAME),
        )
        val events = connection.listen(NotificationScope.Server)
        return coroutineScope {
            val runner = launch(Dispatchers.Default) { connection.run() }
            try {
                for (event in events) {
                    if (event is ConnectionEvent.StatusChanged &&
                        event.status != ConnectionStatus.Connecting &&
                        event.status != ConnectionStatus.Disconnected
                    ) {
                        return@coroutineScope event.status
                    }
                }
                ConnectionStatus.Disconnected
            } finally {
                events.cancel()
                withContext(NonCancellable) {
                    runner.cancelAndJoin()
                }
            }
        }
    }

    // 网络恢复时唤醒池内正在退避的连接。
    suspend fun wakeReconnectingServers() {
        // 1. 在主线程取出本次恢复时已有的连接。
        for (connection in servers.values.map { it.connection }) connection.reconnect()
    }

    fun getConnection(profileId: String): RuntimeConnection? {
        serverStates[profileId]
        return servers[profileId]?.connection
    }

    fun getStatus(profileId: String): ConnectionStatus? = serverStates[profileId]?.status

    // 查询指定服务器和主对话的终端名单；未确认或断线时返回 null。
    fun getRunningTerminals(profileId: String, conversationId: ConversationID): List<TerminalItem>? {
        // 1. 从该服务器的整表中取出属于主对话的记录。
        return serverStates[profileId]?.terminals?.filter { it.conversationID == conversationId }
    }

    fun getWorldRoute(profileId: String): WorldRoute? = serverStates[profileId]?.worldRoute

    fun getServerId(profileId: String): String? = serverIds[profileId]

    // 查询档案用于读写设置的连接代次。
    fun getConnectedEpoch(profileId: String): Long? {
        // 1. 从可观察连接快照读取握手代次。
        return serverStates[profileId]?.connectedEpoch
    }

    // 查询档案的连接状态。
    fun getServerStatus(profileId: String): ServerListStatus {
        // 1. 读取连接计划、凭据与握手状态。
        if (connectionProfiles.none { it.id == profileId }) return ServerListStatus.Inactive
        credentialsErrors[profileId]?.let { return ServerListStatus.CredentialsUnavailable(it) }
        if (connectionErrors.contains(profileId)) return ServerListStatus.Disconnected
        return when (getStatus(profileId)) {
            ConnectionStatus.Connected -> ServerListStatus.Connected
            ConnectionStatus.Connecting, null -> ServerListStatus.Loading
            ConnectionStatus.Reconnecting -> ServerListStatus.Reconnecting
            ConnectionStatus.Unauthorized -> ServerListStatus.Unauthorized
            ConnectionStatus.UntrustedTarget -> ServerListStatus.UntrustedTarget
            ConnectionStatus.Incompatible -> ServerListStatus.Incompatible
            ConnectionStatus.Disconnected -> ServerListStatus.Disconnected
        }
    }

    // 查询抽屉名单的状态。
    fun getListStatus(profileId: String): ServerListStatus {
        // 1. 已连接时再检查该档案的对话名单。
        val status = getServerStatus(profileId)
        if (status != ServerListStatus.Connected) return status
        val page = pages[ServerListKey(profileId = profileId, filter = filter)]
        return when {
            page?.error != null -> ServerListStatus.ListFailed(page.error)
            page?.hasLoaded == true -> status
            else -> ServerListStatus.Loading
        }
    }

    suspend fun retryList(profileId: String) {
        val key = ServerListKey(profileId = profileId, filter = filter)
        runCatching { loadPage(key = key, replacing = true) }
    }

    suspend fun refresh(refreshProjects: Boolean = true, listFilter: ServerListFilter? = null) {
        val targetFilter = listFilter ?: filter
        val keys = servers.entries.mapNotNull { (profileId, _) ->
            if (getStatus(profileId) == ConnectionStatus.Connected) {
                ServerListKey(profileId = profileId, filter = targetFilter)
            } else {
                null
            }
        }
        coroutineScope {
            for (key in keys) {
                launch { runCatching { loadPage(key = key, replacing = true, refreshProjects = refreshProjects) } }
            }
        }
    }

    suspend fun loadNextPage(key: ServerListKey) {
        loadPage(key = key, replacing = false)
    }

    suspend fun setSearch(text: String) {
        val term = text.trim()
        if (term == filter.search) return
        filter = filter.copy(search = term)
        refresh(refreshProjects = false)
    }

    suspend fun setSource(source: ServerListSource) {
        if (source.rawValue == filter.source) return
        filter = filter.copy(source = source.rawValue)
        refresh()
    }

    suspend fun setShowsArchived(isArchived: Boolean) {
        if (isArchived == filter.archived) return
        filter = filter.copy(archived = isArchived)
        refresh(refreshProjects = !isArchived)
    }

    fun toggleServerVisibility(profileId: String) {
        hiddenProfiles = if (hiddenProfiles.contains(profileId)) {
            hiddenProfiles - profileId
        } else {
            hiddenProfiles + profileId
        }
        persistStringSet(KEY_HIDDEN_SERVERS, hiddenProfiles)
    }

    fun toggleProjectCollapse(id: String) {
        collapsedProjects = if (collapsedProjects.contains(id)) {
            collapsedProjects - id
        } else {
            collapsedProjects + id
        }
        persistStringSet(KEY_COLLAPSED_PROJECTS, collapsedProjects)
    }

    fun isProjectCollapsed(section: ConversationSection): Boolean =
        collapsedProjects.contains(section.storageKey)

    fun recordResult(screen: ConversationScreen, serverId: String) {
        val root = screen.rootSessionId ?: return
        val info = screen.sessions[root] ?: return
        val turnId = info.lastTurnID ?: return
        val status = (if (screen.sessionId == root) screen.turns[turnId]?.status else null) ?: info.lastTurnStatus ?: return
        if (status != TurnStatus.Completed && status != TurnStatus.Failed && status != TurnStatus.Interrupted) return
        val existing = conversationResults[serverId]?.get(screen.conversationId)
        if (existing == status) return
        val updated = conversationResults.toMutableMap()
        val perServer = (updated[serverId] ?: emptyMap()).toMutableMap()
        perServer[screen.conversationId] = status
        updated[serverId] = perServer
        conversationResults = updated
    }

    fun removeCachedConversation(route: ConversationRoute) {
        val updated = pages.toMutableMap()
        for ((key, page) in pages) {
            if (serverIds[key.profileId] == route.serverId) {
                updated[key] = page.copy(rows = page.rows.filterNot { it.conversation.id == route.conversationId })
            }
        }
        pages = updated
    }

    fun getRecentProjects(profileId: String, executorId: String): List<Project> {
        val list = projects[ProjectKey(profileId, filter.source)]
            ?: projects[ProjectKey(profileId, ServerListSource.Local.rawValue)]
            ?: emptyList()
        return list.filter { it.executorID == executorId && it.directory.isNotEmpty() }
            .sortedByDescending { it.latestUpdatedAt }
            .take(5)
    }

    fun getNewConversationEnvironment(serverId: String): ConversationEnvironment? {
        val raw = prefs.getString("$KEY_ENV_PREFIX$serverId", null) ?: return null
        return runCatching { RuntimeJson.decodeFromString(ConversationEnvironment.serializer(), raw) }.getOrNull()
    }

    fun rememberNewConversationEnvironment(environment: ConversationEnvironment, serverId: String) {
        val raw = RuntimeJson.encodeToString(ConversationEnvironment.serializer(), environment)
        prefs.edit().putString("$KEY_ENV_PREFIX$serverId", raw).commit()
    }

    fun getSections(
        grouping: ConversationGrouping,
        nowMillis: Long = System.currentTimeMillis(),
    ): List<ConversationSection> {
        val rows = getConversationRows(filter)
        return when (grouping) {
            ConversationGrouping.Time -> buildTimeSections(rows, nowMillis)
            ConversationGrouping.Project -> buildProjectSections(rows)
        }
    }

    fun getConversationRows(targetFilter: ServerListFilter): List<ConversationRow> {
        val seen = HashMap<String, HashSet<ConversationID>>()
        val profileOrder = profiles.mapIndexed { idx, profile -> profile.id to idx }.toMap()
        val rows = mutableListOf<ConversationRow>()
        for (profile in visibleProfiles) {
            val serverId = serverIds[profile.id] ?: continue
            val key = ServerListKey(profileId = profile.id, filter = targetFilter)
            val serverProjects = projects[ProjectKey(profile.id, targetFilter.source)]
            val runningSet = serverStates[profile.id]?.running
            val serverSeen = seen.getOrPut(serverId) { HashSet() }
            for (entry in pages[key]?.rows ?: emptyList()) {
                if (!serverSeen.add(entry.conversation.id)) continue
                val settings = entry.conversation.executorSettings
                val executor = settings.defaultExecutorID?.ifEmpty { null } ?: "local"
                val directory = settings.workspaceDirectories?.get(executor)
                val matchedProject = serverProjects?.firstOrNull {
                    it.executorID == executor && it.directory == directory
                }
                val route = ConversationRoute.fromConversation(
                    serverId = serverId,
                    profileId = profile.id,
                    conversation = entry.conversation,
                    root = entry.rootSession,
                    projectName = matchedProject?.name?.takeIf { it.isNotEmpty() },
                )
                rows.add(
                    ConversationRow(
                        id = route,
                        serverName = profile.displayName,
                        entry = entry,
                        isRunning = runningSet?.contains(entry.conversation.id),
                        lastResult = conversationResults[serverId]?.get(entry.conversation.id),
                    ),
                )
            }
        }
        return rows.sortedWith { a, b ->
            val updatedA = a.entry.conversation.updatedAt ?: 0L
            val updatedB = b.entry.conversation.updatedAt ?: 0L
            if (updatedA != updatedB) return@sortedWith updatedB.compareTo(updatedA)
            if (a.profileId != b.profileId) {
                val idxA = profileOrder[a.profileId] ?: Int.MAX_VALUE
                val idxB = profileOrder[b.profileId] ?: Int.MAX_VALUE
                if (idxA != idxB) return@sortedWith idxA.compareTo(idxB)
            }
            b.id.conversationId.compareTo(a.id.conversationId)
        }
    }

    private fun buildTimeSections(rows: List<ConversationRow>, nowMillis: Long): List<ConversationSection> {
        val cal = Calendar.getInstance().apply {
            timeInMillis = nowMillis
            set(Calendar.HOUR_OF_DAY, 0)
            set(Calendar.MINUTE, 0)
            set(Calendar.SECOND, 0)
            set(Calendar.MILLISECOND, 0)
        }
        val todayStart = cal.timeInMillis
        val yesterdayStart = (cal.clone() as Calendar).apply { add(Calendar.DAY_OF_YEAR, -1) }.timeInMillis
        val dayOfWeek = cal.get(Calendar.DAY_OF_WEEK)
        val daysFromMonday = (dayOfWeek + 5) % 7
        val mondayStart = (cal.clone() as Calendar).apply { add(Calendar.DAY_OF_YEAR, -daysFromMonday) }.timeInMillis

        val groups = listOf(
            "今天" to todayStart,
            "昨天" to yesterdayStart,
            "本周" to mondayStart,
            "更早" to Long.MIN_VALUE,
        )
        val buckets = rows.groupBy { row ->
            val ts = row.entry.conversation.updatedAt ?: 0L
            groups.indexOfFirst { ts >= it.second }.takeIf { it >= 0 } ?: 3
        }
        return groups.indices.mapNotNull { idx ->
            val groupRows = buckets[idx] ?: return@mapNotNull null
            ConversationSection(
                id = ConversationSection.Id.Time(idx),
                title = groups[idx].first,
                detail = null,
                rows = groupRows,
            )
        }
    }

    private fun buildProjectSections(rows: List<ConversationRow>): List<ConversationSection> {
        val buckets = LinkedHashMap<ProjectBucketKey, MutableList<ConversationRow>>()
        for (row in rows) {
            val directory = row.id.workspaceDirectory.orEmpty()
            val bucketKey = ProjectBucketKey(
                profileId = row.profileId,
                executorId = if (directory.isEmpty()) "" else row.id.workspaceExecutorId,
                directory = directory,
            )
            buckets.getOrPut(bucketKey) { mutableListOf() }.add(row)
        }
        if (filter.search.isEmpty()) {
            for (profile in visibleProfiles) {
                val pKey = ProjectKey(profile.id, filter.source)
                for (project in projects[pKey] ?: emptyList()) {
                    if (project.directory.isEmpty() || project.hasConversations) continue
                    val bucketKey = ProjectBucketKey(profile.id, project.executorID, project.directory)
                    buckets.putIfAbsent(bucketKey, mutableListOf())
                }
            }
        }
        data class RankedSection(
            val section: ConversationSection,
            val timestamp: Long,
            val key: ProjectBucketKey,
        )
        return buckets.map { (key, sectionRows) ->
            val project = projects[ProjectKey(key.profileId, filter.source)]?.firstOrNull {
                it.directory == key.directory && it.executorID == key.executorId
            }
            val timestamp = project?.let { if (it.latestUpdatedAt == 0L) it.createdAt else it.latestUpdatedAt }
                ?: sectionRows.firstOrNull()?.entry?.conversation?.updatedAt
                ?: 0L
            val title = when {
                key.directory.isEmpty() -> "未归属"
                !project?.name.isNullOrEmpty() -> project!!.name
                else -> directoryName(key.directory)
            }
            val detail = profiles.firstOrNull { it.id == key.profileId }?.endpointName
            RankedSection(
                section = ConversationSection(
                    id = ConversationSection.Id.Project(key.profileId, key.executorId, key.directory),
                    title = title,
                    detail = detail,
                    rows = sectionRows,
                    project = project,
                ),
                timestamp = timestamp,
                key = key,
            )
        }.sortedWith { a, b ->
            val unassignedA = a.key.directory.isEmpty()
            val unassignedB = b.key.directory.isEmpty()
            if (unassignedA != unassignedB) return@sortedWith if (unassignedA) 1 else -1
            if (a.timestamp != b.timestamp) return@sortedWith b.timestamp.compareTo(a.timestamp)
            val byProfile = a.key.profileId.compareTo(b.key.profileId)
            if (byProfile != 0) return@sortedWith byProfile
            val byExec = a.key.executorId.compareTo(b.key.executorId)
            if (byExec != 0) return@sortedWith byExec
            a.key.directory.compareTo(b.key.directory)
        }.map { it.section }
    }

    private suspend fun reconcileConnections(scope: CoroutineScope) {
        // 1. 停止不在连接计划内或需要重建凭据/明文策略的连接。
        val desired = connectionProfiles
        val desiredIds = desired.map { it.id }.toSet()
        val endingIds = servers.keys.filter { !desiredIds.contains(it) || reconnectProfiles.contains(it) }
        val stopped = endingIds.mapNotNull { servers.remove(it) }
        reconnectProfiles.removeAll(endingIds.toSet())
        if (endingIds.isNotEmpty()) {
            serverStates = serverStates - endingIds.toSet()
        }
        if (stopped.isNotEmpty()) {
            stopConnections(stopped)
            poolSignal?.trySend(Unit)
            return
        }

        // 2. 读取加密令牌，为缺失的计划档案启动监控任务。
        for (profile in desired) {
            val existing = servers[profile.id]
            if (existing != null) {
                if (existing.relay != null && profile.endpoint is ServerEndpoint.World) {
                    existing.relay.updateTarget((profile.endpoint as ServerEndpoint.World).target)
                }
                continue
            }
            val token = tokens.get(profile.id)
            if (token.isNullOrEmpty()) {
                credentialsErrors = credentialsErrors + (profile.id to "无法读取本机保存的访问令牌，请重新填写。")
                continue
            }
            credentialsErrors = credentialsErrors - profile.id
            try {
                val transport = makeTransport(profile, token)
                val connection = RuntimeConnection(
                    transport = transport,
                    clientInfo = ClientInfo(name = "openvaala-android", version = BuildConfig.VERSION_NAME),
                )
                val relay = transport as? RelayTransport
                val isWorld = profile.endpoint is ServerEndpoint.World
                val entry = ServerEntry(connection = connection, relay = relay)
                servers[profile.id] = entry
                serverStates = serverStates + (profile.id to ServerSnapshot(status = ConnectionStatus.Connecting))
                connectionErrors = connectionErrors - profile.id
                reconnectProfiles.remove(profile.id)
                entry.job = scope.launch {
                    monitorServer(entry, isWorld = isWorld, profileId = profile.id)
                }
            } catch (_: Throwable) {
                connectionErrors = connectionErrors + profile.id
            }
        }
    }

    private suspend fun stopConnections(stopped: List<ServerEntry>) {
        coroutineScope {
            for (entry in stopped) {
                launch {
                    if (entry.connection.status.value == ConnectionStatus.Connected) {
                        coroutineScope {
                            for (method in listOf(RuntimeMethods.conversationRunningUnsubscribe, RuntimeMethods.terminalUnsubscribe)) {
                                launch {
                                    withTimeoutOrNull(1_000L) { runCatching { entry.connection.call(method, EmptyParams) } }
                                }
                            }
                        }
                    }
                    entry.job?.cancelAndJoin()
                }
            }
        }
    }

    private suspend fun monitorServer(entry: ServerEntry, isWorld: Boolean, profileId: String) {
        val events = entry.connection.listen(NotificationScope.Server)
        coroutineScope {
            val runner = launch(Dispatchers.Default) { entry.connection.run() }
            var runningJob: Job? = null
            var terminalsJob: Job? = null
            var refreshJob: Job? = null
            var worldStatusJob: Job? = null
            try {
                for (event in events) {
                    if (servers[profileId] !== entry) break
                    when (event) {
                        is ConnectionEvent.StatusChanged -> {
                            val epoch = UUID.randomUUID().toString()
                            entry.epoch = epoch
                            serverStates = serverStates + (profileId to ServerSnapshot(status = event.status))
                            runningJob?.cancelAndJoin()
                            terminalsJob?.cancelAndJoin()
                            refreshJob?.cancelAndJoin()
                            worldStatusJob?.cancelAndJoin()
                            runningJob = null
                            terminalsJob = null
                            refreshJob = null
                            worldStatusJob = null
                            if (servers[profileId] !== entry) break
                            if (event.status == ConnectionStatus.Connected) {
                                val id = entry.connection.serverId.value
                                val route = entry.relay?.route?.value
                                if (id != null) {
                                    val previous = serverIds[profileId]
                                    if (previous != null && previous != id) {
                                        if (pendingFirstSubmissions[previous]?.route?.profileId == profileId) {
                                            pendingFirstSubmissions.remove(previous)
                                        }
                                        pages = pages.filterKeys { it.profileId != profileId }
                                        projects = projects.filterKeys { it.profileId != profileId }
                                    }
                                    serverIds = serverIds + (profileId to id)
                                }
                                serverStates = serverStates + (profileId to ServerSnapshot(
                                    status = ConnectionStatus.Connected,
                                    worldRoute = route,
                                    connectedEpoch = event.connectedEpoch,
                                ))
                                runningJob = launch { subscribeRunning(entry, profileId, epoch) }
                                terminalsJob = launch { subscribeTerminals(entry, profileId, epoch, event.connectedEpoch ?: return@launch) }
                                val key = ServerListKey(profileId = profileId, filter = filter)
                                refreshJob = launch { runCatching { loadPage(key = key, replacing = true) } }
                                if (isWorld) {
                                    val revision = worldTargetRevisions[profileId]
                                    worldStatusJob = launch {
                                        refreshWorldTarget(entry, profileId, epoch, revision)
                                    }
                                }
                            }
                        }
                        is ConnectionEvent.Notification -> {
                            when (val n = event.notification) {
                                is ServerNotification.ConversationRunningChanged -> {
                                    val current = serverStates[profileId] ?: ServerSnapshot()
                                    serverStates = serverStates + (
                                        profileId to current.copy(running = (n.params.conversationIDs ?: emptyList()).toSet())
                                    )
                                }
                                is ServerNotification.ConversationRunningClosed -> {
                                    val current = serverStates[profileId] ?: ServerSnapshot()
                                    serverStates = serverStates + (profileId to current.copy(running = null))
                                    runningJob?.cancelAndJoin()
                                    if (servers[profileId] === entry) {
                                        val epoch = entry.epoch
                                        runningJob = launch { subscribeRunning(entry, profileId, epoch) }
                                    }
                                }
                                is ServerNotification.TerminalListChanged -> {
                                    val snapshot = serverStates[profileId] ?: continue
                                    if (snapshot.status != ConnectionStatus.Connected) continue
                                    serverStates = serverStates + (profileId to snapshot.copy(terminals = n.params.terminals.orEmpty()))
                                }
                                is ServerNotification.TerminalListClosed -> {
                                    val snapshot = serverStates[profileId] ?: continue
                                    if (snapshot.status != ConnectionStatus.Connected) continue
                                    serverStates = serverStates + (profileId to snapshot.copy(terminals = null))
                                    terminalsJob?.cancelAndJoin()
                                    if (servers[profileId] === entry) {
                                        val epoch = entry.epoch
                                        val connectionEpoch = getConnectedEpoch(profileId) ?: continue
                                        terminalsJob = launch { subscribeTerminals(entry, profileId, epoch, connectionEpoch) }
                                    }
                                }
                                else -> Unit
                            }
                        }
                    }
                }
            } finally {
                events.cancel()
                withContext(NonCancellable) {
                    runningJob?.cancelAndJoin()
                    terminalsJob?.cancelAndJoin()
                    refreshJob?.cancelAndJoin()
                    worldStatusJob?.cancelAndJoin()
                    runner.cancelAndJoin()
                }
            }
        }
    }

    private suspend fun subscribeRunning(entry: ServerEntry, profileId: String, epoch: String) {
        var backoffSeconds = 1L
        while (servers[profileId] === entry && entry.epoch == epoch) {
            try {
                val result = entry.connection.call(RuntimeMethods.conversationRunningSubscribe, EmptyParams)
                if (servers[profileId] !== entry || entry.epoch != epoch) return
                val current = serverStates[profileId]
                if (current != null && current.running == null) {
                    serverStates = serverStates + (
                        profileId to current.copy(running = (result.conversationIDs ?: emptyList()).toSet())
                    )
                }
                return
            } catch (e: CancellationException) {
                throw e
            } catch (_: Throwable) {
                delay(backoffSeconds * 1_000L)
                backoffSeconds = minOf(backoffSeconds * 2L, 10L)
            }
        }
    }

    // 获取终端初始名单，失败时独立退避重试。
    private suspend fun subscribeTerminals(entry: ServerEntry, profileId: String, epoch: String, connectionEpoch: Long) {
        // 1. 在这次连接内请求整表，已有通知整表时保留通知结果。
        var backoffSeconds = 1L
        while (servers[profileId] === entry && entry.epoch == epoch &&
            entry.connection.status.value == ConnectionStatus.Connected
        ) {
            try {
                val result = entry.connection.call(RuntimeMethods.terminalSubscribe, EmptyParams, connectionEpoch)
                if (servers[profileId] !== entry || entry.epoch != epoch ||
                    entry.connection.status.value != ConnectionStatus.Connected
                ) return
                val snapshot = serverStates[profileId] ?: return
                if (snapshot.terminals == null) {
                    serverStates = serverStates + (profileId to snapshot.copy(terminals = result.terminals.orEmpty()))
                }
                return
            } catch (e: CancellationException) {
                throw e
            } catch (_: Exception) {
                delay(backoffSeconds * 1_000L)
                backoffSeconds = minOf(backoffSeconds * 2L, 10L)
            }
        }
    }

    private suspend fun refreshWorldTarget(
        entry: ServerEntry,
        profileId: String,
        epoch: String,
        revision: String?,
    ) {
        val status = runCatching {
            entry.connection.call(RuntimeMethods.worldGetStatus, EmptyParams)
        }.getOrNull() ?: return
        if (servers[profileId] !== entry || entry.epoch != epoch) return
        if (worldTargetRevisions[profileId] != revision) return
        val index = profiles.indexOfFirst { it.id == profileId }
        if (index == -1) return
        val currentProfile = profiles[index]
        val previous = (currentProfile.endpoint as? ServerEndpoint.World)?.target ?: return
        val link = status.remoteAccessURL ?: return
        val parsedTarget = runCatching { WorldTarget.parse(link).first }.getOrNull() ?: return
        if (!parsedTarget.publicKey.contentEquals(previous.publicKey) || parsedTarget == previous) return

        val updatedProfile = ServerProfile(
            worldTarget = parsedTarget,
            name = currentProfile.name,
            allowsLocalPlaintext = currentProfile.allowsLocalPlaintext,
        )
        val next = profiles.toMutableList()
        next[index] = updatedProfile
        profiles = next
        persistProfiles()
        entry.relay?.updateTarget(parsedTarget)
    }

    private suspend fun loadPage(
        key: ServerListKey,
        replacing: Boolean,
        refreshProjects: Boolean = true,
    ) {
        val entry = servers[key.profileId] ?: return
        if (getStatus(key.profileId) != ConnectionStatus.Connected) return
        val page = pages[key] ?: ConversationPages()
        if (!replacing && (page.requestId != null || (page.hasLoaded && page.nextCursor == null))) return
        val requestId = UUID.randomUUID().toString()
        val epoch = entry.epoch
        pages = pages + (key to page.copy(requestId = requestId, error = null))
        try {
            val params = ListConversationsParams(
                searchTerm = key.filter.search.ifEmpty { null },
                source = key.filter.source,
                order = Order(by = OrderBy.UpdatedAt, direction = Direction.Desc),
                cursor = if (replacing) null else page.nextCursor,
                limit = 50L,
                archived = key.filter.archived,
            )
            val shouldLoadProjects = replacing && refreshProjects && !key.filter.archived
            val (result, projectCatalog) = coroutineScope {
                val projectsDeferred = if (shouldLoadProjects) {
                    async {
                        runCatching {
                            entry.connection.call(
                                RuntimeMethods.projectList,
                                ListProjectsParams(source = key.filter.source),
                            )
                        }.getOrNull()
                    }
                } else {
                    null
                }
                val convResult = entry.connection.call(RuntimeMethods.conversationList, params)
                convResult to projectsDeferred?.await()
            }
            if (pages[key]?.requestId != requestId || servers[key.profileId]?.epoch != epoch) return
            val mergedRows = if (replacing) mutableListOf() else page.rows.toMutableList()
            val seen = mergedRows.map { it.conversation.id }.toHashSet()
            for (row in result.conversations ?: emptyList()) {
                if (seen.add(row.conversation.id)) mergedRows.add(row)
            }
            pages = pages + (
                key to ConversationPages(
                    rows = mergedRows,
                    nextCursor = result.nextCursor,
                    error = null,
                    requestId = null,
                    hasLoaded = true,
                )
            )
            if (projectCatalog != null && servers[key.profileId]?.epoch == epoch) {
                val pKey = ProjectKey(key.profileId, key.filter.source)
                projects = projects + (pKey to (projectCatalog.projects ?: emptyList()))
            }
        } catch (e: CancellationException) {
            if (pages[key]?.requestId == requestId) {
                pages = pages + (key to (pages[key] ?: page).copy(requestId = null))
            }
            throw e
        } catch (e: Throwable) {
            if (pages[key]?.requestId == requestId && servers[key.profileId]?.epoch == epoch) {
                pages = pages + (
                    key to (pages[key] ?: page).copy(
                        requestId = null,
                        error = e.message ?: "读取对话列表失败",
                    )
                )
            }
            throw e
        }
    }

    private fun persistProfiles() {
        val encoded = RuntimeJson.encodeToString(ListSerializer(ServerProfile.Serializer), profiles)
        prefs.edit().putString(KEY_PROFILES, encoded).commit()
    }

    private fun persistStringSet(key: String, values: Set<String>) {
        val encoded = RuntimeJson.encodeToString(SetSerializer(String.serializer()), values)
        prefs.edit().putString(key, encoded).commit()
    }

    private fun decodeStringSet(raw: String?): Set<String> {
        if (raw.isNullOrEmpty()) return emptySet()
        return runCatching {
            RuntimeJson.decodeFromString(SetSerializer(String.serializer()), raw)
        }.getOrDefault(emptySet())
    }

    private data class ProjectKey(val profileId: String, val source: String?)

    private data class ProjectBucketKey(val profileId: String, val executorId: String, val directory: String)

    private data class ServerSnapshot(
        val status: ConnectionStatus = ConnectionStatus.Connecting,
        val worldRoute: WorldRoute? = null,
        val running: Set<ConversationID>? = null,
        val terminals: List<TerminalItem>? = null,
        val connectedEpoch: Long? = null,
    )

    private class ServerEntry(
        val connection: RuntimeConnection,
        val relay: RelayTransport?,
        var job: Job? = null,
        var epoch: String = UUID.randomUUID().toString(),
    )

    companion object {
        const val DEFAULT_PREFS_NAME = "server_library"
        private const val MAX_CONNECTIONS = 3
        private const val KEY_PROFILES = "serverProfiles"
        private const val KEY_SELECTION = "selectedServerProfile"
        private const val KEY_HIDDEN_SERVERS = "hiddenDrawerServers"
        private const val KEY_COLLAPSED_PROJECTS = "collapsedDrawerProjects"
        private const val KEY_LAST_ROUTE = "lastConversationRoute"
        private const val KEY_ENV_PREFIX = "newConversationEnvironment."
        private const val KEY_APPEARANCE = "appearance.mode"
        private const val KEY_BODY_FONT = "appearance.bodyFont"
        private const val KEY_HEADING_FONT = "appearance.headingFont"
    }
}
