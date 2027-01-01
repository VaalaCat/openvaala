import { summaryText } from "./summary-text"
import assert from "node:assert/strict"
import { test } from "node:test"
import { createInstance } from "i18next"
import zhCN from "../i18n/locales/zh-CN.json"
import en from "../i18n/locales/en.json"
import { ClientInstructionItem } from "../components/conversation/items/client-instruction"
import { FallbackItem } from "../components/conversation/items/fallback"
import { BashTool } from "../components/conversation/tools/bash"
import { DefaultTool } from "../components/conversation/tools/default"
import {
  InspectWorldPeerTool,
  InterruptWorldSessionTool,
  ReadWorldConversationTool,
} from "../components/conversation/tools/world"
import type { ViewItem } from "./api/conversation-items"
import type { Item, LoggedItem, ToolCall, ToolResult } from "./api/protocol.gen"
import { defaultProcessAggregation } from "./conversation-display"
import {
  getItemRenderer,
  getMessageRows,
  getMessageSource,
  getReplyKeysToCopy,
  getProcessFacts,
  getProcessActionText,
  type ProcessAction,
  getToolActionLabel,
  getToolCallState,
  getToolDisplayName,
  getToolRenderer,
  getTrailingEncryptedReasoningIndices,
  type ItemRow,
  type MessageRow,
} from "./item-renderers"

test("getItemRenderer falls back for unknown kinds", () => {
  const cases: { kind: string; isFallback: boolean }[] = [
    { kind: "message", isFallback: false },
    { kind: "tool_call", isFallback: false },
    { kind: "tool_result", isFallback: false },
    { kind: "turn_interrupted", isFallback: false },
    { kind: "memory_index", isFallback: false },
    { kind: "future_kind", isFallback: true },
  ]
  for (const { kind, isFallback } of cases)
    assert.equal(getItemRenderer(kind) === FallbackItem, isFallback, kind)
})

test("getItemRenderer shows client instructions as a collapsed notice", () => {
  assert.equal(getItemRenderer("client_instruction"), ClientInstructionItem)
})

test("file edits and writes have localized action names", async () => {
  for (const [lng, locale, edit, write, writeWithoutPath] of [
    ["zh-CN", zhCN, "修改", "写入", "写入文件"],
    ["en", en, "Edit", "Write", "Write file"],
  ] as const) {
    const t = await createInstance().init({
      lng,
      resources: { [lng]: { translation: locale } },
    })
    for (const [name, args, want] of [
      ["edit_file", { path: "notes.txt" }, edit],
      ["write_file", { path: "notes.txt" }, write],
      ["write_file", { content: "draft" }, writeWithoutPath],
    ] as const)
      assert.equal(getToolActionLabel(name, t, args), want, `${lng}: ${name}`)
  }
})

test("getToolRenderer selects registered cards and falls back to JSON", () => {
  const cases: { name: string; want: unknown }[] = [
    { name: "bash", want: BashTool },
    { name: "inspect_world_peer", want: InspectWorldPeerTool },
    { name: "read_world_conversation", want: ReadWorldConversationTool },
    { name: "interrupt_world_session", want: InterruptWorldSessionTool },
    { name: "mcp__serena__find", want: DefaultTool },
    { name: "mcp__openvaala__bash", want: BashTool },
    { name: "mcp__other__bash", want: DefaultTool },
    { name: "unknown", want: DefaultTool },
  ]
  for (const { name, want } of cases)
    assert.equal(getToolRenderer(name), want, name)
})

test("getToolDisplayName splits MCP server and tool", () => {
  const cases: { name: string; want: string }[] = [
    { name: "bash", want: "bash" },
    { name: "mcp__serena__find_symbol", want: "serena/find_symbol" },
    { name: "mcp__broken", want: "mcp__broken" },
  ]
  for (const { name, want } of cases)
    assert.equal(getToolDisplayName(name), want, name)
})

test("getToolCallState covers the five card states", () => {
  const call = (status?: ToolCall["status"]): ToolCall => ({
    call_id: "c1",
    name: "bash",
    arguments: "{}",
    status,
  })
  const ok: ToolResult = { call_id: "c1", content: {} }
  const failed: ToolResult = {
    call_id: "c1",
    error: { code: "timeout", message: "timed out" },
  }
  const cases: {
    name: string
    call: ToolCall
    result?: ToolResult
    isStreaming: boolean
    isTurnRunning: boolean
    want: ReturnType<typeof getToolCallState>
  }[] = [
    {
      name: "arguments_generating",
      call: call(),
      isStreaming: true,
      isTurnRunning: true,
      want: "generating",
    },
    {
      name: "executing",
      call: call("ready"),
      isStreaming: false,
      isTurnRunning: true,
      want: "running",
    },
    {
      name: "succeeded",
      call: call("ready"),
      result: ok,
      isStreaming: false,
      isTurnRunning: false,
      want: "succeeded",
    },
    {
      name: "failed",
      call: call("ready"),
      result: failed,
      isStreaming: false,
      isTurnRunning: false,
      want: "failed",
    },
    {
      name: "interrupted",
      call: call("interrupted"),
      isStreaming: false,
      isTurnRunning: false,
      want: "interrupted",
    },
    {
      name: "canceled_result_overrides_command_failure",
      call: call("ready"),
      result: {
        call_id: "c1",
        content: { status: "failed", exit_code: 130 },
        error: { code: "canceled", message: "Canceled" },
      },
      isStreaming: false,
      isTurnRunning: false,
      want: "interrupted",
    },
    {
      name: "unknown_outcome_is_interrupted",
      call: call("ready"),
      result: {
        call_id: "c1",
        content: {
          code: "outcome_unknown",
          message: "执行结果未知，请先检查现场，不要直接重复原操作",
        },
      },
      isStreaming: false,
      isTurnRunning: false,
      want: "interrupted",
    },
    {
      name: "turn_ended_without_result",
      call: call("ready"),
      isStreaming: false,
      isTurnRunning: false,
      want: "interrupted",
    },
  ]
  for (const { name, call, result, isStreaming, isTurnRunning, want } of cases)
    assert.equal(
      getToolCallState(call, result, isStreaming, isTurnRunning),
      want,
      name
    )
})

test("getMessageSource tells user input, model reply and agent messages apart", () => {
  const message = (
    from: "user" | "agent",
    extra: Partial<Item> = {}
  ): Item => ({
    id: "m",
    turn_id: "t1",
    kind: "message",
    message: { from: { kind: from, id: "s" }, to: null, content: [] },
    ...extra,
  })
  const cases: {
    name: string
    item: Item
    want: ReturnType<typeof getMessageSource>
  }[] = [
    { name: "user", item: message("user"), want: "user" },
    {
      name: "reply",
      item: message("agent", { model_call_id: "mc1" }),
      want: "reply",
    },
    { name: "other_agent", item: message("agent"), want: "agent" },
  ]
  for (const { name, item, want } of cases)
    assert.equal(getMessageSource(item), want, name)
})

