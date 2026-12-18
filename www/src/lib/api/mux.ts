import {
  MuxHeaderSize,
  MuxVersion,
  StreamKindBrowserFrame,
} from "./protocol.gen"

export {
  MuxFlagNoCompress,
  MuxHeaderSize,
  MuxPriorityP0,
  MuxPriorityP1,
  MuxPriorityP2,
  MuxPriorityP3,
  MuxVersion,
  StreamKindBrowserFrame,
} from "./protocol.gen"

export type MuxFrame = {
  flags: number
  kind: number
  streamID: number
  payload: Uint8Array<ArrayBuffer>
}

export type BrowserImage = {
  seq: number
  metadata: unknown
  jpeg: Uint8Array<ArrayBuffer>
}

const metadataLengthSize = 2
const metadataDecoder = new TextDecoder("utf-8", { fatal: true })

// 读取完整消息的多路头，返回未解析的载荷。
export function decodeMuxFrame(
  data: Uint8Array<ArrayBuffer>
): MuxFrame | undefined {
  // 1. 检查头长度、版本和种类。
  if (data.length < MuxHeaderSize || data[0] !== MuxVersion) return
  const header = new DataView(data.buffer, data.byteOffset, MuxHeaderSize)
  const kind = header.getUint16(2)
  if (kind !== StreamKindBrowserFrame) return

  // 2. 读取流号和原载荷切片。
  return {
    flags: header.getUint8(1),
    kind,
    streamID: header.getUint32(4),
    payload: data.subarray(MuxHeaderSize),
  }
}

// 解析浏览器元信息并切出剩余的 JPEG 字节。
export function decodeBrowserFrame(
  payload: Uint8Array<ArrayBuffer>
): BrowserImage | undefined {
  // 1. 检查元信息长度。
  if (payload.length < metadataLengthSize) return
  const length = new DataView(
    payload.buffer,
    payload.byteOffset,
    metadataLengthSize
  ).getUint16(0)
  const metadataEnd = metadataLengthSize + length
  if (metadataEnd > payload.length) return

  // 2. 解出确认序号和元信息，图片沿用原切片。
  try {
    const meta: unknown = JSON.parse(
      metadataDecoder.decode(payload.subarray(metadataLengthSize, metadataEnd))
    )
    if (!meta || typeof meta !== "object" || !("seq" in meta)) return
    const { seq } = meta
    if (typeof seq !== "number" || !Number.isSafeInteger(seq) || seq < 0) return
    return {
      seq,
      metadata: "metadata" in meta ? meta.metadata : undefined,
      jpeg: payload.subarray(metadataEnd),
    }
  } catch {
    return undefined
  }
}
