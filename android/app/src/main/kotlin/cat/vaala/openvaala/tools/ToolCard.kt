package cat.vaala.openvaala.tools

import androidx.annotation.DrawableRes
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import cat.vaala.openvaala.AppIcon
import cat.vaala.openvaala.ImagePreviewThumbnail
import cat.vaala.openvaala.ImageSource
import cat.vaala.openvaala.JetBrainsMonoFamily
import cat.vaala.openvaala.LocalAppColors
import cat.vaala.openvaala.MarkdownCodeBlock
import cat.vaala.openvaala.R
import cat.vaala.openvaala.TimelineActions
import cat.vaala.openvaala.client.ViewItem
import cat.vaala.openvaala.protocol.AgentToolProgress
import cat.vaala.openvaala.protocol.ConversationID
import cat.vaala.openvaala.protocol.Item
import cat.vaala.openvaala.protocol.RuntimeJson
import cat.vaala.openvaala.protocol.SessionID
import cat.vaala.openvaala.protocol.SessionRuntimeInfo
import cat.vaala.openvaala.protocol.ToolCall
import cat.vaala.openvaala.protocol.ToolCallStatus
import cat.vaala.openvaala.protocol.ToolResult
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.doubleOrNull
import kotlinx.serialization.json.longOrNull

// ToolKind 对应 36 个专用工具卡（Web 34 个 + edit_file + write_file）。
enum class ToolKind(
    val wireName: String,
    val label: String,
    @DrawableRes val iconRes: Int,
) {
    Bash("bash", "运行命令", R.drawable.ic_terminal),
    ReadCommandOutput("read_command_output", "读取命令输出", R.drawable.ic_terminal),
    WriteStdin("write_stdin", "写入命令输入", R.drawable.ic_terminal),
    StopCommand("stop_command", "停止命令", R.drawable.ic_terminal),
    ListCommands("list_commands", "查看命令列表", R.drawable.ic_terminal),
    TerminalList("terminal_list", "查看终端列表", R.drawable.ic_web_asset),
    TerminalOpen("terminal_open", "打开终端", R.drawable.ic_web_asset),
    TerminalClose("terminal_close", "关闭终端", R.drawable.ic_web_asset),
    TerminalSendKeys("terminal_send_keys", "向终端发送按键", R.drawable.ic_web_asset),
    TerminalCapture("terminal_capture", "读取终端画面", R.drawable.ic_web_asset),

    ReadFile("read_file", "读取文件", R.drawable.ic_description),
    ApplyPatch("apply_patch", "应用补丁", R.drawable.ic_edit),
    EditFile("edit_file", "编辑文件", R.drawable.ic_edit),
    WriteFile("write_file", "写入文件", R.drawable.ic_edit),
    Glob("glob", "查找文件", R.drawable.ic_search),
    Grep("grep", "搜索文件内容", R.drawable.ic_search),

    SpawnAgent("spawn_agent", "启动子 Agent", R.drawable.ic_auto_awesome),
    SendMessage("send_message", "发送会话消息", R.drawable.ic_send),
    WaitAgent("wait_agent", "等待子 Agent", R.drawable.ic_hourglass_empty),
    InterruptAgent("interrupt_agent", "中断子 Agent", R.drawable.ic_stop_circle),
    ListAgents("list_agents", "查看子 Agent", R.drawable.ic_auto_awesome),
    ReadSessionHistory("read_session_history", "读取会话历史", R.drawable.ic_history),
    ListAgentDefinitions("list_agent_definitions", "查看 Agent 定义", R.drawable.ic_auto_awesome),
    GetAgentOptions("get_agent_options", "读取 Agent 选项", R.drawable.ic_tune),
    SetAgentOption("set_agent_option", "修改 Agent 选项", R.drawable.ic_tune),
    ReloadAgent("reload_agent", "重载 Agent", R.drawable.ic_refresh),

    SendWorldMessage("send_world_message", "发送 World 消息", R.drawable.ic_send),
    ListWorldPeers("list_world_peers", "查看 World 联系人", R.drawable.ic_public),
    GetWorldMessage("get_world_message", "读取 World 消息", R.drawable.ic_mail),
    InspectWorldPeer("inspect_world_peer", "查看联系人详情", R.drawable.ic_search),
    ReadWorldConversation("read_world_conversation", "读取远程对话", R.drawable.ic_history),
    InterruptWorldSession("interrupt_world_session", "中断远程会话", R.drawable.ic_stop_circle),

    ListExecutors("list_executors", "查看执行环境", R.drawable.ic_computer),
    ListSkills("list_skills", "查看技能列表", R.drawable.ic_book),
    SearchSkills("search_skills", "搜索技能", R.drawable.ic_book),
    GetSkill("get_skill", "读取技能", R.drawable.ic_book);

    companion object {
        private val byWireName = entries.associateBy { it.wireName }
        fun fromWireName(name: String): ToolKind? = byWireName[name]
    }
}

