import {
  getDefaultExecutorID,
  getSessionExecutorID,
} from "@/hooks/use-work-location"
import { NavigationButton } from "@/components/base/navigation-button"
import { motion } from "motion/react"
import { BrandIcon } from "@/components/base/brand-icon"
import { ConfigurationChangeDialog } from "@/components/base/configuration-change-dialog"
import { RequestError } from "@/components/base/request-error"
import { agentCatalogOptions } from "@/lib/query/agent-settings"
import { executorListOptions } from "@/lib/query/executor"
import { uploadAttachment } from "@/lib/attachments"
import {
  useCallback,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ComponentProps,
  type RefObject,
} from "react"
import { useMutation, useQuery } from "@tanstack/react-query"
import { useStore } from "@nanostores/react"
import type { ReadableAtom } from "nanostores"
import { useTranslation } from "react-i18next"
import { DetailPageState } from "@/components/base/detail-page-state"
import { Composer } from "@/components/conversation/composer"
import {
  ForkOriginNotice,
  type ForkOriginNoticeProps,
} from "@/components/conversation/fork-origin-notice"
import { MessageScroller } from "@/components/conversation/message-scroller"
import { TrajectoryView } from "@/components/conversation/trajectory-view"
import {
  ContextUsageButton,
  SessionControls,
} from "@/components/conversation/session-controls"
import { useServerConnection } from "@/components/server-connection-provider"
import {
  connectAppComposerKeyboard,
  isAppContainerViewport,
} from "@/lib/api/app-bridge"
import type { ConversationSync } from "@/lib/api/conversation-sync"
import {
  ErrorCodeSessionNotFound,
  type ItemID,
  type ModelSelection,
  type SessionID,
} from "@/lib/api/protocol.gen"
import {
  getConversationMessageStores,
  useVisibleConversationStore,
} from "@/lib/conversation-message-stores"
import { shouldShowForkOrigin } from "@/lib/fork-origin"
import {
  ToolWorkspaceContext,
  type ItemDebugTarget,
  type MessageRow,
} from "@/lib/item-renderers"
import { notifyFailure } from "@/lib/notify"
import { getConversationPath, getServerPath } from "@/lib/paths"
import { conversationOptions } from "@/lib/query/conversation"
import { RpcError, shouldShowLoadError } from "@/lib/rpc-error"
import { getSideConversationRows } from "@/lib/workspace/side-conversation"
import type { TabWorkspace } from "@/lib/workspace/tab-workspace"
import type { TabWorkspaceTab } from "@/lib/workspace/types"

