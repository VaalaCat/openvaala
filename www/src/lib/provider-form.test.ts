import assert from "node:assert/strict"
import { test } from "node:test"
import type {
  ModelDefaults,
  ProviderConfig,
  ProviderModelConfig,
} from "./api/protocol.gen"
import {
  addManualModels,
  applyFetchedModelSelection,
  changeProviderModelAlias,
  fromProviderConfig,
  fromProviderModelConfig,
  getProviderIDIssue,
  getProviderDefaultModelUpdate,
  getProviderAgentModelReference,
  getProviderModelIssues,
  getProviderModelReasoning,
  groupProviderModels,
  isSameProviderDraft,
  parseReasoningEfforts,
  toProviderConfig,
} from "./provider-form"

const defaults: ModelDefaults = {
  context_window: 256000,
  max_output_tokens: 32000,
  thinking: true,
  reasoning_efforts: ["low", "high"],
  default_reasoning_effort: "bespoke",
  merge_message_roles: ["user"],
  capabilities: { input: ["text"] },
}
function config(
  models: Record<string, ProviderModelConfig | null> = {}
): ProviderConfig {
  return {
    id: "fake",
    protocol: "openai_chat",
    base_url: "https://api.example.com/v1",
    api_key: "sk-test",
    models,
  }
}

test("tool profiles survive saving a provider and renaming a model", () => {
  for (const [provider, model] of [
    ["codex", "default"],
    ["default", undefined],
    [undefined, "codex"],
    [undefined, undefined],
  ]) {
    const draft = fromProviderConfig({
      ...config({ original: model ? { harness_tool_profile: model } : {} }),
      harness_tool_profile: provider,
    })
    const saved = toProviderConfig(
      changeProviderModelAlias(draft, "original", "renamed")
    )
    assert.equal(saved.harness_tool_profile, provider)
    assert.deepEqual(Object.keys(saved.models ?? {}), ["renamed"])
    assert.equal(saved.models?.renamed?.harness_tool_profile, model)
  }
})

test("model fields round trip with inheritance, false and explicit empty lists", () => {
  const cases: {
    name: string
    model: ProviderModelConfig | null
    want: ProviderModelConfig
  }[] = [
    { name: "nil_model_inherits", model: null, want: {} },
    {
      name: "false_and_empty_lists_are_explicit",
      model: {
        thinking: false,
        reasoning_efforts: [],
        merge_message_roles: [],
        capabilities: { input: [] },
      },
      want: {
        thinking: false,
        reasoning_efforts: [],
        merge_message_roles: [],
        capabilities: { input: [] },
      },
    },
    {
      name: "all_fields",
      model: {
        protocol: "claude",
        upstream_model: "vendor/model",
        display_name: "Model",
        description: "Fast extraction and simple edits",
        context_window: 128000,
        max_output_tokens: 1500,
        thinking: true,
        reasoning_efforts: ["bespoke", "other"],
        default_reasoning_effort: "bespoke",
        merge_message_roles: ["system", "developer", "user", "assistant"],
        capabilities: { input: ["text", "image", "audio", "video", "pdf"] },
      },
      want: {
        protocol: "claude",
        upstream_model: "vendor/model",
        display_name: "Model",
        description: "Fast extraction and simple edits",
        context_window: 128000,
        max_output_tokens: 1500,
        thinking: true,
        reasoning_efforts: ["bespoke", "other"],
        default_reasoning_effort: "bespoke",
        merge_message_roles: ["system", "developer", "user", "assistant"],
        capabilities: { input: ["text", "image", "audio", "video", "pdf"] },
      },
    },
  ]
  for (const each of cases) {
    const draft = fromProviderConfig(config({ main: each.model }))
    assert.deepEqual(toProviderConfig(draft).models?.main, each.want, each.name)
    assert.equal(
      draft.modelConfigs.main.reasoning_efforts,
      each.model?.reasoning_efforts?.join(", "),
      each.name
    )
  }
})

