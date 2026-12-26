import assert from "node:assert/strict"
import { test, type TestContext } from "node:test"
import { setTimeout as delay } from "node:timers/promises"
import type {
  DesktopVisual,
  GoDesktopAPI,
} from "../../generated/desktop/go-desktop"
import { DesktopWorker, type DesktopWorkerEvent } from "./remote-desktop.worker"

async function until(check: () => boolean) {
  const limit = Date.now() + 1500
  while (!check()) {
    assert.ok(Date.now() < limit, "desktop event did not arrive")
    await delay(4)
  }
}

function setup(
  t: TestContext,
  overrides: Partial<GoDesktopAPI>,
  video = false
) {
  const events: DesktopWorkerEvent[] = []
  const draw: string[] = []
  const generation = 1
  const api = {
    createNativeLaneClient: () => 7,
    sessionVersion: () => 1,
    feed: (_id, bytes) => bytes.length,
    drain: () => 0,
    status: () => ({ status: 2, inputFree: 0, outputReady: 0, error: "" }),
    desktopCapabilities: () => 0,
    takeOperationError: () => null,
    cursorInfo: () => null,
    clipboardSnapshot: () => null,
    nextVisual: () => null,
    close: () => 0,
    ...overrides,
  } satisfies Partial<GoDesktopAPI>
  const worker = new DesktopWorker(
    (event) => events.push(event),
    async () => api as GoDesktopAPI
  )
  const context = {
    drawImage: () => draw.push("image"),
    clearRect: () => draw.push("clear"),
    putImageData: () => draw.push("rgba"),
  }
  const previewDraw: string[] = []
  worker.handle({
    kind: "init",
    canvas: {
      width: 4,
      height: 3,
      getContext: () => context,
    } as unknown as OffscreenCanvas,
    preview: {
      width: 4,
      height: 3,
      getContext: () => ({
        drawImage: () => previewDraw.push("image"),
        clearRect: () => previewDraw.push("clear"),
      }),
    } as unknown as OffscreenCanvas,
  })
  worker.handle({ kind: "open", generation, video })
  t.after(() => worker.handle({ kind: "close", generation }))
  return { events, worker, generation, draw, context, previewDraw }
}

function mockGlobal<T>(t: TestContext, name: string, value: T) {
  const previous = Object.getOwnPropertyDescriptor(globalThis, name)
  Object.defineProperty(globalThis, name, { configurable: true, value })
  t.after(() => {
    if (previous) Object.defineProperty(globalThis, name, previous)
    else Reflect.deleteProperty(globalThis, name)
  })
}

const full: DesktopVisual = {
  sequence: "1",
  isPreviewOnly: false,
  width: 4,
  height: 3,
  isFullFrame: true,
  rects: [
    { kind: "rgba", x: 0, y: 0, width: 4, height: 3, data: new Uint8Array(48) },
  ],
}

for (const disposition of ["shown", "cleared", "corrupt"] as const) {
  test(`preview JPEG ${disposition} does not change the reliable canvas`, async (t) => {
    mockGlobal(t, "ImageData", class {})
    const area = { x: 0, y: 0, width: 4, height: 3 }
    const frames: DesktopVisual[] = [full]
    let decoded = false
    let resolveImage!: (image: { close(): void }) => void
    let rejectImage!: (error: Error) => void
    const image = new Promise<{ close(): void }>((resolve, reject) => {
      resolveImage = resolve
      rejectImage = reject
    })
    mockGlobal(t, "createImageBitmap", () => {
      decoded = true
      return image
    })
    const h = setup(t, {
      nextVisual: () => frames.shift() ?? null,
      feedNativeLane: (_, lane, data) => {
        assert.equal(lane, 2)
        frames.push({
          ...full,
          isFullFrame: false,
          isPreviewOnly: true,
          sequence: "2",
          rects: [],
          preview: {
            reset: false,
            clear: [],
            rects: [{ ...area, kind: "jpeg", data }],
          },
        })
        return data.length
      },
    })
    await until(() => h.draw.includes("rgba"))
    h.worker.handle({ kind: "preview", generation: 1, data: Uint8Array.of(1) })
    await until(() => decoded)
    if (disposition === "cleared") {
      frames.push({
        ...full,
        sequence: "3",
        preview: { reset: false, clear: [area], rects: [] },
      })
      await until(() => h.previewDraw.includes("clear"))
    }
    if (disposition === "corrupt") rejectImage(new Error("corrupt JPEG"))
    else resolveImage({ close() {} })
    await image.catch(() => undefined)
    assert.equal(h.previewDraw.includes("image"), disposition === "shown")
    assert.equal(
      h.draw.filter((item) => item === "rgba").length,
      disposition === "cleared" ? 2 : 1
    )
    assert.ok(!h.events.some((event) => event.kind === "error"))
  })
}

