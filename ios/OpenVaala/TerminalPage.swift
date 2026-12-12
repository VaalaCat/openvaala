import Observation
import RuntimeClient
import SwiftTerm
import SwiftUI
import UIKit

// TerminalCanvas 持有一个 SwiftTerm 视图，并将输入和行列变化交给该终端接入。
@MainActor @Observable final class TerminalCanvas: NSObject, TerminalDisplay, TerminalViewDelegate {
    let view: RemoteTerminalView
    weak var session: TerminalSession?
    private(set) var title = ""
    private(set) var controlArmed = false
    private var isApplyingReplayGrid = false
    private var visible = false

    override init() {
        view = RemoteTerminalView(frame: .zero)
        super.init()
        view.inputAccessoryView = nil
        view.setCursorStyle(.steadyBlock)
        view.terminalDelegate = self
        view.accessibilityIdentifier = "terminal-canvas"
        view.configureColors()
        DispatchQueue.main.async { [weak view] in view?.configureColors(force: true) }
    }

    func feed(_ bytes: Data) { view.feed(byteArray: Array(bytes)[...]) }

    func clear() {
        // 1. 清除历史和残余控制序列，再由后续帧填充画面。
        view.resetToInitialState()
        view.feed(text: "\u{1b}[3J\u{1b}[2J\u{1b}[H")
        view.configureColors(force: true)
    }

    func resize(cols: Int, rows: Int) {
        // 1. 暂时按远端布局回放；这个行列变化不回传给远端。
        isApplyingReplayGrid = true
        view.isReplaying = true
        view.resize(cols: cols, rows: rows)
        isApplyingReplayGrid = false
    }

    func finishReplay() async {
        // 1. 恢复屏幕行列并等待主队列中已排入的自动应答。
        view.isReplaying = false
        view.restoreVisibleGrid()
        view.applyPendingFontSize()
        await withCheckedContinuation { continuation in
            DispatchQueue.main.async { [view] in
                view.configureColors(force: true)
                continuation.resume()
            }
        }
    }

    func setVisible(_ visible: Bool) {
        self.visible = visible
        if visible, let grid = view.visibleGrid { session?.fit(rows: grid.rows, cols: grid.cols) }
        if !visible {
            _ = view.resignFirstResponder()
            clearControl()
            session?.hide()
        }
    }

    func sizeChanged(source: TerminalView, newCols: Int, newRows: Int) {
        guard !isApplyingReplayGrid, let cols = UInt16(exactly: newCols), let rows = UInt16(exactly: newRows), cols > 0, rows > 0 else { return }
        view.visibleGrid = (rows, cols)
        if visible { session?.fit(rows: rows, cols: cols) }
    }

    func setTerminalTitle(source: TerminalView, title: String) { self.title = title }

    func send(source: TerminalView, data: ArraySlice<UInt8>) {
        session?.sendInput(Data(data))
    }

    func hostCurrentDirectoryUpdate(source: TerminalView, directory: String?) {}
    func scrolled(source: TerminalView, position: Double) {}
    func rangeChanged(source: TerminalView, startY: Int, endY: Int) {}

    enum Key: String, CaseIterable {
        case escape = "Esc", tab = "Tab", enter = "Enter", control = "Ctrl"
        case up = "↑", down = "↓", left = "←", right = "→", home = "Home", end = "End", paste = "粘贴"
        var label: String {
            switch self {
            case .control: "单次 Control"
            case .up: "上方向键"
            case .down: "下方向键"
            case .left: "左方向键"
            case .right: "右方向键"
            default: rawValue
            }
        }
    }

    // 将软按键交给 SwiftTerm；粘贴只调用系统输入入口一次。
    func press(_ key: Key) {
        guard session?.phase == .running else { return }
        switch key {
        case .escape: view.send([0x1B])
        case .tab: view.send([0x09])
        case .enter: view.send([0x0D])
        case .control:
            controlArmed.toggle()
            view.controlModifier = controlArmed
        case .up: view.sendKeyUp()
        case .down: view.sendKeyDown()
        case .left: view.sendKeyLeft()
        case .right: view.sendKeyRight()
        case .home: view.sendKeyHome()
        case .end: view.sendKeyEnd()
        case .paste: view.paste(nil)
        }
    }

    func clearControl() {
        controlArmed = false
        view.controlModifier = false
    }
}

