import {
  Tooltip,
  TooltipTrigger,
  TooltipContent,
} from "@/components/ui/tooltip"
import { useMemo } from "react"
import { MailIcon } from "lucide-react"
import { computed } from "nanostores"
import { useStore } from "@nanostores/react"
import { StatusDot } from "@/components/base/status-dot"
import { OverflowTooltip } from "@/components/base/overflow-tooltip"
import { useTranslation } from "react-i18next"
import { useLocation, useMatch } from "react-router"
import { NavigationButton } from "@/components/base/navigation-button"
import { ConversationActions } from "@/components/conversation-list/conversation-actions"
import {
  useRunningConversationsSync,
  useServerConnection,
} from "@/components/server-connection-provider"
import {
  SidebarMenuButton,
  SidebarMenuAction,
  SidebarMenuItem,
  useSidebar,
} from "@/components/ui/sidebar"
import type { Conversation } from "@/lib/api/protocol.gen"
import type { WorldThreadBinding } from "@/lib/api/world"
import { getConversationListSearch, getConversationPath } from "@/lib/paths"
import { formatRelativeTime } from "@/lib/relative-time"
import { cn } from "@/lib/utils"
import {
  $conversationResults,
  getConversationResultKey,
  getConversationStatus,
} from "@/lib/conversation-results"
import {
  formatConversationWorkLocationLabel,
  getConversationWorkLocation,
} from "@/lib/work-location"

const conversationStatuses = {
  unknown: { tone: "neutral", labelKey: "conversationList.status.unknown" },
  running: { tone: "info", labelKey: "conversationList.status.running" },
  completed: { tone: "success", labelKey: "conversationList.status.completed" },
  failed: { tone: "destructive", labelKey: "conversationList.status.failed" },
  interrupted: {
    tone: "warning",
    labelKey: "conversationList.status.interrupted",
  },
  idle: { tone: "neutral", labelKey: "conversationList.status.idle" },
} as const

// 对话列表的一行显示标题、工作目录和更新时间，点击打开对话。
export function ConversationListItem({
  conversation,
  threadBinding,
}: {
  conversation: Conversation
  threadBinding?: WorldThreadBinding
}) {
  const { t, i18n } = useTranslation()
  const connection = useServerConnection()
  const running = useRunningConversationsSync()
  const resultKey = getConversationResultKey(
    connection.getServerID(),
    conversation.id
  )
  const $status = useMemo(
    () =>
      computed(
        [running.$conversationIDs, $conversationResults],
        (ids, results) =>
          getConversationStatus(ids?.has(conversation.id), results[resultKey])
      ),
    [running, conversation.id, resultKey]
  )
  const status = useStore($status)
  const { tone, labelKey } = conversationStatuses[status]
  const statusLabel = t(labelKey)
  const { search } = useLocation()
  const { setOpenMobile } = useSidebar()
  const isOpened =
    useMatch("/s/:serverID/c/:conversationID/*")?.params.conversationID ===
    conversation.id
  const name = conversation.title || t("conversationList.untitled")
  const workLocation = formatConversationWorkLocationLabel(
    getConversationWorkLocation(conversation)
  )
  return (
    <SidebarMenuItem data-conversation-id={conversation.id}>
      <SidebarMenuButton
        isActive={isOpened}
        className="conversation-list-button h-auto py-1 text-ui group-has-data-[sidebar=menu-action]/menu-item:pr-10 [&>span:last-child]:overflow-visible"
        render={
          <NavigationButton
            to={{
              pathname: getConversationPath(
                connection.getServerID(),
                conversation.id
              ),
              search: getConversationListSearch(search),
            }}
            aria-current={isOpened ? "page" : undefined}
            aria-label={name}
            aria-description={statusLabel}
          />
        }
        onClick={() => setOpenMobile(false)}
      >
        <span className="flex min-w-0 flex-1 flex-col">
          <span className="flex min-w-0 items-center gap-1">
            {threadBinding && (
              <Tooltip>
                <TooltipTrigger
                  delay={600}
                  closeOnClick
                  render={
                    <span
                      className="inline-flex shrink-0 color-subtle"
                      role="img"
                      tabIndex={0}
                      aria-label={t("conversationList.worldSource", {
                        address: threadBinding.peer_addr,
                      })}
                    />
                  }
                >
                  <MailIcon className="size-3.5 shrink-0" aria-hidden />
                </TooltipTrigger>
                <TooltipContent className="text-caption wrap-anywhere">
                  {threadBinding.peer_addr}
                </TooltipContent>
              </Tooltip>
            )}
            <OverflowTooltip
              render={
                <span className="conversation-list-title min-w-0 flex-1 truncate text-table color-subtle" />
              }
            >
              {name}
            </OverflowTooltip>
          </span>
          <span className="flex min-h-4 min-w-0 items-center gap-1">
            <Tooltip>
              <TooltipTrigger
                delay={600}
                closeOnClick
                render={<span className="inline-flex shrink-0" />}
              >
                <StatusDot
                  tone={tone}
                  ripple={status === "running"}
                  label={statusLabel}
                />
              </TooltipTrigger>
              <TooltipContent className="text-caption">
                {statusLabel}
              </TooltipContent>
            </Tooltip>
            {workLocation && (
              <ConversationMetadataLabel
                className="flex-1 color-muted"
                label={workLocation.label}
                fullText={workLocation.fullPath}
              />
            )}
            {conversation.updated_at !== undefined && (
              <Tooltip>
                <TooltipTrigger
                  delay={600}
                  closeOnClick
                  render={
                    <span className="ml-auto max-w-[40%] min-w-0 shrink-0 truncate text-caption color-muted" />
                  }
                >
                  {formatRelativeTime(conversation.updated_at, i18n.language)}
                </TooltipTrigger>
                <TooltipContent className="text-caption">
                  {new Date(conversation.updated_at).toLocaleString(
                    i18n.language
                  )}
                </TooltipContent>
              </Tooltip>
            )}
          </span>
        </span>
      </SidebarMenuButton>
      <ConversationActions
        conversation={conversation}
        name={name}
        trigger={
          <SidebarMenuAction
            showOnHover
            className="size-8 -translate-y-1/2 peer-data-[size=default]/menu-button:top-1/2 aria-expanded:bg-sidebar-accent md:pointer-coarse:opacity-100"
          />
        }
      />
    </SidebarMenuItem>
  )
}

// 对话列表的路径单行显示，缩写或截断时显示完整文本。
function ConversationMetadataLabel({
  label,
  fullText,
  className,
}: {
  label: string
  fullText: string
  className?: string
}) {
  // 1. 缩写直接提示完整文本；没有缩写时只在实际截断时提示。
  const labelClassName = cn("min-w-0 truncate text-caption", className)
  if (label === fullText)
    return (
      <OverflowTooltip
        delay={600}
        closeOnClick
        render={<span className={labelClassName} />}
      >
        {label}
      </OverflowTooltip>
    )

  return (
    <Tooltip>
      <TooltipTrigger
        delay={600}
        closeOnClick
        render={<span className={labelClassName} tabIndex={0} />}
      >
        {label}
      </TooltipTrigger>
      <TooltipContent className="text-caption wrap-anywhere">
        {fullText}
      </TooltipContent>
    </Tooltip>
  )
}
