package cat.vaala.openvaala.client

import cat.vaala.openvaala.protocol.ClientNotification
import cat.vaala.openvaala.protocol.ConversationTitleUpdatedParams
import cat.vaala.openvaala.protocol.EmptyParams
import cat.vaala.openvaala.protocol.EmptyResult
import cat.vaala.openvaala.protocol.InitializeResult
import cat.vaala.openvaala.protocol.JSONRPCError
import cat.vaala.openvaala.protocol.JSONRPCErrorData
import cat.vaala.openvaala.protocol.JSONRPCMessage
import cat.vaala.openvaala.protocol.ListAgentsResult
import cat.vaala.openvaala.protocol.ListConversationsParams
import cat.vaala.openvaala.protocol.ListConversationsResult
import cat.vaala.openvaala.protocol.RuntimeJson
import cat.vaala.openvaala.protocol.RuntimeMethods
import cat.vaala.openvaala.protocol.ServerInfo
import cat.vaala.openvaala.protocol.ServerNotification
import cat.vaala.openvaala.protocol.SetDefaultModelParams
import cat.vaala.openvaala.protocol.SubscriptionKind
import cat.vaala.openvaala.protocol.TerminalResizeParams
import java.io.IOException
import java.util.UUID
import java.util.concurrent.ConcurrentHashMap
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.async
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.channels.ReceiveChannel
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeout
import kotlinx.serialization.KSerializer
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import org.junit.jupiter.api.Assertions.assertEquals
import org.junit.jupiter.api.Assertions.assertNotEquals
import org.junit.jupiter.api.Assertions.assertNull
import org.junit.jupiter.api.Assertions.assertThrows
import org.junit.jupiter.api.Assertions.assertTrue
import org.junit.jupiter.api.Test
import org.junit.jupiter.api.fail
import kotlin.time.TestTimeSource
import kotlin.time.Duration
import kotlin.time.Duration.Companion.seconds

class RuntimeConnectionTest {
    @Test
    fun heartbeatBlackHoleAndTimeoutExemptions() = runBlocking {
        for (scenario in listOf("silent", "queued", "late", "writing", "downstream")) withTimeout(5.seconds) {
            val h = ConnectionHarness()
            val events = h.connection.listen(NotificationScope.Server)
            val runner = launch { h.connection.run() }
            try {
                h.reply(h.transport.nextSent(), InitializeResult.serializer(), h.identity)
                waitForStatus(ConnectionStatus.Connected, events)
                val write = async { runCatching { h.connection.call(RuntimeMethods.agentList, EmptyParams) } }
                assertEquals("agent/list", h.transport.nextSent().method)
                h.clock.tick(15)
                val first = h.transport.nextSent()
                assertEquals("server/ping", first.method)
                assertEquals(JsonObject(emptyMap()), first.params)
                val timeout = h.clock.nextSleep()
                assertEquals(10.seconds, timeout.delay)
                when (scenario) {
                    "queued" -> h.transport.hasPendingWrites = true
                    "writing" -> {
                        h.transport.blockSend = CompletableDeferred()
                        val started = async { runCatching { h.connection.call(RuntimeMethods.agentList, EmptyParams) } }
                        h.transport.nextSent()
                        val queued = async { runCatching { h.connection.call(RuntimeMethods.agentList, EmptyParams) } }
                        h.clock.advance(timeout)
                        assertEquals(5.seconds, h.clock.nextSleep().delay)
                        h.transport.drop()
                        assertEquals(RuntimeConnectionException.Unconfirmed("agent/list"), started.await().exceptionOrNull())
                        assertEquals(RuntimeConnectionException.NotConnected(), queued.await().exceptionOrNull())
                    }
                    "downstream" -> {
                        h.clock.advance(timeout)
                        assertEquals("server/ping", h.transport.nextSent().method)
                        assertEquals(10.seconds, h.clock.nextSleep().delay)
                        h.reply(first, EmptyResult.serializer(), EmptyResult)
                        h.clock.tick(15)
                        assertEquals("server/ping", h.transport.nextSent().method)
                    }
                }
                if (scenario != "writing") {
                    if (scenario != "downstream") h.clock.advance(timeout, if (scenario == "late") 2.seconds else Duration.ZERO)
                    if (scenario == "queued" || scenario == "late") {
                        h.clock.tick(if (scenario == "late") 3 else 5)
                        h.transport.hasPendingWrites = false
                        assertEquals("server/ping", h.transport.nextSent().method)
                    }
                    if (scenario != "silent") h.clock.tick(10)
                    val retry = h.transport.nextSent()
                    assertEquals("server/ping", retry.method)
                    assertNotEquals(first.id, retry.id)
                    h.clock.tick(10)
                }
                waitForStatus(ConnectionStatus.Reconnecting, events)
                assertNull(h.connection.getConnectedEpoch())
                assertTrue(h.transport.isClosed)
                assertEquals(RuntimeConnectionException.Unconfirmed("agent/list"), write.await().exceptionOrNull())
            } finally {
                runner.cancelAndJoin()
            }
            assertTrue(h.clock.isIdle)
        }
    }

