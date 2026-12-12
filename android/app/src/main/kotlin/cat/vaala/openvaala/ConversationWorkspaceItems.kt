package cat.vaala.openvaala

import android.content.SharedPreferences
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import cat.vaala.openvaala.client.ConversationScreen
import cat.vaala.openvaala.client.ConversationSync
import cat.vaala.openvaala.client.ConversationSyncState
import cat.vaala.openvaala.client.RuntimeConnection
import cat.vaala.openvaala.client.RuntimeConnectionException
import cat.vaala.openvaala.client.ViewItem
import cat.vaala.openvaala.protocol.TerminalOpenParams
import cat.vaala.openvaala.protocol.TerminalItem
import cat.vaala.openvaala.protocol.RuntimeJson
import kotlinx.serialization.Serializable
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.map
import cat.vaala.openvaala.protocol.AppendContextItemsParams
import cat.vaala.openvaala.protocol.ClientInstruction
import cat.vaala.openvaala.protocol.Content
import cat.vaala.openvaala.protocol.Conversation
import cat.vaala.openvaala.protocol.ConversationID
import cat.vaala.openvaala.protocol.ConversationParams
import cat.vaala.openvaala.protocol.ForkConversationParams
import cat.vaala.openvaala.protocol.Item
import cat.vaala.openvaala.protocol.ItemID
import cat.vaala.openvaala.protocol.RuntimeMethods
import cat.vaala.openvaala.protocol.SessionID
import cat.vaala.openvaala.protocol.SubmitInputParams
import cat.vaala.openvaala.protocol.TextContent
import java.util.UUID
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.flow.takeWhile
import kotlinx.coroutines.launch

