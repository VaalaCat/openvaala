package cat.vaala.openvaala

import android.content.ClipData
import android.content.ClipDescription
import android.content.ClipboardManager
import android.content.Context
import android.os.PersistableBundle
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertIsEnabled
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.compose.ui.test.performTextInput
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import androidx.test.uiautomator.By
import androidx.test.uiautomator.UiDevice
import cat.vaala.openvaala.client.ServerProfile
import cat.vaala.openvaala.client.newRuntimeHttpClient
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

@RunWith(AndroidJUnit4::class)
class ServerScreensTest {
    @get:Rule
    val composeRule = createAndroidComposeRule<TestHostActivity>()

    private fun createLibrary(
        makeTransport: (ServerProfile, String) -> FixtureRuntime = { profile, token ->
            FixtureRuntime(serverId = profile.endpointName).also { it.setTokenForSession(token) }
        },
    ): ServerLibrary {
        val ctx = composeRule.activity
        val seed = System.nanoTime()
        return ServerLibrary(
            prefs = ctx.getSharedPreferences("ui_lib_$seed", Context.MODE_PRIVATE),
            tokens = ServerTokenStore(ctx, prefsName = "ui_tok_$seed", keyAlias = "ui.key.$seed"),
            http = newRuntimeHttpClient(),
            makeTransport = makeTransport,
        )
    }

    @Test
    fun reconnectFromDrawerAndServerManager() {
        val fixture = FixtureRuntime().apply { acceptConnections = false }
        val library = createLibrary { _, _ -> fixture }
        val profile = ServerProfile("wss://retry.example.com", "测试主机", false)
        composeRule.runOnUiThread { library.save(profile, "fixture") }
        composeRule.setContent {
            LaunchedEffect(library) { library.run() }
            OpenVaalaTheme { AppShell(library = library, initialDrawerOpen = true) }
        }
        composeRule.waitUntil(5_000) { library.getListStatus(profile.id) == ServerListStatus.Reconnecting }
        composeRule.onNodeWithTag("drawer-reconnect-${profile.id}").performClick()
        composeRule.waitUntil(5_000) { fixture.openCount >= 2 }
        composeRule.onNodeWithTag("drawer-server-manager").performClick()
        val retry = composeRule.onNodeWithTag("server-reconnect-${profile.id}").assertIsDisplayed()
        val before = fixture.openCount
        fixture.acceptConnections = true
        retry.performClick()
        composeRule.waitUntil(5_000) { library.getListStatus(profile.id) == ServerListStatus.Connected }
        assertEquals(before + 1, fixture.openCount)
        retry.assertDoesNotExist()
    }

    @Test
    fun directServerFlowAndEmptyScreenshot() {
        val library = createLibrary()
        composeRule.setContent {
            LaunchedEffect(library) { library.run() }
            OpenVaalaTheme {
                AppShell(library = library, scannerRequestPermissionOnOpen = false)
            }
        }
        composeRule.onNodeWithTag("empty-add-server").assertIsDisplayed()
        composeRule.screenshotBothModes("server-empty")

        // 打开编辑器，填写直连地址与令牌、开启局域网明文、测试连接、截图、保存。
        composeRule.onNodeWithTag("empty-add-server").performClick()
        composeRule.onNodeWithTag("server-address-input").performScrollTo().performTextInput("ws://192.168.1.5:8790")
        composeRule.onNodeWithTag("server-token-input").performScrollTo().performTextInput("fixture")
        dismissKeyboardIfShown()
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("server-allow-lan-switch").performScrollTo().performClick()
        composeRule.onNodeWithTag("server-test-connection").performScrollTo().performClick()
        composeRule.waitUntil(5_000L) {
            composeRule.onAllNodesWithText("连接成功").fetchSemanticsNodes().isNotEmpty()
        }
        composeRule.screenshotBothModes("server-editor-direct")

        composeRule.onNodeWithText("保存").performClick()
        composeRule.waitUntil(5_000L) { library.profiles.size == 1 }
        composeRule.onNodeWithTag("open-drawer-button").performClick()
        composeRule.waitUntil(5_000L) {
            composeRule.onAllNodesWithText("发布前检查").fetchSemanticsNodes().isNotEmpty()
        }
        composeRule.screenshotBothModes("drawer-projects")
    }

    @Test
    fun untrustedTargetShowsIdentityWarningWithoutRetryOrSave() {
        val fixture = FixtureRuntime(rejectsTargetIdentity = true)
        val library = createLibrary { _, token -> fixture.also { it.setTokenForSession(token) } }
        composeRule.setContent {
            LaunchedEffect(library) { library.run() }
            OpenVaalaTheme { AppShell(library = library) }
        }

        // 1. 填写连接信息并测试连接。
        composeRule.onNodeWithTag("empty-add-server").performClick()
        composeRule.onNodeWithTag("server-address-input").performScrollTo().performTextInput("wss://west.example.com")
        composeRule.onNodeWithTag("server-token-input").performScrollTo().performTextInput("fixture")
        dismissKeyboardIfShown()
        composeRule.onNodeWithTag("server-test-connection").performScrollTo().performClick()

        // 2. 核对编辑器的身份提示、连接次数和服务器列表。
        val warning = "无法验证目标身份，请重新核对链接"
        composeRule.waitUntil(5_000L) {
            composeRule.onAllNodesWithText(warning).fetchSemanticsNodes().isNotEmpty()
        }
        composeRule.onNodeWithText(warning).performScrollTo().assertIsDisplayed()
        composeRule.onNodeWithTag("server-test-success").assertDoesNotExist()
        composeRule.runOnIdle {
            assertEquals(1, fixture.openCount)
            assertTrue(library.profiles.isEmpty())
        }
    }

