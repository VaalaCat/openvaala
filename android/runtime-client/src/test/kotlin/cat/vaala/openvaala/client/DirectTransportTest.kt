package cat.vaala.openvaala.client

import kotlinx.coroutines.runBlocking
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import org.junit.jupiter.api.Assertions.assertEquals
import org.junit.jupiter.api.Assertions.assertFalse
import org.junit.jupiter.api.Assertions.assertInstanceOf
import org.junit.jupiter.api.Assertions.assertThrows
import org.junit.jupiter.api.Test

class DirectTransportTest {
    private data class AddressCase(
        val address: String,
        val allowsLocalPlaintext: Boolean,
        val expectedError: Class<out RuntimeTransportException>?,
    )

    @Test
    fun validatesAddress() {
        val cases = listOf(
            AddressCase("wss://serve.example.org/", false, null),
            AddressCase("ws://192.168.1.5:8790", true, null),
            AddressCase("ws://serve.local:8790", true, null),
            AddressCase("ws://[::1]:8790", true, null),
            AddressCase("ws://192.168.1.5:8790", false, RuntimeTransportException.InsecureAddress::class.java),
            AddressCase("ws://serve.example.org", true, RuntimeTransportException.InsecureAddress::class.java),
            AddressCase("ws://1.2.3.4", true, RuntimeTransportException.InsecureAddress::class.java),
            AddressCase("wss://serve.example.org?token=unused", false, RuntimeTransportException.InvalidAddress::class.java),
        )
        for (item in cases) {
            if (item.expectedError == null) {
                DirectTransport(item.address, token = "fixture", allowsLocalPlaintext = item.allowsLocalPlaintext)
            } else {
                val thrown = assertThrows(RuntimeTransportException::class.java, {
                    DirectTransport(item.address, token = "fixture", allowsLocalPlaintext = item.allowsLocalPlaintext)
                }, item.address)
                assertInstanceOf(item.expectedError, thrown, item.address)
            }
        }
    }

    @Test
    fun rejectsPublicPlaintextEvenWhenLANIsAllowed() {
        assertThrows(RuntimeTransportException.InsecureAddress::class.java) {
            DirectTransport("ws://example.com:8790", token = "secret-token", allowsLocalPlaintext = true)
        }
    }

    @Test
    fun sendsBearerHeaderWithoutTokenInUrl() = runBlocking {
        MockWebServer().use { server ->
            server.enqueue(
                MockResponse().withWebSocketUpgrade(object : WebSocketListener() {
                    override fun onMessage(webSocket: WebSocket, text: String) {
                        webSocket.send("echo:$text")
                    }
                }),
            )
            server.start()
            val token = "fixture-direct-token"
            val wsUrl = "ws://127.0.0.1:${server.port}"
            val transport = DirectTransport(wsUrl, token = token, allowsLocalPlaintext = true)
            try {
                transport.open()
                val recorded = server.takeRequest()
                assertEquals("/api/v1/openvaala", recorded.path)
                assertEquals("Bearer $token", recorded.getHeader("Authorization"))
                assertFalse(recorded.requestUrl.toString().contains(token))
                transport.sendText("""{"ping":1}""")
                assertEquals("""echo:{"ping":1}""", transport.receiveText())
            } finally {
                transport.close()
            }
        }
    }

    @Test
    fun unauthorizedUpgradeThrowsUnauthorized() = runBlocking {
        MockWebServer().use { server ->
            server.enqueue(MockResponse().setResponseCode(401).setBody("unauthorized"))
            server.start()
            val transport = DirectTransport(
                "ws://127.0.0.1:${server.port}",
                token = "wrong-token",
                allowsLocalPlaintext = true,
            )
            try {
                val thrown = assertThrows(RuntimeTransportException.Unauthorized::class.java) {
                    runBlocking { transport.open() }
                }
                assertEquals("服务器拒绝了访问令牌", thrown.message)
            } finally {
                transport.close()
            }
        }
    }
}
