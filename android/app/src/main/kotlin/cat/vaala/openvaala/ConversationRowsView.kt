package cat.vaala.openvaala

import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.IntrinsicSize
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import cat.vaala.openvaala.client.ConversationMessageRow
import cat.vaala.openvaala.client.ConversationRowMember
import cat.vaala.openvaala.client.ConversationScreen
import cat.vaala.openvaala.client.ViewItem
import cat.vaala.openvaala.protocol.Content
import cat.vaala.openvaala.protocol.ReferenceContent
import cat.vaala.openvaala.protocol.ConversationID
import cat.vaala.openvaala.protocol.IdentityKind
import cat.vaala.openvaala.protocol.Item
import cat.vaala.openvaala.protocol.ItemID
import cat.vaala.openvaala.protocol.ItemKind
import cat.vaala.openvaala.protocol.Message
import cat.vaala.openvaala.protocol.ReasoningStatus
import cat.vaala.openvaala.protocol.SessionID
import cat.vaala.openvaala.protocol.TurnID
import cat.vaala.openvaala.protocol.TurnStatus
import cat.vaala.openvaala.tools.ToolCard
import cat.vaala.openvaala.tools.ToolCardPresentation
import cat.vaala.openvaala.tools.ToolCardStatus
import cat.vaala.openvaala.tools.ToolCardView
import cat.vaala.openvaala.tools.ToolKind
import cat.vaala.openvaala.tools.ToolStatusBadge
import java.util.Locale

// TimelineActions 汇总时间线行可以触发的所有用户交互，避免把同步对象层层向下透传。
interface TimelineActions {
    fun copy(text: String)
    fun openImages(images: List<ImageSource>, index: Int)
    fun openSession(id: SessionID)
    fun rewind(beforeTurnId: TurnID)
    fun fork(itemId: ItemID, crossAgent: Boolean)
    fun loadEarlier()
    fun openConversation(id: ConversationID) {}
}

