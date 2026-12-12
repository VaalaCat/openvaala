import Foundation
import RuntimeClient
import Testing

struct ServerProfileTests {
    @Test func preservesTheExistingDirectProfileKeyAndJSON() throws {
        let json = Data(#"{"address":"ws://localhost:8790/api/v1/openvaala","name":"开发服务器","allowsLocalPlaintext":true}"#.utf8)
        let profile = try JSONDecoder().decode(ServerProfile.self, from: json)
        #expect(profile.id == "ws://localhost:8790/api/v1/openvaala")
        #expect(profile.displayName == "开发服务器")
        let stored = try JSONEncoder().encode(profile)
        #expect(try JSONSerialization.jsonObject(with: stored) as? NSDictionary == JSONSerialization.jsonObject(with: json) as? NSDictionary)
    }

    @Test func worldProfilesAreKeyedOnlyByTheirPublicKey() throws {
        let first = try Self.world(byte: 4, url: "https://one.invalid")
        let relocated = try Self.world(byte: 4, url: "https://two.invalid")
        let other = try Self.world(byte: 8, url: "https://one.invalid")
        #expect(first.id == relocated.id)
        #expect(first.id != other.id)
        #expect(first.displayName == "我的服务器")
        let data = try JSONEncoder().encode(first)
        let fields = try #require(try JSONSerialization.jsonObject(with: data) as? [String: Any])
        #expect(fields["address"] == nil)
        #expect(fields["worldTarget"] != nil)
        #expect(try JSONDecoder().decode(ServerProfile.self, from: data).endpoint == first.endpoint)
    }

    private static func world(byte: UInt8, url: String) throws -> ServerProfile {
        let target = try WorldTarget(name: "链接显示名", node: nil, domain: nil, publicKey: Data(repeating: byte, count: 32), entries: .init(directURLs: [], relays: [url]))
        return ServerProfile(worldTarget: target, name: "我的服务器", allowsLocalPlaintext: false)
    }
}
