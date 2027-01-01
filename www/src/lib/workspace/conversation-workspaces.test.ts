import assert from "node:assert/strict"
import { before, mock, test } from "node:test"
import { QueryClient } from "@tanstack/react-query"
import { atom } from "nanostores"
import { i18n, initializeI18n } from "../../i18n"
import type { MethodParams, TerminalItem } from "../api/protocol.gen"
import type { ServerConnection } from "../api/server-connection"
import { $appearance } from "../appearance/preferences"
import {
  ConversationWorkspaces,
  createConversationWorkspaces,
  createMemoryStorage,
  getWorkspaceStorageKey,
} from "./conversation-workspaces"
import type { TabWorkspace } from "./tab-workspace"
import type { SavedServerWorkspaces, TabWorkspaceTab } from "./types"

const serverID = "server-1"

// 记录 call 的连接：每个对话的同步都成功，分叉、终端和读对话记录立即成功
class FakeConnection {
  readonly entry = { url: "ws://192.168.1.2:8790/api/v1/openvaala" }
  readonly $state = atom("connected")
  readonly calls: { method: keyof MethodParams; params: unknown }[] = []
  private terminalCount = 0

  call(method: keyof MethodParams, params: unknown): Promise<unknown> {
    this.calls.push({ method, params })
    switch (method) {
      case "executor/list":
        return Promise.resolve({
          executors: [
            { id: "local", kind: "local", capabilities: ["terminal"] },
          ],
        })
      case "conversation/open": {
        const id = (params as MethodParams["conversation/open"]).conversation_id
        return Promise.resolve({
          conversation: { id, root_session_id: "root-" + id },
        })
      }
      case "conversation/subscribe": {
        const { conversation_id } =
          params as MethodParams["conversation/subscribe"]
        return Promise.resolve({
          title: "",
          sessions:
            conversation_id === "side-1"
              ? [{ session: { id: "root-side-1" }, active_turn_id: "turn-1" }]
              : [],
        })
      }
      case "session/subscribe":
        return Promise.resolve({
          history_source: "native:root",
          last_saved_ordinal: 0,
          streaming_items: [],
          pending_inputs: { inputs: [] },
        })
      case "session/items/list":
        return Promise.resolve({ items: [] })
      case "conversation/read": {
        const id = (params as MethodParams["conversation/read"]).conversation_id
        return Promise.resolve({ conversation: { id, executor_settings: {} } })
      }
      case "conversation/fork":
        return Promise.resolve({
          conversation: { id: "side-1", executor_settings: {} },
        })
      case "conversation/submitInput":
        return Promise.resolve({ item_id: "input-1" })
      case "terminal/open":
        return Promise.resolve({
          terminal_id: `t${++this.terminalCount}`,
          executor_id: "local",
          directory: "/work/default",
        })
      case "terminal/attach":
        return Promise.resolve({
          executor_id: "local",
          directory: "/work/default",
          rows: 24,
          cols: 80,
        })
      case "conversation/appendContextItems":
      case "conversation/interruptTurn":
      case "conversation/unsubscribe":
      case "session/unsubscribe":
      case "terminal/close":
        return Promise.resolve({})
      default:
        return new Promise(() => {})
    }
  }

  notify(): void {}

  listenDesktopBytes(): () => void {
    return () => {}
  }

  listenBrowserFrames(): () => void {
    return () => {}
  }

  listenServer(): () => void {
    return () => {}
  }

  getServerID(): string {
    return serverID
  }

  listen(): () => void {
    return () => {}
  }

  onConnected(): () => void {
    return () => {}
  }

  getCalls(method: keyof MethodParams, conversationID?: string) {
    return this.calls.filter(
      (call) =>
        call.method === method &&
        (conversationID === undefined ||
          (call.params as { conversation_id?: string }).conversation_id ===
            conversationID)
    )
  }
}

// 让已发出的请求回复（同步、终端打开）处理完
function settle() {
  return new Promise<void>((resolve) => setImmediate(resolve))
}

function createWorkspaces(
  storage: Storage = createMemoryStorage(),
  connection = new FakeConnection(),
  id = serverID
) {
  const workspaces = new ConversationWorkspaces(
    id,
    connection as unknown as ServerConnection,
    new QueryClient(),
    atom<TerminalItem[] | undefined>(undefined),
    storage,
    () => {}
  )
  return { workspaces, connection, storage }
}

