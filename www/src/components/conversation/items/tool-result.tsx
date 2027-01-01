import { Wrench } from "lucide"
import { useTranslation } from "react-i18next"
import { JsonView } from "@/components/base/json-view"
import { ImagePreviewStrip } from "@/components/base/image-preview"
import { ItemNotice, ItemStatus } from "@/components/conversation/item-notice"
import { getToolCallState, type ItemRendererProps } from "@/lib/item-renderers"
import { getToolResultImages } from "@/lib/conversation-images"

// 调用还没加载的 tool_result（按页加载时调用落在更早的一页）：写一句说明，点开看整条结果；加载到调用后并进工具卡
export function ToolResultItem({ view }: ItemRendererProps) {
  const { t } = useTranslation()
  const result = view.item.tool_result
  const state = result && getToolCallState(undefined, result, false, false)
  return (
    <ItemNotice
      icon={Wrench}
      tone={
        state === "failed"
          ? "destructive"
          : state === "interrupted"
            ? "warning"
            : undefined
      }
      status={
        state === "failed" || state === "interrupted" ? (
          <ItemStatus
            state={state}
            label={
              state === "failed"
                ? t("conversation.tool.state.failed")
                : t("conversation.tool.state.interrupted")
            }
          />
        ) : undefined
      }
      details={
        <div className="flex flex-col gap-2">
          <JsonView
            value={view.item}
            maxHeight="24rem"
            viewStateKey={view.key + ":item"}
          />
          <ImagePreviewStrip
            images={getToolResultImages(
              view.key,
              view.item.tool_result?.images
            )}
          />
        </div>
      }
    >
      {t("conversation.notice.toolResult")}
    </ItemNotice>
  )
}
