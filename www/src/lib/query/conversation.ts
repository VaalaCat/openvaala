import {
  infiniteQueryOptions,
  mutationOptions,
  queryOptions,
} from "@tanstack/react-query"
import type { InfiniteData, QueryClient } from "@tanstack/react-query"
import { cacheSavedSettings } from "./client"
import type { ServerConnection } from "../api/server-connection"
import type {
  ConversationID,
  CreateConversationParams,
  ExecutorSettings,
  ForkConversationParams,
  ListConversationsParams,
  ListConversationsResult,
  ModelSelection,
  Order,
  RecordCursor,
  ProjectParams,
  SetProjectNameParams,
  ListProjectsParams,
  Session,
  SubmitInputParams,
} from "../api/protocol.gen"

// 新对话固定用的 Agent，和 TUI 缺省的 run.agent_name 一致
export const newConversationAgentName = "default"

// 最近更新的对话取多少条
const recentConversationLimit = 50

// ConversationListFilter 是对话列表的搜索词、归档、排序等条件；翻页游标由 queryFn 按页补上
export type ConversationListFilter = Omit<ListConversationsParams, "cursor">

export const conversationListOrder: Order = {
  by: "updated_at",
  direction: "desc",
}

// 对话列表，按 next_cursor 翻页；条件都在 key 里，换条件就是另一份缓存。切回窗口时重取，带上其他客户端的新建、改名、归档和删除
export function conversationListOptions(
  connection: ServerConnection | undefined,
  filter: ConversationListFilter,
  nextLimit = filter.limit
) {
  return infiniteQueryOptions({
    queryKey: [
      connection?.getServerID(),
      "conversations",
      filter,
      nextLimit,
    ] as const,
    enabled: () => connection?.$state.get() === "connected",
    queryFn: ({ pageParam }) =>
      connection!.call("conversation/list", {
        ...filter,
        cursor: pageParam,
        limit: pageParam ? nextLimit : filter.limit,
      }),
    initialPageParam: undefined as RecordCursor<ConversationID> | undefined,
    getNextPageParam: (page) => page.next_cursor,
    refetchOnWindowFocus: true,
  })
}

// 一个对话的记录（标题、Executor 设置等），不打开对话；key 在对话列表之下，列表过期时它也过期
export function conversationOptions(
  connection: ServerConnection,
  conversationID: ConversationID
) {
  return queryOptions({
    queryKey: [connection.getServerID(), "conversations", conversationID],
    queryFn: () =>
      connection.call("conversation/read", { conversation_id: conversationID }),
  })
}

// 最近更新的对话（最多 recentConversationLimit 条，不含归档）：新对话页用第一条预填工作位置，目录下拉用它们列出最近用过的目录。
// key 在对话列表之下，建对话、改设置之后随列表一起过期
export function recentConversationsOptions(connection: ServerConnection) {
  return queryOptions({
    queryKey: [connection.getServerID(), "conversations", "recent"],
    queryFn: () =>
      connection.call("conversation/list", {
        archived: false,
        order: { by: "updated_at", direction: "desc" },
        limit: recentConversationLimit,
      }),
    // 读失败后，目录框挂载时不重新请求；失败只是不显示预填和「最近用过」
    retryOnMount: false,
  })
}

// 从分页对话列表或最近对话列表的缓存取一条记录。
export function getCachedConversationListEntry(
  client: QueryClient,
  serverID: string,
  conversationID: ConversationID
) {
  const entries = client.getQueriesData<
    InfiniteData<ListConversationsResult> | ListConversationsResult
  >({
    queryKey: [serverID, "conversations"],
    predicate: ({ queryKey }) =>
      typeof queryKey[2] === "object" || queryKey[2] === "recent",
  })
  for (const [, list] of entries) {
    if (!list) continue
    const pages = "pages" in list ? list.pages : [list]
    for (const page of pages) {
      const entry = page.conversations?.find(
        ({ conversation }) => conversation.id === conversationID
      )
      if (entry) return entry
    }
  }
}

// 新对话提交第一条输入、分叉、归档、删除、改标题、改 Executor 设置之后，所有条件下的对话列表和对话记录都过期
export function invalidateConversations(
  queryClient: QueryClient,
  connection: ServerConnection
): void {
  void queryClient.invalidateQueries({
    queryKey: [connection.getServerID(), "conversations"],
  })
}

