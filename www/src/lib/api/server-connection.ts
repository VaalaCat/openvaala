import {
  getAppProxyBase,
  getAppRequestURL,
  isOpenVaalaAppHost,
} from "./app-bridge"
import { atom, computed } from "nanostores"
import packageInfo from "../../../package.json" with { type: "json" }
import { RpcError, rpcConnectionLostCode } from "../rpc-error"
import {
  decodeBrowserFrame,
  encodeDesktopStream,
  encodeDesktopPreviewAck,
  decodeMuxFrame,
  MaxDesktopStreamPayload,
  StreamKindDesktop,
  StreamKindDesktopPreview,
  MuxVersion,
  type BrowserImage,
} from "./mux"
import {
  ErrorCodeInvalidRequest,
  ErrorCodeMethodNotFound,
  PingMethod,
  ProtocolVersion,
  type BrowserAttachResult,
  type DesktopAttachResult,
  type DesktopDetachParams,
  type ClientNotificationParams,
  type ConversationID,
  type JSONRPCMessage,
  type InitializeResult,
  type MethodParams,
  type MethodResult,
  type NotificationParams,
} from "./protocol.gen"
import {
  WorldTransport,
  connectionBudget,
  getWorldDialEntries,
  parseWorldLink,
  type WorldConnectionRoute,
  type WorldTarget,
} from "./world-transport"
import type { ServerEntry } from "./servers"

// ConnectionState 描述页面和 serve 的连接：unauthorized 和 incompatible 要用户处理，不再自动重连
export type ConnectionState =
  "connecting" | "connected" | "reconnecting" | "unauthorized" | "incompatible"

// RpcFrame 是 RPC 记录里的一帧：发出或收到的请求、响应、通知
export interface RpcFrame {
  direction: "sent" | "received"
  // 响应帧的 method 取自对应的请求
  method?: string
  id?: number
  time: number
  size: number
  // 终端输入输出帧带着键入内容和屏幕输出，不记 payload，只留方法、方向和字节数
  payload: unknown
}

// ServerNotification 是 serve 推送的一条通知，按 method 区分参数类型
export type ServerNotification = {
  [M in keyof NotificationParams]: { method: M; params: NotificationParams[M] }
}[keyof NotificationParams]

// GlobalServerNotification 是不属于某个对话的服务端通知。
export type GlobalServerNotification = Exclude<
  ServerNotification,
  { params: { conversation_id: ConversationID } }
>

// WebSocketLike 是 ServerConnection 用到的 WebSocket 能力，浏览器的 WebSocket 满足它
export interface WebSocketLike {
  readonly bufferedAmount: number
  send(data: string | Uint8Array<ArrayBuffer>): void
  close(): void
  onopen: ((event: Event) => void | Promise<void>) | null
  onmessage: ((event: MessageEvent) => void) | null
  onclose: ((event: CloseEvent) => void) | null
}

type ConnectionEntry = ServerEntry & { worldTarget?: WorldTarget }

// ServerConnectionDeps 是连接依赖的外部能力，测试用内存实现替换
export interface ServerConnectionDeps {
  createTransport(entry: ConnectionEntry): WebSocketLike
  fetch: typeof fetch
  setTimeout(callback: () => void, delayMs: number): unknown
  clearTimeout(handle: unknown): void
  now?(): number
  random?(): number
}

// 等待回复的请求
interface PendingCall {
  method: string
  onReply?(result: unknown): void
  resolve(result: unknown): void
  reject(error: RpcError): void
}

const defaultDeps: ServerConnectionDeps = {
  createTransport: (entry) => {
    if (!isOpenVaalaAppHost() && entry.worldTarget)
      return new WorldTransport(entry.worldTarget, entry.token)
    const socket = new WebSocket(
      isOpenVaalaAppHost()
        ? getAppRequestURL(
            new URL("ws://127.0.0.1/api/v1/openvaala"),
            entry.url
          ).href
        : `${entry.url}?token=${encodeURIComponent(entry.token)}`
    )
    socket.binaryType = "arraybuffer"
    return socket
  },
  // 包一层，保证 fetch 以全局对象为 this 调用
  fetch: (input, init) => fetch(input, init),
  setTimeout: (callback, delayMs) => setTimeout(callback, delayMs),
  clearTimeout: (handle) =>
    clearTimeout(handle as ReturnType<typeof setTimeout>),
}
const connectionAttemptTimeoutMs = 10_000
const desktopPreviewConnections = 4
const maxDesktopPreviewPayload = 8 << 10
const heartbeatIdleMs = 15_000
const heartbeatTimeoutMs = 10_000
const heartbeatTimerLatenessMs = 2_000
const maxRpcLogFrames = 2000
// 这两个方法的帧里是终端的原始数据，RPC 记录只留方法、方向和字节数
const terminalDataMethods = new Set<string>([
  "terminal/input",
  "terminal/output",
])
const textEncoder = new TextEncoder()
const textDecoder = new TextDecoder()

