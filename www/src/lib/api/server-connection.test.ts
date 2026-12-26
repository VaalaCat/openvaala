import assert from "node:assert/strict"
import { test } from "node:test"
import { RpcError } from "../rpc-error"
import { formatRpcLogJsonl } from "../rpc-log"
import {
  decodeMuxFrame,
  encodeDesktopStream,
  MaxDesktopStreamPayload,
} from "./mux"
import { ProtocolVersion } from "./protocol.gen"
import {
  ServerConnection,
  type ServerConnectionDeps,
  type ServerNotification,
  type GlobalServerNotification,
  type WebSocketLike,
} from "./server-connection"
import { WorldTransport, type WorldTarget } from "./world-transport"

const serveURL = "ws://127.0.0.1:8790/api/v1/openvaala"

// 内存 WebSocket：测试用 open、receive、drop 扮演浏览器和 serve
class FakeWebSocket implements WebSocketLike {
  onopen: WebSocketLike["onopen"] = null
  onmessage: WebSocketLike["onmessage"] = null
  onclose: WebSocketLike["onclose"] = null
  bufferedAmount = 0
  readonly sent: string[] = []
  readonly binary: Uint8Array<ArrayBuffer>[] = []
  isClosed = false
  readonly url: string
  readonly worldTarget?: WorldTarget
  constructor(url: string, worldTarget?: WorldTarget) {
    this.url = url
    this.worldTarget = worldTarget
  }
  send(data: string | Uint8Array<ArrayBuffer>) {
    if (typeof data === "string") this.sent.push(data)
    else this.binary.push(data)
  }
  close() {
    this.drop()
  }
  open() {
    this.onopen?.({} as Event)
  }
  receive(message: unknown) {
    this.onmessage?.({ data: JSON.stringify(message) } as MessageEvent)
  }
  // 连接断开：只触发一次 close 事件
  drop() {
    if (this.isClosed) return
    this.isClosed = true
    this.onclose?.({} as CloseEvent)
  }
  getSentFrame(index: number) {
    return JSON.parse(this.sent[index]) as {
      id: number
      method: string
      params: Record<string, unknown>
    }
  }
}

type FakeTimer = {
  callback: () => void
  delayMs: number
  dueAt: number
  isCleared: boolean
}
type ProbeResult = number | "network-error" | "pending"

function createHarness(
  options: {
    probe?: ProbeResult
    url?: string
    token?: string
    random?: number
  } = {}
) {
  let now = 0
  const sockets: FakeWebSocket[] = []
  const timers: FakeTimer[] = []
  const probes: {
    url: string
    headers: Headers
    signal: RequestInit["signal"]
    resolve?: (response: Response) => void
  }[] = []
  const deps: ServerConnectionDeps = {
    now: () => now,
    random: () => options.random ?? 1,
    createTransport(entry) {
      const url = entry.url + "?token=" + encodeURIComponent(entry.token)
      const socket = new FakeWebSocket(url, entry.worldTarget)
      sockets.push(socket)
      return socket
    },
    async fetch(input, init) {
      const probe: (typeof probes)[number] = {
        url: String(input),
        headers: new Headers(init?.headers),
        signal: init?.signal,
      }
      probes.push(probe)
      if (options.probe === "pending")
        return new Promise<Response>((resolve) => {
          probe.resolve = resolve
        })
      if (options.probe === "network-error") throw new TypeError("offline")
      return new Response(null, { status: options.probe ?? 400 })
    },
    setTimeout(callback, delayMs) {
      const timer = {
        callback,
        delayMs,
        dueAt: now + delayMs,
        isCleared: false,
      }
      timers.push(timer)
      return timer
    },
    clearTimeout(handle) {
      ;(handle as FakeTimer).isCleared = true
    },
  }
  const connection = new ServerConnection(
    { url: options.url ?? serveURL, token: options.token ?? "secret" },
    deps
  )
  return {
    connection,
    sockets,
    timers,
    probes,
    // 触发最近一个还没取消的定时器，可以模拟浏览器推迟回调。
    fireReconnectTimer(lateByMs = 0) {
      const timer = timers.findLast((candidate) => !candidate.isCleared)
      assert.ok(timer, "no reconnect timer is pending")
      timer.isCleared = true
      now = timer.dueAt + lateByMs
      timer.callback()
    },
    advanceTime(delayMs: number) {
      const end = now + delayMs
      for (;;) {
        const timer = timers
          .filter((timer) => !timer.isCleared && timer.dueAt <= end)
          .sort((a, b) => a.dueAt - b.dueAt)[0]
        if (!timer) break
        now = timer.dueAt
        timer.isCleared = true
        timer.callback()
      }
      now = end
    },
    getPendingTimers() {
      return timers.filter((timer) => !timer.isCleared)
    },
  }
}
type Harness = ReturnType<typeof createHarness>

// 等待已排队的 Promise 回调（连接探测、请求回复）执行完
function settle() {
  return new Promise<void>((resolve) => setImmediate(resolve))
}

// 打开最近创建的 socket 并回复 initialize，返回这个已连上的 socket
async function connect(harness: Harness, serverID = "srv") {
  const socket = harness.sockets[harness.sockets.length - 1]
  socket.open()
  socket.receive({
    id: socket.getSentFrame(0).id,
    result: {
      server_info: { name: "openvaala" },
      protocol_version: ProtocolVersion,
      server_id: serverID,
    },
  })
  await settle()
  return socket
}

// 开始运行并完成第一次连接
async function start(harness: Harness) {
  const stop = harness.connection.run()
  return { stop, socket: await connect(harness) }
}

