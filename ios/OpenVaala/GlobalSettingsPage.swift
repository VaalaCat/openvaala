import RuntimeClient
import RuntimeProtocol
import SwiftUI

// 设置目标锁定档案、握手身份和连接轮次。
struct SettingsServer: Hashable, Sendable {
    let profileID: ServerProfile.ID
    let serverID: String
    let connection: RuntimeConnection
    let connectedEpoch: UUID

    static func == (lhs: Self, rhs: Self) -> Bool {
        lhs.profileID == rhs.profileID && lhs.serverID == rhs.serverID &&
            lhs.connection === rhs.connection && lhs.connectedEpoch == rhs.connectedEpoch
    }

    func hash(into hasher: inout Hasher) {
        hasher.combine(profileID)
        hasher.combine(serverID)
        hasher.combine(ObjectIdentifier(connection))
        hasher.combine(connectedEpoch)
    }
}

struct GlobalSettingsPage: View {
    let library: ServerLibrary
    let conversation: ConversationRoute?
    let onSaved: (SettingsServer) -> Void
    @Environment(\.dismiss) private var dismiss
    @AppStorage("appearance.mode") private var appearanceMode = AppearanceMode.system
    @AppStorage("appearance.bodyFont") private var bodyFont = MarkdownFont.system
    @AppStorage("appearance.headingFont") private var headingFont = MarkdownFont.system
    @AppStorage("appearance.terminalFontSize") private var terminalFontSize = TerminalFontSize.standard
    @State private var profileID: ServerProfile.ID?
    @State private var server: SettingsServer?
    @State private var path: [SettingsDestination] = []

    @State private var reloadStatus: SettingsReloadStatus?
    @State private var reloadTask: Task<Void, Never>?

    private enum SettingsDestination: Hashable {
        case providers(SettingsServer)
        case agents(SettingsServer)
        case executors(SettingsServer)
        case extensions(SettingsServer)
    }

    init(library: ServerLibrary, workspaceProfileID: ServerProfile.ID?, conversation: ConversationRoute?, onSaved: @escaping (SettingsServer) -> Void) {
        self.library = library; self.conversation = conversation; self.onSaved = onSaved
        _profileID = State(initialValue: workspaceProfileID ?? library.profiles.first {
            library.status(for: $0.id) == .connected
        }?.id ?? library.selectedProfileID ?? library.profiles.first?.id)
    }

    private struct ServerSelection: Equatable {
        let profileID: ServerProfile.ID
        let serverID: String?
        let connection: RuntimeConnection?
        let status: ConnectionStatus?

        static func == (lhs: Self, rhs: Self) -> Bool {
            lhs.profileID == rhs.profileID && lhs.serverID == rhs.serverID &&
                lhs.connection === rhs.connection && lhs.status == rhs.status
        }
    }

    private var selection: ServerSelection? {
        guard let profileID, library.profiles.contains(where: { $0.id == profileID }) else { return nil }
        return .init(profileID: profileID, serverID: library.serverID(for: profileID),
            connection: library.connections[profileID], status: library.status(for: profileID))
    }

    var body: some View {
        NavigationStack(path: $path) {
            Form {
                Group {
                    settingsSection("本机偏好") {
                        Menu {
                            Picker("外观", selection: $appearanceMode) {
                                ForEach(AppearanceMode.allCases, id: \.self) { Text($0.title).tag($0) }
                            }
                        } label: { settingsValue("外观", appearanceMode.title) }
                            .accessibilityIdentifier("appearance-mode")
                        fontMenu("正文字体", selection: $bodyFont).accessibilityIdentifier("body-font")
                        fontMenu("标题字体", selection: $headingFont).accessibilityIdentifier("heading-font")
                        Stepper("终端字号：\(terminalFontSize) pt", value: $terminalFontSize, in: TerminalFontSize.range)
                            .accessibilityIdentifier("terminal-font-size")
                    }
                    settingsSection("服务器配置") {
                        if library.profiles.isEmpty {
                            Text("请先添加服务器档案").foregroundStyle(AppTheme.secondaryInk)
                        } else {
                            Picker("目标服务器", selection: $profileID) {
                                ForEach(library.profiles) { profile in
                                    VStack(alignment: .leading, spacing: 4) {
                                        Text(profile.displayName)
                                        Text(statusTitle(profile.id)).font(.caption).foregroundStyle(statusInk(profile.id))
                                    }.tag(Optional(profile.id))
                                }
                            }.accessibilityIdentifier("settings-server")
                            if let profileID {
                                Text(statusTitle(profileID)).font(.footnote).foregroundStyle(statusInk(profileID))
                            }
                            serverLinks
                        }
                    }
                }.listRowInsets(settingsRowInsets)
            }.environment(\.defaultMinListRowHeight, 44)
            .navigationDestination(for: SettingsDestination.self) { destination in
                switch destination {
                case .providers(let server): ProviderSettingsPage(server: server) { onSaved(server) }.id(server)
                case .agents(let server): AgentSettingsPage(server: server) { onSaved(server) }.id(server)
                case .executors(let server): ExecutorSettingsPage(server: server) { onSaved(server) }.id(server)
                case .extensions(let server): ExtensionSettingsPage(server: server, conversationID: Self.conversationID(conversation, on: server)).id(server)
                }
            }
            .navigationTitle("设置").navigationBarTitleDisplayMode(.inline)
            .toolbar { ToolbarItem(placement: .confirmationAction) { Button("完成") { dismiss() } } }
        }
        .onChange(of: selection) { _, _ in
            path.removeAll(); reloadTask?.cancel(); reloadStatus = nil
        }
        .onDisappear { reloadTask?.cancel() }
        .task(id: selection) {
            // 1. 同步选择及握手轮次；任一身份变化即放弃先前目标。
            guard let selection else {
                server = nil
                profileID = library.profiles.first?.id
                return
            }
            server = nil
            guard selection.status == .connected, let serverID = selection.serverID,
                  let connection = selection.connection, let epoch = await connection.connectedEpoch,
                  !Task.isCancelled, self.selection == selection else { return }
            server = .init(profileID: selection.profileID, serverID: serverID, connection: connection, connectedEpoch: epoch)
        }
    }

