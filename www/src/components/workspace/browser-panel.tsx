import { AnimatePresence, motion } from "motion/react"
import {
  $browserStream,
  browserFrameRates,
  browserQualities,
} from "@/lib/appearance/preferences"
import {
  useEffect,
  useEffectEvent,
  useLayoutEffect,
  useRef,
  useState,
} from "react"
import { useStore } from "@nanostores/react"
import { useQuery } from "@tanstack/react-query"
import { useTranslation } from "react-i18next"
import {
  ScanSearchIcon,
  ChevronLeftIcon,
  ChevronRightIcon,
  CheckIcon,
  RotateCwIcon,
  GlobeIcon,
  KeyboardIcon,
  EyeIcon,
  MonitorIcon,
  MoreHorizontalIcon,
  Settings2Icon,
  TerminalIcon,
  CircleAlertIcon,
  PowerIcon,
  PlusIcon,
  XIcon,
  RefreshCwIcon,
  SmartphoneIcon,
  MonitorSmartphoneIcon,
} from "lucide-react"
import {
  ReferenceActions,
  ReferenceComment,
} from "@/components/conversation/reference-comment"
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip"
import { cn, parseURL } from "@/lib/utils"
import type { BrowserRect, ImageContent } from "@/lib/api/protocol.gen"
import {
  getBrowserElementTitle,
  getBrowserLogLocation,
  normalizeBrowserURL,
} from "@/lib/workspace/browser-session"
import { useServerConnection } from "@/components/server-connection-provider"
import { ConfigurationChangeDialog } from "@/components/base/configuration-change-dialog"
import { RequestError } from "@/components/base/request-error"
import { LatticeLoader } from "@/components/base/lattice-loader"
import { Button } from "@/components/ui/button"
import {
  InputGroup,
  InputGroupAddon,
  InputGroupButton,
  InputGroupInput,
} from "@/components/ui/input-group"
import { Input } from "@/components/ui/input"
import { Empty, EmptyDescription } from "@/components/ui/empty"
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubTrigger,
  DropdownMenuSubContent,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { Dialog, DialogContent, DialogTitle } from "@/components/ui/dialog"
import { useIsMobile } from "@/hooks/use-mobile"
import { isExecutorAvailable } from "@/hooks/use-work-location"
import { conversationOptions } from "@/lib/query/conversation"
import { executorListOptions } from "@/lib/query/executor"
import { notifyFailure } from "@/lib/notify"
import type { TabWorkspace } from "@/lib/workspace/tab-workspace"
import type { TabWorkspaceTab } from "@/lib/workspace/types"
import { ToolbarButton } from "@/components/workspace/remote-desktop-panel"
import type {
  BrowserFrame,
  BrowserSession,
  BrowserFrameViewport,
  BrowserSelection,
  BrowserViewport,
} from "@/lib/workspace/browser-session"

// 地址栏内的图标沿用浅灰底，悬停和展开时使用次要前景色。
const addressActionClass =
  "rounded-none color-muted hover:text-current aria-expanded:text-current hover:bg-sidebar-accent aria-expanded:bg-sidebar-accent"

// 在所在分栏或手机抽屉打开本对话的默认浏览器。
export function BrowserEntry({
  workspace,
  executorID,
  tabSetID,
  retry,
  onOpened,
}: {
  workspace: TabWorkspace
  executorID?: string
  tabSetID?: string
  retry?: () => void
  onOpened?: () => void
}) {
  // 1. 使用与执行器环境一致的对话尾号，列表由首次显示的面板查询。
  const { t } = useTranslation()
  const open = () => {
    if (!executorID) return retry?.()
    workspace.openBrowser(
      executorID,
      workspace.getDefaultBrowserSessionName(),
      tabSetID
    )
    onOpened?.()
  }
  // 2. 两处入口沿用各自的操作控件。
  return onOpened ? (
    <Button
      variant="outline"
      className="flex-1 text-ui"
      disabled={!executorID && !retry}
      onClick={open}
    >
      <GlobeIcon data-icon="inline-start" />
      {t("workspace.browser.title")}
    </Button>
  ) : (
    <DropdownMenuItem disabled={!executorID && !retry} onClick={open}>
      <GlobeIcon />
      {t("workspace.browser.title")}
    </DropdownMenuItem>
  )
}

// 显示画质和帧率档位，帧率对本接入立即生效。
function BrowserStreamMenu({ session }: { session: BrowserSession }) {
  // 1. 渲染工具栏串流菜单。
  const { t } = useTranslation()
  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        render={
          <Button
            type="button"
            variant="ghost"
            size="icon"
            className="w-7 rounded-none hover:text-current aria-expanded:text-current"
            aria-label={t("workspace.browser.streamSettings")}
            title={t("workspace.browser.streamSettings")}
          >
            <Settings2Icon />
          </Button>
        }
      />
      <DropdownMenuContent align="end" className="w-56 rounded-none">
        <BrowserStreamItems session={session} />
      </DropdownMenuContent>
    </DropdownMenu>
  )
}

// 串流档位菜单共用于常规工具栏和窄面板的更多菜单。
function BrowserStreamItems({ session }: { session: BrowserSession }) {
  // 1. 读取本机保存的档位与译文。
  const { t } = useTranslation()
  const stream = useStore($browserStream)
  const labels = [
    t("workspace.browser.qualityLow"),
    t("workspace.browser.qualityStandard"),
    t("workspace.browser.qualityHigh"),
  ]
  // 2. 将画质与帧率分组，标明选中档位。
  return (
    <>
      <DropdownMenuGroup>
        <DropdownMenuLabel className="flex items-baseline gap-2">
          {t("workspace.browser.frameRate")}
          <span className="text-caption color-muted">
            {t("workspace.browser.frameRateImmediate")}
          </span>
        </DropdownMenuLabel>
        {browserFrameRates.map((fps) => (
          <DropdownMenuItem
            key={fps}
            className="justify-between"
            onClick={() => session.setFrameRate(fps)}
          >
            {fps} FPS{fps === stream.max_fps && <CheckIcon />}
          </DropdownMenuItem>
        ))}
      </DropdownMenuGroup>
      <DropdownMenuSeparator />
      <DropdownMenuGroup>
        <DropdownMenuLabel className="flex items-baseline gap-2">
          {t("workspace.browser.quality")}
          <span className="text-caption color-muted">
            {t("workspace.browser.qualityNextLaunch")}
          </span>
        </DropdownMenuLabel>
        {browserQualities.map((quality, i) => (
          <DropdownMenuItem
            key={quality}
            className="justify-between"
            onClick={() => $browserStream.set({ ...stream, quality })}
          >
            {labels[i]}
            {quality === stream.quality && <CheckIcon />}
          </DropdownMenuItem>
        ))}
      </DropdownMenuGroup>
    </>
  )
}

