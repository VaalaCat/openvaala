import {
  ArrowUpRight,
  CircleCheck,
  CirclePause,
  CircleStop,
  CircleX,
  MenuIcon,
  SearchIcon,
} from "lucide-react"
import { memo, useEffect, useMemo, useRef, useState } from "react"
import type { ParseKeys } from "i18next"
import { useInfiniteQuery, useQuery } from "@tanstack/react-query"
import { useStore } from "@nanostores/react"
import { useTranslation } from "react-i18next"
import { BrandIcon } from "@/components/base/brand-icon"
import { LatticeLoader } from "@/components/base/lattice-loader"
import { ListEmpty } from "@/components/base/list-empty"
import { ListSearch } from "@/components/base/list-search"
import { NavigationButton } from "@/components/base/navigation-button"
import { OverflowTooltip } from "@/components/base/overflow-tooltip"
import { RequestError } from "@/components/base/request-error"
import { sidebarIconButtonProps } from "@/components/base/sidebar-icon-button"
import { TokenNumberValue } from "@/components/base/token-number-value"
import { useServerConnection } from "@/components/server-connection-provider"
import { Button, buttonVariants } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { SidebarMenuButton } from "@/components/ui/sidebar"
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip"
import type { ConversationSync } from "@/lib/api/conversation-sync"
import type { SessionID, SessionState } from "@/lib/api/protocol.gen"
import { $agentSort, $showBackgroundAgents } from "@/lib/appearance/preferences"
import { getConversationPath, getSessionPath } from "@/lib/paths"
import { agentCatalogOptions } from "@/lib/query/agent-settings"
import { sessionListOptions } from "@/lib/query/session"
import { formatRelativeTime } from "@/lib/relative-time"
import { shouldShowLoadError } from "@/lib/rpc-error"
import {
  arrangeAgentTree,
  getSessionName,
  type SessionTreeNode,
} from "@/lib/session-tree"
import { cn } from "@/lib/utils"
import { useIsSessionLinked } from "./session-link-context"
import { SessionMenu } from "./session-menu"

const sessionStates = {
  idle: "conversation.tool.agent.sessionState.idle",
  running: "conversation.tool.agent.sessionState.running",
  stopping: "conversation.tool.agent.sessionState.stopping",
  stopped: "conversation.tool.agent.sessionState.stopped",
} as const satisfies Record<SessionState, ParseKeys>

const recentPageSize = 10

