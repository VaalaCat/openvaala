import { useDraftBaseline } from "@/hooks/use-draft-baseline"
import {
  draftBaselineRules,
  StaleSettingsDraftError,
} from "@/lib/draft-baseline"
import { useEffect, useMemo, useState, type FormEvent } from "react"
import type { TFunction } from "i18next"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { useStore } from "@nanostores/react"
import { CheckIcon } from "lucide-react"
import { useTranslation } from "react-i18next"
import {
  Link,
  Navigate,
  useMatch,
  useLocation,
  useNavigate,
  useSearchParams,
} from "react-router"
import { ConfigurationChangeDialog } from "@/components/base/configuration-change-dialog"
import { CopyButton } from "@/components/base/copy-button"
import { DetailPageState } from "@/components/base/detail-page-state"
import { NavigationButton } from "@/components/base/navigation-button"
import { PageLayout } from "@/components/base/page-layout"
import { QueryState } from "@/components/base/query-state"
import { RequestError } from "@/components/base/request-error"
import { UnsavedChangesGuard } from "@/components/base/unsaved-changes-guard"
import { EnvdStatusLabel } from "@/components/settings/envd-status-label"
import {
  SettingsDraftActions,
  SettingsLayout,
  SettingsStaleDraftNotice,
} from "@/components/settings/settings-layout"
import { SettingsRow } from "@/components/settings/settings-row"
import { SettingsSection } from "@/components/settings/settings-section"
import { useServerConnection } from "@/components/server-connection-provider"
import { DropdownMenuItem } from "@/components/ui/dropdown-menu"
import { $servers, getServerDisplay } from "@/lib/api/servers"
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group"
import type {
  DesktopConfig,
  EnvdEnvironment,
  ExecutorCapability,
  ExecutorConfig,
  ExecutorDetails,
} from "@/lib/api/protocol.gen"
import {
  notifyDefinitionsUpdated,
  notifyFailure,
  useNotifyIfUnmounted,
} from "@/lib/notify"
import {
  $appState,
  getThisComputer,
  connectThisComputer,
  disconnectThisComputer,
  setThisComputerAutoStart,
} from "@/lib/api/app-bridge"
import {
  getExecutorCommandsPath,
  getExecutorCreatePath,
  getExecutorEditPath,
  getSettingsPath,
  getSettingsEditorRoot,
} from "@/lib/paths"
import {
  deleteExecutorOptions,
  executorConfigListOptions,
  executorConnectCommandsOptions,
  executorListOptions,
  setExecutorOptions,
  setLocalDesktopOptions,
  sshConfigHostsOptions,
  testSSHExecutorOptions,
} from "@/lib/query/executor"
import {
  buildExecutorConfig,
  desktopConfig,
  envdCapabilities,
  toEnvdExecutorDraft,
  toSSHExecutorDraft,
  type EnvdExecutorDraft,
  type SSHExecutorDraft,
} from "./executor-form"
import { shouldShowLoadError } from "@/lib/rpc-error"
import { invalidateForNotification } from "@/lib/query/invalidation"

const builtinExecutorIDs = ["local", "openvaala", "memory"]
const executorIDPattern = /^[A-Za-z0-9._-]+$/
const envdEnvironments: readonly EnvdEnvironment[] = [
  "linux",
  "mac",
  "windows",
  "docker",
  "go",
  "openvaala",
]
type ExecutorListRow = Pick<
  ExecutorDetails,
  "id" | "kind" | "description" | "workspace_directory" | "status"
>