// 读出 storage 里保存的全部布局
function readSaved(storage: Storage): SavedServerWorkspaces {
  return JSON.parse(storage.getItem(getWorkspaceStorageKey(serverID)) ?? "null")
}

// 一条保存的布局：所有标签页放在同一个区域里
function createSavedConversation(tabs: Record<string, TabWorkspaceTab>) {
  return {
    layout: {
      global: {},
      layout: {
        type: "row",
        children: [
          {
            type: "tabset",
            active: true,
            children: Object.keys(tabs).map((id) => ({
              type: "tab",
              id,
              name: id,
              component: id,
            })),
          },
        ],
      },
    },
    tabs,
    usedAt: 0,
  }
}

// 这条请求的参数是关于这条对话的吗？
function isAbout(params: unknown, conversationID: string): boolean {
  return (
    (params as { conversation_id?: string }).conversation_id === conversationID
  )
}

// 返回工作区里各标签页的种类
function getTabKinds(workspace: TabWorkspace): string[] {
  return Object.values(workspace.$tabs.get()).map((tab) => tab.kind)
}

before(async () => {
  await initializeI18n()
  await i18n.changeLanguage("zh-CN")
})

test("open follows the current conversation", () => {
  const cases = [
    {
      name: "the same conversation again",
      act: (workspaces: ConversationWorkspaces) => {
        const first = workspaces.open("c1")
        return { first, second: workspaces.open("c1") }
      },
      current: "c1",
      sameInstance: true,
      opened: ["c1"],
    },
    {
      name: "another conversation",
      act: (workspaces: ConversationWorkspaces) => {
        const first = workspaces.open("c1")
        return { first, second: workspaces.open("c2") }
      },
      current: "c2",
      sameInstance: false,
      opened: ["c1", "c2"],
    },
    {
      name: "leaving",
      act: (workspaces: ConversationWorkspaces) => {
        const first = workspaces.open("c1")
        workspaces.leave()
        return { first, second: first }
      },
      current: undefined,
      sameInstance: true,
      opened: ["c1"],
    },
  ]
  for (const each of cases) {
    const { workspaces } = createWorkspaces()
    assert.equal(workspaces.$currentConversationID.get(), undefined)
    const { first, second } = each.act(workspaces)
    assert.equal(
      workspaces.$currentConversationID.get(),
      each.current,
      each.name
    )
    assert.equal(first === second, each.sameInstance, each.name)
    assert.deepEqual(getTabKinds(second), ["main"], each.name)
    // 当前和暂停的工作区都可通过 ID 查找。
    for (const id of ["c1", "c2"])
      assert.equal(
        workspaces.getWorkspace(id) !== undefined,
        each.opened.includes(id),
        each.name + " " + id
      )
    if (each.current)
      assert.equal(workspaces.getWorkspace(each.current), second, each.name)
  }
})

test("leaving pauses and reuses a workspace without background work", async () => {
  const cases = [
    {
      name: "opening another conversation",
      leave: (workspaces: ConversationWorkspaces) => void workspaces.open("c2"),
    },
    {
      name: "going back to the new conversation page",
      leave: (workspaces: ConversationWorkspaces) => workspaces.leave(),
    },
  ]
  for (const each of cases) {
    const { workspaces, connection } = createWorkspaces()
    const first = workspaces.open("c1")
    first.openSubAgent("s1")
    await settle()
    // 对话级订阅整个工作区只有一份，子 Agent 只多订阅自己 Session 的内容。
    assert.equal(connection.getCalls("conversation/subscribe", "c1").length, 1)
    assert.equal(connection.getCalls("session/subscribe", "c1").length, 2)
    const before = connection.calls.length
    each.leave(workspaces)
    await settle()
    // 1. 根 Session 和子 Agent 的订阅全部停掉，对话级订阅只退订一次。
    const stopped = connection.calls
      .slice(before)
      .filter((call) => isAbout(call.params, "c1"))
    assert.equal(
      stopped.filter((call) => call.method === "conversation/unsubscribe")
        .length,
      1,
      each.name
    )
    assert.deepEqual(
      stopped
        .filter((call) => call.method === "session/unsubscribe")
        .map((call) => (call.params as { session_id: string }).session_id)
        .sort(),
      ["root-c1", "s1"],
      each.name
    )
    // 2. 回来时复用工作区，根 Session 和子 Agent 重新订阅。
    const subscribed = connection.getCalls(
      "conversation/subscribe",
      "c1"
    ).length
    const reopened = workspaces.open("c1")
    await settle()
    assert.equal(reopened, first, each.name)
    assert.equal(
      connection.getCalls("conversation/subscribe", "c1").length - subscribed,
      1,
      each.name
    )
    assert.deepEqual(getTabKinds(reopened), ["main", "sub-agent"], each.name)
    assert.deepEqual(reopened.$tabs.get(), first.$tabs.get(), each.name)
  }
})

