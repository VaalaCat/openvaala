import { shouldShowLoadError } from "@/lib/rpc-error"
import { useStore } from "@nanostores/react"
import { useMutation, useQuery } from "@tanstack/react-query"
import { useTranslation } from "react-i18next"
import { useSearchParams } from "react-router"
import { DetailPageState } from "@/components/base/detail-page-state"
import { QueryState } from "@/components/base/query-state"
import { ProviderEditor } from "@/components/settings/provider-editor"
import { SettingsLayout } from "@/components/settings/settings-layout"
import { SettingsSection } from "@/components/settings/settings-section"
import { SettingsRow } from "@/components/settings/settings-row"
import { useServerConnection } from "@/components/server-connection-provider"
import { notifyDefinitionsUpdated, notifyFailure } from "@/lib/notify"
import {
  getProviderCreatePath,
  getProviderEditPath,
  getSettingsPath,
} from "@/lib/paths"
import { newProviderConfig } from "@/lib/provider-form"
import { newConversationAgentName } from "@/lib/query/conversation"
import { modelListOptions } from "@/lib/query/model"
import {
  providerListOptions,
  setDefaultModelOptions,
} from "@/lib/query/provider"
import { formatModelRef } from "@/lib/utils"

// 列出模型服务并提供全局默认模型选择。
export function ProviderListPage() {
  const { t } = useTranslation()
  const connection = useServerConnection()
  const serverID = connection.getServerID()
  const providers = useQuery(providerListOptions(connection))
  return (
    <SettingsLayout section="providers">
      <div className="settings-groups">
        <QueryState shouldShowError={shouldShowLoadError} query={providers}>
          {({ providers, default_model }) => (
            <>
              <SettingsSection>
                {providers.map((provider) => {
                  const count = t("settings.providers.modelCount", {
                    count: Object.keys(provider.models ?? {}).length,
                  })
                  return (
                    <SettingsRow
                      key={provider.id}
                      title={provider.id}
                      description={provider.base_url}
                      open={{ to: getProviderEditPath(serverID, provider.id) }}
                      trailing={
                        default_model.split("/")[0] === provider.id ? (
                          <>
                            <span>{t("settings.providers.defaultBadge")}</span>
                            <span className="shrink-0">{count}</span>
                          </>
                        ) : (
                          count
                        )
                      }
                    />
                  )
                })}
                <SettingsRow
                  title={t("settings.add")}
                  open={{ to: getProviderCreatePath(serverID) }}
                />
              </SettingsSection>
              <DefaultModelSection defaultModel={default_model} />
            </>
          )}
        </QueryState>
      </div>
    </SettingsLayout>
  )
}

// 选中模型后立即更新全局默认值。
function DefaultModelSection({ defaultModel }: { defaultModel: string }) {
  const { t } = useTranslation()
  const connection = useServerConnection()
  const isConnected = useStore(connection.$state) === "connected"
  const setDefaultModel = useMutation(setDefaultModelOptions(connection))
  const available = useQuery(modelListOptions(connection, ""))
  const agentModels = useQuery(
    modelListOptions(connection, newConversationAgentName)
  )
  const agentModelRef = agentModels.data?.agent_default_model
  const agentModel = agentModelRef?.provider_id
    ? formatModelRef(agentModelRef)
    : ""
  return (
    <SettingsSection
      footer={
        agentModel && agentModel !== defaultModel
          ? t("settings.providers.agentModel", {
              agent: newConversationAgentName,
              model: agentModel,
            })
          : undefined
      }
    >
      <QueryState query={available} shouldShowError={shouldShowLoadError}>
        {({ models }) => (
          <SettingsRow
            title={t("settings.providers.defaultModel")}
            disabled={!isConnected || setDefaultModel.isPending}
            select={{
              value: defaultModel || null,
              placeholder: t("settings.providerEditor.noDefault"),
              choices: models.flatMap((model) =>
                model
                  ? [
                      {
                        value: formatModelRef(model.ref),
                        label: formatModelRef(model.ref),
                      },
                    ]
                  : []
              ),
              onValueChange: (model) => {
                if (!model || model === defaultModel || !isConnected) return
                setDefaultModel.mutate(model, {
                  onSuccess: (result) =>
                    notifyDefinitionsUpdated(
                      t("settings.providers.defaultModelChanged", { model }),
                      result,
                      t
                    ),
                  onError: (error) => notifyFailure(error, t),
                })
              },
            }}
          />
        )}
      </QueryState>
    </SettingsSection>
  )
}

// 新增和编辑页的面包屑：设置 › 模型服务
function useProviderListNavigation() {
  const { t } = useTranslation()
  const connection = useServerConnection()
  const listPath = getSettingsPath(connection.getServerID(), "providers")
  const parents = [
    { label: t("settings.title") },
    { label: t("settings.sections.providers"), to: listPath },
  ]
  return { listPath, parents }
}

// 新增模型服务；读模型服务列表是为了查重名和显示现在的默认模型，列表后台刷新失败时在表单上方显示原因，填了一半的表单不丢
export function ProviderCreatePage() {
  const connection = useServerConnection()
  const providers = useQuery(providerListOptions(connection))
  const { listPath } = useProviderListNavigation()
  return (
    <QueryState shouldShowError={shouldShowLoadError} query={providers}>
      {(data) => (
        <ProviderEditor
          mode="create"
          saved={newProviderConfig}
          defaultModel={data.default_model}
          defaults={data.defaults}
          existingProviderIDs={data.providers.map((each) => each.id)}
          listPath={listPath}
        />
      )}
    </QueryState>
  )
}

// 编辑模型服务，?id= 是 Provider id；列表里没有它时显示「不存在」，列表后台刷新失败时在表单上方显示原因
export function ProviderEditPage() {
  const { t } = useTranslation()
  const connection = useServerConnection()
  const [params] = useSearchParams()
  const id = params.get("id") ?? ""
  const providers = useQuery(providerListOptions(connection))
  const { listPath, parents } = useProviderListNavigation()
  const provider = providers.data?.providers.find((each) => each.id === id)
  return (
    <DetailPageState
      shouldShowError={shouldShowLoadError}
      id={id}
      title={id || t("settings.sections.providers")}
      entity={t("settings.providers.entity")}
      parents={parents}
      notFoundReturn={{
        to: listPath,
        label: t("settings.providers.backToList"),
      }}
      missingIdText={t("settings.providers.missingID")}
      query={{
        data: provider,
        error: providers.error,
        refetch: () => void providers.refetch(),
      }}
      notFound={!!providers.data && !provider}
    >
      {(saved) => (
        <ProviderEditor
          key={saved.id}
          mode="edit"
          saved={saved}
          defaultModel={providers.data?.default_model ?? ""}
          defaults={providers.data!.defaults}
          existingProviderIDs={[]}
          listPath={listPath}
        />
      )}
    </DetailPageState>
  )
}
