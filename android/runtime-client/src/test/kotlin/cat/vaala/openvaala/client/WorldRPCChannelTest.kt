package cat.vaala.openvaala.client

import java.io.File
import java.util.Base64
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json
import org.bouncycastle.crypto.params.Ed25519PrivateKeyParameters
import org.bouncycastle.crypto.params.X25519PrivateKeyParameters
import org.bouncycastle.crypto.signers.Ed25519Signer
import org.junit.jupiter.api.Assertions.assertArrayEquals
import org.junit.jupiter.api.Assertions.assertThrows
import org.junit.jupiter.api.Assertions.assertTrue
import org.junit.jupiter.api.Test

class WorldRPCChannelTest {
    @Serializable
    private data class ChannelVectors(val cases: List<RpcVector>)

    @Serializable
    private data class RpcVector(
        val purpose: String,
        @SerialName("accept_sign_seed") val acceptSignSeed: String,
        @SerialName("accept_ephemeral_private") val acceptEphemeralPrivate: String,
        @SerialName("dial_ephemeral_private") val dialEphemeralPrivate: String,
        @SerialName("channel_id") val channelId: String,
        val hello: String,
        val ready: String,
        @SerialName("dial_plaintext") val dialPlaintext: String,
        @SerialName("dial_frame") val dialFrame: String,
        @SerialName("accept_plaintext") val acceptPlaintext: String,
        @SerialName("accept_frame") val acceptFrame: String,
    ) {
        fun b64(value: String): ByteArray = Base64.getDecoder().decode(value)
    }

    private fun loadRpcVector(): RpcVector {
        val raw = readWorldTestdata("channel-v3.json")
        val vectors = Json { ignoreUnknownKeys = true }.decodeFromString(ChannelVectors.serializer(), raw)
        return vectors.cases.firstOrNull { it.purpose == "rpc" }
            ?: error("channel-v3.json contains no rpc case")
    }

    @Test
    fun matchesGoRPCHandshakeAndEncryptedFrames() {
        val vector = loadRpcVector()
        val acceptSigner = Ed25519PrivateKeyParameters(vector.b64(vector.acceptSignSeed), 0)
        val acceptEphemeral = X25519PrivateKeyParameters(vector.b64(vector.acceptEphemeralPrivate), 0)
        val dialEphemeral = X25519PrivateKeyParameters(vector.b64(vector.dialEphemeralPrivate), 0)

        // 1. 重建 hello 并逐字节比对 Go 向量。
        val hello = WorldRPCChannel.hello(
            channelId = vector.b64(vector.channelId),
            targetKey = acceptSigner.generatePublicKey().encoded,
            ephemeralPublicKey = dialEphemeral.generatePublicKey().encoded,
        )
        assertArrayEquals(vector.b64(vector.hello), hello)

        // 2. 用 responder 种子重建 ready 并逐字节比对 Go 向量（Ed25519 确定性签名）。
        val serverEphemeralPub = acceptEphemeral.generatePublicKey().encoded
        val signer = Ed25519Signer()
        signer.init(true, acceptSigner)
        signer.update(WorldRPCChannel.PREAMBLE, 0, WorldRPCChannel.PREAMBLE.size)
        signer.update(hello, 0, hello.size)
        signer.update(serverEphemeralPub, 0, serverEphemeralPub.size)
        val rebuiltReady = serverEphemeralPub + signer.generateSignature()
        assertArrayEquals(vector.b64(vector.ready), rebuiltReady)

        // 3. 核对双向密文帧与 Go 向量逐字节一致。
        val channel = WorldRPCChannel(dialEphemeral, hello, vector.b64(vector.ready))
        assertArrayEquals(vector.b64(vector.dialFrame), channel.seal(vector.b64(vector.dialPlaintext)))
        assertArrayEquals(vector.b64(vector.acceptPlaintext), channel.open(vector.b64(vector.acceptFrame)))
    }

    @Test
    fun rejectsUntrustedReadyAndInvalidFrames() {
        val vector = loadRpcVector()
        val dialEphemeral = X25519PrivateKeyParameters(vector.b64(vector.dialEphemeralPrivate), 0)
        val hello = vector.b64(vector.hello)
        val ready = vector.b64(vector.ready)

        // 1. ready 改一位必须报 UntrustedTarget。
        val tamperedReady = ready.copyOf().also { it[95] = (it[95].toInt() xor 1).toByte() }
        assertThrows(RuntimeTransportException.UntrustedTarget::class.java) {
            WorldRPCChannel(dialEphemeral, hello, tamperedReady)
        }

        // 2. seq 0、跳号、篡改 tag、重放各自在独立通道上被拒绝。
        val acceptFrame = vector.b64(vector.acceptFrame)
        val seqZero = acceptFrame.copyOf().also { it[0] = 0 }
        val seqGap = acceptFrame.copyOf().also { it[0] = 2 }
        val badTag = acceptFrame.copyOf().also { it[it.lastIndex] = (it[it.lastIndex].toInt() xor 1).toByte() }

        data class BadFrameCase(val name: String, val frame: ByteArray, val replayFirst: Boolean)
        val cases = listOf(
            BadFrameCase("seq_zero", seqZero, replayFirst = false),
            BadFrameCase("seq_gap", seqGap, replayFirst = false),
            BadFrameCase("bad_tag", badTag, replayFirst = false),
            BadFrameCase("replay", acceptFrame, replayFirst = true),
        )
        for (item in cases) {
            val channel = WorldRPCChannel(dialEphemeral, hello, ready)
            if (item.replayFirst) {
                channel.open(item.frame)
            }
            assertThrows(WorldFrameException::class.java, { channel.open(item.frame) }, item.name)
        }
    }
}

internal fun readWorldTestdata(name: String): String {
    val repoRoot = System.getProperty("openvaala.repoRoot")
        ?: error("openvaala.repoRoot system property is not set")
    val file = File(repoRoot, "pkg/world/peer/testdata/$name")
    assertTrue(file.isFile, "Missing Go testdata fixture: ${file.absolutePath}")
    return file.readText()
}
