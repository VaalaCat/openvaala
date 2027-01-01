import type { AgentConfig } from "@/lib/api/protocol.gen"
import { sameDraftJSON } from "@/lib/draft-baseline"

export function agentEnvRows(env?: Record<string, string>) {
  return Object.entries(env ?? {}).map(([name, value]) => ({ name, value }))
}

export function toAgentDraft(saved: AgentConfig) {
  return {
    config: {
      ...saved,
      tools: saved.tools?.length ? saved.tools : undefined,
      skills: saved.skills?.length ? saved.skills : undefined,
    },
    env: agentEnvRows(saved.acp?.env),
  }
}

// 只比较设置页能改的字段。MCP 的空名单不等于继承。
export function isSameAgentDraft(
  a: ReturnType<typeof toAgentDraft>,
  b: ReturnType<typeof toAgentDraft>
) {
  const editable = ({ config, env }: ReturnType<typeof toAgentDraft>) => ({
    name: config.name,
    type: config.type ?? "native",
    description: config.description ?? "",
    tools: config.tools,
    skills: config.skills,
    mcp_servers: config.mcp_servers,
    ...((!config.type || config.type === "native") && {
      code_mode: config.code_mode ?? true,
      instructions: config.instructions ?? "",
      root_instructions: config.root_instructions ?? "",
      model: config.model,
      compact_model: config.compact_model,
      max_steps: config.max_steps,
    }),
    ...(config.type === "acp" && {
      command: config.acp?.command ?? "",
      args: config.acp?.args?.join("\n") ?? "",
      env: [...env].sort((a, b) => a.name.localeCompare(b.name)),
    }),
  })
  return sameDraftJSON(editable(a), editable(b))
}

// 编辑页只覆盖表单字段；外部 Agent 的隐藏配置沿用最新定义。
export function mergeAgentSettings(
  latest: AgentConfig,
  draft: AgentConfig
): AgentConfig {
  const merged = {
    ...latest,
    description: draft.description,
    tools: draft.tools,
    skills: draft.skills,
    mcp_servers: draft.mcp_servers,
  }
  if (draft.type === "acp") {
    return {
      ...merged,
      acp: {
        ...latest.acp,
        command: draft.acp?.command ?? "",
        args: draft.acp?.args,
        env: draft.acp?.env,
      },
    }
  }
  if (!draft.type || draft.type === "native") {
    return {
      ...merged,
      code_mode: draft.code_mode,
      model: draft.model,
      compact_model: draft.compact_model,
      max_steps: draft.max_steps,
      instructions: draft.instructions,
      root_instructions: draft.root_instructions,
    }
  }
  return merged
}
