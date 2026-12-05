import { SummaryParts } from "@/components/base/summary-parts"
import { Trans, useTranslation } from "react-i18next"
import { OverflowTooltip } from "@/components/base/overflow-tooltip"
import {
  KnownValueLabel,
  ToolCard,
  ToolMeta,
} from "@/components/conversation/tool-call-view"
import type { ToolRendererProps } from "@/lib/item-renderers"
import {
  getArrayField,
  getBooleanField,
  getStringField,
  getToolArgumentPreview,
} from "@/lib/tool-arguments"

const mcpStatusKeys = {
  connecting: "conversationSettings.mcp.connecting",
  connected: "conversationSettings.mcp.connected",
  failed: "conversationSettings.mcp.failed",
} as const

// list_executors：显示默认 Executor、执行环境目录和 MCP 连接状态。
export function ListExecutorsTool(props: ToolRendererProps) {
  // 1. 读取 Executor 列表和默认项，生成参数与结果摘要。
  const { t } = useTranslation()
  const content = props.result?.content
  const executors = getArrayField(content, "executors")
  const defaultID = getStringField(content, "default_executor_id")
  const hasResults =
    content != null &&
    typeof content === "object" &&
    Object.hasOwn(content, "executors")
  const summary = [
    ...getToolArgumentPreview(props.call.name, props.arguments.value, t),
    hasResults &&
      t("conversation.tool.executor.count", { count: executors.length }),
    defaultID && (
      <Trans
        i18nKey="conversation.tool.executor.defaultID"
        values={{ id: defaultID }}
        components={{ value: <span className="text-code" /> }}
      />
    ),
  ]

  // 2. 列出每个 Executor 的环境信息与 MCP 连接结果。
  return (
    <ToolCard {...props} argumentSummary={<SummaryParts parts={summary} />}>
      {hasResults ? (
        <ul className="min-w-0 divide-y">
          {executors.map((executor) => {
            const id = getStringField(executor, "id")
            const directory = getStringField(executor, "workspace_directory")
            const description = getStringField(executor, "description")
            const servers = getArrayField(executor, "mcp_servers")
            return (
              <li key={id} className="flex min-w-0 flex-col gap-1 py-2">
                <OverflowTooltip className="truncate text-code">
                  {id}
                </OverflowTooltip>
                <ToolMeta
                  items={[
                    getStringField(executor, "kind"),
                    id === defaultID &&
                      t("conversationSettings.executor.default"),
                    getBooleanField(executor, "is_dynamic") &&
                      t("conversation.tool.executor.dynamic"),
                    t("conversationSettings.mcp.tools", {
                      count: getArrayField(executor, "tools").length,
                    }),
                  ]}
                />
                {directory && (
                  <OverflowTooltip className="truncate text-code">
                    {directory}
                  </OverflowTooltip>
                )}
                {description && (
                  <p className="text-caption wrap-anywhere color-subtle">
                    {description}
                  </p>
                )}
                {servers.length > 0 && (
                  <ul className="min-w-0 pl-2">
                    {servers.map((server) => {
                      const serverID = getStringField(server, "server_id")
                      const status = getStringField(server, "status")
                      const error = getStringField(server, "error")
                      return (
                        <li key={serverID} className="min-w-0 py-1">
                          <ToolMeta
                            items={[
                              <OverflowTooltip className="block max-w-48 truncate text-code">
                                {serverID}
                              </OverflowTooltip>,
                              status && (
                                <KnownValueLabel
                                  labelKeys={mcpStatusKeys}
                                  value={status}
                                />
                              ),
                            ]}
                          />
                          {error && (
                            <p className="text-caption wrap-anywhere whitespace-pre-wrap color-destructive">
                              {error}
                            </p>
                          )}
                        </li>
                      )
                    })}
                  </ul>
                )}
              </li>
            )
          })}
        </ul>
      ) : undefined}
    </ToolCard>
  )
}
