import { parseURL } from "../utils"
import { atom } from "nanostores"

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
}
export type AppPreferencePatch = Partial<
  Pick<AppBootstrap, "uiMode" | "language" | "theme" | "linkOpenBehavior">
>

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
export const $appBootstrapStatus = atom<
  "standalone" | "loading" | "ready" | "failed"
>(isOpenVaalaAppHost() ? "loading" : "standalone")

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
      try {
        const state = await Promise.race([
          runtime.call<AppBootstrap>("openvaalaApp.GetBootstrap"),
          new Promise<undefined>((resolve) => {
            timer = setTimeout(resolve, Math.max(0, deadline - Date.now()))
          }),
        ])
        if (state && Array.isArray(state.servers)) {
          runtime.on("openvaala:app-state", (next) => $appState.set(next))
          $appState.set(state)
          $appBootstrapStatus.set("ready")
          if (attempts > 1)
            console.info("OpenVaala app bootstrap ready", { attempts })
          return state
        }
      } catch {
        if (attempts === 1)
          console.warn("OpenVaala app bootstrap failed; retrying")
      } finally {
        clearTimeout(timer)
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
  // 2. 不回写宿主刚推送的值。
  if (
    Object.entries(patch).some(
      ([key, value]) => state[key as keyof AppPreferencePatch] !== value
    )
  )
    await getRuntime()?.call("openvaalaApp.SetPreference", patch)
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
