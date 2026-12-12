package cat.vaala.openvaala.tools

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import cat.vaala.openvaala.AppIcon
import cat.vaala.openvaala.JetBrainsMonoFamily
import cat.vaala.openvaala.LocalAppColors
import cat.vaala.openvaala.MarkdownMessage
import cat.vaala.openvaala.R
import cat.vaala.openvaala.compactTokenCount
import cat.vaala.openvaala.protocol.ConversationID
import cat.vaala.openvaala.protocol.SessionID
import cat.vaala.openvaala.protocol.SessionRuntimeInfo
import cat.vaala.openvaala.sessionStatusLabel
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject

// AgentCardBody 渲染 10 个子 Agent 协作与选项工具卡，支持跳转子会话或独立对话。
@Composable
internal fun AgentCardBody(
    kind: ToolKind,
    args: JsonElement?,
    result: JsonElement?,
    sessions: Map<SessionID, SessionRuntimeInfo>,
    onOpenSession: (SessionID) -> Unit,
    onOpenConversation: ((ConversationID) -> Unit)?,
) {
    val colors = LocalAppColors.current
    when (kind) {
        ToolKind.SpawnAgent, ToolKind.SendMessage, ToolKind.InterruptAgent -> {
            SessionJumpLink(
                sessionId = result.stringValue("session_id") ?: args.stringValue("session_id"),
                fallback = args.stringValue("task_name"),
                detachedId = null,
                sessions = sessions,
                onOpenSession = onOpenSession,
                onOpenConversation = onOpenConversation,
            )
            ToolFact("任务", args.stringValue("task_name"))
            ToolFact("Agent", args.stringValue("agent_name"))
            ToolFact("模型", args.stringValue("model"))
            ToolFact("推理强度", args.stringValue("reasoning_effort"))
            ToolFact("继承轮次", args.stringValue("fork_turns"))
            ToolFact("消息方式", args.stringValue("mode"))
            ToolFact("状态", result.stringValue("status"))
            args.stringValue("message")?.let { MarkdownMessage(text = it, isStreaming = false) }
        }
        ToolKind.WaitAgent -> {
            result.stringValue("reason")?.let { ToolFact("结束原因", waitReasonLabel(it)) }
            val detached = result.stringValue("detached_conversation_id")
            if (detached != null && onOpenConversation != null) {
                Row(
                    modifier = Modifier
                        .heightIn(min = 44.dp)
                        .clickable { onOpenConversation(detached) }
                        .padding(vertical = 4.dp)
                        .testTag("open-detached-conversation"),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    AppIcon(R.drawable.ic_open_in_new, null, Modifier.size(16.dp), colors.ink)
                    Text("打开独立对话", color = colors.ink, fontSize = 14.sp, fontWeight = FontWeight.Medium)
                }
            } else {
                result.arrayValue("from").orEmpty().mapNotNull { it.stringOrNull() }.forEach { fromId ->
                    SessionJumpLink(
                        sessionId = fromId,
                        fallback = null,
                        detachedId = null,
                        sessions = sessions,
                        onOpenSession = onOpenSession,
                        onOpenConversation = onOpenConversation,
                    )
                }
            }
            ToolFact("提示", result.stringValue("hint"))
            val messages = result.arrayValue("messages").orEmpty()
            if (messages.isEmpty()) {
                result.stringValue("text")?.let { MarkdownMessage(text = it, isStreaming = false) }
            }
            messages.forEachIndexed { idx, msg ->
                if (idx > 0) HorizontalDivider(thickness = 0.5.dp, color = colors.hairline)
                Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                    SessionJumpLink(
                        sessionId = msg.stringValue("from"),
                        fallback = msg.stringValue("task_name"),
                        detachedId = msg.stringValue("detached_conversation_id"),
                        sessions = sessions,
                        onOpenSession = onOpenSession,
                        onOpenConversation = onOpenConversation,
                    )
                    msg.stringValue("status")?.let {
                        Text(sessionStatusLabel(it), color = colors.secondaryInk, fontSize = 12.sp)
                    }
                    msg.stringValue("text")?.let { MarkdownMessage(text = it, isStreaming = false) }
                }
            }
        }
        ToolKind.ListAgents, ToolKind.ListAgentDefinitions -> {
            val agents = result.arrayValue("agents").orEmpty()
            if (result != null) {
                val total = result.fieldDisplay("total_matched") ?: agents.size.toString()
                Text("$total 个 Agent", color = colors.secondaryInk, fontSize = 12.5.sp)
            }
            agents.forEachIndexed { idx, row ->
                if (idx > 0) HorizontalDivider(thickness = 0.5.dp, color = colors.hairline)
                val sessionObj = (row as? JsonObject)?.get("session") ?: row
                if (kind == ToolKind.ListAgents) {
                    val usageObj = (row as? JsonObject)?.get("usage")
                    val statusObj = (row as? JsonObject)?.get("status")
                    val stateText = statusObj.stringValue("state") ?: row.stringValue("status")
                    val id = sessionObj.stringValue("id") ?: sessionObj.stringValue("session_id")
                    val label = sessionObj.stringValue("task_name") ?: sessionObj.stringValue("name") ?: id ?: "Agent"
                    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            if (id != null) {
                                SessionJumpLink(
                                    sessionId = id,
                                    fallback = label,
                                    detachedId = sessionObj.stringValue("detached_conversation_id"),
                                    sessions = sessions,
                                    onOpenSession = onOpenSession,
                                    onOpenConversation = onOpenConversation,
                                )
                            } else {
                                Text(label, color = colors.ink, fontSize = 13.5.sp, fontWeight = FontWeight.Medium)
                            }
                            Spacer(Modifier.weight(1f))
                            if (stateText != null) {
                                Text(sessionStatusLabel(stateText), color = colors.secondaryInk, fontSize = 12.sp)
                            }
                        }
                        val windowVal = row.longValue("context_window")
                        val pendingVal = statusObj.fieldDisplay("pending_input_count")
                        if (windowVal != null || pendingVal != null) {
                            Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                                if (windowVal != null) {
                                    Text("窗口 ${compactTokenCount(windowVal)}", color = colors.secondaryInk, fontSize = 12.sp, fontFamily = JetBrainsMonoFamily)
                                }
                                if (pendingVal != null) {
                                    Text("待处理 $pendingVal", color = colors.secondaryInk, fontSize = 12.sp, fontFamily = JetBrainsMonoFamily)
                                }
                            }
                        }
                        val inputTokens = usageObj.longValue("input")
                        val cacheTokens = usageObj.longValue("cache_read")
                        val outputTokens = usageObj.longValue("output")
                        if (inputTokens != null || cacheTokens != null || outputTokens != null) {
                            Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                                if (inputTokens != null) {
                                    Text("↑${compactTokenCount(inputTokens)}", color = colors.secondaryInk, fontSize = 12.sp, fontFamily = JetBrainsMonoFamily)
                                }
                                if (cacheTokens != null) {
                                    Text("缓存 ${compactTokenCount(cacheTokens)}", color = colors.secondaryInk, fontSize = 12.sp, fontFamily = JetBrainsMonoFamily)
                                }
                                if (outputTokens != null) {
                                    Text("↓${compactTokenCount(outputTokens)}", color = colors.secondaryInk, fontSize = 12.sp, fontFamily = JetBrainsMonoFamily)
                                }
                            }
                        }
                    }
                } else {
                    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                        Text(
                            text = sessionObj.stringValue("name") ?: sessionObj.stringValue("id") ?: "Agent",
                            color = colors.ink,
                            fontSize = 14.sp,
                            fontWeight = FontWeight.Medium,
                        )
                        ToolFact("类型", sessionObj.stringValue("type"))
                        val defaultModel = (sessionObj as? JsonObject)?.get("default_model")
                        ToolFact("默认模型", defaultModel.stringValue("model_id"))
                        ToolFact("说明", sessionObj.stringValue("description"))
                    }
                }
            }
            ToolFact("提示", result.stringValue("hint"))
        }
        ToolKind.ReadSessionHistory -> {
            ToolFact("会话", args.stringValue("session_id"))
            ToolHistoryRows(items = result.arrayValue("items").orEmpty())
            ToolFact("下一页游标", result.fieldDisplay("next_cursor"))
        }
        ToolKind.GetAgentOptions -> {
            ToolFact("会话", args.stringValue("session_id"))
            ToolFact("Agent", args.stringValue("agent_name"))
            val resultObj = result as? JsonObject
            val groups = listOfNotNull(
                resultObj?.get("mode"),
                resultObj?.get("model"),
                resultObj?.get("thought"),
            ) + result.arrayValue("others").orEmpty()
            groups.forEach { group ->
                Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                    Text(
                        text = group.stringValue("label") ?: group.stringValue("id") ?: "选项",
                        color = colors.ink,
                        fontSize = 13.5.sp,
                        fontWeight = FontWeight.SemiBold,
                    )
                    val current = (group as? JsonObject)?.get("current_value")
                    group.arrayValue("options").orEmpty().forEach { opt ->
                        val optVal = (opt as? JsonObject)?.get("value")
                        val isCurrent = current != null && current == optVal
                        val label = (opt.stringValue("label") ?: opt.stringValue("value") ?: "选项") +
                            if (isCurrent) "（当前值）" else ""
                        ToolFact(label, opt.stringValue("description") ?: opt.fieldDisplay("value"))
                    }
                }
            }
        }
        ToolKind.SetAgentOption, ToolKind.ReloadAgent -> {
            ToolFact("会话", args.stringValue("session_id"))
            ToolFact("选项类别", args.stringValue("kind"))
            ToolFact("选项", args.stringValue("id"))
            ToolFact("选项值", args.fieldDisplay("value"))
            ToolFact("操作状态", result.stringValue("status"))
            if (result != null) {
                Text("操作已返回", color = colors.secondaryInk, fontSize = 12.5.sp)
            }
        }
        else -> Unit
    }
}

