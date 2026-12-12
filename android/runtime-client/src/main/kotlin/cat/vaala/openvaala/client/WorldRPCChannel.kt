package cat.vaala.openvaala.client

import java.io.ByteArrayOutputStream
import java.io.IOException
import java.nio.ByteBuffer
import java.nio.ByteOrder
import java.util.zip.DataFormatException
import java.util.zip.Deflater
import java.util.zip.Inflater
import org.bouncycastle.crypto.InvalidCipherTextException
import org.bouncycastle.crypto.agreement.X25519Agreement
import org.bouncycastle.crypto.digests.SHA256Digest
import org.bouncycastle.crypto.engines.AESEngine
import org.bouncycastle.crypto.generators.HKDFBytesGenerator
import org.bouncycastle.crypto.modes.GCMBlockCipher
import org.bouncycastle.crypto.params.AEADParameters
import org.bouncycastle.crypto.params.Ed25519PublicKeyParameters
import org.bouncycastle.crypto.params.HKDFParameters
import org.bouncycastle.crypto.params.KeyParameter
import org.bouncycastle.crypto.params.X25519PrivateKeyParameters
import org.bouncycastle.crypto.params.X25519PublicKeyParameters
import org.bouncycastle.crypto.signers.Ed25519Signer

class WorldFrameException(message: String = "invalid world frame") : IOException(message)

