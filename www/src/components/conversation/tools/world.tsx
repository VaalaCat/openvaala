import { SummaryParts } from "@/components/base/summary-parts"
import { useQuery } from "@tanstack/react-query"
import { WorldErrorHint } from "@/components/world/message-bubble"
import { getWorldErrorHint } from "@/components/world/message-bubble-helpers"
import { JsonView } from "@/components/base/json-view"
import { OverflowTooltip } from "@/components/base/overflow-tooltip"
import { NavigationButton } from "@/components/base/navigation-button"
import { useTranslation } from "react-i18next"
import { StatusDot } from "@/components/base/status-dot"
import { DetailSection } from "@/components/conversation/item-notice"
import { AgentDefinitionList } from "@/components/conversation/tools/agent-options"
import { MarkdownView } from "@/components/conversation/markdown-view"
import {
  KnownValueLabel,
  ToolCard,
  ToolMeta,
} from "@/components/conversation/tool-call-view"
import { useServerConnection } from "@/components/server-connection-provider"
import { CancelWorldSend } from "@/components/world/cancel-send"
import {
  WorldDeliveryStatus,
  getVisibleTargets,
} from "@/components/world/contact-list"
import { getContentText } from "@/lib/api/conversation-items"
import type {
  InspectNodeResult,
  ReadConversationResult,
} from "@/lib/api/protocol.gen"
import {
  getToolActionLabel,
  getTrailingEncryptedReasoningIndices,
  type ToolRendererProps,
} from "@/lib/item-renderers"
import { formatModelRef } from "@/lib/utils"
import { getWorldContactAddress, parseWorldAddress } from "@/lib/api/world"
import { getContactsPath } from "@/lib/paths"
import { useWorldStatus, worldMessagesOptions } from "@/lib/query/world"
import {
  getFirstStringField,
  getStringField,
  getToolArgumentPreview,
} from "@/lib/tool-arguments"
import {
  readWorldToolMessages,
  readWorldToolPeers,
} from "@/lib/world-tool-results"

export function SendWorldMessageTool(props: ToolRendererProps) {
  const { t } = useTranslation()
  const connection = useServerConnection()
  const worldStatus = useWorldStatus()
  const to = getStringField(props.arguments.value, "to")
  const request = getStringField(props.arguments.value, "message")
  const [snapshot] = readWorldToolMessages(props.result?.content)
  const canReadMessages = worldStatus?.enabled === true && !!snapshot?.messageID
  const messages = useQuery({
    ...worldMessagesOptions(connection, {
      direction: "outbound",
      conversationID: props.sync.conversationID,
    }),
    enabled: canReadMessages,
  })
  const live =
    canReadMessages && messages.isSuccess
      ? messages.data.find(
          (message) => message.message_id === snapshot.messageID
        )
      : undefined
  const status = live?.status ?? snapshot?.status
  const peer = worldStatus?.enabled
    ? live?.peer_addr ||
      (to &&
        getWorldContactAddress(
          to,
          parseWorldAddress(worldStatus.node_addr)?.domain
        ))
    : undefined
  const hint = getWorldErrorHint(live?.error_code ?? snapshot?.errorCode)

  return (
    <ToolCard {...props} displayedArguments={["to", "message"]}>
      {request && <MarkdownView text={request} />}
      <ToolMeta
        items={[
          snapshot?.messageID && (
            <span className="text-code">{snapshot.messageID}</span>
          ),
        ]}
      />
      <WorldToolReply
        messageID={snapshot?.messageID}
        reply={live?.reply_body || snapshot?.reply}
        error={hint ? undefined : live?.error_text || snapshot?.error}
      />
      {(status || peer || live) && (
        <div className="flex flex-wrap items-center gap-x-3 gap-y-2 text-ui">
          {hint ? (
            <WorldErrorHint hint={hint} />
          ) : (
            status && <WorldDeliveryStatus status={status} />
          )}
          {peer && (
            <NavigationButton
              className="text-link"
              to={getContactsPath(connection.getServerID(), { peer })}
            >
              {t("world.viewInContacts")}
            </NavigationButton>
          )}
          {live && <CancelWorldSend message={live} />}
        </div>
      )}
    </ToolCard>
  )
}

