import { memo, useMemo } from "react"
import { MailIcon } from "lucide-react"
import { computed } from "nanostores"
import { useStore } from "@nanostores/react"
import { useQuery } from "@tanstack/react-query"
import { useTranslation } from "react-i18next"
import { useLocation } from "react-router"
import { sidebarIconButtonProps } from "@/components/base/sidebar-icon-button"
import { NavigationButton } from "@/components/base/navigation-button"
import { BrandIcon } from "@/components/base/brand-icon"
import { StatusDot } from "@/components/base/status-dot"
import { ConversationActions } from "@/components/conversation-list/conversation-actions"
import { SidebarWorkPath } from "@/components/conversation-list/sidebar-work-path"
import type { ServerConnection } from "@/lib/api/server-connection"
import type { RunningConversationsSync } from "@/lib/api/running-conversations-sync"
import { cn } from "@/lib/utils"
import { Button } from "@/components/ui/button"
import {
  SidebarMenuButton,
  SidebarMenuItem,
  useSidebar,
} from "@/components/ui/sidebar"
import {
  Tooltip,
  TooltipTrigger,
  TooltipContent,
} from "@/components/ui/tooltip"
import type { Conversation, Session } from "@/lib/api/protocol.gen"
import type { WorldThreadBinding } from "@/lib/api/world"
import {
  $conversationResults,
  getConversationResultKey,
  getConversationStatus,
} from "@/lib/conversation-results"
import { getConversationListSearch, getConversationPath } from "@/lib/paths"
import { agentCatalogOptions } from "@/lib/query/agent-settings"
import { formatRelativeTime, formatShortDateTime } from "@/lib/relative-time"
import { getConversationWorkLocation } from "@/lib/work-location"

const conversationStatusLabels = {
  unknown: "conversationList.status.unknown",
  running: "conversationList.status.running",
  completed: "conversationList.status.completed",
  failed: "conversationList.status.failed",
  interrupted: "conversationList.status.interrupted",
  idle: "conversationList.status.idle",
} as const

