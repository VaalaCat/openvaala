import RuntimeProtocol
import SwiftUI

// Agent 编辑只写回当前类型的字段；ACP 高级配置从完整原定义保留。
struct AgentSettingsDraft {
    var definition: AgentConfig
    var environmentReplacements: [String: String] = [:]
    var argumentReplacements: [Int: String] = [:]

    init(_ definition: AgentConfig) { self.definition = definition }

    init(preset: AgentPreset) {
        definition = AgentConfig(name: preset.name, type: .acp, description: preset.description,
            acp: ACPCommand(command: preset.command, args: preset.args, env: preset.env,
                ephemeralParamOverwrite: preset.ephemeralParamOverwrite))
    }

    var type: AgentType { definition.type ?? .native }

    func canSave(existing: Bool, names: Set<String>) -> Bool {
        let name = definition.name
        guard !name.isEmpty, name != ".", name != "..", !name.contains("/"), !name.contains("\\"),
              name == name.trimmingCharacters(in: .whitespacesAndNewlines), existing || !names.contains(name) else { return false }
        switch type {
        case .native:
            return (definition.maxSteps ?? 0) >= 0 && (name == "default" || !((definition.instructions ?? "").trimmingCharacters(in: .whitespacesAndNewlines).isEmpty))
        case .acp: return definition.acp?.command.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty == false
        case .unknownValue: return false
        }
    }

    var requestDefinition: AgentConfig {
        var result = definition
        switch type {
        case .native:
            result.acp = nil
        case .acp:
            result.instructions = nil; result.rootInstructions = nil; result.model = nil; result.compactModel = nil; result.maxSteps = nil
            for (name, value) in environmentReplacements where !value.isEmpty { result.acp?.env?[name] = value }
            for (index, value) in argumentReplacements where !value.isEmpty { result.acp?.args?[index] = value }
        case .unknownValue: break
        }
        return result
    }

    mutating func removeArgument(_ index: Int) {
        definition.acp?.args?.remove(at: index)
        argumentReplacements = Dictionary(uniqueKeysWithValues: argumentReplacements.compactMap { key, value in
            key == index ? nil : (key > index ? key - 1 : key, value)
        })
    }
}

struct AgentSettingsPage: View {
    let server: SettingsServer
    var onSaved: () -> Void
    @State private var agents: [AgentInfo]?
    @State private var editor: Editor?
    @State private var notice: SettingsNotice?
    @State private var denied = false
    @State private var busy = false
    @State private var reload = 0
    @State private var deleting: String?
    @State private var operation: Task<Void, Never>?

    private struct Editor: Identifiable {
        let id = UUID()
        let definition: AgentConfig
        let existing: Bool
    }

    var body: some View {
        List {
            Group {
                if let notice { notice.label }
                if let agents {
                    settingsSection("服务器上的 Agent") {
                        if agents.isEmpty { Text("尚未配置 Agent").foregroundStyle(AppTheme.secondaryInk) }
                        ForEach(agents, id: \.name) { agent in
                            let editable = agent.type == .native || agent.type == .acp
                            if editable && !denied {
                                Button { openEditor(agent.name) } label: { row(agent) }.disabled(busy)
                                    .swipeActions(allowsFullSwipe: false) {
                                        if agent.name != "default" && !busy { Button("删除", role: .destructive) { deleting = agent.name } }
                                    }
                            } else {
                                row(agent)
                            }
                        }
                        Button("添加 Agent", systemImage: "plus") { editor = .init(definition: .init(name: "", type: .native), existing: false) }
                            .disabled(busy || denied)
                    }
                } else if busy || notice == nil {
                    ProgressView("正在读取 Agent")
                } else if !denied {
                    Button("重试读取") { reload += 1 }
                }
            }.listRowInsets(settingsRowInsets)
        }.environment(\.defaultMinListRowHeight, 44)
        .navigationTitle("Agent").navigationBarTitleDisplayMode(.inline)
        .task(id: reload) { await load() }
        .refreshable { await load() }
        .onDisappear { operation?.cancel() }
        .sheet(item: $editor) { editor in
            AgentEditorPage(server: server, definition: editor.definition, existing: editor.existing, names: Set((agents ?? []).map(\.name))) { receipt in
                onSaved(); notice = .receipt(receipt); reload += 1
            } onDenied: {
                denied = true
                notice = .init("当前凭据无权管理此服务器", ink: AppTheme.dangerText)
            }.presentationBackground(AppTheme.sheet)
        }
        .alert("删除 Agent？", isPresented: Binding(get: { deleting != nil }, set: { if !$0 { deleting = nil } })) {
            Button("取消", role: .cancel) {}
            Button("确认删除", role: .destructive) {
                guard let name = deleting, name != "default", !busy && !denied else { return }
                busy = true
                operation = Task {
                    defer { busy = false }
                    do {
                        let result = try await server.connection.call(RuntimeMethods.agentDelete, .init(name: name), connectedEpoch: server.connectedEpoch)
                        try Task.checkCancellation()
                        onSaved(); notice = .receipt(result); reload += 1
                    } catch where !Task.isCancelled { report(error) } catch {}
                }
            }
        } message: { Text("此操作会移除服务器上的定义。") }
    }

