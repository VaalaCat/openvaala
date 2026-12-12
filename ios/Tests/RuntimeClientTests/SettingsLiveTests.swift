import Foundation
import RuntimeClient
import RuntimeProtocol
import Testing

@MainActor @Suite(.timeLimit(.minutes(2)))
struct SettingsLiveTests {
    nonisolated static var enabled: Bool {
        ["OPENVAALA_SETTINGS_LIVE_URL", "OPENVAALA_SETTINGS_TOKEN_FILE", "OPENVAALA_SETTINGS_LAB_ID"].contains { ProcessInfo.processInfo.environment[$0] != nil }
    }

    @Test(.enabled(if: Self.enabled)) func settingsWriteRoundTrip() async throws {
        let lab = try Lab()
        let connection = try lab.connect()
        let reader = try lab.connect()
        let run = Task { await connection.run() }
        let readRun = Task { await reader.run() }
        defer { run.cancel(); readRun.cancel() }
        let epoch = try await lab.verify(connection)
        let readerEpoch = try await lab.verify(reader)
        let id = "settings-" + UUID().uuidString.lowercased()
        let key = UUID().uuidString
        var config = ProviderConfig(id: id, protocol: "openai_chat", baseURL: "https://settings.example.invalid", apiKey: key, models: ["one": nil, "two": nil])
        do {
            let result = try await connection.call(RuntimeMethods.providerSet, .init(provider: config, defaultModel: id + "/one"), connectedEpoch: epoch)
            #expect(result.pendingConversationIDs?.isEmpty != false)
            let list = try await reader.call(RuntimeMethods.providerList, .init(), connectedEpoch: readerEpoch)
            guard let original = list.providers?.first(where: { $0.id == id }) else { throw LabError.missingDefinition }
            let credentialPreserved = original.apiKey == key
            #expect(credentialPreserved)
            config = original
            config.models?.updateValue(.init(displayName: "Two"), forKey: "two")
            _ = try await connection.call(RuntimeMethods.providerSet, .init(provider: config), connectedEpoch: epoch)
            _ = try await connection.call(RuntimeMethods.configSetDefaultModel, .init(model: id + "/two"), connectedEpoch: epoch)
            let updated = try await reader.call(RuntimeMethods.providerList, .init(), connectedEpoch: readerEpoch)
            #expect(updated.defaultModel == id + "/two")
            let updatedCredentialPreserved = updated.providers?.first(where: { $0.id == id })?.apiKey == key
            #expect(updatedCredentialPreserved)
            _ = try await connection.call(RuntimeMethods.agentSet, .init(definition: .init(name: id, type: .native,
                description: "Settings test", instructions: "Answer concisely.")), connectedEpoch: epoch)
            let agent = try await reader.call(RuntimeMethods.agentGet, .init(name: id), connectedEpoch: readerEpoch)
            #expect(agent.instructions == "Answer concisely.")
            let agents = try await reader.call(RuntimeMethods.agentList, .init(), connectedEpoch: readerEpoch)
            #expect(agents.agents?.contains { $0.name == id } == true)
            let hosts = try await reader.call(RuntimeMethods.executorSshConfigHosts, .init(), connectedEpoch: readerEpoch)
            guard let host = hosts.hosts?.first(where: { $0.alias == "wave-b-ssh" }) else { throw LabError.missingDefinition }
            let ssh = SSHExecutorConfig(address: host.address, identityFile: host.identityFile)
            let work = try lab.workDirectory()
            _ = try await connection.call(RuntimeMethods.executorSet, .init(executor: .init(id: id, kind: .ssh, description: "Settings test",
                workspaceDirectory: work + "/link", ssh: ssh)), connectedEpoch: epoch)
            let files = try await reader.call(RuntimeMethods.executorConfigList, .init(), connectedEpoch: readerEpoch)
            #expect(files.executors?.first(where: { $0.id == id })?.kind == .ssh)
            let tested = try await connection.call(RuntimeMethods.executorTest, .init(ssh: ssh, workspaceDirectory: work + "/real/../link"), connectedEpoch: epoch)
            #expect(tested.resolvedDirectory == work + "/link")
            do {
                _ = try await connection.call(RuntimeMethods.executorTest, .init(ssh: ssh, workspaceDirectory: work + "/missing"), connectedEpoch: epoch)
                Issue.record("不存在的远端目录没有被拒绝")
            } catch is RuntimeConnectionError {}
            let after = try await reader.call(RuntimeMethods.executorConfigList, .init(), connectedEpoch: readerEpoch)
            #expect(after.executors?.first(where: { $0.id == id })?.workspaceDirectory == work + "/link")
            let skills = try await reader.call(RuntimeMethods.skillList, .init(agentName: "default", executorSettings: .init()), connectedEpoch: readerEpoch)
            #expect(skills?.contains { $0.name == lab.id } == true)
            let skill = try await reader.call(RuntimeMethods.skillGet, .init(name: lab.id, agentName: "default", executorSettings: .init()), connectedEpoch: readerEpoch)
            #expect(skill.content.contains("Settings test body."))
        } catch {
            try? await clean(id, connection, epoch)
            let category: Int
            if case .rpc(_, let code, _, _) = error as? RuntimeConnectionError { category = code } else { category = 0 }
            Issue.record("设置写入实验未跑完（错误码 \(category)）")
            return
        }
        try await clean(id, connection, epoch)
        let agents = try await reader.call(RuntimeMethods.agentList, .init(), connectedEpoch: readerEpoch)
        let providers = try await reader.call(RuntimeMethods.providerList, .init(), connectedEpoch: readerEpoch)
        let files = try await reader.call(RuntimeMethods.executorConfigList, .init(), connectedEpoch: readerEpoch)
        #expect(agents.agents?.contains { $0.name == id } != true)
        let providerRemoved = providers.providers?.contains { $0.id == id } != true
        #expect(providerRemoved)
        #expect(files.executors?.contains { $0.id == id } != true)
        run.cancel(); readRun.cancel(); await run.value; await readRun.value
    }

