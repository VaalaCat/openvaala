import {
  agentEnvRows,
  isSameAgentDraft,
  mergeAgentSettings,
  toAgentDraft,
} from "./agent-form"
import { useDraftBaseline } from "@/hooks/use-draft-baseline"
import { StaleSettingsDraftError } from "@/lib/draft-baseline"
import { KeyValueRows } from "@/components/settings/key-value-rows"
import { useState, type FormEvent } from "react"
import { useStore } from "@nanostores/react"
import { useMutation, useQuery } from "@tanstack/react-query"
import { useTranslation } from "react-i18next"
import {
  Navigate,
  useLocation,
  useNavigate,
  useSearchParams,
} from "react-router"
import { ConfigurationChangeDialog } from "@/components/base/configuration-change-dialog"
import { PageLayout } from "@/components/base/page-layout"
import { QueryState } from "@/components/base/query-state"
import { RequestError } from "@/components/base/request-error"
import { UnsavedChangesGuard } from "@/components/base/unsaved-changes-guard"
import {
  SettingsDraftActions,
  SettingsStaleDraftNotice,
  SettingsLayout,
} from "@/components/settings/settings-layout"
import {
  SettingsAddButton,
  SettingsRow,
} from "@/components/settings/settings-row"
import { SettingsSection } from "@/components/settings/settings-section"
import { useServerConnection } from "@/components/server-connection-provider"
import type { AgentConfig } from "@/lib/api/protocol.gen"
import { notifyDefinitionsUpdated, useNotifyIfUnmounted } from "@/lib/notify"
import { getSettingsEditorRoot, getSettingsPath } from "@/lib/paths"
import { skillListOptions } from "@/lib/query/skill"
import { modelListOptions } from "@/lib/query/model"
import {
  agentCatalogOptions,
  agentDefinitionOptions,
  agentPresetCatalogOptions,
  deleteAgentOptions,
  getAgentPresetName,
  setAgentOptions,
} from "@/lib/query/agent-settings"
import { shouldShowLoadError } from "@/lib/rpc-error"
import { formatModelRef } from "@/lib/utils"

function agentEditPath(listPath: string, name: string) {
  return listPath + "/edit?" + new URLSearchParams({ name }).toString()
}

// 展示可编辑的 Agent 和新增入口。
export function AgentListPage() {
  const { t } = useTranslation()
  const connection = useServerConnection()
  const agents = useQuery(agentCatalogOptions(connection))
  const path = getSettingsPath(connection.getServerID(), "agents")
  return (
    <SettingsLayout section="agents">
      <div className="settings-groups">
        <QueryState query={agents} shouldShowError={shouldShowLoadError}>
          {(data) => (
            <SettingsSection>
              {data.agents.map((agent) => (
                <SettingsRow
                  key={agent.name}
                  title={agent.name}
                  description={agent.description}
                  trailing={
                    agent.type === "native"
                      ? t("settings.agents.native")
                      : agent.type === "acp"
                        ? t("settings.agents.external")
                        : agent.type
                  }
                  open={{ to: agentEditPath(path, agent.name) }}
                />
              ))}
              <SettingsRow
                title={t("settings.add")}
                open={{ to: path + "/new" }}
              />
            </SettingsSection>
          )}
        </QueryState>
      </div>
    </SettingsLayout>
  )
}

export function AgentCreatePage() {
  return <AgentSettingsPage />
}

export function AgentEditPage() {
  const [search] = useSearchParams()
  const name = search.get("name") ?? ""
  return <AgentSettingsPage key={name} name={name} />
}