    private func row(_ agent: AgentInfo) -> some View {
        VStack(alignment: .leading, spacing: 4) {
            Text(agent.name).foregroundStyle(.primary)
            HStack(spacing: 10) {
                Text(agentTypeTitle(agent.type))
                if agent.name == "default" { Text("默认 Agent") }
                if agent.type != .native && agent.type != .acp { Text("只读") }
            }.font(.footnote).foregroundStyle(AppTheme.secondaryInk)
            if let description = agent.description, !description.isEmpty {
                Text(description).font(.footnote).foregroundStyle(AppTheme.secondaryInk).lineLimit(2)
            }
        }
    }

    private func openEditor(_ name: String) {
        guard !busy && !denied else { return }
        busy = true
        operation = Task {
            defer { busy = false }
            do {
                let definition = try await server.connection.call(RuntimeMethods.agentGet, .init(name: name), connectedEpoch: server.connectedEpoch)
                try Task.checkCancellation()
                guard definition.type == nil || definition.type == .native || definition.type == .acp else { return }
                editor = .init(definition: definition, existing: true)
            } catch where !Task.isCancelled { report(error) } catch {}
        }
    }

    private func load() async {
        guard !busy else { return }
        busy = true
        defer { busy = false }
        do {
            let result = try await server.connection.call(RuntimeMethods.agentList, .init(), connectedEpoch: server.connectedEpoch)
            try Task.checkCancellation()
            agents = (result.agents ?? []).sorted { $0.name < $1.name }
            denied = false
            if notice?.isReceipt != true { notice = nil }
        } catch where !Task.isCancelled {
            agents = nil
            let saved = notice?.isReceipt == true
            report(error)
            if saved && !denied { notice = .init("已保存，刷新失败", ink: AppTheme.warningText) }
        } catch {}
    }

    private func report(_ error: any Error) {
        denied = settingsPermissionDenied(error)
        notice = .failure(error)
    }
}

private struct AgentEditorPage: View {
    let server: SettingsServer
    let existing: Bool
    let names: Set<String>
    let onSaved: (SetDefinitionsResult) -> Void
    let onDenied: () -> Void
    @Environment(\.dismiss) private var dismiss
    @State private var draft: AgentSettingsDraft
    @State private var presets: [AgentPreset]?
    @State private var presetName: String?
    @State private var modelIDs: [ModelRef] = []
    @State private var newEnvironmentName = ""
    @State private var notice: SettingsNotice?
    @State private var busy = false
    @State private var denied = false
    @State private var dirty = false
    @State private var discard = false
    @State private var operation: Task<Void, Never>?

    init(server: SettingsServer, definition: AgentConfig, existing: Bool, names: Set<String>,
         onSaved: @escaping (SetDefinitionsResult) -> Void, onDenied: @escaping () -> Void) {
        self.server = server; self.existing = existing; self.names = names
        self.onSaved = onSaved; self.onDenied = onDenied
        _draft = State(initialValue: .init(definition))
    }

