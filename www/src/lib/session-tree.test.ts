import assert from "node:assert/strict"
import { test } from "node:test"
import type { SessionRuntimeInfo } from "./api/protocol.gen"
import {
  arrangeAgentTree,
  buildSessionTree,
  getSessionAncestors,
  type SessionTreeNode,
} from "./session-tree"

function sessionInfo(id: string, parentSessionID?: string): SessionRuntimeInfo {
  return {
    session: {
      id,
      conversation_id: "c1",
      agent_name: "default",
      parent_session_id: parentSessionID,
    },
    state: "idle",
    context: { window: 0, tokens: 0, source: "unknown" },
    usage: { input: 0, output: 0, cache_read: 0, cache_write: 0, reasoning: 0 },
  }
}

// 只比较树形：每个节点的 Session ID 和子节点
type TreeShape = { id: string; children: TreeShape[] }
function getShape(nodes: SessionTreeNode[]): TreeShape[] {
  return nodes.map((node) => ({
    id: node.info.session.id,
    children: getShape(node.children),
  }))
}

test("buildSessionTree hangs sessions under their parents", () => {
  const cases: {
    name: string
    sessions: SessionRuntimeInfo[]
    want: TreeShape[]
  }[] = [
    {
      name: "root_children_grandchild_sorted_by_id",
      sessions: [
        sessionInfo("s4", "s2"),
        sessionInfo("s3", "s1"),
        sessionInfo("s1"),
        sessionInfo("s2", "s1"),
      ],
      want: [
        {
          id: "s1",
          children: [
            { id: "s2", children: [{ id: "s4", children: [] }] },
            { id: "s3", children: [] },
          ],
        },
      ],
    },
    {
      name: "missing_parent_goes_under_root",
      sessions: [
        sessionInfo("s1"),
        sessionInfo("s3", "gone"),
        sessionInfo("s2", "s1"),
      ],
      want: [
        {
          id: "s1",
          children: [
            { id: "s2", children: [] },
            { id: "s3", children: [] },
          ],
        },
      ],
    },
    {
      name: "only_root",
      sessions: [sessionInfo("s1")],
      want: [{ id: "s1", children: [] }],
    },
  ]
  for (const { name, sessions, want } of cases)
    assert.deepEqual(getShape(buildSessionTree(sessions, "s1")), want, name)
})

test("getSessionAncestors lists parents from the root down", () => {
  const sessions = Object.fromEntries(
    [
      sessionInfo("s1"),
      sessionInfo("s2", "s1"),
      sessionInfo("s3", "s2"),
      sessionInfo("s4", "gone"),
    ].map((info) => [info.session.id, info])
  )
  const cases: { name: string; sessionID: string; want: string[] }[] = [
    { name: "grandchild", sessionID: "s3", want: ["s1", "s2"] },
    { name: "child", sessionID: "s2", want: ["s1"] },
    { name: "root", sessionID: "s1", want: [] },
    { name: "missing_parent", sessionID: "s4", want: [] },
    { name: "unknown_session", sessionID: "s9", want: [] },
  ]
  for (const { name, sessionID, want } of cases)
    assert.deepEqual(
      getSessionAncestors(sessions, sessionID).map((info) => info.session.id),
      want,
      name
    )
})

// 按相同的委派关系切换状态和偏好，再比较组和下级的顺序。
test("arrangeAgentTree keeps delegated branches together", () => {
  const cases = [
    {
      name: "running descendant moves its whole branch",
      want: "root / b a(a-child(a-deep)) / d c",
    },
    {
      name: "streamed timestamps do not reorder running branches",
      refreshed: true,
      want: "root / b a(a-child(a-deep)) / d c",
    },
    {
      name: "unknown start keeps the observed order",
      refreshed: true,
      fallback: true,
      want: "root / a(a-child(a-deep)) b / d c",
    },
    {
      name: "finishing moves branch to recent",
      done: true,
      want: "root / b / a(a-child(a-deep)) d c",
    },
    {
      name: "creation order keeps the existing tree order",
      created: true,
      want: "root /  / a(a-child(a-deep)) b c d",
    },
    {
      name: "showing background includes the background group",
      showBackground: true,
      want: "root / b a(a-child(a-deep)) / background d c",
    },
    {
      name: "label matching ignores case and includes ancestors",
      query: "ReSeArCh",
      want: " / a(a-child(a-deep)) / ",
    },
    {
      name: "the running group keeps its section while matching a finished sibling",
      query: "other",
      want: " / a(other) / ",
    },
    {
      name: "a hidden middle agent preserves the visible descendant's depth",
      hideMiddle: true,
      want: "root / b a((a-deep)) / d c",
    },
    {
      name: "search preserves visible ancestors through a hidden agent",
      hideMiddle: true,
      query: "research",
      want: " / a((a-deep)) / ",
    },
  ]
  function names(nodes: SessionTreeNode[], showBackground = false): string {
    return nodes
      .map(
        ({ info, children }) =>
          (info.session.background && !showBackground ? "" : info.session.id) +
          (children.length ? `(${names(children, showBackground)})` : "")
      )
      .join(" ")
  }
  for (const {
    name,
    refreshed,
    fallback,
    done,
    created,
    showBackground,
    hideMiddle,
    query,
    want,
  } of cases) {
    const deep = sessionInfo("a-deep", "a-child")
    deep.session.updated_at = refreshed ? 1_000 : 900
    deep.session.labels = { area: "research" }
    deep.state = done ? "idle" : "running"
    const behind = sessionInfo("b", "root")
    behind.state = "stopping"
    deep.active_turn_id = fallback
      ? undefined
      : "00000000-00aa-7000-a000-000000000000"
    behind.active_turn_id = fallback
      ? undefined
      : "00000000-00bb-7000-a000-000000000000"
    const other = sessionInfo("other", "a")
    other.session.task_name = "other"
    const sessions = [
      deep,
      behind,
      sessionInfo("root"),
      sessionInfo("c", "root"),
      sessionInfo("d", "root"),
      sessionInfo("a", "root"),
      sessionInfo("a-child", "a"),
      sessionInfo("background", "root"),
    ]
    if (query === "other") sessions.push(other)
    sessions[4]!.session.updated_at = 600
    sessions[7]!.session.background = true
    sessions[7]!.session.updated_at = 800
    if (hideMiddle) sessions[6]!.session.background = true
    const tree = arrangeAgentTree(
      sessions,
      "root",
      created ? "created" : "activity",
      !!showBackground,
      query ?? "",
      new Map([
        ["a-deep", 150],
        ["b", 120],
      ]),
      2_000,
      "Main Agent"
    )
    assert.equal(
      `${tree.root?.info.session.id ?? ""} / ${names(tree.running, showBackground)} / ${names(tree.recent, showBackground)}`,
      want,
      name
    )
  }
})

test("Agent search accepts the localized main name and its underlying name", () => {
  for (const [rootName, query] of [
    ["主 Agent", "主 agent"],
    ["Main Agent", "MAIN AGENT"],
    ["主 Agent", "default"],
  ] as const) {
    const tree = arrangeAgentTree(
      [sessionInfo("root")],
      "root",
      "activity",
      false,
      query,
      new Map(),
      0,
      rootName
    )
    assert.equal(tree.root?.info.session.id, "root", query)
  }
})
