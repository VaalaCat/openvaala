import assert from "node:assert/strict"
import { test } from "node:test"
import type { Conversation } from "./api/protocol.gen"
import {
  applySidebarProjectOrder,
  getConversationProjectKey,
  getConversationTimeGroups,
  getDefaultExpandedProjects,
  getProjectKey,
  getProjectMachineName,
  mergeSidebarConversations,
  sortSidebarProjects,
} from "./conversation-display"

function conversation(id: string, updated_at?: number): Conversation {
  return { id, root_session_id: id, updated_at, executor_settings: {} }
}

test("sidebar projects use activity or creation time across servers and put unassigned last", () => {
  const projects = [
    ["first", "/a", 5, 1],
    ["second", "/a", 9, 2],
    ["first", "/b", 0, 8],
    ["second", "", 20, 0],
    ["first", "", 15, 0],
  ] as const
  for (const values of [projects, [...projects].reverse()]) {
    const groups = values.map(
      ([serverID, directory, latest_updated_at, created_at]) => ({
        serverID,
        project: {
          name: directory,
          executor_id: "local",
          directory,
          latest_updated_at,
          created_at,
          has_conversations: latest_updated_at > 0,
        },
      })
    )
    Object.defineProperty(groups, "toSorted", { value: undefined })
    Object.freeze(groups)
    assert.deepEqual(
      sortSidebarProjects(groups).map(({ serverID, project }) => [
        serverID,
        project.directory,
      ]),
      [
        ["second", "/a"],
        ["first", "/b"],
        ["first", "/a"],
        ["second", ""],
        ["first", ""],
      ]
    )
  }
})

test("manual sidebar order keeps new projects above saved projects and unassigned last", () => {
  const projects = [
    ["local", "/work"],
    ["remote", "/work"],
    ["local", "/other"],
    ["remote", ""],
  ].map(([server, directory]) => ({
    key: getProjectKey(server, "local", directory),
    project: { directory },
  }))
  Object.defineProperty(projects, "toSorted", { value: undefined })
  Object.freeze(projects)
  const missing = getProjectKey("local", "local", "/deleted")
  for (const [name, order, expected] of [
    ["automatic", [], [0, 1, 2, 3]],
    ["new projects keep activity order", [projects[0].key], [1, 2, 0, 3]],
    ["deleted keys are skipped", [missing, projects[0].key], [1, 2, 0, 3]],
    [
      "unassigned stays last and equal directories mix across servers",
      [projects[3].key, projects[2].key, projects[1].key, projects[0].key],
      [2, 1, 0, 3],
    ],
  ] as const) {
    assert.deepEqual(
      applySidebarProjectOrder(projects, order),
      expected.map((index) => projects[index]),
      name
    )
  }
})

test("project identity includes server and executor, except executor for unassigned", () => {
  for (const [a, b, equal] of [
    [["a", "local", "/one"], ["b", "local", "/one"], false],
    [["a", "local", "/one"], ["a", "remote", "/one"], false],
    [["a", "local", ""], ["a", "remote", ""], true],
    [["a", "local", ""], ["b", "local", ""], false],
  ] as const)
    assert.equal(
      getProjectKey(a[0], a[1], a[2]) === getProjectKey(b[0], b[1], b[2]),
      equal
    )
})

test("directory view assigns each visible conversation to its work location", () => {
  for (const [name, settings, source, filter, archived, expected] of [
    [
      "default local",
      { workspace_directories: { local: "/local" } },
      undefined,
      "local",
      undefined,
      ["remote-server", "local", "/local"],
    ],
    [
      "remote executor",
      {
        default_executor_id: "ssh",
        workspace_directories: { ssh: "/remote", local: "/local" },
      },
      "world",
      "all",
      undefined,
      ["remote-server", "ssh", "/remote"],
    ],
    [
      "unassigned",
      { default_executor_id: "ssh" },
      "world",
      "world",
      undefined,
      ["remote-server", "", ""],
    ],
    ["filtered out", {}, "world", "local", undefined, undefined],
    ["archived", {}, undefined, "all", 123, undefined],
  ] as const) {
    assert.equal(
      getConversationProjectKey(
        "remote-server",
        {
          ...conversation(name),
          executor_settings: settings,
          source,
          archived_at: archived,
        },
        filter
      ),
      expected && JSON.stringify(expected),
      name
    )
  }
})

test("local labels use the server name and remote labels use the executor name", () => {
  for (const [executorID, name, expected] of [
    ["local", "not shown", "home"],
    ["", undefined, "home"],
    ["remote", "Dev box", "Dev box"],
    ["remote", undefined, "remote"],
  ] as const)
    assert.equal(getProjectMachineName("home", executorID, name), expected)
})

test("default expansion follows the five most active groups and skips empty projects", () => {
  for (const [activity, expected] of [
    [
      [3, 2, 0, 8, 1, 6, 7],
      [8, 7, 6, 3, 2],
    ],
    [
      [0, 2, 0, 1],
      [2, 1],
    ],
    [[0], []],
  ] as const) {
    const projects = activity.map((latest_updated_at) => ({
      project: {
        executor_id: "local",
        directory: "/project",
        name: "project",
        created_at: 10,
        latest_updated_at,
        has_conversations: latest_updated_at > 0,
      },
    }))
    assert.deepEqual(
      [...getDefaultExpandedProjects(projects)].map(
        ({ project }) => project.latest_updated_at
      ),
      expected
    )
  }
})

test("time and search merge server pages in updated order without deduplicating across servers", () => {
  for (const [pages, expected] of [
    [
      [[8, 5], [9, 2], [6]],
      [9, 8, 6, 5, 2],
    ],
    [
      [[], [10], [10]],
      [10, 10],
    ],
    [
      [[undefined], [1]],
      [1, undefined],
    ],
  ] as const) {
    assert.deepEqual(
      mergeSidebarConversations(
        pages.map((page) =>
          page.map((time) => ({ conversation: conversation("same", time) }))
        )
      ).map(({ conversation }) => conversation.updated_at),
      expected
    )
  }
})

test("time sections follow local midnight and the Monday start of the week", () => {
  const thursday = new Date(2026, 10, 12, 15).getTime()
  const monday = new Date(2026, 10, 9, 15).getTime()
  const cases = [
    ["today", thursday, new Date(2026, 10, 12).getTime()],
    ["yesterday", thursday, new Date(2026, 10, 12).getTime() - 1],
    ["thisWeek", thursday, new Date(2026, 10, 9).getTime()],
    ["earlier", thursday, new Date(2026, 10, 9).getTime() - 1],
    ["yesterday", monday, new Date(2026, 10, 8).getTime()],
    ["earlier", monday, new Date(2026, 10, 7).getTime()],
    ["earlier", thursday, undefined],
  ] as const
  for (const [section, now, updatedAt] of cases) {
    const rows = [
      conversation("a", updatedAt),
      conversation("b", updatedAt),
    ].map((conversation) => ({ conversation }))
    const groups = getConversationTimeGroups(rows, now)
    assert.deepEqual(
      groups.map(({ id, conversations }) => [
        id.split(".").at(-1),
        conversations,
      ]),
      [[section, rows]]
    )
  }
  const rows = [
    conversation("old", 0),
    conversation("today", thursday),
    conversation("monday", new Date(2026, 10, 9).getTime()),
  ]
  assert.deepEqual(
    getConversationTimeGroups(
      rows.map((conversation) => ({ conversation })),
      thursday
    ).map(({ conversations }) => conversations[0].conversation.id),
    ["today", "monday", "old"]
  )
})
