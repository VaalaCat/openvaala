import Foundation
import Network

public protocol RuntimeTransport: Sendable {
    // 本次打开传输及初始化的总预算。
    var openingBudget: Duration { get async }
    // 传输认证开始后，与初始化共用的期限。
    var initializeDeadline: ContinuousClock.Instant? { get async }
    // 打开传输并等待握手完成。
    func open() async throws
    // 发送一条完整的明文 JSON 消息。
    func sendJSON(_ message: Data) async throws
    // 读取下一条完整的明文 JSON 消息。
    func receiveJSON() async throws -> Data
    // 结束传输并唤醒正在等待的读写。
    func close() async
}

public extension RuntimeTransport {
    var openingBudget: Duration { get async { .seconds(10) } }
    var initializeDeadline: ContinuousClock.Instant? { get async { nil } }
}

public enum RuntimeTransportError: Error, Equatable, Sendable {
    case invalidAddress
    case insecureAddress
    case invalidUTF8
    case unauthorized
    case untrustedTarget
}

// DirectTransport 持有一条普通 Runtime WebSocket，可在关闭后重新打开。
public actor DirectTransport: RuntimeTransport {
    private let urlRequest: URLRequest
    private let authorizationProbe: URLRequest
    private var session: URLSession?
    private var socket: URLSessionWebSocketTask?

    // 校验地址和明文连接选项，准备握手及鉴权请求。
    public init(address: URL, token: String, allowsLocalPlaintext: Bool = false) throws {
        // 1. 凭据只填 HTTP 头。
        let url = try Self.normalizeAddress(address, allowsLocalPlaintext: allowsLocalPlaintext)
        var urlRequest = URLRequest(url: url)
        urlRequest.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization")
        self.urlRequest = urlRequest

        // 2. 鉴权探测沿用地址及 Bearer 头，不升级 WebSocket。
        var components = URLComponents(url: url, resolvingAgainstBaseURL: false)!
        components.scheme = components.scheme == "wss" ? "https" : "http"
        urlRequest.url = components.url
        self.authorizationProbe = urlRequest
    }

    // normalizeAddress 校验直连地址，并统一主机大小写、默认端口与 Runtime 路径。
    public static func normalizeAddress(_ address: URL, allowsLocalPlaintext: Bool) throws -> URL {
        // 1. 地址只接受 Runtime 入口；明文必须来自用户明确选择的局域网。
        guard var components = URLComponents(url: address, resolvingAgainstBaseURL: false),
              let host = components.host, !host.isEmpty,
              let scheme = components.scheme?.lowercased(), scheme == "ws" || scheme == "wss",
              components.user == nil, components.password == nil,
              components.query == nil, components.fragment == nil,
              ["", "/", "/api/v1/openvaala"].contains(components.percentEncodedPath) else {
            throw RuntimeTransportError.invalidAddress
        }
        if scheme == "ws" && (!allowsLocalPlaintext || !Self.isLocalHost(host)) {
            throw RuntimeTransportError.insecureAddress
        }
        components.scheme = scheme
        components.host = host.lowercased()
        if components.port == (scheme == "ws" ? 80 : 443) { components.port = nil }
        components.path = "/api/v1/openvaala"
        guard let url = components.url else { throw RuntimeTransportError.invalidAddress }
        return url
    }

    public func open() async throws {
        // 1. 创建本次 WebSocket，等待系统报告握手成功或失败。
        try Task.checkCancellation()
        precondition(socket == nil, "Close the transport before reopening")
        let (handshake, completion) = AsyncThrowingStream<Void, any Error>.makeStream()
        let delegate = HandshakeDelegate(completion: completion)
        let configuration = URLSessionConfiguration.ephemeral
        configuration.httpShouldSetCookies = false
        configuration.urlCredentialStorage = nil
        let session = URLSession(configuration: configuration, delegate: delegate, delegateQueue: nil)
        let socket = session.webSocketTask(with: urlRequest)
        socket.maximumMessageSize = 32 * 1024 * 1024
        self.session = session
        self.socket = socket
        socket.resume()
        do {
            var iterator = handshake.makeAsyncIterator()
            guard try await iterator.next() != nil else { throw CancellationError() }
            try Task.checkCancellation()
        } catch {
            // 2. 系统没有返回握手状态码时，同地址探测 401。
            try Task.checkCancellation()
            if let response = socket.response as? HTTPURLResponse {
                if response.statusCode == 401 { throw RuntimeTransportError.unauthorized }
            } else if let (_, response) = try? await session.data(for: authorizationProbe),
                      (response as? HTTPURLResponse)?.statusCode == 401 {
                throw RuntimeTransportError.unauthorized
            }
            throw error
        }
    }

    public func sendJSON(_ message: Data) async throws {
        // 1. 将 UTF-8 JSON 作为文本帧写入当前 WebSocket。
        guard let socket else { throw URLError(.networkConnectionLost) }
        guard let text = String(data: message, encoding: .utf8) else { throw RuntimeTransportError.invalidUTF8 }
        try await socket.send(.string(text))
    }

    public func receiveJSON() async throws -> Data {
        // 1. 只交付普通 WebSocket 的文本 JSON 帧。
        guard let socket else { throw URLError(.networkConnectionLost) }
        while true {
            try Task.checkCancellation()
            if case .string(let text) = try await socket.receive() {
                return Data(text.utf8)
            }
        }
    }

    public func close() async {
        // 1. 取消本次握手、鉴权探测和全部 WebSocket 读写。
        socket?.cancel(with: .goingAway, reason: nil)
        session?.invalidateAndCancel()
        socket = nil
        session = nil
    }

    // 这个地址是否属于回环、局域网私有网段或 .local？
    static func isLocalHost(_ host: String) -> Bool {
        // 1. 检查主机名与 IPv4/IPv6 字面地址。
        var host = host.lowercased()
        if host.hasSuffix(".") { host.removeLast() }
        if host == "localhost" || host.hasSuffix(".local") { return true }
        if let address = IPv4Address(host) {
            let bytes = address.rawValue
            switch (bytes[0], bytes[1]) {
            case (10, _), (127, _), (169, 254), (172, 16...31), (192, 168): return true
            default: return false
            }
        }
        if let address = IPv6Address(host.trimmingCharacters(in: CharacterSet(charactersIn: "[]"))) {
            let bytes = address.rawValue
            return address == .loopback || bytes[0] & 0xfe == 0xfc || (bytes[0] == 0xfe && bytes[1] & 0xc0 == 0x80)
        }
        return false
    }

    // HandshakeDelegate 将系统 WebSocket 握手结果交给 open。
    private final class HandshakeDelegate: NSObject, URLSessionWebSocketDelegate {
        let completion: AsyncThrowingStream<Void, any Error>.Continuation

        init(completion: AsyncThrowingStream<Void, any Error>.Continuation) {
            self.completion = completion
        }

        func urlSession(_ session: URLSession, webSocketTask: URLSessionWebSocketTask, didOpenWithProtocol protocol: String?) {
            completion.yield(())
            completion.finish()
        }

        func urlSession(_ session: URLSession, task: URLSessionTask, didCompleteWithError error: (any Error)?) {
            completion.finish(throwing: error ?? URLError(.networkConnectionLost))
        }

        func urlSession(
            _ session: URLSession,
            task: URLSessionTask,
            willPerformHTTPRedirection response: HTTPURLResponse,
            newRequest request: URLRequest,
            completionHandler: @escaping @Sendable (URLRequest?) -> Void
        ) {
            // 1. 握手和探测都不跟随重定向。
            completionHandler(nil)
        }
    }
}
