import Foundation
import RuntimeProtocol
import Testing
@testable import RuntimeClient

struct RuntimeConnectionTests {
    @Test(arguments: [true, false])
    func interleavedReplies(newestFirst: Bool) async throws {
        let harness = ConnectionHarness()
        var sent = harness.transport.sent.makeAsyncIterator()
        var status = await harness.connection.events(for: .server).makeAsyncIterator()
        let run = Task { await harness.connection.run() }
        defer { run.cancel() }

        let initialize = try #require(await sent.next())
        #expect(initialize["method"] == .string("initialize"))
        #expect(initialize.params?["protocol_version"] == .string("6"))
        await #expect(throws: RuntimeConnectionError.notConnected) {
            try await harness.connection.call(RuntimeMethods.conversationList, ListConversationsParams())
        }
        try await harness.reply(to: initialize, with: harness.identity)
        try await waitForStatus(.connected, from: &status)
        #expect(await harness.connection.serverID == "runtime-1")

        async let first = harness.connection.call(RuntimeMethods.conversationList, ListConversationsParams())
        async let second = harness.connection.call(RuntimeMethods.agentList, EmptyParams())
        let requests = [try #require(await sent.next()), try #require(await sent.next())]
        #expect(requests[0]["id"] != requests[1]["id"])
        for request in newestFirst ? Array(requests.reversed()) : requests {
            if request["method"] == .string("conversation/list") {
                try await harness.reply(to: request, with: ListConversationsResult(conversations: []))
            } else {
                try await harness.reply(to: request, with: ListAgentsResult(agents: []))
            }
        }
        #expect(try await first.conversations?.isEmpty == true)
        #expect(try await second.agents?.isEmpty == true)

        try await harness.connection.notify(.terminalResize(TerminalResizeParams(terminalID: "terminal", rows: 40, cols: 80)))
        let notification = try #require(await sent.next())
        #expect(notification["id"] == nil)
        #expect(notification["method"] == .string("terminal/resize"))
        run.cancel()
        await run.value
        #expect(await harness.connection.status == .disconnected)
    }

