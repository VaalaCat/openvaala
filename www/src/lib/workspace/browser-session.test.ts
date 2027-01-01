import type { BrowserImage } from "../api/mux"
import assert from "node:assert/strict"
import { test } from "node:test"
import { setImmediate } from "node:timers/promises"
import { atom } from "nanostores"
import type {
  BrowserAttachResult,
  BrowserElementInfo,
  BrowserMessageParams,
  MethodParams,
  ListBrowserSessionsResult,
} from "../api/protocol.gen"
import type {
  GlobalServerNotification,
  ServerConnection,
} from "../api/server-connection"
import {
  BrowserSession,
  getBrowserElementTitle,
  normalizeBrowserURL,
  type BrowserFrame,
} from "./browser-session"

const target = {
  conversation_id: "c",
  executor_id: "ssh",
  session_name: "preview",
}
const attachTarget = {
  ...target,
  config: { type: "config", maxFps: 30, pacing: "push" },
}
const url = "https://example.org"

// 模拟连接和接入回复，记录请求和输入通知。
function createSession(names: string[] = []) {
  // 1. 列表立即返回，接入回复可延后。
  const calls: { method: keyof MethodParams; params: unknown }[] = []
  const sent: BrowserMessageParams[] = []
  const $state = atom("connected")
  let listener: ((event: GlobalServerNotification) => void) | undefined
  let browserFrames: ((id: string, image: BrowserImage) => void) | undefined
  let count = 0
  const connection = {
    $state,
    pending: undefined as Promise<BrowserAttachResult> | undefined,
    pick: undefined as Promise<BrowserElementInfo> | undefined,
    async call(
      method: keyof MethodParams,
      params: unknown,
      onAttached?: (result: BrowserAttachResult) => void
    ) {
      calls.push({ method, params })
      if (method === "browser/pick") return this.pick
      if (method === "browser/list")
        return {
          executor_id: "ssh",
          default_session_name: "preview",
          sessions: names.map((session_name) => ({
            session_name,
            enabled: true,
            connected: true,
            screencasting: true,
          })),
        } satisfies ListBrowserSessionsResult
      if (method === "browser/attach") {
        const result = this.pending
          ? await this.pending
          : { attachment_id: `a${++count}`, stream_id: count }
        onAttached?.(result)
        return result
      }
      return {}
    },
    notify(method: string, params: BrowserMessageParams) {
      assert.equal(method, "browser/send")
      sent.push(params)
    },
    listenBrowserFrames(handler: (id: string, image: BrowserImage) => void) {
      browserFrames = handler
      return () => {
        browserFrames = undefined
      }
    },
    listenServer(handler: (event: GlobalServerNotification) => void) {
      listener = handler
      return () => {
        listener = undefined
      }
    },
  }
  // 2. 从公开通知入口交付指定接入的事件。
  const session = new BrowserSession(
    connection as unknown as ServerConnection,
    "c",
    "ssh",
    "preview"
  )
  return {
    session,
    connection,
    calls,
    sent,
    $state,
    emitFrame: (id: string, image: BrowserImage) => browserFrames?.(id, image),
    emit: (attachment_id: string, payload: unknown) =>
      listener?.({
        method: "browser/event",
        params: { attachment_id, payload },
      }),
    close: (attachment_id: string, reason: string) =>
      listener?.({
        method: "browser/closed",
        params: { attachment_id, reason },
      }),
  }
}

test("missing default stays idle until explicit navigation, then resumes without open_url", async () => {
  for (const names of [[], ["other"]]) {
    const { session, calls, $state } = createSession(names)
    session.setVisible(true)
    await setImmediate()
    assert.equal(session.$phase.get(), "idle")
    assert.deepEqual(calls, [
      {
        method: "browser/list",
        params: { conversation_id: "c", executor_id: "ssh" },
      },
    ])
    await session.attach(url)
    await session.attach(url + "/second")
    $state.set("reconnecting")
    assert.equal(session.$phase.get(), "disconnected")
    $state.set("connected")
    await setImmediate()
    session.setVisible(false)
    session.setVisible(false)
    session.setVisible(true)
    await setImmediate()
    assert.equal(session.$phase.get(), "connected")
    assert.deepEqual(calls.slice(1), [
      {
        method: "browser/attach",
        params: { ...attachTarget, open_url: url, quality: 85 },
      },
      {
        method: "browser/control",
        params: { ...target, action: "open", url: url + "/second" },
      },
      { method: "browser/attach", params: attachTarget },
      { method: "browser/detach", params: { attachment_id: "a2" } },
      { method: "browser/attach", params: attachTarget },
    ])
    session.dispose()
  }
})

