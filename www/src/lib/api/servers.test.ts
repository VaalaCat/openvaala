import assert from "node:assert/strict"
import { test } from "node:test"
import {
  cleanTestStorage,
  setTestStorageKey,
  useTestStorageEngine,
} from "@nanostores/persistent"
import { $appState, type AppServerInput } from "./app-bridge"
import { ServerConnection } from "./server-connection"
import { parseWorldLink } from "./world-transport"
import {
  $activeServerURL,
  $servers,
  getPageServerURL,
  getServerConnectionPlan,
  getServerIdentityKey,
  getServerDisplay,
  parseRemoteServerLink,
  parseServerInput,
  removeServer,
  setActiveServerURL,
  syncWorldServerTarget,
  takeTokenFromHash,
  testServerConnection,
  upsertServer,
} from "./servers"

test("an expired remote token can only be replaced by a link for the same server", () => {
  const serverKey = Buffer.alloc(32, 1).toString("base64")
  const differentKey = Buffer.alloc(32, 2).toString("base64")
  const payload = Buffer.from(
    JSON.stringify({
      public_key: serverKey,
      entries: { direct_urls: ["wss://office.example"] },
    })
  ).toString("base64url")
  const link = `https://office.example/web/v1/#world=${payload}&token=replacement`
  for (const [value, key, expected] of [
    [link, serverKey, "replacement"],
    [link, differentKey, undefined],
    [link, undefined, "replacement"],
    ["ws://office.example/#token=replacement", serverKey, undefined],
  ] as const) {
    assert.equal(parseRemoteServerLink(value, key)?.token, expected)
  }
})

test("the route takes the first pool slot even when not checked", () => {
  const [a, b, c, d] = ["a", "b", "c", "d"].map((url) => ({ url, token: "" }))
  for (const [route, hidden, connections, overflow] of [
    [undefined, [], [a, b, c], [d]],
    [d, [], [d, a, b], [c]],
    [d, ["a", "d"], [d, b, c], []],
    [a, ["b", "c"], [a, d], []],
  ] as const) {
    assert.deepEqual(getServerConnectionPlan([a, b, c, d], route, hidden), {
      connections,
      overflow,
    })
  }
})

test("pool identity uses the saved World key regardless of the dialing URL", () => {
  for (const [url, publicKey, expected] of [
    ["ws://direct.example", undefined, "ws://direct.example"],
    ["https://first.example", "node-key", "world:node-key"],
    ["https://second.example", "node-key", "world:node-key"],
  ] as const)
    assert.equal(getServerIdentityKey({ url, publicKey }), expected)
})

test("invalid profiles stay editable and never take a foreground or background connection", () => {
  const valid = { url: "ws://example.test/api/v1/openvaala", token: "" }
  const world =
    "https://relay.test/web/v1/#world=" +
    Buffer.from(
      JSON.stringify({
        public_key: Buffer.alloc(32).toString("base64"),
        entries: { direct_urls: ["ws://[fe80::1%25wlan0]"] },
      })
    ).toString("base64url")
  for (const url of [
    "",
    "ws://:30443",
    "ws://host:70000",
    "ws://192.168.0.999",
    world,
    "https://relay.test/#world=bad",
  ]) {
    const bad = { url, name: "Office", token: "" }
    const entries = [bad, valid]
    assert.equal(getServerDisplay(bad).name, "Office")
    assert.equal(getServerDisplay({ url }).name, "—")
    for (const active of entries) {
      assert.deepEqual(
        getServerConnectionPlan(entries, active, []).connections,
        [valid]
      )
    }
    assert.equal(entries[0].url, url)
  }
})

test("takeTokenFromHash reads the token written by openvaala web", () => {
  const cases: { name: string; hash: string; want: string | undefined }[] = [
    { name: "token_only", hash: "#token=abc", want: "abc" },
    { name: "other_parameter", hash: "#other=1", want: undefined },
    { name: "empty_hash", hash: "", want: undefined },
    { name: "empty_token", hash: "#token=", want: undefined },
    { name: "no_leading_hash", hash: "token=abc", want: "abc" },
    {
      name: "query_escaped_token",
      hash: "#token=a%2Bb%2Fc%3D+d",
      want: "a+b/c= d",
    },
    { name: "token_among_others", hash: "#x=1&token=abc&y=2", want: "abc" },
  ]
  for (const { name, hash, want } of cases)
    assert.equal(takeTokenFromHash(hash), want, name)
})

