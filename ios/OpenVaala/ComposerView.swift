import PhotosUI
import RuntimeClient
import RuntimeProtocol
import SwiftUI
import UniformTypeIdentifiers

struct ComposerView: View {
    enum Target {
        case conversation(ConversationSync, ConversationScreen?, SessionID, String)
        case first(canSend: Bool, draft: Binding<ComposerDraft>, send: @MainActor (ComposerDraft) async throws -> Void)
    }
    struct FirstModel {
        let name: String
        let effort: String?
        let isAvailable: Bool
        let open: () -> Void
    }
    let target: Target
    let draftKey: ComposerDraftKey
    var connection: RuntimeConnection? = nil
    var firstModel: FirstModel? = nil
    var controlsOnly = false
    var firstSkillTarget: ListSkillsParams? = nil
    var onSideConversation: (@MainActor (String) async throws -> Void)? = nil
    var canPersistDraft: (() -> Bool)? = nil
    var onFocusChanged: ((Bool) -> Void)? = nil
    @Environment(\.dynamicTypeSize) private var dynamicTypeSize

    @State private var showsSessionOptions = false
    @State private var showsContext = false
    @State private var sessionModelCatalog: ModelList?
    @State private var sessionModelCatalogError: String?
    @State private var conversationDraft = ComposerDraft()
    @State private var photoSelection: [PhotosPickerItem] = []
    @State private var showsPhotos = false
    @State private var showsFiles = false
    @State private var isSending = false
    @State private var importTask: Task<Void, Never>?
    private var isImporting: Bool { importTask != nil }
    @State private var error: String?
    @State private var didLoad = false
    @FocusState private var focused: Bool
    @Environment(\.scenePhase) private var scenePhase
    @State private var loadedSkills: [SkillInfo]?
    @State private var slashDismissedText: String?
    @State private var slashError: String?
    @State private var slashReload = 0
    @State private var textSave: Task<Void, Never>?

