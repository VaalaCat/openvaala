import { writeFile } from "node:fs/promises"
import path from "node:path"
import type { Locator, Page } from "@playwright/test"
import {
  captureExternalUI,
  chooseExternalModel,
  expect,
  getMessages,
  openRightPanel,
  openTurnRaw,
  recordRequests,
  startConversation,
  test,
} from "./fixture"

// 子 Agent 的标签页面板：开在主对话右边的新区域里，是最后一个标签页面板
function getSubAgentPanel(page: Page): Locator {
  return page.locator('.flexlayout__tab[role="tabpanel"]').last()
}

test("external_autonomous_turn_renders_without_a_user_message", async ({
  page,
  fixture,
}) => {
  const gate = path.join(
    fixture.state.workspaceDirectory,
    "autonomous-turn-gate"
  )
  await fixture.withExternalAgent(
    ["-prompt=autonomous", "-autonomous-turn-gate=" + gate],
    async () => {
      await fixture.openApp(page)
      await chooseExternalModel(page)
      try {
        await startConversation(page, "启动后台任务")
        const messages = getMessages(page)
        const turns = messages.locator("[data-turn-id]")
        const reply = page.getByText("Background job completed.", {
          exact: true,
        })
        const autonomousTurn = turns.filter({ has: reply })
        await expect(autonomousTurn).toBeVisible()
        await expect(
          autonomousTurn.getByText("运行中", { exact: true })
        ).toBeVisible()
        await expect(
          autonomousTurn.getByRole("button", { name: "复制消息" })
        ).toHaveCount(0)
        await expect(turns).toHaveCount(2)

        await writeFile(gate, "")
        await expect(autonomousTurn.getByText(/^已完成/)).toBeVisible()
        await expect(
          autonomousTurn.getByText("运行中", { exact: true })
        ).toHaveCount(0)
        await expect(reply).toBeVisible()
      } finally {
        await writeFile(gate, "")
      }
    }
  )
})

test("external_spawn_waits_for_arguments_and_shows_success_or_failure", async ({
  page,
  fixture,
}) => {
  const gate = path.join(fixture.state.workspaceDirectory, "spawn-card-gate")
  await fixture.withExternalAgent(
    ["-prompt=spawn", "-tool-result-gate=" + gate],
    async () => {
      await fixture.openApp(page)
      await page.getByLabel("模型", { exact: true }).first().click()
      await page
        .getByRole("group")
        .filter({ has: page.getByText("claude-code", { exact: true }) })
        .last()
        .getByRole("option")
        .first()
        .click()
      try {
        await startConversation(page, "委派审查")
        const messages = getMessages(page)
        const pendingGroup = messages.getByRole("button", { name: /正在委派/ })
        await expect(pendingGroup).toBeVisible()
        await expect(messages).not.toContainText(
          /claude-code|local\/default|acp-review/
        )
        await captureExternalUI(page, "acp-spawn-running")
        await pendingGroup.click()
        await expect(
          messages.getByText("正在委派", { exact: true }).last()
        ).toBeVisible()
        await expect(messages).not.toContainText(
          /claude-code|local\/default|acp-review/
        )

        await writeFile(gate, "")
        const success = messages
          .locator('[data-tool-state="succeeded"]')
          .filter({ hasText: "acp-review" })
        await expect(success).toContainText(
          /default\s*local\/default\s*acp-review/
        )
        const failure = messages
          .locator('[data-tool-state="failed"]')
          .filter({ hasText: "acp-invalid-model" })
        await expect(failure).toContainText(
          /claude-code\s*local\/default\s*acp-invalid-model/
        )
        await expect(failure.getByRole("img", { name: "失败" })).toBeVisible()
        await failure
          .getByRole("button", { name: /委派任务/ })
          .filter({ hasText: "委派任务" })
          .click()
        await expect(
          failure.getByText("model local/default does not belong to this agent")
        ).toBeVisible()
        await expect(
          failure.getByText("ACP tool call failed", { exact: true })
        ).toBeVisible()
        await captureExternalUI(page, "acp-spawn-completed")
      } finally {
        await writeFile(gate, "")
      }
    },
    false,
    "claude-code"
  )
})

