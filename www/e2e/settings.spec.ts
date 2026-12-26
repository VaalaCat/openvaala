import { expect, getMessages, startConversation, test } from "./fixture"

test("searches archived conversations, opens history, restores and deletes", async ({
  page,
  fixture,
}) => {
  await fixture.replies({ text: "归档对话的历史回复" })
  await fixture.openApp(page)
  await startConversation(page, "归档验收对话")
  const row = page.locator(
    `[data-conversation-id="${page.url().split("/c/")[1]}"]`
  )
  await expect(getMessages(page).getByText("归档对话的历史回复")).toBeVisible()
  async function archiveFromSidebar() {
    await row.getByRole("button", { name: /的更多操作/ }).click()
    await page.getByRole("menuitem", { name: "归档", exact: true }).click()
    await expect(row).toHaveCount(0)
  }
  await archiveFromSidebar()
  await page.getByRole("link", { name: "设置", exact: true }).click()
  await page.getByRole("tab", { name: "归档对话", exact: true }).click()
  const archive = page.getByRole("region", { name: "归档对话" })
  const search = page.getByRole("textbox", { name: "搜索归档对话" })
  await search.fill("归档验收")
  await expect(page).toHaveURL(
    (url) => url.searchParams.get("archived_q") === "归档验收"
  )
  const archived = archive
    .getByRole("listitem")
    .filter({ hasText: "归档验收对话" })
  await archived.getByRole("link", { name: "归档验收对话" }).click()
  await expect(getMessages(page).getByText("归档对话的历史回复")).toBeVisible()
  await page.goBack()
  await expect(search).toHaveValue("归档验收")
  await archived.getByRole("button", { name: /的更多操作/ }).click()
  await page.getByRole("menuitem", { name: "取消归档", exact: true }).click()
  await expect(row.getByRole("link")).toBeVisible()
  await archiveFromSidebar()
  await archived.getByRole("button", { name: /的更多操作/ }).click()
  await page.getByRole("menuitem", { name: "删除", exact: true }).click()
  await page
    .getByRole("alertdialog")
    .getByRole("button", { name: "删除", exact: true })
    .click()
  await expect(archived).toHaveCount(0)
})
