package cat.vaala.openvaala

import android.content.ContentResolver
import android.content.SharedPreferences
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.Matrix
import android.net.Uri
import android.provider.OpenableColumns
import android.webkit.MimeTypeMap
import androidx.exifinterface.media.ExifInterface
import androidx.compose.runtime.Stable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import cat.vaala.openvaala.client.AttachmentException
import cat.vaala.openvaala.client.AttachmentFile
import cat.vaala.openvaala.protocol.Content
import cat.vaala.openvaala.protocol.FileRef
import cat.vaala.openvaala.protocol.InputID
import cat.vaala.openvaala.protocol.TextContent
import java.io.ByteArrayOutputStream
import java.io.IOException
import java.io.InputStream
import java.util.UUID
import kotlin.math.roundToInt
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

data class ComposerSlashCandidate(val command: String, val description: String = "")

class ComposerAttachment internal constructor(
    val name: String,
    val mime: String,
    val file: AttachmentFile? = null,
    val content: Content? = null,
) {
    internal var uploadedRef: FileRef? = null
}

// 输入栏持有本对话的正文、内存附件与斜杠候选。
@Stable
class ComposerState(
    initialText: String = "",
    val placeholder: String = "发送消息",
    private val draftPreferences: SharedPreferences? = null,
    private val draftKey: String? = null,
) {
    private var draftText by mutableStateOf(
        draftKey?.let { draftPreferences?.getString(it, null) } ?: initialText,
    )
    var draftRevision by mutableLongStateOf(0L)
        private set

    private var importGeneration = 0L
    private var firstValidImport = 0L
    private var inputId: InputID? = draftKey?.takeIf { draftText.isNotBlank() }?.let {
        draftPreferences?.getString("$it/input_id", null)
    }

    var text: String
        get() = draftText
        set(value) {
            // 1. 更新正文并保存到对应的对话草稿。
            if (value == draftText) return
            draftText = value
            inputId = null
            draftRevision++
            draftKey?.let { key ->
                draftPreferences?.edit()?.apply {
                    remove("$key/input_id")
                    if (value.isEmpty()) remove(key) else putString(key, value)
                }?.apply()
            }
        }

    private var draftAttachments by mutableStateOf<List<ComposerAttachment>>(emptyList())
    var attachments: List<ComposerAttachment>
        get() = draftAttachments
        private set(value) {
            if (draftAttachments == value) return
            draftAttachments = value
            draftRevision++
            inputId = null
            if (draftKey != null) draftPreferences?.edit()?.remove("$draftKey/input_id")?.apply()
        }
    var slashCandidates: List<ComposerSlashCandidate> by mutableStateOf(emptyList())
    var isRunning by mutableStateOf(false)
    var isBusy by mutableStateOf(false)
    var canSendOverride by mutableStateOf(true)

    var allowsSideConversation by mutableStateOf(false)
    internal val sideQuestion: String? get() = if (allowsSideConversation) parseSideQuestion(text) else null

    // 清除已使用的命令前缀，不影响并发编辑或附件。
    internal fun clearSideCommand(submitted: String) {
        // 1. 只移除仍在输入栏开头的原稿。
        if (text.startsWith(submitted)) text = text.removePrefix(submitted)
    }

    internal fun discardDraft() {
        // 1. 删除本对话的本地草稿和附件。
        firstValidImport = ++importGeneration
        text = ""
        attachments = emptyList()
    }

    val hasInput: Boolean get() = text.isNotBlank() || attachments.isNotEmpty()
    val canSend: Boolean get() = canSendOverride && !isBusy && hasInput

    val matchingSlashCandidates: List<ComposerSlashCandidate>
        get() {
            if (!text.startsWith('/') || text.any(Char::isWhitespace)) return emptyList()
            val prefix = text.drop(1)
            val candidates = if (allowsSideConversation) {
                listOf(ComposerSlashCandidate("/btw", "从主对话开一个临时旁支")) + slashCandidates.filterNot { it.command == "/btw" }
            } else slashCandidates
            return candidates.filter { it.command.removePrefix("/").startsWith(prefix, ignoreCase = true) }
        }

    // 把选中的命令填入输入栏。
    fun selectSlashCandidate(candidate: ComposerSlashCandidate) {
        // 1. 替换补全文字并留出命令参数的位置。
        text = "/${candidate.command.removePrefix("/")} "
    }

    // 将本地文件留在当前草稿中。
    fun addAttachment(file: AttachmentFile) {
        // 1. 追加文件，不保存附件字节到磁盘。
        attachments += ComposerAttachment(file.name, file.mime, file = file)
    }

    // 将指定附件移出草稿。
    fun removeAttachment(attachment: ComposerAttachment) {
        // 1. 移除用户选中的附件。
        attachments -= attachment
    }

    // 读取选择器或接收器交来的内容，再把附件追加到草稿。
    suspend fun importAttachments(resolver: ContentResolver, uris: List<Uri>, imagesOnly: Boolean = false) {
        // 1. 在后台读取 URI 内容并处理图片格式。
        val generation = importGeneration
        val imported = withContext(Dispatchers.IO) {
            uris.mapNotNull { readPickedAttachment(resolver, it, imagesOnly) }
        }
        // 2. 将这次导入的附件按原顺序追加到输入栏。
        if (generation < firstValidImport) return
        attachments += imported.map { ComposerAttachment(it.name, it.mime, file = it) }
    }

    // 发送前捕获草稿；只保存能随纯文字草稿一起恢复的编号。
    internal fun captureSubmission(): ComposerSubmission {
        val id = inputId ?: UUID.randomUUID().toString().also {
            inputId = it
            if (draftKey != null && attachments.isEmpty()) {
                draftPreferences?.edit()?.putString("$draftKey/input_id", it)?.apply()
            }
        }
        return ComposerSubmission(id, text, attachments, ++importGeneration)
    }

    // 收到发送成功结果后移除已发送的草稿内容。
    internal fun clearSentDraft(sent: ComposerSubmission) {
        // 1. 清掉没有改变的正文和已发送的附件，保留后来追加的附件。
        firstValidImport = maxOf(firstValidImport, sent.importCutoff)
        if (inputId != null && inputId != sent.inputId) return
        text = when {
            text == sent.text -> ""
            sent.text.isNotBlank() && text.startsWith(sent.text) -> text.removePrefix(sent.text).trimStart()
            else -> text
        }
        attachments -= sent.attachments.toSet()
    }

    // 把首条发送期间追加的内容移入已创建的对话。
    internal fun moveDraftTo(target: ComposerState) {
        // 1. 合并目标已有的草稿，再清空新建页。
        if (text.isNotEmpty()) target.text = if (target.text.isEmpty()) text else "${target.text}\n\n$text"
        target.attachments += attachments
        discardDraft()
    }

    // 将服务端交还的正文和附件放回草稿。
    fun restoreWithdrawnInput(content: List<Content>, draftRevisionBeforeWithdraw: Long) {
        // 1. 将取回的正文合并到输入栏；等候期间的编辑仍保留。
        val withdrawnText = content.filterIsInstance<Content.Text>()
            .mapNotNull { it.payload?.text }.filter { it.isNotEmpty() }.joinToString("\n\n")
        if (withdrawnText.isNotEmpty()) {
            val unchangedBlankDraft = draftRevision == draftRevisionBeforeWithdraw && text.isBlank()
            text = if (text.isEmpty() || unchangedBlankDraft) {
                withdrawnText
            } else {
                "$text\n\n$withdrawnText"
            }
        }

        // 2. 恢复图片和已有的文件引用。
        attachments += content.mapNotNull { part ->
            when (part) {
                is Content.Image -> part.payload?.let {
                    val mime = it.dataURL.substringAfter("data:", "").substringBefore(';').substringBefore(',')
                    ComposerAttachment(it.alt ?: "图片", mime, content = part)
                }
                is Content.File -> part.payload?.let { ComposerAttachment(it.name, it.mime, content = part) }
                else -> null
            }
        }
    }
}

