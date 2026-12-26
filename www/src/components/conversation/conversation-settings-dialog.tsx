import { useEffect, useRef, useState, type ReactNode } from "react"
import { useStore } from "@nanostores/react"
import {
  ChevronLeftIcon,
  CheckIcon,
  RefreshCwIcon,
  Settings2Icon,
  XIcon,
} from "lucide-react"
import { useMutation, useQuery } from "@tanstack/react-query"
import { useTranslation } from "react-i18next"
import { LatticeLoader } from "@/components/base/lattice-loader"
import { QueryState } from "@/components/base/query-state"
import { RequestError } from "@/components/base/request-error"
import { StatusDot } from "@/components/base/status-dot"
import { SettingsRow } from "@/components/settings/settings-row"
import { SettingsSection } from "@/components/settings/settings-section"
import { SkillList } from "@/components/settings/skill-list"
import { useServerConnection } from "@/components/server-connection-provider"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog"
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip"
import { getIsMobile } from "@/hooks/use-mobile"
import {
  getDefaultExecutorID,
  getWorkDirectoryError,
  useWorkDirectoryChoices,
  isExecutorAvailable,
  useWorkLocation,
  type WorkLocation,
} from "@/hooks/use-work-location"
import type { ConversationSync } from "@/lib/api/conversation-sync"
import type { ExecutorDetails, ExecutorSettings } from "@/lib/api/protocol.gen"
import {
  conversationOptions,
  setExecutorSettingsOptions,
} from "@/lib/query/conversation"
import {
  executorListOptions,
  getDirectoryCompletion,
} from "@/lib/query/executor"
import { mcpServerListOptions } from "@/lib/query/mcp"
import { skillListOptions } from "@/lib/query/skill"
import { useNotifyIfUnmounted } from "@/lib/notify"
import { shouldShowLoadError } from "@/lib/rpc-error"
import {
  getWorkDirectoryParts,
  applyWorkspaceDirectoryEdits,
  type WorkLocationEdits,
} from "@/lib/work-location"

const mcpStates = {
  connected: { tone: "success", label: "conversationSettings.mcp.connected" },
  connecting: { tone: "warning", label: "conversationSettings.mcp.connecting" },
  failed: { tone: "destructive", label: "conversationSettings.mcp.failed" },
} as const

// 对话设置在弹窗内切换主页、目录、MCP 和 Skill。
export function ConversationSettingsDialog({
  sync,
}: {
  sync: ConversationSync
}) {
  const { t } = useTranslation()
  const connection = useServerConnection()
  const [open, setOpen] = useState(false)
  return (
    <Dialog open={open} disablePointerDismissal onOpenChange={setOpen}>
      <Tooltip>
        <TooltipTrigger
          render={
            <DialogTrigger
              render={
                <Button variant="ghost" size="icon" className="shrink-0" />
              }
              aria-label={t("conversationSettings.title")}
            />
          }
        >
          <Settings2Icon />
        </TooltipTrigger>
        <TooltipContent className="text-caption">
          {t("conversationSettings.title")}
        </TooltipContent>
      </Tooltip>
      <DialogContent
        showCloseButton={false}
        className="flex h-[calc(100dvh-2rem)] w-[calc(100%-2rem)] flex-col text-body sm:h-[min(36rem,calc(100dvh-2rem))] sm:max-w-xl dark:bg-background"
      >
        {open && (
          <ConversationSettingsContent sync={sync} connection={connection} />
        )}
      </DialogContent>
    </Dialog>
  )
}

function ConversationSettingsContent({
  sync,
  connection,
}: {
  sync: ConversationSync
  connection: ReturnType<typeof useServerConnection>
}) {
  const { t } = useTranslation()
  const conversation = useQuery(
    conversationOptions(connection, sync.conversationID)
  )
  const executors = useQuery(executorListOptions(connection))
  if (!conversation.data || !executors.data)
    return (
      <>
        <SettingsDialogHeader title={t("conversationSettings.title")} />
        <QueryState query={conversation} shouldShowError={shouldShowLoadError}>
          {() => (
            <QueryState query={executors} shouldShowError={shouldShowLoadError}>
              {() => null}
            </QueryState>
          )}
        </QueryState>
      </>
    )
  return (
    <ConversationSettingsEditor
      sync={sync}
      saved={conversation.data.conversation.executor_settings}
      executors={executors.data.executors}
    />
  )
}

