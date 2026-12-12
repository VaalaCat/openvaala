import { mkdir } from "node:fs/promises"
import path from "node:path"
import type { Locator, Page } from "@playwright/test"
import type { ListConversationsParams } from "../src/lib/api/protocol.gen"
import {
  chooseDefaultWorkLocation,
  expect,
  getComposer,
  getMessages,
  getNewConversationLink,
  recordRequests,
  startConversation,
  startConversationAtCurrentLocation,
  test,
  type WebUIFixture,
} from "./fixture"

test("a running conversation shows saved skill switches before the changes apply", async ({
  page,
  fixture,
}) => {
  await fixture.replies({ text: "保持运行以验证 Skill 刷新", hold: true })
  await fixture.openApp(page)
  await startConversation(page, "忙碌时修改 Skill")
  await expect(
    getMessages(page).getByText("保持运行以验证 Skill 刷新", { exact: true })
  ).toBeVisible()
  await page.getByRole("button", { name: "对话设置", exact: true }).click()
  const dialog = page.getByRole("dialog", { name: "对话设置" })
  await dialog.getByRole("tab", { name: "Skill", exact: true }).click()
  const skillSwitch = dialog.getByRole("switch", {
    name: "display-check",
    exact: true,
  })
  const waitingHint = page.getByText("配置已保存，当前对话运行结束后生效。", {
    exact: true,
  })
  await expect(skillSwitch).toBeChecked()
  await skillSwitch.click()
  await expect(skillSwitch).not.toBeChecked()
  await expect(skillSwitch).toBeEnabled()
  await expect(waitingHint).toBeVisible()
  await expect(waitingHint).toBeHidden()

  await skillSwitch.click()
  await expect(skillSwitch).toBeChecked()
  await expect(waitingHint).toBeVisible()

  await fixture.finishHeldReply()
  await expect(skillSwitch).toBeChecked()
  await expect(
    dialog.getByText("未能保存 Skill 开关", { exact: true })
  ).toHaveCount(0)
  await page.keyboard.press("Escape")
  await expect(dialog).toBeHidden()
  await expect(
    getMessages(page).locator('[data-turn-status="completed"]')
  ).toBeVisible()
  await getComposer(page).fill("/")
  await expect(page.getByRole("option", { name: /\/openvaala/ })).toBeVisible()
  await expect(
    page.getByRole("option", { name: /\/display-check/ })
  ).toBeVisible()
})

test.describe("narrow composer", () => {
  test.use({
    viewport: { width: 390, height: 844 },
    hasTouch: true,
    isMobile: true,
  })
  test("saved conversations leave work location to settings", async ({
    page,
    fixture,
  }) => {
    const directory = path.join(
      fixture.state.workspaceDirectory,
      "openvaala-oss-release-workspace-with-a-long-name"
    )
    await mkdir(directory, { recursive: true })
    const model = "Production Reasoning Model With a Long Name"
    await page.routeWebSocket(/\/api\/v1\/openvaala/, (socket) => {
      const server = socket.connectToServer()
      const requests = new Set<number>()
      socket.onMessage((raw) => {
        const r = JSON.parse(String(raw))
        if (r.method === "model/list") requests.add(r.id)
        server.send(raw)
      })
      server.onMessage((raw) => {
        const r = JSON.parse(String(raw))
        if (requests.delete(r.id) && r.result) {
          for (const m of r.result.models) {
            m.display_name = model
            m.reasoning_efforts = ["high"]
            m.default_reasoning_effort = "high"
          }
          socket.send(JSON.stringify(r))
        } else socket.send(raw)
      })
    })
    await fixture.openApp(page)
    await chooseDefaultWorkLocation(page)
    await getDirectory(page).fill(directory)
    await page.keyboard.press("Escape")
    const shot = async (name: string) => {
      const dir = process.env.OPENVAALA_WEB_FILE_ARTIFACTS
      if (dir)
        await page.screenshot({
          animations: "disabled",
          path: path.join(dir, name + ".png"),
        })
    }
    const picker = page.getByRole("button", { name: "模型", exact: true })
    await expect(picker).toContainText(model)
    await shot("draft-mobile")
    await getComposer(page).fill("检查狭窄的底栏")
    await page.getByRole("button", { name: "发送", exact: true }).tap()
    await expect(page).toHaveURL(/\/c\/[^/]+$/)
    const footer = page.locator("[data-message-footer]")
    for (const [width, name] of [
      [390, "mobile"],
      [1280, "desktop"],
    ] as const) {
      await page.setViewportSize({ width, height: 800 })
      await expect(footer).not.toContainText(path.basename(directory))
      await expect(footer.getByRole("button", { name: /local / })).toHaveCount(
        0
      )
      await expect(
        footer.getByText(model, { exact: true }).first()
      ).toBeVisible()
      const controls = footer.locator(".model-selection-value:visible").last()
      const b = (await controls.boundingBox())!,
        c = (await footer
          .getByRole("button", { name: /上下文/ })
          .boundingBox())!
      expect(b.x + b.width).toBeLessThanOrEqual(c.x)
      await shot("conversation-" + name)
    }
  })
})