enum class ToolCardStatus(val priority: Int) {
    Succeeded(0),
    Interrupted(1),
    Partial(2),
    Generating(3),
    Running(4),
    Failed(5),
}

private val toolPrefixRegex = Regex("""^(?:Run\s+)?(?:mcp__openvaala__|mcp_openvaala_|openvaala/)""")

fun normalizeToolName(rawName: String): String {
    val stripped = rawName.replace(toolPrefixRegex, "")
    return if (ToolKind.fromWireName(stripped) != null) stripped else rawName
}

internal fun parseJsonOrNull(raw: String?): JsonElement? {
    if (raw.isNullOrBlank()) return null
    return runCatching { RuntimeJson.parseToJsonElement(raw) }.getOrNull()
}

internal fun unpackToolResult(name: String, raw: JsonElement?): JsonElement? {
    val normalized = normalizeToolName(name)
    if (raw == null || ToolKind.fromWireName(normalized) == null) return raw
    val text: String = when {
        raw is JsonPrimitive && raw.isString -> raw.content
        else -> {
            val blocks = (raw as? JsonArray) ?: (raw as? JsonObject)?.get("content") as? JsonArray ?: return raw
            if (blocks.isEmpty()) return raw
            val texts = blocks.mapNotNull { block ->
                val obj = block as? JsonObject ?: return@mapNotNull null
                val inner = if (obj.stringValue("type") == "content") obj["content"] as? JsonObject else obj
                if (inner?.stringValue("type") == "text") inner.stringValue("text") else null
            }
            if (texts.size != blocks.size) return raw
            texts.joinToString("\n")
        }
    }
    if (normalized != "get_skill" && normalized != "terminal_capture") {
        val structured = parseJsonOrNull(text)
        if (structured is JsonObject || structured is JsonArray) return structured
    }
    return JsonPrimitive(text)
}

