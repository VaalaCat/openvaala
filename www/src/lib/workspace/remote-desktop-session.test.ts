import assert from "node:assert/strict"
import { test, type TestContext } from "node:test"
import { atom } from "nanostores"
import {
  $desktopQuality,
  $desktopTransferSize,
} from "../appearance/preferences"
import type { DesktopAttachResult } from "../api/protocol.gen"
import type {
  GlobalServerNotification,
  ServerConnection,
} from "../api/server-connection"
import type {
  DesktopViewer,
  DesktopTransport,
  ViewerStartOptions,
} from "../../generated/desktop/desktop-viewer"
import {
  RemoteDesktopSession,
  getDesktopOutputSize,
  isDesktopOutputChange,
} from "./remote-desktop-session"

test("desktop automatic size uses physical pixels and zoom, with a 10% threshold", () => {
  const initial = getDesktopOutputSize(
    "auto",
    { width: 400, height: 300 },
    2,
    1.5
  )!
  assert.deepEqual(initial, {
    percent: 100,
    width: 1200,
    height: 900,
  })
  for (const [width, height, send] of [
    [1319, 989, false],
    [1320, 900, true],
    [1200, 810, true],
  ] as const)
    assert.equal(
      isDesktopOutputChange({ ...initial, width, height }, initial),
      send
    )
})

class FakeViewer extends EventTarget {
  readonly starts: ViewerStartOptions[] = []
  readonly calls: unknown[][] = []
  readonly state = { phase: "idle", inputEnabled: false }
  readonly inputAvailable = true
  readonly capabilities = {
    clipboard: true,
    cursor: false,
    displayManagement: true,
    resize: true,
    outputSize: true,
    pictureLatency: true,
    h264: false,
  }
  readonly signals: AbortController[] = []
  destroyed = false
  transport?: DesktopTransport
  private readonly startResult?: Promise<void>
  constructor(startResult?: Promise<void>) {
    super()
    this.startResult = startResult
  }

  async start(options: ViewerStartOptions) {
    this.starts.push(options)
    this.phase("loading")
    await this.startResult
  }
  async attach() {
    const abort = new AbortController()
    this.signals.push(abort)
    return this.starts.at(-1)!.transportFactory!({
      signal: abort.signal,
      sessionVersion: 20,
      abiVersion: 1,
      protocol: "native",
      lanes: ["control"],
    })
  }
  stop() {
    this.signals.at(-1)?.abort()
    this.transport?.close()
    this.phase("disconnected")
  }
  destroy() {
    this.destroyed = true
  }
  phase(phase: string, error?: unknown) {
    this.state.phase = phase
    if (phase !== "ready") this.state.inputEnabled = false
    this.emit("state", { ...this.state, error })
  }
  emit(type: string, detail?: unknown) {
    this.dispatchEvent(new CustomEvent(type, { detail }))
  }
  getCapabilities() {
    return this.capabilities
  }
  setStatsEnabled() {}
  setInputEnabled(enabled: boolean) {
    this.state.inputEnabled = enabled
    this.calls.push(["input", enabled])
    this.phase(this.state.phase)
  }
  sendClipboard(text: string) {
    this.calls.push(["clipboard", text])
    return true
  }
  sendKeys(keys: string[]) {
    this.calls.push(["keys", keys])
    return true
  }
  sendKey(key: string, down: boolean) {
    this.calls.push(["key", key, down])
    return true
  }
  async setOutputSize(...args: number[]) {
    this.calls.push(["size", ...args])
  }
  async setPictureLatency(ms: number) {
    this.calls.push(["latency", ms])
  }
  async listDisplays() {
    return [{ ID: "external" }, { ID: "built-in" }]
  }
  async switchDisplay(id: string) {
    this.calls.push(["switch", id])
  }
  async displayModes(id: string) {
    this.calls.push(["modes", id])
    return [{ ID: "1080p" }]
  }
}