// 目录输入框
function getDirectory(page: Page): Locator {
  return page.getByRole("combobox", { name: "工作目录", exact: true })
}

// Executor 选择按钮
function getExecutor(page: Page): Locator {
  return page.getByRole("combobox", { name: "Executor", exact: true })
}

// 目录下拉里的「最近用过」分组
function getRecentGroup(page: Page): Locator {
  return page.getByRole("group", { name: "最近用过", exact: true })
}

// 点侧栏的「新对话」，等新对话页出现
async function openNewConversation(page: Page): Promise<void> {
  await getNewConversationLink(page).click()
  await expect(
    page.getByRole("heading", { name: "新对话", level: 1 })
  ).toBeVisible()
}

// 在新对话页选好 Executor 和目录，发出第一条消息并等这一轮结束（对话的更新时间不再变化），返回新对话 ID
async function startConversationIn(
  page: Page,
  executorID: string,
  directory: string,
  text: string
): Promise<string> {
  // 1. 当前不是这个 Executor 时从选择器里选。
  const executor = getExecutor(page)
  if ((await executor.innerText()).trim() !== executorID) {
    await executor.click()
    await page
      .getByRole("combobox", { name: "搜索 Executor", exact: true })
      .fill(executorID)
    await page
      .getByRole("option", { name: new RegExp("^" + executorID) })
      .click()
    await expect(executor).toHaveText(executorID)
  }
  // 2. 手填目录，关掉候选后发送，等模型回复结束。
  await getDirectory(page).fill(directory)
  await page.keyboard.press("Escape")
  await startConversationAtCurrentLocation(page, text)
  await expect(getMessages(page).getByText("ok", { exact: true })).toBeVisible()
  await expect(
    page.getByRole("button", { name: "中断", exact: true })
  ).toHaveCount(0)
  return page.url().split("/c/")[1]
}

// 点侧栏列表里标题以 title 开头的对话
async function openFromList(page: Page, title: string): Promise<void> {
  await page.getByRole("link", { name: new RegExp("^" + title) }).click()
  await expect(
    getMessages(page).getByText(title, { exact: true })
  ).toBeVisible()
}

