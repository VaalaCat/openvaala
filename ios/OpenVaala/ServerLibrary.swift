import Foundation
import Network
import Observation
import RuntimeClient
import RuntimeProtocol
import Security

enum ServerListSource: String, CaseIterable {
    case local, world, all
    var title: String {
        switch self { case .local: "本地"; case .world: "World"; case .all: "全部" }
    }
}

struct ServerListFilter: Hashable, Sendable {
    var search = ""
    var source = "local"
    var archived = false
}

struct ServerListKey: Hashable, Sendable {
    let profileID: ServerProfile.ID
    let filter: ServerListFilter
}

struct ConversationPages {
    fileprivate(set) var rows: [ConversationListEntry] = []
    fileprivate(set) var nextCursor: RecordCursorConversationID?
    fileprivate(set) var error: String?
    fileprivate var requestID: UUID?
    fileprivate var hasLoaded = false

    var canLoadNext: Bool { nextCursor != nil && error == nil }
}

enum ServerListStatus: Equatable {
    case inactive, loading, connected, reconnecting, unauthorized, untrustedTarget, incompatible, disconnected
    case credentialsUnavailable(String)
    case listFailed(String)
}

struct ConversationEnvironment: Codable, Equatable {
    let agentName: String?
    let executorID: String
    let directory: String?
}

enum ConversationGrouping: String, CaseIterable {
    case project = "按项目"
    case time = "按时间"
}

struct ConversationRoute: Codable, Hashable {
    let serverID: String
    let profileID: ServerProfile.ID
    let conversationID: ConversationID
    let sessionID: SessionID
    let executorID: String
    var title: String
    let workspaceExecutorID: String
    let workspaceDirectory: String?
    var agentName: String? = nil
    var projectName: String? = nil
    var archived: Bool? = nil

    init(serverID: String, profileID: ServerProfile.ID, conversationID: ConversationID, sessionID: SessionID,
         executorID: String, title: String, workspaceExecutorID: String, workspaceDirectory: String?,
         agentName: String? = nil, projectName: String? = nil, archived: Bool? = nil) {
        self.serverID = serverID; self.profileID = profileID; self.conversationID = conversationID
        self.sessionID = sessionID; self.executorID = executorID; self.title = title
        self.workspaceExecutorID = workspaceExecutorID; self.workspaceDirectory = workspaceDirectory
        self.agentName = agentName; self.projectName = projectName; self.archived = archived
    }

    init(serverID: String, profileID: ServerProfile.ID, conversation: Conversation, root: Session?, projectName: String? = nil) {
        let workspaceExecutor = conversation.executorSettings.defaultExecutorID ?? "local"
        self.init(serverID: serverID, profileID: profileID, conversationID: conversation.id,
            sessionID: conversation.rootSessionID, executorID: root?.external?.executorID ?? workspaceExecutor,
            title: conversation.title ?? "", workspaceExecutorID: workspaceExecutor,
            workspaceDirectory: conversation.executorSettings.workspaceDirectories?[workspaceExecutor],
            agentName: root?.agentName, projectName: projectName, archived: conversation.archivedAt != nil)
    }
}

struct ConversationRow: Identifiable {
    let id: ConversationRoute
    var profileID: ServerProfile.ID { id.profileID }
    let serverName: String
    let entry: ConversationListEntry
    // nil 表示这台服务器的运行集合还未知。
    let isRunning: Bool?
    var lastResult: TurnStatus? = nil

    var statusLabel: String? {
        guard let isRunning else { return nil }
        if isRunning { return "运行中" }
        switch lastResult {
        case .failed?: return "失败"
        case .interrupted?: return "已中断"
        default: return nil
        }
    }

    var statusIcon: String? {
        guard let isRunning else { return nil }
        guard !isRunning else { return nil }
        switch lastResult {
        case .failed?: return "exclamationmark.circle"
        case .interrupted?: return "stop.circle"
        default: return nil
        }
    }

    var title: String {
        let title = entry.conversation.title ?? ""
        return title.isEmpty ? "未命名对话" : title
    }
}

struct ConversationSection: Identifiable {
    enum ID: Hashable {
        case project(profileID: ServerProfile.ID, executorID: String, directory: String)
        case time(Int)
    }

    let id: ID
    var title: String
    let detail: String?
    let rows: [ConversationRow]
    var project: Project? = nil
}

// ServerLibrary 管理本机档案、连接任务、全局运行集合与独立列表游标。
@MainActor @Observable final class ServerLibrary {
    private(set) var profiles: [ServerProfile]
    private(set) var selectedProfileID: ServerProfile.ID?
    private(set) var pages: [ServerListKey: ConversationPages] = [:]
    private(set) var filter = ServerListFilter()
    private(set) var hiddenProfiles: Set<ServerProfile.ID>
    private(set) var collapsedProjects: Set<[String]>