test("getMessageRows retains Item references, order, CallID pairing and stable page seams", () => {
  const reasoning = view("reasoning", "t1", "reasoning")
  const call = view("call", "t1", "tool_call", "c1")
  const result = view("result", "t1", "tool_result", "c1")
  const call2 = view("call2", "t1", "tool_call", "c2")
  const reply = view("reply", "t1", "message")
  reply.item.model_call_id = "model-call"
  const final = view("final", "t1", "message")
  final.item.model_call_id = "final-call"
  const user = view("user", "t1", "message")
  user.item.message = {
    from: { kind: "user", id: "user" },
    to: null,
    content: [],
  }
  const letter = view("letter", "t1", "message")
  letter.item.message = {
    from: { kind: "agent", id: "other-agent" },
    to: null,
    content: [],
  }
  const change = view("change", "t1", "model_change")
  const user2 = view("user2", "t2", "message")
  user2.item.message = user.item.message
  const orphan = view("orphan", "t0", "tool_result", "c0")
  const fork = view("fork", "", "session_fork")
  const cases = [
    {
      name: "pair_and_preserve_call_order",
      items: [reasoning, call, call2, result, reply],
      want: ["t1:[reasoning,call+result,call2]|reply"],
    },
    ...[
      user,
      view("hook", "t1", "hook_run"),
      view("skill", "t1", "skill_instruction"),
      view("agents", "t1", "agents_instruction"),
      view("client", "t1", "client_instruction"),
    ].map((separator) => ({
      name: separator.key + "_breaks_group",
      items: [reasoning, call, separator, call2],
      want: ["t1:[reasoning,call]|" + separator.key + "|[call2]"],
    })),
    {
      name: "reply_separates_process_groups",
      items: [reasoning, call, reply, letter, call2, final],
      want: ["t1:[reasoning,call]|reply|[letter,call2]|final"],
    },
    {
      name: "only_replies",
      items: [reply, final],
      want: ["t1:reply|final"],
    },
    {
      name: "reply_at_start",
      items: [reply, reasoning, call],
      want: ["t1:reply|[reasoning,call]"],
    },
    {
      name: "change_breaks_group",
      items: [call, change, call2],
      want: ["t1:[call]|change|[call2]"],
    },
    {
      name: "new_turn_breaks_group",
      items: [call, user2],
      want: ["t1:[call]", "t2:user2"],
    },
    {
      name: "unknown_and_orphan_remain",
      items: [
        orphan,
        fork,
        view("unknown", "t1", "future_kind" as Item["kind"]),
      ],
      want: ["t0:[orphan]", "fork", "t1:unknown"],
    },
    {
      name: "page_seam_preserves_existing_group_start",
      items: [reasoning, call, call2],
      seams: new Set(["call"]),
      want: ["t1:[reasoning]|[call,call2]"],
    },
    {
      name: "interleaved_turns_keep_order",
      items: [reply, user2, call],
      want: ["t1:reply", "t2:user2", "t1:[call]"],
    },
  ]
  for (const { name, items, seams, want } of cases) {
    const rows = getMessageRows(items, seams)
    const label = (row: { view: ViewItem; toolResult?: ViewItem }) =>
      row.view.key + (row.toolResult ? "+" + row.toolResult.key : "")
    assert.deepEqual(
      rows.map((row) =>
        row.kind === "item"
          ? label(row)
          : row.turnID +
            ":" +
            row.rows
              .map((inner) =>
                inner.kind === "group"
                  ? "[" + inner.rows.map(label).join(",") + "]"
                  : label(inner)
              )
              .join("|")
      ),
      want,
      name
    )
    for (const row of rows) {
      const members =
        row.kind === "turn"
          ? row.rows.flatMap((inner) =>
              inner.kind === "group" ? inner.rows : [inner]
            )
          : [row]
      for (const member of members)
        assert.equal(items.includes(member.view), true, name)
    }
  }
})

test("getMessageRows applies each process aggregation setting without reordering items", () => {
  const progress = view("progress", "t", "message")
  progress.item.model_call_id = "working"
  const reply = view("reply", "t", "message")
  reply.item.model_call_id = "final"
  const child = view("child", "t", "message")
  child.item.message = {
    from: { kind: "agent", id: "child-session" },
    to: { kind: "agent", id: "parent-session" },
    content: [{ kind: "text", text: { text: "正在检查" } }],
    agent_sender: { relation: "child" },
  }
  const notification = view("notification", "t", "message")
  notification.item.message = {
    from: { kind: "agent", id: "child-session" },
    to: { kind: "agent", id: "parent-session" },
    content: [{ kind: "text", text: { text: "检查完成" } }],
    agent_sender: { relation: "child", task_name: "check" },
    subagent_notification: {
      source_turn_id: "child-turn",
      status: "completed",
    },
  }
  const parent = view("parent", "t", "message")
  parent.item.message = {
    from: { kind: "agent", id: "parent-session" },
    to: { kind: "agent", id: "child-session" },
    content: [{ kind: "text", text: { text: "请检查结果" } }],
    agent_sender: { relation: "ancestor" },
  }
  const thinking = view("thinking", "t", "reasoning")
  const call = view("call", "t", "tool_call", "call-id")
  const orphan = view("orphan", "t", "tool_result", "orphan-id")
  const cases = [
    {
      name: "defaults",
      settings: {},
      rows: [
        "parent",
        ["thinking"],
        "progress",
        ["call", "orphan", "child", "notification"],
        "reply",
      ],
      counts: [
        [0, 1, 0],
        [1, 0, 2],
      ],
    },
    {
      name: "without_reasoning",
      settings: { reasoning: false },
      rows: [
        "parent",
        "thinking",
        "progress",
        ["call", "orphan", "child", "notification"],
        "reply",
      ],
      counts: [[1, 0, 2]],
    },
    {
      name: "without_tools",
      settings: { tools: false },
      rows: [
        "parent",
        ["thinking"],
        "progress",
        "call",
        "orphan",
        ["child", "notification"],
        "reply",
      ],
      counts: [
        [0, 1, 0],
        [0, 0, 2],
      ],
    },
    {
      name: "neither_message_type",
      settings: { subagentMessages: false },
      rows: [
        "parent",
        ["thinking"],
        "progress",
        ["call", "orphan"],
        "child",
        "notification",
        "reply",
      ],
      counts: [
        [0, 1, 0],
        [1, 0, 0],
      ],
    },
    {
      name: "both_message_types",
      settings: { progressReplies: true },
      rows: [
        "parent",
        ["thinking", "progress", "call", "orphan", "child", "notification"],
        "reply",
      ],
      counts: [[1, 1, 3]],
    },
    {
      name: "only_progress_replies",
      settings: { progressReplies: true, subagentMessages: false },
      rows: [
        "parent",
        ["thinking", "progress", "call", "orphan"],
        "child",
        "notification",
        "reply",
      ],
      counts: [[1, 1, 1]],
    },
  ] as const
  const items = [
    parent,
    thinking,
    progress,
    call,
    orphan,
    child,
    notification,
    reply,
  ]
  const pageSeams = new Set<string>()
  const previous = { rows: getMessageRows(items, pageSeams), pageSeams }
  for (const { name, settings, rows, counts } of cases) {
    const aggregation = { ...defaultProcessAggregation, ...settings }
    const [turn] = getMessageRows(items, pageSeams, previous, aggregation)
    assert.equal(turn.kind, "turn")
    assert.deepEqual(
      turn.rows.map((row) =>
        row.kind === "group"
          ? row.rows.map(({ view }) => view.key)
          : row.view.key
      ),
      rows,
      name
    )
    assert.deepEqual(
      turn.rows
        .filter((row) => row.kind === "group")
        .map((row) => {
          assert.equal(row.groupKind, "process")
          const { toolCount, reasoningCount, agentMessageCount } =
            getProcessFacts(row.rows, false, false)
          return [toolCount, reasoningCount, agentMessageCount]
        }),
      counts,
      name
    )
  }
})

