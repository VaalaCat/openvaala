package cat.vaala.openvaala.client

import cat.vaala.openvaala.protocol.IdentityKind
import cat.vaala.openvaala.protocol.Content
import cat.vaala.openvaala.protocol.CreateConversationParams
import cat.vaala.openvaala.protocol.Direction
import cat.vaala.openvaala.protocol.ExecutorSettings
import cat.vaala.openvaala.protocol.Item
import cat.vaala.openvaala.protocol.ListConversationsParams
import cat.vaala.openvaala.protocol.ListItemsParams
import cat.vaala.openvaala.protocol.LoggedItem
import cat.vaala.openvaala.protocol.RuntimeMethods
import cat.vaala.openvaala.protocol.ServerNotification
import cat.vaala.openvaala.protocol.SessionInputMode
import cat.vaala.openvaala.protocol.SessionParams
import cat.vaala.openvaala.protocol.SubmitInputParams
import cat.vaala.openvaala.protocol.TextContent
import java.io.File
import java.net.URI
import java.util.UUID
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.channels.ReceiveChannel
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeout
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json
import okhttp3.Request
import org.junit.jupiter.api.Assertions.assertEquals
import org.junit.jupiter.api.Assertions.assertNotEquals
import org.junit.jupiter.api.Assertions.assertNotNull
import org.junit.jupiter.api.Assertions.assertTrue
import org.junit.jupiter.api.Assumptions.assumeTrue
import org.junit.jupiter.api.MethodOrderer
import org.junit.jupiter.api.Order
import org.junit.jupiter.api.Test
import org.junit.jupiter.api.TestMethodOrder
import kotlin.time.Duration.Companion.seconds

// RealServeTest 对接隔离的真实 Linux openvaala serve 与双 Relay 实例；未配置环境变量时自动跳过。
@TestMethodOrder(MethodOrderer.OrderAnnotation::class)
class RealServeTest {
    @Serializable
    private data class InstanceList(val instances: List<String>)

    @Test
    @Order(1)
    fun directListsAndRoundTripsAgainstServe() = runBlocking {
        val linkFile = System.getenv("OPENVAALA_ANDROID_DIRECT_LINK_FILE")
        assumeTrue(!linkFile.isNullOrBlank(), "OPENVAALA_ANDROID_DIRECT_LINK_FILE not set")
        val raw = File(linkFile!!).readText().trim()
        val parsed = parseServerLink(raw) as ServerLinkInput.Direct
        val token = requireNotNull(parsed.token) { "direct link missing token" }

        withTimeout(60.seconds) {
            val transport = DirectTransport(parsed.address, token = token, allowsLocalPlaintext = true)
            val connection = RuntimeConnection(transport)
            val serverEvents = connection.listen(NotificationScope.Server)
            val runJob = launch { connection.run() }
            try {
                waitForConnectedOrFail(serverEvents)
                val serverId = requireNotNull(connection.serverId.value)
                assertTrue(serverId.isNotEmpty())
                val list = connection.call(RuntimeMethods.conversationList, ListConversationsParams())
                assertNotNull(list)

                val created = connection.call(
                    RuntimeMethods.conversationCreate,
                    CreateConversationParams(agentName = "default", executorSettings = ExecutorSettings(defaultExecutorID = "local")),
                )
                val convId = created.conversation.id
                val sessionId = created.conversation.rootSessionID
                val convEvents = connection.listen(NotificationScope.Conversation(convId))
                try {
                    connection.call(RuntimeMethods.sessionSubscribe, SessionParams(conversationID = convId, sessionID = sessionId))
                    val marker = "android-direct-${UUID.randomUUID().toString().lowercase()}"
                    connection.call(
                        RuntimeMethods.conversationSubmitInput,
                        SubmitInputParams(
                            conversationID = convId,
                            inputID = UUID.randomUUID().toString().lowercase(),
                            mode = SessionInputMode.Normal,
                            content = listOf(Content.Text(TextContent(text = marker))),
                        ),
                    )
                    val savedReply = waitForSavedReply(convEvents, marker)
                    val history = connection.call(
                        RuntimeMethods.sessionItemsList,
                        ListItemsParams(conversationID = convId, sessionID = sessionId, order = Direction.Asc),
                    )
                    val items = history.items ?: emptyList()
                    assertEquals(1, items.count { messageText(it, isUser = true) == marker })
                    assertEquals(
                        1,
                        items.count {
                            it.ordinal == savedReply.ordinal &&
                                messageText(it, isUser = false) == messageText(savedReply, isUser = false)
                        },
                    )
                    println("RealServe direct: server_id=$serverId conversation_id=$convId ordinal=${savedReply.ordinal} marker=$marker")
                } finally {
                    convEvents.cancel()
                }
            } finally {
                runJob.cancelAndJoin()
                serverEvents.cancel()
            }
        }
    }

