import CryptoKit
import Foundation
import Testing
@testable import RuntimeClient

struct WorldRPCChannelTests {
    @Test func matchesGoRPCHandshakeAndEncryptedFrames() throws {
        let vector = try RPCVector.load()
        let signer = try Curve25519.Signing.PrivateKey(rawRepresentation: vector.accept_sign_seed)
        let responder = try Curve25519.KeyAgreement.PrivateKey(rawRepresentation: vector.accept_ephemeral_private)
        let ephemeral = responder.publicKey.rawRepresentation
        let hello = WorldRPCChannel.hello(
            channelID: vector.channel_id, targetKey: signer.publicKey.rawRepresentation,
            ephemeralPublicKey: try vector.privateKey.publicKey.rawRepresentation
        )
        #expect(hello == vector.hello)
        let signature = try signer.signature(for: Data("openvaala-world-e2ee/v3".utf8) + hello + ephemeral)
        // CryptoKit 签名可以带随机性；比对固定 ready 的公钥与签名内容。
        #expect(ephemeral == vector.ready.prefix(32))
        #expect(signer.publicKey.isValidSignature(vector.ready.suffix(64), for: Data("openvaala-world-e2ee/v3".utf8) + hello + ephemeral))
        _ = try WorldRPCChannel(privateKey: vector.privateKey, hello: hello, ready: ephemeral + signature)
        var channel = try WorldRPCChannel(privateKey: vector.privateKey, hello: hello, ready: vector.ready)
        #expect(try channel.seal(vector.dial_plaintext) == vector.dial_frame)
        #expect(try channel.open(vector.accept_frame) == vector.accept_plaintext)
    }

    @Test func rejectsUntrustedReadyAndInvalidFrames() throws {
        let vector = try RPCVector.load()
        var untrustedReady = vector.ready
        untrustedReady[95] ^= 1
        #expect(throws: RuntimeTransportError.untrustedTarget) {
            _ = try WorldRPCChannel(privateKey: vector.privateKey, hello: vector.hello, ready: untrustedReady)
        }
        var sequenceGap = vector.accept_frame
        sequenceGap[0] = 2
        var badTag = vector.accept_frame
        badTag[badTag.count - 1] ^= 1
        for (frame, replay) in [(sequenceGap, false), (badTag, false), (vector.accept_frame, true)] {
            var channel = try WorldRPCChannel(privateKey: vector.privateKey, hello: vector.hello, ready: vector.ready)
            if replay { _ = try channel.open(frame) }
            #expect(throws: (any Error).self) { _ = try channel.open(frame) }
        }
    }
}

private struct RPCVector: Decodable {
    let purpose: String
    let accept_sign_seed, accept_ephemeral_private, dial_ephemeral_private, channel_id: Data
    let hello, ready, dial_plaintext, dial_frame, accept_plaintext, accept_frame: Data
    var privateKey: Curve25519.KeyAgreement.PrivateKey {
        get throws { try Curve25519.KeyAgreement.PrivateKey(rawRepresentation: dial_ephemeral_private) }
    }

    static func load() throws -> RPCVector {
        struct Vectors: Decodable { let cases: [RPCVector] }
        let vectors = try JSONDecoder().decode(Vectors.self, from: worldFixture("channel-v3.json"))
        return try #require(vectors.cases.first { $0.purpose == "rpc" })
    }
}

func worldFixture(_ name: String, from source: String = #filePath) throws -> Data {
    var root = URL(fileURLWithPath: source)
    for _ in 0..<4 { root.deleteLastPathComponent() }
    return try Data(contentsOf: root.appendingPathComponent("pkg/world/peer/testdata/\(name)"))
}
