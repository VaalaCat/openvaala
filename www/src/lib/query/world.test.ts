import assert from "node:assert/strict"
import { test } from "node:test"
import { QueryClient, QueryObserver } from "@tanstack/react-query"
import type { NodeStatus } from "../api/protocol.gen"
import { ServerConnection } from "../api/server-connection"
import { $activeServerURL, $servers, upsertServer } from "../api/servers"
import { parseWorldLink } from "../api/world-transport"
import { worldStatusOptions } from "./world"

test("World status only saves entries from a successful RPC after switching back to a node", async (t) => {
  const origin = "https://browser.example"
  const originalWindow = Object.getOwnPropertyDescriptor(globalThis, "window")
  const originalServers = $servers.get()
  const originalActiveURL = $activeServerURL.get()
  const client = new QueryClient()
  Object.defineProperty(globalThis, "window", {
    configurable: true,
    value: { location: { origin } },
  })
  t.after(() => {
    client.clear()
    $servers.set(originalServers)
    $activeServerURL.set(originalActiveURL)
    if (originalWindow)
      Object.defineProperty(globalThis, "window", originalWindow)
    else Reflect.deleteProperty(globalThis, "window")
  })

  const relayA = "https://relay-a.example"
  const relayB = "https://relay-b.example"
  const publicKey = Buffer.alloc(32).toString("base64")
  const link = (relays: string[]) => {
    const target = { public_key: publicKey, entries: { relays } }
    return `${origin}/web/v1/#world=${Buffer.from(JSON.stringify(target)).toString("base64url")}`
  }
  const oldURL = link([relayA])
  const newURL = link([relayB])
  const oldStatus: NodeStatus = {
    revoked: false,
    enabled: true,
    admin_enabled: false,
    node_addr: "studio@world.test",
    server_url: "",
    connected: true,
    pending_outbox_count: 0,
    remote_access_url: oldURL,
  }
  $servers.set([{ url: oldURL, token: "old", publicKey }])
  $activeServerURL.set("")
  const previous = new ServerConnection({ url: oldURL, token: "old" })
  t.mock.method(previous, "getServerID", () => "studio")
  client.setQueryData(worldStatusOptions(previous).queryKey, oldStatus)

  const importedURL = upsertServer({ url: newURL, token: "new" })
  assert.ok(importedURL)
  $activeServerURL.set(importedURL)
  const connection = new ServerConnection({ url: importedURL, token: "new" })
  t.mock.method(connection, "getServerID", () => "studio")
  let status = oldStatus
  const call = t.mock.method(connection, "call", async () => {
    if (status === oldStatus) throw new Error("World status unavailable")
    return status
  })
  const observer = new QueryObserver(client, {
    ...worldStatusOptions(connection),
    retry: false,
  })
  const savedRelays = () =>
    parseWorldLink($servers.get()[0].url).target.entries.relays

  assert.deepEqual(observer.getCurrentResult().data, oldStatus)
  assert.equal(call.mock.callCount(), 0)
  assert.deepEqual(savedRelays(), [relayB, relayA])
  const failed = await observer.refetch()
  assert.equal(failed.error?.message, "World status unavailable")
  assert.deepEqual(failed.data, oldStatus)
  assert.deepEqual(savedRelays(), [relayB, relayA])
  assert.equal($activeServerURL.get(), importedURL)

  status = { ...oldStatus, remote_access_url: newURL }
  const succeeded = await observer.refetch()
  assert.deepEqual(succeeded.data, status)
  assert.deepEqual(savedRelays(), [relayB])
  assert.equal($activeServerURL.get(), newURL)
  assert.equal(connection.entry.url, newURL)
})
