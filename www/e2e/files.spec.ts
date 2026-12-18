import { devices, type Page } from "@playwright/test"
import { execFileSync } from "node:child_process"
import { mkdir, writeFile, readFile, rm } from "node:fs/promises"
import path from "node:path"
import {
  test,
  expect,
  openRightPanel,
  chooseDefaultWorkLocation,
  getComposer,
  expandTurnProcess,
  startConversation,
  startConversationAtCurrentLocation,
  getNewConversationLink,
} from "./fixture"

const artifacts = process.env.OPENVAALA_WEB_FILE_ARTIFACTS

// 在明暗两种模式下比较行号槽与编辑器表面的实际颜色，并拍下可见的文件或 diff。
async function checkEditorSurface(page: Page, kind: "file" | "diff") {
  const editors = page.locator(".file-pane:visible .cm-editor")
  await expect(editors).toHaveCount(kind === "file" ? 1 : 2)
  for (const scheme of ["light", "dark"] as const) {
    await page.emulateMedia({ colorScheme: scheme })
    await expect(page.locator("html")).toHaveClass(
      scheme === "dark" ? /dark/ : /^(?!.*dark)/
    )
    for (const editor of await editors.all()) {
      const color = await editor.evaluate(
        (el) => getComputedStyle(el).backgroundColor
      )
      await expect(editor.locator(".cm-gutters")).toHaveCSS(
        "background-color",
        color
      )
      await expect(
        editor.locator(".cm-lineNumbers .cm-activeLineGutter")
      ).toHaveCount(1)
    }
    if (artifacts) {
      await mkdir(artifacts, { recursive: true })
      await page.screenshot({
        animations: "disabled",
        path: path.join(artifacts, `${kind}-gutter-${scheme}.png`),
      })
    }
  }
}

test("edit, save, resolve conflicts and keep the draft across conversations", async ({
  page,
  fixture,
}) => {
  const root = fixture.state.workspaceDirectory
  const dir = path.join(root, "src")
  await mkdir(dir, { recursive: true })
  const file = path.join(dir, "review.go")
  await writeFile(file, "package review\n\nconst version = 1\n")
  await fixture.replies({ text: "可以开始审阅。" }, { text: "收到。" })
  await fixture.openApp(page)
  await startConversation(page, "审阅本次修改")
  await openRightPanel(page)
  await page.getByRole("tab", { name: "文件", exact: true }).click()
  await page.getByRole("button", { name: "src", exact: true }).click()
  await expect(
    page.getByRole("tab", { name: "改动", exact: true })
  ).toHaveCount(0)
  await page.getByRole("button", { name: "review.go" }).click()
  const edit = page.locator(".file-editor .cm-content:visible")
  await expect(edit).toContainText("version = 1")
  await edit.press("Control+End")
  await checkEditorSurface(page, "file")
  const toolbar = page
    .locator(".file-pane:visible")
    .filter({ has: edit })
    .locator(".file-toolbar")
  const crumbs = toolbar.getByRole("navigation", { name: "src/review.go" })
  await expect(crumbs.getByRole("listitem")).toHaveText(["src", "review.go"])
  async function captureFile(stage: string) {
    if (!artifacts) return
    await mkdir(artifacts, { recursive: true })
    for (const scheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme: scheme })
      await expect(page.locator("html")).toHaveClass(
        scheme === "dark" ? /dark/ : /^(?!.*dark)/
      )
      await page.screenshot({
        animations: "disabled",
        path: path.join(artifacts, `${stage}-${scheme}.png`),
      })
    }
  }
  await captureFile("editor-toolbar")
  await edit.fill("package review\n\nconst version = 2")
  const fileTab = page.getByRole("tab", { name: "review.go", exact: true })
  const close = fileTab.getByTitle("关闭标签页")
  const dot = close.locator(".file-dirty-dot")
  await edit.hover()
  await expect(dot).toBeVisible()
  await captureFile("dirty-tab")
  await fileTab.hover()
  await expect(dot).toBeHidden()
  await expect(close.locator(".lucide-x")).toBeVisible()
  await page.getByRole("button", { name: "保存", exact: true }).click()
  await expect(dot).toHaveCount(0)
  await expect
    .poll(() => readFile(file, "utf8"))
    .toBe("package review\n\nconst version = 2")
  await edit.fill("draft")
  await getNewConversationLink(page).click()
  await startConversation(page, "临时切换")
  await page.getByRole("link", { name: /^审阅本次修改/ }).click()
  await page.getByRole("tab", { name: /review.go/ }).click()
  await expect(edit).toHaveText("draft")
  await writeFile(file, "disk")
  await page.getByRole("button", { name: "保存", exact: true }).click()
  await page.getByRole("button", { name: "对比", exact: true }).click()
  await expect(page.locator(".file-comparison .cm-content").first()).toHaveText(
    "disk"
  )
  await expect(page.locator(".file-comparison .cm-content").last()).toHaveText(
    "draft"
  )
  await page.getByRole("button", { name: "用磁盘版本" }).click()
  await expect(edit).toHaveText("disk")
  await edit.fill("final")
  await writeFile(file, "changed again")
  await page.getByRole("button", { name: "保存", exact: true }).click()
  await page.getByRole("button", { name: "覆盖", exact: true }).click()
  await expect.poll(() => readFile(file, "utf8")).toBe("final")
})

