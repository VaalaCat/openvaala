package cat.vaala.openvaala

import android.content.Context
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTextInput
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import androidx.test.uiautomator.UiDevice
import cat.vaala.openvaala.client.ServerProfile
import cat.vaala.openvaala.client.newRuntimeHttpClient
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

@RunWith(AndroidJUnit4::class)
class ConfigurationChangeTest {
    @get:Rule
    val composeRule = createAndroidComposeRule<TestHostActivity>()

    @Test
    fun rotationAndDarkModePreserveDraftSheetAndSingleSubscription() {
        val device = UiDevice.getInstance(InstrumentationRegistry.getInstrumentation())
        val seed = System.nanoTime()
        val fixture = FixtureRuntime(serverId = "cfg-server-$seed")
        val ctx = composeRule.activity
        val library = ServerLibrary(
            prefs = ctx.getSharedPreferences("cfg_lib_$seed", Context.MODE_PRIVATE),
            tokens = ServerTokenStore(ctx, prefsName = "cfg_tok_$seed", keyAlias = "cfg.key.$seed"),
            http = newRuntimeHttpClient(),
            makeTransport = { _, token -> fixture.also { it.setTokenForSession(token) } },
        )
        val profile = ServerProfile("wss://cfg.example.com", "配置测试机", false)
        val route = ConversationRoute(
            serverId = fixture.serverId,
            profileId = profile.id,
            conversationId = "conv-1",
            sessionId = "root",
            executorId = "local",
            title = "发布前检查",
            workspaceExecutorId = "local",
            workspaceDirectory = "/workspace/demo",
            agentName = "default",
        )
        composeRule.runOnUiThread {
            library.save(profile, "fixture")
            library.lastRoute = route
        }

        try {
            composeRule.setContent {
                LaunchedEffect(library) { library.run() }
                OpenVaalaTheme {
                    AppShell(library = library)
                }
            }

            composeRule.waitUntil(8_000L) {
                composeRule.onAllNodesWithText("发布报告").fetchSemanticsNodes().isNotEmpty()
            }

            // 1. 输入草稿并打开对话信息半屏。
            val draftText = "旋转深色不丢失草稿"
            val draftInput = composeRule.onNode(hasTestTag("composer-input") and hasText(draftText))
            composeRule.onNodeWithTag("composer-input").performTextInput(draftText)
            dismissKeyboardIfShown()
            draftInput.assertIsDisplayed()
            composeRule.onNodeWithTag("conversation-title-button").performClick()
            composeRule.waitUntil(5_000L) {
                composeRule.onAllNodesWithTag("conversation-info-sheet").fetchSemanticsNodes().isNotEmpty()
            }
            assertEquals(1, fixture.calls.count { it.method == "session/subscribe" })

            // 2. 旋转到横屏并切换深色模式。
            device.setOrientationLeft()
            device.waitForIdle()
            Thread.sleep(600)
            composeRule.waitForIdle()

            device.executeShellCommand("cmd uimode night yes")
            device.waitForIdle()
            Thread.sleep(600)
            composeRule.waitForIdle()

            // 3. 核对半屏仍然可见且没有再次订阅。
            composeRule.onNodeWithTag("conversation-info-sheet").assertIsDisplayed()
            assertEquals(1, fixture.calls.count { it.method == "session/subscribe" })

            // 4. 关闭半屏，核对草稿可见且没有再次订阅。
            composeRule.onNodeWithText("完成").performClick()
            composeRule.waitUntil(5_000L) {
                composeRule.onAllNodesWithTag("conversation-info-sheet").fetchSemanticsNodes().isEmpty()
            }
            draftInput.assertIsDisplayed()
            assertEquals(1, fixture.calls.count { it.method == "session/subscribe" })

            // 5. 由抽屉打开设置再返回，原草稿和订阅继续使用。
            composeRule.onNodeWithTag("open-drawer-button").performClick()
            composeRule.onNodeWithTag("drawer-settings").performClick()
            composeRule.onNodeWithText("本机偏好").assertIsDisplayed()
            composeRule.onNodeWithContentDescription("返回").performClick()
            draftInput.assertIsDisplayed()
            assertEquals(1, fixture.calls.count { it.method == "session/subscribe" })
        } finally {
            device.executeShellCommand("cmd uimode night no")
            device.setOrientationNatural()
            device.unfreezeRotation()
            device.waitForIdle()
            Thread.sleep(400)
        }
    }
}
