import { $appState, setAppPreference } from "@/lib/api/app-bridge"
import { notifyFailure } from "@/lib/notify"
import { useStore } from "@nanostores/react"
import { useTranslation } from "react-i18next"
import { LanguageSwitcher } from "@/components/base/language-switcher"
import { SettingsLayout } from "@/components/settings/settings-layout"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import {
  Field,
  FieldDescription,
  FieldGroup,
  FieldLabel,
  FieldLegend,
  FieldSet,
} from "@/components/ui/field"
import {
  DropdownMenu,
  DropdownMenuTrigger,
  DropdownMenuContent,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
} from "@/components/ui/dropdown-menu"
import { ChevronDownIcon } from "lucide-react"
import {
  $linkOpenBehavior,
  $processAggregation,
} from "@/lib/conversation-display"

// 通用设置即时应用本机语言、链接打开方式和过程聚合选项。
export function GeneralSettingsPage() {
  // 1. 读取界面语言和已有的过程聚合选项。
  const { t } = useTranslation()
  const app = useStore($appState)
  const behavior = useStore($linkOpenBehavior)
  const behaviors = {
    ask: t("settings.links.ask"),
    system: t("settings.links.system"),
    workspace: t("settings.links.workspace"),
  }
  const aggregation = useStore($processAggregation)
  const aggregationOptions = [
    ["reasoning", "conversation.reasoning.title"],
    ["tools", "settings.processAggregation.tools"],
    ["progressReplies", "settings.processAggregation.progressReplies"],
    ["subagentMessages", "settings.processAggregation.subagentMessages"],
  ] as const
  // 2. 按表单顺序显示语言和过程聚合开关。
  return (
    <SettingsLayout section="general">
      <FieldGroup className="max-w-lg gap-4">
        {app && (
          <Field>
            <FieldLabel htmlFor="app-ui-mode" className="text-ui">
              {t("settings.uiMode.title")}
            </FieldLabel>
            <DropdownMenu>
              <DropdownMenuTrigger
                render={
                  <Button
                    id="app-ui-mode"
                    variant="outline"
                    className="selection-value text-ui"
                  />
                }
              >
                {app.uiMode === "native"
                  ? t("settings.uiMode.native")
                  : t("settings.uiMode.webview")}
                <ChevronDownIcon data-icon="inline-end" />
              </DropdownMenuTrigger>
              <DropdownMenuContent align="start">
                <DropdownMenuRadioGroup
                  value={app.uiMode}
                  onValueChange={(uiMode) => {
                    if (uiMode === "native" || uiMode === "webview")
                      void setAppPreference({ uiMode }).catch((error) =>
                        notifyFailure(error, t)
                      )
                  }}
                >
                  <DropdownMenuRadioItem
                    value="native"
                    closeOnClick
                  >
                    {t("settings.uiMode.native")}
                  </DropdownMenuRadioItem>
                  <DropdownMenuRadioItem
                    value="webview"
                    closeOnClick
                  >
                    {t("settings.uiMode.webview")}
                  </DropdownMenuRadioItem>
                </DropdownMenuRadioGroup>
              </DropdownMenuContent>
            </DropdownMenu>
          </Field>
        )}
        <Field>
          <FieldLabel htmlFor="interface-language" className="text-ui">
            {t("common.language")}
          </FieldLabel>
          <LanguageSwitcher
            render={
              <Button
                id="interface-language"
                variant="outline"
                className="selection-value text-ui"
              />
            }
          />
        </Field>
        <Field>
          <FieldLabel htmlFor="link-open-behavior" className="text-ui">
            {t("settings.links.title")}
          </FieldLabel>
          <DropdownMenu>
            <DropdownMenuTrigger
              render={
                <Button
                  id="link-open-behavior"
                  className="selection-value text-ui"
                  variant="outline"
                />
              }
            >
              {behaviors[behavior]}
              <ChevronDownIcon data-icon="inline-end" />
            </DropdownMenuTrigger>
            <DropdownMenuContent align="start">
              <DropdownMenuRadioGroup
                value={behavior}
                onValueChange={(value) => {
                  if (
                    value === "ask" ||
                    value === "system" ||
                    value === "workspace"
                  )
                    $linkOpenBehavior.set(value)
                }}
              >
                {Object.entries(behaviors).map(([value, label]) => (
                  <DropdownMenuRadioItem
                    key={value}
                    value={value}
                    closeOnClick
                  >
                    {label}
                  </DropdownMenuRadioItem>
                ))}
              </DropdownMenuRadioGroup>
            </DropdownMenuContent>
          </DropdownMenu>
        </Field>
        <FieldSet
          aria-describedby="process-aggregation-description"
          className="gap-2"
        >
          <FieldLegend className="mb-0 text-section">
            {t("settings.processAggregation.title")}
          </FieldLegend>
          <FieldDescription
            id="process-aggregation-description"
            className="text-caption"
          >
            {t("settings.processAggregation.description")}
          </FieldDescription>
          <FieldGroup className="gap-2">
            {aggregationOptions.map(([option, labelKey]) => (
              <Field
                key={option}
                orientation="horizontal"
                className="min-h-8 gap-2"
              >
                <Checkbox
                  id={`process-aggregation-${option}`}
                  checked={aggregation[option]}
                  onCheckedChange={(checked) =>
                    $processAggregation.set({
                      ...$processAggregation.get(),
                      [option]: checked,
                    })
                  }
                />
                <FieldLabel
                  htmlFor={`process-aggregation-${option}`}
                  className="text-ui"
                >
                  {t(labelKey)}
                </FieldLabel>
              </Field>
            ))}
          </FieldGroup>
        </FieldSet>
      </FieldGroup>
    </SettingsLayout>
  )
}
