import { persistentAtom } from "@nanostores/persistent"

// 同一轮内可以合并进过程组的三类内容。
export interface ProcessAggregationSettings {
  reasoning: boolean
  tools: boolean
  agentMessages: boolean
}

export const defaultProcessAggregation: ProcessAggregationSettings = {
  reasoning: true,
  tools: true,
  agentMessages: true,
}

export const $processAggregation = persistentAtom<ProcessAggregationSettings>(
  "openvaala.processAggregation",
  defaultProcessAggregation,
  { encode: JSON.stringify, decode: parseProcessAggregation }
)

// 读取上次保存的过程聚合选项。
function parseProcessAggregation(value: string): ProcessAggregationSettings {
  // 1. 只接受明确关闭的选项，缺失或损坏时用默认值。
  try {
    const saved = JSON.parse(value)
    return {
      reasoning: saved?.reasoning !== false,
      tools: saved?.tools !== false,
      agentMessages: saved?.agentMessages !== false,
    }
  } catch {
    return defaultProcessAggregation
  }
}
