package cat.vaala.openvaala

import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.test.ext.junit.runners.AndroidJUnit4
import cat.vaala.openvaala.protocol.*
import kotlinx.serialization.json.*
import org.junit.Assert.*
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

@RunWith(AndroidJUnit4::class)
class ExecutorSettingsTest {
    @get:Rule val compose = createAndroidComposeRule<TestHostActivity>()

    @Test fun importTestSaveAndDeleteSSH() {
        val configured = linkedMapOf<String, ExecutorConfig>()
        val runtime = FixtureRuntime(settingsRpc = { method, params -> when (method) {
            "executor/list" -> RuntimeJson.encodeToJsonElement(ListExecutorsResult(executors = listOf(
                ExecutorDetails("local", ExecutorKind.Local, "serve 所在机器", "/work", pathStyle = PathStyle.Posix),
                ExecutorDetails("openvaala", ExecutorKind.Virtual, "内置执行环境", pathStyle = PathStyle.Posix),
                ExecutorDetails("memory", ExecutorKind.Memory, "内存执行环境", pathStyle = PathStyle.Posix),
                ExecutorDetails("scratch", ExecutorKind.Virtual, "运行时环境", pathStyle = PathStyle.Posix),
            ) + configured.values.map { ExecutorDetails(it.id, it.kind, it.description, it.workspaceDirectory, pathStyle = PathStyle.Posix) }))
            "executor/config/list" -> RuntimeJson.encodeToJsonElement(ListExecutorConfigsResult(configured.values.toList()))
            "executor/sshConfigHosts" -> RuntimeJson.encodeToJsonElement(ListSSHConfigHostsResult(listOf(
                SSHConfigHost("build-host", "build@builder.example.test:22", "~/.ssh/work-key"),
            )))
            "executor/test" -> {
                val test = RuntimeJson.decodeFromJsonElement<TestSSHExecutorParams>(params!!)
                when (test.workspaceDirectory) {
                    "/denied" -> throw FixtureSettingsFailure(-32603, "connection refused at sensitive.test")
                    "/timeout" -> throw FixtureSettingsFailure(-32603, "context deadline exceeded")
                }
                RuntimeJson.encodeToJsonElement(TestSSHExecutorResult("/srv/work"))
            }
            "executor/set" -> {
                val config = RuntimeJson.decodeFromJsonElement<SetExecutorParams>(params!!).executor
                configured[config.id] = config
                RuntimeJson.encodeToJsonElement(SetDefinitionsResult(null))
            }
            "executor/delete" -> {
                configured.remove(RuntimeJson.decodeFromJsonElement<DeleteExecutorParams>(params!!).executorID)
                RuntimeJson.encodeToJsonElement(SetDefinitionsResult(null))
            }
            else -> null
        } })
        compose.openFixtureSettings(runtime)
        compose.settingsClick("执行环境")
        compose.awaitSettingsText("scratch")
        compose.screenshotBothModes("settings-executors")
        for (id in listOf("local", "openvaala", "memory", "scratch")) {
            compose.onNodeWithText(id).assertHasNoClickAction()
            compose.onNodeWithText("删除 $id").assertDoesNotExist()
        }
        compose.settingsClick("新建 SSH", scroll = false)
        compose.editSettingsField("执行环境 ID", "remote-build")
        compose.editSettingsField("描述", "构建工作区")
        compose.settingsClick("从 SSH 配置选择主机")
        compose.awaitSettingsText("build-host")
        compose.screenshotBothModes("settings-ssh-hosts")
        compose.settingsClick("build-host")
        for ((path, result) in listOf(
            "relative" to "请输入远端绝对工作目录", "/work" to "测试用时", "/denied" to "SSH 连接被拒绝", "/timeout" to "SSH 连接超时",
        )) {
            compose.editSettingsField("远端工作目录", path)
            compose.onNodeWithText("测试用时", substring = true).assertDoesNotExist()
            compose.settingsClick("测试连接")
            compose.awaitSettingsText(result, substring = true)
            if (path == "/work" || path == "/denied") {
                compose.onNodeWithText(result, substring = true).performScrollTo()
                compose.screenshotBothModes(if (path == "/work") "settings-ssh-test-ok" else "settings-ssh-test-error")
            }
        }
        assertEquals(3, runtime.calls.count { it.method == "executor/test" })
        assertTrue(runtime.calls.none { it.method == "executor/set" })
        compose.onNodeWithText("sensitive.test", substring = true).assertDoesNotExist()
        compose.editSettingsField("远端工作目录", "/work")
        compose.settingsClick("保存", scroll = false)
        compose.awaitSettingsText("保存执行环境成功")
        assertEquals("build@builder.example.test:22", configured.getValue("remote-build").ssh?.address)
        compose.settingsClick("remote-build")
        compose.awaitSettingsText("编辑 SSH")
        compose.screenshotBothModes("settings-executor-edit")
        compose.onNodeWithText("执行环境 ID").assertIsNotEnabled()
        compose.onNodeWithContentDescription("返回").performClick()
        compose.settingsClick("删除 remote-build")
        compose.settingsClick("取消", scroll = false)
        assertTrue(runtime.calls.none { it.method == "executor/delete" })
        compose.settingsClick("删除 remote-build")
        compose.settingsClick("删除", scroll = false)
        compose.awaitSettingsText("删除执行环境成功")
        assertEquals(3, runtime.calls.count { it.method == "executor/config/list" })
        assertTrue(runtime.calls.none { it.method == "config/reload" })
    }
}