// 创建内存连接，测试可以在 RPC 回调与 Promise 交付之间投递字节。
async function createSession(t: TestContext, startResult?: Promise<void>) {
  const oldDocument = Object.getOwnPropertyDescriptor(globalThis, "document")
  const document = Object.assign(new EventTarget(), {
    createElement: () => ({ replaceChildren() {}, setAttribute() {} }),
  })
  Object.defineProperty(globalThis, "document", {
    value: document,
    configurable: true,
  })
  const viewers: FakeViewer[] = []
  const detaches: number[] = []
  const previewStops: string[] = []
  let rejectDetach = false
  let notify: ((event: GlobalServerNotification) => void) | undefined
  let receive:
    ((id: number, bytes: Uint8Array<ArrayBuffer>) => void) | undefined
  let previewReceive: ((bytes: Uint8Array<ArrayBuffer>) => void) | undefined
  let attached: ((result: DesktopAttachResult) => void) | undefined
  let rejectAttach: ((error: unknown) => void) | undefined
  const connection = {
    entry: { url: "ws://192.168.1.2" },
    $state: atom("connected"),
    call(
      method: string,
      params: { stream_id: number; protocol_version: number },
      onReply?: (result: DesktopAttachResult) => void
    ) {
      if (method === "desktop/detach") {
        detaches.push(params.stream_id)
        return rejectDetach
          ? Promise.reject(new Error("connection lost"))
          : Promise.resolve({})
      }
      assert.equal(params.protocol_version, 20)
      return new Promise((resolve, reject) => {
        rejectAttach = reject
        attached = (result) => {
          onReply!(result)
          resolve(result)
        }
      })
    },
    listenServer(handler: NonNullable<typeof notify>) {
      notify = handler
      return () => {
        notify = undefined
      }
    },
    listenDesktopBytes(handler: NonNullable<typeof receive>) {
      receive = handler
      return () => {
        receive = undefined
      }
    },
    openDesktopPreview(
      id: string,
      handler: NonNullable<typeof previewReceive>
    ) {
      previewReceive = handler
      return () => {
        previewStops.push(id)
        previewReceive = undefined
      }
    },
  }
  const session = new RemoteDesktopSession(
    connection as unknown as ServerConnection,
    "local",
    async () => {
      const viewer = new FakeViewer(startResult)
      viewers.push(viewer)
      return { viewer: viewer as unknown as DesktopViewer, assets: {} }
    }
  )
  t.after(() => {
    session.dispose()
    if (oldDocument) Object.defineProperty(globalThis, "document", oldDocument)
    else Reflect.deleteProperty(globalThis, "document")
  })
  session.setVisible(true)
  await Promise.resolve()
  const viewer = viewers[0]
  const reply = (id: number) =>
    attached!({ desktop_id: `desktop-${id}`, stream_id: id })
  return {
    session,
    viewer,
    viewers,
    detaches,
    previewStops,
    dropConnection: () => {
      rejectDetach = true
      connection.$state.set("disconnected")
    },
    reply,
    reportHostVersionMismatch: (id: number) =>
      notify!({
        method: "desktop/host_version_mismatch",
        params: {
          stream_id: id,
          envd_version: "v0.11.5",
          serve_version: "v0.11.6",
        },
      }),
    reject: (error: unknown) => rejectAttach!(error),
    close: (
      id: number,
      error: Extract<
        GlobalServerNotification,
        { method: "desktop/closed" }
      >["params"]["error"]
    ) =>
      notify!({ method: "desktop/closed", params: { stream_id: id, error } }),
    receive: (id: number, value: number) => receive?.(id, Uint8Array.of(value)),
    preview: (value: number) => previewReceive?.(Uint8Array.of(value)),
    connect: async (id = 1) => {
      const attaching = viewer.attach()
      reply(id)
      viewer.transport = await attaching
      viewer.phase("ready")
      viewer.emit("frame", { width: 640, height: 400 })
    },
  }
}

