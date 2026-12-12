import assert from "node:assert/strict"
import { test } from "node:test"
import { setImmediate } from "node:timers/promises"
import { QueryClient, QueryObserver } from "@tanstack/react-query"
import type { SkillInfo } from "../api/protocol.gen"
import type { ServerConnection } from "../api/server-connection"
import { setSkillDisabledOptions, skillListOptions } from "./skill"

function createSkillConnection(
  serverID: string,
  listSkills: () => Promise<SkillInfo[]> = async () => []
) {
  const calls: { method: string; params: unknown }[] = []
  const connection = {
    getServerID: () => serverID,
    call: async (method: string, params: unknown) => {
      calls.push({ method, params })
      if (method === "skill/list") return listSkills()
      return { pending_conversation_ids: ["conversation-1"] }
    },
  } as unknown as ServerConnection
  return { connection, calls }
}

const skillTargets = [
  {
    target: { conversationID: "conversation-1" },
    params: { conversation_id: "conversation-1" },
  },
  {
    target: { agentName: "default", executorSettings: {} },
    params: { agent_name: "default", executor_settings: {} },
  },
]

for (const { target, params } of skillTargets) {
  test(`skill management and completion use separate queries for ${Object.keys(target)[0]}`, async () => {
    const { connection, calls } = createSkillConnection("server-1")
    const queryClient = new QueryClient()
    for (const includeDisabled of [true, undefined]) {
      const options = skillListOptions(connection, target, includeDisabled)
      assert.deepEqual(options.queryKey, [
        "server-1",
        "skills",
        target,
        includeDisabled ?? false,
      ])
      await queryClient.fetchQuery({ ...options, staleTime: Infinity })
    }
    assert.deepEqual(calls, [
      { method: "skill/list", params: { ...params, include_disabled: true } },
      { method: "skill/list", params },
    ])
  })
}

test("saving a Skill refreshes only Skill queries on the chosen server", async () => {
  const { connection, calls } = createSkillConnection("server-1")
  const { connection: otherConnection } = createSkillConnection("server-2")
  const queryClient = new QueryClient()
  const skills = skillTargets.flatMap(({ target }) =>
    [false, true].map((includeDisabled) => ({
      includeDisabled,
      changed: skillListOptions(connection, target, includeDisabled).queryKey,
      unchanged: skillListOptions(otherConnection, target, includeDisabled)
        .queryKey,
    }))
  )
  for (const { changed, unchanged } of skills) {
    queryClient.setQueryData(changed, [])
    queryClient.setQueryData(unchanged, [])
  }
  const unrelated = ["server-1", "models"]
  queryClient.setQueryData(unrelated, [])

  const params = { name: "review", disabled: true }
  const mutation = queryClient
    .getMutationCache()
    .build(queryClient, setSkillDisabledOptions(connection))
  assert.deepEqual(await mutation.execute(params), {
    pending_conversation_ids: ["conversation-1"],
  })
  assert.deepEqual(calls, [{ method: "skill/setDisabled", params }])
  for (const { changed, unchanged, includeDisabled } of skills) {
    if (includeDisabled) {
      assert.equal(queryClient.getQueryState(changed)?.isInvalidated, true)
    } else {
      assert.equal(queryClient.getQueryData(changed), undefined)
      assert.deepEqual(queryClient.getQueryData(unchanged), [])
    }
    assert.equal(queryClient.getQueryState(unchanged)?.isInvalidated, false)
  }
  assert.equal(queryClient.getQueryState(unrelated)?.isInvalidated, false)
})

for (const { name, cached, open, includeDisabled } of [
  {
    name: "the first management request is in flight",
    cached: false,
    open: true,
    includeDisabled: true,
  },
  {
    name: "the first completion request is in flight",
    cached: false,
    open: true,
  },
  { name: "an open completion has cached data", cached: true, open: true },
  { name: "a cached completion reopens", cached: true, open: false },
]) {
  test(`saving a Skill never shows outdated results when ${name}`, async () => {
    let sendPreviousList!: (skills: SkillInfo[]) => void
    let sendRefreshedList!: (skills: SkillInfo[]) => void
    const previousList = new Promise<SkillInfo[]>((resolve) => {
      sendPreviousList = resolve
    })
    const refreshedList = new Promise<SkillInfo[]>((resolve) => {
      sendRefreshedList = resolve
    })
    let requests = 0
    const { connection } = createSkillConnection("server-1", () =>
      ++requests === 1 ? previousList : refreshedList
    )
    const queryClient = new QueryClient()
    const options = {
      ...skillListOptions(
        connection,
        { conversationID: "conversation-1" },
        includeDisabled
      ),
      staleTime: Infinity,
    }
    const reviewSkill = {
      name: "review",
      description: "Review changes",
      path: "/skills/review/SKILL.md",
      executor: "local",
    }
    if (cached) {
      sendPreviousList([reviewSkill])
      await queryClient.fetchQuery(options)
    }
    const observer = new QueryObserver(queryClient, {
      ...options,
      enabled: open,
    })
    const unsubscribe = observer.subscribe(() => {})
    try {
      assert.equal(requests, 1)
      const mutation = queryClient
        .getMutationCache()
        .build(queryClient, setSkillDisabledOptions(connection))
      const save = mutation.execute({ name: "review", disabled: true })
      if (!open) {
        await save
        assert.equal(requests, 1)
        observer.setOptions({ ...options, enabled: true })
        assert.equal(observer.getCurrentResult().data, undefined)
      }

      await setImmediate()
      assert.equal(requests, 2)
      assert.equal(observer.getCurrentResult().data, undefined)

      sendPreviousList([reviewSkill])
      await setImmediate()
      assert.equal(observer.getCurrentResult().data, undefined)

      const disabledCatalog = includeDisabled
        ? [{ ...reviewSkill, disabled: true }]
        : []
      sendRefreshedList(disabledCatalog)
      await save
      await setImmediate()
      assert.deepEqual(observer.getCurrentResult().data, disabledCatalog)
    } finally {
      unsubscribe()
      queryClient.clear()
    }
  })
}
