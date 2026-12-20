import { expect, test } from "./fixture"

for (const hosted of [false, true])
  test(`route error offers native recovery only in the app host: ${hosted}`, async ({
    page,
    fixture,
  }) => {
    const calls: unknown[][] = []
    if (hosted) {
      await page.exposeFunction("recordHostCall", (...args: unknown[]) => {
        calls.push(args)
      })
      await page.addInitScript(() => {
        Object.assign(window, {
          mygo: {
            on: () => () => {},
            async call(method: string, ...args: unknown[]) {
              if (method === "openvaalaApp.GetBootstrap")
                throw new Error("bootstrap unavailable")
              await Reflect.get(window, "recordHostCall")(method, ...args)
            },
          },
        })
      })
    }
    await page.route(/\/assets\/world-admin-[\w-]+\.js$/, (route) =>
      route.fulfill({
        contentType: "text/javascript",
        body: 'export function WorldAdminPage() { throw new Error("Page crashed") }',
      })
    )
    await page.goto(fixture.state.url + "/web/v1/world/admin")
    await expect(page.getByText("Page crashed")).toBeVisible()
    const nativeButton = page.getByRole("button", { name: "切回原生模式" })
    if (!hosted) {
      await expect(nativeButton).toHaveCount(0)
      return
    }
    await nativeButton.click()
    await expect
      .poll(() => calls)
      .toEqual([["openvaalaApp.SetPreference", { uiMode: "native" }]])
  })