function AgentSettingsPage({ name }: { name?: string }) {
  const connection = useServerConnection()
  const path = getSettingsPath(connection.getServerID(), "agents")
  const agents = useQuery({
    ...agentCatalogOptions(connection),
    enabled: name === undefined,
  })
  const definition = useQuery({
    ...agentDefinitionOptions(connection, name ?? ""),
    enabled: name !== undefined,
  })
  return (
    <>
      {name === undefined ? (
        <QueryState query={agents} shouldShowError={shouldShowLoadError}>
          {(data) => (
            <AgentEditor
              path={path}
              saved={{ name: "", type: "native" }}
              creating
              existingAgentNames={data.agents.map((agent) => agent.name)}
            />
          )}
        </QueryState>
      ) : (
        <QueryState query={definition} shouldShowError={shouldShowLoadError}>
          {(saved) => (
            <AgentEditor path={path} saved={saved} creating={false} />
          )}
        </QueryState>
      )}
    </>
  )
}

const agentDraftRules = {
  readDraft: toAgentDraft,
  isSameDraft: isSameAgentDraft,
}

function AgentEditor({
  saved,
  creating,
  path,
  existingAgentNames = [],
}: {
  saved: AgentConfig
  creating: boolean
  path: string
  existingAgentNames?: string[]
}) {
  const { t } = useTranslation()
  const connection = useServerConnection()
  const connected = useStore(connection.$state) === "connected"
  const navigate = useNavigate()
  const notifyIfUnmounted = useNotifyIfUnmounted(t)
  const save = useMutation({
    ...setAgentOptions(connection, async (definition, client) => {
      if (creating) return definition
      const latest = await client.fetchQuery(
        agentDefinitionOptions(connection, saved.name)
      )
      edit.checkLatest(latest)
      return mergeAgentSettings(latest, definition)
    }),
    onError: (error) => {
      if (!(error instanceof StaleSettingsDraftError)) notifyIfUnmounted(error)
    },
  })
  const remove = useMutation(deleteAgentOptions(connection))
  const presets = useQuery({
    ...agentPresetCatalogOptions(connection),
    enabled: creating,
  })
  const [presetName, setPresetName] = useState("")
  const edit = useDraftBaseline({
    saved,
    pending: save.isPending,
    rules: agentDraftRules,
  })
  const {
    draft: { config: draft, env },
    dirty,
  } = edit
  const [deleting, setDeleting] = useState(false)
  const [createdName, setCreatedName] = useState("")
  const [savedStatus, setSavedStatus] = useState("")
  const invalidSelection =
    draft.tools?.length === 0 || draft.skills?.length === 0
  const location = useLocation()
  const root = getSettingsEditorRoot(location.pathname)!
  const subpage = location.pathname.slice(root.length + 1)
  const subpagePath = (page = "") =>
    root +
    (page ? "/" + page : "") +
    (creating ? "" : "?" + new URLSearchParams({ name: saved.name }))
  const models = useQuery(modelListOptions(connection, ""))
  const skills = useQuery({
    ...skillListOptions(
      connection,
      { agentName: "default", executorSettings: {} },
      true
    ),
    enabled: subpage === "skills",
  })
  const type = draft.type ?? "native"
  const external = type !== "native"
  const canWrite =
    connected && !createdName && !save.isPending && !remove.isPending
  const name = draft.name.trim()
  const duplicateName =
    creating &&
    (save.isIdle || save.isError) &&
    existingAgentNames.includes(name)
  const environment = Object.fromEntries(
    env.map(({ name, value }) => [name.trim(), value]).filter(([name]) => name)
  )
  function change(patch: Partial<AgentConfig>) {
    if (!canWrite) return
    setSavedStatus("")
    edit.setDraft((previous) => ({
      ...previous,
      config: { ...previous.config, ...patch },
    }))
  }
  function changeACP(patch: Partial<NonNullable<AgentConfig["acp"]>>) {
    change({ acp: { command: "", ...draft.acp, ...patch } })
  }
  const presetOptions = (presets.data?.presets ?? []).map((preset) => ({
    value: preset.name,
    label: preset.display_name,
  }))
  function choosePreset(name: string) {
    setPresetName(name)
    const preset = presets.data?.presets.find((preset) => preset.name === name)
    if (!preset) return
    change({
      name: getAgentPresetName(name, existingAgentNames),
      type: "acp",
      description: preset.description,
      acp: {
        command: preset.command,
        args: preset.args,
        env: preset.env,
        ephemeral_param_overwrite: preset.ephemeral_param_overwrite,
      },
    })
    edit.setDraft((previous) => ({
      ...previous,
      env: agentEnvRows(preset.env),
    }))
  }
  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!canWrite || duplicateName || edit.stale || invalidSelection) return
    if (!name || (type === "acp" && !draft.acp?.command.trim())) {
      if (subpage) void navigate(subpagePath())
      return
    }
    const next: AgentConfig = {
      ...draft,
      name,
      type,
    }
    if (type === "acp") {
      next.acp = {
        ...draft.acp,
        command: draft.acp?.command.trim() ?? "",
        args: draft.acp?.args,
        env: environment,
      }
      delete next.model
      delete next.compact_model
      delete next.instructions
      delete next.root_instructions
      delete next.max_steps
      if (creating) delete next.code_mode
    } else if (!external) {
      delete next.acp
    }
    save.mutate(next, {
      onSuccess: (result) => {
        edit.commit(next)
        if (creating) {
          notifyDefinitionsUpdated(t("settings.agents.saved"), result, t)
          setCreatedName(next.name)
        } else setSavedStatus(t("settings.saved"))
      },
    })
  }

  const visibilityLabels = {
    tools: t("settings.agents.tools"),
    skills: t("settings.agents.skills"),
    environment: t("settings.agents.env"),
    mcp: "MCP",
  }
  const subpageTitle =
    visibilityLabels[subpage as keyof typeof visibilityLabels]
  const title = saved.name || t("settings.agents.add")
  const parents = [
    { label: t("settings.title") },
    { label: t("settings.sections.agents"), to: path },
    ...(subpageTitle ? [{ label: title, to: subpagePath() }] : []),
  ]
  const modelChoices = [
    { value: null, label: t("settings.agents.clearModel") },
    ...(models.data?.models ?? []).flatMap((model) =>
      model
        ? [
            {
              value: formatModelRef(model.ref),
              label: formatModelRef(model.ref),
            },
          ]
        : []
    ),
  ]
  const choicesLabel = (values?: string[], allowEmpty = false) =>
    values === undefined
      ? t("settings.all")
      : values.length
        ? t("settings.itemCount", { count: values.length })
        : t(
            allowEmpty
              ? "settings.agents.mcpNone"
              : "settings.agents.noneSelected"
          )
  const toolNames = [
    "read_file",
    "edit_file",
    "write_file",
    "apply_patch",
    "glob",
    "grep",
    "bash",
    "read_command_output",
    "write_stdin",
    "stop_command",
    "list_commands",
  ]
  const [addedNames, setAddedNames] = useState<{
    skills?: string[]
    mcp_servers?: string[]
  }>({})
  const selection =
    subpage === "tools" ? "tools" : subpage === "mcp" ? "mcp_servers" : "skills"
  const available =
    selection === "tools"
      ? toolNames
      : selection === "skills"
        ? skills.data?.map((skill) => skill.name)
        : undefined
  function revert() {
    edit.revert()
    setAddedNames({})
    setPresetName("")
    save.reset()
  }
  if (subpage === "environment" && type !== "acp")
    return <Navigate to={subpagePath()} replace />
  return (
    <PageLayout title={subpageTitle || title} parents={parents} compactTopBar>
      <UnsavedChangesGuard
        dirty={dirty && !createdName}
        isLeaving={(next) =>
          getSettingsEditorRoot(next.pathname) !== root ||
          (!creating &&
            new URLSearchParams(next.search).get("name") !== saved.name)
        }
      />
      {createdName && (
        <Navigate to={agentEditPath(path, createdName)} replace />
      )}
      <SettingsDraftActions
        dirty={dirty}
        saving={save.isPending}
        saveDisabled={!canWrite || edit.stale || invalidSelection}
        saveLabel={t("settings.save")}
        form="agent-editor"
        onRevert={revert}
        status={dirty ? undefined : savedStatus}
      />
      <form id="agent-editor" className="settings-groups" onSubmit={submit}>
        {save.isError && !(save.error instanceof StaleSettingsDraftError) && (
          <RequestError error={save.error} />
        )}
        <SettingsStaleDraftNotice stale={edit.stale} />
        <fieldset disabled={!canWrite} className="contents">
          {!subpage && (
            <>
              {creating && (
                <SettingsSection
                  footer={
                    presets.error && shouldShowLoadError(presets.error) ? (
                      <RequestError
                        error={presets.error}
                        onRetry={() => void presets.refetch()}
                      />
                    ) : undefined
                  }
                >
                  <SettingsRow
                    title={t("settings.agents.preset")}
                    select={{
                      value: presetName || null,
                      placeholder: t("settings.agents.presetPlaceholder"),
                      choices: presetOptions,
                      onValueChange: (value) => {
                        if (value) choosePreset(value)
                      },
                    }}
                    disabled={!presetOptions.length}
                  />
                  <SettingsRow
                    title={t("settings.agents.type")}
                    select={{
                      value: type,
                      choices: [
                        { value: "native", label: t("settings.agents.native") },
                        { value: "acp", label: t("settings.agents.external") },
                      ],
                      onValueChange: (value) => {
                        if (value === "native" || value === "acp")
                          change({ type: value })
                      },
                    }}
                  />
                  <SettingsRow
                    title={t("settings.agents.name")}
                    error={
                      duplicateName
                        ? t("settings.agents.nameDuplicate", { name })
                        : undefined
                    }
                    input={{
                      value: draft.name,
                      required: true,
                      onChange: (e) => change({ name: e.target.value }),
                    }}
                  />
                </SettingsSection>
              )}
              <SettingsSection title={t("settings.providerEditor.basic")}>
                <SettingsRow
                  title={t("settings.agents.description")}
                  input={{
                    value: draft.description ?? "",
                    onChange: (e) => change({ description: e.target.value }),
                  }}
                />
              </SettingsSection>
              {!external && (
                <>
                  <SettingsSection
                    title={t("settings.providerEditor.models")}
                    footer={
                      models.error && shouldShowLoadError(models.error) ? (
                        <RequestError
                          error={models.error}
                          onRetry={() => void models.refetch()}
                        />
                      ) : undefined
                    }
                  >
                    {(
                      [
                        ["model", "settings.agents.model"],
                        ["compact_model", "settings.agents.compactModel"],
                      ] as const
                    ).map(([field, key]) => {
                      const value = draft[field]
                        ? `${draft[field].provider}/${draft[field].model || "default"}`
                        : null
                      return (
                        <SettingsRow
                          key={field}
                          title={t(key)}
                          select={{
                            value,
                            choices:
                              value &&
                              !modelChoices.some(
                                (choice) => choice.value === value
                              )
                                ? [...modelChoices, { value, label: value }]
                                : modelChoices,
                            onValueChange: (model) => {
                              const separator = model?.indexOf("/") ?? -1
                              change({
                                [field]:
                                  model && separator >= 0
                                    ? {
                                        provider: model.slice(0, separator),
                                        model: model.slice(separator + 1),
                                      }
                                    : undefined,
                              })
                            },
                          }}
                        />
                      )
                    })}
                    <SettingsRow
                      title={t("settings.agents.maxSteps")}
                      input={{
                        type: "number",
                        min: 0,
                        value: draft.max_steps ?? "",
                        placeholder: t("settings.agents.stepsUnlimited"),
                        onChange: (e) =>
                          change({
                            max_steps: e.target.value
                              ? e.target.valueAsNumber
                              : undefined,
                          }),
                      }}
                    />
                  </SettingsSection>
                  <SettingsSection title={t("settings.agents.instructions")}>
                    <SettingsRow
                      textarea={{
                        "aria-label": t("settings.agents.instructions"),
                        rows: 5,
                        value: draft.instructions ?? "",
                        onChange: (e) =>
                          change({ instructions: e.target.value }),
                      }}
                    />
                  </SettingsSection>
                  <SettingsSection
                    title={t("settings.agents.rootInstructions")}
                    footer={t("settings.agents.rootInstructionsHint")}
                  >
                    <SettingsRow
                      textarea={{
                        "aria-label": t("settings.agents.rootInstructions"),
                        rows: 5,
                        value: draft.root_instructions ?? "",
                        onChange: (e) =>
                          change({ root_instructions: e.target.value }),
                      }}
                    />
                  </SettingsSection>
                </>
              )}
              {type === "acp" && (
                <SettingsSection title={t("settings.agents.startup")}>
                  <SettingsRow
                    title={t("settings.agents.command")}
                    input={{
                      value: draft.acp?.command ?? "",
                      required: true,
                      onChange: (e) => changeACP({ command: e.target.value }),
                    }}
                  />
                  <SettingsRow
                    title={t("settings.agents.args")}
                    textarea={{
                      rows: 4,
                      value: draft.acp?.args?.join("\n") ?? "",
                      onChange: (e) =>
                        changeACP({
                          args: e.target.value
                            ? e.target.value.split("\n")
                            : undefined,
                        }),
                    }}
                  />
                  <SettingsRow
                    title={visibilityLabels.environment}
                    open={{ to: subpagePath("environment") }}
                    trailing={t("settings.itemCount", {
                      count: Object.keys(environment).length,
                    })}
                  />
                </SettingsSection>
              )}
              <SettingsSection
                title={t(
                  external
                    ? "settings.agents.externalCapabilities"
                    : "settings.agents.capabilities"
                )}
                footer={
                  external ? t("settings.agents.externalHint") : undefined
                }
              >
                {!external && (
                  <SettingsRow
                    title="Code Mode"
                    description={t("settings.agents.codeModeDescription")}
                    disabled={!canWrite}
                    check={{
                      checked: draft.code_mode ?? true,
                      onCheckedChange: (checked) =>
                        change({
                          code_mode:
                            checked && saved.code_mode === undefined
                              ? undefined
                              : checked,
                        }),
                    }}
                  />
                )}
                <SettingsRow
                  title={visibilityLabels.tools}
                  trailing={choicesLabel(draft.tools)}
                  open={{ to: subpagePath("tools") }}
                />
                <SettingsRow
                  title={visibilityLabels.skills}
                  trailing={choicesLabel(draft.skills)}
                  open={{ to: subpagePath("skills") }}
                />
                <SettingsRow
                  title={visibilityLabels.mcp}
                  trailing={choicesLabel(draft.mcp_servers, true)}
                  open={{ to: subpagePath("mcp") }}
                />
              </SettingsSection>
              {!creating && saved.name !== "default" && (
                <SettingsSection
                  footer={
                    dirty
                      ? t("settings.providerEditor.dirtyActions")
                      : undefined
                  }
                >
                  <SettingsRow
                    title={t("settings.agents.delete")}
                    disabled={!canWrite || dirty}
                    action={{
                      danger: true,
                      onClick: () => {
                        remove.reset()
                        setDeleting(true)
                      },
                    }}
                  />
                </SettingsSection>
              )}
            </>
          )}
          {(subpage === "tools" ||
            subpage === "skills" ||
            subpage === "mcp") && (
            <AgentSelectionPage
              key={selection}
              selection={selection}
              selected={draft[selection]}
              available={available}
              configured={[
                ...(edit.baseline[selection] ?? []),
                ...(selection === "tools" ? [] : (addedNames[selection] ?? [])),
              ]}
              onAdd={
                selection === "tools"
                  ? undefined
                  : (name) =>
                      setAddedNames((previous) => ({
                        ...previous,
                        [selection]: [...(previous[selection] ?? []), name],
                      }))
              }
              onChange={(next) => change({ [selection]: next })}
              loadError={
                subpage === "skills" &&
                skills.error &&
                shouldShowLoadError(skills.error) ? (
                  <RequestError
                    error={skills.error}
                    onRetry={() => void skills.refetch()}
                  />
                ) : undefined
              }
              disabled={!canWrite}
            />
          )}
          {subpage === "environment" && (
            <SettingsSection>
              <KeyValueRows
                rows={env}
                onChange={(rows) => {
                  if (!canWrite) return
                  edit.setDraft((previous) => ({ ...previous, env: rows }))
                  setSavedStatus("")
                }}
                nameLabel={t("settings.providerEditor.headerName")}
                valueLabel={t("settings.providerEditor.headerValue")}
                addLabel={t("settings.agents.addEnv")}
                removeLabel={t("settings.agents.removeEnv")}
              />
            </SettingsSection>
          )}
        </fieldset>
      </form>
      <ConfigurationChangeDialog
        open={deleting}
        onOpenChange={setDeleting}
        title={t("settings.agents.confirmDelete", { name: saved.name })}
        description={t("settings.agents.deleteWarning")}
        preview={remove.isError && <RequestError error={remove.error} />}
        confirmLabel={t("settings.agents.delete")}
        destructive
        pending={remove.isPending}
        confirmDisabled={!connected}
        onConfirm={() =>
          remove.mutate(saved.name, {
            onSuccess: (result) => {
              notifyDefinitionsUpdated(t("settings.agents.deleted"), result, t)
              void navigate(path, { replace: true })
            },
          })
        }
      />
    </PageLayout>
  )
}

