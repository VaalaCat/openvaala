package cat.vaala.openvaala.tools

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.IntrinsicSize
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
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
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import cat.vaala.openvaala.AppIcon
import cat.vaala.openvaala.JetBrainsMonoFamily
import cat.vaala.openvaala.LocalAppColors
import cat.vaala.openvaala.R
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject

// FileCardBody 渲染 6 个文件与搜索工具卡：read_file/edit_file/write_file/apply_patch/glob/grep。
@Composable
internal fun FileCardBody(
    kind: ToolKind,
    args: JsonElement?,
    result: JsonElement?,
) {
    val colors = LocalAppColors.current
    when (kind) {
        ToolKind.ReadFile -> {
            val path = result.stringValue("path") ?: args.stringValue("path")
            ToolFact("路径", path)
            val content = result.stringValue("content") ?: result.stringOrNull()
            val lines = remember(content) { content?.let(ReadFileLines::parse) }
            Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                if (lines?.first != null && lines.last != null) {
                    val range = if (lines.first == lines.last) "${lines.first}" else "${lines.first}–${lines.last}"
                    ToolFact("行范围", range)
                }
                ToolFact("字节数", result.fieldDisplay("size"))
                ToolFact("图片类型", result.stringValue("mime_type"))
                val w = result.fieldDisplay("width")
                val h = result.fieldDisplay("height")
                if (w != null && h != null) {
                    ToolFact("尺寸", "$w × $h")
                }
            }
            if (result.boolTrue("truncated")) {
                Text("文件内容已截断", color = colors.secondaryInk, fontSize = 12.sp)
            }
            if (result.boolTrue("compressed")) {
                Text("图片已压缩", color = colors.secondaryInk, fontSize = 12.sp)
            }
            if (lines != null) {
                val ext = path?.substringAfterLast('.', missingDelimiterValue = "")?.lowercase()?.ifEmpty { null }
                ToolOutputBlock(title = "文件内容", text = lines.text, language = ext)
            }
            if (result.boolFalse("eof")) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    AppIcon(R.drawable.ic_more_horiz, null, Modifier.size(16.dp), colors.secondaryInk)
                    Text("还有更多行", color = colors.secondaryInk, fontSize = 12.5.sp)
                }
            }
        }
        ToolKind.EditFile, ToolKind.WriteFile -> {
            val path = result.stringValue("path") ?: args.stringValue("path") ?: args.stringValue("file_path")
            if (args.stringValue("path") == null && args.stringValue("file_path") == null) {
                ToolFact("路径", path)
            }
            val diff = result.stringValue("patch") ?: result.stringValue("diff") ?: args.stringValue("patch")
            if (!diff.isNullOrEmpty()) {
                PatchLinesBlock(lines = diff.split('\n'))
            } else if (kind == ToolKind.EditFile) {
                (args.stringValue("old_string") ?: args.stringValue("old_text"))?.let {
                    ToolOutputBlock("替换前", it)
                }
                (args.stringValue("new_string") ?: args.stringValue("new_text"))?.let {
                    ToolOutputBlock("替换后", it)
                }
            } else {
                val content = args.stringValue("content") ?: args.stringValue("text") ?: result.stringValue("content")
                if (!content.isNullOrEmpty()) {
                    val ext = path?.substringAfterLast('.', missingDelimiterValue = "")?.lowercase()?.ifEmpty { null }
                    ToolOutputBlock("写入内容", content, language = ext)
                }
            }
            ToolFact("结果", result.stringValue("message") ?: result.stringOrNull())
        }
        ToolKind.ApplyPatch -> {
            val record = remember(args) { PatchRecord.parse(args.stringValue("patch").orEmpty()) }
            val problem = (result as? JsonObject)?.get("problem")
            if (problem != null) {
                val detail = problem.stringValue("message") ?: problem.stringValue("error") ?: problem.displayText()
                ToolFact("补丁未完整应用", detail, isError = true)
            }
            val applied = remember(result) {
                listOf("added", "updated", "deleted").flatMap { key ->
                    result.arrayValue(key)?.mapNotNull { it.stringOrNull() }.orEmpty()
                }.toSet()
            }
            record.files.forEach { file ->
                val op = when (file.action) {
                    "Add" -> "新增"
                    "Delete" -> "删除"
                    else -> "更新"
                }
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Text(op, color = colors.ink, fontSize = 12.sp)
                    if (result != null && !applied.contains(file.path)) {
                        Text("未应用", color = colors.secondaryInk, fontSize = 12.sp)
                    }
                    Spacer(Modifier.weight(1f))
                    Text("+${file.additions}", color = colors.success, fontSize = 12.sp, fontFamily = JetBrainsMonoFamily)
                    Text("−${file.removals}", color = colors.danger, fontSize = 12.sp, fontFamily = JetBrainsMonoFamily)
                }
                Text(file.path, color = colors.ink, fontSize = 13.sp)
                if (file.lines.isNotEmpty()) {
                    PatchLinesBlock(lines = file.lines)
                }
            }
        }
        ToolKind.Glob, ToolKind.Grep -> {
            ToolFact("匹配条件", args.stringValue("pattern"))
            ToolFact("搜索位置", args.stringValue("path"))
            ToolFact("文件筛选", args.stringValue("glob"))
            val matches = result.arrayValue(if (kind == ToolKind.Glob) "paths" else "matches").orEmpty()
            if (result != null) {
                Text("${matches.size} 条匹配", color = colors.secondaryInk, fontSize = 12.5.sp)
            }
            val lines = matches.mapNotNull { entry ->
                if (kind == ToolKind.Glob) {
                    entry.stringOrNull()
                } else {
                    val filePath = entry.stringValue("path") ?: return@mapNotNull null
                    val lineNo = entry.fieldDisplay("line").orEmpty()
                    val text = entry.stringValue("text").orEmpty()
                    "$filePath:$lineNo: $text"
                }
            }
            if (lines.isNotEmpty()) {
                ToolOutputBlock("匹配结果", lines.joinToString("\n"))
            }
            if (result.boolTrue("truncated")) {
                Text("匹配结果已截断", color = colors.secondaryInk, fontSize = 12.sp)
            }
        }
        else -> Unit
    }
}

