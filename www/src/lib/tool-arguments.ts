import type { SummaryPart } from "./summary-text"
import type { ParseKeys, TFunction } from "i18next"
import type {
  ExternalOptionGroup,
  Session,
  Turn,
  ExecutorSettings,
  ExecutorDetails,
  ToolResult,
  FileLocation,
  ExternalOptions,
  SkillInfo,
} from "./api/protocol.gen"

export const toolActionKeys: Record<string, ParseKeys> = {
  bash: "conversation.process.actions.bash",
  code_exec: "conversation.process.actions.code_exec",
  read_command_output: "conversation.process.actions.read_command_output",
  write_stdin: "conversation.process.actions.write_stdin",
  stop_command: "conversation.process.actions.stop_command",
  list_commands: "conversation.process.actions.list_commands",
  apply_patch: "conversation.process.actions.apply_patch",
  read_file: "conversation.process.actions.read_file",
  edit_file: "conversation.process.actions.edit_file",
  write_file: "conversation.process.actions.write_file",
  copy_file: "conversation.process.actions.copy_file",
  glob: "conversation.process.actions.glob",
  grep: "conversation.process.actions.grep",
  spawn_agent: "conversation.process.actions.spawn_agent",
  send_message: "conversation.process.actions.send_message",
  send_world_message: "conversation.process.actions.send_world_message",
  list_world_peers: "conversation.process.actions.list_world_peers",
  get_world_message: "conversation.process.actions.get_world_message",
  inspect_world_peer: "conversation.process.actions.inspect_world_peer",
  read_world_conversation:
    "conversation.process.actions.read_world_conversation",
  interrupt_world_session:
    "conversation.process.actions.interrupt_world_session",
  wait_agent: "conversation.process.actions.wait_agent",
  interrupt_agent: "conversation.process.actions.interrupt_agent",
  list_agents: "conversation.process.actions.list_agents",
  read_session_history: "conversation.process.actions.read_session_history",
  list_executors: "conversation.process.actions.list_executors",
  list_agent_definitions: "conversation.process.actions.list_agent_definitions",
  get_agent_options: "conversation.process.actions.get_agent_options",
  set_agent_option: "conversation.process.actions.set_agent_option",
  reload_agent: "conversation.process.actions.reload_agent",
  terminal_list: "conversation.process.actions.terminal_list",
  terminal_open: "conversation.process.actions.terminal_open",
  terminal_close: "conversation.process.actions.terminal_close",
  terminal_send_keys: "conversation.process.actions.terminal_send_keys",
  terminal_capture: "conversation.process.actions.terminal_capture",
  list_skills: "conversation.process.actions.list_skills",
  search_skills: "conversation.process.actions.search_skills",
  get_skill: "conversation.process.actions.get_skill",
}

