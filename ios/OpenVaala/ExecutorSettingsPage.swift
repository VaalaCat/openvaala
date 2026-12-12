import RuntimeClient
import RuntimeProtocol
import SwiftUI

struct ExecutorSettingsPage: View {
    let server: SettingsServer
    var onSaved: () -> Void
    @State private var runtime: ListExecutorsResult?
    @State private var configs: [String: ExecutorConfig] = [:]
    @State private var editor: Editor?
    @State private var deleting: String?
    @State private var notice: SettingsNotice?
    @State private var denied = false
    @State private var busy = false
    @State private var revision = 0
    @State private var deletion: Task<Void, Never>?

    private struct Editor: Identifiable {
        let id = UUID()
        let config: ExecutorConfig?
    }

    var body: some View {
        List {
            Group {
                if let notice { notice.label }
                if let runtime {
                    let running = runtime.executors ?? []
                    let ids = Set(running.map(\.id)).union(configs.keys).sorted()
                    if ids.isEmpty { Text("没有执行环境").foregroundStyle(AppTheme.secondaryInk) }
                    ForEach(ids, id: \.self) { id in
                        let details = running.first { $0.id == id }
                        let config = configs[id]
                        let canEdit = Self.canEdit(config, runtimeKind: details?.kind) && !denied
                        let row = VStack(alignment: .leading, spacing: 4) {
                            Text(id).foregroundStyle(.primary)
                            HStack(spacing: 10) {
                                Text((config?.kind ?? details?.kind)?.rawValue ?? "未知")
                                if details == nil { Text("未运行") }
                                if runtime.defaultExecutorID == id { Text("默认") }
                                if !canEdit { Text("只读") }
                            }.font(.footnote).foregroundStyle(AppTheme.secondaryInk)
                            if let description = config?.description ?? details?.description { Text(description).font(.footnote).foregroundStyle(AppTheme.secondaryInk) }
                        }
                        if canEdit {
                            Button { editor = Editor(config: config) } label: { row }.disabled(busy)
                                .swipeActions(allowsFullSwipe: false) {
                                    Button("删除", role: .destructive) { deleting = id }.disabled(busy)
                                }
                        } else { row }
                    }
                    Button("添加执行环境", systemImage: "plus") { editor = Editor(config: nil) }.disabled(busy || denied)
                } else if busy || notice == nil {
                    ProgressView("正在读取执行环境")
                } else if !denied {
                    Button("重试读取") { revision += 1 }
                }
            }.listRowInsets(settingsRowInsets)
        }.environment(\.defaultMinListRowHeight, 44)
        .navigationTitle("执行环境").navigationBarTitleDisplayMode(.inline)
        .task(id: revision) { await load() }
        .refreshable { await load() }
        .onDisappear { deletion?.cancel() }
        .sheet(item: $editor) { editor in
            ExecutorEditorPage(server: server, original: editor.config,
                existingIDs: Set(configs.keys).union((runtime?.executors ?? []).map(\.id))) { receipt in
                onSaved(); notice = .receipt(receipt); revision += 1
            } onDenied: {
                denied = true; notice = .init("当前凭据无权管理此服务器", ink: AppTheme.dangerText)
            }.presentationBackground(AppTheme.sheet)
        }
        .alert("删除执行环境？", isPresented: Binding(get: { deleting != nil }, set: { if !$0 { deleting = nil } })) {
            Button("取消", role: .cancel) {}
            Button("确认删除", role: .destructive) {
                guard let id = deleting, !busy && !denied else { return }
                busy = true
                deletion = Task {
                    defer { busy = false }
                    do {
                        let result = try await server.connection.call(RuntimeMethods.executorDelete, .init(executorID: id), connectedEpoch: server.connectedEpoch)
                        try Task.checkCancellation()
                        onSaved(); notice = .receipt(result); revision += 1
                    } catch where !Task.isCancelled { report(error) } catch {}
                }
            }
        } message: { Text("此操作会移除服务器上的配置。") }
    }

    static func canEdit(_ config: ExecutorConfig?, runtimeKind: ExecutorKind?) -> Bool {
        guard let config, !["local", "openvaala", "memory"].contains(config.id), runtimeKind != .client else { return false }
        if case .unknownValue = runtimeKind { return false }
        return [.local, .virtual, .ssh].contains(config.kind)
    }

