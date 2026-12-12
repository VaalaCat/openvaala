import SwiftUI

// 应用外框与控件共用系统动态灰阶；主操作使用纯黑白反色。
enum AppTheme {
    static let sheet = Color(uiColor: .systemGroupedBackground)
    static let terminalInk = UIColor.label
    static let terminalPaper = UIColor.systemBackground
    static let canvas = Color(uiColor: terminalPaper)
    static let selection = Color(uiColor: .secondarySystemFill)
    static let quietFill = Color(uiColor: .tertiarySystemFill)
    static let disabledInk = Color(uiColor: .tertiaryLabel)
    static let hairline = Color(uiColor: .separator).opacity(0.5)
    static let actionFill = Color(uiColor: UIColor { $0.userInterfaceStyle == .dark ? .white : .black })
    static let actionInk = Color(uiColor: UIColor { $0.userInterfaceStyle == .dark ? .black : .white })
    static let secondaryInk = adaptiveInk(light: 0x59595E, dark: 0xA1A1A6)
    static let successText = adaptiveInk(light: 0x147539, dark: 0x4ADE80)
    static let dangerText = adaptiveInk(light: 0xC62828, dark: 0xFF6B6B)
    static let warningText = adaptiveInk(light: 0xA64B09, dark: 0xFFB340)

    private static func adaptiveInk(light: UInt32, dark: UInt32) -> Color {
        Color(uiColor: UIColor { traits in
            let rgb = traits.userInterfaceStyle == .dark ? dark : light
            return UIColor(red: CGFloat((rgb >> 16) & 255) / 255, green: CGFloat((rgb >> 8) & 255) / 255,
                blue: CGFloat(rgb & 255) / 255, alpha: 1)
        })
    }

    static let contentInset: CGFloat = 16
}

enum AppearanceMode: String, CaseIterable {
    case system, light, dark

    var title: String {
        switch self {
        case .system: "跟随系统"
        case .light: "浅色"
        case .dark: "深色"
        }
    }

    var colorScheme: ColorScheme? {
        switch self {
        case .system: nil
        case .light: .light
        case .dark: .dark
        }
    }
}

enum TerminalFontSize {
    static let standard = 13
    static let range = 10...24
}

func drawerButton(action: @escaping () -> Void) -> some View {
    Button("打开对话列表", systemImage: "line.3.horizontal", action: action)
        .labelStyle(.iconOnly).accessibilityIdentifier("conversation-drawer")
}

func newConversationButton(action: @escaping () -> Void) -> some View {
    Button("新建对话", systemImage: "square.and.pencil", action: action)
        .labelStyle(.iconOnly).accessibilityIdentifier("new-conversation-toolbar")
}

func directoryName(_ path: String) -> String {
    path.split(whereSeparator: { $0 == "/" || $0 == "\\" }).last.map(String.init) ?? path
}