// ToolCardPresentation 聚合工具调用、结果与流式进度，供过程组和卡片共用。
data class ToolCardPresentation(
    val call: ToolCall?,
    val result: ToolResult?,
    val progress: AgentToolProgress?,
    val name: String,
    val kind: ToolKind?,
    val args: JsonElement?,
    val content: JsonElement?,
    val status: ToolCardStatus,
    val executor: String?,
) {
    val title: String
        get() = (kind?.label ?: call?.name?.ifEmpty { null } ?: "工具结果") +
            (executor?.let { " @$it" } ?: "")

    val testTagName: String
        get() = if (kind != null) "tool-card-${kind.wireName}" else "tool-card-generic"

    val summaryText: String?
        get() = (buildSummary(kind, args, content) ?: args.stringValue("toolSummary"))
            ?.lineSequence()
            ?.firstOrNull()
            ?.trim()
            ?.ifEmpty { null }

    companion object {
        fun fromItems(
            callItem: ViewItem,
            resultItem: ViewItem?,
            progress: AgentToolProgress? = null,
            isTurnRunning: Boolean = false,
            defaultExecutor: String = "local",
        ): ToolCardPresentation {
            val call = (callItem.item as? Item.ToolCall)?.payload
            val result = (resultItem?.item as? Item.ToolResult)?.payload
                ?: (callItem.item as? Item.ToolResult)?.payload
            return create(
                call = call,
                result = result,
                progress = progress,
                isStreaming = callItem.isStreaming,
                isTurnRunning = isTurnRunning,
                defaultExecutor = defaultExecutor,
            )
        }

        fun create(
            call: ToolCall?,
            result: ToolResult?,
            progress: AgentToolProgress? = null,
            isStreaming: Boolean = false,
            isTurnRunning: Boolean = false,
            defaultExecutor: String = "local",
        ): ToolCardPresentation {
            val normalized = normalizeToolName(call?.name.orEmpty())
            val kind = ToolKind.fromWireName(normalized)
            val args = parseJsonOrNull(call?.arguments)
            val content = unpackToolResult(normalized, result?.content)
            val routedExecutor = result?.executor
                ?: args.stringValue("executor")
                ?: args.stringValue("executor_id")
                ?: content.stringValue("executor")
            val executor = routedExecutor?.takeIf { it.isNotEmpty() && it != defaultExecutor }
            val status = resolveStatus(kind, content, call, result, isStreaming, isTurnRunning)
            return ToolCardPresentation(
                call = call,
                result = result,
                progress = progress,
                name = normalized,
                kind = kind,
                args = args,
                content = content,
                status = status,
                executor = executor,
            )
        }

        private fun resolveStatus(
            kind: ToolKind?,
            content: JsonElement?,
            call: ToolCall?,
            result: ToolResult?,
            isStreaming: Boolean,
            isTurnRunning: Boolean,
        ): ToolCardStatus {
            if (kind == ToolKind.ApplyPatch && content.stringValue("outcome") == "partially_applied") {
                return ToolCardStatus.Partial
            }
            if (kind in setOf(ToolKind.Bash, ToolKind.ReadCommandOutput, ToolKind.StopCommand)) {
                val cmdStatus = content.stringValue("status")
                if (cmdStatus != null) {
                    val nonZeroExit = content.isNonZeroNumber("exit_code")
                    val stoppedByUser = content.stringValue("stop_reason") == "stopped"
                    if (cmdStatus == "failed" || (nonZeroExit && !stoppedByUser)) {
                        return ToolCardStatus.Failed
                    }
                }
            }
            if (call?.status == ToolCallStatus.Interrupted) return ToolCardStatus.Interrupted
            if (result != null) return if (result.error == null) ToolCardStatus.Succeeded else ToolCardStatus.Failed
            val callStatus = call?.status
            if (isStreaming && (callStatus == null || callStatus.rawValue == "generating")) {
                return ToolCardStatus.Generating
            }
            return if (isTurnRunning) ToolCardStatus.Running else ToolCardStatus.Interrupted
        }

        private fun buildSummary(kind: ToolKind?, args: JsonElement?, content: JsonElement?): String? {
            if (kind == null) return null
            return when (kind) {
                ToolKind.Bash -> args.stringValue("command")?.lineSequence()?.firstOrNull()
                ToolKind.ReadCommandOutput, ToolKind.WriteStdin, ToolKind.StopCommand -> args.stringValue("command_id")
                ToolKind.TerminalOpen -> args.stringValue("directory") ?: args.stringValue("executor_id")
                ToolKind.TerminalClose, ToolKind.TerminalSendKeys, ToolKind.TerminalCapture -> args.stringValue("terminal_id")
                ToolKind.ReadFile, ToolKind.EditFile, ToolKind.WriteFile ->
                    args.stringValue("path") ?: args.stringValue("file_path")
                ToolKind.ApplyPatch -> {
                    val files = PatchRecord.parse(args.stringValue("patch").orEmpty()).files
                    if (files.isEmpty()) null else files.joinToString("，") { "${it.path} +${it.additions} −${it.removals}" }
                }
                ToolKind.Glob, ToolKind.Grep -> args.stringValue("pattern")
                ToolKind.SpawnAgent -> args.stringValue("task_name") ?: args.stringValue("agent_name")
                ToolKind.SendMessage, ToolKind.InterruptAgent, ToolKind.ReadSessionHistory,
                ToolKind.GetAgentOptions, ToolKind.SetAgentOption, ToolKind.ReloadAgent,
                -> args.stringValue("session_id") ?: args.stringValue("agent_name")
                ToolKind.SendWorldMessage, ToolKind.InspectWorldPeer -> args.stringValue("to")
                ToolKind.ReadWorldConversation, ToolKind.InterruptWorldSession ->
                    args.stringValue("session_id") ?: args.stringValue("conversation_id") ?: args.stringValue("thread_id")
                ToolKind.GetWorldMessage -> args.stringValue("message_id") ?: args.stringValue("thread_id")
                ToolKind.SearchSkills -> args.stringValue("query")
                ToolKind.GetSkill -> args.stringValue("name") ?: args.stringValue("file")
                ToolKind.ListCommands -> countLabel(content.arrayValue("commands"))
                ToolKind.TerminalList -> countLabel(content.arrayValue("terminals"))
                ToolKind.ListAgents, ToolKind.ListAgentDefinitions -> countLabel(content.arrayValue("agents"))
                ToolKind.ListExecutors -> countLabel(content.arrayValue("executors"))
                ToolKind.ListWorldPeers -> countLabel(content.arrayValue("peers"))
                ToolKind.ListSkills -> countLabel(content.arrayValue("skills") ?: (content as? JsonArray))
                ToolKind.WaitAgent -> content.stringValue("reason")
            }
        }

        private fun countLabel(array: JsonArray?): String? = array?.let { "${it.size} 项" }
    }
}

