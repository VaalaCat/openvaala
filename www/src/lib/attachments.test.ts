import assert from "node:assert/strict"
import { test } from "node:test"
import {
  checkAttachmentBudget,
  compressAttachedImage,
  getImageBytes,
  uploadAttachment,
} from "./attachments"
import type {
  UploadAttachmentChunkParams,
  UploadAttachmentChunkResult,
} from "./api/protocol.gen"
import { RpcError, rpcConnectionLostCode } from "./rpc-error"

const megabyte = 1024 * 1024

test("image attachments keep small originals and fit large images without losing transparency", async (t) => {
  for (const image of [
    {
      name: "small image unchanged",
      width: 2048,
      height: 1000,
      size: megabyte,
      mime: "image/png",
      unchanged: true,
    },
    {
      name: "large landscape shrinks",
      width: 4096,
      height: 3072,
      size: 400,
      mime: "image/jpeg",
      expected: "image/jpeg:2048x1536:0.85",
    },
    {
      name: "file over one MiB retries at lower quality",
      width: 1000,
      height: 1200,
      size: 2 * megabyte,
      mime: "image/jpeg",
      retry: true,
      expected: "image/jpeg:1000x1200:0.65",
    },
    {
      name: "transparent PNG stays transparent",
      width: 2000,
      height: 4000,
      size: 900,
      mime: "image/png",
      transparent: true,
      expected: "image/webp:1024x2048:0.85",
    },
    {
      name: "small GIF keeps its animation",
      width: 100,
      height: 200,
      size: 500,
      mime: "image/gif",
      unchanged: true,
    },
    {
      name: "large GIF uses a still image",
      width: 100,
      height: 200,
      size: 2 * megabyte,
      mime: "image/gif",
      expected: "image/jpeg:100x200:0.85",
    },
  ])
    await t.test(image.name, async (t) => {
      class BrowserImage {
        naturalWidth = image.width
        naturalHeight = image.height
        async decode() {}
      }
      const canvas = {
        width: 0,
        height: 0,
        getContext() {
          return {
            drawImage() {},
            getImageData: () => ({
              data: [0, 0, 0, image.transparent ? 0 : 255],
            }),
          }
        },
        toBlob(deliver: (blob: Blob) => void, type: string, quality: number) {
          deliver(
            new Blob(
              [
                image.retry && quality === 0.85
                  ? new Uint8Array(megabyte + 1)
                  : `${type}:${canvas.width}x${canvas.height}:${quality}`,
              ],
              { type }
            )
          )
        },
      }
      Object.defineProperty(globalThis, "Image", {
        value: BrowserImage,
        configurable: true,
      })
      Object.defineProperty(globalThis, "document", {
        value: { createElement: () => canvas },
        configurable: true,
      })
      t.after(() => {
        Reflect.deleteProperty(globalThis, "Image")
        Reflect.deleteProperty(globalThis, "document")
      })
      const file = new File([new Uint8Array(image.size)], "photo", {
        type: image.mime,
      })
      const compressed = await compressAttachedImage(file)
      if (image.unchanged) assert.equal(compressed, file)
      else assert.equal(await compressed.text(), image.expected)
      assert.ok(compressed.size <= megabyte)
    })
})

test("checkAttachmentBudget keeps one message within 10MB", () => {
  const cases: {
    name: string
    existing: number[]
    added: number[]
    want: boolean
  }[] = [
    { name: "exactly_10mb", existing: [], added: [10 * megabyte], want: true },
    {
      name: "over_with_existing",
      existing: [9 * megabyte],
      added: [2 * megabyte],
      want: false,
    },
    { name: "nothing", existing: [], added: [], want: true },
    {
      name: "one_byte_over",
      existing: [5 * megabyte],
      added: [5 * megabyte, 1],
      want: false,
    },
    {
      name: "several_small",
      existing: [megabyte, megabyte],
      added: [megabyte],
      want: true,
    },
  ]
  for (const { name, existing, added, want } of cases)
    assert.equal(checkAttachmentBudget(existing, added).ok, want, name)
})

test("restored DataURL counts actual image bytes", () => {
  const cases = [
    { url: "data:image/png;base64,YQ==", want: 1 },
    { url: "data:image/png;base64,YWI=", want: 2 },
    { url: "data:image/png;base64,YWJj", want: 3 },
    { url: "data:image/svg+xml,%3Csvg%3E", want: 5 },
  ]
  for (const each of cases)
    assert.equal(getImageBytes(each.url), each.want, each.url)
})

test("attachment upload follows acknowledgements and resumes at the server's byte offset", async (t) => {
  const chunkSize = 512 * 1024
  for (const { name, size, disconnectedAt, expected } of [
    { name: "empty file", size: 0, expected: [0] },
    {
      name: "three sequential fragments",
      size: 2 * chunkSize + 10,
      expected: [0, chunkSize, 2 * chunkSize],
    },
    {
      name: "reply lost after server wrote the second fragment",
      size: 2 * chunkSize + 10,
      disconnectedAt: chunkSize,
      expected: [0, chunkSize, chunkSize, 2 * chunkSize],
    },
    {
      name: "last reply lost after file finalized",
      size: 2 * chunkSize,
      disconnectedAt: chunkSize,
      expected: [0, chunkSize, chunkSize],
    },
  ])
    await t.test(name, async () => {
      const data = Buffer.alloc(size)
      for (let i = 0; i < size; i++) data[i] = i % 251
      const file = new File([data], "attachment.dat")
      const resultFile = {
        name: file.name,
        size,
        mime: "application/octet-stream",
        path: "/attachment.dat",
      }
      const chunks: UploadAttachmentChunkParams[] = []
      let receivedSize = 0
      let finalized = false
      let disconnected = false
      let inFlight = false
      let reconnects = 0
      const call = async (
        method: string,
        chunk: UploadAttachmentChunkParams
      ): Promise<UploadAttachmentChunkResult> => {
        assert.equal(method, "attachment/uploadChunk")
        assert.equal(inFlight, false)
        inFlight = true
        await Promise.resolve()
        inFlight = false
        chunks.push(chunk)
        assert.equal(chunk.conversation_id, "conversation")
        assert.equal(chunk.executor_id, "local")
        assert.equal(chunk.file_name, file.name)
        const end = Math.min(chunk.offset + chunkSize, size)
        assert.deepEqual(
          Buffer.from(chunk.data, "base64"),
          data.subarray(chunk.offset, end)
        )
        assert.equal(chunk.final, end === size)
        if (finalized)
          return { received_size: receivedSize, attachment: resultFile }
        if (chunk.offset !== receivedSize)
          return { received_size: receivedSize }
        receivedSize = end
        finalized = chunk.final
        if (chunk.offset === disconnectedAt && !disconnected) {
          disconnected = true
          throw new RpcError(rpcConnectionLostCode, "connection lost", method)
        }
        return {
          received_size: receivedSize,
          ...(finalized ? { attachment: resultFile } : {}),
        }
      }
      const sent = await uploadAttachment(
        {
          call: call as Parameters<typeof uploadAttachment>[0]["call"],
          async waitForReconnect() {
            reconnects++
            return true
          },
        },
        "conversation",
        "local",
        file
      )
      assert.deepEqual(sent, { kind: "file", file: resultFile })
      assert.deepEqual(
        chunks.map(({ offset }) => offset),
        expected
      )
      assert.ok(chunks[0].upload_id)
      assert.ok(
        chunks.every((chunk) => chunk.upload_id === chunks[0].upload_id)
      )
      assert.equal(reconnects, disconnectedAt === undefined ? 0 : 1)
    })
})