// ServerConnection 保存页面和一个 serve 之间的 WebSocket 连接：握手、请求与响应、通知分发、断线重连和 RPC 记录。
export class ServerConnection {
  readonly entry: ConnectionEntry
  readonly $status = atom<{
    state: ConnectionState
    reason?: string
    route?: WorldConnectionRoute
  }>({
    state: "connecting",
  })
  readonly $state = computed(this.$status, ({ state }) => state)
  // 只有 project/list 返回方法不存在才标为旧版；连接故障不改变这个判断。
  readonly $projectListUnsupported = atom(false)
  // 连上之后才有值，之后断线重连也保留
  readonly $identity = atom<InitializeResult | undefined>(undefined)
  readonly $serverID = computed(this.$identity, (result) =>
    result && isOpenVaalaAppHost()
      ? (this.entry.serverID ?? result.server_id)
      : result?.server_id
  )
  readonly proxyBase?: string
  readonly $rpcLog = atom<RpcFrame[]>([])
  // RPC 记录是否暂停？暂停期间收发的帧不记
  readonly $isRpcLogPaused = atom(false)
  // 用户点击触发或加入的连接尝试是否尚未结束？
  readonly $isManualReconnectPending = atom(false)
  private readonly deps: ServerConnectionDeps
  // 当前这次 run 正在使用的 WebSocket，握手完成前也有值
  private socket: WebSocketLike | undefined
  // 每次 run 加一，stop 也加一，让上一次 run 遗留的异步结果自己作废
  private runID = 0
  private isRunning = false
  private attemptID = 0
  private attemptTimer: unknown
  private reconnectTimer: unknown
  private heartbeatTimer: unknown
  private heartbeatPending = false
  private failedHeartbeats = 0
  private lastSentAt = 0
  private authProbeController: AbortController | undefined
  private authProbeTimer: unknown
  // 最近一次连上之后连续失败的连接次数，决定重连等待多久
  private failedConnectionAttempts = 0
  private nextRequestID = 1
  private readonly pendingCalls = new Map<number, PendingCall>()
  // 本连接的浏览器接入和桌面流。
  private readonly frameStreams = new Map<number, string>()
  private readonly desktopStreams = new Set<number>()
  private desktopPreview?: {
    desktopID: string
    receive(bytes: Uint8Array<ArrayBuffer>): void
  }
  private readonly browserFrameHandlers = new Set<
    (attachmentID: string, image: BrowserImage) => void
  >()
  private readonly desktopByteHandlers = new Set<
    (streamID: number, bytes: Uint8Array<ArrayBuffer>) => void
  >()
  private readonly notificationHandlers = new Map<
    ConversationID,
    Set<(notification: ServerNotification) => void>
  >()
  private readonly connectedHandlers = new Set<() => void>()
  private readonly serverNotificationHandlers = new Set<
    (notification: GlobalServerNotification) => void
  >()

  constructor(
    entry: ConnectionEntry,
    deps: ServerConnectionDeps = defaultDeps
  ) {
    this.entry = entry
    if (entry.url.includes("#world=") && !entry.worldTarget) {
      try {
        const { target } = parseWorldLink(entry.url)
        if (!getWorldDialEntries(target))
          throw new Error("no usable World entries")
        this.entry = { ...entry, worldTarget: target }
      } catch {
        this.$status.set({
          state: "reconnecting",
          reason: "Invalid World link",
        })
      }
    }
    this.proxyBase = getAppProxyBase(entry.url)
    this.deps = deps
  }

  // 更新下次拨号使用的 World 入口，沿用当前连接和订阅。
  updateWorldTarget(url: string, worldTarget: WorldTarget): void {
    this.entry.url = url
    this.entry.worldTarget = worldTarget
  }

