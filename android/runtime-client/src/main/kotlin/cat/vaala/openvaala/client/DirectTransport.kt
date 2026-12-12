package cat.vaala.openvaala.client

import java.io.EOFException
import java.io.IOException
import java.net.URI
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.withContext
import okhttp3.ConnectionSpec
import okhttp3.CookieJar
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import kotlin.time.Duration
import kotlin.time.Duration.Companion.seconds
import kotlin.time.TimeSource

interface RuntimeTransport {
    // 本次打开传输及初始化的总预算。
    val openingBudget: Duration get() = 10.seconds

    // 传输认证开始后，与初始化共用的截止时刻。
    suspend fun getInitializeDeadline(): TimeSource.Monotonic.ValueTimeMark? = null

    // WebSocket 是否仍有排队等待发送的字节？
    val hasPendingWrites: Boolean get() = false

    // 打开传输并等待握手完成。
    suspend fun open()

    // 发送一条完整的明文 JSON 文本消息。
    suspend fun sendText(json: String)

    // 读取下一条完整的明文 JSON 文本消息。
    suspend fun receiveText(): String

    // 结束传输并唤醒正在等待的读写。
    suspend fun close()
}

sealed class RuntimeTransportException(message: String) : IOException(message) {
    class InvalidAddress(message: String = "无效的服务器地址") : RuntimeTransportException(message)
    class InsecureAddress(message: String = "公网地址必须使用加密连接") : RuntimeTransportException(message)
    class Unauthorized(message: String = "服务器拒绝了访问令牌") : RuntimeTransportException(message)
    class UntrustedTarget(message: String = "无法验证目标身份，请重新核对链接") : RuntimeTransportException(message)
}

// newRuntimeHttpClient 创建共享连接池的 OkHttpClient：只用系统默认信任库，不跟随重定向、不存缓存或 Cookie。
fun newRuntimeHttpClient(): OkHttpClient = OkHttpClient.Builder()
    .connectionSpecs(listOf(ConnectionSpec.MODERN_TLS, ConnectionSpec.CLEARTEXT))
    .followRedirects(false)
    .followSslRedirects(false)
    .cache(null)
    .cookieJar(CookieJar.NO_COOKIES)
    .build()