test("persisted_agents_remain_visible_when_conversation_cannot_reopen", async ({
  page,
  fixture,
}) => {
  // 1. 先保存一条子 Agent 记录，等它完成任务。
  await fixture.replies({
    tool: "spawn_agent",
    arguments: JSON.stringify({
      task_name: "history-helper",
      message: "检查目录",
    }),
  })
  await fixture.openApp(page)
  await startConversation(page, "查看历史 Agent")
  await openRightPanel(page)
  await page.getByRole("tab", { name: "Agent", exact: true }).click()
  const row = page
    .getByRole("tabpanel", { name: "Agent", exact: true })
    .getByRole("link", { name: /history-helper/ })
  await expect(row).toContainText("空闲")
  // 2. 重开对话时工作目录已不存在；持久记录仍由真实的 session/list 提供。
  await page.routeWebSocket(/\/api\/v1\/openvaala/, (socket) => {
    const server = socket.connectToServer()
    socket.onMessage((frame) => {
      const rpc = JSON.parse(String(frame))
      if (rpc.method === "conversation/open") {
        socket.send(
          JSON.stringify({
            jsonrpc: "2.0",
            id: rpc.id,
            error: {
              code: -32000,
              message: "executor local: no such file or directory",
            },
          })
        )
      } else server.send(frame)
    })
  })
  await page.reload()
  await expect(row).toBeVisible()
  await expect(row).not.toContainText("空闲")
})

test(
  "sub_agent_appears_in_tree_and_opens_read_only",
  { tag: "@p1" },
  async ({ page, fixture }) => {
    // 1. 主 Agent 调 spawn_agent 委派 helper，之后主 Agent 和子 Agent 的请求都回 ok。
    await fixture.replies({
      tool: "spawn_agent",
      arguments: JSON.stringify({
        task_name: "helper",
        message: "帮主 Agent 看一下",
      }),
    })
    await fixture.openApp(page)
    await startConversation(page, "派一个子 Agent")
    await expect(
      getMessages(page).getByText("ok", { exact: true }).first()
    ).toBeVisible()
    await openTurnRaw(getMessages(page).locator("[data-turn-id]").last())
    // 2. 右栏「Agent」页签的树里出现 helper，等它跑完。
    await page.getByRole("tab", { name: "Agent", exact: true }).click()
    const helper = page
      .getByRole("tabpanel", { name: "Agent", exact: true })
      .getByRole("link", { name: /helper/ })
    await expect(helper).toBeVisible()
    await expect(helper).toContainText("空闲")
    // 3. 点进去：子 Agent 在主对话旁边开成只读的新标签页（没有输入框），主对话的标签页和输入框仍在；
    //    主对话的消息区里有任务摘要和好几条 ok，子 Agent 的消息区里是委派的消息和子 Agent 唯一的一条回复。
    await helper.click()
    await expect(page).toHaveURL(/\/sessions\/[^/]+$/)
    const subAgent = getSubAgentPanel(page)
    await expect(subAgent.getByRole("textbox", { name: "消息" })).toHaveCount(0)
    await expect(
      getMessages(page).getByText("派一个子 Agent", { exact: true })
    ).toBeVisible()
    const messages = subAgent.getByRole("region", { name: "消息" })
    await expect(messages.getByText("帮主 Agent 看一下")).toBeVisible()
    await expect(messages.getByText("帮主 Agent 看一下")).toHaveCSS(
      "mask-image",
      "none"
    )
    await expect(
      messages.getByRole("button", { name: /^展开(?:\s|$)/ })
    ).toHaveCount(0)
    await expect(messages.getByText("ok", { exact: true })).toHaveCount(1)
    await expect(messages.getByText("ok", { exact: true })).toBeVisible()
    await page.getByRole("tab", { name: "调试", exact: true }).click()
    await expect(
      page.getByText("选择一条记录查看调试数据", { exact: true })
    ).toBeVisible()
    await expect(page.locator("[data-debug-kind]")).toHaveCount(0)
  }
)

