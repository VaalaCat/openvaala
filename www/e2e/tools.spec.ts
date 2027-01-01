import { writeFile } from "node:fs/promises"
import { join } from "node:path"
import {
  expandTurnProcess,
  expect,
  getMessages,
  startConversation,
  test,
} from "./fixture"

test("single_tool_debug_keeps_call_result_association_and_disclosure_independent", async ({
  page,
  fixture,
}) => {
  // 1. 单个工具也有聚合标题，成员、参数和输出分层默认收起。
  await page.context().grantPermissions(["clipboard-read", "clipboard-write"])
  let resumeCopy: (() => void) | undefined
  await page.routeWebSocket(/\/api\/v1\/openvaala/, (socket) => {
    const server = socket.connectToServer()
    const deferred: (string | Buffer)[] = []
    server.onMessage((frame) => {
      if (resumeCopy) {
        deferred.push(frame)
        return
      }
      socket.send(frame)
      const { method, params } = JSON.parse(frame.toString())
      const call = params?.item?.tool_call
      if (method !== "item/completed" || call?.name !== "copy_file") return
      resumeCopy = () => {
        resumeCopy = undefined
        for (const message of deferred.splice(0)) socket.send(message)
      }
      socket.send(
        JSON.stringify({
          jsonrpc: "2.0",
          method: "item/toolProgress",
          params: {
            ...params,
            tool_progress: {
              call_id: call.call_id,
              stream: "file_copy",
              content: { bytes: 69 * 1024 ** 2, total: 932 * 1024 ** 2 },
            },
          },
        })
      )
    })
  })
  await fixture.replies(
    {
      tool: "bash",
      arguments: JSON.stringify({ command: "printf single-tool-inspection" }),
    },
    { text: "单工具检查完成" }
  )
  await fixture.openApp(page)
  await startConversation(page, "核对单工具调试")
  const turn = getMessages(page).locator("[data-turn-id]").last()
  await expect(turn.getByText("单工具检查完成", { exact: true })).toBeVisible()
  const tool = turn.locator("[data-item-key]").filter({ hasText: "执行" })
  const toggle = tool.locator(
    'button[aria-expanded]:has([data-item-title]):not([tabindex="-1"]):visible'
  )
  const group = turn.locator('[data-anchor-key^="group:"]')
  await expect(group).toBeVisible()
  await expect(group).toContainText("执行 1 次工具")
  await expect(
    group.getByRole("button", { name: "调试信息", exact: true })
  ).toHaveCount(0)
  await expect(toggle).toBeHidden()
  await group
    .locator(
      'button[aria-expanded="false"]:has([data-item-title]):not([tabindex="-1"]):visible'
    )
    .click()
  await expect(toggle).toBeVisible()
  await expect(toggle).toHaveAttribute("aria-expanded", "false")
  // 2. 桌面与窄屏复用同一调试入口，复制的数据包含真实调用与对应结果。
  for (const width of [1280, 390]) {
    await page.setViewportSize({ width, height: 844 })
    await tool.getByRole("button", { name: "调试信息", exact: true }).click()
    const debug = page.locator('[data-debug-kind="item"]')
    await expect(debug).toBeVisible()
    await debug.getByRole("button", { name: "复制", exact: true }).click()
    const data = JSON.parse(
      await page.evaluate(() => navigator.clipboard.readText())
    )
    expect(data.item.kind).toBe("tool_call")
    expect(data.result.kind).toBe("tool_result")
    expect(data.item.tool_call.call_id).toBe(data.result.tool_result.call_id)
    expect(data.item.tool_call.arguments).toContain("single-tool-inspection")
    expect(data).not.toHaveProperty("members")
    await page
      .getByRole("button", { name: "关闭对话详情", exact: true })
      .click()
    const mobile = width === 390
    const drawer = page.getByRole("dialog", { name: "执行", exact: true })
    if (mobile) {
      // 3. 手机通过独立抽屉读详情，不改变过程行的原地展开状态。
      await expect(drawer).toBeHidden()
      await tool
        .locator('button[aria-haspopup="dialog"]:has([data-item-title])')
        .click()
      await expect(drawer).toBeVisible()
      await expect(drawer).toHaveAttribute("data-open", "")
      await expect(drawer).toHaveCSS("transition-duration", "0.25s")
      await expect(drawer.getByText("运行命令", { exact: true })).toBeVisible()
    } else {
      await expect(toggle).toHaveAttribute("aria-expanded", "false")
      await toggle.press("Enter")
    }
    const details = mobile ? drawer : tool
    for (const [button, expected] of [
      ["复制命令", "printf single-tool-inspection"],
      ["复制输出", "single-tool-inspection"],
    ]) {
      await details.getByRole("button", { name: button, exact: true }).click()
      await expect
        .poll(() => page.evaluate(() => navigator.clipboard.readText()))
        .toBe(expected)
    }
    if (mobile) {
      // 4. 静止的手机抽屉仍由 Base UI 跟踪，拖动时移动正文上沿。
      const handle = drawer.locator('[data-slot="drawer-swipe-handle"]')
      const input = await page.context().newCDPSession(page)
      await input.send("Emulation.setTouchEmulationEnabled", { enabled: true })
      await expect
        .poll(() => drawer.evaluate((el) => el.getAnimations().length))
        .toBe(0)
      const bounds = (await handle.boundingBox())!
      const x = Math.round(bounds.x + bounds.width / 2)
      const y = Math.round(bounds.y + bounds.height / 2)
      await input.send("Input.dispatchTouchEvent", {
        type: "touchStart",
        touchPoints: [{ x, y }],
      })
      for (const offset of [12, 24, 36, 48])
        await input.send("Input.dispatchTouchEvent", {
          type: "touchMove",
          touchPoints: [{ x, y: y + offset }],
        })
      await expect
        .poll(() => drawer.evaluate((el) => el.getBoundingClientRect().top))
        .toBeGreaterThan(bounds.y + 6)
      await input.send("Input.dispatchTouchEvent", {
        type: "touchCancel",
        touchPoints: [],
      })
      await page.keyboard.press("Escape")
      await expect(drawer).toBeHidden()

      // 5. 侧栏滑入时点遮罩，不会发出底下的草稿。
      const draft = page.getByRole("textbox", { name: "消息", exact: true })
      await draft.fill("仍在输入框里的草稿")
      const send = (await page
        .getByRole("button", { name: "发送", exact: true })
        .boundingBox())!
      const touch = (
        type: "touchStart" | "touchMove" | "touchEnd",
        x?: number,
        y = 320
      ) =>
        input.send("Input.dispatchTouchEvent", {
          type,
          touchPoints: x === undefined ? [] : [{ x, y }],
        })
      await touch("touchStart", 75)
      await touch("touchMove", 100)
      await touch("touchMove", 270)
      await expect(
        page.locator('[data-conversation-panel="sidebar"][data-panel-preview]')
      ).toBeAttached()
      const sendPoint = {
        x: Math.round(send.x + send.width / 2),
        y: Math.round(send.y + send.height / 2),
      }
      expect(
        await page.evaluate(
          ({ x, y }) =>
            document
              .elementFromPoint(x, y)
              ?.closest("[data-conversation-composer]") !== null,
          sendPoint
        )
      ).toBe(false)
      await touch("touchEnd")
      await touch("touchStart", sendPoint.x, sendPoint.y)
      await touch("touchEnd")
      await expect(draft).toBeVisible()
      await expect(draft).toHaveValue("仍在输入框里的草稿")
      await input.detach()
    } else {
      await toggle.press("Space")
      await expect(toggle).toHaveAttribute("aria-expanded", "false")
    }
  }
  // 6. 长文件名只省略路径，不遮住正在复制的数字、细线或完成后的大小。
  const sourcePath = `${"long-copy-name-".repeat(5)}.log`
  await writeFile(
    join(fixture.state.workspaceDirectory, sourcePath),
    Buffer.alloc(8192)
  )
  await fixture.replies(
    {
      tool: "copy_file",
      arguments: JSON.stringify({
        source_executor: "local",
        source_path: sourcePath,
        target_path: "copied.log",
      }),
    },
    { text: "复制检查完成" }
  )
  await startConversation(page, "核对长路径复制")
  const copyTurn = getMessages(page).locator("[data-turn-id]").last()
  await expect(copyTurn.locator('[data-anchor-key^="group:"]')).toBeVisible()
  await expandTurnProcess(copyTurn)
  const copyRow = copyTurn
    .locator("[data-item-header]")
    .filter({ hasText: sourcePath })
  for (const state of ["running", "succeeded"]) {
    const value =
      state === "running"
        ? copyRow.getByRole("progressbar")
        : copyRow.getByText("8 kB", { exact: true })
    if (state === "succeeded") resumeCopy?.()
    await expect(value).toBeVisible()
    for (const width of [1440, 390]) {
      await page.setViewportSize({ width, height: 844 })
      await expect
        .poll(async () =>
          value.evaluate((el) => {
            const row = el.closest("[data-item-header]")!
            const debug = row.querySelector('button[aria-label="调试信息"]')!
            const route = row.querySelector("[data-item-summary] .text-code")!
            return (
              el.getBoundingClientRect().right <=
                debug.getBoundingClientRect().left &&
              route.getBoundingClientRect().left <
                el.getBoundingClientRect().left &&
              el.clientWidth >= el.scrollWidth
            )
          })
        )
        .toBe(true)
    }
  }
  await expect(copyRow.getByRole("progressbar")).toHaveCount(0)
})
