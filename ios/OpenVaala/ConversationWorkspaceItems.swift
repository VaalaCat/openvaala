import CryptoKit
import Foundation
import Observation
import RuntimeClient
import RuntimeProtocol

struct SideConversation: Codable, Identifiable {
    let id: ConversationID
    let rootSessionID: SessionID
    let boundaryItemID: ItemID
    let questionPreview: String

    var title: String { questionPreview.isEmpty ? "旁支" : "旁支：\(questionPreview)" }

    // 解析输入开头的内置命令，返回去掉首尾空白的问题。
    static func question(in text: String) -> String? {
        // 1. 只接受大小写准确、词尾为空白或行尾的 /btw。
        guard text.hasPrefix("/btw") else { return nil }
        let suffix = text.dropFirst(4)
        guard suffix.first?.isWhitespace != false else { return nil }
        return suffix.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    static func canOpen(_ screen: ConversationScreen?) -> Bool {
        guard let screen, screen.state == .synced, screen.sessionID == screen.rootSessionID,
              screen.conversation?.archivedAt == nil, !screen.items.isEmpty,
              !screen.isRestoring, screen.restoreError == nil,
              let root = screen.rootSessionID, let info = screen.sessions[root] else { return false }
        return info.session.external == nil || (screen.externalCapabilities?.supportsEphemeralSession == true &&
            screen.externalCommands?.contains(where: { $0.name.trimmingPrefix("/") == "btw" }) != true)
    }

    static func firstVisibleIndex(in items: [ViewItem], boundary: ItemID) -> Int? {
        guard let index = items.firstIndex(where: { $0.id == boundary }) else { return nil }
        let turnID = items[index].turnID
        guard !turnID.isEmpty else { return index }
        return items[..<index].lastIndex(where: { $0.turnID != turnID }).map { $0 + 1 } ?? 0
    }
}

@MainActor @Observable final class SideConversationEntry: Identifiable {
    let description: SideConversation
    let sync: ConversationSync
    fileprivate(set) var isClosing = false
    var submissionNotice: String?
    fileprivate(set) var screen: ConversationScreen?
    @ObservationIgnored fileprivate var task: Task<Void, Never>?
    nonisolated let id: ConversationID

    init(_ description: SideConversation, connection: RuntimeConnection, submissionNotice: String? = nil) {
        self.id = description.id
        self.description = description
        self.sync = ConversationSync(conversationID: description.id, connection: connection)
        self.submissionNotice = submissionNotice
    }
}

// ConversationWorkspaceItems 保留同一主对话打开的资源，不随页面返回而关闭。
@MainActor @Observable final class ConversationWorkspaceItems {
    let route: ConversationRoute
    let connection: RuntimeConnection
    let mainSync: ConversationSync
    private(set) var mainScreen: ConversationScreen?
    private(set) var terminals: [WorkspaceTerminal] = []
    private var closingTerminals: Set<String> = []
    private(set) var sideConversations: [SideConversationEntry] = []
    private(set) var isOpeningSide = false
    var notice: String?
    private var isStopped = false
    private let defaults: UserDefaults
    private let storageKey: String

    init(route: ConversationRoute, connection: RuntimeConnection, defaults: UserDefaults = .standard) {
        self.route = route
        self.connection = connection
        self.mainSync = ConversationSync(conversationID: route.conversationID, connection: connection)
        self.defaults = defaults
        let key = (try? JSONEncoder().encode([route.serverID, route.conversationID])) ?? Data()
        storageKey = "workspace.items." + SHA256.hash(data: key).map { String(format: "%02x", $0) }.joined()
    }

    // 恢复同一主对话保存的旁支。
    func restore() {
        guard let data = defaults.data(forKey: storageKey), let saved = try? JSONDecoder().decode(StoredItems.self, from: data) else { return }
        terminals = (saved.terminals ?? []).map { WorkspaceTerminal(saved: $0) }
        for side in saved.sides { runSide(SideConversationEntry(side, connection: connection)) }
    }