test("getMessageRows groups a streaming reply only after another step and only when enabled", () => {
  const progress = view("progress", "t", "message")
  progress.item.model_call_id = "step-1"
  progress.isStreaming = true
  const newerReply = view("newer", "t", "message")
  newerReply.item.model_call_id = "step-2"
  const pageSeams = new Set<string>()
  for (const progressReplies of [false, true]) {
    const aggregation = { ...defaultProcessAggregation, progressReplies }
    const rows = getMessageRows([progress], pageSeams, undefined, aggregation)
    assert.equal(rows[0].kind, "turn")
    assert.equal(rows[0].rows[0].kind, "item")
    for (const [later, sameTurn] of [
      [view("tool", "t", "tool_call", "c"), true],
      [view("thinking", "t", "reasoning"), true],
      [newerReply, true],
      [view("other-turn", "other", "reasoning"), false],
    ] as const) {
      const [turn] = getMessageRows(
        [progress, later],
        pageSeams,
        { rows, pageSeams, aggregation },
        aggregation
      )
      assert.equal(turn.kind, "turn")
      assert.equal(
        turn.rows[0].kind,
        progressReplies && sameTurn ? "group" : "item",
        later.key
      )
    }
  }
})

test("getMessageRows hides only terminal encrypted empty reasoning following a reply in the same call", async (t) => {
  const reply = view("reply", "t", "message")
  reply.item.model_call_id = "call1"
  const user = view("user", "t", "message")
  user.item.model_call_id = "call1"
  user.item.message = {
    from: { kind: "user", id: "user" },
    to: null,
    content: [],
  }
  const tool = view("tool", "t", "tool_call", "tool1")
  tool.item.model_call_id = "call1"
  const thinking = view("thinking", "t", "reasoning")
  thinking.item.model_call_id = "call1"
  thinking.item.reasoning = { encrypted: "opaque", status: "completed" }
  const withReasoning = (
    reasoning: Partial<NonNullable<Item["reasoning"]>>
  ) => ({
    ...thinking,
    item: {
      ...thinking.item,
      reasoning: { ...thinking.item.reasoning!, ...reasoning },
    },
  })
  const plain = withReasoning({ encrypted: undefined })
  const otherCall = {
    ...thinking,
    item: { ...thinking.item, model_call_id: "call2" },
  }
  const missingCall = {
    ...thinking,
    item: { ...thinking.item, model_call_id: "" },
  }
  const otherTurn = {
    ...thinking,
    turnID: "other",
    item: { ...thinking.item, turn_id: "other" },
  }
  const unfinished = withReasoning({
    status: "" as NonNullable<Item["reasoning"]>["status"],
  })
  const fork = view("fork", "", "session_fork")
  const pageSeams = new Set<string>()

  for (const progressReplies of [false, true]) {
    const aggregation = { ...defaultProcessAggregation, progressReplies }
    for (const [name, items, reasoningCount, replyGrouped] of [
      ["前置加密空思考", [thinking, tool, reply], 1, false],
      ["前置未加密空思考", [plain, tool, reply], 1, false],
      ["尾随加密空思考", [tool, reply, thinking], 0, false],
      ["非相邻的尾随加密空思考", [reply, tool, thinking], 0, true],
      ["尾随未加密空思考", [reply, plain], 1, true],
      [
        "尾随空白加密字段",
        [reply, withReasoning({ encrypted: " \n" })],
        1,
        true,
      ],
      [
        "尾随纯空白思考",
        [reply, withReasoning({ summary: [" ", "\n"], content: ["\t", " "] })],
        0,
        false,
      ],
      [
        "尾随非空摘要",
        [reply, withReasoning({ summary: [" ", "摘要"], content: ["\n"] })],
        1,
        true,
      ],
      [
        "尾随非空正文",
        [reply, withReasoning({ summary: ["\n"], content: [" ", "正文"] })],
        1,
        true,
      ],
      ["不同调用的前置思考", [reply, tool, otherCall], 1, true],
      ["没有调用标识", [reply, missingCall], 1, true],
      ["不同轮次的思考", [reply, otherTurn], 1, false],
      ["用户消息不是助手回复", [user, thinking], 1, false],
      [
        "没有推理对象",
        [
          reply,
          { ...thinking, item: { ...thinking.item, reasoning: undefined } },
        ],
        1,
        true,
      ],
      ["没有终态", [reply, unfinished], 1, true],
      ["仍有流式标志", [reply, { ...thinking, isStreaming: true }], 1, true],
      [
        "已中断也是终态",
        [reply, withReasoning({ status: "interrupted" })],
        0,
        false,
      ],
    ] as const) {
      await t.test(`${name}（${progressReplies}）`, () => {
        const rows = getMessageRows(
          [...items],
          pageSeams,
          undefined,
          aggregation
        )
        const turns = rows.filter((row) => row.kind === "turn")
        assert.deepEqual(
          turns.flatMap((turn) => turn.items),
          items
        )
        const groups = turns
          .flatMap((turn) => turn.rows)
          .filter((row) => row.kind === "group")
        assert.equal(
          groups.reduce(
            (count, group) =>
              count + getProcessFacts(group.rows, false, false).reasoningCount,
            0
          ),
          reasoningCount
        )
        assert.equal(
          groups.some((group) => group.rows.some((row) => row.view === reply)),
          progressReplies && replyGrouped
        )
        const visible = turns.flatMap((turn) =>
          turn.rows.flatMap((row) =>
            row.kind === "item"
              ? [row.view]
              : row.rows.map((member) => member.view)
          )
        )
        assert.deepEqual(
          visible,
          reasoningCount
            ? items
            : items.filter(({ item }) => item.kind !== "reasoning")
        )
      })
    }
    for (const [name, initial, updated] of [
      [
        "流式结束",
        [reply, { ...unfinished, isStreaming: true }],
        [reply, thinking],
      ],
      ["分页补入前序回复", [thinking], [reply, thinking]],
      ["前序轮次分段补入回复", [user, fork, thinking], [reply, fork, thinking]],
    ] as const) {
      await t.test(`${name}使已缓存的空思考消失（${progressReplies}）`, () => {
        const rows = getMessageRows(
          [...initial],
          pageSeams,
          undefined,
          aggregation
        )
        const lastTurn = rows.at(-1)!
        assert.equal(lastTurn.kind, "turn")
        assert.ok(
          lastTurn.rows.some(
            (row) =>
              row.kind === "group" &&
              row.rows.some(({ view }) => view.key === thinking.key)
          )
        )
        const next = getMessageRows(
          [...updated],
          pageSeams,
          { rows, pageSeams, aggregation },
          aggregation
        )
        const turn = next.at(-1)!
        assert.equal(turn.kind, "turn")
        assert.notStrictEqual(turn, lastTurn)
        assert.ok(turn.items.includes(thinking))
        assert.ok(
          turn.rows.every((row) => row.kind === "item" && row.view !== thinking)
        )
      })
    }
  }
})

