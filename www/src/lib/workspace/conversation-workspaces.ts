import type { QueryClient } from "@tanstack/react-query"
import { atom, type ReadableAtom, type WritableAtom } from "nanostores"
import type { ConversationID, TerminalItem } from "../api/protocol.gen"
import type { ServerConnection } from "../api/server-connection"
import { notifyInfo } from "../notify"
import type { RemoteDesktopSession } from "./remote-desktop-session"
import { TabWorkspace } from "./tab-workspace"
import type {
  SavedConversationWorkspace,
  SavedServerWorkspaces,
  TabWorkspaceTab,
} from "./types"

// 最多保存的对话布局数，超过时淘汰 usedAt 最早的
const maxSavedConversations = 50
const maxPausedConversations = 20

// 已经打开的工作区和停止保存它的函数
interface OpenWorkspace {
  workspace: TabWorkspace
  stopSaving: () => void
}

// ConversationWorkspaces 持有一个 serve 的全部对话工作区：哪条对话是当前对话、哪些工作区留在后台。
// 切走时有后台任务的对话保持订阅，其余暂停并按最近访问顺序缓存；布局变化后保存到 storage。
// 保存的布局归 storage 所有，同一个浏览器的多个页面共用，每次都读出最新内容，只改一条对话的那一项。
export class ConversationWorkspaces {
  // 当前对话；在新对话页等没有对话的页面时为空
  readonly $currentConversationID: ReadableAtom<ConversationID | undefined>
  readonly serverID: string
  private readonly connection: ServerConnection
  private readonly queryClient: QueryClient
  // serve 上运行中的终端列表；未知时为 undefined
  private readonly runningTerminals: ReadableAtom<TerminalItem[] | undefined>
  private readonly storage: Storage
  private readonly notifyInfo: (message: string) => void
  private readonly currentConversationID: WritableAtom<
    ConversationID | undefined
  >
  // 当前对话和留在后台的对话的工作区
  private readonly openWorkspaces = new Map<ConversationID, OpenWorkspace>()
  private readonly pausedConversationIDs = new Set<ConversationID>()
  private pausedDesktop?: RemoteDesktopSession

  // notifyInfo 在旁支已经不存在、标签页被去掉时给用户一条提示
  constructor(
    serverID: string,
    connection: ServerConnection,
    queryClient: QueryClient,
    runningTerminals: ReadableAtom<TerminalItem[] | undefined>,
    storage: Storage,
    notifyInfo: (message: string) => void
  ) {
    this.serverID = serverID
    this.connection = connection
    this.queryClient = queryClient
    this.runningTerminals = runningTerminals
    this.storage = storage
    this.notifyInfo = notifyInfo
    this.currentConversationID = atom(undefined)
    this.$currentConversationID = this.currentConversationID
  }

  // 返回当前、后台活跃或暂停缓存的工作区。
  getWorkspace(conversationID: ConversationID): TabWorkspace | undefined {
    return this.openWorkspaces.get(conversationID)?.workspace
  }

  // 切到这条对话并返回它的工作区；复用后台工作区或按保存的布局创建。
  open(conversationID: ConversationID): TabWorkspace {
    // 1. 已经是当前对话：直接返回。
    const currentID = this.currentConversationID.get()
    if (currentID === conversationID) return this.getWorkspace(conversationID)!
    // 2. 先从暂停队列取出即将打开的对话，再离开上一条对话。
    const wasPaused = this.pausedConversationIDs.delete(conversationID)
    this.leaveCurrentConversation()
    // 3. 后台留着的直接用，否则按 storage 里的布局新建，之后每次布局变化都保存。
    let opened = this.openWorkspaces.get(conversationID)
    if (!opened) {
      const workspace = new TabWorkspace(
        conversationID,
        this.connection,
        this.queryClient,
        this.runningTerminals,
        readSavedWorkspaces(this.storage, this.serverID).conversations[
          conversationID
        ],
        this.notifyInfo,
        this
      )
      opened = {
        workspace,
        stopSaving: workspace.$layoutRevision.listen(() => {
          // 暂停后从服务器接回终端的工作区重新在后台同步。
          if (
            this.pausedConversationIDs.has(conversationID) &&
            workspace.hasBackgroundWork()
          ) {
            this.pausedConversationIDs.delete(conversationID)
            workspace.resume()
          }
          this.save(conversationID, workspace)
        }),
      }
      this.openWorkspaces.set(conversationID, opened)
    }
    if (wasPaused) opened.workspace.resume()
    this.currentConversationID.set(conversationID)
    return opened.workspace
  }

