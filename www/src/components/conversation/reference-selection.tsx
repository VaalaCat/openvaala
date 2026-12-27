import { defaultComponents } from "streamdown"
import { createPortal } from "react-dom"
import { ReferenceComment } from "./reference-comment"
import { MessageSquarePlus, Quote } from "lucide-react"
import {
  useState,
  useEffect,
  useEffectEvent,
  useLayoutEffect,
  useRef,
  type ReactNode,
} from "react"
import { EditorView } from "@codemirror/view"
import { useTranslation } from "react-i18next"
import type { ReferenceContent } from "@/lib/api/protocol.gen"
import type { TabWorkspace } from "@/lib/workspace/tab-workspace"
import {
  ContextMenu,
  ContextMenuTrigger,
  ContextMenuContent,
  ContextMenuGroup,
  ContextMenuItem,
} from "@/components/ui/context-menu"
import { getIsMobile } from "@/hooks/use-mobile"
import { Button } from "@/components/ui/button"

type SelectionPoint = { x: number; y: number; touch?: boolean }
type SelectionOffer = {
  refs: ReferenceContent[]
  point: SelectionPoint
  bounds: HTMLElement
  ranges: Range[]
}

export function ReferenceSelection({
  workspace,
  read,
  editor = false,
  children,
}: {
  workspace: TabWorkspace | undefined
  read: (selection: Selection, target: HTMLElement) => ReferenceContent[]
  editor?: boolean
  children: ReactNode
}) {
  const { t } = useTranslation()
  const root = useRef<HTMLDivElement>(null),
    panel = useRef<HTMLDivElement>(null),
    button = useRef<HTMLButtonElement>(null)
  const [menu, setMenu] = useState<SelectionOffer>()
  const [offer, setOffer] = useState<
    SelectionOffer & { mode?: "popover" | "dock" }
  >()
  const [touchEnd, setTouchEnd] = useState<SelectionPoint>()
  const editing = !!offer?.mode
  const docked = offer?.mode === "dock"
  const footer =
    docked && !editor
      ? offer.bounds
          .closest("[data-conversation-pane]")
          ?.querySelector<HTMLElement>("[data-message-footer]")
      : null
  const action = t(
    editor ? "reference.commentSelection" : "reference.quoteSelection"
  )

  useEffect(() => {
    if (!offer) return
    if (editing && CSS.highlights)
      CSS.highlights.set("reference-selection", new Highlight(...offer.ranges))
    const close = () => setOffer(undefined)
    const outside = (e: Event) => {
      if (!panel.current?.contains(e.target as Node)) close()
    }
    const key = (e: KeyboardEvent) => {
      if (e.key === "Escape" && !e.isComposing) {
        close()
        e.preventDefault()
      } else if (
        !editing &&
        e.key === "Tab" &&
        document.activeElement !== button.current
      ) {
        e.preventDefault()
        button.current?.focus()
      }
    }
    document.addEventListener("pointerdown", outside, true)
    document.addEventListener("keydown", key)
    if (!editing) window.addEventListener("scroll", outside, true)
    return () => {
      if (editing) CSS.highlights?.delete("reference-selection")
      document.removeEventListener("pointerdown", outside, true)
      document.removeEventListener("keydown", key)
      window.removeEventListener("scroll", outside, true)
    }
  }, [offer, editing])

  function snapshot(
    target: HTMLElement,
    point?: SelectionPoint
  ): SelectionOffer | undefined {
    const selection = window.getSelection()
    if (
      !workspace ||
      !selection?.rangeCount ||
      !root.current?.contains(selection.anchorNode) ||
      !root.current.contains(selection.focusNode)
    )
      return
    const refs = read(selection, target)
    if (!refs.length) return
    const selected = selection.getRangeAt(0)
    const view = editor ? EditorView.findFromDOM(target) : null
    // 浏览器只显示主选区；编辑器还可能有其他不连续的选区。
    const ranges = view
      ? view.state.selection.ranges
          .filter((r) => !r.empty)
          .map((r) => {
            const start = view.domAtPos(r.from),
              end = view.domAtPos(r.to)
            const range = document.createRange()
            range.setStart(start.node, start.offset)
            range.setEnd(end.node, end.offset)
            return range
          })
      : [selected.cloneRange()]
    if (point) {
      const rect = selected.getBoundingClientRect()
      point = {
        ...point,
        x: Math.max(rect.left, Math.min(point.x, rect.right)),
        y: Math.max(rect.top, Math.min(point.y, rect.bottom)),
      }
    } else {
      const caret = document.createRange()
      caret.setStart(selection.focusNode!, selection.focusOffset)
      caret.collapse(true)
      const rect =
        view?.coordsAtPos(view.state.selection.main.head) ??
        caret.getBoundingClientRect()
      point = { x: rect.left, y: rect.bottom }
    }
    return {
      refs,
      point,
      ranges,
      bounds: view?.scrollDOM ?? root.current.parentElement!,
    }
  }
  // 系统选区手柄可能只通知范围变化，不把 touchend 交给网页。
  const onSelectionChange = useEffectEvent(() => {
    if (editing) return
    const node = window.getSelection()?.focusNode
    if (
      node &&
      root.current?.contains(node) &&
      !panel.current?.contains(node)
    ) {
      const target =
        node.nodeType === Node.ELEMENT_NODE
          ? (node as HTMLElement)
          : node.parentElement
      if (target) setOffer(snapshot(target, touchEnd))
    } else {
      setOffer(undefined)
      setTouchEnd(undefined)
    }
  })
  useEffect(() => {
    if (!touchEnd && !window.matchMedia("(any-pointer: coarse)").matches) return
    let frame = 0
    const update = () => {
      cancelAnimationFrame(frame)
      frame = requestAnimationFrame(() => onSelectionChange())
    }
    document.addEventListener("selectionchange", update)
    return () => {
      cancelAnimationFrame(frame)
      document.removeEventListener("selectionchange", update)
    }
  }, [touchEnd])
  function show(target: HTMLElement, point?: SelectionPoint) {
    if (panel.current?.contains(target)) return
    requestAnimationFrame(() => setOffer(snapshot(target, point)))
  }
  function edit(selection: SelectionOffer) {
    setTouchEnd(undefined)
    const anchor = button.current?.getBoundingClientRect()
    setOffer({
      ...selection,
      point: anchor ? { x: anchor.left, y: anchor.top } : selection.point,
      mode:
        getIsMobile() || window.matchMedia("(pointer: coarse)").matches
          ? "dock"
          : "popover",
    })
  }
  function confirm(comment: string) {
    if (!offer) return
    workspace?.addReferences(offer.refs.map((ref) => ({ ...ref, comment })))
    setOffer(undefined)
  }
  // 浮动入口留在正文可见区域内；底部评论栏跟随软键盘收起后的可见视口。
  useLayoutEffect(() => {
    const el = panel.current
    if (!offer || !el || footer) return
    // 应用主区域已按可见视口或独立窗口的键盘覆盖区收缩。
    const main = docked ? offer.bounds.closest("main") : null
    const scroller = editor
      ? offer.bounds
      : offer.bounds.closest('[data-slot="message-scroller"]')
    const vv = window.visualViewport
    const place = () => {
      const bounds = offer.bounds.getBoundingClientRect()
      const left = vv?.offsetLeft ?? 0,
        top = vv?.offsetTop ?? 0
      const right = left + (vv?.width ?? window.innerWidth),
        bottom = top + (vv?.height ?? window.innerHeight)
      const start = Math.max(left, bounds.left) + (editor ? 12 : 0),
        end = Math.min(right, bounds.right) - (editor ? 12 : 0)
      el.style.maxWidth = Math.max(0, end - start) + "px"
      if (docked) {
        el.style.left = start + "px"
        el.style.width = el.style.maxWidth
        el.style.top = "auto"
        const dockBottom = Math.min(
          bottom,
          main?.getBoundingClientRect().bottom ?? bottom
        )
        el.style.bottom = `${window.innerHeight - dockBottom}px`
        return
      }
      el.style.width = ""
      el.style.bottom = ""
      const clip = scroller?.getBoundingClientRect()
      const yMin = Math.max(top, clip?.top ?? top) + 4
      const yMax = Math.min(bottom, clip?.bottom ?? bottom) - 4
      const { width, height } = el.getBoundingClientRect()
      const { x, y, touch } = offer.point
      const gap = touch ? 24 : 8
      // 选区所在段落或列表项决定文字起点，面板只在可用空间内向外留白。
      if (editing && !editor) {
        const range = offer.ranges[0]
        const node = range?.startContainer
        const paragraph = (
          node instanceof Element ? node : node?.parentElement
        )?.closest("p, li, pre, blockquote, h1, h2, h3, h4, h5, h6")
        const selected = range?.getBoundingClientRect()
        const textStart = paragraph?.getBoundingClientRect().left ?? bounds.left
        const inputLeft = el
          .querySelector("textarea")
          ?.getBoundingClientRect().left
        const inset =
          inputLeft === undefined
            ? 0
            : inputLeft - el.getBoundingClientRect().left
        const safeStart = getIsMobile()
          ? Math.max(left, clip?.left ?? left)
          : left + gap
        const panelStart =
          textStart - inset >= safeStart ? textStart - inset : textStart
        const above = (selected?.top ?? y) - gap - height
        const below = (selected?.bottom ?? y) + gap
        const topEdge = above >= top + gap ? above : below
        el.style.left =
          Math.max(safeStart, Math.min(panelStart, end - width)) + "px"
        el.style.top =
          Math.max(top + gap, Math.min(topEdge, bottom - gap - height)) + "px"
        return
      }
      const leftEdge = editing
        ? x
        : x + 8 + width <= end
          ? x + 8
          : x - 8 - width
      const topEdge = editing
        ? y
        : y + gap + height <= yMax
          ? y + gap
          : y - gap - height
      el.style.left = Math.max(start, Math.min(leftEdge, end - width)) + "px"
      el.style.top = Math.max(yMin, Math.min(topEdge, yMax - height)) + "px"
    }
    let frame = 0
    const update = () => {
      cancelAnimationFrame(frame)
      frame = requestAnimationFrame(place)
    }
    place()
    const observer = new ResizeObserver(update)
    observer.observe(el)
    observer.observe(offer.bounds)
    if (main) observer.observe(main)
    window.addEventListener("scroll", update, true)
    vv?.addEventListener("scroll", update)
    vv?.addEventListener("resize", update)
    return () => {
      observer.disconnect()
      cancelAnimationFrame(frame)
      window.removeEventListener("scroll", update, true)
      vv?.removeEventListener("scroll", update)
      vv?.removeEventListener("resize", update)
    }
  }, [offer, editor, editing, docked, footer])
  const source = (
    <div
      ref={root}
      className="contents"
      onTouchStart={(e) => {
        if (!panel.current?.contains(e.target as Node)) {
          setTouchEnd(undefined)
        }
      }}
      onTouchEnd={(e) => {
        if (panel.current?.contains(e.target as Node)) return
        const t = e.changedTouches[0]
        if (!t) return
        const point = { x: t.clientX, y: t.clientY, touch: true }
        setTouchEnd(point)
        show(e.target as HTMLElement, point)
      }}
      onPointerUp={(e) => {
        if (
          e.button === 0 &&
          e.pointerType !== "touch" &&
          !panel.current?.contains(e.target as Node)
        ) {
          setTouchEnd(undefined)
          show(e.target as HTMLElement, { x: e.clientX, y: e.clientY })
        }
      }}
      onKeyUp={(e) => {
        if (!["Tab", "Escape", "Enter"].includes(e.key)) {
          setTouchEnd(undefined)
          show(e.target as HTMLElement)
        }
      }}
    >
      {children}
      {offer &&
        createPortal(
          <div
            ref={panel}
            data-docked={docked ? "" : undefined}
            className={`group/reference ${footer ? "w-full" : "fixed z-50"} data-docked:border data-docked:border-input data-docked:bg-background`}
          >
            {editing && (
              <div className="hidden min-w-0 px-2 py-1 group-data-docked/reference:block">
                <defaultComponents.blockquote className="my-0 truncate">
                  <span
                    className={editor ? "text-code not-italic" : "text-caption"}
                  >
                    {offer.refs.map((ref) => ref.excerpt).join(" ")}
                  </span>
                </defaultComponents.blockquote>
              </div>
            )}
            {editing ? (
              <ReferenceComment
                className="w-72 max-w-full shadow-sm group-data-docked/reference:w-full group-data-docked/reference:border-0 group-data-docked/reference:border-t group-data-docked/reference:bg-transparent group-data-docked/reference:shadow-none"
                onConfirm={confirm}
              />
            ) : (
              <Button
                ref={button}
                variant="outline"
                size="sm"
                className="h-8 w-auto min-w-0 gap-1 rounded-none bg-popover px-2 text-ui shadow-sm"
                onPointerDown={(e) => e.preventDefault()}
                onClick={() => edit(offer)}
              >
                {editor ? (
                  <MessageSquarePlus aria-hidden />
                ) : (
                  <Quote aria-hidden />
                )}
                {action}
              </Button>
            )}
          </div>,
          footer ?? document.body
        )}
    </div>
  )
  return editor && !window.matchMedia("(pointer: coarse)").matches ? (
    <ContextMenu>
      <ContextMenuTrigger
        className="contents select-text"
        onContextMenuCapture={(e) => {
          // 1. 没有选区的链接交给链接自己的右键菜单。
          if (
            e.target instanceof Element &&
            e.target.closest("a") &&
            !window.getSelection()?.toString()
          )
            return
          const selected = snapshot(e.target as HTMLElement)
          setMenu(selected)
          setOffer(undefined)
          if (!selected) e.stopPropagation()
        }}
      >
        {source}
      </ContextMenuTrigger>
      <ContextMenuContent finalFocus={false}>
        <ContextMenuGroup>
          <ContextMenuItem
            disabled={!menu}
            onClick={() => {
              if (menu) edit(menu)
            }}
          >
            {action}
          </ContextMenuItem>
        </ContextMenuGroup>
      </ContextMenuContent>
    </ContextMenu>
  ) : (
    source
  )
}
