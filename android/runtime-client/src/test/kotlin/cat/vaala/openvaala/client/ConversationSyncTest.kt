package cat.vaala.openvaala.client

import cat.vaala.openvaala.protocol.AgentItemDelta
import cat.vaala.openvaala.protocol.AgentToolProgress
import cat.vaala.openvaala.protocol.AgentType
import cat.vaala.openvaala.protocol.Content
import cat.vaala.openvaala.protocol.ContextUsage
import cat.vaala.openvaala.protocol.ContextUsageSource
import cat.vaala.openvaala.protocol.Conversation
import cat.vaala.openvaala.protocol.ConversationResult
import cat.vaala.openvaala.protocol.EmptyResult
import cat.vaala.openvaala.protocol.ExecutorSettings
import cat.vaala.openvaala.protocol.ExternalSession
import cat.vaala.openvaala.protocol.FileRef
import cat.vaala.openvaala.protocol.GetTurnsResult
import cat.vaala.openvaala.protocol.InterruptTurnResult
import cat.vaala.openvaala.protocol.Item
import cat.vaala.openvaala.protocol.ItemEventParams
import cat.vaala.openvaala.protocol.ItemID
import cat.vaala.openvaala.protocol.ItemsSavedParams
import cat.vaala.openvaala.protocol.ListItemsResult
import cat.vaala.openvaala.protocol.LoggedItem
import cat.vaala.openvaala.protocol.Message
import cat.vaala.openvaala.protocol.Ordinal
import cat.vaala.openvaala.protocol.PendingInput
import cat.vaala.openvaala.protocol.RuntimeJson
import cat.vaala.openvaala.protocol.RuntimeMethods
import cat.vaala.openvaala.protocol.ServerNotification
import cat.vaala.openvaala.protocol.Session
import cat.vaala.openvaala.protocol.SessionInputMode
import cat.vaala.openvaala.protocol.SessionPendingInputs
import cat.vaala.openvaala.protocol.SessionPendingInputsUpdatedParams
import cat.vaala.openvaala.protocol.SessionRuntimeInfo
import cat.vaala.openvaala.protocol.SessionState
import cat.vaala.openvaala.protocol.SessionStatusUpdatedParams
import cat.vaala.openvaala.protocol.SubmitInputResult
import cat.vaala.openvaala.protocol.SubscribeConversationResult
import cat.vaala.openvaala.protocol.SubscribeSessionResult
import cat.vaala.openvaala.protocol.SubscriptionClosedParams
import cat.vaala.openvaala.protocol.SubscriptionKind
import cat.vaala.openvaala.protocol.TextContent
import cat.vaala.openvaala.protocol.TokenUsage
import cat.vaala.openvaala.protocol.ToolCall
import cat.vaala.openvaala.protocol.ExecutionStreamType
import cat.vaala.openvaala.protocol.ToolResult
import cat.vaala.openvaala.protocol.Turn
import cat.vaala.openvaala.protocol.TurnFinishedParams
import cat.vaala.openvaala.protocol.TurnID
import cat.vaala.openvaala.protocol.TurnStartedParams
import cat.vaala.openvaala.protocol.TurnStatus
import cat.vaala.openvaala.protocol.UploadAttachmentChunkResult
import cat.vaala.openvaala.protocol.WithdrawInputResult
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.async
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.channels.ReceiveChannel
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeout
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.jsonPrimitive
import org.junit.jupiter.api.Assertions.assertEquals
import org.junit.jupiter.api.Assertions.assertInstanceOf
import org.junit.jupiter.api.Assertions.assertNull
import org.junit.jupiter.api.Assertions.assertTrue
import org.junit.jupiter.api.Test
import kotlin.time.Duration.Companion.milliseconds
import kotlin.time.Duration.Companion.seconds

class ConversationSyncTest {
    @Test
    fun keepsOtherConversationOutAndUnsubscribesOnStop() = runBlocking {
        withTimeout(15.seconds) {
            val h = SyncHarness()
            val screenCh = h.collectScreens(this)
            val tasks = h.start(this)
            try {
                h.initial()
                nextScreen(screenCh) { it.state == ConversationSyncState.Synced }

                h.send(ServerNotification.ItemsSaved(saved(listOf(logged(19uL, id = "other-server-view"))).copy(conversationID = "other-conversation")))
                h.send(ServerNotification.ItemsSaved(saved(listOf(logged(19uL, id = "other-server-view"))).copy(sessionID = "unfollowed")))
                h.send(ServerNotification.ItemsSaved(saved(listOf(logged(1uL)))))

                val screen = nextScreen(screenCh) { it.items.isNotEmpty() }
                assertEquals(listOf("item-1"), screen.items.map { it.id })
                assertEquals(1uL, screen.lastDeliveredOrdinal)

                tasks.sync.cancel()
                val contentUnsub = h.nextRequest("session/unsubscribe")
                assertEquals("root", contentUnsub.params?.get("session_id")?.jsonPrimitive?.content)
                h.wire.reply(contentUnsub, EmptyResult.serializer(), EmptyResult)
                val convUnsub = h.nextRequest("conversation/unsubscribe")
                assertEquals("c", convUnsub.params?.get("conversation_id")?.jsonPrimitive?.content)
                h.wire.reply(convUnsub, EmptyResult.serializer(), EmptyResult)
                tasks.sync.join()

                // 结束同步后画面流关闭。
                assertTrue(screenCh.receiveCatching().isClosed)
            } finally {
                screenCh.cancel()
                tasks.stop()
            }
        }
    }