// ToolCard 按工具种类渲染 36 张专用工具卡或通用回退卡。
@Composable
fun ToolCard(
    call: ViewItem,
    result: ViewItem?,
    progress: AgentToolProgress?,
    actions: TimelineActions,
    sessions: Map<SessionID, SessionRuntimeInfo> = emptyMap(),
    isTurnRunning: Boolean = false,
    defaultExecutor: String = "local",
    initialExpanded: Boolean = false,
    onOpenConversation: ((ConversationID) -> Unit)? = null,
    modifier: Modifier = Modifier,
) {
    val presentation = remember(call.contentId, result?.contentId, progress?.content, isTurnRunning, defaultExecutor) {
        ToolCardPresentation.fromItems(
            callItem = call,
            resultItem = result,
            progress = progress,
            isTurnRunning = isTurnRunning,
            defaultExecutor = defaultExecutor,
        )
    }
    ToolCardView(
        tool = presentation,
        actions = actions,
        sessions = sessions,
        initialExpanded = initialExpanded,
        onOpenConversation = onOpenConversation,
        modifier = modifier,
    )
}

@Composable
fun ToolCardView(
    tool: ToolCardPresentation,
    actions: TimelineActions,
    sessions: Map<SessionID, SessionRuntimeInfo> = emptyMap(),
    initialExpanded: Boolean = false,
    onOpenConversation: ((ConversationID) -> Unit)? = null,
    modifier: Modifier = Modifier,
) {
    val colors = LocalAppColors.current
    var expanded by remember(tool.call?.callID, initialExpanded) { mutableStateOf(initialExpanded) }
    var rawExpanded by remember(tool.call?.callID) { mutableStateOf(false) }

    Column(
        modifier = modifier
            .fillMaxWidth()
            .testTag(tool.testTagName),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(min = 34.dp)
                .clickable { expanded = !expanded }
                .padding(vertical = 4.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            AppIcon(
                resId = tool.kind?.iconRes ?: R.drawable.ic_build,
                contentDescription = null,
                modifier = Modifier.size(15.dp),
                tint = colors.secondaryInk,
            )
            Row(
                modifier = Modifier.weight(1f),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                Column(modifier = Modifier.weight(1f, fill = false)) {
                    Text(
                        text = tool.title,
                        color = colors.secondaryInk,
                        fontSize = 13.sp,
                        fontWeight = FontWeight.Medium,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    if (tool.kind == ToolKind.ApplyPatch && !tool.summaryText.isNullOrEmpty()) {
                        Text(
                            text = tool.summaryText.orEmpty(),
                            color = colors.secondaryInk,
                            fontSize = 11.5.sp,
                            maxLines = 2,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                }
                if (tool.kind != ToolKind.ApplyPatch && !tool.summaryText.isNullOrEmpty()) {
                    Text(
                        text = tool.summaryText.orEmpty(),
                        color = colors.secondaryInk,
                        fontSize = 12.5.sp,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.weight(1f),
                    )
                }
            }
            ToolStatusBadge(status = tool.status)
            AppIcon(
                resId = if (expanded) R.drawable.ic_chevron_down else R.drawable.ic_chevron_right,
                contentDescription = if (expanded) "收起" else "展开",
                modifier = Modifier.size(14.dp),
                tint = colors.disabledInk,
            )
        }

        if (expanded) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(top = 6.dp, bottom = 8.dp)
                    .testTag("tool-details-${tool.call?.callID ?: "result"}"),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                when (val kind = tool.kind) {
                    ToolKind.Bash, ToolKind.ReadCommandOutput, ToolKind.WriteStdin, ToolKind.StopCommand, ToolKind.ListCommands,
                    ToolKind.TerminalList, ToolKind.TerminalOpen, ToolKind.TerminalClose, ToolKind.TerminalSendKeys, ToolKind.TerminalCapture,
                    -> CommandCardBody(kind = kind, args = tool.args, result = tool.content, progress = tool.progress?.content)

                    ToolKind.ReadFile, ToolKind.EditFile, ToolKind.WriteFile, ToolKind.ApplyPatch, ToolKind.Glob, ToolKind.Grep,
                    -> FileCardBody(kind = kind, args = tool.args, result = tool.content)

                    ToolKind.SpawnAgent, ToolKind.SendMessage, ToolKind.WaitAgent, ToolKind.InterruptAgent, ToolKind.ListAgents,
                    ToolKind.ReadSessionHistory, ToolKind.ListAgentDefinitions, ToolKind.GetAgentOptions, ToolKind.SetAgentOption, ToolKind.ReloadAgent,
                    -> AgentCardBody(
                        kind = kind,
                        args = tool.args,
                        result = tool.content,
                        sessions = sessions,
                        onOpenSession = actions::openSession,
                        onOpenConversation = onOpenConversation,
                    )

                    ToolKind.SendWorldMessage, ToolKind.ListWorldPeers, ToolKind.GetWorldMessage,
                    ToolKind.InspectWorldPeer, ToolKind.ReadWorldConversation, ToolKind.InterruptWorldSession,
                    -> WorldCardBody(kind = kind, args = tool.args, result = tool.content)

                    ToolKind.ListExecutors, ToolKind.ListSkills, ToolKind.SearchSkills, ToolKind.GetSkill,
                    -> EnvironmentCardBody(kind = kind, args = tool.args, result = tool.content)

                    null -> {
                        if (tool.args != null && !tool.call?.arguments.isNullOrEmpty()) {
                            ToolOutputBlock(title = "参数", text = tool.call!!.arguments)
                        }
                        val value = tool.result?.content ?: tool.progress?.content
                        if (value != null) {
                            ToolOutputBlock(title = "结果", text = value.displayText())
                        }
                    }
                }

                tool.result?.error?.let { err ->
                    ToolFact("错误 ${err.code}", err.message, isError = true)
                }

                val images = tool.result?.images?.filterNotNull().orEmpty()
                if (images.isNotEmpty()) {
                    val sources = images.map { ImageSource(url = it.dataURL, alt = it.alt ?: "工具图片") }
                    sources.forEachIndexed { idx, img ->
                        ImagePreviewThumbnail(
                            source = img,
                            onOpen = { actions.openImages(sources, idx) },
                        )
                    }
                }

                if (tool.result?.truncated == true) {
                    Text("服务端已截断结果", color = colors.secondaryInk, fontSize = 12.sp)
                }

                if (!tool.call?.arguments.isNullOrEmpty() && tool.args == null) {
                    ToolOutputBlock(title = "原始参数", text = tool.call!!.arguments)
                }

                if (tool.kind != null && (tool.args != null || tool.result?.content != null)) {
                    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                        Row(
                            modifier = Modifier
                                .clickable { rawExpanded = !rawExpanded }
                                .padding(vertical = 2.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(4.dp),
                        ) {
                            Text("原始记录", color = colors.secondaryInk, fontSize = 12.sp)
                            AppIcon(
                                resId = if (rawExpanded) R.drawable.ic_chevron_down else R.drawable.ic_chevron_right,
                                contentDescription = null,
                                modifier = Modifier.size(13.dp),
                                tint = colors.disabledInk,
                            )
                        }
                        if (rawExpanded) {
                            if (tool.args != null && !tool.call?.arguments.isNullOrEmpty()) {
                                ToolOutputBlock(title = "参数", text = tool.call!!.arguments)
                            }
                            tool.result?.content?.let { rawContent ->
                                ToolOutputBlock(title = "结果", text = rawContent.displayText())
                            }
                        }
                    }
                }
            }
        }
    }
}

@Composable
fun ToolStatusBadge(status: ToolCardStatus) {
    val colors = LocalAppColors.current
    when (status) {
        ToolCardStatus.Succeeded -> Unit
        ToolCardStatus.Interrupted -> Text("已中断", color = colors.warning, fontSize = 12.sp)
        ToolCardStatus.Partial -> Text("部分成功", color = colors.warning, fontSize = 12.sp)
        ToolCardStatus.Generating -> Text("生成参数", color = colors.secondaryInk, fontSize = 12.sp)
        ToolCardStatus.Running -> Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(3.dp),
        ) {
            AppIcon(R.drawable.ic_hourglass_empty, null, Modifier.size(12.dp), colors.secondaryInk)
            Text("执行中", color = colors.secondaryInk, fontSize = 12.sp)
        }
        ToolCardStatus.Failed -> Text("失败", color = colors.danger, fontSize = 12.sp)
    }
}

