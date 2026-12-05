// 引用只带 Item ID 与摘录。按可见正文的顺序跨行内节点找第一次匹配，不改 React 管理的 DOM。
export function revealReplyExcerpt(item: HTMLElement, excerpt: string) {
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
  destination.scrollIntoView({ block: "center" })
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
}
