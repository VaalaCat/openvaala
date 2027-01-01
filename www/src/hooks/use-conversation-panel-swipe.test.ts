import assert from "node:assert/strict"
import { test } from "node:test"
import {
  drawerSettleDuration,
  getConversationSwipeIntent,
  shouldOpenConversationPanel,
} from "./use-conversation-panel-swipe"

test("抽屉快甩按剩余距离收尾，慢拖不加速", () => {
  for (const [distance, velocity, duration] of [
    [180, 0.49, 250],
    [180, 1, 180],
    [80, -1, 120],
    [300, 1, 250],
  ] as const)
    assert.equal(drawerSettleDuration(distance, velocity), duration)
})

test("对话抽屉按起始状态用三分之一门槛，快甩按方向停靠", () => {
  for (const [description, distance, velocity, wasOpen, expected] of [
    ["打开差 1px", 99, 0, false, false],
    ["打开恰好三分之一", 100, 0, false, true],
    ["关闭差 1px", 201, 0, true, true],
    ["关闭恰好三分之一", 200, 0, true, false],
    ["未到门槛，向外快甩", 60, 0.5, false, true],
    ["未到门槛，向内快甩", 250, -0.5, true, false],
  ] as const) {
    assert.equal(
      shouldOpenConversationPanel(distance, 300, velocity, wasOpen),
      expected,
      description
    )
  }
})

test("侧栏识别斜向横滑并让过竖滑", () => {
  for (const [dx, dy, expected] of [
    [12, 7, "horizontal"],
    [-12, 10, "horizontal"],
    [7, 12, "vertical"],
    [11, 11, "pending"],
    [10, 0, "pending"],
  ] as const)
    assert.equal(getConversationSwipeIntent(dx, dy), expected)
})
