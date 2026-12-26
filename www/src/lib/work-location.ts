import type {
  Conversation,
  ExecutorCapability,
  ExecutorDetails,
  ExecutorSettings,
} from "./api/protocol.gen"

// 默认 Executor 为空的对话使用的 Executor
const fallbackExecutorID = "local"

// 目录下拉里「最近用过」最多列出的目录数
export const recentDirectoryLimit = 5

// NewConversationLocationState 是侧栏「新对话」入口带给新对话页的路由状态
export interface NewConversationLocationState {
  // 侧栏选中的工作位置
  preset?: ExecutorSettings
}

// 每项操作优先选对话的默认 Executor，否则按列表顺序取第一台可用机器。
export function getWorkspaceActionExecutors(
  settings: ExecutorSettings,
  executors: ExecutorDetails[]
): { terminal?: string; browser?: string } {
  const preferred = settings.default_executor_id || fallbackExecutorID
  const allowed = settings.executor_ids
  const available = executors.filter(
    ({ id }) => !allowed?.length || allowed.includes(id)
  )
  const primary = available.find(({ id }) => id === preferred)
  const select = (capability: ExecutorCapability) =>
    primary?.capabilities.includes(capability)
      ? primary.id
      : available.find((e) => e.capabilities.includes(capability))?.id
  return { terminal: select("terminal"), browser: select("browser") }
}

// 每个 Executor 的目录编辑和已解析值。
export interface WorkLocationEdits {
  chosenExecutorID?: string
  editedDirectories?: Record<string, string>
  resolvedDirectories?: Record<string, string>
  isDirectoryTyped?: boolean
}

// 对话的工作位置：默认 Executor（为空时是 local）和它在这个对话里的目录；没有保存目录时目录为空
export function getConversationWorkLocation(conversation: Conversation): {
  executorID: string
  directory: string
} {
  // 1. 默认 Executor 为空时按 local 取目录。
  const settings = conversation.executor_settings
  const executorID = settings.default_executor_id || fallbackExecutorID
  return {
    executorID,
    directory: settings.workspace_directories?.[executorID] ?? "",
  }
}

// 拆出目录末级名和上一级路径。
export function getWorkDirectoryParts(directory: string): {
  name: string
  parent: string
} {
  // 1. 忽略末尾的分隔符，根目录保留原样。
  const path = directory.replace(/[/\\]+$/, "")
  if (!path || /^[a-z]:$/i.test(path)) return { name: directory, parent: "" }
  const separator = Math.max(path.lastIndexOf("/"), path.lastIndexOf("\\"))
  if (separator < 0) return { name: path, parent: "" }
  const parent = path.slice(0, separator)
  return {
    name: path.slice(separator + 1),
    parent:
      separator === 0 || /^[a-z]:$/i.test(parent)
        ? path.slice(0, separator + 1)
        : parent,
  }
}

// 保留能放下的最长路径后缀；末段也放不下时才从尾部省略。
export function truncateWorkPath(
  path: string,
  fits: (text: string) => boolean
): string {
  if (fits(path)) return path
  const trimmed = path.replace(/[/\\]+$/, "")
  let lastSegment = trimmed || path
  for (const separator of trimmed.matchAll(/[/\\]+/g)) {
    lastSegment = trimmed.slice(separator.index + separator[0].length)
    const suffix = `…${separator[0].at(-1)}${lastSegment}`
    if (fits(suffix)) return suffix
  }
  if (fits(lastSegment)) return lastSegment
  if (!fits("…")) return ""
  const characters = Array.from(lastSegment)
  let min = 0
  let max = characters.length
  while (min < max) {
    const middle = Math.ceil((min + max) / 2)
    if (fits(characters.slice(0, middle).join("") + "…")) min = middle
    else max = middle - 1
  }
  return characters.slice(0, min).join("") + "…"
}

// 把工作位置转成新对话的预填，只含默认 Executor 和它的目录。
export function getWorkLocationSettings({
  executorID,
  directory,
}: ReturnType<typeof getConversationWorkLocation>): ExecutorSettings {
  // 1. 目录为空时只记默认 Executor。
  return {
    default_executor_id: executorID,
    workspace_directories: directory ? { [executorID]: directory } : undefined,
  }
}

// 这个 Executor 最近用过的目录：默认 Executor 是它的对话的工作目录，最新的在前、去重、最多 limit 个；
// conversations 按更新时间从新到旧排列
export function getRecentDirectories(
  conversations: Conversation[],
  executorID: string,
  limit: number
): string[] {
  // 1. 依次取每个对话的工作位置，只留这个 Executor 的，重复的保留最新的那次。
  const directories = new Set<string>()
  for (const conversation of conversations) {
    const location = getConversationWorkLocation(conversation)
    if (location.executorID === executorID && location.directory)
      directories.add(location.directory)
    if (directories.size === limit) break
  }
  return [...directories]
}

// 返回已有对话顶栏中的非本机执行器名称。
export function getExecutorSubtitle(
  executor?: ExecutorDetails
): string | undefined {
  // 1. 执行器未加载或使用本机时不显示副标题。
  if (!executor?.kind || executor.kind === "local") return
  return executor.description?.trim().replace(/\s+/g, " ") || executor.id
}

// 对话设置只把目录子页已确认的值带回主页；空值撤销该 Executor 的目录。
export function applyWorkspaceDirectoryEdits(
  saved?: Record<string, string>,
  edits?: Record<string, string>
) {
  const workspaceDirectories = { ...saved }
  let directoriesChanged = false
  for (const [executorID, directory] of Object.entries(edits ?? {})) {
    if ((saved?.[executorID] ?? "") === directory) continue
    directoriesChanged = true
    if (directory) workspaceDirectories[executorID] = directory
    else delete workspaceDirectories[executorID]
  }
  return { workspaceDirectories, directoriesChanged }
}
