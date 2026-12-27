import { useLayoutEffect, useRef } from "react"
import { useTranslation } from "react-i18next"
import { Button } from "@/components/ui/button"
import {
  Tooltip,
  TooltipTrigger,
  TooltipContent,
} from "@/components/ui/tooltip"
import { Check, CameraIcon, type LucideIcon } from "lucide-react"
import { cn } from "@/lib/utils"

function fitComment(field: HTMLTextAreaElement) {
  field.style.height = "auto"
  field.style.height = field.scrollHeight + "px"
}

export function ReferenceComment({
  comment = "",
  className,
  onConfirm,
  onConfirmWithScreenshot,
  onChange,
}: {
  comment?: string
  className?: string
  onConfirm?: (value: string) => void
  onConfirmWithScreenshot?: (value: string) => void
  onChange?: (value: string) => void
}) {
  const { t } = useTranslation()
  const input = useRef<HTMLTextAreaElement>(null)
  const focusOnMount = useRef(!!onConfirm)
  useLayoutEffect(() => {
    if (!input.current) return
    fitComment(input.current)
    if (focusOnMount.current) input.current.focus({ preventScroll: true })
  }, [])
  return (
    <ReferenceActions
      label={t("reference.comment")}
      className={className}
      actions={[
        [
          Check,
          onConfirmWithScreenshot ? t("reference.add") : t("reference.confirm"),
          onConfirm && (() => onConfirm(input.current!.value)),
        ],
        [
          CameraIcon,
          t("reference.addWithScreenshot"),
          onConfirmWithScreenshot &&
            (() => onConfirmWithScreenshot(input.current!.value)),
        ],
      ]}
    >
      <textarea
        ref={input}
        defaultValue={comment}
        rows={1}
        className="max-h-[4lh] min-w-0 flex-1 resize-none self-center overflow-y-auto bg-transparent p-0 text-ui outline-none"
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
    </ReferenceActions>
  )
}

// 文字评论和框选截图共用操作栏，按钮只显示图标。
export function ReferenceActions({
  children,
  label,
  actions,
  className,
}: {
  children?: React.ReactNode
  label: string
  actions: [LucideIcon, string, (() => void) | undefined][]
  className?: string
}) {
  return (
    <div
      role="group"
      aria-label={label}
      className={cn(
        "flex min-h-8 items-end rounded-none border bg-popover px-2 py-1 text-popover-foreground",
        className
      )}
    >
      {children}
      {actions.map(
        ([Icon, label, action]) =>
          action && (
            <Tooltip key={label}>
              <TooltipTrigger
                delay={600}
                render={
                  <Button
                    type="button"
                    size="icon-sm"
                    variant="ghost"
                    aria-label={label}
                    className="rounded-none color-muted"
                    onClick={action}
                  />
                }
              >
                <Icon aria-hidden />
              </TooltipTrigger>
              <TooltipContent className="text-caption" side="bottom">
                {label}
              </TooltipContent>
            </Tooltip>
          )
      )}
    </div>
  )
}
