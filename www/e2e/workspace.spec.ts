import type { BrowserElementInfo } from "../src/lib/api/protocol.gen"
import type { Locator, Page } from "@playwright/test"
import { expect, startConversation, test } from "./fixture"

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
                  ? [{ id: "local", kind: "virtual", capabilities: [] }]
                  : [
                      {
                        id: "local",
                        kind: "local",
                        capabilities: ["terminal", "browser"],
                      },
                      {
                        id: "test-ssh",
                        kind: "ssh",
                        capabilities: ["terminal", "browser"],
                      },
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

// 按面板实际宽度从独立按钮或更多菜单打开设置。
async function openBrowserSettings(page: Page, title: string) {
  const button = page.getByRole("button", { name: title, exact: true })
  if (await button.isVisible()) {
    await button.click()
    return
  }
  await page.getByRole("button", { name: "更多浏览器操作" }).click()
  await page.getByRole("menuitem", { name: new RegExp(`^${title}`) }).hover()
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
  await page.getByRole("menuitem", { name: "local", exact: true }).click()
  const canvas = getTabPanels(page).locator("canvas[aria-label='浏览器画面']")
  await expect(
    page.getByRole("button", { name: "更多浏览器操作" })
  ).toBeEnabled()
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
  await openBrowserSettings(page, "画质和帧率")
  const streamRate = page.getByRole("menuitem", { name: "60 FPS" })
  await streamRate.click()
  await expect
    .poll(() => browser.inputs.at(-1))
    .toEqual({ type: "config", maxFps: 60, pacing: "push" })
  // 5. 两种预设的尺寸独立于 JPEG。切走时断开，重新选中时不重放导航。
  for (const [name, width, height] of [
    ["桌面 1920×1080", 1920, 1080],
    ["手机 390×844", 390, 844],
  ] as const) {
    await openBrowserSettings(page, "窗口大小")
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

test("Chrome tabs select, close and create without leaving the workspace tab", async ({
  page,
  fixture,
}) => {
  // 1. 同一浏览器接入收到两个网页，直接在标签条切换。
  const browser = await routeBrowser(page)
  await fixture.replies({ text: "预览已打开" })
  await fixture.openApp(page)
  await startConversation(page, "多标签预览")
  await openAreaMenu(getAreas(page).first())
  await page.getByRole("menuitem", { name: "浏览器", exact: true }).click()
  await page.getByRole("menuitem", { name: "local", exact: true }).click()
  await expect(
    page.getByRole("button", { name: "更多浏览器操作" })
  ).toBeEnabled()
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
  await page.getByRole("tab", { name: "路线" }).click()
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
  await page.getByRole("tab", { name: "首页" }).click({ button: "middle" })
  await expect
    .poll(() => browser.calls.at(-1)?.params)
    .toMatchObject({ action: "tab_close", tab_id: "t1" })
  browser.send({ type: "tabs", tabs: [{ ...tabs[1], active: true }] })
  await expect(page.getByRole("tablist", { name: /^网页标签/ })).toHaveCount(0)
  await page.getByRole("button", { name: "新建标签页" }).click()
  await expect
    .poll(() =>
      browser.calls
        .filter((c) => c.method === "browser/control")
        .map((c) => c.params.action)
    )
    .toEqual(["tab_select", "tab_close", "tab_new"])
  expect(browser.calls.at(-1)?.params).not.toHaveProperty("tab_id")
})
