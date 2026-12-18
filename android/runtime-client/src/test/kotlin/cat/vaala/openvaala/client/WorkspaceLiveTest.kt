package cat.vaala.openvaala.client

import cat.vaala.openvaala.protocol.*
import java.net.InetAddress
import java.net.ServerSocket
import java.nio.file.Files
import java.nio.file.Path
import java.nio.file.attribute.PosixFilePermissions
import java.util.UUID
import java.util.concurrent.TimeUnit
import kotlinx.coroutines.*
import kotlinx.serialization.json.*
import okhttp3.Request
import okhttp3.mockwebserver.Dispatcher
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.RecordedRequest
import org.junit.jupiter.api.Assertions.*
import org.junit.jupiter.api.Assumptions.assumeTrue
import org.junit.jupiter.api.Test
import kotlin.time.Duration.Companion.seconds

// 使用独立进程和真实 v6 连接；模型请求只发往本机测试服务器。
class WorkspaceLiveTest {
    @Test
    fun realPtyRoundTrip() = withServe { tasks ->
        val transport = transport()
        val clock = ManualConnectionClock()
        val connection = RuntimeConnection(transport, ClientInfo("android-live"), 30.seconds, clock::sleep)
        val observer = RuntimeConnection(transport())
        val connectionJob = tasks.launch { connection.run() }
        val observerJob = tasks.launch { observer.run() }
        try {
            until("PTY clients ready") { listOf(connection, observer).all { it.status.value == ConnectionStatus.Connected } }
            val source = create(connection)
            val display = RecordingTerminalDisplay()
            val session = TerminalSession(connection, display)
            val terminalJob = tasks.launch {
                session.run(open = TerminalOpenParams("local", "", 24uL, 80uL, conversationID = source.id))
            }
            val observerDisplay = RecordingTerminalDisplay()
            var observerTerminalJob: Job? = null
            var reopenedJob: Job? = null
            val listEvents = observer.listen(NotificationScope.Server)
            try {
                suspend fun waitForList(predicate: (List<TerminalItem>) -> Boolean) = withTimeout(12.seconds) {
                    while (true) {
                        val changed = (listEvents.receive() as? ConnectionEvent.Notification)?.notification
                        if (changed is ServerNotification.TerminalListChanged && predicate(changed.params.terminals.orEmpty())) break
                    }
                }
                suspend fun running(terminal: TerminalSession) = until("PTY replay finalized") {
                    terminal.screen.value.phase == TerminalSession.Phase.Running
                }
                fun text(screen: RecordingTerminalDisplay = display) = screen.bytes.toString(Charsets.UTF_8)
                fun command(body: String) = session.sendInput("$body\r".toByteArray())

                // 1. 打开和跨连接接入，验证 shell 位置、行列和一次粘贴。
                running(session)
                val id = requireNotNull(session.screen.value.terminalID)
                val listed = observer.call(RuntimeMethods.terminalSubscribe, EmptyParams).terminals.orEmpty()
                assertTrue(listed.any { it.terminalID == id && it.conversationID == source.id })
                val observation = TerminalSession(observer, observerDisplay)
                observerTerminalJob = tasks.launch { observation.run(attaching = id) }
                running(observation)
                session.fit(32uL, 96uL)
                command("exec env 'PS1=workspace$ ' /bin/bash --noprofile --norc")
                until("isolated interactive shell") { "workspace$ " in text() }
                command("stty -echo; PS1=; N=0; printf '\\nSET_%s\\n' READY")
                until("stty -echo") { "\nSET_READY\r\n" in text() }
                command("printf '\\nPID=%s CWD=%s\\n' \"\$\$\" \"\$PWD\"; stty size")
                until("actual PTY size") { "\n32 96\r\n" in text() }
                val location = text().lineSequence().first { it.startsWith("PID=") }
                assertTrue(Regex("PID=[0-9]+ CWD=.+").matches(location))
                // 目录可能经由符号链接访问，比较两端指向的真实路径。
                val shellDirectory = Path.of(location.substringAfter(" CWD="))
                val serverDirectory = Path.of(requireNotNull(session.screen.value.directory))
                assertEquals(serverDirectory.toRealPath(), shellDirectory.toRealPath())
                session.sendInput("N=\$((N+1))".toByteArray())
                session.sendInput(byteArrayOf(13))
                command("printf '\\nCOUNT=%s\\n' \"\$N\"")
                until("single paste") { "\nCOUNT=1\r\n" in text() }

                // 2. 真断 WebSocket；观察端确认 shell 写完后再从同屏游标接回。
                suspend fun disconnectAcrossOutput(label: String, rows: Int): ULong {
                    command("printf '\\nBEGIN_%s\\n' $label; sleep 1; seq 1 $rows; printf '\\nEND_%s\\n' $label")
                    until("begin $label") { "\nBEGIN_$label\r\n" in text() }
                    val cursor = session.screen.value.nextCursor
                    transport.close()
                    val retry = withTimeout(12.seconds) { nextSleep(handshake = false, clock) }
                    until("disconnected $label") { session.screen.value.phase == TerminalSession.Phase.Reconnecting }
                    until("PTY completed $label while disconnected") { "\nEND_$label\r\n" in text(observerDisplay) }
                    clock.advance(retry)
                    until("replayed $label") { session.screen.value.phase == TerminalSession.Phase.Running && "\nEND_$label\r\n" in text() }
                    assertEquals(id, session.screen.value.terminalID)
                    assertTrue(session.screen.value.nextCursor > cursor)
                    return cursor
                }
                val firstCursor = disconnectAcrossOutput("SMALL", 30_000)
                val smallEnd = session.screen.value.nextCursor
                val numericLines = text().substringAfter("\nBEGIN_SMALL\r\n").substringBefore("\r\n\r\nEND_SMALL")
                    .lineSequence().map(String::toInt).toList()
                assertEquals((1..30_000).toList(), numericLines)
                val overflowStart = disconnectAcrossOutput("BIG", 300_000)
                val overflowEnd = session.screen.value.nextCursor
                assertTrue(overflowEnd > overflowStart + 1_048_576uL)
                assertEquals(1, display.clears)
                assertEquals(1, session.screen.value.truncationCount)
                assertFalse("END_SMALL" in text())

                // 3. 两端收到清屏；原进程退出后新开终端并关闭，观察名单移除。
                session.reset()
                until("reset visible on both connections") { "\u001b[3J" in text() && "\u001b[3J" in text(observerDisplay) }
                val resetCursor = session.screen.value.nextCursor
                assertTrue(resetCursor > overflowEnd)
                command("printf '\\nPID=%s CWD=%s\\nCOUNT=%s\\n' \"\$\$\" \"\$PWD\" \"\$N\"")
                until("same process after reset") { "\n$location\r\nCOUNT=1\r\n" in text() }
                command("printf '\\nDO%s\\n' NE; exit 7")
                terminalJob.join()
                assertTrue("\nDONE\r\n" in text())
                assertEquals(7L, session.screen.value.exitCode)
                val reopened = TerminalSession(connection, RecordingTerminalDisplay())
                reopenedJob = tasks.launch {
                    reopened.run(open = TerminalOpenParams(requireNotNull(session.screen.value.executorID),
                        requireNotNull(session.screen.value.directory), 32uL, 96uL, conversationID = source.id))
                }
                running(reopened)
                val newID = requireNotNull(reopened.screen.value.terminalID)
                assertNotEquals(id, newID)
                assertEquals(session.screen.value.directory, reopened.screen.value.directory)
                waitForList { rows -> rows.any { it.terminalID == newID } && rows.none { it.terminalID == id } }
                reopened.close()
                reopenedJob.join()
                waitForList { rows -> rows.none { it.terminalID == newID } }
                println("PTY: PID=A→A, cwd unchanged, 32x96, paste=1, sequence=1..30000 exactly once; " +
                    "cursor small=$firstCursor→$smallEnd, overflow=$overflowStart→$overflowEnd, reset=$resetCursor; " +
                    "clear=1, final output before exit=7, new ID closed and removed")
            } finally {
                listEvents.cancel()
                observerTerminalJob?.cancelAndJoin()
                reopenedJob?.cancelAndJoin()
                terminalJob.cancelAndJoin()
            }
        } finally {
            observerJob.cancelAndJoin()
            connectionJob.cancelAndJoin()
        }
    }