test("late attachment is released after hiding or disposal", async () => {
  for (const dispose of [false, true]) {
    const { session, connection, calls } = createSession()
    session.setVisible(true)
    await setImmediate()
    let reply!: (value: BrowserAttachResult) => void
    connection.pending = new Promise((resolve) => {
      reply = resolve
    })
    const attaching = session.attach(url)
    connection.pending = undefined
    if (dispose) session.dispose()
    else {
      session.setVisible(false)
      session.setVisible(true)
      await setImmediate()
    }
    reply({ attachment_id: "late", stream_id: 1 })
    await attaching
    assert.deepEqual(calls.at(-1), {
      method: "browser/detach",
      params: { attachment_id: "late" },
    })
    assert.equal(session.$phase.get(), dispose ? "idle" : "connected")
    session.dispose()
  }
})

test("only the attached stream reaches the canvas and clear resets it", async () => {
  const { session, emit, emitFrame, close, sent } = createSession(["preview"])
  const frames: (BrowserFrame | undefined)[] = []
  session.listenFrames((frame) => frames.push(frame))
  session.setVisible(true)
  await setImmediate()
  const image = {
    seq: 41,
    jpeg: Uint8Array.of(255, 216),
    metadata: { deviceWidth: 390 },
  }
  emitFrame("other", image)
  close("other", "browser session ended")
  assert.equal(frames.length, 0)
  emitFrame("a1", image)
  assert.deepEqual(frames[0]?.jpeg, image.jpeg)
  emit("a1", { type: "frame_clear" })
  assert.equal(frames.at(-1), undefined)
  session.setVisible(false)
  session.setVisible(true)
  await setImmediate()
  emitFrame("a2", image)
  emitFrame("a1", { ...image, jpeg: Uint8Array.of(0) })
  assert.deepEqual(frames.at(-1)?.jpeg, image.jpeg)
  close("a1", "browser session ended")
  session.sendInput({ type: "input_insert_text", text: "你好" })
  assert.deepEqual(sent, [
    {
      attachment_id: "a2",
      payload: { type: "input_insert_text", text: "你好" },
    },
  ])
  close("a2", "browser stream disconnected")
  assert.equal(session.$phase.get(), "disconnected")
  session.dispose()
})

test("read-only cancels pressed input and still sends browser configuration", async () => {
  const mouse = {
    type: "input_mouse",
    eventType: "mousePressed",
    x: 20,
    y: 30,
    button: "right",
    buttons: 2,
  } as const
  const touch = {
    type: "input_touch",
    eventType: "touchStart",
    touchPoints: [{ id: 1, x: 20, y: 30 }],
  } as const
  const inputs = [
    mouse,
    touch,
    { type: "input_keyboard", key: "Enter" },
    { type: "input_insert_text", text: "中文" },
    { type: "input_read_clipboard" },
  ] as const
  for (const [press, release] of [
    [mouse, { ...mouse, eventType: "mouseReleased", buttons: 0 }],
    [touch, { ...touch, eventType: "touchCancel", touchPoints: [] }],
  ] as const) {
    const { session, connection, calls, sent, emit } = createSession([
      "preview",
    ])
    session.setVisible(true)
    await setImmediate()
    assert.equal(session.$readOnly.get(), false)
    session.sendInput(press)
    session.setReadOnly(true)
    for (const input of inputs) session.sendInput(input)
    session.setFrameRate(30)
    assert.deepEqual(
      sent.map(({ payload }) => payload),
      [press, release, { type: "config", maxFps: 30, pacing: "push" }]
    )
    const element = {
      url: url + "/",
      title: "Example",
      selector: "main",
      text: "Example",
      rect: { x: 10, y: 20, width: 20, height: 20 },
      viewport_width: 100,
      viewport_height: 50,
    }
    emit("a1", { type: "url", url: element.url })
    connection.pick = Promise.resolve(element)
    session.beginSelection()
    session.startSelection(20, 30)
    await session.pickElement(20, 30, {
      url: element.url,
      width: 100,
      height: 50,
    })
    assert.deepEqual(session.$selection.get(), { phase: "comment", element })
    assert.deepEqual(calls.at(-1), {
      method: "browser/pick",
      params: { attachment_id: "a1", x: 20, y: 30 },
    })
    session.cancelSelection()
    session.setReadOnly(false)
    session.sendInput({ type: "input_insert_text", text: "恢复输入" })
    assert.deepEqual(sent.at(-1)?.payload, {
      type: "input_insert_text",
      text: "恢复输入",
    })
    session.dispose()
  }
})

