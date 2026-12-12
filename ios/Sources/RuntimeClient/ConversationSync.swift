import Foundation
import RuntimeProtocol

public enum ConversationSyncState: Equatable, Sendable {
    case syncing
    case synced
    case missing
    case failed(String)
}

// TurnView 保存订阅所见的一轮状态，终态未保存时 status 为空。
public struct TurnView: Equatable, Sendable {
    public let status: TurnStatus?
    public let finalModelCallID: ModelCallID?
    public let error: String?
    public let inputTokens: Int
    public let outputTokens: Int

    init(status: TurnStatus?, finalModelCallID: ModelCallID? = nil, error: String? = nil, inputTokens: Int = 0, outputTokens: Int = 0) {
        self.status = status
        self.finalModelCallID = finalModelCallID
        self.error = error
        self.inputTokens = inputTokens
        self.outputTokens = outputTokens
    }
}

// ConversationScreen 是对话和指定 Session 的只读画面，nil Session 表示还未打开根会话。
public struct ConversationScreen: Sendable {
    public let conversationID: ConversationID
    public let rootSessionID: SessionID?
    public let sessionID: SessionID?
    public let title: String
    public let conversation: Conversation?
    public let sessions: [SessionID: SessionRuntimeInfo]
    public let state: ConversationSyncState
    public let items: [ViewItem]
    // 增量只更新正文，不改变行的分组、配对与位置。
    public let itemStructureID: UUID
    public let lastDeliveredOrdinal: Ordinal
    public let earlierCursor: Ordinal?
    public let pageSeams: Set<ItemID>
    public let pendingInputs: SessionPendingInputs
    public let turns: [TurnID: TurnView]
    public let toolProgress: [String: AgentToolProgress]
    public let externalOptions: ExternalOptions?
    public let externalCapabilities: ExternalCapabilities?
    public let externalCommands: [ExternalCommand]?
    public let isRestoring: Bool
    public let restoreError: String?
}

