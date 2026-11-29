import test from "node:test"
import { EventEmitter, once } from "node:events"
import { setImmediate } from "node:timers/promises"
import assert from "node:assert/strict"
import relayVectors from "../../../../pkg/world/testdata/relay-hrw.json" with { type: "json" }
import vectors from "../../../../pkg/world/testdata/channel-v2.json" with { type: "json" }
import {
  formatWorldConnectionRoute,
  selectRelayInstances,
  WorldTransport,
  createWorldHello,
  openWorldChannel,
} from "./world-transport"
import { createInstance } from "i18next"
import en from "../../i18n/locales/en.json"
import zhCN from "../../i18n/locales/zh-CN.json"

for (const { name, instances, key, selected } of relayVectors) {
  test("relay HRW: " + name, async () => {
    assert.deepEqual(
      await selectRelayInstances(
        instances,
        Uint8Array.from(Buffer.from(key, "base64url"))
      ),
      selected
    )
  })
}

test("world transport matches Go vectors", async () => {
  const v = vectors.cases.find((v) => v.purpose === "rpc")!
  const bytes = (s: string) => Uint8Array.from(Buffer.from(s, "base64"))
  const hello = bytes(v.hello)
  const privateKey = await crypto.subtle.importKey(
    "jwk",
    {
      kty: "OKP",
      crv: "X25519",
      x: Buffer.from(hello.slice(51)).toString("base64url"),
      d: Buffer.from(v.dial_ephemeral_private, "base64").toString("base64url"),
    },
    "X25519",
    false,
    ["deriveBits"]
  )
  assert.deepEqual(
    createWorldHello(bytes(v.channel_id), hello.slice(19, 51), hello.slice(51)),
    hello
  )
  const channel = await openWorldChannel(privateKey, hello, bytes(v.ready))
  assert.deepEqual(
    await channel.encrypt(bytes(v.dial_plaintext)),
    bytes(v.dial_frame)
  )
  assert.deepEqual(
    await channel.decrypt(bytes(v.accept_frame)),
    bytes(v.accept_plaintext)
  )
  await assert.rejects(channel.decrypt(bytes(v.accept_frame)))
  const badReady = bytes(v.ready)
  badReady[95] ^= 1
  await assert.rejects(openWorldChannel(privateKey, hello, badReady))
})

for (const stalledAt of ["open", "ready"]) {
  test(`World dial tries the relay when direct stalls before ${stalledAt}`, async (t) => {
    const routes: URL[] = []
    const closed: URL[] = []
    const events = new EventEmitter()
    const stalled = once(events, "stalled")
    class Socket {
      onopen?: () => void
      readonly url: URL
      constructor(url: URL) {
        this.url = url
        routes.push(url)
        if (routes.length === 1 && stalledAt === "ready")
          queueMicrotask(() => this.onopen?.())
        else events.emit("stalled")
      }
      send() {
        events.emit("stalled")
      }
      close() {
        closed.push(this.url)
      }
    }
    t.mock.property(
      globalThis,
      "WebSocket",
      Socket as unknown as typeof WebSocket
    )
    t.mock.method(
      globalThis,
      "fetch",
      async () => new Response(null, { status: 404 })
    )
    t.mock.timers.enable({ apis: ["setTimeout"] })
    const transport = new WorldTransport(
      {
        node: "b",
        domain: "home.test",
        public_key: Buffer.alloc(32).toString("base64"),
        entries: {
          direct_urls: ["https://direct.test"],
          relays: ["https://relay.test"],
        },
      },
      "secret"
    )
    try {
      await stalled
      assert.equal(routes[0].pathname, "/world/v1/direct")
      assert.equal(routes.length, 1)
      t.mock.timers.tick(2000)
      await setImmediate()
      assert.deepEqual(closed, [routes[0]])
      assert.equal(routes[1].pathname, "/world/v1/relay/dial")
    } finally {
      transport.close()
    }
  })
}