test("releases held browser keys on read-only, blur and frame clear", async (t) => {
  for (const trigger of ["read-only", "blur", "frame clear"] as const) {
    await t.test(trigger, async () => {
      const { session, sent, emit } = createSession(["preview"])
      session.setVisible(true)
      await setImmediate()
      const keyDown = {
        type: "input_keyboard",
        eventType: "keyDown",
        code: "ArrowLeft",
        key: "ArrowLeft",
        windowsVirtualKeyCode: 37,
        modifiers: 0,
      } as const
      const keyUp = { ...keyDown, eventType: "keyUp" }
      session.sendInput(keyDown)
      if (trigger === "read-only") session.setReadOnly(true)
      else if (trigger === "blur") session.releaseKeys()
      else emit("a1", { type: "frame_clear" })
      assert.deepEqual(
        sent.map(({ payload }) => payload),
        [keyDown, keyUp]
      )
      if (trigger === "read-only") session.setReadOnly(false)
      session.sendInput(keyUp)
      session.sendInput(keyDown)
      session.sendInput(keyUp)
      assert.deepEqual(
        sent.map(({ payload }) => payload),
        [keyDown, keyUp, keyDown, keyUp]
      )
      session.dispose()
    })
  }
})

test("only explicit close ends the shared browser session", async () => {
  for (const explicit of [true, false]) {
    const { session, calls, close } = createSession(["preview"])
    session.setVisible(true)
    await setImmediate()
    if (explicit) await session.control({ action: "close" })
    else close("a1", "browser session ended")
    session.setVisible(false)
    session.setVisible(true)
    await setImmediate()
    assert.equal(session.$phase.get(), "ended")
    assert.deepEqual(
      calls.filter((call) => call.method === "browser/control"),
      explicit
        ? [
            {
              method: "browser/control",
              params: { ...target, action: "close" },
            },
          ]
        : []
    )
    session.dispose()
  }
})

test("a background page detaches once and resumes only the visible panel", async () => {
  const page = Object.assign(new EventTarget(), { visibilityState: "visible" })
  Object.defineProperty(globalThis, "document", {
    value: page,
    configurable: true,
  })
  try {
    const { session, calls } = createSession(["preview"])
    session.setVisible(true)
    await setImmediate()
    for (const state of ["hidden", "hidden", "visible"]) {
      page.visibilityState = state
      page.dispatchEvent(new Event("visibilitychange"))
      await setImmediate()
    }
    session.setVisible(false)
    page.dispatchEvent(new Event("visibilitychange"))
    session.dispose()
    assert.deepEqual(
      calls.map(({ method }) => method),
      [
        "browser/list",
        "browser/attach",
        "browser/detach",
        "browser/attach",
        "browser/detach",
      ]
    )
  } finally {
    Reflect.deleteProperty(globalThis, "document")
  }
})

