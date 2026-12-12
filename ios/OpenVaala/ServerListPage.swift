import CryptoKit
import PhotosUI
import RuntimeClient
import RuntimeProtocol
import SwiftUI

struct ConversationWorkspace: View {
    let library: ServerLibrary
    let workspaceDefaults: UserDefaults
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @AppStorage("workspace.conversation") private var savedRoute = Data()
    @AppStorage("appearance.bodyFont") private var bodyFont = MarkdownFont.system
    @AppStorage("appearance.headingFont") private var headingFont = MarkdownFont.system
    @State private var showsDrawer = false
    @GestureState(resetTransaction: Transaction(animation: .smooth(duration: 0.27))) private var drawerDrag: CGFloat = 0
    @State private var firstCanvasID = UUID()
    @State private var path: [WorkspaceDestination] = []
    @State private var workspaces: [WorkspaceKey: ConversationWorkspaceItems] = [:]
    @State private var showsWorkspace = false
    @State private var resourceToClose: WorkspaceDestination?
    @State private var workspaceError: String?

    private struct WorkspaceKey: Hashable {
        let serverID: String
        let conversationID: ConversationID
        init(_ route: ConversationRoute) { serverID = route.serverID; conversationID = route.conversationID }
    }

    private struct WorkspaceConnection: Equatable {
        let profileID: ServerProfile.ID
        let serverID: String?
        let connectionID: ObjectIdentifier?
    }

    private var workspace: ConversationWorkspaceItems? { route.flatMap { workspaces[WorkspaceKey($0)] } }
    private var workspaceConnections: [WorkspaceConnection] {
        library.profiles.map { .init(profileID: $0.id, serverID: library.serverID(for: $0.id), connectionID: library.connections[$0.id].map(ObjectIdentifier.init)) }
    }
    private var terminalList: [TerminalItem]? {
        guard let route else { return nil }
        return library.runningTerminals(for: route.profileID, conversationID: route.conversationID)
    }
    private var childSelection: Binding<SessionID?> {
        Binding(get: { if case .child(let id) = path.last { return id }; return nil },
                set: { if let id = $0 { selectDestination(.child(id)) } })
    }
    @State private var showsServers = false
    @State private var showsGlobalSettings = false
    @State private var savedSettingsServers: [ServerProfile.ID: String] = [:]
    @State private var settingsRevision = 0
    @State private var editing: ServerEditor?
    @State private var editingSavedServer: ServerEditor?
    @State private var showsArchive = false
    @State private var archivedSearch = ""
    @State private var renameTarget: RenameTarget?
    @State private var deleteTarget: DeleteTarget?
    @State private var listActionError: String?
    @State private var forkDraft: ConversationForkDraft?
    private var archiveFilter: ServerListFilter { .init(search: archivedSearch.trimmingCharacters(in: .whitespacesAndNewlines), source: library.filter.source, archived: true) }
    @State private var drawerSearch = ""
    @State private var grouping = ConversationGrouping.project
    @FocusState private var searchFocused: Bool

    private var route: ConversationRoute? { try? JSONDecoder().decode(ConversationRoute.self, from: savedRoute) }

    var body: some View {
        let workspaceToSync = workspace
        GeometryReader { viewport in
            let drawerWidth = min(viewport.size.width * 0.84, 340)
            let distance = min(drawerWidth, max(0, (showsDrawer ? drawerWidth : 0) + drawerDrag))
            let fraction = distance / drawerWidth
            ZStack(alignment: .leading) {
                NavigationStack(path: $path) {
                    canvas.navigationBarTitleDisplayMode(.inline)
                        .navigationDestination(for: WorkspaceDestination.self, destination: workspaceDestination)
                }
                    .frame(width: viewport.size.width, height: viewport.size.height)
                    .offset(x: reduceMotion ? 0 : 32 * fraction)
                    .accessibilityHidden(showsDrawer)
                    .overlay(alignment: .trailing) {
                        if distance > 0 {
                            Button { setDrawer(false) } label: {
                                Color.black.opacity(0.34 * fraction).contentShape(Rectangle())
                            }
                            .frame(width: viewport.size.width - distance)
                            .ignoresSafeArea(.container, edges: [.top, .bottom])
                            .buttonStyle(.plain).accessibilityLabel("关闭对话列表")
                            .accessibilityIdentifier("close-conversation-drawer")
                            .accessibilityAction(.escape) { setDrawer(false) }
                        }
                    }
                drawer.frame(width: drawerWidth)
                    .offset(x: reduceMotion ? 0 : distance - drawerWidth)
                    .opacity(reduceMotion ? fraction : (distance > 0 ? 1 : 0))
                    .allowsHitTesting(showsDrawer)
                    .accessibilityHidden(!showsDrawer)
            }
            .coordinateSpace(.named("workspace"))
            .simultaneousGesture(
                DragGesture(minimumDistance: 14, coordinateSpace: .named("workspace"))
                    .updating($drawerDrag) { value, drag, _ in
                        if canDragDrawer(value) { drag = value.translation.width }
                    }
                    .onEnded { value in
                        guard canDragDrawer(value) else { return }
                        let projected = (showsDrawer ? drawerWidth : 0) + value.predictedEndTranslation.width
                        setDrawer(projected > drawerWidth / 2)
                    }, including: path.isEmpty && !library.profiles.isEmpty ? .all : .subviews
            )
        }
        .background(AppTheme.canvas.ignoresSafeArea())
        .onChange(of: isSavedRouteInvalid, initial: true) { _, invalid in
            if invalid { savedRoute = Data(); path.removeAll() }
        }
        .onChange(of: library.selectedProfileID) { _, _ in
            if route == nil { firstCanvasID = UUID() }
        }
        .task(id: workspaceConnections) { await registerWorkspaces() }
        .task(id: route.map(WorkspaceKey.init)) { await registerWorkspaces() }
        .task(id: workspaceToSync.map(ObjectIdentifier.init)) { await workspaceToSync?.runMain() }
        .onChange(of: terminalList?.map(\.terminalID), initial: true) { _, _ in workspace?.updateTerminals(terminalList) }
        .onChange(of: workspace?.terminals.map { $0.session?.phase }) { _, _ in workspace?.updateTerminals(terminalList) }
        .onChange(of: workspace?.sideConversations.map(\.id)) { _, ids in
            if case .side(let id) = path.last, ids?.contains(id) != true { path.removeAll() }
        }
        .onChange(of: workspace?.notice) { _, notice in
            if let notice { workspaceError = notice; workspace?.notice = nil }
        }
        .sheet(isPresented: $showsWorkspace) {
            if let workspace {
                WorkspaceSheet(workspace: workspace, selection: path.last,
                    onSelect: { showsWorkspace = false; selectDestination($0) },
                    onCreateTerminal: { showsWorkspace = false; Task { await createTerminal(in: workspace) } },
                    onCreateSide: {
                        showsWorkspace = false
                        Task {
                            do { try await createSide("", in: workspace) }
                            catch { workspaceError = error.localizedDescription }
                        }
                    },
                    onCloseResource: { resourceToClose = $0 },
                    onOpenDetached: { id in showsWorkspace = false; await openRelated(id, from: workspace.route, connection: workspace.connection) })
                .presentationDetents([.medium, .large]).presentationBackground(AppTheme.sheet)
                .tint(.primary)
                .confirmationDialog(closeTitle, isPresented: closeConfirmation, titleVisibility: .visible) {
                    closeAction
                }
            }
        }
        .confirmationDialog(closeTitle, isPresented: Binding(get: { resourceToClose != nil && !showsWorkspace }, set: { if !$0 && !showsWorkspace { resourceToClose = nil } }), titleVisibility: .visible) { closeAction }
        .alert("工作区", isPresented: Binding(get: { workspaceError != nil }, set: { if !$0 { workspaceError = nil } })) {
            Button("完成", role: .cancel) {}
        } message: { Text(workspaceError ?? "") }
        .environment(\.markdownFonts, MarkdownFonts(body: bodyFont, heading: headingFont))
        .sheet(isPresented: $showsServers) { serverSheet.presentationDetents([.medium, .large]).presentationBackground(AppTheme.sheet) }
        .sheet(item: $editing) { ServerEditorPage(library: library, editor: $0) }
        .sheet(isPresented: $showsGlobalSettings, onDismiss: {
            if route == nil, let profileID = library.selectedProfileID, let serverID = library.serverID(for: profileID),
               savedSettingsServers[profileID] == serverID { settingsRevision += 1 }
            savedSettingsServers.removeAll()
        }) {
            GlobalSettingsPage(library: library, workspaceProfileID: route?.profileID ?? library.selectedProfileID,
                conversation: workspace?.mainScreen?.conversation != nil ? route : nil) { server in
                    savedSettingsServers[server.profileID] = server.serverID
                }
                .presentationBackground(AppTheme.sheet)
        }
        .sheet(isPresented: $showsArchive) { archiveSheet }
        .alert("重命名", isPresented: Binding(get: { !showsArchive && renameTarget != nil }, set: { if !$0 { renameTarget = nil } })) { renameActions }
        .alert(deleteTarget?.title ?? "删除", isPresented: Binding(get: { !showsArchive && deleteTarget != nil }, set: { if !$0 { deleteTarget = nil } })) { deleteActions } message: { Text("删除后无法恢复。") }
        .alert("操作失败", isPresented: Binding(get: { !showsArchive && listActionError != nil }, set: { if !$0 { listActionError = nil } })) {} message: { Text(listActionError ?? "") }
        .task(id: drawerSearch) {
            if !drawerSearch.isEmpty { try? await Task.sleep(for: .milliseconds(250)) }
            if !Task.isCancelled { await library.setSearch(drawerSearch) }
        }
    }

