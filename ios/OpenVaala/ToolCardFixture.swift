#if DEBUG
import Foundation
import RuntimeProtocol

// ToolCardFixture 只生成已发生的调用记录，不运行任何工具。
enum ToolCardFixture {
    static let host = "tools.example.com"
    static let groups = ["命令与终端", "文件与补丁", "协作与 Agent", "World 记录", "执行环境与技能"]
    static let image = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAKAAAABkCAIAAACO1KzYAAACEUlEQVR4nO3ZMU7DQBBAUZ+GO6TkHByK83AT9zRUVEi0FBGRRSDEu7Oe8feXXkNBYvZrkx12enh8EtiU/gQaysBwBoYzMJyB4QwMZ2A4A8MZGM7AcAaGMzCcgeEMDGdgOAPDGRjOwHAGhjMw3DS/vgnMwHAGhjMwnIHhDAxnYLjp/eNTYO5gOAPDGbiE08vzxfnHqFc2cAnLwNd6XtnAJRgYzsBwBj6QyznLwPqfgRuNGGlGMHCjX78pC8Y2cKPbx6L+784oBm50T+AK+9vbpEZrAy+df32b53QHd7keadqMe0IDh+mJPe6pDDyQgdOWe978yHN7f49734MGrhZ73HsZuOj8GsXARefXKAaGxz5Q4KWekWZfH+MHDbzUFjv9se9UOnDWUho4baHnAiONgSMXt9SRZxk7fXHuVPo2ae334pa3NHux4x1cbX/XVDrwWU/mPX5rxtpB4KW2kcbAu7Q2dvoDpwgOnLugt5Onr3WKgYHrjDQGjlxWPzBLSQvsSLONEoGNPc7AU3RIbHXaaExaO9IYOEraHGzgbZT4R8df+zv9wQDK3Sadvi+FTt4LRSixgzVOe2BHml3oCuz8Wl9YYI9FNRkYzsBwXafo6/k1/e/RD2FjknVrcg6GMzCcgeEMDGdguHK3SYrlDoYzMJyB4QwMZ2A4A8MZGM7AcAaGMzCcgeEMDGdgOG+T4NzBcF83Yz73XDc61AAAAABJRU5ErkJggg=="
    typealias Sample = (name: String, args: String, result: String?, error: String?, image: Bool)

