import assert from "node:assert/strict"
import { test, type TestContext } from "node:test"
import { atom } from "nanostores"
import { $appState, type AppBootstrap } from "../api/app-bridge"
import type { DesktopAttachResult } from "../api/protocol.gen"
import type {
  GlobalServerNotification,
  ServerConnection,
} from "../api/server-connection"
import {
  $desktopQuality,
  $desktopTransferSize,
} from "../appearance/preferences"
import {
  RemoteDesktopSession,
  getDesktopOutputSize,
  isDesktopOutputChange,
} from "./remote-desktop-session"
import type {
  DesktopWorkerEvent,
  DesktopWorkerRequest,
} from "./remote-desktop.worker"

// 用内存 Worker 和连接重放 attach、字节与屏幕事件。
function createSession(t: TestContext) {
  const messages: DesktopWorkerRequest[] = []
  const calls: [string, unknown][] = []
  const sent: [number, Uint8Array][] = []
  const stoppedPreviews: string[] = []
  const workers: TestWorker[] = []
  let transferCount = 0
  let subscribe: ((event: GlobalServerNotification) => void) | undefined
  let inbound:
    ((id: number, bytes: Uint8Array<ArrayBuffer>) => void) | undefined
  let reply: ((result: DesktopAttachResult) => void) | undefined
  class TestWorker {
    onmessage?: (event: { data: DesktopWorkerEvent }) => void
    constructor() {
      workers.push(this)
    }
    postMessage(message: DesktopWorkerRequest) {
      messages.push(message)
    }
    terminate() {}
  }
  const workerDescriptor = Object.getOwnPropertyDescriptor(globalThis, "Worker")
  Object.defineProperty(globalThis, "Worker", {
    configurable: true,
    value: TestWorker,
  })
  const connection = {
    entry: { url: "ws://192.168.1.2:8790/api/v1/openvaala", token: "" },
    $state: atom("connected"),
    async call(method: string, params: unknown, onAttached?: typeof reply) {
      calls.push([method, params])
      if (onAttached) reply = onAttached
      return {}
    },
    openDesktopPreview(desktopID: string) {
      return () => {
        stoppedPreviews.push(desktopID)
      }
    },
    sendDesktop(id: number, bytes: Uint8Array) {
      sent.push([id, bytes])
    },
    listenServer(fn: NonNullable<typeof subscribe>) {
      subscribe = fn
      return () => {
        subscribe = undefined
      }
    },
    listenDesktopBytes(fn: NonNullable<typeof inbound>) {
      inbound = fn
      return () => {
        inbound = undefined
      }
    },
  }
  const session = new RemoteDesktopSession(
    connection as unknown as ServerConnection,
    "local"
  )
  const canvas = {
    transferControlToOffscreen() {
      assert.equal(++transferCount, 1)
      return {}
    },
  } as HTMLCanvasElement
  session.setCanvas(canvas)
  t.after(() => {
    session.dispose()
    if (workerDescriptor)
      Object.defineProperty(globalThis, "Worker", workerDescriptor)
    else Reflect.deleteProperty(globalThis, "Worker")
  })
  return {
    session,
    messages,
    calls,
    sent,
    stoppedPreviews,
    connection,
    canvas,
    event: (data: DesktopWorkerEvent) => workers.at(-1)?.onmessage?.({ data }),
    notify: (message: GlobalServerNotification) => subscribe?.(message),
    receive: (id: number, bytes: Uint8Array<ArrayBuffer>) =>
      inbound?.(id, bytes),
    attachReply: () => reply!,
    open: () => messages.findLast((message) => message.kind === "open")!,
  }
}

