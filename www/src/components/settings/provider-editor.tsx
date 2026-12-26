import { KeyValueRows } from "@/components/settings/key-value-rows"
import { useEffect, useRef, useState, type FormEvent } from "react"
import { useMutation, useQuery } from "@tanstack/react-query"
import { useStore } from "@nanostores/react"
import { CheckIcon, EyeIcon, EyeOffIcon } from "lucide-react"
import { useTranslation } from "react-i18next"
import {
  Navigate,
  useLocation,
  useNavigate,
  useSearchParams,
} from "react-router"
import { ConfigurationChangeDialog } from "@/components/base/configuration-change-dialog"
import { PageLayout } from "@/components/base/page-layout"
import {
  SettingsDraftActions,
  SettingsStaleDraftNotice,
} from "@/components/settings/settings-layout"
import {
  SettingsAddButton,
  SettingsRow,
} from "@/components/settings/settings-row"
import { SettingsSection } from "@/components/settings/settings-section"
import { RequestError } from "@/components/base/request-error"
import { UnsavedChangesGuard } from "@/components/base/unsaved-changes-guard"
import { FetchedModelChoices } from "@/components/settings/fetched-model-choices"
import { useServerConnection } from "@/components/server-connection-provider"
import { Button } from "@/components/ui/button"
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group"
import { getProviderEditPath, getSettingsEditorRoot } from "@/lib/paths"
import { useDraftBaseline } from "@/hooks/use-draft-baseline"
import type { ModelDefaults, ProviderConfig } from "@/lib/api/protocol.gen"
import {
  StaleSettingsDraftError,
  type DraftBaselineRules,
} from "@/lib/draft-baseline"
import {
  notifyDefinitionsUpdated,
  notifyFailure,
  notifySuccess,
} from "@/lib/notify"
import {
  addManualModels,
  applyFetchedModelSelection,
  changeProviderModelAlias,
  fromProviderConfig,
  getProviderIDIssue,
  getProviderModelIssues,
  getProviderDefaultModelUpdate,
  getProviderAgentModelReference,
  getProviderModelReasoning,
  isSameProviderDraft,
  providerProtocolLabelKeys,
  providerProtocols,
  toProviderConfig,
  toProviderHeaders,
  type ProviderDraft,
  type ProviderModelDraft,
  type ProviderModelIssues,
} from "@/lib/provider-form"
import {
  catalogModelListOptions,
  catalogProviderListOptions,
} from "@/lib/query/catalog"
import {
  deleteProviderOptions,
  fetchProviderModelsOptions,
  setProviderOptions,
} from "@/lib/query/provider"
import { formatNumberUnit } from "@/lib/number-unit"
import { shouldShowLoadError } from "@/lib/rpc-error"

// 已保存的 Provider 和表单的比较规则；模块级常量，供 useDraftBaseline 使用
const providerDraftRules: DraftBaselineRules<ProviderConfig, ProviderDraft> = {
  readDraft: fromProviderConfig,
  isSameDraft: isSameProviderDraft,
}

