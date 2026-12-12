package cat.vaala.openvaala.client

import cat.vaala.openvaala.protocol.ClientNotification
import cat.vaala.openvaala.protocol.RuntimeMethods
import cat.vaala.openvaala.protocol.ServerNotification
import cat.vaala.openvaala.protocol.TerminalAttachParams
import cat.vaala.openvaala.protocol.TerminalInputParams
import cat.vaala.openvaala.protocol.TerminalOpenParams
import cat.vaala.openvaala.protocol.TerminalParams
import cat.vaala.openvaala.protocol.TerminalResizeParams
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch

// 显示模型同步消费字节、网格及回放状态。
interface TerminalDisplay {
    // 消费完整字节帧。
    fun feed(bytes: ByteArray)
    // 清空屏幕、滚屏和字节解析器。
    fun clear()
    // 按回放对应的网格设置显示模型。
    fun resize(rows: ULong, cols: ULong)
    // 收完本轮回放的最后一帧。
    suspend fun finishReplay()
}

// 维护一块画面对应的 PTY 接入。调用方在同一个串行上下文驱动会话和显示。
class TerminalSession(private val connection: RuntimeConnection, private val display: TerminalDisplay) {
    enum class Phase { Opening, Replaying, Running, Reconnecting, Exited }

    data class Screen(
        val phase: Phase = Phase.Opening,
        val terminalID: String? = null,
        val executorID: String? = null,
        val directory: String? = null,
        val nextCursor: ULong = 0uL,
        val truncationCount: Int = 0,
        val exitCode: Long? = null,
        val errorMessage: String? = null,
    )

    private data class Size(val rows: ULong, val cols: ULong)

    private val mutableScreen = MutableStateFlow(Screen())
    val screen = mutableScreen.asStateFlow()
    private var started = false
    private var epoch: Long? = null
    private var visibleSize: Size? = null
    private var sentSize: Size? = null
    private var redraw: Job? = null
    private var writer: Job? = null
    private var outbound: Channel<ClientNotification>? = null
    private var openingID: CompletableDeferred<String>? = null

    // 新建 PTY，随后接收输出并在断线后继续接入。
    suspend fun run(open: TerminalOpenParams) {
        // 1. 按指定位置和初始网格创建一次。
        runTerminal(open, null)
    }

    // 接入已有 PTY，从新画面的起点接收输出。
    suspend fun run(attaching: String) {
        // 1. 使用同一个终端 ID 接入。
        runTerminal(null, attaching)
    }

