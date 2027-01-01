import assert from "node:assert/strict"
import { test } from "node:test"
import type { Item } from "./api/protocol.gen"
import {
  buildTrajectory,
  trajectoryZoomBounds,
  formatTrajectoryDuration,
  layoutTrajectory,
  matchesTrajectoryRow,
  trajectoryFoldKeys,
  trajectoryListFollow,
  trajectoryRowRunning,
  projectTrajectoryLane,
  trajectoryLiveWidth,
  trajectoryPaintedDuration,
  trajectoryRangePixels,
  trajectoryRangePoint,
  trajectoryRowOverlaps,
  trajectorySpanColor,
  trajectoryToolTrackBox,
  trajectoryToolPaintOrder,
  hitTrajectoryTool,
  trajectoryWheel,
  visibleTrajectoryRows,
} from "./trajectory"

test("轨迹耗时保留短操作的精度", () => {
  for (const [ms, label] of [
    [0, "0ms"],
    [48, "48ms"],
    [999, "999ms"],
    [1000, "1.0s"],
    [1220, "1.2s"],
    [9980, "10.0s"],
    [10000, "10.0s"],
    [10500, "11s"],
    [13000, "13s"],
    [60000, "1m0s"],
    [110900, "1m50s"],
  ] as const) {
    assert.equal(formatTrajectoryDuration(ms), label)
  }
})

function fixture(items: Partial<Item>[]) {
  return items.map((item, i) => {
    const view = {
      key: String(i),
      turnID: "t",
      isStreaming: false,
      item: { id: String(i), turn_id: "t", kind: "message", ...item } as Item,
    }
    return view
  })
}

test("Token 按输入批次归属，估算和真实用量共用同一条轴", () => {
  for (const [input, two, compact, reported, expected, variant] of [
    [1200, false, false, true, [90]],
    [1200, true, false, true, [30, 60]],
    [1200, false, true, true, [1]],
    [900, false, false, true, [1]],
    [1200, false, false, false, [1]],
    [1200, false, false, true, [1], "model-change"],
    [1200, false, false, true, [90, undefined], "image"],
    [1200, true, false, false, [1, 2], "unlinked"],
  ] as const) {
    const usage = (
      id: string,
      through: string,
      input: number,
      output: number
    ) => ({
      model_call_id: id,
      input_through_item_id: through,
      usage: { input, output, reasoning: 10, cache_read: 0, cache_write: 0 },
    })
    const call = (id: string): Partial<Item> => ({
      kind: "tool_call",
      model_call_id: id === "d" && variant === "unlinked" ? undefined : "m1",
      tool_call: { call_id: id, name: "bash", arguments: "{}" },
    })
    const views = fixture([
      {
        message: {
          from: { kind: "user", id: "u" },
          to: null,
          content: [{ kind: "text", text: { text: "读取" } }],
        },
      },
      {
        ...call("c"),
        ...(reported ? { model_call_usage: usage("m1", "0", 1000, 110) } : {}),
      },
      ...(two ? [call("d")] : []),
      {
        kind: "tool_result",
        model_call_id: "m1",
        tool_result: { call_id: "c", content: "aaaa" },
      },
      ...(two
        ? [
            {
              kind: "tool_result" as const,
              model_call_id: "m1",
              tool_result: {
                call_id: "d",
                content: variant === "unlinked" ? "a" : "aaaaaaaa",
              },
            },
          ]
        : []),
      ...(compact
        ? [
            {
              kind: "context_summary" as const,
              context_summary: {
                text: "summary",
                covered_through_item_id: "0",
              },
            },
          ]
        : []),
      ...(variant === "model-change"
        ? [{ kind: "model_change" as const }]
        : []),
      ...(variant === "image"
        ? [
            {
              message: {
                from: { kind: "user" as const, id: "u" },
                to: null,
                content: [
                  {
                    kind: "image" as const,
                    image: { data_url: "data:image/png;base64," },
                  },
                ],
              },
            },
          ]
        : []),
    ])
    const answer = fixture([
      {
        model_call_id: "m2",
        message: {
          from: null,
          to: null,
          content: [{ kind: "text", text: { text: "abcdefgh" } }],
        },
      },
    ])[0]
    const draft = {
      ...answer,
      key: "answer",
      isStreaming: true,
      item: { ...answer.item, id: "answer" },
    }
    const active = buildTrajectory([...views, draft], {})
    assert.equal(active.requests.at(-1)?.tokens?.count, 2)
    const saved = {
      ...draft,
      isStreaming: false,
      item: {
        ...draft.item,
        ...(reported
          ? { model_call_usage: usage("m2", views.at(-1)!.key, input, 50) }
          : {}),
      },
    }
    const data = buildTrajectory([...views, saved], {})
    assert.equal(data.rows[0].tokens?.count, 2)
    assert.deepEqual(
      data.rows
        .filter(
          (row) =>
            row.view.item.tool_call || row.view.item.message?.content[0]?.image
        )
        .map((row) => row.tokens?.count),
      expected
    )
    assert.equal(data.requests.at(-1)?.tokens?.count, reported ? 50 : 2)
    const axis = layoutTrajectory(data, "token", 20)
    assert.equal(axis.spans.filter((s) => s.request).length, 2)
    assert.ok(
      axis.spans.every((span, i) => !i || span.x >= axis.spans[i - 1].right)
    )
    assert.equal(
      axis.spans.at(-1)!.right - axis.spans.at(-1)!.x,
      reported ? 50 : 3
    )
  }
})

