import { RefreshCw } from "lucide"
import { useTranslation } from "react-i18next"
import { ItemNotice } from "@/components/conversation/item-notice"

// 显示上游拒收后的思考清理提示。
export function EncryptedReasoningRejectedItem() {
  // 1. 使用过程条目的统一样式显示重试提示。
  const { t } = useTranslation()
  return (
    <ItemNotice icon={RefreshCw}>
      {t("conversation.notice.encryptedReasoningRejected")}
    </ItemNotice>
  )
}
