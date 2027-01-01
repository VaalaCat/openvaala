import assert from "node:assert/strict"
import { test } from "node:test"
import { atom } from "nanostores"
import type { ReplyTarget } from "@/lib/workspace/types"
import type { ViewItem } from "@/lib/api/conversation-items"
import { loadRevealTargetPage, findMessageItem } from "./reveal-reply-excerpt"

function view(key: string, call?: string): ViewItem {
  return {
    key,
    turnID: "turn",
    isStreaming: false,
    item: { id: key, kind: "message", turn_id: "turn", model_call_id: call },
  }
}

test("已加载的隐藏记录定位到同次请求，再回退到本轮首条可见记录", () => {
  const first = view("user")
  const hidden = {
    ...view("hidden", "call"),
    item: { ...view("hidden", "call").item, kind: "reasoning" as const },
  }
  const reply = view("reply", "call")
  const earlierThought = { ...hidden, key: "earlier-thought" }
  for (const [target, candidates, key] of [
    [hidden, [first, earlierThought, reply], "reply"],
    [hidden, [first, earlierThought], "user"],
    [hidden, [first], "user"],
    [hidden, [], undefined],
    [reply, [first, reply], "reply"],
  ] as const) {
    const resolved = findMessageItem(
      [
        {
          kind: "turn",
          turnID: "turn",
          key: "turn",
          items: [...candidates, hidden],
          rows: candidates.map((view) => ({ kind: "item", view })),
        },
      ],
      target.key,
      { target, isPresented: () => true }
    )
    assert.equal(resolved?.row.view.key, key)
  }
})

test("补页失败保留定位目标，成功补页后交回新一批记录", async () => {
  for (const [loaded, changed, keep] of [
    [false, false, true],
    [true, true, true],
    [true, false, false],
  ] as const) {
    const target = { itemID: "old", excerpt: "" }
    const $target = atom<ReplyTarget | undefined>(target)
    let items: ViewItem[] = []
    await loadRevealTargetPage(
      $target,
      target,
      () => items,
      async () => {
        if (changed) items = [view("old")]
        return loaded
      },
      () => false
    )
    assert.equal($target.get(), keep ? target : undefined)
  }
})
