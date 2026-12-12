package cat.vaala.openvaala.client

import cat.vaala.openvaala.protocol.AgentToolProgress
import cat.vaala.openvaala.protocol.Content
import cat.vaala.openvaala.protocol.Conversation
import cat.vaala.openvaala.protocol.ConversationID
import cat.vaala.openvaala.protocol.ConversationParams
import cat.vaala.openvaala.protocol.Direction
import cat.vaala.openvaala.protocol.ExternalCapabilities
import cat.vaala.openvaala.protocol.ExternalCommand
import cat.vaala.openvaala.protocol.ExternalOptionSelection
import cat.vaala.openvaala.protocol.ExternalOptions
import cat.vaala.openvaala.protocol.ExecutorSettings
import cat.vaala.openvaala.protocol.FileRef
import cat.vaala.openvaala.protocol.GetTurnsParams
import cat.vaala.openvaala.protocol.InputID
import cat.vaala.openvaala.protocol.InterruptTurnWithInputParams
import cat.vaala.openvaala.protocol.Item
import cat.vaala.openvaala.protocol.ItemEventParams
import cat.vaala.openvaala.protocol.ItemID
import cat.vaala.openvaala.protocol.ListItemsParams
import cat.vaala.openvaala.protocol.LoggedItem
import cat.vaala.openvaala.protocol.ModelCallID
import cat.vaala.openvaala.protocol.ModelSelection
import cat.vaala.openvaala.protocol.OpenConversationParams
import cat.vaala.openvaala.protocol.Ordinal
import cat.vaala.openvaala.protocol.RuntimeMethods
import cat.vaala.openvaala.protocol.ServerNotification
import cat.vaala.openvaala.protocol.SessionContextUsage
import cat.vaala.openvaala.protocol.SessionID
import cat.vaala.openvaala.protocol.SessionInputMode
import cat.vaala.openvaala.protocol.SessionParams
import cat.vaala.openvaala.protocol.SessionPendingInputs
import cat.vaala.openvaala.protocol.SessionRuntimeInfo
import cat.vaala.openvaala.protocol.SetExecutorSettingsParams
import cat.vaala.openvaala.protocol.SetSessionOptionParams
import cat.vaala.openvaala.protocol.SetSessionModelParams
import cat.vaala.openvaala.protocol.SteerInputParams
import cat.vaala.openvaala.protocol.SubmitInputParams
import cat.vaala.openvaala.protocol.SubscribeConversationResult
import cat.vaala.openvaala.protocol.SubscribeSessionResult
import cat.vaala.openvaala.protocol.SubscriptionKind
import cat.vaala.openvaala.protocol.TurnID
import cat.vaala.openvaala.protocol.TurnStatus
import cat.vaala.openvaala.protocol.WithdrawInputParams
import java.util.UUID
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Deferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.async
import kotlinx.coroutines.cancel
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.delay
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.flow
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

sealed interface ConversationSyncState {
    data object Syncing : ConversationSyncState
    data object Synced : ConversationSyncState
    data object Missing : ConversationSyncState
    data class Failed(val message: String) : ConversationSyncState
}

// TurnView 保存订阅所见的一轮状态，终态未保存时 status 为空。
data class TurnView(
    val status: TurnStatus?,
    val finalModelCallId: ModelCallID? = null,
    val error: String? = null,
    val inputTokens: Long = 0L,
    val outputTokens: Long = 0L,
)

// ConversationScreen 是对话和指定 Session 的只读画面，null sessionId 表示还未打开根会话。
data class ConversationScreen(
    val conversationId: ConversationID,
    val rootSessionId: SessionID?,
    val sessionId: SessionID?,
    val title: String,
    val conversation: Conversation?,
    val sessions: Map<SessionID, SessionRuntimeInfo>,
    val state: ConversationSyncState,
    val items: List<ViewItem>,
    // 增量只更新正文，不改变行的分组、配对与位置。
    val itemStructureId: String,
    val lastDeliveredOrdinal: Ordinal,
    val earlierCursor: Ordinal?,
    val pageSeams: Set<ItemID>,
    val pendingInputs: SessionPendingInputs,
    val turns: Map<TurnID, TurnView>,
    val toolProgress: Map<String, AgentToolProgress>,
    val externalOptions: ExternalOptions?,
    val externalCapabilities: ExternalCapabilities?,
    val externalCommands: List<ExternalCommand>?,
    val isRestoring: Boolean,
    val restoreError: String?,
)

