package cat.vaala.openvaala.client

import java.io.IOException
import java.nio.ByteBuffer
import java.nio.ByteOrder
import java.security.SecureRandom
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicInteger
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeout
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import okhttp3.mockwebserver.Dispatcher
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.RecordedRequest
import okio.ByteString
import org.bouncycastle.crypto.agreement.X25519Agreement
import org.bouncycastle.crypto.digests.SHA256Digest
import org.bouncycastle.crypto.engines.AESEngine
import org.bouncycastle.crypto.generators.HKDFBytesGenerator
import org.bouncycastle.crypto.modes.GCMBlockCipher
import org.bouncycastle.crypto.params.AEADParameters
import org.bouncycastle.crypto.params.Ed25519PrivateKeyParameters
import org.bouncycastle.crypto.params.HKDFParameters
import org.bouncycastle.crypto.params.KeyParameter
import org.bouncycastle.crypto.params.X25519PrivateKeyParameters
import org.bouncycastle.crypto.params.X25519PublicKeyParameters
import org.bouncycastle.crypto.signers.Ed25519Signer
import org.junit.jupiter.api.Assertions.assertEquals
import org.junit.jupiter.api.Assertions.assertNull
import org.junit.jupiter.api.Assertions.assertThrows
import org.junit.jupiter.api.Assertions.assertTrue
import org.junit.jupiter.api.Test
import kotlin.time.Duration.Companion.milliseconds
import kotlin.time.Duration.Companion.seconds
import kotlin.time.TestTimeSource

class RelayTransportTest {
    private val random = SecureRandom()

    @Test
    fun runtimeRetriesLoginTimeoutButNotCancellationOrUnauthorized() = runBlocking {
        for (scenario in listOf("timeout", "cancel", "unauthorized", "401")) withTimeout(8.seconds) {
            val key = Ed25519PrivateKeyParameters(random)
            val login = CompletableDeferred<Unit>()
            val attempts = AtomicInteger()
            MockWebServer().use { server ->
                if (scenario == "401") server.enqueue(MockResponse().setResponseCode(401))
                else server.dispatcher = worldPeerDispatcher(
                    key, expectedToken = if (scenario == "unauthorized") "other" else "tok",
                    onLogin = { attempts.incrementAndGet(); login.complete(Unit) },
                    skipLoginReply = { scenario != "unauthorized" && attempts.get() == 1 },
                    onClientFrame = { seq, text, reply ->
                        if (seq == 2uL) {
                            val id = Json.parseToJsonElement(text).jsonObject["id"]
                            reply("""{"id":$id,"result":{"protocol_version":"6","server_id":"srv-1","server_info":{"name":"test"}}}""")
                        }
                    },
                )
                server.start()
                val entry = "http://127.0.0.1:${server.port}"
                val target = WorldTarget(null, null, null, key.generatePublicKey().encoded, WorldTarget.Entries(listOf(entry)))
                val transport = RelayTransport(target, "tok", true, newRuntimeHttpClient(), 1.seconds,
                    5.seconds, 60.seconds, 15.seconds, 500.milliseconds, { kotlin.time.TimeSource.Monotonic.markNow() })
                val connection = RuntimeConnection(transport)
                val events = connection.listen(NotificationScope.Server)
                val runner = launch { connection.run() }
                try {
                    if (scenario != "401") login.await()
                    when (scenario) {
                        "timeout" -> {
                            waitForStatus(ConnectionStatus.Reconnecting, events)
                            assertNull(transport.route.value)
                            connection.reconnect()
                            waitForStatus(ConnectionStatus.Connected, events)
                            assertEquals("srv-1", connection.serverId.value)
                        }
                        "cancel" -> runner.cancelAndJoin()
                        else -> {
                            runner.join()
                            assertEquals(ConnectionStatus.Unauthorized, connection.status.value)
                        }
                    }
                    assertEquals(if (scenario == "timeout") 2 else 1, server.requestCount)
                } finally {
                    runner.cancelAndJoin()
                }
                assertNull(transport.route.value)
            }
        }
    }