  // 建立连接并保持到返回的函数被调用；断线按退避重连
  run(): () => void {
    // 1. 登记这一次运行并开始连接。
    if (this.entry.url.includes("#world=") && !this.entry.worldTarget)
      return () => {}
    if (this.isRunning) this.stop(this.runID)
    const runID = ++this.runID
    this.isRunning = true
    this.failedConnectionAttempts = 0
    globalThis.window?.addEventListener("online", this.handleOnline)
    globalThis.document?.addEventListener(
      "visibilitychange",
      this.handleVisibilityChange
    )
    this.connect(runID)
    // 2. 返回结束这一次运行的函数。
    return () => this.stop(runID)
  }

  // 跳过退避开始连接；正在连接时加入同一次尝试，已连接或停止时不操作。
  reconnect(): void {
    // 1. 仅对普通断线发起手动尝试。
    const state = this.$state.get()
    if (
      !this.isRunning ||
      state === "connected" ||
      state === "unauthorized" ||
      state === "incompatible"
    )
      return
    this.$isManualReconnectPending.set(true)
    if (this.socket) return
    // 2. 取消等待及鉴权探测，立即开始一次新尝试。
    if (this.reconnectTimer !== undefined) {
      this.deps.clearTimeout(this.reconnectTimer)
      this.reconnectTimer = undefined
    }
    this.cancelAuthProbe()
    this.connect(this.runID)
  }

  // 发出一个请求并等待回复；没连上时立即以「连接已断开」失败
  call<M extends keyof MethodParams>(
    method: M,
    params: MethodParams[M],
    onAttached?: (result: MethodResult[M]) => void
  ): Promise<MethodResult[M]> {
    const socket = this.socket
    if (!socket || this.$state.get() !== "connected")
      return Promise.reject(
        new RpcError(rpcConnectionLostCode, "connection lost", method)
      )
    if (method === "browser/detach")
      this.removeFrameStream(
        (params as MethodParams["browser/detach"]).attachment_id
      )
    if (
      method === "desktop/detach" &&
      !this.desktopStreams.delete((params as DesktopDetachParams).stream_id)
    )
      return Promise.resolve({} as MethodResult[M])
    return this.sendRequest(
      socket,
      method,
      params,
      onAttached && ((result) => onAttached(result as MethodResult[M]))
    )
  }

  // 把已登记的桌面流按线上段长发送，不记录原始输入。
  sendDesktop(streamID: number, bytes: Uint8Array): void {
    const socket = this.socket
    if (!socket || !this.desktopStreams.has(streamID)) return
    for (
      let offset = 0;
      offset < bytes.length;
      offset += MaxDesktopStreamPayload
    ) {
      this.lastSentAt = (this.deps.now ?? Date.now)()
      socket.send(
        encodeDesktopStream(
          streamID,
          bytes.subarray(offset, offset + MaxDesktopStreamPayload)
        )
      )
    }
  }

  // 发出一个不带编号的通知，不等回复；没连上时丢弃
  notify<M extends keyof ClientNotificationParams>(
    method: M,
    params: ClientNotificationParams[M]
  ): void {
    const socket = this.socket
    if (!socket || this.$state.get() !== "connected") return
    this.writeFrame(socket, { method, params })
  }

  // initialize 返回的 server_id；只在连上之后调用，之前调用直接抛错。
  getServerID(): string {
    const serverID = this.$serverID.get()
    if (serverID === undefined)
      throw new Error("server connection is not initialized")
    return serverID
  }

  // 登记某个对话的通知处理：对话订阅和 Session 订阅的通知都按 conversation_id 交给它；返回取消登记的函数
  listen(
    conversationID: ConversationID,
    handler: (notification: ServerNotification) => void
  ): () => void {
    const handlers = this.notificationHandlers.get(conversationID) ?? new Set()
    handlers.add(handler)
    this.notificationHandlers.set(conversationID, handlers)
    return () => {
      handlers.delete(handler)
      if (handlers.size === 0) this.notificationHandlers.delete(conversationID)
    }
  }

  // 登记无 conversation_id 的服务器通知；返回取消登记的函数。
  listenServer(
    handler: (notification: GlobalServerNotification) => void
  ): () => void {
    // 1. 登记处理函数并返回清理入口。
    this.serverNotificationHandlers.add(handler)
    return () => this.serverNotificationHandlers.delete(handler)
  }

