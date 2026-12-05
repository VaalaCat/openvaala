import { useLayoutEffect, useRef, useState } from "react"
import { truncateWorkPath } from "@/lib/work-location"

// 按可用宽度从左侧整段省略路径，保留原路径供读屏使用。
export function SidebarWorkPath({
  path,
  projectParent,
}: {
  path: string
  projectParent?: boolean
}) {
  const container = useRef<HTMLSpanElement>(null)
  const [display, setDisplay] = useState(path)
  useLayoutEffect(() => {
    const element = container.current!
    const context = document.createElement("canvas").getContext("2d")!
    const update = () => {
      const width = element.getBoundingClientRect().width
      const style = getComputedStyle(element)
      context.font = `${style.fontWeight} ${style.fontSize} ${style.fontFamily}`
      setDisplay(
        truncateWorkPath(
          path,
          (text) => context.measureText(text).width <= width
        )
      )
    }
    update()
    const observer = new ResizeObserver(update)
    observer.observe(element)
    document.fonts.addEventListener("loadingdone", update)
    return () => {
      document.fonts.removeEventListener("loadingdone", update)
      observer.disconnect()
    }
  }, [path])

  return (
    <span
      ref={container}
      data-project-parent={projectParent ? "" : undefined}
      className="relative min-w-0 overflow-hidden whitespace-nowrap"
    >
      <span className="invisible block" aria-hidden>
        {path}
      </span>
      <bdi dir="ltr" aria-hidden className="absolute inset-0">
        {display}
      </bdi>
      <span className="sr-only">{path}</span>
    </span>
  )
}
