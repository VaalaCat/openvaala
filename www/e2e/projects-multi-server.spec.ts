import { mkdir, writeFile } from "node:fs/promises"
import path from "node:path"
import {
  type Locator,
  type Page,
  type WebSocket,
  type WebSocketRoute,
} from "@playwright/test"
import type { ListConversationsResult } from "../src/lib/api/protocol.gen"
import {
  chooseExternalModel,
  expect,
  getComposer,
  getMessages,
  getNewConversationLink,
  startConversationAtCurrentLocation,
  test,
} from "./fixture"

const settings = (page: Page) =>
  page.getByRole("button", { name: "对话显示设置" })
const project = (page: Page, name: string) =>
  page.getByRole("button", { name, exact: true })

async function expectConversationTitle(
  row: Locator,
  title: string,
  tone: "foreground" | "foreground-supporting"
) {
  const label = row.getByText(title, { exact: true })
  await expect(label).toHaveCSS("font-weight", "400")
  const color = await label.evaluate((element, tone) => {
    const probe = document.createElement("span")
    probe.style.color = `var(--${tone})`
    element.append(probe)
    const color = getComputedStyle(probe).color
    probe.remove()
    return color
  }, tone)
  await expect(label).toHaveCSS("color", color)
}

async function createInDirectory(page: Page, directory: string, text: string) {
  const input = page.getByRole("combobox", { name: "工作目录" })
  await input.fill(directory)
  await input.press("Escape")
  await startConversationAtCurrentLocation(page, text)
  await expect(getMessages(page).getByText("ok", { exact: true })).toBeVisible()
  await expect(
    page.getByRole("button", { name: "中断", exact: true })
  ).toHaveCount(0)
}

// 直接读文字的 Range，不拿外层 flex 容器的位置代替省略号或路径文字。
async function measureProjectPathGaps(projects: Locator) {
  await projects
    .page()
    .evaluate(() => document.fonts.ready.then(() => undefined))
  return projects.locator("[data-project-parent]").evaluateAll((paths) =>
    paths.map((parent) => {
      const machine = parent.previousElementSibling!
      const path = parent.querySelector("bdi")!
      const range = document.createRange()
      range.selectNodeContents(path)
      const pathStart = range.getBoundingClientRect().left
      range.selectNodeContents(machine)
      const machineRight = range.getBoundingClientRect().right
      return {
        name: parent.closest("button")?.getAttribute("aria-label"),
        gap: pathStart - machineRight,
        clipped: path.textContent!.startsWith("…"),
      }
    })
  )
}

test("sidebar menus and search keep the same anchors as the other controls", async ({
  page,
  fixture,
}) => {
  const conversationTitle = "侧栏菜单与搜索排版"
  const directory = path.join(
    fixture.state.workspaceDirectory,
    "nested",
    "parent",
    "layout-grid"
  )
  await mkdir(directory, { recursive: true })
  await fixture.openApp(page)
  await createInDirectory(page, directory, conversationTitle)
  await getNewConversationLink(page).click()
  const heading = project(page, "layout-grid")
  const row = heading
    .locator("../..")
    .getByRole("link", { name: conversationTitle, exact: true })
  const shots = process.env.SIDEBAR_LAYOUT_SHOTS
  if (shots) await mkdir(shots, { recursive: true })
  async function capture(name: string) {
    if (shots)
      await page.screenshot({
        path: path.join(shots, name + ".png"),
        animations: "disabled",
      })
  }
  const menuLayouts = []
  for (const [label, trigger, item] of [
    ["settings", settings(page), settings(page)],
    [
      "conversation",
      heading.locator("../..").getByRole("button", { name: /的更多操作$/ }),
      row,
    ],
    [
      "project",
      page.getByRole("button", { name: "「layout-grid」的项目操作" }),
      heading,
    ],
  ] as const) {
    await trigger.hover()
    const triggerBox = await trigger.boundingBox()
    const itemBox = await item.boundingBox()
    await trigger.click()
    const menu = page.getByRole("menu")
    await expect(menu).toBeVisible()
    const popup = await menu.evaluate((element) => {
      const rect = element.parentElement!.getBoundingClientRect()
      const css = getComputedStyle(element)
      return {
        left: rect.left,
        right: rect.right,
        side: element.getAttribute("data-side"),
        animation: css.animationName,
        slideX: css.getPropertyValue("--tw-enter-translate-x"),
        slideY: css.getPropertyValue("--tw-enter-translate-y"),
      }
    })
    menuLayouts.push({
      label,
      triggerBox,
      itemBox,
      triggerOpened: await trigger.boundingBox(),
      itemOpened: await item.boundingBox(),
      popup,
    })
    if (label === "conversation") await capture("conversation-open-menu")
    await page.keyboard.press("Escape")
    await expect(menu).toBeHidden()
  }
  await page.mouse.move(600, 400)
  const parentPath = heading.locator("[data-project-parent] bdi")
  await expect.soft(parentPath).toHaveText(/^…\/(?:[^/]+\/)*parent$/)
  await capture("project-path-segments")
  const modelTrigger = page.getByLabel("模型", { exact: true })
  await modelTrigger.click()
  const modelSearch = page.getByLabel("搜索模型", { exact: true })
  const modelPanel = page
    .locator('[data-slot="combobox-content"]')
    .filter({ has: modelSearch })
  const modelOption = modelPanel
    .getByRole("option", { name: /^default/ })
    .getByText("default", { exact: true })
  await expect(modelOption).toBeVisible()
  await modelPanel.evaluate((element) =>
    Promise.all(element.getAnimations().map((animation) => animation.finished))
  )
  const modelInset = await measure(
    modelSearch,
    '[data-slot="combobox-content"]'
  )
  const modelResultInset =
    (await modelOption.boundingBox())!.x - (await modelPanel.boundingBox())!.x
  await capture("model-search-panel")
  await page.keyboard.press("Escape")
  await expect(modelPanel).toBeHidden()
  const searchButton = page.getByRole("button", {
    name: "搜索对话",
    exact: true,
  })
  await searchButton.click()
  const searchPanel = page.getByRole("dialog", { name: "搜索对话" })
  const search = searchPanel.getByRole("textbox")
  await search.fill(conversationTitle)
  const result = searchPanel
    .getByRole("link", { name: conversationTitle, exact: true })
    .getByText(conversationTitle, { exact: true })
  await expect(result).toBeVisible()
  await searchPanel.evaluate((element) =>
    Promise.all(element.getAnimations().map((animation) => animation.finished))
  )
  function measure(field: Locator, frame: string) {
    return field.evaluate((element, frame) => {
      const panel = element.closest(frame)!
      const bounds = element.getBoundingClientRect()
      const outer = panel.getBoundingClientRect()
      const field = element
        .closest('[data-slot="input-group"]')!
        .getBoundingClientRect()
      const css = getComputedStyle(element)
      const lineHeight = parseFloat(css.lineHeight)
      const left =
        bounds.left +
        parseFloat(css.paddingLeft) +
        parseFloat(css.borderLeftWidth)
      const top = bounds.top + (bounds.height - lineHeight) / 2
      return {
        fieldLeft: field.left - outer.left,
        fieldRight: outer.right - field.right,
        fieldTop: field.top - outer.top,
        textLeft: left - outer.left,
        textTop: top - outer.top,
      }
    }, frame)
  }
  const searchInset = await measure(search, '[data-slot="popover-content"]')
  const searchResultInset =
    (await result.boundingBox())!.x - (await searchPanel.boundingBox())!.x
  if (shots)
    console.log(
      JSON.stringify(
        {
          menuLayouts,
          modelInset,
          searchInset,
          modelResultInset,
          searchResultInset,
        },
        null,
        2
      )
    )
  await capture("sidebar-search-panel")
  for (const menu of menuLayouts) {
    expect.soft(menu.triggerOpened, menu.label).toEqual(menu.triggerBox)
    expect.soft(menu.itemOpened, menu.label).toEqual(menu.itemBox)
    expect
      .soft(menu.popup.right, menu.label)
      .toBe(menu.triggerBox!.x + menu.triggerBox!.width)
    expect.soft(menu.popup.side, menu.label).toBe(menuLayouts[0].popup.side)
    expect
      .soft(menu.popup.animation, menu.label)
      .toBe(menuLayouts[0].popup.animation)
    expect.soft(menu.popup.slideX, menu.label).toBe(menuLayouts[0].popup.slideX)
    expect.soft(menu.popup.slideY, menu.label).toBe(menuLayouts[0].popup.slideY)
  }
  expect.soft(searchInset).toEqual(modelInset)
  expect.soft(searchResultInset).toBe(modelResultInset + 24)
})

