import CryptoKit
import Foundation
import Security

// WorldRoute 是本次通过身份验证和登录的实际入口。
public enum WorldRoute: Equatable, Sendable {
    case direct(url: String)
    case relay(entry: String, instance: String)
}

// RelayTransport 选择 World 直连或中继，并持有本次连接的加密通道。
public actor RelayTransport: RuntimeTransport {
    public private(set) var route: WorldRoute?
    public private(set) var initializeDeadline: ContinuousClock.Instant?
    public var openingBudget: Duration { .seconds(30 + target.entries.directURLs.count + 2 * target.entries.relays.count) }

    private var target: WorldTarget
    private let token: String
    private let allowsLocalPlaintext: Bool
    private var session: URLSession?
    private var socket: URLSessionWebSocketTask?
    private var channel: WorldRPCChannel?
    private var discoveredInstances: [String: (instances: [String], expires: ContinuousClock.Instant)] = [:]

    public init(target: WorldTarget, token: String, allowsLocalPlaintext: Bool) {
        self.target = target
        self.token = token
        self.allowsLocalPlaintext = allowsLocalPlaintext
    }

    // 替换同一个目标下次拨号所用的入口。
    public func updateTarget(_ target: WorldTarget) {
        // 1. 只接受相同公钥的目标。
        if target.publicKey == self.target.publicKey { self.target = target }
    }

    // 尝试 World 直连和中继；成功登录后发布实际入口。
    public func open() async throws {
        // 1. 捕获本次目标，创建不保存凭据或 HTTP 响应的会话。
        try Task.checkCancellation()
        precondition(session == nil, "Close the transport before reopening")
        let target = self.target
        let configuration = URLSessionConfiguration.ephemeral
        configuration.httpShouldSetCookies = false
        configuration.httpCookieStorage = nil
        configuration.urlCredentialStorage = nil
        configuration.urlCache = nil
        let session = URLSession(configuration: configuration, delegate: NoRedirect(), delegateQueue: nil)
        self.session = session
        do {
            // 2. 并行发现中继，按入队次序错峰拨号，只接管首个验签成功的通道。
            let (winner, loginDeadline) = try await withThrowingTaskGroup(of: RouteEvent.self) { tasks in
                var routes = target.entries.directURLs.map { WorldRoute.direct(url: $0) }
                var discovering = target.entries.relays.count
                var dialing = 0
                var attempt = 0
                var staggered = false
                for entry in target.entries.relays {
                    tasks.addTask {
                        let instances = try await self.instances(for: entry, session: session)
                        let selected = instances.isEmpty ? [entry] : RelayRouting.selectInstances(instances, targetKey: target.publicKey)
                        return .discovered(selected.map { .relay(entry: entry, instance: $0) })
                    }
                }
                while true {
                    try Task.checkCancellation()
                    guard self.session === session else { throw CancellationError() }
                    if !staggered, !routes.isEmpty {
                        let route = routes.removeFirst()
                        guard let url = dialURL(route, targetKey: target.publicKey) else { continue }
                        let socket = session.webSocketTask(with: url)
                        socket.maximumMessageSize = WorldRPCChannel.maximumFrameSize
                        attempt += 1
                        dialing += 1
                        staggered = true
                        let started = ContinuousClock.now
                        tasks.addTask { [attempt] in
                            do {
                                let channel = try await Self.dial(socket, targetKey: target.publicKey, deadline: started + .seconds(15))
                                return .verified(Candidate(route: route, socket: socket, channel: channel))
                            } catch {
                                socket.cancel()
                                if error as? RuntimeTransportError == .untrustedTarget { throw error }
                                return .failed(attempt)
                            }
                        }
                        tasks.addTask { [attempt] in
                            try await ContinuousClock().sleep(until: started + .seconds(1))
                            return .staggerElapsed(attempt)
                        }
                    }
                    guard dialing > 0 || discovering > 0 || !routes.isEmpty, let event = try await tasks.next() else {
                        throw URLError(.cannotConnectToHost)
                    }
                    switch event {
                    case .discovered(let candidates):
                        discovering -= 1
                        routes.append(contentsOf: candidates)
                    case .failed(let number):
                        dialing -= 1
                        if number == attempt { staggered = false }
                    case .staggerElapsed(let number):
                        if number == attempt { staggered = false }
                    case .verified(let winner):
                        let loginDeadline = ContinuousClock.now + .seconds(10)
                        tasks.cancelAll()
                        while let result = await tasks.nextResult() {
                            if case .success(.verified(let other)) = result { other.socket.cancel() }
                        }
                        return (winner, loginDeadline)
                    }
                }
            }
            try Task.checkCancellation()
            guard self.session === session else { throw CancellationError() }
            let socket = winner.socket
            self.socket = socket
            var channel = winner.channel

            // 3. 只向已验证目标提交密文令牌；登录与后续 initialize 共用绝对期限。
            initializeDeadline = loginDeadline
            let login = try channel.seal(JSONEncoder().encode(Login(token: token)))
            let encryptedReply = try await Self.withDeadline(loginDeadline) {
                try await withTaskCancellationHandler {
                    try await socket.send(.data(login))
                    return try await Self.binary(from: socket)
                } onCancel: {
                    socket.cancel(with: .goingAway, reason: nil)
                }
            }
            try Task.checkCancellation()
            guard self.session === session else { throw CancellationError() }
            let response = try JSONDecoder().decode(LoginReply.self, from: channel.open(encryptedReply))
            if response.error == "unauthorized" { throw RuntimeTransportError.unauthorized }
            guard response.ok == true, response.error == nil else { throw WorldRPCChannel.FrameError.invalidFrame }
            self.channel = channel
            self.route = winner.route
        } catch {
            if self.session === session { close() }
            throw error
        }
    }

    public func sendJSON(_ message: Data) async throws {
        // 1. 取发送序号并写入密文；任一错误关闭本次连接。
        guard let socket, channel != nil else { throw URLError(.networkConnectionLost) }
        do {
            let frame = try channel!.seal(message)
            try await socket.send(.data(frame))
        } catch {
            if self.socket === socket { close() }
            throw error
        }
    }

    public func receiveJSON() async throws -> Data {
        // 1. 收取一条密文并检查它仍属于当前通道。
        guard let socket, channel != nil else { throw URLError(.networkConnectionLost) }
        do {
            let message = try await Self.binary(from: socket)
            try Task.checkCancellation()
            guard self.socket === socket, channel != nil else { throw CancellationError() }
            return try channel!.open(message)
        } catch {
            if self.socket === socket { close() }
            throw error
        }
    }

    public func close() {
        // 1. 取消网络操作，丢弃本次通道和路由，保留发现缓存。
        socket?.cancel(with: .goingAway, reason: nil)
        session?.invalidateAndCancel()
        socket = nil
        session = nil
        route = nil
        channel = nil
        initializeDeadline = nil
    }

    // 候选验签完成后交给本轮拨号任务裁决。
    private struct Candidate: Sendable {
        let route: WorldRoute
        let socket: URLSessionWebSocketTask
        let channel: WorldRPCChannel
    }

    // 发现、拨号和错峰计时任务向本轮 open 报告结果。
    private enum RouteEvent: Sendable {
        case discovered([WorldRoute])
        case verified(Candidate)
        case failed(Int)
        case staggerElapsed(Int)
    }

    private func dialURL(_ route: WorldRoute, targetKey: Data) -> URL? {
        // 1. 按直连或中继生成匿名握手地址。
        let raw: String
        let path: String
        var query = [URLQueryItem(name: "target", value: WorldTarget.base64URL(targetKey))]
        switch route {
        case .direct(let url):
            raw = url
            path = "/world/v1/direct"
            query.append(URLQueryItem(name: "purpose", value: "rpc"))
        case .relay(_, let instance):
            raw = instance
            path = "/world/v1/relay/dial"
        }
        return requestURL(raw, path: path, websocket: true, query: query)
    }

    // 使用候选自己的临时密钥完成匿名握手及目标验签。
    private static func dial(_ socket: URLSessionWebSocketTask, targetKey: Data, deadline: ContinuousClock.Instant) async throws -> WorldRPCChannel {
        // 1. 生成候选的临时密钥和通道 ID。
        try Task.checkCancellation()
        let privateKey = Curve25519.KeyAgreement.PrivateKey()
        var channelID = Data(count: 16)
        let randomStatus = channelID.withUnsafeMutableBytes { SecRandomCopyBytes(kSecRandomDefault, $0.count, $0.baseAddress!) }
        guard randomStatus == errSecSuccess else { throw WorldRPCChannel.FrameError.invalidFrame }
        let hello = WorldRPCChannel.hello(channelID: channelID, targetKey: targetKey, ephemeralPublicKey: privateKey.publicKey.rawRepresentation)

        // 2. 先等可取消的升级结果，再向已经打开的 WebSocket 写 hello。
        return try await withDeadline(deadline) {
            try await withTaskCancellationHandler {
                try Task.checkCancellation()
                let (upgrades, completion) = AsyncThrowingStream<Void, any Error>.makeStream()
                let delegate = DirectTransport.HandshakeDelegate(completion: completion)
                socket.delegate = delegate
                socket.resume()
                var upgradesIterator = upgrades.makeAsyncIterator()
                guard try await upgradesIterator.next() != nil else { throw CancellationError() }
                try Task.checkCancellation()
                try await socket.send(.data(hello))
                let ready = try await binary(from: socket)
                return try WorldRPCChannel(privateKey: privateKey, hello: hello, ready: ready)
            } onCancel: { socket.cancel() }
        }
    }

    // 获取中继实例，发现失败时使用上次可用列表。
    private func instances(for entry: String, session: URLSession) async throws -> [String] {
        // 1. 复用未过期的发现结果。
        guard self.session === session else { throw CancellationError() }
        let cached = discoveredInstances[entry]
        if let cached, cached.expires > .now { return cached.instances }
        guard let url = requestURL(entry, path: "/world/v1/relay/instances", websocket: false) else { return [] }
        var instances = cached?.instances ?? []
        do {
            // 2. 只用成功或明确不存在的响应覆盖旧列表。
            let (data, response) = try await Self.withDeadline(.now + .seconds(5)) { try await session.data(from: url) }
            switch (response as? HTTPURLResponse)?.statusCode ?? 0 {
            case 404: instances = []
            case 200..<300:
                let list = try JSONDecoder().decode(InstanceList.self, from: data).instances
                if list.allSatisfy({ WorldTarget.entryComponents($0) != nil }) { instances = list }
            default: break
            }
        } catch {
            try Task.checkCancellation()
        }
        try Task.checkCancellation()
        guard self.session === session else { throw CancellationError() }
        discoveredInstances[entry] = (instances, .now + .seconds(60))
        return instances
    }

    // 按入口地址保留前缀并加上对应 World 路径。
    private func requestURL(_ raw: String, path: String, websocket: Bool, query: [URLQueryItem] = []) -> URL? {
        // 1. 在真正发起网络请求前执行 LAN 明文限制。
        guard var url = WorldTarget.entryComponents(raw), let scheme = url.scheme?.lowercased(), let host = url.host else { return nil }
        let tls = scheme == "https" || scheme == "wss"
        guard tls || (allowsLocalPlaintext && DirectTransport.isLocalHost(host)) else { return nil }
        url.scheme = websocket ? (tls ? "wss" : "ws") : (tls ? "https" : "http")
        var prefix = url.percentEncodedPath
        while prefix.hasSuffix("/") { prefix.removeLast() }
        url.percentEncodedPath = prefix.hasSuffix(path) ? prefix : prefix + path
        url.queryItems = query.isEmpty ? nil : query
        return url.url
    }

    private static func binary(from socket: URLSessionWebSocketTask) async throws -> Data {
        // 1. World 每条 WebSocket 消息只允许一个完整二进制帧。
        guard case .data(let bytes) = try await socket.receive() else { throw WorldRPCChannel.FrameError.invalidFrame }
        return bytes
    }

    private static func withDeadline<T: Sendable>(_ deadline: ContinuousClock.Instant, operation: @escaping @Sendable () async throws -> T) async throws -> T {
        // 1. 到期取消网络任务并等待它退出。
        guard deadline > .now else { throw URLError(.timedOut) }
        return try await withThrowingTaskGroup(of: T.self) { tasks in
            tasks.addTask(operation: operation)
            tasks.addTask {
                try await ContinuousClock().sleep(until: deadline)
                throw URLError(.timedOut)
            }
            defer { tasks.cancelAll() }
            return try await tasks.next()!
        }
    }

    private struct InstanceList: Decodable { let instances: [String] }
    private struct Login: Encodable { let token: String }
    private struct LoginReply: Decodable { let ok: Bool?; let error: String? }

    private final class NoRedirect: NSObject, URLSessionTaskDelegate {
        func urlSession(_ session: URLSession, task: URLSessionTask, willPerformHTTPRedirection response: HTTPURLResponse,
                        newRequest request: URLRequest, completionHandler: @escaping @Sendable (URLRequest?) -> Void) {
            completionHandler(nil)
        }
    }
}
