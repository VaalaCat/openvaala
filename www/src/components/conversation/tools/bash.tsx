import { OverflowTooltip } from "@/components/base/overflow-tooltip"
import type { ParseKeys } from "i18next"
import AnsiModule from "ansi-to-react"
import { useStore } from "@nanostores/react"
import { Trans, useTranslation } from "react-i18next"
import { OutputBlock } from "@/components/base/output-block"
import {
  KnownValueLabel,
  ToolCard,
  ToolMeta,
} from "@/components/conversation/tool-call-view"
import { useItemDisclosure, type ToolRendererProps } from "@/lib/item-renderers"
import {
  getArrayField,
  getNumberField,
  getStringField,
  getCodeModeToolPreview,
  normalizeToolName,
  parseCommandResult,
  parseCommandState,
  stripAnsi,
  type CommandResult,
  type CommandState,
} from "@/lib/tool-arguments"

// ansi-to-react 是 CommonJS 包，打包时按 Node 方式互通，默认导入拿到的是整个 exports 对象
const Ansi =
  (AnsiModule as unknown as { default?: typeof AnsiModule }).default ??
  AnsiModule

// 命令状态和停止原因的文案；serve 新增的取值原样显示
const commandStatusKeys: Record<string, ParseKeys> = {
  running: "conversation.tool.command.status.running",
  exited: "conversation.tool.command.status.exited",
  failed: "conversation.tool.command.status.failed",
}
const stopReasonKeys: Record<string, ParseKeys> = {
  stopped: "conversation.tool.command.stopReason.stopped",
  timed_out: "conversation.tool.command.stopReason.timedOut",
  session_closed: "conversation.tool.command.stopReason.sessionClosed",
}

// bash 和 code_exec：详情显示命令或脚本和带颜色的输出，执行中跟随 item/toolProgress，
// 底部是退出码、停止原因和后台状态。命令非零退出时卡片按失败显示
export function BashTool(props: ToolRendererProps) {
  const { t } = useTranslation()
  const resultOnly = useItemDisclosure()?.resultOnly
  const { call, result, sync } = props
  const progress = useStore(sync.$toolProgress, { keys: [call.call_id] })[
    call.call_id
  ]
  const { value } = props.arguments
  const isCodeExec = normalizeToolName(call.name) === "code_exec"
  const commandField = isCodeExec ? "code" : "command"
  const command = getStringField(value, commandField)
  const preview = isCodeExec
    ? getCodeModeToolPreview(call.arguments, t)
    : command && getFirstLine(command)
  const commandResult = parseCommandResult(result?.content)
  const output =
    commandResult?.output ??
    (typeof progress?.content === "string" ? progress.content : "")
  return (
    <ToolCard
      {...props}
      argumentSummary={preview && <span className="text-code">{preview}</span>}
      displayedArguments={[commandField]}
    >
      {command && !resultOnly && (
        <OutputBlock
          toolbar={
            <span className="block truncate">
              {isCodeExec
                ? t("conversation.tool.command.script")
                : t("conversation.tool.command.runCommand")}
            </span>
          }
          copyValue={command}
          copyLabel={
            isCodeExec
              ? t("conversation.tool.command.copyScript")
              : t("conversation.tool.command.copyCommand")
          }
          heightToggleLabels={{
            expand: t("outputBlock.expandContent"),
            collapse: t("outputBlock.collapseContent"),
          }}
          viewStateKey={props.viewKey + ":command"}
        >
          <pre className="w-max min-w-full code-padding text-code-reading">
            {command}
          </pre>
        </OutputBlock>
      )}
      {output ? (
        <CommandOutput
          title={t("conversation.panel.context.output")}
          copyLabel={t("conversation.tool.command.copyOutput")}
          output={output}
          viewStateKey={props.viewKey + ":output"}
        />
      ) : resultOnly && commandResult ? (
        <p className="text-caption color-muted">{t("trajectory.noOutput")}</p>
      ) : null}
      {commandResult && (
        <CommandStatus
          result={commandResult}
          cwd={getStringField(value, "cwd")}
          interrupted={props.state === "interrupted"}
        />
      )}
    </ToolCard>
  )
}

// read_command_output：详情显示命令编号、这一页输出和命令当时的状态。
export function ReadCommandOutputTool(props: ToolRendererProps) {
  const { t } = useTranslation()
  const resultOnly = useItemDisclosure()?.resultOnly
  const commandResult = parseCommandResult(props.result?.content)
  const commandID = getStringField(props.arguments.value, "command_id")
  return (
    <ToolCard
      {...props}
      argumentSummary={
        commandID && <span className="text-code">{commandID}</span>
      }
    >
      {commandResult && (
        <>
          {commandResult.output || !resultOnly ? (
            <CommandOutput
              output={commandResult.output}
              viewStateKey={props.viewKey + ":output"}
            />
          ) : (
            <p className="text-caption color-muted">
              {t("trajectory.noOutput")}
            </p>
          )}
          <CommandStatus
            result={commandResult}
            interrupted={props.state === "interrupted"}
          />
        </>
      )}
    </ToolCard>
  )
}

// write_stdin：详情显示命令编号、转义后的输入、写入字节数和命令状态。
export function WriteStdinTool(props: ToolRendererProps) {
  const { t } = useTranslation()
  const { result } = props
  const { value } = props.arguments
  const commandID = getStringField(value, "command_id")
  const chars = getStringField(value, "chars")
  const summary = [commandID, chars !== undefined && JSON.stringify(chars)]
    .filter(Boolean)
    .join(" ← ")
  const writtenBytes = getNumberField(result?.content, "written_bytes")
  const status = getStringField(result?.content, "status")
  return (
    <ToolCard
      {...props}
      argumentSummary={summary && <span className="text-code">{summary}</span>}
    >
      {writtenBytes !== undefined && (
        <ToolMeta
          items={[
            t("conversation.tool.command.writtenBytes", {
              count: writtenBytes,
            }),
            status && (
              <KnownValueLabel labelKeys={commandStatusKeys} value={status} />
            ),
          ]}
        />
      )}
    </ToolCard>
  )
}

