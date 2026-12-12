import RuntimeProtocol
import SwiftUI

struct CommandCards: View {
    let kind: ToolKind
    let args: JSONValue?
    let result: JSONValue?
    let progress: JSONValue?
    @State private var showsFullOutput = false

    var body: some View {
        switch kind {
        case .bash, .read_command_output, .stop_command:
            let command = args?["command"]?.string
            let output = (result?["output"]?.string ?? result?.string ?? progress?["output"]?.string ?? progress?.string)?
                .replacingOccurrences(of: #"\x1B(?:\[[0-?]*[ -/]*[@-~]|\][^\x07\x1B]*(?:\x07|\x1B\\))"#, with: "", options: .regularExpression)
            let preview = output.map { String($0.prefix(2400).split(separator: "\n", omittingEmptySubsequences: false).prefix(12).joined(separator: "\n")) }
            let directory = args?["cwd"]?.string
            let copyText = [command, output].compactMap { $0 }.joined(separator: "\n")
            VStack(alignment: .leading, spacing: 0) {
                HStack(spacing: 8) {
                    Image(systemName: "terminal")
                    if let status = commandStatusLabel(result?["status"]?.string) { Text(status) }
                    if let code = result?["exit_code"], code != .null { Text("退出码 \(code.displayText)").monospacedDigit() }
                    Spacer(minLength: 0)
                    if !copyText.isEmpty {
                        Button("复制输出", systemImage: "doc.on.doc") { UIPasteboard.general.string = copyText }
                            .labelStyle(.iconOnly).buttonStyle(.plain).frame(width: 32, height: 32).contentShape(Rectangle())
                    }
                }.font(.caption).foregroundStyle(.secondary).padding(.leading, 12).padding(.trailing, 4).frame(minHeight: 32)
                Divider().padding(.horizontal, 12)
                if let directory, !directory.isEmpty, directory != "." {
                    Text(verbatim: directory).lineLimit(1).truncationMode(.middle).font(.caption).foregroundStyle(.secondary)
                        .padding(.horizontal, 12).padding(.top, 8)
                }
                if !copyText.isEmpty {
                    ScrollView(.horizontal) {
                        VStack(alignment: .leading, spacing: 6) {
                            if let command { Text(verbatim: "$ " + command).fontWeight(.semibold) }
                            if let visible = showsFullOutput ? output : preview, !visible.isEmpty { Text(verbatim: visible) }
                        }.font(.caption.monospaced()).fixedSize(horizontal: true, vertical: true).padding(.horizontal, 12).padding(.vertical, 10)
                    }
                }
                if preview != output {
                    Button(showsFullOutput ? "收起输出" : "展开全部输出") { showsFullOutput.toggle() }
                        .buttonStyle(.plain).font(.footnote).foregroundStyle(.secondary).padding([.horizontal, .bottom], 12)
                }
            }.background(Color(uiColor: .secondarySystemBackground), in: markdownBlockShape)
            ToolFact("执行错误", result?["error"]?.string)
            if result?["truncated"]?.isTrue == true { Text("输出已截断").foregroundStyle(.secondary) }
        case .write_stdin:
            ToolFact("命令 ID", args?["command_id"]?.string)
            if let chars = args?["chars"]?.string { ToolOutput(title: "发送内容", text: chars) }
            ToolFact("写入字节", result?["written_bytes"]?.displayText)
            ToolFact("命令状态", commandStatusLabel(result?["status"]?.string))
        case .list_commands:
            let commands = result?["commands"]?.array ?? []
            if result != nil, commands.isEmpty { Text("没有命令记录") }
            ForEach(Array(commands.enumerated()), id: \.offset) { _, command in
                VStack(alignment: .leading, spacing: 4) {
                    if let text = command["command"]?.string { ToolOutput(title: "命令", text: text) }
                    commandState(command, fallbackID: nil)
                    ToolFact("工作目录", command["cwd"]?.string)
                    if command["interactive"]?.isTrue == true { Text("交互式命令") }
                }
                Divider()
            }
        case .terminal_list:
            let terminals = result?["terminals"]?.array ?? []
            if result != nil, terminals.isEmpty { Text("没有终端记录") }
            ForEach(Array(terminals.enumerated()), id: \.offset) { _, terminal in
                VStack(alignment: .leading, spacing: 4) {
                    terminalState(terminal)
                    ToolFact("工作目录", terminal["directory"]?.string)
                }
                Divider()
            }
        case .terminal_open, .terminal_close, .terminal_send_keys, .terminal_capture:
            terminalState(result)
            ToolFact("工作目录", result?["directory"]?.string ?? args?["directory"]?.string)
            if let keys = args?["keys"]?.string { ToolOutput(title: "按键", text: keys) }
            if let text = result?.string ?? result?["output"]?.string ?? result?["text"]?.string ?? progress?.string {
                ToolOutput(title: "终端画面", text: text, terminal: true)
            }
            if kind == .terminal_close, result != nil { Text("已记录终端关闭") }
        default: EmptyView()
        }
    }

    private func commandState(_ record: JSONValue?, fallbackID: String?) -> some View {
        HStack(alignment: .top, spacing: 12) {
            ToolFact("命令 ID", record?["command_id"]?.string ?? fallbackID)
            ToolFact("状态", commandStatusLabel(record?["status"]?.string))
            if let code = record?["exit_code"], code != .null { ToolFact("退出码", code.displayText) }
            if let reason = record?["stop_reason"]?.string {
                ToolFact("停止原因", ["stopped": "已被 stop_command 停止", "timed_out": "超时停止", "session_closed": "Session 关闭时停止"][reason] ?? reason)
            }
        }
    }

    private func commandStatusLabel(_ status: String?) -> String? {
        status.map { ["running": "仍在运行", "exited": "已退出", "failed": "执行失败"][$0] ?? $0 }
    }

    private func terminalState(_ record: JSONValue?) -> some View {
        HStack(alignment: .top, spacing: 12) {
            ToolFact("终端 ID", record?["terminal_id"]?.string ?? record?["id"]?.string ?? args?["terminal_id"]?.string)
            ToolFact("执行环境", record?["executor_id"]?.string ?? args?["executor_id"]?.string)
            ToolFact("标题", record?["title"]?.string)
            ToolFact("状态", commandStatusLabel(record?["status"]?.string))
        }
    }
}
