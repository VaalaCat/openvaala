import RuntimeClient
import RuntimeProtocol
import Testing
@testable import OpenVaala

@MainActor @Suite(.timeLimit(.minutes(1)))
struct AgentSettingsTests {
    @Test(arguments: [false, true]) func completeDefinitionRoundTrips(acp: Bool) async throws {
        let transport = ServerListFixtureTransport(host: "settings-agent.example.com", token: "fixture")
        let connection = RuntimeConnection(transport: transport)
        let run = Task { await connection.run() }
        defer { run.cancel() }
        for await event in await connection.events(for: .server) { if case .statusChanged(.connected) = event { break } }
        let epoch = try #require(await connection.connectedEpoch)
        let name = "sample"
        var draft: AgentSettingsDraft
        if acp {
            let catalog = try await connection.call(RuntimeMethods.catalogAgentsList, .init(), connectedEpoch: epoch)
            guard let preset = catalog.presets?.first else { Issue.record("预设未返回"); return }
            draft = .init(preset: preset)
            draft.definition.maxSteps = 2
            draft.definition.acp?.paramOverwrite = ["session/load": nil]
            draft.environmentReplacements["SAMPLE"] = "stub-replacement"
        } else {
            draft = .init(.init(name: name, description: "说明", instructions: "Answer questions", model: .init(provider: "fixture", model: "model"), tools: [], codeMode: false, acp: .init(command: "fixture")))
        }
        #expect(!draft.canSave(existing: false, names: [name]))
        #expect(draft.canSave(existing: false, names: ["default"]))
        let acknowledgment = try await connection.call(RuntimeMethods.agentSet, .init(definition: draft.requestDefinition), connectedEpoch: epoch)
        #expect(settingsReceipt(acknowledgment) == "已保存，1 个对话空闲后应用")
        let agents = try await connection.call(RuntimeMethods.agentList, .init(), connectedEpoch: epoch)
        #expect(agents.agents?.contains { $0.name == name && $0.type == (acp ? .acp : .native) } == true)
        let loaded = try await connection.call(RuntimeMethods.agentGet, .init(name: name), connectedEpoch: epoch)
        if acp {
            let envMatches = loaded.acp?.env?["SAMPLE"] == "stub-replacement"
            let argsMatch = loaded.acp?.args == ["one item", ""]
            #expect(envMatches)
            #expect(argsMatch)
            #expect(loaded.maxSteps == nil)
            #expect(loaded.acp?.paramOverwrite?.keys.contains("session/load") == true)
            #expect(loaded.acp?.ephemeralParamOverwrite?["session/new"]??["nested"] == .object(["flag": .bool(true)]))
        } else {
            let noExternalCommand = loaded.acp == nil
            #expect(noExternalCommand)
            #expect(loaded.tools == [])
            #expect(loaded.skills == nil)
            #expect(loaded.codeMode == false)
            #expect(loaded.model?.model == "model")
        }
        let base = try await connection.call(RuntimeMethods.agentGet, .init(name: "default"), connectedEpoch: epoch)
        #expect(AgentSettingsDraft(base).canSave(existing: true, names: ["default"]))
        _ = try await connection.call(RuntimeMethods.agentDelete, .init(name: name), connectedEpoch: epoch)
        let remaining = try await connection.call(RuntimeMethods.agentList, .init(), connectedEpoch: epoch)
        #expect(remaining.agents?.map(\.name) == ["default"])
        run.cancel(); await run.value
    }
}
