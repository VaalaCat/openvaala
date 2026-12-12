package cat.vaala.openvaala

import androidx.compose.runtime.collectAsState
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import cat.vaala.openvaala.protocol.TerminalItem

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.IconButton
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.PathEffect
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import cat.vaala.openvaala.client.ConversationScreen
import cat.vaala.openvaala.client.ConversationSync
import cat.vaala.openvaala.client.ConversationSyncState
import cat.vaala.openvaala.client.RuntimeConnection
import cat.vaala.openvaala.protocol.ContextUsage
import cat.vaala.openvaala.protocol.ContextUsageSource
import cat.vaala.openvaala.protocol.ConversationParams
import cat.vaala.openvaala.protocol.ExecutorDetails
import cat.vaala.openvaala.protocol.ExecutorSettings
import cat.vaala.openvaala.protocol.ListExecutorsParams
import cat.vaala.openvaala.protocol.ListSkillsParams
import cat.vaala.openvaala.protocol.MCPServerInfo
import cat.vaala.openvaala.protocol.RuntimeMethods
import cat.vaala.openvaala.protocol.SessionContextUsage
import cat.vaala.openvaala.protocol.SessionID
import cat.vaala.openvaala.protocol.SkillInfo
import java.text.NumberFormat
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch

// ContextUsageRing 绘制上下文占用；未测量时显示虚线环。
@Composable
fun ContextUsageRing(usage: ContextUsage?, modifier: Modifier = Modifier) {
    // 1. 按占用率确定颜色；虚线环不绘制进度弧。
    val colors = LocalAppColors.current
    val ratio = contextUsageRatio(usage)
    val arc = when {
        ratio == null -> colors.disabledInk
        ratio >= 0.9 -> colors.danger
        ratio >= 0.7 -> colors.warning
        else -> colors.ink
    }
    Canvas(modifier) {
        val weight = (size.minDimension / 10f).coerceIn(1.5.dp.toPx(), 5.dp.toPx())
        val radius = (size.minDimension - weight) / 2f
        if (ratio == null) {
            val dash = size.minDimension / 9f
            drawCircle(arc, radius = radius, style = Stroke(weight, pathEffect = PathEffect.dashPathEffect(floatArrayOf(dash, dash))))
        } else {
            drawCircle(colors.hairline, radius = radius, style = Stroke(weight))
            drawArc(
                arc, -90f, 360f * ratio.coerceIn(0.0, 1.0).toFloat(), false,
                topLeft = Offset(center.x - radius, center.y - radius),
                size = Size(radius * 2, radius * 2),
                style = Stroke(weight, cap = StrokeCap.Round),
            )
        }
    }
}