test("long_agent_letters_preview_four_lines_with_fade_and_keep_expanded_content", async ({
  page,
  fixture,
}) => {
  const letter =
    Array.from(
      { length: 12 },
      (_, index) => `来信第${index + 1}行：核对结果与后续操作。`
    ).join("\n") + "\n\n![来信图片](https://preview.test/letter-preview.png)"
  await page.route("**/letter-preview.png", (route) =>
    route.fulfill({
      contentType: "image/png",
      body: Buffer.from(
        "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jewoAAAAASUVORK5CYII=",
        "base64"
      ),
    })
  )
  await fixture.replies({
    tool: "spawn_agent",
    arguments: JSON.stringify({ task_name: "letter-helper", message: letter }),
  })
  await fixture.openApp(page)
  await startConversation(page, "发送长来信")
  await openRightPanel(page)
  await page.getByRole("tab", { name: "Agent" }).click()
  const helper = page
    .getByRole("tabpanel", { name: "Agent" })
    .getByRole("link", { name: /letter-helper/ })
  await expect(helper).toContainText("空闲")
  await helper.click()
  const subAgent = getSubAgentPanel(page)
  await expect(subAgent.getByRole("textbox", { name: "消息" })).toHaveCount(0)
  const messages = subAgent.getByRole("region", { name: "消息" })
  const expand = messages.getByRole("button", { name: /^展开(?:\s|$)/ })
  await expect(expand).toBeVisible()
  const preview = messages.locator("p").filter({ hasText: letter }).first()
  await expect(preview).toHaveCSS("font-size", "14px")
  await expect(preview).toHaveCSS("line-height", "24px")
  const letterItem = preview.locator("xpath=ancestor::*[@data-item-key][1]")
  const markdown = letterItem.locator(".markdown-view")
  await expect(markdown).toHaveCount(0)
  const sender = messages
    .getByRole("link", { name: "主 Agent", exact: true })
    .last()
  await expect(sender).toBeVisible()
  // 浅色宽屏和深色窄屏各走一遍：预览行数、遮罩和层级颜色随版式、配色变化。
  for (const { colorScheme, width } of [
    { colorScheme: "light", width: 1280 },
    { colorScheme: "dark", width: 390 },
  ] as const) {
    await page.emulateMedia({ colorScheme })
    await page.setViewportSize({ width, height: 844 })
    await expect(preview).toHaveCSS("height", "96px")
    await expect(preview).toHaveCSS("mask-image", /linear-gradient/)
    expect(await preview.evaluate((node) => node.scrollHeight)).toBeGreaterThan(
      96
    )
    // 来信预览与来源各用次要层级，普通助手正文不随之变淡。
    await page.mouse.move(width - 4, 4)
    const previewColor = await preview.evaluate(
      (node) => getComputedStyle(node).color
    )
    const sourceColor = await sender.evaluate(
      (node) => getComputedStyle(node).color
    )
    const bodyColor = await messages
      .getByText("ok", { exact: true })
      .evaluate((node) => getComputedStyle(node).color)
    expect(previewColor).not.toBe(bodyColor)
    expect(sourceColor).not.toBe(bodyColor)
    expect(previewColor).not.toBe(sourceColor)
    await sender.hover()
    await expect(preview).toHaveCSS("color", previewColor)
    await expect(sender).not.toHaveCSS("color", sourceColor)
    await expand.click()
    await expect(preview).toBeHidden()
    await expect(preview).toHaveCSS("mask-image", "none")
    await expect(markdown).toBeVisible()
    await expect(markdown).toHaveCSS("mask-image", "none")
    await expect(markdown).toContainText("来信第12行")
    await expect(markdown).toHaveCSS("color", bodyColor)
    await expect(sender).toBeVisible()
    const mountedMarkdown = await markdown.elementHandle()
    await markdown
      .getByRole("button", { name: "预览图片 来信图片", exact: true })
      .click()
    const imageDialog = page.getByRole("dialog", {
      name: "图片预览",
      exact: true,
    })
    await expect(imageDialog.locator("img")).toHaveJSProperty("naturalWidth", 1)
    await page.keyboard.press("Escape")
    await expect(imageDialog).toBeHidden()
    await messages.getByRole("button", { name: /^收起(?:\s|$)/ }).click()
    await expect(expand).toBeVisible()
    await expect(markdown).toBeHidden()
    expect(await mountedMarkdown!.evaluate((node) => node.isConnected)).toBe(
      true
    )
  }
  await expect(messages.getByText("ok", { exact: true })).toBeVisible()
})

