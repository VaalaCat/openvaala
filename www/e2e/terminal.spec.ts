import type { Locator, Page } from "@playwright/test"
import {
  closeTerminalTabs,
  controlConnection,
  expect,
  getComposer,
  startConversation,
  test,
  type WebUIFixture,
} from "./fixture"

function getAreas(page: Page): Locator {
  return page.locator(".flexlayout__tabset")
}

// 终端的屏幕：xterm 的 DOM 渲染把每一行画成一个元素；有几个终端同时显示时用 scope 限定在某个终端里
function getScreen(scope: Page | Locator): Locator {
  return scope.locator(".xterm-rows:visible")
}

// 连接断开时终端右下角的「连接已断开，正在重连」
function getReconnectingNotice(page: Page): Locator {
  return page.getByRole("status").filter({ hasText: "连接已断开，正在重连" })
}

// 区域「+」菜单里新开终端
async function openTerminalFromAreaMenu(page: Page): Promise<void> {
  await getAreas(page)
    .first()
    .getByRole("button", { name: "区域操作", exact: true })
    .click()
  await page
    .getByRole("menu")
    .getByRole("menuitem", { name: "终端", exact: true })
    .click()
}

// 在终端里输入一行命令并回车；键盘输入落在 xterm 的输入框上
async function runCommand(page: Page, command: string): Promise<void> {
  await page.keyboard.type(command)
  await page.keyboard.press("Enter")
}

// 对话已建好，终端开在这条对话的工作目录里
async function startConversationWithTerminal(
  page: Page,
  fixture: WebUIFixture
): Promise<void> {
  await fixture.replies({ text: "好的" })
  await fixture.openApp(page)
  await startConversation(page, "终端用的对话")
  await openTerminalFromAreaMenu(page)
  await expect(page.locator(".xterm-helper-textarea:visible")).toBeFocused()
}

// 触屏设备在输入框里按回车是换行；用发送按钮开始对话。
async function startNarrowConversation(
  page: Page,
  text: string
): Promise<void> {
  await getComposer(page).fill(text)
  await page.getByRole("button", { name: "发送", exact: true }).click()
  await expect(page).toHaveURL(/\/c\/[^/]+$/)
}

test.describe("desktop", () => {
  test.use({ viewport: { width: 1280, height: 800 } })

  // 终端归 serve 持有，页面关掉后 shell 还在运行；用例结束时关掉标签页来结束它们
  test.afterEach(async ({ page }) => {
    await closeTerminalTabs(page).catch(() => undefined)
  })

  test("disconnect_shows_reconnecting", async ({ page, fixture }) => {
    const connection = await controlConnection(page)
    await startConversationWithTerminal(page, fixture)
    await runCommand(page, "echo before-$((6*7))")
    await expect(getScreen(page)).toContainText("before-42")
    await connection.disconnect()
    await expect(getReconnectingNotice(page)).toBeVisible()
    await connection.reconnect()
    await expect(getScreen(page)).toContainText("before-42")
    await expect(getReconnectingNotice(page)).toHaveCount(0)
    await page.locator(".xterm-screen:visible").click()
    await expect(page.locator(".xterm-helper-textarea:visible")).toBeFocused()
    await runCommand(page, "echo after-$((1+1))")
    await expect(getScreen(page)).toContainText("after-2")
  })
})

test.describe("narrow", () => {
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true })

  test("narrow_terminal_has_a_key_toolbar_and_keeps_its_screen_when_switching_tabs", async ({
    page,
    fixture,
  }) => {
    // 1. 从标签页抽屉新开终端，窄屏下面有按键条。
    await fixture.replies({ text: "好的" })
    await fixture.openApp(page)
    await startNarrowConversation(page, "窄屏终端对话")
    const tabsButton = page.getByRole("button", {
      name: "标签页列表",
      exact: true,
    })
    await tabsButton.click()
    const drawer = page.getByRole("dialog", { name: "标签页", exact: true })
    await drawer.getByRole("button", { name: "终端", exact: true }).click()
    await expect(drawer).toBeHidden()
    await expect(tabsButton).toHaveText("2")
    const toolbar = page.getByRole("toolbar", { name: "终端按键" })
    await page.locator(".terminal-viewport").click()
    await toolbar
      .getByRole("button", { name: "更多终端按键", exact: true })
      .click()
    await expect(toolbar).toBeVisible()
    await expect(
      toolbar.getByRole("button", { name: "Ctrl+C", exact: true })
    ).toBeEnabled()
    // 2. 按键条上的 Enter 和 Ctrl+C 能发给终端。
    await page.keyboard.type("echo $((6*7))")
    await toolbar.getByRole("button", { name: "Enter", exact: true }).click()
    await expect(getScreen(page)).toContainText("42")
    await page.keyboard.type("sleep 100")
    await toolbar.getByRole("button", { name: "Enter", exact: true }).click()
    await toolbar.getByRole("button", { name: "Ctrl+C", exact: true }).click()
    await runCommand(page, "echo back-$((1+1))")
    await expect(getScreen(page)).toContainText("back-2")
    // 3. 切到对话再切回终端，屏幕内容还在。
    await tabsButton.click()
    await drawer.getByRole("button", { name: /^窄屏终端对话/ }).click()
    await expect(page.getByRole("region", { name: "消息" })).toContainText(
      "好的"
    )
    await expect(getScreen(page)).toHaveCount(0)
    await tabsButton.click()
    await drawer.getByRole("button", { name: /^local / }).click()
    await expect(getScreen(page)).toContainText("42")
    await expect(getScreen(page)).toContainText("back-2")
  })
})
