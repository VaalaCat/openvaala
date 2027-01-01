import { cn, formatByteSize } from "@/lib/utils"
import type { AgentToolProgress } from "@/lib/api/protocol.gen"
import { useDefaultExecutorID } from "@/lib/item-renderers"
import { SummaryParts } from "@/components/base/summary-parts"
import { ImagePreviewStrip } from "@/components/base/image-preview"
import { getToolResultImages } from "@/lib/conversation-images"
import { JsonView } from "@/components/base/json-view"
import { OutputBlock } from "@/components/base/output-block"
import {
  createElement,
  useCallback,
  useContext,
  useMemo,
  useSyncExternalStore,
  type ComponentProps,
  type ReactNode,
} from "react"
import type { ParseKeys } from "i18next"
import { CheckIcon, ImageIcon, TriangleAlertIcon } from "lucide-react"
import {
  Bot,
  CircleSlash,
  Clock,
  Copy,
  FilePen,
  FileText,
  History,
  Mail,
  Send,
  Search,
  Terminal,
  Users,
  Wrench,
} from "lucide"
import { MorphIcon } from "morphicons/react"
import { useStore } from "@nanostores/react"
import { listenKeys } from "nanostores"
import { useTranslation } from "react-i18next"
import { Collapsible, CollapsibleContent } from "@/components/ui/collapsible"
import {
  DetailSection,
  DisclosureTrigger,
  ItemHeader,
  ItemStatus,
} from "@/components/conversation/item-notice"
import {
  ItemDisclosureContext,
  useItemDisclosure,
  ToolWorkspaceContext,
  ToolTurnContext,
  getToolActionLabel,
  getToolCallState,
  getToolRenderer,
  isUnknownToolOutcome,
  type ToolCallState,
  type ToolRendererProps,
} from "@/lib/item-renderers"
import {
  getArrayField,
  getCopyFileRoute,
  getNumberField,
  getToolFileSource,
  getToolFileLocation,
  getStringField,
  getToolArgumentPreview,
  isTextResultTool,
  normalizeToolName,
  toolActionKeys,
  unpackMCPToolContent,
} from "@/lib/tool-arguments"

// 工具真实状态的颜色和文案。
const toolCallStates = {
  generating: {
    tone: undefined,
    labelKey: "conversation.tool.state.generating",
  },
  running: { tone: undefined, labelKey: "conversation.tool.state.running" },
  succeeded: { tone: undefined, labelKey: undefined },
  failed: { tone: "destructive", labelKey: "conversation.tool.state.failed" },
  interrupted: {
    tone: "warning",
    labelKey: "conversation.tool.state.interrupted",
  },
} as const satisfies Record<
  ToolCallState,
  { tone?: "warning" | "destructive"; labelKey?: ParseKeys }
>

// 工具卡：按工具名查 toolRenderers，交给对应工具的显示组件
export function ToolCallView({
  isStreaming,
  isTurnRunning,
  ...props
}: Omit<ToolRendererProps, "state"> & {
  isStreaming: boolean
  isTurnRunning: boolean
}) {
  // 1. 解包 MCP 结果，用同一份内容判断状态并渲染卡片。
  const { call, result } = props
  const name = normalizeToolName(call.name)
  const content = unpackMCPToolContent(name, result?.content)
  const state = getToolCallState(
    call,
    result,
    isStreaming,
    isTurnRunning,
    content
  )
  const scope = useContext(ToolWorkspaceContext)
  const turn = useContext(ToolTurnContext)
  const fileSource =
    scope?.session && scope.settings && scope.executors
      ? getToolFileSource(
          scope.session,
          turn,
          scope.settings,
          scope.executors,
          result,
          getStringField(props.arguments.value, "executor"),
          call.name
        )
      : undefined
  const blocks = Array.isArray(content)
    ? content
    : getArrayField(content, "content")
  const showRawResult =
    Object.hasOwn(toolActionKeys, name) &&
    name !== "spawn_agent" &&
    !isTextResultTool(name) &&
    (typeof content === "string" ||
      getStringField(blocks[0], "type") !== undefined)
  return createElement(showRawResult ? ToolCard : getToolRenderer(name), {
    ...props,
    fileSource,
    workspace: scope?.workspace,
    result:
      result && content !== result.content ? { ...result, content } : result,
    state,
  })
}