    @Test
    fun worldLinkPasteImportAndScannerDenied() {
        val library = createLibrary()
        val clipboard = composeRule.activity.getSystemService(Context.CLIPBOARD_SERVICE) as ClipboardManager
        val clip = ClipData.newPlainText("world-link", FixtureRuntime.SAMPLE_WORLD_LINK).apply {
            description.extras = PersistableBundle().apply {
                putBoolean(ClipDescription.EXTRA_IS_SENSITIVE, true)
            }
        }
        clipboard.setPrimaryClip(clip)
        // 关闭系统剪贴板预览浮窗，防止遮挡截图或回显链接。
        val device = UiDevice.getInstance(InstrumentationRegistry.getInstrumentation())
        device.findObject(By.res("com.android.systemui:id/dismiss_button"))?.click()
        device.waitForIdle()

        composeRule.setContent {
            LaunchedEffect(library) { library.run() }
            OpenVaalaTheme {
                AppShell(
                    library = library,
                    initialShowsEditor = true,
                    scannerRequestPermissionOnOpen = false,
                )
            }
        }

        // 点「扫描二维码」验证权限被拒/不可用时，选图与粘贴按钮仍可点。
        composeRule.onNodeWithTag("editor-scan-qr").performClick()
        composeRule.onNodeWithTag("scanner-unavailable").assertIsDisplayed()
        composeRule.onNodeWithTag("scanner-pick-photo").assertIsDisplayed().assertIsEnabled()
        composeRule.onNodeWithTag("scanner-paste-link").assertIsDisplayed().assertIsEnabled()
        device.findObject(By.res("com.android.systemui:id/dismiss_button"))?.click()
        composeRule.screenshotBothModes("scanner-denied")

        // 从扫码页点「粘贴链接」直接导入到编辑器确认态。
        composeRule.onNodeWithTag("scanner-paste-link").performClick()
        composeRule.waitUntil(5_000L) {
            composeRule.onAllNodesWithText(FixtureRuntime.SAMPLE_WORLD_FINGERPRINT).fetchSemanticsNodes().isNotEmpty()
        }
        composeRule.onAllNodesWithText("工作室主机")[0].assertIsDisplayed()
        composeRule.screenshotBothModes("server-world-import")

        composeRule.onNodeWithText("保存").performClick()
        composeRule.waitUntil(5_000L) { library.profiles.size == 1 }
        assertTrue(library.profiles.first().id.startsWith("world:"))
    }

    @Test
    fun drawerTimeSourceArchivedManagerAndReadingFontScreenshots() {
        val library = createLibrary()
        val p1 = ServerProfile("wss://west.example.com", "研发主机", false)
        val p2 = ServerProfile("wss://east.example.com", "测试主机", false)
        composeRule.runOnUiThread {
            library.save(p1, "fixture")
            library.save(p2, "fixture")
        }

        composeRule.setContent {
            LaunchedEffect(library) { library.run() }
            OpenVaalaTheme {
                AppShell(library = library, initialDrawerOpen = true)
            }
        }
        composeRule.waitUntil(5_000L) {
            composeRule.onAllNodesWithText("发布前检查").fetchSemanticsNodes().isNotEmpty()
        }

        // 切按时间 + 打开来源筛选菜单。
        composeRule.onNodeWithTag("drawer-grouping-time").performClick()
        composeRule.onNodeWithTag("drawer-filter-button").performClick()
        composeRule.waitForIdle()
        composeRule.screenshotBothModes("drawer-time-source-menu")

        // 打开已归档半屏。
        composeRule.onNodeWithTag("drawer-open-archived").performClick()
        composeRule.waitUntil(5_000L) {
            composeRule.onAllNodesWithText("上周发布归档").fetchSemanticsNodes().isNotEmpty()
        }
        composeRule.screenshotBothModes("drawer-archived")
        composeRule.onNodeWithText("完成").performClick()

        // 重开抽屉 -> 服务器管理半屏。
        composeRule.onNodeWithTag("open-drawer-button").performClick()
        composeRule.onNodeWithTag("drawer-server-manager").performClick()
        composeRule.waitUntil(5_000L) {
            composeRule.onAllNodesWithText("研发主机").fetchSemanticsNodes().isNotEmpty()
        }
        composeRule.screenshotBothModes("server-manager")
        composeRule.onNodeWithText("完成").performClick()

        // 重开抽屉 -> 阅读字体设置半屏。
        composeRule.onNodeWithTag("open-drawer-button").performClick()
        composeRule.onNodeWithTag("drawer-settings").performClick()
        composeRule.onNodeWithText("阅读字体").performScrollTo().performClick()
        composeRule.waitUntil(5_000L) {
            composeRule.onAllNodesWithText("正文字体").fetchSemanticsNodes().isNotEmpty()
        }
        composeRule.screenshotBothModes("reading-font-sheet")
    }
}
