import RuntimeProtocol
import SwiftUI

// 提供方草稿只在编辑器中保留；旧密钥不作为输入框内容。
struct ProviderSettingsDraft {
    var provider: ProviderConfig
    var newKey = ""
    var headerReplacements: [String: String] = [:]
    private let originalOrigins: Set<String>

    init(_ provider: ProviderConfig) {
        self.provider = provider
        originalOrigins = Self.origins(provider)
    }

    var requestProvider: ProviderConfig {
        var result = provider
        if !newKey.isEmpty { result.apiKey = newKey }
        for (name, value) in headerReplacements where !value.isEmpty { result.headers?[name] = value }
        return result
    }

    static func origin(_ address: String) -> String? {
        guard let url = URLComponents(string: address), let scheme = url.scheme?.lowercased(),
              ["https", "http"].contains(scheme), let host = url.host?.lowercased(), !host.isEmpty else { return nil }
        let port = url.port ?? (scheme == "https" ? 443 : 80)
        return "\(scheme)://\(host):\(port)"
    }

    private static func origins(_ provider: ProviderConfig) -> Set<String> {
        let addresses = [provider.baseURL] + Array((provider.endpoints ?? [:]).values)
        return Set(addresses.compactMap(origin))
    }

    var credentialDestination: String? {
        guard (newKey.isEmpty && !provider.apiKey.isEmpty) || (provider.headers ?? [:]).contains(where: {
            !$0.value.isEmpty && headerReplacements[$0.key, default: ""].isEmpty
        }) else { return nil }
        let destinations = Self.origins(provider).subtracting(originalOrigins).sorted()
        return destinations.isEmpty ? nil : destinations.joined(separator: "\n")
    }

    mutating func merge(_ candidates: [String: ProviderModelConfig?], selected: Set<String>) {
        for (id, configuration) in candidates where selected.contains(id) && provider.models?.keys.contains(id) != true {
            if provider.models == nil { provider.models = [:] }
            provider.models?.updateValue(configuration, forKey: id)
        }
    }
}

struct ProviderSettingsPage: View {
    let server: SettingsServer
    var onSaved: () -> Void
    @State private var providers: ListProvidersResult?
    @State private var editor: Editor?
    @State private var defaultModel: String?
    @State private var deleting: String?
    @State private var notice: SettingsNotice?
    @State private var denied = false
    @State private var busy = false
    @State private var reload = 0
    @State private var operation: Task<Void, Never>?

    private struct Editor: Identifiable {
        let id = UUID()
        let provider: ProviderConfig?
    }

