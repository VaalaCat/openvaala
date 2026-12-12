package cat.vaala.openvaala.client

import org.junit.jupiter.api.Assertions.assertThrows
import org.junit.jupiter.api.Test

class AttachmentsTest {
    @Test
    fun imageBudgetCountsDecodedBytes() {
        val file = AttachmentFile(name = "one.png", mime = "image/png", data = ByteArray(5 * 1024 * 1024))
        val image = file.inlineImage()
        // 10 MiB 刚好在上限内。
        AttachmentFile.checkImageBudget(listOf(image, image))
        // 15 MiB 超过上限必须报错。
        assertThrows(AttachmentException.ImageBudgetExceeded::class.java) {
            AttachmentFile.checkImageBudget(listOf(image, image, image))
        }
        // 单文件超过 10 MiB 拒绝构造。
        assertThrows(AttachmentException.FileTooLarge::class.java) {
            AttachmentFile(name = "huge.bin", mime = "application/octet-stream", data = ByteArray(AttachmentFile.BYTE_LIMIT + 1))
        }
    }
}
