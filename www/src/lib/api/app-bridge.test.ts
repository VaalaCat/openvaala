import assert from "node:assert/strict"
import { test } from "node:test"
import type { AppBootstrap } from "./app-bridge"
import { ProtocolVersion } from "./protocol.gen"

const local = {
  id: "local",
  url: "ws://127.0.0.1/api/v1/openvaala",
  proxyBase: "http://127.0.0.1:3010/_app/secret/local",
  isLocal: true,
}
const remote = {
  id: "remote",
  name: "Office",
  url: "wss://office.example/api/v1/openvaala",
  proxyBase: "http://127.0.0.1:3010/_app/secret/remote",
  hidden: true,
}
const bootstrap: AppBootstrap = {
  platform: "mobile",
  uiMode: "webview",
  language: "en",
  theme: "dark",
  linkOpenBehavior: "system",
  activeServerId: "local",
  servers: [local, remote],
}

test("standalone pages keep original HTTP addresses and have no host IPC", async () => {
  const bridge = await import("./app-bridge.ts?standalone" as string)
  assert.equal(bridge.isOpenVaalaAppHost(), false)
  assert.equal(bridge.$appBootstrapStatus.get(), "standalone")
  assert.equal(await bridge.getAppBootstrap(), undefined)
  const url = new URL("https://office.example/world/v1/relay/instances")
  assert.equal(bridge.getAppRequestURL(url), url)
  await bridge.setAppPreference({ uiMode: "native" })
})

test("composer keyboard opens only for Android composer focus and keeps streaming through dismissal", async (t) => {
  const bridge = await import("./app-bridge.ts?composer-keyboard" as string)
  const values: Array<number | undefined> = []
  const streams: TestStream[] = []
  class TestStream {
    onmessage?: (event: MessageEvent<string>) => void
    onerror?: () => void
    closed = false
    readonly url: URL
    constructor(url: URL) {
      this.url = url
      streams.push(this)
    }
    close() {
      this.closed = true
    }
    deliver(height: number) {
      this.onmessage?.(new MessageEvent("message", { data: String(height) }))
    }
  }
  const originalEventSource = Object.getOwnPropertyDescriptor(
    globalThis,
    "EventSource"
  )
  Object.defineProperty(globalThis, "EventSource", {
    configurable: true,
    value: TestStream,
  })
  let android = false
  Object.defineProperty(globalThis, "document", {
    configurable: true,
    value: { querySelector: () => android },
  })
  Object.defineProperty(globalThis, "location", {
    configurable: true,
    value: new URL(local.proxyBase),
  })
  t.after(() => {
    if (originalEventSource)
      Object.defineProperty(globalThis, "EventSource", originalEventSource)
    else Reflect.deleteProperty(globalThis, "EventSource")
    Reflect.deleteProperty(globalThis, "document")
    Reflect.deleteProperty(globalThis, "location")
  })
  bridge.$appState.set(bootstrap)
  const receive = (height: number | undefined) => values.push(height)
  assert.equal(bridge.connectAppComposerKeyboard(receive), undefined)
  android = true
  const keyboard = bridge.connectAppComposerKeyboard(receive)!
  assert.equal(streams.length, 0)
  for (const finish of ["blur", "other", "error"] as const) {
    keyboard.setFocus("composer")
    const stream = streams.at(-1)!
    assert.equal(stream.url.href, "http://127.0.0.1:3010/_app/secret//keyboard")
    stream.deliver(170)
    if (finish === "blur") {
      keyboard.setFocus("blur")
      stream.deliver(24)
      assert.equal(stream.closed, false)
      stream.deliver(0)
    } else if (finish === "other") keyboard.setFocus("other")
    else {
      stream.onerror?.()
      keyboard.setFocus("composer")
      assert.equal(streams.at(-1), stream)
    }
    assert.equal(stream.closed, true)
    assert.equal(values.at(-1), undefined)
  }
  keyboard.close()
  assert.deepEqual(values, [170, 24, undefined, 170, undefined, 170, undefined])
})