    private let defaults: UserDefaults
    private let keychain: ServerTokenKeychain
    private let makeTransport: (ServerProfile, String) throws -> any RuntimeTransport
    private var worldTargetRevisions: [ServerProfile.ID: UUID] = [:]
    private static let profilesKey = "serverProfiles"
    private static let selectionKey = "selectedServerProfile"
    private var isRunning = false
    private var reconnectProfiles: Set<ServerProfile.ID> = []
    private var servers: [ServerProfile.ID: ServerConnection] = [:]
    private var connectionErrors: Set<ServerProfile.ID> = []
    private var credentialsErrors: [ServerProfile.ID: String] = [:]
    private var connectionProfiles: [ServerProfile] {
        Array((profiles.filter { $0.id == selectedProfileID } + profiles.filter { $0.id != selectedProfileID }).prefix(3))
    }
    private struct ProjectKey: Hashable { let profileID: ServerProfile.ID; let source: String? }
    private var conversationResults: [String: [ConversationID: TurnStatus]] = [:]
    private var projects: [ProjectKey: [Project]] = [:]

    var connections: [ServerProfile.ID: RuntimeConnection] { servers.mapValues(\.connection) }

    init(defaults: UserDefaults = .standard, keychain: ServerTokenKeychain = ServerTokenKeychain(),
         makeTransport: @escaping (ServerProfile, String) throws -> any RuntimeTransport = { profile, token in
             switch profile.endpoint {
             case .direct(let url): try DirectTransport(address: url, token: token, allowsLocalPlaintext: profile.allowsLocalPlaintext)
             case .world(let target): RelayTransport(target: target, token: token, allowsLocalPlaintext: profile.allowsLocalPlaintext)
             }
         }) {
        self.defaults = defaults
        self.keychain = keychain
        self.makeTransport = makeTransport
        hiddenProfiles = Set(defaults.stringArray(forKey: "hiddenDrawerServers") ?? [])
        collapsedProjects = Set(defaults.array(forKey: "collapsedDrawerProjects") as? [[String]] ?? [])
        let data = defaults.data(forKey: Self.profilesKey)
        profiles = data.flatMap { try? JSONDecoder().decode([ServerProfile].self, from: $0) } ?? []
        let selected = defaults.string(forKey: Self.selectionKey)
        selectedProfileID = profiles.first { $0.id == selected }?.id ?? profiles.first?.id
    }

    // run 按选择修正连接池，停止时取消并等待所有连接任务。
    func run() async {
        guard !isRunning else { return }
        isRunning = true
        // 1. 跟随本轮连接池监听网络，只在路径恢复时跳过退避。
        let monitor = NWPathMonitor()
        let (paths, pathUpdates) = AsyncStream<Bool>.makeStream()
        monitor.pathUpdateHandler = { path in pathUpdates.yield(path.status == .satisfied) }
        monitor.start(queue: DispatchQueue(label: "openvaala.network-path"))
        let network = Task {
            var wasUnavailable = false
            for await available in paths {
                if available && wasUnavailable { await wakeConnections(foreground: false) }
                wasUnavailable = !available
            }
        }

        // 2. 用本轮信号流跟随选择和档案变化；取消这一轮不会关闭后续运行的信号。
        let (signals, signal) = AsyncStream<Void>.makeStream(bufferingPolicy: .bufferingNewest(1))
        poolSignal = signal
        signal.yield(())
        for await _ in signals { await reconcileConnections() }

        // 3. 停止监听，退订运行集合，再取消并等待连接结束。
        monitor.cancel()
        pathUpdates.finish()
        network.cancel()
        await network.value
        poolSignal = nil
        let stopped = Array(servers.values)
        servers.removeAll()
        await Task { await stopConnections(stopped) }.value
        isRunning = false
    }

    // 网络恢复时唤醒退避连接，回前台时另探测已连接的服务器。
    func wakeConnections(foreground: Bool) async {
        // 1. 复用池内连接，由连接判断当前是否有等待中的退避或探测。
        for connection in connections.values {
            guard !Task.isCancelled else { return }
            if foreground, await connection.connectedEpoch != nil { await connection.wakeHeartbeat() }
            else { await connection.reconnect() }
        }
    }

    @ObservationIgnored private var poolSignal: AsyncStream<Void>.Continuation?

    func select(_ profileID: ServerProfile.ID) {
        guard profiles.contains(where: { $0.id == profileID }) else { return }
        selectedProfileID = profileID
        defaults.set(profileID, forKey: Self.selectionKey)
        poolSignal?.yield(())
    }