test("worker sends ordered native contacts for the drawn frame and ignores excess fingers", async (t) => {
  mockGlobal(t, "ImageData", class {})
  const geometry = { Generation: "5", Revision: "0", Size: { X: 4, Y: 3 } }
  let visual: DesktopVisual | null = { ...full, sequence: "9007199254740993" }
  const sent: unknown[] = []
  const h = setup(t, {
    desktopCapabilities: () => 2 ** 48,
    nextVisual: () => {
      const next = visual
      visual = null
      return next
    },
    nativeDigitizer: async (_, sequence) => {
      sent.push(sequence)
      return {
        Geometry: geometry,
        Capabilities: {
          MaxTouches: 2,
          TouchPressure: false,
          Pen: false,
          PenPressure: false,
          PenTilt: false,
          PenHover: false,
        },
      }
    },
    sendTouchFrame: (_, json) => {
      sent.push(JSON.parse(json))
      return 0
    },
    sendKey: () => {
      sent.push("key")
      return 0
    },
  })
  await until(() =>
    h.events.some((event) => event.kind === "screen" && event.nativeTouch)
  )
  await until(() => sent.length === 1)
  for (const input of [
    {
      kind: "touch",
      id: 2,
      phase: 1,
      point: { x: 0, y: 0, frameSize: { width: 4, height: 3 } },
    },
    {
      kind: "touch",
      id: 3,
      phase: 1,
      point: { x: 2, y: 2, frameSize: { width: 4, height: 3 } },
    },
    {
      kind: "touch",
      id: 4,
      phase: 1,
      point: { x: 3, y: 0, frameSize: { width: 4, height: 3 } },
    },
    { kind: "key", key: "Control", down: true },
    {
      kind: "touch",
      id: 2,
      phase: 2,
      point: { x: 1, y: 0, frameSize: { width: 4, height: 3 } },
    },
    { kind: "touch", id: 4, phase: 3 },
    { kind: "touch", id: 2, phase: 3 },
    { kind: "cancelTouches" },
  ] as const)
    h.worker.handle({ kind: "input", generation: h.generation, input })
  await until(() => sent.length === 7)
  const touch = (ID: number, Phase: number, X: number, Y: number) => ({
    Geometry: geometry,
    Contacts: [{ ID, Phase, Position: { X, Y } }],
  })
  assert.deepEqual(sent, [
    "9007199254740993",
    touch(2, 1, 0, 0),
    touch(3, 1, 2, 2),
    "key",
    touch(2, 2, 1, 0),
    touch(2, 3, 1, 0),
    touch(3, 4, 2, 2),
  ])
})

