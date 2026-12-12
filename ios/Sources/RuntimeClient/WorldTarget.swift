import Foundation
import Network

// WorldTarget 保存扫码确认的目标公钥与拨号入口，不包含 Runtime 凭据。
public struct WorldTarget: Codable, Equatable, Sendable {
    public let name: String?
    public let node: String?
    public let domain: String?
    public let publicKey: Data
    public let entries: Entries

    public struct Entries: Codable, Equatable, Sendable {
        public let directURLs: [String]
        public let relays: [String]

        public init(directURLs: [String], relays: [String]) {
            self.directURLs = directURLs
            self.relays = relays
        }

        private enum CodingKeys: String, CodingKey { case directURLs = "direct_urls", relays }

        public init(from decoder: Decoder) throws {
            // 1. 缺省或 null 的入口数组按空数组读取。
            let fields = try decoder.container(keyedBy: CodingKeys.self)
            directURLs = try fields.decodeIfPresent([String].self, forKey: .directURLs) ?? []
            relays = try fields.decodeIfPresent([String].self, forKey: .relays) ?? []
        }
    }

    public enum LinkError: LocalizedError, Equatable {
        case invalidLink
        public var errorDescription: String? { "无效的远程访问链接" }
    }

    public var displayName: String {
        if let name, !name.isEmpty { return name }
        if let node, !node.isEmpty, let domain, !domain.isEmpty { return "\(node)@\(domain)" }
        return String(Self.base64URL(publicKey).prefix(8))
    }

    public init(name: String?, node: String?, domain: String?, publicKey: Data, entries: Entries) throws {
        // 1. 检查身份描述、公钥长度和入口地址。
        guard publicKey.count == 32,
              node.map({ $0.isEmpty || $0.wholeMatch(of: /[a-z0-9][a-z0-9_-]{0,62}/) != nil }) ?? true,
              domain.map({ $0.isEmpty || Self.isWorldDomain($0) }) ?? true,
              !entries.directURLs.isEmpty || !entries.relays.isEmpty,
              (entries.directURLs + entries.relays).allSatisfy({ Self.entryComponents($0) != nil }) else {
            throw LinkError.invalidLink
        }
        self.name = name
        self.node = node
        self.domain = domain
        self.publicKey = publicKey
        self.entries = entries
    }

    // 从远程链接读取目标和独立令牌；任何解析错误都不附带原始输入。
    public static func parse(link: String) throws -> (target: WorldTarget, token: String?) {
        // 1. 只读从首个 World 标记开始的表单字段。
        guard let marker = link.range(of: "#world=") else { throw LinkError.invalidLink }
        var payload: String?
        var token: String?
        for field in link[marker.lowerBound...].dropFirst().split(separator: "&") {
            let parts = field.split(separator: "=", maxSplits: 1, omittingEmptySubsequences: false)
            let key = formValue(parts[0])
            let value = parts.count == 2 ? formValue(parts[1]) : ""
            if key == "world", payload == nil { payload = value }
            if key == "token", token == nil { token = value }
        }
        // 2. 解码目标，分别交付档案字段和令牌。
        guard let payload, let data = decodeBase64URL(payload),
              let target = try? JSONDecoder().decode(WorldTarget.self, from: data) else {
            throw LinkError.invalidLink
        }
        return (target, token)
    }

    private enum CodingKeys: String, CodingKey { case name, node, domain, publicKey = "public_key", entries }

    public init(from decoder: Decoder) throws {
        // 1. 用同一个构造器检查链接和保存的档案。
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        let key = try fields.decode(String.self, forKey: .publicKey)
        guard key.wholeMatch(of: /[A-Za-z0-9+\/]{43}=/) != nil, let publicKey = Data(base64Encoded: key) else {
            throw LinkError.invalidLink
        }
        try self.init(
            name: fields.contains(.name) ? try fields.decode(String.self, forKey: .name) : nil,
            node: fields.decodeIfPresent(String.self, forKey: .node),
            domain: fields.decodeIfPresent(String.self, forKey: .domain),
            publicKey: publicKey,
            entries: fields.decode(Entries.self, forKey: .entries)
        )
    }

    // 读取可用于 World 拨号的绝对地址，不改变其原串。
    static func entryComponents(_ raw: String) -> URLComponents? {
        // 1. 只接受带主机且不携带凭据或附加字段的入口。
        guard raw.range(of: #"^(?:https?|wss?)://[^/]+"#, options: [.regularExpression, .caseInsensitive]) != nil,
              raw.rangeOfCharacter(from: .whitespacesAndNewlines.union(CharacterSet(charactersIn: "\\?#"))) == nil,
              let components = URLComponents(string: raw), let host = components.host, !host.isEmpty,
              components.user == nil, components.password == nil,
              components.port.map({ (0...65535).contains($0) }) ?? true,
              components.url != nil else { return nil }
        return components
    }

    // domain 是否为 DNS 名或方括号 IPv6，可带端口？
    private static func isWorldDomain(_ domain: String) -> Bool {
        // 1. 分出主机与端口，按对应的主机格式检查。
        guard let parts = domain.wholeMatch(of: /(\[[0-9a-fA-F:.]+\]|[a-z0-9.-]+)(?::([0-9]+))?/) else { return false }
        if let port = parts.2, !(1...65535).contains(Int(port) ?? 0) { return false }
        let host = parts.1
        if host.hasPrefix("[") { return IPv6Address(String(host.dropFirst().dropLast())) != nil }
        return host.count <= 253 && host.split(separator: ".", omittingEmptySubsequences: false).allSatisfy {
            $0.wholeMatch(of: /[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?/) != nil
        }
    }

    static func base64URL(_ data: Data) -> String {
        data.base64EncodedString().replacingOccurrences(of: "+", with: "-")
            .replacingOccurrences(of: "/", with: "_").replacingOccurrences(of: "=", with: "")
    }

    static func decodeBase64URL(_ raw: String) -> Data? {
        guard raw.wholeMatch(of: /[A-Za-z0-9_-]+/) != nil, raw.count % 4 != 1 else { return nil }
        let base64 = raw.replacingOccurrences(of: "-", with: "+").replacingOccurrences(of: "_", with: "/")
        return Data(base64Encoded: base64 + String(repeating: "=", count: (4 - raw.count % 4) % 4))
    }

    private static func formValue(_ raw: Substring) -> String {
        // 1. 表单解码与 URLSearchParams 一样接受不完整的百分号转义。
        let bytes = Array(raw.utf8)
        var decoded: [UInt8] = []
        var index = 0
        while index < bytes.count {
            let byte = bytes[index]
            if byte == 37, index + 2 < bytes.count,
               let value = UInt8(String(decoding: bytes[(index + 1)...(index + 2)], as: UTF8.self), radix: 16),
               (bytes[index + 1] != 43 && bytes[index + 1] != 45) {
                decoded.append(value)
                index += 3
            } else {
                decoded.append(byte == 43 ? 32 : byte)
                index += 1
            }
        }
        return String(decoding: decoded, as: UTF8.self)
    }
}