    @ViewBuilder private var serverLinks: some View {
        if let server, let selection, selection.status == .connected,
           selection.profileID == server.profileID, selection.serverID == server.serverID,
           selection.connection === server.connection {
            NavigationLink(value: SettingsDestination.providers(server)) {
                Label("模型与提供方", systemImage: "square.stack.3d.up")
            }.id(server)
            NavigationLink(value: SettingsDestination.agents(server)) {
                Label("Agent", systemImage: "person.2")
            }.id(server)
            NavigationLink(value: SettingsDestination.executors(server)) { Label("执行环境", systemImage: "desktopcomputer") }
            NavigationLink(value: SettingsDestination.extensions(server)) { Label("Hooks 与 Skills", systemImage: "puzzlepiece.extension") }
            Button { reload(server) } label: { Label("重载配置", systemImage: "arrow.clockwise") }
                .disabled(reloadStatus == .loading || reloadStatus == .denied)
            if let reloadStatus { reloadStatus.notice.label }
        } else {
            Label("执行环境", systemImage: "desktopcomputer").foregroundStyle(AppTheme.secondaryInk)
            Label("模型与提供方", systemImage: "square.stack.3d.up").foregroundStyle(AppTheme.secondaryInk)
            Label("Agent", systemImage: "person.2").foregroundStyle(AppTheme.secondaryInk)
            Label("Hooks 与 Skills", systemImage: "puzzlepiece.extension").foregroundStyle(AppTheme.secondaryInk)
            Label("重载配置", systemImage: "arrow.clockwise").foregroundStyle(AppTheme.secondaryInk)
        }
    }

    static func conversationID(_ route: ConversationRoute?, on server: SettingsServer) -> ConversationID? {
        guard let route, route.profileID == server.profileID, route.serverID == server.serverID, !route.conversationID.isEmpty else { return nil }
        return route.conversationID
    }

    private func reload(_ server: SettingsServer) {
        guard reloadStatus != .loading && reloadStatus != .denied else { return }
        reloadStatus = .loading
        reloadTask = Task {
            do {
                let result = try await server.connection.call(RuntimeMethods.configReload, .init(), connectedEpoch: server.connectedEpoch)
                try Task.checkCancellation()
                onSaved(server)
                reloadStatus = .result(.receipt(result))
            } catch where !Task.isCancelled {
                reloadStatus = settingsPermissionDenied(error) ? .denied : .result(.failure(error))
            } catch {}
        }
    }

    private func statusInk(_ profileID: ServerProfile.ID) -> Color {
        switch library.status(for: profileID) {
        case .connected?: AppTheme.successText
        case .reconnecting?: AppTheme.warningText
        case .unauthorized?, .untrustedTarget?, .incompatible?: AppTheme.dangerText
        default: AppTheme.secondaryInk
        }
    }

    private func statusTitle(_ profileID: ServerProfile.ID) -> String {
        switch library.status(for: profileID) {
        case .connected?: "已连接"
        case .connecting?: "正在连接"
        case .reconnecting?: "正在重新连接"
        case .unauthorized?: "凭据错误，请在服务器档案中更新"
        case .untrustedTarget?: "服务器身份不可信，请检查服务器档案"
        case .incompatible?: "协议版本不兼容，请检查服务器版本"
        case .disconnected?: "服务器未连接"
        case nil:
            switch library.listStatus(for: profileID) {
            case .inactive: "档案未激活，请在服务器档案中选择"
            case .credentialsUnavailable: "凭据不可用，请检查服务器档案"
            default: "服务器未连接"
            }
        }
    }

