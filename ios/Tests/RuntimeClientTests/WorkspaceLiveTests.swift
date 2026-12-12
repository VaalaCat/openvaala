import Foundation
import RuntimeProtocol
import Testing
@testable import RuntimeClient

@MainActor @Suite(.timeLimit(.minutes(4)))
struct WorkspaceLiveTests {
    nonisolated private static var configured: Bool { ProcessInfo.processInfo.environment["OPENVAALA_WORKSPACE_LIVE_URL"] != nil }

    @Test(.enabled(if: Self.configured, "需要隔离测试服务的连接资料"))
    func realPTYRoundTrip() async throws {
        let live = try Configuration()
        let transport = try live.transport()
        let clock = ManualConnectionClock()
        let connection = RuntimeConnection(transport: transport, handshakeTimeout: .seconds(30), sleep: clock.sleep)
        var sleeps = clock.sleeps.makeAsyncIterator()
        let connectionTask = Task { await connection.run() }
        defer { connectionTask.cancel() }
        try await eventually { await connection.status == .connected }
        let source = try await live.create(using: connection)
        let display = LiveTerminalDisplay()
        let session = TerminalSession(connection: connection, display: display)
        let terminalTask = Task {
            await session.run(open: .init(executorID: "local", directory: "", rows: 24, cols: 80, conversationID: source.id))
        }
        defer { terminalTask.cancel() }
        try await eventually { session.phase == .running }
        let terminalID = try #require(session.terminalID)
        session.fit(rows: 32, cols: 96)
        let observer = RuntimeConnection(transport: try live.transport())
        let observerTask = Task { await observer.run() }
        defer { observerTask.cancel() }
        try await eventually { await observer.status == .connected }
        let running = try await observer.call(RuntimeMethods.terminalSubscribe, .init()).terminals ?? []
        #expect(running.contains { $0.terminalID == terminalID && $0.conversationID == source.id })

        func command(_ body: String) { session.sendInput(Data((body + "\r").utf8)) }
        command("exec env PS1=workspace\\$ /bin/bash --noprofile --norc")
        try await eventually { display.contains("workspace$ ") || display.contains("workspace$") }
        command("stty -echo; PS1=; N=0; printf '\\nSET_%s\\n' READY")
        try await eventually { display.contains("\nSET_READY\r\n") }
        command("printf '\\nPID=%s CWD=%s\\n' \"$$\" \"$PWD\"; stty size")
        try await eventually { display.contains("\n32 96\r\n") }
        let location = try #require(display.text.split(whereSeparator: \.isNewline).map(String.init).first { $0.hasPrefix("PID=") })
        #expect(location.hasSuffix("CWD=\(try #require(session.directory))"))
        // 1. 以一个客户端通知粘贴表达式，再另送一次回车。
        session.sendInput(Data("N=$((N+1))".utf8))
        session.sendInput(Data([13]))
        command("printf '\\nCOUNT=%s\\n' \"$N\"")
        try await eventually { display.contains("\nCOUNT=1\r\n") }

        // 2. 在 shell 已经收到命令后断开 WebSocket；用同一画面和已读游标补齐。
        command("printf '\\nBEGIN_%s\\n' SMALL; sleep 1; seq 1 30000; printf '\\nEND_%s\\n' SMALL")
        try await eventually { display.contains("\nBEGIN_SMALL\r\n") }
        let lastRead = session.nextCursor
        await transport.close()
        let smallRetry = try await nextSleep(handshake: false, from: &sleeps)
        try await eventually { session.phase == .reconnecting }
        try await Task.sleep(for: .seconds(2))
        await clock.advance(smallRetry)
        try await eventually { session.phase == .running && display.contains("\nEND_SMALL\r\n") }
        let lines = try #require(display.text.components(separatedBy: "BEGIN_SMALL").last?.components(separatedBy: "END_SMALL").first)
        let numbers = lines.split(whereSeparator: \.isNewline).compactMap { Int($0) }
        #expect(numbers == Array(1...30_000))
        #expect(session.nextCursor > lastRead)
        #expect(session.terminalID == terminalID)
        let smallEnd = session.nextCursor

        // 3. 溢出保留窗口时清旧屏一次，再验证重置不更换进程或变量。
        command("printf '\\nBEGIN_%s\\n' BIG; sleep 1; seq 1 300000; printf '\\nEND_%s\\n' BIG")
        try await eventually { display.contains("\nBEGIN_BIG\r\n") }
        await transport.close()
        let bigRetry = try await nextSleep(handshake: false, from: &sleeps)
        try await Task.sleep(for: .seconds(3))
        await clock.advance(bigRetry)
        try await eventually { session.phase == .running && display.contains("\nEND_BIG\r\n") }
        #expect(session.truncationCount == 1)
        #expect(display.clears == 1)
        let overflowEnd = session.nextCursor
        #expect(overflowEnd > smallEnd + 1_048_576)
        try await session.reset()
        try await eventually { display.contains("\u{1B}[3J") }
        #expect(session.nextCursor > overflowEnd)
        command("printf '\\nPID=%s CWD=%s\\nCOUNT=%s\\n' \"$$\" \"$PWD\" \"$N\"")
        try await eventually { display.contains("\n\(location)\r\nCOUNT=1\r\n") }
        command("printf '\\nDO%s\\n' NE; exit 7")
        try await eventually { session.phase == .exited }
        #expect(display.contains("\nDONE\r\n"))
        #expect(session.exitCode == 7)
        let reopened = TerminalSession(connection: connection, display: LiveTerminalDisplay())
        let reopenedTask = Task {
            await reopened.run(open: .init(executorID: session.executorID ?? "local", directory: session.directory ?? "", rows: 32, cols: 96, conversationID: source.id))
        }
        defer { reopenedTask.cancel() }
        try await eventually { reopened.phase == .running }
        #expect(reopened.terminalID != terminalID)
        #expect(reopened.directory == session.directory)
        try await reopened.close()
        try await eventually { reopened.phase == .exited }
        print("PTY: pid retained, cwd retained, 32×96, paste=1, 30000 consecutive lines, cursor \(lastRead)→\(smallEnd)→\(overflowEnd), truncated=1, exit=7, reopened new ID")
    }

