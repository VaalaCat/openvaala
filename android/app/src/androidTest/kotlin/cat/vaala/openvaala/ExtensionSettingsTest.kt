package cat.vaala.openvaala

import android.content.Context
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.test.ext.junit.runners.AndroidJUnit4
import cat.vaala.openvaala.client.ServerProfile
import cat.vaala.openvaala.client.newRuntimeHttpClient
import cat.vaala.openvaala.protocol.*
import kotlinx.serialization.json.*
import org.junit.Assert.*
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

@RunWith(AndroidJUnit4::class)
class ExtensionSettingsTest {
    @get:Rule val compose = createAndroidComposeRule<TestHostActivity>()

    @Test fun hooksSkillsAndMCPReadIndependentlyOnSelectedServer() {
        val handler = "synthetic-sensitive-hook-handler"
        var skillReads = 0
        val a = FixtureRuntime(serverId = "extensions-a", settingsRpc = { method, params -> when (method) {
            "hook/list" -> RuntimeJson.encodeToJsonElement(ListHooksResult(listOf(null,
                HookInfo("stop", HookEventName("Stop"), "default", handler, 4, "hooks/release.yaml", 0, "hash", "release"))))
            "skill/list" -> if (++skillReads == 1) throw FixtureSettingsFailure(401, handler)
                else RuntimeJson.encodeToJsonElement(listOf(SkillInfo("release-check", "检查版本发布内容", "local", "skills/release-check/SKILL.md")))
            "mcpServer/list" -> {
                assertEquals("conv-1", RuntimeJson.decodeFromJsonElement<ConversationParams>(params!!).conversationID)
                RuntimeJson.encodeToJsonElement(ListMCPServersResult(listOf(MCPServerInfo("local", "build-tools", ConnectionState("failed"), true, error = handler))))
            }
            else -> null
        } })
        val b = FixtureRuntime(serverId = "extensions-b", settingsRpc = { method, _ -> when (method) {
            "hook/list" -> RuntimeJson.encodeToJsonElement(ListHooksResult(null))
            "skill/list" -> JsonNull
            else -> null
        } })
        val profiles = listOf(ServerProfile("wss://a.example.test", "发布服务器", false), ServerProfile("wss://b.example.test", "备用服务器", false))
        val context = compose.activity
        val seed = System.nanoTime()
        val library = ServerLibrary(context.getSharedPreferences("extensions_$seed", Context.MODE_PRIVATE),
            ServerTokenStore(context, prefsName = "extensions_tokens_$seed", keyAlias = "extensions.$seed"), newRuntimeHttpClient(),
            makeTransport = { profile, _ -> if (profile.id == profiles[0].id) a else b })
        compose.runOnUiThread {
            profiles.forEach { library.save(it, "fixture") }
            library.lastRoute = ConversationRoute(a.serverId, profiles[0].id, "conv-1", "root", "local", "发布检查", "local")
        }
        compose.setContent {
            LaunchedEffect(library) { library.run() }
            OpenVaalaTheme { AppShell(library, initialDrawerOpen = true) }
        }
        compose.waitUntil(5_000) { profiles.all { library.getConnectedEpoch(it.id) != null } && a.calls.any { it.method == "conversation/subscribe" } }
        compose.onNodeWithTag("drawer-settings").performClick()
        for ((index, runtime) in listOf(a, b).withIndex()) {
            if (index == 1) {
                compose.settingsClick("切换服务器")
                compose.settingsClick(profiles[1].displayName)
            }
            compose.settingsClick("Hooks 与 Skills")
            if (index == 0) {
                compose.awaitSettingsText("超时 4 秒")
                compose.awaitSettingsText("读取 Skills：认证失败")
                compose.settingsClick("重试 Skills")
                compose.awaitSettingsText("release-check")
                compose.screenshotBothModes("settings-hooks-skills")
                compose.awaitSettingsText("build-tools")
                compose.onNodeWithText("build-tools").performScrollTo()
                compose.screenshotBothModes("settings-mcp-conversation")
                assertEquals(1, runtime.calls.count { it.method == "hook/list" })
                assertEquals(1, runtime.calls.count { it.method == "mcpServer/list" })
            } else {
                compose.awaitSettingsText("没有已配置的 Hook")
                compose.awaitSettingsText("没有可用的 Skill")
                assertTrue(runtime.calls.none { it.method == "mcpServer/list" })
            }
            val request = RuntimeJson.decodeFromJsonElement<ListSkillsParams>(runtime.calls.last { it.method == "skill/list" }.params!!)
            assertEquals(ListSkillsParams(agentName = "default", executorSettings = ExecutorSettings()), request)
            compose.onNodeWithText(handler, substring = true).assertDoesNotExist()
            assertTrue(runtime.calls.none { it.method in setOf("config/reload", "conversation/create") })
            compose.onNodeWithContentDescription("返回").performClick()
        }
    }

    @Test fun reloadShowsOnlyTheLatestResult() {
        var calls = 0
        val runtime = FixtureRuntime(settingsRpc = { method, _ ->
            if (method != "config/reload") null else when (++calls) {
                1 -> RuntimeJson.encodeToJsonElement(SetDefinitionsResult(null))
                2 -> RuntimeJson.encodeToJsonElement(SetDefinitionsResult(listOf("one", "two")))
                else -> throw FixtureSettingsFailure(500, "synthetic-sensitive-error")
            }
        })
        compose.openFixtureSettings(runtime)
        val noWaiting = "重新加载配置成功"
        val waiting = "重新加载配置成功。2 个对话将在空闲后应用"
        val failure = "重新加载配置 失败（500）"
        for ((message, screenshot) in listOf(noWaiting to null, waiting to "settings-reload-feedback", failure to "settings-reload-error")) {
            compose.settingsClick("重新加载配置")
            compose.awaitSettingsText(message)
            (listOf(noWaiting, waiting, failure) - message).forEach { compose.onNodeWithText(it).assertDoesNotExist() }
            if (screenshot != null) {
                compose.onNodeWithText(message).performScrollTo().assertIsDisplayed()
                compose.screenshotBothModes(screenshot)
            }
        }
        assertEquals(3, runtime.calls.count { it.method == "config/reload" })
    }
}