test("remote history marks only visible-page trailing entries with encryption intact", () => {
  const reply = {
    ...view("reply", "t", "message").item,
    model_call_id: "call1",
  }
  const encrypted = {
    ...view("thinking", "t", "reasoning").item,
    model_call_id: "call1",
    reasoning: { encrypted: "opaque", status: "completed" },
  } satisfies Item
  const redacted = {
    ...encrypted,
    id: "redacted",
    reasoning: { status: "completed" },
  } satisfies Item
  for (const [items, want] of [
    [[reply, null, encrypted, redacted], [2]],
    [[encrypted, reply, redacted], []],
    [[encrypted, redacted], []],
  ] as const) {
    const page: LoggedItem[] = items.map((item, index) => ({
      ordinal: index + 1,
      item,
    }))
    assert.deepEqual([...getTrailingEncryptedReasoningIndices(page)], want)
  }
})

test("getMessageRows reuses unchanged rows and invalidates changed members and page seams", () => {
  const fork = view("fork", "", "session_fork")
  const history = view("history", "history", "message")
  const reasoning = view("reasoning", "t1", "reasoning")
  const call = view("call", "t1", "tool_call", "c1")
  const reply = view("reply", "t1", "message")
  reply.item.message = {
    from: { kind: "user", id: "user" },
    to: null,
    content: [],
  }
  const tail = view("tail", "t1", "reasoning")
  const result = view("result", "t1", "tool_result", "c1")
  const error = view("error", "errors", "model_error")
  const laterError = {
    ...view("later-error", "errors", "model_error"),
    ordinal: 2,
  }
  const initial = [fork, history, reasoning, call, reply, tail]
  const stableHistory = [
    "item:fork",
    "turn:history:0",
    "turn:history:0:items",
    "turn:history:0:rows",
  ]
  const cases: {
    name: string
    before: ViewItem[]
    after: ViewItem[]
    beforeSeams?: Set<string>
    afterSeams?: Set<string>
    same: string[]
    changed: string[]
  }[] = [
    {
      name: "identical_members_reuse_all_arrays",
      before: initial,
      after: [...initial],
      same: [
        "rows",
        ...stableHistory,
        "turn:t1:0",
        "turn:t1:0:items",
        "turn:t1:0:rows",
        "group:reasoning",
        "group:reasoning:rows",
      ],
      changed: [],
    },
    {
      name: "delta_only_changes_tail_and_its_turn",
      before: initial,
      after: [
        ...initial.slice(0, -1),
        {
          ...tail,
          isStreaming: true,
          item: {
            ...tail.item,
            reasoning: { status: "completed", summary: ["delta"], content: [] },
          },
        },
      ],
      same: [
        ...stableHistory,
        "group:reasoning",
        "group:reasoning:rows",
        "item:reasoning",
        "item:call",
        "item:reply",
      ],
      changed: [
        "rows",
        "turn:t1:0",
        "turn:t1:0:items",
        "turn:t1:0:rows",
        "group:tail",
        "group:tail:rows",
        "item:tail",
      ],
    },
    {
      name: "result_arrival_replaces_call_row_without_changing_call_view",
      before: initial,
      after: [...initial, result],
      same: [...stableHistory, "item:reasoning", "item:reply", "group:tail"],
      changed: [
        "turn:t1:0",
        "group:reasoning",
        "group:reasoning:rows",
        "item:call",
      ],
    },
    {
      name: "result_update_replaces_pair_without_changing_call_view",
      before: [...initial, result],
      after: [
        ...initial,
        {
          ...result,
          item: {
            ...result.item,
            tool_result: { call_id: "c1", content: "updated" },
          },
        },
      ],
      same: [...stableHistory, "item:reasoning", "item:reply", "group:tail"],
      changed: ["turn:t1:0", "group:reasoning", "item:call"],
    },
    {
      name: "prepend_another_turn_keeps_all_loaded_turns",
      before: initial,
      after: [view("older", "older", "message"), ...initial],
      afterSeams: new Set(["fork"]),
      same: [
        ...stableHistory,
        "turn:t1:0",
        "turn:t1:0:items",
        "turn:t1:0:rows",
      ],
      changed: ["rows"],
    },
    {
      name: "prepend_same_turn_preserves_existing_group_at_seam",
      before: [reasoning, call, reply, tail],
      after: [view("older", "t1", "reasoning"), reasoning, call, reply, tail],
      afterSeams: new Set(["reasoning"]),
      same: [
        "group:reasoning",
        "group:reasoning:rows",
        "item:call",
        "item:reply",
        "group:tail",
      ],
      changed: ["turn:t1:0", "turn:t1:0:items", "turn:t1:0:rows"],
    },
    {
      name: "introducing_error_seam_splits_existing_group",
      before: [error, laterError],
      after: [error, laterError],
      afterSeams: new Set(["later-error"]),
      same: ["turn:errors:0:items", "item:error", "item:later-error"],
      changed: ["turn:errors:0", "group:error", "group:error:rows"],
    },
    {
      name: "removing_error_seam_merges_existing_groups",
      before: [error, laterError],
      after: [error, laterError],
      beforeSeams: new Set(["later-error"]),
      same: ["turn:errors:0:items", "item:error", "item:later-error"],
      changed: ["turn:errors:0", "group:error"],
    },
    {
      name: "interrupted_call_changes_only_its_group",
      before: initial,
      after: [
        fork,
        history,
        reasoning,
        {
          ...call,
          item: {
            ...call.item,
            tool_call: { ...call.item.tool_call!, status: "interrupted" },
          },
        },
        reply,
        tail,
      ],
      same: [...stableHistory, "item:reasoning", "item:reply", "group:tail"],
      changed: ["turn:t1:0", "group:reasoning", "item:call"],
    },
    {
      name: "no_turn_item_keeps_unrelated_turns",
      before: initial,
      after: [{ ...fork, item: { ...fork.item } }, ...initial.slice(1)],
      same: ["turn:history:0", "turn:t1:0"],
      changed: ["rows", "item:fork"],
    },
    {
      name: "interleaved_turn_segments_retain_original_keys",
      before: [reasoning, history, tail],
      after: [reasoning, history, { ...tail, isStreaming: true }],
      same: ["turn:t1:0", "turn:history:0"],
      changed: ["turn:t1:1", "item:tail"],
    },
    {
      name: "history_call_pairs_previously_orphan_result",
      before: [history, result],
      after: [call, history, result],
      same: ["turn:history:0"],
      changed: ["turn:t1:0"],
    },
  ]
  for (const {
    name,
    before,
    after,
    beforeSeams = new Set<string>(),
    afterSeams = new Set<string>(),
    same,
    changed,
  } of cases) {
    const previous = getMessageRows(before, beforeSeams)
    const beforeReferences = getRowReferences(previous)
    const next = getMessageRows(after, afterSeams, {
      rows: previous,
      pageSeams: beforeSeams,
    })
    assert.deepEqual(next, getMessageRows(after, afterSeams), name)
    assert.deepEqual(
      previous,
      getMessageRows(before, beforeSeams),
      name + ": previous rows stay unchanged"
    )
    const afterReferences = getRowReferences(next)
    for (const key of same) {
      assert.ok(
        beforeReferences.has(key) && afterReferences.has(key),
        name + ": " + key
      )
      assert.equal(
        afterReferences.get(key),
        beforeReferences.get(key),
        name + ": " + key
      )
    }
    for (const key of changed) {
      assert.ok(
        beforeReferences.has(key) && afterReferences.has(key),
        name + ": " + key
      )
      assert.notEqual(
        afterReferences.get(key),
        beforeReferences.get(key),
        name + ": " + key
      )
    }
  }
})

