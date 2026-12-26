import type {
  DesktopVisual,
  DigitizerInfo,
  Display,
  DisplayMode,
  GoDesktopAPI,
  TouchContact,
  VideoCodec,
} from "../../generated/desktop/go-desktop"
import { MaxDesktopStreamPayload } from "../api/mux"
import { desktopKeysym, type DesktopInput } from "./remote-desktop-input"

type Bytes = Uint8Array<ArrayBuffer>
type Generation = { generation: number }
export type DesktopScreen = {
  width: number
  height: number
  canResize: boolean
  nativeTouch?: boolean
  canSetOutputSize?: boolean
  canSetPictureLatency?: boolean
}
export type DesktopEncoding = "auto" | "off" | keyof typeof videoConfigs
export type DesktopStreamInfo = {
  mode: "lossless" | "jpeg" | "video" | "partialVideo"
  codec?: VideoCodec
  frames: number
  bytes: number
  totalBytes: number
}
export type DesktopWorkerRequest =
  | { kind: "init"; canvas: OffscreenCanvas; preview?: OffscreenCanvas }
  | (Generation &
      (
        | { kind: "open"; video: boolean; codec?: BrowserCodec }
        | { kind: "sample"; reset?: boolean }
        | { kind: "bytes"; data: Bytes }
        | { kind: "preview"; data: Bytes }
        | { kind: "input"; input: DesktopInput }
        | { kind: "clipboardSynced"; text: string }
        | { kind: "close" }
      ))
export type DesktopWorkerEvent = Generation &
  (
    | { kind: "ready"; version: number }
    | { kind: "codecs"; codecs: BrowserCodec[] }
    | { kind: "videoAvailable" }
    | ({ kind: "streamInfo" } & DesktopStreamInfo)
    | { kind: "bytes"; data: Bytes }
    | ({ kind: "screen" } & DesktopScreen)
    | {
        kind: "cursor"
        x: number
        y: number
        visible: boolean
        hotX: number
        hotY: number
        shapeChanged: boolean
        image?: ImageBitmap
      }
    | { kind: "clipboard"; text: string }
    | { kind: "pasted" }
    | { kind: "displays"; displays: Display[] }
    | { kind: "displayModes"; id: string; modes: DisplayMode[] }
    | { kind: "displaySelected"; id: string }
    | {
        kind: "operationError"
        message: string
        operation?: "resize" | "display" | "clipboard"
      }
    | { kind: "videoError" | "error"; message: string }
  )
type DesktopWorkerPayload = DesktopWorkerEvent extends infer E
  ? E extends Generation
    ? Omit<E, "generation">
    : never
  : never
type TouchInput = Extract<DesktopInput, { kind: "touch" }>
type Input = ((api: GoDesktopAPI, handle: number) => number | Promise<void>) & {
  touches?: TouchInput[]
}
type VideoPacket = NonNullable<DesktopVisual["video"]>
type VideoOutput = {
  timestamp: number
  resolve(frame: VideoFrame): void
  reject(reason: unknown): void
}
const videoConfigs = {
  h264: { codec: "avc1.640028" },
  h265: { codec: "hev1.1.6.L120.B0" },
  av1: { codec: "av01.0.08M.08" },
} satisfies Partial<Record<VideoCodec, VideoDecoderConfig>>
type BrowserCodec = keyof typeof videoConfigs
const capacity = MaxDesktopStreamPayload
const handshakeTimeoutMs = 120_000
const maxPendingDesktopBytes = 16 << 20
const displayManagement = 1 << 7
// GDS1 的 FeatureCodecH264 到 FeatureCodecVP9 位表示协商出的编码格式。
const videoCodecFeatures = 0x1f << 21

const nativeCursorFlag = 1 << 0
const nativeClipboardFlag = 1 << 1
const nativeInputFlag = 1 << 2
const nativeJPEGFlag = 1 << 3
const nativeDisplaysFlag = 1 << 4
const nativeResizeFlag = 1 << 5
const desktopFlags =
  nativeCursorFlag |
  nativeClipboardFlag |
  nativeInputFlag |
  nativeJPEGFlag |
  nativeDisplaysFlag |
  nativeResizeFlag
const regionVideoMode = 3
const noNativeExtensions = 0