    private func fontMenu(_ title: String, selection: Binding<MarkdownFont>) -> some View {
        Menu {
            Picker(title, selection: selection) {
                ForEach(MarkdownFont.allCases, id: \.self) { Text($0.title).tag($0) }
            }
        } label: {
            settingsValue(title, selection.wrappedValue.title)
                .contentShape(Rectangle())
        }.accessibilityLabel(title).accessibilityValue(selection.wrappedValue.title)
    }
}

// 配置错误只展示固定类别；不透传可能包含凭据的错误原文。
func settingsErrorText(_ error: any Error) -> String {
    if settingsPermissionDenied(error) { return "当前凭据无权管理此服务器" }
    switch error as? RuntimeConnectionError {
    case .notConnected: return "服务器连接已变化，请重新打开配置"
    case .unconfirmed: return "结果未确认，请刷新核对"
    case .rpc(_, let code, _, _): return "服务器拒绝了请求（错误码 \(code)）"
    default: return "无法完成操作，请重试"
    }
}

func settingsPermissionDenied(_ error: any Error) -> Bool {
    guard case .rpc(_, let code, let message, let dataCode) = error as? RuntimeConnectionError else { return false }
    return code == 403 || dataCode == "permission_denied" || message == "permission denied"
}

func settingsReceipt(_ result: SetDefinitionsResult) -> String {
    let pending = result.pendingConversationIDs?.count ?? 0
    return pending == 0 ? "已应用" : "已保存，\(pending) 个对话空闲后应用"
}

struct SettingsStringList: View {
    let title: String
    @Binding var values: [String]?

    init(_ title: String, values: Binding<[String]?>) {
        self.title = title; _values = values
    }

    var body: some View {
        DisclosureGroup {
            ForEach(Array((values ?? []).indices), id: \.self) { index in
                HStack {
                    TextField("第 \(index + 1) 项", text: Binding(get: {
                        values?[safe: index] ?? ""
                    }, set: { if values?.indices.contains(index) == true { values?[index] = $0 } }))
                    Button("移除第 \(index + 1) 项", systemImage: "minus.circle", role: .destructive) {
                        values?.remove(at: index)
                    }.labelStyle(.iconOnly).buttonStyle(.borderless).frame(minWidth: 44, minHeight: 44)
                }
            }
            Button("添加一项") { values = (values ?? []) + [""] }
            if values != nil { Button("恢复继承") { values = nil } }
            if values == nil { Button("设为空列表") { values = [] } }
        } label: {
            settingsValue(title, values.map { "\($0.count) 项" } ?? "继承")
        }
    }
}

private extension Array {
    subscript(safe index: Int) -> Element? { indices.contains(index) ? self[index] : nil }
}


enum SettingsReloadStatus: Equatable {
    case loading, denied, result(SettingsNotice)

    var notice: SettingsNotice {
        switch self {
        case .loading: .init("正在重载配置")
        case .denied: .init("当前凭据无权管理此服务器", ink: AppTheme.dangerText)
        case .result(let notice): notice
        }
    }
}

// 按固定键序比较表单内容，不保存草稿。
func settingsDraftEncoding(_ draft: some Encodable) -> Data? {
    // 1. 按固定顺序编码字典字段。
    let encoder = JSONEncoder()
    encoder.outputFormatting = .sortedKeys
    return try? encoder.encode(draft)
}

let settingsRowInsets = EdgeInsets(top: 10, leading: 16, bottom: 10, trailing: 16)

func settingsSection<Content: View>(_ title: String, @ViewBuilder content: () -> Content) -> some View {
    Section {
        content().listRowInsets(settingsRowInsets)
    } header: {
        Text(title).foregroundStyle(AppTheme.secondaryInk)
    }
}

func settingsValue(_ title: String, _ value: String) -> some View {
    LabeledContent(title) { Text(value).foregroundStyle(AppTheme.secondaryInk) }
        .contentShape(Rectangle())
}

struct SettingsNotice: Equatable {
    let message: String
    var ink: Color = AppTheme.secondaryInk
    var isReceipt = false

    init(_ message: String, ink: Color = AppTheme.secondaryInk, isReceipt: Bool = false) {
        self.message = message; self.ink = ink; self.isReceipt = isReceipt
    }

    static func receipt(_ result: SetDefinitionsResult) -> Self {
        .init(settingsReceipt(result), ink: (result.pendingConversationIDs?.isEmpty == false) ? AppTheme.warningText : AppTheme.successText, isReceipt: true)
    }

    static func failure(_ error: any Error) -> Self {
        if case .unconfirmed = error as? RuntimeConnectionError {
            return .init(settingsErrorText(error), ink: AppTheme.warningText)
        }
        return .init(settingsErrorText(error), ink: AppTheme.dangerText)
    }

    var label: some View { Text(message).font(.footnote).foregroundStyle(ink) }
}