// ConversationRowItemView 按成员种类渲染用户气泡、助手 Markdown、子 Agent 来信、工具卡及系统记录。
@Composable
fun ConversationRowItemView(
    member: ConversationRowMember,
    screen: ConversationScreen,
    actions: TimelineActions,
    isReadOnly: Boolean,
    isArchived: Boolean,
    toolPresentation: ToolCardPresentation? = null,
) {
    val colors = LocalAppColors.current
    val view = member.view
    when (val item = view.item) {
        is Item.Message -> {
            val message = item.payload ?: return
            val isUser = message.from?.kind == IdentityKind.User
            if (isUser) {
                UserMessageBubble(
                    view = view,
                    message = message,
                    actions = actions,
                    canMutate = !isReadOnly && !isArchived,
                )
            } else if (message.agentSender != null || message.subagentNotification != null) {
                AgentMessageCard(
                    message = message,
                    screen = screen,
                    isStreaming = view.isStreaming,
                    isReadOnly = isReadOnly,
                    actions = actions,
                )
            } else {
                AssistantMessageView(
                    view = view,
                    message = message,
                    actions = actions,
                    canMutate = !isReadOnly && !isArchived,
                )
            }
        }
        is Item.Reasoning -> {
            val reasoning = item.payload ?: return
            val text = listOfNotNull(
                reasoning.summary?.joinToString("\n\n")?.ifEmpty { null },
                reasoning.content?.joinToString("")?.ifEmpty { null },
            ).joinToString("\n\n")
            if (text.isNotEmpty()) {
                val label = when {
                    reasoning.status == ReasoningStatus.Interrupted -> "思考已中断"
                    view.isStreaming -> "正在思考"
                    else -> "思考"
                }
                CompactInlineDisclosure(
                    title = label,
                    iconRes = R.drawable.ic_psychology,
                    tag = "reasoning-${view.id}",
                ) {
                    MarkdownMessage(text = text, isStreaming = view.isStreaming)
                }
            }
        }
        is Item.ToolCall, is Item.ToolResult -> {
            if (toolPresentation != null) {
                ToolCardView(
                    tool = toolPresentation,
                    actions = actions,
                    sessions = screen.sessions,
                    onOpenConversation = actions::openConversation,
                )
            } else {
                val callId = (item as? Item.ToolCall)?.payload?.callID
                ToolCard(
                    call = view,
                    result = member.result,
                    progress = callId?.let { screen.toolProgress[it] },
                    actions = actions,
                    sessions = screen.sessions,
                    isTurnRunning = screen.turns[view.turnId]?.status == TurnStatus.Running,
                    defaultExecutor = screen.conversation?.executorSettings?.defaultExecutorID ?: "local",
                    onOpenConversation = actions::openConversation,
                )
            }
        }
        is Item.ContextSummary -> {
            val summary = item.payload ?: return
            CompactInlineDisclosure("上下文摘要", R.drawable.ic_archive, "context-summary-${view.id}") {
                MarkdownMessage(text = summary.text, isStreaming = false)
            }
        }
        is Item.EncryptedReasoningRejected -> RecordInlineRow(encryptedReasoningRejectedNotice, null, R.drawable.ic_refresh)
        is Item.ModelChange -> {
            val change = item.payload ?: return
            RecordInlineRow(
                title = "已切换模型",
                detail = "${change.previousModel.modelID} → ${change.model.modelID}",
                iconRes = R.drawable.ic_swap_horiz,
            )
        }
        is Item.ExecutorsChange -> {
            val change = item.payload ?: return
            CompactInlineDisclosure("执行环境变更", R.drawable.ic_computer, "executors-change-${view.id}") {
                change.executors.orEmpty().forEach { exec ->
                    Text(
                        text = "${exec.id} ${exec.workspaceDirectory}",
                        color = colors.secondaryInk,
                        fontSize = 12.5.sp,
                    )
                }
            }
        }
        is Item.HookRun -> {
            val run = item.payload ?: return
            CompactInlineDisclosure("Hook ${run.event.rawValue}", R.drawable.ic_bolt, "hook-run-${view.id}") {
                val statusLabel = when (run.status.rawValue) {
                    "running" -> "运行中"
                    "blocked" -> "已拦截"
                    "stopped" -> "已停止"
                    "failed" -> "失败"
                    else -> run.status.rawValue
                }
                RecordFact("状态", statusLabel)
                run.completedAt?.let { done -> RecordFact("耗时", durationLabel(done - run.startedAt)) }
                RecordFact("执行环境", run.executorID)
                RecordFact("定义位置", run.sourcePath)
                RecordFact("处理器", run.handler)
                RecordFact("拦截原因", run.blockReason)
                RecordFact("停止原因", run.stopReason)
                RecordFact("提示", run.systemMessage)
                RecordFact("出错原因", run.errorMessage)
            }
        }
        is Item.ModelError -> {
            val err = item.payload ?: return
            RecordInlineRow("模型错误", err.message, R.drawable.ic_error_outline, isError = true)
        }
        is Item.SessionFork -> {
            val fork = item.payload ?: return
            val targetConv = fork.sourceConversationID ?: screen.conversation?.forkedFromID
            ForkOriginRow(
                title = "查看分叉来源",
                onClick = {
                    if (targetConv != null) {
                        actions.openConversation(targetConv)
                    } else if (!isReadOnly && fork.sourceSessionID != screen.sessionId) {
                        actions.openSession(fork.sourceSessionID)
                    }
                },
            )
        }
        is Item.SkillInstruction -> {
            val ins = item.payload ?: return
            CompactInlineDisclosure("技能 ${ins.name}", R.drawable.ic_book, "skill-${view.id}") {
                Text(ins.text, color = colors.secondaryInk, fontSize = 12.5.sp, fontFamily = JetBrainsMonoFamily)
            }
        }
        is Item.AgentsInstruction -> {
            val ins = item.payload ?: return
            CompactInlineDisclosure("项目规则 ${ins.path}", R.drawable.ic_assignment, "agents-${view.id}") {
                Text(ins.text, color = colors.secondaryInk, fontSize = 12.5.sp, fontFamily = JetBrainsMonoFamily)
            }
        }
        is Item.MemoryIndex -> {
            val idx = item.payload ?: return
            CompactInlineDisclosure("记忆索引", R.drawable.ic_book, "memory-${view.id}") {
                Text(idx.text, color = colors.secondaryInk, fontSize = 12.5.sp, fontFamily = JetBrainsMonoFamily)
            }
        }
        is Item.ClientInstruction -> {
            val ins = item.payload ?: return
            CompactInlineDisclosure("客户端说明", R.drawable.ic_info, "client-ins-${view.id}") {
                Text(ins.text, color = colors.secondaryInk, fontSize = 12.5.sp, fontFamily = JetBrainsMonoFamily)
            }
        }
        is Item.TurnInterrupted -> {
            RecordInlineRow("本轮已中断", null, R.drawable.ic_stop_circle)
        }
        is Item.AgentChange, is Item.Unknown -> {
            RecordInlineRow("未识别的记录", item.kind.rawValue, R.drawable.ic_help_outline)
        }
        else -> Unit
    }
}

