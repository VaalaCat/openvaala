package cat.vaala.openvaala.client

import cat.vaala.openvaala.protocol.ClientInfo
import cat.vaala.openvaala.protocol.ClientNotification
import cat.vaala.openvaala.protocol.ConversationID
import cat.vaala.openvaala.protocol.InitializeParams
import cat.vaala.openvaala.protocol.InitializeResult
import cat.vaala.openvaala.protocol.JSONRPCError
import cat.vaala.openvaala.protocol.RPCMethod
import cat.vaala.openvaala.protocol.RuntimeJson
import cat.vaala.openvaala.protocol.RuntimeMethods
import cat.vaala.openvaala.protocol.ServerNotification
import cat.vaala.openvaala.protocol.runtimeProtocolVersion
import java.io.IOException
import java.util.UUID
import java.util.concurrent.ConcurrentHashMap
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.supervisorScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.async
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.channels.ReceiveChannel
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.delay
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.selects.select
import kotlinx.coroutines.withContext
import kotlinx.serialization.KSerializer
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.JsonUnquotedLiteral
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlin.random.Random
import kotlin.time.TimeMark
import kotlin.time.TimeSource
import kotlin.time.Duration
import kotlin.time.Duration.Companion.seconds

// NotificationScope 指定监听某个对话，或监听不属于任何对话的服务器通知。
sealed interface NotificationScope {
    data object Server : NotificationScope
    data class Conversation(val id: ConversationID) : NotificationScope
}

// ConnectionEvent 由 RuntimeConnection 在连接状态变化或收到匹配的服务端通知时发出。
sealed interface ConnectionEvent {
    data class StatusChanged(val status: ConnectionStatus, val connectedEpoch: Long?) : ConnectionEvent
    data class Notification(val notification: ServerNotification) : ConnectionEvent
}

sealed class RuntimeConnectionException(message: String) : Exception(message) {
    class NotConnected : RuntimeConnectionException("服务器未连接") {
        override fun equals(other: Any?): Boolean = other is NotConnected
        override fun hashCode(): Int = javaClass.hashCode()
    }

    // 请求已交给传输，但没有收到服务端回包；结果未确认。
    data class Unconfirmed(val method: String) : RuntimeConnectionException("连接已断开，结果未确认")

    data class InvalidResponse(val method: String) : RuntimeConnectionException("服务器返回了无效响应")

    data class Rpc(
        val method: String,
        val code: Int,
        val rpcMessage: String,
        val dataCode: String?,
    ) : RuntimeConnectionException(rpcMessage)
}