    private var ready: Bool {
        switch target {
        case .conversation(_, let screen, _, _): screen?.state == .synced && screen?.isRestoring == false && screen?.restoreError == nil
        case .first(let canSend, _, _): canSend
        }
    }
    private var draftBinding: Binding<ComposerDraft> {
        if case .first(_, let draft, _) = target { return draft }
        return $conversationDraft
    }
    private var draft: ComposerDraft {
        get { draftBinding.wrappedValue }
        nonmutating set { draftBinding.wrappedValue = newValue }
    }
    private var canSubmitDraft: Bool { draft.hasInput && draft.firstSubmission == nil }
    private var activeTurn: TurnID? {
        guard case .conversation(_, let screen, let sessionID, _) = target else { return nil }
        if let turn = screen?.sessions[sessionID]?.activeTurnID, screen?.turns[turn]?.status == .running { return turn }
        return screen?.turns.first(where: { $0.value.status == .running })?.key
    }
    private var supportsSteer: Bool {
        guard case .conversation(_, let screen, let sessionID, _) = target else { return false }
        return screen?.sessions[sessionID]?.session.external == nil || screen?.externalCapabilities?.supportsSteer == true
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            if controlsOnly {
                sessionControls.padding(.horizontal, 10).padding(.vertical, 4)
                    .modifier(ComposerCardSurface(radius: 24))
            } else {
            if case .conversation(let sync, let screen, _, _) = target,
               let pending = screen?.pendingInputs, !(pending.inputs ?? []).isEmpty {
                PendingInputsView(sync: sync, pending: pending, activeTurn: activeTurn, supportsSteer: supportsSteer,
                                  ready: ready && !isSending, onRetrieve: retrieve, onError: { error = $0 })
            }
            if let error {
                HStack(alignment: .top) {
                    Label(error, systemImage: "exclamationmark.circle").font(.footnote)
                    Spacer(minLength: 0)
                    Button("关闭提示", systemImage: "xmark") { self.error = nil }.labelStyle(.iconOnly)
                }.foregroundStyle(.red)
            }
            if focused && ready, let prefix = slashCommandPrefix(draft.text), slashDismissedText != draft.text {
                slashSuggestions(prefix)
            }
            editorCard
            }
        }
        .padding(.horizontal, 12).padding(.bottom, 8)
        .background(alignment: .top) {
            VStack(spacing: 0) {
                LinearGradient(colors: [AppTheme.canvas.opacity(0), AppTheme.canvas], startPoint: .top, endPoint: .bottom)
                    .frame(height: 16)
                AppTheme.canvas
            }.padding(.top, -16).ignoresSafeArea(edges: .bottom).allowsHitTesting(false)
        }
        .task {
            if !didLoad {
                if !controlsOnly, case .conversation = target { conversationDraft = draftKey.load() }
                didLoad = true
            }
        }
        .task(id: sessionModelRequestID) {
            guard let request = sessionModelRequestID, let connection else { return }
            sessionModelCatalogError = nil
            do {
                let catalog = try await connection.call(RuntimeMethods.modelList, ListModelsParams(
                    agentName: request.agent, conversationID: request.conversation, sessionID: request.session))
                if !Task.isCancelled { sessionModelCatalog = catalog }
            } catch {
                if !Task.isCancelled { sessionModelCatalogError = error.localizedDescription }
            }
        }
        .task(id: shouldLoadSkills ? [slashReload, firstSkillTarget?.agentName?.hashValue ?? 0, firstSkillTarget?.executorSettings?.workspaceDirectories?.hashValue ?? 0] : []) {
            guard shouldLoadSkills, let connection, let params = skillTarget else { return }
            loadedSkills = nil; slashError = nil
            do {
                let result = try await connection.call(RuntimeMethods.skillList, params)
                if !Task.isCancelled { loadedSkills = result ?? [] }
            } catch { if !Task.isCancelled { slashError = error.localizedDescription } }
        }
        .onDisappear {
            importTask?.cancel(); importTask = nil
            textSave?.cancel(); persistText()
        }
        .onChange(of: draftKey) { _, _ in
            importTask?.cancel(); importTask = nil
        }
        .onChange(of: scenePhase) { _, phase in
            if phase == .background { textSave?.cancel(); persistText() }
        }
        .photosPicker(isPresented: $showsPhotos, selection: $photoSelection, matching: .images)
        .onChange(of: photoSelection) { _, items in
            if !items.isEmpty {
                photoSelection = []
                importAttachments(.photos(items))
            }
        }
        .fileImporter(isPresented: $showsFiles, allowedContentTypes: [.data, .item], allowsMultipleSelection: true) { result in
            importAttachments(.files(result))
        }
    }

    private struct SessionModelRequest: Equatable {
        let agent: String
        let conversation: ConversationID
        let session: SessionID
    }

    private var sessionModelRequestID: SessionModelRequest? {
        guard ready, case .conversation(_, let screen?, let sessionID, _) = target,
              let session = screen.sessions[sessionID]?.session, session.external == nil else { return nil }
        return SessionModelRequest(agent: session.agentName, conversation: screen.conversationID, session: sessionID)
    }

    private var editorCard: some View {
        VStack(alignment: .leading, spacing: 8) {
            if !draft.attachments.isEmpty { attachments }
            TextField(draft.firstSubmission == nil ? "输入消息" : "下一条消息草稿", text: draftBinding.text, axis: .vertical)
                .font(.body).lineLimit(1...6).focused($focused)
                .onChange(of: focused) { _, isFocused in onFocusChanged?(isFocused) }
                .padding(.horizontal, 4).padding(.vertical, 3)
                .accessibilityIdentifier("composer-text")
                .onChange(of: draft.text) { _, _ in
                    textSave?.cancel()
                    textSave = Task {
                        do { try await Task.sleep(for: .milliseconds(350)) } catch { return }
                        persistText()
                    }
                }
            HStack(spacing: 6) {
                attachmentMenu
                if case .conversation = target { sessionControls }
                else if let firstModel {
                    Button(action: firstModel.open) { modelPill(firstModel.name, effort: firstModel.effort) }
                        .buttonStyle(.plain).accessibilityIdentifier("first-model-controls").disabled(!firstModel.isAvailable)
                    Spacer(minLength: 0)
                } else { Spacer(minLength: 0) }
                sendControls
            }.frame(minHeight: 44)
        }
        .padding(10)
        .modifier(ComposerCardSurface(radius: 27))
    }

    @ViewBuilder private var sessionControls: some View {
        if case .conversation(_, let screen?, let sessionID, _) = target,
           let info = screen.sessions[sessionID], let connection {
            let params = SessionParams(conversationID: screen.conversationID, sessionID: sessionID)
            HStack(spacing: 6) {
                Button { showsSessionOptions = true } label: {
                    modelPill(sessionModelName(info, external: screen.externalOptions),
                        effort: sessionReasoningEffort(info, external: screen.externalOptions))
                }.buttonStyle(.plain).accessibilityIdentifier("session-model-controls")
                    .disabled(!ready || info.session.detachedConversationID != nil)
                    .sheet(isPresented: $showsSessionOptions) {
                        ComposerSessionOptions(connection: connection, params: params, info: info, options: screen.externalOptions,
                            catalog: sessionModelCatalog, catalogError: sessionModelCatalogError)
                        .presentationDetents([.medium, .large]).presentationBackground(AppTheme.sheet)
                    }
                Spacer(minLength: 0)
                contextButton(info.context)
                    .popover(isPresented: $showsContext, arrowEdge: .bottom) {
                        ComposerContext(connection: connection, params: params, fallback: info.context,
                            canCompact: !controlsOnly, isReady: ready && info.activeTurnID == nil)
                            .presentationCompactAdaptation(dynamicTypeSize.isAccessibilitySize ? .sheet : .popover)
                            .presentationDetents([.medium, .large]).presentationBackground(AppTheme.sheet)
                    }
            }.frame(minHeight: 44)
        } else { Spacer(minLength: 0) }
    }

    private var skillTarget: ListSkillsParams? {
        if case .conversation(_, let screen?, let sessionID, _) = target {
            if screen.sessions[sessionID]?.session.external != nil { return nil }
            return .init(conversationID: screen.conversationID)
        }
        return firstSkillTarget
    }

    private var shouldLoadSkills: Bool {
        !controlsOnly && focused && ready && slashCommandPrefix(draft.text) != nil && skillTarget != nil
    }

    private func slashSuggestions(_ prefix: String) -> some View {
        let commands: [ExternalCommand]
        if case .conversation(_, let screen?, let sessionID, _) = target, screen.sessions[sessionID]?.session.external != nil {
            commands = screen.externalCommands ?? []
        } else {
            commands = (loadedSkills ?? []).map { .init(name: $0.name, description: $0.description) }
        }
        let existing = commands.filter { $0.name.trimmingCharacters(in: CharacterSet(charactersIn: "/")).lowercased().hasPrefix(prefix.lowercased()) }
        let builtIn: [ExternalCommand] = onSideConversation != nil && "btw".hasPrefix(prefix)
            ? [.init(name: "btw", description: "带着当前对话的问题，另开一个旁支")] : []
        let matches = builtIn + existing.filter { builtIn.isEmpty || $0.name.trimmingPrefix("/") != "btw" }
        return Group {
            if !matches.isEmpty || shouldLoadSkills && loadedSkills == nil {
                ScrollView {
                    VStack(alignment: .leading, spacing: 0) {
                        if let slashError, shouldLoadSkills, matches.isEmpty {
                            Button("重试读取命令", systemImage: "arrow.clockwise") { slashReload += 1 }
                                .frame(minHeight: 44).accessibilityHint(slashError)
                        } else if matches.isEmpty { ProgressView("正在读取命令").frame(minHeight: 44) }
                        ForEach(Array(matches.enumerated()), id: \.offset) { _, command in
                            let name = "/" + command.name.trimmingCharacters(in: CharacterSet(charactersIn: "/"))
                            Button {
                                draft.text = name + " "
                                slashDismissedText = draft.text
                            } label: {
                                HStack(spacing: 10) {
                                    Text(name).font(.footnote.weight(.semibold)).lineLimit(1)
                                    if let detail = command.description ?? command.inputHint {
                                        Text(detail).font(.caption).foregroundStyle(.secondary).lineLimit(1)
                                    }
                                    Spacer(minLength: 0)
                                    Image(systemName: "return").font(.caption2).foregroundStyle(.secondary)
                                }.frame(minHeight: 44).contentShape(Rectangle())
                            }.buttonStyle(.plain)
                        }
                    }.padding(.horizontal, 12)
                }.scrollBounceBehavior(.basedOnSize).frame(height: 44 * CGFloat(max(1, min(matches.count, 3))))
                    .modifier(ComposerCardSurface(radius: 14))
                    .accessibilityIdentifier("slash-command-suggestions")
            }
        }
    }

    private var attachmentMenu: some View {
        Menu {
            Button("照片", systemImage: "photo.on.rectangle") { showsPhotos = true }
            Button("文件", systemImage: "doc") { showsFiles = true }
            if UIPasteboard.general.hasImages {
                Button("粘贴图片", systemImage: "doc.on.clipboard") {
                    importAttachments(.pasteboard)
                }
            }
            #if DEBUG
            if ProcessInfo.processInfo.environment["OPENVAALA_COMPOSER_FIXTURE"] == "1" {
                Button("添加样例附件") { addFixtureAttachments() }
            }
            #endif
        } label: {
            Image(systemName: "plus").font(.system(size: 17, weight: .medium)).foregroundStyle(.primary)
                .frame(width: 34, height: 34).background(AppTheme.quietFill, in: Circle())
                .frame(width: 44, height: 44).contentShape(Rectangle())
        }.accessibilityLabel("添加附件").disabled(isImporting)
    }

    @ViewBuilder private var sendControls: some View {
        if case .conversation(let sync, _, _, _) = target, activeTurn != nil {
            Button { Task { await stopTurn(sync) } } label: {
                if ready && canSubmitDraft {
                    Image(systemName: "stop.fill").font(.system(size: 12, weight: .semibold)).foregroundStyle(.primary)
                        .frame(width: 34, height: 34).background(AppTheme.selection, in: Circle())
                        .frame(width: 44, height: 44).contentShape(Rectangle())
                } else { actionCircle("stop.fill", enabled: ready, size: 12) }
            }.buttonStyle(.plain).accessibilityLabel("中断本轮").disabled(!ready)
        }
        if isSending || isImporting {
            ProgressView().frame(width: 44, height: 44)
        } else if onSideConversation != nil, SideConversation.question(in: draft.text) != nil {
            Button { Task { await send(.normal) } } label: { actionCircle("arrow.up", enabled: ready) }
                .buttonStyle(.plain).accessibilityLabel("打开旁支").disabled(!ready)
        } else if activeTurn != nil {
            if canSubmitDraft {
                Menu {
                    if supportsSteer {
                        Button("补充到当前轮", systemImage: "arrow.turn.down.right") { Task { await send(.steer) } }
                    }
                    Button("排队等待", systemImage: "clock") { Task { await send(.normal) } }
                } label: { actionCircle("arrow.up", enabled: ready) }
                .accessibilityLabel("发送选项").disabled(!ready)
            }
        } else {
            Button { Task { await send(.normal) } } label: { actionCircle("arrow.up", enabled: ready && canSubmitDraft) }
                .buttonStyle(.plain).accessibilityLabel("发送").disabled(!ready || !canSubmitDraft)
        }
    }

    private func actionCircle(_ symbol: String, enabled: Bool, size: CGFloat = 16) -> some View {
        Image(systemName: symbol).font(.system(size: size, weight: .semibold))
            .foregroundStyle(enabled ? AppTheme.actionInk : AppTheme.disabledInk)
            .frame(width: 34, height: 34)
            .background(enabled ? AppTheme.actionFill : AppTheme.quietFill, in: Circle())
            .frame(width: 44, height: 44).contentShape(Rectangle())
    }

    private func modelPill(_ name: String, effort: String?) -> some View {
        HStack(spacing: 4) {
            Text(name).font(.system(size: 13, weight: .medium)).foregroundStyle(.primary).lineLimit(1)
            if let effort, !effort.isEmpty {
                Text(effort).font(.system(size: 12)).foregroundStyle(.secondary).lineLimit(1)
            }
            Image(systemName: "chevron.down").font(.system(size: 8, weight: .semibold)).foregroundStyle(.secondary)
        }.padding(.horizontal, 10).frame(height: 32).background(AppTheme.quietFill, in: Capsule()).frame(minHeight: 44).contentShape(Rectangle())
    }

    private func sessionModelName(_ info: SessionRuntimeInfo, external: ExternalOptions?) -> String {
        if let model = external?.model {
            return model.options?.first { $0.value == model.currentValue }?.label ?? model.currentValue
        }
        if info.session.external != nil { return info.session.agentName }
        if let ref = info.session.model?.ref ?? sessionModelCatalog?.agentDefaultModel {
            if let model = sessionModelDefinition(info), !model.displayName.isEmpty { return model.displayName }
            return ref.modelID
        }
        return "默认模型"
    }

    private func sessionModelDefinition(_ info: SessionRuntimeInfo) -> ModelDefinition? {
        guard let ref = info.session.model?.ref ?? sessionModelCatalog?.agentDefaultModel else { return nil }
        return sessionModelCatalog?.models?.compactMap { $0 }.first {
            $0.ref.providerID == ref.providerID && $0.ref.modelID == ref.modelID
        }
    }

    private func sessionReasoningEffort(_ info: SessionRuntimeInfo, external: ExternalOptions?) -> String? {
        if let thought = external?.thought {
            return thought.options?.first { $0.value == thought.currentValue }?.label ?? thought.currentValue
        }
        let requested = info.session.model?.reasoningEffort
        guard let model = sessionModelDefinition(info) else { return requested }
        if let requested, model.reasoningEfforts?.contains(requested) == true { return requested }
        return model.defaultReasoningEffort
    }

    private func contextButton(_ usage: ContextUsage) -> some View {
        let ratio = contextRatio(usage)
        return Button { showsContext = true } label: {
            ZStack {
                if let ratio {
                    Circle().stroke(AppTheme.selection, lineWidth: 2)
                    Circle().trim(from: 0, to: min(1, max(0, ratio)))
                        .stroke(ratio >= 0.9 ? Color.red : ratio >= 0.7 ? Color.orange : Color.primary,
                            style: StrokeStyle(lineWidth: 2, lineCap: .round)).rotationEffect(.degrees(-90))
                } else {
                    Circle().stroke(.secondary.opacity(0.56), style: StrokeStyle(lineWidth: 2, lineCap: .round, dash: [1.9, 3.3]))
                }
            }.frame(width: 18, height: 18).frame(width: 44, height: 44).contentShape(Rectangle())
        }.buttonStyle(.plain).accessibilityLabel("上下文占用").accessibilityValue(contextSummary(usage))
            .accessibilityIdentifier("session-context")
    }

    private var attachments: some View {
        ScrollView(.horizontal) {
            HStack(spacing: 8) {
                ForEach(draft.attachments) { attachment in
                    ComposerAttachmentPreview(attachment: attachment) {
                        draft.attachments.removeAll { $0.id == attachment.id }
                        persistDraft()
                    }
                }
            }
        }.scrollIndicators(.hidden)
    }

    private func send(_ mode: SessionInputMode) async {
        guard ready, !isSending, !isImporting, canSubmitDraft else { return }
        isSending = true
        defer { isSending = false }
        error = nil
        do {
            if let onSideConversation, let question = SideConversation.question(in: draft.text) {
                let sending = draft
                try await onSideConversation(question)
                draft.removeSideCommand(sending.text)
                persistText()
                if draft.text.isEmpty { focused = false }
                return
            }
            switch target {
            case .conversation(let sync, let screen, let sessionID, let executorID):
                let inputID = draft.prepareInput()
                let sending = draft
                try draftKey.saveText(sending)
                let executor = screen?.sessions[sessionID]?.session.external?.executorID ?? executorID
                let outgoing = try await sending.outgoing(upload: { try await sync.uploadAttachment($0, executorID: executor) }) { id, ref in
                    draft.recordUpload(id, ref: ref); persistDraft()
                }
                try await sync.submit(outgoing, mode: mode, inputID: inputID)
                draft.removeSent(sending)
                persistDraft()
            case .first(_, _, let send):
                try await send(draft)
            }
            if draft.text.isEmpty { focused = false }
        } catch { self.error = error.localizedDescription }
    }

    private func retrieve(_ content: [Content]) {
        draft.append(content)
        persistDraft()
        focused = true
    }

    private func stopTurn(_ sync: ConversationSync) async {
        do { try await sync.interruptTurn() } catch { self.error = error.localizedDescription }
    }

    private enum AttachmentSource {
        case photos([PhotosPickerItem])
        case files(Result<[URL], any Error>)
        case pasteboard
    }

    // 读取本次选择的附件，离开或换稿时丢弃未完成的导入。
    private func importAttachments(_ source: AttachmentSource) {
        // 1. 同一时间只保留一个导入任务。
        importTask?.cancel()
        error = nil
        importTask = Task {
            defer { if !Task.isCancelled { importTask = nil } }
            do {
                var additions: [ComposerAttachment] = []
                switch source {
                case .photos(let items):
                    for (index, item) in items.enumerated() {
                        try Task.checkCancellation()
                        guard let data = try await item.loadTransferable(type: Data.self) else { throw AttachmentError.unreadable }
                        additions.append(try await ComposerAttachment.prepareImage(data, name: "照片 \(index + 1)"))
                    }
                case .files(let selection):
                    for url in try selection.get() {
                        try Task.checkCancellation()
                        additions.append(try await ComposerAttachment.readFile(url))
                    }
                case .pasteboard:
                    let pasteboard = UIPasteboard.general
                    let type = pasteboard.types.first { UTType($0)?.conforms(to: .image) == true }
                    let data: Data
                    if let type, let original = pasteboard.data(forPasteboardType: type) { data = original }
                    else if let image = pasteboard.image, let png = await Task.detached(operation: { image.pngData() }).value { data = png }
                    else { throw AttachmentError.unreadable }
                    additions.append(try await ComposerAttachment.prepareImage(data, name: "剪贴板图片"))
                }

                // 2. 回到原草稿后一次校验并保存全部附件。
                try Task.checkCancellation()
                try AttachmentFile.checkImageBudget((draft.attachments + additions).compactMap(\.content))
                draft.attachments += additions
                persistDraft()
            } catch {
                if !Task.isCancelled { self.error = error.localizedDescription }
            }
        }
    }

    private func persistText() {
        guard didLoad, !controlsOnly, canPersistDraft?() != false else { return }
        do { try draftKey.saveText(draft) } catch { self.error = "草稿未能保存：\(error.localizedDescription)" }
    }

    private func persistDraft() {
        guard didLoad, canPersistDraft?() != false else { return }
        do { try draftKey.saveAttachments(draft.attachments); try draftKey.saveText(draft) } catch { self.error = "草稿未能保存：\(error.localizedDescription)" }
    }

    #if DEBUG
    private func addFixtureAttachments() {
        draft.append([.image(ImageContent(dataURL: ToolCardFixture.image, alt: "示例图片"))])
        if let file = try? AttachmentFile(name: "notes.txt", mime: "text/plain", data: Data("notes".utf8)) {
            draft.attachments.append(ComposerAttachment(name: file.name, file: file))
        }
        persistDraft()
    }
    #endif
}