    var body: some View {
        List {
            Group {
                if let notice { notice.label }
                if let providers {
                    settingsSection("默认模型") {
                        Button { defaultModel = providers.defaultModel } label: {
                            settingsValue("默认模型", providers.defaultModel.isEmpty ? "未设置" : providers.defaultModel)
                        }.disabled(modelIDs.isEmpty || denied || busy).accessibilityIdentifier("provider-default-model")
                    }
                    settingsSection("提供方") {
                        let entries = (providers.providers ?? []).sorted { $0.id < $1.id }
                        if entries.isEmpty { Text("尚未配置提供方").foregroundStyle(AppTheme.secondaryInk) }
                        ForEach(entries, id: \.id) { provider in
                            Button { editor = Editor(provider: provider) } label: {
                                VStack(alignment: .leading, spacing: 4) {
                                    Text(provider.id).foregroundStyle(.primary)
                                    HStack(spacing: 10) {
                                        Text(provider.protocol ?? "openai_responses")
                                        Text("\(provider.models?.count ?? 0) 个模型")
                                        if providers.defaultModel.hasPrefix(provider.id + "/") { Text("含默认模型") }
                                    }.font(.footnote).foregroundStyle(AppTheme.secondaryInk)
                                }
                            }.disabled(denied || busy)
                             .swipeActions(allowsFullSwipe: false) {
                                if !denied && !busy { Button("删除", role: .destructive) { deleting = provider.id } }
                            }
                        }
                        Button("添加提供方", systemImage: "plus") { editor = Editor(provider: nil) }.disabled(denied || busy)
                    }
                } else if busy || notice == nil {
                    ProgressView("正在读取提供方")
                } else if !denied {
                    Button("重试读取") { reload += 1 }
                }
            }.listRowInsets(settingsRowInsets)
        }.environment(\.defaultMinListRowHeight, 44)
        .navigationTitle("模型与提供方").navigationBarTitleDisplayMode(.inline)
        .task(id: reload) { await load() }
        .refreshable { await load() }
        .onDisappear { operation?.cancel() }
        .sheet(item: $editor) { editor in
            ProviderEditorPage(server: server, existing: editor.provider, usedIDs: Set((providers?.providers ?? []).map(\.id)),
                defaultModel: providers?.defaultModel ?? "", modelIDs: modelIDs, defaults: providers?.defaults) { result in
                onSaved(); notice = .receipt(result)
                reload += 1
            } onDenied: {
                denied = true
            }.presentationBackground(AppTheme.sheet)
        }
        .sheet(isPresented: Binding(get: { defaultModel != nil }, set: { if !$0 { defaultModel = nil } })) {
            NavigationStack {
                List {
                    Group {
                        ForEach(modelIDs, id: \.self) { id in
                            Button { defaultModel = id } label: {
                                HStack { Text(id); Spacer(); if defaultModel == id { Text("已选").font(.footnote).foregroundStyle(AppTheme.secondaryInk) } }
                            }.accessibilityAddTraits(defaultModel == id ? .isSelected : [])
                        }
                        if let notice { notice.label }
                    }.listRowInsets(settingsRowInsets)
                }.environment(\.defaultMinListRowHeight, 44).navigationTitle("默认模型").navigationBarTitleDisplayMode(.inline)
                .toolbar {
                    ToolbarItem(placement: .cancellationAction) { Button("取消") { defaultModel = nil }.disabled(busy) }
                    ToolbarItem(placement: .confirmationAction) {
                        Button("保存") {
                            guard let model = defaultModel else { return }
                            operation = Task {
                                await write {
                                    try await server.connection.call(RuntimeMethods.configSetDefaultModel, .init(model: model), connectedEpoch: server.connectedEpoch)
                                } afterReceipt: { defaultModel = nil }
                            }
                        }.disabled(busy || denied || defaultModel == providers?.defaultModel)
                    }
                }.interactiveDismissDisabled(busy)
            }.presentationBackground(AppTheme.sheet)
        }
        .alert("删除提供方？", isPresented: Binding(get: { deleting != nil }, set: { if !$0 { deleting = nil } })) {
            Button("取消", role: .cancel) {}
            Button("确认删除", role: .destructive) {
                guard let id = deleting else { return }
                operation = Task {
                    await write { try await server.connection.call(RuntimeMethods.providerDelete, .init(providerID: id), connectedEpoch: server.connectedEpoch) }
                }
            }
        } message: { Text("此提供方的模型将一并移除。") }
    }

    private var modelIDs: [String] {
        (providers?.providers ?? []).flatMap { provider in
            (provider.models?.keys.sorted() ?? []).map { "\(provider.id)/\($0)" }
        }.sorted()
    }

    private func load() async {
        guard !busy else { return }
        busy = true
        defer { busy = false }
        do {
            let loaded = try await server.connection.call(RuntimeMethods.providerList, .init(), connectedEpoch: server.connectedEpoch)
            try Task.checkCancellation()
            providers = loaded
            denied = false
            if notice?.isReceipt != true { notice = nil }
        } catch where !Task.isCancelled {
            denied = settingsPermissionDenied(error)
            providers = nil
            notice = !denied && notice?.isReceipt == true ? .init("已保存，刷新失败", ink: AppTheme.warningText) : .failure(error)
        } catch {}
    }

