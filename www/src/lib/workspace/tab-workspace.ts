import type { ReplyTarget } from "./types"
import type { QueryClient } from "@tanstack/react-query"
import {
  Actions,
  DockLocation,
  Model,
  TabSetNode,
  type TabNode,
  type IGlobalAttributes,
  type IJsonTabNode,
} from "flexlayout-react"
import { atom, type ReadableAtom, type WritableAtom } from "nanostores"
import { getDraft, setDraft } from "../drafts"
import { checkAttachmentBudget, getImageBytes } from "../attachments"
import { i18n } from "../../i18n"
import { ConversationSync } from "../api/conversation-sync"
import {
  ErrorCodeConversationNotFound,
  type ExecutorDetails,
  type ConversationID,
  type FileLocation,
  type GitFileChange,
  type ReferenceContent,
  type ImageContent,
  type Content,
  type SessionID,
  type TerminalItem,
} from "../api/protocol.gen"
import type { ServerConnection } from "../api/server-connection"
import {
  conversationOptions,
  getCachedConversationListEntry,
} from "../query/conversation"
import { getRpcErrorMessage, RpcError } from "../rpc-error"
import { executorListOptions } from "../query/executor"
import { getSessionName } from "../session-tree"
import { getWorkspaceActionExecutors } from "../work-location"
import { createTimeOrderedUUID } from "../utils"
import {
  getSideConversationQuestionPreview,
  getSideConversationTitle,
  sideConversationInstruction,
} from "./side-conversation"
import { FileDocument } from "./file-document"
import { BrowserSession } from "./browser-session"
import { RemoteDesktopSession } from "./remote-desktop-session"
import { TerminalSession } from "./terminal-session"
import type {
  SavedConversationWorkspace,
  SplitDirection,
  TabWorkspaceTab,
} from "./types"

type SubAgentTab = Extract<TabWorkspaceTab, { kind: "sub-agent" }>
type SideConversationTab = Extract<
  TabWorkspaceTab,
  { kind: "side-conversation" }
>
type TerminalTab = Extract<TabWorkspaceTab, { kind: "terminal" }>

// 子 Agent 或旁支标签页的同步：stop 是运行中的停止函数，
// stopWatchingEnd 取消旁支结束的监听（子 Agent 标签页没有监听）。
interface ConversationTabSync {
  sync: ConversationSync
  stop?: () => void
  stopWatchingEnd: () => void
}

// 终端标签页正在运行的终端：stopListening 取消标题变化的订阅
interface TerminalTabSession {
  session: TerminalSession
  stopListening: () => void
}

// 区域最小 220×140；标签页不能改名、浮出、弹出窗口；标签页外面那层容器不滚动，滚动只在消息区和终端里。
const layoutGlobalSettings: IGlobalAttributes = {
  tabSetMinWidth: 220,
  tabSetMinHeight: 140,
  tabSetEnableDeleteWhenEmpty: true,
  tabEnableRename: false,
  tabEnableFloat: false,
  tabEnablePopout: false,
  tabEnableScrollbars: false,
}

// TabWorkspace 持有一条对话的标签页布局和全部标签页的运行对象：主对话、子 Agent、旁支和终端。
// 主对话标签页显示工作区持有的根 Session 同步；暂停时只停对话订阅，释放时关闭标签页的运行对象。
export class TabWorkspace {
  readonly conversationID: ConversationID
  // flexlayout 的布局；布局操作在这个 Model 上原地进行
  readonly $layout: ReadableAtom<Model>
  readonly $tabs: ReadableAtom<Record<string, TabWorkspaceTab>>
  // 当前区域里选中的标签页
  readonly $selectedTabID: ReadableAtom<string>
  // 最近选中的主对话、子 Agent 或旁支标签页，右栏用；它被关掉后为空
  readonly $lastConversationTabID: ReadableAtom<string>
  // 各终端标签页的标题（标签页 ID → 标题）：shell 设的标题或「Executor 目录名」，重名的从第二个起加「 (n)」
  readonly $terminalTitles: ReadableAtom<Record<string, string>>
  readonly $browserTitles = atom<Record<string, string>>({})
  // 布局或标签页每变化一次加一，ConversationWorkspaces 据此保存
  readonly $layoutRevision: ReadableAtom<number>
  private readonly connection: ServerConnection
  private readonly queryClient: QueryClient
  // serve 上运行中的终端列表；未知时为 undefined
  private readonly runningTerminals: ReadableAtom<TerminalItem[] | undefined>
  private readonly notifyInfo: (message: string) => void
  private readonly model: Model
  private readonly tabs: WritableAtom<Record<string, TabWorkspaceTab>>
  private readonly selectedTabID: WritableAtom<string>
  private readonly lastConversationTabID: WritableAtom<string>
  private readonly terminalTitles: WritableAtom<Record<string, string>>
  private readonly layoutRevision: WritableAtom<number>
  // 根 Session 的同步，独占这条对话的标题和 Session 运行信息的订阅
  private inputTabID = ""
  private readonly rootSync: ConversationSync
  private stopRootSync: (() => void) | undefined
  // 子 Agent 和旁支标签页的同步
  private readonly conversationSyncs = new Map<string, ConversationTabSync>()
  private readonly browserSessions = new Map<
    string,
    { session: BrowserSession; stopListening: () => void }
  >()
  private readonly terminalSessions = new Map<string, TerminalTabSession>()
  private readonly desktopSessions = new Map<string, RemoteDesktopSession>()
  // 进行中的 terminal/open 数量，标签页在等待期间被关掉的也算：回复到达前终端还没有对应的标签页，列表里的它会被误认为没有标签页
  readonly $pendingClose = atom<string | undefined>()
  private readonly fileDocuments = new Map<string, FileDocument>()
  private openingTerminals = 0
  // 标签页已关掉、terminal/close 还在进行的终端：运行列表里的它们不加回成标签页，请求结束就移出，让运行列表决定要不要回来
  private readonly closingTerminals = new Set<TerminalSession>()
  private stopWatchingRunningTerminals: () => void = () => {}
  private isReleased = false

