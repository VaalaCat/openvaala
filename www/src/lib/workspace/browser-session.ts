import { parseURL } from "../utils"
import { $browserStream } from "../appearance/preferences"
import type { BrowserImage } from "../api/mux"
import { atom, computed, type ReadableAtom } from "nanostores"
import type {
  AttachBrowserParams,
  BrowserElementInfo,
  BrowserRect,
  ControlBrowserParams,
  ConversationID,
  ListBrowserSessionsResult,
  ReferenceContent,
} from "../api/protocol.gen"
import type {
  GlobalServerNotification,
  ServerConnection,
} from "../api/server-connection"

export type BrowserPhase =
  "idle" | "attaching" | "connected" | "disconnected" | "ended"
export type BrowserViewport = "auto" | "desktop" | "phone" | "custom"

// 串流通知中可供切换的 Chrome 标签页。
type ChromeTab = { tabId: string; title: string; url: string; active: boolean }

// 页面坐标和地址属于收到这张图时的浏览器视口。
export type BrowserFrameViewport = {
  url: string
  width: number
  height: number
}
export type BrowserSelection =
  | { phase: "ready" | "reselect" }
  | { phase: "dragging"; x: number; y: number }
  | { phase: "confirm-area"; rect: BrowserRect }
  | { phase: "loading"; x: number; y: number; frame: BrowserFrameViewport }
  | { phase: "comment"; element: BrowserElementInfo }

// 选框与卡片共用短标题，优先显示最内层组件，没有调试信息时用标签和 ID。
export function getBrowserElementTitle(
  element: Pick<BrowserElementInfo, "component" | "selector">,
  text: string
): string {
  const { selector, component } = element
  let name = component?.split(">").at(-1)?.trim()
  if (!name) {
    // 1. 只读最后一段的标签和 ID，跳过属性值或转义中的组合符。
    let start = 0,
      end = selector.length,
      quote = "",
      attribute = false
    for (let i = 0; i < selector.length; i++) {
      const char = selector[i]
      if (char === "\\") i++
      else if (quote) {
        if (char === quote) quote = ""
      } else if (char === '"' || char === "'") quote = char
      else if (char === "[") {
        attribute = true
        end = Math.min(end, i)
      } else if (char === "]") attribute = false
      else if (char === ">" && !attribute) {
        start = i + 1
        end = selector.length
      } else if (char === "." || char === ":") end = Math.min(end, i)
    }
    name = selector.slice(start, end).trim()
  }
  // 2. 折叠空白，按 Unicode 码点保留前 16 字。
  const snippet = Array.from(text.trim().replace(/\s+/g, " "))
  if (!snippet.length) return name
  return `${name}「${snippet.slice(0, 16).join("").trimEnd()}${snippet.length > 16 ? "…" : ""}」`
}

export function getReferenceLineRange(source: ReferenceContent["source"]) {
  return source.start_line === source.end_line
    ? String(source.start_line)
    : `${source.start_line}-${source.end_line}`
}

export function getReferenceSourceTitle({ source, excerpt }: ReferenceContent) {
  if (source.kind === "browser_log") return excerpt.split(/\r?\n/, 1)[0].trim()
  if (source.browser_element)
    return getBrowserElementTitle(source.browser_element, excerpt)
  if (!source.location) return ""
  return `${source.location.path.split("/").at(-1)}:${getReferenceLineRange(source)}`
}