test("sidebar shows the external Agent brand unless a higher-priority status is present", async ({
  page,
  fixture,
}) => {
  const gate = fixture.createCommandGate("sidebar-agent-icon")
  const promptGate = path.join(
    fixture.state.workspaceDirectory,
    ".gate-sidebar-agent-icon"
  )
  const nativeTitle = "图标验证 原生对话"
  const externalTitle = "图标验证 外部对话"
  const worldTitle = "图标验证 World 对话"
  await page.routeWebSocket(/\/api\/v1\/openvaala/, (socket) => {
    const server = socket.connectToServer()
    const listIDs = new Set<number>()
    socket.onMessage((frame) => {
      const request = JSON.parse(String(frame))
      if (request.method === "conversation/list") listIDs.add(request.id)
      server.send(frame)
    })
    server.onMessage((frame) => {
      const message = JSON.parse(String(frame))
      if (!listIDs.delete(message.id) || !message.result)
        return socket.send(frame)
      const list: ListConversationsResult = message.result
      // 用同一个真实外部 Agent 的根 Session 验证 World 状态优先于品牌图标。
      const external = list.conversations.find(
        ({ conversation }) => conversation.title === externalTitle
      )
      if (external)
        list.conversations.push({
          ...external,
          conversation: {
            ...external.conversation,
            id: "sidebar-world-preview",
            source: "world",
            title: worldTitle,
          },
        })
      socket.send(JSON.stringify(message))
    })
  })
  await fixture.withExternalAgent(["-prompt-gate=" + promptGate], async () => {
    try {
      // 1. 在项目视图核对原生空位、外部波纹和 World 信封。
      const directory = path.join(
        fixture.state.workspaceDirectory,
        "agent-icons"
      )
      await mkdir(directory, { recursive: true })
      await fixture.openApp(page)
      await createInDirectory(page, directory, nativeTitle)
      await getNewConversationLink(page).click()
      const input = page.getByRole("combobox", { name: "工作目录" })
      await input.fill(directory)
      await input.press("Escape")
      await chooseExternalModel(page)
      await startConversationAtCurrentLocation(page, externalTitle)
      const sidebar = page.locator('[data-sidebar="sidebar"]:visible')
      const row = (name: string) =>
        sidebar.getByRole("link", { name, exact: true })
      const brand = (link: Locator) =>
        link.getByRole("img", { name: "codex-acp", exact: true })
      const ripple = row(externalTitle).getByRole("img", {
        name: "运行中",
        exact: true,
      })
      await expect(row(nativeTitle)).toBeVisible()
      await expect(row(nativeTitle).getByRole("img")).toHaveCount(0)
      await expect(ripple.locator('[data-slot="status-ripple"]')).toBeVisible()
      await expect(brand(row(externalTitle))).toHaveCount(0)
      await expect(row(worldTitle).getByRole("img")).toBeVisible()
      await expect(brand(row(worldTitle))).toHaveCount(0)
      await gate.release()
      await expect(brand(row(externalTitle))).toBeVisible()
      await expect(brand(row(externalTitle)).locator("span")).toHaveCSS(
        "mask-image",
        /codex|data:image/
      )

      // 2. 时间视图与搜索都读同一根 Session，使用同一个品牌图标。
      await settings(page).click()
      await page.getByRole("menuitemradio", { name: "按时间" }).click()
      await expect(brand(row(externalTitle))).toBeVisible()
      await expect(row(nativeTitle).getByRole("img")).toHaveCount(0)
      await sidebar
        .getByRole("button", { name: "搜索对话", exact: true })
        .click()
      const search = page.getByRole("dialog", { name: "搜索对话" })
      await search.getByRole("textbox").fill("图标验证")
      const result = (name: string) =>
        search.getByRole("link", { name, exact: true })
      await expect(brand(result(externalTitle))).toBeVisible()
      await expect(result(nativeTitle).getByRole("img")).toHaveCount(0)
      await page.keyboard.press("Escape")

      // 3. 需要验收截图时，再加一条保持运行的对话，不改变已有行状态。
      const shots = process.env.SIDEBAR_AGENT_ICON_SHOTS
      if (shots) {
        await getNewConversationLink(page).click()
        await fixture.replies({ text: "仍在运行", hold: true })
        await startConversationAtCurrentLocation(page, "图标验证 运行中对话")
        await expect(
          row("图标验证 运行中对话").getByRole("img", { name: "运行中" })
        ).toBeVisible()
        await expect(brand(row(externalTitle))).toBeVisible()
        await expect(row(worldTitle).getByRole("img")).toBeVisible()
        for (const colorScheme of ["light", "dark"] as const) {
          await page.emulateMedia({ colorScheme })
          await expect(page.locator("html")).toHaveClass(
            colorScheme === "dark" ? /\bdark\b/ : /^(?!.*\bdark\b).*$/
          )
          await sidebar.screenshot({
            path: path.join(shots, `${colorScheme}.png`),
          })
        }
        await fixture.finishHeldReply()
      }
    } finally {
      await gate.release()
    }
  })
  await gate.cleanup()
})

test("conversation section controls and rows follow the sidebar grid", async ({
  page,
  fixture,
}) => {
  // 1. 用时间视图同时展示区段头、分组小标题和多条对话。
  const directory = path.join(fixture.state.workspaceDirectory, "header-grid")
  await mkdir(directory, { recursive: true })
  await fixture.openApp(page)
  const titles = ["侧栏网格 第一条", "侧栏网格 第二条", "侧栏网格 第三条"]
  for (const title of titles) {
    await createInDirectory(page, directory, title)
    await getNewConversationLink(page).click()
  }
  await settings(page).click()
  await page.getByRole("menuitemradio", { name: "按时间" }).click()
  await page.mouse.move(600, 400)
  const sidebar = page.locator('[data-sidebar="sidebar"]:visible')
  const row = sidebar.getByRole("link", { name: titles[0], exact: true })
  await expect(row).toBeVisible()
  await page.evaluate(() => document.fonts.ready)

  // 2. 记录点击框和文字线，按需留存对比截图。
  const dimensions = await sidebar.evaluate((element) => {
    function box(selector: string) {
      const { x, y, width, height } = element
        .querySelector(selector)!
        .getBoundingClientRect()
      return { x, y, width, height }
    }
    function textBox(selector: string) {
      const range = document.createRange()
      range.selectNodeContents(element.querySelector(selector)!)
      return range.getBoundingClientRect()
    }
    return {
      search: box('button[aria-label="搜索对话"]'),
      filter: box('button[aria-label="对话显示设置"]'),
      indicator: box('[data-slot="conversation-display-indicator"]'),
      heading: box(".conversation-list-section-heading"),
      label: box(".conversation-list-section-heading h2"),
      group: box("h3"),
      groupTextLeft: textBox("h3").left,
      title: box(".conversation-list-title"),
      row: box(".conversation-list-row"),
      actions: box(".conversation-list-action"),
      timeRight: textBox(".conversation-list-time").right,
    }
  })
  const shots = process.env.SIDEBAR_HEADER_GRID_SHOTS
  if (shots) {
    console.log(JSON.stringify(dimensions))
    await mkdir(shots, { recursive: true })
    const phase = process.env.SIDEBAR_HEADER_GRID_PHASE ?? "after"
    await sidebar.screenshot({ path: path.join(shots, `${phase}-light.png`) })
    if (phase === "after") {
      await page.emulateMedia({ colorScheme: "dark" })
      await expect(page.locator("html")).toHaveClass(/\bdark\b/)
      await sidebar.screenshot({ path: path.join(shots, `${phase}-dark.png`) })
    }
  }

  // 3. 检查共享边缘、行高、居中和角标位置。
  const {
    search,
    filter,
    label,
    heading,
    group,
    title,
    timeRight,
    actions,
    indicator,
  } = dimensions
  expect(filter.x + filter.width).toBe(actions.x + actions.width)
  expect(actions.x + actions.width - 4).toBe(timeRight)
  expect(label.x).toBe(title.x)
  expect(dimensions.groupTextLeft).toBe(label.x)
  expect(filter.x - search.x - search.width).toBe(4)
  for (const rect of [search, filter, actions]) {
    expect([rect.width, rect.height]).toEqual([32, 32])
  }
  for (const rect of [heading, group, dimensions.row])
    expect(rect.height).toBe(32)
  for (const rect of [search, filter, label]) {
    expect(rect.y + rect.height / 2).toBe(heading.y + heading.height / 2)
  }
  expect(group.y).toBe(heading.y + heading.height)
  expect(dimensions.row.y).toBe(group.y + group.height)
  expect([indicator.width, indicator.height]).toEqual([4, 4])
  expect(indicator.y - filter.y).toBe(5)
  expect(filter.x + filter.width - indicator.x - indicator.width).toBe(5)
})

