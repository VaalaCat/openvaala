package cat.vaala.openvaala.client

import org.bouncycastle.crypto.digests.SHA256Digest

// RelayRouting 按目标公钥从发现结果中为拨号选出最多两个中继实例。
object RelayRouting {
    private val DOMAIN_PREFIX = "openvaala-relay-hrw/v1".toByteArray(Charsets.UTF_8)

    fun selectInstances(instances: List<String>, targetKey: ByteArray): List<String> {
        // 1. 按原始实例地址计算 SHA-256 得分，以无符号字节降序、原始 UTF-8 升序排序，取前两名。
        if (instances.isEmpty()) return emptyList()
        return instances
            .map { instance -> instance to score(instance, targetKey) }
            .sortedWith { lhs, rhs ->
                val digestOrder = compareUnsignedBytes(rhs.second, lhs.second)
                if (digestOrder != 0) digestOrder
                else compareUnsignedBytes(
                    lhs.first.toByteArray(Charsets.UTF_8),
                    rhs.first.toByteArray(Charsets.UTF_8),
                )
            }
            .take(2)
            .map { it.first }
    }

    private fun score(instance: String, targetKey: ByteArray): ByteArray {
        val instanceBytes = instance.toByteArray(Charsets.UTF_8)
        val digest = SHA256Digest()
        digest.update(DOMAIN_PREFIX, 0, DOMAIN_PREFIX.size)
        digest.update(0.toByte())
        digest.update(instanceBytes, 0, instanceBytes.size)
        digest.update(0.toByte())
        digest.update(targetKey, 0, targetKey.size)
        val out = ByteArray(digest.digestSize)
        digest.doFinal(out, 0)
        return out
    }

    private fun compareUnsignedBytes(a: ByteArray, b: ByteArray): Int {
        val minLen = minOf(a.size, b.size)
        for (i in 0 until minLen) {
            val diff = (a[i].toInt() and 0xFF) - (b[i].toInt() and 0xFF)
            if (diff != 0) return diff
        }
        return a.size - b.size
    }
}
