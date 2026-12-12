package cat.vaala.openvaala

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.foundation.layout.padding
import androidx.compose.ui.unit.dp
import cat.vaala.openvaala.protocol.*
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch

// 分别读取并显示服务端 Hook、默认 Agent 技能和匹配对话的 MCP 状态。
@Composable
internal fun ExtensionSettings(server: SettingsServer, serverName: String, conversationId: ConversationID?, onBack: () -> Unit) {
    // 1. 独立启动各区域的读取与重试。
    BackHandler(onBack = onBack)
    val connection = server.connection
    val epoch = server.epoch
    val colors = LocalAppColors.current
    SettingsScaffold("Hooks 与 Skills", serverName, onBack) {
        ExtensionList("Hooks", "读取 Hooks", "没有已配置的 Hook", read = {
            connection.call(RuntimeMethods.hookList, EmptyParams, epoch).hooks.orEmpty().filterNotNull()
        }) { hook ->
            SettingsSectionTitle(hook.event.rawValue)
            hook.matcher?.takeIf(String::isNotBlank)?.let { Text(it, color = colors.secondaryInk) }
            hook.pluginName?.takeIf(String::isNotBlank)?.let { Text("插件：$it", color = colors.secondaryInk) }
            Text(hook.sourcePath, color = colors.secondaryInk)
            Text("超时 ${hook.timeoutSeconds} 秒", color = colors.secondaryInk)
        }
        ExtensionList("Skills", "读取 Skills", "没有可用的 Skill", "default Agent 在默认执行环境可用", read = {
            connection.call(RuntimeMethods.skillList, ListSkillsParams(agentName = "default", executorSettings = ExecutorSettings()), epoch).orEmpty()
        }) { skill ->
            SettingsSectionTitle(skill.name)
            Text(skill.description, color = colors.secondaryInk)
            Text(skill.executor, color = colors.secondaryInk)
            Text(skill.path, color = colors.secondaryInk)
        }
        // 2. 对话范围不可用时给出说明，不发送请求。
        if (conversationId == null) {
            Text("要查看 MCP 状态，请先打开所选服务器上的对话。", color = colors.secondaryInk)
        } else key(conversationId) {
            ExtensionList("当前对话的 MCP", "读取 MCP 状态", "此对话没有 MCP 连接", read = {
                connection.call(RuntimeMethods.mcpServerList, ConversationParams(conversationId), epoch).servers.orEmpty()
            }) { MCPStatusRow(it) }
        }
    }
}

// 显示一个只读区域的读取结果，失败时各自重试。
@Composable
private fun <T> ExtensionList(
    title: String, operation: String, emptyText: String, detail: String? = null,
    read: suspend () -> List<T>, row: @Composable (T) -> Unit,
) {
    // 1. 记录本区数据和重试轮次。
    val colors = LocalAppColors.current
    var rows by remember { mutableStateOf<List<T>?>(null) }
    var attempt by remember { mutableIntStateOf(0) }
    var failure by remember { mutableStateOf<String?>(null) }
    LaunchedEffect(attempt) {
        failure = null
        try { rows = read() }
        catch (error: CancellationException) { throw error }
        catch (error: Exception) { failure = settingsError(operation, error) }
    }
    // 2. 区分读取中、失败和空名单。
    SettingsSectionTitle(title, Modifier.padding(top = 8.dp))
    detail?.let { Text(it, color = colors.secondaryInk) }
    when {
        failure != null -> {
            Text(failure.orEmpty(), color = colors.danger)
            TextButton(onClick = { attempt++ }) { Text("重试 $title") }
        }
        rows == null -> Text("正在$operation", color = colors.secondaryInk)
        rows.orEmpty().isEmpty() -> Text(emptyText, color = colors.secondaryInk)
        else -> rows.orEmpty().forEach { item -> Column(verticalArrangement = Arrangement.spacedBy(4.dp)) { row(item) } }
    }
}

private data class ReloadFeedback(val message: String, val failed: Boolean)

// 请求 serve 重新载入配置文件并显示最近一次结果。
@Composable
internal fun ReloadConfiguration(server: SettingsServer, receipt: SettingsWriteReceipt) {
    // 1. 每次点击清除上一条结果，再发送一次重载请求。
    val scope = rememberCoroutineScope()
    val colors = LocalAppColors.current
    var busy by remember { mutableStateOf(false) }
    var feedback by remember { mutableStateOf<ReloadFeedback?>(null) }
    SettingsActionRow("重新加载配置") {
        if (!busy && !receipt.unconfirmed) {
            feedback = null
            busy = true
            scope.launch {
                try {
                    val result = receipt.receive { server.connection.call(RuntimeMethods.configReload, EmptyParams, server.epoch) }
                    feedback = ReloadFeedback(settingsWriteFeedback("重新加载配置", result), failed = false)
                } catch (error: CancellationException) { throw error }
                catch (error: Exception) {
                    if (!receipt.unconfirmed) feedback = ReloadFeedback(settingsError("重新加载配置", error), failed = true)
                }
                finally { busy = false }
            }
        }
    }
    // 2. 显示回执和启动时设置说明。
    if (busy) Text("正在重新加载配置", color = colors.secondaryInk)
    feedback?.let { Text(it.message, color = if (it.failed) colors.danger else colors.ink) }
    if (receipt.unconfirmed) {
        Text(settingsUnconfirmed, color = colors.danger)
        TextButton(onClick = receipt::acknowledge) { Text("已核对配置") }
    }
    Text("server.listen、server.token、server.conversation_idle_timeout、tools.max_image_kb 和 telemetry.* 只在启动时读取。修改后请管理员重启 serve。", color = colors.secondaryInk)
}
