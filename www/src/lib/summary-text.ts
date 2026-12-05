// 摘要只在产生参数时区分机器值和普通文案，不根据显示出来的字符串猜字体。
export type SummaryPart = string | { code: string; suffix?: string }

export function summaryText(part: SummaryPart) {
  return typeof part === "string" ? part : part.code + (part.suffix ?? "")
}