@Composable
private fun SessionJumpLink(
    sessionId: SessionID?,
    fallback: String?,
    detachedId: ConversationID?,
    sessions: Map<SessionID, SessionRuntimeInfo>,
    onOpenSession: (SessionID) -> Unit,
    onOpenConversation: ((ConversationID) -> Unit)?,
) {
    if (sessionId == null) return
    val colors = LocalAppColors.current
    val session = sessions[sessionId]?.session
    val label = session?.taskName ?: fallback ?: session?.agentName ?: sessionId
    val resolvedDetached = detachedId ?: session?.detachedConversationID
    when {
        resolvedDetached != null && onOpenConversation != null -> {
            Row(
                modifier = Modifier
                    .heightIn(min = 44.dp)
                    .clickable { onOpenConversation(resolvedDetached) }
                    .padding(vertical = 4.dp)
                    .testTag("open-detached-conversation"),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                AppIcon(R.drawable.ic_open_in_new, null, Modifier.size(16.dp), colors.ink)
                Text(label, color = colors.ink, fontSize = 14.sp, fontWeight = FontWeight.Medium)
            }
        }
        session?.parentSessionID != null -> {
            Row(
                modifier = Modifier
                    .heightIn(min = 44.dp)
                    .clickable { onOpenSession(sessionId) }
                    .padding(vertical = 4.dp)
                    .testTag("open-sub-session"),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                AppIcon(R.drawable.ic_subdirectory_arrow_right, null, Modifier.size(16.dp), colors.ink)
                Text(label, color = colors.ink, fontSize = 14.sp, fontWeight = FontWeight.Medium)
            }
        }
        else -> {
            Text(label, color = colors.ink, fontSize = 13.5.sp, fontWeight = FontWeight.Medium)
        }
    }
}