// 展示当前对话的 Agent 树、搜索和显示设置。
export function AgentsTree({ sync }: { sync: ConversationSync }) {
  // 1. 合并已读页和订阅数据，保留订阅里的运行状态与累计用量。
  const { t } = useTranslation()
  const sessions = useStore(sync.$sessions)
  const connection = useServerConnection()
  const catalog = useQuery(agentCatalogOptions(connection))
  const {
    data,
    hasNextPage,
    isFetching,
    isError,
    error,
    fetchNextPage,
    refetch,
  } = useInfiniteQuery(sessionListOptions(connection, sync.conversationID))
  const infos = useMemo(() => {
    const records = new Map<string, SessionTreeNode["info"]>(
      Object.entries(sessions)
    )
    for (const page of data?.pages ?? []) {
      for (const session of page.sessions ?? []) {
        const live = records.get(session.id)
        if (!live || (session.updated_at ?? 0) > (live.session.updated_at ?? 0))
          records.set(session.id, { ...live, session })
      }
    }
    return [...records.values()]
  }, [sessions, data])
  const icons = useMemo(
    () => new Map(catalog.data?.agents?.map((a) => [a.name, a.icon ?? ""])),
    [catalog.data]
  )

  // 2. 搜索时连续读剩余页；其余时间按原来的滚动触底续页。
  const [searchOpen, setSearchOpen] = useState(false)
  const [keyword, setKeyword] = useState("")
  const query = keyword.trim()
  const sentinel = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (!hasNextPage || isFetching || isError) return
    if (query) {
      void fetchNextPage()
      return
    }
    const target = sentinel.current
    if (!target) return
    const observer = new IntersectionObserver((entries) => {
      if (entries.some((entry) => entry.isIntersecting)) void fetchNextPage()
    })
    observer.observe(target)
    return () => observer.disconnect()
  }, [hasNextPage, isFetching, isError, fetchNextPage, query])
  const searchButton = useRef<HTMLButtonElement>(null)
  function closeSearch() {
    // 1. 清空筛选并把焦点移回搜索按钮。
    setKeyword("")
    setSearchOpen(false)
    searchButton.current?.focus()
  }

  // 3. 排列整组 Agent，按 Session ID 渲染各行。
  const sort = useStore($agentSort)
  const showBackground = useStore($showBackgroundAgents)
  const [recentLimit, setRecentLimit] = useState(recentPageSize)
  const [observedStarts, setObservedStarts] = useState(
    () => new Map<SessionID, number>()
  )
  useEffect(
    () =>
      sync.$sessions.subscribe((records) => {
        const observedAt = Date.now()
        setObservedStarts((previous) => {
          const starts = new Map<SessionID, number>()
          for (const { session, state } of Object.values(records)) {
            if (state === "running" || state === "stopping")
              starts.set(session.id, previous.get(session.id) ?? observedAt)
          }
          if (
            starts.size === previous.size &&
            [...starts].every(([id, time]) => previous.get(id) === time)
          )
            return previous
          return starts
        })
      }),
    [sync]
  )
  const rootName = t("conversation.session.root")
  const tree = useMemo(
    () =>
      arrangeAgentTree(
        infos,
        infos.find(({ session }) => !session.parent_session_id)?.session.id ??
          "",
        sort,
        showBackground,
        query,
        observedStarts,
        0,
        rootName
      ),
    [infos, sort, showBackground, query, observedStarts, rootName]
  )
  const isGrouped = sort === "activity"
  const limit = isGrouped && !query ? recentLimit : tree.recent.length
  const remaining = Math.max(0, tree.recent.length - limit)
  const isLinked = useIsSessionLinked(sync)
  const followed = sync.hasInitialData()
    ? sync.getFollowedSessionID()
    : undefined
  const rows: React.ReactNode[] = []
  function appendRows(nodes: SessionTreeNode[], depth: number) {
    // 1. 后台行不显示，但它的下级仍占原来的层级。
    for (const { info, children } of nodes) {
      const row = (
        <SessionTreeRow
          key={info.session.id}
          info={info}
          depth={depth}
          sync={sync}
          query={query}
          title={getSessionName(info, rootName)}
          icon={
            info.session.external
              ? (icons.get(info.session.agent_name) ?? "")
              : ""
          }
          selected={followed === info.session.id}
          isLinked={isLinked}
        />
      )
      if (
        showBackground ||
        !info.session.background ||
        info === tree.root?.info
      )
        rows.push(row)
      appendRows(children, depth + 1)
    }
  }
  if (tree.root) appendRows([tree.root], 0)
  if (isGrouped && tree.running.length)
    rows.push(
      <AgentSection
        key="running"
        label={t("conversation.panel.agents.running")}
        count={tree.running.length}
      />
    )
  appendRows(tree.running, 0)
  if (isGrouped && tree.recent.length)
    rows.push(
      <AgentSection
        key="recent"
        label={t("conversation.panel.agents.recent")}
        count={tree.recent.length}
      />
    )
  appendRows(tree.recent.slice(0, limit), 0)
  const noSubAgents = !tree.running.length && !tree.recent.length

  // 4. 搜索与显示设置留在滚动区外；没有读完全部数据时不显示无结果。
  const searchLabel = t("conversation.panel.agents.search")
  const settingsLabel = t("conversationList.displaySettings")
  return (
    <div className="sidebar-agents-tree flex min-h-0 min-w-0 flex-1 flex-col">
      <div className="conversation-list-section-heading flex h-8 shrink-0 items-center gap-1 pl-2">
        <h2 className="flex-1 text-caption color-muted">
          {t("settings.sections.agents")}
        </h2>
        <Tooltip>
          <TooltipTrigger
            render={
              <Button
                {...sidebarIconButtonProps}
                ref={searchButton}
                variant="ghost"
                size="icon"
                aria-label={searchLabel}
                aria-expanded={searchOpen}
                data-active={searchOpen || undefined}
                onClick={searchOpen ? closeSearch : () => setSearchOpen(true)}
              />
            }
          >
            <SearchIcon />
          </TooltipTrigger>
          <TooltipContent className="text-caption">
            {searchLabel}
          </TooltipContent>
        </Tooltip>
        <DropdownMenu>
          <DropdownMenuTrigger
            render={
              <Button
                {...sidebarIconButtonProps}
                variant="ghost"
                size="icon"
                aria-label={settingsLabel}
              />
            }
          >
            <MenuIcon />
          </DropdownMenuTrigger>
          <DropdownMenuContent
            align="end"
            className="sidebar-action-menu w-max min-w-40 rounded-none whitespace-nowrap"
          >
            <DropdownMenuRadioGroup
              value={sort}
              onValueChange={(value) => {
                $agentSort.set(value === "created" ? "created" : "activity")
                setRecentLimit(recentPageSize)
              }}
            >
              <DropdownMenuLabel className="color-muted">
                {t("conversation.panel.agents.sort")}
              </DropdownMenuLabel>
              <DropdownMenuRadioItem value="activity" closeOnClick>
                {t("conversation.panel.agents.activity")}
              </DropdownMenuRadioItem>
              <DropdownMenuRadioItem value="created" closeOnClick>
                {t("conversation.panel.agents.created")}
              </DropdownMenuRadioItem>
            </DropdownMenuRadioGroup>
            <DropdownMenuSeparator />
            <DropdownMenuGroup>
              <DropdownMenuCheckboxItem
                checked={showBackground}
                onCheckedChange={$showBackgroundAgents.set}
                closeOnClick
              >
                {t("conversation.panel.agents.showBackground")}
              </DropdownMenuCheckboxItem>
            </DropdownMenuGroup>
          </DropdownMenuContent>
        </DropdownMenu>
      </div>
      {searchOpen && (
        <div className="shrink-0 p-2">
          <ListSearch
            inline
            autoFocus
            keyword={keyword}
            onKeywordChange={setKeyword}
            aria-label={searchLabel}
            placeholder={searchLabel}
            onClear={closeSearch}
            className="cursor-text text-ui select-text"
            onKeyDown={(event) => {
              if (event.key === "Escape" && !event.nativeEvent.isComposing) {
                event.stopPropagation()
                closeSearch()
              }
            }}
          />
        </div>
      )}
      <div className="min-h-0 overflow-y-auto">
        <ul className="flex min-w-0 flex-col">{rows}</ul>
        {remaining > 0 && (
          <SidebarMenuButton
            className="h-8 rounded-none pl-8 text-caption color-muted"
            onClick={() => setRecentLimit(recentLimit + recentPageSize)}
          >
            {t("conversation.panel.agents.more", { count: remaining })}
          </SidebarMenuButton>
        )}
        {hasNextPage && <div ref={sentinel} />}
        {isFetching && noSubAgents && (
          <div className="p-2">
            <LatticeLoader aria-label={t("common.loading")} />
          </div>
        )}
        {isError && shouldShowLoadError(error) && (
          <RequestError
            error={error}
            onRetry={() => void (hasNextPage ? fetchNextPage() : refetch())}
          />
        )}
        {!isFetching &&
          !hasNextPage &&
          !isError &&
          (query ? !rows.length : noSubAgents) && (
            <ListEmpty
              filtered={!!query}
              title={t("conversation.panel.noSubAgents")}
              noMatchTitle={t("conversation.panel.agents.noMatch")}
              onClearFilters={closeSearch}
            />
          )}
      </div>
    </div>
  )
}

