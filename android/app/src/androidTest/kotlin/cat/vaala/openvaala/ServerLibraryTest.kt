package cat.vaala.openvaala

import android.content.Context
import androidx.test.core.app.ApplicationProvider
import androidx.test.ext.junit.runners.AndroidJUnit4
import cat.vaala.openvaala.client.ConnectionStatus
import cat.vaala.openvaala.client.ServerProfile
import cat.vaala.openvaala.client.newRuntimeHttpClient
import cat.vaala.openvaala.protocol.Conversation
import cat.vaala.openvaala.protocol.ConversationListEntry
import cat.vaala.openvaala.protocol.ExecutorSettings
import cat.vaala.openvaala.protocol.Project
import cat.vaala.openvaala.protocol.Session
import cat.vaala.openvaala.protocol.ServerNotification
import cat.vaala.openvaala.protocol.TerminalItem
import cat.vaala.openvaala.protocol.TerminalListResult
import cat.vaala.openvaala.protocol.TerminalsClosedParams
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeout
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith

@RunWith(AndroidJUnit4::class)
class ServerLibraryTest {
    private val context: Context = ApplicationProvider.getApplicationContext()

    private suspend fun waitUntil(timeoutMs: Long = 5_000L, predicate: () -> Boolean) {
        val deadline = System.currentTimeMillis() + timeoutMs
        while (System.currentTimeMillis() < deadline) {
            if (predicate()) return
            delay(40)
        }
        assertTrue("等待条件超时", predicate())
    }

    @Test
    fun capsActiveConnectionsAtThreeAndPreservesStateAcrossRestart() = runBlocking {
        val prefsName = "test_lib_${System.nanoTime()}"
        val prefs = context.getSharedPreferences(prefsName, Context.MODE_PRIVATE)
        val tokenStore = ServerTokenStore(context, prefsName = "${prefsName}_tok", keyAlias = "test.key.${System.nanoTime()}")
        val fixtures = LinkedHashMap<String, FixtureRuntime>()
        val library = withContext(Dispatchers.Main) {
            ServerLibrary(
                prefs = prefs,
                tokens = tokenStore,
                http = newRuntimeHttpClient(),
                makeTransport = { profile, token ->
                    fixtures.getOrPut(profile.id) { FixtureRuntime(serverId = profile.endpointName) }.also {
                        it.setTokenForSession(token)
                    }
                },
            )
        }

        val p1 = ServerProfile("wss://s1.example.com", "S1", false)
        val p2 = ServerProfile("wss://s2.example.com", "S2", false)
        val p3 = ServerProfile("wss://s3.example.com", "S3", false)
        val p4 = ServerProfile("wss://s4.example.com", "S4", false)

        val runJob = launch(Dispatchers.Main) { library.run() }
        try {
            withContext(Dispatchers.Main) {
                listOf(p1, p2, p3, p4).forEach { library.save(it, "fixture") }
                library.select(p1.id)
            }
            waitUntil {
                listOf(p1, p2, p3).all { library.getStatus(it.id) == ConnectionStatus.Connected }
            }
            // 第 4 台超出 3 台并发上限，保持 Inactive。
            assertEquals(ServerListStatus.Inactive, library.getListStatus(p4.id))
            assertNull(library.getConnection(p4.id))

            // 持久化 lastRoute 后重建 ServerLibrary，档案、选择与路由都在。
            val route = ConversationRoute(
                serverId = "s1.example.com",
                profileId = p1.id,
                conversationId = "conv-1",
                sessionId = "root",
                executorId = "local",
                title = "发布前检查",
                workspaceExecutorId = "local",
                workspaceDirectory = "/workspace/demo",
            )
            withContext(Dispatchers.Main) {
                library.lastRoute = route
            }
            // 删除 p4 后它的令牌也被删除。
            withContext(Dispatchers.Main) {
                library.remove(p4.id)
            }
            assertNull(tokenStore.get(p4.id))
            assertEquals(3, library.profiles.size)

            val restored = withContext(Dispatchers.Main) {
                ServerLibrary(prefs = prefs, tokens = tokenStore, http = newRuntimeHttpClient())
            }
            assertEquals(3, restored.profiles.size)
            assertEquals(p1.id, restored.selectedProfileId)
            assertEquals(route, restored.lastRoute)
        } finally {
            runJob.cancel()
        }
    }