    var body: some View {
        NavigationStack {
            Form {
                Group {
                    if let notice { notice.label }
                    identity
                    if draft.type == .native { nativeFields }
                    if draft.type == .acp { acpFields }
                }.listRowInsets(settingsRowInsets)
            }.environment(\.defaultMinListRowHeight, 44)
            .disabled(busy || denied)
            .navigationTitle(existing ? "编辑 Agent" : "添加 Agent").navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button("取消") { if dirty { discard = true } else { dismiss() } }.disabled(busy) }
                ToolbarItem(placement: .confirmationAction) { Button("保存", action: save).disabled(busy || denied || !draft.canSave(existing: existing, names: names)) }
            }
            .interactiveDismissDisabled(dirty || busy)
            .onChange(of: settingsDraftEncoding(draft.requestDefinition)) { _, _ in dirty = true }
            .onDisappear { operation?.cancel() }
            .task(id: draft.type.rawValue) {
                guard draft.type == .native else { return }
                do {
                    let result = try await server.connection.call(RuntimeMethods.modelList, .init(), connectedEpoch: server.connectedEpoch)
                    try Task.checkCancellation()
                    modelIDs = (result.models ?? []).compactMap { $0?.ref }
                } catch where !Task.isCancelled {
                    notice = .init("未能读取模型列表，可手动填写模型", ink: AppTheme.warningText)
                } catch {}
            }
            .alert("放弃未保存的修改？", isPresented: $discard) {
                Button("继续编辑", role: .cancel) {}
                Button("放弃修改", role: .destructive) { dismiss() }
            }
        }
    }

    private var identity: some View {
        settingsSection("定义") {
            if existing {
                LabeledContent("名称") { Text(draft.definition.name).foregroundStyle(.primary) }
                LabeledContent("类型") { Text(agentTypeTitle(draft.type)).foregroundStyle(.primary) }
            } else {
                Picker("类型", selection: Binding(get: { draft.type.rawValue }, set: { raw in
                    let type = AgentType(rawValue: raw)
                    draft.definition.type = type
                    if type == .acp, draft.definition.acp == nil { draft.definition.acp = ACPCommand(command: "") }
                })) {
                    Text("原生").tag(AgentType.native.rawValue)
                    Text("外部 ACP").tag(AgentType.acp.rawValue)
                }
                if draft.type == .acp {
                    if let presets {
                        Picker("预设", selection: $presetName) {
                            Text("手动配置").tag(nil as String?)
                            ForEach(presets, id: \.name) { Text($0.displayName).tag(Optional($0.name)) }
                        }.onChange(of: presetName) { _, name in
                            if let preset = presets.first(where: { $0.name == name }) { draft = .init(preset: preset) }
                        }
                    } else {
                        Button("打开 ACP 预设目录") {
                            guard !busy else { return }
                            busy = true
                            operation = Task {
                                defer { busy = false }
                                do {
                                    let result = try await server.connection.call(RuntimeMethods.catalogAgentsList, .init(), connectedEpoch: server.connectedEpoch)
                                    try Task.checkCancellation()
                                    presets = result.presets ?? []
                                    notice = presets?.isEmpty == true ? .init("目录没有 ACP 预设") : nil
                                } catch where !Task.isCancelled { report(error) } catch {}
                            }
                        }
                    }
                }
                TextField("名称", text: $draft.definition.name).textInputAutocapitalization(.never).autocorrectionDisabled()
                if names.contains(draft.definition.name) { Text("已有同名 Agent").font(.footnote).foregroundStyle(AppTheme.dangerText) }
            }
            TextField("说明", text: optionalText(\.description), axis: .vertical)
            SettingsStringList("工具", values: $draft.definition.tools)
            SettingsStringList("Skills", values: $draft.definition.skills)
            SettingsStringList("MCP 服务", values: $draft.definition.mcpServers)
        }
    }

    private var nativeFields: some View {
        settingsSection("原生配置") {
            TextField("指令", text: optionalText(\.instructions), axis: .vertical).lineLimit(3...10)
            modelFields("模型", field: \.model)
            modelFields("压缩模型", field: \.compactModel)
            VStack(alignment: .leading, spacing: 5) {
                Text("最大步骤").foregroundStyle(.primary)
                TextField("输入步骤数", text: Binding(get: { draft.definition.maxSteps.map(String.init) ?? "" },
                    set: { draft.definition.maxSteps = Int($0) })).keyboardType(.numberPad)
                Text("留空继承默认值").font(.footnote).foregroundStyle(AppTheme.secondaryInk)
            }
        }
    }

    private var acpFields: some View {
        settingsSection("ACP 启动配置") {
            TextField("启动命令", text: Binding(get: { draft.definition.acp?.command ?? "" }, set: { draft.definition.acp?.command = $0 }))
                .textInputAutocapitalization(.never).autocorrectionDisabled()
            DisclosureGroup("启动参数") {
                ForEach(Array((draft.definition.acp?.args ?? []).indices), id: \.self) { index in
                    SecureField("第 \(index + 1) 项新值（留空保留）", text: Binding(get: { draft.argumentReplacements[index, default: ""] },
                        set: { draft.argumentReplacements[index] = $0 }))
                    Button("移除第 \(index + 1) 项", role: .destructive) { draft.removeArgument(index) }
                }
                Button("添加参数") { draft.definition.acp?.args = (draft.definition.acp?.args ?? []) + [""] }
            }
            DisclosureGroup("环境变量") {
                ForEach(draft.definition.acp?.env?.keys.sorted() ?? [], id: \.self) { name in
                    Text(name).foregroundStyle(.primary)
                    SecureField("新值（留空保留）", text: Binding(get: { draft.environmentReplacements[name, default: ""] },
                        set: { draft.environmentReplacements[name] = $0 }))
                    Button("移除 \(name)", role: .destructive) { draft.definition.acp?.env?[name] = nil; draft.environmentReplacements[name] = nil }
                }
                TextField("环境变量名称", text: $newEnvironmentName).textInputAutocapitalization(.never).autocorrectionDisabled()
                Button("添加环境变量") {
                    draft.definition.acp?.env = (draft.definition.acp?.env ?? [:]).merging([newEnvironmentName: ""]) { old, _ in old }
                    newEnvironmentName = ""
                }.disabled(newEnvironmentName.isEmpty || newEnvironmentName.contains("="))
            }
        }
    }

    private func modelFields(_ title: String, field: WritableKeyPath<AgentConfig, AgentModelConfig?>) -> some View {
        DisclosureGroup(title) {
            if !modelIDs.isEmpty {
                Menu("选择已配置模型") {
                    ForEach(modelIDs, id: \.modelPath) { ref in
                        Button(ref.modelPath) { draft.definition[keyPath: field] = .init(provider: ref.providerID, model: ref.modelID) }
                    }
                }
            }
            TextField("提供方", text: Binding(get: { draft.definition[keyPath: field]?.provider ?? "" }, set: { provider in
                draft.definition[keyPath: field] = provider.isEmpty ? nil : .init(provider: provider, model: draft.definition[keyPath: field]?.model)
            })).autocorrectionDisabled().textInputAutocapitalization(.never)
            if draft.definition[keyPath: field] != nil {
                TextField("模型 ID（可选）", text: Binding(get: { draft.definition[keyPath: field]?.model ?? "" }, set: {
                    draft.definition[keyPath: field]?.model = $0.isEmpty ? nil : $0
                })).autocorrectionDisabled().textInputAutocapitalization(.never)
                Button("恢复继承") { draft.definition[keyPath: field] = nil }
            }
        }
    }

    private func optionalText(_ field: WritableKeyPath<AgentConfig, String?>) -> Binding<String> {
        Binding(get: { draft.definition[keyPath: field] ?? "" }, set: { draft.definition[keyPath: field] = $0.isEmpty ? nil : $0 })
    }

    private func save() {
        guard !busy && !denied, draft.canSave(existing: existing, names: names) else { return }
        busy = true
        operation = Task {
            defer { busy = false }
            do {
                let result = try await server.connection.call(RuntimeMethods.agentSet, .init(definition: draft.requestDefinition), connectedEpoch: server.connectedEpoch)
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

private func agentTypeTitle(_ type: AgentType) -> String {
    switch type {
    case .native: "原生"
    case .acp: "外部 ACP"
    case .unknownValue: "未知类型"
    }
}

private extension ModelRef {
    var modelPath: String { "\(providerID)/\(modelID)" }
}