    private func load() async {
        guard !busy else { return }
        busy = true
        defer { busy = false }
        do {
            async let running = server.connection.call(RuntimeMethods.executorList, .init(), connectedEpoch: server.connectedEpoch)
            async let configured = server.connection.call(RuntimeMethods.executorConfigList, .init(), connectedEpoch: server.connectedEpoch)
            let (list, files) = try await (running, configured)
            try Task.checkCancellation()
            runtime = list
            configs = Dictionary(uniqueKeysWithValues: (files.executors ?? []).map { ($0.id, $0) })
            denied = false
            if notice?.isReceipt != true { notice = nil }
        } catch where !Task.isCancelled {
            let saved = notice?.isReceipt == true
            runtime = nil; configs = [:]
            report(error)
            if saved && !denied { notice = .init("已保存，刷新失败", ink: AppTheme.warningText) }
        } catch {}
    }

    private func report(_ error: any Error) {
        denied = settingsPermissionDenied(error)
        notice = .failure(error)
    }
}

struct ExecutorSettingsDraft: Equatable {
    var id = ""
    var kind = ExecutorKind.local
    var description = ""
    var directory = ""
    var address = ""
    var identityFile = ""

    init(_ original: ExecutorConfig?) {
        guard let original else { return }
        id = original.id; kind = original.kind; description = original.description ?? ""
        directory = original.workspaceDirectory ?? ""
        address = original.ssh?.address ?? ""; identityFile = original.ssh?.identityFile ?? ""
    }

    mutating func pickHost(_ host: SSHConfigHost) {
        address = host.address; identityFile = host.identityFile ?? ""
    }

    var sshTest: TestSSHExecutorParams? {
        let validAddress = address.range(of: #"^([^\s@:/]+@)?(\[[0-9a-fA-F:]+\]|[^\s@:/]+)(:[0-9]+)?$"#, options: .regularExpression) != nil
        guard kind == .ssh, validAddress, directory.hasPrefix("/"),
              !identityFile.contains("\n"), !identityFile.contains("PRIVATE KEY") else { return nil }
        return .init(ssh: .init(address: address, identityFile: identityFile.isEmpty ? nil : identityFile), workspaceDirectory: directory)
    }

    func configuration(editing: Bool, existingIDs: Set<String>) -> ExecutorConfig? {
        guard id.range(of: #"^[A-Za-z0-9._-]+$"#, options: .regularExpression) != nil,
              ![".", "..", "local", "openvaala", "memory"].contains(id), editing || !existingIDs.contains(id),
              !description.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else { return nil }
        switch kind {
        case .ssh: guard sshTest != nil else { return nil }
        case .local: guard !directory.isEmpty else { return nil }
        case .virtual: break
        default: return nil
        }
        return .init(id: id, kind: kind, description: description, workspaceDirectory: directory.isEmpty ? nil : directory, ssh: sshTest?.ssh)
    }
}

private struct ExecutorEditorPage: View {
    let server: SettingsServer
    let original: ExecutorConfig?
    let existingIDs: Set<String>
    let onSaved: (SetDefinitionsResult) -> Void
    let onDenied: () -> Void
    @Environment(\.dismiss) private var dismiss
    @State private var draft: ExecutorSettingsDraft
    @State private var hosts: [SSHConfigHost]?
    @State private var busy = false
    @State private var denied = false
    @State private var discard = false
    @State private var notice: SettingsNotice?
    @State private var sshResult: SSHResult?
    @State private var testRequest: UUID?
    @State private var action: Task<Void, Never>?
    @State private var test: Task<Void, Never>?

    private enum SSHResult { case testing, success(String), failure(String) }

    init(server: SettingsServer, original: ExecutorConfig?, existingIDs: Set<String>,
         onSaved: @escaping (SetDefinitionsResult) -> Void, onDenied: @escaping () -> Void) {
        self.server = server; self.original = original; self.existingIDs = existingIDs
        self.onSaved = onSaved; self.onDenied = onDenied
        _draft = State(initialValue: ExecutorSettingsDraft(original))
    }

    private var config: ExecutorConfig? { draft.configuration(editing: original != nil, existingIDs: existingIDs) }
    private var dirty: Bool { draft != ExecutorSettingsDraft(original) }

    var body: some View {
        NavigationStack {
            Form {
                Group {
                    if let notice { notice.label }
                    settingsSection("定义") {
                        if original == nil { field("执行环境 ID", $draft.id) }
                        else { LabeledContent("执行环境 ID") { Text(draft.id).foregroundStyle(.primary) } }
                        Picker("类型", selection: Binding(get: { draft.kind.rawValue }, set: { draft.kind = ExecutorKind(rawValue: $0) })) {
                            Text("本机").tag("local"); Text("虚拟").tag("virtual"); Text("SSH").tag("ssh")
                        }
                        TextField("说明", text: $draft.description)
                        field(draft.kind == .virtual ? "工作目录（默认 /workspace）" : "工作目录", $draft.directory)
                            .accessibilityIdentifier("executor-directory")
                    }
                    if draft.kind == .ssh {
                        settingsSection("SSH 连接") {
                            if let hosts {
                                if hosts.isEmpty { Text("服务器没有可选的 SSH 主机").foregroundStyle(AppTheme.secondaryInk) }
                                else {
                                    Menu("选择服务器上的 SSH 主机") {
                                        ForEach(hosts, id: \.alias) { host in Button(host.alias) { draft.pickHost(host) } }
                                    }
                                }
                            } else { Button("读取服务器上的 SSH 主机", action: loadHosts) }
                            field("[用户@]主机[:端口]", $draft.address).accessibilityIdentifier("ssh-address")
                            field("服务器私钥文件路径（可选）", $draft.identityFile).accessibilityIdentifier("ssh-identity-path")
                            Button("测试连接", action: testConnection).disabled(draft.sshTest == nil || testRequest != nil)
                            switch sshResult {
                            case .testing: ProgressView("正在测试连接")
                            case .success(let directory):
                                Label("连接成功", systemImage: "checkmark.circle").foregroundStyle(AppTheme.successText)
                                LabeledContent("解析后的目录") { Text(directory).foregroundStyle(.primary).textSelection(.enabled) }
                            case .failure(let message): Label(message, systemImage: "exclamationmark.circle").foregroundStyle(AppTheme.dangerText)
                            case nil: EmptyView()
                            }
                        }
                    }
                }.listRowInsets(settingsRowInsets)
            }.environment(\.defaultMinListRowHeight, 44).disabled(busy || denied)
            .navigationTitle(original == nil ? "添加执行环境" : "编辑执行环境").navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button("取消") { if dirty { discard = true } else { dismiss() } }.disabled(busy) }
                ToolbarItem(placement: .confirmationAction) { Button("保存", action: save).disabled(config == nil || busy || denied) }
            }
            .interactiveDismissDisabled(dirty || busy)
            .onChange(of: draft) { before, after in
                if before.kind != after.kind || before.address != after.address || before.identityFile != after.identityFile || before.directory != after.directory {
                    testRequest = nil; test?.cancel(); sshResult = nil
                }
            }
            .onDisappear { test?.cancel(); action?.cancel() }
            .alert("放弃未保存的修改？", isPresented: $discard) {
                Button("继续编辑", role: .cancel) {}
                Button("放弃修改", role: .destructive) { dismiss() }
            }
        }
    }

