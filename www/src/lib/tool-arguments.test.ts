import { summaryText } from "./summary-text"
import assert from "node:assert/strict"
import { readFileSync } from "node:fs"
import { test } from "node:test"
import { createInstance } from "i18next"
import en from "../i18n/locales/en.json"
import zhCN from "../i18n/locales/zh-CN.json"
import {
  getCodeModeToolPreview,
  getArrayField,
  getToolFileSource,
  getToolFileLocation,
  getBooleanField,
  getFirstStringField,
  getNumberField,
  getPatchFileChanges,
  getReadFileText,
  getStringArrayField,
  getStringField,
  getToolArgumentPreview,
  normalizeToolName,
  unpackMCPToolContent,
  shortenToolPath,
  isCommandFailed,
  parseCommandResult,
  parseCommandState,
  parseToolArguments,
  parseAgentOptionGroups,
  parseSkillListResult,
  stripAnsi,
  type CommandState,
} from "./tool-arguments"

test("getCodeModeToolPreview summarizes complete and streaming arguments in both languages", async () => {
  const cases: { name: string; arguments: string; zh: string; en: string }[] =
    JSON.parse(
      readFileSync(
        new URL(
          "../../../pkg/executor/tools/testdata/code_mode_previews.json",
          import.meta.url
        ),
        "utf8"
      )
    )
  const i18n = createInstance()
  await i18n.init({
    lng: "en",
    resources: { en: { translation: en }, "zh-CN": { translation: zhCN } },
  })
  for (const { name, arguments: rawArguments, zh, en } of cases) {
    assert.equal(
      getCodeModeToolPreview(rawArguments, i18n.getFixedT("zh-CN")),
      zh,
      name
    )
    assert.equal(
      getCodeModeToolPreview(rawArguments, i18n.getFixedT("en")),
      en,
      name
    )
  }
})

test("parseToolArguments keeps unparsable text as raw", () => {
  const cases: {
    name: string
    text: string
    want: ReturnType<typeof parseToolArguments>
  }[] = [
    {
      name: "object",
      text: '{"command":"ls"}',
      want: { ok: true, value: { command: "ls" } },
    },
    {
      name: "incomplete_while_generating",
      text: '{"command":',
      want: { ok: false, raw: '{"command":' },
    },
    { name: "empty", text: "", want: { ok: false, raw: "" } },
    { name: "array", text: "[1,2]", want: { ok: true, value: [1, 2] } },
  ]
  for (const { name, text, want } of cases)
    assert.deepEqual(parseToolArguments(text), want, name)
})

test("getStringField reads only string fields of objects", () => {
  const cases: {
    name: string
    value: unknown
    field: string
    want: string | undefined
  }[] = [
    { name: "string", value: { path: "a.go" }, field: "path", want: "a.go" },
    { name: "number", value: { limit: 3 }, field: "limit", want: undefined },
    { name: "missing", value: {}, field: "path", want: undefined },
    { name: "array", value: ["a"], field: "0", want: undefined },
    { name: "null", value: null, field: "path", want: undefined },
  ]
  for (const { name, value, field, want } of cases)
    assert.equal(getStringField(value, field), want, name)
})

test("field readers fall back when Go sends null or other types", () => {
  const content = {
    added: ["a.txt", 3],
    updated: null,
    count: 2,
    label: "x",
  }
  const cases: { name: string; got: unknown; want: unknown }[] = [
    {
      name: "string_array_skips_others",
      got: getStringArrayField(content, "added"),
      want: ["a.txt"],
    },
    {
      name: "nil_slice_is_empty",
      got: getArrayField(content, "updated"),
      want: [],
    },
    { name: "missing_array", got: getArrayField(content, "deleted"), want: [] },
    { name: "array_of_null", got: getArrayField(null, "added"), want: [] },
    { name: "number", got: getNumberField(content, "count"), want: 2 },
    {
      name: "boolean_wrong_type",
      got: getBooleanField(content, "count"),
      want: undefined,
    },
    {
      name: "number_wrong_type",
      got: getNumberField(content, "label"),
      want: undefined,
    },
  ]
  for (const { name, got, want } of cases) assert.deepEqual(got, want, name)
})