type DesktopStream = {
  generation: number
  api?: GoDesktopAPI
  handle: number
  pendingBytes: Bytes[]
  pendingByteCount: number
  inputs: Input[]
  timer?: ReturnType<typeof setTimeout>
  drawing: boolean
  operationPending: boolean
  capabilities?: number
  screen?: DesktopScreen
  displayedSequence?: string
  touchGeometry?: DigitizerInfo
  touchGeometryAttempt?: string
  touchGeometryPending?: Promise<void>
  geometryChanging?: boolean
  contactGeometry?: DigitizerInfo["Geometry"]
  contacts: Map<number, TouchContact>
  cursor?: ReturnType<GoDesktopAPI["cursorInfo"]>
  clipboardSequence?: number
  syncedClipboardText?: string
  decoder?: VideoDecoder
  videoOutput?: VideoOutput
  videoTimestamp: number
  codecs: BrowserCodec[]
  clipboardWriteQueued?: boolean
  displayID?: string
  videoAvailable?: boolean
}

// 加载配对的 Go runtime 和压缩 WASM，启动常驻的 SDK。
async function loadDesktopSDK(): Promise<GoDesktopAPI> {
  const [{ default: wasmURL }, { default: runtimeURL }] = await Promise.all([
    import("../../generated/desktop/go-desktop-browser.wasm.gz?url&no-inline"),
    import("../../generated/desktop/wasm_exec.js?url&no-inline"),
  ])
  const [, response] = await Promise.all([
    import(/* @vite-ignore */ runtimeURL),
    fetch(wasmURL),
  ])
  if (!response.ok || !response.body)
    throw new Error(`Desktop WASM: HTTP ${response.status}`)
  const bytes = await new Response(
    response.body.pipeThrough(new DecompressionStream("gzip"))
  ).arrayBuffer()
  const Go = (
    globalThis as typeof globalThis & {
      Go: new () => {
        importObject: WebAssembly.Imports
        run(instance: WebAssembly.Instance): Promise<void>
      }
    }
  ).Go
  const go = new Go()
  const { instance } = await WebAssembly.instantiate(bytes, go.importObject)
  void go.run(instance).catch((error: unknown) => {
    globalThis.reportError(error)
  })
  if (globalThis.GoDesktop?.abiVersion !== 1)
    throw new Error("Unsupported desktop WASM ABI")
  return globalThis.GoDesktop
}

// 返回浏览器实际能配置的候选解码器。
async function probeVideoCodecs(): Promise<BrowserCodec[]> {
  if (typeof VideoDecoder === "undefined") return []
  const codecs = Object.keys(videoConfigs) as BrowserCodec[]
  const supported = await Promise.all(
    codecs.map((codec) =>
      VideoDecoder.isConfigSupported({
        ...videoConfigs[codec],
        optimizeForLatency: true,
      }).then(
        (config) => config.supported,
        () => false
      )
    )
  )
  return codecs.filter((_, index) => supported[index])
}

// 一个 Worker 持有画布和 SDK；每次打开只替换本次流的运行状态。
export class DesktopWorker {
  private canvas?: OffscreenCanvas
  private previewCanvas?: OffscreenCanvas
  private readonly previewDecodes = new Set<{
    x: number
    y: number
    width: number
    height: number
  }>()
  private sdk?: Promise<GoDesktopAPI>
  private stream?: DesktopStream
  private frames = 0
  private bytes = 0
  private totalBytes = 0
  private sampledAt = performance.now()
  private mode: DesktopStreamInfo["mode"] = "lossless"
  private codec?: VideoCodec
  private readonly drainBuffer = new Uint8Array(capacity)
  private readonly post: (
    event: DesktopWorkerEvent,
    transfer?: Transferable[]
  ) => void
  private readonly loadSDK: () => Promise<GoDesktopAPI>

  constructor(
    post: (event: DesktopWorkerEvent, transfer?: Transferable[]) => void,
    loadSDK = loadDesktopSDK
  ) {
    this.post = post
    this.loadSDK = loadSDK
  }