// 控制台入口只在报错数量变化时重绘。
function BrowserConsoleButton({
  session,
  open,
  toggle,
}: {
  session: BrowserSession
  open: boolean
  toggle: () => void
}) {
  // 1. 读取面板报错数量并显示在入口旁。
  const { t } = useTranslation()
  const count = useStore(session.$logErrorCount)
  return (
    <Tooltip>
      <TooltipTrigger
        delay={600}
        render={
          <Button
            type="button"
            variant="ghost"
            className="shrink-0 gap-1 rounded-none px-1 hover:text-current aria-expanded:text-current"
            aria-label={t("workspace.browser.console")}
            aria-expanded={open}
            onClick={toggle}
          >
            <TerminalIcon />
            {count > 0 && (
              <span className="text-caption color-destructive tabular-nums">
                {count}
              </span>
            )}
          </Button>
        }
      />
      <TooltipContent className="text-caption">
        {t(
          open
            ? "workspace.browser.closeConsole"
            : "workspace.browser.openConsole"
        )}
      </TooltipContent>
    </Tooltip>
  )
}

// 在画面下方展示面板日志，附入时只写根草稿。
function BrowserConsole({
  session,
  workspace,
  close,
}: {
  session: BrowserSession
  workspace: TabWorkspace
  close: () => void
}) {
  // 1. 筛掉无效页面来源，至少附入一条才收起抽屉。
  const { t } = useTranslation()
  const logs = useStore(session.$logs)
  const errors = logs.filter((log) => log.isError)
  const add = (entries: typeof logs) => {
    const refs = entries
      .map(({ reference }) => reference)
      .filter(({ source }) => {
        const url = parseURL(source.uri ?? "")
        return url?.protocol === "http:" || url?.protocol === "https:"
      })
    if (refs.length && workspace.addReferences(refs, undefined, "root")) close()
  }
  // 2. 单独滚动日志列表，不拦截画面输入。
  return (
    <section
      aria-label={t("workspace.browser.console")}
      className="flex max-h-[50%] min-h-0 shrink-0 flex-col border-t bg-background"
    >
      <header className="flex shrink-0 items-center gap-1 border-b px-3">
        <h2 className="min-w-0 flex-1 truncate text-section">
          {t("workspace.browser.console")}
        </h2>
        <Button
          variant="ghost"
          className="shrink-0 rounded-none"
          disabled={!errors.length}
          onClick={() => add(errors)}
        >
          {t("workspace.browser.addErrors")}
        </Button>
        <Button
          type="button"
          variant="ghost"
          size="icon"
          className="rounded-none"
          aria-label={t("workspace.browser.closeConsole")}
          onClick={close}
        >
          <XIcon />
        </Button>
      </header>
      <div className="min-h-0 divide-y overflow-auto px-3">
        {!logs.length && (
          <p className="py-2 text-caption color-muted">
            {t("workspace.browser.noLogs")}
          </p>
        )}
        {logs.map((log, index) => {
          const location = getBrowserLogLocation(log.reference.source)
          return (
            <div
              key={index}
              className="grid grid-cols-[1rem_minmax(0,1fr)_auto] items-start gap-2 py-2"
            >
              <span aria-hidden className="mt-1 size-4 color-destructive">
                {log.isError && <CircleAlertIcon className="size-4" />}
              </span>
              <div className="min-w-0">
                <p className="text-code wrap-anywhere whitespace-pre-wrap">
                  {log.reference.excerpt}
                </p>
                {location.label && (
                  <Tooltip>
                    <TooltipTrigger
                      delay={600}
                      render={
                        <span
                          dir="rtl"
                          className="block w-full truncate text-left text-caption color-muted"
                        />
                      }
                    >
                      <bdi dir="ltr">{location.label}</bdi>
                    </TooltipTrigger>
                    <TooltipContent className="text-caption wrap-anywhere">
                      {location.full}
                    </TooltipContent>
                  </Tooltip>
                )}
              </div>
              <Button
                variant="ghost"
                className="rounded-none"
                onClick={() => add([log])}
              >
                {t("workspace.browser.addLog")}
              </Button>
            </div>
          )
        })}
      </div>
    </section>
  )
}

// 把本地修饰键组合转换为 Chrome 的位标记。
function modifiers(event: MouseEvent | KeyboardEvent) {
  // 1. 按 Alt、Ctrl、Meta、Shift 排列。
  return (
    Number(event.altKey) +
    2 * Number(event.ctrlKey) +
    4 * Number(event.metaKey) +
    8 * Number(event.shiftKey)
  )
}