test("sidebar groups conversations, opens directory drafts, and switches list views", async ({
  page,
  fixture,
}) => {
  // 1. 用已有的两个目录和默认目录建对话，目录组只显示最新的五条。
  const manual = path.join(fixture.state.workspaceDirectory, "manual")
  const project = path.join(
    fixture.state.workspaceDirectory,
    "projects",
    "project-one"
  )
  const defaultTitle = "整理临时想法"
  const projectTitle = "排查部署脚本"
  const manualTitles = [
    "侧栏：记录最新的改动",
    "侧栏：整理目录索引",
    "侧栏：同步参考设计",
    "侧栏：排查部署脚本",
    "侧栏：更新交互测试",
    "侧栏：修复截断并检查对话标题的可见范围",
  ]
  const shotDirectory = process.env.SIDEBAR_GROUPING_SHOTS
  async function capture(state: string, target: Locator) {
    if (!shotDirectory) return
    await mkdir(shotDirectory, { recursive: true })
    await target.screenshot({
      path: path.join(shotDirectory, `${state}.png`),
      animations: "disabled",
    })
  }

  if (shotDirectory) {
    await page.setViewportSize({ width: 1280, height: 760 })
    await fixture.seed({ conversations: 50, longConversationTurns: 0 })
  }
  await fixture.openApp(page)
  await startConversation(page, defaultTitle)
  await openNewConversation(page)
  await startConversationIn(page, "local", project, projectTitle)
  for (const title of manualTitles) {
    await openNewConversation(page)
    await startConversationIn(page, "local", manual, title)
  }
  await openNewConversation(page)
  await page.mouse.move(900, 30)

  const sidebar = page.locator('[data-sidebar="sidebar"]:visible')
  const conversationsHeading = sidebar.getByRole("heading", {
    name: "对话",
    exact: true,
  })
  const manualToggle = page.getByRole("button", {
    name: "manual",
    exact: true,
  })
  const projectToggle = page.getByRole("button", {
    name: "project-one",
    exact: true,
  })
  const manualGroup = sidebar
    .getByRole("listitem")
    .filter({ has: manualToggle })
  const projectGroup = sidebar
    .getByRole("listitem")
    .filter({ has: projectToggle })
  const oldest = manualGroup.getByRole("link", {
    name: manualTitles[0],
    exact: true,
  })
  const newest = manualGroup.getByRole("link", {
    name: manualTitles.at(-1),
    exact: true,
  })
  const showMore = manualGroup.getByRole("button", {
    name: "显示更多",
    exact: true,
  })
  const sidebarFrame = page.locator('[data-slot="sidebar-container"]')
  await expect(sidebarFrame).toHaveCSS("width", "256px")
  await expect(manualToggle).toHaveCSS("height", "40px")
  await expect(conversationsHeading.locator("..")).toHaveCSS("height", "32px")
  await expect(newest).toHaveCSS("height", "32px")
  await expect(
    projectGroup.getByRole("link", { name: projectTitle, exact: true })
  ).toBeVisible()
  await expect(
    sidebar.getByRole("link", { name: defaultTitle, exact: true })
  ).toBeVisible()
  await expect(oldest).toHaveCount(0)
  await expect(showMore).toBeVisible()
  await capture("directory", sidebarFrame)

  // 2. 一行平时显示时间；悬停、打开菜单和键盘聚焦时显示原位操作。
  const row = newest.locator("..")
  const time = row.locator("time")
  const action = row.getByRole("button", { name: /的更多操作$/ })
  await expect(time).toBeVisible()
  await expect(action.locator("svg")).toBeHidden()
  expect((await newest.boundingBox())!.width).toBeGreaterThan(190)
  await newest.hover()
  await expect(time).toBeHidden()
  await expect(action.locator("svg")).toBeVisible()
  await capture("hover", sidebarFrame)
  await action.click()
  await expect(
    page.getByRole("menuitem", { name: "改名", exact: true })
  ).toBeVisible()
  await page.mouse.move(900, 30)
  await expect(time).toBeHidden()
  await page.keyboard.press("Escape")
  await expect(action).toBeFocused()
  await expect(time).toBeHidden()

  // 3. 折叠时仍保留正在看的对话；折叠跨刷新保留，显示更多不跨刷新。
  await newest.click()
  await manualToggle.click()
  await expect(manualToggle).toHaveAttribute("aria-expanded", "false")
  await expect(newest).toBeVisible()
  await expect(showMore).toHaveCount(0)
  await page.reload()
  await expect(manualToggle).toHaveAttribute("aria-expanded", "false")
  await expect(newest).toBeVisible()
  await manualToggle.click()
  await showMore.click()
  await expect(oldest).toBeVisible()
  await page.reload()
  await expect(showMore).toBeVisible()
  await expect(oldest).toHaveCount(0)
  await manualToggle.click()

  // 4. 切换时间视图，刷新后保留；切回目录后组仍折叠。
  const settings = sidebar.getByRole("button", {
    name: "对话显示设置",
    exact: true,
  })
  await settings.click()
  await expect(
    page.getByRole("menuitemradio", { name: "按目录", checked: true })
  ).toBeVisible()
  await page.getByRole("menuitemradio", { name: "按时间" }).click()
  await expect(
    sidebar.getByRole("heading", { name: "今天", exact: true })
  ).toBeVisible()
  await expect(manualToggle).toHaveCount(0)
  await page.mouse.move(900, 30)
  await capture("time", sidebarFrame)
  await page.reload()
  await expect(
    sidebar.getByRole("heading", { name: "今天", exact: true })
  ).toBeVisible()
  await settings.click()
  await page.getByRole("menuitemradio", { name: "按目录" }).click()
  await expect(manualToggle).toHaveAttribute("aria-expanded", "false")

  // 5. 搜索独立于侧栏；点按钮、点外部或按 Esc 都能关闭。
  const searchButton = sidebar.getByRole("button", {
    name: "搜索对话",
    exact: true,
  })
  const panel = page.getByRole("dialog", { name: "搜索对话", exact: true })
  const search = panel.getByRole("textbox", { name: "搜索对话", exact: true })
  const indicator = searchButton.locator(
    '[data-slot="conversation-search-indicator"]'
  )
  await expect(panel).toBeHidden()
  await searchButton.click()
  await expect(search).toBeFocused()
  const searchHint = panel.getByText("输入标题关键词，搜索已连接的服务器", {
    exact: true,
  })
  await expect(searchHint).toBeVisible()
  await expect(panel.getByRole("link")).toHaveCount(0)
  await searchButton.click()
  await expect(panel).toBeHidden()
  await searchButton.click()
  await conversationsHeading.click()
  await expect(panel).toBeHidden()
  await searchButton.click()
  await search.press("Escape")
  await expect(panel).toBeHidden()
  await expect(searchButton).toBeFocused()
  await searchButton.click()
  await search.fill("找不到的对话标题")
  await expect(panel.getByText("没有匹配的对话", { exact: true })).toBeVisible()
  await expect(searchHint).toBeHidden()
  await search.fill("侧栏：")
  const results = panel.getByRole("link", { name: /^侧栏：/ })
  await expect(results).toHaveCount(manualTitles.length)
  await expect(results.first()).toHaveAccessibleName(manualTitles.at(-1)!)
  await expect(
    results.first().getByText("manual", { exact: true })
  ).toBeVisible()
  await expect(projectToggle).toBeVisible()
  await expect(manualToggle).toHaveAttribute("aria-expanded", "false")
  await expect(oldest).toHaveCount(0)
  await expect(indicator).toBeVisible()
  if (shotDirectory) {
    const { x, width } = (await panel.boundingBox())!
    await page.screenshot({
      path: path.join(shotDirectory, "search.png"),
      clip: { x: 0, y: 0, width: Math.ceil(x + width) + 8, height: 760 },
      animations: "disabled",
    })
  }
  await results.last().click()
  await expect(panel).toBeHidden()
  await expect(
    getMessages(page).getByText(manualTitles[0], { exact: true })
  ).toBeVisible()
  await expect(indicator).toBeVisible()
  await searchButton.click()
  await expect(search).toHaveValue("侧栏：")
  await expect(results).toHaveCount(manualTitles.length)
  await panel.getByRole("button", { name: "清除搜索", exact: true }).click()
  await expect(search).toHaveValue("")
  await expect(searchHint).toBeVisible()
  await expect(indicator).toHaveCount(0)
  await search.fill("侧栏：")
  await expect(results).toHaveCount(manualTitles.length)
  await search.press("Escape")

  // 6. 组头连续换目录覆盖手填的位置，但保留搜索参数和已输入的消息草稿。
  const createManual = sidebar.getByRole("link", {
    name: "在「manual」新建对话",
    exact: true,
  })
  const createProject = sidebar.getByRole("link", {
    name: "在「project-one」新建对话",
    exact: true,
  })
  await manualToggle.hover()
  await createManual.click()
  await expect(getDirectory(page)).toHaveValue(manual)
  expect(new URL(page.url()).searchParams.get("q")).toBe("侧栏：")
  await getComposer(page).fill("尚未发送的草稿")
  await getDirectory(page).fill("手填目录")
  await getDirectory(page).press("Escape")
  const locationBefore = page.url()
  await projectToggle.hover()
  await createProject.click()
  await expect(page).toHaveURL(locationBefore)
  await expect(getDirectory(page)).toHaveValue(project)
  await expect(getComposer(page)).toHaveValue("尚未发送的草稿")
  await expect(manualToggle).toHaveAttribute("aria-expanded", "false")
  await manualToggle.click()

  // 7. 手机抽屉中操作常显，点对话后关闭抽屉。
  await page.emulateMedia({ colorScheme: "dark" })
  await expect(page.locator("html")).toHaveClass(/dark/)
  await page.setViewportSize({ width: 390, height: 844 })
  await page.getByRole("button", { name: "切换侧栏", exact: true }).click()
  await expect(createManual).toBeVisible()
  await expect(action.locator("svg")).toBeVisible()
  await expect(time).toBeHidden()
  await capture("mobile", sidebar)
  await action.click()
  await expect(
    page.getByRole("menuitem", { name: "改名", exact: true })
  ).toBeVisible()
  await page.keyboard.press("Escape")
  await newest.click()
  await expect(sidebar).toHaveCount(0)
})

