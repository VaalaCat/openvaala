import {
  useCallback,
  useDeferredValue,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react"
import type { WritableAtom } from "nanostores"
import type { ReplyTarget, TrajectoryViewport } from "@/lib/workspace/types"
import { resolveRevealItem, useLoadRevealTarget } from "./reveal-reply-excerpt"
import { useStore } from "@nanostores/react"
import { useInfiniteQuery } from "@tanstack/react-query"
import { useTranslation } from "react-i18next"
import {
  ArrowLeftIcon,
  BrainIcon,
  ChevronDownIcon,
  ChevronRightIcon,
  CircleAlertIcon,
  FileTextIcon,
  GitBranchIcon,
  GitCompareIcon,
  MessageSquareIcon,
  SearchIcon,
  SquareMinusIcon,
  SquarePlusIcon,
  UserIcon,
  WrenchIcon,
  XIcon,
  WorkflowIcon,
} from "lucide-react"
import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { Input } from "@/components/ui/input"
import { TrajectoryList } from "./trajectory-list"
import { TokenNumberValue } from "@/components/base/token-number-value"
import { LatticeLoader } from "@/components/base/lattice-loader"
import { RequestError } from "@/components/base/request-error"
import { useServerConnection } from "@/components/server-connection-provider"
import type { ConversationSync } from "@/lib/api/conversation-sync"
import { turnListOptions } from "@/lib/query/session"
import { useVisibleConversationStore } from "@/lib/conversation-message-stores"
import {
  buildTrajectory,
  trajectoryZoomBounds,
  type TrajectoryAxis,
  type TrajectoryMeasure,
  formatTrajectoryDuration,
  trajectoryFallbackSummary,
  trajectoryListFollow,
  trajectoryListOffsets,
  trajectoryRowRunning,
  layoutTrajectory,
  trajectoryRowOverlaps,
  trajectoryFoldKeys,
  trajectoryRangePixels,
  type TrajectoryRange,
  trajectorySummary,
  visibleTrajectoryRows,
  type TrajectoryListRow,
  type TrajectoryRow,
  type TrajectoryType,
} from "@/lib/trajectory"
import {
  TrajectoryTimeline,
  type TrajectoryAxisHandle,
} from "./trajectory-axis"
import {
  TrajectoryDetails,
  type TrajectorySelection,
} from "./trajectory-details"

const emptyTrajectoryAxis = layoutTrajectory(buildTrajectory([], {}), "time", 1)
const trajectoryMeasures = {
  time: "Duration",
  token: "Token",
  equal: "Equal",
} as const

const icons = {
  User: UserIcon,
  Agent: GitBranchIcon,
  Context: FileTextIcon,
  Reasoning: BrainIcon,
  Assistant: MessageSquareIcon,
  Tool: WrenchIcon,
  Hook: WorkflowIcon,
  Compact: FileTextIcon,
  Change: GitCompareIcon,
  Error: CircleAlertIcon,
}
const compactText = (text: string) => text.replace(/[\t\r\n]+/g, " ")

export function TrajectoryBadge({
  type,
  failed,
}: {
  type: TrajectoryType
  failed?: boolean
}) {
  const Icon = icons[type]
  return (
    <span
      className="trajectory-badge"
      data-tone={
        failed ? "error" : type === "Agent" ? "user" : type.toLowerCase()
      }
      aria-label={type}
    >
      <Icon aria-hidden />
      <span className="trajectory-badge-long" aria-hidden>
        {type}
      </span>
      <span className="trajectory-badge-short" aria-hidden>
        {type[0]}
      </span>
    </span>
  )
}

function highlight(text: string, query: string): ReactNode {
  if (!query) return text
  const at = text.toLowerCase().indexOf(query)
  return at < 0 ? (
    text
  ) : (
    <>
      {text.slice(0, at)}
      <mark>{text.slice(at, at + query.length)}</mark>
      {text.slice(at + query.length)}
    </>
  )
}

export function TrajectoryView({
  sync,
  active,
  viewport,
  onOpenMessage,
  onBack,
  $replyTarget,
  onSelectStep,
}: {
  sync: ConversationSync
  active: boolean
  viewport: TrajectoryViewport
  onOpenMessage(id: string): void
  onBack(): void
  $replyTarget: WritableAtom<ReplyTarget | undefined>
  onSelectStep(key: string): void
}) {
  const { t } = useTranslation()
  const connection = useServerConnection()
  const connected = useStore(connection.$state) === "connected"
  const replyTarget = useStore($replyTarget)
  const items = useVisibleConversationStore(sync.$items, active)
  const turnViews = useVisibleConversationStore(sync.$turns, active)
  const hasEarlier = useStore(sync.$hasEarlierItems)
  const history = useStore(sync.$historyGeneration)
  const hasInitialData = sync.hasInitialData()
  const turns = useInfiniteQuery({
    ...turnListOptions(
      connection,
      sync.conversationID,
      hasInitialData ? sync.getFollowedSessionID() : "",
      history
    ),
    enabled: active && hasInitialData && connected,
  })
  useEffect(() => {
    if (
      active &&
      turns.hasNextPage &&
      !turns.isFetching &&
      !turns.isFetchNextPageError
    )
      void turns.fetchNextPage()
  }, [active, turns])
  const { numbers, turnRecords } = useMemo(() => {
    const numbers = new Map<string, number>()
    const pages = turns.data?.pages ?? []
    const turnRecords = new Map<
      string,
      (typeof pages)[number]["turns"][number]
    >()
    for (let i = pages.length - 1; i >= 0; i--) {
      const turnsInPage = pages[i].turns
      for (let j = turnsInPage.length - 1; j >= 0; j--) {
        const turn = turnsInPage[j]
        turnRecords.set(turn.id, turn)
        if (!turns.hasNextPage && !numbers.has(turn.id))
          numbers.set(turn.id, numbers.size + 1)
      }
    }
    return { numbers, turnRecords }
  }, [turns.data, turns.hasNextPage])
  // 隐藏时暂不重算轨迹；当前选中行和滚动位置仍在原组件里。
  const [input, setInput] = useState("")
  const query = useDeferredValue(input.trim().toLowerCase())
  const [searchOpen, setSearchOpen] = useState(false)
  const switches = useRef<HTMLDivElement>(null)
  const [folds, setFolds] = useState({
    turn: false,
    Reasoning: false,
    Tool: false,
  })
  const [expanded, setExpanded] = useState<ReadonlySet<string>>(new Set())
  const [measure, setMeasure] = useState(viewport.measure ?? "time")
  useLayoutEffect(() => {
    const strip = switches.current!
    function updateEdges() {
      const max = strip.scrollWidth - strip.clientWidth
      const offset =
        getComputedStyle(strip).direction === "rtl"
          ? max + strip.scrollLeft
          : strip.scrollLeft
      strip.toggleAttribute("data-fade-left", offset > 1)
      strip.toggleAttribute("data-fade-right", offset < max - 1)
    }
    const resize = new ResizeObserver(updateEdges)
    resize.observe(strip)
    for (const button of strip.children) resize.observe(button)
    strip.addEventListener("scroll", updateEdges, { passive: true })
    updateEdges()
    return () => {
      resize.disconnect()
      strip.removeEventListener("scroll", updateEdges)
    }
  }, [])
  const [axisViewport, setAxisViewport] = useState(viewport.axisWidth ?? 0)
  const [manualZoom, setManualZoom] = useState(viewport.zoom)
  useLayoutEffect(() => {
    Object.assign(viewport, {
      measure,
      zoom: manualZoom,
      axisWidth: axisViewport,
    })
  }, [viewport, measure, manualZoom, axisViewport])
  const [range, setRange] = useState<TrajectoryRange>()
  const [selection, setSelection] = useState<TrajectorySelection>()
  const [detailOpen, setDetailOpen] = useState(false)
  const [revealKey, setRevealKey] = useState<{ key: string }>()
  const [loadingEarlier, setLoadingEarlier] = useState(false)
  const [earlierError, setEarlierError] = useState<unknown>()
  const list = useRef<HTMLDivElement>(null)
  const timeline = useRef<TrajectoryAxisHandle | null>(null)
  const data = useMemo(
    () => buildTrajectory(items, turnViews, viewport.paintedDurations),
    [items, turnViews, viewport]
  )
  const zoomBounds = useRef<
    | {
        data: typeof data
        measure: TrajectoryMeasure
        viewport: number
        min: number
        max: number
      }
    | undefined
  >(undefined)
  const [layout, setLayout] = useState<{
    data: ReturnType<typeof buildTrajectory>
    axis: TrajectoryAxis
    viewport: number
    manualZoom?: number
  }>()
  let axis: TrajectoryAxis = layout?.axis ?? emptyTrajectoryAxis
  if (
    !layout ||
    layout.data !== data ||
    axis.measure !== measure ||
    layout.manualZoom !== manualZoom ||
    layout.viewport !== axisViewport
  ) {
    const reset =
      !layout ||
      axis.measure !== measure ||
      layout?.manualZoom !== manualZoom ||
      (manualZoom === undefined && layout?.viewport !== axisViewport) ||
      (!axis.spans.length && data.rows.length > 0)
    const zoom = reset
      ? (manualZoom ??
        trajectoryZoomBounds(data, measure, axisViewport, false).min)
      : axis.zoom
    axis = layoutTrajectory(data, measure, zoom, reset ? undefined : axis)
    setLayout({
      data,
      axis,
      viewport: axisViewport,
      manualZoom,
    })
  }
  function zoomAxis(requested: number, width = axisViewport) {
    let bounds = zoomBounds.current
    if (
      bounds?.data !== data ||
      bounds.measure !== measure ||
      bounds.viewport !== width
    ) {
      bounds = {
        data,
        measure,
        viewport: width,
        ...trajectoryZoomBounds(data, measure, width, true),
      }
      zoomBounds.current = bounds
    }
    const zoom = Math.max(bounds.min, Math.min(bounds.max, requested))
    if (zoom === axis.zoom) return false
    setManualZoom(zoom)
    return true
  }
  const noticeSummaries = useMemo(
    () => ({
      turn_interrupted: t("conversation.turn.status.interrupted"),
      encrypted_reasoning_rejected: t(
        "conversation.notice.encryptedReasoningRejected"
      ),
      image: t("composer.image"),
      file: t("conversation.notice.file"),
      reference: t("reference.quoteSelection"),
    }),
    [t]
  )
  const rows = useMemo(
    () => visibleTrajectoryRows(data, folds, expanded, query, noticeSummaries),
    [data, folds, expanded, query, noticeSummaries]
  )
  const rowIndex = useMemo(
    () => new Map(rows.map((entry, index) => [entry.key, index])),
    [rows]
  )
  const followMap = useRef<
    | {
        axis: TrajectoryAxis
        rows: typeof rows
        key: string
        map: ReturnType<typeof trajectoryListFollow>
      }
    | undefined
  >(undefined)
  function followList(
    top: number,
    maximum: number,
    visible: number,
    rowHeight: number,
    inset: number
  ) {
    const key = `${maximum}:${visible}:${rowHeight}:${inset}:${axisViewport}`
    let cached = followMap.current
    if (cached?.axis !== axis || cached.rows !== rows || cached.key !== key) {
      cached = {
        axis,
        rows,
        key,
        map: trajectoryListFollow(
          trajectoryListOffsets(rows, axis),
          rowHeight,
          inset,
          maximum,
          visible,
          axisViewport
        ),
      }
      followMap.current = cached
    }
    timeline.current?.follow(cached.map(top), top >= maximum - 1)
  }
  const band = range && trajectoryRangePixels(axis, range)
  const selectedRequest =
    selection?.kind === "request"
      ? data.requestByID.get(selection.id)
      : undefined
  const selectedRow =
    selection?.kind === "row" ? data.rowByKey.get(selection.id) : undefined
  const selectedTurn = selectedRequest?.turn ?? selectedRow?.turn
  const reveal = revealKey ? rowIndex.get(revealKey.key) : undefined
  const handleReveal = useCallback((key: string) => {
    timeline.current?.reveal(key)
    setRevealKey(undefined)
  }, [])
  const loadEarlier = useCallback(async () => {
    if (!hasEarlier) return false
    setLoadingEarlier(true)
    try {
      await sync.loadEarlierItems()
      setEarlierError(undefined)
      return true
    } catch (error) {
      setEarlierError(error)
      return false
    } finally {
      setLoadingEarlier(false)
    }
  }, [hasEarlier, sync])
  function expand(key: string) {
    setExpanded((previous) => new Set([...previous, key]))
  }
  function revealRow(key: string) {
    const hidden = trajectoryFoldKeys(data, folds, key)
    if (hidden.length)
      setExpanded((previous) => new Set([...previous, ...hidden]))
    if (query && !rowIndex.has(key)) setInput("")
    setRevealKey({ key })
  }
  function select(
    row: TrajectoryRow,
    open: boolean,
    reveal = false,
    axisRequest?: string
  ) {
    if (band && !trajectoryRowOverlaps(row, axis, band)) setRange(undefined)
    setSelection({ kind: "row", id: row.key, axisRequest })
    if (open) setDetailOpen(true)
    if (!reveal) timeline.current?.reveal(row.key)
    if (reveal) revealRow(row.key)
    onSelectStep(row.key)
  }
  const firstTurnRow =
    replyTarget?.turn && data.turnByID.get(replyTarget.itemID)?.rows[0]
  const firstTurnOrdinal =
    replyTarget?.turn &&
    turnRecords.get(replyTarget.itemID)?.items_range?.first_ordinal
  const targetRow = !replyTarget
    ? undefined
    : replyTarget.turn
      ? firstTurnRow &&
        (!hasEarlier ||
          (firstTurnOrdinal &&
            (items[0]?.ordinal ?? Infinity) <= firstTurnOrdinal) ||
          items[0]?.turnID !== replyTarget.itemID)
        ? firstTurnRow
        : undefined
      : data.rowByKey.get(
          resolveRevealItem(items, replyTarget.itemID, hasEarlier)?.key ?? ""
        )
  useLoadRevealTarget(
    $replyTarget,
    replyTarget,
    active && connected && hasInitialData && !earlierError && !targetRow,
    hasEarlier,
    items,
    sync,
    loadEarlier
  )
  useEffect(() => {
    if (!active || !targetRow || !replyTarget) return
    const frame = requestAnimationFrame(() => {
      if ($replyTarget.get() !== replyTarget) return
      setDetailOpen(false)
      setRange(undefined)
      setSelection({ kind: "row", id: targetRow.key })
      revealRow(targetRow.key)
      $replyTarget.set(undefined)
    })
    return () => cancelAnimationFrame(frame)
  })
  function selectRequest(id: string) {
    setSelection({ kind: "request", id })
    setDetailOpen(true)
  }
  function selectRange(next?: TrajectoryRange) {
    setRange(next)
    const pixels = next && trajectoryRangePixels(axis, next)
    if (!pixels) return
    const first = data.rows.find((row) =>
      trajectoryRowOverlaps(row, axis, pixels)
    )
    if (first) revealRow(first.key)
  }
  function renderRow(entry: TrajectoryListRow) {
    const runningLabel = t("conversation.turn.status.running")
    const isRunning = (row: TrajectoryRow) =>
      trajectoryRowRunning(
        row,
        turnViews[row.turn]?.status ?? turnRecords.get(row.turn)?.status
      )
    if (entry.kind !== "row")
      return (
        <button
          type="button"
          className="trajectory-fold text-caption color-muted"
          onClick={() => expand(entry.key)}
        >
          <ChevronRightIcon aria-hidden />
          {entry.kind === "turn" && (
            <span>
              {t("trajectory.requestCount", { count: entry.requests })}
            </span>
          )}
          {entry.Reasoning > 0 && <span>Reasoning × {entry.Reasoning}</span>}
          {entry.Tool > 0 && <span>Tool × {entry.Tool}</span>}
          {entry.kind === "turn" &&
            entry.rows.at(-1)?.view.item.kind === "turn_interrupted" && (
              <span className="shrink-0 whitespace-nowrap">
                {t("conversation.turn.status.interrupted")}
              </span>
            )}
          {entry.failed > 0 && (
            <span className="shrink-0 whitespace-nowrap color-destructive">
              {t("trajectory.failed")} × {entry.failed}
            </span>
          )}
          {entry.rows.some(isRunning) && (
            <LatticeLoader className="ml-auto" aria-label={runningLabel} />
          )}
        </button>
      )
    const row = entry.row
    const turn = data.turnByID.get(row.turn)
    const first = turn?.first === row.key
    const number = numbers.get(row.turn)
    const request = row.request ? data.requestByID.get(row.request) : undefined
    const dot = request?.first === row.key ? request : undefined
    const usage = dot?.usage
    const wholeTurn =
      row.type === "User" &&
      turn?.rows.find((each) => each.type === "User")?.key === row.key
    const start = wholeTurn ? turn?.start : row.start
    const end = wholeTurn
      ? turnRecords.get(row.turn)?.status === "running" ||
        turnViews[row.turn]?.status === "running"
        ? undefined
        : turn?.end
      : row.end
    const elapsed =
      start !== undefined &&
      end !== undefined &&
      (end > start || row.type === "Tool")
        ? Math.max(0, end - start)
        : undefined
    const dim = band && !trajectoryRowOverlaps(row, axis, band)
    const kind = row.view.item.kind
    const missingCall = kind === "tool_result"
    const interrupted = kind === "turn_interrupted"
    const fallback = missingCall
      ? t("trajectory.earlierCall")
      : row.type === "Reasoning"
        ? t("trajectory.reasoningUnavailable")
        : !row.text
          ? trajectoryFallbackSummary(row, noticeSummaries)
          : ""
    const label = [row.name, row.text || fallback].filter(Boolean).join(" ")
    return (
      <div
        className="trajectory-row text-table"
        data-trajectory-key={row.key}
        data-first={first || undefined}
        data-request-start={!!dot || undefined}
        data-selected={selectedRow?.key === row.key || undefined}
        data-selected-turn={selectedTurn === row.turn || undefined}
        data-dim={dim || undefined}
        data-failed={row.failed || undefined}
        data-type={row.type.toLowerCase()}
        onMouseEnter={() => timeline.current?.hover(row.key)}
        onMouseLeave={() => timeline.current?.hover()}
      >
        {first && (
          <span className="trajectory-turn">
            <span>Turn{number ? ` ${number}` : ""}</span>
            <span>{number ? `#${number}` : "Turn"}</span>
          </span>
        )}
        {dot && (
          <button
            type="button"
            className="trajectory-request"
            aria-label={t("trajectory.request", { number: dot.number })}
            data-failed={dot.failed || undefined}
            data-selected={selectedRequest?.id === dot.id || undefined}
            onClick={() => selectRequest(dot.id)}
          >
            <span className="trajectory-dot" />
            <span className="trajectory-dot-label text-caption">
              {t("trajectory.request", { number: dot.number })}
            </span>
          </button>
        )}
        <button
          type="button"
          className="trajectory-row-body"
          aria-label={[row.type, compactText(label).slice(0, 180)]
            .filter(Boolean)
            .join(" ")}
          aria-current={selectedRow?.key === row.key || undefined}
          onClick={(event) => {
            const scroller = event.currentTarget.closest<HTMLElement>(
              ".trajectory-list-scroll"
            )!
            const inset =
              parseFloat(getComputedStyle(scroller).scrollPaddingBottom) || 0
            const obscured =
              inset > 0 &&
              event.currentTarget.getBoundingClientRect().bottom >
                scroller.getBoundingClientRect().bottom - inset
            select(row, true, obscured || !!query)
          }}
        >
          <TrajectoryBadge type={row.type} failed={row.failed} />
          <span className="trajectory-row-text">
            <span className="trajectory-row-content">
              {row.name && (
                <span
                  className={
                    row.type === "Tool" ? "truncate text-code" : "truncate"
                  }
                >
                  {highlight(compactText(row.name), query)}
                </span>
              )}
              {row.text && (
                <span
                  className={
                    row.type === "Tool"
                      ? "truncate text-code color-muted"
                      : "truncate"
                  }
                >
                  {highlight(
                    row.type === "Tool"
                      ? compactText(row.text)
                      : trajectorySummary(row.text),
                    query
                  )}
                </span>
              )}
              {!row.name && !row.text && fallback && (
                <span className="truncate color-muted">
                  {highlight(fallback, query)}
                </span>
              )}
            </span>
            {row.resultText && !missingCall && (
              <span
                className={
                  row.failed
                    ? "trajectory-result-text text-code color-destructive"
                    : "trajectory-result-text text-code color-muted"
                }
              >
                <span aria-hidden>→</span>
                <span className="truncate">
                  {highlight(row.resultText, query)}
                </span>
              </span>
            )}
          </span>
          <span className="trajectory-count">
            {usage && (
              <TokenNumberValue value={usage.input} interactive={false} />
            )}
          </span>
          <span className="trajectory-count text-token">
            {usage &&
              usage.input > 0 &&
              `${Math.round((usage.cache_read / usage.input) * 100)}%`}
          </span>
          <span className="trajectory-count">
            {usage && (
              <TokenNumberValue value={usage.output} interactive={false} />
            )}
          </span>
          <span className="trajectory-time-value text-token color-muted">
            {row.failed && !interrupted && (
              <span className="color-destructive">
                {t("trajectory.failed")}
              </span>
            )}
            {row.toolState === "interrupted" && (
              <span>{t("conversation.tool.state.interrupted")}</span>
            )}
            {isRunning(row) ? (
              <LatticeLoader aria-label={runningLabel} />
            ) : (
              elapsed !== undefined && formatTrajectoryDuration(elapsed)
            )}
          </span>
        </button>
      </div>
    )
  }
  return (
    <section
      hidden={!active}
      inert={!active}
      className="trajectory-view"
      aria-label={t("trajectory.title")}
      onKeyDown={(event) => {
        if (
          event.target instanceof Element &&
          event.target.closest("[data-slot=dropdown-menu-trigger], [role=menu]")
        )
          return
        const inSearch = event.target instanceof HTMLInputElement
        if (event.key === "Escape") {
          if (inSearch && (input || searchOpen)) {
            setInput("")
            setSearchOpen(false)
          } else if (detailOpen) setDetailOpen(false)
          else if (range) setRange(undefined)
          else if (selection) setSelection(undefined)
          else return
          event.preventDefault()
          event.stopPropagation()
        } else if (
          !inSearch &&
          (event.key === "ArrowDown" || event.key === "ArrowUp")
        ) {
          event.preventDefault()
          const index = selectedRow ? rowIndex.get(selectedRow.key) : undefined
          const step = event.key === "ArrowDown" ? 1 : -1
          for (
            let i =
              index === undefined
                ? step > 0
                  ? 0
                  : rows.length - 1
                : index + step;
            i >= 0 && i < rows.length;
            i += step
          ) {
            const item = rows[i]
            if (item.kind === "row") {
              select(item.row, false, true)
              break
            }
          }
        } else if (
          !inSearch &&
          event.key === "Enter" &&
          selectedRow &&
          (!(event.target instanceof HTMLButtonElement) ||
            event.target.classList.contains("trajectory-row-body"))
        ) {
          event.preventDefault()
          setDetailOpen(true)
        }
      }}
    >
      <div className="trajectory-toolbar" data-search={searchOpen || undefined}>
        <Button
          variant="ghost"
          size="sm"
          className="trajectory-conversation-back text-caption"
          aria-label={t("trajectory.backConversation")}
          onMouseDown={(event) => {
            if (document.activeElement instanceof HTMLTextAreaElement)
              event.preventDefault()
          }}
          onClick={onBack}
        >
          <ArrowLeftIcon />
          <span>{t("trajectory.backConversation")}</span>
        </Button>
        <div aria-hidden className="trajectory-toolbar-divider" />
        <div
          ref={switches}
          className="trajectory-switches"
          data-trajectory-timeline
        >
          <DropdownMenu>
            <DropdownMenuTrigger
              render={
                <Button
                  variant="ghost"
                  size="sm"
                  className="trajectory-measure"
                />
              }
              aria-label={t("trajectory.blockLength", {
                measure: trajectoryMeasures[measure],
              })}
            >
              {trajectoryMeasures[measure]}
              <ChevronDownIcon aria-hidden />
            </DropdownMenuTrigger>
            <DropdownMenuContent>
              <DropdownMenuRadioGroup
                value={measure}
                onValueChange={(value) => {
                  setMeasure(value as TrajectoryMeasure)
                  setManualZoom(undefined)
                }}
              >
                {Object.entries(trajectoryMeasures).map(([key, label]) => (
                  <DropdownMenuRadioItem key={key} value={key} closeOnClick>
                    {label}
                  </DropdownMenuRadioItem>
                ))}
              </DropdownMenuRadioGroup>
            </DropdownMenuContent>
          </DropdownMenu>
          {(["turn", "Reasoning", "Tool"] as const).map((key) => (
            <Button
              key={key}
              variant="ghost"
              size="sm"
              aria-pressed={folds[key]}
              className="text-caption"
              onClick={() => {
                setFolds({ ...folds, [key]: !folds[key] })
                setExpanded(new Set())
              }}
            >
              {folds[key] ? <SquarePlusIcon /> : <SquareMinusIcon />}
              {key === "turn" ? "Turn" : key}
            </Button>
          ))}
        </div>
        <div className="trajectory-search">
          <SearchIcon aria-hidden />
          <Input
            value={input}
            onChange={(e) => setInput(e.target.value)}
            aria-label={t("trajectory.search")}
            placeholder={t("trajectory.search")}
          />
          {query && (
            <span className="text-caption color-muted">
              {t("trajectory.matches", { count: rows.length })}
            </span>
          )}
          {searchOpen && (
            <Button
              variant="ghost"
              size="icon"
              aria-label={t("trajectory.close")}
              onClick={() => {
                setSearchOpen(false)
                setInput("")
              }}
            >
              <XIcon />
            </Button>
          )}
        </div>
        <Button
          variant="ghost"
          size="icon"
          className="trajectory-search-open"
          aria-label={t("trajectory.search")}
          onClick={() => {
            setSearchOpen(true)
            requestAnimationFrame(() =>
              list.current
                ?.closest(".trajectory-view")
                ?.querySelector("input")
                ?.focus()
            )
          }}
        >
          <SearchIcon />
        </Button>
      </div>
      <TrajectoryTimeline
        axis={axis}
        numbers={numbers}
        matches={query ? rowIndex : undefined}
        band={band}
        selected={selectedRow?.key}
        selectedRequest={
          selection?.kind === "row"
            ? selection.axisRequest
            : selectedRequest?.id
        }
        earlier={hasEarlier}
        loadEarlier={loadEarlier}
        onSelect={(key, request) => {
          const row = data.rowByKey.get(key)
          if (row) select(row, true, true, request)
        }}
        onRange={selectRange}
        onZoom={zoomAxis}
        onViewport={(width) => {
          if (width === axisViewport) return
          if (manualZoom !== undefined) zoomAxis(manualZoom, width)
          setAxisViewport(width)
        }}
        active={active}
        viewport={viewport}
        api={timeline}
      />
      <div className="trajectory-main">
        <TrajectoryDetails
          active={active && detailOpen}
          row={selectedRow}
          request={selectedRequest}
          running={
            selectedRequest
              ? selectedRequest.streaming &&
                (turnViews[selectedRequest.turn]?.status ??
                  turnRecords.get(selectedRequest.turn)?.status ??
                  "running") === "running"
              : !!selectedRow &&
                trajectoryRowRunning(
                  selectedRow,
                  turnViews[selectedRow.turn]?.status ??
                    turnRecords.get(selectedRow.turn)?.status
                )
          }
          data={data}
          numbers={numbers}
          turns={turnRecords}
          sync={sync}
          close={() => setDetailOpen(false)}
          onOpenMessage={onOpenMessage}
          selectRequest={selectRequest}
          selectRow={(key) => {
            const row = data.rowByKey.get(key)
            if (row) select(row, true, true)
          }}
        >
          <div className="trajectory-list" ref={list}>
            <div
              className="trajectory-columns text-caption color-muted"
              aria-hidden
            >
              <span />
              <span />
              <span>{t("conversation.panel.context.input")}</span>
              <span>{t("trajectory.cache")}</span>
              <span>{t("conversation.panel.context.output")}</span>
              <span>{t("trajectory.elapsed")}</span>
            </div>
            <TrajectoryList
              active={active}
              viewport={viewport}
              rows={rows}
              historyHead={items[0]?.key}
              rowIndex={rowIndex}
              renderRow={renderRow}
              reveal={reveal}
              onReveal={handleReveal}
              onScroll={followList}
              earlier={hasEarlier}
              onEarlier={
                connected && !loadingEarlier && !earlierError
                  ? loadEarlier
                  : undefined
              }
              earlierRow={
                earlierError ? (
                  <RequestError error={earlierError} onRetry={loadEarlier} />
                ) : (
                  <Button
                    className="trajectory-earlier color-muted"
                    variant="ghost"
                    disabled={!connected || loadingEarlier}
                    onClick={loadEarlier}
                  >
                    {t("trajectory.earlier")}
                  </Button>
                )
              }
              empty={
                <div className="trajectory-empty text-ui color-muted">
                  {query ? t("trajectory.noMatches") : t("trajectory.empty")}
                </div>
              }
            />
          </div>
        </TrajectoryDetails>
      </div>
    </section>
  )
}