private const val encryptedReasoningRejectedNotice = "已清理上游拒收的思考记录，正在重试"

// ProcessGroupRow 折叠时呈现无框轻小字行，展开后用左侧 1.5dp hairline 竖线串起所有步骤。
@Composable
fun ProcessGroupRow(
    group: ConversationMessageRow.Group,
    members: List<ConversationRowMember>,
    isTail: Boolean,
    screen: ConversationScreen,
    actions: TimelineActions,
    isReadOnly: Boolean,
    isArchived: Boolean,
    initialExpanded: Boolean = false,
) {
    val colors = LocalAppColors.current
    var expanded by remember(members.firstOrNull()?.view?.id, initialExpanded) { mutableStateOf(initialExpanded) }
    val turnRunning = members.firstOrNull()?.let { screen.turns[it.view.turnId]?.status == TurnStatus.Running } == true
    val defaultExecutor = screen.conversation?.executorSettings?.defaultExecutorID ?: "local"

    val presentations = remember(members, screen.toolProgress, turnRunning, defaultExecutor) {
        members.mapNotNull { member ->
            when (val item = member.view.item) {
                is Item.ToolCall -> {
                    val callId = item.payload?.callID
                    member.view.id to ToolCardPresentation.fromItems(
                        callItem = member.view,
                        resultItem = member.result,
                        progress = callId?.let { screen.toolProgress[it] },
                        isTurnRunning = turnRunning,
                        defaultExecutor = defaultExecutor,
                    )
                }
                is Item.ToolResult -> {
                    member.view.id to ToolCardPresentation.fromItems(
                        callItem = member.view,
                        resultItem = member.view,
                        isTurnRunning = turnRunning,
                        defaultExecutor = defaultExecutor,
                    )
                }
                else -> null
            }
        }.toMap()
    }

    val steps = members.map { member ->
        val tool = presentations[member.view.id]
        val stepStatus = when {
            tool != null -> if (tool.status == ToolCardStatus.Running && member.result != null) ToolCardStatus.Succeeded else tool.status
            member.view.item is Item.Reasoning -> {
                val r = (member.view.item as Item.Reasoning).payload
                when {
                    r?.status == ReasoningStatus.Interrupted -> ToolCardStatus.Interrupted
                    turnRunning && member.view.isStreaming -> ToolCardStatus.Running
                    else -> ToolCardStatus.Succeeded
                }
            }
            else -> ToolCardStatus.Succeeded
        }
        member to stepStatus
    }

    val activeMember = steps.lastOrNull { it.second == ToolCardStatus.Running || it.second == ToolCardStatus.Generating }?.first
    val worstNonRunning = steps.map { it.second }
        .filter { it != ToolCardStatus.Running && it != ToolCardStatus.Generating }
        .maxByOrNull { it.priority } ?: ToolCardStatus.Succeeded

    val overallStatus = when {
        group == ConversationMessageRow.Group.ModelErrors -> ToolCardStatus.Failed
        turnRunning && (isTail || activeMember != null) -> ToolCardStatus.Running
        else -> worstNonRunning
    }

    val toolCount = members.count { it.view.item.kind == ItemKind.ToolCall }
    val reasoningCount = members.count { it.view.item.kind == ItemKind.Reasoning }
    val agentCount = members.count { it.view.item.kind == ItemKind.Message }
    val summaryParts = buildList {
        if (toolCount > 0) add("执行 $toolCount 次工具")
        if (reasoningCount > 0) add("思考 $reasoningCount 次")
        if (agentCount > 0) add("$agentCount 条 Agent 消息")
    }
    val headerLabel = if (group == ConversationMessageRow.Group.ModelErrors) {
        "模型错误"
    } else if (summaryParts.isEmpty()) {
        if (members.any { it.view.item.kind == ItemKind.EncryptedReasoningRejected }) encryptedReasoningRejectedNotice else "工具结果"
    } else {
        summaryParts.joinToString("，")
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .testTag("process-group-${members.firstOrNull()?.view?.id ?: "empty"}"),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(min = 34.dp)
                .clickable { expanded = !expanded }
                .padding(vertical = 4.dp)
                .testTag("process-group-toggle"),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(4.dp),
                ) {
                    Text(
                        text = headerLabel,
                        color = colors.secondaryInk,
                        fontSize = 13.sp,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    AppIcon(
                        resId = if (expanded) R.drawable.ic_chevron_down else R.drawable.ic_chevron_right,
                        contentDescription = if (expanded) "收起过程" else "展开过程",
                        modifier = Modifier.size(14.dp),
                        tint = colors.disabledInk,
                    )
                }
                if (group == ConversationMessageRow.Group.Process && overallStatus == ToolCardStatus.Running && activeMember != null) {
                    val activeTool = presentations[activeMember.view.id]
                    val activeTitle = activeTool?.title
                        ?: if (activeMember.view.item.kind == ItemKind.Reasoning) "正在思考" else "Agent 消息"
                    Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                        Text(activeTitle, color = colors.secondaryInk, fontSize = 12.sp)
                        activeTool?.summaryText?.let { summary ->
                            Text(
                                text = summary,
                                color = colors.secondaryInk,
                                fontSize = 12.sp,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                            )
                        }
                    }
                }
            }
            ToolStatusBadge(status = overallStatus)
            if (overallStatus == ToolCardStatus.Running && worstNonRunning == ToolCardStatus.Failed) {
                AppIcon(R.drawable.ic_error_outline, "此组中有工具调用失败", Modifier.size(14.dp), colors.danger)
            } else if (overallStatus == ToolCardStatus.Running && worstNonRunning == ToolCardStatus.Interrupted) {
                AppIcon(R.drawable.ic_stop_circle, "此组中有步骤已中断", Modifier.size(14.dp), colors.warning)
            }
        }

        if (expanded) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .height(IntrinsicSize.Min)
                    .padding(top = 4.dp, bottom = 6.dp)
                    .testTag("process-group-steps"),
            ) {
                Box(
                    modifier = Modifier
                        .padding(start = 5.dp, end = 10.dp)
                        .width(1.5.dp)
                        .fillMaxHeight()
                        .clip(RoundedCornerShape(1.dp))
                        .background(colors.hairline),
                )
                Column(
                    modifier = Modifier.weight(1f),
                    verticalArrangement = Arrangement.spacedBy(4.dp),
                ) {
                    members.forEach { member ->
                        ConversationRowItemView(
                            member = member,
                            screen = screen,
                            actions = actions,
                            isReadOnly = isReadOnly,
                            isArchived = isArchived,
                            toolPresentation = presentations[member.view.id],
                        )
                    }
                }
            }
        }
    }
}

