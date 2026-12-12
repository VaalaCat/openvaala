import Foundation
import RuntimeProtocol
import Testing
@testable import RuntimeClient

@MainActor @Suite(.timeLimit(.minutes(1)))
struct TerminalSessionTests {
    @Test(arguments: [false, true])
    func replayAndReconnectKeepByteCursorAndOrderedInput(truncated: Bool) async throws {
        let harness = ConnectionHarness()
        var sent = harness.transport.sent.makeAsyncIterator()
        var sleeps = harness.clock.sleeps.makeAsyncIterator()
        let display = TerminalTestDisplay()
        let terminal = TerminalSession(connection: harness.connection, display: display)
        display.onFeed = { terminal.sendInput(Data([0x03])) }
        let connectionTask = Task { await harness.connection.run() }
        let terminalTask = Task { await terminal.run(attaching: "attached") }
        defer { terminalTask.cancel(); connectionTask.cancel(); display.onFeed = nil }
        try await harness.reply(to: try #require(await sent.next()), with: harness.identity)
        let attach = try #require(await sent.next())
        #expect(attach["method"] == .string("terminal/attach"))
        #expect(attach.params?["cursor"] == .integer(0))
        let location = TerminalAttachResult(executorID: "local", directory: "/workspace", rows: 24, cols: 80)
        try await harness.reply(to: attach, with: location)
        let cursor: UInt64 = 9_007_199_254_740_995
        try await harness.transport.receive(ServerNotification.terminalOutput(.init(terminalID: "other", data: Data([0]), nextCursor: 1, truncated: false, hasMore: false)))
        try await harness.transport.receive(ServerNotification.terminalOutput(.init(terminalID: "attached", data: Data([0xFF, 0xE4]), nextCursor: cursor, truncated: false, hasMore: true)))
        for _ in 0..<100 where terminal.nextCursor != cursor { try await Task.sleep(for: .milliseconds(10)) }
        #expect(terminal.nextCursor == cursor)
        terminal.sendInput(Data([0x04]))
        terminal.fit(rows: 40, cols: 52)
        await harness.transport.drop()
        let retry = try await nextSleep(handshake: false, from: &sleeps)
        await harness.clock.advance(retry)
        let initialize = try #require(await sent.next())
        #expect(initialize["method"] == .string("initialize"))
        try await harness.reply(to: initialize, with: harness.identity)
        let reattach = try #require(await sent.next())
        #expect(reattach["method"] == .string("terminal/attach"))
        #expect(reattach.params?["cursor"] == .integer(Int64(cursor)))
        try await harness.reply(to: reattach, with: location)
        try await harness.transport.receive(ServerNotification.terminalOutput(.init(terminalID: "attached", data: Data([0xB8, 0xAD]), nextCursor: cursor + 2, truncated: truncated, hasMore: true)))
        try await harness.transport.receive(ServerNotification.terminalOutput(.init(terminalID: "attached", nextCursor: cursor + 2, truncated: false, hasMore: false)))
        let resize = try #require(await sent.next())
        #expect(resize["method"] == .string("terminal/resize"))
        #expect(resize.params?["rows"] == .integer(40))
        #expect(resize["id"] == nil)
        #expect(terminal.phase == .running)
        #expect(display.replays == 1)
        #expect(display.clears == (truncated ? 1 : 0))
        #expect(terminal.truncationCount == (truncated ? 1 : 0))
        terminal.sendInput(Data([0x41]))
        terminal.sendInput(Data([0x42]))
        try await harness.transport.receive(ServerNotification.terminalOutput(.init(terminalID: "attached", data: Data([0x43]), nextCursor: cursor + 3, truncated: false, hasMore: false)))
        for byte: UInt8 in [0x41, 0x42, 0x03] {
            let input = try #require(await sent.next())
            #expect(input["method"] == .string("terminal/input"))
            #expect(input["id"] == nil)
            #expect(input.params?["data"] == .string(Data([byte]).base64EncodedString()))
        }
        display.onFeed = nil
        try await harness.transport.receive(ServerNotification.terminalOutput(.init(terminalID: "attached", data: Data([0x44]), nextCursor: cursor + 4, truncated: false, hasMore: false)))
        try await harness.transport.receive(ServerNotification.terminalExited(.init(terminalID: "attached", exitCode: 7)))
        await terminalTask.value
        #expect(display.bytes == Data(truncated ? [0xB8, 0xAD, 0x43, 0x44] : [0xFF, 0xE4, 0xB8, 0xAD, 0x43, 0x44]))
        #expect(terminal.phase == .exited)
        #expect(terminal.exitCode == 7)
        #expect(terminal.nextCursor == cursor + 4)
    }

    @Test(arguments: [false, true])
    func openingCloseTargetsOnlyConfirmedTerminal(disconnectFirst: Bool) async throws {
        let harness = ConnectionHarness()
        var sent = harness.transport.sent.makeAsyncIterator()
        let terminal = TerminalSession(connection: harness.connection, display: TerminalTestDisplay())
        let connectionTask = Task { await harness.connection.run() }
        let terminalTask = Task { await terminal.run(open: .init(executorID: "local", directory: "", rows: 24, cols: 80)) }
        defer { terminalTask.cancel(); connectionTask.cancel() }
        try await harness.reply(to: try #require(await sent.next()), with: harness.identity)
        let open = try #require(await sent.next())
        #expect(open["method"] == .string("terminal/open"))
        if disconnectFirst {
            await harness.transport.drop()
            await terminalTask.value
            #expect(terminal.terminalID == nil)
            #expect(terminal.errorMessage == RuntimeConnectionError.unconfirmed(method: "terminal/open").localizedDescription)
        } else {
            let closeTask = Task { try await terminal.close() }
            defer { closeTask.cancel() }
            try await harness.reply(to: open, with: TerminalOpenResult(terminalID: "opened", executorID: "local", directory: "/work"))
            let close = try #require(await sent.next())
            #expect(close["method"] == .string("terminal/close"))
            #expect(close.params?["terminal_id"] == .string("opened"))
            try await harness.reply(to: close, with: EmptyResult())
            try await closeTask.value
            try await harness.transport.receive(ServerNotification.terminalExited(.init(terminalID: "opened", exitCode: 0)))
            await terminalTask.value
            #expect(terminal.terminalID == "opened")
        }
    }
}

@MainActor private final class TerminalTestDisplay: TerminalDisplay {
    var bytes = Data()
    var clears = 0
    var replays = 0
    var onFeed: (() -> Void)?
    func feed(_ bytes: Data) { self.bytes.append(bytes); onFeed?() }
    func clear() { bytes.removeAll(); clears += 1 }
    func resize(cols: Int, rows: Int) {}
    func finishReplay() async { replays += 1; onFeed?() }
}