// 一次发送使用的正文和附件；文件上传后的引用仍回填到原附件。
internal class ComposerSubmission(
    val inputId: InputID,
    val text: String,
    val attachments: List<ComposerAttachment>,
    // 发送开始前仍在读取的附件，在确认成功后不再写入下一条草稿。
    val importCutoff: Long,
) {
    // 校验内联图片，上传未取得引用的文件，再组装消息正文。
    suspend fun prepareMessageContent(upload: suspend (AttachmentFile) -> FileRef): List<Content> {
        // 1. 读取本次草稿并校验所有内联图片的总量。
        val messageAttachments = withContext(Dispatchers.Default) {
            val parts = attachments.map { attachment ->
                val image = attachment.file?.takeIf { it.mime.startsWith("image/") }
                attachment to (attachment.content ?: image?.inlineImage())
            }
            AttachmentFile.checkImageBudget(parts.mapNotNull { it.second })
            parts
        }

        // 2. 依次追加图片和文件引用，并逐个记下上传成功的引用。
        return buildList {
            if (text.isNotBlank()) add(Content.Text(TextContent(text = text)))
            for ((attachment, content) in messageAttachments) {
                if (content != null) {
                    add(content)
                    continue
                }
                val file = attachment.file ?: throw AttachmentException.Unreadable()
                val ref = attachment.uploadedRef ?: upload(file).also { attachment.uploadedRef = it }
                add(Content.File(ref))
            }
        }
    }
}