// stop_command：详情显示命令编号、停下后的状态、退出码和停止原因。
export function StopCommandTool(props: ToolRendererProps) {
  const commandState = parseCommandState(props.result?.content)
  const commandID = getStringField(props.arguments.value, "command_id")
  return (
    <ToolCard
      {...props}
      argumentSummary={
        commandID && <span className="text-code">{commandID}</span>
      }
    >
      {commandState && (
        <CommandStatus
          result={commandState}
          interrupted={props.state === "interrupted"}
        />
      )}
    </ToolCard>
  )
}

// list_commands：详情按启动顺序列出每条命令的编号、命令和状态。
export function ListCommandsTool(props: ToolRendererProps) {
  const { t } = useTranslation()
  const { result } = props
  // 每条命令有状态字段和命令原文；没有状态的条目跳过
  const commands = getArrayField(result?.content, "commands").flatMap(
    (each) => {
      const state = parseCommandState(each)
      return state
        ? [{ ...state, command: getStringField(each, "command") }]
        : []
    }
  )
  return (
    <ToolCard
      {...props}
      resultSummary={
        result &&
        !result.error &&
        t("conversation.tool.command.listed", { count: commands.length })
      }
    >
      {commands.length > 0 && (
        <ul className="flex flex-col gap-1">
          {commands.map((command, index) => (
            <li
              key={command.command_id || index}
              className="flex min-w-0 items-center gap-2"
            >
              <span className="shrink-0 text-code color-muted">
                {command.command_id}
              </span>
              <OverflowTooltip
                render={<span className="min-w-0 flex-1 truncate text-code" />}
              >
                {getFirstLine(command.command ?? "")}
              </OverflowTooltip>
              <span className="flex shrink-0 items-center gap-2 text-ui">
                {command.status !== "disconnected" && (
                  <KnownValueLabel
                    labelKeys={commandStatusKeys}
                    value={command.status}
                  />
                )}
                {command.exit_code !== null && (
                  <span className="text-table">
                    {t("conversation.tool.command.exitCode", {
                      code: command.exit_code,
                    })}
                  </span>
                )}
              </span>
            </li>
          ))}
        </ul>
      )}
    </ToolCard>
  )
}

// 命令输出框：ANSI 颜色按主题显示；收起时限高，贴着底部时跟随新输出，用户往上翻就不再跟随；超出时可展开全部
function CommandOutput({
  title,
  copyLabel,
  output,
  viewStateKey,
}: {
  title?: string
  copyLabel?: string
  output: string
  viewStateKey: string
}) {
  return (
    <OutputBlock
      toolbar={title}
      copyValue={stripAnsi(output)}
      copyLabel={copyLabel}
      followOutput
      viewStateKey={viewStateKey}
    >
      <pre className="w-max min-w-full code-padding text-code-reading">
        <Ansi useClasses className="ansi-output">
          {output}
        </Ansi>
      </pre>
    </OutputBlock>
  )
}

// 命令结果的状态行：仍在运行（带编号）、退出码、停止原因、输出没读完或被截断；启动失败的原因另起一行
function CommandStatus({
  result,
  cwd,
  interrupted,
}: {
  // stop_command 的结果只有状态，没有输出相关的字段
  result: CommandState & Partial<CommandResult>
  // bash 参数里的工作目录
  cwd?: string
  interrupted: boolean
}) {
  const { t } = useTranslation()
  return (
    <>
      <ToolMeta
        items={[
          // 已退出的命令由退出码说明结果，不再写「已退出」
          !interrupted &&
            (result.status === "running" ? (
              <Trans
                i18nKey="conversation.tool.command.background"
                values={{ id: result.command_id }}
                components={{ value: <span className="text-code" /> }}
              />
            ) : (
              result.status !== "exited" &&
              result.status !== "disconnected" && (
                <KnownValueLabel
                  labelKeys={commandStatusKeys}
                  value={result.status}
                />
              )
            )),
          result.exit_code !== null && (
            <span
              data-status-tone={
                interrupted
                  ? undefined
                  : result.exit_code === 0
                    ? "success"
                    : "destructive"
              }
            >
              {t("conversation.tool.command.exitCode", {
                code: result.exit_code,
              })}
            </span>
          ),
          result.stop_reason && (
            <KnownValueLabel
              labelKeys={stopReasonKeys}
              value={result.stop_reason}
            />
          ),
          result.has_more && t("conversation.tool.command.hasMore"),
          result.truncated && t("conversation.tool.command.truncated"),
          cwd && (
            <Trans
              i18nKey="conversation.tool.command.cwd"
              values={{ cwd: cwd }}
              components={{ value: <span className="text-code" /> }}
            />
          ),
        ]}
      />
      {result.error && (
        <p
          className={
            interrupted
              ? "text-reading wrap-anywhere whitespace-pre-wrap color-muted"
              : "text-reading wrap-anywhere whitespace-pre-wrap color-destructive"
          }
        >
          {result.error}
        </p>
      )}
    </>
  )
}

// 第一个非空行，去掉首尾空白；同 TUI 的 getFirstLine
function getFirstLine(text: string): string {
  return (
    text
      .split("\n")
      .map((line) => line.trim())
      .find(Boolean) ?? ""
  )
}
