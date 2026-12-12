import CryptoKit
import Foundation

// RelayRouting 按目标公钥从发现结果中为拨号选出最多两个实例。
enum RelayRouting {
    static func selectInstances(_ instances: [String], targetKey: Data) -> [String] {
        // 1. 按原始地址打分，以哈希降序、原始 UTF-8 升序排列。
        let ranked = instances.map { instance in
            (instance, SHA256.hash(data: Data("openvaala-relay-hrw/v1\0\(instance)\0".utf8) + targetKey))
        }.sorted { lhs, rhs in
            if lhs.1 != rhs.1 { return rhs.1.lexicographicallyPrecedes(lhs.1) }
            return lhs.0.utf8.lexicographicallyPrecedes(rhs.0.utf8)
        }
        return ranked.prefix(2).map(\.0)
    }
}