// 分组展示本机连接、可编辑的机器和内置执行器。
export function ExecutorSettingsPage() {
  const { t } = useTranslation()
  const connection = useServerConnection()
  const serverID = connection.getServerID()
  const connected = useStore(connection.$state) === "connected"
  const { profileID, computer } = useThisComputer()
  const servers = useStore($servers)
  const serverName = getServerDisplay(
    servers.find((server) => server.url === connection.entry.url) ??
      connection.entry
  ).name
  const executors = useQuery(executorListOptions(connection))
  const configurations = useQuery(executorConfigListOptions(connection))
  const configByID = new Map(
    configurations.data?.executors.map((config) => [config.id, config])
  )
  const executorsByID = new Map<string, ExecutorListRow>(
    executors.data?.executors.map((executor) => [executor.id, executor])
  )
  for (const config of configByID.values()) {
    if (!executorsByID.has(config.id)) executorsByID.set(config.id, config)
  }
  const computerState = computer.data
  const computerID =
    computerState?.available && configByID.has(computerState.executorID ?? "")
      ? computerState.executorID
      : undefined
  const computerExecutor = computerID
    ? executorsByID.get(computerID)
    : undefined
  const machineRows = [...executorsByID.values()].filter(
    ({ id }) => id !== computerID && isEditableExecutor(configByID.get(id))
  )
  const builtinRows = [...executorsByID.values()].filter(
    ({ id }) => id !== computerID && !isEditableExecutor(configByID.get(id))
  )
  builtinRows.sort(
    (a, b) =>
      (builtinExecutorIDs.indexOf(a.id) + 1 || Infinity) -
      (builtinExecutorIDs.indexOf(b.id) + 1 || Infinity)
  )
  useEnvdStatus(
    [...executorsByID.values()]
      .filter(({ kind }) => kind === "envd")
      .map(({ id }) => id)
  )
  const setExecutor = useMutation(setExecutorOptions(connection))
  const computerAction = useMutation({
    mutationFn: async (
      change: { enabled: boolean } | { autoStart: boolean }
    ) => {
      // 1. 立即切换自动连接或断开现有连接。
      if ("autoStart" in change) {
        await setThisComputerAutoStart(change.autoStart)
        return
      }
      if (!change.enabled) {
        await disconnectThisComputer(profileID)
        return
      }
      // 2. 第一次启用时先在服务器上新增机器。
      let id = computerID
      if (!id && computerState?.defaultID) {
        id = computerState.defaultID
        for (
          let i = 2;
          executorsByID.has(id) || builtinExecutorIDs.includes(id);
          i++
        ) {
          id = `${computerState.defaultID}-${i}`
        }
        await setExecutor.mutateAsync({
          id,
          kind: "envd",
          description: computerState.description,
        })
      }
      if (id) await connectThisComputer(profileID, id)
    },
    onSuccess: () => computer.refetch(),
    onError: (error) => notifyFailure(error, t),
  })
  const renderExecutor = (executor: ExecutorListRow, showStatus: boolean) => (
    <SettingsRow
      key={executor.id}
      title={executor.id}
      description={
        executor.description ||
        configByID.get(executor.id)?.ssh?.address ||
        executor.workspace_directory
      }
      open={{ to: getExecutorEditPath(serverID, executor.id) }}
      trailing={
        showStatus &&
        (executor.kind === "envd" ? (
          <EnvdStatusLabel status={executor.status} className="text-ui" />
        ) : (
          "SSH"
        ))
      }
    />
  )
  return (
    <SettingsLayout section="executors">
      <div className="settings-groups">
        {computer.isError && (
          <RequestError
            error={computer.error}
            onRetry={() => void computer.refetch()}
          />
        )}
        {computerState?.available && (
          <SettingsSection title={t("settings.executors.thisComputer")}>
            {computerExecutor && renderExecutor(computerExecutor, true)}
            <SettingsRow
              title={t("settings.executors.allowRemoteUse")}
              description={t("settings.executors.allowRemoteUseHint", {
                server: serverName,
              })}
              disabled={
                !connected || !configurations.data || computerAction.isPending
              }
              switch={{
                checked: !!computerID && computerState.enabled,
                onCheckedChange: (enabled) =>
                  computerAction.mutate({ enabled }),
              }}
            />
            {computerID && (
              <SettingsRow
                title={t("settings.executors.startAtLogin")}
                description={t("settings.executors.startAtLoginHint")}
                disabled={computerAction.isPending}
                switch={{
                  checked: computerState.autoStart,
                  onCheckedChange: (autoStart) =>
                    computerAction.mutate({ autoStart }),
                }}
              />
            )}
          </SettingsSection>
        )}
        <QueryState
          query={configurations}
          shouldShowError={shouldShowLoadError}
        >
          {() => (
            <QueryState query={executors} shouldShowError={shouldShowLoadError}>
              {() => (
                <>
                  <SettingsSection title={t("settings.executors.machines")}>
                    {machineRows.map((executor) =>
                      renderExecutor(executor, true)
                    )}
                    <SettingsRow
                      title={t("settings.executors.add")}
                      menu={
                        <>
                          <DropdownMenuItem
                            render={
                              <NavigationButton
                                to={getExecutorCreatePath(serverID)}
                              />
                            }
                          >
                            {t("settings.executors.connectSSH")}
                          </DropdownMenuItem>
                          <DropdownMenuItem
                            render={
                              <NavigationButton
                                to={
                                  getExecutorCreatePath(serverID) + "?kind=envd"
                                }
                              />
                            }
                          >
                            {t("settings.executors.connectOther")}
                          </DropdownMenuItem>
                        </>
                      }
                    />
                  </SettingsSection>
                  {builtinRows.length > 0 && (
                    <SettingsSection
                      title={t("settings.executors.builtinBadge")}
                    >
                      {builtinRows.map((executor) =>
                        renderExecutor(executor, false)
                      )}
                    </SettingsSection>
                  )}
                </>
              )}
            </QueryState>
          )}
        </QueryState>
      </div>
    </SettingsLayout>
  )
}

// 在已读取的配置列表中判断哪些机器可在网页修改？
function isEditableExecutor(config?: ExecutorConfig) {
  return config?.kind === "envd" || config?.kind === "ssh"
}

// 按新增类型填写机器配置。
export function ExecutorCreatePage() {
  const { t } = useTranslation()
  const connection = useServerConnection()
  const listPath = getSettingsPath(connection.getServerID(), "executors")
  const parents = [
    { label: t("settings.title") },
    { label: t("settings.sections.executors"), to: listPath },
  ]
  const configs = useQuery(executorConfigListOptions(connection))
  const [search] = useSearchParams()
  const envd = search.get("kind") === "envd"
  return (
    <PageLayout
      compactTopBar
      title={
        envd
          ? t("settings.executors.connectOther")
          : t("settings.executors.createTitle")
      }
      parents={parents}
    >
      <QueryState query={configs} shouldShowError={shouldShowLoadError}>
        {({ executors }) => {
          const existingIDs = executors.map((executor) => executor.id)
          return envd ? (
            <EnvdExecutorEditor existingIDs={existingIDs} />
          ) : (
            <SSHExecutorEditor existingIDs={existingIDs} />
          )
        }}
      </QueryState>
    </PageLayout>
  )
}