// 页头动作留在同一位置，只有卡片区滚动。
function SettingsDialogHeader({
  title,
  onBack,
  action,
}: {
  title: string
  onBack?: () => void
  action?: ReactNode
}) {
  const { t } = useTranslation()
  return (
    <DialogHeader className="h-8 shrink-0 flex-row items-center gap-2">
      {onBack && (
        <Button
          type="button"
          variant="ghost"
          size="icon-sm"
          aria-label={t("conversationSettings.return")}
          onClick={onBack}
        >
          <ChevronLeftIcon />
        </Button>
      )}
      <DialogTitle className="min-w-0 flex-1 truncate text-section">
        {title}
      </DialogTitle>
      {action}
      <DialogClose
        render={
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            aria-label={t("conversationSettings.close")}
          />
        }
      >
        <XIcon />
      </DialogClose>
    </DialogHeader>
  )
}

function ConversationSettingsEditor({
  sync,
  saved,
  executors,
}: {
  sync: ConversationSync
  saved: ExecutorSettings
  executors: ExecutorDetails[]
}) {
  const { t } = useTranslation()
  const connection = useServerConnection()
  const connected = useStore(connection.$state) === "connected"
  const rootSessionID = useStore(sync.$rootSessionID)
  const sessions = useStore(sync.$sessions)
  const agentName = rootSessionID
    ? sessions[rootSessionID]?.session.agent_name
    : undefined
  const [page, setPage] = useState<"main" | "directory" | "mcp" | "skills">(
    "main"
  )
  const [checkedEdits, setCheckedEdits] = useState<Record<string, boolean>>({})
  const [edits, setEdits] = useState<WorkLocationEdits>({})
  const notifyIfUnmounted = useNotifyIfUnmounted(
    t,
    t("conversationSettings.saved")
  )
  const saveExecutorSettings = setExecutorSettingsOptions(connection)
  const save = useMutation({
    ...saveExecutorSettings,
    onError: notifyIfUnmounted,
    onSuccess: async (...args) => {
      await saveExecutorSettings.onSuccess?.(...args)
      notifyIfUnmounted(undefined)
    },
  })
  const location = useWorkLocation(executors, saved, { edits, setEdits })
  const mcp = useQuery(mcpServerListOptions(connection, sync.conversationID))
  const skills = useQuery(
    skillListOptions(connection, { conversationID: sync.conversationID }, true)
  )
  const defaultID = location.executorID
  const visibleExecutors = executors.filter(({ id }) => id !== "openvaala")
  const executorIDs = executors
    .filter(
      ({ id }) =>
        id === defaultID || (checkedEdits[id] ?? isExecutorAvailable(saved, id))
    )
    .map(({ id }) => id)
  const { workspaceDirectories, directoriesChanged } =
    applyWorkspaceDirectoryEdits(
      saved.workspace_directories,
      edits.editedDirectories
    )
  const dirty =
    defaultID !== getDefaultExecutorID(saved, executors) ||
    directoriesChanged ||
    executors.some(
      ({ id }) => executorIDs.includes(id) !== isExecutorAvailable(saved, id)
    )

  function saveSettings() {
    if (!defaultID || !connected || !dirty || save.isPending) return
    save.mutate(
      {
        conversationID: sync.conversationID,
        executorSettings: {
          default_executor_id: defaultID,
          executor_ids:
            executorIDs.length === executors.length ? undefined : executorIDs,
          workspace_directories: workspaceDirectories,
        },
      },
      {
        onSuccess: () => {
          setCheckedEdits({})
          setEdits({})
        },
      }
    )
  }

  const goBack = () => setPage("main")
  const scroll = "settings-groups min-h-0 flex-1 overflow-y-auto"
  if (page === "directory" && location.executor) {
    return (
      <DirectorySettingsPage
        location={location}
        executor={location.executor}
        baseline={saved}
        connected={connected}
        onBack={goBack}
        onChoose={(directory) => {
          location.chooseDirectory(directory ?? "")
          goBack()
        }}
      />
    )
  }
  if (page === "mcp")
    return (
      <>
        <SettingsDialogHeader
          key="mcp"
          title={t("conversationSettings.mcp.title")}
          onBack={goBack}
          action={
            <Button
              type="button"
              variant="outline"
              className="text-ui"
              aria-label={t("conversation.panel.refresh")}
              disabled={mcp.isFetching || !connected}
              onClick={() => void mcp.refetch()}
            >
              {mcp.isFetching ? (
                <LatticeLoader data-icon="inline-start" aria-hidden />
              ) : (
                <RefreshCwIcon data-icon="inline-start" />
              )}
              <span className="hidden sm:inline">
                {t("conversation.panel.refresh")}
              </span>
            </Button>
          }
        />
        <div className={scroll}>
          <QueryState query={mcp} shouldShowError={shouldShowLoadError}>
            {({ servers }) => (
              <SettingsSection
                footer={
                  !servers.length
                    ? t("conversationSettings.mcp.emptyDescription")
                    : undefined
                }
              >
                {!servers.length && (
                  <SettingsRow title={t("conversationSettings.mcp.empty")} />
                )}
                {servers.map((server) => {
                  const state = mcpStates[server.state]
                  const label = state ? t(state.label) : server.state
                  return (
                    <SettingsRow
                      key={`${server.executor_id}/${server.server_id}`}
                      title={`${server.server_id} @${server.executor_id}`}
                      description={
                        server.error ||
                        t("conversationSettings.mcp.tools", {
                          count: server.tools.length,
                        })
                      }
                      trailing={
                        <>
                          <StatusDot
                            label={label}
                            tone={state?.tone ?? "neutral"}
                          />
                          <span>{label}</span>
                        </>
                      }
                    />
                  )
                })}
              </SettingsSection>
            )}
          </QueryState>
        </div>
      </>
    )
  if (page === "skills")
    return (
      <>
        <SettingsDialogHeader
          title={t("conversationSettings.skills.title")}
          onBack={goBack}
        />
        <div className={scroll}>
          <QueryState query={skills} shouldShowError={shouldShowLoadError}>
            {(data) => (
              <SkillList
                skills={data}
                conversationID={sync.conversationID}
                emptyTitle={t("conversationSettings.skills.empty")}
                emptyDescription={t(
                  "conversationSettings.skills.emptyDescription"
                )}
                footer={t("conversationSettings.skills.globalScope")}
              />
            )}
          </QueryState>
        </div>
      </>
    )

  const directory =
    location.directory || location.executor?.workspace_directory || ""
  return (
    <>
      <SettingsDialogHeader
        key="main"
        title={t("conversationSettings.title")}
        action={
          <Button
            type="button"
            className="text-ui"
            disabled={!defaultID || !connected || !dirty || save.isPending}
            onClick={() => void saveSettings()}
          >
            {save.isPending && (
              <LatticeLoader data-icon="inline-start" aria-hidden />
            )}
            {t("conversationSettings.save")}
          </Button>
        }
      />
      <div className={scroll}>
        {save.isError && <RequestError error={save.error} />}
        <SettingsSection>
          <SettingsRow
            title={t("settings.sections.agents")}
            trailing={agentName}
          />
          <SettingsRow
            title={t("workLocation.executor")}
            disabled={save.isPending}
            select={{
              value: defaultID ?? null,
              choices: executors
                .filter(
                  (executor) =>
                    executor.kind !== "memory" &&
                    executor.status !== "never_connected"
                )
                .map(({ id, status }) => ({
                  value: id,
                  label:
                    status === "offline"
                      ? `${id} (${t("settings.executors.offline")})`
                      : id,
                })),
              onValueChange: (id) => {
                if (!id) return
                location.chooseExecutor(id)
                setCheckedEdits((previous) => ({ ...previous, [id]: true }))
              },
            }}
          />
          <SettingsRow
            title={t("conversationSettings.directory")}
            wrapDescription
            description={directory}
            trailing={
              !location.directory
                ? t("conversationSettings.default")
                : undefined
            }
            disabled={!location.executor || save.isPending}
            open={{ onClick: () => setPage("directory") }}
          />
        </SettingsSection>
        <SettingsSection title={t("conversationSettings.executor.available")}>
          {visibleExecutors.map(({ id }) => (
            <SettingsRow
              key={id}
              title={id}
              disabled={id === defaultID || save.isPending}
              trailing={
                id === defaultID ? t("conversationSettings.default") : undefined
              }
              check={{
                checked: executorIDs.includes(id),
                onCheckedChange: (checked) =>
                  setCheckedEdits((previous) => ({
                    ...previous,
                    [id]: checked,
                  })),
              }}
            />
          ))}
        </SettingsSection>
        <SettingsSection>
          <SettingsRow
            title={t("conversationSettings.mcp.title")}
            disabled={save.isPending}
            trailing={
              mcp.data &&
              t("settings.itemCount", {
                count: mcp.data.servers.length,
              })
            }
            open={{ onClick: () => setPage("mcp") }}
          />
          <SettingsRow
            title={t("conversationSettings.skills.title")}
            disabled={save.isPending}
            trailing={
              skills.data &&
              t("settings.itemCount", { count: skills.data.length })
            }
            open={{ onClick: () => setPage("skills") }}
          />
        </SettingsSection>
        {save.isSuccess && !dirty && (
          <p role="status" className="text-caption color-success">
            {t("conversationSettings.saved")}
          </p>
        )}
      </div>
    </>
  )
}