    static func items(in group: String) -> [LoggedItem] {
        let samples: [Sample] = switch group {
        case groups[0]: [
            sample("bash", #"{"command":"swift test","cwd":"/workspace/demo"}"#, #"{"command_id":"build","status":"exited","exit_code":0,"output":"Test passed."}"#),
            sample("read_command_output", #"{"command_id":"build"}"#, #"{"command_id":"build","status":"exited","exit_code":1,"output":"One assertion failed."}"#),
            sample("write_stdin", #"{"command_id":"build","chars":"yes\n"}"#, #"{"status":"running","written_bytes":4}"#),
            sample("stop_command", #"{"command_id":"build"}"#, #"{"status":"exited","exit_code":143,"stop_reason":"stopped"}"#),
            sample("list_commands", "{}", #"{"commands":[{"command_id":"build","command":"swift test","status":"exited","exit_code":0}]}"#),
            sample("terminal_list", "{}", #"{"terminals":[{"terminal_id":"shell","executor_id":"local","directory":"/workspace/demo"}]}"#),
            sample("terminal_open", #"{"directory":"/workspace/demo"}"#, #"{"terminal_id":"shell","executor_id":"local","directory":"/workspace/demo"}"#),
            sample("terminal_close", #"{"terminal_id":"shell"}"#, #"{"terminal_id":"shell","status":"closed"}"#),
            sample("terminal_send_keys", #"{"terminal_id":"shell","keys":"Enter"}"#, #"{"terminal_id":"shell"}"#),
            sample("terminal_capture", #"{"terminal_id":"shell"}"#, #"""
            "Build succeeded."
            """#),
            sample("bash", #"{"command":"swift build"}"#, nil)
        ]
        case groups[1]: [
            sample("read_file", #"{"path":"preview.png","offset":1}"#, #"{"path":"preview.png","width":160,"height":100,"mime_type":"image/png"}"#, image: true),
            sample("glob", #"{"pattern":"**/*.swift"}"#, #"{"paths":["Sources/App.swift","Tests/AppTests.swift"]}"#),
            sample("grep", #"{"pattern":"import","glob":"*.swift"}"#, #"{"matches":[{"path":"App.swift","line":1,"text":"import SwiftUI"}]}"#),
            sample("apply_patch", #"{"patch":"*** Begin Patch\n*** Update File: App.swift\n@@\n-let title = \"Draft\"\n+let title = \"Ready\"\n*** Delete File: missing.txt\n*** End Patch"}"#, #"{"outcome":"partially_applied","updated":["App.swift"],"problem":{"message":"missing.txt 不存在"}}"#)
        ]
        case groups[2]: [
            sample("spawn_agent", #"{"task_name":"接口检查","agent_name":"default","message":"检查接口说明。"}"#, #"{"session_id":"worker-1"}"#),
            sample("send_message", #"{"session_id":"worker-1","message":"确认结果。"}"#, #"{"status":"accepted"}"#),
            sample("wait_agent", "{}", #"{"reason":"subagent_result","messages":[{"from":"worker-1","text":"**检查通过**"}]}"#),
            sample("interrupt_agent", #"{"session_id":"worker-1"}"#, #"{"status":"cancel_requested"}"#),
            sample("list_agents", "{}", #"{"agents":[{"session":{"id":"worker-1","task_name":"接口检查"},"status":{"state":"idle"}}]}"#),
            sample("read_session_history", #"{"session_id":"worker-1"}"#, #"{"items":[{"kind":"message","text":"历史回复"}]}"#),
            sample("list_agent_definitions", "{}", #"{"agents":[{"name":"default","type":"native","description":"默认 Agent"}]}"#),
            sample("set_agent_option", #"{"session_id":"worker-1","kind":"mode","id":"review","value":"read"}"#, #"{"status":"updated"}"#),
            sample("reload_agent", #"{"session_id":"worker-1"}"#, nil, error: "Agent 不可重载"),
            sample("get_agent_options", #"{"session_id":"worker-1"}"#, #"{"mode":{"kind":"mode","id":"mode","label":"工作模式","current_value":"read","options":[{"value":"read","label":"只读"},{"value":"edit","label":"编辑"}]}}"#)
        ]
        case groups[3]: [
            sample("send_world_message", #"{"to":"node:demo","subject":"发布","message":"检查发布说明。"}"#, #"{"message_id":"msg-1","status":"delivered"}"#),
            sample("get_world_message", #"{"message_id":"msg-1"}"#, #"{"message_id":"msg-1","thread_id":"thread-1","reply_body":"**远程已回复**"}"#),
            sample("list_world_peers", "{}", #"{"peers":[{"name":"测试节点","address":"node:demo","online":true}]}"#),
            sample("inspect_world_peer", #"{"to":"node:demo"}"#, #"{"name":"测试节点","agents":[{"name":"default"}]}"#),
            sample("read_world_conversation", #"{"thread_id":"thread-1"}"#, #"{"items":[{"kind":"message","text":"远程记录"}]}"#),
            sample("interrupt_world_session", #"{"thread_id":"thread-1"}"#, #"{"session_id":"remote-1","turn_id":"turn-1","status":"interrupted"}"#)
        ]
        default: [
            sample("list_executors", "{}", #"{"default_executor_id":"local","executors":[{"id":"local","kind":"local","workspace_directory":"/workspace/demo"}]}"#),
            sample("list_skills", "{}", #"{"skills":[{"name":"review","description":"审阅说明"}]}"#),
            sample("search_skills", #"{"query":"review"}"#, #"[{"name":"review","description":"审阅说明"}]"#),
            sample("get_skill", #"{"name":"review","file":"SKILL.md"}"#, #"""
            "## 审阅说明\n先阅读变更。"
            """#),
            sample("mcp__demo__unknown", #"{"input":"未知工具参数"}"#, #"{"output":"保留原始结果"}"#)
        ]
        }
        var items: [Item] = []
        if group == groups[1] {
            items.append(.message(.init(id: "image-message", turnID: "tools-turn"), Message(from: Address(kind: .user, id: "test"),
                content: [.image(ImageContent(dataURL: image, alt: "消息内联图片")),
                          .image(ImageContent(dataURL: image, alt: "第二张消息图片"))])))
            items.append(.message(.init(id: "markdown-message", turnID: "tools-turn", modelCallID: "demo"), Message(
                content: [.text(TextContent(text: "![Markdown 预览图片](\(image))"))])))
        }
        for (index, sample) in samples.enumerated() {
            let id = "tool-\(index)"
            let call = ToolCall(callID: id, name: sample.name, arguments: sample.args, status: .ready)
            items.append(.toolCall(.init(id: id, turnID: "tools-turn"), call))
            if sample.result != nil || sample.error != nil {
                let raw = sample.result.flatMap { try? JSONDecoder().decode(JSONValue.self, from: Data($0.utf8)) }
                let content: JSONValue? = sample.image ? raw.map { .array([.object(["type": .string("content"), "content": .object(["type": .string("text"), "text": .string($0.displayText)])])]) } : raw
                let result = ToolResult(callID: id, content: content,
                    images: sample.image ? [ImageContent(dataURL: image, alt: "ACP 工具图片")] : nil,
                    error: sample.error.map { ToolError(code: "fixture_error", message: $0) })
                items.append(.toolResult(.init(id: "result-\(index)", turnID: "tools-turn"), result))
            }
        }
        return items.enumerated().map { LoggedItem(ordinal: Ordinal($0.offset + 1), item: $0.element) }
    }

    private static func sample(_ name: String, _ args: String, _ result: String?, error: String? = nil, image: Bool = false) -> Sample {
        (name, args, result, error, image)
    }
}
#endif
