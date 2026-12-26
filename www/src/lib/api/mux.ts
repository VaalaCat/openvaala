import {
  MuxHeaderSize,
  MuxVersion,
  StreamKindBrowserFrame,
  StreamKindDesktop,
  StreamKindDesktopPreview,
  MuxFlagNoCompress,
  MuxPriorityP2,
} from "./protocol.gen"

export {
  MaxDesktopStreamPayload,
  MuxFlagNoCompress,
  MuxHeaderSize,
  MuxPriorityP0,
  MuxPriorityP1,
  MuxPriorityP2,
  MuxPriorityP3,
  MuxVersion,
  StreamKindBrowserFrame,
  StreamKindDesktop,
  StreamKindDesktopPreview,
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
  if (
    kind !== StreamKindBrowserFrame &&
    kind !== StreamKindDesktop &&
    kind !== StreamKindDesktopPreview
  )
    return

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
  // 1. 解出确认序号和元信息，图片沿用原切片。
  const frame = splitFramePayload(payload)
  if (!frame) return
  const { meta, data } = frame
  return {
    seq: meta.seq,
    metadata: "metadata" in meta ? meta.metadata : undefined,
    jpeg: data,
  }
}

// 给一段桌面字节加多路头，保留载荷原样。
export function encodeDesktopStream(
  streamID: number,
  payload: Uint8Array
): Uint8Array<ArrayBuffer> {
  return encodeDesktopMux(StreamKindDesktop, streamID, payload)
}

export function encodeDesktopPreviewAck(): Uint8Array<ArrayBuffer> {
  return encodeDesktopMux(StreamKindDesktopPreview, 1, new Uint8Array())
}

function encodeDesktopMux(kind: number, streamID: number, payload: Uint8Array) {
  const frame = new Uint8Array(MuxHeaderSize + payload.length)
  const header = new DataView(frame.buffer)
  header.setUint8(0, MuxVersion)
  header.setUint8(1, MuxPriorityP2 | MuxFlagNoCompress)
  header.setUint16(2, kind)
  header.setUint32(4, streamID)
  frame.set(payload, MuxHeaderSize)
  return frame
}

// 把画面载荷分成带确认序号的元信息和图片字节。
function splitFramePayload(
  payload: Uint8Array<ArrayBuffer>
):
  | { meta: object & { seq: number }; data: Uint8Array<ArrayBuffer> }
  | undefined {
  // 1. 检查元信息长度。
  if (payload.length < metadataLengthSize) return
  const length = new DataView(
    payload.buffer,
    payload.byteOffset,
    metadataLengthSize
  ).getUint16(0)
  const metadataEnd = metadataLengthSize + length
  if (metadataEnd > payload.length) return

  // 2. 解出元信息并检查确认序号。
  try {
    const meta: unknown = JSON.parse(
      metadataDecoder.decode(payload.subarray(metadataLengthSize, metadataEnd))
    )
    if (!meta || typeof meta !== "object" || !("seq" in meta)) return
    const { seq } = meta
    if (typeof seq !== "number" || !Number.isSafeInteger(seq) || seq < 0) return
    return {
      meta: meta as object & { seq: number },
      data: payload.subarray(metadataEnd),
    }
  } catch {
    return undefined
  }
}