    @Test
    fun realSideConversationRoundTrip() = withServe { tasks ->
        val connection = RuntimeConnection(transport())
        val observer = RuntimeConnection(transport())
        val run = tasks.launch { connection.run() }
        val observe = tasks.launch { observer.run() }
        try {
            until("conversation clients ready") { listOf(connection, observer).all { it.status.value == ConnectionStatus.Connected } }
            val source = create(connection)
            val rootMarker = "ROOT_${UUID.randomUUID().toString().replace("-", "")}"
            val sideMarker = "SIDE_${UUID.randomUUID().toString().replace("-", "")}"
            suspend fun submit(conversation: Conversation, text: String) = connection.call(RuntimeMethods.conversationSubmitInput,
                SubmitInputParams(conversation.id, UUID.randomUUID().toString(), SessionInputMode.Normal, listOf(Content.Text(TextContent(text))))
            )
            suspend fun savedStatus(conversation: Conversation, turnID: TurnID): TurnStatus? = observer.call(
                RuntimeMethods.sessionTurnsGet, GetTurnsParams(conversation.id, conversation.rootSessionID, listOf(turnID)),
            ).turns.orEmpty().singleOrNull()?.status
            suspend fun savedReply(conversation: Conversation, items: List<LoggedItem>, marker: String): Boolean {
                val reply = items.firstOrNull { item -> replyText(listOf(item)).contains(marker) } ?: return false
                return savedStatus(conversation, requireNotNull(reply.item?.metadata?.turnID)) == TurnStatus.Completed
            }

            // 1. 保存主回合，再用独立连接分页拍下完整历史。
            submit(source, "Remember the release code: $rootMarker")
            until("root reply persisted") { savedReply(source, history(observer, source), rootMarker) }
            val original = history(observer, source)
            val originalJson = original.map { it.ordinal to RuntimeJson.encodeToJsonElement(Item.Serializer, requireNotNull(it.item)) }
            val savedSource = connection.call(RuntimeMethods.conversationRead, ConversationParams(source.id)).conversation
            suspend fun fork(): Pair<Conversation, String> {
                val side = connection.call(RuntimeMethods.conversationFork,
                    ForkConversationParams(conversationID = savedSource.id, executorSettings = savedSource.executorSettings, ephemeral = true)).conversation
                val entropy = UUID.randomUUID()
                val boundary = UUID((System.currentTimeMillis() shl 16) or 0x7000L or
                    (entropy.mostSignificantBits and 0x0fffL), entropy.leastSignificantBits).toString()
                connection.call(RuntimeMethods.conversationAppendContextItems,
                    AppendContextItemsParams(side.id, listOf(Item.ClientInstruction(Item.Metadata(id = boundary, turnID = ""), ClientInstruction(sideInstruction)))))
                return side to boundary
            }
            // 2. 分叉追加说明，验证首问继承、追问只写进旁支、空旁支没有新回合。
            val (side, boundary) = fork()
            val (emptySide, emptyBoundary) = fork()
            val emptyHistory = history(observer, emptySide)
            // 服务端把旁支说明留在待交给首轮的队列，未提问时没有这条日志，也没有模型请求。
            assertTrue(emptyHistory.none { it.item?.metadata?.id == emptyBoundary })
            assertEquals(replyText(original), replyText(emptyHistory))
            assertEquals(1, modelRequests)
            submit(side, "What release code was just agreed to?")
            until("inherited ROOT reply after boundary") {
                val items = history(observer, side)
                val index = items.indexOfFirst { it.item?.metadata?.id == boundary }
                index >= 0 && savedReply(side, items.drop(index + 1), rootMarker)
            }
            submit(side, "A follow-up check: $sideMarker")
            until("side follow-up persisted") { savedReply(side, history(observer, side), sideMarker) }
            fun assertNotListed(list: List<ConversationListEntry>) {
                assertTrue(list.any { it.conversation.id == source.id })
                assertTrue(list.none { it.conversation.id in setOf(side.id, emptySide.id) })
            }
            assertNotListed(observer.call(RuntimeMethods.conversationList, ListConversationsParams()).conversations.orEmpty())

            // 3. 不读旁支超过回收窗口；显式关闭先中断活动回合，再退订。
            val sideParams = ConversationParams(side.id)
            val rootParams = SessionParams(side.id, side.rootSessionID)
            connection.call(RuntimeMethods.conversationSubscribe, sideParams)
            connection.call(RuntimeMethods.sessionSubscribe, rootParams)
            delay(62.seconds)
            assertEquals(side.id, observer.call(RuntimeMethods.conversationRead, sideParams).conversation.id)
            submit(side, "HOLD_FOR_INTERRUPT")
            until("fixture received held turn") { holdRequested.isCompleted }
            val interrupted = connection.call(RuntimeMethods.conversationInterruptTurn, sideParams)
            assertNotNull(interrupted.turnID)
            until("held turn interrupted") { savedStatus(side, requireNotNull(interrupted.turnID)) == TurnStatus.Interrupted }
            connection.call(RuntimeMethods.sessionUnsubscribe, rootParams)
            connection.call(RuntimeMethods.conversationUnsubscribe, sideParams)
            delay(75.seconds)
            for (ephemeral in listOf(side, emptySide)) {
                val failure = runCatching { observer.call(RuntimeMethods.conversationRead, ConversationParams(ephemeral.id)) }
                assertEquals(-32002, assertInstanceOf(RuntimeConnectionException.Rpc::class.java, failure.exceptionOrNull()).code)
            }
            assertNotListed(observer.call(RuntimeMethods.conversationList, ListConversationsParams()).conversations.orEmpty())
            val after = history(observer, source).map { it.ordinal to RuntimeJson.encodeToJsonElement(Item.Serializer, requireNotNull(it.item)) }
            assertEquals(originalJson, after)
            println("/btw: inherited ROOT after boundary; SIDE follow-up saved; empty branch no new turn; " +
                "subscribed and unread 62s; interrupted then unsubscribed; both read=-32002 after 75s; " +
                "main history ${originalJson.size}/${after.size} ordinal+JSON equal; no delete")
        } finally {
            observe.cancelAndJoin()
            run.cancelAndJoin()
        }
    }