// 文件位置不足时保留原文；可跳转的路径单独接受键盘和鼠标操作。
export function ToolFilePath({
  path,
  location,
  workspace,
}: Pick<ToolRendererProps, "workspace"> & {
  path: string
  location: ReturnType<typeof getToolFileLocation>
}) {
  if (!location || !workspace) return <>{path}</>
  return (
    <button
      type="button"
      className="inline text-link"
      onClick={() => workspace.openFile(location)}
    >
      {path}
    </button>
  )
}

// 工具 Item 在标题显示参数摘要，展开后显示完整参数、结果和来源。
export function ToolCard({
  call,
  arguments: parsedArguments,
  result,
  state,
  viewKey,
  fileSource,
  workspace,
  argumentSummary,
  resultSummary,
  sync,
  displayedArguments = [],
  target,
  children,
}: ToolRendererProps & {
  argumentSummary?: ReactNode
  resultSummary?: ReactNode
  displayedArguments?: string[]
  target?: ReactNode
  children?: ReactNode
}) {
  // 1. 读取真实状态、工具身份和消息区保存的展开选择。
  const { t, i18n } = useTranslation()
  const disclosure = useItemDisclosure()
  const { tone, labelKey } = toolCallStates[state]
  const name = normalizeToolName(call.name)
  const value = parsedArguments.value
  const defaultID = useDefaultExecutorID()
  const sourceID = result?.executor ?? getStringField(value, "executor")
  const executor =
    name !== "code_exec" && sourceID !== defaultID ? sourceID : undefined
  const icons: Record<string, ComponentProps<typeof MorphIcon>["icon"]> = {
    bash: Terminal,
    code_exec: Terminal,
    read_command_output: Terminal,
    write_stdin: Terminal,
    stop_command: Terminal,
    list_commands: Terminal,
    read_file: FileText,
    apply_patch: FilePen,
    edit_file: FilePen,
    write_file: FilePen,
    copy_file: Copy,
    spawn_agent: Bot,
    send_message: Send,
    send_world_message: Send,
    list_world_peers: Users,
    get_world_message: Mail,
    inspect_world_peer: Search,
    read_world_conversation: History,
    interrupt_world_session: CircleSlash,
    wait_agent: Clock,
    interrupt_agent: CircleSlash,
    list_agents: Bot,
    read_session_history: History,
    glob: Search,
    grep: Search,
    list_executors: Terminal,
    list_agent_definitions: Bot,
    get_agent_options: Bot,
    set_agent_option: Bot,
    reload_agent: Bot,
    terminal_list: Terminal,
    terminal_open: Terminal,
    terminal_close: Terminal,
    terminal_send_keys: Terminal,
    terminal_capture: Terminal,
    list_skills: FileText,
    search_skills: Search,
    get_skill: FileText,
  }
  // 2. 完整参数排除专用详情已经展示的字段，结果按专用内容、原文或 JSON 显示。
  const argumentDetails =
    value && typeof value === "object" && !Array.isArray(value)
      ? Object.fromEntries(
          Object.entries(value).filter(
            ([field, arg]) =>
              field !== "toolSummary" &&
              !(
                (field === "executor" || field === "executor_id") &&
                arg === defaultID
              ) &&
              !displayedArguments.includes(field)
          )
        )
      : value
  const hasArguments =
    argumentDetails !== undefined &&
    argumentDetails !== null &&
    (typeof argumentDetails !== "object" ||
      Object.keys(argumentDetails).length > 0)
  const argumentsBody = parsedArguments.ok
    ? hasArguments && (
        <JsonView
          value={argumentDetails}
          viewStateKey={viewKey + ":arguments"}
        />
      )
    : parsedArguments.raw && (
        <OutputBlock
          copyValue={parsedArguments.raw}
          viewStateKey={viewKey + ":arguments"}
        >
          <pre className="code-padding text-code-reading">
            {parsedArguments.raw}
          </pre>
        </OutputBlock>
      )
  const content = result?.content
  const isDisconnected =
    name === "list_commands"
      ? getArrayField(content, "commands").some(
          (command) => getStringField(command, "status") === "disconnected"
        )
      : [
          "bash",
          "code_exec",
          "read_command_output",
          "write_stdin",
          "stop_command",
        ].includes(name) && getStringField(content, "status") === "disconnected"
  const resultBody =
    content != null &&
    (typeof content === "string" ? (
      <OutputBlock copyValue={content} viewStateKey={viewKey + ":result"}>
        <pre className="code-padding text-code-reading whitespace-pre">
          {content}
        </pre>
      </OutputBlock>
    ) : (
      <JsonView value={content} viewStateKey={viewKey + ":result"} />
    ))
  const defaultResult =
    resultBody &&
    (disclosure?.resultOnly ? (
      resultBody
    ) : (
      <DetailSection label={t("conversation.tool.result")}>
        {resultBody}
      </DetailSection>
    ))
  const resultSection =
    children == null ? (
      defaultResult
    ) : isUnknownToolOutcome(result) ? (
      <>
        {children}
        {defaultResult}
      </>
    ) : (
      children
    )
  const error = result?.error
  const images = getToolResultImages(viewKey, result?.images)
  // 3. 文件工具共用等宽路径摘要；只有读到图片时加图片图标。
  const suffix = executor && <span className="color-muted">@{executor}</span>
  let fileNameWithSource = false
  let summaryInteractive = !!fileSource && name === "apply_patch"
  const copyRoute =
    name === "copy_file" ? getCopyFileRoute(value, sourceID, defaultID) : ""
  const parts = argumentSummary
    ? []
    : copyRoute
      ? [{ code: copyRoute }]
      : getToolArgumentPreview(name, value, t, defaultID)
  let summary =
    argumentSummary ||
    (parts.length ? <SummaryParts parts={parts} /> : undefined)
  const copying = name === "copy_file" && state === "running"
  const copyProgress = copying && (
    <FileCopyProgress callID={call.call_id} sync={sync} />
  )
  const copySize =
    name === "copy_file" && state === "succeeded"
      ? getNumberField(content, "bytes")
      : undefined
  if (name === "read_file" || name === "edit_file" || name === "write_file") {
    const path = getStringField(value, "path")
    if (path) {
      const location = getToolFileLocation(fileSource, path)
      summaryInteractive = !!location
      fileNameWithSource = true
      const pathText = (
        <span className="truncate text-code">
          <ToolFilePath path={path} location={location} workspace={workspace} />
          {suffix}
        </span>
      )
      summary =
        name === "read_file" && images.length > 0 ? (
          <span className="flex max-w-full items-center gap-1">
            <ImageIcon
              data-read-file-image
              aria-hidden
              className="size-4 shrink-0"
            />
            {pathText}
          </span>
        ) : (
          pathText
        )
    }
  }
  const hasDetails =
    !!argumentsBody ||
    !!resultSection ||
    !!resultSummary ||
    !!target ||
    !!error ||
    !!result?.notice ||
    isDisconnected ||
    images.length > 0
  const heading = (
    <ItemHeader
      icon={icons[name] ?? Wrench}
      title={
        <>
          {getToolActionLabel(call.name, t, value)}
          {!copyRoute && !fileNameWithSource && suffix}
        </>
      }
      summary={summary}
      summaryInteractive={summaryInteractive}
      summaryTail={
        copying
          ? copyProgress
          : copySize !== undefined && (
              <span className="ms-2 shrink-0 whitespace-nowrap tabular-nums">
                {formatByteSize(copySize, i18n.language)}
              </span>
            )
      }
      status={
        <>
          {state === "succeeded" && disclosure?.inDetailsDrawer && (
            <CheckIcon
              className="size-4 shrink-0 color-success"
              role="img"
              aria-label={t("conversation.turn.status.completed")}
            />
          )}
          {copying ? (
            <>
              <FileCopyPending callID={call.call_id} sync={sync} />
              {disclosure?.inDetailsDrawer && copyProgress}
            </>
          ) : (
            state !== "succeeded" &&
            labelKey && <ItemStatus state={state} label={t(labelKey)} />
          )}
        </>
      }
      tone={tone}
      open={disclosure?.open}
      onOpenChange={hasDetails ? disclosure?.onOpenChange : undefined}
    />
  )
  const details = () => (
    <>
      {(isDisconnected || result?.notice) && (
        <div className="flex min-w-0 flex-col gap-1">
          {isDisconnected && (
            <div className="flex items-center gap-2 text-ui color-warning">
              <TriangleAlertIcon className="size-3.5 shrink-0" aria-hidden />
              {t("conversation.tool.command.status.disconnected")}
            </div>
          )}
          {result?.notice && (
            <p className="text-caption wrap-anywhere color-muted">
              {result.notice}
            </p>
          )}
        </div>
      )}
      {resultSummary && (
        <div className="min-w-0 text-ui color-muted">{resultSummary}</div>
      )}
      {target && (
        <div className="flex min-w-0 items-center gap-2 text-table">
          {target}
        </div>
      )}
      {!disclosure?.inDetailsDrawer &&
        !disclosure?.resultOnly &&
        argumentsBody && (
          <DetailSection label={t("conversation.tool.arguments")}>
            {argumentsBody}
          </DetailSection>
        )}
      {resultSection}
      <ImagePreviewStrip images={images} />
      {error && (
        <p
          className={cn(
            "text-reading wrap-anywhere whitespace-pre-wrap",
            state === "interrupted" ? "color-muted" : "color-destructive"
          )}
        >
          {error.code ? `${error.code}: ${error.message}` : error.message}
        </p>
      )}
      {disclosure?.inDetailsDrawer && argumentsBody && (
        <Collapsible>
          <DisclosureTrigger>
            {t("conversation.tool.fullArguments")}
          </DisclosureTrigger>
          <CollapsibleContent className="process-disclosure-panel">
            <div className="process-disclosure-content">{argumentsBody}</div>
          </CollapsibleContent>
        </Collapsible>
      )}
    </>
  )
  if (disclosure?.resultOnly)
    return <div className="flex min-w-0 flex-col gap-2">{details()}</div>
  if (disclosure?.inDetailsDrawer)
    return (
      <>
        {heading}
        <div className="flex min-w-0 flex-col gap-3 pb-3">
          <ItemDisclosureContext value={undefined}>
            {details()}
          </ItemDisclosureContext>
        </div>
      </>
    )
  if (disclosure?.onOpenDetails)
    return <div data-tool-state={state}>{heading}</div>
  return (
    <Collapsible
      open={hasDetails && (disclosure?.open ?? false)}
      onOpenChange={disclosure?.onOpenChange}
      data-tool-state={state}
    >
      {heading}
      <CollapsibleContent
        keepMounted
        className="process-disclosure-panel min-w-0"
      >
        {disclosure?.isChosen && (
          <div className="process-disclosure-content ml-2 flex min-w-0 flex-col gap-3 border-l py-2 pr-2 pl-6">
            {details()}
          </div>
        )}
      </CollapsibleContent>
    </Collapsible>
  )
}