// 目录输入是子页的草稿，完成才把解析过的路径交回主页。
function DirectorySettingsPage({
  location,
  executor,
  baseline,
  connected,
  onBack,
  onChoose,
}: {
  location: WorkLocation
  executor: ExecutorDetails
  baseline: ExecutorSettings
  connected: boolean
  onBack(): void
  onChoose(directory?: string): void
}) {
  const { t } = useTranslation()
  const [edits, setEdits] = useState<WorkLocationEdits>(() => ({
    chosenExecutorID: executor.id,
    editedDirectories: { [executor.id]: location.directory },
    resolvedDirectories: location.resolvedDirectory
      ? { [executor.id]: location.resolvedDirectory }
      : {},
  }))
  const directory = useWorkLocation([executor], baseline, { edits, setEdits })
  const { directories, recentChoices, subdirectoryChoices } =
    useWorkDirectoryChoices(directory, true, true)
  const input = useRef<HTMLInputElement>(null)
  const mounted = useRef(false)
  useEffect(() => {
    mounted.current = true
    if (!getIsMobile()) input.current?.focus()
    return () => {
      mounted.current = false
    }
  }, [])
  const waiting = directory.isResolvingDirectory
  async function finishDirectory() {
    if (!connected || waiting) return
    try {
      const resolved = await directory.resolveDirectory()
      if (mounted.current) onChoose(resolved)
    } catch {
      // 解析错误由地址行显示，保留输入。
    }
  }
  return (
    <>
      <SettingsDialogHeader
        title={t("conversationSettings.directory")}
        onBack={onBack}
        action={
          <Button
            type="submit"
            form="conversation-directory"
            className="text-ui"
            disabled={!connected || waiting}
          >
            {waiting && <LatticeLoader data-icon="inline-start" aria-hidden />}
            {t("conversationSettings.done")}
          </Button>
        }
      />
      <form
        id="conversation-directory"
        className="settings-groups min-h-0 flex-1 overflow-y-auto"
        onSubmit={(event) => {
          event.preventDefault()
          void finishDirectory()
        }}
      >
        <SettingsSection>
          <SettingsRow
            error={getWorkDirectoryError(directory.directoryError, t)}
            disabled={waiting}
            input={{
              ref: input,
              "aria-label": t("conversationSettings.directory"),
              value: directory.directory,
              placeholder:
                executor.workspace_directory ||
                t("workLocation.directoryPlaceholder"),
              autoComplete: "off",
              spellCheck: false,
              onChange: (event) => directory.setDirectory(event.target.value),
            }}
          />
        </SettingsSection>
        {!!recentChoices.length && (
          <SettingsSection title={t("workLocation.recentDirectories")}>
            {recentChoices.map(({ directory: path }) => (
              <SettingsRow
                key={path}
                title={getWorkDirectoryParts(path).name}
                description={path}
                disabled={waiting}
                trailing={
                  path === directory.resolvedDirectory ? (
                    <CheckIcon className="size-icon-secondary" aria-hidden />
                  ) : undefined
                }
                action={{ plain: true, onClick: () => onChoose(path) }}
              />
            ))}
          </SettingsSection>
        )}
        <SettingsSection title={t("conversationSettings.subdirectories")}>
          {directories.isError && shouldShowLoadError(directories.error) ? (
            <SettingsRow
              body={
                <div className="text-caption color-subtle" role="status">
                  <p>{getWorkDirectoryError(directories.error, t)}</p>
                  <Button
                    type="button"
                    variant="outline"
                    className="mt-2 text-ui"
                    onClick={() => void directories.refetch()}
                  >
                    {t("common.actions.retry")}
                  </Button>
                </div>
              }
            />
          ) : !directories.data ? (
            <SettingsRow
              description={t("common.loading")}
              trailing={<LatticeLoader aria-hidden />}
            />
          ) : !subdirectoryChoices.length ? (
            <SettingsRow description={t("workLocation.noDirectories")} />
          ) : (
            subdirectoryChoices.map(({ name }) => (
              <SettingsRow
                key={name}
                title={name}
                disabled={waiting}
                open={{
                  onClick: () =>
                    directory.setDirectory(
                      getDirectoryCompletion(directories.data.directory, name)
                    ),
                }}
              />
            ))
          )}
        </SettingsSection>
      </form>
    </>
  )
}
