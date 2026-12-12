import type { Page } from "@playwright/test"
import { expect, test } from "./fixture"

// 模拟 MyGo 在 macOS 隐藏标题栏时注入的 CSS 变量：40px 标题栏，inset 是绿灯右缘（三个 12px 圆点从 X=8 起，间距 8px）
const trafficLightInset = 60
// 品牌和顶栏内容与红绿灯之间的间距（0.5rem）
const trafficLightGap = 8
const titleBarHeight = 40

type TitleBarListener = (titleBar: { height: number }) => void

async function simulateMacShell(page: Page, { pushEvent = true } = {}) {
  await page.addInitScript(
    ({ height, inset, pushEvent }) => {
      // 与 MyGo 一样用样式表注入，文档开始时 documentElement 还不存在
      const sheet = new CSSStyleSheet()
      const listeners: TitleBarListener[] = []
      const setTitleBar = (value: number) => {
        sheet.replaceSync(
          `:root{--mygo-titlebar-height:${value}px;--mygo-titlebar-inset-left:${value ? inset : 0}px}`
        )
        if (pushEvent)
          listeners.forEach((listener) => listener({ height: value }))
      }
      document.adoptedStyleSheets = [sheet]
      setTitleBar(height)
      Object.assign(window, { setTitleBar })
      // 页面脚本之后才订阅事件，与 MyGo 一致；全屏时 MyGo 推送高度 0
      if (pushEvent)
        Object.defineProperty(window, "mygo", {
          value: {
            on: (name: string, listener: TitleBarListener) => {
              if (name === "mygo:title-bar") listeners.push(listener)
            },
          },
        })
    },
    { height: titleBarHeight, inset: trafficLightInset, pushEvent }
  )
}

// 在红绿灯位置画半透明色块，截图审查用
async function markTrafficLights(page: Page) {
  await page.evaluate(
    ([height, inset]) => {
      document.getElementById("traffic-light-mark")?.remove()
      const mark = document.createElement("div")
      mark.id = "traffic-light-mark"
      mark.style.cssText = `position:fixed;left:0;top:0;width:${inset}px;height:${height}px;z-index:99999;pointer-events:none`
      // 三个直径 12px、间距 8px 的圆点，从 X=8 起，垂直居中
      for (const color of ["#ff5f57", "#febc2e", "#28c840"]) {
        const dot = document.createElement("div")
        dot.style.cssText = `position:absolute;top:${(height - 12) / 2}px;width:12px;height:12px;border-radius:50%;background:${color}`
        dot.style.left = `${8 + mark.children.length * 20}px`
        mark.append(dot)
      }
      document.body.append(mark)
    },
    [titleBarHeight, trafficLightInset]
  )
}

// 模拟进入或退出全屏：MyGo 把变量和事件同时改成新的标题栏高度
async function setTitleBar(page: Page, height: number) {
  await page.evaluate(
    (value) =>
      (window as unknown as { setTitleBar(h: number): void }).setTitleBar(
        value
      ),
    height
  )
}

async function getFirstButtonLeft(page: Page) {
  const box = await page.locator("[data-sidebar=trigger]").boundingBox()
  return box?.x ?? 0
}