test("model description can be added, cleared and preserved while editing other fields", () => {
  for (const each of [
    { before: undefined, after: undefined },
    { before: "Fast extraction", after: "Fast extraction" },
    { before: undefined, after: "Careful code review" },
    { before: "Fast extraction", after: "" },
  ]) {
    const draft = fromProviderConfig(
      config({ main: { description: each.before } })
    )
    draft.modelConfigs.main.description = each.after
    draft.modelConfigs.main.display_name = "Renamed"
    assert.equal(toProviderConfig(draft).models?.main?.description, each.after)
  }
})

test("capacity input keeps raw text until submit and invalid input stays dirty", () => {
  const baseline = fromProviderConfig(config({ main: null }))
  const cases = [
    { raw: "1.5K", value: 1500 },
    { raw: "1M", value: 1000000 },
    { raw: "0", value: undefined },
    { raw: " ", value: undefined },
    { raw: "-1", error: "negative" },
    { raw: "12KK", error: "invalid" },
    { raw: "1.0001K", error: "fractional" },
    { raw: "9007199254740992", error: "unsafe" },
  ]
  for (const each of cases) {
    const draft = structuredClone(baseline)
    draft.modelConfigs.main.context_window = each.raw
    assert.equal(isSameProviderDraft(draft, baseline), false, each.raw)
    assert.equal(draft.modelConfigs.main.context_window, each.raw)
    if (each.error) {
      assert.equal(
        getProviderModelIssues(draft, defaults).main.context_window,
        each.error
      )
      assert.throws(() => toProviderConfig(draft))
    } else
      assert.equal(
        toProviderConfig(draft).models?.main?.context_window,
        each.value
      )
  }
})

test("reasoning lists preserve arbitrary words and choose automatic from the effective list", () => {
  const cases = [
    { raw: undefined, efforts: ["low", "high"], automatic: "low" },
    {
      raw: "other, bespoke",
      efforts: ["other", "bespoke"],
      automatic: "bespoke",
    },
    { raw: "first, second", efforts: ["first", "second"], automatic: "first" },
    { raw: "", efforts: [], automatic: "" },
  ]
  for (const each of cases) {
    const model = {
      ...fromProviderModelConfig(null),
      reasoning_efforts: each.raw,
    }
    assert.deepEqual(getProviderModelReasoning(model, defaults), {
      efforts: each.efforts,
      automatic: each.automatic,
    })
  }
  for (const each of [
    { raw: "one, ,two", error: "empty" },
    { raw: "one,one ", error: "duplicate" },
  ])
    assert.deepEqual(parseReasoningEfforts(each.raw), {
      ok: false,
      error: each.error,
    })
})

test("alias edits retain every field, detect conflicts and serialize the new key", () => {
  const draft = fromProviderConfig(
    config({
      main: {
        thinking: false,
        capabilities: { input: [] },
        merge_message_roles: [],
        reasoning_efforts: ["bespoke"],
        default_reasoning_effort: "bespoke",
        display_name: "Main",
      },
      other: null,
    })
  )
  for (const each of [
    { alias: "other", issue: "duplicate" },
    { alias: "a/b", issue: "invalid" },
    { alias: "", issue: "required" },
  ]) {
    draft.modelAliases.main = each.alias
    assert.equal(getProviderModelIssues(draft, defaults).main.alias, each.issue)
  }
  draft.modelAliases.main = " renamed "
  const saved = toProviderConfig(draft)
  assert.equal(saved.models?.main, undefined)
  assert.deepEqual(saved.models?.renamed, {
    thinking: false,
    capabilities: { input: [] },
    merge_message_roles: [],
    reasoning_efforts: ["bespoke"],
    default_reasoning_effort: "bespoke",
    display_name: "Main",
  })
})

test("editing only a local alias keeps the effective upstream model", () => {
  for (const each of [
    { model: null, upstream: "main" },
    { model: { upstream_model: "vendor/main" }, upstream: "vendor/main" },
  ]) {
    const draft = fromProviderConfig(config({ main: each.model }))
    const renamed = changeProviderModelAlias(draft, "main", "friendly")
    const saved = toProviderConfig(renamed)
    assert.equal(saved.models?.friendly?.upstream_model, each.upstream)
    assert.equal(
      fromProviderConfig(saved).modelConfigs.friendly.upstream_model,
      each.upstream
    )
    assert.equal(draft.modelAliases.main, "main")
  }
})

