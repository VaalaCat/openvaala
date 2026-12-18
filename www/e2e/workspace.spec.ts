import { readFile } from "node:fs/promises"
import path from "node:path"
import type { BrowserElementInfo } from "../src/lib/api/protocol.gen"
import type { Locator, Page } from "@playwright/test"
import {
  expect,
  getComposer,
  getNewConversationLink,
  getFirstVisibleTurn,
  getMessages,
  loadEarlierTurnsUntilFirst,
  openRightPanel,
  recordRequests,
  startConversation,
  test,
} from "./fixture"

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

// 打开区域标签栏右端「+」按钮的菜单
async function openAreaMenu(area: Locator): Promise<void> {
  await area.getByRole("button", { name: "区域操作", exact: true }).click()
}

// 向右分栏，新区域里是一个新终端
async function splitRight(page: Page, area: Locator): Promise<void> {
  await openAreaMenu(area)
  await page.getByRole("menuitem", { name: "向右分栏", exact: true }).click()
}

// 标签页面板里的输入框
function getPanelComposer(panel: Locator): Locator {
  return panel.getByRole("textbox", { name: "消息" })
}

// 标签页面板里的消息区
function getPanelMessages(panel: Locator): Locator {
  return panel.getByRole("region", { name: "消息" })
}

// 终端的屏幕：xterm 的 DOM 渲染把每一行画成一个元素
function getTerminalScreen(page: Page): Locator {
  return page.locator(".xterm-rows:visible")
}

// 终端结束后右下角的结束原因和「重新启动」
function getExitNotice(page: Page): Locator {
  return page.getByRole("status").filter({ hasText: "重新启动" })
}

// 在终端里输入一行命令并回车；键盘输入落在 xterm 的输入框上
async function runCommand(page: Page, command: string): Promise<void> {
  await page.keyboard.type(command)
  await page.keyboard.press("Enter")
}

// 点左侧列表里标题以 title 开头的对话
async function openFromList(page: Page, title: string): Promise<void> {
  await page.getByRole("link", { name: new RegExp("^" + title) }).click()
}

// 从左侧列表的「⋯」菜单删除一条对话并确认
async function deleteFromList(
  page: Page,
  conversationID: string
): Promise<void> {
  await page
    .locator(`[data-conversation-id="${conversationID}"]`)
    .getByRole("button", { name: /的更多操作/ })
    .click()
  await page.getByRole("menuitem", { name: "删除", exact: true }).click()
  await page
    .getByRole("alertdialog")
    .getByRole("button", { name: "删除", exact: true })
    .click()
}

// 从左侧「新对话」入口进入新对话页，发出第一条消息
async function startAnotherConversation(
  page: Page,
  text: string
): Promise<void> {
  await getNewConversationLink(page).click()
  await startConversation(page, text)
}

// 顶栏始终只有一行，高 40px
async function expectTopBarOneRow(page: Page): Promise<void> {
  const header = page.locator("header").first()
  await expect(header).toBeVisible()
  expect((await header.boundingBox())?.height).toBe(40)
}

// 一段很长的回复，消息区要滚很久
const longReply = Array.from(
  { length: 80 },
  (_, index) => `滚动位置第 ${index + 1} 段。`
).join("\n\n")

// 当前显示的消息区（隐藏的标签页里还挂着别的）
function getVisibleScroller(page: Page): Locator {
  return page.locator('[data-slot="message-scroller"]:visible')
}

async function readScroll(scroller: Locator) {
  return scroller.evaluate((node) => ({
    top: node.scrollTop,
    max: node.scrollHeight - node.clientHeight,
  }))
}

// 等这一轮收尾、贴底的滚动动画结束：消息区在最底部
async function expectAtBottom(page: Page): Promise<void> {
  const scroller = getVisibleScroller(page)
  await expect
    .poll(async () => {
      const { top, max } = await readScroll(scroller)
      return max > 400 && max - top <= 2
    })
    .toBe(true)
}

// 把消息区滚到中间，等位置稳定，返回滚到的位置
async function scrollToMiddle(page: Page): Promise<number> {
  const scroller = getVisibleScroller(page)
  await scroller.evaluate((node) => {
    node.scrollTop = (node.scrollHeight - node.clientHeight) / 2
  })
  await page.waitForTimeout(400)
  const { top, max } = await readScroll(scroller)
  expect(top).toBeGreaterThan(max * 0.3)
  expect(top).toBeLessThan(max * 0.7)
  return top
}

// 隐藏又显示后消息区回到原来的位置，之后也不再动
async function expectScrollAt(page: Page, before: number): Promise<void> {
  const scroller = getVisibleScroller(page)
  await expect
    .poll(async () => Math.abs((await readScroll(scroller)).top - before))
    .toBeLessThanOrEqual(2)
  await page.waitForTimeout(500)
  expect(
    Math.abs((await readScroll(scroller)).top - before)
  ).toBeLessThanOrEqual(2)
}

