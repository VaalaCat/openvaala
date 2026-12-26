import type { Locator, Page } from "@playwright/test"
import { expect, openRightPanel, startConversation, test } from "./fixture"

// 标签栏里的标签按钮；右栏的页签也是 tab 角色，用 id 前缀区分
function getTabButtons(page: Page): Locator {
  return page.locator('[role="tab"][id^="flexlayout-tabbutton-"]')
}

// 分栏布局里的区域和各标签页的内容面板，按布局顺序排列
function getAreas(page: Page): Locator {
  return page.locator(".flexlayout__tabset")
}

// 右栏的页签内容也是 tabpanel 角色，用类名只取标签页的内容面板
function getTabPanels(page: Page): Locator {
  return page.locator('.flexlayout__tab[role="tabpanel"]')
}

// 面板里的输入框
function getPanelComposer(panel: Locator | Page): Locator {
  return panel.getByRole("textbox", { name: "消息" })
}

// 面板里的消息区
function getPanelMessages(panel: Locator | Page): Locator {
  return panel.getByRole("region", { name: "消息" })
}

// 在对话面板里输入 /btw 命令并发送
async function sendBtw(panel: Locator | Page, command: string): Promise<void> {
  await getPanelComposer(panel).fill(command)
  await getPanelComposer(panel).press("Enter")
}

test.describe("desktop", () => {
  test.use({ viewport: { width: 1280, height: 800 } })

  test("btw_opens_a_side_tab_in_the_same_area_with_only_its_own_turn", async ({
    page,
    fixture,
  }) => {
    // 1. 对话完成一轮后，输入 /btw 加问题。
    await fixture.replies({ text: "主对话回复" }, { text: "旁支回复" })
    await fixture.openApp(page)
    await startConversation(page, "主对话问题")
    const source = getTabPanels(page).first()
    await expect(getPanelMessages(source)).toContainText("主对话回复")
    const sourceURL = page.url()
    await sendBtw(source, "/btw 旁支问题")
    // 2. 旁支开在来源区域内并选中，来源的内容面板隐藏。
    await expect(getTabButtons(page).last()).toHaveText("旁支：旁支问题")
    await expect(getAreas(page)).toHaveCount(1)
    await expect(getAreas(page).locator(getTabButtons(page))).toHaveCount(2)
    await expect(getTabButtons(page).last()).toHaveAttribute(
      "aria-selected",
      "true"
    )
    const side = getTabPanels(page).last()
    await expect(source).toBeHidden()
    // 3. 旁支只显示分叉之后的内容：说明折叠成一行，问题和回复在，继承来的历史不在。
    const sideMessages = getPanelMessages(side)
    await expect(sideMessages).toContainText("旁支问题")
    await expect(sideMessages).toContainText("旁支回复")
    await expect(sideMessages).toContainText("客户端指令")
    const sideTurns = sideMessages.locator("[data-turn-id]")
    await expect(sideTurns).not.toContainText("主对话问题")
    await expect(sideTurns).not.toContainText("主对话回复")
    // 4. 消息列的第一行写明来源：和第一轮同在消息列里，左右边缘对齐，排在第一轮之前。
    const origin = sideMessages.locator(
      '[data-fork-origin="side-conversation"]'
    )
    await expect(origin).toHaveText("从『主对话问题』分出的旁支")
    // 5. 旁支选中时右栏 Agent 页签里的「主 Agent」是旁支自己的，没有页面可去，只是文字，不是链接。
    await openRightPanel(page)
    await page.getByRole("tab", { name: "Agent", exact: true }).click()
    const agents = page.getByRole("tabpanel", { name: "Agent", exact: true })
    await expect(agents.getByText("主 Agent", { exact: true })).toBeVisible()
    await expect(agents.getByRole("link", { name: "主 Agent" })).toHaveCount(0)
    // 6. 点「从『…』分出的旁支」切回来源标签页，地址不变；来源对话的「主 Agent」仍是链接。
    await origin
      .getByRole("button", { name: "从『主对话问题』分出的旁支" })
      .click()
    await expect(agents.getByRole("link", { name: "主 Agent" })).toBeVisible()
    await expect(getTabButtons(page).first()).toHaveAttribute(
      "aria-selected",
      "true"
    )
    await expect(page).toHaveURL(sourceURL)
    await expect(getPanelComposer(source)).toHaveValue("")
    await expect(getPanelMessages(source)).toContainText("主对话回复")
    await expect(getPanelMessages(source)).not.toContainText("旁支问题")
    await expect(getPanelMessages(source)).not.toContainText("旁支回复")
  })
})
