package cat.vaala.openvaala

import android.content.Context
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithText
import androidx.test.ext.junit.runners.AndroidJUnit4
import cat.vaala.openvaala.client.ServerProfile
import cat.vaala.openvaala.client.newRuntimeHttpClient
import cat.vaala.openvaala.protocol.Address
import cat.vaala.openvaala.protocol.Content
import cat.vaala.openvaala.protocol.IdentityKind
import cat.vaala.openvaala.protocol.Item
import cat.vaala.openvaala.protocol.LoggedItem
import cat.vaala.openvaala.protocol.Message
import cat.vaala.openvaala.protocol.SessionState
import cat.vaala.openvaala.protocol.TextContent
import cat.vaala.openvaala.protocol.Turn
import cat.vaala.openvaala.protocol.TurnStatus
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

@RunWith(AndroidJUnit4::class)
class ProcessRestoreTest {
    @get:Rule
    val composeRule = createAndroidComposeRule<TestHostActivity>()

    @Test
    fun restoresConversationAndReconcilesCompletedTailWithoutDuplicates() {
        val ctx = composeRule.activity
        val seed = System.nanoTime()
        val prefsName = "restore_lib_$seed"
        val tokPrefsName = "restore_tok_$seed"
        val keyAlias = "restore.key.$seed"
        val prefs = ctx.getSharedPreferences(prefsName, Context.MODE_PRIVATE)
        val tokens = ServerTokenStore(ctx, prefsName = tokPrefsName, keyAlias = keyAlias)

        val fixture1 = FixtureRuntime(serverId = "restore-server")
        fixture1.turns["turn-1"] = Turn(
            id = "turn-1",
            conversationID = "conv-1",
            sessionID = "root",
            status = TurnStatus.Running,
        )
        fixture1.sessions[0] = fixture1.sessions[0].copy(
            state = SessionState.Running,
            activeTurnID = "turn-1",
            lastTurnID = "turn-1",
            lastTurnStatus = TurnStatus.Running,
        )

        val profile = ServerProfile("wss://restore.example.com", "恢复测试机", false)
        val route = ConversationRoute(
            serverId = "restore-server",
            profileId = profile.id,
            conversationId = "conv-1",
            sessionId = "root",
            executorId = "local",
            title = "发布前检查",
            workspaceExecutorId = "local",
            workspaceDirectory = "/workspace/demo",
            agentName = "default",
        )

        var activeLibrary by mutableStateOf<ServerLibrary?>(
            ServerLibrary(
                prefs = prefs,
                tokens = tokens,
                http = newRuntimeHttpClient(),
                makeTransport = { _, token -> fixture1.also { it.setTokenForSession(token) } },
            ).also {
                it.save(profile, "fixture")
                it.lastRoute = route
            },
        )
        var generation by mutableIntStateOf(1)

        composeRule.setContent {
            val lib = activeLibrary
            if (lib != null) {
                LaunchedEffect(lib, generation) { lib.run() }
                OpenVaalaTheme {
                    AppShell(library = lib)
                }
            }
        }

        // 1. 首次打开对话，确认加载到历史并且当前处于运行态。
        composeRule.waitUntil(8_000L) {
            composeRule.onAllNodesWithText("发布报告").fetchSemanticsNodes().isNotEmpty()
        }

        // 2. 模拟进程被杀：销毁界面与旧 ServerLibrary；期间远端完成了末段回复并把 Turn 置为 Completed。
        composeRule.runOnUiThread {
            activeLibrary = null
        }
        composeRule.waitForIdle()

        val tailText = "进程被杀期间在服务端完成的最终末段回复"
        val fixture2 = FixtureRuntime(serverId = "restore-server")
        fixture2.initialItems.add(
            LoggedItem(
                ordinal = 16uL,
                item = Item.Message(
                    metadata = Item.Metadata(id = "completed-tail-16", turnID = "turn-1", modelCallID = "mc-tail", updatedAt = System.currentTimeMillis()),
                    payload = Message(
                        from = Address(kind = IdentityKind.Agent, id = "root"),
                        content = listOf(Content.Text(TextContent(text = tailText))),
                    ),
                ),
            ),
        )
        fixture2.turns["turn-1"] = Turn(
            id = "turn-1",
            conversationID = "conv-1",
            sessionID = "root",
            status = TurnStatus.Completed,
        )
        fixture2.sessions[0] = fixture2.sessions[0].copy(
            state = SessionState.Idle,
            activeTurnID = null,
            lastTurnID = "turn-1",
            lastTurnStatus = TurnStatus.Completed,
        )

        // 3. 用同一份 prefs 重建 ServerLibrary 并重新挂载 AppShell。
        composeRule.runOnUiThread {
            generation += 1
            activeLibrary = ServerLibrary(
                prefs = ctx.getSharedPreferences(prefsName, Context.MODE_PRIVATE),
                tokens = ServerTokenStore(ctx, prefsName = tokPrefsName, keyAlias = keyAlias),
                http = newRuntimeHttpClient(),
                makeTransport = { _, token -> fixture2.also { it.setTokenForSession(token) } },
            )
        }

        // 断言自动恢复到同一对话、补齐末段回复且仅出现一次、不再显示运行中。
        composeRule.waitUntil(8_000L) {
            composeRule.onAllNodesWithText(tailText).fetchSemanticsNodes().isNotEmpty()
        }
        assertEquals(1, composeRule.onAllNodesWithText(tailText).fetchSemanticsNodes().size)
        composeRule.onNodeWithText(tailText).assertIsDisplayed()
        assertTrue(
            "恢复完成后不应再显示运行中",
            composeRule.onAllNodesWithTag("turn-footer-running").fetchSemanticsNodes().isEmpty(),
        )
    }
}
