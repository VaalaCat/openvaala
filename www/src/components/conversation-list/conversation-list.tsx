import {
  memo,
  useDeferredValue,
  useEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
  type ReactNode,
} from "react"
import { createPortal } from "react-dom"
import {
  DndContext,
  DragOverlay,
  MouseSensor,
  TouchSensor,
  pointerWithin,
  useDndContext,
  useSensor,
  useSensors,
  type DragEndEvent,
} from "@dnd-kit/core"
import { SortableContext, arrayMove } from "@dnd-kit/sortable"
import {
  useInfiniteQuery,
  useQueries,
  useQuery,
  useQueryClient,
  type QueryClient,
} from "@tanstack/react-query"
import { useStore } from "@nanostores/react"
import { MenuIcon, SearchIcon, XIcon } from "lucide-react"
import { useTranslation } from "react-i18next"
import { computed } from "nanostores"
import { useLocation, useSearchParams } from "react-router"
import { LatticeLoader } from "@/components/base/lattice-loader"
import { ListEmpty } from "@/components/base/list-empty"
import { sidebarIconButtonProps } from "@/components/base/sidebar-icon-button"
import { NavigationButton } from "@/components/base/navigation-button"
import { RequestError } from "@/components/base/request-error"
import { StatusDot } from "@/components/base/status-dot"
import {
  ConversationListItem,
  ConversationListStatus,
} from "@/components/conversation-list/conversation-list-item"
import { ProjectGroup } from "@/components/conversation-list/project-group"
import {
  useServerConnection,
  useSidebarServerPool,
} from "@/components/server-connection-provider"
import { ServerUpgradeWarning } from "@/components/server-list-label"
import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import {
  InputGroup,
  InputGroupAddon,
  InputGroupButton,
  InputGroupInput,
} from "@/components/ui/input-group"
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover"
import { SidebarGroup, useSidebar } from "@/components/ui/sidebar"
import type {
  Conversation,
  ConversationListEntry,
  Project,
} from "@/lib/api/protocol.gen"
import type {
  ConnectionState,
  ServerConnection,
} from "@/lib/api/server-connection"
import {
  $hiddenSidebarServers,
  getServerDisplay,
  setSidebarServerVisible,
} from "@/lib/api/servers"
import { getInboundThreadBindings, type WorldStatus } from "@/lib/api/world"
import {
  $conversationListDisplay,
  $expandedProjects,
  $sidebarProjectOrder,
  applySidebarProjectOrder,
  getConversationProjectKey,
  getConversationTimeGroups,
  getProjectKey,
  getDefaultExpandedProjects,
  mergeSidebarConversations,
  sortSidebarProjects,
  type ConversationListView,
} from "@/lib/conversation-display"
import { getConversationListSearch, getConversationPath } from "@/lib/paths"
import {
  conversationListOptions,
  conversationListOrder,
  conversationOptions,
  getCachedConversationListEntry,
  projectListOptions,
  type ConversationListFilter,
} from "@/lib/query/conversation"
import { executorListOptions } from "@/lib/query/executor"
import { worldThreadsOptions } from "@/lib/query/world"
import { formatRelativeTime } from "@/lib/relative-time"
import { shouldShowLoadError } from "@/lib/rpc-error"
import { cn } from "@/lib/utils"
import {
  getConversationWorkLocation,
  getWorkDirectoryParts,
} from "@/lib/work-location"

type SidebarServer = ReturnType<typeof useSidebarServerPool>[number]
const conversationSearchHintStyle = "px-2 py-2 text-caption color-muted"

function isOffline(state: ConnectionState | undefined) {
  return state !== undefined && state !== "connected" && state !== "connecting"
}

