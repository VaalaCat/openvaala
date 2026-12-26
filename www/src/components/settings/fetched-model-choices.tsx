import { useMemo, useState } from "react"
import { useTranslation } from "react-i18next"
import { SettingsRow } from "@/components/settings/settings-row"
import { TokenNumberValue } from "@/components/base/token-number-value"
import type { ProviderModelConfig } from "@/lib/api/protocol.gen"
import { groupProviderModels } from "@/lib/provider-form"

// 从上游或目录的模型里筛选模型并直接切换草稿中的勾选状态。
export function FetchedModelChoices({
  models,
  configuredModelIDs,
  onToggle,
}: {
  models: Record<string, ProviderModelConfig | null>
  configuredModelIDs: string[]
  onToggle(ids: string[], checked: boolean): void
}) {
  const { t } = useTranslation()
  const selected = new Set(configuredModelIDs)
  const [keyword, setKeyword] = useState("")
  const groups = useMemo(() => groupProviderModels(models), [models])
  const match = keyword.trim().toLowerCase()
  const visible = groups
    .map(({ name, modelIDs }) => ({
      name,
      modelIDs: modelIDs.filter((id) =>
        [id, models[id]?.upstream_model, models[id]?.display_name]
          .join(" ")
          .toLowerCase()
          .includes(match)
      ),
    }))
    .filter(({ modelIDs }) => modelIDs.length)
  if (!groups.length)
    return <SettingsRow title={t("settings.fetchModels.empty")} />
  return (
    <>
      <SettingsRow
        title={t("settings.fetchModels.search")}
        input={{
          type: "search",
          value: keyword,
          onChange: (e) => setKeyword(e.target.value),
          onKeyDown: (e) => {
            if (e.key === "Enter" && !e.nativeEvent.isComposing)
              e.preventDefault()
          },
        }}
      />
      {!visible.length && (
        <SettingsRow title={t("settings.fetchModels.noMatch")} />
      )}
      {visible.flatMap(({ name, modelIDs }) => {
        const count = modelIDs.filter((id) => selected.has(id)).length
        return [
          ...(visible.length > 1 || modelIDs.length > 1
            ? [
                <SettingsRow
                  key={`group:${name}`}
                  title={
                    name
                      ? t("settings.fetchModels.selectGroup", { name })
                      : t("settings.fetchModels.selectOther")
                  }
                  trailing={`${count}/${modelIDs.length}`}
                  check={{
                    checked: count === modelIDs.length,
                    indeterminate: count > 0 && count < modelIDs.length,
                    onCheckedChange: (checked) => onToggle(modelIDs, checked),
                  }}
                />,
              ]
            : []),
          ...modelIDs.map((id) => (
            <SettingsRow
              key={`model:${id}`}
              title={id}
              description={
                models[id]?.display_name !== id
                  ? models[id]?.display_name
                  : undefined
              }
              trailing={
                models[id]?.context_window ? (
                  <TokenNumberValue
                    className="text-ui"
                    value={models[id].context_window}
                  />
                ) : undefined
              }
              check={{
                checked: selected.has(id),
                onCheckedChange: (checked) => onToggle([id], checked),
              }}
            />
          )),
        ]
      })}
    </>
  )
}
