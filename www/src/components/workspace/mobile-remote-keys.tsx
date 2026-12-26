import {
  useCallback,
  useLayoutEffect,
  useRef,
  useState,
  type ReactNode,
} from "react"
import { ChevronDownIcon, EllipsisIcon, MoveIcon } from "lucide-react"
import { useTranslation } from "react-i18next"
import { Button } from "@/components/ui/button"

const directionFirstStep = 12
const directionDeadZone = 8
const directionRepeatDelay = 350

export type CursorDirection = "left" | "right" | "up" | "down"
type DirectionPointer = {
  id: number
  x: number
  y: number
  direction?: CursorDirection
  timer?: ReturnType<typeof setTimeout>
}

// 方向始终相对最初落点；跨过中心不再沿用反向前的键。
function getCursorDirection(
  dx: number,
  dy: number,
  previous?: CursorDirection
): CursorDirection | undefined {
  const ax = Math.abs(dx)
  const ay = Math.abs(dy)
  if (Math.max(ax, ay) <= directionDeadZone) return
  if (!previous) {
    if (Math.max(ax, ay) < directionFirstStep) return
    return ax >= ay ? (dx > 0 ? "right" : "left") : dy > 0 ? "down" : "up"
  }
  const horizontal = previous === "left" || previous === "right"
  const along = horizontal ? dx : dy
  const across = horizontal ? dy : dx
  const signed = previous === "left" || previous === "up" ? -along : along
  if (
    Math.abs(across) >= directionFirstStep &&
    Math.abs(across) >= 1.5 * Math.abs(along)
  )
    return horizontal
      ? across > 0
        ? "down"
        : "up"
      : across > 0
        ? "right"
        : "left"
  if (signed <= 0) {
    if (-signed < directionFirstStep) return
    return horizontal ? (dx > 0 ? "right" : "left") : dy > 0 ? "down" : "up"
  }
  return previous
}

// 终端和桌面共用等宽按键条，按住十字键滑动时发送方向。
export function MobileRemoteKeys({
  canSend,
  isSending,
  sendDirection,
  onHide,
  beforeDirection,
  afterDirection,
  moreKeys,
}: {
  canSend: boolean
  isSending(): boolean
  sendDirection(direction: CursorDirection): void
  onHide(): void
  beforeDirection: ReactNode
  afterDirection: ReactNode
  moreKeys: ReactNode
}) {
  const { t } = useTranslation()
  const [areMoreKeysOpen, setMoreKeysOpen] = useState(false)
  const directionPointer = useRef<DirectionPointer | null>(null)
  const endDirection = useCallback(() => {
    clearTimeout(directionPointer.current?.timer)
    directionPointer.current = null
  }, [])
  useLayoutEffect(() => {
    if (!canSend) return endDirection
    const checkVisibility = () => {
      if (document.hidden) endDirection()
    }
    window.addEventListener("blur", endDirection)
    document.addEventListener("visibilitychange", checkVisibility)
    return () => {
      endDirection()
      window.removeEventListener("blur", endDirection)
      document.removeEventListener("visibilitychange", checkVisibility)
    }
  }, [canSend, endDirection])
  const releaseDirection = (event: React.PointerEvent<HTMLButtonElement>) => {
    if (directionPointer.current?.id === event.pointerId) endDirection()
  }
  const moveCursor = (event: React.PointerEvent<HTMLButtonElement>) => {
    const pointer = directionPointer.current
    if (!canSend || pointer?.id !== event.pointerId) return
    const next = getCursorDirection(
      event.clientX - pointer.x,
      event.clientY - pointer.y,
      pointer.direction
    )
    if (next === pointer.direction) return
    clearTimeout(pointer.timer)
    pointer.direction = next
    if (!next) return

    // 每次只发一键；调度落后时从实际发出的时刻重新计时。
    const startedAt = performance.now()
    const repeat = () => {
      if (directionPointer.current !== pointer || pointer.direction !== next)
        return
      if (!isSending() || document.hidden) {
        endDirection()
        return
      }
      sendDirection(next)
      const progress = Math.min(
        1,
        Math.max(
          0,
          (performance.now() - startedAt - directionRepeatDelay) / 650
        )
      )
      pointer.timer = setTimeout(
        repeat,
        Math.round(50 + 110 * (1 - progress) ** 2)
      )
    }
    sendDirection(next)
    pointer.timer = setTimeout(repeat, directionRepeatDelay)
  }
  return (
    <div
      role="toolbar"
      aria-label={t("workspace.terminal.keys")}
      className="shrink-0 border-t bg-background px-1 md:hidden"
      onPointerDown={(event) => event.preventDefault()}
    >
      {areMoreKeysOpen && (
        <div
          role="group"
          aria-label={t("workspace.terminal.moreKeys")}
          className="flex touch-pan-x scrollbar-none gap-1 overflow-x-auto overscroll-x-contain"
        >
          {moreKeys}
        </div>
      )}
      <div className="grid grid-cols-8 [&>button]:min-w-0 [&>button]:px-0">
        <Button
          variant="ghost"
          aria-label={t("workspace.terminal.hideKeyboard")}
          onClick={onHide}
        >
          <ChevronDownIcon />
        </Button>
        {beforeDirection}
        <Button
          variant="ghost"
          size="icon"
          className="size-auto w-full touch-none"
          disabled={!canSend}
          aria-label={t("workspace.terminal.moveCursor")}
          onPointerDown={(event) => {
            // 鼠标、触摸和触控笔各有主指针；已有手势时不交出所有权。
            if (
              directionPointer.current ||
              !event.isPrimary ||
              event.button !== 0
            )
              return
            event.currentTarget.setPointerCapture(event.pointerId)
            directionPointer.current = {
              id: event.pointerId,
              x: event.clientX,
              y: event.clientY,
            }
          }}
          onPointerMove={moveCursor}
          onPointerUp={releaseDirection}
          onPointerCancel={releaseDirection}
          onLostPointerCapture={releaseDirection}
        >
          <MoveIcon />
        </Button>
        {afterDirection}
        <Button
          variant="ghost"
          aria-label={t("workspace.terminal.moreKeys")}
          aria-expanded={areMoreKeysOpen}
          onClick={() => setMoreKeysOpen(!areMoreKeysOpen)}
        >
          <EllipsisIcon />
        </Button>
      </div>
    </div>
  )
}