// 从已加载的定义打开编辑页、连接命令页或只读页。
export function ExecutorEditPage() {
  const { t } = useTranslation()
  const connection = useServerConnection()
  const serverID = connection.getServerID()
  const [searchParams] = useSearchParams()
  const id = searchParams.get("id") ?? ""
  const commands = !!useMatch("/s/:serverID/settings/executors/edit/commands")
  const listPath = getSettingsPath(serverID, "executors")
  const parents = [
    { label: t("settings.title") },
    { label: t("settings.sections.executors"), to: listPath },
    ...(commands ? [{ label: id, to: getExecutorEditPath(serverID, id) }] : []),
  ]
  const configs = useQuery(executorConfigListOptions(connection))
  const executors = useQuery(executorListOptions(connection))
  const configuration = configs.data?.executors.find(
    (executor) => executor.id === id
  )
  const executor = executors.data?.executors.find(
    (executor) => executor.id === id
  )
  const envd = configuration?.kind === "envd"
  useEnvdStatus(envd ? [id] : [])
  const title = commands
    ? t("settings.executors.commands")
    : id || t("settings.sections.executors")
  const connectionStatus = executor?.status
  const status = useMemo(
    () => (envd ? <EnvdStatusLabel status={connectionStatus} /> : undefined),
    [envd, connectionStatus]
  )
  const detail = commands
    ? configuration?.kind === "envd"
      ? configuration
      : undefined
    : (configuration ?? (configs.data ? executor : undefined))

  if (id === "local" && !commands) {
    return (
      <PageLayout title={title} parents={parents} compactTopBar>
        <QueryState query={configs} shouldShowError={shouldShowLoadError}>
          {({ local_desktop }) => <LocalDesktopEditor saved={local_desktop} />}
        </QueryState>
      </PageLayout>
    )
  }
  return (
    <DetailPageState
      shouldShowError={shouldShowLoadError}
      id={id}
      title={title}
      entity={t("settings.sections.executors")}
      parents={parents}
      notFoundReturn={{
        to: listPath,
        label: t("settings.executors.backToList"),
      }}
      missingIdText={t("settings.executors.missingID")}
      query={{
        data: detail,
        error: configs.error ?? executors.error,
        refetch: () => {
          void configs.refetch()
          void executors.refetch()
        },
      }}
      notFound={!!configs.data && (commands || !!executors.data) && !detail}
    >
      {(details) => (
        <PageLayout
          title={title}
          parents={parents}
          titleStatus={status}
          compactTopBar
        >
          {configuration?.kind === "envd" ? (
            <EnvdExecutorEditor
              key={id}
              saved={configuration}
              commands={commands}
              existingIDs={[]}
            />
          ) : configuration?.kind === "ssh" ? (
            <SSHExecutorEditor
              key={id}
              saved={configuration}
              existingIDs={[]}
            />
          ) : (
            <div className="settings-groups">
              <SettingsSection title={t("settings.executors.basic")}>
                <SettingsRow
                  title={t("settings.executors.descriptionLabel")}
                  description={details.description || "—"}
                />
                <SettingsRow
                  title={t("settings.executors.workspaceDirectoryLabel")}
                  trailing={details.workspace_directory || "—"}
                />
              </SettingsSection>
              <SettingsSection title={t("settings.executors.rawData")}>
                <SettingsRow
                  body={
                    <pre className="overflow-x-auto text-code">
                      {JSON.stringify(details, null, 2)}
                    </pre>
                  }
                />
              </SettingsSection>
            </div>
          )}
        </PageLayout>
      )}
    </DetailPageState>
  )
}
// 在设置页订阅机器状态；首次订阅的应答用于补齐换页期间的更新。
function useEnvdStatus(ids: string[]) {
  const connection = useServerConnection()
  const queryClient = useQueryClient()
  const connected = useStore(connection.$state) === "connected"
  const key = ids.join("\n")
  useEffect(() => {
    if (!key || !connected) return
    let disposed = false
    const executorIDs = key.split("\n")
    const refresh = () =>
      invalidateForNotification(
        queryClient,
        connection.getServerID(),
        "executor/statusUpdated"
      )
    const stop = connection.listenServer(({ method }) => {
      if (method === "executor/statusUpdated") refresh()
    })
    for (const id of executorIDs) {
      void connection.call("executor/subscribe", { executor_id: id }).then(
        ({ status }) => {
          const list = queryClient.getQueryData(
            executorListOptions(connection).queryKey
          )
          if (
            !disposed &&
            status !== list?.executors.find((e) => e.id === id)?.status
          )
            refresh()
        },
        () => {}
      )
    }
    return () => {
      disposed = true
      stop()
      for (const id of executorIDs)
        void connection
          .call("executor/unsubscribe", { executor_id: id })
          .catch(() => {})
    }
  }, [connected, connection, key, queryClient])
}

// 普通浏览器与手机端没有本机接入入口。
function useThisComputer() {
  const serverID = useServerConnection().getServerID()
  const app = useStore($appState)
  const profileID = app?.activeServerId ?? ""
  const computer = useQuery({
    queryKey: [serverID, "appThisComputer", profileID],
    queryFn: async () => (await getThisComputer(profileID)) ?? null,
    enabled:
      app?.platform === "desktop" &&
      app.servers.some((s) => s.id === profileID && !s.isLocal),
  })
  return { profileID, computer }
}