// DirectTransport 持有一条普通 Runtime WebSocket，可在关闭后重新打开。
class DirectTransport(
    address: String,
    private val token: String,
    allowsLocalPlaintext: Boolean = false,
    http: OkHttpClient = newRuntimeHttpClient(),
) : RuntimeTransport {
    private val normalizedAddress: String = normalizeAddress(address, allowsLocalPlaintext)
    private val client: OkHttpClient = http.newBuilder()
        .addInterceptor(ServerEndpointPolicy(allowsLocalPlaintext))
        .build()

    private val serial = Dispatchers.Default.limitedParallelism(1)
    @Volatile
    private var activeSession: ActiveWebSocket? = null
    override val hasPendingWrites: Boolean get() = (activeSession?.socket?.queueSize() ?: 0) > 0

    override suspend fun open() {
        // 1. 准备本次握手状态和接收队列；打开前必须已关闭上一条连接。
        val session = withContext(serial) {
            check(activeSession == null) { "Close the transport before reopening" }
            ActiveWebSocket().also { activeSession = it }
        }
        val request = Request.Builder()
            .url(normalizedAddress)
            .header("Authorization", "Bearer $token")
            .build()

        // 2. 启动 OkHttp WebSocket 并在握手完成前响应协程取消。
        val socket = client.newWebSocket(request, object : WebSocketListener() {
            override fun onOpen(webSocket: WebSocket, response: Response) {
                session.opened.complete(Unit)
            }

            override fun onMessage(webSocket: WebSocket, text: String) {
                session.incoming.trySend(text)
            }

            override fun onClosing(webSocket: WebSocket, code: Int, reason: String) {
                webSocket.close(1000, null)
                session.incoming.close(EOFException("WebSocket closed: $code"))
            }

            override fun onClosed(webSocket: WebSocket, code: Int, reason: String) {
                session.incoming.close(EOFException("WebSocket closed: $code"))
            }

            override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) {
                val failure: Throwable = when {
                    response?.code == 401 -> RuntimeTransportException.Unauthorized()
                    t is RuntimeTransportException -> t
                    else -> t
                }
                session.opened.completeExceptionally(failure)
                session.incoming.close(failure)
            }
        })
        session.socket = socket

        try {
            session.opened.await()
        } catch (error: Throwable) {
            closeSession(session)
            throw error
        }
    }

    override suspend fun sendText(json: String) {
        val socket = withContext(serial) { activeSession?.socket }
            ?: throw IOException("WebSocket is not connected")
        if (!socket.send(json)) {
            close()
            throw IOException("WebSocket send failed")
        }
    }

    override suspend fun receiveText(): String {
        val incoming = withContext(serial) { activeSession?.incoming }
            ?: throw IOException("WebSocket is not connected")
        return try {
            incoming.receive()
        } catch (error: CancellationException) {
            throw error
        } catch (error: Throwable) {
            throw (error as? IOException) ?: IOException("WebSocket receive failed", error)
        }
    }

    override suspend fun close() {
        val session = withContext(serial) {
            activeSession.also { activeSession = null }
        } ?: return
        session.socket?.cancel()
        session.opened.cancel()
        session.incoming.close(EOFException("WebSocket closed"))
    }

    private suspend fun closeSession(target: ActiveWebSocket) {
        withContext(serial) {
            if (activeSession === target) {
                activeSession = null
            }
        }
        target.socket?.cancel()
        target.opened.cancel()
        target.incoming.close(EOFException("WebSocket closed"))
    }

    private class ActiveWebSocket {
        @Volatile
        var socket: WebSocket? = null
        val opened = CompletableDeferred<Unit>()
        val incoming = Channel<String>(Channel.UNLIMITED)
    }

    companion object {
        // normalizeAddress 校验直连地址，并统一主机大小写、默认端口与 Runtime 路径。
        fun normalizeAddress(address: String, allowsLocalPlaintext: Boolean): String {
            // 1. 只接受 ws/wss 入口，拒绝凭据、查询参数、fragment 及非 Runtime 路径。
            val uri = try {
                URI(address)
            } catch (_: Exception) {
                throw RuntimeTransportException.InvalidAddress()
            }
            val scheme = uri.scheme?.lowercase()
            val host = uri.host
            if ((scheme != "ws" && scheme != "wss") || host.isNullOrEmpty()) {
                throw RuntimeTransportException.InvalidAddress()
            }
            if (uri.rawUserInfo != null || uri.rawQuery != null || uri.rawFragment != null) {
                throw RuntimeTransportException.InvalidAddress()
            }
            val rawPath = uri.rawPath ?: ""
            if (rawPath != "" && rawPath != "/" && rawPath != "/api/v1/openvaala") {
                throw RuntimeTransportException.InvalidAddress()
            }

            // 2. 明文只允许在用户显式启用且目标为本地字面地址时放行。
            if (scheme == "ws" && (!allowsLocalPlaintext || !ServerEndpointPolicy.isLocalHost(host))) {
                throw RuntimeTransportException.InsecureAddress()
            }

            // 3. 统一主机大小写、去掉默认端口、固定 Runtime 路径。
            val defaultPort = if (scheme == "ws") 80 else 443
            val port = if (uri.port == -1 || uri.port == defaultPort) -1 else uri.port
            if (port != -1 && port !in 1..65535) {
                throw RuntimeTransportException.InvalidAddress()
            }
            val normalizedHost = host.lowercase()
            val portSuffix = if (port == -1) "" else ":$port"
            return "$scheme://$normalizedHost$portSuffix/api/v1/openvaala"
        }
    }
}