private struct ComposerCardSurface: ViewModifier {
    let radius: CGFloat
    @Environment(\.colorScheme) private var colorScheme

    func body(content: Self.Content) -> some View {
        let card = RoundedRectangle(cornerRadius: radius, style: .continuous)
        let isDark = colorScheme == .dark
        content
            .background {
                card.fill(isDark ? Color(uiColor: .secondarySystemBackground) : AppTheme.canvas)
                    .shadow(color: .black.opacity(isDark ? 0 : 0.08), radius: 12, y: 4)
            }
            .overlay { card.strokeBorder(isDark ? .white.opacity(0.10) : AppTheme.hairline, lineWidth: 0.5).allowsHitTesting(false) }
    }
}

// 输入栏的会话选项直接使用这个 Session 的目录及修改接口。
private struct ComposerSessionOptions: View {
    let connection: RuntimeConnection
    let params: SessionParams
    let info: SessionRuntimeInfo
    let options: ExternalOptions?
    @Environment(\.dismiss) private var dismiss
    let catalog: ModelList?
    let catalogError: String?
    @State private var error: String?
    @State private var saving = false
    @State private var selected: ModelSelection?

    var body: some View {
        NavigationStack {
            let models = (catalog?.models ?? []).compactMap { $0 }
            let active = selected?.ref ?? info.session.model?.ref ?? catalog?.agentDefaultModel
            let effort = selected == nil ? info.session.model?.reasoningEffort : selected?.reasoningEffort
            let definition = models.first { sameModel($0.ref, active) }
            List {
                if let error { Text(error).foregroundStyle(.red) }
                if info.session.external != nil {
                    let groups = [options?.model, options?.thought, options?.mode].compactMap { $0 } + (options?.others ?? [])
                    if groups.isEmpty { Text("没有可用选项").foregroundStyle(.secondary) }
                    ForEach(groups, id: \.id) { group in
                        Section(group.label) {
                            if group.options?.isEmpty != false { Text(group.currentValue) }
                            if group.kind == options?.thought?.kind, let choices = group.options, !choices.isEmpty {
                                ReasoningChips(choices: choices.map(\.value), selection: group.currentValue,
                                    label: { value in choices.first { $0.value == value }?.label ?? value }) { value in setOption(group, value: value) }
                            } else {
                                ForEach(group.options ?? [], id: \.value) { choice in
                                    Button { if choice.value != group.currentValue { setOption(group, value: choice.value) } } label: {
                                        ModelChoiceRow(title: choice.label, isSelected: choice.value == group.currentValue)
                                    }.buttonStyle(.plain)
                                }
                            }
                        }
                    }
                } else if catalog != nil {
                    Section("模型") {
                        ForEach(Array(models.enumerated()), id: \.offset) { _, model in
                            Button { if !sameModel(model.ref, active) { setModel(model.ref, effort: nil) } } label: {
                                ModelChoiceRow(title: model.displayName, isSelected: sameModel(model.ref, active))
                            }.buttonStyle(.plain)
                                .listRowInsets(EdgeInsets(top: 0, leading: 16, bottom: 0, trailing: 16))
                        }
                    }.listSectionSpacing(.compact)
                    if let active, let definition, let efforts = definition.reasoningEfforts, !efforts.isEmpty {
                        Section("推理强度") {
                            ReasoningChips(choices: efforts, selection: effort ?? definition.defaultReasoningEffort) {
                                setModel(active, effort: $0)
                            }
                        }
                    }
                } else if let catalogError { Text(catalogError).foregroundStyle(.secondary) }
                else if error == nil { ProgressView() }
            }
            .listStyle(.insetGrouped)
            .contentMargins(.top, 16, for: .scrollContent)
            .listSectionSpacing(16)
            .environment(\.defaultMinListRowHeight, 44)
            .disabled(saving)
            .navigationTitle("模型与选项").navigationBarTitleDisplayMode(.inline)
            .toolbar { ToolbarItem(placement: .confirmationAction) { Button("完成") { dismiss() } } }
        }
    }

