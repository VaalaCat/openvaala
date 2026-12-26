import test from "node:test"
import { EventEmitter, once } from "node:events"
import { setImmediate } from "node:timers/promises"
import assert from "node:assert/strict"
import { deflateRawSync, inflateRawSync } from "node:zlib"
import { randomBytes } from "node:crypto"
import relayVectors from "../../../../pkg/world/peer/testdata/relay-hrw.json" with { type: "json" }
import vectors from "../../../../pkg/world/peer/testdata/channel-v3.json" with { type: "json" }
import {
  connectionBudget,
  formatWorldConnectionRoute,
  getWorldDialEntries,
  parseWorldLink,
  selectRelayInstances,
  WorldTransport,
  createWorldHello,
  openWorldChannel,
} from "./world-transport"
import { i18n as webI18n, initializeI18n } from "../../i18n"
import { createInstance } from "i18next"
import en from "../../i18n/locales/en.json"
import zhCN from "../../i18n/locales/zh-CN.json"

test("World keeps usable candidates without rewriting the saved link", () => {
  const relay = "https://relay.example:30443"
  for (const invalid of [
    "ws://[fe80::1%wlan0]",
    "ws://[fe80::1%25eth0]",
    "https://host:70000",
  ]) {
    const target = {
      public_key: Buffer.alloc(32).toString("base64"),
      entries: { direct_urls: [invalid], relays: [invalid, relay] },
    }
    const link =
      "https://page.example/web/v1/#world=" +
      Buffer.from(JSON.stringify(target)).toString("base64url")
    const parsed = parseWorldLink(link)
    assert.equal(parsed.url, link)
    assert.deepEqual(parsed.target.entries, target.entries)
    assert.deepEqual(getWorldDialEntries(parsed.target), {
      direct: [],
      relays: [relay],
    })
  }
})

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

const rpcVector = vectors.cases.find((v) => v.purpose === "rpc")!
const bytes = (s: string) => Uint8Array.from(Buffer.from(s, "base64"))