  // 登记浏览器画面的订阅，返回退订入口。
  listenBrowserFrames(
    handler: (attachmentID: string, image: BrowserImage) => void
  ): () => void {
    // 1. 登记并在退订时移除此订阅。
    this.browserFrameHandlers.add(handler)
    return () => this.browserFrameHandlers.delete(handler)
  }

  // 登记桌面字节的订阅，返回退订入口。
  listenDesktopBytes(
    handler: (streamID: number, bytes: Uint8Array<ArrayBuffer>) => void
  ): () => void {
    // 1. 登记并在退订时移除此订阅。
    this.desktopByteHandlers.add(handler)
    return () => this.desktopByteHandlers.delete(handler)
  }

  // 连上（含重连后）时调用；返回取消登记的函数
  // 为这次桌面打开专用连接，沿用登录、World 路由、心跳和退避。
  openDesktopPreview(
    desktopID: string,
    receive: (bytes: Uint8Array<ArrayBuffer>) => void
  ): () => void {
    const stop = Array.from({ length: desktopPreviewConnections }, () => {
      const connection = new ServerConnection({ ...this.entry }, this.deps)
      connection.desktopPreview = { desktopID, receive }
      return connection.run()
    })
    return () => {
      for (const close of stop) close()
    }
  }

  onConnected(handler: () => void): () => void {
    this.connectedHandlers.add(handler)
    return () => this.connectedHandlers.delete(handler)
  }

  // 等待连接恢复；停止或需要用户处理的状态返回 false。
  async waitForReconnect(): Promise<boolean> {
    // 1. 已连上或不会继续重连时直接返回。
    const state = this.$state.get()
    if (state === "connected") return true
    if (!this.isRunning || state === "unauthorized" || state === "incompatible")
      return false

    // 2. 监听完整状态，连接停止时即使仍显示断开也结束等待。
    return new Promise((resolve) => {
      const stopListening = this.$status.listen(({ state }) => {
        if (
          this.isRunning &&
          (state === "connecting" || state === "reconnecting")
        )
          return
        stopListening()
        resolve(state === "connected")
      })
    })
  }

  setRpcLogPaused(paused: boolean): void {
    this.$isRpcLogPaused.set(paused)
  }

  clearRpcLog(): void {
    this.$rpcLog.set([])
  }

  // 打开一条 WebSocket，握手、消息和断开都交给对应的处理函数
  private connect(runID: number): void {
    // 1. 为本次 socket 和 initialize 登记共同期限。
    if (this.failedConnectionAttempts === 0)
      this.$status.set({ state: "connecting" })
    const attemptID = ++this.attemptID
    const socket = this.deps.createTransport(this.entry)
    this.socket = socket
    socket.onopen = () => this.handleOpen(socket)
    socket.onmessage = (event) => this.handleMessage(socket, event)
    socket.onclose = (event) =>
      this.handleClose(socket, runID, attemptID, event)
    this.attemptTimer = this.deps.setTimeout(() => {
      if (
        runID !== this.runID ||
        attemptID !== this.attemptID ||
        this.socket !== socket ||
        this.$state.get() === "connected"
      )
        return
      this.handleClose(socket, runID, attemptID)
    }, connectionBudget(this.entry.worldTarget))
  }

  // 连接建立后发 initialize；成功才算连上，协议版本不一致时不再重连
  private async handleOpen(socket: WebSocketLike): Promise<void> {
    // 1. 发出 initialize 并等待回复。
    if (this.socket !== socket) return
    let result: InitializeResult
    try {
      result = await this.sendRequest(socket, "initialize", {
        client_info: { name: "openvaala-web", version: packageInfo.version },
        protocol_version: ProtocolVersion,
      })
      if (this.desktopPreview && this.socket === socket) {
        await this.sendRequest(socket, "desktop/join", {
          desktop_id: this.desktopPreview.desktopID,
        })
      }
    } catch (error) {
      // 2. 失败：连接已经断开的由 handleClose 处理；协议版本不一致停止重连；其他错误关闭连接后重连。
      if (this.socket !== socket) return
      if (error instanceof RpcError && error.code === ErrorCodeInvalidRequest) {
        this.clearAttemptTimer()
        this.detachSocket(socket)
        this.$isManualReconnectPending.set(false)
        this.$status.set({ state: "incompatible" })
        return
      }
      socket.close()
      return
    }
    // 3. 成功：记下 server_id，改成已连上并通知等待连接的处理函数。
    if (this.socket !== socket) return
    this.clearAttemptTimer()
    this.$isManualReconnectPending.set(false)
    this.failedConnectionAttempts = 0
    this.$identity.set(result)
    const route = socket instanceof WorldTransport ? socket.route : undefined
    this.$status.set({ state: "connected", ...(route && { route }) })
    this.scheduleHeartbeat(socket)
    for (const handler of [...this.connectedHandlers]) handler()
  }