test("initialize_sends_protocol_version", async () => {
  const harness = createHarness({ token: "a b/c" })
  harness.connection.run()
  const socket = harness.sockets[0]
  assert.equal(socket.url, serveURL + "?token=a%20b%2Fc")
  assert.equal(harness.connection.$state.get(), "connecting")
  assert.throws(() => harness.connection.getServerID())

  socket.open()
  const frame = socket.getSentFrame(0)
  assert.equal(frame.id, 1)
  assert.equal(frame.method, "initialize")
  assert.equal(frame.params.protocol_version, ProtocolVersion)
  assert.equal(
    (frame.params.client_info as { name: string }).name,
    "openvaala-web"
  )
  assert.equal(harness.connection.$state.get(), "connecting")

  socket.receive({
    id: 1,
    result: { protocol_version: ProtocolVersion, server_id: "srv" },
  })
  await settle()
  assert.equal(harness.connection.$state.get(), "connected")
  assert.deepEqual(harness.connection.$status.get(), { state: "connected" })
  assert.equal(harness.connection.$serverID.get(), "srv")
  assert.equal(harness.connection.getServerID(), "srv")
})

for (const transport of ["direct", "world"] as const) {
  test(`${transport} frames are acknowledged before dispatch and malformed streams detach`, async () => {
    const harness = createHarness()
    const { connection } = harness
    const { socket, stop } = await start(harness)
    try {
      const feed = (data: Uint8Array<ArrayBuffer>) =>
        socket.onmessage?.(
          new MessageEvent("message", {
            data: transport === "direct" ? data.buffer : data,
          })
        )
      const deliverImage = (metadata: string) => {
        const meta = new TextEncoder().encode(metadata)
        feed(
          Uint8Array.of(
            1,
            5,
            0,
            1,
            0,
            0,
            0,
            1,
            0,
            meta.length,
            ...meta,
            255,
            216,
            255,
            217
          )
        )
      }
      const received: string[] = []
      let attachmentID: string | undefined
      connection.listenBrowserFrames((id, image) => {
        assert.equal(id, attachmentID)
        assert.deepEqual(socket.getSentFrame(socket.sent.length - 1), {
          method: "browser/send",
          params: {
            attachment_id: id,
            payload: { type: "ack", seq: image.seq },
          },
        })
        assert.deepEqual(image.jpeg, Uint8Array.of(255, 216, 255, 217))
        received.push(`frame ${image.seq}`)
      })
      connection.listenServer(({ method }) => received.push(method))
      const attached = connection.call(
        "browser/attach",
        { conversation_id: "c", executor_id: "local", session_name: "preview" },
        (result) => {
          attachmentID = result.attachment_id
        }
      )
      const result = { attachment_id: "a1", stream_id: 1 }
      feed(
        new TextEncoder().encode(
          JSON.stringify({ id: socket.getSentFrame(1).id, result })
        )
      )
      const logLength = connection.$rpcLog.get().length
      deliverImage('{"seq":7,"metadata":{}}')
      feed(Uint8Array.of(9, 123))
      assert.equal(connection.$rpcLog.get().length, logLength)
      socket.receive({
        method: "browser/event",
        params: { attachment_id: "a1", payload: { type: "frame_clear" } },
      })
      deliverImage('{"metadata":{}}')
      assert.deepEqual(received, ["frame 7", "browser/event", "browser/closed"])
      const detach = socket.getSentFrame(socket.sent.length - 1)
      assert.equal(detach.method, "browser/detach")
      assert.deepEqual(detach.params, { attachment_id: "a1" })
      deliverImage('{"seq":8}')
      assert.equal(socket.getSentFrame(socket.sent.length - 1).id, detach.id)
      socket.receive({ id: detach.id, result: {} })
      assert.deepEqual(await attached, result)
    } finally {
      stop()
    }
  })
}

test("desktop bytes survive relay messages and reconnect", async () => {
  const harness = createHarness()
  const { connection } = harness
  const { socket, stop } = await start(harness)
  try {
    const received: unknown[] = []
    const bytes = Uint8Array.of(0xff, 0, 1)
    const stream_id = 7
    const frame = encodeDesktopStream(stream_id, bytes)
    const error = {
      code: "envd_missing",
      message: "install envd",
      install_command: "install example",
    }
    const close = { method: "desktop/closed", params: { stream_id, error } }
    connection.listenServer((event) => received.push(event))
    connection.listenDesktopBytes((id, data) => received.push([id, data]))
    const attach = (ws: FakeWebSocket) => {
      const attached = connection.call(
        "desktop/attach",
        { executor_id: "local", protocol_version: 1 },
        (result) => received.push(result)
      )
      ws.receive({
        id: ws.getSentFrame(ws.sent.length - 1).id,
        result: { stream_id },
      })
      return attached
    }
    const attached = attach(socket)
    const incoming = socket.onmessage!
    incoming(new MessageEvent("message", { data: frame.buffer }))
    // 接入 Promise 未恢复前，首段字节和关闭通知均已登记和分发。
    socket.receive(close)
    incoming(new MessageEvent("message", { data: frame.buffer }))
    assert.deepEqual(received, [{ stream_id }, [stream_id, bytes], close])
    assert.deepEqual(await attached, { stream_id })
    connection.sendDesktop(stream_id, bytes)
    assert.equal(socket.binary.length, 0)

    socket.drop()
    await settle()
    harness.fireReconnectTimer()
    const next = await connect(harness)
    await attach(next)
    incoming(new MessageEvent("message", { data: JSON.stringify(close) }))
    incoming(new MessageEvent("message", { data: frame.buffer }))
    next.onmessage!(
      new MessageEvent("message", {
        data: Uint8Array.of(0, ...frame).subarray(1),
      })
    )
    assert.deepEqual(received.slice(3), [{ stream_id }, [stream_id, bytes]])
    const large = new Uint8Array(MaxDesktopStreamPayload + 2).fill(255)
    connection.sendDesktop(stream_id, large)
    assert.deepEqual(
      next.binary.map((data) => decodeMuxFrame(data)?.payload),
      [
        large.subarray(0, MaxDesktopStreamPayload),
        large.subarray(MaxDesktopStreamPayload),
      ]
    )
  } finally {
    stop()
  }
})