test("getFirstStringField takes the first string in field order", () => {
  const cases: { name: string; value: unknown; want: string | undefined }[] = [
    { name: "first", value: { limit: 3, query: "a", path: "b" }, want: "a" },
    { name: "none", value: { limit: 3 }, want: undefined },
    { name: "not_object", value: "text", want: undefined },
  ]
  for (const { name, value, want } of cases)
    assert.equal(getFirstStringField(value), want, name)
})

test("shortenToolPath keeps two parent directories and the filename", () => {
  const cases = [
    { path: "config.ts", want: "config.ts" },
    { path: "src/lib/config.ts", want: "src/lib/config.ts" },
    { path: "./src/lib/config.ts", want: "./src/lib/config.ts" },
    { path: "/src/lib/config.ts", want: "/src/lib/config.ts" },
    { path: "~/src/lib/config.ts", want: "~/src/lib/config.ts" },
    {
      path: "/home/me/project/src/lib/config.ts",
      want: ".../src/lib/config.ts",
    },
    { path: "www/src/lib/config.ts", want: ".../src/lib/config.ts" },
    { path: "C:\\src\\lib\\config.ts", want: "C:\\src\\lib\\config.ts" },
    { path: "C:\\project\\src\\lib\\config.ts", want: ".../src/lib/config.ts" },
    {
      path: "\\\\server\\share\\src\\lib\\config.ts",
      want: ".../src/lib/config.ts",
    },
    { path: "", want: "" },
  ]
  for (const { path, want } of cases)
    assert.equal(shortenToolPath(path), want, path)
})

test("getToolArgumentPreview uses only meaningful built-in arguments", () => {
  const cases = [
    {
      name: "read_file",
      value: { path: "/repo/www/src/lib/a.ts", toolSummary: "Read file" },
      want: ".../src/lib/a.ts",
    },
    {
      name: "edit_file",
      value: {
        path: "/repo/www/src/lib/a.ts",
        edits: [{ old_text: "a", new_text: "b" }],
      },
      want: ".../src/lib/a.ts",
    },
    {
      name: "write_file",
      value: { content: "file body", path: "/repo/www/src/lib/a.ts" },
      want: ".../src/lib/a.ts",
    },
    {
      name: "bash",
      value: { command: "pnpm test\npnpm build" },
      want: "pnpm test",
    },
    ...[
      [
        "local",
        "/dist/setup.exe",
        "vaadesk",
        "/Downloads/setup.exe",
        "local:setup.exe → vaadesk",
      ],
      [
        "vaamini.local",
        "/dist/a.png",
        "local",
        "/data/b.png",
        "vaamini.local:a.png → local:b.png",
      ],
      ["local", "/one/a.txt", "local", "/two/b.txt", "local:a.txt → b.txt"],
      [
        "vaadesk",
        "C:\\dist\\a.png",
        "local",
        "/data/a.png",
        "vaadesk:a.png → local",
      ],
      [
        undefined,
        "/dist/a.png",
        "local",
        "D:\\data\\b.png",
        "dev:a.png → local:b.png",
      ],
    ].map(([source_executor, source_path, executor, target_path, want]) => ({
      name: "copy_file",
      value: { source_executor, source_path, executor, target_path },
      want,
    })),
    {
      name: "apply_patch",
      value: {
        patch:
          "*** Begin Patch\n*** Update File: repo/src/lib/a.ts\n*** Add File: repo/src/lib/b.ts\n",
      },
      want: ".../src/lib/a.ts, .../src/lib/b.ts",
    },
    {
      name: "spawn_agent",
      value: { task_name: "审查配置", message: "message" },
      want: "审查配置",
    },
    { name: "spawn_agent", value: { message: "first\nsecond" }, want: "first" },
    {
      name: "send_message",
      value: { message: "first\r\nsecond" },
      want: "first",
    },
    {
      name: "write_stdin",
      value: { command_id: "cmd1", chars: "y\n" },
      want: 'cmd1 ← "y\\n"',
    },
    {
      name: "glob",
      value: { pattern: "**/*.go\nignored", path: "src" },
      want: "**/*.go src",
    },
    {
      name: "grep",
      value: { pattern: "**/*.go\nignored", path: "src" },
      want: "**/*.go src",
    },
    ...["read_command_output", "stop_command"].map((name) => ({
      name,
      value: { command_id: "cmd1" },
      want: "cmd1",
    })),
    ...["interrupt_agent", "read_session_history"].map((name) => ({
      name,
      value: { session_id: "session1" },
      want: "session1",
    })),
    ...[
      "mcp__server__search",
      "unknown",
      "list_agents",
      "wait_agent",
      "list_commands",
    ].map((name) => ({ name, value: { query: "must not preview" }, want: "" })),
    { name: "read_file", value: { path: 123 }, want: "" },
    { name: "bash", value: undefined, want: "" },
    ...[
      "Run mcp_openvaala_list_agents",
      "list_executors",
      "wait_agent",
      "list_skills",
      "Run schedule",
      "Run update_steps",
    ].map((name) => ({
      name,
      value: { toolSummary: "First line\r\nSecond line" },
      want: "First line",
    })),
  ]
  for (const { name, value, want } of cases) {
    const original = structuredClone(value)
    assert.equal(
      getToolArgumentPreview(name, value, undefined, "dev")
        .map(summaryText)
        .join(" "),
      want,
      name
    )
    assert.deepEqual(value, original, name + " keeps raw parameters")
  }
})