    @Test
    fun staggeredRaceCancelsSlowDiscoveryAndOnlyOnePeerGetsCredentials() = runBlocking {
        for (scenario in listOf("blackhole", "simultaneous", "failed", "close")) withTimeout(8.seconds) {
            val key = Ed25519PrivateKeyParameters(random)
            val logins = AtomicInteger()
            val ready = CountDownLatch(2)
            val closed = CompletableDeferred<Unit>()
            val hello = CompletableDeferred<Unit>()
            MockWebServer().use { server ->
                server.dispatcher = object : Dispatcher() {
                    override fun dispatch(request: RecordedRequest): MockResponse {
                        val path = request.path.orEmpty()
                        if (path.contains("/instances")) return MockResponse().setSocketPolicy(okhttp3.mockwebserver.SocketPolicy.NO_RESPONSE)
                        if (path.startsWith("/first")) {
                            if (scenario == "failed") return MockResponse().setResponseCode(503)
                            if (scenario != "simultaneous") return MockResponse().withWebSocketUpgrade(object : WebSocketListener() {
                                override fun onMessage(webSocket: WebSocket, bytes: ByteString) { hello.complete(Unit) }
                                override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) { closed.complete(Unit) }
                            })
                        }
                        return worldPeerUpgrade(key, "tok", onLogin = { logins.incrementAndGet() }, beforeReady = {
                            if (scenario == "simultaneous") { ready.countDown(); ready.await(4, TimeUnit.SECONDS) }
                        })
                    }
                }
                server.start()
                val base = "http://127.0.0.1:${server.port}"
                val routes = WorldTarget.Entries(listOf("$base/first", "$base/second"), listOf("$base/relay", "$base/other"))
                val target = WorldTarget(null, null, null, key.generatePublicKey().encoded, routes)
                val transport = RelayTransport(target, "tok", true)
                val start = System.nanoTime()
                val runner = launch { transport.open() }
                try {
                    if (scenario == "close") {
                        hello.await()
                        transport.close()
                        runner.join()
                        assertTrue(runner.isCancelled)
                        assertEquals(0, logins.get())
                        closed.await()
                    } else {
                        runner.join()
                        val elapsed = (System.nanoTime() - start) / 1_000_000
                        if (scenario == "failed") assertTrue(elapsed < 1000, "明确失败后应立即补拨：$elapsed ms")
                        else assertTrue(elapsed in 900..4000, "错峰耗时：$elapsed ms")
                        assertEquals(1, logins.get())
                        if (scenario == "simultaneous") assertEquals(0L, ready.count)
                        if (scenario == "blackhole") closed.await()
                        assertEquals(4, server.requestCount)
                    }
                } finally {
                    runner.cancelAndJoin()
                    transport.close()
                }
            }
        }
    }

    @Test
    fun openingBudgetCoversAllRelayEntries() {
        val key = ByteArray(32) { 7 }
        val cases = listOf(
            0 to 31.seconds,
            1 to 32.seconds,
            3 to 36.seconds,
        )
        for ((relayCount, expected) in cases) {
            val relays = (1..relayCount).map { "https://relay-$it.example" }
            val directs = if (relayCount == 0) listOf("https://direct.example") else emptyList()
            val target = WorldTarget(null, null, null, key, WorldTarget.Entries(directs, relays))
            val transport = RelayTransport(target, token = "t", allowsLocalPlaintext = false)
            assertEquals(expected, transport.openingBudget, "relayCount=$relayCount")
        }
    }

    @Test
    fun rejectsPublicPlaintextEvenWhenLANIsAllowed() = runBlocking {
        val target = WorldTarget(
            name = null,
            node = null,
            domain = null,
            publicKey = ByteArray(32) { 7 },
            entries = WorldTarget.Entries(
                directUrls = listOf("http://192.0.2.1:28880"),
                relays = listOf("ws://192.0.2.1:28881"),
            ),
        )
        val transport = RelayTransport(target, token = "not-a-real-token", allowsLocalPlaintext = true)
        assertEquals(33.seconds, transport.openingBudget)
        assertThrows(IOException::class.java) {
            runBlocking { transport.open() }
        }
        assertNull(transport.route.value)
    }

    @Test
    fun invalidReadyStopsBeforeCredentials() = runBlocking {
        val signingKey = Ed25519PrivateKeyParameters(random)
        val targetKey = signingKey.generatePublicKey().encoded
        val receivedAfterReady = CopyOnWriteArrayList<ByteArray>()
        val closedLatch = CountDownLatch(1)

        MockWebServer().use { first ->
            MockWebServer().use { second ->
                first.enqueue(
                    MockResponse().withWebSocketUpgrade(object : WebSocketListener() {
                        private var gotHello = false
                        override fun onMessage(webSocket: WebSocket, bytes: ByteString) {
                            if (!gotHello) {
                                gotHello = true
                                val hello = bytes.toByteArray()
                                assertEquals(83, hello.size)
                                val badReady = buildReady(signingKey, hello, tamperSignature = true).first
                                webSocket.send(ByteString.of(*badReady))
                            } else {
                                receivedAfterReady.add(bytes.toByteArray())
                            }
                        }

                        override fun onClosed(webSocket: WebSocket, code: Int, reason: String) {
                            closedLatch.countDown()
                        }

                        override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) {
                            closedLatch.countDown()
                        }
                    }),
                )
                second.enqueue(MockResponse().setResponseCode(500))
                first.start()
                second.start()

                val target = WorldTarget(
                    name = null,
                    node = null,
                    domain = null,
                    publicKey = targetKey,
                    entries = WorldTarget.Entries(
                        directUrls = listOf("http://127.0.0.1:${first.port}/prefix", "http://127.0.0.1:${second.port}/prefix"),
                        relays = emptyList(),
                    ),
                )
                val transport = RelayTransport(target, token = "secret-must-not-be-sent", allowsLocalPlaintext = true)
                assertThrows(RuntimeTransportException.UntrustedTarget::class.java) {
                    runBlocking { transport.open() }
                }
                assertNull(transport.route.value)
                closedLatch.await(3, TimeUnit.SECONDS)
                assertTrue(receivedAfterReady.isEmpty(), "bad ready must prevent sending credentials")
            }
        }
    }

    @Test
    fun deadPreferredInstanceFallsBackToSecond() = runBlocking {
        val signingKey = Ed25519PrivateKeyParameters(random)
        val targetKey = signingKey.generatePublicKey().encoded

        MockWebServer().use { discovery ->
            MockWebServer().use { alive ->
                // 找一个确定拒绝连接的本地死端口。
                val deadPort = MockWebServer().use { tmp ->
                    tmp.start()
                    tmp.port
                }
                alive.dispatcher = worldPeerDispatcher(signingKey, expectedToken = "good-token")
                alive.start()

                val deadUrl = "http://127.0.0.1:$deadPort"
                val aliveUrl = "http://127.0.0.1:${alive.port}"
                // 通过调整前缀让 HRW 稳定把 deadUrl 排在第一位，aliveUrl 排第二位。
                val rankedDeadCandidate = generateSequence(0) { it + 1 }.firstNotNullOf { suffix ->
                    val candidateDead = "$deadUrl/dead-$suffix"
                    val order = RelayRouting.selectInstances(listOf(candidateDead, aliveUrl), targetKey)
                    if (order.first() == candidateDead) candidateDead else null
                }

                discovery.dispatcher = object : Dispatcher() {
                    override fun dispatch(request: RecordedRequest): MockResponse {
                        if (request.path == "/world/v1/relay/instances") {
                            return MockResponse().setResponseCode(200)
                                .setBody("""{"instances":["$rankedDeadCandidate","$aliveUrl"]}""")
                        }
                        return MockResponse().setResponseCode(404)
                    }
                }
                discovery.start()

                val entry = "http://127.0.0.1:${discovery.port}"
                val target = WorldTarget(null, null, null, targetKey, WorldTarget.Entries(emptyList(), listOf(entry)))
                val transport = RelayTransport(target, token = "good-token", allowsLocalPlaintext = true)
                try {
                    transport.open()
                    assertEquals(WorldRoute.Relay(entry = entry, instance = aliveUrl), transport.route.value)
                } finally {
                    transport.close()
                }
            }
        }
    }

    @Test
    fun discoveryCacheRules() = runBlocking {
        val signingKey = Ed25519PrivateKeyParameters(random)
        val targetKey = signingKey.generatePublicKey().encoded

        // 场景 1：404 -> 直拨 entry。
        MockWebServer().use { entryServer ->
            entryServer.dispatcher = object : Dispatcher() {
                override fun dispatch(request: RecordedRequest): MockResponse = when {
                    request.path == "/prefix/world/v1/relay/instances" -> MockResponse().setResponseCode(404)
                    request.path?.startsWith("/prefix/world/v1/relay/dial") == true ->
                        worldPeerUpgrade(signingKey, expectedToken = "tok")
                    else -> MockResponse().setResponseCode(404)
                }
            }
            entryServer.start()
            val entry = "http://127.0.0.1:${entryServer.port}/prefix"
            val target = WorldTarget(null, null, null, targetKey, WorldTarget.Entries(emptyList(), listOf(entry)))
            val transport = RelayTransport(target, token = "tok", allowsLocalPlaintext = true)
            try {
                transport.open()
                assertEquals(WorldRoute.Relay(entry, entry), transport.route.value)
            } finally {
                transport.close()
            }
        }

        // 场景 2 & 3：{"instances":[instance]} 缓存 -> 过期遇 500 沿用旧表 -> 再过期遇 {"instances":[]} 覆盖旧表并直拨 entry。
        MockWebServer().use { entryServer ->
            MockWebServer().use { instanceServer ->
                instanceServer.dispatcher = worldPeerDispatcher(signingKey, expectedToken = "tok")
                instanceServer.start()
                val instanceUrl = "http://127.0.0.1:${instanceServer.port}"
                val phase = AtomicInteger(0)

                entryServer.dispatcher = object : Dispatcher() {
                    override fun dispatch(request: RecordedRequest): MockResponse = when {
                        request.path == "/world/v1/relay/instances" -> when (phase.getAndIncrement()) {
                            0 -> MockResponse().setResponseCode(200).setBody("""{"instances":["$instanceUrl"]}""")
                            1 -> MockResponse().setResponseCode(500)
                            else -> MockResponse().setResponseCode(200).setBody("""{"instances":[]}""")
                        }
                        request.path?.startsWith("/world/v1/relay/dial") == true ->
                            worldPeerUpgrade(signingKey, expectedToken = "tok")
                        else -> MockResponse().setResponseCode(404)
                    }
                }
                entryServer.start()

                val clock = TestTimeSource()
                val entry = "http://127.0.0.1:${entryServer.port}"
                val target = WorldTarget(null, null, null, targetKey, WorldTarget.Entries(emptyList(), listOf(entry)))
                val transport = RelayTransport(
                    target = target,
                    token = "tok",
                    allowsLocalPlaintext = true,
                    http = newRuntimeHttpClient(),
                    dialStagger = 1.seconds,
                    discoveryTimeout = 500.milliseconds,
                    discoveryTtl = 60.seconds,
                    candidateTimeout = 5.seconds,
                    loginBudget = 5.seconds,
                    nowMark = { clock.markNow() },
                )

                // 首次发现命中 instanceUrl。
                transport.open()
                assertEquals(WorldRoute.Relay(entry, instanceUrl), transport.route.value)
                transport.close()

                // 缓存过期后发现返回 500 -> 沿用旧表 instanceUrl。
                clock += 61.seconds
                transport.open()
                assertEquals(WorldRoute.Relay(entry, instanceUrl), transport.route.value)
                transport.close()

                // 再次过期后发现返回 {"instances":[]} -> 覆盖旧表，直拨 entry。
                clock += 61.seconds
                transport.open()
                assertEquals(WorldRoute.Relay(entry, entry), transport.route.value)
                transport.close()
            }
        }

        // 场景 4：无缓存且发现超时 -> 当空表直拨 entry。
        MockWebServer().use { entryServer ->
            entryServer.dispatcher = object : Dispatcher() {
                override fun dispatch(request: RecordedRequest): MockResponse = when {
                    request.path == "/world/v1/relay/instances" ->
                        MockResponse().setResponseCode(200).setHeadersDelay(2, TimeUnit.SECONDS)
                            .setBody("""{"instances":["http://127.0.0.1:1"]}""")
                    request.path?.startsWith("/world/v1/relay/dial") == true ->
                        worldPeerUpgrade(signingKey, expectedToken = "tok")
                    else -> MockResponse().setResponseCode(404)
                }
            }
            entryServer.start()
            val entry = "http://127.0.0.1:${entryServer.port}"
            val target = WorldTarget(null, null, null, targetKey, WorldTarget.Entries(emptyList(), listOf(entry)))
            val transport = RelayTransport(
                target = target,
                token = "tok",
                allowsLocalPlaintext = true,
                http = newRuntimeHttpClient(),
                dialStagger = 1.seconds,
                discoveryTimeout = 200.milliseconds,
                discoveryTtl = 60.seconds,
                candidateTimeout = 5.seconds,
                loginBudget = 5.seconds,
                nowMark = { TestTimeSource().markNow() },
            )
            try {
                transport.open()
                assertEquals(WorldRoute.Relay(entry, entry), transport.route.value)
            } finally {
                transport.close()
            }
        }
    }

    @Test
    fun wrongTokenLogsInOnceAndReportsUnauthorized() = runBlocking {
        val signingKey = Ed25519PrivateKeyParameters(random)
        val targetKey = signingKey.generatePublicKey().encoded
        val loginAttempts = AtomicInteger(0)

        MockWebServer().use { first ->
            MockWebServer().use { second ->
                first.dispatcher = worldPeerDispatcher(signingKey, expectedToken = "real-token", onLogin = {
                    loginAttempts.incrementAndGet()
                })
                second.dispatcher = worldPeerDispatcher(signingKey, expectedToken = "real-token")
                first.start()
                second.start()

                val target = WorldTarget(
                    name = null,
                    node = null,
                    domain = null,
                    publicKey = targetKey,
                    entries = WorldTarget.Entries(
                        directUrls = listOf("http://127.0.0.1:${first.port}", "http://127.0.0.1:${second.port}"),
                        relays = emptyList(),
                    ),
                )
                val transport = RelayTransport(target, token = "wrong-token", allowsLocalPlaintext = true)
                assertThrows(RuntimeTransportException.Unauthorized::class.java) {
                    runBlocking { transport.open() }
                }
                assertEquals(1, loginAttempts.get())
                assertEquals(0, second.requestCount)
                assertNull(transport.route.value)
            }
        }
    }

    @Test
    fun initializeIsSecondEncryptedFrame() = runBlocking {
        val signingKey = Ed25519PrivateKeyParameters(random)
        val targetKey = signingKey.generatePublicKey().encoded
        val receivedFrames = CopyOnWriteArrayList<Pair<ULong, String>>()

        MockWebServer().use { server ->
            server.dispatcher = worldPeerDispatcher(
                signingKey = signingKey,
                expectedToken = "tok",
                onClientFrame = { seq, text, sendReply ->
                    receivedFrames.add(seq to text)
                    if (seq == 2uL) {
                        sendReply("""{"id":1,"result":{"protocol_version":"6","server_id":"srv-1","server_info":{"name":"test"}}}""")
                    }
                },
            )
            server.start()

            val entry = "http://127.0.0.1:${server.port}"
            val target = WorldTarget(null, null, null, targetKey, WorldTarget.Entries(listOf(entry), emptyList()))
            val transport = RelayTransport(target, token = "tok", allowsLocalPlaintext = true)
            try {
                transport.open()
                val initRequest = """{"id":1,"method":"initialize","params":{"protocol_version":"6"}}"""
                transport.sendText(initRequest)
                val reply = transport.receiveText()
                assertTrue(reply.contains("srv-1"))
                assertEquals(2, receivedFrames.size)
                assertEquals(1uL, receivedFrames[0].first)
                assertTrue(receivedFrames[0].second.contains(""""token":"tok""""))
                assertEquals(2uL, receivedFrames[1].first)
                assertEquals(initRequest, receivedFrames[1].second)
            } finally {
                transport.close()
            }
        }
    }

    private fun buildReady(
        signingKey: Ed25519PrivateKeyParameters,
        hello: ByteArray,
        tamperSignature: Boolean = false,
    ): Pair<ByteArray, X25519PrivateKeyParameters> {
        val serverEphemeral = X25519PrivateKeyParameters(random)
        val pub = serverEphemeral.generatePublicKey().encoded
        val signer = Ed25519Signer()
        signer.init(true, signingKey)
        signer.update(WorldRPCChannel.PREAMBLE, 0, WorldRPCChannel.PREAMBLE.size)
        signer.update(hello, 0, hello.size)
        signer.update(pub, 0, pub.size)
        val sig = signer.generateSignature()
        if (tamperSignature) sig[0] = (sig[0].toInt() xor 1).toByte()
        return (pub + sig) to serverEphemeral
    }

    private fun worldPeerDispatcher(
        signingKey: Ed25519PrivateKeyParameters,
        expectedToken: String,
        onLogin: () -> Unit = {},
        beforeReady: () -> Unit = {},
        skipLoginReply: () -> Boolean = { false },
        onClientFrame: (ULong, String, (String) -> Unit) -> Unit = { _, _, _ -> },
    ): Dispatcher = object : Dispatcher() {
        override fun dispatch(request: RecordedRequest): MockResponse =
            worldPeerUpgrade(signingKey, expectedToken, onLogin, beforeReady, skipLoginReply, onClientFrame)
    }

    private fun worldPeerUpgrade(
        signingKey: Ed25519PrivateKeyParameters,
        expectedToken: String,
        onLogin: () -> Unit = {},
        beforeReady: () -> Unit = {},
        skipLoginReply: () -> Boolean = { false },
        onClientFrame: (ULong, String, (String) -> Unit) -> Unit = { _, _, _ -> },
    ): MockResponse = MockResponse().withWebSocketUpgrade(object : WebSocketListener() {
        private var channel: TestServerWorldChannel? = null

        override fun onMessage(webSocket: WebSocket, bytes: ByteString) {
            val raw = bytes.toByteArray()
            val active = channel
            if (active == null) {
                val (ready, ephemeral) = buildReady(signingKey, raw)
                val created = TestServerWorldChannel(ephemeral, raw, ready)
                channel = created
                beforeReady()
                webSocket.send(ByteString.of(*ready))
                return
            }
            val (seq, plaintext) = active.open(raw)
            val text = plaintext.decodeToString()
            onClientFrame(seq, text) { reply ->
                webSocket.send(ByteString.of(*active.seal(reply.toByteArray(Charsets.UTF_8))))
            }
            if (seq == 1uL) {
                onLogin()
                if (skipLoginReply()) return
                val token = Json.parseToJsonElement(text).jsonObject["token"]?.jsonPrimitive?.content
                val reply = if (token == expectedToken) """{"ok":true}""" else """{"error":"unauthorized"}"""
                webSocket.send(ByteString.of(*active.seal(reply.toByteArray(Charsets.UTF_8))))
            }
        }
    })

    // 测试专用的 World v3 responder 端加密通道（方向与拨号端相反）。
    private class TestServerWorldChannel(
        privateKey: X25519PrivateKeyParameters,
        hello: ByteArray,
        ready: ByteArray,
    ) {
        private val channelId = hello.copyOfRange(3, 19)
        private val receivingKey: KeyParameter
        private val sendingKey: KeyParameter
        private var sent: ULong = 0uL
        private var received: ULong = 0uL

        init {
            val clientEphemeral = hello.copyOfRange(51, 83)
            val sharedSecret = ByteArray(32)
            val agreement = X25519Agreement()
            agreement.init(privateKey)
            agreement.calculateAgreement(X25519PublicKeyParameters(clientEphemeral, 0), sharedSecret, 0)
            val info = WorldRPCChannel.PREAMBLE + hello + ready
            val keys = ByteArray(64)
            val hkdf = HKDFBytesGenerator(SHA256Digest())
            hkdf.init(HKDFParameters(sharedSecret, channelId, info))
            hkdf.generateBytes(keys, 0, keys.size)
            receivingKey = KeyParameter(keys, 0, 32)
            sendingKey = KeyParameter(keys, 32, 32)
        }

        fun seal(plaintext: ByteArray): ByteArray {
            val nextSeq = sent + 1uL
            val seqBytes = ByteBuffer.allocate(8).order(ByteOrder.LITTLE_ENDIAN).putLong(nextSeq.toLong()).array()
            val nonce = ByteArray(12).also { System.arraycopy(seqBytes, 0, it, 4, 8) }
            val cipher = GCMBlockCipher.newInstance(AESEngine.newInstance())
            cipher.init(true, AEADParameters(sendingKey, 128, nonce, channelId))
            val encoded = byteArrayOf(0) + plaintext
            val out = ByteArray(8 + cipher.getOutputSize(encoded.size))
            System.arraycopy(seqBytes, 0, out, 0, 8)
            var written = 8
            written += cipher.processBytes(encoded, 0, encoded.size, out, written)
            written += cipher.doFinal(out, written)
            sent = nextSeq
            return if (written == out.size) out else out.copyOf(written)
        }

        fun open(frame: ByteArray): Pair<ULong, ByteArray> {
            val seq = ByteBuffer.wrap(frame, 0, 8).order(ByteOrder.LITTLE_ENDIAN).long.toULong()
            assertEquals(received + 1uL, seq)
            val nonce = ByteArray(12).also { System.arraycopy(frame, 0, it, 4, 8) }
            val cipher = GCMBlockCipher.newInstance(AESEngine.newInstance())
            cipher.init(false, AEADParameters(receivingKey, 128, nonce, channelId))
            val out = ByteArray(cipher.getOutputSize(frame.size - 8))
            var written = cipher.processBytes(frame, 8, frame.size - 8, out, 0)
            written += cipher.doFinal(out, written)
            received = seq
            assertEquals(0.toByte(), out[0])
            return seq to out.copyOfRange(1, written)
        }
    }
}
