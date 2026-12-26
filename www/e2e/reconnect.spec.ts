import { hostname } from "node:os"
import {
  expect,
  getComposer,
  getMessages,
  startConversation,
  test,
} from "./fixture"
import type { WebSocketRoute } from "@playwright/test"

test("manual_reconnect_preserves_content_and_draft", async ({
  page,
  fixture,
}) => {
  // 1. 代理真实 socket，仅在断开后暂停握手；绿色图标悬停仍是 Server。
  let mode: "allow" | "hold" = "allow"
  let liveSocket: WebSocketRoute | undefined
  await page.routeWebSocket(/\/api\/v1\/openvaala/, (socket) => {
    if (mode === "hold") {
      return
    }
    liveSocket = socket
    socket.connectToServer()
  })
  await fixture.openApp(page)
  await startConversation(page, "连接入口检查")
  await expect(getMessages(page).getByText("ok", { exact: true })).toBeVisible()
  const control = page.getByRole("button", {
    name: / (?:已连接|正在连接|已断开)/,
  })
  await expect(control).toHaveAccessibleName(`${hostname()} 已连接`)
  const draft = "断线保留草稿"
  await getComposer(page).fill(draft)

  // 2. 断线只集中到服务器入口，消息／草稿继续可读写，不伪造空列表。
  mode = "hold"
  await liveSocket!.close()
  await expect(control).toHaveAccessibleName(`${hostname()} 已断开，正在重连`)
  await expect(
    page.getByRole("img", { name: "已断开，正在重连" })
  ).toBeVisible()
  await expect(getComposer(page)).toHaveValue(draft)
  await expect(getMessages(page).getByText("ok", { exact: true })).toBeVisible()
  await expect(page.getByRole("alert")).toHaveCount(0)
  await expect(
    page.getByRole("button", { name: "发送", exact: true })
  ).toBeDisabled()
  await control.click()
  const selectedServer = page.getByRole("menuitemradio", { checked: true })
  const address = new URL(fixture.state.url).host
  await expect(selectedServer).toHaveAccessibleName(
    `${hostname()} ${address} 已断开`
  )
  mode = "allow"
  await selectedServer.click()
  await expect(control).toHaveAccessibleName(`${hostname()} 已连接`)
  await expect(control).toHaveAttribute("aria-busy", "false")
  await expect(getComposer(page)).toHaveValue(draft)
  await expect(
    page.getByRole("button", { name: "发送", exact: true })
  ).toBeEnabled()
  await expect(getMessages(page).getByText("ok", { exact: true })).toBeVisible()
})
