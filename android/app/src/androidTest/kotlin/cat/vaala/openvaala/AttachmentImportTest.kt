package cat.vaala.openvaala

import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.Color
import android.util.Base64
import androidx.exifinterface.media.ExifInterface
import androidx.core.content.FileProvider
import java.io.File
import kotlin.random.Random
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import cat.vaala.openvaala.client.AttachmentException
import cat.vaala.openvaala.client.AttachmentFile
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith

@RunWith(AndroidJUnit4::class)
class AttachmentImportTest {
    @Test
    fun preservesSupportedImagesAndTranscodesOtherFormats() = runBlocking(Dispatchers.IO) {
        val heic = InstrumentationRegistry.getInstrumentation().context.assets.open("attachment-sample.heic").use {
            it.readBytes()
        }
        data class ImageImport(val name: String, val mime: String, val data: ByteArray, val expectedMime: String)
        val imports = listOf(
            ImageImport("in.png", "image/png", Base64.decode(FixtureRuntime.SAMPLE_IMAGE_DATA_URL.substringAfter(','), Base64.DEFAULT), "image/png"),
            ImageImport("in.heic", "image/heic", heic, "image/jpeg"),
        )
        for ((name, mime, data, expectedMime) in imports) {
            val result = prepareImageAttachment(name) { data.inputStream() }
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
    fun scalesLongSideAndByteSizePreservingTransparencyAndExifOrientation() = runBlocking(Dispatchers.IO) {
        val context = InstrumentationRegistry.getInstrumentation().targetContext
        val folder = File(context.cacheDir, "shared-images/test-${System.nanoTime()}").apply { mkdirs() }
        try {
            for (scenario in listOf("wide", "noise", "transparent", "rotated", "large-source")) {
                val rotated = scenario == "rotated"
                val noise = scenario == "noise"
                val original = Bitmap.createBitmap(if (noise) 1024 else 3200, if (noise) 1024 else 320, Bitmap.Config.ARGB_8888)
                val file = File(folder, if (rotated) "rotated.jpg" else "$scenario.png")
                try {
                    original.eraseColor(if (scenario == "transparent") Color.TRANSPARENT else Color.RED)
                    if (noise) {
                        val random = Random(123)
                        val pixels = IntArray(1024 * 1024) { random.nextInt() or Color.BLACK }
                        original.setPixels(pixels, 0, 1024, 0, 0, 1024, 1024)
                    }
                    file.outputStream().use { stream ->
                        original.compress(if (rotated) Bitmap.CompressFormat.JPEG else Bitmap.CompressFormat.PNG, 95, stream)
                        if (scenario == "large-source") repeat(11) { stream.write(ByteArray(MIB)) }
                    }
                } finally {
                    original.recycle()
                }
                if (noise) assertTrue(file.length() > MIB)
                if (rotated) ExifInterface(file).apply {
                    setAttribute(ExifInterface.TAG_ORIENTATION, ExifInterface.ORIENTATION_ROTATE_90.toString())
                    saveAttributes()
                }
                val uri = FileProvider.getUriForFile(context, "${context.packageName}.fileprovider", file)
                val draft = ComposerState()
                draft.importAttachments(context.contentResolver, listOf(uri))
                val image = requireNotNull(draft.attachments.single().file)
                assertTrue(image.data.size <= MIB)
                val bounds = BitmapFactory.Options()
                val result = BitmapFactory.decodeByteArray(image.data, 0, image.data.size, bounds)
                try {
                    assertEquals(image.mime, bounds.outMimeType)
                    assertEquals(scenario, if (scenario == "transparent") "image/png" else "image/jpeg", image.mime)
                    assertTrue(maxOf(result.width, result.height) <= 2048)
                    if (!noise) assertEquals(2048, if (rotated) result.height else result.width)
                    if (scenario == "transparent") assertEquals(0, Color.alpha(result.getPixel(0, 0)))
                } finally {
                    result.recycle()
                }
            }
        } finally {
            folder.deleteRecursively()
        }
    }

    @Test
    fun importingWhileEditingKeepsBothBatchesUnlessDraftIsDiscarded() = runBlocking {
        val context = InstrumentationRegistry.getInstrumentation().targetContext
        val file = File(context.cacheDir, "shared-images/import-${System.nanoTime()}.png")
        file.parentFile?.mkdirs()
        file.writeBytes(Base64.decode(FixtureRuntime.SAMPLE_IMAGE_DATA_URL.substringAfter(','), Base64.DEFAULT))
        try {
            val uri = FileProvider.getUriForFile(context, "${context.packageName}.fileprovider", file)
            for (discard in listOf(false, true)) {
                val draft = ComposerState(initialText = "正在编辑")
                val jobs = List(2) {
                    launch(start = CoroutineStart.UNDISPATCHED) { draft.importAttachments(context.contentResolver, listOf(uri)) }
                }
                if (discard) draft.discardDraft()
                draft.text = "继续写"
                jobs.forEach { it.join() }
                assertEquals("继续写", draft.text)
                assertEquals(if (discard) 0 else 2, draft.attachments.size)
            }
        } finally {
            file.delete()
        }
    }

    @Test
    fun rejectsOversizedFilesAndSkipsUploadsWhenCombinedImagesExceedBudget() {
        assertThrows(AttachmentException.FileTooLarge::class.java) {
            AttachmentFile("large.bin", "application/octet-stream", ByteArray(12 * MIB))
        }
        val draft = ComposerState()
        draft.addAttachment(AttachmentFile("notes.txt", "text/plain", "draft".encodeToByteArray()))
        repeat(2) {
            draft.addAttachment(AttachmentFile("$it.jpg", "image/jpeg", ByteArray(6 * MIB)))
        }
        assertThrows(AttachmentException.ImageBudgetExceeded::class.java) {
            runBlocking {
                draft.captureSubmission().prepareMessageContent { error("超出图片预算时不应上传文件") }
            }
        }
    }

    private companion object {
        const val MIB = 1024 * 1024
    }
}