test.describe("desktop", () => {
  test.use({ viewport: { width: 1280, height: 800 } })

  test("switching_keeps_terminals_of_the_previous_conversation", async ({
    page,
    fixture,
  }) => {
    // 1. A 向右分栏开出终端并输出一行。
    await fixture.replies({ text: "回复A" }, { text: "回复B" })
    await fixture.openApp(page)
    await startConversation(page, "切换对话A")
    const conversationA = page.url()
    await splitRight(page, getAreas(page).first())
    await expect(getAreas(page)).toHaveCount(2)
    await runCommand(page, "echo kept-output")
    await expect(getTerminalScreen(page)).toContainText("kept-output")
    // 2. 列表切到 B：B 只有主对话，没有 A 的分栏和终端。
    await startAnotherConversation(page, "切换对话B")
    await expect(getAreas(page)).toHaveCount(1)
    await expect(getTabButtons(page)).toHaveCount(1)
    await expect(getTerminalScreen(page)).toHaveCount(0)
    // 3. 切回 A：分栏、终端和那行输出都在，终端还能输入。
    await openFromList(page, "切换对话A")
    await expect(page).toHaveURL(conversationA)
    await expect(getAreas(page)).toHaveCount(2)
    await expect(getTabButtons(page)).toHaveCount(2)
    await expect(getTerminalScreen(page)).toContainText("kept-output")
    await page.locator(".terminal-viewport:visible").click()
    await runCommand(page, "echo still-alive")
    await expect(getTerminalScreen(page)).toContainText("still-alive")
  })

  test("sub_agent_opens_beside_the_main_tab", async ({ page, fixture }) => {
    // 1. 主 Agent 委派 helper；右栏 Agent 页签的树里点它。
    await fixture.replies({
      tool: "spawn_agent",
      arguments: JSON.stringify({
        task_name: "helper",
        message: "帮主 Agent 看一下",
      }),
    })
    await fixture.openApp(page)
    await startConversation(page, "并排看子 Agent")
    const conversationURL = page.url()
    await openRightPanel(page)
    await page.getByRole("tab", { name: "Agent", exact: true }).click()
    const helper = page
      .getByRole("tabpanel", { name: "Agent", exact: true })
      .getByRole("link", { name: /helper/ })
    await expect(helper).toContainText("空闲")
    await helper.click()
    // 2. 子 Agent 在主对话右边开成新标签页，地址是子 Agent 的；主对话仍是主 Agent，输入框还在，子 Agent 页没有输入框。
    await expect(page).toHaveURL(/\/c\/[^/]+\/sessions\/[^/]+$/)
    await expect(getAreas(page)).toHaveCount(2)
    await expect(getTabButtons(page)).toHaveCount(2)
    await expect(getTabButtons(page).last()).toHaveText("helper")
    await expect(getTabButtons(page).last()).toHaveAttribute(
      "aria-selected",
      "true"
    )
    const [main, subAgent] = [
      getTabPanels(page).first(),
      getTabPanels(page).last(),
    ]
    await expect(getPanelComposer(main)).toBeVisible()
    await expect(getPanelMessages(main)).toContainText("并排看子 Agent")
    await expect(getPanelMessages(main)).not.toContainText("帮主 Agent 看一下")
    await expect(getPanelComposer(subAgent)).toHaveCount(0)
    await expect(getPanelMessages(subAgent)).toContainText("帮主 Agent 看一下")
    await expect(getPanelMessages(subAgent)).not.toContainText("并排看子 Agent")
    // 3. 浏览器后退回到对话地址，选中主对话；子 Agent 标签页仍开着。
    await page.goBack()
    await expect(page).toHaveURL(conversationURL)
    await expect(getTabButtons(page).first()).toHaveAttribute(
      "aria-selected",
      "true"
    )
    await expect(getTabButtons(page)).toHaveCount(2)
  })

  test("root_session_address_opens_the_main_conversation", async ({
    page,
    fixture,
  }) => {
    // 1. 记下 serve 返回的根 Session ID，开一条对话。
    let rootSessionID = ""
    page.on("websocket", (socket) =>
      socket.on("framereceived", ({ payload }) => {
        rootSessionID =
          /"root_session_id":"([^"]+)"/.exec(String(payload))?.[1] ??
          rootSessionID
      })
    )
    await fixture.openApp(page)
    await startConversation(page, "根 Session 地址")
    const conversationURL = page.url()
    await expect.poll(() => rootSessionID).not.toBe("")
    // 2. 直接打开根 Session 的地址：地址栏回到对话地址，只有主对话一个标签页，不开子 Agent 标签页。
    await page.goto(conversationURL + "/sessions/" + rootSessionID)
    await expect(page).toHaveURL(conversationURL)
    await expect(getTabButtons(page)).toHaveCount(1)
    await expect(getPanelComposer(getTabPanels(page).first())).toBeVisible()
  })

  test("area_menu_is_the_only_bar_button_and_maximizes_and_restores", async ({
    page,
    fixture,
  }) => {
    // 1. 区域标签栏右端只有「+」一个按钮，菜单里有新终端、分栏，没有新对话；只有一个区域时没有最大化。
    await fixture.replies({ text: "回复一" })
    await fixture.openApp(page)
    await startConversation(page, "菜单第一条")
    const first = getAreas(page).first()
    await expect(first.locator(".flexlayout__tab_toolbar button")).toHaveCount(
      1
    )
    await openAreaMenu(first)
    await expect(page.getByRole("menuitem", { name: "新终端" })).toBeVisible()
    await expect(page.getByRole("menuitem", { name: "新对话" })).toHaveCount(0)
    await expect(page.getByRole("menuitem", { name: "向下分栏" })).toBeVisible()
    await expect(
      page.getByRole("menuitem", { name: /最大化|还原/ })
    ).toHaveCount(0)
    await page.getByRole("menuitem", { name: "向下分栏", exact: true }).click()
    await expect(getAreas(page)).toHaveCount(2)
    // 2. 两个区域时能最大化；最大化后菜单变成还原，再还原两个区域都回来。
    await openAreaMenu(getAreas(page).first())
    await page
      .getByRole("menuitem", { name: "最大化此区域", exact: true })
      .click()
    await expect(getTabPanels(page).and(page.locator(":visible"))).toHaveCount(
      1
    )
    await openAreaMenu(page.locator(".flexlayout__tabset:visible"))
    await page
      .getByRole("menuitem", { name: "还原此区域", exact: true })
      .click()
    await expect(getTabPanels(page).and(page.locator(":visible"))).toHaveCount(
      2
    )
  })

  test("hidden_tab_keeps_its_scroll_position_in_the_same_area", async ({
    page,
    fixture,
  }) => {
    // 1. 一条很长的回复，等收尾后滚到中间。
    await fixture.replies({ text: longReply })
    await fixture.openApp(page)
    await startConversation(page, "滚动桌面第一条")
    await expect(
      getMessages(page).locator('[data-turn-status="completed"]')
    ).toBeVisible()
    await expectAtBottom(page)
    const before = await scrollToMiddle(page)
    // 2. 同一个区域里新开一个终端标签页（主对话被隐藏），再切回来：位置不变。
    await openAreaMenu(getAreas(page).first())
    await page.getByRole("menuitem", { name: "新终端", exact: true }).click()
    await expect(getTabButtons(page)).toHaveCount(2)
    await expect(getVisibleScroller(page)).toHaveCount(0)
    await getTabButtons(page).filter({ hasText: "滚动桌面第一条" }).click()
    await expectScrollAt(page, before)
  })

  test("hidden_tab_keeps_reading_position_in_a_long_conversation", async ({
    page,
    fixture,
  }) => {
    test.setTimeout(120_000)
    // 1. 60 轮长回复的对话加载到第 1 轮，滚到中间，记下视口顶部那一条和视口里的行。
    const turns = 60
    const historyReply =
      "## 历史回复\n\n" +
      Array.from(
        { length: 12 },
        (_, index) => `- 要点 ${index + 1}：保留历史消息、阅读位置和文字选择。`
      ).join("\n")
    await fixture.replies(
      ...Array.from({ length: turns }, () => ({ text: historyReply }))
    )
    const { longConversationID } = await fixture.seed({
      conversations: 0,
      longConversationTurns: turns,
    })
    await fixture.openApp(page)
    await page.goto(page.url() + "/c/" + longConversationID)
    const messages = getMessages(page)
    await expect(
      messages.getByText(`长对话第 ${turns} 轮`, { exact: true })
    ).toBeVisible()
    await loadEarlierTurnsUntilFirst(page)
    await scrollToMiddle(page)
    const { text } = await getFirstVisibleTurn(page)
    const message = messages.getByText(text, { exact: true })
    const top = (await message.boundingBox())!.y
    const getRowKeys = (isVisibleOnly: boolean) =>
      getVisibleScroller(page).evaluate((node, isVisibleOnly) => {
        const viewport = node.getBoundingClientRect()
        return [...node.querySelectorAll<HTMLElement>("[data-row-key]")]
          .filter((row) => {
            const rect = row.getBoundingClientRect()
            return (
              !isVisibleOnly ||
              (rect.bottom > viewport.top && rect.top < viewport.bottom)
            )
          })
          .map((row) => row.dataset.rowKey!)
      }, isVisibleOnly)
    const visibleRowKeys = await getRowKeys(true)
    expect(visibleRowKeys.length).toBeGreaterThan(0)
    // 2. 同一个区域里新开一个终端标签页（主对话被隐藏），过一会儿再切回来。
    await openAreaMenu(getAreas(page).first())
    await page.getByRole("menuitem", { name: "新终端", exact: true }).click()
    await expect(getTabButtons(page)).toHaveCount(2)
    await expect(getVisibleScroller(page)).toHaveCount(0)
    await page.waitForTimeout(500)
    await getTabButtons(page).filter({ hasText: "长对话第 1 轮" }).click()
    // 3. 同一条消息回到原位，隐藏前视口里的行仍然挂着。
    await expect
      .poll(async () => Math.abs((await message.boundingBox())!.y - top))
      .toBeLessThanOrEqual(2)
    expect(await getRowKeys(false)).toEqual(
      expect.arrayContaining(visibleRowKeys)
    )
  })

  test("hidden_tab_at_the_bottom_keeps_following_new_output", async ({
    page,
    fixture,
  }) => {
    // 1. 回复收尾后停在最底部；隐藏再显示，仍在最底部。
    await fixture.replies(
      { text: longReply },
      { text: longReply + "\n\n追加结尾。" }
    )
    await fixture.openApp(page)
    await startConversation(page, "滚动贴底第一条")
    await expect(
      getMessages(page).locator('[data-turn-status="completed"]')
    ).toBeVisible()
    await expectAtBottom(page)
    await openAreaMenu(getAreas(page).first())
    await page.getByRole("menuitem", { name: "新终端", exact: true }).click()
    await expect(getTabButtons(page)).toHaveCount(2)
    await getTabButtons(page).filter({ hasText: "滚动贴底第一条" }).click()
    await expectAtBottom(page)
    // 2. 再发一条，新的输出到达后仍然贴着底部。
    await getComposer(page).fill("再来一条")
    await getComposer(page).press("Enter")
    await expect(
      getMessages(page).locator('[data-turn-status="completed"]')
    ).toHaveCount(2)
    await expect(getMessages(page).getByText("追加结尾。")).toBeVisible()
    await expectAtBottom(page)
  })

  test("right_panel_starts_collapsed_and_remembers_the_choice", async ({
    page,
    fixture,
  }) => {
    // 1. 全新的浏览器档案里，右栏默认收起：开关未按下，页签没有渲染。
    await fixture.replies({ text: "回复一" })
    await fixture.openApp(page)
    await startConversation(page, "右栏默认收起")
    const toggle = page.getByRole("button", { name: "切换对话详情" })
    await expect(toggle).toHaveAttribute("aria-pressed", "false")
    await expect(
      page.getByRole("tab", { name: "Agent", exact: true })
    ).toHaveCount(0)
    // 2. 展开后出现页签，刷新后仍保持展开。
    await toggle.click()
    await expect(toggle).toHaveAttribute("aria-pressed", "true")
    await expect(
      page.getByRole("tab", { name: "Agent", exact: true })
    ).toBeVisible()
    await page.reload()
    await expect(toggle).toHaveAttribute("aria-pressed", "true")
    await expect(
      page.getByRole("tab", { name: "Agent", exact: true })
    ).toBeVisible()
  })

  test("main_tab_cannot_be_closed", async ({ page, fixture }) => {
    // 1. 只有主对话时，标签上没有关闭按钮。
    await fixture.replies({
      tool: "spawn_agent",
      arguments: JSON.stringify({
        task_name: "helper",
        message: "帮主 Agent 看一下",
      }),
    })
    await fixture.openApp(page)
    await startConversation(page, "主对话不能关")
    const conversationURL = page.url()
    const mainTab = getTabButtons(page).filter({ hasText: "主对话不能关" })
    await expect(getTabButtons(page)).toHaveCount(1)
    await expect(mainTab.getByTitle("关闭标签页")).toHaveCount(0)
    // 没有关闭按钮的标签左右内边距对称，都是 12px。
    const getPadding = (tab: Locator) =>
      tab.evaluate((element) => {
        const style = getComputedStyle(element)
        return [style.paddingLeft, style.paddingRight]
      })
    expect(await getPadding(mainTab)).toEqual(["12px", "12px"])
    // 2. 再开一个子 Agent 和一个终端：它们有关闭按钮，主对话仍然没有。
    const closeButtons = getTabButtons(page).getByTitle("关闭标签页")
    await openRightPanel(page)
    await page.getByRole("tab", { name: "Agent", exact: true }).click()
    await page
      .getByRole("tabpanel", { name: "Agent", exact: true })
      .getByRole("link", { name: /helper/ })
      .click()
    await openAreaMenu(getAreas(page).first())
    await page.getByRole("menuitem", { name: "新终端", exact: true }).click()
    await expect(getTabButtons(page)).toHaveCount(3)
    await expect(closeButtons).toHaveCount(2)
    await expect(mainTab.getByTitle("关闭标签页")).toHaveCount(0)
    expect(await getPadding(mainTab)).toEqual(["12px", "12px"])
    expect(await getPadding(getTabButtons(page).last())).toEqual([
      "12px",
      "4px",
    ])
    // 3. 把另外两个关掉后只剩主对话，仍没有关闭按钮，地址和输入框不变。
    await closeButtons.last().click()
    await expect(getTabButtons(page)).toHaveCount(2)
    await closeButtons.last().click()
    await expect(getTabButtons(page)).toHaveCount(1)
    await expect(getAreas(page)).toHaveCount(1)
    await expect(closeButtons).toHaveCount(0)
    await expect(page).toHaveURL(conversationURL)
    await expect(getComposer(page)).toBeVisible()
  })

  test("closing_the_last_tab_of_an_area_merges_it", async ({
    page,
    fixture,
  }) => {
    // 1. 分栏后，新区域里只有一个终端标签页。
    await fixture.replies({ text: "回复一" })
    await fixture.openApp(page)
    await startConversation(page, "合并第一条")
    const conversationURL = page.url()
    await splitRight(page, getAreas(page).first())
    await expect(getAreas(page)).toHaveCount(2)
    // 2. 关掉这个标签页，区域合并，选中回到主对话。
    await getAreas(page).last().getByTitle("关闭标签页").click()
    await expect(getAreas(page)).toHaveCount(1)
    await expect(getTabButtons(page)).toHaveCount(1)
    await expect(getTabButtons(page)).toContainText("合并第一条")
    await expect(page).toHaveURL(conversationURL)
    await expect(getComposer(page)).toBeVisible()
  })

  test("new_conversation_page_is_outside_the_workspace", async ({
    page,
    fixture,
  }) => {
    // 1. 新对话页没有标签栏和分栏，只有标题和输入框。
    await fixture.replies({ text: "回复一" })
    await fixture.openApp(page)
    await expect(
      page.getByRole("heading", { name: "新对话", level: 1 })
    ).toBeVisible()
    await expect(page).toHaveURL(/\/web\/v1\/s\/[^/]+$/)
    await expect(getAreas(page)).toHaveCount(0)
    await expect(getComposer(page)).toBeVisible()
    // 2. 发出第一条后进入这条对话，工作区里只有主对话。
    await startConversation(page, "独立新对话")
    await expect(getAreas(page)).toHaveCount(1)
    await expect(getTabButtons(page)).toHaveCount(1)
    await expect(getTabButtons(page)).toContainText("独立新对话")
    // 3. 分栏后再回新对话页，没有标签栏；浏览器后退，这条对话的分栏还在。
    const conversationURL = page.url()
    await splitRight(page, getAreas(page).first())
    await expect(getAreas(page)).toHaveCount(2)
    await getNewConversationLink(page).click()
    await expect(
      page.getByRole("heading", { name: "新对话", level: 1 })
    ).toBeVisible()
    await expect(getAreas(page)).toHaveCount(0)
    await page.goBack()
    await expect(page).toHaveURL(conversationURL)
    await expect(getAreas(page)).toHaveCount(2)
    await expect(getTabButtons(page)).toHaveCount(2)
  })

  test("deleting_conversations_forgets_their_workspaces", async ({
    page,
    fixture,
  }) => {
    // 1. A 开着终端后切到 B，终端留在后台。
    const requests = recordRequests(page)
    await fixture.replies({ text: "回复A" }, { text: "回复B" })
    await fixture.openApp(page)
    await startConversation(page, "删除第一条")
    const conversationA = page.url().split("/c/")[1]
    await splitRight(page, getAreas(page).first())
    await startAnotherConversation(page, "删除第二条")
    const conversationB = page.url().split("/c/")[1]
    expect(requests.some((r) => r.method === "terminal/close")).toBe(false)
    // 2. 从左侧列表删除 A：B 照常显示，A 后台的终端被关掉。
    await deleteFromList(page, conversationA)
    await expect
      .poll(() => requests.some((r) => r.method === "terminal/close"))
      .toBe(true)
    await expect(page).toHaveURL(new RegExp("/c/" + conversationB + "$"))
    await expect(getTabButtons(page)).toContainText("删除第二条")
    // 3. 删除当前打开的 B：回到新对话页，没有标签栏。
    await deleteFromList(page, conversationB)
    await expect(page).toHaveURL(/\/web\/v1\/s\/[^/]+$/)
    await expect(
      page.getByRole("heading", { name: "新对话", level: 1 })
    ).toBeVisible()
    await expect(getAreas(page)).toHaveCount(0)
  })

  test("missing_conversation_offers_the_way_back_to_new_conversation", async ({
    page,
    fixture,
  }) => {
    // 1. 打开一个不存在的对话地址：主对话标签页显示「对话不存在」，只有主对话一个标签页。
    await fixture.openApp(page)
    await page.goto(page.url() + "/c/missing-conversation")
    await expect(page.getByText("对话不存在", { exact: true })).toBeVisible()
    await expect(getTabButtons(page)).toHaveCount(1)
    // 2. 「回到新对话」回到新对话页。
    await page.getByRole("button", { name: "回到新对话", exact: true }).click()
    await expect(page).toHaveURL(/\/web\/v1\/s\/[^/]+$/)
    await expect(
      page.getByRole("heading", { name: "新对话", level: 1 })
    ).toBeVisible()
  })

  test("reload_restores_only_the_current_conversation_layout", async ({
    page,
    fixture,
  }) => {
    // 1. A 分栏出终端，B 向下分栏出终端，各有两个区域。
    const requests = recordRequests(page)
    await fixture.replies({ text: "回复A" }, { text: "回复B" })
    await fixture.openApp(page)
    await startConversation(page, "刷新对话A")
    await splitRight(page, getAreas(page).first())
    await expect(getAreas(page)).toHaveCount(2)
    await startAnotherConversation(page, "刷新对话B")
    await openAreaMenu(getAreas(page).first())
    await page.getByRole("menuitem", { name: "向下分栏", exact: true }).click()
    await expect(getAreas(page)).toHaveCount(2)
    const conversationB = page.url().split("/c/")[1]
    // 2. 刷新后地址栏这条（B）的分栏和标签页都在，终端接回原来的 shell，只订阅了 B。
    const before = requests.length
    await page.reload()
    await expect(getAreas(page)).toHaveCount(2)
    await expect(getTabButtons(page)).toHaveCount(2)
    await expect(getTabButtons(page).first()).toContainText("刷新对话B")
    await expect(getTabPanels(page).first()).toContainText("回复B")
    await expect(getExitNotice(page)).toHaveCount(0)
    await page.locator(".terminal-viewport:visible").click()
    await runCommand(page, "echo reattached-$((6*7))")
    await expect(getTerminalScreen(page)).toContainText("reattached-42")
    const subscribed = requests
      .slice(before)
      .filter((r) => r.method === "conversation/subscribe")
    expect(subscribed.length).toBeGreaterThan(0)
    expect(subscribed.every((r) => r.conversationID === conversationB)).toBe(
      true
    )
    // 3. 切到 A：保存的布局恢复，两个区域、主对话和接回的终端。
    await openFromList(page, "刷新对话A")
    await expect(getAreas(page)).toHaveCount(2)
    await expect(getTabButtons(page)).toHaveCount(2)
    await expect(getTabButtons(page).first()).toContainText("刷新对话A")
    await expect(getTabPanels(page).first()).toContainText("回复A")
    await expect(getExitNotice(page)).toHaveCount(0)
    await page.locator(".terminal-viewport:visible").click()
    await runCommand(page, "echo reattached-$((1+1))")
    await expect(getTerminalScreen(page)).toContainText("reattached-2")
  })

  test("splitter_is_reachable_above_the_composer", async ({
    page,
    fixture,
  }) => {
    // 1. 在对话下方分栏，取分割线的中心。
    await fixture.replies({ text: "回复一" })
    await fixture.openApp(page)
    await startConversation(page, "分割线第一条")
    await openAreaMenu(getAreas(page).first())
    await page.getByRole("menuitem", { name: "向下分栏", exact: true }).click()
    await expect(getAreas(page)).toHaveCount(2)
    const splitter = page.locator(".flexlayout__splitter")
    const box = (await splitter.boundingBox())!
    const x = box.x + box.width / 2
    const y = box.y + box.height / 2
    // 2. 中心上方 1 到 3px 取到的都是分割线，不是上面对话贴底的输入框。
    for (const offset of [1, 2, 3]) {
      const hit = await page.evaluate(
        ({ x, y }) =>
          document.elementFromPoint(x, y)?.closest(".flexlayout__splitter") !=
          null,
        { x, y: y - offset }
      )
      expect(hit, `分割线上方 ${offset}px`).toBe(true)
    }
    // 3. 在上方 2px 处按下向下拖 40px，上面的区域变高、下面的变矮。
    const [topBefore, bottomBefore] = await Promise.all([
      getAreas(page).first().boundingBox(),
      getAreas(page).last().boundingBox(),
    ])
    await page.mouse.move(x, y - 2)
    await page.mouse.down()
    await page.mouse.move(x, y - 2 + 40, { steps: 8 })
    await page.mouse.up()
    await expect
      .poll(async () => (await getAreas(page).first().boundingBox())?.height)
      .toBeGreaterThan(topBefore!.height + 30)
    expect((await getAreas(page).last().boundingBox())!.height).toBeLessThan(
      bottomBefore!.height - 30
    )
  })

  test("message_area_keeps_overscroll_inside", async ({ page, fixture }) => {
    // 消息区滚到头不把滚动交给外层；flexlayout 包在标签页外面的那层不是滚动容器。
    await fixture.replies({ text: "回复一" })
    await fixture.openApp(page)
    await startConversation(page, "回弹第一条")
    await expect(getVisibleScroller(page)).toHaveCSS(
      "overscroll-behavior-y",
      "contain"
    )
    await expect(
      getTabPanels(page).first().locator(".flexlayout__tab_moveable")
    ).toHaveCSS("overflow", "hidden")
  })
})

