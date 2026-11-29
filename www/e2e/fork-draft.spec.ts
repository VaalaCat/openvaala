import {
  expect,
  getMessages,
  getNewConversationLink,
  recordRequests,
  startConversation,
  startConversationAtCurrentLocation,
  test,
} from "./fixture"

test("sidebar_fork_draft_survives_reload_and_copies_history_on_send", async ({
  page,
  fixture,
}) => {
  const requests = recordRequests(page)
  await fixture.replies({ text: "来源对话的历史回复" })
  await fixture.openApp(page)
  await startConversation(page, "分叉草稿来源")
  const sourceID = page.url().split("/c/")[1]
  const messages = getMessages(page)
  await expect(messages.locator('[data-turn-status="completed"]')).toBeVisible()
  const rows = page.locator("[data-conversation-id]")
  const sourceRow = rows.filter({
    has: page.getByRole("link", { name: "分叉草稿来源", exact: true }),
  })
  await expect(sourceRow).toBeVisible()
  const rowCount = await rows.count()
  const writeBaseline = requests.length
  const draftWrites = () =>
    requests
      .slice(writeBaseline)
      .filter(
        ({ method }) =>
          method === "conversation/fork" || method === "conversation/create"
      )

  await sourceRow.getByRole("button", { name: /的更多操作/ }).click()
  await page.getByRole("menuitem", { name: "分叉", exact: true }).click()
  await expect(page).toHaveURL(/\/s\/[^/?]+\?fork_from=/)
  const draftURL = page.url()
  expect(new URL(draftURL).searchParams.get("fork_from")).toBe(sourceID)
  expect([...new URL(draftURL).searchParams]).toEqual([["fork_from", sourceID]])
  const chip = page.locator("[data-attachment-strip]")
  await expect(chip.getByText("分叉草稿来源", { exact: true })).toBeVisible()
  await expect(chip.getByText("分叉历史", { exact: true })).toBeVisible()
  await expect(rows).toHaveCount(rowCount)
  expect(draftWrites()).toHaveLength(0)

  await page.reload()
  await expect(page).toHaveURL(draftURL)
  await expect(chip.getByText("分叉草稿来源", { exact: true })).toBeVisible()
  await expect(chip.getByText("分叉历史", { exact: true })).toBeVisible()
  await expect(rows).toHaveCount(rowCount)
  expect(draftWrites()).toHaveLength(0)

  await getNewConversationLink(page).click()
  await expect(page).toHaveURL(/\/s\/[^/?]+$/)
  await expect(chip.getByText("分叉历史", { exact: true })).toHaveCount(0)
  await expect(rows).toHaveCount(rowCount)
  expect(draftWrites()).toHaveLength(0)
  await sourceRow.getByRole("button", { name: /的更多操作/ }).click()
  await page.getByRole("menuitem", { name: "分叉", exact: true }).click()
  await expect(chip.getByText("分叉历史", { exact: true })).toBeVisible()

  await startConversationAtCurrentLocation(page, "继续分叉草稿")
  expect(page.url().split("/c/")[1]).not.toBe(sourceID)
  await expect(
    messages.getByText("来源对话的历史回复", { exact: true })
  ).toBeVisible()
  await expect(messages.locator('[data-fork-origin="fork"]')).toHaveText(
    "从『分叉草稿来源』分叉"
  )
  await expect(rows).toHaveCount(rowCount + 1)
  expect(draftWrites()).toEqual([
    { method: "conversation/fork", conversationID: sourceID },
  ])
})