    @Test
    fun distinguishesProjectsByServerAndKeepsOtherServerWhenOneIsUnauthorized() = runBlocking {
        val prefsName = "test_lib_multi_${System.nanoTime()}"
        val prefs = context.getSharedPreferences(prefsName, Context.MODE_PRIVATE)
        val tokenStore = ServerTokenStore(context, prefsName = "${prefsName}_tok", keyAlias = "test.key.${System.nanoTime()}")
        val sameTime = 1_700_000_000_000L

        val pGood = ServerProfile("wss://good.example.com", "主机 A", false)
        val pGood2 = ServerProfile("wss://good2.example.com", "主机 B", false)
        val pBad = ServerProfile("wss://bad.example.com", "未授权主机", false)

        fun makeEntry(id: String, dir: String) = ConversationListEntry(
            conversation = Conversation(
                id = id,
                executorSettings = ExecutorSettings(defaultExecutorID = "local", workspaceDirectories = mapOf("local" to dir)),
                updatedAt = sameTime,
                title = "标题 $id",
                rootSessionID = "root-$id",
            ),
            rootSession = Session(id = "root-$id", conversationID = id, agentName = "default"),
        )

        val fGood = FixtureRuntime(
            serverId = "server-a",
            conversations = mutableListOf(makeEntry("a-1", "/repo"), makeEntry("a-2", "/repo")),
            projects = mutableListOf(Project("local", "/repo", "同名项目", sameTime, sameTime, true)),
        )
        val fGood2 = FixtureRuntime(
            serverId = "server-b",
            conversations = mutableListOf(makeEntry("b-1", "/repo")),
            projects = mutableListOf(Project("local", "/repo", "同名项目", sameTime, sameTime, true)),
        )
        val fBad = FixtureRuntime(serverId = "server-bad", acceptedToken = "different-token")

        val library = withContext(Dispatchers.Main) {
            ServerLibrary(
                prefs = prefs,
                tokens = tokenStore,
                http = newRuntimeHttpClient(),
                makeTransport = { profile, token ->
                    val fx = when (profile.id) {
                        pGood.id -> fGood
                        pGood2.id -> fGood2
                        else -> fBad
                    }
                    fx.also { it.setTokenForSession(token) }
                },
            )
        }

        val runJob = launch(Dispatchers.Main) { library.run() }
        try {
            withContext(Dispatchers.Main) {
                library.save(pGood, "fixture")
                library.save(pGood2, "fixture")
                library.save(pBad, "wrong-token")
            }
            waitUntil {
                library.getListStatus(pGood.id) == ServerListStatus.Connected &&
                    library.getListStatus(pGood2.id) == ServerListStatus.Connected &&
                    library.getListStatus(pBad.id) == ServerListStatus.Unauthorized
            }
            val sections = library.getSections(ConversationGrouping.Project)
            // 两台服务器的同名项目 /repo 拆成独立分组，且 401 主机不影响其他两台列表。
            assertEquals(2, sections.size)
            assertEquals(setOf(pGood.id, pGood2.id), sections.map { (it.id as ConversationSection.Id.Project).profileId }.toSet())

            // 时间相同行排序稳定（按 profile 顺序再按 conversationId 降序）。
            val rows = library.getConversationRows(library.filter)
            assertEquals(listOf("a-2", "a-1", "b-1"), rows.map { it.id.conversationId })
            assertNotNull(library.getConnection(pGood.id))
        } finally {
            runJob.cancel()
        }
    }