  // 绑定画布，或把消息交给所属流。
  handle(message: DesktopWorkerRequest): void {
    if (message.kind === "init") {
      this.canvas = message.canvas
      this.previewCanvas = message.preview
      this.previewDecodes.clear()
      if (this.stream) this.stream.screen = undefined
      return
    }
    if (message.kind === "open") {
      void this.open(message.generation, message.video, message.codec)
      return
    }
    const stream = this.stream
    if (!stream || stream.generation !== message.generation) return
    if (message.kind === "sample") {
      const now = performance.now()
      const seconds = (now - this.sampledAt) / 1000
      if (!message.reset && seconds > 0)
        this.emit(stream, {
          kind: "streamInfo",
          mode: this.mode,
          codec: this.codec,
          frames: Math.round(this.frames / seconds),
          bytes: this.bytes / seconds,
          totalBytes: this.totalBytes,
        })
      this.frames = this.bytes = 0
      this.sampledAt = now
      return
    }
    if (message.kind === "close") {
      this.close()
      return
    }
    if (message.kind === "clipboardSynced") {
      stream.syncedClipboardText = message.text
      stream.clipboardWriteQueued = false
      return
    }
    if (message.kind === "preview") {
      if (
        stream.api?.feedNativeLane(stream.handle, 2, message.data) ===
        message.data.length
      ) {
        this.bytes += message.data.length
        this.totalBytes += message.data.length
      }
    } else if (message.kind === "bytes") {
      if (!message.data.length) return
      this.bytes += message.data.length
      this.totalBytes += message.data.length
      stream.pendingBytes.push(message.data)
      stream.pendingByteCount += message.data.length
      try {
        this.feedPendingBytes(stream)
      } catch (error) {
        this.fail(stream, "error", error)
        return
      }
    } else this.queueInput(stream, message.input)
    this.schedulePump(stream, 0)
  }

  // 初始化一个新句柄，并报告握手使用的协议版本。
  private async open(generation: number, video: boolean, codec?: BrowserCodec) {
    this.close()
    const stream: DesktopStream = {
      generation,
      handle: 0,
      pendingBytes: [],
      pendingByteCount: 0,
      inputs: [],
      contacts: new Map(),
      drawing: false,
      operationPending: false,
      videoTimestamp: 0,
      codecs: [],
    }
    this.stream = stream
    try {
      this.sdk ??= this.loadSDK().catch((error: unknown) => {
        this.sdk = undefined
        throw error
      })
      const [api, supported] = await Promise.all([this.sdk, probeVideoCodecs()])
      if (this.stream !== stream) return
      const codecs = video
        ? supported.filter((id) => !codec || id === codec)
        : []
      stream.codecs = codecs
      this.emit(stream, { kind: "codecs", codecs: supported })
      const handle = api.createNativeLaneClient(
        capacity,
        1 << 24,
        true,
        desktopFlags,
        regionVideoMode,
        codecs,
        noNativeExtensions,
        handshakeTimeoutMs,
        0,
        8 << 10,
        8,
        256 * 1024
      )
      if (!handle) throw new Error("Could not open the desktop WASM session")
      stream.api = api
      stream.handle = handle
      this.emit(stream, { kind: "ready", version: api.sessionVersion() })
      this.schedulePump(stream, 0)
    } catch (error) {
      this.fail(stream, "error", error)
    }
  }

  // 唤醒字节泵，不等待图片解码或操作响应。
  private schedulePump(stream: DesktopStream, delay: number) {
    if (this.stream !== stream || !stream.api || stream.timer !== undefined)
      return
    stream.timer = setTimeout(() => {
      stream.timer = undefined
      this.pump(stream)
    }, delay)
  }

  // 立即交付入站字节，只保留 SDK 暂未接收的部分。
  private feedPendingBytes(stream: DesktopStream) {
    const { api, handle } = stream
    if (api) {
      // 1. 按顺序送入 SDK，保留未接收的尾部。
      while (stream.pendingBytes.length) {
        const data = stream.pendingBytes[0]
        const accepted = api.feed(handle, data)
        if (accepted < 0)
          throw new Error(
            api.status(handle)?.error || "Desktop input stream closed"
          )
        stream.pendingByteCount -= accepted
        if (accepted < data.length) {
          stream.pendingBytes[0] = data.subarray(accepted)
          break
        }
        stream.pendingBytes.shift()
      }
    }
    // 2. 同一段流只限制积压字节，不限制到达的分片数。
    if (stream.pendingByteCount > maxPendingDesktopBytes)
      throw new Error("Desktop receive queue is full")
  }

