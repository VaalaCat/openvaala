import { atom, onSet } from "nanostores"
import { parseURL } from "../utils"
import {
  $appState,
  isOpenVaalaAppHost,
  saveAppServers,
  subscribeAppState,
  testAppServer,
} from "./app-bridge"
import {
  parseWorldLink,
  connectionBudget,
  getWorldDialEntries,
  getWorldRouteHost,
  type WorldConnectionRoute,
  type WorldTarget,
} from "./world-transport"
import { persistentAtom } from "@nanostores/persistent"
import type { InitializeResult } from "./protocol.gen"
import { ServerConnection } from "./server-connection"

// 浏览器记住的一个 serve；包含页面默认 serve 与用户添加的远端 serve
export interface ServerEntry {
  // ws(s)://host:port/api/v1/openvaala
  url: string
  token: string
  // 保存的服务器名，可由用户指定。
  name?: string
  // initialize 返回后记下
  serverID?: string
  publicKey?: string
  // 最近一次 world/getStatus 返回的节点地址。
  nodeAddr?: string
}

// World 档案以公钥标识，直连档案以 URL 标识。
export function getServerIdentityKey(entry: {
  url: string
  publicKey?: string
  worldTarget?: WorldTarget
}): string {
  const publicKey = entry.worldTarget?.public_key ?? entry.publicKey
  return publicKey ? "world:" + publicKey : entry.url
}

export type ParseServerInputError =
  "required" | "invalid" | "unsupportedScheme" | "missingHost"

export type ParseServerInputResult =
  | {
      ok: true
      url: string
      token: string
      worldTarget?: WorldTarget
      extractedToken: boolean
    }
  | {
      ok: false
      error: ParseServerInputError
    }

export type ServerTestResult =
  | { ok: true }
  | {
      ok: false
      reason: "unauthorized" | "incompatible" | "unreachable" | "timeout"
      detail?: string
    }

const runtimeServerWSPath = "/api/v1/openvaala"

// 跳过无法读取的记录，保留地址无效的档案供用户修正。
function parseServers(value: string): ServerEntry[] {
  try {
    const servers: unknown = JSON.parse(value)
    if (Array.isArray(servers))
      return servers.flatMap((server): ServerEntry[] => {
        if (
          typeof server !== "object" ||
          server === null ||
          typeof (server as ServerEntry).url !== "string" ||
          typeof (server as ServerEntry).token !== "string"
        )
          return []
        const raw = server as ServerEntry
        const parsed = parseServerInput(raw.url, raw.token)
        const entry: ServerEntry = {
          url: parsed.ok ? parsed.url : raw.url,
          token: parsed.ok ? parsed.token : raw.token,
          ...(parsed.ok && parsed.worldTarget
            ? { publicKey: parsed.worldTarget.public_key }
            : {}),
          ...(typeof raw.nodeAddr === "string"
            ? { nodeAddr: raw.nodeAddr }
            : {}),
        }
        // 浏览器不能拨号的 World 链接仍可按节点公钥合并新入口。
        if (!parsed.ok && raw.url.includes("#world=")) {
          try {
            entry.publicKey = parseWorldLink(raw.url).target.public_key
          } catch {
            // 损坏的链接留给用户编辑，不信任另存的公钥。
          }
        }
        if (typeof raw.name === "string" && raw.name.trim())
          entry.name = raw.name.trim()
        if (typeof raw.serverID === "string" && raw.serverID)
          entry.serverID = raw.serverID
        return [entry]
      })
  } catch {
    // 按没有记录处理，用户重新输入 token
  }
  return []
}

export const $servers = isOpenVaalaAppHost()
  ? atom<ServerEntry[]>([])
  : persistentAtom<ServerEntry[]>("openvaala.servers", [], {
      encode: JSON.stringify,
      decode: parseServers,
    })

// 当前标签页选择的 serve；保留选择供下次打开，不跟随其他标签页切换。空串表示本页默认 serve。
export const $activeServerURL = isOpenVaalaAppHost()
  ? atom("")
  : persistentAtom<string>("openvaala.activeServerURL", "", { listen: false })

