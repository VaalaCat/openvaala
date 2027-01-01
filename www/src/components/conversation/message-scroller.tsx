import { useDefaultExecutorID } from "@/lib/item-renderers"
import { useVisibleConversationStore } from "@/lib/conversation-message-stores"
import { useIsMobile } from "@/hooks/use-mobile"
import type { ReplyTarget } from "@/lib/workspace/types"
import {
  revealReplyExcerpt,
  useLoadRevealTarget,
  resolveRevealItem,
  findMessageItem,
} from "./reveal-reply-excerpt"
import { CircleAlert, ListTree } from "lucide"
import { AnimatePresence, LayoutGroup, motion } from "motion/react"
import {
  memo,
  useCallback,
  useContext,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
  type RefObject,
} from "react"
import { BotIcon, BrainIcon, BracesIcon, WrenchIcon } from "lucide-react"
import type { WritableAtom } from "nanostores"
import { useStore } from "@nanostores/react"
import { useQuery } from "@tanstack/react-query"
import { useTranslation } from "react-i18next"
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip"
import { ImagePreviewStrip } from "@/components/base/image-preview"
import { RequestError } from "@/components/base/request-error"
import { RotatingText } from "@/components/base/rotating-text"
import { VirtualMessageList } from "@/components/base/virtual-message-list"
import { ItemHeader, ItemStatus } from "@/components/conversation/item-notice"
import { ItemView } from "@/components/conversation/item-view"
import { ProcessDetailsDrawer } from "@/components/conversation/process-details-drawer"
import { MessageRowBoundary } from "@/components/conversation/message-row-boundary"
import { TurnDivider } from "@/components/conversation/turn-divider"
import { useServerConnection } from "@/components/server-connection-provider"
import { Button } from "@/components/ui/button"
import { Collapsible, CollapsibleContent } from "@/components/ui/collapsible"
import { LatticeLoader } from "@/components/base/lattice-loader"
import {
  getTurnSavedDurations,
  type ViewItem,
  type TurnView,
} from "@/lib/api/conversation-items"
import type {
  FileLocation,
  GetTurnsResult,
  Turn,
  TurnID,
} from "@/lib/api/protocol.gen"
import type { ConversationSync } from "@/lib/api/conversation-sync"
import {
  getConversationImages,
  getMarkdownImageFilePath,
  getToolResultImages,
  ImageItemKeyContext,
} from "@/lib/conversation-images"
import { ImagePreviewSequenceContext } from "@/lib/image-preview-sequence"
import {
  ItemDisclosureContext,
  ToolTurnContext,
  ToolWorkspaceContext,
  getProcessFacts,
  getProcessActionText,
  getReplyKeysToCopy,
  getMessageSource,
  getMessageRowKey,
  type ItemRow,
  type MessageRow,
  type ItemDebugTarget,
  type TurnContentRow,
} from "@/lib/item-renderers"
import { turnsOptions } from "@/lib/query/session"
import { fileImageOptions } from "@/lib/query/files"
import { getSessionName } from "@/lib/session-tree"
import { getStringField, parseToolArguments } from "@/lib/tool-arguments"
import { shouldShowLoadError } from "@/lib/rpc-error"
import { cn } from "@/lib/utils"

