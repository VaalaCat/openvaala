import { useInfiniteQuery, useQuery } from "@tanstack/react-query"
import { useStore } from "@nanostores/react"
import { FilterIcon } from "lucide-react"
import { useTranslation } from "react-i18next"
import { useSearchParams } from "react-router"
import { InfiniteList } from "@/components/base/infinite-list"
import { ListEmpty } from "@/components/base/list-empty"
import { ListSearch } from "@/components/base/list-search"
import { ConversationListItem } from "@/components/conversation-list/conversation-list-item"
import { useServerConnection } from "@/components/server-connection-provider"
import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { SidebarGroup } from "@/components/ui/sidebar"
import type { Order } from "@/lib/api/protocol.gen"
import {
  getInboundThreadBindings,
  parseWorldAddress,
  type WorldStatus,
} from "@/lib/api/world"
import { conversationListOptions } from "@/lib/query/conversation"
import { worldThreadsOptions } from "@/lib/query/world"
import { shouldShowLoadError } from "@/lib/rpc-error"
import { cn } from "@/lib/utils"

// 最近更新的在前，和 TUI 的恢复对话列表一致
const conversationListOrder: Order = { by: "updated_at", direction: "desc" }

// 左栏按搜索词显示未归档对话，滚到底时加载下一页。
export function ConversationList({
  worldStatus,
}: {
  worldStatus?: WorldStatus
}) {
  const { t } = useTranslation()
  const connection = useServerConnection()
  const connected = useStore(connection.$state) === "connected"
  const threads = useQuery({
    ...worldThreadsOptions(connection),
    enabled: worldStatus?.enabled === true,
    select: getInboundThreadBindings,
  })
  const inboundThreads =
    worldStatus?.enabled && threads.isSuccess ? threads.data : undefined
  const localDomain = worldStatus?.enabled
    ? parseWorldAddress(worldStatus.node_addr)?.domain
    : undefined
  const [searchParams, setSearchParams] = useSearchParams()
  const keyword = searchParams.get("q") ?? ""
  const searchTerm = keyword.trim()
  const requestedSource = searchParams.get("source")
  const source =
    worldStatus?.enabled &&
    (requestedSource === "world" || requestedSource === "all")
      ? requestedSource
      : "local"
  // 换搜索词时保留同一来源的列表，切换来源时直接等新列表。
  const query = useInfiniteQuery({
    ...conversationListOptions(connection, {
      search_term: searchTerm || undefined,
      archived: false,
      source,
      order: conversationListOrder,
    }),
    placeholderData: (previousData, previousQuery) => {
      const previousFilter = previousQuery?.queryKey[2]
      return previousFilter?.source === source ? previousData : undefined
    },
  })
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
  return (
    <div className="flex min-h-0 flex-1 flex-col group-data-[collapsible=icon]:hidden">
      <SidebarGroup className="shrink-0 pt-0">
        <form
          role="search"
          className="flex items-center gap-1"
          onSubmit={(event) => {
            event.preventDefault()
            setParam(
              "q",
              String(new FormData(event.currentTarget).get("keyword"))
            )
          }}
        >
          <ListSearch
            keyword={keyword}
            aria-label={t("conversationList.search")}
            placeholder={t("conversationList.search")}
            autoComplete="off"
            onKeywordChange={(value) => setParam("q", value)}
            onClear={() => setParam("q", undefined)}
          />
          {worldStatus?.enabled && (
            <DropdownMenu>
              <DropdownMenuTrigger
                render={
                  <Button
                    type="button"
                    variant="outline"
                    size="icon"
                    className={cn(
                      "relative",
                      source !== "local" && "bg-accent text-accent-foreground"
                    )}
                    aria-label={t("conversationList.sourceFilter.label")}
                    title={t("conversationList.sourceFilter.label")}
                  />
                }
              >
                <FilterIcon />
                {source !== "local" && (
                  <span
                    aria-hidden="true"
                    className="absolute top-1 right-1 size-1.5 rounded-full bg-current"
                  />
                )}
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                <DropdownMenuRadioGroup
                  value={source}
                  onValueChange={(value) =>
                    setParam("source", value === "local" ? undefined : value)
                  }
                >
                  <DropdownMenuRadioItem value="local" closeOnClick>
                    {t("conversationList.sourceFilter.local")}
                  </DropdownMenuRadioItem>
                  <DropdownMenuRadioItem value="world" closeOnClick>
                    {t("conversationList.sourceFilter.world")}
                  </DropdownMenuRadioItem>
                  <DropdownMenuRadioItem value="all" closeOnClick>
                    {t("conversationList.sourceFilter.all")}
                  </DropdownMenuRadioItem>
                </DropdownMenuRadioGroup>
              </DropdownMenuContent>
            </DropdownMenu>
          )}
        </form>
      </SidebarGroup>
      <SidebarGroup className="min-h-0 flex-1 overflow-y-auto pt-0">
        <InfiniteList
          query={query}
          shouldShowError={shouldShowLoadError}
          paused={!connected}
          direction="down"
          getItems={(page) => page.conversations}
          renderItem={(entry) => (
            <ConversationListItem
              key={entry.conversation.id}
              conversation={entry.conversation}
              threadBinding={inboundThreads?.get(entry.conversation.id)}
              localDomain={localDomain}
            />
          )}
          emptyState={
            <ListEmpty
              filtered={searchTerm !== ""}
              title={t("conversationList.empty.title")}
              noMatchTitle={t("conversationList.empty.noMatchTitle")}
              onClearFilters={() => setParam("q", undefined)}
            />
          }
        />
      </SidebarGroup>
    </div>
  )
}