test("轨迹用请求 ID 和调用 ID 合并记录，不把运行中当成已结束", () => {
  for (const [result, failed, end] of [
    [undefined, false, undefined],
    [{ code: "error", message: "boom" }, true, 200],
    [null, false, 200],
  ] as const) {
    const views = fixture([
      { kind: "agents_instruction", updated_at: 100 },
      { kind: "reasoning", updated_at: 120, model_call_id: "m" },
      {
        kind: "tool_call",
        updated_at: 140,
        model_call_id: "m",
        tool_call: {
          name: "bash",
          call_id: "c",
          arguments: "{}",
          status: "ready",
        },
      },
      {
        kind: "model_call_result",
        updated_at: 150,
        model_call_id: "m",
        model_call_usage: { model_call_id: "m", input_through_item_id: "0" },
      },
      ...(result === undefined
        ? []
        : [
            {
              kind: "tool_result" as const,
              updated_at: 200,
              tool_result: { call_id: "c", error: result ?? undefined },
            },
          ]),
    ])
    const data = buildTrajectory(views, {})
    assert.deepEqual(
      data.rows.map(({ type }) => type),
      ["Context", "Reasoning", "Tool"]
    )
    assert.deepEqual(
      data.requests.map(({ start, end, thinkingEnd, first }) => [
        start,
        end,
        thinkingEnd,
        first,
      ]),
      [[100, 140, 120, "1"]]
    )
    assert.equal(data.rows[2].end, end)
    assert.equal(data.rows[2].failed, failed)
  }
})

test("中断或工具失败不会把模型请求染红，模型报错才会", () => {
  for (const [notice, expected, toolCode, toolTone, failed] of [
    ["turn_interrupted", "assistant", "canceled", "tool", 0],
    ["model_error", "error", "timeout", "error", 2],
  ] as const) {
    const data = buildTrajectory(
      fixture([
        {
          kind: "tool_call",
          model_call_id: "m",
          updated_at: 100,
          tool_call: {
            name: "bash",
            call_id: "c",
            arguments: "{}",
            status: "ready",
          },
        },
        {
          kind: "tool_result",
          updated_at: 200,
          tool_result: {
            call_id: "c",
            error: { code: toolCode, message: "Fixture" },
          },
        },
        {
          kind: notice,
          updated_at: 210,
          ...(notice === "model_error" ? { model_call_id: "m" } : {}),
        },
      ]),
      {}
    )
    const axis = layoutTrajectory(data, "time", 1)
    assert.equal(trajectorySpanColor(axis.requestSpan.get("m")!), expected)
    assert.equal(trajectorySpanColor(axis.rowSpan.get("0")!), toolTone)
    assert.equal(data.turns[0].failed, failed)
    assert.equal(data.rows.at(-1)?.type, "Error")
    assert.equal(data.rows.at(-1)?.failed, true)
  }
})

test("工具列表只预览可读结果，搜索保留终端引用", () => {
  for (const [content, preview, query] of [
    ['[{"terminalId":"exec-fixture","type":"terminal"}]', "", "exec-fixture"],
    [
      [{ type: "content", content: { type: "text", text: "Read this" } }],
      "Read this",
      "read this",
    ],
    [{ output: "hello" }, "hello", "hello"],
    [
      "\u001b[31mreplay-\u001b[0mred\r\nnext line",
      "replay-red next line",
      "replay-red next line",
    ],
    ["\u001b[31m".repeat(110) + "tail", "tail", "tail"],
  ] as const) {
    const data = buildTrajectory(
      fixture([
        {
          kind: "tool_call",
          updated_at: 100,
          tool_call: {
            name: "bash",
            call_id: "bash",
            arguments: '{"command":"sleep 30"}',
          },
        },
        {
          kind: "tool_result",
          updated_at: 150,
          tool_result: { call_id: "bash", content },
        },
      ]),
      {}
    )
    assert.equal(data.rows[0].resultText, preview)
    assert.ok(matchesTrajectoryRow(data.rows[0], query))
    assert.ok(matchesTrajectoryRow(data.rows[0], "sleep 30"))
  }
})