// ConversationSync 保存同一对话的订阅以及每个已跟随 Session 的历史。
public actor ConversationSync {
    public let conversationID: ConversationID
    private let connection: RuntimeConnection
    private let observesConversation: Bool
    private let waitForDeltaBatch: @Sendable () async throws -> Void
    private var isRunning = false
    private var connectionStatus: ConnectionStatus = .disconnected
    private var rootSessionID: SessionID?
    private var followedSessionID: SessionID?
    private var title = ""
    private var conversation: Conversation?
    private var sessions: [SessionID: SessionRuntimeInfo] = [:]
    private var histories: [SessionID: SessionHistory] = [:]
    private var state: ConversationSyncState = .syncing
    private var generation: UInt64 = 0
    private var syncTask: Task<Void, any Error>?
    private var stagedNotifications: [ServerNotification] = []
    private var conversationSubscribed = false
    private var conversationSnapshotReady = false
    private var subscribedSessionID: SessionID?
    private var sessionSnapshotReady = false
    private var pagingGeneration: [SessionID: UInt64] = [:]
    private var deltaScreenTask: Task<Void, Never>?
    private var hasUnpublishedDeltas = false
    private var screenListeners: [UUID: ScreenListener] = [:]

    public init(conversationID: ConversationID, connection: RuntimeConnection) {
        self.init(conversationID: conversationID, connection: connection, waitForDeltaBatch: {
            try await ContinuousClock().sleep(for: .milliseconds(50))
        })
    }

    // 子会话只拥有自己的内容订阅，和主页共用一条连接。
    public init(conversationID: ConversationID, connection: RuntimeConnection, rootSessionID: SessionID, title: String, session: SessionRuntimeInfo) {
        self.conversationID = conversationID
        self.connection = connection
        self.rootSessionID = rootSessionID
        self.title = title
        sessions[session.session.id] = session
        observesConversation = false
        waitForDeltaBatch = { try await ContinuousClock().sleep(for: .milliseconds(50)) }
    }

    init(conversationID: ConversationID, connection: RuntimeConnection, waitForDeltaBatch: @escaping @Sendable () async throws -> Void) {
        self.conversationID = conversationID
        self.connection = connection
        self.waitForDeltaBatch = waitForDeltaBatch
        observesConversation = true
    }

    // run 跟随连接状态和对话通知，取消时作废同步并退订。
    public func run() async throws {
        // 1. 在任何打开请求之前登记通知消费者。
        guard !isRunning else { return }
        isRunning = true
        let events = await connection.events(for: .conversation(conversationID))
        for await event in events {
            switch event {
            case .statusChanged(let status): handleConnectionStatus(status)
            case .notification(let notification): handleNotification(notification)
            }
        }

        // 2. 停止接收后作废旧结果，等同步和画面任务结束，再退订。
        connectionStatus = .disconnected
        generation += 1
        syncTask?.cancel()
        _ = await syncTask?.result
        syncTask = nil
        deltaScreenTask?.cancel()
        await deltaScreenTask?.value
        deltaScreenTask = nil
        flushDeltaScreen()
        stagedNotifications.removeAll()
        let sessionID = subscribedSessionID
        let unsubscribeConversation = conversationSubscribed
        let connection = self.connection
        let conversationID = self.conversationID
        await Task {
            if let sessionID {
                _ = try? await connection.call(RuntimeMethods.sessionUnsubscribe, SessionParams(conversationID: conversationID, sessionID: sessionID))
            }
            if unsubscribeConversation {
                _ = try? await connection.call(RuntimeMethods.conversationUnsubscribe, ConversationParams(conversationID: conversationID))
            }
        }.value
        conversationSubscribed = false
        conversationSnapshotReady = false
        subscribedSessionID = nil
        sessionSnapshotReady = false
        for listener in screenListeners.values { listener.screens.finish() }
        screenListeners.removeAll()
        isRunning = false
    }

    // follow 切换内容订阅，保留已有历史以及同一份对话订阅。
    public func follow(_ sessionID: SessionID) async throws {
        // 1. 记录目标；断线时由下一次连接同步该目标。
        guard followedSessionID != sessionID else { return }
        followedSessionID = sessionID
        guard isRunning, connectionStatus == .connected else { return }
        try await startSync().value
    }

    // retry 在已连接时重新读取失败的订阅和历史。
    public func retry() async {
        guard isRunning, connectionStatus == .connected, case .failed = state else { return }
        _ = await startSync().result
    }

    // submit 发送新输入；队列只随服务端订阅更新。
    public func submit(_ content: [Content], mode: SessionInputMode, inputID: InputID) async throws {
        _ = try await connection.call(RuntimeMethods.conversationSubmitInput,
            SubmitInputParams(conversationID: conversationID, inputID: inputID, mode: mode, content: content.map(Optional.some)))
    }

    // steerInput 把待处理项补充到服务端允许接收的轮次。
    public func steerInput(_ itemID: ItemID, turnID: TurnID) async throws {
        _ = try await connection.call(RuntimeMethods.conversationSteerInput,
            SteerInputParams(conversationID: conversationID, itemID: itemID, turnID: turnID))
    }

    // interruptTurnWithInput 中断指定轮次并把待处理项提到队首。
    public func interruptTurnWithInput(_ turnID: TurnID, itemID: ItemID) async throws {
        _ = try await connection.call(RuntimeMethods.conversationInterruptTurnWithInput,
            InterruptTurnWithInputParams(conversationID: conversationID, itemID: itemID, turnID: turnID))
    }

    // withdrawInput 等服务端确认后交还正文；不提前删除队列项。
    public func withdrawInput(_ itemID: ItemID, returnContent: Bool = true) async throws -> [Content] {
        let result = try await connection.call(RuntimeMethods.conversationWithdrawInput,
            WithdrawInputParams(conversationID: conversationID, itemID: itemID, returnContent: returnContent))
        return (result.content ?? []).compactMap { $0 }
    }

    // interruptTurn 请求停止本对话正在运行的轮次。
    public func interruptTurn() async throws {
        _ = try await connection.call(RuntimeMethods.conversationInterruptTurn, ConversationParams(conversationID: conversationID))
    }

    // uploadAttachment 上传到对话所在执行环境，只交付服务端返回的文件引用。
    public func uploadAttachment(_ file: AttachmentFile, executorID: String) async throws -> FileRef {
        try await uploadConversationAttachment(file, connection: connection, conversationID: conversationID, executorID: executorID)
    }

    // loadTurnDetails 补齐已加载历史的轮次状态；失败时仍保留消息与实时通知。
    public func loadTurnDetails(in sessionID: SessionID) async {
        // 1. 只读取本屏已保存、尚未收到完整记录的轮次。
        guard state == .synced, let history = histories[sessionID] else { return }
        let generation = self.generation
        var seen = history.loadedTurnIDs
        let ids = history.items.compactMap { item -> TurnID? in
            guard item.ordinal != nil, !item.turnID.isEmpty, seen.insert(item.turnID).inserted else { return nil }
            return item.turnID
        }
        // 2. 合并同一代轮次，已经收到的实时终态优先于读取结果。
        for start in stride(from: 0, to: ids.count, by: 50) {
            let batch = Array(ids[start..<min(start + 50, ids.count)])
            let params = GetTurnsParams(conversationID: conversationID, sessionID: sessionID, turnIDs: batch)
            guard !Task.isCancelled, let result = try? await connection.call(RuntimeMethods.sessionTurnsGet, params),
                  !Task.isCancelled, self.generation == generation, var history = histories[sessionID] else { return }
            for turn in result.turns ?? [] where turn.status != .running {
                let live = history.turns[turn.id]
                history.turns[turn.id] = TurnView(status: live?.status == .running ? turn.status : live?.status ?? turn.status,
                    finalModelCallID: live?.finalModelCallID ?? turn.finalModelCallID, error: live?.error ?? turn.error,
                    inputTokens: turn.usage?.input ?? 0, outputTokens: turn.usage?.output ?? 0)
                history.loadedTurnIDs.insert(turn.id)
            }
            histories[sessionID] = history
            publishScreens()
        }
    }

    // loadEarlier 从指定 Session 的向前游标读一页，不修改已交付的日志尾部。
    public func loadEarlier(in sessionID: SessionID) async throws {
        // 1. 登记这代游标，只允许当前跟随且完成同步的 Session 翻页。
        guard connectionStatus == .connected, state == .synced,
              followedSessionID == sessionID, let cursor = histories[sessionID]?.earlierCursor,
              pagingGeneration[sessionID] != generation else { return }
        let generation = self.generation
        pagingGeneration[sessionID] = generation
        defer {
            if pagingGeneration[sessionID] == generation { pagingGeneration.removeValue(forKey: sessionID) }
        }
        // 2. 只接纳仍属于这代历史的分页结果。
        let page: ListItemsResult
        do {
            page = try await connection.call(RuntimeMethods.sessionItemsList, ListItemsParams(
                conversationID: conversationID, sessionID: sessionID, order: .desc, cursor: cursor, limit: 50
            ))
        } catch {
            if self.generation != generation { return }
            throw error
        }
        guard self.generation == generation, var history = histories[sessionID] else { return }
        let earlier = (page.items ?? []).reversed().compactMap { entry in
            entry.item.flatMap { ViewItem(item: $0, ordinal: entry.ordinal) }
        }
        if !earlier.isEmpty, let previousFirst = history.items.first { history.pageSeams.insert(previousFirst.id) }
        history.items.insert(contentsOf: earlier, at: 0)
        if !earlier.isEmpty { history.itemStructureID = UUID() }
        history.earlierCursor = page.nextCursor
        histories[sessionID] = history
        publishScreens()
    }

    // reload 重新加载外部 Session 并更新它的内容订阅。
    public func reload(_ sessionID: SessionID) async throws {
        // 1. 重载成功后，仅在仍跟随同一代 Session 时刷新。
        let generation = self.generation
        _ = try await connection.call(RuntimeMethods.sessionReload, SessionParams(conversationID: conversationID, sessionID: sessionID))
        if self.generation == generation, connectionStatus == .connected, followedSessionID == sessionID {
            sessionSnapshotReady = false
            try await startSync().value
        }
    }

    // screens 登记只读画面；不指定 Session 时观察根会话。
    public func screens(for sessionID: SessionID? = nil) -> AsyncStream<ConversationScreen> {
        // 1. 每位监听者先拿当前画面，再按需读取最新画面。
        let id = UUID()
        let (stream, screens) = AsyncStream<ConversationScreen>.makeStream(bufferingPolicy: .bufferingNewest(1))
        screens.onTermination = { [weak self] _ in Task { await self?.removeScreenListener(id) } }
        screenListeners[id] = ScreenListener(sessionID: sessionID, screens: screens)
        screens.yield(getScreen(for: sessionID))
        return stream
    }

    // 连接重新初始化后新建订阅，掉线时作废进行中的读取。
    private func handleConnectionStatus(_ status: ConnectionStatus) {
        // 1. 清除只属于已断开连接的登记，并保留已读历史。
        connectionStatus = status
        if status == .connected {
            startSync()
            return
        }
        generation += 1
        syncTask?.cancel()
        conversationSubscribed = false
        conversationSnapshotReady = false
        subscribedSessionID = nil
        sessionSnapshotReady = false
        stagedNotifications.removeAll()
        flushDeltaScreen()
        switch status {
        case .unauthorized: state = .failed("服务器拒绝了访问令牌")
        case .untrustedTarget: state = .failed("无法验证目标身份，请重新核对链接")
        case .incompatible: state = .failed("服务器协议版本不兼容")
        default: state = .syncing
        }
        publishScreens()
    }

    // 作废上一代同步并启动新一代；同一连接上的订阅请求串行收尾。
    @discardableResult
    private func startSync() -> Task<Void, any Error> {
        // 1. 先登记代次和通知缓冲，再执行可能挂起的 RPC。
        flushDeltaScreen()
        generation += 1
        let generation = self.generation
        stagedNotifications.removeAll()
        state = .syncing
        publishScreens()
        let previous = syncTask
        previous?.cancel()
        let task = Task {
            _ = await previous?.result
            do {
                try checkGeneration(generation)
                try await synchronize(generation)
            } catch {
                if generation == self.generation, !Task.isCancelled {
                    handleSyncFailure(error)
                }
                throw error
            }
        }
        syncTask = task
        return task
    }

    // 打开对话并读取缺少的订阅快照，再补齐本次跟随的历史。
    private func synchronize(_ generation: UInt64) async throws {
        let target = ConversationParams(conversationID: conversationID)
        // 1. 打开对话、确认跟随目标；退订换下的内容或上次未交付的快照。
        if observesConversation, !conversationSnapshotReady {
            let opened = try await connection.call(RuntimeMethods.conversationOpen, OpenConversationParams(conversationID: conversationID))
            try checkGeneration(generation)
            conversation = opened.conversation
            rootSessionID = opened.conversation.rootSessionID
            if followedSessionID == nil { followedSessionID = rootSessionID }
            if conversationSubscribed {
                _ = try await connection.call(RuntimeMethods.conversationUnsubscribe, target)
                try checkGeneration(generation)
                conversationSubscribed = false
                stagedNotifications.removeAll { $0.syncTarget?.kind == .conversation }
            }
        }
        guard let sessionID = followedSessionID else { return }
        let needsContent = !sessionSnapshotReady || subscribedSessionID != sessionID
        if needsContent, let oldSessionID = subscribedSessionID {
            _ = try await connection.call(RuntimeMethods.sessionUnsubscribe, SessionParams(conversationID: conversationID, sessionID: oldSessionID))
            try checkGeneration(generation)
            subscribedSessionID = nil
            sessionSnapshotReady = false
            stagedNotifications.removeAll { $0.syncTarget?.kind == .session && $0.syncTarget?.sessionID == oldSessionID }
        }

        // 2. 并行请求需要的两种订阅，保留运行信息供外部恢复失败时显示。
        let needsConversation = observesConversation && !conversationSnapshotReady
        if needsConversation { conversationSubscribed = true }
        if needsContent { subscribedSessionID = sessionID }
        async let conversation = needsConversation ? connection.call(RuntimeMethods.conversationSubscribe, target) : nil
        async let content = needsContent ? connection.call(RuntimeMethods.sessionSubscribe, SessionParams(conversationID: conversationID, sessionID: sessionID)) : nil
        let conversationSnapshot = try await conversation
        try checkGeneration(generation)
        let followed = conversationSnapshot?.sessions?.first { $0.session.id == sessionID } ?? sessions[sessionID]
        do {
            if let snapshot = try await content {
                try checkGeneration(generation)
                let history = try await readSessionHistory(snapshot, for: sessionID, isExternal: followed?.session.external != nil, generation: generation)
                try checkGeneration(generation)
                histories[sessionID] = history
                sessionSnapshotReady = true
            }
        } catch {
            try checkGeneration(generation)
            // Session 订阅失败时仍交付会话身份，供页面重载外部 Session。
            if let conversationSnapshot { applyConversationSnapshot(conversationSnapshot) }
            throw error
        }
        try checkGeneration(generation)
        if let conversationSnapshot { applyConversationSnapshot(conversationSnapshot) }
        for info in sessions.values where histories[info.session.id] != nil { reconcileTurns(info) }

        // 3. 交付快照和按到达顺序暂存的通知，包括新订阅已经关闭的情况。
        let staged = stagedNotifications
        stagedNotifications.removeAll()
        state = .synced
        for notification in staged {
            handleNotification(notification)
        }
        publishScreens()
    }

    // 读取快照对应的已保存项，合并成这一轮同步的 Session 历史。
    private func readSessionHistory(
        _ snapshot: SubscribeSessionResult, for sessionID: SessionID, isExternal: Bool, generation: UInt64
    ) async throws -> SessionHistory {
        // 1. 初始化或外部恢复读最近一页，普通重连从已交付序号往后补齐。
        var history = histories[sessionID] ?? SessionHistory()
        let restoring = snapshot.restoring == true
        let tail = snapshot.lastSavedOrdinal
        var saved: [LoggedItem] = []
        if isExternal { history = SessionHistory() }
        if !restoring {
            if history.hasInitialHistory {
                var cursor = history.lastDeliveredOrdinal
                while cursor < tail {
                    let page = try await connection.call(RuntimeMethods.sessionItemsList, ListItemsParams(
                        conversationID: conversationID, sessionID: sessionID, order: .asc, cursor: cursor, limit: 50
                    ))
                    try checkGeneration(generation)
                    let entries = (page.items ?? []).prefix { $0.ordinal <= tail }
                    guard let last = entries.last, last.ordinal > cursor else { break }
                    saved.append(contentsOf: entries)
                    cursor = last.ordinal
                }
            } else {
                let page = try await connection.call(RuntimeMethods.sessionItemsList, ListItemsParams(
                    conversationID: conversationID, sessionID: sessionID, order: .desc, limit: 50
                ))
                try checkGeneration(generation)
                saved = (page.items ?? []).reversed().filter { $0.ordinal <= tail }
                history.earlierCursor = page.nextCursor
            }
            history.appendSaved(saved)
            history.lastDeliveredOrdinal = tail
            history.hasInitialHistory = true
        }

        // 2. 按快照替换未保存部分，并写入外部状态和待处理输入。
        let streaming = (snapshot.streamingItems ?? []).compactMap { entry in
            entry.item.flatMap { ViewItem(item: $0, itemIndex: entry.itemIndex, isStreaming: true) }
        }
        history.items.removeAll { view in
            view.ordinal == nil && !streaming.contains { $0.turnID == view.turnID && $0.itemIndex == view.itemIndex }
        }
        for draft in streaming {
            if let index = draft.itemIndex { putDraft(draft.item, index: index, isStreaming: true, in: &history.items) }
        }
        history.itemStructureID = UUID()
        history.isRestoring = restoring
        history.restoreError = nil
        history.pendingInputs = snapshot.pendingInputs
        history.externalOptions = snapshot.options
        history.externalCapabilities = snapshot.capabilities
        history.externalCommands = snapshot.commands
        return history
    }

    private func applyConversationSnapshot(_ snapshot: SubscribeConversationResult) {
        title = snapshot.title
        sessions = Dictionary(uniqueKeysWithValues: (snapshot.sessions ?? []).map { ($0.session.id, $0) })
        conversationSnapshotReady = true
    }

    // 接收对话和 Session 内容通知；同步前暂存，主动退订的关闭通知不恢复。
    private func handleNotification(_ notification: ServerNotification) {
        // 1. 只接受当前订阅的 Session 内容。
        guard connectionStatus == .connected, let target = notification.syncTarget else { return }
        if target.kind == .session && target.sessionID != followedSessionID { return }
        if !observesConversation, target.kind == .conversation {
            guard case .sessionStatusUpdated = notification, target.sessionID == followedSessionID else { return }
        }
        if case .subscriptionClosed(let closed) = notification, closed.reason == "unsubscribed" { return }
        if state == .syncing {
            stagedNotifications.append(notification)
        } else {
            deliver(notification)
        }
    }

    // 应用通知中的已保存事实、草稿和状态。
    private func deliver(_ notification: ServerNotification) {
        // 1. 先交付之前收齐的增量；关闭的订阅进入独立恢复。
        if case .itemDelta = notification {} else { flushDeltaScreen() }
        if case .subscriptionClosed(let closed) = notification {
            if closed.reason.contains("external session cannot be restored") {
                subscribedSessionID = nil
                sessionSnapshotReady = false
                failRestore(closed.reason, for: closed.sessionID)
                state = .failed(closed.reason)
                publishScreens()
            } else {
                if closed.subscription == .conversation {
                    conversationSubscribed = false
                    conversationSnapshotReady = false
                } else {
                    subscribedSessionID = nil
                    sessionSnapshotReady = false
                }
                startSync()
            }
            return
        }
        if case .conversationTitleUpdated(let update) = notification {
            title = update.title
        } else if case .sessionStatusUpdated(let update) = notification {
            sessions[update.info.session.id] = update.info
            reconcileTurns(update.info)
        } else if let target = notification.syncTarget, histories[target.sessionID] != nil {
            if case .itemDelta(let event) = notification {
                if histories[target.sessionID]?.appendDelta(event) == true { scheduleDeltaScreen() }
                return
            }
            histories[target.sessionID]?.applyContent(notification)
        } else {
            return
        }
        publishScreens()
    }

    private func checkGeneration(_ generation: UInt64) throws {
        guard generation == self.generation else { throw CancellationError() }
        try Task.checkCancellation()
    }

    private func handleSyncFailure(_ error: any Error) {
        // 1. 已断开时等新连接；业务失败保留已读历史，外部会话允许重载。
        if let connectionError = error as? RuntimeConnectionError {
            switch connectionError {
            case .notConnected, .unconfirmed: return
            case .rpc("conversation/open", -32002, _, _):
                state = .missing
                publishScreens()
                return
            default: break
            }
        }
        stagedNotifications.removeAll()
        let message = error.localizedDescription
        if let sessionID = followedSessionID, sessions[sessionID]?.session.external != nil,
           case RuntimeConnectionError.rpc("session/subscribe", _, _, _) = error {
            failRestore(message, for: sessionID)
        }
        state = .failed(message)
        publishScreens()
    }

    private func failRestore(_ message: String, for sessionID: SessionID) {
        var history = histories[sessionID] ?? SessionHistory()
        history.isRestoring = false
        history.restoreError = message
        histories[sessionID] = history
    }

    private func reconcileTurns(_ info: SessionRuntimeInfo) {
        // 1. 用订阅确认活动轮和最近终态；清掉断线时残留的 running。
        guard var history = histories[info.session.id] else { return }
        history.turns = history.turns.filter { $0.value.status != .running || $0.key == info.activeTurnID }
        if let lastTurnID = info.lastTurnID {
            let previous = history.turns[lastTurnID]
            history.turns[lastTurnID] = TurnView(status: info.lastTurnStatus, finalModelCallID: previous?.finalModelCallID, error: previous?.error,
                inputTokens: previous?.inputTokens ?? 0, outputTokens: previous?.outputTokens ?? 0)
        }
        if let activeTurnID = info.activeTurnID { history.turns[activeTurnID] = TurnView(status: .running) }
        histories[info.session.id] = history
    }

    private func scheduleDeltaScreen() {
        // 1. 同一时间窗口只安排一次画面更新，不延迟应用原始增量。
        hasUnpublishedDeltas = true
        guard deltaScreenTask == nil else { return }
        deltaScreenTask = Task {
            try? await waitForDeltaBatch()
            deltaScreenTask = nil
            if !Task.isCancelled { flushDeltaScreen() }
        }
    }

    private func flushDeltaScreen() {
        if hasUnpublishedDeltas { publishScreens() }
    }

    private func publishScreens() {
        hasUnpublishedDeltas = false
        for listener in screenListeners.values { listener.screens.yield(getScreen(for: listener.sessionID)) }
    }

    private func getScreen(for sessionID: SessionID?) -> ConversationScreen {
        let sessionID = sessionID ?? rootSessionID
        let history = sessionID.flatMap { histories[$0] } ?? SessionHistory()
        return ConversationScreen(
            conversationID: conversationID, rootSessionID: rootSessionID, sessionID: sessionID, title: title, conversation: conversation,
            sessions: sessions, state: state, items: history.items, itemStructureID: history.itemStructureID, lastDeliveredOrdinal: history.lastDeliveredOrdinal,
            earlierCursor: history.earlierCursor, pageSeams: history.pageSeams, pendingInputs: history.pendingInputs, turns: history.turns,
            toolProgress: history.toolProgress, externalOptions: history.externalOptions,
            externalCapabilities: history.externalCapabilities, externalCommands: history.externalCommands,
            isRestoring: history.isRestoring, restoreError: history.restoreError
        )
    }

    private func removeScreenListener(_ id: UUID) { screenListeners.removeValue(forKey: id) }

    private struct ScreenListener {
        let sessionID: SessionID?
        let screens: AsyncStream<ConversationScreen>.Continuation
    }
}

