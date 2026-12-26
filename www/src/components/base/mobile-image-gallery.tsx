import { Dialog as DialogPrimitive } from "@base-ui/react/dialog"
import {
  ChevronLeftIcon,
  ChevronRightIcon,
  MinusIcon,
  PlusIcon,
  XIcon,
} from "lucide-react"
import {
  animate,
  motion,
  useMotionValue,
  useMotionValueEvent,
  useTransform,
  type MotionValue,
} from "motion/react"
import {
  useLayoutEffect,
  useRef,
  useState,
  type ComponentType,
  type PointerEvent,
  type Ref,
} from "react"
import { flushSync } from "react-dom"
import { useTranslation } from "react-i18next"
import { DialogClose, DialogPortal, DialogTitle } from "@/components/ui/dialog"
import { Button } from "@/components/ui/button"
import type { PreviewableImage } from "@/lib/image-preview-sequence"

type Point = { x: number; y: number }
type Size = { width: number; height: number }
type Frame = Point & Size
type Camera = Point & { scale: number }
type GalleryGesture = {
  kind: "waiting" | "vertical" | "horizontal" | "pinch" | "pan"
  start: Point
  last: Point
  lastTime: number
  velocity: Point
  pinch?: { center: Point; span: number; moved: boolean; time: number }
}

const homeCamera: Camera = { x: 0, y: 0, scale: 1 }
const ease = [0.22, 1, 0.36, 1] as const
const settle = { duration: 0.32, ease }
const slide = { duration: 0.24, ease }
const fullImageTransform = "translate(0%, 0%) scale(1)"
const clamp = (value: number, low: number, high: number) =>
  Math.max(low, Math.min(high, value))

export type MobileGalleryPhotoProps = {
  image: PreviewableImage
  imageRef: Ref<HTMLImageElement>
  onLoad: (image: HTMLImageElement) => void
  resolvedSource?: string
}

