import Foundation
import Testing
@testable import RuntimeClient

struct WorldTargetTests {
    private static let key = Data(repeating: 42, count: 32)

    @Test func parsesGeneratedLinksAndKeepsTokenSeparate() throws {
        let cases: [(String, String, String?, [String], [String])] = [
            (#"{"name":"家中机器","entries":{"relays":["https://Relay.example/prefix/","ws://10.1.2.3"]}}"#, "&token=a+b%2Bc%26d&token=ignored", "a b+c&d", [], ["https://Relay.example/prefix/", "ws://10.1.2.3"]),
            (#"{"node":"home_1","domain":"[::1]:65535","entries":{"direct_urls":["WSS://direct.example:443/access"],"relays":null}}"#, "", nil, ["WSS://direct.example:443/access"], [])
        ]
        for (fields, tokenField, token, direct, relays) in cases {
            let parsed = try WorldTarget.parse(link: Self.link(fields, suffix: tokenField))
            #expect(parsed.token == token)
            #expect(parsed.target.publicKey == Self.key)
            #expect(parsed.target.entries.directURLs == direct)
            #expect(parsed.target.entries.relays == relays)
            #expect(parsed.target.displayName == (token == nil ? "home_1@[::1]:65535" : "家中机器"))
            let saved = try JSONEncoder().encode(parsed.target)
            #expect(!String(decoding: saved, as: UTF8.self).contains("token"))
            #expect(try JSONDecoder().decode(WorldTarget.self, from: saved) == parsed.target)
        }
    }

    @Test func rejectsInvalidLinksWithoutReturningTheirContent() {
        let fields = [
            #"{"entries":{}}"#, #"{"entries":{"relays":["https://user@relay.example"]}}"#,
            #"{"entries":{"relays":["https://relay.example/?token=secret"]}}"#,
            #"{"entries":{"relays":["https://relay.example/#secret"]}}"#,
            #"{"entries":{"relays":["https://relay.example/a b"]}}"#,
            #"{"entries":{"relays":["https://relay.example/a\\b"]}}"#,
            #"{"entries":{"relays":["//relay.example"]}}"#,
            #"{"node":"HOME","entries":{"relays":["https://relay.example"]}}"#,
            #"{"domain":"relay.example:65536","entries":{"relays":["https://relay.example"]}}"#
        ]
        let validFields = #"{"entries":{"relays":["https://relay.example"]}}"#
        let invalidLinks = fields.map { Self.link($0) } + [
            Self.link(validFields, key: "_") , Self.link(validFields, key: Data(repeating: 1, count: 31).base64EncodedString()),
            "https://page.invalid/#world=bad%3D&token=secret", "https://page.invalid/?world=bad&token=secret"
        ]
        for link in invalidLinks {
            #expect(throws: WorldTarget.LinkError.invalidLink) { _ = try WorldTarget.parse(link: link) }
        }
    }

    private static func link(_ json: String, key: String = key.base64EncodedString(), suffix: String = "") -> String {
        let payload = Data(("{\"public_key\":\"\(key)\"," + json.dropFirst()).utf8)
        return "https://page.invalid/arbitrary?token=query#world=" + WorldTarget.base64URL(payload) + suffix
    }
}