    @ViewBuilder private var canvas: some View {
        if library.profiles.isEmpty {
            VStack(spacing: 13) {
                Image(systemName: "server.rack").font(.system(size: 31, weight: .light)).padding(.bottom, 4)
                Text("还没有服务器").font(.system(size: 23, weight: .semibold))
                Text("连接一台 OpenVaala 服务器，即可开始对话。")
                    .font(.subheadline).foregroundStyle(.secondary).multilineTextAlignment(.center)
                Button("添加服务器") { editing = ServerEditor() }
                    .font(.subheadline.weight(.semibold)).foregroundStyle(AppTheme.actionInk)
                    .padding(.horizontal, 22).frame(height: 44)
                    .background(AppTheme.actionFill, in: Capsule()).buttonStyle(.plain).padding(.top, 8)
            }.padding(28).frame(maxWidth: .infinity, maxHeight: .infinity)
                .toolbar { ToolbarItem(placement: .topBarTrailing) { globalSettingsButton } }
        } else if let route, !isSavedRouteInvalid {
            if let workspace, let connection = library.connections[route.profileID], workspace.connection === connection {
                ConversationPage(sessionRoute: route, connection: connection, pushedSession: childSelection,
                    onDrawer: { setDrawer(true) }, onNewConversation: startNewConversation,
                    onMissing: { if self.route == route { startNewConversation() } },
                    serverName: library.profiles.first { $0.id == route.profileID }?.displayName ?? route.profileID,
                    onFork: { startNewConversation(fork: $0) },
                    onOpenConversation: { id in await openRelated(id, from: route, connection: connection) },
                    onConversationChanged: { await library.refresh() },
                    onRestore: { try await setArchiveState(false, route, connection: connection) },
                    updateList: { library.recordResult($0, serverID: route.serverID) },
                    sync: workspace.mainSync, onWorkspace: { showsWorkspace = true },
                    onSideConversation: { try await createSide($0, in: workspace) })
                    .id(ObjectIdentifier(workspace))
            } else {
                Group {
                    if library.status(for: route.profileID) == .connecting || library.status(for: route.profileID) == nil {
                        ProgressView("正在连接服务器")
                    } else {
                        ContentUnavailableView("服务器未连接", systemImage: "wifi.slash")
                    }
                }
                .navigationTitle(route.title)
                .toolbar {
                    ToolbarItem(placement: .topBarLeading) { drawerButton { setDrawer(true) } }
                    ToolbarItem(placement: .topBarTrailing) { newConversationButton(action: startNewConversation) }
                }
            }
        } else {
            let canvasID = firstCanvasID
            NewConversationCanvas(library: library, forkDraft: $forkDraft, settingsRevision: settingsRevision, onDrawer: { setDrawer(true) }) { destination in
                if firstCanvasID == canvasID, library.selectedProfileID == destination.profileID,
                   library.serverID(for: destination.profileID) == destination.serverID { open(destination) }
                Task { await library.refresh() }
            }
            .id(canvasID)
        }
    }

    private func registerWorkspaces() async {
        // 1. 移除档案或连接已更换的工作区，等待其原任务结束。
        for (key, workspace) in workspaces where !library.profiles.contains(where: { $0.id == workspace.route.profileID }) ||
            library.connections[workspace.route.profileID] !== workspace.connection || library.serverID(for: workspace.route.profileID) != workspace.route.serverID {
            workspaces[key] = nil
            if route.map(WorkspaceKey.init) == key { path.removeAll() }
            await workspace.stop()
        }
        // 2. 恢复本次打开的工作区，保留仍在使用同一连接的其它工作区。
        guard !Task.isCancelled, let route, let connection = library.connections[route.profileID], library.serverID(for: route.profileID) == route.serverID else { return }
        let key = WorkspaceKey(route)
        if workspaces[key] == nil {
            let workspace = ConversationWorkspaceItems(route: route, connection: connection, defaults: workspaceDefaults)
            workspaces[key] = workspace
            workspace.restore()
            workspace.updateTerminals(terminalList)
        }
    }

    @ViewBuilder private func workspaceDestination(_ destination: WorkspaceDestination) -> some View {
        if let workspace {
            let route = workspace.route
            let connection = workspace.connection
            switch destination {
            case .child(let id):
                if let screen = workspace.mainScreen, let root = screen.rootSessionID, let info = screen.sessions[id] {
                    ConversationPage(root: root, info: info, connection: connection,
                        draftKey: .init(serverID: route.serverID, conversationID: route.conversationID),
                        executorID: route.executorID, workspaceDirectory: route.workspaceDirectory,
                        serverName: library.profiles.first { $0.id == route.profileID }?.displayName ?? route.profileID,
                        onOpenConversation: { await openRelated($0, from: route, connection: connection) },
                        onWorkspace: { showsWorkspace = true }).id(id)
                }
            case .terminal(let id):
                if let terminal = workspace.terminals.first(where: { $0.id == id }), let session = terminal.session, let canvas = terminal.canvas {
                    TerminalPage(session: session, canvas: canvas, onWorkspace: { showsWorkspace = true },
                        onClose: { resourceToClose = destination }, onRestart: {
                            let newID = workspace.openTerminal(executorID: terminal.executorID, directory: terminal.directory)
                            selectDestination(.terminal(newID))
                            Task { try? await workspace.closeTerminal(terminal) }
                        }).id(id)
                }
            case .side(let id):
                if let side = workspace.sideConversations.first(where: { $0.id == id }) {
                    ConversationPage(side: side, route: route, connection: connection, onWorkspace: { showsWorkspace = true }).id(id)
                }
            }
        }
    }

    private func selectDestination(_ destination: WorkspaceDestination?) {
        guard path.last != destination else { return }
        if let destination {
            if case .terminal(let id) = destination, let workspace, let terminal = workspace.terminals.first(where: { $0.id == id }) {
                workspace.showTerminal(terminal)
            }
            path = [destination]
        } else { path.removeAll() }
    }

    private func createSide(_ question: String, in workspace: ConversationWorkspaceItems) async throws {
        guard let screen = workspace.mainScreen, SideConversation.canOpen(screen), let source = screen.conversation else {
            throw WorkspaceItemError.unavailable
        }
        let id = try await workspace.openSideConversation(question: question, source: source)
        if self.workspace === workspace { selectDestination(.side(id)) }
    }