test("Chrome tabs follow stream updates and controls use stable tab IDs", async () => {
  for (const end of ["disconnect", "ended"]) {
    const { session, emit, calls, close, $state } = createSession(["preview"])
    session.setVisible(true)
    await setImmediate()
    const tabs = [
      { tabId: "t1", title: "Home", url, active: true },
      { tabId: "t2", title: "", url: url + "/docs", active: false },
    ]
    emit("a1", {
      type: "tabs",
      tabs: [
        null,
        {},
        ...tabs,
        { ...tabs[0], tabId: 2 },
        { ...tabs[1], active: "false" },
      ],
    })
    assert.deepEqual(session.$tabs.get(), tabs)
    assert.equal(session.$url.get(), url)
    emit("a1", { type: "url", url: url + "/home" })
    assert.equal(session.$tabs.get()[0].url, url + "/home")
    for (const params of [
      { action: "tab_select", tab_id: "t2" },
      { action: "tab_close", tab_id: "t1" },
      { action: "tab_new" },
      { action: "tab_new", url },
    ] as const) {
      await session.control(params)
      assert.deepEqual(calls.at(-1), {
        method: "browser/control",
        params: { ...target, ...params },
      })
    }
    emit("a1", { type: "tabs", tabs: [{ ...tabs[1], active: true }] })
    assert.equal(session.$url.get(), tabs[1].url)
    assert.equal(session.$tabs.get().length, 1)
    if (end === "ended") close("a1", "browser session ended")
    else $state.set("reconnecting")
    assert.deepEqual(session.$tabs.get(), [])
    assert.equal(session.$url.get(), "")
    session.dispose()
  }
})

test("address drafts follow the active Chrome page, not the tab action", async () => {
  const a = { tabId: "t1", url, active: true }
  const b = { tabId: "t2", url: url + "/docs", active: false }
  const bActive = { ...b, active: true }
  const draft = url + "/draft"
  const cases = [
    {
      name: "close active",
      action: { action: "tab_close", tab_id: a.tabId },
      tabs: [bActive],
      want: b.url,
    },
    {
      name: "close inactive",
      action: { action: "tab_close", tab_id: b.tabId },
      tabs: [a],
      want: draft,
    },
    {
      name: "select from toolbar or drawer",
      action: { action: "tab_select", tab_id: b.tabId },
      tabs: [{ ...a, active: false }, bActive],
      want: b.url,
    },
    {
      name: "agent selects another page",
      action: undefined,
      tabs: [{ ...a, active: false }, bActive],
      want: b.url,
    },
    {
      name: "same page navigates",
      action: undefined,
      tabs: [{ ...a, url: url + "/next" }, b],
      want: draft,
    },
  ] as const
  for (const { name, action, tabs, want } of cases) {
    const { session, emit, calls } = createSession(["preview"])
    session.setVisible(true)
    await setImmediate()
    emit("a1", { type: "tabs", tabs: [a, b] })
    session.setAddressDraft(draft)
    if (action) await session.control(action)
    emit("a1", { type: "tabs", tabs })
    assert.equal(session.$addressDraft.get() ?? session.$url.get(), want, name)
    await session.submitAddress()
    assert.deepEqual(
      calls.at(-1),
      {
        method: "browser/control",
        params: { ...target, action: "open", url: want },
      },
      name
    )
    if (want !== draft) {
      emit("a1", { type: "tabs", tabs: [a, b] })
      assert.equal(session.$addressDraft.get(), undefined, name)
    }
    session.dispose()
  }
})

test("typing immediately after opening a new page waits for the new tab ID", async () => {
  const { session, emit, calls } = createSession(["preview"])
  session.setVisible(true)
  await setImmediate()
  const oldPage = { tabId: "t1", url, active: true }
  emit("a1", { type: "tabs", tabs: [oldPage] })
  const opening = session.control({ action: "tab_new" })
  const draft = url + "/new"
  session.setAddressDraft(draft)
  await opening
  emit("a1", { type: "tabs", tabs: [oldPage] })
  assert.equal(session.$addressDraft.get(), draft)
  const before = calls.length
  await session.submitAddress()
  assert.equal(calls.length, before, "must not navigate the previous tab")
  emit("a1", {
    type: "tabs",
    tabs: [
      { ...oldPage, active: false },
      { tabId: "t2", url: "about:blank", active: true },
    ],
  })
  assert.equal(session.$addressDraft.get(), draft)
  await session.submitAddress()
  assert.deepEqual(calls.at(-1), {
    method: "browser/control",
    params: { ...target, action: "open", url: draft },
  })
  session.dispose()
})