// 读取 Android 交来的内容 URI，并按附件类型准备待发送字节。
private suspend fun readPickedAttachment(resolver: ContentResolver, uri: Uri, imagesOnly: Boolean): AttachmentFile? {
    if (uri.scheme != ContentResolver.SCHEME_CONTENT) throw AttachmentException.Unreadable()
    try {
        // 1. 用提供者给出的名称和 MIME 识别附件。
        val name = resolver.query(uri, arrayOf(OpenableColumns.DISPLAY_NAME), null, null, null)?.use { cursor ->
            if (cursor.moveToFirst()) {
                val column = cursor.getColumnIndex(OpenableColumns.DISPLAY_NAME)
                if (column >= 0) cursor.getString(column) else null
            } else null
        } ?: if (imagesOnly) "图片" else "附件"
        val mime = resolver.getType(uri)?.substringBefore(';')?.lowercase()
            ?.takeUnless { it == "application/octet-stream" || it == "image/*" }
            ?: MimeTypeMap.getSingleton().getMimeTypeFromExtension(name.substringAfterLast('.', "").lowercase())
            ?: if (imagesOnly) "image/unknown" else "application/octet-stream"
        val isImage = mime.startsWith("image/")
        if (imagesOnly && !isImage) return null

        // 2. 图片先采样和压缩，普通文件按原始字节限制读取。
        fun open() = resolver.openInputStream(uri) ?: throw AttachmentException.Unreadable()
        if (isImage) return prepareImageAttachment(name, ::open)
        val data = open().readAtMost(AttachmentFile.BYTE_LIMIT) ?: throw AttachmentException.FileTooLarge()
        return AttachmentFile(name, mime, data)
    } catch (_: IOException) {
        throw AttachmentException.Unreadable()
    } catch (_: SecurityException) {
        throw AttachmentException.Unreadable()
    } catch (_: IllegalArgumentException) {
        throw AttachmentException.Unreadable()
    }
}

// 在 IO 线程使用输入流，取消时立即关闭正在读取的流。
private suspend fun <T> InputStream.readAttachment(block: (InputStream) -> T): T =
    suspendCancellableCoroutine { continuation ->
        continuation.invokeOnCancellation { try { close() } catch (_: IOException) {} }
        continuation.resumeWith(runCatching { use(block) })
    }

private suspend fun InputStream.readAtMost(limit: Int): ByteArray? = readAttachment { input ->
    val buffer = ByteArray(DEFAULT_BUFFER_SIZE)
    val output = ByteArrayOutputStream()
    while (true) {
        val count = input.read(buffer)
        if (count == -1) break
        if (output.size() + count > limit) return@readAttachment null
        output.write(buffer, 0, count)
    }
    output.toByteArray()
}

