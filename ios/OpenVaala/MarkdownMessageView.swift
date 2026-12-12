import Highlightr
import MarkdownUI
import SwiftUI

let markdownBlockShape = RoundedRectangle(cornerRadius: 10, style: .continuous)

// MarkdownFont 对应 Web 正文与标题的三个字体选项，代码另用系统等宽体。
enum MarkdownFont: String, CaseIterable, Sendable {
    case system, notoSerif = "noto-serif", jetBrainsMono = "jetbrains-mono"

    var title: String {
        switch self {
        case .system: "系统"
        case .notoSerif: "Noto Serif"
        case .jetBrainsMono: "JetBrains Mono"
        }
    }

    fileprivate var family: FontProperties.Family {
        switch self {
        case .system: .system()
        case .notoSerif: .custom("NotoSerif-Regular")
        case .jetBrainsMono: .custom("JetBrainsMono-Regular")
        }
    }
}

struct MarkdownFonts: Hashable, Sendable {
    var body: MarkdownFont = .system
    var heading: MarkdownFont = .system
}

private enum MarkdownFontsKey: EnvironmentKey {
    static let defaultValue = MarkdownFonts()
}

extension EnvironmentValues {
    var markdownFonts: MarkdownFonts {
        get { self[MarkdownFontsKey.self] }
        set { self[MarkdownFontsKey.self] = newValue }
    }
}

// MarkdownMessageView 只渲染当前消息；复制时仍使用完整原文。
struct MarkdownMessageView: View, Equatable {
    let source: String
    var isStreaming = false
    @Environment(\.markdownFonts) private var fonts
    @ScaledMetric(relativeTo: .body) private var bodySize = 17.0

    nonisolated static func == (lhs: Self, rhs: Self) -> Bool { lhs.source == rhs.source && lhs.isStreaming == rhs.isStreaming }