const envdDraftRules = draftBaselineRules(toEnvdExecutorDraft)
const sshDraftRules = draftBaselineRules(toSSHExecutorDraft)
const desktopDraftRules = draftBaselineRules(
  (saved: DesktopConfig | undefined | null) => ({
    address: saved?.vnc_address ?? "",
    password: saved?.vnc_password ?? "",
  })
)

// 编辑反向连接的草稿；首次保存后打开安装和连接命令。
function EnvdExecutorEditor({
  saved,
  existingIDs,
  commands,
}: {
  saved?: ExecutorConfig
  existingIDs: string[]
  commands?: boolean
}) {
  const { t } = useTranslation()
  const connection = useServerConnection()
  const serverID = connection.getServerID()
  const navigate = useNavigate()
  const connected = useStore(connection.$state) === "connected"
  const { pathname } = useLocation()
  const root = getSettingsEditorRoot(pathname)
  const notifyIfUnmounted = useNotifyIfUnmounted(t)
  const save = useMutation({
    ...setExecutorOptions(
      connection,
      async (config, client): Promise<ExecutorConfig> => {
        if (!saved) return config
        const latest = (
          await client.fetchQuery(executorConfigListOptions(connection))
        ).executors.find(({ id }) => id === saved.id)
        edit.checkLatest(latest)
        return buildExecutorConfig("envd", draft, latest)
      }
    ),
    onError: (error) => {
      if (!(error instanceof StaleSettingsDraftError)) notifyIfUnmounted(error)
    },
  })
  const edit = useDraftBaseline({
    saved,
    pending: save.isPending,
    rules: envdDraftRules,
  })
  const { draft, dirty } = edit
  const idError = saved
    ? undefined
    : getExecutorIDError(draft.id, existingIDs, t)
  const canSave =
    connected &&
    dirty &&
    !edit.stale &&
    !!draft.id.trim() &&
    !idError &&
    !save.isPending
  const shells = saved?.envd?.machine?.shells ?? []
  const capabilities = draft.capabilities
  const allowCommands = capabilities.includes("command")
  const allowDesktop = capabilities.includes("desktop")
  const created = !saved && save.isSuccess ? save.variables.id : undefined
  const savedReceipt = !dirty && !created ? save.data : undefined

  useEffect(() => {
    if (!created) return
    void (async () => {
      await navigate(getExecutorEditPath(serverID, created), { replace: true })
      await navigate(getExecutorCommandsPath(serverID, created))
    })()
  }, [created, navigate, serverID])

  const labels: Record<ExecutorCapability, string> = {
    file: t("settings.executors.allowFile"),
    command: t("settings.executors.allowCommand"),
    terminal: t("settings.executors.allowTerminal"),
    browser: t("settings.executors.allowBrowser"),
    desktop: t("settings.executors.allowDesktop"),
  }
  function updateDraft(patch: Partial<EnvdExecutorDraft>) {
    if (save.isError || save.isSuccess) save.reset()
    edit.setDraft((prev) => ({ ...prev, ...patch }))
  }
  function handleSubmit(event: FormEvent) {
    event.preventDefault()
    if (!canSave) return
    const config = buildExecutorConfig("envd", draft)
    save.mutate(config, {
      onSuccess: (result) => {
        edit.commit(config)
        if (!saved)
          notifyDefinitionsUpdated(t("settings.executors.saved"), result, t)
      },
    })
  }
  return (
    <>
      <UnsavedChangesGuard
        dirty={dirty && !created}
        isLeaving={
          saved
            ? (next) =>
                getSettingsEditorRoot(next.pathname) !== root ||
                new URLSearchParams(next.search).get("id") !== saved.id
            : undefined
        }
      />
      <SettingsDraftActions
        form="envd-executor-form"
        dirty={dirty}
        saving={save.isPending}
        saveLabel={t("settings.save")}
        saveDisabled={!canSave}
        onRevert={() => {
          edit.revert()
          save.reset()
        }}
        status={savedReceipt ? t("settings.saved") : undefined}
        statusTitle={
          savedReceipt?.pending_conversation_ids.length
            ? t("settings.pendingConversations", {
                count: save.data!.pending_conversation_ids.length,
              })
            : undefined
        }
      />
      <SettingsStaleDraftNotice stale={edit.stale} />
      {save.error && !(save.error instanceof StaleSettingsDraftError) && (
        <RequestError error={save.error} />
      )}
      {commands && saved && <EnvdConnectCommands id={saved.id} />}
      <form
        id="envd-executor-form"
        className={commands ? "hidden" : "settings-groups"}
        onSubmit={handleSubmit}
      >
        <SettingsSection title={t("settings.executors.basic")}>
          {!saved && (
            <SettingsRow
              title={t("settings.executors.idLabel")}
              error={idError}
              disabled={save.isPending}
              input={{
                value: draft.id,
                onChange: (e) => updateDraft({ id: e.target.value }),
              }}
            />
          )}
          <SettingsRow
            title={t("settings.executors.descriptionLabel")}
            disabled={save.isPending}
            input={{
              value: draft.description,
              onChange: (e) => updateDraft({ description: e.target.value }),
            }}
          />
          {saved && (
            <SettingsRow
              title={t("settings.executors.workspaceDirectoryLabel")}
              disabled={save.isPending}
              input={{
                value: draft.workspaceDirectory,
                placeholder: t("settings.executors.homePlaceholder"),
                onChange: (e) =>
                  updateDraft({ workspaceDirectory: e.target.value }),
              }}
            />
          )}
        </SettingsSection>
        {saved && (
          <>
            <SettingsSection
              title={t("settings.executors.permissions")}
              footer={
                (allowCommands || allowDesktop) && (
                  <>
                    {allowCommands && (
                      <p>{t("settings.executors.commandWarning")}</p>
                    )}
                    {allowDesktop && (
                      <p>{t("settings.executors.desktopWarning")}</p>
                    )}
                  </>
                )
              }
            >
              <SettingsRow
                body={
                  <ToggleGroup
                    multiple
                    variant="outline"
                    className="settings-tags"
                    aria-label={t("settings.executors.permissions")}
                    value={capabilities}
                    disabled={save.isPending}
                    onValueChange={(next) => {
                      let values = envdCapabilities.filter((value) =>
                        next.includes(value)
                      )
                      if (
                        capabilities.includes("command") &&
                        !values.includes("command")
                      ) {
                        values = values.filter(
                          (value) => value !== "terminal" && value !== "browser"
                        )
                      }
                      if (
                        !values.includes("command") &&
                        (values.includes("terminal") ||
                          values.includes("browser"))
                      ) {
                        values = [...values, "command"]
                      }
                      updateDraft({ capabilities: values })
                    }}
                  >
                    {envdCapabilities.map((value) => (
                      <ToggleGroupItem key={value} value={value}>
                        <CheckIcon
                          data-icon="inline-start"
                          className={
                            capabilities.includes(value)
                              ? undefined
                              : "invisible"
                          }
                          aria-hidden
                        />
                        {labels[value]}
                      </ToggleGroupItem>
                    ))}
                  </ToggleGroup>
                }
              />
            </SettingsSection>
            <SettingsSection title={t("settings.executors.connection")}>
              <SettingsRow
                title={t("settings.executors.commands")}
                open={{ to: getExecutorCommandsPath(serverID, saved.id) }}
              />
            </SettingsSection>
            <SettingsSection
              title={t("settings.executors.advanced")}
              footer={t("settings.executors.offlineKeepHint")}
            >
              <SettingsRow
                title="Shell"
                disabled={save.isPending}
                select={{
                  value: draft.shell,
                  choices: [
                    {
                      value: "",
                      label: shells[0]
                        ? t("settings.executors.automaticShell", {
                            shell: shells[0],
                          })
                        : t("settings.executors.automatic"),
                    },
                    ...[
                      ...new Set([
                        ...shells,
                        ...(draft.shell ? [draft.shell] : []),
                      ]),
                    ].map((value) => ({ value, label: value })),
                  ],
                  onValueChange: (value) => updateDraft({ shell: value ?? "" }),
                }}
              />
              <SettingsRow
                title={t("settings.executors.offlineKeep")}
                disabled={save.isPending}
                input={{
                  placeholder: "30m",
                  value: draft.offlineKeep,
                  onChange: (e) => updateDraft({ offlineKeep: e.target.value }),
                }}
              />
            </SettingsSection>
            <ExecutorDeleteSection
              id={saved.id}
              disabled={!connected || dirty || save.isPending}
              dirty={dirty}
            />
          </>
        )}
      </form>
    </>
  )
}