type FileCopyProgressProps = Pick<ToolRendererProps, "sync"> & {
  callID: string
}

function getFileCopyBytes(progress?: AgentToolProgress) {
  if (progress?.stream !== "file_copy") return
  const copied = getNumberField(progress.content, "bytes")
  const total = getNumberField(progress.content, "total")
  if (copied !== undefined && total !== undefined && total > 0)
    return { copied: Math.min(Math.max(0, copied), total), total }
}

// 只跟踪有没有收到进度，后续字节数变化不刷新运行标记。
function FileCopyPending({ callID, sync }: FileCopyProgressProps) {
  const { t } = useTranslation()
  const store = sync.$toolProgress
  const subscribe = useCallback(
    (notify: () => void) => listenKeys(store, [callID], notify),
    [store, callID]
  )
  const hasProgress = () => !!getFileCopyBytes(store.get()[callID])
  return useSyncExternalStore(subscribe, hasProgress, hasProgress) ? null : (
    <ItemStatus state="running" label={t("conversation.tool.state.running")} />
  )
}

// 只订阅本次复制的最新进度，不刷新卡片的其他部分。
function FileCopyProgress({ callID, sync }: FileCopyProgressProps) {
  const { i18n, t } = useTranslation()
  const bytes = getFileCopyBytes(
    useStore(sync.$toolProgress, { keys: [callID], deps: [sync, callID] })[
      callID
    ]
  )
  const total = bytes?.total ?? 0
  const format = useMemo(() => {
    const units = [
      "byte",
      "kilobyte",
      "megabyte",
      "gigabyte",
      "terabyte",
    ] as const
    let index = 0
    while (index < units.length - 1 && total >= 1024 ** (index + 1)) index++
    const scale = 1024 ** index
    const digits = total / scale >= 100 ? 0 : 1
    const options = {
      minimumFractionDigits: digits,
      maximumFractionDigits: digits,
    }
    const number = new Intl.NumberFormat(i18n.language, options)
    const size = new Intl.NumberFormat(i18n.language, {
      ...options,
      style: "unit",
      unit: units[index],
      unitDisplay: "short",
    })
    return { number, end: size.format(total / scale), scale }
  }, [i18n.language, total])
  if (!bytes) return null
  const { copied } = bytes
  const label = (value: number) =>
    t("conversation.tool.copyFileProgress", {
      copied: format.number.format(value / format.scale),
      total: format.end,
    })
  const text = label(copied)
  return (
    <span
      role="progressbar"
      aria-label={t("conversation.tool.copyFileProgressLabel")}
      aria-valuemin={0}
      aria-valuemax={total}
      aria-valuenow={copied}
      aria-valuetext={text}
      className="relative ms-2 inline-grid shrink-0 whitespace-nowrap tabular-nums"
    >
      <span aria-hidden="true" className="invisible col-start-1 row-start-1">
        {label(total)}
      </span>
      <span className="col-start-1 row-start-1 text-end">{text}</span>
      <span
        aria-hidden="true"
        className="absolute inset-x-0 -bottom-0.5 h-0.5 bg-border"
      >
        <span
          className="block size-full origin-left bg-primary transition-transform rtl:origin-right"
          style={{ transform: `scaleX(${copied / total})` }}
        />
      </span>
    </span>
  )
}

// serve 返回的枚举值（命令状态、唤醒原因等）：表里有的显示文案，serve 新增的取值原样显示
export function KnownValueLabel({
  labelKeys,
  value,
}: {
  labelKeys: Record<string, ParseKeys>
  value: string
}) {
  const { t } = useTranslation()
  return <>{Object.hasOwn(labelKeys, value) ? t(labelKeys[value]) : value}</>
}

// 工具详情里的一行附加信息（退出码、行号范围等），跳过空项。
export function ToolMeta({ items }: { items: ReactNode[] }) {
  const shown = items.filter(Boolean)
  if (shown.length === 0) return null
  return (
    <p className="flex flex-wrap gap-x-3 gap-y-1 text-caption color-muted">
      {shown.map((item, index) => (
        <span key={index}>{item}</span>
      ))}
    </p>
  )
}
