package cat.vaala.openvaala

import android.content.Context
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.ui.test.*
import androidx.test.platform.app.InstrumentationRegistry
import androidx.test.uiautomator.UiDevice
import cat.vaala.openvaala.protocol.*
import kotlinx.serialization.json.encodeToJsonElement
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertTrue
import androidx.test.core.graphics.writeToTestStorage
import androidx.core.view.WindowCompat
import android.content.res.Configuration
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.test.ext.junit.runners.AndroidJUnit4
import cat.vaala.openvaala.client.ServerProfile
import cat.vaala.openvaala.client.newRuntimeHttpClient
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

@RunWith(AndroidJUnit4::class)
class SettingsPageTest {
    @get:Rule val composeRule = createAndroidComposeRule<TestHostActivity>()

    @Test
    fun offlineAppearanceAndReadingFontsPersist() {
        val seed = System.nanoTime()
        val context = composeRule.activity
        val prefs = context.getSharedPreferences("settings_lib_$seed", Context.MODE_PRIVATE)
        val tokens = ServerTokenStore(context, prefsName = "settings_tok_$seed", keyAlias = "settings.$seed")
        val http = newRuntimeHttpClient()
        val library = ServerLibrary(prefs, tokens, http)
        composeRule.setContent {
            OpenVaalaTheme(appearanceMode = library.appearanceMode) { AppShell(library) }
        }

        // 1. 无档案时从空画布进入设置并切换外观。
        composeRule.onNodeWithTag("empty-settings").performClick()
        for (mode in listOf(AppearanceMode.Light, AppearanceMode.System, AppearanceMode.Dark)) {
            composeRule.onNodeWithText(mode.title).performClick()
            assertEquals(mode, ServerLibrary(prefs, tokens, http).appearanceMode)
        }

        composeRule.onNodeWithText(AppearanceMode.System.title).performClick()
        composeRule.screenshotBothModes("settings-local-appearance")
        // 2. 调整两种字体后创建新 Library 核对偏好。
        composeRule.onNodeWithText("阅读字体").performScrollTo().performClick()
        composeRule.onNodeWithTag("body-font-noto-serif").performClick()
        composeRule.onNodeWithTag("heading-font-jetbrains-mono").performClick()
        composeRule.onNodeWithText("完成").performClick()
        assertEquals(MarkdownFonts(MarkdownFont.NotoSerif, MarkdownFont.JetBrainsMono),
            ServerLibrary(prefs, tokens, http).markdownFonts)
        composeRule.onNodeWithContentDescription("返回").performClick()
        composeRule.onNodeWithTag("empty-add-server").assertIsDisplayed()
    }

    @Test
    fun offlineServerShowsItsProfileWithoutRemoteEditors() {
        val seed = System.nanoTime()
        val context = composeRule.activity
        val profile = ServerProfile("wss://offline.example.test", "离线测试服务器", false)
        val library = ServerLibrary(
            context.getSharedPreferences("settings_lib_$seed", Context.MODE_PRIVATE),
            ServerTokenStore(context, prefsName = "settings_tok_$seed", keyAlias = "settings.$seed"),
            newRuntimeHttpClient(),
            makeTransport = { _, _ -> throw java.io.IOException("测试服务器不可达") },
        )
        composeRule.runOnUiThread { library.save(profile, "fixture") }
        composeRule.setContent {
            LaunchedEffect(library) { library.run() }
            OpenVaalaTheme(appearanceMode = library.appearanceMode) { AppShell(library, initialDrawerOpen = true) }
        }
        composeRule.waitUntil(5_000) { library.getServerStatus(profile.id) == ServerListStatus.Disconnected }
        composeRule.onNodeWithTag("drawer-settings").performClick()
        composeRule.onNodeWithText(profile.displayName).assertIsDisplayed()
        composeRule.onNodeWithText("未连接").assertIsDisplayed()
        for (action in listOf("模型与提供方", "Agent", "执行环境", "Hooks 与 Skills", "重新加载配置")) {
            composeRule.onNodeWithText(action).assertDoesNotExist()
        }
        composeRule.screenshotBothModes("settings-offline")
    }

