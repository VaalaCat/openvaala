import RuntimeClient
import RuntimeProtocol
import SwiftUI

struct ConversationForkDraft {
    let source: ConversationRoute
    var beforeTurnID: TurnID? = nil
    var text: String? = nil
}

@MainActor struct NewConversationCanvas: View {
    let library: ServerLibrary
    @Binding var forkDraft: ConversationForkDraft?
    let settingsRevision: Int
    let onDrawer: () -> Void
    let onCreated: (ConversationRoute) -> Void

    var body: some View {
        if let profileID = library.selectedProfileID, let connection = library.connections[profileID],
           let serverID = library.serverID(for: profileID) {
            FirstConversationCanvas(library: library, forkDraft: $forkDraft, connection: connection, serverID: serverID, profileID: profileID,
                connected: library.status(for: profileID) == .connected, settingsRevision: settingsRevision, onDrawer: onDrawer, onCreated: onCreated)
            .id(profileID)
        } else {
            VStack(spacing: 0) {
                ViewThatFits(in: .vertical) {
                    VStack(spacing: 14) {
                        Text("OpenVaala").font(.system(size: 31, weight: .semibold)).tracking(-0.9)
                        if library.profiles.count > 1 { serverMenu(library) }
                        if let id = library.selectedProfileID, let status = library.status(for: id), status != .connecting {
                            Text("服务器未连接").font(.footnote).foregroundStyle(.secondary)
                        } else { ProgressView("正在连接服务器").font(.footnote) }
                    }
                }.frame(maxWidth: .infinity, maxHeight: .infinity)
            }
            .navigationTitle("新对话")
            .toolbar { ToolbarItem(placement: .topBarLeading) { drawerButton(action: onDrawer) } }
        }
    }
}

private struct FirstConversationCanvas: View {
    let library: ServerLibrary
    @Binding var forkDraft: ConversationForkDraft?
    let connection: RuntimeConnection
    let serverID: String
    let profileID: ServerProfile.ID
    let connected: Bool
    let settingsRevision: Int
    let onDrawer: () -> Void
    let onCreated: (ConversationRoute) -> Void
    @State private var settingsRefreshRequested = false
    @State private var showsImport = false
    @State private var draftForkKey: String?
    @State private var showsDirectory = false
    @State private var showsModelOptions = false
    @State private var agents: [AgentInfo] = []
    @State private var location = WorkLocation(executors: [], current: nil, recent: [])
    @State private var agentName = ""
    @State private var modelID = ""
    @State private var reasoning = ""
    @State private var models: ModelList?
    @State private var modelScope: ModelScope?
    @State private var options: ExternalOptions?
    @State private var optionsProbe: OptionsProbe?
    @State private var probedDirectory: String?
    @State private var selections: [ExternalOptionSelection] = []
    @State private var sendInProgress = false
    @State private var draft = ComposerDraft()
    @State private var didLoadDraft = false
    @State private var catalogError: String?
    @State private var modelError: String?
    @State private var optionsError: String?
    @State private var firstSubmissionError: String?
    @State private var composerFocused = false
    @State private var catalogReload = 0
    @State private var optionsReload = 0

    private var draftKey: ComposerDraftKey { ComposerDraftKey(serverID: serverID, conversationID: nil, forkKey: draftForkKey) }
    private var external: Bool { agents.first { $0.name == agentName }.map { $0.type != .native } ?? false }
    private var modelList: [ModelDefinition] {
        guard modelScope == scope else { return [] }
        let externalProviders = Set(agents.filter { $0.type != .native }.map(\.name))
        return (models?.models ?? []).compactMap { $0 }.filter {
            external ? $0.ref.providerID == agentName : !externalProviders.contains($0.ref.providerID)
        }
    }
    private var selectedModel: ModelDefinition? { modelList.first { key($0.ref) == modelID } }
    private var displayedModel: ModelDefinition? { selectedModel ?? modelList.first { key($0.ref) == models?.agentDefaultModel.map(key) } }
    private var optionGroups: [ExternalOptionGroup] { [options?.mode, options?.thought].compactMap { $0 } + (options?.others ?? []) }
    private var scope: ModelScope { .init(agent: agentName, executor: location.executorID, cwd: location.directoryInput) }
    private var probe: OptionsProbe {
        .init(scope: scope, model: modelID, selections: selections.map { "\($0.kind):\($0.id ?? ""):\($0.value)" }, reload: optionsReload)
    }
    private var canSend: Bool {
        connected && didLoadDraft && !sendInProgress && draft.firstSubmission == nil &&
            !agentName.isEmpty && !location.executorID.isEmpty &&
            (external ? optionsProbe == probe && optionsError == nil : (modelID.isEmpty || modelScope == scope))
    }

