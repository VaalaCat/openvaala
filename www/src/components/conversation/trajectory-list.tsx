import {
  useEffectEvent,
  useLayoutEffect,
  useRef,
  useState,
  type CSSProperties,
  type ReactNode,
} from "react"
import { useVirtualizer } from "@tanstack/react-virtual"
import { useTranslation } from "react-i18next"
import { ArrowDownIcon } from "lucide-react"
import { Button } from "@/components/ui/button"
import { useIsMobile } from "@/hooks/use-mobile"
import type { TrajectoryListRow } from "@/lib/trajectory"
import type { TrajectoryViewport } from "@/lib/workspace/types"

const listTopInset = 8
const rowOverscan = 4

export function TrajectoryList({
  active,
  viewport,
  rows,
  historyHead,
  rowIndex,
  earlier,
  onEarlier,
  earlierRow,
  empty,
  reveal,
  onReveal,
  onScroll,
  renderRow,
}: {
  active: boolean
  viewport: TrajectoryViewport
  rows: TrajectoryListRow[]
  historyHead?: string
  rowIndex: ReadonlyMap<string, number>
  earlier: boolean
  onEarlier?: () => void
  earlierRow: ReactNode
  empty: ReactNode
  reveal?: number
  onReveal(key: string): void
  onScroll(
    top: number,
    maximum: number,
    visible: number,
    rowHeight: number,
    inset: number
  ): void
  renderRow(row: TrajectoryListRow): ReactNode
}) {
  const { t } = useTranslation()
  const rowHeight = useIsMobile() ? 36 : 32
  const scrollRef = useRef<HTMLDivElement>(null)
  const contentRef = useRef<HTMLDivElement>(null)
  const [showEnd, setShowEnd] = useState(viewport.listTop !== undefined)
  const prefix = Number(earlier)
  const position = useRef({
    rows,
    historyHead,
    prefix,
    rowHeight,
    height: 0,
    maximum: 0,
    top: 0,
    visible: 0,
  })
  // eslint-disable-next-line react-hooks/incompatible-library
  const virtual = useVirtualizer({
    enabled: active,
    count: rows.length + prefix,
    getScrollElement: () => scrollRef.current,
    paddingStart: listTopInset,
    estimateSize: () => rowHeight,
    overscan: rowOverscan,
  })
  const applyPosition = useEffectEvent(() => {
    const el = scrollRef.current
    const height = el?.clientHeight
    if (!active || !el || !height) return
    const saved = position.current
    if (rowHeight !== saved.rowHeight) virtual.measure()
    const prepended =
      saved.height > 0 &&
      saved.historyHead !== undefined &&
      saved.historyHead !== historyHead
    let top = viewport.listTop
    const inset = parseFloat(getComputedStyle(el).scrollPaddingBottom) || 0
    if (reveal !== undefined) {
      top =
        listTopInset +
        (reveal + prefix) * rowHeight +
        (rowHeight - height + inset) / 2
    } else if (saved.height && (top !== undefined || prepended)) {
      // 补页、折叠和改变行高时，保留仍存在的第一条可见行。
      const previousTop = top ?? saved.top
      const first = Math.max(
        0,
        Math.floor((previousTop - listTopInset) / saved.rowHeight) -
          saved.prefix
      )
      const limit = Math.min(
        saved.rows.length,
        first + Math.ceil(saved.height / saved.rowHeight) + 1
      )
      top = previousTop
      for (let index = first; index < limit; index++) {
        const next = rowIndex.get(saved.rows[index].key)
        if (next === undefined) continue
        top +=
          (next + prefix) * rowHeight - (index + saved.prefix) * saved.rowHeight
        break
      }
    }
    const maximum = el.scrollHeight - height
    const target = Math.max(0, Math.min(maximum, Math.round(top ?? maximum)))
    if (target !== el.scrollTop) el.scrollTop = target
    // 工作区重新挂载时，分栏可能先铺开成内容高度；这时保留要恢复的位置。
    viewport.listTop = maximum > 0 && top !== undefined ? target : top
    position.current = {
      rows,
      historyHead,
      prefix,
      rowHeight,
      height,
      maximum,
      top: target,
      visible: Math.max(1, height - inset),
    }
    setShowEnd(maximum - target > 2)
    if (reveal !== undefined) onReveal(rows[reveal].key)
  })
  useLayoutEffect(() => {
    applyPosition()
  }, [active, historyHead, prefix, reveal, rowHeight, rowIndex, rows, viewport])
  useLayoutEffect(() => {
    const observer = new ResizeObserver(() => applyPosition())
    observer.observe(scrollRef.current!)
    observer.observe(contentRef.current!, { box: "border-box" })
    return () => observer.disconnect()
  }, [])
  return (
    <div
      className="relative flex min-h-0 flex-1 flex-col"
      style={{ "--trajectory-row-height": `${rowHeight}px` } as CSSProperties}
    >
      <div
        ref={scrollRef}
        aria-label={t("trajectory.title")}
        data-trajectory-follow={!showEnd || undefined}
        className="trajectory-list-scroll relative min-h-0 flex-1 overflow-y-auto overscroll-y-contain [overflow-anchor:none]"
        onScroll={(event) => {
          const el = event.currentTarget
          if (!active || !el.clientHeight) return
          const saved = position.current
          const maximum = el.scrollHeight - el.clientHeight
          // 页脚出现后内容先变高；等恢复原位置，再接收真正的滚动位置。
          if (saved.height !== el.clientHeight || saved.maximum !== maximum)
            return
          const top = el.scrollTop
          const previous = viewport.listTop
          const atEnd = maximum - top <= 2
          if (top === saved.top) return
          saved.top = top
          viewport.listTop = atEnd ? undefined : top
          setShowEnd(!atEnd)
          if (rows.length)
            onScroll(
              top,
              maximum,
              saved.visible,
              rowHeight,
              listTopInset + prefix * rowHeight
            )
          if (
            top < rowHeight + listTopInset &&
            (previous ?? Infinity) >= rowHeight + listTopInset
          )
            onEarlier?.()
        }}
      >
        <div ref={contentRef}>
          <div className="relative" style={{ height: virtual.getTotalSize() }}>
            {virtual.getVirtualItems().map(({ index, start }) => (
              <div
                key={rows[index - prefix]?.key ?? "earlier"}
                className="trajectory-list-slot absolute inset-x-0"
                style={{ top: start }}
              >
                {index < prefix ? earlierRow : renderRow(rows[index - prefix])}
              </div>
            ))}
          </div>
          {!rows.length && empty}
        </div>
      </div>
      <Button
        hidden={!showEnd}
        variant="outline"
        size="icon"
        className="trajectory-list-end shadow-sm"
        aria-label={t("common.actions.scrollToBottom")}
        onClick={() =>
          scrollRef.current?.scrollTo({
            top: scrollRef.current.scrollHeight,
            behavior: "smooth",
          })
        }
      >
        <ArrowDownIcon />
      </Button>
    </div>
  )
}
