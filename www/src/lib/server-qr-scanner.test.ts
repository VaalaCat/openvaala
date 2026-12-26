import assert from "node:assert/strict"
import { test } from "node:test"
import { QRCodeSVG } from "qrcode.react"
import { createElement } from "react"
import { renderToStaticMarkup } from "react-dom/server"
import {
  loadQRCodeDecoder,
  parseServerQRCode,
  scanQRCodeCamera,
} from "./server-qr-scanner"

// 把测试二维码的单行模块画入灰度 RGBA 图像。
function drawQRCode(value: string): ImageData {
  const svg = renderToStaticMarkup(
    createElement(QRCodeSVG, { value, marginSize: 4 })
  )
  const modules = Number(svg.match(/viewBox="0 0 (\d+) /)![1])
  const scale = 4
  const width = modules * scale
  const data = new Uint8ClampedArray(width * width * 4).fill(255)
  for (const match of svg.matchAll(/M(\d+)[, ](\d+)\s*h(\d+)v1H\d+z/g)) {
    const [x, y, length] = match.slice(1).map(Number)
    for (let row = y * scale; row < (y + 1) * scale; row++)
      for (let col = x * scale; col < (x + length) * scale; col++) {
        const pixel = (row * width + col) * 4
        data.fill(0, pixel, pixel + 3)
      }
  }
  return { data, width, height: width, colorSpace: "srgb" }
}

test("decodes local QR pixels and accepts only server links", async () => {
  const decode = await loadQRCodeDecoder()
  const world = Buffer.from(
    JSON.stringify({
      name: "Office",
      public_key: Buffer.alloc(32, 1).toString("base64"),
      entries: { direct_urls: ["wss://office.example"] },
    })
  ).toString("base64url")
  for (const [value, expected] of [
    [
      "https://office.example/web/v1/#token=sample",
      {
        url: "wss://office.example/api/v1/openvaala",
        token: "sample",
        name: undefined,
      },
    ],
    [
      `https://office.example/web/v1/#world=${world}&token=sample`,
      {
        url: `https://office.example/web/v1/#world=${world}`,
        token: "sample",
        name: "Office",
      },
    ],
    ["sms:+12025550100", undefined],
    ["https://example.test/menu", undefined],
    ["hello", undefined],
  ] as const) {
    const decoded = decode(drawQRCode(value))
    assert.equal(decoded, value)
    const parsed = parseServerQRCode(decoded)
    assert.deepEqual(
      parsed && {
        url: parsed.url,
        token: parsed.token,
        name: parsed.worldTarget?.name,
      },
      expected
    )
  }
})

test("camera tracks stop on recognition or close, including before permission resolves", async (t) => {
  for (const scenario of [
    "recognized",
    "closed",
    "closed while requesting",
  ] as const) {
    await t.test(scenario, async (t) => {
      const controller = new AbortController()
      const stopTrack = t.mock.fn()
      let grantCamera!: (stream: MediaStream) => void
      const getUserMedia = t.mock.fn(
        () =>
          new Promise<MediaStream>((resolve) => {
            grantCamera = resolve
          })
      )
      Object.defineProperty(navigator, "mediaDevices", {
        configurable: true,
        value: { getUserMedia },
      })
      t.after(() => Reflect.deleteProperty(navigator, "mediaDevices"))
      const video = {
        srcObject: null,
        play: async () => {},
        readyState: 2,
      } as unknown as HTMLVideoElement
      let scanFrame!: FrameRequestCallback
      const animationFrame = (callback: FrameRequestCallback) => {
        scanFrame = callback
        return 1
      }
      const cancelFrame = t.mock.fn()
      Object.assign(globalThis, {
        requestAnimationFrame: animationFrame,
        cancelAnimationFrame: cancelFrame,
      })
      t.after(() => {
        Reflect.deleteProperty(globalThis, "requestAnimationFrame")
        Reflect.deleteProperty(globalThis, "cancelAnimationFrame")
      })
      const scan = scanQRCodeCamera(video, controller.signal, () =>
        controller.abort()
      )
      if (scenario === "closed while requesting") controller.abort()
      grantCamera({
        getTracks: () => [{ stop: stopTrack }, { stop: stopTrack }],
      } as unknown as MediaStream)
      await scan
      if (scenario === "recognized") scanFrame(1)
      if (scenario === "closed") controller.abort()
      assert.deepEqual(getUserMedia.mock.calls[0].arguments, [
        { video: { facingMode: { ideal: "environment" } } },
      ])
      assert.equal(stopTrack.mock.callCount(), 2)
      assert.equal(video.srcObject, null)
      assert.equal(
        cancelFrame.mock.callCount(),
        scenario === "closed while requesting" ? 0 : 1
      )
    })
  }
})

test("reports missing camera APIs or denied access while the image decoder remains usable", async (t) => {
  const value = "ws://office.example/#token=sample"
  const decode = await loadQRCodeDecoder()
  for (const [mediaDevices, expected] of [
    [undefined, "unavailable"],
    [
      {
        getUserMedia: async () => {
          throw new DOMException("Camera permission", "NotAllowedError")
        },
      },
      "denied",
    ],
  ] as const) {
    await t.test(expected, async (t) => {
      Object.defineProperty(navigator, "mediaDevices", {
        configurable: true,
        value: mediaDevices,
      })
      t.after(() => Reflect.deleteProperty(navigator, "mediaDevices"))
      const video = { srcObject: null } as unknown as HTMLVideoElement
      assert.equal(
        await scanQRCodeCamera(video, new AbortController().signal, () => {}),
        expected
      )
      assert.equal(decode(drawQRCode(value)), value)
    })
  }
})
