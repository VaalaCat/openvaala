import { devices, type Locator, type Page } from "@playwright/test"
import { mkdir, writeFile } from "node:fs/promises"
import path from "node:path"
import {
  test,
  expect,
  chooseDefaultWorkLocation,
  getComposer,
  getNewConversationLink,
  openRightPanel,
  startConversation,
} from "./fixture"

// 截图中的小圆环标出抬起点；不参与命中测试或布局。
async function captureAnchor(
  page: Page,
  button: Locator,
  point: { x: number; y: number },
  name: string
) {
  const dir = process.env.OPENVAALA_WEB_FILE_ARTIFACTS
  if (!dir) return
  await button.hover()
  const mark = await page.evaluateHandle(({ x, y }) => {
    const el = document.createElement("div")
    el.style.cssText = `position:fixed;pointer-events:none;z-index:9999;border:2px solid #ef6c26;border-radius:50%;width:10px;height:10px;left:${x - 5}px;top:${y - 5}px`
    document.body.append(el)
    return el
  }, point)
  await page.screenshot({
    animations: "disabled",
    path: path.join(dir, `anchor-${name}.png`),
  })
  await mark.evaluate((el) => el.remove())
}

test("mouse selection actions follow the release point", async ({
  page,
  fixture,
}) => {
  await page.setViewportSize({ width: 1280, height: 1000 })
  const line = "先检查配置文件中的监听地址，再确认启动参数和日志目录。"
  const long = "发布前需要核对工作区、服务地址和依赖版本，".repeat(8)
  const file = "review-notes.txt"
  await writeFile(
    path.join(fixture.state.workspaceDirectory, file),
    [line, "核对完成后，再运行测试。"].join("\n")
  )
  await fixture.replies({
    text: `## 发布检查\n\n${line}\n\n${long}\n\n| 检查步骤 | 检查结果 |\n| --- | --- |\n| ${Array(7).fill("核对配置").join("<br>")} | 已完成 |`,
  })
  await fixture.openApp(page)
  await startConversation(page, "请说明发布前的检查步骤。")
  const paragraph = page
    .locator(".markdown-view")
    .getByText(line, { exact: true })
  const wrapped = page
    .locator(".markdown-view")
    .getByText(long, { exact: true })
  for (const mode of [
    "forward",
    "reverse",
    "multiline",
    "edge",
    "far-right",
    "far-below",
    "editor",
    "editor-far",
  ]) {
    let text = mode === "multiline" || mode === "edge" ? wrapped : paragraph
    if (mode === "editor") {
      await openRightPanel(page)
      await page.getByRole("tab", { name: "文件", exact: true }).click()
      await page.getByRole("button", { name: file, exact: true }).click()
      text = page.locator(".file-editor .cm-line:visible").first()
    }
    if (mode === "far-below")
      text = page.getByRole("cell", { name: "已完成", exact: true })
    if (mode === "editor-far")
      text = page.locator(".file-editor .cm-line:visible").last()
    await text.scrollIntoViewIfNeeded()
    const { start, end } = await text.evaluate((el, mode) => {
      getSelection()?.removeAllRanges()
      const range = document.createRange()
      range.selectNodeContents(el.firstChild!)
      const rects = Array.from(range.getClientRects()).filter(
        (r) => r.width > 0
      )
      const first = rects[0],
        last = mode === "multiline" ? rects.at(-1)! : first
      const start = { x: first.left + 2, y: (first.top + first.bottom) / 2 }
      const end = {
        x: mode === "edge" ? first.right - 2 : last.left + 130,
        y: (last.top + last.bottom) / 2,
      }
      if (mode === "far-right" || mode === "editor-far")
        end.x = first.right + 110
      if (mode === "far-below") {
        end.y = el.getBoundingClientRect().bottom - 2
        end.x = first.right - 1
      }
      if (mode === "editor-far") end.y += 95
      return mode === "reverse" ? { start: end, end: start } : { start, end }
    }, mode)
    await page.mouse.move(start.x, start.y)
    await page.mouse.down()
    await page.mouse.move(end.x, end.y, { steps: 8 })
    await page.mouse.up()
    const button = page.getByRole("button", {
      name: mode.startsWith("editor") ? "评论" : "引用",
      exact: true,
    })
    await expect(button, mode).toBeVisible()
    const box = (await button.boundingBox())!
    const rect = await page.evaluate(() =>
      getSelection()!.getRangeAt(0).getBoundingClientRect().toJSON()
    )
    if (mode === "far-right" || mode === "editor-far")
      expect(end.x - rect.right).toBeGreaterThan(80)
    if (mode === "far-below" || mode === "editor-far")
      expect(end.y - rect.bottom).toBeGreaterThan(40)
    const x = Math.max(rect.left, Math.min(end.x, rect.right)),
      y = Math.max(rect.top, Math.min(end.y, rect.bottom))
    expect(
      Math.abs((mode === "edge" ? box.x + box.width + 8 : box.x - 8) - x)
    ).toBeLessThan(2)
    expect(Math.abs(box.y - y - 8)).toBeLessThan(2)
    await captureAnchor(page, button, end, mode)
    if (mode === "forward") {
      await button.click()
      const comment = (await page
        .getByRole("group", { name: "添加评论", exact: true })
        .boundingBox())!
      expect(comment.x).toBeCloseTo(box.x, 0)
      expect(comment.y).toBeCloseTo(box.y, 0)
    }
    await page.keyboard.press("Escape")
  }
})