test("five working tree changes open the right diff sides", async ({
  page,
  fixture,
}) => {
  const root = fixture.state.workspaceDirectory
  const git = (...args: string[]) => execFileSync("git", args, { cwd: root })
  git("init", "-q")
  const write = (name: string, data: string) =>
    writeFile(path.join(root, name), data)
  try {
    for (const name of ["modified.ts", "removed.go", "old.go"])
      await write(
        name,
        name === "modified.ts" ? "export const version = 1" : "package example"
      )
    git("add", "--", "modified.ts", "removed.go", "old.go")
    git(
      "-c",
      "user.name=fixture",
      "-c",
      "user.email=fixture@example.org",
      "commit",
      "-qm",
      "base"
    )
    git("mv", "old.go", "renamed.go")
    git("rm", "-q", "removed.go")
    await write("modified.ts", "export const version = 2")
    await write("added.ts", "export const count = 1")
    git("add", "added.ts")
    await write("untracked.ts", "export const local = true")
    await fixture.replies({ text: "请比较 HEAD 和工作区。" })
    await fixture.openApp(page)
    await startConversation(page, "审阅工作区改动")
    await openRightPanel(page)
    await page.getByRole("tab", { name: "改动", exact: true }).click()
    for (const [label, left, right] of [
      ["added.ts", "", "export const count = 1"],
      ["untracked.ts", "", "export const local = true"],
      ["removed.go", "package example", ""],
      ["renamed.go", "package example", "package example"],
      ["modified.ts", "export const version = 1", "export const version = 2"],
    ]) {
      await page.getByRole("button", { name: new RegExp(label) }).click()
      const sides = page.locator(".file-comparison:visible .cm-content")
      await expect(sides.nth(0)).toHaveText(left)
      await expect(sides.nth(1)).toHaveText(right)
    }
    await checkEditorSurface(page, "diff")
  } finally {
    await rm(path.join(root, ".git"), { recursive: true, force: true })
  }
})

for (const mobile of [false, true]) {
  test(`Git diff shows distant edits and expands both sides on ${mobile ? "mobile" : "desktop"}`, async ({
    page,
    fixture,
  }) => {
    const root = fixture.state.workspaceDirectory
    const git = (...args: string[]) => execFileSync("git", args, { cwd: root })
    const file = path.join(root, "large.txt")
    const lines = Array.from({ length: 1000 }, (_, i) => `line ${i + 1}`)
    git("init", "-q")
    try {
      await writeFile(file, lines.join("\n"))
      git("add", "large.txt")
      git(
        "-c",
        "user.name=fixture",
        "-c",
        "user.email=fixture@example.org",
        "commit",
        "-qm",
        "base"
      )
      lines[608] = "first edit"
      lines[610] = "second edit"
      await writeFile(file, lines.join("\n"))
      await fixture.replies({ text: "请查看改动。" })
      if (mobile) await page.setViewportSize({ width: 390, height: 844 })
      await fixture.openApp(page)
      await startConversation(page, "检查大文件")
      async function openDiff() {
        if (mobile)
          await page.getByRole("button", { name: "切换对话详情" }).click()
        else await openRightPanel(page)
        await page.getByRole("tab", { name: "改动", exact: true }).click()
        await page.getByRole("button", { name: /large\.txt/ }).click()
      }
      await openDiff()

      const diff = page.locator(".file-comparison:visible")
      for (const text of ["line 609", "line 611", "first edit", "second edit"])
        await expect(diff.getByText(text, { exact: true })).toBeInViewport()
      const expand = diff.getByRole("button", { name: "展开 605 行" })
      const switchToUnified = page.getByRole("button", { name: "切换为单栏" })
      if (mobile) {
        await expect(expand).toHaveCount(1)
        await page.getByRole("button", { name: "切换为并排" }).click()
        await expect(switchToUnified).toBeVisible()
        await expect(expand).toHaveCount(2)
        await page.reload()
        await openDiff()
      }
      await expect(switchToUnified).toBeVisible()
      await expect(expand).toHaveCount(2)
      await expand.first().click()
      await expect(diff.getByText("line 1", { exact: true })).toHaveCount(2)
    } finally {
      await rm(path.join(root, ".git"), { recursive: true, force: true })
      await rm(file, { force: true })
    }
  })
}

test("mobile drawer opens a full width editor and unsupported files show notices", async ({
  page,
  fixture,
}) => {
  const root = fixture.state.workspaceDirectory
  await page.setViewportSize({ width: 390, height: 844 })
  await writeFile(
    path.join(root, "limit.bin"),
    Buffer.alloc(4 * 1024 * 1024 + 1)
  )
  await writeFile(path.join(root, "binary.bin"), Buffer.from([0, 1, 255]))
  await writeFile(
    path.join(root, "mobile.go"),
    'package main\n\nfunc main() {\n\tprintln("Hello")\n}\n'
  )
  await fixture.replies({ text: "就绪。" })
  await fixture.openApp(page)
  await startConversation(page, "移动端文件")
  for (const [name, notice] of [
    ["binary.bin", "二进制文件，无法预览文本"],
    ["limit.bin", "文件超过 4 MiB，无法打开"],
    ["mobile.go", "package main"],
  ]) {
    await page.getByRole("button", { name: "切换对话详情" }).click()
    const drawer = page.getByRole("dialog")
    await drawer.getByRole("tab", { name: "文件", exact: true }).click()
    await drawer.getByRole("button", { name, exact: true }).click()
    await expect(drawer).not.toBeVisible()
    await expect(page.locator(".file-pane:visible")).toContainText(notice)
  }
  if (artifacts) {
    await mkdir(artifacts, { recursive: true })
    await page.screenshot({ path: path.join(artifacts, "mobile.png") })
  }
})