test("publishes an authenticated World route only while the RPC connection is initialized", async (t) => {
  let finishDiscovery!: (response: Response) => void
  const discovery = new Promise<Response>((resolve) => {
    finishDiscovery = resolve
  })
  t.mock.method(globalThis, "fetch", () => discovery)
  const entries = { relays: ["https://entry.test"] }
  const target = { public_key: Buffer.alloc(32).toString("base64"), entries }
  const url =
    "https://entry.test/web/v1/#world=" +
    Buffer.from(JSON.stringify(target)).toString("base64url")
  const route = {
    kind: "relay",
    entry: entries.relays[0],
    instance: "wss://instance.test",
  } as const
  const transport = new WorldTransport(target, "secret")
  const sent = t.mock.method(transport, "send", () => {})
  const connection = new ServerConnection(
    { url, token: "secret" },
    {
      createTransport: () => transport,
      fetch,
      setTimeout,
      clearTimeout: (timer) =>
        clearTimeout(timer as ReturnType<typeof setTimeout>),
    }
  )
  const stop = connection.run()
  try {
    transport.route = route
    const initialized = transport.onopen?.(new Event("open"))
    assert.deepEqual(connection.$status.get(), { state: "connecting" })
    assert.equal(sent.mock.callCount(), 1)
    transport.onmessage?.(
      new MessageEvent("message", {
        data: JSON.stringify({ id: 1, result: { server_id: "srv" } }),
      })
    )
    await initialized
    assert.deepEqual(connection.$status.get(), { state: "connected", route })
    transport.close()
    assert.equal(transport.route, undefined)
    assert.deepEqual(connection.$status.get(), {
      state: "reconnecting",
      reason: undefined,
    })
  } finally {
    stop()
    finishDiscovery(new Response(null, { status: 404 }))
  }
})

test("updateWorldTarget keeps the current socket and uses the new target on reconnect", async () => {
  const target: WorldTarget = {
    public_key: Buffer.alloc(32).toString("base64"),
    entries: { relays: ["https://old.example"] },
  }
  const nextTarget = { ...target, entries: { relays: ["https://new.example"] } }
  const link = (target: WorldTarget) =>
    "https://browser.example/web/v1/#world=" +
    Buffer.from(JSON.stringify(target)).toString("base64url")
  const harness = createHarness({ url: link(target) })
  const { socket, stop } = await start(harness)
  try {
    const notifications: GlobalServerNotification[] = []
    harness.connection.listenServer((notification) =>
      notifications.push(notification)
    )
    const pending = harness.connection.call("executor/list", {})
    assert.deepEqual(socket.worldTarget, target)

    harness.connection.updateWorldTarget(link(nextTarget), nextTarget)

    assert.equal(harness.connection.entry.url, link(nextTarget))
    assert.equal(socket.isClosed, false)
    assert.equal(harness.sockets.length, 1)
    assert.equal(harness.connection.$state.get(), "connected")
    socket.receive({
      method: "world/messageUpdated",
      params: { event: "status_changed", data: true },
    })
    assert.equal(notifications.length, 1)
    socket.receive({ id: socket.getSentFrame(1).id, result: { executors: [] } })
    assert.deepEqual(await pending, { executors: [] })

    socket.drop()
    harness.fireReconnectTimer()
    assert.equal(harness.connection.$state.get(), "reconnecting")
    const reconnected = await connect(harness)
    assert.equal(harness.sockets.length, 2)
    assert.deepEqual(reconnected.worldTarget, nextTarget)
    assert.equal(harness.connection.$state.get(), "connected")
  } finally {
    stop()
  }
})

test("response_matched_by_id", async () => {
  const harness = createHarness()
  const { socket } = await start(harness)
  const executors = harness.connection.call("executor/list", {})
  const providers = harness.connection.call("provider/list", {})
  const [executorFrame, providerFrame] = [
    socket.getSentFrame(1),
    socket.getSentFrame(2),
  ]
  assert.deepEqual(
    [executorFrame.id, executorFrame.method, providerFrame.id],
    [2, "executor/list", 3]
  )

  socket.receive({ id: providerFrame.id, result: { providers: ["p"] } })
  socket.receive({ id: executorFrame.id, result: { executors: ["e"] } })
  assert.deepEqual(await executors, { executors: ["e"] })
  assert.deepEqual(await providers, { providers: ["p"] })
})

test("rpc_error_response_rejects_with_code_and_method", async () => {
  const harness = createHarness()
  const { socket } = await start(harness)
  const result = harness.connection.call("executor/list", {})
  socket.receive({
    id: socket.getSentFrame(1).id,
    error: { code: -32001, message: "session busy" },
  })
  await assert.rejects(result, (error: unknown) => {
    assert.ok(error instanceof RpcError)
    assert.deepEqual(
      [error.code, error.method, error.message],
      [-32001, "executor/list", "session busy"]
    )
    return true
  })
})

test("pending_requests_fail_on_close", async () => {
  const cases: {
    name: string
    close(socket: FakeWebSocket, stop: () => void): void
  }[] = [
    { name: "serve_closes_socket", close: (socket) => socket.drop() },
    { name: "connection_stopped", close: (_, stop) => stop() },
  ]
  for (const { name, close } of cases) {
    const harness = createHarness()
    const { socket, stop } = await start(harness)
    const pending = harness.connection.call("executor/list", {})
    close(socket, stop)
    await assert.rejects(
      pending,
      (error: unknown) =>
        error instanceof RpcError &&
        error.code === -1 &&
        error.method === "executor/list",
      name
    )
  }
})