test.describe("narrow", () => {
  test.use({ viewport: { width: 390, height: 844 } })

  test("hidden_tab_keeps_its_scroll_position_in_the_drawer_flow", async ({
    page,
    fixture,
  }) => {
    // 1. 一条很长的回复，等收尾后滚到中间。
    await fixture.replies({ text: longReply })
    await fixture.openApp(page)
    await startConversation(page, "滚动窄屏第一条")
    await expect(
      getMessages(page).locator('[data-turn-status="completed"]')
    ).toBeVisible()
    await expectAtBottom(page)
    const before = await scrollToMiddle(page)
    // 2. 从底部抽屉新开一个终端（主对话被隐藏），再从抽屉切回来：位置不变。
    const tabsButton = page.getByRole("button", {
      name: "标签页列表",
      exact: true,
    })
    await tabsButton.click()
    const drawer = page.getByRole("dialog", { name: "标签页", exact: true })
    await drawer.getByRole("button", { name: "新终端", exact: true }).click()
    await expect(drawer).toBeHidden()
    await expect(tabsButton).toHaveText("2")
    await tabsButton.click()
    await drawer.getByRole("button", { name: /^滚动窄屏第一条/ }).click()
    await expect(drawer).toBeHidden()
    await expectScrollAt(page, before)
  })

  test("main_tab_cannot_be_closed", async ({ page, fixture }) => {
    // 1. 抽屉里只有主对话时没有关闭按钮；新开终端后，只有终端那一行有。
    await fixture.replies({ text: "回复一" })
    await fixture.openApp(page)
    await startConversation(page, "窄屏主对话")
    const tabsButton = page.getByRole("button", {
      name: "标签页列表",
      exact: true,
    })
    await tabsButton.click()
    const drawer = page.getByRole("dialog", { name: "标签页", exact: true })
    const closeButtons = drawer.getByRole("button", { name: /^关闭标签页/ })
    await expect(drawer.getByRole("listitem")).toHaveCount(1)
    await expect(closeButtons).toHaveCount(0)
    await drawer.getByRole("button", { name: "新终端", exact: true }).click()
    await expect(drawer).toBeHidden()
    await expect(tabsButton).toHaveText("2")
    await tabsButton.click()
    await expect(drawer.getByRole("listitem")).toHaveCount(2)
    await expect(closeButtons).toHaveCount(1)
    await expect(
      drawer
        .getByRole("listitem")
        .filter({ hasText: "窄屏主对话" })
        .getByRole("button", { name: /^关闭标签页/ })
    ).toHaveCount(0)
    // 2. 关掉终端后只剩主对话，仍没有关闭按钮。
    await closeButtons.click()
    await expect(drawer.getByRole("listitem")).toHaveCount(1)
    await expect(closeButtons).toHaveCount(0)
  })

  test("narrow_drawer_lists_only_the_tabs_of_the_current_conversation", async ({
    page,
    fixture,
  }) => {
    // 1. 窄屏不画标签栏，顶栏仍是一行，右侧有标签页个数；抽屉底部只有「新终端」。
    await fixture.replies({ text: "回复一" }, { text: "回复二" })
    await fixture.openApp(page)
    await startConversation(page, "抽屉对话甲")
    await expect(
      page.locator(".flexlayout__tabset_tabbar_outer:visible")
    ).toHaveCount(0)
    await expectTopBarOneRow(page)
    const tabsButton = page.getByRole("button", {
      name: "标签页列表",
      exact: true,
    })
    await expect(tabsButton).toHaveText("1")
    await tabsButton.click()
    const drawer = page.getByRole("dialog", { name: "标签页", exact: true })
    await expect(
      drawer.getByRole("button", { name: /^抽屉对话甲/ })
    ).toBeVisible()
    await expect(drawer.getByRole("button", { name: "新对话" })).toHaveCount(0)
    // 2. 抽屉里新开一个终端，列表出现两项，新的打勾；地址不变。
    const conversationURL = page.url()
    await drawer.getByRole("button", { name: "新终端", exact: true }).click()
    await expect(drawer).toBeHidden()
    await expect(tabsButton).toHaveText("2")
    await expect(page).toHaveURL(conversationURL)
    await expectTopBarOneRow(page)
    // 3. 从抽屉切回主对话。
    await tabsButton.click()
    await expect(drawer.getByRole("listitem")).toHaveCount(2)
    await drawer.getByRole("button", { name: /^抽屉对话甲/ }).click()
    await expect(drawer).toBeHidden()
    await expect(page.getByRole("region", { name: "消息" })).toContainText(
      "回复一"
    )
    // 4. 在左栏切到另一条对话：抽屉里只有它自己的标签页。
    await page
      .getByRole("button", { name: "切换侧栏" })
      .filter({ visible: true })
      .click()
    await startAnotherConversation(page, "抽屉对话乙")
    await expect(tabsButton).toHaveText("1")
    await tabsButton.click()
    await expect(drawer.getByRole("listitem")).toHaveCount(1)
    await expect(
      drawer.getByRole("button", { name: /^抽屉对话乙/ })
    ).toBeVisible()
    await expect(
      drawer.getByRole("button", { name: /^抽屉对话甲/ })
    ).toHaveCount(0)
    // 5. 切回第一条：终端还在，关掉它只剩一项。
    await page.keyboard.press("Escape")
    await expect(drawer).toBeHidden()
    await page
      .getByRole("button", { name: "切换侧栏" })
      .filter({ visible: true })
      .click()
    await openFromList(page, "抽屉对话甲")
    await expect(tabsButton).toHaveText("2")
    await tabsButton.click()
    await expect(drawer.getByRole("listitem")).toHaveCount(2)
    await drawer.getByRole("button", { name: /^关闭标签页 local/ }).click()
    await expect(drawer.getByRole("listitem")).toHaveCount(1)
  })
})