// RuntimeConnection 串行管理到一台 Runtime 的连接、请求及通知监听者。
class RuntimeConnection internal constructor(
    private val transport: RuntimeTransport,
    private val clientInfo: ClientInfo,
    private val handshakeTimeout: Duration?,
    private val sleep: suspend (Duration) -> Unit,
    private val clock: TimeSource = TimeSource.Monotonic,
    private val jitter: () -> Double = { Random.nextDouble(0.5, 1.0) },
) {
    constructor(
        transport: RuntimeTransport,
        clientInfo: ClientInfo = ClientInfo(name = "openvaala-android", version = "0.1.0"),
    ) : this(
        transport = transport,
        clientInfo = clientInfo,
        handshakeTimeout = null,
        sleep = { delay(it) },
    )

    private val serial = Dispatchers.Default.limitedParallelism(1)
    private val _status = MutableStateFlow(ConnectionStatus.Disconnected)
    val status: StateFlow<ConnectionStatus> = _status.asStateFlow()

    private val _serverId = MutableStateFlow<String?>(null)
    val serverId: StateFlow<String?> = _serverId.asStateFlow()

    private var isRunning = false
    private var nextRequestId: ULong = 1uL
    private var nextEpoch: Long = 1L
    private var connectedEpoch: Long? = null
    private var outbound: Channel<OutgoingFrame>? = null
    private var retryWake: CompletableDeferred<Unit>? = null
    private var queuedWrites = 0
    private var lastSent = clock.markNow()
    private var heartbeatReply: CompletableDeferred<Unit>? = null
    private var missedHeartbeats = 0
    private val pendingCalls = mutableMapOf<ULong, PendingCall>()
    private val listeners = ConcurrentHashMap<String, NotificationListener>()

    internal suspend fun getConnectedEpoch(): Long? = withContext(serial) { connectedEpoch }

    // 立即结束本次退避；拨号中或已连接时不做处理。
    suspend fun reconnect() {
        withContext(serial) { retryWake?.complete(Unit) }
    }

    // run 握手并处理收发；断开后按退避重连，取消后等收发结束再返回。
    suspend fun run() {
        val started = withContext(serial) {
            if (isRunning) false else {
                isRunning = true
                true
            }
        }
        if (!started) return

        val retryDelays = listOf(1.seconds, 2.seconds, 4.seconds, 8.seconds, 10.seconds)
        var retryIndex = 0
        var terminalStatus: ConnectionStatus? = null
        try {
            publishStatus(ConnectionStatus.Connecting)
            while (true) {
                currentCoroutineContext().ensureActive()
                try {
                    val initialized = initialize()
                    withContext(serial) { _serverId.value = initialized.serverID }
                    retryIndex = 0
                    exchangeFrames()
                } catch (error: CancellationException) {
                    throw error
                } catch (_: RuntimeTransportException.Unauthorized) {
                    terminalStatus = ConnectionStatus.Unauthorized
                    publishStatus(ConnectionStatus.Unauthorized)
                    return
                } catch (_: RuntimeTransportException.UntrustedTarget) {
                    terminalStatus = ConnectionStatus.UntrustedTarget
                    publishStatus(ConnectionStatus.UntrustedTarget)
                    return
                } catch (_: HandshakeException.Incompatible) {
                    terminalStatus = ConnectionStatus.Incompatible
                    publishStatus(ConnectionStatus.Incompatible)
                    return
                } catch (_: Throwable) {
                    // 普通断线或超时进入退避重试。
                }

                currentCoroutineContext().ensureActive()
                // 1. 每轮只登记本次退避的唤醒信号。
                withContext(serial) {
                    val wake = CompletableDeferred<Unit>()
                    retryWake = wake
                    publishStatusLocked(ConnectionStatus.Reconnecting)
                    val timer = async { sleep(retryDelays[retryIndex] * jitter()) }
                    try {
                        select {
                            timer.onAwait { }
                            wake.onAwait { }
                        }
                    } finally {
                        retryWake = null
                        timer.cancel()
                    }
                }
                retryIndex = minOf(retryIndex + 1, retryDelays.lastIndex)
            }
        } finally {
            withContext(NonCancellable + serial) {
                transport.close()
                if (terminalStatus == null) {
                    publishStatusLocked(ConnectionStatus.Disconnected)
                }
                val currentListeners = ArrayList(listeners.values)
                listeners.clear()
                for (listener in currentListeners) {
                    listener.events.close()
                }
                isRunning = false
            }
        }
    }

    // 发送一个已登记的方法，按请求编号等待该方法的类型化回包。
    suspend fun <P, R> call(method: RPCMethod<P, R>, params: P, connectedEpoch: Long? = null): R {
        val encodedParams = RuntimeJson.encodeToJsonElement(method.params, params)
        val (id, deferred) = withContext(serial) {
            val activeQueue = outbound
            if (activeQueue == null || (connectedEpoch != null && connectedEpoch != this@RuntimeConnection.connectedEpoch)) {
                throw RuntimeConnectionException.NotConnected()
            }
            val requestId = nextRequestId++
            val frameJson = encodeRequestFrame(requestId, method.name, encodedParams)
            val reply = CompletableDeferred<String>()
            pendingCalls[requestId] = PendingCall(method = method.name, reply = reply)
            val sent = activeQueue.trySend(OutgoingFrame(requestId, frameJson))
            if (sent.isFailure) {
                pendingCalls.remove(requestId)
                throw RuntimeConnectionException.NotConnected()
            }
            queuedWrites++
            requestId to reply
        }
        val replyJson = try {
            deferred.await()
        } catch (error: CancellationException) {
            withContext(NonCancellable + serial) {
                pendingCalls.remove(id)
            }
            throw error
        }
        return decodeReply(method.reply, replyJson, method.name)
    }

    // 发送没有线上请求编号的客户端通知，等待写入传输完成。
    suspend fun notify(notification: ClientNotification, connectedEpoch: Long? = null) {
        val json = RuntimeJson.encodeToString(ClientNotification.Serializer, notification)
        val (id, deferred) = withContext(serial) {
            val activeQueue = outbound
            if (activeQueue == null || (connectedEpoch != null && connectedEpoch != this@RuntimeConnection.connectedEpoch)) {
                throw RuntimeConnectionException.NotConnected()
            }
            val requestId = nextRequestId++
            val done = CompletableDeferred<String>()
            pendingCalls[requestId] = PendingCall(method = null, reply = done)
            val sent = activeQueue.trySend(OutgoingFrame(requestId, json))
            if (sent.isFailure) {
                pendingCalls.remove(requestId)
                throw RuntimeConnectionException.NotConnected()
            }
            queuedWrites++
            requestId to done
        }
        try {
            deferred.await()
        } catch (error: CancellationException) {
            withContext(NonCancellable + serial) {
                pendingCalls.remove(id)
            }
            throw error
        }
    }

    // 登记一条独立事件流；返回前已登记并交付当前连接状态，cancel 该 channel 即注销。
    suspend fun listen(scope: NotificationScope): ReceiveChannel<ConnectionEvent> = withContext(serial) {
        val id = UUID.randomUUID().toString()
        val channel = Channel<ConnectionEvent>(Channel.UNLIMITED)
        listeners[id] = NotificationListener(scope = scope, events = channel)
        channel.trySend(ConnectionEvent.StatusChanged(_status.value, connectedEpoch))
        channel.invokeOnClose {
            // 仅在调用方主动 cancel 或 run 结束关闭时移除登记；无阻塞投递。
            listeners.remove(id)
        }
        channel
    }

    // 在传输总预算内打开连接并初始化，World 登录后沿用剩余期限。
    private suspend fun initialize(): InitializeResult {
        val budget = handshakeTimeout ?: transport.openingBudget
        return withHandshakeTimeout(budget) {
            transport.open()
            currentCoroutineContext().ensureActive()
            val deadline = transport.getInitializeDeadline()
            if (deadline == null) {
                sendInitialize()
            } else {
                val remaining = -deadline.elapsedNow()
                withHandshakeTimeout(remaining) { sendInitialize() }
            }
        }
    }

    // 返回首个握手结果；超时或取消时先关闭传输再等待收发与计时任务退出。
    private suspend fun withHandshakeTimeout(
        budget: Duration,
        operation: suspend () -> InitializeResult,
    ): InitializeResult {
        if (budget <= Duration.ZERO) {
            transport.close()
            throw HandshakeException.TimedOut()
        }
        return coroutineScope {
            val opDeferred = async { operation() }
            val timerJob: Job = launch { sleep(budget) }
            try {
                val result: Result<InitializeResult> = select {
                    opDeferred.onAwait { Result.success(it) }
                    timerJob.onJoin { Result.failure(HandshakeException.TimedOut()) }
                }
                if (result.isFailure) {
                    transport.close()
                    opDeferred.cancelAndJoin()
                    throw result.exceptionOrNull()!!
                }
                timerJob.cancelAndJoin()
                result.getOrThrow()
            } catch (error: Throwable) {
                withContext(NonCancellable) {
                    timerJob.cancel()
                    transport.close()
                    opDeferred.cancel()
                    try { timerJob.join() } catch (_: Throwable) {}
                    try { opDeferred.join() } catch (_: Throwable) {}
                }
                throw error
            }
        }
    }

    // 发送 initialize 并校验回复编号及协议版本。
    private suspend fun sendInitialize(): InitializeResult {
        currentCoroutineContext().ensureActive()
        val requestId = withContext(serial) { nextRequestId++ }
        val method = RuntimeMethods.initialize.name
        val params = InitializeParams(clientInfo = clientInfo, protocolVersion = runtimeProtocolVersion)
        val encodedParams = RuntimeJson.encodeToJsonElement(InitializeParams.serializer(), params)
        transport.sendText(encodeRequestFrame(requestId, method, encodedParams))

        while (true) {
            currentCoroutineContext().ensureActive()
            val frame = transport.receiveText()
            val header = parseFrameHeader(frame) ?: continue
            if (header.id != requestId) continue
            val initialized = try {
                decodeReply(InitializeResult.serializer(), frame, method)
            } catch (rpc: RuntimeConnectionException.Rpc) {
                if (rpc.code == -32600) throw HandshakeException.Incompatible()
                throw rpc
            }
            if (initialized.protocolVersion != runtimeProtocolVersion) {
                throw HandshakeException.Incompatible()
            }
            return initialized
        }
    }

    // 在同一个串行调度器上收发和探活，任一任务结束即收回本代连接。
    private suspend fun exchangeFrames() = withContext(serial) {
        supervisorScope {
            // 1. 发布本代连接，读、写和计时共享本代的上行时间与等待状态。
            val queue = Channel<OutgoingFrame>(Channel.UNLIMITED)
            outbound = queue
            connectedEpoch = nextEpoch++
            lastSent = clock.markNow()
            missedHeartbeats = 0
            queuedWrites = 0
            publishStatusLocked(ConnectionStatus.Connected)
            val tasks = listOf(
                async { readFrames() },
                async { writeFrames(queue) },
                async { heartbeat(queue) },
            )
            try {
                select<Unit> { tasks.forEach { task -> task.onAwait { } } }
            } finally {
                // 2. 先切断入口和结算请求，再关闭传输并等待同代任务退出。
                outbound = null
                connectedEpoch = null
                heartbeatReply = null
                queue.cancel()
                failPendingCallsLocked()
                withContext(NonCancellable) {
                    try {
                        transport.close()
                    } finally {
                        tasks.forEach { it.cancel() }
                        tasks.forEach { it.join() }
                    }
                }
            }
        }
    }

    // 上行空闲时排入探测，连续两次有效超时后结束连接。
    private suspend fun heartbeat(queue: Channel<OutgoingFrame>) {
        var retest = false
        while (outbound === queue) {
            // 1. 下行不延后上行保活；只有首次有效超时触发立即复测。
            val remaining = 15.seconds - lastSent.elapsedNow()
            if (!retest && remaining > Duration.ZERO) {
                sleep(remaining)
                continue
            }
            retest = false
            val id = nextRequestId++
            val written = CompletableDeferred<TimeMark>()
            val json = encodeRequestFrame(id, RuntimeMethods.serverPing.name, JsonObject(emptyMap()))
            queue.send(OutgoingFrame(id, json, written))
            val deadline = written.await() + 10.seconds
            val reply = heartbeatReply ?: continue

            // 2. 只从写入完成起计时，任何下行都能结束等待。
            coroutineScope {
                val timer = async { sleep(-deadline.elapsedNow()) }
                try {
                    select {
                        reply.onAwait { }
                        timer.onAwait { }
                    }
                } finally {
                    timer.cancel()
                }
            }
            if (heartbeatReply !== reply || outbound !== queue) continue
            heartbeatReply = null
            if (queuedWrites > 0 || transport.hasPendingWrites || deadline.elapsedNow() >= 2.seconds) continue
            if (++missedHeartbeats == 2) throw IOException("服务器心跳超时")
            retest = true
        }
    }

    // 按到达顺序处理响应与通知。
    private suspend fun readFrames() {
        while (true) {
            currentCoroutineContext().ensureActive()
            val json = transport.receiveText()
            if (outbound == null) return
            missedHeartbeats = 0
            heartbeatReply?.complete(Unit)
            heartbeatReply = null
            val header = parseFrameHeader(json) ?: continue
            val responseId = header.id
            if (responseId != null) {
                val pending = pendingCalls[responseId]
                if (pending != null && pending.method != null && pending.hasStartedSending) {
                    pendingCalls.remove(responseId)
                    pending.reply.complete(json)
                }
                continue
            }
            if (header.method == null) continue
            val notification = runCatching {
                RuntimeJson.decodeFromString(ServerNotification.Serializer, json)
            }.getOrNull() ?: continue
            val scope: NotificationScope = header.conversationId
                ?.let { NotificationScope.Conversation(it) }
                ?: NotificationScope.Server
            for (listener in listeners.values) {
                if (listener.scope == scope) {
                    listener.events.trySend(ConnectionEvent.Notification(notification))
                }
            }
        }
    }

    // 依次发送请求、通知和探测；积压计数覆盖排队、加密和写入。
    private suspend fun writeFrames(queue: ReceiveChannel<OutgoingFrame>) {
        for (frame in queue) {
            currentCoroutineContext().ensureActive()
            if (outbound !== queue) return
            val pending = pendingCalls[frame.id]
            if (frame.pingWritten != null) {
                heartbeatReply = CompletableDeferred()
            } else if (pending != null) {
                pending.hasStartedSending = true
            } else {
                queuedWrites--
                continue
            }
            transport.sendText(frame.json)
            if (outbound !== queue) return
            lastSent = clock.markNow()
            if (frame.pingWritten != null) {
                frame.pingWritten.complete(lastSent)
            } else {
                queuedWrites--
                if (pending != null && pending.method == null) {
                    pendingCalls.remove(frame.id)
                    pending.reply.complete("")
                }
            }
        }
    }

    private fun failPendingCallsLocked() {
        for (pending in pendingCalls.values) {
            if (pending.method != null && pending.hasStartedSending) {
                pending.reply.completeExceptionally(RuntimeConnectionException.Unconfirmed(pending.method))
            } else {
                pending.reply.completeExceptionally(RuntimeConnectionException.NotConnected())
            }
        }
        pendingCalls.clear()
    }

    private suspend fun publishStatus(newStatus: ConnectionStatus) {
        withContext(serial) { publishStatusLocked(newStatus) }
    }

    private fun publishStatusLocked(newStatus: ConnectionStatus) {
        if (_status.value == newStatus) return
        _status.value = newStatus
        for (listener in listeners.values) {
            listener.events.trySend(ConnectionEvent.StatusChanged(newStatus, connectedEpoch))
        }
    }

    private fun encodeRequestFrame(id: ULong, method: String, params: JsonElement): String {
        val frame = JsonObject(
            mapOf(
                "id" to JsonUnquotedLiteral(id.toString()),
                "method" to JsonPrimitive(method),
                "params" to params,
            ),
        )
        return RuntimeJson.encodeToString(JsonObject.serializer(), frame)
    }

    private fun <R> decodeReply(serializer: KSerializer<R>, frame: String, method: String): R {
        val obj = try {
            RuntimeJson.parseToJsonElement(frame).jsonObject
        } catch (_: Exception) {
            throw RuntimeConnectionException.InvalidResponse(method)
        }
        val errorElem = obj["error"]
        if (errorElem != null && errorElem !is kotlinx.serialization.json.JsonNull) {
            val rpcError = try {
                RuntimeJson.decodeFromJsonElement(JSONRPCError.serializer(), errorElem)
            } catch (_: Exception) {
                throw RuntimeConnectionException.InvalidResponse(method)
            }
            throw RuntimeConnectionException.Rpc(
                method = method,
                code = rpcError.code.toInt(),
                rpcMessage = rpcError.message,
                dataCode = rpcError.data?.code,
            )
        }
        val resultElem = obj["result"] ?: throw RuntimeConnectionException.InvalidResponse(method)
        return try {
            RuntimeJson.decodeFromJsonElement(serializer, resultElem)
        } catch (_: Exception) {
            throw RuntimeConnectionException.InvalidResponse(method)
        }
    }

    private fun parseFrameHeader(frame: String): FrameHeader? {
        val obj = try {
            RuntimeJson.parseToJsonElement(frame).jsonObject
        } catch (_: Exception) {
            return null
        }
        val id = (obj["id"] as? JsonPrimitive)?.takeIf { !it.isString }?.content?.toULongOrNull()
        val method = (obj["method"] as? JsonPrimitive)?.takeIf { it.isString }?.content
        val conversationId = if (method != null) {
            (obj["params"] as? JsonObject)
                ?.get("conversation_id")
                ?.let { it as? JsonPrimitive }
                ?.takeIf { it.isString }
                ?.content
        } else {
            null
        }
        return FrameHeader(id = id, method = method, conversationId = conversationId)
    }

    private data class FrameHeader(val id: ULong?, val method: String?, val conversationId: String?)

    private data class NotificationListener(val scope: NotificationScope, val events: Channel<ConnectionEvent>)

    private data class OutgoingFrame(val id: ULong, val json: String, val pingWritten: CompletableDeferred<TimeMark>? = null)

    private class PendingCall(
        val method: String?,
        val reply: CompletableDeferred<String>,
        var hasStartedSending: Boolean = false,
    )

    private sealed class HandshakeException : Exception() {
        class TimedOut : HandshakeException()
        class Incompatible : HandshakeException()
    }
}
