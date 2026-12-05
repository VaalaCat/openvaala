import { SummaryParts } from "@/components/base/summary-parts"
import { useCallback, useSyncExternalStore } from "react"
import type { ParseKeys } from "i18next"
import { Bot } from "lucide"
import { useTranslation } from "react-i18next"
import { JsonView } from "@/components/base/json-view"
import { NavigationButton } from "@/components/base/navigation-button"
import { OverflowTooltip } from "@/components/base/overflow-tooltip"
import { TokenNumberValue } from "@/components/base/token-number-value"
import { SessionStateLabel } from "@/components/conversation/agents-tree"
import { AgentMessageCard } from "@/components/conversation/items/message"
import { ItemHeader } from "@/components/conversation/item-notice"
import { MarkdownView } from "@/components/conversation/markdown-view"
import { SessionLink } from "@/components/conversation/session-link"
import {
  KnownValueLabel,
  ToolCard,
  ToolMeta,
} from "@/components/conversation/tool-call-view"
import { useServerConnection } from "@/components/server-connection-provider"
import type {
  Session,
  SessionState,
  TokenUsage,
  WaitAgentMessage,
} from "@/lib/api/protocol.gen"
import type { ToolRendererProps } from "@/lib/item-renderers"
import { getConversationPath } from "@/lib/paths"
import {
  getArrayField,
  getBooleanField,
  getNumberField,
  getStringArrayField,
  getStringField,
} from "@/lib/tool-arguments"
import { formatModelRef } from "@/lib/utils"

// wait_agent 的唤醒原因和 interrupt_agent 的结果；serve 新增的取值原样显示
const waitReasonKeys: Record<string, ParseKeys> = {
  user_steer: "conversation.tool.agent.waitReason.userSteer",
  subagent_result: "conversation.tool.agent.waitReason.subagentResult",
  agent_message: "conversation.tool.agent.waitReason.agentMessage",
  timeout: "conversation.tool.agent.waitReason.timeout",
  no_running_subagents: "conversation.tool.agent.waitReason.noRunningSubagents",
  no_active_turn: "conversation.tool.agent.waitReason.noActiveTurn",
}
const interruptStatusKeys: Record<string, ParseKeys> = {
  cancel_requested: "conversation.tool.agent.interrupt.cancelRequested",
  no_active_turn: "conversation.tool.agent.interrupt.noActiveTurn",
}

// spawn_agent：参数就绪后显示任务和所选 Agent、模型，并链接到子 Session。
export function SpawnAgentTool(props: ToolRendererProps) {
  // 1. 读取这次调用创建的子会话和未指定 Agent 时继承的父会话名称。
  const { t } = useTranslation()
  const { call, result, state, sync } = props
  const argumentsReady = call.status === "ready" || result !== undefined
  const parsedArguments = argumentsReady
    ? props.arguments
    : { ok: true as const, value: undefined }
  const { value } = parsedArguments
  const requestedAgent = getStringField(value, "agent_name")
  const resultSessionID = getStringField(result?.content, "session_id")
  const subscribeSessions = useCallback(
    (onChange: () => void) => sync.$sessions.listen(onChange),
    [sync]
  )
  const childSession = useSyncExternalStore(subscribeSessions, () => {
    if (!argumentsReady) return undefined
    const sessions = sync.$sessions.get()
    return resultSessionID
      ? sessions[resultSessionID]?.session
      : Object.values(sessions).find(
          (info) => info.session.parent_call_id === call.call_id
        )?.session
  })
  const agentName = useSyncExternalStore(subscribeSessions, () =>
    argumentsReady && parsedArguments.ok
      ? requestedAgent ||
        sync.$sessions.get()[sync.getFollowedSessionID()]?.session.agent_name
      : undefined
  )

  // 2. 参数还在生成时只显示当前动作。
  if (state === "generating")
    return (
      <ItemHeader icon={Bot} title={t("conversation.process.delegating")} />
    )

  // 3. 展示目标、任务和结果；纯文本结果由通用工具卡显示。
  const childSessionID = childSession?.id ?? resultSessionID
  const model =
    getStringField(value, "model") ||
    (childSession?.model && formatModelRef(childSession.model.ref))
  const message = getStringField(value, "message")
  const taskName = getStringField(value, "task_name") || message?.split("\n")[0]
  const hasTextResult = typeof result?.content === "string"
  return (
    <ToolCard
      {...props}
      arguments={parsedArguments}
      argumentSummary={
        <SummaryParts
          parts={[
            agentName && <span className="text-code">{agentName}</span>,
            model && <span className="text-code">{model}</span>,
            taskName,
          ]}
        />
      }
      displayedArguments={
        hasTextResult
          ? undefined
          : ["message", "agent_name", "model", "reasoning_effort", "fork_turns"]
      }
      target={
        childSessionID && <SessionLink sync={sync} sessionID={childSessionID} />
      }
    >
      {hasTextResult ? undefined : (
        <>
          {message && <MarkdownView text={message} />}
          <ToolMeta
            items={[
              agentName && <span className="text-code">{agentName}</span>,
              model && <span className="text-code">{model}</span>,
              getStringField(value, "reasoning_effort"),
              getStringField(value, "fork_turns") &&
                t("conversation.tool.agent.forkTurns", {
                  turns: getStringField(value, "fork_turns"),
                }),
            ]}
          />
        </>
      )}
    </ToolCard>
  )
}