    var body: some View {
        VStack(spacing: 0) {
            if composerFocused {
                VStack(spacing: 6) {
                    environmentSummary
                    forkNotice
                    if draft.firstSubmission != nil { retryPanel }
                }.padding(.horizontal, 16)
            } else {
                ViewThatFits(in: .vertical) {
                    introduction.padding(.horizontal, 24)
                    ScrollView { introduction.padding(.horizontal, 24).padding(.vertical, 12) }
                }
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .navigationTitle("新对话")
        .toolbar { ToolbarItem(placement: .topBarLeading) { drawerButton(action: onDrawer) } }
        .safeAreaInset(edge: .bottom, spacing: 0) {
            ComposerView(target: .first(canSend: canSend, draft: $draft, send: { try await submitFirstInput($0) }), draftKey: draftKey,
                connection: connection, firstModel: .init(name: firstModelLabel, effort: external ? externalEffort : (reasoning.nilIfEmpty ?? displayedModel?.defaultReasoningEffort),
                    isAvailable: !agentName.isEmpty && !sendInProgress && draft.firstSubmission == nil, open: { showsModelOptions = true }),
                firstSkillTarget: external || agentName.isEmpty ? nil : .init(agentName: agentName,
                    executorSettings: .init(defaultExecutorID: location.executorID,
                        workspaceDirectories: selectedDirectory.map { [location.executorID: $0] })),
                onFocusChanged: { composerFocused = $0 })
                .disabled(!didLoadDraft)
        }
        .sheet(isPresented: $showsDirectory) {
            DirectoryBrowser(connection: connection, executorID: location.executorID, base: location.baseDirectory,
                path: location.directoryInput, recent: library.recentProjects(for: profileID, executorID: location.executorID),
                recentDirectories: location.recentDirectories) { location.chooseDirectory($0) }
            .presentationDetents([.medium, .large])
        }
        .sheet(isPresented: $showsModelOptions) { modelSheet.presentationDetents([.medium, .large]).presentationBackground(AppTheme.sheet) }
        .task {
            if !didLoadDraft {
                if let forkDraft { draftForkKey = "\(forkDraft.source.conversationID):\(forkDraft.beforeTurnID ?? "")" }
                draft = draftKey.load()
                if draft.text.isEmpty && draft.firstSubmission == nil, let text = forkDraft?.text { draft.text = text }
                didLoadDraft = true
            }
        }
        .sheet(isPresented: $showsImport) {
            ImportExternalSession(connection: connection, agentName: agentName, executorID: location.executorID,
                directory: selectedDirectory) { conversation in
                    let workspaceExecutor = conversation.executorSettings.defaultExecutorID ?? location.executorID
                    onCreated(ConversationRoute(serverID: serverID, profileID: profileID, conversationID: conversation.id,
                        sessionID: conversation.rootSessionID, executorID: workspaceExecutor, title: conversation.title ?? "",
                        workspaceExecutorID: workspaceExecutor, workspaceDirectory: conversation.executorSettings.workspaceDirectories?[workspaceExecutor],
                        agentName: agentName))
                }.presentationDetents([.medium, .large]).presentationBackground(AppTheme.sheet)
        }
        .task(id: connected ? catalogReload : nil) {
            if connected && (agents.isEmpty || catalogError != nil) { await loadCatalog() }
        }
        .task(id: scope) { await loadModels(scope) }
        .onChange(of: settingsRevision) { _, _ in settingsRefreshRequested = true }
        .task(id: settingsRefreshRequested && connected) {
            guard settingsRefreshRequested && connected else { return }
            await loadCatalog(preservingSelection: true)
            guard !Task.isCancelled else { return }
            await loadModels(scope, clearInvalidSelection: true)
            if external { optionsReload += 1 }
            if !Task.isCancelled { settingsRefreshRequested = false }
        }
        .task(id: probe) { await loadOptions(probe) }
        .onChange(of: agentName) { _, _ in
            modelID = ""; reasoning = ""; options = nil; selections = []
        }
        .onChange(of: modelID) { _, _ in reasoning = "" }
        .onChange(of: location.executorID) { _, _ in options = nil; selections = [] }
        .onChange(of: scope) { _, scope in
            guard !scope.agent.isEmpty, !scope.executor.isEmpty else { return }
            library.rememberNewConversationEnvironment(.init(agentName: scope.agent, executorID: scope.executor,
                directory: scope.cwd.nilIfEmpty), for: serverID)
        }
    }

    private var selectedDirectory: String? { location.directoryInput.nilIfEmpty ?? location.rootDirectory }
    private var firstModelLabel: String {
        if external {
            if let model = options?.model {
                let value = modelID.isEmpty ? model.currentValue : externalModelID
                return model.options?.first { $0.value == value }?.label ?? selectedModel?.displayName ?? value
            }
            return selectedModel?.displayName ?? (modelID.isEmpty ? agentName : externalModelID)
        }
        return displayedModel?.displayName ?? "默认模型"
    }
    private var externalModelID: String { String(modelID.dropFirst(agentName.count + 1)) }

    private var externalEffort: String? {
        guard let thought = options?.thought else { return nil }
        return thought.options?.first { $0.value == thought.currentValue }?.label ?? thought.currentValue
    }

    private var introduction: some View {
        VStack(spacing: 16) {
            Text("OpenVaala").font(.system(size: 31, weight: .semibold)).tracking(-0.9)
                .accessibilityIdentifier("new-conversation-canvas")
            forkNotice
            Grid(horizontalSpacing: 8, verticalSpacing: 8) {
                if library.profiles.count > 1 {
                    GridRow { serverMenu(library).disabled(forkDraft != nil); agentMenu }
                    GridRow { executorMenu; directoryButton }
                } else {
                    GridRow { agentMenu; executorMenu; directoryButton }
                }
            }
            .disabled(sendInProgress || draft.firstSubmission != nil)
            if external && forkDraft == nil && draft.firstSubmission == nil {
                Button { showsImport = true } label: {
                    EnvironmentPill(icon: "square.and.arrow.down", title: "导入会话", chevron: "chevron.right")
                }.buttonStyle(.plain).disabled(!connected || sendInProgress || location.executorID.isEmpty)
                    .accessibilityIdentifier("import-external-session")
            }
            if draft.firstSubmission != nil {
                retryPanel
            } else if optionsError != nil {
                Label("无法读取外部选项", systemImage: "exclamationmark.circle").font(.footnote).foregroundStyle(.red)
                Button("查看选项与重试") { showsModelOptions = true }.font(.footnote)
            } else if let catalogError {
                Text(catalogError).font(.footnote).foregroundStyle(.red)
                Button("重新读取") { catalogReload += 1 }.font(.footnote)
            } else if !connected {
                Text("服务器未连接").font(.footnote).foregroundStyle(.secondary)
            } else if agentName.isEmpty {
                ProgressView("正在读取环境").font(.footnote)
            }
        }.multilineTextAlignment(.center)
    }

    @ViewBuilder private var forkNotice: some View {
        if let forkDraft {
            HStack(spacing: 8) {
                Image(systemName: "arrow.triangle.branch").foregroundStyle(.secondary)
                VStack(alignment: .leading, spacing: 2) {
                    Text(forkDraft.beforeTurnID == nil ? "分叉自" : "从这里重来").font(.caption).foregroundStyle(.secondary)
                    Text(forkDraft.source.title.nilIfEmpty ?? "未命名对话").font(.footnote.weight(.medium)).lineLimit(1)
                }
                Spacer(minLength: 4)
                Button("取消分叉", systemImage: "xmark") { self.forkDraft = nil }
                    .labelStyle(.iconOnly).font(.footnote.weight(.semibold)).frame(width: 44, height: 44).contentShape(Rectangle())
                    .buttonStyle(.plain).disabled(sendInProgress || draft.firstSubmission != nil)
            }.padding(.leading, 12).frame(maxWidth: 360).background(AppTheme.quietFill, in: .rect(cornerRadius: 12))
                .accessibilityIdentifier("fork-draft-notice")
        }
    }

    private var environmentSummary: some View {
        HStack(spacing: 6) {
            Image(systemName: "desktopcomputer")
            if !agentName.isEmpty { Text(agentName) }
            if !location.executorID.isEmpty { Text(location.executorID) }
            if let selectedDirectory { Text(directoryName(selectedDirectory)) }
        }.font(.footnote).foregroundStyle(.secondary).lineLimit(1)
    }

    @ViewBuilder private var agentMenu: some View {
        if !agents.isEmpty {
            Menu {
                ForEach(agents, id: \.name) { agent in
                    Button { agentName = agent.name } label: {
                        if agent.name == agentName { Label(agent.name, systemImage: "checkmark") }
                        else { Text(agent.name) }
                    }
                }
            } label: { EnvironmentPill(icon: "sparkles", title: agentName) }
            .accessibilityLabel("Agent").accessibilityValue(agentName).accessibilityIdentifier("new-agent")
        }
    }

    @ViewBuilder private var executorMenu: some View {
        if !location.executors.isEmpty {
            Menu {
                ForEach(location.executors, id: \.id) { executor in
                    Button { location.executorID = executor.id } label: {
                        if executor.id == location.executorID { Label(executor.id, systemImage: "checkmark") }
                        else { Text(executor.id) }
                    }
                }
            } label: { EnvironmentPill(icon: "desktopcomputer", title: location.executorID) }
            .accessibilityLabel("执行环境").accessibilityValue(location.executorID).accessibilityIdentifier("new-executor")
        }
    }

    @ViewBuilder private var directoryButton: some View {
        if !location.executorID.isEmpty {
            Button { showsDirectory = true } label: {
                EnvironmentPill(icon: "folder", title: selectedDirectory.map(directoryName) ?? "工作目录", chevron: "chevron.right")
            }.buttonStyle(.plain).accessibilityLabel("工作目录").accessibilityValue(selectedDirectory ?? "").accessibilityIdentifier("new-directory")
        }
    }

    @ViewBuilder private var retryPanel: some View {
        if let first = draft.firstSubmission {
            VStack(alignment: .leading, spacing: 6) {
                if sendInProgress {
                    ProgressView("正在发送首条消息").controlSize(.small)
                } else {
                    Label("首条消息待重试", systemImage: "arrow.clockwise.circle").fontWeight(.semibold)
                }
                if !first.messageText.isEmpty { Text(verbatim: first.messageText).lineLimit(3).textSelection(.enabled) }
                if first.attachmentCount > 0 { Label("\(first.attachmentCount) 个附件", systemImage: "paperclip").foregroundStyle(.secondary) }
                if let firstSubmissionError { Text(firstSubmissionError).lineLimit(2).foregroundStyle(.red) }
                HStack(spacing: 12) {
                    Button("重试原消息") {
                        Task { try? await submitFirstInput(nil) }
                    }.buttonStyle(.borderedProminent).tint(AppTheme.actionFill).foregroundStyle(AppTheme.actionInk)
                    .disabled(!connected || sendInProgress)
                    Button("放弃重试") {
                        do { try finishFirstSubmission(first) }
                        catch { firstSubmissionError = error.localizedDescription }
                    }.buttonStyle(.borderless).disabled(sendInProgress)
                }
            }.font(.footnote).frame(maxWidth: 360, alignment: .leading).padding(12)
                .background(AppTheme.quietFill, in: .rect(cornerRadius: 16)).multilineTextAlignment(.leading)
        }
    }

    private var modelSheet: some View {
        NavigationStack {
            List {
                Section("模型") {
                    Button { modelID = "" } label: {
                        ModelChoiceRow(title: (modelList.first { key($0.ref) == models?.agentDefaultModel.map(key) }?.displayName)
                            .map { "默认（\($0)）" } ?? "默认模型", isSelected: modelID.isEmpty)
                    }.buttonStyle(.plain)
                    ForEach(modelList.filter { !external || $0.ref.modelID != "default" }.map { (key($0.ref), $0) }, id: \.0) { _, model in
                        Button { modelID = key(model.ref) } label: {
                            ModelChoiceRow(title: model.displayName, isSelected: key(model.ref) == modelID)
                        }.buttonStyle(.plain).accessibilityIdentifier("new-model-\(key(model.ref))")
                    }
                    if external, let group = options?.model {
                        ForEach((group.options ?? []).filter { choice in !modelList.contains { $0.ref.modelID == choice.value } }, id: \.value) { choice in
                            let id = key(ModelRef(providerID: agentName, modelID: choice.value))
                            Button { modelID = id } label: { ModelChoiceRow(title: choice.label, isSelected: modelID == id) }
                                .buttonStyle(.plain)
                        }
                    }
                    if let modelError { Text(modelError).font(.footnote).foregroundStyle(.secondary) }
                }
                if !external, let efforts = displayedModel?.reasoningEfforts, !efforts.isEmpty {
                    Section("推理强度") {
                        ReasoningChips(choices: efforts, selection: reasoning.nilIfEmpty ?? displayedModel?.defaultReasoningEffort) { reasoning = $0 }
                    }
                }
                if external {
                    Section("外部 Agent 选项") {
                        if let optionsError {
                            Text(optionsError).foregroundStyle(.red)
                            Button("重新读取选项") { optionsReload += 1 }
                            if !selections.isEmpty || !modelID.isEmpty {
                                Button("清除已选外部选项") { modelID = ""; selections = [] }
                            }
                        } else if optionsProbe != probe {
                            ProgressView("正在读取外部选项")
                        } else if optionGroups.isEmpty {
                            Text("此 Agent 没有额外选项").foregroundStyle(.secondary)
                        }
                        ForEach(optionsProbe == probe ? optionGroups : [], id: \.id) { group in
                            Picker(group.label, selection: Binding(get: {
                                selections.first { $0.id == group.id && $0.kind == group.kind }?.value ?? group.currentValue
                            }, set: { value in
                                selections.removeAll { $0.id == group.id && $0.kind == group.kind }
                                selections.append(.init(kind: group.kind, id: group.id, value: value))
                            })) {
                                ForEach(group.options ?? [], id: \.value) { Text($0.label).tag($0.value) }
                            }.accessibilityIdentifier("new-option-\(group.id)")
                        }
                    }
                }
            }
            .listStyle(.insetGrouped)
            .contentMargins(.top, 16, for: .scrollContent)
            .listSectionSpacing(16)
            .navigationTitle("模型与选项").navigationBarTitleDisplayMode(.inline)
            .toolbar { ToolbarItem(placement: .confirmationAction) { Button("完成") { showsModelOptions = false } } }
        }
    }

    private func key(_ model: ModelRef) -> String { "\(model.providerID)/\(model.modelID)" }

    private func loadCatalog(preservingSelection: Bool = false) async {
        catalogError = nil
        do {
            async let catalog = connection.call(RuntimeMethods.agentList, EmptyParams())
            async let executors = connection.call(RuntimeMethods.executorList, ListExecutorsParams())
            let (agentsResult, executorResult) = try await (catalog, executors)
            try Task.checkCancellation()
            agents = agentsResult.agents ?? []
            let preset = forkDraft.map { ConversationEnvironment(agentName: $0.source.agentName,
                 executorID: $0.source.workspaceExecutorID, directory: $0.source.workspaceDirectory) }
                 ?? library.newConversationEnvironment(for: serverID)
            let executorSettings = preset.map { environment in
                ExecutorSettings(defaultExecutorID: environment.executorID,
                    workspaceDirectories: environment.directory.map { [environment.executorID: $0] })
            }
            if preservingSelection, !location.executors.isEmpty {
                location.updateExecutors(executorResult.executors ?? [])
            } else {
                location = WorkLocation(executors: executorResult.executors ?? [], current: executorSettings,
                    recent: library.pages[ServerListKey(profileID: profileID, filter: .init())]?.rows ?? [])
            }
            if !preservingSelection || !agents.contains(where: { $0.name == agentName }) {
                agentName = agents.first { $0.name == preset?.agentName }?.name ??
                    agents.first { $0.name == "default" }?.name ?? agents.first?.name ?? ""
            }
            if agentName.isEmpty || location.executorID.isEmpty { catalogError = "服务器未提供可用的 Agent 或执行环境。" }
        } catch {
            if !Task.isCancelled { catalogError = error.localizedDescription }
        }
    }

    private func loadModels(_ requested: ModelScope, clearInvalidSelection: Bool = false) async {
        guard !requested.agent.isEmpty, !requested.executor.isEmpty else { return }
        if !requested.cwd.isEmpty, location.confirmedDirectory == nil {
            try? await Task.sleep(for: .milliseconds(250))
        }
        guard !Task.isCancelled, scope == requested else { return }
        modelError = nil
        do {
            let loaded = try await connection.call(RuntimeMethods.modelList,
                ListModelsParams(agentName: requested.agent, executorID: requested.executor, cwd: requested.cwd.nilIfEmpty))
            if !Task.isCancelled, scope == requested {
                models = loaded; modelScope = requested
                if clearInvalidSelection && !external && !modelID.isEmpty && selectedModel == nil { modelID = "" }
            }
        } catch {
            if !Task.isCancelled, scope == requested { models = nil; modelScope = requested; modelError = error.localizedDescription }
        }
    }

    private func loadOptions(_ requested: OptionsProbe) async {
        guard external, !requested.scope.executor.isEmpty else { return }
        if location.confirmedDirectory == nil { try? await Task.sleep(for: .milliseconds(250)) }
        guard !Task.isCancelled, probe == requested else { return }
        let chosen = selections
        let externalModel = modelID.isEmpty ? nil : externalModelID
        optionsError = nil
        do {
            var directory = location.confirmedDirectory
            if directory == nil, !requested.scope.cwd.isEmpty {
                directory = try await connection.call(RuntimeMethods.executorResolveDirectory,
                    ResolveDirectoryParams(executorID: requested.scope.executor, directory: requested.scope.cwd,
                        baseDirectory: location.baseDirectory)).workspaceDirectory
                try Task.checkCancellation()
            }
            let loaded = try await connection.call(RuntimeMethods.agentGetOptions,
                AgentOptionsRequest(agentName: requested.scope.agent, executorID: requested.scope.executor,
                    cwd: directory,
                    selections: externalModel.map { [.init(kind: "model", value: $0)] + chosen } ?? chosen,
                    refresh: requested.reload > 0 ? true : nil))
            if !Task.isCancelled, probe == requested {
                let groups = [loaded.mode, loaded.thought].compactMap { $0 } + (loaded.others ?? [])
                guard chosen.allSatisfy({ choice in
                    groups.contains { group in
                        group.id == choice.id && group.kind == choice.kind && (group.options ?? []).contains { $0.value == choice.value }
                    }
                }) else {
                    optionsError = "此环境不支持之前选择的外部选项。请清除已选项后重试。"
                    return
                }
                options = loaded; optionsProbe = requested; probedDirectory = directory
            }
        } catch {
            if !Task.isCancelled, probe == requested {
                optionsError = error.localizedDescription
            }
        }
    }

    // 创建对话并提交首条，或重试已保存的原消息。
    private func submitFirstInput(_ sending: ComposerDraft?) async throws {
        guard !sendInProgress else { return }
        sendInProgress = true
        firstSubmissionError = nil
        defer { sendInProgress = false }
        do {
            // 1. 确认创建选项，创建一次对话并把原消息与下一条草稿分开。
            if let sending, draft.firstSubmission == nil {
                let executorID = location.executorID
                let directory: String?
                if let confirmed = location.confirmedDirectory { directory = confirmed }
                else if external, optionsProbe == probe, let probedDirectory { directory = probedDirectory }
                else if !location.directoryInput.isEmpty {
                    directory = try await connection.call(RuntimeMethods.executorResolveDirectory,
                        ResolveDirectoryParams(executorID: executorID, directory: location.directoryInput,
                            baseDirectory: location.baseDirectory)).workspaceDirectory
                } else { directory = nil }
                let ref = external ? ModelRef(providerID: agentName, modelID: modelID.isEmpty ? "default" : externalModelID) :
                    (selectedModel ?? (reasoning.isEmpty ? nil : displayedModel))?.ref
                let settings = ExecutorSettings(defaultExecutorID: executorID, workspaceDirectories: directory.map { [executorID: $0] })
                let model = ref.map { ModelSelection(ref: $0, reasoningEffort: external ? nil : reasoning.nilIfEmpty) }
                let initialOptions = selections.isEmpty || !external ? nil : selections
                let result: ConversationResult
                if let forkDraft {
                    result = try await connection.call(RuntimeMethods.conversationFork,
                        ForkConversationParams(sourceSessionID: forkDraft.source.sessionID, conversationID: forkDraft.source.conversationID,
                            beforeTurnID: forkDraft.beforeTurnID, agentName: agentName, initialOptions: initialOptions,
                            model: model, executorSettings: settings))
                } else {
                    result = try await connection.call(RuntimeMethods.conversationCreate,
                        CreateConversationParams(initialOptions: initialOptions, agentName: agentName, model: model, executorSettings: settings))
                }
                let submission = FirstSubmission(conversation: result.conversation, executorID: executorID, agentName: agentName,
                    inputID: UUID().uuidString.lowercased(), originalText: sending.text, originalAttachments: sending.attachments)
                draft.firstSubmission = submission
                draft.removeSent(sending)
                try draftKey.saveFirstSubmission(submission)
                try draftKey.saveText(draft)
                try draftKey.saveAttachments(draft.attachments)
            }
            guard var submission = draft.firstSubmission else { return }

            // 2. 上传原附件；同一输入 ID 只发送同一份内容。
            let conversationID = submission.conversation.id
            let executorID = submission.executorID
            if submission.outgoing == nil {
                let origin = ComposerDraft(text: submission.originalText ?? "", attachments: submission.originalAttachments ?? [])
                submission.outgoing = try await origin.outgoing(upload: { file in
                    try await uploadConversationAttachment(file, connection: connection,
                        conversationID: conversationID, executorID: executorID)
                }) { id, ref in
                    var pending = ComposerDraft(attachments: draft.firstSubmission?.originalAttachments ?? [])
                    pending.recordUpload(id, ref: ref)
                    draft.firstSubmission?.originalAttachments = pending.attachments
                    try? draftKey.saveFirstSubmission(draft.firstSubmission)
                }
                submission.originalText = nil
                submission.originalAttachments = nil
                try draftKey.saveFirstSubmission(submission)
                draft.firstSubmission = submission
            }
            _ = try await connection.call(RuntimeMethods.conversationSubmitInput,
                SubmitInputParams(conversationID: conversationID, inputID: submission.inputID, mode: .normal,
                    content: submission.outgoing?.map(Optional.some)))
            // 3. 迁移下一条草稿并打开已创建的对话。
            try finishFirstSubmission(submission)
        } catch {
            if draft.firstSubmission != nil { firstSubmissionError = error.localizedDescription }
            else { throw error }
        }
    }

    private func finishFirstSubmission(_ submission: FirstSubmission) throws {
        let conversation = submission.conversation
        let conversationDraftKey = ComposerDraftKey(serverID: serverID, conversationID: conversation.id)
        try conversationDraftKey.saveAttachments(draft.attachments)
        try conversationDraftKey.saveText(draft)
        try draftKey.saveFirstSubmission(nil)
        try draftKey.saveAttachments([])
        try draftKey.saveText(ComposerDraft())
        draft = ComposerDraft()
        onCreated(ConversationRoute(serverID: serverID, profileID: profileID, conversationID: conversation.id,
            sessionID: conversation.rootSessionID, executorID: submission.executorID, title: conversation.title ?? "",
            workspaceExecutorID: submission.executorID, workspaceDirectory: conversation.executorSettings.workspaceDirectories?[submission.executorID],
            agentName: submission.agentName))
    }

    private struct ModelScope: Hashable {
        let agent: String
        let executor: String
        let cwd: String
    }

    private struct OptionsProbe: Hashable {
        let scope: ModelScope
        let model: String
        let selections: [String]
        let reload: Int
    }
}

private extension String {
    var nilIfEmpty: String? { isEmpty ? nil : self }
}

@MainActor private func serverMenu(_ library: ServerLibrary) -> some View {
    Menu {
        ForEach(library.profiles) { profile in
            Button { library.select(profile.id) } label: {
                if profile.id == library.selectedProfileID { Label(profile.displayName, systemImage: "checkmark") }
                else { Text(profile.displayName) }
            }
        }
    } label: {
        EnvironmentPill(icon: "server.rack", title: library.profiles.first { $0.id == library.selectedProfileID }?.displayName ?? "服务器")
    }.accessibilityLabel("服务器").accessibilityIdentifier("new-server")
}

private struct EnvironmentPill: View {
    let icon: String
    let title: String
    var chevron = "chevron.up.chevron.down"

    var body: some View {
        HStack(spacing: 5) {
            Image(systemName: icon).font(.system(size: 11)).foregroundStyle(.secondary)
            Text(title).font(.system(size: 13)).lineLimit(1)
            Image(systemName: chevron).font(.system(size: 9, weight: .semibold)).foregroundStyle(.secondary)
        }.foregroundStyle(.primary).padding(.horizontal, 10).frame(height: 32).background(AppTheme.selection, in: Capsule()).frame(minHeight: 44).contentShape(Rectangle())
    }
}

private struct ImportExternalSession: View {
    let connection: RuntimeConnection
    let agentName: String
    let executorID: String
    let directory: String?
    let onImported: (Conversation) -> Void
    @Environment(\.dismiss) private var dismiss
    @State private var search = ""
    @State private var rows: [ExternalSessionInfo] = []
    @State private var cursor: String?
    @State private var selection: String?
    @State private var preview: ExternalSessionPreview?
    @State private var manualID = ""
    @State private var listError: String?
    @State private var previewError: String?
    @State private var importError: String?
    @State private var loading = false
    @State private var importing = false

    private var selectedRow: ExternalSessionInfo? { rows.first { $0.sessionID == selection } }
    private var sessionID: String? { listError == nil ? selection : manualID.trimmingCharacters(in: .whitespacesAndNewlines).nilIfEmpty }

    var body: some View {
        NavigationStack {
            List {
                Section {
                    if let listError {
                        VStack(alignment: .leading, spacing: 4) {
                            Text("外部会话 ID").font(.footnote).foregroundStyle(.secondary)
                            TextField("输入会话 ID", text: $manualID).autocorrectionDisabled().textInputAutocapitalization(.never)
                                .accessibilityLabel("外部会话 ID")
                        }
                        Label(listError, systemImage: "exclamationmark.circle").font(.footnote).foregroundStyle(.secondary)
                    } else {
                        TextField("搜索外部会话", text: $search).autocorrectionDisabled().submitLabel(.search)
                        ForEach(rows, id: \.sessionID) { row in
                            VStack(alignment: .leading, spacing: 4) {
                                Button { selection = selection == row.sessionID ? nil : row.sessionID } label: {
                                    VStack(alignment: .leading, spacing: 4) {
                                        ModelChoiceRow(title: row.title.nilIfEmpty ?? "未命名会话 \(row.sessionID.prefix(8))", isSelected: selection == row.sessionID)
                                        Text(row.cwd).font(.caption).foregroundStyle(.secondary).lineLimit(1).truncationMode(.middle)
                                    }.frame(minHeight: 44).contentShape(Rectangle())
                                }.buttonStyle(.plain)
                                if selection == row.sessionID {
                                    if let preview {
                                        VStack(alignment: .leading, spacing: 6) {
                                            Text(preview.firstUserMessage)
                                            if preview.lastUserMessage != preview.firstUserMessage { Text(preview.lastUserMessage) }
                                        }.font(.footnote).foregroundStyle(.secondary).lineLimit(4)
                                    } else if let previewError { Text(previewError).font(.footnote).foregroundStyle(.secondary) }
                                    else { ProgressView("正在加载预览") }
                                }
                            }
                        }
                        if loading { ProgressView("正在读取外部会话") }
                        else if let cursor { Button("加载更多") { Task { await load(after: cursor) } } }
                        else if rows.isEmpty { Text("没有匹配的外部会话").foregroundStyle(.secondary) }
                    }
                } header: { Label(agentName, systemImage: "sparkles") }
                if let importError { Text(importError).foregroundStyle(.red) }
            }
            .navigationTitle("导入会话").navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button("取消") { dismiss() }.disabled(importing) }
                ToolbarItem(placement: .confirmationAction) {
                    Button("导入") { if let sessionID { Task { await importSession(sessionID) } } }.disabled(sessionID == nil || importing)
                }
            }
            .interactiveDismissDisabled(importing)
            .task(id: search) {
                selection = nil
                if !search.isEmpty { try? await Task.sleep(for: .milliseconds(250)) }
                if !Task.isCancelled { await load(after: nil) }
            }
            .task(id: selection) {
                preview = nil; previewError = nil
                guard let row = selectedRow else { return }
                do {
                    let result = try await connection.call(RuntimeMethods.agentPreviewSession, .init(agentName: agentName,
                        executorID: executorID, cwd: row.cwd.nilIfEmpty ?? directory, externalSessionID: row.sessionID))
                    if !Task.isCancelled { preview = result }
                } catch { if !Task.isCancelled { previewError = error.localizedDescription } }
            }
        }.tint(.primary)
    }