  // 开始根 Session 的同步，再按保存的布局还原：子 Agent 和旁支标签页重新订阅；没有可用的保存内容，或保存的布局里没有主对话时补上主对话。
  // notifyInfo 在旁支已经不存在、标签页被去掉时给用户一条提示
  constructor(
    conversationID: ConversationID,
    connection: ServerConnection,
    queryClient: QueryClient,
    runningTerminals: ReadableAtom<TerminalItem[] | undefined>,
    saved: SavedConversationWorkspace | undefined,
    notifyInfo: (message: string) => void
  ) {
    this.conversationID = conversationID
    this.connection = connection
    this.queryClient = queryClient
    this.runningTerminals = runningTerminals
    this.notifyInfo = notifyInfo
    // 1. 开始根 Session 的同步。
    this.rootSync = new ConversationSync(
      connection,
      queryClient,
      conversationID
    )
    this.stopRootSync = this.rootSync.run()
    // 2. 还原保存的布局和标签页。
    const restored = saved && restoreLayout(saved)
    this.model = restored?.model ?? createLayoutModel()
    this.$layout = atom(this.model)
    this.tabs = atom(restored?.tabs ?? {})
    this.$tabs = this.tabs
    this.selectedTabID = atom("")
    this.$selectedTabID = this.selectedTabID
    this.lastConversationTabID = atom("")
    this.$lastConversationTabID = this.lastConversationTabID
    this.terminalTitles = atom({})
    this.$terminalTitles = this.terminalTitles
    this.layoutRevision = atom(0)
    this.$layoutRevision = this.layoutRevision
    // 3. 子 Agent 和旁支标签页重新订阅，旁支已经不存在时由监听去掉标签页；终端标签页按保存的终端 ID 接回原来的终端，没有 ID 的恢复成已结束。
    for (const [tabID, tab] of Object.entries(this.tabs.get())) {
      if (tab.kind === "terminal" && !tab.terminalID)
        this.createTerminalSession(tabID, tab).markExited(
          i18n.t("workspace.terminal.endedWhenRestored")
        )
      else if (tab.kind === "terminal") this.startTerminalTab(tabID, tab)
      else if (tab.kind === "browser") this.createBrowserSession(tabID, tab)
      else if (tab.kind === "desktop") this.createDesktopSession(tabID, tab)
      else if (tab.kind === "file")
        this.fileDocuments.set(
          tabID,
          new FileDocument(tab.location, this.connection, this.queryClient)
        )
      else if (tab.kind === "sub-agent" || tab.kind === "side-conversation")
        this.startConversationSync(tabID, tab)
    }
    // 4. 选中的不是对话时，最近的对话标签页取布局里第一个主对话、子 Agent 或旁支标签页。
    this.updateSelectedTabs()
    if (!this.lastConversationTabID.get()) {
      this.model.visitNodes((node) => {
        if (
          !this.lastConversationTabID.get() &&
          node.getType() === "tab" &&
          isConversationTab(this.tabs.get()[node.getId()])
        )
          this.lastConversationTabID.set(node.getId())
      })
    }
    // 5. 保存的布局里没有主对话（没有可用的保存内容，或旧版本关掉过）时，加进当前区域。
    if (!Object.values(this.tabs.get()).some((tab) => tab.kind === "main"))
      this.addTab({ kind: "main" })
    // 6. 本对话运行中、还没有标签页的终端加成标签页。
    this.stopWatchingRunningTerminals = this.runningTerminals.subscribe(() =>
      this.syncRunningTerminals()
    )
  }

  // 选中主对话标签页，返回它的 ID
  openMain(): string {
    const mainTabID = this.getMainTabID()
    this.selectTab(mainTabID)
    return mainTabID
  }

  // 选中已有的子 Agent 标签页，或在当前区域打开只读标签页。
  openSubAgent(sessionID: SessionID): string {
    // 1. 已经开着：选中。
    const subAgentTabID = this.findTabID(
      (tab) => tab.kind === "sub-agent" && tab.sessionID === sessionID
    )
    if (subAgentTabID) {
      this.selectTab(subAgentTabID)
      return subAgentTabID
    }
    // 2. 没开：在当前区域打开。
    return this.addTab({ kind: "sub-agent", sessionID })
  }

  // 选中已有的浏览器会话，或在指定区域打开新标签页。
  openBrowser(
    executorID: string,
    sessionName: string,
    tabSetID?: string
  ): string {
    // 1. 按执行器和会话名查找已打开的标签页。
    const tabID = this.findTabID(
      (tab) =>
        tab.kind === "browser" &&
        tab.executorID === executorID &&
        tab.sessionName === sessionName
    )
    if (tabID) {
      this.selectTab(tabID)
      return tabID
    }
    // 2. 新标签页只记录接入位置。
    return this.addTab({ kind: "browser", executorID, sessionName }, tabSetID)
  }

  // 选中已有的桌面标签页，或在指定区域打开新标签页。
  openDesktop(executorID: string, tabSetID?: string): string {
    // 1. 按执行器查找已打开的标签页。
    const tabID = this.findTabID(
      (tab) => tab.kind === "desktop" && tab.executorID === executorID
    )
    if (tabID) {
      this.selectTab(tabID)
      return tabID
    }
    // 2. 没开：在指定区域打开。
    return this.addTab({ kind: "desktop", executorID }, tabSetID)
  }