    @Test
    fun continuousDownstreamDuringWritesStillSendsEveryFifteenSeconds() = runBlocking {
        withTimeout(5.seconds) {
            val h = ConnectionHarness()
            val events = h.connection.listen(NotificationScope.Server)
            val runner = launch { h.connection.run() }
            try {
                h.reply(h.transport.nextSent(), InitializeResult.serializer(), h.identity)
                waitForStatus(ConnectionStatus.Connected, events)
                suspend fun notifyAndWait() {
                    h.transport.receive(ServerNotification.Serializer, ServerNotification.Unknown("future/global", JsonObject(emptyMap())))
                    assertTrue(events.receive() is ConnectionEvent.Notification)
                }
                repeat(4) {
                    val block = CompletableDeferred<Unit>()
                    h.transport.blockSend = block
                    notifyAndWait()
                    h.clock.tick(15)
                    assertEquals("server/ping", h.transport.nextSent().method)
                    notifyAndWait()
                    block.complete(Unit)
                }
                assertEquals(15.seconds, h.clock.nextSleep().delay)
                h.clock.time += 5.seconds
                notifyAndWait()
                assertEquals(1, h.transport.opens)
            } finally {
                runner.cancelAndJoin()
            }
        }
    }

    @Test
    fun reconnectOnlyWakesTheCurrentBackoff() = runBlocking {
        withTimeout(5.seconds) {
            val h = ConnectionHarness(jitter = 0.5)
            val runner = launch { h.connection.run() }
            try {
                repeat(2) {
                    h.transport.nextSent()
                    repeat(3) { h.connection.reconnect() }
                    h.transport.drop()
                    val retry = nextSleep(false, h.clock)
                    assertEquals((it + 1).seconds / 2, retry.delay)
                    assertEquals(it + 1, h.transport.opens)
                    repeat(3) { h.connection.reconnect() }
                }
                h.transport.nextSent()
            } finally {
                runner.cancelAndJoin()
            }
            h.connection.reconnect()
            assertEquals(3, h.transport.opens)
            assertTrue(h.clock.isIdle)
        }
    }

