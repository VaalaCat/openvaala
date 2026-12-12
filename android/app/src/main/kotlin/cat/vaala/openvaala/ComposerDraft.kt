package cat.vaala.openvaala

import android.content.ContentResolver
import android.content.SharedPreferences
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.ImageDecoder
import android.net.Uri
import android.os.Build
import android.provider.OpenableColumns
import android.webkit.MimeTypeMap
import androidx.compose.runtime.Stable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import cat.vaala.openvaala.client.AttachmentException
import cat.vaala.openvaala.client.AttachmentFile
import cat.vaala.openvaala.protocol.Content
import cat.vaala.openvaala.protocol.FileRef
import cat.vaala.openvaala.protocol.TextContent
import java.io.ByteArrayOutputStream
import java.io.IOException
import java.nio.ByteBuffer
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

    var text: String
        get() = draftText
        set(value) {
            // 1. 更新正文并保存到对应的对话草稿。
            if (value == draftText) return
            draftText = value
            draftRevision++
            draftKey?.let { key ->
                draftPreferences?.edit()?.apply {
                    if (value.isEmpty()) remove(key) else putString(key, value)
                }?.apply()
            }
        }

    var attachments: List<ComposerAttachment> by mutableStateOf(emptyList())
        private set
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
        val imported = withContext(Dispatchers.IO) {
            uris.mapNotNull { readPickedAttachment(resolver, it, imagesOnly) }
        }
        // 2. 将这次导入的附件按原顺序追加到输入栏。
        attachments += imported.map { ComposerAttachment(it.name, it.mime, file = it) }
    }

    // 校验内联图片，上传未取得引用的文件，再组装消息正文。
    suspend fun prepareMessageContent(upload: suspend (AttachmentFile) -> FileRef): List<Content> {
        // 1. 读取本次草稿并校验所有内联图片的总量。
        val messageText = text
        val draftAttachments = attachments
        val messageAttachments = withContext(Dispatchers.Default) {
            val parts = draftAttachments.map { attachment ->
                val image = attachment.file?.takeIf { it.mime.startsWith("image/") }
                attachment to (attachment.content ?: image?.inlineImage())
            }
            AttachmentFile.checkImageBudget(parts.mapNotNull { it.second })
            parts
        }

        // 2. 依次追加图片和文件引用，并逐个记下上传成功的引用。
        return buildList {
            if (messageText.isNotBlank()) add(Content.Text(TextContent(text = messageText)))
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

    // 收到发送成功结果后移除已发送的草稿内容。
    fun clearSentDraft(text: String, sentAttachments: List<ComposerAttachment>) {
        // 1. 清掉没有改变的正文和已发送的附件，保留后来追加的附件。
        if (this.text == text) this.text = ""
        attachments -= sentAttachments.toSet()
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

// 读取 Android 交来的内容 URI，并按附件类型准备待发送字节。
private fun readPickedAttachment(resolver: ContentResolver, uri: Uri, imagesOnly: Boolean): AttachmentFile? {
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

        // 2. 读取文件内容，并在读到超限时停止。
        val data = resolver.openInputStream(uri)?.use { input ->
            val buffer = ByteArray(DEFAULT_BUFFER_SIZE)
            val output = ByteArrayOutputStream()
            while (true) {
                val count = input.read(buffer)
                if (count == -1) break
                if (output.size() + count > AttachmentFile.BYTE_LIMIT) throw AttachmentException.FileTooLarge()
                output.write(buffer, 0, count)
            }
            output.toByteArray()
        } ?: throw AttachmentException.Unreadable()

        // 3. 转换需要转码的图片，其他文件保留原始字节。
        return if (isImage) prepareImageAttachment(name, mime, data) else AttachmentFile(name, mime, data)
    } catch (_: IOException) {
        throw AttachmentException.Unreadable()
    } catch (_: SecurityException) {
        throw AttachmentException.Unreadable()
    } catch (_: IllegalArgumentException) {
        throw AttachmentException.Unreadable()
    }
}

// 保留可直接发送的图片格式，其余图片转为 JPEG。
fun prepareImageAttachment(name: String, mime: String, data: ByteArray): AttachmentFile {
    // 1. JPEG、PNG、WebP、GIF 使用原始字节。
    val normalizedMime = mime.substringBefore(';').trim().lowercase()
    when (normalizedMime) {
        "image/jpeg", "image/png", "image/webp", "image/gif" -> return AttachmentFile(name, normalizedMime, data)
    }

    // 2. 使用 Android 解码器打开图片并以质量 90 写出 JPEG。
    val bitmap = try {
        if (Build.VERSION.SDK_INT >= 28) {
            ImageDecoder.decodeBitmap(ImageDecoder.createSource(ByteBuffer.wrap(data))) { decoder, _, _ ->
                decoder.allocator = ImageDecoder.ALLOCATOR_SOFTWARE
            }
        } else {
            BitmapFactory.decodeByteArray(data, 0, data.size)
        }
    } catch (_: IOException) {
        throw AttachmentException.Unreadable()
    } ?: throw AttachmentException.Unreadable()
    val output = ByteArrayOutputStream()
    try {
        if (!bitmap.compress(Bitmap.CompressFormat.JPEG, 90, output)) throw AttachmentException.Unreadable()
    } finally {
        bitmap.recycle()
    }

    // 3. 校验 JPEG 字节大小并使用转换后的文件名。
    return AttachmentFile("${name.substringBeforeLast('.')}.jpg", "image/jpeg", output.toByteArray())
}

// 识别开头完整且大小写准确的 /btw，返回可为空的首问。
internal fun parseSideQuestion(text: String): String? {
    // 1. 检查命令和词尾，再去掉问题两端的空白。
    if (!text.startsWith("/btw") || (text.length > 4 && !text[4].isWhitespace())) return null
    return text.substring(4).trim()
}