@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun UserMessageBubble(
    view: ViewItem,
    message: Message,
    actions: TimelineActions,
    canMutate: Boolean,
) {
    val colors = LocalAppColors.current
    val maxWidth = (LocalConfiguration.current.screenWidthDp * 0.78f).dp
    var menuExpanded by remember { mutableStateOf(false) }

    val parts = message.content?.filterNotNull().orEmpty()
    val plainText = parts.mapNotNull { part ->
        if (part is Content.Text && part.payload?.isContext != true) part.payload?.text else null
    }.joinToString("\n\n")
    val images = parts.mapNotNull { part ->
        (part as? Content.Image)?.payload?.let { ImageSource(url = it.dataURL, alt = it.alt ?: "消息图片") }
    }

    Row(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.End,
    ) {
        Box {
            Column(
                modifier = Modifier
                    .widthIn(max = maxWidth)
                    .clip(RoundedCornerShape(18.dp))
                    .background(colors.quietFill)
                    .combinedClickable(
                        onClick = {},
                        onLongClick = { menuExpanded = true },
                    )
                    .padding(horizontal = 14.dp, vertical = 10.dp)
                    .testTag("user-message-${view.id}"),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                var imgIndex = 0
                parts.forEach { part ->
                    when (part) {
                        is Content.Text -> {
                            val payload = part.payload ?: return@forEach
                            if (payload.isContext == true) {
                                CompactInlineDisclosure("附带材料", R.drawable.ic_attach_file, "context-${view.id}") {
                                    Text(payload.text, color = colors.secondaryInk, fontSize = 13.sp)
                                }
                            } else {
                                Text(
                                    text = payload.text,
                                    color = colors.ink,
                                    fontSize = 15.5.sp,
                                    lineHeight = 22.sp,
                                )
                            }
                        }
                        is Content.Image -> {
                            val currentIdx = imgIndex++
                            val img = part.payload ?: return@forEach
                            ImagePreviewThumbnail(
                                source = ImageSource(url = img.dataURL, alt = img.alt ?: "消息图片"),
                                onOpen = { actions.openImages(images, currentIdx) },
                            )
                        }
                        is Content.File -> {
                            val file = part.payload ?: return@forEach
                            Row(
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(6.dp),
                            ) {
                                AppIcon(R.drawable.ic_description, null, Modifier.size(16.dp), colors.secondaryInk)
                                Column {
                                    Text(file.name, color = colors.ink, fontSize = 13.5.sp, maxLines = 1, overflow = TextOverflow.Ellipsis)
                                    if (file.size > 0L) {
                                        Text(formatFileSize(file.size), color = colors.secondaryInk, fontSize = 11.5.sp)
                                    }
                                }
                            }
                        }
                        is Content.Reference -> part.payload?.let { ReferenceCard(it) }
                        is Content.Unknown -> Unit
                    }
                }
            }

            DropdownMenu(
                expanded = menuExpanded,
                onDismissRequest = { menuExpanded = false },
                containerColor = colors.sheet,
                modifier = Modifier.testTag("message-context-menu"),
            ) {
                if (plainText.isNotEmpty()) {
                    DropdownMenuItem(
                        text = { Text("复制原文", color = colors.ink) },
                        leadingIcon = { AppIcon(R.drawable.ic_content_copy, null, Modifier.size(16.dp), colors.secondaryInk) },
                        onClick = {
                            menuExpanded = false
                            actions.copy(plainText)
                        },
                    )
                }
                if (canMutate && view.ordinal != null && view.turnId.isNotEmpty()) {
                    DropdownMenuItem(
                        text = { Text("从这里重来", color = colors.ink) },
                        leadingIcon = { AppIcon(R.drawable.ic_undo, null, Modifier.size(16.dp), colors.secondaryInk) },
                        onClick = {
                            menuExpanded = false
                            actions.rewind(view.turnId)
                        },
                        modifier = Modifier.testTag("menu-rewind"),
                    )
                }
                if (canMutate) {
                    DropdownMenuItem(
                        text = { Text("分叉", color = colors.ink) },
                        leadingIcon = { AppIcon(R.drawable.ic_call_split, null, Modifier.size(16.dp), colors.secondaryInk) },
                        onClick = {
                            menuExpanded = false
                            actions.fork(view.id, crossAgent = false)
                        },
                        modifier = Modifier.testTag("menu-fork"),
                    )
                    DropdownMenuItem(
                        text = { Text("跨 Agent 分叉", color = colors.ink) },
                        leadingIcon = { AppIcon(R.drawable.ic_auto_awesome, null, Modifier.size(16.dp), colors.secondaryInk) },
                        onClick = {
                            menuExpanded = false
                            actions.fork(view.id, crossAgent = true)
                        },
                        modifier = Modifier.testTag("menu-fork-cross-agent"),
                    )
                }
            }
        }
    }
}