test("fetch selection preserves configured advanced fields and invalid raw input", () => {
  const draft = fromProviderConfig(
    config({
      main: {
        thinking: false,
        reasoning_efforts: [],
        capabilities: { input: [] },
      },
      manual: null,
      remove: null,
    })
  )
  draft.modelConfigs.main.context_window = "1."
  draft.modelAliases.main = "renamed"
  const next = applyFetchedModelSelection(
    draft,
    {
      main: { thinking: true, context_window: 128000 },
      new: { context_window: 64000 },
      remove: null,
    },
    ["main", "new"]
  )
  assert.deepEqual(next.models, ["main", "manual", "new"])
  assert.deepEqual(next.modelConfigs.main, draft.modelConfigs.main)
  assert.equal(next.modelAliases.main, "renamed")
  assert.equal(next.modelConfigs.new.context_window, "64000")
})

test("manual models retain upstream IDs and allocate distinct aliases", () => {
  const cases = [
    { text: "a, b a", aliases: ["a", "b"], upstream: undefined },
    {
      text: "vendor/model",
      aliases: ["vendor-model"],
      upstream: "vendor/model",
    },
    {
      text: "vendor-model vendor/model",
      aliases: ["vendor-model", "vendor-model-2"],
      upstream: undefined,
    },
  ]
  for (const each of cases) {
    const draft = addManualModels(fromProviderConfig(config()), each.text)
    assert.deepEqual(Object.values(draft.modelAliases), each.aliases)
    if (each.upstream)
      assert.equal(
        draft.modelConfigs[draft.models[0]].upstream_model,
        each.upstream
      )
  }
})

test("removed models can be restored without changing aliases, fields or default row references", () => {
  for (const source of ["manual", "fetch"] as const) {
    const draft = fromProviderConfig(
      config({
        main: {
          upstream_model: "vendor/main",
          thinking: false,
          reasoning_efforts: [],
          context_window: 128000,
        },
        other: null,
      })
    )
    const defaultModelID = "main"
    const removed = { ...draft, models: ["other"] }
    const restored =
      source === "manual"
        ? addManualModels(removed, "main")
        : applyFetchedModelSelection(removed, { main: { thinking: true } }, [
            "main",
          ])
    assert.deepEqual(restored.models, ["main", "other"], source)
    assert.equal(restored.modelAliases[defaultModelID], "main", source)
    assert.deepEqual(
      restored.modelConfigs.main,
      draft.modelConfigs.main,
      source
    )
    assert.equal(isSameProviderDraft(restored, draft), true, source)
  }
})

test("provider connection conversion trims values and omits empty endpoint overrides", () => {
  const draft = fromProviderConfig({
    ...config({ b: null, a: null }),
    protocol: undefined,
    endpoints: { claude: " https://other.example/messages " },
  })
  assert.equal(draft.protocol, "openai_responses")
  assert.deepEqual(draft.models, ["a", "b"])
  draft.endpoints.openai_chat = " "
  assert.deepEqual(toProviderConfig(draft).endpoints, {
    claude: "https://other.example/messages",
  })
})

