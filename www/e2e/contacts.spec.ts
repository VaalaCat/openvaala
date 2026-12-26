import type { Page } from "@playwright/test"
import { expect, getMessageScroller, test } from "./fixture"

test("sends and replies across two World domains", async ({
  page,
  fixture,
}) => {
  const alicePage = page
  const bobPage = await page.context().newPage()
  async function openPeer(tab: Page, url: string, token: string, peer: string) {
    await tab.goto(url + "/web/v1/#token=" + token)
    await tab.getByRole("link", { name: "联系人", exact: true }).click()
    await tab.getByRole("textbox", { name: "联系人地址" }).fill(peer)
    await tab.getByRole("button", { name: "打开联系人" }).click()
    await expect(tab).toHaveURL((url) => url.searchParams.get("peer") === peer)
  }
  async function send(tab: Page, body: string) {
    const composer = tab.getByRole("textbox", { name: "消息", exact: true })
    await composer.fill(body)
    await composer.press("Enter")
  }
  await fixture.withWorldRuntime(
    async (alice) => {
      await fixture.withWorldRuntime(
        async (bob) => {
          for (const [local, peer] of [
            [alice, bob],
            [bob, alice],
          ]) {
            const path = "/world/v1/admin/domains"
            const remote = await page.request.get(peer.url + path, {
              headers: { Authorization: "Bearer " + peer.adminToken },
            })
            const imported = await page.request.post(local.url + path, {
              headers: { Authorization: "Bearer " + local.adminToken },
              data: { card: (await remote.json()).self_card },
            })
            expect([200, 201]).toContain(imported.status())
          }
          await openPeer(alicePage, alice.url, alice.token, "bob@partner.test")
          await openPeer(bobPage, bob.url, bob.token, "alice@home.test")
          await send(alicePage, "请确认收到。")
          await expect(
            getMessageScroller(bobPage).getByText("请确认收到。", {
              exact: true,
            })
          ).toBeVisible()
          await send(bobPage, "已收到，会按这个话题回复。")
          await expect(
            getMessageScroller(alicePage).getByText(
              "已收到，会按这个话题回复。",
              { exact: true }
            )
          ).toBeVisible()
        },
        { nodeName: "bob", domainName: "partner.test", publicDefault: true }
      )
    },
    { nodeName: "alice" }
  )
})