// 移动预览保留相邻图片、当前手势和本次打开期间的各图缩放位置。
export function MobileImageGallery({
  images,
  initialIndex,
  thumbnail,
  isClosing,
  onClosed,
  photo: Photo,
}: {
  images: PreviewableImage[]
  initialIndex: number
  thumbnail: HTMLImageElement | null
  isClosing: boolean
  onClosed: () => void
  photo: ComponentType<MobileGalleryPhotoProps>
}) {
  const { t } = useTranslation()
  const [opening] = useState(() => ({
    anchor: getThumbnailFrame(thumbnail),
    source: thumbnail?.complete ? thumbnail.currentSrc : undefined,
  }))
  const [index, setIndex] = useState(initialIndex)
  const [viewport, setViewport] = useState<Size>(() => ({
    width: innerWidth,
    height: innerHeight,
  }))
  const [sizes, setSizes] = useState<Record<number, Size>>(() =>
    thumbnail?.naturalWidth
      ? {
          [initialIndex]: {
            width: thumbnail.naturalWidth,
            height: thumbnail.naturalHeight,
          },
        }
      : {}
  )
  const [dismissed, setDismissed] = useState(false)
  const [popup, setPopup] = useState<HTMLDivElement | null>(null)
  const photoNodes = useRef(new Map<number, HTMLImageElement>())
  const [cameras, setCameras] = useState<Record<number, Camera>>({})
  const hiddenThumbnail = useRef<HTMLImageElement | null>(null)
  const contacts = useRef(new Map<number, Point>())
  const gesture = useRef<GalleryGesture | null>(null)
  const lastTap = useRef<{ point: Point; time: number } | null>(null)
  const transition = useRef<"opening" | "sliding" | "closing" | null>("opening")
  const opened = useRef(false)
  const finishClose = useRef(onClosed)
  const pageX = useMotionValue(0)
  const dragY = useMotionValue(0)
  const zoomX = useMotionValue(0)
  const zoomY = useMotionValue(0)
  const zoomScale = useMotionValue(1)
  const photoY = useTransform(() => zoomY.get() + dragY.get())
  const curtain = useMotionValue(0)
  const controls = useTransform(
    () => curtain.get() * (1 - clamp(Math.abs(dragY.get()) / 64, 0, 1))
  )
  const backdrop = useTransform(
    () =>
      curtain.get() *
      (1 - clamp(Math.abs(dragY.get()) / (viewport.height * 0.46), 0, 1))
  )
  const fitted = fitImage(sizes[index], viewport)
  const actualScale = sizes[index] ? sizes[index].width / fitted.width : 1

  // 1. 打开时用缩略图已加载的位图和可见几何，退场完成后再恢复原图和弹层焦点。
  useLayoutEffect(() => {
    finishClose.current = onClosed
  }, [onClosed])
  useLayoutEffect(() => {
    if (!popup) return
    const element = popup
    const resize = () =>
      setViewport({ width: element.clientWidth, height: element.clientHeight })
    resize()
    const observer = new ResizeObserver(resize)
    observer.observe(element)
    return () => {
      observer.disconnect()
      if (hiddenThumbnail.current) hiddenThumbnail.current.style.visibility = ""
    }
  }, [popup])
  useLayoutEffect(() => {
    if (opened.current || !popup) return
    const image = photoNodes.current.get(initialIndex)
    opened.current = true
    if (opening.anchor && thumbnail && image) {
      image.style.visibility = "hidden"
      void image.decode().then(
        () => {
          if (!image.isConnected || transition.current !== "opening") return
          hiddenThumbnail.current = thumbnail
          thumbnail.style.setProperty("visibility", "hidden")
          const origin = imageKeyframe(
            image.getBoundingClientRect(),
            opening.anchor!
          )
          image.style.transform = origin.transform
          image.style.clipPath = origin.clipPath
          image.style.removeProperty("visibility")
          void animate(
            image,
            {
              transform: [origin.transform, fullImageTransform],
              clipPath: [origin.clipPath, fullImageClip],
            },
            settle
          ).then(() => {
            if (transition.current === "opening") transition.current = null
          })
          void animate(curtain, 1, settle)
        },
        () => {
          if (!image.isConnected || transition.current !== "opening") return
          image.style.removeProperty("visibility")
          transition.current = null
          void animate(curtain, 1, settle)
        }
      )
    } else {
      transition.current = null
      void animate(curtain, 1, settle)
    }
  })

  // 2. 缩放和拖动使用同一画面坐标；一张图的相机参数留在本次预览。
  function constrainCamera(camera: Camera) {
    const x = Math.max(0, (fitted.width * camera.scale - viewport.width) / 2)
    const y = Math.max(0, (fitted.height * camera.scale - viewport.height) / 2)
    return {
      scale: camera.scale,
      x: clamp(camera.x, -x, x),
      y: clamp(camera.y, -y, y),
    }
  }

  function moveCamera(camera: Camera, smooth = false) {
    const target = constrainCamera(camera)
    if (smooth) {
      void animate(zoomScale, target.scale, settle)
      void animate(zoomX, target.x, settle)
      void animate(zoomY, target.y, settle)
    } else {
      zoomScale.set(target.scale)
      zoomX.set(target.x)
      zoomY.set(target.y)
    }
  }

  function zoomAt(scale: number, from?: Point, to = from, smooth = false) {
    if (!sizes[index] || transition.current || !popup) return
    const next = clamp(scale, 1, Math.max(6, actualScale))
    const ratio = next / zoomScale.get()
    const bounds = popup.getBoundingClientRect()
    const center = {
      x: bounds.x + viewport.width / 2,
      y: bounds.y + viewport.height / 2,
    }
    const start = from ?? center
    const end = to ?? center
    moveCamera(
      {
        scale: next,
        x: end.x - center.x + (zoomX.get() + center.x - start.x) * ratio,
        y: end.y - center.y + (zoomY.get() + center.y - start.y) * ratio,
      },
      smooth
    )
  }

  async function showAdjacent(direction: -1 | 1) {
    if (transition.current) return
    const next = index + direction
    if (!images[next] || !isSlideReady(next)) {
      void animate(pageX, 0, slide)
      return
    }
    transition.current = "sliding"
    const saved = constrainCamera({
      x: zoomX.get(),
      y: zoomY.get(),
      scale: zoomScale.get(),
    })
    await animate(pageX, -direction * viewport.width, slide)
    if (transition.current !== "sliding") return
    const nextCamera = cameras[next] ?? homeCamera
    hideThumbnail(findThumbnail(next))
    flushSync(() => {
      zoomX.jump(nextCamera.x)
      zoomY.jump(nextCamera.y)
      zoomScale.jump(nextCamera.scale)
      pageX.jump(0)
      setCameras({ ...cameras, [index]: saved })
      setIndex(next)
    })
    transition.current = null
  }

  function isSlideReady(page: number) {
    const photo = photoNodes.current.get(page)
    return (
      !!(photo?.complete && photo.naturalWidth) ||
      !!popup?.querySelector(
        `[data-image-page="${page}"] :is([role="alert"], [data-image-unavailable])`
      )
    )
  }

  function findThumbnail(page: number) {
    if (page === initialIndex && getThumbnailFrame(thumbnail)) return thumbnail
    return [
      ...document.querySelectorAll<HTMLImageElement>(
        "img[data-preview-thumbnail]"
      ),
    ].find(
      (node) =>
        images[page].key !== "" &&
        node.dataset.previewThumbnail === images[page].key &&
        getThumbnailFrame(node)
    )
  }

  function hideThumbnail(anchor?: HTMLImageElement | null) {
    hiddenThumbnail.current?.style.removeProperty("visibility")
    hiddenThumbnail.current = anchor ?? null
    anchor?.style.setProperty("visibility", "hidden")
  }

  async function closeGallery() {
    if (transition.current === "closing") return
    transition.current = "closing"
    for (const value of [pageX, dragY, zoomX, zoomY, zoomScale]) value.stop()
    const image = photoNodes.current.get(index)
    const anchor = findThumbnail(index)
    const target = getThumbnailFrame(anchor)
    const animations = [animate(curtain, 0, settle)]
    if (image?.parentElement && target && anchor) {
      hideThumbnail(anchor)
      const rect = image.parentElement.getBoundingClientRect()
      const destination = imageKeyframe(rect, target)
      animations.push(
        animate(
          image,
          {
            transform: [
              image.style.transform || fullImageTransform,
              destination.transform,
            ],
            clipPath: [
              image.style.clipPath || fullImageClip,
              destination.clipPath,
            ],
          },
          settle
        )
      )
    } else if (image) {
      animations.push(animate(image, { opacity: 0, scale: 0.96 }, settle))
    }
    await Promise.all(animations)
    image?.style.setProperty("visibility", "hidden")
    hideThumbnail()
    finishClose.current()
  }

  useLayoutEffect(() => {
    if (isClosing || dismissed) void closeGallery()
  })
  useLayoutEffect(() => {
    if (!popup || !images[index].key) return
    const observer = new MutationObserver(() => {
      const hidden = hiddenThumbnail.current
      if (!hidden || hidden.isConnected) return
      const key = images[index].key
      const replacements = document.querySelectorAll<HTMLImageElement>(
        `img[data-preview-thumbnail="${CSS.escape(key)}"]`
      )
      const replacement = [...replacements].find(
        (node) => node.getClientRects().length
      )
      if (replacement) {
        hidden.style.removeProperty("visibility")
        replacement.style.setProperty("visibility", "hidden")
        hiddenThumbnail.current = replacement
      }
    })
    observer.observe(
      thumbnail?.closest('[data-slot="message-scroller"]') ??
        thumbnail?.parentElement ??
        document.body,
      { childList: true, subtree: true }
    )
    return () => observer.disconnect()
  }, [images, index, popup, thumbnail])

  // 3. 单指先平移放大画面，抵达边缘后才把剩余距离交给纵拖退场或横向翻页。
  function handlePointerDown(event: PointerEvent<HTMLDivElement>) {
    if (
      event.button !== 0 ||
      transition.current ||
      contacts.current.size >= 2 ||
      (event.target as HTMLElement).closest("button")
    )
      return
    const point = { x: event.clientX, y: event.clientY }
    contacts.current.set(event.pointerId, point)
    event.currentTarget.setPointerCapture(event.pointerId)
    if (contacts.current.size === 1) {
      for (const value of [pageX, dragY, zoomX, zoomY, zoomScale]) value.stop()
      gesture.current = {
        start: point,
        last: point,
        lastTime: event.timeStamp,
        velocity: { x: 0, y: 0 },
        kind: pageX.get() ? "horizontal" : dragY.get() ? "vertical" : "waiting",
      }
    } else {
      const two = contactPair(contacts.current)
      if (!gesture.current) return
      gesture.current.kind = "pinch"
      gesture.current.pinch = { ...two, moved: false, time: event.timeStamp }
      lastTap.current = null
      void animate(pageX, 0, slide)
      void animate(dragY, 0, slide)
    }
  }

  function handlePointerMove(event: PointerEvent<HTMLDivElement>) {
    const drag = gesture.current
    if (!drag || !contacts.current.has(event.pointerId) || transition.current)
      return
    const point = { x: event.clientX, y: event.clientY }
    const before =
      contacts.current.size === 2 ? contactPair(contacts.current) : undefined
    contacts.current.set(event.pointerId, point)
    if (drag.kind === "pinch") {
      if (before && drag.pinch) {
        const after = contactPair(contacts.current)
        if (
          !drag.pinch.moved &&
          Math.abs(after.span - drag.pinch.span) < 6 &&
          Math.hypot(
            after.center.x - drag.pinch.center.x,
            after.center.y - drag.pinch.center.y
          ) < 6
        )
          return
        const start = drag.pinch.moved ? before : drag.pinch
        drag.pinch.moved = true
        zoomAt(
          (zoomScale.get() * after.span) / Math.max(1, start.span),
          start.center,
          after.center
        )
      }
      return
    }
    const total = { x: point.x - drag.start.x, y: point.y - drag.start.y }
    if (drag.kind === "waiting" && Math.hypot(total.x, total.y) < 7) return
    const delta = { x: point.x - drag.last.x, y: point.y - drag.last.y }
    const elapsed = Math.max(1, event.timeStamp - drag.lastTime)
    drag.velocity = { x: delta.x / elapsed, y: delta.y / elapsed }
    drag.last = point
    drag.lastTime = event.timeStamp
    lastTap.current = null
    if (drag.kind === "horizontal" || drag.kind === "vertical") {
      const axis = drag.kind === "horizontal" ? "x" : "y"
      const offset = axis === "x" ? pageX : dragY
      const old = offset.get()
      if (!old || Math.sign(old + delta[axis]) !== Math.sign(old)) {
        delta[axis] += old
        offset.set(0)
        const camera = {
          scale: zoomScale.get(),
          x: zoomX.get(),
          y: zoomY.get(),
        }
        camera[axis] += delta[axis]
        moveCamera(camera)
        drag.start = point
        drag.kind = "waiting"
      } else if (axis === "x") slideBy(delta.x)
      else offset.set(old + delta.y)
    } else {
      const scale = zoomScale.get()
      const wanted = {
        scale,
        x: zoomX.get() + delta.x,
        y: zoomY.get() + delta.y,
      }
      const bounded = constrainCamera(wanted)
      moveCamera(bounded)
      if (drag.kind === "pan") return
      const excessX = wanted.x - bounded.x
      const excessY = wanted.y - bounded.y
      if (Math.abs(total.y) > Math.abs(total.x)) {
        if (Math.abs(excessY) < 0.5) return
        drag.kind = "vertical"
        dragY.set(excessY)
      } else {
        if (Math.abs(excessX) < 0.5) return
        drag.kind = "horizontal"
        slideBy(excessX)
      }
    }
  }

  function slideBy(delta: number) {
    const x = pageX.get() + delta
    const neighbor = index + (x < 0 ? 1 : -1)
    const limit = isSlideReady(neighbor) ? viewport.width : 28
    pageX.set(
      limit === 28 ? limit * Math.tanh(x / limit) : clamp(x, -limit, limit)
    )
  }

  function handlePointerEnd(event: PointerEvent<HTMLDivElement>) {
    if (!contacts.current.delete(event.pointerId) || !gesture.current) return
    const drag = gesture.current
    if (event.type !== "pointerup") {
      contacts.current.clear()
      lastTap.current = null
      gesture.current = null
      void animate(pageX, 0, slide)
      void animate(dragY, 0, settle)
      return
    }
    if (contacts.current.size) {
      if (drag.kind === "pinch" && drag.pinch?.moved) {
        const [point] = contacts.current.values()
        drag.kind = "pan"
        drag.start = point
        drag.last = point
        drag.lastTime = event.timeStamp
      }
      return
    }
    gesture.current = null
    const fresh = event.timeStamp - drag.lastTime < 100
    if (drag.kind === "pinch") {
      if (
        drag.pinch &&
        !drag.pinch.moved &&
        event.timeStamp - drag.pinch.time < 280
      ) {
        zoomAt(
          zoomScale.get() > 1.01 ? 1 : 2.5,
          drag.pinch.center,
          drag.pinch.center,
          true
        )
      }
    } else if (drag.kind === "vertical") {
      const y = dragY.get()
      if (
        Math.abs(y) > viewport.height * 0.25 ||
        (fresh && Math.abs(y) > 28 && Math.sign(y) * drag.velocity.y > 0.85)
      )
        setDismissed(true)
      else void animate(dragY, 0, settle)
    } else if (drag.kind === "horizontal") {
      const x = pageX.get()
      if (
        Math.abs(x) > viewport.width * 0.21 ||
        (fresh && Math.abs(x) > 24 && Math.sign(x) * drag.velocity.x > 0.65)
      )
        void showAdjacent(x > 0 ? -1 : 1)
      else void animate(pageX, 0, slide)
    } else if (
      drag.kind === "waiting" &&
      Math.hypot(drag.last.x - drag.start.x, drag.last.y - drag.start.y) < 7 &&
      !drag.velocity.x &&
      !drag.velocity.y
    ) {
      const previous = lastTap.current
      if (
        previous &&
        event.timeStamp - previous.time < 350 &&
        Math.hypot(
          drag.start.x - previous.point.x,
          drag.start.y - previous.point.y
        ) < 24
      ) {
        lastTap.current = null
        zoomAt(
          zoomScale.get() > 1.01 ? 1 : Math.max(2, actualScale),
          drag.start,
          drag.start,
          true
        )
      } else lastTap.current = { point: drag.start, time: event.timeStamp }
    }
  }

  return (
    <DialogPortal>
      <DialogPrimitive.Popup
        ref={setPopup}
        data-mobile-image-gallery=""
        className="fixed inset-0 isolate z-50 overflow-hidden text-body text-white outline-none"
        onKeyDown={(event) => {
          if (event.key === "ArrowLeft" || event.key === "ArrowRight") {
            event.preventDefault()
            void showAdjacent(event.key === "ArrowLeft" ? -1 : 1)
          }
        }}
      >
        <motion.div
          data-image-backdrop=""
          className="absolute inset-0 bg-black"
          style={{ opacity: backdrop }}
        />
        <div
          data-image-scroll=""
          className="absolute inset-0 touch-none select-none"
          onPointerDown={handlePointerDown}
          onPointerMove={handlePointerMove}
          onPointerUp={handlePointerEnd}
          onPointerCancel={handlePointerEnd}
          onLostPointerCapture={handlePointerEnd}
        >
          <motion.div className="absolute inset-0" style={{ x: pageX }}>
            {images
              .slice(Math.max(0, index - 1), index + 2)
              .map((image, offset) => {
                const page = Math.max(0, index - 1) + offset
                const selected = page === index
                const fit = fitImage(sizes[page], viewport)
                const saved = cameras[page] ?? homeCamera
                return (
                  <div
                    key={page}
                    data-image-page={page}
                    aria-hidden={selected ? undefined : true}
                    inert={!selected}
                    className="absolute inset-0 grid place-items-center overflow-hidden"
                    style={{ left: `${(page - index) * 100}%`, width: "100%" }}
                  >
                    <motion.div
                      className="grid place-items-center"
                      style={{
                        width: fit.width,
                        height: fit.height,
                        x: selected ? zoomX : saved.x,
                        y: selected ? photoY : saved.y,
                        scale: selected ? zoomScale : saved.scale,
                      }}
                    >
                      <Photo
                        image={image}
                        imageRef={(node) => {
                          if (node) photoNodes.current.set(page, node)
                          else photoNodes.current.delete(page)
                        }}
                        onLoad={(node) => {
                          setSizes((previous) =>
                            previous[page]?.width === node.naturalWidth &&
                            previous[page]?.height === node.naturalHeight
                              ? previous
                              : {
                                  ...previous,
                                  [page]: {
                                    width: node.naturalWidth,
                                    height: node.naturalHeight,
                                  },
                                }
                          )
                        }}
                        resolvedSource={
                          page === initialIndex ? opening.source : undefined
                        }
                      />
                    </motion.div>
                  </div>
                )
              })}
          </motion.div>
        </div>
        <motion.header
          className="absolute inset-x-0 top-0 flex h-12 touch-manipulation items-center gap-1 bg-black/75 px-2"
          style={{ opacity: controls }}
        >
          <DialogTitle className="mr-auto min-w-0 truncate text-section text-white">
            {t("imagePreview.title")}
          </DialogTitle>
          {sizes[index] && (
            <GalleryZoomControls
              scale={zoomScale}
              actualScale={actualScale}
              onZoom={(scale) => zoomAt(scale, undefined, undefined, true)}
            />
          )}
          <DialogClose
            render={
              <Button
                variant="ghost"
                size="icon"
                aria-label={t("imagePreview.close")}
              />
            }
          >
            <XIcon />
          </DialogClose>
        </motion.header>
        {images.length > 1 && (
          <motion.div
            className="pointer-events-none absolute inset-0"
            style={{ opacity: controls }}
          >
            <Button
              variant="outline"
              size="icon"
              className="pointer-events-auto absolute inset-y-0 left-2 my-auto touch-manipulation border-white/25 bg-black/75 text-white hover:bg-black hover:text-white"
              disabled={index === 0}
              focusableWhenDisabled
              aria-label={t("imagePreview.previous")}
              onClick={() => void showAdjacent(-1)}
            >
              <ChevronLeftIcon />
            </Button>
            <Button
              variant="outline"
              size="icon"
              className="pointer-events-auto absolute inset-y-0 right-2 my-auto touch-manipulation border-white/25 bg-black/75 text-white hover:bg-black hover:text-white"
              disabled={index === images.length - 1}
              focusableWhenDisabled
              aria-label={t("imagePreview.next")}
              onClick={() => void showAdjacent(1)}
            >
              <ChevronRightIcon />
            </Button>
            <div
              role="status"
              className="absolute inset-x-0 bottom-0 bg-black/75 pt-2 pb-3 text-center text-caption tabular-nums"
            >
              {t("imagePreview.position", {
                index: index + 1,
                count: images.length,
              })}
            </div>
          </motion.div>
        )}
      </DialogPrimitive.Popup>
    </DialogPortal>
  )
}