    // 保存档案与可选的新令牌；同一 World 目标的重扫合并入口。
    func save(_ profile: ServerProfile, token: String?) throws {
        // 1. 先保存新的凭据，再保存不含凭据的档案。
        let index = profiles.firstIndex { $0.id == profile.id }
        let replacement = token?.trimmingCharacters(in: .whitespacesAndNewlines)
        if let replacement, !replacement.isEmpty {
            if (try? keychain.get(profile.id)) != replacement {
                try keychain.set(replacement, for: profile.id)
                if index != nil { reconnectProfiles.insert(profile.id) }
            }
        } else if index == nil {
            throw ServerProfileError.tokenRequired
        }

        // 2. 优先保留重扫入口；同一档案的网络权限更改后重新建立传输。
        if let index {
            let saved = profiles[index]
            var updated = profile
            if case .world(let incoming) = profile.endpoint, case .world(let previous) = saved.endpoint, incoming != previous {
                func merged(_ first: [String], _ second: [String]) -> [String] {
                    var seen: Set<String> = []
                    return (first + second).filter { seen.insert($0).inserted }
                }
                let target = try WorldTarget(name: incoming.name, node: incoming.node, domain: incoming.domain, publicKey: incoming.publicKey,
                    entries: .init(directURLs: merged(incoming.entries.directURLs, previous.entries.directURLs), relays: merged(incoming.entries.relays, previous.entries.relays)))
                updated = ServerProfile(worldTarget: target, name: profile.name, allowsLocalPlaintext: profile.allowsLocalPlaintext)
            }
            if saved.allowsLocalPlaintext != profile.allowsLocalPlaintext { reconnectProfiles.insert(profile.id) }
            profiles[index] = updated
        } else {
            profiles.append(profile)
        }
        if case .world = profile.endpoint { worldTargetRevisions[profile.id] = UUID() }
        defaults.set(try JSONEncoder().encode(profiles), forKey: Self.profilesKey)
        if index == nil { select(profile.id) } else { poolSignal?.yield(()) }
    }

    func remove(_ profileID: ServerProfile.ID) throws {
        // 1. 删除本机令牌和档案，并清除该档案的列表。
        try keychain.remove(profileID)
        profiles.removeAll { $0.id == profileID }
        serverIDs.removeValue(forKey: profileID)
        worldTargetRevisions.removeValue(forKey: profileID)
        credentialsErrors.removeValue(forKey: profileID)
        connectionErrors.remove(profileID)
        reconnectProfiles.remove(profileID)
        pages = pages.filter { $0.key.profileID != profileID }
        projects = projects.filter { $0.key.profileID != profileID }
        if selectedProfileID == profileID {
            selectedProfileID = profiles.first?.id
            defaults.set(selectedProfileID, forKey: Self.selectionKey)
        }
        defaults.set(try JSONEncoder().encode(profiles), forKey: Self.profilesKey)
        poolSignal?.yield(())
    }

    // 记住本机通过根会话订阅收到的最近结果，不为列表逐行查询。
    func recordResult(_ screen: ConversationScreen, serverID: String) {
        guard let root = screen.rootSessionID, let info = screen.sessions[root],
              let turn = info.lastTurnID,
              let status = (screen.sessionID == root ? screen.turns[turn]?.status : nil) ?? info.lastTurnStatus,
              status == .completed || status == .failed || status == .interrupted,
              conversationResults[serverID]?[screen.conversationID] != status else { return }
        conversationResults[serverID, default: [:]][screen.conversationID] = status
    }

    func status(for profileID: ServerProfile.ID) -> ConnectionStatus? { servers[profileID]?.status }
    func worldRoute(for profileID: ServerProfile.ID) -> WorldRoute? { servers[profileID]?.worldRoute }

    // 返回指定档案和对话的运行中终端；尚未收到列表时返回 nil。
    func runningTerminals(for profileID: ServerProfile.ID, conversationID: ConversationID) -> [TerminalItem]? {
        // 1. 仅使用该档案整表中明确归属于此对话的终端。
        servers[profileID]?.terminals?.filter { $0.conversationID == conversationID }
    }

    func listStatus(for profileID: ServerProfile.ID) -> ServerListStatus {
        guard connectionProfiles.contains(where: { $0.id == profileID }) else { return .inactive }
        if let error = credentialsErrors[profileID] { return .credentialsUnavailable(error) }
        if connectionErrors.contains(profileID) { return .disconnected }
        switch status(for: profileID) {
        case .connected?:
            let page = pages[ServerListKey(profileID: profileID, filter: filter)]
            if let error = page?.error { return .listFailed(error) }
            return page?.hasLoaded == true ? .connected : .loading
        case .connecting?, nil: return .loading
        case .reconnecting?: return .reconnecting
        case .unauthorized?: return .unauthorized
        case .untrustedTarget?: return .untrustedTarget
        case .incompatible?: return .incompatible
        case .disconnected?: return .disconnected
        }
    }

    func retryList(for profileID: ServerProfile.ID) async {
        let key = ServerListKey(profileID: profileID, filter: filter)
        try? await loadPage(for: key, replacing: true)
    }

    func serverID(for profileID: ServerProfile.ID) -> String? { serverIDs[profileID] }

