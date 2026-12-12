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
    public var openingBudget: Duration { .seconds(12 + target.entries.relays.count * 35) }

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
            // 2. 所有直连入口共用两秒。
            let directDeadline = ContinuousClock.now + .seconds(2)
            for url in target.entries.directURLs {
                guard directDeadline > .now else { break }
                if try await dial(.direct(url: url), targetKey: target.publicKey, session: session, deadline: directDeadline) { return }
            }
            // 3. 依次发现中继；有实例列表时仅试 HRW 前两名。
            for entry in target.entries.relays {
                let instances = try await instances(for: entry, session: session)
                let candidates = instances.isEmpty ? [entry] : RelayRouting.selectInstances(instances, targetKey: target.publicKey)
                for instance in candidates {
                    if try await dial(.relay(entry: entry, instance: instance), targetKey: target.publicKey, session: session, deadline: .now + .seconds(15)) { return }
                }
            }
            throw URLError(.cannotConnectToHost)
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

    // 尝试升级和握手；只在未验签的网络失败时允许换路。
    private func dial(_ route: WorldRoute, targetKey: Data, session: URLSession, deadline: ContinuousClock.Instant) async throws -> Bool {
        // 1. 生成候选的临时密钥和通道 ID，开始 WebSocket 握手。
        try Task.checkCancellation()
        guard self.session === session else { throw CancellationError() }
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
        guard let url = requestURL(raw, path: path, websocket: true, query: query) else { return false }
        let privateKey = Curve25519.KeyAgreement.PrivateKey()
        var channelID = Data(count: 16)
        let randomStatus = channelID.withUnsafeMutableBytes { SecRandomCopyBytes(kSecRandomDefault, $0.count, $0.baseAddress!) }
        guard randomStatus == errSecSuccess else { throw WorldRPCChannel.FrameError.invalidFrame }
        let hello = WorldRPCChannel.hello(channelID: channelID, targetKey: targetKey, ephemeralPublicKey: privateKey.publicKey.rawRepresentation)
        let socket = session.webSocketTask(with: url)
        socket.maximumMessageSize = WorldRPCChannel.maximumFrameSize
        self.socket = socket
        socket.resume()

        // 2. 限时收取 ready；仅候选的网络失败继续试其他入口。
        let ready: Data
        do {
            ready = try await Self.withDeadline(deadline) {
                try await withTaskCancellationHandler {
                    try await socket.send(.data(hello))
                    return try await Self.binary(from: socket)
                } onCancel: {
                    socket.cancel(with: .goingAway, reason: nil)
                }
            }
        } catch {
            try Task.checkCancellation()
            guard self.session === session else { throw CancellationError() }
            if error is WorldRPCChannel.FrameError { throw error }
            socket.cancel(with: .goingAway, reason: nil)
            self.socket = nil
            return false
        }
        try Task.checkCancellation()
        guard self.session === session else { throw CancellationError() }
        var channel = try WorldRPCChannel(privateKey: privateKey, hello: hello, ready: ready)

        // 3. 只向已验证目标提交密文令牌；登录与后续 initialize 共用绝对期限。
        let loginDeadline = ContinuousClock.now + .seconds(10)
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
        self.route = route
        return true
    }

    // 获取中继实例，发现失败时使用上次可用列表。
    private func instances(for entry: String, session: URLSession) async throws -> [String] {
        // 1. 复用未过期的发现结果。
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
        try await withThrowingTaskGroup(of: T.self) { tasks in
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
