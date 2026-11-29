import {
  Tooltip,
  TooltipTrigger,
  TooltipContent,
} from "@/components/ui/tooltip"
import { createElement, memo } from "react"
import { RotateCcwIcon } from "lucide-react"
import { useTranslation } from "react-i18next"
import { useNavigate } from "react-router"
import { CopyButton } from "@/components/base/copy-button"
import { Button } from "@/components/ui/button"
import { getContentText } from "@/lib/api/conversation-items"
import { cn } from "@/lib/utils"
import {
  $drafts,
  getDraftKey,
  getNewConversationDraftID,
  setDraft,
} from "@/lib/drafts"
import {
  getItemRenderer,
  getMessageSource,
  type ItemRendererProps,
} from "@/lib/item-renderers"
import { getServerPath } from "@/lib/paths"
import { getForkSourceModel } from "@/lib/query/conversation"

// 一条 Item 按 kind 显示；用户正文和各轮最后有文字的已保存模型回复可复制，主 Session 用户消息可重来。
export const ItemView = memo(function ItemView({
  view,
  toolResult,
  sync,
  isSubSession,
  copyReply = false,
}: ItemRendererProps & { isSubSession: boolean; copyReply?: boolean }) {
  const { t } = useTranslation()
  // 1. 复制用户自己输入的正文；只有主 Session 已保存的用户消息可重来。
  const isUserMessage =
    view.item.kind === "message" && getMessageSource(view.item) === "user"
  const copyValue =
    isUserMessage || copyReply
      ? getContentText(
          (view.item.message?.content ?? []).flatMap((each) =>
            each && (!isUserMessage || !each.text?.is_context) ? [each] : []
          )
        )
      : ""
  const canRewind = isUserMessage && !isSubSession && view.ordinal !== undefined
  return (
    <div className="flex min-w-0 flex-col gap-2">
      {createElement(getItemRenderer(view.item.kind), {
        view,
        toolResult,
        sync,
      })}
      {(copyValue || canRewind) && (
        <div className={cn("flex gap-2", isUserMessage && "justify-end")}>
          {copyValue && (
            <CopyButton
              value={copyValue}
              label={t(
                isUserMessage
                  ? "conversation.message.copy"
                  : "conversation.turn.copyResult"
              )}
              size="icon"
              className="color-muted"
            />
          )}
          {canRewind && <RewindButton view={view} sync={sync} />}
        </div>
      )}
    </div>
  )
})

// 「从这里重来」：在新对话草稿里预填原输入，把截取位置记在地址里。
function RewindButton({
  view,
  sync,
}: Pick<ItemRendererProps, "view" | "sync">) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  function handleRewind() {
    const draftID = getNewConversationDraftID(sync.conversationID, view.turnID)
    if (!$drafts.get()[getDraftKey(sync.serverID, draftID)]) {
      const content = (view.item.message?.content ?? []).flatMap((each) =>
        each ? [each] : []
      )
      setDraft(sync.serverID, draftID, { content })
    }
    void navigate(
      {
        pathname: getServerPath(sync.serverID),
        search: new URLSearchParams({
          fork_from: sync.conversationID,
          fork_before: view.turnID,
        }).toString(),
      },
      {
        state: {
          forkModel: getForkSourceModel(
            sync.$sessions.get()[sync.getFollowedSessionID()]?.session,
            sync.$externalState.get().options?.model?.current_value
          ),
        },
      }
    )
  }
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <Button
            variant="ghost"
            size="icon"
            className="color-muted"
            aria-label={t("conversation.rewind.action")}
            onClick={handleRewind}
          />
        }
      >
        <RotateCcwIcon />
      </TooltipTrigger>
      <TooltipContent className="text-caption">
        {t("conversation.rewind.action")}
      </TooltipContent>
    </Tooltip>
  )
}