// ContextUsageSheet 展示当前占用与最近一次模型请求；可刷新、压缩根会话上下文。
@Composable
fun ContextUsageSheet(screen: ConversationScreen, sync: ConversationSync, onDismiss: () -> Unit) {
    val colors = LocalAppColors.current
    val scope = rememberCoroutineScope()
    val sessionId = screen.sessionId
    val sessionInfo = screen.sessions[sessionId]
    val canCompact = sessionId != null && sessionId == screen.rootSessionId
    var usage by remember(sessionId) { mutableStateOf<SessionContextUsage?>(null) }
    var refresh by remember(sessionId) { mutableIntStateOf(0) }
    var refreshing by remember(sessionId) { mutableStateOf(false) }
    var compacting by remember(sessionId) { mutableStateOf(false) }
    var submitted by remember(sessionId) { mutableStateOf(false) }
    var refreshError by remember(sessionId) { mutableStateOf<String?>(null) }
    var compactError by remember(sessionId) { mutableStateOf<String?>(null) }

    // 1. 打开或刷新时读取明细；请求失败仍显示订阅里的占用估算。
    LaunchedEffect(sync, sessionId, refresh) {
        if (sessionId == null) return@LaunchedEffect
        refreshing = true
        refreshError = null
        try {
            usage = sync.getContextUsage(sessionId)
        } catch (error: CancellationException) {
            throw error
        } catch (error: Exception) {
            refreshError = error.message ?: "无法刷新上下文"
        } finally {
            refreshing = false
        }
    }
    val next = usage?.nextRequest ?: sessionInfo?.context
    val ratio = contextUsageRatio(next)
    val numbers = remember { NumberFormat.getIntegerInstance() }

    // 2. 展示占用和请求分项，压缩按钮只接受已同步的根会话。
    AppBottomSheet(onDismissRequest = onDismiss) {
        AppSheetHeader("上下文用量", trailingText = "完成", onTrailing = onDismiss)
        Column(
            Modifier.fillMaxWidth().testTag("context-sheet").verticalScroll(rememberScrollState()).padding(20.dp),
            verticalArrangement = Arrangement.spacedBy(16.dp),
        ) {
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(16.dp), verticalAlignment = Alignment.CenterVertically) {
                ContextUsageRing(next, Modifier.size(56.dp))
                Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                    Text(
                        when {
                            ratio != null -> "${(ratio * 100).toInt()}%"
                            next != null && next.source != ContextUsageSource.Unknown -> "${numbers.format(next.tokens)} tokens"
                            else -> "尚未测量"
                        },
                        fontSize = if (ratio != null) 27.sp else 17.sp, fontWeight = FontWeight.SemiBold,
                    )
                    val source = when (next?.source) {
                        ContextUsageSource.Actual -> "实测"
                        ContextUsageSource.Estimated -> "估算"
                        else -> "未知"
                    }
                    Text("来源：$source", color = colors.secondaryInk, fontSize = 13.sp)
                }
                IconButton(onClick = { refresh++ }, enabled = !refreshing && sessionId != null) {
                    if (refreshing) CircularProgressIndicator(Modifier.size(18.dp), strokeWidth = 2.dp, color = colors.ink)
                    else AppIcon(R.drawable.ic_refresh, "刷新上下文", Modifier.size(20.dp),
                        tint = if (sessionId == null) colors.disabledInk else colors.ink)
                }
            }
            if (next != null && next.source != ContextUsageSource.Unknown) {
                Column(verticalArrangement = Arrangement.spacedBy(5.dp)) {
                    SheetValue("已用", numbers.format(next.tokens))
                    if (next.window > 0) SheetValue("窗口", numbers.format(next.window))
                    usage?.let { details ->
                        if (details.thresholdTokens > 0) SheetValue("压缩阈值", numbers.format(details.thresholdTokens))
                        if (details.systemTokens > 0) SheetValue("系统提示", numbers.format(details.systemTokens))
                        if (details.toolTokens > 0) SheetValue("工具定义", numbers.format(details.toolTokens))
                    }
                }
            }
            usage?.lastRequest?.let { last ->
                HorizontalDivider(color = colors.hairline)
                Column(verticalArrangement = Arrangement.spacedBy(5.dp)) {
                    Text("最近一次请求", fontSize = 15.sp, fontWeight = FontWeight.SemiBold)
                    SheetValue("模型", last.model.modelID)
                    SheetValue("输入", numbers.format(last.usage.input))
                    SheetValue("缓存读取", numbers.format(last.usage.cacheRead))
                    SheetValue("输出", numbers.format(last.usage.output))
                }
            }
            Column {
                Button(
                    onClick = {
                        compacting = true
                        compactError = null
                        scope.launch {
                            try {
                                sync.compactContext()
                                submitted = true
                            } catch (error: CancellationException) {
                                throw error
                            } catch (error: Exception) {
                                compactError = error.message ?: "无法压缩上下文"
                            } finally {
                                compacting = false
                            }
                        }
                    },
                    modifier = Modifier.fillMaxWidth().testTag("compact-context"),
                    enabled = canCompact && screen.state == ConversationSyncState.Synced && !compacting && !submitted,
                ) { Text(if (compacting) "正在请求压缩" else if (submitted) "已请求压缩" else "压缩上下文") }
                if (!canCompact) Text("仅主会话支持压缩上下文", color = colors.secondaryInk, fontSize = 13.sp)
            }
            for (error in listOfNotNull(refreshError, compactError)) Text(error, color = colors.danger, fontSize = 13.sp)
        }
    }
}

