import { mkdir, readFile } from "node:fs/promises"
import { hostname } from "node:os"
import path from "node:path"
import type { Locator } from "@playwright/test"
import {
  expect,
  getComposer,
  getMessages,
  startConversation,
  test,
} from "./fixture"

for (const health of ["available", "unreachable"] as const) {
  test(`same-origin Runtime shows token entry when health is ${health}`, async ({
    page,
    fixture,
  }) => {
    if (health === "unreachable")
      await page.route("**/api/v1/healthz", (route) => route.abort())
    await page.goto(fixture.state.url + "/web/v1/")
    await expect(
      page.getByRole("heading", { name: "输入 Token" })
    ).toBeVisible()
    await expect(page.getByLabel("Token", { exact: true })).toBeVisible()
  })
}

test("connecting_title_omits_server_address", async ({ page, fixture }) => {
  // 1. 保持首次握手未完成，页内与浏览器标题只显示连接状态。
  await page.routeWebSocket(/\/api\/v1\/openvaala/, (socket) => {
    socket.onMessage(() => undefined)
  })
  await page.goto(
    fixture.state.url +
      "/web/v1/#token=" +
      encodeURIComponent(fixture.state.token)
  )
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("正在连接…")
  await expect(page).toHaveTitle("正在连接… OpenVaala")
})

