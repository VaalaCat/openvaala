import { startTransition, useEffect, useState, type RefObject } from "react"
import { flushSync } from "react-dom"
import { useSidebar } from "@/components/ui/sidebar"

const systemEdge = 24
const velocityWindow = 100
const swipeIgnore = "data-base-ui-swipe-ignore"
const panelSelector =
  "[data-conversation-panel]:is([data-open], [data-ending-style], [data-panel-preview])"
const openOverlay =
  ':is([role="dialog"], [role="alertdialog"], [role="menu"], [role="listbox"], [data-slot="popover-content"]):not([hidden], [data-ending-style], [data-conversation-panel])'

type Sample = { x: number; time: number }

// 手机面板空闲时预挂，首次触摸不必等待它。
export function useWarmConversationPanel(enabled: boolean) {
  const [ready, setReady] = useState(false)
  useEffect(() => {
    if (!enabled || ready) return
    const mount = () => startTransition(() => setReady(true))
    if (typeof window.requestIdleCallback === "function") {
      const id = window.requestIdleCallback(mount)
      return () => window.cancelIdleCallback(id)
    }
    const id = window.setTimeout(mount, 150)
    return () => window.clearTimeout(id)
  }, [enabled, ready])
  return enabled && ready
}

export function drawerSettleDuration(distance: number, velocity: number) {
  return Math.abs(velocity) < 0.5
    ? 250
    : Math.min(250, Math.max(120, distance / Math.abs(velocity)))
}

export function getDrawerTransition(
  element: HTMLElement | null,
  property: string
) {
  return element
    ?.getAnimations()
    .find(
      (a) =>
        a instanceof CSSTransition &&
        a.transitionProperty === property &&
        a.playState !== "finished"
    )
}

// 单次松手的时间与这次 transform 过渡一起结束。
export function settleDrawer(
  panel: HTMLElement,
  backdrop: HTMLElement | null,
  distance: number,
  velocity: number,
  release: () => void,
  onSettled?: () => void
) {
  const duration = `${drawerSettleDuration(distance, velocity)}ms`
  panel.style.setProperty("--panel-settle-duration", duration)
  backdrop?.style.setProperty("--panel-settle-duration", duration)
  release()
  const animation = getDrawerTransition(panel, "transform")
  function clear() {
    if (
      panel.style.transition === "none" ||
      getDrawerTransition(panel, "transform")
    )
      return
    panel.style.removeProperty("--panel-settle-duration")
    backdrop?.style.removeProperty("--panel-settle-duration")
    onSettled?.()
  }
  if (animation) void animation.finished.then(clear, clear)
  else clear()
}

// 按拉出距离或松手前的平均速度决定面板是否打开。
export function shouldOpenConversationPanel(
  distance: number,
  width: number,
  velocity: number,
  wasOpen = false,
  initial = wasOpen ? width : 0
): boolean {
  return Math.abs(velocity) >= 0.5
    ? velocity > 0
    : wasOpen
      ? distance > Math.max(0, initial - width / 3)
      : distance >= width / 3
}

// 未分出方向时继续等待；竖向先超过门槛就交给滚动区。
export function getConversationSwipeIntent(dx: number, dy: number) {
  const x = Math.abs(dx),
    y = Math.abs(dy)
  return y > 10 && y > x
    ? "vertical"
    : x >= 12 && x > y
      ? "horizontal"
      : "pending"
}

// 读取横向滚动区在起手时仍可消费的方向。
function getScrollDirections(target: Element, region: HTMLElement) {
  // 1. 逐层读取实际滚动边界，方向使用屏幕坐标。
  let left = false,
    right = false
  for (
    let element: Element | null = target;
    element;
    element = element.parentElement
  ) {
    const max = element.scrollWidth - element.clientWidth
    if (max <= 1 && element !== region) continue
    const style = getComputedStyle(element)
    if (style.overflowX === "auto" || style.overflowX === "scroll") {
      const offset =
        style.direction === "rtl"
          ? max + element.scrollLeft
          : element.scrollLeft
      left ||= offset > 1
      right ||= offset < max - 1
    }
    if (element === region) break
  }
  return { left, right }
}

