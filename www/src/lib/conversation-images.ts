import { createContext } from "react"
import { unified } from "unified"
import remarkParse from "remark-parse"
import remarkRehype from "remark-rehype"
import remend from "remend"
import {
  defaultRehypePlugins,
  defaultRemarkPlugins,
  parseMarkdownIntoBlocks,
} from "streamdown"
import { getWorldErrorHint } from "../components/world/message-bubble-helpers"
import { getContentText } from "./api/conversation-items"
import type { ImageContent, ToolCall, ToolResult } from "./api/protocol.gen"
import type { PreviewableImage } from "./image-preview-sequence"
import type { ItemRow, MessageRow } from "./item-renderers"
import {
  getArrayField,
  getStringField,
  normalizeToolName,
  parseToolArguments,
  unpackMCPToolContent,
} from "./tool-arguments"
import { readWorldToolMessages } from "./world-tool-results"

export const ImageItemKeyContext = createContext<string | undefined>(undefined)

const fileImagePrefix = "streamdown:openvaala-file-image/"
export const unsupportedMarkdownImage = "streamdown:openvaala-unsupported-image"

// 区分交给浏览器的图片地址和交给来源会话 Executor 的文件路径。
export function parseMarkdownImageAddress(address: string) {
  if (/^https?:\/\//i.test(address) || /^data:image\//i.test(address))
    return { kind: "web" as const, url: address }
  const fileURL = /^file:\/\/(?:localhost)?(\/[^?#]*)$/i.exec(address)
  if (!fileURL && /^[a-z][a-z\d+.-]*:/i.test(address)) return
  let path: string
  try {
    path = decodeURIComponent(fileURL?.[1] ?? address)
  } catch {
    return
  }
  if (
    !path ||
    path.startsWith("//") ||
    path.includes("\\") ||
    Array.from(path).some(
      (ch) => ch.charCodeAt(0) < 32 || ch.charCodeAt(0) === 127
    )
  )
    return
  return { kind: "file" as const, path }
}

// 在 Streamdown 过滤地址前保留路径标记；原始路径不进入 img 的 src。
function rehypeMarkdownImageAddresses() {
  interface Node {
    tagName?: string
    properties?: Record<string, unknown>
    children?: Node[]
  }
  return function visit(node: Node): void {
    if (node.tagName === "img" && node.properties) {
      const src = node.properties.src
      const address = typeof src === "string" && parseMarkdownImageAddress(src)
      node.properties.src = !address
        ? unsupportedMarkdownImage
        : address.kind === "file"
          ? fileImagePrefix + encodeURIComponent(address.path)
          : address.url
    }
    node.children?.forEach(visit)
  }
}

const [sanitize, markdownSchema] = defaultRehypePlugins.sanitize as [
  typeof rehypeMarkdownImageAddresses,
  { protocols?: Record<string, string[]> },
]
export const markdownImagePlugins = [
  defaultRehypePlugins.raw,
  rehypeMarkdownImageAddresses,
  [
    sanitize,
    {
      ...markdownSchema,
      protocols: {
        ...markdownSchema.protocols,
        src: [...(markdownSchema.protocols?.src ?? []), "data"],
      },
    },
  ] as typeof defaultRehypePlugins.sanitize,
  defaultRehypePlugins.harden,
]

export function getMarkdownImageFilePath(src: string) {
  if (src.startsWith(fileImagePrefix))
    return decodeURIComponent(src.slice(fileImagePrefix.length))
}

const markdownParser = unified()
  .use(remarkParse)
  .use(Object.values(defaultRemarkPlugins))
  .use(remarkRehype, { allowDangerousHtml: true })
  .use(markdownImagePlugins)
  .freeze()

// 按 Item 和图片在 Markdown 块中的位置标识一处图片。
export function getMarkdownImageKey(
  itemKey: string,
  block: number,
  offset: number
) {
  // 1. 把块序号与块内位置合为键。
  return `${itemKey}:markdown:${block}:${offset}`
}

// 从工具结果生成缩略图与查看器共用的图片序列。
export function getToolResultImages(
  itemKey: string,
  images: (ImageContent | null)[] | null | undefined
): PreviewableImage[] {
  // 1. 跳过空图片，保留图片在结果中的位置。
  return (images ?? []).flatMap((image, index) =>
    image
      ? [
          {
            key: `${itemKey}:tool:${index}`,
            src: image.data_url,
            alt: image.alt,
          },
        ]
      : []
  )
}

// 按消息区从上到下收集已加载行的图片，工具结果沿用配对调用的位置。
export function getConversationImages(
  rows: readonly MessageRow[],
  unnamedAttachment: string
): PreviewableImage[] {
  // 1. 展开 Turn 和过程组，沿用消息区里的成员顺序。
  const items = rows.flatMap((row) =>
    row.kind === "item"
      ? [row]
      : row.rows.flatMap((member) =>
          member.kind === "item" ? [member] : member.rows
        )
  )
  // 2. 收集每条 Item 内的 Markdown 和原生图片。
  return items.flatMap((row: ItemRow) => {
    const { key, item, isStreaming } = row.view
    if (item.kind === "tool_call" || item.kind === "tool_result") {
      const result = row.toolResult?.item.tool_result ?? item.tool_result
      return [
        ...(item.tool_call
          ? getToolMarkdownImages(key, item.tool_call, result)
          : []),
        ...getToolResultImages(key, result?.images),
      ]
    }
    if (item.kind === "message") {
      const isUser = item.message?.from?.kind === "user"
      const contents = (item.message?.content ?? []).filter(
        (content) => content != null
      )
      const attachments = isUser
        ? contents.filter(
            (content) =>
              !content.text?.is_context && (content.image || content.file)
          )
        : contents.filter((content) => content.image)
      const images = attachments.flatMap((content, index) => {
        const image = content.image
        if (!image) return []
        return [
          {
            key: `${key}:message:${index}`,
            src: image.data_url,
            alt: isUser
              ? content.file?.name || image.alt || unnamedAttachment
              : image.alt,
          },
        ]
      })
      return isUser
        ? images
        : [
            ...getMarkdownImages(
              key,
              getContentText(contents),
              !!item.model_call_id && isStreaming,
              !!item.model_call_id
            ),
            ...images,
          ]
    }
    const { summary = [], content = [] } = item.reasoning ?? {}
    const text = item.reasoning
      ? summary.join("").trim() || content.join("").trim()
      : (item.context_summary?.text ??
        item.client_instruction?.text ??
        item.agents_instruction?.text ??
        item.skill_instruction?.text ??
        item.memory_index?.text)
    return getMarkdownImages(
      key,
      text,
      item.kind === "reasoning" && isStreaming
    )
  })
}

// 取工具卡实际按 Markdown 排版的历史参数与结果字段。
function getToolMarkdownImages(
  itemKey: string,
  call: ToolCall,
  result?: ToolResult
): PreviewableImage[] {
  // 1. 读取工具卡的 Markdown 正文，按显示顺序定位各段。
  const name = normalizeToolName(call.name)
  switch (name) {
    case "get_skill": {
      const file = getStringField(
        parseToolArguments(call.arguments).value,
        "file"
      )
      const content = unpackMCPToolContent(name, result?.content)
      return !result?.error &&
        (!file || /\.md$/i.test(file)) &&
        typeof content === "string"
        ? getMarkdownImages(itemKey, content)
        : []
    }
    case "wait_agent": {
      const content = unpackMCPToolContent(name, result?.content)
      if (!getStringField(content, "reason")) return []
      const messages = getArrayField(content, "messages")
      return messages.length
        ? messages.flatMap((message, index) =>
            getMarkdownImages(
              `${itemKey}:wait-message:${index}`,
              getStringField(message, "text")
            )
          )
        : getMarkdownImages(itemKey, getStringField(content, "text"))
    }
    case "spawn_agent":
    case "send_message":
    case "send_world_message":
    case "get_world_message": {
      const content = unpackMCPToolContent(name, result?.content)
      const blocks = Array.isArray(content)
        ? content
        : getArrayField(content, "content")
      if (
        typeof content === "string" ||
        getStringField(blocks[0], "type") !== undefined
      )
        return []
      const images =
        name === "get_world_message"
          ? []
          : getMarkdownImages(
              itemKey,
              getStringField(
                parseToolArguments(call.arguments).value,
                "message"
              )
            )
      if (name === "spawn_agent" || name === "send_message") return images
      const messages = readWorldToolMessages(content)
      for (const message of name === "send_world_message"
        ? messages.slice(0, 1)
        : messages) {
        const key = `${itemKey}:${message.messageID}`
        images.push(...getMarkdownImages(`${key}:reply`, message.reply))
        if (!getWorldErrorHint(message.errorCode))
          images.push(...getMarkdownImages(`${key}:error`, message.error))
      }
      return images
    }
    default:
      return []
  }
}

// 使用与 MarkdownView 一致的块和过滤，按段落里的位置取得可预览图片。
function getMarkdownImages(
  itemKey: string,
  text?: string,
  isStreaming = false,
  allowFiles = false
): PreviewableImage[] {
  // 1. 只解析可能含图片的文本，按 Streamdown 的顺序补齐并分块。
  if (!text || (!text.includes("![") && !/<img\b/i.test(text))) return []
  const blocks = parseMarkdownIntoBlocks(
    remend(text, { pendingInlineMarkers: isStreaming })
  )
  // 2. 遍历经过过滤的 HTML 树，记录能够交给缩略图的图片地址。
  return blocks.flatMap((block, index) => {
    const images: PreviewableImage[] = []
    const tree = markdownParser.runSync(markdownParser.parse(block))
    function visit(node: typeof tree | (typeof tree.children)[number]) {
      if (node.type === "element" && node.tagName === "img") {
        const { src, alt } = node.properties
        const offset = node.position?.start.offset
        if (
          typeof src === "string" &&
          offset !== undefined &&
          src !== unsupportedMarkdownImage &&
          (allowFiles || !getMarkdownImageFilePath(src))
        )
          images.push({
            key: getMarkdownImageKey(itemKey, index, offset),
            src,
            alt: typeof alt === "string" ? alt : undefined,
          })
      }
      if ("children" in node) node.children.forEach(visit)
    }
    visit(tree)
    return images
  })
}
