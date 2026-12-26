import OSLog
import RuntimeClient
import RuntimeProtocol
import SwiftUI

@MainActor struct ConversationPage: View {
    @State private var sync: ConversationSync
    let sessionID: SessionID
    var title = "对话"
    let draftKey: ComposerDraftKey
    let executorID: String
    var workspaceDirectory: String? = nil
    let connection: RuntimeConnection
    var isReadOnly = false
    private var side: SideConversationEntry? = nil
    private var onSideConversation: (@MainActor (String) async throws -> Void)? = nil
    private var onWorkspace: (() -> Void)? = nil
    private var runsSyncInPage = false
    var serverName = ""
    private var route: ConversationRoute? = nil
    var onFork: ((ConversationForkDraft) -> Void)? = nil
    var onOpenConversation: ((ConversationID) async -> Void)? = nil
    var onConversationChanged: (() async -> Void)? = nil
    var onRestore: (() async throws -> Void)? = nil
    var projectName: String? = nil
    let onDrawer: () -> Void
    var onNewConversation: (() -> Void)? = nil
    @Binding private var pushedSession: SessionID?
    var onMissing: (() -> Void)? = nil
    var updateList: ((ConversationScreen) -> Void)? = nil

    init(sessionRoute: ConversationRoute, connection: RuntimeConnection, pushedSession: Binding<SessionID?>, onDrawer: @escaping () -> Void,
         onNewConversation: @escaping () -> Void, onMissing: @escaping () -> Void,
         serverName: String, onFork: @escaping (ConversationForkDraft) -> Void,
         onOpenConversation: @escaping (ConversationID) async -> Void, onConversationChanged: @escaping () async -> Void,
         onRestore: @escaping () async throws -> Void, updateList: @escaping (ConversationScreen) -> Void,
         sync: ConversationSync, onWorkspace: @escaping () -> Void,
         onSideConversation: @escaping @MainActor (String) async throws -> Void) {
        _sync = State(initialValue: sync)
        self.onWorkspace = onWorkspace
        self.onSideConversation = onSideConversation
        self.connection = connection
        self.route = sessionRoute; self.serverName = serverName; self.onFork = onFork
        self.onOpenConversation = onOpenConversation; self.onConversationChanged = onConversationChanged; self.onRestore = onRestore
        sessionID = sessionRoute.sessionID
        title = sessionRoute.title.isEmpty ? "未命名对话" : sessionRoute.title
        draftKey = ComposerDraftKey(serverID: sessionRoute.serverID, conversationID: sessionRoute.conversationID)
        executorID = sessionRoute.executorID
        workspaceDirectory = sessionRoute.workspaceDirectory
        projectName = sessionRoute.projectName
        _pushedSession = pushedSession
        self.onDrawer = onDrawer; self.onNewConversation = onNewConversation; self.onMissing = onMissing; self.updateList = updateList
    }

    init(root: SessionID, info: SessionRuntimeInfo, connection: RuntimeConnection, draftKey: ComposerDraftKey,
                     executorID: String, workspaceDirectory: String?, serverName: String, onOpenConversation: ((ConversationID) async -> Void)?,
         onWorkspace: @escaping () -> Void) {
        title = info.session.taskName ?? info.session.agentName
        _sync = State(initialValue: ConversationSync(conversationID: info.session.conversationID,
            connection: connection, rootSessionID: root, title: title, session: info))
        sessionID = info.session.id
        self.connection = connection; self.draftKey = draftKey; self.executorID = executorID
        self.workspaceDirectory = workspaceDirectory
        self.serverName = serverName; self.onOpenConversation = onOpenConversation; self.onWorkspace = onWorkspace
        _pushedSession = .constant(nil)
        onDrawer = {}
        isReadOnly = true
        runsSyncInPage = true
    }
    init(side: SideConversationEntry, route: ConversationRoute, connection: RuntimeConnection, onWorkspace: @escaping () -> Void) {
        self.side = side
        title = side.description.title
        _sync = State(initialValue: side.sync)
        sessionID = side.description.rootSessionID
        self.connection = connection
        draftKey = ComposerDraftKey(serverID: route.serverID, conversationID: side.id)
        executorID = route.workspaceExecutorID
        workspaceDirectory = route.workspaceDirectory
        _pushedSession = .constant(nil)
        onDrawer = {}
        self.onWorkspace = onWorkspace
    }

    private struct Gallery: Identifiable {
        let id = UUID()
        let images: [ImageContent]
        let index: Int
    }
    @State private var gallery: Gallery?
    @State private var showsDetails = false
    @State private var settingsDetent: PresentationDetent = .large
    @State private var settingsOverride: ExecutorSettings?
    @State private var forkOriginTitle: String?
    @State private var navigationError: String?
    @Environment(\.markdownFonts) private var markdownFonts

    @State private var screen: ConversationScreen?
    @State private var pagingError: String?
    @State private var isReloading = false
    @State private var reloadError: String?
    @State private var isLoadingEarlier = false
    @State private var followsBottom = true
    @State private var jumpToBottom = 0
    @State private var timelineRows: [TimelineRow] = []
    @State private var timelineStructureID = UUID()

    var body: some View {
        page
            .fullScreenCover(item: $gallery) { MessageImageGallery(images: $0.images, selection: $0.index) }
            .sheet(isPresented: $showsDetails) {
                detailsSheet.presentationDetents([.medium, .large], selection: $settingsDetent).presentationBackground(AppTheme.sheet)
            }
            .alert("无法打开分叉来源", isPresented: Binding(get: { navigationError != nil }, set: { if !$0 { navigationError = nil } })) {} message: { Text(navigationError ?? "") }
        .task(id: screen?.conversation?.forkedFromID) {
            guard side == nil, let id = screen?.conversation?.forkedFromID else { return }
            let result = try? await connection.call(RuntimeMethods.conversationRead, .init(conversationID: id))
            if !Task.isCancelled { forkOriginTitle = result?.conversation.title }
        }
        .task {
            // 1. 页面读取画面；只读子会话在本页运行独立订阅。
            await withTaskGroup(of: Void.self) { tasks in
                if runsSyncInPage {
                    tasks.addTask { try? await sync.run() }
                    try? await sync.follow(sessionID)
                }
                for await next in await sync.screens(for: sessionID) {
                    if screen?.itemStructureID != next.itemStructureID || screen?.earlierCursor != next.earlierCursor || screen?.turns != next.turns || screen?.conversation?.forkedFromID != next.conversation?.forkedFromID {
                        timelineRows = buildTimelineRows(next)
                        timelineStructureID = UUID()
                    }
                    if next.state == .missing, let onMissing { onMissing(); break }
                    if let previous = screen, next.state == .synced, !next.isRestoring, next.restoreError == nil,
                       previous.state != .synced || previous.isRestoring || previous.restoreError != nil {
                        reloadError = nil
                    }
                    screen = next
                    updateList?(next)
                }
                tasks.cancelAll()
            }
        }
    }

