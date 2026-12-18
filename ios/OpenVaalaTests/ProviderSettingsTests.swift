import RuntimeClient
import RuntimeProtocol
import Testing
@testable import OpenVaala

@MainActor @Suite(.timeLimit(.minutes(1)))
struct ProviderSettingsTests {
    @Test(arguments: [false, true]) func preservesReasoningRejectionKeywords(hasModelKeywords: Bool) {
        let modelKeywords = hasModelKeywords ? ["cannot decode reasoning"] : nil
        let provider = ProviderConfig(id: "demo", baseURL: "https://example.invalid", apiKey: "",
                                      models: ["model": ProviderModelConfig(clearReasoningOnErrors: modelKeywords)],
                                      clearReasoningOnErrors: ["-4003"])
        var draft = ProviderSettingsDraft(provider)
        draft.provider.baseURL = "https://other.example.invalid"
        draft.provider.models?["model"]??.displayName = "Renamed"
        #expect(draft.requestProvider.clearReasoningOnErrors == ["-4003"])
        #expect(draft.requestProvider.models?["model"]??.clearReasoningOnErrors == modelKeywords)
    }

    @Test(arguments: [false, true]) func fetchAndSaveUseOnlyThisDraftCredential(replace: Bool) async throws {
        let transport = ServerListFixtureTransport(host: "settings-provider.example.com", token: "fixture")
        let connection = RuntimeConnection(transport: transport)
        let run = Task { await connection.run() }
        defer { run.cancel() }
        for await event in await connection.events(for: .server) { if case .statusChanged(.connected) = event { break } }
        let epoch = try #require(await connection.connectedEpoch)
        let original = ProviderConfig(id: "demo", baseURL: "https://old.example.invalid", apiKey: "stub-original", headers: ["Authorization": "stub-header"], models: ["keep": nil])
        var draft = ProviderSettingsDraft(original)
        draft.provider.baseURL = "https://new.example.invalid?hidden=fixture"
        if replace { draft.newKey = "stub-updated" }
        #expect(draft.credentialDestination == "https://new.example.invalid:443")
        let fetched = try await connection.call(RuntimeMethods.providerFetchModels, .init(provider: draft.requestProvider), connectedEpoch: epoch)
        draft.merge(fetched.models ?? [:], selected: ["catalog-model"])
        _ = try await connection.call(RuntimeMethods.providerSet, .init(provider: draft.requestProvider, defaultModel: "demo/catalog-model"), connectedEpoch: epoch)
        let state = try await connection.call(RuntimeMethods.providerList, .init(), connectedEpoch: epoch)
        let matchesExpected = state.providers?.first?.apiKey == (replace ? "stub-updated" : "stub-original")
        let headerPreserved = state.providers?.first?.headers?["Authorization"] == "stub-header"
        #expect(matchesExpected)
        #expect(headerPreserved)
        #expect(state.providers?.first?.models?.keys.sorted() == ["catalog-model", "keep"])
        #expect(state.defaultModel == "demo/catalog-model")
        _ = try await connection.call(RuntimeMethods.configSetDefaultModel, .init(model: "demo/keep"), connectedEpoch: epoch)
        let changed = try await connection.call(RuntimeMethods.providerList, .init(), connectedEpoch: epoch)
        #expect(changed.defaultModel == "demo/keep")
        run.cancel(); await run.value
    }

    @Test func settingsErrorsHideRPCMessage() {
        let errors: [(RuntimeConnectionError, String)] = [
            (.unconfirmed(method: "provider/set"), "结果未确认，请刷新核对"),
            (.rpc(method: "provider/set", code: -32000, message: "permission denied", dataCode: nil), "当前凭据无权管理此服务器"),
            (.rpc(method: "provider/set", code: -32000, message: "stub-sentinel", dataCode: nil), "服务器拒绝了请求（错误码 -32000）")
        ]
        for (error, expected) in errors {
            let safe = settingsErrorText(error) == expected
            #expect(safe)
        }
    }
}