  // 离开当前对话，回到新对话页；离开的规则同 open
  leave(): void {
    this.leaveCurrentConversation()
    this.currentConversationID.set(undefined)
  }

  // 只保留最近离开的桌面，包括切到另一条对话时。
  keepPausedDesktop(session: RemoteDesktopSession): void {
    const previous = this.pausedDesktop
    this.pausedDesktop = session
    if (previous && previous !== session) {
      // 同一分栏换位时，已重新显示的旧面板直接恢复。
      previous.resumeMountedDesktop()
      previous.disconnectPaused()
    }
  }

  // 恢复或关闭标签后释放其保留名额。
  releasePausedDesktop(session: RemoteDesktopSession): void {
    if (this.pausedDesktop === session) this.pausedDesktop = undefined
  }

  // 停止保存并释放这个连接的全部浏览器工作区。
  release(): void {
    // 1. 停止当前和后台工作区的保存，释放浏览器端资源。
    for (const { workspace, stopSaving } of this.openWorkspaces.values()) {
      stopSaving()
      workspace.release("browser-only")
    }
    // 2. 清掉打开的工作区和当前对话。
    this.openWorkspaces.clear()
    this.pausedConversationIDs.clear()
    this.currentConversationID.set(undefined)
  }

  // 对话被删除：释放它的工作区，删掉保存的布局
  forget(conversationID: ConversationID): void {
    // 1. 释放工作区，它是当前对话时回到没有当前对话。
    const opened = this.openWorkspaces.get(conversationID)
    if (opened) this.releaseWorkspace(conversationID, opened)
    if (this.currentConversationID.get() === conversationID)
      this.currentConversationID.set(undefined)
    // 2. 删掉 storage 里保存的布局，别的对话的布局不动。
    const saved = readSavedWorkspaces(this.storage, this.serverID)
    if (!(conversationID in saved.conversations)) return
    delete saved.conversations[conversationID]
    this.writeSavedWorkspaces(saved)
  }

  // 离开当前对话：有后台任务则保持订阅，其余暂停并加入缓存。
  private leaveCurrentConversation(): void {
    // 1. 把刚访问过的普通工作区放到暂停队列末尾。
    const currentID = this.currentConversationID.get()
    if (currentID === undefined) return
    const opened = this.openWorkspaces.get(currentID)!
    if (opened.workspace.hasBackgroundWork()) return
    opened.workspace.pause()
    this.pausedConversationIDs.add(currentID)
    // 2. 超出上限时释放最久未访问的暂停工作区。
    if (this.pausedConversationIDs.size > maxPausedConversations) {
      const oldestID = this.pausedConversationIDs.values().next().value!
      this.releaseWorkspace(oldestID, this.openWorkspaces.get(oldestID)!)
    }
  }

  // 停止保存并释放工作区，从已打开的工作区里移出
  private releaseWorkspace(
    conversationID: ConversationID,
    opened: OpenWorkspace
  ): void {
    opened.stopSaving()
    opened.workspace.release()
    this.openWorkspaces.delete(conversationID)
    this.pausedConversationIDs.delete(conversationID)
  }

  // 保存这条对话现在的布局，超过上限时淘汰 usedAt 最早的
  private save(conversationID: ConversationID, workspace: TabWorkspace): void {
    // 1. 读出 storage 里现在的内容，只写入这条对话的布局。
    const saved = readSavedWorkspaces(this.storage, this.serverID)
    saved.conversations[conversationID] = workspace.toSaved()
    // 2. 超过上限时从 usedAt 最早的开始淘汰。
    const evicted = Object.entries(saved.conversations)
      .sort(([, a], [, b]) => b.usedAt - a.usedAt)
      .slice(maxSavedConversations)
    for (const [evictedID] of evicted) delete saved.conversations[evictedID]
    this.writeSavedWorkspaces(saved)
  }

  // 把改过的布局写回 storage；写失败时本次不保存
  private writeSavedWorkspaces(saved: SavedServerWorkspaces): void {
    try {
      this.storage.setItem(
        getWorkspaceStorageKey(this.serverID),
        JSON.stringify(saved)
      )
    } catch {
      // 存储不可用或已满时工作区照常使用，刷新后不恢复
    }
  }
}