// 左栏用勾选的连接查项目、时间线和搜索；地址中的连接独立服务右侧。
export const ConversationList = memo(function ConversationList({
  worldStatus,
  viewedServerID,
  viewedConversationID,
  viewedConversation,
}: {
  worldStatus?: WorldStatus
  viewedServerID?: string
  viewedConversationID?: Conversation["id"]
  viewedConversation?: Conversation
}) {
  const { t } = useTranslation()
  const connection = useServerConnection()
  const serverID = connection.getServerID()
  const pool = useSidebarServerPool()
  const hidden = useStore($hiddenSidebarServers)
  const servers = pool.filter(({ entry }) => !hidden.includes(entry.url))
  const visibleCount = servers.length
  const [searchParams, setSearchParams] = useSearchParams()
  const keyword = searchParams.get("q") ?? ""
  const requestedSource = searchParams.get("source")
  const source =
    requestedSource === "world" || requestedSource === "all"
      ? requestedSource
      : "local"
  const view = useStore($conversationListDisplay)[serverID]?.view ?? "directory"
  const projectOrder = useStore($sidebarProjectOrder)
  const threads = useQuery({
    ...worldThreadsOptions(connection),
    enabled: worldStatus?.enabled === true,
    select: getInboundThreadBindings,
  })
  const inboundThreads = worldStatus?.enabled ? threads.data : undefined

  function setParam(name: string, value: string | undefined) {
    setSearchParams(
      (previous) => {
        const next = new URLSearchParams(previous)
        if (value) next.set(name, value)
        else next.delete(name)
        return next
      },
      { replace: true }
    )
  }

  function setDisplay({ view }: { view: ConversationListView }) {
    $conversationListDisplay.set({
      ...$conversationListDisplay.get(),
      [serverID]: { view },
    })
  }

  // 3. 渲染区段头、搜索面板和分页列表。
  return (
    <div className="flex min-h-0 flex-1 flex-col group-data-[collapsible=icon]:hidden">
      <SidebarGroup className="shrink-0 gap-2 py-0">
        <div className="conversation-list-section-heading flex h-8 items-center gap-1 pl-8">
          <h2 className="flex-1 text-caption color-muted">
            {t("conversationList.heading")}
          </h2>
          <ConversationSearch
            servers={servers}
            source={source}
            keyword={keyword}
            onKeywordChange={(value) => setParam("q", value)}
          />
          <DropdownMenu>
            <DropdownMenuTrigger
              render={
                <Button
                  type="button"
                  variant="ghost"
                  size="icon"
                  {...sidebarIconButtonProps}
                  aria-label={t("conversationList.displaySettings")}
                />
              }
            >
              <MenuIcon />
              {(view !== "directory" ||
                source !== "local" ||
                projectOrder.length > 0 ||
                visibleCount !== pool.length) && (
                <span
                  aria-hidden
                  data-slot="conversation-display-indicator"
                  className="button-corner-indicator"
                />
              )}
            </DropdownMenuTrigger>
            <DropdownMenuContent
              align="end"
              className={cn(
                "sidebar-action-menu",
                projectOrder.length > 0 && "min-w-56"
              )}
            >
              <DropdownMenuRadioGroup
                value={view}
                onValueChange={(value) =>
                  setDisplay({ view: value === "time" ? "time" : "directory" })
                }
              >
                <DropdownMenuLabel className="color-muted">
                  {t("conversationList.view.label")}
                </DropdownMenuLabel>
                <DropdownMenuRadioItem
                  value="directory"
                  closeOnClick
                >
                  {t("conversationList.view.directory")}
                </DropdownMenuRadioItem>
                <DropdownMenuRadioItem
                  value="time"
                  closeOnClick
                >
                  {t("conversationList.view.time")}
                </DropdownMenuRadioItem>
              </DropdownMenuRadioGroup>
              {(worldStatus?.enabled ||
                pool.length > 1 ||
                source !== "local") && (
                <>
                  <DropdownMenuSeparator />
                  <DropdownMenuRadioGroup
                    value={source}
                    onValueChange={(value) =>
                      setParam("source", value === "local" ? undefined : value)
                    }
                  >
                    <DropdownMenuLabel className="color-muted">
                      {t("conversationList.sourceFilter.label")}
                    </DropdownMenuLabel>
                    <DropdownMenuRadioItem
                      value="local"
                      closeOnClick
                    >
                      {t("conversationList.sourceFilter.local")}
                    </DropdownMenuRadioItem>
                    <DropdownMenuRadioItem
                      value="world"
                      closeOnClick
                    >
                      {t("conversationList.sourceFilter.world")}
                    </DropdownMenuRadioItem>
                    <DropdownMenuRadioItem
                      value="all"
                      closeOnClick
                    >
                      {t("conversationList.sourceFilter.all")}
                    </DropdownMenuRadioItem>
                  </DropdownMenuRadioGroup>
                </>
              )}
              {(pool.length > 1 ||
                pool.some(
                  ({ projectListUnsupported }) => projectListUnsupported
                )) && (
                <>
                  <DropdownMenuSeparator />
                  <DropdownMenuGroup>
                    <DropdownMenuLabel className="color-muted">
                      {t("conversationList.servers")}
                    </DropdownMenuLabel>
                    {pool.map(({ entry, state, projectListUnsupported }) => {
                      const checked = !hidden.includes(entry.url)
                      const name = getServerDisplay(entry).name
                      return (
                        <DropdownMenuCheckboxItem
                          key={entry.url}
                          className="data-disabled:pointer-events-auto"
                          checked={checked}
                          disabled={checked && visibleCount === 1}
                          closeOnClick={false}
                          onCheckedChange={(visible) =>
                            setSidebarServerVisible(entry.url, visible)
                          }
                        >
                          {name}
                          {isOffline(state) ? (
                            <StatusDot
                              tone="destructive"
                              label={t("conversationList.serverOffline", {
                                name,
                              })}
                            />
                          ) : projectListUnsupported ? (
                            <ServerUpgradeWarning />
                          ) : null}
                        </DropdownMenuCheckboxItem>
                      )
                    })}
                  </DropdownMenuGroup>
                </>
              )}
              {projectOrder.length > 0 && (
                <>
                  <DropdownMenuSeparator />
                  <DropdownMenuGroup>
                    <DropdownMenuItem
                      onClick={() => $sidebarProjectOrder.set([])}
                    >
                      {t("conversationList.directory.resetSort")}
                    </DropdownMenuItem>
                  </DropdownMenuGroup>
                </>
              )}
            </DropdownMenuContent>
          </DropdownMenu>
        </div>
      </SidebarGroup>
      <SidebarGroup className="min-h-0 flex-1 overflow-y-auto pt-0" key={view}>
        {view === "directory" ? (
          <ProjectDirectory
            servers={servers}
            projectOrder={projectOrder}
            source={source}
            connection={connection}
            viewedServerID={viewedServerID}
            viewedConversationID={viewedConversationID}
            viewedConversation={viewedConversation}
            inboundThreads={inboundThreads}
          />
        ) : (
          <MergedConversations
            servers={servers}
            filter={{ archived: false, source, order: conversationListOrder }}
            emptyState={<ListEmpty title={t("conversationList.empty.title")} />}
            renderItems={(rows) =>
              getConversationTimeGroups(rows, Date.now()).map((group) => (
                <li key={group.id}>
                  <h3 className="flex h-8 items-center pl-8 text-caption color-muted">
                    {t(group.id)}
                  </h3>
                  <ul>
                    {group.conversations.map(
                      ({ server, conversation, root_session }) => (
                        <ConversationListItem
                          key={JSON.stringify([
                            server.entry.url,
                            conversation.id,
                          ])}
                          connection={server.pool!.connection}
                          running={server.pool!.running}
                          conversation={conversation}
                          rootSession={root_session}
                          serverName={
                            servers.length > 1
                              ? getServerDisplay(server.entry).name
                              : undefined
                          }
                          isOpened={
                            server.pool!.connection.getServerID() ===
                              viewedServerID &&
                            conversation.id === viewedConversationID
                          }
                          threadBinding={
                            server.pool!.connection === connection
                              ? inboundThreads?.get(conversation.id)
                              : undefined
                          }
                        />
                      )
                    )}
                  </ul>
                </li>
              ))
            }
          />
        )}
      </SidebarGroup>
    </div>
  )
})