    private func setOption(_ group: ExternalOptionGroup, value: String) {
        save {
            _ = try await connection.call(RuntimeMethods.sessionSetOption,
                SetSessionOptionParams(conversationID: params.conversationID, sessionID: params.sessionID,
                    kind: group.kind, id: group.id, value: value))
        }
    }

    private func sameModel(_ ref: ModelRef, _ active: ModelRef?) -> Bool {
        ref.providerID == active?.providerID && ref.modelID == active?.modelID
    }

    private func setModel(_ ref: ModelRef, effort: String?) {
        save {
            let result = try await connection.call(RuntimeMethods.sessionSetModel,
                SetSessionModelParams(conversationID: params.conversationID, sessionID: params.sessionID,
                    model: ModelSelection(ref: ref, reasoningEffort: effort)))
            selected = result.session.model
        }
    }

    private func save(_ apply: @escaping @MainActor () async throws -> Void) {
        saving = true
        error = nil
        Task {
            defer { saving = false }
            do { try await apply() } catch { self.error = error.localizedDescription }
        }
    }
}

private struct ComposerContext: View {
    let connection: RuntimeConnection
    let params: SessionParams
    let fallback: ContextUsage
    let canCompact: Bool
    let isReady: Bool
    @Environment(\.dynamicTypeSize) private var dynamicTypeSize
    @State private var usage: SessionContextUsage?
    @State private var error: String?
    @State private var refresh = 0
    @State private var compacting = false
    @State private var submitted = false

