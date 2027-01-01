import { i18n } from "../../i18n"
import { dismissNotice, notifyTransient } from "../notify"
import { atom } from "nanostores"
import { $appState } from "../api/app-bridge"
import type {
  DesktopError,
  DesktopHostVersionMismatchParams,
} from "../api/protocol.gen"
import type { ServerConnection } from "../api/server-connection"
import type { Display, DisplayMode } from "../../generated/desktop/go-desktop"
import type {
  DesktopClipboardContent,
  DesktopColorDepth,
  DesktopViewer,
  ViewerStartOptions,
  ViewerState,
} from "../../generated/desktop/desktop-viewer"
import {
  $desktopColorDepth,
  $desktopInputMethod,
  $desktopQuality,
  $desktopScrollDirection,
  $desktopTransferSize,
  type DesktopTransferSize,
} from "../appearance/preferences"
import {
  type DesktopInput,
  type DesktopPaste,
  type DesktopPasteContent,
  type DesktopScroll,
  type Point,
  type Size,
  type ViewZoom,
} from "./remote-desktop-input"
import { attachDesktopTransport } from "./remote-desktop-transport"

export type RemoteDesktopPhase =
  "idle" | "attaching" | "connected" | "disconnected"
const videoCodecs = ["h264", "h265", "av1"] as const
export type DesktopEncoding = "auto" | "off" | (typeof videoCodecs)[number]
type DesktopScreen = Size & {
  physicalKeys: boolean
  canResize: boolean
  separateCursor: boolean
  nativeTouch: boolean
  canSetOutputSize: boolean
  canSetPictureLatency: boolean
  canSetColorDepth: boolean
}
type DesktopStreamInfo = {
  mode: "lossless" | "jpeg" | "video" | "partialVideo"
  codec?: (typeof videoCodecs)[number]
  frames: number
  bytes: number
  totalBytes: number
}
type RemoteCursor = {
  image: ImageData
  hotX: number
  hotY: number
  readableOnTouchpad: boolean
}
type DesktopSessionError =
  Error | DesktopError | { code: string; message: string }
const desktopNotices = {
  input: "workspace.desktop.inputRejected",
  resize: "workspace.desktop.resolutionRejected",
  display: "workspace.desktop.displayRejected",
  clipboard: "workspace.desktop.clipboardRejected",
  readClipboard: "workspace.desktop.clipboardReadFailed",
  sendImage: "workspace.desktop.clipboardImageSendFailed",
  copyImageFailed: "workspace.desktop.clipboardImageCopyFailed",
  remoteIME: "workspace.desktop.remoteIMEUnavailable",
  sending: "workspace.desktop.clipboardSendingImage",
  tooLarge: "workspace.desktop.clipboardImageTooLarge",
  files: "workspace.desktop.clipboardFilesUnsupported",
  copyImage: "workspace.desktop.clipboardCopyImagePrompt",
} as const
const maxClipboardBytes = 8 * 1024 * 1024
let desktopToastScope = 0

function equalClipboard(
  a: DesktopClipboardContent,
  b?: DesktopClipboardContent
) {
  return (
    b !== undefined &&
    (a.text || "") === (b.text || "") &&
    (a.png?.length ?? 0) === (b.png?.length ?? 0) &&
    (!a.png || a.png.every((byte, i) => byte === b.png?.[i]))
  )
}

async function encodeClipboardPNG(image: Blob): Promise<Blob> {
  if (image.type === "image/png") return image
  const bitmap = await createImageBitmap(image)
  try {
    if (bitmap.width * bitmap.height > 32 * 1024 * 1024)
      throw new RangeError("Clipboard image dimensions exceed the limit")
    const canvas = document.createElement("canvas")
    canvas.width = bitmap.width
    canvas.height = bitmap.height
    canvas.getContext("2d")!.drawImage(bitmap, 0, 0)
    return await new Promise((resolve, reject) => {
      canvas.toBlob(
        (blob) =>
          blob ? resolve(blob) : reject(new Error("PNG encoding failed")),
        "image/png"
      )
    })
  } finally {
    bitmap.close()
  }
}