// send_message：详情显示接收方链接、消息正文和提交方式。
export function SendMessageTool(props: ToolRendererProps) {
  const { t } = useTranslation()
  const { call, result, sync } = props
  if (call.status !== "ready" && !result)
    return <ToolCard {...props} arguments={{ ok: true, value: undefined }} />
  const { value } = props.arguments
  const sessionID = getStringField(value, "session_id")
  const message = getStringField(value, "message")
  const mode = getStringField(value, "mode")
  return (
    <ToolCard
      {...props}
      argumentSummary={message?.split("\n")[0]}
      displayedArguments={["message", "mode", "model"]}
      target={sessionID && <SessionLink sync={sync} sessionID={sessionID} />}
    >
      {message && <MarkdownView text={message} />}
      <ToolMeta
        items={[
          mode === "steer"
            ? t("conversation.tool.agent.mode.steer")
            : t("conversation.tool.agent.mode.normal"),
          getStringField(value, "model") && (
            <span className="text-code">{getStringField(value, "model")}</span>
          ),
        ]}
      />
    </ToolCard>
  )
}

// wait_agent：显示唤醒原因、发来消息的 Agent 和等待结果。
export function WaitAgentTool(props: ToolRendererProps) {
  // 1. 读取正文、提示及相关会话。
  const connection = useServerConnection()
  const { result, sync } = props
  const reason = getStringField(result?.content, "reason")
  const text = getStringField(result?.content, "text")
  const messages = getArrayField(
    result?.content,
    "messages"
  ) as WaitAgentMessage[]
  const hint = getStringField(result?.content, "hint")
  const detachedSessionID = getStringField(
    result?.content,
    "detached_session_id"
  )
  const detachedConversationID = getStringField(
    result?.content,
    "detached_conversation_id"
  )
  const from = [
    ...new Set(getStringArrayField(result?.content, "from")),
  ].filter((sessionID) => sessionID !== detachedSessionID)

  // 2. 在详情显示会话链接、结果正文和提示。
  return (
    <ToolCard
      {...props}
      resultSummary={
        reason && <KnownValueLabel labelKeys={waitReasonKeys} value={reason} />
      }
      target={
        (from.length > 0 || detachedConversationID) && (
          <>
            {from.map((sessionID) => (
              <SessionLink key={sessionID} sync={sync} sessionID={sessionID} />
            ))}
            {detachedConversationID && (
              <OverflowTooltip
                render={
                  <NavigationButton
                    to={getConversationPath(
                      connection.getServerID(),
                      detachedConversationID
                    )}
                    className="max-w-48 min-w-0 text-link truncate"
                  />
                }
              >
                {detachedSessionID || detachedConversationID}
              </OverflowTooltip>
            )}
          </>
        )
      }
    >
      {reason ? (
        <>
          {messages.length > 0
            ? messages.map((message, index) => {
                const key = `${props.viewKey}:wait-message:${index}`
                return (
                  <AgentMessageCard
                    key={key}
                    sync={sync}
                    senderID={message.from}
                    senderLabel={message.task_name || message.from.slice(-8)}
                    status={message.status}
                    text={message.text}
                    viewStateKey={key}
                  />
                )
              })
            : text && <MarkdownView text={text} />}
          {hint && (
            <p className="text-caption wrap-anywhere color-muted">{hint}</p>
          )}
        </>
      ) : undefined}
    </ToolCard>
  )
}

