import { flushSync } from "react-dom"
import { useIsMobile } from "@/hooks/use-mobile"
import {
  Tooltip,
  TooltipTrigger,
  TooltipContent,
} from "@/components/ui/tooltip"
import {
  useContext,
  useState,
  useLayoutEffect,
  useEffectEvent,
  useRef,
  type Ref,
  type ReactNode,
  type PointerEvent as ReactPointerEvent,
} from "react"
import {
  ChevronLeftIcon,
  ChevronRightIcon,
  MinusIcon,
  PlusIcon,
  XIcon,
} from "lucide-react"
import { useTranslation } from "react-i18next"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog"
import { cn } from "@/lib/utils"
import {
  ImagePreviewSequenceContext,
  type PreviewableImage,
} from "@/lib/image-preview-sequence"
import {
  MobileImageGallery,
  type MobileGalleryPhotoProps,
} from "./mobile-image-gallery"

// 图片排成一行，超出容器宽度时横向滚动；每张缩略图保留预览和重试操作。
export function ImagePreviewStrip({ images }: { images: PreviewableImage[] }) {
  // 1. 按传入顺序显示限高缩略图，空列表不占位置。
  if (images.length === 0) return null
  return (
    <div
      data-image-strip
      className="flex max-w-full min-w-0 items-start gap-2 overflow-x-auto p-1"
    >
      {images.map((image) => (
        <div key={image.key} className="max-w-full shrink-0">
          <ImagePreview imageKey={image.key} src={image.src} alt={image.alt} />
        </div>
      ))}
    </div>
  )
}

