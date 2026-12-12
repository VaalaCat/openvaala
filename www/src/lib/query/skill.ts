import {
  mutationOptions,
  queryOptions,
  type QueryClient,
} from "@tanstack/react-query"
import type { ServerConnection } from "../api/server-connection"
import type {
  ConversationID,
  ExecutorSettings,
  SetSkillDisabledParams,
} from "../api/protocol.gen"

// SkillTarget 说明查谁的 Skills：已有对话，或者还没创建的对话的 Agent 和 Executor 设置
export type SkillTarget =
  | { conversationID: ConversationID }
  | { agentName: string; executorSettings: ExecutorSettings }

// 读取已有对话或草稿的 Skill 目录，分别缓存管理列表和补全列表。
export function skillListOptions(
  connection: ServerConnection,
  target: SkillTarget,
  includeDisabled = false
) {
  // 1. 按对话或草稿的 Agent 和 Executor 设置构造请求。
  const params =
    "conversationID" in target
      ? { conversation_id: target.conversationID }
      : {
          agent_name: target.agentName,
          executor_settings: target.executorSettings,
        }

  // 2. 管理列表包含禁用项，补全沿用默认请求。
  return queryOptions({
    queryKey: [connection.getServerID(), "skills", target, includeDisabled],
    queryFn: () =>
      connection.call("skill/list", {
        ...params,
        ...(includeDisabled ? { include_disabled: true } : {}),
      }),
  })
}

// 保存全局 Skill 开关并刷新该服务器的 Skill 目录。
export function setSkillDisabledOptions(connection: ServerConnection) {
  return mutationOptions({
    // 1. 写入服务端配置。
    mutationFn: (params: SetSkillDisabledParams) =>
      connection.call("skill/setDisabled", params),
    // 2. 刷新管理列表和输入补全。
    onSuccess: (_result, _params, _onMutateResult, { client }) =>
      refreshSkillLists(client, connection.getServerID()),
  })
}

// 刷新服务器或指定对话的 Skill 管理列表和输入补全。
export async function refreshSkillLists(
  queryClient: QueryClient,
  serverID: string,
  conversationID?: ConversationID
) {
  const queryKey = conversationID
    ? [serverID, "skills", { conversationID }]
    : [serverID, "skills"]

  // 1. 取消保存或配置切换前开始的目录请求。
  await queryClient.cancelQueries({ queryKey })

  // 2. 保留管理列表并标记过期；丢弃旧补全。正在使用的目录立即重读。
  await Promise.all([
    queryClient.invalidateQueries({
      queryKey,
      predicate: ({ queryKey }) => queryKey[3] === true,
    }),
    queryClient.resetQueries({
      queryKey,
      predicate: ({ queryKey }) => queryKey[3] === false,
    }),
  ])
}