@MainActor final class RemoteTerminalView: TerminalView {
    var isReplaying = false
    var visibleGrid: (rows: UInt16, cols: UInt16)?
    private var appliedStyle: UIUserInterfaceStyle?
    private var pendingFontSize: Int?

    override func didMoveToWindow() {
        super.didMoveToWindow()
        configureColors()
    }

    override func layoutSubviews() {
        guard !isReplaying, bounds.width > 0, bounds.height > 0 else { return }
        super.layoutSubviews()
    }

    func restoreVisibleGrid() {
        if let visibleGrid, let grid = terminalInputStateSnapshot(),
           grid.dimensions.rows != Int(visibleGrid.rows) || grid.dimensions.cols != Int(visibleGrid.cols) {
            resize(cols: Int(visibleGrid.cols), rows: Int(visibleGrid.rows))
        }
        setNeedsLayout()
    }

    // 更新已有画布的字号；回放结束后再应用暂存值。
    func updateFontSize(_ size: Int) {
        // 1. 将最近一次字号留到可以更新行列时。
        pendingFontSize = size
        if !isReplaying { applyPendingFontSize() }
    }

    func applyPendingFontSize() {
        guard let size = pendingFontSize else { return }
        pendingFontSize = nil
        guard font.pointSize != CGFloat(size) else { return }
        font = .monospacedSystemFont(ofSize: CGFloat(size), weight: .regular)
        setNeedsLayout()
    }

    override func insertText(_ text: String) {
        if controlModifier {
            // 1. 交给 SwiftTerm 转换可映射键，其余输入照原样发送。
            let mapped = text.utf8.count == 1 && text.utf8.contains {
                (0x41...0x5A).contains($0) || (0x61...0x7A).contains($0) || " 2345678@?[\\]^_/".utf8.contains($0)
            }
            if !mapped { controlModifier = false }
        }
        super.insertText(text)
    }

    func configureColors(force: Bool = false) {
        guard force || appliedStyle != traitCollection.userInterfaceStyle else { return }
        appliedStyle = traitCollection.userInterfaceStyle
        // 1. 解析外观中的默认前景、背景和选择色；不更改 ANSI 调色板。
        let ink = AppTheme.terminalInk.resolvedColor(with: traitCollection)
        let paper = AppTheme.terminalPaper.resolvedColor(with: traitCollection)
        nativeForegroundColor = ink
        nativeBackgroundColor = paper
        caretColor = ink
        selectionHandleColor = ink
        selectedTextBackgroundColor = UIColor.tertiarySystemFill.resolvedColor(with: traitCollection)
        tintColor = ink
        backgroundColor = .clear
        layer.backgroundColor = paper.cgColor
        isOpaque = false
        layer.isOpaque = false
        setNeedsDisplay()
    }
}

// TerminalPage 显示终端和独立于画布的状态条、软按键及管理操作。
struct TerminalPage: View {
    let session: TerminalSession
    let canvas: TerminalCanvas
    var onWorkspace: () -> Void
    var onClose: () -> Void
    var onRestart: () -> Void
    @State private var resetError: String?
    @Environment(\.colorScheme) private var colorScheme
    @AppStorage("appearance.terminalFontSize") private var fontSize = TerminalFontSize.standard

    var body: some View {
        VStack(spacing: 0) {
            if let status {
                Label(status.text, systemImage: status.symbol)
                    .font(.footnote).foregroundStyle(status.color)
                    .frame(maxWidth: .infinity, alignment: .leading).padding(.horizontal, 16).padding(.vertical, 10)
                    .background(AppTheme.quietFill)
            }
            if session.truncationCount > 0 {
                Label("较早的终端输出已截断", systemImage: "scissors")
                    .font(.footnote).foregroundStyle(.orange)
                    .frame(maxWidth: .infinity, alignment: .leading).padding(.horizontal, 16).padding(.vertical, 8)
                    .background(AppTheme.quietFill)
                    .accessibilityIdentifier("terminal-truncated")
            }
            TerminalSurface(canvas: canvas, colorScheme: colorScheme, fontSize: fontSize)
                .frame(maxWidth: .infinity, maxHeight: .infinity)
                .clipped()
            if session.phase == .exited {
                Button("重新启动", systemImage: "arrow.clockwise", action: onRestart)
                    .font(.subheadline.weight(.semibold)).frame(maxWidth: .infinity, minHeight: 48)
                    .background(AppTheme.quietFill).buttonStyle(.plain)
                    .accessibilityIdentifier("terminal-restart")
            } else {
                keyBar
            }
        }
        .background(AppTheme.canvas)
        .navigationTitle(canvas.title.isEmpty ? "终端" : canvas.title)
        .navigationBarTitleDisplayMode(.inline)
        .toolbar {
            ToolbarItem(placement: .topBarTrailing) {
                Button("工作区", systemImage: "arrow.triangle.branch") {
                    _ = canvas.view.resignFirstResponder()
                    onWorkspace()
                }
                    .labelStyle(.iconOnly).accessibilityIdentifier("session-switcher")
            }
        }
        .onAppear { canvas.setVisible(true) }
        .onDisappear { canvas.setVisible(false) }
        .onReceive(NotificationCenter.default.publisher(for: .terminalViewControlModifierReset, object: canvas.view)) { _ in
            canvas.clearControl()
        }
        .onChange(of: session.phase) { _, phase in
            if phase != .running { canvas.clearControl() }
            if phase == .exited { _ = canvas.view.resignFirstResponder() }
        }
        .alert("无法重置终端", isPresented: Binding(get: { resetError != nil }, set: { if !$0 { resetError = nil } })) {
            Button("完成", role: .cancel) {}
        } message: { Text(resetError ?? "") }
    }