@Composable
internal fun ToolHistoryRows(items: List<JsonElement>) {
    val colors = LocalAppColors.current
    var showsAll by remember(items) { mutableStateOf(false) }
    if (items.isNotEmpty()) {
        Text("${items.size} 条历史记录", color = colors.secondaryInk, fontSize = 12.sp)
    }
    val visible = if (showsAll) items else items.take(10)
    visible.forEach { entry ->
        val item = (entry as? JsonObject)?.get("item") ?: entry
        val itemKind = item.stringValue("kind") ?: item.stringValue("type") ?: "记录"
        val message = (item as? JsonObject)?.get("message") ?: item
        val contents = message.arrayValue("content").orEmpty()
        val combined = contents.mapNotNull { part ->
            part.stringValue("text") ?: ((part as? JsonObject)?.get("text")).stringValue("text")
        }.joinToString("\n")
        val value = item.stringValue("text")
            ?: combined.ifEmpty { item.stringValue("method") ?: item.stringValue("id") }
        ToolFact(itemKind, value)
    }
    if (items.size > 10) {
        Text(
            text = if (showsAll) "收起历史" else "显示全部历史",
            color = colors.secondaryInk,
            fontSize = 12.5.sp,
            modifier = Modifier
                .clickable { showsAll = !showsAll }
                .padding(vertical = 2.dp),
        )
    }
}

private fun waitReasonLabel(reason: String): String = when (reason) {
    "user_steer" -> "收到用户补充"
    "subagent_result" -> "子 Agent 有结果"
    "agent_message" -> "收到 Agent 消息"
    "timeout" -> "等待超时"
    "no_running_subagents" -> "没有正在运行的子 Agent"
    "no_active_turn" -> "当前没有活动轮次"
    else -> reason
}