test("file reference headers keep path, executor and action on one line", async ({
  page,
  fixture,
}) => {
  await fixture.openApp(page)
  await startConversation(page, "检查文件引用标题")
  const conversation = page.url().split("/c/")[1]
  const file = "infrastructure/deploy/production/scripts/bootstrap.sh"
  const executor = "production-eu-west-runner"
  await fixture.submitInput(conversation, [
    {
      kind: "reference",
      reference: {
        source: {
          kind: "file",
          location: {
            path: file,
            executor_id: executor,
            conversation_id: conversation,
            session_id: conversation,
          },
          start_line: 13,
          end_line: 21,
          ref: "worktree",
          uri: `file:///workspace/${file}#L13:21`,
        },
        excerpt: "set -eu\nexec ./scripts/start.sh",
        comment: "核对启动参数",
      },
    },
  ])
  await page
    .getByRole("button", { name: "bootstrap.sh:13-21", exact: true })
    .click()
  const preview = page.locator('[data-slot="reference-preview"]')
  const jump = preview.getByRole("button", { name: "跳到原文" })
  await expect(preview).toContainText(`${file}:13-21@${executor}`)
  for (const target of [
    preview.getByTitle(`${file}:13-21`, { exact: true }),
    preview.getByTitle(executor, { exact: true }),
  ]) {
    const box = (await target.boundingBox())!,
      button = (await jump.boundingBox())!
    expect(box.height).toBe(20)
    expect(await target.evaluate((el) => el.clientWidth < el.scrollWidth)).toBe(
      true
    )
    expect(box.y + box.height / 2).toBeCloseTo(button.y + button.height / 2, 0)
    expect(box.x + box.width).toBeLessThanOrEqual(button.x)
  }
  await expect(preview.locator("blockquote")).toHaveCSS("font-style", "normal")
  const dir = process.env.OPENVAALA_WEB_FILE_ARTIFACTS
  if (dir)
    for (const colorScheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme })
      await page.screenshot({
        animations: "disabled",
        path: path.join(dir, `long-file-header-${colorScheme}.png`),
      })
    }
})