test("sidebar action boxes share a right alignment line", async ({
  browser,
  page: setupPage,
  fixture,
}) => {
  const conversationTitle = "侧栏按钮悬停排版"
  const directory = path.join(fixture.state.workspaceDirectory, "action-grid")
  await mkdir(directory, { recursive: true })
  await fixture.openApp(setupPage)
  await createInDirectory(setupPage, directory, conversationTitle)
  const screenshots = process.env.SIDEBAR_ACTION_SHOTS
  const checks = []

  for (const touch of [false, true]) {
    const context = await browser.newContext({
      viewport: { width: touch ? 390 : 1280, height: 720 },
      locale: "zh-CN",
      deviceScaleFactor: 2,
      hasTouch: touch,
      isMobile: touch,
    })
    try {
      const page = await context.newPage()
      await fixture.openApp(page)
      expect(
        await page.evaluate(() => matchMedia("(pointer: coarse)").matches)
      ).toBe(touch)
      if (touch) {
        await page.getByRole("button", { name: "切换侧栏", exact: true }).tap()
      }
      const sidebar = page.locator('[data-sidebar="sidebar"]:visible')
      const heading = project(page, "action-grid")
      const conversation = heading.locator("../..").getByRole("link", {
        name: conversationTitle,
        exact: true,
      })
      const conversationRow = conversation.locator("xpath=ancestor::li[1]")
      const projectHeader = heading.locator("..").filter({
        has: page.getByRole("button", { name: "「action-grid」的项目操作" }),
      })
      const displaySettings = settings(page)
      const search = sidebar.getByRole("button", { name: "搜索对话" })
      const [
        sidebarBounds,
        headerBounds,
        conversationBounds,
        settingsBounds,
        searchBounds,
      ] = await Promise.all([
        sidebar.boundingBox(),
        projectHeader.boundingBox(),
        conversationRow.boundingBox(),
        displaySettings.boundingBox(),
        search.boundingBox(),
      ])
      const rightX = conversationBounds!.x + conversationBounds!.width
      const rightEdges: Record<string, number> = {
        settings: settingsBounds!.x + settingsBounds!.width,
        search: searchBounds!.x + searchBounds!.width,
      }
      expect.soft(rightEdges.settings).toBe(rightX)
      expect.soft(rightEdges.search).toBe(settingsBounds!.x - 4)
      expect.soft(settingsBounds!.width).toBe(32)
      expect.soft(searchBounds!.width).toBe(32)
      if (!touch) {
        rightEdges.time = await conversationRow
          .locator("time")
          .evaluate((time) => {
            const range = document.createRange()
            range.selectNodeContents(time)
            return range.getBoundingClientRect().right
          })
        expect.soft(rightEdges.time).toBe(rightX - 4)
      }
      for (const {
        name,
        row,
        title,
        action,
        rowHeight,
        verticalInset,
        previousAction,
      } of [
        {
          name: "conversation-more",
          row: conversationRow,
          title: conversation.getByText(conversationTitle, { exact: true }),
          action: conversationRow.getByRole("button", { name: /的更多操作$/ }),
          rowHeight: 32,
          verticalInset: 0,
          previousAction: false,
        },
        {
          name: "project-more",
          row: projectHeader,
          title: heading.getByText("action-grid", { exact: true }),
          action: projectHeader.getByRole("button", {
            name: "「action-grid」的项目操作",
          }),
          rowHeight: 40,
          verticalInset: 4,
          previousAction: false,
        },
        {
          name: "project-plus",
          row: projectHeader,
          title: heading.getByText("action-grid", { exact: true }),
          action: projectHeader.getByRole("link", {
            name: "在「action-grid」新建对话",
          }),
          rowHeight: 40,
          verticalInset: 4,
          previousAction: true,
        },
      ]) {
        await action.hover()
        await expect(action.locator("svg")).toHaveCSS("visibility", "visible")
        if (!touch) {
          await expect
            .poll(() => sidebarIconBackground(action))
            .not.toBe("rgba(0, 0, 0, 0)")
        }
        const [box, bounds, titleBox] = await Promise.all([
          action.boundingBox(),
          row.boundingBox(),
          title.boundingBox(),
        ])
        const actual = {
          width: box!.width,
          height: box!.height,
          top: box!.y - bounds!.y,
          bottom: bounds!.y + bounds!.height - box!.y - box!.height,
          right: bounds!.x + bounds!.width - box!.x - box!.width,
          sidebarRight:
            sidebarBounds!.x + sidebarBounds!.width - box!.x - box!.width,
          rowHeight: bounds!.height,
          titleLeft: titleBox!.x - bounds!.x,
        }
        const right = verticalInset + (previousAction ? 36 : 0)
        rightEdges[name] = box!.x + box!.width
        expect
          .soft(rightEdges[name], name)
          .toBe(rightX - (previousAction ? 36 : 0))
        checks.push({
          name: `${touch ? "touch" : "desktop"}/${name}`,
          actual,
          expected: {
            width: 32,
            height: 32,
            top: verticalInset,
            bottom: verticalInset,
            right,
            sidebarRight: 4 + (previousAction ? 36 : 0) + (touch ? 9 : 8),
            rowHeight,
            titleLeft: 32,
          },
        })
      }
      if (screenshots) console.log(JSON.stringify({ touch, rightEdges }))
      if (screenshots && touch) {
        await mkdir(screenshots, { recursive: true })
        await page.screenshot({
          path: path.join(screenshots, "action-column.png"),
          animations: "disabled",
          clip: {
            x: 0,
            y: Math.floor(headerBounds!.y) - 8,
            width: Math.ceil(sidebarBounds!.width) + 8,
            height:
              conversationBounds!.y +
              conversationBounds!.height -
              Math.floor(headerBounds!.y) +
              16,
          },
        })
      }
    } finally {
      await context.close()
    }
  }
  if (screenshots) console.log(JSON.stringify(checks, null, 2))
  for (const { name, actual, expected } of checks)
    expect.soft(actual, name).toEqual(expected)
})

test("collapsed project shows a running conversation on the background server", async ({
  page,
  context,
  fixture,
}) => {
  const directory = path.join(
    fixture.state.workspaceDirectory,
    "远程运行中的超长项目名称用于检查项目名称折叠时仍然保留运行点"
  )
  await mkdir(directory, { recursive: true })
  await fixture.withWorldRuntime(
    async (node) => {
      const remotePage = await context.newPage()
      await remotePage.goto(node.url + "/web/v1/#token=" + node.token)
      await createInDirectory(remotePage, directory, "项目首条对话")
      await getNewConversationLink(remotePage).click()
      const requests: {
        method: string
        params?: { conversation_id?: string }
      }[] = []
      page.on("websocket", (socket) => {
        if (new URL(socket.url()).host !== new URL(node.url).host) return
        socket.on("framesent", ({ payload }) =>
          requests.push(JSON.parse(String(payload)))
        )
      })
      await fixture.openApp(page)
      const sidebar = page.locator('[data-sidebar="sidebar"]:visible')
      const header = sidebar.locator("[data-server-connection-header]")
      await header.getByRole("button", { name: /已连接/ }).click()
      await page.getByRole("menuitem", { name: "管理服务器…" }).click()
      await page.getByRole("button", { name: "添加服务器" }).click()
      const form = page.getByRole("dialog", { name: "添加服务器" })
      await form.getByLabel("名称", { exact: true }).fill("studio")
      await form.getByLabel("地址", { exact: true }).fill(node.url)
      await form.getByLabel("Token", { exact: true }).fill(node.token)
      await form.getByRole("button", { name: "保存", exact: true }).click()
      await page.keyboard.press("Escape")

      const name = path.basename(directory)
      const heading = project(page, name)
      const indicator = heading.getByRole("img", { name: "运行中" })
      await expect(heading).toHaveAttribute("aria-expanded", "true")
      await heading.click()
      await page.reload()
      await expect(heading).toHaveAttribute("aria-expanded", "false")
      requests.length = 0
      await fixture.replies({ text: "先保持运行", hold: true })
      const input = remotePage.getByRole("combobox", { name: "工作目录" })
      await input.fill(directory)
      await input.press("Escape")
      await startConversationAtCurrentLocation(remotePage, "远程运行对话")
      await expect(
        getMessages(remotePage).getByText("先保持运行")
      ).toBeVisible()
      const conversationID = new URL(remotePage.url()).pathname
        .split("/")
        .at(-1)
      await expect(
        indicator.locator('[data-slot="status-ripple"]')
      ).toBeVisible()
      expect(
        requests.filter(
          ({ method, params }) =>
            method === "conversation/read" &&
            params?.conversation_id === conversationID
        )
      ).toHaveLength(1)

      const label = heading.getByText(name, { exact: true })
      await expect(label).toHaveCSS("text-overflow", "ellipsis")
      expect(
        await label.evaluate((text) => text.scrollWidth > text.clientWidth)
      ).toBe(true)
      const [box, title, dot] = await Promise.all([
        heading.boundingBox(),
        label.boundingBox(),
        indicator.boundingBox(),
      ])
      expect(dot!.x - title!.x - title!.width).toBe(8)
      expect(dot!.y + dot!.height / 2).toBe(title!.y + title!.height / 2)
      // 停在原动画的最大尺寸，保留起始不透明度，直接检查波纹四周是否被裁。
      async function getRippleClips(statusDot: Locator) {
        const ripple = statusDot.locator('[data-slot="status-ripple"]')
        await expect(ripple).toBeVisible()
        return ripple.evaluate((element) => {
          const ring = element as HTMLElement
          ring.style.setProperty("transform", "scale(2.4)", "important")
          ring.style.setProperty("opacity", ".35", "important")
          const bounds = ring.getBoundingClientRect()
          const clippedBy: { element: string; edges: string[] }[] = []
          for (
            let ancestor = ring.parentElement;
            ancestor;
            ancestor = ancestor.parentElement
          ) {
            const style = getComputedStyle(ancestor)
            const clip = ancestor.getBoundingClientRect()
            const edges = [
              ...(style.overflowX !== "visible" && bounds.left < clip.left
                ? ["left"]
                : []),
              ...(style.overflowX !== "visible" && bounds.right > clip.right
                ? ["right"]
                : []),
              ...(style.overflowY !== "visible" && bounds.top < clip.top
                ? ["top"]
                : []),
              ...(style.overflowY !== "visible" && bounds.bottom > clip.bottom
                ? ["bottom"]
                : []),
            ]
            if (edges.length)
              clippedBy.push({
                element: `${ancestor.tagName} ${ancestor.className}`,
                edges,
              })
          }
          return { width: bounds.width, clippedBy }
        })
      }
      const collapsedRipple = await getRippleClips(indicator)
      expect(collapsedRipple.width).toBeCloseTo(19.2)
      expect.soft(collapsedRipple.clippedBy, "折叠组头").toEqual([])

      const selectedRow = remotePage
        .locator(`[data-conversation-id="${conversationID}"]`)
        .getByRole("link", { name: "远程运行对话" })
      await expect(selectedRow).toHaveAttribute("aria-current", "page")
      const rowIndicator = selectedRow.getByRole("img", { name: "运行中" })
      await remotePage.mouse.move(800, 300)
      expect
        .soft((await getRippleClips(rowIndicator)).clippedBy, "选中对话")
        .toEqual([])
      await selectedRow.hover()
      expect
        .soft(
          (await getRippleClips(rowIndicator)).clippedBy,
          "选中且悬停的对话"
        )
        .toEqual([])

      const shots = process.env.PROJECT_RUNNING_SHOTS
      if (shots) {
        await mkdir(shots, { recursive: true })
        const cdp = await context.newCDPSession(page)
        try {
          const { data } = await cdp.send("Page.captureScreenshot", {
            format: "png",
            captureBeyondViewport: true,
            clip: {
              x: 0,
              y: box!.y - 8,
              width: 256,
              height: box!.height + 16,
              scale: 2,
            },
          })
          await writeFile(
            path.join(shots, "collapsed-running-dot.png"),
            Buffer.from(data, "base64")
          )
        } finally {
          await cdp.detach()
        }
      }

      await heading.click()
      await expect(indicator).toHaveCount(0)
      const backgroundRow = sidebar.getByRole("link", { name: "远程运行对话" })
      await backgroundRow.hover()
      expect
        .soft(
          (
            await getRippleClips(
              backgroundRow.getByRole("img", { name: "运行中" })
            )
          ).clippedBy,
          "未选中且悬停的对话"
        )
        .toEqual([])
      await heading.click()
      await expect(indicator).toBeVisible()
      await fixture.finishHeldReply()
      await expect(indicator).toHaveCount(0)
      await expect(
        remotePage.getByRole("button", { name: "中断", exact: true })
      ).toHaveCount(0)

      // 刚才展开项目时已加载这一页；下一轮只用缓存，不再读取同一对话。
      requests.length = 0
      await fixture.replies({ text: "再次保持运行", hold: true })
      await getComposer(remotePage).fill("再次运行")
      await getComposer(remotePage).press("Enter")
      await expect(
        getMessages(remotePage).getByText("再次保持运行")
      ).toBeVisible()
      await expect(indicator).toBeVisible()
      expect(
        requests.filter(({ method }) => method === "conversation/read")
      ).toHaveLength(0)
      await fixture.finishHeldReply()
      await expect(indicator).toHaveCount(0)
      await remotePage.close()
    },
    { joinDomain: false }
  )
})