    private func load(after pageCursor: String?) async {
        loading = true
        let query = search
        defer { if query == search { loading = false } }
        do {
            let page = try await connection.call(RuntimeMethods.agentListSessions, .init(agentName: agentName,
                executorID: executorID, cwd: directory, query: query.nilIfEmpty, cursor: pageCursor))
            guard !Task.isCancelled, query == search else { return }
            var seen = Set(pageCursor == nil ? [] : rows.map(\.sessionID))
            let next = (page.sessions ?? []).filter { seen.insert($0.sessionID).inserted }
            rows = ((pageCursor == nil ? [] : rows) + next).sorted { $0.updatedAt > $1.updatedAt }
            cursor = page.nextCursor?.nilIfEmpty
        } catch { if !Task.isCancelled && query == search { listError = error.localizedDescription } }
    }

    private func importSession(_ sessionID: String) async {
        importing = true; importError = nil
        defer { importing = false }
        do {
            let row = selectedRow
            let result = try await connection.call(RuntimeMethods.sessionImport, .init(agentName: agentName,
                executorID: executorID, cwd: row?.cwd.nilIfEmpty ?? directory, externalSessionID: sessionID, title: row?.title.nilIfEmpty))
            dismiss()
            onImported(result.conversation)
        } catch { importError = error.localizedDescription }
    }
}