    private func createTerminal(in workspace: ConversationWorkspaceItems) async {
        let route = workspace.route
        let settings = (try? await workspace.connection.call(RuntimeMethods.conversationRead,
            .init(conversationID: route.conversationID)))?.conversation.executorSettings
        guard self.workspace === workspace else { return }
        let executor = settings?.defaultExecutorID ?? route.workspaceExecutorID
        let directory = settings == nil ? route.workspaceDirectory : settings?.workspaceDirectories?[executor]
        selectDestination(.terminal(workspace.openTerminal(executorID: executor, directory: directory ?? "")))
    }

    private var closeTitle: String {
        if case .terminal = resourceToClose { return "结束终端中的进程？" }
        return "关闭旁支并中断其中正在运行的轮次？"
    }

    private var closeConfirmation: Binding<Bool> {
        Binding(get: { resourceToClose != nil }, set: { if !$0 { resourceToClose = nil } })
    }

    @ViewBuilder private var closeAction: some View {
        Button("确认关闭", role: .destructive) {
            guard let destination = resourceToClose, let workspace else { return }
            resourceToClose = nil
            Task {
                do {
                    switch destination {
                    case .terminal(let id):
                        if let terminal = workspace.terminals.first(where: { $0.id == id }) { try await workspace.closeTerminal(terminal) }
                    case .side(let id): await workspace.closeSideConversation(id)
                    case .child: return
                    }
                    if path.last == destination { path.removeAll() }
                } catch { workspaceError = error.localizedDescription }
            }
        }
        Button("取消", role: .cancel) {}
    }

    private var isSavedRouteInvalid: Bool {
        guard let route else { return false }
        if !library.profiles.contains(where: { $0.id == route.profileID }) { return true }
        if let serverID = library.serverID(for: route.profileID), serverID != route.serverID { return true }
        let status = library.status(for: route.profileID)
        return status == .unauthorized || status == .untrustedTarget || status == .incompatible
    }

    private func canDragDrawer(_ value: DragGesture.Value) -> Bool {
        let motion = value.translation
        return abs(motion.width) > abs(motion.height) * 1.35 && (showsDrawer || value.startLocation.x <= 28)
    }

    // 打开指定对话，并保留这台服务器与它的工作环境作为新对话默认值。
    private func open(_ destination: ConversationRoute) {
        // 1. 保存对话路由与工作环境，退出抽屉。
        library.select(destination.profileID)
        library.rememberNewConversationEnvironment(.init(agentName: destination.agentName,
            executorID: destination.workspaceExecutorID, directory: destination.workspaceDirectory), for: destination.serverID)
        firstCanvasID = UUID()
        forkDraft = nil
        path.removeAll()
        savedRoute = (try? JSONEncoder().encode(destination)) ?? Data()
        setDrawer(false)
    }

    private func startNewConversation() { startNewConversation(fork: nil) }

    private func startNewConversation(fork: ConversationForkDraft?) {
        if let destination = fork?.source ?? route { library.select(destination.profileID) }
        forkDraft = fork
        firstCanvasID = UUID()
        path.removeAll()
        savedRoute = Data()
        setDrawer(false)
    }

    private func openRelated(_ id: ConversationID, from route: ConversationRoute, connection: RuntimeConnection) async {
        do {
            let result = try await connection.call(RuntimeMethods.conversationRead, .init(conversationID: id))
            let root = try await connection.call(RuntimeMethods.sessionGet,
                .init(sessionID: result.conversation.rootSessionID))
            guard self.route == route else { return }
            open(ConversationRoute(serverID: route.serverID, profileID: route.profileID, conversation: result.conversation, root: root.session))
        } catch { listActionError = error.localizedDescription }
    }

