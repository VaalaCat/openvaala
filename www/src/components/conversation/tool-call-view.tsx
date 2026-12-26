import { useDefaultExecutorID } from "@/lib/item-renderers"
import { SummaryParts } from "@/components/base/summary-parts"
import { ImagePreviewStrip } from "@/components/base/image-preview"
import { getToolResultImages } from "@/lib/conversation-images"
import { JsonView } from "@/components/base/json-view"
import { OutputBlock } from "@/components/base/output-block"
import {
  createElement,
  useContext,
  type ComponentProps,
  type ReactNode,
} from "react"
import type { ParseKeys } from "i18next"
import { ImageIcon, TriangleAlertIcon } from "lucide-react"
import {
  Bot,
  CircleSlash,
  Clock,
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
import { useTranslation } from "react-i18next"
import { Collapsible, CollapsibleContent } from "@/components/ui/collapsible"
import {
  DetailSection,
  ItemHeader,
  ItemStatus,
} from "@/components/conversation/item-notice"
import {
  useItemDisclosure,
  ToolWorkspaceContext,
  ToolTurnContext,
  getToolActionLabel,
  getToolCallState,
  getToolRenderer,
  type ToolCallState,
  type ToolRendererProps,
} from "@/lib/item-renderers"
import {
  getArrayField,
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
  const { t } = useTranslation()
  const disclosure = useItemDisclosure()
  const { tone, labelKey } = toolCallStates[state]
  const name = normalizeToolName(call.name)
  const value = parsedArguments.value
  const defaultID = useDefaultExecutorID()
  const sourceID = result?.executor ?? getStringField(value, "executor")
  const executor = sourceID !== defaultID ? sourceID : undefined
  const icons: Record<string, ComponentProps<typeof MorphIcon>["icon"]> = {
    bash: Terminal,
    read_command_output: Terminal,
    write_stdin: Terminal,
    stop_command: Terminal,
    list_commands: Terminal,
    read_file: FileText,
    apply_patch: FilePen,
    edit_file: FilePen,
    write_file: FilePen,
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
  const argumentSection = parsedArguments.ok
    ? hasArguments && (
        <DetailSection label={t("conversation.tool.arguments")}>
          <JsonView
            value={argumentDetails}
            viewStateKey={viewKey + ":arguments"}
          />
        </DetailSection>
      )
    : parsedArguments.raw && (
        <RawArguments
          text={parsedArguments.raw}
          viewStateKey={viewKey + ":arguments"}
        />
      )
  const content = result?.content
  const isDisconnected =
    name === "list_commands"
      ? getArrayField(content, "commands").some(
          (command) => getStringField(command, "status") === "disconnected"
        )
      : ["bash", "read_command_output", "write_stdin", "stop_command"].includes(
          name
        ) && getStringField(content, "status") === "disconnected"
  const resultSection =
    children ??
    (content != null && (
      <DetailSection label={t("conversation.tool.result")}>
        {typeof content === "string" ? (
          <OutputBlock copyValue={content} viewStateKey={viewKey + ":result"}>
            <pre className="code-padding text-code-reading whitespace-pre">
              {content}
            </pre>
          </OutputBlock>
        ) : (
          <JsonView value={content} viewStateKey={viewKey + ":result"} />
        )}
      </DetailSection>
    ))
  const error = result?.error
  const images = getToolResultImages(viewKey, result?.images)
  // 3. 文件工具共用等宽路径摘要；只有读到图片时加图片图标。
  const suffix = executor && <span className="color-muted">@{executor}</span>
  let fileNameWithSource = false
  let summaryInteractive = !!fileSource && name === "apply_patch"
  const parts = argumentSummary
    ? []
    : getToolArgumentPreview(name, value, t, defaultID)
  let summary =
    argumentSummary ||
    (parts.length ? <SummaryParts parts={parts} /> : undefined)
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
    !!argumentSection ||
    !!resultSection ||
    !!resultSummary ||
    !!target ||
    !!error ||
    !!result?.notice ||
    isDisconnected ||
    images.length > 0
  return (
    <Collapsible
      open={hasDetails && (disclosure?.open ?? false)}
      onOpenChange={disclosure?.onOpenChange}
      data-tool-state={state}
    >
      <ItemHeader
        icon={icons[name] ?? Wrench}
        title={
          <>
            {getToolActionLabel(call.name, t, value)}
            {!fileNameWithSource && suffix}
          </>
        }
        summary={summary}
        summaryInteractive={summaryInteractive}
        status={
          state !== "succeeded" && labelKey ? (
            <ItemStatus state={state} label={t(labelKey)} />
          ) : undefined
        }
        tone={tone}
        open={disclosure?.open}
        onOpenChange={hasDetails ? disclosure?.onOpenChange : undefined}
      />
      <CollapsibleContent
        keepMounted
        className="process-disclosure-panel min-w-0"
      >
        {disclosure?.isChosen && (
          <div className="process-disclosure-content ml-2 flex min-w-0 flex-col gap-3 border-l py-2 pr-2 pl-6">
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
            {argumentSection}
            {resultSection}
            <ImagePreviewStrip images={images} />
            {error && (
              <p className="text-reading wrap-anywhere whitespace-pre-wrap color-destructive">
                {error.code ? `${error.code}: ${error.message}` : error.message}
              </p>
            )}
          </div>
        )}
      </CollapsibleContent>
    </Collapsible>
  )
}

// 参数原文：生成中按纯文本逐字显示，生成完还解析不了时就是模型写坏的原文
function RawArguments({
  text,
  viewStateKey,
}: {
  text: string
  viewStateKey: string
}) {
  const { t } = useTranslation()
  return (
    <DetailSection label={t("conversation.tool.arguments")}>
      <OutputBlock copyValue={text} viewStateKey={viewStateKey}>
        <pre className="code-padding text-code-reading">{text}</pre>
      </OutputBlock>
    </DetailSection>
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