// SessionHistory 是一个 Session 已交付的历史、生成中内容和会话状态。
private struct SessionHistory {
    var items: [ViewItem] = []
    var itemStructureID = UUID()
    var lastDeliveredOrdinal: Ordinal = 0
    var earlierCursor: Ordinal?
    var pageSeams: Set<ItemID> = []
    var pendingInputs = SessionPendingInputs(inputs: [])
    var turns: [TurnID: TurnView] = [:]
    var loadedTurnIDs: Set<TurnID> = []
    var toolProgress: [String: AgentToolProgress] = [:]
    var externalOptions: ExternalOptions?
    var externalCapabilities: ExternalCapabilities?
    var externalCommands: [ExternalCommand]?
    var isRestoring = false
    var restoreError: String?
    var hasInitialHistory = false
    // 更新草稿，并返回是否有画面需要发布。
    mutating func appendDelta(_ event: ItemEventParams) -> Bool {
        // 1. 只更新指定 Turn 和位置的未保存 Item。
        guard !isRestoring, let delta = event.delta, let index = draftIndex(event),
              let draft = ViewItem(item: applyItemDelta(delta, to: items[index].item), itemIndex: event.itemIndex, isStreaming: items[index].isStreaming) else { return false }
        items[index] = draft
        return true
    }

