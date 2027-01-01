import assert from "node:assert/strict"
import { test } from "node:test"
import type {
  Conversation,
  ExecutorDetails,
  ExecutorSettings,
} from "./api/protocol.gen"
import {
  getConversationWorkLocation,
  applyWorkspaceDirectoryEdits,
  getRecentDirectories,
  getWorkDirectoryParts,
  getWorkLocationSettings,
  getWorkspaceActionExecutors,
  getImplicitWorkspaceExecutor,
  getExecutorSubtitle,
  truncateWorkPath,
} from "./work-location"

test("workspace entries use independent capabilities and the allowed executor list", () => {
  const local: ExecutorDetails = {
    id: "local",
    kind: "virtual",
    path_style: "posix",
    capabilities: ["file", "command"],
  }
  const browser: ExecutorDetails = {
    id: "browser",
    kind: "ssh",
    path_style: "posix",
    capabilities: ["browser"],
  }
  const terminal: ExecutorDetails = {
    id: "terminal",
    kind: "ssh",
    path_style: "posix",
    capabilities: ["terminal"],
  }
  const desktop: ExecutorDetails = {
    ...browser,
    id: "remote",
    capabilities: ["desktop"],
  }
  for (const [settings, executors, want] of [
    [{}, [local], { terminal: [], browser: [], desktop: [] }],
    [{}, [local, browser], { terminal: [], browser: ["browser"], desktop: [] }],
    [
      { executor_ids: ["local", "terminal"] },
      [local, browser, terminal],
      { terminal: ["terminal"], browser: [], desktop: [] },
    ],
    [
      { default_executor_id: "last" },
      [browser, { ...browser, id: "middle" }, { ...browser, id: "last" }],
      { terminal: [], browser: ["last", "browser", "middle"], desktop: [] },
    ],
    [
      { executor_ids: ["local"] },
      [desktop],
      { terminal: [], browser: [], desktop: ["remote"] },
    ],
  ] as const) {
    assert.deepEqual(
      getWorkspaceActionExecutors(settings as ExecutorSettings, [...executors]),
      want
    )
  }
})

test("workspace actions never choose among multiple non-default machines", () => {
  for (const [settings, candidates, want] of [
    [{ default_executor_id: "work" }, ["other", "work"], "work"],
    [{ default_executor_id: "work" }, ["other"], "other"],
    [{ default_executor_id: "work" }, ["other", "remote"], null],
    [{ default_executor_id: "work" }, [], undefined],
    [{}, ["other", "local"], "local"],
    [{}, ["other", "remote"], null],
  ] as const) {
    assert.equal(getImplicitWorkspaceExecutor(settings, [...candidates]), want)
  }
})

test("work directory label separates the last directory from its parent", () => {
  const cases = [
    ["/home/dev/code/openvaala-oss", "openvaala-oss", "/home/dev/code"],
    ["C:\\repos\\tools\\app\\", "app", "C:\\repos\\tools"],
    ["C:\\app", "app", "C:\\"],
    ["C:\\", "C:\\", ""],
    ["/app/", "app", "/"],
    ["/", "/", ""],
    ["app", "app", ""],
    ["", "", ""],
  ] as const
  for (const [directory, name, parent] of cases) {
    assert.deepEqual(
      getWorkDirectoryParts(directory),
      { name, parent },
      directory
    )
  }
})

test("work paths keep whole trailing segments before shortening the final name", () => {
  for (const [directory, width, expected] of [
    ["/home/coder/code", 16, "/home/coder/code"],
    ["/home/coder/code", 12, "…/coder/code"],
    ["/home/coder/code", 6, "…/code"],
    ["/home/coder/code", 4, "code"],
    ["/home/coder/code", 3, "co…"],
    ["/home/coder/code", 1, "…"],
    ["/home/coder/code", 0, ""],
    ["C:\\repos\\tools\\app\\", 12, "…\\tools\\app"],
    ["remote:/srv/app", 5, "…/app"],
    ["project", 3, "pr…"],
    ["/", 1, "/"],
    ["", 0, ""],
  ] as const) {
    assert.equal(
      truncateWorkPath(directory, (text) => text.length <= width),
      expected,
      `${directory} @ ${width}`
    )
  }
})

function createConversation(executorSettings: ExecutorSettings): Conversation {
  return {
    id: "conversation-1",
    executor_settings: executorSettings,
    root_session_id: "session-1",
  }
}