    // 打开或关上抽屉，同时结束刚才的输入焦点。
    private func setDrawer(_ shown: Bool) {
        // 1. 消除键盘焦点，再切换抽屉位置。
        guard showsDrawer != shown else { return }
        searchFocused = false
        if shown { UIApplication.shared.sendAction(#selector(UIResponder.resignFirstResponder), to: nil, from: nil, for: nil) }
        UISelectionFeedbackGenerator().selectionChanged()
        withAnimation(reduceMotion ? .easeInOut(duration: 0.16) : .smooth(duration: 0.27)) { showsDrawer = shown }
    }

    private var drawer: some View {
        VStack(spacing: 0) {
            drawerControls.padding(.horizontal, 16).padding(.top, 10).padding(.bottom, 12)
            drawerHistory
            Rectangle().fill(AppTheme.hairline).frame(height: 0.5)
            drawerFooter.padding(.horizontal, 16).padding(.vertical, 8)
        }
        .frame(maxHeight: .infinity)
        .background(AppTheme.canvas
            .ignoresSafeArea(.container, edges: [.top, .bottom]))
        .overlay(alignment: .trailing) {
            Rectangle().fill(Color(uiColor: .separator).opacity(0.6)).frame(width: 0.5)
                .ignoresSafeArea(.container, edges: [.top, .bottom]).allowsHitTesting(false)
        }
    }

    private var drawerControls: some View {
        VStack(spacing: 10) {
            HStack(spacing: 4) {
                HStack(spacing: 8) {
                    Image(systemName: "magnifyingglass").font(.system(size: 14, weight: .medium)).foregroundStyle(.secondary)
                    TextField("搜索对话", text: $drawerSearch).font(.system(size: 15)).focused($searchFocused)
                        .submitLabel(.search).onSubmit { searchFocused = false }.autocorrectionDisabled().accessibilityIdentifier("conversation-search")
                    if !drawerSearch.isEmpty {
                        Button("清空搜索", systemImage: "xmark.circle.fill") { drawerSearch = "" }
                            .labelStyle(.iconOnly).foregroundStyle(.secondary).buttonStyle(.plain)
                    }
                }.padding(.horizontal, 12).frame(height: 38).background(AppTheme.selection, in: Capsule())
                Menu {
                    ForEach(ServerListSource.allCases, id: \.self) { source in
                        Button { Task { await library.setSource(source) } } label: {
                            Label(source.title, systemImage: library.filter.source == source.rawValue ? "checkmark" : "circle")
                        }.accessibilityAddTraits(library.filter.source == source.rawValue ? .isSelected : [])
                    }
                    if library.profiles.count > 1 {
                        Menu("显示服务器", systemImage: "server.rack") {
                            ForEach(library.profiles) { profile in
                                let visible = !library.hiddenProfiles.contains(profile.id)
                                Button { library.toggleServerVisibility(profile.id) } label: {
                                    Label(profile.displayName, systemImage: visible ? "checkmark" : "eye.slash")
                                }
                            }
                        }
                    }
                    Button("已归档", systemImage: "archivebox") {
                        searchFocused = false; archivedSearch = ""; showsArchive = true
                    }
                } label: {
                    let isFiltered = library.filter.source != "local" || !library.hiddenProfiles.isEmpty
                    Image(systemName: "line.3.horizontal.decrease")
                        .font(.system(size: 15, weight: .medium)).foregroundStyle(isFiltered ? AppTheme.actionInk : .primary)
                        .frame(width: 38, height: 38).background(isFiltered ? AppTheme.actionFill : AppTheme.selection, in: Circle())
                        .frame(width: 44, height: 44).contentShape(Rectangle())
                }.accessibilityLabel("筛选对话").accessibilityIdentifier("drawer-filter")
            }
            Picker("分组方式", selection: $grouping) {
                ForEach(ConversationGrouping.allCases, id: \.self) { Text($0.rawValue).tag($0) }
            }.pickerStyle(.segmented)
            ForEach(library.visibleProfiles.filter { profile in
                switch library.listStatus(for: profile.id) {
                case .listFailed, .unauthorized, .untrustedTarget, .credentialsUnavailable, .incompatible, .disconnected, .reconnecting: true
                default: false
                }
            }) { profile in
                serverNotice(profile)
            }

        }
    }

    private func serverNotice(_ profile: ServerProfile) -> some View {
        let status = library.listStatus(for: profile.id)
        return HStack(spacing: 6) {
            Image(systemName: "exclamationmark.circle").foregroundStyle(.orange)
            Text(profile.displayName).lineLimit(1)
            Text(status.title).lineLimit(1)
            Spacer(minLength: 0)
            if case .listFailed = status {
                Button("重试") { Task { await library.retryList(for: profile.id) } }
                    .accessibilityIdentifier("retry-server-list-\(profile.id)")
            } else if status == .reconnecting, let connection = library.connections[profile.id] {
                Button("立即重连") { Task { await connection.reconnect() } }
            } else if status.editsCredentials {
                Button("编辑") { editing = ServerEditor(profile: profile) }
                    .accessibilityIdentifier("edit-server-credentials")
            }
        }.font(.footnote).foregroundStyle(.secondary).frame(minHeight: 28)
            .accessibilityIdentifier("server-status-notice")
    }

    private var drawerHistory: some View {
        let sections = library.rows(groupedBy: grouping)
        let showsServer = library.profiles.count > 1
        return ScrollView {
            LazyVStack(alignment: .leading, spacing: 2, pinnedViews: [.sectionHeaders]) {
                if sections.isEmpty {
                    Text(drawerSearch.isEmpty ? "暂无对话" : "未找到对话")
                        .font(.footnote).foregroundStyle(.secondary).padding(.vertical, 10)
                }
                ForEach(sections) { section in
                    Section {
                        if !library.isProjectCollapsed(section.id) {
                            ForEach(section.rows) { row in
                                Button { open(row.id) } label: { conversationRow(row, showsServer: showsServer) }
                                    .buttonStyle(.plain).contextMenu { conversationMenu(row) }
                                    .accessibilityIdentifier("drawer-conversation-\(row.id.conversationID)")
                            }
                        }
                    } header: { sectionHeader(section, showsServer: showsServer) }

                }
                ForEach(library.visibleProfiles) { profile in
                    let key = ServerListKey(profileID: profile.id, filter: library.filter)
                    if library.status(for: profile.id) == .connected,
                       let page = library.pages[key], page.canLoadNext {
                        Button {
                            Task { try? await library.loadNextPage(for: key) }
                        } label: {
                            HStack(spacing: 8) { Text("加载更多"); if showsServer { Text(profile.displayName).foregroundStyle(.secondary) } }
                                .font(.footnote).padding(.horizontal, 9).frame(minHeight: 44).contentShape(Rectangle())
                        }
                        .task(id: showsDrawer ? page.nextCursor?.id : nil) {
                            if showsDrawer { try? await library.loadNextPage(for: key) }
                        }
                    }
                }
            }.padding(.horizontal, 16).padding(.bottom, 10)
        }
        .scrollIndicators(.hidden)
        .scrollDismissesKeyboard(.immediately)
        .refreshable { await library.refresh() }
    }

    private func conversationRow(_ row: ConversationRow, showsServer: Bool) -> some View {
        let selected = route?.serverID == row.id.serverID && route?.conversationID == row.id.conversationID
        let path = grouping == .time ? (row.entry.rootSession.external?.cwd ?? row.id.workspaceDirectory) : nil
        let subtitle = (showsServer && grouping == .time) || path != nil
        return VStack(alignment: .leading, spacing: 3) {
            HStack(spacing: 5) {
                Text(row.title).font(.system(size: 15, weight: selected ? .medium : .regular))
                    .foregroundStyle(.primary).lineLimit(1)
                Spacer(minLength: 4)
                if row.isRunning == true {
                    ProgressView().controlSize(.mini).frame(width: 14, height: 14).accessibilityLabel("运行中")
                } else if let icon = row.statusIcon {
                    Image(systemName: icon).font(.system(size: 11))
                        .foregroundStyle(row.lastResult == .failed ? Color.red : Color.orange)
                        .frame(width: 14, height: 14)
                        .accessibilityLabel(row.statusLabel ?? "")
                }
                if let stamp = row.entry.conversation.updatedAt {
                    Text(relativeConversationTime(stamp)).font(.system(size: 12)).foregroundStyle(.secondary).fixedSize()
                }
            }
            if subtitle {
                HStack(spacing: 8) {
                    if showsServer { Text(row.serverName) }
                    if let path { Text(directoryName(path)) }
                }.font(.system(size: 12)).foregroundStyle(.secondary).lineLimit(1)
            }
        }
        .padding(.horizontal, 9).frame(height: 44)
        .background(selected ? AppTheme.selection : .clear, in: .rect(cornerRadius: 10))
        .contentShape(Rectangle()).accessibilityAddTraits(selected ? .isSelected : [])
    }

    private func sectionHeader(_ section: ConversationSection, showsServer: Bool) -> some View {
        let name = HStack(spacing: 6) {
            Text(section.title).fontWeight(.medium)
            if showsServer, let detail = section.detail { Text(detail) }
        }.font(.system(size: 12)).foregroundStyle(.secondary).lineLimit(1)
        return HStack(spacing: 0) {
            if case .project(let profileID, let executor, let directory) = section.id, !directory.isEmpty {
                Button { library.toggleProjectCollapse(section.id) } label: {
                    HStack(spacing: 6) {
                        name
                        Image(systemName: library.isProjectCollapsed(section.id) ? "chevron.right" : "chevron.down")
                            .font(.system(size: 8, weight: .semibold)).foregroundStyle(.secondary)
                        Spacer(minLength: 0)
                    }.frame(minHeight: 44).contentShape(Rectangle())
                }.buttonStyle(.plain).accessibilityIdentifier("drawer-project-\(directory)")
                .contextMenu {
                    if let connection = library.connections[profileID] {
                        let params = ProjectParams(executorID: executor, directory: directory)
                        Button("重命名项目", systemImage: "pencil") {
                            renameTarget = .init(value: section.project?.name ?? section.title, operation: .project(connection, params))
                        }
                        if section.project?.hasConversations == false {
                            Button("删除项目", systemImage: "trash", role: .destructive) { deleteTarget = .project(connection, params) }
                        }
                    }
                }
                Button {
                    if let serverID = library.serverID(for: profileID) {
                        library.rememberNewConversationEnvironment(.init(agentName: library.newConversationEnvironment(for: serverID)?.agentName,
                            executorID: executor, directory: directory), for: serverID)
                    }
                    library.select(profileID)
                    forkDraft = nil; path.removeAll(); savedRoute = Data(); firstCanvasID = UUID(); setDrawer(false)
                } label: {
                    Image(systemName: "plus").font(.system(size: 13, weight: .medium)).foregroundStyle(.secondary)
                        .frame(width: 44, height: 44).contentShape(Rectangle())
                }.buttonStyle(.plain).accessibilityLabel("在\(section.title)中新建对话").accessibilityIdentifier("project-new-conversation")
            } else {
                name.frame(maxWidth: .infinity, minHeight: 44, alignment: .leading)
            }
        }.padding(.leading, 9).background(AppTheme.canvas).accessibilityAddTraits(.isHeader)
    }

    @ViewBuilder private func conversationMenu(_ row: ConversationRow) -> some View {
        if let connection = library.connections[row.profileID] {
            let archived = row.id.archived == true
            Button("重命名对话", systemImage: "pencil") {
                renameTarget = .init(value: row.entry.conversation.title ?? "", operation: .conversation(connection, row.id))
            }
            if !archived {
                Button("分叉对话", systemImage: "arrow.triangle.branch") { startNewConversation(fork: .init(source: row.id)) }
            }
            Button(archived ? "取消归档" : "归档", systemImage: archived ? "arrow.uturn.backward" : "archivebox") {
                Task { await setArchived(!archived, row.id, connection: connection) }
            }
            Button("删除对话", systemImage: "trash", role: .destructive) { deleteTarget = .conversation(connection, row.id) }
        }
    }

    private var archiveSheet: some View {
        NavigationStack {
            List {
                let rows = library.conversationRows(for: archiveFilter)
                if rows.isEmpty { Text("没有匹配的已归档对话").foregroundStyle(.secondary) }
                ForEach(rows) { row in
                    Button { showsArchive = false; open(row.id) } label: { conversationRow(row, showsServer: library.profiles.count > 1) }
                        .buttonStyle(.plain).contextMenu { conversationMenu(row) }
                        .accessibilityIdentifier("archived-conversation-\(row.id.conversationID)")
                }
                ForEach(library.visibleProfiles) { profile in
                    let key = ServerListKey(profileID: profile.id, filter: archiveFilter)
                    if let page = library.pages[key] {
                        if let error = page.error { Text(error).font(.footnote).foregroundStyle(.secondary) }
                        if page.canLoadNext {
                            Button("加载更多（\(profile.displayName)）") { Task { try? await library.loadNextPage(for: key) } }
                        }
                    }
                }
            }
            .searchable(text: $archivedSearch, placement: .navigationBarDrawer(displayMode: .always), prompt: "搜索已归档对话")
            .navigationTitle("已归档对话").navigationBarTitleDisplayMode(.inline)
            .toolbar { ToolbarItem(placement: .confirmationAction) { Button("完成") { showsArchive = false } } }
            .task(id: archiveFilter) {
                if !archiveFilter.search.isEmpty { try? await Task.sleep(for: .milliseconds(250)) }
                if !Task.isCancelled { await library.refresh(refreshProjects: false, listFilter: archiveFilter) }
            }
            .refreshable { await library.refresh(refreshProjects: false, listFilter: archiveFilter) }
            .alert("重命名", isPresented: Binding(get: { renameTarget != nil }, set: { if !$0 { renameTarget = nil } })) { renameActions }
            .alert(deleteTarget?.title ?? "删除", isPresented: Binding(get: { deleteTarget != nil }, set: { if !$0 { deleteTarget = nil } })) { deleteActions } message: { Text("删除后无法恢复。") }
            .alert("操作失败", isPresented: Binding(get: { listActionError != nil }, set: { if !$0 { listActionError = nil } })) {} message: { Text(listActionError ?? "") }
        }.tint(.primary).presentationDetents([.medium, .large]).presentationBackground(AppTheme.sheet)
    }

    private enum DeleteTarget {
        case conversation(RuntimeConnection, ConversationRoute)
        case project(RuntimeConnection, ProjectParams)
        var title: String { switch self { case .conversation: "删除对话？"; case .project: "删除项目？" } }
    }

    private struct RenameTarget { var value: String; let operation: DeleteTarget }

    @ViewBuilder private var renameActions: some View {
        TextField("名称", text: Binding(get: { renameTarget?.value ?? "" }, set: { renameTarget?.value = $0 }))
        Button("取消", role: .cancel) {}
        Button("确认") {
            guard let target = renameTarget else { return }
            let name = target.value.trimmingCharacters(in: .whitespacesAndNewlines)
            Task {
                do {
                    switch target.operation {
                    case .conversation(let connection, let route):
                        _ = try await connection.call(RuntimeMethods.conversationSetTitle, .init(conversationID: route.conversationID, title: name))
                    case .project(let connection, let params):
                        _ = try await connection.call(RuntimeMethods.projectSetName, .init(executorID: params.executorID, directory: params.directory, name: name))
                    }
                    await library.refresh()
                    if showsArchive { await library.refresh(refreshProjects: false, listFilter: archiveFilter) }
                } catch { listActionError = error.localizedDescription }
            }
        }.disabled(renameTarget?.value.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty != false)
    }

    @ViewBuilder private var deleteActions: some View {
        Button("取消", role: .cancel) {}
        Button("确认删除", role: .destructive) {
            guard let target = deleteTarget else { return }
            Task {
                do {
                    switch target {
                    case .conversation(let connection, let route):
                        _ = try await connection.call(RuntimeMethods.conversationDelete, .init(conversationID: route.conversationID))
                        library.removeCachedConversation(route)
                        if self.route?.serverID == route.serverID, self.route?.conversationID == route.conversationID { startNewConversation() }
                    case .project(let connection, let params):
                        _ = try await connection.call(RuntimeMethods.projectDelete, params)
                    }
                    await library.refresh()
                    if showsArchive { await library.refresh(refreshProjects: false, listFilter: archiveFilter) }
                } catch { listActionError = error.localizedDescription }
            }
        }
    }

    private func setArchived(_ archived: Bool, _ route: ConversationRoute, connection: RuntimeConnection) async {
        do { try await setArchiveState(archived, route, connection: connection) }
        catch { listActionError = error.localizedDescription }
    }

    private func setArchiveState(_ archived: Bool, _ route: ConversationRoute, connection: RuntimeConnection) async throws {
        _ = try await connection.call(RuntimeMethods.conversationSetArchived, .init(conversationID: route.conversationID, archived: archived))
        library.removeCachedConversation(route)
        if var opened = self.route, opened.serverID == route.serverID, opened.conversationID == route.conversationID {
            opened.archived = archived
            savedRoute = (try? JSONEncoder().encode(opened)) ?? Data()
        }
        await library.refresh()
        if showsArchive { await library.refresh(refreshProjects: false, listFilter: archiveFilter) }
    }

    private var drawerFooter: some View {
        let online = library.profiles.filter { library.status(for: $0.id) == .connected }
        return HStack(spacing: 8) {
            Button { searchFocused = false; showsServers = true } label: {
                HStack(spacing: 8) {
                    Circle().fill(online.isEmpty ? (library.profiles.contains { library.status(for: $0.id) == .reconnecting } ? Color.orange : Color.gray) :
                        (online.count == library.profiles.count ? Color.green : Color.orange)).frame(width: 8, height: 8)
                    Image(systemName: "server.rack").font(.system(size: 14, weight: .medium))
                    VStack(alignment: .leading, spacing: 2) {
                        Text(library.profiles.count == 1 ? (library.profiles.first?.displayName ?? "服务器") : "\(online.count) 台在线")
                            .font(.system(size: 14, weight: .medium)).lineLimit(1)
                        if library.profiles.count == 1, let profile = library.profiles.first, let route = library.worldRoute(for: profile.id) {
                            Text(route.instanceHost).font(.caption2).foregroundStyle(.secondary).lineLimit(1)
                        }
                    }
                    Image(systemName: "chevron.right").font(.system(size: 9, weight: .semibold)).foregroundStyle(.secondary)
                }.padding(.horizontal, 12).frame(height: 36).background(AppTheme.quietFill, in: Capsule())
                    .frame(minHeight: 44).contentShape(Rectangle())
            }.accessibilityLabel("服务器").accessibilityIdentifier("server-management")
            Spacer(minLength: 0)
            globalSettingsButton
        }.buttonStyle(.plain).foregroundStyle(.primary)
    }

    private var globalSettingsButton: some View {
        Button { searchFocused = false; showsGlobalSettings = true } label: {
            Label("设置", systemImage: "gearshape")
                .font(.system(size: 14, weight: .medium))
                .padding(.horizontal, 12).frame(height: 36)
                .background(AppTheme.quietFill, in: Capsule())
                .frame(minHeight: 44).contentShape(Rectangle())
        }.accessibilityIdentifier("global-settings")
    }

    private var serverSheet: some View {
        NavigationStack {
            List {
                ForEach(library.profiles) { profile in
                    let status = library.listStatus(for: profile.id)
                    HStack(spacing: 10) {
                        Button {
                            if library.selectedProfileID != profile.id { startNewConversation() }
                            library.select(profile.id)
                            showsServers = false
                        } label: {
                            HStack(spacing: 10) {
                                Circle().fill(status.tint)
                                    .frame(width: 8, height: 8)
                                VStack(alignment: .leading, spacing: 4) {
                                    Text(profile.displayName).lineLimit(1)
                                    Text(status.title).font(.caption).foregroundStyle(.secondary)
                                    if let route = library.worldRoute(for: profile.id) {
                                        ViewThatFits(in: .horizontal) {
                                            HStack(spacing: 8) {
                                                Text(route.label).fixedSize()
                                                Text(route.instanceHost).fixedSize().accessibilityIdentifier("world-active-route")
                                            }
                                            VStack(alignment: .leading, spacing: 2) {
                                                Text(route.label)
                                                Text(route.instanceHost).accessibilityIdentifier("world-active-route")
                                            }
                                        }.font(.caption).foregroundStyle(.secondary)
                                    }
                                }
                                Spacer(minLength: 4)
                            }.padding(.vertical, 4).frame(maxWidth: .infinity, minHeight: 44, alignment: .leading).contentShape(Rectangle())
                        }.buttonStyle(.plain).accessibilityAddTraits(library.selectedProfileID == profile.id ? .isSelected : [])
                        if case .listFailed = status {
                            Button("重试列表", systemImage: "arrow.clockwise") { Task { await library.retryList(for: profile.id) } }
                                .labelStyle(.iconOnly).buttonStyle(.borderless).frame(width: 44, height: 44)
                        }
                        if status == .reconnecting, let connection = library.connections[profile.id] {
                            Button("立即重连") { Task { await connection.reconnect() } }
                                .buttonStyle(.borderless).frame(minHeight: 44)
                                .accessibilityIdentifier("reconnect-server-\(profile.id)")
                        }
                        Button("编辑\(profile.displayName)", systemImage: "pencil") {
                            editingSavedServer = ServerEditor(profile: profile)
                        }.labelStyle(.iconOnly).buttonStyle(.borderless).frame(width: 44, height: 44)
                    }
                }
            }
            .navigationTitle("服务器").navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .confirmationAction) { Button("完成") { showsServers = false } }
                ToolbarItem(placement: .topBarLeading) {
                    Button("添加服务器", systemImage: "plus") { editingSavedServer = ServerEditor() }
                        .accessibilityIdentifier("add-server-toolbar")
                }
            }
            .sheet(item: $editingSavedServer) { editor in ServerEditorPage(library: library, editor: editor) }
        }
    }
    private func relativeConversationTime(_ stamp: Int64) -> String {
        let date = Date(timeIntervalSince1970: Double(stamp) / 1000)
        let now = Date.now
        let elapsed = max(0, Int(now.timeIntervalSince(date)))
        if elapsed < 60 { return "现在" }
        if elapsed < 3600 { return "\(elapsed / 60) 分钟前" }
        if elapsed < 86400 { return "\(elapsed / 3600) 小时前" }
        if elapsed < 604800 { return elapsed < 172800 ? "昨天" : "\(elapsed / 86400) 天前" }
        let format = Date.FormatStyle().locale(Locale(identifier: "zh-CN")).month(.defaultDigits).day()
        return date.formatted(Calendar.current.isDate(date, equalTo: now, toGranularity: .year) ? format : format.year())
    }

}

