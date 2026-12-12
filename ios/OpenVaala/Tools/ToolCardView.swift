import RuntimeProtocol
import SwiftUI

// ToolKind 选择历史记录的阅读方式，不执行调用。
enum ToolKind: String, CaseIterable {
    case bash, read_command_output, write_stdin, stop_command, list_commands
    case terminal_list, terminal_open, terminal_close, terminal_send_keys, terminal_capture
    case read_file, edit_file, write_file, apply_patch, glob, grep
    case spawn_agent, send_message, wait_agent, interrupt_agent, list_agents, read_session_history
    case list_agent_definitions, get_agent_options, set_agent_option, reload_agent
    case list_executors, list_skills, search_skills, get_skill
    case send_world_message, list_world_peers, get_world_message, inspect_world_peer, read_world_conversation, interrupt_world_session

    var label: String {
        switch self {
        case .bash: "运行命令"
        case .read_command_output: "读取命令输出"
        case .write_stdin: "写入命令输入"
        case .stop_command: "停止命令"
        case .list_commands: "查看命令列表"
        case .terminal_list: "查看终端列表"
        case .terminal_open: "打开终端"
        case .terminal_close: "关闭终端"
        case .terminal_send_keys: "向终端发送按键"
        case .terminal_capture: "读取终端画面"
        case .read_file: "读取文件"
        case .edit_file: "编辑文件"
        case .write_file: "写入文件"
        case .apply_patch: "应用补丁"
        case .glob: "查找文件"
        case .grep: "搜索文件内容"
        case .spawn_agent: "启动子 Agent"
        case .send_message: "发送会话消息"
        case .wait_agent: "等待子 Agent"
        case .interrupt_agent: "中断子 Agent"
        case .list_agents: "查看子 Agent"
        case .read_session_history: "读取会话历史"
        case .list_agent_definitions: "查看 Agent 定义"
        case .get_agent_options: "读取 Agent 选项"
        case .set_agent_option: "修改 Agent 选项"
        case .reload_agent: "重载 Agent"
        case .list_executors: "查看执行环境"
        case .list_skills: "查看技能列表"
        case .search_skills: "搜索技能"
        case .get_skill: "读取技能"
        case .send_world_message: "发送 World 消息"
        case .list_world_peers: "查看 World 联系人"
        case .get_world_message: "读取 World 消息"
        case .inspect_world_peer: "查看联系人详情"
        case .read_world_conversation: "读取远程对话"
        case .interrupt_world_session: "中断远程会话"
        }
    }

    var icon: String {
        switch self {
        case .bash, .read_command_output, .write_stdin, .stop_command, .list_commands: "terminal"
        case .terminal_list, .terminal_open, .terminal_close, .terminal_send_keys, .terminal_capture: "macwindow"
        case .read_file: "doc.text"
        case .apply_patch, .edit_file, .write_file: "pencil.line"
        case .glob, .grep: "magnifyingglass"
        case .send_message, .send_world_message: "paperplane"
        case .wait_agent: "hourglass"
        case .interrupt_agent, .interrupt_world_session: "stop.circle"
        case .read_session_history, .read_world_conversation: "clock.arrow.circlepath"
        case .get_agent_options, .set_agent_option: "slider.horizontal.3"
        case .reload_agent: "arrow.clockwise"
        case .spawn_agent, .list_agents, .list_agent_definitions: "sparkles"
        case .get_world_message: "envelope"
        case .list_world_peers: "globe"
        case .inspect_world_peer: "magnifyingglass"
        case .list_executors: "desktopcomputer"
        case .list_skills, .search_skills, .get_skill: "book"
        }
    }
}

enum ToolCardStatus: Int, Comparable {
    case succeeded, interrupted, partial, generating, running, failed
    static func < (lhs: Self, rhs: Self) -> Bool { lhs.rawValue < rhs.rawValue }

    @ViewBuilder var badge: some View {
        switch self {
        case .succeeded: EmptyView()
        case .interrupted: Text("已中断").foregroundStyle(.orange)
        case .partial: Text("部分成功").foregroundStyle(.orange)
        case .generating: Label("生成参数", systemImage: "ellipsis").foregroundStyle(.secondary)
        case .running: Label("执行中", systemImage: "hourglass").foregroundStyle(.secondary)
        case .failed: Text("失败").foregroundStyle(.red)
        }
    }
}