    // 更新 Session 的内容、工具进度、Turn 或待处理输入。
    mutating func applyContent(_ notification: ServerNotification) {
        // 1. 恢复期间只应用外部状态与待处理输入。
        switch notification {
        case .sessionExternalStateUpdated(let update):
            externalOptions = update.options
            externalCapabilities = update.capabilities
            externalCommands = update.commands
            return
        case .sessionPendingInputsUpdated(let update):
            pendingInputs = update.pendingInputs
            return
        default: break
        }
        if isRestoring { return }

        // 2. 保存、生成和终态按各自的事件推进。
        switch notification {
        case .itemStarted(let event):
            itemStructureID = UUID()
            if let item = event.item { putDraft(item, index: event.itemIndex, isStreaming: true, in: &items) }
        case .itemCompleted(let event), .itemInterrupted(let event):
            itemStructureID = UUID()
            if let item = event.item {
                putDraft(item, index: event.itemIndex, isStreaming: false, in: &items)
            } else if let index = draftIndex(event) {
                items.remove(at: index)
            }
        case .itemsSaved(let event):
            appendSaved(event.items ?? [])
        case .itemToolProgress(let event):
            guard let progress = event.toolProgress, !items.contains(where: { view in
                guard view.ordinal != nil, case .toolResult(_, let result) = view.item else { return false }
                return result?.callID == progress.callID
            }) else { return }
            toolProgress[progress.callID] = mergeToolProgress(progress, after: toolProgress[progress.callID])
        case .turnStarted(let event):
            turns[event.turnID] = TurnView(status: .running)
        case .turnFinished(let event):
            let saved = turns[event.turnID]
            turns[event.turnID] = TurnView(status: event.status, finalModelCallID: event.finalModelCallID,
                error: event.error, inputTokens: saved?.inputTokens ?? 0, outputTokens: saved?.outputTokens ?? 0)
        default: break
        }
    }