// 图片缩略图与预览：打开时适应窗口，可切换原尺寸双向滚动，关闭后回到触发处。
export function ImagePreview({
  src,
  alt = "",
  className,
  imageKey,
}: {
  src: string
  alt?: string
  className?: string
  imageKey?: string
}) {
  const { t } = useTranslation()
  const isMobile = useIsMobile()
  const sequence = useContext(ImagePreviewSequenceContext)
  const thumbnail = useRef<HTMLImageElement>(null)
  const [preview, setPreview] = useState<{
    images: PreviewableImage[]
    index: number
    mobile: boolean
    thumbnail: HTMLImageElement | null
  }>()
  const [isClosing, setIsClosing] = useState(false)
  const [exitComplete, setExitComplete] = useState(false)
  const displayedImage = preview?.images[preview.index] ?? { src, alt }
  const hasNavigation = (preview?.images.length ?? 0) > 1

  // 1. 在已打开的图片序列内移动，首尾保持不动。
  function showAdjacentImage(direction: -1 | 1) {
    setPreview((preview) => {
      if (!preview) return preview
      const index = preview.index + direction
      if (index < 0 || index >= preview.images.length) return preview
      return { ...preview, index }
    })
  }

  return (
    <Dialog
      open={!!preview && !exitComplete}
      onOpenChangeComplete={(open) => {
        if (!open) {
          setPreview(undefined)
          setIsClosing(false)
          setExitComplete(false)
        }
      }}
      onOpenChange={(open) => {
        // 1. 打开时从缩略图位置开始；关闭时丢弃本次序列。
        if (!open) {
          if (preview?.mobile) setIsClosing(true)
          else setPreview(undefined)
          return
        }
        const images = imageKey ? (sequence?.getImages() ?? []) : []
        const index = images.findIndex((image) => image.key === imageKey)
        setPreview({
          images: index < 0 ? [{ key: imageKey ?? "", src, alt }] : images,
          index: Math.max(index, 0),
          mobile: isMobile,
          thumbnail: thumbnail.current,
        })
      }}
    >
      <PreviewImageSource src={src} imageKey={imageKey}>
        {(url) => (
          <PreviewImage
            isThumbnail
            imageRef={thumbnail}
            thumbnailKey={imageKey ?? ""}
            src={url}
            alt={alt}
            className={cn(
              "max-h-40 max-w-full border object-contain",
              className
            )}
          />
        )}
      </PreviewImageSource>
      {preview?.mobile ? (
        <MobileImageGallery
          images={preview.images}
          initialIndex={preview.index}
          thumbnail={preview.thumbnail}
          isClosing={isClosing}
          onClosed={() => setExitComplete(true)}
          photo={MobileGalleryPhoto}
        />
      ) : !isMobile || preview ? (
        <DialogContent
          showCloseButton={false}
          className="flex h-dvh max-h-dvh w-screen max-w-none flex-col gap-0 p-0 text-body sm:h-[90dvh] sm:max-w-[90vw]"
          onKeyDown={(event) => {
            if (!hasNavigation) return
            if (event.key === "ArrowLeft" || event.key === "ArrowRight") {
              event.preventDefault()
              showAdjacentImage(event.key === "ArrowLeft" ? -1 : 1)
            }
          }}
        >
          <ImageViewer
            key={preview?.index}
            src={displayedImage.src}
            imageKey={preview?.images[preview.index].key}
            alt={displayedImage.alt ?? ""}
            title={
              <DialogTitle className="truncate text-section">
                {t("imagePreview.title")}
              </DialogTitle>
            }
            close={
              <Tooltip disabled={isMobile}>
                <TooltipTrigger
                  render={
                    <DialogClose
                      render={
                        <Button
                          variant="ghost"
                          size="icon"
                          aria-label={t("imagePreview.close")}
                        />
                      }
                    />
                  }
                >
                  <XIcon />
                </TooltipTrigger>
                <TooltipContent className="text-caption">
                  {t("imagePreview.close")}
                </TooltipContent>
              </Tooltip>
            }
            previous={
              hasNavigation && (
                <Button
                  variant="outline"
                  size="icon"
                  className="absolute inset-y-0 left-2 z-10 my-auto rounded-none bg-popover text-popover-foreground"
                  aria-label={t("imagePreview.previous")}
                  disabled={preview?.index === 0}
                  focusableWhenDisabled
                  onClick={() => showAdjacentImage(-1)}
                >
                  <ChevronLeftIcon />
                </Button>
              )
            }
            next={
              hasNavigation && (
                <Button
                  variant="outline"
                  size="icon"
                  className="absolute inset-y-0 right-2 z-10 my-auto rounded-none bg-popover text-popover-foreground"
                  aria-label={t("imagePreview.next")}
                  disabled={
                    preview?.index === (preview?.images.length ?? 0) - 1
                  }
                  focusableWhenDisabled
                  onClick={() => showAdjacentImage(1)}
                >
                  <ChevronRightIcon />
                </Button>
              )
            }
          />
          {hasNavigation && preview && (
            <div
              role="status"
              className="shrink-0 pb-3 text-center text-caption color-muted tabular-nums"
            >
              {t("imagePreview.position", {
                index: preview.index + 1,
                count: preview.images.length,
              })}
            </div>
          )}
        </DialogContent>
      ) : null}
    </Dialog>
  )
}

// 移动预览复用缩略图位图，其他图片仍用原来源解析和重试。
function MobileGalleryPhoto({
  image,
  imageRef,
  onLoad,
  resolvedSource,
}: MobileGalleryPhotoProps) {
  // 1. 已解析的图片地址直接交给图片节点。
  const render = (url: string) => (
    <PreviewImage
      src={url}
      alt={image.alt ?? ""}
      className="size-full origin-top-left object-contain"
      imageRef={imageRef}
      onLoad={onLoad}
    />
  )
  if (resolvedSource) return render(resolvedSource)
  return (
    <PreviewImageSource src={image.src} imageKey={image.key}>
      {render}
    </PreviewImageSource>
  )
}

// 缩略图和预览共用来源解析；没有来源配置时直接显示地址。
function PreviewImageSource({
  src,
  imageKey,
  children,
}: {
  src: string
  imageKey?: string
  children: (url: string) => ReactNode
}) {
  const sequence = useContext(ImagePreviewSequenceContext)
  return sequence
    ? sequence.renderSource(src, imageKey, children)
    : children(src)
}

