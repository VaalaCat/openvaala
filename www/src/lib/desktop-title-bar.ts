export interface DesktopTitleBar {
  height: number
  insetLeft: number
  insetRight: number
}

interface MyGoRuntime {
  on(name: string, listener: () => void): void
}

// 将嵌入式 WebView 的标题栏尺寸应用到页面根元素。
export function applyDesktopTitleBar(titleBar: DesktopTitleBar) {
  const root = globalThis.document?.documentElement
  if (!root) return

  // 1. 更新高度、左右占位和拖动区开关。
  root.style.setProperty("--mygo-titlebar-height", `${titleBar.height}px`)
  root.style.setProperty(
    "--mygo-titlebar-inset-left",
    `${titleBar.insetLeft}px`
  )
  root.style.setProperty(
    "--mygo-titlebar-inset-right",
    `${titleBar.insetRight}px`
  )
  root.toggleAttribute("data-desktop-title-bar", titleBar.height > 0)
}

// 读取独立窗口的标题栏高度，随 MyGo 通知更新拖动区开关。
export function watchDesktopTitleBar() {
  const root = document.documentElement
  const updateVisibility = () => {
    const height = getComputedStyle(root).getPropertyValue(
      "--mygo-titlebar-height"
    )
    root.toggleAttribute("data-desktop-title-bar", parseFloat(height) > 0)
  }
  // 1. 读取文档开始时已有的尺寸；之后 MyGo 先更新样式表，再通知页面。
  updateVisibility()
  const runtime = (window as unknown as { mygo?: MyGoRuntime }).mygo
  runtime?.on?.("mygo:title-bar", updateVisibility)
}
