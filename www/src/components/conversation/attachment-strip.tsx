import { useLayoutEffect, useRef, useState, type ReactNode } from "react"
import { AnimatePresence, motion } from "motion/react"
import {
  FileIcon,
  FileText,
  FileCode,
  FileSpreadsheet,
  FileArchive,
  GitForkIcon,
  XIcon,
} from "lucide-react"
import { useTranslation } from "react-i18next"
import { ImagePreview } from "@/components/base/image-preview"
import { LatticeLoader } from "@/components/base/lattice-loader"
import {
  Tooltip,
  TooltipTrigger,
  TooltipContent,
} from "@/components/ui/tooltip"
import { Button } from "@/components/ui/button"
import { getAttachmentName } from "@/lib/api/conversation-items"
import type { Content } from "@/lib/api/protocol.gen"
import { cn, formatByteSize } from "@/lib/utils"

import { attachmentStatus } from "@/lib/attachments"

export type ForkOrigin = {
  title: string
  rewind: boolean
  onRemove(): void
}

function fileIcon(mime: string) {
  if (/csv|spreadsheet|excel/.test(mime)) return FileSpreadsheet
  if (/zip|gzip|tar|compressed|archive|7z/.test(mime)) return FileArchive
  if (/javascript|json|xml|html|css|typescript|python|yaml|x-sh/.test(mime))
    return FileCode
  if (/^text\/|pdf|document|msword/.test(mime)) return FileText
  return FileIcon
}

export function AttachmentStrip({
  contents,
  onRemove,
  forkOrigin,
  messageKey,
}: {
  contents: Content[]
  onRemove?: (item: Content) => void
  forkOrigin?: ForkOrigin
  messageKey?: string
}) {
  const { t, i18n } = useTranslation()
  const ref = useRef<HTMLDivElement>(null)
  const followEnd = useRef(false)
  const [overflow, setOverflow] = useState("")
  const files = contents.filter((item) => item.image || item.file)
  const last = files.at(-1)
  const lastKey =
    last &&
    (attachmentStatus.get(last)?.id ?? last.file?.path ?? last.image?.data_url)
  const editable = !!onRemove
  const count = files.length
  const hasForkOrigin = !!forkOrigin
  const previousCount = useRef(count)
  useLayoutEffect(() => {
    const node = ref.current
    if (!node) return
    followEnd.current = editable && count > previousCount.current
    previousCount.current = count
    const measure = () => {
      const left = node.scrollLeft > 1
      const right = node.scrollWidth - node.clientWidth - node.scrollLeft > 1
      setOverflow(left && right ? "both" : left ? "left" : right ? "right" : "")
    }
    const wheel = (e: WheelEvent) => {
      if (
        !e.deltaY ||
        Math.abs(e.deltaX) > Math.abs(e.deltaY) ||
        node.scrollWidth <= node.clientWidth
      )
        return
      e.preventDefault()
      followEnd.current = false
      node.scrollLeft += e.deltaY
    }
    const observer = new ResizeObserver(measure)
    observer.observe(node)
    for (const child of node.children) observer.observe(child)
    node.addEventListener("scroll", measure)
    node.addEventListener("wheel", wheel, { passive: false })
    measure()
    return () => {
      observer.disconnect()
      node.removeEventListener("scroll", measure)
      node.removeEventListener("wheel", wheel)
    }
  }, [count, lastKey, editable, hasForkOrigin])
  const mask = overflow
    ? `linear-gradient(to right, ${overflow === "left" || overflow === "both" ? "transparent,black 16px" : "black"}, ${overflow === "right" || overflow === "both" ? "black calc(100% - 16px), transparent" : "black"})`
    : undefined
  return (
    <div
      ref={ref}
      data-attachment-strip=""
      data-overflow={overflow}
      style={{ maskImage: mask }}
      className={cn(
        "flex max-w-full min-w-0 [scrollbar-width:none] items-center overflow-x-auto [&::-webkit-scrollbar]:hidden",
        onRemove && "mx-3"
      )}
    >
      {forkOrigin && (
        <div className="group/attachment relative shrink-0">
          <Tooltip>
            <TooltipTrigger
              delay={600}
              closeOnClick
              render={<span className="block" />}
            >
              <AttachmentCard
                icon={<GitForkIcon className="size-4 shrink-0" />}
                name={forkOrigin.title}
                detail={t(
                  forkOrigin.rewind
                    ? "composer.rewindHistory"
                    : "composer.forkHistory"
                )}
              />
            </TooltipTrigger>
            <TooltipContent className="text-caption wrap-anywhere">
              {t("conversation.notice.forkedFrom", { title: forkOrigin.title })}
            </TooltipContent>
          </Tooltip>
          <RemoveAttachmentButton
            label={t("composer.removeForkHistory")}
            onRemove={forkOrigin.onRemove}
            showTooltip
          />
        </div>
      )}
      <AnimatePresence initial={false}>
        {files.map((item, index) => {
          const status = attachmentStatus.get(item)
          const name = getAttachmentName(item) || t("composer.image")
          const size = item.file?.size ?? 0
          const Icon = fileIcon(item.file?.mime ?? "")
          return (
            <motion.div
              key={status?.id ?? item.file?.path ?? index}
              initial={{ width: 0, opacity: 0 }}
              animate={{ width: "auto", opacity: 1 }}
              exit={{ width: 0, opacity: 0 }}
              transition={{ duration: 0.15, ease: "easeOut" }}
              className="shrink-0 overflow-hidden"
              onAnimationComplete={() => {
                if (followEnd.current && ref.current && index === count - 1) {
                  ref.current.scrollLeft = ref.current.scrollWidth
                  followEnd.current = false
                }
              }}
            >
              <div
                className={cn(
                  "group/attachment relative",
                  (index > 0 || hasForkOrigin) && "ml-2"
                )}
              >
                {item.image ? (
                  <ImagePreview
                    imageKey={
                      messageKey === undefined
                        ? undefined
                        : `${messageKey}:message:${index}`
                    }
                    src={item.image.data_url}
                    alt={name}
                    className="size-10 object-cover"
                  />
                ) : (
                  <Tooltip disabled={!status?.error && !item.file?.path}>
                    <TooltipTrigger render={<span className="block" />}>
                      <AttachmentCard
                        icon={
                          status?.loading ? (
                            <LatticeLoader />
                          ) : (
                            <Icon className="size-4 shrink-0" />
                          )
                        }
                        name={name}
                        detail={
                          status?.error || formatByteSize(size, i18n.language)
                        }
                        editable={editable}
                        failed={!!status?.error}
                      />
                    </TooltipTrigger>
                    <TooltipContent className="text-caption wrap-anywhere">
                      {status?.error || item.file?.path}
                    </TooltipContent>
                  </Tooltip>
                )}
                {onRemove && (
                  <RemoveAttachmentButton
                    label={
                      item.image
                        ? t("composer.removeImage", { name })
                        : t("externalSession.remove", { name })
                    }
                    onRemove={() => onRemove(item)}
                  />
                )}
              </div>
            </motion.div>
          )
        })}
      </AnimatePresence>
    </div>
  )
}

