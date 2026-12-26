import { atom } from "nanostores"
import {
  isOpenVaalaAppHost,
  subscribeAppState,
  setAppPreference,
} from "./api/app-bridge"
import { persistentAtom } from "@nanostores/persistent"
import type { Conversation, Project } from "./api/protocol.gen"
import { getConversationWorkLocation } from "./work-location"

export type LinkOpenBehavior = "ask" | "system" | "workspace"

// 对话里的网页链接按本机偏好打开，未设置时每次询问。
export const $linkOpenBehavior = isOpenVaalaAppHost()
  ? atom<LinkOpenBehavior>("ask")
  : persistentAtom<LinkOpenBehavior>("openvaala.linkOpenBehavior", "ask", {
      encode: (value) => value,
      decode: (value) =>
        value === "system" || value === "workspace" ? value : "ask",
    })

if (isOpenVaalaAppHost()) {
  subscribeAppState(({ linkOpenBehavior }) =>
    $linkOpenBehavior.set(
      linkOpenBehavior === "system" || linkOpenBehavior === "workspace"
        ? linkOpenBehavior
        : "ask"
    )
  )
}

// 独立网页保存到浏览器；App 内等宿主确认后同步。
export async function setLinkOpenBehavior(linkOpenBehavior: LinkOpenBehavior) {
  if (isOpenVaalaAppHost()) await setAppPreference({ linkOpenBehavior })
  else $linkOpenBehavior.set(linkOpenBehavior)
}

export type ConversationListView = "directory" | "time"

// 视图按当前服务器保存，项目的展开状态按所属服务器和位置保存。
export const $conversationListDisplay = persistentAtom<
  Record<string, { view?: ConversationListView }>
>(
  "openvaala.conversationListDisplay",
  {},
  { encode: JSON.stringify, decode: parseDisplay }
)
export const $expandedProjects = persistentAtom<Record<string, boolean>>(
  "openvaala.expandedProjects",
  {},
  { encode: JSON.stringify, decode: parseDisplay }
)

// 手动排序只在当前浏览器保存；空列表表示按最近活跃排序。
export const $sidebarProjectOrder = persistentAtom<string[]>(
  "openvaala.sidebarProjectOrder",
  [],
  {
    listen: false,
    encode: JSON.stringify,
    decode(value) {
      try {
        const keys: unknown = JSON.parse(value)
        return Array.isArray(keys)
          ? keys.filter((key) => typeof key === "string")
          : []
      } catch {
        return []
      }
    },
  }
)

function parseDisplay<T>(value: string): Record<string, T> {
  try {
    return JSON.parse(value) ?? {}
  } catch {
    return {}
  }
}

export function getProjectKey(
  serverID: string,
  executorID: string,
  directory: string
) {
  return JSON.stringify([serverID, directory ? executorID : "", directory])
}

// 只给目录视图可见的对话计算组键；没有工作目录时归入该服务器的未归属组。
export function getConversationProjectKey(
  serverID: string,
  conversation: Conversation,
  source = "local"
) {
  if (
    conversation.archived_at ||
    (source !== "all" && source !== (conversation.source ?? "local"))
  )
    return undefined
  const { executorID, directory } = getConversationWorkLocation(conversation)
  return getProjectKey(serverID, executorID, directory)
}

// 未归属排最后，其余用活动时间或创建时间跨服务器排序。
export function sortSidebarProjects<T extends { project: Project }>(
  projects: T[]
): T[] {
  return [...projects].sort(
    ({ project: a }, { project: b }) =>
      Number(!a.directory) - Number(!b.directory) ||
      (b.latest_updated_at || b.created_at) -
        (a.latest_updated_at || a.created_at)
  )
}

// 用已按活跃度排序的项目排手动顺序；未记录的项目优先，未归属仍排最后。
export function applySidebarProjectOrder<
  T extends { key: string; project: Pick<Project, "directory"> },
>(projects: T[], order: readonly string[]): T[] {
  if (!order.length) return projects
  const positions = new Map(order.map((key, index) => [key, index]))
  return [...projects].sort(
    (a, b) =>
      Number(!a.project.directory) - Number(!b.project.directory) ||
      (a.project.directory
        ? (positions.get(a.key) ?? -1) - (positions.get(b.key) ?? -1)
        : 0)
  )
}

export function getProjectMachineName(
  server: string,
  executorID: string,
  executorName?: string
) {
  return !executorID || executorID === "local"
    ? server
    : executorName || executorID
}

// 只把有匹配对话的组纳入最近活跃的五组，不用空项目的创建时间。
export function getDefaultExpandedProjects<T extends { project: Project }>(
  projects: T[]
) {
  return new Set(
    projects
      .filter(({ project }) => project.latest_updated_at > 0)
      .sort((a, b) => b.project.latest_updated_at - a.project.latest_updated_at)
      .slice(0, 5)
  )
}

export function mergeSidebarConversations<
  T extends { conversation: Conversation },
>(lists: T[][]): T[] {
  return lists
    .flat()
    .sort(
      (a, b) =>
        (b.conversation.updated_at ?? 0) - (a.conversation.updated_at ?? 0)
    )
}

// 按本地日历把对话分到今天、昨天、本周或更早。
export function getConversationTimeGroups<
  T extends { conversation: Conversation },
>(conversations: T[], now: number) {
  // 1. 计算今天、昨天与本周一的本地零点。
  const today = new Date(now)
  today.setHours(0, 0, 0, 0)
  const yesterday = new Date(today)
  yesterday.setDate(today.getDate() - 1)
  const week = new Date(today)
  week.setDate(today.getDate() - ((today.getDay() + 6) % 7))

  // 2. 按从新到旧的时间段收集对话，去掉空段。
  const groups = [
    {
      id: "conversationList.time.today",
      since: today.getTime(),
      conversations: [] as T[],
    },
    {
      id: "conversationList.time.yesterday",
      since: yesterday.getTime(),
      conversations: [] as T[],
    },
    {
      id: "conversationList.time.thisWeek",
      since: week.getTime(),
      conversations: [] as T[],
    },
    {
      id: "conversationList.time.earlier",
      since: -Infinity,
      conversations: [] as T[],
    },
  ] as const
  for (const conversation of conversations) {
    const time = conversation.conversation.updated_at ?? 0
    groups
      .find((group) => time >= group.since)
      ?.conversations.push(conversation)
  }
  return groups.filter((group) => group.conversations.length > 0)
}

// 同一轮内可以合并进过程组的内容。
export interface ProcessAggregationSettings {
  reasoning: boolean
  tools: boolean
  progressReplies: boolean
  subagentMessages: boolean
}

export const defaultProcessAggregation: ProcessAggregationSettings = {
  reasoning: true,
  tools: true,
  progressReplies: false,
  subagentMessages: true,
}

export const $processAggregation = persistentAtom<ProcessAggregationSettings>(
  "openvaala.processAggregation",
  defaultProcessAggregation,
  { encode: JSON.stringify, decode: parseProcessAggregation }
)

// 读取上次保存的过程聚合选项。
function parseProcessAggregation(value: string): ProcessAggregationSettings {
  // 1. 按各项默认值读取保存的选择。
  try {
    const saved = JSON.parse(value)
    return {
      reasoning: saved?.reasoning !== false,
      tools: saved?.tools !== false,
      progressReplies: saved?.progressReplies === true,
      subagentMessages: saved?.subagentMessages !== false,
    }
  } catch {
    return defaultProcessAggregation
  }
}