  // 在当前对话复用浏览器标签或打开默认会话，再交付本次链接。
  openBrowserLink(executorID: string, url: string): void {
    // 1. 已打开的浏览器优先选用正在显示的接入。
    const sessions = [...this.browserSessions]
    const existing =
      sessions.find(
        ([, { session }]) => session.$phase.get() === "connected"
      ) ?? sessions[0]
    if (existing) {
      this.selectTab(existing[0])
      existing[1].session.openLink(url)
      return
    }
    // 2. 新标签页等待面板可见后处理地址。
    const id = this.openBrowser(executorID, this.getDefaultBrowserSessionName())
    this.getBrowserSession(id)?.openLink(url)
  }

  // 按对话 ID 的末尾生成执行器使用的默认浏览器名。
  getDefaultBrowserSessionName(): string {
    // 1. 去掉连字符，使用末尾 12 位。
    return `ov-${this.conversationID.replaceAll("-", "").slice(-12)}`
  }

  // 在指定区域新开终端，选取当前对话可用且支持终端的执行器。
  async openTerminal(
    tabSetID?: string,
    location: DockLocation = DockLocation.CENTER
  ): Promise<string> {
    const terminal = await this.getTerminalLocation()
    if (!terminal) return ""
    const { executorID, directory } = terminal
    return this.addTab(
      { kind: "terminal", executorID, directory },
      tabSetID,
      location
    )
  }

  // 在桌面所属执行器开终端，只为这次打开预填安装命令。
  openDesktopInstallTerminal(executorID: string, command: string): string {
    // 1. 由 serve 选定执行器的默认目录；命令不记入布局。
    const tabID = this.addTab({ kind: "terminal", executorID, directory: "" })
    this.terminalSessions.get(tabID)?.session.prefill(command)
    return tabID
  }

  // 临时分叉本对话，写入旁支说明，有问题时提交，再在当前区域打开旁支标签页并返回它的 ID。
  // 任何一步失败都抛错、不开标签页
  async openSideConversation(question: string): Promise<string> {
    // 1. 按本对话现在的 Executor 设置临时分叉。
    const { conversation: sourceConversation } =
      await this.queryClient.fetchQuery(
        conversationOptions(this.connection, this.conversationID)
      )
    const { conversation: sideConversation } = await this.connection.call(
      "conversation/fork",
      {
        conversation_id: this.conversationID,
        executor_settings: sourceConversation.executor_settings,
        ephemeral: true,
      }
    )
    // 2. 写入旁支说明，它所在的那一轮就是旁支开始显示的位置。
    const boundaryItemID = createTimeOrderedUUID()
    await this.connection.call("conversation/appendContextItems", {
      conversation_id: sideConversation.id,
      items: [
        {
          id: boundaryItemID,
          turn_id: "",
          kind: "client_instruction",
          client_instruction: { text: sideConversationInstruction },
        },
      ],
    })
    // 3. 有问题时提交，说明会和它一起写进第一轮。
    const questionText = question.trim()
    if (questionText)
      await this.connection.call("conversation/submitInput", {
        conversation_id: sideConversation.id,
        content: [{ kind: "text", text: { text: questionText } }],
      })
    // 4. 在当前区域打开旁支标签页。
    return this.addTab({
      kind: "side-conversation",
      conversationID: sideConversation.id,
      boundaryItemID,
      question: getSideConversationQuestionPreview(question),
    })
  }

  // 重新启动已结束的终端标签页：在原来的 Executor 和目录打开新的终端
  restartTerminal(tabID: string): void {
    const running = this.terminalSessions.get(tabID)
    if (running) this.trackTerminalOpen(running.session.restart())
  }

  // 重置运行中的终端标签页：清掉保留的输出，接入这个终端的所有客户端一起清屏；失败时提示原因
  resetTerminal(tabID: string): void {
    void this.terminalSessions
      .get(tabID)
      ?.session.reset()
      .catch((error: unknown) =>
        this.notifyInfo(getRpcErrorMessage(error, i18n.t))
      )
  }

  // 重新开始标签页的同步，同步失败后重试用（主对话重试的是根 Session 的同步）；终端标签页和已关掉的标签页不处理
  restartConversationSync(tabID: string): void {
    if (!this.stopRootSync) return
    if (this.tabs.get()[tabID]?.kind === "main") {
      this.stopRootSync()
      this.stopRootSync = this.rootSync.run()
      return
    }
    const running = this.conversationSyncs.get(tabID)
    if (!running) return
    running.stop?.()
    running.stop = running.sync.run()
  }

  // 选中标签页，并让它所在的区域成为当前区域
  selectTab(tabID: string): void {
    // 1. 标签页已被关掉：不处理。
    if (!this.tabs.get()[tabID]) return
    // 2. 标签页在别的区域时先还原最大化的区域，否则选中的标签页被藏在后面；选中后更新当前选中的标签页并保存。
    this.restoreMaximizedAreaExcept(
      this.model.getNodeById(tabID)?.getParent()?.getId()
    )
    this.model.doAction(Actions.selectTab(tabID))
    this.handleLayoutChanged()
  }

  // 在指定区域的右边或下边分出一个新区域，里面开一个新终端
  split(tabSetID: string, direction: SplitDirection): Promise<string> {
    return this.openTerminal(tabSetID, DockLocation[direction])
  }

  // 返回区域菜单里最大化一项的动作：区域已经最大化时是还原；工作区只有一个区域时没有这一项
  getAreaMaximizeAction(tabSetID: string): "maximize" | "restore" | undefined {
    // 1. 已经最大化的区域总能还原。
    const tabSet = this.model.getNodeById(tabSetID)
    if (!(tabSet instanceof TabSetNode)) return undefined
    if (tabSet.isMaximized()) return "restore"
    // 2. 其余区域要有别的区域一起才有最大化的意义。
    let areaCount = 0
    this.model.visitNodes((node) => {
      if (node.getType() === "tabset") areaCount++
    })
    return areaCount > 1 ? "maximize" : undefined
  }