test("conversation work location falls back to local and drops other executors", () => {
  const cases: {
    name: string
    settings: ExecutorSettings
    wantLocation: { executorID: string; directory: string }
    wantSettings: ExecutorSettings
  }[] = [
    {
      name: "default executor with directory",
      settings: {
        default_executor_id: "ssh",
        executor_ids: ["ssh", "local"],
        workspace_directories: { ssh: "/srv/app", local: "/home/app" },
      },
      wantLocation: { executorID: "ssh", directory: "/srv/app" },
      wantSettings: {
        default_executor_id: "ssh",
        workspace_directories: { ssh: "/srv/app" },
      },
    },
    {
      name: "empty default executor is local",
      settings: { workspace_directories: { local: "/home/app", ssh: "/srv" } },
      wantLocation: { executorID: "local", directory: "/home/app" },
      wantSettings: {
        default_executor_id: "local",
        workspace_directories: { local: "/home/app" },
      },
    },
    {
      name: "default executor without saved directory",
      settings: {
        default_executor_id: "ssh",
        workspace_directories: { local: "/home/app" },
      },
      wantLocation: { executorID: "ssh", directory: "" },
      wantSettings: {
        default_executor_id: "ssh",
        workspace_directories: undefined,
      },
    },
  ]
  for (const item of cases) {
    const conversation = createConversation(item.settings)
    assert.deepEqual(
      getConversationWorkLocation(conversation),
      item.wantLocation,
      item.name
    )
    assert.deepEqual(
      getWorkLocationSettings(getConversationWorkLocation(conversation)),
      item.wantSettings,
      item.name
    )
  }
})

test("recent directories keep the newest order for the chosen executor", () => {
  const conversations = [
    createConversation({ workspace_directories: { local: "/a", ssh: "/s0" } }),
    createConversation({ workspace_directories: { local: "/b" } }),
    createConversation({
      default_executor_id: "ssh",
      workspace_directories: { local: "/root", ssh: "/s1" },
    }),
    createConversation({
      default_executor_id: "ssh",
      workspace_directories: { ssh: "/s2" },
    }),
    createConversation({ workspace_directories: { local: "/a" } }),
    createConversation({ workspace_directories: { local: "" } }),
    createConversation({}),
    createConversation({ workspace_directories: { local: "/c" } }),
    createConversation({ workspace_directories: { local: "/d" } }),
  ]
  const cases: {
    name: string
    executorID: string
    limit: number
    want: string[]
  }[] = [
    {
      name: "dedupes and skips empty directories",
      executorID: "local",
      limit: 5,
      want: ["/a", "/b", "/c", "/d"],
    },
    {
      name: "stops at the limit",
      executorID: "local",
      limit: 2,
      want: ["/a", "/b"],
    },
    {
      name: "only lists conversations whose default executor is the chosen one",
      executorID: "ssh",
      limit: 5,
      want: ["/s1", "/s2"],
    },
    {
      name: "executor without directories",
      executorID: "other",
      limit: 5,
      want: [],
    },
  ]
  for (const item of cases)
    assert.deepEqual(
      getRecentDirectories(conversations, item.executorID, item.limit),
      item.want,
      item.name
    )
})

test("conversation subtitle uses executor kind rather than ID", () => {
  for (const [executor, expected] of [
    [undefined, undefined],
    [{ id: "mac", kind: "local", description: "Mac" }, undefined],
    [{ id: "local", kind: "ssh", description: " Studio\nMac " }, "Studio Mac"],
    [{ id: "sandbox", kind: "virtual" }, "sandbox"],
    [{ id: "memory", kind: "memory", description: "Sandbox" }, "Sandbox"],
  ] as const)
    assert.equal(
      getExecutorSubtitle(
        executor && { ...executor, path_style: "posix", capabilities: [] }
      ),
      expected
    )
})

test("directory changes are merged across executors, including clears", () => {
  const saved = { local: "/work", first: "/srv", unused: "/other" }
  for (const [edits, changed, directories] of [
    [{ local: "/work", second: "" }, false, saved],
    [
      { local: "/work/demo", first: "", second: "/src" },
      true,
      { local: "/work/demo", second: "/src", unused: "/other" },
    ],
  ] as const) {
    assert.deepEqual(applyWorkspaceDirectoryEdits(saved, edits), {
      workspaceDirectories: directories,
      directoriesChanged: changed,
    })
  }
})