    @Test
    fun subSessionOnlySubscribesToItsContentAndReadsTurnUsage() = runBlocking {
        for (terminal in listOf(TurnStatus.Completed, TurnStatus.Failed)) {
            withTimeout(15.seconds) {
                val h = SyncHarness()
                val workerBase = sessionInfo()
                val worker = workerBase.copy(
                    session = workerBase.session.copy(id = "worker", parentSessionID = "root"),
                )
                val sync = ConversationSync(
                    conversationId = "c",
                    connection = h.wire.connection,
                    rootSessionId = "root",
                    title = "Review",
                    session = worker,
                )
                sync.follow("worker")
                val screenCh = collectScreensFlow(this, sync.screens("worker"))
                val tasks = SyncTasks(
                    connection = launch { h.wire.connection.run() },
                    sync = launch { sync.run() },
                )
                try {
                    h.handshake()
                    val content = h.nextRequest("session/subscribe")
                    assertEquals("worker", content.params?.get("session_id")?.jsonPrimitive?.content)
                    h.wire.reply(content, SubscribeSessionResult.serializer(), snapshot(tail = 1uL, historySource = "native:worker"))
                    val history = h.nextRequest("session/items/list")
                    h.wire.reply(history, ListItemsResult.serializer(), ListItemsResult(items = listOf(logged(1uL))))
                    nextScreen(screenCh) { it.state == ConversationSyncState.Synced }

                    h.send(
                        ServerNotification.TurnFinished(
                            TurnFinishedParams(
                                conversationID = "c",
                                sessionID = "worker",
                                subscription = SubscriptionKind.Session,
                                turnID = "t",
                                status = terminal,
                            ),
                        ),
                    )
                    nextScreen(screenCh) { it.turns["t"]?.status == terminal }

                    val lookup = launch { sync.loadTurnDetails("worker") }
                    val turnsReq = h.nextRequest("session/turns/get")
                    h.wire.reply(
                        turnsReq,
                        GetTurnsResult.serializer(),
                        GetTurnsResult(
                            turns = listOf(
                                Turn(
                                    id = "t",
                                    conversationID = "c",
                                    sessionID = "worker",
                                    status = terminal,
                                    usage = TokenUsage(input = 1250, output = 78, cacheRead = 0, cacheWrite = 0, reasoning = 0),
                                ),
                            ),
                        ),
                    )
                    lookup.join()
                    val result = nextScreen(screenCh) { it.turns["t"]?.inputTokens == 1250L }
                    assertEquals(terminal, result.turns["t"]?.status)
                    assertEquals(78L, result.turns["t"]?.outputTokens)
                    assertEquals("root", result.rootSessionId)

                    tasks.sync.cancel()
                    val unsub = h.nextRequest("session/unsubscribe")
                    assertEquals("worker", unsub.params?.get("session_id")?.jsonPrimitive?.content)
                    h.wire.reply(unsub, EmptyResult.serializer(), EmptyResult)
                    tasks.sync.join()
                } finally {
                    screenCh.cancel()
                    tasks.stop()
                }
            }
        }
    }

    @Test
    fun sessionStatusReconcilesTurn() = runBlocking {
        for (terminal in listOf(TurnStatus.Completed, TurnStatus.Failed, TurnStatus.Interrupted)) {
            for (duringSnapshot in listOf(true, false)) {
                withTimeout(15.seconds) {
                    val h = SyncHarness()
                    val screenCh = h.collectScreens(this)
                    val tasks = h.start(this)
                    try {
                        val running = sessionInfo().copy(state = SessionState.Running, activeTurnID = "t")
                        val update = ServerNotification.SessionStatusUpdated(
                            SessionStatusUpdatedParams(
                                conversationID = "c",
                                sessionID = "root",
                                subscription = SubscriptionKind.Conversation,
                                info = sessionInfo(lastTurn = "t", terminal = terminal),
                            ),
                        )
                        h.handshake()
                        h.subscriptions(snapshot = snapshot(tail = 0uL), info = running)
                        val page = h.nextRequest("session/items/list")
                        if (duringSnapshot) h.send(update)
                        h.wire.reply(page, ListItemsResult.serializer(), ListItemsResult(items = emptyList()))
                        if (!duringSnapshot) {
                            val initial = nextScreen(screenCh) { it.state == ConversationSyncState.Synced }
                            assertEquals(TurnStatus.Running, initial.turns["t"]?.status)
                            h.send(update)
                        }
                        val result = nextScreen(screenCh) { it.turns["t"]?.status == terminal }
                        assertEquals(SessionState.Idle, result.sessions["root"]?.state)
                    } finally {
                        screenCh.cancel()
                        tasks.stop()
                    }
                }
            }
        }
    }