test("browser selection blocks input and rejects stale picks", async () => {
  for (const scenario of [
    "success",
    "url",
    "viewport",
    "resized",
    "navigation",
    "cancel",
    "disconnect",
    "clear",
    "failure",
    "screenshot",
  ]) {
    const { session, connection, calls, sent, emit, emitFrame } = createSession(
      ["preview"]
    )
    session.setVisible(true)
    await setImmediate()
    const frames: BrowserFrame[] = []
    session.listenFrames((frame) => {
      if (frame) frames.push(frame)
    })
    emit("a1", { type: "url", url: "https://u:p@example.org/docs" })
    const frame = {
      seq: 1,
      jpeg: Uint8Array.of(255, 216),
      metadata: { deviceWidth: 640, deviceHeight: 480 },
    }
    emitFrame("a1", frame)
    const { viewport } = frames[0]
    assert.deepEqual(viewport, { url: url + "/docs", width: 640, height: 480 })
    const result = {
      url: viewport.url,
      title: "Docs",
      selector: 'main > a[aria-label="A > B"]',
      text: "Go",
      rect: { x: 1, y: 2, width: 20, height: 40 },
      viewport_width: 640,
      viewport_height: 480,
    }
    let resolvePick!: (result: BrowserElementInfo) => void
    let rejectPick!: (error: Error) => void
    connection.pick = new Promise<BrowserElementInfo>((resolve, reject) => {
      resolvePick = resolve
      rejectPick = reject
    })
    session.beginSelection()
    session.startSelection(12, 34)
    if (scenario === "screenshot") {
      session.reviewArea(result.rect)
      assert.deepEqual(session.$selection.get(), {
        phase: "confirm-area",
        rect: result.rect,
      })
    }
    const pick =
      scenario === "screenshot"
        ? Promise.resolve()
        : session.pickElement(12, 34, viewport)
    for (const type of [
      "input_mouse",
      "input_keyboard",
      "input_insert_text",
      "input_touch",
    ] as const)
      session.sendInput({ type })
    assert.deepEqual(sent, [])
    if (scenario === "screenshot") {
      session.discardArea()
      assert.equal(session.$selection.get()?.phase, "reselect")
      session.sendInput({ type: "input_keyboard" })
      assert.equal(sent.length, 0)
      session.startSelection(40, 55)
      assert.deepEqual(session.$selection.get(), {
        phase: "dragging",
        x: 40,
        y: 55,
      })
      assert.equal(
        calls.some((c) => c.method === "browser/pick"),
        false
      )
      session.cancelSelection()
    } else {
      assert.deepEqual(calls.at(-1), {
        method: "browser/pick",
        params: { attachment_id: "a1", x: 12, y: 34 },
      })
      if (scenario === "url") result.url += "?new"
      if (scenario === "viewport") result.viewport_width++
      if (scenario === "resized") {
        emitFrame("a1", {
          ...frame,
          seq: 2,
          metadata: { deviceWidth: 640, deviceHeight: 400 },
        })
        assert.equal(session.$selection.get(), undefined)
        session.beginSelection()
      }
      if (scenario === "navigation")
        emit("a1", { type: "url", url: url + "/other" })
      if (scenario === "clear") emit("a1", { type: "frame_clear" })
      if (scenario === "disconnect") session.setVisible(false)
      if (scenario === "cancel") {
        session.cancelSelection()
        session.beginSelection()
      }
      if (scenario === "failure")
        rejectPick(new Error("browser is in a subframe"))
      else resolvePick(result)
      if (["url", "viewport", "navigation", "failure"].includes(scenario))
        await assert.rejects(pick, /browser frame changed|subframe/)
      else await pick
      const selection = session.$selection.get()
      if (scenario === "success") {
        assert.equal(
          selection?.phase === "comment" && selection.element,
          result
        )
        session.sendInput({ type: "input_keyboard" })
        assert.equal(sent.length, 0)
      } else if (scenario === "cancel" || scenario === "resized")
        assert.equal(selection?.phase, "ready")
      else assert.equal(selection, undefined, scenario)
      session.cancelSelection()
    }
    if (scenario !== "disconnect") {
      session.sendInput({ type: "input_mouse" })
      assert.equal(sent.length, 1)
      assert.equal(session.$phase.get(), "connected")
    }
    session.dispose()
  }
})