export function ListWorldPeersTool(props: ToolRendererProps) {
  const { t } = useTranslation()
  const peers = readWorldToolPeers(props.result?.content)
  const count =
    props.result?.content != null
      ? t("world.peerCount", { count: peers.length })
      : undefined
  return (
    <ToolCard {...props} resultSummary={count}>
      {peers.length > 0 && (
        <ul className="min-w-0 divide-y">
          {peers.map((peer) => (
            <li
              key={peer.address}
              className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-2 py-2 text-ui"
            >
              <StatusDot
                tone={peer.online ? "success" : "warning"}
                label={t(peer.online ? "world.online" : "world.offline")}
              />
              {peer.node_name && (
                <span className="wrap-anywhere">{peer.node_name}</span>
              )}
              <span className="text-code wrap-anywhere color-subtle">
                {peer.address}
              </span>
              <ToolMeta
                items={getVisibleTargets(peer).map((target) => target.name)}
              />
            </li>
          ))}
        </ul>
      )}
    </ToolCard>
  )
}

export function GetWorldMessageTool(props: ToolRendererProps) {
  const { t } = useTranslation()
  const messages = readWorldToolMessages(props.result?.content)
  const { value } = props.arguments
  const preview = getToolArgumentPreview(props.call.name, value)
  const statuses = [
    ...new Set(
      messages
        .filter((message) => !getWorldErrorHint(message.errorCode))
        .map((message) => message.status)
        .filter(Boolean)
    ),
  ]
  return (
    <ToolCard
      {...props}
      argumentSummary={
        (preview.length > 0 || statuses.length > 0) && (
          <span className="inline-flex max-w-full gap-2">
            {preview.length > 0 && (
              <span className="min-w-0 truncate">
                <SummaryParts parts={preview} />
              </span>
            )}
            {statuses.map(
              (status) =>
                status && <WorldDeliveryStatus key={status} status={status} />
            )}
          </span>
        )
      }
    >
      {messages.length ? (
        <ul className="min-w-0 divide-y">
          {messages.map((message) => {
            const hint = getWorldErrorHint(message.errorCode)
            return (
              <li
                key={message.messageID}
                className="flex min-w-0 flex-col gap-2 py-2"
              >
                <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-2">
                  <ToolMeta
                    items={[
                      <span className="text-code">{message.messageID}</span>,
                    ]}
                  />
                  {hint ? (
                    <WorldErrorHint hint={hint} />
                  ) : (
                    message.status && (
                      <WorldDeliveryStatus status={message.status} />
                    )
                  )}
                </div>
                <WorldToolReply
                  messageID={message.messageID}
                  reply={message.reply}
                  error={hint ? undefined : message.error}
                />
              </li>
            )
          })}
        </ul>
      ) : (
        props.result?.content != null && (
          <p className="text-ui color-subtle">{t("world.emptyMessages")}</p>
        )
      )}
    </ToolCard>
  )
}

function WorldToolReply({
  messageID,
  reply,
  error,
}: {
  messageID?: string
  reply?: string
  error?: string
}) {
  const { t } = useTranslation()
  return (
    <>
      {reply && (
        <MarkdownView text={reply} imageSection={`${messageID}:reply`} />
      )}
      {error && (
        <details>
          <summary className="cursor-pointer text-ui color-destructive">
            {t("common.errors.detail")}
          </summary>
          <div className="mt-2">
            <MarkdownView text={error} imageSection={`${messageID}:error`} />
          </div>
        </details>
      )}
    </>
  )
}

