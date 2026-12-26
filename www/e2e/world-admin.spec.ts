import { expect, test } from "./fixture"

test("a removed World node can rejoin using a fresh invitation", async ({
  page,
  fixture,
}) => {
  await fixture.withWorldRuntime(async (world) => {
    const api = world.url + "/world/v1/admin/"
    const headers = { Authorization: "Bearer " + world.adminToken }
    const members = await page.request.get(api + "nodes", { headers })
    const node = (await members.json()).find(
      (n: { node_name: string }) => n.node_name === "b"
    )
    await page.goto(world.url + "/web/v1/#token=" + world.token)
    await page.getByRole("link", { name: "联系人", exact: true }).click()
    await page
      .getByRole("textbox", { name: "联系人地址" })
      .fill("colleague@home.test")
    await page.getByRole("button", { name: "打开联系人" }).click()
    expect(
      (
        await page.request.post(api + "nodes/" + node.node_id + "/revoke", {
          headers,
        })
      ).status()
    ).toBe(204)
    const composer = page.getByRole("textbox", { name: "消息", exact: true })
    await composer.fill("请确认收到。")
    await composer.press("Enter")
    const error = page.getByText("本机已被移出域，请使用新入网码重新加入。")
    await expect(error).toBeVisible()
    await page.getByRole("link", { name: "本机节点" }).click()
    const section = page.getByRole("region", { name: "本机节点", exact: true })
    await expect(section.getByText("已被 home.test 移出")).toBeVisible()
    const join = section.getByRole("button", { name: "重新加入" })
    await join.click()
    const dialog = page.getByRole("dialog", { name: "重新加入" })
    const issued = await page.request.post(api + "tokens", {
      headers,
      data: { owner: "team", expires_at: Date.now() + 60000 },
    })
    await dialog.getByLabel("入网码").fill((await issued.json()).token)
    await dialog.getByRole("button", { name: "加入并重启" }).click()
    await page
      .getByRole("alertdialog")
      .getByRole("button", { name: "保存并重启" })
      .click()
    await expect(
      section.getByText("b@home.test", { exact: true })
    ).toBeVisible()
    await expect(section.getByText(/已连接/)).toBeVisible()
  })
})
