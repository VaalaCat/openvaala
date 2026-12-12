import { useMutation } from "@tanstack/react-query"
import { useTranslation } from "react-i18next"
import { OverflowTooltip } from "@/components/base/overflow-tooltip"
import { ListEmpty } from "@/components/base/list-empty"
import { RequestError } from "@/components/base/request-error"
import { RowList, RowListItem } from "@/components/base/row-list"
import { useServerConnection } from "@/components/server-connection-provider"
import { Switch } from "@/components/ui/switch"
import type { ConversationID, SkillInfo } from "@/lib/api/protocol.gen"
import { notifyInfo, useNotifyIfUnmounted } from "@/lib/notify"
import { setSkillDisabledOptions } from "@/lib/query/skill"
import { cn } from "@/lib/utils"

// 按服务端顺序显示 Skill 及其全局开关，没有 Skill 时显示空状态。
export function SkillList({
  skills,
  conversationID,
  emptyTitle,
  emptyDescription,
}: {
  skills: SkillInfo[]
  conversationID?: ConversationID
  emptyTitle: string
  emptyDescription: string
}) {
  // 1. 显示空状态或共用的 Skill 设置行。
  if (skills.length === 0)
    return <ListEmpty title={emptyTitle} description={emptyDescription} />
  return (
    <RowList>
      {skills.map((skill) => (
        <SkillRow
          key={skill.name}
          skill={skill}
          conversationID={conversationID}
        />
      ))}
    </RowList>
  )
}

// 显示一项 Skill 的来源、开关及写入反馈。
function SkillRow({
  skill,
  conversationID,
}: {
  skill: SkillInfo
  conversationID?: ConversationID
}) {
  const { t } = useTranslation()
  const connection = useServerConnection()
  const notifyIfUnmounted = useNotifyIfUnmounted(t)
  const save = useMutation({
    ...setSkillDisabledOptions(connection),
    onError: notifyIfUnmounted,
  })

  // 1. 保存开关，提示该对话还在等待应用已保存的配置。
  function handleCheckedChange(checked: boolean) {
    save.mutate(
      { name: skill.name, disabled: !checked },
      {
        onSuccess: ({ pending_conversation_ids }) => {
          if (
            conversationID &&
            pending_conversation_ids.includes(conversationID)
          )
            notifyInfo(t("conversationSettings.skills.pending"))
        },
      }
    )
  }

  // 2. 用服务端目录里的状态显示开关；写入失败时在行内提示。
  return (
    <RowListItem>
      <div className="flex min-w-0 items-start gap-2">
        <div className="flex min-w-0 flex-1 flex-col gap-1">
          <div className="flex min-w-0 items-center gap-2">
            <OverflowTooltip
              render={
                <span
                  className={cn(
                    "min-w-0 truncate",
                    skill.disabled && "color-subtle"
                  )}
                />
              }
            >
              {skill.name}
            </OverflowTooltip>
            <OverflowTooltip
              render={
                <span className="ml-auto max-w-1/2 shrink-0 truncate color-muted" />
              }
            >
              @{skill.executor}
            </OverflowTooltip>
          </div>
          {skill.description && (
            <p
              className={cn(
                "text-caption wrap-anywhere",
                skill.disabled ? "color-muted" : "color-subtle"
              )}
            >
              {skill.description}
            </p>
          )}
          <OverflowTooltip
            render={<p className="truncate text-table color-muted" />}
          >
            {skill.path}
          </OverflowTooltip>
        </div>
        <Switch
          aria-label={skill.name}
          checked={!skill.disabled}
          disabled={save.isPending}
          onCheckedChange={handleCheckedChange}
        />
      </div>
      {save.isError && (
        <RequestError
          title={t("settings.skills.saveFailed")}
          error={save.error}
        />
      )}
    </RowListItem>
  )
}
