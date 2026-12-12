package cat.vaala.openvaala.client

import cat.vaala.openvaala.protocol.AgentItemDelta
import cat.vaala.openvaala.protocol.Item
import cat.vaala.openvaala.protocol.Ordinal
import cat.vaala.openvaala.protocol.Reasoning
import cat.vaala.openvaala.protocol.ReasoningStatus
import cat.vaala.openvaala.protocol.ToolCall
import cat.vaala.openvaala.protocol.ToolResult
import cat.vaala.openvaala.protocol.TurnID
import org.junit.jupiter.api.Assertions.assertEquals
import org.junit.jupiter.api.Assertions.assertInstanceOf
import org.junit.jupiter.api.Test

class ConversationItemsTest {
    @Test
    fun savedDurationIgnoresDraftsAndMissingSaveTime() {
        data class Entry(val turn: TurnID, val updatedAt: Long?, val ordinal: Ordinal?)
        val cases = listOf(
            listOf(Entry("t", 1000L, 1uL), Entry("t", 4000L, 2uL), Entry("t", 2500L, 3uL)) to mapOf("t" to 3000L),
            listOf(Entry("b", 100L, 1uL), Entry("t", 1000L, 2uL), Entry("t", 9000L, null), Entry("t", 1500L, 3uL)) to mapOf("b" to 0L, "t" to 500L),
            listOf(Entry("t", 2000L, null), Entry("b", 0L, 1uL)) to emptyMap(),
        )
        for ((index, pair) in cases.withIndex()) {
            val (source, expected) = pair
            val items = source.mapIndexedNotNull { idx, entry ->
                ViewItem.create(textItem("item-$idx", turn = entry.turn, text = "", updatedAt = entry.updatedAt), ordinal = entry.ordinal)
            }
            assertEquals(expected, getTurnSavedDurations(items), "case $index")
        }
    }

    @Test
    fun toolResultsAreKeyedByCallID() {
        val entries = listOf(
            textItem("m", turn = "t", text = "message"),
            Item.ToolResult(Item.Metadata(id = "r", turnID = "t"), ToolResult(callID = "c1")),
        )
        val results = getToolResultsByCallId(entries.mapNotNull { ViewItem.create(it, ordinal = 1uL) })
        assertEquals(setOf("c1"), results.keys)
        assertEquals("r", results["c1"]?.id)
    }

    @Test
    fun appendsOnlyTheMatchingPayload() {
        val metadata = Item.Metadata(id = "item", turnID = "turn")
        val delta = AgentItemDelta(
            text = "b",
            reasoningSummary = listOf("s2"),
            reasoningContent = listOf("r2"),
            arguments = "}",
        )
        val msg = applyItemDelta(delta, textItem("item", turn = "turn", text = "a"))
        assertEquals("ab", textOf(ViewItem.create(msg)))

        val reasoning = applyItemDelta(
            delta,
            Item.Reasoning(metadata, Reasoning(status = ReasoningStatus.Completed, summary = listOf("s1"), content = listOf("r1"))),
        )
        val updatedReasoning = assertInstanceOf(Item.Reasoning::class.java, reasoning)
        assertEquals(listOf("s1", "s2"), updatedReasoning.payload?.summary)
        assertEquals(listOf("r1", "r2"), updatedReasoning.payload?.content)

        val tool = applyItemDelta(
            delta,
            Item.ToolCall(metadata, ToolCall(callID = "call", name = "demo", arguments = "{")),
        )
        val updatedTool = assertInstanceOf(Item.ToolCall::class.java, tool)
        assertEquals("{}", updatedTool.payload?.arguments)
    }
}
