package cat.vaala.openvaala

import android.content.Context
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.AndroidComposeTestRule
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
class AgentSettingsTest {
    @get:Rule val compose = createAndroidComposeRule<TestHostActivity>()

    @Test fun editBothKindsAndConfirmDelete() {
        val secret = "synthetic-environment-value"
        val arg = "synthetic-hidden-argument"
        val overwrites = mapOf("sample" to mapOf("temperature" to JsonPrimitive(0.5)))
        val agents = linkedMapOf(
            "default" to AgentConfig("default", AgentType.Native, instructions = "Review proposed changes", codeMode = false),
            "reviewer" to AgentConfig("reviewer", AgentType.Acp, acp = ACPCommand("review-agent", listOf(arg),
                mapOf("REVIEW_TOKEN" to secret), overwrites, overwrites)),
        )
        val runtime = FixtureRuntime(settingsRpc = { method, params -> when (method) {
            "agent/list" -> RuntimeJson.encodeToJsonElement(ListAgentsResult(agents.values.map { AgentInfo(it.name, requireNotNull(it.type)) }))
            "agent/get" -> RuntimeJson.encodeToJsonElement(agents.getValue(RuntimeJson.decodeFromJsonElement<AgentNameParams>(params!!).name))
            "agent/set" -> {
                val config = RuntimeJson.decodeFromJsonElement<SetAgentParams>(params!!).definition
                agents[config.name] = config
                RuntimeJson.encodeToJsonElement(SetDefinitionsResult(listOf("conv-wait")))
            }
            "agent/delete" -> {
                agents.remove(RuntimeJson.decodeFromJsonElement<AgentNameParams>(params!!).name)
                RuntimeJson.encodeToJsonElement(SetDefinitionsResult(null))
            }
            else -> null
        } })
        compose.openFixtureSettings(runtime)
        compose.settingsClick("Agent")
        compose.awaitSettingsText("reviewer")
        compose.screenshotBothModes("settings-agents")
        compose.onNodeWithText("删除 default").assertDoesNotExist()
        for ((name, shot) in listOf("default" to "native", "reviewer" to "acp")) {
            compose.settingsClick(name)
            compose.awaitSettingsText("编辑 Agent")
            compose.onNodeWithText("Agent 名称").assertIsNotEnabled()
            assertTrue(compose.onAllNodesWithText(secret, substring = true).fetchSemanticsNodes().isEmpty())
            assertTrue(compose.onAllNodesWithText(arg, substring = true).fetchSemanticsNodes().isEmpty())
            compose.screenshotBothModes("settings-agent-$shot-edit")
            compose.settingsClick("保存", scroll = false)
            compose.awaitSettingsText("保存 Agent成功。1 个对话将在空闲后应用")
            val params = runtime.calls.last { it.method == "agent/set" }.params!!.jsonObject.getValue("definition").jsonObject
            if (name == "default") {
                assertFalse("acp" in params)
                assertEquals(JsonPrimitive(false), params["code_mode"])
            } else {
                assertTrue(listOf("instructions", "max_steps", "model", "compact_model").none { it in params })
                val acp = RuntimeJson.decodeFromJsonElement<AgentConfig>(params).acp!!
                assertTrue(acp.args == listOf(arg) && acp.env?.get("REVIEW_TOKEN") == secret)
                assertEquals(overwrites, acp.paramOverwrite)
                assertEquals(overwrites, acp.ephemeralParamOverwrite)
            }
        }
        compose.settingsClick("删除 reviewer")
        compose.settingsClick("取消", scroll = false)
        assertTrue(runtime.calls.none { it.method == "agent/delete" })
        compose.settingsClick("删除 reviewer")
        compose.settingsClick("删除", scroll = false)
        compose.awaitSettingsText("删除 Agent成功")
        compose.onNodeWithText("reviewer").assertDoesNotExist()
        assertTrue(runtime.calls.none { it.method == "config/reload" })
    }
}

internal fun AndroidComposeTestRule<*, TestHostActivity>.openFixtureSettings(runtime: FixtureRuntime, serverName: String = "研发主机") {
    val context = activity
    val seed = System.nanoTime()
    val library = ServerLibrary(context.getSharedPreferences("settings_fixture_$seed", Context.MODE_PRIVATE),
        ServerTokenStore(context, prefsName = "settings_fixture_tokens_$seed", keyAlias = "settings.fixture.$seed"),
        newRuntimeHttpClient(), makeTransport = { _, _ -> runtime })
    val profile = ServerProfile("wss://fixture.example.test", serverName, false)
    runOnUiThread { library.save(profile, "fixture") }
    setContent {
        LaunchedEffect(library) { library.run() }
        OpenVaalaTheme(appearanceMode = library.appearanceMode) { AppShell(library, initialDrawerOpen = true) }
    }
    waitUntil(5_000) { library.getConnectedEpoch(profile.id) != null }
    onNodeWithTag("drawer-settings").performClick()
}

internal fun AndroidComposeTestRule<*, TestHostActivity>.settingsClick(text: String, scroll: Boolean = true) {
    val node = onNodeWithText(text)
    if (scroll) node.performScrollTo()
    node.performClick()
}

internal fun AndroidComposeTestRule<*, TestHostActivity>.awaitSettingsText(text: String, substring: Boolean = false) {
    waitUntil(5_000) { onAllNodesWithText(text, substring = substring).fetchSemanticsNodes().isNotEmpty() }
}

internal fun AndroidComposeTestRule<*, TestHostActivity>.editSettingsField(label: String, value: String) {
    onNode(hasText(label) and hasSetTextAction()).performScrollTo().performTextReplacement(value)
    dismissKeyboardIfShown()
}