// 订阅画面并把画布上的操作映射到浏览器设备坐标。
function useBrowserCanvas(session: BrowserSession) {
  const { t } = useTranslation()
  const handlePickExpired = useEffectEvent(() =>
    notifyFailure(new Error(t("workspace.browser.stale")), t)
  )
  // 1. 画布按原图像素绘制，显示时由 object-contain 等比居中。
  const canvasRef = useRef<HTMLCanvasElement>(null)
  const keyboardRef = useRef<HTMLTextAreaElement>(null)
  const [screen, setScreen] = useState<
    BrowserFrameViewport & { bounds: BrowserRect }
  >()
  useEffect(() => {
    const canvas = canvasRef.current!
    const keyboard = keyboardRef.current!
    const context = canvas.getContext("2d")!
    let decoding = false
    let frameVersion = 0
    let viewport: BrowserFrameViewport | undefined
    let pending: BrowserFrame | undefined
    const measure = () => {
      if (!viewport?.width || !viewport.height) {
        setScreen(undefined)
        return
      }
      const scale = Math.min(
        canvas.clientWidth / canvas.width,
        canvas.clientHeight / canvas.height
      )
      const width = canvas.width * scale,
        height = canvas.height * scale
      setScreen({
        ...viewport,
        bounds: {
          x: (canvas.clientWidth - width) / 2,
          y: (canvas.clientHeight - height) / 2,
          width,
          height,
        },
      })
    }
    const draw = (image: ImageBitmap, next: BrowserFrameViewport) => {
      const changed =
        canvas.width !== image.width ||
        canvas.height !== image.height ||
        viewport?.width !== next.width ||
        viewport.height !== next.height ||
        viewport.url !== next.url
      if (canvas.width !== image.width) canvas.width = image.width
      if (canvas.height !== image.height) canvas.height = image.height
      context.drawImage(image, 0, 0)
      viewport = next
      if (changed) measure()
    }
    let moveFrame: number | undefined
    let pendingMove: (() => void) | undefined
    let lastMoveAt = -Infinity
    let leftClick:
      { time: number; x: number; y: number; count: number } | undefined
    const cancelMove = () => {
      if (moveFrame !== undefined) cancelAnimationFrame(moveFrame)
      moveFrame = pendingMove = undefined
    }
    const sendPendingMove = (time: number) => {
      if (time - lastMoveAt < 16) {
        moveFrame = requestAnimationFrame(sendPendingMove)
        return
      }
      lastMoveAt = time
      pendingMove?.()
      moveFrame = pendingMove = undefined
    }
    const decodeLatestFrame = async () => {
      // 1. 取走候选，选取期间保留画布和最新候选。
      const selection = session.$selection.get()
      if (decoding || !pending || (selection && selection.phase !== "ready"))
        return
      const frame = pending
      const version = frameVersion
      pending = undefined
      decoding = true
      let bitmap: ImageBitmap | undefined
      try {
        // 2. 解码后在下一次重绘交付仍有效的画面。
        bitmap = await createImageBitmap(
          new Blob([frame.jpeg], { type: "image/jpeg" })
        )
        if (version !== frameVersion) return
        await new Promise(requestAnimationFrame)
        if (version === frameVersion) {
          const selection = session.$selection.get()
          if (selection && selection.phase !== "ready") pending ??= frame
          else draw(bitmap, frame.viewport)
        }
      } catch {
        // 3. 跳过坏图，继续处理最新候选。
      } finally {
        bitmap?.close()
        decoding = false
        void decodeLatestFrame()
      }
    }
    const stop = session.listenFrames((frame) => {
      if (!frame) {
        frameVersion++
        viewport = pending = undefined
        setScreen(undefined)
        touches.clear()
        context.clearRect(0, 0, canvas.width, canvas.height)
        cancelMove()
        return
      }
      pending = frame
      if (frame.pickExpired) handlePickExpired()
      void decodeLatestFrame()
    })
    // 2. 按实际图片矩形扣除留白，拖动出界后在边缘释放。
    const point = (event: MouseEvent, clamp = false) => {
      if (!viewport?.width || !viewport.height) return
      const { width: deviceWidth, height: deviceHeight } = viewport
      const rect = canvas.getBoundingClientRect()
      const scale = Math.min(
        rect.width / canvas.width,
        rect.height / canvas.height
      )
      if (!scale) return
      const x =
        (event.clientX - rect.left - rect.width / 2) / (canvas.width * scale) +
        0.5
      const y =
        (event.clientY - rect.top - rect.height / 2) / (canvas.height * scale) +
        0.5
      if (!clamp && (x < 0 || y < 0 || x >= 1 || y >= 1)) return
      return {
        x: Math.min(deviceWidth - 1, Math.max(0, Math.round(x * deviceWidth))),
        y: Math.min(
          deviceHeight - 1,
          Math.max(0, Math.round(y * deviceHeight))
        ),
      }
    }
    // 3. 触摸按手指组合发送，鼠标只合并连续移动。
    const touches = new Map<number, { x: number; y: number }>()
    const pointer = (event: PointerEvent) => {
      if (session.$selection.get() || session.$readOnly.get()) return
      const down = event.type === "pointerdown",
        move = event.type === "pointermove"
      const captured = canvas.hasPointerCapture(event.pointerId)
      if (!down && !captured && (!move || event.pointerType === "touch")) return
      if (
        event.pointerType === "touch" &&
        !down &&
        !touches.has(event.pointerId)
      )
        return
      const position = point(event, captured && !down)
      if (!position) return
      if (down) {
        canvas.setPointerCapture(event.pointerId)
        if (event.pointerType === "mouse") {
          event.preventDefault()
          keyboard.focus({ preventScroll: true })
        }
      }
      if (event.pointerType === "touch") {
        if (event.type === "pointercancel") touches.clear()
        else if (down || move) touches.set(event.pointerId, position)
        else touches.delete(event.pointerId)
        session.sendInput({
          type: "input_touch",
          eventType: down
            ? "touchStart"
            : move
              ? "touchMove"
              : event.type === "pointercancel"
                ? "touchCancel"
                : "touchEnd",
          touchPoints: Array.from(touches, ([id, p]) => ({ id, ...p })),
        })
        return
      }
      if (down && event.button === 0) {
        const { clientX: x, clientY: y, timeStamp: time } = event
        const consecutive =
          leftClick &&
          time - leftClick.time <= 400 &&
          Math.hypot(x - leftClick.x, y - leftClick.y) <= 5
        leftClick = {
          time,
          x,
          y,
          count: consecutive ? (leftClick!.count % 3) + 1 : 1,
        }
      }
      const mouse = (e: PointerEvent) => {
        const coords = point(e, captured)
        if (coords)
          session.sendInput({
            type: "input_mouse",
            eventType: down
              ? "mousePressed"
              : move
                ? "mouseMoved"
                : "mouseReleased",
            ...coords,
            button:
              ["left", "middle", "right", "back", "forward"][e.button] ??
              "none",
            buttons: e.buttons,
            clickCount: move ? 0 : e.button === 0 ? (leftClick?.count ?? 1) : 1,
            modifiers: modifiers(e),
          })
      }
      if (move) {
        pendingMove = () => mouse(event)
        moveFrame ??= requestAnimationFrame(sendPendingMove)
      } else {
        cancelMove()
        mouse(event)
      }
    }
    const wheel = (event: WheelEvent) => {
      if (session.$readOnly.get()) return
      cancelMove()
      const coords = point(event)
      if (!coords) return
      event.preventDefault()
      session.sendInput({
        type: "input_mouse",
        eventType: "mouseWheel",
        ...coords,
        deltaX: event.deltaX,
        deltaY: event.deltaY,
        modifiers: modifiers(event),
      })
    }
    // 4. 由画布的文本框接收桌面按键，组合输入只在确定后发文本。
    let composing = false
    const key = (event: KeyboardEvent) => {
      event.stopPropagation()
      if (composing || event.isComposing || event.keyCode === 229) return
      const shortcut =
        (event.metaKey || event.ctrlKey) && !event.altKey && !event.shiftKey
      // 原生粘贴事件提供宿主剪贴板文本。
      if (shortcut && event.code === "KeyV") return
      event.preventDefault()
      const down = event.type === "keydown"
      const readClipboard =
        shortcut && (event.code === "KeyC" || event.code === "KeyX")
      session.sendInput({
        type: "input_keyboard",
        eventType: down ? (readClipboard ? "rawKeyDown" : "keyDown") : "keyUp",
        key: event.key,
        code: event.code,
        windowsVirtualKeyCode: event.keyCode,
        modifiers: modifiers(event),
        text:
          down && !event.ctrlKey && !event.metaKey
            ? event.key.length === 1
              ? event.key
              : event.key === "Enter"
                ? "\r"
                : undefined
            : undefined,
      })
      if (down && readClipboard && !event.repeat)
        session.sendInput({
          type: "input_read_clipboard",
          ...(event.code === "KeyX" && {
            cut: true,
            modifiers: modifiers(event),
          }),
        })
    }
    const events = new AbortController()
    const { signal } = events
    for (const kind of [
      "pointerdown",
      "pointerup",
      "pointermove",
      "pointercancel",
    ] as const)
      canvas.addEventListener(kind, pointer, { signal })
    canvas.addEventListener("wheel", wheel, { signal, passive: false })
    canvas.addEventListener("contextmenu", (e) => e.preventDefault(), {
      signal,
    })
    keyboard.addEventListener(
      "paste",
      (event) => {
        event.preventDefault()
        event.stopPropagation()
        const text = event.clipboardData?.getData("text/plain")
        if (text) session.sendInput({ type: "input_insert_text", text })
      },
      { signal }
    )
    keyboard.addEventListener("keydown", key, { signal })
    keyboard.addEventListener("keyup", key, { signal })
    const releaseKeys = () => session.releaseKeys()
    keyboard.addEventListener("blur", releaseKeys, { signal })
    window.addEventListener("blur", releaseKeys, { signal })
    keyboard.addEventListener(
      "compositionstart",
      () => {
        composing = true
      },
      { signal }
    )
    keyboard.addEventListener(
      "compositionend",
      (e) => {
        composing = false
        keyboard.value = ""
        if (e.data)
          session.sendInput({ type: "input_insert_text", text: e.data })
      },
      { signal }
    )
    // 5. FlexLayout 和抽屉隐藏面板时尺寸变为零，分栏失焦不影响可见性。
    const stopSelection = session.$selection.listen((selection) => {
      cancelMove()
      touches.clear()
      composing = false
      if (selection) keyboard.blur()
      if (!selection || selection.phase === "ready") void decodeLatestFrame()
    })
    const stopReadOnly = session.$readOnly.listen((readOnly) => {
      if (!readOnly) return
      cancelMove()
      touches.clear()
      leftClick = undefined
      composing = false
      keyboard.blur()
    })
    const observer = new ResizeObserver(() => {
      session.setVisible(canvas.clientWidth > 0 && canvas.clientHeight > 0)
      measure()
    })
    observer.observe(canvas)
    return () => {
      observer.disconnect()
      events.abort()
      stopSelection()
      stopReadOnly()
      session.setVisible(false)
      stop()
      cancelMove()
      frameVersion++
      pending = undefined
    }
  }, [session])
  return { canvas: canvasRef, keyboardRef, screen }
}

