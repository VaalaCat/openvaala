import { createElement, useState, type ReactNode } from "react"
import { useStore } from "@nanostores/react"
import { useQuery } from "@tanstack/react-query"
import { useTranslation } from "react-i18next"
import {
  ArrowLeftIcon,
  ChevronRightIcon,
  CrosshairIcon,
  XIcon,
} from "lucide-react"
import { useServerConnection } from "@/components/server-connection-provider"
import { useIsMobile } from "@/hooks/use-mobile"
import { Button } from "@/components/ui/button"
import { Drawer, DrawerContent, DrawerTitle } from "@/components/ui/drawer"
import { Tabs, TabsContent, TabsTrigger } from "@/components/ui/tabs"
import {
  ResizableHandle,
  ResizablePanel,
  ResizablePanelGroup,
} from "@/components/ui/resizable"
import { ScrollableTabsList } from "@/components/base/scrollable-tabs-list"
import { OutputBlock } from "@/components/base/output-block"
import { JsonView } from "@/components/base/json-view"
import { RequestError } from "@/components/base/request-error"
import { TokenNumberValue } from "@/components/base/token-number-value"
import { LatticeLoader } from "@/components/base/lattice-loader"
import { MarkdownView } from "./markdown-view"
import { TrajectoryBadge } from "./trajectory-view"
import { TurnStatusLabel } from "./turn-divider"
import { ItemDisclosureContext, getItemRenderer } from "@/lib/item-renderers"
import { $trajectoryLayout } from "@/lib/appearance/preferences"
import type { ConversationSync } from "@/lib/api/conversation-sync"
import type { Turn } from "@/lib/api/protocol.gen"
import { sessionDetailsOptions } from "@/lib/query/session"
import {
  formatTrajectoryDuration,
  type Trajectory,
  type TrajectoryRow,
  type TrajectoryRequest,
} from "@/lib/trajectory"
import { InlineOutputContext } from "@/lib/output-scroll"
import { parseToolArguments } from "@/lib/tool-arguments"
import { formatModelRef } from "@/lib/utils"

export type TrajectorySelection =
  | { kind: "row"; id: string; axisRequest?: string }
  | { kind: "request"; id: string }
const openTool = {
  open: true,
  isChosen: true,
  onOpenChange() {},
  resultOnly: true,
}
const pageKeys = {
  overview: "trajectory.overview",
  preview: "trajectory.preview",
  source: "trajectory.source",
  arguments: "trajectory.arguments",
  result: "trajectory.result",
  schema: "trajectory.schema",
  json: "trajectory.json",
} as const
type Page = keyof typeof pageKeys

export function TrajectoryFacts({ facts }: { facts: [string, ReactNode][] }) {
  return (
    <dl className="trajectory-facts text-table">
      {facts.map(([key, value]) => (
        <div key={key} className="contents">
          <dt className="color-muted">{key}</dt>
          <dd>{value ?? "—"}</dd>
        </div>
      ))}
    </dl>
  )
}

export function TrajectoryDetails({
  children,
  ...props
}: {
  active: boolean
  row?: TrajectoryRow
  request?: TrajectoryRequest
  running: boolean
  data: Trajectory
  numbers: ReadonlyMap<string, number>
  turns: ReadonlyMap<string, Turn>
  sync: ConversationSync
  close(): void
  onOpenMessage(id: string): void
  selectRequest(id: string): void
  selectRow(key: string): void
  children: ReactNode
}) {
  const { t } = useTranslation()
  const mobile =
    useIsMobile() &&
    (window.matchMedia("(pointer: coarse)").matches || window.innerWidth < 620)
  const layout = useStore($trajectoryLayout)
  const [sideBySide, setSideBySide] = useState(false)
  const [recent, setRecent] = useState<Page[]>(["overview"])
  const { row, request } = props
  const title = request
    ? t("trajectory.request", { number: request.number })
    : (row?.name ?? row?.type ?? t("trajectory.title"))
  const selected = props.active && !!(row || request)
  const detail =
    row || request ? (
      <DetailContents
        {...props}
        row={request ? props.data.rowByKey.get(request.first) : row}
        title={title}
        recent={recent}
        pick={(page) =>
          setRecent((previous) => [
            page,
            ...previous.filter((value) => value !== page),
          ])
        }
      />
    ) : null
  return (
    <div
      className="trajectory-detail-layout"
      ref={(element) => {
        if (!element) return
        const observer = new ResizeObserver((entries) =>
          setSideBySide(entries[0].contentRect.width >= 760)
        )
        observer.observe(element)
        return () => observer.disconnect()
      }}
    >
      <ResizablePanelGroup
        orientation="horizontal"
        defaultLayout={layout}
        onLayoutChanged={(next) => {
          if (next["trace-detail"] && next["trace-list"])
            $trajectoryLayout.set(next)
        }}
        className="min-h-0 min-w-0 flex-1"
      >
        <ResizablePanel
          id="trace-list"
          minSize="240px"
          className="relative flex min-h-0 min-w-0 flex-col"
        >
          {children}
          {selected && !mobile && !sideBySide && (
            <div className="trajectory-detail-overlay">{detail}</div>
          )}
        </ResizablePanel>
        {selected && !mobile && sideBySide && (
          <>
            <ResizableHandle className="trajectory-detail-handle" />
            <ResizablePanel
              id="trace-detail"
              minSize="320px"
              maxSize="720px"
              defaultSize={`${layout["trace-detail"] ?? 38}%`}
              className="flex min-h-0 min-w-0 flex-col"
            >
              {detail}
            </ResizablePanel>
          </>
        )}
      </ResizablePanelGroup>
      {mobile && detail && (
        <Drawer
          open={selected}
          onOpenChange={(open) => {
            if (!open) props.close()
          }}
          showSwipeHandle
        >
          <DrawerContent className="trajectory-detail-drawer text-body">
            <DrawerTitle className="sr-only">{title}</DrawerTitle>
            {detail}
          </DrawerContent>
        </Drawer>
      )}
    </div>
  )
}