    private func write(_ send: () async throws -> SetDefinitionsResult, afterReceipt: () -> Void = {}) async {
        guard !busy && !denied else { return }
        busy = true
        do {
            let result = try await send()
            try Task.checkCancellation()
            onSaved(); notice = .receipt(result)
            afterReceipt()
            busy = false
            await load()
        } catch {
            busy = false
            if !Task.isCancelled {
                denied = settingsPermissionDenied(error)
                notice = .failure(error)
            }
        }
    }
}

private struct ProviderEditorPage: View {
    let server: SettingsServer
    let existing: ProviderConfig?
    let usedIDs: Set<String>
    let defaultModel: String
    let modelIDs: [String]
    let defaults: ModelDefaults?
    let onSaved: (SetDefinitionsResult) -> Void
    let onDenied: () -> Void
    @Environment(\.dismiss) private var dismiss
    @State private var draft: ProviderSettingsDraft
    @State private var busy = false
    @State private var denied = false
    @State private var dirty = false
    @State private var discard = false
    @State private var catalog: [CatalogProvider]?
    @State private var catalogID: String?
    @State private var candidates: [String: ProviderModelConfig?] = [:]
    @State private var selected: Set<String> = []
    @State private var newModelID = ""
    @State private var newHeader = ""
    @State private var newEndpoint = ""
    @State private var replacementDefault = ""
    @State private var notice: SettingsNotice?
    @State private var confirmation: CredentialsAction?
    @State private var operation: Task<Void, Never>?

    private enum CredentialsAction { case fetch, save }

    init(server: SettingsServer, existing: ProviderConfig?, usedIDs: Set<String>, defaultModel: String, modelIDs: [String],
         defaults: ModelDefaults?, onSaved: @escaping (SetDefinitionsResult) -> Void, onDenied: @escaping () -> Void) {
        self.server = server; self.existing = existing; self.usedIDs = usedIDs
        self.defaultModel = defaultModel; self.modelIDs = modelIDs; self.defaults = defaults
        self.onSaved = onSaved; self.onDenied = onDenied
        _draft = State(initialValue: .init(existing ?? .init(id: "", protocol: "openai_chat", baseURL: "", apiKey: "")))
    }

