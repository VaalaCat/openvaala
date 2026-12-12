package cat.vaala.openvaala.client

import java.net.URI
import java.util.Base64
import kotlinx.serialization.EncodeDefault
import kotlinx.serialization.ExperimentalSerializationApi
import kotlinx.serialization.KSerializer
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.SerializationException
import kotlinx.serialization.descriptors.SerialDescriptor
import kotlinx.serialization.encoding.Decoder
import kotlinx.serialization.encoding.Encoder

sealed interface ServerEndpoint {
    data class Direct(val address: String) : ServerEndpoint
    data class World(val target: WorldTarget) : ServerEndpoint
}

// ServerProfile 保存不含凭据的直连地址或 World 目标，ID 也是 Keystore 账号键。
@Serializable(with = ServerProfile.Serializer::class)
data class ServerProfile(
    val endpoint: ServerEndpoint,
    val name: String,
    val allowsLocalPlaintext: Boolean,
) {
    val id: String
        get() = when (endpoint) {
            is ServerEndpoint.Direct -> endpoint.address
            is ServerEndpoint.World -> "world:" + Base64.getEncoder().encodeToString(endpoint.target.publicKey)
        }

    val endpointName: String
        get() = when (val ep = endpoint) {
            is ServerEndpoint.Direct -> runCatching { URI(ep.address).host }.getOrNull() ?: id
            is ServerEndpoint.World -> ep.target.displayName
        }

    val displayName: String
        get() = name.ifEmpty { endpointName }

    constructor(address: String, name: String, allowsLocalPlaintext: Boolean) : this(
        endpoint = ServerEndpoint.Direct(DirectTransport.normalizeAddress(address, allowsLocalPlaintext)),
        name = name.trim(),
        allowsLocalPlaintext = allowsLocalPlaintext,
    )

    constructor(worldTarget: WorldTarget, name: String, allowsLocalPlaintext: Boolean) : this(
        endpoint = ServerEndpoint.World(worldTarget),
        name = name.trim(),
        allowsLocalPlaintext = allowsLocalPlaintext,
    )

    @OptIn(ExperimentalSerializationApi::class)
    @Serializable
    private data class WireProfile(
        @SerialName("address") @EncodeDefault(EncodeDefault.Mode.NEVER) val address: String? = null,
        @SerialName("worldTarget") @EncodeDefault(EncodeDefault.Mode.NEVER) val worldTarget: WorldTarget? = null,
        @SerialName("name") val name: String,
        @SerialName("allowsLocalPlaintext") val allowsLocalPlaintext: Boolean,
    )

    object Serializer : KSerializer<ServerProfile> {
        private val wireSerializer = WireProfile.serializer()
        override val descriptor: SerialDescriptor = wireSerializer.descriptor

        override fun deserialize(decoder: Decoder): ServerProfile {
            val wire = wireSerializer.deserialize(decoder)
            return when {
                wire.address != null && wire.worldTarget == null -> {
                    try {
                        ServerProfile(
                            address = wire.address,
                            name = wire.name,
                            allowsLocalPlaintext = wire.allowsLocalPlaintext,
                        )
                    } catch (error: RuntimeTransportException) {
                        throw SerializationException(error.message, error)
                    }
                }
                wire.address == null && wire.worldTarget != null -> {
                    ServerProfile(
                        worldTarget = wire.worldTarget,
                        name = wire.name,
                        allowsLocalPlaintext = wire.allowsLocalPlaintext,
                    )
                }
                else -> throw SerializationException("Expected a single server endpoint")
            }
        }

        override fun serialize(encoder: Encoder, value: ServerProfile) {
            val wire = when (val ep = value.endpoint) {
                is ServerEndpoint.Direct -> WireProfile(
                    address = ep.address,
                    worldTarget = null,
                    name = value.name,
                    allowsLocalPlaintext = value.allowsLocalPlaintext,
                )
                is ServerEndpoint.World -> WireProfile(
                    address = null,
                    worldTarget = ep.target,
                    name = value.name,
                    allowsLocalPlaintext = value.allowsLocalPlaintext,
                )
            }
            wireSerializer.serialize(encoder, wire)
        }
    }
}

sealed interface ServerLinkInput {
    data class Direct(val address: String, val token: String?) : ServerLinkInput
    data class World(val target: WorldTarget, val token: String?) : ServerLinkInput
}

