export type DraftBaselineRules<Saved, Draft> = {
  readDraft(saved: Saved): Draft
  isSameDraft(a: Draft, b: Draft): boolean
}

export type DraftBaselineState<Saved, Draft> = {
  baseline: Saved
  draft: Draft
  revision: number
}

export function createDraftBaseline<Saved, Draft>(
  saved: Saved,
  rules: DraftBaselineRules<Saved, Draft>
): DraftBaselineState<Saved, Draft> {
  return { baseline: saved, draft: rules.readDraft(saved), revision: 0 }
}

export function isDraftDirty<Saved, Draft>(
  state: DraftBaselineState<Saved, Draft>,
  rules: DraftBaselineRules<Saved, Draft>
) {
  return !rules.isSameDraft(state.draft, rules.readDraft(state.baseline))
}

// 服务器快照只比较表单能改的值；原始配置仍可用于下一次写入。
export function isSameSavedDraft<Saved, Draft>(
  a: Saved,
  b: Saved,
  rules: DraftBaselineRules<Saved, Draft>
) {
  return rules.isSameDraft(rules.readDraft(a), rules.readDraft(b))
}

// 保存中不算冲突：保存会同时刷新多个查询，详情可能先于提交新基线返回
export function isDraftStale<Saved, Draft>(
  state: DraftBaselineState<Saved, Draft>,
  saved: Saved,
  dirty: boolean,
  pending: boolean,
  rules: DraftBaselineRules<Saved, Draft>
) {
  return dirty && !pending && !isSameSavedDraft(saved, state.baseline, rules)
}

export function replaceBaseline<Saved, Draft>(
  state: DraftBaselineState<Saved, Draft>,
  next: Saved,
  rules: DraftBaselineRules<Saved, Draft>
): DraftBaselineState<Saved, Draft> {
  return {
    baseline: next,
    draft: rules.readDraft(next),
    revision: state.revision + 1,
  }
}

export function adoptLatestSaved<Saved, Draft>(
  state: DraftBaselineState<Saved, Draft>,
  saved: Saved,
  pending: boolean,
  rules: DraftBaselineRules<Saved, Draft>
) {
  if (
    pending ||
    isDraftDirty(state, rules) ||
    sameDraftJSON(saved, state.baseline)
  ) {
    return state
  }
  return replaceBaseline(state, saved, rules)
}

// 比较表单的可序列化数据；对象字段的写入顺序不算修改。
export function sameDraftJSON(a: unknown, b: unknown): boolean {
  const normalize = (_key: string, value: unknown): unknown =>
    value && typeof value === "object" && !Array.isArray(value)
      ? Object.fromEntries(
          Object.entries(value).sort(([a], [b]) => a.localeCompare(b))
        )
      : value
  return JSON.stringify(a, normalize) === JSON.stringify(b, normalize)
}

// 用同一种比较处理已保存配置及其表单表示。
export function draftBaselineRules<Saved, Draft>(
  readDraft: (saved: Saved) => Draft
): DraftBaselineRules<Saved, Draft> {
  return { readDraft, isSameDraft: sameDraftJSON }
}

// 写入前读到另一处保存的新配置，不提交原草稿。
export class StaleSettingsDraftError extends Error {}