    private var page: some View {
        messageCanvas.frame(maxWidth: .infinity, maxHeight: .infinity)
        .navigationTitle(pageTitle).navigationBarTitleDisplayMode(.inline)
        .toolbar {
            if !isReadOnly, side == nil {
                ToolbarItem(placement: .topBarLeading) { drawerButton(action: onDrawer) }
            }
            ToolbarItem(placement: .principal) {
                if let side {
                    VStack(spacing: 2) {
                        Text(side.description.title).font(.headline).lineLimit(1)
                        Text("临时对话").font(.caption2).foregroundStyle(.secondary)
                    }.frame(minHeight: 44)
                } else {
                    Button { settingsDetent = isReadOnly ? .medium : .large; showsDetails = true } label: {
                        VStack(spacing: 2) {
                            HStack(spacing: 4) {
                                Text(pageTitle).font(.headline).lineLimit(1)
                                Image(systemName: "chevron.down").font(.system(size: 8, weight: .semibold))
                                    .foregroundStyle(.tertiary).accessibilityHidden(true)
                            }
                            if let subtitle = (isReadOnly ? nil : projectName) ??
                                displayDirectory.map(directoryName) {
                                Text(subtitle).font(.caption2).foregroundStyle(.secondary).lineLimit(1)
                            }
                        }.frame(minHeight: 44).contentShape(Rectangle())
                    }.buttonStyle(.plain).accessibilityIdentifier("conversation-details")
                }
            }
            if let onWorkspace {
                ToolbarItem(placement: .topBarTrailing) {
                    Button(action: onWorkspace) {
                        Image(systemName: "arrow.triangle.branch")
                            .overlay(alignment: .topTrailing) {
                                if !isReadOnly, side == nil, let screen, screen.sessions.values.contains(where: { $0.session.id != screen.rootSessionID && $0.state == .running }) {
                                    Circle().fill(Color.green).frame(width: 6, height: 6).offset(x: 3, y: -2)
                                }
                            }
                    }.accessibilityLabel("工作区").accessibilityIdentifier("session-switcher")
                }
            }
            if let onNewConversation {
                if #available(iOS 26.0, *), onWorkspace != nil {
                    ToolbarSpacer(.fixed, placement: .topBarTrailing)
                }
                ToolbarItem(placement: .topBarTrailing) { newConversationButton(action: onNewConversation) }
            }
        }
        .safeAreaInset(edge: .bottom, spacing: 0) {
            if !isReadOnly && !isArchived {
                ComposerView(target: .conversation(sync, screen, sessionID, settingsOverride?.defaultExecutorID ?? executorID),
                    draftKey: draftKey, connection: connection, onSideConversation: SideConversation.canOpen(screen) ? onSideConversation : nil,
                    canPersistDraft: side.map { side in { !side.isClosing } })
            } else if isReadOnly {
                ComposerView(target: .conversation(sync, screen, sessionID, executorID), draftKey: draftKey,
                    connection: connection, controlsOnly: true)
            } else {
                Label("已归档，取消归档后可继续对话", systemImage: "archivebox").font(.footnote).foregroundStyle(.secondary)
                    .frame(maxWidth: .infinity, minHeight: 44).background(AppTheme.canvas)
            }
        }
    }

    private var messageCanvas: some View {
        ZStack {
            if let side, let screen, screen.state == .synced, timelineRows.isEmpty {
                VStack(spacing: 12) {
                    if let notice = side.submissionNotice { Text(notice).font(.footnote).foregroundStyle(.orange) }
                    ContentUnavailableView("问个旁支问题", systemImage: "bubble.left",
                        description: Text("旁支继承主对话的上下文，但不会把回复写回主对话。"))
                }
            } else if let screen, !screen.items.isEmpty || screen.conversation?.forkedFromID != nil {
                timeline(screen)
            } else if isReloading || screen?.isRestoring == true {
                ProgressView("正在恢复外部会话")
            } else if let error = reloadError ?? screen?.restoreError {
                ContentUnavailableView {
                    Label("外部会话恢复失败", systemImage: "exclamationmark.bubble")
                } description: { Text(error) } actions: { Button("重载会话", action: reload) }
            } else if let screen, case .failed(let error) = screen.state {
                ContentUnavailableView {
                    Label("无法打开对话", systemImage: "exclamationmark.bubble")
                } description: { Text(error) } actions: { Button("重试", action: retry) }
            } else if screen?.state == .synced {
                ContentUnavailableView("暂无消息", systemImage: "bubble.left")
            } else {
                ProgressView("正在读取对话")
            }
        }
    }

    private var pageTitle: String {
        isReadOnly || side != nil ? title : screen.flatMap { $0.title.isEmpty ? nil : $0.title } ?? title
    }

    private var isArchived: Bool { route?.archived ?? (screen?.conversation?.archivedAt != nil) }
    private var displayDirectory: String? {
        if let external = screen?.sessions[sessionID]?.session.external { return external.cwd }
        if let settingsOverride { return settingsOverride.workspaceDirectories?[settingsOverride.defaultExecutorID ?? "local"] }
        guard let settings = screen?.conversation?.executorSettings else { return workspaceDirectory }
        return settings.workspaceDirectories?[settings.defaultExecutorID ?? "local"] ?? workspaceDirectory
    }

    private var detailsSheet: some View {
        ConversationSettings(connection: connection, conversationID: draftKey.conversationID, title: pageTitle,
            serverName: serverName, agentName: screen?.sessions[sessionID]?.session.agentName ?? "未知",
            directory: displayDirectory, settings: settingsOverride ?? screen?.conversation?.executorSettings,
            isRoot: !isReadOnly, restore: isArchived ? onRestore : nil) { settings in
                if let settings { settingsOverride = settings }
                await onConversationChanged?()
            }
    }

    private func timeline(_ screen: ConversationScreen) -> some View {
        ConversationTimeline(rows: timelineRows, structureID: timelineStructureID, screen: screen,
            earlierStyle: EarlierStyle(isLoading: isLoadingEarlier, error: pagingError), forkOriginTitle: forkOriginTitle, fonts: markdownFonts, jumpToBottom: jumpToBottom,
            canLoadEarlier: side == nil && screen.state == .synced && !isLoadingEarlier && pagingError == nil,
            onEdgeChange: { followsBottom = $0 }, onReachTop: { Task { await loadEarlier() } }
        ) { row in
            Group {
                switch row.content {
                case .earlier: earlierControl
                case .forkOrigin(let id): forkLink("分叉自 \(forkOriginTitle.flatMap { $0.isEmpty ? nil : $0 } ?? "原对话")", conversationID: id)
                case .item(let member): itemRow(member.read(in: screen), screen: screen)
                case .group(let group, let members, let isTail): processRow(group, members: members.map { $0.read(in: screen) }, isTail: isTail, screen: screen)
                case .turn(let id, let duration, let reply): if let turn = screen.turns[id] { turnStatus(turn, duration: duration, reply: reply) }
                }
            }
            .environment(\.markdownFonts, markdownFonts)
        }
        .mask(alignment: .top) {
            VStack(spacing: 0) {
                LinearGradient(colors: [.clear, .black], startPoint: .top, endPoint: .bottom).frame(height: 12)
                Rectangle()
            }
        }
        .safeAreaInset(edge: .bottom, spacing: 0) {
            if !followsBottom {
                Button { jumpToBottom += 1 } label: {
                    Image(systemName: "arrow.down").font(.system(size: 14, weight: .semibold)).foregroundStyle(.primary)
                        .frame(width: 36, height: 36).background(.ultraThinMaterial, in: Circle())
                        .overlay { Circle().strokeBorder(AppTheme.hairline, lineWidth: 0.5) }
                        .shadow(color: .black.opacity(0.10), radius: 8, y: 3)
                }.buttonStyle(.plain).accessibilityLabel("跳到最新消息").padding(.top, 4).padding(.bottom, 11)
            }
        }
        .task(id: TurnLookup(first: screen.items.first?.id, lastOrdinal: screen.lastDeliveredOrdinal,
            isSynced: screen.state == .synced, sessionLastTurn: screen.sessions[sessionID]?.lastTurnID,
            lastItemTurnStatus: screen.items.last.flatMap { screen.turns[$0.turnID]?.status })) {
            if screen.state == .synced { await sync.loadTurnDetails(in: sessionID) }
        }
        .safeAreaInset(edge: .top, spacing: 0) {
            if isReloading || screen.isRestoring {
                ProgressView("正在恢复外部会话").font(.footnote).padding(8).frame(maxWidth: .infinity).background(.regularMaterial)
            } else if let error = reloadError ?? screen.restoreError {
                HStack {
                    Label(error, systemImage: "exclamationmark.circle").lineLimit(2)
                    Spacer()
                    Button("重载会话", action: reload)
                }.font(.footnote).padding(12).background(.regularMaterial)
            } else if let notice = side?.submissionNotice {
                Label(notice, systemImage: "exclamationmark.circle").font(.footnote).foregroundStyle(.orange)
                    .padding(.horizontal, 16).padding(.vertical, 8).frame(maxWidth: .infinity).background(AppTheme.canvas)
            } else if case .failed(let error) = screen.state {
                HStack {
                    Label(error, systemImage: "exclamationmark.circle").lineLimit(2)
                    Spacer()
                    Button("重试", action: retry)
                }
                .font(.footnote).padding(12).background(.regularMaterial)
            } else if screen.state == .syncing {
                ProgressView("正在同步").font(.footnote).padding(8).frame(maxWidth: .infinity).background(.regularMaterial)
            }
        }
    }

    private var earlierControl: some View {
        Button {
            Task { await loadEarlier() }
        } label: {
            HStack(spacing: 6) {
                if isLoadingEarlier { ProgressView().controlSize(.mini) }
                else { Image(systemName: "arrow.up").font(.system(size: 10, weight: .semibold)) }
                Text(isLoadingEarlier ? "正在读取较早消息" : pagingError == nil ? "加载更早的消息" : "加载失败，点按重试")
                    .font(.system(size: 13))
            }
            .foregroundStyle(.secondary)
            .padding(.horizontal, 10).frame(minHeight: 44)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("load-earlier")
        .disabled(isLoadingEarlier || screen?.state != .synced)
        .frame(maxWidth: .infinity, alignment: .center)
    }

    private func loadEarlier() async {
        guard !isLoadingEarlier, screen?.state == .synced else { return }
        pagingError = nil
        isLoadingEarlier = true
        defer { isLoadingEarlier = false }
        do { try await sync.loadEarlier(in: sessionID) }
        catch {
            pagingError = error.localizedDescription
        }
    }

    private func reload() {
        guard !isReloading else { return }
        isReloading = true
        reloadError = nil
        Task {
            defer { isReloading = false }
            do { try await sync.reload(sessionID) }
            catch { reloadError = error.localizedDescription }
        }
    }

    private func retry() {
        Task { await sync.retry() }
    }

    // itemRow 按 Item 种类展示消息、过程和系统记录。
    @ViewBuilder private func itemRow(_ member: ConversationRowMember, screen: ConversationScreen, tool: ToolCardPresentation? = nil) -> some View {
        let view = member.view
        switch view.item {
        case .message(_, let message?):
            let isUser = message.from?.kind == .user
            if isUser {
                HStack(alignment: .top, spacing: 0) {
                    Color.clear.containerRelativeFrame(.horizontal) { width, _ in width * 0.22 }
                        .frame(height: 1).accessibilityHidden(true)
                    Spacer(minLength: 0)
                    messageBody(message, isUser: true, streaming: view.isStreaming,
                        rewindTurnID: view.ordinal != nil && !view.turnID.isEmpty ? view.turnID : nil)
                        .padding(.horizontal, 14).padding(.vertical, 10)
                        .background(AppTheme.selection, in: .rect(cornerRadius: 18))
                }
            } else if message.agentSender != nil || message.subagentNotification != nil {
                agentMessage(message, screen: screen, streaming: view.isStreaming)
            } else {
                messageBody(message, isUser: false, streaming: view.isStreaming)
                    .frame(maxWidth: .infinity, alignment: .leading)
            }
        case .reasoning(_, let reasoning?):
            let text = [reasoning.summary?.joined(separator: "\n\n"), reasoning.content?.joined()].compactMap { $0 }.filter { !$0.isEmpty }.joined(separator: "\n\n")
            if !text.isEmpty {
                disclosure(reasoning.status == .interrupted ? "思考已中断" : view.isStreaming ? "正在思考" : "思考", icon: "brain.head.profile") {
                    MarkdownMessageView(source: text, isStreaming: view.isStreaming).equatable()
                }
            }
        case .toolCall, .toolResult:
            if let tool = tool ?? member.toolPresentation(screen) {
                ToolCardView(tool: tool, sessions: screen.sessions, openSession: isReadOnly ? nil : { id in
                    if id != sessionID { pushedSession = id }
                }, openConversation: onOpenConversation)
            }
        case .contextSummary(_, let summary?):
            disclosure("上下文摘要", icon: "archivebox") { MarkdownMessageView(source: summary.text).equatable() }
        case .modelChange(_, let change?):
            record("已切换模型", details: "\(change.previousModel.modelID) → \(change.model.modelID)", icon: "arrow.left.arrow.right")
        case .executorsChange(_, let change?):
            disclosure("执行环境变更", icon: "desktopcomputer") {
                ForEach(change.executors ?? [], id: \.id) { ToolFact($0.id, $0.workspaceDirectory) }
            }
        case .hookRun(_, let run?):
            disclosure("Hook \(run.event.rawValue)", icon: "bolt") {
                ToolFact("状态", ["running": "运行中", "blocked": "已拦截", "stopped": "已停止", "failed": "失败"][run.status.rawValue])
                if let completed = run.completedAt { ToolFact("耗时", durationLabel(completed - run.startedAt)) }
                ToolFact("执行环境", run.executorID)
                ToolFact("定义位置", run.sourcePath)
                ToolFact("处理器", run.handler)
                ToolFact("拦截原因", run.blockReason)
                ToolFact("停止原因", run.stopReason)
                ToolFact("提示", run.systemMessage)
                ToolFact("给模型的补充内容", run.additionalContext)
                ToolFact("出错原因", run.errorMessage)
                if let arguments = run.updatedToolArguments { ToolOutput(title: "改写后的参数", text: arguments) }
            }
        case .encryptedReasoningRejected:
            record(encryptedReasoningRejectedNotice, details: nil, icon: "arrow.clockwise")
        case .modelError(_, let error?):
            record("模型错误", details: error.message, icon: "exclamationmark.circle")
        case .sessionFork(_, let fork?):
            forkLink("查看分叉来源", conversationID: fork.sourceConversationID ?? screen.conversation?.forkedFromID,
                sourceSessionID: fork.sourceSessionID)
        case .skillInstruction(_, let instruction?):
            disclosure("技能 \(instruction.name)", icon: "book") { recordText(instruction.text) }
        case .agentsInstruction(_, let instruction?):
            disclosure("项目规则 \(instruction.path)", icon: "list.bullet.clipboard") { recordText(instruction.text) }
        case .memoryIndex(_, let index?):
            disclosure("记忆索引", icon: "books.vertical") { recordText(index.text) }
        case .clientInstruction(_, let instruction?):
            disclosure("客户端说明", icon: "info.circle") { recordText(instruction.text) }
        case .turnInterrupted:
            record("本轮已中断", details: nil, icon: "stop.circle")
        case .unknown(let kind, _):
            record("未识别的记录", details: kind, icon: "questionmark.circle")
        case .agentChange:
            record("未识别的记录", details: view.item.kind.rawValue, icon: "questionmark.circle")
        default: EmptyView()
        }
    }

    private let encryptedReasoningRejectedNotice = "已清理上游拒收的思考记录，正在重试"

    private func processRow(_ group: ConversationMessageRow.Group, members: [ConversationRowMember], isTail: Bool, screen: ConversationScreen) -> some View {
        let turnRunning = members.first.flatMap { screen.turns[$0.view.turnID]?.status } == .running
        let tools = Dictionary(uniqueKeysWithValues: members.compactMap { member in
            member.toolPresentation(screen).map { (member.view.id, $0) }
        })
        let steps = members.map { member -> (ConversationRowMember, ToolCardStatus) in
            if let tool = tools[member.view.id] {
                // 命令结果仍可显示「执行中」，但已返回的调用不算组内实际进行的动作。
                return (member, tool.status == .running && member.pairedResult != nil ? .succeeded : tool.status)
            }
            if case .reasoning(_, let reasoning) = member.view.item {
                if reasoning?.status == .interrupted { return (member, .interrupted) }
                if turnRunning && member.view.isStreaming { return (member, .running) }
            }
            return (member, .succeeded)
        }
        let action = steps.last(where: { $0.1 == .running || $0.1 == .generating })?.0
        let exception = steps.map(\.1).filter { $0 != .running && $0 != .generating }.max() ?? .succeeded
        let status: ToolCardStatus = group == .modelErrors ? .failed :
            turnRunning && (isTail || action != nil) ? .running : exception
        let tool = action.flatMap { tools[$0.view.id] }
        let toolCount = members.filter { $0.view.item.kind == .toolCall }.count
        let reasoningCount = members.filter { $0.view.item.kind == .reasoning }.count
        let agentCount = members.filter { $0.view.item.kind == .message }.count
        let counts = [toolCount > 0 ? "执行 \(toolCount) 次工具" : nil,
                      reasoningCount > 0 ? "思考 \(reasoningCount) 次" : nil,
                      agentCount > 0 ? "\(agentCount) 条 Agent 消息" : nil].compactMap { $0 }
        let emptyProcessLabel = members.contains { $0.view.item.kind == .encryptedReasoningRejected }
            ? encryptedReasoningRejectedNotice : "工具结果"
        return CompactDisclosure(identifier: "process-group") { chevron in
            VStack(alignment: .leading, spacing: 3) {
                HStack(spacing: 5) {
                    Text(group == .modelErrors ? "模型错误" : (counts.isEmpty ? emptyProcessLabel : counts.joined(separator: "，")))
                        .foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
                    chevron
                }
                if group == .process, status == .running, let action {
                    HStack(spacing: 6) {
                        Text(tool?.title ?? (action.view.item.kind == .reasoning ? "正在思考" : "Agent 消息"))
                        if let summary = tool?.summaryText { Text(summary).lineLimit(1).truncationMode(tool?.kind == .bash ? .tail : .middle) }
                    }.foregroundStyle(.secondary)
                }
            }.layoutPriority(1)
            Spacer(minLength: 0)
            status.badge.fixedSize()
            if status == .running, exception == .failed {
                Image(systemName: "exclamationmark.circle").foregroundStyle(.red)
                    .accessibilityLabel("此组中有工具调用失败")
            } else if status == .running, exception == .interrupted {
                Image(systemName: "stop.circle").foregroundStyle(.secondary).accessibilityLabel("此组中有步骤已中断")
            }
        } details: {
            VStack(alignment: .leading, spacing: 2) {
                ForEach(members, id: \.view.id) { member in itemRow(member, screen: screen, tool: tools[member.view.id]) }
            }
            .padding(.leading, 16)
            .overlay(alignment: .leading) {
                Capsule().fill(AppTheme.hairline).frame(width: 1.5).offset(x: 5)
            }
        }
    }

    private func messageBody(_ message: Message, isUser: Bool, streaming: Bool, rewindTurnID: TurnID? = nil) -> some View {
        let content = (message.content ?? []).compactMap { $0 }
        let original = content.compactMap { part in
            if case .text(let text?) = part, text.isContext != true { return text.text }
            return nil
        }.joined(separator: "\n\n")
        let images = content.compactMap { part -> ImageContent? in
            if case .image(let image) = part { return image }
            return nil
        }
        return VStack(alignment: .leading, spacing: 8) {
            ForEach(Array(content.enumerated()), id: \.offset) { position, part in
                switch part {
                case .text(let text?):
                    if isUser && text.isContext == true {
                        disclosure("附带材料", icon: "paperclip") { Text(verbatim: text.text).font(.footnote).textSelection(.enabled) }
                    } else if isUser { Text(verbatim: text.text) }
                    else { MarkdownMessageView(source: text.text, isStreaming: streaming).equatable() }
                case .image(let image?):
                    ImagePreview(source: image.dataURL, alt: image.alt ?? "消息图片", onOpen: {
                        let index = content.prefix(position).filter { if case .image(.some) = $0 { return true }; return false }.count
                        gallery = Gallery(images: images, index: index)
                    })
                case .file(let file?):
                    VStack(alignment: .leading, spacing: 4) {
                        Label(file.name, systemImage: "doc").font(.subheadline)
                        if file.size > 0 { Text(ByteCountFormatter.string(fromByteCount: file.size, countStyle: .file)) }
                        if !file.mime.isEmpty { Text(file.mime) }
                        if !file.path.isEmpty { Text(file.path).textSelection(.enabled) }
                    }.font(.caption).foregroundStyle(.secondary)
                case .reference(let reference?):
                    VStack(alignment: .leading, spacing: 4) {
                        Label(reference.source.location?.path ?? reference.source.uri ?? "引用", systemImage: "quote.opening")
                            .font(.footnote.weight(.medium)).lineLimit(1).truncationMode(.middle)
                        let summary = reference.comment.isEmpty ? reference.excerpt : reference.comment
                        if !summary.isEmpty {
                            Text(verbatim: summary).font(.caption).foregroundStyle(.secondary).lineLimit(3)
                        }
                    }.padding(8).background(AppTheme.canvas, in: .rect(cornerRadius: 8))
                default: EmptyView()
                }
            }
        }
        .contentShape(Rectangle())
        .contextMenu {
            if isUser, !isArchived, let rewindTurnID, var route, let onFork {
                Button("从这里重来", systemImage: "arrow.uturn.backward") {
                    route.title = pageTitle
                    onFork(.init(source: route, beforeTurnID: rewindTurnID, text: original))
                }
            }
            if !original.isEmpty {
                Button("复制原文", systemImage: "doc.on.doc") {
                    UIPasteboard.general.string = original
                }
                if !isUser {
                    let code = StreamingMarkdown.codeBlocks(in: original)
                    if !code.isEmpty {
                        Button("复制代码", systemImage: "chevron.left.forwardslash.chevron.right") {
                            UIPasteboard.general.string = code.joined(separator: "\n\n")
                        }
                    }
                }
            }
        }
    }

    private func forkLink(_ title: String, conversationID: ConversationID?, sourceSessionID: SessionID? = nil) -> some View {
        Button {
            Task {
                if let conversationID { await onOpenConversation?(conversationID) }
                else if let sourceSessionID {
                    do {
                        let source = try await connection.call(RuntimeMethods.sessionGet, .init(sessionID: sourceSessionID))
                        if source.session.conversationID != draftKey.conversationID {
                            await onOpenConversation?(source.session.conversationID)
                        } else if !isReadOnly, sourceSessionID != sessionID {
                            pushedSession = sourceSessionID
                        }
                    } catch { navigationError = error.localizedDescription }
                }
            }
        } label: {
            HStack(spacing: 8) {
                Label(title, systemImage: "arrow.triangle.branch").lineLimit(1)
                Spacer(minLength: 0)
                Image(systemName: "chevron.right").font(.caption2.weight(.semibold))
            }.font(.footnote).foregroundStyle(.secondary).frame(minHeight: 44).contentShape(Rectangle())
        }.buttonStyle(.plain).accessibilityIdentifier("fork-origin-link")
    }

    private func agentMessage(_ message: Message, screen: ConversationScreen, streaming: Bool) -> some View {
        let sentBy = message.from.flatMap { screen.sessions[$0.id]?.session }
        let sender = sentBy?.taskName ?? message.agentSender?.taskName ?? sentBy?.agentName ?? message.from?.id ?? "Agent"
        let preview = (message.content ?? []).compactMap { part -> String? in
            if case .text(let text?)? = part { return text.text }; return nil
        }.joined(separator: "\n")
        return VStack(alignment: .leading, spacing: 1) {
            HStack(spacing: 8) {
                Button {
                    if let id = message.agentSender?.detachedConversationID ?? sentBy?.detachedConversationID {
                        Task { await onOpenConversation?(id) }
                    } else if let sentBy { pushedSession = sentBy.id }
                } label: {
                    Label(sender, systemImage: "sparkles").font(.footnote.weight(.medium)).lineLimit(1)
                        .frame(minHeight: 44).contentShape(Rectangle())
                }.buttonStyle(.plain).disabled(message.agentSender?.detachedConversationID == nil && (isReadOnly || sentBy?.parentSessionID == nil))
                Spacer(minLength: 0)
                if let status = message.subagentNotification?.status {
                    Text(sessionStatusLabel(status.rawValue)).font(.caption).foregroundStyle(.secondary)
                }
            }
            AgentMessagePreview(preview: preview) { messageBody(message, isUser: false, streaming: streaming) }
        }.padding(.horizontal, 12).padding(.bottom, 6).background(AppTheme.quietFill, in: .rect(cornerRadius: 12))
            .accessibilityIdentifier("agent-message-card")
    }

    private func disclosure<Content: View>(_ title: String, icon: String, @ViewBuilder content: @escaping () -> Content) -> some View {
        CompactDisclosure(identifier: title) { chevron in
            Image(systemName: icon).foregroundStyle(.secondary)
            Text(title).foregroundStyle(.secondary)
            chevron
            Spacer(minLength: 0)
        } details: {
            VStack(alignment: .leading, spacing: 8, content: content)
                .frame(maxWidth: .infinity, alignment: .leading).padding(.top, 4)
        }
    }

    private func recordText(_ text: String) -> some View {
        Text(verbatim: text).font(.callout.monospaced()).textSelection(.enabled).frame(maxWidth: .infinity, alignment: .leading)
    }

    private func record(_ title: String, details: String?, icon: String) -> some View {
        VStack(alignment: .leading, spacing: 4) {
            Label(title, systemImage: icon).font(.footnote.weight(.semibold))
            if let details { Text(verbatim: details).font(.footnote).textSelection(.enabled) }
        }.foregroundStyle(.secondary)
    }

    private func turnStatus(_ turn: TurnView, duration: Int64?, reply: String?) -> some View {
        VStack(alignment: .leading, spacing: 3) {
            HStack(spacing: 12) {
                if let reply, !reply.isEmpty, turn.status != .running {
                    TurnCopyButton(reply: reply)
                }
                Spacer(minLength: 0)
                ViewThatFits(in: .horizontal) {
                    HStack(spacing: 6) { turnMetrics(turn, duration: duration) }.fixedSize(horizontal: true, vertical: false)
                    VStack(alignment: .trailing, spacing: 4) { turnMetrics(turn, duration: duration) }
                }.multilineTextAlignment(.trailing)
            }.frame(minHeight: 30)
            if let error = turn.error, turn.status == .failed || turn.status == .interrupted {
                Text(error).foregroundStyle(turn.status == .failed ? Color.red : Color.orange).textSelection(.enabled)
            }
        }.font(.system(size: 12)).foregroundStyle(.secondary).monospacedDigit().accessibilityIdentifier("turn-footer")
    }

    @ViewBuilder private func turnMetrics(_ turn: TurnView, duration: Int64?) -> some View {
        switch turn.status {
        case .running?: HStack(spacing: 4) { ProgressView().controlSize(.mini); Text("运行中") }
        case .completed?: Image(systemName: "checkmark").font(.system(size: 10, weight: .semibold)).foregroundStyle(.green).accessibilityLabel("已完成")
        case .failed?: Label("失败", systemImage: "exclamationmark.circle").foregroundStyle(.red)
        case .interrupted?: Label("已中断", systemImage: "stop.circle").foregroundStyle(.orange)
        default: EmptyView()
        }
        if turn.status != .running {
            if let duration { Text(durationLabel(duration)) }
            if turn.inputTokens > 0 || turn.outputTokens > 0 {
                HStack(spacing: 7) {
                    Text("↑\(compactTokenCount(turn.inputTokens))").accessibilityLabel("输入 \(turn.inputTokens)")
                    Text("↓\(compactTokenCount(turn.outputTokens))").accessibilityLabel("输出 \(turn.outputTokens)")
                }
            }
        }
    }

    private func buildTimelineRows(_ screen: ConversationScreen) -> [TimelineRow] {
        let profile = TimelineUpdateProfile("rows")
        defer { profile.finish() }
        let visibleItems: [ViewItem]
        if let side {
            guard let start = SideConversation.firstVisibleIndex(in: screen.items, boundary: side.description.boundaryItemID) else { return [] }
            visibleItems = screen.items[start...].filter { $0.id != side.description.boundaryItemID }
        } else { visibleItems = screen.items }
        let groups = conversationRows(visibleItems, pageSeams: screen.pageSeams, aggregation: .init(subagentMessages: false))
        let indices = Dictionary(screen.items.enumerated().map { ($0.element.id, $0.offset) }, uniquingKeysWith: { first, _ in first })
        let lastRowByTurn = Dictionary(groups.map { ($0.turnID, $0.id) }, uniquingKeysWith: { _, last in last })
        let finalReplies = Dictionary(groups.compactMap { row -> (TurnID, String)? in
            guard row.group == nil, let member = row.members.first,
                  case .message(_, let message?) = member.view.item, message.from?.kind != .user, message.agentSender == nil, message.subagentNotification == nil else { return nil }
            let text = (message.content ?? []).compactMap { part -> String? in
                if case .text(let text)? = part { return text?.text }
                return nil
            }.joined(separator: "\n\n")
            return text.isEmpty ? nil : (row.turnID, text)
        }, uniquingKeysWith: { _, last in last })
        var ranges: [TurnID: (first: Int64, last: Int64)] = [:]
        for item in visibleItems where item.ordinal != nil {
            guard let saved = item.item.metadata?.updatedAt, saved > 0 else { continue }
            let range = ranges[item.turnID] ?? (saved, saved)
            ranges[item.turnID] = (min(saved, range.first), max(saved, range.last))
        }
        let earlier = side != nil || screen.earlierCursor == nil ? [] : [TimelineRow(id: .earlier, content: .earlier)]
        let origin = (side == nil ? screen.conversation?.forkedFromID : nil).map { [TimelineRow(id: .forkOrigin, content: .forkOrigin($0))] } ?? []
        var result = earlier + origin + groups.enumerated().flatMap { index, row -> [TimelineRow] in
            let isTail = index + 1 == groups.count || groups[index + 1].segment != row.segment || groups[index + 1].turnID != row.turnID
            let members = row.members.map { TimelineMember(index: indices[$0.view.id]!, resultIndex: $0.result.flatMap { indices[$0.id] }) }
            let content: TimelineRow.Content = row.group.map { .group($0, members, isTail) } ?? .item(members[0])
            let startsTurn = index > 0 && groups[index - 1].turnID != row.turnID
            let item = TimelineRow(id: .item(row.id), content: content, extraTop: startsTurn ? 14 : 0)
            guard lastRowByTurn[row.turnID] == row.id, let turn = screen.turns[row.turnID],
                  turn.status != nil else { return [item] }
            return [item, TimelineRow(id: .turn(row.turnID), content: .turn(row.turnID, ranges[row.turnID].map { $0.last - $0.first }, finalReplies[row.turnID]))]
        }
        if !result.isEmpty { result[0].extraTop += 8 }
        return result
    }
}