// WorldRPCChannel 持有一个匿名 World v3 RPC 通道的双向 AES-256-GCM 密钥与连续序号。
class WorldRPCChannel(
    privateKey: X25519PrivateKeyParameters,
    hello: ByteArray,
    ready: ByteArray,
) {
    private val channelId: ByteArray
    private val sendingKey: KeyParameter
    private val receivingKey: KeyParameter
    private var sent: ULong = 0uL
    private var received: ULong = 0uL

    init {
        // 1. 校验握手长度，并以链接公钥验签服务器临时公钥与握手上下文。
        if (hello.size != HELLO_SIZE) throw WorldFrameException("invalid hello length")
        if (ready.size == 1) throw WorldFrameException("peer requires World v${ready[0].toUByte()}, client uses v3")
        if (ready.size != READY_SIZE) throw RuntimeTransportException.UntrustedTarget()

        val targetKey = hello.copyOfRange(19, 51)
        val serverEphemeral = ready.copyOfRange(0, 32)
        val signature = ready.copyOfRange(32, 96)

        val verified = try {
            val signer = Ed25519Signer()
            signer.init(false, Ed25519PublicKeyParameters(targetKey, 0))
            signer.update(PREAMBLE, 0, PREAMBLE.size)
            signer.update(hello, 0, hello.size)
            signer.update(serverEphemeral, 0, serverEphemeral.size)
            signer.verifySignature(signature)
        } catch (_: Exception) {
            false
        }
        if (!verified) throw RuntimeTransportException.UntrustedTarget()

        // 2. 执行 X25519 协商并用 HKDF-SHA256 派生客→服、服→客各 32 字节密钥。
        channelId = hello.copyOfRange(3, 19)
        val sharedSecret = ByteArray(32)
        try {
            val agreement = X25519Agreement()
            agreement.init(privateKey)
            agreement.calculateAgreement(X25519PublicKeyParameters(serverEphemeral, 0), sharedSecret, 0)
        } catch (_: Exception) {
            throw RuntimeTransportException.UntrustedTarget()
        }
        if (sharedSecret.all { it == 0.toByte() }) {
            throw RuntimeTransportException.UntrustedTarget()
        }

        val info = ByteArray(PREAMBLE.size + hello.size + ready.size)
        System.arraycopy(PREAMBLE, 0, info, 0, PREAMBLE.size)
        System.arraycopy(hello, 0, info, PREAMBLE.size, hello.size)
        System.arraycopy(ready, 0, info, PREAMBLE.size + hello.size, ready.size)

        val keyBytes = ByteArray(64)
        val hkdf = HKDFBytesGenerator(SHA256Digest())
        hkdf.init(HKDFParameters(sharedSecret, channelId, info))
        hkdf.generateBytes(keyBytes, 0, keyBytes.size)
        sharedSecret.fill(0)

        sendingKey = KeyParameter(keyBytes, 0, 32)
        receivingKey = KeyParameter(keyBytes, 32, 32)
        keyBytes.fill(0)
    }

    // 用下一发送序号加密一条完整明文，输出 seqLE64 || ciphertext || tag16。
    fun seal(plaintext: ByteArray): ByteArray {
        if (plaintext.size > MAXIMUM_PLAINTEXT_SIZE || sent == ULong.MAX_VALUE) {
            throw WorldFrameException("plaintext exceeds frame limit")
        }
        // 1. 添加编码标记，大消息仅在压缩后更短时使用裸 DEFLATE。
        val payload = if (plaintext.size > COMPRESSION_THRESHOLD) {
            val deflater = Deflater(Deflater.BEST_SPEED, true)
            try {
                val compressed = ByteArray(plaintext.size)
                deflater.setInput(plaintext)
                deflater.finish()
                val count = deflater.deflate(compressed, 1, plaintext.size - 1)
                if (deflater.finished()) {
                    compressed[0] = 1
                    compressed.copyOf(count + 1)
                } else null
            } finally {
                deflater.end()
            }
        } else null
        val encoded = payload ?: (byteArrayOf(0) + plaintext)
        // 2. 用下一发送序号加密标记与消息。
        val nextSeq = sent + 1uL
        val seqBytes = encodeLE64(nextSeq)
        val nonce = ByteArray(12)
        System.arraycopy(seqBytes, 0, nonce, 4, 8)

        val cipher = GCMBlockCipher.newInstance(AESEngine.newInstance())
        cipher.init(true, AEADParameters(sendingKey, TAG_BITS, nonce, channelId))
        val out = ByteArray(8 + cipher.getOutputSize(encoded.size))
        System.arraycopy(seqBytes, 0, out, 0, 8)
        var written = 8
        written += cipher.processBytes(encoded, 0, encoded.size, out, written)
        try {
            written += cipher.doFinal(out, written)
        } catch (error: InvalidCipherTextException) {
            throw WorldFrameException("seal failed: ${error.message}")
        }
        sent = nextSeq
        return if (written == out.size) out else out.copyOf(written)
    }

    // 校验帧长和严格连续序号，认证并解密后才推进接收序号。
    fun open(frame: ByteArray): ByteArray {
        if (frame.size < MINIMUM_FRAME_SIZE || frame.size > MAXIMUM_FRAME_SIZE || received == ULong.MAX_VALUE) {
            throw WorldFrameException("frame length out of range")
        }
        val seqNum = decodeLE64(frame)
        if (seqNum != received + 1uL) {
            throw WorldFrameException("unexpected frame sequence")
        }
        val nonce = ByteArray(12)
        System.arraycopy(frame, 0, nonce, 4, 8)

        val cipher = GCMBlockCipher.newInstance(AESEngine.newInstance())
        cipher.init(false, AEADParameters(receivingKey, TAG_BITS, nonce, channelId))
        val ciphertextLen = frame.size - 8
        val out = ByteArray(cipher.getOutputSize(ciphertextLen))
        var written = cipher.processBytes(frame, 8, ciphertextLen, out, 0)
        try {
            written += cipher.doFinal(out, written)
        } catch (_: InvalidCipherTextException) {
            throw WorldFrameException("frame authentication failed")
        }
        // 2. 按认证过的标记还原明文。
        val plaintext = when (out[0].toInt()) {
            0 -> out.copyOfRange(1, written)
            1 -> {
                val inflater = Inflater(true)
                try {
                    inflater.setInput(out, 1, written - 1)
                    val decoded = ByteArrayOutputStream()
                    val buffer = ByteArray(8192)
                    while (!inflater.finished()) {
                        val count = inflater.inflate(buffer)
                        if (count == 0 && !inflater.finished()) throw WorldFrameException("incomplete world DEFLATE stream")
                        if (decoded.size() + count > MAXIMUM_PLAINTEXT_SIZE) throw WorldFrameException("world message exceeds limit")
                        decoded.write(buffer, 0, count)
                    }
                    decoded.toByteArray()
                } catch (_: DataFormatException) {
                    throw WorldFrameException("invalid world DEFLATE stream")
                } finally {
                    inflater.end()
                }
            }
            else -> throw WorldFrameException("invalid world compression flag")
        }
        received = seqNum
        return plaintext
    }

    companion object {
        val PREAMBLE: ByteArray = "openvaala-world-e2ee/v3".toByteArray(Charsets.UTF_8)
        const val HELLO_SIZE = 83
        const val READY_SIZE = 96
        const val MINIMUM_FRAME_SIZE = 25
        const val MAXIMUM_PLAINTEXT_SIZE = 32 * 1024 * 1024
        const val MAXIMUM_FRAME_SIZE = MAXIMUM_PLAINTEXT_SIZE + 25
        private const val COMPRESSION_THRESHOLD = 16 * 1024
        private const val TAG_BITS = 128

        // 编码 83 字节 v3 匿名 RPC 握手消息：03 02 00 || id[16] || targetEd25519[32] || clientX25519[32]。
        fun hello(channelId: ByteArray, targetKey: ByteArray, ephemeralPublicKey: ByteArray): ByteArray {
            require(channelId.size == 16) { "channelId must be 16 bytes" }
            require(targetKey.size == 32) { "targetKey must be 32 bytes" }
            require(ephemeralPublicKey.size == 32) { "ephemeralPublicKey must be 32 bytes" }
            val out = ByteArray(HELLO_SIZE)
            out[0] = 3
            out[1] = 2
            out[2] = 0
            System.arraycopy(channelId, 0, out, 3, 16)
            System.arraycopy(targetKey, 0, out, 19, 32)
            System.arraycopy(ephemeralPublicKey, 0, out, 51, 32)
            return out
        }

        private fun encodeLE64(value: ULong): ByteArray =
            ByteBuffer.allocate(8).order(ByteOrder.LITTLE_ENDIAN).putLong(value.toLong()).array()

        private fun decodeLE64(frame: ByteArray): ULong =
            ByteBuffer.wrap(frame, 0, 8).order(ByteOrder.LITTLE_ENDIAN).long.toULong()
    }
}