    @Test
    fun reconnectToAnotherRuntimeForgetsOnlyTheOriginalProfilesPendingMessage() = runBlocking(Dispatchers.Main) {
        val name = "identity_${System.nanoTime()}"
        val profiles = listOf("a", "b").map { ServerProfile("wss://$it.example.com", it, false) }
        val fixtures = profiles.associate { it.id to FixtureRuntime(serverId = "original") }
        val library = ServerLibrary(
            prefs = context.getSharedPreferences(name, Context.MODE_PRIVATE),
            tokens = ServerTokenStore(context, prefsName = "${name}_tok", keyAlias = name),
            http = newRuntimeHttpClient(),
            makeTransport = { profile, _ -> fixtures.getValue(profile.id) },
        )
        profiles.forEach { library.save(it, "fixture") }
        val runner = launch { library.run() }
        try {
            waitUntil { profiles.all { library.getServerId(it.id) == "original" } }
            val route = ConversationRoute("original", profiles.first().id, "conv-1", "root", "local", "待重试", "local")
            val draft = ComposerState(initialText = "首条")
            val pending = PendingFirstSubmission(route, draft.captureSubmission(), draft)
            library.pendingFirstSubmissions["original"] = pending
            for (profile in profiles.asReversed()) {
                val fixture = fixtures.getValue(profile.id)
                fixture.serverId = profile.id
                fixture.close()
                waitUntil { library.getServerId(profile.id) == profile.id }
                assertEquals(if (profile == profiles.first()) null else pending, library.pendingFirstSubmissions["original"])
            }
        } finally {
            runner.cancelAndJoin()
        }
    }

    @Test
    fun manualAndNetworkWakeRespectProfileAndPoolLifetime() = runBlocking(Dispatchers.Main) {
        val name = "test_recovery_${System.nanoTime()}"
        val profiles = listOf("a", "b").map { ServerProfile("wss://$it.example.com", it, false) }
        val fixtures = profiles.associate { it.id to FixtureRuntime().apply { acceptConnections = false } }
        val library = ServerLibrary(
            prefs = context.getSharedPreferences(name, Context.MODE_PRIVATE),
            tokens = ServerTokenStore(context, prefsName = "${name}_tok", keyAlias = name),
            http = newRuntimeHttpClient(),
            makeTransport = { profile, _ -> fixtures.getValue(profile.id) },
        )
        profiles.forEach { library.save(it, "fixture") }
        val (a, b) = profiles
        val first = launch { library.run() }
        try {
            waitUntil { profiles.all { library.getStatus(it.id) == ConnectionStatus.Reconnecting } }
            val previous = fixtures.mapValues { it.value.openCount }
            fixtures.getValue(a.id).acceptConnections = true
            val connection = requireNotNull(library.getConnection(a.id))
            repeat(3) { connection.reconnect() }
            waitUntil { library.getStatus(a.id) == ConnectionStatus.Connected }
            assertEquals(previous.getValue(a.id) + 1, fixtures.getValue(a.id).openCount)
            assertEquals(previous.getValue(b.id), fixtures.getValue(b.id).openCount)
            fixtures.getValue(b.id).acceptConnections = true
            library.wakeReconnectingServers()
            waitUntil { library.getStatus(b.id) == ConnectionStatus.Connected }
            assertEquals(previous.getValue(a.id) + 1, fixtures.getValue(a.id).openCount)
        } finally {
            first.cancelAndJoin()
        }
        val stopped = fixtures.mapValues { it.value.openCount }
        library.wakeReconnectingServers()
        assertTrue(profiles.all { library.getConnection(it.id) == null })
        val restarted = launch { library.run() }
        try {
            waitUntil { profiles.all { library.getStatus(it.id) == ConnectionStatus.Connected } }
            profiles.forEach { assertEquals(stopped.getValue(it.id) + 1, fixtures.getValue(it.id).openCount) }
        } finally {
            restarted.cancelAndJoin()
        }
    }