private struct AgentMessagePreview<Content: View>: View {
    let preview: String
    @ViewBuilder let content: () -> Content
    @State private var expanded = false

    var body: some View {
        Button { expanded.toggle() } label: {
            HStack(alignment: .top, spacing: 8) {
                Text(expanded ? "收起消息" : preview.isEmpty ? "查看消息" : preview).lineLimit(4)
                    .frame(maxWidth: .infinity, alignment: .leading)
                DisclosureChevron(expanded: expanded).padding(.top, 4)
            }.font(.footnote).foregroundStyle(.secondary).frame(minHeight: 44, alignment: .topLeading).contentShape(Rectangle())
        }.buttonStyle(.plain)
        if expanded { content().padding(.bottom, 6) }
    }
}

private struct ConversationSettings: View {
    let connection: RuntimeConnection
    let conversationID: ConversationID?
    let title: String
    let serverName: String
    let agentName: String
    let directory: String?
    let settings: ExecutorSettings?
    let isRoot: Bool
    let restore: (() async throws -> Void)?
    let onChange: (ExecutorSettings?) async -> Void
    @Environment(\.dismiss) private var dismiss
    @State private var tab = Tab.overview
    @State private var copied = false
    @State private var titleInput = ""
    @State private var renaming = false
    @State private var location: WorkLocation?
    @State private var available: Set<String> = []
    @State private var choosingDirectory = false
    @State private var savingEnvironment = false
    @State private var mcp: [MCPServerInfo]?
    @State private var skills: [SkillInfo]?
    @State private var error: String?
    @State private var busy = false
    @State private var revision = 0
    private enum Tab: String, CaseIterable { case overview = "基本设置", mcp = "MCP", skills = "技能" }