function codeExcerpt(text: string | undefined) {
  return (
    <pre className="trajectory-excerpt-code text-code-reading">
      {text?.slice(0, 1800)}
    </pre>
  )
}

function DetailContents({
  title,
  row,
  request,
  running,
  data,
  numbers,
  turns,
  sync,
  close,
  onOpenMessage,
  selectRequest,
  selectRow,
  recent,
  pick,
}: Omit<Parameters<typeof TrajectoryDetails>[0], "children"> & {
  title: string
  recent: Page[]
  pick(page: Page): void
}) {
  const { t, i18n } = useTranslation()
  const connection = useServerConnection()
  const connected = useStore(connection.$state) === "connected"
  const item = row?.view.item
  const call = !request ? item?.tool_call : undefined
  const detailQuery = useQuery({
    ...sessionDetailsOptions(
      connection,
      sync.conversationID,
      sync.getFollowedSessionID()
    ),
    enabled: connected && !!call,
    staleTime: 60_000,
  })
  const schema =
    call && detailQuery.data?.tools.find((tool) => tool.name === call.name)
  const origin = row?.request ? data.requestByID.get(row.request) : undefined
  const turn = row ? turns.get(row.turn) : undefined
  const turnGroup = row ? data.turnByID.get(row.turn) : undefined
  const turnNumber = row && numbers.get(row.turn)
  const groupRows = request
    ? (turnGroup?.rows.filter((each) => each.request === request.id) ?? [])
    : []
  let pages: Page[] = ["overview", "json"]
  if (call)
    pages = [
      "overview",
      "arguments",
      "result",
      ...(schema || detailQuery.isError || detailQuery.isPending
        ? ["schema" as const]
        : []),
      "json",
    ]
  else if (
    !request &&
    row &&
    (
      ["User", "Agent", "Context", "Reasoning", "Assistant", "Compact"] as const
    ).some((kind) => kind === row.type)
  )
    pages = ["overview", "preview", "source", "json"]
  const current = recent.find((page) => pages.includes(page)) ?? "overview"
  if (!row || !item) return null
  const start = request ? request.start : row.start
  const end = running
    ? undefined
    : request
      ? request.streaming
        ? undefined
        : request.end
      : row.end
  const failed = request ? request.failed : row.failed
  const status =
    !request && item.kind === "turn_interrupted" ? (
      t("conversation.turn.status.interrupted")
    ) : !request && row.toolState === "interrupted" ? (
      t("conversation.tool.state.interrupted")
    ) : failed ? (
      t("trajectory.failed")
    ) : running ? (
      <span className="inline-flex items-center gap-2">
        <LatticeLoader aria-hidden className="color-muted" />
        {t("conversation.turn.status.running")}
      </span>
    ) : end !== undefined ||
      row.result ||
      (!data.timedTurns.has(row.turn) && turn?.status === "completed") ? (
      t("trajectory.complete")
    ) : (
      t("trajectory.unknown")
    )
  const facts: [string, ReactNode][] = []
  const usageFacts: [string, ReactNode][] = []
  if (!request && origin)
    facts.push([
      t("trajectory.origin"),
      <button
        type="button"
        className="trajectory-detail-link"
        onClick={() => selectRequest(origin.id)}
      >
        {t("trajectory.request", { number: origin.number })}
        <ChevronRightIcon />
      </button>,
    ])
  facts.push([t("trajectory.status"), status])
  if (request) {
    facts.push([
      t("conversation.panel.details.model"),
      turn?.model ? formatModelRef(turn.model.ref) : undefined,
    ])
    const error = groupRows.find((step) => step.view.item.model_error)?.view
      .item.model_error
    if (error) facts.push([t("trajectory.error"), error.message])
    const usage = request.usage
    for (const [key, value] of [
      ["conversation.panel.context.input", usage?.input],
      ["conversation.panel.context.cacheRead", usage?.cache_read],
      [
        "trajectory.newInput",
        usage && Math.max(0, usage.input - usage.cache_read),
      ],
      ["conversation.panel.context.output", usage?.output],
    ] as const)
      usageFacts.push([
        t(key),
        value === undefined ? undefined : <TokenNumberValue value={value} />,
      ])
  }
  const timingFacts: [string, ReactNode][] =
    start === undefined
      ? []
      : [
          [
            t("trajectory.start"),
            new Date(start).toLocaleTimeString(i18n.language),
          ],
        ]
  if (start !== undefined && (request || row.type !== "User"))
    timingFacts.push([
      t("trajectory.elapsed"),
      start !== undefined && end !== undefined
        ? formatTrajectoryDuration(end - start)
        : undefined,
    ])
  if (!request) facts.push(...timingFacts)
  const tokens = request ? request.tokens : row.tokens
  if (tokens && !request?.usage)
    facts.push([
      t("trajectory.addedTokens"),
      <>
        {tokens.estimated && "≈"}
        <TokenNumberValue value={tokens.count} />
      </>,
    ])
  const executor =
    row.result?.item.tool_result?.executor ??
    item.hook_run?.executor_id ??
    turn?.executors?.[0]?.id
  if (!request) facts.push([t("trajectory.executor"), executor])
  const primaryUser =
    !request &&
    row.type === "User" &&
    turnGroup?.rows.find((each) => each.type === "User")?.key === row.key
  const parsed = call && parseToolArguments(call.arguments)
  const args = parsed && (parsed.ok ? parsed.value : parsed.raw)
  const Renderer = getItemRenderer(item.kind)
  const text = row.text || row.name || ""
  const raw = request
    ? { items: groupRows.map((each) => each.view.item) }
    : row.result
      ? { call: item, result: row.result.item }
      : item
  function body(page: Page, excerpt = false): ReactNode {
    switch (page) {
      case "preview":
        return (
          <div className="trajectory-preview text-reading">
            <MarkdownView text={excerpt ? text.slice(0, 1800) : text} />
          </div>
        )
      case "source":
        return (
          <pre className="trajectory-raw text-code-reading">
            {excerpt ? text.slice(0, 1800) : text}
          </pre>
        )
      case "arguments":
        return (
          <div className="trajectory-tool-text">
            {excerpt ? (
              codeExcerpt(
                typeof args === "string" ? args : JSON.stringify(args, null, 2)
              )
            ) : typeof args === "string" ? (
              <OutputBlock copyValue={args}>
                <pre className="trajectory-raw text-code-reading">{args}</pre>
              </OutputBlock>
            ) : (
              <JsonView value={args} defaultExpandDepth={2} />
            )}
          </div>
        )
      case "result":
        return !row?.result ? (
          <p className="color-muted">{t("trajectory.noResult")}</p>
        ) : (
          <div className="trajectory-tool-text">
            <InlineOutputContext value={excerpt ? "excerpt" : "result"}>
              <ItemDisclosureContext value={openTool}>
                {createElement(Renderer, {
                  view: row.view,
                  toolResult: row.result,
                  sync,
                })}
              </ItemDisclosureContext>
            </InlineOutputContext>
          </div>
        )
      case "schema":
        return schema ? (
          <div className="trajectory-schema flex min-w-0 flex-col gap-2">
            <h4 className="text-section">{schema.name}</h4>
            <p>{schema.description}</p>
            {excerpt ? (
              codeExcerpt(JSON.stringify(schema.input_schema, null, 2))
            ) : (
              <JsonView value={schema.input_schema} defaultExpandDepth={2} />
            )}
          </div>
        ) : detailQuery.isError ? (
          <RequestError
            error={detailQuery.error}
            onRetry={() => void detailQuery.refetch()}
          />
        ) : (
          <p className="color-muted">{t("common.loading")}</p>
        )
      case "json":
        if (excerpt) return codeExcerpt(JSON.stringify(raw, null, 2))
        return <JsonView value={raw} defaultExpandDepth={1} />
      default:
        return null
    }
  }
  return (
    <div className="trajectory-detail" aria-label={title}>
      <header className="trajectory-detail-header">
        <Button
          className="trajectory-back"
          variant="ghost"
          size="icon"
          aria-label={t("trajectory.back")}
          onClick={close}
        >
          <ArrowLeftIcon />
        </Button>
        {!request && <TrajectoryBadge type={row.type} failed={row.failed} />}
        <span className="min-w-0 flex-1 truncate text-ui">
          {row.type === title ? null : title}
        </span>
        <span className="trajectory-detail-meta text-caption color-muted">
          Turn{turnNumber ? ` ${turnNumber}` : ""}
        </span>
        {!request && origin && (
          <span className="trajectory-detail-meta text-caption color-muted">
            {t("trajectory.request", { number: origin.number })}
          </span>
        )}
        {item.id && (
          <Button
            variant="ghost"
            size="icon"
            title={t("trajectory.inConversation")}
            aria-label={t("trajectory.inConversation")}
            onClick={() => {
              close()
              onOpenMessage(
                current === "result"
                  ? (row.result?.item.id ?? item.id)
                  : item.id
              )
            }}
          >
            <CrosshairIcon />
          </Button>
        )}
        <Button
          variant="ghost"
          size="icon"
          aria-label={t("trajectory.close")}
          onClick={close}
        >
          <XIcon />
        </Button>
      </header>
      <Tabs
        value={current}
        onValueChange={(page: Page) => pick(page)}
        className="min-h-0 flex-1 gap-0"
      >
        <ScrollableTabsList variant="line" aria-label={title}>
          {pages.map((page) => (
            <TabsTrigger key={page} value={page}>
              {t(pageKeys[page])}
            </TabsTrigger>
          ))}
        </ScrollableTabsList>
        {pages.map((page) => (
          <TabsContent
            key={page}
            value={page}
            className="trajectory-detail-content text-body"
          >
            {current === page &&
              (page !== "overview" ? (
                <InlineOutputContext value="result">
                  {body(page)}
                </InlineOutputContext>
              ) : (
                <>
                  <TrajectoryFacts facts={facts} />
                  {primaryUser && turnGroup && (
                    <section className="trajectory-detail-section">
                      <h4 className="text-section">
                        {t("trajectory.turnSummary")}
                      </h4>
                      <TrajectoryFacts
                        facts={[
                          [
                            t("trajectory.status"),
                            turn && (
                              <TurnStatusLabel status={turn.status} textOnly />
                            ),
                          ],
                          [
                            t("trajectory.requests"),
                            <span className="text-token">
                              {turnGroup.requests}
                            </span>,
                          ],
                          [
                            "Tool",
                            <span className="text-token">
                              {turnGroup.tools}
                            </span>,
                          ],
                          [
                            t("trajectory.failed"),
                            <span className="text-token">
                              {turnGroup.failed}
                            </span>,
                          ],
                          ...(turn?.usage
                            ? ([
                                [
                                  t("conversation.panel.context.input"),
                                  <TokenNumberValue value={turn.usage.input} />,
                                ],
                                [
                                  t("conversation.panel.context.output"),
                                  <TokenNumberValue
                                    value={turn.usage.output}
                                  />,
                                ],
                              ] as [string, ReactNode][])
                            : []),
                        ]}
                      />
                    </section>
                  )}
                  {primaryUser && turn && (
                    <details className="trajectory-detail-disclosure trajectory-detail-section">
                      <summary className="trajectory-detail-link text-section [&::-webkit-details-marker]:hidden">
                        {t("trajectory.turnRawData")}
                        <ChevronRightIcon aria-hidden />
                      </summary>
                      <InlineOutputContext value="result">
                        <JsonView value={turn} defaultExpandDepth={1} />
                      </InlineOutputContext>
                    </details>
                  )}
                  {request && (
                    <>
                      <section className="trajectory-detail-section">
                        <h4 className="text-section">
                          {t("trajectory.usage")}
                        </h4>
                        <TrajectoryFacts facts={usageFacts} />
                      </section>
                      <section className="trajectory-detail-section">
                        <TrajectoryFacts facts={timingFacts} />
                      </section>
                      <section className="trajectory-detail-section">
                        <h4 className="text-section">
                          {t("trajectory.steps")}
                        </h4>
                        {groupRows.map((step) => (
                          <Button
                            key={step.key}
                            variant="ghost"
                            className="w-full justify-start"
                            onClick={() => selectRow(step.key)}
                          >
                            <TrajectoryBadge
                              type={step.type}
                              failed={step.failed}
                            />
                            <span className="truncate">
                              {step.name ?? step.text ?? step.type}
                            </span>
                          </Button>
                        ))}
                      </section>
                    </>
                  )}
                  {pages.slice(1).map((next) => (
                    <section key={next} className="trajectory-detail-section">
                      <button
                        type="button"
                        className="trajectory-detail-link text-section"
                        onClick={() => pick(next)}
                      >
                        {t(pageKeys[next])}
                        <ChevronRightIcon />
                      </button>
                      <div className="trajectory-detail-excerpt" inert>
                        {body(next, true)}
                      </div>
                    </section>
                  ))}
                </>
              ))}
          </TabsContent>
        ))}
      </Tabs>
    </div>
  )
}
