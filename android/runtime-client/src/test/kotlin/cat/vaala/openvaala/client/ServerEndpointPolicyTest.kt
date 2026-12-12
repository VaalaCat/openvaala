package cat.vaala.openvaala.client

import okhttp3.HttpUrl.Companion.toHttpUrl
import okhttp3.Request
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import org.junit.jupiter.api.Assertions.assertEquals
import org.junit.jupiter.api.Assertions.assertThrows
import org.junit.jupiter.api.Test

class ServerEndpointPolicyTest {
    private data class PolicyCase(val url: String, val allowsLocalPlaintext: Boolean, val allowed: Boolean)

    @Test
    fun decidesByUrlAndProfile() {
        val cases = listOf(
            PolicyCase("https://example.com", allowsLocalPlaintext = false, allowed = true),
            PolicyCase("https://example.com", allowsLocalPlaintext = true, allowed = true),
            PolicyCase("http://example.com", allowsLocalPlaintext = false, allowed = false),
            PolicyCase("http://example.com", allowsLocalPlaintext = true, allowed = false),
            PolicyCase("http://192.168.1.5:8790", allowsLocalPlaintext = true, allowed = true),
            PolicyCase("http://192.168.1.5:8790", allowsLocalPlaintext = false, allowed = false),
            PolicyCase("http://10.0.2.2", allowsLocalPlaintext = true, allowed = true),
            PolicyCase("http://10.0.2.2", allowsLocalPlaintext = false, allowed = false),
            PolicyCase("http://[fe80::1]", allowsLocalPlaintext = true, allowed = true),
            PolicyCase("http://[fe80::1]", allowsLocalPlaintext = false, allowed = false),
            PolicyCase("http://[::1]", allowsLocalPlaintext = true, allowed = true),
            PolicyCase("http://[::1]", allowsLocalPlaintext = false, allowed = false),
            PolicyCase("http://nas.local", allowsLocalPlaintext = true, allowed = true),
            PolicyCase("http://nas.local", allowsLocalPlaintext = false, allowed = false),
            PolicyCase("http://100.100.1.1", allowsLocalPlaintext = true, allowed = false),
            PolicyCase("http://8.8.8.8", allowsLocalPlaintext = true, allowed = false),
            PolicyCase("http://192.168.1.5.nip.io", allowsLocalPlaintext = true, allowed = false),
        )
        for (item in cases) {
            val policy = ServerEndpointPolicy(item.allowsLocalPlaintext)
            assertEquals(
                item.allowed,
                policy.isAllowed(item.url.toHttpUrl()),
                "${item.url} (allowsLocalPlaintext=${item.allowsLocalPlaintext})",
            )
        }
    }

    @Test
    fun blockedRequestNeverReachesServer() {
        MockWebServer().use { server ->
            server.enqueue(MockResponse().setResponseCode(200).setBody("ok"))
            server.start()
            val client = newRuntimeHttpClient().newBuilder()
                .addInterceptor(ServerEndpointPolicy(allowsLocalPlaintext = false))
                .build()
            val request = Request.Builder().url(server.url("/api/v1/healthz")).build()
            assertThrows(RuntimeTransportException.InsecureAddress::class.java) {
                client.newCall(request).execute().close()
            }
            assertEquals(0, server.requestCount)
        }
    }
}
