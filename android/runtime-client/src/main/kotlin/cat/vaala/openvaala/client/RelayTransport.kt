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
import kotlinx.coroutines.withTimeout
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
import kotlin.coroutines.resume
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
    private val directBudget: Duration,
    private val discoveryTimeout: Duration,
    private val discoveryTtl: Duration,
    private val relayCandidateTimeout: Duration,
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
        directBudget = 2.seconds,
        discoveryTimeout = 5.seconds,
        discoveryTtl = 60.seconds,
        relayCandidateTimeout = 15.seconds,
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
        get() = (12 + currentTarget.entries.relays.size * 35).seconds

    private var activeSession: ActiveRelaySession? = null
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

    // 按 World 直连优先、再发现中继按 HRW 前两名拨号的顺序建立加密通道；登录成功后公布 route。
    override suspend fun open() {
        // 1. 捕获本次目标并初始化会话占位；重复打开前必须先关闭。
        val (target, session) = withContext(serial) {
            check(activeSession == null) { "Close the transport before reopening" }
            val created = ActiveRelaySession()
            activeSession = created
            initializeDeadline = null
            _route.value = null
            currentTarget to created
        }

        try {
            // 2. 所有直连入口共享 2 秒总预算。
            val directDeadline = nowMark() + directBudget
            for (url in target.entries.directUrls) {
                val remaining = -directDeadline.elapsedNow()
                if (remaining <= Duration.ZERO) break
                if (dial(WorldRoute.Direct(url), target.publicKey, session, remaining)) return
            }

            // 3. 依次发现中继；有实例列表时只试 HRW 前两名，不再追加 entry。
            for (entry in target.entries.relays) {
                val instances = fetchInstances(entry, session)
                val candidates = if (instances.isEmpty()) {
                    listOf(entry)
                } else {
                    RelayRouting.selectInstances(instances, target.publicKey)
                }
                for (instance in candidates) {
                    if (dial(WorldRoute.Relay(entry, instance), target.publicKey, session, relayCandidateTimeout)) {
                        return
                    }
                }
            }
            throw IOException("无法连接到任何 World 入口")
        } catch (error: Throwable) {
            closeSession(session)
            throw error
        }
    }

    override suspend fun sendText(json: String) {
        val bytes = json.toByteArray(Charsets.UTF_8)
        val session = withContext(serial) {
            val current = activeSession ?: throw IOException("World relay is not connected")
            val socket = current.socket ?: throw IOException("World relay is not connected")
            val channel = current.channel ?: throw IOException("World relay is not connected")
            val frame = try {
                channel.seal(bytes)
            } catch (error: Throwable) {
                closeSessionLocked(current)
                throw error
            }
            if (!socket.send(ByteString.of(*frame))) {
                closeSessionLocked(current)
                throw IOException("World WebSocket send failed")
            }
            current
        }
        // 已成功入队；保持引用以明确当前会话归属。
        session.socket
    }

    override suspend fun receiveText(): String {
        val (session, incoming) = withContext(serial) {
            val current = activeSession ?: throw IOException("World relay is not connected")
            if (current.channel == null) throw IOException("World relay is not connected")
            current to current.incoming
        }
        val frame = try {
            incoming.receive()
        } catch (error: CancellationException) {
            throw error
        } catch (error: Throwable) {
            closeSession(session)
            throw (error as? IOException) ?: IOException("World WebSocket receive failed", error)
        }
        return withContext(serial) {
            if (activeSession !== session || session.channel == null) {
                throw CancellationException("World relay closed")
            }
            try {
                session.channel!!.open(frame).decodeToString(throwOnInvalidSequence = true)
            } catch (error: Throwable) {
                closeSessionLocked(session)
                throw (error as? IOException) ?: WorldFrameException("invalid UTF-8 payload")
            }
        }
    }

    override suspend fun close() {
        withContext(serial) {
            val session = activeSession ?: return@withContext
            closeSessionLocked(session)
        }
    }

    // 尝试单条候选路径的 WS 升级、握手验签与密文登录；仅验签前网络失败返回 false 允许换路。
    private suspend fun dial(
        route: WorldRoute,
        targetKey: ByteArray,
        session: ActiveRelaySession,
        timeout: Duration,
    ): Boolean {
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
        val url = requestUrl(raw, path, websocket = true, query = query) ?: return false

        // 2. 为本次候选生成全新的临时 X25519 密钥和 16 字节 channel ID。
        val privateKey = X25519PrivateKeyParameters(secureRandom)
        val ephemeralPublic = privateKey.generatePublicKey().encoded
        val channelId = ByteArray(16).also { secureRandom.nextBytes(it) }
        val hello = WorldRPCChannel.hello(channelId, targetKey, ephemeralPublic)

        val candidate = CandidateSocket()
        withContext(serial) {
            if (activeSession !== session) throw CancellationException("World relay closed")
            session.socket?.cancel()
            session.socket = null
            session.incoming = candidate.incoming
        }

        val request = Request.Builder().url(url).build()
        val socket = client.newWebSocket(request, object : WebSocketListener() {
            override fun onOpen(webSocket: WebSocket, response: Response) {
                candidate.opened.complete(Unit)
            }

            override fun onMessage(webSocket: WebSocket, bytes: ByteString) {
                if (bytes.size > WorldRPCChannel.MAXIMUM_FRAME_SIZE) {
                    val err = WorldFrameException("frame exceeds maximum size")
                    candidate.incoming.close(err)
                    webSocket.cancel()
                    return
                }
                candidate.incoming.trySend(bytes.toByteArray())
            }

            override fun onMessage(webSocket: WebSocket, text: String) {
                val err = WorldFrameException("unexpected text frame on World WebSocket")
                candidate.incoming.close(err)
                webSocket.cancel()
            }

            override fun onClosing(webSocket: WebSocket, code: Int, reason: String) {
                webSocket.close(1000, null)
                candidate.incoming.close(EOFException("World WebSocket closed: $code"))
            }

            override fun onClosed(webSocket: WebSocket, code: Int, reason: String) {
                candidate.incoming.close(EOFException("World WebSocket closed: $code"))
            }

            override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) {
                candidate.opened.completeExceptionally(t)
                candidate.incoming.close(t)
            }
        })
        withContext(serial) {
            if (activeSession !== session) {
                socket.cancel()
                throw CancellationException("World relay closed")
            }
            session.socket = socket
        }

        // 3. 在候选期限内发送 hello 并等待 ready；验签前网络失败允许继续下一候选。
        val ready = try {
            withTimeout(timeout) {
                candidate.opened.await()
                if (!socket.send(ByteString.of(*hello))) {
                    throw IOException("failed to send World hello")
                }
                candidate.incoming.receive()
            }
        } catch (error: CancellationException) {
            // withTimeout 抛出 TimeoutCancellationException（CancellationException 的子类），需区分外部取消与超时。
            val isTimeout = error is kotlinx.coroutines.TimeoutCancellationException
            socket.cancel()
            withContext(serial) {
                if (activeSession === session && session.socket === socket) {
                    session.socket = null
                }
            }
            if (!isTimeout) throw error
            return false
        } catch (error: WorldFrameException) {
            socket.cancel()
            throw error
        } catch (_: Throwable) {
            socket.cancel()
            withContext(serial) {
                if (activeSession === session && session.socket === socket) {
                    session.socket = null
                }
            }
            return false
        }

        // 4. 验签 ready；身份不匹配立即终止，不发 token、不换路。
        val channel = WorldRPCChannel(privateKey, hello, ready)

        // 5. 验签成功后记录与 initialize 共用的绝对截止时刻，并发送 seq=1 密文登录帧。
        val deadline = TimeSource.Monotonic.markNow() + loginBudget
        withContext(serial) {
            if (activeSession !== session) {
                socket.cancel()
                throw CancellationException("World relay closed")
            }
            initializeDeadline = deadline
        }

        val loginPayload = wireJson.encodeToString(LoginRequest.serializer(), LoginRequest(token))
        val loginFrame = channel.seal(loginPayload.toByteArray(Charsets.UTF_8))
        val encryptedReply = try {
            withTimeout(loginBudget) {
                if (!socket.send(ByteString.of(*loginFrame))) {
                    throw IOException("failed to send encrypted World login")
                }
                candidate.incoming.receive()
            }
        } catch (error: Throwable) {
            socket.cancel()
            throw error
        }

        val replyJson = channel.open(encryptedReply).decodeToString(throwOnInvalidSequence = true)
        val reply = try {
            wireJson.decodeFromString(LoginReply.serializer(), replyJson)
        } catch (_: Exception) {
            throw WorldFrameException("invalid login reply")
        }
        if (reply.error == "unauthorized") {
            socket.cancel()
            throw RuntimeTransportException.Unauthorized()
        }
        if (reply.ok != true || reply.error != null) {
            socket.cancel()
            throw WorldFrameException("login rejected")
        }

        withContext(serial) {
            if (activeSession !== session) {
                socket.cancel()
                throw CancellationException("World relay closed")
            }
            session.channel = channel
            _route.value = route
        }
        return true
    }

    // 发现中继实例，60 秒内复用缓存；404/空表覆盖旧表，超时或 5xx 沿用旧表。
    private suspend fun fetchInstances(entry: String, session: ActiveRelaySession): List<String> {
        val cached = withContext(serial) {
            if (activeSession !== session) throw CancellationException("World relay closed")
            discoveredInstances[entry]
        }
        if (cached != null && cached.expires.hasNotPassedNow()) {
            return cached.instances
        }
        val url = requestUrl(entry, "/world/v1/relay/instances", websocket = false) ?: return emptyList()
        var instances = cached?.instances ?: emptyList()

        try {
            val (code, body) = withTimeout(discoveryTimeout) {
                executeGet(url, session)
            }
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
            if (error !is kotlinx.coroutines.TimeoutCancellationException) throw error
        } catch (_: Throwable) {
            // 网络、状态码或 JSON 异常时沿用旧列表（无旧列表为空），照常刷新缓存窗口。
        }

        withContext(serial) {
            if (activeSession !== session) throw CancellationException("World relay closed")
            discoveredInstances[entry] = CachedInstances(instances, nowMark() + discoveryTtl)
        }
        return instances
    }

    private suspend fun executeGet(url: String, session: ActiveRelaySession): Pair<Int, String> {
        val call = client.newCall(Request.Builder().url(url).get().build())
        withContext(serial) {
            if (activeSession !== session) {
                call.cancel()
                throw CancellationException("World relay closed")
            }
            session.discoveryCall = call
        }
        return try {
            suspendCancellableCoroutine { continuation ->
                continuation.invokeOnCancellation { call.cancel() }
                call.enqueue(object : Callback {
                    override fun onFailure(call: Call, e: IOException) {
                        if (continuation.isActive) continuation.resumeWithException(e)
                    }

                    override fun onResponse(call: Call, response: Response) {
                        response.use { res ->
                            val body = res.body?.string() ?: ""
                            if (continuation.isActive) continuation.resume(res.code to body)
                        }
                    }
                })
            }
        } finally {
            withContext(serial) {
                if (session.discoveryCall === call) session.discoveryCall = null
            }
        }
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
        var prefix = (uri.rawPath ?: "").trimEnd('/')
        val fullPath = if (prefix.endsWith(path)) prefix else prefix + path
        val portSuffix = if (uri.port == -1) "" else ":${uri.port}"
        val querySuffix = if (query.isEmpty()) "" else {
            "?" + query.joinToString("&") { (k, v) ->
                "${URLEncoder.encode(k, "UTF-8")}=${URLEncoder.encode(v, "UTF-8")}"
            }
        }
        return "$outScheme://$host$portSuffix$fullPath$querySuffix"
    }

    private suspend fun closeSession(target: ActiveRelaySession) {
        withContext(serial) {
            if (activeSession === target) {
                closeSessionLocked(target)
            } else {
                target.discoveryCall?.cancel()
                target.socket?.cancel()
                target.incoming.close(EOFException("World relay closed"))
            }
        }
    }

    private fun closeSessionLocked(session: ActiveRelaySession) {
        if (activeSession === session) {
            activeSession = null
            initializeDeadline = null
            _route.value = null
        }
        session.discoveryCall?.cancel()
        session.discoveryCall = null
        session.socket?.cancel()
        session.socket = null
        session.channel = null
        session.incoming.close(EOFException("World relay closed"))
    }

    private class ActiveRelaySession {
        var discoveryCall: Call? = null
        var socket: WebSocket? = null
        var channel: WorldRPCChannel? = null
        var incoming: Channel<ByteArray> = Channel(Channel.UNLIMITED)
    }

    private class CandidateSocket {
        val opened = CompletableDeferred<Unit>()
        val incoming = Channel<ByteArray>(Channel.UNLIMITED)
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
