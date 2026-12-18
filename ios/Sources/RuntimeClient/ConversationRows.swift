import RuntimeProtocol

// ProcessAggregation 与 Web 使用相同的开关与默认值。
public struct ProcessAggregation: Sendable {
    public var reasoning: Bool
    public var tools: Bool
    public var progressReplies: Bool
    public var subagentMessages: Bool

    public init(reasoning: Bool = true, tools: Bool = true, progressReplies: Bool = false, subagentMessages: Bool = true) {
        self.reasoning = reasoning
        self.tools = tools
        self.progressReplies = progressReplies
        self.subagentMessages = subagentMessages
    }
}

public struct ConversationRowMember: Sendable {
    public let view: ViewItem
    public let result: ViewItem?

    public init(view: ViewItem, result: ViewItem?) {
        self.view = view
        self.result = result
    }
}

public struct ConversationMessageRow: Identifiable, Sendable {
    public enum Group: Sendable { case process, modelErrors }
    public let id: ItemID
    public let turnID: TurnID
    public let segment: Int
    public let group: Group?
    public internal(set) var members: [ConversationRowMember]
}

// conversationRows 按 Web 的原始 Item 次序分组，折叠组沿用首成员 ID。
public func conversationRows(_ items: [ViewItem], pageSeams: Set<ItemID> = [],
                             aggregation: ProcessAggregation = .init()) -> [ConversationMessageRow] {
    // 1. 记录所有工具配对和每轮最后一步。
    let results = getToolResultsByCallID(items)
    var callIDs: Set<String> = []
    var lastSteps: [TurnID: Int] = [:]
    for (index, view) in items.enumerated() {
        if case .toolCall(_, let call?) = view.item, !call.callID.isEmpty { callIDs.insert(call.callID) }
        if aggregation.progressReplies, !view.turnID.isEmpty,
           view.item.kind == .toolCall || view.item.kind == .reasoning || isModelReply(view.item) {
            lastSteps[view.turnID] = index
        }
    }

    // 2. 仅同段内相邻的过程行合并；模型错误还要在原始日志中紧邻。
    var rows: [ConversationMessageRow] = []
    var segmentTurnID: TurnID?
    var segmentStart = 0
    var segment = 0
    for (index, view) in items.enumerated() {
        if !view.turnID.isEmpty, segmentTurnID != view.turnID {
            segmentTurnID = view.turnID
            segmentStart = rows.count
            segment += 1
        }
        if view.item.kind == .modelCallResult { continue }
        if case .toolResult(_, let result?) = view.item, let callID = result.callID, callIDs.contains(callID) { continue }
        var result: ViewItem?
        if case .toolCall(_, let call?) = view.item { result = results[call.callID] }
        let member = ConversationRowMember(view: view, result: result)
        var group: ConversationMessageRow.Group?
        if !view.turnID.isEmpty {
            switch view.item {
            case .modelError: group = .modelErrors
            case .encryptedReasoningRejected: group = .process
            case .reasoning where aggregation.reasoning: group = .process
            case .toolCall where aggregation.tools, .toolResult where aggregation.tools: group = .process
            case .message(_, let message):
                if isModelReply(view.item) {
                    if aggregation.progressReplies, (lastSteps[view.turnID] ?? -1) > index { group = .process }
                } else if message?.from?.kind != .user, aggregation.subagentMessages, message?.agentSender?.relation != .ancestor {
                    group = .process
                }
            default: break
            }
        } else {
            segmentTurnID = nil
        }
        var adjacentError = false
        if index > 0, items[index - 1].item.kind == .modelError {
            if let earlier = items[index - 1].ordinal, let later = view.ordinal {
                adjacentError = later > earlier && later - earlier == 1
            } else {
                adjacentError = true
            }
        }
        if let group, rows.count > segmentStart, rows.last?.group == group,
           !pageSeams.contains(view.id), group == .process || adjacentError {
            rows[rows.count - 1].members.append(member)
        } else {
            rows.append(ConversationMessageRow(id: view.id, turnID: view.turnID, segment: segment, group: group, members: [member]))
        }
    }
    return rows
}

private func isModelReply(_ item: Item) -> Bool {
    guard case .message(let meta, let message) = item else { return false }
    return message?.from?.kind != .user && meta.modelCallID?.isEmpty == false
}