    @Test
    @Order(2)
    fun relayRoundTripUsesHrwInstance() = runBlocking {
        val (target, token) = loadRelayCredentials()
        withTimeout(60.seconds) {
            val transport = RelayTransport(target, token = token, allowsLocalPlaintext = true)
            val connection = RuntimeConnection(transport)
            val serverEvents = connection.listen(NotificationScope.Server)
            val runJob = launch { connection.run() }
            try {
                waitForConnectedOrFail(serverEvents)
                val serverId = requireNotNull(connection.serverId.value)
                assertTrue(serverId.isNotEmpty())
                val route = requireNotNull(transport.route.value) as WorldRoute.Relay
                val expectedFirst = fetchExpectedFirstInstance(route.entry, target.publicKey)
                assertEquals(expectedFirst, route.instance)

                connection.call(RuntimeMethods.conversationList, ListConversationsParams())
                val created = connection.call(
                    RuntimeMethods.conversationCreate,
                    CreateConversationParams(agentName = "default", executorSettings = ExecutorSettings(defaultExecutorID = "local")),
                )
                val convId = created.conversation.id
                val sessionId = created.conversation.rootSessionID
                val convEvents = connection.listen(NotificationScope.Conversation(convId))
                try {
                    connection.call(RuntimeMethods.sessionSubscribe, SessionParams(conversationID = convId, sessionID = sessionId))
                    val marker = "android-relay-${UUID.randomUUID().toString().lowercase()}"
                    connection.call(
                        RuntimeMethods.conversationSubmitInput,
                        SubmitInputParams(
                            conversationID = convId,
                            inputID = UUID.randomUUID().toString().lowercase(),
                            mode = SessionInputMode.Normal,
                            content = listOf(Content.Text(TextContent(text = marker))),
                        ),
                    )
                    val savedReply = waitForSavedReply(convEvents, marker)
                    val history = connection.call(
                        RuntimeMethods.sessionItemsList,
                        ListItemsParams(conversationID = convId, sessionID = sessionId, order = Direction.Asc),
                    )
                    val items = history.items ?: emptyList()
                    assertEquals(1, items.count { messageText(it, isUser = true) == marker })
                    assertEquals(
                        1,
                        items.count {
                            it.ordinal == savedReply.ordinal &&
                                messageText(it, isUser = false) == messageText(savedReply, isUser = false)
                        },
                    )
                    val instanceHostPort = hostPort(route.instance)
                    println("RealServe relay: instance=$instanceHostPort server_id=$serverId conversation_id=$convId ordinal=${savedReply.ordinal} marker=$marker")
                } finally {
                    convEvents.cancel()
                }
            } finally {
                runJob.cancelAndJoin()
                serverEvents.cancel()
            }

            // 错误 token 只登录一次即进入 Unauthorized，不重连。
            val rejected = RuntimeConnection(RelayTransport(target, token = "intentionally-wrong-android-token", allowsLocalPlaintext = true))
            val rejectEvents = rejected.listen(NotificationScope.Server)
            val rejectJob = launch { rejected.run() }
            try {
                val statuses = mutableListOf<ConnectionStatus>()
                for (event in rejectEvents) {
                    if (event is ConnectionEvent.StatusChanged) {
                        statuses.add(event.status)
                        if (event.status == ConnectionStatus.Unauthorized || event.status == ConnectionStatus.Reconnecting) break
                    }
                }
                rejectJob.join()
                assertEquals(
                    listOf(ConnectionStatus.Disconnected, ConnectionStatus.Connecting, ConnectionStatus.Unauthorized),
                    statuses,
                )
                println("RealServe relay unauthorized statuses=$statuses")
            } finally {
                rejectJob.cancelAndJoin()
                rejectEvents.cancel()
            }
        }
    }