test("server displays keep node identity separate from the connection host", () => {
  const link = (target: Record<string, unknown>) =>
    "https://web.example/web/v1/#world=" +
    Buffer.from(
      JSON.stringify({
        public_key: Buffer.alloc(32).toString("base64"),
        ...target,
      })
    ).toString("base64url")
  const url = link({
    node: "studio",
    domain: "team.internal",
    entries: {
      direct_urls: ["wss://direct.example:8790/prefix"],
      relays: ["wss://relay.example"],
    },
  })
  for (const { profile, route, expected } of [
    {
      profile: { url },
      route: undefined,
      expected: {
        name: "studio",
        nodeAddr: "studio@team.internal",
        host: "direct.example:8790",
        isWorld: true,
      },
    },
    {
      profile: { url, name: "公司台式机", nodeAddr: "studio@new.internal" },
      route: {
        kind: "relay",
        entry: "wss://relay.example",
        instance: "wss://relay-2.example/prefix",
      },
      expected: {
        name: "公司台式机",
        nodeAddr: "studio@new.internal",
        host: "relay-2.example",
        isWorld: true,
      },
    },
    {
      profile: { url },
      route: { kind: "direct", url: "wss://actual.example:9000/path" },
      expected: {
        name: "studio",
        nodeAddr: "studio@team.internal",
        host: "actual.example:9000",
        isWorld: true,
      },
    },
    {
      profile: {
        url: link({
          name: "工作站",
          entries: { relays: ["wss://relay.example"] },
        }),
      },
      route: undefined,
      expected: {
        name: "工作站",
        nodeAddr: undefined,
        host: "relay.example",
        isWorld: true,
      },
    },
    {
      profile: { url: "ws://localhost:8790/api/v1/openvaala" },
      route: undefined,
      expected: {
        name: "localhost",
        nodeAddr: undefined,
        host: "localhost:8790",
        isWorld: false,
      },
    },
  ] as const) {
    assert.deepEqual(getServerDisplay(profile, route), expected)
  }
})

test("World imports preserve original zone addresses from both profiles", (t) => {
  const before = $servers.get()
  t.after(() => $servers.set(before))
  const publicKey = Buffer.alloc(32).toString("base64")
  const link = (direct_urls: string[]) =>
    "https://relay.example/#world=" +
    Buffer.from(
      JSON.stringify({ public_key: publicKey, entries: { direct_urls } })
    ).toString("base64url")
  const imported = ["ws://[fe80::1%25wlan0]", "https://direct.example"]
  for (const saved of [
    ["ws://[fe80::1%25eth0]"],
    ["ws://[fe80::1%eth0]", "https://old.example"],
  ]) {
    $servers.set([{ url: link(saved), publicKey, token: "" }])
    const merged = upsertServer({ url: link(imported), token: "" })!
    const payload = JSON.parse(
      Buffer.from(merged.split("#world=")[1], "base64url").toString()
    )
    assert.deepEqual(payload.entries.direct_urls, [...imported, ...saved])
    assert.equal(getServerDisplay({ url: merged }).host, "direct.example")
  }
})

test("World imports keep known fallback entries until the node publishes its routes", (t) => {
  const origin = "https://browser.example"
  const originalWindow = Object.getOwnPropertyDescriptor(globalThis, "window")
  Object.defineProperty(globalThis, "window", {
    configurable: true,
    value: { location: { origin } },
  })
  const originalServers = $servers.get()
  const originalActiveURL = $activeServerURL.get()
  t.after(() => {
    $servers.set(originalServers)
    $activeServerURL.set(originalActiveURL)
    if (originalWindow)
      Object.defineProperty(globalThis, "window", originalWindow)
    else Reflect.deleteProperty(globalThis, "window")
  })

  const publicKey = Buffer.alloc(32).toString("base64")
  const link = (names: string[]) => {
    const target = {
      public_key: publicKey,
      name: "工作站",
      entries: {
        direct_urls: names.map((name) => `https://direct-${name}.example`),
        relays: names.map((name) => `https://relay-${name}.example`),
      },
    }
    return `${origin}/web/v1/#world=${Buffer.from(JSON.stringify(target)).toString("base64url")}`
  }

  for (const { imported, token, routes } of [
    { imported: ["a"], token: "original", routes: ["a", "b"] },
    { imported: ["c", "b"], token: "new", routes: ["c", "b", "a"] },
  ]) {
    const profile = {
      url: link(["a"]),
      token: "original",
      publicKey,
      nodeAddr: "studio@world.test",
    }
    $servers.set([profile])
    $activeServerURL.set(profile.url)
    syncWorldServerTarget(
      new ServerConnection({ ...profile }),
      link(["a", "b"])
    )

    const savedURL = upsertServer({
      url: `${link(imported)}&token=${token}`,
      token: "fallback",
    })

    assert.ok(savedURL)
    assert.equal($activeServerURL.get(), savedURL)
    const entries = parseWorldLink(savedURL).target.entries
    assert.deepEqual(entries, parseWorldLink(link(routes)).target.entries)
    const saved = $servers.get()[0]
    assert.deepEqual(saved, { ...profile, url: savedURL, token })

    const connection = new ServerConnection({ ...saved })
    syncWorldServerTarget(connection, link(["b"]))
    assert.deepEqual($servers.get(), [{ ...profile, url: link(["b"]), token }])
    assert.equal($activeServerURL.get(), link(["b"]))
  }
})

