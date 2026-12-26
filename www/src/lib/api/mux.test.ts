import assert from "node:assert/strict"
import { test } from "node:test"
import {
  decodeBrowserFrame,
  encodeDesktopStream,
  decodeMuxFrame,
  StreamKindDesktop,
} from "./mux"

const header = [1, 5, 0, 1, 0, 0, 0, 1]
const jpeg = [0xff, 0xd8, 0xff, 0xd9]
const metadata = new TextEncoder().encode('{"seq":7,"metadata":{}}')
const wire = Uint8Array.of(...header, 0, 0x17, ...metadata, ...jpeg)

for (const { name, data, badHeader, badMetadata, seq = 7 } of [
  {
    name: "shared vector with a nonzero offset",
    data: Uint8Array.of(0, ...wire).subarray(1),
  },
  {
    name: "zero sequence",
    data: Uint8Array.of(
      ...header,
      0,
      0x17,
      ...new TextEncoder().encode('{"seq":0,"metadata":{}}'),
      ...jpeg
    ),
    seq: 0,
  },
  { name: "short header", data: wire.subarray(0, 7), badHeader: true },
  {
    name: "unknown version",
    data: Uint8Array.of(2, ...wire.subarray(1)),
    badHeader: true,
  },
  {
    name: "unknown kind",
    data: Uint8Array.of(...wire.subarray(0, 3), 4, ...wire.subarray(4)),
    badHeader: true,
  },
  {
    name: "metadata outside payload",
    data: Uint8Array.of(...header, 0xff, 0xff, ...metadata, ...jpeg),
    badMetadata: true,
  },
  {
    name: "missing sequence",
    data: Uint8Array.of(
      ...header,
      0,
      0x17,
      ...new TextEncoder().encode('{"foo":7,"metadata":{}}'),
      ...jpeg
    ),
    badMetadata: true,
  },
]) {
  test(`decode multiplexed browser frame: ${name}`, () => {
    const frame = decodeMuxFrame(data)
    if (badHeader) {
      assert.equal(frame, undefined)
      return
    }
    assert.ok(frame)
    assert.equal((frame.flags >> 1) & 3, 2)
    assert.equal(frame.streamID, 1)
    const image = decodeBrowserFrame(frame.payload)
    if (badMetadata) {
      assert.equal(image, undefined)
      return
    }
    assert.deepEqual(image, { seq, metadata: {}, jpeg: Uint8Array.from(jpeg) })
  })
}

test("desktop mux bytes match the shared header and preserve nonzero offsets", () => {
  const bytes = Uint8Array.of(0x23, 0xff, 0x00).subarray(1)
  const frame = encodeDesktopStream(0x01020304, bytes)
  assert.deepEqual([...frame], [1, 5, 0, 2, 1, 2, 3, 4, 255, 0])
  assert.deepEqual(decodeMuxFrame(Uint8Array.of(0, ...frame).subarray(1)), {
    flags: 5,
    kind: StreamKindDesktop,
    streamID: 0x01020304,
    payload: bytes,
  })
})