test("desktop automatic size uses physical pixels and zoom, with a 10% threshold", () => {
  const initial = getDesktopOutputSize(
    "auto",
    { width: 400, height: 300 },
    2,
    1.5
  )!
  assert.deepEqual(initial, {
    kind: "outputSize",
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

for (const supported of [false, true]) {
  test(`desktop picture preferences update on the same read-only stream: capabilities ${supported}`, (t) => {
    const originalSize = $desktopTransferSize.get(),
      originalQuality = $desktopQuality.get()
    $desktopTransferSize.set("auto")
    $desktopQuality.set("balanced")
    const h = createSession(t)
    t.after(() => {
      $desktopTransferSize.set(originalSize)
      $desktopQuality.set(originalQuality)
    })
    h.session.setVisible(true)
    const generation = h.open().generation
    h.event({ generation, kind: "ready", version: 1 })
    h.attachReply()({ desktop_id: "preview", stream_id: 1 })
    h.session.$readOnly.set(true)
    h.session.setOutputView({ width: 400, height: 300 }, 2, 1.5, false)
    h.event({
      generation,
      kind: "screen",
      width: 1920,
      height: 1080,
      canResize: false,
      canSetOutputSize: supported,
      canSetPictureLatency: supported,
    })
    const controls = () =>
      h.messages.flatMap((entry) =>
        entry.kind === "input" ? [entry.input] : []
      )
    assert.deepEqual(
      controls(),
      supported
        ? [
            { kind: "pictureLatency", milliseconds: 120 },
            { kind: "outputSize", percent: 100, width: 1200, height: 900 },
          ]
        : []
    )
    $desktopTransferSize.set("50")
    $desktopQuality.set("clear")
    assert.deepEqual(
      controls().slice(2),
      supported
        ? [
            { kind: "outputSize", percent: 50, width: 0, height: 0 },
            { kind: "pictureLatency", milliseconds: 0 },
          ]
        : []
    )
    assert.deepEqual(
      h.calls.map(([method]) => method),
      ["desktop/attach"]
    )
  })
}

test("desktop starts read-only only on this computer's own desktop", (t) => {
  const { connection } = createSession(t)
  const local = "ws://127.0.0.1:8790/api/v1/openvaala"
  const remote = "ws://192.168.1.2:8790/api/v1/openvaala"
  for (const [url, executorID, want] of [
    [local, "local", true],
    ["ws://localhost:8790/api/v1/openvaala", "local", true],
    ["ws://[::1]:8790/api/v1/openvaala", "local", true],
    [remote, "local", false],
    ["wss://127.0.0.1/web/v1/#world=link", "local", false],
    [local, "lab-ssh", false],
  ] as const) {
    connection.entry.url = url
    const session = new RemoteDesktopSession(
      connection as unknown as ServerConnection,
      executorID
    )
    assert.equal(session.$readOnly.get(), want, `${url} ${executorID}`)
    session.dispose()
  }
  // App 内嵌页面按宿主档案的 isLocal 判断，不看地址。
  const windowDescriptor = Object.getOwnPropertyDescriptor(globalThis, "window")
  Object.defineProperty(globalThis, "window", {
    configurable: true,
    value: { mygo: {} },
  })
  t.after(() => {
    $appState.set(undefined)
    if (windowDescriptor)
      Object.defineProperty(globalThis, "window", windowDescriptor)
    else Reflect.deleteProperty(globalThis, "window")
  })
  $appState.set({
    servers: [{ id: "local", isLocal: true }, { id: "lab" }],
  } as AppBootstrap)
  for (const [serverID, want] of [
    ["local", true],
    ["lab", false],
  ] as const) {
    Object.assign(connection.entry, { url: local, serverID })
    const session = new RemoteDesktopSession(
      connection as unknown as ServerConnection,
      "local"
    )
    assert.equal(session.$readOnly.get(), want, serverID)
    session.dispose()
  }
})

test("desktop encoding reopens with the chosen offer and retains the picture", (t) => {
  const h = createSession(t)
  h.session.setVisible(true)
  h.event({
    ...{ generation: h.open().generation },
    kind: "screen",
    width: 640,
    height: 400,
    canResize: false,
  })
  const originalScreen = h.session.$screen.get()
  for (const [encoding, offer] of [
    ["h265", { video: true, codec: "h265" }],
    ["off", { video: false }],
    ["auto", { video: true }],
  ] as const) {
    const previous = h.open().generation
    h.session.setEncoding(encoding)
    const { generation, ...request } = h.open()
    assert.ok(generation > previous)
    assert.deepEqual(request, { kind: "open", ...offer })
    assert.equal(h.session.$screen.get(), originalScreen)
    assert.equal(h.session.$hasPicture.get(), true)
  }
})

test("desktop forwards immediate bytes and preserves structured close details", (t) => {
  const h = createSession(t)
  h.session.setVisible(true)
  const { generation } = h.open()
  const bytes = Uint8Array.of(0xff, 1)
  h.event({ generation, kind: "ready", version: 2 })
  h.event({ generation, kind: "bytes", data: bytes })
  assert.deepEqual(h.calls, [
    ["desktop/attach", { executor_id: "local", protocol_version: 2 }],
  ])
  h.attachReply()({ desktop_id: "preview", stream_id: 1 })
  h.receive(1, bytes)
  assert.deepEqual(h.sent, [[1, bytes]])
  assert.deepEqual(h.messages.at(-1), {
    generation,
    kind: "bytes",
    data: bytes,
  })
  const error = {
    code: "envd_missing",
    message: "missing",
    install_command: "install gd",
  } as const
  h.notify({ method: "desktop/closed", params: { stream_id: 1, error } })
  h.event({
    generation,
    kind: "screen",
    width: 640,
    height: 400,
    canResize: false,
  })
  assert.deepEqual(h.session.$error.get(), error)
  assert.equal(h.session.$phase.get(), "disconnected")
  assert.equal(h.calls.length, 1)
})

test("desktop session falls back once and does not transfer the canvas twice", (t) => {
  const h = createSession(t)
  h.session.setVisible(true)
  const { generation } = h.open()
  h.event({ generation, kind: "ready", version: 1 })
  h.attachReply()({ desktop_id: "preview", stream_id: 1 })
  h.event({
    generation,
    kind: "screen",
    width: 640,
    height: 400,
    canResize: false,
  })
  h.event({ generation, kind: "videoError", message: "decode failed" })
  const fallback = h.open()
  assert.equal(fallback.video, false)
  assert.notEqual(fallback.generation, generation)
  assert.deepEqual(h.session.$screen.get(), {
    width: 640,
    height: 400,
    canResize: false,
  })
  assert.equal(h.session.$phase.get(), "attaching")
  h.event({ generation, kind: "error", message: "stale" })
  h.event({
    generation: fallback.generation,
    kind: "videoError",
    message: "retry failed",
  })
  assert.equal(h.session.$error.get()?.message, "retry failed")
  assert.equal(h.messages.filter((m) => m.kind === "open").length, 2)
  assert.equal(h.messages.filter((m) => m.kind === "init").length, 1)
  assert.deepEqual(h.calls.at(-1), ["desktop/detach", { stream_id: 1 }])
})

test("desktop detaches only its stale attach reply and suppresses read-only input", (t) => {
  const h = createSession(t)
  h.session.setVisible(true)
  h.event({ generation: h.open().generation, kind: "ready", version: 1 })
  const lateReply = h.attachReply()
  h.session.setVisible(false)
  h.session.setVisible(true)
  const { generation } = h.open()
  h.event({ generation, kind: "ready", version: 1 })
  h.attachReply()({ desktop_id: "preview", stream_id: 2 })
  lateReply({ desktop_id: "preview", stream_id: 1 })
  assert.deepEqual(h.calls.at(-1), ["desktop/detach", { stream_id: 1 }])
  h.event({ generation, kind: "screen", width: 6, height: 4, canResize: true })
  h.session.send({ kind: "key", key: "Control", down: true })
  h.session.$readOnly.set(true)
  h.session.send({ kind: "text", text: "ignored" })
  assert.deepEqual(
    h.messages.filter((m) => m.kind === "input").map((m) => m.input),
    [
      { kind: "key", key: "Control", down: true },
      { kind: "key", key: "Control", down: false },
    ]
  )
})

for (const change of [
  "none",
  "blur",
  "reconnect",
  "release Control",
  "read rejected",
] as const) {
  test(`async desktop paste after ${change}`, async (t) => {
    const h = createSession(t)
    const connect = () => {
      const { generation } = h.open()
      h.event({ generation, kind: "ready", version: 1 })
      h.attachReply()({ desktop_id: "preview", stream_id: generation })
      h.event({
        generation,
        kind: "screen",
        width: 6,
        height: 4,
        canResize: false,
      })
      h.session.setFocused(true)
      h.session.send({ kind: "key", key: "Control", down: true })
    }
    h.session.setVisible(true)
    connect()
    let resolve!: (text: string) => void
    let reject!: (error: Error) => void
    const readText = () =>
      new Promise<string>((res, rej) => {
        resolve = res
        reject = rej
      })
    const pasted = h.session.pasteFromClipboard("v", readText)
    if (change === "blur") h.session.setFocused(false)
    if (change === "reconnect") {
      h.session.reconnect()
      connect()
    }
    if (change === "release Control")
      h.session.send({ kind: "key", key: "Control", down: false })
    if (change === "read rejected") reject(new Error("clipboard unavailable"))
    else resolve("new text")
    await pasted
    const otherInputs = h.messages.flatMap((message) =>
      message.kind === "input" && message.input.kind !== "key"
        ? [message.input]
        : []
    )
    assert.deepEqual(
      otherInputs,
      change === "none"
        ? [{ kind: "paste", text: "new text", key: "v" }]
        : change === "read rejected"
          ? [{ kind: "paste", text: undefined, key: "v" }]
          : []
    )
  })
}

test("desktop hide detaches without queuing undeliverable releases", (t) => {
  const h = createSession(t)
  h.session.setVisible(true)
  const { generation } = h.open()
  h.event({ generation, kind: "ready", version: 1 })
  h.attachReply()({ desktop_id: "preview", stream_id: 1 })
  h.event({ generation, kind: "screen", width: 6, height: 4, canResize: false })
  h.session.send({ kind: "key", key: "Shift", down: true })
  assert.deepEqual(h.stoppedPreviews, [])
  h.session.setVisible(false)
  assert.deepEqual(h.stoppedPreviews, ["preview"])
  assert.deepEqual(h.messages.slice(-2), [
    {
      kind: "input",
      generation,
      input: { kind: "key", key: "Shift", down: true },
    },
    { kind: "close", generation },
  ])
  assert.deepEqual(h.calls.at(-1), ["desktop/detach", { stream_id: 1 }])
})
