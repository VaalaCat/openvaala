import {
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  useSyncExternalStore,
} from "react"
import { useStore } from "@nanostores/react"
import type { ParseKeys } from "i18next"
import { ClipboardPasteIcon, RefreshCwIcon } from "lucide-react"
import { useTranslation } from "react-i18next"
import { Button } from "@/components/ui/button"
import { getIsMobile } from "@/hooks/use-mobile"
import { notifyFailure } from "@/lib/notify"
import type { TerminalKey } from "@/lib/workspace/terminal-input"
import type {
  TerminalSession,
  TerminalSessionSnapshot,
} from "@/lib/workspace/terminal-session"
import type { TabWorkspace } from "@/lib/workspace/tab-workspace"
import { MobileRemoteKeys } from "./mobile-remote-keys"
import "@xterm/xterm/css/xterm.css"

const primaryKeys = [
  { key: "esc", label: "Esc" },
  { key: "tab", label: "Tab" },
  { key: "ctrl", label: "Ctrl" },
  { key: "enter", label: "Enter" },
] as const

const moreKeys: { key: TerminalKey; label: string; labelKey?: ParseKeys }[] = [
  { key: "home", label: "Home" },
  { key: "end", label: "End" },
  { key: "ctrl-c", label: "Ctrl+C" },
  { key: "ctrl-d", label: "Ctrl+D" },
  { key: "ctrl-z", label: "Ctrl+Z" },
  { key: "left", label: "←", labelKey: "workspace.terminal.keyLeft" },
  { key: "up", label: "↑", labelKey: "workspace.terminal.keyUp" },
  { key: "down", label: "↓", labelKey: "workspace.terminal.keyDown" },
  { key: "right", label: "→", labelKey: "workspace.terminal.keyRight" },
  { key: "page-up", label: "PgUp" },
  { key: "page-down", label: "PgDn" },
  { key: "delete", label: "Del" },
  { key: "ctrl-r", label: "Ctrl+R" },
  { key: "ctrl-l", label: "Ctrl+L" },
  { key: "ctrl-u", label: "Ctrl+U" },
  { key: "ctrl-w", label: "Ctrl+W" },
]

const terminalSymbols = [
  ";",
  "|",
  "<",
  ">",
  "&",
  "%",
  ":",
  "*",
  "/",
  "-",
  "~",
  "$",
]
const terminalLongPressMs = 700
const keyButtonClass = "border-0 px-1 text-code"