@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun AssistantMessageView(
    view: ViewItem,
    message: Message,
    actions: TimelineActions,
    canMutate: Boolean,
) {
    val colors = LocalAppColors.current
    var menuExpanded by remember { mutableStateOf(false) }

    val parts = message.content?.filterNotNull().orEmpty()
    val plainText = parts.mapNotNull { part ->
        if (part is Content.Text && part.payload?.isContext != true) part.payload?.text else null
    }.joinToString("\n\n")
    val images = parts.mapNotNull { part ->
        (part as? Content.Image)?.payload?.let { ImageSource(url = it.dataURL, alt = it.alt ?: "消息图片") }
    }

    Box(modifier = Modifier.fillMaxWidth()) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .combinedClickable(
                    onClick = {},
                    onLongClick = { menuExpanded = true },
                )
                .testTag("assistant-message-${view.id}"),
            verticalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            var imgIndex = 0
            parts.forEach { part ->
                when (part) {
                    is Content.Text -> {
                        val payload = part.payload ?: return@forEach
                        MarkdownMessage(
                            text = payload.text,
                            isStreaming = view.isStreaming,
                            onOpenImage = { src -> actions.openImages(listOf(src), 0) },
                        )
                    }
                    is Content.Image -> {
                        val currentIdx = imgIndex++
                        val img = part.payload ?: return@forEach
                        ImagePreviewThumbnail(
                            source = ImageSource(url = img.dataURL, alt = img.alt ?: "消息图片"),
                            onOpen = { actions.openImages(images, currentIdx) },
                        )
                    }
                    is Content.File -> {
                        val file = part.payload ?: return@forEach
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(6.dp),
                        ) {
                            AppIcon(R.drawable.ic_description, null, Modifier.size(16.dp), colors.secondaryInk)
                            Text(file.name, color = colors.ink, fontSize = 13.5.sp)
                        }
                    }
                    is Content.Reference -> part.payload?.let { ReferenceCard(it) }
                    is Content.Unknown -> Unit
                }
            }
        }

        DropdownMenu(
            expanded = menuExpanded,
            onDismissRequest = { menuExpanded = false },
            containerColor = colors.sheet,
            modifier = Modifier.testTag("message-context-menu"),
        ) {
            if (plainText.isNotEmpty()) {
                DropdownMenuItem(
                    text = { Text("复制原文", color = colors.ink) },
                    leadingIcon = { AppIcon(R.drawable.ic_content_copy, null, Modifier.size(16.dp), colors.secondaryInk) },
                    onClick = {
                        menuExpanded = false
                        actions.copy(plainText)
                    },
                )
                val codeBlocks = StreamingMarkdownParts.codeBlocks(plainText)
                if (codeBlocks.isNotEmpty()) {
                    DropdownMenuItem(
                        text = { Text("复制代码", color = colors.ink) },
                        leadingIcon = { AppIcon(R.drawable.ic_code, null, Modifier.size(16.dp), colors.secondaryInk) },
                        onClick = {
                            menuExpanded = false
                            actions.copy(codeBlocks.joinToString("\n\n"))
                        },
                    )
                }
            }
            if (canMutate) {
                DropdownMenuItem(
                    text = { Text("分叉", color = colors.ink) },
                    leadingIcon = { AppIcon(R.drawable.ic_call_split, null, Modifier.size(16.dp), colors.secondaryInk) },
                    onClick = {
                        menuExpanded = false
                        actions.fork(view.id, crossAgent = false)
                    },
                    modifier = Modifier.testTag("menu-fork"),
                )
                DropdownMenuItem(
                    text = { Text("跨 Agent 分叉", color = colors.ink) },
                    leadingIcon = { AppIcon(R.drawable.ic_auto_awesome, null, Modifier.size(16.dp), colors.secondaryInk) },
                    onClick = {
                        menuExpanded = false
                        actions.fork(view.id, crossAgent = true)
                    },
                    modifier = Modifier.testTag("menu-fork-cross-agent"),
                )
            }
        }
    }
}

