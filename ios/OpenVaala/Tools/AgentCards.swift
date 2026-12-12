import RuntimeProtocol
import SwiftUI

struct AgentCards: View {
    let kind: ToolKind
    let args: JSONValue?
    let result: JSONValue?
    var sessions: [SessionID: SessionRuntimeInfo] = [:]
    var openSession: ((SessionID) -> Void)? = nil
    var openConversation: ((ConversationID) async -> Void)? = nil

    var body: some View {
        switch kind {
        case .spawn_agent, .send_message, .interrupt_agent:
            sessionLink(result?["session_id"]?.string ?? args?["session_id"]?.string)
            ToolFact("任务", args?["task_name"]?.string)
            ToolFact("Agent", args?["agent_name"]?.string)
            ToolFact("模型", args?["model"]?.string)
            ToolFact("推理强度", args?["reasoning_effort"]?.string)
            ToolFact("继承轮次", args?["fork_turns"]?.string)
            ToolFact("消息方式", args?["mode"]?.string)
            ToolFact("状态", result?["status"]?.string)
            if let message = args?["message"]?.string { MarkdownMessageView(source: message).equatable() }
        case .wait_agent:
            if let reason = result?["reason"]?.string { ToolFact("结束原因", waitReasonLabel(reason)) }
            if let id = result?["detached_conversation_id"]?.string, let openConversation {
                Button("打开独立对话", systemImage: "arrow.up.right.square") { Task { await openConversation(id) } }
                    .buttonStyle(.borderless).frame(minHeight: 44)
            } else {
                ForEach(result?["from"]?.array?.compactMap(\.string) ?? [], id: \.self) { sessionLink($0) }
            }
            ToolFact("提示", result?["hint"]?.string)
            let messages = result?["messages"]?.array ?? []
            if messages.isEmpty, let text = result?["text"]?.string { MarkdownMessageView(source: text).equatable() }
            ForEach(Array(messages.enumerated()), id: \.offset) { _, message in
                VStack(alignment: .leading, spacing: 4) {
                    sessionLink(message["from"]?.string, fallback: message["task_name"]?.string, detached: message["detached_conversation_id"]?.string)
                    if let status = message["status"]?.string { Text(sessionStatusLabel(status)).foregroundStyle(.secondary) }
                    if let text = message["text"]?.string { MarkdownMessageView(source: text).equatable() }
                }
                Divider()
            }
        case .list_agents, .list_agent_definitions:
            let agents = result?["agents"]?.array ?? []
            if result != nil { Text("\(result?["total_matched"]?.displayText ?? String(agents.count)) 个 Agent") }
            ForEach(Array(agents.enumerated()), id: \.offset) { _, row in
                let session = row["session"] ?? row
                if kind == .list_agents {
                    let usage = row["usage"]
                    let status = row["status"]?["state"]?.string ?? row["status"]?.string
                    let id = session["id"]?.string ?? session["session_id"]?.string
                    let label = session["task_name"]?.string ?? session["name"]?.string ?? id ?? "Agent"
                    VStack(alignment: .leading, spacing: 5) {
                        HStack(spacing: 8) {
                            if let id { sessionLink(id, fallback: label, detached: session["detached_conversation_id"]?.string) }
                            else { Text(label).fontWeight(.medium) }
                            Spacer(minLength: 0)
                            if let status { Text(sessionStatusLabel(status)).font(.caption).foregroundStyle(.secondary) }
                        }
                        HStack(spacing: 10) {
                            if let value = row["context_window"]?.intValue { Text("窗口 \(compactTokenCount(value))") }
                            if let pending = row["status"]?["pending_input_count"]?.displayText { Text("待处理 \(pending)") }
                        }.font(.caption).foregroundStyle(.secondary).monospacedDigit()
                        HStack(spacing: 10) {
                            if let input = usage?["input"]?.intValue { Text("↑\(compactTokenCount(input))") }
                            if let cache = usage?["cache_read"]?.intValue { Text("缓存 \(compactTokenCount(cache))") }
                            if let output = usage?["output"]?.intValue { Text("↓\(compactTokenCount(output))") }
                        }.font(.caption).foregroundStyle(.secondary).monospacedDigit()
                    }
                } else {
                    VStack(alignment: .leading, spacing: 4) {
                        Text(session["name"]?.string ?? session["id"]?.string ?? "Agent").fontWeight(.medium)
                        ToolFact("类型", session["type"]?.string)
                        ToolFact("默认模型", session["default_model"]?["model_id"]?.string)
                        ToolFact("说明", session["description"]?.string)
                    }
                }
                Divider()
            }
            ToolFact("提示", result?["hint"]?.string)
        case .read_session_history:
            ToolFact("会话", args?["session_id"]?.string)
            ToolHistoryRows(items: result?["items"]?.array ?? [])
            ToolFact("下一页游标", result?["next_cursor"]?.displayText)
        case .get_agent_options:
            ToolFact("会话", args?["session_id"]?.string)
            ToolFact("Agent", args?["agent_name"]?.string)
            let groups = ["mode", "model", "thought"].compactMap { result?[$0] } + (result?["others"]?.array ?? [])
            ForEach(Array(groups.enumerated()), id: \.offset) { _, group in
                VStack(alignment: .leading, spacing: 4) {
                    Text(group["label"]?.string ?? group["id"]?.string ?? "选项").fontWeight(.semibold)
                    let options = group["options"]?.array ?? []
                    ForEach(Array(options.enumerated()), id: \.offset) { _, option in
                        let selected = group["current_value"] == option["value"] && option["value"] != nil
                        ToolFact((option["label"]?.string ?? option["value"]?.string ?? "选项") + (selected ? "（当前值）" : ""),
                                 option["description"]?.string ?? option["value"]?.displayText)
                    }
                }
            }
        case .set_agent_option, .reload_agent:
            ToolFact("会话", args?["session_id"]?.string)
            ToolFact("选项类别", args?["kind"]?.string)
            ToolFact("选项", args?["id"]?.string)
            ToolFact("选项值", args?["value"]?.displayText)
            ToolFact("操作状态", result?["status"]?.string)
            if result != nil { Text("操作已返回") }
        default: EmptyView()
        }
    }
    @ViewBuilder private func sessionLink(_ id: SessionID?, fallback: String? = nil, detached: ConversationID? = nil) -> some View {
        if let id {
            let session = sessions[id]?.session
            let label = session?.taskName ?? fallback ?? session?.agentName ?? id
            if let detached = detached ?? session?.detachedConversationID, let openConversation {
                Button { Task { await openConversation(detached) } } label: {
                    Label(label, systemImage: "arrow.up.right.square").frame(minHeight: 44)
                }.buttonStyle(.borderless).accessibilityIdentifier("open-detached-conversation")
            } else if session?.parentSessionID != nil, let openSession {
                Button { openSession(id) } label: { Label(label, systemImage: "arrow.turn.down.right").frame(minHeight: 44) }
                    .buttonStyle(.borderless).accessibilityIdentifier("open-sub-session")
            } else { Text(label).fontWeight(.medium) }
        }
    }

