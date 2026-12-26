import type { Page } from "@playwright/test"
import { ProtocolVersion } from "../src/lib/api/protocol.gen"
import { expect, test, type WebUIFixture } from "./fixture"

// 右下角的 toast 里出现这段文字
async function expectToast(page: Page, text: string) {
  await expect(
    page.getByRole("region", { name: /通知/ }).getByText(text)
  ).toBeVisible()
}

// 经真实 OpenVaala WebSocket 读取或修改配置。
async function callServer<T>(
  fixture: WebUIFixture,
  method: string,
  params: unknown
): Promise<T> {
  const socket = new WebSocket(
    fixture.state.url.replace(/^http/, "ws") +
      "/api/v1/openvaala?token=" +
      encodeURIComponent(fixture.state.token)
  )
  await new Promise((resolve, reject) => {
    socket.onopen = resolve
    socket.onerror = reject
  })
  const call = (id: number, method: string, params: unknown) =>
    new Promise((resolve, reject) => {
      socket.addEventListener("message", function handle(event) {
        const message = JSON.parse(String(event.data))
        if (message.id !== id) return
        socket.removeEventListener("message", handle)
        if (message.error) reject(new Error(JSON.stringify(message.error)))
        else resolve(message.result)
      })
      socket.send(JSON.stringify({ id, method, params }))
    })
  try {
    await call(1, "initialize", {
      client_info: { name: "openvaala-e2e", version: "0" },
      protocol_version: ProtocolVersion,
    })
    return (await call(2, method, params)) as T
  } finally {
    socket.close()
  }
}

async function setDefaultModel(fixture: WebUIFixture, model: string) {
  await callServer(fixture, "config/setDefaultModel", { model })
}

test(
  "provider_create_fetch_set_default_and_delete",
  { tag: "@p1" },
  async ({ page, fixture }) => {
    // 1. 假模型的 /models 列出两个模型；打开设置里的模型服务列表。

    await fixture.models(["e2e-model-a", "e2e-model-b"])
    await fixture.openApp(page)
    await page.getByRole("link", { name: "设置" }).click()
    await page.getByRole("tab", { name: "模型服务" }).click()
    const providersTab = page.getByRole("tab", {
      name: "模型服务",
      selected: true,
    })
    await expect(providersTab).toBeVisible()

    // 2. 新增：填写连接字段，在添加模型页拉取并勾选两项，保存后进入编辑页。
    await page.getByRole("link", { name: "新增", exact: true }).click()
    await page.getByLabel("ID", { exact: true }).fill("e2e-added")
    await page
      .getByLabel("服务地址", { exact: true })
      .fill(fixture.modelBaseURL)
    await page.getByRole("link", { name: "添加模型" }).click()
    await page.getByRole("button", { name: "拉取模型列表" }).click()
    for (const id of ["e2e-model-a", "e2e-model-b"])
      await page.getByRole("checkbox", { name: id }).check()
    await page.getByRole("button", { name: "保存", exact: true }).click()
    await expectToast(page, "已新增模型服务「e2e-added」")
    await expect(
      page.getByRole("heading", { name: "e2e-added" })
    ).toBeAttached()
    await page.getByRole("link", { name: "模型服务", exact: true }).click()
    const addedRow = page.getByRole("link", { name: /e2e-added/ })
    await expect(addedRow).toContainText("2 个模型")

    // 3. 列表页的全局默认模型立即应用。
    await page.getByRole("combobox", { name: "默认模型", exact: true }).click()
    await page.getByRole("option", { name: /e2e-model-a/ }).click()
    await expectToast(page, "默认模型改成了 e2e-added/e2e-model-a")
    await expect(addedRow).toContainText("默认")

    // 4. 删除：进编辑页，点删除行并确认，列表里没有它了。
    await addedRow.click()
    await page.getByRole("button", { name: "删除", exact: true }).click()
    const confirm = page.getByRole("alertdialog", {
      name: "删除模型服务「e2e-added」？",
    })
    await confirm.getByRole("button", { name: "删除", exact: true }).click()
    await expectToast(page, "已删除模型服务「e2e-added」")
    await expect(providersTab).toBeVisible()
    await expect(addedRow).toHaveCount(0)

    // 5. 把默认模型显式写回 local/default，后面的用例不靠「只剩 local 时自动回落」。
    await setDefaultModel(fixture, "local/default")
  }
)
