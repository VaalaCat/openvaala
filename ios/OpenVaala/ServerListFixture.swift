#if DEBUG
import Foundation
import RuntimeClient
import RuntimeProtocol

// ServerListFixtureTransport 为 App 测试生成 JSON-RPC 回包，仍由 RuntimeConnection 读取和分发。
actor ServerListFixtureTransport: RuntimeTransport {
    let host: String
    let token: String
    var frames: [Data] = []
    var reader: CheckedContinuation<Data, any Error>?
    var isOpen = false
    private(set) var openCount = 0
    private(set) var pingCount = 0
    var rejectList = false
    private(set) var terminalInputs: [Data] = []
    private(set) var terminalSubscribeCount = 0
    private(set) var terminalUnsubscribeCount = 0
    private var workspaceTerminals: [TerminalItem] = []
    private var workspaceSide: Conversation?
    private var workspaceSideItems: [LoggedItem] = []
    private var workspaceBoundary: Item?
    private(set) var workspaceCalls: [String] = []
    private var terminalSubscribeRequest: JSONValue?
    private var holdTerminalList = false
    private var replyTask: Task<Void, Never>?
    private let conversationID = "same-id"
    private let sessionID = "root"
    private let turnID = "fixture-turn"
    private let earlierTurnID = "earlier-turn"
    private var didFinishReply = false
    private var composerQueue: [(PendingInput, [Content?])] = []
    private var composerUploadAttempts = 0
    private var lostComposerInputID: InputID?
    private var composerReceipt: JSONValue?
    private var parityConversations: [ConversationID: Conversation] = [:]
    private var newConversation: Conversation?
    private var newAttachmentUploaded = false
    private var newInputID: InputID?
    private var newInputText: String?
    private var settingsProviders: [String: ProviderConfig] = [:]
    private var settingsAgents: [String: AgentConfig] = ["default": .init(name: "default", type: .native)]
    private var settingsExecutors: [String: ExecutorConfig] = [:]
    private var settingsDefaultModel = ""
    private(set) var settingsCalls: [String] = []

    init(host: String, token: String, holdTerminalList: Bool = false) {
        self.host = host
        self.token = token
        self.holdTerminalList = holdTerminalList
    }

    func open() async throws {
        openCount += 1
        if host.hasPrefix("retry-"), openCount == 1 { throw URLError(.notConnectedToInternet) }
        if token == "offline" { throw URLError(.notConnectedToInternet) }
        if token != "fixture" { throw RuntimeTransportError.unauthorized }
        isOpen = true
    }

    func close() async {
        isOpen = false
        replyTask?.cancel()
        await replyTask?.value
        replyTask = nil
        frames.removeAll()
        terminalSubscribeRequest = nil
        reader?.resume(throwing: URLError(.networkConnectionLost))
        reader = nil
    }

    func receiveJSON() async throws -> Data {
        guard isOpen else { throw URLError(.networkConnectionLost) }
        if !frames.isEmpty { return frames.removeFirst() }
        return try await withCheckedThrowingContinuation { reader = $0 }
    }

    func sendJSON(_ json: Data) async throws {
        if let notification = try? JSONDecoder().decode(ClientNotification.self, from: json),
           case .terminalInput(let input) = notification, let data = input.data {
            let message = try JSONDecoder().decode(JSONRPCMessage.self, from: json)
            if message.id == nil {
                terminalInputs.append(data)
                if host.hasPrefix("workspace-ui"), data == Data([13]) {
                    try await finishWorkspaceTerminal(input.terminalID)
                }
                return
            }
        }
        if let notification = try? JSONDecoder().decode(ClientNotification.self, from: json),
           case .terminalResize = notification,
           try JSONDecoder().decode(JSONRPCMessage.self, from: json).id == nil { return }
        let request = try JSONDecoder().decode(JSONRPCRequest.self, from: json)
        if request.method == RuntimeMethods.serverPing.name {
            pingCount += 1
            try reply(request.id, EmptyResult())
            return
        }
        if host.hasPrefix("settings-"), try replyToProviderSettings(request) || replyToAgentSettings(request) || replyToExecutorSettings(request) || replyToExtensionSettings(request) { return }
        if host.hasPrefix("workspace-"), try await replyToWorkspaceRequest(request) { return }
        if host.hasPrefix("parity-"), try await replyToParityRequest(request) { return }
        if host == ToolCardFixture.host, try replyToToolsRequest(request) { return }
        if host == "timeline.example.com", try replyToTimelineRequest(request) { return }
        if host.hasPrefix("new-"), try replyToNewConversationRequest(request) { return }
        let isComposer = host.hasPrefix("composer-")
        if isComposer, try replyToComposerRequest(request) { return }
        let now = Int64(Date.now.timeIntervalSince1970 * 1000)
        let isWest = host == "west.example.com"
        let title = isComposer ? "输入测试" : isWest ? "发布检查" : "同步笔记"
        let directory = "/workspace/demo"
        switch request.method {
        case "initialize":
            try reply(request.id, InitializeResult(serverInfo: ServerInfo(name: host), protocolVersion: "6", serverID: host))
        case "conversation/list":
            if rejectList {
                try send(JSONRPCMessage(id: request.id, error: JSONRPCError(code: -32000, message: "Fixture list unavailable")))
                return
            }
            let params = try JSONDecoder().decode(ListConversationsParams.self, from: JSONEncoder().encode(request.params))
            let cursor = params.cursor
            let name = cursor == nil ? title : "\(title)（较早）"
            let id = cursor == nil ? "same-id" : "earlier"
            let time = cursor == nil ? now : now - 86_400_000
            let matches = params.searchTerm.map { name.localizedCaseInsensitiveContains($0) } ?? true
            let row = ConversationListEntry(conversation: Conversation(
                id: id, executorSettings: ExecutorSettings(workspaceDirectories: ["local": directory]),
                updatedAt: time, title: name, rootSessionID: "root"
            ), rootSession: Session(id: "root", conversationID: id, agentName: "default"))
            try reply(request.id, ListConversationsResult(conversations: matches ? [row] : [],
                nextCursor: cursor == nil && isWest && params.searchTerm == nil ? RecordCursorConversationID(id: id, updatedAt: time) : nil))
        case "project/list":
            try reply(request.id, ListProjectsResult(projects: [Project(executorID: "local", directory: directory, name: "演示项目",
                latestUpdatedAt: now, createdAt: now, hasConversations: true)]))
        case "terminal/attach" where host == "workspace-dsr.example.com":
            try reply(request.id, TerminalAttachResult(executorID: "local", directory: "/workspace", rows: 24, cols: 80))
            try sendTerminalFrame(.init(terminalID: "dsr", data: Data("\u{1B}[6n".utf8), nextCursor: 4, truncated: false, hasMore: false))
        case "terminal/subscribe":
            terminalSubscribeCount += 1
            if holdTerminalList { terminalSubscribeRequest = request.id }
            else { try reply(request.id, TerminalListResult()) }
        case "terminal/unsubscribe":
            terminalUnsubscribeCount += 1
            try reply(request.id, EmptyResult())
        case "conversation/running/subscribe":
            try reply(request.id, RunningConversations(conversationIDs: isWest ? ["same-id"] : []))
        case "conversation/read", "conversation/open":
            try reply(request.id, ConversationResult(conversation: Conversation(id: conversationID,
                executorSettings: ExecutorSettings(), title: title, rootSessionID: sessionID)))
        case "conversation/subscribe":
            var sessions = [SessionRuntimeInfo(
                session: Session(id: sessionID, conversationID: conversationID, agentName: "default"), state: .running,
                activeTurnID: turnID, context: ContextUsage(window: 0, tokens: 0, source: .unknown),
                usage: TokenUsage(input: 0, output: 0, cacheRead: 0, cacheWrite: 0, reasoning: 0))]
            if host == "sessions.example.com" || host.hasPrefix("workspace-ui") {
                sessions.append(.init(session: Session(id: "branch", conversationID: conversationID, agentName: "default",
                    taskName: "检查分支", parentSessionID: sessionID), state: .idle,
                    context: .init(window: 0, tokens: 0, source: .unknown),
                    usage: .init(input: 0, output: 0, cacheRead: 0, cacheWrite: 0, reasoning: 0)))
            }
            try reply(request.id, SubscribeConversationResult(title: title, sessions: sessions))
        case "session/subscribe":
            let params = try JSONDecoder().decode(SessionParams.self, from: JSONEncoder().encode(request.params))
            try reply(request.id, SubscribeSessionResult(historySource: "native:\(params.sessionID)", lastSavedOrdinal: 59, pendingInputs: SessionPendingInputs()))
        case "session/items/list":
            let params = try JSONDecoder().decode(ListItemsParams.self, from: JSONEncoder().encode(request.params))
            if params.sessionID == "branch", host == "sessions.example.com" || host.hasPrefix("workspace-ui") {
                try reply(request.id, ListItemsResult(items: [logged(1, message(id: "child-answer", text: "这是子会话的回复"))]))
            } else if params.cursor != nil {
                let older = (1...9).reversed().map { ordinal in
                    logged(ordinal, message(id: "history-\(ordinal)", text: "早期记录 \(ordinal)", user: true, turn: earlierTurnID))
                }
                try reply(request.id, ListItemsResult(items: older))
            } else {
                let history = (10...54).map { ordinal in
                    logged(ordinal, message(id: "history-\(ordinal)", text: "历史记录 \(ordinal)", user: ordinal.isMultiple(of: 2)))
                }
                let latest = [
                    logged(55, message(id: "input", text: "请整理本次发布验证记录。", user: true)),
                    logged(56, .reasoning(.init(id: "reasoning", turnID: turnID), Reasoning(status: .completed, summary: ["检查条目、结果和验证脚本。"]))),
                    logged(57, .toolCall(.init(id: "tool", turnID: turnID), ToolCall(callID: "check", name: "read_file", arguments: "{\"path\":\"notes.md\"}", status: .ready))),
                    logged(58, .toolResult(.init(id: "result", turnID: turnID), ToolResult(callID: "check", content: .string("两项检查已通过。")))),
                    logged(59, message(id: "report", text: """
                        ## 发布报告

                        - 配置检查通过
                        - 测试检查通过

                        [查看文档](https://example.com/docs)

                        | 检查 | 状态 |
                        | --- | --- |
                        | smoke | 通过 |
                        """))
                ]
                try reply(request.id, ListItemsResult(items: Array((history + latest).reversed()), nextCursor: 10))
                if replyTask == nil, host == "west.example.com" {
                    replyTask = Task { try? await streamReply() }
                }
            }
        case "session/turns/get":
            let params = try JSONDecoder().decode(GetTurnsParams.self, from: JSONEncoder().encode(request.params))
            let turns = (params.turnIDs ?? []).map { id in
                let status: TurnStatus = id == earlierTurnID ? .interrupted : (didFinishReply ? .completed : .running)
                return Turn(id: id, conversationID: conversationID, sessionID: sessionID, status: status)
            }
            try reply(request.id, GetTurnsResult(turns: turns))
        case "session/unsubscribe":
            replyTask?.cancel()
            await replyTask?.value
            replyTask = nil
            try reply(request.id, EmptyResult())
        case "conversation/unsubscribe", "conversation/running/unsubscribe", "conversation/interruptTurn":
            try reply(request.id, EmptyResult())
        default:
            try send(JSONRPCMessage(id: request.id, error: JSONRPCError(code: -32601,
                message: "Fixture 未处理 \(request.method)")))
        }
    }

    func setListUnavailable(_ value: Bool) { rejectList = value }

    func confirmComposerInput() throws {
        guard let id = composerReceipt, let entry = composerQueue.first else { throw URLError(.badServerResponse) }
        composerReceipt = nil
        try reply(id, SubmitInputResult(itemID: entry.0.itemID))
    }

    func sendTerminalFrame(_ output: TerminalOutputParams) throws { try notify(.terminalOutput(output)) }

    func holdInitialTerminals(_ hold: Bool) { holdTerminalList = hold }

    func replyWithInitialTerminals(_ terminals: [TerminalItem]) throws {
        guard let id = terminalSubscribeRequest else { return }
        terminalSubscribeRequest = nil
        try reply(id, TerminalListResult(terminals: terminals))
    }

    func publishTerminalList(_ terminals: [TerminalItem]) throws {
        try notify(.terminalListChanged(.init(terminals: terminals)))
    }

    func endTerminalList() throws {
        try notify(.terminalListClosed(.init(reason: "测试订阅关闭")))
    }

    // 构造工作区会话、终端帧和独立的旁支历史。
    private func replyToWorkspaceRequest(_ request: JSONRPCRequest) async throws -> Bool {
        let raw = try JSONEncoder().encode(request.params)
        let sideID = "fixture-side"
        let sideRoot = "fixture-side-root"
        let sideTurn = "fixture-side-turn"
        let target = try? JSONDecoder().decode(ConversationParams.self, from: raw).conversationID
        if ["conversation/fork", "conversation/appendContextItems", "conversation/submitInput", "conversation/interruptTurn", "conversation/unsubscribe", "session/unsubscribe"].contains(request.method) {
            workspaceCalls.append(request.method + ":" + (target ?? ""))
        }
        switch request.method {
        case "conversation/fork":
            let params = try JSONDecoder().decode(ForkConversationParams.self, from: raw)
            guard params.ephemeral == true, params.conversationID == conversationID else { return false }
            let side = Conversation(id: sideID, executorSettings: params.executorSettings, title: "临时对话", rootSessionID: sideRoot, forkedFromID: conversationID)
            workspaceSide = side
            try reply(request.id, ConversationResult(conversation: side))
        case "conversation/appendContextItems" where target == sideID:
            let params = try JSONDecoder().decode(AppendContextItemsParams.self, from: raw)
            if case .clientInstruction(let metadata, let instruction)? = params.items?.first ?? nil {
                workspaceBoundary = .clientInstruction(.init(id: metadata.id, turnID: sideTurn), instruction)
            }
            try reply(request.id, EmptyResult())
        case "conversation/submitInput" where target == sideID:
            let params = try JSONDecoder().decode(SubmitInputParams.self, from: raw)
            let input = params.content?.compactMap { $0 }.first
            if case .text(let text?) = input, let workspaceBoundary {
                if text.text == "确认失败" {
                    try send(JSONRPCMessage(id: request.id, error: .init(code: -32000, message: "旁支发送失败")))
                    return true
                }
                let ordinal = workspaceSideItems.last?.ordinal ?? 1
                if workspaceSideItems.isEmpty { workspaceSideItems.append(.init(ordinal: ordinal + 1, item: workspaceBoundary)) }
                workspaceSideItems.append(logged(workspaceSideItems.count + 2, message(id: "side-input-\(workspaceSideItems.count)", text: text.text, user: true, turn: sideTurn)))
                workspaceSideItems.append(logged(workspaceSideItems.count + 2, message(id: "side-answer-\(workspaceSideItems.count)", text: "发布前先检查构建产物，再验证暂存环境。", turn: sideTurn)))
                try reply(request.id, SubmitInputResult(itemID: "side-input"))
            } else { return false }
        case "conversation/read" where target == sideID, "conversation/open" where target == sideID:
            guard target == sideID, let workspaceSide else { return false }
            try reply(request.id, ConversationResult(conversation: workspaceSide))
        case "conversation/subscribe" where target == sideID:
            let session = Session(id: sideRoot, conversationID: sideID, agentName: "default")
            try reply(request.id, SubscribeConversationResult(title: "临时对话", sessions: [
                .init(session: session, state: .running, activeTurnID: sideTurn,
                      context: .init(window: 0, tokens: 0, source: .unknown), usage: .init(input: 0, output: 0, cacheRead: 0, cacheWrite: 0, reasoning: 0))]))
        case "session/subscribe" where target == sideID:
            try reply(request.id, SubscribeSessionResult(historySource: "native:\(sideRoot)", lastSavedOrdinal: workspaceSideItems.last?.ordinal ?? 1, pendingInputs: .init()))
        case "session/items/list" where target == sideID:
            let params = try JSONDecoder().decode(ListItemsParams.self, from: raw)
            let inherited = logged(1, message(id: "side-inherited", text: "旁支不应显示的主对话历史", user: true))
            if params.cursor != nil {
                try reply(request.id, ListItemsResult(items: Array(([inherited] + workspaceSideItems.prefix(1)).reversed())))
            } else if workspaceSideItems.count > 1 {
                try reply(request.id, ListItemsResult(items: Array(workspaceSideItems.dropFirst().reversed()), nextCursor: 3))
            } else { try reply(request.id, ListItemsResult(items: [inherited])) }
        case "skill/list" where host.hasPrefix("workspace-ui"):
            try reply(request.id, [SkillInfo(name: "btw-release", description: "发布前检查", path: "review/SKILL.md", executor: "local")])
        case "terminal/subscribe" where host.hasPrefix("workspace-ui"):
            try reply(request.id, TerminalListResult(terminals: workspaceTerminals))
        case "terminal/open" where host.hasPrefix("workspace-ui"):
            let params = try JSONDecoder().decode(TerminalOpenParams.self, from: raw)
            let terminal = TerminalItem(terminalID: "workspace-pty-\(UUID())", executorID: "local", directory: "/workspace/release", startedAt: "", conversationID: params.conversationID)
            workspaceTerminals.append(terminal)
            try reply(request.id, TerminalOpenResult(terminalID: terminal.terminalID, executorID: terminal.executorID, directory: terminal.directory))
            try publishTerminalList(workspaceTerminals)
            let display = "\u{1B}]0;发布终端\u{7}release$ printf 'pid=%s cwd=%s\\n' \"$$\" \"$PWD\"\r\npid=2419 cwd=/workspace/release\r\nrelease$ stty size\r\n24 80\r\n\r\n\u{1B}[32mPASS\u{1B}[0m  Build artifacts\r\n\u{1B}[33mWAIT\u{1B}[0m  Staging verification\r\n\r\nrelease$ "
            let bytes = Data(display.utf8)
            try sendTerminalFrame(.init(terminalID: terminal.terminalID, data: bytes, nextCursor: UInt64(bytes.count), truncated: host.contains("truncated"), hasMore: false))
        default: return false
        }
        return true
    }

    private func finishWorkspaceTerminal(_ id: String) async throws {
        let data = Data("exit 7\r\n\r\nDONE\r\n".utf8)
        try sendTerminalFrame(.init(terminalID: id, data: data, nextCursor: 1000, truncated: false, hasMore: false))
        workspaceTerminals.removeAll { $0.terminalID == id }
        try publishTerminalList(workspaceTerminals)
        try notify(.terminalExited(.init(terminalID: id, exitCode: 7)))
    }

    private func replyToParityRequest(_ request: JSONRPCRequest) async throws -> Bool {
        let raw = try JSONEncoder().encode(request.params)
        let repo = "/workspace/release"
        let turn = "review-turn"
        let model = ModelRef(providerID: "fixture", modelID: "review-small")
        let now = Int64(Date.now.timeIntervalSince1970 * 1_000)
        let context = ContextUsage(window: 128_000, tokens: 28_928, source: .estimated)
        let usage = TokenUsage(input: 12_432, output: 804, cacheRead: 16_384, cacheWrite: 0, reasoning: 0)
        let records = [("release", "发布前检查", nil), ("notes", "部署记录", nil), ("tools", "发布工具详情", nil), ("archive", "上周发布归档", now - 604_800_000)] as [(String, String, Int64?)]
        if parityConversations.isEmpty {
            for (id, title, archived) in records {
                parityConversations[id] = Conversation(id: id, executorSettings: .init(defaultExecutorID: "local", workspaceDirectories: ["local": repo]),
                    updatedAt: archived ?? now, title: title, rootSessionID: "root-\(id)", archivedAt: archived, source: .local)
            }
        }
        func session(_ record: Conversation) -> Session {
            let imported = record.id == "imported"
            return .init(id: record.rootSessionID, conversationID: record.id, agentName: imported ? "studio" : "default",
                model: .init(ref: model, reasoningEffort: "medium"), external: imported ? .init(agentType: .acp, executorID: "local", cwd: repo) : nil)
        }
        func reject(_ message: String) throws {
            try send(JSONRPCMessage(id: request.id, error: JSONRPCError(code: -32000, message: message)))
        }
        switch request.method {
        case "agent/list", "agent/getOptions", "model/list":
            return try replyToNewConversationRequest(request)
        case "executor/list":
            try reply(request.id, ListExecutorsResult(defaultExecutorID: "local", executors: [
                .init(id: "local", kind: .local, workspaceDirectory: repo, pathStyle: .posix), .init(id: "staging", kind: .ssh, workspaceDirectory: "/srv/staging", pathStyle: .posix)]))
        case "executor/resolveDirectory":
            let params = try JSONDecoder().decode(ResolveDirectoryParams.self, from: raw)
            try reply(request.id, ResolveDirectoryResult(workspaceDirectory: params.directory.hasPrefix("/") ? params.directory : "/srv/staging/\(params.directory)"))
        case "project/list":
            try reply(request.id, ListProjectsResult(projects: [.init(executorID: "local", directory: repo, name: "发布验证",
                latestUpdatedAt: now, createdAt: now, hasConversations: true)]))
        case "conversation/list":
            let params = try JSONDecoder().decode(ListConversationsParams.self, from: raw)
            let rows = parityConversations.values.sorted { $0.id < $1.id }.filter { row in
                (row.archivedAt != nil) == (params.archived == true) && params.source != "world" &&
                    (params.searchTerm.map { term in row.title?.localizedCaseInsensitiveContains(term) == true } ?? true)
            }.map { ConversationListEntry(conversation: $0, rootSession: session($0)) }
            try reply(request.id, ListConversationsResult(conversations: rows))
        case "conversation/running/subscribe": try reply(request.id, RunningConversations(conversationIDs: []))
        case "conversation/read", "conversation/open":
            let params = try JSONDecoder().decode(ConversationParams.self, from: raw)
            if let record = parityConversations[params.conversationID] { try reply(request.id, ConversationResult(conversation: record)) }
            else { try reject("找不到对话") }
        case "conversation/setTitle":
            let params = try JSONDecoder().decode(SetConversationTitleParams.self, from: raw)
            parityConversations[params.conversationID]?.title = params.title
            try reply(request.id, EmptyResult())
            if let record = parityConversations[params.conversationID] {
                try notify(.conversationTitleUpdated(.init(conversationID: record.id, sessionID: record.rootSessionID, subscription: .conversation, title: params.title)))
            }
        case "conversation/setArchived":
            let params = try JSONDecoder().decode(SetConversationArchivedParams.self, from: raw)
            if var record = parityConversations[params.conversationID] {
                record.archivedAt = params.archived ? now : nil; parityConversations[record.id] = record
                try reply(request.id, ConversationResult(conversation: record))
            } else { try reject("找不到对话") }
        case "conversation/delete":
            let params = try JSONDecoder().decode(ConversationParams.self, from: raw)
            parityConversations[params.conversationID] = nil
            try reply(request.id, EmptyResult())
        case "conversation/fork":
            let params = try JSONDecoder().decode(ForkConversationParams.self, from: raw)
            guard params.conversationID == "release", params.sourceSessionID == "root-release",
                  params.beforeTurnID == nil || params.beforeTurnID == turn else { try reject("分叉来源不符"); return true }
            let record = Conversation(id: "fork", executorSettings: params.executorSettings,
                updatedAt: now, title: "分叉后的发布检查", rootSessionID: "root-fork", forkedFromID: params.conversationID)
            parityConversations[record.id] = record
            try reply(request.id, ConversationResult(conversation: record))
        case "conversation/submitInput":
            let params = try JSONDecoder().decode(SubmitInputParams.self, from: raw)
            guard params.conversationID == "fork", params.inputID != nil else { try reject("首条消息目标不符"); return true }
            try reply(request.id, SubmitInputResult(itemID: "fork-input"))
        case "conversation/setExecutorSettings":
            let params = try JSONDecoder().decode(SetExecutorSettingsParams.self, from: raw)
            guard var record = parityConversations[params.conversationID] else { try reject("找不到对话"); return true }
            record.executorSettings = params.executorSettings
            parityConversations[record.id] = record
            try reply(request.id, ConversationResult(conversation: record))
        case "conversation/subscribe":
            let params = try JSONDecoder().decode(ConversationParams.self, from: raw)
            guard let record = parityConversations[params.conversationID] else { try reject("找不到对话"); return true }
            let root = SessionRuntimeInfo(session: session(record), state: .idle, lastTurnID: turn, lastTurnStatus: .completed, context: context, usage: usage)
            let branch = SessionRuntimeInfo(session: .init(id: "parity-worker", conversationID: record.id, agentName: "studio", taskName: "核对测试结果",
                parentSessionID: record.rootSessionID, external: .init(agentType: .acp, executorID: "local", cwd: repo)), state: .idle, context: context, usage: usage)
            try reply(request.id, SubscribeConversationResult(title: record.title ?? "", sessions: ["release", "tools"].contains(record.id) ? [root, branch] : [root]))
        case "session/get":
            let params = try JSONDecoder().decode(GetSessionParams.self, from: raw)
            if let record = parityConversations.values.first(where: { $0.rootSessionID == params.sessionID }) {
                try reply(request.id, SessionResult(session: session(record)))
            } else { try reject("找不到会话") }
        case "session/subscribe":
            let params = try JSONDecoder().decode(SessionParams.self, from: raw)
            let options = params.sessionID == "parity-worker" ? ExternalOptions(model: .init(kind: "model", id: "model", label: "模型", currentValue: "Studio Review"),
                thought: .init(kind: "thought", id: "effort", label: "推理强度", currentValue: "适中")) : nil
            let historySource = params.sessionID == "parity-worker" || params.conversationID == "imported" ? "external:studio:local:" : "native:\(params.sessionID)"
            try reply(request.id, SubscribeSessionResult(options: options, historySource: historySource, lastSavedOrdinal: 99, pendingInputs: .init()))
        case "session/items/list":
            let params = try JSONDecoder().decode(ListItemsParams.self, from: raw)
            let rows: [LoggedItem]
            if params.sessionID == "parity-worker" { rows = [logged(1, message(id: "worker", text: "已核对所有测试结果。", turn: turn))] }
            else if params.conversationID == "tools" {
                let tools = [
                    ("edit_file", #"{"path":"release.md","executor":"staging","old_text":"Draft","new_text":"Ready"}"#,
                     #"{"path":"release.md","diff":"-Draft\n+Ready"}"#),
                    ("apply_patch", #"{"patch":"*** Begin Patch\n*** Update File: release.md\n-Previous\n+Ready\n*** Add File: checks.txt\n+All checks passed\n*** End Patch"}"#,
                     #"{"updated":["release.md"],"added":["checks.txt"]}"#),
                    ("list_agents", "{}", #"{"agents":[{"session":{"id":"parity-worker","task_name":"核对测试结果"},"status":{"state":"idle","pending_input_count":0},"context_window":128000,"usage":{"input":12432,"output":804,"cache_read":16384}}]}"#)
                ]
                rows = tools.enumerated().flatMap { index, tool in
                    let id = "parity-tool-\(index)"
                    return [logged(index * 2 + 1, .toolCall(.init(id: id, turnID: turn), .init(callID: id, name: tool.0, arguments: tool.1, status: .ready))),
                        logged(index * 2 + 2, .toolResult(.init(id: id + "-result", turnID: turn), .init(callID: id, content: .string(tool.2))))]
                }.reversed()
            }
            else if params.conversationID == "release" {
                let user = Item.message(.init(id: "parity-user", turnID: turn), .init(from: .init(kind: .user, id: "user"), content: [
                    .text(.init(text: "请核对这次的发布清单。")), .text(.init(text: "随附：上一个版本的验收笔记。", isContext: true)),
                    .reference(.init(source: .init(kind: "file", location: .init(conversationID: "release", sessionID: sessionID,
                        path: "docs/release-checks.md")), excerpt: "发布前的自动化测试与人工确认项。", comment: ""))]))
                let agent = Item.message(.init(id: "parity-agent", turnID: turn), .init(from: .init(kind: .agent, id: "parity-worker"), content: [
                    .text(.init(text: "测试矩阵全部通过。已核对构建产物、发布目录、分支状态以及回滚说明，无需在发布前追加检查。"))],
                    agentSender: .init(taskName: "核对测试结果", relation: .child), subagentNotification: .init(sourceTurnID: turn, status: .completed)))
                let table = message(id: "parity-table", text: "## 发布检查结果\n\n| 环境 | 构建 | 验收 | 发布说明 |\n|---|---|---|---|\n| iOS 模拟器 | 通过 | 通过 | 已准备好可供审核的版本 |\n| 开发服务器 | 通过 | 待确认 | 检查连接后再公布 |", turn: turn)
                rows = [logged(3, table), logged(2, agent), logged(1, user)]
            } else { rows = [logged(1, message(id: "parity-other", text: params.conversationID == "fork" ? "已收到分叉后的首条消息。" : "已加载会话历史。", turn: turn))] }
            try reply(request.id, ListItemsResult(items: rows, nextCursor: params.conversationID == "release" && params.cursor == nil ? 1 : nil))
        case "session/turns/get":
            let params = try JSONDecoder().decode(GetTurnsParams.self, from: raw)
            try reply(request.id, GetTurnsResult(turns: [.init(id: turn, conversationID: params.conversationID, sessionID: params.sessionID,
                status: .completed, usage: usage)]))
        case "session/contextUsage":
            try reply(request.id, SessionContextUsage(window: 128_000, thresholdTokens: 100_000, nextRequest: context,
                lastRequest: .init(modelCallID: "review-call", model: model, usage: usage, estimatedTokens: 28_928), systemTokens: 1_200, toolTokens: 720))
        case "conversation/compact":
            let params = try JSONDecoder().decode(ConversationParams.self, from: raw)
            guard params.conversationID == "release" else { try reject("压缩对话不符"); return true }
            try reply(request.id, CompactContextResult(turnID: "compact-review"))
        case "skill/list": try reply(request.id, [SkillInfo(name: "review-release", description: "核对发布清单和构建产物", path: "release/SKILL.md", executor: "local")])
        case "mcpServer/list": try reply(request.id, ListMCPServersResult(servers: [
            .init(executorID: "local", serverID: "documentation", state: .connected, required: true),
            .init(executorID: "staging", serverID: "build-status", state: .failed, required: false, error: "服务器未响应")]))
        case "agent/listSessions":
            let params = try JSONDecoder().decode(ExternalSessionsRequest.self, from: raw)
            guard params.agentName == "studio", params.executorID == "local" else { try reject("导入环境不符"); return true }
            try reply(request.id, ExternalSessionsResult(sessions: [
                .init(sessionID: "ext-release", cwd: repo, title: "构建结果复核", updatedAt: now),
                .init(sessionID: "ext-notes", cwd: repo, title: "整理升级笔记", updatedAt: now - 3600000)]))
        case "agent/previewSession":
            try reply(request.id, ExternalSessionPreview(firstUserMessage: "复核这次构建的验收结果。", lastUserMessage: "确认一下暂存环境的发布记录。"))
        case "session/import":
            let params = try JSONDecoder().decode(ImportSessionRequest.self, from: raw)
            let record = Conversation(id: "imported", executorSettings: .init(defaultExecutorID: params.executorID, workspaceDirectories: ["local": repo]),
                title: params.title, rootSessionID: "root-imported")
            parityConversations[record.id] = record
            try reply(request.id, ConversationResult(conversation: record))
        case "session/reload", "conversation/unsubscribe", "session/unsubscribe", "conversation/running/unsubscribe":
            try reply(request.id, EmptyResult())
        default: return false
        }
        return true
    }

    private func replyToNewConversationRequest(_ request: JSONRPCRequest) throws -> Bool {
        let raw = try JSONEncoder().encode(request.params)
        let newID = "new-conversation", rootID = "new-root"
        func reject(_ description: String) throws {
            try send(JSONRPCMessage(id: request.id, error: JSONRPCError(code: -32000, message: description)))
        }
        switch request.method {
        case "agent/list":
            try reply(request.id, ListAgentsResult(agents: [.init(name: "default", type: .native), .init(name: "studio", type: .acp)]))
        case "executor/list":
            try reply(request.id, ListExecutorsResult(defaultExecutorID: "local", executors: [
                .init(id: "local", kind: .local, workspaceDirectory: "/workspace", pathStyle: .posix), .init(id: "remote", kind: .ssh, workspaceDirectory: "/srv/root", pathStyle: .posix)]))
        case "model/list":
            let params = try JSONDecoder().decode(ListModelsParams.self, from: raw)
            let external = params.agentName == "studio"
            let ref = ModelRef(providerID: external ? "studio" : "local", modelID: "small")
            let model = ModelDefinition(ref: ref, displayName: external ? "Studio Small" : "Local Small",
                harnessToolProfile: .default, contextWindow: 1024, maxOutputTokens: 512, thinkingEnabled: !external,
                reasoningEfforts: external ? nil : ["low", "high"], defaultReasoningEffort: external ? nil : "low", capabilities: .init())
            try reply(request.id, ModelList(models: [model], agentDefaultModel: ref))
        case "agent/getOptions":
            let params = try JSONDecoder().decode(AgentOptionsRequest.self, from: raw)
            guard params.agentName == "studio" else { try reject("Agent 不符"); return true }
            let mode = params.selections?.first { $0.id == "workflow" }?.value ?? "plan"
            let groups: [ExternalOptionGroup] = mode == "code" ? [
                .init(kind: "custom", id: "review", label: "Review depth", currentValue: "normal", options: [
                    .init(value: "normal", label: "Normal"), .init(value: "deep", label: "Deep")]) ] : []
            let model = params.selections?.first { $0.kind == "model" }?.value ?? "small"
            try reply(request.id, ExternalOptions(mode: .init(kind: "mode", id: "workflow", label: "Workflow", currentValue: mode,
                options: [.init(value: "plan", label: "Plan"), .init(value: "code", label: "Code")]),
                model: .init(kind: "model", id: "model", label: "Model", currentValue: model,
                options: [.init(value: "small", label: "Studio Small"), .init(value: "dynamic", label: "Studio Dynamic")]), others: groups))
        case "executor/listDirectories":
            let params = try JSONDecoder().decode(ListDirectoriesParams.self, from: raw)
            if params.executorID == "remote" {
                switch params.directory {
                case "": try reply(request.id, WorkspaceDirectories(directory: "/srv/root", directories: ["project"]))
                case "project", "/srv/root/project": try reply(request.id, WorkspaceDirectories(directory: "/srv/root/project", directories: []))
                default: try reject("目录不可用")
                }
            } else {
                guard params.executorID == "local", params.baseDirectory == "/workspace/demo" else { try reject("目录浏览参数不符"); return true }
                let directory = params.directory.isEmpty ? "/workspace/demo" : params.directory
                try reply(request.id, WorkspaceDirectories(directory: directory,
                    directories: directory == "/workspace/demo" ? ["src"] : []))
            }
        case "executor/resolveDirectory":
            let params = try JSONDecoder().decode(ResolveDirectoryParams.self, from: raw)
            guard params.executorID == "remote", params.directory == "project" else { try reject("目录不可用"); return true }
            try reply(request.id, ResolveDirectoryResult(workspaceDirectory: "/srv/root/project"))
        case "conversation/create":
            let params = try JSONDecoder().decode(CreateConversationParams.self, from: raw)
            let isRouteRegression = host.hasPrefix("new-route-") && params.agentName == "default"
            let isStudioFixture = params.agentName == "studio" && params.model?.ref.providerID == "studio" &&
                params.model?.ref.modelID == "small" && params.executorSettings.defaultExecutorID == "remote" &&
                params.executorSettings.workspaceDirectories == ["remote": "/srv/root/project"] &&
                params.initialOptions?.contains(where: { $0.id == "workflow" && $0.value == "code" }) == true
            guard newConversation == nil, isRouteRegression || isStudioFixture else {
                try reject("新建参数不符或重复创建"); return true
            }
            let record = Conversation(id: newID, executorSettings: params.executorSettings,
                updatedAt: Int64(Date.now.timeIntervalSince1970 * 1000), title: "新建结果", rootSessionID: rootID)
            newConversation = record
            try reply(request.id, ConversationResult(conversation: record))
        case "attachment/uploadChunk":
            let params = try JSONDecoder().decode(UploadAttachmentChunkParams.self, from: raw)
            guard !newAttachmentUploaded, params.executorID == "remote", params.conversationID == newID,
                  params.fileName == "notes.txt", params.offset == 0, params.final, params.data == Data("notes".utf8) else { try reject("上传目标不符或重复上传"); return true }
            newAttachmentUploaded = true
            try reply(request.id, UploadAttachmentChunkResult(receivedSize: 5,
                attachment: FileRef(name: "notes.txt", mime: "text/plain", size: 5, path: "/uploaded/notes.txt")))
        case "conversation/submitInput":
            let params = try JSONDecoder().decode(SubmitInputParams.self, from: raw)
            if host.hasPrefix("new-route-"), params.conversationID == newID,
               let content = params.content?.compactMap({ $0 }), case .text(let text?)? = content.first,
               text.text == "first after removing old server" {
                newInputText = text.text
                try reply(request.id, SubmitInputResult(itemID: "new-input"))
                return true
            }
            guard let inputID = params.inputID, params.conversationID == newID, params.mode == .normal,
                  let content = params.content?.compactMap({ $0 }), content.count == 3,
                  case .text(let text?) = content[0], text.text == "first from native UI",
                  case .image = content[1], case .file(let ref?) = content[2], ref.path == "/uploaded/notes.txt" else {
                try reject("首条参数不符"); return true
            }
            if newInputID == nil {
                newInputID = inputID
                try reject("首条暂不可用")
            } else if newInputID == inputID {
                newInputText = text.text
                try reply(request.id, SubmitInputResult(itemID: "new-input"))
            } else { try reject("没有复用首条去重标识") }
        case "conversation/list":
            guard let record = newConversation, newInputText != nil else { return false }
            try reply(request.id, ListConversationsResult(conversations: [.init(conversation: record,
                rootSession: Session(id: rootID, conversationID: newID, agentName: "studio"))]))
        case "conversation/open", "conversation/subscribe", "session/subscribe", "session/items/list", "session/turns/get":
            guard let record = newConversation, let text = newInputText else { return false }
            switch request.method {
            case "conversation/open": try reply(request.id, ConversationResult(conversation: record))
            case "conversation/subscribe": try reply(request.id, SubscribeConversationResult(title: "新建结果"))
            case "session/subscribe": try reply(request.id, SubscribeSessionResult(historySource: "native:\(rootID)", lastSavedOrdinal: 2, pendingInputs: SessionPendingInputs()))
            case "session/items/list": try reply(request.id, ListItemsResult(items: [logged(2, message(id: "new-answer", text: "已收到首条消息")),
                logged(1, message(id: "new-input", text: text, user: true))]))
            default: try reply(request.id, GetTurnsResult(turns: []))
            }
        default: return false
        }
        return true
    }

    // 长列表压测和 Web 对照共用这段 Markdown。
    private static let markdownSample = """
    # Release checks

    Verify the staging build before tagging. Use `swift test` to confirm the result.

    ## Checklist

    - Confirm the package resolves
      - Verify locked versions
    - Run the smoke test

    1. Record the result
    2. Share the report

    ```swift
    let status = "ready"
    print(status) // release gate
    ```

    > Ship only when every check passes.

    | Check | Status |
    | --- | --- |
    | Build | Passed |
    | Tests | Passed |

    ---

    [Read the release guide](https://example.com/release).
    """

    private static let markdownSampleWithLongPath = markdownSample.replacingOccurrences(
        of: "Use `swift test` to confirm the result.",
        with: "Use `swift test` to confirm the result. Read `Sources/RuntimeProtocol/generated/runtime_protocol.swift` before packaging."
    )

    private func replyToTimelineRequest(_ request: JSONRPCRequest) throws -> Bool {
        let markdown = "Markdown 样例", stress = "2000 条记录"
        if request.method == "conversation/list" {
            let rows = [markdown, stress].enumerated().map { index, title in
                let id = String(index)
                return ConversationListEntry(conversation: Conversation(id: id, executorSettings: ExecutorSettings(),
                    updatedAt: Int64(2 - index), title: title, rootSessionID: sessionID),
                    rootSession: Session(id: sessionID, conversationID: id, agentName: "default"))
            }
            try reply(request.id, ListConversationsResult(conversations: rows))
            return true
        }
        guard let params = try? JSONDecoder().decode(ConversationParams.self, from: JSONEncoder().encode(request.params)),
              ["0", "1"].contains(params.conversationID) else { return false }
        let id = params.conversationID
        let title = id == "0" ? markdown : stress
        let count = id == "0" ? 1 : 2_000
        switch request.method {
        case "conversation/open":
            try reply(request.id, ConversationResult(conversation: Conversation(id: id, executorSettings: ExecutorSettings(), title: title, rootSessionID: sessionID)))
        case "conversation/subscribe":
            try reply(request.id, SubscribeConversationResult(title: title))
        case "session/subscribe":
            try reply(request.id, SubscribeSessionResult(historySource: "native:\(sessionID)", lastSavedOrdinal: Ordinal(count), pendingInputs: SessionPendingInputs()))
        case "session/items/list":
            let items = (1...count).reversed().map { n -> LoggedItem in
                let turn = "timeline-\((n - 1) / 5)"
                let meta = Item.Metadata(id: "sample-\(n)", turnID: turn, modelCallID: "fixture-model")
                let item: Item
                switch count == 1 ? 0 : n % 5 {
                case 1: item = .toolCall(meta, ToolCall(callID: turn, name: "read_file", arguments: #"{"path":"release.md"}"#))
                case 2: item = .toolResult(meta, ToolResult(callID: turn, content: .string("Release notes ready")))
                case 3: item = .message(meta, Message(content: [.image(ImageContent(dataURL: ToolCardFixture.image, alt: "Release chart"))]))
                case 4: item = message(id: meta.id, text: "Release request \(n)", user: true, turn: turn)
                default: item = message(id: meta.id, text: count == 1 ? Self.markdownSampleWithLongPath : "# Release record \(n)\n\n" + Self.markdownSample, turn: turn)
                }
                return LoggedItem(ordinal: Ordinal(n), item: item)
            }
            try reply(request.id, ListItemsResult(items: items))
            if count == 2_000, ProcessInfo.processInfo.environment["OPENVAALA_STREAM_PROFILE"] == "1", replyTask == nil {
                replyTask = Task { try? await streamTimelineFixture(conversationID: id) }
            }
        case "session/turns/get": try reply(request.id, GetTurnsResult(turns: []))
        default: return false
        }
        return true
    }

    private func replyToComposerRequest(_ request: JSONRPCRequest) throws -> Bool {
        let raw = try JSONEncoder().encode(request.params)
        switch request.method {
        case "session/subscribe":
            let params = try JSONDecoder().decode(SessionParams.self, from: raw)
            try reply(request.id, SubscribeSessionResult(historySource: "native:\(params.sessionID)", lastSavedOrdinal: 0, pendingInputs: composerPendingInputs))
        case "session/items/list":
            try reply(request.id, ListItemsResult(items: []))
        case "attachment/uploadChunk":
            let upload = try JSONDecoder().decode(UploadAttachmentChunkParams.self, from: raw)
            guard upload.conversationID == conversationID, upload.executorID == "local", upload.fileName == "notes.txt",
                  upload.mimeType == "text/plain", upload.offset == 0, upload.final, upload.data == Data("notes".utf8) else {
                try send(JSONRPCMessage(id: request.id, error: JSONRPCError(code: -32602, message: "附件参数不符")))
                return true
            }
            composerUploadAttempts += 1
            if composerUploadAttempts == 1 {
                try send(JSONRPCMessage(id: request.id, error: JSONRPCError(code: -32000, message: "文件上传暂不可用，请重试")))
            } else {
                try reply(request.id, UploadAttachmentChunkResult(receivedSize: 5,
                    attachment: FileRef(name: upload.fileName, mime: upload.mimeType, size: 5, path: "/uploaded/notes.txt")))
            }
        case "conversation/submitInput":
            let params = try JSONDecoder().decode(SubmitInputParams.self, from: raw)
            let content = params.content ?? []
            let preview = content.compactMap { part -> String? in
                if case .text(let text?) = part { return text.text }
                return nil
            }.joined(separator: "\n")
            let imageCount = content.filter { if case .image = $0 { true } else { false } }.count
            if preview == "review attachments" {
                guard imageCount == 1, content.contains(where: { if case .file(let file?) = $0 { file.path == "/uploaded/notes.txt" } else { false } }) else {
                    try send(JSONRPCMessage(id: request.id, error: JSONRPCError(code: -32602, message: "附件未随正文提交")))
                    return true
                }
            }
            guard let inputID = params.inputID, !inputID.isEmpty else {
                try send(JSONRPCMessage(id: request.id, error: JSONRPCError(code: -32602, message: "缺少输入编号")))
                return true
            }
            if host.hasPrefix("composer-retry-"), let lostComposerInputID, preview == "retry this draft" {
                guard inputID == lostComposerInputID, let entry = composerQueue.first else {
                    try send(JSONRPCMessage(id: request.id, error: JSONRPCError(code: -32602, message: "重试时换了输入编号")))
                    return true
                }
                try reply(request.id, SubmitInputResult(itemID: entry.0.itemID))
                return true
            }
            let entry = PendingInput(itemID: UUID().uuidString, preview: preview, imageCount: imageCount, isSteer: params.mode == .steer)
            composerQueue.append((entry, content))
            if host.hasPrefix("composer-retry-"), lostComposerInputID == nil {
                lostComposerInputID = inputID
                throw URLError(.networkConnectionLost)
            }
            if host == "composer-hold.example.com" {
                composerReceipt = request.id
                try notifyComposerQueue()
                return true
            }
            try reply(request.id, SubmitInputResult(itemID: entry.itemID))
            try notifyComposerQueue()
        case "conversation/withdrawInput":
            let params = try JSONDecoder().decode(WithdrawInputParams.self, from: raw)
            guard let index = composerQueue.firstIndex(where: { $0.0.itemID == params.itemID }) else { return false }
            let (_, content) = composerQueue.remove(at: index)
            try reply(request.id, WithdrawInputResult(content: params.returnContent ? content : nil))
            try notifyComposerQueue()
        case "conversation/steerInput":
            let params = try JSONDecoder().decode(SteerInputParams.self, from: raw)
            guard params.conversationID == conversationID, params.turnID == turnID,
                  let index = composerQueue.firstIndex(where: { $0.0.itemID == params.itemID }) else { return false }
            var entry = composerQueue.remove(at: index)
            entry.0.isSteer = true
            composerQueue.insert(entry, at: 0)
            try reply(request.id, EmptyResult())
            try notifyComposerQueue()
        case "conversation/interruptTurnWithInput":
            let params = try JSONDecoder().decode(InterruptTurnWithInputParams.self, from: raw)
            guard params.conversationID == conversationID, params.turnID == turnID,
                  let index = composerQueue.firstIndex(where: { $0.0.itemID == params.itemID }) else { return false }
            composerQueue.remove(at: index)
            try reply(request.id, EmptyResult())
            try notifyComposerQueue()
        default: return false
        }
        return true
    }

    private var composerPendingInputs: SessionPendingInputs {
        SessionPendingInputs(steerTurnID: turnID, inputs: composerQueue.map(\.0))
    }

    private func notifyComposerQueue() throws {
        try notify(.sessionPendingInputsUpdated(.init(conversationID: conversationID, sessionID: sessionID,
                                                      subscription: .session, pendingInputs: composerPendingInputs)))
    }

    private func replyToToolsRequest(_ request: JSONRPCRequest) throws -> Bool {
        let raw = try JSONEncoder().encode(request.params)
        let groups = ToolCardFixture.groups
        if request.method == "conversation/list" {
            let rows = groups.enumerated().map { index, group in
                let id = String(index)
                return ConversationListEntry(conversation: Conversation(id: id, executorSettings: ExecutorSettings(),
                    updatedAt: Int64(5 - index), title: group, rootSessionID: sessionID),
                    rootSession: Session(id: sessionID, conversationID: id, agentName: "default"))
            }
            try reply(request.id, ListConversationsResult(conversations: rows))
            return true
        }
        guard let params = try? JSONDecoder().decode(ConversationParams.self, from: raw),
              let index = Int(params.conversationID), groups.indices.contains(index) else { return false }
        let id = params.conversationID
        let title = groups[index]
        let items = ToolCardFixture.items(in: title)
        let turn = "tools-turn"
        switch request.method {
        case "conversation/open":
            try reply(request.id, ConversationResult(conversation: Conversation(id: id, executorSettings: ExecutorSettings(),
                title: title, rootSessionID: sessionID)))
        case "conversation/subscribe":
            let session = Session(id: sessionID, conversationID: id, agentName: "default")
            let info = SessionRuntimeInfo(session: session, state: index == 0 ? .running : .idle,
                activeTurnID: index == 0 ? turn : nil, lastTurnID: index == 0 ? nil : turn, lastTurnStatus: index == 0 ? nil : .completed,
                context: ContextUsage(window: 0, tokens: 0, source: .unknown),
                usage: TokenUsage(input: 0, output: 0, cacheRead: 0, cacheWrite: 0, reasoning: 0))
            try reply(request.id, SubscribeConversationResult(title: title, sessions: [info]))
        case "session/subscribe":
            try reply(request.id, SubscribeSessionResult(historySource: "native:\(sessionID)", lastSavedOrdinal: Ordinal(items.count), pendingInputs: SessionPendingInputs()))
        case "session/items/list":
            try reply(request.id, ListItemsResult(items: Array(items.reversed())))
        case "session/turns/get":
            try reply(request.id, GetTurnsResult(turns: [Turn(id: turn, conversationID: id, sessionID: sessionID,
                status: index == 0 ? .running : .completed)]))
        default: return false
        }
        return true
    }

    private func streamTimelineFixture(conversationID: ConversationID) async throws {
        try await Task.sleep(for: .seconds(3))
        let turn = "timeline-live"
        try notify(.itemStarted(.init(conversationID: conversationID, sessionID: sessionID,
            subscription: .session, turnID: turn, itemIndex: 2001, item: message(id: turn, text: "", turn: turn))))
        for _ in 0..<40 {
            try await Task.sleep(for: .milliseconds(85))
            try notify(.itemDelta(.init(conversationID: conversationID, sessionID: sessionID,
                subscription: .session, turnID: turn, itemIndex: 2001, delta: .init(text: "Streaming "))))
        }
        try notify(.itemsSaved(.init(conversationID: conversationID, sessionID: sessionID, subscription: .session,
            turnID: turn, items: [logged(2001, message(id: turn, text: "Stream benchmark complete", turn: turn))])))
    }

    private func streamReply() async throws {
        try await Task.sleep(for: .seconds(5))
        let prefix = "### 验证脚本\n\n```swift\nlet result = \"通过\"\n"
        let suffix = "print(result)\n// \(String(repeating: "0123456789", count: 12))\n```\n\n流式回复完整。"
        let started = message(id: "live", text: "")
        try notify(.itemStarted(ItemEventParams(conversationID: conversationID, sessionID: sessionID,
            subscription: .session, turnID: turnID, itemIndex: 60, item: started)))
        try notify(.itemDelta(ItemEventParams(conversationID: conversationID, sessionID: sessionID,
            subscription: .session, turnID: turnID, itemIndex: 60, delta: AgentItemDelta(text: prefix))))
        try await Task.sleep(for: .seconds(12))
        try notify(.itemDelta(ItemEventParams(conversationID: conversationID, sessionID: sessionID,
            subscription: .session, turnID: turnID, itemIndex: 60, delta: AgentItemDelta(text: suffix))))
        let complete = message(id: "live", text: prefix + suffix)
        didFinishReply = true
        try notify(.itemsSaved(ItemsSavedParams(conversationID: conversationID, sessionID: sessionID,
            subscription: .session, turnID: turnID, items: [logged(60, complete)])))
        try notify(.turnFinished(TurnFinishedParams(conversationID: conversationID, sessionID: sessionID,
            subscription: .session, turnID: turnID, status: .completed, finalModelCallID: "fixture-model")))
    }

    private func notify(_ notification: ServerNotification) throws {
        let frame = try JSONDecoder().decode(JSONRPCMessage.self, from: JSONEncoder().encode(notification))
        try send(frame)
    }

    private func message(id: String, text: String, user: Bool = false, turn: TurnID? = nil) -> Item {
        .message(.init(id: id, turnID: turn ?? turnID, modelCallID: user ? nil : "fixture-model"), Message(
            from: Address(kind: user ? .user : .agent, id: user ? "user" : sessionID), content: [.text(TextContent(text: text))]))
    }

    private func logged(_ ordinal: Int, _ item: Item) -> LoggedItem {
        LoggedItem(ordinal: Ordinal(ordinal), item: item)
    }

    private func replyToProviderSettings(_ request: JSONRPCRequest) throws -> Bool {
        let params = try JSONEncoder().encode(request.params)
        let decoder = JSONDecoder()
        switch request.method {
        case "provider/list":
            if host == "settings-denied.example.com" {
                try send(JSONRPCMessage(id: request.id, error: JSONRPCError(code: -32000, message: "permission denied")))
            } else {
                try reply(request.id, ListProvidersResult(providers: Array(settingsProviders.values), defaultModel: settingsDefaultModel, defaults: .init(contextWindow: 8192, maxOutputTokens: 2048, thinking: false, defaultReasoningEffort: "", capabilities: .init())))
            }
        case "catalog/providers/list":
            try reply(request.id, ListCatalogProvidersResult(providers: [.init(id: "demo", name: "目录示例", protocol: "openai_chat", baseURL: "https://catalog.example.invalid", modelCount: 1)]))
        case "catalog/models/list", "provider/fetchModels":
            if request.method == "provider/fetchModels" {
                let config = try decoder.decode(ProviderParams.self, from: params).provider
                guard !config.apiKey.isEmpty else {
                    try send(JSONRPCMessage(id: request.id, error: JSONRPCError(code: -32000, message: "fetch refused")))
                    return true
                }
            }
            try reply(request.id, ProviderModelsResult(models: ["catalog-model": nil]))
        case "provider/set":
            let update = try decoder.decode(SetProviderParams.self, from: params)
            settingsProviders[update.provider.id] = update.provider
            if let defaultModel = update.defaultModel { settingsDefaultModel = defaultModel }
            if host == "settings-unconfirmed.example.com" { reader?.resume(throwing: URLError(.networkConnectionLost)); reader = nil }
            else { try reply(request.id, SetDefinitionsResult()) }
        case "provider/delete":
            let id = try decoder.decode(ProviderIDParams.self, from: params).providerID
            settingsProviders[id] = nil
            if settingsDefaultModel.hasPrefix(id + "/") { settingsDefaultModel = "" }
            try reply(request.id, SetDefinitionsResult())
        case "config/setDefaultModel":
            settingsDefaultModel = try decoder.decode(SetDefaultModelParams.self, from: params).model
            try reply(request.id, SetDefinitionsResult())
        default: return false
        }
        settingsCalls.append(request.method)
        return true
    }

    private func replyToAgentSettings(_ request: JSONRPCRequest) throws -> Bool {
        let params = try JSONEncoder().encode(request.params)
        let decoder = JSONDecoder()
        switch request.method {
        case "agent/list":
            try reply(request.id, ListAgentsResult(agents: settingsAgents.values.map { .init(name: $0.name, type: $0.type ?? .native, description: $0.description) }))
        case "agent/get":
            let name = try decoder.decode(AgentNameParams.self, from: params).name
            if let agent = settingsAgents[name] { try reply(request.id, agent) }
            else { try send(JSONRPCMessage(id: request.id, error: JSONRPCError(code: -32000, message: "not found"))) }
        case "agent/set":
            let definition = try decoder.decode(SetAgentParams.self, from: params).definition
            settingsAgents[definition.name] = definition
            try reply(request.id, SetDefinitionsResult(pendingConversationIDs: ["pending-fixture"]))
        case "agent/delete":
            let name = try decoder.decode(AgentNameParams.self, from: params).name
            if name != "default" { settingsAgents[name] = nil; try reply(request.id, SetDefinitionsResult()) }
            else { try send(JSONRPCMessage(id: request.id, error: JSONRPCError(code: -32000, message: "default cannot be deleted"))) }
        case "catalog/agents/list":
            try reply(request.id, ListAgentPresetsResult(presets: [.init(name: "sample", displayName: "示例 Agent", description: "测试用预设",
                command: "fixture-agent", args: ["one item", ""], env: ["SAMPLE": "stub-environment"],
                ephemeralParamOverwrite: ["session/new": ["nested": .object(["flag": .bool(true)])]], icon: "")]))
        default: return false
        }
        settingsCalls.append(request.method)
        return true
    }

    private func replyToExecutorSettings(_ request: JSONRPCRequest) throws -> Bool {
        let params = try JSONEncoder().encode(request.params)
        let decoder = JSONDecoder()
        switch request.method {
        case "executor/list":
            let details = settingsExecutors.values.map { ExecutorDetails(id: $0.id, kind: $0.kind, description: $0.description, workspaceDirectory: $0.workspaceDirectory, pathStyle: .posix) }
            try reply(request.id, ListExecutorsResult(defaultExecutorID: "local", executors: [.init(id: "local", kind: .local, pathStyle: .posix)] + details))
        case "executor/config/list":
            try reply(request.id, ListExecutorConfigsResult(executors: Array(settingsExecutors.values)))
        case "executor/sshConfigHosts":
            try reply(request.id, ListSSHConfigHostsResult(hosts: [.init(alias: "test-host", address: "fixture@loopback.invalid:22", identityFile: "/tmp/test-identity")]))
        case "executor/test":
            let config = try decoder.decode(TestSSHExecutorParams.self, from: params)
            if config.workspaceDirectory == "/link" { try reply(request.id, TestSSHExecutorResult(resolvedDirectory: "/resolved")) }
            else { try send(JSONRPCMessage(id: request.id, error: JSONRPCError(code: -32000, message: "invalid remote directory"))) }
        case "executor/set":
            let config = try decoder.decode(SetExecutorParams.self, from: params).executor
            settingsExecutors[config.id] = config
            try reply(request.id, SetDefinitionsResult())
        case "executor/delete":
            let id = try decoder.decode(DeleteExecutorParams.self, from: params).executorID
            settingsExecutors[id] = nil
            try reply(request.id, SetDefinitionsResult())
        default: return false
        }
        settingsCalls.append(request.method)
        return true
    }

    private func replyToExtensionSettings(_ request: JSONRPCRequest) throws -> Bool {
        switch request.method {
        case "hook/list":
            try reply(request.id, ListHooksResult(hooks: [nil, .init(key: "settings", event: .init(rawValue: "Stop"), handler: "fixture-only", timeoutSeconds: 5, sourcePath: "/fixture/settings.yaml", displayOrder: 0, currentHash: "fixture")]))
        case "skill/list":
            try reply(request.id, [SkillInfo(name: "settings", description: "设置示例", path: "/fixture/settings/SKILL.md", executor: "local")])
        case "skill/get":
            try reply(request.id, GetSkillResult(content: "# Settings fixture"))
        case "mcpServer/list":
            try reply(request.id, ListMCPServersResult(servers: [.init(executorID: "local", serverID: "fixture-mcp", state: .connected, required: false,
                tools: [.init(name: "fixture_lookup", originalName: "lookup", inputSchema: .object([:]))])]))
        case "config/reload":
            if host == "settings-denied.example.com" {
                try send(JSONRPCMessage(id: request.id, error: JSONRPCError(code: -32000, message: "permission denied")))
            } else {
                try reply(request.id, SetDefinitionsResult(pendingConversationIDs: host == "settings-pending.example.com" ? ["sample"] : nil))
            }
        default: return false
        }
        settingsCalls.append(request.method)
        return true
    }

    private func reply<T: Encodable>(_ id: JSONValue, _ result: T) throws {
        let data = try JSONEncoder().encode(result)
        let value = try JSONDecoder().decode(JSONValue.self, from: data)
        try send(JSONRPCMessage(id: id, result: value))
    }

    private func send(_ response: JSONRPCMessage) throws {
        let json = try JSONEncoder().encode(response)
        if let reader {
            self.reader = nil
            reader.resume(returning: json)
        } else {
            frames.append(json)
        }
    }
}
#endif