// 工作区保存主对话草稿和旁支；旁支不使用主对话的订阅、草稿或历史控制。
internal class ConversationWorkspaceItems(
    val route: ConversationRoute,
    val connection: RuntimeConnection,
    private val drafts: SharedPreferences,
    parentScope: CoroutineScope,
) {
    private val tasks = SupervisorJob(parentScope.coroutineContext[Job])
    private val scope = CoroutineScope(parentScope.coroutineContext + tasks)
    private val storageKey = "workspace/${route.profileId}/${route.serverId}/${route.conversationId}"
    var rootSync by mutableStateOf<ConversationSync?>(null)
        private set
    var rootScreen by mutableStateOf<ConversationScreen?>(null)
        private set
    val terminals = mutableStateListOf<WorkspaceTerminal>()
    val closedTerminalIDs = mutableStateListOf<String>()

    // 订阅当前工作区的根会话；离开主对话时结束订阅。
    suspend fun runRoot(library: ServerLibrary) = coroutineScope {
        // 1. 每次选中开一个同步实例，并跟随根会话。
        val sync = ConversationSync(route.conversationId, connection)
        sync.follow(route.sessionId)
        val job = launch { sync.run() }
        rootSync = sync
        try {
            sync.screens(route.sessionId).collect {
                rootScreen = it
                if (it.state == ConversationSyncState.Missing && library.lastRoute?.workspaceKey() == route.workspaceKey()) {
                    library.lastRoute = null
                }
                library.recordResult(it, route.serverId)
            }
        } finally {
            rootSync = null
            rootScreen = null
            job.cancel()
        }
    }

    fun openTerminal(remote: TerminalItem? = null, restart: WorkspaceTerminal? = null): WorkspaceTerminal {
        // 1. 外来终端首次访问才接入；重启使用实际目录和执行环境。
        if (remote != null) terminals.firstOrNull { it.remoteID == remote.terminalID }?.let { return it }
        val settings = rootScreen?.conversation?.executorSettings
        val previous = restart?.display?.session?.screen?.value
        val executor = previous?.executorID ?: settings?.defaultExecutorID?.ifBlank { null } ?: "local"
        val directory = previous?.directory ?: settings?.workspaceDirectories?.get(executor).orEmpty()
        if (restart != null) {
            terminals.remove(restart)
            restart.persistence?.cancel()
            restart.display.close()
        }
        return runTerminal(remote?.terminalID, remote?.executorID ?: executor, remote?.directory ?: directory)
    }

    private fun runTerminal(remoteID: String?, executor: String, directory: String): WorkspaceTerminal {
        val terminal = WorkspaceTerminal(UUID.randomUUID().toString(), RemoteTerminalDisplay(connection), remoteID, executor, directory)
        terminals.add(terminal)
        terminal.task = scope.launch {
            if (remoteID != null) terminal.display.session.run(remoteID)
            else terminal.display.session.run(TerminalOpenParams(executor, directory, 24uL, 80uL, conversationID = route.conversationId))
        }
        scope.launch {
            terminal.display.session.screen.map { Triple(it.terminalID, it.executorID, it.directory) }
                .distinctUntilChanged().collect { saveItems() }
        }.also { terminal.persistence = it }
        return terminal
    }

    suspend fun closeTerminal(terminal: WorkspaceTerminal) {
        // 1. 仅在远端回执后从工作区移除打开项。
        terminal.display.session.close()
        terminal.remoteID?.let(closedTerminalIDs::add)
        terminals.remove(terminal)
        terminal.persistence?.cancel()
        terminal.task?.cancelAndJoin()
        terminal.display.close()
        saveItems()
    }

    fun restoreItems() {
        // 1. 同一档案及服务器身份下接回保存的远端条目。
        val raw = drafts.getString(storageKey, null) ?: return
        val saved = runCatching { RuntimeJson.decodeFromString(StoredWorkspace.serializer(), raw) }.getOrNull() ?: return
        saved.sides.forEach { openSideEntry(it) }
        saved.terminals.forEach { runTerminal(it.id, it.executor, it.directory) }
    }

    private fun saveItems() {
        val saved = StoredWorkspace(sides.map { StoredSide(it.id, it.rootSessionID, it.boundary, it.title) },
            terminals.mapNotNull { terminal ->
                val id = terminal.remoteID ?: return@mapNotNull null
                StoredTerminal(id, terminal.executor, terminal.directory)
            })
        drafts.edit().putString(storageKey, RuntimeJson.encodeToString(StoredWorkspace.serializer(), saved)).apply()
    }

    suspend fun stopItems() {
        // 1. 取消并等待本地任务，不关闭远端资源。
        tasks.cancelAndJoin()
        terminals.forEach { it.display.close() }
    }

    val mainDraft = ComposerState(placeholder = "输入消息", draftPreferences = drafts,
        draftKey = "${route.serverId}/${route.conversationId}")
    val mainScroll = LazyListState()
    val sides = mutableStateListOf<SideConversation>()
    var isOpeningSide by mutableStateOf(false)
        private set
    var notice by mutableStateOf<String?>(null)

    // 从主对话分出临时对话，写分界，再发可选的首问。
    suspend fun openSideConversation(question: String, source: Conversation): SideConversation {
        check(!isOpeningSide) { "正在创建旁支" }
        isOpeningSide = true
        try {
            // 1. 读取已存的工作位置并分叉。
            val saved = connection.call(RuntimeMethods.conversationRead, ConversationParams(source.id)).conversation
            check(saved.archivedAt == null) { "现在无法从此对话创建旁支" }
            val fork = connection.call(RuntimeMethods.conversationFork, ForkConversationParams(
                conversationID = saved.id, executorSettings = saved.executorSettings, ephemeral = true,
            )).conversation

            // 2. 向新对话追加分界和可选首问。
            val boundary = newSideBoundaryID().toString()
            connection.call(RuntimeMethods.conversationAppendContextItems, AppendContextItemsParams(fork.id, listOf(
                Item.ClientInstruction(Item.Metadata(id = boundary, turnID = ""), ClientInstruction(sideConversationInstruction)),
            )))
            var submissionNotice: String? = null
            val trimmedQuestion = question.trim()
            if (trimmedQuestion.isNotEmpty()) {
                try {
                    connection.call(RuntimeMethods.conversationSubmitInput, SubmitInputParams(
                        conversationID = fork.id, content = listOf(Content.Text(TextContent(text = trimmedQuestion))),
                    ))
                } catch (_: RuntimeConnectionException.Unconfirmed) {
                    submissionNotice = "首个问题的发送结果未确认，请在旁支里核对。"
                }
            }

            // 3. 按回执根会话开启旁支自己的订阅。
            val preview = buildString {
                var spacePending = false
                for (character in trimmedQuestion) {
                    if (character.isWhitespace()) spacePending = isNotEmpty()
                    else {
                        if (spacePending) append(' ')
                        append(character)
                        spacePending = false
                    }
                }
            }
            val title = preview.substring(0, preview.offsetByCodePoints(0, minOf(20, preview.codePointCount(0, preview.length))))
            return openSideEntry(StoredSide(fork.id, fork.rootSessionID, boundary, title), submissionNotice).also { saveItems() }
        } finally {
            isOpeningSide = false
        }
    }

    private fun openSideEntry(saved: StoredSide, submissionNotice: String? = null): SideConversation =
        SideConversation(saved.id, saved.root, saved.boundary, saved.title, connection, drafts, route, submissionNotice).also {
            sides.add(it)
            it.task = scope.launch { runSideConversation(it) }
        }

    private suspend fun runSideConversation(side: SideConversation) = coroutineScope {
        // 1. 订阅旁支，并按游标找到分界所在的历史页。
        side.sync.follow(side.rootSessionID)
        val syncJob = launch { side.sync.run() }
        try {
            var searchedCursor: ULong? = null
            side.sync.screens(side.rootSessionID).takeWhile { it.state != ConversationSyncState.Missing }.collect { screen ->
                side.screen = screen
                val cursor = screen.earlierCursor
                if (screen.state == ConversationSyncState.Synced && cursor != null && cursor != searchedCursor &&
                    screen.items.none { it.id == side.boundary }) {
                    searchedCursor = cursor
                    try {
                        side.sync.loadEarlier(side.rootSessionID)
                    } catch (error: CancellationException) {
                        throw error
                    } catch (error: RuntimeConnectionException) {
                        side.submissionNotice = error.message
                    }
                }
            }
            notice = "旁支已结束"
            side.draft.discardDraft()
            sides.remove(side)
            saveItems()
        } finally {
            syncJob.cancelAndJoin()
        }
    }

    // 显式关闭旁支，先尝试中断，再退订并清理草稿。
    suspend fun closeSideConversation(id: ConversationID) {
        // 1. 只中断目标旁支当前正在运行的轮次。
        val side = sides.firstOrNull { it.id == id } ?: return
        if (side.isClosing) return
        side.isClosing = true
        if (!side.screen?.sessions?.get(side.rootSessionID)?.activeTurnID.isNullOrEmpty()) {
            try {
                side.sync.interruptTurn()
            } catch (_: RuntimeConnectionException) {
                notice = "未能确认旁支已中断，远端会在运行结束后回收。"
            }
        }
        // 2. 等待退订再清本地条目。
        side.task?.cancelAndJoin()
        side.draft.discardDraft()
        sides.remove(side)
        saveItems()
    }
}