    @Test
    fun deltaClockPublishesOneBatch() = runBlocking {
        for (itemCount in listOf(1, 3)) {
            withTimeout(15.seconds) {
                val h = SyncHarness(manualDeltaClock = true)
                val screenCh = h.collectScreens(this)
                val tasks = h.start(this)
                try {
                    h.initial()
                    nextScreen(screenCh) { it.state == ConversationSyncState.Synced }
                    for (i in 0 until itemCount) {
                        h.send(ServerNotification.ItemStarted(itemEvent(turn = "t", index = i, item = textItem("draft-$i", turn = "t", text = ""))))
                    }
                    nextScreen(screenCh) { it.items.size == itemCount }
                    for (i in 0 until itemCount) {
                        h.send(ServerNotification.ItemDelta(itemEvent(turn = "t", index = i, delta = "chunk-$i")))
                    }
                    val tick = h.deltaClock.nextSleep()
                    assertEquals(50.milliseconds, tick.delay)
                    h.deltaClock.advance(tick)
                    var batch = screenCh.receive()
                    while (textOf(batch.items.lastOrNull()) != "chunk-${itemCount - 1}") {
                        val nextTick = h.deltaClock.nextSleep()
                        h.deltaClock.advance(nextTick)
                        batch = screenCh.receive()
                    }
                    assertEquals((0 until itemCount).map { "chunk-$it" }, batch.items.map { textOf(it) })
                } finally {
                    screenCh.cancel()
                    tasks.stop()
                }
            }
        }
    }

    @Test
    fun stagesFramesUntilBothSnapshotsAndHistoryArrive() = runBlocking {
        for (savedDuringFetch in listOf(false, true)) {
            withTimeout(15.seconds) {
                val h = SyncHarness()
                val screenCh = h.collectScreens(this)
                val tasks = h.start(this)
                try {
                    h.handshake()
                    h.subscriptions(snapshot = snapshot(tail = 2uL, pendingItemId = "queued"))
                    val page = h.nextRequest("session/items/list")
                    assertEquals("desc", page.params?.get("order")?.jsonPrimitive?.content)
                    assertEquals("50", page.params?.get("limit")?.jsonPrimitive?.content)
                    assertTrue(nextScreen(screenCh) { it.state == ConversationSyncState.Syncing }.items.isEmpty())

                    if (savedDuringFetch) {
                        h.send(ServerNotification.ItemsSaved(saved(listOf(logged(2uL), logged(3uL)))))
                        h.send(ServerNotification.SessionPendingInputsUpdated(pending(null)))
                        h.send(ServerNotification.ItemStarted(itemEvent(turn = "active", item = textItem("draft", turn = "active", text = ""))))
                        h.send(ServerNotification.ItemDelta(itemEvent(turn = "active", delta = "a")))
                        h.send(ServerNotification.ItemDelta(itemEvent(turn = "active", delta = "b")))
                    }
                    h.wire.reply(
                        page,
                        ListItemsResult.serializer(),
                        ListItemsResult(items = listOf(logged(3uL), logged(2uL), logged(1uL)), nextCursor = 1uL),
                    )
                    val screen = nextScreen(screenCh) { s ->
                        s.state == ConversationSyncState.Synced &&
                            (!savedDuringFetch || (s.items.lastOrNull()?.id == "draft" && textOf(s.items.lastOrNull()) == "ab"))
                    }
                    assertEquals("fixture title", screen.title)
                    assertEquals("root", screen.rootSessionId)
                    assertEquals(if (savedDuringFetch) listOf(1uL, 2uL, 3uL) else listOf(1uL, 2uL), screen.items.mapNotNull { it.ordinal })
                    assertEquals(1uL, screen.earlierCursor)
                    assertEquals(if (savedDuringFetch) emptyList() else listOf("queued"), screen.pendingInputs.inputs?.map { it.itemID })
                } finally {
                    screenCh.cancel()
                    tasks.stop()
                }
            }
        }
    }

    @Test
    fun mergesDraftsByTurnAndIndexThenCommitsByID() = runBlocking {
        for (terminal in listOf(TurnStatus.Completed, TurnStatus.Failed, TurnStatus.Interrupted)) {
            withTimeout(15.seconds) {
                val h = SyncHarness()
                val screenCh = h.collectScreens(this)
                val tasks = h.start(this)
                try {
                    h.initial()
                    nextScreen(screenCh) { it.state == ConversationSyncState.Synced }
                    for ((turn, itemId) in listOf("a" to "first", "b" to "second")) {
                        h.send(ServerNotification.ItemStarted(itemEvent(turn = turn, item = textItem(itemId, turn = turn, text = ""))))
                    }
                    h.send(ServerNotification.ItemDelta(itemEvent(turn = "a", delta = "only A")))
                    h.send(ServerNotification.ItemCompleted(itemEvent(turn = "b", item = textItem("second", turn = "b", text = "B final"))))

                    val completed = nextScreen(screenCh) { it.items.size == 2 && !it.items[1].isStreaming }
                    assertEquals(listOf("only A", "B final"), completed.items.map { textOf(it) })
                    assertNull(completed.items[1].ordinal)

                    h.send(ServerNotification.ItemsSaved(saved(listOf(LoggedItem(ordinal = 1uL, item = textItem("second", turn = "b", text = "B saved"))))))
                    h.send(ServerNotification.ItemInterrupted(itemEvent(turn = "a")))
                    h.send(ServerNotification.ItemStarted(itemEvent(turn = "b", item = textItem("second", turn = "b", text = "late"))))
                    h.send(ServerNotification.ItemDelta(itemEvent(turn = "b", delta = "late")))
                    h.send(ServerNotification.ItemInterrupted(itemEvent(turn = "b")))
                    h.send(
                        ServerNotification.TurnFinished(
                            TurnFinishedParams(
                                conversationID = "c",
                                sessionID = "root",
                                subscription = SubscriptionKind.Session,
                                turnID = "b",
                                status = terminal,
                                finalModelCallID = "call",
                            ),
                        ),
                    )
                    val finished = nextScreen(screenCh) { it.turns["b"]?.status == terminal }
                    assertEquals(listOf("second"), finished.items.map { it.id })
                    assertEquals(listOf(1uL), finished.items.map { it.ordinal })
                    assertEquals("B saved", textOf(finished.items.firstOrNull()))
                    assertEquals("call", finished.turns["b"]?.finalModelCallId)
                } finally {
                    screenCh.cancel()
                    tasks.stop()
                }
            }
        }
    }

