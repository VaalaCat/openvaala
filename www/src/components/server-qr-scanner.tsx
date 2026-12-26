import { useEffectEvent, useLayoutEffect, useRef, useState } from "react"
import { ImageIcon } from "lucide-react"
import { useTranslation } from "react-i18next"
import { Button } from "@/components/ui/button"
import {
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import {
  loadQRCodeDecoder,
  scanQRCodeCamera,
  type CameraScanError,
} from "@/lib/server-qr-scanner"

type DecodeQRCode = Awaited<ReturnType<typeof loadQRCodeDecoder>>
type QRScanError = "invalidLink" | "noCode" | "imageFailed" | "decoderFailed"

// 从本机画面取像素并识别二维码。
function decodeFrame(
  canvas: HTMLCanvasElement,
  decode: DecodeQRCode,
  source: CanvasImageSource,
  width: number,
  height: number,
  maxEdge: number
) {
  // 1. 按比例缩放画面，读取这一帧的像素。
  if (!width || !height) return
  const scale = Math.min(1, maxEdge / Math.max(width, height))
  const frameWidth = Math.max(1, Math.round(width * scale))
  const frameHeight = Math.max(1, Math.round(height * scale))
  if (canvas.width !== frameWidth) canvas.width = frameWidth
  if (canvas.height !== frameHeight) canvas.height = frameHeight
  const context = canvas.getContext("2d", { willReadFrequently: true })
  if (!context) return
  context.drawImage(source, 0, 0, frameWidth, frameHeight)
  return decode(context.getImageData(0, 0, frameWidth, frameHeight))
}

// 从摄像头或相册读入二维码，交给服务器表单处理。
export function ServerQRScanner({
  onScan,
  onManualEntry,
}: {
  onScan: (value: string) => boolean
  onManualEntry: () => void
}) {
  const { t } = useTranslation()
  const videoRef = useRef<HTMLVideoElement>(null)
  const fileRef = useRef<HTMLInputElement>(null)
  const sessionRef = useRef<{
    controller: AbortController
    canvas: HTMLCanvasElement
    decoder: ReturnType<typeof loadQRCodeDecoder>
    readingImage: boolean
  } | null>(null)
  const [cameraError, setCameraError] = useState<CameraScanError>()
  const [scanError, setScanError] = useState<QRScanError>()
  const [readingImage, setReadingImage] = useState(false)

  function acceptQRCode(value: string, controller: AbortController) {
    if (!onScan(value)) {
      setScanError("invalidLink")
      return
    }
    controller.abort()
  }
  const handleCameraCode = useEffectEvent(acceptQRCode)
  const handlePageHide = useEffectEvent(onManualEntry)

  // 1. 打开时加载解码器并读取摄像头；画面或权限失败不影响相册入口。
  useLayoutEffect(() => {
    const video = videoRef.current!
    const controller = new AbortController()
    const canvas = document.createElement("canvas")
    const decoder = loadQRCodeDecoder()
    const session = { controller, canvas, decoder, readingImage: false }
    sessionRef.current = session
    const { signal } = controller
    void decoder
      .then(async (decode) => {
        if (signal.aborted) return
        const error = await scanQRCodeCamera(video, signal, () => {
          if (session.readingImage) return
          const value = decodeFrame(
            canvas,
            decode,
            video,
            video.videoWidth,
            video.videoHeight,
            960
          )
          if (value !== undefined) handleCameraCode(value, controller)
        })
        if (!signal.aborted) setCameraError(error)
      })
      .catch(() => {
        if (!signal.aborted) setScanError("decoderFailed")
      })

    // 2. 关闭、卸载或离开页面时停止扫描。
    const closeOnPageHide = () => {
      controller.abort()
      handlePageHide()
    }
    window.addEventListener("pagehide", closeOnPageHide)
    return () => {
      window.removeEventListener("pagehide", closeOnPageHide)
      controller.abort()
      sessionRef.current = null
    }
  }, [])

  // 读取用户选择的本地图片，识别后释放图片地址。
  async function handleFile(file: File) {
    // 1. 暂停摄像头识别，从选中的图片中取二维码。
    const session = sessionRef.current
    if (!session || session.readingImage) return
    const { controller, canvas, decoder } = session
    session.readingImage = true
    setReadingImage(true)
    setScanError(undefined)
    let imageURL: string | undefined
    try {
      imageURL = URL.createObjectURL(file)
      const image = new Image()
      image.src = imageURL
      await image.decode()
      const decode = await decoder
      if (controller.signal.aborted) return
      const value = decodeFrame(
        canvas,
        decode,
        image,
        image.naturalWidth,
        image.naturalHeight,
        2048
      )
      if (value === undefined) setScanError("noCode")
      else acceptQRCode(value, controller)
    } catch {
      if (!controller.signal.aborted) setScanError("imageFailed")
    } finally {
      // 2. 释放图片地址，未完成的扫描恢复摄像头识别。
      if (imageURL) URL.revokeObjectURL(imageURL)
      session.readingImage = false
      if (!controller.signal.aborted) setReadingImage(false)
    }
  }

  return (
    <>
      <DialogHeader>
        <DialogTitle className="text-section">
          {t("connection.servers.scanTitle")}
        </DialogTitle>
        <DialogDescription className="text-caption">
          {t("connection.servers.scanDescription")}
        </DialogDescription>
      </DialogHeader>
      <video
        ref={videoRef}
        muted
        playsInline
        aria-hidden
        hidden={!!cameraError || scanError === "decoderFailed"}
        className="aspect-video w-full bg-muted object-contain"
      />
      {cameraError && (
        <p role="status" className="text-caption color-muted">
          {cameraError === "unavailable"
            ? t("connection.servers.scanCameraUnavailable")
            : cameraError === "denied"
              ? t("connection.servers.scanCameraDenied")
              : t("connection.servers.scanCameraFailed")}
        </p>
      )}
      {scanError && (
        <p role="alert" className="text-caption color-destructive">
          {scanError === "invalidLink"
            ? t("connection.servers.scanInvalidLink")
            : scanError === "noCode"
              ? t("connection.servers.scanNoCode")
              : scanError === "imageFailed"
                ? t("connection.servers.scanImageFailed")
                : t("connection.servers.scanDecoderFailed")}
        </p>
      )}
      <input
        hidden
        ref={fileRef}
        type="file"
        accept="image/*"
        onChange={(event) => {
          const file = event.target.files?.[0]
          event.target.value = ""
          if (file) void handleFile(file)
        }}
      />
      <DialogFooter>
        <Button
          type="button"
          variant="ghost"
          className="text-ui"
          onClick={onManualEntry}
        >
          {t("connection.servers.scanManualEntry")}
        </Button>
        <Button
          type="button"
          variant="outline"
          className="text-ui"
          disabled={readingImage || scanError === "decoderFailed"}
          onClick={() => fileRef.current?.click()}
        >
          <ImageIcon data-icon="inline-start" />
          {t("connection.servers.scanChooseImage")}
        </Button>
      </DialogFooter>
    </>
  )
}
