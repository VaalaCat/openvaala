import Foundation
import RuntimeProtocol
import Testing

struct ProtocolRoundTripTests {
    @Test(arguments: ["null", "{}", #"{"reasoning_efforts":[]}"#])
    func providerSetPreservesModelWireShape(model: String) throws {
        let sample = Data(#"{"provider":{"id":"demo","base_url":"https://example.invalid","api_key":"","models":{"alias":\#(model)}},"default_model":"demo/alias"}"#.utf8)
        let decoder = JSONDecoder()
        let encoded = try JSONEncoder().encode(decoder.decode(SetProviderParams.self, from: sample))
        #expect(try decoder.decode(JSONValue.self, from: encoded) == decoder.decode(JSONValue.self, from: sample))
    }

    @Test func goWireRoundTrips() throws {
        // 1. 逐例将 Go 编码的样本按生成的类型解码、再编码。
        let url = try #require(Bundle.module.url(forResource: "wire", withExtension: "json"))
        let wire = try Data(contentsOf: url)
        let decoder = JSONDecoder()
        let encoder = JSONEncoder()
        let fixture = try decoder.decode(WireFixture.self, from: wire)
        let expected = try decoder.decode([String: JSONValue].self, from: wire)
        #expect(Set(WireFixture.cases.keys) == Set(expected.keys))
        for (name, decoded) in fixture.samples.sorted(by: { $0.key < $1.key }) {
            let encoded = try encoder.encode(decoded)

            // 2. 比较 JSON 值，不比较键顺序。
            let actual = try decoder.decode(JSONValue.self, from: encoded)
            #expect(actual == expected[name], "\(name)")
        }

        // 3. 从同一份线上数据核对序号和工具结果的整数，不经过浮点数比较。
        let page = try #require(fixture.samples["page"] as? ListItemsResult)
        let items = try #require(page.items)
        let first = try #require(items.first)
        #expect(first.ordinal == 9_007_199_254_740_993)
        #expect(page.nextCursor == UInt64.max)
        let toolItem = try #require(items.last?.item)
        guard case .toolResult(let metadata, let payload) = toolItem else {
            Issue.record("未解出 tool_result 载荷")
            return
        }
        #expect(metadata.updatedAt == 1_795_000_000_123)
        let json = try #require(payload?.content)
        guard case .object(let object) = json else {
            Issue.record("工具结果不是 JSON 对象")
            return
        }
        #expect(object["large"] == .unsignedInteger(UInt64.max))
        #expect(object["negative"] == .integer(-9_007_199_254_740_993))
        #expect(items[1].item?.kind == .turnInterrupted)
        #expect(items[2].item?.metadata?.modelCallResult == .reply)
    }
}

private struct WireFixture: Decodable {
    static let cases: [String: any (Codable & Sendable).Type] = [
        "attachmentUploadChunk": UploadAttachmentChunkParams.self,
        "clientInput": ClientNotification.self,
        "conversationSnapshot": SubscribeConversationResult.self,
        "cursor": ListConversationsParams.self,
        "daoHistory": ReadConversationResult.self,
        "emptyParams": EmptyParams.self,
        "fileList": ListFilesResult.self,
        "initializeRequest": JSONRPCRequest.self,
        "itemsSaved": ServerNotification.self,
        "page": ListItemsResult.self,
        "providerModelsEmpty": ProviderModelsResult.self,
        "providerModelsNull": ProviderModelsResult.self,
        "providerModelsOptions": ProviderModelsResult.self,
        "snapshot": SubscribeSessionResult.self,
        "terminalList": TerminalListResult.self,
        "toolResultNull": ToolResult.self,
        "unknownContent": Content.self,
        "unknownItem": Item.self,
        "unknownNotificationMissing": ServerNotification.self,
        "unknownNotificationNull": ServerNotification.self,
        "unknownNotificationObject": ServerNotification.self,
        "unknownStringEnum": ItemEventParams.self,
    ]

    let samples: [String: any Codable]

    init(from decoder: Decoder) throws {
        // 1. 将每个线上对象交给它的生成类型直接解码。
        let fields = try decoder.container(keyedBy: SampleName.self)
        samples = try Dictionary(uniqueKeysWithValues: Self.cases.map { name, type in
            let sample = try type.init(from: fields.superDecoder(forKey: SampleName(name)))
            return (name, sample)
        })
    }

    private struct SampleName: CodingKey {
        let stringValue: String
        var intValue: Int? { nil }

        init(_ name: String) { stringValue = name }
        init(stringValue: String) { self.stringValue = stringValue }
        init?(intValue: Int) { nil }
    }
}