async function importDialKey(v: typeof rpcVector) {
  const hello = bytes(v.hello)
  return crypto.subtle.importKey(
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
}

test("world transport matches Go vectors", async () => {
  const v = rpcVector
  const hello = bytes(v.hello)
  const privateKey = await importDialKey(v)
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

test("world connection budget includes each direct and at most two candidates per relay", () => {
  const public_key = rpcVector.hello.slice(0, 44)
  for (const { target, expected } of [
    { target: undefined, expected: 10_000 },
    {
      target: { public_key, entries: { direct_urls: ["direct"] } },
      expected: 31_000,
    },
    {
      target: {
        public_key,
        entries: { direct_urls: ["first", "second"], relays: ["a", "b", "c"] },
      },
      expected: 38_000,
    },
  ])
    assert.equal(connectionBudget(target), expected)
})

test("World encrypts with an encoding flag and compresses only when useful", async (t) => {
  for (const { name, plain, compressed } of [
    { name: "at threshold", plain: new Uint8Array(16_384), compressed: false },
    {
      name: "above threshold and compressible",
      plain: new Uint8Array(16_385),
      compressed: true,
    },
    {
      name: "above threshold but already dense",
      plain: Uint8Array.from(randomBytes(17_000)),
      compressed: false,
    },
  ])
    await t.test(name, async (t) => {
      t.mock.method(crypto.subtle, "verify", async () => true)
      const channel = await openWorldChannel(
        await importDialKey(rpcVector),
        bytes(rpcVector.hello),
        bytes(rpcVector.ready)
      )
      const captured = t.mock.method(crypto.subtle, "encrypt")
      const encrypted = await channel.encrypt(plain)
      const payload = captured.mock.calls[0].arguments[2] as Uint8Array
      assert.equal(payload[0], compressed ? 1 : 0)
      if (compressed) {
        assert.ok(encrypted.length < plain.length)
        assert.deepEqual(
          Uint8Array.from(inflateRawSync(payload.subarray(1))),
          plain
        )
      } else assert.deepEqual(payload.subarray(1), plain)
    })
})

test("World inflates raw DEFLATE up to the plaintext limit", async (t) => {
  for (const { name, plaintextBytes, flag, error } of [
    { name: "valid compressed payload", plaintextBytes: 16_385, flag: 1 },
    {
      name: "payload above the limit",
      plaintextBytes: 32 * 1024 * 1024 + 1,
      flag: 1,
      error: /exceeds limit/,
    },
    {
      name: "invalid encoding flag",
      plaintextBytes: 1,
      flag: 2,
      error: /invalid world compression flag/,
    },
  ])
    await t.test(name, async (t) => {
      t.mock.method(crypto.subtle, "verify", async () => true)
      const channel = await openWorldChannel(
        await importDialKey(rpcVector),
        bytes(rpcVector.hello),
        bytes(rpcVector.ready)
      )
      const plain = new Uint8Array(plaintextBytes).fill(123)
      const payload = Buffer.concat([
        Buffer.from([flag]),
        deflateRawSync(plain),
      ])
      t.mock.method(
        crypto.subtle,
        "decrypt",
        async () => Uint8Array.from(payload).buffer
      )
      const received = channel.decrypt(bytes(rpcVector.accept_frame))
      if (error) await assert.rejects(received, error)
      else assert.deepEqual(await received, plain)
    })
})

test("World reports the version required by the peer or an incomplete handshake", async (t) => {
  await initializeI18n()
  await webI18n.changeLanguage("zh-CN")
  for (const { name, version, expected } of [
    {
      name: "peer sends its expected version",
      version: 4,
      expected: /World 通道版本不匹配（对端需要 v4）/,
    },
    {
      name: "old peer closes without a ready frame",
      version: undefined,
      expected: /World 握手未完成/,
    },
  ])
    await t.test(name, async (t) => {
      class Socket {
        onopen?: () => void
        onclose?: (event: CloseEvent) => void
        onmessage?: (event: { data: ArrayBuffer }) => void
        constructor() {
          queueMicrotask(() => this.onopen?.())
        }
        send() {
          if (version === undefined) this.onclose?.(new CloseEvent("close"))
          else this.onmessage?.({ data: Uint8Array.of(version).buffer })
        }
        close() {}
      }
      t.mock.property(
        globalThis,
        "WebSocket",
        Socket as unknown as typeof WebSocket
      )
      const transport = new WorldTransport(
        {
          public_key: Buffer.alloc(32).toString("base64"),
          entries: { direct_urls: ["https://old-peer.test"] },
        },
        "token"
      )
      t.after(() => transport.close())
      const closed = await new Promise<CloseEvent>((resolve) => {
        transport.onclose = resolve
      })
      assert.equal(closed.code, 4004)
      assert.match(closed.reason, expected)
    })
})

test(
  "World dial reports each failed candidate with its route and reason",
  { timeout: 3000 },
  async (t) => {
    class Socket {
      onclose?: (event: CloseEvent) => void
      constructor(url: URL) {
        const reason = url.pathname.endsWith("/direct")
          ? "direct refused"
          : "target not attached"
        queueMicrotask(() =>
          this.onclose?.(new CloseEvent("close", { code: 4004, reason }))
        )
      }
      close() {}
    }
    t.mock.property(
      globalThis,
      "WebSocket",
      Socket as unknown as typeof WebSocket
    )
    t.mock.method(globalThis, "fetch", async () =>
      Response.json({ instances: ["wss://failed-instance.test"] })
    )
    const transport = new WorldTransport(
      {
        public_key: Buffer.alloc(32).toString("base64"),
        entries: {
          direct_urls: ["https://failed-direct.test"],
          relays: ["https://failed-entry.test"],
        },
      },
      "secret"
    )
    t.after(() => transport.close())
    const event = await new Promise<CloseEvent>((resolve) => {
      transport.onclose = resolve
    })
    assert.equal(event.code, 4004)
    assert.match(
      event.reason,
      /direct https:\/\/failed-direct\.test: .*direct refused/
    )
    assert.match(
      event.reason,
      /relay wss:\/\/failed-instance\.test \(https:\/\/failed-entry\.test\): .*target not attached/
    )
  }
)

for (const {
  entries,
  instance,
  expected,
  stalled,
  slowDiscovery,
  unauthorized,
} of [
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
  {
    entries: { relays: ["https://blackhole.test", "https://fast-entry.test"] },
    instance: "wss://fast-instance.test",
    expected: {
      kind: "relay",
      entry: "https://fast-entry.test",
      instance: "wss://fast-instance.test",
    },
    stalled: "blackhole.test",
  },
  {
    entries: {
      relays: ["https://slow-discovery.test", "https://working-entry.test"],
    },
    instance: "wss://working-instance.test",
    expected: {
      kind: "relay",
      entry: "https://working-entry.test",
      instance: "wss://working-instance.test",
    },
    slowDiscovery: "slow-discovery.test",
  },
  {
    entries: {
      direct_urls: ["https://blackhole-direct.test"],
      relays: ["https://relay-races-direct.test"],
    },
    instance: "wss://relay-winner.test",
    expected: {
      kind: "relay",
      entry: "https://relay-races-direct.test",
      instance: "wss://relay-winner.test",
    },
    stalled: "blackhole-direct.test",
  },
  {
    entries: { direct_urls: ["https://denied-direct.test"] },
    unauthorized: true,
  },
]) {
  test(
    `World transport exposes the authenticated route for ${Object.values(entries)[0]}`,
    { timeout: 3000 },
    async (t) => {
      const vector = vectors.cases.find((v) => v.purpose === "rpc")!
      const ready = Uint8Array.from(Buffer.from(vector.ready, "base64"))
      const auth = Uint8Array.from(Buffer.from(vector.accept_frame, "base64"))
      const events = new EventEmitter()
      const dialedHosts: string[] = []
      const closedHosts: string[] = []
      let discoveryCancelled = false
      class Socket {
        onopen?: () => void
        onclose?: (event: CloseEvent) => void
        onmessage?: (event: { data: ArrayBuffer }) => void
        readonly url: URL
        private writes = 0
        constructor(url: URL) {
          this.url = url
          dialedHosts.push(url.host)
          if (url.host === stalled) return
          assert.equal(
            url.host,
            new URL(instance ?? Object.values(entries)[0][0]).host
          )
          queueMicrotask(() => this.onopen?.())
          events.on("drop", () => this.onclose?.(new CloseEvent("close")))
        }
        send() {
          this.writes++
          // 只有客户端已连续写出 token 和 initialize，才交付认证回复。
          if (this.writes === 1) this.onmessage?.({ data: ready.buffer })
          if (this.writes === 3) {
            this.onmessage?.({ data: auth.buffer })
            if (!unauthorized) {
              const rpc = auth.slice()
              rpc[0] = 2
              this.onmessage?.({ data: rpc.buffer })
            }
          }
        }
        close() {
          closedHosts.push(this.url.host)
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
        async (url: URL, options: RequestInit) => {
          if (url.host === slowDiscovery)
            return new Promise<Response>((_, reject) => {
              options.signal!.addEventListener(
                "abort",
                () => {
                  discoveryCancelled = true
                  reject(options.signal!.reason)
                },
                { once: true }
              )
            })
          return instance && url.host !== stalled
            ? Response.json({ instances: [instance] })
            : new Response(null, { status: 404 })
        }
      )
      // 加密协议由上面的 Go 向量覆盖，这里只替换对端签名与认证响应。
      t.mock.method(crypto.subtle, "verify", async () => true)
      const encryptedPayloads = t.mock.method(crypto.subtle, "encrypt")
      t.mock.method(
        crypto.subtle,
        "decrypt",
        async (algorithm: AesGcmParams) =>
          new TextEncoder().encode(
            new Uint8Array(algorithm.iv as ArrayBuffer)[4] === 1
              ? unauthorized
                ? '\u0000{"error":"unauthorized"}'
                : '\u0000{"ok":true}'
              : '\u0000{"id":1,"result":{}}'
          ).buffer
      )
      if (stalled) t.mock.timers.enable({ apis: ["setTimeout"] })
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
        const closed = once(events, "close")
        const messages = once(events, "message")
        transport.onopen = () =>
          transport.send('{"id":1,"method":"initialize"}')
        transport.onmessage = ({ data }) =>
          events.emit("message", data, transport.route)
        transport.onclose = ({ code }) => {
          events.emit("close", code, transport.route)
        }
        assert.equal(transport.route, undefined)
        if (stalled) {
          await setImmediate()
          t.mock.timers.tick(999)
          assert.deepEqual(dialedHosts, [stalled])
          t.mock.timers.tick(1)
        }
        if (unauthorized) {
          assert.deepEqual(await closed, [4401, undefined])
          assert.deepEqual(
            encryptedPayloads.mock.calls.map(({ arguments: args }) =>
              JSON.parse(
                new TextDecoder().decode((args[2] as Uint8Array).subarray(1))
              )
            ),
            [{ token: "secret" }, { id: 1, method: "initialize" }]
          )
          return
        }
        assert.deepEqual(await messages, [
          new TextEncoder().encode('{"id":1,"result":{}}'),
          expected,
        ])
        if (stalled) assert.deepEqual(closedHosts, [stalled])
        if (slowDiscovery) assert.equal(discoveryCancelled, true)
        const desktop = Uint8Array.of(1, 5, 0, 2, 1, 2, 3, 4, 255, 0)
        transport.send(desktop)
        while (transport.bufferedAmount) await setImmediate()
        const encryptedDesktop = encryptedPayloads.mock.calls.at(-1)!
          .arguments[2] as Uint8Array
        assert.deepEqual(encryptedDesktop, Uint8Array.of(0, ...desktop))
        events.emit("drop")
        assert.deepEqual(await closed, [1006, undefined])
      } finally {
        transport.close()
      }
    }
  )
}

test("World connection labels show hosts and distinguish a relay instance from its entry", async () => {
  const i18n = createInstance()
  await i18n.init({
    lng: "en",
    resources: { en: { translation: en }, "zh-CN": { translation: zhCN } },
  })
  for (const { route, english, chinese } of [
    {
      route: { kind: "direct", url: "wss://direct.test:8790/prefix" },
      english: "Direct: direct.test:8790",
      chinese: "直连：direct.test:8790",
    },
    {
      route: {
        kind: "relay",
        entry: "https://entry.test",
        instance: "wss://entry.test/",
      },
      english: "Relay: entry.test",
      chinese: "中继：entry.test",
    },
    {
      route: {
        kind: "relay",
        entry: "https://entry.test",
        instance: "wss://relay.test/prefix",
      },
      english: "Relay: relay.test (entry.test)",
      chinese: "中继：relay.test（entry.test）",
    },
    {
      route: { kind: "direct", url: "unparseable" },
      english: "Direct: unparseable",
      chinese: "直连：unparseable",
    },
  ] as const) {
    assert.equal(
      formatWorldConnectionRoute(route, i18n.getFixedT("en")),
      english
    )
    assert.equal(
      formatWorldConnectionRoute(route, i18n.getFixedT("zh-CN")),
      chinese
    )
  }
})
