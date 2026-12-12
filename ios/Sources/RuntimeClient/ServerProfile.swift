import Foundation

public enum ServerEndpoint: Equatable, Sendable {
    case direct(URL)
    case world(WorldTarget)
}

// ServerProfile 保存不含凭据的直连地址或 World 目标，ID 也是 Keychain 账号。
public struct ServerProfile: Codable, Identifiable, Sendable {
    public let endpoint: ServerEndpoint
    public var name: String
    public var allowsLocalPlaintext: Bool

    public var id: String {
        switch endpoint {
        case .direct(let address): address.absoluteString
        case .world(let target): "world:" + target.publicKey.base64EncodedString()
        }
    }

    public var endpointName: String {
        switch endpoint {
        case .direct(let address): address.host() ?? id
        case .world(let target): target.displayName
        }
    }

    public var displayName: String { name.isEmpty ? endpointName : name }

    public init(address: URL, name: String, allowsLocalPlaintext: Bool) throws {
        // 1. 标准化已有的普通 Runtime 地址。
        endpoint = .direct(try DirectTransport.normalizeAddress(address, allowsLocalPlaintext: allowsLocalPlaintext))
        self.name = name.trimmingCharacters(in: .whitespacesAndNewlines)
        self.allowsLocalPlaintext = allowsLocalPlaintext
    }

    public init(worldTarget: WorldTarget, name: String, allowsLocalPlaintext: Bool) {
        // 1. 保存 World 目标与独立的本机别名。
        endpoint = .world(worldTarget)
        self.name = name.trimmingCharacters(in: .whitespacesAndNewlines)
        self.allowsLocalPlaintext = allowsLocalPlaintext
    }

    private enum CodingKeys: String, CodingKey { case address, worldTarget, name, allowsLocalPlaintext }

    public init(from decoder: Decoder) throws {
        // 1. 读取互斥的连接地址和目标；保留既有直连字段。
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        let name = try fields.decode(String.self, forKey: .name)
        let allowsLocalPlaintext = try fields.decode(Bool.self, forKey: .allowsLocalPlaintext)
        switch (fields.contains(.address), fields.contains(.worldTarget)) {
        case (true, false): try self.init(address: fields.decode(URL.self, forKey: .address), name: name, allowsLocalPlaintext: allowsLocalPlaintext)
        case (false, true): self.init(worldTarget: try fields.decode(WorldTarget.self, forKey: .worldTarget), name: name, allowsLocalPlaintext: allowsLocalPlaintext)
        default:
            throw DecodingError.dataCorrupted(.init(codingPath: decoder.codingPath, debugDescription: "Expected a single server endpoint"))
        }
    }

    public func encode(to encoder: Encoder) throws {
        // 1. 按档案类型写入一个连接字段及本机选项。
        var fields = encoder.container(keyedBy: CodingKeys.self)
        switch endpoint {
        case .direct(let address): try fields.encode(address, forKey: .address)
        case .world(let target): try fields.encode(target, forKey: .worldTarget)
        }
        try fields.encode(name, forKey: .name)
        try fields.encode(allowsLocalPlaintext, forKey: .allowsLocalPlaintext)
    }
}