function getRowReferences(rows: MessageRow[]): Map<string, object> {
  const references = new Map<string, object>([["rows", rows]])
  for (const row of rows) {
    if (row.kind === "item") references.set("item:" + row.view.key, row)
    else {
      references.set("turn:" + row.key, row)
      references.set("turn:" + row.key + ":items", row.items)
      references.set("turn:" + row.key + ":rows", row.rows)
      for (const content of row.rows) {
        if (content.kind === "item")
          references.set("item:" + content.view.key, content)
        else {
          references.set("group:" + content.key, content)
          references.set("group:" + content.key + ":rows", content.rows)
          for (const member of content.rows)
            references.set("item:" + member.view.key, member)
        }
      }
    }
  }
  return references
}

test("getReplyKeysToCopy selects the last text of each turn without requiring full history", () => {
  const first: ViewItem = {
    ...view("first", "t1", "message"),
    ordinal: 4290,
    item: {
      id: "first",
      turn_id: "t1",
      kind: "message",
      model_call_id: "reply-call",
      message: {
        from: { kind: "agent", id: "s" },
        to: null,
        content: [{ kind: "text", text: { text: "first reply" } }],
      },
    },
  }
  const last: ViewItem = {
    ...first,
    key: "last",
    ordinal: 4291,
    turnID: "t2",
    item: { ...first.item, id: "last", turn_id: "t2" },
  }
  const cases: {
    name: string
    items: ViewItem[]
    want: Record<string, string>
  }[] = [
    { name: "empty_history", items: [], want: {} },
    { name: "latest_page_only", items: [last], want: { t2: "last" } },
    {
      name: "one_copy_per_turn",
      items: [first, last],
      want: { t1: "first", t2: "last" },
    },
    {
      name: "earlier_gap_does_not_block_copy",
      items: [{ ...first, ordinal: 20 }, last],
      want: { t1: "first", t2: "last" },
    },
    {
      name: "new_reply_still_streaming",
      items: [first, { ...last, isStreaming: true }],
      want: { t1: "first" },
    },
    {
      name: "new_reply_not_saved",
      items: [first, { ...last, ordinal: undefined }],
      want: { t1: "first" },
    },
    {
      name: "later_tool_does_not_replace_reply",
      items: [last, view("tool", "t1", "tool_call", "call")],
      want: { t2: "last" },
    },
    {
      name: "user_is_not_a_model_reply",
      want: {},
      items: [
        {
          ...last,
          item: {
            ...last.item,
            message: {
              ...last.item.message!,
              from: { kind: "user", id: "user" },
            },
          },
        },
      ],
    },
    ...["", "  "].map((text) => ({
      name: `empty_last_reply_${JSON.stringify(text)}`,
      want: { t1: "first" },
      items: [
        first,
        {
          ...last,
          item: {
            ...last.item,
            message: {
              ...last.item.message!,
              content: [{ kind: "text" as const, text: { text } }],
            },
          },
        },
      ],
    })),
    {
      name: "same_turn_across_segments_only_last_text",
      items: [first, last, { ...first, key: "later", ordinal: 4292 }],
      want: { t1: "later", t2: "last" },
    },
    {
      name: "same_turn_streaming_text_hides_only_its_copy",
      items: [first, last, { ...first, key: "later", isStreaming: true }],
      want: { t2: "last" },
    },
    {
      name: "trailing_image_keeps_previous_text",
      items: [
        first,
        {
          ...first,
          key: "image",
          item: {
            ...first.item,
            message: {
              ...first.item.message!,
              content: [
                {
                  kind: "image",
                  image: { data_url: "data:image/png;base64,abc" },
                },
              ],
            },
          },
        },
      ],
      want: { t1: "first" },
    },
  ]
  for (const { name, items, want } of cases)
    assert.deepEqual(Object.fromEntries(getReplyKeysToCopy(items)), want, name)
})

test("model errors group only across adjacent records in one loaded turn segment", () => {
  const error = (key: string, ordinal: number, turnID = "t1"): ViewItem => ({
    ...view(key, turnID, "model_error"),
    ordinal,
    item: {
      id: key,
      turn_id: turnID,
      kind: "model_error",
      model_error: { code: key, message: "failure " + key },
    },
  })
  const first = error("first", 2)
  const second = error("second", 3)
  const call = view("call", "t1", "tool_call", "c")
  const pairedResult = view("result", "t1", "tool_result", "c")
  const cases = [
    {
      name: "different_errors_remain_members",
      items: [first, second],
      want: [["first", "second"]],
    },
    {
      name: "ordinary_item_breaks_group",
      items: [first, view("notice", "t1", "model_change"), second],
      want: [["first"], ["second"]],
    },
    {
      name: "paired_result_still_breaks_raw_adjacency",
      items: [call, first, pairedResult, second],
      want: [["first"], ["second"]],
    },
    {
      name: "turns_are_separate",
      items: [first, error("other", 3, "t2")],
      want: [["first"], ["other"]],
    },
    {
      name: "missing_history_breaks_group",
      items: [first, error("later", 4)],
      want: [["first"], ["later"]],
    },
    {
      name: "loaded_page_seam_preserves_group_identity",
      items: [first, second],
      seams: new Set(["second"]),
      want: [["first"], ["second"]],
    },
    {
      name: "tools_and_errors_have_separate_groups",
      items: [call, first, second],
      want: [["first", "second"]],
    },
  ]
  for (const { name, items, seams, want } of cases) {
    const groups = getMessageRows(items, seams).flatMap((row) =>
      row.kind === "turn"
        ? row.rows.flatMap((content) =>
            content.kind === "group" && content.groupKind === "model_errors"
              ? [content]
              : []
          )
        : []
    )
    assert.deepEqual(
      groups.map((group) => group.rows.map((row) => row.view.key)),
      want,
      name
    )
    for (const group of groups) {
      assert.equal(group.key, group.rows[0].view.key, name)
      for (const row of group.rows)
        assert.equal(items.includes(row.view), true, name)
    }
  }
})

