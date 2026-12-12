package cat.vaala.openvaala.client

import java.util.Base64
import kotlinx.serialization.json.Json
import org.junit.jupiter.api.Assertions.assertArrayEquals
import org.junit.jupiter.api.Assertions.assertEquals
import org.junit.jupiter.api.Assertions.assertFalse
import org.junit.jupiter.api.Assertions.assertThrows
import org.junit.jupiter.api.Test

class WorldTargetTest {
    private val sampleKey = ByteArray(32) { 42 }

    private data class ValidCase(
        val fieldsJson: String,
        val tokenSuffix: String,
        val expectedToken: String?,
        val expectedDirect: List<String>,
        val expectedRelays: List<String>,
        val expectedDisplayName: String,
    )

    @Test
    fun parsesGeneratedLinksAndKeepsTokenSeparate() {
        val cases = listOf(
            ValidCase(
                fieldsJson = """{"name":"家中机器","entries":{"relays":["https://Relay.example/prefix/","ws://10.1.2.3"]}}""",
                tokenSuffix = "&token=a+b%2Bc%26d&token=ignored",
                expectedToken = "a b+c&d",
                expectedDirect = emptyList(),
                expectedRelays = listOf("https://Relay.example/prefix/", "ws://10.1.2.3"),
                expectedDisplayName = "家中机器",
            ),
            ValidCase(
                fieldsJson = """{"node":"home_1","domain":"[::1]:65535","entries":{"direct_urls":["WSS://direct.example:443/access"],"relays":null}}""",
                tokenSuffix = "",
                expectedToken = null,
                expectedDirect = listOf("WSS://direct.example:443/access"),
                expectedRelays = emptyList(),
                expectedDisplayName = "home_1@[::1]:65535",
            ),
        )
        for (item in cases) {
            val (target, token) = WorldTarget.parse(buildLink(item.fieldsJson, suffix = item.tokenSuffix))
            assertEquals(item.expectedToken, token)
            assertArrayEquals(sampleKey, target.publicKey)
            assertEquals(item.expectedDirect, target.entries.directUrls)
            assertEquals(item.expectedRelays, target.entries.relays)
            assertEquals(item.expectedDisplayName, target.displayName)
            val saved = Json.encodeToString(WorldTarget.Serializer, target)
            assertFalse(saved.contains("token"))
            assertEquals(target, Json.decodeFromString(WorldTarget.Serializer, saved))
        }
    }

    @Test
    fun rejectsInvalidLinksWithoutReturningTheirContent() {
        val badFields = listOf(
            """{"entries":{}}""",
            """{"entries":{"relays":["https://user@relay.example"]}}""",
            """{"entries":{"relays":["https://relay.example/?token=secret"]}}""",
            """{"entries":{"relays":["https://relay.example/#secret"]}}""",
            """{"entries":{"relays":["https://relay.example/a b"]}}""",
            """{"entries":{"relays":["https://relay.example/a\\b"]}}""",
            """{"entries":{"relays":["//relay.example"]}}""",
            """{"node":"HOME","entries":{"relays":["https://relay.example"]}}""",
            """{"domain":"relay.example:65536","entries":{"relays":["https://relay.example"]}}""",
        )
        val validFields = """{"entries":{"relays":["https://relay.example"]}}"""
        val invalidLinks = badFields.map { buildLink(it) } + listOf(
            buildLink(validFields, key = "_"),
            buildLink(validFields, key = Base64.getEncoder().encodeToString(ByteArray(31) { 1 })),
            "https://page.invalid/#world=bad%3D&token=secret-should-not-leak",
            "https://page.invalid/?world=bad&token=secret-should-not-leak",
        )
        for (link in invalidLinks) {
            val error = assertThrows(WorldLinkException::class.java, { WorldTarget.parse(link) }, link)
            assertEquals("无效的远程访问链接", error.message)
            assertFalse(error.message.orEmpty().contains("secret"))
            assertFalse(error.message.orEmpty().contains("page.invalid"))
        }
    }

    private fun buildLink(
        json: String,
        key: String = Base64.getEncoder().encodeToString(sampleKey),
        suffix: String = "",
    ): String {
        val payload = """{"public_key":"$key",${json.drop(1)}""".toByteArray(Charsets.UTF_8)
        return "https://page.invalid/arbitrary?token=query#world=${WorldTarget.base64Url(payload)}$suffix"
    }
}