test("file and change panels qualify a non-default workspace", async ({
  page,
  fixture,
}) => {
  const root = fixture.state.sandboxDirectory,
    name = "greeting.go"
  const git = (...args: string[]) => execFileSync("git", args, { cwd: root })
  git("init", "-q")
  try {
    await writeFile(path.join(root, name), "package main\n")
    git("add", name)
    git(
      "-c",
      "user.name=fixture",
      "-c",
      "user.email=f@example.org",
      "commit",
      "-qm",
      "base"
    )
    await writeFile(path.join(root, name), "package greeting\n")
    // 模拟绑定到 sandbox 的子会话：省略 Executor 的列表请求在 sandbox 运行，后续读取按界面传回的位置执行。
    await page.routeWebSocket(/\/api\/v1\/openvaala/, (socket) => {
      const server = socket.connectToServer()
      socket.onMessage((raw) => {
        const req = JSON.parse(String(raw))
        if (
          (req.method === "file/list" || req.method === "git/status") &&
          !req.params.location.executor_id
        ) {
          req.params.location.executor_id = "sandbox"
          server.send(JSON.stringify(req))
        } else server.send(raw)
      })
    })
    await fixture.openApp(page)
    await startConversation(page, "核对外部工作区")
    await openRightPanel(page)
    for (const [tab, shot] of [
      ["文件", "panel"],
      ["改动", "diff"],
    ]) {
      await page.getByRole("tab", { name: tab, exact: true }).click()
      const panel = page.getByRole("tabpanel", { name: tab, exact: true })
      await expect(panel.locator("header")).toContainText(
        path.basename(root) + "@sandbox"
      )
      await panel.getByRole("button", { name: new RegExp(name) }).click()
      await expect(
        page.getByRole("navigation", { name, exact: true }).last()
      ).toContainText(name + "@sandbox")
      if (artifacts)
        await page.screenshot({
          path: path.join(artifacts, `qualified-${shot}.png`),
        })
    }
  } finally {
    await rm(path.join(root, ".git"), { recursive: true, force: true })
  }
})

test("read-only result stays selectable and cannot be saved", async ({
  page,
  fixture,
}) => {
  await writeFile(
    path.join(fixture.state.workspaceDirectory, "readonly.go"),
    "package remote"
  )
  await page.routeWebSocket(/\/api\/v1\/openvaala/, (socket) => {
    const server = socket.connectToServer()
    const reads = new Set<number>()
    socket.onMessage((raw) => {
      const req = JSON.parse(String(raw))
      if (req.method === "file/read") reads.add(req.id)
      server.send(raw)
    })
    server.onMessage((raw) => {
      const reply = JSON.parse(String(raw))
      if (reads.delete(reply.id) && reply.result) {
        reply.result.read_only = true
        socket.send(JSON.stringify(reply))
      } else socket.send(raw)
    })
  })
  await fixture.replies({ text: "只读。" })
  await fixture.openApp(page)
  await startConversation(page, "查看外部目录")
  await openRightPanel(page)
  await page.getByRole("tab", { name: "文件", exact: true }).click()
  await page.getByRole("button", { name: "readonly.go" }).click()
  await expect(
    page.getByText("这个目录不在 Executor 工作区内，只能查看")
  ).toBeVisible()
  await expect(page.locator(".file-editor .cm-content")).toHaveAttribute(
    "contenteditable",
    "false"
  )
  await expect(
    page.getByRole("button", { name: "保存", exact: true })
  ).toBeDisabled()
})

test("workspace tabs keep short titles intact and scroll the selection into view", async ({
  page,
  fixture,
}) => {
  const names = [
    "added.ts",
    "untracked.ts",
    "removed.go",
    "modified.ts",
    "session.go",
    "environment.go",
    "workspace.go",
    "settings.json",
  ]
  for (const name of names)
    await writeFile(
      path.join(fixture.state.workspaceDirectory, name),
      `// ${name}\n`
    )
  await fixture.openApp(page)
  await startConversation(page, "标签宽度")
  await openRightPanel(page)
  await page.getByRole("tab", { name: "文件", exact: true }).click()
  const strip = page.locator(
    ".workspace-layout .flexlayout__tabset_tabbar_inner"
  )
  const tab = (name: string) => strip.getByRole("tab", { name, exact: true })
  for (const name of names)
    await page.getByRole("button", { name, exact: true }).click()
  for (const name of names) {
    const label = tab(name).getByText(name, { exact: true })
    expect(
      await label.evaluate((el) => el.scrollWidth - el.clientWidth),
      name
    ).toBeLessThanOrEqual(1)
  }
  await expect
    .poll(() => strip.evaluate((el) => el.scrollLeft))
    .toBeGreaterThan(0)
  const atEnd = () =>
    strip.evaluate((el) => el.scrollWidth - el.clientWidth - el.scrollLeft)
  await expect.poll(atEnd).toBeLessThanOrEqual(1)
  await strip.hover()
  await page.mouse.wheel(0, -1200)
  await expect
    .poll(() => strip.evaluate((el) => el.scrollLeft))
    .toBeLessThanOrEqual(1)
  await tab("added.ts").click()
  await page.getByRole("button", { name: "settings.json", exact: true }).click()
  await expect.poll(atEnd).toBeLessThanOrEqual(1)
  if (artifacts) {
    await mkdir(artifacts, { recursive: true })
    await page.emulateMedia({ colorScheme: "light" })
    await page.screenshot({
      animations: "disabled",
      path: path.join(artifacts, "tabs-natural-width-light.png"),
    })
  }
})

