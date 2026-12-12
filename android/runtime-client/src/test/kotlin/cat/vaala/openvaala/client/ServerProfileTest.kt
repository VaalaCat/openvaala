package cat.vaala.openvaala.client

import kotlinx.serialization.json.Json
import kotlinx.serialization.json.jsonObject
import org.junit.jupiter.api.Assertions.assertEquals
import org.junit.jupiter.api.Assertions.assertNotEquals
import org.junit.jupiter.api.Assertions.assertNotNull
import org.junit.jupiter.api.Assertions.assertNull
import org.junit.jupiter.api.Assertions.assertThrows
import org.junit.jupiter.api.Test

class ServerProfileTest {
    @Test
    fun preservesTheExistingDirectProfileKeyAndJSON() {
        val raw = """{"address":"ws://localhost:8790/api/v1/openvaala","name":"开发服务器","allowsLocalPlaintext":true}"""
        val profile = Json.decodeFromString(ServerProfile.Serializer, raw)
        assertEquals("ws://localhost:8790/api/v1/openvaala", profile.id)
        assertEquals("开发服务器", profile.displayName)
        val stored = Json.encodeToString(ServerProfile.Serializer, profile)
        assertEquals(Json.parseToJsonElement(raw), Json.parseToJsonElement(stored))
    }

    @Test
    fun worldProfilesAreKeyedOnlyByTheirPublicKey() {
        val first = makeWorldProfile(byte = 4, url = "https://one.invalid")
        val relocated = makeWorldProfile(byte = 4, url = "https://two.invalid")
        val other = makeWorldProfile(byte = 8, url = "https://one.invalid")
        assertEquals(first.id, relocated.id)
        assertNotEquals(first.id, other.id)
        assertEquals("我的服务器", first.displayName)
        val encoded = Json.encodeToString(ServerProfile.Serializer, first)
        val obj = Json.parseToJsonElement(encoded).jsonObject
        assertNull(obj["address"])
        assertNotNull(obj["worldTarget"])
        assertEquals(first.endpoint, Json.decodeFromString(ServerProfile.Serializer, encoded).endpoint)
    }

    @Test
    fun parseServerAddress() {
        data class ParseCase(val input: String, val expectedAddress: String?, val expectedToken: String?)
        val validCases = listOf(
            ParseCase("192.168.1.5:8790", "ws://192.168.1.5:8790/api/v1/openvaala", null),
            ParseCase("example.com", "wss://example.com/api/v1/openvaala", null),
            ParseCase("http://10.0.0.2:8790/web/v1/?token=a%2Bb", "ws://10.0.0.2:8790/api/v1/openvaala", "a+b"),
            ParseCase("[fe80::1]:8790", "ws://[fe80::1]:8790/api/v1/openvaala", null),
            ParseCase("nas.local:8790", "ws://nas.local:8790/api/v1/openvaala", null),
            ParseCase("100.100.1.1:8790", "wss://100.100.1.1:8790/api/v1/openvaala", null),
            ParseCase("https://example.com/web/v1/?token=tok", "wss://example.com/api/v1/openvaala", "tok"),
            ParseCase("http://10.0.0.2:8790/web/v1/#token=frag%2Btok", "ws://10.0.0.2:8790/api/v1/openvaala", "frag+tok"),
        )
        for (item in validCases) {
            val parsed = parseServerLink(item.input)
            assertEquals(ServerLinkInput.Direct(item.expectedAddress!!, item.expectedToken), parsed, item.input)
        }

        // 坏 World 链接必须直接报 WorldLinkException，不退回直连。
        assertThrows(WorldLinkException::class.java) {
            parseServerLink("https://h/web/v1/#world=bad%3D&token=x")
        }
        assertThrows(WorldLinkException::class.java) {
            parseServerLink("https://h/web/v1/?world=bad&token=x")
        }
        // 非法路径拒绝。
        assertThrows(RuntimeTransportException.InvalidAddress::class.java) {
            parseServerLink("ws://h/other")
        }
    }

    private fun makeWorldProfile(byte: Byte, url: String): ServerProfile {
        val target = WorldTarget(
            name = "链接显示名",
            node = null,
            domain = null,
            publicKey = ByteArray(32) { byte },
            entries = WorldTarget.Entries(emptyList(), listOf(url)),
        )
        return ServerProfile(worldTarget = target, name = "我的服务器", allowsLocalPlaintext = false)
    }
}