  // 收发字节、重试未接收的输入，并启动下一份画面。
  private pump(stream: DesktopStream) {
    if (this.stream !== stream) return
    const api = stream.api!
    const h = stream.handle
    try {
      // 1. 重试上次没有被 SDK 接收的字节。
      if (stream.pendingByteCount) this.feedPendingBytes(stream)
      // 2. SDK 准备好后发送输入，按 FIFO 重试队首的 -3。
      const state = api.status(h)
      if (!state || state.status >= 3)
        throw new Error(state?.error || "Desktop stream closed")
      if (state.status === 2) {
        if (stream.capabilities === undefined) {
          stream.capabilities = api.desktopCapabilities(h)
          if (stream.capabilities & videoCodecFeatures) {
            stream.videoAvailable = true
            this.emit(stream, { kind: "videoAvailable" })
          }
          if (stream.capabilities & displayManagement)
            stream.inputs.unshift(() => this.readDisplays(stream))
        }
        // SDK 的异步错误不带操作类型；有待确认的本机文字时按剪贴板失败提示。
        for (let error; (error = api.takeOperationError(h)) !== null;) {
          if (error.startsWith("session: remote digitizer-stale:")) {
            if (stream.touchGeometry) {
              stream.inputs.unshift((api, handle) => {
                const result = this.cancelSentTouches(stream, api, handle)
                if (result !== -3) this.invalidateTouchGeometry(stream)
                return result
              })
            }
            continue
          }
          const operation = stream.clipboardWriteQueued
            ? "clipboard"
            : undefined
          stream.syncedClipboardText = undefined
          stream.clipboardWriteQueued = false
          this.operationError(stream, error, operation)
        }
        this.prefetchTouchGeometry(stream)
        while (!stream.operationPending) {
          const index = stream.touchGeometry
            ? 0
            : stream.inputs.findIndex((input) => !input.touches)
          const input = stream.inputs[index]
          if (!input) break
          const result = input(api, h)
          if (result === -3) break
          stream.inputs.splice(index, 1)
          if (typeof result !== "number") {
            stream.operationPending = true
            void result
              .catch((error: unknown) => this.operationError(stream, error))
              .finally(() => {
                stream.operationPending = false
                this.schedulePump(stream, 0)
              })
          } else if (result !== 0)
            this.operationError(stream, "Desktop input was rejected")
        }
        this.readMetadata(stream)
        if (!stream.drawing && this.canvas) {
          const visual = api.nextVisual(h)
          if (visual) {
            stream.drawing = true
            void this.draw(stream, visual)
              .catch((error: unknown) =>
                this.fail(
                  stream,
                  error instanceof DesktopVideoError ? "videoError" : "error",
                  error
                )
              )
              .finally(() => {
                stream.drawing = false
                this.schedulePump(stream, 0)
              })
          }
        }
      }
      // 3. 把 SDK 上行原样分段发送，包括握手、请求和输入。
      for (let i = 0; i < 16; i++) {
        const count = api.drain(h, this.drainBuffer)
        if (count < 0) throw new Error("Desktop output stream closed")
        if (!count) break
        const data = this.drainBuffer.slice(0, count)
        this.emit(stream, { kind: "bytes", data }, [data.buffer])
      }
      this.schedulePump(
        stream,
        stream.pendingBytes.length || stream.inputs.length ? 4 : 12
      )
    } catch (error) {
      this.fail(stream, "error", error)
    }
  }