    // 返回执行环境最近使用的项目目录。
    func recentProjects(for profileID: ServerProfile.ID, executorID: String) -> [Project] {
        // 1. 从会话列表的项目缓存中取出此执行环境最近使用的五项。
        let key = ProjectKey(profileID: profileID, source: filter.source)
        return Array((projects[key] ?? projects[ProjectKey(profileID: profileID, source: "local")] ?? []).filter { $0.executorID == executorID && !$0.directory.isEmpty }
            .sorted { $0.latestUpdatedAt > $1.latestUpdatedAt }.prefix(5))
    }

    func newConversationEnvironment(for serverID: String) -> ConversationEnvironment? {
        defaults.data(forKey: "newConversationEnvironment.\(serverID)")
            .flatMap { try? JSONDecoder().decode(ConversationEnvironment.self, from: $0) }
    }

    func rememberNewConversationEnvironment(_ environment: ConversationEnvironment, for serverID: String) {
        defaults.set(try? JSONEncoder().encode(environment), forKey: "newConversationEnvironment.\(serverID)")
    }

    func setSearch(_ search: String) async {
        // 1. 去掉搜索词两端空白，切换到对应的独立分页。
        let term = search.trimmingCharacters(in: .whitespacesAndNewlines)
        if term == filter.search { return }
        filter.search = term
        await refresh(refreshProjects: false)
    }

    func setSource(_ source: ServerListSource) async {
        guard source.rawValue != filter.source else { return }
        filter.source = source.rawValue
        await refresh()
    }

    var visibleProfiles: [ServerProfile] { profiles.count <= 1 ? profiles : profiles.filter { !hiddenProfiles.contains($0.id) } }

    func toggleServerVisibility(_ profileID: ServerProfile.ID) {
        if hiddenProfiles.remove(profileID) == nil { hiddenProfiles.insert(profileID) }
        defaults.set(Array(hiddenProfiles), forKey: "hiddenDrawerServers")
    }

    func toggleProjectCollapse(_ id: ConversationSection.ID) {
        guard case .project(let profile, let executor, let directory) = id else { return }
        let project = [profile, executor, directory]
        if collapsedProjects.remove(project) == nil { collapsedProjects.insert(project) }
        defaults.set(Array(collapsedProjects), forKey: "collapsedDrawerProjects")
    }

    func isProjectCollapsed(_ id: ConversationSection.ID) -> Bool {
        guard case .project(let profile, let executor, let directory) = id else { return false }
        return collapsedProjects.contains([profile, executor, directory])
    }

    // 单独握手并报告第一次连接结果，不改动保存的档案或连接池。
    func testConnection(_ profile: ServerProfile, token: String) async throws -> ConnectionStatus {
        // 1. 使用输入令牌或钥匙串凭据创建临时连接。
        let token = token.trimmingCharacters(in: .whitespacesAndNewlines)
        if token.isEmpty && !profiles.contains(where: { $0.id == profile.id }) { throw ServerProfileError.tokenRequired }
        let transport = try makeTransport(profile, token.isEmpty ? try keychain.get(profile.id) : token)
        let connection = RuntimeConnection(transport: transport)
        let events = await connection.events(for: .server)
        // 2. 等待首个结果，然后取消并等待临时连接退出。
        return await withTaskGroup(of: Void.self) { tasks in
            tasks.addTask { await connection.run() }
            defer { tasks.cancelAll() }
            for await event in events {
                if case .statusChanged(let status) = event, status != .connecting, status != .disconnected { return status }
            }
            return .disconnected
        }
    }

    // 在两类列表里移除已经归档、恢复或删除的对话。
    func removeCachedConversation(_ route: ConversationRoute) {
        // 1. 清除该对话在所有搜索和来源下的行。
        for key in Array(pages.keys) where serverIDs[key.profileID] == route.serverID {
            pages[key]?.rows.removeAll { $0.conversation.id == route.conversationID }
        }
    }

    // refresh 并行刷新目前已连上的服务器；一台失败不清已有结果。
    func refresh(refreshProjects: Bool = true, listFilter: ServerListFilter? = nil) async {
        let keys = servers.compactMap { profileID, server in
            server.status == .connected ? ServerListKey(profileID: profileID, filter: listFilter ?? filter) : nil
        }
        await withTaskGroup(of: Void.self) { tasks in
            for key in keys {
                tasks.addTask { try? await self.loadPage(for: key, replacing: true, refreshProjects: refreshProjects) }
            }
        }
    }

    func loadNextPage(for key: ServerListKey) async throws {
        try await loadPage(for: key, replacing: false)
    }

