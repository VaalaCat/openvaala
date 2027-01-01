import assert from "node:assert/strict"
import { test, type TestContext } from "node:test"
import { atom } from "nanostores"
import { toast } from "sonner"
import { setImmediate as deferred } from "node:timers/promises"
import {
  $desktopInputMethod,
  $desktopQuality,
  $desktopScrollDirection,
  $desktopTransferSize,
} from "../appearance/preferences"
import type { DesktopAttachResult } from "../api/protocol.gen"
import type {
  GlobalServerNotification,
  ServerConnection,
} from "../api/server-connection"
import type {
  DesktopClipboardContent,
  DesktopViewer,
  DesktopTransport,
  ViewerStartOptions,
} from "../../generated/desktop/desktop-viewer"
import { releaseDesktopKey } from "./remote-desktop-input"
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
  scrollCapabilities = 0
  readonly capabilities = {
    clipboard: true,
    cursor: false,
    displayManagement: true,
    resize: true,
    outputSize: true,
    pictureLatency: true,
    visualPause: false,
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
  private heldKeys = new Set<string>()
  private heldPhysical = new Set<number>()
  private pointer?: [number, number, number]
  setInputEnabled(enabled: boolean) {
    if (!enabled && this.state.inputEnabled) {
      for (const key of this.heldKeys) this.sendKey(key, false)
      for (const usage of this.heldPhysical) this.sendPhysicalKey(usage, false)
      if (this.pointer?.[2])
        this.sendPointer(this.pointer[0], this.pointer[1], 0)
    }
    this.state.inputEnabled = enabled
    this.calls.push(["input", enabled])
    this.phase(this.state.phase)
  }
  clipboardResult?: Promise<void>
  async setClipboardContent(content: DesktopClipboardContent) {
    this.calls.push([
      "clipboard",
      content.text,
      ...(content.png ? [content.png] : []),
    ])
    await this.clipboardResult
  }
  sendKeys(keys: string[]) {
    this.calls.push(["keys", keys])
    return true
  }
  typeText(text: string) {
    this.calls.push(["text", text])
    return true
  }
  sendKey(key: string, down: boolean) {
    if (down) this.heldKeys.add(key)
    else this.heldKeys.delete(key)
    this.calls.push(["key", key, down])
    return true
  }
  sendPhysicalKey(usage: number, down: boolean) {
    if (down) this.heldPhysical.add(usage)
    else this.heldPhysical.delete(usage)
    this.calls.push(["physical", usage, down])
    return true
  }
  sendScroll(...args: [number, number, number, number, number, boolean]) {
    this.calls.push(["scroll", ...args])
    return true
  }
  sendPointer(x: number, y: number, buttons: number, wheel?: number) {
    this.pointer = [x, y, buttons]
    this.calls.push(["pointer", x, y, buttons, wheel])
    return true
  }
  async setOutputSize(...args: number[]) {
    this.calls.push(["size", ...args])
  }
  async setPictureLatency(ms: number) {
    this.calls.push(["latency", ms])
  }
  async setVisualPaused(paused: boolean) {
    this.calls.push(["visualPause", paused])
    return paused ? 0 : 1
  }
  async listDisplays() {
    return [{ ID: "external" }, { ID: "built-in" }]
  }
  async switchDisplay(id: string) {
    this.calls.push(["switch", id])
  }
  async resizeDesktop(width: number, height: number) {
    this.calls.push(["resize", width, height])
  }
  async displayModes(id: string) {
    this.calls.push(["modes", id])
    return [{ ID: "1080p" }]
  }
}

// Sonner 在动画帧通知订阅者；在 Node 中用定时器模拟帧。
globalThis.requestAnimationFrame = (callback) =>
  Number(setTimeout(() => callback(performance.now()), 0))