test("external_background_labels_session_menu_and_detach", async ({
  page,
  fixture,
}) => {
  await fixture.withExternalAgent([], async () => {
    const requests = recordRequests(page)
    await fixture.replies({
      tool: "spawn_agent",
      arguments: JSON.stringify({
        agent_name: "codex-acp",
        task_name: "workspace-review",
        message: "检查目录",
        labels: { role: "review", area: "workspace" },
        background: true,
      }),
    })
    await fixture.openApp(page)
    await startConversation(page, "派一个后台会话")
    await openRightPanel(page)
    await page.getByRole("tab", { name: "Agent", exact: true }).click()
    const tree = page.getByRole("tabpanel", { name: "Agent", exact: true })
    const background = tree.getByRole("button", { name: "1 个后台 Agent" })
    await background.click()
    await expect(background).toHaveCSS("background-color", "rgba(0, 0, 0, 0)")
    const row = tree.getByRole("link", { name: /workspace-review/ })
    await expect(row).toContainText("area=workspace role=review")
    await row.focus()
    await expect(
      tree.getByRole("button", { name: "更多", exact: true })
    ).toHaveCount(0)
    const sourceURL = page.url()
    await row.click()
    const tab = page
      .locator(".flexlayout__tab_button")
      .filter({ hasText: "workspace-review" })
    await tab.click({ button: "right" })
    await page.getByRole("menuitem", { name: "重载 Agent" }).click()
    await expect
      .poll(() => requests.filter(({ method }) => method === "session/reload"))
      .toHaveLength(1)
    await expect(page.getByRole("menu")).toBeHidden()
    await row.click({ button: "right" })
    await expect(
      page.getByRole("menuitem", { name: "重载 Agent" })
    ).toBeVisible()
    await captureExternalUI(page, "session-menu")
    await page.getByRole("menuitem", { name: "转为独立对话" }).click()
    await expect(row.locator(".lucide-arrow-up-right")).toBeAttached()
    await expect(row).not.toContainText("codex-acp")
    await expect
      .poll(() =>
        row
          .getByText("workspace-review", { exact: true })
          .evaluate((name) => name.scrollWidth <= name.clientWidth)
      )
      .toBe(true)
    await captureExternalUI(page, "agents-tree")
    await expect(page.getByRole("link", { name: "打开独立对话" })).toBeVisible()
    await row.click({ button: "right" })
    await expect(page.getByRole("menu")).toBeHidden()
    await row.click()
    await expect(page).toHaveURL(/\/c\/[^/]+$/)
    await expect(page).not.toHaveURL(sourceURL)
  })
})

test("stopped_native_task_keeps_agent_name", async ({ page, fixture }) => {
  await fixture.replies({
    tool: "spawn_agent",
    arguments: JSON.stringify({ task_name: "检查目录", message: "查看目录" }),
  })
  await fixture.openApp(page)
  await startConversation(page, "派一个原生会话")
  await openRightPanel(page)
  await page.getByRole("tab", { name: "Agent", exact: true }).click()
  const row = page
    .getByRole("tabpanel", { name: "Agent", exact: true })
    .getByRole("link", { name: /检查目录/ })
  await expect(row).toContainText("空闲")
  // 重开页面时，订阅快照中有一条已停止的原生子会话。
  await page.routeWebSocket(/\/api\/v1\/openvaala/, (socket) => {
    const server = socket.connectToServer()
    const subscriptions = new Set<number>()
    socket.onMessage((frame) => {
      const rpc = JSON.parse(String(frame))
      if (rpc.method === "conversation/subscribe") subscriptions.add(rpc.id)
      server.send(frame)
    })
    server.onMessage((frame) => {
      const rpc = JSON.parse(String(frame))
      if (subscriptions.delete(rpc.id) && rpc.result) {
        for (const info of rpc.result.sessions) {
          if (info.session.task_name === "检查目录") info.state = "stopped"
        }
        socket.send(JSON.stringify(rpc))
      } else socket.send(frame)
    })
  })
  await page.reload()
  await expect(row).toContainText("已停止")
  await expect(row).toContainText("default")
  await captureExternalUI(page, "stopped-native")
})

