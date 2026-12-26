import type { ConversationID, SessionID } from "./api/protocol.gen"

// serve 首页，也是新对话页
export function getServerPath(serverID: string): string {
  return "/s/" + serverID
}

export type ContactsTab = "contacts" | "messages" | "threads"

export function getContactsPath(
  serverID: string,
  { tab, peer }: { tab?: ContactsTab; peer?: string } = {}
): string {
  const query = new URLSearchParams()
  if (tab && tab !== "contacts") query.set("tab", tab)
  if (peer) query.set("peer", peer)
  const path = getServerPath(serverID) + "/contacts"
  return query.size ? `${path}?${query}` : path
}

// 对话的主 Session 页
export function getConversationPath(
  serverID: string,
  conversationID: ConversationID
): string {
  return getServerPath(serverID) + "/c/" + conversationID
}

// 对话里一个子 Agent 的 Session 页
export function getSessionPath(
  serverID: string,
  conversationID: ConversationID,
  sessionID: SessionID
): string {
  return (
    getConversationPath(serverID, conversationID) + "/sessions/" + sessionID
  )
}

// SettingsSection 是设置页的一节，对应 /settings/<section>
export type SettingsSection =
  | "general"
  | "appearance"
  | "providers"
  | "agents"
  | "executors"
  | "hooks"
  | "skills"
  | "archived"
  | "world-admin"

// 页面跳转只保留侧栏搜索词和来源筛选。
export function getConversationListSearch(search: string): string {
  const params = new URLSearchParams(search)
  const keyword = params.get("q")
  const source = params.get("source")
  const filters = new URLSearchParams()
  if (keyword) filters.set("q", keyword)
  if (source === "world" || source === "all") filters.set("source", source)
  return filters.size ? "?" + filters.toString() : ""
}

// 设置页的一节
export function getSettingsPath(
  serverID: string,
  section: SettingsSection
): string {
  return getServerPath(serverID) + "/settings/" + section
}

// 新增模型服务页
export function getProviderCreatePath(serverID: string): string {
  return getSettingsPath(serverID, "providers") + "/new"
}

// 编辑模型服务页，Provider id 放在 search param 里
export function getProviderEditPath(
  serverID: string,
  providerID: string
): string {
  // id 可能带 "."，放进路径段时刷新会被 serve 当成静态文件。
  return (
    getSettingsPath(serverID, "providers") +
    "/edit?" +
    new URLSearchParams({ id: providerID }).toString()
  )
}

// 新增 SSH Executor 页
export function getExecutorCreatePath(serverID: string): string {
  return getSettingsPath(serverID, "executors") + "/new"
}

// 编辑 Executor 页，Executor id 放在 search param 里
export function getExecutorEditPath(
  serverID: string,
  executorID: string
): string {
  return (
    getSettingsPath(serverID, "executors") +
    "/edit?" +
    new URLSearchParams({ id: executorID }).toString()
  )
}

// 安装和连接命令是 Executor 编辑页的子页。
export function getExecutorCommandsPath(
  serverID: string,
  executorID: string
): string {
  return (
    getSettingsPath(serverID, "executors") +
    "/edit/commands?" +
    new URLSearchParams({ id: executorID }).toString()
  )
}

// 按编辑器入口保留页内草稿；子页只改变入口后的路径。
export function getSettingsEditorRoot(pathname: string): string | undefined {
  return pathname.match(
    /^(\/s\/[^/]+\/settings\/(?:(?:agents|providers)\/(?:new|edit)|executors\/edit|world-admin))(?:\/|$)/
  )?.[1]
}
