import { Replace } from "lucide"
import { useTranslation } from "react-i18next"
import { ItemNotice } from "@/components/conversation/item-notice"
import type { ItemRendererProps } from "@/lib/item-renderers"

// 展示本轮接管会话的 Agent 和前任名称。
export function AgentChangeItem({ view }: ItemRendererProps) {
  // 1. 交接正文只供模型使用。
  const { t } = useTranslation()
  const change = view.item.agent_change
  if (!change) return null
  return (
    <ItemNotice icon={Replace}>
      {t("conversation.notice.agentChange", {
        previous: change.previous_agent,
        agent: change.agent,
      })}
    </ItemNotice>
  )
}
