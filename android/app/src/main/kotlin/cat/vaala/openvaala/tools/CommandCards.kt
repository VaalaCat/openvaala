package cat.vaala.openvaala.tools

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import cat.vaala.openvaala.AppIcon
import cat.vaala.openvaala.JetBrainsMonoFamily
import cat.vaala.openvaala.LocalAppColors
import cat.vaala.openvaala.R
import cat.vaala.openvaala.copyPlainText
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject

// CommandCardBody 渲染 10 个命令与持久终端工具卡：bash/read_command_output/write_stdin/stop_command/list_commands/terminal_*。
@Composable
internal fun CommandCardBody(
    kind: ToolKind,
    args: JsonElement?,
    result: JsonElement?,
    progress: JsonElement?,
) {
    val colors = LocalAppColors.current
    val context = LocalContext.current
    var showsFullOutput by remember { mutableStateOf(false) }

    when (kind) {
        ToolKind.Bash, ToolKind.ReadCommandOutput, ToolKind.StopCommand -> {
            val command = args.stringValue("command")
            val rawOutput = result.stringValue("output")
                ?: result.stringOrNull()
                ?: progress.stringValue("output")
                ?: progress.stringOrNull()
            val cleanedOutput = remember(rawOutput) { rawOutput?.let(::stripAnsi) }
            val preview = remember(cleanedOutput) {
                cleanedOutput?.take(2_400)?.split('\n')?.take(12)?.joinToString("\n")
            }
            val directory = args.stringValue("cwd")?.takeIf { it.isNotEmpty() && it != "." }
            val copyText = listOfNotNull(command, cleanedOutput).joinToString("\n")
            val statusText = commandStatusLabel(result.stringValue("status"))
            val exitCode = result.fieldDisplay("exit_code")
            val shape = RoundedCornerShape(10.dp)

            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(shape)
                    .background(colors.sheet)
                    .border(0.5.dp, colors.hairline, shape),
            ) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(start = 12.dp, end = 6.dp, top = 6.dp, bottom = 6.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    AppIcon(R.drawable.ic_terminal, null, Modifier.size(14.dp), colors.secondaryInk)
                    if (statusText != null) {
                        Text(statusText, color = colors.secondaryInk, fontSize = 12.sp)
                    }
                    if (exitCode != null) {
                        Text("退出码 $exitCode", color = colors.secondaryInk, fontSize = 12.sp)
                    }
                    Spacer(Modifier.weight(1f))
                    if (copyText.isNotEmpty()) {
                        Box(
                            modifier = Modifier
                                .size(30.dp)
                                .clip(RoundedCornerShape(6.dp))
                                .clickable { copyPlainText(context, copyText) },
                            contentAlignment = Alignment.Center,
                        ) {
                            AppIcon(R.drawable.ic_content_copy, "复制输出", Modifier.size(14.dp), colors.secondaryInk)
                        }
                    }
                }
                HorizontalDivider(thickness = 0.5.dp, color = colors.hairline, modifier = Modifier.padding(horizontal = 12.dp))
                if (directory != null) {
                    Text(
                        text = directory,
                        color = colors.secondaryInk,
                        fontSize = 11.5.sp,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.padding(start = 12.dp, end = 12.dp, top = 8.dp),
                    )
                }
                if (copyText.isNotEmpty()) {
                    Box(
                        modifier = Modifier
                            .fillMaxWidth()
                            .horizontalScroll(rememberScrollState())
                            .padding(horizontal = 12.dp, vertical = 10.dp),
                    ) {
                        Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                            if (command != null) {
                                Text(
                                    text = "$ $command",
                                    color = colors.ink,
                                    fontSize = 12.5.sp,
                                    fontWeight = FontWeight.SemiBold,
                                    fontFamily = JetBrainsMonoFamily,
                                )
                            }
                            val visible = if (showsFullOutput) cleanedOutput else preview
                            if (!visible.isNullOrEmpty()) {
                                Text(
                                    text = visible,
                                    color = colors.ink,
                                    fontSize = 12.5.sp,
                                    lineHeight = 18.sp,
                                    fontFamily = JetBrainsMonoFamily,
                                )
                            }
                        }
                    }
                }
                if (preview != cleanedOutput) {
                    Text(
                        text = if (showsFullOutput) "收起输出" else "展开全部输出",
                        color = colors.secondaryInk,
                        fontSize = 12.5.sp,
                        modifier = Modifier
                            .clickable { showsFullOutput = !showsFullOutput }
                            .padding(start = 12.dp, end = 12.dp, bottom = 10.dp),
                    )
                }
            }
            ToolFact("执行错误", result.stringValue("error"), isError = true)
            if (result.boolTrue("truncated")) {
                Text("输出已截断", color = colors.secondaryInk, fontSize = 12.sp)
            }
        }
        ToolKind.WriteStdin -> {
            ToolFact("命令 ID", args.stringValue("command_id"))
            args.stringValue("chars")?.let { ToolOutputBlock("发送内容", it) }
            ToolFact("写入字节", result.fieldDisplay("written_bytes"))
            ToolFact("命令状态", commandStatusLabel(result.stringValue("status")))
        }
        ToolKind.ListCommands -> {
            val commands = result.arrayValue("commands").orEmpty()
            if (result != null && commands.isEmpty()) {
                Text("没有命令记录", color = colors.secondaryInk, fontSize = 13.sp)
            }
            commands.forEachIndexed { index, cmd ->
                if (index > 0) HorizontalDivider(thickness = 0.5.dp, color = colors.hairline)
                Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                    cmd.stringValue("command")?.let { ToolOutputBlock("命令", it) }
                    CommandStateRow(record = cmd)
                    ToolFact("工作目录", cmd.stringValue("cwd"))
                    if (cmd.boolTrue("interactive")) {
                        Text("交互式命令", color = colors.secondaryInk, fontSize = 12.sp)
                    }
                }
            }
        }
        ToolKind.TerminalList -> {
            val terminals = result.arrayValue("terminals").orEmpty()
            if (result != null && terminals.isEmpty()) {
                Text("没有终端记录", color = colors.secondaryInk, fontSize = 13.sp)
            }
            terminals.forEachIndexed { index, term ->
                if (index > 0) HorizontalDivider(thickness = 0.5.dp, color = colors.hairline)
                Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                    TerminalStateRow(record = term, args = null)
                    ToolFact("工作目录", term.stringValue("directory"))
                }
            }
        }
        ToolKind.TerminalOpen, ToolKind.TerminalClose, ToolKind.TerminalSendKeys, ToolKind.TerminalCapture -> {
            TerminalStateRow(record = result, args = args)
            ToolFact("工作目录", result.stringValue("directory") ?: args.stringValue("directory"))
            args.stringValue("keys")?.let { ToolOutputBlock("按键", it) }
            val screenText = result.stringOrNull()
                ?: result.stringValue("output")
                ?: result.stringValue("text")
                ?: progress.stringOrNull()
            if (!screenText.isNullOrEmpty()) {
                ToolOutputBlock("终端画面", screenText, terminal = true)
            }
            if (kind == ToolKind.TerminalClose && result != null) {
                Text("已记录终端关闭", color = colors.secondaryInk, fontSize = 12.5.sp)
            }
        }
        else -> Unit
    }
}