    var body: some View {
        NavigationStack {
            Form {
                Group {
                    if let notice { Section { notice.label } }
                    identity
                    models
                    advanced
                }.listRowInsets(settingsRowInsets)
            }.environment(\.defaultMinListRowHeight, 44)
            .disabled(busy || denied)
            .navigationTitle(existing == nil ? "添加提供方" : "编辑提供方").navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button("取消") { if dirty { discard = true } else { dismiss() } }.disabled(busy) }
                ToolbarItem(placement: .confirmationAction) { Button("保存") { request(.save) }.disabled(!canSave || busy || denied) }
            }
            .interactiveDismissDisabled(dirty || busy)
            .onDisappear { operation?.cancel() }
            .onChange(of: settingsDraftEncoding(draft.requestProvider)) { _, _ in dirty = true }
            .alert("放弃未保存的修改？", isPresented: $discard) {
                Button("继续编辑", role: .cancel) {}
                Button("放弃修改", role: .destructive) { dismiss() }
            }
            .alert("向新上游使用旧凭据？", isPresented: Binding(get: { confirmation != nil }, set: { if !$0 { confirmation = nil } })) {
                Button("取消", role: .cancel) {}
                Button("确认") { if let confirmation { perform(confirmation) } }
            } message: { Text(draft.credentialDestination ?? "") }
        }
    }

    private var identity: some View {
        settingsSection("连接") {
            if existing == nil {
                if let catalog {
                    Menu {
                        Picker("提供方目录", selection: $catalogID) {
                            Text("自定义").tag(nil as String?)
                            ForEach(catalog, id: \.id) { Text($0.name).tag(Optional($0.id)) }
                        }
                    } label: {
                        settingsValue("提供方目录", catalog.first { $0.id == catalogID }?.name ?? "自定义")
                    }.accessibilityIdentifier("provider-catalog").onChange(of: catalogID) { _, id in
                        guard let option = catalog.first(where: { $0.id == id }) else { candidates = [:]; selected = []; return }
                        draft.provider.id = option.id; draft.provider.protocol = option.protocol; draft.provider.baseURL = option.baseURL
                        loadCandidates(catalogID: option.id)
                    }
                } else {
                    Button("打开提供方目录") {
                        guard !busy else { return }
                        busy = true
                        operation = Task {
                            defer { busy = false }
                            do {
                                let result = try await server.connection.call(RuntimeMethods.catalogProvidersList, .init(), connectedEpoch: server.connectedEpoch)
                                try Task.checkCancellation()
                                catalog = result.providers ?? []
                                notice = catalog?.isEmpty == true ? .init("目录没有提供方") : nil
                            } catch where !Task.isCancelled { report(error) } catch {}
                        }
                    }
                }
                TextField("提供方 ID", text: $draft.provider.id).textInputAutocapitalization(.never).autocorrectionDisabled()
            } else {
                LabeledContent("提供方 ID") { Text(draft.provider.id).foregroundStyle(.primary) }
            }
            TextField("协议", text: Binding(get: { draft.provider.protocol ?? "openai_responses" }, set: { draft.provider.protocol = $0 }))
                .textInputAutocapitalization(.never).autocorrectionDisabled()
            TextField("上游 URL", text: Binding(get: { Self.visibleAddress(draft.provider.baseURL) }, set: { draft.provider.baseURL = $0 }))
                .keyboardType(.URL).textInputAutocapitalization(.never).autocorrectionDisabled()
            VStack(alignment: .leading, spacing: 5) {
                Text("API Key").foregroundStyle(.primary)
                SecureField(existing == nil ? "输入 API Key" : "输入新 API Key", text: $draft.newKey).autocorrectionDisabled()
                if existing != nil {
                    Text(draft.provider.apiKey.isEmpty ? "未配置，可以留空" : "已配置，留空保留原密钥")
                        .font(.footnote).foregroundStyle(AppTheme.secondaryInk)
                }
            }
        }
    }

    private var models: some View {
        settingsSection("模型") {
            ForEach(draft.provider.models?.keys.sorted() ?? [], id: \.self) { id in
                DisclosureGroup(id) {
                    ProviderModelFields(defaults: defaults, model: Binding(get: { draft.provider.models?[id] ?? nil }, set: { draft.provider.models?.updateValue($0, forKey: id) }))
                    Button("移除模型", role: .destructive) { draft.provider.models?.removeValue(forKey: id) }
                }
            }
            VStack(alignment: .leading, spacing: 5) {
                LabeledContent("新模型 ID") {
                    TextField("输入 ID", text: $newModelID).multilineTextAlignment(.trailing)
                        .textInputAutocapitalization(.never).autocorrectionDisabled()
                }
                Text("填写后点「手动添加模型」").font(.footnote).foregroundStyle(AppTheme.secondaryInk)
            }
            Button("手动添加模型") {
                draft.merge([newModelID: nil], selected: [newModelID]); newModelID = ""
            }.disabled(newModelID.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || draft.provider.models?.keys.contains(newModelID) == true)
            Button("从上游拉取模型") { request(.fetch) }.disabled(ProviderSettingsDraft.origin(draft.provider.baseURL) == nil)
            if let catalogID { Button("重新读取目录模型") { loadCandidates(catalogID: catalogID) } }
            if !candidates.isEmpty {
                ForEach(candidates.keys.sorted(), id: \.self) { id in
                    Toggle(id, isOn: Binding(get: { selected.contains(id) }, set: { if $0 { selected.insert(id) } else { selected.remove(id) } }))
                        .tint(.green).disabled(draft.provider.models?.keys.contains(id) == true)
                }
                Button("添加所选模型") { draft.merge(candidates, selected: selected); candidates = [:]; selected = [] }.disabled(selected.isEmpty)
            }
            if removesDefault {
                Picker("替代默认模型", selection: $replacementDefault) {
                    Text("请选择").tag("")
                    ForEach(replacementModels, id: \.self) { Text($0).tag($0) }
                }
            }
        }
    }

    private var advanced: some View {
        settingsSection("高级") {
            VStack(alignment: .leading, spacing: 5) {
                LabeledContent("工具配置") {
                    TextField("输入配置名称", text: Binding(get: { draft.provider.harnessToolProfile ?? "" },
                        set: { draft.provider.harnessToolProfile = $0.isEmpty ? nil : $0 }))
                        .multilineTextAlignment(.trailing).textInputAutocapitalization(.never).autocorrectionDisabled()
                }
                Text("留空继承默认工具配置").font(.footnote).foregroundStyle(AppTheme.secondaryInk)
            }
            DisclosureGroup("协议端点") {
                ForEach(draft.provider.endpoints?.keys.sorted() ?? [], id: \.self) { name in
                    TextField(name, text: Binding(get: { Self.visibleAddress(draft.provider.endpoints?[name] ?? "") }, set: { draft.provider.endpoints?[name] = $0 }))
                        .textInputAutocapitalization(.never).autocorrectionDisabled()
                    Button("移除端点 \(name)", role: .destructive) { draft.provider.endpoints?[name] = nil }
                }
                TextField("协议名称", text: $newEndpoint).autocorrectionDisabled()
                Button("添加端点") { draft.provider.endpoints = (draft.provider.endpoints ?? [:]).merging([newEndpoint: ""]) { old, _ in old }; newEndpoint = "" }
                    .disabled(newEndpoint.isEmpty)
            }
            DisclosureGroup("HTTP Header") {
                ForEach(draft.provider.headers?.keys.sorted() ?? [], id: \.self) { name in
                    Text(name).foregroundStyle(.primary)
                    SecureField("新值（留空保留）", text: Binding(get: { draft.headerReplacements[name, default: ""] }, set: { draft.headerReplacements[name] = $0 }))
                    Button("移除 Header \(name)", role: .destructive) { draft.provider.headers?[name] = nil; draft.headerReplacements[name] = nil }
                }
                TextField("Header 名称", text: $newHeader).textInputAutocapitalization(.never).autocorrectionDisabled()
                Button("添加 Header") { draft.provider.headers = (draft.provider.headers ?? [:]).merging([newHeader: ""]) { old, _ in old }; newHeader = "" }
                    .disabled(newHeader.isEmpty)
            }
        }
    }

    private static func visibleAddress(_ address: String) -> String {
        guard var url = URLComponents(string: address) else { return "" }
        url.user = nil; url.password = nil; url.query = nil; url.fragment = nil
        return url.string ?? ""
    }

    private var removesDefault: Bool {
        let prefix = draft.provider.id + "/"
        return existing != nil && defaultModel.hasPrefix(prefix) && draft.provider.models?.keys.contains(String(defaultModel.dropFirst(prefix.count))) != true
    }

    private var replacementModels: [String] {
        let prefix = draft.provider.id + "/"
        return modelIDs.filter { !$0.hasPrefix(prefix) } + (draft.provider.models?.keys.sorted() ?? []).map { prefix + $0 }
    }

    private var canSave: Bool {
        let id = draft.provider.id
        return !id.isEmpty && id != "." && id != ".." && id.utf8.allSatisfy { (48...57).contains($0) || (65...90).contains($0) || (97...122).contains($0) || [46, 95, 45].contains($0) }
            && (existing != nil || !usedIDs.contains(id)) && ProviderSettingsDraft.origin(draft.provider.baseURL) != nil
            && draft.provider.models?.isEmpty == false && (!removesDefault || replacementModels.contains(replacementDefault))
    }

    private func request(_ action: CredentialsAction) {
        if draft.credentialDestination != nil { confirmation = action } else { perform(action) }
    }

    private func perform(_ action: CredentialsAction) {
        guard !busy && !denied else { return }
        if action == .fetch { loadCandidates(catalogID: nil); return }
        guard canSave else { return }
        busy = true
        operation = Task {
            defer { busy = false }
            do {
                let result = try await server.connection.call(RuntimeMethods.providerSet, .init(provider: draft.requestProvider,
                    defaultModel: removesDefault ? replacementDefault : nil), connectedEpoch: server.connectedEpoch)
                try Task.checkCancellation()
                onSaved(result); dismiss()
            } catch where !Task.isCancelled { report(error) } catch {}
        }
    }

    private func loadCandidates(catalogID: String?) {
        guard !busy else { return }
        busy = true
        operation = Task {
            defer { busy = false }
            do {
                let response: ProviderModelsResult
                if let catalogID {
                    response = try await server.connection.call(RuntimeMethods.catalogModelsList, .init(providerID: catalogID), connectedEpoch: server.connectedEpoch)
                } else {
                    response = try await server.connection.call(RuntimeMethods.providerFetchModels, .init(provider: draft.requestProvider), connectedEpoch: server.connectedEpoch)
                }
                try Task.checkCancellation()
                candidates = response.models ?? [:]; selected = []
                notice = candidates.isEmpty ? .init("未返回可添加的模型") : nil
            } catch where !Task.isCancelled { report(error) } catch {}
        }
    }

    private func report(_ error: any Error) {
        notice = .failure(error)
        if settingsPermissionDenied(error) { denied = true; onDenied() }
    }
}