// 展示所选安装方式的安装、连接命令和可用选项。
function EnvdConnectCommands({ id }: { id: string }) {
  const { t, i18n } = useTranslation()
  const connection = useServerConnection()
  const query = useQuery(executorConnectCommandsOptions(connection, id))
  const [environment, setEnvironment] = useState<EnvdEnvironment>("linux")
  const [autoStart, setAutoStart] = useState(false)
  const option = query.data?.options.find(
    (option) => option.environment === environment
  )
  const command =
    (autoStart && option?.auto_start_connect_command) || option?.connect_command
  const docsLanguage = i18n.resolvedLanguage === "zh-CN" ? "zh/" : ""
  const labels: Record<EnvdEnvironment, string> = {
    linux: "Linux",
    mac: "Mac",
    windows: "Windows",
    docker: "Docker",
    go: "Go",
    openvaala: t("settings.executors.existingOpenVaala"),
  }
  return (
    <div className="settings-groups">
      <SettingsSection
        title={t("settings.executors.environment")}
        footer={
          environment === "docker"
            ? t("settings.executors.dockerNote")
            : environment === "openvaala"
              ? t("settings.executors.openvaalaNote")
              : undefined
        }
      >
        <SettingsRow
          body={
            <ToggleGroup
              className="settings-tags"
              variant="outline"
              aria-label={t("settings.executors.environment")}
              value={[environment]}
              onValueChange={(values) => {
                const next = envdEnvironments.find((value) =>
                  values.includes(value)
                )
                if (next) setEnvironment(next)
              }}
            >
              {envdEnvironments.map((value) => (
                <ToggleGroupItem key={value} value={value}>
                  {labels[value]}
                </ToggleGroupItem>
              ))}
            </ToggleGroup>
          }
        />
      </SettingsSection>
      <QueryState query={query} shouldShowError={shouldShowLoadError}>
        {(data) => (
          <>
            {option?.install_command && (
              <SettingsSection title={t("settings.executors.installStep")}>
                <SettingsRow
                  body={<ExecutorCommand command={option.install_command} />}
                />
              </SettingsSection>
            )}
            {command && (
              <SettingsSection
                title={
                  option?.install_command
                    ? t("settings.executors.connectStep")
                    : t("settings.executors.connectOnly")
                }
                footer={
                  data.is_loopback && (
                    <>
                      {t("settings.executors.loopback")}{" "}
                      <Link
                        className="text-link"
                        to={getSettingsPath(
                          connection.getServerID(),
                          "world-admin"
                        )}
                      >
                        {t("settings.executors.enableRemoteAccess")}
                      </Link>
                    </>
                  )
                }
              >
                {environment === "linux" &&
                  option?.auto_start_connect_command && (
                    <SettingsRow
                      title={t("settings.executors.autoStart")}
                      check={{
                        checked: autoStart,
                        onCheckedChange: setAutoStart,
                      }}
                    />
                  )}
                <SettingsRow body={<ExecutorCommand command={command} />} />
              </SettingsSection>
            )}
          </>
        )}
      </QueryState>
      <SettingsSection>
        <SettingsRow
          title={t("settings.executors.installDocs")}
          open={{
            href: `https://github.com/VaalaCat/openvaala/blob/main/docs/${docsLanguage}getting-started/install.md#desktop-host`,
            target: "_blank",
          }}
        />
      </SettingsSection>
    </div>
  )
}