    private func field(_ title: String, _ value: Binding<String>) -> some View {
        TextField(title, text: value).textInputAutocapitalization(.never).autocorrectionDisabled()
    }

    private func loadHosts() {
        guard !busy else { return }
        busy = true
        action = Task {
            defer { busy = false }
            do {
                let result = try await server.connection.call(RuntimeMethods.executorSshConfigHosts, .init(), connectedEpoch: server.connectedEpoch)
                try Task.checkCancellation()
                hosts = result.hosts ?? []; notice = nil
            } catch where !Task.isCancelled { report(error) } catch {}
        }
    }

    private func testConnection() {
        guard let params = draft.sshTest, testRequest == nil else { return }
        let request = UUID()
        testRequest = request; sshResult = .testing
        test = Task {
            defer { if testRequest == request { testRequest = nil } }
            do {
                let result = try await server.connection.call(RuntimeMethods.executorTest, params, connectedEpoch: server.connectedEpoch)
                guard testRequest == request, !Task.isCancelled else { return }
                sshResult = .success(result.resolvedDirectory)
            } catch {
                guard testRequest == request, !Task.isCancelled else { return }
                if settingsPermissionDenied(error) { report(error) }
                sshResult = .failure(Self.testError(error))
            }
        }
    }

    private static func testError(_ error: any Error) -> String {
        guard case .rpc(_, _, let message, _) = error as? RuntimeConnectionError else { return settingsErrorText(error) }
        let category = message.lowercased()
        if category.contains("deadline") || category.contains("timeout") { return "SSH 连接超时" }
        if category.contains("unable to authenticate") || category.contains("handshake") || category.contains("private key") { return "SSH 认证失败，请检查身份文件路径" }
        if category.contains("directory") || category.contains("no such file") { return "无法访问远端工作目录" }
        return settingsPermissionDenied(error) ? settingsErrorText(error) : "SSH 连接失败，请检查主机和端口"
    }

    private func save() {
        guard let config, !busy && !denied else { return }
        busy = true
        action = Task {
            defer { busy = false }
            do {
                let result = try await server.connection.call(RuntimeMethods.executorSet, .init(executor: config), connectedEpoch: server.connectedEpoch)
                try Task.checkCancellation()
                onSaved(result); dismiss()
            } catch where !Task.isCancelled { report(error) } catch {}
        }
    }

    private func report(_ error: any Error) {
        notice = .failure(error)
        if settingsPermissionDenied(error) { denied = true; onDenied() }
    }
}