    @Test
    fun interleavedReplies() = runBlocking {
        for (newestFirst in listOf(true, false)) {
            withTimeout(15.seconds) {
                val harness = ConnectionHarness()
                val statusEvents = harness.connection.listen(NotificationScope.Server)
                val runJob = launch { harness.connection.run() }
                try {
                    val initialize = harness.transport.nextSent()
                    assertEquals("initialize", initialize.method)
                    assertEquals("6", initialize.params?.get("protocol_version")?.jsonPrimitive?.content)

                    val earlyError = runCatching {
                        harness.connection.call(RuntimeMethods.conversationList, ListConversationsParams())
                    }.exceptionOrNull()
                    assertEquals(RuntimeConnectionException.NotConnected(), earlyError)

                    harness.reply(initialize, InitializeResult.serializer(), harness.identity)
                    waitForStatus(ConnectionStatus.Connected, statusEvents)
                    assertEquals("runtime-1", harness.connection.serverId.value)

                    val first = async { harness.connection.call(RuntimeMethods.conversationList, ListConversationsParams()) }
                    val second = async { harness.connection.call(RuntimeMethods.agentList, EmptyParams) }
                    val requests = listOf(harness.transport.nextSent(), harness.transport.nextSent())
                    assertNotEquals(requests[0].id, requests[1].id)

                    val ordered = if (newestFirst) requests.asReversed() else requests
                    for (request in ordered) {
                        if (request.method == "conversation/list") {
                            harness.reply(request, ListConversationsResult.serializer(), ListConversationsResult(conversations = emptyList()))
                        } else {
                            harness.reply(request, ListAgentsResult.serializer(), ListAgentsResult(agents = emptyList()))
                        }
                    }
                    assertEquals(true, first.await().conversations?.isEmpty())
                    assertEquals(true, second.await().agents?.isEmpty())

                    harness.connection.notify(
                        ClientNotification.TerminalResize(TerminalResizeParams(terminalID = "terminal", rows = 40uL, cols = 80uL)),
                    )
                    val notification = harness.transport.nextSent()
                    assertNull(notification.id)
                    assertEquals("terminal/resize", notification.method)
                } finally {
                    runJob.cancelAndJoin()
                    statusEvents.cancel()
                }
                assertEquals(ConnectionStatus.Disconnected, harness.connection.status.value)
            }
        }
    }

    @Test
    fun eachMatchingListenerReceivesAllNotificationsInOrder() = runBlocking {
        withTimeout(15.seconds) {
            val harness = ConnectionHarness()
            val server = harness.connection.listen(NotificationScope.Server)
            val convA = harness.connection.listen(NotificationScope.Conversation("a"))
            val secondConvA = harness.connection.listen(NotificationScope.Conversation("a"))
            val convB = harness.connection.listen(NotificationScope.Conversation("b"))
            val runJob = launch { harness.connection.run() }
            try {
                harness.reply(harness.transport.nextSent(), InitializeResult.serializer(), harness.identity)
                waitForStatus(ConnectionStatus.Connected, server)

                for ((id, title) in listOf("a" to "1", "b" to "b", "a" to "2", "a" to "3")) {
                    harness.transport.receive(
                        ServerNotification.Serializer,
                        ServerNotification.ConversationTitleUpdated(
                            ConversationTitleUpdatedParams(
                                conversationID = id,
                                sessionID = "",
                                subscription = SubscriptionKind.Conversation,
                                title = title,
                            ),
                        ),
                    )
                }
                harness.transport.receive(
                    ServerNotification.Serializer,
                    ServerNotification.Unknown(method = "future/global", params = JsonArray(emptyList())),
                )

                val syncCall = async { harness.connection.call(RuntimeMethods.conversationList, ListConversationsParams()) }
                harness.reply(harness.transport.nextSent(), ListConversationsResult.serializer(), ListConversationsResult(conversations = emptyList()))
                syncCall.await()
            } finally {
                runJob.cancelAndJoin()
            }

            assertEquals(listOf("1", "2", "3"), collectNotificationTitles(convA))
            assertEquals(listOf("1", "2", "3"), collectNotificationTitles(secondConvA))
            assertEquals(listOf("b"), collectNotificationTitles(convB))

            val globalMethods = mutableListOf<String>()
            for (event in server) {
                if (event is ConnectionEvent.Notification) {
                    val notif = event.notification
                    if (notif is ServerNotification.Unknown) {
                        globalMethods.add(notif.method)
                    } else {
                        fail("服务器监听者收到了对话通知: $notif")
                    }
                }
            }
            assertEquals(listOf("future/global"), globalMethods)
        }
    }

