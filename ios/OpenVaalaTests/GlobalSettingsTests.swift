import Foundation
import RuntimeClient
import RuntimeProtocol
import Testing
@testable import OpenVaala

@MainActor
struct GlobalSettingsTests {
    @Test func mcpIsScopedToTheOpenedMainConversation() {
        let connection = RuntimeConnection(transport: ServerListFixtureTransport(host: "settings.example.com", token: "fixture"))
        let server = SettingsServer(profileID: "selected", serverID: "server-a", connection: connection, connectedEpoch: UUID())
        for (profile, id, expected) in [("selected", "server-a", true), ("other", "server-a", false), ("selected", "server-b", false)] {
            let route = ConversationRoute(serverID: id, profileID: profile, conversationID: "sample", sessionID: "root", executorID: "local",
                title: "示例", workspaceExecutorID: "local", workspaceDirectory: nil)
            #expect((GlobalSettingsPage.conversationID(route, on: server) == "sample") == expected)
        }
        #expect(GlobalSettingsPage.conversationID(nil, on: server) == nil)
    }

    @Test(arguments: ["applied", "pending", "denied"]) func extensionReadsAndReloadOutcome(host: String) async throws {
        let fixture = ServerListFixtureTransport(host: "settings-\(host).example.com", token: "fixture")
        let connection = RuntimeConnection(transport: fixture)
        let run = Task { await connection.run() }
        defer { run.cancel() }
        for await event in await connection.events(for: .server) { if case .statusChanged(.connected) = event { break } }
        let hooks = try await connection.call(RuntimeMethods.hookList, .init())
        #expect(hooks.hooks?.count == 2)
        #expect(hooks.hooks?.compactMap { $0 }.map(\.sourcePath) == ["/fixture/settings.yaml"])
        let skills = try await connection.call(RuntimeMethods.skillList, .init(agentName: "default", executorSettings: .init()))
        let skill = try #require(skills?.first)
        let body = try await connection.call(RuntimeMethods.skillGet, .init(name: skill.name, agentName: "default", executorSettings: .init()))
        #expect(body.content == "# Settings fixture")
        do {
            let reply = try await connection.call(RuntimeMethods.configReload, .init())
            #expect(settingsReceipt(reply) == (host == "pending" ? "已保存，1 个对话空闲后应用" : "已应用"))
            #expect(host != "denied")
        } catch {
            #expect(host == "denied")
            #expect(settingsPermissionDenied(error))
        }
        run.cancel(); await run.value
    }
}
