import { queryOptions } from "@tanstack/react-query"
import { agentCatalogOptions } from "./agent-settings"
import type { ServerConnection } from "../api/server-connection"
import type {
  ListModelsParams,
  AgentInfo,
  ModelDefinition,
} from "../api/protocol.gen"

// agentName 能用的模型；agentName 为空时不含 Agent 默认模型
export function modelListOptions(
  connection: ServerConnection,
  agentName: string,
  scope?: Omit<ListModelsParams, "agent_name">
) {
  return queryOptions({
    queryKey: [connection.getServerID(), "models", agentName, scope],
    queryFn: async ({ client }) => {
      const result = await connection.call("model/list", {
        agent_name: agentName,
        ...scope,
      })
      if (agentName || scope) return result
      const catalog = await client.fetchQuery(agentCatalogOptions(connection))
      const external = new Set(
        catalog.agents
          .filter((agent) => agent.type !== "native")
          .map((agent) => agent.name)
      )
      return {
        ...result,
        models: result.models.filter(
          (model) => model && !external.has(model.ref.provider_id)
        ),
      }
    },
  })
}

export { agentCatalogOptions } from "./agent-settings"

// 同一原生模型可由不同 Agent 执行，选择时同时保留模型引用和执行者。
export type SessionModelChoice = ModelDefinition & { agentName?: string }

// 合并会话实时模型和同一工作位置的其他 Agent 候选。
export function getSessionModelChoices(
  current: string,
  agents: AgentInfo[],
  live: ModelDefinition[],
  catalog: ModelDefinition[]
): SessionModelChoice[] {
  // 1. 当前驱动优先使用订阅对应的模型，其他驱动使用工作位置的目录。
  const external = new Set(
    agents.filter((agent) => agent.type === "acp").map((agent) => agent.name)
  )
  const native = external.has(current)
    ? catalog.filter((model) => !external.has(model.ref.provider_id))
    : live
  const choices: SessionModelChoice[] = []
  // 2. 原生模型根据所属 Agent 分组，外部模型按品牌展示。
  for (const agent of agents) {
    const models =
      agent.type === "native"
        ? native
        : agent.name === current
          ? live
          : catalog.filter((model) => model.ref.provider_id === agent.name)
    for (const model of models)
      choices.push({ ...model, agentName: agent.name })
  }
  return choices
}