    @Test
    fun disconnectEndsInFlightWriteWithoutReplay() = runBlocking {
        for (cancelRun in listOf(false, true)) {
            withTimeout(15.seconds) {
                val harness = ConnectionHarness()
                val statusEvents = harness.connection.listen(NotificationScope.Server)
                val runJob = launch { harness.connection.run() }
                try {
                    harness.reply(harness.transport.nextSent(), InitializeResult.serializer(), harness.identity)
                    waitForStatus(ConnectionStatus.Connected, statusEvents)

                    val write = async {
                        runCatching {
                            harness.connection.call(
                                RuntimeMethods.configSetDefaultModel,
                                SetDefaultModelParams(model = "test/model"),
                            )
                        }
                    }
                    val request = harness.transport.nextSent()
                    assertEquals("config/setDefaultModel", request.method)

                    if (cancelRun) {
                        runJob.cancel()
                    } else {
                        harness.transport.drop()
                    }

                    val writeResult = write.await()
                    assertEquals(
                        RuntimeConnectionException.Unconfirmed("config/setDefaultModel"),
                        writeResult.exceptionOrNull(),
                    )

                    if (!cancelRun) {
                        val retry = nextSleep(handshake = false, clock = harness.clock)
                        assertEquals(1.seconds, retry.delay)
                        harness.clock.advance(retry)

                        val nextInit = harness.transport.nextSent()
                        assertEquals("initialize", nextInit.method)
                        assertNotEquals(request.id, nextInit.id)

                        // 旧连接的回复不能配给新请求。
                        harness.reply(request, EmptyResult.serializer(), EmptyResult)
                        harness.reply(nextInit, InitializeResult.serializer(), harness.identity)
                        waitForStatus(ConnectionStatus.Reconnecting, statusEvents)
                        waitForStatus(ConnectionStatus.Connected, statusEvents)

                        val list = async { harness.connection.call(RuntimeMethods.conversationList, ListConversationsParams()) }
                        val nextReq = harness.transport.nextSent()
                        assertEquals("conversation/list", nextReq.method)
                        harness.reply(nextReq, ListConversationsResult.serializer(), ListConversationsResult(conversations = emptyList()))
                        list.await()
                        runJob.cancel()
                    }
                    runJob.join()
                    assertTrue(harness.transport.isClosed)
                    assertEquals(ConnectionStatus.Disconnected, harness.connection.status.value)
                } finally {
                    runJob.cancelAndJoin()
                    statusEvents.cancel()
                }
            }
        }
    }

    @Test
    fun retryBackoffSaturatesAndResetsAfterHandshake() = runBlocking {
        withTimeout(15.seconds) {
            val harness = ConnectionHarness()
            val statusEvents = harness.connection.listen(NotificationScope.Server)
            val runJob = launch { harness.connection.run() }
            try {
                for (seconds in listOf(1, 2, 4, 8, 10, 10)) {
                    harness.transport.nextSent()
                    harness.transport.drop()
                    val retry = nextSleep(handshake = false, clock = harness.clock)
                    assertEquals(seconds.seconds, retry.delay)
                    harness.clock.advance(retry)
                }
                harness.reply(harness.transport.nextSent(), InitializeResult.serializer(), harness.identity)
                waitForStatus(ConnectionStatus.Connected, statusEvents)
                harness.transport.drop()
                val retry = nextSleep(handshake = false, clock = harness.clock)
                assertEquals(1.seconds, retry.delay)
            } finally {
                runJob.cancelAndJoin()
                statusEvents.cancel()
            }
            assertEquals(7, harness.transport.opens)
            assertTrue(harness.clock.isIdle)
        }
    }

    @Test
    fun handshakeDeadlineClosesUnresponsiveTransport() = runBlocking {
        withTimeout(15.seconds) {
            val harness = ConnectionHarness()
            val runJob = launch { harness.connection.run() }
            try {
                harness.transport.nextSent()
                val handshake = nextSleep(handshake = true, clock = harness.clock)
                harness.clock.advance(handshake)
                val retry = nextSleep(handshake = false, clock = harness.clock)
                assertEquals(1.seconds, retry.delay)
                assertTrue(harness.transport.isClosed)
            } finally {
                runJob.cancelAndJoin()
            }
            assertTrue(harness.clock.isIdle)
        }
    }

    private enum class BlockedHandshake { Unauthorized, Version, InvalidRequest }