test("touch lookup does not block keys and blocked alternating moves send only their final points", async (t) => {
  mockGlobal(t, "ImageData", class {})
  const geometry = { Generation: "7", Revision: "0", Size: { X: 100, Y: 100 } }
  const frameSize = { width: 100, height: 100 }
  let visual: DesktopVisual | null = full
  let unblockGeometry!: () => void
  const gate = new Promise<void>((resolve) => {
    unblockGeometry = resolve
  })
  let queries = 0
  let stale: string | null = null
  const received: unknown[] = []
  let blocked = false
  let retries = 0
  const h = setup(t, {
    desktopCapabilities: () => 2 ** 48,
    nextVisual: () => {
      const next = visual
      visual = null
      return next
    },
    takeOperationError: () => {
      const error = stale
      stale = null
      return error
    },
    nativeDigitizer: async () => {
      queries++
      await gate
      return {
        Geometry: geometry,
        Capabilities: {
          MaxTouches: 2,
          TouchPressure: false,
          Pen: false,
          PenPressure: false,
          PenTilt: false,
          PenHover: false,
        },
      }
    },
    sendKey: () => {
      received.push("key")
      return 0
    },
    sendTouchFrame: (_, encoded) => {
      if (blocked) {
        retries++
        return -3
      }
      const update = JSON.parse(encoded)
      if (
        update.Contacts[0].Position.X === 97 &&
        update.Contacts[0].Phase === 2
      ) {
        stale = "session: remote digitizer-stale: desktop: stale input geometry"
      } else {
        if (update.Contacts[0].Phase === 4)
          assert.deepEqual(update.Geometry, geometry)
        received.push(update.Contacts)
      }
      return 0
    },
  })
  const send = (
    input: Extract<
      Parameters<typeof h.worker.handle>[0],
      { kind: "input" }
    >["input"]
  ) => h.worker.handle({ kind: "input", generation: h.generation, input })
  const touch = (id: number, phase: 1 | 2, x: number) =>
    send({ kind: "touch", id, phase, point: { x, y: 1, frameSize } })
  await until(() => queries === 1)
  touch(1, 1, 0)
  send({ kind: "key", key: "Control", down: true })
  await until(() => received.length === 1)
  assert.deepEqual(received, ["key"])
  unblockGeometry()
  await until(() => received.length === 2)
  send({ kind: "touch", id: 1, phase: 3 })
  touch(2, 1, 0)
  touch(3, 1, 0)
  await until(() => received.length === 5)
  assert.equal(queries, 1)
  blocked = true
  touch(2, 2, 0)
  await until(() => retries > 0)
  for (let i = 0; i < 100; i++) touch(2 + (i % 2), 2, i)
  blocked = false
  await until(() => received.length >= 6)
  assert.deepEqual(received.slice(5), [
    [
      { ID: 2, Phase: 2, Position: { X: 98, Y: 1 } },
      { ID: 3, Phase: 2, Position: { X: 99, Y: 1 } },
    ],
  ])
  visual = { ...full, sequence: "2", width: 8, height: 6 }
  await until(() =>
    h.events.some((event) => event.kind === "screen" && event.width === 8)
  )
  assert.equal(queries, 1, "只调整传输像素不重新查询远端真实坐标")
  touch(2, 2, 97)
  await until(() => received.length === 7)
  assert.deepEqual(received[6], [
    { ID: 2, Phase: 4, Position: { X: 97, Y: 1 } },
    { ID: 3, Phase: 4, Position: { X: 99, Y: 1 } },
  ])
  await until(() => queries === 2)
  touch(4, 1, 13)
  await until(() => received.length >= 8)
  assert.deepEqual(received[7], [
    { ID: 4, Phase: 1, Position: { X: 13, Y: 1 } },
  ])
  assert.ok(!h.events.some((event) => event.kind === "operationError"))
})

test("worker consumes partial feeds and visual repairs while JPEG is pending", async (t) => {
  const bytes = Uint8Array.from({ length: 100 }, (_, i) => i)
  const accepted: number[] = []
  const frames: DesktopVisual[] = [
    {
      ...full,
      isFullFrame: false,
      rects: [
        {
          kind: "jpeg",
          x: 0,
          y: 0,
          width: 4,
          height: 3,
          data: new Uint8Array(1),
        },
      ],
    },
    full,
  ]
  let decodeJPEG!: (image: { close(): void }) => void
  mockGlobal(
    t,
    "createImageBitmap",
    () =>
      new Promise((resolve) => {
        decodeJPEG = resolve
      })
  )
  mockGlobal(t, "ImageData", class {})
  let hello = true
  let wantsBytes = false
  const h = setup(t, {
    feed: (_id, input) => {
      const chunk = input.subarray(0, 37)
      accepted.push(...chunk)
      wantsBytes = true
      return chunk.length
    },
    drain: (_id, dst) => {
      if (!wantsBytes && !hello) return 0
      dst[0] = hello ? 42 : 0xff
      hello = wantsBytes = false
      return 1
    },
    nextVisual: () => frames.shift() ?? null,
    desktopCapabilities: () => 2 ** 32 + 2,
  })
  await until(() => Boolean(decodeJPEG))
  h.worker.handle({ kind: "bytes", generation: h.generation, data: bytes })
  await until(() => accepted.length === bytes.length)
  assert.deepEqual(accepted, [...bytes])
  assert.equal(frames.length, 1)
  assert.deepEqual(h.draw, [])
  const pendingWrites = h.events.filter((event) => event.kind === "bytes")
  assert.equal(pendingWrites[0]?.data[0], 42)
  assert.ok(pendingWrites.some(({ data }) => data[0] === 255))
  decodeJPEG({
    close() {
      h.draw.push("close image")
    },
  })
  await until(() => h.draw.includes("rgba"))
  assert.deepEqual(h.draw, ["image", "close image", "clear", "rgba"])
  assert.deepEqual(
    h.events.find(({ kind }) => kind === "screen"),
    { kind: "screen", generation: 1, width: 4, height: 3, canResize: true }
  )
})