  // 最大化指定的区域，已经最大化时还原
  toggleMaximize(tabSetID: string): void {
    this.model.doAction(Actions.maximizeToggle(tabSetID))
    this.handleLayoutChanged()
  }

  // 打开或选中同一个来源的文件/改动；不从当前焦点补位置。
  openFile(location: FileLocation, change?: GitFileChange): string {
    const kind = change ? "diff" : "file"
    const existing = this.findTabID(
      (tab) =>
        tab.kind === kind &&
        tab.location.conversation_id === location.conversation_id &&
        tab.location.session_id === location.session_id &&
        (tab.location.executor_id ?? "") === (location.executor_id ?? "") &&
        tab.location.path === location.path
    )
    if (existing) {
      if (change) {
        this.tabs.set({
          ...this.tabs.get(),
          [existing]: { kind: "diff", location, change },
        })
      }
      this.selectTab(existing)
      return existing
    }
    return this.addTab(
      change ? { kind: "diff", location, change } : { kind: "file", location }
    )
  }
  // 将引用和可选截图加入最近使用的输入框或指定的根草稿，切回该标签。
  addReferences(
    refs: ReferenceContent[],
    screenshot?: ImageContent,
    draftTarget: "recent" | "root" = "recent"
  ): boolean {
    // 1. 主对话与旁支各自持有一份草稿。
    const tab =
      draftTarget === "recent" ? this.tabs.get()[this.inputTabID] : undefined
    const id =
      tab?.kind === "side-conversation"
        ? tab.conversationID
        : this.conversationID
    const server = this.connection.getServerID()
    const content = getDraft(server, id).content
    const parts: Content[] = refs.map((reference) => ({
      kind: "reference",
      reference,
    }))
    // 2. 图片与已有附件共用容量，引用与图片按提交顺序一次写入。
    if (screenshot) {
      const sizes = content.flatMap((part) =>
        part.image ? [getImageBytes(part.image.data_url)] : []
      )
      if (
        !checkAttachmentBudget(sizes, [getImageBytes(screenshot.data_url)]).ok
      )
        return false
      parts.push({ kind: "image", image: screenshot })
    }
    setDraft(server, id, { content: [...content, ...parts] })
    const target = tab
      ? this.inputTabID
      : this.findTabID((t) => t.kind === "main")
    if (target) this.selectTab(target)
    return true
  }

  openReplyAt(
    conversationID: string,
    sessionID: string,
    itemID: string,
    excerpt: string
  ) {
    let id: string | undefined
    if (conversationID === this.conversationID) {
      id =
        sessionID === this.rootSync.$rootSessionID.get()
          ? this.openMain()
          : this.openSubAgent(sessionID)
    } else {
      id = this.findTabID(
        (tab) =>
          tab.kind === "side-conversation" &&
          tab.conversationID === conversationID
      )
      if (id) this.selectTab(id)
    }
    if (id) this.getReplyTarget(id).set({ itemID, excerpt })
  }
  // 定位请求只活在目标标签中，不随工作区布局保存。
  getReplyTarget(tabID: string): WritableAtom<ReplyTarget | undefined> {
    const tab = this.model.getNodeById(tabID) as TabNode
    return (tab.getExtraData().replyTarget ??= atom<ReplyTarget | undefined>())
  }
  openFileAt(
    location: FileLocation,
    line?: number,
    column?: number,
    endLine?: number
  ) {
    const id = this.openFile(location)
    if (line)
      this.fileDocuments.get(id)?.$position.set({ line, column, endLine })
  }
  getFileDocument(tabID: string) {
    return this.fileDocuments.get(tabID)
  }
  // 放弃草稿前保留整组标签，包括将要一起关闭的旁支。
  async closeTab(tabID: string, discard = false): Promise<void> {
    const tab = this.tabs.get()[tabID]
    if (!tab || tab.kind === "main") return
    const related =
      tab.kind === "side-conversation"
        ? Object.entries(this.tabs.get())
            .filter(
              ([, t]) =>
                (t.kind === "file" || t.kind === "diff") &&
                t.location.conversation_id === tab.conversationID
            )
            .map(([id]) => id)
        : []
    const ids = [...related, tabID]
    if (
      !discard &&
      ids.some((id) => this.fileDocuments.get(id)?.$dirty.get())
    ) {
      this.$pendingClose.set(tabID)
      return
    }
    this.$pendingClose.set(undefined)
    for (const id of ids) this.model.doAction(Actions.deleteTab(id))
    this.handleLayoutChanged()
  }
  // 返回根 Session 的同步
  getRootSync(): ConversationSync {
    return this.rootSync
  }

  // 返回区域里选中的标签页；区域不存在或没有标签页时返回 undefined
  getAreaSelectedTabID(tabSetID: string): string | undefined {
    const tabSet = this.model.getNodeById(tabSetID)
    return tabSet instanceof TabSetNode
      ? tabSet.getSelectedNode()?.getId()
      : undefined
  }

  // 返回主对话、子 Agent 或旁支标签页的同步（主对话是根 Session 的同步）；终端标签页和已关掉的标签页没有
  getConversationSync(tabID: string): ConversationSync | undefined {
    if (this.tabs.get()[tabID]?.kind === "main") return this.rootSync
    return this.conversationSyncs.get(tabID)?.sync
  }

  // 返回浏览器标签页的接入对象。
  getBrowserSession(tabID: string): BrowserSession | undefined {
    // 1. 已关闭的标签页没有接入对象。
    return this.browserSessions.get(tabID)?.session
  }

  // 返回桌面标签页的接入对象；已关闭的标签页没有
  getRemoteDesktopSession(tabID: string): RemoteDesktopSession | undefined {
    return this.desktopSessions.get(tabID)
  }

