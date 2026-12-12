package cat.vaala.openvaala

import android.content.Context
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertIsNotEnabled
import androidx.compose.ui.test.assertIsSelected
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.isSelected
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.junit4.v2.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.compose.ui.test.performTextReplacement
import androidx.test.ext.junit.runners.AndroidJUnit4
import cat.vaala.openvaala.client.ServerProfile
import cat.vaala.openvaala.client.newRuntimeHttpClient
import cat.vaala.openvaala.protocol.AgentType
import cat.vaala.openvaala.protocol.ExternalOptionChoice
import cat.vaala.openvaala.protocol.ExternalOptionGroup
import cat.vaala.openvaala.protocol.ExternalOptions
import cat.vaala.openvaala.protocol.ExternalSession
import cat.vaala.openvaala.protocol.RuntimeJson
import cat.vaala.openvaala.protocol.SessionParams
import cat.vaala.openvaala.protocol.SetExecutorSettingsParams
import cat.vaala.openvaala.protocol.SetSessionModelParams
import cat.vaala.openvaala.protocol.SetSessionOptionParams
import cat.vaala.openvaala.protocol.SkillInfo
import kotlinx.serialization.KSerializer
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

@RunWith(AndroidJUnit4::class)
class ConversationSheetsTest {
    @get:Rule
    val composeRule = createAndroidComposeRule<TestHostActivity>()

    @Test
    fun choosingReasoningSavesModelAndKeepsSheetOpen() {
        val fixture = FixtureRuntime()
        openConversation(fixture)
        composeRule.onNodeWithTag("composer-model").performClick()
        waitForText("推理强度")
        composeRule.onNodeWithText("high").performScrollTo().performClick()

        val request = waitForCall(fixture, "session/setModel", SetSessionModelParams.serializer())
        assertEquals("root", request.sessionID)
        assertEquals("small", request.model.ref.modelID)
        assertEquals("high", request.model.reasoningEffort)
        waitForSelected("high")
        composeRule.onNodeWithTag("model-sheet").assertIsDisplayed()
        composeRule.screenshotBothModes("model-sheet")
    }

    @Test
    fun acpOptionRefreshesInPlaceFromSessionNotification() {
        val fixture = FixtureRuntime(sessionExternalOptions = mutableMapOf("root" to ExternalOptions(
            model = ExternalOptionGroup("model", "model", "模型", "small", listOf(
                ExternalOptionChoice("small", "Studio Small"), ExternalOptionChoice("pro", "Studio Pro"),
            )),
            thought = ExternalOptionGroup("thought", "effort", "推理强度", "balanced", listOf(
                ExternalOptionChoice("balanced", "平衡"), ExternalOptionChoice("deep", "深入"),
            )),
            mode = ExternalOptionGroup("mode", "workflow", "工作模式", "plan", listOf(
                ExternalOptionChoice("plan", "Plan"), ExternalOptionChoice("code", "Code"),
            )),
        )))
        val root = fixture.sessions.first()
        fixture.sessions[0] = root.copy(session = root.session.copy(agentName = "studio", external = ExternalSession(AgentType.Acp)))
        openConversation(fixture)
        composeRule.onNodeWithTag("composer-model").performClick()
        waitForTag("model-sheet-acp")
        composeRule.onNodeWithText("Code").performScrollTo().performClick()

        val request = waitForCall(fixture, "session/setOption", SetSessionOptionParams.serializer())
        assertEquals("workflow", request.id)
        assertEquals("code", request.value)
        waitForSelected("Code")
        composeRule.screenshotBothModes("model-sheet-acp")
    }

    @Test
    fun changingDirectoryPersistsConfirmedPath() {
        val fixture = FixtureRuntime(skills = listOf(SkillInfo("release-check", "核对发布前的验收结果", "/skills/release/SKILL.md", "local")))
        openConversation(fixture)
        composeRule.onNodeWithTag("conversation-title-button").performClick()
        waitForTag("conversation-settings-button")
        composeRule.onNodeWithTag("conversation-settings-button").performClick()
        waitForTag("settings-directory")
        composeRule.onNodeWithTag("settings-directory").performClick()
        waitForTag("work-location-path-input")
        waitForText("android")
        composeRule.onNodeWithTag("work-location-path-input").performTextReplacement("/workspace/demo/android")
        dismissKeyboardIfShown()
        composeRule.onNodeWithText("选用").performClick()

        val request = waitForCall(fixture, "conversation/setExecutorSettings", SetExecutorSettingsParams.serializer())
        assertEquals("conv-1", request.conversationID)
        assertEquals("/workspace/demo/android", request.executorSettings.workspaceDirectories?.get("local"))
        waitForText("/workspace/demo/android")
        composeRule.onNodeWithText("/workspace/demo/android").assertIsDisplayed()
        composeRule.screenshotBothModes("conversation-settings")
    }