    // 从主对话分出临时对话，写分界，再发可选的首问。
    func openSideConversation(question: String, source: Conversation) async throws -> ConversationID {
        guard !isOpeningSide, !isStopped else { throw WorkspaceItemError.unavailable }
        isOpeningSide = true
        defer { isOpeningSide = false }
        let question = question.trimmingCharacters(in: .whitespacesAndNewlines)
        // 1. 读取服务端已保存的设置，按这些设置分出临时对话。
        let saved = try await connection.call(RuntimeMethods.conversationRead, .init(conversationID: source.id)).conversation
        try Task.checkCancellation()
        guard !isStopped, saved.archivedAt == nil else { throw WorkspaceItemError.unavailable }
        let fork = try await connection.call(RuntimeMethods.conversationFork, .init(conversationID: saved.id,
            executorSettings: saved.executorSettings, ephemeral: true)).conversation

        // 2. 把客户端分界说明和非空首问交给新对话。
        let boundary = Self.newBoundaryID()
        _ = try await connection.call(RuntimeMethods.conversationAppendContextItems, .init(conversationID: fork.id,
            items: [.clientInstruction(.init(id: boundary, turnID: ""), .init(text: Self.sideConversationInstruction))]))
        var submissionNotice: String?
        if !question.isEmpty {
            do {
                _ = try await connection.call(RuntimeMethods.conversationSubmitInput, .init(conversationID: fork.id,
                    content: [.text(.init(text: question))]))
            } catch RuntimeConnectionError.unconfirmed {
                submissionNotice = "首个问题的发送结果未确认，请在旁支里核对。"
            }
        }
        guard !isStopped else { throw WorkspaceItemError.unavailable }

        // 3. 打开独立订阅，保存旁支 ID、分界和短标题。
        let preview = question.split(whereSeparator: \.isWhitespace).joined(separator: " ").unicodeScalars.prefix(20)
        let side = SideConversation(id: fork.id, rootSessionID: fork.rootSessionID,
            boundaryItemID: boundary, questionPreview: String(String.UnicodeScalarView(preview)))
        runSide(SideConversationEntry(side, connection: connection, submissionNotice: submissionNotice))
        persist()
        return fork.id
    }

    // 尝试中断旁支的运行轮次，再等待订阅结束并清除本地草稿。
    func closeSideConversation(_ id: ConversationID) async {
        // 1. 只尝试中断目标旁支；掉线时保留未确认提示。
        guard let entry = sideConversations.first(where: { $0.id == id }), !entry.isClosing else { return }
        entry.isClosing = true
        if entry.screen?.sessions[entry.description.rootSessionID]?.activeTurnID != nil {
            do { try await entry.sync.interruptTurn() }
            catch { notice = "未能确认旁支已中断，远端会在运行结束后回收。" }
        }
        // 2. 先停止该旁支的订阅，再删除本地记录。
        entry.task?.cancel()
        await entry.task?.value
        forgetSide(id)
    }

    // 停止此连接上的本地任务，不关闭远端资源。
    func stop() async {
        isStopped = true
        let tasks = sideConversations.compactMap(\.task) + terminals.compactMap(\.task)
        for task in tasks { task.cancel() }
        for task in tasks { await task.value }
    }