  // 返回终端标签页的终端；其他标签页和已关掉的标签页没有
  getTerminalSession(tabID: string): TerminalSession | undefined {
    return this.terminalSessions.get(tabID)?.session
  }

  // 这个标签页能关掉吗？主对话标签页不能
  isTabClosable(tabID: string): boolean {
    return this.model.getNodeById(tabID)?.isCloseable() ?? false
  }

  // 返回对话标题：顶栏和主对话标签页共用
  getConversationTitle(): string {
    // 1. 先取同步到的标题，再取对话列表缓存；都没有时，首次同步完成前显示加载中，之后显示未命名。
    return (
      this.rootSync.$title.get() ||
      getCachedConversationListEntry(
        this.queryClient,
        this.rootSync.serverID,
        this.conversationID
      )?.conversation.title ||
      i18n.t(
        this.rootSync.hasInitialData()
          ? "conversationList.untitled"
          : "common.loading"
      )
    )
  }

  // 返回标签页上显示的标题
  getTabTitle(tabID: string): string {
    // 1. 主对话取对话标题；子 Agent 取它的名字；旁支和终端按各自的信息组成标题。
    const tab = this.tabs.get()[tabID]
    switch (tab?.kind) {
      case "main":
        return this.getConversationTitle()
      case "sub-agent": {
        const info = this.rootSync.$sessions.get()[tab.sessionID]
        return info
          ? getSessionName(info, i18n.t("conversation.session.root"))
          : i18n.t("common.loading")
      }
      case "side-conversation":
        return getSideConversationTitle(tab.question)
      case "file":
      case "diff": {
        // 与其他文件同名时，从文件名向上补目录，直到能区分；根目录用 ./。
        const path = tab.location.path
        const peers = Object.values(this.tabs.get()).flatMap((other) =>
          (other.kind === "file" || other.kind === "diff") &&
          other.location.path !== path
            ? [other.location.path]
            : []
        )
        const parts = path.split("/")
        let title = parts.pop()!
        while (
          peers.some((other) => other === title || other.endsWith("/" + title))
        ) {
          if (!parts.length) return "./" + title
          title = parts.pop() + "/" + title
        }
        return title
      }
      case "browser":
        return (
          this.$browserTitles.get()[tabID] || i18n.t("workspace.browser.title")
        )
      case "desktop":
        return i18n.t("workspace.desktop.title")
      case "terminal":
        return (
          this.terminalTitles.get()[tabID] ??
          this.terminalSessions.get(tabID)?.session.getSnapshot().title ??
          ""
        )
      default:
        return ""
    }
  }

  // 返回不在对话工作位置上的标签页的执行器后缀。
  getTabExecutorSuffix(tabID: string, defaultExecutorID?: string): string {
    const tab = this.tabs.get()[tabID]
    const executorID =
      tab?.kind === "file" || tab?.kind === "diff"
        ? tab.location.executor_id
        : tab && "executorID" in tab
          ? tab.executorID
          : undefined
    return executorID && defaultExecutorID && executorID !== defaultExecutorID
      ? `@${executorID}`
      : ""
  }

  // 还开着旁支或没结束的终端吗？有的话离开这条对话后工作区要留在后台；从保存的布局恢复出来、已结束的终端不算
  hasBackgroundWork(): boolean {
    return Object.entries(this.tabs.get()).some(
      ([tabID, tab]) =>
        !!this.fileDocuments.get(tabID)?.$dirty.get() ||
        tab.kind === "side-conversation" ||
        (tab.kind === "terminal" &&
          this.terminalSessions.get(tabID)?.session.getSnapshot().phase !==
            "exited")
    )
  }

  // 返回现在的布局和标签页，usedAt 是此刻
  toSaved(): SavedConversationWorkspace {
    return {
      layout: this.model.toJson(),
      tabs: this.tabs.get(),
      usedAt: Date.now(),
    }
  }

  // 暂停对话订阅，保留同步数据、布局和标签页运行对象。
  pause(): void {
    // 1. 停止子会话和根会话订阅，保留原来的同步对象。
    for (const followed of this.conversationSyncs.values()) {
      followed.stop?.()
      followed.stop = undefined
    }
    this.stopRootSync?.()
    this.stopRootSync = undefined
  }

  // 恢复对话订阅，从上次同步的位置补齐消息。
  resume(): void {
    // 1. 先恢复根会话，再恢复各子会话。
    if (this.isReleased || this.stopRootSync) return
    this.stopRootSync = this.rootSync.run()
    for (const followed of this.conversationSyncs.values())
      followed.stop = followed.sync.run()
  }

  // 释放工作区和标签页的运行对象，保留布局；连接停止时只释放浏览器端。
  release(mode: "close-tabs" | "browser-only" = "close-tabs"): void {
    // 1. 停掉根 Session 的同步和运行中终端列表的订阅。
    this.isReleased = true
    this.stopWatchingRunningTerminals()
    this.stopRootSync?.()
    this.stopRootSync = undefined
    // 2. 释放各标签页的运行对象。
    for (const tabID of Object.keys(this.tabs.get()))
      this.releaseTab(tabID, mode)
  }

  // flexlayout 的 onModelChange：释放被关掉或拖走的标签页，更新选中的标签页并通知保存
  handleLayoutChanged(): void {
    // 1. 布局里已经没有的标签页：释放它们的运行对象。
    const tabs = { ...this.tabs.get() }
    const removedTabIDs = Object.keys(tabs).filter(
      (tabID) => !this.model.getNodeById(tabID)
    )
    for (const tabID of removedTabIDs) {
      this.releaseTab(tabID)
      delete tabs[tabID]
    }
    if (removedTabIDs.length > 0) this.tabs.set(tabs)
    // 2. 更新选中的标签页和终端标题，通知保存。
    this.updateSelectedTabs()
    this.updateTerminalTitles()
    this.layoutRevision.set(this.layoutRevision.get() + 1)
  }