    private func waitReasonLabel(_ reason: String) -> String {
        ["user_steer": "收到用户补充", "subagent_result": "子 Agent 有结果", "agent_message": "收到 Agent 消息",
         "timeout": "等待超时", "no_running_subagents": "没有正在运行的子 Agent", "no_active_turn": "当前没有活动轮次"][reason] ?? reason
    }

}

struct ToolHistoryRows: View {
    let items: [JSONValue]
    @State private var showsAll = false

    var body: some View {
        if !items.isEmpty { Text("\(items.count) 条历史记录").foregroundStyle(.secondary) }
        ForEach(Array((showsAll ? items[...] : items.prefix(10)).enumerated()), id: \.offset) { _, entry in
            let item = entry["item"] ?? entry
            let kind = item["kind"]?.string ?? item["type"]?.string ?? "记录"
            let message = item["message"] ?? item
            let contents = message["content"]?.array ?? []
            let text = contents.compactMap { $0["text"]?.string ?? $0["text"]?["text"]?.string }.joined(separator: "\n")
            ToolFact(kind, item["text"]?.string ?? (text.isEmpty ? item["method"]?.string ?? item["id"]?.string : text))
        }
        if items.count > 10 { Button(showsAll ? "收起历史" : "显示全部历史") { showsAll.toggle() } }
    }
}


private extension JSONValue {
    var intValue: Int? { Int(displayText) }
}