function ProjectDirectory({
  servers,
  projectOrder,
  source,
  connection,
  viewedServerID,
  viewedConversationID,
  viewedConversation,
  inboundThreads,
}: {
  servers: SidebarServer[]
  projectOrder: readonly string[]
  source: ConversationListFilter["source"]
  connection: ReturnType<typeof useServerConnection>
  viewedServerID?: string
  viewedConversationID?: Conversation["id"]
  viewedConversation?: Conversation
  inboundThreads?: ReturnType<typeof getInboundThreadBindings>
}) {
  const { t } = useTranslation()
  const expandedProjects = useStore($expandedProjects)
  const runningProjectKeys = useRunningProjectKeys(servers, source)
  const knownServers = servers.filter(
    ({ pool }) => pool?.connection.$serverID.get() !== undefined
  )
  const catalogs = useQueries({
    queries: knownServers.map(({ pool }) =>
      projectListOptions(pool!.connection, source)
    ),
  })
  const executors = useQueries({
    queries: knownServers.map(({ pool }, index) => ({
      ...executorListOptions(pool!.connection),
      enabled:
        pool!.connection.$state.get() === "connected" &&
        catalogs[index].data?.projects.some(
          ({ executor_id }) => !!executor_id && executor_id !== "local"
        ) === true,
    })),
  })
  const automaticProjects = sortSidebarProjects(
    catalogs.flatMap(({ data }, index) =>
      (knownServers[index].projectListUnsupported
        ? []
        : (data?.projects ?? [])
      ).map((project) => {
        const server = knownServers[index]
        const key = getProjectKey(
          server.pool!.connection.getServerID(),
          project.executor_id,
          project.directory
        )
        return {
          project,
          key,
          sortableID: JSON.stringify([server.entry.url, key]),
          server,
          executors: executors[index].data?.executors,
        }
      })
    )
  )
  const projects = applySidebarProjectOrder(automaticProjects, projectOrder)
  const defaultExpanded = getDefaultExpandedProjects(projects)
  const sortableProjects = projects.filter(({ project }) => project.directory)
  const sortableIDs = sortableProjects.map(({ sortableID }) => sortableID)
  const sensors = useSensors(
    useSensor(MouseSensor, { activationConstraint: { distance: 6 } }),
    useSensor(TouchSensor, {
      activationConstraint: { delay: 300, tolerance: 6 },
    })
  )

  function handleProjectDrop({ active, over }: DragEndEvent) {
    if (!over || active.id === over.id) return
    const from = sortableIDs.indexOf(String(active.id))
    const to = sortableIDs.indexOf(String(over.id))
    if (from === -1 || to === -1) return
    $sidebarProjectOrder.set([
      ...new Set(arrayMove(sortableProjects, from, to).map(({ key }) => key)),
    ])
  }
  const viewedProject =
    viewedConversation &&
    getConversationProjectKey(
      connection.getServerID(),
      viewedConversation,
      source
    )
  const loading =
    catalogs.some(
      (query, index) =>
        knownServers[index].state === "connected" && query.isPending
    ) || servers.some(({ state }) => state === "connecting")
  const catalogLoadError = catalogs.find(
    (query, index) =>
      !knownServers[index].projectListUnsupported &&
      query.isLoadingError &&
      shouldShowLoadError(query.error)
  )
  const offlineWithoutProjects =
    !projects.length &&
    (catalogs.some(
      (query) => query.isLoadingError && !shouldShowLoadError(query.error)
    ) ||
      servers.some(
        ({ state, projectListUnsupported }) =>
          !projectListUnsupported && isOffline(state)
      ))
  return (
    <>
      <DndContext
        sensors={sensors}
        collisionDetection={pointerWithin}
        onDragEnd={handleProjectDrop}
      >
        <SortableContext items={sortableIDs}>
          <ul className="pt-2 empty:pt-0">
            {projects.map((group) => {
              const { project, server, executors, key, sortableID } = group
              const { connection: projectConnection, running } = server.pool!
              const expanded =
                expandedProjects[key] ?? defaultExpanded.has(group)
              return (
                <ProjectGroup
                  key={sortableID}
                  sortableID={sortableID}
                  canReorder={!!project.directory && sortableIDs.length > 1}
                  project={project}
                  connection={projectConnection}
                  running={running}
                  serverName={getServerDisplay(server.entry).name}
                  source={source}
                  executor={executors?.find(
                    ({ id }) => id === project.executor_id
                  )}
                  expanded={expanded}
                  hasRunningConversation={runningProjectKeys.has(key)}
                  onToggle={() =>
                    $expandedProjects.set({
                      ...$expandedProjects.get(),
                      [key]: !expanded,
                    })
                  }
                  viewedConversationID={
                    projectConnection.getServerID() === viewedServerID
                      ? viewedConversationID
                      : undefined
                  }
                  viewedConversation={
                    projectConnection === connection && key === viewedProject
                      ? viewedConversation
                      : undefined
                  }
                  inboundThreads={
                    projectConnection === connection
                      ? inboundThreads
                      : undefined
                  }
                />
              )
            })}
          </ul>
        </SortableContext>
        <ProjectDragPreview />
      </DndContext>
      {catalogLoadError ? (
        <RequestError
          error={catalogLoadError.error}
          onRetry={() => void catalogLoadError.refetch()}
          retryDisabled={catalogLoadError.isFetching}
        />
      ) : (
        (loading || offlineWithoutProjects) && <SidebarLoading />
      )}
      {!loading &&
        !offlineWithoutProjects &&
        !projects.length &&
        !catalogs.some((query) => query.isError) &&
        knownServers.some(({ state }) => state === "connected") && (
          <ListEmpty title={t("conversationList.empty.title")} />
        )}
    </>
  )
}