// 主对话、子 Agent 和旁支标签页：消息区和输入框；详情放在工作区右边的右栏里。
// 子 Agent 只读，输入框的位置放模型和上下文用量。
// 旁支只显示分叉之后的内容，第一行写明从哪条对话分出；分叉出来的主对话在历史最前面写明来源。
// 对话里已经有内容时输入框支持 /btw，旁支里不支持
export function ConversationTab({
  workspace,
  tabID,
  tab,
  onInspect,
}: {
  workspace: TabWorkspace
  tabID: string
  tab: Extract<
    TabWorkspaceTab,
    { kind: "main" | "sub-agent" | "side-conversation" }
  >
  onInspect(
    tabID: string,
    sync: ConversationSync,
    target: ItemDebugTarget,
    fromTrajectory?: boolean
  ): void
}) {
  const { t } = useTranslation()
  const connection = useServerConnection()
  const sync = workspace.getConversationSync(tabID)
  if (!sync) throw new Error("conversation tab has no sync: " + tabID)
  const sessionID = tab.kind === "sub-agent" ? tab.sessionID : undefined
  const syncState = useStore(sync.$syncState)
  const hasInitialData = sync.hasInitialData()
  const isReady = syncState === "synced"
  const isConnected = useStore(connection.$state) === "connected"
  const rootSessionID = useStore(sync.$rootSessionID)
  const followedSessionID = hasInitialData
    ? sync.getFollowedSessionID()
    : (sessionID ?? rootSessionID ?? "")
  const { $messageRows, $hasItems } = getConversationMessageStores(sync)
  const trajectory =
    useStore(workspace.$trajectoryTabs, { keys: [tabID] })[tabID] ?? false
  const [hasTrajectory, setHasTrajectory] = useState(false)
  const [submittedInputID, setSubmittedInputID] = useState<ItemID>()
  if (trajectory && !hasTrajectory) setHasTrajectory(true)
  const pane = useRef<HTMLDivElement>(null)
  const footer = useRef<HTMLDivElement>(null)
  const settleMessageKeyboard = useComposerKeyboard(
    pane,
    footer,
    workspace,
    tabID,
    !sessionID,
    hasTrajectory
  )
  useLayoutEffect(() => {
    const layout = pane.current
    const input = footer.current
    if (!trajectory || !layout || !input) return
    const measure = () => {
      layout.style.setProperty(
        "--trajectory-footer-height",
        `${input.offsetHeight}px`
      )
    }
    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(input)
    return () => {
      observer.disconnect()
      layout.style.removeProperty("--trajectory-footer-height")
    }
  }, [trajectory])
  const hasItems = useStore($hasItems)
  const inspectTabItem = useCallback(
    (target: ItemDebugTarget) => onInspect(tabID, sync, target),
    [onInspect, tabID, sync]
  )
  // 主对话标签页读对话记录里的分叉来源；旁支指回主对话标签页；子 Agent 没有来源提示
  const conversation = useQuery(
    conversationOptions(connection, sync.conversationID)
  )
  const forkedFromID = conversation.data?.conversation.forked_from_id
  const forkOrigin: ForkOriginNoticeProps | undefined =
    tab.kind === "side-conversation"
      ? {
          kind: "side-conversation",
          sourceConversationID: workspace.conversationID,
          onOpenSource: () => workspace.openMain(),
        }
      : tab.kind === "main" && forkedFromID
        ? { kind: "fork", sourceConversationID: forkedFromID }
        : undefined
  const sessionInfo = useStore(sync.$sessions, { keys: [followedSessionID] })[
    followedSessionID
  ]
  const agents = useQuery(agentCatalogOptions(connection))
  const executors = useQuery(executorListOptions(connection))
  const external = sessionInfo?.session.external
  const agent = external
    ? (agents.data?.agents?.find(
        (a) => a.name === sessionInfo.session.agent_name
      ) ?? {
        name: sessionInfo.session.agent_name,
        type: external.agent_type,
        icon: "",
      })
    : undefined
  const externalState = useStore(sync.$externalState)
  const restoring = useStore(sync.$restoring)
  const restoreError = useStore(sync.$restoreError)
  const detached = sessionInfo?.session.detached_conversation_id
  const scope = {
    conversation_id: sync.conversationID,
    session_id: followedSessionID,
  }
  const onError = (error: unknown) => notifyFailure(error, t)
  const setModel = useMutation({
    mutationFn: (model: ModelSelection) =>
      connection.call("session/setModel", { ...scope, model }),
    onError,
  })
  const setOption = useMutation({
    mutationFn: (
      option: import("@/lib/api/protocol.gen").ExternalOptionSelection
    ) => connection.call("session/setOption", { ...scope, ...option }),
    onError,
  })
  const reload = useMutation({
    mutationFn: () => sync.reloadSession(followedSessionID),
    onError,
  })
  const externalModel = externalState.options?.model?.current_value || "default"
  const settings = conversation.data?.conversation.executor_settings
  const defaultID =
    conversation.data &&
    getDefaultExecutorID(settings, executors.data?.executors)
  const sessionExecutorID = getSessionExecutorID(
    external?.executor_id,
    settings,
    executors.data?.executors
  )
  // 1. 当前驱动内直接切模型，换外部驱动时确认交接。
  type SwitchTarget = { agentName: string; model: ModelSelection }
  const [target, setTarget] = useState<SwitchTarget>()
  const switchAgent = useMutation({
    mutationFn: ({ agentName, model }: SwitchTarget) =>
      sync.setAgent(agentName, model),
    onSuccess: () => setTarget(undefined),
    onError: (error) => {
      if (!target) onError(error)
    },
  })
  const running = !!sessionInfo?.active_turn_id
  const blocked =
    !sessionInfo ||
    !isReady ||
    !isConnected ||
    !!detached ||
    switchAgent.isPending
  const sessionControls = (
    <>
      <SessionControls
        key={sessionInfo?.session.agent_name}
        agentName={sessionInfo?.session.agent_name}
        scope={scope}
        catalogScope={{
          executor_id: sessionExecutorID,
          cwd:
            external?.cwd ||
            settings?.workspace_directories?.[sessionExecutorID ?? ""],
        }}
        running={running}
        value={
          agent
            ? { ref: { provider_id: agent.name, model_id: externalModel } }
            : sessionInfo?.session.model
        }
        onChange={(model, nextAgent) => {
          if (nextAgent && nextAgent !== sessionInfo?.session.agent_name) {
            if (running || blocked) return
            switchAgent.reset()
            if (
              external ||
              agents.data?.agents.some(
                (a) => a.name === nextAgent && a.type === "acp"
              )
            )
              setTarget({ agentName: nextAgent, model })
            else switchAgent.mutate({ agentName: nextAgent, model })
          } else if (agent)
            setOption.mutate({ kind: "model", value: model.ref.model_id })
          else setModel.mutate(model)
        }}
        externalOptions={externalState.options}
        onOption={setOption.mutate}
        disabled={blocked}
      />
      <ConfigurationChangeDialog
        open={!!target}
        onOpenChange={(open) => {
          if (!open) setTarget(undefined)
        }}
        title={t("sessionAgent.title", { agent: target?.agentName })}
        description={t("sessionAgent.description")}
        confirmLabel={t("sessionAgent.confirm")}
        pending={switchAgent.isPending}
        confirmDisabled={blocked || running}
        onConfirm={() => {
          if (target) switchAgent.mutate(target)
        }}
        preview={
          switchAgent.isError ? (
            <RequestError error={switchAgent.error} />
          ) : running ? (
            t("sessionAgent.running")
          ) : undefined
        }
      />
    </>
  )
  const contextUsage = (
    <ContextUsageButton
      sync={sync}
      sessionInfo={sessionInfo}
      canCompact={!sessionID && !external}
      disabled={!sessionInfo || !isReady || !isConnected}
    />
  )
  return (
    // 消息区占满标签页，滚动条贴着右边。
    <div
      ref={pane}
      data-conversation-pane
      data-trajectory-pane={trajectory || undefined}
      className="flex h-full min-h-0 flex-1 flex-col"
    >
      <ToolWorkspaceContext
        value={{
          workspace,
          session: sessionInfo?.session,
          settings,
          defaultExecutorID: defaultID,
          executors: executors.data?.executors,
        }}
      >
        <div
          hidden={trajectory}
          className="conversation-reading min-h-0 flex-1 flex-col"
        >
          <ConversationMessages
            settleKeyboard={settleMessageKeyboard}
            readingMessages={!trajectory}
            submittedInputID={submittedInputID}
            $replyTarget={workspace.getReplyTarget(tabID)}
            sync={sync}
            isReady={
              hasInitialData &&
              syncState !== "failed" &&
              !restoring &&
              !detached
            }
            loadingContent={
              detached ? (
                <div className="flex items-center gap-2 py-4 text-body color-muted">
                  {t("externalSession.detached")}
                  <NavigationButton
                    className="text-link"
                    to={getConversationPath(sync.serverID, detached)}
                  >
                    {t("externalSession.openDetached")}
                  </NavigationButton>
                </div>
              ) : restoreError ? (
                <div className="py-4">
                  <RequestError
                    title={t("externalSession.failed")}
                    error={new Error(restoreError)}
                    retryLabel={t("externalSession.reload")}
                    retryDisabled={reload.isPending}
                    onRetry={() => reload.mutate()}
                  />
                </div>
              ) : restoring ? (
                <motion.div
                  initial={{ opacity: 0 }}
                  animate={{ opacity: 1 }}
                  exit={{ opacity: 0 }}
                  transition={{ duration: 0.15, ease: "easeOut" }}
                  className="flex items-center gap-2 py-4 text-body color-muted"
                >
                  <BrandIcon
                    icon={agent?.icon ?? ""}
                    className="animate-pulse"
                  />
                  {t("externalSession.restoring")}
                </motion.div>
              ) : (
                <ConversationContentState
                  sync={sync}
                  sessionID={sessionID}
                  onRetry={() => workspace.restartConversationSync(tabID)}
                />
              )
            }
            isSubSession={!!sessionID}
            $messageRows={$messageRows}
            forkOrigin={forkOrigin}
            boundaryItemID={
              tab.kind === "side-conversation" ? tab.boundaryItemID : undefined
            }
            onInspect={inspectTabItem}
          />
        </div>
        {(hasTrajectory || trajectory) && (
          <TrajectoryView
            sync={sync}
            active={trajectory}
            viewport={workspace.getTrajectoryViewport(tabID)}
            $replyTarget={workspace.getReplyTarget(tabID)}
            onSelectStep={(key) =>
              onInspect(tabID, sync, { kind: "item", key }, true)
            }
            onBack={() => workspace.$trajectoryTabs.setKey(tabID, undefined)}
            onOpenMessage={(id) => workspace.revealConversationItem(tabID, id)}
          />
        )}
        <div
          ref={footer}
          className="conversation-footer flex shrink-0 bg-background"
        >
          <div className="relative z-10 min-w-0 flex-1">
            <div className="mx-auto w-full max-w-3xl px-3 pb-3 md:px-6">
              <div
                data-message-footer
                className="[&:has(>[data-docked])>:not([data-docked])]:hidden"
              >
                {sessionID ? (
                  <div className="flex items-center gap-4 py-2">
                    {sessionControls}
                    {contextUsage}
                  </div>
                ) : (
                  <Composer
                    onInputSubmitted={setSubmittedInputID}
                    serverID={sync.serverID}
                    conversationID={sync.conversationID}
                    sync={sync}
                    isReady={isReady}
                    isRunning={!!sessionInfo?.active_turn_id}
                    externalAgent={agent}
                    commands={externalState.commands}
                    supportsSteer={externalState.capabilities?.supports_steer}
                    uploadFile={(file) => {
                      const executor = sessionExecutorID
                      if (!executor)
                        return Promise.reject(
                          new Error(t("workLocation.executor"))
                        )
                      return uploadAttachment(
                        connection,
                        sync.conversationID,
                        executor,
                        file
                      )
                    }}
                    sessionControls={sessionControls}
                    contextUsage={contextUsage}
                    onSideConversation={
                      tab.kind === "main" &&
                      hasItems &&
                      (!external ||
                        (externalState.capabilities
                          ?.supports_ephemeral_session &&
                          !externalState.commands?.some(
                            (command) => command.name === "btw"
                          )))
                        ? async (question) => {
                            await workspace.openSideConversation(question)
                          }
                        : undefined
                    }
                    autoFocus={
                      tab.kind === "side-conversation" && !tab.question
                    }
                  />
                )}
              </div>
            </div>
          </div>
          <div
            aria-hidden
            className="[scrollbar-gutter:stable] overflow-y-hidden"
          />
        </div>
      </ToolWorkspaceContext>
    </div>
  )
}