// 显示可直接复制的完整命令。
function ExecutorCommand({ command }: { command: string }) {
  return (
    <div className="flex min-w-0 items-start gap-2">
      <code className="min-w-0 flex-1 text-code wrap-anywhere whitespace-pre-wrap">
        {command}
      </code>
      <CopyButton value={command} />
    </div>
  )
}

// 编辑 SSH 机器，导入连接参数、测试访问并保存配置。
function SSHExecutorEditor({
  saved,
  existingIDs,
}: {
  saved?: ExecutorConfig
  existingIDs: string[]
}) {
  const { t } = useTranslation()
  const connection = useServerConnection()
  const serverID = connection.getServerID()
  const connected = useStore(connection.$state) === "connected"
  const [selectedSSHHost, setSelectedSSHHost] = useState<string | null>(null)
  const sshHostsQuery = useQuery({
    ...sshConfigHostsOptions(connection),
    enabled: !saved,
  })
  const sshHosts = sshHostsQuery.data?.hosts ?? []
  const notifyIfUnmounted = useNotifyIfUnmounted(t)
  const save = useMutation({
    ...setExecutorOptions(connection),
    onMutate: async (_config, { client }) => {
      if (saved)
        edit.checkLatest(
          (
            await client.fetchQuery(executorConfigListOptions(connection))
          ).executors.find(({ id }) => id === saved.id)
        )
    },
    onError: (error) => {
      if (!(error instanceof StaleSettingsDraftError)) notifyIfUnmounted(error)
    },
  })
  const testSSH = useMutation(testSSHExecutorOptions(connection))
  const edit = useDraftBaseline({
    saved,
    pending: save.isPending,
    rules: sshDraftRules,
  })
  const { draft, dirty } = edit
  const idError = saved
    ? undefined
    : getExecutorIDError(draft.id, existingIDs, t)
  const invalidDesktopAddress = isDesktopAddressError(save.error)
  const canTest =
    connected &&
    !testSSH.isPending &&
    !!draft.address.trim() &&
    !!draft.workspaceDirectory.trim()
  const canSave =
    connected &&
    dirty &&
    !edit.stale &&
    !save.isPending &&
    !idError &&
    !!draft.id.trim() &&
    !!draft.description.trim() &&
    !!draft.address.trim() &&
    !!draft.workspaceDirectory.trim()
  const created = !saved && save.isSuccess ? save.variables.id : undefined

  function updateDraft(patch: Partial<SSHExecutorDraft>) {
    edit.setDraft((prev) => ({ ...prev, ...patch }))
    if (
      save.isSuccess ||
      (save.isError &&
        (!invalidDesktopAddress || patch.vncAddress !== undefined))
    )
      save.reset()
    if (
      patch.address !== undefined ||
      patch.identityFile !== undefined ||
      patch.workspaceDirectory !== undefined
    )
      testSSH.reset()
  }
  function handleImportSSHHost(alias: string | null) {
    const host = sshHosts.find((item) => item.alias === alias)
    if (!host) return
    setSelectedSSHHost(alias)
    updateDraft({
      id:
        !draft.id.trim() || draft.id === selectedSSHHost
          ? host.alias
          : draft.id,
      address: host.address,
      identityFile: host.identity_file ?? "",
    })
  }
  function handleTest() {
    testSSH.mutate({
      ssh: {
        address: draft.address.trim(),
        identity_file: draft.identityFile.trim() || undefined,
      },
      workspace_directory: draft.workspaceDirectory.trim(),
    })
  }
  function handleSubmit(event: FormEvent) {
    event.preventDefault()
    if (!canSave) return
    const config = buildExecutorConfig("ssh", draft)
    save.mutate(config, {
      onSuccess: (result) => {
        edit.commit(config)
        if (!saved)
          notifyDefinitionsUpdated(t("settings.executors.saved"), result, t)
      },
    })
  }

  return (
    <>
      <UnsavedChangesGuard dirty={dirty && !created} />
      {created && (
        <Navigate to={getExecutorEditPath(serverID, created)} replace />
      )}
      <SettingsDraftActions
        form="ssh-executor-form"
        dirty={dirty}
        saving={save.isPending}
        saveLabel={t("settings.save")}
        saveDisabled={!canSave}
        onRevert={() => {
          edit.revert()
          setSelectedSSHHost(null)
          testSSH.reset()
          save.reset()
        }}
        status={
          (!dirty && saved ? save.data : undefined)
            ? t("settings.saved")
            : undefined
        }
        statusTitle={
          (!dirty && saved ? save.data : undefined)?.pending_conversation_ids
            .length
            ? t("settings.pendingConversations", {
                count: save.data!.pending_conversation_ids.length,
              })
            : undefined
        }
      />
      <SettingsStaleDraftNotice stale={edit.stale} />
      <form
        id="ssh-executor-form"
        className="settings-groups"
        onSubmit={handleSubmit}
      >
        {save.error &&
          !(save.error instanceof StaleSettingsDraftError) &&
          !invalidDesktopAddress && <RequestError error={save.error} />}
        {!saved && sshHosts.length > 0 && (
          <SettingsSection>
            <SettingsRow
              title={t("settings.executors.importSSHConfig")}
              disabled={save.isPending}
              select={{
                value: selectedSSHHost,
                placeholder: t("settings.executors.selectSSHHost"),
                choices: sshHosts.map((host) => ({
                  value: host.alias,
                  label: `${host.alias} (${host.address})`,
                })),
                onValueChange: handleImportSSHHost,
              }}
            />
          </SettingsSection>
        )}
        <SettingsSection title={t("settings.executors.basic")}>
          {!saved && (
            <SettingsRow
              title={t("settings.executors.idLabel")}
              error={idError}
              disabled={save.isPending}
              input={{
                value: draft.id,
                placeholder: "dev-box",
                onChange: (e) => updateDraft({ id: e.target.value }),
              }}
            />
          )}
          <SettingsRow
            title={t("settings.executors.descriptionLabel")}
            disabled={save.isPending}
            input={{
              value: draft.description,
              placeholder: t("settings.executors.descriptionPlaceholder"),
              onChange: (e) => updateDraft({ description: e.target.value }),
            }}
          />
          <SettingsRow
            title={t("settings.executors.workspaceDirectoryLabel")}
            disabled={save.isPending}
            input={{
              value: draft.workspaceDirectory,
              placeholder: "/home/user/workspace",
              onChange: (e) =>
                updateDraft({ workspaceDirectory: e.target.value }),
            }}
          />
        </SettingsSection>
        <SettingsSection
          title={t("settings.executors.connection")}
          footer={
            testSSH.error ? (
              <RequestError error={testSSH.error} />
            ) : testSSH.data ? (
              <p role="status" className="color-success">
                {t("settings.executors.testSuccess", {
                  directory: testSSH.data.resolved_directory,
                })}
              </p>
            ) : undefined
          }
        >
          <SettingsRow
            title={t("settings.executors.addressLabel")}
            disabled={save.isPending}
            input={{
              value: draft.address,
              placeholder: "user@host:22",
              onChange: (e) => updateDraft({ address: e.target.value }),
            }}
          />
          <SettingsRow
            title={t("settings.executors.identityFileLabel")}
            disabled={save.isPending}
            input={{
              value: draft.identityFile,
              placeholder: t("settings.executors.identityFilePlaceholder"),
              onChange: (e) => updateDraft({ identityFile: e.target.value }),
            }}
          />
          <SettingsRow
            title={
              testSSH.isPending
                ? t("settings.executors.testing")
                : t("settings.executors.test")
            }
            action={{ onClick: handleTest }}
            disabled={!canTest || save.isPending}
          />
        </SettingsSection>
        <SettingsSection title={t("settings.executors.desktop")}>
          <DesktopFields
            address={draft.vncAddress}
            password={draft.vncPassword}
            invalid={invalidDesktopAddress}
            disabled={save.isPending}
            onAddressChange={(value) => updateDraft({ vncAddress: value })}
            onPasswordChange={(value) => updateDraft({ vncPassword: value })}
          />
        </SettingsSection>
        {saved && (
          <ExecutorDeleteSection
            id={saved.id}
            disabled={!connected || dirty || save.isPending}
            dirty={dirty}
          />
        )}
      </form>
    </>
  )
}

