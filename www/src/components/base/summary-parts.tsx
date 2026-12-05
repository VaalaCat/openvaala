import type { SummaryPart } from "@/lib/summary-text"
import { type ReactNode } from "react"

// 摘要片段由布局留白分隔，原值中的空格和标点不变。
export function SummaryParts({
  parts,
}: {
  parts: readonly (ReactNode | SummaryPart)[]
}) {
  return (
    <span className="inline-flex max-w-full min-w-0 items-baseline gap-1">
      {parts
        .filter((part) => part != null && part !== false && part !== "")
        .map((part, index) => (
          <span key={index} className="min-w-0 truncate">
            {part && typeof part === "object" && "code" in part ? (
              <span className="text-code">
                {part.code}
                {part.suffix && (
                  <span className="color-muted">{part.suffix}</span>
                )}
              </span>
            ) : (
              part
            )}
          </span>
        ))}
    </span>
  )
}