    var body: some View {
        NavigationStack {
            List {
                if isRoot {
                    Picker("设置页签", selection: $tab) {
                        ForEach(Tab.allCases, id: \.self) { Text($0.rawValue).tag($0) }
                    }.pickerStyle(.segmented).listRowInsets(EdgeInsets()).listRowBackground(Color.clear)
                }
                if let error { Text(error).font(.footnote).foregroundStyle(.red) }
                switch tab {
                case .overview: overview
                case .mcp:
                    Section {
                        Button("刷新 MCP 状态", systemImage: "arrow.clockwise") { revision += 1 }.disabled(busy)
                        if busy { ProgressView() }
                        if mcp?.isEmpty == true { Text("此对话没有 MCP 连接").foregroundStyle(.secondary) }
                        ForEach(Array((mcp ?? []).enumerated()), id: \.offset) { _, server in
                            MCPServiceRow(service: server)
                        }
                    }
                case .skills:
                    Section {
                        if busy { ProgressView() }
                        if skills?.isEmpty == true { Text("此对话没有可用技能").foregroundStyle(.secondary) }
                        ForEach(Array((skills ?? []).enumerated()), id: \.offset) { _, skill in
                            VStack(alignment: .leading, spacing: 4) {
                                Text(skill.name).font(.body.weight(.medium))
                                Text(skill.description).font(.footnote).foregroundStyle(.secondary)
                            }
                        }
                    }
                }
            }
            .contentMargins(.top, 14, for: .scrollContent)
            .listSectionSpacing(16)
            .navigationTitle(isRoot ? "对话设置" : "对话信息").navigationBarTitleDisplayMode(.inline)
            .toolbar { ToolbarItem(placement: .confirmationAction) { Button("完成") { dismiss() }.disabled(savingEnvironment) } }
            .interactiveDismissDisabled(savingEnvironment)
            .sheet(isPresented: $choosingDirectory) {
                if let location {
                    DirectoryBrowser(connection: connection, executorID: location.executorID,
                        base: location.baseDirectory, path: location.directoryInput, recent: [], recentDirectories: []) { directory in
                            var selected = location
                            selected.chooseDirectory(directory)
                            saveLocation(selected, available: available)
                        }.presentationDetents([.medium, .large]).presentationBackground(AppTheme.sheet)
                }
            }
            .alert("重命名对话", isPresented: $renaming) {
                TextField("标题", text: $titleInput)
                Button("取消", role: .cancel) {}
                Button("确认") {
                    if let conversationID {
                        let title = titleInput.trimmingCharacters(in: .whitespacesAndNewlines)
                        Task {
                            do {
                                _ = try await connection.call(RuntimeMethods.conversationSetTitle, .init(conversationID: conversationID, title: title))
                                await onChange(nil)
                            } catch { self.error = error.localizedDescription }
                        }
                    }
                }.disabled(titleInput.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
            }
            .task(id: "\(tab.rawValue):\(revision)") { await loadTab(tab) }
        }.tint(.primary)
    }

    @ViewBuilder private var overview: some View {
        Section {
            if isRoot {
                Button { titleInput = title; renaming = true } label: {
                    HStack(spacing: 6) {
                        LabeledContent("标题", value: title)
                        Image(systemName: "pencil").foregroundStyle(.secondary)
                    }
                        .frame(minHeight: 44).contentShape(Rectangle())
                }.buttonStyle(.plain)
            } else { LabeledContent("标题", value: title) }
            LabeledContent("服务器", value: serverName)
            LabeledContent("Agent", value: agentName)
            if !isRoot, let directory {
                Button {
                    UIPasteboard.general.string = directory; copied = true
                } label: {
                    VStack(alignment: .leading, spacing: 4) {
                        HStack {
                            Text(copied ? "已复制工作目录" : "复制工作目录")
                            Spacer()
                            Image(systemName: "doc.on.doc").foregroundStyle(.secondary)
                        }
                        Text(directory).font(.footnote).foregroundStyle(.secondary)
                    }.frame(minHeight: 44).contentShape(Rectangle())
                }.buttonStyle(.plain).accessibilityIdentifier("copy-work-directory")
                    .task(id: copied) { if copied { do { try await Task.sleep(for: .seconds(2)); copied = false } catch {} } }
            } else if !isRoot { LabeledContent("工作目录", value: "未设置") }
            if let restore {
                Button("取消归档", systemImage: "arrow.uturn.backward") {
                    Task {
                        do { try await restore(); dismiss() }
                        catch { self.error = error.localizedDescription }
                    }
                }
            }
        }
        if isRoot, let location {
            Section {
                Picker("默认执行环境", selection: Binding(get: { location.executorID }, set: { executorID in
                    var selected = location
                    selected.executorID = executorID
                    saveLocation(selected, available: available)
                })) {
                    ForEach(location.executors, id: \.id) { Text($0.id).tag($0.id) }
                }.disabled(savingEnvironment).accessibilityIdentifier("settings-executor")
                Button { choosingDirectory = true } label: {
                    HStack(spacing: 12) {
                        VStack(alignment: .leading, spacing: 4) {
                            Text("工作目录")
                            Text(location.confirmedDirectory ?? location.rootDirectory ?? "使用默认目录")
                                .font(.footnote).foregroundStyle(.secondary).lineLimit(1).truncationMode(.middle)
                        }
                        Spacer(minLength: 0)
                        Image(systemName: "chevron.right").font(.footnote.weight(.semibold)).foregroundStyle(.secondary)
                    }.frame(minHeight: 44).contentShape(Rectangle())
                }.buttonStyle(.plain).disabled(savingEnvironment || location.executorID.isEmpty)
                    .accessibilityIdentifier("settings-directory")
                    .contextMenu {
                        if let path = location.confirmedDirectory ?? location.rootDirectory {
                            Button("复制工作目录", systemImage: "doc.on.doc") { UIPasteboard.general.string = path }
                        }
                    }
            } header: { Text("执行环境") } footer: {
                if savingEnvironment { ProgressView("正在保存执行环境").controlSize(.small) }
            }
            Section("可用执行环境") {
                ForEach(location.executors, id: \.id) { executor in
                    if executor.id == location.executorID {
                        HStack {
                            Text(executor.id)
                            Spacer()
                            HStack(spacing: 4) {
                                Image(systemName: "lock").font(.caption).accessibilityHidden(true)
                                Text("默认必选").font(.footnote)
                            }.foregroundStyle(.secondary)
                        }
                        .alignmentGuide(.listRowSeparatorLeading) { $0[.leading] }
                    } else {
                        Toggle(executor.id, isOn: Binding(get: { available.contains(executor.id) }, set: { enabled in
                            var selected = available
                            if enabled { selected.insert(executor.id) } else { selected.remove(executor.id) }
                            saveLocation(location, available: selected)
                        })).disabled(savingEnvironment).tint(.green)
                    }
                }
            }
        } else if busy { ProgressView() }
    }

    private func loadTab(_ tab: Tab) async {
        guard isRoot, let conversationID else { return }
        error = nil; busy = true
        defer { if self.tab == tab { busy = false } }
        do {
            switch tab {
            case .overview:
                if location == nil {
                    let catalog = try await connection.call(RuntimeMethods.executorList, ListExecutorsParams())
                    try Task.checkCancellation()
                    let work = WorkLocation(executors: catalog.executors ?? [], current: settings, recent: [])
                    available = Set(settings?.executorIDs ?? work.executors.map(\.id))
                    location = work
                }
            case .mcp:
                let result = try await connection.call(RuntimeMethods.mcpServerList, .init(conversationID: conversationID))
                if !Task.isCancelled { mcp = result.servers ?? [] }
            case .skills:
                let result = try await connection.call(RuntimeMethods.skillList, .init(conversationID: conversationID))
                if !Task.isCancelled { skills = result ?? [] }
            }
        } catch { if !Task.isCancelled { self.error = error.localizedDescription } }
    }

    // 保存用户刚选择的默认执行环境、目录或可用集合。
    private func saveLocation(_ location: WorkLocation, available: Set<String>) {
        guard let conversationID, !savingEnvironment else { return }
        // 1. 提交目录选择器已确认的路径及可用执行环境。
        let executor = location.executorID
        var directories = settings?.workspaceDirectories ?? [:]
        directories[executor] = location.confirmedDirectory
        let ids = location.executors.map(\.id).filter { $0 == executor || available.contains($0) }
        let params = SetExecutorSettingsParams(conversationID: conversationID, executorSettings: .init(defaultExecutorID: executor,
            executorIDs: ids.count == location.executors.count ? nil : ids, workspaceDirectories: directories))
        error = nil; savingEnvironment = true
        Task {
            defer { savingEnvironment = false }
            do {
                let result = try await connection.call(RuntimeMethods.conversationSetExecutorSettings, params)
                // 2. 成功后展示服务端返回的配置，失败保留原设置。
                let saved = result.conversation.executorSettings
                self.location = WorkLocation(executors: location.executors, current: saved, recent: [])
                self.available = Set(saved.executorIDs ?? location.executors.map(\.id))
                await onChange(saved)
            } catch { self.error = error.localizedDescription }
        }
    }
}

private struct TurnCopyButton: View {
    let reply: String
    @State private var copied = false