test("project drag order spans servers, survives refresh, and can be reset", async ({
  page,
  context,
  fixture,
}) => {
  const local = path.join(fixture.state.workspaceDirectory, "reorder-local")
  const remote = path.join(fixture.state.workspaceDirectory, "reorder-remote")
  const fresh = path.join(fixture.state.workspaceDirectory, "reorder-fresh")
  await Promise.all(
    [local, remote, fresh].map((dir) => mkdir(dir, { recursive: true }))
  )
  const screenshots = process.env.PROJECT_DRAG_SHOTS
  async function capture(name: string) {
    if (!screenshots) return
    await mkdir(screenshots, { recursive: true })
    await page.screenshot({
      path: path.join(screenshots, name + ".png"),
      animations: "disabled",
    })
  }
  await fixture.withWorldRuntime(
    async (node) => {
      const remotePage = await context.newPage()
      await remotePage.goto(node.url + "/web/v1/#token=" + node.token)
      await createInDirectory(remotePage, remote, "排序远端对话")
      await remotePage.close()
      await fixture.openApp(page)
      await createInDirectory(page, local, "排序本地对话")
      const sidebar = page.locator('[data-sidebar="sidebar"]:visible')
      const header = sidebar.locator("[data-server-connection-header]")
      await header.getByRole("button", { name: /已连接/ }).click()
      await page.getByRole("menuitem", { name: "管理服务器…" }).click()
      await page.getByRole("button", { name: "添加服务器" }).click()
      const form = page.getByRole("dialog", { name: "添加服务器" })
      await form.getByLabel("名称", { exact: true }).fill("studio")
      await form.getByLabel("地址", { exact: true }).fill(node.url)
      await form.getByLabel("Token", { exact: true }).fill(node.token)
      await form.getByRole("button", { name: "保存", exact: true }).click()
      await page.keyboard.press("Escape")

      const groups = sidebar.locator("[data-project-directory]").filter({
        has: page.getByRole("button", {
          name: /^reorder-(local|remote|fresh)$/,
        }),
      })
      const expectOrder = (...order: string[]) =>
        expect
          .poll(() =>
            groups.evaluateAll((rows) =>
              rows.map((row) => row.getAttribute("data-project-directory"))
            )
          )
          .toEqual(order)
      await expectOrder(local, remote)
      const remoteHeading = project(page, "reorder-remote")
      const localHeading = project(page, "reorder-local")
      const localGroup = groups.filter({ has: localHeading })
      async function expectInsertionInGap() {
        const layout = await localGroup.evaluate((group) => {
          const bounds = group.getBoundingClientRect()
          const previous =
            group.previousElementSibling ??
            document.querySelector(".conversation-list-section-heading")!
          const gapStart = previous.getBoundingClientRect().bottom
          const style = getComputedStyle(group, "::after")
          return {
            gap: bounds.top - gapStart,
            lineCenter:
              bounds.top +
              parseFloat(style.top) +
              parseFloat(style.height) / 2 -
              gapStart,
            left: bounds.left + parseFloat(style.left),
            right: bounds.right - parseFloat(style.right),
          }
        })
        const title = (await localHeading
          .getByText("reorder-local", { exact: true })
          .boundingBox())!
        const more = (await localGroup
          .getByRole("button", { name: "「reorder-local」的项目操作" })
          .boundingBox())!
        expect.soft(layout).toEqual({
          gap: 8,
          lineCenter: 4,
          left: title.x,
          right: more.x + more.width,
        })
      }
      await remoteHeading.hover()
      const from = (await remoteHeading.boundingBox())!
      const to = (await localHeading.boundingBox())!
      await page.mouse.move(from.x + from.width / 2, from.y + from.height / 2)
      await expect(remoteHeading).toHaveCSS("cursor", "pointer")
      await page.mouse.down()
      await page.mouse.move(to.x + to.width / 2, to.y + to.height / 2, {
        steps: 16,
      })
      await expect(localGroup).toHaveAttribute(
        "data-project-insertion",
        "before",
        { timeout: 3000 }
      )
      await expectInsertionInGap()
      expect
        .soft(
          await page.evaluate(({ x, y, width, height }) => {
            return getComputedStyle(
              document.elementFromPoint(x + width / 2, y + height / 2)!
            ).cursor
          }, to)
        )
        .toBe("pointer")
      const placeholder = groups
        .filter({ has: remoteHeading })
        .locator(".project-header")
      await expect.soft(placeholder).toHaveCSS(
        "background-color",
        await placeholder.evaluate((header) => {
          const probe = document.createElement("span")
          probe.style.backgroundColor = "var(--sidebar-accent)"
          header.append(probe)
          const color = getComputedStyle(probe).backgroundColor
          probe.remove()
          return color
        }),
        { timeout: 1000 }
      )
      await capture("project-drag-insertion")
      await page.mouse.up()
      await expectOrder(remote, local)
      const heading = sidebar.getByRole("heading", {
        name: "对话",
        exact: true,
      })
      await heading.hover()
      await expect(heading).toHaveCSS("cursor", "default")
      await expect(remoteHeading).toHaveAttribute("aria-expanded", "true")
      await expect(
        settings(page).locator('[data-slot="conversation-display-indicator"]')
      ).toBeVisible()
      await capture("project-drag-complete")

      await page.reload()
      await expectOrder(remote, local)
      await remoteHeading.click()
      await expect(remoteHeading).toHaveAttribute("aria-expanded", "false")
      await expect(
        sidebar.getByRole("link", { name: "排序远端对话" })
      ).toHaveCount(0)
      await getNewConversationLink(page).click()
      await createInDirectory(page, fresh, "排序新建对话")
      await expectOrder(fresh, remote, local)

      await settings(page).click()
      const reset = page.getByRole("menuitem", { name: "恢复按最近活跃排序" })
      await expect(reset).toBeVisible()
      await expect(
        reset.locator("..").locator("xpath=preceding-sibling::*[1]")
      ).toHaveAttribute("role", "separator")
      expect((await reset.boundingBox())!.y).toBeGreaterThan(
        (await page
          .getByRole("menuitemcheckbox", { name: "studio", exact: true })
          .boundingBox())!.y
      )
      await capture("project-drag-reset-menu")
      await reset.click()
      await expectOrder(fresh, local, remote)
      await expect(
        settings(page).locator('[data-slot="conversation-display-indicator"]')
      ).toHaveCount(0)
      await settings(page).click()
      await expect(reset).toHaveCount(0)
      await page.keyboard.press("Escape")

      // 触屏先划动不会开始拖动；停留后再移动才换位。
      const cdp = await context.newCDPSession(page)
      await cdp.send("Emulation.setTouchEmulationEnabled", { enabled: true })
      await page.setViewportSize({ width: 390, height: 720 })
      await page.getByRole("button", { name: "切换侧栏", exact: true }).click()
      async function centerOf(heading: Locator) {
        const box = (await heading.boundingBox())!
        return { x: box.x + box.width / 2, y: box.y + box.height / 2 }
      }
      async function touchSource() {
        // 短划可以滚动侧栏；每次手势前将来源重新定位，等按钮稳定且能接收指针。
        await remoteHeading.evaluate((button) =>
          button.scrollIntoView({ block: "center", behavior: "instant" })
        )
        await remoteHeading.click({ trial: true })
        return centerOf(remoteHeading)
      }
      await cdp.send("Input.dispatchTouchEvent", {
        type: "touchStart",
        touchPoints: [await touchSource()],
      })
      await cdp.send("Input.dispatchTouchEvent", {
        type: "touchMove",
        touchPoints: [await centerOf(localHeading)],
      })
      await cdp.send("Input.dispatchTouchEvent", {
        type: "touchEnd",
        touchPoints: [],
      })
      await expectOrder(fresh, local, remote)
      await cdp.send("Input.dispatchTouchEvent", {
        type: "touchStart",
        touchPoints: [await touchSource()],
      })
      await expect(groups.filter({ has: remoteHeading })).toHaveAttribute(
        "data-project-dragging",
        ""
      )
      await cdp.send("Input.dispatchTouchEvent", {
        type: "touchMove",
        touchPoints: [await centerOf(localHeading)],
      })
      await expect(localGroup).toHaveAttribute(
        "data-project-insertion",
        "before"
      )
      await expectInsertionInGap()
      await cdp.send("Input.dispatchTouchEvent", {
        type: "touchEnd",
        touchPoints: [],
      })
      await expectOrder(fresh, remote, local)
      await cdp.detach()
    },
    { joinDomain: false }
  )
})