function AttachmentCard({
  icon,
  name,
  detail,
  editable = true,
  failed = false,
}: {
  icon: ReactNode
  name: string
  detail: string
  editable?: boolean
  failed?: boolean
}) {
  return (
    <span
      className={cn(
        "flex h-10 max-w-50 items-center gap-2 rounded-sm bg-muted px-2",
        !editable && "bg-background",
        failed && "border border-destructive color-destructive"
      )}
    >
      {icon}
      <span className="min-w-0">
        <span className="block truncate text-caption">{name}</span>
        <span
          className={cn(
            "block truncate text-caption",
            !failed && "color-muted"
          )}
        >
          {detail}
        </span>
      </span>
    </span>
  )
}

function RemoveAttachmentButton({
  label,
  onRemove,
  showTooltip,
}: {
  label: string
  onRemove(): void
  showTooltip?: boolean
}) {
  const button = (
    <Button
      type="button"
      variant="secondary"
      size="icon-xs"
      className="absolute top-0 right-0 size-4 p-0 opacity-0 group-hover/attachment:opacity-100 focus-visible:opacity-100 [@media(hover:none)]:opacity-100"
      aria-label={label}
      onClick={onRemove}
    >
      <XIcon />
    </Button>
  )
  if (!showTooltip) return button
  return (
    <Tooltip>
      <TooltipTrigger delay={600} render={button} />
      <TooltipContent className="text-caption">{label}</TooltipContent>
    </Tooltip>
  )
}
