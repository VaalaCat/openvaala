package cat.vaala.openvaala

import android.content.Context
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertIsNotEnabled
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.isEnabled
import androidx.compose.ui.test.junit4.v2.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTextInput
import androidx.core.view.WindowCompat
import androidx.core.view.WindowInsetsCompat
import androidx.test.ext.junit.runners.AndroidJUnit4
import cat.vaala.openvaala.client.ServerProfile
import cat.vaala.openvaala.client.newRuntimeHttpClient
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

@RunWith(AndroidJUnit4::class)
class NewConversationTest {
    @get:Rule
    val composeRule = createAndroidComposeRule<TestHostActivity>()

    private fun createLibrary(fixture: FixtureRuntime, multipleServers: Boolean = false): ServerLibrary {
        val ctx = composeRule.activity
        val seed = System.nanoTime()
        val p1 = ServerProfile("wss://west.example.com", "研发主机", false)
        val p2 = ServerProfile("wss://east.example.com", "测试主机", false)
        val secondaryFixture = FixtureRuntime(serverId = "east-server")
        val library = ServerLibrary(
            prefs = ctx.getSharedPreferences("new_lib_$seed", Context.MODE_PRIVATE),
            tokens = ServerTokenStore(ctx, prefsName = "new_tok_$seed", keyAlias = "new.key.$seed"),
            http = newRuntimeHttpClient(),
            makeTransport = { profile, token ->
                val target = if (profile.id == p1.id) fixture else secondaryFixture
                target.also { it.setTokenForSession(token) }
            },
        )
        composeRule.runOnUiThread {
            library.save(p1, "fixture")
            if (multipleServers) {
                library.save(p2, "fixture")
                library.select(p1.id)
            }
        }
        return library
    }

    @Test
    fun nativeCreateAndKeyboardAndWorkLocationScreenshots() {
        val fixture = FixtureRuntime(serverId = "new-server")
        val library = createLibrary(fixture, multipleServers = true)
        var createdRoute: ConversationRoute? = null

        composeRule.setContent {
            LaunchedEffect(library) { library.run() }
            OpenVaalaTheme {
                NewConversationCanvas(
                    library = library,
                    onCreated = { createdRoute = it },
                )
            }
        }

        // 等待环境加载完毕并截 new-canvas。
        composeRule.waitUntil(8_000L) {
            composeRule.onAllNodes(hasTestTag("new-pill-directory") and isEnabled()).fetchSemanticsNodes().isNotEmpty()
        }
        composeRule.screenshotBothModes("new-canvas")

        // 打开工作目录选择半屏并截 work-location-sheet，再选用下级目录 android。
        composeRule.onNodeWithTag("new-pill-directory").performClick()
        composeRule.waitUntil(5_000L) {
            composeRule.onAllNodesWithTag("work-location-current").fetchSemanticsNodes().isNotEmpty()
        }
        composeRule.screenshotBothModes("work-location-sheet")
        composeRule.onNodeWithText("android").performClick()
        composeRule.waitUntil(5_000L) {
            composeRule.onAllNodesWithText("/workspace/demo/android").fetchSemanticsNodes().isNotEmpty()
        }
        composeRule.onNodeWithText("选用").performClick()

        // 切执行环境与输入首条消息（键盘弹起、品牌区收起），截 new-canvas-keyboard。
        composeRule.onNodeWithTag("composer-input").performClick()
        composeRule.onNodeWithTag("composer-input").performTextInput("请执行首条新对话验收")
        composeRule.waitUntil(5_000L) {
            composeRule.onAllNodesWithTag("new-canvas-compact-env").fetchSemanticsNodes().isNotEmpty()
        }
        composeRule.screenshotBothModes("new-canvas-keyboard")

        // 发送首条，断言 conversation/create 参数和首条会话归属。
        composeRule.onNodeWithTag("composer-send").performClick()
        composeRule.waitUntil(5_000L) { createdRoute != null }

        val createCall = fixture.calls.firstOrNull { it.method == "conversation/create" }
        assertNotNull(createCall)
        assertEquals("default", createCall!!.params?.jsonObject?.get("agent_name")?.jsonPrimitive?.content)
        val execSettings = createCall.params?.jsonObject?.get("executor_settings")?.jsonObject
        assertEquals("local", execSettings?.get("default_executor_id")?.jsonPrimitive?.content)
        assertEquals("/workspace/demo/android", execSettings?.get("workspace_directories")?.jsonObject?.get("local")?.jsonPrimitive?.content)

        val submitCall = fixture.calls.firstOrNull { it.method == "conversation/submitInput" }
        assertNotNull(submitCall)
        assertEquals("created-conv", submitCall!!.params?.jsonObject?.get("conversation_id")?.jsonPrimitive?.content)
        assertEquals("created-conv", createdRoute!!.conversationId)
    }

