package cat.vaala.openvaala.tools

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import cat.vaala.openvaala.LocalAppColors
import cat.vaala.openvaala.MarkdownMessage
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject

// WorldCardBody 渲染 6 个 World 跨节点通信工具卡，展示投递状态、回复与远端错误。
@Composable
internal fun WorldCardBody(
    kind: ToolKind,
    args: JsonElement?,
    result: JsonElement?,
) {
    val colors = LocalAppColors.current
    when (kind) {
        ToolKind.SendWorldMessage, ToolKind.GetWorldMessage -> {
            ToolFact("联系人", args.stringValue("to"))
            ToolFact("主题", args.stringValue("subject"))
            args.stringValue("message")?.let { MarkdownMessage(text = it, isStreaming = false) }
            ToolFact("投递错误", result.stringValue("error_text") ?: result.stringValue("error"), isError = true)
            val messages: List<JsonElement> = result.arrayValue("messages")
                ?: (result as? JsonArray)
                ?: listOfNotNull(result)
            messages.forEach { msg ->
                Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                    ToolFact("消息", msg.stringValue("message_id") ?: args.stringValue("message_id"))
                    ToolFact("线程", msg.stringValue("thread_id") ?: args.stringValue("thread_id"))
                    msg.stringValue("status")?.let { status ->
                        ToolFact("投递状态", worldDeliveryStatusLabel(status))
                    }
                    val reply = msg.stringValue("reply_body")
                        ?: msg.stringValue("reply")
                        ?: msg.stringValue("text")
                        ?: msg.stringOrNull()
                    if (!reply.isNullOrEmpty()) {
                        MarkdownMessage(text = reply, isStreaming = false)
                    }
                    val errObj = (msg as? JsonObject)?.get("error")
                    val remoteError = msg.stringValue("error_text")
                        ?: msg.stringValue("error")
                        ?: errObj.stringValue("message")
                        ?: msg.stringValue("error_code")
                    ToolFact("远端错误", remoteError, isError = true)
                }
            }
        }
        ToolKind.ListWorldPeers, ToolKind.InspectWorldPeer -> {
            val peers: List<JsonElement> = result.arrayValue("peers")
                ?: (result as? JsonArray)
                ?: if (kind == ToolKind.InspectWorldPeer) listOfNotNull(result) else emptyList()
            if (result != null && kind == ToolKind.ListWorldPeers) {
                Text("${peers.size} 位联系人", color = colors.secondaryInk, fontSize = 12.5.sp)
            }
            peers.forEach { peer ->
                ToolFact("联系人", peer.stringValue("name") ?: peer.stringValue("node_name"))
                ToolFact(
                    "地址",
                    peer.stringValue("address")
                        ?: peer.stringValue("node_addr")
                        ?: peer.stringValue("to")
                        ?: args.stringValue("to"),
                )
                val online = (peer as? JsonObject)?.get("online")
                val statusText = peer.stringValue("status")
                    ?: if (online != null) (if (peer.boolTrue("online")) "在线" else "离线") else null
                ToolFact("状态", statusText)
                ToolFact("说明", peer.stringValue("description"))
                peer.arrayValue("targets").orEmpty().forEach { target ->
                    ToolFact(
                        target.stringValue("name") ?: "目标",
                        target.stringValue("description") ?: target.stringValue("visibility"),
                    )
                }
                peer.arrayValue("agents").orEmpty().forEach { agent ->
                    ToolFact("Agent", agent.stringValue("name") ?: agent.stringOrNull())
                }
                peer.arrayValue("conversations").orEmpty().forEach { conv ->
                    ToolFact("远程对话", conv.stringValue("title") ?: conv.stringValue("conversation_id"))
                }
            }
        }
        ToolKind.ReadWorldConversation -> {
            ToolFact("目标", args.stringValue("to") ?: args.stringValue("thread_id"))
            ToolFact("对话", args.stringValue("conversation_id"))
            ToolHistoryRows(items = result.arrayValue("items").orEmpty())
            ToolFact("下一页游标", result.fieldDisplay("next_cursor"))
        }
        ToolKind.InterruptWorldSession -> {
            ToolFact("目标", args.stringValue("to") ?: args.stringValue("thread_id"))
            ToolFact("远程会话", result.stringValue("session_id") ?: args.stringValue("session_id"))
            ToolFact("轮次", result.stringValue("turn_id"))
            ToolFact("状态", result.stringValue("status"))
        }
        else -> Unit
    }
}

private fun worldDeliveryStatusLabel(status: String): String = when (status) {
    "pending_offline" -> "等待对端上线"
    "pending" -> "等待投递"
    "sent" -> "已发送"
    "delivered" -> "已送达"
    "replied" -> "已回复"
    "failed" -> "投递失败"
    else -> status
}
