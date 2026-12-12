import Foundation
import Testing
@testable import RuntimeClient

struct RelayRoutingTests {
    @Test func selectsGoHRWInstancesInExactOrder() throws {
        struct Vector: Decodable {
            let name, key: String
            let instances, selected: [String]
        }
        let vectors = try JSONDecoder().decode([Vector].self, from: worldFixture("relay-hrw.json"))
        #expect(vectors.count == 4)
        for vector in vectors {
            let key = try #require(WorldTarget.decodeBase64URL(vector.key))
            #expect(RelayRouting.selectInstances(vector.instances, targetKey: key) == vector.selected, "\(vector.name)")
        }
    }
}
