import { useLayoutEffect, useRef, useState, type CSSProperties } from "react"
import { flushSync } from "react-dom"
import {
  getDrawerTransition,
  settleDrawer,
} from "@/hooks/use-conversation-panel-swipe"
import { useStore } from "@nanostores/react"
import { useTranslation } from "react-i18next"
import { OutputInScrollViewContext } from "@/lib/output-scroll"
import { Drawer, DrawerContent } from "@/components/ui/drawer"
import { ItemView } from "@/components/conversation/item-view"
import { ImageItemKeyContext } from "@/lib/conversation-images"
import {
  ItemDisclosureContext,
  ToolTurnContext,
  type ItemRow,
} from "@/lib/item-renderers"
import type { ConversationSync } from "@/lib/api/conversation-sync"
import type { Turn } from "@/lib/api/protocol.gen"
import { MessageRowBoundary } from "./message-row-boundary"

const processDetailsDefaultFraction = 0.6

function readDrawerGeometry() {
  const viewport = window.visualViewport
  const bottom =
    (viewport?.offsetTop ?? 0) + (viewport?.height ?? window.innerHeight)
  const titleBar = document.querySelector("[data-app-title-bar]")
  const top = Math.max(
    viewport?.offsetTop ?? 0,
    titleBar?.getBoundingClientRect().bottom ?? 0
  )
  const full = Math.max(1, Math.round(bottom - top))
  const medium = Math.min(
    Math.round(
      (viewport?.height ?? window.innerHeight) * processDetailsDefaultFraction
    ),
    full
  )
  return { full, medium, inset: window.innerHeight - bottom }
}

const drawerItemDisclosure = {
  open: true,
  isChosen: true,
  onOpenChange: () => {},
  inDetailsDrawer: true,
}