test("process facts separate group phase from the last actual action", () => {
  const call = (
    id: string,
    name: string,
    result?: ToolResult,
    status: ToolCall["status"] = "ready"
  ): ItemRow => ({
    kind: "item",
    view: {
      ...view(id, "t", "tool_call", id),
      item: {
        ...view(id, "t", "tool_call", id).item,
        tool_call: { call_id: id, name, arguments: "{}", status },
      },
    },
    toolResult: result
      ? {
          ...view(id + "-result", "t", "tool_result", id),
          item: {
            ...view(id + "-result", "t", "tool_result", id).item,
            tool_result: result,
          },
        }
      : undefined,
  })
  const reasoning = (
    isStreaming: boolean,
    status: "completed" | "interrupted" = "completed"
  ): ItemRow => ({
    kind: "item",
    view: {
      ...view("reasoning", "t", "reasoning"),
      isStreaming,
      item: {
        ...view("reasoning", "t", "reasoning").item,
        reasoning: { status, summary: [], content: [] },
      },
    },
  })
  const succeeded = call("read", "read_file", {
    call_id: "read",
    content: "ok",
  })
  const running = call("run", "bash")
  const generating = call("generate", "mcp__server__search")
  generating.view.isStreaming = true
  delete generating.view.item.tool_call!.status
  const failed = call("failed", "bash", {
    call_id: "failed",
    content: { status: "exited", exit_code: 2, output: "" },
  })
  const interrupted = call("interrupted", "bash", undefined, "interrupted")
  const facts = (
    toolCount: number,
    state: ReturnType<typeof getProcessFacts>["state"],
    action?: ProcessAction,
    reasoningCount = 0,
    hasFailures = false,
    hasInterruptions = state === "interrupted"
  ): ReturnType<typeof getProcessFacts> => ({
    toolCount,
    reasoningCount,
    agentMessageCount: 0,
    state,
    action,
    hasFailures,
    hasInterruptions,
  })
  const cases: {
    name: string
    rows: ItemRow[]
    isTurnRunning: boolean
    isTailGroup: boolean
    expected: ReturnType<typeof getProcessFacts>
  }[] = [
    {
      name: "finished_old_group_does_not_follow_running_turn",
      rows: [reasoning(false), succeeded],
      isTurnRunning: true,
      isTailGroup: false,
      expected: facts(1, "succeeded", undefined, 1),
    },
    {
      name: "tail_group_waits_without_fabricating_an_action",
      rows: [succeeded],
      isTurnRunning: true,
      isTailGroup: true,
      expected: facts(1, "running"),
    },
    {
      name: "tail_group_stops_at_turn_end",
      rows: [succeeded],
      isTurnRunning: false,
      isTailGroup: true,
      expected: facts(1, "succeeded"),
    },
    {
      name: "old_running_tool_is_action_not_the_newer_success",
      rows: [running, succeeded],
      isTurnRunning: true,
      isTailGroup: false,
      expected: facts(2, "running", { view: running.view, phase: "running" }),
    },
    {
      name: "last_running_tool_wins",
      rows: [running, generating, succeeded],
      isTurnRunning: true,
      isTailGroup: true,
      expected: facts(3, "running", {
        view: generating.view,
        phase: "generating",
      }),
    },
    {
      name: "streaming_reasoning_is_actual_action_even_before_success",
      rows: [running, reasoning(true), succeeded],
      isTurnRunning: true,
      isTailGroup: false,
      expected: facts(
        2,
        "running",
        { view: reasoning(true).view, phase: "thinking" },
        1
      ),
    },
    {
      name: "later_running_tool_replaces_streaming_reasoning_action",
      rows: [reasoning(true), running],
      isTurnRunning: true,
      isTailGroup: false,
      expected: facts(
        1,
        "running",
        { view: running.view, phase: "running" },
        1
      ),
    },
    {
      name: "completed_reasoning_is_not_an_action",
      rows: [reasoning(false)],
      isTurnRunning: true,
      isTailGroup: false,
      expected: facts(0, "succeeded", undefined, 1),
    },
    {
      name: "tail_reasoning_waits_without_thinking_label",
      rows: [reasoning(false)],
      isTurnRunning: true,
      isTailGroup: true,
      expected: facts(0, "running", undefined, 1),
    },
    {
      name: "turn_end_removes_stale_streaming_action",
      rows: [reasoning(true), generating],
      isTurnRunning: false,
      isTailGroup: true,
      expected: facts(1, "interrupted", undefined, 1),
    },
    {
      name: "failure_keeps_running_while_another_tool_executes",
      rows: [failed, running],
      isTurnRunning: true,
      isTailGroup: false,
      expected: facts(
        2,
        "running",
        { view: running.view, phase: "running" },
        0,
        true
      ),
    },
    {
      name: "failed_tail_stays_running_while_waiting",
      rows: [failed, succeeded],
      isTurnRunning: true,
      isTailGroup: true,
      expected: facts(2, "running", undefined, 0, true),
    },
    {
      name: "finished_group_keeps_any_member_failure",
      rows: [failed, succeeded],
      isTurnRunning: true,
      isTailGroup: false,
      expected: facts(2, "failed", undefined, 0, true),
    },
    {
      name: "failure_precedes_interruption_when_stopped",
      rows: [interrupted, failed],
      isTurnRunning: false,
      isTailGroup: true,
      expected: facts(2, "failed", undefined, 0, true, true),
    },
    {
      name: "interrupted_member_sets_group_state",
      rows: [interrupted, succeeded],
      isTurnRunning: false,
      isTailGroup: false,
      expected: facts(2, "interrupted"),
    },
    {
      name: "reasoning_interruption_sets_group_state",
      rows: [reasoning(false, "interrupted")],
      isTurnRunning: false,
      isTailGroup: true,
      expected: facts(0, "interrupted", undefined, 1),
    },
    {
      name: "interrupted_streaming_reasoning_is_not_an_action",
      rows: [reasoning(true, "interrupted")],
      isTurnRunning: true,
      isTailGroup: false,
      expected: facts(0, "interrupted", undefined, 1),
    },
    {
      name: "each_reasoning_item_counts_once_despite_streaming_chunks",
      rows: [
        reasoning(false),
        {
          ...reasoning(true),
          view: {
            ...reasoning(true).view,
            key: "second-reasoning",
            item: {
              ...reasoning(true).view.item,
              id: "second-reasoning",
              reasoning: {
                status: "completed",
                summary: ["first", "second", "third"],
                content: [],
              },
            },
          },
        },
      ],
      isTurnRunning: false,
      isTailGroup: false,
      expected: facts(0, "succeeded", undefined, 2),
    },
    {
      name: "tool_error_sets_group_failure",
      rows: [
        call("error", "read_file", {
          call_id: "error",
          error: { code: "missing", message: "missing file" },
        }),
      ],
      isTurnRunning: false,
      isTailGroup: true,
      expected: facts(1, "failed", undefined, 0, true),
    },
    ...(["bash", "read_command_output", "stop_command"] as const).flatMap(
      (name) =>
        [
          { stop_reason: "stopped", state: "succeeded" as const },
          { stop_reason: "timed_out", state: "failed" as const },
        ].map(({ stop_reason, state }) => ({
          name: name + "_" + stop_reason,
          rows: [
            call("command", name, {
              call_id: "command",
              content: { status: "exited", exit_code: -1, stop_reason },
            }),
          ],
          isTurnRunning: false,
          isTailGroup: true,
          expected: facts(1, state, undefined, 0, state === "failed"),
        }))
    ),
    ...[true, false].map((isTurnRunning) => ({
      name: "orphan_failure_remains_visible_" + isTurnRunning,
      rows: [
        {
          kind: "item" as const,
          view: {
            ...view("orphan-error", "t", "tool_result", "orphan"),
            item: {
              ...view("orphan-error", "t", "tool_result", "orphan").item,
              tool_result: {
                call_id: "orphan",
                error: { code: "missing", message: "missing file" },
              },
            },
          },
        },
      ],
      isTurnRunning,
      isTailGroup: true,
      expected: facts(
        0,
        isTurnRunning ? "running" : "failed",
        undefined,
        0,
        true
      ),
    })),
    {
      name: "orphan_result_does_not_count_as_a_tool_call",
      rows: [
        { kind: "item", view: view("result", "t", "tool_result", "orphan") },
      ],
      isTurnRunning: false,
      isTailGroup: true,
      expected: facts(0, "succeeded"),
    },
  ]
  for (const { name, rows, isTurnRunning, isTailGroup, expected } of cases)
    assert.deepEqual(
      getProcessFacts(rows, isTurnRunning, isTailGroup),
      expected,
      name
    )
})