extension ServerListStatus {
    var title: String {
        switch self {
        case .inactive: "未激活"
        case .loading: "正在加载"
        case .connected: "已连接"
        case .reconnecting: "正在重连"
        case .unauthorized: "令牌无效"
        case .untrustedTarget: "无法验证目标身份，请重新核对链接"
        case .credentialsUnavailable: "无法读取令牌"
        case .incompatible: "协议不兼容"
        case .disconnected: "未连接"
        case .listFailed: "列表读取失败"
        }
    }

    var editsCredentials: Bool {
        switch self {
        case .unauthorized, .credentialsUnavailable: true
        default: false
        }
    }

    var tint: Color {
        switch self {
        case .connected: .green
        case .inactive, .loading: .gray
        case .untrustedTarget, .unauthorized: .red
        default: .orange
        }
    }
}

private struct ServerEditor: Identifiable {
    let id = UUID()
    var profile: ServerProfile?
}

private extension WorldRoute {
    var label: String {
        switch self { case .direct: "加密直连"; case .relay: "中继实例" }
    }

    var instanceHost: String {
        let address: String
        switch self { case .direct(let url): address = url; case .relay(_, let instance): address = instance }
        return worldEndpointHost(address)
    }
}

private func worldEndpointHost(_ address: String) -> String {
    guard let url = URLComponents(string: address), let host = url.host else { return "未知入口" }
    return url.port.map { "\(host):\($0)" } ?? host
}