    @Test
    fun earlierPageDoesNotMoveDeltaTarget() = runBlocking {
        for (itemCount in listOf(1, 3)) {
            withTimeout(15.seconds) {
                val h = SyncHarness(manualDeltaClock = true)
                val screenCh = h.collectScreens(this)
                val tasks = h.start(this)
                try {
                    h.initial(snapshot = snapshot(tail = 2uL), page = ListItemsResult(items = listOf(logged(2uL)), nextCursor = 2uL))
                    nextScreen(screenCh) { it.state == ConversationSyncState.Synced }
                    for (i in 0 until itemCount) {
                        h.send(ServerNotification.ItemStarted(itemEvent(turn = "active", index = i, item = textItem("draft-$i", turn = "active", text = ""))))
                    }
                    h.send(ServerNotification.ItemDelta(itemEvent(turn = "active", delta = "a")))
                    val tick = h.deltaClock.nextSleep()

                    val loadJob = async { h.sync.loadEarlier("root") }
                    val request = h.nextRequest("session/items/list")
                    assertEquals("2", request.params?.get("cursor")?.jsonPrimitive?.content)
                    h.wire.reply(request, ListItemsResult.serializer(), ListItemsResult(items = listOf(logged(1uL))))
                    loadJob.await()

                    h.send(ServerNotification.ItemDelta(itemEvent(turn = "active", delta = "b")))
                    h.send(
                        ServerNotification.TurnStarted(
                            TurnStartedParams(conversationID = "c", sessionID = "root", subscription = SubscriptionKind.Session, turnID = "active"),
                        ),
                    )
                    val screen = nextScreen(screenCh) { it.turns["active"]?.status == TurnStatus.Running }
                    assertEquals(listOf("item-1", "item-2") + (0 until itemCount).map { "draft-$it" }, screen.items.map { it.id })
                    assertEquals("ab", textOf(screen.items[2]))
                    assertEquals(2uL, screen.lastDeliveredOrdinal)
                    assertNull(screen.earlierCursor)
                    h.deltaClock.advance(tick)
                } finally {
                    screenCh.cancel()
                    tasks.stop()
                }
            }
        }
    }

    @Test
    fun reconnectCatchesUpWithoutLosingTerminalFrame() = runBlocking {
        for (terminal in listOf(TurnStatus.Completed, TurnStatus.Interrupted)) {
            withTimeout(15.seconds) {
                val h = SyncHarness()
                val screenCh = h.collectScreens(this)
                val tasks = h.start(this)
                try {
                    h.initial(
                        snapshot = snapshot(tail = 3uL, pendingItemId = "old"),
                        page = ListItemsResult(items = listOf(logged(3uL)), nextCursor = 3uL),
                    )
                    nextScreen(screenCh) { it.state == ConversationSyncState.Synced }
                    h.send(ServerNotification.ItemStarted(itemEvent(turn = "active", item = textItem("abandoned", turn = "active", text = "draft"))))
                    nextScreen(screenCh) { it.items.lastOrNull()?.id == "abandoned" }

                    h.reconnect()
                    h.subscriptions(
                        snapshot = snapshot(tail = 6uL, pendingItemId = "new"),
                        info = sessionInfo(lastTurn = "active", terminal = terminal),
                    )
                    val first = h.nextRequest("session/items/list")
                    assertEquals("asc", first.params?.get("order")?.jsonPrimitive?.content)
                    assertEquals("3", first.params?.get("cursor")?.jsonPrimitive?.content)
                    h.wire.reply(first, ListItemsResult.serializer(), ListItemsResult(items = listOf(logged(4uL), logged(5uL))))

                    val second = h.nextRequest("session/items/list")
                    assertEquals("5", second.params?.get("cursor")?.jsonPrimitive?.content)
                    h.send(ServerNotification.ItemsSaved(saved(listOf(logged(6uL), logged(7uL)))))
                    h.wire.reply(second, ListItemsResult.serializer(), ListItemsResult(items = listOf(logged(6uL), logged(7uL))))

                    val screen = nextScreen(screenCh) { it.state == ConversationSyncState.Synced && it.lastDeliveredOrdinal == 7uL }
                    assertEquals(listOf(3uL, 4uL, 5uL, 6uL, 7uL), screen.items.mapNotNull { it.ordinal })
                    assertEquals(3uL, screen.earlierCursor)
                    assertEquals(terminal, screen.turns["active"]?.status)
                    assertEquals(listOf("new"), screen.pendingInputs.inputs?.map { it.itemID })
                } finally {
                    screenCh.cancel()
                    tasks.stop()
                }
            }
        }
    }