test("call_fails_immediately_when_not_connected", async () => {
  const harness = createHarness()
  harness.connection.run()
  const cases: { name: string; prepare(): void }[] = [
    { name: "connecting", prepare: () => {} },
    {
      name: "reconnecting",
      prepare: () => harness.sockets[0].drop(),
    },
  ]
  for (const { name, prepare } of cases) {
    prepare()
    const sentBefore = harness.sockets.reduce(
      (total, socket) => total + socket.sent.length,
      0
    )
    await assert.rejects(
      harness.connection.call("executor/list", {}),
      (error: unknown) => error instanceof RpcError && error.code === -1,
      name
    )
    assert.equal(
      harness.sockets.reduce((total, socket) => total + socket.sent.length, 0),
      sentBefore,
      name
    )
  }
})

test("notify_sends_a_json_rpc_notification_without_id", async () => {
  const harness = createHarness()
  const { socket } = await start(harness)
  harness.connection.notify("terminal/input", {
    terminal_id: "t1",
    data: "bHMK",
  })
  assert.deepEqual(JSON.parse(socket.sent[1]), {
    method: "terminal/input",
    params: { terminal_id: "t1", data: "bHMK" },
  })
  assert.equal(
    harness.connection.$rpcLog.get().at(-1)?.method,
    "terminal/input"
  )
})

test("terminal_data_frames_are_logged_without_payload", async () => {
  // 1. 终端输入和输出帧都只记方法、方向和字节数，别的帧照常记 payload。
  const cases = [
    {
      name: "input sent by notify",
      direction: "sent",
      method: "terminal/input",
      send: (harness: Harness) =>
        harness.connection.notify("terminal/input", {
          terminal_id: "t1",
          data: "c2VjcmV0Cg==",
        }),
      wantPayload: false,
    },
    {
      name: "output received",
      direction: "received",
      method: "terminal/output",
      send: (_harness: Harness, socket: FakeWebSocket) =>
        socket.receive({
          method: "terminal/output",
          params: { terminal_id: "t1", data: "c2VjcmV0Cg==" },
        }),
      wantPayload: false,
    },
    {
      name: "other notification keeps payload",
      direction: "received",
      method: "turn/started",
      send: (_harness: Harness, socket: FakeWebSocket) =>
        socket.receive({
          method: "turn/started",
          params: { conversation_id: "c" },
        }),
      wantPayload: true,
    },
  ] as const
  for (const tt of cases) {
    const harness = createHarness()
    const { socket } = await start(harness)
    tt.send(harness, socket)

    // 2. 最后一帧的方法、方向和字节数都在；终端数据帧没有 payload，导出的 JSONL 里也没有终端数据。
    const frames = harness.connection.$rpcLog.get()
    const frame = frames.at(-1)
    assert.deepEqual(
      [frame?.direction, frame?.method],
      [tt.direction, tt.method],
      tt.name
    )
    assert.ok((frame?.size ?? 0) > 0, tt.name)
    assert.equal(frame?.payload !== undefined, tt.wantPayload, tt.name)
    assert.equal(
      formatRpcLogJsonl(frames).includes("c2VjcmV0Cg=="),
      false,
      tt.name
    )
  }
})

test("notify_is_dropped_when_not_connected", () => {
  const harness = createHarness()
  harness.connection.run()
  const cases = ["connecting", "reconnecting"] as const
  for (const name of cases) {
    if (name === "reconnecting") harness.sockets[0].drop()
    harness.connection.notify("terminal/resize", {
      terminal_id: "t1",
      rows: 24,
      cols: 80,
    })
    assert.equal(
      harness.sockets.reduce((total, socket) => total + socket.sent.length, 0),
      0,
      name
    )
  }
})

test("reconnect_backoff_delays", async (t) => {
  for (const { random, factor } of [
    { random: 0, factor: 0.5 },
    { random: 0.5, factor: 0.75 },
    { random: 1, factor: 1 },
  ])
    await t.test(`factor ${factor}`, async () => {
      const harness = createHarness({ random })
      const stop = harness.connection.run()
      const delays: number[] = []
      for (let attempt = 0; attempt < 6; attempt++) {
        harness.sockets.at(-1)!.drop()
        await settle()
        assert.equal(harness.connection.$state.get(), "reconnecting")
        delays.push(harness.getPendingTimers()[0].delayMs)
        harness.fireReconnectTimer()
      }
      assert.deepEqual(
        delays,
        [1000, 2000, 4000, 8000, 10000, 10000].map((base) => base * factor)
      )
      stop()
    })
})

test("heartbeats disconnect after two counted timeouts without traffic", async (t) => {
  for (const scenario of ["silence", "buffered", "late", "message"] as const)
    await t.test(scenario, async (t) => {
      const harness = createHarness()
      const { stop, socket } = await start(harness)
      t.after(stop)
      const tick = (delay: number, lateByMs = 0) => {
        assert.deepEqual(
          harness.getPendingTimers().map((timer) => timer.delayMs),
          [delay]
        )
        harness.fireReconnectTimer(lateByMs)
      }
      tick(15_000)
      assert.deepEqual(socket.getSentFrame(1), {
        id: 2,
        method: "server/ping",
        params: {},
      })
      tick(10_000)
      assert.equal(socket.isClosed, false)
      assert.equal(socket.getSentFrame(2).method, "server/ping")
      if (scenario === "buffered" || scenario === "late") {
        if (scenario === "buffered") socket.bufferedAmount = 1
        tick(10_000, scenario === "late" ? 2000 : 0)
        assert.equal(socket.isClosed, false)
        socket.bufferedAmount = 0
        tick(scenario === "late" ? 3_000 : 5_000)
      } else if (scenario === "message") {
        socket.receive({
          method: "conversation/runningChanged",
          params: { conversation_ids: [] },
        })
        tick(15_000)
        tick(10_000)
        assert.equal(socket.isClosed, false)
      }
      const pending = harness.connection.call("executor/list", {})
      tick(10_000)
      assert.equal(socket.isClosed, true)
      assert.equal(harness.connection.$state.get(), "reconnecting")
      await assert.rejects(pending, { code: -1 })
      await settle()
      harness.fireReconnectTimer()
      await connect(harness)
      assert.equal(harness.connection.$state.get(), "connected")
    })
})