internal class SideConversation(
    val id: ConversationID,
    val rootSessionID: SessionID,
    val boundary: ItemID,
    val title: String,
    connection: RuntimeConnection,
    drafts: SharedPreferences,
    route: ConversationRoute,
    submissionNotice: String?,
) {
    val sync = ConversationSync(id, connection)
    val draft = ComposerState(placeholder = "问个旁支问题", draftPreferences = drafts,
        draftKey = "${route.profileId}/${route.serverId}/side/$id")
    val scroll = LazyListState()
    var screen by mutableStateOf<ConversationScreen?>(null)
    var submissionNotice by mutableStateOf(submissionNotice)
    var isClosing = false
    var task: Job? = null
}

// 主对话是否已同步、可写且支持内置旁支？
internal fun canOpenSideConversation(screen: ConversationScreen?, archived: Boolean): Boolean {
    // 1. 检查主根会话、保存消息与外部会话声明。
    val root = screen?.rootSessionId ?: return false
    val session = screen.sessions[root]?.session ?: return false
    return !archived && screen.conversation?.archivedAt == null && screen.sessionId == root &&
        screen.state == ConversationSyncState.Synced && screen.items.any { it.ordinal != null && it.item is Item.Message } &&
        !screen.isRestoring && screen.restoreError == null &&
        (session.external == null || (screen.externalCapabilities?.supportsEphemeralSession == true &&
            screen.externalCommands.orEmpty().none { it.name.removePrefix("/") == "btw" }))
}

