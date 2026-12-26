import { parseServerInput } from "./api/servers"
import { parseURL } from "./utils"

export type CameraScanError = "unavailable" | "denied" | "failed"

// 载入二维码解码器，返回读取像素的函数。
export async function loadQRCodeDecoder() {
  // 1. 打开扫码后才载入 jsQR。
  const { default: jsQR } = await import("jsqr")
  return ({ data, width, height }: ImageData) => jsQR(data, width, height)?.data
}

// 判断扫码文本是否为服务器链接，再交给地址解析器。
export function parseServerQRCode(value: string) {
  // 1. 只识别 WebSocket 地址或带 OpenVaala 路径、令牌或 World 目标的网页地址。
  const url = parseURL(value.trim())
  if (!url) return
  if (
    !/^wss?:$/.test(url.protocol) &&
    !(
      /^https?:$/.test(url.protocol) &&
      (/^\/web\/v1(?:\/|$)/.test(url.pathname) ||
        url.hash.startsWith("#world=") ||
        new URLSearchParams(url.hash.slice(1)).has("token") ||
        url.searchParams.has("token"))
    )
  )
    return

  // 2. 沿用服务器表单的地址和凭据解析。
  const parsed = parseServerInput(value)
  if (parsed.ok) return parsed
}

// 启动后置摄像头并定期读取视频帧，直到扫描结束。
export async function scanQRCodeCamera(
  video: HTMLVideoElement,
  signal: AbortSignal,
  onFrame: () => void
): Promise<CameraScanError | undefined> {
  // 1. 请求摄像头权限；扫描结束后才返回的流也立即释放。
  const mediaDevices = navigator.mediaDevices
  if (!mediaDevices?.getUserMedia) return "unavailable"
  let stream: MediaStream
  try {
    stream = await mediaDevices.getUserMedia({
      video: { facingMode: { ideal: "environment" } },
    })
  } catch (err) {
    return err instanceof DOMException && err.name === "NotAllowedError"
      ? "denied"
      : "failed"
  }
  if (signal.aborted) {
    for (const track of stream.getTracks()) track.stop()
    return
  }

  // 2. 播放摄像头画面，并在扫描结束时同时停止取帧和相机流。
  let frame = 0
  const stop = () => {
    cancelAnimationFrame(frame)
    for (const track of stream.getTracks()) track.stop()
    video.srcObject = null
  }
  signal.addEventListener("abort", stop, { once: true })
  video.srcObject = stream
  try {
    await video.play()
  } catch {
    if (!signal.aborted) {
      signal.removeEventListener("abort", stop)
      stop()
      return "failed"
    }
    return
  }

  // 3. 每秒最多读取约七帧。
  if (signal.aborted) return
  let lastFrame = -Infinity
  const scan = (time: number) => {
    if (time - lastFrame >= 150 && video.readyState >= 2) {
      lastFrame = time
      onFrame()
    }
    if (!signal.aborted) frame = requestAnimationFrame(scan)
  }
  frame = requestAnimationFrame(scan)
}