async function readDesktopClipboard(): Promise<DesktopPasteContent> {
  const clipboard = navigator.clipboard
  if (!clipboard?.read) return { text: await clipboard?.readText() }
  const items = await clipboard.read()
  let text: string | undefined
  let image: Blob | undefined
  for (const item of items) {
    const imageType = item.types.includes("image/png")
      ? "image/png"
      : item.types.find((type) => type.startsWith("image/"))
    if (imageType) {
      try {
        const blob = await item.getType(imageType)
        if (!blob.size) return { clipboardError: "readClipboard" }
        image ??= blob
      } catch {
        return { clipboardError: "readClipboard" }
      }
    } else if (
      item.types.some((type) => /^(application|audio|video)\//.test(type))
    ) {
      return { clipboardError: "files" }
    }
    if (item.types.includes("text/plain") && text === undefined)
      text = await item
        .getType("text/plain")
        .then((blob) => blob.text())
        .catch(() => undefined)
    if (!imageType && item.types.includes("text/uri-list")) {
      const uris = await item
        .getType("text/uri-list")
        .then((blob) => blob.text())
        .catch(() => "")
      if (/^file:/im.test(uris)) return { clipboardError: "files" }
    }
  }
  return { text, image }
}
async function writeDesktopClipboard(
  content: DesktopClipboardContent
): Promise<void> {
  if (!content.png?.length)
    return navigator.clipboard.writeText(content.text ?? "")
  await navigator.clipboard.write([
    new ClipboardItem({
      "image/png": new Blob([new Uint8Array(content.png)], {
        type: "image/png",
      }),
      ...(content.text
        ? { "text/plain": new Blob([content.text], { type: "text/plain" }) }
        : {}),
    }),
  ])
}

type CreateViewer = (canvases: {
  canvas: HTMLCanvasElement
  previewCanvas: HTMLCanvasElement
  cursorCanvas: HTMLCanvasElement
}) => Promise<{ viewer: DesktopViewer; assets: ViewerStartOptions }>

// 加载桌面 Viewer、Worker 地址与 WASM 资源。
const createViewer: CreateViewer = async (canvases) => {
  const [
    { DesktopViewer },
    { default: workerURL },
    { default: wasmURL },
    { default: runtimeURL },
  ] = await Promise.all([
    import("../../generated/desktop/desktop-viewer.js"),
    import("../../generated/desktop/desktop-worker.js?worker&url"),
    import("../../generated/desktop/go-desktop-browser.wasm.gz?url&no-inline"),
    import("../../generated/desktop/wasm_exec.js?url&no-inline"),
  ])
  return {
    viewer: new DesktopViewer({ ...canvases, bindPointer: false }),
    assets: { workerURL, wasmURL, runtimeURL },
  }
}
type OutputSize = Size & { percent: number }

// getScaledDesktopSize 与服务端一致：缩小时向下取偶数，最小为 2。
export function getScaledDesktopSize(
  source: Size,
  percent: number,
  maxWidth = 0,
  maxHeight = 0
): Size {
  let numerator = percent
  let denominator = 100
  if (maxWidth && maxWidth * denominator < source.width * numerator) {
    numerator = maxWidth
    denominator = source.width
  }
  if (maxHeight && maxHeight * denominator < source.height * numerator) {
    numerator = maxHeight
    denominator = source.height
  }
  if (numerator === denominator) return source
  return {
    width: Math.max(
      2,
      2 * Math.floor((source.width * numerator) / (2 * denominator))
    ),
    height: Math.max(
      2,
      2 * Math.floor((source.height * numerator) / (2 * denominator))
    ),
  }
}

// getDesktopOutputSize 按视口物理像素和本地放大倍数计算传输尺寸。
export function getDesktopOutputSize(
  choice: DesktopTransferSize,
  view: Size,
  density: number,
  zoom: number
): OutputSize | undefined {
  if (choice !== "auto")
    return {
      percent: choice,
      width: 0,
      height: 0,
    }
  if (!view.width || !view.height) return
  return {
    percent: 100,
    width: Math.max(1, Math.round(view.width * density * zoom)),
    height: Math.max(1, Math.round(view.height * density * zoom)),
  }
}

// isDesktopOutputChange 尺寸变化达到上次请求的 10% 了吗？
export function isDesktopOutputChange(
  next: OutputSize,
  previous?: OutputSize
): boolean {
  return (
    !previous ||
    next.percent !== previous.percent ||
    !!next.width !== !!previous.width ||
    (["width", "height"] as const).some(
      (axis) =>
        next[axis] !== previous[axis] &&
        Math.abs(next[axis] - previous[axis]) * 10 >= previous[axis]
    )
  )
}

// 一个桌面标签页持有画布和 Viewer；面板可见时接入服务端。
export class RemoteDesktopSession {
  readonly $phase = atom<RemoteDesktopPhase>("idle")
  readonly $error = atom<DesktopSessionError | undefined>(undefined)
  readonly $hostVersionMismatch = atom<
    DesktopHostVersionMismatchParams | undefined
  >(undefined)
  readonly $screen = atom<DesktopScreen | undefined>(undefined)
  readonly $remotePictureSize = atom<Size | undefined>(undefined)
  readonly $hasPicture = atom(false)
  readonly $selectedDisplayID = atom<string | undefined>(undefined)
  readonly $cursor = atom<RemoteCursor | undefined>(undefined)
  readonly $pointer = atom<{ x: number; y: number } | undefined>(undefined)
  readonly $readOnly = atom(true)
  readonly $viewZoom = atom<ViewZoom>({ scale: 1, x: 0, y: 0 })
  readonly $colorDepth = atom($desktopColorDepth.get())
  readonly $encoding = atom<DesktopEncoding>("auto")
  readonly $codecs = atom<(typeof videoCodecs)[number][]>([])
  readonly $videoAvailable = atom(false)
  readonly $showStreamInfo = atom(false)
  readonly $streamInfo = atom<DesktopStreamInfo | undefined>(undefined)
  readonly $displays = atom<Display[]>([])
  readonly $displayModes = atom<
    { id: string; modes: DisplayMode[] } | undefined
  >(undefined)
  private readonly connection: ServerConnection
  private readonly executorID: string
  private readonly createViewer: CreateViewer
  private readonly conversationWorkspaces?: import("./conversation-workspaces").ConversationWorkspaces
  private readonly stopListening: (() => void)[]
  private surface?: HTMLDivElement
  private viewer?: DesktopViewer
  private viewerAssets?: ViewerStartOptions
  private panelVisible = false
  private pausedUntil?: ReturnType<typeof setTimeout>
  private pendingResumeID?: number
  private drawnResumeID = 0
  private visualPauseRequest = 0
  private disposed = false
  private generation = 0
  private hostVersionNoticeDismissed = false
  private transportSignal?: AbortSignal
  private startup?: {
    startedAt: number
    desktopID?: string
    attachedAt?: number
    handshakeAt?: number
    receivedAt?: number
  }
  private videoFailed = false
  private focused = false
  private scrollRemainder: Point = { x: 0, y: 0 }
  private scrollUnit?: number
  private scrollPoint?: Point
  private confirmedClipboard?: DesktopClipboardContent
  private runningPaste?: { upload?: DesktopClipboardContent }
  private queuedInputs: DesktopInput[] = []
  private remoteIMEWarned = false
  private readonly toastScope = ++desktopToastScope
  private beforeKeyboardInput?: () => void
  private outputViewSize: Size = { width: 0, height: 0 }
  private outputDensity = 1
  private outputZoom = 1
  private outputPointerDown = false
  private lastOutputSize?: OutputSize
  private outputSizeTimer?: ReturnType<typeof setTimeout>
  private visualResumeTimer?: ReturnType<typeof setTimeout>
  private streamInfoTimer?: ReturnType<typeof setInterval>

  constructor(
    connection: ServerConnection,
    executorID: string,
    loadViewer = createViewer,
    conversationWorkspaces?: import("./conversation-workspaces").ConversationWorkspaces
  ) {
    this.connection = connection
    this.executorID = executorID
    this.createViewer = loadViewer
    this.conversationWorkspaces = conversationWorkspaces
    this.stopListening = [
      connection.$state.listen(this.updateVisibility),
      $appState.listen((state, previous) => {
        if (state?.webViewHidden !== previous?.webViewHidden)
          this.updateVisibility()
      }),
      this.$readOnly.listen((readOnly) => {
        if (readOnly) this.releaseAll()
        else this.updateInput()
      }),
      $desktopInputMethod.listen(() => {
        this.releaseAll()
        this.warnRemoteIME()
      }),
      $desktopScrollDirection.listen(() => {
        const point = this.scrollPoint
        this.scrollPoint = undefined
        this.scrollRemainder = { x: 0, y: 0 }
        if (point) this.viewer?.sendScroll(point.x, point.y, 1, 0, 0, true)
      }),
      this.$showStreamInfo.listen(() => this.updateStreamInfo()),
      $desktopTransferSize.listen(() => this.updateOutputSize(false)),
      $desktopQuality.listen(() => this.sendQuality()),
    ]
    globalThis.document?.addEventListener(
      "visibilitychange",
      this.updateVisibility
    )
  }

  // 取得会话持有的画布容器。
  getSurface(): HTMLDivElement {
    return (this.surface ??= document.createElement("div"))
  }

  // 根据面板可见性接入或释放桌面流。
  setVisible(visible: boolean): void {
    if (this.disposed || this.panelVisible === visible) return
    this.panelVisible = visible
    const viewer = this.viewer
    if (
      !visible &&
      viewer?.state.phase === "ready" &&
      this.$phase.get() === "connected" &&
      !this.isPageHidden() &&
      viewer.getCapabilities().visualPause
    ) {
      this.pendingResumeID = 0
      this.focused = false
      this.releaseAll()
      clearTimeout(this.outputSizeTimer)
      this.conversationWorkspaces?.keepPausedDesktop(this)
      this.pausedUntil = setTimeout(() => this.disconnectPaused(), 120_000)
      this.setVisualPaused(viewer, true)
      return
    }
    if (visible && viewer && this.pausedUntil !== undefined) {
      clearTimeout(this.pausedUntil)
      this.pausedUntil = undefined
      this.conversationWorkspaces?.releasePausedDesktop(this)
      this.setVisualPaused(viewer, false)
      return
    }
    this.updateVisibility()
  }

  // 离开页面、保留期结束或另一个桌面离开时断开。
  disconnectPaused(): void {
    if (this.pausedUntil !== undefined) this.stop()
  }

  // 两个面板换位时先恢复已显示的桌面，不释放它的接入。
  resumeMountedDesktop(): void {
    const parent = this.surface?.parentElement
    if (
      this.pausedUntil !== undefined &&
      parent?.isConnected &&
      parent.clientWidth &&
      parent.clientHeight
    )
      this.setVisible(true)
  }

  private setVisualPaused(viewer: DesktopViewer, paused: boolean): void {
    const request = ++this.visualPauseRequest
    const generation = this.generation
    clearTimeout(this.visualResumeTimer)
    const reconnect = () => {
      if (this.generation !== generation || this.visualPauseRequest !== request)
        return
      this.stop()
      this.updateVisibility()
    }
    if (!paused) this.visualResumeTimer = setTimeout(reconnect, 10_000)
    void viewer.setVisualPaused(paused).then((resumeID) => {
      if (
        this.generation !== generation ||
        this.visualPauseRequest !== request ||
        paused
      )
        return
      this.pendingResumeID = resumeID
      this.handleVisualConfirmed(this.drawnResumeID)
    }, reconnect)
  }

  private handleVisualConfirmed(resumeID: number): void {
    if (!this.panelVisible || !resumeID) return
    this.drawnResumeID = resumeID
    if (this.pendingResumeID !== resumeID) return
    clearTimeout(this.visualResumeTimer)
    this.pendingResumeID = undefined
    this.updateInput()
    this.updateOutputSize(false)
  }

  // 重新建立 Viewer 并接入桌面。
  reconnect(): void {
    this.stop()
    this.viewer?.destroy()
    this.viewer = undefined
    this.videoFailed = false
    this.$error.set(undefined)
    this.updateVisibility()
  }

  // 本标签关闭前不再显示版本提示。
  dismissHostVersionMismatch(): void {
    this.hostVersionNoticeDismissed = true
    this.$hostVersionMismatch.set(undefined)
  }

  // 只修改这个桌面标签，并记作新标签的默认颜色。
  setColorDepth(depth: DesktopColorDepth): void {
    const viewer = this.viewer
    if (
      !viewer ||
      !this.$screen.get()?.canSetColorDepth ||
      depth === this.$colorDepth.get()
    )
      return
    this.$colorDepth.set(depth)
    $desktopColorDepth.set(depth)
    this.reportRejection(viewer.setColorDepth(depth))
  }

  // 切换编码，保留最后一帧到新画面到达。
  setEncoding(encoding: DesktopEncoding): void {
    if (encoding === this.$encoding.get()) return
    this.$encoding.set(encoding)
    this.videoFailed = false
    this.$videoAvailable.set(false)
    this.stop(true)
    this.$error.set(undefined)
    if (this.isVisible() && this.connection.$state.get() === "connected")
      void this.open(true)
  }

  // 停止订阅、释放流和 Viewer。
  dispose(): void {
    this.disposed = true
    for (const stop of this.stopListening) stop()
    globalThis.document?.removeEventListener(
      "visibilitychange",
      this.updateVisibility
    )
    this.stop()
    this.viewer?.destroy()
    this.viewer = undefined
  }

  // 面板和页面是否同时可见？
  private isVisible(): boolean {
    return this.panelVisible && !this.isPageHidden()
  }

  // 网页或所在的 App 窗口是否已隐藏？
  private isPageHidden(): boolean {
    return (
      globalThis.document?.visibilityState === "hidden" ||
      $appState.get()?.webViewHidden === true
    )
  }

  // 连接恢复后接回桌面；有明确失败原因时等待用户重试。
  private updateVisibility = (): void => {
    // 1. 隐藏或离线时结束桌面流。
    if (
      this.pausedUntil !== undefined &&
      !this.isPageHidden() &&
      this.connection.$state.get() === "connected"
    )
      return
    if (!this.isVisible() || this.connection.$state.get() !== "connected") {
      this.stop()
      if (this.isVisible()) this.$phase.set("disconnected")
      return
    }
    // 2. 没有失败原因且不在接入时开始连接。
    if (!this.$error.get()) void this.open()
  }

  // 加载 Viewer 并启动一次桌面接入。
  private async open(keepPicture = false): Promise<void> {
    // 1. 登记接入，仅在还没有 Viewer 时加载组件并创建画布。
    const phase = this.$phase.get()
    if (this.disposed || phase === "attaching" || phase === "connected") return
    const generation = ++this.generation
    this.$phase.set("attaching")
    if (!keepPicture) this.$hasPicture.set(false)
    try {
      if (!this.viewer) {
        const canvas = document.createElement("canvas")
        const previewCanvas = document.createElement("canvas")
        for (const picture of [canvas, previewCanvas]) {
          picture.className =
            "pointer-events-none absolute inset-0 size-full object-contain"
          picture.setAttribute("aria-hidden", "true")
        }
        const { viewer, assets } = await this.createViewer({
          canvas,
          previewCanvas,
          cursorCanvas: document.createElement("canvas"),
        })
        if (generation !== this.generation) {
          viewer.destroy()
          return
        }
        this.getSurface().replaceChildren(canvas, previewCanvas)
        this.viewer = viewer
        this.viewerAssets = assets
        this.listenViewer(viewer)
      }
      // 2. 启动一次原生会话，协商完成前不开放用户输入。
      const encoding = this.$encoding.get()
      await this.viewer.start({
        ...this.viewerAssets,
        protocol: "native",
        allowTrustedNone: true,
        enableInput: true,
        clipboard: true,
        extensions: 0,
        maxPixels: 1 << 24,
        maxQueuedBytes: 16 << 20,
        timeoutMs: 120_000,
        keepPicture,
        initialColorDepth: this.$colorDepth.get(),
        codecs:
          this.videoFailed || encoding === "off"
            ? "none"
            : encoding === "auto"
              ? videoCodecs
              : encoding,
        transportFactory: async (ctx) => {
          this.transportSignal = ctx.signal
          const startup: NonNullable<RemoteDesktopSession["startup"]> = {
            startedAt: performance.now(),
          }
          this.startup = startup
          const waiting = setTimeout(() => {
            if (this.startup !== startup || ctx.signal.aborted) return
            console.info("desktop startup waiting", {
              client: "web",
              desktop_id: startup.desktopID,
              stage:
                startup.receivedAt !== undefined
                  ? "draw"
                  : startup.handshakeAt !== undefined
                    ? "first_frame"
                    : startup.attachedAt !== undefined
                      ? "handshake"
                      : "attach",
              elapsed_ms: Math.round(performance.now() - startup.startedAt),
            })
          }, 10_000)
          ctx.signal.addEventListener("abort", () => clearTimeout(waiting), {
            once: true,
          })
          this.$hostVersionMismatch.set(undefined)
          try {
            return await attachDesktopTransport(
              this.connection,
              this.executorID,
              ctx,
              (error) => this.fail(error),
              (mismatch) => {
                if (
                  !this.hostVersionNoticeDismissed &&
                  this.generation === generation
                )
                  this.$hostVersionMismatch.set(mismatch)
              },
              (desktopID) => {
                startup.desktopID = desktopID
                startup.attachedAt = performance.now()
              }
            )
          } catch (error) {
            if (!ctx.signal.aborted && this.generation === generation)
              this.$error.set(error as Error)
            throw error
          }
        },
      })
    } catch (error) {
      // 3. 处理未发出状态事件的启动失败。
      if (generation !== this.generation) return
      this.fail(
        this.$error.get() ??
          (this.viewer
            ? (error as Error)
            : {
                code: "worker-init-failed",
                message: String(error),
              })
      )
    }
  }

  // 停止本次接入并清理流相关的状态。
  private stop(keepScreen = false): void {
    ++this.generation
    clearTimeout(this.pausedUntil)
    clearTimeout(this.visualResumeTimer)
    this.pausedUntil = this.pendingResumeID = undefined
    this.drawnResumeID = 0
    this.conversationWorkspaces?.releasePausedDesktop(this)
    this.releaseAll(false)
    this.transportSignal = undefined
    this.startup = undefined
    this.$phase.set(this.$error.get() ? "disconnected" : "idle")
    this.viewer?.stop()
    this.clearAttachedState(keepScreen)
  }

  // 清除已结束接入的输入和画面元数据。
  private clearAttachedState(keepScreen: boolean): void {
    this.scrollRemainder = { x: 0, y: 0 }
    this.scrollUnit = undefined
    this.scrollPoint = undefined
    this.confirmedClipboard = this.runningPaste = undefined
    this.queuedInputs = []
    dismissNotice(`desktop-${this.toastScope}-copyImage`)
    this.remoteIMEWarned = false
    clearTimeout(this.outputSizeTimer)
    this.lastOutputSize = undefined
    this.$remotePictureSize.set(undefined)
    if (!keepScreen) this.$screen.set(undefined)
    this.$cursor.set(undefined)
    this.$pointer.set(undefined)
    this.$displays.set([])
    this.$displayModes.set(undefined)
    this.$selectedDisplayID.set(undefined)
    this.updateStreamInfo()
  }

  private fail(error: DesktopSessionError): void {
    if (this.pausedUntil !== undefined) {
      this.disconnectPaused()
      return
    }
    this.$error.set(error)
    this.stop()
  }

  // 订阅 Viewer 状态、画面和会话元数据。
  private listenViewer(viewer: DesktopViewer): void {
    const isAttached = () =>
      this.viewer === viewer &&
      (this.$phase.get() === "attaching" || this.$phase.get() === "connected")
    let wasReady = false
    viewer.addEventListener("state", ({ detail }) => {
      if (!isAttached()) return
      const firstReady = detail.phase === "ready" && !wasReady
      wasReady = detail.phase === "ready"
      if (firstReady && this.startup)
        this.startup.handshakeAt = performance.now()
      this.handleViewerState(viewer, detail, firstReady)
    })
    viewer.addEventListener("firstvisual", ({ detail }) => {
      if (isAttached() && this.startup)
        this.startup.receivedAt = detail.receivedAt
    })
    viewer.addEventListener("visualconfirmed", ({ detail }) => {
      if (isAttached()) this.handleVisualConfirmed(detail.resumeID)
    })
    viewer.addEventListener("frame", ({ detail }) => {
      if (!isAttached()) return
      const startup = this.startup
      if (startup) {
        this.startup = undefined
        const elapsed = (at?: number) =>
          at === undefined ? undefined : Math.round(at - startup.startedAt)
        console.debug("desktop startup complete", {
          client: "web",
          desktop_id: startup.desktopID,
          attach_ms: elapsed(startup.attachedAt),
          handshake_ms: elapsed(startup.handshakeAt),
          first_frame_ms: elapsed(startup.receivedAt),
          draw_ms: elapsed(performance.now()),
        })
      }
      this.handleFrame(viewer, detail)
      this.handleVisualConfirmed(detail.resumeID)
    })
    viewer.addEventListener("videoerror", () => {
      if (!isAttached()) return
      this.videoFailed = true
    })
    viewer.addEventListener("codecs", ({ detail }) => {
      if (isAttached())
        this.$codecs.set(
          videoCodecs.filter((codec) => detail.codecs.includes(codec))
        )
    })
    viewer.addEventListener("cursor", ({ detail }) => {
      if (!isAttached()) return
      const {
        shapeChanged,
        pixels,
        visible,
        x,
        y,
        hotspotX = 0,
        hotspotY = 0,
      } = detail
      // SDK 事件携带尺寸，v0.2.0 的声明只列出了位置和像素。
      const { width, height } = detail as typeof detail & Size
      if (shapeChanged)
        this.$cursor.set(
          pixels
            ? {
                image: new ImageData(
                  new Uint8ClampedArray(pixels),
                  width,
                  height
                ),
                hotX: hotspotX,
                hotY: hotspotY,
                readableOnTouchpad:
                  Math.max(width, height) >= 16 &&
                  pixels.some((alpha, index) => index % 4 === 3 && alpha !== 0),
              }
            : undefined
        )
      this.$pointer.set(visible ? { x, y } : undefined)
    })
    viewer.addEventListener("clipboard", ({ detail: { text, png } }) => {
      if (isAttached()) void this.receiveClipboard({ text, png })
    })
    viewer.addEventListener("operationerror", ({ detail }) => {
      if (isAttached() && detail.code !== "digitizer-stale")
        this.reportOperation("input")
    })
  }

  // 处理握手、解码回退及连接失败。
  private handleViewerState(
    viewer: DesktopViewer,
    state: ViewerState,
    firstReady: boolean
  ): void {
    if (
      this.pausedUntil !== undefined &&
      (state.phase === "disconnected" || state.phase === "error")
    ) {
      this.disconnectPaused()
      return
    }
    // 1. 回退的断开只替换传输，保持旧画面，不显示错误。
    if (state.phase === "disconnected") {
      clearTimeout(this.visualResumeTimer)
      this.pendingResumeID = undefined
      this.drawnResumeID = 0
      ++this.visualPauseRequest
      this.$phase.set("attaching")
      this.clearAttachedState(true)
      return
    }
    // 2. 由状态事件和 start 拒绝共同报告一次失败。
    if (state.phase === "error") {
      this.fail(
        this.$error.get() ??
          state.error ??
          new Error("Desktop connection failed")
      )
      return
    }
    // 3. 握手完成后启用输入，并启动显示器查询。
    if (state.phase !== "ready") return
    if (firstReady || (state.inputEnabled && this.$readOnly.get()))
      this.updateInput()
    if (!firstReady) return
    const signal = this.transportSignal
    const capabilities = viewer.getCapabilities()
    if (!this.videoFailed)
      this.$videoAvailable.set(videoCodecs.some((codec) => capabilities[codec]))
    if (capabilities.displayManagement && signal)
      void this.readDisplays(viewer, signal)
  }

  // 发布首帧和尺寸变更，更新画面偏好。
  private handleFrame(viewer: DesktopViewer, size: Size): void {
    // 1. 只在首帧或画面尺寸改变时更新界面。
    const connecting = this.$phase.get() !== "connected"
    const screen = this.$screen.get()
    if (
      !connecting &&
      screen?.width === size.width &&
      screen.height === size.height
    )
      return
    const {
      cursor,
      resize,
      outputSize,
      touch,
      pictureLatency,
      colorDepth,
      physicalKeys,
    } = viewer.getCapabilities()
    const { width, height } = size
    const knownSize = this.$remotePictureSize.get()
    const output = this.lastOutputSize
    if (!output || (output.percent === 100 && output.width === 0))
      this.$remotePictureSize.set({ width, height })
    else if (knownSize) {
      const expected = getScaledDesktopSize(
        knownSize,
        output.percent,
        output.width,
        output.height
      )
      if (expected.width !== width || expected.height !== height)
        this.$remotePictureSize.set(undefined)
    }
    this.$screen.set({
      width,
      height,
      canResize: resize,
      physicalKeys,
      separateCursor: cursor,
      nativeTouch: touch,
      canSetOutputSize: outputSize,
      canSetPictureLatency: pictureLatency,
      canSetColorDepth: colorDepth,
    })
    this.$hasPicture.set(true)
    this.$phase.set("connected")
    // 2. 把当前画质、传输尺寸和统计偏好应用到新流。
    if (connecting) {
      this.warnRemoteIME()
      this.sendQuality()
      this.updateOutputSize(true)
      this.updateStreamInfo()
    }
  }

  // 更新自动尺寸使用的视口；软键盘不改原先登记的视口。
  setOutputView(
    size: Size | undefined,
    density: number,
    zoom: number,
    pressed: boolean
  ): void {
    if (size) this.outputViewSize = size
    this.outputDensity = density
    this.outputZoom = zoom
    this.outputPointerDown = pressed
    this.updateOutputSize(false)
  }

  private updateOutputSize(immediate: boolean): void {
    clearTimeout(this.outputSizeTimer)
    const viewer = this.viewer
    if (
      !viewer ||
      !this.isVisible() ||
      this.pendingResumeID !== undefined ||
      this.$phase.get() !== "connected" ||
      !this.$screen.get()?.canSetOutputSize
    )
      return
    const next = getDesktopOutputSize(
      $desktopTransferSize.get(),
      this.outputViewSize,
      this.outputDensity,
      this.outputZoom
    )
    if (
      !next ||
      (next.width && this.outputPointerDown) ||
      !isDesktopOutputChange(next, this.lastOutputSize)
    )
      return
    const send = () => {
      this.lastOutputSize = next
      this.reportRejection(
        viewer.setOutputSize(next.percent, next.width, next.height)
      )
    }
    if (immediate) send()
    else this.outputSizeTimer = setTimeout(send, 300)
  }

  private sendQuality(): void {
    const viewer = this.viewer
    if (
      !viewer ||
      this.$phase.get() !== "connected" ||
      !this.$screen.get()?.canSetPictureLatency
    )
      return
    const milliseconds = { balanced: 120, smooth: 60, clear: 0 }[
      $desktopQuality.get()
    ]
    this.reportRejection(viewer.setPictureLatency(milliseconds))
  }

  private reportRejection(request: Promise<void>): void {
    const signal = this.transportSignal
    void request.catch(() => {
      if (!signal?.aborted && signal === this.transportSignal)
        this.reportOperation("input")
    })
  }

  // 显示统计时每秒读取采样值。
  private updateStreamInfo(): void {
    // 1. 隐藏统计或没有首帧时关闭采样。
    const viewer = this.viewer
    const enabled =
      !!viewer &&
      this.$showStreamInfo.get() &&
      this.$phase.get() === "connected"
    clearInterval(this.streamInfoTimer)
    viewer?.setStatsEnabled(enabled)
    this.$streamInfo.set(undefined)
    if (!enabled) return
    // 2. 把 Viewer 的编码和速率转换为面板使用的单位。
    this.streamInfoTimer = setInterval(() => {
      const { encoding, fps, downloadBps, receivedBytes } = viewer.getStats()
      const codec = videoCodecs.find((name) =>
        encoding?.includes({ h264: "H.264", h265: "H.265", av1: "AV1" }[name])
      )
      this.$streamInfo.set({
        mode: codec
          ? encoding.startsWith("Hybrid ")
            ? "partialVideo"
            : "video"
          : encoding === "JPEG"
            ? "jpeg"
            : "lossless",
        codec,
        frames: Math.round(fps ?? 0),
        bytes: Math.round((downloadBps ?? 0) / 8),
        totalBytes: receivedBytes,
      })
    }, 1000)
  }

  // 失焦时释放键鼠和触点。
  setFocused(focused: boolean): void {
    this.focused = focused
    if (!focused) this.releaseAll()
  }

  // 键盘输入先释放面板尚在等待第二下的触摸板点按。
  setBeforeKeyboardInput(releasePendingTap?: () => void): void {
    this.beforeKeyboardInput = releasePendingTap
  }

  private updateInput(): void {
    const viewer = this.viewer
    if (viewer?.state.phase !== "ready") return
    const enabled =
      this.isVisible() &&
      this.pendingResumeID === undefined &&
      !this.$readOnly.get() &&
      viewer.inputAvailable
    if (viewer.state.inputEnabled !== enabled) viewer.setInputEnabled(enabled)
  }

  // 释放 Viewer 管理的已按下输入，保留只读状态。
  releaseAll(restoreInput = true): void {
    const viewer = this.viewer
    const queued = this.queuedInputs
    this.runningPaste = undefined
    this.queuedInputs = []
    if (viewer)
      for (const input of queued) {
        if (
          input.kind === "resize" ||
          input.kind === "display" ||
          input.kind === "displayMode"
        )
          this.sendInput(viewer, input)
      }
    const point = this.scrollPoint
    this.scrollPoint = undefined
    this.scrollRemainder = { x: 0, y: 0 }
    if (!viewer?.state.inputEnabled) return
    if (point) viewer.sendScroll(point.x, point.y, 1, 0, 0, true)
    viewer.setInputEnabled(false)
    if (restoreInput) this.updateInput()
  }

  usesRemoteIME(): boolean {
    return (
      $desktopInputMethod.get() === "remote" &&
      this.$screen.get()?.physicalKeys === true
    )
  }

  // 把本地输入转发到 Viewer，首帧前不发送。
  send(input: DesktopInput, source?: "touch"): void {
    // 1. 按只读和当前画面状态判断是否接收输入。
    const viewer = this.viewer
    if (
      !viewer ||
      !this.isVisible() ||
      this.pendingResumeID !== undefined ||
      this.$phase.get() !== "connected" ||
      this.$readOnly.get()
    )
      return
    if (
      source !== "touch" &&
      (input.kind === "key" ||
        input.kind === "physicalKey" ||
        input.kind === "text" ||
        input.kind === "paste")
    )
      this.beforeKeyboardInput?.()
    // 2. 粘贴确认之前，后续操作在同一入口排队。
    if (this.runningPaste) {
      if (this.queuedInputs.length >= 1024)
        return this.fail(new Error("Desktop input queue is full"))
      this.queuedInputs.push(input)
      return
    }
    this.sendInput(viewer, input)
  }

  private sendInput(viewer: DesktopViewer, input: DesktopInput): void {
    switch (input.kind) {
      case "key":
        viewer.sendKey(input.key, input.down)
        break
      case "physicalKey":
        viewer.sendPhysicalKey(input.usage, input.down)
        break
      case "text":
        viewer.typeText(input.text)
        break
      case "paste":
        void this.sendPaste(viewer, input, (this.runningPaste = {}))
        break
      case "mouse": {
        viewer.sendPointer(input.x, input.y, input.buttons)
        break
      }
      case "scroll":
        this.sendScroll(viewer, input)
        break
      case "touch":
        viewer.sendTouch(
          input.id,
          input.phase,
          input.point?.x ?? 0,
          input.point?.y ?? 0
        )
        break
      case "resize":
      case "display":
      case "displayMode":
        if (this.transportSignal)
          void this.changeDisplay(viewer, this.transportSignal, input)
        break
    }
  }

  // 按协商单位转发两个轴；旧端只收整格，未到一格的量留给下一次。
  private sendScroll(viewer: DesktopViewer, input: DesktopScroll): void {
    const { x, y, buttons, end, pixelsPerDetent } = input
    const caps = viewer.scrollCapabilities
    const unit = caps & input.unit ? input.unit : caps & 2 ? 2 : 0
    const residue = this.scrollRemainder
    if (this.scrollUnit !== unit) {
      if (this.scrollPoint)
        viewer.sendScroll(this.scrollPoint.x, this.scrollPoint.y, 1, 0, 0, true)
      this.scrollPoint = undefined
      this.scrollUnit = unit
      residue.x = residue.y = 0
    }
    const perDetent = input.unit === 1 ? pixelsPerDetent : 120
    const factor =
      unit === input.unit
        ? 1
        : (unit === 1 ? pixelsPerDetent : unit === 2 ? 120 : 1) / perDetent
    const direction = $desktopScrollDirection.get() === "reverse" ? -1 : 1
    residue.x += input.dx * factor * direction
    residue.y += input.dy * factor * direction
    const limit = unit ? 32767 : 20
    const dx = Math.max(-limit, Math.min(limit, Math.trunc(residue.x)))
    const dy = Math.max(-limit, Math.min(limit, Math.trunc(residue.y)))
    if (unit) {
      const finish = unit === 1 && !!end && (!!this.scrollPoint || !!dx || !!dy)
      if (!dx && !dy && !finish) return
      if (!viewer.sendScroll(x, y, unit, dx, dy, finish)) return
      residue.x -= dx
      residue.y -= dy
      this.scrollPoint = !finish && unit === 1 ? { x, y } : undefined
    } else {
      for (const [axis, n, up, down] of [
        ["x", dx, 32, 64],
        ["y", dy, 8, 16],
      ] as const)
        for (let i = 0; i < Math.abs(n); i++) {
          if (!viewer.sendPointer(x, y, buttons, n < 0 ? up : down)) break
          residue[axis] -= Math.sign(n)
        }
    }
  }

  // 在触发手势中读取剪贴板，并把读取和发送排在后续输入之前。
  pasteFromClipboard(
    key: string,
    button: boolean,
    held: readonly (string | number)[] = [],
    modifiers?: readonly string[]
  ): void {
    if (
      this.$readOnly.get() ||
      this.$phase.get() !== "connected" ||
      !this.isVisible()
    )
      return
    this.send({
      kind: "paste",
      key,
      button,
      physical: this.usesRemoteIME(),
      control:
        button &&
        !held.some((key) => key === "Control" || key === 224 || key === 228),
      textModifiers: modifiers,
      read: readDesktopClipboard().catch(() => ({})),
    })
  }

  private async sendPaste(
    viewer: DesktopViewer,
    input: DesktopPaste,
    paste: { upload?: DesktopClipboardContent }
  ): Promise<void> {
    let timer: ReturnType<typeof setTimeout> | undefined
    let failure: keyof typeof desktopNotices = "readClipboard"
    try {
      const { text, image, clipboardError } = input.read
        ? await input.read
        : input
      if (this.runningPaste !== paste) return
      if (clipboardError) return this.reportOperation(clipboardError)
      if (image?.size === 0 || (input.button && !text && !image))
        return this.reportOperation("readClipboard")
      if (input.button && !input.physical && text && !image) {
        const mods = input.textModifiers ?? []
        if (mods.length && /^[\x20-\x7e]$/.test(text))
          viewer.sendKeys([...new Set([...mods, text])])
        else viewer.typeText(text)
        return
      }
      if (text || image) {
        if (image)
          timer = setTimeout(() => {
            if (this.runningPaste === paste) this.reportOperation("sending")
          }, 500)
        const textBytes = text ? new TextEncoder().encode(text).length : 0
        if (textBytes + (image?.size ?? 0) > maxClipboardBytes)
          return this.reportOperation(image ? "tooLarge" : "clipboard")
        const png = image && (await encodeClipboardPNG(image))
        if (this.runningPaste !== paste) return
        if (png && textBytes + png.size > maxClipboardBytes)
          return this.reportOperation("tooLarge")
        const content = {
          text,
          png: png && new Uint8Array(await png.arrayBuffer()),
        }
        if (this.runningPaste !== paste) return
        if (!equalClipboard(content, this.confirmedClipboard)) {
          failure = image ? "sendImage" : "clipboard"
          this.confirmedClipboard = undefined
          paste.upload = content
          await viewer.setClipboardContent(content)
          if (this.runningPaste !== paste) return
          // 等待期间的通知是远端实际内容，不由同一次上传回执覆盖。
          this.confirmedClipboard ??= content
        }
      }
      failure = "input"
      if (!input.physical) {
        if (
          !viewer.sendKeys(input.control ? ["Control", input.key] : [input.key])
        )
          this.reportOperation("input")
      } else {
        if (input.control && !viewer.sendPhysicalKey(224, true))
          return this.reportOperation("input")
        const sent =
          viewer.sendPhysicalKey(25, true) && viewer.sendPhysicalKey(25, false)
        const released = !input.control || viewer.sendPhysicalKey(224, false)
        if (!sent || !released) this.reportOperation("input")
      }
    } catch (error) {
      if (this.runningPaste === paste)
        this.reportOperation(error instanceof RangeError ? "tooLarge" : failure)
    } finally {
      clearTimeout(timer)
      if (this.runningPaste === paste) {
        this.runningPaste = undefined
        while (!this.runningPaste && this.queuedInputs.length)
          this.sendInput(viewer, this.queuedInputs.shift()!)
      }
    }
  }

  private async receiveClipboard(
    content: DesktopClipboardContent
  ): Promise<void> {
    const echo =
      equalClipboard(content, this.confirmedClipboard) ||
      equalClipboard(content, this.runningPaste?.upload)
    this.confirmedClipboard = content
    if (echo || !this.focused || !this.isVisible()) return
    const signal = this.transportSignal
    try {
      await writeDesktopClipboard(content)
    } catch {
      if (
        !content.png?.length ||
        signal !== this.transportSignal ||
        !this.isVisible()
      )
        return
      this.reportOperation("copyImage", {
        label: i18n.t("workspace.desktop.copyImage"),
        onClick: () => {
          const latest = this.confirmedClipboard
          if (
            signal !== this.transportSignal ||
            signal?.aborted ||
            !this.isVisible() ||
            !latest?.png?.length
          )
            return
          void writeDesktopClipboard(latest).catch(() => {
            if (signal === this.transportSignal)
              this.reportOperation("copyImageFailed")
          })
        },
      })
    }
  }

  // 自定义分辨率由对话框显示失败，不经即时操作提示。
  async submitResolution(size: Size): Promise<boolean> {
    const viewer = this.viewer
    const signal = this.transportSignal
    if (!viewer || !signal || signal.aborted || this.$readOnly.get())
      return false
    return this.changeDisplay(
      viewer,
      signal,
      { kind: "resize", ...size },
      false
    )
  }

  // 读取显示器，单屏时一并读取分辨率。
  private async readDisplays(
    viewer: DesktopViewer,
    signal: AbortSignal
  ): Promise<void> {
    try {
      const displays = await viewer.listDisplays()
      if (signal.aborted) return
      this.$displays.set(displays)
      if (displays.length === 1)
        await this.readDisplayModes(viewer, signal, displays[0].ID)
    } catch {
      if (!signal.aborted) this.reportOperation("input")
    }
  }

  // 修改显示器或分辨率，并刷新相应屏幕的分辨率列表。
  private async changeDisplay(
    viewer: DesktopViewer,
    signal: AbortSignal,
    input: Extract<
      DesktopInput,
      { kind: "display" | "displayMode" | "resize" }
    >,
    notify = true
  ): Promise<boolean> {
    // 1. 请求远端改屏。
    this.$remotePictureSize.set(undefined)
    try {
      switch (input.kind) {
        case "display":
          await viewer.switchDisplay(input.id)
          break
        case "displayMode":
          await viewer.setDisplayMode(input.id, input.modeID)
          break
        case "resize":
          await viewer.resizeDesktop(input.width, input.height)
          break
      }
    } catch {
      if (notify && !signal.aborted)
        this.reportOperation(input.kind === "display" ? "display" : "resize")
      return false
    }
    // 2. 更新所选显示器，读取该屏最新支持的分辨率。
    if (signal.aborted) return false
    if (input.kind === "display") this.$selectedDisplayID.set(input.id)
    const id =
      input.kind === "resize"
        ? (this.$selectedDisplayID.get() ??
          (this.$displays.get().length === 1
            ? this.$displays.get()[0].ID
            : undefined))
        : input.id
    if (id !== undefined) {
      if (input.kind !== "display") this.$displayModes.set({ id, modes: [] })
      await this.readDisplayModes(viewer, signal, id)
    }
    return true
  }

  private async readDisplayModes(
    viewer: DesktopViewer,
    signal: AbortSignal,
    id: string
  ): Promise<void> {
    let modes: DisplayMode[] = []
    try {
      modes = await viewer.displayModes(id)
    } catch {
      if (!signal.aborted) this.reportOperation("input")
    }
    if (!signal.aborted) this.$displayModes.set({ id, modes })
  }

  private warnRemoteIME(): void {
    if (
      this.remoteIMEWarned ||
      this.$phase.get() !== "connected" ||
      $desktopInputMethod.get() !== "remote" ||
      this.usesRemoteIME()
    )
      return
    this.remoteIMEWarned = true
    this.reportOperation("remoteIME")
  }

  private reportOperation(
    operation: keyof typeof desktopNotices,
    action?: { label: string; onClick(): void }
  ): void {
    if (
      this.$phase.get() !== "connected" ||
      this.transportSignal?.aborted ||
      this.connection.$state.get() !== "connected"
    )
      return
    notifyTransient(
      `desktop-${this.toastScope}-${operation}`,
      i18n.t(desktopNotices[operation], { executor: this.executorID }),
      operation === "sending" ||
        operation === "remoteIME" ||
        operation === "copyImage"
        ? "info"
        : "error",
      action
    )
  }
}