// 左栏按档案地址保存取消勾选的服务器，新加入的服务器默认显示。
export const $hiddenSidebarServers = isOpenVaalaAppHost()
  ? atom<string[]>([])
  : persistentAtom<string[]>("openvaala.hiddenSidebarServers", [], {
      encode: JSON.stringify,
      decode: parseHiddenServers,
    })

// 宿主保存凭据和服务器档案，页面只持有本次编辑的 Token。
if (isOpenVaalaAppHost()) {
  let applying = false
  let queued = false
  subscribeAppState((state) => {
    // 1. 从同一份宿主通知更新列表、当前选择和隐藏记录。
    applying = true
    $servers.set(
      state.servers.map(({ id, name, url, publicKey, nodeAddr }) => ({
        serverID: id,
        name,
        url,
        publicKey,
        nodeAddr,
        token: "",
      }))
    )
    $activeServerURL.set(
      state.servers.find((server) => server.id === state.activeServerId)?.url ??
        ""
    )
    $hiddenSidebarServers.set(
      state.servers
        .filter((server) => server.hidden && server.url)
        .map((server) => server.url)
    )
    applying = false
  })
  // 2. 一次编辑可能同时改变地址、选中和隐藏状态，合并后交给宿主。
  const save = () => {
    if (applying || queued) return
    queued = true
    queueMicrotask(() => {
      queued = false
      const hidden = $hiddenSidebarServers.get()
      const app = $appState.get()
      const servers = $servers
        .get()
        .map(({ serverID, name, url, token, publicKey, nodeAddr }) => ({
          id: serverID!,
          name,
          url,
          token: token || undefined,
          publicKey,
          nodeAddr,
          hidden: url
            ? hidden.includes(url)
            : !!app?.servers.find((server) => server.id === serverID)?.hidden,
          isLocal: serverID === "local",
        }))
      const activeURL = $activeServerURL.get()
      const active =
        servers.find(
          (server) =>
            server.id === app?.activeServerId && server.url === activeURL
        ) ??
        (activeURL
          ? servers.find((server) => server.url === activeURL)
          : undefined) ??
        servers.find((server) => server.isLocal) ??
        servers[0]
      void saveAppServers(active?.id ?? "", servers).catch((error) =>
        console.error("SaveServers", error)
      )
    })
  }
  onSet($servers, save)
  onSet($activeServerURL, ({ newValue }) => {
    if (newValue !== $activeServerURL.get()) save()
  })
  onSet($hiddenSidebarServers, save)
}

function parseHiddenServers(value: string): string[] {
  try {
    const urls: unknown = JSON.parse(value)
    return Array.isArray(urls)
      ? urls.filter((url): url is string => typeof url === "string")
      : []
  } catch {
    return []
  }
}

export function setSidebarServerVisible(url: string, visible: boolean) {
  const hidden = $hiddenSidebarServers.get()
  if (visible === !hidden.includes(url)) return
  $hiddenSidebarServers.set(
    visible ? hidden.filter((item) => item !== url) : [...hidden, url]
  )
}

export const serverConnectionLimit = 3

// 地址里的服务器优先，余下按保存顺序分到连接池或超额列表。
export function getServerConnectionPlan(
  entries: readonly ServerEntry[],
  active: ServerEntry | undefined,
  hidden: readonly string[]
) {
  const candidates = [
    ...(active ? [active] : []),
    ...entries.filter(
      (entry) => entry.url !== active?.url && !hidden.includes(entry.url)
    ),
  ].filter((entry) => parseServerInput(entry.url).ok)
  return {
    connections: candidates.slice(0, serverConnectionLimit),
    overflow: candidates.slice(serverConnectionLimit),
  }
}

// 页面所在的 serve 的 WebSocket 地址，协议跟着页面走
export function getPageServerURL(
  location: Pick<Location, "protocol" | "host">
): string {
  if (isOpenVaalaAppHost())
    return $appState.get()?.servers.find((server) => server.isLocal)?.url ?? ""
  const protocol = location.protocol === "https:" ? "wss:" : "ws:"
  return `${protocol}//${location.host}${runtimeServerWSPath}`
}