    @Test
    fun switchingSettingsServerDoesNotChangeCanvasSelection() {
        val seed = System.nanoTime()
        val context = composeRule.activity
        val first = ServerProfile("wss://first.example.test", "测试服务器甲", false)
        val second = ServerProfile("wss://second.example.test", "测试服务器乙", false)
        val library = ServerLibrary(
            context.getSharedPreferences("settings_lib_$seed", Context.MODE_PRIVATE),
            ServerTokenStore(context, prefsName = "settings_tok_$seed", keyAlias = "settings.$seed"),
            newRuntimeHttpClient(),
            makeTransport = { profile, token -> FixtureRuntime(serverId = profile.endpointName).also { it.setTokenForSession(token) } },
        )
        composeRule.runOnUiThread {
            library.save(first, "fixture")
            library.save(second, "fixture")
        }
        composeRule.setContent {
            LaunchedEffect(library) { library.run() }
            OpenVaalaTheme { AppShell(library, initialDrawerOpen = true) }
        }

        // 1. 在设置中切到另一台已连接服务器。
        composeRule.waitUntil(5_000L) { library.getConnectedEpoch(first.id) != null && library.getConnectedEpoch(second.id) != null }
        composeRule.onNodeWithTag("drawer-settings").performClick()
        composeRule.screenshotBothModes("settings-home")
        composeRule.onNodeWithText("切换服务器").performScrollTo().performClick()
        composeRule.screenshotBothModes("settings-server-switch")
        composeRule.onNodeWithText(first.displayName).performScrollTo().performClick()
        composeRule.onNodeWithText(first.displayName).performScrollTo().assertIsDisplayed()
        assertEquals(second.id, library.selectedProfileId)
        composeRule.onNodeWithContentDescription("返回").performClick()
        composeRule.onNodeWithTag("open-drawer-button").assertIsDisplayed()
    }

    @Test fun largeFontEditorKeepsSaveVisibleAlongsideIME() = composeRule.withLargeFontDisplay {
        val runtime = FixtureRuntime(settingsRpc = { method, _ -> when (method) {
            "executor/config/list" -> RuntimeJson.encodeToJsonElement(ListExecutorConfigsResult(null))
            else -> null
        } })
        composeRule.openFixtureSettings(runtime, "研发发布与集成验收主服务器（亚洲区域）")
        composeRule.screenshotBothModes("settings-large-font")
        composeRule.settingsClick("执行环境")
        composeRule.awaitSettingsText("remote")
        composeRule.settingsClick("新建 SSH", scroll = false)
        val description = composeRule.onNode(hasText("描述") and hasSetTextAction())
        description.performScrollTo().performClick().performTextInput("Build workspace")
        val device = UiDevice.getInstance(InstrumentationRegistry.getInstrumentation())
        composeRule.waitUntil(5_000) { device.executeShellCommand("dumpsys input_method").contains("mInputShown=true") }
        composeRule.onNodeWithText("保存").assertIsDisplayed()
        composeRule.screenshotBothModes("settings-editor-large-font-ime")
        dismissKeyboardIfShown()
    }


    @Test fun forcedAppearanceOverridesOppositeSystemBars() {
        val instrumentation = InstrumentationRegistry.getInstrumentation()
        val device = UiDevice.getInstance(instrumentation)
        val runtime = FixtureRuntime()
        composeRule.openFixtureSettings(runtime)
        try {
            for ((systemMode, appMode, suffix) in listOf(
                Triple("yes", AppearanceMode.Light, "light"), Triple("no", AppearanceMode.Dark, "dark"),
            )) {
                device.executeShellCommand("cmd uimode night $systemMode")
                composeRule.waitUntil(5_000) {
                    (composeRule.activity.resources.configuration.uiMode and Configuration.UI_MODE_NIGHT_MASK == Configuration.UI_MODE_NIGHT_YES) == (systemMode == "yes")
                }
                composeRule.settingsClick(appMode.title)
                composeRule.runOnIdle {
                    val window = composeRule.activity.window
                    val bars = WindowCompat.getInsetsController(window, window.decorView)
                    assertEquals(appMode == AppearanceMode.Light, bars.isAppearanceLightStatusBars)
                    assertEquals(appMode == AppearanceMode.Light, bars.isAppearanceLightNavigationBars)
                }
                composeRule.settingsClick("阅读字体")
                composeRule.awaitSettingsText("完成")
                device.waitForIdle()
                Thread.sleep(400)
                val focus = device.executeShellCommand("dumpsys window displays").lineSequence()
                    .first { it.contains("mCurrentFocus=Window{") }.substringAfter("mCurrentFocus=").trim()
                val dialog = device.executeShellCommand("dumpsys window windows").split(Regex("(?m)^  Window #"))
                    .first { it.lineSequence().first().endsWith("$focus:") }
                assertTrue(focus, dialog.contains("ty=APPLICATION"))
                val appearance = dialog.lineSequence().firstOrNull { it.trimStart().startsWith("apr=") }.orEmpty()
                val light = appMode == AppearanceMode.Light
                assertEquals(focus, light, appearance.contains("LIGHT_STATUS_BARS"))
                assertEquals(focus, light, appearance.contains("LIGHT_NAVIGATION_BARS"))
                android.util.Log.i("SheetSystemBars", "${appMode.title}: $focus ${appearance.trim().ifEmpty { "apr=0" }}")
                instrumentation.uiAutomation.takeScreenshot().writeToTestStorage("settings-forced-opposite-$suffix")
                composeRule.settingsClick("完成", scroll = false)
                composeRule.settingsClick(AppearanceMode.System.title)
            }
        } finally { device.executeShellCommand("cmd uimode night no") }
    }