for (const scenario of ["dismissed", "upgraded"] as const) {
  test(`desktop host version notice on reconnect: ${scenario}`, async (t) => {
    const h = await createSession(t)
    await h.connect(1)
    h.reportHostVersionMismatch(2)
    assert.equal(h.session.$hostVersionMismatch.get(), undefined)
    h.reportHostVersionMismatch(1)
    assert.equal(h.session.$hostVersionMismatch.get()?.envd_version, "v0.11.5")
    assert.equal(h.session.$phase.get(), "connected")
    if (scenario === "dismissed") {
      h.session.dismissHostVersionMismatch()
      assert.equal(h.session.$hostVersionMismatch.get(), undefined)
    }
    h.session.setVisible(false)
    h.session.setVisible(true)
    await h.connect(3)
    if (scenario === "dismissed") h.reportHostVersionMismatch(3)
    assert.equal(h.session.$hostVersionMismatch.get(), undefined)
    assert.equal(h.session.$phase.get(), "connected")
  })
}

for (const outcome of [
  "stop",
  "abort before reply",
  "server closed",
  "connection lost",
] as const) {
  test(`desktop transport: ${outcome}`, async (t) => {
    const h = await createSession(t)
    const transport = h.viewer.attach()
    if (outcome === "abort before reply") h.session.setVisible(false)
    h.reply(4)
    h.receive(4, 5)
    h.preview(7)
    h.receive(4, 9)
    h.viewer.transport = await transport
    const bytes: unknown[] = []
    if (outcome === "server closed") {
      const error = {
        code: "envd_missing",
        message: "envd",
        install_command: "install",
      } as const
      h.close(4, error)
      assert.equal(h.session.$error.get(), error)
    }
    h.viewer.transport.onData((lane, data) => bytes.push([lane, ...data]))
    if (outcome === "connection lost") h.dropConnection()
    else if (outcome !== "server closed") h.session.setVisible(false)
    assert.deepEqual(
      bytes,
      outcome === "abort before reply" || outcome === "server closed"
        ? []
        : [
            ["control", 5],
            ["preview", 7],
            ["control", 9],
          ]
    )
    assert.deepEqual(h.detaches, outcome === "server closed" ? [] : [4])
    assert.deepEqual(
      h.previewStops,
      outcome === "abort before reply" ? [] : ["desktop-4"]
    )
  })
}

test("desktop attach preserves the original error", async (t) => {
  const h = await createSession(t)
  const error = Object.assign(new Error("attach failed"), {
    code: -32602,
    data: { reason: "version_mismatch" },
  })
  const attaching = h.viewer.attach()
  h.reject(error)
  await assert.rejects(attaching, (received) => received === error)
  h.viewer.phase("error", { code: "failed", message: error.message })
  assert.equal(h.session.$error.get(), error)
  assert.equal(h.session.$phase.get(), "disconnected")
})

test("desktop reconnects after video fallback without a disconnected panel", async (t) => {
  const h = await createSession(t)
  h.viewer.capabilities.h264 = true
  await h.connect()
  h.viewer.emit("codecs", { codecs: ["h264", "av1"] })
  const phases: string[] = []
  h.session.$phase.listen((phase) => phases.push(phase))
  h.viewer.emit("videoerror")
  h.viewer.stop()
  h.viewer.capabilities.h264 = false
  assert.equal(h.session.$hasPicture.get(), true)
  await h.connect(2)
  assert.deepEqual(phases, ["attaching", "connected"])
  assert.equal(h.session.$error.get(), undefined)
  for (const reset of ["encoding", "retry"] as const) {
    h.session.setVisible(false)
    h.session.setVisible(true)
    assert.equal(h.viewer.starts.at(-1)?.codecs, "none")
    await h.connect()
    assert.equal(h.session.$videoAvailable.get(), true)
    assert.deepEqual(h.session.$codecs.get(), ["h264", "av1"])
    if (reset === "encoding") {
      h.session.setEncoding("av1")
      assert.equal(h.viewer.starts.at(-1)?.codecs, "av1")
      h.viewer.capabilities.h264 = true
      await h.connect()
      h.viewer.emit("videoerror")
      h.viewer.stop()
      h.viewer.capabilities.h264 = false
      await h.connect()
    } else {
      h.session.reconnect()
      await Promise.resolve()
      assert.equal(h.viewers.at(-1)?.starts.at(-1)?.codecs, "av1")
    }
  }
})