test("composer aligns single and wrapped reference chips with the text", async ({
  page,
  fixture,
}) => {
  const name = "session-reference-selection-example.txt"
  await writeFile(
    path.join(fixture.state.workspaceDirectory, name),
    "line one\nline two"
  )
  await fixture.replies({ text: "准备好了" })
  await fixture.openApp(page)
  await startConversation(page, "检查引用排布")
  await openRightPanel(page)
  await page.getByRole("tab", { name: "文件", exact: true }).click()
  await page.getByRole("button", { name, exact: true }).click()
  const editor = page.locator(".file-editor .cm-content:visible")
  const chips = page.getByRole("button", { name: name + ":1", exact: true })
  const dir = process.env.OPENVAALA_WEB_FILE_ARTIFACTS
  for (let i = 0; i < 4; i++) {
    if (i) await page.getByRole("tab", { name, exact: true }).click()
    await editor.press("Control+Home")
    await editor.press("Shift+End")
    if (i === 0) {
      await editor.locator(".cm-line").first().click({ button: "right" })
      await page.getByRole("menuitem", { name: "评论", exact: true }).click()
    } else {
      await page.getByRole("button", { name: "评论", exact: true }).click()
    }
    await page.getByRole("button", { name: "确认", exact: true }).click()
    await expect(chips).toHaveCount(i + 1)
    if (i !== 0 && i !== 3) continue
    const gaps = await chips.first().evaluate((el) => {
      const group = el.closest('[data-slot="input-group"]')!
      const field = group.querySelector("textarea")!
      const f = field.getBoundingClientRect()
      const g = group.getBoundingClientRect()
      const c = el.parentElement!.getBoundingClientRect()
      const last = group.querySelectorAll('button[aria-label="移除引用"]')
      const bottom =
        last[last.length - 1].parentElement!.getBoundingClientRect().bottom
      const css = getComputedStyle(field)
      return {
        left: c.left - f.left,
        top: c.top - g.top - group.clientTop,
        textTop: f.top + parseFloat(css.paddingTop) - bottom,
        wrap: bottom > c.bottom + 1,
        padding: parseFloat(css.paddingLeft),
      }
    })
    expect(gaps.top).toBe(gaps.padding)
    expect(gaps.left).toBeCloseTo(gaps.padding, 0)
    expect(gaps.textTop).toBeCloseTo(gaps.padding, 0)
    expect(gaps.wrap).toBe(i > 0)
    if (dir) {
      await mkdir(dir, { recursive: true })
      await page.screenshot({
        path: path.join(
          dir,
          i ? "reference-draft-wrapped.png" : "reference-draft.png"
        ),
      })
    }
  }
})

