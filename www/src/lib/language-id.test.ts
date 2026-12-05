import assert from "node:assert/strict"
import { test } from "node:test"
import { getFileLanguage, getFenceLanguage } from "./language-id"

test("file paths and fence labels share language identities", () => {
  for (const [path, fence, id] of [
    ["pkg/agent/agent.go", "go", "go"],
    ["www/src/a.test.ts", "TS", "typescript"],
    ["C:\\work\\Dockerfile", "docker", "docker"],
    ["/root/.gitignore", ".gitignore", ".gitignore"],
    ["main.MTS", "typescript", "typescript"],
    [".bashrc", "sh", "shellscript"],
    ["view.svg", "xml", "xml"],
    ["values.YML", "yaml", "yaml"],
    ["data.csv", "CSV", "csv"],
  ]) {
    assert.equal(getFileLanguage(path), id, path)
    assert.equal(getFenceLanguage(fence), id, fence)
  }
})