test("workspace overflow menu selects a hidden tab and returns control to the editor", async ({
  page,
  fixture,
}) => {
  const names = [
    "hidden-overflow-target.ts",
    "overflow-middle-one.ts",
    "overflow-middle-two.ts",
    "overflow-middle-three.ts",
    "active-overflow-file.ts",
  ]
  await page.setViewportSize({ width: 1100, height: 800 })
  for (const name of names)
    await writeFile(
      path.join(fixture.state.workspaceDirectory, name),
      `// ${name}`
    )
  await fixture.openApp(page)
  await startConversation(page, "标签菜单")
  await openRightPanel(page)
  await page.getByRole("tab", { name: "文件", exact: true }).click()
  const more = page.getByTitle("更多标签页")
  await expect(more).toHaveCount(0)
  for (const name of names)
    await page.getByRole("button", { name, exact: true }).click()
  const errors: string[] = []
  page.on("pageerror", (error) => errors.push(error.message))
  await more.click()
  const menu = page.getByRole("menu")
  await expect(menu).toBeVisible()
  await menu.getByRole("menuitem", { name: names[0], exact: true }).click()
  await expect(menu).toBeHidden()
  const editor = page.locator(".file-editor .cm-content:visible")
  await expect(editor).toHaveText(`// ${names[0]}`)
  await editor.fill("still editable")
  await expect(editor).toHaveText("still editable")
  expect(errors).toEqual([])
})

test("tool paths open the file from the actual executor, never a matching basename", async ({
  page,
  fixture,
}) => {
  const { workspaceDirectory: local, sandboxDirectory: sandbox } = fixture.state
  const file = "location.txt"
  const remote = path.join(sandbox, file)
  await writeFile(path.join(local, file), "local content")
  await writeFile(remote, "sandbox content")
  await fixture.replies(
    {
      tools: [
        {
          name: "read_file",
          arguments: JSON.stringify({ path: file, executor: "local" }),
        },
        {
          name: "read_file",
          arguments: JSON.stringify({ path: remote, executor: "sandbox" }),
        },
        {
          name: "read_file",
          arguments: JSON.stringify({ path: remote, executor: "local" }),
        },
      ],
    },
    { text: "已核对两个位置。" }
  )
  await fixture.openApp(page)
  await startConversation(page, "检查文件来源")
  await expect(
    page.getByText("已核对两个位置。", { exact: true })
  ).toBeVisible()
  await expandTurnProcess(page.locator("[data-turn-id]").last())
  const paths = page.locator("[data-item-summary] button.text-link")
  await expect(paths).toHaveCount(2)
  await expect(paths.nth(1).locator("..")).toHaveText(remote + "@sandbox")
  await expect(
    page.locator("[data-item-summary]").filter({ hasText: remote })
  ).toHaveCount(2)
  if (artifacts) {
    await mkdir(artifacts, { recursive: true })
    for (const scheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme: scheme })
      await expect(page.locator("html")).toHaveClass(
        scheme === "dark" ? /dark/ : /^(?!.*dark)/
      )
      await paths.first().hover()
      await page.screenshot({
        animations: "disabled",
        path: path.join(artifacts, `tool-path-hover-${scheme}.png`),
      })
    }
  }
  for (const [index, content] of [
    [0, "local content"],
    [1, "sandbox content"],
    [0, "local content"],
  ] as const) {
    await paths.nth(index).press("Enter")
    await expect(page.locator(".file-editor:visible .cm-content")).toHaveText(
      content
    )
    await page.getByRole("tab", { name: "检查文件来源" }).click()
  }
  await expect(page.getByRole("tab", { name: /location.txt/ })).toHaveCount(2)
})

