// MyGo 桌面壳隐藏系统标题栏时（macOS 本机页面），在文档开始时就把标题栏高度写进 --mygo-titlebar-height，
// 之后全屏等变化再推送 mygo:title-bar 事件；高度大于 0 表示红绿灯可见。
// 页面据此在根元素上打 data-desktop-title-bar，顶栏才启用窗口拖动；浏览器、PWA 和系统标题栏窗口没有这个变量。
interface MyGoRuntime {
  on(name: string, listener: (titleBar: { height: number }) => void): void
}

export function watchDesktopTitleBar() {
  const root = document.documentElement
  const setVisible = (height: number) =>
    root.toggleAttribute("data-desktop-title-bar", height > 0)
  // 文档开始时的事件早于本模块订阅，所以先读一次当前值
  setVisible(
    parseFloat(
      getComputedStyle(root).getPropertyValue("--mygo-titlebar-height")
    )
  )
  const runtime = (window as unknown as { mygo?: MyGoRuntime }).mygo
  runtime?.on?.("mygo:title-bar", ({ height }) => setVisible(height))
}