    @Test
    fun changingFollowDiscardsOldPageWithoutResubscribingConversation() = runBlocking {
        withTimeout(15.seconds) {
            val h = SyncHarness()
            val rootCh = collectScreensFlow(this, h.sync.screens("root"))
            val childCh = collectScreensFlow(this, h.sync.screens("child"))
            val tasks = h.start(this)
            try {
                h.initial(snapshot = snapshot(tail = 3uL), page = ListItemsResult(items = listOf(logged(3uL)), nextCursor = 3uL))
                nextScreen(rootCh) { it.state == ConversationSyncState.Synced }

                val pagination = async { h.sync.loadEarlier("root") }
                val oldPage = h.nextRequest("session/items/list")
                val follow = async { h.sync.follow("child") }

                val unsub = h.nextRequest("session/unsubscribe")
                assertEquals("root", unsub.params?.get("session_id")?.jsonPrimitive?.content)
                h.wire.reply(unsub, EmptyResult.serializer(), EmptyResult)

                val sub = h.nextRequest("session/subscribe")
                assertEquals("child", sub.params?.get("session_id")?.jsonPrimitive?.content)
                h.wire.reply(sub, SubscribeSessionResult.serializer(), snapshot(tail = 1uL, historySource = "native:child"))

                val newPage = h.nextRequest("session/items/list")
                h.wire.reply(newPage, ListItemsResult.serializer(), ListItemsResult(items = listOf(logged(1uL, id = "child-item"))))
                follow.await()

                h.wire.reply(oldPage, ListItemsResult.serializer(), ListItemsResult(items = listOf(logged(2uL, id = "stale-page"))))
                pagination.await()

                val existing = h.sync.screens("root").first()
                assertEquals(listOf("item-3"), existing.items.map { it.id })
                assertEquals(3uL, existing.earlierCursor)

                val followed = nextScreen(childCh) { it.state == ConversationSyncState.Synced && it.items.isNotEmpty() }
                assertEquals(listOf("child-item"), followed.items.map { it.id })
            } finally {
                rootCh.cancel()
                childCh.cancel()
                tasks.stop()
            }
        }
    }

    @Test
    fun replacesExternalHistoryAtSameOrdinal() = runBlocking {
        for (restoring in listOf(false, true)) {
            withTimeout(15.seconds) {
                val h = SyncHarness()
                val screenCh = h.collectScreens(this)
                val tasks = h.start(this)
                try {
                    val external = sessionInfo(external = true)
                    val historySource = "external:default::"
                    h.initial(
                        snapshot = snapshot(tail = 2uL, historySource = historySource),
                        page = ListItemsResult(items = listOf(logged(2uL, id = "old"))),
                        info = external,
                    )
                    nextScreen(screenCh) { it.state == ConversationSyncState.Synced }

                    h.reconnect()
                    if (restoring) {
                        h.subscriptions(snapshot = snapshot(tail = 0uL, restoring = true, historySource = historySource), info = external)
                        val waiting = nextScreen(screenCh) { it.isRestoring }
                        assertTrue(waiting.items.isEmpty())
                        h.send(ServerNotification.SubscriptionClosed(closed("external history ready")))
                        val resub = h.nextRequest("session/subscribe")
                        h.wire.reply(resub, SubscribeSessionResult.serializer(), snapshot(tail = 2uL, historySource = historySource))
                    } else {
                        h.subscriptions(snapshot = snapshot(tail = 2uL, historySource = historySource), info = external)
                    }
                    val page = h.nextRequest("session/items/list")
                    assertEquals("desc", page.params?.get("order")?.jsonPrimitive?.content)
                    h.wire.reply(page, ListItemsResult.serializer(), ListItemsResult(items = listOf(logged(2uL, id = "new"))))

                    val screen = nextScreen(screenCh) { it.state == ConversationSyncState.Synced && it.items.lastOrNull()?.id == "new" }
                    assertEquals(listOf("new"), screen.items.map { it.id })
                    assertEquals(2uL, screen.lastDeliveredOrdinal)
                } finally {
                    screenCh.cancel()
                    tasks.stop()
                }
            }
        }
    }

    @Test
    fun savedToolResultReplacesProgressByCallID() = runBlocking {
        withTimeout(15.seconds) {
            val h = SyncHarness()
            val screenCh = h.collectScreens(this)
            val tasks = h.start(this)
            try {
                val call = Item.ToolCall(Item.Metadata(id = "tool", turnID = "a"), ToolCall(callID = "call", name = "demo", arguments = "{}"))
                h.initial(snapshot = snapshot(tail = 1uL), page = ListItemsResult(items = listOf(LoggedItem(ordinal = 1uL, item = call))))
                for (chunk in listOf("one", "two")) {
                    val event = itemEvent(turn = "a", index = 42).copy(
                        toolProgress = AgentToolProgress(callID = "call", stream = ExecutionStreamType.Terminal, content = JsonPrimitive(chunk)),
                    )
                    h.send(ServerNotification.ItemToolProgress(event))
                }
                val progress = nextScreen(screenCh) { it.toolProgress["call"]?.content == JsonPrimitive("onetwo") }
                assertEquals("tool", progress.items.firstOrNull()?.id)

                val result = Item.ToolResult(Item.Metadata(id = "result", turnID = "a"), ToolResult(callID = "call", content = JsonPrimitive("done")))
                h.send(ServerNotification.ItemsSaved(saved(listOf(LoggedItem(ordinal = 2uL, item = result)))))
                val completed = nextScreen(screenCh) { it.lastDeliveredOrdinal == 2uL }
                assertTrue(completed.toolProgress.isEmpty())
                assertEquals("result", getToolResultsByCallId(completed.items)["call"]?.id)
            } finally {
                screenCh.cancel()
                tasks.stop()
            }
        }
    }

