package cat.vaala.openvaala

import android.content.Context
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.test.ext.junit.runners.AndroidJUnit4
import cat.vaala.openvaala.client.ServerProfile
import cat.vaala.openvaala.client.newRuntimeHttpClient
import cat.vaala.openvaala.protocol.*
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.encodeToJsonElement
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

@RunWith(AndroidJUnit4::class)
class ProviderSettingsTest {
    @get:Rule val composeRule = createAndroidComposeRule<TestHostActivity>()

    @Test
    fun preservesReasoningRejectionKeywords() {
        val defaults = ModelDefaults(32_000, 4_000, false, capabilities = ProviderModelCapabilities(listOf("text")), defaultReasoningEffort = "")
        for (modelKeywords in listOf(null, listOf("cannot decode reasoning"))) {
            val original = ProviderConfig(id = "demo", baseURL = "https://example.invalid", apiKey = "",
                models = mapOf("model" to ProviderModelConfig(clearReasoningOnErrors = modelKeywords)),
                clearReasoningOnErrors = listOf("-4003"))
            val form = ProviderForm(original, defaults)
            form.baseURL = "https://other.example.invalid"
            val saved = form.buildProvider(setOf("demo"), includeModels = true)
            assertEquals(listOf("-4003"), saved.clearReasoningOnErrors)
            assertEquals(modelKeywords, saved.models?.get("model")?.clearReasoningOnErrors)
        }
    }

    @Test
    fun createValidateKeepReplaceAndDelete() {
        val secret = "sample-key-45"
        val replacement = "replace-key-99"
        val providers = linkedMapOf<String, ProviderConfig>()
        var model = ""
        val defaults = ModelDefaults(32_000, 4_000, false, capabilities = ProviderModelCapabilities(listOf("text")), defaultReasoningEffort = "")
        val runtime = FixtureRuntime(settingsRpc = { method, params ->
            when (method) {
                "provider/list" -> RuntimeJson.encodeToJsonElement(ListProvidersResult(providers.values.toList(), model, defaults))
                "catalog/providers/list" -> if (providers.isEmpty()) throw FixtureSettingsFailure(401, "upstream rejected $secret")
                    else RuntimeJson.encodeToJsonElement(ListCatalogProvidersResult(listOf(CatalogProvider("sample", "示例模型服务", "openai_chat", "https://sample.example.test/v1", 2))))
                "provider/fetchModels" -> {
                    val req = RuntimeJson.decodeFromJsonElement<ProviderParams>(requireNotNull(params))
                    if (req.provider.id == "test") throw FixtureSettingsFailure(401, "upstream rejected $secret")
                    RuntimeJson.encodeToJsonElement(ProviderModelsResult(mapOf("models/small" to ProviderModelConfig(), "models/large" to ProviderModelConfig())))
                }
                "config/setDefaultModel" -> {
                    model = RuntimeJson.decodeFromJsonElement<SetDefaultModelParams>(requireNotNull(params)).model
                    RuntimeJson.encodeToJsonElement(SetDefinitionsResult(null))
                }
                "provider/set" -> {
                    val request = RuntimeJson.decodeFromJsonElement<SetProviderParams>(requireNotNull(params))
                    providers[request.provider.id] = request.provider
                    model = request.defaultModel ?: model.ifEmpty { "test/manual" }
                    RuntimeJson.encodeToJsonElement(SetDefinitionsResult(null))
                }
                "provider/delete" -> {
                    providers.remove(RuntimeJson.decodeFromJsonElement<ProviderIDParams>(requireNotNull(params)).providerID)
                    RuntimeJson.encodeToJsonElement(SetDefinitionsResult(null))
                }
                else -> null
            }
        })
        val context = composeRule.activity
        val seed = System.nanoTime()
        val library = ServerLibrary(context.getSharedPreferences("providers_$seed", Context.MODE_PRIVATE),
            ServerTokenStore(context, prefsName = "provider_tokens_$seed", keyAlias = "provider.$seed"),
            newRuntimeHttpClient(), makeTransport = { _, _ -> runtime })
        val profile = ServerProfile("wss://fixture.example.test", "设置测试服", false)
        composeRule.runOnUiThread { library.save(profile, "fixture") }
        composeRule.setContent {
            LaunchedEffect(library) { library.run() }
            OpenVaalaTheme { AppShell(library, initialDrawerOpen = true) }
        }
        fun click(text: String) { composeRule.onNodeWithText(text).performClick() }
        fun scrollClick(text: String) { composeRule.onNodeWithText(text).performScrollTo().performClick() }
        fun waitFor(text: String) { composeRule.waitUntil(5_000) { composeRule.onAllNodesWithText(text).fetchSemanticsNodes().isNotEmpty() } }
        fun edit(label: String, value: String) {
            composeRule.onNode(hasText(label) and hasSetTextAction()).performScrollTo().performTextReplacement(value)
            dismissKeyboardIfShown()
        }
        fun saves() = runtime.calls.filter { it.method == "provider/set" }.map {
            RuntimeJson.decodeFromJsonElement<SetProviderParams>(requireNotNull(it.params))
        }

        // 1. 目录不可用时手填，校验非法 ID 后创建。
        composeRule.waitUntil(5_000) { library.getConnectedEpoch(profile.id) != null }
        composeRule.onNodeWithTag("drawer-settings").performClick()
        scrollClick("模型与提供方")
        waitFor("还没有配置提供方")
        click("新建")
        scrollClick("从目录选择提供方")
        waitFor("读取提供方目录：认证失败")
        assertTrue(composeRule.onAllNodesWithText(secret, substring = true).fetchSemanticsNodes().isEmpty())
        for ((invalid, message) in listOf(".." to "请输入合法的提供方 ID", "bad/id" to "请输入合法的提供方 ID")) {
            edit("提供方 ID", invalid)
            click("保存")
            waitFor(message)
            assertTrue(saves().isEmpty())
        }
        edit("提供方 ID", "test")
        edit("基础地址", "https://provider.example.test/v1")
        edit("API 密钥", secret)
        scrollClick("手动添加")
        edit("模型别名", "manual")
        click("保存")
        waitFor("保存提供方成功")
        assertTrue(saves().single().provider.apiKey == secret)

        // 2. 拉取失败不回显凭据；留空保存与默认别名联动。
        scrollClick("test")
        waitFor("编辑提供方")
        scrollClick("从上游拉取")
        waitFor("从上游拉取模型：认证失败")
        assertTrue(composeRule.onAllNodesWithText(secret, substring = true).fetchSemanticsNodes().isEmpty())
        scrollClick("manual")
        edit("模型别名", "renamed")
        click("保存")
        waitFor("保存提供方成功")
        assertTrue(saves().last().provider.apiKey == secret)
        assertEquals("test/renamed", saves().last().defaultModel)

        // 3. 目录与候选只改草稿，独立选择服务器默认模型。
        composeRule.screenshotBothModes("settings-providers")
        scrollClick("test")
        waitFor("编辑提供方")
        composeRule.screenshotBothModes("settings-provider-edit")
        composeRule.onNodeWithContentDescription("返回").performClick()
        click("放弃")
        click("新建")
        scrollClick("从目录选择提供方")
        waitFor("示例模型服务")
        composeRule.screenshotBothModes("settings-provider-preset")
        scrollClick("示例模型服务")
        repeat(2) { index ->
            scrollClick("从上游拉取")
            waitFor("models/small")
            composeRule.onAllNodes(isToggleable()).onLast().performClick()
            if (index == 1) composeRule.screenshotBothModes("settings-fetch-models")
            click(if (index == 0) "取消" else "确认")
            assertEquals(2, saves().size)
        }
        composeRule.onNodeWithContentDescription("返回").performClick()
        click("放弃")
        scrollClick("默认模型")
        waitFor("Local Small")
        composeRule.screenshotBothModes("settings-default-model")
        scrollClick("Local Small")
        waitFor("设置默认模型成功")
        assertEquals("local/small", model)
        assertTrue(runtime.calls.none { it.method == "session/setModel" })

        // 4. 以新值替换密钥，分别取消和确认删除。
        scrollClick("test")
        waitFor("编辑提供方")
        edit("API 密钥", replacement)
        click("保存")
        waitFor("保存提供方成功")
        assertTrue(saves().last().provider.apiKey == replacement)
        scrollClick("删除 test")
        click("取消")
        assertEquals(0, runtime.calls.count { it.method == "provider/delete" })
        scrollClick("删除 test")
        click("删除")
        waitFor("还没有配置提供方")
        assertEquals(1, runtime.calls.count { it.method == "provider/delete" })
    }

