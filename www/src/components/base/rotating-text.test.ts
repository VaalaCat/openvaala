import assert from "node:assert/strict"
import { test } from "node:test"
import * as React from "react"
import { renderToStaticMarkup } from "react-dom/server"
import { RotatingText } from "./rotating-text"

test("首次展示时只让整段模式的每个字素从下方滚入", (t) => {
  Object.assign(globalThis, { React })
  t.after(() => Reflect.deleteProperty(globalThis, "React"))
  for (const [mode, entering] of [
    [undefined, 0],
    ["replace", 2],
  ] as const) {
    const markup = renderToStaticMarkup(
      React.createElement(RotatingText, {
        text: "读取",
        transitionKey: "read_file",
        mode,
      })
    )
    assert.equal(
      (markup.match(/opacity:0;transform:translateY\(100%\)/g) ?? []).length,
      entering
    )
  }
})