  // 把输入展开成可单独重试的 SDK 操作。
  private queueInput(stream: DesktopStream, input: DesktopInput) {
    switch (input.kind) {
      case "touch": {
        if (!stream.screen?.nativeTouch) break
        const tail = stream.inputs.at(-1)?.touches
        if (input.phase === 2 && tail?.[0].phase === 2) {
          const index = tail.findIndex(({ id }) => id === input.id)
          if (index < 0) tail.push(input)
          else tail[index] = input
          break
        }
        const touches = [input]
        const send: Input = (api, handle) => {
          const info = stream.touchGeometry!
          const contacts: TouchContact[] = []
          for (const input of touches) {
            const previous = stream.contacts.get(input.id)
            if (input.phase === 1) {
              if (
                previous ||
                stream.contacts.size >= info.Capabilities.MaxTouches
              )
                continue
            } else if (!previous) continue
            contacts.push({
              ID: input.id,
              Phase: input.phase,
              Position:
                input.phase === 3
                  ? previous!.Position
                  : {
                      X: Math.floor(
                        (input.point.x * info.Geometry.Size.X) /
                          input.point.frameSize.width
                      ),
                      Y: Math.floor(
                        (input.point.y * info.Geometry.Size.Y) /
                          input.point.frameSize.height
                      ),
                    },
            })
          }
          if (!contacts.length) return 0
          const geometry = stream.contacts.size
            ? stream.contactGeometry!
            : info.Geometry
          const result = api.sendTouchFrame(
            handle,
            JSON.stringify({ Geometry: geometry, Contacts: contacts })
          )
          if (result === 0) {
            stream.contactGeometry = geometry
            for (const contact of contacts) {
              if (contact.Phase === 3) stream.contacts.delete(contact.ID)
              else stream.contacts.set(contact.ID, contact)
            }
          }
          return result
        }
        send.touches = touches
        stream.inputs.push(send)
        break
      }
      case "cancelTouches":
        if (!stream.touchGeometry)
          stream.inputs = stream.inputs.filter((input) => !input.touches)
        stream.inputs.push((api, handle) =>
          this.cancelSentTouches(stream, api, handle)
        )
        break
      case "mouse": {
        const { x, y, buttons, frameSize, wheel_x = 0, wheel_y = 0 } = input
        const pointer =
          (mask: number): Input =>
          (api, h) =>
            api.sendPointer(h, x, y, mask, frameSize.width, frameSize.height)
        if (!wheel_x && !wheel_y) stream.inputs.push(pointer(buttons))
        for (const [count, bit] of [
          [wheel_x, wheel_x < 0 ? 32 : 64],
          [wheel_y, wheel_y < 0 ? 8 : 16],
        ]) {
          for (let i = 0; i < Math.abs(count); i++)
            stream.inputs.push(pointer(buttons | bit), pointer(buttons))
        }
        break
      }
      case "key":
        stream.inputs.push((api, h) =>
          api.sendKey(h, desktopKeysym(input.key), input.down)
        )
        break
      case "text":
        stream.inputs.push((api, h) => api.typeText(h, input.text))
        break
      case "paste": {
        // 1. 剪贴板同步成功或无需同步时，把 V 按下和松开放回队首。
        const keysym = desktopKeysym(input.key)
        stream.inputs.push((api, h) => {
          const text = input.text
          if (text && text !== stream.syncedClipboardText) {
            const result = api.sendClipboard(h, text)
            if (result === -3) return result
            if (result !== 0) {
              stream.syncedClipboardText = undefined
              stream.clipboardWriteQueued = false
              this.operationError(
                stream,
                "Desktop clipboard was rejected",
                "clipboard"
              )
              return 0
            }
            stream.syncedClipboardText = text
            stream.clipboardWriteQueued = true
          }
          stream.inputs.splice(
            1,
            0,
            (api, h) => api.sendKey(h, keysym, true),
            (api, h) => {
              const result = api.sendKey(h, keysym, false)
              if (result === 0) this.emit(stream, { kind: "pasted" })
              return result
            }
          )
          return 0
        })
        break
      }
      case "outputSize":
        stream.inputs.push((api, h) =>
          api.setOutputSize(h, input.percent, input.width, input.height)
        )
        break
      case "pictureLatency":
        stream.inputs.push((api, h) =>
          api.setPictureLatency(h, input.milliseconds)
        )
        break
      case "resize":
        this.queueInput(stream, { kind: "cancelTouches" })
        stream.inputs.push((api, h) =>
          this.changeTouchGeometry(stream, () =>
            api.resizeDesktop(h, input.width, input.height)
          ).then(
            () =>
              stream.displayID === undefined
                ? undefined
                : this.readDisplayModes(stream, stream.displayID, true),
            (error: unknown) => this.operationError(stream, error, "resize")
          )
        )
        break
      case "display":
        this.queueInput(stream, { kind: "cancelTouches" })
        stream.inputs.push((api, h) =>
          this.changeTouchGeometry(stream, () =>
            api.switchDisplay(h, input.id)
          ).then(
            () => {
              stream.displayID = input.id
              this.emit(stream, { kind: "displaySelected", id: input.id })
              return this.readDisplayModes(stream, input.id)
            },
            (error: unknown) => this.operationError(stream, error, "display")
          )
        )
        break
      case "displayMode":
        this.queueInput(stream, { kind: "cancelTouches" })
        stream.inputs.push((api, h) =>
          this.changeTouchGeometry(stream, () =>
            api.setDisplayMode(h, input.id, input.modeID)
          ).then(
            () => this.readDisplayModes(stream, input.id, true),
            (error: unknown) => this.operationError(stream, error, "resize")
          )
        )
        break
    }
  }

  // 用原坐标标识取消已发送的触点；SDK 队列满时留到下一次发送。
  private cancelSentTouches(
    stream: DesktopStream,
    api: GoDesktopAPI,
    handle: number
  ) {
    if (!stream.contacts.size) return 0
    const contacts = [...stream.contacts.values()].map((contact) => ({
      ...contact,
      Phase: 4,
    }))
    const result = api.sendTouchFrame(
      handle,
      JSON.stringify({ Geometry: stream.contactGeometry, Contacts: contacts })
    )
    if (result === 0) stream.contacts.clear()
    return result
  }