// ConversationSettingsSheet 自动保存执行环境和工作目录，并列出对话使用的 MCP 与技能。
@Composable
fun ConversationSettingsSheet(
    screen: ConversationScreen,
    sync: ConversationSync,
    connection: RuntimeConnection,
    onDismiss: () -> Unit,
) {
    val colors = LocalAppColors.current
    val scope = rememberCoroutineScope()
    val conversationId = screen.conversationId
    val settings = screen.conversation?.executorSettings
    var executors by remember(conversationId) { mutableStateOf<List<ExecutorDetails>?>(null) }
    var mcpServers by remember(conversationId) { mutableStateOf<List<MCPServerInfo>?>(null) }
    var skills by remember(conversationId) { mutableStateOf<List<SkillInfo>?>(null) }
    var executorsError by remember(conversationId) { mutableStateOf<String?>(null) }
    var mcpError by remember(conversationId) { mutableStateOf<String?>(null) }
    var skillsError by remember(conversationId) { mutableStateOf<String?>(null) }
    var saveError by remember(conversationId) { mutableStateOf<String?>(null) }
    var saving by remember(conversationId) { mutableStateOf(false) }
    var choosingExecutor by remember { mutableStateOf(false) }
    var choosingDirectory by remember { mutableStateOf(false) }

    // 1. 分别加载可选执行环境、MCP 状态和技能。
    LaunchedEffect(connection, conversationId) {
        try {
            executors = connection.call(RuntimeMethods.executorList, ListExecutorsParams()).executors.orEmpty()
        } catch (error: CancellationException) {
            throw error
        } catch (error: Exception) {
            executorsError = error.message ?: "无法获取执行环境"
        }
    }
    LaunchedEffect(connection, conversationId, settings) {
        mcpError = null
        try {
            mcpServers = connection.call(RuntimeMethods.mcpServerList, ConversationParams(conversationId)).servers.orEmpty()
        } catch (error: CancellationException) {
            throw error
        } catch (error: Exception) {
            mcpError = settingsError("读取 MCP 状态", error)
        }
    }
    LaunchedEffect(connection, conversationId, settings) {
        skillsError = null
        try {
            skills = connection.call(RuntimeMethods.skillList, ListSkillsParams(conversationID = conversationId)).orEmpty()
        } catch (error: CancellationException) {
            throw error
        } catch (error: Exception) {
            skillsError = error.message ?: "无法获取技能"
        }
    }
    val location = executors?.let { WorkLocation.create(it, settings, emptyList()) }
    val executorId = location?.executorId.orEmpty()
    val executorIds = location?.executors.orEmpty().map { it.id }
    val available = settings?.executorIDs?.toSet() ?: executorIds.toSet()

    // 2. 提交完整设置；显示服务端返回的值，不先改动开关或目录。
    fun save(newSettings: ExecutorSettings) {
        if (saving || settings == newSettings) return
        saving = true
        saveError = null
        scope.launch {
            try {
                sync.setExecutorSettings(newSettings)
            } catch (error: CancellationException) {
                throw error
            } catch (error: Exception) {
                saveError = error.message ?: "无法保存执行环境"
            } finally {
                saving = false
            }
        }
    }

    // 3. 在目录选择和对话设置之间切换，始终只显示一个弹窗。
    if (choosingDirectory && location != null && settings != null) {
        WorkLocationSheet(
            connection = connection,
            executorId = executorId,
            baseDirectory = location.baseDirectory,
            initialPath = location.confirmedDirectory ?: location.rootDirectory.orEmpty(),
            recentProjects = emptyList(),
            recentDirectories = emptyList(),
            onChoose = { path ->
                choosingDirectory = false
                save(settings.copy(workspaceDirectories = settings.workspaceDirectories.orEmpty() + (executorId to path)))
            },
            onDismiss = { choosingDirectory = false },
        )
        return
    }

    AppBottomSheet(onDismissRequest = { if (!saving) onDismiss() }) {
        AppSheetHeader("对话设置", trailingText = "完成", onTrailing = onDismiss, trailingEnabled = !saving)
        Column(
            Modifier.fillMaxWidth().testTag("conversation-settings").verticalScroll(rememberScrollState()).padding(20.dp),
            verticalArrangement = Arrangement.spacedBy(16.dp),
        ) {
            saveError?.let { Text(it, color = colors.danger, fontSize = 13.sp) }
            Column {
                SheetSectionTitle("执行环境")
                when {
                    executorsError != null -> Text(executorsError.orEmpty(), color = colors.danger, fontSize = 13.sp)
                    location == null || settings == null -> CircularProgressIndicator(Modifier.size(22.dp), color = colors.ink)
                    executorIds.isEmpty() -> Text("没有可用执行环境", color = colors.secondaryInk)
                    else -> {
                        Row(
                            Modifier.fillMaxWidth().heightIn(min = 48.dp)
                                .clickable(enabled = !saving, onClick = { choosingExecutor = true })
                                .testTag("settings-executor"),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            Text("默认执行环境", Modifier.weight(1f), fontSize = 15.sp)
                            Text(executorId, color = colors.secondaryInk, fontSize = 14.sp)
                            AppIcon(R.drawable.ic_chevron_down, null, Modifier.padding(start = 6.dp).size(18.dp), colors.secondaryInk)
                            DropdownMenu(expanded = choosingExecutor, onDismissRequest = { choosingExecutor = false }) {
                                for (id in executorIds) {
                                    DropdownMenuItem(text = { Text(id) }, onClick = {
                                        choosingExecutor = false
                                        if (id != executorId) {
                                            val enabledIds = (available + id + executorId).toList()
                                            save(settings.copy(defaultExecutorID = id, executorIDs = enabledIds.takeUnless { it.containsAll(executorIds) }))
                                        }
                                    })
                                }
                            }
                        }
                        HorizontalDivider(color = colors.hairline)
                        Row(
                            Modifier.fillMaxWidth().heightIn(min = 52.dp)
                                .clickable(enabled = !saving, onClick = { choosingDirectory = true })
                                .testTag("settings-directory").padding(vertical = 8.dp),
                            horizontalArrangement = Arrangement.spacedBy(12.dp),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
                                Text("工作目录", fontSize = 15.sp)
                                Text(location.confirmedDirectory ?: location.rootDirectory ?: "使用默认目录", color = colors.secondaryInk, fontSize = 13.sp)
                            }
                            AppIcon(R.drawable.ic_chevron_right, null, Modifier.size(18.dp), colors.secondaryInk)
                        }
                    }
                }
            }
            if (settings != null && executorIds.isNotEmpty()) {
                Column {
                    SheetSectionTitle("可用执行环境")
                    for (id in executorIds) {
                        Row(Modifier.fillMaxWidth().heightIn(min = 48.dp), verticalAlignment = Alignment.CenterVertically) {
                            Text(id, Modifier.weight(1f), fontSize = 15.sp)
                            if (id == executorId) {
                                AppIcon(R.drawable.ic_lock, null, Modifier.padding(end = 4.dp).size(18.dp), colors.secondaryInk)
                                Text("默认必选", color = colors.secondaryInk, fontSize = 13.sp)
                            } else {
                                Switch(checked = id in available, enabled = !saving, colors = appSwitchColors(), onCheckedChange = { enabled ->
                                    val ids = (if (enabled) available + id else available - id) + executorId
                                    save(settings.copy(executorIDs = ids.toList().takeUnless { it.containsAll(executorIds) }))
                                })
                            }
                        }
                    }
                }
            }
            HorizontalDivider(color = colors.hairline)
            Column(verticalArrangement = Arrangement.spacedBy(5.dp)) {
                SheetSectionTitle("MCP")
                when {
                    mcpError != null -> Text(mcpError.orEmpty(), color = colors.danger, fontSize = 13.sp)
                    mcpServers == null -> Text("正在读取 MCP 状态", color = colors.secondaryInk, fontSize = 13.sp)
                    mcpServers.orEmpty().isEmpty() -> Text("此对话没有 MCP 连接", color = colors.secondaryInk, fontSize = 13.sp)
                    else -> mcpServers.orEmpty().forEach { MCPStatusRow(it) }
                }
            }
            Column(verticalArrangement = Arrangement.spacedBy(5.dp)) {
                SheetSectionTitle("技能")
                when {
                    skillsError != null -> Text(skillsError.orEmpty(), color = colors.danger, fontSize = 13.sp)
                    skills == null -> Text("正在读取技能", color = colors.secondaryInk, fontSize = 13.sp)
                    skills.orEmpty().isEmpty() -> Text("此对话没有可用技能", color = colors.secondaryInk, fontSize = 13.sp)
                    else -> for (skill in skills.orEmpty()) {
                        Text(skill.name, fontSize = 15.sp, fontWeight = FontWeight.Medium)
                        Text(skill.description, color = colors.secondaryInk, fontSize = 13.sp)
                    }
                }
            }
        }
    }
}