    var body: some View {
        Button {
            UIPasteboard.general.string = reply
            copied = true
        } label: {
            Image(systemName: copied ? "checkmark" : "doc.on.doc").font(.system(size: 12, weight: .medium))
                .foregroundStyle(copied ? Color.green : .secondary).frame(width: 44, height: 44, alignment: .leading).contentShape(Rectangle())
        }.buttonStyle(.plain).accessibilityLabel(copied ? "已复制" : "复制回复")
        .contextMenu {
            Button("复制原文", systemImage: "doc.on.doc") { UIPasteboard.general.string = reply }
            let code = StreamingMarkdown.codeBlocks(in: reply)
            if !code.isEmpty {
                Button("复制代码", systemImage: "chevron.left.forwardslash.chevron.right") {
                    UIPasteboard.general.string = code.joined(separator: "\n\n")
                }
            }
        }
        .task(id: copied) {
            if copied { do { try await Task.sleep(for: .seconds(2)); copied = false } catch {} }
        }
    }
}

func sessionStatusLabel(_ state: String) -> String {
    ["idle": "空闲", "running": "运行中", "completed": "已完成", "failed": "失败", "interrupted": "已中断", "stopped": "已停止"][state] ?? state
}

private func durationLabel(_ milliseconds: Int64) -> String {
    let seconds = max(0, milliseconds / 1000)
    if seconds >= 3600 {
        let minutes = seconds / 60 % 60
        return "\(seconds / 3600)小时" + (minutes > 0 ? "\(minutes)分钟" : "")
    }
    if seconds >= 60 { return "\(seconds / 60)分钟" + (seconds % 60 > 0 ? "\(seconds % 60)秒" : "") }
    return "\(seconds)秒"
}

func compactTokenCount(_ count: Int) -> String {
    let unit: (Double, String) = count >= 1_000_000 ? (1_000_000, "M") : (1_000, "K")
    return count < 1_000 ? String(count) : (Double(count) / unit.0).formatted(.number.locale(Locale(identifier: "en")).precision(.fractionLength(0...1))) + unit.1
}

private enum TimelineAnchor: Hashable {
    case earlier, forkOrigin, item(ItemID), turn(TurnID)
}

private struct TimelineMember: Equatable {
    let index: Int
    let resultIndex: Int?