  // 坐标查询独立于输入队列；同一帧不重复查询。
  private prefetchTouchGeometry(stream: DesktopStream) {
    const sequence = stream.displayedSequence
    if (
      !sequence ||
      !stream.screen?.nativeTouch ||
      stream.touchGeometry ||
      stream.geometryChanging ||
      stream.touchGeometryPending ||
      stream.touchGeometryAttempt === sequence
    )
      return
    stream.touchGeometryAttempt = sequence
    stream.touchGeometryPending = stream
      .api!.nativeDigitizer(stream.handle, sequence)
      .then(
        (info) => {
          if (stream.touchGeometryAttempt === sequence)
            stream.touchGeometry = info
        },
        (error: unknown) => {
          if (
            !errorMessage(error).startsWith("session: remote digitizer-stale:")
          )
            this.operationError(stream, error)
        }
      )
      .finally(() => {
        stream.touchGeometryPending = undefined
        this.schedulePump(stream, 0)
      })
  }

  // 放弃旧画面的触点；已发出的触点仍用原坐标取消。
  private invalidateTouchGeometry(stream: DesktopStream) {
    stream.touchGeometry = undefined
    stream.touchGeometryAttempt = undefined
    stream.inputs = stream.inputs.filter((input) => !input.touches)
  }

  // 改远端屏幕后再读取映射，不使用请求进行中的帧。
  private async changeTouchGeometry(
    stream: DesktopStream,
    change: () => Promise<void>
  ) {
    stream.geometryChanging = true
    this.invalidateTouchGeometry(stream)
    try {
      await change()
    } finally {
      stream.geometryChanging = false
    }
  }

  // 先公布显示器列表；单屏直接读取它的分辨率。
  private async readDisplays(stream: DesktopStream) {
    try {
      const displays = await stream.api!.listDisplays(stream.handle)
      if (this.stream !== stream) return
      this.emit(stream, { kind: "displays", displays })
      if (displays.length === 1) {
        stream.displayID = displays[0].ID
        await this.readDisplayModes(stream, stream.displayID)
      }
    } catch (error) {
      this.operationError(stream, error)
    }
  }

  // 分辨率查询失败不影响已公布的显示器列表。
  private async readDisplayModes(
    stream: DesktopStream,
    id: string,
    changed = false
  ) {
    if (changed) this.emit(stream, { kind: "displayModes", id, modes: [] })
    let modes: DisplayMode[] = []
    try {
      modes = await stream.api!.displayModes(stream.handle, id)
    } catch (error) {
      this.operationError(stream, error)
    }
    this.emit(stream, { kind: "displayModes", id, modes })
  }

  // 发布剪贴板变化和独立光标。
  private readMetadata(stream: DesktopStream) {
    const api = stream.api!
    const clip = api.clipboardSnapshot(stream.handle)
    if (clip && clip.sequence !== stream.clipboardSequence) {
      stream.clipboardSequence = clip.sequence
      if (clip.text) this.emit(stream, { kind: "clipboard", text: clip.text })
    }
    let cursor = api.cursorInfo(stream.handle)
    if (!cursor) return
    const previous = stream.cursor
    const shapeChanged =
      !previous ||
      cursor.shapeId !== previous.shapeId ||
      cursor.visible !== previous.visible
    if (!shapeChanged && cursor.x === previous.x && cursor.y === previous.y)
      return
    let image: ImageBitmap | undefined
    if (shapeChanged && cursor.visible && cursor.width && cursor.height) {
      const data = new Uint8ClampedArray(cursor.width * cursor.height * 4)
      const snapshot = api.copyCursorSnapshot(
        stream.handle,
        new Uint8Array(data.buffer)
      )
      if (!snapshot || snapshot.bytes !== data.length) return
      cursor = snapshot
      const shape = new OffscreenCanvas(cursor.width, cursor.height)
      shape
        .getContext("2d")!
        .putImageData(new ImageData(data, cursor.width, cursor.height), 0, 0)
      image = shape.transferToImageBitmap()
    }
    stream.cursor = cursor
    this.emit(
      stream,
      {
        kind: "cursor",
        x: cursor.x,
        y: cursor.y,
        visible: cursor.visible,
        hotX: cursor.hotspotX,
        hotY: cursor.hotspotY,
        shapeChanged,
        image,
      },
      image && [image]
    )
  }