// 浏览器 RPC 使用替身，普通对话和终端仍走测试服务器。
async function routeBrowser(
  page: Page,
  initial: "running" | "missing" | "empty" | "virtual" = "running"
) {
  // 1. 记录请求，按接入顺序发放 ID。
  const calls: { method: string; params: Record<string, unknown> }[] = []
  const inputs: Record<string, unknown>[] = []
  let count = 0
  let replyPick!: (result: BrowserElementInfo | string) => void
  let send!: (payload: unknown) => void
  let sendImage!: (frame: {
    seq: number
    data: string
    metadata: unknown
  }) => void
  await page.routeWebSocket(/\/api\/v1\/openvaala/, (socket) => {
    const server = socket.connectToServer()
    socket.onMessage((frame) => {
      const request = JSON.parse(frame.toString())
      const { id, method, params } = request
      if (method === "executor/list") {
        socket.send(
          JSON.stringify({
            id,
            result: {
              executors:
                initial === "virtual"
                  ? [{ id: "local", kind: "virtual" }]
                  : [
                      { id: "local", kind: "local" },
                      { id: "test-ssh", kind: "ssh" },
                    ],
            },
          })
        )
        return
      }
      if (!method.startsWith("browser/")) {
        server.send(frame)
        return
      }
      calls.push({ method, params })
      if (method === "browser/send") {
        inputs.push(params.payload)
        return
      }
      if (method === "browser/pick") {
        replyPick = (result) =>
          socket.send(
            JSON.stringify(
              typeof result === "string"
                ? { id, error: { code: -32000, message: result } }
                : { id, result }
            )
          )
        return
      }
      if (method === "browser/list") {
        if (initial === "missing") {
          initial = "empty"
          socket.send(
            JSON.stringify({
              id,
              error: {
                code: -32000,
                message: "agent-browser is not installed",
              },
            })
          )
          return
        }
        const name = `ov-${params.conversation_id.replaceAll("-", "").slice(-12)}`
        const sessions = (initial === "running" ? [name, "custom"] : []).map(
          (session_name) => ({
            session_name,
            enabled: true,
            connected: true,
            screencasting: true,
          })
        )
        socket.send(
          JSON.stringify({
            id,
            result: {
              executor_id: params.executor_id,
              default_session_name: name,
              sessions,
            },
          })
        )
        return
      }
      if (method === "browser/attach") {
        const attachment_id = `a${++count}`
        send = (payload) =>
          socket.send(
            JSON.stringify({
              method: "browser/event",
              params: { attachment_id, payload },
            })
          )
        const stream_id = count
        sendImage = ({ seq, data, metadata }) => {
          const meta = Buffer.from(JSON.stringify({ seq, metadata }))
          const header = Buffer.from([1, 5, 0, 1, 0, 0, 0, 0, 0, 0])
          header.writeUInt32BE(stream_id, 4)
          header.writeUInt16BE(meta.length, 8)
          socket.send(
            Buffer.concat([header, meta, Buffer.from(data, "base64")])
          )
        }
        socket.send(
          JSON.stringify({ id, result: { attachment_id, stream_id } })
        )
        return
      }
      socket.send(JSON.stringify({ id, result: {} }))
    })
  })
  // 2. 在浏览器生成可解码的 JPEG，设备宽高与编码尺寸不同。
  return {
    calls,
    inputs,
    replyPick: (result: BrowserElementInfo | string) => replyPick(result),
    frame: async (seq: number, color = "red") => {
      const data = await page.evaluate((color) => {
        const image = document.createElement("canvas")
        image.width = 160
        image.height = 80
        const context = image.getContext("2d")!
        context.fillStyle = color
        context.fillRect(0, 0, 160, 80)
        return image.toDataURL("image/jpeg").split(",")[1]
      }, color)
      sendImage({
        seq,
        data,
        metadata: { deviceWidth: 1000, deviceHeight: 500 },
      })
    },
    send: (payload: unknown) => send(payload),
    sendImage: (frame: { seq: number; data: string; metadata: unknown }) =>
      sendImage(frame),
  }
}

test("browser split preview confirms before drawing, maps inputs, resizes and detaches", async ({
  page,
  fixture,
}) => {
  // 1. 在右栏打开浏览器，左栏取得焦点仍保留画面。
  const browser = await routeBrowser(page)
  await fixture.replies({ text: "浏览器回复" })
  await fixture.openApp(page)
  await startConversation(page, "浏览器分栏")
  await splitRight(page, getAreas(page).first())
  await expect(getAreas(page)).toHaveCount(2)
  await openAreaMenu(getAreas(page).last())
  await page.getByRole("menuitem", { name: "浏览器", exact: true }).click()
  const canvas = getTabPanels(page).locator("canvas[aria-label='浏览器画面']")
  await expect(page.getByRole("button", { name: "视口大小" })).toBeEnabled()
  await getPanelComposer(getTabPanels(page).first()).focus()
  await expect(canvas).toBeVisible()
  expect(browser.calls.map((c) => c.method)).toEqual([
    "browser/list",
    "browser/attach",
  ])
  // 2. 暂停解码时确认每张图，只解码正在处理的一张和最新候选。
  await page.evaluate(() => {
    const decode = window.createImageBitmap.bind(window)
    window.createImageBitmap = async (image) => {
      const count = Number(document.body.dataset.decoding ?? 0) + 1
      document.body.dataset.decoding = String(count)
      await new Promise<void>((resolve) =>
        window.addEventListener("decode-test", () => resolve(), { once: true })
      )
      const bitmap = await decode(image)
      document.body.dataset.decoded = String(count)
      return bitmap
    }
  })
  await browser.frame(7, "red")
  await expect(page.locator("body")).toHaveAttribute("data-decoding", "1")
  await browser.frame(8, "lime")
  await browser.frame(9, "blue")
  await expect
    .poll(() => browser.inputs)
    .toEqual([7, 8, 9].map((seq) => ({ type: "ack", seq })))
  await expect(page.locator("body")).toHaveAttribute("data-decoding", "1")
  await page.evaluate(() => window.dispatchEvent(new Event("decode-test")))
  await expect(page.locator("body")).toHaveAttribute("data-decoding", "2")
  await page.evaluate(() => window.dispatchEvent(new Event("decode-test")))
  await expect
    .poll(() =>
      canvas.evaluate(
        (el: HTMLCanvasElement) =>
          el.getContext("2d")!.getImageData(1, 1, 1, 1).data[2]
      )
    )
    .toBeGreaterThan(240)
  // 3. 留白不转发，画面中心按设备像素映射，中文组合只提交一次。
  await canvas.click({ position: { x: 10, y: 5 } })
  await canvas.click()
  const cdp = await page.context().newCDPSession(page)
  await cdp.send("Input.imeSetComposition", {
    text: "nihao",
    selectionStart: 5,
    selectionEnd: 5,
  })
  await cdp.send("Input.insertText", { text: "你好" })
  await cdp.detach()
  await expect
    .poll(() => browser.inputs.filter((i) => i.type === "input_insert_text"))
    .toEqual([{ type: "input_insert_text", text: "你好" }])
  expect(browser.inputs.filter((i) => i.type === "input_keyboard")).toEqual([])
  for (const key of [
    "a",
    "Backspace",
    "ArrowLeft",
    "Tab",
    "Enter",
    "Control+b",
  ])
    await page.keyboard.press(key)
  const keys = ["a", "Backspace", "ArrowLeft", "Tab", "Enter", "Control", "b"]
  await expect
    .poll(() =>
      browser.inputs.filter((i) => i.eventType === "keyDown").map((i) => i.key)
    )
    .toEqual(keys)
  await expect
    .poll(() =>
      browser.inputs.filter((i) => i.eventType === "keyUp").map((i) => i.key)
    )
    .toEqual([...keys.slice(0, 5), "b", "Control"])
  const localAddress = page.getByRole("textbox", { name: "网页地址" })
  await localAddress.press("x")
  await expect(localAddress).toHaveValue("x")
  expect(
    browser.inputs.filter((i) => i.type === "input_keyboard")
  ).toHaveLength(14)
  expect(
    browser.inputs.filter((i) => i.type === "input_insert_text")
  ).toHaveLength(1)
  const pressed = browser.inputs.filter((i) => i.eventType === "mousePressed")
  expect(pressed).toHaveLength(1)
  expect(Math.abs(Number(pressed[0].x) - 500)).toBeLessThan(4)
  expect(Math.abs(Number(pressed[0].y) - 250)).toBeLessThan(4)
  await expect(page.getByRole("button", { name: "文本输入" })).toHaveCount(0)
  await page.getByRole("button", { name: "更多浏览器操作" }).click()
  await page.getByRole("menuitem", { name: "文本输入" }).click()
  await page
    .getByRole("textbox", { name: "文本输入", exact: true })
    .fill("桌面文本")
  await page.getByRole("button", { name: "发送文本" }).click()
  await expect
    .poll(() => browser.inputs.at(-1))
    .toEqual({ type: "input_insert_text", text: "桌面文本" })
  // 移动后立即点击，不应再送出待绘制的移动；多击按下与抬起一致。
  const inputStart = browser.inputs.length
  const center = (await canvas.boundingBox())!
  await page.mouse.move(
    center.x + center.width / 2,
    center.y + center.height / 2
  )
  // 在同一浏览器任务发出输入，禁止中途执行合并移动的绘制回调。
  await canvas.evaluate((el) => {
    const box = el.getBoundingClientRect()
    const emit = (type: string, button: number) =>
      el.dispatchEvent(
        new PointerEvent(type, {
          pointerType: "mouse",
          pointerId: 1,
          button,
          clientX: box.x + box.width / 2,
          clientY: box.y + box.height / 2,
          bubbles: true,
        })
      )
    const capture = el.setPointerCapture
    const hasCapture = el.hasPointerCapture
    el.setPointerCapture = () => undefined
    el.hasPointerCapture = () => true
    try {
      emit("pointermove", -1)
      for (let i = 0; i < 4; i++) {
        emit("pointerdown", 0)
        emit("pointerup", 0)
      }
    } finally {
      el.setPointerCapture = capture
      el.hasPointerCapture = hasCapture
    }
  })
  await expect
    .poll(
      () =>
        browser.inputs
          .slice(inputStart)
          .filter((i) => i.eventType === "mousePressed").length
    )
    .toBe(4)
  await page.evaluate(async () => {
    for (let i = 0; i < 3; i++) await new Promise(requestAnimationFrame)
  })
  const clicks = browser.inputs
    .slice(inputStart)
    .filter(
      (i) => i.eventType === "mousePressed" || i.eventType === "mouseReleased"
    )
  expect(clicks.map((i) => i.clickCount)).toEqual([1, 1, 2, 2, 3, 3, 1, 1])
  expect(
    browser.inputs
      .slice(browser.inputs.indexOf(clicks[0]))
      .filter((i) => i.eventType === "mouseMoved")
  ).toHaveLength(0)
  // 4. 解码期间清屏，迟到的图片只确认，不再画回。
  await browser.frame(42)
  await expect(page.locator("body")).toHaveAttribute("data-decoding", "3")
  browser.send({ type: "frame_clear" })
  const alpha = () =>
    canvas.evaluate(
      (el: HTMLCanvasElement) =>
        el.getContext("2d")!.getImageData(1, 1, 1, 1).data[3]
    )
  await expect.poll(alpha).toBe(0)
  await page.evaluate(() => window.dispatchEvent(new Event("decode-test")))
  await expect(page.locator("body")).toHaveAttribute("data-decoded", "3")
  await page.evaluate(() => new Promise(requestAnimationFrame))
  expect(await alpha()).toBe(0)
  await page.getByRole("button", { name: "串流设置" }).click()
  const streamRate = page.getByRole("menuitem", { name: "60 FPS" })
  await streamRate.hover()
  const streamScreenshotDir = process.env.OPENVAALA_BROWSER_ARTIFACTS
  if (streamScreenshotDir)
    await page.screenshot({
      path: path.join(streamScreenshotDir, "web-stream-settings-hover.png"),
    })
  await streamRate.click()
  await expect
    .poll(() => browser.inputs.at(-1))
    .toEqual({ type: "config", maxFps: 60, pacing: "push" })
  // 5. 两种预设的尺寸独立于 JPEG。切走时断开，重新选中时不重放导航。
  for (const [name, width, height] of [
    ["桌面 1920×1080", 1920, 1080],
    ["手机 390×844", 390, 844],
  ] as const) {
    await page.getByRole("button", { name: "视口大小" }).click()
    await page.getByRole("menuitem", { name }).click()
    await expect
      .poll(() => browser.calls.at(-1)?.params)
      .toMatchObject({ action: "viewport", width, height })
  }
  await getAreas(page).last().getByRole("tab").first().click()
  await expect.poll(() => browser.calls.at(-1)?.method).toBe("browser/detach")
  await getAreas(page).last().getByRole("tab").last().click()
  await expect.poll(() => browser.calls.at(-1)?.method).toBe("browser/attach")
  expect(browser.calls.at(-1)?.params).not.toHaveProperty("open_url")
  await getAreas(page)
    .last()
    .getByRole("tab")
    .last()
    .getByTitle("关闭标签页")
    .click()
  await expect.poll(() => browser.calls.at(-1)?.method).toBe("browser/detach")
  expect(browser.calls.some((c) => c.params.action === "close")).toBe(false)
})