    var body: some View {
        let next = usage?.nextRequest ?? fallback
        let ratio = contextRatio(next)
        VStack(alignment: .leading, spacing: 11) {
            HStack(spacing: 8) {
                Text("上下文占用").font(.system(size: 14, weight: .semibold))
                Spacer(minLength: 0)
                Text(next.source == .actual ? "实测" : next.source == .estimated ? "估算" : "未知")
                    .font(.caption.weight(.medium)).foregroundStyle(.secondary)
                Button("刷新上下文", systemImage: "arrow.clockwise") { refresh += 1 }
                    .labelStyle(.iconOnly).buttonStyle(.plain).frame(width: 44, height: 44).contentShape(Rectangle())
            }
            if next.source == .unknown {
                HStack(spacing: 8) {
                    Circle().stroke(.secondary.opacity(0.58), style: StrokeStyle(lineWidth: 1.6, lineCap: .round, dash: [1.8, 2.8]))
                        .frame(width: 16, height: 16).accessibilityHidden(true)
                    Text("尚未测量").font(.system(size: 15, weight: .semibold)).foregroundStyle(.secondary)
                }
                Text("发出一轮消息后显示占用").font(.caption).foregroundStyle(.secondary)
            } else {
                Text(contextSummary(next)).font(.system(size: ratio == nil ? 15 : 26, weight: .semibold)).monospacedDigit()
                    .foregroundStyle(ratio.map { $0 >= 0.9 ? Color.red : $0 >= 0.7 ? Color.orange : Color.primary } ?? .secondary)
                if ratio != nil {
                    HStack(spacing: 5) {
                        Text("已用 \(compactTokenCount(next.tokens))")
                        Spacer(minLength: 8)
                        Text("窗口 \(compactTokenCount(next.window))")
                    }.font(.caption).foregroundStyle(.secondary).monospacedDigit()
                }
                if let usage {
                    VStack(spacing: 5) {
                        if usage.thresholdTokens > 0 { LabeledContent("压缩阈值", value: compactTokenCount(usage.thresholdTokens)) }
                        if usage.systemTokens > 0 { LabeledContent("系统提示", value: compactTokenCount(usage.systemTokens)) }
                        if usage.toolTokens > 0 { LabeledContent("工具定义", value: compactTokenCount(usage.toolTokens)) }
                    }.font(.caption).foregroundStyle(.secondary).monospacedDigit()
                }
            }
            if let last = usage?.lastRequest {
                Divider()
                VStack(alignment: .leading, spacing: 6) {
                    Text("最近一次请求").font(.footnote.weight(.semibold))
                    LabeledContent("模型", value: last.model.modelID)
                    LabeledContent("输入", value: last.usage.input.formatted())
                    LabeledContent("缓存读取", value: last.usage.cacheRead.formatted())
                    LabeledContent("输出", value: last.usage.output.formatted())
                }.font(.caption).monospacedDigit()
            }
            Divider()
            Button {
                compacting = true; error = nil
                Task {
                    defer { compacting = false }
                    do {
                        _ = try await connection.call(RuntimeMethods.conversationCompact, .init(conversationID: params.conversationID))
                        submitted = true
                    } catch { self.error = error.localizedDescription }
                }
            } label: {
                Group {
                    if compacting { ProgressView("正在请求压缩") }
                    else if submitted { Text("已请求压缩") }
                    else { Label("压缩上下文", systemImage: "rectangle.compress.vertical") }
                }.frame(maxWidth: .infinity, minHeight: 44)
            }.buttonStyle(.bordered).disabled(!canCompact || !isReady || compacting || submitted)
                .accessibilityIdentifier("compact-context")
            if !canCompact { Text("仅主会话支持压缩上下文").font(.caption).foregroundStyle(.secondary) }
            if let error { Text(error).font(.caption).foregroundStyle(.secondary) }
        }.padding(16).frame(maxWidth: dynamicTypeSize.isAccessibilitySize ? .infinity : 280, alignment: .leading)
        .task(id: refresh) {
            error = nil
            do { usage = try await connection.call(RuntimeMethods.sessionContextUsage, params) }
            catch { if !Task.isCancelled { self.error = error.localizedDescription } }
        }
    }
}

