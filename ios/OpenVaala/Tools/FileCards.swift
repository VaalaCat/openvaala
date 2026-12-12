import RuntimeProtocol
import SwiftUI

struct FileCards: View {
    let kind: ToolKind
    let args: JSONValue?
    let result: JSONValue?

    var body: some View {
        switch kind {
        case .read_file:
            let path = result?["path"]?.string ?? args?["path"]?.string
            ToolFact("路径", path)
            let content = result?["content"]?.string ?? result?.string
            let lines = content.map(ReadFileLines.init)
            HStack(alignment: .top, spacing: 12) {
                if let start = lines?.first, let end = lines?.last {
                    ToolFact("行范围", start == end ? "\(start)" : "\(start)–\(end)")
                }
                ToolFact("字节数", result?["size"]?.displayText)
                ToolFact("图片类型", result?["mime_type"]?.string)
                if let width = result?["width"], let height = result?["height"] { ToolFact("尺寸", "\(width.displayText) × \(height.displayText)") }
            }
            if result?["truncated"]?.isTrue == true { Text("文件内容已截断").foregroundStyle(.secondary) }
            if result?["compressed"]?.isTrue == true { Text("图片已压缩").foregroundStyle(.secondary) }
            if let lines { ToolOutput(title: "文件内容", text: lines.text, language: path.map { ($0 as NSString).pathExtension.lowercased() }) }
            if result?["eof"] == .bool(false) {
                Label("还有更多行", systemImage: "ellipsis").foregroundStyle(.secondary)
            }
        case .edit_file, .write_file:
            let path = result?["path"]?.string ?? args?["path"]?.string ?? args?["file_path"]?.string
            if args?["path"]?.string == nil, args?["file_path"]?.string == nil { ToolFact("路径", path) }
            if let patch = result?["patch"]?.string ?? result?["diff"]?.string ?? args?["patch"]?.string {
                PatchLines(lines: patch.components(separatedBy: .newlines))
            } else if kind == .edit_file {
                if let old = args?["old_string"]?.string ?? args?["old_text"]?.string { ToolOutput(title: "替换前", text: old) }
                if let new = args?["new_string"]?.string ?? args?["new_text"]?.string { ToolOutput(title: "替换后", text: new) }
            } else if let content = args?["content"]?.string ?? args?["text"]?.string ?? result?["content"]?.string {
                ToolOutput(title: "写入内容", text: content, language: path.map { ($0 as NSString).pathExtension.lowercased() })
            }
            ToolFact("结果", result?["message"]?.string ?? result?.string)
        case .apply_patch:
            PatchDetails(patch: PatchRecord(args?["patch"]?.string ?? ""), result: result)
        case .glob, .grep:
            ToolFact("匹配条件", args?["pattern"]?.string)
            ToolFact("搜索位置", args?["path"]?.string)
            ToolFact("文件筛选", args?["glob"]?.string)
            let matches = result?[kind == .glob ? "paths" : "matches"]?.array ?? []
            if result != nil { Text("\(matches.count) 条匹配").foregroundStyle(.secondary) }
            let lines = matches.compactMap { match -> String? in
                if kind == .glob { return match.string }
                guard let path = match["path"]?.string else { return nil }
                return "\(path):\(match["line"]?.displayText ?? ""): \(match["text"]?.string ?? "")"
            }
            ToolOutput(title: "匹配结果", text: lines.joined(separator: "\n"))
            if result?["truncated"]?.isTrue == true { Text("匹配结果已截断").foregroundStyle(.secondary) }
        default: EmptyView()
        }
    }
}

struct ReadFileLines {
    let text: String
    let first: Int?
    let last: Int?

    init(_ content: String) {
        var numbers: [Int] = []
        text = content.split(separator: "\n", omittingEmptySubsequences: false).map { line in
            guard let delimiter = line.range(of: ": "), let number = Int(line[..<delimiter.lowerBound]) else { return String(line) }
            numbers.append(number)
            return String(line[delimiter.upperBound...])
        }.joined(separator: "\n")
        first = numbers.first; last = numbers.last
    }
}

// PatchRecord 从补丁原文分离文件和行；实际应用范围来自结果，而不是输入。
struct PatchRecord {
    struct File {
        let action: String
        let path: String
        var lines: [String] = []
        var additions: Int { lines.count { $0.hasPrefix("+") } }
        var removals: Int { lines.count { $0.hasPrefix("-") } }
    }
    let files: [File]

    init(_ source: String) {
        var files: [File] = []
        for part in source.split(separator: "\n", omittingEmptySubsequences: false) {
            let line = String(part)
            if let marker = ["Add", "Update", "Delete"].first(where: { line.hasPrefix("*** \($0) File: ") }) {
                files.append(File(action: marker, path: String(line.dropFirst("*** \(marker) File: ".count))))
            } else if !files.isEmpty, line != "*** End Patch", line != "*** End of File", !line.isEmpty {
                files[files.count - 1].lines.append(line)
            }
        }
        self.files = files
    }
}

private struct PatchDetails: View {
    let patch: PatchRecord
    let result: JSONValue?

    var body: some View {
        if let problem = result?["problem"] {
            ToolFact("补丁未完整应用", problem["message"]?.string ?? problem["error"]?.string ?? problem.displayText)
        }
        let applied = ["added", "updated", "deleted"].flatMap { result?[$0]?.array?.compactMap(\.string) ?? [] }
        ForEach(Array(patch.files.enumerated()), id: \.offset) { _, file in
            let operation = file.action == "Add" ? "新增" : file.action == "Delete" ? "删除" : "更新"
            HStack(spacing: 8) {
                Text(operation)
                if result != nil, !applied.contains(file.path) { Text("未应用").foregroundStyle(.secondary) }
                Spacer(minLength: 0)
                Text("+\(file.additions)").foregroundStyle(.green)
                Text("−\(file.removals)").foregroundStyle(.red)
            }.font(.caption).monospacedDigit()
            Text(file.path).textSelection(.enabled)
            if !file.lines.isEmpty { PatchLines(lines: file.lines) }
        }
    }
}

private struct PatchLines: View {
    let lines: [String]
    @State private var showsAll = false

    var body: some View {
        let visible = showsAll ? lines[...] : lines.prefix(18)
        ScrollView(.horizontal) {
            LazyVStack(alignment: .leading, spacing: 0) {
                ForEach(Array(visible.enumerated()), id: \.offset) { _, line in
                    let shade: Color = line.hasPrefix("+") ? .green : line.hasPrefix("-") ? .red : .clear
                    Text(verbatim: line).fixedSize(horizontal: true, vertical: false)
                        .padding(.horizontal, 10).padding(.vertical, 3)
                        .frame(maxWidth: .infinity, alignment: .leading).background(shade.opacity(0.13))
                }
            }.font(.caption.monospaced()).textSelection(.enabled).padding(.vertical, 7)
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Color(uiColor: .secondarySystemBackground), in: markdownBlockShape)
        .clipShape(markdownBlockShape)
        if lines.count > 18 { Button(showsAll ? "收起补丁" : "展开完整补丁") { showsAll.toggle() }.font(.caption) }
    }
}