test.describe("browser phone", () => {
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true })
  test("browser drawer, retry, navigation, touch, keyboard and explicit close", async ({
    page,
    fixture,
  }) => {
    // 1. 缺少 CLI 时只影响预览；重试后没有默认进程，不自动启动。
    const browser = await routeBrowser(page, "missing")
    await fixture.replies({ text: "手机回复" })
    await fixture.openApp(page)
    await getComposer(page).fill("手机浏览器")
    await page.getByRole("button", { name: "发送", exact: true }).click()
    await expect(page).toHaveURL(/\/c\/[^/]+$/)
    const tabs = page.getByRole("button", { name: "标签页列表", exact: true })
    await tabs.click()
    const drawer = page.getByRole("dialog", { name: "标签页", exact: true })
    await drawer.getByRole("button", { name: "浏览器", exact: true }).click()
    await expect(drawer).toBeHidden()
    await expect(page.getByText(/安装 agent-browser/)).toBeVisible()
    await page.getByRole("button", { name: "重试", exact: true }).click()
    await expect(page.getByText(/输入网址打开网页/)).toBeVisible()
    expect(browser.calls.map((c) => c.method)).toEqual([
      "browser/list",
      "browser/list",
    ])
    // 2. 地址栏首次导航只发一次 open_url，触摸和手机文本分别转发。
    const address = page.getByRole("textbox", { name: "网页地址" })
    await address.fill("example.org/")
    await address.press("Enter")
    const keyboard = page.getByRole("button", { name: "文本输入" })
    await expect(keyboard).toBeEnabled()
    expect(browser.calls.at(-1)?.params.open_url).toBe("https://example.org/")
    const canvas = page.locator("canvas[aria-label='浏览器画面']")
    const toolbar = await address.evaluate((input) =>
      input.closest("form")!.parentElement!.getBoundingClientRect().toJSON()
    )
    expect(toolbar.height).toBe(44)
    for (const button of [
      keyboard,
      page.getByRole("button", { name: "控制台" }),
      page.getByRole("button", { name: "更多浏览器操作" }),
    ]) {
      const box = (await button.boundingBox())!
      expect(
        Math.abs(box.y + box.height / 2 - toolbar.y - 22)
      ).toBeLessThanOrEqual(1)
      expect(box.x + box.width).toBeLessThanOrEqual(390)
    }
    await browser.frame(1)
    await expect
      .poll(() => browser.inputs)
      .toContainEqual({ type: "ack", seq: 1 })
    await canvas.tap()
    expect(await page.evaluate(() => document.activeElement?.tagName)).not.toBe(
      "TEXTAREA"
    )
    await expect
      .poll(() =>
        browser.inputs
          .filter((i) => i.type === "input_touch")
          .map((i) => i.eventType)
      )
      .toEqual(["touchStart", "touchEnd"])
    await keyboard.click()
    await page
      .getByRole("textbox", { name: "文本输入", exact: true })
      .fill("手机中文")
    await page.getByRole("button", { name: "发送文本" }).click()
    await expect
      .poll(() => browser.inputs.filter((i) => i.type === "input_insert_text"))
      .toEqual([{ type: "input_insert_text", text: "手机中文" }])
    expect(browser.inputs.some((i) => i.type === "input_keyboard")).toBe(false)
    // 3. 从抽屉切回主对话停止串流，再打开并确认结束会话。
    await tabs.click()
    await drawer.getByRole("button", { name: /^手机浏览器/ }).click()
    await expect.poll(() => browser.calls.at(-1)?.method).toBe("browser/detach")
    await tabs.click()
    await drawer.getByRole("button", { name: /^local ov-/ }).click()
    await expect(keyboard).toBeEnabled()
    await page.getByRole("button", { name: "更多浏览器操作" }).click()
    await page
      .getByRole("menuitem", { name: "结束远端会话", exact: true })
      .click()
    await page
      .getByRole("alertdialog")
      .getByRole("button", { name: "结束远端会话" })
      .click()
    await expect(page.getByText("浏览器会话已结束")).toBeVisible()
    expect(
      browser.calls.filter((c) => c.params.action === "close")
    ).toHaveLength(1)
  })
})

test("browser switcher selects a session or a different executor", async ({
  page,
  fixture,
}) => {
  // 1. 初次展开查询当前执行器，选择自定义会话。
  const browser = await routeBrowser(page)
  await fixture.replies({ text: "已打开" })
  await fixture.openApp(page)
  await startConversation(page, "浏览器切换")
  await openAreaMenu(getAreas(page).first())
  await page.getByRole("menuitem", { name: "浏览器", exact: true }).click()
  const picker = page.getByRole("button", { name: "更多浏览器操作" })
  const selected = getTabButtons(page).and(
    page.locator('[aria-selected="true"]')
  )
  await expect(
    getAreas(page).first().getByRole("button", { name: "区域操作" })
  ).toBeFocused()
  await expect(page.getByRole("button", { name: "视口大小" })).toBeEnabled()
  await expect(page.getByRole("menu")).toHaveCount(0)
  await picker.click()
  await expect
    .poll(() => browser.calls.filter((c) => c.method === "browser/list"))
    .toHaveLength(2)
  await page.getByRole("menuitem", { name: "重新加载" }).click()
  await expect
    .poll(() => browser.calls.filter((c) => c.method === "browser/list"))
    .toHaveLength(3)
  await page.getByRole("menuitem", { name: "custom" }).click()
  await expect(selected).toHaveText("local custom")
  // 2. 切换到 SSH 的默认会话，选回本地时复用原标签页。
  await expect(page.getByRole("menu")).toHaveCount(0)
  await picker.click()
  await page.getByRole("menuitem", { name: /执行器.*local/ }).hover()
  await expect(
    page.getByRole("menuitem", { name: "local", exact: true })
  ).toBeDisabled()
  await page.getByRole("menuitem", { name: "test-ssh" }).click()
  await expect(selected).toHaveText(/^test-ssh ov-/)
  await expect
    .poll(
      () =>
        browser.calls.filter((c) => c.method === "browser/attach").at(-1)
          ?.params.executor_id
    )
    .toBe("test-ssh")
  await expect(page.getByRole("menu")).toHaveCount(0)
  await picker.click()
  await page.getByRole("menuitem", { name: /执行器.*test-ssh/ }).click()
  await page.getByRole("menuitem", { name: "local", exact: true }).click()
  await expect(selected).toHaveText(/^local ov-/)
  await expect(getTabButtons(page)).toHaveCount(4)
})

test("Chrome tabs select, close and create without leaving the workspace tab", async ({
  page,
  fixture,
}) => {
  // 1. 同一浏览器接入收到两个标签页，展开计数菜单并切到第二页。
  const browser = await routeBrowser(page)
  await fixture.replies({ text: "预览已打开" })
  await fixture.openApp(page)
  await startConversation(page, "多标签预览")
  await openAreaMenu(getAreas(page).first())
  await page.getByRole("menuitem", { name: "浏览器", exact: true }).click()
  await expect(page.getByRole("button", { name: "视口大小" })).toBeEnabled()
  await expect(page.getByRole("menu")).toHaveCount(0)
  const tabs = [
    { tabId: "t1", title: "首页", url: "http://localhost:5173/", active: true },
    {
      tabId: "t2",
      title: "路线",
      url: "http://localhost:5173/routes",
      active: false,
    },
  ]
  browser.send({ type: "tabs", tabs })
  const picker = page.getByRole("button", { name: "Chrome 标签页（2）" })
  await expect(picker).toHaveText("2")
  await picker.click()
  await page.getByRole("menuitem", { name: /^路线/ }).click()
  await expect
    .poll(() => browser.calls.at(-1)?.params)
    .toMatchObject({ action: "tab_select", tab_id: "t2" })
  browser.send({
    type: "tabs",
    tabs: tabs.map((tab) => ({ ...tab, active: !tab.active })),
  })
  await expect(page.getByRole("textbox", { name: "网页地址" })).toHaveValue(
    tabs[1].url
  )
  // 2. 关闭第一项不切换标签，创建操作不携带旧标签 ID。
  await expect(page.getByRole("menu")).toHaveCount(0)
  await picker.click()
  await page.getByRole("menuitem", { name: "关闭标签页「首页」" }).click()
  await expect
    .poll(() => browser.calls.at(-1)?.params)
    .toMatchObject({ action: "tab_close", tab_id: "t1" })
  browser.send({ type: "tabs", tabs: [{ ...tabs[1], active: true }] })
  await expect(page.getByRole("menu")).toHaveCount(0)
  await page.getByRole("button", { name: "Chrome 标签页（1）" }).click()
  await page.getByRole("menuitem", { name: "新建标签页" }).click()
  await expect
    .poll(() =>
      browser.calls
        .filter((c) => c.method === "browser/control")
        .map((c) => c.params.action)
    )
    .toEqual(["tab_select", "tab_close", "tab_new"])
  expect(browser.calls.at(-1)?.params).not.toHaveProperty("tab_id")
})

// 直接执行服务端嵌入的脚本，保持坐标与真实点击一致。
async function pickAtCenter(page: Page, script: string, target: Locator) {
  const box = await target.boundingBox()
  if (!box) throw new Error("target is not visible")
  const x = Math.floor(box.x + box.width / 2)
  const y = Math.floor(box.y + box.height / 2)
  return page.evaluate<BrowserElementInfo>(`(${script})(${x},${y})`)
}