// 在原始 JPEG 像素上裁图，不包含画布留白、选框或评论。
function cropBrowserFrame(
  canvas: HTMLCanvasElement,
  viewport: BrowserFrameViewport,
  rect: BrowserRect,
  alt: string
): ImageContent | undefined {
  // 1. 把 CSS 矩形向外取整，截掉落在视口外的部分。
  const xScale = canvas.width / viewport.width,
    yScale = canvas.height / viewport.height
  const x = Math.max(0, Math.floor(rect.x * xScale)),
    y = Math.max(0, Math.floor(rect.y * yScale))
  const width =
    Math.min(canvas.width, Math.ceil((rect.x + rect.width) * xScale)) - x
  const height =
    Math.min(canvas.height, Math.ceil((rect.y + rect.height) * yScale)) - y
  if (width <= 0 || height <= 0) return
  // 2. 只留下这次裁图的数据。
  const image = document.createElement("canvas")
  image.width = width
  image.height = height
  const context = image.getContext("2d")
  if (!context) return
  context.drawImage(canvas, x, y, width, height, 0, 0, width, height)
  return { data_url: image.toDataURL("image/png"), alt }
}

// 覆盖实际绘图区域，处理一次点击或拖动，评论只进入对话草稿。
function BrowserSelectionLayer({
  session,
  selection,
  screen,
  canvas,
  workspace,
  tab,
}: {
  session: BrowserSession
  selection: BrowserSelection
  screen: BrowserFrameViewport & { bounds: BrowserRect }
  canvas: React.RefObject<HTMLCanvasElement | null>
  workspace: TabWorkspace
  tab: Extract<TabWorkspaceTab, { kind: "browser" }>
}) {
  const { t } = useTranslation()
  const { bounds } = screen
  const layer = useRef<HTMLDivElement>(null)
  const [end, setEnd] = useState<{ x: number; y: number }>()
  const drag = selection.phase === "dragging" ? selection : undefined
  const point = selection.phase === "loading" ? selection : undefined
  const element = selection.phase === "comment" ? selection.element : undefined
  const area = selection.phase === "confirm-area" ? selection.rect : undefined
  const rect = element?.rect ?? area
  const scaleX = bounds.width / screen.width,
    scaleY = bounds.height / screen.height
  const alt = t("workspace.browser.screenshotAlt", { url: screen.url })
  // 1. 用本地移动距离区分点选与框选，再换算到网页视口。
  const position = (event: React.PointerEvent<HTMLDivElement>) => {
    const box = event.currentTarget.getBoundingClientRect()
    return {
      x: Math.max(0, Math.min(box.width, event.clientX - box.left)),
      y: Math.max(0, Math.min(box.height, event.clientY - box.top)),
    }
  }
  const onDown = (event: React.PointerEvent<HTMLDivElement>) => {
    if (!event.isPrimary || event.button !== 0 || element || point || drag)
      return
    event.preventDefault()
    event.currentTarget.setPointerCapture(event.pointerId)
    const { x, y } = position(event)
    setEnd(undefined)
    session.startSelection(x, y)
  }
  const isArea = (x: number, y: number) =>
    drag && Math.hypot(x - drag.x, y - drag.y) >= 16
  const onUp = (event: React.PointerEvent<HTMLDivElement>) => {
    if (!drag || !event.isPrimary) return
    const { x, y } = position(event)
    if (!isArea(x, y)) {
      void session
        .pickElement(
          Math.min(screen.width - 1, Math.round(drag.x / scaleX)),
          Math.min(screen.height - 1, Math.round(drag.y / scaleY)),
          screen
        )
        .catch((error) => {
          const reason =
            error instanceof Error
              ? error.message
              : t("common.errors.requestFailed")
          const message =
            reason === "browser frame changed"
              ? t("workspace.browser.stale")
              : reason === "browser is in a subframe"
                ? t("workspace.browser.subframe")
                : t("workspace.browser.pickFailed", { reason })
          notifyFailure(new Error(message), t)
        })
      return
    }
    session.reviewArea({
      x: Math.min(x, drag.x) / scaleX,
      y: Math.min(y, drag.y) / scaleY,
      width: Math.abs(x - drag.x) / scaleX,
      height: Math.abs(y - drag.y) / scaleY,
    })
  }
  const confirm = (comment: string, withScreenshot: boolean) => {
    if (!rect) return
    const image = withScreenshot
      ? cropBrowserFrame(canvas.current!, screen, rect, alt)
      : undefined
    if (withScreenshot && !image) {
      notifyFailure(new Error(t("workspace.browser.screenshotFailed")), t)
      return
    }
    const refs = element
      ? [
          {
            source: {
              kind: "browser_element",
              uri: element.url,
              browser_element: {
                executor_id: tab.executorID,
                session_name: tab.sessionName,
                selector: element.selector,
                component: element.component,
              },
            },
            excerpt: element.text,
            comment,
          },
        ]
      : []
    if (!workspace.addReferences(refs, image)) {
      notifyFailure(new Error(t("composer.attachmentsTooLarge")), t)
      return
    }
    session.cancelSelection()
  }
  // 2. 选框按原图等比缩放；浮层收进可见范围。
  const frame = rect
    ? {
        left: rect.x * scaleX,
        top: rect.y * scaleY,
        width: rect.width * scaleX,
        height: rect.height * scaleY,
      }
    : drag && end && isArea(end.x, end.y)
      ? {
          left: Math.min(drag.x, end.x),
          top: Math.min(drag.y, end.y),
          width: Math.abs(drag.x - end.x),
          height: Math.abs(drag.y - end.y),
        }
      : undefined
  // 3. 按实际尺寸摆放操作栏，评论靠左，框选确认靠右。下方放不下就翻到上方。
  const labelRef = useRef<HTMLDivElement>(null)
  const actionsRef = useRef<HTMLDivElement>(null)
  const [size, setSize] = useState({ label: 0, width: 0, height: 0 })
  useLayoutEffect(() => {
    if (selection.phase === "confirm-area" || selection.phase === "reselect")
      layer.current?.focus({ preventScroll: true })
    const label = labelRef.current,
      actions = actionsRef.current
    if (!actions) return
    const measure = () =>
      setSize({
        label: label?.offsetHeight ?? 0,
        width: actions.offsetWidth,
        height: actions.offsetHeight,
      })
    measure()
    const observer = new ResizeObserver(measure)
    if (label) observer.observe(label)
    observer.observe(actions)
    return () => observer.disconnect()
  }, [selection.phase])
  const anchor =
    (frame?.left ?? 0) + (area ? (frame?.width ?? 0) - size.width : 0)
  const left = Math.max(0, Math.min(anchor, bounds.width - size.width))
  const bottom = (frame?.top ?? 0) + (frame?.height ?? 0)
  const above = (frame?.top ?? 0) - (element ? 4 + size.label : 0)
  const labelTop = above < 0 ? bottom + 4 : above
  const below = (above < 0 ? labelTop + size.label : bottom) + 8
  const top = Math.max(
    0,
    Math.min(
      bounds.height - size.height,
      below + size.height <= bounds.height || above < 0
        ? below
        : above - 8 - size.height
    )
  )
  return (
    <div
      ref={layer}
      tabIndex={-1}
      onKeyDown={(event) => {
        if (
          area &&
          event.target === event.currentTarget &&
          event.key === "Enter" &&
          !event.nativeEvent.isComposing
        ) {
          event.preventDefault()
          event.stopPropagation()
          confirm("", true)
        }
      }}
      className="absolute overflow-hidden outline-none"
      style={{
        left: bounds.x,
        top: bounds.y,
        width: bounds.width,
        height: bounds.height,
      }}
    >
      <div
        className="absolute inset-0 cursor-crosshair touch-none select-none"
        onPointerDown={onDown}
        onPointerMove={(event) => {
          if (!drag || !event.isPrimary) return
          const { x, y } = position(event)
          setEnd({ x, y })
        }}
        onPointerUp={onUp}
        onPointerCancel={() => session.cancelSelection()}
        onContextMenu={(e) => e.preventDefault()}
      />
      {point && !element && (
        <div
          className="pointer-events-none absolute -translate-x-1/2 -translate-y-1/2 bg-popover p-2 shadow-md"
          style={{ left: point.x * scaleX, top: point.y * scaleY }}
        >
          <LatticeLoader aria-label={t("workspace.browser.picking")} />
        </div>
      )}
      {frame && (
        <div
          className="absolute touch-none border-2 border-ring bg-ring/10"
          onPointerDown={(event) => event.preventDefault()}
          style={frame}
        />
      )}
      {element && (
        <div
          ref={labelRef}
          className="pointer-events-none absolute max-w-full truncate border border-ring bg-popover px-2 py-1 text-code text-popover-foreground"
          style={{
            left,
            top: labelTop,
            maxWidth: bounds.width - left,
          }}
        >
          {getBrowserElementTitle(element, element.text)}
        </div>
      )}
      {rect && (
        <div
          ref={actionsRef}
          className={cn(
            "absolute max-w-full shadow-md",
            element ? "w-80" : "w-max"
          )}
          style={{ left, top }}
        >
          {element ? (
            <ReferenceComment
              onConfirm={(comment) => confirm(comment, false)}
              onConfirmWithScreenshot={(comment) => confirm(comment, true)}
            />
          ) : (
            <ReferenceActions
              label={t("workspace.browser.pick")}
              actions={[
                [CheckIcon, t("reference.add"), () => confirm("", true)],
                [
                  XIcon,
                  t("common.actions.cancel"),
                  () => session.discardArea(),
                ],
              ]}
            />
          )}
        </div>
      )}
    </div>
  )
}