test("时间轴压掉空档，搜索展开命中的折叠行", () => {
  const views = fixture([
    {
      kind: "hook_run",
      hook_run: {
        id: "h",
        handler: "check",
        event: "Stop",
        source_path: "",
        executor_id: "local",
        display_order: 1,
        status: "completed",
        started_at: 100,
        completed_at: 120,
      },
    },
    {
      kind: "tool_call",
      updated_at: 10000,
      tool_call: { name: "read_file", arguments: "{}", call_id: "c" },
    },
    { kind: "encrypted_reasoning_rejected", updated_at: 10020 },
    { kind: "turn_interrupted", updated_at: 10030 },
  ])
  const data = buildTrajectory(views, {})
  for (const duration of ["time", "equal"] as const) {
    const axis = layoutTrajectory(data, duration, 1)
    assert.ok(axis.width < 10100)
    assert.equal(axis.spans.length, 4)
  }
  assert.ok(data.rows.slice(2).every((row) => row.failed))
  for (const [notices, failed, last] of [
    [[views[3]], 0, "turn_interrupted"],
    [[views[2]], 1, "encrypted_reasoning_rejected"],
    [views.slice(2), 1, "turn_interrupted"],
  ] as const) {
    const turn = buildTrajectory([...views.slice(0, 2), ...notices], {})
    assert.equal(turn.turns[0].failed, failed)
    const [, folded] = visibleTrajectoryRows(
      turn,
      { turn: true, Reasoning: false, Tool: false },
      new Set(),
      ""
    )
    assert.equal(folded.kind, "turn")
    assert.equal(folded.failed, failed)
    assert.equal(folded.rows.at(-1)?.view.item.kind, last)
  }
  for (const [query, kinds, keys] of [
    ["", ["row", "fold", "row", "row"], ["0", "fold:1", "2", "3"]],
    ["read_file", ["row"], ["1"]],
    ["已中断", ["row"], ["3"]],
    ["正在重试", ["row"], ["2"]],
  ] as const) {
    const rows = visibleTrajectoryRows(
      data,
      { turn: false, Reasoning: false, Tool: true },
      new Set(),
      query,
      {
        turn_interrupted: "已中断",
        encrypted_reasoning_rejected: "已清理上游拒收的思考记录，正在重试",
      }
    )
    assert.deepEqual(
      rows.map(({ kind }) => kind),
      kinds
    )
    assert.deepEqual(
      rows.map(({ key }) => key),
      keys
    )
  }
  for (const [content, query] of [
    [
      [
        { kind: "text", text: { text: "普通正文" } },
        {
          kind: "reference",
          reference: {
            source: { kind: "reply" },
            comment: "忽略",
            excerpt: "忽略",
          },
        },
      ],
      "普通正文",
    ],
    [
      [
        {
          kind: "reference",
          reference: {
            source: { kind: "reply" },
            comment: "请核对这段",
            excerpt: "另一段",
          },
        },
      ],
      "请核对这段",
    ],
    [
      [
        {
          kind: "reference",
          reference: {
            source: { kind: "reply" },
            comment: "",
            excerpt: "引用正文",
          },
        },
      ],
      "引用正文",
    ],
    [
      [
        {
          kind: "file",
          file: {
            name: "notes.txt",
            path: "/notes.txt",
            mime: "text/plain",
            size: 8,
          },
        },
      ],
      "notes.txt",
    ],
    [
      [{ kind: "image", image: { data_url: "data:image/png;base64," } }],
      "图片",
    ],
  ] as const) {
    const user = buildTrajectory(
      fixture([
        {
          message: {
            from: { kind: "user", id: "user" },
            to: null,
            content: [...content],
          },
        },
      ]),
      {}
    )
    assert.equal(
      visibleTrajectoryRows(
        user,
        { turn: false, Reasoning: false, Tool: false },
        new Set(),
        query,
        { image: "图片" }
      ).length,
      1
    )
  }
})

test("补载调用后只显示配对的工具行", () => {
  const views = fixture([
    {
      kind: "tool_call",
      updated_at: 100,
      tool_call: { name: "bash", call_id: "c", arguments: "{}" },
    },
    { kind: "tool_result", updated_at: 200, tool_result: { call_id: "c" } },
  ])
  for (const [slice, keys, end] of [
    [views.slice(1), ["1"], undefined],
    [views, ["0"], 200],
  ] as const) {
    const { rows } = buildTrajectory(slice, {})
    assert.deepEqual(
      rows.map((row) => row.key),
      keys
    )
    assert.equal(rows[0].end, end)
  }
})

const requestFixture = () =>
  fixture([
    { kind: "agents_instruction", updated_at: 100 },
    {
      kind: "tool_call",
      model_call_id: "m",
      updated_at: 200,
      tool_call: { name: "bash", call_id: "c", arguments: "{}" },
    },
    { kind: "reasoning", model_call_id: "m", updated_at: 230 },
    { kind: "hook_run", model_call_id: "m", updated_at: 280 },
    {
      kind: "tool_result",
      model_call_id: "m",
      updated_at: 300,
      tool_result: { call_id: "c" },
    },
  ])