    @Test
    fun childNavigationHasReadOnlyBarAndDisablesCompression() {
        val fixture = FixtureRuntime()
        val worker = fixture.sessions.last()
        fixture.sessions.add(worker.copy(session = worker.session.copy(
            id = "worker-detail", taskName = "复核输出差异", parentSessionID = "worker-1",
        )))
        fixture.sessions.add(worker.copy(session = worker.session.copy(
            id = "worker-background", taskName = "整理后台报告", background = true,
            agentName = "studio", external = ExternalSession(AgentType.Acp),
        )))
        openConversation(fixture)
        composeRule.onNodeWithTag("composer-context").performClick()
        waitForText("缓存读取")
        composeRule.screenshotBothModes("context-sheet")
        composeRule.onNodeWithText("完成").performClick()

        composeRule.onNodeWithTag("workspace-button").performClick()
        waitForTag("workspace-sheet")
        composeRule.onNodeWithTag("sub-session-worker-background").assertDoesNotExist()
        composeRule.onNodeWithText("展开后台会话").performClick()
        composeRule.onNodeWithTag("sub-session-worker-background").assertIsDisplayed()
        composeRule.screenshotBothModes("workspace-sheet")
        composeRule.onNodeWithContentDescription("重新加载 整理后台报告").performClick()
        assertEquals("worker-background", waitForCall(fixture, "session/reload", SessionParams.serializer()).sessionID)
        composeRule.onNodeWithContentDescription("拆出 整理后台报告").performClick()
        composeRule.onNodeWithText("拆出", useUnmergedTree = true).performClick()
        assertEquals("worker-background", waitForCall(fixture, "session/detach", SessionParams.serializer()).sessionID)
        composeRule.waitUntil(5_000L) {
            composeRule.onAllNodesWithTag("sub-session-worker-background").fetchSemanticsNodes().isEmpty()
        }
        composeRule.onNodeWithTag("sub-session-worker-1").performClick()
        waitForTag("sub-session-readonly-bar")
        composeRule.onNodeWithTag("subsession-back-button").assertIsDisplayed()
        composeRule.onNodeWithTag("composer-input").assertDoesNotExist()
        composeRule.onNodeWithTag("composer-send").assertDoesNotExist()
        composeRule.screenshotBothModes("workspace-child-readonly")

        composeRule.onNodeWithTag("composer-context").performClick()
        waitForTag("compact-context")
        composeRule.onNodeWithTag("compact-context").performScrollTo().assertIsNotEnabled()
        assertFalse(fixture.calls.any { it.method == "conversation/compact" })
    }

    private fun openConversation(fixture: FixtureRuntime) {
        val context = composeRule.activity
        val seed = System.nanoTime()
        val library = ServerLibrary(
            prefs = context.getSharedPreferences("sheets_lib_$seed", Context.MODE_PRIVATE),
            tokens = ServerTokenStore(context, prefsName = "sheets_tok_$seed", keyAlias = "sheets.key.$seed"),
            http = newRuntimeHttpClient(),
            makeTransport = { _, token -> fixture.also { it.setTokenForSession(token) } },
        )
        val profile = ServerProfile("wss://west.example.com", "研发主机", false)
        composeRule.runOnUiThread {
            library.save(profile, "fixture")
            library.lastRoute = ConversationRoute(
                serverId = fixture.serverId,
                profileId = profile.id,
                conversationId = "conv-1",
                sessionId = "root",
                executorId = "local",
                title = "发布前检查",
                workspaceExecutorId = "local",
                workspaceDirectory = "/workspace/demo",
                agentName = "default",
                projectName = "演示项目",
            )
        }
        composeRule.setContent {
            LaunchedEffect(library) { library.run() }
            OpenVaalaTheme { AppShell(library = library) }
        }
        waitForText("发布报告")
    }

    private fun <T> waitForCall(fixture: FixtureRuntime, method: String, serializer: KSerializer<T>): T {
        composeRule.waitUntil(5_000L) { fixture.calls.any { it.method == method } }
        composeRule.waitForIdle()
        return RuntimeJson.decodeFromJsonElement(serializer, requireNotNull(fixture.calls.last { it.method == method }.params))
    }

    private fun waitForSelected(text: String) {
        val selection = hasText(text) and isSelected()
        composeRule.waitUntil(5_000L) { composeRule.onAllNodes(selection).fetchSemanticsNodes().isNotEmpty() }
        composeRule.onNode(selection).assertIsSelected()
    }

    private fun waitForTag(tag: String) {
        composeRule.waitUntil(5_000L) { composeRule.onAllNodesWithTag(tag).fetchSemanticsNodes().isNotEmpty() }
    }

    private fun waitForText(text: String) {
        composeRule.waitUntil(8_000L) { composeRule.onAllNodesWithText(text).fetchSemanticsNodes().isNotEmpty() }
    }
}
