import path from "node:path"
import type { Page } from "@playwright/test"
import { expect, getComposer, test } from "./fixture"

// 读取浏览器解析后的安装入口，检查嵌入资源可以正常安装和加载。
async function getStartURL(page: Page) {
  // 1. 在深层业务路由读取清单，检查字段、作用范围和安装条件。
  const cdp = await page.context().newCDPSession(page)
  const { url, errors, manifest } = await cdp.send("Page.getAppManifest")
  expect(errors).toEqual([])
  const scope = new URL("/web/v1/", page.url()).href
  expect(url).toBe(scope + "manifest.webmanifest")
  expect(manifest).toMatchObject({
    name: "OpenVaala",
    display: "kStandalone",
    scope,
    startUrl: scope + "?launch=pwa",
  })
  expect(
    (await cdp.send("Page.getInstallabilityErrors")).installabilityErrors
  ).toEqual([])
  const response = await page.request.get(url)
  expect(response.headers()["content-type"]).toBe("application/manifest+json")

  // 2. 按清单和 iOS 入口加载图片，核对实际解码尺寸。
  const manifestJSON = await response.json()
  expect(manifestJSON.short_name).toBe("OpenVaala")
  expect(manifestJSON.background_color).toBe("#878787")
  // 非全屏 WebAPK 的原生底栏使用浏览器默认色，不强制使用浅色。
  expect(manifestJSON).not.toHaveProperty("theme_color")
  const icons: { src: string; sizes: string; purpose?: string }[] =
    manifestJSON.icons
  expect(icons.map(({ sizes, purpose }) => [sizes, purpose])).toEqual([
    ["192x192", undefined],
    ["512x512", undefined],
    ["512x512", "maskable"],
  ])
  const touchIcon = await page
    .locator('link[rel="apple-touch-icon"]')
    .getAttribute("href")
  expect(touchIcon).toBeTruthy()
  for (const { src, sizes } of [
    ...icons,
    { src: touchIcon!, sizes: "180x180" },
  ]) {
    const iconURL = new URL(src, url).href
    const iconResponse = await page.request.get(iconURL)
    expect(iconResponse.headers()["content-type"]).toBe("image/png")
    expect(
      await page.evaluate(async (src) => {
        const icon = new Image()
        icon.src = src
        await icon.decode()
        return `${icon.naturalWidth}x${icon.naturalHeight}`
      }, iconURL)
    ).toBe(sizes)
  }
  return manifest.startUrl!
}

for (const transport of ["runtime", "relay"] as const) {
  test(`installed app reconnects to the saved ${transport}`, async ({
    page,
    context,
    fixture,
  }) => {
    async function checkLaunch() {
      // 1. 从已经连上的服务器页读取安装入口，模拟同浏览器配置下重新启动。
      await expect(page).toHaveURL(/\/web\/v1\/s\/[^/#]+$/)
      const serverPage = page.url()
      const startURL = await getStartURL(page)
      const installed = await context.newPage()
      await installed.goto(startURL)
      await expect(installed).toHaveURL(serverPage)
      await expect(getComposer(installed)).toBeVisible()

      // 2. 确认首次导入只写入本机存储，安装入口和重新连接不需要地址凭证。
      expect(new URL(startURL).hash).toBe("")
      expect(
        await installed.evaluate(() =>
          navigator.serviceWorker.getRegistrations()
        )
      ).toEqual([])
    }
    if (transport === "runtime") {
      await fixture.openApp(page)
      await checkLaunch()
    } else {
      await fixture.withWorldRuntime(
        async ({ link }) => {
          await page.goto(link)
          await checkLaunch()
        },
        { joinDomain: false }
      )
    }
  })
}

test("installed mobile app keeps controls inside the safe area", async ({
  page,
  context,
  fixture,
}) => {
  // 1. 模拟独立窗口和系统安全区，检查页头和输入区仍在可见区域内。
  const cdp = await context.newCDPSession(page)
  await page.setViewportSize({ width: 390, height: 844 })
  await cdp.send("Emulation.setEmulatedMedia", {
    features: [{ name: "display-mode", value: "standalone" }],
  })
  await cdp.send("Emulation.setSafeAreaInsetsOverride", {
    insets: { top: 48, bottom: 32, left: 8, right: 8 },
  })
  await fixture.openApp(page)
  const toggle = page.getByRole("button", { name: "切换侧栏" })
  const composer = page.locator("form").filter({ has: getComposer(page) })
  await expect(composer).toBeVisible()
  expect((await toggle.boundingBox())!.y).toBeGreaterThanOrEqual(48)
  const composerBounds = (await composer.boundingBox())!
  expect(composerBounds.y + composerBounds.height).toBeLessThanOrEqual(812)
  const directory = process.env.PWA_SCREENSHOTS
  if (directory)
    await page.screenshot({
      animations: "disabled",
      path: path.join(directory, "standalone-mobile.png"),
    })

  // 2. 打开手机左栏，检查独立挂载的抽屉也避开安全区。
  await toggle.click()
  const sidebar = page.getByRole("dialog", { name: "Sidebar" })
  const newConversation = sidebar.getByRole("link", {
    name: "新对话",
    exact: true,
  })
  const settings = sidebar.getByRole("link", { name: "设置", exact: true })
  await expect(newConversation).toBeVisible()
  expect((await newConversation.boundingBox())!.y).toBeGreaterThanOrEqual(48)
  const settingsBounds = (await settings.boundingBox())!
  expect(settingsBounds.y + settingsBounds.height).toBeLessThanOrEqual(812)
  if (directory)
    await page.screenshot({
      animations: "disabled",
      path: path.join(directory, "standalone-mobile-sidebar.png"),
    })
})