// 编辑内置 local 的桌面连接地址和密码。
function LocalDesktopEditor({ saved }: { saved?: DesktopConfig }) {
  const { t } = useTranslation()
  const connection = useServerConnection()
  const connected = useStore(connection.$state) === "connected"
  const notifyIfUnmounted = useNotifyIfUnmounted(t)
  const save = useMutation({
    ...setLocalDesktopOptions(connection),
    onMutate: async (_desktop, { client }) => {
      edit.checkLatest(
        (await client.fetchQuery(executorConfigListOptions(connection)))
          .local_desktop
      )
    },
    onError: (error) => {
      if (!(error instanceof StaleSettingsDraftError)) notifyIfUnmounted(error)
    },
  })
  const edit = useDraftBaseline({
    saved,
    pending: save.isPending,
    rules: desktopDraftRules,
  })
  const {
    draft: { address, password },
    dirty,
  } = edit
  const invalid = isDesktopAddressError(save.error)
  const canSave = connected && dirty && !edit.stale && !save.isPending

  function handleSubmit(event: FormEvent) {
    event.preventDefault()
    if (!canSave) return
    const desktop = desktopConfig(address, password)
    save.mutate(desktop, {
      onSuccess: () => {
        edit.commit(desktop ?? undefined)
      },
    })
  }
  return (
    <>
      <UnsavedChangesGuard dirty={dirty} />
      <SettingsDraftActions
        form="local-desktop-form"
        dirty={dirty}
        saving={save.isPending}
        saveLabel={t("settings.save")}
        saveDisabled={!canSave}
        onRevert={() => {
          edit.revert()
          save.reset()
        }}
        status={
          (!dirty ? save.data : undefined) ? t("settings.saved") : undefined
        }
        statusTitle={
          (!dirty ? save.data : undefined)?.pending_conversation_ids.length
            ? t("settings.pendingConversations", {
                count: save.data!.pending_conversation_ids.length,
              })
            : undefined
        }
      />
      <SettingsStaleDraftNotice stale={edit.stale} />
      <form
        id="local-desktop-form"
        className="settings-groups"
        onSubmit={handleSubmit}
      >
        {save.error &&
          !(save.error instanceof StaleSettingsDraftError) &&
          !invalid && <RequestError error={save.error} />}
        <SettingsSection title={t("settings.executors.desktop")}>
          <DesktopFields
            address={address}
            password={password}
            invalid={invalid}
            disabled={save.isPending}
            onAddressChange={(value) => {
              save.reset()
              edit.setDraft((previous) => ({ ...previous, address: value }))
            }}
            onPasswordChange={(value) => {
              if (!invalid) save.reset()
              edit.setDraft((previous) => ({ ...previous, password: value }))
            }}
          />
        </SettingsSection>
      </form>
    </>
  )
}