    @Test
    fun authorizationAndVersionErrorsStopRetrying() = runBlocking {
        for (failure in BlockedHandshake.entries) {
            withTimeout(15.seconds) {
                val harness = ConnectionHarness(unauthorized = failure == BlockedHandshake.Unauthorized)
                val runJob = launch { harness.connection.run() }
                try {
                    when (failure) {
                        BlockedHandshake.Unauthorized -> Unit
                        BlockedHandshake.Version -> {
                            val bad = harness.identity.copy(protocolVersion = "5")
                            harness.reply(harness.transport.nextSent(), InitializeResult.serializer(), bad)
                        }
                        BlockedHandshake.InvalidRequest -> {
                            val req = harness.transport.nextSent()
                            harness.transport.receive(
                                JSONRPCMessage.serializer(),
                                JSONRPCMessage(
                                    id = req.id,
                                    error = JSONRPCError(code = -32600, message = "unsupported protocol version"),
                                ),
                            )
                        }
                    }
                    runJob.join()
                    val expectedStatus = if (failure == BlockedHandshake.Unauthorized) {
                        ConnectionStatus.Unauthorized
                    } else {
                        ConnectionStatus.Incompatible
                    }
                    assertEquals(expectedStatus, harness.connection.status.value, failure.name)
                    assertNull(harness.connection.serverId.value, failure.name)
                    assertEquals(1, harness.transport.opens, failure.name)
                    assertTrue(harness.clock.isIdle, failure.name)
                } finally {
                    runJob.cancelAndJoin()
                }
            }
        }
    }

    @Test
    fun rpcErrorKeepsMethodCodeAndBusinessCode() = runBlocking {
        withTimeout(15.seconds) {
            val harness = ConnectionHarness()
            val statusEvents = harness.connection.listen(NotificationScope.Server)
            val runJob = launch { harness.connection.run() }
            try {
                harness.reply(harness.transport.nextSent(), InitializeResult.serializer(), harness.identity)
                waitForStatus(ConnectionStatus.Connected, statusEvents)

                val list = async {
                    runCatching { harness.connection.call(RuntimeMethods.conversationList, ListConversationsParams()) }
                }
                val request = harness.transport.nextSent()
                harness.transport.receive(
                    JSONRPCMessage.serializer(),
                    JSONRPCMessage(
                        id = request.id,
                        error = JSONRPCError(
                            code = -32000,
                            message = "list failed",
                            data = JSONRPCErrorData(code = "test_error"),
                        ),
                    ),
                )
                val thrown = list.await().exceptionOrNull()
                assertEquals(
                    RuntimeConnectionException.Rpc(
                        method = "conversation/list",
                        code = -32000,
                        rpcMessage = "list failed",
                        dataCode = "test_error",
                    ),
                    thrown,
                )
            } finally {
                runJob.cancelAndJoin()
                statusEvents.cancel()
            }
        }
    }

    private suspend fun collectNotificationTitles(channel: ReceiveChannel<ConnectionEvent>): List<String> {
        val titles = mutableListOf<String>()
        for (event in channel) {
            if (event is ConnectionEvent.Notification) {
                val notif = event.notification
                if (notif is ServerNotification.ConversationTitleUpdated) {
                    titles.add(notif.params.title)
                } else {
                    fail("对话监听者收到了其他通知: $notif")
                }
            }
        }
        return titles
    }
}

internal class ConnectionHarness(unauthorized: Boolean = false, jitter: Double = 1.0) {
    val clock = ManualConnectionClock()
    val transport = MemoryRuntimeTransport(unauthorized = unauthorized)
    val connection = RuntimeConnection(
        transport = transport,
        clientInfo = cat.vaala.openvaala.protocol.ClientInfo(name = "openvaala-android", version = "0.1.0"),
        handshakeTimeout = 30.seconds,
        sleep = { clock.sleep(it) },
        clock = clock.time,
        jitter = { jitter },
    )
    val identity = InitializeResult(
        serverInfo = ServerInfo(name = "Test Runtime"),
        protocolVersion = "6",
        serverID = "runtime-1",
    )

    suspend fun <T> reply(request: WireFrame, serializer: KSerializer<T>, result: T) {
        val elem = RuntimeJson.encodeToJsonElement(serializer, result)
        transport.receive(
            JSONRPCMessage.serializer(),
            JSONRPCMessage(id = request.id, result = elem),
        )
    }
}