@Composable
internal fun ToolFact(
    label: String,
    value: String?,
    isError: Boolean = false,
) {
    if (value.isNullOrEmpty()) return
    val colors = LocalAppColors.current
    Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
        Text(text = label, color = colors.secondaryInk, fontSize = 11.5.sp)
        Text(
            text = value,
            color = if (isError) colors.danger else colors.ink,
            fontSize = 13.sp,
        )
    }
}

private val ansiEscapeRegex = Regex("""\u001B(?:\[[0-?]*[ -/]*[@-~]|\][^\u0007\u001B]*(?:\u0007|\u001B\\))""")

internal fun stripAnsi(text: String): String = text.replace(ansiEscapeRegex, "")

@Composable
internal fun ToolOutputBlock(
    title: String,
    text: String,
    terminal: Boolean = false,
    language: String? = null,
) {
    if (text.isEmpty()) return
    val colors = LocalAppColors.current
    val cleaned = remember(text, terminal) { if (terminal) stripAnsi(text) else text }
    val preview = remember(cleaned) {
        cleaned.take(2_400).split('\n').take(12).joinToString("\n")
    }
    var showsFull by remember(cleaned) { mutableStateOf(false) }
    val visible = if (showsFull) cleaned else preview

    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
        Text(text = title, color = colors.secondaryInk, fontSize = 11.5.sp)
        MarkdownCodeBlock(
            code = visible,
            language = language,
            isComplete = true,
        )
        if (preview != cleaned) {
            Text(
                text = if (showsFull) "收起输出" else "展开全部输出",
                color = colors.secondaryInk,
                fontSize = 12.5.sp,
                modifier = Modifier
                    .clickable { showsFull = !showsFull }
                    .padding(vertical = 2.dp),
            )
        }
    }
}

