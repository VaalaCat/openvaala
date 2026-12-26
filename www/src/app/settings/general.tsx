import {
  $appState,
  $pendingAppPreferences,
  setAppPreference,
} from "@/lib/api/app-bridge"
import { notifyFailure } from "@/lib/notify"
import { useStore } from "@nanostores/react"
import { useTranslation } from "react-i18next"
import { SettingsLayout } from "@/components/settings/settings-layout"
import { SettingsRow } from "@/components/settings/settings-row"
import { SettingsSection } from "@/components/settings/settings-section"
import { setLanguage, supportedLanguages } from "@/i18n"
import {
  $linkOpenBehavior,
  $processAggregation,
  setLinkOpenBehavior,
} from "@/lib/conversation-display"

// 通用设置即时应用语言、链接打开方式和过程聚合选项。
export function GeneralSettingsPage() {
  const { t, i18n } = useTranslation()
  const pending = useStore($pendingAppPreferences)
  const app = useStore($appState)
  const behavior = useStore($linkOpenBehavior)
  const aggregation = useStore($processAggregation)
  const aggregationOptions = [
    ["reasoning", "conversation.reasoning.title"],
    ["tools", "settings.processAggregation.tools"],
    ["progressReplies", "settings.processAggregation.progressReplies"],
    ["subagentMessages", "settings.processAggregation.subagentMessages"],
  ] as const
  return (
    <SettingsLayout section="general">
      <div className="settings-groups">
        <SettingsSection>
          {app && (
            <SettingsRow
              title={t("settings.uiMode.title")}
              select={{
                value: app.uiMode,
                choices: [
                  { value: "native", label: t("settings.uiMode.native") },
                  { value: "webview", label: t("settings.uiMode.webview") },
                ],
                onValueChange: (uiMode) => {
                  if (uiMode === "native" || uiMode === "webview")
                    void setAppPreference({ uiMode }).catch((error) =>
                      notifyFailure(error, t)
                    )
                },
              }}
            />
          )}
          <SettingsRow
            title={t("common.language")}
            disabled={pending.has("language")}
            select={{
              value: i18n.resolvedLanguage ?? null,
              choices: [...supportedLanguages],
              onValueChange: (value) => {
                if (value)
                  void setLanguage(value).catch((error) =>
                    notifyFailure(error, t)
                  )
              },
            }}
          />
          <SettingsRow
            title={t("settings.links.title")}
            disabled={pending.has("linkOpenBehavior")}
            select={{
              value: behavior,
              choices: [
                { value: "ask", label: t("settings.links.ask") },
                { value: "system", label: t("settings.links.system") },
                { value: "workspace", label: t("settings.links.workspace") },
              ],
              onValueChange: (value) => {
                if (
                  value === "ask" ||
                  value === "system" ||
                  value === "workspace"
                )
                  void setLinkOpenBehavior(value).catch((error) =>
                    notifyFailure(error, t)
                  )
              },
            }}
          />
        </SettingsSection>
        <SettingsSection
          title={t("settings.processAggregation.title")}
          footer={t("settings.processAggregation.description")}
        >
          {aggregationOptions.map(([option, label]) => (
            <SettingsRow
              key={option}
              title={t(label)}
              switch={{
                checked: aggregation[option],
                onCheckedChange: (checked) =>
                  $processAggregation.set({
                    ...$processAggregation.get(),
                    [option]: checked,
                  }),
              }}
            />
          ))}
        </SettingsSection>
      </div>
    </SettingsLayout>
  )
}