    @Test
    fun recoversOnlyClosedSubscription() = runBlocking {
        for (kind in listOf(SubscriptionKind.Session, SubscriptionKind.Conversation)) {
            withTimeout(15.seconds) {
                val h = SyncHarness()
                val screenCh = h.collectScreens(this)
                val tasks = h.start(this)
                try {
                    h.initial(snapshot = snapshot(tail = 1uL), page = ListItemsResult(items = listOf(logged(1uL))))
                    nextScreen(screenCh) { it.state == ConversationSyncState.Synced }

                    h.send(ServerNotification.SubscriptionClosed(closed("conversation reconfigured", kind = kind)))
                    if (kind == SubscriptionKind.Conversation) {
                        h.openConversation()
                        val req = h.nextRequest("conversation/subscribe")
                        h.wire.reply(
                            req,
                            SubscribeConversationResult.serializer(),
                            SubscribeConversationResult(title = "recovered", sessions = listOf(sessionInfo())),
                        )
                    } else {
                        val req = h.nextRequest("session/subscribe")
                        h.wire.reply(req, SubscribeSessionResult.serializer(), snapshot(tail = 1uL, pendingItemId = "recovered"))
                    }
                    val recovered = nextScreen(screenCh) {
                        it.state == ConversationSyncState.Synced &&
                            (it.title == "recovered" || it.pendingInputs.inputs?.firstOrNull()?.itemID == "recovered")
                    }
                    assertEquals(listOf(1uL), recovered.items.map { it.ordinal })
                } finally {
                    screenCh.cancel()
                    tasks.stop()
                }
            }
        }
    }

    private enum class InputOperation { Normal, Steer, Move, Prioritize, Withdraw, Interrupt }

    @Test
    fun inputUsesServerQueue() = runBlocking {
        for (operation in InputOperation.entries) {
            withTimeout(15.seconds) {
                val h = SyncHarness()
                val screenCh = collectScreensFlow(this, h.sync.screens("root"))
                val tasks = h.start(this)
                try {
                    h.initial(snapshot = snapshot(tail = 0uL, pendingItemId = "queued"))
                    nextScreen(screenCh) { it.state == ConversationSyncState.Synced }

                    val writer = async {
                        when (operation) {
                            InputOperation.Normal -> h.sync.submit(listOf(Content.Text(TextContent(text = "message"))), SessionInputMode.Normal, "input-normal")
                            InputOperation.Steer -> h.sync.submit(listOf(Content.Text(TextContent(text = "message"))), SessionInputMode.Steer, "input-steer")
                            InputOperation.Move -> h.sync.steerInput("queued", "steer-turn")
                            InputOperation.Prioritize -> h.sync.interruptTurnWithInput("active-turn", "queued")
                            InputOperation.Withdraw -> {
                                val content = h.sync.withdrawInput("queued")
                                assertEquals(2, content.size)
                                val text = assertInstanceOf(Content.Text::class.java, content.first())
                                val file = assertInstanceOf(Content.File::class.java, content.last())
                                assertEquals("message", text.payload?.text)
                                assertEquals("/uploaded/notes.txt", file.payload?.path)
                            }
                            InputOperation.Interrupt -> h.sync.interruptTurn()
                        }
                    }

                    val expectedFields = LinkedHashMap<String, kotlinx.serialization.json.JsonElement>()
                    expectedFields["conversation_id"] = JsonPrimitive("c")
                    when (operation) {
                        InputOperation.Normal, InputOperation.Steer -> {
                            expectedFields["input_id"] = JsonPrimitive("input-${operation.name.lowercase()}")
                            expectedFields["mode"] = JsonPrimitive(if (operation == InputOperation.Normal) "normal" else "steer")
                            expectedFields["content"] = JsonArray(
                                listOf(
                                    JsonObject(
                                        mapOf(
                                            "kind" to JsonPrimitive("text"),
                                            "text" to JsonObject(mapOf("text" to JsonPrimitive("message"))),
                                        ),
                                    ),
                                ),
                            )
                            val req = h.nextRequest("conversation/submitInput")
                            assertEquals(JsonObject(expectedFields), req.params)
                            h.wire.reply(req, SubmitInputResult.serializer(), SubmitInputResult(itemID = "new"))
                        }
                        InputOperation.Move, InputOperation.Prioritize -> {
                            expectedFields["item_id"] = JsonPrimitive("queued")
                            expectedFields["turn_id"] = JsonPrimitive(if (operation == InputOperation.Move) "steer-turn" else "active-turn")
                            val method = if (operation == InputOperation.Move) "conversation/steerInput" else "conversation/interruptTurnWithInput"
                            val req = h.nextRequest(method)
                            assertEquals(JsonObject(expectedFields), req.params)
                            h.wire.reply(req, EmptyResult.serializer(), EmptyResult)
                        }
                        InputOperation.Withdraw -> {
                            expectedFields["item_id"] = JsonPrimitive("queued")
                            expectedFields["return_content"] = JsonPrimitive(true)
                            val req = h.nextRequest("conversation/withdrawInput")
                            assertEquals(JsonObject(expectedFields), req.params)
                            h.wire.reply(
                                req,
                                WithdrawInputResult.serializer(),
                                WithdrawInputResult(
                                    content = listOf(
                                        Content.Text(TextContent(text = "message")),
                                        null,
                                        Content.File(FileRef(name = "notes.txt", mime = "text/plain", size = 4, path = "/uploaded/notes.txt")),
                                    ),
                                ),
                            )
                        }
                        InputOperation.Interrupt -> {
                            val req = h.nextRequest("conversation/interruptTurn")
                            assertEquals(JsonObject(expectedFields), req.params)
                            h.wire.reply(req, InterruptTurnResult.serializer(), InterruptTurnResult(turnID = "active-turn"))
                        }
                    }

                    writer.await()
                    val newest = h.sync.screens("root").first()
                    assertEquals(listOf("queued"), newest.pendingInputs.inputs?.map { it.itemID })
                    h.send(ServerNotification.SessionPendingInputsUpdated(pending(null)))
                    nextScreen(screenCh) { it.pendingInputs.inputs?.isEmpty() == true }
                } finally {
                    screenCh.cancel()
                    tasks.stop()
                }
            }
        }
    }