// 从尚未写完或完整的原始参数中生成工具编排预览。
export function getCodeModeToolPreview(
  rawArguments: string,
  t: TFunction
): string {
  // 1. 按顺序收集工具名，查找工具单独记录。
  const names = new Set<string>()
  let hasSearch = false
  for (const match of rawArguments.matchAll(
    /(?:\b|\\[nrt])tools(?:\.([a-zA-Z_$][\w$]*)|\[(?:\s|\\[nrt])*\\?"([\w$-]+)\\?"(?:\s|\\[nrt])*\]|\[(?:\s|\\[nrt])*'([\w$-]+)'(?:\s|\\[nrt])*\])(?:\s|\\[nrt])*\(/g
  )) {
    const name = match[1] ?? match[2] ?? match[3]
    if (name === "search") hasSearch = true
    else names.add(name)
  }
  // 2. 去掉 MCP 前缀，按界面语言连接所有工具名。
  if (!names.size)
    return hasSearch ? t("conversation.process.actions.findTools") : ""
  return Array.from(names)
    .map((name) => {
      const separator = name.indexOf("__", 5)
      return name.startsWith("mcp__") &&
        separator > 5 &&
        separator + 2 < name.length
        ? name.slice(separator + 2)
        : name
    })
    .join(t("conversation.process.actions.codeToolSeparator"))
}

// 将已登记的 OpenVaala MCP 工具名转为第一方工具名。
export function normalizeToolName(name: string): string {
  // 1. 只识别 OpenVaala 的命名格式，并核对登记表。
  const tool =
    /^(?:Run\s+)?(?:mcp__openvaala__|mcp_openvaala_|openvaala[/:]|MCP Tool )(.+)$/
      .exec(name)?.[1]
      .trim()
  return tool && Object.hasOwn(toolActionKeys, tool) ? tool : name
}

// 解包已登记的 OpenVaala MCP 工具的文本结果。
export function unpackMCPToolContent(name: string, content: unknown): unknown {
  // 1. 从 MCP 结果或 ACP 文本块读取纯文本；混合内容原样保留。
  const tool = normalizeToolName(name)
  if (!Object.hasOwn(toolActionKeys, tool)) return content
  let text: string
  if (typeof content === "string") {
    text = content
  } else {
    const blocks = Array.isArray(content)
      ? content
      : getFields(content)?.content
    if (!Array.isArray(blocks) || !blocks.length) return content
    const texts: string[] = []
    for (const block of blocks) {
      const value =
        getStringField(block, "type") === "content"
          ? getFields(block)?.content
          : block
      const blockText = getStringField(value, "text")
      if (getStringField(value, "type") !== "text" || blockText === undefined)
        return content
      texts.push(blockText)
    }
    text = texts.join("\n")
  }

  // 2. 结构化工具的纯文本结果尝试解析成 JSON 对象或数组。
  if (isTextResultTool(tool) || !/^\s*[[{]/.test(text)) return text
  try {
    return JSON.parse(text)
  } catch {
    return text
  }
}

// 这个工具的结果约定为纯文本？
export function isTextResultTool(tool: string): boolean {
  return tool === "terminal_capture" || tool === "get_skill"
}

// 读取 Skill 列表，未识别的结果交回默认结果展示。
export function parseSkillListResult(
  content: unknown
): SkillInfo[] | undefined {
  // 1. 识别空列表或以 Skill 条目开头的列表。
  if (!Array.isArray(content)) return undefined
  return !content.length || getStringField(content[0], "name") !== undefined
    ? content
    : undefined
}

// 读取 Agent 选项组，未识别的结果交回默认结果展示。
export function parseAgentOptionGroups(
  content: unknown
): ExternalOptionGroup[] | undefined {
  // 1. 收集已知选项组，空对象表示没有选项。
  const fields = getFields(content)
  if (!fields) return undefined
  const { mode, model, thought, others } = fields as ExternalOptions
  const groups = [mode, model, thought].filter(
    (group): group is ExternalOptionGroup => getFields(group) !== undefined
  )
  if (Array.isArray(others)) return [...groups, ...others]
  return groups.length || Object.keys(fields).length === 0 ? groups : undefined
}

// 工具参数解析的结果：参数还在生成或模型写坏了时保留原文，value 为空
export type ParsedToolArguments =
  { ok: true; value: unknown } | { ok: false; raw: string; value?: undefined }

// PatchFileChange 是补丁对一个文件的操作和增删行数，用来在工具卡标题里列出改了哪些文件
export interface PatchFileChange {
  path: string
  kind: "add" | "update" | "delete"
  addedLines: number
  deletedLines: number
}

// 解析工具调用的 arguments（JSON 文本）；解析不了时返回原文
export function parseToolArguments(text: string): ParsedToolArguments {
  try {
    return { ok: true, value: JSON.parse(text) }
  } catch {
    return { ok: false, raw: text }
  }
}

// 对象里名为 name 的字符串字段；不是对象或字段不是字符串时返回 undefined
export function getStringField(
  value: unknown,
  name: string
): string | undefined {
  const field = getFields(value)?.[name]
  return typeof field === "string" ? field : undefined
}

// 对象里名为 name 的数字字段；不是对象或字段不是数字时返回 undefined
export function getNumberField(
  value: unknown,
  name: string
): number | undefined {
  const field = getFields(value)?.[name]
  return typeof field === "number" ? field : undefined
}

// 对象里名为 name 的布尔字段；不是对象或字段不是布尔值时返回 undefined
export function getBooleanField(
  value: unknown,
  name: string
): boolean | undefined {
  const field = getFields(value)?.[name]
  return typeof field === "boolean" ? field : undefined
}

// 对象里名为 name 的数组字段；Go 的 nil 切片编码成 null，不是数组时一律当空数组
export function getArrayField(value: unknown, name: string): unknown[] {
  const field = getFields(value)?.[name]
  return Array.isArray(field) ? field : []
}

// 对象里名为 name 的字符串数组字段，跳过不是字符串的元素
export function getStringArrayField(value: unknown, name: string): string[] {
  return getArrayField(value, name).filter(
    (each): each is string => typeof each === "string"
  )
}

// 对象里按字段顺序的第一个字符串值，用作没有专门显示的工具的摘要；没有时返回 undefined
export function getFirstStringField(value: unknown): string | undefined {
  const fields = getFields(value)
  if (!fields) return undefined
  return Object.values(fields).find(
    (field): field is string => typeof field === "string"
  )
}

// 长路径保留最后两级父目录和文件名；短路径保持原写法。
export function shortenToolPath(path: string): string {
  // 1. 根目录、盘符和相对目录前缀不计入目录层级。
  const parts = path.replace(/\\/g, "/").split("/").filter(Boolean)
  const segments = parts.filter(
    (part, index) => !(index === 0 && /^(?:[a-z]:|~|\.)$/i.test(part))
  )
  return segments.length > 3 ? ".../" + segments.slice(-3).join("/") : path
}

// 复制摘要只显示机器名和文件名。
export function getCopyFileRoute(
  value: unknown,
  targetID?: string,
  defaultID = "local"
): string {
  const fileName = (key: string) =>
    getStringField(value, key)?.split(/[/\\]/).filter(Boolean).at(-1)
  const source = fileName("source_path")
  const target = fileName("target_path")
  if (!source || !target) return ""
  const sourceID = getStringField(value, "source_executor") || defaultID
  targetID ||= defaultID
  const destination =
    sourceID === targetID
      ? target
      : source === target
        ? targetID
        : `${targetID}:${target}`
  return `${sourceID}:${source} → ${destination}`
}

// 优先预览已登记工具的主参数，其次预览 ACP 工具摘要。
export function getToolArgumentPreview(
  name: string,
  value: unknown,
  t?: TFunction,
  defaultID?: string
): SummaryPart[] {
  const line = (key: string) =>
    getStringField(value, key)?.split(/\r?\n/, 1)[0].trim() ?? ""
  const path = (key: string) => shortenToolPath(line(key))
  const code = (...values: string[]): SummaryPart[] =>
    values.filter(Boolean).map((code) => ({ code }))
  const primary = (): SummaryPart[] => {
    switch (normalizeToolName(name)) {
      case "read_file":
      case "edit_file":
      case "write_file":
        return code(path("path"))
      case "copy_file":
        return code(getCopyFileRoute(value, line("executor"), defaultID))
      case "apply_patch":
        return code(
          getPatchFileChanges(getStringField(value, "patch") ?? "")
            .map((change) => shortenToolPath(change.path))
            .join(", ")
        )
      case "bash":
        return code(line("command"))
      case "code_exec":
        return code(
          line("description") ||
            line("toolSummary") ||
            getStringField(value, "code")
              ?.trimStart()
              .split(/\r?\n/, 1)[0]
              .trim() ||
            ""
        )
      case "glob":
      case "grep":
        return code(line("pattern"), path("path"))
      case "read_command_output":
      case "stop_command":
        return code(line("command_id"))
      case "write_stdin": {
        const id = line("command_id"),
          chars = getStringField(value, "chars")
        return code(
          [id, chars === undefined ? "" : JSON.stringify(chars)]
            .filter(Boolean)
            .join(" ← ")
        )
      }
      case "spawn_agent":
        return [line("task_name") || line("message")]
      case "send_message":
        return [line("message")]
      case "send_world_message":
      case "inspect_world_peer":
        return code(line("to"))
      case "get_world_message":
        return code(line("message_id") || line("thread_id"))
      case "read_world_conversation":
        return code(line("conversation_id") || line("thread_id"))
      case "interrupt_world_session":
        return code(
          line("session_id") || line("conversation_id") || line("thread_id")
        )
      case "interrupt_agent":
      case "read_session_history":
      case "reload_agent":
        return code(line("session_id"))
      case "list_executors":
        return getBooleanField(value, "refresh_tools") && t
          ? [t("conversation.tool.executor.refreshTools")]
          : []
      case "get_agent_options":
        return code(line("agent_name") || line("session_id"))
      case "set_agent_option":
        return code(
          line("session_id"),
          [line("id") || line("kind"), line("value")]
            .filter(Boolean)
            .join(" = ")
        )
      case "terminal_close":
        return code(line("terminal_id"))
      case "terminal_open": {
        const directory = path("directory"),
          executor = line("executor_id")
        return executor && executor !== defaultID
          ? [{ code: directory || ".", suffix: "@" + executor }]
          : code(directory)
      }
      case "terminal_send_keys": {
        const keys = getStringField(value, "keys")
        return code(
          line("terminal_id"),
          keys === undefined ? "" : JSON.stringify(keys)
        )
      }
      case "terminal_capture": {
        const lines = getNumberField(value, "lines")
        return [
          ...code(line("terminal_id")),
          ...(lines && t
            ? [t("conversation.tool.terminal.lines", { count: lines })]
            : []),
        ]
      }
      case "search_skills":
        return code(line("query"))
      case "get_skill":
        return code(line("name"), path("file"))
      default:
        return []
    }
  }
  const parts = primary().filter(Boolean)
  return parts.length ? parts : [line("toolSummary")].filter(Boolean)
}

const patchFileHeaders: [prefix: string, kind: PatchFileChange["kind"]][] = [
  ["*** Add File: ", "add"],
  ["*** Update File: ", "update"],
  ["*** Delete File: ", "delete"],
]

// 按补丁顺序列出 Begin Patch 补丁涉及的文件和增删行数；不校验格式，生成到一半的补丁也能读出已有的部分
export function getPatchFileChanges(patch: string): PatchFileChange[] {
  const changes: PatchFileChange[] = []
  for (const line of patch.split("\n")) {
    // 1. 文件头开始一个新文件。
    const header = patchFileHeaders.find(([prefix]) => line.startsWith(prefix))
    if (header) {
      const [prefix, kind] = header
      changes.push({
        path: line.slice(prefix.length).trim(),
        kind,
        addedLines: 0,
        deletedLines: 0,
      })
      continue
    }
    // 2. 其余以 + 或 - 开头的行记到当前文件上，其他标记行跳过。
    const change = changes.at(-1)
    if (!change || line.startsWith("***")) continue
    if (line.startsWith("+")) change.addedLines++
    else if (line.startsWith("-")) change.deletedLines++
  }
  return changes
}

// read_file 结果正文去掉每行开头的「行号: 」，剩下文件原文
export function getReadFileText(content: string): string {
  return content.replace(/^\d+: /gm, "")
}

// CommandState 是命令当时的状态，stop_command、write_stdin、list_commands 的结果里也有；同 pkg/executor/tools 的同名字段
export interface CommandState {
  command_id: string
  // running、exited 或 failed
  status: string
  // 只有 exited 有；被信号终止（含停止）时为 -1
  exit_code: number | null
  // stopped（stop_command）、timed_out 或 session_closed
  stop_reason?: string
}

// CommandResult 是 bash、read_command_output 结果的 content：命令状态加从 cursor 起的一页输出；
// 同 pkg/executor/tools 的 CommandResult
export interface CommandResult extends CommandState {
  // failed 的原因
  error?: string
  output: string
  has_more: boolean
  truncated: boolean
}

// 读出命令状态；没有 status 时不是命令状态，返回 undefined
export function parseCommandState(value: unknown): CommandState | undefined {
  const status = getStringField(value, "status")
  if (status === undefined) return undefined
  return {
    command_id: getStringField(value, "command_id") ?? "",
    status,
    exit_code: getNumberField(value, "exit_code") ?? null,
    stop_reason: getStringField(value, "stop_reason"),
  }
}

// 解析 bash、read_command_output 的结果正文；缺少 status 或 output 时不是命令结果，返回 undefined
export function parseCommandResult(
  content: unknown
): CommandResult | undefined {
  const state = parseCommandState(content)
  const output = getStringField(content, "output")
  if (!state || output === undefined) return undefined
  return {
    ...state,
    error: getStringField(content, "error"),
    output,
    has_more: getBooleanField(content, "has_more") === true,
    truncated: getBooleanField(content, "truncated") === true,
  }
}

// 命令是否失败？failed 或非零退出算失败，stop_command 主动停止不算，超时停止仍算失败；同 CommandResult.IsFailed
export function isCommandFailed(result: CommandState): boolean {
  if (result.status === "failed") return true
  return (
    result.exit_code !== null &&
    result.exit_code !== 0 &&
    result.stop_reason !== "stopped"
  )
}

// 去掉终端控制序列（颜色、光标移动），复制命令输出时用
export function stripAnsi(text: string): string {
  // 1. 移除 CSI 与由 BEL 或 ST 结束的 OSC，保留正文。
  return text.replace(terminalControlSequence, "")
}

// CSI 序列（颜色、光标移动）和 OSC 序列（窗口标题、超链接）
/* eslint-disable no-control-regex -- 要匹配的就是终端控制字符 */
const terminalControlSequence =
  /\u001b\[[0-9;?]*[ -/]*[@-~]|\u001b\][\s\S]*?(?:\u0007|\u001b\\)/g
/* eslint-enable no-control-regex */

// 值是普通对象时返回它的字段，否则返回 undefined
function getFields(value: unknown): Record<string, unknown> | undefined {
  return value && typeof value === "object" && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : undefined
}

// 工具卡只使用这次调用所属会话、实际 Executor 与能核对的工作目录。
export function getToolFileSource(
  session: Session,
  turn: Turn | undefined,
  settings: ExecutorSettings,
  executors: ExecutorDetails[],
  result: ToolResult | undefined,
  requested: string | undefined,
  toolName: string
) {
  if (!result || result.error || result.images?.length) return
  const external = session.external
  const id = external?.executor_id || result.executor
  if (external) {
    // ACP 可能把 MCP 的名称也变成 read_file。只有 ACP 自己的读取正文（或编辑回执）能单凭结果辨认。
    const body = result.content
    const nativeRead =
      toolName === "read_file" &&
      body != null &&
      typeof body === "object" &&
      Object.keys(body).length === 2 &&
      getStringField(body, "path") !== undefined &&
      getStringField(body, "content") !== undefined
    const nativeEdit =
      (toolName === "edit_file" || toolName === "write_file") &&
      typeof body === "string" &&
      !/^[\s]*[[{]/.test(body)
    if (
      !external.executor_id ||
      (result.executor && result.executor !== id) ||
      (requested && requested !== id) ||
      (!result.executor && !requested && !nativeRead && !nativeEdit)
    )
      return
  }
  return getSessionFileSource(session, turn, settings, executors, id)
}

// 回复用所在轮的默认 Executor；工具调用传自己实际使用的 Executor。
export function getSessionFileSource(
  session: Session,
  turn: Turn | undefined,
  settings: ExecutorSettings,
  executors: ExecutorDetails[],
  id: string | undefined
) {
  const external = session.external
  if (
    !id ||
    (settings.executor_ids?.length && !settings.executor_ids.includes(id))
  )
    return
  const executor = executors.find((e) => e.id === id)
  if (!executor) return
  let cwd: string | undefined
  if (external) {
    cwd = external.cwd
  } else {
    if (
      turn?.session_id !== session.id ||
      turn.conversation_id !== session.conversation_id
    )
      return
    cwd = turn.executors?.find((e) => e.id === id)?.workspace_directory
    const configuredCwd =
      settings.workspace_directories?.[id] || executor.workspace_directory
    if (
      !cwd ||
      !configuredCwd ||
      normalizeToolDirectory(cwd) !== normalizeToolDirectory(configuredCwd)
    )
      return
  }
  if (!cwd || !isAbsoluteToolPath(cwd)) return
  return {
    cwd,
    absoluteOnly: !!external,
    conversation_id: session.conversation_id,
    session_id: session.id,
    executor_id: id,
  }
}

// 工具路径是 POSIX 绝对路径或 Windows 盘符绝对路径吗？
function isAbsoluteToolPath(path: string): boolean {
  // 1. 识别路径根，不把 UNC 或盘符相对路径当成工作区内的路径。
  return /^\/(?!\/)|^[a-z]:[/\\]/i.test(path)
}

// 统一 Windows 工作目录的盘符、分隔符和尾部分隔符。
function normalizeToolDirectory(path: string): string {
  // 1. 原样保留 POSIX 目录；Windows 盘符根目录保留一个斜杠。
  if (!/^[a-z]:[/\\]/i.test(path)) return path
  return (
    path[0].toLowerCase() +
    ":/" +
    path.slice(3).replaceAll("\\", "/").replace(/\/+$/, "")
  )
}

// 将工具传来的文件路径转换成相对于会话工作目录的文件位置。
export function getToolFileLocation(
  source: ReturnType<typeof getToolFileSource>,
  path: string
): FileLocation | undefined {
  // 1. Windows 工作目录统一使用斜杠比较，盘符不区分大小写。
  if (!source) return
  const windows = /^[a-z]:/i.test(source.cwd)
  const filePath = windows ? path.replaceAll("\\", "/") : path
  const absolute = isAbsoluteToolPath(filePath)
  const drive = /^[a-z]:(?=\/)/i.exec(filePath)?.[0].toLowerCase()
  if (
    !filePath ||
    filePath.includes("\0") ||
    filePath.includes("\\") ||
    filePath.startsWith("//") ||
    (/^[a-z]:/i.test(filePath) && !drive) ||
    /(?:\/|^\.{1,2}|\/\.{1,2})$/.test(filePath) ||
    (source.absoluteOnly && !absolute)
  )
    return
  // 2. 清理路径中的目录段，再从绝对路径中去掉工作目录前缀。
  const parts: string[] = []
  for (const part of (drive ? filePath.slice(drive.length) : filePath).split(
    "/"
  )) {
    if (!part || part === ".") continue
    if (part === "..") {
      if (!parts.length) return
      parts.pop()
    } else parts.push(part)
  }
  let relative = parts.join("/")
  if (absolute) {
    const prefix = normalizeToolDirectory(source.cwd).replace(/\/+$/, "") + "/"
    const absolutePath = (drive ?? "") + "/" + relative
    if (!absolutePath.startsWith(prefix)) return
    relative = absolutePath.slice(prefix.length)
  }
  if (!relative) return
  return {
    conversation_id: source.conversation_id,
    session_id: source.session_id,
    executor_id: source.executor_id,
    path: relative,
  }
}
