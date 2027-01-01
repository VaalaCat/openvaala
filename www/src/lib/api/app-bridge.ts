import { parseURL } from "../utils"
import { atom } from "nanostores"
import {
  applyDesktopTitleBar,
  type DesktopTitleBar,
} from "../desktop-title-bar"

export type AppUIMode = "native" | "webview"
export interface AppServer {
  id: string
  name?: string
  url: string
  proxyBase: string
  publicKey?: string
  nodeAddr?: string
  hidden?: boolean
  isLocal?: boolean
}
export type AppServerInput = Omit<AppServer, "proxyBase"> & { token?: string }
export interface AppBootstrap {
  platform: "desktop" | "mobile"
  uiMode: AppUIMode
  language: string
  theme: string
  linkOpenBehavior: string
  activeServerId: string
  activeConversationId?: string
  servers: AppServer[]
  titleBar?: DesktopTitleBar
  webViewHidden?: boolean
}
export type AppPreferencePatch = Partial<
  Pick<AppBootstrap, "uiMode" | "language" | "theme" | "linkOpenBehavior">
>

export interface ThisComputerState {
  available: boolean
  executorID?: string
  defaultID?: string
  description?: string
  enabled: boolean
  autoStart: boolean
}

export async function getThisComputer(serverID: string) {
  return getRuntime()?.call<ThisComputerState>(
    "openvaalaApp.GetThisComputer",
    serverID
  )
}

export async function connectThisComputer(
  serverID: string,
  executorID: string
) {
  await getRuntime()?.call(
    "openvaalaApp.ConnectThisComputer",
    serverID,
    executorID
  )
}

export async function disconnectThisComputer(serverID: string) {
  await getRuntime()?.call("openvaalaApp.DisconnectThisComputer", serverID)
}

export async function setThisComputerAutoStart(enabled: boolean) {
  await getRuntime()?.call("openvaalaApp.SetThisComputerAutoStart", enabled)
}

interface MyGoRuntime {
  call<T>(method: string, ...args: unknown[]): Promise<T>
  on(name: string, listener: (state: AppBootstrap) => void): () => void
}
// 每次握手重新读取宿主注入的运行时。
function getRuntime(): MyGoRuntime | undefined {
  // 1. WebView 可能在页面脚本开始执行后才提供 IPC。
  return (globalThis.window as (Window & { mygo?: MyGoRuntime }) | undefined)
    ?.mygo
}

// 当前页面是否由统一应用宿主管理？
export function isOpenVaalaAppHost(): boolean {
  // 1. 页面标记和 MyGo 注入任一存在即使用宿主流程。
  return (
    !!getRuntime() ||
    !!globalThis.document?.querySelector?.(
      'meta[name="openvaala-app-host"][content="1"]'
    )
  )
}

export const $appState = atom<AppBootstrap | undefined>()
export const $pendingAppPreferences = atom<
  ReadonlySet<keyof AppPreferencePatch>
>(new Set())
export const $appBootstrapStatus = atom<
  "standalone" | "loading" | "ready" | "failed"
>(isOpenVaalaAppHost() ? "loading" : "standalone")

type ComposerKeyboardFocus = "composer" | "blur" | "other"

// 网页视口是否由安卓宿主控制？
export function isAppContainerViewport() {
  return !!globalThis.document?.querySelector?.(
    'meta[name="openvaala-app-viewport"][content="container"]'
  )
}

// undefined 表示宿主未启用覆盖，0 表示已启用但键盘未遮住页面。
export function connectAppComposerKeyboard(
  onHeight: (height: number | undefined) => void
) {
  if (!isAppContainerViewport()) return
  const base = parseURL($appState.get()?.servers[0]?.proxyBase ?? "")
  if (!base || base.origin !== location.origin) return
  base.pathname =
    base.pathname.slice(0, base.pathname.lastIndexOf("/")) + "//keyboard"
  let stream: EventSource | undefined
  let height = 0
  let focus: ComposerKeyboardFocus = "other"
  const close = () => {
    if (!stream) return
    stream.close()
    stream = undefined
    height = 0
    onHeight(undefined)
  }
  return {
    setFocus(next: ComposerKeyboardFocus) {
      if (next === focus) return
      focus = next
      if (next !== "composer") {
        if (next === "other" || height === 0) close()
        return
      }
      if (stream) return
      const source = new EventSource(base)
      stream = source
      source.onmessage = ({ data }) => {
        if (stream !== source) return
        height = Number(data)
        if (focus === "blur" && height === 0) close()
        else onHeight(height)
      }
      source.onerror = () => {
        if (stream === source) close()
      }
    },
    close,
  }
}