internal data class WireFrame(val fields: JsonObject) {
    operator fun get(key: String): JsonElement? = fields[key]
    val id: JsonElement? get() = fields["id"]
    val method: String? get() = (fields["method"] as? JsonPrimitive)?.takeIf { it.isString }?.content
    val params: JsonObject? get() = fields["params"] as? JsonObject
}

internal class MemoryRuntimeTransport(private val unauthorized: Boolean = false) : RuntimeTransport {
    private val serial = Dispatchers.Default.limitedParallelism(1)
    @Volatile override var hasPendingWrites = false
    @Volatile var blockSend: CompletableDeferred<Unit>? = null
    private val sentFrames = Channel<WireFrame>(Channel.UNLIMITED)
    private var incoming = Channel<String>(Channel.UNLIMITED)
    @Volatile
    var opens: Int = 0
        private set
    @Volatile
    var isClosed: Boolean = true
        private set

    suspend fun nextSent(): WireFrame = sentFrames.receive()

    override suspend fun open() {
        withContext(serial) {
            opens += 1
            if (unauthorized) throw RuntimeTransportException.Unauthorized()
            incoming = Channel(Channel.UNLIMITED)
            isClosed = false
        }
    }

    override suspend fun sendText(json: String) {
        val closed = withContext(serial) { isClosed }
        if (closed) throw IOException("network connection lost")
        val obj = RuntimeJson.parseToJsonElement(json).jsonObject
        sentFrames.send(WireFrame(obj))
        blockSend?.await()
    }

    override suspend fun receiveText(): String {
        val ch = withContext(serial) {
            if (isClosed) throw IOException("network connection lost")
            incoming
        }
        return try {
            ch.receive()
        } catch (error: CancellationException) {
            throw error
        } catch (error: Throwable) {
            throw (error as? IOException) ?: IOException("network connection lost", error)
        }
    }

    override suspend fun close() {
        drop()
    }

    suspend fun drop() {
        withContext(serial) {
            isClosed = true
            incoming.close(IOException("network connection lost"))
        }
    }

    suspend fun <T> receive(serializer: KSerializer<T>, frame: T) {
        val json = RuntimeJson.encodeToString(serializer, frame)
        val ch = withContext(serial) { incoming }
        ch.trySend(json)
    }
}

internal class ManualConnectionClock {
    data class Sleep(val id: String, val delay: Duration)

    private val scheduled = Channel<Sleep>(Channel.UNLIMITED)
    private val waiters = ConcurrentHashMap<String, CompletableDeferred<Unit>>()

    val time = TestTimeSource()
    val isIdle: Boolean get() = waiters.isEmpty()

    suspend fun nextSleep(): Sleep {
        while (true) {
            val tick = scheduled.receive()
            if (waiters.containsKey(tick.id)) return tick
        }
    }

    suspend fun tick(seconds: Int) {
        val tick = nextSleep()
        assertEquals(seconds.seconds, tick.delay)
        advance(tick)
    }

    suspend fun sleep(delay: Duration) {
        val id = UUID.randomUUID().toString()
        val deferred = CompletableDeferred<Unit>()
        waiters[id] = deferred
        scheduled.send(Sleep(id, delay))
        try {
            deferred.await()
        } finally {
            waiters.remove(id)
        }
    }

    fun advance(sleep: Sleep, late: Duration = Duration.ZERO) {
        val waiter = waiters.remove(sleep.id) ?: return
        time += sleep.delay + late
        waiter.complete(Unit)
    }
}

internal suspend fun waitForStatus(expected: ConnectionStatus, events: ReceiveChannel<ConnectionEvent>) {
    for (event in events) {
        if (event is ConnectionEvent.StatusChanged && event.status == expected) return
    }
    throw CancellationException("event channel closed before $expected")
}

internal suspend fun nextSleep(handshake: Boolean, clock: ManualConnectionClock): ManualConnectionClock.Sleep {
    while (true) {
        val sleep = clock.nextSleep()
        if (if (handshake) sleep.delay == 30.seconds else sleep.delay <= 10.seconds) return sleep
    }
}