test("worker draws encoded raster rectangles with their MIME types and reports the stream mode", async (t) => {
  for (const { kinds, mode } of [
    { kinds: ["png"], mode: "lossless" },
    { kinds: ["jpeg", "png"], mode: "jpeg" },
  ] as const) {
    await t.test(mode, async (t) => {
      const types: string[] = []
      const bitmap = { close() {} }
      mockGlobal(t, "createImageBitmap", async (blob: Blob) => {
        types.push(blob.type)
        return bitmap
      })
      mockGlobal(t, "ImageData", class {})
      let visual: DesktopVisual | null = {
        ...full,
        isFullFrame: false,
        rects: kinds.map((kind, x) => ({
          kind,
          x: x + 1,
          y: 2,
          width: 1,
          height: 1,
          data: new Uint8Array(1),
        })),
      }
      const h = setup(t, {
        nextVisual: () => {
          const update = visual
          visual = null
          return update
        },
      })
      const drawImage = t.mock.method(h.context, "drawImage")
      await until(() => h.events.some(({ kind }) => kind === "screen"))
      assert.deepEqual(
        types,
        kinds.map((kind) => `image/${kind}`)
      )
      assert.deepEqual(
        drawImage.mock.calls.map(({ arguments: args }) => args),
        kinds.map((_, x) => [bitmap, x + 1, 2, 1, 1])
      )
      assert.ok(!h.draw.includes("rgba"))
      h.worker.handle({ kind: "sample", generation: h.generation })
      assert.equal(
        h.events.find((event) => event.kind === "streamInfo")?.mode,
        mode
      )
    })
  }
})

test("desktop max clipboard drains in complete-sized segments during an operation", async (t) => {
  let pending = 0
  let rejectResize!: (error: Error) => void
  const clipboard = "a".repeat(8 << 20)
  const h = setup(t, {
    sendClipboard: (_id, text) => {
      pending = text.length
      return 0
    },
    drain: (_id, buffer) => {
      const n = Math.min(pending, buffer.length)
      pending -= n
      return n
    },
    sendKey: () => 0,
    resizeDesktop: () =>
      new Promise((_, reject) => {
        pending += 1
        rejectResize = reject
      }),
  })
  const generation = h.generation
  h.worker.handle({
    kind: "input",
    generation,
    input: { kind: "paste", key: "v", text: clipboard },
  })
  h.worker.handle({
    kind: "input",
    generation,
    input: { kind: "resize", width: 32, height: 24 },
  })
  await until(
    () => h.events.filter(({ kind }) => kind === "bytes").length >= 33
  )
  const lengths = h.events
    .filter((event) => event.kind === "bytes")
    .map(({ data }) => data.length)
  assert.equal(
    lengths.reduce((a, b) => a + b),
    clipboard.length + 1
  )
  assert.ok(
    lengths.length <= 64 && lengths.every((length) => length <= 256 << 10)
  )
  rejectResize(new Error("resize rejected"))
  await until(() => h.events.some(({ kind }) => kind === "operationError"))
  assert.deepEqual(
    h.events.filter(({ kind }) => kind === "operationError"),
    [
      {
        generation,
        kind: "operationError",
        message: "resize rejected",
        operation: "resize",
      },
    ]
  )
})