// 创建连接的浏览器工作区，布局保存在本地。
export function createConversationWorkspaces(
  serverID: string,
  connection: ServerConnection,
  queryClient: QueryClient,
  runningTerminals: ReadableAtom<TerminalItem[] | undefined>
): ConversationWorkspaces {
  // 1. 使用浏览器存储与通知创建工作区。
  return new ConversationWorkspaces(
    serverID,
    connection,
    queryClient,
    runningTerminals,
    getBrowserStorage(),
    notifyInfo
  )
}

// 返回浏览器的 localStorage；被禁用时读取属性就会抛错，改用只在本次页面有效的内存存储
function getBrowserStorage(): Storage {
  try {
    return window.localStorage
  } catch {
    return createMemoryStorage()
  }
}

// 创建只放在内存里的 Storage
export function createMemoryStorage(): Storage {
  const items = new Map<string, string>()
  return {
    get length() {
      return items.size
    },
    clear: () => items.clear(),
    getItem: (key) => items.get(key) ?? null,
    key: (index) => [...items.keys()][index] ?? null,
    removeItem: (key) => {
      items.delete(key)
    },
    setItem: (key, value) => {
      items.set(key, value)
    },
  }
}

// 返回这个 serve 的对话布局在 localStorage 里的 key
export function getWorkspaceStorageKey(serverID: string): string {
  return "openvaala.workspace." + serverID
}

// 读回保存的布局；读不出来、解析不了或内容不是 {conversations: {...}} 时是空的，
// 单条布局的内容不完整时只丢掉这一条
function readSavedWorkspaces(
  storage: Storage,
  serverID: string
): SavedServerWorkspaces {
  // 1. 读出并解析保存的内容。
  let saved: unknown
  try {
    saved = JSON.parse(
      storage.getItem(getWorkspaceStorageKey(serverID)) ?? "null"
    )
  } catch {
    return { conversations: {} }
  }
  if (!isRecord(saved) || !isRecord(saved.conversations))
    return { conversations: {} }
  // 2. 只留下内容完整的布局。
  return {
    conversations: Object.fromEntries(
      Object.entries(saved.conversations).filter(
        (entry): entry is [ConversationID, SavedConversationWorkspace] =>
          isSavedConversationWorkspace(entry[1])
      )
    ),
  }
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value)
}

// 解析出来的内容是一条完整的保存布局吗？
function isSavedConversationWorkspace(
  value: unknown
): value is SavedConversationWorkspace {
  return (
    isRecord(value) &&
    isRecord(value.layout) &&
    typeof value.usedAt === "number" &&
    isRecord(value.tabs) &&
    Object.values(value.tabs).every(isTabWorkspaceTab)
  )
}

// 解析出来的内容是一种标签页吗？
function isTabWorkspaceTab(value: unknown): value is TabWorkspaceTab {
  if (!isRecord(value)) return false
  switch (value.kind) {
    case "main":
      return true
    case "sub-agent":
      return typeof value.sessionID === "string"
    case "side-conversation":
      return (
        typeof value.conversationID === "string" &&
        typeof value.boundaryItemID === "string" &&
        typeof value.question === "string"
      )
    case "file":
    case "diff": {
      const loc = value.location
      if (
        !isRecord(loc) ||
        typeof loc.conversation_id !== "string" ||
        typeof loc.session_id !== "string" ||
        typeof loc.path !== "string" ||
        (loc.executor_id !== undefined && typeof loc.executor_id !== "string")
      )
        return false
      return (
        value.kind === "file" ||
        (isRecord(value.change) &&
          value.change.path === loc.path &&
          typeof value.change.kind === "string" &&
          ["added", "modified", "deleted", "renamed", "untracked"].includes(
            value.change.kind
          ) &&
          (value.change.kind !== "renamed" ||
            typeof value.change.old_path === "string"))
      )
    }
    case "desktop":
      return (
        typeof value.executorID === "string" && Object.keys(value).length === 2
      )
    case "browser":
      return (
        typeof value.executorID === "string" &&
        typeof value.sessionName === "string" &&
        Object.keys(value).length === 3
      )
    case "terminal":
      return (
        typeof value.executorID === "string" &&
        typeof value.directory === "string" &&
        (value.terminalID === undefined || typeof value.terminalID === "string")
      )
    default:
      return false
  }
}
