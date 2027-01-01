import { useMemo, useState } from "react"
import { useStore } from "@nanostores/react"
import { useQuery } from "@tanstack/react-query"
import { useTranslation } from "react-i18next"
import { ChevronDownIcon, RefreshCwIcon, WaypointsIcon } from "lucide-react"
import { JsonView } from "@/components/base/json-view"
import { TokenNumberValue } from "@/components/base/token-number-value"
import { QueryState } from "@/components/base/query-state"
import { ScrollableTabsList } from "@/components/base/scrollable-tabs-list"
import { useServerConnection } from "@/components/server-connection-provider"
import { Button } from "@/components/ui/button"
import { Tabs, TabsContent, TabsTrigger } from "@/components/ui/tabs"
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible"
import { LatticeLoader } from "@/components/base/lattice-loader"
import type { ConversationSync } from "@/lib/api/conversation-sync"
import type {
  SessionContextUsage,
  SessionDetails,
} from "@/lib/api/protocol.gen"
import { contextUsageOptions, sessionDetailsOptions } from "@/lib/query/session"
import { formatModelRef } from "@/lib/utils"
import { shouldShowLoadError } from "@/lib/rpc-error"
import { trajectoryItemSummary } from "@/lib/trajectory"
import { TrajectoryFacts } from "./trajectory-details"

const usageKeys = {
  system: "conversation.panel.context.systemTokens",
  definitions: "conversation.panel.context.toolTokens",
  tool: "trajectory.toolTraffic",
  user: "trajectory.dialogue",
  reasoning: "trajectory.reasoning",
  other: "trajectory.other",
} as const

// 用量、配置与原始记录共用已缓存的上下文查询。
export function ContextTab({
  sync,
  onOpenMessage,
  onToggleTrajectory,
}: {
  sync: ConversationSync
  onOpenMessage(id: string): void
  onToggleTrajectory?(): void
}) {
  const { t } = useTranslation()
  const connection = useServerConnection()
  const isConnected = useStore(connection.$state) === "connected"
  const sessionID = sync.getFollowedSessionID()
  const [tab, setTab] = useState("usage")
  const usage = useQuery(
    contextUsageOptions(connection, sync.conversationID, sessionID)
  )
  const details = useQuery({
    ...sessionDetailsOptions(connection, sync.conversationID, sessionID),
    enabled: isConnected && tab === "configuration",
    staleTime: 60_000,
  })
  const busy = usage.isFetching || details.isFetching
  return (
    <Tabs value={tab} onValueChange={setTab} className="h-full min-h-0 gap-0">
      <div className="trajectory-context-tabs flex min-w-0 shrink-0 items-center justify-between border-b px-1">
        <ScrollableTabsList variant="line">
          <TabsTrigger value="usage">{t("trajectory.usage")}</TabsTrigger>
          <TabsTrigger value="configuration">
            {t("trajectory.sessionConfig")}
          </TabsTrigger>
          <TabsTrigger value="raw">
            {t("conversation.panel.rawData")}
          </TabsTrigger>
        </ScrollableTabsList>
        <div className="trajectory-context-actions">
          {onToggleTrajectory && (
            <Button
              variant="ghost"
              size="sm"
              className="trajectory-context-entry-button text-caption"
              aria-label={t("trajectory.title")}
              onClick={onToggleTrajectory}
            >
              <WaypointsIcon />
              <span>{t("trajectory.title")}</span>
            </Button>
          )}
          <Button
            variant="ghost"
            size="icon-xs"
            aria-label={t("conversation.panel.refresh")}
            disabled={busy || !isConnected}
            onClick={() => {
              void usage.refetch()
              if (tab === "configuration") void details.refetch()
            }}
          >
            {busy ? (
              <LatticeLoader aria-label={t("common.loading")} />
            ) : (
              <RefreshCwIcon />
            )}
          </Button>
        </div>
      </div>
      <TabsContent value="usage" className="min-h-0 overflow-auto">
        <QueryState shouldShowError={shouldShowLoadError} query={usage}>
          {(data) => (
            <UsageBreakdown
              usage={data}
              sync={sync}
              onOpenMessage={onOpenMessage}
            />
          )}
        </QueryState>
      </TabsContent>
      <TabsContent value="configuration" className="min-h-0 overflow-auto p-3">
        {tab === "configuration" && (
          <QueryState shouldShowError={shouldShowLoadError} query={details}>
            {(data) => <SessionConfiguration details={data} />}
          </QueryState>
        )}
      </TabsContent>
      <TabsContent value="raw" className="min-h-0 overflow-auto p-3">
        {tab === "raw" && (
          <QueryState shouldShowError={shouldShowLoadError} query={usage}>
            {(data) => <JsonView value={data} defaultExpandDepth={1} />}
          </QueryState>
        )}
      </TabsContent>
    </Tabs>
  )
}