    func read(in screen: ConversationScreen) -> ConversationRowMember {
        ConversationRowMember(view: screen.items[index], result: resultIndex.map { screen.items[$0] })
    }
}

private struct EarlierStyle: Equatable {
    let isLoading: Bool
    let error: String?
}

private struct TimelineRow: Identifiable {
    enum Content { case earlier, forkOrigin(ConversationID), item(TimelineMember), group(ConversationMessageRow.Group, [TimelineMember], Bool), turn(TurnID, Int64?, String?) }
    let id: TimelineAnchor
    let content: Content
    var extraTop: CGFloat = 0

    func appearance(in screen: ConversationScreen) -> Appearance {
        func read(_ position: TimelineMember) -> ItemAppearance {
            let member = position.read(in: screen)
            let progress: AgentToolProgress?
            if case .toolCall(_, let call?) = member.view.item { progress = screen.toolProgress[call.callID] }
            else { progress = nil }
            return ItemAppearance(item: member.view.contentID, result: member.result?.contentID, progress: progress?.content)
        }
        switch content {
        case .earlier, .forkOrigin: return .earlier
        case .item(let item): return .item(read(item), screen.turns[screen.items[item.index].turnID])
        case .group(let group, let items, let tail):
            return .group(group, items.map(read), tail, items.first.flatMap { screen.turns[screen.items[$0.index].turnID] })
        case .turn(let id, let duration, let reply): return .turn(screen.turns[id], duration, reply)
        }
    }