test("process action previews follow real phases and explicit arguments", async () => {
  const translation = createInstance()
  await translation.init({
    lng: "zh-CN",
    resources: { "zh-CN": { translation: zhCN }, en: { translation: en } },
    interpolation: { escapeValue: false },
  })
  const tool = (
    name: string,
    args: unknown,
    phase: ProcessAction["phase"] = "running"
  ): ProcessAction => ({
    phase,
    view: {
      ...view("call", "turn", "tool_call", "call"),
      item: {
        id: "call",
        turn_id: "turn",
        kind: "tool_call",
        tool_call: {
          call_id: "call",
          name,
          arguments: typeof args === "string" ? args : JSON.stringify(args),
        },
      },
    },
  })
  const thinking = (
    summary: string[],
    content: string[] = []
  ): ProcessAction => ({
    phase: "thinking",
    view: {
      ...view("reason", "turn", "reasoning"),
      item: {
        id: "reason",
        turn_id: "turn",
        kind: "reasoning",
        reasoning: { status: "completed", summary, content },
      },
    },
  })
  const cases: {
    name: string
    action?: ProcessAction
    options?: { recipientName?: string; agentName?: string }
    want: string | [string, string]
    language?: string
  }[] = [
    { name: "no_action", want: "" },
    {
      name: "reading",
      action: tool("read_file", { path: "/repo/www/src/lib/a.ts" }),
      want: "读取 .../src/lib/a.ts",
    },
    {
      name: "finding_files",
      action: tool("glob", { pattern: "**/*.go\nignored" }),
      want: "查找文件 **/*.go",
    },
    {
      name: "searching",
      action: tool("grep", { pattern: "func Target" }),
      want: "搜索 func Target",
    },
    {
      name: "preparing_read",
      action: tool("read_file", { path: "a.ts" }, "generating"),
      want: "准备读取 a.ts",
    },
    {
      name: "incomplete_json_has_no_preview",
      action: tool("read_file", '{"path":"partial', "generating"),
      want: "准备读取",
    },
    {
      name: "name_not_received",
      action: tool("", {}, "generating"),
      want: "准备工具调用中",
    },
    {
      name: "command",
      action: tool("bash", { command: "pnpm test\npnpm build" }),
      want: "执行 pnpm test",
    },
    ...(["generating", "running"] as const).map((phase) => ({
      name: "command_keeps_argument_spaces_" + phase,
      action: tool("bash", { command: 'printf "a  b"\nprintf "next"' }, phase),
      want: (phase === "generating" ? "准备" : "") + '执行 printf "a  b"',
    })),
    {
      name: "mcp_does_not_guess",
      action: tool("mcp__server__search", { query: "secret" }),
      want: "server/search",
    },
    {
      name: "openvaala_mcp_uses_localized_action_and_argument",
      action: tool("mcp__openvaala__search_skills", { query: "review" }),
      want: "搜索 Skill review",
    },
    {
      name: "openvaala_list_executors_describes_refresh",
      action: tool("openvaala/list_executors", { refresh_tools: true }),
      language: "en",
      want: "List executors Refresh tools",
    },
    {
      name: "third_party_tool_with_same_name_stays_generic",
      action: tool("mcp__other__search_skills", { query: "review" }),
      want: "other/search_skills",
    },
    {
      name: "glob_keeps_pattern_and_shortens_search_directory",
      action: tool("glob", {
        pattern: "**/*.tsx",
        path: "/home/coder/project/www/src",
      }),
      want: "查找文件 **/*.tsx .../project/www/src",
    },
    {
      name: "mcp_preparing",
      action: tool("mcp__server__search", { query: "secret" }, "generating"),
      want: "准备server/search",
    },
    {
      name: "unknown_does_not_guess",
      action: tool("other", { message: "secret" }),
      want: "other",
    },
    {
      name: "send_resolved_name",
      action: tool("send_message", {
        session_id: "s1",
        message: "检查测试\n详细描述",
      }),
      options: { recipientName: "aa" },
      want: "发送给 aa 检查测试",
    },
    {
      name: "send_id_fallback",
      action: tool("send_message", { session_id: "s1", message: "检查测试" }),
      want: "发送给 s1 检查测试",
    },
    {
      name: "preparing_send_does_not_name_recipient",
      action: tool("send_message", { session_id: "s1" }, "generating"),
      options: { recipientName: "aa" },
      want: "准备发送消息",
    },
    ...[
      {},
      { agent_name: "default", model: "local/default", task_name: "审查配置" },
    ].map((args) => ({
      name:
        "delegating_without_confirmed_arguments_" + Object.keys(args).length,
      action: tool("spawn_agent", args, "generating"),
      options: { agentName: "claude-code" },
      want: "正在委派",
    })),
    {
      name: "delegate_explicit_agent",
      action: tool("spawn_agent", { agent_name: "cc", task_name: "审查配置" }),
      options: { agentName: "default" },
      want: "委派给 cc 审查配置",
    },
    {
      name: "delegate_with_model_and_task",
      action: tool("spawn_agent", {
        agent_name: "cc",
        model: "local/default",
        task_name: "审查配置",
      }),
      want: ["委派给 cc local/default", "审查配置"],
    },
    {
      name: "delegate_inherited_agent",
      action: tool("spawn_agent", { message: "审查配置\n后续" }),
      options: { agentName: "default" },
      want: "委派给 default 审查配置",
    },
    {
      name: "delegate_without_known_agent",
      action: tool("spawn_agent", { task_name: "审查配置" }),
      want: "委派任务 审查配置",
    },
    {
      name: "summary_preferred",
      action: thinking(["first\n", "**检查配置**\n\n"], ["ignored"]),
      want: "思考中 检查配置",
    },
    {
      name: "body_fallback",
      action: thinking([], ["# Earlier\n", "- 查看 `src/config.ts`\n"]),
      want: "思考中 查看 src/config.ts",
    },
    {
      name: "empty_summary_falls_back",
      action: thinking(["  "], ["读取 [配置](file:///config.ts)"]),
      want: "思考中 读取 配置",
    },
    { name: "empty_thinking", action: thinking([]), want: "思考中" },
    {
      name: "streaming_partial_line",
      action: thinking(["准备\n检", "查"]),
      want: "思考中 检查",
    },
    {
      name: "english_prepare",
      action: tool("bash", { command: "pnpm test" }, "generating"),
      language: "en",
      want: "Preparing: Run pnpm test",
    },
    {
      name: "english_send",
      action: tool("send_message", { message: "check tests" }),
      options: { recipientName: "aa" },
      language: "en",
      want: "Send to aa check tests",
    },
  ]
  for (const { name, action, options, want, language } of cases) {
    await translation.changeLanguage(language ?? "zh-CN")
    assert.deepEqual(
      getProcessActionText(action, translation.t, options).map((group) =>
        group.map(summaryText).join(" ")
      ),
      Array.isArray(want) ? want : [want],
      name
    )
  }
})