test("请求以最后一个模型输出结束，晚到的思考不会移动分界", () => {
  for (const [timed, reasoning, expected, content] of [
    [true, 0, 1 / 3, "both"],
    [true, 25, 0.25, "both"],
    [false, 0, 0.5, "both"],
    [false, 0, 1, "thinking"],
    [false, 0, 0, "answer"],
    [false, 25, 0.25, "both"],
  ] as const) {
    const views = fixture([
      {
        updated_at: timed ? 10000 : undefined,
        message: { from: { id: "u", kind: "user" }, to: null, content: [] },
      },
      {
        kind: "reasoning",
        model_call_id: "m",
        updated_at: timed ? 11000 : undefined,
      },
      {
        model_call_id: "m",
        updated_at: timed ? 13000 : undefined,
        message: { from: null, to: null, content: [] },
        model_call_usage: {
          model_call_id: "m",
          input_through_item_id: "0",
          usage: {
            input: 100,
            output: 100,
            reasoning,
            cache_read: 0,
            cache_write: 0,
          },
        },
      },
    ])
    const data = buildTrajectory(
      views.filter(
        ({ item }) =>
          item.model_call_id !== "m" ||
          content === "both" ||
          (item.kind === "reasoning") === (content === "thinking")
      ),
      {}
    )
    for (const mode of ["time", "token", "equal"] as const) {
      if (mode !== "token" && (timed || reasoning)) continue
      const span = layoutTrajectory(data, mode, 1).requestSpan.get("m")!
      assert.ok(
        Math.abs((span.split - span.x) / (span.right - span.x) - expected) <
          1e-8,
        `${mode}: ${content}`
      )
    }
  }
  for (const withHook of [true, false]) {
    const views = requestFixture().filter(
      (v) => withHook || v.item.kind !== "hook_run"
    )
    const [request] = buildTrajectory(views, {}).requests
    assert.equal(request.end, 200)
    assert.equal(request.thinkingEnd, undefined)
  }
  const [context, tool] = requestFixture()
  const previous = { ...tool, item: { ...tool.item, model_call_id: "done" } }
  const [thinking, answer, call] = fixture([
    { kind: "reasoning", model_call_id: "live", updated_at: 1200 },
    {
      kind: "message",
      model_call_id: "live",
      updated_at: 2400,
      message: { from: null, to: null, content: [] },
    },
    { ...tool.item, model_call_id: "live", updated_at: 3600 },
  ]).map((view, i) => ({ ...view, key: `live:${i}` }))
  let data: ReturnType<typeof buildTrajectory> | undefined
  let axis: ReturnType<typeof layoutTrajectory> | undefined
  let width = 0
  let completedWidth: number | undefined
  let split: number | undefined
  for (const [views, receivedAt, end, streaming] of [
    [[{ ...thinking, isStreaming: true }], 0, undefined, true],
    [[thinking], 1000, 1200, false],
    [[thinking, { ...answer, isStreaming: true }], 1100, 1200, true],
    [[thinking, { ...answer, isStreaming: true }], 1390, 1200, true],
    [[thinking, answer], 2200, 2400, false],
    [[thinking, answer, { ...call, isStreaming: true }], 2300, 2400, true],
    [[thinking, answer, call], 3400, 3600, false],
  ] as const) {
    data = buildTrajectory(
      [
        context,
        previous,
        ...views.map((view, i) => ({
          ...view,
          receivedAt:
            i === views.length - 1 ? receivedAt : i === 0 ? 1000 : 2200,
        })),
      ],
      {}
    )
    axis = layoutTrajectory(data, "time", 1, axis)
    const span = axis.requestSpan.get("live")!
    assert.equal(span.request?.end, end)
    assert.equal(span.request?.streaming, streaming)
    assert.ok(span.right - span.x >= width)
    width = span.right - span.x
    if (end !== undefined) {
      split ??= span.split
      assert.ok(Math.abs(span.split - split) < 1e-8)
    }
    const done = axis.requestSpan.get("done")!
    completedWidth ??= done.right - done.x
    assert.equal(done.right - done.x, completedWidth)
    if (streaming) {
      const lane = [done, span]
      const grown = projectTrajectoryLane(
        lane,
        1,
        axis.scale,
        receivedAt + 5000,
        2
      )
      assert.equal(grown[0], done)
      assert.ok(grown[1].right > span.right)
      if (end !== undefined) assert.equal(grown[1].split, span.split)
      for (const zoom of [1, 8]) {
        const resumed = layoutTrajectory(data, "time", zoom)
        const lane = [
          resumed.requestSpan.get("done")!,
          resumed.requestSpan.get("live")!,
        ]
        const first = projectTrajectoryLane(
          lane,
          1,
          resumed.scale,
          receivedAt + 5000,
          2
        )
        const after = projectTrajectoryLane(
          lane,
          1,
          resumed.scale,
          receivedAt + 65000,
          2
        )
        assert.equal(after[0], first[0])
        assert.ok(
          Math.abs(after[1].right - first[1].right - 60000 * resumed.scale) <=
            0.5
        )
      }
    }
  }
})

