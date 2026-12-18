import RuntimeProtocol
import Testing
@testable import RuntimeClient

struct ConversationRowsTests {
    struct Example {
        let name: String
        let items: [ViewItem]
        let seams: Set<ItemID>
        let settings: ProcessAggregation
        let want: [String]

        init(_ name: String, _ items: [ViewItem], seams: Set<ItemID> = [], settings: ProcessAggregation = .init(), _ want: [String]) {
            self.name = name; self.items = items; self.seams = seams; self.settings = settings; self.want = want
        }
    }

    static var examples: [Example] {
        func view(_ key: String, _ kind: String, turn: String = "t", ordinal: Ordinal? = nil) -> ViewItem {
            let meta = Item.Metadata(id: key, turnID: turn, modelCallID: kind == "reply" ? "model" : nil)
            let item: Item
            switch kind {
            case "thinking": item = .reasoning(meta, nil)
            case "call": item = .toolCall(meta, ToolCall(callID: key, name: "read_file", arguments: "{}"))
            case "result": item = .toolResult(meta, ToolResult(callID: key == "result" ? "call" : "missing"))
            case "model-result": item = .modelCallResult(meta)
            case "error": item = .modelError(meta, nil)
            case "reset": item = .encryptedReasoningRejected(meta)
            case "notice": item = .unknown(kind: "notice", fields: ["id": .string(key), "turn_id": .string(turn)])
            default:
                let sender = kind == "parent" ? AgentSender(relation: .ancestor) : nil
                item = .message(meta, Message(from: Address(kind: kind == "user" ? .user : .agent, id: "sender"), agentSender: sender))
            }
            return ViewItem(item: item, ordinal: ordinal)!
        }
        let thinking = view("thinking", "thinking"), call = view("call", "call"), next = view("next", "call")
        let result = view("result", "result"), orphan = view("orphan", "result")
        let reply = view("reply", "reply"), final = view("final", "reply")
        let child = view("child", "agent"), parent = view("parent", "parent")
        let user = view("user", "user"), notice = view("notice", "notice"), other = view("other", "thinking", turn: "other")
        let first = view("first", "error", ordinal: 2), second = view("second", "error", ordinal: 3)
        let reset = view("reset", "reset")
        let items = [parent, thinking, reply, call, orphan, child, final]
        return [
            // Web: getMessageRows retains Item references, order, CallID pairing and stable page seams。
            .init("pair_and_preserve_call_order", [thinking, call, next, result, reply], ["[thinking,call+result,next]", "reply"]),
            .init("user_breaks_group", [thinking, call, user, next], ["[thinking,call]", "user", "[next]"]),
            .init("reply_separates_process_groups", [thinking, call, reply, child, next, final], ["[thinking,call]", "reply", "[child,next]", "final"]),
            .init("only_replies", [reply, final], ["reply", "final"]),
            .init("reply_at_start", [reply, thinking, call], ["reply", "[thinking,call]"]),
            .init("change_breaks_group", [call, notice, next], ["[call]", "notice", "[next]"]),
            .init("unknown_and_orphan_remain", [orphan, view("fork", "notice", turn: ""), notice], ["[orphan]", "fork", "notice"]),
            .init("page_seam_preserves_existing_group_start", [thinking, call, next], seams: ["call"], ["[thinking]", "[call,next]"]),
            .init("interleaved_turns_keep_order", [thinking, other, call], ["[thinking]", "[other]", "[call]"]),
            // Web: getMessageRows applies each process aggregation setting without reordering items。
            .init("defaults", items, ["parent", "[thinking]", "reply", "[call,orphan,child]", "final"]),
            .init("without_reasoning", items, settings: .init(reasoning: false), ["parent", "thinking", "reply", "[call,orphan,child]", "final"]),
            .init("without_tools", items, settings: .init(tools: false), ["parent", "[thinking]", "reply", "call", "orphan", "[child]", "final"]),
            .init("neither_message_type", items, settings: .init(subagentMessages: false), ["parent", "[thinking]", "reply", "[call,orphan]", "child", "final"]),
            .init("both_message_types", items, settings: .init(progressReplies: true), ["parent", "[thinking,reply,call,orphan,child]", "final"]),
            .init("only_progress_replies", items, settings: .init(progressReplies: true, subagentMessages: false), ["parent", "[thinking,reply,call,orphan]", "child", "final"]),
            // Web: getMessageRows groups a streaming reply only after another step and only when enabled。
            .init("later_tool", [reply, call], settings: .init(progressReplies: true), ["[reply,call]"]),
            .init("later_reply", [reply, final], settings: .init(progressReplies: true), ["[reply]", "final"]),
            .init("other_turn", [reply, other], settings: .init(progressReplies: true), ["reply", "[other]"]),
            // Web: model errors group only across adjacent records in one loaded turn segment。
            .init("recovery_only", [first, reset, final], ["![first]", "[reset]", "final"]),
            .init("recovery_with_steps", [first, reset, thinking, call, final], ["![first]", "[reset,thinking,call]", "final"]),
            .init("different_errors_remain_members", [first, second], ["![first,second]"]),
            .init("ordinary_item_breaks_group", [first, notice, second], ["![first]", "notice", "![second]"]),
            .init("paired_result_still_breaks_raw_adjacency", [call, first, result, second], ["[call+result]", "![first]", "![second]"]),
            .init("turns_are_separate", [first, view("other", "error", turn: "other", ordinal: 3)], ["![first]", "![other]"]),
            .init("missing_history_breaks_group", [first, view("later", "error", ordinal: 4)], ["![first]", "![later]"]),
            .init("loaded_page_seam_preserves_group_identity", [first, second], seams: ["second"], ["![first]", "![second]"]),
            .init("tools_and_errors_have_separate_groups", [call, first, second], ["[call]", "![first,second]"]),
        ]
    }

    @Test(arguments: examples.map(\.name)) func groupsLikeWeb(_ name: String) throws {
        let example = try #require(Self.examples.first { $0.name == name })
        let rows = conversationRows(example.items, pageSeams: example.seams, aggregation: example.settings)
        let actual = rows.map { row in
            let labels = row.members.map { member in member.view.id + (member.result.map { "+" + $0.id } ?? "") }
            return row.group == nil ? labels.joined() : (row.group == .modelErrors ? "!" : "") + "[" + labels.joined(separator: ",") + "]"
        }
        #expect(actual == example.want)
    }
}