    private suspend fun runTerminal(open: TerminalOpenParams?, attaching: String?) = coroutineScope {
        if (started) return@coroutineScope
        started = true
        mutableScreen.value = Screen(terminalID = attaching, executorID = open?.executorID, directory = open?.directory)
        var serverID: String? = null
        var replayTruncated = false
        // 1. 先登记有序通知，再接入并应用回执的目录和网格。
        val events = connection.listen(NotificationScope.Server)
        redrawScope = this
        try {
            for (event in events) {
                when (event) {
                    is ConnectionEvent.StatusChanged -> when (event.status) {
                        ConnectionStatus.Connected -> {
                            val connectedEpoch = event.connectedEpoch ?: continue
                            if (connection.getConnectedEpoch() != connectedEpoch) continue
                            val connectedServerID = connection.serverId.value
                            if (serverID != null && serverID != connectedServerID) {
                                mutableScreen.update { it.copy(errorMessage = "服务器已更换，无法接回终端") }
                                break
                            }
                            serverID = connectedServerID
                            epoch = connectedEpoch
                            replayTruncated = false
                            val terminalID = screen.value.terminalID
                            try {
                                val size = if (terminalID != null) {
                                    mutableScreen.update { it.copy(phase = Phase.Replaying) }
                                    val result = connection.call(RuntimeMethods.terminalAttach,
                                        TerminalAttachParams(terminalID, screen.value.nextCursor), connectedEpoch)
                                    mutableScreen.update { it.copy(executorID = result.executorID, directory = result.directory) }
                                    Size(result.rows, result.cols)
                                } else {
                                    val params = checkNotNull(open)
                                    val openingSize = visibleSize ?: Size(params.rows, params.cols)
                                    val id = CompletableDeferred<String>()
                                    openingID = id
                                    try {
                                        val result = connection.call(RuntimeMethods.terminalOpen,
                                            params.copy(rows = openingSize.rows, cols = openingSize.cols), connectedEpoch)
                                        mutableScreen.update { it.copy(terminalID = result.terminalID,
                                            executorID = result.executorID, directory = result.directory, phase = Phase.Replaying) }
                                        id.complete(result.terminalID)
                                    } catch (error: Exception) {
                                        id.completeExceptionally(error)
                                        throw error
                                    } finally {
                                        openingID = null
                                    }
                                    openingSize
                                }
                                sentSize = size
                                display.resize(size.rows, size.cols)
                            } catch (error: CancellationException) {
                                throw error
                            } catch (error: RuntimeConnectionException) {
                                if (terminalID != null && (error is RuntimeConnectionException.NotConnected ||
                                        error is RuntimeConnectionException.Unconfirmed)) {
                                    mutableScreen.update { it.copy(phase = Phase.Reconnecting) }
                                    continue
                                }
                                val message = if (error is RuntimeConnectionException.Rpc && error.code == -32004) {
                                    "终端已结束"
                                } else error.message
                                mutableScreen.update { it.copy(errorMessage = message) }
                                break
                            }
                        }
                        ConnectionStatus.Connecting, ConnectionStatus.Reconnecting, ConnectionStatus.Disconnected -> {
                            if (screen.value.terminalID != null) mutableScreen.update { it.copy(phase = Phase.Reconnecting) }
                            epoch = null
                            outbound?.cancel()
                            outbound = null
                            redraw?.cancelAndJoin()
                            writer?.cancelAndJoin()
                        }
                        else -> {
                            mutableScreen.update { it.copy(errorMessage = "无法连接服务器") }
                            break
                        }
                    }
                    is ConnectionEvent.Notification -> when (val notification = event.notification) {
                        is ServerNotification.TerminalOutput -> {
                            // 2. 顺序交付匹配的帧，保存显示模型已消费的字节游标。
                            val output = notification.params
                            val phase = screen.value.phase
                            if (output.terminalID != screen.value.terminalID ||
                                (phase != Phase.Replaying && phase != Phase.Running)) continue
                            if (output.truncated) {
                                display.clear()
                                if (phase == Phase.Replaying) replayTruncated = true
                            }
                            output.data?.takeIf { it.isNotEmpty() }?.let(display::feed)
                            mutableScreen.update { it.copy(nextCursor = output.nextCursor,
                                truncationCount = it.truncationCount + if (output.truncated) 1 else 0) }
                            if (phase == Phase.Replaying && !output.hasMore) {
                                display.finishReplay()
                                val connectedEpoch = epoch ?: continue
                                if (connection.getConnectedEpoch() != connectedEpoch) continue
                                val queue = Channel<ClientNotification>(Channel.UNLIMITED)
                                outbound = queue
                                writer = launch {
                                    try {
                                        for (frame in queue) connection.notify(frame, connectedEpoch)
                                    } catch (_: RuntimeConnectionException) {
                                        queue.cancel()
                                    }
                                }
                                mutableScreen.update { it.copy(phase = Phase.Running) }
                                visibleSize?.let {
                                    if (replayTruncated && it == sentSize) nudgeRedraw(this)
                                    else sendSize(it)
                                }
                            } else if (phase == Phase.Running && output.truncated) {
                                nudgeRedraw(this)
                            }
                        }
                        is ServerNotification.TerminalExited -> {
                            // 3. 终端退出时保留已交付的末屏和退出原因。
                            val exited = notification.params
                            if (exited.terminalID != screen.value.terminalID) continue
                            mutableScreen.update { it.copy(exitCode = exited.exitCode, errorMessage = exited.error) }
                            break
                        }
                        else -> Unit
                    }
                }
            }
        } finally {
            events.cancel()
            redrawScope = null
            epoch = null
            outbound?.cancel()
            outbound = null
            redraw?.cancel()
            writer?.cancel()
            mutableScreen.update { it.copy(phase = Phase.Exited) }
        }
    }