    @Test fun unconfirmedDeleteSurvivesReconnectUntilRefresh() {
        val defaults = ModelDefaults(32_000, 4_000, false,
            capabilities = ProviderModelCapabilities(listOf("text")), defaultReasoningEffort = "")
        var deleted = false
        lateinit var runtime: FixtureRuntime
        runtime = FixtureRuntime(settingsRpc = { method, _ -> when (method) {
            "provider/list" -> RuntimeJson.encodeToJsonElement(ListProvidersResult(
                if (deleted) emptyList() else listOf(ProviderConfig("fixture-provider", "openai_chat",
                    baseURL = "https://model.example.test", apiKey = "", models = emptyMap())), "", defaults))
            "provider/delete" -> { deleted = true; runtime.close(); kotlinx.serialization.json.JsonNull }
            else -> null
        } })
        composeRule.openFixtureSettings(runtime)
        composeRule.settingsClick("模型与提供方")
        composeRule.awaitSettingsText("fixture-provider")
        composeRule.settingsClick("删除 fixture-provider")
        composeRule.settingsClick("删除", scroll = false)
        composeRule.awaitSettingsText(settingsUnconfirmed)
        composeRule.waitUntil(15_000) { runtime.openCount >= 2 && runtime.calls.count { it.method == "provider/list" } >= 2 }
        composeRule.awaitSettingsText("刷新核对")
        composeRule.onNodeWithText(settingsUnconfirmed).assertIsDisplayed()
        composeRule.settingsClick("刷新核对")
        composeRule.awaitSettingsText("还没有配置提供方")
        composeRule.onNodeWithText(settingsUnconfirmed).assertDoesNotExist()
        assertEquals(1, runtime.calls.count { it.method == "provider/delete" })
    }

}
