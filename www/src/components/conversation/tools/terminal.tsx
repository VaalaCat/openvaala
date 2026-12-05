import { useDefaultExecutorID } from "@/lib/item-renderers"
import { useTranslation } from "react-i18next"
import { OverflowTooltip } from "@/components/base/overflow-tooltip"
import { OutputBlock } from "@/components/base/output-block"
import { DetailSection } from "@/components/conversation/item-notice"
import { ToolCard, ToolMeta } from "@/components/conversation/tool-call-view"
import type { TerminalItem, TerminalOpenResult } from "@/lib/api/protocol.gen"
import type { ToolRendererProps } from "@/lib/item-renderers"
import { getStringField, normalizeToolName } from "@/lib/tool-arguments"

// terminal_list：列出运行中的终端、Executor 和起始目录。
export function ListTerminalsTool(props: ToolRendererProps) {
  // 1. 读取并显示运行中的终端。
  const { t } = useTranslation()
  const content = props.result?.content as
    { terminals?: TerminalItem[] | null } | undefined
  const terminals = content?.terminals ?? []
  const hasResults =
    content != null &&
    typeof content === "object" &&
    Object.hasOwn(content, "terminals")
  return (
    <ToolCard
      {...props}
      resultSummary={
        hasResults &&
        t("conversation.tool.terminal.count", { count: terminals.length })
      }
    >
      {terminals.length > 0 ? (
        <ul className="min-w-0 divide-y">
          {terminals.map((terminal) => (
            <li className="py-2" key={terminal.terminal_id}>
              <TerminalDetails terminal={terminal} />
            </li>
          ))}
        </ul>
      ) : hasResults ? (
        false
      ) : undefined}
    </ToolCard>
  )
}

// 终端详情显示终端 ID、Executor 和起始目录。
function TerminalDetails({ terminal }: { terminal: TerminalOpenResult }) {
  const defaultID = useDefaultExecutorID()
  // 1. 显示终端身份和工作位置。
  return (
    <div className="flex min-w-0 flex-col gap-1">
      <OverflowTooltip className="truncate text-code">
        {terminal.terminal_id}
        {terminal.executor_id && terminal.executor_id !== defaultID && (
          <span className="color-muted">@{terminal.executor_id}</span>
        )}
      </OverflowTooltip>
      <OverflowTooltip className="truncate text-code">
        {terminal.directory}
      </OverflowTooltip>
    </div>
  )
}

// 终端操作显示打开位置、按键原文或抓取的终端输出。
export function TerminalOperationTool(props: ToolRendererProps) {
  // 1. 按操作选取要展开的返回值或按键文本。
  const { t } = useTranslation()
  const {
    call,
    result,
    state,
    viewKey,
    arguments: { value },
  } = props
  const name = normalizeToolName(call.name)
  const content = result?.content
  const isOpen = name === "terminal_open"
  const isCapture = name === "terminal_capture"
  const isSendKeys = name === "terminal_send_keys"
  const text =
    isCapture && typeof content === "string"
      ? content
      : isSendKeys
        ? getStringField(value, "keys")
        : undefined
  const terminalID = getStringField(value, "terminal_id")

  // 2. 在终端详情显示目标和输出。
  return (
    <ToolCard
      {...props}
      displayedArguments={
        isSendKeys ? ["terminal_id", "keys"] : ["terminal_id"]
      }
      target={
        terminalID && (
          <OverflowTooltip className="truncate text-code">
            {terminalID}
          </OverflowTooltip>
        )
      }
      resultSummary={
        !isOpen &&
        !isCapture &&
        state === "succeeded" &&
        t("conversation.tool.completed")
      }
    >
      {isOpen && getStringField(content, "terminal_id") ? (
        <TerminalDetails terminal={content as TerminalOpenResult} />
      ) : text !== undefined ? (
        <DetailSection
          label={t(
            isSendKeys
              ? "conversation.tool.terminal.keys"
              : "conversation.tool.result"
          )}
        >
          {text ? (
            <OutputBlock copyValue={text} viewStateKey={viewKey + ":terminal"}>
              <pre className="code-padding text-code-reading whitespace-pre">
                {text}
              </pre>
            </OutputBlock>
          ) : (
            <ToolMeta items={[t("conversation.tool.readFile.empty")]} />
          )}
        </DetailSection>
      ) : !isOpen && !isCapture && state === "succeeded" ? (
        false
      ) : undefined}
    </ToolCard>
  )
}