test("请求和首个工具各自有色块，盖住模型时匹配整个请求", () => {
  const mixed = fixture([
    { message: { from: { kind: "user", id: "u" }, to: null, content: [] } },
    { kind: "reasoning", model_call_id: "untimed" },
    {
      kind: "tool_call",
      model_call_id: "untimed",
      tool_call: { name: "read_file", call_id: "old", arguments: "{}" },
    },
    {
      kind: "tool_result",
      model_call_id: "untimed",
      tool_result: { call_id: "old" },
    },
    {
      message: { from: { kind: "user", id: "u" }, to: null, content: [] },
      updated_at: 10000,
    },
    { kind: "reasoning", model_call_id: "timed", updated_at: 20000 },
  ]).map((view, i) =>
    i < 4
      ? view
      : { ...view, turnID: "new", item: { ...view.item, turn_id: "new" } }
  )
  const mixedData = buildTrajectory(mixed, {})
  const mixedAxis = layoutTrajectory(mixedData, "time", 1)
  const uniform = layoutTrajectory(mixedData, "equal", 1)
  const old = mixedAxis.requestSpan.get("untimed")!
  const oldTool = mixedAxis.rowSpan.get("2")!
  const real = mixedAxis.requestSpan.get("timed")!
  assert.equal(
    old.right - old.x,
    uniform.requestSpan.get("untimed")!.right -
      uniform.requestSpan.get("untimed")!.x
  )
  assert.equal(oldTool.right - oldTool.x, 16)
  assert.ok(
    old.lane === 1 &&
      oldTool.lane === 2 &&
      old.x < oldTool.x &&
      oldTool.right < real.x
  )
  assert.equal(real.right - real.x, 140)
  assert.equal(mixedAxis.turns[0].start, undefined)
  assert.equal(mixedData.rows[2].end, undefined)
  const [user, reasoning, tool, result] = fixture([
    {
      updated_at: 10000,
      message: { from: { kind: "user", id: "u" }, to: null, content: [] },
    },
    { kind: "reasoning", model_call_id: "live" },
    {
      kind: "tool_call",
      model_call_id: "live",
      tool_call: { name: "read_file", call_id: "t", arguments: "{}" },
    },
    {
      kind: "tool_result",
      model_call_id: "live",
      updated_at: 20601,
      tool_result: { call_id: "t" },
    },
  ])
  const input = { ...user, receivedAt: 1000 }
  const started = { t: { status: "running", startedAt: 1000 } } as const
  for (const zoom of [1, 8]) {
    const waiting = layoutTrajectory(
      buildTrajectory([input], started),
      "time",
      zoom
    )
    const wait = waiting.spans.find((span) => span.waiting)!
    const rendered = projectTrajectoryLane([wait], 0, waiting.scale, 6000, 2)[0]
    assert.ok(rendered.right > wait.right)
    assert.equal(waiting.requestSpan.size, 0)
    const thinking = {
      ...reasoning,
      startedAt: 6000,
      receivedAt: 6000,
      isStreaming: true,
    }
    const thinkingAxis = layoutTrajectory(
      buildTrajectory([input, thinking], started),
      "time",
      zoom,
      waiting
    )
    const request = thinkingAxis.requestSpan.get("live")!
    assert.equal(request.x, wait.x)
    assert.equal(
      projectTrajectoryLane([request], 0, waiting.scale, 6000, 2)[0].right,
      rendered.right
    )
    const thought = {
      ...thinking,
      isStreaming: false,
      receivedAt: 6600,
      item: { ...reasoning.item, updated_at: 15600 },
    }
    const draft = {
      ...tool,
      startedAt: 6800,
      receivedAt: 6800,
      isStreaming: true,
    }
    const between = layoutTrajectory(
      buildTrajectory([input, thought], started),
      "time",
      zoom,
      thinkingAxis
    )
    assert.ok(between.spans.some((span) => span.waiting))
    const running = buildTrajectory([input, thought, draft], started)
    assert.equal(running.requestByID.get("live")?.streaming, false)
    assert.equal(running.rows.at(-1)?.liveSince, 6800)
    const toolAxis = layoutTrajectory(running, "time", zoom, between)
    const block = toolAxis.rowSpan.get(tool.key)!
    const model = toolAxis.requestSpan.get("live")!
    assert.deepEqual(
      toolAxis.spans.filter((span) => span.lane === 1),
      [model]
    )
    assert.equal(model.x, request.x)
    assert.equal(model.right, block.x)
    assert.equal(model.split, model.right)
    assert.equal(block.right - block.x, 3)
    const shown = projectTrajectoryLane([block], 0, waiting.scale, 11600, 2)[0]
    const shownDuration = trajectoryPaintedDuration(shown, waiting)!
    const completed = {
      ...draft,
      isStreaming: false,
      receivedAt: 11620,
      item: { ...tool.item, updated_at: 20600 },
    }
    const after = buildTrajectory(
      [input, thought, completed, { ...result, receivedAt: 11620 }],
      started,
      new Map([[tool.key, shownDuration]])
    )
    const finishedAxis = layoutTrajectory(after, "time", zoom, toolAxis)
    const rect = finishedAxis.rowSpan.get(tool.key)!
    const finishedModel = finishedAxis.requestSpan.get("live")!
    assert.equal(finishedModel.right, model.right)
    assert.equal(
      finishedAxis.spans.filter(
        (span) => span.lane === 1 && span.liveSince === undefined
      ).length,
      1
    )
    assert.equal(rect.x, block.x)
    assert.ok(Math.abs(rect.right - shown.right) <= 0.5)
    assert.ok(
      Math.abs(
        after.rows.at(-1)!.end! - after.rows.at(-1)!.start! - shownDuration
      ) < 0.001
    )
    assert.equal(
      after.waits.filter((span) => span.liveSince !== undefined).length,
      1
    )
    assert.equal(
      buildTrajectory([input, thought, completed, result], {
        t: { status: "completed" },
      }).waits.filter((span) => span.liveSince !== undefined).length,
      0
    )
  }
  const data = buildTrajectory(requestFixture(), {})
  for (const duration of ["time", "equal"] as const) {
    const axis = layoutTrajectory(data, duration, 4)
    const request = axis.spans.find((span) => span.request)!
    assert.notEqual(axis.rowSpan.get("1"), request)
    for (const row of data.rows.filter((row) => row.request === "m"))
      assert.ok(trajectoryRowOverlaps(row, axis, [request.x, request.x + 1]))
  }
})