test("queue full retries the wheel release without releasing the drag button", async (t) => {
  const attempts: number[] = []
  const h = setup(t, {
    sendPointer: (_id, _x, _y, buttons) => {
      attempts.push(buttons)
      return attempts.length === 2 ? -3 : 0
    },
    sendKey: (_id, _keysym, down) => {
      attempts.push(down ? 1 : 0)
      return 0
    },
  })
  const generation = h.generation
  h.worker.handle({
    kind: "input",
    generation,
    input: {
      kind: "mouse",
      x: 1,
      y: 2,
      buttons: 1,
      wheel_x: -1,
      wheel_y: 1,
      frameSize: { width: 4, height: 3 },
    },
  })
  h.worker.handle({
    kind: "input",
    generation,
    input: { kind: "key", key: "a", down: false },
  })
  await until(() => attempts.length === 6)
  assert.deepEqual(attempts, [33, 1, 1, 17, 1, 0])
})

test("no WebCodecs negotiates JPEG without offering native video codecs", async (t) => {
  mockGlobal(t, "VideoDecoder", undefined)
  let offer: unknown
  let received = false
  mockGlobal(t, "createImageBitmap", async () => ({
    close() {
      received = true
    },
  }))
  const h = setup(
    t,
    {
      createNativeLaneClient: (...args) => {
        offer = args
        return 7
      },
      desktopCapabilities: () => 2 ** 31,
      nextVisual: () =>
        received
          ? null
          : {
              ...full,
              rects: [
                {
                  kind: "jpeg",
                  x: 0,
                  y: 0,
                  width: 4,
                  height: 3,
                  data: new Uint8Array(1),
                },
              ],
            },
    },
    true
  )
  await until(() => received)
  assert.deepEqual(offer, [
    262144,
    16777216,
    true,
    63,
    3,
    [],
    0,
    120000,
    0,
    8192,
    8,
    262144,
  ])
  assert.deepEqual(h.draw, ["clear", "image"])
  assert.ok(
    !h.events.some(({ kind }) => kind === "videoError" || kind === "error")
  )
})

test("region video waits for the matching frame and resets the decoder, not the canvas", async (t) => {
  let output: VideoDecoderInit["output"] | undefined
  let timestamp: number | undefined
  class Decoder {
    static async isConfigSupported(config: VideoDecoderConfig) {
      return { config, supported: true }
    }
    constructor(init: VideoDecoderInit) {
      output = init.output
    }
    configure() {}
    decode(chunk: EncodedVideoChunkInit) {
      timestamp = chunk.timestamp
    }
    close() {}
  }
  mockGlobal(t, "VideoDecoder", Decoder)
  mockGlobal(
    t,
    "EncodedVideoChunk",
    class {
      constructor(init: EncodedVideoChunkInit) {
        Object.assign(this, init)
      }
    }
  )
  mockGlobal(t, "ImageData", class {})
  const frames: DesktopVisual[] = [
    full,
    {
      ...full,
      isFullFrame: false,
      video: {
        codec: "h264",
        data: new Uint8Array([1]),
        config: new Uint8Array(),
        pts: "9000",
        timeScale: 90000,
        keyframe: true,
        needsDecoderReset: true,
        region: { x: 1, y: 1, width: 2, height: 2 },
      },
    },
    { ...full, isFullFrame: false },
  ]
  const h = setup(t, { nextVisual: () => frames.shift() ?? null }, true)
  await until(() => timestamp !== undefined)
  assert.equal(timestamp, 100000)
  assert.deepEqual(h.draw, ["clear", "rgba"])
  assert.equal(frames.length, 1)
  const deliver = (time: number, name: string) =>
    output!({
      timestamp: time,
      close: () => h.draw.push(name),
    } as unknown as VideoFrame)
  deliver(100001, "close stale video")
  assert.deepEqual(h.draw, ["clear", "rgba", "close stale video"])
  deliver(timestamp!, "close matching video")
  await until(() => frames.length === 0)
  assert.deepEqual(h.draw, [
    "clear",
    "rgba",
    "close stale video",
    "rgba",
    "image",
    "close matching video",
    "rgba",
  ])
})