// 订阅对话展示行、Turn 记录与展开选择，把 Agent 专属内容交给虚拟消息列表。
export function MessageScroller({
  $replyTarget,
  sync,
  isReady,
  loadingContent,
  isSubSession,
  canLoadEarlier = true,
  header,
  rows,
  readingMessages,
  submittedInputID,
  settleKeyboard,
  onInspect,
}: {
  $replyTarget: WritableAtom<ReplyTarget | undefined>
  sync: ConversationSync
  isReady: boolean
  loadingContent: ReactNode
  isSubSession: boolean
  // 是否允许向前加载更早的 Item？旁支只显示分叉之后的内容，开头已经显示出来后不再往前翻
  canLoadEarlier?: boolean
  // 消息列的第一行：和 Item 同宽同边距，排在所有行之前
  header?: ReactNode
  rows: MessageRow[]
  readingMessages: boolean
  submittedInputID?: string
  settleKeyboard?: RefObject<((height: number) => void) | null>
  onInspect(target: ItemDebugTarget): void
}) {
  const { t } = useTranslation()
  const connection = useServerConnection()
  const isMobile = useIsMobile()
  const workspace = useContext(ToolWorkspaceContext)?.workspace
  const items = useVisibleConversationStore(sync.$items, readingMessages)
  const replyTarget = useStore($replyTarget)
  const replyKeysToCopy = useMemo(() => getReplyKeysToCopy(items), [items])
  const hasEarlierItems = useStore(sync.$hasEarlierItems) && canLoadEarlier
  const turnViews = useVisibleConversationStore(sync.$turns, readingMessages)
  useLayoutEffect(() => {
    if (isReady) sync.markItemsPresented(items.filter(hasItemPresentation))
  }, [sync, items, isReady])
  // 1. 消息区按 Turn 分开保存展开选择，阅读与调试使用父层提供的同一批行。
  const [choicesByTurn, setChoicesByTurn] = useState<
    Record<string, TimelineChoiceValues | undefined>
  >({})
  const [detailsItemKey, setDetailsItemKey] = useState<string>()
  const [detailsOpen, setDetailsOpen] = useState(false)
  const openDetails = useCallback((itemKey: string) => {
    if (document.activeElement instanceof HTMLElement)
      document.activeElement.blur()
    setDetailsItemKey(itemKey)
    setDetailsOpen(true)
  }, [])
  const closeDetails = useCallback(() => setDetailsOpen(false), [])
  // 2. 手机工作区可能只是隐藏旧标签，选中别的标签时也关闭抽屉。
  useLayoutEffect(() => {
    if (!workspace || !detailsOpen) return
    return workspace.$selectedTabID.listen((tabID) => {
      if (!tabID || workspace.getConversationSync(tabID) !== sync)
        closeDetails()
    })
  }, [workspace, sync, detailsOpen, closeDetails])
  const chooseTurnOpen = useCallback(
    (turnID: string, key: string | string[], open: boolean) => {
      setChoicesByTurn((previous) => ({
        ...previous,
        [turnID]: {
          ...previous[turnID],
          ...Object.fromEntries(
            (Array.isArray(key) ? key : [key]).map((entry) => [entry, open])
          ),
        },
      }))
    },
    []
  )
  const chooseOutsideTurnOpen = useCallback(
    (key: string | string[], open: boolean) =>
      chooseTurnOpen(outsideTurnChoicesKey, key, open),
    [chooseTurnOpen]
  )
  const turnSavedDurations = useMemo(
    () => getTurnSavedDurations(items),
    [items]
  )
  const turnIDs = useMemo(
    () => rows.flatMap((row) => (row.kind === "turn" ? [row.turnID] : [])),
    [rows]
  )
  const historyGeneration = useStore(sync.$historyGeneration)
  const turns = useQuery({
    ...turnsOptions(
      connection,
      sync.conversationID,
      isReady ? sync.getFollowedSessionID() : "",
      turnIDs,
      historyGeneration
    ),
    enabled: readingMessages && isReady && turnIDs.length > 0,
    select: getTurnsByID,
  })

  const listRows = useMemo(
    () =>
      isReady
        ? rows.filter(
            (row) => row.kind === "turn" || hasItemPresentation(row.view)
          )
        : [],
    [isReady, rows]
  )
  const [isLoadingEarlier, setIsLoadingEarlier] = useState(false)
  const [earlierItemsError, setEarlierItemsError] = useState<unknown>()
  const syncRef = useRef(sync)
  const [readingTarget, setReadingTarget] = useState(sync)
  if (readingTarget !== sync) {
    setReadingTarget(sync)
    setChoicesByTurn({})
    setDetailsItemKey(undefined)
    setDetailsOpen(false)
    setIsLoadingEarlier(false)
    setEarlierItemsError(undefined)
  }
  useLayoutEffect(() => {
    syncRef.current = sync
  }, [sync])

  const isConnected = useStore(connection.$state) === "connected"
  const loadEarlierItems = useCallback(async () => {
    if (!isConnected || !isReady) return false
    setIsLoadingEarlier(true)
    try {
      await sync.loadEarlierItems()
      if (syncRef.current === sync) setEarlierItemsError(undefined)
      return true
    } catch (error) {
      if (syncRef.current === sync) setEarlierItemsError(error)
      return false
    } finally {
      if (syncRef.current === sync) setIsLoadingEarlier(false)
    }
  }, [sync, isConnected, isReady])
  const showEarlierError =
    !!earlierItemsError && shouldShowLoadError(earlierItemsError)
  const getImages = useCallback(
    () => getConversationImages(listRows, t("composer.image")),
    [listRows, t]
  )
  const followedSessionID = isReady ? sync.getFollowedSessionID() : ""
  const imageSequence = useMemo(
    () => ({
      getImages,
      renderSource(
        src: string,
        imageKey: string | undefined,
        render: (src: string) => ReactNode
      ) {
        const path = getMarkdownImageFilePath(src)
        if (!path) return render(src)
        const itemKey = imageKey?.split(":markdown:")[0]
        const item = items.find(({ key }) => key === itemKey)
        const turn = item && turns.data?.[item.turnID]
        const location = {
          conversation_id: turn?.conversation_id ?? sync.conversationID,
          session_id: turn?.session_id ?? followedSessionID,
          path,
        }
        return <ConversationFileImage location={location} render={render} />
      },
    }),
    [getImages, items, turns.data, sync.conversationID, followedSessionID]
  )

  const requestedItem =
    replyTarget && resolveRevealItem(items, replyTarget.itemID, hasEarlierItems)
  const location = useMemo(
    () =>
      requestedItem &&
      findMessageItem(listRows, requestedItem.key, {
        target: requestedItem,
        isPresented: hasItemPresentation,
      }),
    [listRows, requestedItem]
  )
  const targetID = location?.row.view.item.id
  const jumpRow = location?.index ?? -1
  useLoadRevealTarget(
    $replyTarget,
    replyTarget,
    readingMessages &&
      isReady &&
      isConnected &&
      !showEarlierError &&
      jumpRow < 0,
    hasEarlierItems && !requestedItem,
    items,
    sync,
    loadEarlierItems
  )
  const submittedRow =
    submittedInputID &&
    listRows.find((row) =>
      row.kind === "turn"
        ? row.items.some(({ item }) => item.id === submittedInputID)
        : row.view.item.id === submittedInputID
    )
  const jumpGroup = location?.group
  const jumpGroupKey = jumpGroup && "group:" + jumpGroup.key
  const jumpTurnID = jumpGroup?.turnID
  const revealReply = useMemo(
    () =>
      readingMessages && replyTarget && targetID && jumpRow >= 0
        ? {
            index: jumpRow,
            onMounted(row: HTMLElement, scroller: HTMLElement) {
              const item = row.querySelector<HTMLElement>(
                `[data-item-id="${CSS.escape(targetID)}"]`
              )
              if (!item?.getClientRects().length || item.closest("[hidden]"))
                return
              const destination = revealReplyExcerpt(
                scroller,
                item,
                replyTarget.excerpt
              )
              if (!destination) return
              if (jumpTurnID && jumpGroupKey)
                chooseTurnOpen(jumpTurnID, jumpGroupKey, true)
              $replyTarget.set(undefined)
              return destination
            },
          }
        : undefined,
    [
      $replyTarget,
      replyTarget,
      jumpTurnID,
      jumpGroupKey,
      jumpRow,
      readingMessages,
      targetID,
      chooseTurnOpen,
    ]
  )
  // 4. 抽屉从完整消息行取最新的 Item 与配对结果，不读取虚拟列表的 DOM。
  const detailsRow = useMemo(
    () =>
      detailsItemKey === undefined
        ? undefined
        : findMessageItem(listRows, detailsItemKey)?.row,
    [detailsItemKey, listRows]
  )
  return (
    <ImagePreviewSequenceContext value={imageSequence}>
      <VirtualMessageList
        settleKeyboard={settleKeyboard}
        reveal={revealReply}
        scrollToBottomKey={
          submittedRow ? getMessageRowKey(submittedRow) : undefined
        }
        rows={listRows}
        getRowKey={getMessageRowKey}
        renderRow={(row) =>
          row.kind === "turn" ? (
            <TurnTimeline
              turnID={row.turnID}
              rows={row.rows}
              replyKeyToCopy={replyKeysToCopy.get(row.turnID)}
              turn={turns.data?.[row.turnID]}
              turnView={turnViews[row.turnID]}
              isLoadingTurn={turns.isFetching && !turns.data?.[row.turnID]}
              savedDurationMs={turnSavedDurations.get(row.turnID)}
              sync={sync}
              isSubSession={isSubSession}
              choices={
                jumpGroupKey && row.turnID === jumpTurnID
                  ? { ...choicesByTurn[row.turnID], [jumpGroupKey]: true }
                  : (choicesByTurn[row.turnID] ?? noTimelineChoices)
              }
              chooseTurnOpen={chooseTurnOpen}
              onInspect={onInspect}
              onOpenDetails={isMobile ? openDetails : undefined}
            />
          ) : (
            <TimelineItem
              row={row}
              copyReply={row.view.key === replyKeysToCopy.get(row.view.turnID)}
              sync={sync}
              isSubSession={isSubSession}
              choices={
                choicesByTurn[outsideTurnChoicesKey] ?? noTimelineChoices
              }
              chooseOpen={chooseOutsideTurnOpen}
              onInspect={onInspect}
              onOpenDetails={isMobile ? openDetails : undefined}
            />
          )
        }
        fadeInRows={!!historyGeneration}
        header={
          <AnimatePresence initial={false} mode="popLayout">
            {isReady ? (
              <>
                {header}
                {rows.length === 0 && (
                  <p className="py-8 text-center text-body color-muted">
                    {t("conversation.empty")}
                  </p>
                )}
              </>
            ) : (
              <motion.div
                key="loading"
                exit={{ opacity: 0 }}
                transition={{
                  duration: historyGeneration ? 0.15 : 0,
                  ease: "easeOut",
                }}
              >
                {loadingContent}
              </motion.div>
            )}
          </AnimatePresence>
        }
        ariaLabel={t("conversation.messages")}
        earlier={{
          hasMore: isReady && hasEarlierItems,
          canLoad:
            isConnected && isReady && !isLoadingEarlier && !showEarlierError,
          load: loadEarlierItems,
          content: (retry) =>
            showEarlierError ? (
              <RequestError error={earlierItemsError} onRetry={retry} />
            ) : (
              <LatticeLoader
                aria-label={t("conversation.loadingEarlier")}
                className={isLoadingEarlier ? "color-muted" : "invisible"}
              />
            ),
        }}
        resetKey={sync}
      />
      {isMobile && detailsRow && (
        <ProcessDetailsDrawer
          key={detailsRow.view.key}
          open={detailsOpen}
          onOpenChange={setDetailsOpen}
          onClosed={() => setDetailsItemKey(undefined)}
          turn={turns.data?.[detailsRow.view.turnID]}
          row={detailsRow}
          sync={sync}
          isSubSession={isSubSession}
        />
      )}
    </ImagePreviewSequenceContext>
  )
}