  // 登记并订阅新标签页，加进指定区域（默认当前区域）并选中（isSelected 为 false 时不选中，也不还原最大化的区域），返回标签页 ID
  private addTab(
    tab: TabWorkspaceTab,
    tabSetID?: string,
    location: DockLocation = DockLocation.CENTER,
    isSelected = true
  ): string {
    // 1. 子 Agent 和旁支标签页先开始订阅、终端标签页先开始打开或接回终端，再登记标签页；主对话显示根 Session 的同步，不另订阅。
    if (this.isReleased) return ""
    const tabID = createTabID()
    if (tab.kind === "terminal") this.startTerminalTab(tabID, tab)
    else if (tab.kind === "browser") this.createBrowserSession(tabID, tab)
    else if (tab.kind === "desktop") this.createDesktopSession(tabID, tab)
    else if (tab.kind === "file")
      this.fileDocuments.set(
        tabID,
        new FileDocument(tab.location, this.connection, this.queryClient)
      )
    else if (tab.kind === "sub-agent" || tab.kind === "side-conversation")
      this.startConversationSync(tabID, tab)
    this.tabs.set({ ...this.tabs.get(), [tabID]: tab })
    // 2. 新标签页不在最大化的区域里（别的区域，或者分栏出来的新区域）时先还原最大化的区域；加进布局并选中。
    const tabJson: IJsonTabNode = {
      type: "tab",
      id: tabID,
      name: this.getTabTitle(tabID),
      component: tab.kind,
      enableClose: tab.kind !== "main",
    }
    const targetTabSetID = this.getTabSetID(tabSetID)
    if (isSelected)
      this.restoreMaximizedAreaExcept(
        location === DockLocation.CENTER ? targetTabSetID : undefined
      )
    this.model.doAction(
      Actions.addTab(tabJson, targetTabSetID, location, -1, isSelected)
    )
    this.handleLayoutChanged()
    return tabID
  }

  // 返回主对话标签页的 ID；它不能被关掉，构造时已经保证有
  private getMainTabID(): string {
    const mainTabID = this.findTabID((tab) => tab.kind === "main")
    if (!mainTabID) throw new Error("tab workspace has no main tab")
    return mainTabID
  }

  // 返回主对话标签页所在区域的 ID
  private getMainTabSetID(): string {
    return this.model.getNodeById(this.getMainTabID())!.getParent()!.getId()
  }

  // 返回第一个满足条件的标签页的 ID；没有时返回 undefined
  private findTabID(
    isMatch: (tab: TabWorkspaceTab) => boolean
  ): string | undefined {
    return Object.entries(this.tabs.get()).find(([, tab]) => isMatch(tab))?.[0]
  }

  // 有最大化的区域、而且它不是 visibleTabSetID 时，还原它，别的区域才看得到
  private restoreMaximizedAreaExcept(visibleTabSetID?: string): void {
    const maximized = this.model.getMaximizedTabset()
    if (!maximized || maximized.getId() === visibleTabSetID) return
    this.model.doAction(Actions.maximizeToggle(maximized.getId()))
  }

  // 返回指定的区域；没指定时是当前区域，没有当前区域时是第一个区域
  private getTabSetID(tabSetID?: string): string {
    if (tabSetID) return tabSetID
    const tabSet = this.model.getActiveTabset() ?? this.model.getFirstTabSet()
    if (!tabSet) throw new Error("tab workspace layout has no tab set")
    return tabSet.getId()
  }

  // 开始子 Agent 或旁支标签页的同步：子 Agent 只订阅自己 Session 的内容，对话状态用根 Session 的同步；
  // 旁支是另一条对话，自己订阅全部，同步报对话不存在时去掉这个标签页
  private startConversationSync(
    tabID: string,
    tab: SubAgentTab | SideConversationTab
  ): void {
    const sync =
      tab.kind === "sub-agent"
        ? new ConversationSync(
            this.connection,
            this.queryClient,
            this.conversationID,
            tab.sessionID,
            this.rootSync
          )
        : new ConversationSync(
            this.connection,
            this.queryClient,
            tab.conversationID
          )
    const stopWatchingEnd =
      tab.kind === "side-conversation"
        ? sync.$syncError.listen((error) => {
            if (
              error instanceof RpcError &&
              error.code === ErrorCodeConversationNotFound
            )
              this.handleSideConversationEnded(tabID)
          })
        : () => {}
    this.conversationSyncs.set(tabID, {
      sync,
      stop: this.stopRootSync ? sync.run() : undefined,
      stopWatchingEnd,
    })
  }

  // 停掉子 Agent 或旁支标签页的同步
  private stopConversationSync(tabID: string): void {
    const running = this.conversationSyncs.get(tabID)
    if (!running) return
    running.stopWatchingEnd()
    running.stop?.()
    this.conversationSyncs.delete(tabID)
  }

  // 释放标签页的运行对象；关闭标签页时也结束 serve 上的旁支 Turn 或终端。
  private releaseTab(
    tabID: string,
    mode: "close-tabs" | "browser-only" = "close-tabs"
  ): void {
    // 1. 停掉对话同步；关闭标签页时先中断正在运行的旁支。
    if (mode === "close-tabs") this.interruptRunningSideConversation(tabID)
    this.fileDocuments.delete(tabID)
    this.stopConversationSync(tabID)
    // 2. 断开浏览器接入，保留共享会话。
    const browser = this.browserSessions.get(tabID)
    if (browser) {
      browser.stopListening()
      browser.session.dispose()
      this.browserSessions.delete(tabID)
      const titles = { ...this.$browserTitles.get() }
      delete titles[tabID]
      this.$browserTitles.set(titles)
    }
    this.desktopSessions.get(tabID)?.dispose()
    this.desktopSessions.delete(tabID)
    // 3. 取消终端标题订阅，再释放浏览器端终端或关闭 serve 上的终端。
    const running = this.terminalSessions.get(tabID)
    if (!running) return
    running.stopListening()
    this.terminalSessions.delete(tabID)
    if (mode === "browser-only") {
      running.session.release()
      return
    }
    this.closingTerminals.add(running.session)
    void running.session
      .close()
      .finally(() => this.closingTerminals.delete(running.session))
  }