test("heartbeat follows upstream idle time even when the server keeps sending", async (t) => {
  for (const upstream of ["none", "request", "notification"] as const)
    await t.test(upstream, async (t) => {
      const harness = createHarness()
      const { stop, socket } = await start(harness)
      t.after(stop)
      const receive = () =>
        socket.receive({
          method: "conversation/runningChanged",
          params: { conversation_ids: [] },
        })
      const countPings = () =>
        socket.sent.filter(
          (frame) => JSON.parse(frame).method === "server/ping"
        ).length

      harness.advanceTime(5_000)
      receive()
      if (upstream === "request") {
        const response = harness.connection.call("executor/list", {})
        socket.receive({
          id: socket.getSentFrame(1).id,
          result: { executors: [] },
        })
        await response
      } else if (upstream === "notification") {
        harness.connection.notify("terminal/input", {
          terminal_id: "t1",
          data: "bHMK",
        })
      }
      harness.advanceTime(5_000)
      receive()
      harness.advanceTime(4_999)
      receive()
      assert.equal(countPings(), 0)
      harness.advanceTime(1)
      if (upstream !== "none") {
        assert.equal(countPings(), 0)
        receive()
        harness.advanceTime(5_000)
      }
      assert.equal(countPings(), 1)
      for (let cycle = 0; cycle < 3; cycle++) {
        for (let push = 0; push < 3; push++) {
          harness.advanceTime(5_000)
          receive()
        }
        assert.equal(countPings(), cycle + 2)
        assert.equal(harness.connection.$state.get(), "connected")
      }
    })
})

test("the browser wakes a connected socket or skips reconnect backoff", async (t) => {
  for (const scenario of [
    "online",
    "visible",
    "visible while connected",
    "repeated visibility changes while a ping is pending",
  ] as const)
    await t.test(scenario, async () => {
      const browser = new EventTarget()
      const page = Object.assign(new EventTarget(), {
        visibilityState: "hidden",
      })
      Object.defineProperty(globalThis, "window", {
        value: browser,
        configurable: true,
      })
      Object.defineProperty(globalThis, "document", {
        value: page,
        configurable: true,
      })
      const harness = createHarness()
      const { stop, socket } = await start(harness)
      try {
        if (scenario === "online" || scenario === "visible") {
          socket.drop()
          await settle()
          assert.equal(harness.connection.$state.get(), "reconnecting")
        }
        page.dispatchEvent(new Event("visibilitychange"))
        assert.equal(socket.sent.length, 1)
        assert.equal(harness.sockets.length, 1)
        if (scenario === "online") browser.dispatchEvent(new Event("online"))
        else {
          page.visibilityState = "visible"
          page.dispatchEvent(new Event("visibilitychange"))
        }
        if (
          scenario.startsWith("visible while") ||
          scenario.startsWith("repeated")
        ) {
          assert.equal(socket.getSentFrame(1).method, "server/ping")
          if (scenario.startsWith("repeated")) {
            for (let round = 0; round < 2; round++) {
              for (let event = 0; event < 4; event++) {
                harness.advanceTime(2_000)
                for (const visibility of ["hidden", "visible"]) {
                  page.visibilityState = visibility
                  page.dispatchEvent(new Event("visibilitychange"))
                }
                assert.equal(socket.sent.length, 2 + round)
              }
              assert.equal(socket.isClosed, false)
              harness.advanceTime(2_000)
            }
            assert.equal(socket.isClosed, true)
          }
        } else {
          assert.equal(harness.sockets.length, 2)
          await connect(harness)
          assert.equal(harness.connection.$state.get(), "connected")
        }
      } finally {
        stop()
        Reflect.deleteProperty(globalThis, "window")
        Reflect.deleteProperty(globalThis, "document")
      }
    })
})

test("reconnect_resets_backoff_and_notifies_connected", async () => {
  const harness = createHarness()
  let connectedCount = 0
  harness.connection.onConnected(() => connectedCount++)
  harness.connection.run()
  const reconnectDelays: number[] = []
  for (let attempt = 0; attempt < 3; attempt++) {
    harness.sockets[harness.sockets.length - 1].drop()
    await settle()
    reconnectDelays.push(harness.getPendingTimers()[0].delayMs)
    harness.fireReconnectTimer()
  }
  assert.deepEqual(reconnectDelays, [1000, 2000, 4000])

  const socket = await connect(harness)
  assert.equal(harness.connection.$state.get(), "connected")
  assert.equal(connectedCount, 1)

  socket.drop()
  await settle()
  assert.equal(harness.connection.$state.get(), "reconnecting")
  assert.equal(harness.timers[harness.timers.length - 1].delayMs, 1000)
  harness.fireReconnectTimer()
  await connect(harness)
  assert.equal(connectedCount, 2)
  assert.equal(harness.connection.$serverID.get(), "srv")
})