globalThis.cancelAnimationFrame = (id) => clearTimeout(id)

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
    connect: async (id = 1, target = viewer) => {
      const attaching = target.attach()
      reply(id)
      target.transport = await attaching
      target.phase("ready")
      target.emit("frame", { width: 640, height: 400 })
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
  assert.equal(
    h.viewer.calls.some(([kind]) => kind === "key"),
    false
  )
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

for (const reason of [
  "resume",
  "resume timeout",
  "leave during resume",
  "transport closed",
  "deadline",
] as const) {
  test(`desktop paused view: ${reason}`, async (t) => {
    t.mock.timers.enable({ apis: ["setTimeout"] })
    const h = await createSession(t)
    h.viewer.capabilities.visualPause = true
    await h.connect()
    h.session.$readOnly.set(false)
    const picture = h.session.$screen.get()
    h.session.setVisible(false)
    assert.equal(h.viewer.state.inputEnabled, false)
    assert.equal(h.session.$screen.get(), picture)
    assert.deepEqual(h.detaches, [])
    if (
      reason === "resume" ||
      reason === "resume timeout" ||
      reason === "leave during resume"
    ) {
      h.session.setVisible(true)
      await Promise.resolve()
      h.viewer.emit("frame", { width: 640, height: 480, resumeID: 0 })
      h.session.send({ kind: "key", key: "x", down: true })
      assert.equal(h.viewer.state.inputEnabled, false)
      assert.equal(
        h.viewer.calls.some(([kind]) => kind === "key"),
        false
      )
      t.mock.timers.tick(9_999)
      assert.deepEqual(h.detaches, [])
      if (reason === "resume") {
        h.viewer.emit("visualconfirmed", { resumeID: 1 })
        assert.equal(h.viewer.state.inputEnabled, true)
        t.mock.timers.tick(1)
        assert.deepEqual(h.detaches, [])
      } else if (reason === "leave during resume") {
        h.session.setVisible(false)
        t.mock.timers.tick(1)
        assert.deepEqual(h.detaches, [])
      } else {
        t.mock.timers.tick(1)
        assert.deepEqual(h.detaches, [1])
        await h.connect(2)
        h.session.send({ kind: "key", key: "x", down: true })
        assert(h.viewer.calls.some(([kind]) => kind === "key"))
      }
    } else {
      if (reason === "transport closed") h.viewer.phase("disconnected")
      else {
        t.mock.timers.tick(119_000)
        assert.deepEqual(h.detaches, [])
        t.mock.timers.tick(2_000)
      }
      assert.deepEqual(h.detaches, [1])
      h.session.setVisible(true)
      await h.connect(2)
      assert.equal(h.viewer.starts.length, 2)
    }
  })
}

for (const [capability, unit] of [
  [0, 1],
  [1, 1],
  [2, 1],
  [3, 1],
  [0, 2],
  [1, 2],
  [2, 2],
  [3, 2],
] as const) {
  for (const direction of ["default", "reverse"] as const)
    test(`desktop scroll preserves both axes: ${capability}/${unit}/${direction}`, async (t) => {
      $desktopScrollDirection.set(direction)
      t.after(() => $desktopScrollDirection.set("default"))
      const reversed = direction === "reverse"
      const h = await createSession(t)
      await h.connect()
      h.viewer.scrollCapabilities = capability
      h.session.$readOnly.set(false)
      h.viewer.calls.length = 0
      const delta = {
        kind: "scroll",
        x: 30,
        y: 20,
        unit,
        dx: unit === 1 ? -1 : -120,
        dy: unit === 1 ? 1 : 120,
        buttons: 0,
        pixelsPerDetent: 40,
      } as const
      const count = unit === 1 ? 40 : 1
      for (let i = 0; i < count; i++) h.session.send(delta)
      h.session.send({ ...delta, dx: 0, dy: 0, end: true })
      h.session.send({ ...delta, dx: 0, dy: 0, end: true })
      const negotiated = capability & unit ? unit : capability & 2 ? 2 : 0
      if (!negotiated) {
        assert.deepEqual(h.viewer.calls, [
          ["pointer", 30, 20, 0, reversed ? 64 : 32],
          ["pointer", 30, 20, 0, reversed ? 8 : 16],
        ])
      } else {
        const d = unit === 2 ? 120 : negotiated === 1 ? 1 : 3
        assert.deepEqual(h.viewer.calls, [
          ...Array.from({ length: count }, () => [
            "scroll",
            30,
            20,
            negotiated,
            reversed ? d : -d,
            reversed ? -d : d,
            false,
          ]),
          ...(negotiated === 1 ? [["scroll", 30, 20, 1, 0, 0, true]] : []),
        ])
      }
    })
}

for (const action of [
  "paste",
  "physical paste",
  "display",
  "release",
] as const) {
  test(`desktop Viewer input: ${action}`, async (t) => {
    const h = await createSession(t)
    await h.connect()
    h.session.$readOnly.set(false)
    h.viewer.calls.length = 0
    if (action === "physical paste") {
      h.session.send({ kind: "physicalKey", usage: 224, down: true })
      h.session.send({ kind: "paste", text: "a!中", key: "v", physical: true })
      h.session.send({ kind: "physicalKey", usage: 224, down: false })
      await deferred()
      assert.deepEqual(h.viewer.calls, [
        ["physical", 224, true],
        ["clipboard", "a!中"],
        ["physical", 25, true],
        ["physical", 25, false],
        ["physical", 224, false],
      ])
    } else if (action === "paste") {
      const input = { kind: "paste", text: "你好", key: "v" } as const
      h.session.send(input)
      h.session.send(input)
      await deferred()
      assert.deepEqual(h.viewer.calls, [
        ["clipboard", "你好"],
        ["keys", ["v"]],
        ["keys", ["v"]],
      ])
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

for (const interruptedBy of ["tab hidden", "blur", "read-only"] as const) {
  test(`desktop discards a pending paste on ${interruptedBy}`, async (t) => {
    const h = await createSession(t)
    await h.connect()
    h.session.$readOnly.set(false)
    h.session.setFocused(true)
    let finishReading!: (value: { text: string }) => void
    const reading = new Promise<{ text: string }>((resolve) => {
      finishReading = resolve
    })
    h.session.send({ kind: "paste", key: "v", read: reading })
    if (interruptedBy === "tab hidden") h.session.setVisible(false)
    else if (interruptedBy === "blur") h.session.setFocused(false)
    else h.session.$readOnly.set(true)
    h.viewer.calls.length = 0
    if (interruptedBy === "blur") {
      h.session.setFocused(true)
      h.session.send({ kind: "key", key: "a", down: true })
      assert.deepEqual(h.viewer.calls, [["key", "a", true]])
    }
    finishReading({ text: "过期的文字" })
    await deferred()
    assert.deepEqual(
      h.viewer.calls,
      interruptedBy === "blur" ? [["key", "a", true]] : []
    )
  })
}

for (const scenario of [
  "image",
  "text and image",
  "rejected",
  "too large",
  "file",
  "read-only",
  "no echo",
  "empty image",
] as const) {
  test(`desktop clipboard: ${scenario}`, async (t) => {
    const h = await createSession(t)
    await h.connect()
    h.session.$readOnly.set(scenario === "read-only")
    h.viewer.calls.length = 0
    const before = new Set(toast.getToasts().map((t) => t.id))
    let finishWrite!: () => void
    let rejectWrite!: (error: Error) => void
    const result = new Promise<void>((resolve, reject) => {
      finishWrite = resolve
      rejectWrite = reject
    })
    const png = Uint8Array.of(1, 2, 3)
    const image = new Blob(
      [
        scenario === "too large"
          ? new Uint8Array(8 * 1024 * 1024 + 1)
          : scenario === "empty image"
            ? new Uint8Array()
            : png,
      ],
      { type: "image/png" }
    )
    const text = scenario === "text and image" ? "caption" : ""
    const input = {
      kind: "paste",
      key: "v",
      image,
      text,
      clipboardError: scenario === "file" ? "files" : undefined,
    } as const
    h.viewer.clipboardResult = result
    h.session.send(input)
    h.session.send({ kind: "key", key: "a", down: true })
    await deferred()
    const writes = h.viewer.calls.slice()
    const clipboard = ["clipboard", text, png]
    const paste = ["keys", ["v"]]
    const next = ["key", "a", true]
    if (scenario === "read-only") assert.deepEqual(writes, [])
    else if (
      scenario === "too large" ||
      scenario === "file" ||
      scenario === "empty image"
    )
      assert.deepEqual(writes, [next])
    else {
      assert.deepEqual(writes, [clipboard])
      if (scenario === "rejected") rejectWrite(new Error("rejected"))
      else finishWrite()
      await deferred()
      assert.deepEqual(
        h.viewer.calls,
        scenario === "rejected" ? [clipboard, next] : [clipboard, paste, next]
      )
      if (scenario === "no echo") {
        h.session.setFocused(true)
        const descriptor = Object.getOwnPropertyDescriptor(
          navigator,
          "clipboard"
        )
        let writesBack = 0
        Object.defineProperty(navigator, "clipboard", {
          configurable: true,
          value: {
            write: async () => {
              writesBack++
            },
          },
        })
        t.after(() =>
          descriptor
            ? Object.defineProperty(navigator, "clipboard", descriptor)
            : Reflect.deleteProperty(navigator, "clipboard")
        )
        h.viewer.emit("clipboard", { text, png })
        h.session.send(input)
        await deferred()
        assert.equal(writesBack, 0)
        assert.deepEqual(h.viewer.calls, [clipboard, paste, next, paste])
      }
    }
    const newNotices = toast.getToasts().filter((t) => !before.has(t.id))
    assert.equal(
      newNotices.length,
      ["rejected", "too large", "file", "empty image"].includes(scenario)
        ? 1
        : 0
    )
  })
}

for (const interruptedBy of [
  "Command up",
  "read-only",
  "blur",
  "tab hidden",
  "disconnect",
  "reject and retry",
  "remote change while unfocused",
  "remote cleared before ack",
  "repeat image",
  "reconnect during upload",
] as const) {
  test(`desktop clipboard acknowledgement: ${interruptedBy}`, async (t) => {
    const { viewer, session, connect, dropConnection, viewers } =
      await createSession(t)
    await connect()
    viewer.capabilities.visualPause = true
    session.$readOnly.set(false)
    session.setFocused(true)
    viewer.calls.length = 0
    const png = Uint8Array.of(1, 2, 3)
    const image = new Blob([png], { type: "image/png" })
    const paste = { kind: "paste", key: "v", image } as const
    let resolveAck!: () => void
    let rejectAck!: (error: Error) => void
    const ack = new Promise<void>((resolve, reject) => {
      resolveAck = resolve
      rejectAck = reject
    })
    const cancel = ["read-only", "blur", "tab hidden", "disconnect"].includes(
      interruptedBy
    )
    viewer.clipboardResult = ack
    session.send({ kind: "key", key: "Meta", down: true })
    session.send({ kind: "key", key: "c", down: true })
    if (cancel) session.send({ kind: "mouse", x: 5, y: 1, buttons: 1 })
    session.send(paste)
    await deferred()
    const held = new Map([
      ["MetaLeft", "Meta"],
      ["KeyC", "c"],
    ])
    if (interruptedBy === "Command up" || cancel)
      for (const input of releaseDesktopKey(held, "MetaLeft", true))
        session.send(input)
    if (cancel) {
      session.send({ kind: "mouse", x: 10, y: 1, buttons: 0 })
      session.send({ kind: "mouse", x: 20, y: 1, buttons: 2 })
      session.send({ kind: "display", id: "external" })
    }
    session.send({ kind: "key", key: "x", down: true })
    assert.deepEqual(viewer.calls.at(-1), ["clipboard", undefined, png])
    switch (interruptedBy) {
      case "read-only":
        session.$readOnly.set(true)
        break
      case "blur":
        session.setFocused(false)
        break
      case "tab hidden":
        session.setVisible(false)
        break
      case "disconnect":
        dropConnection()
        break
      case "reject and retry":
        session.setFocused(false)
        session.setFocused(true)
        rejectAck(new Error("denied"))
        viewer.clipboardResult = undefined
        session.send(paste)
        break
      case "remote cleared before ack":
        viewer.emit("clipboard", { png })
        viewer.emit("clipboard", { text: "" })
        break
      case "repeat image":
        session.send(paste)
        break
      case "reconnect during upload": {
        session.reconnect()
        await deferred()
        const replacement = viewers.at(-1)!
        await connect(2, replacement)
        replacement.calls.length = 0
        let confirm!: () => void
        replacement.clipboardResult = new Promise<void>((resolve) => {
          confirm = resolve
        })
        session.send(paste)
        session.send({ kind: "key", key: "n", down: true })
        await deferred()
        resolveAck()
        await deferred()
        assert.deepEqual(replacement.calls, [["clipboard", undefined, png]])
        confirm()
        await deferred()
        assert.deepEqual(replacement.calls, [
          ["clipboard", undefined, png],
          ["keys", ["v"]],
          ["key", "n", true],
        ])
        return
      }
    }
    resolveAck()
    await deferred()
    if (interruptedBy === "remote change while unfocused") {
      session.setFocused(false)
      viewer.emit("clipboard", { text: "" })
      session.setFocused(true)
      session.send(paste)
      await deferred()
    } else if (interruptedBy === "remote cleared before ack") {
      session.send(paste)
      await deferred()
    }
    const calls = viewer.calls.filter(
      ([kind]) => kind === "key" || kind === "keys" || kind === "clipboard"
    )
    if (interruptedBy === "Command up") {
      assert.deepEqual(calls.slice(3), [
        ["keys", ["v"]],
        ["key", "Meta", false],
        ["key", "c", false],
        ["key", "x", true],
      ])
    } else if (cancel) {
      assert.deepEqual(calls.slice(3), [
        ["key", "Meta", false],
        ["key", "c", false],
      ])
      assert.deepEqual(
        viewer.calls.filter(([kind]) => kind === "pointer"),
        [
          ["pointer", 5, 1, 1, undefined],
          ["pointer", 5, 1, 0, undefined],
        ]
      )
      assert.equal(
        viewer.calls.some(([kind]) => kind === "switch"),
        true
      )
    } else {
      assert.equal(
        calls.filter(([kind]) => kind === "clipboard").length,
        interruptedBy === "repeat image" ? 1 : 2
      )
      assert.equal(
        calls.filter(([kind]) => kind === "keys").length,
        interruptedBy === "reject and retry" ? 1 : 2
      )
    }
  })
}

function stubClipboard(t: TestContext, value?: Partial<Clipboard>) {
  const descriptor = Object.getOwnPropertyDescriptor(navigator, "clipboard")
  Object.defineProperty(navigator, "clipboard", { configurable: true, value })
  t.after(() =>
    descriptor
      ? Object.defineProperty(navigator, "clipboard", descriptor)
      : Reflect.deleteProperty(navigator, "clipboard")
  )
}

for (const [caseName, value, modifiers, expected, notice] of [
  ["empty button", { readText: async () => "" }, [], [], "readClipboard"],
  ["unavailable button", undefined, [], [], "readClipboard"],
  ["unavailable shortcut", undefined, undefined, [["keys", ["v"]]], undefined],
  [
    "permission denied shortcut",
    {
      read: async () => {
        throw new Error("denied")
      },
    },
    undefined,
    [["keys", ["v"]]],
    undefined,
  ],
  [
    "empty shortcut",
    { readText: async () => "" },
    undefined,
    [["keys", ["v"]]],
    undefined,
  ],
  [
    "non-image file",
    { read: async () => [{ types: ["application/pdf"] }] },
    [],
    [],
    "files",
  ],
  [
    "unreadable image",
    {
      read: async () => [
        {
          types: ["image/png"],
          getType: async () => {
            throw new Error("denied")
          },
        },
      ],
    },
    undefined,
    [],
    "readClipboard",
  ],
  [
    "mobile text",
    { readText: async () => "hello" },
    ["Control"],
    [["text", "hello"]],
    undefined,
  ],
  [
    "mobile modified character",
    { readText: async () => "x" },
    ["Control"],
    [["keys", ["Control", "x"]]],
    undefined,
  ],
] as const) {
  test(`desktop clipboard read: ${caseName}`, async (t) => {
    const h = await createSession(t)
    await h.connect()
    h.session.$readOnly.set(false)
    h.viewer.calls.length = 0
    stubClipboard(t, value as Partial<Clipboard> | undefined)
    const before = new Set(toast.getToasts().map((item) => item.id))
    h.session.pasteFromClipboard("v", modifiers !== undefined, [], modifiers)
    await deferred()
    assert.deepEqual(h.viewer.calls, expected)
    const notices = toast.getToasts().filter((item) => !before.has(item.id))
    assert.equal(notices.length, notice ? 1 : 0)
    if (notice) assert.match(String(notices[0].id), new RegExp(`-${notice}$`))
  })
}

for (const latest of ["image", "empty", "hidden", "new attachment"] as const) {
  test(`desktop clipboard copy action with ${latest}`, async (t) => {
    const h = await createSession(t)
    await h.connect()
    h.session.setFocused(true)
    const seen: number[] = []
    Object.defineProperty(globalThis, "ClipboardItem", {
      configurable: true,
      value: class {
        readonly representations: Record<string, Blob>
        constructor(items: Record<string, Blob>) {
          this.representations = items
        }
      },
    })
    t.after(() => Reflect.deleteProperty(globalThis, "ClipboardItem"))
    stubClipboard(t, {
      write: async (items) => {
        const item = items[0] as unknown as {
          representations: Record<string, Blob>
        }
        seen.push(
          new Uint8Array(
            await item.representations["image/png"].arrayBuffer()
          )[0]
        )
        if (seen.length <= (latest === "new attachment" ? 3 : 2))
          throw new Error("denied")
      },
      writeText: async () => {},
    })
    const before = new Set(toast.getToasts().map((item) => item.id))
    h.viewer.emit("clipboard", { png: Uint8Array.of(1) })
    await deferred()
    h.viewer.emit("clipboard", { png: Uint8Array.of(2) })
    await deferred()
    const notice = toast.getToasts().find((item) => !before.has(item.id))
    const action = notice && "action" in notice ? notice.action : undefined
    assert(action && typeof action === "object" && "onClick" in action)
    if (latest === "empty") h.viewer.emit("clipboard", {})
    if (latest === "hidden") {
      h.viewer.capabilities.visualPause = true
      h.session.setVisible(false)
    }
    if (latest === "new attachment") {
      h.session.reconnect()
      assert(!toast.getToasts().some((item) => item.id === notice?.id))
      await deferred()
      const viewer = h.viewers.at(-1)!
      await h.connect(2, viewer)
      h.session.setFocused(true)
      viewer.emit("clipboard", { png: Uint8Array.of(3) })
      await deferred()
      const fresh = toast.getToasts().find((item) => item.id === notice?.id)
      assert(fresh && "action" in fresh)
      const freshAction = fresh.action
      assert(
        freshAction &&
          typeof freshAction === "object" &&
          "onClick" in freshAction
      )
      freshAction.onClick({} as Parameters<typeof freshAction.onClick>[0])
    }
    action.onClick({} as Parameters<typeof action.onClick>[0])
    await deferred()
    assert.deepEqual(
      seen,
      latest === "image"
        ? [1, 2, 2]
        : latest === "new attachment"
          ? [1, 2, 3, 3]
          : [1, 2]
    )
  })
}

for (const scenario of [
  "input",
  "clipboard",
  "display",
  "resize",
  "remoteIME",
  "custom resize",
  "disconnected",
] as const) {
  test(`desktop operation toast: ${scenario}`, async (t) => {
    const previous = $desktopInputMethod.get()
    $desktopInputMethod.set("local")
    t.after(() => $desktopInputMethod.set(previous))
    const h = await createSession(t)
    await h.connect()
    h.session.$readOnly.set(false)
    const before = new Set(toast.getToasts().map((item) => item.id))
    const rejected = async () => {
      throw new Error("refused")
    }
    if (scenario === "disconnected") h.dropConnection()
    for (let i = 0; i < 3; i++) {
      switch (scenario) {
        case "disconnected":
        case "input":
          h.viewer.emit("operationerror", { code: "input-rejected" })
          break
        case "clipboard":
          h.viewer.setClipboardContent = rejected
          h.session.send({ kind: "paste", key: "v", text: "some text" })
          break
        case "display":
          h.viewer.switchDisplay = rejected
          h.session.send({ kind: "display", id: "external" })
          break
        case "resize":
          h.viewer.resizeDesktop = rejected
          h.session.send({ kind: "resize", width: 800, height: 600 })
          break
        case "custom resize":
          h.viewer.resizeDesktop = rejected
          assert.equal(
            await h.session.submitResolution({ width: 800, height: 600 }),
            false
          )
          break
        case "remoteIME":
          $desktopInputMethod.set("remote")
          $desktopInputMethod.set("local")
          break
      }
      await deferred()
    }
    const notices = toast.getToasts().filter((item) => !before.has(item.id))
    if (scenario === "custom resize" || scenario === "disconnected") {
      assert.equal(notices.length, 0)
    } else {
      assert.equal(notices.length, 1)
      assert.match(String(notices[0].id), new RegExp(`-${scenario}$`))
      assert.equal("duration" in notices[0] && notices[0].duration, 4000)
    }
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