// 编辑页持有整份模型服务草稿，由子路径选择显示的字段。
export function ProviderEditor({
  mode,
  saved,
  defaultModel,
  defaults,
  existingProviderIDs,
  listPath,
}: {
  mode: "create" | "edit"
  saved: ProviderConfig
  // 配置里现在的默认模型（provider/model），没有时为空
  defaultModel: string
  defaults: ModelDefaults
  // 已有的 Provider id，新增时用来查重名
  existingProviderIDs: string[]
  listPath: string
}) {
  const { t } = useTranslation()
  const connection = useServerConnection()
  const isConnected = useStore(connection.$state) === "connected"
  const navigate = useNavigate()
  const isCreating = mode === "create"
  const save = useMutation(
    setProviderOptions(connection, (latest, provider) => {
      if (!isCreating) {
        const current = latest.providers.find(({ id }) => id === saved.id)
        if (!current) throw new StaleSettingsDraftError()
        edit.checkLatest(current)
        provider = toProviderConfig({
          ...draft,
          harnessToolProfile: current.harness_tool_profile,
          clearReasoningOnErrors: current.clear_reasoning_on_errors,
          modelConfigs: Object.fromEntries(
            draft.models.map((id) => {
              const currentModel = current.models?.[id]
              const model = draft.modelConfigs[id]
              return [
                id,
                Object.hasOwn(current.models ?? {}, id)
                  ? {
                      ...model,
                      harness_tool_profile: currentModel?.harness_tool_profile,
                      clear_reasoning_on_errors:
                        currentModel?.clear_reasoning_on_errors,
                      reasoning_context: currentModel?.reasoning_context,
                    }
                  : model,
              ]
            })
          ),
        })
      }
      const update = getProviderDefaultModelUpdate(
        draft,
        defaultModelID,
        latest.default_model
      )
      if (update.removed)
        throw new Error(
          t("settings.providerEditor.defaultModelRemoved", {
            model: latest.default_model,
          })
        )
      return { provider, defaultModel: update.defaultModel }
    })
  )
  const remove = useMutation(deleteProviderOptions(connection))
  const fetchModels = useMutation(fetchProviderModelsOptions(connection))
  const location = useLocation()
  const root = getSettingsEditorRoot(location.pathname)!
  const subpage = location.pathname.slice(root.length + 1)
  const [search] = useSearchParams()
  const modelID = search.get("model") ?? ""
  function sectionPath(section = "", model?: string) {
    const params = new URLSearchParams()
    if (!isCreating) params.set("id", saved.id)
    if (model !== undefined) params.set("model", model)
    return (
      root + (section ? "/" + section : "") + (params.size ? "?" + params : "")
    )
  }
  // 保存时一起设为默认的模型（这个服务里的模型 id），空表示不改
  const [defaultModelID, setDefaultModelID] = useState("")
  const edit = useDraftBaseline({
    saved,
    pending: save.isPending,
    localDirty: defaultModelID !== "",
    rules: providerDraftRules,
  })
  const draft = edit.draft
  // 新增时从模型目录选的服务，没选时为空
  const [catalogProviderID, setCatalogProviderID] = useState("")
  const [manualModelText, setManualModelText] = useState("")
  const [revealed, setRevealed] = useState(false)
  const [hasSubmitted, setHasSubmitted] = useState(false)
  const [isDeleteOpen, setIsDeleteOpen] = useState(false)
  // 新增成功后先清掉未保存状态，再进入编辑页，否则离开拦截会拦住这次跳转
  const [createdID, setCreatedID] = useState("")
  const [savedStatus, setSavedStatus] = useState("")
  const isMounted = useRef(true)
  const catalog = useQuery({
    ...catalogProviderListOptions(connection),
    enabled: isCreating || subpage === "add-model",
  })
  const knownCatalogID =
    catalogProviderID ||
    catalog.data?.providers.find(
      (provider) =>
        provider.id === saved.id || provider.base_url === saved.base_url
    )?.id ||
    ""
  const catalogModels = useQuery({
    ...catalogModelListOptions(connection, knownCatalogID),
    enabled: subpage === "add-model" && !!knownCatalogID,
  })
  useEffect(() => {
    isMounted.current = true
    return () => {
      isMounted.current = false
    }
  }, [])
  useEffect(() => {
    if (createdID)
      void navigate(getProviderEditPath(connection.getServerID(), createdID), {
        replace: true,
      })
  }, [connection, createdID, navigate])

  const providerID = draft.id.trim()
  const dirty = !createdID && edit.dirty
  // 保存中和保存成功后列表里已经有这个 ID，不再查重
  const idIssue =
    isCreating && (save.isIdle || save.isError)
      ? getProviderIDIssue(draft.id, existingProviderIDs)
      : undefined
  // 编辑的服务里有现在的默认模型、它又被移出了模型列表时，必须另选一个
  const defaultPrefix = `${saved.id}/`
  const defaultProviderModelID = defaultModel.startsWith(defaultPrefix)
    ? defaultModel.slice(defaultPrefix.length)
    : ""
  const isDefaultModelRemoved =
    !isCreating &&
    !defaultModelID &&
    !!defaultProviderModelID &&
    !draft.models.includes(defaultProviderModelID)
  const modelIssues = getProviderModelIssues(draft, defaults)

  function change(patch: Partial<ProviderDraft>) {
    setSavedStatus("")
    edit.setDraft({ ...draft, ...patch })
  }

  // 选了目录里的服务：ID 还空着或者是上次从目录带出来的，换成这个服务的 ID；协议和 base_url 换成目录里的
  function chooseCatalogProvider(catalogID: string) {
    const choice = catalog.data?.providers.find((each) => each.id === catalogID)
    setCatalogProviderID(catalogID)
    if (!choice) return
    change({
      id: !providerID || draft.id === catalogProviderID ? choice.id : draft.id,
      protocol: choice.protocol || providerProtocols[0],
      baseURL: choice.base_url,
    })
  }

  function addTypedModels() {
    if (!manualModelText.trim()) return
    change(addManualModels(draft, manualModelText))
    setManualModelText("")
    void navigate(sectionPath())
  }

  function removeModel(modelID: string) {
    change({ models: draft.models.filter((each) => each !== modelID) })
    if (modelID === defaultModelID) setDefaultModelID("")
    void navigate(sectionPath(), { replace: true })
  }

  // 拉取模型只读取连接字段，模型编辑中的原文继续留在草稿。
  function connectionConfig(): ProviderConfig {
    // 1. 不将模型字段带入上游目录请求。
    return {
      id: providerID,
      protocol: draft.protocol,
      base_url: draft.baseURL.trim(),
      api_key: draft.apiKey.trim(),
      endpoints: Object.fromEntries(
        Object.entries(draft.endpoints)
          .filter(([, value]) => value.trim())
          .map(([key, value]) => [key, value.trim()])
      ),
      headers: toProviderHeaders(draft.headers),
      models: null,
    }
  }

  function handleSubmit(event: FormEvent) {
    event.preventDefault()
    if (connection.$state.get() !== "connected" || save.isPending || edit.stale)
      return
    // 1. ID、服务地址和模型列表不完整时留在表单。
    setHasSubmitted(true)
    if (
      idIssue ||
      !providerID ||
      !draft.baseURL.trim() ||
      draft.models.length === 0
    ) {
      if (subpage) void navigate(sectionPath())
      return
    }
    const invalidModelID = Object.keys(modelIssues)[0]
    if (invalidModelID) {
      if (modelID !== invalidModelID)
        void navigate(sectionPath("model", invalidModelID))
      return
    }
    // 2. 提交整份 Provider；选了默认模型时一起写进配置。
    const provider = toProviderConfig(draft)
    void save
      .mutateAsync(provider)
      .then((result) => {
        // 3. 新增成功进入编辑页；编辑时留在本页，草稿换成刚保存的内容。
        if (!isMounted.current) return
        if (isCreating)
          notifyDefinitionsUpdated(
            t("settings.providerEditor.created", { name: provider.id }),
            result,
            t
          )
        else setSavedStatus(t("settings.saved"))
        setDefaultModelID("")
        setHasSubmitted(false)
        if (isCreating) setCreatedID(provider.id)
        else {
          edit.commit(provider)
          if (
            subpage === "model" &&
            modelID !== draft.modelAliases[modelID]?.trim()
          )
            void navigate(
              sectionPath("model", draft.modelAliases[modelID]?.trim()),
              { replace: true }
            )
        }
      })
      .catch((error: unknown) => {
        // 4. 失败时编辑器还在就显示在表单顶部；已经离开了就弹出提示。
        if (!isMounted.current && !(error instanceof StaleSettingsDraftError))
          notifyFailure(error, t)
      })
  }

  function providerWriteError(error: unknown) {
    const reference = getProviderAgentModelReference(error)
    return (
      <RequestError
        error={error}
        title={
          reference
            ? t("settings.providerEditor.agentUsesModel", reference)
            : undefined
        }
      />
    )
  }

  const protocolChoices = providerProtocols.map((value) => ({
    value,
    label: t(providerProtocolLabelKeys[value]),
  }))
  const savedDefaultModelID =
    !!defaultProviderModelID && draft.models.includes(defaultProviderModelID)
      ? defaultProviderModelID
      : ""
  const defaultModelChoices = [
    ...(!savedDefaultModelID
      ? [
          {
            value: null,
            label: defaultModel || t("settings.providerEditor.noDefault"),
          },
        ]
      : []),
    ...draft.models.map((value) => ({
      value,
      label: providerID + "/" + draft.modelAliases[value],
    })),
  ]
  const idError =
    idIssue === "invalid"
      ? t("settings.providerEditor.idInvalid")
      : idIssue === "duplicate"
        ? t("settings.providerEditor.idDuplicate", { name: providerID })
        : undefined
  const editorTitle = saved.id || t("settings.providers.add")
  const labels = {
    model: draft.modelAliases[modelID] || modelID,
    "add-model": t("settings.providerEditor.addModelPage"),
    endpoints: t("settings.providerEditor.endpoints"),
    headers: t("settings.providerEditor.headers"),
  }
  const subpageTitle = labels[subpage as keyof typeof labels]
  const parents = [
    { label: t("settings.title") },
    { label: t("settings.sections.providers"), to: listPath },
    ...(subpageTitle ? [{ label: editorTitle, to: sectionPath() }] : []),
  ]
  const countLabel = (count: number) =>
    count
      ? t("settings.itemCount", { count })
      : t("settings.providerEditor.noDefault")
  const toggleModels = (
    models: NonNullable<ProviderConfig["models"]>,
    ids: string[],
    checked: boolean
  ) => {
    const selected = new Set(
      draft.models.filter((id) => Object.hasOwn(models, id))
    )
    for (const id of ids) {
      if (checked) selected.add(id)
      else selected.delete(id)
    }
    const next = applyFetchedModelSelection(draft, models, [...selected])
    change(next)
    if (defaultModelID && !next.models.includes(defaultModelID))
      setDefaultModelID("")
  }
  function revert() {
    edit.revert()
    setSavedStatus("")
    setCatalogProviderID("")
    setRevealed(false)
    setDefaultModelID("")
    setHasSubmitted(false)
    save.reset()
  }
  if (subpage === "model" && !draft.models.includes(modelID))
    return <Navigate to={sectionPath()} replace />
  return (
    <PageLayout
      title={subpageTitle || editorTitle}
      parents={parents}
      compactTopBar
    >
      <UnsavedChangesGuard
        dirty={dirty}
        isLeaving={(next) =>
          getSettingsEditorRoot(next.pathname) !== root ||
          (!isCreating &&
            new URLSearchParams(next.search).get("id") !== saved.id)
        }
      />
      <SettingsDraftActions
        dirty={dirty}
        saving={save.isPending}
        saveDisabled={!isConnected || !!createdID || edit.stale}
        saveLabel={t("settings.save")}
        form="provider-editor"
        onRevert={revert}
        status={dirty ? undefined : savedStatus}
      />
      <form
        id="provider-editor"
        className="settings-groups"
        onSubmit={handleSubmit}
      >
        {save.isError &&
          !(save.error instanceof StaleSettingsDraftError) &&
          providerWriteError(save.error)}
        <SettingsStaleDraftNotice stale={edit.stale} />
        <fieldset className="contents" disabled={save.isPending}>
          {!subpage && (
            <>
              {isCreating && (
                <SettingsSection
                  footer={
                    catalog.isError && shouldShowLoadError(catalog.error) ? (
                      <RequestError
                        error={catalog.error}
                        onRetry={() => void catalog.refetch()}
                      />
                    ) : catalog.isSuccess && !catalog.data.providers.length ? (
                      t("settings.providerEditor.catalogEmpty")
                    ) : undefined
                  }
                >
                  <SettingsRow
                    title={t("settings.providerEditor.catalog")}
                    disabled={
                      catalog.isPending || !catalog.data?.providers.length
                    }
                    select={{
                      value: catalogProviderID || null,
                      placeholder: t(
                        "settings.providerEditor.catalogPlaceholder"
                      ),
                      choices: [...(catalog.data?.providers ?? [])]
                        .sort((a, b) => a.name.localeCompare(b.name))
                        .map((item) => ({ value: item.id, label: item.name })),
                      onValueChange: (value) =>
                        chooseCatalogProvider(value ?? ""),
                    }}
                  />
                </SettingsSection>
              )}
              <SettingsSection title={t("settings.providerEditor.connection")}>
                {isCreating && (
                  <SettingsRow
                    title={t("settings.providerEditor.id")}
                    error={idError}
                    input={{
                      value: draft.id,
                      required: true,
                      autoComplete: "off",
                      spellCheck: false,
                      placeholder: t("settings.providerEditor.idPlaceholder"),
                      onChange: (e) => change({ id: e.target.value }),
                    }}
                  />
                )}
                <SettingsRow
                  title={t("settings.providerEditor.protocol")}
                  select={{
                    value: draft.protocol,
                    choices: protocolChoices,
                    onValueChange: (value) => {
                      if (value) change({ protocol: value })
                    },
                  }}
                />
                <SettingsRow
                  title={t("settings.providerEditor.baseURL")}
                  input={{
                    value: draft.baseURL,
                    required: true,
                    autoComplete: "off",
                    spellCheck: false,
                    placeholder: "https://api.openai.com/v1",
                    onChange: (e) => change({ baseURL: e.target.value }),
                  }}
                />
                <SettingsRow
                  title={t("settings.providerEditor.apiKey")}
                  input={{
                    type: revealed ? "text" : "password",
                    value: draft.apiKey,
                    placeholder: t("settings.providerEditor.noDefault"),
                    autoComplete: "off",
                    onChange: (e) => change({ apiKey: e.target.value }),
                  }}
                  trailing={
                    <Button
                      variant="ghost"
                      size="icon-sm"
                      type="button"
                      aria-label={t(
                        revealed
                          ? "common.actions.hide"
                          : "common.actions.reveal"
                      )}
                      aria-pressed={revealed}
                      onClick={() => setRevealed(!revealed)}
                    >
                      {revealed ? <EyeOffIcon /> : <EyeIcon />}
                    </Button>
                  }
                />
              </SettingsSection>
              <SettingsSection title={t("settings.providerEditor.models")}>
                {draft.models.map((id) => {
                  const alias = draft.modelAliases[id] || id
                  const upstream = draft.modelConfigs[id]?.upstream_model
                  return (
                    <SettingsRow
                      key={id}
                      title={alias}
                      description={
                        upstream && upstream !== alias ? upstream : undefined
                      }
                      open={{ to: sectionPath("model", id) }}
                      trailing={
                        Object.hasOwn(modelIssues, id) ? (
                          <span className="color-destructive">
                            {t("common.errors.invalidParams")}
                          </span>
                        ) : (defaultModelID || savedDefaultModelID) === id ? (
                          t("settings.providers.defaultBadge")
                        ) : undefined
                      }
                    />
                  )
                })}
                <SettingsRow
                  title={labels["add-model"]}
                  open={{ to: sectionPath("add-model") }}
                />
                <SettingsRow
                  title={t("settings.providers.defaultModel")}
                  error={
                    hasSubmitted && !draft.models.length
                      ? t("settings.providerEditor.modelsRequired")
                      : isDefaultModelRemoved
                        ? t("settings.providerEditor.defaultModelRemoved", {
                            model: defaultModel,
                          })
                        : undefined
                  }
                  select={{
                    choices: defaultModelChoices,
                    value: defaultModelID || savedDefaultModelID || null,
                    onValueChange: (value) => {
                      setSavedStatus("")
                      setDefaultModelID(
                        value === savedDefaultModelID ? "" : (value ?? "")
                      )
                    },
                  }}
                />
              </SettingsSection>
              <SettingsSection title={t("settings.advanced")}>
                <SettingsRow
                  title={labels.endpoints}
                  trailing={countLabel(
                    Object.values(draft.endpoints).filter((value) =>
                      value.trim()
                    ).length
                  )}
                  open={{ to: sectionPath("endpoints") }}
                />
                <SettingsRow
                  title={labels.headers}
                  trailing={countLabel(
                    draft.headers.filter(({ name }) => name.trim()).length
                  )}
                  open={{ to: sectionPath("headers") }}
                />
              </SettingsSection>
              {!isCreating && (
                <SettingsSection
                  footer={
                    dirty
                      ? t("settings.providerEditor.dirtyActions")
                      : undefined
                  }
                >
                  <SettingsRow
                    title={t("settings.providerEditor.delete")}
                    disabled={save.isPending || dirty || !isConnected}
                    action={{
                      danger: true,
                      onClick: () => {
                        remove.reset()
                        setIsDeleteOpen(true)
                      },
                    }}
                  />
                </SettingsSection>
              )}
            </>
          )}
          {subpage === "endpoints" && (
            <SettingsSection>
              {protocolChoices.map(({ value, label }) => (
                <SettingsRow
                  key={value}
                  title={label}
                  input={{
                    type: "url",
                    value: draft.endpoints[value] ?? "",
                    placeholder: draft.baseURL || "https://api.example.com/v1",
                    onChange: (e) =>
                      change({
                        endpoints: {
                          ...draft.endpoints,
                          [value]: e.target.value,
                        },
                      }),
                  }}
                />
              ))}
            </SettingsSection>
          )}
          {subpage === "headers" && (
            <SettingsSection footer={t("settings.providerEditor.headersHint")}>
              <KeyValueRows
                rows={draft.headers}
                onChange={(headers) => change({ headers })}
                nameLabel={t("settings.providerEditor.headerName")}
                valueLabel={t("settings.providerEditor.headerValue")}
                addLabel={t("settings.providerEditor.addHeader")}
                removeLabel={t("settings.providerEditor.removeHeader")}
              />
            </SettingsSection>
          )}
          {subpage === "model" && (
            <>
              <ProviderModelFields
                alias={draft.modelAliases[modelID]}
                model={draft.modelConfigs[modelID]}
                defaults={defaults}
                providerProtocol={draft.protocol}
                issues={modelIssues[modelID] ?? {}}
                onAliasChange={(value) =>
                  change(changeProviderModelAlias(draft, modelID, value))
                }
                onChange={(patch) =>
                  change({
                    modelConfigs: {
                      ...draft.modelConfigs,
                      [modelID]: { ...draft.modelConfigs[modelID], ...patch },
                    },
                  })
                }
              />
              <SettingsSection>
                <SettingsRow
                  title={t("settings.providerEditor.removeModel")}
                  action={{ danger: true, onClick: () => removeModel(modelID) }}
                />
              </SettingsSection>
            </>
          )}
          {subpage === "add-model" && (
            <>
              <SettingsSection
                title={t("settings.providerEditor.manualModels")}
              >
                <SettingsRow
                  title={t("settings.providerEditor.modelIDs")}
                  input={{
                    value: manualModelText,
                    placeholder: t(
                      "settings.providerEditor.modelIDsPlaceholder"
                    ),
                    onChange: (event) => setManualModelText(event.target.value),
                    onKeyDown: (event) => {
                      if (
                        event.key === "Enter" &&
                        !event.nativeEvent.isComposing
                      ) {
                        event.preventDefault()
                        addTypedModels()
                      }
                    },
                  }}
                  trailing={
                    <SettingsAddButton
                      disabled={!manualModelText.trim()}
                      onClick={addTypedModels}
                    />
                  }
                />
              </SettingsSection>
              <SettingsSection
                title={t("settings.providerEditor.fetchFromService")}
              >
                <SettingsRow
                  title={t("settings.providerEditor.fetchModels")}
                  disabled={
                    !draft.baseURL.trim() ||
                    !isConnected ||
                    fetchModels.isPending
                  }
                  action={{
                    onClick: () => fetchModels.mutate(connectionConfig()),
                  }}
                />
                {fetchModels.isPending && (
                  <SettingsRow title={t("settings.fetchModels.loading")} />
                )}
                {fetchModels.error && (
                  <SettingsRow
                    body={
                      <RequestError
                        error={fetchModels.error}
                        onRetry={() => fetchModels.mutate(connectionConfig())}
                      />
                    }
                  />
                )}
                {fetchModels.data && (
                  <FetchedModelChoices
                    models={fetchModels.data.models ?? {}}
                    configuredModelIDs={draft.models}
                    onToggle={(ids, checked) =>
                      toggleModels(fetchModels.data?.models ?? {}, ids, checked)
                    }
                  />
                )}
              </SettingsSection>
              {knownCatalogID && (
                <SettingsSection
                  title={t("settings.providerEditor.catalogModels")}
                >
                  {catalogModels.isPending && (
                    <SettingsRow title={t("settings.fetchModels.loading")} />
                  )}
                  {catalogModels.error &&
                    shouldShowLoadError(catalogModels.error) && (
                      <SettingsRow
                        body={
                          <RequestError
                            error={catalogModels.error}
                            onRetry={() => void catalogModels.refetch()}
                          />
                        }
                      />
                    )}
                  {catalogModels.data && (
                    <FetchedModelChoices
                      models={catalogModels.data.models ?? {}}
                      configuredModelIDs={draft.models}
                      onToggle={(ids, checked) =>
                        toggleModels(
                          catalogModels.data?.models ?? {},
                          ids,
                          checked
                        )
                      }
                    />
                  )}
                </SettingsSection>
              )}
            </>
          )}
        </fieldset>
      </form>
      <ConfigurationChangeDialog
        open={isDeleteOpen}
        onOpenChange={setIsDeleteOpen}
        title={t("settings.providerEditor.deleteTitle", { name: saved.id })}
        description={t("settings.providerEditor.deleteConfirmDescription", {
          name: saved.id,
        })}
        preview={remove.isError && providerWriteError(remove.error)}
        confirmLabel={t("settings.providerEditor.delete")}
        destructive
        pending={remove.isPending}
        confirmDisabled={!isConnected}
        onConfirm={() => {
          if (isConnected)
            remove.mutate(saved.id, {
              onSuccess: () => {
                notifySuccess(
                  t("settings.providerEditor.deleted", { name: saved.id })
                )
                void navigate(listPath, { replace: true })
              },
            })
        }}
      />
    </PageLayout>
  )
}