// 运行集合决定哪些记录需要归组；有已加载的列表记录时不再单独读取。
function useRunningProjectKeys(
  servers: SidebarServer[],
  source: ConversationListFilter["source"]
) {
  const client = useQueryClient()
  const $runningConversations = useMemo(() => {
    const pool = servers.flatMap(({ pool, projectListUnsupported }) =>
      pool && !projectListUnsupported ? [pool] : []
    )
    return computed(
      pool.map(({ running }) => running.$conversationIDs),
      (...sets) => {
        const requests = pool.flatMap(({ connection }, index) =>
          Array.from(sets[index] ?? [], (id) => ({ connection, id }))
        )
        return [
          ...new Map(
            requests.map((item) => [
              JSON.stringify([item.connection.getServerID(), item.id]),
              item,
            ])
          ).values(),
        ]
      }
    )
  }, [servers])
  const runningConversations = useStore($runningConversations)
  const { subscribe, getSnapshot } = useMemo(
    () => createRunningConversationListSnapshot(client, runningConversations),
    [client, runningConversations]
  )
  const cached = useSyncExternalStore(subscribe, getSnapshot)
  const reads = useQueries({
    queries: runningConversations.map(({ connection, id }, index) => ({
      ...conversationOptions(connection, id),
      enabled: () => connection.$state.get() === "connected" && !cached[index],
      retryOnMount: false,
    })),
  })
  return new Set(
    runningConversations.flatMap(({ connection }, index) => {
      const conversation = cached[index] ?? reads[index].data?.conversation
      const key =
        conversation &&
        getConversationProjectKey(
          connection.getServerID(),
          conversation,
          source
        )
      return key ? [key] : []
    })
  )
}