test("browser pick script identifies DOM elements and excludes form values", async ({
  page,
}) => {
  // 1. 用不同来源的子页面和带凭据的顶层地址检查拾取范围。
  const script = await readFile(
    path.join(import.meta.dirname, "../../pkg/runtime/browser_pick.js"),
    "utf8"
  )
  await page.route("**/*", (route) =>
    route.fulfill({
      contentType: "text/html",
      body: "<title>Test</title><body></body>",
    })
  )
  await page.goto("http://user:secret@page.test/settings?x=1&y=2#main")
  const deep = "<div>".repeat(9) + "<button>deep</button>" + "</div>".repeat(9)
  for (const tc of [
    {
      html: `<main id="a:b"><button>chosen</button></main><button>other</button>`,
      target: "button",
      selector: "#a\\:b > button",
      text: "chosen",
    },
    {
      html: `<div data-testid="menu"><button>go</button></div><button>other</button>`,
      target: "button",
      selector: '[data-testid="menu"] > button',
      text: "go",
    },
    {
      html: `<button id="save" class="a:b" type="submit" name="action" role="button" aria-label="a &quot;b&quot;" data-testid="save">ok<i hidden>hidden</i></button>`,
      target: "button",
      selector:
        'button#save[type="submit"][name="action"][role="button"][aria-label="a \\22 b\\22 "][data-testid="save"]',
      text: "ok",
    },
    {
      html: `<form id="settings"><button type="submit" class="group/button inline-flex shrink-0 items-center justify-center border rounded-none h-8 px-2 gap-1.5 font-medium text-ui hover:bg-primary/80 dark:text-sm w-[100px]">连接</button><button type="reset">取消</button></form>`,
      target: "button",
      selector: 'button[type="submit"]',
      text: "连接",
    },
    {
      html: `<button class="flex action grid selected extra" name="add">add</button>`,
      target: "button",
      selector: 'button.action.selected[name="add"]',
      text: "add",
    },
    {
      html: `<button data-testid="go" class="action primary">go</button>`,
      target: "button",
      selector: 'button[data-testid="go"]',
      text: "go",
    },
    {
      html: `<section id="first">${deep}</section><section>${deep}</section>`,
      target: "button",
      selector: "button",
      text: "deep",
      matches: 2,
    },
    {
      html: `<a href="/go">${"👍".repeat(501)}</a>`,
      target: "a",
      selector: 'a[href="/go"]',
      text: "👍".repeat(500),
    },
    {
      html: `<input type="password" value="secret">`,
      target: "input",
      selector: 'input[type="password"]',
      text: "",
    },
    {
      html: `<textarea>secret</textarea>`,
      target: "textarea",
      selector: "textarea",
      text: "",
    },
    {
      html: `<main id="safe"><a href="https://user:secret@other.test/">visit</a></main><a href="/else">other</a>`,
      target: "a",
      selector: "#safe > a",
      text: "visit",
    },
    {
      html: `<div contenteditable>edited</div>`,
      target: "div",
      selector: "div",
      text: "",
    },
    {
      html: `<div contenteditable><span>edited</span></div>`,
      target: "span",
      selector: "span",
      text: "",
    },
    {
      html: `<div style="height:160px">visible<input value="secret"><textarea>secret</textarea><select><option>secret</option></select><span hidden>hidden</span><span contenteditable>secret</span></div>`,
      target: "div",
      selector: "div",
      text: "visible",
    },
    {
      html: `<main style="height:200px"><div>first</div><input value="secret"><div><span>sec</span>ond</div></main>`,
      target: "main",
      selector: "main",
      text: "first\nsecond",
    },
    {
      html: `<iframe src="https://other.test/"></iframe>`,
      target: "iframe",
      selector: "iframe",
      text: "",
    },
  ]) {
    // 2. 在浏览器中用返回路径重新查找实际命中节点。
    await page.setContent(
      `<style>body>* {display:block;width:300.5px}</style>${tc.html}`
    )
    const target = page.locator(tc.target).first()
    const result = await pickAtCenter(page, script, target)
    expect(result).toMatchObject({
      selector: tc.selector,
      text: tc.text,
      url: "http://page.test/settings?x=1&y=2#main",
      viewport_width: page.viewportSize()!.width,
      viewport_height: page.viewportSize()!.height,
    })
    expect(result).not.toHaveProperty("component")
    expect(
      await target.evaluate(
        (el, selector) => document.querySelector(selector) === el,
        result.selector
      )
    ).toBe(true)
    expect(await page.locator(result.selector).count()).toBe(tc.matches ?? 1)
    expect(result.rect).toEqual(await target.boundingBox())
  }
  expect(await page.frames()[1].evaluate(`(${script})(0,0)`)).toEqual({
    error: "subframe",
  })
  // 3. 分层验证开放组件、带边框的同源框架及封闭组件。
  for (const mode of ["open", "closed"] as const) {
    await page.setContent(
      '<div id="shell" style="width:360px;height:200px"></div>'
    )
    const target = await page.evaluate(async (mode) => {
      const host = document.querySelector("#shell")!
      const root = host.attachShadow({ mode })
      const frame = document.createElement("iframe")
      frame.id = "preview"
      frame.style.border = "9px solid"
      frame.srcdoc = '<button class="save" style="margin:12px">Save</button>'
      await new Promise<void>((resolve) => {
        frame.onload = () => resolve()
        root.append(frame)
      })
      const outer = frame.getBoundingClientRect()
      const button = frame
        .contentDocument!.querySelector("button")!
        .getBoundingClientRect()
      return {
        x: outer.x + frame.clientLeft + button.x,
        y: outer.y + frame.clientTop + button.y,
        width: button.width,
        height: button.height,
      }
    }, mode)
    const result = await page.evaluate(
      ({ script, target }) =>
        eval(script)(target.x + target.width / 2, target.y + target.height / 2),
      { script, target }
    )
    expect(result.selector).toBe(
      mode === "open"
        ? "#shell >>> iframe#preview >>> button.save"
        : "div#shell"
    )
    if (mode === "open") {
      expect(result.rect).toEqual(target)
      expect(result.text).toBe("Save")
      expect(result.url).toBe("http://page.test/settings?x=1&y=2#main")
    }
  }
  expect(await page.evaluate(`(${script})(8192,8192)`)).toEqual({
    error: "not_found",
  })
})

test("browser pick script returns React owners only in the development build", async ({
  page,
  fixture,
}) => {
  // 1. 在真实 Vite 开发页和 serve 嵌入的生产页拾取同一个按钮。
  const script = await readFile(
    path.join(import.meta.dirname, "../../pkg/runtime/browser_pick.js"),
    "utf8"
  )
  const { createServer } = await import("vite")
  const server = await createServer({
    server: { host: "127.0.0.1", port: 0 },
    logLevel: "error",
  })
  try {
    await server.listen()
    const address = server.httpServer!.address()
    if (!address || typeof address === "string")
      throw new Error("missing Vite port")
    for (const tc of [
      {
        origin: `http://127.0.0.1:${address.port}`,
        component:
          "RuntimeRoutes > ServerConnectionProvider > TokenEntryPage > Button",
      },
      { origin: fixture.state.url, component: undefined },
    ]) {
      await page.goto(tc.origin + "/web/v1/")
      await page.locator('input[type="password"]').fill("test-only")
      const button = page.locator('button[type="submit"]')
      await expect(button).toBeEnabled()
      const result = await pickAtCenter(page, script, button)
      expect(result.component).toBe(tc.component)
      expect(result.selector).toBe('button[type="submit"]')
      await expect(page.locator(result.selector)).toHaveCount(1)
      expect(result.text).toBe(await button.innerText())
      expect(
        await button.evaluate(
          (el, selector) => document.querySelector(selector) === el,
          result.selector
        )
      ).toBe(true)
    }
  } finally {
    await server.close()
  }
})