test("Tool 按真实时间分条，超三条循环叠放，命中最上面的块", () => {
  for (const [agent, starts, saves, finishes, reply] of [
    [
      "Claude",
      [14854, 15355],
      [15354, 15768],
      [17800, 19800],
      [21869, 21882, 21937],
    ],
    [
      "Codex",
      [24138, 24139],
      [24138, 24139],
      [26059, 28056],
      [33088, 33248, 33284],
    ],
  ] as const) {
    const views = fixture([
      {
        updated_at: 1,
        message: { from: { kind: "user", id: "u" }, to: null, content: [] },
      },
      ...saves.map((updated_at, i) => ({
        kind: "tool_call" as const,
        updated_at,
        model_call_id: "tools",
        tool_call: {
          name: "bash",
          call_id: String(i),
          arguments: "{}",
          status: "ready" as const,
        },
      })),
      ...finishes.map((updated_at, i) => ({
        kind: "tool_result" as const,
        updated_at,
        model_call_id: "tools",
        tool_result: { call_id: String(agent === "Claude" ? 1 - i : i) },
      })),
      {
        updated_at: reply[1],
        model_call_id: "reply",
        message: { from: null, to: null, content: [] },
      },
    ]).map((view, i) => ({
      ...view,
      receivedAt: view.item.updated_at,
      startedAt: [undefined, ...starts, undefined, undefined, reply[0]][i],
    }))
    let last: ReturnType<typeof layoutTrajectory> | undefined
    let waitX: number | undefined
    let tools: readonly number[] | undefined
    for (const [count, streaming, completed] of [
      [1, false, false],
      [2, true, false],
      [3, false, false],
      [4, false, false],
      [5, false, false],
      [6, true, false],
      [6, false, false],
      [6, false, true],
    ] as const) {
      const data = buildTrajectory(
        views.slice(0, count).map((view, i) =>
          streaming && (i === 1 || i === 5)
            ? {
                ...view,
                isStreaming: true,
                receivedAt: view.startedAt,
                item: { ...view.item, updated_at: undefined },
              }
            : view
        ),
        { t: { status: completed ? "completed" : "running", startedAt: 0 } }
      )
      const axis = layoutTrajectory(data, "time", 1, last)
      if (count === 1) {
        const wait = axis.waits.get("0")!
        assert.equal(trajectorySpanColor(wait), "reasoning")
        assert.equal(axis.requestSpan.size, 0)
      } else {
        const span = axis.requestSpan.get("tools")!
        assert.ok(span, `${agent}: 首个工具到达时把等待变成请求`)
        assert.equal(trajectorySpanColor(span), "assistant")
        assert.equal(span.split, span.x)
        assert.equal(axis.rowSpan.get("1")!.x, span.right)
        tools ??= [last!.waits.get("0")!.x, span.right]
        assert.deepEqual([span.x, span.right], tools, agent)
      }
      assert.ok(!axis.waits.has("1"), `${agent}: 两个并行工具之间不补画等待`)
      if (count > 1 && count < 5)
        assert.ok(
          !data.waits.some((wait) => wait.liveSince !== undefined),
          agent
        )
      if (count === 5) waitX = axis.waits.get("4")!.x
      if (count === 6)
        assert.equal(axis.requestSpan.get("reply")!.x, waitX, agent)
      if (count === 6 && !streaming && !completed) {
        const tail = axis.waits.get("5")!
        assert.equal(
          trajectoryLiveWidth(tail, axis.scale, reply[2], 2),
          0,
          agent
        )
        assert.equal(
          trajectoryLiveWidth(tail, axis.scale, reply[1] + 215, 2),
          3,
          agent
        )
      }
      if (completed) assert.equal(axis.width, last!.width, agent)
      last = axis
    }
    const historical = layoutTrajectory(
      buildTrajectory(
        views.map(({ key, turnID, item, isStreaming }) => ({
          key,
          turnID,
          item,
          isStreaming,
        })),
        {}
      ),
      "time",
      1
    ).requestSpan.get("tools")!
    assert.equal(trajectorySpanColor(historical), "assistant")
    assert.equal(historical.split, historical.x)
  }
  const cases = [
    {
      intervals: [
        [0, 4000],
        [1000, 3000],
      ],
      tracks: [0, 1],
    },
    {
      intervals: [
        [0, 5000],
        [0, 4000],
        [0, 3000],
        [0, 2000],
        [0, 1000],
      ],
      tracks: [0, 1, 2, 0, 1],
      top: [3, 4, 2],
    },
    {
      intervals: Array.from({ length: 6 }, () => [0, 4000]),
      tracks: [0, 1, 2, 0, 1, 2],
      top: [3, 4, 5],
    },
    {
      intervals: [
        [0, 5000],
        [1000, 2000],
        [2000, 3000],
        [3000, 4000],
        [4000, 5000],
      ],
      tracks: [0, 1, 1, 1, 1],
    },
    {
      intervals: [
        [0, 3000],
        [1000, 4000],
      ],
      tracks: [0, 1],
    },
    {
      intervals: [
        [0, 5000],
        [1000, 4000],
        [2000, 3000],
        [2500, 2600],
      ],
      tracks: [0, 1, 2, 0],
      top: [3, 1, 2],
    },
    {
      intervals: [
        [0, 190],
        [2, 190],
        [3, 190],
        [5, 195],
      ],
      tracks: [0, 1, 2, 0],
      top: [3, 1, 2],
    },
  ]
  for (const { intervals, tracks, top } of cases) {
    const views = fixture(
      intervals.flatMap(([start, end], i) => [
        {
          kind: "tool_call",
          updated_at: 10000 + start,
          tool_call: {
            name: "bash",
            call_id: String(i),
            arguments: "{}",
            status: "ready",
          },
        },
        {
          kind: "tool_result",
          updated_at: 10000 + end,
          tool_result: { call_id: String(i) },
        },
      ])
    )
    const axisFor = (
      count: number,
      done: boolean,
      last?: ReturnType<typeof layoutTrajectory>
    ) =>
      layoutTrajectory(
        buildTrajectory(
          views.filter((_, i) => i < count * 2 && (done || i % 2 === 0)),
          { t: { status: done ? "completed" : "running" } }
        ),
        "time",
        1,
        last
      )
    const first = axisFor(1, false)
    const running = axisFor(intervals.length, false, first)
    const final = axisFor(intervals.length, true, running)
    const spans = intervals.map((_, i) => final.rowSpan.get(String(i * 2))!)
    assert.deepEqual(
      spans.map((s) => s.toolTrack),
      tracks
    )
    assert.equal(running.rowSpan.get("0")!.x, spans[0].x)
    const k = Math.max(...tracks) + 1
    for (const dpr of [1, 1.5, 2, 3]) {
      const boxes = tracks.map((track) => trajectoryToolTrackBox(track, k, dpr))
      const heights = boxes.map((b) => Math.round(b.height * dpr))
      assert.ok(Math.max(...heights) - Math.min(...heights) <= 1)
      assert.ok(
        boxes.every((b) => b.y >= 0 && b.y + b.height <= 10 + Number.EPSILON)
      )
    }
    for (const [i, span] of spans.entries()) {
      const [start, end] = intervals[i]
      assert.ok(Math.abs(span.x - spans[0].x - start * final.scale) < 0.0001)
      assert.ok(
        Math.abs(
          span.right - span.x - Math.max(3, (end - start) * final.scale)
        ) < 0.0001
      )
    }
    if (top) {
      const x = Math.max(...spans.map((s) => s.x)) + 0.5
      for (const [track, i] of top.entries()) {
        const b = trajectoryToolTrackBox(track, k, 2)
        assert.equal(
          hitTrajectoryTool(spans, x, b.y + b.height / 2, 2),
          spans[i]
        )
      }
      assert.equal(
        spans
          .filter((s) => s.toolTrack === 0)
          .sort(trajectoryToolPaintOrder)
          .at(-1),
        spans[top[0]]
      )
    }
  }
})

