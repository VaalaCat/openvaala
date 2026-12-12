import CryptoKit
import Foundation
import Network
import RuntimeProtocol
import Testing
@testable import RuntimeClient

@Suite(.timeLimit(.minutes(1)))
struct RelayTransportTests {
    @Test func rejectsPublicPlaintextEvenWhenLANIsAllowed() async throws {
        let target = try WorldTarget(name: nil, node: nil, domain: nil, publicKey: Data(repeating: 7, count: 32),
            entries: .init(directURLs: ["http://192.0.2.1:28880"], relays: ["ws://192.0.2.1:28881"]))
        let transport = RelayTransport(target: target, token: "not-a-real-token", allowsLocalPlaintext: true)
        #expect(await transport.openingBudget == .seconds(33))
        let started = ContinuousClock.now
        await #expect(throws: URLError(.cannotConnectToHost)) { try await transport.open() }
        #expect(started.duration(to: .now) < .seconds(1))
        #expect(await transport.route == nil)
    }

    @Test func invalidReadyStopsAllCandidatesBeforeCredentials() async throws {
        let first = try await RelayHandshakeFixture()
        let alternate = try await RelayHandshakeFixture()
        defer { first.listener.cancel(); alternate.listener.cancel() }
        let signingKey = Curve25519.Signing.PrivateKey()
        let target = try WorldTarget(name: nil, node: nil, domain: nil, publicKey: signingKey.publicKey.rawRepresentation,
            entries: .init(directURLs: [first.url, alternate.url], relays: []))
        let transport = RelayTransport(target: target, token: "not-a-real-token", allowsLocalPlaintext: true)
        let runtime = RuntimeConnection(transport: transport)
        let connection = Task { await runtime.run() }
        defer { connection.cancel() }
        var incoming = first.connections.makeAsyncIterator()
        let socket = try #require(await incoming.next())
        defer { socket.cancel() }
        let hello = try #require(await RelayHandshakeFixture.read(socket))
        #expect(hello.count == 83)
        #expect(hello.prefix(3) == Data([3, 2, 0]))
        #expect(hello.dropFirst(19).prefix(32) == target.publicKey)
        var fallback = alternate.connections.makeAsyncIterator()
        let other = try #require(await fallback.next())
        defer { other.cancel() }
        _ = try #require(await RelayHandshakeFixture.read(other))
        let ephemeral = Curve25519.KeyAgreement.PrivateKey().publicKey.rawRepresentation
        var signature = try signingKey.signature(for: WorldRPCChannel.preamble + hello + ephemeral)
        signature[0] ^= 1
        socket.send(content: ephemeral + signature, contentContext: .init(identifier: "ready",
            metadata: [NWProtocolWebSocket.Metadata(opcode: .binary)]), isComplete: true, completion: .idempotent)
        await connection.value
        #expect(await runtime.status == .untrustedTarget)
        #expect(await transport.route == nil)
        #expect(await RelayHandshakeFixture.read(socket) == nil)
        #expect(await RelayHandshakeFixture.read(other) == nil)
    }

    enum FirstRoute: CaseIterable, Sendable { case silent, failed, simultaneous }

    @Test func tcpBlackHoleDoesNotDelayVerifiedFallbackLogin() async throws {
        let blackHole = try await RelayHandshakeFixture(websocket: false)
        let fallback = try await RelayHandshakeFixture()
        defer { blackHole.listener.cancel(); fallback.listener.cancel() }
        let key = Curve25519.Signing.PrivateKey()
        let target = try WorldTarget(name: nil, node: nil, domain: nil, publicKey: key.publicKey.rawRepresentation,
            entries: .init(directURLs: [blackHole.url, fallback.url], relays: []))
        let transport = RelayTransport(target: target, token: "fixture", allowsLocalPlaintext: true)
        let started = ContinuousClock.now
        let opening = Task { try await transport.open() }
        defer { opening.cancel() }

        // 1. 首路只接收 TCP，不回 WebSocket 升级；测试超时才释放阻塞。
        var initial = blackHole.connections.makeAsyncIterator()
        let pending = try #require(await initial.next())
        let timeout = Task {
            try await Task.sleep(for: .seconds(4))
            pending.cancel()
        }
        defer { timeout.cancel(); pending.cancel() }
        var incoming = fallback.connections.makeAsyncIterator()
        let socket = try #require(await incoming.next())
        defer { socket.cancel() }
        let hello = try #require(await RelayHandshakeFixture.read(socket))
        #expect(started.duration(to: .now) >= .milliseconds(900))
        #expect(started.duration(to: .now) < .seconds(2))

        // 2. 次路完成验签和加密登录，整轮应在首路仍沉默时返回。
        let reply = try RelayHandshakeFixture.ready(socket, hello: hello, signingKey: key)
        _ = try #require(await RelayHandshakeFixture.read(socket))
        RelayHandshakeFixture.send(reply, to: socket)
        try await opening.value
        #expect(started.duration(to: .now) < .seconds(3))
        #expect(await transport.route == .direct(url: fallback.url))
        await transport.close()
    }