test("mac_shell_top_bar_drags_and_clears_traffic_lights", async ({
  page,
  fixture,
}) => {
  await simulateMacShell(page)
  await fixture.openApp(page)
  const header = page.locator("header").first()
  await expect(header).toHaveCSS("--app-region", "drag")
  // 1. 侧栏展开：顶栏在侧栏右侧，红绿灯压在侧栏顶部空白上，不压任何按钮。
  const sidebarHeader = page.locator("[data-server-connection-header]")
  const serverButton = sidebarHeader.getByRole("button").first()
  expect((await serverButton.boundingBox())!.y).toBeGreaterThanOrEqual(
    titleBarHeight
  )
  // 展开：侧栏顶行与顶栏底边同一 y，品牌在红绿灯右侧，侧栏右竖线从窗口顶部开始
  const titleRow = page.locator("[data-sidebar=sidebar] > div[aria-hidden]")
  const brand = titleRow.getByText("OpenVaala")
  const rowBox = (await titleRow.boundingBox())!
  const headerBox = (await page.locator("header").first().boundingBox())!
  expect(rowBox.y + rowBox.height).toBe(headerBox.y + headerBox.height)
  await expect(brand).toBeVisible()
  expect(
    (await brand.locator("..").locator("img").boundingBox())!.x
  ).toBeGreaterThanOrEqual(trafficLightInset + trafficLightGap)
  const container = page.locator("[data-slot=sidebar-container]")
  expect((await container.boundingBox())!.y).toBe(0)
  await expect(container).toHaveCSS("border-right-width", "1px")
  await page.screenshot({
    path: "/tmp/openvaala-webview-mac-titlebar-sidebar-open-clean.png",
  })
  await markTrafficLights(page)
  await page.screenshot({
    path: "/tmp/openvaala-webview-mac-titlebar-sidebar-open.png",
  })
  await page.evaluate(() => document.documentElement.classList.add("dark"))
  await page.screenshot({
    path: "/tmp/openvaala-webview-mac-titlebar-sidebar-open-dark.png",
  })
  await page.evaluate(() => document.documentElement.classList.remove("dark"))
  // 2. 侧栏收起：等侧栏宽度稳定为 48px，顶栏第一个按钮让到红绿灯右侧。
  // 收起动画进行中，标题栏底线始终由同一层从 x=0 画到右缘，顶栏和侧栏顶行都没有自己的底线
  const frames = await page.evaluate(
    () =>
      new Promise<
        { left: number; right: number; borders: number[]; width: number }[]
      >((resolve) => {
        const line = document.querySelector<HTMLElement>(
          "[data-slot=sidebar-wrapper] > div[aria-hidden]"
        )!
        const owners = [
          document.querySelector("header")!,
          document.querySelector("[data-sidebar=sidebar] > div[aria-hidden]")!,
        ]
        const samples: {
          left: number
          right: number
          borders: number[]
          width: number
        }[] = []
        const sample = () => {
          const box = line.getBoundingClientRect()
          samples.push({
            left: box.left,
            right: box.right,
            borders: owners.map((owner) =>
              parseFloat(getComputedStyle(owner).borderBottomWidth)
            ),
            width: document
              .querySelector("[data-slot=sidebar-container]")!
              .getBoundingClientRect().width,
          })
          if (samples.length < 40) requestAnimationFrame(sample)
          else resolve(samples)
        }
        document.querySelector<HTMLElement>("[data-sidebar=trigger]")!.click()
        requestAnimationFrame(sample)
      })
  )
  expect(
    new Set(frames.map((frame) => Math.round(frame.width))).size
  ).toBeGreaterThan(2)
  for (const frame of frames) {
    expect(frame.left).toBe(0)
    expect(frame.right).toBe(1280)
    expect(frame.borders).toEqual([0, 0])
  }
  const sidebarContainer = page.locator("[data-slot=sidebar-container]")
  await expect
    .poll(async () => (await sidebarContainer.boundingBox())?.width)
    .toBe(48)
  expect(await getFirstButtonLeft(page)).toBeGreaterThanOrEqual(
    trafficLightInset + trafficLightGap
  )
  expect((await serverButton.boundingBox())!.y).toBeGreaterThanOrEqual(
    titleBarHeight
  )
  // 收起：侧栏顶行高度归 0，品牌不显示
  expect((await titleRow.boundingBox())!.height).toBe(0)
  // 顶栏横贯全宽，图标栏（含它的右分割线）从标题栏下方开始，红绿灯区域没有竖线
  expect((await page.locator("header").first().boundingBox())!.x).toBe(0)
  expect((await sidebarContainer.boundingBox())!.y).toBeGreaterThanOrEqual(
    titleBarHeight
  )
  await page.evaluate(() =>
    document.getElementById("traffic-light-mark")?.remove()
  )
  await page.screenshot({
    path: "/tmp/openvaala-webview-mac-titlebar-sidebar-closed-clean.png",
  })
  await markTrafficLights(page)
  await page.screenshot({
    path: "/tmp/openvaala-webview-mac-titlebar-sidebar-closed.png",
  })
})

test("mac_shell_full_screen_toggles_drag_region_and_brand", async ({
  page,
  fixture,
}) => {
  await simulateMacShell(page)
  await fixture.openApp(page)
  const header = page.locator("header").first()
  const titleRow = page.locator("[data-sidebar=sidebar] > div[aria-hidden]")
  const sidebarHeader = page.locator("[data-server-connection-header]")
  await expect(header).toHaveCSS("--app-region", "drag")
  await expect(titleRow).toBeVisible()
  // 进入全屏：红绿灯隐藏，拖动区、品牌行和留白消失
  await setTitleBar(page, 0)
  await expect(header).not.toHaveCSS("--app-region", "drag")
  await expect(titleRow).toBeHidden()
  expect((await sidebarHeader.boundingBox())!.y).toBe(0)
  // 退出全屏：恢复
  await setTitleBar(page, titleBarHeight)
  await expect(header).toHaveCSS("--app-region", "drag")
  await expect(titleRow).toBeVisible()
  expect((await sidebarHeader.boundingBox())!.y).toBeGreaterThanOrEqual(
    titleBarHeight
  )
})

test("mac_shell_standalone_page_has_drag_strip", async ({ page, fixture }) => {
  await simulateMacShell(page)
  await page.routeWebSocket(/\/api\/v1\/openvaala/, (socket) => {
    socket.onMessage(() => undefined)
  })
  await page.goto(
    fixture.state.url +
      "/web/v1/#token=" +
      encodeURIComponent(fixture.state.token)
  )
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("正在连接…")
  const strip = page.locator("main > div[aria-hidden]")
  await expect(strip).toHaveCSS("--app-region", "drag")
  expect((await strip.boundingBox())!.height).toBe(titleBarHeight)
  await markTrafficLights(page)
  await page.screenshot({
    path: "/tmp/openvaala-webview-mac-titlebar-standalone.png",
  })
})

test("browser_top_bar_unchanged_without_shell_variables", async ({
  page,
  fixture,
}) => {
  await fixture.openApp(page)
  const sidebarHeader = page.locator("[data-server-connection-header]")
  expect((await sidebarHeader.boundingBox())!.y).toBe(0)
  // 没有 MyGo 隐藏标题栏的信号时，顶栏不是拖动区
  await expect(page.locator("header").first()).not.toHaveCSS(
    "--app-region",
    "drag"
  )
  await page.screenshot({
    path: "/tmp/openvaala-webview-browser-unchanged.png",
  })
})

test("mac_shell_variables_alone_enable_drag_region", async ({
  page,
  fixture,
}) => {
  // 文档开始时的事件早于页面订阅，只有变量也要启用拖动
  await simulateMacShell(page, { pushEvent: false })
  await fixture.openApp(page)
  await expect(page.locator("header").first()).toHaveCSS("--app-region", "drag")
})
