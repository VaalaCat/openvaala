import { expect, getMessages, startConversation, test } from "./fixture"

test("single_tool_debug_keeps_call_result_association_and_disclosure_independent", async ({
  page,
  fixture,
}) => {
  // 1. 单个工具也有聚合标题，成员、参数和输出分层默认收起。
  await page.context().grantPermissions(["clipboard-read", "clipboard-write"])
  await fixture.replies(
    {
      tool: "bash",
      arguments: JSON.stringify({ command: "printf single-tool-inspection" }),
    },
    { text: "单工具检查完成" }
  )
  await fixture.openApp(page)
  await startConversation(page, "核对单工具调试")
  const turn = getMessages(page).locator("[data-turn-id]").last()
  await expect(turn.getByText("单工具检查完成", { exact: true })).toBeVisible()
  const tool = turn.locator("[data-item-key]").filter({ hasText: "执行" })
  const toggle = tool.locator(
    'button[aria-expanded]:has([data-item-title]):not([tabindex="-1"]):visible'
  )
  const group = turn.locator('[data-anchor-key^="group:"]')
  await expect(group).toBeVisible()
  await expect(group).toContainText("执行 1 次工具")
  await expect(
    group.getByRole("button", { name: "调试信息", exact: true })
  ).toHaveCount(0)
  await expect(toggle).toBeHidden()
  await group
    .locator(
      'button[aria-expanded="false"]:has([data-item-title]):not([tabindex="-1"]):visible'
    )
    .click()
  await expect(toggle).toBeVisible()
  await expect(toggle).toHaveAttribute("aria-expanded", "false")
  // 2. 桌面与窄屏复用同一调试入口，复制的数据包含真实调用与对应结果。
  for (const width of [1280, 390]) {
    await page.setViewportSize({ width, height: 844 })
    await tool.getByRole("button", { name: "调试信息", exact: true }).click()
    const debug = page.locator('[data-debug-kind="item"]')
    await expect(debug).toBeVisible()
    await debug.getByRole("button", { name: "复制", exact: true }).click()
    const data = JSON.parse(
      await page.evaluate(() => navigator.clipboard.readText())
    )
    expect(data.item.kind).toBe("tool_call")
    expect(data.result.kind).toBe("tool_result")
    expect(data.item.tool_call.call_id).toBe(data.result.tool_result.call_id)
    expect(data.item.tool_call.arguments).toContain("single-tool-inspection")
    expect(data).not.toHaveProperty("members")
    await page
      .getByRole("button", { name: "关闭对话详情", exact: true })
      .click()
    await expect(toggle).toHaveAttribute("aria-expanded", "false")
    await toggle.press("Enter")
    await expect(tool.locator("[data-output-block]")).toContainText(
      "single-tool-inspection"
    )
    await toggle.press("Space")
    await expect(toggle).toHaveAttribute("aria-expanded", "false")
  }
})
