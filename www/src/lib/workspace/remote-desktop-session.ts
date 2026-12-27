import { atom } from "nanostores"
import { $appState, isOpenVaalaAppHost } from "../api/app-bridge"
import type {
  DesktopError,
  DesktopHostVersionMismatchParams,
} from "../api/protocol.gen"
import type { ServerConnection } from "../api/server-connection"
import type { Display, DisplayMode } from "../../generated/desktop/go-desktop"
import type {
  DesktopViewer,
  ViewerStartOptions,
  ViewerState,
} from "../../generated/desktop/desktop-viewer"
import {
  $desktopQuality,
  $desktopTransferSize,
  type DesktopTransferSize,
} from "../appearance/preferences"
import type { DesktopInput, Size } from "./remote-desktop-input"
import { attachDesktopTransport } from "./remote-desktop-transport"
import { parseURL } from "../utils"

export type RemoteDesktopPhase =
  "idle" | "attaching" | "connected" | "disconnected"
const videoCodecs = ["h264", "h265", "av1"] as const
export type DesktopEncoding = "auto" | "off" | (typeof videoCodecs)[number]
type DesktopScreen = Size & {
  canResize: boolean
  separateCursor: boolean
  nativeTouch: boolean
  canSetOutputSize: boolean
  canSetPictureLatency: boolean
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
type DesktopOperation = "resize" | "display" | "clipboard"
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

// 页面所在的电脑就是运行 serve 的电脑吗？App 内按宿主档案判断，网页按 serve 地址是否回环地址判断，World 链接不算。
function isSameMachine(entry: ServerConnection["entry"]): boolean {
  if (isOpenVaalaAppHost())
    return !!$appState.get()?.servers.find(({ id }) => id === entry.serverID)
      ?.isLocal
  return (
    !entry.url.includes("#world=") &&
    /^(localhost|\[::1\]|127(\.\d+){3})$/.test(
      parseURL(entry.url)?.hostname ?? ""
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
  readonly $readOnly = atom(false)
  readonly $encoding = atom<DesktopEncoding>("auto")
  readonly $codecs = atom<(typeof videoCodecs)[number][]>([])
  readonly $videoAvailable = atom(false)
  readonly $showStreamInfo = atom(false)
  readonly $streamInfo = atom<DesktopStreamInfo | undefined>(undefined)
  readonly $operationError = atom<
    { message: string; operation?: DesktopOperation } | undefined
  >(undefined)
  readonly $displays = atom<Display[]>([])
  readonly $displayModes = atom<
    { id: string; modes: DisplayMode[] } | undefined
  >(undefined)
  private readonly connection: ServerConnection
  private readonly executorID: string
  private readonly createViewer: CreateViewer
  private readonly stopListening: (() => void)[]
  private surface?: HTMLDivElement
  private viewer?: DesktopViewer
  private viewerAssets?: ViewerStartOptions
  private panelVisible = false
  private disposed = false
  private generation = 0
  private hostVersionNoticeDismissed = false
  private transportSignal?: AbortSignal
  private videoFailed = false
  private focused = false
  private controlDown = false
  private syncedClipboardText?: string
  private clipboardWriteQueued = false
  private beforeKeyboardInput?: () => void
  private outputViewSize: Size = { width: 0, height: 0 }
  private outputDensity = 1
  private outputZoom = 1
  private outputPointerDown = false
  private lastOutputSize?: OutputSize
  private outputSizeTimer?: ReturnType<typeof setTimeout>
  private streamInfoTimer?: ReturnType<typeof setInterval>

  constructor(
    connection: ServerConnection,
    executorID: string,
    loadViewer = createViewer
  ) {
    this.connection = connection
    this.executorID = executorID
    this.createViewer = loadViewer
    this.$readOnly.set(
      executorID === "local" && isSameMachine(connection.entry)
    )
    this.stopListening = [
      connection.$state.listen(this.updateVisibility),
      this.$readOnly.listen(() => {
        this.controlDown = false
        this.updateInput()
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
    this.updateVisibility()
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
    return (
      this.panelVisible && globalThis.document?.visibilityState !== "hidden"
    )
  }

  // 连接恢复后接回桌面；有明确失败原因时等待用户重试。
  private updateVisibility = (): void => {
    // 1. 隐藏或离线时结束桌面流。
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
        codecs:
          this.videoFailed || encoding === "off"
            ? "none"
            : encoding === "auto"
              ? videoCodecs
              : encoding,
        transportFactory: async (ctx) => {
          this.transportSignal = ctx.signal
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
    this.transportSignal = undefined
    this.$phase.set(this.$error.get() ? "disconnected" : "idle")
    this.viewer?.stop()
    this.clearAttachedState(keepScreen)
  }

  // 清除已结束接入的输入和画面元数据。
  private clearAttachedState(keepScreen: boolean): void {
    this.controlDown = false
    this.syncedClipboardText = undefined
    this.clipboardWriteQueued = false
    clearTimeout(this.outputSizeTimer)
    this.lastOutputSize = undefined
    this.$remotePictureSize.set(undefined)
    if (!keepScreen) this.$screen.set(undefined)
    this.$cursor.set(undefined)
    this.$pointer.set(undefined)
    this.$displays.set([])
    this.$displayModes.set(undefined)
    this.$selectedDisplayID.set(undefined)
    this.$operationError.set(undefined)
    this.updateStreamInfo()
  }

  private fail(error: DesktopSessionError): void {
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
      this.handleViewerState(viewer, detail, firstReady)
    })
    viewer.addEventListener("frame", ({ detail }) => {
      if (isAttached()) this.handleFrame(viewer, detail)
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
    viewer.addEventListener("clipboard", ({ detail: { text } }) => {
      if (!isAttached() || !this.focused || !text) return
      const signal = this.transportSignal
      void navigator.clipboard?.writeText(text).then(
        () => {
          if (signal === this.transportSignal && !signal?.aborted) {
            this.syncedClipboardText = text
            this.clipboardWriteQueued = false
          }
        },
        () => undefined
      )
    })
    viewer.addEventListener("operationerror", ({ detail }) => {
      if (!isAttached() || detail.code === "digitizer-stale") return
      const operation = this.clipboardWriteQueued ? "clipboard" : undefined
      if (operation) {
        this.clipboardWriteQueued = false
        this.syncedClipboardText = undefined
      }
      this.reportOperation(detail, operation)
    })
  }

  // 处理握手、解码回退及连接失败。
  private handleViewerState(
    viewer: DesktopViewer,
    state: ViewerState,
    firstReady: boolean
  ): void {
    // 1. 回退的断开只替换传输，保持旧画面，不显示错误。
    if (state.phase === "disconnected") {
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
    const { cursor, resize, outputSize, touch, pictureLatency } =
      viewer.getCapabilities()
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
      separateCursor: cursor,
      nativeTouch: touch,
      canSetOutputSize: outputSize,
      canSetPictureLatency: pictureLatency,
    })
    this.$hasPicture.set(true)
    this.$phase.set("connected")
    // 2. 把当前画质、传输尺寸和统计偏好应用到新流。
    if (connecting) {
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
    void request.catch((error: unknown) => {
      if (!signal?.aborted && signal === this.transportSignal)
        this.reportOperation(error)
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
    const enabled = !this.$readOnly.get() && viewer.inputAvailable
    if (viewer.state.inputEnabled !== enabled) viewer.setInputEnabled(enabled)
  }

  // 释放 Viewer 管理的已按下输入，保留只读状态。
  releaseAll(): void {
    this.controlDown = false
    if (!this.viewer?.state.inputEnabled) return
    this.viewer.setInputEnabled(false)
    this.updateInput()
  }

  // 把本地输入转发到 Viewer，首帧前不发送。
  send(input: DesktopInput, source?: "touch"): void {
    // 1. 按只读和当前画面状态判断是否接收输入。
    const viewer = this.viewer
    if (!viewer || this.$phase.get() !== "connected" || this.$readOnly.get())
      return
    if (
      source !== "touch" &&
      (input.kind === "key" || input.kind === "text" || input.kind === "paste")
    )
      this.beforeKeyboardInput?.()
    // 2. 转发键鼠、触点、剪贴板或显示器操作。
    switch (input.kind) {
      case "key":
        if (viewer.sendKey(input.key, input.down) && input.key === "Control")
          this.controlDown = input.down
        break
      case "text":
        viewer.typeText(input.text)
        break
      case "paste":
        if (input.text && input.text !== this.syncedClipboardText) {
          if (
            !viewer.getCapabilities().clipboard ||
            !viewer.sendClipboard(input.text)
          ) {
            this.clipboardWriteQueued = false
            this.syncedClipboardText = undefined
            this.reportOperation("Desktop clipboard was rejected", "clipboard")
            return
          }
          this.syncedClipboardText = input.text
          this.clipboardWriteQueued = true
        }
        if (
          viewer.sendKeys([input.key]) &&
          this.$operationError.get()?.operation === "clipboard"
        )
          this.$operationError.set(undefined)
        break
      case "mouse": {
        const { x, y, buttons, wheel_x = 0, wheel_y = 0 } = input
        if (!wheel_x && !wheel_y) viewer.sendPointer(x, y, buttons)
        for (let i = 0; i < Math.abs(wheel_x); i++)
          viewer.sendPointer(x, y, buttons, wheel_x < 0 ? 32 : 64)
        for (let i = 0; i < Math.abs(wheel_y); i++)
          viewer.sendPointer(x, y, buttons, wheel_y < 0 ? 8 : 16)
        break
      }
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

  // 读取本机剪贴板；仍在同一次有焦点的接入且按着 Ctrl 才粘贴。
  async pasteFromClipboard(
    key: string,
    readText: () => Promise<string> | undefined
  ): Promise<void> {
    // 1. 保存本次接入并读取剪贴板。
    if (!this.focused || !this.controlDown || this.$readOnly.get()) return
    const signal = this.transportSignal
    let text: string | undefined
    try {
      text = await readText()
    } catch {
      /* 沿用远端剪贴板。 */
    }
    // 2. 焦点、Ctrl 或接入变化时作废粘贴。
    if (
      signal !== this.transportSignal ||
      signal?.aborted ||
      !this.focused ||
      !this.controlDown
    )
      return
    this.send({ kind: "paste", key, text })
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
    } catch (error) {
      if (!signal.aborted) this.reportOperation(error)
    }
  }

  // 修改显示器或分辨率，并刷新相应屏幕的分辨率列表。
  private async changeDisplay(
    viewer: DesktopViewer,
    signal: AbortSignal,
    input: Extract<DesktopInput, { kind: "display" | "displayMode" | "resize" }>
  ): Promise<void> {
    // 1. 请求远端改屏。
    this.$operationError.set(undefined)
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
    } catch (error) {
      if (!signal.aborted)
        this.reportOperation(
          error,
          input.kind === "display" ? "display" : "resize"
        )
      return
    }
    // 2. 更新所选显示器，读取该屏最新支持的分辨率。
    if (signal.aborted) return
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
  }

  private async readDisplayModes(
    viewer: DesktopViewer,
    signal: AbortSignal,
    id: string
  ): Promise<void> {
    let modes: DisplayMode[] = []
    try {
      modes = await viewer.displayModes(id)
    } catch (error) {
      if (!signal.aborted) this.reportOperation(error)
    }
    if (!signal.aborted) this.$displayModes.set({ id, modes })
  }

  private reportOperation(error: unknown, operation?: DesktopOperation): void {
    const message =
      typeof error === "object" && error && "message" in error
        ? String(error.message)
        : String(error)
    this.$operationError.set({ message, operation })
  }
}