// 使用当前 Item 绘制详情，抽屉正文负责纵向滚动和跟底。
export function ProcessDetailsDrawer({
  open,
  onOpenChange,
  onClosed,
  row,
  sync,
  turn,
  isSubSession,
}: {
  open: boolean
  onOpenChange(open: boolean): void
  onClosed(): void
  row: ItemRow
  sync: ConversationSync
  turn?: Turn
  isSubSession: boolean
}) {
  const { t } = useTranslation()
  const [viewport, setViewport] = useState<HTMLDivElement | null>(null)
  const contentRef = useRef<HTMLDivElement>(null)
  const popupRef = useRef<HTMLDivElement>(null)
  const followEnd = useRef(false)
  const lastScrollTop = useRef(0)
  const closing = useRef(false)
  useLayoutEffect(() => {
    closing.current = !open
  }, [open])
  const followingTurn = useStore(sync.$turns, { keys: [row.view.turnID] })[
    row.view.turnID
  ]
  const isRunning =
    row.view.isStreaming ||
    (!!row.view.item.tool_call &&
      !row.toolResult &&
      followingTurn?.status === "running")
  const runningRef = useRef(isRunning)
  useLayoutEffect(() => {
    runningRef.current = isRunning
  }, [isRunning])
  const [expanded, setExpanded] = useState(false)
  const [{ full, medium, inset }, setGeometry] = useState(readDrawerGeometry)
  const [resizing, setResizing] = useState(false)
  const [contentHeight, setContentHeight] = useState(0)
  const canExpand = contentHeight > medium && full > medium

  // 1. 从第一帧起使用相同高度；正文测量只决定能否切到满档。
  useLayoutEffect(() => {
    if (!open) return
    let frame = 0
    const resize = () => {
      setResizing(true)
      setGeometry(readDrawerGeometry())
      cancelAnimationFrame(frame)
      frame = requestAnimationFrame(() => {
        frame = requestAnimationFrame(() => setResizing(false))
      })
    }
    window.addEventListener("resize", resize)
    window.visualViewport?.addEventListener("resize", resize)
    window.visualViewport?.addEventListener("scroll", resize)
    return () => {
      cancelAnimationFrame(frame)
      window.removeEventListener("resize", resize)
      window.visualViewport?.removeEventListener("resize", resize)
      window.visualViewport?.removeEventListener("scroll", resize)
    }
  }, [open])

  useLayoutEffect(() => {
    if (!viewport || !contentRef.current) return
    const content = contentRef.current
    const popup = viewport.closest<HTMLElement>('[data-slot="drawer-popup"]')!
    const grabber = popup.querySelector<HTMLElement>(
      '[data-slot="drawer-swipe-handle"]'
    )!
    followEnd.current = runningRef.current
    lastScrollTop.current = viewport.scrollTop
    const measure = () => {
      setContentHeight(
        content.offsetHeight + grabber.offsetHeight + popup.clientTop
      )
      if (followEnd.current) {
        viewport.scrollTo({ top: viewport.scrollHeight, behavior: "instant" })
        lastScrollTop.current = viewport.scrollTop
      }
    }
    const observer = new ResizeObserver(measure)
    observer.observe(viewport)
    observer.observe(content)
    measure()
    return () => observer.disconnect()
  }, [viewport])

  // 2. 接住开合动画；打开中的档位与滚动仍由 Base UI 管理。
  useLayoutEffect(() => {
    const listeners = new AbortController()
    const capture = { capture: true, signal: listeners.signal }
    let finish: ((event?: TouchEvent) => void) | undefined
    let move: ((event: TouchEvent) => void) | undefined
    function end(event?: TouchEvent) {
      finish?.(event)
      finish = move = undefined
    }
    window.addEventListener(
      "touchstart",
      (event) => {
        if (finish || event.touches.length !== 1) {
          end()
          return
        }
        const popup = popupRef.current
        const finger = event.touches[0]
        if (
          !popup ||
          !(event.target instanceof Element) ||
          finger.clientX <= 24 ||
          finger.clientX >= window.innerWidth - 24 ||
          window.getSelection()?.isCollapsed === false ||
          event.target.closest(
            'input, textarea, [contenteditable], [role="slider"]'
          )
        )
          return
        const transition = getDrawerTransition(popup, "transform")
        if (!transition) return
        const backdrop = document.querySelector<HTMLElement>(
          "[data-process-details-backdrop]"
        )
        const backdropTransition = getDrawerTransition(backdrop, "opacity")
        transition.pause()
        backdropTransition?.pause()
        const style = getComputedStyle(popup)
        const dock = parseFloat(
          style.getPropertyValue("--process-details-offset")
        )
        const height = popup.offsetHeight
        const pin = (offset: number) => {
          popup.setAttribute("data-process-catching", "")
          popup.style.setProperty("--drawer-catch-offset", `${offset}px`)
        }
        const release = () => {
          void getComputedStyle(popup).transform
          if (backdrop) void getComputedStyle(backdrop).opacity
          popup.removeAttribute("data-process-catching")
          popup.style.removeProperty("--drawer-catch-offset")
          backdrop?.style.removeProperty("opacity")
          backdrop?.style.removeProperty("transition-duration")
        }
        const wasOpen = popup.hasAttribute("data-open")
        // 动画接管走同一条路径；静止时的档位和滚动仍交给 Base UI。
        event.stopPropagation()
        finish = () => {
          transition.play()
          backdropTransition?.play()
        }
        move = (moveEvent) => {
          const point = moveEvent.touches[0]
          const delta = point.clientY - finger.clientY
          const horizontal = Math.abs(point.clientX - finger.clientX)
          if (horizontal > 10 && horizontal > Math.abs(delta)) {
            end()
            return
          }
          if (Math.abs(delta) < 12 || Math.abs(delta) <= horizontal) return
          // 关闭中的 Drawer 不接收 swipe；接住后复用当前抽屉及档位。
          const y = new DOMMatrixReadOnly(getComputedStyle(popup).transform).m42
          const opacity = backdrop
            ? Number(getComputedStyle(backdrop).opacity)
            : 0
          pin(y - dock)
          if (!wasOpen) flushSync(() => onOpenChange(true))
          if (moveEvent.cancelable) moveEvent.preventDefault()
          let position = y
          let first = { y: point.clientY, time: moveEvent.timeStamp }
          let last = first
          if (backdrop) {
            backdrop.style.transitionDuration = "0s"
            backdrop.style.opacity = String(opacity)
          }
          move = (nextEvent) => {
            if (nextEvent.cancelable) nextEvent.preventDefault()
            if (nextEvent.timeStamp - first.time > 100) first = last
            last = {
              y: nextEvent.touches[0].clientY,
              time: nextEvent.timeStamp,
            }
            position = Math.min(
              height,
              Math.max(dock, y + last.y - point.clientY)
            )
            pin(position - dock)
            if (backdrop)
              backdrop.style.opacity = String(
                position > y
                  ? (opacity * (height - position)) / (height - y)
                  : position < y
                    ? opacity + ((1 - opacity) * (y - position)) / (y - dock)
                    : opacity
              )
          }
          finish = (event) => {
            const velocity =
              event?.type === "touchend" && event.timeStamp - first.time <= 100
                ? ((event.changedTouches[0]?.clientY ?? last.y) - first.y) /
                  Math.max(1, event.timeStamp - first.time)
                : 0
            const towardClose = position > y || (position === y && delta > 0)
            const close =
              Math.abs(velocity) >= 0.5
                ? velocity > 0
                : towardClose &&
                  (!wasOpen || position - dock >= (height - dock) / 3)
            if (close) flushSync(() => onOpenChange(false))
            settleDrawer(
              popup,
              backdrop,
              close ? height - position : position - dock,
              velocity,
              release
            )
          }
        }
      },
      capture
    )
    window.addEventListener("touchmove", (event) => move?.(event), {
      ...capture,
      passive: false,
    })
    window.addEventListener("touchend", end, capture)
    window.addEventListener("touchcancel", end, capture)
    return () => {
      listeners.abort()
      end()
    }
  }, [onOpenChange])

  // 3. 收尾后卸载抽屉；撤销关闭时保留档位。
  const snapPoints = canExpand ? [medium, full] : [medium]
  const offset = canExpand && expanded ? 0 : full - medium
  return (
    <Drawer
      open={open}
      onOpenChange={(next) => {
        closing.current = !next
        onOpenChange(next)
      }}
      onOpenChangeComplete={(next) => {
        if (!next) onClosed()
      }}
      showSwipeHandle
      snapPoints={snapPoints}
      snapPoint={canExpand && expanded ? full : medium}
      onSnapPointChange={(point) => {
        if (open && !closing.current && point !== null)
          setExpanded(canExpand && point === full)
      }}
    >
      <DrawerContent
        ref={popupRef}
        processDetails
        className="process-details-drawer text-body"
        aria-label={t("conversation.item.openDetails")}
        aria-describedby={undefined}
        data-process-resizing={resizing ? "" : undefined}
        style={
          {
            height: full,
            maxHeight: full,
            bottom: inset,
            "--process-details-offset": `${offset}px`,
          } as CSSProperties
        }
        finalFocus={false}
      >
        <div
          ref={setViewport}
          data-process-drawer-scroll
          data-expand-first={canExpand && !expanded ? "" : undefined}
          className="min-h-0 flex-1 overflow-y-auto overscroll-contain [overflow-anchor:none]"
          onScroll={(event) => {
            const node = event.currentTarget
            if (node.scrollHeight - node.clientHeight - node.scrollTop <= 2)
              followEnd.current = true
            else if (node.scrollTop !== lastScrollTop.current)
              followEnd.current = false
            lastScrollTop.current = node.scrollTop
          }}
          onClickCapture={(event) => {
            if (
              event.target instanceof Element &&
              event.target.closest("a[href], button.text-link")
            )
              onOpenChange(false)
          }}
        >
          <div ref={contentRef} className="px-4 pb-(--safe-area-bottom)">
            <ItemDisclosureContext value={drawerItemDisclosure}>
              <ToolTurnContext value={turn}>
                <ImageItemKeyContext value={row.view.key}>
                  <OutputInScrollViewContext value>
                    <MessageRowBoundary
                      record={row.view.item}
                      result={row.toolResult?.item}
                    >
                      <ItemView
                        view={row.view}
                        toolResult={row.toolResult}
                        sync={sync}
                        isSubSession={isSubSession}
                      />
                    </MessageRowBoundary>
                  </OutputInScrollViewContext>
                </ImageItemKeyContext>
              </ToolTurnContext>
            </ItemDisclosureContext>
          </div>
        </div>
      </DrawerContent>
    </Drawer>
  )
}
