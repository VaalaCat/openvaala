import { atom } from "nanostores"
import { $appState, isOpenVaalaAppHost } from "../api/app-bridge"
import type { DesktopError } from "../api/protocol.gen"
import type {
  GlobalServerNotification,
  ServerConnection,
} from "../api/server-connection"
import {
  $desktopQuality,
  $desktopTransferSize,
  type DesktopTransferSize,
} from "../appearance/preferences"
import type { DesktopInput, Size } from "./remote-desktop-input"
import type {
  DesktopEncoding,
  DesktopScreen,
  DesktopStreamInfo,
  DesktopWorkerEvent,
  DesktopWorkerRequest,
} from "./remote-desktop.worker"
import { parseURL } from "../utils"

export type RemoteDesktopPhase =
  "idle" | "attaching" | "connected" | "disconnected"
type DesktopWorkerLoadError = { code: "worker_load_failed"; message: string }
type RemoteCursor = { image?: ImageBitmap; hotX: number; hotY: number }
type OutputSize = Extract<DesktopInput, { kind: "outputSize" }>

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
      kind: "outputSize",
      percent: choice === "original" ? 100 : Number(choice),
      width: 0,
      height: 0,
    }
  if (!view.width || !view.height) return
  return {
    kind: "outputSize",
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

// 一个桌面标签页持有一个 Worker 和服务端桌面流；面板可见时接入。
export class RemoteDesktopSession {
  readonly $phase = atom<RemoteDesktopPhase>("idle")
  readonly $error = atom<
    Error | DesktopError | DesktopWorkerLoadError | undefined
  >(undefined)
  readonly $screen = atom<DesktopScreen | undefined>(undefined)
  readonly $remotePictureSize = atom<Size | undefined>(undefined)
  readonly $hasPicture = atom(false)
  readonly $selectedDisplayID = atom<string | undefined>(undefined)
  readonly $cursor = atom<RemoteCursor | undefined>(undefined)
  readonly $pointer = atom<{ x: number; y: number } | undefined>(undefined)
  readonly $readOnly = atom(false)
  readonly $encoding = atom<DesktopEncoding>("auto")
  readonly $codecs = atom<
    Extract<DesktopWorkerEvent, { kind: "codecs" }>["codecs"]
  >([])
  readonly $videoAvailable = atom(false)
  readonly $showStreamInfo = atom(false)
  readonly $streamInfo = atom<DesktopStreamInfo | undefined>()
  private streamInfoTimer?: ReturnType<typeof setInterval>
  readonly $operationError = atom<
    | Pick<
        Extract<DesktopWorkerEvent, { kind: "operationError" }>,
        "message" | "operation"
      >
    | undefined
  >(undefined)
  readonly $displays = atom<
    Extract<DesktopWorkerEvent, { kind: "displays" }>["displays"]
  >([])
  readonly $displayModes = atom<
    Extract<DesktopWorkerEvent, { kind: "displayModes" }> | undefined
  >(undefined)
  private readonly connection: ServerConnection
  private readonly executorID: string
  private readonly stopListening: (() => void)[]
  private canvas: HTMLCanvasElement | null = null
  private previewCanvas: HTMLCanvasElement | null = null
  private stopPreview?: () => void
  private boundCanvas?: HTMLCanvasElement
  private worker?: Worker
  private panelVisible = false
  private disposed = false
  private generation = 0
  private streamID?: number
  private pendingBytes: Uint8Array<ArrayBuffer>[] = []
  private video = true
  private focused = false
  private readonly pressedKeys = new Set<string>()
  private mouse?: Extract<DesktopInput, { kind: "mouse" }>
  private beforeKeyboardInput?: () => void
  private outputViewSize: Size = { width: 0, height: 0 }
  private outputDensity = 1
  private outputZoom = 1
  private outputPointerDown = false
  private lastOutputSize?: OutputSize
  private outputSizeTimer?: ReturnType<typeof setTimeout>

  constructor(connection: ServerConnection, executorID: string) {
    this.connection = connection
    this.executorID = executorID
    // 打开本机自己的桌面时默认只读。
    this.$readOnly.set(
      executorID === "local" && isSameMachine(connection.entry)
    )
    this.stopListening = [
      connection.listenServer((event) => this.handleNotification(event)),
      connection.listenDesktopBytes((streamID, data) => {
        if (streamID !== this.streamID) return
        const bytes = data.slice()
        this.post({ kind: "bytes", generation: this.generation, data: bytes }, [
          bytes.buffer,
        ])
      }),
      connection.$state.listen(this.updateVisibility),
      this.$readOnly.listen((readOnly) => {
        if (readOnly) this.releaseAll()
      }),
      this.$showStreamInfo.listen(() => this.updateStreamInfo()),
      $desktopTransferSize.listen(() => this.updateOutputSize(true)),
      $desktopQuality.listen(() => this.sendQuality()),
    ]
    globalThis.document?.addEventListener(
      "visibilitychange",
      this.updateVisibility
    )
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

  private updateOutputSize(manual: boolean): void {
    clearTimeout(this.outputSizeTimer)
    if (
      !this.isVisible() ||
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
      this.post({ kind: "input", generation: this.generation, input: next })
    }
    if (manual || !next.width) send()
    else this.outputSizeTimer = setTimeout(send, 300)
  }

  private sendQuality(): void {
    if (
      !this.isVisible() ||
      this.$phase.get() !== "connected" ||
      !this.$screen.get()?.canSetPictureLatency
    )
      return
    const milliseconds = { balanced: 120, smooth: 60, clear: 0 }[
      $desktopQuality.get()
    ]
    this.post({
      kind: "input",
      generation: this.generation,
      input: { kind: "pictureLatency", milliseconds },
    })
  }

  // 登记当前画布；同一个 DOM 节点保留既有的转移。
  setCanvas(
    canvas: HTMLCanvasElement | null,
    preview: HTMLCanvasElement | null = null
  ): void {
    this.canvas = canvas
    this.previewCanvas = preview
    if (
      canvas &&
      this.boundCanvas !== canvas &&
      this.worker &&
      this.isVisible()
    ) {
      this.closeStream()
      this.updateVisibility()
    }
  }

  // 根据面板可见性接入或释放桌面流。
  setVisible(visible: boolean): void {
    if (this.disposed || this.panelVisible === visible) return
    this.panelVisible = visible
    this.updateVisibility()
  }

  // 失焦时松开按着的键和按钮。
  setFocused(focused: boolean): void {
    this.focused = focused
    if (!focused) this.releaseAll()
  }

  // 键盘输入先释放面板尚在等待第二下的触摸板点按。
  setBeforeKeyboardInput(releasePendingTap?: () => void): void {
    this.beforeKeyboardInput = releasePendingTap
  }

  // 转发一条输入；只读或首帧未到时不发送。
  send(input: DesktopInput, source?: "touch"): void {
    if (
      this.$phase.get() !== "connected" ||
      (input.kind !== "cancelTouches" && this.$readOnly.get())
    )
      return
    if (
      source !== "touch" &&
      (input.kind === "key" || input.kind === "text" || input.kind === "paste")
    )
      this.beforeKeyboardInput?.()
    if (
      input.kind === "resize" ||
      input.kind === "display" ||
      input.kind === "displayMode"
    ) {
      this.$operationError.set(undefined)
      this.$remotePictureSize.set(undefined)
    }
    if (input.kind === "key") {
      if (input.down) this.pressedKeys.add(input.key)
      else this.pressedKeys.delete(input.key)
    } else if (input.kind === "mouse") this.mouse = input
    this.post({ kind: "input", generation: this.generation, input })
  }

  // 读取本机剪贴板，仍在同一个有焦点的接入且按着 Ctrl 才粘贴。
  async pasteFromClipboard(
    key: string,
    readText: () => Promise<string> | undefined
  ): Promise<void> {
    if (
      !this.focused ||
      !this.pressedKeys.has("Control") ||
      this.$readOnly.get()
    )
      return
    const generation = this.generation
    let text: string | undefined
    try {
      text = await readText()
    } catch {
      // 1. 无法读取时沿用远端自己的剪贴板。
    }
    // 2. 会话、焦点或 Ctrl 已变化时作废这次粘贴。
    if (
      generation !== this.generation ||
      !this.focused ||
      !this.pressedKeys.has("Control")
    )
      return
    this.send({ kind: "paste", key, text })
  }

  // 倒序松开按着的键，再松开鼠标按钮。
  releaseAll(): void {
    if (this.streamID !== undefined) {
      if (this.$screen.get()?.nativeTouch)
        this.post({
          kind: "input",
          generation: this.generation,
          input: { kind: "cancelTouches" },
        })
      for (const key of [...this.pressedKeys].reverse())
        this.post({
          kind: "input",
          generation: this.generation,
          input: { kind: "key", key, down: false },
        })
      const mouse = this.mouse
      if (mouse?.buttons)
        this.post({
          kind: "input",
          generation: this.generation,
          input: { ...mouse, buttons: 0, wheel_x: 0, wheel_y: 0 },
        })
    }
    this.pressedKeys.clear()
    this.mouse = undefined
  }

  // 重新接入；手动重试重新探测视频。
  reconnect(): void {
    this.closeStream()
    this.video = true
    this.$error.set(undefined)
    this.updateVisibility()
  }

  // 只替换画面接入，首帧到达前保留最后一帧。
  setEncoding(encoding: DesktopEncoding): void {
    if (encoding === this.$encoding.get()) return
    this.$encoding.set(encoding)
    this.video = true
    this.$videoAvailable.set(false)
    this.closeStream(true)
    this.$error.set(undefined)
    if (this.isVisible() && this.connection.$state.get() === "connected")
      this.open(true)
  }

  // 停止订阅、释放流和 Worker。
  dispose(): void {
    this.disposed = true
    clearInterval(this.streamInfoTimer)
    for (const stop of this.stopListening) stop()
    globalThis.document?.removeEventListener(
      "visibilitychange",
      this.updateVisibility
    )
    this.closeStream()
    this.worker?.terminate()
    this.worker = undefined
    this.canvas = null
    this.boundCanvas = undefined
  }

  // 面板和页面是否同时可见？
  private isVisible(): boolean {
    return (
      this.panelVisible && globalThis.document?.visibilityState !== "hidden"
    )
  }

  // 连接恢复后接回桌面；有明确失败原因时等待用户重试。
  private updateVisibility = (): void => {
    if (!this.isVisible()) {
      this.closeStream()
      return
    }
    if (this.connection.$state.get() !== "connected") {
      this.closeStream()
      this.$phase.set("disconnected")
      return
    }
    if (!this.$error.get()) this.open()
  }

  // 懒加载 Worker，等待 SDK ready 后再发 attach。
  private open(keepPicture = false): void {
    const phase = this.$phase.get()
    if (
      this.disposed ||
      !this.canvas ||
      phase === "attaching" ||
      phase === "connected"
    )
      return
    if (!keepPicture) this.$hasPicture.set(false)
    try {
      if (!this.worker) {
        const worker = new Worker(
          new URL("./remote-desktop.worker.ts", import.meta.url),
          { type: "module" }
        )
        worker.onmessage = (event: MessageEvent<DesktopWorkerEvent>) =>
          this.handleWorker(event.data)
        worker.onerror = (event) =>
          this.fail({ code: "worker_load_failed", message: event.message })
        this.worker = worker
      }
      if (this.boundCanvas !== this.canvas) {
        const canvas = this.canvas.transferControlToOffscreen()
        const preview = this.previewCanvas?.transferControlToOffscreen()
        this.post(
          { kind: "init", canvas, preview },
          preview ? [canvas, preview] : [canvas]
        )
        this.boundCanvas = this.canvas
      }
      this.$phase.set("attaching")
      const encoding = this.$encoding.get()
      this.post({
        kind: "open",
        generation: ++this.generation,
        video: this.video && encoding !== "off",
        ...(encoding !== "auto" && encoding !== "off" && { codec: encoding }),
      })
    } catch (error) {
      const message = error instanceof Error ? error.message : String(error)
      this.fail(
        this.worker
          ? new Error(message)
          : { code: "worker_load_failed", message }
      )
    }
  }

  // 在回复回调登记流号，交付先产生的握手数据。
  private attach(generation: number, version: number): void {
    void this.connection
      .call(
        "desktop/attach",
        { executor_id: this.executorID, protocol_version: version },
        ({ stream_id, desktop_id }) => {
          if (generation !== this.generation) {
            void this.connection
              .call("desktop/detach", { stream_id })
              .catch(() => undefined)
            return
          }
          this.streamID = stream_id
          for (const bytes of this.pendingBytes)
            this.connection.sendDesktop(stream_id, bytes)
          this.pendingBytes = []
          this.stopPreview = this.connection.openDesktopPreview(
            desktop_id,
            (bytes) => {
              if (generation !== this.generation) return
              const data = bytes.slice()
              this.post({ kind: "preview", generation, data }, [data.buffer])
            }
          )
        }
      )
      .catch((error: Error) => {
        if (generation === this.generation) this.fail(error)
      })
  }

  // 让本地接入失效；对端已结束的流不再发送 detach。
  private closeStream(keepScreen = false): void {
    // 1. 作废本地输入，远端在断开流时松开输入。
    this.pressedKeys.clear()
    clearTimeout(this.outputSizeTimer)
    this.lastOutputSize = undefined
    this.$remotePictureSize.set(undefined)
    this.mouse = undefined
    const generation = this.generation++
    const stream_id = this.streamID
    this.streamID = undefined
    this.stopPreview?.()
    this.stopPreview = undefined
    this.pendingBytes = []
    this.post({ kind: "close", generation })
    if (stream_id !== undefined)
      void this.connection
        .call("desktop/detach", { stream_id })
        .catch(() => undefined)
    if (!keepScreen) this.$screen.set(undefined)
    this.setCursor(undefined)
    this.$pointer.set(undefined)
    this.$displays.set([])
    this.$displayModes.set(undefined)
    this.$selectedDisplayID.set(undefined)
    this.$operationError.set(undefined)
    this.$phase.set(this.$error.get() ? "disconnected" : "idle")
    this.updateStreamInfo()
  }

  // 仅在有可见画面的接入上采样；每次恢复从新的时间点起算。
  private updateStreamInfo(): void {
    if (
      !this.$showStreamInfo.get() ||
      !this.isVisible() ||
      this.streamID === undefined ||
      this.$phase.get() !== "connected" ||
      !this.$screen.get()
    ) {
      clearInterval(this.streamInfoTimer)
      this.streamInfoTimer = undefined
      this.$streamInfo.set(undefined)
      return
    }
    if (this.streamInfoTimer !== undefined) return
    const generation = this.generation
    this.post({ kind: "sample", generation, reset: true })
    this.streamInfoTimer = setInterval(
      () => this.post({ kind: "sample", generation }),
      1000
    )
  }

  // 保存错误并停止本次流。
  private fail(error: Error | DesktopError | DesktopWorkerLoadError): void {
    this.$error.set(error)
    this.closeStream()
  }

  // 服务端已释放本次接入，保留协议携带的错误详情。
  private handleNotification(event: GlobalServerNotification): void {
    if (
      event.method !== "desktop/closed" ||
      this.streamID !== event.params.stream_id
    )
      return
    this.streamID = undefined
    this.fail(event.params.error)
  }

  // 处理所属流的消息；已作废的光标图片直接释放。
  private handleWorker(event: DesktopWorkerEvent): void {
    if (event.generation !== this.generation) {
      if (event.kind === "cursor") event.image?.close()
      return
    }
    switch (event.kind) {
      case "codecs":
        this.$codecs.set(event.codecs)
        break
      case "videoAvailable":
        this.$videoAvailable.set(true)
        break
      case "streamInfo":
        if (this.streamInfoTimer !== undefined) this.$streamInfo.set(event)
        break
      case "ready":
        this.attach(event.generation, event.version)
        break
      case "bytes":
        if (this.streamID === undefined) this.pendingBytes.push(event.data)
        else this.connection.sendDesktop(this.streamID, event.data)
        break
      case "screen": {
        const connecting = this.$phase.get() !== "connected"
        const knownSize = this.$remotePictureSize.get()
        if (
          !this.lastOutputSize ||
          (this.lastOutputSize.percent === 100 &&
            this.lastOutputSize.width === 0)
        ) {
          this.$remotePictureSize.set({
            width: event.width,
            height: event.height,
          })
        } else if (knownSize) {
          const { percent, width, height } = this.lastOutputSize
          const expected = getScaledDesktopSize(
            knownSize,
            percent,
            width,
            height
          )
          if (
            event.width !== expected.width ||
            event.height !== expected.height
          )
            this.$remotePictureSize.set(undefined)
        }
        this.$screen.set({
          width: event.width,
          height: event.height,
          canResize: event.canResize,
          ...(event.nativeTouch && { nativeTouch: event.nativeTouch }),
          ...(event.canSetOutputSize && {
            canSetOutputSize: event.canSetOutputSize,
          }),
          ...(event.canSetPictureLatency && {
            canSetPictureLatency: event.canSetPictureLatency,
          }),
        })
        this.$hasPicture.set(true)
        this.$phase.set("connected")
        if (connecting) {
          this.sendQuality()
          this.updateOutputSize(true)
        }
        this.updateStreamInfo()
        break
      }
      case "cursor":
        if (event.shapeChanged)
          this.setCursor({
            image: event.image,
            hotX: event.hotX,
            hotY: event.hotY,
          })
        this.$pointer.set(
          event.visible ? { x: event.x, y: event.y } : undefined
        )
        break
      case "clipboard":
        if (this.focused)
          void globalThis.navigator?.clipboard?.writeText(event.text).then(
            () => {
              if (event.generation === this.generation)
                this.post({
                  kind: "clipboardSynced",
                  generation: event.generation,
                  text: event.text,
                })
            },
            () => undefined
          )
        break
      case "displays":
        this.$displays.set(event.displays)
        break
      case "displayModes":
        this.$displayModes.set(event)
        break
      case "displaySelected":
        this.$selectedDisplayID.set(event.id)
        break
      case "pasted":
        if (this.$operationError.get()?.operation === "clipboard")
          this.$operationError.set(undefined)
        break
      case "operationError":
        this.$operationError.set({
          message: event.message,
          operation: event.operation,
        })
        break
      case "videoError":
        if (this.video && this.$encoding.get() !== "off") {
          this.video = false
          this.closeStream(true)
          this.open(true)
          break
        }
        this.fail(new Error(event.message))
        break
      case "error":
        this.fail(new Error(event.message))
        break
    }
  }

  // 换掉光标，订阅方拿到新图后释放旧图。
  private setCursor(cursor: RemoteCursor | undefined): void {
    const previous = this.$cursor.get()?.image
    this.$cursor.set(cursor)
    previous?.close()
  }

  private post(message: DesktopWorkerRequest, transfer?: Transferable[]): void {
    this.worker?.postMessage(message, transfer ?? [])
  }
}