    // loadPage 向指定服务器读取首页或下一页，并保存这一筛选的独立结果。
    private func loadPage(for key: ServerListKey, replacing: Bool, refreshProjects: Bool = true) async throws {
        // 1. 捕获连接和游标；只接纳这次请求的回包。
        guard let server = servers[key.profileID], server.status == .connected else { return }
        let page = pages[key] ?? ConversationPages()
        if !replacing && (page.requestID != nil || (page.hasLoaded && page.nextCursor == nil)) { return }
        let requestID = UUID()
        pages[key, default: page].requestID = requestID
        pages[key]?.error = nil
        defer {
            if pages[key]?.requestID == requestID { pages[key]?.requestID = nil }
        }
        let params = ListConversationsParams(
            searchTerm: key.filter.search.isEmpty ? nil : key.filter.search, source: key.filter.source,
            order: Order(by: .updatedAt, direction: .desc), cursor: replacing ? nil : page.nextCursor,
            limit: 50, archived: key.filter.archived
        )
        // 2. 首页更新项目目录；项目读取失败不阻断对话列表。
        let projectKey = ProjectKey(profileID: key.profileID, source: key.filter.source)
        let shouldLoadProjects = replacing && refreshProjects && !key.filter.archived
        async let catalog = shouldLoadProjects ? try? server.connection.call(RuntimeMethods.projectList, ListProjectsParams(source: key.filter.source)) : nil
        do {
            let result = try await server.connection.call(RuntimeMethods.conversationList, params)
            guard !Task.isCancelled, pages[key]?.requestID == requestID, servers[key.profileID]?.epoch == server.epoch else { return }
            var rows = replacing ? [] : page.rows
            var seen = Set(rows.map { $0.conversation.id })
            for row in result.conversations ?? [] where seen.insert(row.conversation.id).inserted { rows.append(row) }
            pages[key] = ConversationPages(rows: rows, nextCursor: result.nextCursor, hasLoaded: true)
            if let catalog = await catalog, !Task.isCancelled, servers[key.profileID]?.epoch == server.epoch {
                projects[projectKey] = catalog.projects ?? []
            }
        } catch {
            if !Task.isCancelled, pages[key]?.requestID == requestID, servers[key.profileID]?.epoch == server.epoch {
                pages[key]?.error = error.localizedDescription
            }
            throw error
        }
    }

    // reconcileConnections 先结束超额或换了令牌的连接，再打开缺少的连接。
    private func reconcileConnections() async {
        // 1. 排出选中优先的连接计划并移出不再使用的连接。
        let desired = connectionProfiles
        let desiredIDs = Set(desired.map(\.id))
        let ending = servers.keys.filter { !desiredIDs.contains($0) || reconnectProfiles.contains($0) }
        let stopped = ending.compactMap { servers.removeValue(forKey: $0) }
        reconnectProfiles.subtract(ending)
        if !stopped.isEmpty { await stopConnections(stopped) }
        if Task.isCancelled { return }
        if !ending.isEmpty {
            poolSignal?.yield(())
            return
        }

        // 2. 从 Keychain 取令牌，仅为仍在计划中的档案启动连接。
        for profile in desired {
            if let server = servers[profile.id] {
                if let relay = server.relay, case .world(let target) = profile.endpoint {
                    await relay.updateTarget(target)
                }
                continue
            }
            let token: String
            do {
                token = try keychain.get(profile.id)
                credentialsErrors[profile.id] = nil
            } catch {
                credentialsErrors[profile.id] = error.localizedDescription
                continue
            }
            do {
                let transport = try makeTransport(profile, token)
                let connection = RuntimeConnection(transport: transport)
                let relay = transport as? RelayTransport
                let isWorld: Bool
                if case .world = profile.endpoint { isWorld = true } else { isWorld = false }
                let task = Task { await monitor(connection, relay: relay, isWorld: isWorld, profileID: profile.id) }
                reconnectProfiles.remove(profile.id)
                servers[profile.id] = ServerConnection(connection: connection, relay: relay, task: task)
                connectionErrors.remove(profile.id)
            } catch {
                // 3. 无法创建传输时保留该服务器的离线提示。
                credentialsErrors[profile.id] = nil
                connectionErrors.insert(profile.id)
            }
        }
    }

    // stopConnections 尝试退订每台服务器，再取消并等待它的连接任务。
    private func stopConnections(_ stopped: [ServerConnection]) async {
        await withTaskGroup(of: Void.self) { tasks in
            for server in stopped {
                tasks.addTask {
                    // 1. 仍连通时给退订一个短期限；断线时 serve 随连接清理订阅。
                    if server.status == .connected {
                        async let terminals: Void = withTaskGroup(of: Void.self) { attempt in
                            attempt.addTask { _ = try? await server.connection.call(RuntimeMethods.terminalUnsubscribe, EmptyParams()) }
                            attempt.addTask { try? await Task.sleep(for: .seconds(1)) }
                            _ = await attempt.next()
                            attempt.cancelAll()
                        }
                        await withTaskGroup(of: Void.self) { attempt in
                            attempt.addTask { _ = try? await server.connection.call(RuntimeMethods.conversationRunningUnsubscribe, EmptyParams()) }
                            attempt.addTask { try? await Task.sleep(for: .seconds(1)) }
                            _ = await attempt.next()
                            attempt.cancelAll()
                        }
                        await terminals
                    }
                    // 2. 结束拥有这条连接的监控任务。
                    server.task.cancel()
                    await server.task.value
                }
            }
        }
    }