test("the host can switch to native before bootstrap is ready", async (t) => {
  const bridge = await import("./app-bridge.ts?native-recovery" as string)
  const call = t.mock.fn(async () => {})
  Object.defineProperty(globalThis, "window", {
    value: { mygo: { call } },
    configurable: true,
  })
  t.after(() => Reflect.deleteProperty(globalThis, "window"))

  assert.equal(bridge.$appState.get(), undefined)
  await bridge.setAppPreference({ uiMode: "webview" })
  await bridge.setAppPreference({ language: "en" })
  await bridge.setAppPreference({ uiMode: "native" })
  assert.deepEqual(
    call.mock.calls.map(({ arguments: args }) => args),
    [["openvaalaApp.SetPreference", { uiMode: "native" }]]
  )
})

test("root layout follows the bootstrap and host updates", async (t) => {
  const variables = new Map<string, string>()
  const attributes = new Map<string, string>()
  const desktopBootstrap: AppBootstrap = {
    ...bootstrap,
    platform: "desktop",
    titleBar: { height: 36, insetLeft: 72, insetRight: 0 },
  }
  let emit!: (state: AppBootstrap) => void
  Object.defineProperty(globalThis, "window", {
    configurable: true,
    value: {
      mygo: {
        call: async () => bootstrap,
        on(name: string, listener: typeof emit) {
          assert.equal(name, "openvaala:app-state")
          emit = listener
        },
      },
    },
  })
  Object.defineProperty(globalThis, "document", {
    configurable: true,
    value: {
      documentElement: {
        style: { setProperty: variables.set.bind(variables) },
        setAttribute: attributes.set.bind(attributes),
        removeAttribute: attributes.delete.bind(attributes),
        toggleAttribute(name: string, present: boolean) {
          if (present) attributes.set(name, "")
          else attributes.delete(name)
        },
      },
    },
  })
  t.after(() => {
    Reflect.deleteProperty(globalThis, "window")
    Reflect.deleteProperty(globalThis, "document")
  })

  const bridge: typeof import("./app-bridge") = await import(
    "./app-bridge.ts?root-layout" as string
  )
  await bridge.getAppBootstrap()
  assert.equal(attributes.get("data-app-platform"), "mobile")
  assert.equal(variables.size, 0)
  for (const [state, height, left, right, visible] of [
    [desktopBootstrap, "36px", "72px", "0px", true],
    [{ ...desktopBootstrap, titleBar: undefined }, "36px", "72px", "0px", true],
    [
      {
        ...desktopBootstrap,
        titleBar: { height: 0, insetLeft: 0, insetRight: 0 },
      },
      "0px",
      "0px",
      "0px",
      false,
    ],
    [
      {
        ...desktopBootstrap,
        titleBar: { height: 36, insetLeft: 0, insetRight: 144 },
      },
      "36px",
      "0px",
      "144px",
      true,
    ],
  ] as const) {
    emit(state)
    assert.equal(attributes.has("data-app-platform"), false)
    assert.equal(variables.get("--mygo-titlebar-height"), height)
    assert.equal(variables.get("--mygo-titlebar-inset-left"), left)
    assert.equal(variables.get("--mygo-titlebar-inset-right"), right)
    assert.equal(attributes.has("data-desktop-title-bar"), visible)
  }
  emit(bootstrap)
  assert.equal(attributes.get("data-app-platform"), "mobile")
})

