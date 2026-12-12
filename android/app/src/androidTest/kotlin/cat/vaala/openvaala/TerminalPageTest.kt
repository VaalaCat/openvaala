package cat.vaala.openvaala

import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.platform.ClipboardManager
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performTouchInput
import androidx.compose.ui.test.click
import androidx.core.view.ViewCompat
import androidx.core.view.WindowInsetsCompat
import cat.vaala.openvaala.client.RuntimeConnection
import cat.vaala.openvaala.client.TerminalSession
import cat.vaala.openvaala.protocol.RuntimeJson
import cat.vaala.openvaala.protocol.ServerNotification
import cat.vaala.openvaala.protocol.TerminalExitedParams
import cat.vaala.openvaala.protocol.TerminalInputParams
import cat.vaala.openvaala.protocol.TerminalOpenParams
import cat.vaala.openvaala.protocol.TerminalOutputParams
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.cancel
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import org.connectbot.terminal.SelectionController
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test

class TerminalPageTest {
    @get:Rule val compose = createAndroidComposeRule<TestHostActivity>()

    @Test
    fun replayAndLiveQueriesUseTheSameTerminalWithoutReplayingInput() {
        val replay = listOf("\u001b[31m你好\u001b[0m\u001b[?1049h\u001b[38;5;", "196m临时\u001b[0m\u001b[?1049l\u001b[6n\u001b[?200", "4h\r\n\u001b[92mvaala@dev\u001b[97m:\u001b[94m/repo\u001b[0m$ ")
        val fixture = FixtureRuntime().apply {
            terminalReplay = replay.mapIndexed { index, text ->
                TerminalOutputParams("pty-1", text.encodeToByteArray(), (index + 1).toULong(), truncated = false, hasMore = index < replay.lastIndex)
            }
        }
        val tasks = CoroutineScope(Dispatchers.Main)
        val connection = RuntimeConnection(fixture)
        val display = RemoteTerminalDisplay(connection)
        var selection: SelectionController? = null
        // 1. 选区测试使用 Compose 内的剪贴板，不写入系统剪贴板。
        @Suppress("DEPRECATION")
        val clipboard = object : ClipboardManager {
            private var clipText: AnnotatedString? = null
            override fun getText() = clipText
            override fun setText(annotatedString: AnnotatedString) { clipText = annotatedString }
        }
        @Suppress("DEPRECATION")
        compose.setContent {
            OpenVaalaTheme {
                CompositionLocalProvider(LocalClipboardManager provides clipboard) {
                    TerminalPage(display, {}, {}, {}, {}, onSelectionController = { selection = it })
                }
            }
        }
        tasks.launch { connection.run() }
        tasks.launch { display.session.run(TerminalOpenParams("local", "/repo", 24uL, 80uL)) }
        fun input() = fixture.calls.filter { it.method == "terminal/input" }.map {
            RuntimeJson.decodeFromJsonElement(TerminalInputParams.serializer(), checkNotNull(it.params)).data!!.decodeToString()
        }.joinToString("")
        fun output(text: String, truncated: Boolean = false) = runBlocking {
            fixture.pushNotification(ServerNotification.TerminalOutput(TerminalOutputParams(
                "pty-1", text.encodeToByteArray(), 1000uL, truncated = truncated, hasMore = false,
            )))
        }
        fun isKeyboardVisible(): Boolean {
            val decorView = compose.activity.window.decorView
            return requireNotNull(ViewCompat.getRootWindowInsets(decorView)).isVisible(WindowInsetsCompat.Type.ime())
        }
        try {
            compose.waitUntil(5_000) {
                display.session.screen.value.phase == TerminalSession.Phase.Running && fixture.calls.any { it.method == "terminal/resize" }
            }
            assertEquals(3uL, display.session.screen.value.nextCursor)
            assertEquals("", input())
            compose.waitForIdle()
            compose.runOnIdle {
                val controller = checkNotNull(selection)
                controller.selectAll()
                val text = controller.copySelection()
                assertTrue(text, text.contains("你好"))
                assertFalse(text, text.contains("临时"))
            }
            output("\u001b[6n")
            compose.waitUntil(5_000) { input().endsWith("R") }
            assertEquals(1, input().count { it == 'R' })
            val before = input()
            compose.runOnIdle {
                display.paste("问")
                listOf(TerminalShortcut.Escape, TerminalShortcut.Tab, TerminalShortcut.Enter,
                    TerminalShortcut.Interrupt, TerminalShortcut.EndInput, TerminalShortcut.Up).forEach(display::press)
            }
            compose.waitUntil(5_000) { input().endsWith("\u001b[A") }
            assertEquals("\u001b[200~问\u001b[201~\u001b\t\r\u0003\u0004\u001b[A", input().removePrefix(before))

            compose.onNodeWithTag("terminal-canvas").performTouchInput { click() }
            compose.waitUntil(5_000) { isKeyboardVisible() }
            compose.screenshotBothModes("terminal-running-ime")
            // 终端断线时保留已渲染的屏幕，传输恢复后继续接收输出。
            fixture.acceptConnections = false
            runBlocking { fixture.close() }
            compose.waitUntil(5_000) { display.session.screen.value.phase == TerminalSession.Phase.Reconnecting }
            compose.onNodeWithText("正在重新连接终端").assertIsDisplayed()
            compose.runOnIdle {
                val controller = checkNotNull(selection)
                controller.selectAll()
                assertTrue(controller.copySelection().contains("你好"))
                controller.clearSelection()
            }
            compose.screenshotBothModes("terminal-reconnecting")
            fixture.acceptConnections = true
            compose.waitUntil(8_000) { display.session.screen.value.phase == TerminalSession.Phase.Running }

            output("末屏", truncated = true)
            compose.waitUntil(5_000) { display.session.screen.value.truncationCount == 1 }
            compose.screenshotBothModes("terminal-truncated")
            compose.onNodeWithTag("terminal-canvas").performTouchInput { click() }
            compose.waitUntil(5_000) { isKeyboardVisible() }
            runBlocking { fixture.pushNotification(ServerNotification.TerminalExited(TerminalExitedParams("pty-1", 7))) }
            compose.waitUntil(5_000) { display.session.screen.value.phase == TerminalSession.Phase.Exited }
            compose.onNodeWithText("终端已退出（退出码 7）").assertExists()
            compose.waitUntil(5_000) { !isKeyboardVisible() }
            compose.screenshotBothModes("terminal-exited")
        } finally {
            tasks.cancel()
            compose.runOnIdle { display.close() }
        }
    }
}