test("nested files and changes use edge-to-edge project rows", async ({
  page,
  fixture,
}) => {
  const root = fixture.state.workspaceDirectory
  const git = (...args: string[]) => execFileSync("git", args, { cwd: root })
  git("init", "-q")
  try {
    await mkdir(path.join(root, "src", "views"), { recursive: true })
    const file = path.join(root, "src/views/editor.ts")
    await writeFile(file, "export const view = 1\n")
    git("add", "src/views/editor.ts")
    git(
      "-c",
      "user.name=fixture",
      "-c",
      "user.email=f@example.org",
      "commit",
      "-qm",
      "base"
    )
    await writeFile(file, "export const view = 2\n")
    await writeFile(
      path.join(root, "src/views/list.ts"),
      "export const rows = []\n"
    )
    const longName = "configuration-".repeat(5) + "final.ts"
    await writeFile(path.join(root, "src/views", longName), "")
    await fixture.replies({ text: "文件已准备好。" })
    await fixture.openApp(page)
    await startConversation(page, "审阅文件列表")
    await openRightPanel(page)
    for (const [kind, title, selected, hover] of [
      ["files", "文件", "editor.ts", "list.ts"],
      ["changes", "改动", "M src/views/editor.ts", "? src/views/list.ts"],
    ] as const) {
      await page.getByRole("tab", { name: title, exact: true }).click()
      const panel = page.getByRole("tabpanel", { name: title })
      const row = (name: string) =>
        panel.getByRole("button", { name, exact: true })
      if (kind === "files") {
        await row("src").click()
        await row("views").click()
      }
      await row(selected).click()
      const projectTitle = page
        .locator("[data-project-directory]")
        .getByText(path.basename(root), { exact: true })
        .first()
      await expect(projectTitle).toHaveCSS("font-weight", "400")
      const sideTitle = page
        .getByRole("link", { name: "审阅文件列表", exact: true })
        .getByText("审阅文件列表", { exact: true })
      const label = row(selected).locator("span").last()
      const heading = panel.locator(".file-toolbar > div").first()
      const directory = heading.getByText(path.basename(root), { exact: true })
      await expect(directory).toBeVisible()
      await expect(
        page
          .locator(".file-toolbar:visible")
          .getByText("local", { exact: true })
      ).toHaveCount(0)
      await directory.hover()
      await expect(
        page.locator('[data-slot="tooltip-content"]').filter({ hasText: root })
      ).toBeVisible()
      await row(selected).hover()
      for (const property of [
        "font-family",
        "font-size",
        "font-weight",
        "color",
      ]) {
        const expected = await sideTitle.evaluate(
          (el, prop) => getComputedStyle(el).getPropertyValue(prop),
          property
        )
        if (property !== "color")
          await expect(label).toHaveCSS(property, expected)
        await expect(heading).toHaveCSS(property, expected)
      }
      await expect(row(selected)).toHaveCSS("height", "24px")
      const box = await panel.boundingBox()
      const line = await row(selected).boundingBox()
      expect(line!.x).toBe(box!.x)
      expect(line!.width).toBeGreaterThanOrEqual(box!.width)
      if (kind === "files") {
        const x = (name: string) =>
          row(name)
            .locator("svg")
            .evaluate((el) => el.getBoundingClientRect().x)
        expect((await x("views")) - (await x("src"))).toBe(20)
        expect((await x(selected)) - (await x("views"))).toBe(20)
      }
      await row(selected).focus()
      const selectedColor = await row(selected).evaluate(
        (el) => getComputedStyle(el).backgroundColor
      )
      await page.getByRole("tab", { name: title, exact: true }).focus()
      await expect(row(selected)).not.toHaveCSS(
        "background-color",
        selectedColor
      )
      await row(selected).focus()
      await row(hover).hover()
      for (const scheme of ["light", "dark"] as const) {
        await page.emulateMedia({ colorScheme: scheme })
        await expect(page.locator("html")).toHaveClass(
          scheme === "dark" ? /dark/ : /^(?!.*dark)/
        )
        const scroll = panel.locator('[data-scroll-density="thin"]')
        const end = await scroll.evaluate((el) => {
          el.scrollLeft = el.scrollWidth
          return el.scrollLeft
        })
        expect(end).toBeGreaterThan(0)
        const longRow = row(
          kind === "files" ? longName : `? src/views/${longName}`
        )
        const lastText = (await longRow.locator("span").last().boundingBox())!
        expect(lastText.x + lastText.width).toBeLessThanOrEqual(
          box!.x + box!.width + 1
        )
        const selectedBounds = (await row(selected).boundingBox())!
        expect(selectedBounds.x + selectedBounds.width).toBeGreaterThanOrEqual(
          box!.x + box!.width - 1
        )
        const rgb = await label.evaluate((el) => {
          const ctx = document.createElement("canvas").getContext("2d")!
          ctx.fillStyle = getComputedStyle(el).color
          ctx.fillRect(0, 0, 1, 1)
          return Array.from(ctx.getImageData(0, 0, 1, 1).data)
        })
        expect(rgb).toEqual(
          scheme === "dark" ? [169, 175, 188, 255] : [88, 88, 90, 255]
        )
        if (artifacts) {
          await mkdir(artifacts, { recursive: true })
          await page.screenshot({
            animations: "disabled",
            path: path.join(artifacts, `${kind}-rows-${scheme}.png`),
          })
        }
      }
    }
  } finally {
    await rm(path.join(root, ".git"), { recursive: true, force: true })
  }
})

test("file listing errors wrap and retry at the heading inset", async ({
  page,
  fixture,
}) => {
  let fail = true
  await page.routeWebSocket(/\/api\/v1\/openvaala/, (socket) => {
    const server = socket.connectToServer()
    socket.onMessage((raw) => {
      const request = JSON.parse(String(raw))
      if (fail && request.method === "file/list")
        socket.send(
          JSON.stringify({
            jsonrpc: "2.0",
            id: request.id,
            error: {
              code: -32601,
              message:
                "file/list: method not found on this server. example/directory/with-a-long-unbroken-name-to-check-wrapping",
            },
          })
        )
      else server.send(raw)
    })
    server.onMessage((raw) => socket.send(raw))
  })
  await fixture.replies({ text: "就绪。" })
  await fixture.openApp(page)
  await startConversation(page, "文件列表错误")
  await openRightPanel(page)
  await page.getByRole("tab", { name: "文件", exact: true }).click()
  const panel = page.getByRole("tabpanel", { name: "文件", exact: true })
  const alert = panel.getByRole("alert")
  const message = alert.getByText(/^file\/list:/)
  const retry = alert.getByRole("button", { name: "重试" })
  await expect(retry).toBeVisible()
  const left = (await panel
    .locator(".file-toolbar")
    .getByText("文件", { exact: true })
    .boundingBox())!.x
  expect((await message.boundingBox())!.x).toBe(left)
  expect((await retry.boundingBox())!.x).toBe(left)
  expect(await alert.evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(
    true
  )
  if (artifacts) {
    await mkdir(artifacts, { recursive: true })
    for (const scheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme: scheme })
      await expect(page.locator("html")).toHaveClass(
        scheme === "dark" ? /dark/ : /^(?!.*dark)/
      )
      await page.screenshot({
        animations: "disabled",
        path: path.join(artifacts, `error-${scheme}.png`),
      })
    }
  }
  fail = false
  await retry.click()
  await expect(
    panel.getByRole("button", { name: "readme.txt", exact: true })
  ).toBeVisible()
})

