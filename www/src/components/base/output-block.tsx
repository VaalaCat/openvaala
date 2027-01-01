import {
  useContext,
  useLayoutEffect,
  useRef,
  useState,
  type CSSProperties,
  type ReactNode,
} from "react"
import { useTranslation } from "react-i18next"
import { CopyButton } from "@/components/base/copy-button"
import { useKeptViewState } from "@/components/base/kept-view-state"
import { Button } from "@/components/ui/button"
import {
  InlineOutputContext,
  OutputInScrollViewContext,
} from "@/lib/output-scroll"

// 输出外框：工具栏固定在内容上方，正文共用一个滚动区，纵向溢出时可展开高度。
export function OutputBlock({
  copyValue,
  copyLabel,
  children,
  toolbar,
  maxHeight = 320,
  heightMode = "expandable",
  heightToggleLabels,
  followOutput = false,
  viewStateKey,
}: {
  copyValue: string
  copyLabel?: string
  children: ReactNode
  toolbar?: ReactNode
  maxHeight?: CSSProperties["maxHeight"]
  // host 模式保留宿主限高，不提供解除限高的操作。
  heightMode?: "expandable" | "host"
  heightToggleLabels?: { expand: string; collapse: string }
  followOutput?: boolean
  // 给出时，展开选择保存在消息区里，重新挂载后保留
  viewStateKey?: string
}) {
  const { t } = useTranslation()
  const inScrollView = useContext(OutputInScrollViewContext)
  const inline = useContext(InlineOutputContext)
  const [isExpanded, setIsExpanded] = useKeptViewState(viewStateKey, false)
  const [hasVerticalOverflow, setHasVerticalOverflow] = useState(false)
  const viewportRef = useRef<HTMLDivElement>(null)
  const contentRef = useRef<HTMLDivElement>(null)
  const measuredScrollSizeRef = useRef<
    | {
        scrollHeight: number
        clientHeight: number
      }
    | undefined
  >(undefined)
  const collapsedHeightRef = useRef(320)

  // 1. 测量正文高度；命令输出只在原先贴底时跟随新内容。
  useLayoutEffect(() => {
    if (inScrollView || inline) return
    const viewport = viewportRef.current!
    const content = contentRef.current!
    function measure() {
      if (viewport.clientHeight === 0) return
      const measuredScrollSize = measuredScrollSizeRef.current
      const wasAtBottom =
        measuredScrollSize === undefined ||
        measuredScrollSize.scrollHeight -
          measuredScrollSize.clientHeight -
          viewport.scrollTop <=
          2
      if (!isExpanded || heightMode === "host") {
        collapsedHeightRef.current = viewport.clientHeight
        setHasVerticalOverflow(viewport.scrollHeight > viewport.clientHeight)
      } else {
        setHasVerticalOverflow(
          content.offsetHeight > collapsedHeightRef.current
        )
      }
      measuredScrollSizeRef.current = {
        scrollHeight: viewport.scrollHeight,
        clientHeight: viewport.clientHeight,
      }
      if (followOutput && wasAtBottom)
        viewport.scrollTop = viewport.scrollHeight
    }
    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(viewport)
    observer.observe(content)
    return () => observer.disconnect()
  }, [isExpanded, heightMode, maxHeight, followOutput, inScrollView, inline])

  if (inline)
    return (
      <div className="inline-tool-output">
        <div className="min-w-0 overflow-x-auto">{children}</div>
        {inline === "result" && (toolbar || copyValue) && (
          <div className="inline-tool-actions">
            {toolbar}
            {copyValue && (
              <CopyButton
                value={copyValue}
                label={copyLabel}
                className="color-muted"
              />
            )}
          </div>
        )}
      </div>
    )

  // 2. 工具栏与滚动区分别排版，展开不改变正文组件身份。
  return (
    <div
      data-output-block
      className="flex min-h-0 min-w-0 flex-col border bg-background"
    >
      <div className="flex shrink-0 items-center justify-end gap-2 border-b px-2 py-1 text-ui">
        {toolbar && <div className="mr-auto min-w-0">{toolbar}</div>}
        {!inScrollView &&
          heightMode === "expandable" &&
          (hasVerticalOverflow || isExpanded) && (
            <Button
              className="text-ui"
              variant="ghost"
              size="sm"
              aria-expanded={isExpanded}
              onClick={() => setIsExpanded(!isExpanded)}
            >
              {isExpanded
                ? (heightToggleLabels?.collapse ?? t("outputBlock.collapse"))
                : (heightToggleLabels?.expand ?? t("outputBlock.expand"))}
            </Button>
          )}
        <CopyButton
          value={copyValue}
          label={copyLabel}
          className="color-muted"
        />
      </div>
      <div
        ref={viewportRef}
        data-output-scroll
        data-scroll-density="compact"
        className={
          inScrollView ? "min-h-0 overflow-x-auto" : "min-h-0 overflow-auto"
        }
        style={{
          maxHeight:
            inScrollView || (isExpanded && heightMode !== "host")
              ? undefined
              : maxHeight,
        }}
      >
        <div ref={contentRef} className="w-max min-w-full">
          {children}
        </div>
      </div>
    </div>
  )
}