// inspect_world_peer：显示远端默认目录、Agent 定义和最近对话。
export function InspectWorldPeerTool(props: ToolRendererProps) {
  // 1. 读取远端定义和对话列表。
  const { t } = useTranslation()
  const content = props.result?.content as InspectNodeResult | undefined
  const hasResults =
    content != null &&
    typeof content === "object" &&
    Object.hasOwn(content, "agents")
  const agents = content?.agents ?? []
  const models = (content?.models ?? []).filter((model) => model != null)
  const conversations = content?.conversations ?? []

  // 2. 按目录、Agent 与对话分别展示。
  return (
    <ToolCard
      {...props}
      resultSummary={
        hasResults && (
          <ToolMeta
            items={[
              t("world.tools.agentCount", { count: agents.length }),
              t("world.tools.modelCount", {
                count: models.length,
              }),
              t("world.tools.conversationCount", {
                count: conversations.length,
              }),
            ]}
          />
        )
      }
    >
      {hasResults ? (
        <>
          {content.default_cwd && (
            <DetailSection label={t("world.tools.defaultDirectory")}>
              <OverflowTooltip className="truncate text-code">
                {content.default_cwd}
              </OverflowTooltip>
            </DetailSection>
          )}
          {agents.length > 0 && (
            <DetailSection
              label={t("world.tools.agentCount", { count: agents.length })}
            >
              <AgentDefinitionList agents={agents} />
            </DetailSection>
          )}
          {models.length > 0 && (
            <DetailSection
              label={t("world.tools.modelCount", { count: models.length })}
            >
              <ul className="min-w-0 divide-y">
                {models.map((model) => {
                  const modelRef = formatModelRef(model.ref)
                  return (
                    <li key={modelRef} className="min-w-0 py-2">
                      <OverflowTooltip className="block truncate text-table">
                        {model.display_name || (
                          <span className="text-code">{modelRef}</span>
                        )}
                      </OverflowTooltip>
                    </li>
                  )
                })}
              </ul>
            </DetailSection>
          )}
          {conversations.length > 0 && (
            <DetailSection label={t("world.tools.recentConversations")}>
              <ul className="min-w-0 divide-y">
                {conversations.map((conversation) => (
                  <li
                    key={conversation.conversation_id}
                    className="flex min-w-0 flex-col gap-1 py-2"
                  >
                    <OverflowTooltip className="truncate text-table">
                      {conversation.title || (
                        <span className="text-code">
                          {conversation.conversation_id}
                        </span>
                      )}
                    </OverflowTooltip>
                    {conversation.title && (
                      <OverflowTooltip className="truncate text-code color-muted">
                        {conversation.conversation_id}
                      </OverflowTooltip>
                    )}
                    <OverflowTooltip className="truncate text-code color-muted">
                      {conversation.cwd}
                    </OverflowTooltip>
                    {conversation.running && (
                      <ToolMeta
                        items={[t("conversation.tool.state.running")]}
                      />
                    )}
                  </li>
                ))}
              </ul>
            </DetailSection>
          )}
          <WorldRawResult content={content} viewKey={props.viewKey} />
        </>
      ) : undefined}
    </ToolCard>
  )
}