  // 旁支标签页被关掉时，旁支的主 Session 还有活动 Turn 就先中断它；中断失败不处理
  private interruptRunningSideConversation(tabID: string): void {
    // 1. 只处理旁支，而且主 Session 有活动 Turn 才中断。
    const tab = this.tabs.get()[tabID]
    const sync = this.conversationSyncs.get(tabID)?.sync
    if (tab?.kind !== "side-conversation" || !sync) return
    const isRunning = Object.values(sync.$sessions.get()).some(
      (info) => !info.session.parent_session_id && !!info.active_turn_id
    )
    if (!isRunning) return
    // 2. 先发出中断，退订在它之后。
    void this.connection
      .call("conversation/interruptTurn", {
        conversation_id: tab.conversationID,
      })
      .catch(() => undefined)
  }

  // 旁支已经不存在（被 serve 丢弃，或 serve 重启过）：去掉它的标签页并提示一次
  private handleSideConversationEnded(tabID: string): void {
    if (!this.tabs.get()[tabID]) return
    void this.closeTab(tabID)
    this.notifyInfo(i18n.t("workspace.sideConversationEnded"))
  }

  // 为新建和恢复的浏览器标签页登记接入对象。
  private createBrowserSession(
    tabID: string,
    tab: Extract<TabWorkspaceTab, { kind: "browser" }>
  ): void {
    // 1. 面板首次可见时再查询目标执行器。
    const session = new BrowserSession(
      this.connection,
      this.conversationID,
      tab.executorID,
      tab.sessionName
    )
    const stopListening = session.$tabs.listen((pages) => {
      const page = pages.find(({ active }) => active)
      if (!page) return
      const title = page.title.trim() || getBrowserHostname(page.url)
      const titles = this.$browserTitles.get()
      if ((titles[tabID] ?? "") !== title)
        this.$browserTitles.set({ ...titles, [tabID]: title })
    })
    this.browserSessions.set(tabID, { session, stopListening })
  }

  // 为新建和恢复的桌面标签页登记接入对象，面板首次可见时才连接。
  private createDesktopSession(
    tabID: string,
    tab: Extract<TabWorkspaceTab, { kind: "desktop" }>
  ): void {
    this.desktopSessions.set(
      tabID,
      new RemoteDesktopSession(this.connection, tab.executorID)
    )
  }

  // 创建终端标签页的终端（还没有向 serve 打开或接入），标题变化时更新终端标题，终端 ID 变化时保存
  private createTerminalSession(
    tabID: string,
    tab: TerminalTab
  ): TerminalSession {
    const session = new TerminalSession(
      this.connection,
      this.conversationID,
      tab.executorID,
      tab.directory
    )
    this.terminalSessions.set(tabID, {
      session,
      stopListening: session.subscribe(() => {
        this.saveTerminalID(tabID, session)
        this.updateTerminalTitles()
      }),
    })
    return session
  }

  // 开始终端标签页的终端：标签页有终端 ID 时接回 serve 上的终端，否则向 serve 打开新终端
  private startTerminalTab(tabID: string, tab: TerminalTab): void {
    const session = this.createTerminalSession(tabID, tab)
    if (tab.terminalID) session.resume(tab.terminalID)
    else this.trackTerminalOpen(session.start())
  }

  // 记下一个 terminal/open 在进行；处理完后重新同步运行中的终端
  private trackTerminalOpen(opening: Promise<void>): void {
    this.openingTerminals++
    void opening.finally(() => {
      this.openingTerminals--
      this.syncRunningTerminals()
    })
  }

  // 终端打开成功或重新启动后，把新的终端 ID 写进标签页并通知保存
  private saveTerminalID(tabID: string, session: TerminalSession): void {
    const tab = this.tabs.get()[tabID]
    const terminalID = session.getTerminalID()
    if (
      tab?.kind !== "terminal" ||
      !terminalID ||
      tab.terminalID === terminalID
    )
      return
    this.tabs.set({ ...this.tabs.get(), [tabID]: { ...tab, terminalID } })
    this.layoutRevision.set(this.layoutRevision.get() + 1)
  }

  // 把本对话运行中、还没有标签页的终端加成标签页并接入，加在主对话所在的区域，不抢当前选中；
  // 还有终端在 opening 时跳过：terminal/open 的回复可能比列表晚到，这时它还没有标签页，打开完成后重新执行
  private syncRunningTerminals(): void {
    // 1. 列表未知、工作区已释放或有终端在打开时不动标签页。
    const terminals = this.runningTerminals.get()
    if (this.isReleased || !terminals || this.openingTerminals > 0) return
    // 2. 本对话的终端，没有标签页、也不在关闭中的，加成标签页。
    const knownTerminalIDs = new Set<string>()
    for (const { session } of this.terminalSessions.values())
      knownTerminalIDs.add(session.getTerminalID())
    for (const session of this.closingTerminals)
      knownTerminalIDs.add(session.getTerminalID())
    for (const item of terminals) {
      if (
        item.conversation_id !== this.conversationID ||
        knownTerminalIDs.has(item.terminal_id)
      )
        continue
      this.addTab(
        {
          kind: "terminal",
          executorID: item.executor_id,
          directory: item.directory,
          terminalID: item.terminal_id,
        },
        this.getMainTabSetID(),
        DockLocation.CENTER,
        false
      )
    }
  }