// 从来源会话读取本地图，加载错误才提供重试。
function ConversationFileImage({
  location,
  render,
}: {
  location: FileLocation
  render: (src: string) => ReactNode
}) {
  const { t } = useTranslation()
  const connection = useServerConnection()
  const connected = useStore(connection.$state) === "connected"
  const query = useQuery({
    ...fileImageOptions(connection, location),
    enabled: connected && !!location.session_id,
  })
  const result = query.data
  if (result?.image)
    return render(`data:${result.image.mime};base64,${result.image.data}`)
  if (result)
    return (
      <span data-image-unavailable="" className="text-caption color-muted">
        {result.too_large ? t("files.large") : t("imagePreview.notImage")}
      </span>
    )
  if (query.isError)
    return (
      <span
        role="alert"
        className="inline-flex items-center gap-2 text-caption color-muted"
      >
        {t("imagePreview.failed")}
        <Button
          variant="ghost"
          size="sm"
          disabled={!connected || query.isFetching}
          onClick={() => void query.refetch()}
        >
          {t("common.actions.retry")}
        </Button>
      </span>
    )
  return <LatticeLoader className="color-muted" />
}

// 一组展开选择：key 是 "group:" 或 "item:" 开头的行标识，没选过时为 undefined
type TimelineChoiceValues = Record<string, boolean | undefined>