    func draftIndex(_ event: ItemEventParams) -> Int? {
        items.lastIndex { $0.ordinal == nil && $0.turnID == event.turnID && $0.itemIndex == event.itemIndex }
    }

    mutating func appendSaved(_ entries: [LoggedItem]) {
        // 1. 批量保存按 ID 建一次索引；单条通知直接查找原位置。
        if !entries.isEmpty { itemStructureID = UUID() }
        let isBatch = entries.count > 1
        var indices: [ItemID: Int] = [:]
        if isBatch {
            indices.reserveCapacity(items.count + entries.count)
            for (index, item) in items.enumerated() where indices[item.id] == nil { indices[item.id] = index }
        }
        // 2. 丢弃重复 ordinal，按 ID 原位替换或追加，结果覆盖工具进度。
        for entry in entries where entry.ordinal > lastDeliveredOrdinal {
            lastDeliveredOrdinal = entry.ordinal
            guard let item = entry.item, let view = ViewItem(item: item, ordinal: entry.ordinal) else { continue }
            if case .toolResult(_, let result) = item, let callID = result?.callID { toolProgress.removeValue(forKey: callID) }
            if let index = isBatch ? indices[view.id] : items.firstIndex(where: { $0.id == view.id }) {
                items[index] = view
            } else {
                if isBatch { indices[view.id] = items.count }
                items.append(view)
            }
        }
    }
}

private extension ServerNotification {
    // 取出同步主链实际处理的通知目标。
    var syncTarget: (kind: SubscriptionKind, sessionID: SessionID)? {
        switch self {
        case .conversationTitleUpdated(let p): (p.subscription, p.sessionID)
        case .sessionStatusUpdated(let p): (p.subscription, p.sessionID)
        case .sessionExternalStateUpdated(let p): (p.subscription, p.sessionID)
        case .sessionPendingInputsUpdated(let p): (p.subscription, p.sessionID)
        case .itemStarted(let p), .itemDelta(let p), .itemCompleted(let p), .itemInterrupted(let p), .itemToolProgress(let p): (p.subscription, p.sessionID)
        case .itemsSaved(let p): (p.subscription, p.sessionID)
        case .turnStarted(let p): (p.subscription, p.sessionID)
        case .turnFinished(let p): (p.subscription, p.sessionID)
        case .subscriptionClosed(let p): (p.subscription, p.sessionID)
        default: nil
        }
    }
}