test("session agent switch confirms ACP and preserves history before first input", async ({
  page,
  fixture,
}) => {
  await fixture.withExternalAgent([], async () => {
    const requests = recordRequests(page)
    await fixture.openApp(page)
    await startConversation(page, "保留这条历史")
    const picker = page.getByLabel("模型", { exact: true }).first()
    await expect(picker).toBeEnabled()
    // 1. 桌面用原模型框跨到 ACP；取消后不能发出切换请求。
    const chooseACP = async () => {
      await picker.click()
      await page
        .getByRole("group")
        .filter({ has: page.getByText("codex-acp", { exact: true }) })
        .last()
        .getByRole("option")
        .first()
        .click()
    }
    const dialog = page.getByRole("alertdialog")
    await chooseACP()
    await expect(dialog).toContainText("交互终端和浏览器不受影响")
    await dialog.getByRole("button", { name: "取消" }).click()
    expect(
      requests.some((request) => request.method === "session/setAgent")
    ).toBe(false)
    await chooseACP()
    await dialog
      .getByRole("button", { name: "切换 Agent", exact: true })
      .click()
    await expect(dialog).toBeHidden()
    await expect(
      getMessages(page).getByText("保留这条历史", { exact: true })
    ).toBeVisible()
    // 2. 手机继续用模型抽屉选择原生模型，零轮反悔时仍保留原始消息。
    await page.setViewportSize({ width: 390, height: 844 })
    await picker.click()
    const drawer = page.getByRole("dialog", { name: "模型", exact: true })
    await drawer
      .getByText("local", { exact: true })
      .locator("..")
      .getByRole("button")
      .first()
      .click()
    await dialog
      .getByRole("button", { name: "切换 Agent", exact: true })
      .click()
    await expect(dialog).toBeHidden()
    await expect(picker).toContainText("default")
    await expect(
      getMessages(page).getByText("保留这条历史", { exact: true })
    ).toBeVisible()
    expect(
      requests.filter((request) => request.method === "session/setAgent")
    ).toHaveLength(2)
    expect(
      requests.filter((request) => request.method === "session/setModel")
    ).toHaveLength(0)
  })
})

test("narrow conversation title follows the bound executor instead of guessing local", async ({
  page,
  fixture,
}) => {
  // 1. 在已有对话中模拟外部驱动绑定到另一台执行器，保留对话的本机默认设置。
  await fixture.openApp(page)
  await startConversation(page, "查看执行位置")
  await expect(getMessages(page).getByText("ok", { exact: true })).toBeVisible()
  await page.setViewportSize({ width: 390, height: 844 })
  await page.routeWebSocket(/\/api\/v1\/openvaala/, (socket) => {
    const server = socket.connectToServer()
    const methods = new Map<number, string>()
    socket.onMessage((frame) => {
      const rpc = JSON.parse(String(frame))
      methods.set(rpc.id, rpc.method)
      server.send(frame)
    })
    server.onMessage((frame) => {
      const rpc = JSON.parse(String(frame))
      if (methods.get(rpc.id) === "executor/list" && rpc.result)
        rpc.result.executors.push({
          id: "studio",
          description: "Studio Mac",
          kind: "ssh",
        })
      if (methods.get(rpc.id) === "conversation/subscribe" && rpc.result)
        rpc.result.sessions[0].session.external = {
          executor_id: "studio",
          agent_type: "acp",
        }
      socket.send(JSON.stringify(rpc))
    })
  })
  // 2. 手机副标题和桌面内联名称来自同一个活动会话。
  await page.reload()
  const header = page.locator("header").filter({ hasText: "Studio Mac" })
  await expect(header).toHaveCSS("height", "48px")
  await page.setViewportSize({ width: 1280, height: 800 })
  await expect(header).toHaveCSS("height", "40px")
})
