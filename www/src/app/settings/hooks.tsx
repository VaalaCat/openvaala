import { useQuery } from "@tanstack/react-query"
import { useTranslation } from "react-i18next"
import { useSearchParams } from "react-router"
import { ListEmpty } from "@/components/base/list-empty"
import { PageLayout } from "@/components/base/page-layout"
import { QueryState } from "@/components/base/query-state"
import { SettingsLayout } from "@/components/settings/settings-layout"
import { SettingsRow } from "@/components/settings/settings-row"
import { SettingsSection } from "@/components/settings/settings-section"
import { useServerConnection } from "@/components/server-connection-provider"
import { getSettingsPath } from "@/lib/paths"
import { hookListOptions } from "@/lib/query/hook"
import { shouldShowLoadError } from "@/lib/rpc-error"

// Hook 配置只读；列表显示事件和命令，详情显示完整配置。
export function HookSettingsPage() {
  const { t } = useTranslation()
  const [params] = useSearchParams()
  const key = params.get("key")
  const connection = useServerConnection()
  const hooks = useQuery(hookListOptions(connection))
  const path = getSettingsPath(connection.getServerID(), "hooks")
  if (key !== null)
    return (
      <QueryState query={hooks} shouldShowError={shouldShowLoadError}>
        {(data) => {
          const hook = data.hooks?.find((item) => item?.key === key)
          return (
            <PageLayout
              compactTopBar
              title={hook?.event ?? t("settings.sections.hooks")}
              parents={[
                { label: t("settings.title") },
                { label: t("settings.sections.hooks"), to: path },
              ]}
            >
              {hook ? (
                <div className="settings-groups">
                  <SettingsSection>
                    <SettingsRow
                      title={t("settings.hooks.event")}
                      trailing={hook.event}
                    />
                    <SettingsRow
                      title={t("settings.hooks.matcher")}
                      body={
                        <p className="wrap-anywhere">
                          {hook.matcher || t("settings.hooks.matchAll")}
                        </p>
                      }
                    />
                    <SettingsRow
                      title={t("settings.hooks.command")}
                      body={
                        <pre className="text-code-reading wrap-anywhere whitespace-pre-wrap">
                          {hook.handler}
                        </pre>
                      }
                    />
                    <SettingsRow
                      title={t("settings.hooks.timeoutLabel")}
                      trailing={t("settings.hooks.timeout", {
                        timeout: hook.timeout_seconds,
                      })}
                    />
                    <SettingsRow
                      title={t("settings.hooks.source")}
                      body={<p className="wrap-anywhere">{hook.source_path}</p>}
                      trailing={
                        hook.plugin_name
                          ? t("settings.hooks.plugin", {
                              name: hook.plugin_name,
                            })
                          : undefined
                      }
                    />
                  </SettingsSection>
                </div>
              ) : (
                <ListEmpty title={t("settings.hooks.empty")} />
              )}
            </PageLayout>
          )
        }}
      </QueryState>
    )
  return (
    <SettingsLayout section="hooks">
      <div className="settings-groups">
        <QueryState query={hooks} shouldShowError={shouldShowLoadError}>
          {(data) =>
            data.hooks?.length ? (
              <SettingsSection footer={t("settings.hooks.configSource")}>
                {data.hooks.flatMap((hook) =>
                  hook ? (
                    <SettingsRow
                      key={hook.key}
                      title={hook.event}
                      description={hook.handler}
                      open={{
                        to:
                          path +
                          "/detail?" +
                          new URLSearchParams({ key: hook.key }),
                      }}
                    />
                  ) : (
                    []
                  )
                )}
              </SettingsSection>
            ) : (
              <ListEmpty
                title={t("settings.hooks.empty")}
                description={t("settings.hooks.emptyDescription")}
              />
            )
          }
        </QueryState>
      </div>
    </SettingsLayout>
  )
}