    @Test
    @Order(3)
    fun relayFailoverKeepsConversation() = runBlocking {
        val (target, token) = loadRelayCredentials()
        val pidsSpec = System.getenv("OPENVAALA_ANDROID_RELAY_PIDS")
        assumeTrue(!pidsSpec.isNullOrBlank(), "OPENVAALA_ANDROID_RELAY_PIDS not set")
        val instancePids = pidsSpec!!.split(',').associate { pair ->
            val eq = pair.indexOf('=')
            require(eq > 0) { "invalid OPENVAALA_ANDROID_RELAY_PIDS entry" }
            pair.substring(0, eq).trim() to pair.substring(eq + 1).trim().toLong()
        }

        withTimeout(90.seconds) {
            val transport = RelayTransport(target, token = token, allowsLocalPlaintext = true)
            val connection = RuntimeConnection(transport)
            val serverEvents = connection.listen(NotificationScope.Server)
            val runJob = launch { connection.run() }
            try {
                waitForConnectedOrFail(serverEvents)
                val initialServerId = requireNotNull(connection.serverId.value)
                val firstRoute = requireNotNull(transport.route.value) as WorldRoute.Relay
                val targetPid = requireNotNull(instancePids[firstRoute.instance]) {
                    "No PID recorded for active instance ${hostPort(firstRoute.instance)}"
                }

                val created = connection.call(
                    RuntimeMethods.conversationCreate,
                    CreateConversationParams(agentName = "default", executorSettings = ExecutorSettings(defaultExecutorID = "local")),
                )
                val convId = created.conversation.id
                val sessionId = created.conversation.rootSessionID
                val sync = ConversationSync(convId, connection)
                val syncJob = launch { sync.run() }
                val screenCh = kotlinx.coroutines.channels.Channel<ConversationScreen>(kotlinx.coroutines.channels.Channel.UNLIMITED)
                val collector = launch {
                    sync.screens().collect { screenCh.send(it) }
                }
                try {
                    // 等待首次同步完成。
                    for (screen in screenCh) {
                        if (screen.state == ConversationSyncState.Synced) break
                    }

                    // 发起一轮慢回复，随后立即停掉当前命中的中继实例触发切换。
                    val slowMarker = "android-slow-failover-${UUID.randomUUID().toString().lowercase()}"
                    sync.submit(listOf(Content.Text(TextContent(text = slowMarker))), SessionInputMode.Normal, UUID.randomUUID().toString())

                    // 等流式或请求发出片刻后停掉当前命中的中继进程。
                    val handle = ProcessHandle.of(targetPid).orElseThrow { IllegalStateException("relay pid $targetPid not alive") }
                    assertTrue(handle.destroy(), "failed to terminate active relay instance")

                    // 断言状态出现 Reconnecting -> Connected，route 切到另一个实例。
                    waitForStatus(ConnectionStatus.Reconnecting, serverEvents)
                    waitForStatus(ConnectionStatus.Connected, serverEvents)
                    val secondRoute = requireNotNull(transport.route.value) as WorldRoute.Relay
                    assertNotEquals(firstRoute.instance, secondRoute.instance)
                    assertEquals(initialServerId, connection.serverId.value)

                    // 等待重连补齐第一轮慢回复，核对不重复且对话 ID 未变。
                    var afterFirst: ConversationScreen? = null
                    for (screen in screenCh) {
                        if (screen.state == ConversationSyncState.Synced &&
                            screen.items.any { it.ordinal != null && messageText(it.item, isUser = false)?.contains(slowMarker) == true }
                        ) {
                            afterFirst = screen
                            break
                        }
                    }
                    val firstDone = requireNotNull(afterFirst)
                    assertEquals(convId, firstDone.conversationId)
                    assertEquals(1, firstDone.items.count { it.ordinal != null && messageText(it.item, isUser = true) == slowMarker })
                    assertEquals(1, firstDone.items.count { it.ordinal != null && messageText(it.item, isUser = false)?.contains(slowMarker) == true })

                    // 在切后的次选实例上继续发第二条消息并收到回复。
                    val secondMarker = "android-after-failover-${UUID.randomUUID().toString().lowercase()}"
                    sync.submit(listOf(Content.Text(TextContent(text = secondMarker))), SessionInputMode.Normal, UUID.randomUUID().toString())
                    var afterSecond: ConversationScreen? = null
                    for (screen in screenCh) {
                        if (screen.state == ConversationSyncState.Synced &&
                            screen.items.any { it.ordinal != null && messageText(it.item, isUser = false)?.contains(secondMarker) == true }
                        ) {
                            afterSecond = screen
                            break
                        }
                    }
                    val secondDone = requireNotNull(afterSecond)
                    assertEquals(1, secondDone.items.count { it.ordinal != null && messageText(it.item, isUser = false)?.contains(secondMarker) == true })

                    // 再用 session/items/list 核对远端持久历史一致。
                    val history = connection.call(
                        RuntimeMethods.sessionItemsList,
                        ListItemsParams(conversationID = convId, sessionID = sessionId, order = Direction.Asc),
                    )
                    val persisted = history.items ?: emptyList()
                    assertEquals(1, persisted.count { messageText(it, isUser = false)?.contains(slowMarker) == true })
                    assertEquals(1, persisted.count { messageText(it, isUser = false)?.contains(secondMarker) == true })

                    println(
                        "RealServe failover: from=${hostPort(firstRoute.instance)} to=${hostPort(secondRoute.instance)} " +
                            "server_id=$initialServerId conversation_id=$convId slow=$slowMarker second=$secondMarker",
                    )
                } finally {
                    collector.cancelAndJoin()
                    screenCh.close()
                    syncJob.cancelAndJoin()
                }
            } finally {
                runJob.cancelAndJoin()
                serverEvents.cancel()
            }
        }
    }

