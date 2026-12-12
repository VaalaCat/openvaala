package cat.vaala.openvaala.client

import cat.vaala.openvaala.protocol.Content
import cat.vaala.openvaala.protocol.ConversationID
import cat.vaala.openvaala.protocol.FileRef
import cat.vaala.openvaala.protocol.ImageContent
import cat.vaala.openvaala.protocol.RuntimeMethods
import cat.vaala.openvaala.protocol.UploadAttachmentChunkParams
import java.net.URLDecoder
import java.util.Base64
import java.util.UUID
import kotlinx.coroutines.flow.first

sealed class AttachmentException(message: String) : Exception(message) {
    class FileTooLarge : AttachmentException("单个文件不能超过 10 MiB。")
    class ImageBudgetExceeded : AttachmentException("一条消息内联图片合计不能超过 10 MiB。")
    class InvalidUploadPosition : AttachmentException("服务器返回了无效的附件上传位置。")
    class Unreadable : AttachmentException("无法读取所选附件。")
}

// AttachmentFile 保存待上传的本地文件内容，不把设备路径交给服务端。
class AttachmentFile(
    val name: String,
    val mime: String,
    val data: ByteArray,
) {
    init {
        if (data.size > BYTE_LIMIT) {
            throw AttachmentException.FileTooLarge()
        }
    }

    fun inlineImage(): Content = Content.Image(
        ImageContent(
            dataURL = "data:$mime;base64,${Base64.getEncoder().encodeToString(data)}",
            alt = name,
        ),
    )

    companion object {
        const val BYTE_LIMIT = 10 * 1024 * 1024

        // 按解码后的真实字节数累加内联图片大小，超过 10 MiB 时抛出 ImageBudgetExceeded。
        fun checkImageBudget(content: List<Content>) {
            var total = 0
            for (part in content) {
                if (part !is Content.Image) continue
                val dataUrl = part.payload?.dataURL ?: continue
                val comma = dataUrl.indexOf(',')
                if (comma == -1) continue
                val header = dataUrl.substring(0, comma)
                val payload = dataUrl.substring(comma + 1)
                total += if (header.endsWith(";base64")) {
                    val padding = when {
                        payload.endsWith("==") -> 2
                        payload.endsWith("=") -> 1
                        else -> 0
                    }
                    payload.toByteArray(Charsets.UTF_8).size * 3 / 4 - padding
                } else {
                    val decoded = runCatching { URLDecoder.decode(payload, "UTF-8") }.getOrDefault(payload)
                    decoded.toByteArray(Charsets.UTF_8).size
                }
                if (total > BYTE_LIMIT) {
                    throw AttachmentException.ImageBudgetExceeded()
                }
            }
        }
    }
}

// uploadConversationAttachment 把本地文件写入指定对话的执行环境。
suspend fun uploadConversationAttachment(
    file: AttachmentFile,
    connection: RuntimeConnection,
    conversationId: ConversationID,
    executorId: String,
): FileRef {
    // 1. 同一个文件的分片共用上传编号。
    val uploadId = UUID.randomUUID().toString()
    val size = file.data.size
    var offset = 0
    while (true) {
        // 2. 发送当前分片；空文件也发送一次。
        val end = minOf(offset + 512 * 1024, size)
        val chunk = UploadAttachmentChunkParams(
            conversationID = conversationId,
            executorID = executorId,
            uploadID = uploadId,
            fileName = file.name,
            mimeType = file.mime.ifEmpty { "application/octet-stream" },
            offset = offset.toLong(),
            data = file.data.copyOfRange(offset, end),
            final = end == size,
        )
        val result = try {
            connection.call(RuntimeMethods.attachmentUploadChunk, chunk)
        } catch (error: RuntimeConnectionException) {
            // 3. 连接中断后重发同一分片。
            if (error !is RuntimeConnectionException.NotConnected && error !is RuntimeConnectionException.Unconfirmed) throw error
            val status = connection.status.first {
                when (it) {
                    ConnectionStatus.Connecting, ConnectionStatus.Reconnecting -> false
                    ConnectionStatus.Connected -> connection.getConnectedEpoch() != null
                    else -> true
                }
            }
            if (status != ConnectionStatus.Connected) throw error
            continue
        }
        // 4. 按服务端回执继续，直到拿到附件引用。
        result.attachment?.let { return it }
        if (result.receivedSize !in 0L..size.toLong() || result.receivedSize == offset.toLong()) {
            throw AttachmentException.InvalidUploadPosition()
        }
        offset = result.receivedSize.toInt()
    }
}