// 终端标签页：xterm 铺满标签页；窄屏下面多一排按键条；终端结束后右下角显示结束原因和「重新启动」，
// 连接断开时右下角显示正在重连
export function TerminalTab({
  workspace,
  tabID,
}: {
  workspace: TabWorkspace
  tabID: string
}) {
  const { t } = useTranslation()
  const session = workspace.getTerminalSession(tabID)
  if (!session) throw new Error("terminal tab has no session: " + tabID)
  const snapshot = useSyncExternalStore(session.subscribe, session.getSnapshot)
  const isSelected = useStore(workspace.$selectedTabID) === tabID
  const hostRef = useRef<HTMLDivElement>(null)
  const touchStartedAt = useRef<number | undefined>(undefined)
  const [isInputFocused, setInputFocused] = useState(false)
  useLayoutEffect(
    () =>
      session.attach(hostRef.current!, () => {
        if (
          !getIsMobile() &&
          workspace.$selectedTabID.get() === tabID &&
          session.getSnapshot().phase !== "exited"
        )
          session.terminal.focus()
      }),
    [session, workspace, tabID]
  )
  useEffect(
    () => listenTerminalTouchScroll(hostRef.current!, session),
    [session]
  )
  // 桌面在切换或重启终端时聚焦，窄屏等用户点按终端。
  const isExited = snapshot.phase === "exited"
  const isOpening = snapshot.phase === "opening"
  useEffect(() => {
    if (isSelected && !isExited && !getIsMobile()) session.terminal.focus()
  }, [isSelected, session, isExited, isOpening])
  // 浏览器可能在长按松手时合成鼠标事件；普通轻点沿用浏览器与 xterm 的原始路径。
  const isLongPress = (event: MouseEvent) => {
    const { sourceCapabilities } = event as MouseEvent & {
      sourceCapabilities?: { firesTouchEvents: boolean }
    }
    return (
      sourceCapabilities?.firesTouchEvents &&
      touchStartedAt.current !== undefined &&
      event.timeStamp - touchStartedAt.current >= terminalLongPressMs
    )
  }
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="relative min-h-0 flex-1">
        <div
          ref={hostRef}
          role="region"
          aria-label={t("workspace.terminal.screen")}
          className="terminal-viewport size-full overflow-hidden bg-background [&_.xterm-screen]:[touch-action:pan-x_pinch-zoom]"
          onPointerDown={(event) => {
            if (event.isPrimary)
              touchStartedAt.current =
                event.pointerType === "touch" ? event.timeStamp : undefined
          }}
          onPointerCancel={(event) => {
            if (event.isPrimary) touchStartedAt.current = undefined
          }}
          onMouseDownCapture={(event) => {
            if (
              session.terminal.modes.mouseTrackingMode !== "none" &&
              isLongPress(event.nativeEvent)
            ) {
              event.preventDefault()
              event.stopPropagation()
            }
          }}
          onClick={(event) => {
            if (!isExited && getIsMobile() && !isLongPress(event.nativeEvent))
              session.terminal.focus()
          }}
          onFocus={() => setInputFocused(true)}
          onBlur={() => {
            setInputFocused(false)
            if (session.getSnapshot().isControlPending)
              session.setControlPending(false)
          }}
        />
        {(snapshot.phase === "exited" || snapshot.isWaitingForConnection) && (
          <div className="pointer-events-none absolute inset-x-3 bottom-3 flex justify-end">
            <div
              role="status"
              className="pointer-events-auto flex max-w-full min-w-0 items-center gap-2 border bg-popover p-2 text-caption shadow-md"
            >
              <span className="min-w-0 wrap-anywhere color-muted">
                {snapshot.isWaitingForConnection
                  ? t("workspace.terminal.reconnecting")
                  : snapshot.exitReason}
              </span>
              {snapshot.phase === "exited" && (
                <Button
                  variant="outline"
                  className="text-ui"
                  onClick={() => workspace.restartTerminal(tabID)}
                >
                  <RefreshCwIcon data-icon="inline-start" />
                  {t("workspace.terminal.restart")}
                </Button>
              )}
            </div>
          </div>
        )}
      </div>
      {isSelected && isInputFocused && !isExited && (
        <TerminalKeys session={session} snapshot={snapshot} />
      )}
    </div>
  )
}

