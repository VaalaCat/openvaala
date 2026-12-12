import RuntimeClient
import RuntimeProtocol
import Testing
@testable import OpenVaala

@MainActor
struct ExecutorSettingsTests {
    @Test func onlyConfiguredSupportedExecutorsAreEditable() {
        let rows: [(String, ExecutorKind, ExecutorKind?, Bool)] = [
            ("local", .local, .local, false), ("openvaala", .local, .local, false),
            ("memory", .virtual, nil, false), ("custom", .local, nil, true),
            ("custom", .ssh, .client, false), ("custom", .unknownValue("future"), nil, false)
        ]
        for (id, kind, runtimeKind, editable) in rows {
            #expect(ExecutorSettingsPage.canEdit(.init(id: id, kind: kind), runtimeKind: runtimeKind) == editable)
        }
        #expect(!ExecutorSettingsPage.canEdit(nil, runtimeKind: .ssh))
    }

    @Test(arguments: ["/link", "relative"]) func sshTestAndSaveAreSeparate(directory: String) async throws {
        let fixture = ServerListFixtureTransport(host: "settings-executor.example.com", token: "fixture")
        let connection = RuntimeConnection(transport: fixture)
        let run = Task { await connection.run() }
        defer { run.cancel() }
        for await event in await connection.events(for: .server) { if case .statusChanged(.connected) = event { break } }
        let hosts = try await connection.call(RuntimeMethods.executorSshConfigHosts, .init())
        let host = try #require(hosts.hosts?.first)
        var draft = ExecutorSettingsDraft(nil)
        draft.id = "demo"; draft.kind = .ssh; draft.description = "测试"; draft.directory = directory
        draft.pickHost(host)
        #expect(draft.address == "fixture@loopback.invalid:22")
        guard directory.hasPrefix("/") else {
            #expect(draft.sshTest == nil)
            #expect(draft.configuration(editing: false, existingIDs: []) == nil)
            return
        }
        let result = try await connection.call(RuntimeMethods.executorTest, try #require(draft.sshTest))
        #expect(result.resolvedDirectory == "/resolved")
        let filesBeforeSave = try await connection.call(RuntimeMethods.executorConfigList, .init())
        #expect(filesBeforeSave.executors?.isEmpty == true)
        _ = try await connection.call(RuntimeMethods.executorSet, .init(executor: try #require(draft.configuration(editing: false, existingIDs: []))))
        let files = try await connection.call(RuntimeMethods.executorConfigList, .init())
        #expect(files.executors?.map(\.id) == ["demo"])
        _ = try await connection.call(RuntimeMethods.executorDelete, .init(executorID: "demo"))
        let filesAfterDelete = try await connection.call(RuntimeMethods.executorConfigList, .init())
        #expect(filesAfterDelete.executors?.isEmpty == true)
        run.cancel(); await run.value
    }
}
