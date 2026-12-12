import Foundation
import Observation
import RuntimeProtocol

// TerminalDisplay 接收 PTY 字节和行列，并等待回放触发的输入回调执行完毕。
@MainActor public protocol TerminalDisplay: AnyObject {
    func feed(_ bytes: Data)
    func clear()
    func resize(cols: Int, rows: Int)
    func finishReplay() async
}

// TerminalSession 管理同一个终端画面及其远端接入。
@MainActor @Observable public final class TerminalSession {
    public enum Phase: Equatable, Sendable {
        case opening, replaying, running, reconnecting, exited
    }

    public private(set) var terminalID: String?
    public private(set) var executorID: String?
    public private(set) var directory: String?
    public private(set) var phase: Phase = .opening
    public private(set) var exitCode: Int?
    public private(set) var errorMessage: String?
    public private(set) var truncationCount = 0
    public private(set) var nextCursor: UInt64 = 0

    private let connection: RuntimeConnection
    private let display: any TerminalDisplay
    private var started = false
    private var epoch: UUID?
    private var serverID: String?
    private var visibleSize: Size?
    private var sentSize: Size?
    private var wasTruncatedDuringReplay = false
    private var closeWhileOpening: CheckedContinuation<Void, any Error>?
    private var isOpeningRequest = false
    @ObservationIgnored private var outbound: AsyncStream<ClientNotification>.Continuation?
    @ObservationIgnored private var writer: Task<Void, Never>?
    @ObservationIgnored private var redraw: Task<Void, Never>?

    private struct Size: Equatable {
        let rows: UInt16
        let cols: UInt16
    }

    public init(connection: RuntimeConnection, display: any TerminalDisplay) {
        self.connection = connection
        self.display = display
    }

    // 新开终端一次，随后在同一画面接收输出并重连接入。
    public func run(open params: TerminalOpenParams) async {
        // 1. 用初始工作目录和行列打开终端。
        await runTerminal(opening: params, attaching: nil)
    }

    // 接入已有终端，从新画面的起点接收输出。
    public func run(attaching terminalID: String) async {
        // 1. 不新建进程，仅接入指定的终端 ID。
        await runTerminal(opening: nil, attaching: terminalID)
    }

    // 按按键及自动应答的到达顺序发送字节。
    public func sendInput(_ data: Data) {
        // 1. 只接受已完成回放的当前接入产生的字节。
        guard phase == .running, let terminalID, !data.isEmpty else { return }
        outbound?.yield(.terminalInput(.init(terminalID: terminalID, data: data)))
    }

    // 记录真实可见的行列；回放结束后补发可见尺寸。
    public func fit(rows: UInt16, cols: UInt16) {
        // 1. 只记录正尺寸，在已接入时向 PTY 发送变化。
        guard rows > 0, cols > 0 else { return }
        let size = Size(rows: rows, cols: cols)
        visibleSize = size
        if phase == .running { sendSize(size) }
    }

    // 停止替该页面改变 PTY 的行列。
    public func hide() {
        // 1. 保留最后一次已送尺寸，清掉当前的可见尺寸。
        visibleSize = nil
    }

    // 请求服务端清屏，收到清屏帧后由画面自己绘制。
    public func reset() async throws {
        // 1. 重置当前终端，并在接入仍有效时促使 shell 重画。
        guard phase == .running, let terminalID, let epoch else { throw RuntimeConnectionError.notConnected }
        _ = try await connection.call(RuntimeMethods.terminalReset, TerminalParams(terminalID: terminalID), connectedEpoch: epoch)
        if self.epoch == epoch { nudgeRedraw() }
    }

    // 显式关闭终端；已发送 open 时等回执给出终端 ID。
    public func close() async throws {
        // 1. 等正在确认的终端，或直接关闭已有的终端 ID。
        if phase == .exited, terminalID != nil { return }
        if let terminalID, let epoch {
            _ = try await connection.call(RuntimeMethods.terminalClose, TerminalParams(terminalID: terminalID), connectedEpoch: epoch)
        } else if isOpeningRequest, closeWhileOpening == nil {
            try await withCheckedThrowingContinuation { closeWhileOpening = $0 }
        } else if !isOpeningRequest, terminalID == nil, phase == .opening {
            started = true
            phase = .exited
        } else {
            throw RuntimeConnectionError.notConnected
        }
    }