test("getPatchFileChanges counts lines per file in patch order", () => {
  const cases: {
    name: string
    patch: string
    want: ReturnType<typeof getPatchFileChanges>
  }[] = [
    {
      name: "add_update_delete",
      patch: [
        "*** Begin Patch",
        "*** Add File: docs/new.md",
        "+# Title",
        "+body",
        "*** Update File: main.go",
        "@@ func main()",
        " package main",
        "-old()",
        "+first()",
        "+second()",
        "*** Delete File: old.txt",
        "*** End Patch",
      ].join("\n"),
      want: [
        { path: "docs/new.md", kind: "add", addedLines: 2, deletedLines: 0 },
        { path: "main.go", kind: "update", addedLines: 2, deletedLines: 1 },
        { path: "old.txt", kind: "delete", addedLines: 0, deletedLines: 0 },
      ],
    },
    {
      name: "still_generating",
      patch: "*** Begin Patch\n*** Update File: a.ts\n@@\n-x\n+y",
      want: [{ path: "a.ts", kind: "update", addedLines: 1, deletedLines: 1 }],
    },
    { name: "not_a_patch", patch: "hello", want: [] },
  ]
  for (const { name, patch, want } of cases)
    assert.deepEqual(getPatchFileChanges(patch), want, name)
})

test("getReadFileText removes the line number prefixes", () => {
  const cases: { name: string; content: string; want: string }[] = [
    {
      name: "numbered_lines",
      content: "1: package main\n2: \n3: 4: not a prefix\n",
      want: "package main\n\n4: not a prefix\n",
    },
    { name: "empty", content: "", want: "" },
    { name: "from_offset", content: "120: }", want: "}" },
  ]
  for (const { name, content, want } of cases)
    assert.equal(getReadFileText(content), want, name)
})

test("parseCommandResult normalizes the command result", () => {
  const cases: { name: string; content: unknown; want: unknown }[] = [
    {
      name: "command_result",
      content: {
        command_id: "cmd-1",
        status: "exited",
        exit_code: 0,
        output: "ok\n",
        next_cursor: 3,
        has_more: false,
      },
      want: {
        command_id: "cmd-1",
        status: "exited",
        exit_code: 0,
        stop_reason: undefined,
        error: undefined,
        output: "ok\n",
        has_more: false,
        truncated: false,
      },
    },
    {
      name: "running_without_exit_code",
      content: { command_id: "cmd-2", status: "running", output: "" },
      want: {
        command_id: "cmd-2",
        status: "running",
        exit_code: null,
        stop_reason: undefined,
        error: undefined,
        output: "",
        has_more: false,
        truncated: false,
      },
    },
    {
      name: "stop_command_result",
      content: { command_id: "cmd-1", status: "exited", exit_code: -1 },
      want: undefined,
    },
    { name: "tool_error", content: null, want: undefined },
  ]
  for (const { name, content, want } of cases)
    assert.deepEqual(parseCommandResult(content), want, name)
})

