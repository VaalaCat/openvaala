package cat.vaala.openvaala

import android.content.Context
import android.util.Base64
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.material3.Text
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.hasAnyAncestor
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.AndroidComposeTestRule
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performSemanticsAction
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import androidx.test.uiautomator.UiDevice
import cat.vaala.openvaala.client.AttachmentFile
import cat.vaala.openvaala.client.ServerProfile
import cat.vaala.openvaala.client.TurnView
import cat.vaala.openvaala.client.newRuntimeHttpClient
import cat.vaala.openvaala.protocol.TurnStatus
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

@RunWith(AndroidJUnit4::class)
class LargeFontScreenshotTest {
    @get:Rule
    val composeRule = createAndroidComposeRule<TestHostActivity>()

    // 检查抽屉长标题的截断并截取深浅色整屏图。
    @Test
    fun drawerTitleStaysOnOneLine() = composeRule.withLargeFontDisplay {
        // 1. 用超长对话标题打开真实抽屉。
        val title = "发布前检查：核对所有客户端的构建、安装、配置和端到端回归结果，再确认发布清单与回滚步骤"
        val fixture = FixtureRuntime().apply {
            val entry = conversations.first()
            conversations[0] = entry.copy(conversation = entry.conversation.copy(title = title))
        }
        val context = composeRule.activity
        val seed = System.nanoTime()
        val library = ServerLibrary(
            prefs = context.getSharedPreferences("large_font_lib_$seed", Context.MODE_PRIVATE),
            tokens = ServerTokenStore(context, prefsName = "large_font_tok_$seed", keyAlias = "large_font.key.$seed"),
            http = newRuntimeHttpClient(),
            makeTransport = { _, token -> fixture.also { it.setTokenForSession(token) } },
        )
        composeRule.runOnUiThread {
            library.save(ServerProfile("wss://west.example.com", "研发主机", false), "fixture")
        }
        composeRule.setContent {
            LaunchedEffect(library) { library.run() }
            OpenVaalaTheme { AppShell(library = library, initialDrawerOpen = true) }
        }

        // 2. 读取标题自身的文本布局并截取抽屉。
        val drawerTitle = hasText(title) and hasAnyAncestor(hasTestTag("drawer-conversation-conv-1"))
        composeRule.waitUntil(8_000L) {
            composeRule.onAllNodes(drawerTitle, useUnmergedTree = true).fetchSemanticsNodes().isNotEmpty()
        }
        val layouts = mutableListOf<TextLayoutResult>()
        composeRule.onNode(drawerTitle, useUnmergedTree = true)
            .assertIsDisplayed()
            .performSemanticsAction(SemanticsActions.GetTextLayoutResult) { assertTrue(it(layouts)) }
        val titleLayout = layouts.single()
        assertEquals(1, titleLayout.lineCount)
        assertTrue("长标题未使用省略号截断", titleLayout.isLineEllipsized(0))
        composeRule.screenshotBothModes("large-font-drawer")
    }

    // 检查运行中输入卡的底行按钮并截取含轮末用量的深浅色整屏图。
    @Test
    fun runningComposerButtonsShareCenterLine() = composeRule.withLargeFontDisplay {
        // 1. 显示上一轮的用量和正在运行时带两张图片的输入卡。
        val imageBytes = Base64.decode(FixtureRuntime.SAMPLE_IMAGE_DATA_URL.substringAfter(','), Base64.DEFAULT)
        val imageNames = listOf("浅色截图.png", "深色截图.png")
        val composer = ComposerState("请对照两张截图核对布局").apply {
            isRunning = true
            imageNames.forEach { addAttachment(AttachmentFile(it, "image/png", imageBytes)) }
        }
        composeRule.setContent {
            OpenVaalaTheme {
                val colors = LocalAppColors.current
                Column(
                    modifier = Modifier.fillMaxSize().background(colors.canvas).statusBarsPadding(),
                    verticalArrangement = Arrangement.Bottom,
                ) {
                    Text("已完成首轮检查，可以继续核对两种主题。", Modifier.padding(horizontal = 16.dp), color = colors.ink)
                    TurnFooterRow(
                        turn = TurnView(status = TurnStatus.Completed, inputTokens = 12_300L, outputTokens = 4_500L),
                        durationMs = 125_000L,
                        replyText = "已完成首轮检查，可以继续核对两种主题。",
                        onCopy = {},
                        modifier = Modifier.padding(horizontal = 16.dp),
                    )
                    Composer(
                        state = composer,
                        onSend = {},
                        onStop = {},
                        modelLabel = "模型",
                        modelDetail = "高",
                        onModel = {},
                        onContext = {},
                    )
                }
            }
        }

        // 2. 确认图片和用量可见，比较所有底行按钮的中心高度并截图。
        imageNames.forEach { composeRule.onNodeWithContentDescription(it).assertIsDisplayed() }
        composeRule.onNodeWithText("↑12.3K ↓4.5K").assertIsDisplayed()
        val buttonTags = listOf("composer-add", "composer-model", "composer-context", "composer-stop", "composer-send")
        val centersPx = buttonTags.associateWith { tag ->
            composeRule.onNodeWithTag(tag).assertIsDisplayed().fetchSemanticsNode().boundsInRoot.center.y
        }
        val displayDensity = composeRule.activity.resources.displayMetrics.density
        val centerSpreadDp = (centersPx.values.max() - centersPx.values.min()) / displayDensity
        assertTrue("底行按钮中心高度相差 $centerSpreadDp：$centersPx", centerSpreadDp <= 1f)
        composeRule.screenshotBothModes("large-font-composer")
    }
}

// 设置窄屏大字号，执行截图用例，再恢复设备原设置。
internal fun AndroidComposeTestRule<*, TestHostActivity>.withLargeFontDisplay(test: () -> Unit) {
    // 1. 保存已有覆盖值并应用截图配置。
    val device = UiDevice.getInstance(InstrumentationRegistry.getInstrumentation())
    val previousSize = device.executeShellCommand("wm size").lineSequence()
        .firstOrNull { it.startsWith("Override size: ") }?.substringAfter(": ")?.trim()
    val previousDensity = device.executeShellCommand("wm density").lineSequence()
        .firstOrNull { it.startsWith("Override density: ") }?.substringAfter(": ")?.trim()
    val previousFontScale = device.executeShellCommand("settings get system font_scale").trim()
    try {
        device.executeShellCommand("wm size 1080x2400")
        device.executeShellCommand("wm density 480")
        device.executeShellCommand("settings put system font_scale 1.3")
        waitUntil(10_000L) {
            val config = activity.resources.configuration
            config.fontScale == 1.3f && config.densityDpi == 480 && config.screenWidthDp == 360
        }

        // 2. 在 Activity 收到新配置后渲染并截图。
        test()
    } finally {
        // 3. 按进入测试前的值恢复，包括原先没有覆盖值的情况。
        if (previousFontScale == "null") {
            device.executeShellCommand("settings delete system font_scale")
        } else {
            device.executeShellCommand("settings put system font_scale $previousFontScale")
        }
        device.executeShellCommand("wm density ${previousDensity ?: "reset"}")
        device.executeShellCommand("wm size ${previousSize ?: "reset"}")
        device.waitForIdle()
    }
}