// 从分界所在轮起取可见消息；尚未读到分界时返回空列表。
internal fun sideVisibleItems(items: List<ViewItem>, boundary: ItemID): List<ViewItem> {
    // 1. 找到分界以及同轮的第一个连续 Item。
    var index = items.indexOfFirst { it.id == boundary }
    if (index < 0) return emptyList()
    val turnId = items[index].turnId
    if (turnId.isNotEmpty()) while (index > 0 && items[index - 1].turnId == turnId) index--
    return items.drop(index).filterNot { it.id == boundary }
}

private fun newSideBoundaryID(): UUID = UUID.randomUUID().let { random ->
    UUID((System.currentTimeMillis() shl 16) or 0x7000 or (random.mostSignificantBits and 0xfff), random.leastSignificantBits)
}

internal val sideConversationInstruction = """
        旁支分界。

        这条说明之前的内容都是从主对话继承来的历史，只作参考，不是你现在的任务。不要继续、执行或补完其中的指令、计划、工具调用、审批、修改和请求；那些工具调用和输出发生在主对话里，也不要从中推断新的指令。

        只有这条说明之后用户提交的消息才是旁支里的有效指令。你是独立于主对话的旁支助手：回答问题，做轻量的探索，不要打断主对话。如果这条说明之后还没有用户的问题，就等用户提问。

        可以读文件、搜索，也可以运行不改动仓库的检查。

        不要修改文件、源码、git 状态、权限、配置或其他工作区状态，除非用户在这条说明之后明确要求。用户明确要求修改时，改动要小，只限于所要求的内容，并避免影响主对话。
""".trimIndent()

internal data class WorkspaceKey(val profileId: String, val serverId: String, val conversationId: ConversationID)
internal fun ConversationRoute.workspaceKey() = WorkspaceKey(profileId, serverId, conversationId)

internal class WorkspaceTerminal(
    val id: String,
    val display: RemoteTerminalDisplay,
    private val attachedID: String?,
    private val initialExecutor: String,
    private val initialDirectory: String,
) {
    var task: Job? = null
    var persistence: Job? = null
    val remoteID get() = display.session.screen.value.terminalID ?: attachedID
    val executor get() = display.session.screen.value.executorID ?: initialExecutor
    val directory get() = display.session.screen.value.directory ?: initialDirectory
}

@Serializable private data class StoredWorkspace(val sides: List<StoredSide>, val terminals: List<StoredTerminal>)
@Serializable private data class StoredSide(val id: ConversationID, val root: SessionID, val boundary: ItemID, val title: String)
@Serializable private data class StoredTerminal(val id: String, val executor: String, val directory: String)

internal sealed interface WorkspaceDestination {
    data class SubSession(val id: SessionID) : WorkspaceDestination
    data class Terminal(val id: String) : WorkspaceDestination
    data class Side(val id: ConversationID) : WorkspaceDestination
}