// 在三秒期限内等待宿主、取得启动数据并订阅后续变动。
export async function getAppBootstrap(): Promise<AppBootstrap | undefined> {
  // 1. 普通网页不等待宿主，已完成的握手复用当前状态。
  if (!isOpenVaalaAppHost() || $appState.get()) return $appState.get()
  $appBootstrapStatus.set("loading")
  const deadline = Date.now() + 3000
  let attempts = 0
  while (Date.now() < deadline) {
    // 2. 每次重新查找桥接。调用未返回时也受总期限限制。
    const runtime = getRuntime()
    attempts++
    if (runtime?.call && runtime.on) {
      let timer: ReturnType<typeof setTimeout> | number | undefined
      let unsubscribe: (() => void) | undefined
      try {
        // 先订阅宿主推送；收到启动数据前只保留最后一份推送。
        let bootstrapApplied = false
        let bufferedAppState: AppBootstrap | undefined
        unsubscribe = runtime.on("openvaala:app-state", (next) => {
          if (bootstrapApplied) handleAppState(next)
          else bufferedAppState = next
        })
        const state = await Promise.race([
          runtime.call<AppBootstrap>("openvaalaApp.GetBootstrap"),
          new Promise<undefined>((resolve) => {
            timer = setTimeout(resolve, Math.max(0, deadline - Date.now()))
          }),
        ])
        if (state && Array.isArray(state.servers)) {
          handleAppState(state)
          if (bufferedAppState) handleAppState(bufferedAppState)
          bufferedAppState = undefined
          bootstrapApplied = true
          unsubscribe = undefined
          $appBootstrapStatus.set("ready")
          if (attempts > 1)
            console.info("OpenVaala app bootstrap ready", { attempts })
          return $appState.get()
        }
      } catch {
        if (attempts === 1)
          console.warn("OpenVaala app bootstrap failed; retrying")
      } finally {
        clearTimeout(timer)
        unsubscribe?.()
      }
    } else if (attempts === 1) console.info("OpenVaala app waiting for MyGo")
    if (Date.now() < deadline)
      await new Promise((resolve) =>
        setTimeout(resolve, Math.min(150, deadline - Date.now()))
      )
  }
  // 3. 只报告等待状态和次数，保留宿主模式供用户手动重试。
  console.warn("OpenVaala app bootstrap timed out", { attempts })
  $appBootstrapStatus.set("failed")
}

if ($appBootstrapStatus.get() === "loading") void getAppBootstrap()

// 应用宿主启动和推送的数据。
function handleAppState(state: AppBootstrap) {
  // 1. 同步宿主平台和标题栏尺寸，再通知订阅者。
  const root = globalThis.document?.documentElement
  if (root) {
    if (state.platform === "mobile")
      root.setAttribute("data-app-platform", "mobile")
    else root.removeAttribute("data-app-platform")
  }
  if (state.titleBar) applyDesktopTitleBar(state.titleBar)
  const previous = $appState.get()
  const pending = $pendingAppPreferences.get()
  const language = pending.has("language") ? previous?.language : undefined
  const linkOpenBehavior = pending.has("linkOpenBehavior")
    ? previous?.linkOpenBehavior
    : undefined
  $appState.set(
    language !== undefined || linkOpenBehavior !== undefined
      ? {
          ...state,
          language: language ?? state.language,
          linkOpenBehavior: linkOpenBehavior ?? state.linkOpenBehavior,
        }
      : state
  )
}

// 订阅首次启动和之后的宿主状态，返回取消监听入口。
export function subscribeAppState(
  listener: (state: AppBootstrap) => void
): () => void {
  // 1. 独立网页不建立宿主订阅。
  if (!isOpenVaalaAppHost()) return () => {}
  return $appState.subscribe((state) => {
    if (state) listener(state)
  })
}

// 将完整档案和当前选择交给宿主保存。
export async function saveAppServers(
  activeServerId: string,
  servers: AppServerInput[]
): Promise<void> {
  // 1. 凭据只随本次编辑传给宿主。
  if (isOpenVaalaAppHost())
    await getRuntime()?.call(
      "openvaalaApp.SaveServers",
      activeServerId,
      servers
    )
}