    @Test func eachMatchingListenerReceivesAllNotificationsInOrder() async throws {
        let harness = ConnectionHarness()
        var sent = harness.transport.sent.makeAsyncIterator()
        var server = await harness.connection.events(for: .server).makeAsyncIterator()
        var conversationA = await harness.connection.events(for: .conversation("a")).makeAsyncIterator()
        var secondConversationA = await harness.connection.events(for: .conversation("a")).makeAsyncIterator()
        var conversationB = await harness.connection.events(for: .conversation("b")).makeAsyncIterator()
        let run = Task { await harness.connection.run() }
        defer { run.cancel() }
        try await harness.reply(to: try #require(await sent.next()), with: harness.identity)
        try await waitForStatus(.connected, from: &server)

        for (id, title) in [("a", "1"), ("b", "b"), ("a", "2"), ("a", "3")] {
            try await harness.transport.receive(
                ServerNotification.conversationTitleUpdated(
                    ConversationTitleUpdatedParams(conversationID: id, sessionID: "", subscription: .conversation, title: title)
                )
            )
        }
        try await harness.transport.receive(ServerNotification.unknown(method: "future/global", params: .array([])))
        // 以随后到达的响应确认读循环已交付前面的所有通知。
        async let call = harness.connection.call(RuntimeMethods.conversationList, ListConversationsParams())
        try await harness.reply(to: try #require(await sent.next()), with: ListConversationsResult(conversations: []))
        _ = try await call
        run.cancel()
        await run.value

        #expect(await notificationTitles(from: &conversationA) == ["1", "2", "3"])
        #expect(await notificationTitles(from: &secondConversationA) == ["1", "2", "3"])
        #expect(await notificationTitles(from: &conversationB) == ["b"])
        var globalMethods: [String] = []
        while let event = await server.next() {
            if case .notification(.unknown(let method, _)) = event { globalMethods.append(method) }
            else if case .notification = event { Issue.record("服务器监听者收到了对话通知") }
        }
        #expect(globalMethods == ["future/global"])
    }

    @Test(arguments: [false, true])
    func disconnectEndsInFlightWriteWithoutReplay(cancelRun: Bool) async throws {
        let harness = ConnectionHarness()
        var sent = harness.transport.sent.makeAsyncIterator()
        var status = await harness.connection.events(for: .server).makeAsyncIterator()
        var sleeps = harness.clock.sleeps.makeAsyncIterator()
        let run = Task { await harness.connection.run() }
        defer { run.cancel() }
        try await harness.reply(to: try #require(await sent.next()), with: harness.identity)
        try await waitForStatus(.connected, from: &status)

        let write = Task { () -> Result<SetDefinitionsResult, any Error> in
            do {
                return .success(try await harness.connection.call(RuntimeMethods.configSetDefaultModel, SetDefaultModelParams(model: "test/model")))
            } catch { return .failure(error) }
        }
        let request = try #require(await sent.next())
        #expect(request["method"] == .string("config/setDefaultModel"))
        if cancelRun { run.cancel() } else { await harness.transport.drop() }
        await #expect(throws: RuntimeConnectionError.unconfirmed(method: "config/setDefaultModel")) {
            try await write.value.get()
        }
        if !cancelRun {
            let retry = try await nextSleep(handshake: false, from: &sleeps)
            #expect(retry.delay == .seconds(1))
            await harness.clock.advance(retry)
            let nextInitialize = try #require(await sent.next())
            #expect(nextInitialize["method"] == .string("initialize"))
            #expect(nextInitialize["id"] != request["id"])
            // 旧连接的回复不能配给新请求。
            try await harness.reply(to: request, with: EmptyResult())
            try await harness.reply(to: nextInitialize, with: harness.identity)
            try await waitForStatus(.reconnecting, from: &status)
            try await waitForStatus(.connected, from: &status)
            async let list = harness.connection.call(RuntimeMethods.conversationList, ListConversationsParams())
            let nextRequest = try #require(await sent.next())
            #expect(nextRequest["method"] == .string("conversation/list"))
            try await harness.reply(to: nextRequest, with: ListConversationsResult(conversations: []))
            _ = try await list
            run.cancel()
        }
        await run.value
        #expect(await harness.transport.isClosed)
        #expect(await harness.connection.status == .disconnected)
    }

    @Test func retryBackoffSaturatesAndResetsAfterHandshake() async throws {
        let harness = ConnectionHarness()
        var sent = harness.transport.sent.makeAsyncIterator()
        var status = await harness.connection.events(for: .server).makeAsyncIterator()
        var sleeps = harness.clock.sleeps.makeAsyncIterator()
        let run = Task { await harness.connection.run() }
        defer { run.cancel() }
        for seconds in [1, 2, 4, 8, 10, 10] {
            _ = try #require(await sent.next())
            await harness.transport.drop()
            let retry = try await nextSleep(handshake: false, from: &sleeps)
            #expect(retry.delay == .seconds(seconds))
            await harness.clock.advance(retry)
        }
        try await harness.reply(to: try #require(await sent.next()), with: harness.identity)
        try await waitForStatus(.connected, from: &status)
        await harness.transport.drop()
        let retry = try await nextSleep(handshake: false, from: &sleeps)
        #expect(retry.delay == .seconds(1))
        run.cancel()
        await run.value
        #expect(await harness.transport.opens == 7)
        #expect(await harness.clock.isIdle)
    }

    @Test func handshakeDeadlineClosesUnresponsiveTransport() async throws {
        let harness = ConnectionHarness()
        var sent = harness.transport.sent.makeAsyncIterator()
        var sleeps = harness.clock.sleeps.makeAsyncIterator()
        let run = Task { await harness.connection.run() }
        defer { run.cancel() }
        _ = try #require(await sent.next())
        let handshake = try await nextSleep(handshake: true, from: &sleeps)
        await harness.clock.advance(handshake)
        let retry = try await nextSleep(handshake: false, from: &sleeps)
        #expect(retry.delay == .seconds(1))
        #expect(await harness.transport.isClosed)
        run.cancel()
        await run.value
        #expect(await harness.clock.isIdle)
    }

    enum BlockedHandshake: CaseIterable, Sendable { case unauthorized, version, invalidRequest }

    @Test(arguments: BlockedHandshake.allCases)
    func authorizationAndVersionErrorsStopRetrying(_ failure: BlockedHandshake) async throws {
        let harness = ConnectionHarness(unauthorized: failure == .unauthorized)
        var sent = harness.transport.sent.makeAsyncIterator()
        let run = Task { await harness.connection.run() }
        defer { run.cancel() }
        switch failure {
        case .unauthorized:
            break
        case .version:
            var result = harness.identity
            result.protocolVersion = "5"
            try await harness.reply(to: try #require(await sent.next()), with: result)
        case .invalidRequest:
            let request = try #require(await sent.next())
            try await harness.transport.receive(JSONRPCMessage(
                id: request["id"], error: JSONRPCError(code: -32600, message: "unsupported protocol version")
            ))
        }
        await run.value
        #expect(await harness.connection.status == (failure == .unauthorized ? .unauthorized : .incompatible))
        #expect(await harness.connection.serverID == nil)
        #expect(await harness.transport.opens == 1)
        #expect(await harness.clock.isIdle)
    }

    @Test func rpcErrorKeepsMethodCodeAndBusinessCode() async throws {
        let harness = ConnectionHarness()
        var sent = harness.transport.sent.makeAsyncIterator()
        var status = await harness.connection.events(for: .server).makeAsyncIterator()
        let run = Task { await harness.connection.run() }
        defer { run.cancel() }
        try await harness.reply(to: try #require(await sent.next()), with: harness.identity)
        try await waitForStatus(.connected, from: &status)
        async let list = harness.connection.call(RuntimeMethods.conversationList, ListConversationsParams())
        let request = try #require(await sent.next())
        try await harness.transport.receive(JSONRPCMessage(id: request["id"], error: JSONRPCError(
            code: -32000, message: "list failed", data: JSONRPCErrorData(code: "test_error")
        )))
        do {
            _ = try await list
            Issue.record("错误响应没有结束请求")
        } catch {
            #expect(error as? RuntimeConnectionError == .rpc(
                method: "conversation/list", code: -32000, message: "list failed", dataCode: "test_error"
            ))
        }
        run.cancel()
        await run.value
    }
}

struct ConnectionHarness {
    let clock = ManualConnectionClock()
    let transport: MemoryRuntimeTransport
    let connection: RuntimeConnection
    let identity = InitializeResult(serverInfo: ServerInfo(name: "Test Runtime"), protocolVersion: "6", serverID: "runtime-1")

    init(unauthorized: Bool = false) {
        transport = MemoryRuntimeTransport(unauthorized: unauthorized)
        connection = RuntimeConnection(transport: transport, handshakeTimeout: .seconds(30), sleep: clock.sleep)
    }

    func reply<T: Encodable & Sendable>(to request: WireFrame, with result: T) async throws {
        let value = try JSONDecoder().decode(JSONValue.self, from: JSONEncoder().encode(result))
        try await transport.receive(JSONRPCMessage(id: request["id"], result: value))
    }
}

struct WireFrame: Sendable {
    let fields: [String: JSONValue]
    subscript(key: String) -> JSONValue? { fields[key] }
    var params: [String: JSONValue]? {
        guard case .object(let value) = fields["params"] else { return nil }
        return value
    }
}

actor MemoryRuntimeTransport: RuntimeTransport {
    let sent: AsyncStream<WireFrame>
    private let sentFrames: AsyncStream<WireFrame>.Continuation
    private let unauthorized: Bool
    private var incoming: [Data] = []
    private var reader: CheckedContinuation<Data, any Error>?
    private(set) var opens = 0
    private(set) var isClosed = true

    init(unauthorized: Bool) {
        self.unauthorized = unauthorized
        (sent, sentFrames) = AsyncStream.makeStream()
    }

    func open() async throws {
        opens += 1
        if unauthorized { throw RuntimeTransportError.unauthorized }
        isClosed = false
    }

    func sendJSON(_ message: Data) async throws {
        guard !isClosed else { throw URLError(.networkConnectionLost) }
        let fields = try JSONDecoder().decode([String: JSONValue].self, from: message)
        sentFrames.yield(WireFrame(fields: fields))
    }

    func receiveJSON() async throws -> Data {
        guard !isClosed else { throw URLError(.networkConnectionLost) }
        if !incoming.isEmpty { return incoming.removeFirst() }
        return try await withCheckedThrowingContinuation { reader = $0 }
    }

    func close() async { drop() }

    func drop() {
        isClosed = true
        incoming.removeAll()
        reader?.resume(throwing: URLError(.networkConnectionLost))
        reader = nil
    }

    func receive<T: Encodable & Sendable>(_ frame: T) throws {
        let json = try JSONEncoder().encode(frame)
        if let reader {
            self.reader = nil
            reader.resume(returning: json)
        } else {
            incoming.append(json)
        }
    }
}

actor ManualConnectionClock {
    struct Sleep: Sendable {
        let id: UUID
        let delay: Duration
    }

    let sleeps: AsyncStream<Sleep>
    private let scheduled: AsyncStream<Sleep>.Continuation
    private var waiters: [UUID: CheckedContinuation<Void, any Error>] = [:]
    var isIdle: Bool { waiters.isEmpty }

    init() { (sleeps, scheduled) = AsyncStream.makeStream() }

    func sleep(_ delay: Duration) async throws {
        let id = UUID()
        try await withTaskCancellationHandler {
            try Task.checkCancellation()
            try await withCheckedThrowingContinuation { waiter in
                waiters[id] = waiter
                scheduled.yield(Sleep(id: id, delay: delay))
            }
        } onCancel: {
            Task { await self.cancel(id) }
        }
    }

    func advance(_ sleep: Sleep) {
        waiters.removeValue(forKey: sleep.id)?.resume()
    }

    private func cancel(_ id: UUID) {
        waiters.removeValue(forKey: id)?.resume(throwing: CancellationError())
    }
}

private func waitForStatus(_ status: ConnectionStatus, from events: inout AsyncStream<ConnectionEvent>.Iterator) async throws {
    while let event = await events.next() {
        if case .statusChanged(status) = event { return }
    }
    throw CancellationError()
}

func nextSleep(handshake: Bool, from sleeps: inout AsyncStream<ManualConnectionClock.Sleep>.Iterator) async throws -> ManualConnectionClock.Sleep {
    while let sleep = await sleeps.next() {
        if (sleep.delay == .seconds(30)) == handshake { return sleep }
    }
    throw CancellationError()
}

private func notificationTitles(from events: inout AsyncStream<ConnectionEvent>.Iterator) async -> [String] {
    var titles: [String] = []
    while let event = await events.next() {
        if case .notification(.conversationTitleUpdated(let update)) = event { titles.append(update.title) }
        else if case .notification = event { Issue.record("对话监听者收到了其他通知") }
    }
    return titles
}
