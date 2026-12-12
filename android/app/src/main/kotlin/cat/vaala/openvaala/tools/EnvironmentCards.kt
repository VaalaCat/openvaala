package cat.vaala.openvaala.tools

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import cat.vaala.openvaala.LocalAppColors
import cat.vaala.openvaala.MarkdownMessage
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement

// EnvironmentCardBody 渲染 4 个执行环境与技能工具卡：list_executors/list_skills/search_skills/get_skill。
@Composable
internal fun EnvironmentCardBody(
    kind: ToolKind,
    args: JsonElement?,
    result: JsonElement?,
) {
    val colors = LocalAppColors.current
    when (kind) {
        ToolKind.ListExecutors -> {
            val records = result.arrayValue("executors").orEmpty()
            val defaultId = result.stringValue("default_executor_id")
            if (result != null) {
                Text("${records.size} 个执行环境", color = colors.secondaryInk, fontSize = 12.5.sp)
            }
            records.forEachIndexed { idx, exec ->
                if (idx > 0) HorizontalDivider(thickness = 0.5.dp, color = colors.hairline)
                val id = exec.stringValue("id") ?: "执行环境"
                Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        Text(id, color = colors.ink, fontSize = 13.5.sp, fontWeight = FontWeight.SemiBold)
                        if (id == defaultId) {
                            Text("默认", color = colors.secondaryInk, fontSize = 12.sp)
                        }
                    }
                    ToolFact("类型", exec.stringValue("kind"))
                    ToolFact("工作目录", exec.stringValue("workspace_directory"))
                    ToolFact("说明", exec.stringValue("description"))
                    if (exec.boolTrue("is_dynamic")) {
                        Text("动态环境", color = colors.secondaryInk, fontSize = 12.sp)
                    }
                    exec.arrayValue("tools")?.let { tools ->
                        ToolFact("工具", "${tools.size} 项")
                    }
                    exec.arrayValue("mcp_servers").orEmpty().forEach { server ->
                        ToolFact(
                            server.stringValue("server_id") ?: "MCP",
                            server.stringValue("error") ?: server.stringValue("status"),
                            isError = server.stringValue("error") != null,
                        )
                    }
                }
            }
        }
        ToolKind.ListSkills, ToolKind.SearchSkills -> {
            ToolFact("查询", args.stringValue("query"))
            val skills = result.arrayValue("skills") ?: (result as? JsonArray) ?: emptyList()
            if (result != null) {
                Text("${skills.size} 项技能", color = colors.secondaryInk, fontSize = 12.5.sp)
            }
            skills.forEach { skill ->
                Column(verticalArrangement = Arrangement.spacedBy(3.dp)) {
                    Text(
                        text = skill.stringValue("name") ?: skill.stringOrNull() ?: "技能",
                        color = colors.ink,
                        fontSize = 13.5.sp,
                        fontWeight = FontWeight.SemiBold,
                    )
                    ToolFact("说明", skill.stringValue("description"))
                    ToolFact("来源", skill.stringValue("source") ?: skill.stringValue("path"))
                }
            }
        }
        ToolKind.GetSkill -> {
            val file = args.stringValue("file")
            ToolFact("技能", args.stringValue("name"))
            ToolFact("文件", file)
            val text = result.stringOrNull() ?: result.stringValue("text")
            if (!text.isNullOrEmpty()) {
                if (file == null || file.lowercase().endsWith(".md")) {
                    MarkdownMessage(text = text, isStreaming = false)
                } else {
                    ToolOutputBlock(title = "文件内容", text = text)
                }
            }
        }
        else -> Unit
    }
}