  // 解码当前更新所需的图片和视频，按矩形顺序一次提交到画布。
  private async draw(stream: DesktopStream, visual: DesktopVisual) {
    if (visual.isPreviewOnly) {
      this.drawPreview(stream, visual)
      return
    }
    const images: (ImageBitmap | undefined)[] = []
    let videoFrame: VideoFrame | undefined
    try {
      // 1. 解码完再改写可见画布。
      for (const rect of visual.rects) {
        if (this.stream !== stream) return
        images.push(
          rect.kind === "rgba"
            ? undefined
            : await createImageBitmap(
                new Blob([new Uint8Array(rect.data)], {
                  type: `image/${rect.kind}`,
                })
              )
        )
      }
      if (this.stream !== stream) return
      if (visual.video)
        videoFrame = await this.decodeVideo(stream, visual.video)
      if (this.stream !== stream) return
      const canvas = this.canvas!
      const { width, height } = visual
      const context = canvas.getContext("2d", { alpha: false })
      if (!context) throw new Error("Desktop Canvas2D unavailable")
      // 2. 尺寸变化或整屏修复时覆盖画布，解码器重置不清底图。
      if (canvas.width !== width) canvas.width = width
      if (canvas.height !== height) canvas.height = height
      if (visual.isFullFrame) context.clearRect(0, 0, width, height)
      visual.rects.forEach(({ x, y, width, height, data }, i) => {
        const image = images[i]
        if (image) context.drawImage(image, x, y, width, height)
        else
          context.putImageData(
            new ImageData(new Uint8ClampedArray(data), width, height),
            x,
            y
          )
      })
      if (videoFrame && visual.video) {
        const { x, y, width, height } = visual.video.region
        context.drawImage(videoFrame, x, y, width, height)
        if (!stream.videoAvailable) {
          stream.videoAvailable = true
          this.emit(stream, { kind: "videoAvailable" })
        }
      }
      this.drawPreview(stream, visual)
      this.frames++
      stream.displayedSequence = visual.sequence
      this.codec = visual.video?.codec
      this.mode = visual.video
        ? visual.video.region.width === width &&
          visual.video.region.height === height
          ? "video"
          : "partialVideo"
        : visual.rects.some(({ kind }) => kind === "jpeg")
          ? "jpeg"
          : "lossless"
      // 3. 首次绘制后公布画面尺寸和已协商的改尺寸位。
      const canResize = Math.floor(stream.capabilities! / 2 ** 32) % 2 === 1
      const nativeTouch = Math.floor(stream.capabilities! / 2 ** 48) % 2 === 1
      const canSetOutputSize =
        Math.floor(stream.capabilities! / 2 ** 39) % 2 === 1
      const canSetPictureLatency =
        Math.floor(stream.capabilities! / 2 ** 40) % 2 === 1
      const screen = stream.screen
      if (
        !screen ||
        screen.width !== width ||
        screen.height !== height ||
        screen.canResize !== canResize
      ) {
        stream.screen = {
          width,
          height,
          canResize,
          ...(nativeTouch && { nativeTouch }),
          ...(canSetOutputSize && { canSetOutputSize }),
          ...(canSetPictureLatency && { canSetPictureLatency }),
        }
        this.emit(stream, { kind: "screen", ...stream.screen })
      }
    } finally {
      for (const image of images) image?.close()
      videoFrame?.close()
    }
  }

  // 先清除已失效的小图，再异步解码新图；清除后的解码结果不再上屏。
  private drawPreview(stream: DesktopStream, visual: DesktopVisual) {
    const canvas = this.previewCanvas
    if (!canvas) return
    const { width, height, preview } = visual
    if (
      visual.isPreviewOnly &&
      (canvas.width !== width || canvas.height !== height)
    )
      return
    if (canvas.width !== width || canvas.height !== height) {
      this.previewDecodes.clear()
      canvas.width = width
      canvas.height = height
    }
    if (!preview) return
    const context = canvas.getContext("2d")
    if (!context) return
    if (preview.reset) {
      this.previewDecodes.clear()
      context.clearRect(0, 0, width, height)
    }
    for (const rect of [...preview.clear, ...preview.rects]) {
      for (const pending of this.previewDecodes) {
        if (
          pending.x < rect.x + rect.width &&
          rect.x < pending.x + pending.width &&
          pending.y < rect.y + rect.height &&
          rect.y < pending.y + pending.height
        )
          this.previewDecodes.delete(pending)
      }
    }
    for (const { x, y, width, height } of preview.clear)
      context.clearRect(x, y, width, height)
    for (const { x, y, width, height, data } of preview.rects) {
      const pending = { x, y, width, height }
      this.previewDecodes.add(pending)
      void createImageBitmap(
        new Blob([new Uint8Array(data)], { type: "image/jpeg" })
      ).then(
        (image) => {
          if (this.previewDecodes.delete(pending) && this.stream === stream)
            context.drawImage(image, x, y, width, height)
          image.close()
        },
        () => this.previewDecodes.delete(pending)
      )
    }
  }