test("file editor highlights language samples and distinguishes empty directories", async ({
  page,
  fixture,
}) => {
  const samples = [
    [
      "py",
      'def load_config(path):\n    # Read a workspace setting\n    return {"mode": "review", "retries": 3}',
    ],
    [
      "xml",
      '<workspace name="review">\n  <file enabled="true">config.yaml</file>\n</workspace>',
    ],
    [
      "md",
      "# Workspace notes\n\nUse **review mode** for [this project](./README.md).",
    ],
    [
      "sh",
      '#!/bin/sh\n# Verify the settings\nif test -f config.yaml; then\n  echo "Settings ready"\nfi',
    ],
    ["yaml", 'workspace:\n  name: "review"\n  enabled: true\n  retries: 3'],
  ]
  const root = fixture.state.workspaceDirectory
  const dir = path.join(root, "examples")
  await mkdir(path.join(dir, "empty"), { recursive: true })
  for (const [ext, body] of samples)
    await writeFile(path.join(dir, `review.${ext}`), body)
  const dirShots = process.env.OPENVAALA_WEB_FILE_ARTIFACTS
  async function inspect(
    name: string,
    check?: (dark: boolean) => Promise<void>
  ) {
    for (const scheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme: scheme })
      await expect(page.locator("html")).toHaveClass(
        scheme === "dark" ? /dark/ : /^(?!.*dark)/
      )
      await check?.(scheme === "dark")
      if (dirShots) {
        await mkdir(dirShots, { recursive: true })
        await page.screenshot({
          animations: "disabled",
          path: path.join(dirShots, `${name}-${scheme}.png`),
        })
      }
    }
  }
  await fixture.replies({ text: "可以开始检查。" })
  await fixture.openApp(page)
  await startConversation(page, "检查项目的配置文件")
  await openRightPanel(page)
  await page.getByRole("tab", { name: "文件", exact: true }).click()
  const panel = page.getByRole("tabpanel", { name: "文件", exact: true })
  const row = (name: string) => panel.getByRole("button", { name, exact: true })
  await row("examples").click()
  await row("empty").click()
  await expect(row("empty")).toHaveAttribute("aria-expanded", "true")
  await expect(panel.locator(".file-notice")).toHaveCount(0)
  await inspect("empty-directory")
  const content = page.locator(".file-editor:visible .cm-content")
  for (const [ext, body] of samples) {
    await row(`review.${ext}`).click()
    await expect(content).toHaveText(body.replaceAll("\n", ""))
    await inspect(`highlight-${ext}`, async () => {
      await expect
        .poll(() =>
          content.evaluate((el) => {
            const base = getComputedStyle(el).color
            return new Set(
              [...el.querySelectorAll(".cm-line span")]
                .map((span) => getComputedStyle(span).color)
                .filter((color) => color !== base)
            ).size
          })
        )
        .toBeGreaterThan(0)
    })
  }
  await content.press("Control+End")
  await content.press("End")
  await content.press("Space")
  await content.hover()
  const dot = page
    .getByRole("tab", { name: "review.yaml", exact: true })
    .locator(".file-dirty-dot")
  await inspect("dirty-tab", async (dark) => {
    await expect(dot).toBeVisible()
    await expect(dot).toHaveCSS("width", "6px")
    await expect(dot).toHaveCSS(
      "color",
      dark ? "rgb(116, 173, 232)" : "rgb(92, 120, 226)"
    )
  })
  await page
    .getByRole("tab", { name: "检查项目的配置文件", exact: true })
    .click()
  await expect(dot).toHaveCSS("color", "rgb(116, 173, 232)")
})

test("an empty workspace still has a root notice", async ({
  page,
  fixture,
}) => {
  const cwd = path.join(fixture.state.workspaceDirectory, "empty-workspace")
  await mkdir(cwd, { recursive: true })
  await fixture.replies({ text: "就绪。" })
  await fixture.openApp(page)
  await page.getByRole("combobox", { name: "工作目录", exact: true }).fill(cwd)
  await page.keyboard.press("Escape")
  await startConversationAtCurrentLocation(page, "检查空目录")
  await openRightPanel(page)
  await page.getByRole("tab", { name: "文件", exact: true }).click()
  await expect(
    page
      .getByRole("tabpanel", { name: "文件", exact: true })
      .getByText("空目录", { exact: true })
  ).toBeVisible()
})