for (const { entries, instance, expected } of [
  {
    entries: { direct_urls: ["https://direct-route.test:8790"] },
    instance: undefined,
    expected: { kind: "direct", url: "https://direct-route.test:8790" },
  },
  {
    entries: { relays: ["https://single-route.test"] },
    instance: undefined,
    expected: {
      kind: "relay",
      entry: "https://single-route.test",
      instance: "https://single-route.test",
    },
  },
  {
    entries: { relays: ["https://multi-route.test"] },
    instance: "wss://instance-route.test",
    expected: {
      kind: "relay",
      entry: "https://multi-route.test",
      instance: "wss://instance-route.test",
    },
  },
]) {
  test(`World transport exposes the authenticated route for ${Object.values(entries)[0]}`, async (t) => {
    const vector = vectors.cases.find((v) => v.purpose === "rpc")!
    const ready = Uint8Array.from(Buffer.from(vector.ready, "base64"))
    const auth = Uint8Array.from(Buffer.from(vector.accept_frame, "base64"))
    const events = new EventEmitter()
    class Socket {
      onopen?: () => void
      onclose?: () => void
      onmessage?: (event: { data: ArrayBuffer }) => void
      private writes = 0
      constructor(url: URL) {
        assert.equal(
          url.host,
          new URL(instance ?? Object.values(entries)[0][0]).host
        )
        queueMicrotask(() => this.onopen?.())
        events.on("drop", () => this.onclose?.())
      }
      send() {
        this.onmessage?.({ data: (++this.writes === 1 ? ready : auth).buffer })
      }
      close() {}
    }
    t.mock.property(
      globalThis,
      "WebSocket",
      Socket as unknown as typeof WebSocket
    )
    t.mock.method(globalThis, "fetch", async () =>
      instance
        ? Response.json({ instances: [instance] })
        : new Response(null, { status: 404 })
    )
    // 加密协议由上面的 Go 向量覆盖，这里只替换对端签名与认证响应。
    t.mock.method(crypto.subtle, "verify", async () => true)
    t.mock.method(
      crypto.subtle,
      "decrypt",
      async () => new TextEncoder().encode('{"ok":true}').buffer
    )
    const transport = new WorldTransport(
      {
        entries,
        public_key: Buffer.from(vector.hello, "base64")
          .subarray(19, 51)
          .toString("base64"),
      },
      "secret"
    )
    try {
      const opened = once(events, "open")
      transport.onopen = () => {
        events.emit("open", transport.route)
      }
      transport.onclose = () => {
        events.emit("close", transport.route)
      }
      assert.equal(transport.route, undefined)
      assert.deepEqual(await opened, [expected])
      const closed = once(events, "close")
      events.emit("drop")
      assert.deepEqual(await closed, [undefined])
    } finally {
      transport.close()
    }
  })
}

test("World connection labels show hosts and distinguish a relay instance from its entry", async () => {
  const i18n = createInstance()
  await i18n.init({
    lng: "en",
    resources: { en: { translation: en }, "zh-CN": { translation: zhCN } },
  })
  for (const { route, short, full, zh } of [
    {
      route: { kind: "direct", url: "wss://direct.test:8790/prefix" },
      short: "direct direct.test:8790",
      full: "direct direct.test:8790",
      zh: "直连 direct.test:8790",
    },
    {
      route: {
        kind: "relay",
        entry: "https://entry.test",
        instance: "wss://entry.test/",
      },
      short: "via entry.test",
      full: "via entry.test",
      zh: "经 entry.test",
    },
    {
      route: {
        kind: "relay",
        entry: "https://entry.test",
        instance: "wss://relay.test/prefix",
      },
      short: "via relay.test",
      full: "via relay.test (entry.test)",
      zh: "经 relay.test（entry.test）",
    },
    {
      route: { kind: "direct", url: "unparseable" },
      short: "direct unparseable",
      full: "direct unparseable",
      zh: "直连 unparseable",
    },
  ] as const) {
    assert.equal(formatWorldConnectionRoute(route, i18n.getFixedT("en")), short)
    assert.equal(
      formatWorldConnectionRoute(route, i18n.getFixedT("en"), true),
      full
    )
    assert.equal(
      formatWorldConnectionRoute(route, i18n.getFixedT("zh-CN"), true),
      zh
    )
  }
})