    private func runSide(_ entry: SideConversationEntry) {
        sideConversations.append(entry)
        let sync = entry.sync
        let rootID = entry.description.rootSessionID
        entry.task = Task { [weak self, weak entry] in
            await withTaskGroup(of: Void.self) { tasks in
                try? await sync.follow(rootID)
                tasks.addTask { try? await sync.run() }
                var boundaryPage: Ordinal?
                for await screen in await sync.screens(for: rootID) {
                    entry?.screen = screen
                    if screen.state == .missing {
                        if let entry {
                            entry.isClosing = true
                            self?.notice = "旁支已结束"
                            self?.forgetSide(entry.id)
                        }
                        break
                    }
                    // 1. 只查找首次提问对应的分界，不展示继承来的历史页。
                    guard let entry, screen.state == .synced, let cursor = screen.earlierCursor,
                          cursor != boundaryPage else { continue }
                    if SideConversation.firstVisibleIndex(in: screen.items, boundary: entry.description.boundaryItemID) == nil {
                        boundaryPage = cursor
                        do { try await sync.loadEarlier(in: rootID) }
                        catch { entry.submissionNotice = error.localizedDescription }
                    }
                }
                tasks.cancelAll()
            }
        }
    }

    private func forgetSide(_ id: ConversationID) {
        sideConversations.removeAll { $0.id == id }
        ComposerDraftKey(serverID: route.serverID, conversationID: id).remove()
        persist()
    }

    func runMain() async {
        await withTaskGroup(of: Void.self) { tasks in
            try? await mainSync.follow(route.sessionID)
            tasks.addTask { try? await self.mainSync.run() }
            for await screen in await mainSync.screens(for: route.sessionID) { mainScreen = screen }
            tasks.cancelAll()
        }
    }

    // 把服务器的运行中列表合到本地条目。已打开的画面由自己的退出通知收尾。
    func updateTerminals(_ running: [TerminalItem]?) {
        guard let running else { return }
        let serverIDs = Set(running.map(\.terminalID))
        closingTerminals.formIntersection(serverIDs)
        terminals.removeAll { terminal in
            !terminal.isRemembered && terminal.session == nil && terminal.terminalID.map { !serverIDs.contains($0) } == true
        }
        guard !terminals.contains(where: { $0.session?.phase == .opening && $0.terminalID == nil }) else { return }
        let known = Set(terminals.compactMap(\.terminalID)).union(closingTerminals)
        for item in running where !known.contains(item.terminalID) {
            terminals.append(WorkspaceTerminal(saved: .init(terminalID: item.terminalID, executorID: item.executorID, directory: item.directory), isRemembered: false))
        }
    }

    // 创建终端条目并启动远端 shell。
    func openTerminal(executorID: String, directory: String) -> UUID {
        let terminal = WorkspaceTerminal(executorID: executorID, directory: directory)
        terminals.append(terminal)
        let params = TerminalOpenParams(executorID: executorID, directory: directory, rows: 24, cols: 80, conversationID: route.conversationID)
        startTerminal(terminal, opening: params)
        return terminal.id
    }

    // 打开一个尚未加载的已有终端画面。
    func showTerminal(_ terminal: WorkspaceTerminal) {
        guard terminal.session == nil else { return }
        startTerminal(terminal, opening: nil)
    }

    private func startTerminal(_ terminal: WorkspaceTerminal, opening: TerminalOpenParams?) {
        let attachedID = terminal.terminalID
        let canvas = TerminalCanvas()
        let session = TerminalSession(connection: connection, display: canvas)
        canvas.session = session
        terminal.canvas = canvas
        terminal.session = session
        terminal.isRemembered = true
        if attachedID != nil { persist() }
        else {
            withObservationTracking { _ = session.terminalID } onChange: { [weak self, weak terminal] in
                Task { @MainActor in
                    guard let self, let terminal, self.terminals.contains(where: { $0.id == terminal.id }) else { return }
                    self.persist()
                }
            }
        }
        terminal.task = Task {
            if let opening { await session.run(open: opening) }
            else if let attachedID { await session.run(attaching: attachedID) }
        }
    }

    // 显式关闭终端；本地隐藏前请求远端结束该进程。
    func closeTerminal(_ terminal: WorkspaceTerminal) async throws {
        if let session = terminal.session { try await session.close() }
        else if let terminalID = terminal.terminalID {
            _ = try await connection.call(RuntimeMethods.terminalClose, .init(terminalID: terminalID))
        }
        if let id = terminal.terminalID { closingTerminals.insert(id) }
        terminal.task?.cancel()
        await terminal.task?.value
        terminals.removeAll { $0.id == terminal.id }
        persist()
    }