@Composable
private fun ReferenceCard(reference: ReferenceContent) {
    val colors = LocalAppColors.current
    val title = reference.source.location?.path ?: reference.source.uri ?: "引用"
    val summary = reference.comment.ifEmpty { reference.excerpt }
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(10.dp))
            .background(colors.canvas)
            .padding(10.dp),
        verticalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            AppIcon(R.drawable.ic_format_quote, null, Modifier.size(14.dp), colors.secondaryInk)
            Text(title, color = colors.ink, fontSize = 13.sp, fontWeight = FontWeight.Medium, maxLines = 1, overflow = TextOverflow.Ellipsis)
        }
        if (summary.isNotEmpty()) {
            Text(summary, color = colors.secondaryInk, fontSize = 12.sp, maxLines = 3, overflow = TextOverflow.Ellipsis)
        }
    }
}

@Composable
private fun AgentMessageCard(
    message: Message,
    screen: ConversationScreen,
    isStreaming: Boolean,
    isReadOnly: Boolean,
    actions: TimelineActions,
) {
    val colors = LocalAppColors.current
    var expanded by remember { mutableStateOf(false) }
    val sentBy = message.from?.id?.let { screen.sessions[it]?.session }
    val senderName = sentBy?.taskName
        ?: message.agentSender?.taskName
        ?: sentBy?.agentName
        ?: message.from?.id
        ?: "Agent"
    val preview = message.content?.filterNotNull()?.mapNotNull { part ->
        (part as? Content.Text)?.payload?.text
    }?.joinToString("\n").orEmpty()
    val detachedId = message.agentSender?.detachedConversationID ?: sentBy?.detachedConversationID
    val canJump = detachedId != null || (!isReadOnly && sentBy?.parentSessionID != null)

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(12.dp))
            .background(colors.quietFill)
            .padding(horizontal = 12.dp, vertical = 8.dp)
            .testTag("agent-message-card"),
        verticalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth().heightIn(min = 34.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            Row(
                modifier = Modifier
                    .weight(1f)
                    .clickable(enabled = canJump) {
                        if (detachedId != null) {
                            actions.openConversation(detachedId)
                        } else if (sentBy != null) {
                            actions.openSession(sentBy.id)
                        }
                    },
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                AppIcon(R.drawable.ic_auto_awesome, null, Modifier.size(14.dp), colors.secondaryInk)
                Text(senderName, color = colors.ink, fontSize = 13.sp, fontWeight = FontWeight.Medium, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
            message.subagentNotification?.status?.let { st ->
                Text(sessionStatusLabel(st.rawValue), color = colors.secondaryInk, fontSize = 11.5.sp)
            }
        }
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .clickable { expanded = !expanded }
                .padding(vertical = 2.dp),
            verticalAlignment = Alignment.Top,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Text(
                text = if (expanded) "收起消息" else preview.ifEmpty { "查看消息" },
                color = colors.secondaryInk,
                fontSize = 13.sp,
                maxLines = if (expanded) 1 else 3,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
            )
            AppIcon(
                resId = if (expanded) R.drawable.ic_chevron_down else R.drawable.ic_chevron_right,
                contentDescription = null,
                modifier = Modifier.size(14.dp),
                tint = colors.disabledInk,
            )
        }
        if (expanded && preview.isNotEmpty()) {
            MarkdownMessage(text = preview, isStreaming = isStreaming)
        }
    }
}

