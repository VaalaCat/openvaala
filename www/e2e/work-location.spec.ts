import path from "node:path"
import {
  chooseDefaultWorkLocation,
  expect,
  getMessages,
  startConversationAtCurrentLocation,
  test,
} from "./fixture"

test("chooses a work directory, then finds the conversation by project and search", async ({
  page,
  fixture,
}) => {
  await fixture.openApp(page)
  await chooseDefaultWorkLocation(page)
  const project = path.join(
    fixture.state.workspaceDirectory,
    "projects",
    "project-one"
  )
  const directory = page.getByRole("combobox", {
    name: "工作目录",
    exact: true,
  })
  await directory.fill(project)
  await directory.press("Escape")
  const title = "检查项目部署"
  await startConversationAtCurrentLocation(page, title)
  await expect(getMessages(page).getByText("ok", { exact: true })).toBeVisible()
  const projectRow = page.getByRole("listitem").filter({
    has: page.getByRole("button", { name: "project-one", exact: true }),
  })
  await expect(
    projectRow.getByRole("link", { name: title, exact: true })
  ).toBeVisible()
  await page.getByRole("link", { name: "新对话", exact: true }).click()
  const search = page.getByRole("button", { name: "搜索对话", exact: true })
  await search.click()
  await page.getByRole("textbox", { name: "搜索对话", exact: true }).fill(title)
  await page
    .getByRole("dialog", { name: "搜索对话", exact: true })
    .getByRole("link", { name: title, exact: true })
    .click()
  await expect(
    getMessages(page).getByText(title, { exact: true })
  ).toBeVisible()
})
