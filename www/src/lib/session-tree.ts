import type { SessionID, SessionRuntimeInfo } from "./api/protocol.gen"

// SessionTreeNode 是子 Agent 树里的一个 Session 和它创建的子 Agent
export interface SessionTreeNode {
  info: Pick<SessionRuntimeInfo, "session"> &
    Partial<Omit<SessionRuntimeInfo, "session">>
  children: SessionTreeNode[]
}

// 按 session.parent_session_id 把对话里的 Session 挂成树，同级按 session.id（创建顺序）排列；
// 父 Session 不在列表里的挂到根下，根也不在时放在最外层
export function buildSessionTree(
  sessions: SessionTreeNode["info"][],
  rootSessionID: SessionID
): SessionTreeNode[] {
  // 1. 每个 Session 一个节点，按 ID 排好，挂接后同级自然有序。
  const nodes = new Map<SessionID, SessionTreeNode>()
  const sorted = [...sessions].sort((a, b) =>
    a.session.id < b.session.id ? -1 : a.session.id > b.session.id ? 1 : 0
  )
  for (const info of sorted) nodes.set(info.session.id, { info, children: [] })
  // 2. 根之外的节点挂到父节点下，父节点不存在时挂到根下。
  const root = nodes.get(rootSessionID)
  const topLevel: SessionTreeNode[] = root ? [root] : []
  for (const node of nodes.values()) {
    if (node === root) continue
    const parentID = node.info.session.parent_session_id
    const parent = (parentID && nodes.get(parentID)) || root
    if (parent) parent.children.push(node)
    else topLevel.push(node)
  }
  return topLevel
}

export type AgentSort = "activity" | "created"

// 按面板设置排列整组 Agent，搜索结果仍保留派出它的上级。
export function arrangeAgentTree(
  infos: SessionTreeNode["info"][],
  rootID: SessionID,
  sort: AgentSort,
  showBackground: boolean,
  query: string,
  previousStarts: ReadonlyMap<SessionID, number>,
  observedAt: number,
  rootName: string
) {
  // 1. 记录这次运行首次可见的时间，活动轮次有 ID 时按轮次创建时间排。
  const observedStarts = new Map<SessionID, number>()
  for (const { session, state } of infos) {
    if (state === "running" || state === "stopping")
      observedStarts.set(
        session.id,
        previousStarts.get(session.id) ?? observedAt
      )
  }
  const tree = buildSessionTree(infos, rootID)
  const root = tree[0]?.info.session.id === rootID ? tree[0] : undefined
  const needle = query.trim().toLowerCase()

  // 2. 自底向上收集子树活动和命中信息，再稳定排列同级子树。
  function collect(node: SessionTreeNode): {
    node: SessionTreeNode
    updatedAt: number
    startedAt: number | undefined
    turnID: string
    matches: boolean
  } {
    const { session, active_turn_id: turnID = "" } = node.info
    const branches = node.children.map(collect)
    const visible =
      showBackground || !session.background || session.id === rootID
    const active = visible ? observedStarts.get(session.id) : undefined
    let startedAt =
      active === undefined
        ? undefined
        : turnID
          ? parseInt(turnID.slice(0, 13).replace("-", ""), 16) || active
          : active
    let newestTurn = visible ? turnID : ""
    let updatedAt = visible ? (session.updated_at ?? 0) : 0
    let matches =
      !needle ||
      [
        getSessionName(node.info, rootName),
        session.task_name,
        session.agent_name,
        node.info.active_turn_model?.ref.model_id,
        session.model?.ref.model_id,
        ...Object.entries(session.labels ?? {}).map(([key, value]) =>
          value ? `${key}=${value}` : key
        ),
      ].some((field) => field?.toLowerCase().includes(needle))
    matches &&= visible
    for (const branch of branches) {
      updatedAt = Math.max(updatedAt, branch.updatedAt)
      matches ||= branch.matches
      if (
        branch.startedAt !== undefined &&
        (startedAt === undefined ||
          branch.startedAt > startedAt ||
          (branch.startedAt === startedAt && branch.turnID > newestTurn))
      ) {
        startedAt = branch.startedAt
        newestTurn = branch.turnID
      }
    }
    if (sort === "activity") branches.sort(compareBranches)
    node.children = branches
      .filter((branch) => branch.matches)
      .map((branch) => branch.node)
    return { node, updatedAt, startedAt, turnID: newestTurn, matches }
  }
  function compareBranches(
    a: ReturnType<typeof collect>,
    b: ReturnType<typeof collect>
  ) {
    if (a.startedAt === undefined && b.startedAt === undefined)
      return b.updatedAt - a.updatedAt
    return (
      (b.startedAt ?? -1) - (a.startedAt ?? -1) ||
      (a.turnID < b.turnID ? 1 : a.turnID > b.turnID ? -1 : 0)
    )
  }

  // 3. 主 Agent 单独显示，下级按组进段；搜索只筛可见节点，不改变所在段。
  const groups = (root?.children ?? tree)
    .map(collect)
    .filter((branch) => branch.matches)
  if (sort === "activity") groups.sort(compareBranches)
  if (root) root.children = []
  return {
    root: root && collect(root).matches ? root : needle ? undefined : root,
    running:
      sort === "activity"
        ? groups
            .filter((group) => group.startedAt !== undefined)
            .map((group) => group.node)
        : [],
    recent: groups
      .filter((group) => sort === "created" || group.startedAt === undefined)
      .map((group) => group.node),
    observedStarts,
  }
}

// 从根往下列出这个 Session 的上级 Session，不含它自己；中途有父 Session 不在列表里时只列到断开处之下
export function getSessionAncestors(
  sessions: Record<SessionID, SessionRuntimeInfo>,
  sessionID: SessionID
): SessionRuntimeInfo[] {
  const ancestors: SessionRuntimeInfo[] = []
  for (
    let parentID = sessions[sessionID]?.session.parent_session_id;
    parentID;
    parentID = sessions[parentID]?.session.parent_session_id
  ) {
    const parent = sessions[parentID]
    if (!parent) break
    ancestors.unshift(parent)
  }
  return ancestors
}

// Session 的显示名：根 Session 用 rootName（「主 Agent」），子 Agent 用任务名，没有任务名时用 Agent 名
export function getSessionName(
  info: Pick<SessionRuntimeInfo, "session">,
  rootName: string
): string {
  if (!info.session.parent_session_id) return rootName
  return info.session.task_name || info.session.agent_name || info.session.id
}