@Composable
private fun CommandStateRow(record: JsonElement?) {
    Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
        ToolFact("命令 ID", record.stringValue("command_id"))
        ToolFact("状态", commandStatusLabel(record.stringValue("status")))
        val exitCode = (record as? JsonObject)?.get("exit_code")
        if (exitCode != null && exitCode !is JsonNull) {
            ToolFact("退出码", exitCode.displayText())
        }
        record.stringValue("stop_reason")?.let { reason ->
            ToolFact(
                "停止原因",
                when (reason) {
                    "stopped" -> "已被 stop_command 停止"
                    "timed_out" -> "超时停止"
                    "session_closed" -> "Session 关闭时停止"
                    else -> reason
                },
            )
        }
    }
}

@Composable
private fun TerminalStateRow(record: JsonElement?, args: JsonElement?) {
    Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
        ToolFact(
            "终端 ID",
            record.stringValue("terminal_id") ?: record.stringValue("id") ?: args.stringValue("terminal_id"),
        )
        ToolFact("执行环境", record.stringValue("executor_id") ?: args.stringValue("executor_id"))
        ToolFact("标题", record.stringValue("title"))
        ToolFact("状态", commandStatusLabel(record.stringValue("status")))
    }
}

private fun commandStatusLabel(status: String?): String? = when (status) {
    null -> null
    "running" -> "仍在运行"
    "exited" -> "已退出"
    "failed" -> "执行失败"
    "closed" -> "已关闭"
    else -> status
}