for (const canFeed of [true, false]) {
  test(`desktop input bytes ${canFeed ? "feed through a burst" : "fail only at the blocked byte limit"}`, async (t) => {
    let accepted = 0
    const h = setup(t, {
      feed: (_handle, bytes) => {
        if (!canFeed) return 0
        assert.equal(bytes[0], accepted / (32 << 10))
        accepted += bytes.byteLength
        return bytes.length
      },
    })
    await until(() => h.events.some(({ kind }) => kind === "ready"))
    const count = canFeed ? 65 : 512
    for (let i = 0; i < count; i++) {
      const data = new Uint8Array(32 << 10)
      data[0] = i
      h.worker.handle({ kind: "bytes", generation: h.generation, data })
    }
    assert.ok(!h.events.some(({ kind }) => kind === "error"))
    if (canFeed) {
      await until(() => accepted === count * (32 << 10))
    } else {
      h.worker.handle({
        kind: "bytes",
        generation: h.generation,
        data: new Uint8Array(1),
      })
      assert.ok(h.events.some(({ kind }) => kind === "error"))
    }
  })
}

for (const rejectClipboard of [true, false]) {
  test(`desktop paste ${rejectClipboard ? "does not send V if clipboard is rejected" : "only retries steps that were not accepted"}`, async (t) => {
    const calls: string[] = []
    let clipboardAttempts = 0
    let releaseAttempts = 0
    const h = setup(t, {
      sendClipboard: (_handle, text) => {
        calls.push(`clipboard:${text}`)
        if (rejectClipboard) return -2
        return ++clipboardAttempts === 1 ? -3 : 0
      },
      sendKey: (_handle, keysym, down) => {
        calls.push(`${keysym}:${down}`)
        return !down && keysym === 86 && ++releaseAttempts === 1 ? -3 : 0
      },
    })
    h.worker.handle({
      kind: "input",
      generation: h.generation,
      input: { kind: "paste", text: "new text", key: "V" },
    })
    h.worker.handle({
      kind: "input",
      generation: h.generation,
      input: { kind: "key", key: "Control", down: false },
    })
    await until(() => calls.includes("65507:false"))
    assert.deepEqual(
      calls,
      rejectClipboard
        ? ["clipboard:new text", "65507:false"]
        : [
            "clipboard:new text",
            "clipboard:new text",
            "86:true",
            "86:false",
            "86:false",
            "65507:false",
          ]
    )
    assert.equal(
      h.events.filter(({ kind }) => kind === "operationError").length,
      Number(rejectClipboard)
    )
  })
}

test("desktop paste keeps remote clipboard when local text was already synced", async (t) => {
  const keys: boolean[] = []
  let clipboardWrites = 0
  const h = setup(t, {
    sendClipboard: () => {
      clipboardWrites++
      return 0
    },
    sendKey: (_handle, _keysym, down) => {
      keys.push(down)
      return 0
    },
  })
  const generation = h.generation
  await until(() => h.events.some(({ kind }) => kind === "ready"))
  h.worker.handle({
    kind: "clipboardSynced",
    generation,
    text: "unchanged local text",
  })
  for (const text of [
    "unchanged local text",
    undefined,
    "new local text",
    "new local text",
  ])
    h.worker.handle({
      kind: "input",
      generation,
      input: { kind: "paste", key: "v", text },
    })
  await until(() => keys.length === 8)
  assert.equal(clipboardWrites, 1)
  assert.deepEqual(keys, [true, false, true, false, true, false, true, false])
})

