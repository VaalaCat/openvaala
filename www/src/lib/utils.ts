import { createCn } from "cn/config"
import type { ModelRef } from "./api/protocol.gen"

// 排版和链接角色不属于文字颜色，合并时必须保留组件的主题对比色。
export const cn = createCn({
  extend: {
    classGroups: {
      "font-size": [
        {
          text: [
            "title",
            "section",
            "body",
            "ui",
            "table",
            "caption",
            "token",
            "code",
            "reading",
            "code-reading",
          ],
        },
      ],
      "text-color": [
        {
          color: [
            "default",
            "muted",
            "subtle",
            "supporting",
            "primary",
            "destructive",
            "success",
            "warning",
            "rpc-sent",
            "rpc-received",
            "syntax",
          ],
        },
      ],
      "project-link": ["text-link", "text-help"],
    },
  },
})

// 点击一个指向对象 URL 的下载链接，1 秒后释放 URL
export function downloadBlob(blob: Blob, filename: string) {
  // 1. 用临时链接触发下载。
  const url = URL.createObjectURL(blob)
  const link = document.createElement("a")
  link.href = url
  link.download = filename
  document.body.append(link)
  link.click()
  link.remove()
  // 2. 立即释放时部分浏览器还没开始下载，1 秒后再释放。
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}

// 按语言缓存的字节、KB、MB 格式；Intl 格式对象创建开销大，长列表里不每次新建
const byteFormatsByLanguage = new Map<string, Intl.NumberFormat[]>()

// 字节数：不到 1KB 用字节，再往上用 KB、MB，保留一位小数
export function formatByteSize(bytes: number, language: string): string {
  let formats = byteFormatsByLanguage.get(language)
  if (!formats) {
    formats = ["byte", "kilobyte", "megabyte"].map(
      (unit) =>
        new Intl.NumberFormat(language, {
          style: "unit",
          unit,
          unitDisplay: "short",
          maximumFractionDigits: 1,
        })
    )
    byteFormatsByLanguage.set(language, formats)
  }
  const [byte, kilobyte, megabyte] = formats
  if (bytes < 1024) return byte.format(bytes)
  if (bytes < 1024 * 1024) return kilobyte.format(bytes / 1024)
  return megabyte.format(bytes / 1024 / 1024)
}

// 模型引用写成「provider/model」
export function formatModelRef(ref: ModelRef): string {
  return ref.provider_id + "/" + ref.model_id
}

// 生成按时间排序的 UUID；普通 HTTP 页面也可使用。
export function createTimeOrderedUUID(): string {
  // 1. 前 48 位是毫秒时间，其余随机，再写入版本和变体。
  const bytes = crypto.getRandomValues(new Uint8Array(16))
  const now = Date.now()
  for (let index = 0; index < 6; index++)
    bytes[index] = Math.floor(now / 2 ** (8 * (5 - index))) % 256
  bytes[6] = (bytes[6] & 0x0f) | 0x70
  bytes[8] = (bytes[8] & 0x3f) | 0x80
  // 2. 按 8-4-4-4-12 写成字符串。
  const hex = Array.from(bytes, (byte) => byte.toString(16).padStart(2, "0"))
  return [
    hex.slice(0, 4).join(""),
    hex.slice(4, 6).join(""),
    hex.slice(6, 8).join(""),
    hex.slice(8, 10).join(""),
    hex.slice(10).join(""),
  ].join("-")
}

// 解析完整地址或相对地址，无法解析时返回空值。
export function parseURL(input: string, base?: string | URL): URL | null {
  // 1. 使用旧版 WebView 也支持的 URL 构造函数。
  try {
    return new URL(input, base)
  } catch {
    return null
  }
}