    private fun loadRelayCredentials(): Pair<WorldTarget, String> {
        val linkFile = System.getenv("OPENVAALA_ANDROID_RELAY_LINK_FILE")
        assumeTrue(!linkFile.isNullOrBlank(), "OPENVAALA_ANDROID_RELAY_LINK_FILE not set")
        val raw = File(linkFile!!).readText().trim()
        val (target, token) = WorldTarget.parse(raw)
        require(!token.isNullOrEmpty()) { "relay link missing token" }
        return target to token
    }

    private val discoveryJson = Json { ignoreUnknownKeys = true }

    private fun fetchExpectedFirstInstance(entry: String, publicKey: ByteArray): String {
        val http = newRuntimeHttpClient()
        val url = entry.trimEnd('/') + "/world/v1/relay/instances"
        http.newCall(Request.Builder().url(url).get().build()).execute().use { res ->
            assertEquals(200, res.code)
            val body = requireNotNull(res.body).string()
            val instances = discoveryJson.decodeFromString(InstanceList.serializer(), body).instances
            return RelayRouting.selectInstances(instances, publicKey).first()
        }
    }

    private suspend fun waitForConnectedOrFail(events: ReceiveChannel<ConnectionEvent>) {
        for (event in events) {
            if (event !is ConnectionEvent.StatusChanged) continue
            when (event.status) {
                ConnectionStatus.Connected -> return
                ConnectionStatus.Disconnected, ConnectionStatus.Connecting -> continue
                else -> error("initial connection failed with status=${event.status}")
            }
        }
        error("event channel closed before connected")
    }

    private suspend fun waitForSavedReply(events: ReceiveChannel<ConnectionEvent>, marker: String): LoggedItem {
        for (event in events) {
            if (event is ConnectionEvent.StatusChanged && event.status == ConnectionStatus.Reconnecting) {
                error("disconnected while waiting for saved reply")
            }
            if (event is ConnectionEvent.Notification) {
                val notif = event.notification
                if (notif is ServerNotification.ItemsSaved) {
                    val reply = notif.params.items?.firstOrNull {
                        messageText(it, isUser = false)?.contains(marker) == true
                    }
                    if (reply != null) return reply
                }
            }
        }
        error("event channel closed before saved reply arrived")
    }

    private fun messageText(logged: LoggedItem, isUser: Boolean): String? =
        logged.item?.let { messageText(it, isUser) }

    private fun messageText(item: Item, isUser: Boolean): String? {
        if (item !is Item.Message) return null
        val msg = item.payload ?: return null
        if ((msg.from?.kind == IdentityKind.User) != isUser) return null
        return (msg.content ?: emptyList()).mapNotNull { content ->
            (content as? Content.Text)?.payload?.text
        }.joinToString("")
    }

    private fun hostPort(url: String): String {
        val uri = URI(url)
        return "${uri.host}:${uri.port}"
    }
}
