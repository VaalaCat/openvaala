import { useMutation } from "@tanstack/react-query"
import { useTranslation } from "react-i18next"
import { ListEmpty } from "@/components/base/list-empty"
import { SettingsRow } from "@/components/settings/settings-row"
import { SettingsSection } from "@/components/settings/settings-section"
import { useServerConnection } from "@/components/server-connection-provider"
import type { ConversationID, SkillInfo } from "@/lib/api/protocol.gen"
import { notifyFailure, notifyInfo } from "@/lib/notify"
import { setSkillDisabledOptions } from "@/lib/query/skill"

// 显示 Skill 目录；全局设置提供详情入口，对话设置仍只切换状态。
export function SkillList({
  skills,
  conversationID,
  emptyTitle,
  emptyDescription,
  detailPath,
  footer,
}: {
  skills: SkillInfo[]
  conversationID?: ConversationID
  emptyTitle: string
  emptyDescription: string
  detailPath?: (name: string) => string
  footer?: string
}) {
  if (!skills.length)
    return <ListEmpty title={emptyTitle} description={emptyDescription} />
  return (
    <SettingsSection footer={footer}>
      {skills.map((skill) => (
        <SkillRow
          key={skill.name}
          skill={skill}
          conversationID={conversationID}
          to={detailPath?.(skill.name)}
        />
      ))}
    </SettingsSection>
  )
}

// 开关使用服务端返回的状态，写入失败时保留原值。
function SkillRow({
  skill,
  conversationID,
  to,
}: {
  skill: SkillInfo
  conversationID?: ConversationID
  to?: string
}) {
  const { t } = useTranslation()
  const connection = useServerConnection()
  const save = useMutation({
    ...setSkillDisabledOptions(connection),
    onError: (error) => notifyFailure(error, t),
  })
  const toggle = {
    checked: !skill.disabled,
    onCheckedChange: (checked: boolean) =>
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
      ),
  }
  const props = {
    title: skill.name,
    compactDescription: !!conversationID,
    description: skill.description || (!to ? skill.path : undefined),
    trailing: skill.executor,
    disabled: save.isPending,
    switch: toggle,
  }
  return to ? (
    <SettingsRow {...props} open={{ to }} />
  ) : (
    <SettingsRow {...props} />
  )
}