private val prettyJson = Json { prettyPrint = true }

internal fun JsonElement?.objOrNull(): JsonObject? = this as? JsonObject

internal fun JsonElement?.arrayValue(key: String): JsonArray? = (this as? JsonObject)?.get(key) as? JsonArray

internal fun JsonElement?.stringValue(key: String): String? {
    val prim = (this as? JsonObject)?.get(key) as? JsonPrimitive ?: return null
    return if (prim.isString) prim.content else null
}

internal fun JsonElement?.stringOrNull(): String? = (this as? JsonPrimitive)?.takeIf { it.isString }?.content

internal fun JsonElement?.boolTrue(key: String): Boolean =
    ((this as? JsonObject)?.get(key) as? JsonPrimitive)?.booleanOrNull == true

internal fun JsonElement?.boolFalse(key: String): Boolean =
    ((this as? JsonObject)?.get(key) as? JsonPrimitive)?.booleanOrNull == false

internal fun JsonElement?.longValue(key: String): Long? =
    ((this as? JsonObject)?.get(key) as? JsonPrimitive)?.longOrNull

internal fun JsonElement?.isNonZeroNumber(key: String): Boolean {
    val prim = (this as? JsonObject)?.get(key) as? JsonPrimitive ?: return false
    if (prim.isString) return false
    return (prim.longOrNull?.let { it != 0L }) ?: (prim.doubleOrNull?.let { it != 0.0 }) ?: false
}

internal fun JsonElement?.displayText(): String {
    if (this == null || this is JsonNull) return ""
    if (this is JsonPrimitive && this.isString) return this.content
    return runCatching { prettyJson.encodeToString(JsonElement.serializer(), this) }.getOrDefault(toString())
}

internal fun JsonElement?.fieldDisplay(key: String): String? {
    val elem = (this as? JsonObject)?.get(key) ?: return null
    if (elem is JsonNull) return null
    return elem.displayText().ifEmpty { null }
}