@Composable
internal fun ForkOriginRow(
    title: String,
    onClick: () -> Unit,
) {
    val colors = LocalAppColors.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .heightIn(min = 44.dp)
            .clickable(onClick = onClick)
            .padding(vertical = 6.dp)
            .testTag("fork-origin-link"),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        AppIcon(R.drawable.ic_call_split, null, Modifier.size(15.dp), colors.secondaryInk)
        Text(
            text = title,
            color = colors.secondaryInk,
            fontSize = 13.sp,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.weight(1f),
        )
        AppIcon(R.drawable.ic_chevron_right, null, Modifier.size(15.dp), colors.secondaryInk)
    }
}

@Composable
private fun CompactInlineDisclosure(
    title: String,
    iconRes: Int,
    tag: String,
    content: @Composable () -> Unit,
) {
    val colors = LocalAppColors.current
    var expanded by remember(tag) { mutableStateOf(false) }
    Column(modifier = Modifier.fillMaxWidth().testTag(tag)) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(min = 32.dp)
                .clickable { expanded = !expanded }
                .padding(vertical = 4.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            AppIcon(iconRes, null, Modifier.size(15.dp), colors.secondaryInk)
            Text(title, color = colors.secondaryInk, fontSize = 13.sp, maxLines = 1, overflow = TextOverflow.Ellipsis)
            AppIcon(
                resId = if (expanded) R.drawable.ic_chevron_down else R.drawable.ic_chevron_right,
                contentDescription = null,
                modifier = Modifier.size(14.dp),
                tint = colors.disabledInk,
            )
            Spacer(Modifier.weight(1f))
        }
        if (expanded) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(top = 4.dp, bottom = 6.dp),
                verticalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                content()
            }
        }
    }
}