test("unauthorized_stops_reconnecting", async () => {
  const cases: {
    name: string
    probe: ProbeResult
    url: string
    wantState: string
    wantProbeURL: string
    wantTimers: number
  }[] = [
    {
      name: "401_marks_token_invalid",
      probe: 401,
      url: serveURL,
      wantState: "unauthorized",
      wantProbeURL: "http://127.0.0.1:8790/api/v1/openvaala",
      wantTimers: 0,
    },
    {
      name: "wss_probes_https",
      probe: 401,
      url: "wss://example.com/api/v1/openvaala",
      wantState: "unauthorized",
      wantProbeURL: "https://example.com/api/v1/openvaala",
      wantTimers: 0,
    },
    {
      name: "other_status_keeps_reconnecting",
      probe: 502,
      url: serveURL,
      wantState: "reconnecting",
      wantProbeURL: "http://127.0.0.1:8790/api/v1/openvaala",
      wantTimers: 1,
    },
    {
      name: "network_error_keeps_reconnecting",
      probe: "network-error",
      url: serveURL,
      wantState: "reconnecting",
      wantProbeURL: "http://127.0.0.1:8790/api/v1/openvaala",
      wantTimers: 1,
    },
  ]
  for (const {
    name,
    probe,
    url,
    wantState,
    wantProbeURL,
    wantTimers,
  } of cases) {
    const harness = createHarness({ probe, url, token: "bad token" })
    harness.connection.run()
    harness.sockets[0].drop()
    await settle()
    assert.equal(harness.connection.$state.get(), wantState, name)
    assert.equal(harness.probes.length, 1, name)
    assert.equal(harness.probes[0].url, wantProbeURL, name)
    assert.equal(
      harness.probes[0].headers.get("Authorization"),
      "Bearer bad token",
      name
    )
    assert.equal(harness.getPendingTimers().length, wantTimers, name)
    if (wantTimers > 0) harness.fireReconnectTimer()
    await settle()
    assert.equal(harness.sockets.length, 1 + wantTimers, name)
  }
})

test("incompatible_on_initialize_error", async () => {
  const harness = createHarness()
  harness.connection.run()
  const socket = harness.sockets[0]
  socket.open()
  socket.receive({
    id: 1,
    error: { code: -32600, message: "protocol version mismatch" },
  })
  await settle()
  assert.equal(harness.connection.$state.get(), "incompatible")
  assert.equal(socket.isClosed, true)
  assert.equal(harness.getPendingTimers().length, 0)
  assert.equal(harness.probes.length, 0)
  assert.equal(harness.sockets.length, 1)
})

test("stop_cancels_reconnect", async () => {
  const harness = createHarness()
  const stop = harness.connection.run()
  harness.sockets[0].drop()
  await settle()
  assert.equal(harness.getPendingTimers().length, 1)
  stop()
  assert.equal(harness.getPendingTimers().length, 0)
  assert.equal(harness.sockets.length, 1)
})

test("notifications_routed_to_conversation_listeners", async () => {
  const harness = createHarness()
  const { socket } = await start(harness)
  const received: Record<string, ServerNotification[]> = { c1: [], c2: [] }
  const stopC1 = harness.connection.listen("c1", (notification) =>
    received.c1.push(notification)
  )
  harness.connection.listen("c2", (notification) =>
    received.c2.push(notification)
  )
  const notify = (conversationID: string, turnID: string) =>
    socket.receive({
      method: "turn/started",
      params: {
        conversation_id: conversationID,
        session_id: "s",
        subscription: "session",
        turn_id: turnID,
      },
    })
  notify("c1", "t1")
  notify("c2", "t2")
  notify("c3", "t3")
  stopC1()
  notify("c1", "t4")
  assert.deepEqual(
    Object.entries(received).map(([id, list]) => [
      id,
      list.map((item) => (item.params as { turn_id: string }).turn_id),
    ]),
    [
      ["c1", ["t1"]],
      ["c2", ["t2"]],
    ]
  )
  assert.equal(received.c1[0].method, "turn/started")
})

test("含凭据的响应只在 RPC 日志保留元数据", async (t) => {
  for (const { method, wantPayload } of [
    { method: "world/admin/createToken", wantPayload: false },
    { method: "server/resetToken", wantPayload: false },
    { method: "world/getStatus", wantPayload: false },
    { method: "config/setWorld", wantPayload: false },
    { method: "world/admin/listTokens", wantPayload: true },
  ] as const) {
    await t.test(method, async () => {
      const harness = createHarness()
      const { socket } = await start(harness)
      const result =
        method === "world/admin/createToken"
          ? harness.connection.call(method, {
              owner: "team",
              tags: [],
              reusable: false,
              expires_at: 2000,
            })
          : method === "config/setWorld"
            ? harness.connection.call(method, {
                settings: {
                  remote_access: { enabled: true },
                  relays: ["https://new.example"],
                  relay_mode: "off",
                  web_url: "",
                  node: {
                    enabled: false,
                    name: "",
                    domain: "",
                    server_url: "",
                    direct_urls: [],
                    default_target: "",
                    advertise_targets: [],
                  },
                  server: {
                    enabled: false,
                    domain: "",
                    is_database_created: false,
                  },
                },
              })
            : harness.connection.call(method, {})
      const id = socket.getSentFrame(socket.sent.length - 1).id
      const payload = {
        id,
        result:
          method === "config/setWorld"
            ? {
                restarting: true,
                remote_access_url:
                  "https://relay.example/web/v1/#world=target&token=plaintext-invite",
              }
            : wantPayload
              ? []
              : { token: "plaintext-invite" },
      }
      socket.receive(payload)
      assert.deepEqual(await result, payload.result)
      const frames = harness.connection.$rpcLog.get()
      const [sent, received] = frames.slice(-2)
      assert.equal(sent.method, method)
      assert.ok(sent.payload)
      assert.equal(received.method, method)
      assert.equal(received.id, id)
      assert.equal(received.direction, "received")
      assert.ok(received.time >= sent.time)
      assert.equal(received.size, Buffer.byteLength(JSON.stringify(payload)))
      assert.deepEqual(received.payload, wantPayload ? payload : undefined)
      assert.equal(
        formatRpcLogJsonl(frames).includes("plaintext-invite"),
        false
      )
    })
  }
})