// 分页记录更新后重新归组；同一批记录保留快照引用。
function createRunningConversationListSnapshot(
  client: QueryClient,
  runningConversations: {
    connection: ServerConnection
    id: Conversation["id"]
  }[]
) {
  let cached: (Conversation | undefined)[] = []
  return {
    subscribe: (notify: () => void) =>
      client.getQueryCache().subscribe(({ type, query }) => {
        const [, namespace, filter] = query.queryKey
        if (
          (type === "updated" || type === "removed") &&
          namespace === "conversations" &&
          (typeof filter === "object" || filter === "recent")
        )
          notify()
      }),
    getSnapshot: () => {
      const entries = runningConversations.map(
        ({ connection, id }) =>
          getCachedConversationListEntry(client, connection.getServerID(), id)
            ?.conversation
      )
      if (
        entries.some((entry, index) => entry !== cached[index]) ||
        entries.length !== cached.length
      )
        cached = entries
      return cached
    },
  }
}

// 拖动时只跟随组头，组内对话保留原位，放下后整组一起换位。
function ProjectDragPreview() {
  const { active } = useDndContext()
  return createPortal(
    <DragOverlay dropAnimation={null} className="pointer-events-none">
      {active && (
        <div
          aria-hidden
          className="flex h-10 w-fit max-w-full translate-x-4 translate-y-2 items-center border border-border bg-sidebar px-4 text-ui shadow-sm"
        >
          <span className="truncate">{active.data.current?.projectName}</span>
        </div>
      )}
    </DragOverlay>,
    document.body
  )
}