// 项目列表跟随本台对话的写入、推送、重连和窗口焦点更新。
export function projectListOptions(
  connection: ServerConnection,
  source: ListProjectsParams["source"]
) {
  return queryOptions({
    queryKey: [connection.getServerID(), "conversations", "projects", source],
    enabled: () => connection.$state.get() === "connected",
    queryFn: () => connection.call("project/list", { source }),
    refetchOnWindowFocus: true,
  })
}

export function renameProjectOptions(connection: ServerConnection) {
  return mutationOptions({
    mutationFn: (params: SetProjectNameParams) =>
      connection.call("project/setName", params),
    onSuccess: (_result, _params, _onMutateResult, context) =>
      invalidateConversations(context.client, connection),
  })
}

export function deleteProjectOptions(connection: ServerConnection) {
  return mutationOptions({
    mutationFn: (params: ProjectParams) =>
      connection.call("project/delete", params),
    onSuccess: (_result, _params, _onMutateResult, context) =>
      invalidateConversations(context.client, connection),
  })
}

// 建对话；serve 不列出还没有输入的对话，所以列表等第一条输入提交后才过期
export function createConversationOptions(connection: ServerConnection) {
  return mutationOptions({
    mutationFn: (params: CreateConversationParams) =>
      connection.call("conversation/create", params),
  })
}

// 新对话的第一条输入，提交成功后对话出现在列表里
export function submitFirstInputOptions(connection: ServerConnection) {
  return mutationOptions({
    mutationFn: (params: SubmitInputParams) =>
      connection.call("conversation/submitInput", params),
    onSuccess: (_result, _variables, _onMutateResult, context) =>
      invalidateConversations(context.client, connection),
  })
}

export function renameConversationOptions(connection: ServerConnection) {
  return mutationOptions({
    mutationFn: (variables: {
      conversationID: ConversationID
      title: string
    }) =>
      connection.call("conversation/setTitle", {
        conversation_id: variables.conversationID,
        title: variables.title,
      }),
    onSuccess: (_result, _variables, _onMutateResult, context) =>
      invalidateConversations(context.client, connection),
  })
}

// 分叉按草稿选好的工作位置建对话，截取位置和模型由草稿指定。
export function forkConversationOptions(connection: ServerConnection) {
  return mutationOptions({
    mutationFn: (params: ForkConversationParams) =>
      connection.call("conversation/fork", params),
    onSuccess: (_result, _variables, _onMutateResult, context) =>
      invalidateConversations(context.client, connection),
  })
}

// 原生会话使用保存的模型，外部会话用 Agent 名作为 Provider。
export function getForkSourceModel(
  session?: Session,
  externalModel?: string
): ModelSelection | undefined {
  return session?.external
    ? {
        ref: {
          provider_id: session.agent_name,
          model_id: externalModel || "default",
        },
      }
    : session?.model
}

export function archiveConversationOptions(connection: ServerConnection) {
  return mutationOptions({
    mutationFn: (variables: {
      conversationID: ConversationID
      archived: boolean
    }) =>
      connection.call("conversation/setArchived", {
        conversation_id: variables.conversationID,
        archived: variables.archived,
      }),
    onSuccess: (_result, _variables, _onMutateResult, context) =>
      invalidateConversations(context.client, connection),
  })
}

export function deleteConversationOptions(connection: ServerConnection) {
  return mutationOptions({
    mutationFn: (conversationID: ConversationID) =>
      connection.call("conversation/delete", {
        conversation_id: conversationID,
      }),
    onSuccess: (_result, _variables, _onMutateResult, context) =>
      invalidateConversations(context.client, connection),
  })
}

// 换对话的 Executor 设置（完整的新设置）；可用 Skill、MCP 连接和 Session 详情跟着 Executor 变，一起过期
export function setExecutorSettingsOptions(connection: ServerConnection) {
  return mutationOptions({
    mutationFn: (variables: {
      conversationID: ConversationID
      executorSettings: ExecutorSettings
    }) =>
      connection.call("conversation/setExecutorSettings", {
        conversation_id: variables.conversationID,
        executor_settings: variables.executorSettings,
      }),
    onSuccess: async (result, { conversationID }, _onMutateResult, context) => {
      await cacheSavedSettings(
        context.client,
        conversationOptions(connection, conversationID).queryKey,
        () => result,
        false
      )
      void invalidateConversations(context.client, connection)
      for (const segment of ["skills", "mcpServers", "sessionDetails"])
        void context.client.invalidateQueries({
          queryKey: [connection.getServerID(), segment],
        })
    },
  })
}