test("projects, search, and recent conversations share two Runtime connections", async ({
  page,
  context,
  fixture,
}) => {
  test.setTimeout(120_000)
  const root = fixture.state.workspaceDirectory
  const local = path.join(root, "openvaala-oss")
  const remote = path.join(root, "deployment")
  const empty = path.join(root, "notes")
  await Promise.all(
    [local, remote, empty].map((directory) =>
      mkdir(directory, { recursive: true })
    )
  )
  const screenshots = process.env.PROJECTS_MULTI_SERVER_SHOTS
  async function capture(name: string) {
    if (!screenshots) return
    await mkdir(screenshots, { recursive: true })
    await page.screenshot({
      path: path.join(screenshots, name + ".png"),
      animations: "disabled",
    })
  }
  await fixture.seed({
    conversations: 6,
    longConversationTurns: 0,
    directory: local,
  })
  await fixture.withWorldRuntime(
    async (node) => {
      const remotePage = await context.newPage()
      await remotePage.goto(node.url + "/web/v1/#token=" + node.token)
      await createInDirectory(remotePage, remote, "项目远端部署对话")
      const remotePath = new URL(remotePage.url()).pathname
      const remoteHome = remotePath.split("/c/")[0]
      await remotePage.close()

      const remoteSockets: WebSocket[] = []
      const backgroundMethods: string[] = []
      page.on("websocket", (socket) => {
        if (new URL(socket.url()).host !== new URL(node.url).host) return
        remoteSockets.push(socket)
        socket.on("framesent", ({ payload }) =>
          backgroundMethods.push(JSON.parse(String(payload)).method)
        )
      })
      await fixture.openApp(page)
      const localHome = page.url()
      const sidebar = page.locator('[data-sidebar="sidebar"]:visible')
      const localName = await sidebar
        .locator("[data-server-connection-header]")
        .getByRole("link")
        .innerText()
      await expect(project(page, "openvaala-oss")).toBeVisible()
      const localGroup = project(page, "openvaala-oss").locator("../..")
      const localRows = localGroup.getByRole("link", { name: /^预置对话/ })
      await expect(localRows).toHaveCount(5)
      await localGroup.getByRole("button", { name: "显示更多" }).click()
      await expect(localRows).toHaveCount(6)
      await expectConversationTitle(
        localRows.first(),
        "预置对话 006",
        "foreground-supporting"
      )
      await localRows.first().hover()
      await expectConversationTitle(
        localRows.first(),
        "预置对话 006",
        "foreground-supporting"
      )
      await expect(
        page.getByRole("combobox", { name: "服务器", exact: true })
      ).toHaveCount(0)
      if (screenshots) {
        await localRows.first().click()
        await expect(
          getMessages(page).getByText("预置对话 006", { exact: true })
        ).toBeVisible()
        await getMessages(page).hover()
        await expectConversationTitle(
          localRows.first(),
          "预置对话 006",
          "foreground-supporting"
        )
        await capture("selected-conversation")
      }
      await capture("single")
      if (screenshots) await getNewConversationLink(page).click()

      await createInDirectory(page, empty, "用于清空的笔记")
      const note = sidebar.locator("[data-conversation-id]").filter({
        has: page.getByRole("link", { name: "用于清空的笔记", exact: true }),
      })
      await note.hover()
      await note.getByRole("button", { name: /的更多操作$/ }).click()
      await page.getByRole("menuitem", { name: "归档", exact: true }).click()
      await expect(note).toHaveCount(0)
      await getNewConversationLink(page).click()
      await expect(page).toHaveURL(localHome)
      await expect(project(page, "notes")).toBeVisible()
      await project(page, "notes").hover()
      await page.getByRole("button", { name: "「notes」的项目操作" }).click()
      await page.getByRole("menuitem", { name: "删除项目" }).click()
      await page
        .getByRole("alertdialog")
        .getByRole("button", { name: "删除项目" })
        .click()
      await expect(project(page, "notes")).toHaveCount(0)
      if (screenshots) {
        const toastStack = page.locator("[data-sonner-toast] [data-title]")
        await expect(toastStack).toHaveCount(2)
        console.log("删除反馈：", await toastStack.allTextContents())
      }

      await sidebar.getByRole("link", { name: "设置", exact: true }).click()
      await page.getByRole("tab", { name: "归档对话", exact: true }).click()
      await expect(
        page
          .getByRole("region", { name: "归档对话" })
          .getByRole("link", { name: "用于清空的笔记" })
      ).toBeVisible()
      await getNewConversationLink(page).click()

      const header = sidebar.locator("[data-server-connection-header]")
      await header.getByRole("button", { name: /已连接/ }).click()
      await page.getByRole("menuitem", { name: "管理服务器…" }).click()
      await page.getByRole("button", { name: "添加服务器" }).click()
      const manager = page.getByRole("dialog", { name: "添加服务器" })
      await manager.getByLabel("名称", { exact: true }).fill("studio")
      await manager.getByLabel("地址", { exact: true }).fill(node.url)
      await manager.getByLabel("Token", { exact: true }).fill(node.token)
      await manager.getByRole("button", { name: "保存", exact: true }).click()
      await page.keyboard.press("Escape")
      const remoteGroup = project(page, "deployment").locator("../..")
      await expect(
        remoteGroup.getByText("studio", { exact: true })
      ).toBeVisible()
      await expect(
        localGroup.getByText(localName, { exact: true })
      ).toBeVisible()
      const testedGroups = sidebar.locator("[data-project-directory]").filter({
        has: page.getByRole("button", { name: /^(deployment|openvaala-oss)$/ }),
      })
      await expect(testedGroups).toHaveCount(2)
      await expect(testedGroups.first()).toHaveAttribute(
        "data-project-directory",
        remote
      )
      expect(remoteSockets).toHaveLength(1)
      expect(backgroundMethods).not.toContain("terminal/subscribe")
      expect(backgroundMethods).not.toContain("world/subscribe")
      expect(backgroundMethods).not.toContain("world/getStatus")
      await page.mouse.move(800, 300)
      const gaps = await measureProjectPathGaps(testedGroups)
      expect(gaps).toHaveLength(2)
      expect(gaps.some(({ clipped }) => clipped)).toBe(true)
      for (const { name, gap } of gaps) expect(gap, name ?? undefined).toBe(8)
      if (screenshots) {
        console.log("项目组头间距：", JSON.stringify(gaps))
        await expect(page.locator("[data-sonner-toast]")).toHaveCount(0)
        await expect(getComposer(page)).toBeVisible()
        await page.mouse.click(800, 300)
      }
      await capture("dual")

      // 放宽左栏，让同一批路径完整显示，再测实际文字而非省略号。
      const sidebarFrame = page.locator('[data-slot="sidebar-container"]')
      await sidebarFrame.evaluate((frame) => {
        frame.style.transition = "none"
        frame.style.width = "512px"
      })
      await expect
        .poll(async () =>
          (await measureProjectPathGaps(testedGroups)).some(
            ({ clipped }) => clipped
          )
        )
        .toBe(false)
      const uncutGaps = await measureProjectPathGaps(testedGroups)
      for (const { name, gap } of uncutGaps)
        expect(gap, name ?? undefined).toBe(8)
      if (screenshots)
        console.log("未截断项目组头间距：", JSON.stringify(uncutGaps))
      await sidebarFrame.evaluate((frame) => {
        frame.style.removeProperty("width")
        frame.style.removeProperty("transition")
      })

      await settings(page).click()
      const toggleStudio = page.getByRole("menuitemcheckbox", {
        name: "studio",
      })
      await expect(toggleStudio).toBeChecked()
      for (const option of [
        page.getByRole("menuitemradio", { name: "按目录", exact: true }),
        page.getByRole("menuitemradio", { name: "本地", exact: true }),
        toggleStudio,
      ]) {
        await expect(option).toHaveCSS("font-size", "14px")
        await expect(option).toHaveCSS("line-height", "20px")
        await expect(option).toHaveCSS("height", "36px")
      }
      await capture("menu")
      await toggleStudio.click()
      await expect(toggleStudio).not.toBeChecked()
      await expect.poll(() => remoteSockets[0].isClosed()).toBe(true)
      await expect(project(page, "deployment")).toHaveCount(0)
      await toggleStudio.click()
      await page.keyboard.press("Escape")
      await expect(project(page, "deployment")).toBeVisible()

      await project(page, "deployment").hover()
      const projectPathTip = page
        .locator('[data-slot="tooltip-content"]:visible')
        .getByText(remote, { exact: true })
      await expect(projectPathTip).toBeVisible()
      await page
        .getByRole("button", { name: "「deployment」的项目操作" })
        .click()
      const projectMenu = page.getByRole("menu")
      await expect(projectPathTip).toBeHidden()
      await expect(projectMenu.getByRole("menuitem")).toHaveText([
        "改名",
        "删除项目",
      ])
      await expect(projectMenu.getByText("项目里还有对话")).toHaveCount(0)
      const deleteProject = projectMenu.getByRole("menuitem", {
        name: "删除项目",
      })
      await expect(deleteProject).toBeDisabled()
      const blocked = page
        .locator('[data-slot="tooltip-content"]')
        .filter({ hasText: "项目里还有对话" })
      await deleteProject.hover()
      await expect(blocked).toBeVisible()
      await capture("project-delete-disabled")
      await page.getByRole("menuitem", { name: "改名" }).hover()
      await expect(blocked).toBeHidden()
      await page.keyboard.press("ArrowDown")
      await expect(deleteProject).toBeFocused()
      await expect(blocked).toBeVisible()
      await page.getByRole("menuitem", { name: "改名" }).click()
      const rename = page.getByRole("dialog", { name: "项目改名" })
      await rename.getByLabel("项目名称").fill("Release runbooks")
      await rename.getByRole("button", { name: "保存" }).click()
      await expect(project(page, "Release runbooks")).toBeVisible()

      const remoteRow = sidebar.getByRole("link", {
        name: "项目远端部署对话",
        exact: true,
      })
      await remoteRow.click()
      await expect(page).toHaveURL(new URL(remotePath, localHome).href)
      await expect(
        getMessages(page).getByText("项目远端部署对话", { exact: true })
      ).toBeVisible()
      expect(remoteSockets).toHaveLength(2)
      await page.reload()
      await expect(
        getMessages(page).getByText("项目远端部署对话", { exact: true })
      ).toBeVisible()
      await getNewConversationLink(page).click()
      const selector = page.getByRole("combobox", {
        name: "服务器",
        exact: true,
      })
      const directory = page
        .getByRole("combobox", { name: "工作目录" })
        .locator("xpath=ancestor::*[@data-slot='input-group']")
      await page.setViewportSize({ width: 1280, height: 720 })
      const executor = page.getByRole("combobox", {
        name: "Executor",
        exact: true,
      })
      await expect(directory).toBeVisible()
      const boxes = (
        await Promise.all(
          [selector, executor, directory].map((field) => field.boundingBox())
        )
      ).map((box) => box!)
      expect(boxes.map(({ y }) => y - boxes[0].y)).toEqual([0, 0, 0])
      expect(boxes[1].x - (boxes[0].x + boxes[0].width)).toBe(8)
      expect(boxes[2].x - (boxes[1].x + boxes[1].width)).toBe(8)
      await selector.click()
      const newConversationTitle = page
        .getByRole("navigation", { name: "当前位置" })
        .getByText("新对话", { exact: true })
      await expect
        .poll(async () => (await newConversationTitle.boundingBox())?.x)
        .toBe(308)
      await capture("new-server")
      await page.keyboard.press("Escape")

      // 手机从摘要展开，三项纵排，直接点服务器选项切换连接。
      await page.setViewportSize({ width: 390, height: 844 })
      const summary = page.getByRole("button", {
        name: "工作位置",
        exact: true,
      })
      await expect(summary).toHaveText(`local@studio:${remote}`)
      await expect(selector).toBeHidden()
      await summary.click()
      const longDirectory = path.join(
        remote,
        "long-parent-directory-that-does-not-fit",
        "openvaala-oss"
      )
      await page.getByRole("combobox", { name: "工作目录" }).fill(longDirectory)
      await page.keyboard.press("Escape")
      await page.getByRole("button", { name: "关闭工作位置" }).click()
      await expect(summary).toHaveText(`local@studio:${longDirectory}`)
      const prefix = (await summary
        .getByText("local@studio:", { exact: true })
        .boundingBox())!
      const summaryDirectory = summary.getByText(longDirectory, { exact: true })
      const [pathBox, clipBox] = await Promise.all([
        summaryDirectory.boundingBox(),
        summaryDirectory.locator("..").boundingBox(),
      ])
      expect(clipBox!.x).toBeCloseTo(prefix.x + prefix.width)
      expect(pathBox!.x).toBeLessThan(clipBox!.x)
      expect(pathBox!.x + pathBox!.width).toBeCloseTo(
        clipBox!.x + clipBox!.width
      )
      await expect(selector).toBeHidden()
      await summary.click()
      await expect(directory).toBeVisible()
      const drawerBoxes = (
        await Promise.all(
          [selector, executor, directory].map((field) => field.boundingBox())
        )
      ).map((box) => box!)
      expect(drawerBoxes.map(({ x, width }) => ({ x, width }))).toEqual(
        Array(3).fill({ x: drawerBoxes[0].x, width: drawerBoxes[0].width })
      )
      expect(drawerBoxes[0].y).toBeLessThan(drawerBoxes[1].y)
      expect(drawerBoxes[1].y).toBeLessThan(drawerBoxes[2].y)
      await selector.click()
      await page.getByRole("option", { name: localName, exact: true }).click()
      await expect(page).toHaveURL(localHome)
      await expect(
        summary.getByText(`local@${localName}:`, { exact: true })
      ).toBeVisible()
      await page.setViewportSize({ width: 1280, height: 720 })
      await expect(selector.getByText(localName, { exact: true })).toBeVisible()
      await getComposer(page).fill("仅在本机留下的草稿")
      await project(page, "Release runbooks").hover()
      await page
        .getByRole("link", { name: "在「Release runbooks」新建对话" })
        .click()
      await expect(page).toHaveURL(new URL(remoteHome, localHome).href)
      await expect(
        page.getByRole("combobox", { name: "工作目录" })
      ).toHaveValue(remote)
      await expect(getComposer(page)).toHaveValue("")

      const search = page.getByRole("button", { name: "搜索对话", exact: true })
      await search.click()
      const popup = page.getByRole("dialog", { name: "搜索对话" })
      // 一次查询混排两台的结果；从结果跳转会保留词、关闭浮层。
      await popup.getByRole("textbox").fill("对话")
      await expect(popup.getByRole("link", { name: /^预置对话/ })).toHaveCount(
        6
      )
      const remoteResult = popup.getByRole("link", { name: "项目远端部署对话" })
      await expect(remoteResult).toContainText("Release runbooks")
      await expect(remoteResult).toContainText("studio")
      await expectConversationTitle(
        remoteResult,
        "项目远端部署对话",
        "foreground-supporting"
      )
      await capture("search")
      await remoteResult.click()
      await expect(popup).toBeHidden()
      expect(new URL(page.url()).searchParams.get("q")).toBe("对话")
      await settings(page).click()
      await page.getByRole("menuitemradio", { name: "按时间" }).click()
      await expectConversationTitle(
        remoteRow,
        "项目远端部署对话",
        "foreground-supporting"
      )
      await search.click()
      await expect(remoteResult).toHaveAttribute("aria-current", "page")
      await expectConversationTitle(
        remoteResult,
        "项目远端部署对话",
        "foreground"
      )
      await popup.getByRole("textbox").press("Escape")
      await expect(
        sidebar
          .locator("[data-conversation-id]")
          .filter({
            has: page.getByRole("link", {
              name: /^(预置对话|项目远端部署对话)/,
            }),
          })
          .first()
      ).toContainText("studio")
      await expect(
        sidebar.getByRole("link", { name: /^预置对话/ }).first()
      ).toContainText(localName)
      await header.getByRole("button", { name: /studio 已连接/ }).click()
      await page
        .getByRole("menuitemradio", { name: new RegExp(localName) })
        .click()
      await expect(page).toHaveURL(new RegExp(new URL(localHome).pathname))
      await expect(getComposer(page)).toHaveValue("仅在本机留下的草稿")
      await node.stopNode()
      await expect(localGroup).toBeVisible()
      await search.click()
      await popup.getByRole("textbox").fill("对话")
      await expect(popup.getByText("studio 离线，未搜索")).toBeVisible()
      await expect(popup.getByRole("link", { name: /^预置对话/ })).toHaveCount(
        6
      )
    },
    { joinDomain: false }
  )
})