  // 收到一帧：响应交给等待的请求，通知交给对应对话的处理函数
  private handleMessage(socket: WebSocketLike, event: MessageEvent): void {
    // 1. 按当前连接消息的首字节分流。
    if (this.socket !== socket) return
    this.failedHeartbeats = 0
    if (this.heartbeatPending) {
      this.heartbeatPending = false
      this.scheduleHeartbeat(socket)
    }
    let text: string
    if (typeof event.data === "string") {
      if (!event.data.startsWith("{")) return
      text = event.data
    } else {
      const data =
        event.data instanceof ArrayBuffer
          ? new Uint8Array(event.data)
          : event.data instanceof Uint8Array &&
              event.data.buffer instanceof ArrayBuffer
            ? new Uint8Array(
                event.data.buffer,
                event.data.byteOffset,
                event.data.byteLength
              )
            : undefined
      if (!data) return
      if (data[0] === MuxVersion) {
        this.handleMuxFrame(data)
        return
      }
      if (data[0] !== 0x7b) return
      text = textDecoder.decode(data)
    }
    let message: JSONRPCMessage
    try {
      message = JSON.parse(text)
    } catch {
      return
    }
    // 2. 带编号的是响应：按编号对回等待的请求。
    if (typeof message.id === "number") {
      const pending = this.pendingCalls.get(message.id)
      this.recordFrame(
        "received",
        text,
        !pending ||
          [
            "world/admin/createToken",
            "server/resetToken",
            "world/getStatus",
            "config/setWorld",
          ].includes(pending.method)
          ? undefined
          : message,
        pending?.method,
        message.id
      )
      if (!pending) return
      this.pendingCalls.delete(message.id)
      if (pending.method === "project/list") {
        if (!message.error) this.$projectListUnsupported.set(false)
        else if (message.error.code === ErrorCodeMethodNotFound)
          this.$projectListUnsupported.set(true)
      }
      if (message.error)
        pending.reject(
          new RpcError(
            message.error.code,
            message.error.message,
            pending.method,
            message.error.data
          )
        )
      else {
        if (pending.method === "browser/attach") {
          const result = message.result as BrowserAttachResult
          this.frameStreams.set(result.stream_id, result.attachment_id)
        } else if (pending.method === "desktop/attach") {
          const streamID = (message.result as DesktopAttachResult | undefined)
            ?.stream_id
          if (
            !streamID ||
            !Number.isInteger(streamID) ||
            streamID < 0 ||
            streamID > 0xffffffff ||
            this.desktopStreams.has(streamID)
          ) {
            pending.reject(
              new RpcError(
                ErrorCodeInvalidRequest,
                "invalid desktop stream ID",
                pending.method
              )
            )
            return
          }
          this.desktopStreams.add(streamID)
        }
        pending.onReply?.(message.result)
        pending.resolve(message.result)
      }
      return
    }
    // 3. 其余是通知：按 params.conversation_id 交给登记过的处理函数。
    this.recordFrame("received", text, message, message.method)
    const conversationID = (
      message.params as { conversation_id?: unknown } | undefined
    )?.conversation_id
    if (typeof conversationID !== "string") {
      const notification = message as unknown as GlobalServerNotification
      if (notification.method === "browser/closed")
        this.removeFrameStream(notification.params.attachment_id)
      if (
        notification.method === "desktop/closed" &&
        !this.desktopStreams.delete(notification.params.stream_id)
      )
        return
      for (const handler of [...this.serverNotificationHandlers])
        handler(notification)
      return
    }
    const notification = message as unknown as ServerNotification
    for (const handler of [
      ...(this.notificationHandlers.get(conversationID) ?? []),
    ])
      handler(notification)
  }