test("desktop reports an asynchronous start failure once", async (t) => {
  let rejectStart!: (error: Error) => void
  const start = new Promise<void>((_, reject) => {
    rejectStart = reject
  })
  const h = await createSession(t, start)
  const phases: string[] = []
  h.session.$phase.listen((phase) => phases.push(phase))
  const errors: unknown[] = []
  h.session.$error.listen((error) => errors.push(error))
  const error = { code: "worker-init-failed", message: "Worker failed" }
  h.viewer.phase("error", error)
  rejectStart(new Error(error.message))
  await new Promise<void>((resolve) => setImmediate(resolve))
  assert.deepEqual(phases, ["disconnected"])
  assert.deepEqual(errors, [error])
})

test("desktop reuses the Viewer when hidden but replaces it on retry", async (t) => {
  const h = await createSession(t)
  await h.connect()
  assert.equal(h.session.$readOnly.get(), true)
  assert.equal(h.viewer.state.inputEnabled, false)
  h.session.send({ kind: "key", key: "x", down: true })
  assert.equal(h.viewer.calls.some(([kind]) => kind === "key"), false)
  h.session.$readOnly.set(false)
  h.session.send({ kind: "key", key: "x", down: true })
  assert.deepEqual(h.viewer.calls.at(-1), ["key", "x", true])
  h.session.setVisible(false)
  h.session.setVisible(true)
  await h.connect(2)
  assert.equal(h.viewer.state.inputEnabled, true)
  assert.equal(h.viewers.length, 1)
  assert.equal(h.viewer.starts.length, 2)
  h.session.reconnect()
  await Promise.resolve()
  assert.equal(h.session.$readOnly.get(), false)
  assert.equal(h.viewer.destroyed, true)
  assert.equal(h.viewers.length, 2)
})

for (const action of ["paste", "display", "release"] as const) {
  test(`desktop Viewer input: ${action}`, async (t) => {
    const h = await createSession(t)
    await h.connect()
    h.session.$readOnly.set(false)
    h.viewer.calls.length = 0
    if (action === "paste") {
      const input = { kind: "paste", text: "你好", key: "v" } as const
      h.session.send(input)
      h.session.send(input)
      assert.deepEqual(h.viewer.calls, [
        ["clipboard", "你好"],
        ["keys", ["v"]],
        ["keys", ["v"]],
      ])
      h.viewer.emit("operationerror", {
        code: "input-rejected",
        message: "rejected",
      })
      assert.equal(h.session.$operationError.get()?.operation, "clipboard")
      h.session.send(input)
      assert.deepEqual(h.viewer.calls.slice(-2), [
        ["clipboard", "你好"],
        ["keys", ["v"]],
      ])
      assert.equal(h.session.$operationError.get(), undefined)
    } else if (action === "display") {
      const modes = new Promise<string>((resolve) => {
        h.session.$displayModes.listen((result) => {
          if (result) resolve(result.id)
        })
      })
      h.session.send({ kind: "display", id: "external" })
      assert.equal(await modes, "external")
      assert.equal(h.session.$selectedDisplayID.get(), "external")
      assert.deepEqual(h.viewer.calls, [
        ["switch", "external"],
        ["modes", "external"],
      ])
    } else {
      const originalQuality = $desktopQuality.get()
      t.after(() => $desktopQuality.set(originalQuality))
      const quality = originalQuality === "clear" ? "smooth" : "clear"
      h.session.setFocused(false)
      h.session.$readOnly.set(true)
      h.session.send({ kind: "key", key: "x", down: true })
      $desktopQuality.set(quality)
      h.session.$readOnly.set(false)
      assert.deepEqual(h.viewer.calls, [
        ["input", false],
        ["input", true],
        ["input", false],
        ["latency", quality === "smooth" ? 60 : 0],
        ["input", true],
      ])
    }
  })
}