test("MyGo bootstrap, profile changes and runtime requests share the host state", async (t) => {
  // 1. 在第一次读取网页档案之前注入 MyGo。
  const calls: unknown[][] = []
  let testResult: { ok: boolean; authError?: boolean; error?: string } = {
    ok: true,
  }
  let emit!: (state: AppBootstrap) => void
  const mygo = {
    async call(method: string, ...args: unknown[]) {
      calls.push([method, ...args])
      if (method === "openvaalaApp.GetBootstrap") return bootstrap
      if (method === "openvaalaApp.TestServer") return testResult
    },
    on(name: string, listener: typeof emit) {
      assert.equal(name, "openvaala:app-state")
      emit = listener
      return () => {}
    },
  }
  Object.defineProperty(globalThis, "window", {
    value: Object.assign(new EventTarget(), { mygo }),
    configurable: true,
  })
  t.after(() => {
    Reflect.deleteProperty(globalThis, "window")
  })
  const originalParse = Object.getOwnPropertyDescriptor(URL, "parse")
  Reflect.deleteProperty(URL, "parse")
  t.after(() => {
    if (originalParse) Object.defineProperty(URL, "parse", originalParse)
  })
  const bridge = await import("./app-bridge")
  const servers = await import("./servers")
  assert.equal(bridge.isOpenVaalaAppHost(), true)
  assert.equal(
    servers.getPageServerURL({ protocol: "https:", host: "mygo.localhost" }),
    local.url
  )
  assert.equal(servers.$activeServerURL.get(), local.url)
  assert.deepEqual(servers.$hiddenSidebarServers.get(), [remote.url])
  assert.equal(servers.$servers.get()[1].url, remote.url)
  assert.equal(bridge.getAppProxyBase("remote"), remote.proxyBase)
  for (const path of [
    "/api/v1/openvaala",
    "/world/v1/admin/nodes",
    "/world/v1/relay/instances",
    "/future/file?q=x%2Fy",
  ]) {
    assert.equal(
      bridge.getAppRequestURL(new URL("https://office.example" + path)).href,
      remote.proxyBase + path
    )
  }
  // 2. 代理换端口时只更新本地状态，不反向保存。
  const changed = {
    ...bootstrap,
    servers: [
      { ...local, proxyBase: local.proxyBase.replace("3010", "5010") },
      remote,
    ],
  }
  emit(changed)
  await Promise.resolve()
  assert.deepEqual(calls, [["openvaalaApp.GetBootstrap"]])
  assert.equal(bridge.getAppProxyBase(local.url), changed.servers[0].proxyBase)
  servers.setSidebarServerVisible(remote.url, true)
  servers.setActiveServerURL(remote.url, local.url)
  await Promise.resolve()
  assert.equal(calls.length, 2)
  assert.deepEqual(calls[1].slice(0, 2), ["openvaalaApp.SaveServers", "remote"])
  assert.ok(!JSON.stringify(calls[1]).includes("secret"))
  await bridge.setAppPreference({ uiMode: "native" })
  await bridge.setAppActiveConversation("remote", "c1")
  assert.deepEqual(calls.slice(-2), [
    ["openvaalaApp.SetPreference", { uiMode: "native" }],
    ["openvaalaApp.SetActiveConversation", "remote", "c1"],
  ])
  // 3. 新建档案带新凭据，后续修改、删除只沿用档案 ID。
  const added = servers.upsertServer({
    url: "ws://new.example",
    token: "new-token",
  })!
  await Promise.resolve()
  const newID = servers.$servers
    .get()
    .find((entry) => entry.url === added)?.serverID
  assert.ok(newID)
  assert.match(newID, /^[a-f0-9-]{36}$/)
  assert.ok(JSON.stringify(calls.at(-1)).includes("new-token"))
  servers.upsertServer({
    previous: servers.$servers.get().find((s) => s.serverID === newID),
    url: added,
    token: "",
    name: "renamed",
  })
  await Promise.resolve()
  assert.equal(
    servers.$servers.get().find((entry) => entry.name === "renamed")?.serverID,
    newID
  )
  assert.ok(!JSON.stringify(calls.at(-1)).includes("new-token"))
  servers.removeServer(
    servers.$servers.get().find((s) => s.serverID === newID)!
  )
  await Promise.resolve()
  assert.ok(!JSON.stringify(calls.at(-1)).includes(newID))
  // 4. World 管理请求保留指定的管理 Token，不使用 Runtime 凭据。
  const admin = await import("./world-admin")
  const fetchMock = t.mock.method(globalThis, "fetch", async () =>
    Response.json([])
  )
  await admin.getWorldAdminNodes(
    admin.externalWorldAdmin("https://office.example", "admin-token"),
    new AbortController().signal
  )
  const [requestURL, options] = fetchMock.mock.calls[0].arguments
  assert.equal(String(requestURL), remote.proxyBase + "/world/v1/admin/nodes")
  assert.equal(
    new Headers(options?.headers).get("Authorization"),
    "Bearer admin-token"
  )
  // 5. 真实 ServerConnection 通过回环 WebSocket 握手和分发二进制帧。
  const { ServerConnection } = await import("./server-connection")
  const original = globalThis.WebSocket
  const sockets: Socket[] = []
  class Socket {
    url: string
    binaryType = ""
    onopen?: () => void
    onmessage?: (e: MessageEvent) => void
    sent: string[] = []
    constructor(url: string) {
      this.url = url
      sockets.push(this)
    }
    send(value: string) {
      this.sent.push(value)
    }
    close() {}
  }
  Object.defineProperty(globalThis, "WebSocket", {
    value: Socket,
    configurable: true,
  })
  t.after(() =>
    Object.defineProperty(globalThis, "WebSocket", {
      value: original,
      configurable: true,
    })
  )
  const connection = new ServerConnection(servers.$servers.get()[0])
  const stop = connection.run()
  const socket = sockets[0]
  t.after(stop)
  assert.equal(
    socket.url,
    "ws://127.0.0.1:5010/_app/secret/local/api/v1/openvaala"
  )
  assert.equal(socket.binaryType, "arraybuffer")
  socket.onopen?.()
  const reply = (result: unknown) =>
    socket.onmessage?.(
      new MessageEvent("message", {
        data: JSON.stringify({
          id: JSON.parse(socket.sent.at(-1)!).id,
          result,
        }),
      })
    )
  reply({ server_id: "runtime-identity", protocol_version: ProtocolVersion })
  await new Promise((resolve) => setImmediate(resolve))
  assert.equal(connection.getServerID(), "local")
  let seq = 0
  connection.listenBrowserFrames((id, image) => {
    assert.equal(id, "a1")
    seq = image.seq
  })
  const attached = connection.call("browser/attach", {
    conversation_id: "c1",
    executor_id: "local",
    session_name: "preview",
  })
  reply({ attachment_id: "a1", stream_id: 1 })
  await attached
  const meta = new TextEncoder().encode('{"seq":7,"metadata":{}}')
  socket.onmessage?.(
    new MessageEvent("message", {
      data: Uint8Array.of(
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
      ).buffer,
    })
  )
  assert.equal(seq, 7)
  // 6. 测试新地址或替换凭据只走宿主临时连接，不写入已有档案。
  for (const [url, token, result, expected] of [
    ["ws://new.example/api/v1/openvaala", "first", { ok: true }, { ok: true }],
    [
      remote.url,
      "replacement",
      { ok: false, authError: true },
      { ok: false, reason: "unauthorized" },
    ],
    [
      remote.url,
      "",
      { ok: false, error: "offline" },
      { ok: false, reason: "unreachable", detail: "offline" },
    ],
  ] as const) {
    testResult = result
    const entry = servers.parseServerInput(url, token)
    assert.ok(entry.ok)
    assert.deepEqual(await servers.testServerConnection(entry), expected)
    assert.deepEqual(calls.at(-1), [
      "openvaalaApp.TestServer",
      {
        id: url === remote.url ? remote.id : undefined,
        url,
        token: token || undefined,
        publicKey: undefined,
      },
    ])
  }
  assert.equal(sockets.length, 1)

  // 7. 后台异常档案不占用连接，编辑和删除时其余档案仍随列表提交给宿主。
  for (const badURL of ["", "ws://:30443", "https://relay.test/#world=bad"]) {
    const bad = { ...remote, id: "bad", url: badURL, hidden: false }
    emit({ ...bootstrap, servers: [local, bad, remote] })
    const entries = servers.$servers.get()
    assert.equal(entries[1].url, badURL)
    assert.deepEqual(
      servers.getServerConnectionPlan(entries, entries[0], []).connections,
      [entries[0], entries[2]]
    )
    servers.setSidebarServerVisible(remote.url, true)
    await Promise.resolve()
    const saved: unknown = calls.at(-1)?.[2]
    assert.ok(Array.isArray(saved))
    assert.equal(saved.find((s) => s.id === "bad")?.url, badURL)
    const fixed = servers.upsertServer({
      previous: entries[1],
      url: "ws://fixed.test",
      token: "",
    })!
    assert.equal(
      servers.$servers.get().find((s) => s.url === fixed)?.serverID,
      "bad"
    )
    servers.removeServer(servers.$servers.get().find((s) => s.url === fixed)!)
    await Promise.resolve()
    assert.deepEqual(
      servers.$servers.get().map((s) => s.serverID),
      ["local", "remote"]
    )
  }
  emit({
    ...bootstrap,
    servers: [local, { ...remote, proxyBase: "/_app/key/remote" }],
  })
  assert.equal(bridge.getAppProxyBase(remote.url), undefined)
  for (const action of ["delete", "edit"]) {
    const broken = ["one", "two"].map((id) => ({
      ...remote,
      id,
      url: "",
      name: id,
    }))
    emit({ ...bootstrap, servers: [local, ...broken] })
    const selected = servers.$servers.get()[2]
    if (action === "delete") servers.removeServer(selected)
    else
      servers.upsertServer({
        previous: selected,
        url: "ws://repair.test",
        token: "",
      })
    await Promise.resolve()
    const saved: unknown = calls.at(-1)?.[2]
    assert.ok(Array.isArray(saved))
    assert.deepEqual(
      saved.map((s) => [s.id, s.url]),
      [
        ["local", local.url],
        ["one", ""],
        ...(action === "edit"
          ? [["two", "ws://repair.test/api/v1/openvaala"]]
          : []),
      ]
    )
  }
})

