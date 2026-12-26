import { getAppRequestURL } from "./app-bridge"
import { parseURL } from "../utils"
import type { TFunction } from "i18next"
import { i18n } from "../../i18n"
import type { WebSocketLike } from "./server-connection"

type Bytes = Uint8Array<ArrayBuffer>
const encoder = new TextEncoder()
const decoder = new TextDecoder()
const protocol = encoder.encode("openvaala-world-e2ee/v3")
const messageLimit = 32 * 1024 * 1024
const frameLimit = messageLimit + 25
const compressionThreshold = 16 * 1024

export type WorldTarget = {
  name?: string
  node?: string
  domain?: string
  public_key: string
  entries: { direct_urls?: string[]; relays?: string[] }
}

export type WorldConnectionRoute =
  | { kind: "direct"; url: string }
  | { kind: "relay"; entry: string; instance: string }

export function getWorldRouteHost(url: string): string {
  try {
    return new URL(url).host || url
  } catch {
    return url
  }
}

export function formatWorldConnectionRoute(
  route: WorldConnectionRoute,
  t: TFunction
): string {
  if (route.kind === "direct")
    return t("connection.route.direct", { host: getWorldRouteHost(route.url) })

  const instance = getWorldRouteHost(route.instance)
  const entry = getWorldRouteHost(route.entry)
  return instance !== entry
    ? t("connection.route.relayInstance", { instance, entry })
    : t("connection.route.relay", { host: instance })
}

function decode64(value: string): Bytes {
  return Uint8Array.from(atob(value), (c) => c.charCodeAt(0))
}