test("parseCommandState needs a status", () => {
  const cases: { name: string; value: unknown; want: unknown }[] = [
    {
      name: "stopped",
      value: {
        command_id: "cmd-1",
        status: "exited",
        exit_code: -1,
        stop_reason: "stopped",
      },
      want: {
        command_id: "cmd-1",
        status: "exited",
        exit_code: -1,
        stop_reason: "stopped",
      },
    },
    {
      name: "null_exit_code",
      value: { command_id: "cmd-1", status: "running", exit_code: null },
      want: {
        command_id: "cmd-1",
        status: "running",
        exit_code: null,
        stop_reason: undefined,
      },
    },
    { name: "no_status", value: { command_id: "cmd-1" }, want: undefined },
  ]
  for (const { name, value, want } of cases)
    assert.deepEqual(parseCommandState(value), want, name)
})

test("isCommandFailed follows the TUI rule", () => {
  const result = (fields: Partial<CommandState>): CommandState => ({
    command_id: "cmd-1",
    status: "exited",
    exit_code: 0,
    ...fields,
  })
  const cases: { name: string; result: CommandState; want: boolean }[] = [
    { name: "exit_zero", result: result({}), want: false },
    { name: "exit_nonzero", result: result({ exit_code: 2 }), want: true },
    {
      name: "start_failed",
      result: result({ status: "failed", exit_code: null }),
      want: true,
    },
    {
      name: "stopped_by_tool",
      result: result({ exit_code: -1, stop_reason: "stopped" }),
      want: false,
    },
    {
      name: "timed_out",
      result: result({ exit_code: -1, stop_reason: "timed_out" }),
      want: true,
    },
    {
      name: "still_running",
      result: result({ status: "running", exit_code: null }),
      want: false,
    },
  ]
  for (const { name, result, want } of cases)
    assert.equal(isCommandFailed(result), want, name)
})

test("stripAnsi keeps only the text", () => {
  const cases: { name: string; text: string; want: string }[] = [
    {
      name: "colors",
      text: "\u001b[1;32mok\u001b[0m done",
      want: "ok done",
    },
    { name: "title", text: "\u001b]0;title\u0007x", want: "x" },
    {
      name: "osc8_hyperlink_with_st_terminator",
      text: "\u001b]8;;file:///tmp/file.txt\u001b\\file.txt\u001b]8;;\u001b\\\n",
      want: "file.txt\n",
    },
    { name: "plain", text: "plain", want: "plain" },
  ]
  for (const { name, text, want } of cases)
    assert.equal(stripAnsi(text), want, name)
})

test("normalizeToolName recognizes only registered tools from OpenVaala", () => {
  const cases = [
    ["mcp__openvaala__list_executors", "list_executors"],
    ["mcp_openvaala_terminal_open", "terminal_open"],
    ["Run mcp_openvaala_list_agents", "list_agents"],
    ...[
      "Run schedule",
      "Run update_steps",
      "Run mcp_other_foo",
      "Run mcp_openvaala_future_tool",
    ].map((name) => [name, name]),
    ["openvaala/get_skill", "get_skill"],
    ["openvaala:bash", "bash"],
    ["openvaala: bash", "bash"],
    ["MCP Tool send_message", "send_message"],
    ["MCP Tool wait_agent", "wait_agent"],
    ["MCP Tool github_search", "MCP Tool github_search"],
    ["openvaala:custom_tool", "openvaala:custom_tool"],
    ["mcp__openvaala__future_tool", "mcp__openvaala__future_tool"],
    ["mcp__third_party__get_skill", "mcp__third_party__get_skill"],
    ["third_party/get_skill", "third_party/get_skill"],
  ]
  for (const [name, want] of cases)
    assert.equal(normalizeToolName(name), want, name)
})