for (const interruptedBy of ["tab hidden", "Ctrl released"] as const) {
  test(`desktop discards a pending paste when ${interruptedBy}`, async (t) => {
    const h = await createSession(t)
    await h.connect()
    h.session.$readOnly.set(false)
    h.session.setFocused(true)
    h.session.send({ kind: "key", key: "Control", down: true })
    let finishReading: ((text: string) => void) | undefined
    const pasted = h.session.pasteFromClipboard("v", () => {
      return new Promise<string>((resolve) => {
        finishReading = resolve
      })
    })
    assert.ok(finishReading)
    if (interruptedBy === "tab hidden") {
      h.session.setVisible(false)
      h.session.setVisible(true)
      await h.connect(2)
      h.session.send({ kind: "key", key: "Control", down: true })
    } else h.session.send({ kind: "key", key: "Control", down: false })
    h.viewer.calls.length = 0
    finishReading("过期的文字")
    await pasted
    assert.deepEqual(h.viewer.calls, [])
  })
}

for (const cursor of [false, true]) {
  test(`desktop exposes independent cursor support (${cursor}) before any cursor event`, async (t) => {
    const h = await createSession(t)
    h.viewer.capabilities.cursor = cursor
    await h.connect()
    assert.equal(h.session.$screen.get()?.separateCursor, cursor)
    assert.equal(h.session.$cursor.get(), undefined)
  })
}

for (const [width, height, alpha, readable] of [
  [4, 4, 255, false],
  [15, 15, 255, false],
  [12, 16, 255, true],
  [24, 24, 0, false],
] as const) {
  test(`desktop reports touchpad cursor readability: ${width}×${height} alpha=${alpha}`, async (t) => {
    const h = await createSession(t)
    await h.connect()
    Object.defineProperty(globalThis, "ImageData", {
      configurable: true,
      value: class {},
    })
    t.after(() => Reflect.deleteProperty(globalThis, "ImageData"))
    const pixels = new Uint8Array(width * height * 4).fill(127)
    for (let i = 3; i < pixels.length; i += 4) pixels[i] = 0
    pixels[pixels.length - 1] = alpha
    h.viewer.emit("cursor", {
      shapeChanged: true,
      visible: true,
      pixels,
      width,
      height,
      x: 10,
      y: 20,
    })
    assert.equal(h.session.$cursor.get()?.readableOnTouchpad, readable)
    assert.deepEqual(h.session.$pointer.get(), { x: 10, y: 20 })
  })
}

test("desktop clears the local cursor image when the remote cursor disappears", async (t) => {
  const h = await createSession(t)
  await h.connect()
  Object.defineProperty(globalThis, "ImageData", {
    configurable: true,
    value: class {},
  })
  t.after(() => Reflect.deleteProperty(globalThis, "ImageData"))
  h.viewer.emit("cursor", {
    shapeChanged: true,
    visible: true,
    pixels: Uint8Array.of(0, 0, 0, 255),
    width: 1,
    height: 1,
    x: 10,
    y: 20,
  })
  assert.ok(h.session.$cursor.get()?.image)
  h.viewer.emit("cursor", { shapeChanged: true, visible: false, x: 10, y: 20 })
  assert.equal(h.session.$cursor.get(), undefined)
  assert.equal(h.session.$pointer.get(), undefined)
})

for (const [changes, final] of [
  [[95, 90, 85], 85],
  [[40, 60, "auto"], "auto"],
] as const) {
  test(`desktop transfers only the last selected size: ${final}`, async (t) => {
    t.mock.timers.enable({ apis: ["setTimeout"] })
    const original = $desktopTransferSize.get()
    t.after(() => $desktopTransferSize.set(original))
    $desktopTransferSize.set(100)
    const h = await createSession(t)
    h.session.setOutputView({ width: 400, height: 300 }, 1, 1, false)
    await h.connect()
    const sizeRequests = () =>
      h.viewer.calls.filter(([kind]) => kind === "size")
    assert.deepEqual(sizeRequests(), [["size", 100, 0, 0]])
    for (const choice of changes) {
      $desktopTransferSize.set(choice)
      t.mock.timers.tick(100)
    }
    t.mock.timers.tick(199)
    assert.equal(sizeRequests().length, 1)
    t.mock.timers.tick(1)
    assert.deepEqual(
      sizeRequests().at(-1),
      final === "auto" ? ["size", 100, 400, 300] : ["size", final, 0, 0]
    )
    assert.equal(sizeRequests().length, 2)
  })
}