    private var status: (text: String, symbol: String, color: SwiftUI.Color)? {
        switch session.phase {
        case .opening: ("正在打开终端", "terminal", .secondary)
        case .replaying: ("正在补齐终端输出", "arrow.clockwise", .secondary)
        case .reconnecting: ("正在重新连接终端", "arrow.clockwise", .orange)
        case .running: nil
        case .exited:
            (session.errorMessage ?? session.exitCode.map { "终端已退出（退出码 \($0)）" } ?? "终端已结束",
                "stop.circle", session.errorMessage != nil || (session.exitCode ?? 0) != 0 ? .red : .secondary)
        }
    }

    private var keyBar: some View {
        ScrollView(.horizontal) {
            HStack(spacing: 0) {
                ForEach(TerminalCanvas.Key.allCases, id: \.self) { key in
                    Button { canvas.press(key) } label: {
                        Text(key.rawValue)
                            .font(.caption.weight(.semibold))
                            .padding(.horizontal, 8).frame(minWidth: 38, minHeight: 30)
                            .background(key == .control && canvas.controlArmed ? AppTheme.selection : AppTheme.quietFill, in: .rect(cornerRadius: 8))
                            .padding(.horizontal, 3).frame(minWidth: 44, minHeight: 44)
                            .contentShape(Rectangle())
                    }.buttonStyle(.plain).accessibilityLabel(key.label)
                }
                Menu {
                    Button("重置终端", systemImage: "arrow.clockwise") {
                        Task {
                            do { try await session.reset() }
                            catch { resetError = error.localizedDescription }
                        }
                    }
                    Button("关闭终端", systemImage: "xmark.circle", role: .destructive, action: onClose)
                } label: {
                    Image(systemName: "ellipsis").frame(width: 44, height: 44).contentShape(Rectangle())
                }.accessibilityLabel("终端操作")
            }.padding(.horizontal, 8)
        }
        .foregroundStyle(.primary).tint(.primary)
        .scrollIndicators(.hidden)
        .background(AppTheme.canvas)
        .overlay(alignment: .top) { Rectangle().fill(AppTheme.hairline).frame(height: 0.5) }
        .disabled(session.phase != .running)
        .opacity(session.phase == .running ? 1 : 0.55)
        .accessibilityIdentifier("terminal-keys")
    }
}

private struct TerminalSurface: UIViewRepresentable {
    let canvas: TerminalCanvas
    let colorScheme: ColorScheme
    let fontSize: Int

    func makeUIView(context: Context) -> UIView {
        let host = UIView()
        host.backgroundColor = AppTheme.terminalPaper
        let view = canvas.view
        view.translatesAutoresizingMaskIntoConstraints = false
        host.addSubview(view)
        NSLayoutConstraint.activate([
            view.leadingAnchor.constraint(equalTo: host.leadingAnchor),
            view.trailingAnchor.constraint(equalTo: host.trailingAnchor),
            view.topAnchor.constraint(equalTo: host.topAnchor),
            view.bottomAnchor.constraint(equalTo: host.bottomAnchor)
        ])
        return host
    }

    func updateUIView(_ host: UIView, context: Context) {
        canvas.view.configureColors()
        canvas.view.updateFontSize(fontSize)
    }
}