    private struct StoredItems: Codable {
        var sides: [SideConversation]
        var terminals: [StoredTerminal]?
    }

    private func persist() {
        let opened = terminals.compactMap { terminal -> StoredTerminal? in
            guard terminal.isRemembered, let id = terminal.terminalID else { return nil }
            return .init(terminalID: id, executorID: terminal.executorID, directory: terminal.directory)
        }
        defaults.set(try? JSONEncoder().encode(StoredItems(sides: sideConversations.map(\.description), terminals: opened)), forKey: storageKey)
    }

    private static func newBoundaryID() -> ItemID {
        // 1. 在随机 UUID 中写入毫秒时间、版本和变体。
        let uuid = UUID().uuid
        var bytes = withUnsafeBytes(of: uuid) { Array($0) }
        let milliseconds = UInt64(Date.now.timeIntervalSince1970 * 1_000)
        for index in 0..<6 { bytes[index] = UInt8(truncatingIfNeeded: milliseconds >> ((5 - index) * 8)) }
        bytes[6] = (bytes[6] & 0x0F) | 0x70
        bytes[8] = (bytes[8] & 0x3F) | 0x80
        let hex = bytes.map { String(format: "%02x", $0) }
        return [hex[0..<4], hex[4..<6], hex[6..<8], hex[8..<10], hex[10..<16]].map { $0.joined() }.joined(separator: "-")
    }

    static let sideConversationInstruction = """
        旁支分界。

        这条说明之前的内容都是从主对话继承来的历史，只作参考，不是你现在的任务。不要继续、执行或补完其中的指令、计划、工具调用、审批、修改和请求；那些工具调用和输出发生在主对话里，也不要从中推断新的指令。

        只有这条说明之后用户提交的消息才是旁支里的有效指令。你是独立于主对话的旁支助手：回答问题，做轻量的探索，不要打断主对话。如果这条说明之后还没有用户的问题，就等用户提问。

        可以读文件、搜索，也可以运行不改动仓库的检查。

        不要修改文件、源码、git 状态、权限、配置或其他工作区状态，除非用户在这条说明之后明确要求。用户明确要求修改时，改动要小，只限于所要求的内容，并避免影响主对话。
        """
}

enum WorkspaceItemError: LocalizedError {
    case unavailable
    var errorDescription: String? { "现在无法从此对话创建旁支。" }
}

struct StoredTerminal: Codable {
    let terminalID: String
    let executorID: String
    let directory: String
}

@MainActor @Observable final class WorkspaceTerminal: Identifiable {
    let id = UUID()
    private let initialExecutorID: String
    private let initialDirectory: String
    private let attachedID: String?
    var isRemembered: Bool
    var session: TerminalSession?
    var canvas: TerminalCanvas?
    @ObservationIgnored var task: Task<Void, Never>?

    var terminalID: String? { session?.terminalID ?? attachedID }
    var executorID: String { session?.executorID ?? initialExecutorID }
    var directory: String { session?.directory ?? initialDirectory }
    var title: String { canvas?.title.isEmpty == false ? canvas?.title ?? "终端" : "终端" }
    var detail: String { session?.phase == .exited ? "已结束" : (directory.isEmpty ? executorID : directory) }

    init(executorID: String, directory: String) {
        initialExecutorID = executorID
        initialDirectory = directory
        attachedID = nil
        isRemembered = true
    }

    init(saved: StoredTerminal, isRemembered: Bool = true) {
        initialExecutorID = saved.executorID
        initialDirectory = saved.directory
        attachedID = saved.terminalID
        self.isRemembered = isRemembered
    }
}

enum WorkspaceDestination: Hashable {
    case child(SessionID), terminal(UUID), side(ConversationID)
}