// 工具、Skill 和 MCP 共用全选、半选及自定义名称行。
function AgentSelectionPage({
  selection,
  selected,
  available,
  configured,
  onChange,
  onAdd,
  loadError,
  disabled,
}: {
  selection: "tools" | "skills" | "mcp_servers"
  selected?: string[]
  available?: string[]
  configured: string[]
  onAdd?: (name: string) => void
  onChange(values: string[] | undefined): void
  loadError?: React.ReactNode
  disabled: boolean
}) {
  const { t } = useTranslation()
  const [name, setName] = useState("")
  const choices = [
    ...new Set([...(available ?? []), ...configured, ...(selected ?? [])]),
  ]
  const allowEmpty = selection === "mcp_servers"
  const all = selected === undefined
  function toggle(item: string, checked: boolean) {
    const values = selected ?? choices
    const next = checked
      ? [...new Set([...values, item])]
      : values.filter((value) => value !== item)
    // 没有完整目录时，「全部」只能由用户直接选中。
    onChange(
      selection === "tools" && next.length === choices.length ? undefined : next
    )
  }
  return (
    <SettingsSection
      footer={
        <>
          {selected?.length === 0 && (
            <p>
              {t(
                allowEmpty
                  ? "settings.agents.mcpDisabledHint"
                  : "settings.agents.pickAtLeastOne"
              )}
            </p>
          )}
          {loadError}
        </>
      }
    >
      <SettingsRow
        title={t("settings.all")}
        disabled={disabled}
        check={{
          checked: all,
          indeterminate: !!selected?.length,
          onCheckedChange: () => onChange(all ? [] : undefined),
        }}
      />
      {choices.map((item) => (
        <SettingsRow
          key={item}
          title={item}
          disabled={disabled}
          check={{
            checked: all || !!selected?.includes(item),
            onCheckedChange: (checked) => toggle(item, checked),
          }}
        />
      ))}
      {selection !== "tools" && (
        <SettingsRow
          title={t(
            allowEmpty ? "settings.agents.mcpName" : "settings.agents.skillName"
          )}
          disabled={disabled}
          input={{ value: name, onChange: (e) => setName(e.target.value) }}
          trailing={
            <SettingsAddButton
              disabled={
                disabled || !name.trim() || choices.includes(name.trim())
              }
              onClick={() => {
                onAdd?.(name.trim())
                onChange([...(selected ?? choices), name.trim()])
                setName("")
              }}
            />
          }
        />
      )}
    </SettingsSection>
  )
}