test("reply quote can be cancelled or confirmed with a multiline comment", async ({
  page,
  fixture,
}) => {
  await page.setViewportSize({ width: 900, height: 720 })
  await fixture.replies({ text: "Example reply body" })
  await fixture.openApp(page)
  await startConversation(page, "引用回复文字")
  const reply = page
    .locator(".markdown-view")
    .getByText("Example reply body", { exact: true })
  const quote = page.getByRole("button", { name: "引用", exact: true }),
    comment = page.getByRole("textbox", { name: "添加评论", exact: true }),
    chip = page.getByRole("button", { name: /^Example reply bo…$/ })
  for (const mode of ["escape", "outside", "confirm"]) {
    const bounds = await reply.evaluate((el) => {
      const r = document.createRange()
      r.selectNodeContents(el)
      const b = r.getBoundingClientRect()
      return { x: b.left, y: b.top + b.height / 2, width: b.width }
    })
    await page.mouse.move(bounds.x + 1, bounds.y)
    await page.mouse.down()
    await page.mouse.move(bounds.x + bounds.width - 1, bounds.y, { steps: 8 })
    await page.mouse.up()
    await expect
      .poll(() => page.evaluate(() => window.getSelection()?.toString()))
      .toContain("reply")
    await quote.click()
    await expect(chip).toHaveCount(0)
    await expect(comment).toBeFocused()
    if (mode === "escape") {
      await comment.press("Escape")
    } else if (mode === "outside") {
      await page
        .locator('textarea[data-slot="input-group-control"]:visible')
        .click()
    } else {
      await comment.fill("first")
      const single = (await comment.boundingBox())!
      await comment.press("Shift+Enter")
      await comment.pressSequentially("second")
      await expect(comment).toHaveValue("first\nsecond")
      expect((await comment.boundingBox())!.height).toBeGreaterThan(
        single.height
      )
      await page.setViewportSize({ width: 650, height: 720 })
      await expect(comment).toHaveValue("first\nsecond")
      await comment.press("Enter")
    }
    await expect(comment).toHaveCount(0)
  }
  await expect(chip).toHaveCount(1)
  await page.setViewportSize({ width: 1280, height: 720 })
  await chip.click()
  const preview = page.locator('[data-slot="reference-preview"]')
  await expect(preview.getByText("引用", { exact: true })).toBeVisible()
  await expect(preview.locator("blockquote")).toContainText(
    "Example reply body"
  )
  await comment.fill("1\n2\n3\n4")
  const four = (await comment.boundingBox())!
  await comment.fill("1\n2\n3\n4\n5")
  expect((await comment.boundingBox())!.height).toBe(four.height)
  expect(
    await comment.evaluate((el) => el.scrollHeight > el.clientHeight)
  ).toBe(true)
  const dir = process.env.OPENVAALA_WEB_FILE_ARTIFACTS
  await comment.fill("核对这段说明")
  // 主题切换时控件过渡独立于页面底色；只比较同一主题下已稳定的颜色。
  const surroundingColors = () =>
    page.evaluate(async () => {
      await new Promise(requestAnimationFrame)
      const transitions = document
        .getAnimations()
        .filter((animation) => animation instanceof CSSTransition)
      await Promise.allSettled(
        transitions.map((animation) => animation.finished)
      )
      return [
        ".conversation-list-button[data-active]",
        "header button",
        'form [data-slot="input-group"]',
        'form button[aria-label="移除引用"]',
      ].map((selector) => {
        const el = document.querySelector(selector)!
        const c = getComputedStyle(el)
        return [
          c.color,
          c.backgroundColor,
          c.borderTopColor,
          c.opacity,
          c.boxShadow,
        ]
      })
    })
  for (const scheme of ["light", "dark"] as const) {
    await comment.press("Escape")
    await page.emulateMedia({ colorScheme: scheme })
    await expect
      .poll(() =>
        page.locator("html").evaluate((el) => el.classList.contains("dark"))
      )
      .toBe(scheme === "dark")
    await page.mouse.move(0, 0)
    const closed = await surroundingColors()
    if (dir) {
      await getComposer(page).click()
      await page.mouse.move(0, 0)
      await page.screenshot({
        animations: "disabled",
        path: path.join(dir, `draft-default-${scheme}.png`),
      })
    }
    await chip.click()
    await expect(comment).toBeFocused()
    await page.mouse.move(0, 0)
    await expect.poll(surroundingColors).toEqual(closed)
    if (dir) {
      await preview.getByRole("button", { name: "跳到原文" }).hover()
      await page.screenshot({
        animations: "disabled",
        path: path.join(dir, `reference-reply-preview-${scheme}.png`),
      })
    }
  }
  await comment.press("Escape")
  await fixture.replies({ text: "后续正文。\n\n".repeat(45) + "回复完毕" })
  await getComposer(page).fill("检查引用")
  await getComposer(page).press("Enter")
  const last = page.getByText("回复完毕", { exact: true })
  await expect(last).toBeInViewport()
  await chip.evaluate((el) => el.scrollIntoView({ block: "start" }))
  await expect(reply).not.toBeInViewport()
  const frame = chip.locator("..")
  await expect(frame).toHaveCSS("border-top-width", "1px")
  if (dir)
    for (const scheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme: scheme })
      await chip.hover()
      await page.mouse.move(0, 0)
      await page.screenshot({
        animations: "disabled",
        path: path.join(dir, `history-default-${scheme}.png`),
      })
      await chip.hover()
      await page.screenshot({
        animations: "disabled",
        path: path.join(dir, `history-hover-${scheme}.png`),
      })
    }
  await chip.click()
  const jump = preview.getByRole("button", { name: "跳到原文" })
  await expect(jump).toBeVisible()
  await chip.click()
  await expect(preview).toBeHidden()
  await chip.click()
  await page.keyboard.press("Escape")
  await expect(preview).toBeHidden()
  await chip.click()
  await getComposer(page).click()
  await expect(preview).toBeHidden()
  await chip.click()
  const savedComment = preview.getByText("核对这段说明", { exact: true })
  const r = await savedComment.evaluate((el) => {
    const range = document.createRange()
    range.selectNodeContents(el)
    return range.getBoundingClientRect().toJSON()
  })
  await page.mouse.move(r.left + 1, r.y + r.height / 2)
  await page.mouse.down()
  await page.mouse.move(r.right - 1, r.y + r.height / 2, { steps: 8 })
  await page.mouse.up()
  await expect
    .poll(() => page.evaluate(() => getSelection()?.toString()))
    .toBe("核对这段说明")
  await page.keyboard.press("Control+c")
  await page.context().grantPermissions(["clipboard-read"])
  await expect
    .poll(() => page.evaluate(() => navigator.clipboard.readText()))
    .toBe("核对这段说明")
  await expect(jump).toBeVisible()
  if (dir)
    for (const scheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme: scheme })
      await jump.hover()
      await page.screenshot({
        animations: "disabled",
        path: path.join(dir, `history-reply-jump-${scheme}.png`),
      })
    }
  await jump.click()
  await expect(reply).toBeInViewport()
  await expect
    .poll(() =>
      page.evaluate(() =>
        Array.from(CSS.highlights.get("reference-source") ?? [], (r) =>
          r.toString()
        )
      )
    )
    .toEqual(["Example reply body"])
  if (dir)
    for (const colorScheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme })
      await page.screenshot({
        path: path.join(dir, `jump-reply-${colorScheme}.png`),
      })
    }
  await expect
    .poll(() => page.evaluate(() => CSS.highlights.has("reference-source")))
    .toBe(false)
  await page.getByRole("button", { name: "回到底部" }).click()
  await expect(last).toBeInViewport()
  await getNewConversationLink(page).click()
  await expect(
    page.getByRole("heading", { name: "新对话", level: 1 })
  ).toBeVisible()
  await page.getByRole("link", { name: /^引用回复文字/ }).click()
  await expect(last).toBeInViewport()
  await expect(reply).not.toBeInViewport()
})

