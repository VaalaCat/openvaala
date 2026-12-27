import type { Locator, Page } from "@playwright/test"
import {
  expect,
  getComposer,
  startConversation,
  test,
  type DesktopServerEvent,
  type WebUIFixture,
} from "./fixture"

// 打开区域「+」菜单
async function openAreaMenu(page: Page): Promise<void> {
  await page
    .locator(".flexlayout__tabset")
    .first()
    .getByRole("button", { name: "区域操作", exact: true })
    .click()
}

// 测试页面从 127.0.0.1 打开本机桌面，默认只读；发送键鼠前关掉。
async function allowControl(page: Page): Promise<void> {
  const readOnly = page.getByRole("button", { name: "只读", exact: true })
  await expect(readOnly).toHaveAttribute("aria-pressed", "true")
  await readOnly.click()
  await expect(readOnly).toHaveAttribute("aria-pressed", "false")
}

async function openDesktop(page: Page): Promise<Locator> {
  await openAreaMenu(page)
  await page.getByRole("menuitem", { name: "桌面", exact: true }).click()
  return page.getByRole("img", { name: "local 的桌面画面" })
}

// 收集假 VNC server 收到的输入；取走事件时不保留画面请求。
function collectDesktopInputs(fixture: WebUIFixture) {
  const inputs: DesktopServerEvent[] = []
  return async () => {
    inputs.push(
      ...(await fixture.takeDesktopEvents()).filter(
        (event) => event.Kind !== "update_request"
      )
    )
    return inputs
  }
}

const key = (Keysym: number, IsDown: boolean) =>
  expect.objectContaining({ Kind: "key", Keysym, IsDown })

test("click_and_type", async ({ page, fixture, context }) => {
  await fixture.openApp(page)
  await startConversation(page, "桌面键鼠和输入法")
  const surface = await openDesktop(page)
  await allowControl(page)
  const inputs = collectDesktopInputs(fixture)
  await surface.click()
  await page.keyboard.press("Control+c")
  const cdp = await context.newCDPSession(page)
  await cdp.send("Input.imeSetComposition", {
    text: "nihao",
    selectionStart: 5,
    selectionEnd: 5,
  })
  await cdp.send("Input.insertText", { text: "你好" })
  await cdp.send("Input.insertText", { text: "，" })
  await cdp.detach()

  await expect
    .poll(async () => (await inputs()).filter((event) => event.Kind === "key"))
    .toEqual([
      key(0xffe3, true),
      key(0x63, true),
      key(0x63, false),
      key(0xffe3, false),
      key(0x01004f60, true),
      key(0x01004f60, false),
      key(0x0100597d, true),
      key(0x0100597d, false),
      key(0x0100ff0c, true),
      key(0x0100ff0c, false),
    ])
  const pointers = (await inputs()).filter((event) => event.Kind === "pointer")
  expect(pointers.slice(-2).map((event) => event.Buttons)).toEqual([1, 0])
})

test.describe("desktop phone", () => {
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true })

  test("desktop key bar sends modifiers and text", async ({
    page,
    fixture,
  }) => {
    await fixture.openApp(page)
    await getComposer(page).fill("手机桌面按键条")
    await page.getByRole("button", { name: "发送", exact: true }).click()
    await expect(page).toHaveURL(/\/c\/[^/]+$/)
    await page.getByRole("button", { name: "标签页列表", exact: true }).click()
    await page
      .getByRole("dialog", { name: "标签页", exact: true })
      .getByRole("button", { name: "桌面", exact: true })
      .click()
    const surface = page.getByRole("img", { name: "local 的桌面画面" })
    await expect(surface).toBeVisible()
    await allowControl(page)
    const inputs = collectDesktopInputs(fixture)
    await page.getByRole("button", { name: "文本输入", exact: true }).tap()
    const keyboard = page.getByRole("textbox", { name: "文本输入" })
    await expect(keyboard).toBeFocused()
    const ctrl = page.getByRole("button", { name: "Ctrl", exact: true })
    await ctrl.tap()
    await expect(ctrl).toHaveAttribute("aria-pressed", "true")
    await expect(keyboard).toBeFocused()
    await page.keyboard.insertText("a")
    await expect(ctrl).toHaveAttribute("aria-pressed", "false")
    await keyboard.evaluate((input) => {
      for (const inputType of ["deleteContentBackward", "insertLineBreak"])
        input.dispatchEvent(
          new InputEvent("beforeinput", { inputType, cancelable: true })
        )
    })
    await expect
      .poll(async () => (await inputs()).filter(({ Kind }) => Kind === "key"))
      .toEqual([
        key(0xffe3, true),
        key(97, true),
        key(97, false),
        key(0xffe3, false),
        key(0xff08, true),
        key(0xff08, false),
        key(0xff0d, true),
        key(0xff0d, false),
      ])
    await page.getByRole("button", { name: "只读", exact: true }).tap()
    await expect(keyboard).not.toBeFocused()
    await expect(ctrl).toBeHidden()
  })
})
