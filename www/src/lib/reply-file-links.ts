// 显式文件链接先穿过 Streamdown 的 URL 过滤，再由工作区核对真实来源。
export const replyFilePrefix = "/__openvaala_reply_file__/"
interface MarkdownNode {
  type: string
  url?: string
  children?: MarkdownNode[]
}
export function remarkReplyFiles() {
  return function visit(node: MarkdownNode): void {
    if (node.type === "link" && node.url && parseReplyFileTarget(node.url))
      node.url = replyFilePrefix + encodeURIComponent(node.url)
    else node.children?.forEach(visit)
  }
}

export function parseReplyFileTarget(raw: string) {
  const match = raw.match(/(?::(\d+)(?::(\d+)|-(\d+))?|#L(\d+)(?:-L(\d+))?)$/)
  let path = match ? raw.slice(0, match.index) : raw
  const uri = path.startsWith("file:///")
  if (uri) path = path.slice(7)
  if (
    !path ||
    path.startsWith("//") ||
    /[?#:]/.test(path) ||
    path.startsWith("~")
  )
    return
  try {
    path = decodeURIComponent(path)
  } catch {
    return
  }
  if (
    !path ||
    path.includes(":") ||
    Array.from(path).some(
      (ch) => ch.charCodeAt(0) < 32 || ch.charCodeAt(0) === 127
    )
  )
    return
  const nums =
    match?.slice(1).map((n) => (n === undefined ? undefined : Number(n))) ?? []
  if (nums.some((n) => n !== undefined && (!Number.isSafeInteger(n) || n < 1)))
    return
  const [first, column, rangeEnd, start, hashEnd] = nums
  const endLine = rangeEnd ?? hashEnd
  const line = first ?? start
  if (endLine !== undefined && line !== undefined && endLine < line) return
  return { path, line, column, endLine }
}