function useComposerKeyboard(
  paneRef: RefObject<HTMLElement | null>,
  footerRef: RefObject<HTMLElement | null>,
  workspace: TabWorkspace,
  tabID: string,
  enabled: boolean,
  hasTrajectory: boolean
) {
  const settleMessages = useRef<(height: number) => void>(null)
  const initializeTrajectory = useRef<() => void>(null)
  useLayoutEffect(() => {
    const pane = paneRef.current
    const footer = footerRef.current
    if (!enabled || !pane || !footer) return
    let frame = 0
    let lift = 0
    const trajectoryLayers = ".trajectory-main, .trajectory-list-end"
    const setLift = (selector: string) => {
      for (const layer of pane.querySelectorAll<HTMLElement>(selector))
        layer.style.setProperty("--composer-keyboard-lift", `${lift}px`)
    }
    const settle = (height: number) => {
      settleMessages.current?.(height)
      pane.style.setProperty("--composer-keyboard-settled", `${height}px`)
      footer.style.setProperty(
        "--composer-menu-room",
        `${Math.max(0, pane.clientHeight - footer.offsetHeight - height - 8)}px`
      )
    }
    const keyboard = connectAppComposerKeyboard((height) => {
      cancelAnimationFrame(frame)
      lift = height ?? 0
      pane.style.setProperty("--trajectory-keyboard-lift", `${lift}px`)
      setLift(
        `[data-message-dock], [data-slot="message-scroller"] > div > section, ${trajectoryLayers}`
      )
      footer.style.translate = height === undefined ? "" : `0 ${-lift}px`
      if (height === undefined) {
        settle(0)
        pane.removeAttribute("data-composer-keyboard")
        if (!document.querySelector("[data-composer-keyboard]"))
          document.documentElement.removeAttribute(
            "data-composer-keyboard-open"
          )
      } else {
        if (!pane.hasAttribute("data-composer-keyboard")) {
          pane.setAttribute("data-composer-keyboard", "")
          // 根节点只在键盘状态切换时更新，不随消息行挂载重新匹配。
          document.documentElement.setAttribute(
            "data-composer-keyboard-open",
            ""
          )
        }
        // 没有动画结束事件：连续几帧没有新高度时才调整布局。
        let quietFrames = 0
        const wait = () => {
          if (++quietFrames === 3) settle(height)
          else frame = requestAnimationFrame(wait)
        }
        frame = requestAnimationFrame(wait)
      }
    })
    if (!keyboard) return
    initializeTrajectory.current = () => setLift(trajectoryLayers)

    const isComposer = (element: EventTarget | null) =>
      element instanceof HTMLElement &&
      pane.contains(element) &&
      element.hasAttribute("data-conversation-input")
    const onFocus = (event: FocusEvent) => {
      if (isComposer(event.target)) keyboard.setFocus("composer")
      else if (
        event.target instanceof HTMLElement &&
        (event.target.matches(
          "input:not([type=button], [type=checkbox], [type=radio], [type=range], [type=file]), textarea"
        ) ||
          event.target.isContentEditable)
      )
        keyboard.setFocus("other")
    }
    const onBlur = (event: FocusEvent) => {
      if (isComposer(event.target) && !isComposer(event.relatedTarget))
        keyboard.setFocus("blur")
    }
    const stop = workspace.$selectedTabID.listen((selected) => {
      if (selected !== tabID) keyboard.setFocus("other")
    })
    const listeners = new AbortController()
    document.addEventListener("focusin", onFocus, { signal: listeners.signal })
    pane.addEventListener("focusout", onBlur, { signal: listeners.signal })
    if (isComposer(document.activeElement)) keyboard.setFocus("composer")
    return () => {
      stop()
      listeners.abort()
      keyboard.close()
      initializeTrajectory.current = null
    }
  }, [enabled, paneRef, footerRef, workspace, tabID])
  useLayoutEffect(() => {
    if (hasTrajectory) initializeTrajectory.current?.()
  }, [hasTrajectory])
  return enabled && isAppContainerViewport() ? settleMessages : undefined
}