// 不属于任何 Turn 的 Item 的展开选择，保存在 choicesByTurn 的这个 key 下
const outsideTurnChoicesKey = ""

// 还没有展开选择的 Turn 共用的空选择
const noTimelineChoices: TimelineChoiceValues = {}

interface TimelineChoices {
  choices: TimelineChoiceValues
  chooseOpen: (key: string | string[], open: boolean) => void
  onInspect(target: ItemDebugTarget): void
  onOpenDetails?(itemKey: string): void
}

// Turn 从运行开始保留同一父节点，收起时只改变原位置记录的可见性。
const TurnTimeline = memo(function TurnTimeline({
  turnID,
  rows,
  replyKeyToCopy,
  turn,
  turnView,
  isLoadingTurn,
  savedDurationMs,
  sync,
  isSubSession,
  choices,
  chooseTurnOpen,
  onInspect,
  onOpenDetails,
}: Omit<TimelineChoices, "chooseOpen"> & {
  chooseTurnOpen: (
    turnID: string,
    key: string | string[],
    open: boolean
  ) => void
  turnID: string
  rows: TurnContentRow[]
  replyKeyToCopy?: string
  turn?: Turn
  turnView?: TurnView
  isLoadingTurn: boolean
  savedDurationMs?: number
  sync: ConversationSync
  isSubSession: boolean
}) {
  const { t } = useTranslation()
  // 1. 本轮的展开选择只写入本轮。
  const chooseOpen = useCallback(
    (key: string | string[], open: boolean) =>
      chooseTurnOpen(turnID, key, open),
    [chooseTurnOpen, turnID]
  )
  // 2. 读取本轮运行状态，提供 Turn 调试入口。
  const isRunning = (turnView?.status ?? turn?.status) === "running"
  const copyReplyKey = isRunning ? undefined : replyKeyToCopy
  const rawAction = useMemo(
    () => (
      <Tooltip>
        <TooltipTrigger
          render={
            <Button
              variant="ghost"
              size="icon"
              className="color-muted"
              aria-label={t("conversation.debug.inspect")}
              onClick={() => onInspect({ kind: "turn", turnID })}
            />
          }
        >
          <BracesIcon />
        </TooltipTrigger>
        <TooltipContent className="text-caption">
          {t("conversation.debug.inspect")}
        </TooltipContent>
      </Tooltip>
    ),
    [t, onInspect, turnID]
  )
  // 3. 相邻分组只保留一个标题，未合并的记录在原位置显示。
  const tailProcess = isRunning
    ? rows.findLast(
        (row) => row.kind === "group" || hasItemPresentation(row.view)
      )
    : undefined
  const content = rows.map((row) => {
    if (row.kind === "item")
      return (
        <TimelineItem
          key={row.view.key}
          row={row}
          sync={sync}
          isSubSession={isSubSession}
          choices={choices}
          chooseOpen={chooseOpen}
          onInspect={onInspect}
          onOpenDetails={onOpenDetails}
          copyReply={row.view.key === copyReplyKey}
        />
      )
    const key = row.key
    const isEnteringGroup = sync.isUnpresentedLiveItem(key)
    const groupRows = row.rows
    const isSingle = row.groupKind === "model_errors" && groupRows.length === 1
    const groupOpen =
      choices["group:" + key] ??
      groupRows.some((member) => choices["item:" + member.view.key] === true)
    // 未阅读的过程组只渲染摘要；读过的成员保留 DOM，收起不打断选择或滚动。
    const mountMembers =
      row.groupKind === "model_errors" ||
      choices["group:" + key] !== undefined ||
      groupRows.some(
        (member) => choices["item:" + member.view.key] !== undefined
      )
    const images = groupRows.flatMap((member) => {
      const result =
        member.toolResult?.item.tool_result ?? member.view.item.tool_result
      return getToolResultImages(member.view.key, result?.images)
    })
    return (
      <Collapsible
        key={key}
        render={
          <motion.div
            initial={isEnteringGroup ? { opacity: 0 } : false}
            animate={{ opacity: 1 }}
            transition={{ duration: 0.16, ease: "easeOut" }}
          />
        }
        open={isSingle || groupOpen}
        onOpenChange={(open) => chooseOpen("group:" + key, open)}
        className="flex min-w-0 flex-col gap-2"
      >
        <div
          data-anchor-key={"group:" + key}
          hidden={isSingle}
          className="flex min-w-0 flex-col gap-2"
        >
          <SummaryButton
            sync={sync}
            open={groupOpen}
            onOpenChange={(open) => chooseOpen("group:" + key, open)}
            rows={groupRows}
            isTurnRunning={isRunning}
            isTailGroup={row === tailProcess}
            isModelErrors={row.groupKind === "model_errors"}
          />
          {!groupOpen && <ImagePreviewStrip images={images} />}
        </div>
        <CollapsibleContent
          keepMounted
          className="process-disclosure-panel"
          data-fold-anchor={"group:" + key}
        >
          <div
            className={cn(
              "process-disclosure-content flex min-w-0 flex-col gap-2",
              !isSingle && "ml-2 border-l pl-2"
            )}
          >
            {mountMembers &&
              groupRows.map((itemRow) => (
                <TimelineItem
                  key={itemRow.view.key}
                  suppressEntrance={isEnteringGroup || !(isSingle || groupOpen)}
                  row={itemRow}
                  sync={sync}
                  isSubSession={isSubSession}
                  choices={choices}
                  chooseOpen={chooseOpen}
                  onInspect={onInspect}
                  onOpenDetails={onOpenDetails}
                  copyReply={itemRow.view.key === copyReplyKey}
                />
              ))}
          </div>
        </CollapsibleContent>
      </Collapsible>
    )
  })
  content.push(
    <MessageRowBoundary key="divider" record={turn ?? turnID}>
      <TurnDivider
        turnID={turnID}
        turn={turn}
        isLoadingTurn={isLoadingTurn}
        savedDurationMs={savedDurationMs}
        sync={sync}
        rawDataAction={rawAction}
      />
    </MessageRowBoundary>
  )
  return (
    <div
      data-turn-id={turnID}
      className="flex min-w-0 flex-col gap-4 [contain:layout_style]"
    >
      <ToolTurnContext value={turn}>{content}</ToolTurnContext>
    </div>
  )
})