// read_world_conversation：列出远端会话与这一页历史的单行预览。
export function ReadWorldConversationTool(props: ToolRendererProps) {
  // 1. 取出会话、历史及分页位置。
  const { t } = useTranslation()
  const content = props.result?.content as ReadConversationResult | undefined
  const hasResults =
    content != null &&
    typeof content === "object" &&
    Object.hasOwn(content, "items")
  const sessions = content?.sessions ?? []
  const items = content?.items ?? []
  const hiddenReasoning = getTrailingEncryptedReasoningIndices(items)
  const visibleItems = items.flatMap(({ ordinal, item }, index) =>
    item && !hiddenReasoning.has(index) ? [{ ordinal, item }] : []
  )
  const nextCursor = content?.next_cursor
  const toolNames = new Map(
    items.flatMap(({ item }) =>
      item?.tool_call
        ? [[item.tool_call.call_id, item.tool_call.name] as const]
        : []
    )
  )

  // 2. 显示会话目录和简洁历史预览。
  return (
    <ToolCard
      {...props}
      resultSummary={
        hasResults && (
          <ToolMeta
            items={[
              content?.title,
              t("world.tools.sessionCount", { count: sessions.length }),
              t("world.tools.itemCount", { count: visibleItems.length }),
              !!nextCursor && t("world.tools.moreHistory"),
            ]}
          />
        )
      }
    >
      {hasResults ? (
        <>
          {sessions.length > 0 && (
            <DetailSection
              label={t("world.tools.sessionCount", { count: sessions.length })}
            >
              <ul className="min-w-0 divide-y">
                {sessions.map((session) => (
                  <li
                    key={session.session_id}
                    className="flex min-w-0 flex-col gap-1 py-2"
                  >
                    <OverflowTooltip className="truncate text-table">
                      {session.task_name || (
                        <span className="text-code">
                          {session.agent_name || session.session_id}
                        </span>
                      )}
                    </OverflowTooltip>
                    <OverflowTooltip className="truncate text-code color-muted">
                      {session.session_id}
                    </OverflowTooltip>
                    <ToolMeta
                      items={[
                        session.task_name && session.agent_name && (
                          <span className="text-code">
                            {session.agent_name}
                          </span>
                        ),
                        session.model?.ref && (
                          <OverflowTooltip className="block max-w-48 truncate text-code">
                            {formatModelRef(session.model.ref)}
                          </OverflowTooltip>
                        ),
                        session.running && t("conversation.tool.state.running"),
                      ]}
                    />
                  </li>
                ))}
              </ul>
            </DetailSection>
          )}
          {visibleItems.length > 0 && (
            <DetailSection
              label={t("world.tools.itemCount", { count: visibleItems.length })}
            >
              <ul
                data-process-world-history
                className="max-h-96 min-w-0 divide-y overflow-y-auto"
              >
                {visibleItems.map(({ ordinal, item }) => {
                  const message =
                    item.message &&
                    getContentText(
                      (item.message.content ?? []).filter(
                        (part) => part != null
                      )
                    )
                  const toolName = item.tool_call?.name
                  const action = toolName && getToolActionLabel(toolName, t)
                  const toolCallPreview = toolName && (
                    <SummaryParts
                      parts={[action !== toolName && action, toolName]}
                    />
                  )
                  const toolResult = item.tool_result
                  const resultContent = toolResult?.content
                  const resultText =
                    typeof resultContent === "string"
                      ? resultContent
                      : getStringField(resultContent, "text") ||
                        getStringField(resultContent, "output") ||
                        getFirstStringField(resultContent)
                  const resultPreview = toolResult && (
                    <SummaryParts
                      parts={[
                        t(
                          toolResult.error
                            ? "conversation.tool.state.failed"
                            : "conversation.tool.result"
                        ),
                        toolResult.call_id && toolNames.get(toolResult.call_id),
                        toolResult.error?.message ||
                          toolResult.error?.code ||
                          resultText,
                      ]}
                    />
                  )
                  const preview =
                    message ||
                    toolCallPreview ||
                    resultPreview ||
                    item.reasoning?.summary?.join("") ||
                    item.reasoning?.content?.join("")
                  return (
                    <li
                      key={ordinal}
                      className="flex min-w-0 items-baseline gap-2 py-2"
                    >
                      <span className="shrink-0 text-caption color-muted">
                        #{ordinal}
                      </span>
                      <OverflowTooltip className="truncate text-table">
                        {preview || item.kind}
                      </OverflowTooltip>
                    </li>
                  )
                })}
              </ul>
              {!!nextCursor && (
                <ToolMeta
                  items={[t("world.tools.nextCursor", { cursor: nextCursor })]}
                />
              )}
            </DetailSection>
          )}
          <WorldRawResult content={content} viewKey={props.viewKey} />
        </>
      ) : undefined}
    </ToolCard>
  )
}

// 远端工具卡在结构化预览后保留完整结果。
function WorldRawResult({
  content,
  viewKey,
}: {
  content: unknown
  viewKey: string
}) {
  // 1. 显示可逐项展开的原始数据。
  const { t } = useTranslation()
  return (
    <DetailSection label={t("conversation.panel.rawData")}>
      <JsonView
        value={content}
        defaultExpandDepth={0}
        viewStateKey={viewKey + ":result"}
      />
    </DetailSection>
  )
}

const interruptStatusKeys = {
  cancel_requested: "conversation.tool.agent.interrupt.cancelRequested",
  no_active_turn: "conversation.tool.agent.interrupt.noActiveTurn",
} as const

// interrupt_world_session：显示中断请求的目标、状态与轮次 ID。
export function InterruptWorldSessionTool(props: ToolRendererProps) {
  // 1. 用结果中解析出的目标和状态显示中断请求。
  const { t } = useTranslation()
  const content = props.result?.content
  const target = getStringField(content, "session_id")
  const status = getStringField(content, "status")
  const turnID = getStringField(content, "turn_id")
  return (
    <ToolCard
      {...props}
      resultSummary={
        status && (
          <KnownValueLabel labelKeys={interruptStatusKeys} value={status} />
        )
      }
      target={
        target && (
          <OverflowTooltip className="truncate text-code">
            {target}
          </OverflowTooltip>
        )
      }
    >
      {status ? (
        turnID ? (
          <DetailSection label={t("world.tools.turnID")}>
            <OverflowTooltip className="truncate text-code">
              {turnID}
            </OverflowTooltip>
          </DetailSection>
        ) : (
          false
        )
      ) : undefined}
    </ToolCard>
  )
}
