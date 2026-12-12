package cat.vaala.openvaala

import android.graphics.BitmapFactory
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import cat.vaala.openvaala.client.AttachmentException
import cat.vaala.openvaala.client.AttachmentFile
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertThrows
import org.junit.Test
import org.junit.runner.RunWith

@RunWith(AndroidJUnit4::class)
class AttachmentImportTest {
    @Test
    fun preservesSupportedImagesAndTranscodesOtherFormats() {
        val heic = InstrumentationRegistry.getInstrumentation().context.assets.open("attachment-sample.heic").use {
            it.readBytes()
        }
        data class ImageImport(val name: String, val mime: String, val data: ByteArray, val expectedMime: String)
        val imports = listOf(
            ImageImport("in.png", "image/png", ByteArray(MIB) { it.toByte() }, "image/png"),
            ImageImport("in.heic", "image/heic", heic, "image/jpeg"),
        )
        for ((name, mime, data, expectedMime) in imports) {
            val result = prepareImageAttachment(name, mime, data)
            assertEquals(name, expectedMime, result.mime)
            if (mime == expectedMime) {
                assertEquals(name, result.name)
                assertArrayEquals(data, result.data)
            } else {
                val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
                BitmapFactory.decodeByteArray(result.data, 0, result.data.size, bounds)
                assertEquals("in.jpg", result.name)
                assertEquals("image/jpeg", bounds.outMimeType)
                assertEquals(64, bounds.outWidth)
                assertEquals(64, bounds.outHeight)
            }
        }
    }

    @Test
    fun rejectsOversizedImageAndSkipsUploadsWhenCombinedImagesExceedBudget() {
        assertThrows(AttachmentException.FileTooLarge::class.java) {
            prepareImageAttachment("large.jpg", "image/jpeg", ByteArray(12 * MIB))
        }
        val draft = ComposerState()
        draft.addAttachment(AttachmentFile("notes.txt", "text/plain", "draft".encodeToByteArray()))
        repeat(2) {
            draft.addAttachment(prepareImageAttachment("$it.jpg", "image/jpeg", ByteArray(6 * MIB)))
        }
        assertThrows(AttachmentException.ImageBudgetExceeded::class.java) {
            runBlocking {
                draft.prepareMessageContent { error("超出图片预算时不应上传文件") }
            }
        }
    }

    private companion object {
        const val MIB = 1024 * 1024
    }
}
