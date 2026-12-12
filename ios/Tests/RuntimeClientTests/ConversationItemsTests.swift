import RuntimeProtocol
import Testing
@testable import RuntimeClient

struct ConversationItemsTests {
    // Web: getTurnSavedDurations spans the saved items of each turn。
    @Test(arguments: [0, 1, 2])
    func savedDurationIgnoresDraftsAndMissingSaveTime(_ test: Int) {
        let cases: [([(TurnID, Int64?, Ordinal?)], [TurnID: Int64])] = [
            ([("t", 1000, 1), ("t", 4000, 2), ("t", 2500, 3)], ["t": 3000]),
            ([("b", 100, 1), ("t", 1000, 2), ("t", 9000, nil), ("t", 1500, 3)], ["b": 0, "t": 500]),
            ([("t", 2000, nil), ("b", 0, 1)], [:]),
        ]
        let (source, expected) = cases[test]
        let items = source.enumerated().compactMap { index, fields in
            ViewItem(item: textItem("item-\(index)", turn: fields.0, text: "", updatedAt: fields.1), ordinal: fields.2)
        }
        #expect(getTurnSavedDurations(items) == expected)
    }

    // Web: getToolResultsByCallID keys results by call_id。
    @Test func toolResultsAreKeyedByCallID() {
        let entries = [textItem("m", turn: "t", text: "message"), Item.toolResult(.init(id: "r", turnID: "t"), .init(callID: "c1"))]
        let results = getToolResultsByCallID(entries.compactMap { ViewItem(item: $0, ordinal: 1) })
        #expect(Set(results.keys) == ["c1"])
        #expect(results["c1"]?.id == "r")
    }

    // Web: streaming_deltas_publish_once_per_interval_for_3_items 的三种增量载荷。
    @Test(arguments: ["message", "reasoning", "tool_call"])
    func appendsOnlyTheMatchingPayload(_ kind: String) throws {
        let metadata = Item.Metadata(id: "item", turnID: "turn")
        let delta = AgentItemDelta(text: "b", reasoningSummary: ["s2"], reasoningContent: ["r2"], arguments: "}")
        switch kind {
        case "message":
            let item = textItem("item", turn: "turn", text: "a")
            #expect(textOf(ViewItem(item: applyItemDelta(delta, to: item))) == "ab")
        case "reasoning":
            let item = Item.reasoning(metadata, Reasoning(status: .completed, summary: ["s1"], content: ["r1"]))
            guard case .reasoning(_, let value) = applyItemDelta(delta, to: item) else { Issue.record("推理未保留"); return }
            #expect(value?.summary == ["s1", "s2"])
            #expect(value?.content == ["r1", "r2"])
        default:
            let item = Item.toolCall(metadata, ToolCall(callID: "call", name: "demo", arguments: "{"))
            guard case .toolCall(_, let value) = applyItemDelta(delta, to: item) else { Issue.record("工具调用未保留"); return }
            #expect(value?.arguments == "{}")
        }
    }
}