function view(
  key: string,
  turnID: string,
  kind: Item["kind"],
  callID?: string
): ViewItem {
  const item: Item = { id: key, turn_id: turnID, kind }
  if (kind === "tool_call")
    item.tool_call = { call_id: callID!, name: "bash", arguments: "{}" }
  if (kind === "tool_result") item.tool_result = { call_id: callID }
  return { key, item, turnID, isStreaming: false, ordinal: 1 }
}

test("reasoning recovery has its own process group after the model error", () => {
  const error = view("error", "t1", "model_error")
  const marker = view("marker", "t1", "encrypted_reasoning_rejected")
  const thinking = view("thinking", "t1", "reasoning")
  const tool = view("tool", "t1", "tool_call", "call")
  for (const steps of [[], [thinking, tool]]) {
    const rows = getMessageRows([error, marker, ...steps])
    const turn = rows[0]
    assert.equal(turn.kind, "turn")
    if (turn.kind !== "turn") continue
    assert.deepEqual(
      turn.rows.map((row) =>
        row.kind === "group"
          ? [row.groupKind, ...row.rows.map((member) => member.view.key)]
          : [row.view.key]
      ),
      [
        ["model_errors", "error"],
        ["process", "marker", ...steps.map((item) => item.key)],
      ]
    )
  }
})

test("agent change only displays the old and new agent names", async (t) => {
  Object.assign(globalThis, { React: await import("react") })
  t.after(() => {
    Reflect.deleteProperty(globalThis, "React")
  })
  const { createElement } = await import("react")
  const { renderToStaticMarkup } = await import("react-dom/server")
  const { I18nextProvider } = await import("react-i18next")
  const i18n = createInstance()
  await i18n.init({
    lng: "zh-CN",
    resources: { "zh-CN": { translation: zhCN }, en: { translation: en } },
  })
  const entry = view("change", "t1", "agent_change")
  entry.item.agent_change = {
    previous_agent: "first",
    agent: "second",
    handoff_summary: "PRIVATE-HISTORY",
  }
  for (const [language, label] of [
    ["zh-CN", "Agent 从 first 换成 second"],
    ["en", "Agent switched from first to second"],
  ]) {
    await i18n.changeLanguage(language)
    const html = renderToStaticMarkup(
      createElement(
        I18nextProvider,
        { i18n },
        createElement(getItemRenderer(entry.item.kind), {
          view: entry,
          sync: null!,
        })
      )
    )
    assert.ok(html.includes(label))
    assert.ok(!html.includes("PRIVATE-HISTORY"))
  }
})

test("copy file shows size after the route and errors only in expanded details", async (t) => {
  Object.assign(globalThis, { React: await import("react") })
  t.after(() => Reflect.deleteProperty(globalThis, "React"))
  const { createElement } = await import("react")
  const { renderToStaticMarkup } = await import("react-dom/server")
  const { I18nextProvider } = await import("react-i18next")
  const { QueryClient } = await import("@tanstack/react-query")
  const { ConversationSync } = await import("./api/conversation-sync")
  const { ItemDisclosureContext } = await import("./item-renderers")
  const { ToolCallView } =
    await import("../components/conversation/tool-call-view")
  const i18n = createInstance()
  await i18n.init({ lng: "en", resources: { en: { translation: en } } })
  const value = {
    source_executor: "local",
    source_path: "/build/setup.exe",
    target_path: "Downloads/setup.exe",
    executor: "vaadesk",
  }
  const raw = JSON.stringify(value)
  const call = { call_id: "c1", name: "copy_file", arguments: raw }
  const reason = "fixture destination unavailable"
  const error = { code: "copy_failed", message: reason }
  const cases = [
    { name: "running before first progress", running: true },
    {
      name: "whole MB",
      running: true,
      progress: [117 * 1024 ** 2, 191 * 1024 ** 2],
      format: "117 / 191 MB",
    },
    {
      name: "fractional MB",
      running: true,
      progress: [3.2 * 1024 ** 2, 8 * 1024 ** 2],
      format: "3.2 / 8.0 MB",
    },
    {
      name: "fractional GB",
      running: true,
      progress: [1.2 * 1024 ** 3, 3.4 * 1024 ** 3],
      format: "1.2 / 3.4 GB",
    },
    {
      name: "success",
      content: { bytes: 8192 },
      size: true,
      progress: [4096, 8192],
    },
    { name: "no byte count" },
    { name: "failure collapsed", error, content: { bytes: 8192 } },
    { name: "failure expanded", error, open: true },
  ]
  const sync = new ConversationSync(
    { getServerID: () => "server" } as ConstructorParameters<
      typeof ConversationSync
    >[0],
    new QueryClient(),
    "conversation"
  )
  for (const {
    name,
    error,
    content,
    open = false,
    size = false,
    running = false,
    progress,
    format,
  } of cases) {
    sync.$toolProgress.set(
      progress
        ? {
            [call.call_id]: {
              call_id: call.call_id,
              stream: "file_copy",
              content: { bytes: progress[0], total: progress[1] },
            },
          }
        : {}
    )
    const html = renderToStaticMarkup(
      createElement(
        I18nextProvider,
        { i18n },
        createElement(
          ItemDisclosureContext,
          {
            value: { open, isChosen: open, onOpenChange: () => {} },
          },
          createElement(ToolCallView, {
            call,
            arguments: { ok: true, value },
            result: running
              ? undefined
              : {
                  call_id: call.call_id,
                  executor: "vaadesk",
                  error,
                  content,
                },
            viewKey: "copy",
            sync,
            isStreaming: false,
            isTurnRunning: running,
          })
        )
      )
    )
    const route = html.indexOf("local:setup.exe → vaadesk")
    const bytes = html.indexOf("8 kB")
    assert.ok(route >= 0, name)
    assert.equal(bytes >= 0, size, name)
    if (size) assert.ok(route < bytes, name)
    assert.equal(html.includes('aria-label="Failed"'), !!error, name)
    assert.equal(html.includes(reason), open, name)
    assert.equal(html.includes('role="progressbar"'), !!format, name)
    assert.equal(
      html.includes('aria-label="Running"'),
      running && !format,
      name
    )
    if (format) {
      assert.ok(html.includes(`aria-valuetext="${format}"`), name)
      assert.ok(html.includes(`aria-valuenow="${progress?.[0]}"`), name)
      assert.ok(html.includes(`aria-valuemax="${progress?.[1]}"`), name)
    }
  }
})