private struct ServerEditorPage: View {
    let library: ServerLibrary
    let editor: ServerEditor
    @Environment(\.dismiss) private var dismiss
    @State private var name = ""
    @State private var address = ""
    @State private var worldTarget: WorldTarget?
    @State private var token = ""
    @FocusState private var tokenFocused: Bool
    @State private var allowsLocalPlaintext = false
    @State private var error: String?
    @State private var confirmsRemoval = false
    @State private var testing = false
    @State private var testResult: ConnectionStatus?
    @State private var showsScanner = false
    @State private var photo: PhotosPickerItem?
    @State private var detent: PresentationDetent = .large

    private var existingProfile: ServerProfile? {
        guard let worldTarget else { return editor.profile }
        let id = ServerProfile(worldTarget: worldTarget, name: "", allowsLocalPlaintext: false).id
        return library.profiles.first { $0.id == id }
    }

    private var canImport: Bool {
        if let profile = editor.profile, case .direct = profile.endpoint { return false }
        return true
    }

    var body: some View {
        NavigationStack {
            Form {
                if worldTarget == nil && canImport { Section("远程访问") { worldImportActions } }
                Section(worldTarget == nil ? "普通直连" : "确认远程服务器") {
                    TextField("显示名称（可选）", text: $name, prompt: worldTarget.map { Text($0.displayName) })
                        .textContentType(.name).frame(minHeight: 32)
                    if let worldTarget {
                        worldDetails(worldTarget)
                    } else {
                        TextField("服务器地址", text: Binding(get: { address }, set: updateAddress), prompt: Text("wss://serve.example.com"))
                            .accessibilityIdentifier("server-address")
                            .textContentType(.URL).keyboardType(.URL).autocorrectionDisabled().textInputAutocapitalization(.never)
                            .disabled(editor.profile != nil).frame(minHeight: 32)
                    }
                    if worldTarget != nil {
                        HStack(spacing: 12) {
                            Text("访问令牌")
                            tokenField(prompt: existingProfile == nil ? "请输入" : "留空则保留")
                                .multilineTextAlignment(.trailing).accessibilityLabel("访问令牌")
                        }
                    } else {
                        tokenField(prompt: existingProfile == nil ? "访问令牌" : "新令牌（留空则保留）")
                    }
                }
                if worldTarget != nil || editor.profile == nil {
                    Section {
                        Toggle("允许局域网明文连接", isOn: $allowsLocalPlaintext).tint(.green)
                            .accessibilityIdentifier("server-allow-lan").frame(minHeight: 32)
                    } footer: {
                        Text(worldTarget == nil ? "公共网络请使用 wss。仅在信任此局域网时启用 ws。" : "只在信任此网络时启用。无论经哪条入口拨号，对话始终端到端加密。")
                    }
                }
                Section {
                    Button {
                        testing = true
                    } label: {
                        if testing { ProgressView("正在测试连接") }
                        else { Label("测试连接", systemImage: "network") }
                    }.frame(minHeight: 32)
                        .disabled(testing || (worldTarget == nil && address.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty))
                    if testResult == .connected { Label("连接成功", systemImage: "checkmark.circle").foregroundStyle(.green) }
                    if let error { Label(error, systemImage: "exclamationmark.circle").foregroundStyle(.red) }
                }
                if worldTarget != nil {
                    Section {
                        DisclosureGroup(editor.profile == nil ? "更换远程链接" : "更新远程链接") {
                            worldImportActions
                            if editor.profile == nil {
                                Button("改用普通直连", systemImage: "server.rack") {
                                    worldTarget = nil; address = ""; token = ""; name = ""
                                    allowsLocalPlaintext = false; error = nil; testResult = nil
                                }.frame(minHeight: 32)
                            }
                        }.frame(minHeight: 32).disabled(testing)
                    }
                }
                if editor.profile != nil {
                    Button("删除服务器", role: .destructive) { confirmsRemoval = true }.frame(minHeight: 32)
                }
            }
            .navigationTitle(editor.profile == nil ? "添加服务器" : "编辑服务器")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button("取消") { token = ""; dismiss() } }
                ToolbarItem(placement: .confirmationAction) { Button("保存", action: save).disabled(testing) }
            }
            .onAppear {
                guard let profile = editor.profile else { return }
                name = profile.name
                allowsLocalPlaintext = profile.allowsLocalPlaintext
                switch profile.endpoint {
                case .direct(let url): address = url.absoluteString
                case .world(let target): worldTarget = target
                }
            }
            .onChange(of: token) { _, _ in if !testing { testResult = nil } }
            .onChange(of: allowsLocalPlaintext) { _, _ in if !testing { testResult = nil } }
            .sheet(isPresented: $showsScanner) { WorldLinkScannerPage(onImport: importWorldLink) }
            .task(id: photo) {
                guard let selected = photo else { return }
                let text = await WorldLinkScannerPage.readQRCode(selected)
                guard !Task.isCancelled else { return }
                photo = nil
                if let text { importWorldLink(text) } else { error = "未找到二维码，请重新选图。" }
            }
            .task(id: testing) { if testing { await test() } }
            .confirmationDialog("删除这台服务器和本机保存的令牌？", isPresented: $confirmsRemoval, titleVisibility: .visible) {
                Button("确认删除", role: .destructive) {
                    guard let profile = editor.profile else { return }
                    do { try library.remove(profile.id); token = ""; dismiss() }
                    catch { self.error = error.localizedDescription }
                }
            }
        }
        .tint(.primary).presentationDetents([.medium, .large], selection: $detent).presentationBackground(AppTheme.sheet)
        .presentationDragIndicator(.visible)
    }

    private func tokenField(prompt: String) -> some View {
        SecureField(prompt, text: $token)
            .focused($tokenFocused).autocorrectionDisabled().textInputAutocapitalization(.never)
            .frame(minHeight: 32)
    }

    @ViewBuilder private var worldImportActions: some View {
        Group {
            Button { showsScanner = true } label: {
                Label("扫描二维码", systemImage: "qrcode.viewfinder").frame(maxWidth: .infinity, minHeight: 44, alignment: .leading).contentShape(Rectangle())
            }.buttonStyle(.plain).accessibilityIdentifier("world-scan")
            PhotosPicker(selection: $photo, matching: .images) {
                Label("从照片选择", systemImage: "photo.on.rectangle").frame(maxWidth: .infinity, minHeight: 44, alignment: .leading).contentShape(Rectangle())
            }.buttonStyle(.plain).accessibilityIdentifier("world-photo")
            WorldLinkScannerPage.pasteRow(id: "world-paste", onPaste: importWorldLink)
        }.disabled(testing)
    }

    @ViewBuilder private func worldDetails(_ target: WorldTarget) -> some View {
        let fingerprint = SHA256.hash(data: target.publicKey).prefix(8).map { String(format: "%02X", $0) }.joined()
        VStack(alignment: .leading, spacing: 4) {
            Text("目标指纹").font(.caption).foregroundStyle(.secondary)
            Text(fingerprint).font(.subheadline.monospaced()).textSelection(.enabled)
        }.frame(minHeight: 32).accessibilityIdentifier("world-fingerprint")
        ForEach(Array(target.entries.directURLs.prefix(2).enumerated()), id: \.offset) { _, address in
            LabeledContent("加密直连", value: worldEndpointHost(address)).frame(minHeight: 32)
        }
        ForEach(Array(target.entries.relays.prefix(2).enumerated()), id: \.offset) { _, address in
            LabeledContent("中继入口", value: worldEndpointHost(address)).frame(minHeight: 32)
        }
        let remaining = max(0, target.entries.directURLs.count - 2) + max(0, target.entries.relays.count - 2)
        if remaining > 0 { Text("另有 \(remaining) 个入口").font(.footnote).foregroundStyle(.secondary) }
    }

    // 编辑器统一处理相机、图片和粘贴；只保留拆出的档案与临时令牌。
    private func importWorldLink(_ text: String) {
        // 1. 解析并检查是否仍是正在编辑的服务器。
        do {
            let parsed = try WorldTarget.parse(link: text.trimmingCharacters(in: .whitespacesAndNewlines))
            if let profile = editor.profile, case .world(let saved) = profile.endpoint, saved.publicKey != parsed.target.publicKey {
                error = "链接指向另一台服务器，请另行添加。"
                return
            }
            // 2. 切换到确认表单。同一公钥可以沿用已有档案的设置。
            if worldTarget?.publicKey != parsed.target.publicKey {
                worldTarget = parsed.target
                address = ""
                name = existingProfile?.name ?? ""
                allowsLocalPlaintext = existingProfile?.allowsLocalPlaintext ?? false
            } else {
                worldTarget = parsed.target
            }
            token = parsed.token ?? ""
            detent = .large
            error = nil
            testResult = nil
        } catch { self.error = WorldTarget.LinkError.invalidLink.localizedDescription }
    }

    private func updateAddress(_ input: String) {
        // 1. 在进入地址状态前分离令牌；遇到 World 标记不回退到普通 WS。
        testResult = nil
        if input.range(of: #"(?:[#?&])world(?:=|[#&]|$)"#, options: .regularExpression) != nil
            || URLComponents(string: input)?.queryItems?.contains(where: { $0.name == "world" }) == true
            || URLComponents(string: input)?.fragment?.range(of: #"(?:^|&)world(?:=|&|$)"#, options: .regularExpression) != nil {
            address = ""
            token = ""
            importWorldLink(input)
        } else if let parsed = Self.parseServerAddress(input), let pastedToken = parsed.token {
            token = pastedToken
            address = parsed.url.absoluteString
        } else {
            address = input
        }
    }

    // 拆出普通 Web URL 中的访问令牌，留下普通 WebSocket 地址。
    static func parseServerAddress(_ input: String) -> (url: URL, token: String?)? {
        // 1. 解析查询与片段后丢弃它们。
        guard var url = URLComponents(string: input.trimmingCharacters(in: .whitespacesAndNewlines)) else { return nil }
        var fragment = URLComponents()
        fragment.percentEncodedQuery = url.percentEncodedFragment?.replacingOccurrences(of: "+", with: "%20")
        guard ![url.queryItems, fragment.queryItems].compactMap({ $0 }).joined().contains(where: { $0.name == "world" }) else { return nil }
        let token = (fragment.queryItems?.first { $0.name == "token" }?.value ?? url.queryItems?.first { $0.name == "token" }?.value)?
            .trimmingCharacters(in: .whitespacesAndNewlines)
        switch url.scheme?.lowercased() {
        case "http": url.scheme = "ws"; url.path = "/api/v1/openvaala"
        case "https": url.scheme = "wss"; url.path = "/api/v1/openvaala"
        default: break
        }
        url.fragment = nil; url.query = nil
        return url.url.map { ($0, token.flatMap { $0.isEmpty ? nil : $0 }) }
    }

    private func profile() throws -> ServerProfile {
        // 1. 构造与确认页匹配的无凭据档案。
        if let worldTarget { return ServerProfile(worldTarget: worldTarget, name: name, allowsLocalPlaintext: allowsLocalPlaintext) }
        guard let parsed = Self.parseServerAddress(address) else { throw RuntimeTransportError.invalidAddress }
        return try ServerProfile(address: parsed.url, name: name, allowsLocalPlaintext: allowsLocalPlaintext)
    }

    private func test() async {
        // 1. 独立试连，用传输的握手结果更新编辑器。
        error = nil; testResult = nil
        defer { testing = false }
        do {
            let status = try await library.testConnection(profile(), token: token)
            guard !Task.isCancelled else { return }
            testResult = status
            switch status {
            case .connected: break
            case .unauthorized: error = "访问令牌不正确。"
            case .untrustedTarget: error = "无法验证目标身份，请重新核对链接。"
            case .incompatible: error = "服务器协议与当前版本不兼容。"
            default: error = worldTarget == nil ? "未能建立连接，请检查服务器地址与网络。" : "无法连接到远程服务器，请检查入口和网络。"
            }
        } catch { showError(error) }
    }

    private func save() {
        // 1. 写档案和凭据，离开时清空临时输入。
        do {
            try library.save(profile(), token: token)
            token = ""
            tokenFocused = false
            dismiss()
        } catch { showError(error) }
    }

    private func showError(_ error: any Error) {
        switch error {
        case RuntimeTransportError.insecureAddress: self.error = "公共地址必须使用 wss；局域网 ws 需显式允许。"
        case RuntimeTransportError.invalidAddress: self.error = "请输入不含令牌的 ws 或 wss 服务器地址。"
        default: self.error = error.localizedDescription
        }
    }
}

