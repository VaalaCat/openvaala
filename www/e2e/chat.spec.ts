import {
  chooseExternalModel,
  expect,
  getMessages,
  startConversation,
  test,
} from "./fixture"

test(
  "send_streams_markdown_and_keeps_history",
  { tag: "@p0" },
  async ({ page, fixture }) => {
    // 1. 排一段逐字吐出的 Markdown 回复，在新对话页发送。
    await fixture.replies({
      heldTextChunks: [
        "# 流式标题\n\n",
        "- 第一项\n- 第二项\n\n回复到这里结束。",
      ],
    })
    await fixture.openApp(page)
    await startConversation(page, "你好")
    // 2. 标题先出现，侧栏列表里已经有这个对话，结尾还没吐出来；之后整段按 Markdown 显示。
    const messages = getMessages(page)
    await expect(
      messages.getByRole("heading", { name: "流式标题" })
    ).toBeVisible()
    await expect(page.getByRole("link", { name: /^你好/ })).toBeVisible()
    await fixture.finishHeldReply()
    await expect(messages.getByText("回复到这里结束。")).toBeVisible()
    await expect(
      messages.getByRole("listitem").filter({ hasText: "第二项" })
    ).toBeVisible()
    // 3. 刷新后历史还在。
    await page.reload()
    await expect(
      messages.getByRole("heading", { name: "流式标题" })
    ).toBeVisible()
    await expect(messages.getByText("你好", { exact: true })).toBeVisible()
    await expect(messages.getByText("回复到这里结束。")).toBeVisible()
  }
)

test("chooses_an_external_agent_and_starts_a_conversation", async ({
  page,
  fixture,
}) => {
  await fixture.withExternalAgent([], async () => {
    await fixture.openApp(page)
    await chooseExternalModel(page)
    await startConversation(page, "默认 ACP")
    await expect(
      getMessages(page).getByText("OK", { exact: true })
    ).toBeVisible()
  })
})