// 缩放栏读取每一帧的实际倍率，图片不随读数重新渲染。
function GalleryZoomControls({
  scale,
  actualScale,
  onZoom,
}: {
  scale: MotionValue<number>
  actualScale: number
  onZoom: (scale: number) => void
}) {
  // 1. 实际尺寸和适配尺寸按钮跟随画面当前倍率。
  const { t } = useTranslation()
  const [scaleHundredths, setScaleHundredths] = useState(() =>
    Math.round(scale.get() * 100)
  )
  useMotionValueEvent(scale, "change", (value) =>
    setScaleHundredths(Math.round(value * 100))
  )
  return (
    <>
      <Button
        variant="ghost"
        size="sm"
        className="px-1 text-ui"
        aria-pressed={scaleHundredths === 100}
        onClick={() => onZoom(1)}
      >
        {t("imagePreview.fit")}
      </Button>
      <Button
        variant="ghost"
        size="sm"
        className="px-1 text-ui"
        aria-pressed={scaleHundredths === Math.round(actualScale * 100)}
        onClick={() => onZoom(actualScale)}
      >
        {t("imagePreview.actualSize")}
      </Button>
      <Button
        variant="ghost"
        size="icon-sm"
        aria-label={t("imagePreview.zoomOut")}
        onClick={() => onZoom(scale.get() / 1.25)}
      >
        <MinusIcon />
      </Button>
      <span className="text-token tabular-nums">
        {Math.round(scaleHundredths / actualScale)}%
      </span>
      <Button
        variant="ghost"
        size="icon-sm"
        aria-label={t("imagePreview.zoomIn")}
        onClick={() => onZoom(scale.get() * 1.25)}
      >
        <PlusIcon />
      </Button>
    </>
  )
}