test("RPC log omits VNC passwords without changing the wire payload", async (t) => {
  const password = "desktop-private"
  const desktop = { vnc_address: "127.0.0.1:5900", vnc_password: password }
  const executor = { id: "desktop", kind: "ssh", desktop } as const
  for (const { method, params, result } of [
    { method: "executor/set", params: { executor }, result: {} },
    { method: "executor/setLocalDesktop", params: { desktop }, result: {} },
    {
      method: "executor/config/list",
      params: {},
      result: { executors: [executor], local_desktop: desktop },
    },
  ] as const) {
    await t.test(method, async () => {
      const harness = createHarness()
      const { socket } = await start(harness)
      const settings = harness.connection.call(method, params)
      const request = socket.getSentFrame(socket.sent.length - 1)
      assert.deepEqual(request.params, params)
      socket.receive({ id: request.id, result })
      assert.deepEqual(await settings, result)
      const frames = harness.connection.$rpcLog.get()
      const sensitiveFrame = frames.at(
        method === "executor/config/list" ? -1 : -2
      )
      assert.equal(sensitiveFrame?.method, method)
      assert.equal(sensitiveFrame.payload, undefined)
      assert.equal(JSON.stringify(frames).includes(password), false)
      assert.equal(formatRpcLogJsonl(frames).includes(password), false)
    })
  }
})

test("rpc_log_keeps_latest_2000", async () => {
  const harness = createHarness()
  const { socket } = await start(harness)
  harness.connection.clearRpcLog()
  // 1002 次请求各记发出和收到两帧，再加一条通知，共 2005 帧
  for (let call = 0; call < 1002; call++) {
    const result = harness.connection.call("executor/list", {})
    socket.receive({
      id: socket.getSentFrame(socket.sent.length - 1).id,
      result: { executors: [] },
    })
    await result
  }
  socket.receive({ method: "turn/started", params: { conversation_id: "c" } })

  const log = harness.connection.$rpcLog.get()
  assert.equal(log.length, 2000)
  assert.deepEqual(
    [log[0].direction, log[0].id, log[0].method],
    ["received", 4, "executor/list"]
  )
  const last = log[log.length - 1]
  assert.deepEqual(
    [last.direction, last.method, last.id],
    ["received", "turn/started", undefined]
  )
  assert.ok(last.size > 0 && typeof last.time === "number")
  assert.deepEqual(last.payload, {
    method: "turn/started",
    params: { conversation_id: "c" },
  })
  const sent = log.find((frame) => frame.direction === "sent")
  assert.deepEqual([sent?.method, sent?.id], ["executor/list", 5])

  harness.connection.setRpcLogPaused(true)
  const paused = harness.connection.call("executor/list", {})
  socket.receive({
    id: socket.getSentFrame(socket.sent.length - 1).id,
    result: { executors: [] },
  })
  await paused
  assert.equal(harness.connection.$rpcLog.get().length, 2000)
  assert.equal(harness.connection.$rpcLog.get(), log)

  harness.connection.clearRpcLog()
  assert.equal(harness.connection.$rpcLog.get().length, 0)
})

test("manual_reconnect_joins_or_starts_one_attempt", async (t) => {
  const cases = [
    {
      name: "connected_is_unchanged",
      phase: "connected",
      wantSockets: 1,
      wantPending: false,
    },
    {
      name: "joins_automatic_attempt",
      phase: "attempt",
      wantSockets: 1,
      wantPending: true,
    },
    {
      name: "skips_backoff",
      phase: "backoff",
      wantSockets: 2,
      wantPending: true,
    },
    {
      name: "replaces_auth_probe",
      phase: "probe",
      wantSockets: 2,
      wantPending: true,
    },
  ] as const
  for (const scenario of cases)
    await t.test(scenario.name, async () => {
      const harness = createHarness({
        probe: scenario.phase === "probe" ? "pending" : 400,
      })
      const stop = harness.connection.run()
      if (scenario.phase === "connected") await connect(harness)
      if (scenario.phase === "backoff" || scenario.phase === "probe") {
        harness.sockets[0].drop()
        await settle()
      }
      const oldTimers = harness.getPendingTimers()
      harness.connection.reconnect()
      harness.connection.reconnect()
      assert.equal(harness.sockets.length, scenario.wantSockets)
      assert.equal(
        harness.connection.$isManualReconnectPending.get(),
        scenario.wantPending
      )
      if (scenario.phase === "backoff" || scenario.phase === "probe") {
        assert.ok(oldTimers.every((timer) => timer.isCleared))
        for (const timer of oldTimers) timer.callback()
        await settle()
        assert.equal(harness.sockets.length, scenario.wantSockets)
      }
      if (scenario.phase === "probe")
        assert.equal(harness.probes[0].signal?.aborted, true)
      stop()
      await settle()
      assert.equal(harness.getPendingTimers().length, 0)
    })
})

test("manual_attempt_finishes_on_success_failure_timeout_or_stop", async (t) => {
  const cases = [
    "connected",
    "closed",
    "socket_timeout",
    "initialize_timeout",
    "incompatible",
    "stopped",
  ] as const
  for (const outcome of cases)
    await t.test(outcome, async () => {
      const harness = createHarness()
      const stop = harness.connection.run()
      harness.connection.reconnect()
      assert.equal(harness.connection.$isManualReconnectPending.get(), true)
      const socket = harness.sockets[0]
      switch (outcome) {
        case "connected":
          await connect(harness)
          break
        case "closed":
          socket.drop()
          break
        case "initialize_timeout":
          socket.open()
          harness.fireReconnectTimer()
          break
        case "socket_timeout":
          harness.fireReconnectTimer()
          break
        case "incompatible":
          socket.open()
          socket.receive({
            id: 1,
            error: { code: -32600, message: "protocol version mismatch" },
          })
          break
        case "stopped":
          stop()
          break
      }
      await settle()
      assert.equal(harness.connection.$isManualReconnectPending.get(), false)
      if (outcome === "closed" || outcome.endsWith("timeout")) {
        assert.equal(socket.isClosed, true)
        assert.equal(harness.connection.$state.get(), "reconnecting")
        assert.deepEqual(
          harness.getPendingTimers().map((timer) => timer.delayMs),
          [1000]
        )
      } else
        assert.equal(
          harness.getPendingTimers().length,
          outcome === "connected" ? 1 : 0
        )
      stop()
    })
})