// 加载失败只替换这张图片；重试时重新挂载图片节点。
function PreviewImage({
  src,
  alt,
  className,
  isThumbnail = false,
  width,
  onLoad,
  imageRef,
  thumbnailKey,
}: {
  src: string
  alt: string
  className: string
  width?: number
  onLoad?: (img: HTMLImageElement) => void
  imageRef?: Ref<HTMLImageElement>
  thumbnailKey?: string
  isThumbnail?: boolean
}) {
  const { t } = useTranslation()
  const [failedSource, setFailedSource] = useState<string>()
  if (failedSource === src)
    return (
      <span
        role="alert"
        className="flex flex-col items-center gap-2 p-4 text-caption color-destructive"
      >
        {t("imagePreview.failed")}
        <Button
          variant="outline"
          onClick={(event) => {
            event.stopPropagation()
            setFailedSource(undefined)
          }}
        >
          {t("common.actions.retry")}
        </Button>
      </span>
    )
  const image = (
    <img
      src={src}
      ref={imageRef}
      data-preview-thumbnail={thumbnailKey}
      alt={alt}
      draggable={false}
      style={{ width }}
      onLoad={(e) => onLoad?.(e.currentTarget)}
      className={className}
      onError={() => setFailedSource(src)}
    />
  )
  return isThumbnail ? (
    <DialogTrigger
      render={
        <Button
          variant="ghost"
          className="h-auto max-w-full touch-manipulation p-0"
          aria-label={t("imagePreview.open", { name: alt })}
        />
      }
    >
      {image}
    </DialogTrigger>
  ) : (
    image
  )
}

type Point = { x: number; y: number }
function contactGeometry(points: Map<number, Point>) {
  const [a, b] = points.values()
  return b
    ? {
        x: (a.x + b.x) / 2,
        y: (a.y + b.y) / 2,
        span: Math.hypot(b.x - a.x, b.y - a.y),
      }
    : { ...a, span: 0 }
}