    var body: some View {
        let parts = isStreaming ? StreamingMarkdown(source) : StreamingMarkdown(markdown: source)
        VStack(alignment: .leading, spacing: 12) {
            if !parts.markdown.isEmpty {
                Markdown(parts.markdown)
                    .markdownImageProvider(MarkdownPreviewImages())
                    .markdownTheme((bodySize == 17 ? Self.themes[fonts] : nil) ?? Self.messageTheme(fonts, bodySize: bodySize))
            }
            if let code = parts.code {
                MarkdownCodeView(source: code, language: parts.language, isComplete: false)
            } else if let link = parts.link {
                Text(verbatim: link)
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .environment(\.openURL, OpenURLAction { url in
            guard let scheme = url.scheme?.lowercased(), scheme == "https" || scheme == "http" else { return .discarded }
            return .systemAction
        })
    }

    // 正文、标题、行内代码对应 Web 的 reading、title/section、code-reading。
    private static let themes = Dictionary(uniqueKeysWithValues: MarkdownFont.allCases.flatMap { body in
        MarkdownFont.allCases.map { heading in
            let fonts = MarkdownFonts(body: body, heading: heading)
            return (fonts, messageTheme(fonts))
        }
    })

    private static func messageTheme(_ fonts: MarkdownFonts, bodySize: CGFloat = 17) -> MarkdownUI.Theme {
        MarkdownUI.Theme()
        .text { FontFamily(fonts.body.family); FontSize(bodySize); ForegroundColor(.primary) }
        .code {
            FontFamily(.system(.monospaced))
            FontSize(.rem(0.9))
            BackgroundColor(Color.primary.opacity(0.06))
        }
        .link { ForegroundColor(Color(uiColor: .link)); UnderlineStyle(.single) }
        .heading1 { heading($0, scale: 1.47, font: fonts.heading) }
        .heading2 { heading($0, scale: 1.24, font: fonts.heading) }
        .heading3 { heading($0, scale: 1.06, font: fonts.heading) }
        .heading4 { heading($0, scale: 1, font: fonts.heading) }
        .heading5 { heading($0, scale: 1, font: fonts.heading) }
        .heading6 { heading($0, scale: 1, font: fonts.heading) }
        .paragraph {
            $0.label.fixedSize(horizontal: false, vertical: true)
                .relativeLineSpacing(.em(0.27)).markdownMargin(top: 0, bottom: 12)
        }
        .list { $0.label.markdownMargin(top: 0, bottom: 8) }
        .listItem { $0.label.labelStyle(MarkdownListItemStyle()).padding(.vertical, 1).markdownMargin(top: 0, bottom: 2) }
        .bulletedListMarker { _ in
            Text("•").relativeFrame(minWidth: .em(1.5), alignment: .trailing).accessibilityHidden(true)
        }
        .blockquote { quote in
            quote.label
                .markdownTextStyle { ForegroundColor(.secondary); FontStyle(.italic) }
                .padding(.leading, 16)
                .overlay(alignment: .leading) { Rectangle().fill(.quaternary).frame(width: 4) }
                .markdownMargin(top: 0, bottom: 12)
        }
        .codeBlock { code in
            MarkdownCodeView(source: code.content, language: code.language, isComplete: true)
                .markdownMargin(top: 0, bottom: 12)
        }
        .table { table in
            MarkdownTableActions(table: table, grid: tableGrid(table))
            .markdownMargin(top: 0, bottom: 12)
        }
        .tableCell { cell in
            cell.label.markdownTextStyle { if cell.row == 0 { FontWeight(.medium) } }
                .fixedSize(horizontal: true, vertical: false)
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(.horizontal, 16).padding(.vertical, 8)
        }
        .thematicBreak { Divider().markdownMargin(top: 0, bottom: 12) }
    }

    private static func heading(_ heading: BlockConfiguration, scale: CGFloat, font: MarkdownFont) -> some View {
        heading.label.markdownTextStyle { FontFamily(font.family); FontSize(.rem(scale)); FontWeight(.semibold) }
            .relativeLineSpacing(.em(0.35)).markdownMargin(top: 0, bottom: 12)
    }

    private static func tableGrid(_ table: BlockConfiguration) -> some View {
        table.label
            .markdownTableBorderStyle(.init(.insideHorizontalBorders, color: Color(uiColor: .separator), width: 0.5))
            .markdownTableBackgroundStyle(.init { row, _ in
                Color(uiColor: row == 0 ? .secondarySystemBackground : .systemBackground)
            })
            .background(Color(uiColor: .secondarySystemBackground))
    }
}

private struct MarkdownTableActions<Grid: View>: View {
    let table: BlockConfiguration
    let grid: Grid
    @State private var fullScreen = false

    var body: some View {
        VStack(alignment: .trailing, spacing: 4) {
            HStack(spacing: 0) {
                Menu { copyActions } label: {
                    Image(systemName: "doc.on.doc").font(.footnote.weight(.medium)).foregroundStyle(.secondary)
                        .frame(width: 44, height: 44).contentShape(Rectangle()).padding(.vertical, -9)
                }.accessibilityLabel("复制表格").accessibilityIdentifier("markdown-table-actions")
                Button { fullScreen = true } label: {
                    Image(systemName: "arrow.up.left.and.arrow.down.right").font(.footnote.weight(.medium)).foregroundStyle(.secondary)
                        .frame(width: 44, height: 44).contentShape(Rectangle()).padding(.vertical, -9)
                }.buttonStyle(.plain).accessibilityLabel("全屏查看表格").accessibilityIdentifier("markdown-table-expand")
            }
            tableFrame {
                ViewThatFits(in: .horizontal) {
                    grid.frame(maxWidth: .infinity)
                    ScrollView(.horizontal) { grid.fixedSize(horizontal: true, vertical: false) }
                }
            }.contextMenu { actions }
        }
        .sheet(isPresented: $fullScreen) {
            NavigationStack {
                ScrollView([.horizontal, .vertical]) {
                    tableFrame { grid.fixedSize(horizontal: true, vertical: true) }
                        .padding(.vertical, 16)
                }
                .padding(.horizontal, 16)
                .frame(maxWidth: .infinity, maxHeight: .infinity).background(AppTheme.sheet)
                    .accessibilityIdentifier("markdown-table-fullscreen")
                    .navigationTitle("表格").navigationBarTitleDisplayMode(.inline)
                    .toolbar {
                        ToolbarItem(placement: .topBarLeading) { Menu("复制表格", systemImage: "doc.on.doc") { copyActions } }
                        ToolbarItem(placement: .confirmationAction) { Button("完成") { fullScreen = false } }
                    }
            }.tint(.primary).presentationDetents([.large]).presentationBackground(AppTheme.sheet)
        }
    }

    private func tableFrame<Content: View>(@ViewBuilder content: () -> Content) -> some View {
        content().clipShape(markdownBlockShape)
            .overlay { markdownBlockShape.strokeBorder(AppTheme.hairline, lineWidth: 0.5).allowsHitTesting(false) }
    }

    @ViewBuilder private var actions: some View {
        copyActions
        Button("全屏查看", systemImage: "arrow.up.left.and.arrow.down.right") { fullScreen = true }
    }

    @ViewBuilder private var copyActions: some View {
        Button("复制 Markdown", systemImage: "doc.on.doc") { UIPasteboard.general.string = table.content.renderMarkdown() }
        Button("复制 CSV", systemImage: "tablecells") { UIPasteboard.general.string = markdownTableCSV(table.content.renderMarkdown()) }
    }
}

// 从已解析的 Markdown 表格导出不含格式标记的 CSV。
func markdownTableCSV(_ source: String) -> String {
    // 1. 按竖线拆分，保留转义后的竖线和反斜线。
    source.split(whereSeparator: \.isNewline).enumerated().compactMap { index, line -> String? in
        guard index != 1 else { return nil }
        var cells: [String] = []
        var cell = ""
        var escaped = false
        let row = line.trimmingCharacters(in: .whitespaces)
        for character in row.dropFirst(row.hasPrefix("|") ? 1 : 0) {
            if escaped { cell.append("\\"); cell.append(character); escaped = false }
            else if character == "\\" { escaped = true }
            else if character == "|" { cells.append(cell); cell = "" }
            else { cell.append(character) }
        }
        if !row.hasSuffix("|") || !cell.isEmpty { cells.append(cell) }
        // 2. 渲染单元格纯文本并按 CSV 规则转义。
        return cells.map { raw in
            let value = MarkdownContent(raw.trimmingCharacters(in: .whitespaces)).renderPlainText().trimmingCharacters(in: .newlines)
            if value.contains(",") || value.contains("\"") || value.contains(where: \.isNewline) {
                return "\"" + value.replacingOccurrences(of: "\"", with: "\"\"") + "\""
            }
            return value
        }.joined(separator: ",")
    }.joined(separator: "\r\n")
}

private struct MarkdownListItemStyle: LabelStyle {
    func makeBody(configuration: Configuration) -> some View {
        HStack(alignment: .firstTextBaseline, spacing: 7) {
            configuration.icon.foregroundStyle(.secondary)
            configuration.title
        }
    }
}

// StreamingMarkdown 分离尚未闭合的围栏或链接；不会改写消息原文。
struct StreamingMarkdown {
    var markdown: String
    var code: String?
    var language: String?
    var link: String?

    init(markdown: String) { self.markdown = markdown }

    // 复制闭合的围栏代码，不复制 Markdown 标记。
    static func codeBlocks(in source: String) -> [String] {
        let pattern = #"(?ms)^ {0,3}(`{3,}|~{3,})[^\n]*\n(.*?)^ {0,3}\1[`~]*[ \t]*$"#
        guard let regex = try? NSRegularExpression(pattern: pattern) else { return [] }
        let text = source as NSString
        return regex.matches(in: source, range: NSRange(location: 0, length: text.length)).map {
            text.substring(with: $0.range(at: 2))
        }
    }

    init(_ source: String) {
        // 1. 按 CommonMark 顶层围栏规则匹配成对的反引号与波浪线。
        markdown = source
        var fence: (start: String.Index, body: String.Index, marker: Character, count: Int, language: String?)?
        var start = source.startIndex
        for line in source.split(separator: "\n", omittingEmptySubsequences: false) {
            let end = line.endIndex
            let next = end < source.endIndex ? source.index(after: end) : end
            let indent = line.prefix { $0 == " " }.count
            let trimmed = line.dropFirst(indent)
            if indent <= 3, let marker = trimmed.first, marker == "`" || marker == "~" {
                let count = trimmed.prefix { $0 == marker }.count
                let info = trimmed.dropFirst(count).trimmingCharacters(in: .whitespacesAndNewlines)
                if let opened = fence {
                    if opened.marker == marker, count >= opened.count, info.isEmpty { fence = nil }
                } else if count >= 3, marker != "`" || !info.contains("`") {
                    fence = (start, next, marker, count, info.split(whereSeparator: \.isWhitespace).first.map(String.init))
                }
            }
            start = next
        }
        if let fence {
            markdown = String(source[..<fence.start])
            code = String(source[fence.body...])
            language = fence.language
            return
        }
        // 2. GFM 会自动链接裸 URL；未闭合的链接只以原文显示到本行末尾。
        let lastLineStart = source.lastIndex(of: "\n").map { source.index(after: $0) } ?? source.startIndex
        if let open = source[lastLineStart...].range(of: #"!?\[[^\]\n]*\]\([^\)\n]*$"#, options: .regularExpression) {
            markdown = String(source[..<open.lowerBound])
            link = String(source[open.lowerBound...])
        }
    }
}

private struct MarkdownCodeView: View {
    let source: String
    let language: String?
    let isComplete: Bool
    @Environment(\.colorScheme) private var colorScheme
    @ScaledMetric(relativeTo: .caption) private var codeSize = 12.0
    @State private var highlighted: AttributedString?

    var body: some View {
        CodeOutputBlock(copyLabel: isComplete ? "复制代码块" : nil, copyText: source) {
            Text(highlighted ?? AttributedString(source))
                .font(.system(size: codeSize, design: .monospaced)).lineSpacing(codeSize / 3)
                .accessibilityIdentifier(isComplete ? "complete-code" : "streaming-code")
        }
        .task(id: HighlightKey(source: source, language: language, isComplete: isComplete, isDark: colorScheme == .dark)) {
            highlighted = nil
            guard isComplete, let language, source.utf8.count <= 8_192, !Task.isCancelled else { return }
            highlighted = CodeHighlighter.highlight(source, language: language.lowercased(), isDark: colorScheme == .dark)
        }
    }

    private struct HighlightKey: Hashable {
        let source: String
        let language: String?
        let isComplete: Bool
        let isDark: Bool
    }
}


// 复制按钮独占代码块标题行；正文横向滚动。
struct CodeOutputBlock<Content: View>: View {
    let copyLabel: String?
    let copyText: String
    @ViewBuilder let content: () -> Content

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            if let copyLabel {
                Button(copyLabel, systemImage: "doc.on.doc") { UIPasteboard.general.string = copyText }
                    .labelStyle(.iconOnly).buttonStyle(.plain).font(.caption)
                    .foregroundStyle(.secondary).frame(width: 34, height: 28).contentShape(Rectangle())
                    .frame(maxWidth: .infinity, alignment: .trailing).padding(.trailing, 4)
            }
            ScrollView(.horizontal) {
                content()
                    .fixedSize(horizontal: true, vertical: true)
                    .padding(.horizontal, 12).padding(.bottom, 10).padding(.top, copyLabel == nil ? 10 : 0)
            }
            .scrollIndicators(.hidden)
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Color(uiColor: .secondarySystemBackground), in: markdownBlockShape)
        .clipShape(markdownBlockShape)
    }
}

@MainActor enum CodeHighlighter {
    private static let engine = Highlightr()
    private static let languages = Set(engine?.supportedLanguages() ?? [])
    private static let aliases = ["js": "javascript", "ts": "typescript", "sh": "bash", "shell": "bash", "py": "python", "rs": "rust", "c++": "cpp"]

    static func highlight(_ source: String, language: String, isDark: Bool) -> AttributedString? {
        // 1. 未知语言保持原文，只向 Highlightr 传送已知的语言。
        let language = aliases[language] ?? language
        guard languages.contains(language), let engine,
              engine.setTheme(to: isDark ? "github-dark" : "github-gist"),
              let rendered = engine.highlight(source, as: language), rendered.string == source else { return nil }
        // 2. 只提取 token 色彩；字号仍跟随 iOS 的动态字体。
        var text = AttributedString()
        rendered.enumerateAttribute(.foregroundColor, in: NSRange(location: 0, length: rendered.length)) { color, range, _ in
            var token = AttributedString((rendered.string as NSString).substring(with: range))
            if let color = color as? UIColor { token.foregroundColor = Color(uiColor: color) }
            text += token
        }
        return text
    }
}
