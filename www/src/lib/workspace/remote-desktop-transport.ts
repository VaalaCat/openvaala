import type {
  DesktopError,
  DesktopHostVersionMismatchParams,
} from "../api/protocol.gen"
import type { ServerConnection } from "../api/server-connection"
import type {
  DesktopTransport,
  DesktopTransportContext,
  TransportLane,
} from "../../generated/desktop/desktop-viewer"

// 接入服务端，交付握手前到达的字节，并提供两个桌面通道。
export async function attachDesktopTransport(
  connection: ServerConnection,
  executorID: string,
  { signal, sessionVersion }: DesktopTransportContext,
  onClosed: (error: DesktopError) => void,
  onHostVersionMismatch: (mismatch: DesktopHostVersionMismatchParams) => void,
  onAttached: (desktopID: string) => void
): Promise<DesktopTransport> {
  // 1. 在 attach 回复内同步登记接收回调。
  signal.throwIfAborted()
  const lanes = ["control", "preview"] as const
  let streamID: number | undefined
  let stopPreview: (() => void) | undefined
  let receiveData: Parameters<DesktopTransport["onData"]>[0] | undefined
  const queued: [TransportLane, Uint8Array][] = []
  const deliver = (lane: TransportLane, bytes: Uint8Array) => {
    if (receiveData) receiveData(lane, bytes)
    else queued.push([lane, bytes.slice()])
  }
  const detach = (stream_id: number) => {
    void connection.call("desktop/detach", { stream_id }).catch(() => undefined)
  }
  const closePreview = () => {
    stopPreview?.()
    stopPreview = undefined
  }
  const stopBytes = connection.listenDesktopBytes((id, bytes) => {
    if (id === streamID) deliver("control", bytes)
  })
  const stopNotifications = connection.listenServer((event) => {
    switch (event.method) {
      case "desktop/closed":
        if (event.params.stream_id !== streamID) return
        streamID = undefined
        onClosed(event.params.error)
        break
      case "desktop/host_version_mismatch":
        if (streamID !== undefined && event.params.stream_id === streamID)
          onHostVersionMismatch(event.params)
        break
    }
  })
  const close = () => {
    signal.removeEventListener("abort", close)
    queued.length = 0
    receiveData = undefined
    stopBytes()
    stopNotifications()
    closePreview()
    if (streamID !== undefined) detach(streamID)
    streamID = undefined
  }
  signal.addEventListener("abort", close, { once: true })
  try {
    await connection.call(
      "desktop/attach",
      {
        executor_id: executorID,
        protocol_version: sessionVersion,
      },
      ({ stream_id, desktop_id }) => {
        if (signal.aborted) {
          detach(stream_id)
          return
        }
        streamID = stream_id
        onAttached(desktop_id)
        stopPreview = connection.openDesktopPreview(desktop_id, (bytes) =>
          deliver("preview", bytes)
        )
      }
    )
  } catch (error) {
    close()
    throw error
  }
  // 2. 注册 Viewer 接收端时交付已缓存的字节。
  return {
    lanes,
    send: (lane, bytes) => {
      if (lane === "control" && streamID !== undefined)
        connection.sendDesktop(streamID, bytes)
    },
    onData: (handler) => {
      receiveData = handler
      for (const [lane, bytes] of queued.splice(0)) handler(lane, bytes)
    },
    onClose: () => {},
    closePreview,
    close,
  }
}
