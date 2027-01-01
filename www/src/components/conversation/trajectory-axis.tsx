import { useLayoutEffect, useMemo, useRef, type RefObject } from "react"
import { flushSync } from "react-dom"
import { MoreHorizontalIcon, XIcon } from "lucide-react"
import { useTranslation } from "react-i18next"
import { Button } from "@/components/ui/button"
import type { TrajectoryViewport } from "@/lib/workspace/types"
import {
  formatTrajectoryDuration,
  projectTrajectoryLane,
  trajectorySummary,
  trajectoryRangePoint,
  trajectoryWheel,
  trajectoryLiveWidth,
  trajectoryPaintedDuration,
  trajectorySpanColor,
  trajectoryToolTrackBox,
  trajectoryToolPaintOrder,
  hitTrajectoryTool,
  trajectoryScrollLimit,
  type TrajectoryRange,
  type TrajectoryAxis,
  type TrajectorySpan,
} from "@/lib/trajectory"

export type TrajectoryAxisHandle = {
  follow(left: number, atBottom: boolean): void
  reveal(key: string): void
  hover(key?: string): void
}
const laneY = [10, 26, 42]
const markHeight = 10
type AxisEdge = { row: string; request?: string; end?: boolean }
type AxisAnchor = {
  from: AxisEdge
  to?: AxisEdge
  left: number
  fraction: number
  fallback: number
}

const axisEdge = (span: TrajectorySpan, end = false): AxisEdge => ({
  row: span.row.key,
  request: span.request?.id,
  end,
})

function edgeX(axis: TrajectoryAxis, edge: AxisEdge) {
  const span = edge.request
    ? axis.requestSpan.get(edge.request)
    : axis.rowSpan.get(edge.row)
  return edge.end ? span?.right : span?.x
}

function lowerBound<T>(
  list: readonly T[],
  value: number,
  get: (item: T) => number
) {
  let a = 0,
    b = list.length
  while (a < b) {
    const m = (a + b) >>> 1
    if (get(list[m]) < value) a = m + 1
    else b = m
  }
  return a
}

