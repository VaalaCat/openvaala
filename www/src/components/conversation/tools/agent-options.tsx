import { SummaryParts } from "@/components/base/summary-parts"
import { useTranslation } from "react-i18next"
import { OverflowTooltip } from "@/components/base/overflow-tooltip"
import { SessionLink } from "@/components/conversation/session-link"
import { ToolCard, ToolMeta } from "@/components/conversation/tool-call-view"
import type { AgentInfo } from "@/lib/api/protocol.gen"
import type { ToolRendererProps } from "@/lib/item-renderers"
import { getStringField, parseAgentOptionGroups } from "@/lib/tool-arguments"
import { formatModelRef } from "@/lib/utils"

// 列出 Agent 的名称、类型、默认模型和说明。
export function AgentDefinitionList({ agents }: { agents: AgentInfo[] }) {
  // 1. 逐条显示 Agent 定义。
  const { t } = useTranslation()
  return (
    <ul className="min-w-0 divide-y">
      {agents.map((agent) => (
        <li key={agent.name} className="flex min-w-0 flex-col gap-1 py-2">
          <OverflowTooltip className="truncate text-code">
            {agent.name}
          </OverflowTooltip>
          <ToolMeta
            items={[
              agent.type === "native"
                ? t("settings.agents.native")
                : agent.type?.toUpperCase(),
              agent.default_model && (
                <OverflowTooltip className="block max-w-48 truncate text-code">
                  {formatModelRef(agent.default_model)}
                </OverflowTooltip>
              ),
            ]}
          />
          {agent.description && (
            <p className="text-caption wrap-anywhere color-subtle">
              {agent.description}
            </p>
          )}
        </li>
      ))}
    </ul>
  )
}

// list_agent_definitions：详情显示可新建会话的 Agent 定义。
export function ListAgentDefinitionsTool(props: ToolRendererProps) {
  // 1. 读取 Agent 目录并显示列表。
  const { t } = useTranslation()
  const content = props.result?.content as
    { agents?: AgentInfo[] | null } | undefined
  const agents = content?.agents ?? []
  const hasResults =
    content != null &&
    typeof content === "object" &&
    Object.hasOwn(content, "agents")
  return (
    <ToolCard
      {...props}
      resultSummary={
        hasResults && t("world.tools.agentCount", { count: agents.length })
      }
    >
      {agents.length ? (
        <AgentDefinitionList agents={agents} />
      ) : hasResults ? (
        false
      ) : undefined}
    </ToolCard>
  )
}

// get_agent_options：按 Agent 或会话显示选项组和当前值。
export function GetAgentOptionsTool(props: ToolRendererProps) {
  // 1. 收集选项组并链接会话目标。
  const { t } = useTranslation()
  const {
    arguments: { value },
    result,
    sync,
  } = props
  const sessionID = getStringField(value, "session_id")
  const groups = !result?.error
    ? parseAgentOptionGroups(result?.content)
    : undefined

  // 2. 列出各组的可选值、当前值和说明。
  return (
    <ToolCard
      {...props}
      target={sessionID && <SessionLink sync={sync} sessionID={sessionID} />}
      resultSummary={
        groups &&
        t("conversation.tool.options.groups", { count: groups.length })
      }
    >
      {groups ? (
        <ul className="min-w-0 divide-y">
          {groups.map((group) => (
            <li
              key={group.kind + ":" + group.id}
              className="flex flex-col gap-1 py-2"
            >
              <OverflowTooltip className="truncate text-table">
                {group.label || <span className="text-code">{group.id}</span>}
              </OverflowTooltip>
              <ul className="min-w-0 pl-2 text-caption color-subtle">
                {group.options?.map((option) => (
                  <li key={option.value} className="wrap-anywhere">
                    <SummaryParts
                      parts={[
                        option.label || (
                          <span className="text-code">{option.value}</span>
                        ),
                        option.value === group.current_value &&
                          t("conversation.tool.options.selected"),
                      ]}
                    />
                    {option.description && <> — {option.description}</>}
                  </li>
                ))}
              </ul>
            </li>
          ))}
        </ul>
      ) : undefined}
    </ToolCard>
  )
}

// set_agent_option 和 reload_agent：显示目标会话及操作结果。
export function ChangeAgentTool(props: ToolRendererProps) {
  // 1. 显示会话和操作参数，成功时显示确认文案。
  const { t } = useTranslation()
  const {
    arguments: { value },
    state,
    sync,
  } = props
  const sessionID = getStringField(value, "session_id")
  return (
    <ToolCard
      {...props}
      target={sessionID && <SessionLink sync={sync} sessionID={sessionID} />}
      displayedArguments={["session_id"]}
      resultSummary={state === "succeeded" && t("conversation.tool.completed")}
    >
      {state === "succeeded" ? false : undefined}
    </ToolCard>
  )
}