    @Test
    fun fileUploadUsesConversationExecutorAndBytes() = runBlocking {
        withTimeout(15.seconds) {
            val h = SyncHarness()
            val tasks = h.start(this)
            try {
                h.initial()
                val chunkSize = 512 * 1024
                val firstBytes = ByteArray(chunkSize) { 0x41 }
                val lastBytes = "notes".toByteArray()
                val file = AttachmentFile("notes.txt", "text/plain", firstBytes + lastBytes)
                val upload = async { h.sync.uploadAttachment(file, executorId = "work") }
                val serializer = RuntimeMethods.attachmentUploadChunk.params
                val firstReq = h.nextRequest("attachment/uploadChunk")
                val first = RuntimeJson.decodeFromJsonElement(serializer, requireNotNull(firstReq.params))
                assertEquals("c", first.conversationID)
                assertEquals("work", first.executorID)
                assertEquals(file.name, first.fileName)
                assertEquals(file.mime, first.mimeType)
                assertEquals(0L, first.offset)
                assertEquals(false, first.final)
                org.junit.jupiter.api.Assertions.assertArrayEquals(firstBytes, first.data)
                val replySerializer = RuntimeMethods.attachmentUploadChunk.reply
                h.wire.reply(firstReq, replySerializer, UploadAttachmentChunkResult(chunkSize.toLong()))
                val lastReq = h.nextRequest("attachment/uploadChunk")
                val last = RuntimeJson.decodeFromJsonElement(serializer, requireNotNull(lastReq.params))
                assertEquals(first.uploadID, last.uploadID)
                assertEquals(chunkSize.toLong(), last.offset)
                assertEquals(true, last.final)
                org.junit.jupiter.api.Assertions.assertArrayEquals(lastBytes, last.data)
                val size = file.data.size.toLong()
                h.wire.reply(lastReq, replySerializer, UploadAttachmentChunkResult(size,
                    FileRef(name = "notes.txt", mime = "text/plain", size = size, path = "/uploaded/notes.txt")))
                assertEquals("/uploaded/notes.txt", upload.await().path)
            } finally {
                tasks.stop()
            }
        }
    }
}

private class SyncHarness(manualDeltaClock: Boolean = false) {
    val wire = ConnectionHarness()
    val deltaClock = ManualConnectionClock()
    val sync = if (manualDeltaClock) {
        ConversationSync("c", wire.connection) { deltaClock.sleep(50.milliseconds) }
    } else {
        ConversationSync("c", wire.connection)
    }

    fun start(scope: CoroutineScope): SyncTasks = SyncTasks(
        connection = scope.launch { wire.connection.run() },
        sync = scope.launch { sync.run() },
    )

    fun collectScreens(scope: CoroutineScope): ReceiveChannel<ConversationScreen> =
        collectScreensFlow(scope, sync.screens())

    suspend fun send(notification: ServerNotification) {
        wire.transport.receive(ServerNotification.Serializer, notification)
    }

    suspend fun nextRequest(method: String): WireFrame {
        val req = wire.transport.nextSent()
        assertEquals(method, req.method)
        return req
    }

    suspend fun handshake() {
        wire.reply(nextRequest("initialize"), cat.vaala.openvaala.protocol.InitializeResult.serializer(), wire.identity)
    }

    suspend fun openConversation() {
        val opened = nextRequest("conversation/open")
        wire.reply(
            opened,
            ConversationResult.serializer(),
            ConversationResult(
                conversation = Conversation(id = "c", executorSettings = ExecutorSettings(), rootSessionID = "root"),
            ),
        )
    }

