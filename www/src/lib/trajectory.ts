import {
  getContentText,
  getAttachmentName,
  getToolResultsByCallID,
  type ViewItem,
  type TurnView,
} from "./api/conversation-items"
import type {
  ContentKind,
  Item,
  TokenUsage,
  TurnContextUsage,
  TurnStatus,
} from "./api/protocol.gen"
import {
  getMessageSource,
  getToolCallState,
  type ToolCallState,
} from "./item-renderers"
import {
  getToolArgumentPreview,
  parseToolArguments,
  stripAnsi,
  unpackMCPToolContent,
} from "./tool-arguments"
import { getReferenceSourceTitle } from "./workspace/browser-session"

export type TrajectoryType =
  | "User"
  | "Agent"
  | "Context"
  | "Reasoning"
  | "Assistant"
  | "Tool"
  | "Hook"
  | "Compact"
  | "Change"
  | "Error"
export type TrajectoryMeasure = "time" | "token" | "equal"
type TrajectoryTokens = { count: number; estimated: boolean }
export type TrajectoryRow = {
  key: string
  type: TrajectoryType
  turn: string
  request?: string
  text: string
  name?: string
  resultText?: string
  start?: number
  end?: number
  failed: boolean
  toolState?: ToolCallState
  liveSince?: number | null
  view: ViewItem
  result?: ViewItem
  tokens?: TrajectoryTokens
}
export type TrajectoryRequest = {
  id: string
  number: number
  turn: string
  first: string
  thinking?: string
  answer?: string
  start?: number
  end?: number
  thinkingEnd?: number
  streaming: boolean
  confirmedAt?: number
  liveSince?: number
  waitKey?: string
  lastOutput?: string
  nextTool?: string
  usage?: TokenUsage
  usageReport?: TurnContextUsage
  tokens?: TrajectoryTokens
  failed: boolean
}
type TrajectoryTurn = {
  id: string
  first: string
  start?: number
  end?: number
  requests: number
  tools: number
  failed: number
  rows: TrajectoryRow[]
}
type TrajectoryWait = {
  key: string
  row: TrajectoryRow
  start: number
  end: number
  liveSince?: number
  afterRequest?: string
  afterTool?: string
}
export type Trajectory = ReturnType<typeof buildTrajectory>

// 调试耗时在两种界面语言中使用相同的单位和精度。
export function formatTrajectoryDuration(ms: number) {
  const elapsed = Math.max(0, ms)
  if (elapsed < 1000) return `${Math.floor(elapsed)}ms`
  if (elapsed <= 10000) return `${(elapsed / 1000).toFixed(1)}s`
  if (elapsed < 60000) return `${Math.min(59, Math.round(elapsed / 1000))}s`
  const seconds = Math.floor(elapsed / 1000)
  return `${Math.floor(seconds / 60)}m${seconds % 60}s`
}