test("框选端点在改变缩放和补载后仍指向相同步骤", () => {
  const original = requestFixture()
  const axis = layoutTrajectory(buildTrajectory(original, {}), "time", 1)
  const request = axis.spans.find((span) => span.request)!
  const range = [
    trajectoryRangePoint(axis, request.x, request),
    trajectoryRangePoint(axis, request.right, request),
  ] as const
  for (const zoom of [0.5, 4]) {
    const next = layoutTrajectory(
      buildTrajectory(
        [
          {
            ...original[0],
            key: "earlier",
            item: { ...original[0].item, updated_at: 20 },
          },
          ...original,
        ],
        {}
      ),
      "time",
      zoom
    )
    const span = next.spans.find((s) => s.request)!
    assert.deepEqual(trajectoryRangePixels(next, range), [span.x, span.right])
  }
})

test("一步定位同时打开所有包含目标的折叠层", () => {
  const data = buildTrajectory(requestFixture(), {})
  for (const [turn, Tool, expected] of [
    [true, true, ["turn:t", "fold:1"]],
    [false, true, ["fold:1"]],
    [true, false, ["turn:t"]],
  ] as const) {
    const folds = { turn, Tool, Reasoning: false }
    const expanded = trajectoryFoldKeys(data, folds, "1")
    assert.deepEqual(expanded, expected)
    assert.ok(
      visibleTrajectoryRows(data, folds, new Set(expanded), "").some(
        (entry) => entry.key === "1"
      )
    )
  }
  for (const offsets of [
    [
      0, 2, 4, 6, 12, 15, 17, 18, 21, 23, 26, 29, 31, 34, 36, 39, 42, 45, 48,
      51, 54, 62,
    ],
    [0, 4, 8, 12, 500, 504, 508, 512, 1600, 1604, 1800, 3000],
  ]) {
    const maximum = (offsets.length - 1) * 32 - 192
    const visible = 192
    const width = offsets.at(-1)! >= 800 ? 800 : 45
    const follow = trajectoryListFollow(offsets, 32, 0, maximum, visible, width)
    const values = Array.from({ length: maximum / 2 + 1 }, (_, i) =>
      follow(i * 2)
    )
    assert.equal(values[0], 0)
    assert.equal(values.at(-1), offsets.at(-1)! - width)
    assert.ok(values.every((x, i) => !i || x >= values[i - 1]))
    for (let y = maximum; y >= 0; y -= 2) assert.equal(follow(y), values[y / 2])
  }
  for (const [kind, isStreaming, turnStatus, expected] of [
    ["reasoning", true, "running", true],
    ["reasoning", true, "interrupted", false],
    ["message", true, "running", true],
    ["context_summary", true, "running", true],
    ["context_summary", false, "running", false],
  ] as const) {
    const view = {
      ...fixture([
        {
          kind,
          model_call_id: "m",
          message:
            kind === "message"
              ? { from: null, to: null, content: [] }
              : undefined,
        },
      ])[0],
      isStreaming,
    }
    const [row] = buildTrajectory([view], {}).rows
    assert.equal(trajectoryRowRunning(row, turnStatus), expected)
  }
})