// 紧凑展开行用于工具卡与过程组，展开状态仍归各行。
struct CompactDisclosure<Label: View, Details: View>: View {
    let identifier: String
    @ViewBuilder let label: (DisclosureChevron) -> Label
    @ViewBuilder let details: () -> Details
    @State private var expanded = false

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            Button { expanded.toggle() } label: {
                HStack(spacing: 6) {
                    label(DisclosureChevron(expanded: expanded))
                }
                .padding(.vertical, 3).frame(minHeight: 28)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier(identifier)
            .accessibilityValue(expanded ? "已展开" : "已收起")
            if expanded { details().padding(.bottom, 6) }
        }
        .font(.footnote)
    }
}

struct DisclosureChevron: View {
    let expanded: Bool

    var body: some View {
        Image(systemName: expanded ? "chevron.down" : "chevron.right")
            .font(.caption2.weight(.semibold)).foregroundStyle(.tertiary).accessibilityHidden(true)
    }
}

func normalizeToolName(_ name: String) -> String {
    guard let prefix = name.range(of: #"^(?:Run\s+)?(?:mcp__openvaala__|mcp_openvaala_|openvaala/)"#, options: .regularExpression) else { return name }
    let tool = String(name[prefix.upperBound...])
    return ToolKind(rawValue: tool) != nil ? tool : name
}

func parseToolArguments(_ raw: String) -> JSONValue? {
    try? JSONDecoder().decode(JSONValue.self, from: Data(raw.utf8))
}

func unpackToolResult(name: String, _ result: JSONValue?) -> JSONValue? {
    let name = normalizeToolName(name)
    guard let result, ToolKind(rawValue: name) != nil else { return result }
    let text: String
    if let raw = result.string { text = raw }
    else {
        let blocks = result.array ?? result["content"]?.array ?? []
        guard !blocks.isEmpty else { return result }
        let strings = blocks.compactMap { block -> String? in
            let value = block["type"]?.string == "content" ? block["content"] : block
            return value?["type"]?.string == "text" ? value?["text"]?.string : nil
        }
        guard strings.count == blocks.count else { return result }
        text = strings.joined(separator: "\n")
    }
    if name != "get_skill", name != "terminal_capture", let structured = parseToolArguments(text),
       structured.fields != nil || structured.array != nil { return structured }
    return .string(text)
}

// 同一工具的参数、结果只解析一次，供组标题和卡片共用。
struct ToolCardPresentation {
    let call: ToolCall?
    let result: ToolResult?
    let progress: AgentToolProgress?
    let name: String
    let kind: ToolKind?
    let args: JSONValue?
    let content: JSONValue?
    let status: ToolCardStatus
    let executor: String?

    init(call: ToolCall?, result: ToolResult?, progress: AgentToolProgress? = nil, isStreaming: Bool = false, isTurnRunning: Bool = false, defaultExecutor: String = "local") {
        self.call = call; self.result = result; self.progress = progress
        name = normalizeToolName(call?.name ?? "")
        kind = ToolKind(rawValue: name)
        args = parseToolArguments(call?.arguments ?? "")
        content = unpackToolResult(name: name, result?.content)
        let routedExecutor = result?.executor ?? args?["executor"]?.string ?? args?["executor_id"]?.string ?? content?["executor"]?.string
        executor = routedExecutor.flatMap { $0.isEmpty || $0 == defaultExecutor ? nil : $0 }
        status = Self.statusLabel(kind: kind, content: content, call: call, result: result,
            isStreaming: isStreaming, isTurnRunning: isTurnRunning)
    }

    var title: String { (kind?.label ?? call?.name ?? "工具结果") + (executor.map { " @\($0)" } ?? "") }
    var summaryText: String? {
        (summary(kind, args: args, content: content) ?? args?["toolSummary"]?.string)?
            .split(whereSeparator: \.isNewline).first.map(String.init)
    }

    private static func statusLabel(kind: ToolKind?, content: JSONValue?, call: ToolCall?, result: ToolResult?, isStreaming: Bool, isTurnRunning: Bool) -> ToolCardStatus {
        if kind == .apply_patch, content?["outcome"]?.string == "partially_applied" { return .partial }
        if let kind, [.bash, .read_command_output, .stop_command].contains(kind),
           let commandStatus = content?["status"]?.string {
            if commandStatus == "failed" || (content?["exit_code"]?.isNonzeroNumber == true && content?["stop_reason"]?.string != "stopped") { return .failed }
        }
        if call?.status == .interrupted { return .interrupted }
        if let result { return result.error == nil ? .succeeded : .failed }
        if isStreaming && (call?.status == nil || call?.status?.rawValue == "generating") { return .generating }
        return isTurnRunning ? .running : .interrupted
    }

    private func summary(_ kind: ToolKind?, args: JSONValue?, content: JSONValue?) -> String? {
        guard let kind else { return nil }
        switch kind {
        case .bash: return args?["command"]?.string?.split(whereSeparator: \.isNewline).first.map(String.init)
        case .read_command_output, .write_stdin, .stop_command: return args?["command_id"]?.string
        case .terminal_open: return args?["directory"]?.string ?? args?["executor_id"]?.string
        case .terminal_close, .terminal_send_keys, .terminal_capture: return args?["terminal_id"]?.string
        case .read_file, .edit_file, .write_file: return args?["path"]?.string ?? args?["file_path"]?.string
        case .apply_patch:
            let files = PatchRecord(args?["patch"]?.string ?? "").files
            return files.isEmpty ? nil : files.map { "\($0.path) +\($0.additions) −\($0.removals)" }.joined(separator: "，")
        case .glob, .grep: return args?["pattern"]?.string
        case .spawn_agent: return args?["task_name"]?.string ?? args?["agent_name"]?.string
        case .send_message, .interrupt_agent, .read_session_history, .get_agent_options, .set_agent_option, .reload_agent:
            return args?["session_id"]?.string ?? args?["agent_name"]?.string
        case .send_world_message, .inspect_world_peer: return args?["to"]?.string
        case .read_world_conversation, .interrupt_world_session:
            return args?["session_id"]?.string ?? args?["conversation_id"]?.string ?? args?["thread_id"]?.string
        case .get_world_message: return args?["message_id"]?.string ?? args?["thread_id"]?.string
        case .search_skills: return args?["query"]?.string
        case .get_skill: return args?["name"]?.string ?? args?["file"]?.string
        case .list_commands: return count(content?["commands"])
        case .terminal_list: return count(content?["terminals"])
        case .list_agents, .list_agent_definitions: return count(content?["agents"])
        case .list_executors: return count(content?["executors"])
        case .list_world_peers: return count(content?["peers"])
        case .list_skills: return count(content?["skills"] ?? content)
        case .wait_agent: return content?["reason"]?.string
        }
    }

    private func count(_ value: JSONValue?) -> String? { value?.array.map { "\($0.count) 项" } }

 }

struct ToolCardView: View {
    let tool: ToolCardPresentation
    var sessions: [SessionID: SessionRuntimeInfo] = [:]
    var openSession: ((SessionID) -> Void)? = nil
    var openConversation: ((ConversationID) async -> Void)? = nil

    var body: some View {
        let (name, kind, args, content) = (tool.name, tool.kind, tool.args, tool.content)
        let (call, result, progress) = (tool.call, tool.result, tool.progress)
        CompactDisclosure(identifier: "tool-card-\(name.isEmpty ? "result" : name)") { chevron in
            Image(systemName: kind?.icon ?? "wrench.and.screwdriver").foregroundStyle(.secondary)
            VStack(alignment: .leading, spacing: 3) {
                Text(verbatim: tool.title).lineLimit(1)
                if kind == .apply_patch, let summary = tool.summaryText {
                    Text(verbatim: summary).font(.caption).fixedSize(horizontal: false, vertical: true)
                }
            }.foregroundStyle(.secondary).layoutPriority(1)
            if kind != .apply_patch, let summaryText = tool.summaryText { Text(verbatim: summaryText).lineLimit(1).truncationMode(kind == .bash ? .tail : .middle).foregroundStyle(.secondary) }
            Spacer(minLength: 0)
            tool.status.badge.fixedSize()
            chevron
        } details: {
                VStack(alignment: .leading, spacing: 8) {
                    if let kind { details(kind, args: args, content: content) }
                    if let error = result?.error { ToolFact("错误 \(error.code)", error.message) }
                    if let images = result?.images {
                        ForEach(Array(images.enumerated()), id: \.offset) { _, image in
                            if let image { ImagePreview(source: image.dataURL, alt: image.alt ?? "工具图片") }
                        }
                    }
                    if result?.truncated == true { Text("服务端已截断结果").foregroundStyle(.secondary) }
                    if let raw = call?.arguments, !raw.isEmpty, args == nil {
                        ToolOutput(title: "原始参数", text: raw)
                    }
                    if kind == nil {
                        if args != nil, let raw = call?.arguments { ToolOutput(title: "参数", text: raw) }
                        if let value = result?.content ?? progress?.content { ToolOutput(title: "结果", text: value.displayText) }
                    } else if args != nil || result?.content != nil {
                        CompactDisclosure(identifier: "tool-raw-\(call?.callID ?? "result")") { chevron in
                            Text("原始记录").foregroundStyle(.secondary)
                            chevron
                            Spacer(minLength: 0)
                        } details: {
                            VStack(alignment: .leading, spacing: 8) {
                                if args != nil, let raw = call?.arguments { ToolOutput(title: "参数", text: raw) }
                                if let raw = result?.content { ToolOutput(title: "结果", text: raw.displayText) }
                            }
                        }
                    }
                }
                .padding(.top, 8).frame(maxWidth: .infinity, alignment: .leading)
                .accessibilityIdentifier("tool-details-\(call?.callID ?? "result")")
        }
    }

    @ViewBuilder private func details(_ kind: ToolKind, args: JSONValue?, content: JSONValue?) -> some View {
        switch kind {
        case .bash, .read_command_output, .write_stdin, .stop_command, .list_commands,
             .terminal_list, .terminal_open, .terminal_close, .terminal_send_keys, .terminal_capture:
            CommandCards(kind: kind, args: args, result: content, progress: tool.progress?.content)
        case .read_file, .edit_file, .write_file, .apply_patch, .glob, .grep:
            FileCards(kind: kind, args: args, result: content)
        case .spawn_agent, .send_message, .wait_agent, .interrupt_agent, .list_agents, .read_session_history,
             .list_agent_definitions, .get_agent_options, .set_agent_option, .reload_agent:
            AgentCards(kind: kind, args: args, result: content, sessions: sessions, openSession: openSession, openConversation: openConversation)
        case .send_world_message, .list_world_peers, .get_world_message, .inspect_world_peer, .read_world_conversation, .interrupt_world_session:
            WorldCards(kind: kind, args: args, result: content)
        case .list_executors, .list_skills, .search_skills, .get_skill:
            EnvironmentCards(kind: kind, args: args, result: content)
        }
    }
}

extension JSONValue {
    fileprivate var fields: [String: JSONValue]? { if case .object(let fields) = self { fields } else { nil } }
    subscript(key: String) -> JSONValue? { fields?[key] }
    var string: String? { if case .string(let value) = self { value } else { nil } }
    var array: [JSONValue]? { if case .array(let value) = self { value } else { nil } }
    var isTrue: Bool { self == .bool(true) }
    var isNonzeroNumber: Bool {
        switch self {
        case .integer(let n): n != 0
        case .unsignedInteger(let n): n != 0
        case .number(let n): n != 0
        case .decimal(let n): n != 0
        default: false
        }
    }
    var displayText: String {
        if let string { return string }
        let encoder = JSONEncoder()
        encoder.outputFormatting = [.prettyPrinted, .sortedKeys, .withoutEscapingSlashes]
        return (try? encoder.encode(self)).map { String(decoding: $0, as: UTF8.self) } ?? ""
    }
}

struct ToolFact: View {
    let title: String
    let value: String?

    init(_ title: String, _ value: String?) { self.title = title; self.value = value }

    var body: some View {
        if let value, !value.isEmpty {
            VStack(alignment: .leading, spacing: 2) {
                Text(verbatim: title).font(.caption).foregroundStyle(.secondary)
                Text(verbatim: value).textSelection(.enabled)
            }
        }
    }
}

// ToolOutput 仅折叠手机上显示的正文，复制保留未折叠的原文。
struct ToolOutput: View {
    let title: String
    let text: String
    var terminal = false
    var language: String? = nil
    @Environment(\.colorScheme) private var colorScheme
    @State private var highlighted: AttributedString?
    @State private var highlightingSource: String?
    @State private var showsFull = false

    var body: some View {
        if !text.isEmpty {
            let source = terminal ? text.replacingOccurrences(of: #"\x1B(?:\[[0-?]*[ -/]*[@-~]|\][^\x07\x1B]*(?:\x07|\x1B\\))"#, with: "", options: .regularExpression) : text
            let preview = String(source.prefix(2400).split(separator: "\n", omittingEmptySubsequences: false).prefix(12).joined(separator: "\n"))
            let visible = showsFull ? source : preview
            VStack(alignment: .leading, spacing: 4) {
                Text(verbatim: title).font(.caption).foregroundStyle(.secondary)
                CodeOutputBlock(copyLabel: "复制输出", copyText: source) {
                    Text((highlightingSource == visible ? highlighted : nil) ?? AttributedString(visible)).font(.caption.monospaced())
                }
                .task(id: [visible, language ?? "", colorScheme == .dark ? "dark" : "light"]) {
                    highlightingSource = visible
                    if let language, !language.isEmpty, visible.utf8.count <= 8_192 {
                        highlighted = CodeHighlighter.highlight(visible, language: language, isDark: colorScheme == .dark)
                    } else { highlighted = nil }
                }
                if preview != source {
                    Button(showsFull ? "收起输出" : "展开全部输出") { showsFull.toggle() }
                        .buttonStyle(.plain).font(.system(size: 13)).foregroundStyle(.secondary)
                }
            }
        }
    }
}