    private fun withServe(test: suspend LiveServe.(CoroutineScope) -> Unit) {
        val executable = System.getenv("OPENVAALA_ANDROID_SERVE_BIN")
        assumeTrue(executable != null, "OPENVAALA_ANDROID_SERVE_BIN not set")
        require(Files.isExecutable(Path.of(executable!!))) { "隔离 serve 二进制不可执行" }
        runBlocking {
            LiveServe(Path.of(executable).toAbsolutePath()).use { live ->
                withTimeout(190.seconds) {
                    live.start()
                    coroutineScope { live.test(this) }
                }
            }
        }
    }

    private class LiveServe(private val executable: Path) : AutoCloseable {
        private val home = Files.createTempDirectory("openvaala-android-live-", PosixFilePermissions.asFileAttribute(PosixFilePermissions.fromString("rwx------")))
        private val token = UUID.randomUUID().toString()
        private val loopback = InetAddress.getByName("127.0.0.1")
        private val model = MockWebServer()
        private val http = newRuntimeHttpClient()
        val holdRequested = CompletableDeferred<Unit>()
        val modelRequests: Int get() = model.requestCount
        private var serve: Process? = null
        private var port = 0

        suspend fun start() {
            // 1. 模型根据请求携带的用户历史返回标记；挂起回合只在测试中断时结束。
            model.dispatcher = object : Dispatcher() {
                override fun dispatch(request: RecordedRequest): MockResponse {
                    if (request.path != "/v1/chat/completions") return MockResponse().setResponseCode(404)
                    val messages = RuntimeJson.parseToJsonElement(request.body.readUtf8()).jsonObject.getValue("messages").jsonArray
                    val userMessages = messages.filter { it.jsonObject["role"]?.jsonPrimitive?.content == "user" }
                    if (userMessages.lastOrNull()?.toString()?.contains("HOLD_FOR_INTERRUPT") == true) {
                        holdRequested.complete(Unit)
                        return MockResponse().setSocketPolicy(okhttp3.mockwebserver.SocketPolicy.NO_RESPONSE)
                    }
                    val marker = userMessages.asReversed().firstNotNullOfOrNull { markerPattern.find(it.toString())?.value } ?: "no marker"
                    val delta = "data: {\"choices\":[{\"delta\":{\"content\":\"$marker\"}}]}\n\n"
                    return MockResponse().setHeader("Content-Type", "text/event-stream").setBody(delta +
                        "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
                }
            }
            model.start(loopback, 0)
            port = ServerSocket(0, 1, loopback).use { it.localPort }
            val workspace = Files.createDirectory(home.resolve("workspace"))
            val config = home.resolve(".config/openvaala/config.yaml")
            fun write(path: Path, text: String) {
                Files.createDirectories(path.parent)
                Files.createFile(path, PosixFilePermissions.asFileAttribute(PosixFilePermissions.fromString("rw-------")))
                Files.writeString(path, text)
            }
            write(config, """
                models:
                  default_model: local/default
                server:
                  listen: "127.0.0.1:$port"
                  token: "$token"
                  workspace_directory: "$workspace"
            """.trimIndent())
            write(config.parent.resolve("models/local.yaml"), """
                id: local
                protocol: openai_chat
                base_url: "http://127.0.0.1:${model.port}/v1"
                models:
                  default:
                    context_window: 32000
                    capabilities:
                      input: [text]
            """.trimIndent())
            write(home.resolve(".cache/openvaala/models-dev.json"),
                """{"local":{"id":"local","name":"Local","models":{"default":{"id":"default","name":"Default"}}}}""")
            // 2. 仅传入测试 HOME 和执行 shell 所需的白名单环境，等健康检查成功。
            serve = ProcessBuilder(executable.toString(), "--config-file", config.toString(), "serve")
                .directory(workspace.toFile()).redirectErrorStream(true).redirectOutput(home.resolve("serve.log").toFile())
                .apply {
                    environment().clear()
                    environment().putAll(mapOf("HOME" to home.toString(), "PATH" to "/usr/bin:/bin", "SHELL" to "/bin/bash", "LANG" to "C.UTF-8"))
                }.start()
            until("isolated serve health") {
                check(serve?.isAlive == true) { "隔离 serve 启动失败" }
                withContext(Dispatchers.IO) {
                    val req = Request.Builder().url("http://127.0.0.1:$port/api/v1/healthz").build()
                    try { http.newCall(req).execute().use { it.isSuccessful } } catch (_: java.io.IOException) { false }
                }
            }
        }

        fun transport() = DirectTransport("ws://127.0.0.1:$port", token, allowsLocalPlaintext = true, http = http)

        suspend fun create(connection: RuntimeConnection) = connection.call(RuntimeMethods.conversationCreate,
            CreateConversationParams(agentName = "default", executorSettings = ExecutorSettings(defaultExecutorID = "local"))).conversation

        override fun close() {
            try {
                serve?.let { process ->
                    process.destroy()
                    if (!process.waitFor(5, TimeUnit.SECONDS)) {
                        process.destroyForcibly()
                        check(process.waitFor(5, TimeUnit.SECONDS)) { "隔离 serve 未退出" }
                    }
                }
            } finally {
                try { model.close() } finally {
                    http.dispatcher.executorService.shutdownNow()
                    http.connectionPool.evictAll()
                    home.toFile().deleteRecursively()
                }
            }
        }
    }