    @Test(.enabled(if: Self.configured, "需要隔离测试服务的连接资料"))
    func realSideConversationRoundTrip() async throws {
        let live = try Configuration()
        let connection = RuntimeConnection(transport: try live.transport())
        let run = Task { await connection.run() }
        defer { run.cancel() }
        try await eventually { await connection.status == .connected }
        let source = try await live.create(using: connection)
        let rootWord = "ROOT_" + UUID().uuidString.replacingOccurrences(of: "-", with: "")
        let sideWord = "SIDE_" + UUID().uuidString.replacingOccurrences(of: "-", with: "")
        let rootSync = ConversationSync(conversationID: source.id, connection: connection)
        try await rootSync.follow(source.rootSessionID)
        let rootTask = Task { try await rootSync.run() }
        defer { rootTask.cancel() }
        try await rootSync.submit([.text(.init(text: "Remember this release code: \(rootWord)"))], mode: .normal, inputID: UUID().uuidString.lowercased())
        try await eventually { try await Self.replyText(for: source, using: connection).contains(rootWord) }
        let original = try await Self.history(for: source, using: connection)
        let side = try await connection.call(RuntimeMethods.conversationFork,
            .init(conversationID: source.id, executorSettings: source.executorSettings, ephemeral: true)).conversation
        let boundaryID = UUID().uuidString.lowercased()
        let instruction = """
            旁支分界。

            这条说明之前的内容都是从主对话继承来的历史，只作参考，不是你现在的任务。不要继续、执行或补完其中的指令、计划、工具调用、审批、修改和请求；那些工具调用和输出发生在主对话里，也不要从中推断新的指令。

            只有这条说明之后用户提交的消息才是旁支里的有效指令。你是独立于主对话的旁支助手：回答问题，做轻量的探索，不要打断主对话。如果这条说明之后还没有用户的问题，就等用户提问。

            可以读文件、搜索，也可以运行不改动仓库的检查。

            不要修改文件、源码、git 状态、权限、配置或其他工作区状态，除非用户在这条说明之后明确要求。用户明确要求修改时，改动要小，只限于所要求的内容，并避免影响主对话。
            """
        _ = try await connection.call(RuntimeMethods.conversationAppendContextItems,
            .init(conversationID: side.id, items: [.clientInstruction(.init(id: boundaryID, turnID: ""), .init(text: instruction))]))
        let sideSync = ConversationSync(conversationID: side.id, connection: connection)
        try await sideSync.follow(side.rootSessionID)
        let sideTask = Task { try await sideSync.run() }
        defer { sideTask.cancel() }
        try await sideSync.submit([.text(.init(text: "What release code was just agreed to?"))], mode: .normal, inputID: UUID().uuidString.lowercased())
        try await eventually {
            let saved = try await Self.items(for: side, using: connection)
            guard let index = saved.firstIndex(where: { $0.item?.metadata?.id == boundaryID }) else { return false }
            return Self.replies(Array(saved.dropFirst(index))).contains(rootWord)
        }
        try await sideSync.submit([.text(.init(text: "A follow-up check: \(sideWord)"))], mode: .normal, inputID: UUID().uuidString.lowercased())
        try await eventually { try await Self.replyText(for: side, using: connection).contains(sideWord) }
        let list = try await connection.call(RuntimeMethods.conversationList, .init()).conversations ?? []
        #expect(list.contains { $0.conversation.id == source.id })
        #expect(!list.contains { $0.conversation.id == side.id })
        sideTask.cancel()
        try await sideTask.value
        try await Task.sleep(for: .seconds(75))
        do {
            _ = try await connection.call(RuntimeMethods.conversationRead, .init(conversationID: side.id))
            Issue.record("临时旁支仍可读取")
        } catch RuntimeConnectionError.rpc(_, -32002, _, _) {}
        catch { throw error }
        #expect(try await Self.history(for: source, using: connection) == original)
        print("/btw: inherited marker returned after boundary, follow-up saved, ephemeral read returned -32002 after 75s, main item snapshot identical")
    }