test(
  "open_token_link_saves_token_and_shows_empty_list",
  { tag: "@p0" },
  async ({ page, fixture }) => {
    // 1. 打开带 #token= 的地址：连上后进入新对话页，地址里不再有 #。
    await fixture.openApp(page)
    await expect(page).not.toHaveURL(/#/)
    // 2. token 写进了 localStorage。
    await expect
      .poll(async () =>
        JSON.parse(
          (await page.evaluate(() =>
            localStorage.getItem("openvaala.servers")
          )) ?? "[]"
        )
      )
      .toContainEqual(expect.objectContaining({ token: fixture.state.token }))
    // 3. 还没有对话时列表显示空状态。
    await expect(page.getByText("还没有对话")).toBeVisible()
  }
)

test("internal navigation supports pointer and keyboard without a hover URL", async ({
  page,
  context,
  fixture,
}) => {
  await fixture.openApp(page)
  const home = page.url()
  const destination = home + "/settings/general"
  const settings = page.getByRole("link", { name: "设置", exact: true })
  await settings.hover()
  expect(await settings.evaluate((el) => el.tagName)).toBe("BUTTON")
  await expect(settings).not.toHaveAttribute("href")
  await expect(page.locator("a[href]:hover")).toHaveCount(0)
  for (const openTab of [
    () => settings.click({ modifiers: ["Control"] }),
    () => settings.click({ modifiers: ["Meta"] }),
    () => settings.click({ button: "middle" }),
  ]) {
    const [tab] = await Promise.all([
      context.waitForEvent("page"),
      openTab(),
    ])
    await expect(tab).toHaveURL(destination)
    await expect(page).toHaveURL(home)
    await tab.close()
  }
  for (const key of ["Enter", "Space", "click"]) {
    if (key === "click") await settings.click()
    else await settings.press(key)
    await expect(page).toHaveURL(destination)
    await page.goBack()
    await expect(page).toHaveURL(home)
  }
})

for (const transport of ["relay", "direct"] as const) {
  test(`reopen a conversation after switching servers over ${transport}`, async ({
    page,
    fixture,
  }) => {
    await fixture.withWorldRuntime(
      async (world) => {
        // 1. 在已保存另一台服务器的浏览器里打开对话，等待本轮完成。
        const errors: string[] = []
        page.on("pageerror", (error) => errors.push(error.message))
        page.on("console", (message) => {
          if (message.type() === "error") errors.push(message.text())
        })
        await page.addInitScript(
          (entry) => {
            localStorage.setItem("openvaala.servers", JSON.stringify([entry]))
            document.addEventListener("animationstart", (event) => {
              if (
                event.target instanceof HTMLElement &&
                event.target.closest(
                  '[data-server-connection-header] [role="link"]'
                )
              )
                document.documentElement.dataset.serverNameAnimated =
                  event.target.textContent ?? ""
            })
          },
          { url: fixture.state.url, token: fixture.state.token, name: "另一台" }
        )
        await page.goto(
          transport === "relay"
            ? world.link
            : world.url + "/web/v1/#token=" + world.token
        )
        const title = "切换前的对话"
        const reply = "切换后应能读到的回复"
        await fixture.replies({ text: reply })
        await startConversation(page, title)
        const row = page.getByRole("link", { name: title, exact: true })
        await expect(row).toHaveAccessibleDescription(/已完成/)

        // 2. 从侧栏切走再切回，重新打开原来的对话并读取已保存的回复。
        const header = page.locator("[data-server-connection-header]:visible")
        const serverName = header.getByRole("link")
        const statusDot = header.getByRole("img", { name: "已连接" })
        const dotBefore = await statusDot.boundingBox()
        const nameAnimation = () =>
          page.locator("html").getAttribute("data-server-name-animated")
        expect(await nameAnimation()).toBeNull()
        await header.getByRole("button", { name: /已连接/ }).click()
        await page.getByRole("menuitemradio", { name: /另一台/ }).click()
        await expect(serverName).toHaveText("另一台")
        await expect.poll(nameAnimation).toBe("另一台")
        expect(await statusDot.boundingBox()).toEqual(dotBefore)
        await page.emulateMedia({ reducedMotion: "reduce" })
        await header.getByRole("button", { name: /另一台 已连接/ }).click()
        await page.getByRole("menuitemradio", { name: /studio/ }).click()
        await expect(serverName).toHaveText(/studio/)
        await row.click()
        await expect(
          getMessages(page).getByText(reply, { exact: true })
        ).toBeVisible()
        expect(await nameAnimation()).toBe("另一台")
        expect(errors).toEqual([])
      },
      { joinDomain: false }
    )
  })
}

test("World relay transfers compressed history and a multi-chunk attachment to Go", async ({
  page,
  fixture,
}) => {
  await fixture.withWorldRuntime(
    async (world) => {
      // 1. 从真实 relay 打开工作区，写入超过压缩阈值的回复。
      const receivedFrames: number[] = []
      const sentFrames: number[] = []
      page.on("websocket", (socket) => {
        if (!new URL(socket.url()).pathname.endsWith("/world/v1/relay/dial"))
          return
        socket.on("framereceived", ({ payload }) =>
          receivedFrames.push(Buffer.byteLength(payload))
        )
        socket.on("framesent", ({ payload }) =>
          sentFrames.push(Buffer.byteLength(payload))
        )
      })
      await page.goto(world.link)
      const title = "经中继读取压缩历史"
      const end = "压缩历史页最后一行"
      const reply =
        "A narrow connection can carry this repeated history. ".repeat(550) +
        end
      expect(Buffer.byteLength(reply)).toBeGreaterThan(16 * 1024)
      await fixture.replies({ text: reply })
      await startConversation(page, title)
      const row = page.getByRole("link", { name: title, exact: true })
      await expect(row).toHaveAccessibleDescription(/已完成/)

      // 2. 刷新后从 serve 重新读取历史；未压缩的回复不能装进任何返回帧。
      receivedFrames.length = 0
      await page.reload()
      await expect(
        getMessages(page).getByText(end, { exact: false })
      ).toBeVisible()
      expect(receivedFrames.length).toBeGreaterThan(0)
      expect(Math.max(...receivedFrames)).toBeLessThan(Buffer.byteLength(reply))

      // 3. 从浏览器上传 1 MiB 以上的附件，打开已提交的文件卡片以核对 Go 落盘内容。
      const file = Buffer.alloc(1024 * 1024 + 4096, "openvaala-world\n")
      const fileName = "world-chunks.txt"
      sentFrames.length = 0
      await page
        .locator("input[type=file]")
        .setInputFiles({ name: fileName, mimeType: "text/plain", buffer: file })
      await getComposer(page).fill("用分片上传文件")
      await page.getByRole("button", { name: "发送", exact: true }).click()
      const card = getMessages(page).getByText(fileName, { exact: true })
      await expect(card).toBeVisible()
      await card.hover()
      const tooltip = page.locator('[data-slot="tooltip-content"]:visible')
      await expect(tooltip).toContainText("/attachments/")
      expect(await readFile((await tooltip.innerText()).trim())).toEqual(file)
      expect(sentFrames.length).toBeGreaterThanOrEqual(4)
      expect(Math.max(...sentFrames)).toBeLessThan(512 * 1024)
    },
    { joinDomain: false }
  )
})

for (const scenario of ["standalone", "joined", "remote"] as const) {
  test(`server switcher shows name and address for ${scenario}`, async ({
    page,
    fixture,
  }) => {
    const directory = process.env.SIDEBAR_NAME_SHOTS
    async function check(name: string, address: string, nodeAddr?: string) {
      const conversation = "侧栏对齐验证"
      await startConversation(page, conversation)
      for (const width of [1280, 390]) {
        await page.setViewportSize({ width, height: 844 })
        if (width === 390)
          await page.getByRole("button", { name: "切换侧栏" }).click()
        const header = page.locator("[data-server-connection-header]:visible")
        const serverName = header.getByRole("link")
        await expect(serverName).toHaveText(name)
        const trigger = header.getByRole("button", { name: name + " 已连接" })
        const sidebar = page.locator('[data-sidebar="sidebar"]:visible')
        const serverRow = header.locator(":scope > div")
        const newConversation = sidebar.getByRole("link", { name: "新对话" })
        const contacts = sidebar.getByRole("link", { name: "联系人" })
        const searchButton = sidebar.getByRole("button", { name: "搜索对话" })
        const search = page.getByRole("dialog", { name: "搜索对话" }).getByRole("textbox", { name: "搜索对话" })
        const conversationRow = sidebar.getByRole("link", { name: conversation })
        const settings = sidebar.getByRole("link", { name: "设置" })
        async function expectX(element: Locator, x: number) {
          await expect(element).toBeVisible()
          const origin = (await sidebar.boundingBox())!.x
          expect(
            Math.abs((await element.boundingBox())!.x - origin - x)
          ).toBeLessThanOrEqual(0.5)
        }
        async function capture(state: string) {
          if (!directory) return
          await mkdir(directory, { recursive: true })
          await page.screenshot({
            path: path.join(
              directory,
              scenario + "-" + width + "-" + state + ".png"
            ),
            animations: "disabled",
          })
        }
        await expect
          .poll(async () => {
            const icon = await trigger.boundingBox()
            const label = await serverName.boundingBox()
            return !!icon && !!label && icon.x + icon.width <= label.x + 0.5
          })
          .toBe(true)
        await page.mouse.move(width - 1, 0)
        await capture("closed")
        const defaultBackground = await serverRow.evaluate(
          (element) => getComputedStyle(element).backgroundColor
        )
        const text = serverName.getByText(name, { exact: true })
        await expectX(text, 40)
        await serverName.hover()
        await expect(serverRow).not.toHaveCSS(
          "background-color",
          defaultBackground
        )
        await expectX(text, 40)
        await expect(serverName).toHaveCSS(
          "background-color",
          "rgba(0, 0, 0, 0)"
        )
        await trigger.hover()
        await expect(serverRow).not.toHaveCSS(
          "background-color",
          defaultBackground
        )
        await expect(trigger).toHaveCSS(
          "background-color",
          "rgba(0, 0, 0, 0)"
        )
        for (const frame of [
          serverRow,
          newConversation,
          conversationRow,
          settings,
        ])
          await expectX(frame, 8)
        for (const content of [
          trigger.locator("svg").first(),
          newConversation.locator("svg"),
          settings.locator("svg"),
        ])
          await expectX(content, 16)
        await expectX(newConversation.getByText("新对话", { exact: true }), 40)
        await expectX(sidebar.getByRole("heading", { name: "对话", exact: true }), 40)
        const groupToggle = sidebar
          .getByRole("listitem")
          .filter({ has: page.getByRole("link", { name: conversation, exact: true }) })
          .getByRole("button", { expanded: true })
        const groupName = (await groupToggle.getAttribute("aria-label"))!
        await expectX(groupToggle.getByText(groupName, { exact: true }), 40)
        await expectX(conversationRow.getByText(conversation, { exact: true }), 40)
        await expectX(settings.getByText("设置", { exact: true }), 40)
        if (await contacts.count()) {
          await expectX(contacts, 8)
          await expectX(contacts.locator("svg"), 16)
          await expectX(contacts.getByText("联系人", { exact: true }), 40)
        }
        await searchButton.click()
        await expect(search).toBeFocused()
        await search.press("Escape")
        await expect(search).toBeHidden()
        await trigger.click()
        const row = page.getByRole("menuitemradio", {
          name: [name, nodeAddr, address].filter(Boolean).join(" "),
          exact: true,
        })
        await expect(row).toBeChecked()
        const title = row.getByText(name, { exact: true })
        const subtitle = row.getByText(address, { exact: true })
        await expect(title).toBeVisible()
        await expect(subtitle).toHaveCSS("text-overflow", "ellipsis")
        expect((await subtitle.boundingBox())!.y).toBeGreaterThan(
          (await title.boundingBox())!.y
        )
        await capture("open")
        await page.mouse.click(16, 500)
        await expect(row).toBeHidden()
        await trigger.press("ArrowDown")
        await expect(row).toBeFocused()
        await page.keyboard.press("ArrowDown")
        await expect(
          page.getByRole("menuitem", { name: "管理服务器…" })
        ).toBeFocused()
        await page.keyboard.press("Escape")
        await expect(trigger).toBeFocused()
        if (scenario === "standalone" && width === 390) {
          await trigger.click()
          await page.getByRole("menuitem", { name: "管理服务器…" }).click()
          const overlay = page.locator('[data-slot="sheet-overlay"]')
          const sidebar = page.locator('[data-sidebar="sidebar"][data-mobile]')
          for (const title of ["管理服务器", "添加服务器"]) {
            await expect(
              page.getByRole("dialog", { name: title })
            ).toBeVisible()
            await expect(overlay).toHaveCSS("backdrop-filter", /blur\(/)
            const layer = await overlay.evaluate((e) =>
              Number(getComputedStyle(e).zIndex)
            )
            expect(
              await sidebar.evaluate((e) => Number(getComputedStyle(e).zIndex))
            ).toBeLessThan(layer)
            if (title === "管理服务器") {
              await page.getByRole("button", { name: "添加服务器" }).click()
            } else {
              const form = page.getByRole("dialog", { name: title })
              await expect(
                form.getByLabel("地址", { exact: true })
              ).toHaveAttribute(
                "placeholder",
                "粘贴远程访问链接，或 ws://host:8790"
              )
              await expect(
                form.getByLabel("Token", { exact: true })
              ).toBeHidden()
              const testButton = page.getByRole("button", {
                name: "测试",
                exact: true,
              })
              const save = page.getByRole("button", { name: "保存并切换" })
              await expect(testButton).toBeDisabled()
              const testBounds = (await testButton.boundingBox())!
              const saveBounds = (await save.boundingBox())!
              expect(testBounds.y).toBeCloseTo(saveBounds.y, 0)
              expect(testBounds.x + testBounds.width).toBeLessThan(saveBounds.x)
            }
          }
          await page.keyboard.press("Escape")
        }
      }
    }
    if (scenario === "standalone") {
      await fixture.openApp(page)
      await check(hostname(), new URL(fixture.state.url).host)
    } else {
      await fixture.withWorldRuntime(
        async (world) => {
          await page.goto(
            scenario === "remote"
              ? world.link
              : world.url + "/web/v1/#token=" + world.token
          )
          await expect(page).toHaveURL(/\/s\/[^/#]+$/)
          await check(
            "studio",
            scenario === "remote"
              ? new URL(world.relay).host
              : new URL(world.url).host,
            scenario === "joined" ? "bob@partner.test" : undefined
          )
          if (scenario === "remote") {
            await page.goto(new URL(world.link).origin)
            await page.getByRole("button", { name: "使用地址连接" }).click()
            const form = page.getByRole("dialog")
            const host = new URL(fixture.state.url).host
            await form.getByLabel("名称").fill(host)
            await form
              .getByLabel("地址", { exact: true })
              .fill(fixture.state.url)
            await form
              .getByLabel("Token", { exact: true })
              .fill(fixture.state.token)
            await form
              .getByRole("button", { name: "保存", exact: true })
              .click()
            const savedRow = form
              .getByRole("button", { name: host, exact: true })
              .locator("..")
            await savedRow.getByRole("button", { name: "编辑" }).click()
            await expect(form.getByLabel("Token", { exact: true })).toHaveValue(
              fixture.state.token
            )
            await form
              .getByRole("button", { name: "返回", exact: true })
              .click()
            await form
              .getByRole("button", { name: "关闭", exact: true })
              .click()
            await expect(
              page.getByRole("button", { name: host, exact: true })
            ).toBeVisible()
            await expect(
              page.getByRole("button", {
                name: "studio " + new URL(world.relay).host,
                exact: true,
              })
            ).toBeVisible()
          }
        },
        {
          nodeName: "bob",
          domainName: "partner.test",
          joinDomain: scenario === "joined",
        }
      )
    }
  })
}

for (const hosted of [false, true, "retry"] as const)
  test(`interface mode is available only in the OpenVaala host: ${hosted}`, async ({
    page,
    fixture,
  }) => {
    // 1. 让测试宿主记录代理入口并替页面连接真实测试服务器。
    const requests: string[] = []
    const calls: unknown[][] = []
    if (hosted) {
      await page.exposeFunction("recordHostCall", (...args: unknown[]) =>
        calls.push(args)
      )
      await page.exposeFunction("recordSocket", (url: string) =>
        requests.push(url)
      )
      await page.addInitScript(
        ({ url, token,retry }) => {
          Reflect.deleteProperty(URL,"parse")
          const listeners = new Map<string, (data: unknown) => void>()
          const state = {
            platform: "desktop",
            uiMode: "webview",
            language: "zh-CN",
            theme: "dark",
            linkOpenBehavior: "workspace",
            activeServerId: "local",
            servers: [
              {
                id: "local",
                name: "MyGo host",
                url: "ws://127.0.0.1/api/v1/openvaala",
                proxyBase: url + "/_app/key/local",
                isLocal: true,
              },
            ],
          }
          const host = window as Window &
            typeof globalThis & {
              recordSocket: (url: string) => void
              recordHostCall: (...args: unknown[]) => void
            }
          Object.assign(window, {
            mygo: {
              on(name: string, handler: (data: unknown) => void) {
                listeners.set(name, handler)
                return () => listeners.delete(name)
              },
              async call(name: string, ...args: unknown[]) {
                host.recordHostCall(name, ...args)
                if (name === "openvaalaApp.GetBootstrap") return state
              },
            },
            WebSocket: class extends WebSocket {
              constructor(address: string) {
                super(
                  url.replace(/^http/, "ws") +
                    "/api/v1/openvaala?token=" +
                    encodeURIComponent(token)
                )
                host.recordSocket(address)
              }
            },
          })
          if(retry){
            const observer = new MutationObserver(()=>{
              if(!document.head)return
              observer.disconnect()
              const meta=document.createElement("meta")
              meta.name="openvaala-app-host"
              meta.content="1"
              document.head.append(meta)
            })
            observer.observe(document,{childList:true,subtree:true})
            const runtime=Reflect.get(window,"mygo")
            Reflect.deleteProperty(window,"mygo")
            window.addEventListener("install-bridge",()=>Object.assign(window,{mygo:runtime}))
          }
          window.addEventListener("change-proxy", () =>
            listeners.get("openvaala:app-state")?.({
              ...state,
              servers: [
                {
                  ...state.servers[0],
                  proxyBase: "http://127.0.0.1:12345/_app/new/local",
                },
              ],
            })
          )
        },
        { url: fixture.state.url, token: fixture.state.token,retry:hosted==="retry" }
      )
      await page.goto(fixture.state.url + "/web/v1/")
      if(hosted==="retry"){
        await expect(page.getByRole("heading",{name:"无法连接应用宿主"})).toBeVisible()
        await expect(page.getByLabel("Token",{exact:true})).toHaveCount(0)
        expect(requests).toEqual([])
        await page.evaluate(()=>window.dispatchEvent(new Event("install-bridge")))
        await page.getByRole("button",{name:"重试"}).click()
      }
      await expect(page).toHaveURL(/\/web\/v1\/s\/local$/)
    } else await fixture.openApp(page)
    // 2. 独立浏览器不展示该项，宿主切换模式只发一次偏好变更。
    await page.getByRole("link", { name: "设置", exact: true }).click()
    await expect(page.locator("#link-open-behavior")).toBeVisible()
    const mode = page.locator("#app-ui-mode")
    if (!hosted) {
      await expect(mode).toHaveCount(0)
      return
    }
    await expect(mode).toHaveText("WebView")
    await expect(page.locator("#link-open-behavior")).toHaveText("工作区浏览器")
    await expect(page.locator("html")).toHaveClass(/dark/)
    expect(requests[0]).toBe(
      fixture.state.url.replace(/^http/, "ws") +
        "/_app/key/local/api/v1/openvaala"
    )
    expect(
      await page.evaluate(() => localStorage.getItem("openvaala.servers"))
    ).toBeNull()
    await mode.click()
    await page.getByRole("menuitemradio", { name: "原生" }).click()
    await expect
      .poll(() => calls)
      .toContainEqual(["openvaalaApp.SetPreference", { uiMode: "native" }])
    await page.evaluate(() => window.dispatchEvent(new Event("change-proxy")))
    await expect
      .poll(() => requests.at(-1))
      .toBe("ws://127.0.0.1:12345/_app/new/local/api/v1/openvaala")
    await expect(mode).toBeVisible()
  })