    suspend fun subscriptions(
        snapshot: SubscribeSessionResult,
        info: SessionRuntimeInfo = sessionInfo(),
    ) {
        openConversation()
        val first = wire.transport.nextSent()
        val second = wire.transport.nextSent()
        val status = if (first.method == "conversation/subscribe") first else second
        val content = if (first.method == "session/subscribe") first else second
        assertEquals("conversation/subscribe", status.method)
        assertEquals("session/subscribe", content.method)
        wire.reply(content, SubscribeSessionResult.serializer(), snapshot)
        wire.reply(
            status,
            SubscribeConversationResult.serializer(),
            SubscribeConversationResult(title = "fixture title", sessions = listOf(info)),
        )
    }

    suspend fun initial(
        snapshot: SubscribeSessionResult = snapshot(tail = 0uL),
        page: ListItemsResult = ListItemsResult(items = emptyList()),
        info: SessionRuntimeInfo = sessionInfo(),
    ) {
        handshake()
        subscriptions(snapshot = snapshot, info = info)
        wire.reply(nextRequest("session/items/list"), ListItemsResult.serializer(), page)
    }

    suspend fun reconnect() {
        wire.transport.drop()
        val retry = nextSleep(handshake = false, clock = wire.clock)
        wire.clock.advance(retry)
        handshake()
    }
}

private data class SyncTasks(val connection: Job, val sync: Job) {
    suspend fun stop() {
        sync.cancel()
        connection.cancel()
        try { sync.join() } catch (_: Throwable) {}
        try { connection.join() } catch (_: Throwable) {}
    }
}

private fun collectScreensFlow(
    scope: CoroutineScope,
    flow: kotlinx.coroutines.flow.Flow<ConversationScreen>,
): ReceiveChannel<ConversationScreen> {
    val ch = Channel<ConversationScreen>(Channel.UNLIMITED)
    val job = scope.launch {
        try {
            flow.collect { ch.send(it) }
        } finally {
            ch.close()
        }
    }
    ch.invokeOnClose { job.cancel() }
    return ch
}

private suspend fun nextScreen(
    screens: ReceiveChannel<ConversationScreen>,
    matching: (ConversationScreen) -> Boolean,
): ConversationScreen {
    for (screen in screens) {
        if (matching(screen)) return screen
    }
    error("screen channel closed before matching state")
}

private fun snapshot(
    tail: Ordinal,
    pendingItemId: ItemID? = null,
    restoring: Boolean = false,
    historySource: String = "native:root",
): SubscribeSessionResult = SubscribeSessionResult(
    restoring = restoring,
    historySource = historySource,
    lastSavedOrdinal = tail,
    streamingItems = emptyList(),
    pendingInputs = pending(pendingItemId).pendingInputs,
)

private fun sessionInfo(
    external: Boolean = false,
    lastTurn: TurnID? = null,
    terminal: TurnStatus? = null,
): SessionRuntimeInfo = SessionRuntimeInfo(
    session = Session(
        id = "root",
        conversationID = "c",
        agentName = "default",
        external = if (external) ExternalSession(agentType = AgentType.Acp) else null,
    ),
    state = SessionState.Idle,
    lastTurnID = lastTurn,
    lastTurnStatus = terminal,
    context = ContextUsage(window = 0, tokens = 0, source = ContextUsageSource.Unknown),
    usage = TokenUsage(input = 0, output = 0, cacheRead = 0, cacheWrite = 0, reasoning = 0),
)

private fun pending(itemId: ItemID?): SessionPendingInputsUpdatedParams =
    SessionPendingInputsUpdatedParams(
        conversationID = "c",
        sessionID = "root",
        subscription = SubscriptionKind.Session,
        pendingInputs = SessionPendingInputs(
            inputs = if (itemId == null) emptyList() else listOf(PendingInput(itemID = itemId, preview = "preview", imageCount = 0, isSteer = false)),
        ),
    )

private fun closed(reason: String, kind: SubscriptionKind = SubscriptionKind.Session): SubscriptionClosedParams =
    SubscriptionClosedParams(
        conversationID = "c",
        sessionID = if (kind == SubscriptionKind.Session) "root" else "",
        subscription = kind,
        reason = reason,
    )

private fun saved(entries: List<LoggedItem>): ItemsSavedParams =
    ItemsSavedParams(
        conversationID = "c",
        sessionID = "root",
        subscription = SubscriptionKind.Session,
        turnID = "t",
        items = entries,
    )

private fun itemEvent(
    turn: TurnID,
    index: Int = 0,
    item: Item? = null,
    delta: String? = null,
): ItemEventParams = ItemEventParams(
    conversationID = "c",
    sessionID = "root",
    subscription = SubscriptionKind.Session,
    turnID = turn,
    itemIndex = index.toLong(),
    item = item,
    delta = delta?.let { AgentItemDelta(text = it) },
)

internal fun textItem(id: ItemID, turn: TurnID, text: String, updatedAt: Long? = null): Item =
    Item.Message(
        Item.Metadata(id = id, updatedAt = updatedAt, turnID = turn),
        Message(content = listOf(Content.Text(TextContent(text = text)))),
    )

internal fun textOf(view: ViewItem?): String? {
    val msg = view?.item as? Item.Message ?: return null
    val first = msg.payload?.content?.firstOrNull() as? Content.Text ?: return null
    return first.payload?.text
}

private fun logged(ordinal: Ordinal, id: ItemID? = null): LoggedItem =
    LoggedItem(ordinal = ordinal, item = textItem(id ?: "item-$ordinal", turn = "t", text = "$ordinal"))
