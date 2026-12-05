import assert from "node:assert/strict"
import { test } from "node:test"
import { unified } from "unified"
import remarkParse from "remark-parse"
import {
  remarkReplyFiles,
  replyFilePrefix,
  parseReplyFileTarget,
} from "./reply-file-links"

test("only explicit Markdown file links become workspace targets", () => {
  const parser = unified().use(remarkParse)
  for (const [md, want] of [
    ["[a](src/a.go#L12)", { path: "src/a.go", line: 12 }],
    ["[range](src/a.go#L3-L9)", { path: "src/a.go", line: 3, endLine: 9 }],
    ["<file:///abs/a.go>", { path: "/abs/a.go" }],
    ["[build](Makefile)", { path: "Makefile" }],
    [
      "<file:///w/a%20b.go#L12-L20>",
      { path: "/w/a b.go", line: 12, endLine: 20 },
    ],
    ["[a](src/a.go:12:3)", { path: "src/a.go", line: 12, column: 3 }],
    ["`src/a.go`", null],
    ["file:///x", null],
    ["`v0.8.7-dev-34`", null],
    ["`file:///abs/a.go`", null],
    ["![photo](src/a.png)", null],
    ["[site](https://example.org/a.go)", null],
    ["[remote](file://other/a.go)", null],
    ["[reverse](a.go#L8-L2)", null],
    ["[zero](a.go#L0)", null],
  ] as const) {
    const tree = parser.parse(md)
    remarkReplyFiles()(tree)
    const para = tree.children[0]
    assert.equal(para.type, "paragraph")
    const node = para.children[0]
    const target =
      node.type === "link" && node.url.startsWith(replyFilePrefix)
        ? parseReplyFileTarget(
            decodeURIComponent(node.url.slice(replyFilePrefix.length))
          )
        : null
    assert.deepEqual(target && JSON.parse(JSON.stringify(target)), want, md)
  }
})
