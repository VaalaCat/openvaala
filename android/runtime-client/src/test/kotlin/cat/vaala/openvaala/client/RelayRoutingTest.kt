package cat.vaala.openvaala.client

import kotlinx.serialization.Serializable
import kotlinx.serialization.builtins.ListSerializer
import kotlinx.serialization.json.Json
import org.junit.jupiter.api.Assertions.assertEquals
import org.junit.jupiter.api.Assertions.assertNotNull
import org.junit.jupiter.api.Test

class RelayRoutingTest {
    @Serializable
    private data class HrwVector(
        val name: String,
        val key: String,
        val instances: List<String>,
        val selected: List<String>,
    )

    @Test
    fun selectsGoHRWInstancesInExactOrder() {
        val raw = readWorldTestdata("relay-hrw.json")
        val vectors = Json { ignoreUnknownKeys = true }.decodeFromString(ListSerializer(HrwVector.serializer()), raw)
        assertEquals(4, vectors.size)
        for (vector in vectors) {
            val targetKey = WorldTarget.decodeBase64Url(vector.key)
            assertNotNull(targetKey, "invalid base64url key in ${vector.name}")
            assertEquals(
                vector.selected,
                RelayRouting.selectInstances(vector.instances, targetKey!!),
                vector.name,
            )
        }
    }
}