// 展示同一对话的子会话、临时旁支和终端，并提供新建入口。
private struct WorkspaceSheet: View {
    let workspace: ConversationWorkspaceItems
    let selection: WorkspaceDestination?
    let onSelect: (WorkspaceDestination?) -> Void
    let onCreateTerminal: () -> Void
    let onCreateSide: () -> Void
    let onCloseResource: (WorkspaceDestination) -> Void
    let onOpenDetached: (ConversationID) async -> Void
    @Environment(\.dismiss) private var dismiss
    @State private var collapseBackgroundSessions = true
    @State private var sessionActionError: String?
    @State private var sessionToDetach: SessionRuntimeInfo?

    private var sessionTree: [(SessionRuntimeInfo, Int)] {
        let sessions = workspace.mainScreen?.sessions.values.map { $0 } ?? []
        let grouped = Dictionary(grouping: sessions, by: { $0.session.parentSessionID })
        func descendants(_ parent: SessionID, depth: Int) -> [(SessionRuntimeInfo, Int)] {
            (grouped[parent] ?? [])
                .filter { !collapseBackgroundSessions || $0.session.background != true }
                .sorted { $0.session.id < $1.session.id }
                .flatMap { [($0, depth)] + descendants($0.session.id, depth: depth + 1) }
        }
        return descendants(workspace.route.sessionID, depth: 0)
    }

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 14) {
                    VStack(spacing: 0) {
                        row("主对话", detail: workspace.mainScreen?.title, icon: "bubble.left", selected: selection == nil) { onSelect(nil) }
                            .accessibilityIdentifier("session-tree-\(workspace.route.sessionID)")
                        ForEach(sessionTree, id: \.0.session.id) { info, depth in
                            Divider().padding(.leading, 44)
                            childRow(info, depth: depth)
                        }
                        if workspace.mainScreen?.sessions.values.contains(where: { $0.session.background == true }) == true {
                            Divider().padding(.leading, 44)
                            row(collapseBackgroundSessions ? "显示后台会话" : "隐藏后台会话", detail: nil, icon: "line.3.horizontal.decrease") {
                                collapseBackgroundSessions.toggle()
                            }.accessibilityIdentifier("toggle-background-sessions")
                        }
                    }.background(AppTheme.canvas, in: .rect(cornerRadius: 14))
                    if !workspace.sideConversations.isEmpty {
                        section("旁支") {
                            ForEach(workspace.sideConversations) { side in
                                let destination = WorkspaceDestination.side(side.id)
                                resourceRow(side.description.questionPreview.isEmpty ? "旁支" : side.description.questionPreview,
                                    detail: "临时对话", icon: "arrow.triangle.branch", destination: destination, closeTitle: "关闭旁支")
                                    .accessibilityIdentifier("workspace-side-\(side.id)")
                            }
                        }
                    }
                    if !workspace.terminals.isEmpty {
                        section("终端") {
                            ForEach(workspace.terminals) { terminal in
                                resourceRow(terminal.title, detail: terminal.detail, icon: "terminal", destination: .terminal(terminal.id), closeTitle: "关闭终端")
                                    .accessibilityIdentifier("workspace-terminal-\(terminal.id)")
                            }
                        }
                    }
                    if let sessionActionError { Text(sessionActionError).font(.footnote).foregroundStyle(.red) }
                }.padding(.horizontal, 16).padding(.vertical, 6)
            }
            .scrollBounceBehavior(.basedOnSize)
            .background(AppTheme.sheet)
            .safeAreaInset(edge: .bottom, spacing: 0) {
                HStack(spacing: 10) {
                    createButton("新建终端", icon: "terminal", action: onCreateTerminal).accessibilityIdentifier("workspace-new-terminal")
                    if workspace.route.archived != true, SideConversation.canOpen(workspace.mainScreen) {
                        createButton("新建旁支", icon: "arrow.triangle.branch", action: onCreateSide)
                            .disabled(workspace.isOpeningSide).accessibilityIdentifier("workspace-new-side")
                    }
                }.padding(.horizontal, 16).padding(.vertical, 8).background(AppTheme.sheet)
            }
            .navigationTitle("工作区").navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button("取消") { dismiss() } }
                ToolbarItem(placement: .confirmationAction) { Button("完成") { dismiss() } }
            }
            .alert("将此会话独立为对话？", isPresented: Binding(get: { sessionToDetach != nil }, set: { if !$0 { sessionToDetach = nil } })) {
                Button("取消", role: .cancel) {}
                Button("确认") {
                    guard let session = sessionToDetach?.session else { return }
                    Task {
                        do {
                            let result = try await workspace.connection.call(RuntimeMethods.sessionDetach,
                                .init(conversationID: session.conversationID, sessionID: session.id))
                            await onOpenDetached(result.conversation.id)
                        } catch { sessionActionError = error.localizedDescription }
                    }
                }
            }
        }
    }

    private func childRow(_ info: SessionRuntimeInfo, depth: Int) -> some View {
        let destination = WorkspaceDestination.child(info.session.id)
        return row(info.session.taskName ?? info.session.agentName, detail: sessionStatusLabel(info.state.rawValue),
                   icon: "arrow.turn.down.right", selected: selection == destination, indentation: min(depth + 1, 4)) {
            if let detached = info.session.detachedConversationID { Task { await onOpenDetached(detached) } }
            else { onSelect(destination) }
        }
        .accessibilityIdentifier("session-tree-\(info.session.id)")
        .contextMenu {
            if info.session.external != nil && info.session.detachedConversationID == nil {
                Button("重载会话", systemImage: "arrow.clockwise") {
                    Task {
                        do { sessionActionError = nil; try await workspace.mainSync.reload(info.session.id) }
                        catch { sessionActionError = error.localizedDescription }
                    }
                }
                Button("独立为对话", systemImage: "arrow.up.right.square") { sessionToDetach = info }
            }
        }
    }

    private func section<Content: View>(_ title: String, @ViewBuilder content: () -> Content) -> some View {
        VStack(alignment: .leading, spacing: 5) {
            Text(title).font(.footnote.weight(.medium)).foregroundStyle(.secondary).padding(.leading, 10)
            VStack(spacing: 0, content: content).background(AppTheme.canvas, in: .rect(cornerRadius: 14))
        }
    }

    private func resourceRow(_ title: String, detail: String, icon: String, destination: WorkspaceDestination, closeTitle: String) -> some View {
        HStack(spacing: 0) {
            row(title, detail: detail, icon: icon, selected: selection == destination) { onSelect(destination) }
            Menu {
                Button(closeTitle, systemImage: "xmark.circle", role: .destructive) { onCloseResource(destination) }
            } label: {
                Image(systemName: "ellipsis").font(.footnote.weight(.semibold)).foregroundStyle(.secondary)
                    .frame(width: 44, height: 44).contentShape(Rectangle())
            }.accessibilityLabel(closeTitle + "的操作")
        }
        .contextMenu { Button(closeTitle, systemImage: "xmark.circle", role: .destructive) { onCloseResource(destination) } }
    }

    private func row(_ title: String, detail: String?, icon: String, selected: Bool = false, indentation: Int = 0,
                     action: @escaping () -> Void) -> some View {
        Button(action: action) {
            HStack(spacing: 10) {
                Image(systemName: icon).font(.subheadline).foregroundStyle(.secondary).frame(width: 20).accessibilityHidden(true)
                VStack(alignment: .leading, spacing: 2) {
                    Text(title).font(.subheadline.weight(.medium)).foregroundStyle(.primary).lineLimit(1)
                    if let detail, !detail.isEmpty { Text(detail).font(.caption2).foregroundStyle(.secondary).lineLimit(1).truncationMode(.middle) }
                }
                Spacer(minLength: 0)
                if selected { Image(systemName: "checkmark").font(.footnote.weight(.semibold)).accessibilityHidden(true) }
            }.padding(.leading, 12 + CGFloat(indentation) * 10).padding(.trailing, 12)
                .frame(minHeight: 48).contentShape(Rectangle())
        }.buttonStyle(.plain).accessibilityAddTraits(selected ? .isSelected : [])
    }

    private func createButton(_ title: String, icon: String, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            Label(title, systemImage: icon).font(.subheadline.weight(.semibold))
                .frame(maxWidth: .infinity, minHeight: 44).foregroundStyle(.primary)
                .background(AppTheme.selection, in: .rect(cornerRadius: 12))
        }.buttonStyle(.plain)
    }
}