// 读出 openvaala web 放在地址 # 后面的 token；没有时是 undefined
export function takeTokenFromHash(hash: string): string | undefined {
  return new URLSearchParams(hash.replace(/^#/, "")).get("token") || undefined
}

// 把用户粘贴的 openvaala web 链接、ws(s) 链接或 host:port 规范成干净的 WebSocket 地址和 token，规则与桌面端一致
export function parseServerInput(
  rawURL: string,
  fallbackToken = ""
): ParseServerInputResult {
  // 1. 去空白；缺少 scheme 时默认补 ws://。
  const trimmed = rawURL.trim()
  if (!trimmed) return { ok: false, error: "required" }
  const candidate = trimmed.includes("://") ? trimmed : `ws://${trimmed}`
  let parsed: URL
  try {
    if (trimmed.includes("#world=")) {
      const { target, url, token } = parseWorldLink(trimmed)
      if (!getWorldDialEntries(target)) return { ok: false, error: "invalid" }
      return {
        ok: true,
        url,
        token: token || fallbackToken.trim(),
        worldTarget: target,
        extractedToken: !!token,
      }
    }
    parsed = new URL(candidate)
  } catch {
    return { ok: false, error: "invalid" }
  }
  // 2. 从 fragment 或 query 里拆出 token，再按协议规范 scheme 和路径。
  const extracted =
    takeTokenFromHash(parsed.hash)?.trim() ||
    parsed.searchParams.get("token")?.trim() ||
    ""
  const protocol = parsed.protocol.toLowerCase()
  if (protocol === "http:") {
    parsed.protocol = "ws:"
    parsed.pathname = runtimeServerWSPath
  } else if (protocol === "https:") {
    parsed.protocol = "wss:"
    parsed.pathname = runtimeServerWSPath
  } else if (protocol === "ws:" || protocol === "wss:") {
    if (!parsed.pathname || parsed.pathname === "/")
      parsed.pathname = runtimeServerWSPath
  } else {
    return { ok: false, error: "unsupportedScheme" }
  }
  if (!parsed.host) return { ok: false, error: "missingHost" }
  if (parsed.username || parsed.password) return { ok: false, error: "invalid" }
  // 3. 清除 query 和 hash，返回干净的 WebSocket URL。
  parsed.search = ""
  parsed.hash = ""
  return {
    ok: true,
    url: parsed.toString(),
    token: extracted || fallbackToken.trim(),
    extractedToken: Boolean(extracted),
  }
}

// 解析远程访问链接，更新凭据时只接受同一台服务器的链接。
export function parseRemoteServerLink(value: string, publicKey?: string) {
  // 1. 校验 World 目标及现有服务器的公钥。
  const parsed = parseServerInput(value)
  if (!parsed.ok || !parsed.worldTarget) return
  if (publicKey && publicKey !== parsed.worldTarget.public_key) return
  return parsed
}

// 节点地址用于标识服务器，连接地址优先取本次拨号命中的入口。
export function getServerDisplay(
  server: Pick<ServerEntry, "url" | "name" | "nodeAddr">,
  route?: WorldConnectionRoute
) {
  const isWorld = server.url.includes("#world=")
  let endpoint: URL | null
  let name = server.name
  let nodeAddr = server.nodeAddr || undefined
  if (isWorld) {
    const parsed = parseServerInput(server.url)
    const target = parsed.ok ? parsed.worldTarget : undefined
    const entries = target && getWorldDialEntries(target)
    endpoint = entries ? parseURL(entries.direct[0] ?? entries.relays[0]) : null
    name ||= target?.name
    if (!nodeAddr && target?.node && target.domain)
      nodeAddr = target.node + "@" + target.domain
  } else endpoint = parseURL(server.url)
  const host = route
    ? getWorldRouteHost(route.kind === "direct" ? route.url : route.instance)
    : (endpoint?.host ?? "")
  return {
    name: name || nodeAddr?.split("@", 1)[0] || endpoint?.hostname || "—",
    nodeAddr,
    host,
    isWorld,
  }
}

// 保存某个 serve 的 token；已有这一项就只换 token
export function saveServerToken(url: string, token: string): void {
  const servers = $servers.get()
  $servers.set(
    servers.some((server) => server.url === url)
      ? servers.map((server) =>
          server.url === url ? { ...server, token } : server
        )
      : [...servers, { url, token }]
  )
}

// 新增或更新一条远端服务器档案；改了 URL 时同步更新当前活跃目标
export function upsertServer(input: {
  previous?: ServerEntry
  url: string
  token: string
  name?: string
}): string | undefined {
  const servers = $servers.get()
  const parsed = parseServerInput(input.url, input.token)
  if (!parsed.ok) return
  const key = parsed.worldTarget?.public_key
  const previous = input.previous
  const existing = previous
    ? servers.find((server) =>
        previous.serverID
          ? server.serverID === previous.serverID
          : server.url === previous.url
      )
    : servers.find((server) =>
        key ? server.publicKey === key : server.url === parsed.url
      )
  const matchURL = existing?.url ?? parsed.url
  const sameServer = key ? key === existing?.publicKey : matchURL === parsed.url
  let url = parsed.url
  if (parsed.worldTarget && existing && sameServer && matchURL !== url) {
    const target = parsed.worldTarget
    let savedEntries: WorldTarget["entries"] | undefined
    try {
      savedEntries = parseWorldLink(existing.url).target.entries
    } catch {
      // 原档案的链接已损坏，使用用户新提供的目标。
    }
    const direct = [
      ...new Set([
        ...(target.entries.direct_urls ?? []),
        ...(savedEntries?.direct_urls ?? []),
      ]),
    ]
    const relays = [
      ...new Set([
        ...(target.entries.relays ?? []),
        ...(savedEntries?.relays ?? []),
      ]),
    ]
    target.entries = {
      ...(direct.length ? { direct_urls: direct } : {}),
      ...(relays.length ? { relays } : {}),
    }
    const bytes = new TextEncoder().encode(JSON.stringify(target))
    const payload = btoa(
      Array.from(bytes, (byte) => String.fromCharCode(byte)).join("")
    )
      .replace(/\+/g, "-")
      .replace(/\//g, "_")
      .replace(/=+$/, "")
    url = url.slice(0, url.indexOf("#world=")) + "#world=" + payload
  }
  const name = input.name === undefined ? existing?.name : input.name.trim()
  const nextEntry: ServerEntry = {
    url,
    token: parsed.token,
    ...(key ? { publicKey: key } : {}),
    ...(name ? { name } : {}),
    ...(sameServer ? { nodeAddr: existing?.nodeAddr } : {}),
    ...(isOpenVaalaAppHost()
      ? { serverID: existing?.serverID ?? crypto.randomUUID() }
      : existing?.serverID && sameServer
        ? { serverID: existing.serverID }
        : {}),
  }
  $servers.set(
    existing
      ? servers.map((server) => (server === existing ? nextEntry : server))
      : [...servers, nextEntry]
  )
  if (matchURL !== url) {
    if (
      $activeServerURL.get() === matchURL &&
      (matchURL || existing?.serverID === $appState.get()?.activeServerId)
    )
      $activeServerURL.set(url)
    if (
      matchURL
        ? $hiddenSidebarServers.get().includes(matchURL)
        : $appState
            .get()
            ?.servers.find((server) => server.id === existing?.serverID)?.hidden
    ) {
      setSidebarServerVisible(matchURL, true)
      setSidebarServerVisible(url, false)
    }
  }
  return url
}

// 删除一条远端服务器档案；如果它正是当前活跃服务器，自动退回默认页服务器
export function removeServer(entry: ServerEntry): void {
  const remaining = $servers
    .get()
    .filter((server) =>
      entry.serverID
        ? server.serverID !== entry.serverID
        : server.url !== entry.url
    )
  $servers.set(remaining)
  if (remaining.some((server) => server.url === entry.url)) return
  if ($activeServerURL.get() === entry.url) $activeServerURL.set("")
  setSidebarServerVisible(entry.url, true)
}

// 切换当前活跃服务器；传空串或等于 pageURL 时表示回到页面默认服务器
export function setActiveServerURL(url: string, pageURL: string): void {
  $activeServerURL.set(
    isOpenVaalaAppHost() ? url || pageURL : !url || url === pageURL ? "" : url
  )
}

// 握手后记下服务端身份；本页使用 Runtime 的名字，远端保留已保存或链接指定的名字。
export function saveServerIdentity(
  entry: ServerConnection["entry"],
  result: InitializeResult
): void {
  if (isOpenVaalaAppHost()) return
  $servers.set(
    $servers.get().map((server) => {
      if (server.url !== entry.url) return server
      const hasSavedName =
        server.url !== getPageServerURL(window.location) &&
        (server.name || entry.worldTarget?.name)
      return {
        ...server,
        serverID: result.server_id,
        name: hasSavedName ? server.name : result.server_info.name,
      }
    })
  )
}

export function saveServerNodeAddress(url: string, nodeAddr: string): void {
  const servers = $servers.get()
  if (servers.some((s) => s.url === url && s.nodeAddr !== nodeAddr))
    $servers.set(servers.map((s) => (s.url === url ? { ...s, nodeAddr } : s)))
}

// 用节点返回的最新入口更新同公钥的档案和下一次拨号目标。
export function syncWorldServerTarget(
  connection: ServerConnection,
  remoteAccessURL?: string
): void {
  // 1. 解析节点链接，核对公钥和当前页面的档案地址。
  if (isOpenVaalaAppHost()) return
  const { url, worldTarget } = connection.entry
  if (!worldTarget || !remoteAccessURL) return

  let parsed: ReturnType<typeof parseWorldLink>
  try {
    parsed = parseWorldLink(remoteAccessURL)
  } catch {
    return
  }
  if (
    parsed.target.public_key !== worldTarget.public_key ||
    !getWorldDialEntries(parsed.target)
  )
    return

  const fragment = parsed.url.slice(parsed.url.indexOf("#world="))
  const nextURL = window.location.origin + "/web/v1/" + fragment
  if (nextURL === url) return

  // 2. 写回档案、当前选择和下次拨号目标。
  $servers.set(
    $servers
      .get()
      .map((server) =>
        server.publicKey === worldTarget.public_key
          ? { ...server, url: nextURL }
          : server
      )
  )
  if ($activeServerURL.get() === url) $activeServerURL.set(nextURL)
  if ($hiddenSidebarServers.get().includes(url)) {
    setSidebarServerVisible(url, true)
    setSidebarServerVisible(nextURL, false)
  }
  connection.updateWorldTarget(nextURL, parsed.target)
}

// 用独立临时连接测试目标地址的连通性、Token 和协议版本，结束后立即断开，不影响当前主连接
export async function testServerConnection(
  entry: Extract<ParseServerInputResult, { ok: true }>,
  timeoutMs = connectionBudget(entry.worldTarget)
): Promise<ServerTestResult> {
  // 1. 宿主按表单输入临时拨号，未保存的地址和新凭据不经过已有代理。
  if (isOpenVaalaAppHost()) {
    const publicKey = entry.worldTarget?.public_key
    const saved = $servers
      .get()
      .find((server) =>
        publicKey ? server.publicKey === publicKey : server.url === entry.url
      )
    try {
      const result = await testAppServer({
        id: saved?.serverID,
        url: entry.url,
        token: entry.token || undefined,
        publicKey,
      })
      if (result.ok) return { ok: true }
      if (result.authError) return { ok: false, reason: "unauthorized" }
      return { ok: false, reason: "unreachable", detail: result.error }
    } catch {
      return { ok: false, reason: "unreachable" }
    }
  }
  // 2. 独立网页仍用临时连接检查握手和超时。
  return new Promise((resolve) => {
    const connection = new ServerConnection(entry)
    let settled = false
    const cleanups: (() => void)[] = []
    const finish = (result: ServerTestResult) => {
      if (settled) return
      settled = true
      clearTimeout(timer)
      for (const cleanup of cleanups) cleanup()
      resolve(result)
    }
    const timer = setTimeout(
      () => finish({ ok: false, reason: "timeout" }),
      timeoutMs
    )
    cleanups.push(
      connection.$status.listen(({ state, reason }) => {
        if (state === "connected") finish({ ok: true })
        else if (state === "unauthorized")
          finish({ ok: false, reason: "unauthorized" })
        else if (state === "incompatible")
          finish({ ok: false, reason: "incompatible" })
        else if (state === "reconnecting")
          finish({ ok: false, reason: "unreachable", detail: reason })
      })
    )
    cleanups.push(connection.run())
  })
}