    enum Appearance: Equatable {
        case earlier, item(ItemAppearance, TurnView?), group(ConversationMessageRow.Group, [ItemAppearance], Bool, TurnView?), turn(TurnView?, Int64?, String?)
    }
    struct ItemAppearance: Equatable {
        let item: UUID
        let result: UUID?
        let progress: JSONValue?
    }
}

private extension ConversationRowMember {
    var pairedResult: ToolResult? {
        if case .toolResult(_, let result)? = result?.item { return result }
        return nil
    }

    func toolPresentation(_ screen: ConversationScreen) -> ToolCardPresentation? {
        switch view.item {
        case .toolCall(_, let call?):
            ToolCardPresentation(call: call, result: pairedResult, progress: screen.toolProgress[call.callID],
                         isStreaming: view.isStreaming, isTurnRunning: screen.turns[view.turnID]?.status == .running,
                          defaultExecutor: screen.conversation?.executorSettings.defaultExecutorID ?? "local")
        case .toolResult(_, let result?): ToolCardPresentation(call: nil, result: result)
        default: nil
        }
    }
}

private struct TurnLookup: Equatable {
    let first: ItemID?
    let lastOrdinal: Ordinal
    let isSynced: Bool
    let sessionLastTurn: TurnID?
    let lastItemTurnStatus: TurnStatus?
}

// ConversationTimeline 只托管可见及预取单元，用首个可见消息及其像素偏移恢复前插位置。
private struct ConversationTimeline<RowContent: View>: UIViewRepresentable {
    let rows: [TimelineRow]
    let structureID: UUID
    let screen: ConversationScreen
    let earlierStyle: EarlierStyle
    let forkOriginTitle: String?
    let fonts: MarkdownFonts
    let jumpToBottom: Int
    let canLoadEarlier: Bool
    let onEdgeChange: (Bool) -> Void
    let onReachTop: () -> Void
    @ViewBuilder let rowContent: (TimelineRow) -> RowContent

    func makeCoordinator() -> Coordinator { Coordinator(self) }

    func makeUIView(context: Context) -> TimelineCollectionView {
        var config = UICollectionLayoutListConfiguration(appearance: .plain)
        config.showsSeparators = false
        config.backgroundColor = .clear
        let collection = TimelineCollectionView(frame: .zero, collectionViewLayout: UICollectionViewCompositionalLayout.list(using: config))
        collection.backgroundColor = .clear
        collection.selfSizingInvalidation = .enabledIncludingConstraints
        collection.alwaysBounceVertical = true
        collection.keyboardDismissMode = .interactive
        collection.accessibilityIdentifier = "conversation-timeline"
        collection.delegate = context.coordinator
        context.coordinator.install(collection)
        return collection
    }

    func updateUIView(_ collection: TimelineCollectionView, context: Context) {
        context.coordinator.update(self, in: collection)
    }

    final class Coordinator: NSObject, UICollectionViewDelegate {
        var timeline: ConversationTimeline
        private var dataSource: UICollectionViewDiffableDataSource<Int, TimelineAnchor>!
        private var rowsByID: [TimelineAnchor: TimelineRow] = [:]
        private var installedStructureID: UUID?
        private var installedIDs: [TimelineAnchor] = []
        private var isApplying = false
        private var hasLeftTop = false
        private var lastBottom: Bool?

        init(_ timeline: ConversationTimeline) { self.timeline = timeline }

        func install(_ collection: TimelineCollectionView) {
            let registration = UICollectionView.CellRegistration<TimelineCell, TimelineAnchor> { [weak self] cell, _, id in
                self?.configure(cell, id: id)
            }
            dataSource = UICollectionViewDiffableDataSource(collectionView: collection) { collection, index, id in
                collection.dequeueConfiguredReusableCell(using: registration, for: index, item: id)
            }
        }