    @Test(.enabled(if: Self.enabled)) func settingsReloadRoundTrip() async throws {
        let lab = try Lab()
        let connection = try lab.connect()
        let run = Task { await connection.run() }
        defer { run.cancel() }
        let epoch = try await lab.verify(connection)
        let before = try await connection.call(RuntimeMethods.hookList, .init(), connectedEpoch: epoch)
        let marker = lab.id + "-reload.yaml"
        try #require(before.hooks?.compactMap { $0 }.contains { URL(fileURLWithPath: $0.sourcePath).lastPathComponent == marker } != true)
        let receipt = try await connection.call(RuntimeMethods.configReload, .init(), connectedEpoch: epoch)
        #expect(receipt.pendingConversationIDs?.isEmpty != false)
        let after = try await connection.call(RuntimeMethods.hookList, .init(), connectedEpoch: epoch)
        #expect(after.hooks?.compactMap { $0 }.contains { URL(fileURLWithPath: $0.sourcePath).lastPathComponent == marker } == true)
        run.cancel(); await run.value
    }

    private func clean(_ id: String, _ connection: RuntimeConnection, _ epoch: UUID) async throws {
        _ = try? await connection.call(RuntimeMethods.agentDelete, .init(name: id), connectedEpoch: epoch)
        _ = try? await connection.call(RuntimeMethods.executorDelete, .init(executorID: id), connectedEpoch: epoch)
        _ = try await connection.call(RuntimeMethods.providerDelete, .init(providerID: id), connectedEpoch: epoch)
    }

    private enum LabError: Error { case incompleteConfiguration, unexpectedServer, missingDefinition }

    private struct Lab {
        let id: String
        let url: URL
        let token: String
        init() throws {
            let env = ProcessInfo.processInfo.environment
            guard let address = env["OPENVAALA_SETTINGS_LIVE_URL"], address == "ws://127.0.0.1:18890/api/v1/openvaala", let url = URL(string: address),
                let tokenFile = env["OPENVAALA_SETTINGS_TOKEN_FILE"], let id = env["OPENVAALA_SETTINGS_LAB_ID"], id.hasPrefix("ios4-") else {
                throw LabError.incompleteConfiguration
            }
            self.url = url; self.id = id
            token = try String(contentsOfFile: tokenFile, encoding: .utf8).trimmingCharacters(in: .whitespacesAndNewlines)
        }

        func connect() throws -> RuntimeConnection {
            RuntimeConnection(transport: try DirectTransport(address: url, token: token, allowsLocalPlaintext: true))
        }

        func verify(_ connection: RuntimeConnection) async throws -> UUID {
            for _ in 0..<100 where await connection.connectedEpoch == nil { try await Task.sleep(for: .milliseconds(50)) }
            guard let epoch = await connection.connectedEpoch else { throw LabError.unexpectedServer }
            let hooks = try await connection.call(RuntimeMethods.hookList, .init(), connectedEpoch: epoch)
            guard hooks.hooks?.compactMap({ $0 }).contains(where: { URL(fileURLWithPath: $0.sourcePath).lastPathComponent == id + ".yaml" }) == true else {
                throw LabError.unexpectedServer
            }
            return epoch
        }

        func workDirectory() throws -> String {
            guard let path = ProcessInfo.processInfo.environment["OPENVAALA_SETTINGS_SSH_WORK"], path.hasPrefix("/tmp/openvaala-waveB-lab.") else {
                throw LabError.incompleteConfiguration
            }
            return path
        }
    }
}
