import { useCallback, useSyncExternalStore } from "react"
import type { ParseKeys } from "i18next"
import { useTranslation } from "react-i18next"
import { JsonView } from "@/components/base/json-view"
import { NavigationButton } from "@/components/base/navigation-button"
import { OverflowTooltip } from "@/components/base/overflow-tooltip"
import { TokenNumberValue } from "@/components/base/token-number-value"
import { SessionStateLabel } from "@/components/conversation/agents-tree"
import { MarkdownView } from "@/components/conversation/markdown-view"
import { SessionLink } from "@/components/conversation/session-link"
import {
  KnownValueLabel,
  ToolCard,
  ToolMeta,
} from "@/components/conversation/tool-call-view"
import { useServerConnection } from "@/components/server-connection-provider"
import type { Session, SessionState, TokenUsage } from "@/lib/api/protocol.gen"
import type { ToolRendererProps } from "@/lib/item-renderers"
import { getConversationPath } from "@/lib/paths"
import {
  getArrayField,
  getBooleanField,
  getNumberField,
  getStringArrayField,
  getStringField,
} from "@/lib/tool-arguments"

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

// spawn_agent：详情显示任务和所选 Agent、模型，并链接到这次调用创建的子 Session。
export function SpawnAgentTool(props: ToolRendererProps) {
  const { t } = useTranslation()
  const { call, result, sync } = props
  const { value } = props.arguments
  // 只在这次调用的子 Session 出现或换了时重渲染，不跟着其他 Session 的状态变化
  const subscribeSessions = useCallback(
    (onChange: () => void) => sync.$sessions.listen(onChange),
    [sync]
  )
  const createdSessionID = useSyncExternalStore(
    subscribeSessions,
    () =>
      Object.values(sync.$sessions.get()).find(
        (info) => info.session.parent_call_id === call.call_id
      )?.session.id
  )
  const childSessionID =
    createdSessionID ?? getStringField(result?.content, "session_id")
  const message = getStringField(value, "message")
  return (
    <ToolCard
      {...props}
      argumentSummary={
        getStringField(value, "task_name") || message?.split("\n")[0]
      }
      displayedArguments={[
        "message",
        "agent_name",
        "model",
        "reasoning_effort",
        "fork_turns",
      ]}
      target={
        childSessionID && <SessionLink sync={sync} sessionID={childSessionID} />
      }
    >
      {message && <MarkdownView text={message} />}
      <ToolMeta
        items={[
          getStringField(value, "agent_name"),
          getStringField(value, "model"),
          getStringField(value, "reasoning_effort"),
          getStringField(value, "fork_turns") &&
            t("conversation.tool.agent.forkTurns", {
              turns: getStringField(value, "fork_turns"),
            }),
        ]}
      />
    </ToolCard>
  )
}

// send_message：详情显示接收方链接、消息正文和提交方式。
export function SendMessageTool(props: ToolRendererProps) {
  const { t } = useTranslation()
  const { sync } = props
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
          getStringField(value, "model"),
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
                    className="max-w-48 min-w-0 truncate text-link"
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
          {text && <MarkdownView text={text} />}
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