// 返回仍可补全的开头斜杠命令。
func slashCommandPrefix(_ text: String) -> String? {
    // 1. 首词含空格或换行时结束补全。
    guard text.first == "/" else { return nil }
    let prefix = text.dropFirst()
    return prefix.contains(where: \.isWhitespace) ? nil : String(prefix)
}

private func contextRatio(_ usage: ContextUsage) -> Double? {
    guard usage.source != .unknown, usage.window > 0 else { return nil }
    return Double(usage.tokens) / Double(usage.window)
}

private func contextSummary(_ usage: ContextUsage) -> String {
    if let ratio = contextRatio(usage) { return ratio.formatted(.percent.precision(.fractionLength(0))) }
    return usage.source == .unknown ? "尚未测量" : "约 \(compactTokenCount(usage.tokens)) tokens"
}

struct ModelChoiceRow: View {
    let title: String
    let isSelected: Bool

    var body: some View {
        HStack(spacing: 12) {
            Text(title).font(.system(size: 15, weight: isSelected ? .semibold : .regular))
            Spacer(minLength: 0)
            if isSelected { Image(systemName: "checkmark").font(.system(size: 13, weight: .semibold)).accessibilityHidden(true) }
        }.foregroundStyle(.primary).frame(minHeight: 25).contentShape(Rectangle())
            .accessibilityAddTraits(isSelected ? .isSelected : [])
    }
}

