import { useLayoutEffect, useRef } from "react"
import { useTranslation } from "react-i18next"
import { Check } from "lucide-react"
import { cn } from "@/lib/utils"

function fitComment(field: HTMLTextAreaElement) {
  field.style.height = "auto"
  field.style.height = field.scrollHeight + "px"
}

export function ReferenceComment({
  comment = "",
  className,
  onConfirm,
  onChange,
}: {
  comment?: string
  className?: string
  onConfirm?: (value: string) => void
  onChange?: (value: string) => void
}) {
  const { t } = useTranslation()
  const input = useRef<HTMLTextAreaElement>(null)
  useLayoutEffect(() => {
    if (input.current) fitComment(input.current)
  }, [])
  return (
    <div
      role="group"
      aria-label={t("reference.comment")}
      className={cn(
        "flex min-h-8 items-end rounded-none border bg-popover p-1 text-popover-foreground",
        className
      )}
    >
      <textarea
        ref={input}
        autoFocus={!!onConfirm}
        defaultValue={comment}
        rows={1}
        className="max-h-[4lh] min-w-0 flex-1 resize-none self-center overflow-y-auto bg-transparent px-1 py-0 text-ui outline-none"
        onInput={(e) => {
          const field = e.currentTarget
          fitComment(field)
          onChange?.(field.value)
        }}
        aria-label={t("reference.comment")}
        placeholder={t("reference.comment")}
        onKeyDown={(e) => {
          if (
            onConfirm &&
            e.key === "Enter" &&
            !e.shiftKey &&
            !e.nativeEvent.isComposing &&
            e.nativeEvent.keyCode !== 229
          ) {
            e.preventDefault()
            onConfirm(e.currentTarget.value)
          }
        }}
      />
      {onConfirm && (
        <button
          type="button"
          aria-label={t("reference.confirm")}
          className="inline-flex size-7 shrink-0 items-center justify-center rounded-none color-muted hover:bg-muted"
          onClick={() => onConfirm(input.current!.value)}
        >
          <Check aria-hidden className="size-4" />
        </button>
      )}
    </div>
  )
}