    @Test
    fun acpOptionsFailureBlocksCreateAndImportExternalSessionWorks() {
        val fixture = FixtureRuntime(serverId = "acp-server", failExternalOptions = true)
        val library = createLibrary(fixture)
        var createdRoute: ConversationRoute? = null

        composeRule.setContent {
            LaunchedEffect(library) { library.run() }
            OpenVaalaTheme {
                NewConversationCanvas(
                    library = library,
                    onCreated = { createdRoute = it },
                )
            }
        }

        composeRule.waitUntil(8_000L) {
            composeRule.onAllNodesWithTag("new-pill-agent").fetchSemanticsNodes().isNotEmpty()
        }

        // 切到外部 ACP Agent "studio"，此时 agent/getOptions 失败，必须明确报错且禁止创建发送。
        composeRule.onNodeWithTag("new-pill-agent").performClick()
        composeRule.onNodeWithTag("agent-option-studio").performClick()
        composeRule.waitUntil(5_000L) {
            composeRule.onAllNodesWithTag("external-options-error").fetchSemanticsNodes().isNotEmpty()
        }
        composeRule.onNodeWithTag("composer-input").performTextInput("尝试绕过失败选项")
        composeRule.onNodeWithTag("composer-send").assertIsNotEnabled()
        val window = composeRule.activity.window
        composeRule.runOnIdle {
            WindowCompat.getInsetsController(window, window.decorView).hide(WindowInsetsCompat.Type.ime())
        }

        assertEquals(0, fixture.calls.count { it.method == "conversation/create" })

        // 打开「导入外部会话」，预览第一条后截 import-external-session，点「导入」触发 session/import。
        composeRule.waitUntil(5_000L) {
            composeRule.onAllNodesWithTag("new-import-external-session").fetchSemanticsNodes().isNotEmpty()
        }
        composeRule.onNodeWithTag("new-import-external-session").performClick()
        composeRule.waitUntil(5_000L) {
            composeRule.onAllNodesWithTag("external-session-row-ext-1").fetchSemanticsNodes().isNotEmpty()
        }
        composeRule.onNodeWithTag("external-session-row-ext-1").performClick()
        composeRule.waitUntil(5_000L) {
            composeRule.onAllNodesWithText("复核本次发布构建的验收结果。").fetchSemanticsNodes().isNotEmpty()
        }
        composeRule.screenshotBothModes("import-external-session")

        composeRule.onNodeWithText("导入").performClick()
        composeRule.waitUntil(5_000L) { createdRoute != null }
        assertEquals("imported-conv", createdRoute!!.conversationId)
    }

    @Test
    fun createSuccessThenSubmitFailureRetriesWithoutSecondCreate() {
        val fixture = FixtureRuntime(serverId = "retry-server", failFirstSubmit = true)
        val library = createLibrary(fixture)
        var createdRoute: ConversationRoute? = null

        composeRule.setContent {
            LaunchedEffect(library) { library.run() }
            OpenVaalaTheme {
                NewConversationCanvas(
                    library = library,
                    onCreated = { createdRoute = it },
                )
            }
        }

        composeRule.waitUntil(8_000L) {
            composeRule.onAllNodesWithTag("new-pill-agent").fetchSemanticsNodes().isNotEmpty()
        }

        composeRule.onNodeWithTag("composer-input").performTextInput("需要可靠重试的首条消息")
        dismissKeyboardIfShown()
        composeRule.onNodeWithTag("composer-send").performClick()

        // 首次 submitInput 失败后出现「重试原消息」面板。
        composeRule.waitUntil(5_000L) {
            composeRule.onAllNodesWithTag("retry-original-message").fetchSemanticsNodes().isNotEmpty()
        }
        assertEquals(1, fixture.calls.count { it.method == "conversation/create" })

        // 点击「重试原消息」，不发第二次 conversation/create，且以同一个 input_id 提交成功。
        composeRule.onNodeWithTag("retry-original-message").performClick()
        composeRule.waitUntil(5_000L) { createdRoute != null }

        assertEquals(1, fixture.calls.count { it.method == "conversation/create" })
        val submits = fixture.calls.filter { it.method == "conversation/submitInput" }
        assertEquals(2, submits.size)
        assertEquals(
            submits[0].params?.jsonObject?.get("input_id")?.jsonPrimitive?.content,
            submits[1].params?.jsonObject?.get("input_id")?.jsonPrimitive?.content,
        )
    }
}