    @Test
    fun terminalListsStayScopedAndRejectOldReplies() = runBlocking(Dispatchers.Main) {
        val prefsName = "test_terminal_list_${System.nanoTime()}"
        val profiles = listOf("a", "b").map { ServerProfile("wss://$it.example.com", it, false) }
        val fixtures = profiles.associate { it.id to FixtureRuntime(serverId = it.displayName) }
        val (a, b) = profiles
        val fixtureA = fixtures.getValue(a.id)
        val fixtureB = fixtures.getValue(b.id)
        val replyA = Channel<(TerminalListResult) -> Unit>(Channel.UNLIMITED)
        val replyB = Channel<(TerminalListResult) -> Unit>(Channel.UNLIMITED)
        fixtureA.terminalListReply = { replyA.send(it) }
        fixtureB.terminalListReply = { replyB.send(it) }
        val library = ServerLibrary(
            prefs = context.getSharedPreferences(prefsName, Context.MODE_PRIVATE),
            tokens = ServerTokenStore(context, prefsName = "${prefsName}_tok", keyAlias = prefsName),
            http = newRuntimeHttpClient(),
            makeTransport = { profile, _ -> fixtures.getValue(profile.id) },
        )
        profiles.forEach { library.save(it, "fixture") }
        val itemA = TerminalItem("same", "local", "/a", "2026-01-01T00:00:00Z", "main")
        val itemB = itemA.copy(directory = "/b")
        suspend fun nextReply(replies: Channel<(TerminalListResult) -> Unit>) = withTimeout(5_000) { replies.receive() }
        suspend fun expect(aItems: List<TerminalItem>?, bItems: List<TerminalItem>?) = waitUntil {
            library.getRunningTerminals(a.id, "main") == aItems && library.getRunningTerminals(b.id, "main") == bItems
        }
        val runJob = launch { library.run() }
        try {
            // 1. 初次回包前未知；空回包与抢先到达的整表各自生效。
            val initialA = nextReply(replyA)
            val initialB = nextReply(replyB)
            expect(null, null)
            initialA(TerminalListResult())
            expect(emptyList(), null)
            fixtureB.pushNotification(ServerNotification.TerminalListChanged(TerminalListResult(listOf(itemB))))
            expect(emptyList(), listOf(itemB))
            initialB(TerminalListResult())
            fixtureA.pushNotification(ServerNotification.TerminalListChanged(TerminalListResult(
                listOf(itemA, itemA.copy(terminalID = "other", conversationID = "other"), itemA.copy(terminalID = "unassigned", conversationID = null)),
            )))
            expect(listOf(itemA), listOf(itemB))
            for ((fixture, count) in listOf(fixtureA to 1, fixtureB to 1)) {
                assertEquals(count, fixture.calls.count { it.method == "terminal/subscribe" })
            }
            // 2. 名单关闭只重订 A；旧请求回包不能改写新名单。
            fixtureA.pushNotification(ServerNotification.TerminalListClosed(TerminalsClosedParams("closed")))
            val oldA = nextReply(replyA)
            expect(null, listOf(itemB))
            fixtureA.close()
            val reconnectedA = nextReply(replyA)
            expect(null, listOf(itemB))
            oldA(TerminalListResult(listOf(itemA)))
            reconnectedA(TerminalListResult(listOf(itemA.copy(directory = "/new-a"))))
            expect(listOf(itemA.copy(directory = "/new-a")), listOf(itemB))
            fixtureA.pushNotification(ServerNotification.TerminalListChanged(TerminalListResult()))
            expect(emptyList(), listOf(itemB))
            for ((fixture, count) in listOf(fixtureA to 3, fixtureB to 1)) {
                assertEquals(count, fixture.calls.count { it.method == "terminal/subscribe" })
            }
        } finally {
            runJob.cancelAndJoin()
        }
        for (fixture in listOf(fixtureA, fixtureB)) {
            assertEquals(1, fixture.calls.count { it.method == "terminal/unsubscribe" })
        }
    }
}