internal data class ReadFileLines(
    val text: String,
    val first: Int?,
    val last: Int?,
) {
    companion object {
        fun parse(raw: String): ReadFileLines {
            val numbers = mutableListOf<Int>()
            val stripped = raw.split('\n').joinToString("\n") { line ->
                val sep = line.indexOf(": ")
                val num = if (sep > 0) line.substring(0, sep).toIntOrNull() else null
                if (num != null) {
                    numbers.add(num)
                    line.substring(sep + 2)
                } else {
                    line
                }
            }
            return ReadFileLines(text = stripped, first = numbers.firstOrNull(), last = numbers.lastOrNull())
        }
    }
}

internal data class PatchRecord(val files: List<PatchFile>) {
    data class PatchFile(
        val action: String,
        val path: String,
        val lines: MutableList<String> = mutableListOf(),
    ) {
        val additions: Int get() = lines.count { it.startsWith("+") }
        val removals: Int get() = lines.count { it.startsWith("-") }
    }

    companion object {
        private val actions = listOf("Add", "Update", "Delete")

        fun parse(source: String): PatchRecord {
            val files = mutableListOf<PatchFile>()
            for (line in source.split('\n')) {
                val action = actions.firstOrNull { line.startsWith("*** $it File: ") }
                if (action != null) {
                    val path = line.removePrefix("*** $action File: ").trim()
                    files.add(PatchFile(action = action, path = path))
                } else if (files.isNotEmpty() && line != "*** End Patch" && line != "*** End of File" && line.isNotEmpty()) {
                    files.last().lines.add(line)
                }
            }
            return PatchRecord(files)
        }
    }
}

@Composable
private fun PatchLinesBlock(lines: List<String>) {
    val colors = LocalAppColors.current
    var showsAll by remember(lines) { mutableStateOf(false) }
    val visible = if (showsAll) lines else lines.take(18)
    val shape = RoundedCornerShape(10.dp)

    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .clip(shape)
                .background(colors.sheet)
                .border(0.5.dp, colors.hairline, shape)
                .horizontalScroll(rememberScrollState())
                .padding(vertical = 6.dp),
            propagateMinConstraints = true,
        ) {
            Column(modifier = Modifier.width(IntrinsicSize.Max)) {
                visible.forEach { line ->
                    val bg = when {
                        line.startsWith("+") -> colors.success.copy(alpha = 0.14f)
                        line.startsWith("-") -> colors.danger.copy(alpha = 0.14f)
                        else -> Color.Transparent
                    }
                    Text(
                        text = line,
                        color = colors.ink,
                        fontSize = 12.sp,
                        lineHeight = 17.sp,
                        fontFamily = JetBrainsMonoFamily,
                        modifier = Modifier
                            .fillMaxWidth()
                            .background(bg)
                            .padding(horizontal = 10.dp, vertical = 2.dp),
                    )
                }
            }
        }
        if (lines.size > 18) {
            Text(
                text = if (showsAll) "收起补丁" else "展开完整补丁",
                color = colors.secondaryInk,
                fontSize = 12.sp,
                modifier = Modifier
                    .clickable { showsAll = !showsAll }
                    .padding(vertical = 2.dp),
            )
        }
    }
}