test("auth_probe_is_bounded_and_cannot_replace_new_connection", async (t) => {
  const cases = ["timeout", "new_connection", "stop"] as const
  for (const outcome of cases)
    await t.test(outcome, async () => {
      const harness = createHarness({ probe: "pending" })
      const stop = harness.connection.run()
      harness.sockets[0].drop()
      assert.deepEqual(
        harness.getPendingTimers().map((timer) => timer.delayMs),
        [10_000]
      )
      const probe = harness.probes[0]
      if (outcome === "timeout") harness.fireReconnectTimer()
      if (outcome === "new_connection") {
        harness.connection.reconnect()
        await connect(harness)
      }
      if (outcome === "stop") stop()
      await settle()
      assert.equal(probe.signal?.aborted, true)
      probe.resolve!(new Response(null, { status: 401 }))
      await settle()
      if (outcome === "timeout") {
        assert.equal(harness.connection.$state.get(), "reconnecting")
        assert.deepEqual(
          harness.getPendingTimers().map((timer) => timer.delayMs),
          [1000]
        )
      } else {
        assert.notEqual(harness.connection.$state.get(), "unauthorized")
        assert.equal(
          harness.getPendingTimers().length,
          outcome === "new_connection" ? 1 : 0
        )
        if (outcome === "new_connection")
          assert.equal(harness.connection.$state.get(), "connected")
      }
      stop()
    })
})

test("write_request_is_not_replayed_after_manual_reconnect", async () => {
  const harness = createHarness()
  const { stop, socket } = await start(harness)
  const pending = harness.connection.call("conversation/submitInput", {
    conversation_id: "c1",
    content: [],
  })
  socket.drop()
  await assert.rejects(
    pending,
    (error: unknown) => error instanceof RpcError && error.code === -1
  )
  harness.connection.reconnect()
  const reconnected = await connect(harness)
  assert.deepEqual(
    reconnected.sent.map((frame) => JSON.parse(frame).method),
    ["initialize"]
  )
  assert.equal(harness.connection.$serverID.get(), "srv")
  stop()
})

test("global_notifications_do_not_enter_conversation_listener", async () => {
  const harness = createHarness()
  const { stop, socket } = await start(harness)
  const globalNotifications: GlobalServerNotification[] = []
  const conversationNotifications: ServerNotification[] = []
  const stopListening = harness.connection.listenServer((notification) =>
    globalNotifications.push(notification)
  )
  harness.connection.listen("c1", (notification) =>
    conversationNotifications.push(notification)
  )
  const changed = {
    method: "conversation/runningChanged",
    params: { conversation_ids: ["c1"] },
  }
  const closed = {
    method: "conversation/runningClosed",
    params: { reason: "slow subscription" },
  }
  socket.receive(changed)
  socket.receive({ method: "turn/started", params: { conversation_id: "c1" } })
  socket.receive(closed)
  stopListening()
  socket.receive(changed)
  assert.deepEqual(globalNotifications, [changed, closed])
  assert.equal(conversationNotifications.length, 1)
  assert.equal(conversationNotifications[0].method, "turn/started")
  stop()
})

test("expired_attempt_callbacks_cannot_close_or_change_the_new_connection", async (t) => {
  for (const scenario of ["completed_attempt", "replaced_attempt"] as const)
    await t.test(scenario, async () => {
      const harness = createHarness()
      const stop = harness.connection.run()
      const socket = harness.sockets[0]
      const attemptTimer = harness.getPendingTimers()[0]
      const oldOpen = socket.onopen
      const oldClose = socket.onclose
      const oldMessage = socket.onmessage
      if (scenario === "replaced_attempt") {
        socket.drop()
        harness.connection.reconnect()
      }
      const connected = await connect(harness)
      attemptTimer.callback()
      if (scenario === "replaced_attempt") {
        oldOpen?.({} as Event)
        oldClose?.({} as CloseEvent)
        oldMessage?.({
          data: JSON.stringify({
            method: "conversation/runningClosed",
            params: { reason: "old" },
          }),
        } as MessageEvent)
      }
      await settle()
      assert.equal(harness.connection.$state.get(), "connected")
      assert.equal(connected.isClosed, false)
      assert.equal(harness.connection.$isManualReconnectPending.get(), false)
      assert.deepEqual(
        harness.getPendingTimers().map((timer) => timer.delayMs),
        [15_000]
      )
      assert.equal(
        harness.sockets.length,
        scenario === "completed_attempt" ? 1 : 2
      )
      stop()
    })
})

test("RPC log skips browser frames and input but records requests and close notifications", async () => {
  const harness = createHarness()
  const { socket, stop } = await start(harness)
  const { connection } = harness
  connection.clearRpcLog()
  const log = connection.$rpcLog.get()
  const attachment_id = "a"
  socket.receive({
    method: "browser/event",
    params: { attachment_id, payload: { type: "frame", seq: 1, data: "jpeg" } },
  })
  connection.notify("browser/send", {
    attachment_id,
    payload: { type: "ack", seq: 1 },
  })
  assert.equal(connection.$rpcLog.get(), log)
  const target = {
    conversation_id: "c",
    executor_id: "local",
    session_name: "preview",
  }
  for (const [method, params] of [
    ["browser/list", target],
    ["browser/attach", target],
    ["browser/control", { ...target, action: "reload" }],
    ["browser/detach", { attachment_id }],
  ] as const) {
    const result = connection.call(method, params)
    socket.receive({
      id: socket.getSentFrame(socket.sent.length - 1).id,
      result: {},
    })
    await result
    assert.deepEqual(
      connection.$rpcLog
        .get()
        .slice(-2)
        .map((frame) => frame.method),
      [method, method]
    )
  }
  socket.receive({
    method: "browser/closed",
    params: { attachment_id, reason: "browser session ended" },
  })
  assert.equal(connection.$rpcLog.get().at(-1)?.method, "browser/closed")
  stop()
})
