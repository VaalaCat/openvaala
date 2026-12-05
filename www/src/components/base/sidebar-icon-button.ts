import type { PointerEvent } from "react"

function clearTouchPress(event: PointerEvent<HTMLButtonElement>) {
  event.currentTarget.removeAttribute("data-touch-pressed")
}

// 触屏按住时立即显示底色；抬起、开始滚动或失去捕获时撤掉。
export const sidebarIconButtonProps = {
  className: "sidebar-icon-button",
  onPointerDown(event: PointerEvent<HTMLButtonElement>) {
    if (event.pointerType !== "mouse" && event.isPrimary) {
      event.currentTarget.setAttribute("data-touch-pressed", "")
    }
  },
  onPointerUp: clearTouchPress,
  onPointerCancel: clearTouchPress,
  onLostPointerCapture: clearTouchPress,
}