// 段标题显示当前可见的组数。
function AgentSection({ label, count }: { label: string; count: number }) {
  // 1. 标题跟随对话列表的辅助文字样式。
  return (
    <li className="conversation-list-section-heading flex h-8 shrink-0 items-center gap-2 pl-2 text-caption color-muted">
      {label}
      <span>{count}</span>
    </li>
  )
}

// 显示一个会话的名称、状态、模型及累计用量。
const SessionTreeRow = memo(function SessionTreeRow({
  info,
  icon,
  depth,
  sync,
  query,
  title,
  selected,
  isLinked,
}: {
  info: SessionTreeNode["info"]
  icon: string
  depth: number
  sync: ConversationSync
  query: string
  title: string
  selected: boolean
  isLinked: boolean
}) {
  // 1. 由订阅状态和会话记录整理当前行的显示值。
  const { t } = useTranslation()
  const { session, state, last_turn_status: result, usage } = info
  const serverID = useServerConnection().getServerID()
  const detached = session.detached_conversation_id
  const isRoot = !session.parent_session_id
  const model =
    info.active_turn_model?.ref.model_id ||
    session.model?.ref.model_id ||
    session.agent_name
  const labels = Object.entries(session.labels ?? {})
    .map(([key, value]) => (value ? `${key}=${value}` : key))
    .join(" ")
  const agentMatch =
    query &&
    session.agent_name !== title &&
    session.agent_name !== model &&
    session.agent_name.toLowerCase().includes(query.toLowerCase())
  const savedModel = session.model?.ref.model_id
  const savedModelMatch =
    query &&
    savedModel &&
    savedModel !== model &&
    savedModel.toLowerCase().includes(query.toLowerCase())
  const details = [
    agentMatch ? session.agent_name : "",
    savedModelMatch ? savedModel : "",
    labels,
  ]
    .filter(Boolean)
    .join(" ")
  const rowStyle = { paddingInlineStart: 8 + depth * 16, paddingInlineEnd: 8 }
  const busy = state === "running" || state === "stopping"

  // 2. 名称先省略，时间、状态和 token 用量保留完整。
  const row = (
    <>
      <span className="flex h-6 min-w-0 items-center gap-2">
        <BrandIcon icon={icon} className="color-subtle" />
        <OverflowTooltip
          render={
            <span className="min-w-0 flex-1 truncate text-left text-table" />
          }
        >
          {markAgentMatch(title, query)}
        </OverflowTooltip>
        {detached && (
          <Tooltip>
            <TooltipTrigger
              render={
                <span
                  className="shrink-0"
                  aria-label={t("externalSession.detached")}
                />
              }
            >
              <ArrowUpRight aria-hidden className="size-3" />
            </TooltipTrigger>
            <TooltipContent>{t("externalSession.detached")}</TooltipContent>
          </Tooltip>
        )}
        {!busy && !!session.updated_at && (
          <AgentActivityTime
            key={session.updated_at}
            timestamp={session.updated_at}
          />
        )}
        <AgentStatus state={state} result={result} />
      </span>
      <span className="flex h-5 min-w-0 items-center gap-2 pl-6 text-caption color-subtle">
        <span className="flex min-w-0 flex-1 items-center gap-2">
          <OverflowTooltip render={<span className="min-w-0 truncate" />}>
            {markAgentMatch(model, query)}
          </OverflowTooltip>
          {details && (
            <OverflowTooltip
              render={<span className="min-w-0 truncate color-muted" />}
            >
              {markAgentMatch(details, query)}
            </OverflowTooltip>
          )}
        </span>
        {usage && (usage.input > 0 || usage.output > 0) && (
          <span className="flex shrink-0 gap-2 whitespace-nowrap">
            <TokenNumberValue
              value={usage.input}
              prefix="↑"
              interactive={false}
            />
            <TokenNumberValue
              value={usage.output}
              prefix="↓"
              interactive={false}
            />
          </span>
        )}
      </span>
    </>
  )
  const rowClass = cn(
    "flex h-12 w-full min-w-0 flex-col items-stretch justify-center gap-0 rounded-none border-0 text-ui aria-[current=page]:bg-muted",
    session.background && !selected && "color-subtle"
  )
  const current = selected ? "page" : undefined
  const trigger =
    isLinked || !!detached ? (
      <NavigationButton
        to={
          detached
            ? getConversationPath(serverID, detached)
            : isRoot
              ? getConversationPath(serverID, sync.conversationID)
              : getSessionPath(serverID, sync.conversationID, session.id)
        }
        aria-current={current}
        className={cn(
          buttonVariants({ variant: "ghost" }),
          rowClass,
          "selection-value"
        )}
        style={rowStyle}
      >
        {row}
      </NavigationButton>
    ) : (
      <div aria-current={current} className={rowClass} style={rowStyle}>
        {row}
      </div>
    )
  return (
    <li className="min-w-0">
      <SessionMenu session={session} sync={sync} trigger={trigger} />
    </li>
  )
})