// 原记录保留稳定 Item 标识，内容组件共用消息区按 ItemID 保存的展开选择。
const TimelineItem = memo(function TimelineItem({
  row,
  sync,
  isSubSession,
  choices,
  chooseOpen,
  onInspect,
  onOpenDetails,
  copyReply = false,
  suppressEntrance = false,
}: TimelineChoices & {
  row: ItemRow
  sync: ConversationSync
  isSubSession: boolean
  copyReply?: boolean
  suppressEntrance?: boolean
}) {
  // 1. 只在本条 Item 的选择变化时更新上下文，其他 Item 的流式通知不刷新它。
  const itemKey = row.view.key
  const key = "item:" + itemKey
  const choice = choices[key]
  const disclosure = useMemo(
    () => ({
      open: choice ?? false,
      isChosen: choice !== undefined,
      onOpenChange: (open: boolean) => chooseOpen(key, open),
      onInspect: () => onInspect({ kind: "item", key: itemKey }),
      onOpenDetails:
        onOpenDetails &&
        (row.view.item.kind !== "message" ||
          getMessageSource(row.view.item) === "agent")
          ? () => onOpenDetails(itemKey)
          : undefined,
    }),
    [choice, chooseOpen, itemKey, key, onInspect, onOpenDetails, row.view.item]
  )
  if (!hasItemPresentation(row.view)) return null
  return (
    <motion.div
      initial={
        !suppressEntrance && sync.isUnpresentedLiveItem(itemKey)
          ? { opacity: 0 }
          : false
      }
      animate={{ opacity: 1 }}
      transition={{ duration: 0.16, ease: "easeOut" }}
      data-item-id={row.view.item.id}
      data-item-key={row.view.key}
      data-anchor-key={key}
    >
      <ItemDisclosureContext value={disclosure}>
        <MessageRowBoundary
          record={row.view.item}
          result={row.toolResult?.item}
        >
          <ImageItemKeyContext value={row.view.key}>
            <ItemView
              view={row.view}
              toolResult={row.toolResult}
              sync={sync}
              isSubSession={isSubSession}
              copyReply={copyReply}
            />
          </ImageItemKeyContext>
        </MessageRowBoundary>
      </ItemDisclosureContext>
    </motion.div>
  )
})