test("late IPC retries without leaking listeners and applies pushes bundled with bootstrap", async (t) => {
  // 1. 页面头已由宿主标记，桥接在模块加载之后才注入。
  const page = {}
  const variables = new Map<string, string>()
  const attributes = new Map<string, string>()
  Object.defineProperty(globalThis, "window", {
    configurable: true,
    value: page,
  })
  Object.defineProperty(globalThis, "document", {
    configurable: true,
    value: {
      querySelector: () => ({}),
      documentElement: {
        style: { setProperty: variables.set.bind(variables) },
        removeAttribute: attributes.delete.bind(attributes),
        toggleAttribute(name: string, present: boolean) {
          if (present) attributes.set(name, "")
          else attributes.delete(name)
        },
      },
    },
  })
  t.after(() => {
    Reflect.deleteProperty(globalThis, "window")
    Reflect.deleteProperty(globalThis, "document")
  })
  const bridge: typeof import("./app-bridge") = await import(
    "./app-bridge.ts?late" as string
  )
  assert.equal(bridge.$appBootstrapStatus.get(), "loading")
  let attempts = 0
  const listenerCounts: number[] = []
  const listeners = new Set<(state: AppBootstrap) => void>()
  const windowed: AppBootstrap = {
    ...bootstrap,
    platform: "desktop",
    titleBar: { height: 36, insetLeft: 72, insetRight: 0 },
  }
  const fullscreen: AppBootstrap = {
    ...windowed,
    titleBar: { height: 0, insetLeft: 0, insetRight: 0 },
  }
  Object.assign(page, {
    mygo: {
      call() {
        listenerCounts.push(listeners.size)
        if (++attempts === 1) return Promise.reject(new Error("not ready"))
        // MyGo 在同一轮分发内先完成 RPC，再投递全屏事件。
        return new Promise<AppBootstrap>((resolve) => {
          queueMicrotask(() => {
            resolve(windowed)
            for (const listener of listeners) listener(fullscreen)
          })
        })
      },
      on(name: string, listener: (state: AppBootstrap) => void) {
        assert.equal(name, "openvaala:app-state")
        listeners.add(listener)
        return () => listeners.delete(listener)
      },
    },
  })
  // 2. 成功后继续监听宿主变更。
  await new Promise<void>((resolve) =>
    bridge.$appBootstrapStatus.listen((status) => {
      if (status === "ready") resolve()
    })
  )
  assert.equal(attempts, 2)
  assert.equal(variables.get("--mygo-titlebar-height"), "0px")
  assert.equal(attributes.has("data-desktop-title-bar"), false)
  assert.equal(await bridge.getAppBootstrap(), fullscreen)
  assert.deepEqual(listenerCounts, [1, 1])
  assert.equal(listeners.size, 1)
  for (const listener of listeners)
    listener({ ...windowed, activeServerId: "remote" })
  assert.equal(bridge.$appState.get()?.activeServerId, "remote")
  assert.equal(variables.get("--mygo-titlebar-height"), "36px")
  assert.equal(attributes.has("data-desktop-title-bar"), true)
})