test("browser element reference, local screenshots and return to source", async ({
  page,
  fixture,
  browser,
}) => {
  // 1. 用另一张真实网页的 JPEG 和脚本拾取结果驱动浏览器串流。
  const stream = await routeBrowser(page)
  await page.setViewportSize({ width: 1280, height: 800 })
  await fixture.replies(
    { text: "可以直接在预览中选取要调整的元素。" },
    { text: "已收到页面位置和截图。" }
  )
  await fixture.openApp(page)
  await startConversation(page, "请检查这个页面的布局。")
  const id = page.url().split("/").at(-1)!
  await splitRight(page, getAreas(page).first())
  await openAreaMenu(getAreas(page).last())
  await page.getByRole("menuitem", { name: "浏览器", exact: true }).click()
  const canvas = page.locator("canvas[aria-label='浏览器画面']")
  const pick = page.getByRole("button", { name: "选取", exact: true })
  await expect(page.getByRole("button", { name: "视口大小" })).toBeEnabled()
  await expect(pick).toBeDisabled()
  const source = await browser.newPage({
    viewport: { width: 600, height: 740 },
    locale: "zh-CN",
  })
  const script = await readFile(
    path.join(import.meta.dirname, "../../pkg/runtime/browser_pick.js"),
    "utf8"
  )
  await source.goto(fixture.state.url + "/web/v1/")
  const title = source.getByRole("heading", { level: 1 })
  await expect(title).toBeVisible()
  await source.evaluate(() => document.fonts.ready)
  await source.locator('input[type="password"]').fill("test-only")
  const connect = source.getByRole("button", { name: "连接", exact: true })
  await expect(connect).toBeEnabled()
  const result = await pickAtCenter(source, script, connect)
  result.component =
    "RuntimeRoutes > ServerConnectionProvider > TokenEntryPage > Button"
  expect(result.selector).toBe('button[type="submit"]')
  const data = (await source.screenshot({ type: "jpeg" })).toString("base64")
  const frame = {
    seq: 1,
    data,
    metadata: { deviceWidth: 600, deviceHeight: 740 },
  }
  stream.send({ type: "url", url: result.url })
  stream.sendImage(frame)
  await expect(pick).toBeEnabled()
  const box = (await canvas.boundingBox())!
  const scale = Math.min(box.width / 600, box.height / 740)
  const left = box.x + (box.width - 600 * scale) / 2,
    top = box.y + (box.height - 740 * scale) / 2
  const x = left + (result.rect.x + result.rect.width / 2) * scale,
    y = top + (result.rect.y + result.rect.height / 2) * scale
  const dir = process.env.OPENVAALA_WEB_FILE_ARTIFACTS
  const capture = async (step: string) => {
    if (!dir) return
    for (const colorScheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme })
      await expect(page.locator("html")).toHaveCSS("color-scheme", colorScheme)
      await page.screenshot({
        path: path.join(dir, `${colorScheme}-${step}.png`),
        animations: "disabled",
      })
    }
  }
  // 2. Esc 取消，迟到回复不再显示评论；加载和点选期间不转发任何输入。
  await pick.hover()
  await expect(
    page
      .locator("[data-slot=tooltip-content]:visible")
      .filter({ hasText: "点选元素，或拖动框选截图" })
  ).toBeVisible()
  await capture("pick-tooltip")
  await pick.click()
  await page.mouse.move(x, y)
  await expect(canvas).toHaveCSS("cursor", "crosshair")
  await capture("pick-mode")
  await page.mouse.click(x, y)
  await expect(page.getByRole("status", { name: "正在拾取元素" })).toBeVisible()
  await expect.poll(() => stream.calls.at(-1)?.method).toBe("browser/pick")
  await page.keyboard.press("Escape")
  stream.replyPick(result)
  await expect(pick).toHaveAttribute("aria-pressed", "false")
  const comment = page.getByRole("textbox", { name: "添加评论" })
  await expect(comment).toBeHidden()
  await pick.click()
  await page.mouse.click(x, y)
  await expect
    .poll(() => stream.calls.filter((c) => c.method === "browser/pick").length)
    .toBe(2)
  const params = stream.calls.at(-1)!.params
  expect(params.attachment_id).toBe("a1")
  expect(
    Math.abs(Number(params.x) - (result.rect.x + result.rect.width / 2))
  ).toBeLessThan(2)
  stream.replyPick(result)
  await expect(comment).toBeFocused()
  await comment.fill("请核对这个按钮的样式。")
  await expect(page.getByText("Button「连接」", { exact: true })).toBeVisible()
  await capture("selection-comment")
  for (const [name, step] of [
    ["添加", "add-tooltip"],
    ["添加并截图", "add-screenshot-tooltip"],
  ] as const) {
    await page.getByRole("button", { name, exact: true }).hover()
    await expect(
      page.locator('[data-slot="tooltip-content"]:visible')
    ).toHaveText(name)
    await capture(step)
  }
  await comment.press("Enter")
  const card = page.getByRole("button", { name: /Button「连接」/ })
  await expect(card).toBeVisible()
  await capture("draft")
  await card.click()
  const popup = page.locator('[data-slot="reference-preview"]')
  await expect(popup.getByText(result.component)).toBeVisible()
  await expect(popup.getByText(result.selector, { exact: true })).toBeVisible()
  await expect(popup.getByText(result.text, { exact: true })).toBeVisible()
  await comment.fill("请调整这个按钮的间距。")
  await capture("expanded")
  await popup.getByRole("button", { name: "回到来源" }).click()
  await expect(popup).toBeHidden()
  expect(stream.calls.some((c) => c.method === "browser/control")).toBe(false)
  // 3. 删除仅有文字的卡片，按下后移动 15px 仍应拾取，再选择添加并截图。
  await expect(page.getByRole("img", { name: /浏览器截图/ })).toHaveCount(0)
  await page.getByRole("button", { name: "移除引用" }).click()
  await pick.click()
  await page.mouse.move(x, y)
  await page.mouse.down()
  await page.mouse.move(x + 15, y)
  await page.mouse.up()
  await expect
    .poll(() => stream.calls.filter((c) => c.method === "browser/pick").length)
    .toBe(3)
  stream.replyPick(result)
  await comment.fill("请调整这个按钮的间距。")
  await page.getByRole("button", { name: "添加并截图" }).click()
  await expect(card).toBeVisible()
  // 4. 框选后等待确认，取消或重拖期间仍停在原帧。
  const addArea = page.getByRole("button", { name: "添加", exact: true })
  const discardArea = page.getByRole("button", { name: "取消", exact: true })
  const dragArea = async (x1: number, y1: number, x2: number, y2: number) => {
    await page.mouse.move(left + x1 * scale, top + y1 * scale)
    await page.mouse.down()
    await page.mouse.move(left + x2 * scale, top + y2 * scale, { steps: 5 })
    await page.mouse.up()
    await expect(addArea).toBeVisible()
    await expect(discardArea).toBeVisible()
    await expect(comment).toBeHidden()
  }
  await pick.click()
  await page.mouse.move(left + 510 * scale, top + 505 * scale)
  await page.mouse.down()
  await page.mouse.move(left + 90 * scale, top + 235 * scale, { steps: 6 })
  await capture("area-drag")
  await page.mouse.up()
  await expect(addArea).toBeVisible()
  await expect(discardArea).toBeVisible()
  await capture("area-confirm")
  await addArea.hover()
  await expect(
    page.locator('[data-slot="tooltip-content"]:visible')
  ).toHaveText("添加")
  await capture("area-confirm-tooltip")
  await discardArea.hover()
  await expect(
    page.locator('[data-slot="tooltip-content"]:visible')
  ).toHaveText("取消")
  await discardArea.click()
  await expect(addArea).toBeHidden()
  await expect(pick).toHaveAttribute("aria-pressed", "true")
  await stream.frame(2)
  await expect.poll(() => stream.inputs).toContainEqual({ type: "ack", seq: 2 })
  expect(await canvas.evaluate((c) => (c as HTMLCanvasElement).width)).toBe(600)
  await dragArea(100, 360, 530, 735)
  const bottomActions = (await addArea.boundingBox())!
  expect(bottomActions.y + bottomActions.height).toBeLessThan(top + 360 * scale)
  await capture("area-confirm-bottom")
  // 长按 Esc 只取消一次框选，不退出选取模式。
  await page.keyboard.down("Escape")
  await expect(addArea).toBeHidden()
  await page.keyboard.down("Escape")
  await page.keyboard.up("Escape")
  await expect(pick).toHaveAttribute("aria-pressed", "true")
  // 焦点在取消按钮上时，回车仍是取消，不加入图片。
  await dragArea(100, 360, 530, 735)
  await discardArea.press("Enter")
  await expect(addArea).toBeHidden()
  await expect(pick).toHaveAttribute("aria-pressed", "true")
  await dragArea(20, 20, 90, 90)
  await dragArea(440, 440, 90, 210)
  await addArea.click()
  await expect(pick).toHaveAttribute("aria-pressed", "false")
  await expect
    .poll(() => canvas.evaluate((c) => (c as HTMLCanvasElement).width))
    .toBe(160)
  stream.sendImage({ ...frame, seq: 3 })
  await expect
    .poll(() => canvas.evaluate((c) => (c as HTMLCanvasElement).width))
    .toBe(600)
  await pick.click()
  await page.mouse.move(900, 400)
  await page.mouse.down()
  await page.mouse.move(916, 400)
  await page.mouse.up()
  await expect(addArea).toBeVisible()
  await page.mouse.click(x, y)
  await expect(page.getByRole("status", { name: "正在拾取元素" })).toBeVisible()
  stream.replyPick(result)
  await expect(comment).toBeVisible()
  await comment.press("Escape")
  await pick.click()
  await dragArea(110, 360, 480, 425)
  await page.keyboard.press("Enter")
  await expect(pick).toHaveAttribute("aria-pressed", "false")
  expect(stream.calls.filter((c) => c.method === "browser/pick")).toHaveLength(
    4
  )
  expect(stream.inputs.filter((input) => input.type !== "ack")).toEqual([])
  // 5. 只由用户提交；核对消息中引用和三张图片的顺序、尺寸与历史只读卡片。
  const composer = getPanelComposer(getTabPanels(page).first())
  await composer.fill("请按评论修改。")
  await composer.press("Enter")
  await expect(getMessages(page).getByText("请按评论修改。")).toBeVisible()
  const messages = await fixture.messages(id)
  const parts = messages.find((m) =>
    m.content.some((c) => c?.reference)
  )!.content
  const index = parts.findIndex((c) => c?.reference)
  expect(parts[index]?.reference).toMatchObject({
    source: {
      kind: "browser_element",
      uri: result.url,
      browser_element: {
        executor_id: "local",
        selector: result.selector,
        component: result.component,
      },
    },
    excerpt: result.text,
    comment: "请调整这个按钮的间距。",
  })
  const images = parts.slice(index + 1).map((c) => c!.image!)
  expect(images).toHaveLength(3)
  const sizes = await page.evaluate(
    async (images) =>
      Promise.all(
        images.map(async (image) => {
          const img = new Image()
          img.src = image.data_url
          await img.decode()
          return [img.naturalWidth, img.naturalHeight]
        })
      ),
    images
  )
  expect(sizes[0]).toEqual([
    Math.ceil(result.rect.x + result.rect.width) - Math.floor(result.rect.x),
    Math.ceil(result.rect.y + result.rect.height) - Math.floor(result.rect.y),
  ])
  expect(Math.abs(sizes[1][0] - 350)).toBeLessThan(3)
  expect(Math.abs(sizes[2][0] - 370)).toBeLessThan(3)
  expect(Math.abs(sizes[2][1] - 65)).toBeLessThan(3)
  expect(images[2].alt).toBe(`浏览器截图：${result.url}`)
  await expect(
    getMessages(page).getByRole("button", { name: /Button「连接」/ })
  ).toBeVisible()
  await capture("sent")
  await card.click()
  await expect(popup.getByText("请调整这个按钮的间距。")).toBeVisible()
  await expect(comment).toBeHidden()
  await page.keyboard.press("Escape")
  // 6. 在真实网页的顶边和底边点选，四行评论仍能完整显示。
  await source.setViewportSize({ width: 600, height: 220 })
  for (const [target, step, seq] of [
    [title, "selection-top", 4],
    [source.getByText("切换服务器", { exact: true }), "selection-bottom", 5],
  ] as const) {
    await target.evaluate(
      (el, top) => el.scrollIntoView({ block: top ? "start" : "end" }),
      seq === 4
    )
    const edge = await pickAtCenter(source, script, target)
    stream.sendImage({
      ...frame,
      seq,
      metadata: { deviceWidth: 600, deviceHeight: 220 },
      data: (await source.screenshot({ type: "jpeg" })).toString("base64"),
    })
    await expect.poll(() => stream.inputs).toContainEqual({ type: "ack", seq })
    const top = box.y + (box.height - 220 * scale) / 2
    const targetY = top + edge.rect.y * scale
    await pick.click()
    await page.mouse.click(
      left + (edge.rect.x + edge.rect.width / 2) * scale,
      targetY + (edge.rect.height * scale) / 2
    )
    await expect(
      page.getByRole("status", { name: "正在拾取元素" })
    ).toBeVisible()
    stream.replyPick(edge)
    await comment.fill(
      seq === 4
        ? "标题与上方留一点距离。"
        : "调整这个入口的位置。\n与上面的按钮对齐。\n保留当前文字。\n确认手机上也方便点击。"
    )
    const label = page
      .getByText(seq === 4 ? "h1「输入 Token」" : "button「切换服务器」", {
        exact: true,
      })
      .last()
    const editor = page.getByRole("group", { name: "添加评论" })
    if (seq === 4) {
      await expect
        .poll(async () => (await label.boundingBox())!.y)
        .toBeGreaterThanOrEqual(targetY + edge.rect.height * scale + 3)
    } else {
      await expect
        .poll(async () => {
          const e = (await editor.boundingBox())!,
            l = (await label.boundingBox())!
          return e.y + e.height - l.y
        })
        .toBeLessThanOrEqual(-7)
    }
    await capture(step)
    await comment.press("Escape")
  }
  // 7. 拾取期间换尺寸，重选提示不等原请求返回。
  await pick.click()
  await page.mouse.click(box.x + box.width / 2, box.y + box.height / 2)
  await expect(page.getByRole("status", { name: "正在拾取元素" })).toBeVisible()
  stream.sendImage({ ...frame, seq: 6 })
  await expect(page.getByText(/请重新点选/)).toBeVisible()
  await expect(pick).toHaveAttribute("aria-pressed", "false")
  stream.replyPick({ ...result, viewport_height: 220 })
  await expect.poll(() => stream.inputs).toContainEqual({ type: "ack", seq: 6 })
  await expect(comment).toBeHidden()
  await source.close()
})

