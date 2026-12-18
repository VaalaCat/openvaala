import assert from "node:assert/strict"
import { test } from "node:test"
import { QueryClient } from "@tanstack/react-query"
import type { ServerConnection } from "../api/server-connection"
import type { ModelDefinition, AgentInfo } from "../api/protocol.gen"
import { getSessionModelChoices, modelListOptions } from "./model"

test("native model settings exclude every external agent group", async () => {
  const agents = [
    { name: "default", type: "native" },
    { name: "codex", type: "acp" },
    { name: "another-driver", type: "another-protocol" },
  ]
  const models = ["provider", "codex", "another-driver"].map((provider_id) => ({
    ref: { provider_id, model_id: "small" },
  }))
  const connection = {
    getServerID: () => "test",
    call: async (method: string) =>
      method === "model/list" ? { models } : { agents },
  } as unknown as ServerConnection
  const client = new QueryClient()
  const native = await client.fetchQuery(modelListOptions(connection, ""))
  assert.deepEqual(native.models, [models[0]])
  const scoped = await client.fetchQuery(
    modelListOptions(connection, "default")
  )
  assert.deepEqual(scoped.models, models)
})

test("session picker keeps live ACP models and native models for each configured agent", () => {
  const agents: AgentInfo[] = [
    { name: "default", type: "native" },
    { name: "editor", type: "native" },
    { name: "codex", type: "acp" },
    { name: "remote", type: "acp" },
  ]
  const model = (provider_id: string, model_id: string) =>
    ({ ref: { provider_id, model_id } }) as ModelDefinition
  const native = model("local", "small"),
    acp = model("codex", "live"),
    remote = model("remote", "other")
  const catalog = [native, model("codex", "cached"), remote]
  for (const [name, live, expected] of [
    ["default", native, "cached"],
    ["codex", acp, "live"],
  ] as const) {
    const choices = getSessionModelChoices(name, agents, [live], catalog)
    assert.deepEqual(
      choices.map((m) => [m.agentName, m.ref.model_id]),
      [
        ["default", "small"],
        ["editor", "small"],
        ["codex", expected],
        ["remote", "other"],
      ]
    )
  }
})