@Composable
private fun RecordInlineRow(
    title: String,
    detail: String?,
    iconRes: Int,
    isError: Boolean = false,
) {
    val colors = LocalAppColors.current
    Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            AppIcon(iconRes, null, Modifier.size(15.dp), if (isError) colors.danger else colors.secondaryInk)
            Text(
                text = title,
                color = if (isError) colors.danger else colors.secondaryInk,
                fontSize = 13.sp,
                fontWeight = FontWeight.Medium,
            )
        }
        if (!detail.isNullOrEmpty()) {
            Text(detail, color = colors.secondaryInk, fontSize = 12.5.sp)
        }
    }
}

@Composable
private fun RecordFact(label: String, value: String?) {
    if (value.isNullOrEmpty()) return
    val colors = LocalAppColors.current
    Column(verticalArrangement = Arrangement.spacedBy(1.dp)) {
        Text(label, color = colors.secondaryInk, fontSize = 11.5.sp)
        Text(value, color = colors.ink, fontSize = 13.sp)
    }
}

internal fun sessionStatusLabel(state: String): String = when (state) {
    "idle" -> "空闲"
    "running" -> "运行中"
    "completed" -> "已完成"
    "failed" -> "失败"
    "interrupted" -> "已中断"
    "stopped" -> "已停止"
    else -> state
}

internal fun durationLabel(milliseconds: Long): String {
    val seconds = maxOf(0L, milliseconds / 1000L)
    if (seconds >= 3600L) {
        val minutes = (seconds / 60L) % 60L
        return "${seconds / 3600L}小时" + if (minutes > 0L) "${minutes}分钟" else ""
    }
    if (seconds >= 60L) {
        val rem = seconds % 60L
        return "${seconds / 60L}分钟" + if (rem > 0L) "${rem}秒" else ""
    }
    return "${seconds}秒"
}

internal fun compactTokenCount(count: Long): String {
    if (count < 1_000L) return count.toString()
    val (unit, suffix) = if (count >= 1_000_000L) 1_000_000.0 to "M" else 1_000.0 to "K"
    val value = count / unit
    val formatted = if (value >= 100.0 || value % 1.0 == 0.0) {
        String.format(Locale.US, "%.0f", value)
    } else {
        String.format(Locale.US, "%.1f", value)
    }
    return "$formatted$suffix"
}

private fun formatFileSize(bytes: Long): String = when {
    bytes >= 1024L * 1024L -> String.format(Locale.US, "%.1f MB", bytes / (1024.0 * 1024.0))
    bytes >= 1024L -> "${bytes / 1024L} KB"
    else -> "$bytes B"
}
