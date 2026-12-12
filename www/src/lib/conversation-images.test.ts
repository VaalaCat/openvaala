import assert from "node:assert/strict"
import { test } from "node:test"
import type { Item } from "./api/protocol.gen"
import {
  getConversationImages,
  parseMarkdownImageAddress,
} from "./conversation-images"
import { getMessageRows } from "./item-renderers"

test("Markdown image addresses distinguish Executor paths from browser URLs", () => {
  for (const [address, expected] of [
    ["/tmp/result.png", { kind: "file", path: "/tmp/result.png" }],
    ["./images/result.png", { kind: "file", path: "./images/result.png" }],
    [
      "file:///tmp/chart%20one.png",
      { kind: "file", path: "/tmp/chart one.png" },
    ],
    [
      "file://localhost/tmp/result.png",
      { kind: "file", path: "/tmp/result.png" },
    ],
    [
      "https://example.test/chart.png",
      { kind: "web", url: "https://example.test/chart.png" },
    ],
    [
      "http://example.test/chart.png",
      { kind: "web", url: "http://example.test/chart.png" },
    ],
    [
      "data:image/png;base64,AAAA",
      { kind: "web", url: "data:image/png;base64,AAAA" },
    ],
    ["file://other-host/tmp/result.png", undefined],
    ["file:/tmp/result.png", undefined],
    ["file:///tmp/%GG.png", undefined],
    ["ftp://example.test/result.png", undefined],
    ["//example.test/result.png", undefined],
  ] as const)
    assert.deepEqual(parseMarkdownImageAddress(address), expected, address)
})

test("getConversationImages follows the order of loaded message rows", async (t) => {
  const src = "https://example.test/shared.png"
  const user: Item = {
    id: "user",
    turn_id: "turn",
    kind: "message",
    message: {
      from: { kind: "user", id: "user" },
      to: null,
      content: [
        { kind: "text", text: { text: `![plain user text](${src})` } },
        { kind: "image", image: { data_url: src } },
      ],
    },
  }
  const reply: Item = {
    id: "reply",
    turn_id: "turn",
    model_call_id: "model",
    kind: "message",
    message: {
      from: null,
      to: null,
      content: [
        {
          kind: "text",
          text: {
            text: `\`![not an image](${src})\`\n\n![duplicate](${src})\n\n![duplicate](${src})`,
          },
        },
        { kind: "image", image: { data_url: src, alt: "reply attachment" } },
      ],
    },
  }
  const call: Item = {
    id: "call",
    turn_id: "turn",
    kind: "tool_call",
    tool_call: { call_id: "read", name: "read_file", arguments: "{}" },
  }
  const result: Item = {
    id: "result",
    turn_id: "turn",
    kind: "tool_result",
    tool_result: {
      call_id: "read",
      images: [null, { data_url: src, alt: "tool image" }],
    },
  }
  const skill: Item = {
    id: "skill",
    turn_id: "turn",
    kind: "tool_call",
    tool_call: { call_id: "skill", name: "get_skill", arguments: "{}" },
  }
  const skillResult: Item = {
    id: "skill-result",
    turn_id: "turn",
    kind: "tool_result",
    tool_result: { call_id: "skill", content: `![skill diagram](${src})` },
  }

  for (const { name, items, alts, toolImageKey } of [
    { name: "empty", items: [], alts: [] },
    {
      name: "user attachment, not Markdown",
      items: [user],
      alts: ["Unnamed image"],
    },
    {
      name: "paired tool belongs at call, not result",
      items: [user, call, reply, result],
      alts: [
        "Unnamed image",
        "tool image",
        "duplicate",
        "duplicate",
        "reply attachment",
      ],
      toolImageKey: "call:tool:1",
    },
    {
      name: "orphan result remains in place",
      items: [result, reply],
      alts: ["tool image", "duplicate", "duplicate", "reply attachment"],
      toolImageKey: "result:tool:1",
    },
    {
      name: "tool card Markdown",
      items: [skill, skillResult],
      alts: ["skill diagram"],
    },
  ]) {
    await t.test(name, () => {
      const rows = getMessageRows(
        items.map((item) => ({
          key: item.id,
          turnID: item.turn_id,
          isStreaming: false,
          item,
        }))
      )
      const images = getConversationImages(rows, "Unnamed image")
      assert.deepEqual(
        images.map((image) => image.alt),
        alts
      )
      assert.ok(images.every((image) => image.src === src))
      assert.equal(
        new Set(images.map((image) => image.key)).size,
        images.length
      )
      if (toolImageKey)
        assert.equal(
          images.find((image) => image.alt === "tool image")?.key,
          toolImageKey
        )
    })
  }
})