    // 按到达顺序送出按键、自动应答或粘贴的原始字节。
    fun sendInput(bytes: ByteArray) {
        // 1. 只接受已完成回放的当前终端的非空输入。
        val terminalID = screen.value.terminalID ?: return
        if (screen.value.phase == Phase.Running && bytes.isNotEmpty()) {
            outbound?.trySend(ClientNotification.TerminalInput(TerminalInputParams(terminalID, bytes.copyOf())))
        }
    }

    // 记录页面可见网格，并在回放完成后报告尺寸变化。
    fun fit(rows: ULong, cols: ULong) {
        // 1. 仅取可用于 PTY 的正尺寸。
        if (rows !in 1uL..65535uL || cols !in 1uL..65535uL) return
        val size = Size(rows, cols)
        visibleSize = size
        if (screen.value.phase == Phase.Running) sendSize(size)
    }

    // 停止报告隐藏页面的网格变化。
    fun hide() {
        // 1. 清掉可见网格并停止延后的重绘。
        visibleSize = null
        redraw?.cancel()
    }

    // 请求服务端重置当前终端画面。
    suspend fun reset() {
        // 1. 在当前接入请求清屏，再安排可见屏幕重绘。
        val connectedEpoch = epoch ?: throw RuntimeConnectionException.NotConnected()
        val terminalID = screen.value.terminalID ?: throw RuntimeConnectionException.NotConnected()
        if (screen.value.phase != Phase.Running) throw RuntimeConnectionException.NotConnected()
        connection.call(RuntimeMethods.terminalReset, TerminalParams(terminalID), connectedEpoch)
        if (epoch == connectedEpoch) {
            // 重绘归本次 run 所有；等待期间可由 hide 或断线取消。
            redrawScope?.let { nudgeRedraw(it) }
        }
    }

    // 等待显式关闭的回执；已发出 open 时先等终端 ID。
    suspend fun close() {
        // 1. 未发出新建请求时直接结束；已有请求时关闭原接入上的终端。
        if (screen.value.phase == Phase.Exited) return
        val opening = openingID
        if (!started && opening == null) {
            started = true
            mutableScreen.update { it.copy(phase = Phase.Exited) }
            return
        }
        val connectedEpoch = epoch ?: throw RuntimeConnectionException.NotConnected()
        val terminalID = screen.value.terminalID ?: opening?.await() ?: throw RuntimeConnectionException.NotConnected()
        connection.call(RuntimeMethods.terminalClose, TerminalParams(terminalID), connectedEpoch)
    }

    private var redrawScope: CoroutineScope? = null

    private fun sendSize(size: Size) {
        val terminalID = screen.value.terminalID ?: return
        if (size != sentSize && outbound?.trySend(ClientNotification.TerminalResize(
                TerminalResizeParams(terminalID, size.rows, size.cols)))?.isSuccess == true) {
            sentSize = size
        }
    }

    // 临时减少一行，再恢复此时可见的网格。
    private fun nudgeRedraw(scope: CoroutineScope) {
        // 1. 网格变化时直接发尺寸，尺寸相同时稍后恢复减掉的一行。
        val size = visibleSize ?: return
        if (screen.value.phase != Phase.Running) return
        redraw?.cancel()
        if (size != sentSize || size.rows == 1uL) {
            sendSize(size)
            return
        }
        sendSize(size.copy(rows = size.rows - 1uL))
        redraw = scope.launch {
            delay(100)
            visibleSize?.let { sendSize(it) }
        }
    }
}