test("the paused conversation LRU evicts only the least recently visited ordinary workspace", async (t) => {
  const cases = [
    {
      name: "running terminal",
      async arrange(workspace: TabWorkspace) {
        await workspace.openTerminal("local")
      },
    },
    {
      name: "unsaved file",
      async arrange(workspace: TabWorkspace) {
        const tab = workspace.openFile({
          conversation_id: workspace.conversationID,
          session_id: "root-background",
          path: "notes.txt",
        })
        const document = workspace.getFileDocument(tab)!
        document.useDisk({
          content: "original",
          revision: "1",
          cwd: "/work",
          executor_id: "local",
          is_binary: false,
          too_large: false,
          read_only: false,
        })
        document.update(
          document.editor!.update({
            changes: { from: 0, insert: "unsaved " },
          }).state
        )
      },
    },
  ]
  for (const { name, arrange } of cases) {
    await t.test(name, async (t) => {
      const { workspaces, connection } = createWorkspaces()
      t.after(() => workspaces.release())
      const background = workspaces.open("background")
      await arrange(background)
      await settle()
      const first = workspaces.open("ordinary-0")
      const second = workspaces.open("ordinary-1")
      const browserTab = second.openBrowser("local", "preview")
      const release = t.mock.method(second, "release")
      for (let index = 2; index <= 20; index++)
        workspaces.open(`ordinary-${index}`)

      // 满容量时，最旧的工作区也能原样取回；再次离开时变成最近访问。
      assert.equal(workspaces.open("ordinary-0"), first)
      assert.equal(release.mock.callCount(), 0)
      workspaces.open("ordinary-21")
      assert.equal(workspaces.getWorkspace("ordinary-0"), first)
      assert.equal(workspaces.getWorkspace("ordinary-1"), undefined)
      assert.equal(second.getBrowserSession(browserTab), undefined)
      assert.equal(release.mock.callCount(), 1)
      assert.deepEqual(release.mock.calls[0].arguments, [])
      assert.equal(workspaces.getWorkspace("background"), background)
      assert.equal(
        connection.getCalls("conversation/unsubscribe", "background").length,
        0
      )
    })
  }
})

test("leaving keeps a workspace with a terminal", async () => {
  const cases = [
    {
      name: "terminal",
      kind: "terminal",
      arrange: (workspace: TabWorkspace) => workspace.openTerminal("local"),
    },
    {
      name: "side conversation",
      kind: "side-conversation",
      arrange: (workspace: TabWorkspace) =>
        workspace.openSideConversation("问题"),
    },
  ]
  for (const each of cases) {
    const { workspaces, connection } = createWorkspaces()
    const first = workspaces.open("c1")
    const tabID = await each.arrange(first)
    await settle()
    const stopMethods = [
      "conversation/unsubscribe",
      "session/unsubscribe",
      "conversation/interruptTurn",
      "terminal/close",
    ]
    const before = connection.calls.length
    workspaces.open("c2")
    await settle()
    // 1. 订阅一个都没停，没发 terminal/close。
    assert.deepEqual(
      connection.calls
        .slice(before)
        .filter(
          (call) =>
            stopMethods.includes(call.method) &&
            (call.method === "terminal/close" ||
              (call.params as { conversation_id: string }).conversation_id !==
                "c2")
        ),
      [],
      each.name
    )
    // 2. 切回来是同一个工作区，标签页还在。
    const opened = connection.getCalls("conversation/open").length
    assert.equal(workspaces.open("c1"), first, each.name)
    assert.equal(first.$tabs.get()[tabID].kind, each.kind, each.name)
    assert.equal(connection.getCalls("conversation/open").length, opened)
    if (each.kind === "terminal")
      assert.equal(
        first.getTerminalSession(tabID)?.getSnapshot().phase,
        "running"
      )
  }
})