// 显示 SSH 与 local 共用的桌面配置行。
function DesktopFields({
  address,
  password,
  invalid,
  disabled,
  onAddressChange,
  onPasswordChange,
}: {
  address: string
  password: string
  invalid: boolean
  disabled: boolean
  onAddressChange(value: string): void
  onPasswordChange(value: string): void
}) {
  const { t } = useTranslation()
  return (
    <>
      <SettingsRow
        title={t("settings.executors.vncAddress")}
        disabled={disabled}
        description={t("settings.executors.vncAddressHint")}
        error={invalid ? t("settings.executors.vncAddressError") : undefined}
        input={{
          placeholder: "127.0.0.1:5900",
          value: address,
          onChange: (e) => onAddressChange(e.target.value),
        }}
      />
      <SettingsRow
        title={t("settings.executors.vncPassword")}
        disabled={disabled}
        input={{
          type: "password",
          autoComplete: "new-password",
          value: password,
          onChange: (e) => onPasswordChange(e.target.value),
        }}
      />
    </>
  )
}

// 确认并删除机器配置；失败保留确认框，成功返回列表。
function ExecutorDeleteSection({
  id,
  disabled,
  dirty,
}: {
  id: string
  disabled: boolean
  dirty: boolean
}) {
  const { t } = useTranslation()
  const connection = useServerConnection()
  const [confirm, setConfirm] = useState(false)
  const navigate = useNavigate()
  const remove = useMutation(deleteExecutorOptions(connection))
  return (
    <>
      <SettingsSection
        footer={dirty ? t("settings.executors.revertBeforeDelete") : undefined}
      >
        <SettingsRow
          title={t("settings.executors.deleteAction")}
          action={{ onClick: () => setConfirm(true), danger: true }}
          disabled={disabled || remove.isPending}
        />
      </SettingsSection>
      <ConfigurationChangeDialog
        open={confirm}
        title={t("settings.executors.deleteConfirmTitle", { id })}
        description={t("settings.executors.deleteConfirmDescription", { id })}
        confirmLabel={t("settings.executors.deleteAction")}
        destructive
        pending={remove.isPending}
        preview={
          remove.error ? <RequestError error={remove.error} /> : undefined
        }
        onOpenChange={(open) => {
          setConfirm(open)
          if (!open) remove.reset()
        }}
        onConfirm={() =>
          remove.mutate(id, {
            onSuccess: (result) => {
              notifyDefinitionsUpdated(
                t("settings.executors.deleted"),
                result,
                t
              )
              void navigate(
                getSettingsPath(connection.getServerID(), "executors"),
                { replace: true }
              )
            },
          })
        }
      />
    </>
  )
}

// 读取新增机器的 ID 校验结果。
function getExecutorIDError(
  id: string,
  existingIDs: string[],
  t: TFunction
): string | undefined {
  const trimmed = id.trim()
  if (!trimmed) return
  if (builtinExecutorIDs.includes(trimmed))
    return t("settings.executors.errors.builtinID")
  if (!executorIDPattern.test(trimmed))
    return t("settings.executors.errors.invalidID")
  if (existingIDs.includes(trimmed))
    return t("settings.executors.errors.duplicateID")
}

// 保存错误是否来自 VNC 地址？
function isDesktopAddressError(error: unknown): boolean {
  return (
    error instanceof Error &&
    error.message.endsWith("desktop vnc_address must be host:port")
  )
}