type UsageItem = { item_id: string; category: string; tokens: number }

function isUsageItem(value: unknown): value is UsageItem {
  return (
    !!value &&
    typeof value === "object" &&
    "item_id" in value &&
    typeof value.item_id === "string" &&
    "category" in value &&
    typeof value.category === "string" &&
    "tokens" in value &&
    typeof value.tokens === "number"
  )
}

function UsageBreakdown({
  usage,
  sync,
  onOpenMessage,
}: {
  usage: SessionContextUsage
  sync: ConversationSync
  onOpenMessage(id: string): void
}) {
  const { t } = useTranslation()
  const { next_request: next, last_request: last } = usage
  const items = useStore(sync.$items)
  const { rows, calls } = useMemo(
    () => ({
      rows: new Map(items.map((view) => [view.item.id, view])),
      calls: new Map(
        items.flatMap((view) =>
          view.item.tool_call
            ? [[view.item.tool_call.call_id, view] as const]
            : []
        )
      ),
    }),
    [items]
  )
  const sources = useMemo(() => {
    const grouped: Record<
      keyof typeof usageKeys,
      { tokens: number; items: UsageItem[] }
    > = {
      system: { tokens: usage.system_tokens, items: [] },
      definitions: { tokens: usage.tool_tokens, items: [] },
      tool: { tokens: 0, items: [] },
      user: { tokens: 0, items: [] },
      reasoning: { tokens: 0, items: [] },
      other: { tokens: 0, items: [] },
    }
    for (const item of usage.items.filter(isUsageItem)) {
      const group =
        item.category === "tool_call" || item.category === "tool_result"
          ? grouped.tool
          : item.category === "reasoning"
            ? grouped.reasoning
            : ["user_input", "agent_message", "assistant_text"].includes(
                  item.category
                )
              ? grouped.user
              : grouped.other
      group.tokens += item.tokens
      group.items.push(item)
    }
    const total = Object.values(grouped).reduce(
      (acc, value) => acc + value.tokens,
      0
    )
    grouped.other.tokens += Math.max(0, next.tokens - total)
    for (const group of Object.values(grouped))
      group.items = group.items.sort((a, b) => b.tokens - a.tokens).slice(0, 5)
    return grouped
  }, [usage, next.tokens])
  const window = usage.window || next.window
  const measured = next.source !== "unknown"
  const percent = (count: number) => (window > 0 ? (count / window) * 100 : 0)
  const labels = Object.keys(usageKeys) as (keyof typeof usageKeys)[]
  return (
    <>
      <section className="trajectory-context-meter">
        <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1">
          <strong className="text-title tabular-nums">
            {measured && window > 0
              ? `${Math.round(percent(next.tokens))}%`
              : "—"}
          </strong>
          <span className="text-ui color-muted">
            {measured && <TokenNumberValue value={next.tokens} prefix="≈" />}
            {window > 0 && (
              <>
                {" "}
                / <TokenNumberValue value={window} />
              </>
            )}
          </span>
        </div>
        <div
          className="trajectory-context-bar"
          role="img"
          aria-label={t("conversation.panel.context.occupancy")}
        >
          {labels.map((label) => (
            <span
              key={label}
              data-usage-kind={label}
              style={{ flexBasis: `${percent(sources[label].tokens)}%` }}
            />
          ))}
          {window > 0 && usage.threshold_tokens > 0 && (
            <span
              className="trajectory-context-threshold"
              style={{
                insetInlineStart: `${Math.min(100, percent(usage.threshold_tokens))}%`,
              }}
            />
          )}
        </div>
        {usage.threshold_tokens > 0 && (
          <div className="text-caption color-muted">
            <TokenNumberValue value={usage.threshold_tokens} />{" "}
            {t("conversation.panel.context.threshold")}
          </div>
        )}
      </section>
      <div className="trajectory-context-categories">
        {labels.map((label) => {
          const { tokens, items: top } = sources[label]
          const caption = (
            <>
              <span
                className="trajectory-context-swatch"
                data-usage-kind={label}
              />
              <span className="min-w-0 truncate">{t(usageKeys[label])}</span>
              <span>
                {measured ? (
                  <TokenNumberValue
                    value={tokens}
                    prefix="≈"
                    interactive={false}
                  />
                ) : (
                  "—"
                )}
              </span>
            </>
          )
          const cap =
            label !== "system" && label !== "definitions" && top.length > 0
          if (!cap)
            return (
              <div
                className="trajectory-context-category text-table"
                key={label}
              >
                {caption}
              </div>
            )
          return (
            <Collapsible key={label}>
              <CollapsibleTrigger className="trajectory-context-category trajectory-context-trigger text-table">
                {caption}
                <ChevronDownIcon aria-hidden />
              </CollapsibleTrigger>
              <CollapsibleContent>
                {top.map((entry) => {
                  const view = rows.get(entry.item_id)
                  const callID = view?.item.tool_result?.call_id
                  const source = callID ? calls.get(callID) : view
                  const summary = source && trajectoryItemSummary(source)
                  const text = source
                    ? [summary?.name, summary?.text]
                        .filter(Boolean)
                        .join(" ") || source.item.kind
                    : t("trajectory.earlierEntry")
                  return (
                    <button
                      type="button"
                      className="trajectory-context-category trajectory-context-entry text-table"
                      key={entry.item_id}
                      onClick={() => onOpenMessage(entry.item_id)}
                    >
                      <span />
                      <span className="truncate">
                        {text.replace(/[\t\r\n]+/g, " ")}
                      </span>
                      <TokenNumberValue
                        value={entry.tokens}
                        prefix="≈"
                        interactive={false}
                      />
                    </button>
                  )
                })}
              </CollapsibleContent>
            </Collapsible>
          )
        })}
      </div>
      <section className="trajectory-context-last">
        <h3 className="text-section">
          {t("conversation.panel.context.lastRequest")}
        </h3>
        {last ? (
          <TrajectoryFacts
            facts={[
              [
                t("conversation.panel.details.model"),
                formatModelRef(last.model),
              ],
              [
                t("conversation.panel.context.input"),
                <TokenNumberValue value={last.usage.input} />,
              ],
              [
                t("conversation.panel.context.cacheRead"),
                <>
                  <TokenNumberValue value={last.usage.cache_read} />
                  {last.usage.input > 0 && (
                    <span className="ms-2 text-token">
                      {Math.round(
                        (last.usage.cache_read / last.usage.input) * 100
                      )}
                      %
                    </span>
                  )}
                </>,
              ],
              [
                t("conversation.panel.context.output"),
                <TokenNumberValue value={last.usage.output} />,
              ],
            ]}
          />
        ) : (
          <p className="text-caption color-muted">
            {t("conversation.panel.context.noLastRequest")}
          </p>
        )}
      </section>
    </>
  )
}

function SessionConfiguration({ details }: { details: SessionDetails }) {
  const { t } = useTranslation()
  return (
    <>
      <TrajectoryFacts
        facts={[
          [t("conversation.panel.details.agent"), details.session.agent_name],
          [
            t("conversation.panel.details.model"),
            details.model &&
              (details.model.display_name || formatModelRef(details.model.ref)),
          ],
          [
            t("conversation.panel.details.compactModel"),
            details.compact_model &&
              (details.compact_model.display_name ||
                formatModelRef(details.compact_model.ref)),
          ],
          [
            t("conversation.panel.details.executors"),
            details.executors.map((each) => each.id).join(", "),
          ],
          [
            t("conversation.panel.details.skills", {
              count: details.skills.length,
            }),
            details.skills.join(", "),
          ],
          [
            t("conversation.panel.details.tools", {
              count: details.tools.length,
            }),
            details.tools.map((tool) => tool.name).join(", "),
          ],
        ]}
      />
      <details className="mt-3">
        <summary>{t("conversation.panel.rawData")}</summary>
        <JsonView value={details} defaultExpandDepth={1} />
      </details>
    </>
  )
}