// interrupt_agent：详情显示取消请求的结果，并链接到被中断的子 Agent。
export function InterruptAgentTool(props: ToolRendererProps) {
  const { result, sync } = props
  const sessionID = getStringField(props.arguments.value, "session_id")
  const status = getStringField(result?.content, "status")
  return (
    <ToolCard
      {...props}
      argumentSummary={
        sessionID && <span className="text-code">{sessionID}</span>
      }
      resultSummary={
        status && (
          <KnownValueLabel labelKeys={interruptStatusKeys} value={status} />
        )
      }
      target={sessionID && <SessionLink sync={sync} sessionID={sessionID} />}
    />
  )
}

// list_agents：列出子 Agent 的会话、状态、排队数和已保存用量。
export function ListAgentsTool(props: ToolRendererProps) {
  // 1. 读取 agents 结果及截断信息。
  const { t } = useTranslation()
  const { result, sync } = props
  const content = result?.content
  const hasResults =
    content != null &&
    typeof content === "object" &&
    Object.hasOwn(content, "agents")
  const agents = getArrayField(content, "agents") as {
    session: Session
    status: { state: SessionState; pending_input_count: number }
    usage: TokenUsage
    context_window: number
  }[]
  const hint = getStringField(content, "hint")
  const truncated = getBooleanField(content, "truncated")
  const matched = getNumberField(content, "total_matched") ?? agents.length

  // 2. 链接每个会话并列出排队和用量信息。
  return (
    <ToolCard
      {...props}
      resultSummary={
        hasResults && (
          <ToolMeta
            items={[
              t("conversation.tool.agent.listed", { count: agents.length }),
              truncated &&
                t("conversation.tool.agent.truncated", { total: matched }),
            ]}
          />
        )
      }
    >
      {hasResults ? (
        <>
          {agents.length > 0 && (
            <ul className="min-w-0 divide-y">
              {agents.map(({ session, status, usage, context_window }) => (
                <li
                  key={session.id}
                  className="flex min-w-0 flex-col gap-1 py-2"
                >
                  <div className="flex min-w-0 flex-wrap items-center gap-2 text-table">
                    <SessionLink sync={sync} sessionID={session.id} />
                    <ToolMeta
                      items={[
                        <SessionStateLabel state={status.state} />,
                        t("conversation.tool.agent.pendingInputs", {
                          count: status.pending_input_count,
                        }),
                      ]}
                    />
                  </div>
                  <ToolMeta
                    items={[
                      <>
                        {t("conversation.panel.context.input")}{" "}
                        <TokenNumberValue value={usage.input} />
                      </>,
                      <>
                        {t("conversation.panel.context.output")}{" "}
                        <TokenNumberValue value={usage.output} />
                      </>,
                      usage.cache_read > 0 && (
                        <>
                          {t("conversation.panel.context.cacheRead")}{" "}
                          <TokenNumberValue value={usage.cache_read} />
                        </>
                      ),
                      usage.cache_write > 0 && (
                        <>
                          {t("conversation.tool.agent.cacheWrite")}{" "}
                          <TokenNumberValue value={usage.cache_write} />
                        </>
                      ),
                      usage.reasoning > 0 && (
                        <>
                          {t("conversation.tool.agent.reasoningTokens")}{" "}
                          <TokenNumberValue value={usage.reasoning} />
                        </>
                      ),
                      context_window > 0 && (
                        <>
                          {t("settings.providerEditor.contextWindow")}{" "}
                          <TokenNumberValue value={context_window} />
                        </>
                      ),
                    ]}
                  />
                </li>
              ))}
            </ul>
          )}
          {hint && (
            <p className="text-caption wrap-anywhere color-muted">{hint}</p>
          )}
        </>
      ) : undefined}
    </ToolCard>
  )
}

// read_session_history：详情链接到读取的子 Agent，并用 JsonView 显示这一页历史。
export function ReadSessionHistoryTool(props: ToolRendererProps) {
  const { t } = useTranslation()
  const { result, sync } = props
  const sessionID = getStringField(props.arguments.value, "session_id")
  // items 没有历史时是 null
  const items = getArrayField(result?.content, "items")
  return (
    <ToolCard
      {...props}
      argumentSummary={
        sessionID && <span className="text-code">{sessionID}</span>
      }
      resultSummary={
        result &&
        !result.error &&
        t("conversation.tool.agent.historyItems", { count: items.length })
      }
      target={sessionID && <SessionLink sync={sync} sessionID={sessionID} />}
    >
      {items.length > 0 && (
        <JsonView
          value={items}
          defaultExpandDepth={1}
          maxHeight="24rem"
          viewStateKey={props.viewKey + ":history"}
        />
      )}
    </ToolCard>
  )
}