test.describe("browser selection on a phone", () => {
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true })
  test("browser touch pick errors, cancellation and screenshot", async ({
    page,
    fixture,
  }) => {
    const stream = await routeBrowser(page)
    await fixture.replies({ text: "已打开预览。" })
    await fixture.openApp(page)
    await getComposer(page).fill("手机点选")
    await page.getByRole("button", { name: "发送", exact: true }).tap()
    await expect(page).toHaveURL(/\/c\/[^/]+$/)
    await page.getByRole("button", { name: "标签页列表", exact: true }).tap()
    await page
      .getByRole("dialog", { name: "标签页", exact: true })
      .getByRole("button", { name: "浏览器", exact: true })
      .tap()
    await expect(page.getByRole("button", { name: "后退" })).toBeEnabled()
    stream.send({ type: "url", url: "https://example.org/" })
    await stream.frame(1)
    const pick = page.getByRole("button", { name: "选取", exact: true })
    const canvas = page.locator("canvas[aria-label='浏览器画面']")
    const box = (await canvas.boundingBox())!
    const tap = () =>
      page.touchscreen.tap(box.x + box.width / 2, box.y + box.height / 2)
    for (const button of [pick]) {
      const bounds = (await button.boundingBox())!
      expect(bounds.x + bounds.width).toBeLessThanOrEqual(390)
    }
    for (const error of ["browser is in a subframe", "stale", "cancel"]) {
      await pick.tap()
      await tap()
      await expect(
        page.getByRole("status", { name: "正在拾取元素" })
      ).toBeVisible()
      if (error === "browser is in a subframe") stream.replyPick(error)
      else
        stream.replyPick({
          url: "https://example.org/",
          title: "",
          text: "",
          selector: "button",
          rect: { x: 450, y: 200, width: 100, height: 100 },
          viewport_width: error === "stale" ? 999 : 1000,
          viewport_height: 500,
        })
      if (error === "cancel") {
        const comment = page.getByRole("textbox", { name: "添加评论" })
        await expect(comment).toBeVisible()
        await comment.press("Escape")
        await expect(comment).toBeHidden()
      } else {
        await expect(
          page.getByText(error === "stale" ? /请重新点选/ : /页面停在子 frame/)
        ).toBeVisible()
        await page.getByRole("button", { name: "关闭通知" }).tap()
      }
      await expect(pick).toHaveAttribute("aria-pressed", "false")
    }
    // 2. 位于下边缘的目标上方仍能容纳四行评论，两个操作都能点到。
    await pick.tap()
    const frameBottom = box.y + (box.height + box.width / 2) / 2
    await page.touchscreen.tap(box.x + box.width / 2, frameBottom - 56)
    await expect(
      page.getByRole("status", { name: "正在拾取元素" })
    ).toBeVisible()
    stream.replyPick({
      url: "https://example.org/",
      title: "",
      text: "Save",
      selector: "button",
      rect: { x: 450, y: 320, width: 100, height: 50 },
      viewport_width: 1000,
      viewport_height: 500,
    })
    const comment = page.getByRole("textbox", { name: "添加评论" })
    await comment.fill("第一行\n第二行\n第三行\n第四行")
    for (const name of ["添加", "添加并截图"]) {
      const button = page.getByRole("button", { name, exact: true })
      await expect
        .poll(async () => {
          const b = (await button.boundingBox())!
          return b.y + b.height
        })
        .toBeLessThanOrEqual(frameBottom)
      await button.tap({ trial: true })
    }
    await comment.press("Escape")
    await pick.tap()
    await tap()
    await expect(
      page.getByRole("status", { name: "正在拾取元素" })
    ).toBeVisible()
    stream.replyPick({
      url: "https://example.org/",
      title: "",
      text: "Save",
      selector: "button",
      rect: { x: 450, y: 200, width: 100, height: 100 },
      viewport_width: 1000,
      viewport_height: 500,
    })
    await page.getByRole("button", { name: "添加", exact: true }).tap()
    await expect(getComposer(page)).toBeVisible()
    await expect(page.getByRole("button", { name: "移除引用" })).toHaveCount(1)
    expect(stream.inputs.filter((input) => input.type !== "ack")).toEqual([])
  })
})

const markdownURL =
  "https://example.org/preview/dashboard?theme=light&view=activity"
const linkPreference = "openvaala.linkOpenBehavior"

test("Markdown link preference persists in general settings", async ({
  page,
  fixture,
}) => {
  await fixture.openApp(page)
  await page.getByRole("link", { name: "设置", exact: true }).click()
  const choice = page.locator("#link-open-behavior")
  await expect(choice).toHaveText("每次询问")
  for (const [label, stored] of [
    ["系统浏览器", "system"],
    ["工作区浏览器", "workspace"],
    ["每次询问", "ask"],
  ]) {
    await choice.click()
    await page.getByRole("menuitemradio", { name: label, exact: true }).click()
    expect(
      await page.evaluate((key) => localStorage.getItem(key), linkPreference)
    ).toBe(stored)
    await page.reload()
    await expect(choice).toHaveText(label)
  }
})

test("Markdown link picker, Alt override, context menu and existing Chrome tabs", async ({
  page,
  fixture,
  context,
}) => {
  // 1. 默认询问，记住工作区后用新标签而不是覆盖当前网页。
  const browser = await routeBrowser(page)
  await context.grantPermissions(["clipboard-read", "clipboard-write"])
  await fixture.replies({
    text: `请打开 [预览页面](${markdownURL}) 查看效果。`,
  })
  await fixture.openApp(page)
  await startConversation(page, "给我一个预览链接")
  const link = getMessages(page).getByRole("link", { name: "预览页面" })
  await link.click()
  await expect(page.getByText(markdownURL, { exact: true })).toBeVisible()
  await page.getByRole("checkbox", { name: "记住我的选择" }).check()
  await page.getByRole("button", { name: "在工作区浏览器打开" }).click()
  await expect
    .poll(() => browser.calls.at(-1)?.params)
    .toMatchObject({ action: "tab_new", url: markdownURL })
  expect(
    await page.evaluate((key) => localStorage.getItem(key), linkPreference)
  ).toBe("workspace")
  // 2. 临时询问不修改偏好，未选中文本时右键提供链接操作。
  await getTabButtons(page).first().click()
  await link.click({ modifiers: ["Alt"] })
  await expect(
    page.getByRole("checkbox", { name: "记住我的选择" })
  ).not.toBeChecked()
  await page.keyboard.press("Escape")
  await link.click({ button: "right" })
  for (const name of ["在工作区浏览器打开", "在系统浏览器打开", "复制链接"])
    await expect(page.getByRole("menuitem", { name })).toBeVisible()
  await page.getByRole("menuitem", { name: "复制链接" }).click()
  await expect
    .poll(() => page.evaluate(() => navigator.clipboard.readText()))
    .toBe(markdownURL)
  await link.click()
  await expect
    .poll(() => browser.calls.filter((c) => c.params.action === "tab_new"))
    .toHaveLength(2)
  await expect(getTabButtons(page)).toHaveCount(2)
})

for (const mode of ["empty", "missing", "virtual"] as const)
  test(`Markdown link workspace destination: ${mode}`, async ({
    page,
    fixture,
    context,
  }) => {
    const browser = await routeBrowser(page, mode)
    await page.addInitScript(
      (key) => localStorage.setItem(key, "workspace"),
      linkPreference
    )
    await context.route("https://example.org/**", (route) =>
      route.fulfill({ body: "preview" })
    )
    await fixture.replies({ text: `[预览页面](${markdownURL})` })
    await fixture.openApp(page)
    await startConversation(page, "链接预览")
    const link = getMessages(page).getByRole("link", { name: "预览页面" })
    if (mode === "virtual") {
      await link.click({ modifiers: ["Alt"] })
      await expect(
        page.getByRole("button", { name: "在工作区浏览器打开" })
      ).toBeDisabled()
      await page.keyboard.press("Escape")
      await link.click({ button: "right" })
      await expect(
        page.getByRole("menuitem", { name: "在工作区浏览器打开" })
      ).toBeDisabled()
      await page.keyboard.press("Escape")
      await expect(page.getByRole("menu")).toHaveCount(0)
    }
    await link.click()
    if (mode === "empty") {
      await expect
        .poll(() => browser.calls.at(-1)?.params.open_url)
        .toBe(markdownURL)
      expect(browser.calls.map((c) => c.method)).toEqual([
        "browser/list",
        "browser/attach",
      ])
      return
    }
    await expect(
      page.getByText(
        mode === "virtual" ? /当前对话没有可用/ : /安装 agent-browser/
      )
    ).toBeVisible()
    const popup = page.waitForEvent("popup")
    await page.getByRole("button", { name: "改用系统浏览器打开" }).click()
    await expect(await popup).toHaveURL(markdownURL)
  })

test("browser clipboard shortcuts exchange only user-requested plain text", async ({
  page,
  fixture,
  context,
}) => {
  const browser = await routeBrowser(page)
  await context.grantPermissions(["clipboard-read", "clipboard-write"])
  await fixture.replies({ text: "剪贴板" })
  await fixture.openApp(page)
  await startConversation(page, "打开浏览器")
  await openAreaMenu(getAreas(page).first())
  await page.getByRole("menuitem", { name: "浏览器", exact: true }).click()
  await expect(page.getByRole("button", { name: "视口大小" })).toBeEnabled()
  await expect(page.getByRole("menu")).toHaveCount(0)
  await browser.frame(1)
  await expect
    .poll(() => browser.inputs)
    .toContainEqual({ type: "ack", seq: 1 })
  await page.locator("canvas[aria-label='浏览器画面']").click()
  for (const [key, text] of [
    ["c", "复制内容"],
    ["x", "剪切内容"],
  ]) {
    await page.keyboard.press("Control+" + key)
    await expect
      .poll(() =>
        browser.inputs.filter((i) => i.type === "input_read_clipboard").at(-1)
      )
      .toEqual(
        key === "c"
          ? { type: "input_read_clipboard" }
          : { type: "input_read_clipboard", cut: true, modifiers: 2 }
      )
    expect(browser.inputs).toContainEqual(
      expect.objectContaining({
        type: "input_keyboard",
        eventType: "rawKeyDown",
        key,
      })
    )
    browser.send({ type: "clipboard", text })
    await expect
      .poll(() => page.evaluate(() => navigator.clipboard.readText()))
      .toBe(text)
  }
  browser.send({ type: "clipboard", text: "未经请求" })
  await page.keyboard.press("Control+v")
  await expect
    .poll(() => browser.inputs.filter((i) => i.type === "input_insert_text"))
    .toEqual([{ type: "input_insert_text", text: "剪切内容" }])
})

test("browser console keeps the recent page errors and attaches them without sending", async ({
  page,
  fixture,
}) => {
  const browser = await routeBrowser(page)
  await fixture.replies({ text: "浏览器回复" })
  await fixture.openApp(page)
  await startConversation(page, "浏览器日志")
  await splitRight(page, getAreas(page).first())
  await openAreaMenu(getAreas(page).last())
  await page.getByRole("menuitem", { name: "浏览器", exact: true }).click()
  await expect(page.getByRole("button", { name: "视口大小" })).toBeEnabled()
  browser.send({ type: "url", url: "https://example.org/old" })
  browser.send({ type: "console", level: "error", text: "evicted message" })
  for (let i = 1; i < 200; i++)
    browser.send({ type: "console", level: "warning", text: `Notice ${i}` })
  browser.send({
    type: "page_error",
    text: "Cannot load page data",
    url: "https://example.org/app.js",
    line: 3,
  })
  browser.send({ type: "url", url: "https://example.org/new" })
  browser.send({ type: "command", id: "old", action: "click" })
  browser.send({ type: "command", id: "new", action: "open" })
  browser.send({ type: "command", id: "layout", action: "set_viewport" })
  browser.send({ type: "result", id: "old" })
  await expect(page.getByText("正在执行 open", { exact: true })).toBeVisible()
  browser.send({ type: "result", id: "new" })
  await expect(page.getByText("正在执行 open", { exact: true })).toHaveCount(0)
  const consoleButton = page.getByRole("button", {
    name: "控制台",
    exact: true,
  })
  await expect(consoleButton).toHaveText("1")
  await consoleButton.click()
  const dialog = page.getByRole("region", { name: "控制台" })
  await expect(dialog.getByText("evicted message")).toHaveCount(0)
  await expect(dialog.getByText("Cannot load page data")).toHaveCount(1)
  const attach = dialog.getByRole("button", { name: "附入全部报错" })
  await attach.hover()
  const dir = process.env.OPENVAALA_BROWSER_ARTIFACTS
  if (dir)
    await page.screenshot({ path: path.join(dir, "web-console-hover.png") })
  await attach.click()
  const chip = getTabPanels(page)
    .first()
    .getByRole("button", { name: "Cannot load page data", exact: true })
  await chip.click()
  await expect(page.getByText("app.js:3", { exact: true })).toBeVisible()
  await expect(
    page.getByRole("blockquote").getByText("Cannot load page data")
  ).toBeVisible()
  const comment = page.getByRole("textbox", { name: "添加评论" })
  await comment.fill("请检查加载失败")
  await page.keyboard.press("Escape")
  await chip.click()
  await expect(comment).toHaveValue("请检查加载失败")
  await page.keyboard.press("Escape")
  await getTabPanels(page)
    .first()
    .getByRole("button", { name: "移除引用" })
    .click()
  await expect(chip).toHaveCount(0)
})
