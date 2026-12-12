package cat.vaala.openvaala.client

import okhttp3.HttpUrl
import okhttp3.Interceptor
import okhttp3.Response

// ServerEndpointPolicy 在应用层逐请求拦截不符合明文策略的 HTTP/WS 请求，绝不信任自定义 CA 或触发 DNS 解析。
class ServerEndpointPolicy(private val allowsLocalPlaintext: Boolean) : Interceptor {
    fun isAllowed(url: HttpUrl): Boolean =
        url.isHttps || (allowsLocalPlaintext && isLocalHost(url.host))

    override fun intercept(chain: Interceptor.Chain): Response {
        val request = chain.request()
        if (!isAllowed(request.url)) {
            throw RuntimeTransportException.InsecureAddress()
        }
        return chain.proceed(request)
    }

    companion object {
        // 目标主机字面量是否属于回环、局域网私有网段或 .local？不查 DNS。
        fun isLocalHost(host: String): Boolean {
            // 1. 规范化大小写与尾点，识别 localhost 与 .local。
            var normalized = host.lowercase()
            if (normalized.endsWith(".")) {
                normalized = normalized.dropLast(1)
            }
            if (normalized.isEmpty()) return false
            if (normalized == "localhost" || normalized.endsWith(".local")) return true

            // 2. 检查 IPv4 字面量（10/8、127/8、169.254/16、172.16/12、192.168/16），不放行 100.64/10。
            val ipv4 = parseIPv4Literal(normalized)
            if (ipv4 != null) {
                val b0 = ipv4[0].toInt() and 0xFF
                val b1 = ipv4[1].toInt() and 0xFF
                return when {
                    b0 == 10 -> true
                    b0 == 127 -> true
                    b0 == 169 && b1 == 254 -> true
                    b0 == 172 && b1 in 16..31 -> true
                    b0 == 192 && b1 == 168 -> true
                    else -> false
                }
            }

            // 3. 检查 IPv6 字面量（::1、fc00::/7 ULA、fe80::/10 链路本地）。
            val bare = normalized.removePrefix("[").removeSuffix("]")
            val ipv6 = parseIPv6Literal(bare)
            if (ipv6 != null) {
                val isLoopback = (0 until 15).all { ipv6[it] == 0.toByte() } && ipv6[15] == 1.toByte()
                val b0 = ipv6[0].toInt() and 0xFF
                val b1 = ipv6[1].toInt() and 0xFF
                val isUla = (b0 and 0xFE) == 0xFC
                val isLinkLocal = b0 == 0xFE && (b1 and 0xC0) == 0x80
                return isLoopback || isUla || isLinkLocal
            }
            return false
        }

        // 解析标准四段十进制 IPv4 字面量，拒绝前导零歧义与非数字输入。
        internal fun parseIPv4Literal(host: String): ByteArray? {
            val parts = host.split('.')
            if (parts.size != 4) return null
            val out = ByteArray(4)
            for (i in 0 until 4) {
                val part = parts[i]
                if (part.isEmpty() || part.length > 3) return null
                if (part.length > 1 && part[0] == '0') return null
                var value = 0
                for (ch in part) {
                    if (ch !in '0'..'9') return null
                    value = value * 10 + (ch - '0')
                }
                if (value > 255) return null
                out[i] = value.toByte()
            }
            return out
        }

        // 纯字面量解析 IPv6 地址（含 :: 压缩和尾段 IPv4 映射），绝不调用 DNS。
        internal fun parseIPv6Literal(input: String): ByteArray? {
            if (input.isEmpty() || !input.contains(':')) return null
            // 剥离合法链路本地 zone id（如 fe80::1%wlan0）前只接受主体 IPv6；若含非法字符拒绝。
            val raw = input.substringBefore('%')
            if (raw.isEmpty()) return null
            val doubleColon = raw.indexOf("::")
            if (doubleColon != -1 && raw.indexOf("::", doubleColon + 2) != -1) return null

            val headGroups = mutableListOf<Int>()
            val tailGroups = mutableListOf<Int>()

            fun parseGroups(segment: String, target: MutableList<Int>, allowIPv4Tail: Boolean): Boolean {
                if (segment.isEmpty()) return true
                val parts = segment.split(':')
                for (index in parts.indices) {
                    val part = parts[index]
                    if (part.isEmpty()) return false
                    if (part.contains('.')) {
                        if (!allowIPv4Tail || index != parts.lastIndex) return false
                        val ipv4 = parseIPv4Literal(part) ?: return false
                        target.add(((ipv4[0].toInt() and 0xFF) shl 8) or (ipv4[1].toInt() and 0xFF))
                        target.add(((ipv4[2].toInt() and 0xFF) shl 8) or (ipv4[3].toInt() and 0xFF))
                    } else {
                        if (part.length > 4) return false
                        val value = part.toIntOrNull(16) ?: return false
                        if (value !in 0..0xFFFF) return false
                        target.add(value)
                    }
                }
                return true
            }

            if (doubleColon == -1) {
                if (!parseGroups(raw, headGroups, allowIPv4Tail = true)) return null
                if (headGroups.size != 8) return null
            } else {
                val headPart = raw.substring(0, doubleColon)
                val tailPart = raw.substring(doubleColon + 2)
                if (!parseGroups(headPart, headGroups, allowIPv4Tail = false)) return null
                if (!parseGroups(tailPart, tailGroups, allowIPv4Tail = true)) return null
                if (headGroups.size + tailGroups.size >= 8) return null
            }

            val bytes = ByteArray(16)
            var pos = 0
            for (g in headGroups) {
                bytes[pos++] = (g ushr 8).toByte()
                bytes[pos++] = (g and 0xFF).toByte()
            }
            val zeroGroups = 8 - headGroups.size - tailGroups.size
            pos += zeroGroups * 2
            for (g in tailGroups) {
                bytes[pos++] = (g ushr 8).toByte()
                bytes[pos++] = (g and 0xFF).toByte()
            }
            return bytes
        }
    }
}
