package cat.vaala.openvaala.client

import java.io.EOFException
import java.io.IOException
import java.net.URLEncoder
import java.security.SecureRandom
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.cancelChildren
import kotlinx.coroutines.delay
import kotlinx.coroutines.job
import kotlinx.coroutines.Job
import kotlinx.coroutines.launch
import kotlinx.coroutines.ensureActive
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json
import okhttp3.Call
import okhttp3.Callback
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import okio.ByteString
import org.bouncycastle.crypto.params.X25519PrivateKeyParameters
import kotlin.coroutines.resumeWithException
import kotlin.time.Duration
import kotlin.time.Duration.Companion.seconds
import kotlin.time.TimeMark
import kotlin.time.TimeSource

// WorldRoute 是本次通过身份验证和登录的实际拨号路径。
sealed interface WorldRoute {
    data class Direct(val url: String) : WorldRoute
    data class Relay(val entry: String, val instance: String) : WorldRoute
}

// RelayTransport 负责 World 直连与 HRW 加密中继选路，并持有本次连接的加密通道。
class RelayTransport internal constructor(
    target: WorldTarget,
    private val token: String,
    private val allowsLocalPlaintext: Boolean,
    http: OkHttpClient,
    private val dialStagger: Duration,
    private val discoveryTimeout: Duration,
    private val discoveryTtl: Duration,
    private val candidateTimeout: Duration,
    private val loginBudget: Duration,
    private val nowMark: () -> TimeMark,
) : RuntimeTransport {
    constructor(
        target: WorldTarget,
        token: String,
        allowsLocalPlaintext: Boolean,
        http: OkHttpClient = newRuntimeHttpClient(),
    ) : this(
        target = target,
        token = token,
        allowsLocalPlaintext = allowsLocalPlaintext,
        http = http,
        dialStagger = 1.seconds,
        discoveryTimeout = 5.seconds,
        discoveryTtl = 60.seconds,
        candidateTimeout = 15.seconds,
        loginBudget = 10.seconds,
        nowMark = { TimeSource.Monotonic.markNow() },
    )

    @Volatile
    private var currentTarget: WorldTarget = target
    private val client: OkHttpClient = http.newBuilder()
        .addInterceptor(ServerEndpointPolicy(allowsLocalPlaintext))
        .build()

    private val serial = Dispatchers.Default.limitedParallelism(1)
    private val secureRandom = SecureRandom()
    private val _route = MutableStateFlow<WorldRoute?>(null)
    val route: StateFlow<WorldRoute?> = _route.asStateFlow()

    override val openingBudget: Duration
        get() = currentTarget.entries.let { (30 + it.directUrls.size + 2 * it.relays.size).seconds }

    override val hasPendingWrites: Boolean get() = (activeSession?.socket?.queueSize() ?: 0) > 0

    private var opening: Job? = null
    @Volatile
    private var activeSession: CandidateSocket? = null
    private var initializeDeadline: TimeSource.Monotonic.ValueTimeMark? = null
    private val discoveredInstances = mutableMapOf<String, CachedInstances>()

    override suspend fun getInitializeDeadline(): TimeSource.Monotonic.ValueTimeMark? =
        withContext(serial) { initializeDeadline }

    // 替换同一个目标下次拨号所用的入口；公钥不一致时忽略。
    suspend fun updateTarget(target: WorldTarget) {
        withContext(serial) {
            if (target.publicKey.contentEquals(currentTarget.publicKey)) {
                currentTarget = target
            }
        }
    }

    // 本轮使用固定目标竞速握手，只在胜出的通道上登录。
    override suspend fun open() = withContext(serial) {
        check(opening == null && activeSession == null) { "Close the transport before reopening" }
        opening = coroutineContext.job
        val target = currentTarget
        val http = client
        val random = secureRandom
        val timeout = candidateTimeout
        val sockets = mutableListOf<CandidateSocket>()
        try {
            // 1. 并行发现，按入队顺序错峰拨号。退出竞速作用域前收回所有未完成任务。
            val winner = coroutineScope {
                val routes = ArrayDeque<WorldRoute>()
                target.entries.directUrls.mapTo(routes) { WorldRoute.Direct(it) }
                val events = Channel<DialEvent>(Channel.UNLIMITED)
                var discovering = target.entries.relays.size
                for (entry in target.entries.relays) launch {
                    val instances = fetchInstances(entry)
                    val selected = if (instances.isEmpty()) listOf(entry) else RelayRouting.selectInstances(instances, target.publicKey)
                    events.send(Discovered(selected.map { WorldRoute.Relay(entry, it) }))
                }
                var dialing = 0
                var stagger: Job? = null
                var selected: CandidateSocket? = null
                while (selected == null) {
                    if (routes.isNotEmpty() && stagger == null) {
                        val route = routes.removeFirst()
                        val candidate = CandidateSocket(route)
                        sockets.add(candidate)
                        dialing++
                        val url = dialUrl(route, target.publicKey)
                        launch {
                            val connected = try {
                                url != null && withTimeoutOrNull(timeout) {
                                    candidate.dial(http, url, target.publicKey, random)
                                    true
                                } == true
                            } catch (error: RuntimeTransportException.UntrustedTarget) {
                                throw error
                            } catch (error: RuntimeTransportException.Unauthorized) {
                                throw error
                            } catch (_: IOException) {
                                false
                            }
                            if (!connected) candidate.close()
                            events.send(DialEnded(candidate, connected))
                        }
                        stagger = launch {
                            delay(dialStagger)
                            events.send(StaggerElapsed(candidate))
                        }
                    }
                    if (routes.isEmpty() && discovering == 0 && dialing == 0) throw IOException("无法连接到任何 World 入口")
                    when (val event = events.receive()) {
                        is Discovered -> {
                            discovering--
                            routes.addAll(event.routes)
                        }
                        is StaggerElapsed -> if (event.candidate === sockets.last()) stagger = null
                        is DialEnded -> {
                            dialing--
                            if (event.connected) selected = event.candidate
                            else if (event.candidate === sockets.last()) {
                                stagger?.cancel()
                                stagger = null
                            }
                        }
                    }
                }
                coroutineContext.cancelChildren()
                selected
            }
            sockets.filterNot { it === winner }.forEach { it.close() }
            coroutineContext.ensureActive()

            // 2. 登录和 initialize 共用绝对期限。只有本层超时转成网络错误。
            val deadline = TimeSource.Monotonic.markNow() + loginBudget
            initializeDeadline = deadline
            val reply = withTimeoutOrNull(loginBudget) {
                val payload = wireJson.encodeToString(LoginRequest.serializer(), LoginRequest(token))
                winner.send(payload)
                val json = winner.receive()
                try {
                    wireJson.decodeFromString(LoginReply.serializer(), json)
                } catch (_: Exception) {
                    throw WorldFrameException("invalid login reply")
                }
            } ?: throw IOException("World 登录超时")
            if (reply.error == "unauthorized") throw RuntimeTransportException.Unauthorized()
            if (reply.ok != true || reply.error != null) throw WorldFrameException("login rejected")
            coroutineContext.ensureActive()
            activeSession = winner
            _route.value = winner.route
        } finally {
            opening = null
            if (activeSession == null) {
                initializeDeadline = null
                sockets.forEach { it.close() }
            }
        }
    }

    override suspend fun sendText(json: String) = withContext(serial) {
        val session = activeSession ?: throw IOException("World relay is not connected")
        session.send(json)
    }

    override suspend fun receiveText(): String = withContext(serial) {
        val session = activeSession ?: throw IOException("World relay is not connected")
        session.receive()
    }

    override suspend fun close() = withContext(serial) {
        val dialing = opening
        dialing?.cancel()
        activeSession?.close()
        activeSession = null
        initializeDeadline = null
        _route.value = null
        dialing?.join()
        Unit
    }

    private sealed interface DialEvent
    // 发现任务完成后把选中的中继实例加入拨号队列。
    private data class Discovered(val routes: List<WorldRoute>) : DialEvent
    // 每次错峰计时结束后允许发起下一个候选。
    private data class StaggerElapsed(val candidate: CandidateSocket) : DialEvent
    // 单个候选完成验签或连接失败时交付结果。
    private data class DialEnded(val candidate: CandidateSocket, val connected: Boolean) : DialEvent

    private fun dialUrl(route: WorldRoute, targetKey: ByteArray): String? {
        // 1. 构造候选 URL，不合规的明文入口直接跳过以便混合列表继续尝试 TLS 候选。
        val raw: String
        val path: String
        val query = mutableListOf("target" to WorldTarget.base64Url(targetKey))
        when (route) {
            is WorldRoute.Direct -> {
                raw = route.url
                path = "/world/v1/direct"
                query.add("purpose" to "rpc")
            }
            is WorldRoute.Relay -> {
                raw = route.instance
                path = "/world/v1/relay/dial"
            }
        }
        return requestUrl(raw, path, websocket = true, query = query)
    }

    // 一条匿名候选只持有自己的握手、消息队列和加密通道。
    private class CandidateSocket(val route: WorldRoute) : WebSocketListener() {
        private val opened = CompletableDeferred<Unit>()
        private val incoming = Channel<ByteArray>(Channel.UNLIMITED)
        private lateinit var channel: WorldRPCChannel
        var socket: WebSocket? = null
            private set

        suspend fun dial(client: OkHttpClient, url: String, targetKey: ByteArray, secureRandom: SecureRandom) {
            // 1. 为本候选生成临时密钥，升级 WebSocket 并验证 ready。
            val privateKey = X25519PrivateKeyParameters(secureRandom)
            val channelId = ByteArray(16).also { secureRandom.nextBytes(it) }
            val hello = WorldRPCChannel.hello(channelId, targetKey, privateKey.generatePublicKey().encoded)
            val connection = client.newWebSocket(Request.Builder().url(url).build(), this)
            socket = connection
            opened.await()
            if (!connection.send(ByteString.of(*hello))) throw IOException("failed to send World hello")
            channel = WorldRPCChannel(privateKey, hello, incoming.receive())
        }

        fun send(json: String) {
            val frame = channel.seal(json.toByteArray(Charsets.UTF_8))
            if (socket?.send(ByteString.of(*frame)) != true) throw IOException("World WebSocket send failed")
        }

        suspend fun receive(): String = channel.open(incoming.receive()).decodeToString(throwOnInvalidSequence = true)

        fun close() {
            socket?.cancel()
            socket = null
            incoming.close(EOFException("World relay closed"))
        }

        override fun onOpen(webSocket: WebSocket, response: Response) {
            opened.complete(Unit)
        }

        override fun onMessage(webSocket: WebSocket, bytes: ByteString) {
            if (bytes.size > WorldRPCChannel.MAXIMUM_FRAME_SIZE) {
                val err = WorldFrameException("frame exceeds maximum size")
                incoming.close(err)
                webSocket.cancel()
                return
            }
            incoming.trySend(bytes.toByteArray())
        }

        override fun onMessage(webSocket: WebSocket, text: String) {
            val err = WorldFrameException("unexpected text frame on World WebSocket")
            incoming.close(err)
            webSocket.cancel()
        }

        override fun onClosing(webSocket: WebSocket, code: Int, reason: String) {
            webSocket.close(1000, null)
            incoming.close(EOFException("World WebSocket closed: $code"))
        }

        override fun onClosed(webSocket: WebSocket, code: Int, reason: String) {
            incoming.close(EOFException("World WebSocket closed: $code"))
        }

        override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) {
            val error = if (response?.code == 401) RuntimeTransportException.Unauthorized() else t
            opened.completeExceptionally(error)
            incoming.close(error)
        }
    }

    // 发现中继实例，60 秒内复用缓存；404/空表覆盖旧表，超时或 5xx 沿用旧表。
    private suspend fun fetchInstances(entry: String): List<String> {
        val cached = discoveredInstances[entry]
        if (cached != null && cached.expires.hasNotPassedNow()) {
            return cached.instances
        }
        val url = requestUrl(entry, "/world/v1/relay/instances", websocket = false) ?: return emptyList()
        var instances = cached?.instances ?: emptyList()

        try {
            val (code, body) = withTimeoutOrNull(discoveryTimeout) { executeGet(url) } ?: throw IOException("中继发现超时")
            when {
                code == 404 -> instances = emptyList()
                code in 200..299 -> {
                    val parsed = wireJson.decodeFromString(InstanceList.serializer(), body)
                    val list = parsed.instances
                    if (list != null && list.all { WorldTarget.parseEntryUri(it) != null }) {
                        instances = list
                    }
                }
            }
        } catch (error: CancellationException) {
            throw error
        } catch (_: Exception) {
            // 网络、状态码或 JSON 异常时沿用旧列表（无旧列表为空），照常刷新缓存窗口。
        }

        discoveredInstances[entry] = CachedInstances(instances, nowMark() + discoveryTtl)
        return instances
    }

    private suspend fun executeGet(url: String): Pair<Int, String> = suspendCancellableCoroutine { continuation ->
        val call = client.newCall(Request.Builder().url(url).get().build())
        continuation.invokeOnCancellation { call.cancel() }
        call.enqueue(object : Callback {
            override fun onFailure(call: Call, e: IOException) {
                continuation.resumeWithException(e)
            }

            override fun onResponse(call: Call, response: Response) {
                continuation.resumeWith(runCatching { response.use { it.code to it.body?.string().orEmpty() } })
            }
        })
    }

    // 保留入口基础路径并拼上 World 子路径；拒绝不允许的明文目标。
    private fun requestUrl(
        raw: String,
        path: String,
        websocket: Boolean,
        query: List<Pair<String, String>> = emptyList(),
    ): String? {
        val uri = WorldTarget.parseEntryUri(raw) ?: return null
        val scheme = uri.scheme?.lowercase() ?: return null
        val host = uri.host ?: return null
        val tls = scheme == "https" || scheme == "wss"
        if (!tls && (!allowsLocalPlaintext || !ServerEndpointPolicy.isLocalHost(host))) {
            return null
        }
        val outScheme = if (websocket) {
            if (tls) "wss" else "ws"
        } else {
            if (tls) "https" else "http"
        }
        val prefix = (uri.rawPath ?: "").trimEnd('/')
        val fullPath = if (prefix.endsWith(path)) prefix else prefix + path
        val portSuffix = if (uri.port == -1) "" else ":${uri.port}"
        val querySuffix = if (query.isEmpty()) "" else {
            "?" + query.joinToString("&") { (k, v) ->
                "${URLEncoder.encode(k, "UTF-8")}=${URLEncoder.encode(v, "UTF-8")}"
            }
        }
        return "$outScheme://$host$portSuffix$fullPath$querySuffix"
    }

    private data class CachedInstances(val instances: List<String>, val expires: TimeMark)

    @Serializable
    private data class InstanceList(val instances: List<String>? = null)

    @Serializable
    private data class LoginRequest(val token: String)

    @Serializable
    private data class LoginReply(val ok: Boolean? = null, val error: String? = null)

    companion object {
        private val wireJson = Json { ignoreUnknownKeys = true }
    }
}