// 单行相对时间只在文案下一次变化时更新。
function AgentActivityTime({ timestamp }: { timestamp: number }) {
  // 1. 用和对话列表相同的时间格式，按当前单位安排下一次更新。
  const { i18n } = useTranslation()
  const [now, setNow] = useState(Date.now)
  useEffect(() => {
    const time = Date.now()
    const elapsed = Math.max(0, time - timestamp)
    const minute = 60_000
    const hour = 60 * minute
    const day = 24 * hour
    const unit = elapsed < hour ? minute : elapsed < day ? hour : day
    const next =
      elapsed < 7 * day
        ? timestamp + (Math.floor(elapsed / unit) + 1) * unit
        : new Date(new Date(time).getFullYear() + 1, 0, 1).getTime()
    const timeout = setTimeout(
      () => setNow(Date.now()),
      Math.min(86_400_000, Math.max(1, next - time))
    )
    return () => clearTimeout(timeout)
  }, [now, timestamp])
  return (
    <time
      dateTime={new Date(timestamp).toISOString()}
      className="shrink-0 text-caption whitespace-nowrap color-muted"
    >
      {formatRelativeTime(timestamp, i18n.language, now)}
    </time>
  )
}

// Agent 状态与原生面板使用相同的图标优先级。
function AgentStatus({
  state,
  result,
}: {
  state?: SessionState
  result?: SessionTreeNode["info"]["last_turn_status"]
}) {
  // 1. 运行和停止中先于上一次结果，再按会话停机状态补足。
  const { t } = useTranslation()
  const status =
    state === "running"
      ? ([LatticeLoader, sessionStates.running, "color-subtle"] as const)
      : state === "stopping"
        ? ([CirclePause, sessionStates.stopping, "color-warning"] as const)
        : result === "failed"
          ? ([
              CircleX,
              "conversation.turn.status.failed",
              "color-destructive",
            ] as const)
          : result === "interrupted"
            ? ([
                CirclePause,
                "conversation.turn.status.interrupted",
                "color-warning",
              ] as const)
            : result === "completed"
              ? ([
                  CircleCheck,
                  "conversation.turn.status.completed",
                  "color-subtle",
                ] as const)
              : state === "stopped"
                ? ([CircleStop, sessionStates.stopped, "color-subtle"] as const)
                : undefined
  if (!status) return <span aria-hidden className="size-4 shrink-0" />
  const [Icon, key, color] = status
  const label = t(key)
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <span
            className={cn(
              "flex size-4 shrink-0 items-center justify-center",
              color
            )}
            role="img"
            aria-label={label}
          />
        }
      >
        <Icon className="size-4" aria-hidden />
      </TooltipTrigger>
      <TooltipContent className="text-caption">{label}</TooltipContent>
    </Tooltip>
  )
}

// 保留原有字样，在其中标出搜索命中的片段。
function markAgentMatch(text: string, query: string) {
  // 1. 把关键字作为普通文字匹配，不解释为正则表达式。
  if (!query) return text
  const escaped = query.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")
  return text.split(new RegExp(`(${escaped})`, "giu")).map((part, index) =>
    index % 2 ? (
      <mark className="bg-(--reference-flash-color) text-inherit" key={index}>
        {part}
      </mark>
    ) : (
      part
    )
  )
}

// Session 运行阶段的文案；子 Agent 树和 list_agents 工具卡共用，serve 新增的阶段原样显示
export function SessionStateLabel({ state }: { state: string }) {
  const { t } = useTranslation()
  return (
    <>
      {Object.hasOwn(sessionStates, state)
        ? t(sessionStates[state as SessionState])
        : state}
    </>
  )
}