test("stopping a connection releases its browser workspaces without closing server work", async (t) => {
  const cases = [
    { name: "visible workspace", nextConversationID: undefined },
    { name: "background workspace", nextConversationID: "c2" },
  ]
  for (const { name, nextConversationID } of cases) {
    await t.test(name, async (t) => {
      const { workspaces, connection, storage } = createWorkspaces()
      const appearance = $appearance.get()
      t.after(() => $appearance.set(appearance))
      const workspace = workspaces.open("c1")
      workspace.openSubAgent("sub-1")
      const sideTabID = await workspace.openSideConversation("问题")
      const terminalTabID = await workspace.openTerminal("local")
      if (nextConversationID) workspaces.open(nextConversationID)
      await settle()
      const terminal = workspace.getTerminalSession(terminalTabID)!.terminal
      assert.equal(workspaces.getWorkspace("c1"), workspace)
      assert.equal(
        workspace.getConversationSync(sideTabID)!.$sessions.get()["root-side-1"]
          .active_turn_id,
        "turn-1"
      )

      // 停止连接后再更改外观。
      const dispose = t.mock.method(terminal, "dispose")
      const layout = readSaved(storage)
      const beforeStop = connection.calls.length
      const fontSize = terminal.options.fontSize!
      workspaces.release()
      $appearance.set({
        ...appearance,
        terminal: { ...appearance.terminal, fontSize: fontSize + 1 },
      })
      await settle()

      // xterm 不再随外观调整而变化；连接停止只退订，不发关闭或中断请求，不保存布局。
      assert.equal(terminal.options.fontSize, fontSize)
      assert.equal(dispose.mock.callCount(), 1)
      assert.deepEqual(readSaved(storage), layout)
      const requests = connection.calls.slice(beforeStop)
      assert.ok(
        requests.every(
          ({ method }) =>
            method === "conversation/unsubscribe" ||
            method === "session/unsubscribe"
        )
      )
      for (const id of ["c1", "side-1", nextConversationID]) {
        if (id)
          assert.ok(
            requests.some(
              ({ method, params }) =>
                method === "conversation/unsubscribe" && isAbout(params, id)
            )
          )
      }
      assert.equal(workspaces.getWorkspace("c1"), undefined)
      assert.equal(workspaces.$currentConversationID.get(), undefined)
    })
  }
})

test("a new instance restores the saved layout of the opened conversation", async () => {
  const { workspaces, storage } = createWorkspaces()
  const first = workspaces.open("c1")
  first.openSubAgent("s1")
  await first.openTerminal("local")
  // 保存的内容按对话 ID 分开，每条有布局、标签页和最近使用时间。
  const saved = readSaved(storage)
  assert.deepEqual(Object.keys(saved.conversations), ["c1"])
  assert.deepEqual(saved.conversations.c1.tabs, first.$tabs.get())
  assert.deepEqual(saved.conversations.c1.layout, first.$layout.get().toJson())
  assert.equal(typeof saved.conversations.c1.usedAt, "number")
  // 刷新：新的实例只恢复被打开的那条对话，没保存过的对话只有主对话。
  const { workspaces: reloaded, connection } = createWorkspaces(storage)
  const restored = reloaded.open("c1")
  assert.deepEqual(restored.$tabs.get(), first.$tabs.get())
  assert.deepEqual(
    restored.$layout.get().toJson(),
    first.$layout.get().toJson()
  )
  assert.deepEqual(getTabKinds(reloaded.open("c2")), ["main"])
  assert.equal(connection.getCalls("terminal/open").length, 0)
})