test("quote a file selection and keep its comment in history", async ({
  page,
  fixture,
}) => {
  const root = fixture.state.workspaceDirectory
  await writeFile(
    path.join(root, "review.txt"),
    "alpha\nselected line\nomega\n"
  )
  await fixture.replies({ text: "开始" }, { text: "引用已收到" })
  await fixture.openApp(page)
  await startConversation(page, "引用选区测试")
  await openRightPanel(page)
  await page.getByRole("tab", { name: "文件", exact: true }).click()
  await page.getByRole("button", { name: "review.txt", exact: true }).click()
  const editor = page.locator(".file-editor .cm-content:visible")
  await expect(editor).toContainText("selected line")
  await editor.press("Control+Home")
  await editor.press("ArrowDown")
  await editor.press("Home")
  await editor.press("Shift+End")
  const quote = page.getByRole("button", { name: "评论", exact: true })
  await expect(quote).toBeVisible()
  const buttonRect = (await quote.boundingBox())!
  expect(buttonRect.width).toBeLessThan(90)
  if (artifacts)
    await page.screenshot({
      path: path.join(artifacts, "reference-button-desktop.png"),
    })
  for (const scheme of ["light", "dark"] as const) {
    await page.emulateMedia({ colorScheme: scheme })
    await expect
      .poll(() =>
        page.locator("html").evaluate((el) => el.classList.contains("dark"))
      )
      .toBe(scheme === "dark")
    await expect
      .poll(() =>
        quote.evaluate((el) => {
          const ctx = document.createElement("canvas").getContext("2d")!
          ctx.fillStyle = getComputedStyle(el).backgroundColor
          ctx.fillRect(0, 0, 1, 1)
          return ctx.getImageData(0, 0, 1, 1).data[3]
        })
      )
      .toBe(255)
    if (artifacts)
      await page.screenshot({
        path: path.join(artifacts, `reference-button-desktop-${scheme}.png`),
      })
  }
  const buttonShadow = await quote.evaluate(
    (el) => getComputedStyle(el).boxShadow
  )
  await quote.click()
  const comment = page.getByRole("textbox", { name: "添加评论", exact: true })
  const frame = page.getByRole("group", { name: "添加评论", exact: true }),
    confirm = frame.getByRole("button", { name: "确认" })
  const inputRect = (await frame.boundingBox())!
  expect(inputRect.y).toBeCloseTo(buttonRect.y, 0)
  await expect(frame).toHaveCSS("box-shadow", buttonShadow)
  for (const [state, value] of [
    ["single", "检查这行"],
    ["multiline", "检查这行\n也核对错误路径。"],
  ] as const) {
    await comment.fill(value)
    const box = (await frame.boundingBox())!,
      tick = (await confirm.boundingBox())!
    expect(tick.width).toBe(tick.height)
    expect(box.x + box.width - tick.x - tick.width).toBe(5)
    expect(box.y + box.height - tick.y - tick.height).toBe(5)
    if (state === "single") expect(tick.y - box.y).toBe(5)
    if (artifacts) {
      await confirm.hover()
      for (const scheme of ["light", "dark"] as const) {
        await page.emulateMedia({ colorScheme: scheme })
        await page.screenshot({
          animations: "disabled",
          path: path.join(artifacts, `reference-${state}-${scheme}.png`),
        })
      }
    }
  }
  await comment.fill("检查这行")
  await comment.press("Enter")
  const chip = page.getByRole("button", { name: "review.txt:2", exact: true })
  await expect(chip).toBeVisible()
  if (artifacts)
    await page.screenshot({
      path: path.join(artifacts, "reference-commented-draft.png"),
    })
  await chip.click()
  await expect(comment).toHaveValue("检查这行")
  await comment.fill("检查这行的返回值")
  await expect(comment).toHaveCSS("border-top-width", "0px")
  await expect(
    page.locator('[data-slot="reference-preview"]')
  ).not.toContainText("file://")
  if (artifacts)
    for (const colorScheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme })
      await page.getByRole("button", { name: "跳到原文" }).hover()
      await page.screenshot({
        animations: "disabled",
        path: path.join(artifacts, `draft-file-header-${colorScheme}.png`),
      })
    }
  await comment.press("Escape")
  await page.getByRole("button", { name: "发送", exact: true }).click()
  await expect(page.getByText("引用已收到", { exact: true })).toBeVisible()
  await page.reload()
  await expect(chip).toBeVisible()
  if (artifacts)
    await page.screenshot({
      path: path.join(artifacts, "reference-history.png"),
    })
  await chip.click()
  const preview = page.locator('[data-slot="reference-preview"]')
  await expect(preview).toContainText("检查这行的返回值")
  await expect(preview).not.toContainText("file://")
  await expect(preview).not.toContainText("local")
  const box = await preview.boundingBox()
  const pane = await chip
    .locator(
      'xpath=ancestor::*[contains(concat(" ",normalize-space(@class)," ")," flexlayout__tab ")][1]'
    )
    .boundingBox()
  expect(box!.x).toBeGreaterThanOrEqual(pane!.x)
  expect(box!.x + box!.width).toBeLessThanOrEqual(pane!.x + pane!.width + 1)
  const jump = preview.getByRole("button", { name: "跳到原文" })
  if (artifacts)
    for (const scheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme: scheme })
      await jump.hover()
      await page.screenshot({
        animations: "disabled",
        path: path.join(artifacts, `history-file-jump-${scheme}.png`),
      })
    }
  await jump.click()
  await expect(editor.locator(".reference-source-line")).toHaveText(
    "selected line"
  )
  if (artifacts)
    for (const colorScheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme })
      await page.screenshot({
        path: path.join(artifacts, `jump-file-${colorScheme}.png`),
      })
    }
  await expect(editor.locator(".reference-source-line")).toHaveCount(0)
  await expect(
    page.getByRole("tab", { name: "review.txt", exact: true })
  ).toHaveCount(1)
})

test("reply links open source files and images but never out of root", async ({
  page,
  fixture,
}) => {
  const root = fixture.state.workspaceDirectory
  await writeFile(
    path.join(root, "source.go"),
    "package main\n// selected\n// end\n"
  )
  await writeFile(
    path.join(root, "logo.png"),
    Buffer.from(
      "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+/6a8AAAAASUVORK5CYII=",
      "base64"
    )
  )
  await fixture.replies({
    text: `[源码](source.go#L2-L3) 和 \`source.go:2:1\`、[图片](${root}/logo.png)、[目录外](../secret.txt)、[站点](https://example.com) 和 <file://${root}/source.go#L2>。`,
  })
  await fixture.openApp(page)
  await startConversation(page, "打开回复链接")
  await expect(
    page.getByRole("link", { name: "源码", exact: true })
  ).toBeVisible()
  await expect(page.getByRole("link", { name: "源码", exact: true })).toHaveCSS(
    "cursor",
    "pointer"
  )
  await expect(
    page.getByRole("link", { name: "目录外", exact: true })
  ).toHaveCount(0)
  await expect(
    page.getByRole("link", {
      name: `file://${root}/source.go#L2`,
      exact: true,
    })
  ).toBeVisible()
  await expect(page.getByRole("link", { name: "站点" })).toHaveAttribute(
    "href",
    /example\.com/
  )
  if (artifacts)
    await page.screenshot({ path: path.join(artifacts, "links-reply.png") })
  await page.getByRole("link", { name: "源码", exact: true }).press("Enter")
  await expect(page.locator(".file-editor .cm-content:visible")).toContainText(
    "// selected"
  )
  await page.getByRole("tab", { name: /打开回复链接/ }).click()
  await page.getByRole("link", { name: "图片", exact: true }).click()
  await expect(page.locator(".file-pane:visible img")).toHaveAttribute(
    "src",
    /^data:image\/png;base64,/
  )
  if (artifacts)
    await page.screenshot({ path: path.join(artifacts, "links-image.png") })
})