// 时间线和搜索各自维护每台服务器的游标，用同一个滚动哨兵续页。
function MergedConversations({
  servers,
  filter,
  emptyState,
  renderItems,
}: {
  servers: SidebarServer[]
  filter: ConversationListFilter
  emptyState: ReactNode
  renderItems(
    rows: (ConversationListEntry & {
      server: SidebarServer
      projects?: Project[]
    })[]
  ): ReactNode
}) {
  const knownServers = servers.filter(
    ({ pool }) => pool?.connection.$serverID.get() !== undefined
  )
  // 时间和搜索也要确认项目接口可用，旧版服务器不参与合并。
  const catalogs = useQueries({
    queries: knownServers.map(({ pool }) => ({
      ...projectListOptions(pool!.connection, filter.source),
      staleTime: 30_000,
    })),
  })
  const listedServers = knownServers.flatMap((server, index) =>
    server.projectListUnsupported ||
    (server.state === "connected" && catalogs[index].isPending)
      ? []
      : [{ server, projects: catalogs[index].data?.projects }]
  )
  const queryA = useInfiniteQuery(
    conversationListOptions(listedServers[0]?.server.pool?.connection, filter)
  )
  const queryB = useInfiniteQuery(
    conversationListOptions(listedServers[1]?.server.pool?.connection, filter)
  )
  const queryC = useInfiniteQuery(
    conversationListOptions(listedServers[2]?.server.pool?.connection, filter)
  )
  const queries = [queryA, queryB, queryC].slice(0, listedServers.length)
  const rows = mergeSidebarConversations(
    queries.map((query, index) =>
      (query.data?.pages ?? []).flatMap((page) =>
        page.conversations.map((entry) => ({
          ...entry,
          ...listedServers[index],
        }))
      )
    )
  )
  const next = queries.filter(
    (query, index) =>
      listedServers[index].server.state === "connected" &&
      query.hasNextPage &&
      !query.isFetching &&
      !query.isError
  )
  const sentinel = useRef<HTMLDivElement>(null)
  useEffect(() => {
    const element = sentinel.current
    if (!element || next.length === 0) return
    const observer = new IntersectionObserver((entries) => {
      if (entries.some(({ isIntersecting }) => isIntersecting))
        for (const query of next)
          void query.fetchNextPage({ cancelRefetch: false })
    })
    observer.observe(element)
    return () => observer.disconnect()
  }, [next])
  const loading =
    catalogs.some(
      (query, index) =>
        knownServers[index].state === "connected" && query.isPending
    ) ||
    queries.some(
      (query, index) =>
        listedServers[index].server.state === "connected" && query.isPending
    ) ||
    servers.some(({ state }) => state === "connecting")
  const loadError = !rows.length
    ? queries.find(
        (query) => query.isLoadingError && shouldShowLoadError(query.error)
      )
    : undefined
  const offlineWithoutData =
    !rows.length &&
    !queries.some((query) => query.data) &&
    servers.some(
      ({ state, projectListUnsupported }) =>
        !projectListUnsupported && isOffline(state)
    )
  return (
    <>
      {rows.length > 0 && <ul>{renderItems(rows)}</ul>}
      {loadError ? (
        <RequestError
          error={loadError.error}
          onRetry={() => void loadError.refetch()}
          retryDisabled={loadError.isFetching}
        />
      ) : loading ||
        offlineWithoutData ||
        (!rows.length && queries.some((query) => query.isLoadingError)) ||
        queries.some((query) => query.hasNextPage && query.isFetching) ? (
        <SidebarLoading />
      ) : null}
      {!loading &&
        !offlineWithoutData &&
        !rows.length &&
        !queries.some((query) => query.isError) &&
        listedServers.some(({ server }) => server.state === "connected") &&
        emptyState}
      <div ref={sentinel} />
    </>
  )
}

function SidebarLoading() {
  const { t } = useTranslation()
  return (
    <div className="flex items-center gap-2 p-2 text-caption color-muted">
      <LatticeLoader aria-hidden />
      {t("common.loading")}
    </div>
  )
}