test("unpackMCPToolContent decodes first-party ACP text without changing third-party or mixed results", () => {
  const text = (value: string) => ({ type: "text", text: value })
  const list = [text('{"executors":[]}')]
  const mixed = [text("result"), { type: "image", data: "abc" }]
  const cases = [
    {
      name: "mcp__openvaala__list_executors",
      content: list,
      want: { executors: [] },
    },
    { name: "list_executors", content: list, want: { executors: [] } },
    {
      name: "Run mcp_openvaala_list_agents",
      content: '{"agents":[{"session":{"id":"agent-1"}}]}',
      want: { agents: [{ session: { id: "agent-1" } }] },
    },
    { name: "Run mcp_openvaala_list_skills", content: "[]", want: [] },
    {
      name: "Run mcp_openvaala_list_agents",
      content: "{ failure",
      want: "{ failure",
    },
    ...["terminal_capture", "get_skill"].map((tool) => ({
      name: `Run mcp_openvaala_${tool}`,
      content: '{ "log": true }',
      want: '{ "log": true }',
    })),
    { name: "Run schedule", content: "[]", want: "[]" },
    {
      name: "mcp_openvaala_search_skills",
      content: { content: [text("["), text("]")] },
      want: [],
    },
    {
      name: "openvaala/list_executors",
      content: [{ type: "content", content: list[0] }],
      want: { executors: [] },
    },
    {
      name: "openvaala/terminal_capture",
      content: [text('{ "log": true }')],
      want: '{ "log": true }',
    },
    {
      name: "openvaala/get_skill",
      content: [text("# Title"), text("body")],
      want: "# Title\nbody",
    },
    {
      name: "openvaala/list_executors",
      content: [text("{ failure")],
      want: "{ failure",
    },
    { name: "mcp__other__list_executors", content: list, want: list },
    { name: "openvaala/read_file", content: mixed, want: mixed },
  ]
  for (const { name, content, want } of cases)
    assert.deepEqual(unpackMCPToolContent(name, content), want, name)
})

test("parseSkillListResult distinguishes a skill list from other result shapes", () => {
  const skill = {
    name: "review",
    path: "/skills/review/SKILL.md",
    executor: "local",
    description: "Review code",
  }
  const cases = [
    { content: [], want: [] },
    { content: [skill], want: [skill] },
    { content: { skills: [skill] }, want: undefined },
    {
      content: [
        { type: "text", text: "[]" },
        { type: "image", data: "abc" },
      ],
      want: undefined,
    },
  ]
  for (const { content, want } of cases)
    assert.deepEqual(parseSkillListResult(content), want)
})

test("parseAgentOptionGroups reads known option groups from the result", () => {
  const group = {
    kind: "mode",
    id: "mode",
    label: "Mode",
    current_value: "plan",
    options: [{ value: "plan", label: "Plan" }],
  }
  const noChoices = { ...group, options: null }
  const mixed = [
    { type: "text", text: "{}" },
    { type: "image", data: "abc" },
  ]
  const cases = [
    { content: {}, want: [] },
    { content: { mode: group, others: [noChoices] }, want: [group, noChoices] },
    { content: { content: mixed }, want: undefined },
    { content: mixed, want: undefined },
    { content: { mode: group, extra: true }, want: [group] },
    { content: { others: { mode: group } }, want: undefined },
  ]
  for (const { content, want } of cases)
    assert.deepEqual(parseAgentOptionGroups(content), want)
})

test("tool file locations require the original executor and its session directory", () => {
  const session = {
    conversation_id: "side",
    id: "child",
    agent_name: "assistant",
  }
  const turn = {
    id: "turn",
    status: "completed" as const,
    session_id: "child",
    conversation_id: "side",
    executors: [{ id: "remote", workspace_directory: "/src" }],
  }
  const executors = [
    {
      id: "remote",
      kind: "local" as const,
      workspace_directory: "/src",
      path_style: "posix" as const,
      capabilities: [],
    },
  ]
  const external = {
    ...session,
    external: {
      agent_type: "acp" as const,
      cwd: "/outside",
      executor_id: "remote",
    },
  }
  const result = { executor: "remote" }
  const acp = { content: { path: "/outside/a", content: "1: a" } }
  for (const [s, t, settings, r, path, want] of [
    [session, turn, {}, result, "/src/a", "a"],
    [session, turn, {}, result, "dir/../a", "a"],
    [session, turn, {}, result, "/src2/a", undefined],
    [session, turn, {}, result, "../a", undefined],
    [session, turn, {}, result, "C:\\src\\a", undefined],
    [session, turn, {}, result, "dir/", undefined],
    [
      session,
      turn,
      { workspace_directories: { remote: "/different" } },
      result,
      "a",
      undefined,
    ],
    [session, undefined, {}, result, "a", undefined],
    [session, turn, {}, {}, "a", undefined],
    [external, undefined, {}, acp, "/outside/a", "a"],
    [external, undefined, {}, acp, "a", undefined],
    [external, undefined, {}, acp, "/src/a", undefined],
    [
      external,
      undefined,
      {},
      { content: [{ type: "text", text: "{}" }] },
      "/outside/a",
      undefined,
    ],
  ] as const) {
    const source = getToolFileSource(
      s,
      t,
      settings,
      executors,
      r,
      undefined,
      "read_file"
    )
    assert.deepEqual(
      getToolFileLocation(source, path),
      want
        ? {
            conversation_id: "side",
            session_id: "child",
            executor_id: "remote",
            path: want,
          }
        : undefined,
      path
    )
  }
})