test("a serve without projects only shows an upgrade warning in server lists", async ({
  page,
  fixture,
}) => {
  const directory = path.join(
    fixture.state.workspaceDirectory,
    "current-project"
  )
  await mkdir(directory, { recursive: true })
  const conversationTitle = "升级提示测试：本机项目对话"
  await fixture.withWorldRuntime(
    async (legacy) => {
      const host = new URL(legacy.url).host
      let missingProjectMethods = 0
      await page.routeWebSocket(
        (url) => url.host === host,
        (socket) => {
          const upstream = socket.connectToServer()
          socket.onMessage((message) => {
            const { id, method } = JSON.parse(message.toString())
            if (method !== "project/list") {
              upstream.send(message)
              return
            }
            missingProjectMethods++
            socket.send(
              JSON.stringify({
                jsonrpc: "2.0",
                id,
                error: {
                  code: -32601,
                  message: "method not found: project/list",
                },
              })
            )
          })
        }
      )
      await fixture.openApp(page)
      await createInDirectory(page, directory, conversationTitle)
      const sidebar = page.locator('[data-sidebar="sidebar"]:visible')
      const header = sidebar.locator("[data-server-connection-header]")
      await header.getByRole("button", { name: /已连接/ }).click()
      await page.getByRole("menuitem", { name: "管理服务器…" }).click()
      await page.getByRole("button", { name: "添加服务器" }).click()
      const form = page.getByRole("dialog", { name: "添加服务器" })
      await form.getByLabel("名称", { exact: true }).fill("旧版服务")
      await form.getByLabel("地址", { exact: true }).fill(legacy.url)
      await form.getByLabel("Token", { exact: true }).fill(legacy.token)
      await form.getByRole("button", { name: "保存", exact: true }).click()
      await page.keyboard.press("Escape")
      await expect.poll(() => missingProjectMethods).toBeGreaterThan(0)
      await expect(project(page, "current-project")).toBeVisible()
      await expect(
        sidebar.getByText("method not found: project/list")
      ).toHaveCount(0)
      await expect(
        sidebar.getByText("旧版服务 离线", { exact: true })
      ).toHaveCount(0)
      await expect(page.locator("[data-sonner-toast]")).toHaveCount(0)

      const warningText = "serve 版本过旧，升级后才能显示它的对话"
      const tooltip = page
        .locator('[data-slot="tooltip-content"]')
        .filter({ hasText: warningText })
      await settings(page).click()
      const menu = page.getByRole("menu")
      const menuWarning = menu.getByRole("img", { name: warningText })
      await expect(menuWarning).toBeVisible()
      await menuWarning.hover()
      await expect(tooltip).toBeVisible()
      const screenshots = process.env.PROJECTS_MULTI_SERVER_SHOTS
      if (screenshots) {
        await mkdir(screenshots, { recursive: true })
        await page.screenshot({
          path: path.join(screenshots, "servers-upgrade-warning.png"),
          animations: "disabled",
        })
      }

      await menu.getByRole("menuitemradio", { name: "按时间" }).click()
      await expect(
        sidebar.getByRole("link", { name: conversationTitle, exact: true })
      ).toBeVisible()
      await sidebar.getByRole("button", { name: "搜索对话" }).click()
      const search = page.getByRole("dialog", { name: "搜索对话" })
      await search.getByRole("textbox").fill(conversationTitle)
      await expect(
        search.getByRole("link", { name: conversationTitle, exact: true })
      ).toBeVisible()
      await expect(
        search.getByText("method not found: project/list")
      ).toHaveCount(0)
      await page.keyboard.press("Escape")

      await header.getByRole("button", { name: /已连接/ }).click()
      const switchMenuWarning = page
        .getByRole("menuitemradio", { name: /旧版服务/ })
        .getByRole("img", { name: warningText })
      await expect(switchMenuWarning).toBeVisible()
      await switchMenuWarning.hover()
      await expect(tooltip).toBeVisible()
      await page.getByRole("menuitem", { name: "管理服务器…" }).click()
      const manager = page.getByRole("dialog", { name: "管理服务器" })
      const managerWarning = manager.getByRole("img", { name: warningText })
      await expect(managerWarning).toBeVisible()
      await managerWarning.hover()
      await expect(tooltip).toBeVisible()
      await expect(page.locator("[data-sonner-toast]")).toHaveCount(0)
    },
    { joinDomain: false }
  )
})