// 消息区订阅展示行，正文更新只进入阅读区域；给了 boundaryItemID（旁支）时只显示从它那一轮开始的行；
// 给了 forkOrigin 时，在条件满足的历史顶部显示分叉来源提示。
function ConversationMessages({
  $messageRows,
  boundaryItemID,
  forkOrigin,
  ...props
}: Omit<
  ComponentProps<typeof MessageScroller>,
  "rows" | "canLoadEarlier" | "header"
> & {
  $messageRows: ReadableAtom<MessageRow[]>
  boundaryItemID?: ItemID
  forkOrigin?: ForkOriginNoticeProps
}) {
  // 1. 读取消息区与调试共用的展示行，旁支截掉继承来的历史。
  const allRows = useVisibleConversationStore(
    $messageRows,
    props.readingMessages
  )
  const hasEarlierItems = useStore(props.sync.$hasEarlierItems)
  const rows = useMemo(
    () =>
      boundaryItemID
        ? getSideConversationRows(allRows, boundaryItemID)
        : allRows,
    [allRows, boundaryItemID]
  )
  // 2. 旁支的开头还没出现时才允许往前翻（旁支很长、开头不在最近一页里），出现后不再往前翻。
  return (
    <MessageScroller
      {...props}
      header={
        forkOrigin &&
        shouldShowForkOrigin(forkOrigin.kind, rows, hasEarlierItems) ? (
          <ForkOriginNotice {...forkOrigin} />
        ) : undefined
      }
      rows={rows}
      canLoadEarlier={!boundaryItemID || rows.length === 0}
    />
  )
}