test("saved terminal id survives reload", async () => {
  const { workspaces, storage } = createWorkspaces()
  const first = workspaces.open("c1")
  const tabID = await first.openTerminal("local")
  await settle()
  // 终端打开成功后，终端 ID 随布局一起保存。
  assert.deepEqual(readSaved(storage).conversations.c1.tabs[tabID], {
    kind: "terminal",
    executorID: "local",
    directory: "",
    terminalID: "t1",
  })
  // 刷新：新实例的标签页接回原来的终端，而不是新开或显示已结束。
  const { workspaces: reloaded, connection } = createWorkspaces(storage)
  const restored = reloaded.open("c1")
  await settle()
  assert.deepEqual(
    connection.getCalls("terminal/attach").map((call) => call.params),
    [{ terminal_id: "t1", cursor: 0 }]
  )
  assert.equal(connection.getCalls("terminal/open").length, 0)
  assert.equal(
    restored.getTerminalSession(tabID)?.getSnapshot().phase,
    "running"
  )
})

test("saved layouts are capped at 50 by usedAt", () => {
  const cases = [
    { name: "the oldest is dropped", touchOldest: false, dropped: "c0" },
    { name: "a recently used one survives", touchOldest: true, dropped: "c1" },
  ]
  mock.timers.enable({ apis: ["Date"], now: 1000 })
  try {
    for (const each of cases) {
      const { workspaces, storage } = createWorkspaces()
      for (let index = 0; index < 50; index++) {
        mock.timers.tick(1)
        workspaces.open(`c${index}`).openMain()
      }
      assert.equal(Object.keys(readSaved(storage).conversations).length, 50)
      if (each.touchOldest) {
        mock.timers.tick(1)
        workspaces.open("c0").openMain()
      }
      mock.timers.tick(1)
      workspaces.open("c50").openMain()
      const saved = Object.keys(readSaved(storage).conversations)
      assert.equal(saved.length, 50, each.name)
      assert.ok(saved.includes("c50"), each.name)
      assert.ok(!saved.includes(each.dropped), each.name)
    }
  } finally {
    mock.timers.reset()
  }
})

test("instances sharing one storage keep each other's saved layouts", () => {
  // 两个实例相当于同一个浏览器里的两个页面：先建好，之后各自保存。
  const cases: {
    name: string
    act: (a: ConversationWorkspaces, b: ConversationWorkspaces) => void
    saved: string[]
  }[] = [
    {
      name: "each saves a different conversation",
      act: (a, b) => {
        a.open("c1").openSubAgent("s1")
        b.open("c2").openSubAgent("s2")
      },
      saved: ["c1", "c2"],
    },
    {
      name: "forgetting one keeps the other's conversation",
      act: (a, b) => {
        a.open("c1").openSubAgent("s1")
        b.open("c2").openSubAgent("s2")
        a.forget("c1")
      },
      saved: ["c2"],
    },
    {
      name: "a layout forgotten by the other instance is not written back",
      act: (a, b) => {
        a.open("c1").openSubAgent("s1")
        b.forget("c1")
        a.open("c2").openSubAgent("s2")
      },
      saved: ["c2"],
    },
  ]
  for (const each of cases) {
    const storage = createMemoryStorage()
    const { workspaces: a } = createWorkspaces(storage)
    const { workspaces: b } = createWorkspaces(storage)
    each.act(a, b)
    assert.deepEqual(
      Object.keys(readSaved(storage).conversations).sort(),
      each.saved,
      each.name
    )
  }
})

test("open restores a layout the other instance saved after this one was created", () => {
  const storage = createMemoryStorage()
  const { workspaces: a } = createWorkspaces(storage)
  const { workspaces: b } = createWorkspaces(storage)
  a.open("c1").openSubAgent("s1")
  assert.deepEqual(getTabKinds(b.open("c1")), ["main", "sub-agent"])
})