// 单行概览不带 Markdown 排版，原文仍供详情使用。
export function trajectorySummary(text: string) {
  return text
    .replace(/!?\[([^\]]+)\]\([^)]*\)/g, "$1")
    .replace(/(^|\n)\s*(?:#{1,6}\s+|>\s*|[-*+]\s+|\d+[.)]\s+)/g, "$1")
    .replace(/(`+|\*\*|__|~~)/g, "")
    .replace(/(?<!\w)([*_])([^*_\n]+)\1(?!\w)/g, "$2")
    .replace(/[\t\r\n ]+/g, " ")
    .trim()
}

const toolResultText = (text: string) =>
  stripAnsi(text).replace(/[\t\r\n]+/g, " ")

const itemTypes: Partial<Record<Item["kind"], TrajectoryType>> = {
  agents_instruction: "Context",
  memory_index: "Context",
  skill_instruction: "Context",
  client_instruction: "Context",
  reasoning: "Reasoning",
  tool_call: "Tool",
  tool_result: "Tool",
  hook_run: "Hook",
  context_summary: "Compact",
  agent_change: "Change",
  model_change: "Change",
  executors_change: "Change",
  session_fork: "Change",
  model_error: "Error",
  turn_interrupted: "Error",
  encrypted_reasoning_rejected: "Error",
}

const itemSummaries = new WeakMap<ViewItem, { text: string; name?: string }>()

export function trajectoryItemSummary(view: ViewItem) {
  const cached = itemSummaries.get(view)
  if (cached) return cached
  const { item } = view
  const { tool_call: call, hook_run: hook } = item
  const source = item.message && getMessageSource(item)
  let text = item.message
    ? getContentText(
        item.message.content.flatMap((each) =>
          each && !(source === "user" && each.text?.is_context) ? [each] : []
        )
      )
    : item.reasoning
      ? item.reasoning.summary?.join("") ||
        item.reasoning.content?.join("") ||
        ""
      : call
        ? getToolArgumentPreview(
            call.name,
            parseToolArguments(call.arguments).value
          )
            .map((part) => (typeof part === "string" ? part : part.code))
            .join(" ")
        : (hook?.handler ??
          item.model_error?.message ??
          item.context_summary?.text ??
          item.agents_instruction?.text ??
          item.memory_index?.text ??
          item.skill_instruction?.text ??
          item.client_instruction?.text ??
          "")
  if (source === "user" && !text.trim()) {
    const content = item.message!.content
    const refs = content.flatMap((part) =>
      part?.reference ? [part.reference] : []
    )
    text =
      refs
        .map(({ comment }) => comment?.trim())
        .filter(Boolean)
        .join(" ") ||
      refs
        .map((ref) => getReferenceSourceTitle(ref) || ref.excerpt.trim())
        .filter(Boolean)
        .join(" ") ||
      content
        .map((part) => part && getAttachmentName(part))
        .filter(Boolean)
        .join(" ")
  }
  const name =
    call?.name ??
    hook?.event ??
    item.agents_instruction?.path ??
    item.memory_index?.path ??
    item.skill_instruction?.name
  const summary = { text, name }
  itemSummaries.set(view, summary)
  return summary
}

const tokenWeights = new WeakMap<ViewItem, number>()
function tokenWeight(view: ViewItem) {
  const cached = tokenWeights.get(view)
  if (cached !== undefined) return cached
  const item = view.item
  const call = item.tool_call
  const result = item.tool_result
  const text = item.message
    ? getContentText(item.message.content.filter((part) => part !== null))
    : call
      ? `${call.name} ${call.arguments}`
      : result
        ? typeof result.content === "string"
          ? result.content
          : (JSON.stringify(result.content ?? result.error) ?? "")
        : item.reasoning?.content?.join("") || trajectoryItemSummary(view).text
  let weight = 0
  for (const char of text)
    weight +=
      /[\p{Script=Han}\p{Script=Hiragana}\p{Script=Katakana}\p{Script=Hangul}]/u.test(
        char
      )
        ? 4
        : 1
  tokenWeights.set(view, weight)
  return weight
}

function assignTrajectoryTokens(
  views: readonly ViewItem[],
  rows: TrajectoryRow[],
  requests: Map<string, TrajectoryRequest>
) {
  const index = new Map(views.map((view, i) => [view.key, i]))
  const inputs = new Map<number, TrajectoryRow>()
  const outputs = new Map<TrajectoryRequest, number>()
  for (const row of rows) {
    const request = row.request ? requests.get(row.request) : undefined
    const modelOutput =
      request &&
      (row.view.item.tool_call ||
        row.type === "Assistant" ||
        row.type === "Reasoning")
    if (modelOutput && !request.usage)
      outputs.set(
        request,
        (outputs.get(request) ?? 0) + Math.ceil(tokenWeight(row.view) / 4)
      )
    const source = row.result ?? (modelOutput ? undefined : row.view)
    const weight =
      (source ? tokenWeight(source) : 0) +
      (row.result && !request ? tokenWeight(row.view) : 0)
    const count = Math.ceil(weight / 4)
    if (count) row.tokens = { count, estimated: true }
    if (
      source &&
      (row.type === "User" ||
        row.type === "Agent" ||
        row.type === "Context" ||
        source.item.tool_result)
    )
      inputs.set(index.get(source.key)!, row)
  }
  let through = -1,
    prior: TokenUsage | undefined
  for (const request of requests.values()) {
    const report = request.usageReport
    const usage = request.usage
    request.tokens = usage
      ? { count: usage.output, estimated: false }
      : { count: outputs.get(request) ?? 0, estimated: true }
    const end =
      index.get(report?.input_through_item_id ?? "") ??
      index.get(request.first)! - 1
    const batch: TrajectoryRow[] = []
    let reset = false
    while (through < end) {
      const i = ++through
      const kind = views[i].item.kind
      reset ||=
        kind === "context_summary" ||
        kind === "model_change" ||
        kind === "agent_change"
      const row = inputs.get(i)
      if (row) batch.push(row)
    }
    const delta = usage && prior ? usage.input - prior.input - prior.output : 0
    if (!reset && delta > 0 && batch.length === 1) {
      batch[0].tokens = { count: delta, estimated: false }
    } else if (!reset && delta > 0 && batch.length > 1) {
      const total = batch.reduce(
        (sum, row) => sum + (row.tokens?.count ?? 0),
        0
      )
      let prefix = 0,
        assigned = 0
      for (const row of batch) {
        if (!row.tokens || !total) continue
        prefix += row.tokens.count
        const next = Math.round((prefix * delta) / total)
        row.tokens = { count: next - assigned, estimated: true }
        assigned = next
      }
    }
    prior = usage
  }
}

// 依据保存顺序配对调用与结果；请求用量属于第一行，不属于报告 Item。
export function buildTrajectory(
  views: readonly ViewItem[],
  turnViews: Record<string, TurnView | undefined>,
  paintedDurations?: ReadonlyMap<string, number>
) {
  const results = getToolResultsByCallID(views)
  const calls = new Set<string>()
  const timedTurns = new Set<string>()
  for (const { item, turnID, startedAt } of views) {
    if (item.tool_call) calls.add(item.tool_call.call_id)
    if (
      item.updated_at !== undefined ||
      startedAt !== undefined ||
      turnViews[turnID]?.status === "running"
    )
      timedTurns.add(turnID)
  }
  const rows: TrajectoryRow[] = []
  const rowByKey = new Map<string, TrajectoryRow>()
  const requestByID = new Map<string, TrajectoryRequest>()
  const turnByID = new Map<string, TrajectoryTurn>()
  const waits: TrajectoryWait[] = []
  const liveTools = new Set<string>()
  const turnClock = new Map<string, { wall: number; local: number }>()
  let lastStep:
    | {
        turn: string
        key: string
        at?: number
        receivedAt: number
        toolResultID?: string
      }
    | undefined
  let previousTime: number | undefined
  for (const view of views) {
    const { item, turnID: turn, key } = view
    const at = item.updated_at
    const before = timedTurns.has(turn) ? (previousTime ?? at) : undefined
    const prior = lastStep?.turn === turn ? lastStep : undefined
    if (
      at !== undefined &&
      view.receivedAt !== undefined &&
      !view.isStreaming &&
      !turnClock.has(turn)
    )
      turnClock.set(turn, { wall: at, local: view.receivedAt })
    if (at !== undefined) previousTime = at
    if (
      !view.isStreaming &&
      view.receivedAt !== undefined &&
      (!lastStep || view.receivedAt >= lastStep.receivedAt)
    )
      lastStep = {
        turn,
        key,
        at: at ?? before,
        receivedAt: view.receivedAt,
        toolResultID: item.tool_result?.call_id,
      }
    if (item.tool_result?.call_id) liveTools.delete(item.tool_result.call_id)
    const reportID = item.model_call_usage?.model_call_id ?? item.model_call_id
    const report = reportID && requestByID.get(reportID)
    if (report && item.model_call_usage) {
      report.usage = item.model_call_usage.usage
      report.usageReport = item.model_call_usage
    }
    if (
      item.kind === "model_call_result" ||
      (item.kind === "tool_result" &&
        item.tool_result?.call_id &&
        calls.has(item.tool_result.call_id))
    )
      continue

    const source = item.kind === "message" ? getMessageSource(item) : undefined
    const type =
      source === "user"
        ? "User"
        : source === "reply"
          ? "Assistant"
          : source === "agent"
            ? "Agent"
            : itemTypes[item.kind]
    if (!type) continue
    let group = turnByID.get(turn)
    if (!group) {
      group = {
        id: turn,
        first: key,
        start: at ?? before,
        requests: 0,
        tools: 0,
        failed: 0,
        rows: [],
      }
      turnByID.set(turn, group)
    }
    const requestID = item.model_call_id
    let request = requestID ? requestByID.get(requestID) : undefined
    if (requestID && !request) {
      request = {
        id: requestID,
        number: ++group.requests,
        turn,
        first: key,
        start: before,
        failed: false,
        streaming: false,
      }
      requestByID.set(requestID, request)
    }
    const call = item.tool_call
    const result = call && results.get(call.call_id)
    const resultBody = result?.item.tool_result ?? item.tool_result
    const hook = item.hook_run
    const callState =
      (call || resultBody) &&
      getToolCallState(
        call,
        resultBody,
        view.isStreaming,
        turnViews[turn]?.status === "running"
      )
    const failed =
      type === "Error" || hook?.status === "failed" || callState === "failed"
    const { text, name } = trajectoryItemSummary(view)
    const output = call
      ? unpackMCPToolContent(call.name, resultBody?.content)
      : resultBody?.content
    const resultText =
      resultBody?.error?.message ||
      (typeof output === "string"
        ? output
        : output &&
            typeof output === "object" &&
            "output" in output &&
            typeof output.output === "string"
          ? output.output
          : "")
    const toolStarted = call ? view.startedAt : undefined
    const clock = turnClock.get(turn)
    const toolFinished =
      result &&
      (result.receivedAt ?? (!view.isStreaming ? view.receivedAt : undefined))
    const toolElapsed =
      toolStarted !== undefined && toolFinished !== undefined && result
        ? (paintedDurations?.get(key) ??
          Math.max(0, toolFinished - toolStarted))
        : undefined
    const start =
      hook?.started_at ??
      (call && toolStarted !== undefined
        ? clock && clock.local <= toolStarted
          ? clock.wall + toolStarted - clock.local
          : Math.min(
              at ?? Infinity,
              Math.max(
                0,
                (result?.item.updated_at ?? at ?? before ?? 0) -
                  (toolElapsed ?? 0)
              )
            )
        : type === "Reasoning" || type === "Assistant" || type === "Error"
          ? before
          : (at ?? before))
    const savedToolEnd = result?.item.updated_at
    const end = hook
      ? hook.completed_at || undefined
      : call
        ? result &&
          (toolElapsed === undefined
            ? result.item.updated_at
            : start! +
              Math.max(
                toolElapsed,
                savedToolEnd !== undefined && at !== undefined
                  ? savedToolEnd - at
                  : 0
              ))
        : view.isStreaming || item.kind === "tool_result"
          ? undefined
          : at
    const row: TrajectoryRow = {
      key,
      type,
      turn,
      text,
      name,
      resultText: toolResultText(resultText).slice(0, 500),
      start,
      end,
      failed,
      toolState: callState,
      liveSince:
        callState === "generating" || callState === "running"
          ? (view.startedAt ?? view.receivedAt ?? null)
          : undefined,
      view,
      result,
      request: request?.id,
    }
    if (type === "Tool") group.tools++
    if (failed && item.kind !== "turn_interrupted") group.failed++
    if (end !== undefined) group.end = Math.max(group.end ?? end, end)
    group.rows.push(row)
    rows.push(row)
    rowByKey.set(key, row)
    const turnStarted = turnViews[turn]?.startedAt
    const gapStart = Math.max(
      turnStarted ?? -Infinity,
      prior?.receivedAt ?? -Infinity
    )
    const waitKey = prior?.key ?? `turn:${turn}`
    if (
      call &&
      toolStarted !== undefined &&
      liveTools.size === 0 &&
      !request?.streaming &&
      Number.isFinite(gapStart) &&
      toolStarted >= gapStart
    ) {
      const elapsed = toolStarted - gapStart
      if (
        request &&
        request.lastOutput === prior?.key &&
        request.end !== undefined
      ) {
        // 同一次请求随后开始调用工具：把等待接在原色块上，而不是另画一小段。
        if (request.thinkingEnd === request.end) request.thinkingEnd += elapsed
        request.end += elapsed
        request.nextTool ??= key
      } else if (request?.first === key) {
        request.waitKey = waitKey
        request.start = prior?.at ?? before ?? 0
        request.end = request.start + elapsed
        request.nextTool = key
      } else if (elapsed * pixelsPerMillisecond >= 3) {
        const start = prior?.at ?? before ?? 0
        waits.push({ key: waitKey, row, start, end: start + elapsed })
      }
    }
    if (
      call &&
      (result || callState === "generating" || callState === "running")
    )
      liveTools.add(call.call_id)
    if (request) {
      const thinking = type === "Reasoning" && !request.answer
      const output =
        thinking ||
        type === "Assistant" ||
        (!!call && toolStarted === undefined)
      const modelError = item.kind === "model_error"
      if (thinking) request.thinking ??= key
      else if (output) {
        request.answer ??= key
      }
      if (modelError) request.failed = true
      if (
        call &&
        toolStarted !== undefined &&
        request.liveSince !== undefined
      ) {
        const start = request.start ?? 0
        const end = request.end ?? start
        const painted =
          request.lastOutput && paintedDurations?.get(request.lastOutput)
        request.end =
          typeof painted === "number"
            ? Math.max(end, start + painted)
            : end + Math.max(0, toolStarted - request.liveSince)
        request.streaming = false
        request.liveSince = undefined
      }
      if (output || modelError) {
        if (output) request.lastOutput = key
        if (
          output &&
          request.first === key &&
          view.startedAt !== undefined &&
          Number.isFinite(gapStart)
        ) {
          request.waitKey = waitKey
          request.start = prior?.at ?? request.start ?? 0
        }
        request.streaming = !modelError && view.isStreaming
        if (!request.streaming) {
          const segmentStart = request.end ?? request.start ?? 0
          const elapsed =
            view.startedAt === undefined || view.receivedAt === undefined
              ? 0
              : Math.max(
                  0,
                  view.receivedAt -
                    (request.confirmedAt ??
                      (request.first === key && Number.isFinite(gapStart)
                        ? gapStart
                        : view.startedAt))
                )
          const painted = paintedDurations?.get(key)
          const savedEnd = Math.max(
            at ?? 0,
            painted === undefined
              ? segmentStart + elapsed
              : (request.start ?? 0) + painted
          )
          if (at !== undefined || elapsed || painted !== undefined) {
            request.end = Math.max(request.end ?? 0, savedEnd)
            request.confirmedAt = view.receivedAt
            if (thinking) request.thinkingEnd = request.end
            if (
              (elapsed || painted !== undefined) &&
              (thinking || type === "Assistant")
            ) {
              row.start = segmentStart
              row.end = request.end
              group.end = Math.max(group.end ?? request.end, request.end)
            }
          }
          request.liveSince = undefined
        } else
          request.liveSince =
            request.confirmedAt ??
            (Number.isFinite(gapStart)
              ? gapStart
              : (view.startedAt ?? view.receivedAt))
      }
      request.usage = item.model_call_usage?.usage ?? request.usage
      request.usageReport = item.model_call_usage ?? request.usageReport
    }
  }
  assignTrajectoryTokens(views, rows, requestByID)
  const runningTurn = Object.entries(turnViews).findLast(
    ([, view]) => view?.status === "running"
  )
  const lastRow = rows.at(-1)
  const pending =
    runningTurn &&
    lastRow &&
    liveTools.size === 0 &&
    ![...requestByID.values()].some(
      (request) => request.turn === runningTurn[0] && request.streaming
    )
  if (pending) {
    const prior = lastStep?.turn === runningTurn[0] ? lastStep : undefined
    const liveSince = Math.max(
      prior?.receivedAt ?? -Infinity,
      runningTurn[1]?.startedAt ?? -Infinity
    )
    if (Number.isFinite(liveSince)) {
      const tool =
        prior?.toolResultID &&
        rows.findLast(
          (row) => row.view.item.tool_call?.call_id === prior.toolResultID
        )
      const start =
        (tool ? tool.end : undefined) ?? prior?.at ?? previousTime ?? 0
      const priorRow = prior && rowByKey.get(prior.key)
      const request = priorRow?.request && requestByID.get(priorRow.request)
      waits.push({
        key: prior?.key ?? `turn:${runningTurn[0]}`,
        row: lastRow,
        start,
        end: start,
        liveSince,
        afterRequest:
          request && request.lastOutput === prior?.key ? request.id : undefined,
        afterTool: tool ? tool.key : undefined,
      })
    }
  }
  return {
    rows,
    rowByKey,
    requests: [...requestByID.values()],
    requestByID,
    turns: [...turnByID.values()],
    turnByID,
    waits,
    timedTurns,
  }
}

export type TrajectoryFolds = {
  turn: boolean
  Reasoning: boolean
  Tool: boolean
}

export function trajectoryRowRunning(
  row: TrajectoryRow,
  turnStatus?: TurnStatus
) {
  if (row.failed || (turnStatus !== undefined && turnStatus !== "running"))
    return false
  switch (row.type) {
    case "Tool": {
      return row.toolState === "running" || row.toolState === "generating"
    }
    case "Hook":
      return row.view.item.hook_run?.status === "running"
    case "Assistant":
    case "Reasoning":
    case "Compact":
      return row.view.isStreaming
    default:
      return false
  }
}
export type TrajectoryListRow =
  | { kind: "row"; key: string; row: TrajectoryRow }
  | {
      kind: "fold" | "turn"
      key: string
      rows: TrajectoryRow[]
      requests: number
      Reasoning: number
      Tool: number
      failed: number
    }

export function matchesTrajectoryRow(
  row: TrajectoryRow,
  query: string,
  fallback = ""
) {
  return (
    !query ||
    `${row.type} ${row.name ?? ""} ${row.text || fallback} ${row.resultText ?? ""}`
      .toLowerCase()
      .includes(query) ||
    (JSON.stringify(
      row.result?.item.tool_result?.content ??
        row.view.item.tool_result?.content,
      (_, value: unknown) =>
        typeof value === "string" ? toolResultText(value) : value
    )
      ?.toLowerCase()
      .includes(query) ??
      false)
  )
}

export type TrajectoryFallbacks = Partial<
  Record<Item["kind"] | ContentKind, string>
>

export function trajectoryFallbackSummary(
  row: TrajectoryRow,
  summaries: TrajectoryFallbacks
) {
  if (row.type !== "User") return summaries[row.view.item.kind] ?? ""
  return row.view.item
    .message!.content.flatMap((part) =>
      part && summaries[part.kind] ? [summaries[part.kind]] : []
    )
    .join(" ")
}

// 定位时同时打开外层 Turn 和包含该行的相邻折叠段。
export function trajectoryFoldKeys(
  data: Trajectory,
  folds: TrajectoryFolds,
  key: string
) {
  const row = data.rowByKey.get(key)
  if (!row) return []
  const turn = data.turnByID.get(row.turn)!
  const index = turn.rows.indexOf(row)
  const keys: string[] = []
  if (folds.turn && index > 0) keys.push(`turn:${turn.id}`)
  if (canFoldTrajectoryRow(row, folds)) {
    let first = index
    while (first > 0 && canFoldTrajectoryRow(turn.rows[first - 1], folds))
      first--
    keys.push(`fold:${turn.rows[first].key}`)
  }
  return keys
}

function canFoldTrajectoryRow(row: TrajectoryRow, folds: TrajectoryFolds) {
  return (row.type === "Reasoning" || row.type === "Tool") && folds[row.type]
}

// 搜索临时显示命中的原始行；折叠只合并同一轮内相邻的行。
export function visibleTrajectoryRows(
  data: Trajectory,
  folds: TrajectoryFolds,
  expanded: ReadonlySet<string>,
  query: string,
  fallbackSummaries?: TrajectoryFallbacks
): TrajectoryListRow[] {
  const result: TrajectoryListRow[] = []
  const add = (row: TrajectoryRow) =>
    result.push({ kind: "row", key: row.key, row })
  for (const turn of data.turns) {
    const rows = turn.rows
    if (query) {
      for (const row of rows)
        if (
          matchesTrajectoryRow(
            row,
            query,
            !row.text && fallbackSummaries
              ? trajectoryFallbackSummary(row, fallbackSummaries)
              : undefined
          )
        )
          add(row)
      continue
    }
    const turnKey = `turn:${turn.id}`
    if (folds.turn && rows.length > 1 && !expanded.has(turnKey)) {
      add(rows[0])
      result.push({
        kind: "turn",
        key: turnKey,
        rows: rows.slice(1),
        requests: turn.requests,
        Reasoning: 0,
        Tool: turn.tools,
        failed: turn.failed,
      })
      continue
    }
    const canFold = (row: TrajectoryRow) => canFoldTrajectoryRow(row, folds)
    for (let i = 0; i < rows.length;) {
      const row = rows[i++]
      if (!canFold(row)) {
        add(row)
        continue
      }
      const segment = [row]
      while (i < rows.length && canFold(rows[i])) segment.push(rows[i++])
      const key = `fold:${row.key}`
      if (expanded.has(key)) segment.forEach(add)
      else
        result.push({
          kind: "fold",
          key,
          rows: segment,
          requests: 0,
          Reasoning: segment.filter((v) => v.type === "Reasoning").length,
          Tool: segment.filter((v) => v.type === "Tool").length,
          failed: segment.filter((v) => v.failed).length,
        })
    }
  }
  return result
}

type AxisEvent = {
  row: TrajectoryRow
  waitKey?: string
  waiting?: boolean
  afterRequest?: string
  afterTool?: string
  untimed?: boolean
  request?: TrajectoryRequest
  start: number
  end: number
  lane: number
  liveSince?: number | null
}
export type TrajectorySpan = AxisEvent & {
  x: number
  right: number
  split: number
  toolTrack?: number
  toolGroup?: { count: number }
  paintedDuration?: number
}

export function trajectorySpanColor(span: TrajectorySpan) {
  if (span.waiting) return "reasoning"
  if (span.request) return span.request.failed ? "error" : "assistant"
  if (span.row.failed) return "error"
  return span.row.type === "Agent" ? "user" : span.row.type.toLowerCase()
}

export function trajectoryToolTrackBox(
  track: number,
  count: number,
  dpr: number
) {
  const height = Math.round(10 * dpr)
  const gap = Math.round(dpr)
  const fill = height - (count - 1) * gap
  const top = Math.round((track * fill) / count)
  return {
    y: (top + track * gap) / dpr,
    height: (Math.round(((track + 1) * fill) / count) - top) / dpr,
  }
}

export function trajectoryToolPaintOrder(a: TrajectorySpan, b: TrajectorySpan) {
  return (
    (b.paintedDuration ?? b.end - b.start) -
      (a.paintedDuration ?? a.end - a.start) || a.start - b.start
  )
}

export function hitTrajectoryTool(
  spans: readonly TrajectorySpan[],
  x: number,
  y: number,
  dpr: number,
  first = 0,
  priority: (span: TrajectorySpan) => number = () => 0
) {
  let best: TrajectorySpan | undefined
  let track: number | undefined
  for (let i = first; i < spans.length; i++) {
    const span = spans[i]
    if (span.x > x) break
    if (span.right < x) continue
    if (track === undefined) {
      const count = span.toolGroup?.count ?? 1
      let distance = Infinity
      for (let lane = 0; lane < count; lane++) {
        const box = trajectoryToolTrackBox(lane, count, dpr)
        const next = Math.max(0, box.y - y, y - box.y - box.height)
        if (next < distance) {
          distance = next
          track = lane
        }
      }
    }
    if ((span.toolTrack ?? 0) !== track) continue
    if (
      !best ||
      (priority(span) - priority(best) ||
        trajectoryToolPaintOrder(best, span) * -1) >= 0
    )
      best = span
  }
  return best
}

type TrajectoryAxisGeometry = {
  firstKey?: string
  measure: TrajectoryMeasure
  zoom: number
  width: number
  rowSpan: ReadonlyMap<string, TrajectorySpan>
  requestSpan: ReadonlyMap<string, TrajectorySpan>
  waits: ReadonlyMap<string, TrajectorySpan>
}

const pixelsPerMillisecond = 0.014
const pixelsPerToken = 0.05
// Chromium 和 Firefox 都能完整滚动到这个范围，预留轴起点按钮的空间。
export const trajectoryScrollLimit = 16_000_000

function trajectoryEvents(data: Trajectory, measure: TrajectoryMeasure) {
  const events: AxisEvent[] = []
  function rowLane(row: TrajectoryRow) {
    if (row.type === "User" || row.type === "Agent" || row.type === "Context")
      return 0
    if (
      row.type !== "Assistant" &&
      row.type !== "Reasoning" &&
      (row.type !== "Error" || !row.request)
    )
      return 2
  }
  if (measure === "token") {
    const first = new Map(
      data.requests.map((request) => [request.first, request])
    )
    let start = 0
    for (const row of data.rows) {
      const request = first.get(row.key)
      if (request) {
        const end = start + (request.tokens?.count ?? 0)
        events.push({ row, request, lane: 1, start, end })
        start = end
      }
      const lane = rowLane(row)
      if (lane === undefined) continue
      const end = start + (row.tokens?.count ?? 0)
      events.push({ row, lane, start, end })
      start = end
    }
    return events
  }
  function add(row: TrajectoryRow, lane: number, request?: TrajectoryRequest) {
    const start = request ? request.start : row.start
    const untimed = !data.timedTurns.has(row.turn)
    if (start !== undefined || untimed)
      events.push({
        row,
        request,
        waitKey: request?.waitKey,
        lane,
        untimed,
        start: start ?? 0,
        end: Math.max(
          start ?? 0,
          (request ? request.end : row.end) ?? start ?? 0
        ),
        liveSince: untimed
          ? undefined
          : request
            ? request.liveSince
            : row.liveSince,
      })
  }
  for (const request of data.requests)
    if (
      request.thinking ||
      request.answer ||
      request.failed ||
      request.end !== undefined ||
      !data.timedTurns.has(request.turn)
    )
      add(data.rowByKey.get(request.first)!, 1, request)
  for (const row of data.rows) {
    const lane = rowLane(row)
    if (lane !== undefined) add(row, lane)
  }
  if (measure === "time")
    for (const wait of data.waits)
      events.push({ ...wait, lane: 1, waiting: true, waitKey: wait.key })
  if (events.some((event) => event.untimed)) {
    const turns = new Map(data.turns.map((turn, index) => [turn.id, index]))
    const rows = new Map(data.rows.map((row, index) => [row.key, index]))
    events.sort(
      (a, b) =>
        (turns.get(a.row.turn) ?? 0) - (turns.get(b.row.turn) ?? 0) ||
        (a.untimed
          ? (rows.get(a.row.key) ?? 0) - (rows.get(b.row.key) ?? 0)
          : a.start - b.start) ||
        a.lane - b.lane
    )
  } else events.sort((a, b) => a.start - b.start || a.lane - b.lane)
  return events
}

export function trajectoryWheel(
  event: {
    deltaX: number
    deltaY: number
    deltaMode: number
    ctrlKey?: boolean
    metaKey?: boolean
  },
  now: number,
  previous?: { direction: "pan" | "zoom"; axis: "x" | "y"; until: number }
) {
  const { deltaX, deltaY, deltaMode, ctrlKey, metaKey } = event
  const horizontal = Math.abs(deltaX) > Math.abs(deltaY)
  // 浏览器没有设备标识；单轴整格增量与行、页事件不用继承触控板方向。
  const notch =
    deltaMode !== 0 ||
    ((!deltaX || !deltaY) &&
      Math.max(Math.abs(deltaX), Math.abs(deltaY)) >= 100)
  const modifier = ctrlKey || metaKey
  const active = previous && now < previous.until ? previous : undefined
  const direction = modifier || active?.direction === "zoom" ? "zoom" : "pan"
  const axis =
    direction === "zoom"
      ? "y"
      : !notch && active
        ? active.axis
        : horizontal
          ? "x"
          : "y"
  // 松开修饰键后的同一串滚动只延长手势，不转为平移。
  const delta =
    direction === "zoom" && !modifier ? 0 : axis === "x" ? deltaX : deltaY
  return {
    direction,
    axis,
    delta: delta * (deltaMode === 1 ? 16 : deltaMode === 2 ? 100 : 1),
    until: notch && direction === "pan" ? now : now + 150,
  } as const
}

// 像素宽度单调增长，二分找能完整铺下的最大比例。
export function trajectoryZoomBounds(
  data: Trajectory,
  measure: TrajectoryMeasure,
  viewport: number,
  manual: boolean
) {
  const events = trajectoryEvents(data, measure).filter(
    (event) => event.liveSince === undefined || !event.waiting
  )
  if (!events.length) return { min: 1, max: 1 }
  let shortest = Infinity
  for (const event of events)
    if (event.lane !== 0 && event.end > event.start)
      shortest = Math.min(shortest, event.end - event.start)
  if (events.some((event) => event.untimed))
    shortest = Math.min(shortest, 16 / pixelsPerMillisecond)
  const shortestAtStandard =
    measure === "equal"
      ? 16
      : shortest * (measure === "token" ? pixelsPerToken : pixelsPerMillisecond)
  const widthAt = (zoom: number) =>
    measure === "token"
      ? tokenPlacements(events, zoom).width
      : placeTrajectoryEvents(events, measure === "time", zoom).width
  const standardWidth = widthAt(1)
  const fit = (width: number, high: number) => {
    let low = 1
    if (widthAt(high) <= width) return high
    for (let i = 0; i < 18; i++) {
      const mid = (low + high) / 2
      if (widthAt(mid) <= width) low = mid
      else high = mid
    }
    return low
  }
  if (!manual) {
    const zoom =
      standardWidth > trajectoryScrollLimit
        ? trajectoryScrollLimit / standardWidth
        : standardWidth >= viewport || shortestAtStandard >= 8
          ? 1
          : fit(
              Math.min(viewport, trajectoryScrollLimit),
              8 / shortestAtStandard
            )
    return { min: zoom, max: zoom }
  }
  const minimum = Math.min(1, (viewport || standardWidth) / standardWidth)
  const maximum = Math.max(
    1,
    Number.isFinite(shortestAtStandard) ? 24 / shortestAtStandard : 1
  )
  const max =
    standardWidth > trajectoryScrollLimit
      ? trajectoryScrollLimit / standardWidth
      : fit(trajectoryScrollLimit, maximum)
  return { min: Math.min(max, minimum), max }
}

function tokenPlacements(
  events: AxisEvent[],
  zoom: number,
  previous?: TrajectoryAxisGeometry
) {
  const scale = pixelsPerToken * zoom
  let width = 0,
    turn = ""
  const placements = events.map((event) => {
    if (turn && turn !== event.row.turn) width += 10
    turn = event.row.turn
    const x = width
    const previousWidth = event.request?.streaming
      ? previous?.requestSpan.get(event.request.id)
      : undefined
    const natural = Math.max(
      3,
      (event.end - event.start) * scale,
      previousWidth
        ? (previousWidth.right - previousWidth.x) / Math.min(1, previous!.zoom)
        : 0
    )
    width += natural + 1
    return {
      event,
      x,
      width: natural,
      toolTrack: undefined,
      toolGroup: undefined,
    }
  })
  const timeX = (token: number) => {
    let low = 0,
      hi = placements.length
    while (low < hi) {
      const mid = (low + hi) >>> 1
      if (placements[mid].event.start <= token) low = mid + 1
      else hi = mid
    }
    const at = placements[low - 1]
    return at
      ? at.x +
          at.width *
            Math.min(
              1,
              (token - at.event.start) /
                Math.max(1, at.event.end - at.event.start)
            )
      : 0
  }
  return { placements, width, scale, timeX }
}

function placeTrajectoryEvents(
  events: AxisEvent[],
  duration: boolean,
  zoom: number,
  previous?: TrajectoryAxisGeometry
) {
  const bands: { from: number; to: number; x: number }[] = []
  for (const event of events) {
    if (event.untimed || (event.waiting && event.liveSince !== undefined))
      continue
    const last = bands.at(-1)
    if (last && event.start <= last.to) last.to = Math.max(last.to, event.end)
    else bands.push({ from: event.start, to: event.end, x: 0 })
  }
  const scale = pixelsPerMillisecond * zoom
  let distance = 0
  for (const band of bands) {
    band.x = distance
    distance += Math.max(3, (band.to - band.from) * scale)
  }
  function timeX(time: number) {
    let a = 0,
      b = bands.length
    while (a < b) {
      const m = (a + b) >>> 1
      if (bands[m].from <= time) a = m + 1
      else b = m
    }
    const band = bands[a - 1]
    return band
      ? band.x + Math.min(time - band.from, band.to - band.from) * scale
      : 0
  }
  const laneEnd = [0, 0, 0]
  const seenTurns = new Set<string>()
  let spacing = 0
  const previousScale = Math.min(1, previous?.zoom ?? 1)
  const previousWidth = (previous?.width ?? 0) / previousScale
  const toolStart = new Map<string, number>()
  const toolRight = new Map<string, number>()
  const requestRight = new Map<string, number>()
  let toolGroup:
    | {
        turn: string
        start: number
        x: number
        end: number
        count: number
        ends: number[]
        overflow: number
      }
    | undefined
  let untimedRight = 0
  const equalWidth = 16 * zoom
  const placements = events.map((event, i) => {
    const base = !duration
      ? i * (equalWidth + 1)
      : event.untimed
        ? untimedRight - spacing
        : Math.round(timeX(event.start))
    if (!seenTurns.has(event.row.turn)) {
      if (seenTurns.size)
        spacing = Math.max(spacing + 10, Math.max(...laneEnd) + 10 - base)
      seenTurns.add(event.row.turn)
    }
    const saved =
      (event.waitKey && previous?.waits.get(event.waitKey)) ||
      (event.request
        ? previous?.requestSpan.get(event.request.id)
        : previous?.rowSpan.get(event.row.key))
    const handoff = toolStart.get(event.row.key)
    const afterTool = event.afterTool && toolRight.get(event.afterTool)
    const continuation =
      event.afterRequest && requestRight.get(event.afterRequest)
    const tool = duration && event.lane === 2 && !event.untimed
    const overlapping =
      tool && toolGroup?.turn === event.row.turn && event.start < toolGroup.end
    const x =
      typeof continuation === "number"
        ? continuation
        : saved && saved.lane === event.lane
          ? saved.x / previousScale
          : typeof afterTool === "number"
            ? Math.max(afterTool, ...laneEnd)
            : overlapping
              ? toolGroup!.x + (event.start - toolGroup!.start) * scale
              : handoff !== undefined
                ? Math.max(handoff, laneEnd[event.lane])
                : tool
                  ? Math.max(laneEnd[2], base + spacing)
                  : Math.max(
                      previousWidth,
                      laneEnd[event.lane],
                      base + spacing,
                      event.waiting ? Math.max(...laneEnd) : 0
                    )
    const width =
      event.waiting && event.liveSince !== undefined
        ? 0
        : duration && !event.untimed
          ? Math.max(
              event.afterRequest ? 0 : 3,
              (event.end - event.start) * scale
            )
          : equalWidth
    let toolTrack: number | undefined
    if (tool) {
      const end = event.liveSince === undefined ? event.end : Infinity
      if (!overlapping)
        toolGroup = {
          turn: event.row.turn,
          start: event.start,
          x,
          end,
          count: 0,
          ends: [-Infinity, -Infinity, -Infinity],
          overflow: 0,
        }
      const group = toolGroup!
      toolTrack = group.ends.findIndex((end) => end <= event.start)
      if (toolTrack < 0) toolTrack = group.overflow++ % 3
      group.count = Math.max(group.count, toolTrack + 1)
      group.ends[toolTrack] = Math.max(group.ends[toolTrack], end)
      group.end = Math.max(group.end, end)
    }
    if (width || !event.waiting)
      laneEnd[event.lane] = Math.max(laneEnd[event.lane], x + width + 1)
    if (event.untimed) untimedRight = x + width + 1
    if (event.waiting && event.liveSince === undefined)
      toolStart.set(event.row.key, x + width)
    if (event.request) requestRight.set(event.request.id, x + width)
    if (event.request?.nextTool)
      toolStart.set(event.request.nextTool, x + width)
    if (tool) toolRight.set(event.row.key, x + width)
    return {
      event,
      x,
      width,
      toolTrack,
      toolGroup: tool ? toolGroup : undefined,
    }
  })
  return { placements, width: Math.max(...laneEnd, 1), scale, timeX }
}

// 继续加载实时记录时，已有色块的起点保留；只在换比例或补载历史时重新布局。
export function layoutTrajectory(
  data: Trajectory,
  measure: TrajectoryMeasure,
  zoom: number,
  last?: TrajectoryAxisGeometry
) {
  const firstKey = data.rows[0]?.key
  const previous =
    last &&
    last.firstKey === firstKey &&
    last.measure === measure &&
    last.zoom === zoom
      ? last
      : undefined
  const duration = measure === "time"
  const layoutZoom = Math.max(1, zoom)
  const pixel = (value: number) => value * Math.min(1, zoom)
  const events = trajectoryEvents(data, measure)
  const {
    placements,
    width,
    scale,
    timeX: layoutTimeX,
  } = measure === "token"
    ? tokenPlacements(events, layoutZoom, previous)
    : placeTrajectoryEvents(events, duration, layoutZoom, previous)
  const timeX =
    zoom < 1 ? (value: number) => pixel(layoutTimeX(value)) : layoutTimeX
  const layoutLimit = (trajectoryScrollLimit * layoutZoom) / zoom
  const rowSpan = new Map<string, TrajectorySpan>()
  const requestSpan = new Map<string, TrajectorySpan>()
  const waits = new Map<string, TrajectorySpan>()
  const laneEnd = [0, 0, 0]
  const positioned =
    previous && measure !== "token"
      ? placements.sort((a, b) => a.x - b.x || a.event.lane - b.event.lane)
      : placements
  const spans: TrajectorySpan[] = []
  let reordered = false
  for (const {
    event,
    x: savedX,
    width: naturalWidth,
    toolTrack,
    toolGroup,
  } of positioned) {
    // 实时增长只顺推同泳道上重叠的后续色块，不截短已确认的色块。
    const x =
      toolTrack !== undefined
        ? savedX
        : Math.max(savedX, laneEnd[event.lane] - (event.afterRequest ? 1 : 0))
    if (x >= layoutLimit) continue
    const right = Math.min(layoutLimit, x + naturalWidth)
    if (naturalWidth || !event.waiting)
      laneEnd[event.lane] = Math.max(laneEnd[event.lane], right + 1)
    const width = right - x
    const { request } = event
    const start = measure === "token" ? (request?.start ?? 0) : event.start
    const end = measure === "token" ? (request?.end ?? start) : event.end
    const fraction =
      measure === "token" && request?.usage?.reasoning
        ? Math.min(
            1,
            request.usage.reasoning / Math.max(1, request.usage.output)
          )
        : request &&
            !request.usage?.reasoning &&
            !data.timedTurns.has(request.turn)
          ? request.thinking
            ? request.answer
              ? 0.5
              : 1
            : 0
          : request?.thinkingEnd === undefined
            ? Number(
                measure === "token" &&
                  !!request?.thinking &&
                  !request.answer &&
                  data.timedTurns.has(request.turn)
              )
            : end === start
              ? 1
              : Math.max(
                  0,
                  Math.min(1, (request.thinkingEnd - start) / (end - start))
                )
    const split =
      event.request?.thinkingEnd !== undefined && duration
        ? Math.min(
            right,
            x + Math.max(3, (event.request.thinkingEnd - event.start) * scale)
          )
        : x + width * fraction
    const span = {
      ...event,
      x: pixel(x),
      right: pixel(right),
      split: pixel(split),
      toolTrack,
      toolGroup,
    }
    if (span.x < (spans.at(-1)?.x ?? 0)) reordered = true
    if (event.waiting) waits.set(event.waitKey!, span)
    else if (event.request) requestSpan.set(event.request.id, span)
    else rowSpan.set(event.row.key, span)
    spans.push(span)
  }
  if (reordered) spans.sort((a, b) => a.x - b.x || a.lane - b.lane)
  for (const row of data.rows)
    if (!rowSpan.has(row.key) && row.request) {
      const span = requestSpan.get(row.request)
      if (span) rowSpan.set(row.key, span)
    }
  const tokenTurns = new Map<string, readonly [number, number]>()
  if (measure === "token")
    for (const span of spans)
      tokenTurns.set(span.row.turn, [
        tokenTurns.get(span.row.turn)?.[0] ?? span.start,
        span.end,
      ])
  const turns = data.turns.flatMap((turn) => {
    const span = turn.rows
      .map((row) => rowSpan.get(row.key))
      .find((each) => each !== undefined)
    return span
      ? [
          {
            ...turn,
            x: span.x,
            timeOffset: measure === "token" ? 0 : span.x - timeX(span.start),
            tokenRange: tokenTurns.get(turn.id),
          },
        ]
      : []
  })
  return {
    spans,
    rowSpan,
    requestSpan,
    waits,
    turns,
    width: Math.min(pixel(Math.max(width, ...laneEnd)), trajectoryScrollLimit),
    timeX,
    duration,
    measure,
    scale: pixel(scale),
    zoom,
    firstKey,
  }
}

export type TrajectoryAxis = ReturnType<typeof layoutTrajectory>

export function trajectoryPaintedDuration(
  span: TrajectorySpan,
  axis: TrajectoryAxis
) {
  const width = span.right - span.x
  if (!span.waiting && width > 3 * Math.min(1, axis.zoom))
    return width / axis.scale
}

export function trajectoryLiveWidth(
  span: TrajectorySpan,
  scale: number,
  now: number,
  dpr: number,
  fallbackAt = now
) {
  const width = span.right - span.x
  if (span.liveSince === undefined) return width
  const start = span.liveSince ?? fallbackAt
  const elapsed = span.end - span.start + Math.max(0, now - start)
  if (span.waiting && elapsed * pixelsPerMillisecond < 3) return 0
  return Math.max(
    span.waiting ? 3 * Math.min(1, scale / pixelsPerMillisecond) : width,
    Math.floor(elapsed * scale * dpr) / dpr
  )
}

// 已完成色块保持原宽度；进行中的色块只推开同一泳道上重叠的后续色块。
export function projectTrajectoryLane(
  lane: readonly TrajectorySpan[],
  first: number,
  scale: number,
  now: number,
  dpr: number,
  display = lane.slice(),
  fallbackAt = now,
  rightPrefix?: number[]
) {
  const gap = Math.min(1, scale / pixelsPerMillisecond)
  for (let i = first; i < lane.length; i++) {
    const span = lane[i]
    const x =
      span.toolTrack !== undefined
        ? span.x
        : Math.max(
            span.x,
            i > 0
              ? display[i - 1].right + (span.afterRequest ? 0 : gap)
              : span.x
          )
    const right = Math.min(
      trajectoryScrollLimit,
      x + trajectoryLiveWidth(span, scale, now, dpr, fallbackAt)
    )
    if (rightPrefix) rightPrefix[i] = Math.max(right, rightPrefix[i - 1] ?? 0)
    const paintedDuration =
      span.toolTrack !== undefined && span.liveSince !== undefined
        ? span.end -
          span.start +
          Math.max(0, now - (span.liveSince ?? fallbackAt))
        : undefined
    const split =
      span.request?.streaming &&
      span.request.thinkingEnd === undefined &&
      !span.request.answer
        ? right
        : span.split + (x - span.x)
    if (
      display[i].x === x &&
      display[i].right === right &&
      display[i].split === split &&
      display[i].paintedDuration === paintedDuration
    )
      continue
    display[i] =
      x === span.x &&
      right === span.right &&
      split === span.split &&
      paintedDuration === undefined
        ? span
        : { ...span, x, right, split, paintedDuration }
  }
  return display
}

export function trajectoryListOffsets(
  rows: readonly TrajectoryListRow[],
  axis: TrajectoryAxis
) {
  let previous = 0
  const offsets = rows.map((entry) => {
    const row = entry.kind === "row" ? entry.row : entry.rows[0]
    const request = row.request ? axis.requestSpan.get(row.request) : undefined
    const span =
      row.type === "Reasoning" || row.type === "Assistant"
        ? request
        : (axis.rowSpan.get(row.key) ?? request)
    previous = Math.max(
      previous,
      (row.type === "Assistant" ? span?.split : span?.x) ?? previous
    )
    return previous
  })
  offsets.push(axis.width)
  return offsets
}

export function trajectoryListFollow(
  offsets: readonly number[],
  rowHeight: number,
  inset: number,
  maximum: number,
  visible: number,
  width: number
) {
  const end = Math.max(0, offsets.at(-1)! - width)
  const fit = (x: number) => Math.max(0, Math.min(end, x))
  const first = Math.max(0, maximum - visible)
  const xAt = (y: number) => {
    const row = Math.max(0, (y - inset) / rowHeight)
    const i = Math.min(offsets.length - 1, Math.floor(row))
    return (
      offsets[i] + (row - i) * ((offsets[i + 1] ?? offsets[i]) - offsets[i])
    )
  }
  const raw = (y: number) => {
    const f = Math.max(0, 1 - (maximum - y) / visible)
    return xAt(y + f * visible) - f * width
  }
  const edges = [first]
  const intercept = visible - maximum
  for (
    let i = Math.max(0, Math.ceil((2 * first + intercept - inset) / rowHeight));
    i < offsets.length;
    i++
  ) {
    const edge = (i * rowHeight + inset - intercept) / 2
    if (edge >= maximum) break
    edges.push(edge)
  }
  let high = -Infinity
  const envelope = edges.map((edge) => (high = Math.max(high, raw(edge))))
  return (y: number) => {
    if (y >= maximum) return end
    if (y < first) return fit(xAt(y))
    let i = 0
    while (i + 1 < edges.length && edges[i + 1] <= y) i++
    return fit(Math.max(envelope[i], raw(y)))
  }
}

type TrajectoryRangePoint = { row?: string; request?: string; fraction: number }
export type TrajectoryRange = readonly [
  TrajectoryRangePoint,
  TrajectoryRangePoint,
]

export function trajectoryRangePoint(
  axis: TrajectoryAxis,
  x: number,
  hit?: TrajectorySpan
): TrajectoryRangePoint {
  let best = hit
  if (!best) {
    let distance = Infinity
    for (const span of axis.spans) {
      if (span.waiting) continue
      const d = Math.max(span.x - x, x - span.right, 0)
      if (d < distance) {
        distance = d
        best = span
        if (!d) break
      }
    }
  }
  return best
    ? {
        row: best.request ? undefined : best.row.key,
        request: best.request?.id,
        fraction: Math.max(
          0,
          Math.min(1, (x - best.x) / (best.right - best.x))
        ),
      }
    : { fraction: 0 }
}

export function trajectoryRangePixels(
  axis: TrajectoryAxis,
  range: TrajectoryRange
): readonly [number, number] | undefined {
  function resolve(point: TrajectoryRangePoint) {
    const span = point.request
      ? axis.requestSpan.get(point.request)
      : point.row
        ? axis.rowSpan.get(point.row)
        : undefined
    return span && span.x + point.fraction * (span.right - span.x)
  }
  const from = resolve(range[0]),
    to = resolve(range[1])
  if (from !== undefined && to !== undefined)
    return [Math.min(from, to), Math.max(from, to)]
}

// 框到请求色块时，该请求的所有步骤都命中，包括自己的工具色块。
export function trajectoryRowOverlaps(
  row: TrajectoryRow,
  axis: TrajectoryAxis,
  [from, to]: readonly [number, number]
) {
  const overlaps = (span: TrajectorySpan | undefined) =>
    !!span && from < span.right && to > span.x
  return (
    overlaps(axis.rowSpan.get(row.key)) ||
    (!!row.request && overlaps(axis.requestSpan.get(row.request)))
  )
}