test("sidebar keeps cached project, conversation and running status when the only server disconnects", async ({
  page,
  fixture,
}) => {
  let rpcSocket: WebSocketRoute | undefined
  let disconnected = false
  await page.routeWebSocket(/\/api\/v1\/openvaala/, (socket) => {
    if (disconnected) return
    rpcSocket = socket
    socket.connectToServer()
  })
  await fixture.openApp(page)
  const directory = path.join(
    fixture.state.workspaceDirectory,
    "cached-project"
  )
  await mkdir(directory, { recursive: true })
  await page.getByRole("combobox", { name: "工作目录" }).fill(directory)
  await page.keyboard.press("Escape")
  await fixture.replies({ text: "保留运行状态", hold: true })
  const title = "断线后仍可查看的对话"
  await startConversationAtCurrentLocation(page, title)
  await getNewConversationLink(page).click()
  const sidebar = page.locator('[data-sidebar="sidebar"]:visible')
  const projectHeader = project(page, "cached-project")
  const row = sidebar.getByRole("link", { name: title, exact: true })

  async function showView(view: string) {
    await settings(page).click()
    await page.getByRole("menuitemradio", { name: view }).click()
    if (view === "按目录") {
      await expect(projectHeader).toBeVisible()
      if ((await projectHeader.getAttribute("aria-expanded")) === "false")
        await projectHeader.click()
    }
    await expect(row).toBeVisible()
    await expect(
      row.locator("..").getByRole("img", { name: "运行中" })
    ).toBeVisible()
    await expect(sidebar.getByText("还没有对话", { exact: true })).toHaveCount(
      0
    )
  }

  // 1. 先让两种视图都加载并缓存内容，再断开网络。
  for (const view of ["按目录", "按时间"]) await showView(view)
  disconnected = true
  await rpcSocket!.close()
  const switcher = page.getByRole("button", { name: /已断开，正在重连$/ })
  await expect(switcher).toBeVisible()

  // 2. 离线仍能查看两种视图；展开服务器菜单核对断开标记。
  for (const view of ["按时间", "按目录"]) await showView(view)
  await switcher.click()
  await expect(
    page
      .getByRole("menuitemradio", { checked: true })
      .getByText("已断开", { exact: true })
  ).toBeVisible()
  const captureDir = process.env.SERVER_SWITCHER_SHOTS
  if (captureDir) {
    await mkdir(captureDir, { recursive: true })
    await page.screenshot({
      path: path.join(captureDir, "sidebar-offline.png"),
      animations: "disabled",
    })
  }
})

test("server connection states appear in the switcher, not the conversation list", async ({
  page,
  fixture,
}) => {
  const startTime = new Date()
  await page.clock.install({ time: startTime })
  await page.clock.pauseAt(startTime)
  await page.routeWebSocket(/\/slot-one\?/, () => {})
  let deniedSocket: WebSocketRoute | undefined
  await page.routeWebSocket(/\/slot-two\?/, (socket) => {
    deniedSocket = socket
  })
  await page.addInitScript(
    ({ url, token }) => {
      const base = url.replace(/^http/, "ws")
      const entries = [{ url: base + "/api/v1/openvaala", name: "本机", token }]
      for (const [name, path] of [
        ["第一候选", "/slot-one"],
        ["第二候选", "/slot-two"],
        ["额外服务器", "/overflow-e2e"],
      ])
        entries.push({ name, url: base + path, token: "" })
      localStorage.setItem("openvaala.servers", JSON.stringify(entries))
    },
    { url: fixture.state.url, token: fixture.state.token }
  )
  await page.goto(
    fixture.state.url +
      "/web/v1/#token=" +
      encodeURIComponent(fixture.state.token)
  )
  await expect
    .poll(
      async () => {
        await page.clock.runFor(16)
        return !!deniedSocket && /\/web\/v1\/s\/[^/]+$/.test(page.url())
      },
      { intervals: [100] }
    )
    .toBe(true)
  await deniedSocket!.close({ code: 4401 })
  await page.clock.runFor(300)
  const sidebar = page.locator('[data-sidebar="sidebar"]:visible')
  const control = page.getByRole("button", { name: / 已连接$/ })
  const cases = [
    {
      server: "第一候选",
      label: "连接中",
      file: "connecting",
      color: "var(--status-warning, var(--warning))",
    },
    {
      server: "第二候选",
      label: "已断开",
      file: "disconnected",
      color: "var(--status-neutral, var(--muted-foreground))",
    },
    {
      server: "额外服务器",
      label: "超出连接上限",
      file: "over-limit",
      color: "var(--status-neutral, var(--muted-foreground))",
    },
  ]
  const captureDir = process.env.SERVER_SWITCHER_SHOTS
  if (captureDir) await mkdir(captureDir, { recursive: true })
  await control.click()
  await page.clock.runFor(300)
  const menu = page.getByRole("menu")
  const host = new URL(fixture.state.url).host
  const local = menu.getByRole("menuitemradio", { checked: true })
  await expect(local).toHaveAccessibleDescription("已连接")
  await expect(local.getByText("已连接", { exact: true })).toHaveCount(0)
  const dotSelector = '[data-slot="status-dot"]'
  const localDot = local.locator(dotSelector)
  const headerDotStyle = await control.locator(dotSelector).evaluate((dot) => {
    const { backgroundColor, width, height } = getComputedStyle(dot)
    return { backgroundColor, width, height }
  })
  await expect(localDot).toHaveCSS(
    "background-color",
    headerDotStyle.backgroundColor
  )
  const disconnected = menu.getByText("已断开", { exact: true })
  await expect(disconnected).toBeVisible()
  const getTextStyle = (label: Locator) =>
    label.evaluate((element) => {
      const { color, fontSize, lineHeight, fontWeight } =
        getComputedStyle(element)
      return { color, fontSize, lineHeight, fontWeight }
    })
  const offlineStyle = await getTextStyle(disconnected)
  for (const { server, label, file, color } of cases) {
    const row = menu.getByRole("menuitemradio", {
      name: new RegExp(`^${server} .*${label}$`),
    })
    await expect(row).toBeVisible()
    const dot = row.locator(dotSelector)
    const expectedColor = await dot.evaluate((element, color) => {
      const probe = document.createElement("span")
      probe.style.backgroundColor = color
      element.append(probe)
      const background = getComputedStyle(probe).backgroundColor
      probe.remove()
      return background
    }, color)
    await expect(dot).toHaveCSS("background-color", expectedColor)
    await expect(dot).toHaveCSS("width", headerDotStyle.width)
    await expect(dot).toHaveCSS("height", headerDotStyle.height)
    const [dotBox, nameBox, hostBox] = await Promise.all([
      dot.boundingBox(),
      row.getByText(server, { exact: true }).boundingBox(),
      row.getByText(host, { exact: true }).boundingBox(),
    ])
    expect(dotBox!.x + dotBox!.width).toBeLessThan(nameBox!.x)
    expect(nameBox!.x).toBe(hostBox!.x)
    expect(await getTextStyle(row.getByText(label, { exact: true }))).toEqual(
      offlineStyle
    )
    await expect(
      sidebar.getByText(
        new RegExp(`${server}.*(?:离线|连接中|已断开|未连接|连接上限)`)
      )
    ).toHaveCount(0)
    if (captureDir) {
      await row.focus()
      await page.screenshot({
        path: path.join(captureDir, `${file}.png`),
        animations: "disabled",
      })
    }
  }
  await local.hover()
  await expect(localDot).toHaveCSS(
    "background-color",
    headerDotStyle.backgroundColor
  )
  if (captureDir)
    await page.screenshot({
      path: path.join(captureDir, "hover.png"),
      animations: "disabled",
    })
})