test("syncWorldServerTarget replaces only the entries of the same World profile", (t) => {
  const origin = "https://browser.example"
  const originalWindow = Object.getOwnPropertyDescriptor(globalThis, "window")
  Object.defineProperty(globalThis, "window", {
    configurable: true,
    value: { location: { origin } },
  })
  const originalServers = $servers.get()
  const originalActiveURL = $activeServerURL.get()
  t.after(() => {
    $servers.set(originalServers)
    $activeServerURL.set(originalActiveURL)
    if (originalWindow)
      Object.defineProperty(globalThis, "window", originalWindow)
    else Reflect.deleteProperty(globalThis, "window")
  })

  const publicKey = Buffer.alloc(32).toString("base64")
  const oldTarget = {
    public_key: publicKey,
    entries: { relays: ["https://old.example"] },
  }
  const newTarget = {
    public_key: publicKey,
    entries: { relays: ["https://new.example"] },
  }
  const makeURL = (page: string, target: typeof oldTarget) =>
    `${page}/web/v1/#world=${Buffer.from(JSON.stringify(target)).toString("base64url")}`
  const oldURL = makeURL(origin, oldTarget)
  const newURL = makeURL(origin, newTarget)
  const advertisedURL =
    makeURL("https://new.example", newTarget) + "&token=other"
  const directURL = "wss://node.example/api/v1/openvaala"
  const direct = { url: directURL, token: "direct-token" }
  const profile = {
    url: oldURL,
    token: "saved-token",
    publicKey,
    name: "Studio",
    serverID: "srv",
    nodeAddr: "studio@world.test",
  }

  for (const { name, url, remoteAccessURL, changes } of [
    {
      name: "同公钥替换入口",
      url: oldURL,
      remoteAccessURL: advertisedURL,
      changes: true,
    },
    {
      name: "不同公钥",
      url: oldURL,
      remoteAccessURL: makeURL(origin, {
        ...newTarget,
        public_key: Buffer.alloc(32, 1).toString("base64"),
      }),
      changes: false,
    },
    {
      name: "普通直连",
      url: directURL,
      remoteAccessURL: advertisedURL,
      changes: false,
    },
    {
      name: "入口无变化",
      url: oldURL,
      remoteAccessURL:
        makeURL("https://old.example", oldTarget) + "&token=other",
      changes: false,
    },
    {
      name: "链接无效",
      url: oldURL,
      remoteAccessURL: `${origin}/web/v1/#world=invalid`,
      changes: false,
    },
    {
      name: "状态没有链接",
      url: oldURL,
      remoteAccessURL: undefined,
      changes: false,
    },
  ]) {
    const saved = [profile, direct]
    $servers.set(saved)
    $activeServerURL.set(url)
    const connection = new ServerConnection(
      url === directURL ? { ...direct } : { ...profile }
    )
    const previousTarget = connection.entry.worldTarget

    syncWorldServerTarget(connection, remoteAccessURL)

    assert.equal(connection.entry.url, changes ? newURL : url, name)
    assert.deepEqual(
      connection.entry.worldTarget,
      changes ? newTarget : previousTarget,
      name
    )
    assert.equal($activeServerURL.get(), changes ? newURL : url, name)
    if (changes)
      assert.deepEqual(
        $servers.get(),
        [{ ...profile, url: newURL }, direct],
        name
      )
    else assert.strictEqual($servers.get(), saved, name)
  }
})

test("getPageServerURL follows the page protocol and host", () => {
  const cases: {
    name: string
    protocol: string
    host: string
    want: string
  }[] = [
    {
      name: "http_page",
      protocol: "http:",
      host: "127.0.0.1:8790",
      want: "ws://127.0.0.1:8790/api/v1/openvaala",
    },
    {
      name: "https_page",
      protocol: "https:",
      host: "vaala.example.com",
      want: "wss://vaala.example.com/api/v1/openvaala",
    },
  ]
  for (const { name, protocol, host, want } of cases)
    assert.equal(getPageServerURL({ protocol, host }), want, name)
})