    @Test fun lateReplyCannotPopulateAnotherProfileAndIdentityChangeDropsDraft() {
        val releaseFirst = CompletableDeferred<Unit>()
        val defaults = ModelDefaults(32_000, 4_000, false,
            capabilities = ProviderModelCapabilities(listOf("text")), defaultReasoningEffort = "")
        fun providers(id: String) = RuntimeJson.encodeToJsonElement(ListProvidersResult(
            listOf(ProviderConfig(id, "openai_chat", baseURL = "https://model.example.test", apiKey = "", models = emptyMap())), "", defaults))
        val first = FixtureRuntime(serverId = "late-a", settingsRpc = { method, _ ->
            if (method != "provider/list") null else { releaseFirst.await(); providers("from-first") }
        })
        val second = FixtureRuntime(serverId = "late-b", settingsRpc = { method, _ ->
            if (method != "provider/list") null else providers("from-second")
        })
        val context = composeRule.activity
        val seed = System.nanoTime()
        val a = ServerProfile("wss://late-a.example.test", "测试甲", false)
        val b = ServerProfile("wss://late-b.example.test", "测试乙", false)
        val library = ServerLibrary(context.getSharedPreferences("late_lib_$seed", Context.MODE_PRIVATE),
            ServerTokenStore(context, prefsName = "late_tok_$seed", keyAlias = "settings.late.$seed"),
            newRuntimeHttpClient(), makeTransport = { profile, _ -> if (profile.id == a.id) first else second })
        composeRule.runOnUiThread { library.save(b, "fixture"); library.save(a, "fixture") }
        composeRule.setContent {
            LaunchedEffect(library) { library.run() }
            OpenVaalaTheme { AppShell(library, initialDrawerOpen = true) }
        }
        composeRule.waitUntil(5_000) { library.getConnectedEpoch(a.id) != null && library.getConnectedEpoch(b.id) != null }
        composeRule.onNodeWithTag("drawer-settings").performClick()
        composeRule.settingsClick("模型与提供方")
        composeRule.waitUntil(5_000) { first.calls.any { it.method == "provider/list" } }
        composeRule.onNodeWithContentDescription("返回").performClick()
        composeRule.settingsClick("切换服务器")
        composeRule.settingsClick(b.displayName)
        composeRule.settingsClick("模型与提供方")
        composeRule.awaitSettingsText("from-second")
        releaseFirst.complete(Unit)
        composeRule.onNodeWithText("from-first").assertDoesNotExist()
        composeRule.settingsClick("新建", scroll = false)
        composeRule.editSettingsField("提供方 ID", "before-replacement")
        second.serverId = "new-b"
        runBlocking { second.close() }
        composeRule.waitUntil(15_000) { library.getServerId(b.id) == "new-b" && library.getConnectedEpoch(b.id) != null }
        composeRule.awaitSettingsText("from-second")
        composeRule.onNodeWithText("before-replacement").assertDoesNotExist()
        assertTrue(listOf(first, second).all { rpc -> rpc.calls.none { it.method == "provider/set" } })
        assertEquals(a.id, library.selectedProfileId)
    }

}
