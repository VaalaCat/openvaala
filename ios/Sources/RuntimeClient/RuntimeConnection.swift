import Foundation
import RuntimeProtocol

// NotificationScope 指定监听某个对话，或监听不属于任何对话的服务器通知。
public enum NotificationScope: Equatable, Sendable {
    case server
    case conversation(ConversationID)
}

// ConnectionEvent 由 RuntimeConnection 在连接状态变化或收到匹配的服务端通知时发出。
public enum ConnectionEvent: Sendable {
    case statusChanged(ConnectionStatus)
    case notification(ServerNotification)
}

public enum RuntimeConnectionError: LocalizedError, Equatable, Sendable {
    case notConnected
    // 请求已交给传输，但没有收到服务端回包；结果未确认。
    case unconfirmed(method: String)
    case invalidResponse(method: String)
    case rpc(method: String, code: Int, message: String, dataCode: String?)

    public var errorDescription: String? {
        switch self {
        case .notConnected: "服务器未连接"
        case .unconfirmed: "连接已断开，结果未确认"
        case .invalidResponse: "服务器返回了无效响应"
        case .rpc(_, _, let message, _): message
        }
    }
}

// RuntimeConnection 串行管理到一台 Runtime 的连接、请求及通知监听者。
public actor RuntimeConnection {
    public private(set) var status: ConnectionStatus = .disconnected
    public private(set) var serverID: String?

    private let transport: any RuntimeTransport
    private let clientInfo: ClientInfo
    private let handshakeTimeout: Duration?
    private let sleep: @Sendable (Duration) async throws -> Void
    private let now: @Sendable () -> ContinuousClock.Instant
    private let jitter: @Sendable () -> Double
    private var retryTimer: Task<Void, any Error>?
    private var heartbeatTimer: Task<Void, any Error>?
    private var lastSentAt = ContinuousClock.now
    private var outstandingWrites = 0
    private var heartbeatRequested = false
    private var heartbeatWriting = false
    private var heartbeatDeadline: ContinuousClock.Instant?
    private var heartbeatFailures = 0
    private var receivedFrames: UInt64 = 0
    private var isRunning = false
    private var nextRequestID: UInt64 = 1
    public private(set) var connectedEpoch: UUID?
    private var outbound: AsyncStream<OutgoingFrame>.Continuation?
    private var pendingCalls: [UInt64: PendingCall] = [:]
    private var listeners: [UUID: NotificationListener] = [:]

    public init(transport: any RuntimeTransport, clientInfo: ClientInfo = ClientInfo(name: "openvaala-ios")) {
        self.transport = transport
        self.clientInfo = clientInfo
        self.handshakeTimeout = nil
        self.sleep = { try await ContinuousClock().sleep(for: $0) }
        self.now = { .now }
        self.jitter = { Double.random(in: 0.5...1) }
    }

    init(transport: any RuntimeTransport, handshakeTimeout: Duration, sleep: @escaping @Sendable (Duration) async throws -> Void,
         now: @escaping @Sendable () -> ContinuousClock.Instant = { .now }, jitter: @escaping @Sendable () -> Double = { 1 }) {
        self.transport = transport
        self.clientInfo = ClientInfo(name: "openvaala-ios")
        self.handshakeTimeout = handshakeTimeout
        self.sleep = sleep
        self.now = now
        self.jitter = jitter
    }

    // run 握手并处理收发；断开后按退避重连，取消后等收发结束再返回。
    public func run() async {
        guard !isRunning else { return }
        isRunning = true
        defer {
            isRunning = false
            for listener in listeners.values { listener.events.finish() }
            listeners.removeAll()
        }
        let retryDelays: [Duration] = [.seconds(1), .seconds(2), .seconds(4), .seconds(8), .seconds(10)]
        var retryIndex = 0

        // 1. 初始化成功后开启唯一的读循环和写循环。
        publishStatus(.connecting)
        while !Task.isCancelled {
            do {
                let initialized = try await initialize()
                serverID = initialized.serverID
                retryIndex = 0
                try await exchangeFrames()
            } catch RuntimeTransportError.unauthorized where !Task.isCancelled {
                publishStatus(.unauthorized)
                return
            } catch RuntimeTransportError.untrustedTarget where !Task.isCancelled {
                publishStatus(.untrustedTarget)
                return
            } catch HandshakeError.incompatible where !Task.isCancelled {
                publishStatus(.incompatible)
                return
            } catch {
                if Task.isCancelled { break }
            }

            // 2. 普通断开后等待下一次尝试；仅在握手成功时重置退避。
            if Task.isCancelled { break }
            publishStatus(.reconnecting)
            let delay = retryDelays[retryIndex] * jitter()
            let timer = Task { [sleep] in try await sleep(delay) }
            retryTimer = timer
            await withTaskCancellationHandler { _ = await timer.result } onCancel: { timer.cancel() }
            retryTimer = nil
            retryIndex = min(retryIndex + 1, retryDelays.count - 1)
        }
        publishStatus(.disconnected)
    }

    // 跳过正在等待的重拨退避。
    public func reconnect() {
        // 1. 拨号和已连接期间没有退避计时器。
        retryTimer?.cancel()
    }

    // 回到前台时立即探测已建立的连接。
    public func wakeHeartbeat() {
        // 1. 已排队、正在写入或等待下行的探测合并成一次。
        guard outbound != nil, !heartbeatWriting, heartbeatDeadline == nil else { return }
        heartbeatRequested = true
        heartbeatTimer?.cancel()
    }

    // 发送一个已登记的方法，按请求编号等待该方法的类型化回包。
    public func call<P, R>(_ method: RPCMethod<P, R>, _ params: P, connectedEpoch expectedEpoch: UUID? = nil) async throws -> R
    where P: Codable & Sendable, R: Codable & Sendable {
        // 1. 连接初始化后才登记请求。
        guard let outbound, expectedEpoch == nil || expectedEpoch == connectedEpoch else { throw RuntimeConnectionError.notConnected }
        let id = nextRequestID
        nextRequestID += 1
        let json = try JSONEncoder().encode(RequestFrame(id: id, method: method.name, params: params))
        let reply = try await enqueue(OutgoingFrame(id: id, json: json), method: method.name, into: outbound)

        // 2. 按方法对应的 Swift Reply 读取原始响应。
        return try Self.decodeReply(R.self, from: reply, method: method.name)
    }

    // 发送没有线上请求编号的客户端通知。
    public func notify(_ notification: ClientNotification, connectedEpoch expectedEpoch: UUID? = nil) async throws {
        // 1. 写入与请求共用的队列，并等待写入完成。
        guard let outbound, expectedEpoch == nil || expectedEpoch == connectedEpoch else { throw RuntimeConnectionError.notConnected }
        let id = nextRequestID
        nextRequestID += 1
        let json = try JSONEncoder().encode(notification)
        _ = try await enqueue(OutgoingFrame(id: id, json: json), method: nil, into: outbound)
    }

    // 登记一条独立事件流；先交付当前连接状态，再按接收顺序交付后续事件。
    public func events(for scope: NotificationScope) -> AsyncStream<ConnectionEvent> {
        // 1. 为这个监听者建立不截断通知的流。
        let id = UUID()
        let (stream, events) = AsyncStream<ConnectionEvent>.makeStream()
        events.onTermination = { [weak self] _ in
            Task { await self?.removeListener(id) }
        }
        listeners[id] = NotificationListener(scope: scope, events: events)
        events.yield(.statusChanged(status))
        return stream
    }

    // 在传输总预算内打开连接并初始化，World 登录后沿用剩余期限。
    private func initialize() async throws -> InitializeResult {
        // 1. 用传输预算限制整个尝试，并在登录后限制 v6 初始化。
        let openingBudget = await transport.openingBudget
        return try await withHandshakeTimeout(handshakeTimeout ?? openingBudget) {
            try await self.transport.open()
            try Task.checkCancellation()
            guard let deadline = await self.transport.initializeDeadline else { return try await self.sendInitialize() }
            return try await self.withHandshakeTimeout(ContinuousClock.now.duration(to: deadline)) {
                try await self.sendInitialize()
            }
        }
    }

    // 返回首个握手结果；超时或取消立即关闭传输。
    private func withHandshakeTimeout(_ budget: Duration, operation: @escaping @Sendable () async throws -> InitializeResult) async throws -> InitializeResult {
        // 1. 先结束传输，再等收发和计时任务退出。
        guard budget > .zero else { await transport.close(); throw HandshakeError.timedOut }
        return try await withThrowingTaskGroup(of: InitializeResult.self) { tasks in
            tasks.addTask(operation: operation)
            tasks.addTask { [sleep] in
                try await sleep(budget)
                throw HandshakeError.timedOut
            }
            do {
                guard let initialized = try await tasks.next() else { throw CancellationError() }
                try Task.checkCancellation()
                tasks.cancelAll()
                return initialized
            } catch {
                tasks.cancelAll()
                await transport.close()
                throw error
            }
        }
    }

    // 发送 initialize 并校验回复的编号及协议版本。
    private func sendInitialize() async throws -> InitializeResult {
        // 1. 发出版本与客户端资料；仅匹配本次 initialize 的回复。
        try Task.checkCancellation()
        let id = nextRequestID
        nextRequestID += 1
        let method = RuntimeMethods.initialize.name
        let params = InitializeParams(clientInfo: clientInfo, protocolVersion: runtimeProtocolVersion)
        try await transport.sendJSON(JSONEncoder().encode(RequestFrame(id: id, method: method, params: params)))
        while !Task.isCancelled {
            let frame = try await transport.receiveJSON()
            guard let header = try? JSONDecoder().decode(FrameHeader.self, from: frame), header.id == id else { continue }
            let initialized: InitializeResult
            do {
                initialized = try Self.decodeReply(InitializeResult.self, from: frame, method: method)
            } catch RuntimeConnectionError.rpc(_, -32600, _, _) {
                throw HandshakeError.incompatible
            }
            guard initialized.protocolVersion == runtimeProtocolVersion else { throw HandshakeError.incompatible }
            return initialized
        }
        throw CancellationError()
    }

    // 并行运行读、写、心跳；任一退出就结算本代请求并关闭传输。
    private func exchangeFrames() async throws {
        // 1. 建立本次发送队列，再对外宣布已连接。
        let (frames, queue) = AsyncStream<OutgoingFrame>.makeStream()
        let (sent, heartbeatSent) = AsyncStream<Void>.makeStream()
        lastSentAt = now()
        heartbeatDeadline = nil
        heartbeatRequested = false
        heartbeatWriting = false
        heartbeatFailures = 0
        outstandingWrites = 0
        outbound = queue
        connectedEpoch = UUID()
        publishStatus(.connected)
        try await withThrowingTaskGroup(of: Void.self) { tasks in
            tasks.addTask { try await self.readFrames() }
            tasks.addTask { try await self.writeFrames(frames, heartbeatSent: heartbeatSent) }
            tasks.addTask { try await self.heartbeat(sent: sent) }
            let completion: Result<Void?, any Error>
            do { completion = .success(try await tasks.next()) }
            catch { completion = .failure(error) }

            // 2. 停止收发；先切断本次队列，再结束 pending 并等待任务退出。
            outbound = nil
            connectedEpoch = nil
            queue.finish()
            heartbeatSent.finish()
            failPendingCalls()
            await transport.close()
            tasks.cancelAll()
            _ = try completion.get()
        }
    }

    // 按上行空闲时间探活，连续两次有效超时后断开。
    private func heartbeat(sent: AsyncStream<Void>) async throws {
        var writes = sent.makeAsyncIterator()
        while !Task.isCancelled, let outbound {
            // 1. 下行不推迟上行保活，业务写入后按实际写完时间重算。
            let instant = now()
            let deadline = heartbeatDeadline ?? (lastSentAt + .seconds(15))
            if !heartbeatRequested, instant < deadline {
                let timer = Task { [sleep] in try await sleep(instant.duration(to: deadline)) }
                heartbeatTimer = timer
                await withTaskCancellationHandler { _ = await timer.result } onCancel: { timer.cancel() }
                heartbeatTimer = nil
                continue
            }

            // 2. 写入积压或挂起后的迟到不计失败；首次有效超时直接复探。
            if let deadline = heartbeatDeadline {
                heartbeatDeadline = nil
                if outstandingWrites > 0 || deadline.duration(to: instant) >= .seconds(2) { continue }
                heartbeatFailures += 1
                if heartbeatFailures == 2 { throw URLError(.networkConnectionLost) }
            }

            // 3. 只等写循环交付探测，不登记等待指定响应的 RPC。
            heartbeatRequested = false
            heartbeatWriting = true
            let id = nextRequestID
            nextRequestID += 1
            let json = try JSONEncoder().encode(RequestFrame(id: id, method: RuntimeMethods.serverPing.name, params: EmptyParams()))
            outbound.yield(OutgoingFrame(id: id, json: json, isHeartbeat: true))
            guard await writes.next() != nil else { return }
        }
    }

    // 按到达顺序处理响应和通知。
    private func readFrames() async throws {
        while !Task.isCancelled {
            // 1. 按请求编号交付原始响应；已取消或过期的编号不再交付。
            let json = try await transport.receiveJSON()
            guard !Task.isCancelled, outbound != nil else { return }
            receivedFrames &+= 1
            heartbeatFailures = 0
            if heartbeatDeadline != nil {
                heartbeatDeadline = nil
                heartbeatTimer?.cancel()
            }
            guard let header = try? JSONDecoder().decode(FrameHeader.self, from: json) else { continue }
            if let id = header.id {
                if let pending = pendingCalls[id], pending.method != nil, pending.hasStartedSending {
                    pendingCalls.removeValue(forKey: id)
                    pending.reply.resume(returning: json)
                }
                continue
            }

            // 2. 同一条通知发给每个匹配范围的监听者。
            guard header.method != nil,
                  let notification = try? JSONDecoder().decode(ServerNotification.self, from: json) else { continue }
            let scope = header.target.map { NotificationScope.conversation($0.conversationID) } ?? .server
            for listener in listeners.values where listener.scope == scope {
                listener.events.yield(.notification(notification))
            }
        }
    }

    // 依次发送请求和通知，并区分已交给传输与尚未发送的请求。
    private func writeFrames(_ frames: AsyncStream<OutgoingFrame>, heartbeatSent: AsyncStream<Void>.Continuation) async throws {
        for await frame in frames {
            // 1. 跳过发送前已取消的请求；断开时，已经开始发送的请求结果未确认。
            try Task.checkCancellation()
            guard outbound != nil else { return }
            if !frame.isHeartbeat {
                guard pendingCalls[frame.id] != nil else { outstandingWrites -= 1; continue }
                pendingCalls[frame.id]?.hasStartedSending = true
            }
            let beforeWrite = receivedFrames
            try await transport.sendJSON(frame.json)
            lastSentAt = now()

            // 2. 探测在写入期间收到下行就已成功，否则从写完起等待十秒。
            if frame.isHeartbeat {
                heartbeatWriting = false
                if beforeWrite == receivedFrames { heartbeatDeadline = lastSentAt + .seconds(10) }
                heartbeatSent.yield(())
                continue
            }
            outstandingWrites -= 1
            if pendingCalls[frame.id]?.method == nil {
                pendingCalls.removeValue(forKey: frame.id)?.reply.resume(returning: Data())
            }
        }
    }

    // 记录等待者后排队发送；调用方取消时移除这次等待。
    private func enqueue(_ frame: OutgoingFrame, method: String?, into queue: AsyncStream<OutgoingFrame>.Continuation) async throws -> Data {
        // 1. 同步登记请求并入队，或在取消时将它从等待表移除。
        try await withTaskCancellationHandler {
            try Task.checkCancellation()
            return try await withCheckedThrowingContinuation { reply in
                guard case .enqueued = queue.yield(frame) else {
                    reply.resume(throwing: RuntimeConnectionError.notConnected)
                    return
                }
                outstandingWrites += 1
                pendingCalls[frame.id] = PendingCall(method: method, reply: reply)
            }
        } onCancel: {
            Task { await self.cancelCall(frame.id) }
        }
    }

    private func cancelCall(_ id: UInt64) {
        pendingCalls.removeValue(forKey: id)?.reply.resume(throwing: CancellationError())
    }

    private func failPendingCalls() {
        // 1. 已开始发送的 RPC 返回结果未确认，其余直接返回未连接。
        for pending in pendingCalls.values {
            if let method = pending.method, pending.hasStartedSending {
                pending.reply.resume(throwing: RuntimeConnectionError.unconfirmed(method: method))
            } else {
                pending.reply.resume(throwing: RuntimeConnectionError.notConnected)
            }
        }
        pendingCalls.removeAll()
    }

    private func publishStatus(_ newStatus: ConnectionStatus) {
        guard status != newStatus else { return }
        status = newStatus
        for listener in listeners.values { listener.events.yield(.statusChanged(newStatus)) }
    }

    private func removeListener(_ id: UUID) {
        listeners.removeValue(forKey: id)
    }

    // 读取响应中的业务错误或类型化结果，结果缺键时返回无效响应。
    private static func decodeReply<R: Decodable>(_ type: R.Type, from frame: Data, method: String) throws -> R {
        // 1. 直接解码完整原始响应，保留 reply 的整数精度和显式 null。
        let reply: ReplyFrame<R>
        do { reply = try JSONDecoder().decode(ReplyFrame<R>.self, from: frame) }
        catch { throw RuntimeConnectionError.invalidResponse(method: method) }
        if let error = reply.error {
            throw RuntimeConnectionError.rpc(method: method, code: error.code, message: error.message, dataCode: error.data?.code)
        }
        guard let result = reply.result else { throw RuntimeConnectionError.invalidResponse(method: method) }
        return result
    }

    private struct NotificationListener {
        let scope: NotificationScope
        let events: AsyncStream<ConnectionEvent>.Continuation
    }

    private struct OutgoingFrame: Sendable {
        let id: UInt64
        let json: Data
        var isHeartbeat = false
    }

    private struct PendingCall {
        let method: String?
        let reply: CheckedContinuation<Data, any Error>
        var hasStartedSending = false
    }

    private enum HandshakeError: Error {
        case timedOut
        case incompatible
    }

    private struct RequestFrame<P: Encodable>: Encodable {
        let id: UInt64
        let method: String
        let params: P
    }

    private struct ReplyFrame<R: Decodable>: Decodable {
        let result: R?
        let error: JSONRPCError?

        private enum CodingKeys: String, CodingKey { case result, error }

        init(from decoder: Decoder) throws {
            let fields = try decoder.container(keyedBy: CodingKeys.self)
            error = try fields.decodeIfPresent(JSONRPCError.self, forKey: .error)
            result = error == nil && fields.contains(.result) ? try fields.decode(R.self, forKey: .result) : nil
        }
    }

    private struct FrameHeader: Decodable {
        let id: UInt64?
        let method: String?
        let target: ConversationTarget?

        private enum CodingKeys: String, CodingKey { case id, method, params }

        init(from decoder: Decoder) throws {
            let fields = try decoder.container(keyedBy: CodingKeys.self)
            id = try? fields.decode(UInt64.self, forKey: .id)
            method = try fields.decodeIfPresent(String.self, forKey: .method)
            target = method == nil ? nil : try? fields.decode(ConversationTarget.self, forKey: .params)
        }

        struct ConversationTarget: Decodable {
            let conversationID: ConversationID
            enum CodingKeys: String, CodingKey { case conversationID = "conversation_id" }
        }
    }
}
