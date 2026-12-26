import assert from "node:assert/strict"
import { test } from "node:test"
import {
  isSameAgentDraft,
  toAgentDraft,
  mergeAgentSettings,
} from "../app/settings/agent-form"
import { toEnvdExecutorDraft } from "../app/settings/executor-form"
import type {
  AgentConfig,
  ExecutorConfig,
  ProviderConfig,
} from "./api/protocol.gen"
import {
  draftBaselineRules,
  createDraftBaseline,
  isDraftStale,
  isSameSavedDraft,
} from "./draft-baseline"
import { fromProviderConfig, isSameProviderDraft } from "./provider-form"

test("draft conflicts compare editable values, not the server's serialization", () => {
  const provider: ProviderConfig = {
    id: "studio",
    base_url: "https://example.test",
    api_key: "",
    models: { model: null },
  }
  const providerRules = {
    readDraft: fromProviderConfig,
    isSameDraft: isSameProviderDraft,
  }
  const executor: ExecutorConfig = {
    id: "host",
    kind: "envd",
    description: "workstation",
  }
  const executorRules = draftBaselineRules(toEnvdExecutorDraft)
  const agent: AgentConfig = { name: "editor" }
  const agentRules = { readDraft: toAgentDraft, isSameDraft: isSameAgentDraft }
  const cases = [
    [
      "omitted model text or changed hidden settings",
      isSameSavedDraft(
        provider,
        {
          ...provider,
          harness_tool_profile: "codex",
          models: {
            model: { display_name: "", reasoning_context: "all_turns" },
          },
        },
        providerRules
      ),
      true,
    ],
    [
      "changed model display name",
      isSameSavedDraft(
        provider,
        { ...provider, models: { model: { display_name: "Better" } } },
        providerRules
      ),
      false,
    ],
    [
      "omitted executor fields or machine just connected",
      isSameSavedDraft(
        executor,
        {
          ...executor,
          workspace_directory: "",
          envd: {
            shell: "",
            machine: {
              path_style: "posix",
              home_directory: "/home",
              shells: ["bash"],
            },
          },
        },
        executorRules
      ),
      true,
    ],
    [
      "changed executor description",
      isSameSavedDraft(
        executor,
        { ...executor, description: "another change" },
        executorRules
      ),
      false,
    ],
    [
      "omitted optional Agent text",
      isSameSavedDraft(
        agent,
        { ...agent, type: "native", description: "", root_instructions: "" },
        agentRules
      ),
      true,
    ],
    [
      "empty MCP list is not omitted MCP list",
      isSameSavedDraft(agent, { ...agent, mcp_servers: [] }, agentRules),
      false,
    ],
    [
      "stale notice ignores omitted fields",
      isDraftStale(
        createDraftBaseline(executor, executorRules),
        { ...executor, workspace_directory: "" },
        true,
        false,
        executorRules
      ),
      false,
    ],
  ] as const
  for (const [name, same, expected] of cases) assert.equal(same, expected, name)
})

test("saving ACP edits uses the latest hidden settings", () => {
  const latest: AgentConfig = {
    name: "editor",
    type: "acp",
    acp: {
      command: "editor",
      param_overwrite: { initialize: { client: "new" } },
    },
  }
  const draft: AgentConfig = {
    ...latest,
    mcp_servers: [],
    acp: {
      command: "editor",
      args: ["--stdio"],
      param_overwrite: { initialize: { client: "old" } },
    },
  }
  assert.deepEqual(mergeAgentSettings(latest, draft).acp, {
    command: "editor",
    args: ["--stdio"],
    env: undefined,
    param_overwrite: { initialize: { client: "new" } },
  })
  assert.deepEqual(mergeAgentSettings(latest, draft).mcp_servers, [])
})