struct ReasoningChips: View {
    let choices: [String]
    let selection: String?
    var label: (String) -> String = { $0 }
    let choose: (String) -> Void

    var body: some View {
        ScrollView(.horizontal) {
            HStack(spacing: 6) {
                ForEach(choices, id: \.self) { choice in
                    let selected = choice == selection
                    Button { choose(choice) } label: {
                        Text(label(choice)).font(.system(size: 13, weight: .medium)).lineLimit(1)
                            .foregroundStyle(selected ? AppTheme.actionInk : Color.primary)
                            .padding(.horizontal, 11).frame(height: 32)
                            .background(selected ? AppTheme.actionFill : AppTheme.selection, in: Capsule())
                    }.buttonStyle(.plain).accessibilityAddTraits(selected ? .isSelected : [])
                }
            }
        }.scrollIndicators(.hidden)
    }
}

private struct ComposerAttachmentPreview: View {
    let attachment: ComposerAttachment
    let remove: () -> Void
    @State private var bitmap: UIImage?
    @Environment(\.displayScale) private var displayScale

    var body: some View {
        if case .image(let image?) = attachment.content {
            ZStack {
                AppTheme.selection
                if let bitmap { Image(uiImage: bitmap).resizable().scaledToFill() }
                else { Image(systemName: "photo").foregroundStyle(.secondary) }
            }
            .frame(width: 56, height: 56).clipShape(.rect(cornerRadius: 10))
            .accessibilityLabel(attachment.name).accessibilityIdentifier("composer-image-thumbnail")
            .overlay(alignment: .topTrailing) { removeButton }
            .task(id: image.dataURL) {
                let thumbnail = await ImagePreviewLoader.load(image.dataURL, maxPixelSize: Int(56 * displayScale * 2))
                if !Task.isCancelled { bitmap = thumbnail }
            }
        } else {
            HStack(spacing: 8) {
                Image(systemName: "doc").font(.system(size: 17)).foregroundStyle(.secondary)
                VStack(alignment: .leading, spacing: 3) {
                    Text(attachment.name).font(.system(size: 12, weight: .medium)).lineLimit(1)
                    if let size = byteCount {
                        Text(ByteCountFormatter.string(fromByteCount: size, countStyle: .file))
                            .font(.system(size: 11)).foregroundStyle(.secondary)
                    }
                }
            }.padding(.leading, 9).padding(.trailing, 24).frame(height: 56).frame(maxWidth: 156)
                .background(AppTheme.selection, in: .rect(cornerRadius: 10))
                .overlay(alignment: .topTrailing) { removeButton }
        }
    }

    private var byteCount: Int64? {
        if case .file(let file?) = attachment.content { return file.size }
        return attachment.file.map { Int64($0.data.count) }
    }

    private var removeButton: some View {
        Button(action: remove) {
            Image(systemName: "xmark").font(.system(size: 8, weight: .bold))
                .foregroundStyle(.white)
                .frame(width: 18, height: 18)
                .background(Color.black.opacity(0.66), in: Circle())
                .padding(4).frame(width: 44, height: 44, alignment: .topTrailing).contentShape(Rectangle())
        }.buttonStyle(.plain).accessibilityLabel("移除 \(attachment.name)")
    }
}