    // monitor 接收一台服务器的状态与订阅通知，并等待本机启动的任务结束。
    private func monitor(_ connection: RuntimeConnection, relay: RelayTransport?, isWorld: Bool, profileID: ServerProfile.ID) async {
        // 1. 先登记通知，再启动物理连接。
        let events = await connection.events(for: .server)
        await withTaskGroup(of: Void.self) { tasks in
            tasks.addTask { await connection.run() }
            var runningTask: Task<Void, Never>?
            var terminalsTask: Task<Void, Never>?
            var refreshTask: Task<Void, Never>?
            var worldStatusTask: Task<Void, Never>?
            for await event in events {
                guard servers[profileID]?.connection === connection else { break }
                switch event {
                case .statusChanged(let status):
                    servers[profileID]?.status = status
                    servers[profileID]?.worldRoute = nil
                    servers[profileID]?.running = nil
                    servers[profileID]?.terminals = nil
                    let epoch = UUID()
                    servers[profileID]?.epoch = epoch
                    runningTask?.cancel()
                    terminalsTask?.cancel()
                    refreshTask?.cancel()
                    worldStatusTask?.cancel()
                    await runningTask?.value
                    await terminalsTask?.value
                    await refreshTask?.value
                    await worldStatusTask?.value
                    guard !Task.isCancelled, servers[profileID]?.connection === connection else { break }
                    if status == .connected {
                        let id = await connection.serverID
                        let route = await relay?.route
                        guard servers[profileID]?.connection === connection else { break }
                        servers[profileID]?.worldRoute = route
                        if let previous = serverIDs[profileID], previous != id {
                            pages = pages.filter { $0.key.profileID != profileID }
                            projects = projects.filter { $0.key.profileID != profileID }
                        }
                        serverIDs[profileID] = id
                        runningTask = Task { await subscribeRunning(connection, profileID: profileID, epoch: epoch) }
                        terminalsTask = Task { await subscribeTerminals(connection, profileID: profileID, epoch: epoch) }
                        let key = ServerListKey(profileID: profileID, filter: filter)
                        refreshTask = Task { try? await loadPage(for: key, replacing: true) }
                        if isWorld {
                            let revision = worldTargetRevisions[profileID]
                            worldStatusTask = Task { await refreshWorldTarget(connection, relay: relay, profileID: profileID, epoch: epoch, revision: revision) }
                        }
                    }
                case .notification(.conversationRunningChanged(let changed)):
                    // 2. 这是完整值；如果比初始回包先应用，就保留较新的值。
                    servers[profileID]?.running = Set(changed.conversationIDs ?? [])
                case .notification(.conversationRunningClosed):
                    servers[profileID]?.running = nil
                    runningTask?.cancel()
                    await runningTask?.value
                    guard !Task.isCancelled, servers[profileID]?.connection === connection else { break }
                    if let epoch = servers[profileID]?.epoch {
                        runningTask = Task { await subscribeRunning(connection, profileID: profileID, epoch: epoch) }
                    }
                case .notification(.terminalListChanged(let changed)):
                    servers[profileID]?.terminals = changed.terminals ?? []
                case .notification(.terminalListClosed):
                    servers[profileID]?.terminals = nil
                    terminalsTask?.cancel()
                    await terminalsTask?.value
                    if !Task.isCancelled, let server = servers[profileID],
                       server.connection === connection, server.status == .connected {
                        terminalsTask = Task { await subscribeTerminals(connection, profileID: profileID, epoch: server.epoch) }
                    }
                default: break
                }
            }
            // 3. 取消并等待这台连接及其请求；断开时 serve 随连接清理订阅。
            runningTask?.cancel()
            terminalsTask?.cancel()
            refreshTask?.cancel()
            worldStatusTask?.cancel()
            tasks.cancelAll()
            await runningTask?.value
            await terminalsTask?.value
            await refreshTask?.value
            await worldStatusTask?.value
        }
    }

    // 读取同一公钥最新公布的入口，供下次拨号使用。
    private func refreshWorldTarget(_ connection: RuntimeConnection, relay: RelayTransport?, profileID: ServerProfile.ID, epoch: UUID, revision: UUID?) async {
        // 1. 丢弃状态回复中的令牌，以及重扫、移除或重连之前发出的请求。
        guard let status = try? await connection.call(RuntimeMethods.worldGetStatus, EmptyParams()),
              !Task.isCancelled, servers[profileID]?.epoch == epoch, worldTargetRevisions[profileID] == revision,
              let index = profiles.firstIndex(where: { $0.id == profileID }),
              case .world(let previous) = profiles[index].endpoint,
              let link = status.remoteAccessURL, let target = try? WorldTarget.parse(link: link).target,
              target.publicKey == previous.publicKey, target != previous else { return }

        // 2. 替换发布入口，保留本机别名和凭据，不重拨健康连接。
        let profile = profiles[index]
        profiles[index] = ServerProfile(worldTarget: target, name: profile.name, allowsLocalPlaintext: profile.allowsLocalPlaintext)
        defaults.set(try? JSONEncoder().encode(profiles), forKey: Self.profilesKey)
        await relay?.updateTarget(target)
    }