// 在消息位置展示首次同步、资源不存在或业务错误。
function ConversationContentState({
  sync,
  sessionID,
  onRetry,
}: {
  sync: ConversationSync
  sessionID?: SessionID
  onRetry(): void
}) {
  // 1. 子 Session 不存在时提供返回主 Session 的入口，对话不存在时提供回到新对话页的入口。
  const { t } = useTranslation()
  const syncError = useStore(sync.$syncError)
  const isSessionMissing =
    !!sessionID &&
    syncError instanceof RpcError &&
    syncError.code === ErrorCodeSessionNotFound
  return (
    <DetailPageState
      embedded
      id={sync.conversationID}
      title={t("common.loading")}
      entity={t(
        isSessionMissing ? "conversation.session.entity" : "conversation.entity"
      )}
      parents={[]}
      notFoundReturn={{
        to: isSessionMissing
          ? getConversationPath(sync.serverID, sync.conversationID)
          : getServerPath(sync.serverID),
        label: t(
          isSessionMissing
            ? "conversation.session.backToRoot"
            : "conversation.backToNewConversation"
        ),
      }}
      missingIdText=""
      shouldShowError={shouldShowLoadError}
      query={{ error: syncError, refetch: onRetry }}
    >
      {() => null}
    </DetailPageState>
  )
}