// 对话一行显示状态、标题和时间；交互时在时间的位置显示操作按钮。
export const ConversationListItem = memo(function ConversationListItem({
  conversation,
  rootSession,
  connection,
  running,
  serverName,
  isOpened,
  threadBinding,
}: {
  conversation: Conversation
  rootSession?: Session
  connection: ServerConnection
  running: RunningConversationsSync
  serverName?: string
  isOpened: boolean
  threadBinding?: WorldThreadBinding
}) {
  // 1. 订阅本条对话的运行状态与最近结果。
  const { t, i18n } = useTranslation()
  const serverID = connection.getServerID()
  const { id: conversationID } = conversation
  const $status = useMemo(() => {
    const resultKey = getConversationResultKey(serverID, conversationID)
    return computed(
      [running.$conversationIDs, $conversationResults],
      (ids, results) =>
        getConversationStatus(ids?.has(conversationID), results[resultKey])
    )
  }, [running, conversationID, serverID])
  const status = useStore($status)
  const statusLabel = t(conversationStatusLabels[status])
  const { search } = useLocation()
  const { isMobile, setOpenMobile } = useSidebar()
  const name = conversation.title || t("conversationList.untitled")
  const { directory } = getConversationWorkLocation(conversation)
  const updatedAt = conversation.updated_at
  const worldSource =
    threadBinding &&
    t("conversationList.worldSource", { address: threadBinding.peer_addr })

  // 2. 渲染链接、详情提示和行尾操作。
  return (
    <SidebarMenuItem
      className={cn(
        "conversation-list-row grid grid-cols-[minmax(0,1fr)_auto] items-center",
        serverName ? "h-10" : "conversation-list-row-compact h-8"
      )}
      data-conversation-id={conversation.id}
    >
      <Tooltip disableHoverablePopup>
        <TooltipTrigger
          delay={600}
          closeOnClick
          render={
            <SidebarMenuButton
              isActive={isOpened}
              className={cn(
                "conversation-list-button py-0 text-ui data-active:font-normal",
                serverName ? "h-10" : "h-8"
              )}
              render={
                <NavigationButton
                  to={{
                    pathname: getConversationPath(serverID, conversation.id),
                    search: getConversationListSearch(search),
                  }}
                  aria-current={isOpened ? "page" : undefined}
                  aria-label={name}
                  aria-description={statusLabel}
                  onClick={() => setOpenMobile(false)}
                />
              }
            />
          }
        >
          <ConversationListStatus
            conversation={conversation}
            rootSession={rootSession}
            connection={connection}
            running={running}
          />
          <span className="flex min-w-0 flex-1 flex-col">
            <span className="conversation-list-title truncate text-table color-supporting">
              {name}
            </span>
            {serverName && (
              <span className="truncate text-caption color-muted">
                {serverName}
              </span>
            )}
          </span>
        </TooltipTrigger>
        <TooltipContent
          side={isMobile ? "bottom" : "right"}
          sideOffset={isMobile ? 4 : 44}
          align="start"
          className="sidebar-tooltip text-caption"
        >
          <div className="text-ui wrap-anywhere">{name}</div>
          {(directory || updatedAt !== undefined) && (
            <div className="flex gap-2 whitespace-nowrap color-muted">
              {updatedAt !== undefined && (
                <time
                  className="shrink-0"
                  dateTime={new Date(updatedAt).toISOString()}
                >
                  {formatShortDateTime(updatedAt, i18n.language)}
                </time>
              )}
              {directory && <SidebarWorkPath path={directory} />}
            </div>
          )}
          {worldSource && (
            <div className="truncate color-muted">{worldSource}</div>
          )}
        </TooltipContent>
      </Tooltip>
      {updatedAt !== undefined && (
        <time
          className="conversation-list-time text-caption color-muted"
          dateTime={new Date(updatedAt).toISOString()}
        >
          {formatRelativeTime(updatedAt, i18n.language)}
        </time>
      )}
      <ConversationActions
        connection={connection}
        conversation={conversation}
        name={name}
        trigger={
          <Button
            variant="ghost"
            size="icon"
            {...sidebarIconButtonProps}
            className={`${sidebarIconButtonProps.className} conversation-list-action color-subtle`}
          />
        }
      />
    </SidebarMenuItem>
  )
})

// 按运行状态、World 来源、外部 Agent 的顺序填充对话行的状态位。
export function ConversationListStatus({
  conversation,
  rootSession,
  connection,
  running,
}: {
  conversation: Conversation
  rootSession?: Session
  connection: ServerConnection
  running: RunningConversationsSync
}) {
  // 1. 读取本条对话的运行状态，从所属服务器的 Agent 目录取品牌图标。
  const { t } = useTranslation()
  const $isRunning = useMemo(
    () =>
      computed(running.$conversationIDs, (ids) => ids?.has(conversation.id)),
    [running, conversation.id]
  )
  const isRunning = useStore($isRunning)
  const isWorld = conversation.source === "world"
  const agentType = rootSession?.external?.agent_type
  const isExternal = !!agentType && agentType !== "native"
  const { data } = useQuery({
    ...agentCatalogOptions(connection),
    enabled: () =>
      isExternal && !isWorld && connection.$state.get() === "connected",
    staleTime: 30_000,
  })
  const agent = isExternal
    ? data?.agents.find(({ name }) => name === rootSession?.agent_name)
    : undefined

  // 2. 只显示优先级最高的状态，空位仍保留原来的宽度。
  return (
    <span className="flex size-4 shrink-0 items-center justify-center color-subtle">
      {isRunning ? (
        <StatusDot
          tone="info"
          ripple
          label={t(conversationStatusLabels.running)}
        />
      ) : isWorld ? (
        <MailIcon
          role="img"
          aria-label={t("conversationList.sourceFilter.world")}
        />
      ) : agent?.icon ? (
        <span role="img" aria-label={agent.name}>
          <BrandIcon icon={agent.icon} className="block" />
        </span>
      ) : null}
    </span>
  )
}