  // 按画面种类交给浏览器或桌面的订阅方。
  private handleMuxFrame(data: Uint8Array<ArrayBuffer>): void {
    // 1. 找到原接入。
    const frame = decodeMuxFrame(data)
    if (!frame) return
    if (frame.kind === StreamKindDesktopPreview) {
      if (
        this.desktopPreview &&
        this.socket &&
        frame.streamID === 1 &&
        frame.payload.length > 0 &&
        frame.payload.length <= maxDesktopPreviewPayload
      ) {
        this.lastSentAt = (this.deps.now ?? Date.now)()
        this.socket.send(encodeDesktopPreviewAck())
        this.desktopPreview.receive(frame.payload)
      }
      return
    }
    if (frame.kind === StreamKindDesktop) {
      if (
        !this.desktopStreams.has(frame.streamID) ||
        !frame.payload.length ||
        frame.payload.length > MaxDesktopStreamPayload
      )
        return
      for (const handler of this.desktopByteHandlers)
        handler(frame.streamID, frame.payload)
      return
    }
    const attachmentID = this.frameStreams.get(frame.streamID)
    if (attachmentID) this.handleBrowserMuxFrame(attachmentID, frame.payload)
  }

  // 接收原接入的图片，确认后交给订阅方。
  private handleBrowserMuxFrame(
    attachment_id: string,
    payload: Uint8Array<ArrayBuffer>
  ): void {
    // 1. 元信息损坏时解绑并报告该接入已断开。
    const image = decodeBrowserFrame(payload)
    if (!image) {
      void this.call("browser/detach", { attachment_id }).catch(() => undefined)
      for (const handler of [...this.serverNotificationHandlers])
        handler({
          method: "browser/closed",
          params: { attachment_id, reason: "browser stream disconnected" },
        })
      return
    }
    // 2. 确认序号，再交付原始图片。
    this.notify("browser/send", {
      attachment_id,
      payload: { type: "ack", seq: image.seq },
    })
    for (const handler of [...this.browserFrameHandlers])
      handler(attachment_id, image)
  }

  // 删除本连接中接入对应的图片流。
  private removeFrameStream(attachmentID: string): void {
    // 1. 找到接入并移除它的流号。
    for (const [streamID, id] of this.frameStreams) {
      if (id !== attachmentID) continue
      this.frameStreams.delete(streamID)
      break
    }
  }

  // 连接断开或超时：未回复的请求失败，结束手动尝试，再探测鉴权并退避重连。
  private handleClose(
    socket: WebSocketLike,
    runID: number,
    attemptID: number,
    event?: CloseEvent
  ): void {
    // 1. 结束本次连接尝试并关闭 socket。
    if (this.socket !== socket) return
    this.clearAttemptTimer()
    this.detachSocket(socket)
    this.$isManualReconnectPending.set(false)
    if (event?.code === 4401) {
      this.$status.set({ state: "unauthorized" })
      return
    }
    this.$status.set({
      state: "reconnecting",
      reason: event?.code === 4004 ? event.reason : undefined,
    })
    this.failedConnectionAttempts++
    // 2. 查 token 是否有效，再安排下一次连接。
    void this.scheduleReconnect(runID, attemptID)
  }

  // 探测 token 后按退避等待；旧尝试的探测和计时结果不再生效。
  private async scheduleReconnect(
    runID: number,
    attemptID: number
  ): Promise<void> {
    // 1. WebSocket 握手失败后用普通请求探测 401。
    const isTokenRejected =
      !this.entry.worldTarget && (await this.isTokenRejected())
    if (runID !== this.runID || attemptID !== this.attemptID || !this.isRunning)
      return
    if (isTokenRejected) {
      this.$status.set({ state: "unauthorized" })
      return
    }
    // 2. 其他结果继续退避重连。
    this.reconnectTimer = this.deps.setTimeout(
      () => {
        if (
          runID !== this.runID ||
          attemptID !== this.attemptID ||
          !this.isRunning
        )
          return
        this.reconnectTimer = undefined
        this.connect(runID)
      },
      getReconnectDelay(
        this.failedConnectionAttempts,
        this.deps.random ?? Math.random
      )
    )
  }

  // 浏览器恢复联网时跳过重连等待。
  private readonly handleOnline = () => {
    // 1. 正在退避时立即重连。
    if (this.reconnectTimer !== undefined) this.reconnect()
  }