export function TrajectoryTimeline(props: {
  axis: TrajectoryAxis
  numbers: ReadonlyMap<string, number>
  matches?: ReadonlyMap<string, number>
  selected?: string
  selectedRequest?: string
  band?: readonly [number, number]
  earlier: boolean
  loadEarlier(): void
  onSelect(key: string, request?: string): void
  onRange(range?: TrajectoryRange): void
  onZoom(zoom: number): boolean
  onViewport(width: number): void
  active: boolean
  viewport: TrajectoryViewport
  api: RefObject<TrajectoryAxisHandle | null>
}) {
  const { t, i18n } = useTranslation()
  const scroller = useRef<HTMLDivElement>(null)
  const canvas = useRef<HTMLCanvasElement>(null)
  const tooltip = useRef<HTMLDivElement>(null)
  const clear = useRef<HTMLButtonElement>(null)
  const snapshot = useRef(props)
  const cursor = useRef<number | undefined>(undefined)
  const hovered = useRef<TrajectorySpan | undefined>(undefined)
  const dragRange = useRef<readonly [number, number] | undefined>(undefined)
  const queueDraw = useRef<() => void>(() => {})
  const correction = useRef<AxisAnchor | undefined>(undefined)
  const lastAxis = useRef<TrajectoryAxis | undefined>(undefined)
  const following = useRef(props.viewport.axisLeft === undefined)
  const scrollLeft = useRef(props.viewport.axisLeft ?? 0)
  const lastOffset = useRef(0)
  const axisVisible = useRef(false)
  const layoutAxis = useRef<() => void>(() => {})
  const offset = props.earlier ? 28 : 0
  const lanes = useMemo(
    () =>
      laneY.map((_, lane) => props.axis.spans.filter((s) => s.lane === lane)),
    [props.axis]
  )
  const lanesRef = useRef(lanes)
  const themeRef = useRef<Record<string, string>>({})

  useLayoutEffect(() => {
    snapshot.current = props
    lanesRef.current = lanes
    const el = scroller.current!
    layoutAxis.current = () => {
      if (!props.active || !el.clientWidth) {
        axisVisible.current = false
        return
      }
      const restoring = !axisVisible.current
      axisVisible.current = true
      const axis = props.axis
      const prior = lastAxis.current
      const next = correction.current
      if (next && prior !== axis) {
        const from = edgeX(axis, next.from)
        const to = next.to && edgeX(axis, next.to)
        const px =
          from === undefined
            ? next.fallback
            : to === undefined
              ? from + next.fraction
              : from + (to - from) * next.fraction
        el.scrollLeft = px + offset - next.left
        correction.current = undefined
      } else if (
        prior &&
        (prior.firstKey !== axis.firstKey ||
          (!following.current &&
            prior.measure === axis.measure &&
            (prior.zoom !== axis.zoom ||
              (axis.measure === "token" && prior !== axis)))) &&
        prior.spans.length
      ) {
        const before = scrollLeft.current - lastOffset.current
        const index =
          prior.measure === "token"
            ? lowerBound(prior.spans, before, (span) => span.right)
            : Math.max(0, lowerBound(prior.spans, before, (span) => span.x) - 1)
        for (let i = index; i < prior.spans.length; i++) {
          const old = prior.spans[i]
          const span = old.request
            ? axis.requestSpan.get(old.request.id)
            : axis.rowSpan.get(old.row.key)
          if (!span) continue
          el.scrollLeft = span.x + offset + before - old.x
          break
        }
      } else if (following.current && prior !== axis) {
        el.scrollLeft = axis.width + offset
      } else if (restoring) {
        el.scrollLeft = scrollLeft.current
      }
      scrollLeft.current = el.scrollLeft
      props.viewport.axisLeft = following.current ? undefined : el.scrollLeft
      lastOffset.current = offset
      lastAxis.current = props.axis
      queueDraw.current()
    }
    layoutAxis.current()
  })

  useLayoutEffect(() => {
    const el = scroller.current!
    const surface = canvas.current!
    const ctx = surface.getContext("2d")!
    const tip = tooltip.current!
    const cross = clear.current!
    const abort = new AbortController()
    const opts = { signal: abort.signal }
    let frame = 0,
      hoverTimer = 0,
      edgeFrame = 0,
      zoomFrame = 0,
      wheelZoom = 0,
      busyUntil = 0
    let wheelGesture: ReturnType<typeof trajectoryWheel> | undefined
    let wheelPoint: { x: number; y: number; anchor?: AxisAnchor } | undefined
    const track = surface.parentElement!
    const reducedMotion = window.matchMedia("(prefers-reduced-motion: reduce)")
    let liveAxis: TrajectoryAxis | undefined
    let overviewLabels:
      | {
          turns: TrajectoryAxis["turns"]
          numbers: ReadonlyMap<string, number>
          font: string
          ends: Map<number, number>
          maxWidth: number
        }
      | undefined
    let liveLanes = lanesRef.current
    let toolRightPrefix: number[] = []
    let liveSpans: { lane: number; index: number }[] = []
    let liveFirst: number[] = []
    let liveWidths: number[] = []
    let liveExtent = 0
    let lastExtentAt = -Infinity
    let firstLiveAt: number | undefined
    let lastPaint = -Infinity
    let needsPaint = false
    let followTarget:
      { left: number; atEnd: boolean; from: number; start: number } | undefined
    let press:
      { x: number; y: number; from: number; moved: boolean } | undefined
    const touch = new Map<number, number>()
    let pinch: { distance: number; zoom: number } | undefined
    let singleTouch: { x: number; y: number } | undefined
    const getOffset = () => (snapshot.current.earlier ? 28 : 0)
    const viewLeft = () =>
      following.current && liveExtent
        ? Math.max(-getOffset(), liveExtent - el.clientWidth)
        : el.scrollLeft - getOffset()
    const coord = (x: number) =>
      x - el.getBoundingClientRect().left + viewLeft()
    const local = (e: PointerEvent) => ({
      x: e.clientX - el.getBoundingClientRect().left,
      y: e.clientY - el.getBoundingClientRect().top,
    })
    const find = (x: number, y: number) => {
      const lane = Math.floor((y - 7) / 16)
      const list = liveLanes[lane]
      if (!list) return
      if (lane === 2)
        return hitTrajectoryTool(
          list,
          x,
          y - laneY[2],
          devicePixelRatio,
          lowerBound(toolRightPrefix, x, (right) => right),
          toolPaintPriority
        )
      const span = list[lowerBound(list, x, (s) => s.right)]
      return span && !span.waiting && span.x <= x && x <= span.right
        ? span
        : undefined
    }
    function toolPaintPriority(span: TrajectorySpan) {
      const { selected, selectedRequest } = snapshot.current
      if (!selectedRequest && selected === span.row.key) return 2
      return hovered.current?.row.key === span.row.key &&
        hovered.current.lane === 2
        ? 1
        : 0
    }
    function readTheme() {
      const style = getComputedStyle(el)
      for (const name of [
        "user",
        "context",
        "reasoning",
        "assistant",
        "tool",
        "error",
        "neutral",
        "accent",
        "border",
        "muted",
        "background",
        "selected",
      ]) {
        themeRef.current[name] = style
          .getPropertyValue(`--trajectory-${name}`)
          .trim()
      }
      drawSoon()
    }
    function drawSoon() {
      needsPaint = true
      if (!frame) frame = requestAnimationFrame(advance)
    }
    function updateLiveExtent(extent: number) {
      track.style.setProperty(
        "--trajectory-live-width",
        extent ? `${extent + getOffset()}px` : "0px"
      )
      if (following.current) el.scrollLeft = el.scrollWidth
    }
    function updateLiveGeometry(now: number, dpr: number) {
      const { axis } = snapshot.current
      if (liveAxis !== axis) {
        liveAxis = axis
        liveLanes = lanesRef.current
        let right = 0
        toolRightPrefix = liveLanes[2].map(
          (span) => (right = Math.max(right, span.right))
        )
        liveSpans = []
        liveFirst = liveLanes.map((lane, l) => {
          let first = lane.length
          if (axis.duration)
            lane.forEach((span, index) => {
              if (span.liveSince === undefined) return
              first = Math.min(first, index)
              liveSpans.push({ lane: l, index })
            })
          return first
        })
        liveLanes = liveLanes.map((lane, i) =>
          liveFirst[i] < lane.length ? lane.slice() : lane
        )
        liveWidths = []
      }
      if (!liveSpans.length) {
        const changed = !!liveExtent
        liveExtent = 0
        firstLiveAt = undefined
        if (changed) updateLiveExtent(0)
        return changed
      }
      const shrink = Math.min(1, axis.zoom)
      firstLiveAt ??= now
      if (reducedMotion.matches && liveWidths.length && now - lastPaint < 1000)
        return false
      let changed = false
      for (const [i, { lane, index }] of liveSpans.entries()) {
        const span = lanesRef.current[lane][index]
        const width = trajectoryLiveWidth(
          span,
          axis.scale,
          now,
          dpr,
          firstLiveAt
        )
        if (width === liveWidths[i]) continue
        liveWidths[i] = width
        changed = true
      }
      if (!changed) return false
      lastPaint = now
      for (const [i, lane] of lanesRef.current.entries()) {
        const start = liveFirst[i]
        if (start < lane.length)
          projectTrajectoryLane(
            lane,
            start,
            axis.scale,
            now,
            dpr,
            liveLanes[i],
            firstLiveAt,
            i === 2 ? toolRightPrefix : undefined
          )
      }
      liveExtent = Math.min(
        trajectoryScrollLimit,
        Math.max(
          axis.width,
          ...liveLanes.map((lane, i) => {
            const last = lane.at(-1)
            if (last?.waiting && last.right === last.x) return 0
            return (
              ((i === 2 ? toolRightPrefix.at(-1) : last?.right) ?? 0) + shrink
            )
          })
        )
      )
      if (now - lastExtentAt >= 250) {
        lastExtentAt = now
        updateLiveExtent(liveExtent)
      }
      return true
    }
    function advance(now: number) {
      frame = 0
      if (!axisVisible.current || document.hidden) return
      const grew = updateLiveGeometry(now, devicePixelRatio)
      let moved = false
      if (followTarget) {
        const target = followTarget
        const ratio = reducedMotion.matches
          ? 1
          : Math.min(1, Math.max(0, (now - target.start) / 120))
        const to = target.atEnd
          ? Math.max(
              0,
              (liveExtent || snapshot.current.axis.width) +
                getOffset() -
                el.clientWidth
            )
          : target.left
        if (target.atEnd && liveExtent && to > el.scrollWidth - el.clientWidth)
          updateLiveExtent(liveExtent)
        const before = el.scrollLeft
        el.scrollLeft =
          target.from + (to - target.from) * (1 - (1 - ratio) ** 2)
        moved = el.scrollLeft !== before
        if (ratio === 1) {
          following.current = target.atEnd
          followTarget = undefined
          snapshot.current.viewport.axisLeft = following.current
            ? undefined
            : el.scrollLeft
        }
      }
      if (grew || moved || needsPaint) draw()
      needsPaint = false
      if (!frame && (liveSpans.length || followTarget))
        frame = requestAnimationFrame(advance)
    }
    document.addEventListener(
      "visibilitychange",
      () => {
        if (document.hidden) {
          cancelAnimationFrame(frame)
          frame = 0
        } else {
          drawSoon()
        }
      },
      opts
    )
    function draw() {
      const {
        axis,
        numbers,
        selected,
        selectedRequest,
        band: savedBand,
        matches,
      } = snapshot.current
      const theme = themeRef.current
      const width = el.clientWidth
      if (!width || !axisVisible.current || document.hidden) return
      const dpr = window.devicePixelRatio
      if (liveSpans.length) {
        const timings = (snapshot.current.viewport.paintedDurations ??=
          new Map())
        for (const { lane, index } of liveSpans) {
          const span = liveLanes[lane][index]
          const elapsed = trajectoryPaintedDuration(span, axis)
          if (elapsed === undefined) continue
          const id = span.request?.lastOutput ?? span.row.key
          timings.set(id, Math.max(timings.get(id) ?? 0, elapsed))
        }
      }
      if (
        surface.width !== Math.round(width * dpr) ||
        surface.height !== Math.round(68 * dpr)
      ) {
        surface.width = Math.round(width * dpr)
        surface.height = Math.round(68 * dpr)
        surface.style.width = `${width}px`
      }
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0)
      ctx.clearRect(0, 0, width, 68)
      const windowLeft = viewLeft()
      // 内容起点、宽度和滚动量分别取整，不能随滚动改变色块宽度。
      const shrink = Math.min(1, axis.zoom)
      const snap = (px: number) =>
        shrink < 1 ? px : Math.round(px * dpr) / dpr
      const paintedLeft = snap(windowLeft)
      const screen = (x: number) => snap(x) - paintedLeft
      const right = windowLeft + width
      const band = dragRange.current ?? savedBand
      ctx.font = `12px ${getComputedStyle(el).fontFamily}`
      ctx.textBaseline = "top"
      const font = ctx.font
      if (
        shrink < 1 &&
        (overviewLabels?.turns !== axis.turns ||
          overviewLabels.numbers !== numbers ||
          overviewLabels.font !== font)
      ) {
        const ends = new Map<number, number>()
        let last = -Infinity,
          maxWidth = 0
        for (const [i, turn] of axis.turns.entries()) {
          const x = turn.x + 3
          if (x < last + 8) continue
          const number = numbers.get(turn.id)
          const width = ctx.measureText(number ? `#${number}` : "Turn").width
          if (x + width > axis.width) continue
          last = x + width
          ends.set(i, last)
          maxWidth = Math.max(maxWidth, width + 3)
        }
        overviewLabels = { turns: axis.turns, numbers, font, ends, maxWidth }
      }
      const labels = shrink < 1 ? overviewLabels : undefined
      for (
        let i = Math.max(
          0,
          lowerBound(
            axis.turns,
            windowLeft - (labels?.maxWidth ?? 0),
            (turn) => turn.x
          ) - 1
        );
        i < axis.turns.length;
        i++
      ) {
        const turn = axis.turns[i]
        if (turn.x > right) break
        const x = screen(turn.x)
        const end = axis.turns[i + 1]?.x ?? axis.width
        const number = numbers.get(turn.id)
        const caption = number ? `#${number}` : "Turn"
        const labelX = turn.x + 3
        const labelEnd = labels
          ? (labels.ends.get(i) ?? -Infinity)
          : labelX + ctx.measureText(caption).width
        const captionFits = labels ? labelEnd !== -Infinity : labelEnd < end - 4
        ctx.fillStyle = theme.border
        ctx.fillRect(x, 0, snap(captionFits ? 1 : shrink), 68)
        ctx.fillStyle = theme.muted
        if (captionFits && labelEnd >= windowLeft)
          ctx.fillText(caption, screen(labelX), 55)
        const tokens = turn.tokenRange
        const start = tokens?.[0] ?? turn.start
        const stopAt = tokens?.[1] ?? turn.end
        if (
          (axis.duration || tokens) &&
          start !== undefined &&
          stopAt !== undefined
        ) {
          const available = Math.max(0, stopAt - start)
          const unit = tokens ? 1 : 5
          const step = Math.max(
            unit,
            Math.ceil(140 / axis.scale / 1000 / unit) * unit
          )
          // 刻度按轮内坐标避让，滚动只裁剪，不重新挑选刻度。
          const tickX = (sec: number) =>
            axis.timeX(start + sec * 1000) + turn.timeOffset
          const stop = Math.ceil(available / (step * 1000))
          let next = Math.max(turn.x + 83, captionFits ? labelEnd + 8 : 0)
          for (let i = 1; i < stop;) {
            let low = i,
              high = stop
            while (low < high) {
              const mid = Math.floor((low + high) / 2)
              if (tickX(mid * step) < next) low = mid + 1
              else high = mid
            }
            if (low === stop) break
            i = low + 1
            const sec = low * step
            const tick = tickX(sec)
            if (tick > right || tick >= end - 28) break
            const label = tokens
              ? `${sec}K`
              : `${Math.floor(sec / 60)}:${String(sec % 60).padStart(2, "0")}`
            const tickRight = tick + ctx.measureText(label).width
            if (tickRight > end - 4) break
            if (tickRight >= windowLeft) ctx.fillText(label, screen(tick), 55)
            next = Math.max(tick + 47, tickRight + 8)
          }
        }
      }
      if (band) {
        const x = band[0] - windowLeft,
          far = band[1] - windowLeft
        ctx.fillStyle = theme.selected
        ctx.fillRect(x, 0, far - x, 55)
        ctx.fillStyle = theme.accent
        const edge = dragRange.current ? 2 : 3
        ctx.fillRect(x, 0, edge, 55)
        ctx.fillRect(far - edge, 0, edge, 55)
      }
      const active =
        (selectedRequest ? axis.requestSpan.get(selectedRequest) : undefined) ??
        (selected ? axis.rowSpan.get(selected) : undefined)
      function paint(span: TrajectorySpan, separate = false) {
        const box =
          span.toolGroup &&
          trajectoryToolTrackBox(span.toolTrack!, span.toolGroup.count, dpr)
        const x = screen(span.x),
          y = laneY[span.lane] + (box ? box.y : 0),
          height = box ? box.height : markHeight,
          w = snap(span.right - span.x)
        if (span.waiting && w === 0) return
        const choices = span.request
          ? [span.request.first, span.request.answer, span.request.thinking]
          : [span.row.key]
        const isActive =
          active &&
          (active.request
            ? active.request.id === span.request?.id
            : active.row.key === span.row.key && !span.request)
        const dim =
          (band && (span.right < band[0] || span.x > band[1])) ||
          (matches && !choices.some((key) => key && matches.has(key)))
        if (separate) {
          ctx.fillStyle = theme.background
          ctx.fillRect(x - snap(shrink), y, w + 2 * snap(shrink), height)
        }
        ctx.globalAlpha = dim && !isActive ? 0.2 : 1
        ctx.fillStyle = theme[trajectorySpanColor(span)] ?? theme.neutral
        ctx.fillRect(x, y, w, height)
        if (span.request && !span.request.failed && span.split > span.x) {
          ctx.fillStyle = theme.reasoning
          const split = snap(span.split - span.x)
          ctx.fillRect(x, y, split, height)
          if (split < w - snap(shrink)) {
            ctx.fillStyle = theme.background
            ctx.fillRect(x + split, y, snap(shrink), height)
          }
        }
        ctx.globalAlpha = 1
        if (
          isActive ||
          span === hovered.current ||
          (span.lane === 2 && toolPaintPriority(span) === 1)
        ) {
          ctx.strokeStyle = theme.background
          ctx.lineWidth = 1
          ctx.strokeRect(x - 0.5, y - 0.5, w + 1, height + 1)
          ctx.strokeStyle = theme.accent
          ctx.globalAlpha = isActive ? 1 : 0.75
          ctx.lineWidth = isActive ? 2 : 1
          const gap = 1 + ctx.lineWidth / 2
          ctx.strokeRect(x - gap, y - gap, w + 2 * gap, height + 2 * gap)
          ctx.globalAlpha = 1
        }
      }
      const parallel: TrajectorySpan[] = []
      const overlapEdges = new Set<TrajectorySpan>()
      const trackRight: (TrajectorySpan | undefined)[] = []
      for (let lane = 0; lane < liveLanes.length; lane++) {
        const list = liveLanes[lane]
        const first =
          lane === 2
            ? lowerBound(toolRightPrefix, windowLeft, (right) => right)
            : lowerBound(list, windowLeft, (span) => span.right)
        for (let i = first; i < list.length; i++) {
          const span = list[i]
          if (span.x > right) break
          if (span.right < windowLeft) continue
          if (!span.toolGroup || span.toolGroup.count === 1) {
            paint(span)
            continue
          }
          parallel.push(span)
          const track = span.toolTrack!
          const prior = trackRight[track]
          if (prior?.toolGroup === span.toolGroup && prior.right > span.x) {
            overlapEdges.add(prior)
            overlapEdges.add(span)
            if (prior.right >= span.right) continue
          }
          trackRight[track] = span
        }
      }
      parallel.sort(
        (a, b) =>
          toolPaintPriority(a) - toolPaintPriority(b) ||
          trajectoryToolPaintOrder(a, b)
      )
      for (const span of parallel) paint(span, overlapEdges.has(span))
      if (cursor.current !== undefined) {
        ctx.fillStyle = theme.accent
        ctx.fillRect(cursor.current - 1, 0, 2, 55)
      }
      const clearAt =
        savedBand &&
        !dragRange.current &&
        savedBand[1] >= windowLeft &&
        savedBand[0] <= right
          ? Math.min(width, Math.max(24, savedBand[1] - windowLeft))
          : -1
      cross.hidden = clearAt < 0
      if (!cross.hidden)
        cross.style.insetInlineEnd = `${Math.max(4, width - clearAt + 4)}px`
    }
    function hideTip() {
      clearTimeout(hoverTimer)
      tip.hidden = true
    }
    function showTip(span: TrajectorySpan, e: PointerEvent) {
      const row = span.row
      const type = span.request
        ? coord(e.clientX) < span.split
          ? "Reasoning"
          : "Assistant"
        : row.type
      const startAt = span.request ? span.request.start : row.start
      const start = startAt
        ? new Date(startAt).toLocaleTimeString(i18n.language)
        : ""
      const end = span.request
        ? span.request.streaming
          ? undefined
          : span.request.end
        : row.end
      const tokens = span.request ? span.request.tokens : row.tokens
      tip.textContent = [
        type,
        row.name || trajectorySummary(row.text).slice(0, 180),
        start,
        end === undefined || startAt === undefined
          ? ""
          : formatTrajectoryDuration(end - startAt),
        snapshot.current.axis.measure === "token" && tokens
          ? `${tokens.estimated ? "≈" : ""}${tokens.count.toLocaleString(i18n.language)} token`
          : "",
      ]
        .filter(Boolean)
        .join("\n")
      tip.hidden = false
      tip.style.left = `${Math.min(e.clientX + 12, innerWidth - tip.offsetWidth - 8)}px`
      tip.style.top = `${Math.min(e.clientY + 14, innerHeight - tip.offsetHeight - 8)}px`
    }
    function anchor(x: number, y = 26): AxisAnchor | undefined {
      const lane = Math.max(0, Math.min(2, Math.round((y - 15) / 16)))
      const candidates = liveLanes[lane].filter((span) => !span.waiting)
      const list = candidates.length
        ? candidates
        : liveLanes
            .find((spans) => spans.some((span) => !span.waiting))
            ?.filter((span) => !span.waiting)
      if (!list) return
      const i =
        lane === 2 && candidates.length
          ? lowerBound(toolRightPrefix, x, (right) => right)
          : lowerBound(list, x, (span) => span.right)
      const next = (lane === 2 ? find(x, y) : undefined) ?? list[i]
      const previous = list[i - 1]
      // 色块内按比例定位，空白处在两条相邻边之间插值。
      const inside = next && next.x <= x
      const from = inside
        ? axisEdge(next)
        : previous
          ? axisEdge(previous, true)
          : axisEdge(next)
      const to = inside
        ? axisEdge(next, true)
        : previous && next
          ? axisEdge(next)
          : undefined
      const start = inside ? next.x : previous ? previous.right : next.x
      const end = inside ? next.right : previous && next ? next.x : undefined
      return {
        from,
        to,
        left: x - viewLeft(),
        fraction:
          end === undefined
            ? x - start
            : (x - start) / Math.max(Number.EPSILON, end - start),
        fallback: x,
      }
    }
    function load() {
      if (!snapshot.current.earlier) return
      correction.current = anchor(el.scrollLeft - getOffset())
      snapshot.current.loadEarlier()
    }
    function zoomAt(clientX: number, zoom: number, y?: number) {
      if (!snapshot.current.onZoom(zoom)) return
      correction.current = anchor(coord(clientX), y)
      following.current = false
    }
    function pick(x: number, y: number) {
      busyUntil = performance.now() + 800
      let span = find(x, y)
      if (!span && snapshot.current.axis.zoom < 1) {
        const lane = Math.floor((y - 7) / 16)
        let distance = Infinity
        for (const candidate of liveLanes[lane] ?? []) {
          if (candidate.waiting) continue
          const next = Math.max(candidate.x - x, x - candidate.right, 0)
          if (candidate.x > x && next > distance) break
          if (next >= distance) continue
          span = candidate
          distance = next
        }
      }
      if (span) {
        const id = span.request
          ? ((x < span.split ? span.request.thinking : span.request.answer) ??
            span.request.first)
          : span.row.key
        snapshot.current.onSelect(id, span.request?.id)
      } else snapshot.current.onRange(undefined)
    }
    function panAtEdge() {
      if (!press?.moved) return
      const rect = el.getBoundingClientRect()
      const delta =
        press.x < rect.left + 32 ? -14 : press.x > rect.right - 32 ? 14 : 0
      if (delta) {
        el.scrollLeft += delta
        const to = coord(press.x)
        dragRange.current = [Math.min(press.from, to), Math.max(press.from, to)]
        drawSoon()
      }
      edgeFrame = requestAnimationFrame(panAtEdge)
    }
    function updateFollowing() {
      following.current = el.scrollWidth - el.clientWidth - el.scrollLeft <= 2
      snapshot.current.viewport.axisLeft = following.current
        ? undefined
        : el.scrollLeft
    }
    el.addEventListener(
      "wheel",
      (e) => {
        e.preventDefault()
        followTarget = undefined
        const now = performance.now()
        busyUntil = now + 300
        if (hovered.current) {
          hovered.current = undefined
          hideTip()
          drawSoon()
        }
        const continuing =
          wheelGesture?.direction === "zoom" && now < wheelGesture.until
        const gesture = trajectoryWheel(e, now, wheelGesture)
        wheelGesture = gesture
        if (!gesture.delta) return
        if (gesture.direction === "zoom") {
          if (
            (!continuing && !zoomFrame) ||
            wheelPoint?.x !== e.clientX ||
            wheelPoint.y !== e.clientY
          ) {
            wheelPoint = { x: e.clientX, y: e.clientY }
          }
          // 一帧内收到的触控板增量合并成一次缩放。
          wheelZoom -= Math.max(-120, Math.min(120, gesture.delta)) * 0.00116
          if (!zoomFrame)
            zoomFrame = requestAnimationFrame(() => {
              zoomFrame = 0
              const factor = Math.exp(wheelZoom)
              wheelZoom = 0
              const point = wheelPoint
              if (factor === 1 || !point || !snapshot.current.active) return
              let changed = false
              flushSync(() => {
                const { axis, onZoom } = snapshot.current
                if (!onZoom(axis.zoom * factor)) return
                point.anchor ??= anchor(
                  coord(point.x),
                  point.y - el.getBoundingClientRect().top
                )
                correction.current = point.anchor
                following.current = false
                changed = true
              })
              if (!changed) return
              // 画布和滚动校正用同一个比例，不留一帧旧画面。
              cancelAnimationFrame(frame)
              needsPaint = true
              advance(performance.now())
            })
          return
        }
        if (following.current && liveExtent) updateLiveExtent(liveExtent)
        el.scrollLeft += gesture.delta
        updateFollowing()
        if (gesture.delta < 0 && el.scrollLeft === 0) load()
      },
      { ...opts, passive: false }
    )
    el.addEventListener(
      "scroll",
      () => {
        if (!axisVisible.current || !el.clientWidth) return
        scrollLeft.current = el.scrollLeft
        snapshot.current.viewport.axisLeft = following.current
          ? undefined
          : el.scrollLeft
        hovered.current = undefined
        hideTip()
        drawSoon()
      },
      opts
    )
    el.addEventListener(
      "pointerdown",
      (e) => {
        if (e.target instanceof Element && e.target.closest("button")) return
        followTarget = undefined
        busyUntil = performance.now() + 350
        if (e.pointerType === "touch") {
          touch.set(e.pointerId, e.clientX)
          if (touch.size === 1) singleTouch = { x: e.clientX, y: e.clientY }
          if (touch.size === 2) {
            const [a, b] = [...touch.values()]
            pinch = {
              distance: Math.max(1, Math.abs(b - a)),
              zoom: snapshot.current.axis.zoom,
            }
            singleTouch = undefined
          }
          el.setPointerCapture(e.pointerId)
        } else if (e.button === 0) {
          press = {
            x: e.clientX,
            y: local(e).y,
            from: coord(e.clientX),
            moved: false,
          }
          el.setPointerCapture(e.pointerId)
        }
      },
      opts
    )
    el.addEventListener(
      "pointermove",
      (e) => {
        if (touch.has(e.pointerId)) {
          const before = touch.get(e.pointerId)!
          touch.set(e.pointerId, e.clientX)
          if (pinch && touch.size === 2) {
            const [a, b] = [...touch.values()]
            zoomAt((a + b) / 2, (pinch.zoom * Math.abs(b - a)) / pinch.distance)
          } else if (singleTouch && Math.abs(e.clientX - singleTouch.x) > 4) {
            el.scrollLeft -= e.clientX - before
            updateFollowing()
            if (el.scrollLeft === 0 && e.clientX > before) load()
          }
          busyUntil = performance.now() + 350
          return
        }
        if (e.pointerType === "touch") return
        const p = local(e)
        cursor.current = p.x
        if (press) {
          if (!press.moved && Math.abs(e.clientX - press.x) > 3) {
            press.moved = true
            edgeFrame = requestAnimationFrame(panAtEdge)
          }
          if (press.moved) {
            press.x = e.clientX
            const to = coord(e.clientX)
            dragRange.current = [
              Math.min(press.from, to),
              Math.max(press.from, to),
            ]
            hideTip()
          }
        } else {
          const next = find(coord(e.clientX), p.y)
          if (hovered.current !== next) {
            hovered.current = next
            hideTip()
            if (next)
              hoverTimer = window.setTimeout(() => showTip(next, e), 500)
          }
        }
        drawSoon()
      },
      opts
    )
    function end(e: PointerEvent) {
      const cancelled = e.type === "pointercancel"
      const p = local(e)
      if (touch.delete(e.pointerId)) {
        if (
          !cancelled &&
          singleTouch &&
          Math.hypot(e.clientX - singleTouch.x, e.clientY - singleTouch.y) <= 4
        )
          pick(coord(e.clientX), p.y)
        if (!touch.size) {
          singleTouch = undefined
          pinch = undefined
        }
      } else if (press) {
        busyUntil = performance.now() + 800
        if (!cancelled) {
          if (dragRange.current) {
            const { axis, onRange } = snapshot.current
            const to = coord(e.clientX)
            const start = trajectoryRangePoint(
              axis,
              press.from,
              find(press.from, press.y)
            )
            const end = trajectoryRangePoint(axis, to, find(to, p.y))
            onRange([start, end])
          } else pick(coord(e.clientX), p.y)
        }
        press = undefined
        dragRange.current = undefined
        cancelAnimationFrame(edgeFrame)
        drawSoon()
      }
    }
    el.addEventListener("pointerup", end, opts)
    el.addEventListener("pointercancel", end, opts)
    el.addEventListener(
      "pointerleave",
      () => {
        cursor.current = undefined
        hovered.current = undefined
        hideTip()
        drawSoon()
      },
      opts
    )
    const canFollowList = () =>
      !(
        !axisVisible.current ||
        !el.clientWidth ||
        press ||
        touch.size ||
        performance.now() < busyUntil
      )
    function approach(left: number, atEnd: boolean) {
      if (following.current && liveExtent) updateLiveExtent(liveExtent)
      following.current = false
      if (followTarget?.left === left && followTarget.atEnd === atEnd) return
      followTarget = {
        left,
        atEnd,
        from: el.scrollLeft,
        start: performance.now(),
      }
      if (!frame) frame = requestAnimationFrame(advance)
    }
    snapshot.current.api.current = {
      follow(left, atBottom) {
        if (!canFollowList() || (atBottom && following.current)) return
        approach(left, atBottom)
      },
      reveal(key) {
        if (!canFollowList()) return
        const base = snapshot.current.axis.rowSpan.get(key)
        if (!base) return
        const index = lanesRef.current[base.lane].indexOf(base)
        const span = liveLanes[base.lane][index] ?? base
        const left = viewLeft()
        const right = left + el.clientWidth
        if (span.x >= left && span.right <= right) return
        if (span.x <= left && span.right >= right) return
        approach(
          Math.max(
            0,
            span.x < left
              ? span.x + getOffset()
              : Math.min(span.x, span.right - el.clientWidth) + getOffset()
          ),
          false
        )
      },
      hover(key) {
        hovered.current = key
          ? snapshot.current.axis.rowSpan.get(key)
          : undefined
        drawSoon()
      },
    }
    queueDraw.current = drawSoon
    const size = new ResizeObserver(([entry]) => {
      layoutAxis.current()
      const width = Math.floor(entry.contentRect.width)
      if (width) snapshot.current.onViewport(width - getOffset())
      drawSoon()
    })
    size.observe(el)
    const theme = new MutationObserver(readTheme)
    theme.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ["class"],
    })
    const more = el.querySelector<HTMLButtonElement>(
      "[data-trajectory-earlier]"
    )!
    more.addEventListener("click", load, opts)
    readTheme()
    return () => {
      abort.abort()
      size.disconnect()
      theme.disconnect()
      hideTip()
      cancelAnimationFrame(frame)
      cancelAnimationFrame(edgeFrame)
      cancelAnimationFrame(zoomFrame)
    }
  }, [i18n.language])

  return (
    <div className="trajectory-time" data-trajectory-timeline>
      <div className="trajectory-lanes text-caption color-muted" aria-hidden>
        Input
        <br />
        Model
        <br />
        Tool
      </div>
      <div className="trajectory-axis-shell">
        <div
          className="trajectory-axis"
          ref={scroller}
          tabIndex={0}
          aria-label={t("trajectory.timeline")}
        >
          <div
            className="trajectory-axis-track"
            style={{
              width: `max(${props.axis.width + offset}px, var(--trajectory-live-width, 0px))`,
            }}
          >
            <canvas ref={canvas} aria-hidden />
            <Button
              data-trajectory-earlier
              hidden={!props.earlier}
              variant="ghost"
              size="icon"
              aria-label={t("trajectory.earlier")}
            >
              <MoreHorizontalIcon />
            </Button>
          </div>
        </div>
        <Button
          ref={clear}
          hidden
          variant="ghost"
          size="icon"
          className="trajectory-axis-clear"
          onClick={() => props.onRange(undefined)}
          aria-label={t("trajectory.clearRange")}
        >
          <XIcon />
        </Button>
      </div>
      <div
        ref={tooltip}
        className="trajectory-axis-tooltip text-caption"
        role="tooltip"
        hidden
      />
    </div>
  )
}