// 普通屏的触摸拖动只滚 xterm 的历史缓冲区，不经过浏览器滚动或终端输入。
function listenTerminalTouchScroll(
  host: HTMLElement,
  session: TerminalSession
) {
  const { terminal } = session
  const slop = 8
  let drag:
    | {
        id: number
        x: number
        y: number
        startedAt: number
        lineHeight: number
        scrolling: boolean
      }
    | undefined
  const canScroll = () =>
    terminal.modes.mouseTrackingMode === "none" &&
    terminal.buffer.active.type === "normal" &&
    terminal.buffer.active.baseY > 0
  const stop = () => {
    drag = undefined
  }
  const start = (event: TouchEvent) => {
    stop()
    if (event.touches.length !== 1 || !canScroll()) return
    const target = event.target
    if (!(target instanceof Element)) return
    const screen = target.closest(".xterm-screen")
    if (!screen || target.closest(".xterm-helpers, .xterm-decoration")) return
    const lineHeight = screen.getBoundingClientRect().height / terminal.rows
    if (lineHeight <= 0) return
    const touch = event.touches[0]
    drag = {
      id: touch.identifier,
      x: touch.clientX,
      y: touch.clientY,
      startedAt: event.timeStamp,
      lineHeight,
      scrolling: false,
    }
  }
  const move = (event: TouchEvent) => {
    if (!drag) return
    const touch = event.touches[0]
    if (
      event.touches.length !== 1 ||
      touch.identifier !== drag.id ||
      !canScroll()
    ) {
      stop()
      return
    }
    const dy = touch.clientY - drag.y
    if (!drag.scrolling) {
      const dx = touch.clientX - drag.x
      if (
        event.timeStamp - drag.startedAt >= terminalLongPressMs ||
        (Math.abs(dx) >= slop && Math.abs(dx) > Math.abs(dy))
      ) {
        stop()
        return
      }
      if (Math.abs(dy) < slop) return
      drag.scrolling = true
    }
    // 阻止浏览器接管这次纵拖或在松手时把它转成点击；轻点和长按不拦截。
    if (!event.cancelable) return
    event.preventDefault()
    const lines = Math.trunc(dy / drag.lineHeight)
    if (lines) {
      terminal.scrollLines(-lines)
      drag.y += lines * drag.lineHeight
    }
  }
  const abort = new AbortController()
  const { signal } = abort
  host.addEventListener("touchstart", start, { passive: true, signal })
  host.addEventListener("touchmove", move, { passive: false, signal })
  host.addEventListener("touchend", stop, { signal })
  host.addEventListener("touchcancel", stop, { signal })
  host.addEventListener("contextmenu", stop, { signal })
  return () => abort.abort()
}

// 窄屏按键条处理快捷键、粘贴和滑动光标。
function TerminalKeys({
  session,
  snapshot,
}: {
  session: TerminalSession
  snapshot: TerminalSessionSnapshot
}) {
  const { t } = useTranslation()
  const canSend = snapshot.phase === "running"
  const keyButtons = primaryKeys.map(({ key, label }) => (
    <Button
      key={key}
      variant="ghost"
      className={`${keyButtonClass} aria-pressed:bg-foreground aria-pressed:text-background`}
      disabled={!canSend}
      aria-pressed={key === "ctrl" ? snapshot.isControlPending : undefined}
      onClick={() =>
        key === "ctrl"
          ? session.setControlPending(!snapshot.isControlPending)
          : session.sendKey(key)
      }
    >
      {label}
    </Button>
  ))
  const paste = (
    <Button
      key="paste"
      variant="ghost"
      disabled={!canSend}
      aria-label={t("workspace.terminal.paste")}
      onClick={async () => {
        try {
          const text = await navigator.clipboard.readText()
          if (!text) return
          if (session.getSnapshot().isControlPending)
            session.setControlPending(false)
          session.sendUserText(text, true)
        } catch (error) {
          notifyFailure(error, t)
        }
      }}
    >
      <ClipboardPasteIcon />
    </Button>
  )
  return (
    <MobileRemoteKeys
      canSend={canSend}
      isSending={() => session.getSnapshot().phase === "running"}
      sendDirection={(direction) => session.sendKey(direction)}
      onHide={() => session.terminal.blur()}
      beforeDirection={[paste, ...keyButtons.slice(0, 2)]}
      afterDirection={keyButtons.slice(2)}
      moreKeys={
        <>
          {moreKeys.map(({ key, label, labelKey }) => (
            <Button
              key={key}
              variant="ghost"
              className={`${keyButtonClass} min-w-8`}
              aria-label={labelKey ? t(labelKey) : undefined}
              disabled={!canSend}
              onClick={() => session.sendKey(key)}
            >
              {label}
            </Button>
          ))}
          {terminalSymbols.map((symbol) => (
            <Button
              key={symbol}
              variant="ghost"
              className={`${keyButtonClass} min-w-8`}
              disabled={!canSend}
              onClick={() => session.sendUserText(symbol)}
            >
              {symbol}
            </Button>
          ))}
        </>
      }
    />
  )
}
