import type { Locator, Page } from "@playwright/test"
import {
  expect,
  getMessages,
  openTurnRaw,
  startConversation,
  test,
} from "./fixture"

// 子 Agent 的标签页面板：在当前区域新开，是最后一个标签页面板。
function getSubAgentPanel(page: Page): Locator {
  return page.locator('.flexlayout__tab[role="tabpanel"]').last()
}

test(
  "sub_agent_appears_in_tree_and_opens_read_only",
  { tag: "@p1" },
  async ({ page, fixture }) => {
    // 1. 主 Agent 调 spawn_agent 委派 helper，之后主 Agent 和子 Agent 的请求都回 ok。
    await fixture.replies({
      tool: "spawn_agent",
      arguments: JSON.stringify({
        task_name: "helper",
        message: "帮主 Agent 看一下",
      }),
    })
    await fixture.openApp(page)
    await startConversation(page, "派一个子 Agent")
    await expect(
      getMessages(page).getByText("ok", { exact: true }).first()
    ).toBeVisible()
    await openTurnRaw(getMessages(page).locator("[data-turn-id]").last())
    // 2. 右栏「Agent」页签的树里出现 helper，等它跑完。
    await page.getByRole("tab", { name: "Agent", exact: true }).click()
    const helper = page
      .getByRole("tabpanel", { name: "Agent", exact: true })
      .getByRole("link", { name: /helper/ })
    await expect(helper).toBeVisible()
    await expect(helper.getByRole("img", { name: "已完成" })).toBeVisible()
    // 3. 点进去：子 Agent 和主对话同在一个区域，仅显示只读的子 Agent 内容面板。
    await helper.click()
    await expect(page).toHaveURL(/\/sessions\/[^/]+$/)
    const areas = page.locator(".flexlayout__tabset")
    await expect(areas).toHaveCount(1)
    await expect(areas.getByRole("tab")).toHaveCount(2)
    const subAgent = getSubAgentPanel(page)
    await expect(subAgent.getByRole("textbox", { name: "消息" })).toHaveCount(0)
    await expect(
      page.locator('.flexlayout__tab[role="tabpanel"]').first()
    ).toBeHidden()
    const messages = subAgent.getByRole("region", { name: "消息" })
    await expect(messages.getByText("帮主 Agent 看一下")).toBeVisible()
    await expect(
      messages.getByRole("button", { name: /^展开(?:\s|$)/ })
    ).toHaveCount(0)
    await expect(messages.getByText("ok", { exact: true })).toHaveCount(1)
    await expect(messages.getByText("ok", { exact: true })).toBeVisible()
    await page.getByRole("tab", { name: "调试", exact: true }).click()
    await expect(
      page.getByText("选择一条记录查看调试数据", { exact: true })
    ).toBeVisible()
    await expect(page.locator("[data-debug-kind]")).toHaveCount(0)
  }
)
