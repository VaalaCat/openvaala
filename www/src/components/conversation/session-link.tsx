import { OverflowTooltip } from "@/components/base/overflow-tooltip"
import { useStore } from "@nanostores/react"
import { useTranslation } from "react-i18next"
import { NavigationButton } from "@/components/base/navigation-button"
import { useIsSessionLinked } from "@/components/conversation/session-link-context"
import { useServerConnection } from "@/components/server-connection-provider"
import type { ConversationSync } from "@/lib/api/conversation-sync"
import type { SessionID } from "@/lib/api/protocol.gen"
import { getConversationPath, getSessionPath } from "@/lib/paths"
import { getSessionName } from "@/lib/session-tree"
import { cn } from "@/lib/utils"

// 对话里一个 Session 的链接，点击进入它的页面：子 Agent 显示任务名（没有时用 Agent 名），根 Session 叫「主 Agent」；
// 还不在 $sessions 里的 Session 显示调用方提供的名字或 ID；没有页面可去时只显示名字
export function SessionLink({
  sync,
  sessionID,
  fallbackName,
  label,
  className,
}: {
  sync: ConversationSync
  sessionID: SessionID
  fallbackName?: string
  label?: string
  className?: string
}) {
  const { t } = useTranslation()
  const connection = useServerConnection()
  const info = useStore(sync.$sessions, { keys: [sessionID] })[sessionID]
  const isLinked = useIsSessionLinked(sync)
  const serverID = connection.getServerID()
  const isRoot = !!info && !info.session.parent_session_id
  const name =
    label ??
    (info
      ? getSessionName(info, t("conversation.session.root"))
      : fallbackName || sessionID)
  const machineName =
    !label && (info ? !isRoot && !info.session.task_name : !fallbackName)
  const detached = info?.session.detached_conversation_id
  if (!isLinked && !detached)
    return (
      <OverflowTooltip
        render={
          <span
            className={cn(
              "max-w-48 min-w-0 truncate",
              machineName && "text-code",
              className
            )}
          />
        }
      >
        {name}
      </OverflowTooltip>
    )
  return (
    <OverflowTooltip
      render={
        <NavigationButton
          to={
            detached
              ? getConversationPath(serverID, detached)
              : isRoot
                ? getConversationPath(serverID, sync.conversationID)
                : getSessionPath(serverID, sync.conversationID, sessionID)
          }
          className={cn(
            "max-w-48 min-w-0 text-link truncate",
            machineName && "text-code",
            className
          )}
        />
      }
    >
      {name}
    </OverflowTooltip>
  )
}