test("old saved format is ignored", () => {
  const validNeighbour = createSavedConversation({
    main: { kind: "main" },
    sub: { kind: "sub-agent", sessionID: "s9" },
  })
  // 1. 84faf45 的格式：整个 serve 一份 {layout, tabs}。
  const oldFormat = createSavedConversation({
    "tab-1": { kind: "conversation" },
    "tab-2": { kind: "new-conversation" },
  } as unknown as Record<string, TabWorkspaceTab>)
  const cases: { name: string; text: string; neighbour: string[] }[] = [
    {
      name: "the old {layout, tabs} format",
      text: JSON.stringify({ layout: oldFormat.layout, tabs: oldFormat.tabs }),
      neighbour: ["main"],
    },
    { name: "broken json", text: "{", neighbour: ["main"] },
    { name: "null", text: "null", neighbour: ["main"] },
    { name: "string", text: '"text"', neighbour: ["main"] },
    {
      name: "conversations is a number",
      text: '{"conversations":1}',
      neighbour: ["main"],
    },
    {
      name: "conversations is an array",
      text: '{"conversations":[]}',
      neighbour: ["main"],
    },
    {
      name: "one entry has an unknown tab kind",
      text: JSON.stringify({
        conversations: {
          c1: createSavedConversation({
            bogus: { kind: "bogus" } as unknown as TabWorkspaceTab,
          }),
          c2: validNeighbour,
        },
      }),
      neighbour: ["main", "sub-agent"],
    },
    {
      name: "one entry has no usedAt",
      text: JSON.stringify({
        conversations: {
          c1: { ...validNeighbour, usedAt: undefined },
          c2: validNeighbour,
        },
      }),
      neighbour: ["main", "sub-agent"],
    },
    {
      name: "terminal id is not a string",
      text: JSON.stringify({
        conversations: {
          c1: createSavedConversation({
            terminal: {
              kind: "terminal",
              executorID: "local",
              directory: "/work",
              terminalID: 7,
            } as unknown as TabWorkspaceTab,
          }),
          c2: validNeighbour,
        },
      }),
      neighbour: ["main", "sub-agent"],
    },
    {
      name: "one tab is missing a field",
      text: JSON.stringify({
        conversations: {
          c1: createSavedConversation({
            terminal: {
              kind: "terminal",
              executorID: "local",
            } as TabWorkspaceTab,
          }),
          c2: validNeighbour,
        },
      }),
      neighbour: ["main", "sub-agent"],
    },
  ]
  for (const each of cases) {
    const storage = createMemoryStorage()
    storage.setItem(getWorkspaceStorageKey(serverID), each.text)
    const { workspaces, connection } = createWorkspaces(storage)
    // 2. 解析不出来或内容不完整的对话，打开后只有主对话，不抛错。
    const workspace = workspaces.open("c1")
    assert.deepEqual(getTabKinds(workspace), ["main"], each.name)
    assert.equal(connection.getCalls("conversation/open").length, 1, each.name)
    // 3. 内容完整的相邻对话照常恢复。
    assert.deepEqual(
      getTabKinds(workspaces.open("c2")),
      each.neighbour,
      each.name
    )
  }
})

test("forget releases and deletes", async () => {
  const cases = [
    {
      name: "a workspace kept in the background",
      arrange: async (workspaces: ConversationWorkspaces) => {
        const workspace = workspaces.open("c1")
        await workspace.openTerminal("local")
        await settle()
        workspaces.open("c2")
        return { released: true, closedTerminals: 1 }
      },
    },
    {
      name: "the current workspace",
      arrange: async (workspaces: ConversationWorkspaces) => {
        workspaces.open("c1").openMain()
        await settle()
        return { released: true, closedTerminals: 0 }
      },
    },
    {
      name: "a paused workspace",
      arrange: async (workspaces: ConversationWorkspaces) => {
        workspaces.open("c1").openMain()
        workspaces.open("c2")
        await settle()
        return { released: false, closedTerminals: 0 }
      },
    },
  ]
  for (const each of cases) {
    const { workspaces, connection, storage } = createWorkspaces()
    const { released, closedTerminals } = await each.arrange(workspaces)
    assert.ok("c1" in readSaved(storage).conversations, each.name)
    const forgotten = workspaces.getWorkspace("c1")
    const before = connection.calls.length
    workspaces.forget("c1")
    await settle()
    // 1. 释放了工作区：订阅停掉，终端关掉；当前对话被删时回到没有当前对话。
    const stopped = connection.calls
      .slice(before)
      .filter((call) => isAbout(call.params, "c1"))
    assert.equal(
      stopped.filter((call) => call.method === "session/unsubscribe").length,
      released ? 1 : 0,
      each.name
    )
    assert.equal(
      connection.calls
        .slice(before)
        .filter((call) => call.method === "terminal/close").length,
      closedTerminals,
      each.name
    )
    assert.equal(
      workspaces.$currentConversationID.get(),
      each.name === "the current workspace" ? undefined : "c2",
      each.name
    )
    // 2. 保存的布局没有它了，之后打开是只有主对话的新工作区。
    assert.ok(!("c1" in readSaved(storage).conversations), each.name)
    assert.equal(workspaces.getWorkspace("c1"), undefined, each.name)
    assert.deepEqual(getTabKinds(workspaces.open("c1")), ["main"], each.name)
    assert.notEqual(workspaces.getWorkspace("c1"), forgotten, each.name)
  }
})

