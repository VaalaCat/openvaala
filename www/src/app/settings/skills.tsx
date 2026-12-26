import { queryOptions, useQuery } from "@tanstack/react-query"
import { useTranslation } from "react-i18next"
import { useSearchParams } from "react-router"
import { PageLayout } from "@/components/base/page-layout"
import { QueryState } from "@/components/base/query-state"
import { SettingsLayout } from "@/components/settings/settings-layout"
import { SettingsRow } from "@/components/settings/settings-row"
import { SettingsSection } from "@/components/settings/settings-section"
import { SkillList } from "@/components/settings/skill-list"
import { useServerConnection } from "@/components/server-connection-provider"
import { getSettingsPath } from "@/lib/paths"
import { newConversationAgentName } from "@/lib/query/conversation"
import { skillListOptions } from "@/lib/query/skill"
import { shouldShowLoadError } from "@/lib/rpc-error"

const defaultAgentSkillTarget = {
  agentName: newConversationAgentName,
  executorSettings: {},
}

// 管理 default Agent 目录里的全局 Skill 开关及详情。
export function SkillSettingsPage() {
  const { t } = useTranslation()
  const [params] = useSearchParams()
  const name = params.get("name")
  const connection = useServerConnection()
  const path = getSettingsPath(connection.getServerID(), "skills")
  const skills = useQuery(
    skillListOptions(connection, defaultAgentSkillTarget, true)
  )
  const skill = skills.data?.find((skill) => skill.name === name)
  const content = useQuery(
    queryOptions({
      queryKey: [connection.getServerID(), "skillDetail", name],
      enabled: !!skill && !skill.disabled,
      queryFn: () =>
        connection.call("skill/get", {
          agent_name: defaultAgentSkillTarget.agentName,
          executor_settings: defaultAgentSkillTarget.executorSettings,
          name: name!,
        }),
    })
  )
  if (name !== null) {
    return (
      <PageLayout
        compactTopBar
        title={name}
        parents={[
          { label: t("settings.title") },
          { label: t("settings.sections.skills"), to: path },
        ]}
      >
        <div className="settings-groups">
          <QueryState query={skills} shouldShowError={shouldShowLoadError}>
            {() =>
              skill ? (
                <SettingsSection>
                  {skill.description && (
                    <SettingsRow
                      title={t("settings.agents.description")}
                      body={
                        <p className="wrap-anywhere">{skill.description}</p>
                      }
                    />
                  )}
                  <SettingsRow
                    title={t("settings.sections.executors")}
                    trailing={skill.executor}
                  />
                  <SettingsRow
                    title={t("settings.skills.path")}
                    body={
                      <code className="text-code wrap-anywhere">
                        {skill.path}
                      </code>
                    }
                  />
                </SettingsSection>
              ) : (
                <SettingsSection>
                  <SettingsRow title={t("settings.skills.notFound")} />
                </SettingsSection>
              )
            }
          </QueryState>
          {skill && !skill.disabled && (
            <QueryState query={content} shouldShowError={shouldShowLoadError}>
              {(data) => (
                <SettingsSection title="SKILL.md">
                  <SettingsRow
                    body={
                      <pre className="text-code-reading wrap-anywhere whitespace-pre-wrap">
                        {data.content}
                      </pre>
                    }
                  />
                </SettingsSection>
              )}
            </QueryState>
          )}
        </div>
      </PageLayout>
    )
  }
  return (
    <SettingsLayout section="skills">
      <div className="settings-groups">
        <QueryState shouldShowError={shouldShowLoadError} query={skills}>
          {(data) => (
            <SkillList
              skills={data}
              emptyTitle={t("settings.skills.empty")}
              emptyDescription={t("settings.skills.emptyDescription")}
              detailPath={(name) =>
                path + "/detail?" + new URLSearchParams({ name })
              }
            />
          )}
        </QueryState>
      </div>
    </SettingsLayout>
  )
}