test("tool file locations normalize Windows drive paths on any host", () => {
  const session = {
    conversation_id: "conversation",
    id: "session",
    agent_name: "assistant",
  }
  const cases = [
    {
      cwd: "C:\\Users\\foo",
      path: "C:\\Users\\foo\\src\\a.txt",
      want: "src/a.txt",
    },
    { cwd: "C:/Users/foo", path: "C:/Users/foo/src/a.txt", want: "src/a.txt" },
    {
      cwd: "C:\\Users/foo\\",
      path: "c:/Users\\foo/src\\a.txt",
      want: "src/a.txt",
    },
    { cwd: "c:\\", path: "C:/a.txt", want: "a.txt" },
    { cwd: "C:\\Users\\foo", path: "src\\a.txt", want: "src/a.txt" },
    { cwd: "C:\\Users\\foo", path: "src\\a.txt", external: true },
    {
      cwd: "C:\\Users\\foo",
      path: "c:/Users\\foo/a.txt",
      external: true,
      want: "a.txt",
    },
    { cwd: "C:\\Users\\foo", path: "D:/Users/foo/a.txt" },
    { cwd: "C:\\Users\\foo", path: "C:/Users/foobar/a.txt" },
    {
      cwd: "C:\\Users\\foo",
      configuredCwd: "c:/Users/foo/",
      path: "C:/Users/foo/a.txt",
      want: "a.txt",
    },
    {
      cwd: "c:/Users/foo/",
      configuredCwd: "C:\\Users/foo",
      path: "a.txt",
      want: "a.txt",
    },
    { cwd: "C:\\Users\\foo", configuredCwd: "D:/Users/foo", path: "a.txt" },
    { cwd: "C:\\Users\\foo", configuredCwd: "C:/Users/other", path: "a.txt" },
    { cwd: "C:\\Users\\foo", path: "C:/Users/foo/../a.txt" },
    { cwd: "C:\\Users\\foo", path: "C:a.txt" },
    { cwd: "C:\\Users\\foo", path: "\\a.txt" },
    { cwd: "C:\\Users\\foo", path: "\\\\host\\share\\a.txt" },
    { cwd: "C:Users\\foo", path: "a.txt" },
  ]
  for (const { cwd, configuredCwd, path, external, want } of cases) {
    const executors = [
      {
        id: "remote",
        kind: "local" as const,
        workspace_directory: cwd,
        path_style: "windows" as const,
        capabilities: [],
      },
    ]
    const source = getToolFileSource(
      external
        ? {
            ...session,
            external: { agent_type: "acp", cwd, executor_id: "remote" },
          }
        : session,
      {
        id: "turn",
        status: "completed",
        session_id: session.id,
        conversation_id: session.conversation_id,
        executors,
      },
      {},
      executors.map((executor) => ({
        ...executor,
        workspace_directory: configuredCwd ?? cwd,
      })),
      external
        ? { content: { path, content: "1: a" } }
        : { executor: "remote" },
      undefined,
      "read_file"
    )
    assert.equal(
      getToolFileLocation(source, path)?.path,
      want,
      `${cwd}: ${path}`
    )
  }
})