// 展示单个模型的全部字段，修改直接写入整页草稿。
function ProviderModelFields({
  alias,
  model,
  defaults,
  providerProtocol,
  issues,
  onAliasChange,
  onChange,
}: {
  alias: string
  model: ProviderModelDraft
  defaults: ModelDefaults
  providerProtocol: string
  issues: ProviderModelIssues
  onAliasChange(value: string): void
  onChange(patch: Partial<ProviderModelDraft>): void
}) {
  // 1. 从字段本身读取继承模式与有效值。
  const { t } = useTranslation()
  const inherited = (value: string) =>
    t("settings.providerEditor.inherited", { value })
  const reasoning = getProviderModelReasoning(model, defaults)
  const inputs = model.capabilities?.input ??
    defaults.capabilities.input ?? ["text"]
  const roles = model.merge_message_roles ?? defaults.merge_message_roles ?? []
  const aliasErrorKeys = {
    required: "settings.providerEditor.aliasRequired",
    invalid: "settings.providerEditor.idInvalid",
    duplicate: "settings.providerEditor.aliasDuplicate",
  } as const
  const aliasError = issues.alias ? t(aliasErrorKeys[issues.alias]) : undefined
  const modeOptions = (value: string | undefined) => [
    {
      value: "inherit",
      label: value ? inherited(value) : t("settings.providerEditor.inherit"),
    },
    { value: "custom", label: t("settings.providerEditor.custom") },
  ]
  const inputLabels = {
    text: "settings.providerEditor.inputs.text",
    image: "settings.providerEditor.inputs.image",
    audio: "settings.providerEditor.inputs.audio",
    video: "settings.providerEditor.inputs.video",
    pdf: "settings.providerEditor.inputs.pdf",
  } as const
  const roleLabels = {
    system: "settings.providerEditor.roles.system",
    developer: "settings.providerEditor.roles.developer",
    user: "settings.providerEditor.roles.user",
    assistant: "settings.providerEditor.roles.assistant",
  } as const
  const effortError = issues.reasoning_efforts
    ? t(
        issues.reasoning_efforts === "empty"
          ? "settings.providerEditor.effortEmpty"
          : "settings.providerEditor.effortDuplicate"
      )
    : undefined
  const knownProtocol = providerProtocols.find(
    (value) => value === providerProtocol
  )
  const protocolLabel = knownProtocol
    ? t(providerProtocolLabelKeys[knownProtocol])
    : providerProtocol
  const numberErrorKeys = {
    negative: "numberUnitInput.errors.negative",
    invalid: "numberUnitInput.errors.invalid",
    fractional: "numberUnitInput.errors.fractional",
    unsafe: "numberUnitInput.errors.unsafe",
  } as const

  const protocolChoices = [
    { value: null, label: inherited(protocolLabel) },
    ...providerProtocols.map((value) => ({
      value,
      label: t(providerProtocolLabelKeys[value]),
    })),
  ]
  const effortChoices = [
    {
      value: null,
      label: t("settings.providerEditor.automatic", {
        value: reasoning.automatic || t("settings.providerEditor.none"),
      }),
    },
    ...reasoning.efforts.map((value) => ({ value, label: value })),
    ...(issues.default_reasoning_effort && model.default_reasoning_effort
      ? [
          {
            value: model.default_reasoning_effort,
            label: model.default_reasoning_effort,
          },
        ]
      : []),
  ]
  return (
    <>
      <SettingsSection title={t("settings.providerEditor.basic")}>
        <SettingsRow
          title={t("settings.providerEditor.alias")}
          error={aliasError}
          input={{
            value: alias,
            required: true,
            onChange: (e) => onAliasChange(e.target.value),
          }}
        />
        <SettingsRow
          title={t("settings.providerEditor.upstreamID")}
          input={{
            value: model.upstream_model ?? "",
            placeholder: alias,
            onChange: (e) => onChange({ upstream_model: e.target.value }),
          }}
        />
        <SettingsRow
          title={t("settings.providerEditor.displayName")}
          input={{
            value: model.display_name ?? "",
            placeholder: alias,
            onChange: (e) => onChange({ display_name: e.target.value }),
          }}
        />
        <SettingsRow
          title={t("settings.providerEditor.description")}
          input={{
            value: model.description ?? "",
            onChange: (e) => onChange({ description: e.target.value }),
          }}
        />
        <SettingsRow
          title={t("settings.providerEditor.protocol")}
          select={{
            value: model.protocol || null,
            choices: protocolChoices,
            onValueChange: (value) =>
              onChange({ protocol: value ?? undefined }),
          }}
        />
      </SettingsSection>
      <SettingsSection title={t("settings.providerEditor.capacity")}>
        {(["context_window", "max_output_tokens"] as const).map((field) => (
          <SettingsRow
            key={field}
            title={t(
              field === "context_window"
                ? "settings.providerEditor.contextWindow"
                : "settings.providerEditor.maxOutputTokens"
            )}
            error={issues[field] && t(numberErrorKeys[issues[field]])}
            input={{
              value: model[field],
              placeholder: inherited(formatNumberUnit(defaults[field])),
              onChange: (e) => onChange({ [field]: e.target.value }),
            }}
          />
        ))}
      </SettingsSection>
      <SettingsSection title={t("settings.providerEditor.reasoning")}>
        <SettingsRow
          title={t("settings.providerEditor.thinking")}
          select={{
            value:
              model.thinking === undefined
                ? null
                : model.thinking
                  ? "on"
                  : "off",
            choices: [
              {
                value: null,
                label: inherited(
                  t(
                    defaults.thinking
                      ? "settings.providerEditor.on"
                      : "settings.providerEditor.off"
                  )
                ),
              },
              { value: "on", label: t("settings.providerEditor.on") },
              { value: "off", label: t("settings.providerEditor.off") },
            ],
            onValueChange: (value) =>
              onChange({
                thinking: value === null ? undefined : value === "on",
              }),
          }}
        />
        <SettingsRow
          title={t("settings.providerEditor.reasoningEfforts")}
          select={{
            value: model.reasoning_efforts === undefined ? "inherit" : "custom",
            choices: modeOptions(
              defaults.reasoning_efforts?.join(", ") ||
                (defaults.reasoning_efforts
                  ? t("settings.providerEditor.none")
                  : undefined)
            ),
            onValueChange: (value) =>
              onChange({
                reasoning_efforts:
                  value === "custom"
                    ? (defaults.reasoning_efforts ?? []).join(", ")
                    : undefined,
              }),
          }}
        />
        {model.reasoning_efforts !== undefined && (
          <SettingsRow
            title={t("settings.providerEditor.effortValues")}
            error={effortError}
            input={{
              value: model.reasoning_efforts,
              placeholder: t("settings.providerEditor.emptyList"),
              onChange: (e) => onChange({ reasoning_efforts: e.target.value }),
            }}
          />
        )}
        <SettingsRow
          title={t("settings.providerEditor.defaultEffort")}
          error={
            issues.default_reasoning_effort
              ? t("settings.providerEditor.effortUnavailable")
              : undefined
          }
          select={{
            value: model.default_reasoning_effort || null,
            choices: effortChoices,
            onValueChange: (value) =>
              onChange({ default_reasoning_effort: value ?? undefined }),
          }}
        />
      </SettingsSection>
      <SettingsSection
        title={t("settings.providerEditor.inputCapabilities")}
        footer={
          model.capabilities?.input?.length === 0
            ? t("settings.providerEditor.textFallback")
            : undefined
        }
      >
        <SettingsRow
          title={t("settings.providerEditor.inputMode")}
          select={{
            value:
              model.capabilities?.input === undefined ? "inherit" : "custom",
            choices: modeOptions(
              (defaults.capabilities.input?.length
                ? defaults.capabilities.input
                : (["text"] as const)
              )
                .map((input) => {
                  const key = inputLabels[input as keyof typeof inputLabels]
                  return key ? t(key) : input
                })
                .join(", ")
            ),
            onValueChange: (value) =>
              onChange({
                capabilities: {
                  ...model.capabilities,
                  input:
                    value === "custom"
                      ? [...(defaults.capabilities.input ?? ["text"])]
                      : undefined,
                },
              }),
          }}
        />
        {model.capabilities?.input !== undefined && (
          <SettingsRow
            body={
              <ToggleGroup
                variant="outline"
                className="settings-tags"
                multiple
                value={inputs}
                aria-label={t("settings.providerEditor.inputMode")}
                onValueChange={(values) =>
                  onChange({
                    capabilities: {
                      ...model.capabilities,
                      input: values as typeof inputs,
                    },
                  })
                }
              >
                {(Object.keys(inputLabels) as (keyof typeof inputLabels)[]).map(
                  (value) => (
                    <ToggleGroupItem key={value} value={value}>
                      <CheckIcon
                        data-icon="inline-start"
                        className={
                          inputs.includes(value) ? undefined : "invisible"
                        }
                        aria-hidden
                      />
                      {t(inputLabels[value])}
                    </ToggleGroupItem>
                  )
                )}
              </ToggleGroup>
            }
          />
        )}
      </SettingsSection>
      <SettingsSection title={t("settings.providerEditor.messageMerge")}>
        <SettingsRow
          title={t("settings.providerEditor.mergeMode")}
          select={{
            value:
              model.merge_message_roles === undefined ? "inherit" : "custom",
            choices: modeOptions(
              defaults.merge_message_roles?.length
                ? defaults.merge_message_roles
                    .map((role) => {
                      const key = roleLabels[role as keyof typeof roleLabels]
                      return key ? t(key) : role
                    })
                    .join(", ")
                : t("settings.providerEditor.noMerge")
            ),
            onValueChange: (value) =>
              onChange({
                merge_message_roles:
                  value === "custom"
                    ? [...(defaults.merge_message_roles ?? [])]
                    : undefined,
              }),
          }}
        />
        {model.merge_message_roles !== undefined && (
          <SettingsRow
            body={
              <ToggleGroup
                variant="outline"
                className="settings-tags"
                multiple
                value={roles}
                aria-label={t("settings.providerEditor.mergeMode")}
                onValueChange={(values) =>
                  onChange({ merge_message_roles: values as typeof roles })
                }
              >
                {(Object.keys(roleLabels) as (keyof typeof roleLabels)[]).map(
                  (value) => (
                    <ToggleGroupItem key={value} value={value}>
                      <CheckIcon
                        data-icon="inline-start"
                        className={
                          roles.includes(value) ? undefined : "invisible"
                        }
                        aria-hidden
                      />
                      {t(roleLabels[value])}
                    </ToggleGroupItem>
                  )
                )}
              </ToggleGroup>
            }
          />
        )}
      </SettingsSection>
    </>
  )
}
