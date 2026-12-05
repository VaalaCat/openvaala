import assert from "node:assert/strict"
import { test } from "node:test"
import { QueryClient } from "@tanstack/react-query"
import { ServerConnection } from "../api/server-connection"
import { diffOptions, gitStatusOptions } from "../query/files"
import { FileDocument } from "./file-document"

test("saving a file opened from the tree invalidates the session changes and diffs", async (t) => {
  const connection = new ServerConnection({
    serverID: "s",
    url: "ws://localhost",
    token: "",
  })
  t.mock.method(connection, "getServerID", () => "s")
  t.mock.method(connection, "call", async () => ({ revision: "saved" }))
  const queries = new QueryClient()
  const root = { conversation_id: "c", session_id: "session", path: "" },
    location = { ...root, executor_id: "local", path: "a.ts" }
  const file = new FileDocument(location, connection, queries)
  file.useDisk({
    executor_id: "local",
    cwd: "/work",
    revision: "base",
    content: "initial",
    read_only: false,
    is_binary: false,
    too_large: false,
  })
  file.update(
    file.editor!.update({ changes: { from: 0, insert: "new " } }).state
  )
  const cases: { queryKey: readonly unknown[]; invalid: boolean }[] = [
    { queryKey: gitStatusOptions(connection, root).queryKey, invalid: true },
    {
      queryKey: diffOptions(connection, location, {
        path: location.path,
        kind: "modified",
      }).queryKey,
      invalid: true,
    },
    {
      queryKey: gitStatusOptions(connection, { ...root, session_id: "other" })
        .queryKey,
      invalid: false,
    },
  ]
  for (const { queryKey } of cases) queries.setQueryData(queryKey, {})
  await file.save()
  assert.equal(file.$error.get(), null)
  for (const { queryKey, invalid } of cases)
    assert.equal(
      queries.getQueryState(queryKey)?.isInvalidated,
      invalid,
      JSON.stringify(queryKey)
    )
})