private struct ProviderModelFields: View {
    let defaults: ModelDefaults?
    @Binding var model: ProviderModelConfig?

    var body: some View {
        text("上游模型", \.upstreamModel)
        text("显示名称", \.displayName)
        text("说明", \.description)
        text("协议（留空继承）", \.protocol)
        text("工具配置（留空继承）", \.harnessToolProfile)
        number("上下文大小", \.contextWindow, inherited: defaults?.contextWindow)
        number("最大输出 Token", \.maxOutputTokens, inherited: defaults?.maxOutputTokens)
        Picker("思考", selection: Binding(get: { model?.thinking }, set: { update(\.thinking, $0) })) {
            Text(defaults.map { $0.thinking ? "继承（开启）" : "继承（关闭）" } ?? "继承").tag(nil as Bool?)
            Text("开启").tag(Optional(true))
            Text("关闭").tag(Optional(false))
        }
        text("默认推理档位", \.defaultReasoningEffort)
        text("推理上下文", \.reasoningContext)
        stringList("推理档位", \.reasoningEfforts)
        stringList("合并消息角色", \.mergeMessageRoles)
        SettingsStringList("输入能力", values: Binding(get: { model?.capabilities?.input }, set: { input in
            update(\.capabilities, input.map { ProviderModelCapabilities(input: $0) })
        }))
    }

    private func text(_ title: String, _ field: WritableKeyPath<ProviderModelConfig, String?>) -> some View {
        TextField(title, text: Binding(get: { model?[keyPath: field] ?? "" }, set: { update(field, $0.isEmpty ? nil : $0) }))
    }

    private func number(_ title: String, _ field: WritableKeyPath<ProviderModelConfig, Int?>, inherited: Int?) -> some View {
        TextField(inherited.map { "\(title)（继承 \($0)）" } ?? "\(title)（留空继承）", text: Binding(get: { model?[keyPath: field].map(String.init) ?? "" }, set: { update(field, Int($0)) })).keyboardType(.numberPad)
    }

    private func stringList(_ title: String, _ field: WritableKeyPath<ProviderModelConfig, [String]?>) -> some View {
        SettingsStringList(title, values: Binding(get: { model?[keyPath: field] }, set: { update(field, $0) }))
    }

    private func update<T>(_ field: WritableKeyPath<ProviderModelConfig, T>, _ value: T) {
        var configuration = model ?? .init()
        configuration[keyPath: field] = value
        model = configuration
    }
}
