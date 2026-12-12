package cat.vaala.openvaala

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.IconButton
import androidx.compose.material3.RadioButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import cat.vaala.openvaala.client.RuntimeConnectionException
import cat.vaala.openvaala.client.RuntimeConnection
import cat.vaala.openvaala.client.ServerProfile

private enum class SettingsSection(val title: String) {
    Providers("模型与提供方"), Agents("Agent"), Executors("执行环境"), Extensions("Hooks 与 Skills"),
}

internal data class SettingsServer(
    val profileId: String,
    val serverId: String,
    val connection: RuntimeConnection,
    val epoch: Long,
)

// 设置首页显示本机偏好，并独立选择服务器配置的目标。
@Composable
internal fun SettingsPage(
    library: ServerLibrary,
    openedRoute: ConversationRoute?,
    onBack: () -> Unit,
    onOpenServers: () -> Unit,
    onEditServer: (ServerProfile) -> Unit,
) {
    // 1. 从主画布推导初始档案，随后只修改本页选择。
    val colors = LocalAppColors.current
    var profileId by remember {
        mutableStateOf(library.lastRoute?.profileId ?: library.selectedProfileId)
    }
    val profile = library.profiles.firstOrNull { it.id == profileId } ?: library.profiles.firstOrNull()
    val status = profile?.let { library.getServerStatus(it.id) }
    var showsFonts by remember { mutableStateOf(false) }
    var showsServers by remember { mutableStateOf(false) }
    var section by remember(profile?.id) { mutableStateOf<SettingsSection?>(null) }
    val settingsServer = profile?.let {
        val connection = library.getConnection(it.id)
        val id = library.getServerId(it.id)
        val epoch = library.getConnectedEpoch(it.id)
        if (connection == null || id == null || epoch == null || status != ServerListStatus.Connected) null
        else SettingsServer(it.id, id, connection, epoch)
    }
    val writeReceipts = remember(profile?.id, profile?.let { library.getServerId(it.id) }) {
        SettingsWriteReceipts()
    }
    if (section != null && settingsServer != null) {
        key(settingsServer) {
            val back = { section = null }
            val receipt = writeReceipts.sections.getOrPut(section) { SettingsWriteReceipt() }
            when (section) {
                SettingsSection.Providers -> ProviderSettings(settingsServer, profile.displayName, receipt, back)
                SettingsSection.Agents -> AgentSettings(settingsServer, profile.displayName, receipt, back)
                SettingsSection.Executors -> ExecutorSettings(settingsServer, profile.displayName, receipt, back)
                SettingsSection.Extensions -> ExtensionSettings(settingsServer, profile.displayName,
                    openedRoute?.takeIf { it.profileId == settingsServer.profileId && it.serverId == settingsServer.serverId }
                        ?.conversationId?.takeIf(String::isNotBlank), back)
                null -> Unit
            }
        }
        return
    }
    BackHandler(onBack = onBack)

    // 2. 显示本机控件和目标连接状态。
    Column(Modifier.fillMaxSize().safeDrawingPadding().imePadding()) {
        SettingsHeader("设置", onBack)
        Column(
            Modifier.weight(1f).verticalScroll(rememberScrollState()).padding(horizontal = 20.dp, vertical = 12.dp),
            verticalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            SettingsSectionTitle("本机偏好")
            Text("外观", color = colors.secondaryInk, fontSize = 14.sp)
            for (mode in AppearanceMode.entries) {
                val isSelected = mode == library.appearanceMode
                Row(
                    Modifier.fillMaxWidth().heightIn(min = 48.dp).selectable(isSelected, role = Role.RadioButton) {
                        library.updateAppearanceMode(mode)
                    },
                    horizontalArrangement = Arrangement.spacedBy(12.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    RadioButton(isSelected, onClick = null)
                    Text(mode.title, color = colors.ink)
                }
            }
            SettingsActionRow("阅读字体", onClick = { showsFonts = true })

            SettingsSectionTitle("服务器配置", Modifier.padding(top = 16.dp))
            if (profile == null) {
                Text("还没有保存的服务器", color = colors.secondaryInk)
                TextButton(onClick = onOpenServers) { Text("管理服务器") }
            } else {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                        Text(profile.displayName, color = colors.ink, fontWeight = FontWeight.Medium)
                        Text(status?.title.orEmpty(), color = colors.secondaryInk, fontSize = 14.sp)
                    }
                    TextButton(onClick = { showsServers = true }, modifier = Modifier.heightIn(min = 48.dp)) {
                        Text("切换服务器")
                    }
                }
                if (settingsServer != null) SettingsSection.entries.forEach { target ->
                    SettingsActionRow(target.title) { section = target }
                }
                if (settingsServer != null) key(settingsServer) {
                    val receipt = writeReceipts.sections.getOrPut(null) { SettingsWriteReceipt() }
                    ReloadConfiguration(settingsServer, receipt)
                } else if (writeReceipts.sections.values.any { it.unconfirmed }) {
                    Text(settingsUnconfirmed, color = colors.danger)
                }
                if (status != ServerListStatus.Connected) {
                    TextButton(
                        onClick = { if (status?.editsCredentials == true) onEditServer(profile) else onOpenServers() },
                        modifier = Modifier.heightIn(min = 48.dp),
                    ) { Text(if (status?.editsCredentials == true) "编辑访问令牌" else "管理服务器") }
                }
            }
        }
    }

    // 3. 短选项沿用不透明半屏。
    if (showsFonts) {
        ReadingFontSheet(library.markdownFonts, library::updateMarkdownFonts, onDismiss = { showsFonts = false })
    }
    if (showsServers) {
        AppBottomSheet(onDismissRequest = { showsServers = false }, halfExpanded = true) {
            AppSheetHeader("切换设置服务器", leadingText = "取消", onLeading = { showsServers = false })
            Column(Modifier.weight(1f).verticalScroll(rememberScrollState()).padding(horizontal = 20.dp)) {
                for (candidate in library.profiles) {
                    val isSelected = candidate.id == profile?.id
                    Row(
                        Modifier.fillMaxWidth().heightIn(min = 64.dp).selectable(isSelected, role = Role.RadioButton) {
                            profileId = candidate.id
                            showsServers = false
                        },
                        horizontalArrangement = Arrangement.spacedBy(12.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        RadioButton(isSelected, onClick = null)
                        Column(Modifier.weight(1f)) {
                            Text(candidate.displayName, color = colors.ink)
                            Text(library.getServerStatus(candidate.id).title, color = colors.secondaryInk, fontSize = 14.sp)
                        }
                    }
                }
            }
        }
    }
}