test("storage errors still open the main tab", () => {
  const fail = () => {
    throw new Error("storage denied")
  }
  const cases = [
    { name: "write fails", getItem: undefined, setItem: fail },
    { name: "read fails", getItem: fail, setItem: undefined },
    { name: "read and write fail", getItem: fail, setItem: fail },
  ]
  for (const each of cases) {
    const storage = createMemoryStorage()
    if (each.getItem) storage.getItem = each.getItem
    if (each.setItem) storage.setItem = each.setItem
    const { workspaces } = createWorkspaces(storage)
    const workspace = workspaces.open("c1")
    const mainTabID = workspace.openMain()
    assert.deepEqual(Object.keys(workspace.$tabs.get()), [mainTabID], each.name)
    assert.equal(workspace.$selectedTabID.get(), mainTabID, each.name)
  }
})

test("a disabled localStorage still gives a working workspace", () => {
  // 存储被禁用时，读取 window.localStorage 这个属性本身就会抛错。
  Object.defineProperty(globalThis, "window", {
    configurable: true,
    value: {
      get localStorage(): Storage {
        throw new Error("SecurityError")
      },
    },
  })
  try {
    const workspace = createConversationWorkspaces(
      "disabled-storage",
      new FakeConnection() as unknown as ServerConnection,
      new QueryClient(),
      atom<TerminalItem[] | undefined>(undefined)
    ).open("c1")
    const mainTabID = workspace.openMain()
    assert.deepEqual(Object.keys(workspace.$tabs.get()), [mainTabID])
    assert.equal(workspace.$selectedTabID.get(), mainTabID)
  } finally {
    Reflect.deleteProperty(globalThis, "window")
  }
})

test("separate servers use separate keys", async () => {
  const storage = createMemoryStorage()
  const { workspaces: a } = createWorkspaces(storage, new FakeConnection(), "a")
  await a.open("c1").openTerminal("local")
  assert.equal(getWorkspaceStorageKey("a"), "openvaala.workspace.a")
  assert.equal(storage.getItem(getWorkspaceStorageKey("b")), null)
  // 另一个 serve 上同一个对话 ID 不会读到这份布局。
  const { workspaces: b } = createWorkspaces(storage, new FakeConnection(), "b")
  assert.deepEqual(getTabKinds(b.open("c1")), ["main"])
  const { workspaces: restoredA } = createWorkspaces(
    storage,
    new FakeConnection(),
    "a"
  )
  assert.deepEqual(getTabKinds(restoredA.open("c1")), ["main", "terminal"])
})

test("browser layout restores only the executor and session without opening Chrome", () => {
  const { workspaces, storage, connection } = createWorkspaces()
  const workspace = workspaces.open("c1")
  workspace.openMain()
  const id = workspace.openBrowser("ssh", "preview")
  workspaces.leave()
  assert.deepEqual(readSaved(storage).conversations.c1.tabs[id], {
    kind: "browser",
    executorID: "ssh",
    sessionName: "preview",
  })
  const restored = workspaces.open("c1")
  assert.equal(restored, workspace)
  assert.ok(restored.getBrowserSession(id))
  assert.equal(restored.openBrowser("ssh", "preview"), id)
  assert.equal(
    connection.calls.some(({ method }) => method.startsWith("browser/")),
    false
  )
  workspaces.release()
})

test("desktop layout restores only the executor without connecting", () => {
  const { workspaces, storage, connection } = createWorkspaces()
  const workspace = workspaces.open("c1")
  workspace.openMain()
  const id = workspace.openDesktop("local")
  workspaces.leave()
  assert.deepEqual(readSaved(storage).conversations.c1.tabs[id], {
    kind: "desktop",
    executorID: "local",
  })
  const restored = workspaces.open("c1")
  assert.ok(restored.getRemoteDesktopSession(id))
  assert.equal(restored.openDesktop("local"), id)
  assert.equal(
    connection.calls.some(({ method }) => method.startsWith("desktop/")),
    false
  )
  workspaces.release()
})
