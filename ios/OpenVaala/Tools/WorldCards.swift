import RuntimeProtocol
import SwiftUI

struct WorldCards: View {
    let kind: ToolKind
    let args: JSONValue?
    let result: JSONValue?

    var body: some View {
        switch kind {
        case .send_world_message, .get_world_message:
            ToolFact("联系人", args?["to"]?.string)
            ToolFact("主题", args?["subject"]?.string)
            if let request = args?["message"]?.string { MarkdownMessageView(source: request).equatable() }
            ToolFact("投递错误", result?["error_text"]?.string ?? result?["error"]?.string)
            let messages = result?["messages"]?.array ?? result?.array ?? (result.map { [$0] } ?? [])
            ForEach(Array(messages.enumerated()), id: \.offset) { _, message in
                ToolFact("消息", message["message_id"]?.string ?? args?["message_id"]?.string)
                ToolFact("线程", message["thread_id"]?.string ?? args?["thread_id"]?.string)
                let status = message["status"]?.string
                ToolFact("投递状态", status.map { ["pending_offline": "等待对端上线", "pending": "等待投递", "sent": "已发送", "delivered": "已送达", "replied": "已回复", "failed": "投递失败"][$0] ?? $0 })
                if let reply = message["reply_body"]?.string ?? message["reply"]?.string ?? message["text"]?.string ?? message.string {
                    MarkdownMessageView(source: reply).equatable()
                }
                ToolFact("远端错误", message["error_text"]?.string ?? message["error"]?.string ?? message["error"]?["message"]?.string ?? message["error_code"]?.string)
            }
        case .list_world_peers, .inspect_world_peer:
            let peers = result?["peers"]?.array ?? result?.array ?? (kind == .inspect_world_peer ? result.map { [$0] } ?? [] : [])
            if result != nil, kind == .list_world_peers { Text("\(peers.count) 位联系人") }
            ForEach(Array(peers.enumerated()), id: \.offset) { _, peer in
                ToolFact("联系人", peer["name"]?.string ?? peer["node_name"]?.string)
                ToolFact("地址", peer["address"]?.string ?? peer["node_addr"]?.string ?? peer["to"]?.string ?? args?["to"]?.string)
                ToolFact("状态", peer["status"]?.string ?? peer["online"].map { $0.isTrue ? "在线" : "离线" })
                ToolFact("说明", peer["description"]?.string)
                ForEach(Array((peer["targets"]?.array ?? []).enumerated()), id: \.offset) { _, target in
                    ToolFact(target["name"]?.string ?? "目标", target["description"]?.string ?? target["visibility"]?.string)
                }
                ForEach(Array((peer["agents"]?.array ?? []).enumerated()), id: \.offset) { _, agent in
                    ToolFact("Agent", agent["name"]?.string ?? agent.string)
                }
                ForEach(Array((peer["conversations"]?.array ?? []).enumerated()), id: \.offset) { _, record in
                    ToolFact("远程对话", record["title"]?.string ?? record["conversation_id"]?.string)
                }
            }
        case .read_world_conversation:
            ToolFact("目标", args?["to"]?.string ?? args?["thread_id"]?.string)
            ToolFact("对话", args?["conversation_id"]?.string)
            ToolHistoryRows(items: result?["items"]?.array ?? [])
            ToolFact("下一页游标", result?["next_cursor"]?.displayText)
        case .interrupt_world_session:
            ToolFact("目标", args?["to"]?.string ?? args?["thread_id"]?.string)
            ToolFact("远程会话", result?["session_id"]?.string ?? args?["session_id"]?.string)
            ToolFact("轮次", result?["turn_id"]?.string)
            ToolFact("状态", result?["status"]?.string)
        default: EmptyView()
        }
    }
}