for (const [device, inset] of [
  ["iPhone 13", 34],
  ["Pixel 7", 24],
] as const)
  test.describe(`${device} standalone safe area`, () => {
    const { viewport, userAgent, isMobile, hasTouch } = devices[device]
    test.use({ viewport, userAgent, isMobile, hasTouch })
    test("composer and reply dock share the visible bottom", async ({
      page,
      fixture,
      browserName,
    }) => {
      const overlay = device === "Pixel 7"
      await page.addInitScript((overlay) => {
        const media = window.matchMedia.bind(window)
        window.matchMedia = (q) =>
          media(q === "(display-mode: standalone)" ? "all" : q)
        Object.defineProperty(navigator, "virtualKeyboard", {
          value: overlay ? { overlaysContent: false } : undefined,
        })
      }, overlay)
      const text = "请核对这段发布记录。"
      await fixture.replies({ text })
      await fixture.openApp(page)
      await chooseDefaultWorkLocation(page)
      const composer = getComposer(page)
      await composer.fill("检查键盘间距")
      await page.getByRole("button", { name: "发送", exact: true }).tap()
      const reply = page
        .locator(".markdown-view")
        .getByText(text, { exact: true })
      await expect(reply).toBeVisible()
      await page.evaluate(
        (n) =>
          document.documentElement.style.setProperty(
            "--safe-area-bottom",
            `${n}px`
          ),
        inset
      )
      for (const kind of ["composer", "dock"]) {
        if (kind === "dock") {
          await reply.evaluate((el) => getSelection()!.selectAllChildren(el))
          await page
            .getByRole("button", { name: "引用", exact: true })
            .press("Enter")
        }
        const field =
          kind === "dock"
            ? page.locator("[data-docked]")
            : composer.locator('xpath=ancestor::*[@data-slot="input-group"][1]')
        await field.getByRole("textbox").fill("核对这行文字和底部间距。")
        for (const [step, open] of [
          ["before", false],
          ["keyboard", true],
          ["closed", false],
        ] as const) {
          const bottom = await page.evaluate(
            ({ overlay, open }) => {
              const root = document.documentElement
              const vv = visualViewport!
              const end = open ? 386 : innerHeight
              if (overlay) {
                root.style.setProperty(
                  "--keyboard-inset-height",
                  `${innerHeight - end}px`
                )
              } else {
                const offset = open ? 12 : 0
                Object.defineProperties(vv, {
                  height: { value: end - offset, configurable: true },
                  offsetTop: { value: offset, configurable: true },
                })
                vv.dispatchEvent(new Event("resize"))
                vv.dispatchEvent(new Event("scroll"))
              }
              return end
            },
            { overlay, open }
          )
          await expect
            .poll(() =>
              field.evaluate(
                (el, end) => end - el.getBoundingClientRect().bottom,
                bottom
              )
            )
            .toBeCloseTo(12 + (open ? 0 : inset), 0)
          const dir = process.env.OPENVAALA_WEB_FILE_ARTIFACTS
          if (dir && step !== "closed") {
            await page.screenshot({
              animations: "disabled",
              path: path.join(
                dir,
                `${device}-${browserName}-${kind}-${step}.png`
              ),
              clip: {
                x: 0,
                y: open && !overlay ? 12 : 0,
                width: viewport.width,
                height: bottom - (open && !overlay ? 12 : 0),
              },
            })
          }
        }
      }
    })
  })

