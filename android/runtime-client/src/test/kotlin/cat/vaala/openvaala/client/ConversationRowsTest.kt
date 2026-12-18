package cat.vaala.openvaala.client

import cat.vaala.openvaala.protocol.Address
import cat.vaala.openvaala.protocol.IdentityKind
import cat.vaala.openvaala.protocol.AgentRelation
import cat.vaala.openvaala.protocol.AgentSender
import cat.vaala.openvaala.protocol.Item
import cat.vaala.openvaala.protocol.ItemID
import cat.vaala.openvaala.protocol.Message
import cat.vaala.openvaala.protocol.Ordinal
import cat.vaala.openvaala.protocol.ToolCall
import cat.vaala.openvaala.protocol.ToolResult
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import org.junit.jupiter.api.Assertions.assertEquals
import org.junit.jupiter.api.Test

class ConversationRowsTest {
    private data class Example(
        val name: String,
        val items: List<ViewItem>,
        val seams: Set<ItemID> = emptySet(),
        val settings: ProcessAggregation = ProcessAggregation(),
        val want: List<String>,
    )

    private fun view(key: String, kind: String, turn: String = "t", ordinal: Ordinal? = null): ViewItem {
        val meta = Item.Metadata(id = key, turnID = turn, modelCallID = if (kind == "reply") "model" else null)
        val item: Item = when (kind) {
            "thinking" -> Item.Reasoning(meta, null)
            "call" -> Item.ToolCall(meta, ToolCall(callID = key, name = "read_file", arguments = "{}"))
            "result" -> Item.ToolResult(meta, ToolResult(callID = if (key == "result") "call" else "missing"))
            "model-result" -> Item.ModelCallResult(meta)
            "error" -> Item.ModelError(meta, null)
            "reset" -> Item.EncryptedReasoningRejected(meta)
            "notice" -> Item.Unknown("notice", JsonObject(mapOf("id" to JsonPrimitive(key), "turn_id" to JsonPrimitive(turn))))
            else -> {
                val sender = if (kind == "parent") AgentSender(relation = AgentRelation.Ancestor) else null
                Item.Message(
                    meta,
                    Message(
                        from = Address(kind = if (kind == "user") IdentityKind.User else IdentityKind.Agent, id = "sender"),
                        agentSender = sender,
                    ),
                )
            }
        }
        return requireNotNull(ViewItem.create(item, ordinal = ordinal))
    }

    @Test
    fun groupsLikeWeb() {
        val thinking = view("thinking", "thinking")
        val call = view("call", "call")
        val next = view("next", "call")
        val result = view("result", "result")
        val orphan = view("orphan", "result")
        val reply = view("reply", "reply")
        val final = view("final", "reply")
        val child = view("child", "agent")
        val parent = view("parent", "parent")
        val user = view("user", "user")
        val notice = view("notice", "notice")
        val other = view("other", "thinking", turn = "other")
        val first = view("first", "error", ordinal = 2uL)
        val second = view("second", "error", ordinal = 3uL)
        val reset = view("reset", "reset")
        val items = listOf(parent, thinking, reply, call, orphan, child, final)

        val examples = listOf(
            Example("pair_and_preserve_call_order", listOf(thinking, call, next, result, reply), want = listOf("[thinking,call+result,next]", "reply")),
            Example("user_breaks_group", listOf(thinking, call, user, next), want = listOf("[thinking,call]", "user", "[next]")),
            Example("reply_separates_process_groups", listOf(thinking, call, reply, child, next, final), want = listOf("[thinking,call]", "reply", "[child,next]", "final")),
            Example("only_replies", listOf(reply, final), want = listOf("reply", "final")),
            Example("reply_at_start", listOf(reply, thinking, call), want = listOf("reply", "[thinking,call]")),
            Example("change_breaks_group", listOf(call, notice, next), want = listOf("[call]", "notice", "[next]")),
            Example("unknown_and_orphan_remain", listOf(orphan, view("fork", "notice", turn = ""), notice), want = listOf("[orphan]", "fork", "notice")),
            Example("page_seam_preserves_existing_group_start", listOf(thinking, call, next), seams = setOf("call"), want = listOf("[thinking]", "[call,next]")),
            Example("interleaved_turns_keep_order", listOf(thinking, other, call), want = listOf("[thinking]", "[other]", "[call]")),
            Example("defaults", items, want = listOf("parent", "[thinking]", "reply", "[call,orphan,child]", "final")),
            Example("without_reasoning", items, settings = ProcessAggregation(reasoning = false), want = listOf("parent", "thinking", "reply", "[call,orphan,child]", "final")),
            Example("without_tools", items, settings = ProcessAggregation(tools = false), want = listOf("parent", "[thinking]", "reply", "call", "orphan", "[child]", "final")),
            Example("neither_message_type", items, settings = ProcessAggregation(subagentMessages = false), want = listOf("parent", "[thinking]", "reply", "[call,orphan]", "child", "final")),
            Example("both_message_types", items, settings = ProcessAggregation(progressReplies = true), want = listOf("parent", "[thinking,reply,call,orphan,child]", "final")),
            Example("only_progress_replies", items, settings = ProcessAggregation(progressReplies = true, subagentMessages = false), want = listOf("parent", "[thinking,reply,call,orphan]", "child", "final")),
            Example("later_tool", listOf(reply, call), settings = ProcessAggregation(progressReplies = true), want = listOf("[reply,call]")),
            Example("later_reply", listOf(reply, final), settings = ProcessAggregation(progressReplies = true), want = listOf("[reply]", "final")),
            Example("other_turn", listOf(reply, other), settings = ProcessAggregation(progressReplies = true), want = listOf("reply", "[other]")),
            Example("recovery_only", listOf(first, reset, final), want = listOf("![first]", "[reset]", "final")),
            Example("recovery_with_steps", listOf(first, reset, thinking, call, final), want = listOf("![first]", "[reset,thinking,call]", "final")),
            Example("different_errors_remain_members", listOf(first, second), want = listOf("![first,second]")),
            Example("ordinary_item_breaks_group", listOf(first, notice, second), want = listOf("![first]", "notice", "![second]")),
            Example("paired_result_still_breaks_raw_adjacency", listOf(call, first, result, second), want = listOf("[call+result]", "![first]", "![second]")),
            Example("turns_are_separate", listOf(first, view("other", "error", turn = "other", ordinal = 3uL)), want = listOf("![first]", "![other]")),
            Example("missing_history_breaks_group", listOf(first, view("later", "error", ordinal = 4uL)), want = listOf("![first]", "![later]")),
            Example("loaded_page_seam_preserves_group_identity", listOf(first, second), seams = setOf("second"), want = listOf("![first]", "![second]")),
            Example("tools_and_errors_have_separate_groups", listOf(call, first, second), want = listOf("[call]", "![first,second]")),
        )

        for (example in examples) {
            val rows = conversationRows(example.items, pageSeams = example.seams, aggregation = example.settings)
            val actual = rows.map { row ->
                val labels = row.members.map { member ->
                    member.view.id + (member.result?.let { "+" + it.id } ?: "")
                }
                when (row.group) {
                    null -> labels.joinToString("")
                    ConversationMessageRow.Group.Process -> "[${labels.joinToString(",")}]"
                    ConversationMessageRow.Group.ModelErrors -> "![${labels.joinToString(",")}]"
                }
            }
            assertEquals(example.want, actual, example.name)
        }
    }
}