  // 返回新终端的位置；执行器或对话尚不可读时不打开。
  private async getTerminalLocation(): Promise<
    | {
        executorID: string
        directory: string
      }
    | undefined
  > {
    try {
      const [{ conversation }, { executors }] = await Promise.all([
        this.queryClient.fetchQuery(
          conversationOptions(this.connection, this.conversationID)
        ),
        this.queryClient.fetchQuery(executorListOptions(this.connection)),
      ])
      const settings = conversation.executor_settings
      const { terminal } = getWorkspaceActionExecutors(settings, executors)
      if (terminal)
        return {
          executorID: terminal,
          directory: settings.workspace_directories?.[terminal] ?? "",
        }
    } catch {
      return undefined
    }
  }

  // 按布局顺序重算各终端标签页的标题，重名的从第二个起加「 (n)」
  private updateTerminalTitles(): void {
    // 1. 布局里的终端标签页，按区域顺序、区域内的标签页顺序。
    const tabIDs: string[] = []
    this.model.visitNodes((node) => {
      if (node.getType() === "tab" && this.terminalSessions.has(node.getId()))
        tabIDs.push(node.getId())
    })
    // 2. 标题没变时不通知。
    const titles = getUniqueTitles(
      tabIDs.map(
        (tabID) => this.terminalSessions.get(tabID)!.session.getSnapshot().title
      )
    )
    const next = Object.fromEntries(
      tabIDs.map((tabID, index) => [tabID, titles[index]])
    )
    const current = this.terminalTitles.get()
    const isUnchanged =
      Object.keys(next).length === Object.keys(current).length &&
      Object.entries(next).every(([tabID, title]) => current[tabID] === title)
    if (!isUnchanged) this.terminalTitles.set(next)
  }

  // 按布局更新选中的标签页和最近选中的对话标签页
  private updateSelectedTabs(): void {
    // 1. 选中的是当前区域里选中的那个标签页。
    const tabSet = this.model.getActiveTabset() ?? this.model.getFirstTabSet()
    const selectedTabID = tabSet?.getSelectedNode()?.getId() ?? ""
    this.selectedTabID.set(selectedTabID)
    // 2. 选中主对话、子 Agent 或旁支时记下；选中终端时保留，除非它已被关掉。
    const tabs = this.tabs.get()
    if (
      tabs[selectedTabID]?.kind === "main" ||
      tabs[selectedTabID]?.kind === "side-conversation"
    )
      this.inputTabID = selectedTabID
    if (isConversationTab(tabs[selectedTabID]))
      this.lastConversationTabID.set(selectedTabID)
    else if (!tabs[this.lastConversationTabID.get()])
      this.lastConversationTabID.set("")
  }
}

// 只含一个空区域的布局
function createLayoutModel(): Model {
  return Model.fromJson({
    global: layoutGlobalSettings,
    layout: { type: "row", children: [{ type: "tabset", children: [] }] },
  })
}

// 这是主对话、子 Agent 或旁支标签页吗？
function isConversationTab(tab: TabWorkspaceTab | undefined): boolean {
  return (
    tab?.kind === "main" ||
    tab?.kind === "sub-agent" ||
    tab?.kind === "side-conversation"
  )
}

// 当前工作位置排第一，其余可用桌面沿用服务端列表顺序。
export function getDesktopExecutorIDs(
  executors: Pick<ExecutorDetails, "id" | "capabilities">[],
  defaultExecutorID?: string
): string[] {
  const ids = executors
    .filter((executor) => executor.capabilities.includes("desktop"))
    .map(({ id }) => id)
  return ids.includes(defaultExecutorID ?? "")
    ? [defaultExecutorID!, ...ids.filter((id) => id !== defaultExecutorID)]
    : ids
}

function getBrowserHostname(address: string): string {
  try {
    const url = new URL(address)
    return url.protocol === "chrome:" && url.hostname === "newtab"
      ? ""
      : url.hostname
  } catch {
    return ""
  }
}

// 返回与 titles 等长的标题：第 n 个重复的标题追加「 (n)」，第一个保持原样；已经带后缀的标题也占位，结果互不相同
function getUniqueTitles(titles: string[]): string[] {
  const used = new Set<string>()
  return titles.map((title) => {
    let candidate = title
    for (let number = 2; used.has(candidate); number++)
      candidate = `${title} (${number})`
    used.add(candidate)
    return candidate
  })
}

// 创建新的标签页 ID；页面不一定在安全上下文里，不用 crypto.randomUUID
function createTabID(): string {
  return "tab-" + Math.random().toString(36).slice(2, 10)
}

// 还原保存的布局；布局读不出来或和标签页对不上时返回 undefined
function restoreLayout(
  saved: SavedConversationWorkspace
): { model: Model; tabs: Record<string, TabWorkspaceTab> } | undefined {
  // 1. 还原布局，全局设置以当前版本为准。
  let model: Model
  try {
    model = Model.fromJson({ ...saved.layout, global: layoutGlobalSettings })
  } catch {
    return undefined
  }
  if (!model.getFirstTabSet()) return undefined
  // 2. 布局里的标签页要和保存的标签页一一对应。
  const layoutTabIDs: string[] = []
  model.visitNodes((node) => {
    if (node.getType() === "tab") layoutTabIDs.push(node.getId())
  })
  const savedTabIDs = Object.keys(saved.tabs)
  if (
    layoutTabIDs.length !== savedTabIDs.length ||
    !savedTabIDs.every((tabID) => layoutTabIDs.includes(tabID))
  )
    return undefined
  // 3. 旧版本保存的布局里主对话标签页可以关，一律改成不能关。
  for (const [tabID, tab] of Object.entries(saved.tabs))
    if (tab.kind === "main")
      model.doAction(
        Actions.updateNodeAttributes(tabID, { enableClose: false })
      )
  return { model, tabs: saved.tabs }
}
