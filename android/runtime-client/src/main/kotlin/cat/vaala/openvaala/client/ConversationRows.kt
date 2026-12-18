package cat.vaala.openvaala.client

import cat.vaala.openvaala.protocol.IdentityKind
import cat.vaala.openvaala.protocol.AgentRelation
import cat.vaala.openvaala.protocol.Item
import cat.vaala.openvaala.protocol.ItemID
import cat.vaala.openvaala.protocol.ItemKind
import cat.vaala.openvaala.protocol.TurnID

// ProcessAggregation 与 Web/iOS 使用相同的开关与默认值。
data class ProcessAggregation(
    val reasoning: Boolean = true,
    val tools: Boolean = true,
    val progressReplies: Boolean = false,
    val subagentMessages: Boolean = true,
)

data class ConversationRowMember(
    val view: ViewItem,
    val result: ViewItem?,
)

data class ConversationMessageRow(
    val id: ItemID,
    val turnId: TurnID,
    val segment: Int,
    val group: Group?,
    val members: List<ConversationRowMember>,
) {
    enum class Group { Process, ModelErrors }
}

// conversationRows 按 Web 的原始 Item 次序分组，折叠组沿用首成员 ID。
fun conversationRows(
    items: List<ViewItem>,
    pageSeams: Set<ItemID> = emptySet(),
    aggregation: ProcessAggregation = ProcessAggregation(),
): List<ConversationMessageRow> {
    // 1. 记录所有工具配对和每轮最后一步。
    val results = getToolResultsByCallId(items)
    val callIds = HashSet<String>()
    val lastSteps = HashMap<TurnID, Int>()
    for ((index, view) in items.withIndex()) {
        val item = view.item
        if (item is Item.ToolCall) {
            val callId = item.payload?.callID
            if (!callId.isNullOrEmpty()) callIds.add(callId)
        }
        if (aggregation.progressReplies && view.turnId.isNotEmpty() &&
            (item.kind == ItemKind.ToolCall || item.kind == ItemKind.Reasoning || isModelReply(item))
        ) {
            lastSteps[view.turnId] = index
        }
    }

    // 2. 仅同段内相邻的过程行合并；模型错误还要在原始日志中紧邻。
    val rows = mutableListOf<ConversationMessageRow>()
    var segmentTurnId: TurnID? = null
    var segmentStart = 0
    var segment = 0
    for ((index, view) in items.withIndex()) {
        if (view.turnId.isNotEmpty() && segmentTurnId != view.turnId) {
            segmentTurnId = view.turnId
            segmentStart = rows.size
            segment += 1
        }
        if (view.item.kind == ItemKind.ModelCallResult) continue
        if (view.item is Item.ToolResult) {
            val callId = view.item.payload?.callID
            if (callId != null && callIds.contains(callId)) continue
        }
        val pairedResult = if (view.item is Item.ToolCall) {
            view.item.payload?.callID?.let { results[it] }
        } else {
            null
        }
        val member = ConversationRowMember(view = view, result = pairedResult)

        var group: ConversationMessageRow.Group? = null
        if (view.turnId.isNotEmpty()) {
            when (val item = view.item) {
                is Item.ModelError -> group = ConversationMessageRow.Group.ModelErrors
                is Item.EncryptedReasoningRejected -> group = ConversationMessageRow.Group.Process
                is Item.Reasoning -> if (aggregation.reasoning) group = ConversationMessageRow.Group.Process
                is Item.ToolCall, is Item.ToolResult -> if (aggregation.tools) group = ConversationMessageRow.Group.Process
                is Item.Message -> {
                    if (isModelReply(item)) {
                        if (aggregation.progressReplies && (lastSteps[view.turnId] ?: -1) > index) {
                            group = ConversationMessageRow.Group.Process
                        }
                    } else if (item.payload?.from?.kind != IdentityKind.User &&
                        aggregation.subagentMessages &&
                        item.payload?.agentSender?.relation != AgentRelation.Ancestor
                    ) {
                        group = ConversationMessageRow.Group.Process
                    }
                }
                else -> Unit
            }
        } else {
            segmentTurnId = null
        }

        var adjacentError = false
        if (index > 0 && items[index - 1].item.kind == ItemKind.ModelError) {
            val earlier = items[index - 1].ordinal
            val later = view.ordinal
            adjacentError = if (earlier != null && later != null) {
                later > earlier && (later - earlier) == 1uL
            } else {
                true
            }
        }

        val lastRow = rows.lastOrNull()
        if (group != null &&
            rows.size > segmentStart &&
            lastRow?.group == group &&
            !pageSeams.contains(view.id) &&
            (group == ConversationMessageRow.Group.Process || adjacentError)
        ) {
            rows[rows.lastIndex] = lastRow.copy(members = lastRow.members + member)
        } else {
            rows.add(
                ConversationMessageRow(
                    id = view.id,
                    turnId = view.turnId,
                    segment = segment,
                    group = group,
                    members = listOf(member),
                ),
            )
        }
    }
    return rows
}

private fun isModelReply(item: Item): Boolean {
    if (item !is Item.Message) return false
    return item.payload?.from?.kind != IdentityKind.User && !item.metadata.modelCallID.isNullOrEmpty()
}
