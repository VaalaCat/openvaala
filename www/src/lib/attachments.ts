import type { Content, ConversationID } from "./api/protocol.gen"
import type { ServerConnection } from "./api/server-connection"
import { isConnectionLostError } from "./rpc-error"
import { createTimeOrderedUUID } from "./utils"

// 单条消息的附件合计上限：base64 会膨胀约三分之一，10MB 的图片编码后仍在 serve 16MB 的单帧上限以内
export const attachmentBudgetBytes = 10 * 1024 * 1024
const attachmentChunkBytes = 512 * 1024
const attachedImageMaxSide = 2048
const attachedImageTargetBytes = 1024 * 1024

// 已有附件加上这次要加的附件，合计是否不超过单条消息的上限？
export function checkAttachmentBudget(
  existingBytes: number[],
  addedBytes: number[]
): { ok: boolean } {
  const total = [...existingBytes, ...addedBytes].reduce(
    (sum, bytes) => sum + bytes,
    0
  )
  return { ok: total <= attachmentBudgetBytes }
}

// 缩小待发送的图片；尺寸和字节数都达标时保留原文件。
export async function compressAttachedImage(file: File): Promise<Blob> {
  // 1. 解码得到原始尺寸，达标的 GIF 也原样保留动画。
  const image = new Image()
  const source = URL.createObjectURL(file)
  try {
    image.src = source
    await image.decode()
    const width = image.naturalWidth
    const height = image.naturalHeight
    const longSide = Math.max(width, height)
    if (
      file.size <= attachedImageTargetBytes &&
      longSide <= attachedImageMaxSide
    )
      return file

    // 2. 按长边等比绘制；需要压缩的动图只绘制首帧。
    const canvas = document.createElement("canvas")
    const context = canvas.getContext("2d")
    if (!context) throw new Error("Failed to read image: " + file.name)
    let side = Math.min(longSide, attachedImageMaxSide)
    const draw = () => {
      canvas.width = Math.max(1, Math.round((width * side) / longSide))
      canvas.height = Math.max(1, Math.round((height * side) / longSide))
      context.drawImage(image, 0, 0, canvas.width, canvas.height)
    }
    draw()

    // 3. 透明图编码为 WebP，其他图片编码为 JPEG；先降质量，再缩尺寸。
    let mime = "image/jpeg"
    if (file.type !== "image/jpeg") {
      const pixels = context.getImageData(
        0,
        0,
        canvas.width,
        canvas.height
      ).data
      for (let i = 3; i < pixels.length; i += 4) {
        if (pixels[i] !== 255) {
          mime = "image/webp"
          break
        }
      }
    }
    const encode = (quality: number) =>
      new Promise<Blob>((resolve, reject) => {
        canvas.toBlob(
          (blob) => {
            if (blob) resolve(blob)
            else reject(new Error("Failed to encode image: " + file.name))
          },
          mime,
          quality
        )
      })
    let compressed = await encode(0.85)
    if (compressed.size > attachedImageTargetBytes)
      compressed = await encode(0.65)
    while (compressed.size > attachedImageTargetBytes && side > 1) {
      side = Math.floor(side * 0.75)
      draw()
      compressed = await encode(0.65)
    }
    return compressed
  } finally {
    URL.revokeObjectURL(source)
  }
}

// 把准备发送的图片读成 data URL，读取失败时拒绝。
export function readImageAsDataURL(image: Blob): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => resolve(reader.result as string)
    reader.onerror = () => reject(reader.error)
    reader.readAsDataURL(image)
  })
}

// DataURL 中图片的实际字节数。
export function getImageBytes(dataURL: string): number {
  // 1. Base64 按四字符三字节并扣除填充计算。
  const data = dataURL.slice(dataURL.indexOf(",") + 1)
  if (dataURL.slice(0, dataURL.indexOf(",")).endsWith(";base64")) {
    return (
      Math.floor((data.length * 3) / 4) -
      (data.endsWith("==") ? 2 : data.endsWith("=") ? 1 : 0)
    )
  }
  return new TextEncoder().encode(decodeURIComponent(data)).length
}

// 发送时把草稿中的本地文件换成目标对话的文件引用。重试时复用已经成功的上传。
export async function uploadDraftFiles(
  items: Content[],
  conversationID: string,
  upload: (file: File) => Promise<Content>
): Promise<Content[]> {
  const outgoing: Content[] = []
  for (const item of items) {
    const draft = attachmentStatus.get(item)
    if (!draft?.file) {
      outgoing.push(item)
      continue
    }
    if (draft.uploaded?.conversationID !== conversationID) {
      draft.error = undefined
      try {
        const content = await upload(draft.file)
        draft.uploaded = { conversationID, content }
      } catch (error) {
        draft.error = error instanceof Error ? error.message : String(error)
        throw error
      }
    }
    outgoing.push(draft.uploaded.content)
  }
  return outgoing
}

// 依次上传文件分片；重连后使用同一上传编号继续。
export async function uploadAttachment(
  connection: Pick<ServerConnection, "call" | "waitForReconnect">,
  conversationID: string,
  executorID: string,
  file: File
): Promise<Content> {
  // 1. 同一文件的所有分片使用同一组上传参数。
  const upload = {
    conversation_id: conversationID,
    executor_id: executorID,
    upload_id: createTimeOrderedUUID(),
    file_name: file.name,
    mime_type: file.type || "application/octet-stream",
  }
  let offset = 0
  for (;;) {
    // 2. 只读取当前分片；断线重连后重试同一片。
    const end = Math.min(offset + attachmentChunkBytes, file.size)
    const bytes = new Uint8Array(await file.slice(offset, end).arrayBuffer())
    let binary = ""
    for (let i = 0; i < bytes.length; i += 8192)
      binary += String.fromCharCode(...bytes.subarray(i, i + 8192))
    const chunk = {
      ...upload,
      offset,
      data: btoa(binary),
      final: end === file.size,
    }
    try {
      const result = await connection.call("attachment/uploadChunk", chunk)
      // 3. 以服务端记录的位置为准；最后一片拿到文件引用才算完成。
      if (result.attachment) return { kind: "file", file: result.attachment }
      if (
        result.received_size === offset ||
        result.received_size < 0 ||
        result.received_size > file.size
      )
        throw new Error("invalid attachment upload position")
      offset = result.received_size
    } catch (error) {
      if (
        !isConnectionLostError(error) ||
        !(await connection.waitForReconnect())
      )
        throw error
    }
  }
}

export type DraftAttachment = {
  id: string
  loading?: boolean
  // 附件仍在读取时转入的草稿。
  draftID?: ConversationID
  error?: string
  // 新建页保留浏览器 File，发送后再关联这个对话的上传结果。
  file?: File
  uploaded?: { conversationID: string; content: Content }
}
export const attachmentStatus = new WeakMap<Content, DraftAttachment>()