  // 解码一份视频；仅重置解码器，保留已提交的画面。
  private async decodeVideo(
    stream: DesktopStream,
    packet: VideoPacket
  ): Promise<VideoFrame> {
    const codec = packet.codec as BrowserCodec
    let timer: ReturnType<typeof setTimeout> | undefined
    try {
      if (!stream.codecs.includes(codec))
        throw new Error("Unnegotiated desktop video codec")
      if (packet.needsDecoderReset || !stream.decoder) {
        this.closeDecoder(stream)
        const decoder = new VideoDecoder({
          output: (frame) => {
            const pending = stream.videoOutput
            if (
              stream.decoder === decoder &&
              pending?.timestamp === frame.timestamp
            ) {
              stream.videoOutput = undefined
              pending.resolve(frame)
            } else frame.close()
          },
          error: (error) => {
            if (stream.decoder === decoder) {
              if (stream.videoOutput) stream.videoOutput.reject(error)
              else this.fail(stream, "videoError", error)
            }
          },
        })
        stream.decoder = decoder
        decoder.configure({ ...videoConfigs[codec], optimizeForLatency: true })
      }
      const data = new Uint8Array(packet.config.length + packet.data.length)
      data.set(packet.config)
      data.set(packet.data, packet.config.length)
      const timestamp = packet.timeScale
        ? Number((BigInt(packet.pts) * 1_000_000n) / BigInt(packet.timeScale))
        : ++stream.videoTimestamp
      return await new Promise<VideoFrame>((resolve, reject) => {
        stream.videoOutput = { timestamp, resolve, reject }
        timer = setTimeout(
          () => reject(new Error("Desktop video decode timed out")),
          5_000
        )
        stream.decoder!.decode(
          new EncodedVideoChunk({
            data,
            timestamp,
            type: packet.keyframe ? "key" : "delta",
          })
        )
      })
    } catch (error) {
      throw new DesktopVideoError(errorMessage(error))
    } finally {
      stream.videoOutput = undefined
      clearTimeout(timer)
    }
  }

  private emit(
    stream: DesktopStream,
    payload: DesktopWorkerPayload,
    transfer?: Transferable[]
  ) {
    if (this.stream === stream)
      this.post({ ...payload, generation: stream.generation }, transfer)
  }

  private operationError(
    stream: DesktopStream,
    error: unknown,
    operation?: "resize" | "display" | "clipboard"
  ) {
    this.emit(stream, {
      kind: "operationError",
      message: errorMessage(error),
      ...(operation && { operation }),
    })
  }

  private fail(
    stream: DesktopStream,
    kind: "error" | "videoError",
    error: unknown
  ) {
    if (this.stream !== stream) return
    this.emit(stream, { kind, message: errorMessage(error) })
    this.close()
  }

  private closeDecoder(stream: DesktopStream) {
    const decoder = stream.decoder
    stream.decoder = undefined
    stream.videoOutput?.reject(new Error("Desktop video decoder closed"))
    if (decoder && decoder.state !== "closed") decoder.close()
  }

  // 停止当前 SDK 会话，保留 Worker 和最后的画面。
  private close() {
    const stream = this.stream
    if (!stream) return
    this.stream = undefined
    this.previewDecodes.clear()
    this.previewCanvas
      ?.getContext("2d")
      ?.clearRect(0, 0, this.previewCanvas.width, this.previewCanvas.height)
    clearTimeout(stream.timer)
    this.closeDecoder(stream)
    stream.api?.close(stream.handle)
  }
}

class DesktopVideoError extends Error {}

function errorMessage(error: unknown) {
  return error instanceof Error ? error.message : String(error)
}

if (
  typeof DedicatedWorkerGlobalScope !== "undefined" &&
  globalThis instanceof DedicatedWorkerGlobalScope
) {
  const scope = globalThis as unknown as DedicatedWorkerGlobalScope
  const worker = new DesktopWorker((event, transfer) =>
    scope.postMessage(event, transfer ?? [])
  )
  scope.onmessage = (event: MessageEvent<DesktopWorkerRequest>) =>
    worker.handle(event.data)
}
