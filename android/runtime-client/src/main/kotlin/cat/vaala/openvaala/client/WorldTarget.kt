package cat.vaala.openvaala.client

import java.net.URI
import java.util.Base64
import kotlinx.serialization.KSerializer
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.SerializationException
import kotlinx.serialization.descriptors.SerialDescriptor
import kotlinx.serialization.encoding.Decoder
import kotlinx.serialization.encoding.Encoder
import kotlinx.serialization.json.Json

class WorldLinkException(message: String = "无效的远程访问链接") : IllegalArgumentException(message)

// WorldTarget 保存扫码确认的目标公钥与拨号入口，不包含 Runtime 凭据。
@Serializable(with = WorldTarget.Serializer::class)
data class WorldTarget(
    val name: String?,
    val node: String?,
    val domain: String?,
    val publicKey: ByteArray,
    val entries: Entries,
) {
    @Serializable
    data class Entries(
        @SerialName("direct_urls") val directUrls: List<String> = emptyList(),
        @SerialName("relays") val relays: List<String> = emptyList(),
    )

    init {
        // 1. 检查身份描述、公钥长度和入口地址；失败不泄露输入原文。
        if (publicKey.size != 32 ||
            (node != null && node.isNotEmpty() && !NODE_REGEX.matches(node)) ||
            (domain != null && domain.isNotEmpty() && !isWorldDomain(domain)) ||
            (entries.directUrls.isEmpty() && entries.relays.isEmpty()) ||
            (entries.directUrls + entries.relays).any { parseEntryUri(it) == null }
        ) {
            throw WorldLinkException()
        }
    }

    val displayName: String
        get() {
            if (!name.isNullOrEmpty()) return name
            if (!node.isNullOrEmpty() && !domain.isNullOrEmpty()) return "$node@$domain"
            return base64Url(publicKey).take(8)
        }

    override fun equals(other: Any?): Boolean {
        if (this === other) return true
        if (other !is WorldTarget) return false
        return name == other.name &&
            node == other.node &&
            domain == other.domain &&
            publicKey.contentEquals(other.publicKey) &&
            entries == other.entries
    }

    override fun hashCode(): Int {
        var result = name?.hashCode() ?: 0
        result = 31 * result + (node?.hashCode() ?: 0)
        result = 31 * result + (domain?.hashCode() ?: 0)
        result = 31 * result + publicKey.contentHashCode()
        result = 31 * result + entries.hashCode()
        return result
    }

    @Serializable
    private data class WirePayload(
        @SerialName("name") val name: String? = null,
        @SerialName("node") val node: String? = null,
        @SerialName("domain") val domain: String? = null,
        @SerialName("public_key") val publicKey: String,
        @SerialName("entries") val entries: WireEntries,
    )

    @Serializable
    private data class WireEntries(
        @SerialName("direct_urls") val directUrls: List<String>? = null,
        @SerialName("relays") val relays: List<String>? = null,
    )

    object Serializer : KSerializer<WorldTarget> {
        private val wireSerializer = WirePayload.serializer()
        override val descriptor: SerialDescriptor = wireSerializer.descriptor

        override fun deserialize(decoder: Decoder): WorldTarget {
            // 1. 链接解码和本地持久化共用同一套严格校验。
            val wire = wireSerializer.deserialize(decoder)
            if (!PUBLIC_KEY_BASE64_REGEX.matches(wire.publicKey)) {
                throw SerializationException("invalid world public key")
            }
            val decodedKey = try {
                Base64.getDecoder().decode(wire.publicKey)
            } catch (_: IllegalArgumentException) {
                throw SerializationException("invalid world public key")
            }
            return try {
                WorldTarget(
                    name = wire.name,
                    node = wire.node,
                    domain = wire.domain,
                    publicKey = decodedKey,
                    entries = Entries(
                        directUrls = wire.entries.directUrls ?: emptyList(),
                        relays = wire.entries.relays ?: emptyList(),
                    ),
                )
            } catch (error: WorldLinkException) {
                throw SerializationException(error.message, error)
            }
        }

        override fun serialize(encoder: Encoder, value: WorldTarget) {
            wireSerializer.serialize(
                encoder,
                WirePayload(
                    name = value.name,
                    node = value.node,
                    domain = value.domain,
                    publicKey = Base64.getEncoder().encodeToString(value.publicKey),
                    entries = WireEntries(
                        directUrls = value.entries.directUrls,
                        relays = value.entries.relays,
                    ),
                ),
            )
        }
    }

    companion object {
        private val NODE_REGEX = Regex("^[a-z0-9][a-z0-9_-]{0,62}$")
        private val DOMAIN_REGEX = Regex("^(\\[[0-9a-fA-F:.]+]|[a-z0-9.-]+)(?::([0-9]+))?$")
        private val DOMAIN_LABEL_REGEX = Regex("^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$")
        private val PUBLIC_KEY_BASE64_REGEX = Regex("^[A-Za-z0-9+/]{43}=$")
        private val BASE64_URL_REGEX = Regex("^[A-Za-z0-9_-]+$")
        private val ENTRY_PREFIX_REGEX = Regex("^(?i)(https?|wss?)://[^/]+")

        private val worldJson = Json { ignoreUnknownKeys = true }

        // 从远程链接读取目标和独立令牌；任何解析错误都不附带原始输入。
        fun parse(link: String): Pair<WorldTarget, String?> {
            // 1. 只读从首个 #world= 开始的表单字段，忽略页面 query。
            val marker = link.indexOf("#world=")
            if (marker == -1) throw WorldLinkException()
            var payload: String? = null
            var token: String? = null
            val fragment = link.substring(marker + 1)
            for (field in fragment.split('&')) {
                if (field.isEmpty()) continue
                val eq = field.indexOf('=')
                val key = formValue(if (eq == -1) field else field.substring(0, eq))
                val value = if (eq == -1) "" else formValue(field.substring(eq + 1))
                if (key == "world" && payload == null) payload = value
                if (key == "token" && token == null) token = value
            }

            // 2. 解码目标，分别交付档案字段和令牌。
            val rawPayload = payload ?: throw WorldLinkException()
            val bytes = decodeBase64Url(rawPayload) ?: throw WorldLinkException()
            val target = try {
                worldJson.decodeFromString(Serializer, bytes.decodeToString(throwOnInvalidSequence = true))
            } catch (_: Exception) {
                throw WorldLinkException()
            }
            return target to token
        }

        // 读取可用于 World 拨号的绝对地址，不改变其原串。
        internal fun parseEntryUri(raw: String): URI? {
            if (!ENTRY_PREFIX_REGEX.containsMatchIn(raw)) return null
            if (raw.any { it.isWhitespace() || it == '\\' || it == '?' || it == '#' }) return null
            val uri = try {
                URI(raw)
            } catch (_: Exception) {
                return null
            }
            val scheme = uri.scheme?.lowercase()
            if (scheme != "http" && scheme != "https" && scheme != "ws" && scheme != "wss") return null
            if (uri.host.isNullOrEmpty() || uri.rawUserInfo != null) return null
            if (uri.port != -1 && uri.port !in 0..65535) return null
            return uri
        }

        // domain 是否为 DNS 名或方括号 IPv6，可带 1..65535 端口？
        private fun isWorldDomain(domain: String): Boolean {
            val match = DOMAIN_REGEX.matchEntire(domain) ?: return false
            val portText = match.groupValues[2]
            if (portText.isNotEmpty()) {
                val port = portText.toIntOrNull() ?: return false
                if (port !in 1..65535) return false
            }
            val host = match.groupValues[1]
            if (host.startsWith("[")) {
                return ServerEndpointPolicy.parseIPv6Literal(host.substring(1, host.length - 1)) != null
            }
            return host.length <= 253 && host.split('.').all { DOMAIN_LABEL_REGEX.matches(it) }
        }

        internal fun base64Url(data: ByteArray): String =
            Base64.getUrlEncoder().withoutPadding().encodeToString(data)

        internal fun decodeBase64Url(raw: String): ByteArray? {
            if (!BASE64_URL_REGEX.matches(raw) || raw.length % 4 == 1) return null
            return try {
                Base64.getUrlDecoder().decode(raw)
            } catch (_: IllegalArgumentException) {
                null
            }
        }

        // 表单解码与 URLSearchParams 一样接受不完整的百分号转义：+→空格，%XX→字节。
        private fun formValue(raw: String): String {
            val bytes = raw.toByteArray(Charsets.UTF_8)
            val decoded = ByteArray(bytes.size)
            var out = 0
            var i = 0
            while (i < bytes.size) {
                val b = bytes[i]
                if (b == '%'.code.toByte() && i + 2 < bytes.size) {
                    val hi = hexNibble(bytes[i + 1])
                    val lo = hexNibble(bytes[i + 2])
                    if (hi != -1 && lo != -1) {
                        decoded[out++] = ((hi shl 4) or lo).toByte()
                        i += 3
                        continue
                    }
                }
                decoded[out++] = if (b == '+'.code.toByte()) ' '.code.toByte() else b
                i += 1
            }
            return String(decoded, 0, out, Charsets.UTF_8)
        }

        private fun hexNibble(byte: Byte): Int = when (val c = byte.toInt() and 0xFF) {
            in '0'.code..'9'.code -> c - '0'.code
            in 'a'.code..'f'.code -> c - 'a'.code + 10
            in 'A'.code..'F'.code -> c - 'A'.code + 10
            else -> -1
        }
    }
}
