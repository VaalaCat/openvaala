import CryptoKit
import Foundation
import zlib

// WorldRPCChannel 持有一个匿名 RPC 通道的双向密钥和序号。
struct WorldRPCChannel {
    static let preamble = Data("openvaala-world-e2ee/v3".utf8)
    static let maximumPlaintextSize = 32 * 1024 * 1024
    static let maximumFrameSize = maximumPlaintextSize + 25
    private static let compressionThreshold = 16 * 1024

    private let channelID: Data
    private let sendingKey: SymmetricKey
    private let receivingKey: SymmetricKey
    private var sent: UInt64 = 0
    private var received: UInt64 = 0

    enum FrameError: Error { case invalidFrame; case versionMismatch(UInt8) }

    static func hello(channelID: Data, targetKey: Data, ephemeralPublicKey: Data) -> Data {
        // 1. 编码 v3 匿名 RPC 握手。
        Data([3, 2, 0]) + channelID + targetKey + ephemeralPublicKey
    }

    init(privateKey: Curve25519.KeyAgreement.PrivateKey, hello: Data, ready: Data) throws {
        // 1. 使用链接公钥验签服务器临时公钥与握手文本。
        guard hello.count == 83 else { throw FrameError.invalidFrame }
        if ready.count == 1, let version = ready.first { throw FrameError.versionMismatch(version) }
        guard ready.count == 96 else { throw RuntimeTransportError.untrustedTarget }
        let hello = Data(hello)
        let ephemeral = Data(ready.prefix(32))
        let signingKey = try Curve25519.Signing.PublicKey(rawRepresentation: hello[19..<51])
        guard signingKey.isValidSignature(ready.suffix(64), for: Self.preamble + hello + ephemeral) else {
            throw RuntimeTransportError.untrustedTarget
        }

        // 2. 按发送、接收顺序切开派生的双向密钥。
        channelID = Data(hello[3..<19])
        let sharedSecret = try privateKey.sharedSecretFromKeyAgreement(with: Curve25519.KeyAgreement.PublicKey(rawRepresentation: ephemeral))
        let keyBytes = sharedSecret.hkdfDerivedSymmetricKey(
            using: SHA256.self, salt: channelID, sharedInfo: Self.preamble + hello + ready, outputByteCount: 64
        ).withUnsafeBytes { Data($0) }
        sendingKey = SymmetricKey(data: keyBytes.prefix(32))
        receivingKey = SymmetricKey(data: keyBytes.suffix(32))
    }

    mutating func seal(_ plaintext: Data) throws -> Data {
        // 1. 添加编码标记，大消息仅在压缩后更短时使用裸 DEFLATE。
        guard plaintext.count <= Self.maximumPlaintextSize, sent < UInt64.max else { throw FrameError.invalidFrame }
        let payload: Data
        if plaintext.count > Self.compressionThreshold,
           let compressed = Self.deflate(plaintext, compress: true, limit: plaintext.count - 1) {
            payload = Data([1]) + compressed
        } else {
            payload = Data([0]) + plaintext
        }
        // 2. 用下一发送序号加密标记与消息。
        var littleEndian = (sent + 1).littleEndian
        let sequence = withUnsafeBytes(of: &littleEndian) { Data($0) }
        let nonce = try AES.GCM.Nonce(data: Data(repeating: 0, count: 4) + sequence)
        let box = try AES.GCM.seal(payload, using: sendingKey, nonce: nonce, authenticating: channelID)
        sent += 1
        return sequence + box.ciphertext + box.tag
    }

    mutating func open(_ frame: Data) throws -> Data {
        // 1. 校验帧长和连续序号，再验证并解密消息。
        guard (25...Self.maximumFrameSize).contains(frame.count), received < UInt64.max else { throw FrameError.invalidFrame }
        let sequence = frame.prefix(8)
        let sequenceNumber = sequence.withUnsafeBytes { UInt64(littleEndian: $0.loadUnaligned(as: UInt64.self)) }
        guard sequenceNumber == received + 1 else { throw FrameError.invalidFrame }
        let nonce = try AES.GCM.Nonce(data: Data(repeating: 0, count: 4) + sequence)
        let box = try AES.GCM.SealedBox(nonce: nonce, ciphertext: frame.dropFirst(8).dropLast(16), tag: frame.suffix(16))
        let plaintext = try AES.GCM.open(box, using: receivingKey, authenticating: channelID)
        // 2. 按认证过的标记还原明文。
        let payload = Data(plaintext.dropFirst())
        let message: Data
        switch plaintext.first {
        case 0: message = payload
        case 1:
            guard let inflated = Self.deflate(payload, compress: false, limit: Self.maximumPlaintextSize + 1),
                  inflated.count <= Self.maximumPlaintextSize else { throw FrameError.invalidFrame }
            message = inflated
        default: throw FrameError.invalidFrame
        }
        received = sequenceNumber
        return message
    }

    // 执行裸 DEFLATE 编码或解码，不超过给定的输出缓冲区。
    private static func deflate(_ input: Data, compress: Bool, limit: Int) -> Data? {
        // 1. 以负窗口大小初始化无 zlib 包头的流。
        var stream = z_stream()
        let status = compress
            ? deflateInit2_(&stream, Z_BEST_SPEED, Z_DEFLATED, -MAX_WBITS, 8, Z_DEFAULT_STRATEGY,
                            ZLIB_VERSION, Int32(MemoryLayout<z_stream>.size))
            : inflateInit2_(&stream, -MAX_WBITS, ZLIB_VERSION, Int32(MemoryLayout<z_stream>.size))
        guard status == Z_OK else { return nil }
        defer {
            if compress { deflateEnd(&stream) } else { inflateEnd(&stream) }
        }
        // 2. 在输出上限之内处理完整数据流。
        var output = Data(count: limit)
        let result = input.withUnsafeBytes { inputBytes in
            output.withUnsafeMutableBytes { outputBytes in
                stream.next_in = UnsafeMutablePointer(mutating: inputBytes.bindMemory(to: UInt8.self).baseAddress)
                stream.avail_in = UInt32(inputBytes.count)
                stream.next_out = outputBytes.bindMemory(to: UInt8.self).baseAddress
                stream.avail_out = UInt32(outputBytes.count)
                return compress ? zlib.deflate(&stream, Z_FINISH) : inflate(&stream, Z_FINISH)
            }
        }
        guard result == Z_STREAM_END else { return nil }
        output.count = Int(stream.total_out)
        return output
    }
}