test("初始比例、手动比例和 Duration 切换分别遵守显示上限", () => {
  const vertical = trajectoryWheel({ deltaX: 2, deltaY: -10, deltaMode: 0 }, 0)
  const horizontal = trajectoryWheel(
    { deltaX: -12, deltaY: 2, deltaMode: 0 },
    0
  )
  const zooming = trajectoryWheel(
    { deltaX: 1, deltaY: -10, deltaMode: 0, ctrlKey: true },
    0
  )
  const released = trajectoryWheel(
    { deltaX: 1, deltaY: -7, deltaMode: 0 },
    140,
    zooming
  )
  for (const [
    dx,
    dy,
    mode,
    ctrl,
    shift,
    time,
    prior,
    direction,
    delta,
    meta,
  ] of [
    [2, -10, 0, false, false, 0, undefined, "pan", -10],
    [-12, 2, 0, false, false, 0, undefined, "pan", -12],
    [14, 2, 0, false, false, 149, vertical, "pan", 2],
    [2, 14, 0, false, false, 149, horizontal, "pan", 2],
    [14, 2, 0, false, false, 151, vertical, "pan", 14],
    [100, 0, 0, false, true, 0, undefined, "pan", 100],
    [0, 100, 0, false, true, 0, undefined, "pan", 100],
    [0, 100, 0, false, false, 2, horizontal, "pan", 100],
    [0, -3, 1, false, false, 0, undefined, "pan", -48],
    [0, -1, 2, true, false, 0, undefined, "zoom", -100],
    [9, 2, 0, true, false, 0, undefined, "zoom", 2],
    [9, -2, 0, false, false, 0, horizontal, "zoom", -2, true],
    [9, -2, 0, false, false, 140, zooming, "zoom", 0],
    [8, -1, 0, false, false, 285, released, "zoom", 0],
    [8, -1, 0, false, false, 291, released, "pan", 8],
  ] as const) {
    const event = {
      deltaX: dx,
      deltaY: dy,
      deltaMode: mode,
      ctrlKey: ctrl,
      shiftKey: shift,
      metaKey: meta,
    }
    const actual = trajectoryWheel(event, time, prior)
    assert.deepEqual([actual.direction, actual.delta], [direction, delta])
  }
  for (const [name, shortest, width, duration, requested, expected] of [
    ["短而都是长块", 1000, 140, "time", undefined, 14],
    ["有毫秒工具", 5, 140, "time", undefined, 8],
    ["刚好一行", 1000, 14, "time", undefined, 14],
    ["已经超过一行", 1000, 10, "time", undefined, 14],
    ["手动最大 24px", 1000, 140, "time", 100, 24],
    ["手动最小铺满", 1000, 10, "time", 0.1, 140 / 15],
    ["切换到等宽", 1000, 30, "equal", undefined, 16],
    ["等宽缩小下限", 1000, 10, "equal", 0.1, 160 / 17],
  ] as const) {
    const data = buildTrajectory(
      fixture([
        {
          kind: "tool_call",
          updated_at: 100,
          tool_call: { name: "bash", call_id: "c", arguments: "{}" },
        },
        {
          kind: "tool_result",
          updated_at: 100 + shortest,
          tool_result: { call_id: "c" },
        },
      ]),
      {}
    )
    const { min, max } = trajectoryZoomBounds(
      data,
      duration,
      width,
      requested !== undefined
    )
    const zoom = Math.max(min, Math.min(max, requested ?? min))
    const { x, right } = layoutTrajectory(data, duration, zoom).spans[0]
    const want = expected
    assert.ok(
      Math.abs(right - x - want) < 1.02,
      `${name}: ${right - x} != ${want}`
    )
  }
  const mixed = buildTrajectory(
    fixture([
      {
        updated_at: 100,
        message: { from: { kind: "user", id: "u" }, to: null, content: [] },
      },
      {
        updated_at: 200,
        kind: "tool_call",
        tool_call: { name: "bash", call_id: "c", arguments: "{}" },
      },
      {
        updated_at: 2200,
        kind: "tool_result",
        tool_result: { call_id: "c", content: "a".repeat(640) },
      },
    ]),
    {}
  )
  for (const mode of ["time", "token", "equal"] as const) {
    const standard = layoutTrajectory(mixed, mode, 1)
    const { min } = trajectoryZoomBounds(mixed, mode, standard.width / 4, true)
    assert.equal(min, 0.25, mode)
    const overview = layoutTrajectory(mixed, mode, min)
    assert.equal(overview.width, standard.width / 4, mode)
    const wider = standard.width / 2
    const bounds = trajectoryZoomBounds(mixed, mode, wider, true)
    const resized = Math.max(bounds.min, Math.min(bounds.max, min))
    assert.equal(layoutTrajectory(mixed, mode, resized).width, wider, mode)
    assert.equal(Math.max(bounds.min, resized * 0.9), resized, mode)
    assert.ok(Math.min(bounds.max, resized * 1.1) > resized, mode)
    assert.deepEqual(
      overview.spans.map((s) => [s.x, s.split, s.right]),
      standard.spans.map((s) => [s.x / 4, s.split / 4, s.right / 4])
    )
    if (mode === "equal") {
      assert.equal(overview.spans[0].right - overview.spans[0].x, 4)
      assert.equal(overview.spans[1].x - overview.spans[0].right, 0.25)
    }
  }
  for (const [zoom, width, duration] of [
    [1, 3, undefined],
    [0.25, 0.75, undefined],
    [0.25, 2, 2 / 0.0035],
  ] as const) {
    const axis = layoutTrajectory(mixed, "time", zoom)
    const span = { ...axis.spans[0], x: 0, right: width }
    assert.equal(trajectoryPaintedDuration(span, axis), duration)
  }
})