// 计算预览图片的居中适配尺寸。
function fitImage(image: Size | undefined, viewport: Size): Size {
  // 1. 图片未就绪时用满页占位，得到尺寸后等比例框进画面。
  if (!image) return viewport
  const scale = Math.min(
    1,
    viewport.width / image.width,
    Math.max(1, viewport.height - 96) / image.height
  )
  return { width: image.width * scale, height: image.height * scale }
}

// 取两指中点和间距。
function contactPair(contacts: Map<number, Point>) {
  // 1. 两指间距驱动缩放，中点驱动画面位置。
  const [a, b] = contacts.values()
  return {
    center: { x: (a.x + b.x) / 2, y: (a.y + b.y) / 2 },
    span: Math.hypot(a.x - b.x, a.y - b.y),
  }
}

const fullImageClip = "inset(0% 0% 0% 0% round 0px)"

// 读取缩略图上实际绘制的矩形、可见裁切和圆角。
function getThumbnailFrame(
  image?: HTMLImageElement | null
): { painted: Frame; visible: Frame; radius: number } | undefined {
  // 1. 依据 object-fit 计算内容；扣除边框和沿途的可滚动裁切区。
  if (
    !image?.isConnected ||
    !image.complete ||
    !image.naturalWidth ||
    !image.getClientRects().length
  )
    return
  const bounds = image.getBoundingClientRect()
  const style = getComputedStyle(image)
  const x = bounds.x + image.clientLeft
  const y = bounds.y + image.clientTop
  const width = image.clientWidth
  const height = image.clientHeight
  const scale = (style.objectFit === "cover" ? Math.max : Math.min)(
    width / image.naturalWidth,
    height / image.naturalHeight
  )
  const paintedWidth = image.naturalWidth * scale
  const paintedHeight = image.naturalHeight * scale
  const position = style.objectPosition.split(" ")
  const offset = (part: string, free: number) =>
    part.endsWith("%") ? (parseFloat(part) / 100) * free : parseFloat(part) || 0
  const painted = {
    x: x + offset(position[0], width - paintedWidth),
    y: y + offset(position[1] ?? "50%", height - paintedHeight),
    width: paintedWidth,
    height: paintedHeight,
  }
  let left = Math.max(0, x, painted.x)
  let top = Math.max(0, y, painted.y)
  let right = Math.min(innerWidth, x + width, painted.x + painted.width)
  let bottom = Math.min(innerHeight, y + height, painted.y + painted.height)
  for (
    let parent = image.parentElement;
    parent && parent !== document.body;
    parent = parent.parentElement
  ) {
    const { overflowX, overflowY } = getComputedStyle(parent)
    if (overflowX === "visible" && overflowY === "visible") continue
    const clip = parent.getBoundingClientRect()
    if (overflowX !== "visible") {
      left = Math.max(left, clip.left)
      right = Math.min(right, clip.right)
    }
    if (overflowY !== "visible") {
      top = Math.max(top, clip.top)
      bottom = Math.min(bottom, clip.bottom)
    }
  }
  if (right <= left || bottom <= top) return
  return {
    painted,
    visible: { x: left, y: top, width: right - left, height: bottom - top },
    radius: Math.max(
      0,
      parseFloat(style.borderTopLeftRadius) - image.clientLeft
    ),
  }
}

// 把预览画面映射到已裁切的缩略图像素。
function imageKeyframe(
  image: DOMRect,
  anchor: NonNullable<ReturnType<typeof getThumbnailFrame>>
) {
  // 1. 同一比例缩放图像；用裁切矩形和半径恢复缩略图露出的像素。
  const scale = anchor.painted.width / image.width
  const percent = (value: number, reference: number) =>
    `${Math.max(0, (value / reference) * 100)}%`
  const { visible, painted } = anchor
  return {
    transform: `translate(${((painted.x - image.x) / image.width) * 100}%, ${((painted.y - image.y) / image.height) * 100}%) scale(${scale})`,
    clipPath: `inset(${percent(visible.y - painted.y, painted.height)} ${percent(painted.x + painted.width - visible.x - visible.width, painted.width)} ${percent(painted.y + painted.height - visible.y - visible.height, painted.height)} ${percent(visible.x - painted.x, painted.width)} round ${anchor.radius / scale}px)`,
  }
}