  // 页面回到前台时检查现有连接，或跳过重连等待。
  private readonly handleVisibilityChange = () => {
    // 1. 只处理变为可见的事件。
    if (document.visibilityState !== "visible") return
    if (this.reconnectTimer !== undefined) this.reconnect()
    else if (
      this.socket &&
      this.$state.get() === "connected" &&
      !this.heartbeatPending
    )
      this.sendHeartbeat(this.socket)
  }

  // 按上次发出的消息安排下一次空闲探测。
  private scheduleHeartbeat(socket: WebSocketLike): void {
    // 1. 等待上行空闲；计时期间若又发出消息，按实际发出时间重算。
    this.clearHeartbeatTimer()
    const now = this.deps.now ?? Date.now
    const remaining = () => heartbeatIdleMs - (now() - this.lastSentAt)
    this.heartbeatTimer = this.deps.setTimeout(
      () => {
        if (remaining() > 0) this.scheduleHeartbeat(socket)
        else this.sendHeartbeat(socket)
      },
      Math.max(0, remaining())
    )
  }

  // 发送心跳；收到任意消息即恢复静默计时，两次超时后关闭连接。
  private sendHeartbeat(socket: WebSocketLike): void {
    // 1. 设定回复期限，过期时按浏览器计时和未发送数据判断能否计为失败。
    if (this.socket !== socket) return
    this.clearHeartbeatTimer()
    this.heartbeatPending = true
    const now = this.deps.now ?? Date.now
    const deadline = now() + heartbeatTimeoutMs
    this.heartbeatTimer = this.deps.setTimeout(() => {
      this.heartbeatTimer = undefined
      this.heartbeatPending = false
      if (
        socket.bufferedAmount > 0 ||
        now() - deadline >= heartbeatTimerLatenessMs
      ) {
        this.scheduleHeartbeat(socket)
        return
      }
      if (++this.failedHeartbeats === 2)
        this.handleClose(socket, this.runID, this.attemptID)
      else this.sendHeartbeat(socket)
    }, heartbeatTimeoutMs)

    // 2. 写入探测请求；收到回复时由消息回调统一结束这次探测。
    this.writeFrame(socket, {
      id: this.nextRequestID++,
      method: PingMethod,
      params: {},
    })
  }

  // 清理本连接的心跳计时。
  private clearHeartbeatTimer(): void {
    // 1. 取消静默或回复期限。
    if (this.heartbeatTimer !== undefined)
      this.deps.clearTimeout(this.heartbeatTimer)
    this.heartbeatTimer = undefined
  }

  // 探测 HTTP 401；网络失败、取消和十秒无响应都按普通网络故障处理。
  private async isTokenRejected(): Promise<boolean> {
    // 1. 登记可取消的鉴权探测及期限。
    const controller = new AbortController()
    this.authProbeController = controller
    let handleAbort!: () => void
    const aborted = new Promise<boolean>((resolve) => {
      handleAbort = () => resolve(false)
      controller.signal.addEventListener("abort", handleAbort, { once: true })
    })
    const timer = this.deps.setTimeout(
      () => controller.abort(),
      connectionAttemptTimeoutMs
    )
    this.authProbeTimer = timer
    // 2. 等待响应或取消，最后清理这次探测。
    try {
      const response = this.deps
        .fetch(
          getAppRequestURL(
            new URL(this.entry.url.replace(/^ws/, "http")),
            this.entry.url
          ).href,
          {
            headers: isOpenVaalaAppHost()
              ? {}
              : { Authorization: `Bearer ${this.entry.token}` },
            signal: controller.signal,
          }
        )
        .then(
          (response) => response.status === 401,
          () => false
        )
      return await Promise.race([response, aborted])
    } catch {
      return false
    } finally {
      controller.signal.removeEventListener("abort", handleAbort)
      this.deps.clearTimeout(timer)
      if (this.authProbeController === controller) {
        this.authProbeController = undefined
        this.authProbeTimer = undefined
      }
    }
  }

  // 取消本对象发起的鉴权探测和期限。
  private cancelAuthProbe(): void {
    // 1. 中止请求并清理期限。
    this.authProbeController?.abort()
    this.authProbeController = undefined
    if (this.authProbeTimer !== undefined)
      this.deps.clearTimeout(this.authProbeTimer)
    this.authProbeTimer = undefined
  }

  // 清理 socket 建立和 initialize 的共同期限。
  private clearAttemptTimer(): void {
    // 1. 取消本次尝试的定时回调。
    if (this.attemptTimer !== undefined)
      this.deps.clearTimeout(this.attemptTimer)
    this.attemptTimer = undefined
  }