test("mobile reply code wraps inline and only Markdown links open the workspace", async ({
  page,
  fixture,
}) => {
  await page.setViewportSize({ width: 390, height: 844 })
  const pods = [
    "openvaala/openvaala-world-659479f466-pz4wk",
    "openvaala-public/openvaala-relay-79bbdc5dcf-62mnf",
  ]
  const manifest = "services/k8s/openvaala/10-world.yaml",
    longPath =
      "services/k8s/openvaala-public/production/manifests/openvaala-relay-deployment.yaml"
  await fixture.replies({
    text: [
      ...pods.map((pod) => `- \`${pod}\` → \`v0.8.7-dev-34\`，Ready`),
      `- 配置：\`${manifest}\``,
      `- 清单：[${longPath}](${longPath}#L3-L9)，已更新。`,
      "- 执行 `kubectl apply` 后检查 `openvaala-world`。",
    ].join("\n"),
  })
  await fixture.openApp(page)
  await startConversation(page, "检查部署状态")
  const body = page.locator(".markdown-view")
  await expect(body.getByRole("link")).toHaveCount(1)
  await expect(body.getByRole("link", { name: longPath })).toHaveCSS(
    "display",
    "inline"
  )
  const listItem = body.locator("li").filter({ hasText: longPath })
  const fragments = await listItem
    .getByRole("link")
    .evaluate((el) =>
      Array.from(el.getClientRects(), (r) => ({ left: r.left, top: r.top }))
    )
  expect(fragments.length).toBeGreaterThan(1)
  expect(fragments[0].left).toBeGreaterThan(fragments[1].left)
  expect(fragments[0].top).toBeLessThan(fragments[1].top)
  if (artifacts)
    for (const colorScheme of ["dark", "light"] as const) {
      await page.emulateMedia({ colorScheme })
      await page.screenshot({
        animations: "disabled",
        path: path.join(artifacts, `reply-code-mobile-${colorScheme}.png`),
      })
    }
})

test.describe("mobile image file", () => {
  const { viewport, deviceScaleFactor, isMobile, hasTouch, userAgent } =
    devices["iPhone 13"]
  test.use({ viewport, deviceScaleFactor, isMobile, hasTouch, userAgent })
  test("pinch an image without zooming the page", async ({ page, fixture }) => {
    const name = "logo.png"
    await writeFile(
      path.join(fixture.state.workspaceDirectory, name),
      await readFile("public/icons/openvaala-512.png")
    )
    await fixture.replies({ text: "图片预览" })
    await fixture.openApp(page)
    await chooseDefaultWorkLocation(page)
    await getComposer(page).fill("查看图片")
    await page.getByRole("button", { name: "发送", exact: true }).tap()
    await expect(page).toHaveURL(/\/c\/[^/]+$/)
    await page.getByRole("button", { name: "切换对话详情" }).tap()
    const drawer = page.getByRole("dialog")
    await drawer.getByRole("tab", { name: "文件", exact: true }).tap()
    await drawer.getByRole("button", { name, exact: true }).tap()
    const img = page.getByRole("img", { name, exact: true })
    await expect(img).toBeVisible()
    const before = (await img.boundingBox())!
    const x = Math.round(before.x + before.width * 0.42),
      y = Math.round(before.y + before.height * 0.56)
    const scale = await page.evaluate(() => visualViewport!.scale)
    const cdp = await page.context().newCDPSession(page)
    const points = (r: number) => [
      { id: 1, x: x - r, y },
      { id: 2, x: x + r, y },
    ]
    await cdp.send("Input.dispatchTouchEvent", {
      type: "touchStart",
      touchPoints: points(28),
    })
    for (const r of [34, 42, 50, 56])
      await cdp.send("Input.dispatchTouchEvent", {
        type: "touchMove",
        touchPoints: points(r),
      })
    await cdp.send("Input.dispatchTouchEvent", {
      type: "touchEnd",
      touchPoints: [],
    })
    const after = (await img.boundingBox())!
    expect(after.width / before.width).toBeCloseTo(2, 1)
    expect((x - after.x) / after.width).toBeCloseTo(
      (x - before.x) / before.width,
      2
    )
    expect((y - after.y) / after.height).toBeCloseTo(
      (y - before.y) / before.height,
      2
    )
    expect(await page.evaluate(() => visualViewport!.scale)).toBe(scale)
    await expect(
      page.getByText(`${Math.round((after.width / 512) * 100)}%`, {
        exact: true,
      })
    ).toBeVisible()
    if (artifacts)
      await page.screenshot({
        path: path.join(artifacts, "reference-image-pinch.png"),
      })
    await cdp.send("Input.dispatchTouchEvent", {
      type: "touchStart",
      touchPoints: [{ id: 1, x, y }],
    })
    await cdp.send("Input.dispatchTouchEvent", {
      type: "touchMove",
      touchPoints: [{ id: 1, x: x + 25, y: y + 20 }],
    })
    await cdp.send("Input.dispatchTouchEvent", {
      type: "touchEnd",
      touchPoints: [],
    })
    expect((await img.boundingBox())!.x - after.x).toBeCloseTo(25, 0)
    await page.getByRole("button", { name: "适应窗口", exact: true }).tap()
    for (const expected of [512, before.width]) {
      await page.touchscreen.tap(x, y)
      await page.touchscreen.tap(x, y)
      await expect
        .poll(async () => (await img.boundingBox())!.width)
        .toBeCloseTo(expected, 0)
    }
  })
})