test("browser element title uses the innermost component or tag and ID, with up to 16 characters", () => {
  for (const [component, selector, text, title] of [
    [
      "Panel > Button",
      "button#connect.inline-flex",
      "  连接  ",
      "Button「连接」",
    ],
    [
      "",
      'main > button#save.text-sm[aria-label="A > B"]',
      "Save\n changes",
      "button#save「Save changes」",
    ],
    ["", String.raw`nav > button.flex.hover\:bg-blue-500`, "", "button"],
    ["", String.raw`main > #a\>b`, "", String.raw`#a\>b`],
    [
      "",
      'button[type="submit"]',
      "一二三四五六七八九十一二三四五六七",
      "button「一二三四五六七八九十一二三四五六…」",
    ],
    [
      "",
      String.raw`main > a[href='t > x']`,
      "👍".repeat(16),
      `a「${"👍".repeat(16)}」`,
    ],
    ["", String.raw`main > a[title="\" > x"]`, "", "a"],
  ])
    assert.equal(getBrowserElementTitle({ selector, component }, text), title)
})

test("conversation links create a Chrome tab only when the target already runs", async () => {
  for (const running of [true, false]) {
    const { session, calls, $state } = createSession(
      running ? ["preview"] : ["other"]
    )
    session.openLink(url)
    assert.equal(calls.length, 0)
    session.setVisible(true)
    await setImmediate()
    assert.deepEqual(
      calls.slice(1),
      running
        ? [
            { method: "browser/attach", params: attachTarget },
            {
              method: "browser/control",
              params: { ...target, action: "tab_new", url },
            },
          ]
        : [
            {
              method: "browser/attach",
              params: { ...attachTarget, open_url: url, quality: 85 },
            },
          ]
    )
    session.openLink(url + "/next")
    await setImmediate()
    assert.deepEqual(calls.at(-1), {
      method: "browser/control",
      params: { ...target, action: "tab_new", url: url + "/next" },
    })
    $state.set("reconnecting")
    $state.set("connected")
    await setImmediate()
    assert.deepEqual(calls.at(-1), {
      method: "browser/attach",
      params: attachTarget,
    })
    session.dispose()
  }
})

test("conversation link failure keeps the original URL for a system browser", async () => {
  for (const running of [true, false]) {
    const { session, connection } = createSession(running ? ["preview"] : [])
    connection.call = async (method, params) => {
      if (method === "browser/list")
        return {
          executor_id: "ssh",
          default_session_name: "preview",
          sessions: running
            ? [
                {
                  session_name: "preview",
                  enabled: true,
                  screencasting: true,
                  connected: true,
                },
              ]
            : [],
        }
      throw new Error(`browser command failed: ${JSON.stringify(params)}`)
    }
    session.openLink(url)
    session.setVisible(true)
    await setImmediate()
    assert.equal(session.$failedLink.get(), url)
    assert.equal(session.$phase.get(), "disconnected")
    session.dispose()
  }
})

for (const [address, expected] of [
  [" :3000 ", "http://localhost:3000"],
  ["localhost:5173/a", "http://localhost:5173/a"],
  ["[::1]:8080", "http://[::1]:8080"],
  ["192.168.1.2", "http://192.168.1.2"],
  ["example.org/a?b=2#c", "https://example.org/a?b=2#c"],
  ["file:///etc/hosts", ""],
  ["javascript:alert(1)", ""],
]) {
  test(`normalizes browser address ${address}`, () =>
    assert.equal(normalizeBrowserURL(address), expected))
}