    private var serverIDs: [ServerProfile.ID: String] = [:]

    private func subscribeRunning(_ connection: RuntimeConnection, profileID: ServerProfile.ID, epoch: UUID) async {
        // 1. 握手后读取运行集合，短暂失败则退避，断开时由监控任务取消。
        var seconds = 1
        while !Task.isCancelled, servers[profileID]?.epoch == epoch {
            do {
                let result = try await connection.call(RuntimeMethods.conversationRunningSubscribe, EmptyParams())
                guard !Task.isCancelled, servers[profileID]?.epoch == epoch else { return }
                if servers[profileID]?.running == nil { servers[profileID]?.running = Set(result.conversationIDs ?? []) }
                return
            } catch {
                do { try await ContinuousClock().sleep(for: .seconds(seconds)) } catch { return }
                seconds = min(seconds * 2, 10)
            }
        }
    }

    // 订阅终端列表，失败时按连接的退避节奏重试。
    private func subscribeTerminals(_ connection: RuntimeConnection, profileID: ServerProfile.ID, epoch: UUID) async {
        // 1. 读取初始列表，只在本次连接仍未收到完整通知时采用。
        var seconds = 1
        while !Task.isCancelled, servers[profileID]?.epoch == epoch {
            do {
                let result = try await connection.call(RuntimeMethods.terminalSubscribe, EmptyParams())
                guard !Task.isCancelled, servers[profileID]?.epoch == epoch else { return }
                if servers[profileID]?.terminals == nil { servers[profileID]?.terminals = result.terminals ?? [] }
                return
            } catch {
                do { try await Task.sleep(for: .seconds(seconds)) } catch { return }
                seconds = min(seconds * 2, 10)
            }
        }
    }

    // 合并相同筛选的结果，再按服务器项目或本地时间分组。
    func rows(groupedBy grouping: ConversationGrouping, now: Date = .now, calendar: Calendar = .current) -> [ConversationSection] {
        // 1. 按筛选和档案加载行；搜索时不展示不匹配的空项目。
        let rows = conversationRows(for: filter)
        if grouping == .time { return timeSections(rows, now: now, calendar: calendar) }
        return projectSections(rows)
    }

    func conversationRows(for filter: ServerListFilter) -> [ConversationRow] {
        var seen: [String: Set<ConversationID>] = [:]
        let rows = visibleProfiles.flatMap { profile -> [ConversationRow] in
            guard let serverID = serverIDs[profile.id] else { return [] }
            let key = ServerListKey(profileID: profile.id, filter: filter)
            let serverProjects = projects[ProjectKey(profileID: profile.id, source: filter.source)]
            return (pages[key]?.rows ?? []).compactMap { entry in
                guard seen[serverID, default: []].insert(entry.conversation.id).inserted else { return nil }
                let settings = entry.conversation.executorSettings
                let executor = settings.defaultExecutorID ?? "local"
                let project = serverProjects?.first { $0.executorID == executor && $0.directory == settings.workspaceDirectories?[executor] }
                let route = ConversationRoute(serverID: serverID, profileID: profile.id, conversation: entry.conversation,
                    root: entry.rootSession, projectName: project?.name.isEmpty == false ? project?.name : nil)
                return ConversationRow(id: route, serverName: profile.displayName, entry: entry,
                    isRunning: servers[profile.id]?.running?.contains(entry.conversation.id),
                    lastResult: conversationResults[serverID]?[entry.conversation.id])
            }
        }
        return rows.sorted { a, b in
            let updatedA = a.entry.conversation.updatedAt ?? 0
            let updatedB = b.entry.conversation.updatedAt ?? 0
            if updatedA != updatedB { return updatedA > updatedB }
            if a.profileID != b.profileID {
                return (profiles.firstIndex { $0.id == a.profileID } ?? 0) < (profiles.firstIndex { $0.id == b.profileID } ?? 0)
            }
            return a.id.conversationID > b.id.conversationID
        }
    }

    private func timeSections(_ rows: [ConversationRow], now: Date, calendar: Calendar) -> [ConversationSection] {
        let today = calendar.startOfDay(for: now)
        let yesterday = calendar.date(byAdding: .day, value: -1, to: today) ?? today
        let weekday = calendar.component(.weekday, from: today)
        let monday = calendar.date(byAdding: .day, value: -((weekday + 5) % 7), to: today) ?? today
        let groups = [("今天", today), ("昨天", yesterday), ("本周", monday), ("更早", Date.distantPast)]
        let buckets = Dictionary(grouping: rows) { row in
            let date = Date(timeIntervalSince1970: Double(row.entry.conversation.updatedAt ?? 0) / 1000)
            return groups.firstIndex { date >= $0.1 } ?? 3
        }
        return groups.indices.compactMap { index in
            buckets[index].map { ConversationSection(id: .time(index), title: groups[index].0, detail: nil, rows: $0) }
        }
    }

