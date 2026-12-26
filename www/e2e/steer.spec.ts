import {
  expect,
  getComposer,
  getMessages,
  startConversation,
  test,
} from "./fixture"

// 显式点击排队按钮，主发送仍使用 steer。
async function queue(page: import("@playwright/test").Page, text: string) {
  await getComposer(page).fill(text)
  await page.getByRole("button", { name: "排队", exact: true }).click()
  await expect(getComposer(page)).toHaveValue("")
}

test(
  "direct_send_queue_join_prioritize_and_stop",
  { tag: "@p0" },
  async ({ page, fixture }) => {
    await fixture.replies({ text: "第一轮生成中", hold: true })
    await fixture.openApp(page)
    await startConversation(page, "开始")
    const messages = getMessages(page)
    await expect(messages.getByText("第一轮生成中")).toBeVisible()
    await expect(
      page.getByRole("button", { name: "中断", exact: true })
    ).toBeVisible()
    await getComposer(page).fill("补充一句")
    await expect(
      page.getByRole("button", { name: "中断", exact: true })
    ).toHaveCount(0)
    await getComposer(page).press("Enter")
    const pending = page.getByRole("region", { name: "待处理", exact: true })
    await expect(pending.getByText("补充一句", { exact: true })).toBeVisible()
    await queue(page, "加入的一句")
    await pending
      .locator("[data-pending-input]")
      .filter({ hasText: "加入的一句" })
      .getByRole("button", { name: "加入当前轮" })
      .click()
    await expect(
      pending
        .locator("[data-pending-input]")
        .filter({ hasText: "加入的一句" })
        .getByRole("button", { name: "加入当前轮" })
    ).toHaveCount(0)
    await expect(
      page.locator('[data-sonner-toast][data-type="success"]')
    ).toHaveCount(0)
    await queue(page, "普通排队")
    await queue(page, "优先的一句")
    await fixture.replies({ text: "优先这一轮生成中", hold: true })
    await pending
      .locator("[data-pending-input]")
      .filter({ hasText: "优先的一句" })
      .getByRole("button", { name: "待处理消息的更多操作" })
      .click()
    await page.getByRole("menuitem", { name: "插队", exact: true }).click()
    await expect(
      messages.getByText("这一轮已中断", { exact: true })
    ).toHaveCount(1)
    await expect(messages.getByText("优先这一轮生成中")).toBeVisible()
    await expect(
      messages.getByText("优先的一句", { exact: true })
    ).toBeVisible()
    // 新轮启动时即读取同批补充，显示在历史而非等待模型调用结束。
    await expect(messages.getByText("补充一句", { exact: true })).toBeVisible()
    await page.getByRole("button", { name: "中断", exact: true }).click()
    await expect(messages.getByText("普通排队", { exact: true })).toBeVisible()
    await expect(pending).toHaveCount(0)
  }
)