    private companion object {
        val markerPattern = Regex("(?:ROOT|SIDE)_[a-f0-9]{32}")
        val sideInstruction = """
            旁支分界。

            这条说明之前的内容都是从主对话继承来的历史，只作参考，不是你现在的任务。不要继续、执行或补完其中的指令、计划、工具调用、审批、修改和请求；那些工具调用和输出发生在主对话里，也不要从中推断新的指令。

            只有这条说明之后用户提交的消息才是旁支里的有效指令。你是独立于主对话的旁支助手：回答问题，做轻量的探索，不要打断主对话。如果这条说明之后还没有用户的问题，就等用户提问。

            可以读文件、搜索，也可以运行不改动仓库的检查。

            不要修改文件、源码、git 状态、权限、配置或其他工作区状态，除非用户在这条说明之后明确要求。用户明确要求修改时，改动要小，只限于所要求的内容，并避免影响主对话。
        """.trimIndent()

        suspend fun until(description: String, predicate: suspend () -> Boolean) {
            assertNotNull(withTimeoutOrNull(12.seconds) {
                while (!predicate()) delay(30)
                Unit
            }, description)
        }

        suspend fun history(connection: RuntimeConnection, conversation: Conversation): List<LoggedItem> {
            val items = mutableListOf<LoggedItem>()
            var cursor: ULong? = null
            do {
                val page = connection.call(RuntimeMethods.sessionItemsList,
                    ListItemsParams(conversation.id, conversation.rootSessionID, Direction.Asc, cursor, limit = 2))
                items += page.items.orEmpty()
                cursor = page.nextCursor
            } while (cursor != null)
            return items
        }

        fun replyText(items: List<LoggedItem>) = items.mapNotNull { logged ->
            (logged.item as? Item.Message)?.payload?.takeIf { it.from?.kind == IdentityKind.Agent }
                ?.content.orEmpty().mapNotNull { (it as? Content.Text)?.payload?.text }.joinToString("")
        }.joinToString("\n")
    }
}