// 将地址栏中的域名及本机短地址补为 HTTP(S) 地址。
export function normalizeBrowserURL(address: string): string {
  // 1. 识别本机端口和未带协议的主机；其余显式协议交给地址校验。
  address = address.trim()
  if (/^:[0-9]+(?:[/?#]|$)/.test(address))
    address = `http://localhost${address}`
  else if (
    /^(?:localhost|\[[0-9a-f:.]+\]|(?:[0-9]+\.){3}[0-9]+)(?:[:/?#]|$)/i.test(
      address
    )
  )
    address = `http://${address}`
  else if (/^[^:/?#\s]+\.[^:/?#\s]+(?::[0-9]+)?(?:[/?#]|$)/.test(address))
    address = `https://${address}`
  // 2. 只提交有效的 HTTP(S) 地址，保留用户输入的路径、查询和片段。
  if (
    !/^https?:\/\//i.test(address) ||
    /\s/.test(address) ||
    !parseURL(address)?.hostname
  )
    return ""
  return address.replace(/^https?/i, (scheme) => scheme.toLowerCase())
}

// 页面地址用于比较拾取结果和生成截图说明，不带登录凭据。
function getPageURL(address: string): string {
  const url = parseURL(address)
  if (!url) return ""
  url.username = url.password = ""
  return url.href
}

// 画布收到新图或清屏通知。
export type BrowserFrame = {
  jpeg: Uint8Array<ArrayBuffer>
  viewport: BrowserFrameViewport
  pickExpired: boolean
}

// 格式化日志来源，显示短位置并保留悬停时的完整地址。
export function getBrowserLogLocation(source: ReferenceContent["source"]) {
  // 1. 分开保留完整地址和不含查询、片段的路径。
  const address = source.source_url || source.uri || ""
  const url = parseURL(address)
  const path = url ? url.pathname || "/" : address.split(/[?#]/, 1)[0]
  const suffix = source.start_line
    ? `:${source.start_line}${source.column ? `:${source.column}` : ""}`
    : ""
  return {
    label:
      (suffix ? (url?.pathname ?? path).split("/").at(-1) || path : path) +
      suffix,
    full: address + suffix,
  }
}

// BrowserLog 保存日志到达时的页面来源和正文。
export type BrowserLog = { reference: ReferenceContent; isError: boolean }

type BrowserInput = Record<string, unknown> & {
  type:
    | "input_mouse"
    | "input_keyboard"
    | "input_insert_text"
    | "input_touch"
    | "input_read_clipboard"
}

// 一个浏览器标签页持有一个执行器上的会话，面板可见时接入串流。
export class BrowserSession {
  readonly $phase = atom<BrowserPhase>("idle")
  readonly $sessions = atom<ListBrowserSessionsResult | undefined>()
  readonly $error = atom<unknown>()
  readonly $url = atom("")
  readonly $failedLink = atom<string | undefined>()
  private pendingLink?: string
  private clipboardRequested = false
  readonly $selection = atom<BrowserSelection | undefined>()
  readonly $logs = atom<BrowserLog[]>([])
  readonly $logErrorCount = computed(
    this.$logs,
    (logs) => logs.filter((log) => log.isError).length
  )
  readonly $command = atom<{ id: string; action: string } | undefined>()
  readonly $tabs = atom<ChromeTab[]>([])
  // null 表示刚请求新建的网页，undefined 表示尚未收到初始标签列表。
  private readonly addressDraft = atom<
    { tabID: string | null | undefined; value: string } | undefined
  >()
  private pendingNewTab?: ReadonlySet<string>
  readonly $addressDraft = computed(
    [this.addressDraft, this.$tabs],
    (draft, tabs) =>
      draft &&
      (draft.tabID === null ||
        draft.tabID === tabs.find((tab) => tab.active)?.tabId)
        ? draft.value
        : undefined
  )
  private readonly readOnly = atom(false)
  readonly $readOnly: ReadableAtom<boolean> = this.readOnly
  private pressedMouse?: BrowserInput
  private readonly pressedKeys = new Map<string, BrowserInput>()
  private touchInProgress = false
  private readonly connection: ServerConnection
  private readonly target: Pick<
    AttachBrowserParams,
    "conversation_id" | "executor_id" | "session_name"
  >
  private readonly stopNotifications: () => void
  private readonly stopBrowserFrames: () => void
  private readonly stopState: () => void
  private panelVisible = false
  private disposed = false
  private generation = 0
  private attachmentID?: string
  private resumeSession = false
  private frameListener?: (frame: BrowserFrame | undefined) => void

  // 登记目标会话，订阅连接、串流和页面可见性变化。
  constructor(
    connection: ServerConnection,
    conversationID: ConversationID,
    executorID: string,
    sessionName: string
  ) {
    // 1. 保存标签页指定的目标。
    this.connection = connection
    this.target = {
      conversation_id: conversationID,
      executor_id: executorID,
      session_name: sessionName,
    }
    // 2. 按连接和页面状态恢复或停止接入。
    this.stopNotifications = connection.listenServer((event) =>
      this.handleNotification(event)
    )
    this.stopBrowserFrames = connection.listenBrowserFrames(
      (attachmentID, image) => {
        if (attachmentID === this.attachmentID) this.handleBrowserFrame(image)
      }
    )
    this.stopState = connection.$state.listen(this.updateVisibility)
    if (typeof document !== "undefined")
      document.addEventListener("visibilitychange", this.updateVisibility)
  }

  // 按面板实际显示状态更新接入。
  setVisible(visible: boolean): void {
    // 1. 只处理显示状态变化。
    if (this.disposed || this.panelVisible === visible) return
    this.panelVisible = visible
    this.updateVisibility()
  }

  // 标签页所在面板和页面是否同时可见？
  private isVisible(): boolean {
    // 1. 面板显示且所在页面没有切到后台。
    return (
      this.panelVisible &&
      (typeof document === "undefined" || document.visibilityState !== "hidden")
    )
  }

  // 面板和页面都可见时发现或恢复会话，否则停止串流。
  private updateVisibility = (): void => {
    // 1. 隐藏或掉线时作废正在等待的接入。
    if (!this.isVisible()) {
      void this.detach()
      return
    }
    if (this.connection.$state.get() !== "connected") {
      this.clearAttachment()
      if (this.$phase.get() !== "ended") this.$phase.set("disconnected")
      return
    }
    // 2. 第一次显示时查列表；恢复只接回已选会话。
    if (this.pendingLink) {
      void this.listSessions().catch(() => undefined)
      return
    }
    if (this.$phase.get() === "ended") return
    if (this.resumeSession) void this.attach()
    else if (!this.$sessions.get())
      void this.listSessions().catch(() => undefined)
    else if (this.$phase.get() === "disconnected") this.$phase.set("idle")
  }

  // 打开对话链接，尚不可见时交给面板首次接入处理。
  openLink(url: string): void {
    // 1. 已接入的会话直接新开页面，否则先检查远端进程。
    this.$failedLink.set(undefined)
    this.pendingLink = url
    if (this.attachmentID) void this.openPendingTab()
    else if (this.isVisible() && this.$phase.get() !== "attaching")
      void this.listSessions().catch(() => undefined)
  }

  // 将待访问的链接提交一次，失败时保留系统浏览器入口。
  private async openPendingTab(): Promise<void> {
    // 1. 取走待访问地址，在当前会话新开标签页。
    const url = this.pendingLink
    if (!url) return
    this.pendingLink = undefined
    try {
      await this.control({ action: "tab_new", url })
    } catch {
      this.$failedLink.set(url)
    }
  }

  // 查询指定执行器上的会话，当前标签页只接入自己的目标。
  async listSessions(
    executorID = this.target.executor_id
  ): Promise<ListBrowserSessionsResult> {
    // 1. 只查询用户指定的执行器。
    const generation = this.generation
    try {
      const result = await this.connection.call("browser/list", {
        conversation_id: this.target.conversation_id,
        executor_id: executorID,
      })
      if (
        executorID !== this.target.executor_id ||
        generation !== this.generation ||
        this.disposed
      )
        return result
      // 2. 目标不存在时保留空态，等待输入地址。
      this.$sessions.set(result)
      this.$error.set(undefined)
      if (!this.attachmentID && this.$phase.get() !== "attaching") {
        if (
          result.sessions.some(
            (item) => item.session_name === this.target.session_name
          )
        )
          await this.attach()
        else if (this.pendingLink) {
          const url = this.pendingLink
          this.pendingLink = undefined
          await this.attach(url)
          if (this.$error.get()) this.$failedLink.set(url)
        } else {
          this.resumeSession = false
          this.$phase.set("idle")
        }
      }
      return result
    } catch (error) {
      if (
        generation === this.generation &&
        executorID === this.target.executor_id
      ) {
        this.$error.set(error)
        this.$failedLink.set(this.pendingLink)
        this.pendingLink = undefined
      }
      throw error
    }
  }

  // 输入绑定到活动网页；刚新建时等串流报告网页 ID。
  setAddressDraft(value: string): void {
    const tabID = this.pendingNewTab
      ? null
      : this.$tabs.get().find((tab) => tab.active)?.tabId
    this.addressDraft.set({ tabID, value })
  }

  // 从当前串流状态读取将要提交的地址，不使用旧渲染的输入值。
  async submitAddress(): Promise<boolean> {
    if (this.pendingNewTab) return true
    const draft = this.addressDraft.get()
    const next = normalizeBrowserURL(
      this.$addressDraft.get() ?? this.$url.get()
    )
    if (!next) return false
    await this.attach(next)
    if (this.$phase.get() === "connected" && this.addressDraft.get() === draft)
      this.addressDraft.set(undefined)
    return true
  }

  // 接入已有会话或提交一次新地址，已接入时直接导航。
  async attach(openURL?: string): Promise<void> {
    // 1. 只在前台接入，同一时间只提交一次请求。
    if (
      this.disposed ||
      !this.isVisible() ||
      this.connection.$state.get() !== "connected" ||
      this.$phase.get() === "attaching"
    )
      return
    if (this.attachmentID) {
      if (openURL) await this.control({ action: "open", url: openURL })
      return
    }
    // 2. 导航地址只属于本次请求，重连只保留会话位置。
    const generation = ++this.generation
    this.resumeSession = true
    this.$phase.set("attaching")
    this.$error.set(undefined)
    try {
      const { attachment_id } = await this.connection.call(
        "browser/attach",
        {
          ...this.target,
          config: {
            type: "config",
            maxFps: $browserStream.get().max_fps,
            pacing: "push",
          },
          ...(openURL && {
            open_url: openURL,
            quality: $browserStream.get().quality,
          }),
        },
        (result) => {
          if (generation === this.generation)
            this.attachmentID = result.attachment_id
        }
      )
      // 3. 迟到的接入只释放自己的 ID。
      if (generation !== this.generation) {
        await this.connection
          .call("browser/detach", { attachment_id })
          .catch(() => undefined)
        return
      }
      this.$phase.set("connected")
      this.$failedLink.set(undefined)
      if (this.pendingLink) await this.openPendingTab()
    } catch (error) {
      if (generation !== this.generation) return
      this.$error.set(error)
      this.$failedLink.set(this.pendingLink)
      this.pendingLink = undefined
      this.$phase.set("disconnected")
    }
  }

  // 断开标签页的串流，保留执行器上的浏览器。
  async detach(): Promise<void> {
    // 1. 先作废本地接入，再释放服务端的 ID。
    const attachment_id = this.attachmentID
    this.clearAttachment()
    if (this.$phase.get() !== "ended") this.$phase.set("idle")
    if (attachment_id)
      await this.connection
        .call("browser/detach", { attachment_id })
        .catch(() => undefined)
  }

  // 使旧回复和事件失效，并通知画布清屏。
  private clearAttachment(): void {
    // 1. 取消等待并清除本次接入。
    this.releaseKeys()
    this.generation++
    this.attachmentID = undefined
    this.clipboardRequested = false
    this.pressedMouse = undefined
    this.touchInProgress = false
    this.pendingLink = undefined
    this.cancelSelection()
    this.$command.set(undefined)
    this.pendingNewTab = undefined
    this.addressDraft.set(undefined)
    this.$tabs.set([])
    this.$url.set("")
    this.frameListener?.(undefined)
  }

  // 向标签页指定的会话发送控制操作，显式结束后停止恢复。
  async control(
    params: Pick<
      ControlBrowserParams,
      "action" | "url" | "width" | "height" | "tab_id"
    >
  ): Promise<void> {
    // 1. 操作失败交由发起操作的面板处理。
    if (this.disposed) return
    const pending =
      params.action === "tab_new" && !params.url
        ? new Set(this.$tabs.get().map((tab) => tab.tabId))
        : undefined
    if (pending) this.pendingNewTab = pending
    try {
      await this.connection.call("browser/control", {
        ...params,
        ...this.target,
      })
    } catch (error) {
      if (pending && this.pendingNewTab === pending) {
        this.pendingNewTab = undefined
        if (this.addressDraft.get()?.tabID === null)
          this.addressDraft.set(undefined)
      }
      throw error
    }
    // 2. 结束共享会话时同步释放接入。
    if (params.action === "close") {
      this.resumeSession = false
      this.$phase.set("ended")
      await this.detach()
    }
  }

  // 登记当前画布，卸载时移除订阅。
  listenFrames(
    listener: (frame: BrowserFrame | undefined) => void
  ): () => void {
    // 1. 每个标签页只向当前画布交付图片。
    this.frameListener = listener
    return () => {
      if (this.frameListener === listener) this.frameListener = undefined
    }
  }

  // 处理本次接入的结束、画面和地址通知。
  private handleNotification(event: GlobalServerNotification): void {
    // 1. 忽略其他接入和已释放的接入。
    const attachmentID = this.attachmentID
    if (
      !attachmentID ||
      (event.method !== "browser/event" && event.method !== "browser/closed") ||
      event.params.attachment_id !== attachmentID
    )
      return
    if (event.method === "browser/closed") {
      this.clearAttachment()
      const ended = event.params.reason === "browser session ended"
      this.resumeSession = !ended
      this.$error.set(new Error(event.params.reason))
      this.$phase.set(ended ? "ended" : "disconnected")
      return
    }
    // 2. 校验实际使用的串流字段，图片直接交给画布。
    const { payload } = event.params
    if (!payload || typeof payload !== "object" || !("type" in payload)) return
    switch (payload.type) {
      case "clipboard": {
        // 只向宿主剪贴板写入本次复制或剪切请求的回复。
        if (!this.clipboardRequested) return
        this.clipboardRequested = false
        if (
          !("error" in payload) &&
          "text" in payload &&
          typeof payload.text === "string" &&
          payload.text
        )
          void navigator.clipboard
            ?.writeText(payload.text)
            .catch(() => undefined)
        break
      }
      case "frame_clear":
        this.releaseKeys()
        this.cancelSelection()
        this.frameListener?.(undefined)
        break
      case "tabs": {
        if (!("tabs" in payload) || !Array.isArray(payload.tabs)) return
        const tabs: ChromeTab[] = []
        const entries: unknown[] = payload.tabs
        for (const tab of entries) {
          if (
            !tab ||
            typeof tab !== "object" ||
            !("tabId" in tab) ||
            typeof tab.tabId !== "string" ||
            !/^t[1-9][0-9]*$/.test(tab.tabId) ||
            !("active" in tab) ||
            typeof tab.active !== "boolean" ||
            !("url" in tab) ||
            typeof tab.url !== "string"
          )
            continue
          tabs.push({
            tabId: tab.tabId,
            title:
              "title" in tab && typeof tab.title === "string" ? tab.title : "",
            url: tab.url,
            active: tab.active,
          })
        }
        const active = tabs.find((tab) => tab.active)
        const previous = this.$tabs.get().find((tab) => tab.active)
        if (active?.tabId !== previous?.tabId) {
          const draft = this.addressDraft.get()
          const pending = this.pendingNewTab
          if (active && pending) this.pendingNewTab = undefined
          if (draft) {
            if (
              active &&
              (draft.tabID === undefined ||
                (draft.tabID === null && pending && !pending.has(active.tabId)))
            ) {
              // 认领草稿时保留对象身份，避免接入回复误清随后输入的草稿。
              draft.tabID = active.tabId
            } else if (!(draft.tabID === null && pending && !active)) {
              this.addressDraft.set(undefined)
            }
          }
        }
        this.$url.set(active?.url ?? "")
        this.$tabs.set(tabs)
        break
      }
      case "url": {
        if (!("url" in payload) || typeof payload.url !== "string") return
        const url = payload.url
        this.$url.set(url)
        this.$tabs.set(
          this.$tabs.get().map((tab) => (tab.active ? { ...tab, url } : tab))
        )
        break
      }
      case "command":
      case "result": {
        if (!("id" in payload) || typeof payload.id !== "string") break
        if (
          "action" in payload &&
          typeof payload.action === "string" &&
          /viewport/i.test(payload.action)
        )
          break
        if (
          payload.type === "command" &&
          "action" in payload &&
          typeof payload.action === "string"
        )
          this.$command.set({ id: payload.id, action: payload.action })
        else if (
          payload.type === "result" &&
          this.$command.get()?.id === payload.id
        )
          this.$command.set(undefined)
        break
      }
      case "console":
      case "page_error": {
        if (!("text" in payload) || typeof payload.text !== "string") break
        const pageError = payload.type === "page_error"
        const level =
          "level" in payload && typeof payload.level === "string"
            ? payload.level
            : pageError
              ? "error"
              : ""
        const source = {
          kind: "browser_log",
          uri: getPageURL(this.$url.get()),
          log_level: level,
          source_url:
            "url" in payload && typeof payload.url === "string"
              ? payload.url
              : undefined,
          start_line:
            "line" in payload && typeof payload.line === "number"
              ? payload.line
              : undefined,
          column:
            "column" in payload && typeof payload.column === "number"
              ? payload.column
              : undefined,
        }
        this.$logs.set([
          ...this.$logs.get().slice(-199),
          {
            reference: { source, excerpt: payload.text, comment: "" },
            isError: pageError || level === "error",
          },
        ])
        break
      }
      case "error":
        if ("message" in payload && typeof payload.message === "string")
          this.$error.set(new Error(payload.message))
        break
    }
  }

  // 收到画面时记录视口，取消过期的拾取并交给画布。
  private handleBrowserFrame({ metadata, jpeg }: BrowserImage): void {
    // 1. 从图片元信息读取视口，检查正在等待的拾取。
    const width =
      metadata && typeof metadata === "object" && "deviceWidth" in metadata
        ? metadata.deviceWidth
        : undefined
    const height =
      metadata && typeof metadata === "object" && "deviceHeight" in metadata
        ? metadata.deviceHeight
        : undefined
    const viewport = {
      url: getPageURL(this.$url.get()),
      width: typeof width === "number" && width > 0 ? width : 0,
      height: typeof height === "number" && height > 0 ? height : 0,
    }
    // 视口改变时立即结束拾取，旧回复不再进入评论阶段。
    const selection = this.$selection.get()
    const pickExpired =
      selection?.phase === "loading" &&
      (selection.frame.width !== viewport.width ||
        selection.frame.height !== viewport.height)
    if (pickExpired) this.cancelSelection()
    // 2. 将原始图片与视口一起交给画布。
    this.frameListener?.({ jpeg, viewport, pickExpired })
  }

  // 开始一次新的画面选择，取消后旧请求不能再更新它。
  beginSelection(): void {
    if (this.attachmentID) {
      this.releaseKeys()
      this.releasePointerInput()
      this.$selection.set({ phase: "ready" })
    }
  }

  // 记住按下位置，从这一帧开始定住画面。
  startSelection(x: number, y: number): void {
    this.$selection.set({ phase: "dragging", x, y })
  }

  // 松手后保留视口中的选框，等待用户确认裁图。
  reviewArea(rect: BrowserRect): void {
    this.$selection.set({ phase: "confirm-area", rect })
  }

  // 只取消这次框选，在原帧上继续选取。
  discardArea(): void {
    this.$selection.set({ phase: "reselect" })
  }

  // 结束本次选择，恢复普通输入。
  cancelSelection(): void {
    this.$selection.set(undefined)
  }

  // 只在原接入、原页面和点击时的视口中接受拾取结果。
  async pickElement(
    x: number,
    y: number,
    frame: BrowserFrameViewport
  ): Promise<void> {
    // 1. 保存这次点击的身份，直到用户确认或取消。
    const selection = this.$selection.get()
    if (!this.attachmentID || selection?.phase !== "dragging") return
    const pending = { phase: "loading" as const, x, y, frame }
    this.$selection.set(pending)
    try {
      const element = await this.connection.call("browser/pick", {
        attachment_id: this.attachmentID,
        x,
        y,
      })
      if (this.$selection.get() !== pending) return
      // 2. 接入释放、取消或重新点选后，旧回复不提示也不覆盖新选择。
      if (
        element.url !== frame.url ||
        getPageURL(this.$url.get()) !== frame.url ||
        element.viewport_width !== frame.width ||
        element.viewport_height !== frame.height
      )
        throw new Error("browser frame changed")
      this.$selection.set({ phase: "comment", element })
    } catch (error) {
      if (this.$selection.get() !== pending) return
      this.cancelSelection()
      throw error
    }
  }

  // 保存选定的帧率，并热更新原接入。
  setFrameRate(max_fps: number): void {
    // 1. 保存偏好并向现有接入发送配置。
    $browserStream.set({ ...$browserStream.get(), max_fps })
    if (this.attachmentID)
      this.connection.notify("browser/send", {
        attachment_id: this.attachmentID,
        payload: { type: "config", maxFps: max_fps, pacing: "push" },
      })
  }

  // 切换网页输入模式，开启只读前先松开远端输入。
  setReadOnly(readOnly: boolean): void {
    // 1. 松开已发出的键盘、鼠标和触摸输入。
    if (readOnly) {
      this.releaseKeys()
      this.releasePointerInput()
    }
    // 2. 通知本标签页的画布和工具栏。
    this.readOnly.set(readOnly)
  }

  // 松开已发出但还未释放的键盘按键。
  releaseKeys(): void {
    // 1. 补发每个按键的松开事件。
    for (const event of this.pressedKeys.values()) this.sendInput(event)
    this.pressedKeys.clear()
  }

  // 向当前接入松开鼠标按钮并取消仍在进行的触摸。
  private releasePointerInput(): void {
    // 1. 用上一次发送的画面坐标松开鼠标。
    if (this.pressedMouse)
      this.sendInput({
        ...this.pressedMouse,
        eventType: "mouseReleased",
        buttons: 0,
      })
    // 2. 结束整组触点。
    if (this.touchInProgress)
      this.sendInput({
        type: "input_touch",
        eventType: "touchCancel",
        touchPoints: [],
      })
  }

  // 把面板输入发给当前接入并记录未结束的手势。
  sendInput(event: BrowserInput): void {
    // 1. 未接入、只读或正在选取时不转发网页输入。
    if (!this.attachmentID || this.readOnly.get() || this.$selection.get())
      return
    // 2. 记录远端收到的按键、鼠标、触摸和剪贴板请求。
    if (event.type === "input_keyboard" && typeof event.code === "string") {
      if (event.eventType === "keyDown" || event.eventType === "rawKeyDown") {
        this.pressedKeys.set(event.code, {
          type: "input_keyboard",
          eventType: "keyUp",
          key: event.key,
          code: event.code,
          windowsVirtualKeyCode: event.windowsVirtualKeyCode,
          modifiers: 0,
        })
      } else if (
        event.eventType === "keyUp" &&
        !this.pressedKeys.delete(event.code)
      ) {
        return
      }
    }
    if (event.type === "input_mouse") {
      if (event.eventType === "mousePressed") this.pressedMouse = event
      else if (event.eventType === "mouseReleased") {
        if (!this.pressedMouse) return
        this.pressedMouse = undefined
      } else if (event.eventType === "mouseMoved" && this.pressedMouse)
        this.pressedMouse = { ...this.pressedMouse, x: event.x, y: event.y }
    }
    if (event.type === "input_touch")
      this.touchInProgress =
        Array.isArray(event.touchPoints) && event.touchPoints.length > 0
    if (event.type === "input_read_clipboard") this.clipboardRequested = true
    this.connection.notify("browser/send", {
      attachment_id: this.attachmentID,
      payload: event,
    })
  }

  // 释放标签页的订阅和接入。
  dispose(): void {
    // 1. 停止接收连接和可见性变化。
    this.disposed = true
    this.stopNotifications()
    this.stopBrowserFrames()
    this.stopState()
    if (typeof document !== "undefined")
      document.removeEventListener("visibilitychange", this.updateVisibility)
    // 2. 断开串流并释放画布。
    void this.detach()
    this.frameListener = undefined
    this.$logs.set([])
  }
}