    @Test(arguments: FirstRoute.allCases)
    func racesVerifiedSocketsWhileDiscoveryIsBlocked(_ firstRoute: FirstRoute) async throws {
        let first = try await RelayHandshakeFixture()
        let second = try await RelayHandshakeFixture()
        let discovery = try await RelayHandshakeFixture(websocket: false)
        defer { first.listener.cancel(); second.listener.cancel(); discovery.listener.cancel() }
        let signingKey = Curve25519.Signing.PrivateKey()
        let target = try WorldTarget(name: nil, node: nil, domain: nil, publicKey: signingKey.publicKey.rawRepresentation,
            entries: .init(directURLs: [first.url, second.url], relays: [discovery.url]))
        let transport = RelayTransport(target: target, token: "fixture", allowsLocalPlaintext: true)
        let started = ContinuousClock.now
        let opening = Task { try await transport.open() }
        defer { opening.cancel() }
        var http = discovery.connections.makeAsyncIterator()
        let pending = try #require(await http.next())
        defer { pending.cancel() }
        var initial = first.connections.makeAsyncIterator()
        let one = try #require(await initial.next())
        defer { one.cancel() }
        let hello = try #require(await RelayHandshakeFixture.read(one))
        if firstRoute == .failed { one.cancel() }
        var fallback = second.connections.makeAsyncIterator()
        let two = try #require(await fallback.next())
        defer { two.cancel() }
        let otherHello = try #require(await RelayHandshakeFixture.read(two))
        let elapsed = started.duration(to: .now)
        if firstRoute == .failed { #expect(elapsed < .seconds(1)) }
        else { #expect(elapsed >= .milliseconds(900)); #expect(elapsed < .seconds(3)) }
        let reply = try RelayHandshakeFixture.ready(two, hello: otherHello, signingKey: signingKey)
        let firstReply = firstRoute == .simultaneous ? try RelayHandshakeFixture.ready(one, hello: hello, signingKey: signingKey) : nil
        async let firstLogin = RelayHandshakeFixture.read(one)
        async let secondLogin = RelayHandshakeFixture.read(two)
        let logins = await [firstLogin, secondLogin]
        #expect(logins.compactMap { $0 }.count == 1)
        #expect(await transport.route == nil)
        if logins[0] != nil {
            RelayHandshakeFixture.send(try #require(firstReply), to: one)
        } else {
            RelayHandshakeFixture.send(reply, to: two)
        }
        try await opening.value
        #expect(await transport.route == .direct(url: logins[0] != nil ? first.url : second.url))
        let deadline = try #require(await transport.initializeDeadline)
        #expect(ContinuousClock.now.duration(to: deadline) <= .seconds(10))
        await transport.close()
        #expect(await transport.route == nil)
    }

    enum EndRace: CaseIterable, Sendable { case close, cancel, failed }

    @Test(arguments: EndRace.allCases, [true, false])
    func endsBlockedHandshakeWithoutLeavingASocket(_ action: EndRace, upgraded: Bool) async throws {
        let fixture = try await RelayHandshakeFixture(websocket: upgraded)
        defer { fixture.listener.cancel() }
        let target = try WorldTarget(name: nil, node: nil, domain: nil, publicKey: Data(repeating: 7, count: 32),
            entries: .init(directURLs: [fixture.url], relays: []))
        let transport = RelayTransport(target: target, token: "fixture", allowsLocalPlaintext: true)
        let opening = Task { try await transport.open() }
        defer { opening.cancel() }
        var incoming = fixture.connections.makeAsyncIterator()
        let socket = try #require(await incoming.next())
        defer { socket.cancel() }
        if upgraded { _ = try #require(await RelayHandshakeFixture.read(socket)) }
        let started = ContinuousClock.now
        switch action {
        case .close: await transport.close()
        case .cancel: opening.cancel()
        case .failed:
            fixture.listener.cancel()
            socket.cancel()
        }
        if case .success = await opening.result { Issue.record("未验签的连接不应打开") }
        #expect(started.duration(to: .now) < .seconds(2))
        #expect(await transport.route == nil)
        if upgraded { #expect(await RelayHandshakeFixture.read(socket) == nil) }
    }

    @Test(.enabled(if: ProcessInfo.processInfo.environment["OPENVAALA_IOS_RELAY_LINK_FILE"] != nil))
    func realRelayRoundTrip() async throws {
        // 1. 读隔离联调的链接，优先验证不可达的 World 直连会退到 Go 中继。
        let (target, token) = try Self.realCredentials()
        let unavailable = "http://127.0.0.1:18896"
        let withDirect = try WorldTarget(name: target.name, node: target.node, domain: target.domain, publicKey: target.publicKey,
            entries: .init(directURLs: [unavailable] + target.entries.directURLs, relays: target.entries.relays))
        let transport = RelayTransport(target: withDirect, token: token, allowsLocalPlaintext: true)
        let connection = RuntimeConnection(transport: transport)
        let events = await connection.events(for: .server)
        try await withThrowingTaskGroup(of: Void.self) { tasks in
            tasks.addTask { await connection.run() }
            defer { tasks.cancelAll() }
            for await event in events {
                guard case .statusChanged(let status) = event, status != .connecting, status != .disconnected else { continue }
                try #require(status == .connected)
                break
            }
            let serverID = try #require(await connection.serverID)
            #expect(!serverID.isEmpty)
            let route = try #require(await transport.route)
            guard case .relay(let entry, let instance) = route else { Issue.record("Expected an encrypted relay route"); return }
            let discovery = try #require(URL(string: entry + "/world/v1/relay/instances"))
            let (discoveryJSON, _) = try await URLSession.shared.data(from: discovery)
            struct InstanceList: Decodable { let instances: [String] }
            let instances = try JSONDecoder().decode(InstanceList.self, from: discoveryJSON).instances
            #expect(RelayRouting.selectInstances(instances, targetKey: target.publicKey).contains(instance))
            _ = try await connection.call(RuntimeMethods.conversationList, .init())

            // 2. 发一条唯一消息，核对 items/saved 与从服务端重新读取的回复和 ordinal。
            let created = try await connection.call(RuntimeMethods.conversationCreate,
                .init(agentName: "default", executorSettings: .init(defaultExecutorID: "local")))
            let conversationID = created.conversation.id
            let sessionID = created.conversation.rootSessionID
            let conversationEvents = await connection.events(for: .conversation(conversationID))
            _ = try await connection.call(RuntimeMethods.sessionSubscribe, .init(conversationID: conversationID, sessionID: sessionID))
            let marker = "swift-relay-" + UUID().uuidString.lowercased()
            _ = try await connection.call(RuntimeMethods.conversationSubmitInput,
                .init(conversationID: conversationID, inputID: UUID().uuidString.lowercased(), mode: .normal, content: [.text(.init(text: marker))]))
            var saved: LoggedItem?
            for await event in conversationEvents {
                if case .statusChanged(.reconnecting) = event { break }
                guard case .notification(.itemsSaved(let notification)) = event,
                      let reply = notification.items?.first(where: { Self.messageText($0, isUser: false)?.contains(marker) == true }) else { continue }
                saved = reply
                break
            }
            let savedReply = try #require(saved)
            let history = try await connection.call(RuntimeMethods.sessionItemsList, .init(conversationID: conversationID, sessionID: sessionID, order: .asc))
            let messages = history.items ?? []
            #expect(messages.filter { Self.messageText($0, isUser: true) == marker }.count == 1)
            #expect(messages.filter { $0.ordinal == savedReply.ordinal && Self.messageText($0, isUser: false) == Self.messageText(savedReply, isUser: false) }.count == 1)
            print("World relay instance=\(URLComponents(string: instance)?.host ?? "?"):\(URLComponents(string: instance)?.port ?? 0) server_id=\(serverID) conversation_id=\(conversationID) items/saved ordinal=\(savedReply.ordinal) marker=\(marker)")
        }

        // 3. 错误凭据只发布一次拒绝状态，不重拨。
        let rejected = RuntimeConnection(transport: RelayTransport(target: target, token: "intentionally-wrong-fixture-token", allowsLocalPlaintext: true))
        let rejectionEvents = await rejected.events(for: .server)
        await withTaskGroup(of: Void.self) { tasks in
            tasks.addTask { await rejected.run() }
            defer { tasks.cancelAll() }
            var statuses: [ConnectionStatus] = []
            for await event in rejectionEvents {
                if case .statusChanged(let status) = event {
                    statuses.append(status)
                    if status == .reconnecting { break }
                }
            }
            #expect(statuses == [.disconnected, .connecting, .unauthorized])
            print("World rejected status: \(statuses)")
        }
    }

    private static func realCredentials() throws -> (WorldTarget, String) {
        let filename = try #require(ProcessInfo.processInfo.environment["OPENVAALA_IOS_RELAY_LINK_FILE"])
        let text = try String(contentsOfFile: filename, encoding: .utf8).trimmingCharacters(in: .whitespacesAndNewlines)
        let parsed = try WorldTarget.parse(link: text)
        guard let token = parsed.token, !token.isEmpty else { throw WorldTarget.LinkError.invalidLink }
        return (parsed.target, token)
    }

    private static func messageText(_ logged: LoggedItem, isUser: Bool) -> String? {
        guard case .message(_, let message?) = logged.item, (message.from?.kind == .user) == isUser else { return nil }
        return (message.content ?? []).compactMap { content in
            guard case .text(let text?) = content else { return nil as String? }
            return text.text
        }.joined()
    }
}

// 测试内监听本机 WebSocket，交付真实的二进制握手帧。
private struct RelayHandshakeFixture {
    let listener: NWListener
    let connections: AsyncStream<NWConnection>
    let url: String

    init(websocket useWebSocket: Bool = true) async throws {
        let parameters = NWParameters.tcp
        parameters.requiredLocalEndpoint = .hostPort(host: "127.0.0.1", port: .any)
        let websocket = NWProtocolWebSocket.Options()
        let queue = DispatchQueue(label: "openvaala.relay.test")
        websocket.setClientRequestHandler(queue) { _, _ in .init(status: .accept, subprotocol: nil) }
        if useWebSocket { parameters.defaultProtocolStack.applicationProtocols.insert(websocket, at: 0) }
        let listener = try NWListener(using: parameters)
        let (connections, accepted) = AsyncStream<NWConnection>.makeStream()
        let (ready, started) = AsyncThrowingStream<UInt16, any Error>.makeStream()
        listener.newConnectionHandler = { socket in
            socket.start(queue: queue)
            accepted.yield(socket)
        }
        listener.stateUpdateHandler = { [weak listener] state in
            switch state {
            case .ready:
                if let port = listener?.port?.rawValue { started.yield(port) }
                started.finish()
            case .failed(let error):
                started.finish(throwing: error)
                accepted.finish()
            case .cancelled:
                started.finish()
                accepted.finish()
            default: break
            }
        }
        listener.start(queue: queue)
        var readyPorts = ready.makeAsyncIterator()
        guard let port = try await readyPorts.next() else { listener.cancel(); throw CancellationError() }
        self.listener = listener
        self.connections = connections
        url = "http://127.0.0.1:\(port)/prefix"
    }

    static func send(_ data: Data, to socket: NWConnection) {
        socket.send(content: data, contentContext: .init(identifier: "binary",
            metadata: [NWProtocolWebSocket.Metadata(opcode: .binary)]), isComplete: true, completion: .idempotent)
    }

    // 回送签名并构造本候选通道的加密登录回复。
    static func ready(_ socket: NWConnection, hello: Data, signingKey: Curve25519.Signing.PrivateKey) throws -> Data {
        let key = Curve25519.KeyAgreement.PrivateKey()
        let ephemeral = key.publicKey.rawRepresentation
        let ready = try ephemeral + signingKey.signature(for: WorldRPCChannel.preamble + hello + ephemeral)
        let channelID = Data(hello[3..<19])
        let secret = try key.sharedSecretFromKeyAgreement(with: .init(rawRepresentation: hello.suffix(32)))
        let keys = secret.hkdfDerivedSymmetricKey(using: SHA256.self, salt: channelID,
            sharedInfo: WorldRPCChannel.preamble + hello + ready, outputByteCount: 64).withUnsafeBytes { Data($0) }
        let sequence = Data([1, 0, 0, 0, 0, 0, 0, 0])
        let sealed = try AES.GCM.seal(Data([0]) + Data(#"{"ok":true}"#.utf8), using: SymmetricKey(data: keys.suffix(32)),
            nonce: .init(data: Data(repeating: 0, count: 4) + sequence), authenticating: channelID)
        send(ready, to: socket)
        return sequence + sealed.ciphertext + sealed.tag
    }

    static func read(_ socket: NWConnection) async -> Data? {
        await withTaskCancellationHandler {
            await withCheckedContinuation { frame in
                socket.receiveMessage { bytes, context, _, _ in
                    let metadata = context?.protocolMetadata(definition: NWProtocolWebSocket.definition) as? NWProtocolWebSocket.Metadata
                    frame.resume(returning: metadata?.opcode == .binary ? bytes : nil)
                }
            }
        } onCancel: { socket.cancel() }
    }
}
