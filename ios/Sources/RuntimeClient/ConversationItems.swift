import Foundation
import RuntimeProtocol

// ViewItem 是消息列的一项，已保存和生成中的同一 Item 共用 ID。
public struct ViewItem: Identifiable, Sendable {
    public let id: ItemID
    public let item: Item
    public let turnID: TurnID
    public let ordinal: Ordinal?
    public let itemIndex: Int?
    public let isStreaming: Bool
    public let contentID = UUID()

    init?(item: Item, ordinal: Ordinal? = nil, itemIndex: Int? = nil, isStreaming: Bool = false) {
        // 1. 已知和未知种类共用线上位置与身份。
        if let metadata = item.metadata {
            id = metadata.id
            turnID = metadata.turnID
        } else if case .unknown(_, let fields) = item,
                  case .string(let id) = fields["id"], case .string(let turnID) = fields["turn_id"] {
            self.id = id
            self.turnID = turnID
        } else {
            return nil
        }
        self.item = item
        self.ordinal = ordinal
        self.itemIndex = itemIndex
        self.isStreaming = isStreaming
    }
}

// applyItemDelta 把增量追加到消息第一段、推理各自的片段，或工具参数末尾。
func applyItemDelta(_ delta: AgentItemDelta, to item: Item) -> Item {
    // 1. 更新 kind 对应的载荷，其余字段照原样保留。
    switch item {
    case .message(let metadata, .some(var message)):
        guard var content = message.content, case .text(.some(var text)) = content.first ?? nil else { return item }
        text.text += delta.text ?? ""
        content[0] = .text(text)
        message.content = content
        return .message(metadata, message)
    case .reasoning(let metadata, .some(var reasoning)):
        reasoning.summary = (reasoning.summary ?? []) + (delta.reasoningSummary ?? [])
        reasoning.content = (reasoning.content ?? []) + (delta.reasoningContent ?? [])
        return .reasoning(metadata, reasoning)
    case .toolCall(let metadata, .some(var toolCall)):
        toolCall.arguments += delta.arguments ?? ""
        return .toolCall(metadata, toolCall)
    default:
        return item
    }
}

// putDraft 原位更新同 ID 或同一生成位置的草稿，保留已保存内容。
func putDraft(_ item: Item, index: Int, isStreaming: Bool, in items: inout [ViewItem]) {
    // 1. 按 ID 或 Turn 内生成位置查找，需要时在原处替换。
    guard let draft = ViewItem(item: item, itemIndex: index, isStreaming: isStreaming) else { return }
    if let existing = items.lastIndex(where: {
        $0.id == draft.id || ($0.ordinal == nil && $0.turnID == draft.turnID && $0.itemIndex == index)
    }) {
        if items[existing].ordinal == nil { items[existing] = draft }
    } else {
        items.append(draft)
    }
}

// mergeToolProgress 追加并截取终端输出尾部，其他载荷直接用最新一段。
func mergeToolProgress(_ progress: AgentToolProgress, after previous: AgentToolProgress?) -> AgentToolProgress {
    // 1. 只拼接终端的字符串输出。
    guard progress.stream == .terminal, case .string(let prefix) = previous?.content,
          case .string(let suffix) = progress.content else { return progress }
    var merged = progress
    merged.content = .string(String((prefix + suffix).suffix(200 * 1024)))
    return merged
}

// getToolResultsByCallID 返回消息列中每个 call ID 对应的最后一条工具结果。
public func getToolResultsByCallID(_ items: [ViewItem]) -> [String: ViewItem] {
    // 1. 按显示顺序收集结果。
    var results: [String: ViewItem] = [:]
    for view in items {
        if case .toolResult(_, let result) = view.item, let callID = result?.callID, !callID.isEmpty {
            results[callID] = view
        }
    }
    return results
}

// getTurnSavedDurations 返回每轮最早到最晚 Item 保存时间的毫秒差。
public func getTurnSavedDurations(_ items: [ViewItem]) -> [TurnID: Int64] {
    // 1. 按 Turn 收集已保存 Item 的时间范围。
    var ranges: [TurnID: (first: Int64, last: Int64)] = [:]
    for view in items {
        guard view.ordinal != nil, let timestamp = view.item.metadata?.updatedAt, timestamp != 0 else { continue }
        let range = ranges[view.turnID] ?? (first: timestamp, last: timestamp)
        ranges[view.turnID] = (min(range.first, timestamp), max(range.last, timestamp))
    }
    return ranges.mapValues { $0.last - $0.first }
}