// 双向驱动侧栏位移，Drawer 继续管理弹层与焦点。
export function useConversationPanelSwipe(
  reading: RefObject<HTMLElement | null>,
  enabled: boolean,
  setDetailsOpen?: (open: boolean) => void
) {
  const { setOpenMobile } = useSidebar()
  useEffect(() => {
    const region = reading.current
    if (!enabled || !region) return
    let ignoredViewport: Element | null = null
    let settlingPreview:
      { panel: HTMLElement; backdrop: HTMLElement; cancel(): void } | undefined
    const CloseWatcher = (
      window as Window & {
        CloseWatcher?: new () => EventTarget & { destroy(): void }
      }
    ).CloseWatcher
    let previewCloseWatcher:
      InstanceType<NonNullable<typeof CloseWatcher>> | undefined
    let start:
      | {
          x: number
          y: number
          time: number
          panel: HTMLElement | null
          scroll: ReturnType<typeof getScrollDirections>
        }
      | undefined
    let drag:
      | {
          panel: HTMLElement
          backdrop: HTMLElement
          setOpen: (open: boolean) => void
          width: number
          direction: number
          wasOpen: boolean
          preview: boolean
          initial: number
          initialOpacity: number
          distance: number
          samples: Sample[]
        }
      | undefined

    // 1. 已打开的弹层和浏览器原生手势不参与拉出。
    function handleStart(event: TouchEvent) {
      if (event.touches.length !== 1) {
        finish(drag?.wasOpen ?? false)
        return
      }
      start = undefined
      const finger = event.touches[0]
      const target = event.target
      const panel = document.querySelector<HTMLElement>(panelSelector)
      // 只有本监听启用时，才在该次触摸里关闭 Base UI 的侧栏滑动。
      ignoredViewport?.removeAttribute(swipeIgnore)
      const viewport =
        target instanceof Element
          ? target.closest('[data-slot="drawer-viewport"]')
          : null
      ignoredViewport = panel && viewport?.contains(panel) ? viewport : null
      ignoredViewport?.setAttribute(swipeIgnore, "")
      if (
        !(target instanceof Element) ||
        (!panel && !region!.contains(target)) ||
        finger.clientX <= systemEdge ||
        finger.clientX >= window.innerWidth - systemEdge ||
        target.closest(
          'input, textarea, [contenteditable], [role="slider"], [data-conversation-composer], [data-trajectory-timeline]'
        ) ||
        window.getSelection()?.isCollapsed === false ||
        document.querySelector(openOverlay)
      )
        return
      start = {
        x: finger.clientX,
        y: finger.clientY,
        time: event.timeStamp,
        panel,
        scroll: getScrollDirections(
          target,
          panel?.contains(target) ? panel : region!
        ),
      }
    }

    // 2. 锁定横向手势；预挂的面板只动位置，未预挂时由 Drawer 立即打开。
    function handleMove(event: TouchEvent) {
      if (!start) return
      if (
        event.touches.length !== 1 ||
        window.getSelection()?.isCollapsed === false
      ) {
        finish(drag?.wasOpen ?? false)
        return
      }
      const finger = event.touches[0]
      if (!drag) {
        const dx = finger.clientX - start.x
        const intent = getConversationSwipeIntent(dx, finger.clientY - start.y)
        if (intent === "pending") return
        const existing =
          start.panel?.isConnected && start.panel.matches(panelSelector)
            ? start.panel
            : null
        const rtl = getComputedStyle(region!).direction === "rtl"
        const sidebar = existing
          ? existing.dataset.conversationPanel === "sidebar"
          : dx > 0 !== rtl
        const direction = sidebar !== rtl ? 1 : -1
        const setOpen = sidebar ? setOpenMobile : setDetailsOpen
        if (
          !setOpen ||
          intent === "vertical" ||
          (dx > 0 ? start.scroll.left : start.scroll.right) ||
          document.querySelector(openOverlay)
        ) {
          start = undefined
          return
        }
        const name = sidebar ? "sidebar" : "details"
        const matchingBackdrop = `[data-conversation-panel-backdrop="${name}"]`
        const offset = existing
          ? new DOMMatrixReadOnly(getComputedStyle(existing).transform).m41
          : undefined
        const oldBackdrop =
          existing && document.querySelector<HTMLElement>(matchingBackdrop)
        const initialOpacity = oldBackdrop
          ? Number(getComputedStyle(oldBackdrop).opacity)
          : 0
        const drawerOpen = existing?.hasAttribute("data-open") ?? false
        const wasOpen = drawerOpen || existing?.dataset.panelPreview === "open"
        const selector = `[data-conversation-panel="${name}"]`
        const preview =
          !drawerOpen && !!document.querySelector(`${selector}[data-panel-ready]`)
        if (!preview && !drawerOpen) flushSync(() => setOpen(true))
        const panel = document.querySelector<HTMLElement>(selector)
        const backdrop = document.querySelector<HTMLElement>(matchingBackdrop)
        if (!panel || !backdrop) {
          start = undefined
          return
        }
        if (preview) {
          settlingPreview = undefined
          previewCloseWatcher?.destroy()
          previewCloseWatcher = undefined
          panel.setAttribute("data-panel-preview", "")
          backdrop.setAttribute("data-panel-preview", "")
        }
        const width = panel.getBoundingClientRect().width
        const initial = Math.max(
          0,
          Math.min(width, width + (offset ?? -width * direction) * direction)
        )
        const origin = { x: start.x, time: start.time }
        start.x = finger.clientX
        drag = {
          panel,
          backdrop,
          direction,
          setOpen,
          width,
          initial,
          initialOpacity,
          wasOpen,
          preview,
          distance: initial,
          samples: [origin],
        }
        panel.style.transition = "none"
        backdrop.style.transition = "none"
      }
      if (event.cancelable) event.preventDefault()
      drag.distance = Math.min(
        drag.width,
        Math.max(0, drag.initial + (finger.clientX - start.x) * drag.direction)
      )
      drag.panel.style.transform = `translate3d(${(drag.distance - drag.width) * drag.direction}px,0,0)`
      const { initial, initialOpacity, distance, width } = drag
      drag.backdrop.style.opacity = String(
        distance === initial
          ? initialOpacity
          : distance > initial
            ? initialOpacity +
              ((1 - initialOpacity) * (distance - initial)) / (width - initial)
            : (initialOpacity * distance) / initial
      )
      drag.samples.push({ x: finger.clientX, time: event.timeStamp })
      while (drag.samples[0].time < event.timeStamp - velocityWindow)
        drag.samples.shift()
    }

    // 3. 恢复 Drawer 的过渡，从手指留下的位置滑向最终状态。
    function finish(open: boolean, sync = true, velocity = 0) {
      start = undefined
      if (!drag) return
      const motion = drag
      const { panel, backdrop, setOpen, width, distance, preview } = motion
      drag = undefined
      if (!open && !preview) {
        if (sync) flushSync(() => setOpen(open))
        else setOpen(open)
      }
      // 先提交当前变换，再让同一个 Drawer 过渡到 CSS 的目标位置。
      void getComputedStyle(panel).transform
      void getComputedStyle(backdrop).opacity
      const previewSettle = preview
        ? {
            panel,
            backdrop,
            cancel() {
              if (!open) return
              const x = new DOMMatrixReadOnly(getComputedStyle(panel).transform)
                .m41
              motion.distance = Math.max(0, width - Math.abs(x))
              drag = motion
              finish(false)
            },
          }
        : undefined
      if (previewSettle) {
        settlingPreview = previewSettle
        previewCloseWatcher?.destroy()
        previewCloseWatcher =
          open && CloseWatcher ? new CloseWatcher() : undefined
        previewCloseWatcher?.addEventListener("close", previewSettle.cancel)
      }
      settleDrawer(
        panel,
        backdrop,
        open ? width - distance : distance,
        velocity,
        () => {
          if (preview) {
            panel.setAttribute("data-panel-preview", open ? "open" : "")
            backdrop.setAttribute("data-panel-preview", open ? "open" : "")
          }
          panel.style.removeProperty("transition")
          panel.style.removeProperty("transform")
          backdrop.style.removeProperty("transition")
          backdrop.style.removeProperty("opacity")
        },
        previewSettle
          ? () => {
              if (settlingPreview !== previewSettle) return
              settlingPreview = undefined
              previewCloseWatcher?.destroy()
              previewCloseWatcher = undefined
              // 先完成视觉过渡，再打开 Drawer 并交给它接管焦点。
              if (open) flushSync(() => setOpen(true))
              panel.removeAttribute("data-panel-preview")
              backdrop.removeAttribute("data-panel-preview")
            }
          : undefined
      )
    }
    // Drawer 接管前，遮罩和关闭请求由这次手势处理。
    function cancelPreview() {
      if (drag?.preview) finish(false)
      else settlingPreview?.cancel()
    }
    function handleEnd(event: TouchEvent) {
      ignoredViewport?.removeAttribute(swipeIgnore)
      ignoredViewport = null
      if (!drag) {
        start = undefined
        return
      }
      const sample = drag.samples.find(
        ({ time }) => time >= event.timeStamp - velocityWindow
      )
      const x = event.changedTouches[0]?.clientX ?? drag.samples.at(-1)!.x
      const velocity =
        event.type === "touchend" && sample
          ? ((x - sample.x) * drag.direction) /
            Math.max(1, event.timeStamp - sample.time)
          : 0
      finish(
        event.type === "touchcancel"
          ? drag.wasOpen
          : shouldOpenConversationPanel(
              drag.distance,
              drag.width,
              velocity,
              drag.wasOpen,
              drag.initial
            ),
        true,
        velocity
      )
    }
    const controller = new AbortController()
    const listeners = { capture: true, signal: controller.signal }
    window.addEventListener("touchstart", handleStart, {
      ...listeners,
      passive: true,
    })
    window.addEventListener("touchmove", handleMove, {
      ...listeners,
      passive: false,
    })
    window.addEventListener("touchend", handleEnd, listeners)
    window.addEventListener("touchcancel", handleEnd, listeners)
    window.addEventListener(
      "click",
      (event) => {
        const preview = drag?.preview ? drag : settlingPreview
        if (!preview || event.target !== preview.backdrop) return
        event.preventDefault()
        event.stopPropagation()
        const { left, right } = preview.panel.getBoundingClientRect()
        if (event.clientX < left || event.clientX >= right) cancelPreview()
      },
      listeners
    )
    window.addEventListener(
      "keydown",
      (event) => {
        if (event.key !== "Escape" || !(drag?.preview || settlingPreview))
          return
        event.preventDefault()
        event.stopPropagation()
        cancelPreview()
      },
      listeners
    )
    window.addEventListener("popstate", cancelPreview, listeners)
    return () => {
      controller.abort()
      ignoredViewport?.removeAttribute(swipeIgnore)
      finish(false, false)
      if (settlingPreview) {
        settlingPreview.panel.removeAttribute("data-panel-preview")
        settlingPreview.backdrop.removeAttribute("data-panel-preview")
        settlingPreview = undefined
      }
      previewCloseWatcher?.destroy()
    }
  }, [enabled, reading, setDetailsOpen, setOpenMobile])
}