private const val IMAGE_MAX_SIDE = 2048
private const val IMAGE_TARGET_BYTES = 1024 * 1024

// 读取图片尺寸，保留达标原图，其余按方向采样并编码首帧。
internal suspend fun prepareImageAttachment(name: String, open: () -> InputStream): AttachmentFile {
    // 1. 从实际格式和尺寸判断是否可原样内联。
    val options = BitmapFactory.Options().apply { inJustDecodeBounds = true }
    open().readAttachment { BitmapFactory.decodeStream(it, null, options) }
    if (options.outWidth <= 0 || options.outHeight <= 0) throw AttachmentException.Unreadable()
    val originalSide = maxOf(options.outWidth, options.outHeight)
    val mime = options.outMimeType
    if (originalSide <= IMAGE_MAX_SIDE && mime in listOf("image/jpeg", "image/png", "image/webp", "image/gif")) {
        open().readAtMost(IMAGE_TARGET_BYTES)?.let { return AttachmentFile(name, mime, it) }
    }

    // 2. 按长边采样解码，将 EXIF 镜像和旋转应用到像素。
    val orientation = open().readAttachment { input ->
        val exif = try { ExifInterface(input) } catch (_: IOException) { null }
        Matrix().apply {
            if (exif?.isFlipped == true) setScale(-1f, 1f)
            postRotate(exif?.rotationDegrees?.toFloat() ?: 0f)
        }
    }
    options.inJustDecodeBounds = false
    options.inSampleSize = 1
    while (originalSide / options.inSampleSize >= IMAGE_MAX_SIDE * 2) options.inSampleSize *= 2
    val decoded = open().readAttachment { BitmapFactory.decodeStream(it, null, options) }
        ?: throw AttachmentException.Unreadable()
    // 3. 先看采样原图的像素，不把变换矩阵产生的半透明边缘算作原图透明度。
    val row = IntArray(decoded.width)
    val transparent = decoded.hasAlpha() && (0 until decoded.height).any { y ->
        decoded.getPixels(row, 0, decoded.width, 0, y, decoded.width, 1)
        row.any { (it ushr 24) != 255 }
    }
    val longSide = maxOf(decoded.width, decoded.height)
    val scale = minOf(1f, IMAGE_MAX_SIDE.toFloat() / longSide)
    orientation.postScale(scale, scale)
    var bitmap = Bitmap.createBitmap(decoded, 0, 0, decoded.width, decoded.height, orientation, true)
    if (bitmap !== decoded) decoded.recycle()
    try {
        // 4. 透明图保留 alpha，普通照片先降质量再缩尺寸。
        val format = if (transparent) Bitmap.CompressFormat.PNG else Bitmap.CompressFormat.JPEG
        val suffix = if (transparent) "png" else "jpg"
        val outputMime = if (transparent) "image/png" else "image/jpeg"
        var quality = 85
        val output = ByteArrayOutputStream()
        while (true) {
            currentCoroutineContext().ensureActive()
            output.reset()
            if (!bitmap.compress(format, quality, output)) throw AttachmentException.Unreadable()
            if (output.size() <= IMAGE_TARGET_BYTES) {
                return AttachmentFile("${name.substringBeforeLast('.')}.$suffix", outputMime, output.toByteArray())
            }
            if (!transparent && quality == 85) {
                quality = 65
                continue
            }
            val smaller = Bitmap.createScaledBitmap(bitmap, maxOf(1, (bitmap.width * 0.75).roundToInt()),
                maxOf(1, (bitmap.height * 0.75).roundToInt()), true)
            bitmap.recycle()
            bitmap = smaller
        }
    } finally {
        bitmap.recycle()
    }
}

// 识别开头完整且大小写准确的 /btw，返回可为空的首问。
internal fun parseSideQuestion(text: String): String? {
    // 1. 检查命令和词尾，再去掉问题两端的空白。
    if (!text.startsWith("/btw") || (text.length > 4 && !text[4].isWhitespace())) return null
    return text.substring(4).trim()
}
