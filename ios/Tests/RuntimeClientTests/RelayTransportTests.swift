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
        #expect(await transport.openingBudget == .seconds(47))
        let started = ContinuousClock.now
        await #expect(throws: URLError(.cannotConnectToHost)) { try await transport.open() }
        #expect(started.duration(to: .now) < .seconds(1))
        #expect(await transport.route == nil)
    }

    @Test func invalidReadyStopsBeforeCredentialsAndBeforeTryingAnotherRoute() async throws {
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
        let ephemeral = Curve25519.KeyAgreement.PrivateKey().publicKey.rawRepresentation
        var signature = try signingKey.signature(for: WorldRPCChannel.preamble + hello + ephemeral)
        signature[0] ^= 1
        socket.send(content: ephemeral + signature, contentContext: .init(identifier: "ready",
            metadata: [NWProtocolWebSocket.Metadata(opcode: .binary)]), isComplete: true, completion: .idempotent)
        await connection.value
        #expect(await runtime.status == .untrustedTarget)
        #expect(await transport.route == nil)
        #expect(await RelayHandshakeFixture.read(socket) == nil)
        alternate.listener.cancel()
        var fallback = alternate.connections.makeAsyncIterator()
        #expect(await fallback.next() == nil)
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
            #expect(RelayRouting.selectInstances(instances, targetKey: target.publicKey).first == instance)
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

    init() async throws {
        let parameters = NWParameters.tcp
        parameters.requiredLocalEndpoint = .hostPort(host: "127.0.0.1", port: .any)
        let websocket = NWProtocolWebSocket.Options()
        let queue = DispatchQueue(label: "openvaala.relay.test")
        websocket.setClientRequestHandler(queue) { _, _ in .init(status: .accept, subprotocol: nil) }
        parameters.defaultProtocolStack.applicationProtocols.insert(websocket, at: 0)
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