    private func projectSections(_ rows: [ConversationRow]) -> [ConversationSection] {
        struct Key: Hashable { let profileID: ServerProfile.ID; let executor: String; let directory: String }
        var buckets = Dictionary(grouping: rows) { row in
            let directory = row.id.workspaceDirectory ?? ""
            return Key(profileID: row.profileID, executor: directory.isEmpty ? "" : row.id.workspaceExecutorID, directory: directory)
        }
        if filter.search.isEmpty {
            for profile in visibleProfiles {
                let key = ProjectKey(profileID: profile.id, source: filter.source)
                for project in projects[key] ?? [] where !project.directory.isEmpty && !project.hasConversations {
                    let bucket = Key(profileID: profile.id, executor: project.executorID, directory: project.directory)
                    if buckets[bucket] == nil { buckets[bucket] = [] }
                }
            }
        }
        return buckets.map { key, rows in
            let listKey = ProjectKey(profileID: key.profileID, source: filter.source)
            let project = projects[listKey]?.first { $0.directory == key.directory && $0.executorID == key.executor }
            let timestamp = project.map { $0.latestUpdatedAt == 0 ? $0.createdAt : $0.latestUpdatedAt } ?? rows.first?.entry.conversation.updatedAt ?? 0
            let title = key.directory.isEmpty ? "未归属" : (project.flatMap { $0.name.isEmpty ? nil : $0.name } ?? directoryName(key.directory))
            let detail = profiles.first { $0.id == key.profileID }?.endpointName
            return (section: ConversationSection(id: .project(profileID: key.profileID, executorID: key.executor, directory: key.directory),
                title: title, detail: detail, rows: rows, project: project), timestamp: timestamp, key: key)
        }.sorted { a, b in
            let unassignedA = a.key.directory.isEmpty
            let unassignedB = b.key.directory.isEmpty
            if unassignedA != unassignedB { return !unassignedA }
            if a.timestamp != b.timestamp { return a.timestamp > b.timestamp }
            return (a.key.profileID, a.key.executor, a.key.directory) < (b.key.profileID, b.key.executor, b.key.directory)
        }.map(\.section)
    }

    private struct ServerConnection: Sendable {
        let connection: RuntimeConnection
        let relay: RelayTransport?
        let task: Task<Void, Never>
        var status: ConnectionStatus = .connecting
        var worldRoute: WorldRoute?
        var epoch = UUID()
        var running: Set<ConversationID>?
        var terminals: [TerminalItem]?
    }
}

enum ServerProfileError: LocalizedError {
    case tokenRequired
    case keychain(OSStatus)

    var errorDescription: String? {
        switch self {
        case .tokenRequired: "请输入访问令牌。"
        case .keychain: "无法读取或保存本机钥匙串里的访问令牌。"
        }
    }
}

// ServerTokenKeychain 按档案 ID 保存只留在本机的令牌。
struct ServerTokenKeychain {
    var service = "cat.vaala.openvaala.server-token"

    func get(_ profileID: ServerProfile.ID) throws -> String {
        var query = key(profileID)
        query[kSecReturnData as String] = true
        var result: CFTypeRef?
        let status = SecItemCopyMatching(query as CFDictionary, &result)
        guard status == errSecSuccess, let data = result as? Data, let token = String(data: data, encoding: .utf8) else {
            throw ServerProfileError.keychain(status)
        }
        return token
    }

    func set(_ token: String, for profileID: ServerProfile.ID) throws {
        var query = key(profileID)
        let attributes = [kSecValueData as String: Data(token.utf8)]
        var status = SecItemUpdate(query as CFDictionary, attributes as CFDictionary)
        if status == errSecItemNotFound {
            query[kSecValueData as String] = attributes[kSecValueData as String]
            query[kSecAttrAccessible as String] = kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly
            status = SecItemAdd(query as CFDictionary, nil)
        }
        if status != errSecSuccess { throw ServerProfileError.keychain(status) }
    }

    func remove(_ profileID: ServerProfile.ID) throws {
        let status = SecItemDelete(key(profileID) as CFDictionary)
        if status != errSecSuccess && status != errSecItemNotFound { throw ServerProfileError.keychain(status) }
    }

    private func key(_ profileID: ServerProfile.ID) -> [String: Any] {
        [kSecClass as String: kSecClassGenericPassword, kSecAttrService as String: service,
         kSecAttrAccount as String: profileID, kSecAttrSynchronizable as String: false]
    }
}