// 弹出面板按更新时间搜索对话，选中结果后关闭并保留搜索词。
function ConversationSearch({
  servers,
  source,
  keyword,
  onKeywordChange,
}: {
  servers: SidebarServer[]
  source: ConversationListFilter["source"]
  keyword: string
  onKeywordChange(value: string): void
}) {
  // 1. 面板打开且有搜索词时，读取当前来源的搜索结果。
  const { t, i18n } = useTranslation()
  const { setOpenMobile } = useSidebar()
  const { pathname, search } = useLocation()
  const [open, setOpen] = useState(false)
  const input = useRef<HTMLInputElement>(null)
  const searchTerm = useDeferredValue(keyword.trim())
  // 2. 用浮层管理开合和焦点，结果列表独立续页。
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger
        render={
          <Button
            variant="ghost"
            size="icon"
            {...sidebarIconButtonProps}
            aria-label={t("conversationList.search")}
          />
        }
      >
        <SearchIcon />
        {keyword.trim() && (
          <span
            aria-hidden
            data-slot="conversation-search-indicator"
            className="button-corner-indicator"
          />
        )}
      </PopoverTrigger>
      <PopoverContent
        aria-label={t("conversationList.search")}
        initialFocus={input}
        align="end"
        className="max-h-(--available-height) w-80 max-w-(--available-width) gap-0 p-0 text-body select-none"
      >
        <InputGroup className="popup-search-field [&_input]:pr-8">
          <InputGroupInput
            ref={input}
            className="cursor-text text-ui select-text"
            aria-label={t("conversationList.search")}
            placeholder={t("conversationList.search")}
            autoComplete="off"
            value={keyword}
            onChange={(event) => onKeywordChange(event.target.value)}
          />
          {keyword && (
            <InputGroupAddon
              align="inline-end"
              className="absolute inset-y-0 end-0"
            >
              <InputGroupButton
                type="button"
                size="icon-sm"
                {...sidebarIconButtonProps}
                aria-label={t("common.actions.clearSearch")}
                onClick={() => {
                  onKeywordChange("")
                  input.current?.focus()
                }}
              >
                <XIcon />
              </InputGroupButton>
            </InputGroupAddon>
          )}
        </InputGroup>
        {!keyword.trim() ? (
          <div className="popup-search-results py-1">
            <p className={conversationSearchHintStyle}>
              {t("conversationList.searchHint")}
            </p>
          </div>
        ) : searchTerm ? (
          <div
            key={searchTerm}
            className="popup-search-results max-h-80 min-h-0 overflow-y-auto py-1"
          >
            <MergedConversations
              servers={servers.filter(({ state }) => state === "connected")}
              filter={{
                search_term: searchTerm,
                archived: false,
                source,
                order: conversationListOrder,
              }}
              emptyState={
                <p className={conversationSearchHintStyle}>
                  {t("conversationList.empty.noMatchTitle")}
                </p>
              }
              renderItems={(rows) =>
                rows.map(({ conversation, root_session, server, projects }) => {
                  const title =
                    conversation.title || t("conversationList.untitled")
                  const conversationPath = getConversationPath(
                    server.pool!.connection.getServerID(),
                    conversation.id
                  )
                  const { executorID, directory } =
                    getConversationWorkLocation(conversation)
                  const projectName =
                    projects?.find(
                      (project) =>
                        project.executor_id === executorID &&
                        project.directory === directory
                    )?.name ||
                    getWorkDirectoryParts(directory).name ||
                    t("conversationList.directory.unspecified")
                  return (
                    <li
                      key={JSON.stringify([server.entry.url, conversation.id])}
                      className="conversation-search-row"
                    >
                      <Button
                        variant="ghost"
                        aria-label={title}
                        className="popup-search-option h-10 w-full min-w-0 justify-start gap-2 px-2 py-0 text-ui font-normal"
                        render={
                          <NavigationButton
                            to={{
                              pathname: conversationPath,
                              search: getConversationListSearch(search),
                            }}
                            aria-current={
                              pathname === conversationPath ? "page" : undefined
                            }
                            onClick={() => {
                              setOpen(false)
                              setOpenMobile(false)
                            }}
                          />
                        }
                      >
                        <ConversationListStatus
                          conversation={conversation}
                          rootSession={root_session}
                          connection={server.pool!.connection}
                          running={server.pool!.running}
                        />
                        <span className="flex min-w-0 flex-1 flex-col">
                          <span className="flex w-full min-w-0 items-center justify-between gap-2">
                            <span className="conversation-list-title truncate color-supporting">
                              {title}
                            </span>
                            {conversation.updated_at !== undefined && (
                              <span className="shrink-0 text-caption color-muted">
                                {formatRelativeTime(
                                  conversation.updated_at,
                                  i18n.language
                                )}
                              </span>
                            )}
                          </span>
                          <span className="flex w-full min-w-0 gap-2 text-caption color-muted">
                            {servers.length > 1 && (
                              <span className="max-w-1/2 shrink-0 truncate">
                                {getServerDisplay(server.entry).name}
                              </span>
                            )}
                            <span className="truncate">{projectName}</span>
                          </span>
                        </span>
                      </Button>
                    </li>
                  )
                })
              }
            />
            {servers
              .filter(({ state }) => isOffline(state))
              .map(({ entry }) => (
                <p key={entry.url} className={conversationSearchHintStyle}>
                  {t("conversationList.searchOffline", {
                    name: getServerDisplay(entry).name,
                  })}
                </p>
              ))}
          </div>
        ) : null}
      </PopoverContent>
    </Popover>
  )
}