// 解析浏览器可拨号的 World 入口。
function baseURL(raw: string) {
  // 1. 入口只接受不带凭据、查询和片段的 HTTP 或 WebSocket 地址。
  if (
    typeof raw !== "string" ||
    !/^(?:https?|wss?):\/\/[^/]+/i.test(raw) ||
    /[\\\s?#]/.test(raw)
  )
    return
  const url = parseURL(raw)
  if (url?.hostname && !url.username && !url.password) return url
}

function isWorldDomain(domain: string) {
  const parts = /^(\[[0-9a-fA-F:.]+\]|[a-z0-9.-]+)(?::([0-9]+))?$/.exec(domain)
  if (!parts) return false
  const [, host, port] = parts
  if (port && (Number(port) < 1 || Number(port) > 65535)) return false
  if (host.startsWith("[")) {
    try {
      return Boolean(new URL("http://" + host).hostname)
    } catch {
      return false
    }
  }
  return (
    host.length <= 253 &&
    host
      .split(".")
      .every((label) => /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(label))
  )
}

// 设置草稿和 serve 按相同顺序选择页面来源，已运行的链接提供兜底地址。
export function getRemoteAccessPage(
  webURL: string,
  relays: string[],
  direct: string[],
  runningURL?: string
) {
  function page(raw: string) {
    try {
      const url = new URL(raw.replace(/^ws/, "http"))
      if (!["http:", "https:"].includes(url.protocol)) return undefined
      const host = url.hostname
      const local = host.startsWith("[")
        ? /^\[(?:::1?\]|f[cd]|fe[89ab])/.test(host)
        : !host.includes(".") ||
          /(?:\.local|\.localhost)$/.test(host) ||
          /^(?:127|10|0)\.|^192\.168\.|^169\.254\.|^172\.(?:1[6-9]|2[0-9]|3[01])\./.test(
            host
          )
      return { origin: url.origin, secure: url.protocol === "https:", local }
    } catch {
      return undefined
    }
  }
  if (webURL) return page(webURL)
  const relayPages = relays.map(page).filter((p) => p !== undefined)
  const directPages = direct.map(page).filter((p) => p !== undefined)
  const pages = [...relayPages, ...directPages]
  return (
    pages.find((p) => p.secure && !p.local) ??
    directPages.find((p) => p.secure) ??
    pages[0] ??
    (runningURL ? page(runningURL) : undefined)
  )
}

export function getWorldTargetName(target: WorldTarget) {
  return (
    target.name ||
    (target.node && target.domain
      ? target.node + "@" + target.domain
      : target.public_key.replace(/\+/g, "-").replace(/\//g, "_").slice(0, 8))
  )
}

export function parseWorldLink(raw: string) {
  const marker = raw.indexOf("#world=")
  if (marker < 0) throw new Error("invalid World link")
  const fields = new URLSearchParams(raw.slice(marker + 1))
  const payload = fields.get("world") ?? ""
  if (!/^[A-Za-z0-9_-]+$/.test(payload)) throw new Error("invalid World link")
  const target: WorldTarget = JSON.parse(
    decoder.decode(decode64(payload.replace(/-/g, "+").replace(/_/g, "/")))
  )
  if (
    (target.name !== undefined && typeof target.name !== "string") ||
    (target.node != null &&
      (typeof target.node !== "string" ||
        (target.node !== "" &&
          !/^[a-z0-9][a-z0-9_-]{0,62}$/.test(target.node)))) ||
    (target.domain != null &&
      (typeof target.domain !== "string" ||
        (target.domain !== "" && !isWorldDomain(target.domain)))) ||
    !/^[A-Za-z0-9+/]{43}=$/.test(target.public_key) ||
    !target.entries
  )
    throw new Error("invalid World target")
  const direct = target.entries.direct_urls ?? [],
    relays = target.entries.relays ?? []
  if (!Array.isArray(direct) || !Array.isArray(relays))
    throw new Error("missing World entries")
  if (![...direct, ...relays].every((value) => typeof value === "string"))
    throw new Error("invalid World entries")
  return {
    target,
    url: raw.slice(0, marker) + "#world=" + payload,
    token: fields.get("token") ?? "",
  }
}

// 取得浏览器可用的拨号入口，档案中的原始候选不变。
export function getWorldDialEntries(target: WorldTarget) {
  // 1. 从直连和中继分别选出浏览器支持的地址。
  const direct = (target.entries.direct_urls ?? []).filter(baseURL)
  const relays = (target.entries.relays ?? []).filter(baseURL)
  if (direct.length || relays.length) return { direct, relays }
}

const relayInstanceCount = 2
const relayInstancesTimeout = 5_000
const worldDialTimeout = 15_000
const worldDialStagger = 1_000
const worldInitializeTimeout = 10_000
const relayInstances = new Map<
  string,
  { instances: string[]; fetched: number }
>()

// 按原样的实例地址和目标的 Ed25519 公钥选出得分最高的两个实例。
export async function selectRelayInstances(instances: string[], key: Bytes) {
  const ranked = await Promise.all(
    instances.map(async (base) => ({
      base,
      score: new Uint8Array(
        await crypto.subtle.digest(
          "SHA-256",
          concat(encoder.encode("openvaala-relay-hrw/v1\0" + base + "\0"), key)
        )
      ),
    }))
  )
  function compareBytes(a: Bytes, b: Bytes) {
    for (let i = 0; i < Math.min(a.length, b.length); i++) {
      if (a[i] !== b[i]) return a[i] - b[i]
    }
    return a.length - b.length
  }
  ranked.sort(
    (a, b) =>
      compareBytes(b.score, a.score) ||
      compareBytes(encoder.encode(a.base), encoder.encode(b.base))
  )
  return ranked.slice(0, relayInstanceCount).map(({ base }) => base)
}

async function getRelayInstances(
  base: string,
  signal: AbortSignal
): Promise<string[]> {
  const cached = relayInstances.get(base)
  if (cached && Date.now() - cached.fetched < 60_000) return cached.instances
  // 取列表失败时沿用上次的列表，没有就按单实例处理；失败结果同样缓存，避免每次拨号都等超时。
  const instances =
    (await fetchRelayInstances(base, signal)) ?? cached?.instances ?? []
  if (!signal.aborted)
    relayInstances.set(base, { instances, fetched: Date.now() })
  return instances
}

// fetchRelayInstances 请求入口的实例列表；404 表示单实例，其余失败返回 undefined。
async function fetchRelayInstances(
  base: string,
  signal: AbortSignal
): Promise<string[] | undefined> {
  try {
    const url = baseURL(base)
    if (!url) return
    url.protocol = url.protocol.replace("ws", "http")
    url.pathname =
      url.pathname.replace(/\/+$/, "") + "/world/v1/relay/instances"
    const response = await fetch(getAppRequestURL(url), {
      signal: AbortSignal.any([
        signal,
        AbortSignal.timeout(relayInstancesTimeout),
      ]),
      cache: "no-store",
      credentials: "omit",
    })
    if (!response.ok && response.status !== 404) return undefined
    const instances: unknown =
      response.status === 404 ? [] : (await response.json()).instances
    if (
      !Array.isArray(instances) ||
      !instances.every((url) => typeof url === "string")
    )
      return undefined
    return instances.filter(baseURL)
  } catch {
    return undefined
  }
}

// 返回连接预算；每个 relay 入口按最多两个实例计费。
export function connectionBudget(target?: WorldTarget) {
  // 1. 普通 WebSocket 只等初始化；World 另计并行发现、拨号和错峰。
  if (!target) return 10_000
  const candidates =
    (target.entries.direct_urls?.length ?? 0) +
    (target.entries.relays?.length ?? 0) * relayInstanceCount
  return (
    relayInstancesTimeout +
    worldDialTimeout +
    worldInitializeTimeout +
    candidates * worldDialStagger
  )
}

function concat(...values: Bytes[]): Bytes {
  const out = new Uint8Array(values.reduce((n, v) => n + v.length, 0))
  let offset = 0
  for (const value of values) {
    out.set(value, offset)
    offset += value.length
  }
  return out
}

export function createWorldHello(
  id: Bytes,
  targetKey: Bytes,
  ephemeral: Bytes
) {
  return concat(new Uint8Array([3, 2, 0]), id, targetKey, ephemeral)
}

// 解压完整消息，超过明文上限即停止读取。
async function inflateWorldMessage(compressed: Bytes): Promise<Bytes> {
  // 1. 按块累加长度，超限时取消解压流。
  const reader = new Blob([compressed])
    .stream()
    .pipeThrough(new DecompressionStream("deflate-raw"))
    .getReader()
  const chunks: Bytes[] = []
  let size = 0
  for (;;) {
    const { value, done } = await reader.read()
    if (done) return concat(...chunks)
    size += value.length
    if (size > messageLimit) {
      await reader.cancel()
      throw new Error("world message exceeds limit")
    }
    chunks.push(value)
  }
}

// 核对节点在 ready 中的签名，派生收发两个方向的消息密钥。
export async function openWorldChannel(
  privateKey: CryptoKey,
  hello: Bytes,
  ready: Bytes
) {
  const api = crypto.subtle
  const signer = await api.importKey(
    "raw",
    hello.slice(19, 51),
    "Ed25519",
    false,
    ["verify"]
  )
  const ephemeral = ready.slice(0, 32)
  if (
    ready.length !== 96 ||
    !(await api.verify(
      "Ed25519",
      signer,
      ready.slice(32),
      concat(protocol, hello, ephemeral)
    ))
  )
    throw new Error("invalid world ready signature")
  const peer = await api.importKey("raw", ephemeral, "X25519", false, [])
  const shared = await api.deriveBits(
    { name: "X25519", public: peer },
    privateKey,
    256
  )
  const material = await api.importKey("raw", shared, "HKDF", false, [
    "deriveBits",
  ])
  const id = hello.slice(3, 19)
  const keys = await api.deriveBits(
    {
      name: "HKDF",
      hash: "SHA-256",
      salt: id,
      info: concat(protocol, hello, ready),
    },
    material,
    512
  )
  const sendKey = await api.importKey(
    "raw",
    keys.slice(0, 32),
    "AES-GCM",
    false,
    ["encrypt"]
  )
  const recvKey = await api.importKey("raw", keys.slice(32), "AES-GCM", false, [
    "decrypt",
  ])
  let sent = 0n,
    received = 0n
  function params(sequence: bigint) {
    const iv = new Uint8Array(12)
    new DataView(iv.buffer).setBigUint64(4, sequence, true)
    return { name: "AES-GCM", iv, additionalData: id }
  }
  return {
    async encrypt(plain: Bytes) {
      // 1. 大消息仅在 deflate-raw 更短时使用压缩，标记随数据一起加密。
      if (plain.length > messageLimit || sent === 0xffffffffffffffffn)
        throw new Error("world message exceeds limit")
      const aes = params(++sent)
      let payload = plain
      let compression = 0
      if (plain.length > compressionThreshold) {
        const compressed = new Uint8Array(
          await new Response(
            new Blob([plain])
              .stream()
              .pipeThrough(new CompressionStream("deflate-raw"))
          ).arrayBuffer()
        )
        if (compressed.length < plain.length) {
          payload = compressed
          compression = 1
        }
      }
      return concat(
        aes.iv.slice(4),
        new Uint8Array(
          await api.encrypt(
            aes,
            sendKey,
            concat(new Uint8Array([compression]), payload)
          )
        )
      )
    },
    async decrypt(frame: Bytes) {
      // 1. 验证帧长度和序号，再按认证过的标记还原明文。
      if (
        frame.length < 25 ||
        frame.length > frameLimit ||
        new DataView(frame.buffer, frame.byteOffset).getBigUint64(0, true) !==
          received + 1n
      )
        throw new Error("invalid world frame")
      const payload = new Uint8Array(
        await api.decrypt(params(++received), recvKey, frame.subarray(8))
      )
      switch (payload[0]) {
        case 0:
          return payload.subarray(1)
        case 1:
          return inflateWorldMessage(payload.subarray(1))
        default:
          throw new Error("invalid world compression flag")
      }
    },
  }
}

// WorldTransport 先发送令牌再开放 RPC 写入，认证回复读完后才交付 RPC 回复。
export class WorldTransport implements WebSocketLike {
  onopen: WebSocketLike["onopen"] = null
  onmessage: WebSocketLike["onmessage"] = null
  onclose: WebSocketLike["onclose"] = null
  route?: WorldConnectionRoute
  private socket?: WebSocket
  private channel?: Awaited<ReturnType<typeof openWorldChannel>>
  private readonly routeRace = new AbortController()
  private writes = Promise.resolve()
  private queuedWrites = 0
  private stopped = false

  constructor(target: WorldTarget, token: string) {
    void this.connect(target, token).catch(() => this.finish())
  }

  send(data: string | Bytes) {
    const bytes = typeof data === "string" ? encoder.encode(data) : data
    this.queuedWrites += bytes.byteLength
    this.writes = this.writes
      .then(async () => {
        if (this.stopped) return
        const frame = await this.channel!.encrypt(bytes)
        if (!this.stopped) this.socket!.send(frame)
      })
      .catch(() => this.finish())
      .finally(() => {
        this.queuedWrites -= bytes.byteLength
      })
  }

  // 还有待加密或待发送的帧吗？
  get bufferedAmount(): number {
    // 1. 同时计入加密队列和底层 socket 的积压。
    return this.queuedWrites + (this.socket?.bufferedAmount ?? 0)
  }

  close() {
    this.finish()
  }

  private finish(code = 1006, reason = "") {
    if (this.stopped) return
    this.stopped = true
    this.route = undefined
    this.routeRace.abort()
    this.socket?.close()
    this.onclose?.(new CloseEvent("close", { code, reason }))
  }

  // 竞速建立加密通道，只在最先完成握手的线路认证和处理消息。
  private async connect(target: WorldTarget, token: string) {
    // 1. 直连地址先入队，发现出的 relay 实例加入同一队列。
    const key = decode64(target.public_key)
    const candidates = getWorldDialEntries(target)
    if (!candidates) throw new Error("no usable World entries")
    const routes: WorldConnectionRoute[] = candidates.direct.map((url) => ({
      kind: "direct",
      url,
    }))
    const entries = candidates.relays
    const { signal } = this.routeRace
    const failures: string[] = []
    let discovering = entries.length
    let dialing = 0
    let lastDialAttempt = 0
    let nextDialTimer: ReturnType<typeof setTimeout> | undefined
    const winner = await new Promise<
      | {
          route: WorldConnectionRoute
          transport: Awaited<ReturnType<WorldTransport["tryRoute"]>>
        }
      | undefined
    >((resolve) => {
      signal.addEventListener(
        "abort",
        () => {
          clearTimeout(nextDialTimer)
          resolve(undefined)
        },
        { once: true }
      )

      // 2. 每秒拨一个候选；上一个候选失败时立即补拨。
      const dialNext = () => {
        if (signal.aborted) return
        if (routes.length === 0) {
          if (discovering === 0 && dialing === 0)
            this.finish(
              4004,
              [
                `world_target_unreachable: ${getWorldTargetName(target)}`,
                ...failures,
              ].join("\n")
            )
          return
        }
        const route = routes.shift()!
        const dialAttempt = ++lastDialAttempt
        dialing++
        nextDialTimer = setTimeout(() => {
          nextDialTimer = undefined
          dialNext()
        }, worldDialStagger)
        void this.tryRoute(route, target, key, signal).then(
          (transport) => {
            if (signal.aborted) {
              transport.socket.close()
              return
            }
            resolve({ route, transport })
            this.routeRace.abort()
          },
          (error: unknown) => {
            if (signal.aborted) return
            dialing--
            const address =
              route.kind === "direct"
                ? `direct ${route.url}`
                : `relay ${route.instance} (${route.entry})`
            failures.push(
              `${address}: ${error instanceof Error ? error.message : String(error)}`
            )
            if (dialAttempt === lastDialAttempt) {
              clearTimeout(nextDialTimer)
              nextDialTimer = undefined
            }
            if (nextDialTimer === undefined) dialNext()
          }
        )
      }

      const discover = async (entry: string) => {
        try {
          const instances = await getRelayInstances(entry, signal)
          if (signal.aborted) return
          const selected = instances.length
            ? await selectRelayInstances(instances, key)
            : [entry]
          for (const instance of selected)
            routes.push({ kind: "relay", entry, instance })
        } catch (error) {
          failures.push(`relay ${entry}: ${String(error)}`)
        } finally {
          discovering--
          if (nextDialTimer === undefined) dialNext()
        }
      }
      dialNext()
      for (const entry of entries) void discover(entry)
    })
    if (!winner) return
    if (this.stopped) {
      winner.transport.socket.close()
      return
    }

    // 3. 接管胜出的 socket，再认证和初始化。
    const {
      route,
      transport: { socket, channel, read },
    } = winner
    this.socket = socket
    this.channel = channel
    const initializeTimer = setTimeout(
      () => this.finish(),
      worldInitializeTimeout
    )
    try {
      socket.send(
        await channel.encrypt(encoder.encode(JSON.stringify({ token })))
      )
      if (this.stopped) return
      const initialized = this.onopen?.(new Event("open"))
      const result = JSON.parse(
        decoder.decode(await channel.decrypt(await read()))
      )
      if (result.error === "unauthorized") {
        this.finish(4401, "unauthorized")
        return
      }
      if (result.ok !== true)
        throw new Error("invalid World authentication response")
      if (this.stopped) return
      this.route = route
      void Promise.resolve(initialized).then(
        () => clearTimeout(initializeTimer),
        () => this.finish()
      )
      while (!this.stopped) {
        const data = await channel.decrypt(await read())
        this.onmessage?.(new MessageEvent("message", { data }))
      }
    } finally {
      clearTimeout(initializeTimer)
    }
  }

  // 拨一条线路并完成端到端握手；失败或取消时关闭该线路。
  private async tryRoute(
    route: WorldConnectionRoute,
    target: WorldTarget,
    key: Bytes,
    signal: AbortSignal
  ) {
    // 1. 根据候选构造拨号地址并打开 WebSocket。
    const direct = route.kind === "direct"
    const url = baseURL(direct ? route.url : route.instance)
    if (!url) throw new Error("invalid World URL")
    url.protocol = url.protocol.replace("http", "ws")
    const suffix = direct ? "/world/v1/direct" : "/world/v1/relay/dial"
    const prefix = url.pathname.replace(/\/+$/, "")
    url.pathname = prefix.endsWith(suffix) ? prefix : prefix + suffix
    url.searchParams.set(
      "target",
      target.public_key
        .replace(/\+/g, "-")
        .replace(/\//g, "_")
        .replace(/=+$/, "")
    )
    if (direct) url.searchParams.set("purpose", "rpc")
    const socket = new WebSocket(url)
    socket.binaryType = "arraybuffer"
    let closeError: Error
    let rejectOpen!: (error: Error) => void
    const opened = new Promise<void>((resolve, reject) => {
      rejectOpen = reject
      socket.onopen = () => resolve()
      socket.onerror = () => reject(new Error("world socket unavailable"))
    })
    const frames = new ReadableStream<Bytes>({
      start(controller) {
        socket.onmessage = ({ data }) => {
          if (data instanceof ArrayBuffer && data.byteLength <= frameLimit)
            controller.enqueue(new Uint8Array(data))
          else socket.close()
        }
        socket.onclose = ({ code, reason }) => {
          closeError = new Error(
            `world socket closed (${code}${reason ? ": " + reason : ""})`
          )
          rejectOpen(closeError)
          controller.close()
        }
      },
    }).getReader()
    const read = async () => {
      const frame = await frames.read()
      if (frame.done) throw closeError
      return frame.value
    }
    async function handshake() {
      await opened
      const ephemeral = (await crypto.subtle.generateKey("X25519", true, [
        "deriveBits",
      ])) as CryptoKeyPair
      const publicKey = new Uint8Array(
        await crypto.subtle.exportKey("raw", ephemeral.publicKey)
      )
      const hello = createWorldHello(
        crypto.getRandomValues(new Uint8Array(16)),
        key,
        publicKey
      )
      socket.send(hello)
      const ready = await read().catch(() => {
        throw new Error(i18n.t("connection.worldHandshakeIncomplete"))
      })
      if (ready.length === 1)
        throw new Error(
          i18n.t("connection.worldVersionMismatch", { version: ready[0] })
        )
      return openWorldChannel(ephemeral.privateKey, hello, ready)
    }
    // 2. 等待签名握手、超时或竞速取消。
    let timer: ReturnType<typeof setTimeout> | undefined
    let cancel!: () => void
    const deadline = new Promise<never>((_, reject) => {
      cancel = () => reject(signal.reason)
      signal.addEventListener("abort", cancel, { once: true })
      timer = setTimeout(
        () => reject(new Error("world handshake timed out")),
        worldDialTimeout
      )
    })
    try {
      const channel = await Promise.race([handshake(), deadline])
      return { socket, channel, read }
    } catch (error) {
      // 3. 失败候选不交给认证，关闭 socket 并结束读帧。
      socket.onopen = null
      socket.onerror = null
      socket.onmessage = null
      socket.onclose = null
      closeError = error instanceof Error ? error : new Error(String(error))
      rejectOpen(closeError)
      void frames.cancel()
      socket.close()
      throw error
    } finally {
      signal.removeEventListener("abort", cancel)
      clearTimeout(timer)
    }
  }
}