// WorkspaceSheet 展示主对话、子会话树、旁支与远端终端。
@Composable
internal fun WorkspaceSheet(
    screen: ConversationScreen,
    sync: ConversationSync,
    workspace: ConversationWorkspaceItems,
    selected: WorkspaceDestination?,
    running: List<TerminalItem>,
    onSelect: (WorkspaceDestination?) -> Unit,
    onCloseSide: (SideConversation) -> Unit,
    onCloseTerminal: (WorkspaceTerminal) -> Unit,
    onNewSide: () -> Unit,
    onDismiss: () -> Unit,
) {
    val colors = LocalAppColors.current
    val scope = rememberCoroutineScope()
    var expandedBackground by remember { mutableStateOf(false) }
    var updatingSessionId by remember { mutableStateOf<SessionID?>(null) }
    var errorMessage by remember { mutableStateOf<String?>(null) }
    var detachingSessionId by remember { mutableStateOf<SessionID?>(null) }

    // 1. 按父会话组织记录、保留同一分支的缩进并移除已拆出的会话。
    val sessionsByParent = screen.sessions.values.filter { it.session.detachedConversationID == null }
        .groupBy { it.session.parentSessionID }
    val hasBackground = sessionsByParent.values.flatten().any { it.session.background == true }

    fun update(sessionId: SessionID, action: suspend () -> Unit) {
        if (updatingSessionId != null) return
        updatingSessionId = sessionId
        errorMessage = null
        scope.launch {
            try {
                action()
            } catch (error: CancellationException) {
                throw error
            } catch (error: Exception) {
                errorMessage = error.message ?: "无法更新会话"
            } finally {
                updatingSessionId = null
            }
        }
    }

    // 2. 固定顶栏和新建操作，中间滚动主对话及工作区资源。
    AppBottomSheet(onDismissRequest = { if (updatingSessionId == null) onDismiss() }, halfExpanded = true) {
        AppSheetHeader("工作区", trailingText = "完成", onTrailing = onDismiss, trailingEnabled = updatingSessionId == null)
        Column(Modifier.fillMaxWidth().weight(1f).testTag("workspace-sheet").verticalScroll(rememberScrollState()).padding(horizontal = 20.dp)) {
            WorkspaceRow("主对话", screen.title.ifEmpty { workspace.route.title }, R.drawable.ic_description,
                selected == null, onClick = { onSelect(null) })
            errorMessage?.let { Text(it, color = colors.danger, fontSize = 13.sp) }
            fun appendBranch(parentId: SessionID, depth: Int): List<Pair<SessionID, Int>> =
                sessionsByParent[parentId].orEmpty().flatMap { entry ->
                    val session = entry.session
                    if (!expandedBackground && session.background == true) emptyList()
                    else listOf(session.id to depth) + appendBranch(session.id, depth + 1)
                }
            val entries = screen.rootSessionId?.let { appendBranch(it, 0) }.orEmpty()
            for ((sessionId, depth) in entries) {
                val entry = screen.sessions.getValue(sessionId)
                val session = entry.session
                val title = session.taskName ?: session.agentName
                Row(
                    Modifier.fillMaxWidth().padding(start = (depth.coerceAtMost(5) * 16).dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Row(
                        Modifier.weight(1f).heightIn(min = 48.dp)
                            .clickable(enabled = updatingSessionId == null, onClick = { onSelect(WorkspaceDestination.SubSession(sessionId)) })
                            .semantics { this.selected = selected == WorkspaceDestination.SubSession(sessionId) }
                            .testTag("sub-session-$sessionId").padding(vertical = 8.dp),
                        horizontalArrangement = Arrangement.spacedBy(10.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        AppIcon(if (depth == 0) R.drawable.ic_auto_awesome else R.drawable.ic_subdirectory_arrow_right,
                            null, Modifier.size(18.dp), colors.secondaryInk)
                        Column(verticalArrangement = Arrangement.spacedBy(3.dp)) {
                            Text(title, fontSize = 15.sp, lineHeight = 18.sp, fontWeight = FontWeight.Medium, maxLines = 1, overflow = TextOverflow.Ellipsis)
                            Text(sessionStatusLabel(entry.state.rawValue), color = colors.secondaryInk, fontSize = 13.sp, lineHeight = 16.sp)
                        }
                    }
                    if (selected == WorkspaceDestination.SubSession(sessionId)) {
                        AppIcon(R.drawable.ic_check, "已选中", Modifier.size(18.dp), tint = colors.ink)
                    }
                    if (session.external != null) {
                        IconButton(onClick = { update(sessionId) { sync.reload(sessionId) } }, enabled = updatingSessionId == null) {
                            AppIcon(R.drawable.ic_refresh, "重新加载 $title", Modifier.size(19.dp),
                                tint = if (updatingSessionId == null) colors.secondaryInk else colors.disabledInk)
                        }
                        IconButton(onClick = { detachingSessionId = sessionId }, enabled = updatingSessionId == null) {
                            AppIcon(R.drawable.ic_open_in_new, "拆出 $title", Modifier.size(19.dp),
                                tint = if (updatingSessionId == null) colors.secondaryInk else colors.disabledInk)
                        }
                    }
                }
            }
            if (hasBackground) {
                TextButton(onClick = { expandedBackground = !expandedBackground }) {
                    Text(if (expandedBackground) "收起后台会话" else "展开后台会话")
                    AppIcon(R.drawable.ic_chevron_down, null, Modifier.padding(start = 6.dp).size(16.dp), tint = colors.ink)
                }
            }
            for (side in workspace.sides) {
                val target = WorkspaceDestination.Side(side.id)
                WorkspaceRow(side.title.ifEmpty { "问个旁支问题" }, "旁支", R.drawable.ic_call_split,
                    selected == target, onClick = { onSelect(target) }, onClose = { onCloseSide(side) })
            }
            val openedIDs = mutableSetOf<String>()
            for (terminal in workspace.terminals) {
                val state by terminal.display.session.screen.collectAsState()
                (state.terminalID ?: terminal.remoteID)?.let(openedIDs::add)
                val target = WorkspaceDestination.Terminal(terminal.id)
                WorkspaceRow((state.directory ?: terminal.directory).ifEmpty { "终端" }, state.executorID ?: terminal.executor,
                    R.drawable.ic_terminal, selected == target, onClick = { onSelect(target) }, onClose = { onCloseTerminal(terminal) })
            }
            for (remote in running.filterNot { it.terminalID in openedIDs || it.terminalID in workspace.closedTerminalIDs }) {
                WorkspaceRow(remote.directory.ifEmpty { "终端" }, remote.executorID, R.drawable.ic_terminal, false,
                    onClick = { onSelect(WorkspaceDestination.Terminal(workspace.openTerminal(remote).id)) })
            }
        }
        HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)
        Row(
            Modifier.fillMaxWidth().padding(horizontal = 20.dp, vertical = 4.dp),
            horizontalArrangement = Arrangement.spacedBy(8.dp, Alignment.CenterHorizontally),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            TextButton(onClick = { onSelect(WorkspaceDestination.Terminal(workspace.openTerminal().id)) },
                enabled = screen.conversation != null, modifier = Modifier.heightIn(min = 48.dp)) { Text("新建终端") }
            TextButton(onClick = onNewSide, modifier = Modifier.heightIn(min = 48.dp),
                enabled = !workspace.isOpeningSide && canOpenSideConversation(screen, workspace.route.archived == true)) { Text("新建旁支") }
        }
    }
    // 3. 确认后将指定会话拆成可独立访问的新对话。
    detachingSessionId?.let { sessionId ->
        androidx.compose.material3.AlertDialog(
            onDismissRequest = { detachingSessionId = null },
            title = { Text("拆出子会话？") },
            text = { Text("该会话会成为独立对话，不再显示在此子会话树中。") },
            dismissButton = { TextButton(onClick = { detachingSessionId = null }) { Text("取消") } },
            confirmButton = { TextButton(onClick = {
                detachingSessionId = null
                update(sessionId) { sync.detachSession(sessionId) }
            }) { Text("拆出") } },
        )
    }
}

@Composable
private fun WorkspaceRow(title: String, detail: String, icon: Int, isSelected: Boolean,
    onClick: () -> Unit, onClose: (() -> Unit)? = null) {
    val colors = LocalAppColors.current
    // 1. 选择与关闭有独立的点击区域。
    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
        Row(Modifier.weight(1f).heightIn(min = 48.dp).clickable(onClick = onClick)
            .semantics { selected = isSelected }.padding(vertical = 6.dp),
            horizontalArrangement = Arrangement.spacedBy(10.dp), verticalAlignment = Alignment.CenterVertically) {
            AppIcon(icon, null, Modifier.size(18.dp), colors.secondaryInk)
            Column(Modifier.weight(1f)) {
                Text(title, color = colors.ink, fontSize = 15.sp, lineHeight = 18.sp, maxLines = 1, overflow = TextOverflow.Ellipsis)
                if (detail.isNotBlank()) Text(detail, color = colors.secondaryInk, fontSize = 13.sp, lineHeight = 16.sp, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
            if (isSelected) AppIcon(R.drawable.ic_check, "已选中", Modifier.size(18.dp), colors.ink)
        }
        if (onClose != null) IconButton(onClick = onClose) { AppIcon(R.drawable.ic_close, "关闭 $title", Modifier.size(18.dp), colors.secondaryInk) }
    }
}

private fun contextUsageRatio(usage: ContextUsage?): Double? =
    usage?.takeIf { it.source != ContextUsageSource.Unknown && it.window > 0 }?.let { it.tokens.toDouble() / it.window }

@Composable
private fun SheetSectionTitle(label: String) {
    Text(label, Modifier.padding(bottom = 6.dp), fontSize = 15.sp, fontWeight = FontWeight.SemiBold)
}

@Composable
private fun SheetValue(label: String, value: String) {
    val colors = LocalAppColors.current
    Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(12.dp), verticalAlignment = Alignment.CenterVertically) {
        Text(label, Modifier.weight(1f), color = colors.secondaryInk, fontSize = 13.sp)
        Text(value, color = colors.ink, fontSize = 13.sp)
    }
}

// 显示一条对话 MCP 连接及其执行环境、要求和工具数。
@Composable
internal fun MCPStatusRow(server: MCPServerInfo) {
    // 1. 渲染只读连接信息。
    val colors = LocalAppColors.current
    val status = when (server.state.rawValue) {
        "connected" -> "已连接"
        "connecting" -> "连接中"
        "failed" -> "连接失败"
        "disconnected" -> "未连接"
        else -> "状态未知"
    }
    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
        SheetValue(server.serverID, status)
        Text(server.executorID, color = colors.secondaryInk, fontSize = 13.sp)
        Text(if (server.required) "必需" else "可选", color = colors.secondaryInk, fontSize = 13.sp)
        Text("${server.tools.orEmpty().size} 个工具", color = colors.secondaryInk, fontSize = 13.sp)
    }
}
