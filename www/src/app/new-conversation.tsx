import { useId, useLayoutEffect, useMemo, useRef } from "react"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { useStore } from "@nanostores/react"
import { useTranslation } from "react-i18next"
import {
  useLocation,
  useNavigate,
  useNavigationType,
  useSearchParams,
} from "react-router"
import { RequestError } from "@/components/base/request-error"
import { useConversationPanelSwipe } from "@/hooks/use-conversation-panel-swipe"
import { ImportSessionDialog } from "@/components/conversation/import-session-dialog"
import { agentCatalogOptions } from "@/lib/query/agent-settings"
import { modelListOptions } from "@/lib/query/model"
import { uploadAttachment, uploadDraftFiles } from "@/lib/attachments"
import { Composer } from "@/components/conversation/composer"
import { SessionControls } from "@/components/conversation/session-controls"
import { WorkLocationFields } from "@/components/conversation/work-location-fields"
import {
  usePageServers,
  useSelectServer,
  useServerConnection,
} from "@/components/server-connection-provider"
import { ServerIcon } from "lucide-react"
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { Field, FieldLabel } from "@/components/ui/field"
import { getServerDisplay } from "@/lib/api/servers"
import { useIsMobile } from "@/hooks/use-mobile"
import { usePageNavigation } from "@/hooks/use-page-navigation"
import { isExecutorAvailable, useWorkLocation } from "@/hooks/use-work-location"
import type {
  Content,
  Conversation,
  ExecutorSettings,
  InputID,
  ModelSelection,
} from "@/lib/api/protocol.gen"
import {
  $drafts,
  clearDraft,
  getDraft,
  getDraftKey,
  getNewConversationDraftID,
  moveDraft,
  newConversationDraftID,
  removeSentContent,
  setDraft,
} from "@/lib/drafts"
import { shouldShowLoadError } from "@/lib/rpc-error"
import { notifyFailure, notifyInfo, notifySuccess } from "@/lib/notify"
import { getConversationListSearch, getConversationPath } from "@/lib/paths"
import {
  conversationOptions,
  createConversationOptions,
  forkConversationOptions,
  getCachedConversationListEntry,
  getForkSourceModel,
  newConversationAgentName,
  recentConversationsOptions,
  submitFirstInputOptions,
} from "@/lib/query/conversation"
import { executorListOptions } from "@/lib/query/executor"
import {
  getConversationWorkLocation,
  getWorkLocationSettings,
  type NewConversationLocationState,
} from "@/lib/work-location"

// 新对话页：输入框上方选模型和推理强度、Executor、工作目录（预填的和点选「最近用过」的目录视为已解析，手填的在发送时用 executor/resolveDirectory 校验并换成绝对路径）；
// 工作位置预填：侧栏带来的正在看的对话，否则是最近更新的对话，再否则是 Executor 的默认根目录；
// 首次发送时创建或分叉对话、上传草稿文件，提交输入后跳到对话。
export function NewConversationPage() {
  const [search] = useSearchParams()
  const forkFrom = search.get("fork_from")
  const forkBefore = search.get("fork_before")
  const draftID = getNewConversationDraftID(forkFrom, forkBefore)
  return (
    <NewConversationDraft
      key={draftID}
      draftID={draftID}
      forkFrom={forkFrom}
      forkBefore={forkBefore}
    />
  )
}