  // 结束这一次运行：取消计时器和探测，关闭连接，让等待回复的请求失败。
  private stop(runID: number): void {
    // 1. 作废本次运行，取消所有等待。
    if (runID !== this.runID) return
    this.runID++
    this.isRunning = false
    globalThis.window?.removeEventListener("online", this.handleOnline)
    globalThis.document?.removeEventListener(
      "visibilitychange",
      this.handleVisibilityChange
    )
    this.attemptID++
    this.clearAttemptTimer()
    this.cancelAuthProbe()
    if (this.reconnectTimer !== undefined) {
      this.deps.clearTimeout(this.reconnectTimer)
      this.reconnectTimer = undefined
    }
    // 2. 关闭连接并结束手动进行状态。
    if (this.socket) this.detachSocket(this.socket)
    this.$isManualReconnectPending.set(false)
    this.$status.set({ state: "reconnecting" })
  }

  // 主动关闭连接，不再处理它之后的事件，等待回复的请求以「连接已断开」失败
  private detachSocket(socket: WebSocketLike): void {
    this.clearHeartbeatTimer()
    this.heartbeatPending = false
    this.socket = undefined
    this.frameStreams.clear()
    this.desktopStreams.clear()
    socket.onopen = null
    socket.onmessage = null
    socket.onclose = null
    socket.close()
    this.failPendingCalls()
  }

  private failPendingCalls(): void {
    const pendingCalls = [...this.pendingCalls.values()]
    this.pendingCalls.clear()
    for (const pending of pendingCalls)
      pending.reject(
        new RpcError(rpcConnectionLostCode, "connection lost", pending.method)
      )
  }

  // 编号请求写入 socket 并登记等待回复
  private sendRequest<M extends keyof MethodParams>(
    socket: WebSocketLike,
    method: M,
    params: MethodParams[M],
    onReply?: (result: unknown) => void
  ): Promise<MethodResult[M]> {
    const id = this.nextRequestID++
    const payload = { id, method, params }
    return new Promise((resolve, reject) => {
      this.pendingCalls.set(id, {
        method,
        onReply,
        resolve: resolve as (result: unknown) => void,
        reject,
      })
      this.writeFrame(socket, payload)
    })
  }

  // 写出一帧并记录上行时间和 RPC 记录。
  private writeFrame(
    socket: WebSocketLike,
    payload: { id?: number; method: string; params: unknown }
  ): void {
    // 1. 统一记录请求、通知和心跳的发送时间。
    const text = JSON.stringify(payload)
    this.lastSentAt = (this.deps.now ?? Date.now)()
    this.recordFrame("sent", text, payload, payload.method, payload.id)
    socket.send(text)
  }

  // 记一帧到 RPC 记录，超过上限丢最早的；暂停时不记，终端数据帧不留 payload
  private recordFrame(
    direction: RpcFrame["direction"],
    text: string,
    payload: unknown,
    method?: string,
    id?: number
  ): void {
    // 1. 跳过浏览器和桌面串流以及暂停记录期间的消息。
    if (method === "browser/event" || method === "browser/send") return
    if (this.$isRpcLogPaused.get()) return
    // 2. 含桌面密码或机器令牌的请求与响应只记录帧信息。
    if (
      (direction === "sent" &&
        (method === "executor/set" || method === "executor/setLocalDesktop")) ||
      (direction === "received" &&
        (method === "executor/config/list" ||
          method === "executor/getConnectCommands"))
    )
      payload = undefined
    // 3. 统计大小并保留最近的记录。
    const frame: RpcFrame = {
      direction,
      method,
      id,
      time: Date.now(),
      size: textEncoder.encode(text).length,
      payload: method && terminalDataMethods.has(method) ? undefined : payload,
    }
    const log = this.$rpcLog.get()
    this.$rpcLog.set(
      log.length < maxRpcLogFrames ? [...log, frame] : [...log.slice(1), frame]
    )
  }
}

// 重连前在基础退避时间的 50% 到 100% 之间随机等待。
function getReconnectDelay(attempt: number, random: () => number): number {
  // 1. 基础时间为 1、2、4、8 秒，之后固定为 10 秒。
  const baseMs = attempt >= 5 ? 10_000 : 1000 * 2 ** (attempt - 1)
  return baseMs * (0.5 + 0.5 * random())
}