test("headers round trip, skip empty names and keep empty values", () => {
  const saved: ProviderConfig = {
    ...config({ m: {} }),
    headers: { "X-Title": "MyTool", "Session-Id": "" },
  }
  const sortedRows = [
    { name: "Session-Id", value: "" },
    { name: "X-Title", value: "MyTool" },
  ]
  const cases: {
    name: string
    saved: ProviderConfig
    wantRows: { name: string; value: string }[]
    added: { name: string; value: string }[]
    want: Record<string, string> | undefined
  }[] = [
    {
      name: "saved_headers_sorted_by_name",
      saved,
      wantRows: sortedRows,
      added: [],
      want: saved.headers,
    },
    {
      name: "blank_names_skipped_and_names_trimmed",
      saved,
      wantRows: sortedRows,
      added: [
        { name: "  ", value: "x" },
        { name: " X-Team ", value: "infra" },
      ],
      want: { "Session-Id": "", "X-Title": "MyTool", "X-Team": "infra" },
    },
    {
      name: "no_rows_omits_headers",
      saved: config({ m: {} }),
      wantRows: [],
      added: [],
      want: undefined,
    },
    {
      name: "only_blank_rows_omit_headers",
      saved: config({ m: {} }),
      wantRows: [],
      added: [{ name: " ", value: "" }],
      want: undefined,
    },
  ]
  for (const each of cases) {
    const draft = fromProviderConfig(each.saved)
    assert.deepEqual(draft.headers, each.wantRows, each.name)
    const baseline = structuredClone(draft)
    draft.headers.push(...each.added)
    const provider = toProviderConfig(draft)
    assert.deepEqual(provider.headers, each.want, each.name)
    assert.equal("headers" in provider, each.want !== undefined, each.name)
    assert.equal(
      isSameProviderDraft(draft, baseline),
      each.added.length === 0,
      each.name
    )
  }
})

test("provider IDs and model groups use existing public rules", () => {
  for (const each of [
    { id: "", want: undefined },
    { id: "a/b", want: "invalid" },
    { id: "..", want: "invalid" },
    { id: " a ", want: "duplicate" },
    { id: "valid_1.a", want: undefined },
  ])
    assert.equal(getProviderIDIssue(each.id, ["a"]), each.want)
  assert.deepEqual(
    groupProviderModels({ "gpt-a": null, "gpt-b": null, other: null }),
    [
      { name: "gpt", modelIDs: ["gpt-a", "gpt-b"] },
      { name: "", modelIDs: ["other"] },
    ]
  )
})

test("saving a provider preserves both reasoning rejection keyword lists", () => {
  for (const keywords of [undefined, ["cannot decode reasoning"]]) {
    const original: ProviderConfig = {
      id: "gateway",
      base_url: "https://example.invalid",
      api_key: "",
      clear_reasoning_on_errors: ["-4003"],
      models: { model: { clear_reasoning_on_errors: keywords } },
    }
    const draft = fromProviderConfig(original)
    draft.baseURL = "https://other.example.invalid"
    const saved = toProviderConfig(draft)
    assert.deepEqual(saved.clear_reasoning_on_errors, ["-4003"])
    assert.deepEqual(saved.models?.model?.clear_reasoning_on_errors, keywords)
  }
})

test("provider failure identifies an Agent's model reference", () => {
  for (const [message, expected] of [
    [
      '/tmp/config/agents/reviewer.yaml: model "demo" is not configured in provider "work"',
      { agent: "reviewer", model: "work/demo" },
    ],
    [
      'C:\\config\\agents\\reviewer.yml: compact_model: model "summary" is not configured in provider "work"',
      { agent: "reviewer", model: "work/summary" },
    ],
    ['default model "work/demo" is not configured', undefined],
  ] as const) {
    assert.deepEqual(
      getProviderAgentModelReference(new Error(message)),
      expected
    )
  }
})

test("only explicit default changes or renaming the latest default affect provider writes", () => {
  const before = fromProviderConfig(config({ "vendor/first": {}, second: {} }))
  const renamed = changeProviderModelAlias(before, "vendor/first", "renamed")
  const removed = { ...before, models: ["second"] }
  for (const [draft, selection, latest, expected] of [
    [before, "", "fake/vendor/first", {}],
    [renamed, "", "fake/second", {}],
    [renamed, "", "fake/vendor/first", { defaultModel: "fake/renamed" }],
    [renamed, "second", "other/model", { defaultModel: "fake/second" }],
    [removed, "", "fake/vendor/first", { removed: true }],
    [removed, "", "other/model", {}],
  ] as const) {
    assert.deepEqual(
      getProviderDefaultModelUpdate(draft, selection, latest),
      expected
    )
  }
})
