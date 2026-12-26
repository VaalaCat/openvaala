import {
  expect,
  getComposer,
  getMessages,
  startConversation,
  test,
} from "./fixture"

test(
  "two_pages_show_each_other_messages_live",
  { tag: "@p1" },
  async ({ page, browser, fixture }) => {
    // 1. 页面 A 建对话；页面 B 在另一个浏览器上下文里打开同一个对话。
    await fixture.openApp(page)
    await startConversation(page, "两个页面")
    await expect(
      getMessages(page).getByText("ok", { exact: true })
    ).toBeVisible()
    const otherContext = await browser.newContext({ locale: "zh-CN" })
    const other = await otherContext.newPage()
    await fixture.openApp(other)
    await other.goto(page.url())
    await expect(
      getMessages(other).getByText("两个页面", { exact: true })
    ).toBeVisible()
    // 2. A 发一条逐字吐出的回复：B 实时显示这条输入和回复。
    await fixture.replies({ text: "两边同时看到", chunkDelayMs: 50 })
    await getComposer(page).fill("从 A 发出")
    await getComposer(page).press("Enter")
    await expect(
      getMessages(other).getByText("从 A 发出", { exact: true })
    ).toBeVisible()
    await expect(getMessages(other).getByText("两边同时看到")).toBeVisible()
    await otherContext.close()
  }
)