// 让页面发出的 conversation/list 在 limit 匹配时返回错误，其他请求照常转发；返回的 injected 在注入错误后完成
async function failConversationList(
  page: Page,
  limit: number
): Promise<{ injected: Promise<void> }> {
  let markInjected: () => void
  const injected = new Promise<void>((resolve) => {
    markInjected = resolve
  })
  await page.routeWebSocket(/\/api\/v1\/openvaala/, (socket) => {
    const server = socket.connectToServer()
    socket.onMessage((message) => {
      const request = JSON.parse(String(message)) as {
        id: number
        method?: string
        params?: ListConversationsParams
      }
      if (
        request.method === "conversation/list" &&
        request.params?.limit === limit
      ) {
        socket.send(
          JSON.stringify({
            id: request.id,
            error: {
              code: -32000,
              message: "recent conversations unavailable",
            },
          })
        )
        markInjected()
      } else server.send(message)
    })
    server.onMessage((message) => socket.send(message))
  })
  return { injected }
}

// 来源对话所在的 Executor 和目录：两个本地 Executor 各自的一个已有目录
const sourceCases = [
  {
    name: "local_executor",
    executorID: "local",
    getSourceDirectory: (fixture: WebUIFixture) =>
      path.join(fixture.state.workspaceDirectory, "manual"),
  },
  {
    name: "other_executor",
    executorID: "sandbox",
    getSourceDirectory: (fixture: WebUIFixture) =>
      path.join(fixture.state.sandboxDirectory, "saved"),
  },
]