// 显示全页标题、返回键与可选主操作。
@Composable
internal fun SettingsHeader(title: String, onBack: () -> Unit, action: @Composable (() -> Unit)? = null) {
    // 1. 布局返回、标题与主操作。
    val colors = LocalAppColors.current
    Row(Modifier.fillMaxWidth().heightIn(min = 56.dp).background(colors.canvas).padding(horizontal = 8.dp),
        verticalAlignment = Alignment.CenterVertically) {
        IconButton(onClick = onBack) { AppIcon(R.drawable.ic_arrow_back, "返回", tint = colors.ink) }
        Text(title, Modifier.weight(1f).padding(horizontal = 4.dp), color = colors.ink,
            fontSize = 22.sp, fontWeight = FontWeight.SemiBold)
        action?.invoke()
    }
}

// 显示设置分组名称。
@Composable
internal fun SettingsSectionTitle(title: String, modifier: Modifier = Modifier) {
    // 1. 显示名称。
    Text(title, modifier, color = LocalAppColors.current.ink, fontSize = 16.sp, fontWeight = FontWeight.SemiBold)
}

// 显示一行设置操作与补充说明。
@Composable
internal fun SettingsActionRow(title: String, detail: String? = null, onClick: () -> Unit) {
    // 1. 显示整行点击区与导航图标。
    val colors = LocalAppColors.current
    Row(Modifier.fillMaxWidth().heightIn(min = 48.dp).clickable(role = Role.Button, onClick = onClick),
        verticalAlignment = Alignment.CenterVertically) {
        Column(Modifier.weight(1f).padding(vertical = 6.dp)) {
            Text(title, color = colors.ink, fontWeight = FontWeight.Medium)
            detail?.let { Text(it, color = colors.secondaryInk, fontSize = 14.sp) }
        }
        AppIcon(R.drawable.ic_chevron_right, null, tint = colors.secondaryInk)
    }
}

internal fun String.isSettingsIdentifier() = matches(Regex("[A-Za-z0-9._-]+")) && this != "." && this != ".."

internal fun settingsWriteFeedback(operation: String, result: cat.vaala.openvaala.protocol.SetDefinitionsResult): String {
    val waiting = result.pendingConversationIDs.orEmpty().size
    return if (waiting == 0) "${operation}成功" else "${operation}成功。$waiting 个对话将在空闲后应用"
}

// 显示设置列表或编辑表单，标题栏与滚动内容分别避让键盘。
@Composable
internal fun SettingsScaffold(
    title: String, serverName: String, onBack: () -> Unit, action: @Composable (() -> Unit)? = null,
    content: @Composable () -> Unit,
) {
    // 1. 固定标题栏并显示可滚动的服务器内容。
    val colors = LocalAppColors.current
    Column(Modifier.fillMaxSize().safeDrawingPadding().imePadding()) {
        SettingsHeader(title, onBack, action)
        Column(Modifier.weight(1f).verticalScroll(rememberScrollState()).padding(20.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp)) {
            Text(serverName, color = colors.secondaryInk)
            Text("已连接", color = colors.secondaryInk, fontSize = 14.sp)
            content()
        }
    }
}

private class SettingsWriteReceipts {
    val sections = mutableMapOf<SettingsSection?, SettingsWriteReceipt>()
}

internal const val settingsUnconfirmed = "结果未确认，重新连接后核对"

// 记录一次写入是否缺少服务端回执，名单刷新后由用户清除提醒。
internal class SettingsWriteReceipt {
    var unconfirmed by mutableStateOf(false)
        private set

    suspend fun receive(request: suspend () -> cat.vaala.openvaala.protocol.SetDefinitionsResult): cat.vaala.openvaala.protocol.SetDefinitionsResult {
        // 1. 只在发送后失去回执时标记未确认。
        return try { request() }
        catch (error: kotlinx.coroutines.CancellationException) { unconfirmed = true; throw error }
        catch (error: RuntimeConnectionException.Unconfirmed) { unconfirmed = true; throw error }
        catch (error: RuntimeConnectionException.InvalidResponse) { unconfirmed = true; throw error }
    }

    fun acknowledge() { unconfirmed = false }
}
