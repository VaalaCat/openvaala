import Foundation
import RuntimeClient
import RuntimeProtocol
import Testing
@testable import OpenVaala

@MainActor @Suite(.timeLimit(.minutes(1)))
struct SideConversationTests {
    @Test(arguments: ["/btw", "/btw  下一步\n如何验证？ ", " /btw", "/BTW", "/btwx"])
    func parsesOnlyTheExactLeadingCommand(_ text: String) {
        let expected: String?
        switch text {
        case "/btw": expected = ""
        case "/btw  下一步\n如何验证？ ": expected = "下一步\n如何验证？"
        default: expected = nil
        }
        #expect(SideConversation.question(in: text) == expected)
    }

    @Test(arguments: ["下一步\n怎么检查？", "", "确认失败"])
    func scopeForkBoundaryAndCloseToTheSide(_ question: String) async throws {
        let host = "workspace-side-tests.example.com"
        let transport = ServerListFixtureTransport(host: host, token: "fixture")
        let connection = RuntimeConnection(transport: transport)
        let name = "side-tests.\(UUID())"
        let defaults = try #require(UserDefaults(suiteName: name))
        defer { defaults.removePersistentDomain(forName: name) }
        let source = Conversation(id: "same-id", executorSettings: .init(), rootSessionID: "root")
        let workspace = ConversationWorkspaceItems(route: .init(serverID: host, profileID: host, conversation: source, root: nil),
            connection: connection, defaults: defaults)
        let run = Task { await connection.run() }
        defer { run.cancel() }
        for _ in 0..<100 where await connection.status != .connected { try await Task.sleep(for: .milliseconds(10)) }
        if question == "确认失败" {
            await #expect(throws: RuntimeConnectionError.self) { try await workspace.openSideConversation(question: question, source: source) }
            #expect(workspace.sideConversations.isEmpty)
        } else {
            let sideID = try await workspace.openSideConversation(question: question, source: source)
            let entry = try #require(workspace.sideConversations.first)
            for _ in 0..<100 {
                if let screen = entry.screen, screen.state == .synced,
                    question.isEmpty || screen.items.contains(where: { $0.id == entry.description.boundaryItemID }) { break }
                try await Task.sleep(for: .milliseconds(10))
            }
            let items = try #require(entry.screen?.items)
            let start = SideConversation.firstVisibleIndex(in: items, boundary: entry.description.boundaryItemID)
            if question.isEmpty { #expect(start == nil) }
            else {
                let index = try #require(start)
                #expect(items[..<index].map(\.id) == ["side-inherited"])
                #expect(items[index].id == entry.description.boundaryItemID)
                #expect(entry.description.questionPreview == "下一步 怎么检查？")
            }
            await workspace.closeSideConversation(sideID)
            #expect(workspace.sideConversations.isEmpty)
        }
        var expected = ["conversation/fork:same-id", "conversation/appendContextItems:fixture-side"]
        if !question.isEmpty { expected.append("conversation/submitInput:fixture-side") }
        if question != "确认失败" { expected += ["conversation/interruptTurn:fixture-side", "session/unsubscribe:fixture-side", "conversation/unsubscribe:fixture-side"] }
        #expect(await transport.workspaceCalls == expected)
    }

    @Test(arguments: ["/btw 中文后续", "替换了整句话"])
    func keepsConcurrentEditsAndAttachments(_ edited: String) {
        let attachment = ComposerAttachment(name: "sample")
        var draft = ComposerDraft(text: edited, attachments: [attachment])
        draft.removeSideCommand("/btw 中文")
        #expect(draft.text == (edited.hasPrefix("/btw") ? "后续" : edited))
        #expect(draft.attachments.map(\.id) == [attachment.id])
    }
}