// 文件标签与消息弹窗共用缩放比例；未指定比例时随窗口适配。
export function ImageViewer({
  src,
  imageKey,
  alt,
  title,
  close,
  previous,
  next,
}: {
  src: string
  imageKey?: string
  alt: string
  title: ReactNode
  close?: ReactNode
  previous?: ReactNode
  next?: ReactNode
}) {
  const { t } = useTranslation()
  const viewport = useRef<HTMLDivElement>(null)
  const [scale, setScale] = useState<number | null>(null)
  const [size, setSize] = useState({ w: 0, h: 0 })
  const [area, setArea] = useState({ w: 0, h: 0 })
  const fit =
    size.w && area.w
      ? Math.min(1, (area.w - 24) / size.w, (area.h - 24) / size.h)
      : 1
  const ratio = scale ?? fit
  const contacts = useRef(new Map<number, Point>())
  const tap = useRef<Point | null>(null)
  const lastTap = useRef<{ time: number; point: Point } | null>(null)
  // 将两指中心（或鼠标位置）对应的像素移到新的中心。
  function zoom(value: number | null, from?: Point, to?: Point) {
    const vp = viewport.current,
      img = vp?.querySelector("img")
    if (!vp || !img || !size.w) return
    const rect = img.getBoundingClientRect(),
      box = vp.getBoundingClientRect()
    const center = from ?? {
      x: box.left + vp.clientWidth / 2,
      y: box.top + vp.clientHeight / 2,
    }
    const dest = to ?? center
    const u = (center.x - rect.left) / rect.width,
      v = (center.y - rect.top) / rect.height
    flushSync(() =>
      setScale(
        value === null
          ? null
          : Math.max(Math.min(0.1, fit), Math.min(16, value))
      )
    )
    if (value === null) {
      vp.scrollTo(0, 0)
      return
    }
    const r = img.getBoundingClientRect()
    vp.scrollBy(r.left + u * r.width - dest.x, r.top + v * r.height - dest.y)
  }
  const wheel = useEffectEvent((event: WheelEvent) => {
    event.preventDefault()
    const delta =
      event.deltaY *
      (event.deltaMode === 1 ? 16 : event.deltaMode === 2 ? area.h : 1)
    zoom(ratio * Math.exp(-delta * 0.002), {
      x: event.clientX,
      y: event.clientY,
    })
  })
  useLayoutEffect(() => {
    const vp = viewport.current!
    const resize = () => setArea({ w: vp.clientWidth, h: vp.clientHeight })
    resize()
    const ro = new ResizeObserver(resize)
    ro.observe(vp)
    const onWheel = (e: WheelEvent) => wheel(e)
    vp.addEventListener("wheel", onWheel, { passive: false })
    return () => {
      ro.disconnect()
      vp.removeEventListener("wheel", onWheel)
    }
  }, [])
  function release(e: ReactPointerEvent) {
    if (!contacts.current.delete(e.pointerId)) return
    const p = tap.current
    tap.current = null
    if (e.type !== "pointerup" || !p) return
    const prev = lastTap.current
    const time = e.timeStamp
    if (
      prev &&
      time - prev.time < 350 &&
      Math.hypot(p.x - prev.point.x, p.y - prev.point.y) < 24
    ) {
      lastTap.current = null
      zoom(scale === 1 ? null : 1, p)
    } else lastTap.current = { time, point: p }
  }
  return (
    <>
      <header className="flex h-9 shrink-0 items-center gap-1 border-b bg-background px-2">
        <div className="mr-auto min-w-0">{title}</div>
        <div className="flex shrink-0 items-center color-muted">
          <Button
            variant="ghost"
            size="sm"
            className="px-1 text-ui"
            aria-pressed={scale === null}
            onClick={() => zoom(null)}
          >
            {t("imagePreview.fit")}
          </Button>
          <Button
            variant="ghost"
            size="sm"
            className="px-1 text-ui"
            aria-pressed={scale === 1}
            onClick={() => zoom(1)}
          >
            {t("imagePreview.actualSize")}
          </Button>
          <Button
            variant="ghost"
            size="icon-sm"
            aria-label={t("imagePreview.zoomOut")}
            onClick={() => zoom(ratio / 1.25)}
          >
            <MinusIcon />
          </Button>
          <span className="text-token tabular-nums">
            {Math.round(ratio * 100)}%
          </span>
          <Button
            variant="ghost"
            size="icon-sm"
            aria-label={t("imagePreview.zoomIn")}
            onClick={() => zoom(ratio * 1.25)}
          >
            <PlusIcon />
          </Button>
        </div>
        {close}
      </header>
      <div className="relative flex min-h-0 flex-1 items-center">
        {previous}
        <div
          ref={viewport}
          data-image-scroll
          className="h-full min-w-0 flex-1 touch-none [scrollbar-width:none] overflow-auto overscroll-contain select-none"
          onPointerDown={(e) => {
            if (
              e.button !== 0 ||
              !size.w ||
              (e.target as HTMLElement).closest("button")
            )
              return
            const p = { x: e.clientX, y: e.clientY }
            contacts.current.set(e.pointerId, p)
            tap.current = contacts.current.size === 1 ? p : null
            if (!tap.current) lastTap.current = null
            e.currentTarget.setPointerCapture(e.pointerId)
          }}
          onPointerMove={(e) => {
            const points = contacts.current
            if (!points.has(e.pointerId)) return
            const before = contactGeometry(points)
            points.set(e.pointerId, { x: e.clientX, y: e.clientY })
            const after = contactGeometry(points)
            if (
              tap.current &&
              Math.hypot(after.x - tap.current.x, after.y - tap.current.y) < 3
            )
              return
            tap.current = null
            lastTap.current = null
            zoom(
              ratio *
                (before.span && after.span ? after.span / before.span : 1),
              before,
              after
            )
          }}
          onPointerUp={release}
          onPointerCancel={release}
          onLostPointerCapture={release}
        >
          <div
            className="grid min-h-full min-w-full place-items-center"
            style={
              scale === null
                ? undefined
                : {
                    width: size.w * ratio + area.w,
                    height: size.h * ratio + area.h,
                  }
            }
          >
            <PreviewImageSource src={src} imageKey={imageKey}>
              {(url) => (
                <PreviewImage
                  src={url}
                  alt={alt}
                  width={size.w ? size.w * ratio : undefined}
                  onLoad={(img) =>
                    setSize({ w: img.naturalWidth, h: img.naturalHeight })
                  }
                  className={size.w ? "max-w-none" : "max-h-full max-w-full"}
                />
              )}
            </PreviewImageSource>
          </div>
        </div>
        {next}
      </div>
    </>
  )
}
