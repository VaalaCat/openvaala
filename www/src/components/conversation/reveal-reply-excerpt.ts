import { useEffect } from "react"
import type { WritableAtom } from "nanostores"
import type { ReplyTarget } from "@/lib/workspace/types"
import type { ViewItem } from "@/lib/api/conversation-items"
import type { ItemRow, MessageRow, ProcessGroupRow } from "@/lib/item-renderers"
import type { ConversationSync } from "@/lib/api/conversation-sync"

export function resolveRevealItem(
  items: readonly ViewItem[],
  id: string,
  hasEarlier: boolean
) {
  const view = items.find(({ item, key }) => item.id === id || key === id)
  const callID = view?.item.tool_result?.call_id
  if (!callID) return view
  return (
    items.find(({ item }) => item.tool_call?.call_id === callID) ??
    (hasEarlier ? undefined : view)
  )
}

type MessageItemLocation = {
  index: number
  row: ItemRow
  group?: ProcessGroupRow
}

export function findMessageItem(
  rows: readonly MessageRow[],
  key: string,
  fallback?: { target: ViewItem; isPresented: (view: ViewItem) => boolean }
): MessageItemLocation | undefined {
  let sameCall: MessageItemLocation | undefined
  let firstInTurn: MessageItemLocation | undefined
  for (const [index, entry] of rows.entries()) {
    if (entry.kind === "item") {
      if (
        entry.view.key === key &&
        (!fallback || fallback.isPresented(entry.view))
      )
        return { index, row: entry }
      continue
    }
    if (fallback && entry.turnID !== fallback.target.turnID) continue
    for (const content of entry.rows) {
      const group = content.kind === "group" ? content : undefined
      for (const row of content.kind === "group" ? content.rows : [content]) {
        if (fallback && !fallback.isPresented(row.view)) continue
        if (row.view.key === key) return { index, row, group }
        if (!fallback || !entry.turnID) continue
        firstInTurn ??= { index, row, group }
        const call = fallback.target.item.model_call_id
        const item = row.view.item
        if (
          call &&
          item.model_call_id === call &&
          ((item.kind === "message" && item.message?.from?.kind !== "user") ||
            item.kind === "tool_call" ||
            item.kind === "tool_result")
        )
          sameCall ??= { index, row, group }
      }
    }
  }
  return sameCall ?? firstInTurn
}

export async function loadRevealTargetPage(
  $target: WritableAtom<ReplyTarget | undefined>,
  target: ReplyTarget,
  getItems: () => readonly ViewItem[],
  loadEarlier: (() => Promise<boolean>) | undefined,
  isCancelled: () => boolean
) {
  if (loadEarlier) {
    const previous = getItems()
    if (!(await loadEarlier()) || getItems() !== previous) return
  }
  if (!isCancelled() && $target.get() === target) $target.set(undefined)
}

// 一次请求只补一页；新 Items 到达后两个视图都用同样的办法重新找目标。
export function useLoadRevealTarget(
  $target: WritableAtom<ReplyTarget | undefined>,
  target: ReplyTarget | undefined,
  missing: boolean,
  hasEarlier: boolean,
  items: readonly ViewItem[],
  sync: ConversationSync,
  loadEarlier: () => Promise<boolean>
) {
  useEffect(() => {
    if (!target || !missing) return
    let cancelled = false
    void loadRevealTargetPage(
      $target,
      target,
      sync.$items.get,
      hasEarlier ? loadEarlier : undefined,
      () => cancelled
    )
    return () => {
      cancelled = true
    }
  }, [$target, target, missing, hasEarlier, items, sync, loadEarlier])
}

// 引用只带 Item ID 与摘录。按可见正文的顺序跨行内节点找第一次匹配，不改 React 管理的 DOM。
export function revealReplyExcerpt(
  scroller: HTMLElement,
  item: HTMLElement,
  excerpt: string
) {
  const body = item.querySelector(".markdown-view") ?? item
  const walker = document.createTreeWalker(body, NodeFilter.SHOW_TEXT)
  const nodes: { node: Text; start: number }[] = []
  let text = ""
  for (let n = walker.nextNode(); n; n = walker.nextNode()) {
    if (
      !n.textContent ||
      n.parentElement?.closest(
        'button:not(.text-link), [aria-hidden="true"], [hidden]'
      )
    )
      continue
    nodes.push({ node: n as Text, start: text.length })
    text += n.textContent
  }
  const start = excerpt ? text.indexOf(excerpt) : -1
  const range = document.createRange()
  let matched = false
  if (start >= 0 && CSS.highlights) {
    const end = start + excerpt.length
    const first = nodes.findLast((n) => n.start <= start)!,
      last = nodes.findLast((n) => n.start < end)!
    range.setStart(first.node, start - first.start)
    range.setEnd(last.node, end - last.start)
    matched = true
  }
  const destination = matched ? range.startContainer.parentElement! : item
  const rect = destination.getBoundingClientRect()
  scroller.scrollTop +=
    rect.top -
    scroller.getBoundingClientRect().top +
    (Math.min(rect.height, scroller.clientHeight) - scroller.clientHeight) / 2
  const viewportTop = scroller.getBoundingClientRect().top
  const visible = destination.getBoundingClientRect()
  if (
    visible.bottom <= viewportTop ||
    visible.top >= viewportTop + scroller.clientHeight
  )
    return
  const name = "reference-source"
  const highlight = matched
    ? (CSS.highlights.get(name) ?? new Highlight())
    : undefined
  if (highlight) {
    highlight.add(range)
    CSS.highlights.set(name, highlight)
  }
  const frames = matched
    ? [
        { "--reference-flash": "32%", offset: 0 },
        { "--reference-flash": "32%", offset: 0.55 },
        { "--reference-flash": "0%" },
      ]
    : [
        { backgroundColor: "var(--reference-flash-color)", offset: 0 },
        { backgroundColor: "var(--reference-flash-color)", offset: 0.55 },
        { backgroundColor: "transparent" },
      ]
  const animation = item.animate(frames, 1800)
  void animation.finished
    .finally(() => {
      if (highlight) {
        highlight.delete(range)
        if (!highlight.size) CSS.highlights.delete(name)
      }
    })
    .catch(() => {})
  return destination
}
