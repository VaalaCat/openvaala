import { createContext } from "react"

// 正文由外层滚动时，输出框只保留横向滚动。
export const OutputInScrollViewContext = createContext(false)

// 工具结果在详情里直接阅读，不带对话卡片的外框和标题栏。
export const InlineOutputContext = createContext<
  "excerpt" | "result" | undefined
>(undefined)