for (const canManage of [false, true]) {
  test(`desktop advertises mode controls only with display management: ${canManage}`, async (t) => {
    const calls: string[] = []
    const h = setup(t, {
      desktopCapabilities: () => (canManage ? 1 << 7 : 0) | (1 << 6),
      listDisplays: async () => {
        calls.push("list")
        return [
          { ID: "one", Name: "One" },
          { ID: "two", Name: "Two" },
        ]
      },
      displayModes: async (_handle, id) => {
        calls.push(`modes:${id}`)
        if (id === "one") throw new Error("mode query refused")
        return [
          { ID: `${id}-mode`, PixelSize: { X: 1024, Y: 768 }, Current: true },
        ]
      },
      switchDisplay: async (_handle, id) => {
        calls.push(`switch:${id}`)
        if (id === "gone") throw new Error("refused")
      },
      sendKey: () => {
        calls.push("key")
        return 0
      },
    })
    h.worker.handle({
      kind: "input",
      generation: h.generation,
      input: { kind: "key", key: "a", down: true },
    })
    await until(() => calls.includes("key"))
    if (!canManage) {
      assert.deepEqual(calls, ["key"])
      assert.ok(!h.events.some(({ kind }) => kind === "displays"))
      return
    }
    assert.deepEqual(calls, ["list", "key"])
    assert.deepEqual(
      h.events.find((event) => event.kind === "displays")?.displays,
      [
        { ID: "one", Name: "One" },
        { ID: "two", Name: "Two" },
      ]
    )
    for (const id of ["gone", "one", "two"])
      h.worker.handle({
        kind: "input",
        generation: h.generation,
        input: { kind: "display", id },
      })
    await until(() =>
      h.events.some(
        (event) => event.kind === "displayModes" && event.id === "two"
      )
    )
    assert.deepEqual(calls, [
      "list",
      "key",
      "switch:gone",
      "switch:one",
      "modes:one",
      "switch:two",
      "modes:two",
    ])
    assert.deepEqual(
      h.events
        .filter((event) => event.kind === "displaySelected")
        .map(({ id }) => id),
      ["one", "two"]
    )
    assert.deepEqual(
      h.events.find(
        (event) => event.kind === "displayModes" && event.id === "two"
      ),
      {
        generation: h.generation,
        kind: "displayModes",
        id: "two",
        modes: [
          { ID: "two-mode", PixelSize: { X: 1024, Y: 768 }, Current: true },
        ],
      }
    )
    assert.deepEqual(
      h.events.find(({ kind }) => kind === "operationError"),
      {
        generation: h.generation,
        kind: "operationError",
        operation: "display",
        message: "refused",
      }
    )
  })
}

test("image-only remote clipboard snapshots do not overwrite local text", async (t) => {
  let snapshot = { sequence: 1, text: "" }
  let reads = 0
  const h = setup(t, {
    clipboardSnapshot: () => {
      reads++
      return snapshot
    },
  })
  await until(() => reads > 0)
  snapshot = { sequence: 1, text: "already read" }
  await until(() => reads >= 3)
  assert.deepEqual(
    h.events.filter(({ kind }) => kind === "clipboard"),
    []
  )
  snapshot = { sequence: 2, text: "new remote text" }
  await until(() => h.events.some(({ kind }) => kind === "clipboard"))
  assert.deepEqual(
    h.events.filter(({ kind }) => kind === "clipboard"),
    [{ kind: "clipboard", generation: h.generation, text: "new remote text" }]
  )
})

test("late clipboard rejection makes the same paste send text again", async (t) => {
  const writes: string[] = []
  let operationError: string | null = null
  const h = setup(t, {
    sendClipboard: (_handle, text) => {
      writes.push(text)
      return 0
    },
    sendKey: () => 0,
    takeOperationError: () => {
      const error = operationError
      operationError = null
      return error
    },
  })
  const paste = () =>
    h.worker.handle({
      kind: "input",
      generation: h.generation,
      input: { kind: "paste", key: "v", text: "同一段文字" },
    })
  paste()
  await until(() => writes.length === 1)
  operationError = "session: remote rejected the write"
  await until(() => h.events.some(({ kind }) => kind === "operationError"))
  assert.ok(
    h.events.some(
      (event) =>
        event.kind === "operationError" && event.operation === "clipboard"
    )
  )
  paste()
  await until(
    () =>
      writes.length === 2 &&
      h.events.filter(({ kind }) => kind === "pasted").length === 2
  )
  assert.deepEqual(writes, ["同一段文字", "同一段文字"])
})