test("parseServerInput normalizes web links, ws links, and bare hosts", () => {
  const cases = [
    {
      name: "http_web_link_with_hash_token",
      rawURL: "http://10.0.0.5:8790/web/v1/#token=secret-1",
      fallback: "old",
      want: {
        ok: true as const,
        url: "ws://10.0.0.5:8790/api/v1/openvaala",
        token: "secret-1",
        extractedToken: true,
      },
    },
    {
      name: "https_web_link_with_hash_token",
      rawURL: "https://gpu.vaala.dev/web/v1/#token=t%202",
      fallback: "",
      want: {
        ok: true as const,
        url: "wss://gpu.vaala.dev/api/v1/openvaala",
        token: "t 2",
        extractedToken: true,
      },
    },
    {
      name: "ws_url_with_query_token",
      rawURL: "ws://10.0.0.5:8790/api/v1/openvaala?token=qtok",
      fallback: "",
      want: {
        ok: true as const,
        url: "ws://10.0.0.5:8790/api/v1/openvaala",
        token: "qtok",
        extractedToken: true,
      },
    },
    {
      name: "bare_host_port_defaults_to_ws",
      rawURL: "10.0.0.8:8790",
      fallback: "manual",
      want: {
        ok: true as const,
        url: "ws://10.0.0.8:8790/api/v1/openvaala",
        token: "manual",
        extractedToken: false,
      },
    },
    {
      name: "empty_input_rejected",
      rawURL: "   ",
      fallback: "",
      want: { ok: false as const, error: "required" as const },
    },
    {
      name: "unsupported_scheme_rejected",
      rawURL: "ftp://10.0.0.5:21",
      fallback: "",
      want: { ok: false as const, error: "unsupportedScheme" as const },
    },
  ]
  for (const tc of cases)
    assert.deepEqual(parseServerInput(tc.rawURL, tc.fallback), tc.want, tc.name)
})

test("upsertServer, setActiveServerURL, and removeServer manage profiles cleanly", () => {
  const pageURL = "ws://127.0.0.1:8790/api/v1/openvaala"
  $servers.set([])
  $activeServerURL.set("")

  upsertServer({
    url: "ws://10.0.0.5:8790/api/v1/openvaala",
    token: "tok-1",
    name: "Dev Box",
  })
  assert.equal($servers.get().length, 1)
  assert.equal($servers.get()[0]?.name, "Dev Box")

  setActiveServerURL("ws://10.0.0.5:8790/api/v1/openvaala", pageURL)
  assert.equal($activeServerURL.get(), "ws://10.0.0.5:8790/api/v1/openvaala")

  // Editing URL updates active target in place.
  upsertServer({
    previous: $servers.get()[0],
    url: "wss://gpu.vaala.dev/api/v1/openvaala",
    token: "tok-2",
    name: "GPU",
  })
  assert.equal($activeServerURL.get(), "wss://gpu.vaala.dev/api/v1/openvaala")
  assert.equal($servers.get()[0]?.url, "wss://gpu.vaala.dev/api/v1/openvaala")

  // Deleting active server falls back to default page server.
  removeServer($servers.get()[0])
  assert.equal($servers.get().length, 0)
  assert.equal($activeServerURL.get(), "")
})

test("World profiles preserve the node and never fall back to the page socket", () => {
  const target = {
    node: "b",
    domain: "home.test",
    public_key: Buffer.alloc(32).toString("base64"),
    entries: { relays: ["wss://relay.test/prefix"] },
  }
  const link = (node: typeof target) =>
    "https://relay.test/web/v1/#world=" +
    Buffer.from(JSON.stringify(node)).toString("base64url")
  for (const node of ["a", "b"]) {
    const url = link({ ...target, node })
    assert.deepEqual(parseServerInput(url, "key"), {
      ok: true,
      url,
      token: "key",
      worldTarget: { ...target, node },
      extractedToken: false,
    })
  }
  for (const bad of [
    link(target) + "#world=extra",
    link({ ...target, domain: "-bad.test" }),
    link({ ...target, domain: "test:0" }),
    link({ ...target, entries: { relays: ["wss://user@host"] } }),
  ])
    assert.deepEqual(parseServerInput(bad, "secret"), {
      ok: false,
      error: "invalid",
    })
})

