import { execFileSync } from "node:child_process"
import { mkdir, writeFile, readFile, rm } from "node:fs/promises"
import path from "node:path"
import {
  test,
  expect,
  openRightPanel,
  startConversation,
  getNewConversationLink,
} from "./fixture"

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
  await edit.fill("package review\n\nconst version = 2")
  await page.getByRole("button", { name: "保存", exact: true }).click()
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
  } finally {
    await rm(path.join(root, ".git"), { recursive: true, force: true })
  }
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
  await quote.click()
  const comment = page.getByRole("textbox", { name: "添加评论", exact: true })
  await comment.fill("检查这行")
  await comment.press("Enter")
  const chip = page.getByRole("button", { name: "review.txt:2", exact: true })
  await expect(chip).toBeVisible()
  await chip.click()
  await expect(comment).toHaveValue("检查这行")
  await comment.fill("检查这行的返回值")
  await comment.press("Escape")
  await page.getByRole("button", { name: "发送", exact: true }).click()
  await expect(page.getByText("引用已收到", { exact: true })).toBeVisible()
  await page.reload()
  await expect(chip).toBeVisible()
  await chip.click()
  const preview = page.locator('[data-slot="reference-preview"]')
  await expect(preview).toContainText("检查这行的返回值")
  await preview.getByRole("button", { name: "跳到原文" }).click()
  await expect(editor).toContainText("selected line")
})