        private func configure(_ cell: TimelineCell, id: TimelineAnchor) {
            guard let row = rowsByID[id] else { return }
            let stamp = CellStamp(id: id, appearance: row.appearance(in: timeline.screen),
                earlierStyle: id == .earlier ? timeline.earlierStyle : nil, originTitle: id == .forkOrigin ? timeline.forkOriginTitle : nil, fonts: timeline.fonts, extraTop: row.extraTop)
            guard cell.stamp != stamp else { return }
            cell.stamp = stamp
            let content = timeline.rowContent(row)
            cell.contentView.clipsToBounds = true
            cell.contentConfiguration = UIHostingConfiguration {
                content.id(id).frame(maxWidth: .infinity, alignment: .leading)
                    .fixedSize(horizontal: false, vertical: true)
                    .padding(.top, row.extraTop)
                    .tint(.primary)
                    // 展开改变的是 SwiftUI 内容高度，通知集合重新给后续行排位置。
                    .onGeometryChange(for: CGFloat.self) { $0.size.height } action: { [weak cell] _ in
                        cell?.invalidateIntrinsicContentSize()
                    }
            }.margins(.horizontal, AppTheme.contentInset).margins(.vertical, 4)
        }

        func collectionView(_ collectionView: UICollectionView, willDisplay cell: UICollectionViewCell, forItemAt indexPath: IndexPath) {
            if let cell = cell as? TimelineCell, let id = dataSource.itemIdentifier(for: indexPath) { configure(cell, id: id) }
        }

        func update(_ next: ConversationTimeline, in collection: TimelineCollectionView) {
            let profile = TimelineUpdateProfile("update")
            defer { profile.finish() }
            // 1. 更新当前行，先记录翻页前的首个可见 Item 与可见区上沿的距离。
            let previous = timeline
            timeline = next
            let jumps = previous.jumpToBottom != next.jumpToBottom
            let isInitial = installedIDs.isEmpty
            let anchor = previous.screen.earlierCursor != next.screen.earlierCursor ? firstVisibleItem(in: collection) : nil
            let visible = collection.indexPathsForVisibleItems.compactMap { index -> (TimelineCell, TimelineAnchor)? in
                guard let cell = collection.cellForItem(at: index) as? TimelineCell,
                      let id = dataSource.itemIdentifier(for: index) else { return nil }
                return (cell, id)
            }
            isApplying = true
            if anchor != nil { collection.sticksToBottom = false }
            // 2. 只有行身份或顺序变动时应用 snapshot；内容更新不重跑 diff。
            var changed = false
            if installedStructureID != next.structureID {
                installedStructureID = next.structureID
                rowsByID = Dictionary(uniqueKeysWithValues: next.rows.map { ($0.id, $0) })
                let ids = next.rows.map(\.id)
                if installedIDs != ids {
                    installedIDs = ids
                    var snapshot = NSDiffableDataSourceSnapshot<Int, TimelineAnchor>()
                    snapshot.appendSections([0]); snapshot.appendItems(ids)
                    dataSource.apply(snapshot, animatingDifferences: false)
                    changed = true
                }
            }
            for (cell, id) in visible where cell.stamp?.id == id {
                let stamp = cell.stamp
                configure(cell, id: id)
                if cell.stamp != stamp { changed = true }
            }
            guard changed || jumps else { isApplying = false; reportEdges(collection); return }
            collection.layoutIfNeeded()
            if let (id, distance) = anchor, let index = dataSource.indexPath(for: id),
               let frame = collection.layoutAttributesForItem(at: index)?.frame {
                collection.contentOffset.y = min(collection.bottomOffset, max(-collection.adjustedContentInset.top, frame.minY - distance))
            } else if jumps || isInitial || collection.sticksToBottom {
                collection.jumpToBottom()
            }
            isApplying = false
            reportEdges(collection)
        }

        private func firstVisibleItem(in collection: UICollectionView) -> (TimelineAnchor, CGFloat)? {
            for index in collection.indexPathsForVisibleItems.sorted() {
                guard let id = dataSource.itemIdentifier(for: index), case .item = id,
                      let frame = collection.layoutAttributesForItem(at: index)?.frame else { continue }
                return (id, frame.minY - collection.contentOffset.y)
            }
            return nil
        }

        func scrollViewWillBeginDragging(_ scrollView: UIScrollView) {
            (scrollView as? TimelineCollectionView)?.sticksToBottom = false
        }

        func scrollViewDidScroll(_ scrollView: UIScrollView) {
            guard !isApplying, let collection = scrollView as? TimelineCollectionView else { return }
            if collection.isTracking || collection.isDecelerating {
                collection.sticksToBottom = collection.isNearBottom
            }
            reportEdges(collection)
        }

        private func reportEdges(_ collection: TimelineCollectionView) {
            let atBottom = collection.isNearBottom
            if lastBottom != atBottom {
                lastBottom = atBottom
                // UIView 的布局回调不直接修改 SwiftUI 状态。
                Task { @MainActor [weak self] in
                    if let self, self.lastBottom == atBottom { self.timeline.onEdgeChange(atBottom) }
                }
            }
            let atTop = collection.contentOffset.y + collection.adjustedContentInset.top <= 2
            if !atTop { hasLeftTop = true }
            if atTop, !atBottom, hasLeftTop, timeline.screen.earlierCursor != nil, timeline.canLoadEarlier {
                hasLeftTop = false
                Task { @MainActor [weak self] in self?.timeline.onReachTop() }
            }
        }
    }
}

private struct CellStamp: Equatable {
    let id: TimelineAnchor
    let appearance: TimelineRow.Appearance
    let earlierStyle: EarlierStyle?
    let originTitle: String?
    let fonts: MarkdownFonts
    let extraTop: CGFloat
}

private final class TimelineCell: UICollectionViewCell {
    var stamp: CellStamp?
    override func prepareForReuse() {
        super.prepareForReuse()
        stamp = nil
    }
}

// 单元自适应高度时，只有贴底读者跟随内容高度变化。
private final class TimelineCollectionView: UICollectionView {
    var sticksToBottom = true
    var bottomOffset: CGFloat {
        max(-adjustedContentInset.top, contentSize.height - bounds.height + adjustedContentInset.bottom)
    }
    var isNearBottom: Bool { contentOffset.y >= bottomOffset - 36 }

    override func layoutSubviews() {
        super.layoutSubviews()
        let offset = bottomOffset
        if sticksToBottom, !isTracking, !isDecelerating, abs(contentOffset.y - offset) > 1 {
            contentOffset.y = offset
        }
    }

    func jumpToBottom() {
        sticksToBottom = true
        contentOffset.y = bottomOffset
    }
}

private struct TimelineUpdateProfile {
    let stage: String
    let start = DispatchTime.now().uptimeNanoseconds
    init(_ stage: String) { self.stage = stage }
    func finish() {
        #if DEBUG
        if ProcessInfo.processInfo.environment["OPENVAALA_STREAM_PROFILE"] == "1" {
            Logger(subsystem: "cat.vaala.openvaala", category: "stream-profile")
                .notice("\(stage, privacy: .public)=\(DispatchTime.now().uptimeNanoseconds - start, privacy: .public)")
        }
        #endif
    }
}


struct MCPServiceRow: View {
    let service: MCPServerInfo

    private var status: (String, Color) {
        switch service.state.rawValue {
        case "connected": ("已连接", AppTheme.successText)
        case "connecting": ("连接中", AppTheme.warningText)
        case "failed": ("连接失败", AppTheme.dangerText)
        default: (service.state.rawValue, AppTheme.secondaryInk)
        }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 5) {
            HStack {
                Text(service.serverID).foregroundStyle(.primary)
                Spacer(minLength: 8)
                Text(status.0).foregroundStyle(status.1)
            }
            HStack(spacing: 10) {
                Text(service.executorID)
                Text(service.required ? "必需" : "可选")
                Text("\(service.tools?.count ?? 0) 个工具")
            }.font(.footnote).foregroundStyle(AppTheme.secondaryInk)
        }
    }
}