for (const mode of ["iPhone", "Pixel browser", "Pixel PWA"] as const)
  test.describe(`${mode} touch selections`, () => {
    const { viewport, userAgent, deviceScaleFactor, isMobile, hasTouch } =
      devices[mode === "iPhone" ? "iPhone 13" : "Pixel 7"]
    test.use({
      viewport,
      userAgent,
      deviceScaleFactor,
      isMobile,
      hasTouch,
    })
    if (mode === "Pixel PWA")
      test("native selection changes without touchend still open the comment dock", async ({
        page,
        fixture,
      }) => {
        await page.addInitScript(() => {
          const media = matchMedia.bind(window)
          window.matchMedia = (q) =>
            media(q === "(display-mode: standalone)" ? "all" : q)
        })
        const body = "Review the release notes and confirm both architectures."
        await fixture.replies({ text: body })
        await fixture.openApp(page)
        await chooseDefaultWorkLocation(page)
        await getComposer(page).fill("核对发布说明")
        await page.getByRole("button", { name: "发送", exact: true }).tap()
        await expect(page).toHaveURL(/\/c\/[^/]+$/)
        const text = page
          .locator(".markdown-view")
          .getByText(body, { exact: true })
        await expect(text).toBeVisible()
        const button = page.getByRole("button", { name: "引用", exact: true })
        const select = async (end: number) =>
          await text.evaluate((el, end) => {
            const node = el.firstChild!
            getSelection()!.setBaseAndExtent(node, 0, node, end)
          }, end)
        // 手柄由系统接管时，页面只收到 selectionchange，不一定有成对的 touchend。
        await select(6)
        await expect(button).toBeVisible()
        await text.dispatchEvent("touchstart")
        await select(24)
        await expect(button).toBeVisible()
        await text.dispatchEvent("touchcancel")
        await select(body.length)
        await expect(button).toBeVisible()
        const dir = process.env.OPENVAALA_WEB_FILE_ARTIFACTS
        if (dir)
          await page.screenshot({
            path: path.join(dir, "native-selection.png"),
          })
        await button.tap()
        const dock = page.locator("[data-docked]")
        await expect(dock).toContainText(body)
        await expect(dock.getByRole("textbox")).toBeFocused()
        if (dir)
          await page.screenshot({
            path: path.join(dir, "native-selection-dock.png"),
          })
      })
    for (const source of ["editor", "reply"] as const)
      test(`confirm a touch selection in ${source}`, async ({
        page,
        fixture,
      }) => {
        const android = mode !== "iPhone"
        if (android) await page.emulateMedia({ colorScheme: "dark" })
        if (mode === "Pixel PWA") {
          await page.addInitScript(() => {
            const media = window.matchMedia.bind(window)
            window.matchMedia = (q) =>
              media(q === "(display-mode: standalone)" ? "all" : q)
            Object.defineProperty(navigator, "virtualKeyboard", {
              value: { overlaysContent: false },
            })
          })
        }
        const name = "touch-review.txt"
        await writeFile(
          path.join(fixture.state.workspaceDirectory, name),
          "Review selected content"
        )
        await fixture.replies({ text: "Review selected content" })
        await fixture.openApp(page)
        await chooseDefaultWorkLocation(page)
        await getComposer(page).fill("移动端评论")
        await page.getByRole("button", { name: "发送", exact: true }).tap()
        await expect(page).toHaveURL(/\/c\/[^/]+$/)
        let text = page
          .locator(".markdown-view")
          .getByText("Review selected content", { exact: true })
        if (source === "editor") {
          await page.getByRole("button", { name: "切换对话详情" }).tap()
          const drawer = page.getByRole("dialog")
          await drawer.getByRole("tab", { name: "文件", exact: true }).tap()
          await drawer.getByRole("button", { name, exact: true }).tap()
          text = page.locator(".cm-line:visible").first()
        }
        const composer = getComposer(page)
        if (source === "reply") await composer.fill("保留草稿")
        await expect(text).toBeVisible()
        const point = await text.evaluate((el) => {
          const range = document.createRange()
          range.selectNodeContents(el)
          const r = range.getBoundingClientRect()
          return { x: r.left + 20, y: r.top + r.height / 2 }
        })
        await page.touchscreen.tap(point.x, point.y)
        if (source === "editor") await page.touchscreen.tap(point.x, point.y)
        else {
          // 无系统选区手柄的 headless Chromium：在触摸结束后提交手柄选中的 DOM 范围。
          await text.evaluate((el) => {
            const range = document.createRange()
            range.selectNodeContents(el)
            getSelection()!.removeAllRanges()
            getSelection()!.addRange(range)
          })
        }
        await expect
          .poll(() => page.evaluate(() => getSelection()?.toString()))
          .toContain("Review")
        const button = page.getByRole("button", {
          name: source === "editor" ? "评论" : "引用",
          exact: true,
        })
        await expect(button).toBeVisible()
        const before = (await button.boundingBox())!
        expect(before.width).toBeLessThan(90)
        expect(Math.abs(before.x - point.x - 8)).toBeLessThan(2)
        expect(Math.abs(before.y - point.y - 24)).toBeLessThan(2)
        if (mode === "Pixel PWA" && source === "reply")
          await captureAnchor(page, button, point, "touch")
        const dir = process.env.OPENVAALA_WEB_FILE_ARTIFACTS
        if (dir && source === "editor")
          await page.screenshot({
            path: path.join(dir, "reference-button-mobile.png"),
          })
        await button.tap()
        const input = page.getByRole("textbox", {
          name: "添加评论",
          exact: true,
        })
        await expect(input).toBeFocused()
        if (source === "reply") await expect(composer).toHaveCount(0)
        expect(
          (await page
            .getByRole("group", { name: "添加评论", exact: true })
            .boundingBox())!.height
        ).toBe(37)
        await input.fill("检查这段")
        if (dir)
          await page.screenshot({
            path: path.join(dir, `reference-input-${mode}-${source}.png`),
          })
        {
          const visibleBottom = 386
          if (mode === "Pixel browser")
            await page.setViewportSize({ ...viewport, height: visibleBottom })
          else if (android) {
            await expect(page.locator("html")).toHaveAttribute(
              "data-keyboard-overlay",
              ""
            )
            await page.evaluate((limit) => {
              const vv = window.visualViewport!
              Object.defineProperty(vv, "height", {
                value: limit,
                configurable: true,
              })
              vv.dispatchEvent(new Event("resize"))
              document.documentElement.style.setProperty(
                "--keyboard-inset-height",
                `${innerHeight - limit}px`
              )
            }, visibleBottom)
          } else
            await page.evaluate((limit) => {
              const vv = window.visualViewport!
              Object.defineProperties(vv, {
                height: { value: limit - 12, configurable: true },
                offsetTop: { value: 12, configurable: true },
              })
              vv.dispatchEvent(new Event("resize"))
              vv.dispatchEvent(new Event("scroll"))
            }, visibleBottom)
          await expect
            .poll(async () => {
              const r = (await page.locator("[data-docked]").boundingBox())!
              return r.y + r.height
            })
            .toBeCloseTo(visibleBottom - (source === "reply" ? 12 : 0), 0)
          const dock = (await page.locator("[data-docked]").boundingBox())!
          const sourceBounds = await text.evaluate(
            (el, editor) =>
              (editor ? el.closest(".cm-scroller")! : el)
                .getBoundingClientRect()
                .toJSON(),
            source === "editor"
          )
          expect(dock.x).toBeCloseTo(
            sourceBounds.left + (source === "editor" ? 12 : 0),
            0
          )
          expect(dock.width).toBeCloseTo(
            sourceBounds.width - (source === "editor" ? 24 : 0),
            0
          )
          await expect(page.locator("[data-docked]")).toContainText(
            "Review selected content"
          )
          await expect(input).toBeFocused()
          if (dir && mode === "Pixel PWA" && source === "reply")
            for (const scheme of ["light", "dark"] as const) {
              await page.emulateMedia({ colorScheme: scheme })
              await page.screenshot({
                animations: "disabled",
                path: path.join(dir, `reference-dock-${scheme}.png`),
                clip: {
                  x: 0,
                  y: 0,
                  width: viewport.width,
                  height: visibleBottom,
                },
              })
            }
          if (dir)
            await page.screenshot({
              path: path.join(
                dir,
                `reference-${android ? (mode === "Pixel PWA" ? "android-pwa" : "android-browser") : "mobile"}-${source}-keyboard.png`
              ),
              clip: {
                x: 0,
                y: android ? 0 : 12,
                width: viewport.width,
                height: visibleBottom - (android ? 0 : 12),
              },
            })
        }
        await page.getByRole("button", { name: "确认", exact: true }).tap()
        await expect(
          page.getByRole("button", {
            name: source === "editor" ? name + ":1" : "Review selected…",
            exact: true,
          })
        ).toBeVisible()
        if (source === "reply") await expect(composer).toHaveValue("保留草稿")
        if (mode === "Pixel PWA" && source === "reply") {
          const chip = page.getByRole("button", {
            name: "Review selected…",
            exact: true,
          })
          const jump = page.getByRole("button", {
            name: "跳到原文",
            exact: true,
          })
          await chip.tap()
          await expect(jump).toBeVisible()
          expect(
            Math.round((await jump.boundingBox())!.height)
          ).toBeGreaterThanOrEqual(44)
          await chip.tap()
          await expect(jump).toBeHidden()
          await fixture.replies({ text: "收到引用" })
          await page.getByRole("button", { name: "发送", exact: true }).tap()
          await expect(
            page.getByText("收到引用", { exact: true })
          ).toBeVisible()
          await chip.tap()
          await expect(jump).toBeVisible()
          if (dir)
            await page.screenshot({
              animations: "disabled",
              path: path.join(dir, "history-header-phone.png"),
            })
          await jump.tap()
          await expect(jump).toBeHidden()
          await expect(text).toBeInViewport()
        }
      })
  })