// 宿主使用表单中的地址和临时凭据测试连接，不保存服务器。
export async function testAppServer(
  input: Omit<AppServerInput, "id"> & { id?: string }
): Promise<{ ok: boolean; authError?: boolean; error?: string }> {
  // 1. 新档案还没有 ID，已有档案可以沿用宿主保存的凭据。
  const runtime = getRuntime()
  if (!runtime || !isOpenVaalaAppHost()) return { ok: false }
  return runtime.call("openvaalaApp.TestServer", input)
}

// 只提交本次变动的偏好。
export async function setAppPreference(
  patch: AppPreferencePatch
): Promise<void> {
  // 1. 尚未握手时只允许宿主切回原生界面。
  const state = $appState.get()
  if (!state) {
    if (patch.uiMode === "native" && isOpenVaalaAppHost())
      await getRuntime()?.call("openvaalaApp.SetPreference", {
        uiMode: "native",
      })
    return
  }
  // 2. 每项偏好只发一笔请求，宿主成功返回后再显示新值。
  const pending = $pendingAppPreferences.get()
  const keys = (Object.keys(patch) as (keyof AppPreferencePatch)[]).filter(
    (key) => state[key] !== patch[key]
  )
  if (!keys.length || keys.some((key) => pending.has(key))) return
  const runtime = getRuntime()
  if (!runtime) throw new Error("App host is unavailable")
  $pendingAppPreferences.set(new Set([...pending, ...keys]))
  try {
    await runtime.call("openvaalaApp.SetPreference", patch)
    const confirmed = $appState.get()
    if (confirmed)
      $appState.set({
        ...confirmed,
        language: patch.language ?? confirmed.language,
        linkOpenBehavior: patch.linkOpenBehavior ?? confirmed.linkOpenBehavior,
      })
  } finally {
    const remaining = new Set($pendingAppPreferences.get())
    for (const key of keys) remaining.delete(key)
    $pendingAppPreferences.set(remaining)
  }
}

// 记录当前服务器上最后访问的对话。
export async function setAppActiveConversation(
  serverId: string,
  conversationId: string
): Promise<void> {
  // 1. 导航不等待宿主完成落盘。
  if (isOpenVaalaAppHost())
    await getRuntime()
      ?.call("openvaalaApp.SetActiveConversation", serverId, conversationId)
      .catch(() => undefined)
}

// 按档案 ID 或真实地址取得最新代理入口。
export function getAppProxyBase(serverURLOrID: string): string | undefined {
  // 1. World 链接按完整地址区分，不能仅匹配共享的入口域名。
  const servers = $appState.get()?.servers
  if (!servers) return
  const match = servers.find(
    (s) => s.id === serverURLOrID || s.url === serverURLOrID
  )
  if (match) {
    const proxy = parseURL(match.proxyBase)
    return proxy?.protocol === "http:" &&
      proxy.hostname === "127.0.0.1" &&
      !proxy.username &&
      !proxy.password
      ? match.proxyBase
      : undefined
  }
  if (serverURLOrID.includes("#world=")) return
  // 2. 普通 HTTP 接口按同一服务器的协议、主机和端口匹配。
  const origin = parseURL(serverURLOrID.replace(/^ws/, "http"))?.origin
  return origin
    ? servers.find(
        (s) =>
          !s.publicKey &&
          !s.url.includes("#world=") &&
          parseURL(s.url.replace(/^ws/, "http"))?.origin === origin
      )?.proxyBase
    : undefined
}

// 在请求出口保留原始路径和查询参数，宿主模式使用目标服务器的代理前缀。
export function getAppRequestURL(url: URL, serverURLOrID = url.href): URL {
  // 1. 未关联宿主档案的独立请求保留原地址。
  const base = getAppProxyBase(serverURLOrID)
  if (!base) return url
  // 2. 路径拼接在代理目录之后，WebSocket 跟随回环协议。
  const result = parseURL(base)
  if (!result) throw new Error("Invalid app proxy address")
  result.pathname = result.pathname.replace(/\/$/, "") + url.pathname
  result.search = url.search
  if (url.protocol === "ws:" || url.protocol === "wss:")
    result.protocol = result.protocol.replace("http", "ws")
  return result
}