// parseServerLink 辨认 World 远程链接或直连地址/Web 链接，坏 World 链接直接报错不退回直连。
fun parseServerLink(input: String): ServerLinkInput {
    // 1. 含 #world= 或放错位置的 world 参数先走 World 解析，失败直接报错。
    val trimmed = input.trim()
    if (trimmed.isEmpty()) throw RuntimeTransportException.InvalidAddress()
    if (trimmed.contains("#world=") || Regex("""[?&#]world=""").containsMatchIn(trimmed)) {
        val (target, token) = WorldTarget.parse(trimmed)
        return ServerLinkInput.World(target, token)
    }

    // 2. 无 scheme 时根据字面主机补 ws://（私网/回环/.local）或 wss://（其他）。
    val withScheme = if (trimmed.contains("://")) {
        trimmed
    } else {
        val probe = try {
            URI("http://$trimmed")
        } catch (_: Exception) {
            throw RuntimeTransportException.InvalidAddress()
        }
        val probeHost = probe.host?.takeIf { it.isNotEmpty() } ?: throw RuntimeTransportException.InvalidAddress()
        val scheme = if (ServerEndpointPolicy.isLocalHost(probeHost)) "ws" else "wss"
        "$scheme://$trimmed"
    }

    // 3. 解析并验证 scheme、路径及可选 query token。
    val uri = try {
        URI(withScheme)
    } catch (_: Exception) {
        throw RuntimeTransportException.InvalidAddress()
    }
    val rawScheme = uri.scheme?.lowercase()
    val host = uri.host
    if ((rawScheme != "ws" && rawScheme != "wss" && rawScheme != "http" && rawScheme != "https") ||
        host.isNullOrEmpty() ||
        uri.rawUserInfo != null
    ) {
        throw RuntimeTransportException.InvalidAddress()
    }
    val rawPath = uri.rawPath ?: ""
    val allowedPaths = setOf("", "/", "/api/v1/openvaala", "/web/v1", "/web/v1/")
    if (rawPath !in allowedPaths) {
        throw RuntimeTransportException.InvalidAddress()
    }
    val token = extractQueryToken(uri.rawFragment) ?: extractQueryToken(uri.rawQuery)

    // 4. 统一转为 ws/wss 与 /api/v1/openvaala，去掉默认端口。
    val wsScheme = if (rawScheme == "wss" || rawScheme == "https") "wss" else "ws"
    val defaultPort = if (wsScheme == "ws") 80 else 443
    val port = if (uri.port == -1 || uri.port == defaultPort) -1 else uri.port
    if (port != -1 && port !in 1..65535) {
        throw RuntimeTransportException.InvalidAddress()
    }
    val portSuffix = if (port == -1) "" else ":$port"
    val normalized = "$wsScheme://${host.lowercase()}$portSuffix/api/v1/openvaala"
    return ServerLinkInput.Direct(address = normalized, token = token)
}

private fun extractQueryToken(rawQuery: String?): String? {
    if (rawQuery.isNullOrEmpty()) return null
    for (part in rawQuery.split('&')) {
        val eq = part.indexOf('=')
        val key = decodeFormComponent(if (eq == -1) part else part.substring(0, eq))
        if (key == "token") {
            return if (eq == -1) "" else decodeFormComponent(part.substring(eq + 1))
        }
    }
    return null
}

private fun decodeFormComponent(raw: String): String {
    val bytes = raw.toByteArray(Charsets.UTF_8)
    val out = ByteArray(bytes.size)
    var pos = 0
    var i = 0
    while (i < bytes.size) {
        val b = bytes[i]
        if (b == '%'.code.toByte() && i + 2 < bytes.size) {
            val hi = Character.digit(bytes[i + 1].toInt() and 0xFF, 16)
            val lo = Character.digit(bytes[i + 2].toInt() and 0xFF, 16)
            if (hi >= 0 && lo >= 0) {
                out[pos++] = ((hi shl 4) or lo).toByte()
                i += 3
                continue
            }
        }
        out[pos++] = if (b == '+'.code.toByte()) ' '.code.toByte() else b
        i += 1
    }
    return String(out, 0, pos, Charsets.UTF_8)
}