for (const item of sourceCases) {
  test(`new_conversation_copies_viewed_conversation_location_${item.name}`, async ({
    page,
    fixture,
  }) => {
    // 1. 先建来源对话，再建一个更新的对话，让最近活跃的对话不是来源对话。
    const sourceDirectory = item.getSourceDirectory(fixture)
    const sourceTitle = `位置来源 ${item.name}`
    await fixture.openApp(page)
    await startConversationIn(
      page,
      item.executorID,
      sourceDirectory,
      sourceTitle
    )
    await openNewConversation(page)
    await startConversationIn(
      page,
      "local",
      path.join(fixture.state.workspaceDirectory, "projects", "project-one"),
      `最近活跃 ${item.name}`
    )

    // 2. 打开来源对话再点「新对话」，Executor 和目录照抄来源对话。
    await openFromList(page, sourceTitle)
    await openNewConversation(page)
    await expect(getExecutor(page)).toHaveText(item.executorID)
    await expect(getDirectory(page)).toHaveValue(sourceDirectory)

    // 3. 直接发送，新对话记录里的默认 Executor 和目录与来源对话相同，目录不再解析。
    const requests = recordRequests(page)
    await startConversationAtCurrentLocation(page, `照抄位置 ${item.name}`)
    const saved = await fixture.executorSettings(page.url().split("/c/")[1])
    expect(saved.default_executor_id).toBe(item.executorID)
    expect(saved.workspace_directories?.[item.executorID]).toBe(sourceDirectory)
    expect(
      requests.filter(
        (request) => request.method === "executor/resolveDirectory"
      )
    ).toHaveLength(0)
  })
}

test("new_conversation_page_prefills_latest_conversation_after_reload", async ({
  page,
  fixture,
}) => {
  // 1. 先后建两个目录不同的对话，再打开较早的那个并点「新对话」，预填它的目录。
  const manual = path.join(fixture.state.workspaceDirectory, "manual")
  const projectOne = path.join(
    fixture.state.workspaceDirectory,
    "projects",
    "project-one"
  )
  await fixture.openApp(page)
  await startConversationIn(page, "local", manual, "刷新较早对话")
  await openNewConversation(page)
  await startConversationIn(page, "local", projectOne, "刷新最近对话")
  await openFromList(page, "刷新较早对话")
  await openNewConversation(page)
  await expect(getDirectory(page)).toHaveValue(manual)

  // 2. 刷新后预填的是最近活跃对话的目录。
  await page.reload()
  await expect(getDirectory(page)).toHaveValue(projectOne)
})

