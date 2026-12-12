package cat.vaala.openvaala.client

import cat.vaala.openvaala.protocol.AgentItemDelta
import cat.vaala.openvaala.protocol.AgentToolProgress
import cat.vaala.openvaala.protocol.Content
import cat.vaala.openvaala.protocol.Item
import cat.vaala.openvaala.protocol.ItemID
import cat.vaala.openvaala.protocol.Ordinal
import cat.vaala.openvaala.protocol.ExecutionStreamType
import cat.vaala.openvaala.protocol.TurnID
import java.util.UUID
import kotlinx.serialization.json.JsonPrimitive

// ViewItem 是消息列的一项，已保存和生成中的同一 Item 共用 ID。
data class ViewItem(
    val id: ItemID,
    val item: Item,
    val turnId: TurnID,
    val ordinal: Ordinal? = null,
    val itemIndex: Int? = null,
    val isStreaming: Boolean = false,
    val contentId: String = UUID.randomUUID().toString(),
) {
    companion object {
        fun create(
            item: Item,
            ordinal: Ordinal? = null,
            itemIndex: Int? = null,
            isStreaming: Boolean = false,
        ): ViewItem? {
            // 1. 已知和未知种类共用线上位置与身份。
            val metadata = item.metadata
            val (id, turnId) = if (metadata != null) {
                metadata.id to metadata.turnID
            } else if (item is Item.Unknown) {
                val idValue = (item.fields["id"] as? JsonPrimitive)?.takeIf { it.isString }?.content ?: return null
                val turnValue = (item.fields["turn_id"] as? JsonPrimitive)?.takeIf { it.isString }?.content ?: return null
                idValue to turnValue
            } else {
                return null
            }
            return ViewItem(
                id = id,
                item = item,
                turnId = turnId,
                ordinal = ordinal,
                itemIndex = itemIndex,
                isStreaming = isStreaming,
            )
        }
    }
}

// applyItemDelta 把增量追加到消息第一段、推理各自的片段，或工具参数末尾。
internal fun applyItemDelta(delta: AgentItemDelta, item: Item): Item = when (item) {
    is Item.Message -> {
        val message = item.payload ?: return item
        val content = message.content ?: return item
        val first = content.firstOrNull() as? Content.Text ?: return item
        val text = first.payload ?: return item
        val updatedContent = content.toMutableList()
        updatedContent[0] = Content.Text(text.copy(text = text.text + (delta.text ?: "")))
        item.copy(payload = message.copy(content = updatedContent))
    }
    is Item.Reasoning -> {
        val reasoning = item.payload ?: return item
        item.copy(
            payload = reasoning.copy(
                summary = (reasoning.summary ?: emptyList()) + (delta.reasoningSummary ?: emptyList()),
                content = (reasoning.content ?: emptyList()) + (delta.reasoningContent ?: emptyList()),
            ),
        )
    }
    is Item.ToolCall -> {
        val call = item.payload ?: return item
        item.copy(payload = call.copy(arguments = call.arguments + (delta.arguments ?: "")))
    }
    else -> item
}

// putDraft 原位更新同 ID 或同一生成位置的草稿，保留已保存内容。
internal fun putDraft(item: Item, index: Int, isStreaming: Boolean, items: MutableList<ViewItem>) {
    val draft = ViewItem.create(item, itemIndex = index, isStreaming = isStreaming) ?: return
    val existing = items.indexOfLast {
        it.id == draft.id || (it.ordinal == null && it.turnId == draft.turnId && it.itemIndex == index)
    }
    if (existing != -1) {
        if (items[existing].ordinal == null) {
            items[existing] = draft
        }
    } else {
        items.add(draft)
    }
}

// mergeToolProgress 追加并截取终端输出尾部 200 KiB，其他载荷直接用最新一段。
internal fun mergeToolProgress(progress: AgentToolProgress, previous: AgentToolProgress?): AgentToolProgress {
    if (progress.stream != ExecutionStreamType.Terminal) return progress
    val prefix = (previous?.content as? JsonPrimitive)?.takeIf { it.isString }?.content ?: return progress
    val suffix = (progress.content as? JsonPrimitive)?.takeIf { it.isString }?.content ?: return progress
    val combined = prefix + suffix
    val trimmed = if (combined.length > 200 * 1024) combined.takeLast(200 * 1024) else combined
    return progress.copy(content = JsonPrimitive(trimmed))
}

// getToolResultsByCallId 返回消息列中每个 call ID 对应的最后一条工具结果。
fun getToolResultsByCallId(items: List<ViewItem>): Map<String, ViewItem> {
    val results = LinkedHashMap<String, ViewItem>()
    for (view in items) {
        val item = view.item
        if (item is Item.ToolResult) {
            val callId = item.payload?.callID
            if (!callId.isNullOrEmpty()) {
                results[callId] = view
            }
        }
    }
    return results
}

// getTurnSavedDurations 返回每轮最早到最晚已保存 Item 时间的毫秒差。
fun getTurnSavedDurations(items: List<ViewItem>): Map<TurnID, Long> {
    val ranges = LinkedHashMap<TurnID, Pair<Long, Long>>()
    for (view in items) {
        if (view.ordinal == null) continue
        val timestamp = view.item.metadata?.updatedAt ?: continue
        if (timestamp == 0L) continue
        val previous = ranges[view.turnId]
        ranges[view.turnId] = if (previous == null) {
            timestamp to timestamp
        } else {
            minOf(previous.first, timestamp) to maxOf(previous.second, timestamp)
        }
    }
    return ranges.mapValues { (_, range) -> range.second - range.first }
}