// ConversationSync 保存同一对话的订阅以及每个已跟随 Session 的历史。
class ConversationSync internal constructor(
    val conversationId: ConversationID,
    private val connection: RuntimeConnection,
    private val observesConversation: Boolean,
    initialRootSessionId: SessionID?,
    initialTitle: String,
    initialSession: SessionRuntimeInfo?,
    private val waitForDeltaBatch: suspend () -> Unit,
) {
    constructor(conversationId: ConversationID, connection: RuntimeConnection) : this(
        conversationId = conversationId,
        connection = connection,
        observesConversation = true,
        initialRootSessionId = null,
        initialTitle = "",
        initialSession = null,
        waitForDeltaBatch = { delay(50) },
    )

    // 子会话只拥有自己的内容订阅，和主页共用一条连接。
    constructor(
        conversationId: ConversationID,
        connection: RuntimeConnection,
        rootSessionId: SessionID,
        title: String,
        session: SessionRuntimeInfo,
    ) : this(
        conversationId = conversationId,
        connection = connection,
        observesConversation = false,
        initialRootSessionId = rootSessionId,
        initialTitle = title,
        initialSession = session,
        waitForDeltaBatch = { delay(50) },
    )

    internal constructor(
        conversationId: ConversationID,
        connection: RuntimeConnection,
        waitForDeltaBatch: suspend () -> Unit,
    ) : this(
        conversationId = conversationId,
        connection = connection,
        observesConversation = true,
        initialRootSessionId = null,
        initialTitle = "",
        initialSession = null,
        waitForDeltaBatch = waitForDeltaBatch,
    )

    private val serial = Dispatchers.Default.limitedParallelism(1)
    private var runScope: CoroutineScope? = null
    private var isRunning = false
    private var connectionStatus = ConnectionStatus.Disconnected
    private var rootSessionId: SessionID? = initialRootSessionId
    private var followedSessionId: SessionID? = null
    private var title: String = initialTitle
    private var conversation: Conversation? = null
    private val sessions = LinkedHashMap<SessionID, SessionRuntimeInfo>().apply {
        if (initialSession != null) put(initialSession.session.id, initialSession)
    }
    private val histories = LinkedHashMap<SessionID, SessionHistory>()
    private var state: ConversationSyncState = ConversationSyncState.Syncing
    private var generation: ULong = 0uL
    private var syncDeferred: Deferred<Unit>? = null
    private val stagedNotifications = mutableListOf<ServerNotification>()
    private var conversationSubscribed = false
    private var conversationSnapshotReady = false
    private var subscribedSessionId: SessionID? = null
    private var sessionSnapshotReady = false
    private val pagingGeneration = HashMap<SessionID, ULong>()
    private var deltaScreenJob: Job? = null
    private var hasUnpublishedDeltas = false
    private val screenListeners = LinkedHashMap<String, ScreenListener>()

    // run 跟随连接状态和对话通知，取消时作废同步并退订。
    suspend fun run() {
        val started = withContext(serial) {
            if (isRunning) false else {
                isRunning = true
                runScope = CoroutineScope(SupervisorJob() + serial)
                true
            }
        }
        if (!started) return

        // 1. 在任何打开请求之前登记通知消费者。
        val events = connection.listen(NotificationScope.Conversation(conversationId))
        try {
            for (event in events) {
                withContext(serial) {
                    when (event) {
                        is ConnectionEvent.StatusChanged -> handleConnectionStatusLocked(event.status)
                        is ConnectionEvent.Notification -> handleNotificationLocked(event.notification)
                    }
                }
            }
        } finally {
            events.cancel()
            // 2. 停止接收后作废旧结果，等同步和画面任务结束，再向连接发送退订。
            withContext(NonCancellable) {
                val (syncToWait, deltaToWait, sessionToUnsub, unsubConversation, scopeToCancel) = withContext(serial) {
                    connectionStatus = ConnectionStatus.Disconnected
                    generation += 1uL
                    val sync = syncDeferred.also { syncDeferred = null }
                    val delta = deltaScreenJob.also { deltaScreenJob = null }
                    sync?.cancel()
                    delta?.cancel()
                    flushDeltaScreenLocked()
                    stagedNotifications.clear()
                    val sId = subscribedSessionId
                    val unsubConv = conversationSubscribed
                    val scope = runScope.also { runScope = null }
                    CleanupSnapshot(sync, delta, sId, unsubConv, scope)
                }
                try { syncToWait?.join() } catch (_: Throwable) {}
                try { deltaToWait?.join() } catch (_: Throwable) {}
                scopeToCancel?.cancel()

                if (sessionToUnsub != null) {
                    try {
                        connection.call(
                            RuntimeMethods.sessionUnsubscribe,
                            SessionParams(conversationID = conversationId, sessionID = sessionToUnsub),
                        )
                    } catch (_: Throwable) {}
                }
                if (unsubConversation) {
                    try {
                        connection.call(
                            RuntimeMethods.conversationUnsubscribe,
                            ConversationParams(conversationID = conversationId),
                        )
                    } catch (_: Throwable) {}
                }

                withContext(serial) {
                    conversationSubscribed = false
                    conversationSnapshotReady = false
                    subscribedSessionId = null
                    sessionSnapshotReady = false
                    for (listener in screenListeners.values) {
                        listener.screens.close()
                    }
                    screenListeners.clear()
                    isRunning = false
                }
            }
        }
    }

    // follow 切换内容订阅，保留已有历史以及同一份对话订阅。
    suspend fun follow(sessionId: SessionID) {
        val task = withContext(serial) {
            if (followedSessionId == sessionId) return@withContext null
            followedSessionId = sessionId
            if (!isRunning || connectionStatus != ConnectionStatus.Connected) return@withContext null
            startSyncLocked()
        }
        task?.await()
    }

    // retry 在已连接时重新读取失败的订阅和历史。
    suspend fun retry() {
        val task = withContext(serial) {
            if (!isRunning || connectionStatus != ConnectionStatus.Connected || state !is ConversationSyncState.Failed) {
                return@withContext null
            }
            startSyncLocked()
        }
        try { task?.await() } catch (_: Throwable) {}
    }

    // submit 发送新输入；队列只随服务端订阅更新。
    suspend fun submit(content: List<Content>, mode: SessionInputMode, inputId: InputID) {
        connection.call(
            RuntimeMethods.conversationSubmitInput,
            SubmitInputParams(conversationID = conversationId, inputID = inputId, mode = mode, content = content),
        )
    }

    // steerInput 把待处理项补充到服务端允许接收的轮次。
    suspend fun steerInput(itemId: ItemID, turnId: TurnID) {
        connection.call(
            RuntimeMethods.conversationSteerInput,
            SteerInputParams(conversationID = conversationId, itemID = itemId, turnID = turnId),
        )
    }

    // interruptTurnWithInput 中断指定轮次并把待处理项提到队首。
    suspend fun interruptTurnWithInput(turnId: TurnID, itemId: ItemID) {
        connection.call(
            RuntimeMethods.conversationInterruptTurnWithInput,
            InterruptTurnWithInputParams(conversationID = conversationId, itemID = itemId, turnID = turnId),
        )
    }

    // withdrawInput 等服务端确认后交还正文；不提前删除队列项。
    suspend fun withdrawInput(itemId: ItemID, returnContent: Boolean = true): List<Content> {
        val result = connection.call(
            RuntimeMethods.conversationWithdrawInput,
            WithdrawInputParams(conversationID = conversationId, itemID = itemId, returnContent = returnContent),
        )
        return result.content?.filterNotNull() ?: emptyList()
    }

    // interruptTurn 请求停止本对话正在运行的轮次。
    suspend fun interruptTurn() {
        connection.call(RuntimeMethods.conversationInterruptTurn, ConversationParams(conversationID = conversationId))
    }

    // uploadAttachment 上传到对话所在执行环境，只交付服务端返回的文件引用。
    suspend fun uploadAttachment(file: AttachmentFile, executorId: String): FileRef =
        uploadConversationAttachment(file, connection, conversationId, executorId)

    // loadTurnDetails 补齐已加载历史的轮次状态；失败时仍保留消息与实时通知。
    suspend fun loadTurnDetails(sessionId: SessionID) {
        val (gen, ids) = withContext(serial) {
            if (state != ConversationSyncState.Synced) return@withContext null
            val history = histories[sessionId] ?: return@withContext null
            val seen = HashSet(history.loadedTurnIds)
            val missing = mutableListOf<TurnID>()
            for (item in history.items) {
                if (item.ordinal != null && item.turnId.isNotEmpty() && seen.add(item.turnId)) {
                    missing.add(item.turnId)
                }
            }
            generation to missing
        } ?: return

        for (start in ids.indices step 50) {
            currentCoroutineContext().ensureActive()
            val batch = ids.subList(start, minOf(start + 50, ids.size))
            val result = try {
                connection.call(
                    RuntimeMethods.sessionTurnsGet,
                    GetTurnsParams(conversationID = conversationId, sessionID = sessionId, turnIDs = batch),
                )
            } catch (error: CancellationException) {
                throw error
            } catch (_: Throwable) {
                return
            }
            val shouldContinue = withContext(serial) {
                if (generation != gen) return@withContext false
                val history = histories[sessionId] ?: return@withContext false
                for (turn in result.turns ?: emptyList()) {
                    if (turn.status == TurnStatus.Running) continue
                    val live = history.turns[turn.id]
                    val resolvedStatus = if (live?.status == TurnStatus.Running) turn.status else live?.status ?: turn.status
                    history.turns[turn.id] = TurnView(
                        status = resolvedStatus,
                        finalModelCallId = live?.finalModelCallId ?: turn.finalModelCallID,
                        error = live?.error ?: turn.error,
                        inputTokens = turn.usage?.input ?: 0L,
                        outputTokens = turn.usage?.output ?: 0L,
                    )
                    history.loadedTurnIds.add(turn.id)
                }
                publishScreensLocked()
                true
            }
            if (!shouldContinue) return
        }
    }

    // loadEarlier 从指定 Session 的向前游标读一页，不修改已交付的日志尾部。
    suspend fun loadEarlier(sessionId: SessionID) {
        val (gen, cursor) = withContext(serial) {
            if (connectionStatus != ConnectionStatus.Connected ||
                state != ConversationSyncState.Synced ||
                followedSessionId != sessionId ||
                pagingGeneration[sessionId] == generation
            ) {
                return@withContext null
            }
            val currentCursor = histories[sessionId]?.earlierCursor ?: return@withContext null
            val currentGen = generation
            pagingGeneration[sessionId] = currentGen
            currentGen to currentCursor
        } ?: return

        try {
            val page = try {
                connection.call(
                    RuntimeMethods.sessionItemsList,
                    ListItemsParams(
                        conversationID = conversationId,
                        sessionID = sessionId,
                        order = Direction.Desc,
                        cursor = cursor,
                        limit = 50L,
                    ),
                )
            } catch (error: Throwable) {
                val stillSameGen = withContext(NonCancellable + serial) { generation == gen }
                if (!stillSameGen) return
                throw error
            }

            withContext(serial) {
                if (generation != gen) return@withContext
                val history = histories[sessionId] ?: return@withContext
                val earlier = (page.items ?: emptyList()).asReversed().mapNotNull { entry ->
                    entry.item?.let { ViewItem.create(it, ordinal = entry.ordinal) }
                }
                if (earlier.isNotEmpty()) {
                    history.items.firstOrNull()?.let { history.pageSeams.add(it.id) }
                    history.items.addAll(0, earlier)
                    history.itemStructureId = UUID.randomUUID().toString()
                }
                history.earlierCursor = page.nextCursor
                publishScreensLocked()
            }
        } finally {
            withContext(NonCancellable + serial) {
                if (pagingGeneration[sessionId] == gen) {
                    pagingGeneration.remove(sessionId)
                }
            }
        }
    }

    // setModel 保存指定会话的模型，并发布服务端确认的模型。
    suspend fun setModel(sessionId: SessionID, selection: ModelSelection) {
        // 1. 保存模型选择，取回已确认的会话记录。
        val updated = connection.call(
            RuntimeMethods.sessionSetModel,
            SetSessionModelParams(conversationID = conversationId, sessionID = sessionId, model = selection),
        ).session
        // 2. 更新模型，保留订阅收到的其他字段。
        withContext(serial) {
            val info = sessions[sessionId] ?: return@withContext
            sessions[sessionId] = info.copy(session = info.session.copy(model = updated.model))
            publishScreensLocked()
        }
    }

    // setExternalOption 更新外部会话选项；新选项通过订阅发送。
    suspend fun setExternalOption(sessionId: SessionID, selection: ExternalOptionSelection) {
        // 1. 提交外部会话提供的选项标识和值。
        connection.call(
            RuntimeMethods.sessionSetOption,
            SetSessionOptionParams(conversationId, sessionId, selection.kind, selection.id, selection.value),
        )
    }

    // getContextUsage 查询指定会话下一次请求估算和上次实际用量。
    suspend fun getContextUsage(sessionId: SessionID): SessionContextUsage {
        // 1. 读取会话上下文用量明细。
        return connection.call(RuntimeMethods.sessionContextUsage, SessionParams(conversationId, sessionId))
    }

    // compactContext 请求压缩根会话上下文。
    suspend fun compactContext() {
        // 1. 提交压缩请求。
        connection.call(RuntimeMethods.conversationCompact, ConversationParams(conversationId))
    }

    // setExecutorSettings 保存完整执行环境设置并发布服务端确认的记录。
    suspend fun setExecutorSettings(settings: ExecutorSettings) {
        // 1. 更新服务端设置后刷新对话快照。
        val updated = connection.call(
            RuntimeMethods.conversationSetExecutorSettings,
            SetExecutorSettingsParams(conversationId, settings),
        ).conversation
        withContext(serial) {
            conversation = updated
            publishScreensLocked()
        }
    }

    // detachSession 将外部子会话拆为独立对话并更新原会话记录。
    suspend fun detachSession(sessionId: SessionID) {
        // 1. 拆出新的对话并记录它的标识。
        val detached = connection.call(RuntimeMethods.sessionDetach, SessionParams(conversationId, sessionId)).conversation
        withContext(serial) {
            val info = sessions[sessionId] ?: return@withContext
            sessions[sessionId] = info.copy(session = info.session.copy(detachedConversationID = detached.id))
            publishScreensLocked()
        }
    }

    // reload 重新加载外部 Session 并更新它的内容订阅。
    suspend fun reload(sessionId: SessionID) {
        val gen = withContext(serial) { generation }
        connection.call(
            RuntimeMethods.sessionReload,
            SessionParams(conversationID = conversationId, sessionID = sessionId),
        )
        val task = withContext(serial) {
            if (generation == gen && connectionStatus == ConnectionStatus.Connected && followedSessionId == sessionId) {
                sessionSnapshotReady = false
                startSyncLocked()
            } else {
                null
            }
        }
        task?.await()
    }

    // screens 登记只读画面流；不指定 Session 时观察根会话，只保留最新一帧。
    fun screens(sessionId: SessionID? = null): Flow<ConversationScreen> = flow {
        val listenerId = UUID.randomUUID().toString()
        val channel = Channel<ConversationScreen>(Channel.CONFLATED)
        withContext(serial) {
            screenListeners[listenerId] = ScreenListener(sessionId = sessionId, screens = channel)
            channel.trySend(getScreenLocked(sessionId))
        }
        try {
            for (screen in channel) {
                emit(screen)
            }
        } finally {
            withContext(NonCancellable + serial) {
                screenListeners.remove(listenerId)
            }
            channel.close()
        }
    }

    private fun handleConnectionStatusLocked(status: ConnectionStatus) {
        connectionStatus = status
        if (status == ConnectionStatus.Connected) {
            startSyncLocked()
            return
        }
        generation += 1uL
        syncDeferred?.cancel()
        conversationSubscribed = false
        conversationSnapshotReady = false
        subscribedSessionId = null
        sessionSnapshotReady = false
        stagedNotifications.clear()
        flushDeltaScreenLocked()
        state = when (status) {
            ConnectionStatus.Unauthorized -> ConversationSyncState.Failed("服务器拒绝了访问令牌")
            ConnectionStatus.UntrustedTarget -> ConversationSyncState.Failed("无法验证目标身份，请重新核对链接")
            ConnectionStatus.Incompatible -> ConversationSyncState.Failed("服务器协议版本不兼容")
            else -> ConversationSyncState.Syncing
        }
        publishScreensLocked()
    }

    private fun startSyncLocked(): Deferred<Unit> {
        flushDeltaScreenLocked()
        generation += 1uL
        val targetGeneration = generation
        stagedNotifications.clear()
        state = ConversationSyncState.Syncing
        publishScreensLocked()
        val previous = syncDeferred
        previous?.cancel()
        val scope = runScope ?: error("ConversationSync is not running")
        val next = scope.async {
            try { previous?.join() } catch (_: Throwable) {}
            try {
                checkGenerationLocked(targetGeneration)
                synchronize(targetGeneration)
            } catch (error: CancellationException) {
                throw error
            } catch (error: Throwable) {
                withContext(serial) {
                    if (targetGeneration == generation) {
                        handleSyncFailureLocked(error)
                    }
                }
                throw error
            }
        }
        syncDeferred = next
        return next
    }

    private suspend fun synchronize(targetGeneration: ULong) {
        val conversationParams = ConversationParams(conversationID = conversationId)

        // 1. 打开对话、确认跟随目标；退订换下的内容或上次未交付的快照。
        val needOpen = withContext(serial) { observesConversation && !conversationSnapshotReady }
        if (needOpen) {
            val opened = connection.call(
                RuntimeMethods.conversationOpen,
                OpenConversationParams(conversationID = conversationId),
            )
            val needUnsubConv = withContext(serial) {
                checkGenerationLocked(targetGeneration)
                conversation = opened.conversation
                rootSessionId = opened.conversation.rootSessionID
                if (followedSessionId == null) followedSessionId = rootSessionId
                conversationSubscribed
            }
            if (needUnsubConv) {
                connection.call(RuntimeMethods.conversationUnsubscribe, conversationParams)
                withContext(serial) {
                    checkGenerationLocked(targetGeneration)
                    conversationSubscribed = false
                    stagedNotifications.removeAll { it.syncTarget()?.kind == SubscriptionKind.Conversation }
                }
            }
        }

        val (sessionId, oldSessionToUnsub) = withContext(serial) {
            checkGenerationLocked(targetGeneration)
            val target = followedSessionId ?: return@withContext null to null
            val needsContent = !sessionSnapshotReady || subscribedSessionId != target
            val old = if (needsContent) subscribedSessionId else null
            target to old
        }
        if (sessionId == null) return

        if (oldSessionToUnsub != null) {
            connection.call(
                RuntimeMethods.sessionUnsubscribe,
                SessionParams(conversationID = conversationId, sessionID = oldSessionToUnsub),
            )
            withContext(serial) {
                checkGenerationLocked(targetGeneration)
                subscribedSessionId = null
                sessionSnapshotReady = false
                stagedNotifications.removeAll {
                    val target = it.syncTarget()
                    target?.kind == SubscriptionKind.Session && target.sessionId == oldSessionToUnsub
                }
            }
        }

        // 2. 并行请求需要的两种订阅；保留会话身份供外部恢复失败时显示。
        val (needsConversation, needsContent) = withContext(serial) {
            checkGenerationLocked(targetGeneration)
            val nc = observesConversation && !conversationSnapshotReady
            val nContent = !sessionSnapshotReady || subscribedSessionId != sessionId
            if (nc) conversationSubscribed = true
            if (nContent) subscribedSessionId = sessionId
            nc to nContent
        }

        val (conversationSnapshot, contentDeferred) = kotlinx.coroutines.coroutineScope {
            val convDeferred = if (needsConversation) {
                async { connection.call(RuntimeMethods.conversationSubscribe, conversationParams) }
            } else {
                null
            }
            val sessDeferred = if (needsContent) {
                async {
                    connection.call(
                        RuntimeMethods.sessionSubscribe,
                        SessionParams(conversationID = conversationId, sessionID = sessionId),
                    )
                }
            } else {
                null
            }
            val convSnap = convDeferred?.await()
            val contentResult = runCatching { sessDeferred?.await() }
            convSnap to contentResult
        }

        val isExternal = withContext(serial) {
            checkGenerationLocked(targetGeneration)
            val followed = conversationSnapshot?.sessions?.firstOrNull { it.session.id == sessionId }
                ?: sessions[sessionId]
            followed?.session?.external != null
        }

        val contentSnapshot = try {
            contentDeferred.getOrThrow()
        } catch (error: Throwable) {
            withContext(serial) {
                checkGenerationLocked(targetGeneration)
                if (conversationSnapshot != null) applyConversationSnapshotLocked(conversationSnapshot)
            }
            throw error
        }

        if (contentSnapshot != null) {
            val history = try {
                readSessionHistory(contentSnapshot, sessionId, isExternal, targetGeneration)
            } catch (error: Throwable) {
                withContext(serial) {
                    checkGenerationLocked(targetGeneration)
                    if (conversationSnapshot != null) applyConversationSnapshotLocked(conversationSnapshot)
                }
                throw error
            }
            withContext(serial) {
                checkGenerationLocked(targetGeneration)
                histories[sessionId] = history
                sessionSnapshotReady = true
            }
        }

        // 3. 交付快照和按到达顺序暂存的通知，包括新订阅已经关闭的情况。
        withContext(serial) {
            checkGenerationLocked(targetGeneration)
            if (conversationSnapshot != null) applyConversationSnapshotLocked(conversationSnapshot)
            for (info in sessions.values) {
                if (histories.containsKey(info.session.id)) {
                    reconcileTurnsLocked(info)
                }
            }
            val staged = stagedNotifications.toList()
            stagedNotifications.clear()
            state = ConversationSyncState.Synced
            for (notification in staged) {
                deliverLocked(notification)
            }
            publishScreensLocked()
        }
    }

    // 读取快照对应的已保存项，合并成这一轮同步的 Session 历史。
    private suspend fun readSessionHistory(
        snapshot: SubscribeSessionResult,
        sessionId: SessionID,
        isExternal: Boolean,
        targetGeneration: ULong,
    ): SessionHistory {
        val baseHistory = withContext(serial) {
            if (isExternal) SessionHistory() else histories[sessionId]?.copyForSync() ?: SessionHistory()
        }
        val restoring = snapshot.restoring == true
        val tail = snapshot.lastSavedOrdinal
        val saved = mutableListOf<LoggedItem>()

        if (!restoring) {
            if (baseHistory.hasInitialHistory) {
                var cursor = baseHistory.lastDeliveredOrdinal
                while (cursor < tail) {
                    val page = connection.call(
                        RuntimeMethods.sessionItemsList,
                        ListItemsParams(
                            conversationID = conversationId,
                            sessionID = sessionId,
                            order = Direction.Asc,
                            cursor = cursor,
                            limit = 50L,
                        ),
                    )
                    withContext(serial) { checkGenerationLocked(targetGeneration) }
                    val entries = (page.items ?: emptyList()).takeWhile { it.ordinal <= tail }
                    val last = entries.lastOrNull()
                    if (last == null || last.ordinal <= cursor) break
                    saved.addAll(entries)
                    cursor = last.ordinal
                }
            } else {
                val page = connection.call(
                    RuntimeMethods.sessionItemsList,
                    ListItemsParams(
                        conversationID = conversationId,
                        sessionID = sessionId,
                        order = Direction.Desc,
                        limit = 50L,
                    ),
                )
                withContext(serial) { checkGenerationLocked(targetGeneration) }
                saved.addAll((page.items ?: emptyList()).asReversed().filter { it.ordinal <= tail })
                baseHistory.earlierCursor = page.nextCursor
            }
            baseHistory.appendSaved(saved)
            baseHistory.lastDeliveredOrdinal = tail
            baseHistory.hasInitialHistory = true
        }

        // 2. 按快照替换未保存部分，并写入外部状态和待处理输入。
        val streaming = (snapshot.streamingItems ?: emptyList()).mapNotNull { entry ->
            entry.item?.let { ViewItem.create(it, itemIndex = entry.itemIndex.toInt(), isStreaming = true) }
        }
        baseHistory.items.removeAll { view ->
            view.ordinal == null && streaming.none { it.turnId == view.turnId && it.itemIndex == view.itemIndex }
        }
        for (draft in streaming) {
            val idx = draft.itemIndex ?: continue
            putDraft(draft.item, idx, isStreaming = true, items = baseHistory.items)
        }
        baseHistory.itemStructureId = UUID.randomUUID().toString()
        baseHistory.isRestoring = restoring
        baseHistory.restoreError = null
        baseHistory.pendingInputs = snapshot.pendingInputs
        baseHistory.externalOptions = snapshot.options
        baseHistory.externalCapabilities = snapshot.capabilities
        baseHistory.externalCommands = snapshot.commands
        return baseHistory
    }

    private fun applyConversationSnapshotLocked(snapshot: SubscribeConversationResult) {
        title = snapshot.title
        sessions.clear()
        for (info in snapshot.sessions ?: emptyList()) {
            sessions[info.session.id] = info
        }
        conversationSnapshotReady = true
    }

    private fun handleNotificationLocked(notification: ServerNotification) {
        if (connectionStatus != ConnectionStatus.Connected) return
        val target = notification.syncTarget() ?: return
        if (target.kind == SubscriptionKind.Session && target.sessionId != followedSessionId) return
        if (!observesConversation && target.kind == SubscriptionKind.Conversation) {
            if (notification !is ServerNotification.SessionStatusUpdated || target.sessionId != followedSessionId) return
        }
        if (notification is ServerNotification.SubscriptionClosed && notification.params.reason == "unsubscribed") {
            return
        }
        if (state == ConversationSyncState.Syncing) {
            stagedNotifications.add(notification)
        } else {
            deliverLocked(notification)
        }
    }

    private fun deliverLocked(notification: ServerNotification) {
        if (notification !is ServerNotification.ItemDelta) {
            flushDeltaScreenLocked()
        }
        if (notification is ServerNotification.SubscriptionClosed) {
            val closed = notification.params
            if (closed.reason.contains("external session cannot be restored")) {
                subscribedSessionId = null
                sessionSnapshotReady = false
                failRestoreLocked(closed.reason, closed.sessionID)
                state = ConversationSyncState.Failed(closed.reason)
                publishScreensLocked()
            } else {
                if (closed.subscription == SubscriptionKind.Conversation) {
                    conversationSubscribed = false
                    conversationSnapshotReady = false
                } else {
                    subscribedSessionId = null
                    sessionSnapshotReady = false
                }
                startSyncLocked()
            }
            return
        }

        when (notification) {
            is ServerNotification.ConversationTitleUpdated -> {
                title = notification.params.title
            }
            is ServerNotification.SessionStatusUpdated -> {
                val info = notification.params.info
                sessions[info.session.id] = info
                reconcileTurnsLocked(info)
            }
            else -> {
                val target = notification.syncTarget() ?: return
                val history = histories[target.sessionId] ?: return
                if (notification is ServerNotification.ItemDelta) {
                    if (history.appendDelta(notification.params)) {
                        scheduleDeltaScreenLocked()
                    }
                    return
                }
                history.applyContent(notification)
            }
        }
        publishScreensLocked()
    }

    private fun checkGenerationLocked(expected: ULong) {
        if (expected != generation) throw CancellationException("stale sync generation")
    }

    private fun handleSyncFailureLocked(error: Throwable) {
        if (error is RuntimeConnectionException) {
            when (error) {
                is RuntimeConnectionException.NotConnected, is RuntimeConnectionException.Unconfirmed -> return
                is RuntimeConnectionException.Rpc -> {
                    if (error.method == "conversation/open" && error.code == -32002) {
                        state = ConversationSyncState.Missing
                        publishScreensLocked()
                        return
                    }
                }
                else -> Unit
            }
        }
        stagedNotifications.clear()
        val message = error.message ?: "同步失败"
        val currentSession = followedSessionId
        if (currentSession != null &&
            sessions[currentSession]?.session?.external != null &&
            error is RuntimeConnectionException.Rpc &&
            error.method == "session/subscribe"
        ) {
            failRestoreLocked(message, currentSession)
        }
        state = ConversationSyncState.Failed(message)
        publishScreensLocked()
    }

    private fun failRestoreLocked(message: String, sessionId: SessionID) {
        val history = histories.getOrPut(sessionId) { SessionHistory() }
        history.isRestoring = false
        history.restoreError = message
    }

    private fun reconcileTurnsLocked(info: SessionRuntimeInfo) {
        val history = histories[info.session.id] ?: return
        history.turns.entries.removeAll { (turnId, view) ->
            view.status == TurnStatus.Running && turnId != info.activeTurnID
        }
        val lastTurnId = info.lastTurnID
        if (lastTurnId != null) {
            val previous = history.turns[lastTurnId]
            history.turns[lastTurnId] = TurnView(
                status = info.lastTurnStatus,
                finalModelCallId = previous?.finalModelCallId,
                error = previous?.error,
                inputTokens = previous?.inputTokens ?: 0L,
                outputTokens = previous?.outputTokens ?: 0L,
            )
        }
        val activeTurnId = info.activeTurnID
        if (activeTurnId != null) {
            history.turns[activeTurnId] = TurnView(status = TurnStatus.Running)
        }
    }

    private fun scheduleDeltaScreenLocked() {
        hasUnpublishedDeltas = true
        if (deltaScreenJob != null) return
        val scope = runScope ?: return
        deltaScreenJob = scope.launch {
            try {
                waitForDeltaBatch()
            } catch (_: CancellationException) {
                return@launch
            }
            deltaScreenJob = null
            flushDeltaScreenLocked()
        }
    }

    private fun flushDeltaScreenLocked() {
        if (hasUnpublishedDeltas) {
            publishScreensLocked()
        }
    }

    private fun publishScreensLocked() {
        hasUnpublishedDeltas = false
        for (listener in screenListeners.values) {
            listener.screens.trySend(getScreenLocked(listener.sessionId))
        }
    }

    private fun getScreenLocked(sessionId: SessionID?): ConversationScreen {
        val resolvedSessionId = sessionId ?: rootSessionId
        val history = resolvedSessionId?.let { histories[it] } ?: SessionHistory()
        return ConversationScreen(
            conversationId = conversationId,
            rootSessionId = rootSessionId,
            sessionId = resolvedSessionId,
            title = title,
            conversation = conversation,
            sessions = sessions.toMap(),
            state = state,
            items = history.items.toList(),
            itemStructureId = history.itemStructureId,
            lastDeliveredOrdinal = history.lastDeliveredOrdinal,
            earlierCursor = history.earlierCursor,
            pageSeams = history.pageSeams.toSet(),
            pendingInputs = history.pendingInputs,
            turns = history.turns.toMap(),
            toolProgress = history.toolProgress.toMap(),
            externalOptions = history.externalOptions,
            externalCapabilities = history.externalCapabilities,
            externalCommands = history.externalCommands?.toList(),
            isRestoring = history.isRestoring,
            restoreError = history.restoreError,
        )
    }

    private data class CleanupSnapshot(
        val sync: Deferred<Unit>?,
        val delta: Job?,
        val sessionId: SessionID?,
        val unsubscribeConversation: Boolean,
        val scope: CoroutineScope?,
    )

    private data class ScreenListener(val sessionId: SessionID?, val screens: Channel<ConversationScreen>)

    private class SessionHistory(
        val items: MutableList<ViewItem> = mutableListOf(),
        var itemStructureId: String = UUID.randomUUID().toString(),
        var lastDeliveredOrdinal: Ordinal = 0uL,
        var earlierCursor: Ordinal? = null,
        val pageSeams: MutableSet<ItemID> = LinkedHashSet(),
        var pendingInputs: SessionPendingInputs = SessionPendingInputs(inputs = emptyList()),
        val turns: MutableMap<TurnID, TurnView> = LinkedHashMap(),
        val loadedTurnIds: MutableSet<TurnID> = LinkedHashSet(),
        val toolProgress: MutableMap<String, AgentToolProgress> = LinkedHashMap(),
        var externalOptions: ExternalOptions? = null,
        var externalCapabilities: ExternalCapabilities? = null,
        var externalCommands: List<ExternalCommand>? = null,
        var isRestoring: Boolean = false,
        var restoreError: String? = null,
        var hasInitialHistory: Boolean = false,
    ) {
        fun copyForSync(): SessionHistory = SessionHistory(
            items = items.toMutableList(),
            itemStructureId = itemStructureId,
            lastDeliveredOrdinal = lastDeliveredOrdinal,
            earlierCursor = earlierCursor,
            pageSeams = LinkedHashSet(pageSeams),
            pendingInputs = pendingInputs,
            turns = LinkedHashMap(turns),
            loadedTurnIds = LinkedHashSet(loadedTurnIds),
            toolProgress = LinkedHashMap(toolProgress),
            externalOptions = externalOptions,
            externalCapabilities = externalCapabilities,
            externalCommands = externalCommands?.toList(),
            isRestoring = isRestoring,
            restoreError = restoreError,
            hasInitialHistory = hasInitialHistory,
        )

        fun appendDelta(event: ItemEventParams): Boolean {
            if (isRestoring) return false
            val delta = event.delta ?: return false
            val index = draftIndex(event) ?: return false
            val current = items[index]
            val draft = ViewItem.create(
                item = applyItemDelta(delta, current.item),
                itemIndex = event.itemIndex.toInt(),
                isStreaming = current.isStreaming,
            ) ?: return false
            items[index] = draft
            return true
        }

        fun applyContent(notification: ServerNotification) {
            when (notification) {
                is ServerNotification.SessionExternalStateUpdated -> {
                    externalOptions = notification.params.options
                    externalCapabilities = notification.params.capabilities
                    externalCommands = notification.params.commands
                    return
                }
                is ServerNotification.SessionPendingInputsUpdated -> {
                    pendingInputs = notification.params.pendingInputs
                    return
                }
                else -> Unit
            }
            if (isRestoring) return

            when (notification) {
                is ServerNotification.ItemStarted -> {
                    itemStructureId = UUID.randomUUID().toString()
                    notification.params.item?.let {
                        putDraft(it, notification.params.itemIndex.toInt(), isStreaming = true, items = items)
                    }
                }
                is ServerNotification.ItemCompleted -> {
                    itemStructureId = UUID.randomUUID().toString()
                    val item = notification.params.item
                    if (item != null) {
                        putDraft(item, notification.params.itemIndex.toInt(), isStreaming = false, items = items)
                    } else {
                        draftIndex(notification.params)?.let { items.removeAt(it) }
                    }
                }
                is ServerNotification.ItemInterrupted -> {
                    itemStructureId = UUID.randomUUID().toString()
                    val item = notification.params.item
                    if (item != null) {
                        putDraft(item, notification.params.itemIndex.toInt(), isStreaming = false, items = items)
                    } else {
                        draftIndex(notification.params)?.let { items.removeAt(it) }
                    }
                }
                is ServerNotification.ItemsSaved -> {
                    appendSaved(notification.params.items ?: emptyList())
                }
                is ServerNotification.ItemToolProgress -> {
                    val progress = notification.params.toolProgress ?: return
                    val alreadySaved = items.any { view ->
                        view.ordinal != null &&
                            view.item is Item.ToolResult &&
                            view.item.payload?.callID == progress.callID
                    }
                    if (alreadySaved) return
                    toolProgress[progress.callID] = mergeToolProgress(progress, toolProgress[progress.callID])
                }
                is ServerNotification.TurnStarted -> {
                    turns[notification.params.turnID] = TurnView(status = TurnStatus.Running)
                }
                is ServerNotification.TurnFinished -> {
                    val saved = turns[notification.params.turnID]
                    turns[notification.params.turnID] = TurnView(
                        status = notification.params.status,
                        finalModelCallId = notification.params.finalModelCallID,
                        error = notification.params.error,
                        inputTokens = saved?.inputTokens ?: 0L,
                        outputTokens = saved?.outputTokens ?: 0L,
                    )
                }
                else -> Unit
            }
        }

        fun draftIndex(event: ItemEventParams): Int? {
            val targetIdx = event.itemIndex.toInt()
            val idx = items.indexOfLast { it.ordinal == null && it.turnId == event.turnID && it.itemIndex == targetIdx }
            return if (idx == -1) null else idx
        }

        fun appendSaved(entries: List<LoggedItem>) {
            if (entries.isNotEmpty()) itemStructureId = UUID.randomUUID().toString()
            val isBatch = entries.size > 1
            val indices = if (isBatch) {
                HashMap<ItemID, Int>(items.size + entries.size).also { map ->
                    for ((index, item) in items.withIndex()) {
                        map.putIfAbsent(item.id, index)
                    }
                }
            } else {
                null
            }
            for (entry in entries) {
                if (entry.ordinal <= lastDeliveredOrdinal) continue
                lastDeliveredOrdinal = entry.ordinal
                val item = entry.item ?: continue
                val view = ViewItem.create(item, ordinal = entry.ordinal) ?: continue
                if (item is Item.ToolResult) {
                    item.payload?.callID?.let { toolProgress.remove(it) }
                }
                val existingIndex = if (indices != null) {
                    indices[view.id]
                } else {
                    items.indexOfFirst { it.id == view.id }.takeIf { it != -1 }
                }
                if (existingIndex != null) {
                    items[existingIndex] = view
                } else {
                    indices?.set(view.id, items.size)
                    items.add(view)
                }
            }
        }
    }

    private data class SyncTarget(val kind: SubscriptionKind, val sessionId: SessionID)

    private fun ServerNotification.syncTarget(): SyncTarget? = when (this) {
        is ServerNotification.ConversationTitleUpdated -> SyncTarget(params.subscription, params.sessionID)
        is ServerNotification.SessionStatusUpdated -> SyncTarget(params.subscription, params.sessionID)
        is ServerNotification.SessionExternalStateUpdated -> SyncTarget(params.subscription, params.sessionID)
        is ServerNotification.SessionPendingInputsUpdated -> SyncTarget(params.subscription, params.sessionID)
        is ServerNotification.ItemStarted -> SyncTarget(params.subscription, params.sessionID)
        is ServerNotification.ItemDelta -> SyncTarget(params.subscription, params.sessionID)
        is ServerNotification.ItemCompleted -> SyncTarget(params.subscription, params.sessionID)
        is ServerNotification.ItemInterrupted -> SyncTarget(params.subscription, params.sessionID)
        is ServerNotification.ItemToolProgress -> SyncTarget(params.subscription, params.sessionID)
        is ServerNotification.ItemsSaved -> SyncTarget(params.subscription, params.sessionID)
        is ServerNotification.TurnStarted -> SyncTarget(params.subscription, params.sessionID)
        is ServerNotification.TurnFinished -> SyncTarget(params.subscription, params.sessionID)
        is ServerNotification.SubscriptionClosed -> SyncTarget(params.subscription, params.sessionID)
        else -> null
    }
}