// 显示当前执行器的浏览器工具栏、画面和接入状态。
export function BrowserPanel({
  workspace,
  tabID,
  tab,
  session,
}: {
  workspace: TabWorkspace
  tabID: string
  tab: Extract<TabWorkspaceTab, { kind: "browser" }>
  session: BrowserSession
}) {
  // 1. 读取对话可用的执行器、目标会话和串流状态。
  const { t } = useTranslation()
  const connection = useServerConnection()
  const settings = useQuery(
    conversationOptions(connection, workspace.conversationID)
  ).data?.conversation.executor_settings
  const executors =
    useQuery(executorListOptions(connection)).data?.executors.filter(
      (e) =>
        e.capabilities.includes("browser") &&
        isExecutorAvailable(settings, e.id)
    ) ?? []
  const phase = useStore(session.$phase),
    result = useStore(session.$sessions),
    error = useStore(session.$error),
    url = useStore(session.$url)
  const failedLink = useStore(session.$failedLink)
  const tabs = useStore(session.$tabs)
  const command = useStore(session.$command)
  const [consoleOpen, setConsoleOpen] = useState(false)
  const tabCount = Math.max(1, tabs.length)
  const connected = phase === "connected"
  const mobile = useIsMobile()
  const { canvas, keyboardRef, screen } = useBrowserCanvas(session)
  const selection = useStore(session.$selection)
  const readOnly = useStore(session.$readOnly)
  const readOnlyLabel = t("workspace.desktop.readOnly")
  const [address, setAddress] = useState<string>()
  const [viewport, setViewport] = useState<BrowserViewport>()
  const [keyboard, setKeyboard] = useState(false)
  const [confirm, setConfirm] = useState(false)
  const [closing, setClosing] = useState(false)
  const [closeError, setCloseError] = useState<unknown>()
  const retry = () => void session.listSessions().catch(() => undefined)
  const switchTab = (executorID: string, sessionName: string) =>
    workspace.openBrowser(
      executorID,
      sessionName,
      workspace.$layout.get().getNodeById(tabID)?.getParent()?.getId()
    )
  const names = new Set([
    tab.sessionName,
    ...(result
      ? [
          result.default_session_name,
          ...result.sessions.map((item) => item.session_name),
        ]
      : []),
  ])
  const defaultSessionName =
    result?.default_session_name ?? workspace.getDefaultBrowserSessionName()
  const displaySessionName = (name: string) =>
    name === defaultSessionName ? t("workspace.browser.thisConversation") : name
  // 2. 用户选择视口后调整共享浏览器，自适应时合并面板尺寸变化。
  useEffect(() => {
    if (!connected || viewport !== "auto") return
    const element = canvas.current!
    const resize = (width: number, height: number) =>
      void session
        .control({ action: "viewport", width, height })
        .catch((error) => notifyFailure(error, t))
    let timer: number
    const observer = new ResizeObserver(() => {
      clearTimeout(timer)
      timer = window.setTimeout(() => {
        if (element.clientWidth && element.clientHeight)
          resize(
            Math.min(element.clientWidth, 8192),
            Math.min(element.clientHeight, 8192)
          )
      }, 180)
    })
    observer.observe(element)
    return () => {
      observer.disconnect()
      clearTimeout(timer)
    }
  }, [viewport, connected, session, canvas, t])
  // 3. 将接入失败映射成目标机器上的处理提示。
  const executor = tab.executorID
  const reason = error instanceof Error ? error.message : ""
  const messages: Record<string, string> = {
    "agent-browser is not installed": t("workspace.browser.missing", {
      executor,
    }),
    "agent-browser cannot be executed": t("workspace.browser.permission", {
      executor,
    }),
    "unsupported agent-browser response": t("workspace.browser.unsupported", {
      executor,
    }),
    "browser operation timed out": t("workspace.browser.timeout", { executor }),
    "browser command failed": t("workspace.browser.commandFailed", {
      executor,
    }),
    "browser session not found": t("workspace.browser.ended"),
    "browser executor unavailable": t("workspace.browser.ssh", { executor }),
    "browser stream unavailable": t("workspace.browser.stream", { executor }),
    "browser stream disconnected": t("workspace.browser.disconnected"),
    "invalid browser URL": t("workspace.browser.invalid"),
    "browser frame too large": t("workspace.browser.large"),
    "browser input overloaded": t("workspace.browser.overload"),
  }
  const ViewportIcon =
    viewport === "desktop"
      ? MonitorIcon
      : viewport === "phone"
        ? SmartphoneIcon
        : MonitorSmartphoneIcon
  // 4. 准备两种宽度共用的菜单内容。
  const chromeTabItems = (
    <>
      {" "}
      <DropdownMenuGroup>
        {tabs.map(({ tabId, title, url, active }) => {
          const name = title || url || t("workspace.browser.newTab")
          return (
            <div key={tabId} className="flex items-center">
              <DropdownMenuItem
                className="min-w-0 flex-1"
                aria-current={active ? "page" : undefined}
                onClick={() => {
                  setAddress(undefined)
                  void session
                    .control({
                      action: "tab_select",
                      tab_id: tabId,
                    })
                    .catch((error) => notifyFailure(error, t))
                }}
              >
                <span className="size-4 shrink-0">
                  {active && <CheckIcon className="size-4 color-muted" />}
                </span>
                <span className="flex min-w-0 flex-col">
                  <span className="truncate">{name}</span>
                  {title && url && (
                    <span className="truncate text-caption color-muted">
                      {url}
                    </span>
                  )}
                </span>
              </DropdownMenuItem>
              {tabs.length > 1 && (
                <DropdownMenuItem
                  className="size-8 shrink-0 justify-center p-0"
                  aria-label={t("workspace.browser.closeTab", {
                    name,
                  })}
                  onClick={(e) => {
                    e.stopPropagation()
                    void session
                      .control({
                        action: "tab_close",
                        tab_id: tabId,
                      })
                      .catch((error) => notifyFailure(error, t))
                  }}
                >
                  <XIcon />
                </DropdownMenuItem>
              )}
            </div>
          )
        })}
      </DropdownMenuGroup>
      {tabs.length > 0 && <DropdownMenuSeparator />}
      <DropdownMenuGroup>
        <DropdownMenuItem
          onClick={() => {
            setAddress(undefined)
            void session
              .control({ action: "tab_new" })
              .catch((error) => notifyFailure(error, t))
          }}
        >
          <PlusIcon />
          {t("workspace.browser.newTab")}
        </DropdownMenuItem>
      </DropdownMenuGroup>
    </>
  )
  const viewportItems = (
    <>
      {" "}
      <DropdownMenuGroup>
        {(
          [
            ["auto", t("workspace.browser.auto")],
            ["desktop", t("workspace.browser.desktop")],
            ["phone", t("workspace.browser.phone")],
          ] as const
        ).map(([mode, label]) => (
          <DropdownMenuItem
            key={mode}
            onClick={() => {
              setViewport(mode)
              if (mode !== "auto")
                void session
                  .control({
                    action: "viewport",
                    ...(mode === "desktop"
                      ? { width: 1920, height: 1080 }
                      : { width: 390, height: 844 }),
                  })
                  .catch((error) => notifyFailure(error, t))
            }}
          >
            {label}
          </DropdownMenuItem>
        ))}
      </DropdownMenuGroup>
      <p className="p-2 text-caption color-muted">
        {t("workspace.browser.shared")}
      </p>
    </>
  )
  const toolbar = useRef<HTMLDivElement>(null)
  const [compact, setCompact] = useState(false)
  useLayoutEffect(() => {
    const element = toolbar.current!
    const measure = () => setCompact(element.clientWidth < 420)
    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(element)
    return () => observer.disconnect()
  }, [])
  const navigationActions = [
    ["back", ChevronLeftIcon, t("workspace.browser.back")],
    ["forward", ChevronRightIcon, t("workspace.browser.forward")],
    ["reload", RotateCwIcon, t("common.actions.reload")],
  ] as const
  const textInputItem = !mobile && (
    <DropdownMenuItem
      disabled={!connected || readOnly}
      onClick={() => setKeyboard(true)}
    >
      <KeyboardIcon />
      {t("workspace.browser.keyboard")}
    </DropdownMenuItem>
  )
  // 5. 单行排列导航、地址和更多操作，画布填满剩余区域。
  return (
    <div
      className="flex size-full min-w-0 flex-col overflow-hidden"
      onKeyDownCapture={(event) => {
        if (
          selection &&
          event.key === "Escape" &&
          !event.nativeEvent.isComposing
        ) {
          event.preventDefault()
          event.stopPropagation()
          if (event.repeat) return
          keyboardRef.current?.blur()
          if (selection.phase === "confirm-area") session.discardArea()
          else session.cancelSelection()
        }
      }}
    >
      <div
        ref={toolbar}
        className="flex h-11 shrink-0 items-center gap-1 border-b px-2"
      >
        {!compact && (
          <div className="flex items-center color-subtle">
            {navigationActions.map(([action, Icon, label]) => (
              <Button
                key={action}
                type="button"
                variant="ghost"
                size="icon"
                className="w-7 rounded-none hover:text-current aria-expanded:text-current"
                aria-label={label}
                disabled={!connected}
                onClick={() =>
                  void session
                    .control({ action })
                    .catch((error) => notifyFailure(error, t))
                }
              >
                <Icon strokeWidth={1.75} />
              </Button>
            ))}
          </div>
        )}
        <form
          className="flex min-w-0 flex-1 items-center"
          onSubmit={(event) => {
            event.preventDefault()
            const next = normalizeBrowserURL(address ?? url)
            if (!next) {
              notifyFailure(new Error(t("workspace.browser.invalid")), t)
              return
            }
            void session
              .attach(next)
              .then(() => {
                if (session.$phase.get() === "connected") setAddress(undefined)
              })
              .catch((error) => notifyFailure(error, t))
          }}
        >
          <InputGroup className="group/address rounded-none border-0 bg-muted/60 focus-within:bg-background focus-within:ring-1 focus-within:ring-ring/40 hover:bg-muted/80 has-disabled:bg-muted/60 has-disabled:opacity-100">
            {compact && address === undefined && url && (
              <span
                aria-hidden
                className={cn(
                  "pointer-events-none absolute inset-y-0 left-2 content-center truncate text-ui group-focus-within/address:hidden",
                  mobile ? "right-8" : "right-2"
                )}
              >
                {url.replace(/^https?:\/\//, "")}
              </span>
            )}
            <InputGroupInput
              type="text"
              inputMode="url"
              required
              autoComplete="off"
              spellCheck={false}
              className={cn(
                "min-w-0 flex-1 px-2 text-ui",
                compact &&
                  address === undefined &&
                  url &&
                  "text-transparent focus:text-foreground"
              )}
              aria-label={t("workspace.browser.address")}
              placeholder={t("workspace.browser.address")}
              value={address ?? url}
              onChange={(e) => setAddress(e.target.value)}
              disabled={phase === "attaching"}
            />
            {!compact && (
              <InputGroupAddon align="inline-end" className="gap-0 pr-1">
                {connected && (
                  <DropdownMenu>
                    <DropdownMenuTrigger
                      render={
                        <InputGroupButton
                          size="icon-sm"
                          variant="ghost"
                          className={addressActionClass}
                          aria-label={t("workspace.browser.chromeTabs", {
                            total: tabCount,
                          })}
                        />
                      }
                    >
                      <svg
                        className="size-4"
                        viewBox="0 0 24 24"
                        fill="none"
                        stroke="currentColor"
                        strokeWidth={1.75}
                        strokeLinecap="round"
                        strokeLinejoin="round"
                        aria-hidden="true"
                      >
                        <rect x="3" y="3" width="18" height="18" rx="4" />
                        <text
                          x="12"
                          y="12"
                          textAnchor="middle"
                          dominantBaseline="central"
                          fill="currentColor"
                          stroke="none"
                          fontSize="11"
                          fontWeight="500"
                        >
                          {tabCount > 9 ? "9+" : tabCount}
                        </text>
                      </svg>
                    </DropdownMenuTrigger>
                    <DropdownMenuContent
                      align="end"
                      className="w-72 max-w-[90vw]"
                    >
                      {chromeTabItems}
                    </DropdownMenuContent>
                  </DropdownMenu>
                )}
                <DropdownMenu>
                  <DropdownMenuTrigger
                    render={
                      <InputGroupButton
                        variant="ghost"
                        size="icon-sm"
                        className={addressActionClass}
                        disabled={!connected}
                        title={t("workspace.browser.viewport")}
                        aria-label={t("workspace.browser.viewport")}
                      />
                    }
                  >
                    <ViewportIcon />
                  </DropdownMenuTrigger>
                  <DropdownMenuContent align="end" className="max-w-64">
                    {viewportItems}
                  </DropdownMenuContent>
                </DropdownMenu>
              </InputGroupAddon>
            )}
            {mobile && (
              <InputGroupAddon align="inline-end" className="gap-0 pr-1">
                <InputGroupButton
                  variant="ghost"
                  size="icon-sm"
                  className={addressActionClass}
                  aria-label={t("workspace.browser.keyboard")}
                  disabled={!connected || readOnly}
                  onClick={() => setKeyboard(true)}
                >
                  <KeyboardIcon />
                </InputGroupButton>
              </InputGroupAddon>
            )}
          </InputGroup>
        </form>
        {!compact && <BrowserStreamMenu session={session} />}
        {!compact && (
          <ToolbarButton
            label={readOnlyLabel}
            tooltip={t(
              readOnly
                ? "workspace.desktop.readOnlyOn"
                : "workspace.desktop.readOnlyOff"
            )}
            aria-pressed={readOnly}
            onClick={() => session.setReadOnly(!readOnly)}
          >
            <EyeIcon strokeWidth={1.75} />
            {readOnly && readOnlyLabel}
          </ToolbarButton>
        )}
        <BrowserConsoleButton
          session={session}
          open={consoleOpen}
          toggle={() => setConsoleOpen(!consoleOpen)}
        />
        <Tooltip>
          <TooltipTrigger
            delay={600}
            render={
              <Button
                type="button"
                size="icon"
                variant="ghost"
                className="w-7 rounded-none color-subtle hover:text-current aria-expanded:text-current aria-pressed:bg-accent aria-pressed:text-foreground"
                disabled={!screen}
                focusableWhenDisabled
                aria-label={t("workspace.browser.pick")}
                aria-pressed={!!selection}
                onClick={() =>
                  selection
                    ? session.cancelSelection()
                    : session.beginSelection()
                }
              />
            }
          >
            <ScanSearchIcon strokeWidth={1.75} />
          </TooltipTrigger>
          <TooltipContent side="top" className="text-caption">
            {screen
              ? t("workspace.browser.pickHint")
              : t("workspace.browser.noFrame")}
          </TooltipContent>
        </Tooltip>
        <DropdownMenu
          onOpenChange={(open) => {
            if (open) retry()
          }}
        >
          <DropdownMenuTrigger
            render={
              <Button
                variant="ghost"
                size="icon"
                aria-label={t("workspace.browser.more")}
                className="w-7 rounded-none color-subtle hover:text-current aria-expanded:text-current"
              />
            }
          >
            <MoreHorizontalIcon />
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" className="w-56">
            {compact && (
              <>
                <DropdownMenuGroup className="grid grid-cols-3">
                  {navigationActions.map(([action, Icon, label]) => (
                    <DropdownMenuItem
                      key={action}
                      className="min-h-9 justify-center"
                      aria-label={label}
                      disabled={!connected}
                      onClick={() =>
                        void session
                          .control({ action })
                          .catch((error) => notifyFailure(error, t))
                      }
                    >
                      <Icon strokeWidth={1.75} />
                    </DropdownMenuItem>
                  ))}
                </DropdownMenuGroup>
                <DropdownMenuSeparator />
                <DropdownMenuGroup>
                  <DropdownMenuSub>
                    <DropdownMenuSubTrigger disabled={!connected}>
                      {t("workspace.browser.chromeTabs", { total: tabCount })}
                    </DropdownMenuSubTrigger>
                    <DropdownMenuSubContent className="w-56">
                      {chromeTabItems}
                    </DropdownMenuSubContent>
                  </DropdownMenuSub>
                  <DropdownMenuCheckboxItem
                    checked={readOnly}
                    closeOnClick
                    onCheckedChange={(checked) => session.setReadOnly(checked)}
                  >
                    <EyeIcon strokeWidth={1.75} />
                    {readOnlyLabel}
                  </DropdownMenuCheckboxItem>
                  {textInputItem}
                </DropdownMenuGroup>
                <DropdownMenuSeparator />
                <DropdownMenuGroup>
                  <DropdownMenuSub>
                    <DropdownMenuSubTrigger disabled={!connected}>
                      {t("workspace.browser.viewport")}
                    </DropdownMenuSubTrigger>
                    <DropdownMenuSubContent>
                      {viewportItems}
                    </DropdownMenuSubContent>
                  </DropdownMenuSub>
                  <DropdownMenuSub>
                    <DropdownMenuSubTrigger>
                      {t("workspace.browser.streamSettings")}
                    </DropdownMenuSubTrigger>
                    <DropdownMenuSubContent className="w-56">
                      <BrowserStreamItems session={session} />
                    </DropdownMenuSubContent>
                  </DropdownMenuSub>
                </DropdownMenuGroup>
                <DropdownMenuSeparator />
              </>
            )}
            {!compact && !mobile && (
              <>
                <DropdownMenuGroup>{textInputItem}</DropdownMenuGroup>
                <DropdownMenuSeparator />
              </>
            )}
            <DropdownMenuGroup>
              <DropdownMenuSub>
                <DropdownMenuSubTrigger>
                  <span className="shrink-0">
                    {t("workspace.browser.executor")}
                  </span>
                  <span className="min-w-0 flex-1 truncate text-right color-muted">
                    {executor}
                  </span>
                </DropdownMenuSubTrigger>
                <DropdownMenuSubContent className="w-36">
                  <DropdownMenuGroup>
                    {executors.map(({ id }) => (
                      <DropdownMenuItem
                        key={id}
                        disabled={id === executor}
                        onClick={() =>
                          switchTab(
                            id,
                            result?.default_session_name ?? tab.sessionName
                          )
                        }
                      >
                        <span className="truncate">{id}</span>
                        {id === executor && <CheckIcon className="ml-auto" />}
                      </DropdownMenuItem>
                    ))}
                  </DropdownMenuGroup>
                </DropdownMenuSubContent>
              </DropdownMenuSub>
              <DropdownMenuSub>
                <DropdownMenuSubTrigger>
                  <span className="shrink-0">
                    {t("workspace.browser.session")}
                  </span>
                  <span className="min-w-0 flex-1 truncate text-right color-muted">
                    {displaySessionName(tab.sessionName)}
                  </span>
                </DropdownMenuSubTrigger>
                <DropdownMenuSubContent className="w-56">
                  <DropdownMenuGroup>
                    {[...names].map((name) => (
                      <DropdownMenuItem
                        key={name}
                        disabled={name === tab.sessionName}
                        onClick={() => switchTab(executor, name)}
                      >
                        <span className="min-w-0 truncate">
                          {displaySessionName(name)}
                        </span>
                        {name === tab.sessionName && (
                          <CheckIcon className="ml-auto" />
                        )}
                      </DropdownMenuItem>
                    ))}
                  </DropdownMenuGroup>
                  <DropdownMenuSeparator />
                  <DropdownMenuGroup>
                    <DropdownMenuItem closeOnClick={false} onClick={retry}>
                      <RefreshCwIcon />
                      {t("workspace.browser.refresh")}
                    </DropdownMenuItem>
                  </DropdownMenuGroup>
                </DropdownMenuSubContent>
              </DropdownMenuSub>
              <DropdownMenuItem
                variant="destructive"
                disabled={!connected}
                onClick={() => {
                  setConfirm(true)
                  setCloseError(undefined)
                }}
              >
                <PowerIcon />
                {t("workspace.browser.end")}
              </DropdownMenuItem>
            </DropdownMenuGroup>
          </DropdownMenuContent>
        </DropdownMenu>
        <Dialog open={keyboard} onOpenChange={setKeyboard}>
          <DialogContent className="text-body">
            <DialogTitle className="text-section">
              {t("workspace.browser.keyboard")}
            </DialogTitle>
            <form
              className="flex gap-2"
              onSubmit={(e) => {
                e.preventDefault()
                const text = new FormData(e.currentTarget).get("text")
                if (typeof text === "string" && text)
                  session.sendInput({ type: "input_insert_text", text })
                setKeyboard(false)
              }}
            >
              <Input
                name="text"
                required
                aria-label={t("workspace.browser.keyboard")}
                className="text-ui"
              />
              <Button type="submit" className="text-ui">
                {t("workspace.browser.send")}
              </Button>
            </form>
          </DialogContent>
        </Dialog>
      </div>
      <div className="relative min-h-0 flex-1 bg-muted/30">
        <AnimatePresence>
          {command && (
            <motion.div
              key={command.id}
              exit={{ opacity: 0 }}
              className="pointer-events-none absolute top-2 right-2 z-10 max-w-full truncate border bg-popover px-2 py-1 text-caption text-popover-foreground"
              role="status"
            >
              {t("workspace.browser.runningCommand", {
                action: command.action,
              })}
            </motion.div>
          )}
        </AnimatePresence>
        <canvas
          ref={canvas}
          className={cn(
            "absolute inset-0 size-full touch-none object-contain",
            selection && "cursor-crosshair"
          )}
          aria-label={t("workspace.browser.canvas")}
        />
        {selection && screen && (
          <BrowserSelectionLayer
            selection={selection}
            session={session}
            screen={screen}
            workspace={workspace}
            tab={tab}
            canvas={canvas}
          />
        )}
        <textarea
          ref={keyboardRef}
          className="pointer-events-none absolute top-0 left-0 size-px resize-none opacity-0"
          aria-label={`${t("workspace.browser.canvas")} ${t("workspace.browser.keyboard")}`}
          disabled={!connected || readOnly}
          tabIndex={-1}
          autoComplete="off"
          spellCheck={false}
        />
        {connected && failedLink && (
          <div className="absolute inset-x-2 top-2 flex flex-wrap items-center justify-between gap-2 border bg-background p-2 text-ui">
            <span>{t("workspace.browser.failed")}</span>
            <Button
              variant="outline"
              className="text-ui"
              onClick={() =>
                window.open(failedLink, "_blank", "noopener,noreferrer")
              }
            >
              {t("settings.links.fallback")}
            </Button>
          </div>
        )}
        {!connected && (
          <div className="absolute inset-0 flex overflow-auto bg-background p-3">
            <div className="m-auto max-w-md min-w-0">
              {phase === "attaching" ||
              (!result && !error && phase === "idle") ? (
                <LatticeLoader aria-label={t("common.loading")} />
              ) : (
                <Empty className="gap-4 p-3">
                  <EmptyDescription className="text-body">
                    {phase === "ended"
                      ? t("workspace.browser.ended")
                      : error
                        ? Object.hasOwn(messages, reason)
                          ? messages[reason]
                          : reason || t("workspace.browser.failed")
                        : phase === "disconnected"
                          ? t("workspace.browser.disconnected")
                          : t("workspace.browser.empty")}
                  </EmptyDescription>
                  {failedLink && (
                    <Button
                      className="text-ui"
                      onClick={() =>
                        window.open(failedLink, "_blank", "noopener,noreferrer")
                      }
                    >
                      {t("settings.links.fallback")}
                    </Button>
                  )}
                  <Button variant="outline" className="text-ui" onClick={retry}>
                    {t("common.actions.retry")}
                  </Button>
                </Empty>
              )}
            </div>
          </div>
        )}
      </div>
      {consoleOpen && (
        <BrowserConsole
          session={session}
          workspace={workspace}
          close={() => setConsoleOpen(false)}
        />
      )}
      <ConfigurationChangeDialog
        open={confirm}
        onOpenChange={setConfirm}
        title={t("workspace.browser.confirm", {
          name: displaySessionName(tab.sessionName),
        })}
        description={t("workspace.browser.warning")}
        confirmLabel={t("workspace.browser.end")}
        destructive
        pending={closing}
        preview={closeError ? <RequestError error={closeError} /> : undefined}
        onConfirm={() => {
          setClosing(true)
          void session
            .control({ action: "close" })
            .then(() => setConfirm(false))
            .catch(setCloseError)
            .finally(() => setClosing(false))
        }}
      />
    </div>
  )
}