// 草稿身份也区分编辑器、目录校验和首次发送的状态。
function NewConversationDraft({
  draftID,
  forkFrom,
  forkBefore,
}: {
  draftID: string
  forkFrom: string | null
  forkBefore: string | null
}) {
  const { t } = useTranslation()
  const isMobile = useIsMobile()
  const swipeRegion = useRef<HTMLDivElement>(null)
  useConversationPanelSwipe(swipeRegion, isMobile)
  const serverFieldID = useId()
  const connection = useServerConnection()
  const serverID = connection.getServerID()
  const servers = usePageServers()
  const selectServer = useSelectServer()
  const showServerField = servers.length > 1 && !forkFrom
  const serverName = getServerDisplay(
    servers.find(({ url }) => url === connection.entry.url) ?? connection.entry
  ).name
  const navigate = useNavigate()
  const routeLocation = useLocation()
  const navigationType = useNavigationType()
  const routeState = routeLocation.state as
    (NewConversationLocationState & { forkModel?: ModelSelection }) | null
  const draftKey = getDraftKey(serverID, draftID)
  const draft =
    useStore($drafts, { keys: [draftKey] })[draftKey] ??
    getDraft(serverID, draftID)
  usePageNavigation(t("conversationList.newConversation"))
  const executors = useQuery(executorListOptions(connection))
  const createConversation = useMutation(createConversationOptions(connection))
  const forkConversation = useMutation(forkConversationOptions(connection))
  const submitFirstInput = useMutation(submitFirstInputOptions(connection))
  const chosenModel = draft.model
  const recentConversations = useQuery(recentConversationsOptions(connection))
  const client = useQueryClient()
  const forkSource = forkFrom
    ? getCachedConversationListEntry(client, serverID, forkFrom)
    : undefined
  const forkTitle =
    forkSource?.conversation.title || t("conversationList.untitled")
  // 列表没找到时只补读对话和根 Session 的记录。
  const forkRecord = useQuery({
    ...conversationOptions(connection, forkFrom ?? ""),
    enabled: !!forkFrom && !forkSource && recentConversations.isFetched,
  })
  const sourceConversation =
    forkSource?.conversation ?? forkRecord.data?.conversation
  const isReady = !forkFrom || !!sourceConversation
  const sourceSettings = sourceConversation?.executor_settings
  const executorList = (executors.data?.executors ?? []).filter(
    (executor) =>
      executor.status !== "never_connected" &&
      isExecutorAvailable(sourceSettings, executor.id)
  )
  const prefilledModel = forkFrom
    ? (routeState?.forkModel ?? getForkSourceModel(forkSource?.root_session))
    : undefined
  const sourceSessionID = sourceConversation?.root_session_id
  const sourceSession = useQuery({
    queryKey: [serverID, "session", sourceSessionID],
    enabled: !!sourceSessionID && !prefilledModel,
    queryFn: () =>
      connection.call("session/get", { session_id: sourceSessionID! }),
  })
  const forkModel =
    prefilledModel ?? getForkSourceModel(sourceSession.data?.session)
  // 侧栏带来的新位置替换草稿里的位置；同地址的导航也会换路由 key。
  const routePreset =
    !forkFrom && navigationType !== "POP" ? routeState?.preset : undefined
  useLayoutEffect(() => {
    if (routePreset)
      setDraft(serverID, draftID, {
        workLocationPreset: routePreset,
        workLocation: undefined,
      })
  }, [draftID, routeLocation.key, routePreset, serverID])
  const latestConversation =
    recentConversations.data?.conversations?.[0]?.conversation
  const preset = forkFrom
    ? sourceSettings
    : (draft.workLocationPreset ??
      (latestConversation
        ? getWorkLocationSettings(
            getConversationWorkLocation(latestConversation)
          )
        : undefined))
  const location = useWorkLocation(executorList, preset, {
    edits: draft.workLocation,
    setEdits(update) {
      setDraft(serverID, draftID, {
        workLocation: update(getDraft(serverID, draftID).workLocation ?? {}),
      })
    },
  })
  const { chosenExecutorID, executorID, resolvedDirectory } = location
  // 预填了 Executor 就记为默认，否则只在用户选过时记
  const defaultExecutorID = chosenExecutorID ?? preset?.default_executor_id
  const executorSettings = useMemo(
    () => getExecutorSettings(defaultExecutorID, executorID, resolvedDirectory),
    [defaultExecutorID, executorID, resolvedDirectory]
  )

  const scope = {
    executor_id: executorID,
    cwd: resolvedDirectory ?? (location.directory.trim() || undefined),
  }
  const agents = useQuery(agentCatalogOptions(connection))
  const modelCatalog = useQuery(
    modelListOptions(connection, newConversationAgentName, scope)
  )
  const selectedModel = chosenModel ?? forkModel
  const agent = agents.data?.agents?.find(
    (a) =>
      a.name === (selectedModel?.ref.provider_id ?? newConversationAgentName) &&
      a.type !== "native"
  )
  // 外部 Agent 的 default 入口跟随后端当前模型，探测后目录可能只包含具体模型。
  const defaultEntry =
    !selectedModel &&
    agent &&
    modelCatalog.data?.models.find((m) => m?.ref.provider_id === agent.name)
  const model =
    selectedModel ??
    (defaultEntry
      ? {
          ref: {
            provider_id: defaultEntry.ref.provider_id,
            model_id: "default",
          },
        }
      : undefined)
  const choices = draft.externalOptions ?? []
  function handleRemoveFork() {
    moveDraft(serverID, draftID, newConversationDraftID, {
      model,
      externalOptions: choices,
      workLocation: draft.workLocation,
      workLocationPreset: preset && {
        ...preset,
        default_executor_id: executorID,
      },
    })
    const params = new URLSearchParams(routeLocation.search)
    params.delete("fork_from")
    params.delete("fork_before")
    void navigate({ search: params.toString() }, { replace: true })
  }
  const selections =
    model && model.ref.model_id !== "default"
      ? [{ kind: "model", value: model.ref.model_id }, ...choices]
      : choices
  const optionsKey = [
    connection.getServerID(),
    "agentOptions",
    agent?.name,
    scope,
    selections,
  ]
  async function fetchOptions(refresh = false) {
    const options = await connection.call("agent/getOptions", {
      agent_name: agent!.name,
      ...scope,
      selections,
      refresh,
    })
    await client.invalidateQueries({
      queryKey: modelListOptions(connection, newConversationAgentName, scope)
        .queryKey,
    })
    return options
  }
  const probe = useQuery({
    queryKey: optionsKey,
    enabled: !!agent,
    retry: false,
    placeholderData: (previous, query) =>
      query?.queryKey[2] === agent?.name ? previous : undefined,
    queryFn: () => fetchOptions(),
  })
  const initialOptions =
    agent && !probe.isError
      ? choices.filter(
          (choice) =>
            probe.isFetching ||
            [
              probe.data?.mode,
              probe.data?.thought,
              ...(probe.data?.others ?? []),
            ].some(
              (g) =>
                g &&
                g.id === choice.id &&
                g.kind === choice.kind &&
                g.options?.some((o) => o.value === choice.value)
            )
        )
      : undefined
  // 首次发送后的上传重试复用该对话；模型或工作位置变更后按新参数创建。
  const pendingConversation = useRef<
    { key: string; request: Promise<Conversation> } | undefined
  >(undefined)
  async function getConversation(workDirectory: string | undefined) {
    const executorSettings = getExecutorSettings(
      defaultExecutorID,
      executorID,
      workDirectory
    )
    const forkSettings = { ...sourceSettings }
    if (sourceSettings && chosenExecutorID)
      forkSettings.default_executor_id = chosenExecutorID
    if (
      sourceSettings &&
      executorID &&
      draft.workLocation?.editedDirectories?.[executorID] !== undefined
    ) {
      const directories = { ...sourceSettings.workspace_directories }
      if (workDirectory) directories[executorID] = workDirectory
      else delete directories[executorID]
      forkSettings.workspace_directories = directories
    }
    const forkParams = forkFrom
      ? {
          conversation_id: forkFrom,
          before_turn_id: forkBefore || undefined,
          executor_settings: forkSettings,
          ...(chosenModel || choices.length
            ? { model, initial_options: initialOptions }
            : {}),
        }
      : undefined
    const createParams = {
      agent_name: newConversationAgentName,
      model,
      initial_options: initialOptions,
      executor_settings: executorSettings,
    }
    const key = JSON.stringify(forkParams ?? createParams)
    if (pendingConversation.current?.key === key)
      return pendingConversation.current.request
    const request = (
      forkParams
        ? forkConversation.mutateAsync(forkParams)
        : createConversation.mutateAsync(createParams)
    ).then((result) => result.conversation)
    pendingConversation.current = { key, request }
    try {
      return await request
    } catch (error) {
      if (pendingConversation.current?.request === request)
        pendingConversation.current = undefined
      throw error
    }
  }

  // 建对话并提交第一条输入：目录不可用时返回 false（原因显示在目录框旁），建对话失败时抛错，都留在这一页；
  // 建好后提交失败也跳过去，文字放进新对话的输入框
  async function handleCreateAndSubmit(
    content: Content[],
    inputID: InputID
  ): Promise<boolean> {
    // 1. 先确认工作目录，再按选好的模型和 Executor 设置建对话。
    let workDirectory: string | undefined
    try {
      workDirectory = await location.resolveDirectory()
    } catch {
      return false
    }
    const conversation = await getConversation(workDirectory)
    const outgoing = await uploadDraftFiles(content, conversation.id, (file) =>
      uploadAttachment(connection, conversation.id, executorID!, file)
    )
    // 2. 提交第一条输入；失败时保留正文和目标对话的附件。
    let submitted = false
    try {
      await submitFirstInput.mutateAsync({
        conversation_id: conversation.id,
        input_id: inputID,
        mode: "normal",
        content: outgoing,
      })
      submitted = true
    } catch (error) {
      notifyFailure(error, t)
    }
    // 3. 迁移完整剩余草稿，再跳到新对话。
    const draft = getDraft(serverID, draftID)
    const sentItems = new Map(
      content.map((item, index) => [item, outgoing[index]])
    )
    const nextDraft = submitted
      ? removeSentContent(draft, content)
      : {
          content: draft.content.map((item) => sentItems.get(item) ?? item),
          inputID: draft.inputID,
        }
    setDraft(serverID, conversation.id, nextDraft)
    clearDraft(serverID, draftID)
    if (forkFrom && submitted)
      notifySuccess(t("conversationList.fork.success", { name: forkTitle }))
    if (forkBefore && !submitted) notifyInfo(t("conversation.rewind.success"))
    void navigate({
      pathname: getConversationPath(serverID, conversation.id),
      search: forkFrom
        ? getConversationListSearch(routeLocation.search)
        : undefined,
    })
    return true
  }

  const serverSelect = showServerField && (
    <Select
      value={connection.entry.url}
      onValueChange={(url) => {
        if (url) selectServer(url)
      }}
    >
      <SelectTrigger
        id={serverFieldID}
        aria-label={t("conversationList.newServer")}
        className={isMobile ? "w-full min-w-0" : "max-w-1/3 min-w-0"}
      >
        <SelectValue className="min-w-0">
          <ServerIcon aria-hidden />
          <span className="truncate">{serverName}</span>
        </SelectValue>
      </SelectTrigger>
      <SelectContent align="start" alignItemWithTrigger={false}>
        <SelectGroup>
          {servers.map((entry) => (
            <SelectItem key={entry.url} value={entry.url}>
              {getServerDisplay(entry).name}
            </SelectItem>
          ))}
        </SelectGroup>
      </SelectContent>
    </Select>
  )
  return (
    // 页面占满内容区域，输入框贴着底部。
    <div ref={swipeRegion} className="flex min-h-0 flex-1 flex-col">
      <h1 className="sr-only">{t("conversationList.newConversation")}</h1>
      <div className="mt-auto px-3 pb-3 md:px-6">
        <div className="mx-auto flex w-full max-w-3xl flex-col gap-2">
          {executors.isError && shouldShowLoadError(executors.error) && (
            <RequestError
              error={executors.error}
              onRetry={() => void executors.refetch()}
            />
          )}
          {!isReady &&
            forkRecord.isError &&
            shouldShowLoadError(forkRecord.error) && (
              <RequestError
                error={forkRecord.error}
                onRetry={() => void forkRecord.refetch()}
              />
            )}
          {/* 没有侧栏带来的位置时，等最近对话读完（成功或失败）再显示工作位置，不先显示默认值再跳成预填值 */}
          {(forkFrom
            ? isReady
            : routePreset || recentConversations.isFetched) && (
            <div className="flex items-start gap-2">
              <div className="min-w-0 flex-1">
                <WorkLocationFields
                  leadingField={
                    isMobile && serverSelect ? (
                      <Field className="gap-1">
                        <FieldLabel htmlFor={serverFieldID} className="text-ui">
                          {t("conversationList.newServer")}
                        </FieldLabel>
                        {serverSelect}
                      </Field>
                    ) : (
                      serverSelect
                    )
                  }
                  executors={executorList}
                  location={location}
                  inDrawer={isMobile}
                  summaryServerName={showServerField ? serverName : undefined}
                />
              </div>
              {agent && (
                <ImportSessionDialog
                  key={agent.name}
                  agent={agent}
                  executorID={executorID}
                  resolveDirectory={location.resolveDirectory}
                />
              )}
            </div>
          )}
          <Composer
            serverID={serverID}
            draftID={draftID}
            isReady={isReady}
            externalAgent={agent}
            forkOrigin={
              forkFrom
                ? {
                    title: forkTitle,
                    rewind: !!forkBefore,
                    onRemove: handleRemoveFork,
                  }
                : undefined
            }
            onCreateAndSubmit={handleCreateAndSubmit}
            sessionControls={
              <SessionControls
                agentName={newConversationAgentName}
                value={model}
                scope={scope}
                onChange={(next) => {
                  if (
                    next.ref.provider_id !== model?.ref.provider_id ||
                    next.ref.model_id !== model.ref.model_id
                  )
                    setDraft(serverID, draftID, {
                      model: next,
                      externalOptions: [],
                    })
                  else setDraft(serverID, draftID, { model: next })
                }}
                externalOptions={agent ? probe.data : undefined}
                onRefreshOptions={
                  agent
                    ? () => {
                        void client
                          .fetchQuery({
                            queryKey: optionsKey,
                            queryFn: () => fetchOptions(true),
                          })
                          .catch(() => undefined)
                      }
                    : undefined
                }
                onOption={(next) =>
                  setDraft(serverID, draftID, {
                    externalOptions: [
                      ...choices.filter(
                        (o) => o.id !== next.id || o.kind !== next.kind
                      ),
                      next,
                    ],
                  })
                }
              />
            }
            skillTarget={{
              agentName: newConversationAgentName,
              executorSettings,
            }}
          />
        </div>
      </div>
    </div>
  )
}

// 新对话的 Executor 设置：用户选过或预填了 Executor 时记为默认；有工作目录时记在这个 Executor 下，没有时用它的默认根目录
function getExecutorSettings(
  defaultExecutorID: string | undefined,
  executorID: string | undefined,
  workDirectory: string | undefined
): ExecutorSettings {
  return {
    default_executor_id: defaultExecutorID,
    workspace_directories:
      executorID && workDirectory ? { [executorID]: workDirectory } : undefined,
  }
}
