import Foundation
import RuntimeClient
import RuntimeProtocol
import Testing
import UIKit
@testable import OpenVaala

@MainActor @Suite(.timeLimit(.minutes(1)))
struct TerminalDisplayTests {
    @Test func realTerminalViewOnlyAnswersLiveDSR() async throws {
        let transport = ServerListFixtureTransport(host: "workspace-dsr.example.com", token: "fixture")
        let connection = RuntimeConnection(transport: transport)
        let canvas = TerminalCanvas()
        let session = TerminalSession(connection: connection, display: canvas)
        canvas.session = session
        let connect = Task { await connection.run() }
        let run = Task { await session.run(attaching: "dsr") }
        defer { run.cancel(); connect.cancel() }
        for _ in 0..<200 where session.phase != .running { try await Task.sleep(for: .milliseconds(10)) }
        try #require(session.phase == .running)
        #expect(await transport.terminalInputs.isEmpty)
        try await transport.sendTerminalFrame(.init(terminalID: "dsr", data: Data("\u{1B}[6n".utf8), nextCursor: 8, truncated: false, hasMore: false))
        for _ in 0..<200 where await transport.terminalInputs.isEmpty { try await Task.sleep(for: .milliseconds(10)) }
        await canvas.finishReplay()
        let inputs = await transport.terminalInputs
        #expect(inputs.count == 1)
        #expect(inputs.first.map { String(decoding: $0, as: UTF8.self) } == "\u{1B}[1;1R")
        run.cancel(); await run.value
        connect.cancel(); await connect.value
    }

    @Test(arguments: [10, 24]) func fontChangesPreserveTerminalBuffer(size: Int) async {
        let canvas = TerminalCanvas()
        canvas.view.frame = CGRect(x: 0, y: 0, width: 390, height: 500)
        canvas.view.updateFontSize(13)
        canvas.view.layoutIfNeeded()
        let columns = canvas.view.terminalInputStateSnapshot()?.dimensions.cols
        canvas.feed(Data("terminal output".utf8))
        canvas.resize(cols: 48, rows: 24)
        canvas.view.updateFontSize(size)
        #expect(canvas.view.font.pointSize == 13)
        await canvas.finishReplay()
        #expect(canvas.view.font.pointSize == CGFloat(size))
        #expect(canvas.view.terminalInputStateSnapshot()?.dimensions.cols != columns)
        #expect(canvas.view.visibleRowsText(0..<1) == ["terminal output"])
    }

    @Test func realTerminalViewParsesSplitUTF8AndANSIClear() async {
        let canvas = TerminalCanvas()
        canvas.resize(cols: 80, rows: 24)
        let bytes = Array("\u{1B}[32m终端\u{1B}[0m".utf8)
        canvas.feed(Data(bytes.prefix(6)))
        canvas.feed(Data(bytes.dropFirst(6)))
        await canvas.finishReplay()
        #expect(canvas.view.visibleRowsText(0..<1) == ["终端"])
        canvas.clear()
        #expect(canvas.view.visibleRowsText(0..<1) == [""])
    }
}