test("a new link updates a World profile by public key and preserves its custom name", () => {
  $servers.set([])
  for (const [i, token] of ["old", "a+&=% b"].entries()) {
    const target = {
      name: "studio" + i,
      public_key: Buffer.alloc(32).toString("base64"),
      entries: { relays: ["https://relay" + i + ".test"] },
    }
    const url =
      "https://example.test/web/v1/#world=" +
      Buffer.from(JSON.stringify(target)).toString("base64url") +
      "&token=" +
      encodeURIComponent(token)
    const parsed = parseServerInput(url)
    assert.ok(parsed.ok)
    assert.equal(parsed.token, token)
    assert.equal(getServerDisplay(parsed).name, target.name)
    upsertServer({
      url: parsed.url,
      token: parsed.token,
      name: i === 0 ? "My studio" : undefined,
    })
    assert.equal($servers.get().length, 1)
    assert.equal($servers.get()[0].name, "My studio")
    assert.equal($servers.get()[0].token, token)
  }
})

test("standalone connection tests dial the entered address and token directly", async (t) => {
  // 1. 记录临时 WebSocket 地址，未回复的握手按测试时限结束。
  const original = globalThis.WebSocket
  const addresses: string[] = []
  class Socket {
    constructor(url: string) {
      addresses.push(url)
    }
    close() {}
  }
  Object.defineProperty(globalThis, "WebSocket", {
    configurable: true,
    value: Socket,
  })
  t.after(() => {
    Object.defineProperty(globalThis, "WebSocket", {
      configurable: true,
      value: original,
    })
  })
  const entry = parseServerInput("ws://new.example", "new token")
  assert.ok(entry.ok)
  assert.deepEqual(await testServerConnection(entry, 1), {
    ok: false,
    reason: "timeout",
  })
  assert.deepEqual(addresses, [
    "ws://new.example/api/v1/openvaala?token=new%20token",
  ])
})

test("restoring a zone-only World link keeps its identity for later imports", async (t) => {
  useTestStorageEngine()
  t.after(cleanTestStorage)
  const publicKey = Buffer.alloc(32).toString("base64")
  const link = (url: string) =>
    "https://relay.test/#world=" +
    Buffer.from(
      JSON.stringify({ public_key: publicKey, entries: { direct_urls: [url] } })
    ).toString("base64url")
  const zone = "ws://[fe80::1%25wlan0]"
  setTestStorageKey(
    "openvaala.servers",
    JSON.stringify([{ url: link(zone), name: "Saved", token: "" }])
  )
  const restored: typeof import("./servers") = await import(
    "./servers.ts?restore-zone" as string
  )
  assert.equal(restored.$servers.get()[0].publicKey, publicKey)
  const direct = "wss://direct.test"
  const merged = restored.upsertServer({ url: link(direct), token: "" })!
  assert.equal(restored.$servers.get().length, 1)
  assert.equal(restored.$servers.get()[0].name, "Saved")
  assert.deepEqual(parseWorldLink(merged).target.entries.direct_urls, [
    direct,
    zone,
  ])
})

test("deleting one empty host profile keeps the other profile's visibility by ID", async (t) => {
  let saved: AppServerInput[] = []
  Object.defineProperty(globalThis, "window", {
    configurable: true,
    value: {
      mygo: {
        async call(
          _method: string,
          _active: string,
          servers: AppServerInput[]
        ) {
          saved = servers
        },
      },
    },
  })
  t.after(() => {
    Reflect.deleteProperty(globalThis, "window")
    $appState.set(undefined)
  })
  const hosted: typeof import("./servers") = await import(
    "./servers.ts?visibility" as string
  )
  for (const hidden of [true, false]) {
    $appState.set({
      platform: "mobile",
      language: "en",
      uiMode: "webview",
      theme: "dark",
      linkOpenBehavior: "system",
      activeServerId: "local",
      servers: [
        {
          id: "local",
          isLocal: true,
          url: "ws://127.0.0.1/api/v1/openvaala",
          proxyBase: "http://127.0.0.1:1234/_app/key/local",
        },
        {
          id: "one",
          url: "",
          hidden,
          proxyBase: "http://127.0.0.1:1234/_app/key/one",
        },
        {
          id: "two",
          url: "",
          hidden: !hidden,
          proxyBase: "http://127.0.0.1:1234/_app/key/two",
        },
      ],
    })
    hosted.removeServer(hosted.$servers.get()[1])
    await Promise.resolve()
    assert.deepEqual(
      saved.map(({ id, hidden }) => [id, hidden]),
      [
        ["local", false],
        ["two", !hidden],
      ]
    )
  }
})