    // 按连接状态接入，并顺序处理输出和退出通知。
    private func runTerminal(opening: TerminalOpenParams?, attaching: String?) async {
        guard !started else { return }
        started = true
        terminalID = attaching
        executorID = opening?.executorID
        directory = opening?.directory
        // 1. 在请求之前开始缓冲通知，先应用回执，再按序交付终端输出。
        let events = await connection.events(for: .server)
        eventLoop: for await event in events {
            if Task.isCancelled { break }
            switch event {
            case .statusChanged(.connected):
                guard let connectedEpoch = await connection.connectedEpoch else { continue }
                let connectedServer = await connection.serverID
                if let serverID, serverID != connectedServer {
                    errorMessage = "服务器已更换，无法接回终端"
                    break eventLoop
                }
                if epoch == connectedEpoch { continue }
                serverID = connectedServer
                epoch = connectedEpoch
                phase = terminalID == nil ? .opening : .replaying
                do {
                    if let terminalID {
                        let result = try await connection.call(RuntimeMethods.terminalAttach,
                            TerminalAttachParams(terminalID: terminalID, cursor: nextCursor), connectedEpoch: connectedEpoch)
                        guard !Task.isCancelled else { break eventLoop }
                        executorID = result.executorID
                        directory = result.directory
                        sentSize = Size(rows: result.rows, cols: result.cols)
                        display.resize(cols: Int(result.cols), rows: Int(result.rows))
                    } else if var params = opening {
                        if let visibleSize { params.rows = visibleSize.rows; params.cols = visibleSize.cols }
                        isOpeningRequest = true
                        let result = try await connection.call(RuntimeMethods.terminalOpen, params, connectedEpoch: connectedEpoch)
                        isOpeningRequest = false
                        terminalID = result.terminalID
                        executorID = result.executorID
                        directory = result.directory
                        sentSize = Size(rows: params.rows, cols: params.cols)
                        if let closeWhileOpening {
                            self.closeWhileOpening = nil
                            do { try await close(); closeWhileOpening.resume() }
                            catch { closeWhileOpening.resume(throwing: error) }
                        }
                        guard !Task.isCancelled else { break eventLoop }
                        phase = .replaying
                        display.resize(cols: Int(params.cols), rows: Int(params.rows))
                    }
                } catch {
                    isOpeningRequest = false
                    closeWhileOpening?.resume(throwing: error)
                    closeWhileOpening = nil
                    if Task.isCancelled { break eventLoop }
                    if let rpc = error as? RuntimeConnectionError {
                        switch rpc {
                        case .notConnected where terminalID != nil, .unconfirmed where terminalID != nil:
                            phase = .reconnecting
                            continue
                        case .rpc(_, -32004, _, _): errorMessage = "终端已结束"
                        default: errorMessage = rpc.localizedDescription
                        }
                    } else { errorMessage = error.localizedDescription }
                    break eventLoop
                }
            case .statusChanged(.connecting), .statusChanged(.reconnecting), .statusChanged(.disconnected):
                if epoch != nil || terminalID != nil { phase = .reconnecting }
                epoch = nil
                await stopSending()
            case .statusChanged:
                errorMessage = "无法连接服务器"
                break eventLoop
            case .notification(.terminalOutput(let output)) where output.terminalID == terminalID:
                guard phase == .replaying || phase == .running else { continue }
                // 2. 交付完整帧后保存字节位置；截断时清 screen 并保留提示。
                if output.truncated {
                    display.clear()
                    truncationCount += 1
                    if phase == .replaying { wasTruncatedDuringReplay = true }
                }
                if let data = output.data, !data.isEmpty { display.feed(data) }
                nextCursor = output.nextCursor
                if phase == .replaying, !output.hasMore, let epoch {
                    await display.finishReplay()
                    guard !Task.isCancelled else { break eventLoop }
                    guard await connection.connectedEpoch == epoch else { continue }
                    startSending(epoch)
                    phase = .running
                    if let visibleSize {
                        if wasTruncatedDuringReplay, visibleSize == sentSize { nudgeRedraw() }
                        else { sendSize(visibleSize) }
                    }
                    wasTruncatedDuringReplay = false
                } else if phase == .running, output.truncated {
                    nudgeRedraw()
                }
            case .notification(.terminalExited(let exited)) where exited.terminalID == terminalID:
                // 3. 末帧先交付，再保留退出原因。
                exitCode = exited.exitCode
                errorMessage = exited.error
                break eventLoop
            default: break
            }
        }
        epoch = nil
        if !Task.isCancelled { phase = .exited }
        await stopSending()
    }

    // 启动本次接入唯一的有序通知发送任务。
    private func startSending(_ epoch: UUID) {
        // 1. 接入变化时关闭这一条流；已接受但没有送出的字节不重试。
        let (notifications, queue) = AsyncStream<ClientNotification>.makeStream()
        outbound = queue
        writer = Task { [connection] in
            for await notification in notifications {
                do { try await connection.notify(notification, connectedEpoch: epoch) }
                catch { queue.finish(); return }
            }
        }
    }

    private func stopSending() async {
        outbound?.finish()
        outbound = nil
        writer?.cancel()
        redraw?.cancel()
        await writer?.value
        await redraw?.value
        writer = nil
        redraw = nil
    }

    private func sendSize(_ size: Size) {
        guard size != sentSize, let terminalID, let outbound else { return }
        sentSize = size
        outbound.yield(.terminalResize(.init(terminalID: terminalID, rows: size.rows, cols: size.cols)))
    }

    // 临时改变一行，再恢复为页面此时的真实尺寸。
    private func nudgeRedraw() {
        // 1. 隐藏页面不发送尺寸，只在可见时触发重画。
        guard phase == .running, let visibleSize else { return }
        redraw?.cancel()
        sendSize(Size(rows: max(1, visibleSize.rows - 1), cols: visibleSize.cols))
        redraw = Task {
            do { try await Task.sleep(for: .milliseconds(100)) } catch { return }
            if phase == .running, let visibleSize = self.visibleSize { sendSize(visibleSize) }
        }
    }
}