// 这条 Item 是否已经有可显示的正文或标题？
function hasItemPresentation(view: ViewItem): boolean {
  // 1. 模型回复等待第一段正文或图片，其他 Item 从标题开始展示。
  if (view.item.kind !== "message" || getMessageSource(view.item) !== "reply")
    return true
  return (view.item.message?.content ?? []).some(
    (content) => content?.text?.text.trim() || content?.image
  )
}

// 聚合标题显示工具、思考和 Agent 消息数，当前动作与参数紧跟计数滚动切换。
function SummaryButton({
  sync,
  rows,
  isTurnRunning,
  isTailGroup,
  open,
  onOpenChange,
  isModelErrors = false,
}: {
  sync: ConversationSync
  rows: ItemRow[]
  isTurnRunning: boolean
  isTailGroup: boolean
  open: boolean
  onOpenChange: (open: boolean) => void
  isModelErrors?: boolean
}) {
  const { t } = useTranslation()
  // 1. 当前动作与整组状态从成员和所在位置计算。
  const facts = getProcessFacts(rows, isTurnRunning, isTailGroup)
  const isRunning = isTailGroup && !isModelErrors
  const action = isRunning ? facts.action : undefined
  const call = action?.view.item.tool_call
  const recipientID = call
    ? getStringField(parseToolArguments(call.arguments).value, "session_id")
    : undefined
  const sessionID = sync.getFollowedSessionID()
  const sessions = useStore(sync.$sessions, {
    keys: recipientID ? [sessionID, recipientID] : [sessionID],
  })
  const recipient = recipientID ? sessions[recipientID] : undefined
  const defaultExecutorID = useDefaultExecutorID()
  const actionText = getProcessActionText(action, t, {
    defaultExecutorID,
    recipientName: recipient
      ? recipient.session.parent_session_id && !recipient.session.task_name
        ? { code: recipient.session.agent_name || recipient.session.id }
        : getSessionName(recipient, t("conversation.session.root"))
      : undefined,
    agentName: sessions[sessionID]?.session.agent_name,
  })
  const label = isModelErrors
    ? t("conversation.modelError.title")
    : rows.some(({ view }) => view.item.kind === "encrypted_reasoning_rejected")
      ? t("conversation.notice.encryptedReasoningRejected")
      : t("conversation.notice.toolResult")
  // 2. 计数按固定类别排列，空计数和模型错误沿用原文案。
  const counts = isModelErrors
    ? []
    : (
        [
          {
            kind: "tool",
            count: facts.toolCount,
            labelKey: "conversation.process.tools",
            Icon: WrenchIcon,
          },
          {
            kind: "reasoning",
            count: facts.reasoningCount,
            labelKey: "conversation.process.reasoning",
            Icon: BrainIcon,
          },
          {
            kind: "agent-message",
            count: facts.agentMessageCount,
            labelKey: "conversation.process.messages",
            Icon: BotIcon,
          },
        ] as const
      )
        .filter(({ count }) => count > 0)
        .map(({ labelKey, ...entry }) => ({
          ...entry,
          text: t(labelKey, { count: entry.count }),
        }))
  const countSeparator = t("conversation.process.countSeparator")
  const countsLabel = counts.length
    ? counts.map(({ text }) => text).join(countSeparator)
    : label

  const exception = facts.hasFailures
    ? "failed"
    : facts.hasInterruptions
      ? "interrupted"
      : undefined
  return (
    <ItemHeader
      icon={isModelErrors ? CircleAlert : ListTree}
      className="process-summary-header"
      titleTooltip={false}
      title={
        <LayoutGroup>
          <span className="flex min-w-0 items-center gap-icon-label">
            <span
              data-process-counts=""
              className={cn(
                "relative grid h-lh max-w-full min-w-0 grid-cols-[minmax(0,1fr)] overflow-hidden tabular-nums",
                isRunning && "shrink-0 shimmer"
              )}
            >
              <span data-process-count-label="" className="sr-only select-none">
                {countsLabel}
              </span>
              {/* 3. 原位翻至历史文字；历史初次挂载直接显示文字。 */}
              <ProcessCountFaces running={isRunning} label={countsLabel}>
                {/* 类别变化时滚动整行，计数变化只滚动变化的数字。 */}
                <AnimatePresence initial={false}>
                  <motion.span
                    key={
                      counts.length
                        ? counts.map(({ kind }) => kind).join(" ")
                        : label
                    }
                    data-process-count-row=""
                    aria-hidden="true"
                    className="col-start-1 row-start-1 flex h-full min-w-0 items-center"
                    initial={{ y: "100%", opacity: 0 }}
                    animate={{ y: 0, opacity: 1 }}
                    exit={{ y: "-100%", opacity: 0 }}
                    transition={{ duration: 0.2, ease: [0.22, 1, 0.36, 1] }}
                  >
                    {counts.length ? (
                      counts.map(({ kind, count, text, Icon }, index) => {
                        const digits = String(count)
                        const digitOffset = text.indexOf(digits)
                        return (
                          <span
                            key={kind}
                            data-process-count={kind}
                            className="inline-flex h-full shrink-0 items-center"
                          >
                            <Icon />
                            <span data-process-count-times>×</span>
                            <span data-process-count-text>
                              {text.slice(0, digitOffset)}
                            </span>
                            <RotatingText
                              text={digits}
                              transitionKey={kind}
                              matchByPlaceValue
                            />
                            <span data-process-count-text>
                              {text.slice(digitOffset + digits.length)}
                              {index < counts.length - 1 && countSeparator}
                            </span>
                          </span>
                        )
                      })
                    ) : (
                      <span className="min-w-0 truncate">{label}</span>
                    )}
                  </motion.span>
                </AnimatePresence>
              </ProcessCountFaces>
            </span>
            <span className="min-w-0 overflow-hidden not-has-[[data-rotating-text]]:hidden">
              <motion.span
                layout="position"
                className="block h-lh"
                transition={{ duration: 0.16 }}
              >
                <RotatingText
                  text={actionText.flat()}
                  transitionKey={
                    action ? `${action.view.key}:${action.phase}` : ""
                  }
                  className="process-action"
                  exitDelayMs={800}
                  mode="replace"
                />
              </motion.span>
            </span>
          </span>
        </LayoutGroup>
      }
      status={
        !isModelErrors && exception ? (
          <ItemStatus
            state={exception}
            label={t(
              exception === "failed"
                ? "conversation.process.earlierFailure"
                : "conversation.tool.state.interrupted"
            )}
          />
        ) : undefined
      }
      tone={isModelErrors ? "destructive" : undefined}
      open={open}
      onOpenChange={onOpenChange}
    />
  )
}