test("directory_dropdown_lists_recent_directories_and_filters_by_typed_prefix", async ({
  page,
  fixture,
}) => {
  // 1. 在六个不同目录里各建一个对话，最早的一个排在五个之外。
  const workspace = fixture.state.workspaceDirectory
  const directories = Array.from({ length: 6 }, (_, index) =>
    path.join(workspace, `recent-${index + 1}`)
  )
  for (const directory of directories)
    await mkdir(directory, { recursive: true })
  await fixture.openApp(page)
  for (const [index, directory] of directories.entries()) {
    if (index > 0) await openNewConversation(page)
    await startConversationIn(page, "local", directory, `最近目录 ${index + 1}`)
  }
  await openNewConversation(page)
  const requests = recordRequests(page)
  const directory = getDirectory(page)
  await expect(directory).toHaveValue(directories[5])
  const newestFive = directories.slice(1).reverse()

  // 2. 预填值和打字后的输入分别决定「最近用过」显示哪些目录。
  const cases: { name: string; typed?: string; want: string[] }[] = [
    { name: "prefilled value shows the newest five", want: newestFive },
    {
      name: "typed prefix keeps matching directories",
      typed: path.join(workspace, "recent-"),
      want: newestFive,
    },
    {
      name: "typed longer prefix keeps one directory",
      typed: directories[3],
      want: [directories[3]],
    },
    {
      name: "typed prefix without match hides the group",
      typed: path.join(workspace, "missing"),
      want: [],
    },
  ]
  for (const item of cases) {
    if (item.typed === undefined) await directory.click()
    else await directory.fill(item.typed)
    if (item.want.length === 0) {
      await expect(page.getByText("没有匹配的子目录")).toBeVisible()
      await expect(getRecentGroup(page), item.name).toHaveCount(0)
    } else
      await expect
        .poll(
          async () =>
            await getRecentGroup(page).getByRole("option").allInnerTexts(),
          { message: item.name }
        )
        .toEqual(item.want)
  }

  // 3. 点最近用过的一项：直接填入这个路径并关闭下拉，发送时不再解析目录。
  await directory.fill(path.join(workspace, "recent-"))
  await getRecentGroup(page)
    .getByRole("option", { name: directories[3], exact: true })
    .click()
  await expect(directory).toHaveValue(directories[3])
  await expect(page.getByRole("listbox")).toHaveCount(0)
  const resolveCount = requests.filter(
    (request) => request.method === "executor/resolveDirectory"
  ).length
  await startConversationAtCurrentLocation(page, "点选最近目录")
  expect(
    requests.filter((request) => request.method === "executor/resolveDirectory")
  ).toHaveLength(resolveCount)
  const saved = await fixture.executorSettings(page.url().split("/c/")[1])
  expect(saved.workspace_directories?.local).toBe(directories[3])
})

test("recent_conversations_failure_falls_back_to_default_directory", async ({
  page,
  fixture,
}) => {
  // 1. 先在另一个页面建一个非默认目录的对话。
  const workspace = fixture.state.workspaceDirectory
  const setupPage = await page.context().newPage()
  await fixture.openApp(setupPage)
  await startConversationIn(
    setupPage,
    "local",
    path.join(workspace, "manual"),
    "最近失败来源"
  )
  await setupPage.close()

  // 2. 最近对话请求失败：目录框回到 Executor 的默认根目录，不显示「最近用过」，子目录候选照常。
  const recentList = await failConversationList(page, 50)
  await fixture.openApp(page)
  await recentList.injected
  const directory = getDirectory(page)
  await expect(directory).toHaveValue("")
  await expect(directory).toHaveAttribute("placeholder", workspace)
  await directory.fill(workspace + "/p")
  await expect(
    page.getByRole("option", { name: "projects/", exact: true })
  ).toBeVisible()
  await expect(getRecentGroup(page)).toHaveCount(0)
  await expect(page.getByRole("alert")).toHaveCount(0)
})

test("directory_dropdown_opens_upward_on_first_open_in_short_viewport", async ({
  page,
  fixture,
}) => {
  // 1. 准备一个有 12 个子目录的目录，候选多到输入框下方放不下。
  const parent = path.join(fixture.state.workspaceDirectory, "upward")
  for (let index = 1; index <= 12; index++)
    await mkdir(path.join(parent, `child-${index}`), { recursive: true })

  // 2. 窗口 1280×720，新对话页第一次打开目录下拉：先显示加载行，候选到达后翻到输入框上方。
  await page.setViewportSize({ width: 1280, height: 720 })
  await fixture.openApp(page)
  await chooseDefaultWorkLocation(page)
  await getDirectory(page).fill(parent + "/")
  await expect(
    page.getByRole("option", { name: "child-1/", exact: true })
  ).toBeVisible()
  await expect(page.locator('[data-slot="combobox-content"]')).toHaveAttribute(
    "data-side",
    "top"
  )
})