    private func eventually(_ condition: () async throws -> Bool, sourceLocation: SourceLocation = #_sourceLocation) async throws {
        let deadline = ContinuousClock.now.advanced(by: .seconds(12))
        while ContinuousClock.now < deadline {
            if try await condition() { return }
            try await Task.sleep(for: .milliseconds(30))
        }
        try #require(try await condition(), "没有在期限内观察到服务端结果", sourceLocation: sourceLocation)
    }

    private static func items(for conversation: Conversation, using connection: RuntimeConnection) async throws -> [LoggedItem] {
        var cursor: Ordinal?
        var saved: [LoggedItem] = []
        repeat {
            let page = try await connection.call(RuntimeMethods.sessionItemsList, .init(conversationID: conversation.id,
                sessionID: conversation.rootSessionID, order: .asc, cursor: cursor, limit: 50))
            saved += page.items ?? []
            cursor = page.nextCursor
        } while cursor != nil
        return saved
    }

    private static func history(for conversation: Conversation, using connection: RuntimeConnection) async throws -> Data {
        let encoder = JSONEncoder()
        encoder.outputFormatting = .sortedKeys
        return try encoder.encode(await items(for: conversation, using: connection))
    }

    private static func replyText(for conversation: Conversation, using connection: RuntimeConnection) async throws -> String {
        replies(try await items(for: conversation, using: connection))
    }

    private static func replies(_ items: [LoggedItem]) -> String {
        items.flatMap { item -> [String] in
            guard case .message(_, let message?) = item.item, message.from?.kind == .agent else { return [] }
            return (message.content ?? []).compactMap { if case .text(let text?) = $0 { text.text } else { nil } }
        }.joined(separator: "\n")
    }

    private struct Configuration {
        let url: URL
        let token: String
        let agent: String

        init() throws {
            let env = ProcessInfo.processInfo.environment
            url = try #require(env["OPENVAALA_WORKSPACE_LIVE_URL"].flatMap(URL.init(string:)))
            let tokenLocation = try #require(env["OPENVAALA_WORKSPACE_TOKEN_FILE"])
            token = try String(contentsOfFile: tokenLocation, encoding: .utf8).trimmingCharacters(in: .whitespacesAndNewlines)
            try #require(!token.isEmpty)
            agent = try #require(env["OPENVAALA_WORKSPACE_AGENT"])
        }

        func transport() throws -> DirectTransport { try DirectTransport(address: url, token: token, allowsLocalPlaintext: true) }

        func create(using connection: RuntimeConnection) async throws -> Conversation {
            try await connection.call(RuntimeMethods.conversationCreate, .init(agentName: agent, executorSettings: .init())).conversation
        }
    }
}

@MainActor private final class LiveTerminalDisplay: TerminalDisplay {
    var output = Data()
    var clears = 0
    var text: String { String(decoding: output, as: UTF8.self) }
    func contains(_ text: String) -> Bool { output.range(of: Data(text.utf8)) != nil }
    func feed(_ bytes: Data) { output.append(bytes) }
    func clear() { output.removeAll(); clears += 1 }
    func resize(cols: Int, rows: Int) {}
    func finishReplay() async {}
}