function sidebarIconBackground(button: Locator) {
  return button.evaluate(
    (element) => getComputedStyle(element, "::before").backgroundColor
  )
}

function sidebarIconFocus(button: Locator) {
  return button.evaluate((element) => {
    const hit = getComputedStyle(element)
    const fill = getComputedStyle(element, "::before")
    return {
      hitOutline: hit.outlineStyle,
      hitShadow: hit.boxShadow,
      fillOutline: fill.outlineStyle,
      fillOffset: fill.outlineOffset,
      fillSize: [fill.width, fill.height],
      fillRadius: fill.borderRadius,
    }
  })
}

// 侧栏命中区的指针和可见按下底色分别验证，时间和行尾操作仍共用末列。
test("sidebar pointers and icon feedback match on desktop and touch", async ({
  page,
  browser,
  fixture,
}) => {
  const title = "侧栏指针验收"
  const directory = path.join(fixture.state.workspaceDirectory, "cursor-audit")
  await mkdir(directory, { recursive: true })
  await fixture.openApp(page)
  await createInDirectory(page, directory, title)
  const shots = process.env.SIDEBAR_LAYOUT_SHOTS
  if (shots) await mkdir(shots, { recursive: true })
  const sidebar = page.locator('[data-sidebar="sidebar"]')
  const heading = project(page, "cursor-audit")
  const row = sidebar.getByRole("link", { name: title, exact: true })
  const more = sidebar.getByRole("button", { name: `「${title}」的更多操作` })
  const search = sidebar.getByRole("button", { name: "搜索对话", exact: true })
  const filter = settings(page)
  const cursor = (locator: Locator) =>
    locator.evaluate((element) => getComputedStyle(element).cursor)
  for (const [name, target, child] of [
    ["conversation", row, row.getByText(title, { exact: true })],
    ["project", heading, heading.getByText("cursor-audit", { exact: true })],
    [
      "server",
      sidebar.getByRole("link", { name: "dev", exact: true }),
      sidebar.getByRole("link", { name: "dev", exact: true }).getByText("dev"),
    ],
    [
      "new conversation",
      getNewConversationLink(page),
      getNewConversationLink(page).locator("svg").first(),
    ],
    ["search", search, search.locator("svg").first()],
    ["filter", filter, filter.locator("svg").first()],
    ["row action", more, more.locator("svg").first()],
  ] as const) {
    await target.hover({ position: { x: 3, y: 3 } })
    expect.soft(await cursor(target), name).toBe("pointer")
    const childBox = (await child.boundingBox())!
    await page.mouse.move(
      childBox.x + childBox.width / 2,
      childBox.y + childBox.height / 2
    )
    expect.soft(await cursor(child), `${name} child`).toBe("pointer")
  }
  const plain = sidebar.getByRole("heading", { name: "对话", exact: true })
  await plain.hover()
  expect.soft(["auto", "default"]).toContain(await cursor(plain))
  expect
    .soft(
      await plain.evaluate((element) => getComputedStyle(element).userSelect)
    )
    .toBe("none")
  const resize = page.locator('[data-sidebar="rail"]')
  await resize.hover()
  expect.soft(await cursor(resize)).toMatch(/^(col|ew|e|w)-resize$/)
  for (const [name, button] of [
    ["search", search],
    ["filter", filter],
    ["row-more", more],
  ] as const) {
    await plain.hover()
    const background = () => sidebarIconBackground(button)
    const before = await background()
    await button.hover()
    await expect.soft.poll(background, { timeout: 1500 }).not.toBe(before)
    expect.soft((await sidebarIconFocus(button)).fillRadius, name).toBe("0px")
    if (shots)
      await page.screenshot({ path: path.join(shots, `${name}-hover.png`) })
  }
  await search.click()
  const input = page
    .getByRole("dialog", { name: "搜索对话" })
    .getByRole("textbox")
  await input.hover()
  expect.soft(await cursor(input)).toBe("text")
  await page.keyboard.press("Escape")
  await plain.hover()
  expect.soft(["auto", "default"]).toContain(await cursor(plain))

  for (const button of [search, filter, more]) {
    await button.click()
    await expect(button).toHaveAttribute("aria-expanded", "true")
    const outside = (await plain.boundingBox())!
    await page.mouse.click(outside.x + 8, outside.y + outside.height / 2)
    await expect(button).toHaveAttribute("aria-expanded", "false")
    await expect
      .poll(() => sidebarIconFocus(button))
      .toMatchObject({
        hitOutline: "none",
        hitShadow: "none",
        fillOutline: "none",
      })
  }
  await row.focus()
  await page.keyboard.press("Tab")
  await expect(more).toBeFocused()
  await expect
    .poll(() => sidebarIconFocus(more))
    .toEqual({
      hitOutline: "none",
      hitShadow: "none",
      fillOutline: "solid",
      fillOffset: "-1px",
      fillSize: ["24px", "24px"],
      fillRadius: "0px",
    })
  if (shots)
    await page.screenshot({
      path: path.join(shots, "row-more-keyboard-focus.png"),
    })

  await sidebar
    .getByRole("button", { name: "「cursor-audit」的项目操作" })
    .click()
  const projectMenu = page.getByRole("menu")
  const disabled = projectMenu.getByRole("menuitem", {
    name: "删除项目",
    exact: true,
  })
  await expect(disabled).toBeDisabled()
  await disabled.hover()
  expect.soft(["auto", "default"]).toContain(await cursor(disabled))
  const rename = projectMenu.getByRole("menuitem", {
    name: "改名",
    exact: true,
  })
  await rename.hover()
  expect.soft(await cursor(rename)).toBe("pointer")
  await rename.click()
  const projectName = page.getByRole("dialog").getByRole("textbox")
  await projectName.hover()
  expect.soft(await cursor(projectName)).toBe("text")
  await page.keyboard.press("Escape")

  const mobile = await browser.newContext({
    viewport: { width: 390, height: 844 },
    hasTouch: true,
    isMobile: true,
    locale: "zh-CN",
  })
  try {
    const touch = await mobile.newPage()
    await fixture.openApp(touch)
    await touch.getByRole("button", { name: "切换侧栏" }).first().tap()
    const drawer = touch.locator('[data-sidebar="sidebar"][data-mobile="true"]')
    const cdp = await mobile.newCDPSession(touch)
    for (const [name, button, parent] of [
      [
        "conversation",
        drawer.getByRole("button", { name: `「${title}」的更多操作` }),
        "[data-conversation-id]",
      ],
      [
        "project",
        drawer.getByRole("button", { name: "「cursor-audit」的项目操作" }),
        ".project-header",
      ],
    ] as const) {
      await expect(button).toBeVisible()
      const geometry = await button.evaluate((element, parent) => {
        const row = element.closest(parent)!.getBoundingClientRect()
        const box = element.getBoundingClientRect()
        const fill = getComputedStyle(element, "::before")
        const width = parseFloat(fill.width)
        const height = parseFloat(fill.height)
        const y = box.top + (box.height - height) / 2
        const right = box.right - (box.width - width) / 2
        return {
          top: y - row.top,
          bottom: row.bottom - y - height,
          right: row.right - right,
          width,
          height,
        }
      }, parent)
      expect.soft([geometry.width, geometry.height], name).toEqual([24, 24])
      expect
        .soft(Math.min(geometry.top, geometry.bottom, geometry.right), name)
        .toBeGreaterThan(0)
      expect
        .soft(
          Math.max(geometry.top, geometry.bottom, geometry.right) -
            Math.min(geometry.top, geometry.bottom, geometry.right),
          name
        )
        .toBeLessThanOrEqual(1)
      const before = await sidebarIconBackground(button)
      const box = (await button.boundingBox())!
      await cdp.send("Input.dispatchTouchEvent", {
        type: "touchStart",
        touchPoints: [{ x: box.x + box.width / 2, y: box.y + box.height / 2 }],
      })
      try {
        await expect.soft
          .poll(() => sidebarIconBackground(button), { timeout: 1500 })
          .not.toBe(before)
        expect
          .soft((await sidebarIconFocus(button)).fillRadius, name)
          .toBe("0px")
        if (shots)
          await touch.screenshot({
            path: path.join(shots, `${name}-touch-pressed.png`),
          })
      } finally {
        await cdp.send("Input.dispatchTouchEvent", {
          type: "touchEnd",
          touchPoints: [],
        })
      }
      const menu = touch.getByRole("menu")
      await expect(menu).toBeVisible()
      const outside = (await drawer
        .getByRole("heading", { name: "对话", exact: true })
        .boundingBox())!
      await touch.touchscreen.tap(outside.x + 8, outside.y + outside.height / 2)
      await expect(menu).toBeHidden()
      await expect
        .poll(() => sidebarIconFocus(button))
        .toMatchObject({
          hitOutline: "none",
          hitShadow: "none",
          fillOutline: "none",
        })
    }
  } finally {
    await mobile.close()
  }
})