// 历史面直接显示；只有同一组由实时转历史时才暂留实时面。
function ProcessCountFaces({
  running,
  label,
  children,
}: {
  running: boolean
  label: string
  children: ReactNode
}) {
  const [phase, setPhase] = useState({ running, exiting: false })
  if (phase.running !== running) {
    setPhase({ running, exiting: !running })
  }
  const liveRef = useRef<HTMLSpanElement>(null)
  const historyRef = useRef<HTMLSpanElement>(null)
  useLayoutEffect(() => {
    const live = liveRef.current
    const history = historyRef.current
    if (!phase.exiting || !live || !history) return
    let cancelled = false
    const finish = () => {
      if (!cancelled) setPhase({ running: false, exiting: false })
    }
    if (
      getComputedStyle(live).getPropertyValue("--process-wide").trim() === "1"
    ) {
      live.hidden = true
      queueMicrotask(finish)
      return () => {
        cancelled = true
        live.hidden = false
      }
    }
    live.dataset.flipping = ""
    const timing = {
      duration: 250,
      easing: "cubic-bezier(.22,1,.36,1)",
      fill: "both",
    } as const
    const flat = { transform: "translateY(0) rotateX(0)", opacity: 1 }
    const outgoing = live.animate(
      [flat, { transform: "translateY(-50%) rotateX(-90deg)", opacity: 0 }],
      timing
    )
    const incoming = history.animate(
      [{ transform: "translateY(50%) rotateX(90deg)", opacity: 0 }, flat],
      timing
    )
    outgoing.onfinish = finish
    return () => {
      cancelled = true
      outgoing.cancel()
      incoming.cancel()
      delete live.dataset.flipping
    }
  }, [phase.exiting])
  return (
    <>
      {(running || phase.exiting) && (
        <span
          ref={liveRef}
          data-process-face="live"
          aria-hidden="true"
          className="col-start-1 row-start-1 grid min-w-0 grid-cols-[minmax(0,1fr)]"
        >
          {children}
        </span>
      )}
      {!running && (
        <span
          ref={historyRef}
          data-process-face="history"
          aria-hidden="true"
          className="col-start-1 row-start-1 min-w-0 truncate"
        >
          {label}
        </span>
      )}
    </>
  )
}

// 按 Turn ID 索引一批 Turn 记录；批次变化时，查询的结构共享让内容没变的 Turn 沿用原对象。
function getTurnsByID(result: GetTurnsResult): Partial<Record<TurnID, Turn>> {
  // 1. 用 Turn ID 作为 key 生成普通对象。
  return Object.fromEntries(result.turns.map((turn) => [turn.id, turn]))
}
