import {
  Fragment,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type ComponentProps,
} from "react"
import { useStore } from "@nanostores/react"
import { atom } from "nanostores"
import { useQuery } from "@tanstack/react-query"
import { useTranslation } from "react-i18next"
import {
  CheckIcon,
  ClipboardPasteIcon,
  CopyIcon,
  CommandIcon,
  EyeIcon,
  InfoIcon,
  KeyboardIcon,
  MonitorIcon,
  MoreHorizontalIcon,
  ScanIcon,
  RefreshCwIcon,
  TerminalIcon,
  XIcon,
} from "lucide-react"
import { DropdownMenuSubValue } from "@/components/base/dropdown-menu-sub-value"
import { RequestError } from "@/components/base/request-error"
import { LatticeLoader } from "@/components/base/lattice-loader"
import { useServerConnection } from "@/components/server-connection-provider"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogTitle } from "@/components/ui/dialog"
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import {
  Empty,
  EmptyContent,
  EmptyDescription,
  EmptyHeader,
  EmptyTitle,
} from "@/components/ui/empty"
import { Slider } from "@/components/ui/slider"
import { Input } from "@/components/ui/input"
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip"
import { useIsMobile } from "@/hooks/use-mobile"
import { executorListOptions } from "@/lib/query/executor"
import {
  $desktopInputMethod,
  $desktopQuality,
  $desktopScrollDirection,
  $desktopTouchMode,
  $desktopTransferSize,
  type DesktopQuality,
} from "@/lib/appearance/preferences"
import { cn } from "@/lib/utils"
import { copyText } from "@/lib/clipboard"
import { notifyFailure, notifySuccess } from "@/lib/notify"
import { MobileRemoteKeys } from "./mobile-remote-keys"
import {
  getDesktopKeyboardAction,
  getDesktopKeyInput,
  getDesktopPhysicalChord,
  getDesktopPhysicalTextInputs,
  type DesktopKeyboardEvent,
  type DesktopKeyboardState,
  getDesktopPoint,
  getDesktopResolutionChoices,
  getDesktopTextInputs,
  leftButton,
  middleButton,
  rightButton,
  releaseDesktopKey,
  TouchGestures,
  type DesktopInput,
  type DesktopScroll,
  type DesktopTouchMode,
  type DesktopView,
  type Point,
  type Size,
} from "@/lib/workspace/remote-desktop-input"
import {
  getScaledDesktopSize,
  type RemoteDesktopSession,
  type DesktopEncoding,
} from "@/lib/workspace/remote-desktop-session"
import type { TabWorkspace } from "@/lib/workspace/tab-workspace"

const keyCombinations = [
  { label: "Ctrl+Alt+Del", keys: ["Control", "Alt", "Delete"] },
  { label: "Alt+Tab", keys: ["Alt", "Tab"] },
  { label: "Alt+F4", keys: ["Alt", "F4"] },
  { label: "Super", keys: ["Meta"] },
  { label: "Ctrl+Esc", keys: ["Control", "Escape"] },
]
const desktopMobileKeys = [
  { key: "Enter", label: "Enter" },
  { key: "Delete", label: "Del" },
  { key: "Home", label: "Home" },
  { key: "End", label: "End" },
  { key: "PageUp", label: "PgUp" },
  { key: "PageDown", label: "PgDn" },
  { key: "ArrowLeft", label: "←" },
  { key: "ArrowUp", label: "↑" },
  { key: "ArrowDown", label: "↓" },
  { key: "ArrowRight", label: "→" },
  ...Array.from({ length: 12 }, (_, i) => ({
    key: `F${i + 1}`,
    label: `F${i + 1}`,
  })),
]
const keyboardPlaceholder = "\u200B"

// 显示执行器的桌面画面和工具栏，接收键鼠和触摸，连接中和断开时显示状态。
export function RemoteDesktopPanel({
  workspace,
  executorID,
  session,
}: {
  workspace: TabWorkspace
  executorID: string
  session: RemoteDesktopSession
}) {
  const { t } = useTranslation()
  const viewRef = useRef<HTMLDivElement>(null)
  const executors = useQuery(executorListOptions(useServerConnection())).data
  const canOpenTerminal = executors?.executors
    .find((item) => item.id === executorID)
    ?.capabilities?.includes("terminal")
  const surfaceRef = useRef<HTMLDivElement>(null)
  const keyboardRef = useRef<HTMLTextAreaElement>(null)
  const phase = useStore(session.$phase)
  const error = useStore(session.$error)
  const screen = useStore(session.$screen)
  const hasPicture = useStore(session.$hasPicture)
  const hostVersionMismatch = useStore(session.$hostVersionMismatch)
  const readOnly = useStore(session.$readOnly)
  const mobile = useIsMobile()
  const [keyboardOpen, setKeyboardOpen] = useState(false)
  const [pendingModifiers] = useState(() => atom<string[]>([]))
  const [heldKeys] = useState(() => new Map<string, string | number>())
  const inputMethod = useStore($desktopInputMethod)
  const modifiers = useStore(pendingModifiers)
  const updateModifiers = (keys: string[]) => pendingModifiers.set(keys)
  const sendKeys = (keys: (string | number)[], includePending = true) => {
    const combined = [
      ...new Set([...(includePending ? pendingModifiers.get() : []), ...keys]),
    ]
    updateModifiers([])
    if (session.usesRemoteIME()) {
      for (const input of getDesktopPhysicalChord(
        combined,
        [...heldKeys.values()].filter((key) => typeof key === "number")
      ))
        session.send(input)
      return
    }
    for (const key of combined) session.send(getDesktopKeyInput(key, true))
    for (const key of combined.toReversed())
      session.send(getDesktopKeyInput(key, false))
  }
  const mobileKeyButton = ([key, label]: string[]) => {
    const isModifier = key === "Control" || key === "Alt" || key === "Meta"
    return (
      <Button
        key={key}
        variant="ghost"
        className="text-code aria-pressed:bg-foreground aria-pressed:text-background"
        aria-pressed={isModifier ? modifiers.includes(key) : undefined}
        onClick={() => {
          if (!isModifier) sendKeys([key])
          else
            updateModifiers(
              modifiers.includes(key)
                ? modifiers.filter((id) => id !== key)
                : [...modifiers, key]
            )
        }}
      >
        {label}
      </Button>
    )
  }
  const keyboardInput = useRef({ mobile, sendKeys, pendingModifiers, heldKeys })
  useEffect(() => {
    keyboardInput.current = { mobile, sendKeys, pendingModifiers, heldKeys }
  })
  const closeKeyboard = () => {
    keyboardRef.current?.blur()
    setKeyboardOpen(false)
    updateModifiers([])
  }
  useEffect(() => {
    if (readOnly || phase !== "connected" || !mobile) {
      keyboardRef.current?.blur()
    }
  }, [readOnly, phase, mobile])
  const showsScreen = phase !== "disconnected" && !!screen
  const { viewSize, zoom, touchpadPointer } = useDesktopInput(
    session,
    viewRef,
    surfaceRef,
    keyboardRef,
    keyboardInput
  )
  const cursorImage = useCursorImage(session)
  const pointer = useStore(session.$pointer)
  const displayedPointer = (!readOnly && touchpadPointer) || pointer
  const [isPointerInside, setPointerInside] = useState(false)
  // 1. 挂载时先放回会话的画布；以后按面板尺寸暂停或恢复。
  useLayoutEffect(() => {
    const surface = session.getSurface()
    surfaceRef.current!.append(surface)
    session.resumeMountedDesktop()
    return () => {
      session.setVisible(false)
      surface.remove()
    }
  }, [session])
  useEffect(() => {
    session.setVisible(viewSize.width > 0 && viewSize.height > 0)
  }, [session, viewSize])
  // 2. 按错误码选择标题和操作，服务端原文单独保留。
  const executor = { executor: executorID }
  const copy = {
    envd_missing: {
      title: "workspace.desktop.hostMissing",
      install: "workspace.desktop.hostMissingInstall",
    },
    environment_missing: {
      title: "workspace.desktop.environmentMissing",
      install: "workspace.desktop.environmentMissingInstall",
    },
    permission_required: {
      title: "workspace.desktop.permissionRequired",
      hint: "workspace.desktop.permissionRequiredHint",
    },
    password_rejected: {
      title: "workspace.desktop.passwordRejected",
      hint: "workspace.desktop.passwordRejectedHint",
    },
    version_mismatch: {
      title: "workspace.desktop.versionMismatch",
      hint: "workspace.desktop.versionMismatchHint",
    },
    connect_failed: {
      title: "workspace.desktop.connectFailed",
      hint: "workspace.desktop.connectFailedHint",
    },
    connection_lost: { title: "workspace.desktop.connectionLost" },
    not_supported: {
      title: "workspace.desktop.notSupported",
      hint: "workspace.desktop.notSupportedHint",
    },
  } as const
  const code = error && "code" in error ? error.code : undefined
  const errorCode =
    typeof code === "string" && Object.hasOwn(copy, code)
      ? (code as keyof typeof copy)
      : hasPicture
        ? "connection_lost"
        : "connect_failed"
  const errorCopy = copy[errorCode]
  const command =
    error &&
    "install" in errorCopy &&
    "install_command" in error &&
    error.install_command
  const installCommand =
    command && command.trim() && !/\p{Cc}/u.test(command) ? command : undefined
  const upgradeCommand = hostVersionMismatch?.upgrade_command
  const canUpgrade = upgradeCommand && !/\p{Cc}/u.test(upgradeCommand)
  const prepareDesktopCommand = (command: string) => {
    if (canOpenTerminal)
      workspace.openDesktopInstallTerminal(executorID, command)
    else
      void copyText(command).then(
        () => notifySuccess(t("common.copy.success")),
        (error) => notifyFailure(error, t)
      )
  }
  const workerLoadFailed =
    code === "worker-init-failed" || code === "wasm-load-failed"
  // 3. 独立光标缺失、太小或透明时，触摸板在本地点击位置画默认箭头。
  const showDefaultCursor =
    screen?.separateCursor &&
    !readOnly &&
    touchpadPointer &&
    !cursorImage?.readableOnTouchpad
  const overlayCursor = showDefaultCursor ? undefined : cursorImage
  const fit =
    screen &&
    Math.min(viewSize.width / screen.width, viewSize.height / screen.height) *
      zoom.scale
  const remotePointer =
    showsScreen &&
    (readOnly || !isPointerInside) &&
    displayedPointer &&
    (overlayCursor || showDefaultCursor) &&
    fit
      ? {
          x:
            viewSize.width / 2 +
            zoom.x +
            (displayedPointer.x - screen.width / 2) * fit,
          y:
            viewSize.height / 2 +
            zoom.y +
            (displayedPointer.y - screen.height / 2) * fit,
        }
      : undefined
  return (
    <div className="flex size-full min-w-0 flex-col overflow-hidden">
      <DesktopToolbar
        session={session}
        executorID={executorID}
        compact={viewSize.width < 420}
        readOnly={readOnly}
        onKeyCombination={(keys) => sendKeys(keys, false)}
        screen={phase === "connected" ? screen : undefined}
        onOpenKeyboard={() => {
          keyboardRef.current?.focus({ preventScroll: true })
          setKeyboardOpen(true)
        }}
      />
      <div
        ref={viewRef}
        className="relative min-h-0 flex-1 overflow-hidden bg-muted/30"
        onPointerEnter={(event) => {
          setPointerInside(event.pointerType === "mouse")
        }}
        onPointerMove={(event) =>
          setPointerInside(event.pointerType === "mouse")
        }
        onPointerLeave={() => setPointerInside(false)}
      >
        <div
          ref={surfaceRef}
          role="img"
          aria-label={t("workspace.desktop.canvas", executor)}
          className={cn(
            "absolute inset-0 size-full touch-none",
            !showsScreen && "invisible"
          )}
          style={{
            transform: `translate(${zoom.x}px, ${zoom.y}px) scale(${zoom.scale})`,
            cursor:
              !readOnly && cursorImage?.fits
                ? `url(${cursorImage.url}) ${cursorImage.hotX} ${cursorImage.hotY}, default`
                : "default",
          }}
        />
        {showsScreen && (
          <div className="pointer-events-none absolute inset-x-2 top-2 z-10 flex items-start gap-2">
            <div className="flex min-w-0 flex-col items-start gap-2">
              {hostVersionMismatch && (
                <div className="flex max-w-full items-start gap-2 border bg-background py-1 pr-1 pl-3">
                  <div className="flex min-w-0 flex-wrap items-start gap-x-2">
                    <p
                      role="status"
                      className="min-w-0 flex-1 basis-[min(32ch,100%)] py-2.5 text-ui wrap-anywhere"
                    >
                      {canUpgrade
                        ? t("workspace.desktop.hostVersionNotice", executor)
                        : t("workspace.desktop.hostVersionManual")}
                    </p>
                    {canUpgrade && (
                      <Button
                        variant="secondary"
                        className="pointer-events-auto h-10 shrink-0 rounded-none text-ui"
                        onClick={() => prepareDesktopCommand(upgradeCommand)}
                      >
                        {canOpenTerminal
                          ? t("workspace.desktop.upgradeHost")
                          : t("workspace.desktop.copyUpgradeCommand")}
                      </Button>
                    )}
                  </div>
                  <Button
                    variant="ghost"
                    size="icon"
                    className="pointer-events-auto size-10 shrink-0 rounded-none"
                    aria-label={t("workspace.desktop.dismissHostVersionNotice")}
                    onClick={() => session.dismissHostVersionMismatch()}
                  >
                    <XIcon />
                  </Button>
                </div>
              )}
            </div>
            <DesktopStreamInfo session={session} screen={screen} />
          </div>
        )}
        {remotePointer && overlayCursor ? (
          <img
            src={overlayCursor.url}
            alt=""
            data-remote-pointer
            className="pointer-events-none absolute max-w-none"
            style={{
              left: remotePointer.x - overlayCursor.hotX,
              top: remotePointer.y - overlayCursor.hotY,
            }}
          />
        ) : remotePointer && showDefaultCursor ? (
          <svg
            aria-hidden="true"
            data-remote-pointer
            viewBox="0 0 16 16"
            className="pointer-events-none absolute size-6"
            style={{ left: remotePointer.x - 1.5, top: remotePointer.y - 1.5 }}
          >
            <path
              d="M1 1v11l3-3 3 6 2-1-3-6h5z"
              fill="black"
              stroke="white"
              strokeLinejoin="round"
            />
          </svg>
        ) : null}
        <textarea
          ref={keyboardRef}
          className="pointer-events-none absolute top-0 left-0 size-px resize-none text-title opacity-0"
          aria-label={t("workspace.desktop.keyboard")}
          readOnly={readOnly}
          tabIndex={-1}
          autoComplete="off"
          spellCheck={false}
          autoCapitalize="off"
          autoCorrect={
            inputMethod === "remote" && screen?.physicalKeys ? "off" : undefined
          }
          onBlur={closeKeyboard}
        />
        {!showsScreen && (
          <div className="absolute inset-0 flex overflow-auto">
            {phase === "disconnected" ? (
              <Empty className="m-auto flex-none gap-4 p-3">
                <EmptyHeader
                  role="alert"
                  className="w-full max-w-xl min-w-0 gap-1"
                >
                  <EmptyTitle className="text-section wrap-anywhere">
                    {workerLoadFailed
                      ? t("workspace.desktop.workerLoadFailed")
                      : t(errorCopy.title, executor)}
                  </EmptyTitle>
                  {!workerLoadFailed &&
                    (installCommand || "hint" in errorCopy) && (
                      <EmptyDescription className="text-caption wrap-anywhere color-subtle">
                        {installCommand
                          ? canOpenTerminal
                            ? t("workspace.desktop.installHint", executor)
                            : t("workspace.desktop.copyInstallHint", executor)
                          : "hint" in errorCopy && t(errorCopy.hint, executor)}
                      </EmptyDescription>
                    )}
                  {error?.message && (
                    <p className="mt-2 max-w-full text-caption wrap-anywhere whitespace-pre-wrap color-muted select-text">
                      {error.message}
                    </p>
                  )}
                </EmptyHeader>
                {error && (
                  <EmptyContent className="flex-row flex-wrap justify-center gap-2">
                    {installCommand && "install" in errorCopy && (
                      <Button
                        className="text-ui"
                        onClick={() => prepareDesktopCommand(installCommand)}
                      >
                        {canOpenTerminal ? (
                          <TerminalIcon data-icon="inline-start" />
                        ) : (
                          <CopyIcon data-icon="inline-start" />
                        )}
                        {canOpenTerminal
                          ? t(errorCopy.install)
                          : t("workspace.desktop.copyInstallCommand")}
                      </Button>
                    )}
                    <Button
                      variant="outline"
                      className="text-ui"
                      onClick={() =>
                        workerLoadFailed
                          ? window.location.reload()
                          : session.reconnect()
                      }
                    >
                      <RefreshCwIcon data-icon="inline-start" />
                      {workerLoadFailed
                        ? t("workspace.desktop.refreshPage")
                        : errorCode === "connection_lost"
                          ? t("workspace.desktop.reconnect")
                          : t("common.actions.retry")}
                    </Button>
                  </EmptyContent>
                )}
              </Empty>
            ) : (
              <DesktopConnecting key={phase} showHint={phase === "attaching"} />
            )}
          </div>
        )}
      </div>
      {mobile && keyboardOpen && !readOnly && phase === "connected" && (
        <MobileRemoteKeys
          canSend
          isSending={() =>
            session.$phase.get() === "connected" && !session.$readOnly.get()
          }
          onHide={closeKeyboard}
          sendDirection={(direction) =>
            sendKeys([
              `Arrow${direction[0].toUpperCase()}${direction.slice(1)}`,
            ])
          }
          beforeDirection={[
            ["Escape", "Esc"],
            ["Tab", "Tab"],
            ["Control", "Ctrl"],
          ].map(mobileKeyButton)}
          afterDirection={[
            ["Alt", "Alt"],
            ["Meta", "Super"],
          ].map(mobileKeyButton)}
          moreKeys={
            <>
              <Button
                variant="ghost"
                aria-label={t("workspace.terminal.paste")}
                onClick={() => {
                  const modifiers = pendingModifiers.get()
                  updateModifiers([])
                  session.pasteFromClipboard(
                    "v",
                    true,
                    [...heldKeys.values()],
                    modifiers
                  )
                }}
              >
                <ClipboardPasteIcon />
              </Button>
              {desktopMobileKeys.map(({ key, label }) => (
                <Button
                  key={key}
                  variant="ghost"
                  className="text-code"
                  onClick={() => sendKeys([key])}
                >
                  {label}
                </Button>
              ))}
              {keyCombinations.map(({ label, keys }) => (
                <Button
                  key={label}
                  variant="ghost"
                  className="text-code"
                  onClick={() => sendKeys(keys, false)}
                >
                  {label}
                </Button>
              ))}
            </>
          }
        />
      )}
    </div>
  )
}

// 等待首帧，十秒后提示检查远端屏幕共享。
function DesktopConnecting({ showHint }: { showHint: boolean }) {
  const { t } = useTranslation()
  const [waiting, setWaiting] = useState(false)
  useEffect(() => {
    if (!showHint) return
    const timer = setTimeout(() => setWaiting(true), 10_000)
    return () => clearTimeout(timer)
  }, [showHint])
  return (
    <Empty className="p-3">
      <LatticeLoader
        className="color-muted"
        aria-label={t("workspace.desktop.connecting")}
      />
      <EmptyDescription className="max-w-sm text-caption" role="status">
        {t(
          waiting && showHint
            ? "workspace.desktop.noPicture"
            : "workspace.desktop.connecting"
        )}
      </EmptyDescription>
    </Empty>
  )
}

// 把会话里的光标图换成可用在样式里的地址；隐藏的空光标没有图。
function useCursorImage(session: RemoteDesktopSession) {
  const [image, setImage] = useState<{
    url: string
    hotX: number
    hotY: number
    fits: boolean
    readableOnTouchpad: boolean
  }>()
  useEffect(
    () =>
      session.$cursor.subscribe((cursor) => {
        if (!cursor?.image) return setImage(undefined)
        const canvas = document.createElement("canvas")
        canvas.width = cursor.image.width
        canvas.height = cursor.image.height
        canvas.getContext("2d")!.putImageData(cursor.image, 0, 0)
        setImage({
          url: canvas.toDataURL(),
          hotX: cursor.hotX,
          hotY: cursor.hotY,
          fits: canvas.width <= 128 && canvas.height <= 128,
          readableOnTouchpad: cursor.readableOnTouchpad,
        })
      }),
    [session]
  )
  return image
}

// 接收画面上的鼠标、滚轮和触摸以及隐藏文本框的键盘和粘贴，返回画面区域尺寸和本地缩放。
function useDesktopInput(
  session: RemoteDesktopSession,
  viewRef: React.RefObject<HTMLDivElement | null>,
  surfaceRef: React.RefObject<HTMLDivElement | null>,
  keyboardRef: React.RefObject<HTMLTextAreaElement | null>,
  keyboardInput: React.RefObject<{
    mobile: boolean
    sendKeys(keys: (string | number)[]): void
    heldKeys: Map<string, string | number>
    pendingModifiers: { get(): string[]; set(keys: string[]): void }
  }>
) {
  const [viewSize, setViewSize] = useState<Size>({ width: 0, height: 0 })
  const zoom = useStore(session.$viewZoom)
  const [touchpadPointer, setTouchpadPointer] = useState<Point>()
  useEffect(() => {
    const view = viewRef.current!
    const surface = surfaceRef.current!
    const keyboard = keyboardRef.current!
    const events = new AbortController()
    const { signal } = events
    const pressedPointers = new Set<number>()
    const getView = (): DesktopView | undefined => {
      const screen = session.$screen.get()
      if (!screen) return
      const bounds = view.getBoundingClientRect()
      if (bounds.width && bounds.height) return { view: bounds, screen }
    }
    const primaryTouch = matchMedia("(pointer: coarse)")
    const gestures = new TouchGestures(getView, {
      mode:
        $desktopTouchMode.get() ||
        (primaryTouch.matches ? "touchpad" : "direct"),
      getPointer: session.$pointer.get,
      supportsNativeTouch: () => session.$screen.get()?.nativeTouch,
      isReadOnly: () =>
        session.$readOnly.get() || session.$phase.get() !== "connected",
      takeModifiers: () => {
        const pending = keyboardInput.current.pendingModifiers
        const keys = pending.get()
        pending.set([])
        return keys
      },
    })
    gestures.zoom = session.$viewZoom.get()
    const sendTouch = (inputs: DesktopInput[]) => {
      for (const input of inputs) session.send(input, "touch")
    }
    let tapTimer: number | undefined
    const syncTouch = () => {
      session.$viewZoom.set(gestures.zoom)
      setTouchpadPointer(gestures.pointer)
      reportOutputView()
      clearTimeout(tapTimer)
      const deadline = gestures.tapReleaseAt
      if (deadline !== undefined)
        tapTimer = window.setTimeout(
          () => sendTouch(gestures.expireTap(deadline)),
          Math.max(0, deadline - performance.now())
        )
    }
    const cancelTouch = () => {
      sendTouch(gestures.cancel())
      syncTouch()
    }
    const changeTouchMode = () => {
      sendTouch(
        gestures.setMode(
          $desktopTouchMode.get() ||
            (primaryTouch.matches ? "touchpad" : "direct")
        )
      )
      syncTouch()
    }
    const stopTouchMode = $desktopTouchMode.listen(changeTouchMode)
    const stopReadOnly = session.$readOnly.listen(() => {
      gestures.pointer = undefined
      cancelTouch()
      clearKeyboard()
    })
    const stopPhase = session.$phase.listen((phase) => {
      clearKeyboard()
      if (phase !== "connected") {
        gestures.pointer = undefined
        cancelTouch()
      }
    })
    const stopScreen = session.$screen.listen((screen, before) => {
      if (!before || !screen || !gestures.pointer) return
      if (before.width === screen.width && before.height === screen.height)
        return
      gestures.pointer = {
        x: (gestures.pointer.x * screen.width) / before.width,
        y: (gestures.pointer.y * screen.height) / before.height,
      }
      setTouchpadPointer(gestures.pointer)
    })
    primaryTouch.addEventListener("change", changeTouchMode, { signal })
    window.addEventListener("blur", cancelTouch, { signal })
    session.setBeforeKeyboardInput(() => {
      if (gestures.tapReleaseAt === undefined) return
      sendTouch(gestures.releasePendingTap())
      syncTouch()
    })
    let lastTouch: ReturnType<typeof point>
    let keyboardPan = 0
    const reportOutputView = () => {
      const { width, height } = view.getBoundingClientRect()
      session.setOutputView(
        keyboardInput.current.mobile && document.activeElement === keyboard
          ? undefined
          : { width, height },
        devicePixelRatio,
        gestures.zoom.scale,
        pressedPointers.size > 0
      )
    }
    window.addEventListener("resize", reportOutputView, { signal })
    window.addEventListener(
      "blur",
      () => {
        pressedPointers.clear()
        reportOutputView()
      },
      { signal }
    )
    const observer = new ResizeObserver(() => {
      const { width, height } = view.getBoundingClientRect()
      setViewSize({ width, height })
      if (!width || !height) {
        cancelTouch()
        return
      }
      // 1. 键盘占掉画面底部时让最近触点露出，收起时恢复原平移。
      const target = getView()
      if (target && gestures.pointer) {
        gestures.centerView(target)
        keyboardPan = 0
      } else if (keyboardInput.current.mobile) {
        const y = gestures.zoom.y - keyboardPan
        const screen = session.$screen.get()
        keyboardPan = 0
        if (document.activeElement === keyboard && lastTouch && screen) {
          const scale =
            Math.min(width / screen.width, height / screen.height) *
            gestures.zoom.scale
          const touchY =
            height / 2 +
            y +
            ((lastTouch.y * screen.height) / lastTouch.frameSize.height -
              screen.height / 2) *
              scale
          keyboardPan = Math.max(8, Math.min(height - 8, touchY)) - touchY
        }
        gestures.zoom = { ...gestures.zoom, y: y + keyboardPan }
      } else gestures.zoom = { scale: 1, x: 0, y: 0 }
      session.$viewZoom.set(gestures.zoom)
      reportOutputView()
    })
    observer.observe(view)

    // 2. 转发鼠标按钮和移动。
    const point = (event: MouseEvent, clamp = false) => {
      const target = getView()
      if (!target) return
      const position = getDesktopPoint(
        target.view,
        target.screen,
        gestures.zoom,
        event.clientX,
        event.clientY,
        clamp
      )
      return (
        position && {
          ...position,
          frameSize: {
            width: target.screen.width,
            height: target.screen.height,
          },
        }
      )
    }
    // DOM 的按键位是左、右、中，远端是左、中、右。
    const getButtons = ({ buttons }: MouseEvent) =>
      (buttons & 1 ? leftButton : 0) |
      (buttons & 4 ? middleButton : 0) |
      (buttons & 2 ? rightButton : 0)
    const pointer = (event: PointerEvent) => {
      const down = event.type === "pointerdown"
      if (down) pressedPointers.add(event.pointerId)
      else if (event.type !== "pointermove")
        pressedPointers.delete(event.pointerId)
      if (event.type !== "pointermove") reportOutputView()
      if (event.pointerType === "touch" || event.pointerType === "pen") {
        if (down) {
          if (document.activeElement === keyboard) event.preventDefault()
          lastTouch = point(event)
          surface.setPointerCapture(event.pointerId)
        }
        sendTouch(gestures.handle(event, event.timeStamp))
        syncTouch()
        return
      }
      if (event.type === "lostpointercapture") return
      if (down) {
        cancelTouch()
        event.preventDefault()
        keyboard.focus({ preventScroll: true })
      }
      const position = point(
        event,
        !down && surface.hasPointerCapture(event.pointerId)
      )
      if (!position) return
      if (down) surface.setPointerCapture(event.pointerId)
      session.send({
        kind: "mouse",
        x: position.x,
        y: position.y,
        buttons: getButtons(event),
      })
    }
    for (const kind of [
      "pointerdown",
      "pointerup",
      "pointermove",
      "pointercancel",
      "lostpointercapture",
    ] as const)
      surface.addEventListener(kind, pointer, { signal })
    surface.addEventListener("contextmenu", (event) => event.preventDefault(), {
      signal,
    })
    // 3. 浏览器没有滚轮结束事件；静止后结束像素滚动，不生成惯性。
    let wheelEnd: ReturnType<typeof setTimeout> | undefined
    let wheelScroll: DesktopScroll | undefined
    const endWheel = () => {
      clearTimeout(wheelEnd)
      if (wheelScroll) session.send({ ...wheelScroll, dx: 0, dy: 0, end: true })
      wheelScroll = undefined
    }
    surface.addEventListener(
      "wheel",
      (event) => {
        const position = point(event)
        if (!position) return
        event.preventDefault()
        const lines = event.deltaMode === WheelEvent.DOM_DELTA_LINE
        const pages = event.deltaMode === WheelEvent.DOM_DELTA_PAGE
        const deltaY = event.deltaY * (pages ? view.clientHeight : 1)
        if (event.ctrlKey) {
          endWheel()
          gestures.zoomByWheel(
            { x: event.clientX, y: event.clientY },
            deltaY * (lines ? 16 : 1)
          )
          syncTouch()
          return
        }
        const deltaX = event.deltaX * (pages ? view.clientWidth : 1)
        const horizontal = event.shiftKey && deltaX === 0
        const input: DesktopScroll = {
          kind: "scroll",
          ...position,
          buttons: getButtons(event),
          unit: lines || pages ? 2 : 1,
          dx:
            (horizontal ? event.deltaY : event.deltaX) *
            (pages ? 120 : lines ? 40 : 1),
          dy: (horizontal ? 0 : event.deltaY) * (pages ? 120 : lines ? 40 : 1),
          pixelsPerDetent: 100,
        }
        if (input.unit === 2) endWheel()
        session.send(input)
        if (input.unit === 1 && (input.dx || input.dy)) {
          clearTimeout(wheelEnd)
          wheelScroll = input
          wheelEnd = setTimeout(endWheel, 100)
        }
      },
      { signal, passive: false }
    )

    // 4. 松开时沿用按下时记录的键名或物理键位。
    const { heldKeys } = keyboardInput.current
    const isMac = /Mac|iP(hone|ad|od)/.test(navigator.platform)
    const pasteKey = () =>
      [...heldKeys.values()].includes("Shift") ? "V" : "v"
    let keyboardState: DesktopKeyboardState = {}
    const dispatch = (input: DesktopKeyboardEvent) => {
      if (session.$readOnly.get()) return
      const { sendKeys, pendingModifiers } = keyboardInput.current
      const action = getDesktopKeyboardAction(
        keyboardState,
        input,
        !!pendingModifiers.get().length,
        session.usesRemoteIME()
      )
      if (!action) return
      if ("event" in input && input.kind !== "input")
        input.event.preventDefault()
      if (
        (action.kind === "hold" || action.kind === "physical") &&
        input.kind === "keydown"
      ) {
        const { code, repeat } = input.event
        const held = heldKeys.get(code)
        if (held !== undefined)
          return session.send(getDesktopKeyInput(held, true))
        if (action.kind === "physical") {
          if (repeat) return
          if (pendingModifiers.get().length && action.value < 224)
            return sendKeys([action.value])
        }
        heldKeys.set(code, action.value)
        session.send(getDesktopKeyInput(action.value, true))
      } else if (action.kind === "tap") sendKeys([action.value])
      else if (typeof action.value === "string") {
        const pending = pendingModifiers.get()
        pendingModifiers.set([])
        const inputs = session.usesRemoteIME()
          ? getDesktopPhysicalTextInputs(
              action.value,
              [...heldKeys.values()].filter((key) => typeof key === "number"),
              pending
            )
          : getDesktopTextInputs(action.value, heldKeys)
        for (const textInput of inputs) session.send(textInput)
      }
    }
    const key = (event: KeyboardEvent) => {
      if (session.$readOnly.get()) return
      event.stopPropagation()
      if (event.type === "keyup") {
        if (!heldKeys.has(event.code)) return
        event.preventDefault()
        for (const input of releaseDesktopKey(heldKeys, event.code, isMac))
          session.send(input)
        return
      }
      if (
        !keyboardState.composing &&
        !event.isComposing &&
        event.keyCode !== 229 &&
        event.code === "KeyV" &&
        !event.altKey &&
        (event.ctrlKey || (isMac && event.metaKey))
      ) {
        // 系统自己的粘贴快捷键交给 paste 事件；macOS 上 Ctrl+V 不触发它。
        if (!isMac || event.metaKey) return
        event.preventDefault()
        session.pasteFromClipboard(pasteKey(), false)
        return
      }
      dispatch({ kind: "keydown", event })
    }
    keyboard.addEventListener("keydown", key, { signal })
    keyboard.addEventListener("keyup", key, { signal })
    keyboard.addEventListener(
      "paste",
      (event) => {
        event.preventDefault()
        event.stopPropagation()
        const data = event.clipboardData
        const files = Array.from(data?.files ?? [])
        const image = files.find((file) => file.type.startsWith("image/"))
        const unreadableImage =
          !image &&
          Array.from(data?.items ?? []).some(
            (item) => item.kind === "file" && item.type.startsWith("image/")
          )
        session.send({
          kind: "paste",
          key: pasteKey(),
          physical: session.usesRemoteIME(),
          text: data?.getData("text/plain"),
          image,
          clipboardError: unreadableImage
            ? "readClipboard"
            : files.some((file) => !file.type.startsWith("image/"))
              ? "files"
              : undefined,
        })
      },
      { signal }
    )
    const resetKeyboard = () => {
      keyboard.value = keyboardInput.current.mobile ? keyboardPlaceholder : ""
      keyboard.setSelectionRange(keyboard.value.length, keyboard.value.length)
    }
    const clearKeyboard = () => {
      heldKeys.clear()
      keyboardState = {}
      keyboardInput.current.pendingModifiers.set([])
      resetKeyboard()
    }
    const stopInputMethod = $desktopInputMethod.listen(clearKeyboard)
    window.addEventListener(
      "blur",
      () => {
        clearKeyboard()
        session.releaseAll()
      },
      { signal }
    )
    keyboard.addEventListener(
      "beforeinput",
      (event) => {
        dispatch({ kind: "beforeinput", event, text: "" })
        if (event.defaultPrevented) resetKeyboard()
      },
      { signal }
    )
    keyboard.addEventListener(
      "input",
      (event) => {
        const input = event as InputEvent
        dispatch({
          kind: "input",
          event: input,
          text: keyboard.value.replaceAll(keyboardPlaceholder, ""),
        })
        if (!keyboardState.composing && !input.isComposing) resetKeyboard()
      },
      { signal }
    )
    keyboard.addEventListener(
      "compositionstart",
      () => dispatch({ kind: "compositionstart", text: "" }),
      { signal }
    )
    keyboard.addEventListener(
      "compositionend",
      (event) => {
        dispatch({ kind: "compositionend", text: event.data })
        resetKeyboard()
      },
      { signal }
    )
    keyboard.addEventListener(
      "focus",
      () => {
        resetKeyboard()
        session.setFocused(true)
        if (keyboardInput.current.mobile) {
          gestures.setKeyboardFocused(true)
          session.$viewZoom.set(gestures.zoom)
        }
      },
      {
        signal,
      }
    )
    keyboard.addEventListener(
      "blur",
      () => {
        clearKeyboard()
        gestures.setKeyboardFocused(false)
        cancelTouch()
        session.setFocused(false)
      },
      { signal }
    )
    return () => {
      observer.disconnect()
      events.abort()
      clearTimeout(tapTimer)
      endWheel()
      sendTouch(gestures.cancel())
      stopTouchMode()
      stopReadOnly()
      stopPhase()
      stopScreen()
      stopInputMethod()
      session.setBeforeKeyboardInput()
      session.setFocused(false)
    }
  }, [session, viewRef, surfaceRef, keyboardRef, keyboardInput])
  return { viewSize, zoom, touchpadPointer }
}

// 带提示的工具栏图标按钮，禁用时仍可悬停。
export function ToolbarButton({
  label,
  tooltip = label,
  disabled,
  ...props
}: { label: string; tooltip?: string } & ComponentProps<
  typeof TooltipTrigger
>) {
  return (
    <Tooltip>
      <TooltipTrigger
        delay={600}
        aria-label={label}
        {...props}
        render={
          <Button
            type="button"
            variant="ghost"
            size={props["aria-pressed"] ? "default" : "icon"}
            className={cn(
              "color-subtle hover:text-current aria-disabled:opacity-50 aria-expanded:text-current aria-pressed:bg-accent aria-pressed:text-foreground",
              props["aria-pressed"] ? "gap-2 text-ui" : "w-7"
            )}
            disabled={disabled}
            focusableWhenDisabled
          />
        }
      />
      <TooltipContent side="top" className="text-caption">
        {tooltip}
      </TooltipContent>
    </Tooltip>
  )
}

// 只读开关、分辨率、组合键和手机的文本输入；窄面板把分辨率和组合键收进「更多」。
const codecNames = {
  h264: "H.264",
  h265: "H.265",
  av1: "AV1",
  vp8: "VP8",
  vp9: "VP9",
}

function DesktopStreamInfo({
  session,
  screen,
}: {
  session: RemoteDesktopSession
  screen: Size
}) {
  const { t } = useTranslation()
  const info = useStore(session.$streamInfo)
  if (!info) return null
  const mode = info.codec
    ? t(
        info.mode === "partialVideo"
          ? "workspace.desktop.partialVideo"
          : "workspace.desktop.video",
        { codec: codecNames[info.codec] }
      )
    : info.mode === "jpeg"
      ? "JPEG"
      : t("workspace.desktop.lossless")
  const kbps = (info.bytes * 8) / 1000
  return (
    <div className="ms-auto shrink-0 bg-background/85 px-2 py-1 text-caption tabular-nums">
      <div>{mode}</div>
      <div>
        {screen.width}×{screen.height}
      </div>
      <div>
        {t("workspace.desktop.framesPerSecond", { count: info.frames })}
      </div>
      <div>
        {kbps >= 1000
          ? `${(kbps / 1000).toFixed(1)} Mbps`
          : `${Math.round(kbps)} kbps`}
      </div>
      <div>
        {t("workspace.desktop.totalMegabytes", {
          count: Math.round(info.totalBytes / 1_000_000),
        })}
      </div>
    </div>
  )
}

function DesktopToolbar({
  session,
  executorID,
  compact,
  readOnly,
  screen,
  onOpenKeyboard,
  onKeyCombination,
}: {
  session: RemoteDesktopSession
  executorID: string
  compact: boolean
  readOnly: boolean
  screen:
    | (Size & {
        canResize: boolean
        canSetOutputSize?: boolean
        canSetPictureLatency?: boolean
        canSetColorDepth?: boolean
      })
    | undefined
  onOpenKeyboard(): void
  onKeyCombination(keys: string[]): void
}) {
  const { t } = useTranslation()
  const mobile = useIsMobile()
  const savedTouchMode = useStore($desktopTouchMode)
  const inputMethod = useStore($desktopInputMethod)
  const scrollDirection = useStore($desktopScrollDirection)
  const [touchDevice, setTouchDevice] = useState(() => ({
    available: matchMedia("(any-pointer: coarse)").matches,
    primary: matchMedia("(pointer: coarse)").matches,
  }))
  useEffect(() => {
    const anyTouch = matchMedia("(any-pointer: coarse)")
    const primaryTouch = matchMedia("(pointer: coarse)")
    const update = () =>
      setTouchDevice({
        available: anyTouch.matches,
        primary: primaryTouch.matches,
      })
    anyTouch.addEventListener("change", update)
    primaryTouch.addEventListener("change", update)
    return () => {
      anyTouch.removeEventListener("change", update)
      primaryTouch.removeEventListener("change", update)
    }
  }, [])
  const [resolutionOpen, setResolutionOpen] = useState(false)
  const disabled = !screen || readOnly
  const [resolutionError, setResolutionError] = useState(false)
  const [resolutionPending, setResolutionPending] = useState(false)
  const displays = useStore(session.$displays)
  const selectedDisplayID = useStore(session.$selectedDisplayID)
  const display =
    displays.length === 1
      ? displays[0]
      : displays.find(({ ID }) => ID === selectedDisplayID)
  const displayModes = useStore(session.$displayModes)
  const encoding = useStore(session.$encoding)
  const codecs = useStore(session.$codecs)
  const videoAvailable = useStore(session.$videoAvailable)
  const showStreamInfo = useStore(session.$showStreamInfo)
  const transferSize = useStore($desktopTransferSize)
  const quality = useStore($desktopQuality)
  const colorDepth = useStore(session.$colorDepth)
  const unscaledSize = useStore(session.$remotePictureSize)
  const viewItems = (
    <>
      <DropdownMenuGroup>
        <DropdownMenuCheckboxItem
          checked={showStreamInfo}
          onCheckedChange={(value) => session.$showStreamInfo.set(value)}
        >
          {t("workspace.desktop.showStreamInfo")}
        </DropdownMenuCheckboxItem>
      </DropdownMenuGroup>
      {screen?.canSetPictureLatency && (
        <>
          <DropdownMenuSeparator />
          <DropdownMenuGroup>
            <DropdownMenuLabel>
              {t("workspace.desktop.quality")}
            </DropdownMenuLabel>
            <DropdownMenuRadioGroup
              value={quality}
              onValueChange={(value) =>
                $desktopQuality.set(value as DesktopQuality)
              }
            >
              <DropdownMenuRadioItem value="balanced">
                {t("workspace.desktop.qualityBalanced")}
              </DropdownMenuRadioItem>
              <DropdownMenuRadioItem value="smooth">
                {t("workspace.desktop.qualitySmooth")}
              </DropdownMenuRadioItem>
              <DropdownMenuRadioItem value="clear">
                {t("workspace.desktop.qualityClear")}
              </DropdownMenuRadioItem>
            </DropdownMenuRadioGroup>
          </DropdownMenuGroup>
        </>
      )}
      {screen?.canSetColorDepth && (
        <>
          <DropdownMenuSeparator />
          <DropdownMenuGroup>
            <DropdownMenuLabel>
              {t("workspace.desktop.color")}
            </DropdownMenuLabel>
            <DropdownMenuRadioGroup value={String(colorDepth)}>
              {(
                [
                  [32, "workspace.desktop.colorOriginal"],
                  [16, "workspace.desktop.color16"],
                  [8, "workspace.desktop.colorOffice"],
                  [4, "workspace.desktop.colorEconomy"],
                ] as const
              ).map(([depth, label]) => (
                <DropdownMenuRadioItem
                  key={depth}
                  value={String(depth)}
                  onClick={() => session.setColorDepth(depth)}
                >
                  {t(label)}
                </DropdownMenuRadioItem>
              ))}
            </DropdownMenuRadioGroup>
          </DropdownMenuGroup>
        </>
      )}
      {codecs.length > 0 && (encoding !== "auto" || videoAvailable) && (
        <>
          <DropdownMenuSeparator />
          <DropdownMenuGroup>
            <DropdownMenuLabel>
              {t("workspace.desktop.encoding")}
            </DropdownMenuLabel>
            <DropdownMenuRadioGroup
              value={encoding}
              onValueChange={(value) =>
                session.setEncoding(value as DesktopEncoding)
              }
            >
              <DropdownMenuRadioItem value="auto">
                {t("workspace.desktop.encodingAuto")}
              </DropdownMenuRadioItem>
              {codecs.map((codec) => (
                <DropdownMenuRadioItem key={codec} value={codec}>
                  {codecNames[codec]}
                </DropdownMenuRadioItem>
              ))}
              <DropdownMenuRadioItem value="off">
                {t("workspace.desktop.encodingOff")}
              </DropdownMenuRadioItem>
            </DropdownMenuRadioGroup>
          </DropdownMenuGroup>
        </>
      )}
    </>
  )
  const modes =
    displayModes && displayModes.id === display?.ID ? displayModes.modes : []
  const modeSize = modes.find((mode) => mode.Current)?.PixelSize
  const remoteSize = modeSize
    ? { width: modeSize.X, height: modeSize.Y }
    : unscaledSize
  const hasRemoteResolution = !!(screen?.canResize || modes.length)
  const hasBothSizes = hasRemoteResolution && screen?.canSetOutputSize
  const displayItems = (
    <DropdownMenuGroup>
      {displays.map(({ ID, Name }) => (
        <DropdownMenuItem
          key={ID}
          className="justify-between gap-4"
          onClick={() => session.send({ kind: "display", id: ID })}
        >
          <span className="min-w-0 wrap-anywhere">{Name || ID}</span>
          {ID === selectedDisplayID && <CheckIcon aria-hidden="true" />}
        </DropdownMenuItem>
      ))}
    </DropdownMenuGroup>
  )
  const { common, more } = getDesktopResolutionChoices(modes)
  const contentWidth = "w-max max-w-(--available-width) whitespace-nowrap"
  const resolutionRows = (choices: typeof common) =>
    choices.map((mode) => (
      <DropdownMenuItem
        key={mode.ID}
        disabled={disabled}
        className="justify-between gap-4 tabular-nums"
        aria-current={mode.Current || undefined}
        onClick={() => {
          if (display)
            session.send({
              kind: "displayMode",
              id: display.ID,
              modeID: mode.ID,
            })
        }}
      >
        {mode.PixelSize.X}×{mode.PixelSize.Y}
        {mode.Current && <CheckIcon aria-hidden="true" />}
      </DropdownMenuItem>
    ))
  const remoteDisplayItems = (
    <DropdownMenuGroup>
      {resolutionRows(common)}
      {!!more.length && (
        <DropdownMenuSub>
          <DropdownMenuSubTrigger>
            {t("workspace.desktop.more")}
          </DropdownMenuSubTrigger>
          <DropdownMenuSubContent className={contentWidth}>
            <DropdownMenuGroup>{resolutionRows(more)}</DropdownMenuGroup>
          </DropdownMenuSubContent>
        </DropdownMenuSub>
      )}
      {screen?.canResize && (
        <DropdownMenuItem
          disabled={disabled}
          onClick={() => {
            setResolutionError(false)
            setResolutionOpen(true)
          }}
        >
          {t("workspace.desktop.customResolution")}
        </DropdownMenuItem>
      )}
    </DropdownMenuGroup>
  )
  const transferItems = <DesktopTransferSizeItems remoteSize={remoteSize} />
  const sizeSubmenus = (
    <>
      {hasRemoteResolution && (
        <DropdownMenuSub>
          <DropdownMenuSubValue
            disabled={disabled}
            title={t("workspace.desktop.remoteDisplay")}
            value={remoteSize && `${remoteSize.width}×${remoteSize.height}`}
          />
          <DropdownMenuSubContent className={contentWidth}>
            {remoteDisplayItems}
          </DropdownMenuSubContent>
        </DropdownMenuSub>
      )}
      {screen?.canSetOutputSize && (
        <DropdownMenuSub>
          <DropdownMenuSubValue
            title={t("workspace.desktop.transferSize")}
            value={
              transferSize === "auto"
                ? t("workspace.desktop.transferAutomatic")
                : `${transferSize}%`
            }
          />
          <DropdownMenuSubContent className={contentWidth}>
            {transferItems}
          </DropdownMenuSubContent>
        </DropdownMenuSub>
      )}
    </>
  )
  const combinationItems = (
    <DropdownMenuGroup>
      {keyCombinations.map(({ label, keys }) => (
        <DropdownMenuItem
          key={label}
          disabled={disabled}
          onClick={() => onKeyCombination(keys)}
        >
          {label}
        </DropdownMenuItem>
      ))}
    </DropdownMenuGroup>
  )
  const choiceMenu = (
    title: string,
    current: string,
    value: string,
    options: Record<string, string>,
    select: (choice: string) => void
  ) => (
    <DropdownMenuSub>
      <DropdownMenuSubValue title={title} value={current} />
      <DropdownMenuSubContent className={contentWidth}>
        <DropdownMenuRadioGroup value={value} onValueChange={select}>
          {Object.entries(options).map(([id, label]) => (
            <DropdownMenuRadioItem key={id} value={id}>
              {label}
            </DropdownMenuRadioItem>
          ))}
        </DropdownMenuRadioGroup>
      </DropdownMenuSubContent>
    </DropdownMenuSub>
  )
  const scrollLabels = {
    default: t("workspace.desktop.scrollDefault"),
    reverse: t("workspace.desktop.scrollReverse"),
  }
  const inputSubmenus = (
    <>
      {choiceMenu(
        t("workspace.desktop.inputMethod"),
        inputMethod === "remote"
          ? t("workspace.desktop.remoteIMEShort")
          : t("workspace.desktop.localIMEShort"),
        inputMethod,
        {
          local: t("workspace.desktop.localIME"),
          remote: t("workspace.desktop.remoteIME"),
        },
        (value) =>
          $desktopInputMethod.set(value === "remote" ? "remote" : "local")
      )}
      {choiceMenu(
        t("workspace.desktop.scrollDirection"),
        scrollLabels[scrollDirection],
        scrollDirection,
        scrollLabels,
        (value) =>
          $desktopScrollDirection.set(
            value === "reverse" ? "reverse" : "default"
          )
      )}
    </>
  )
  const menus = [
    {
      label: t("workspace.desktop.view"),
      fitContent: true,
      Icon: InfoIcon,
      items: viewItems,
      disabled: false,
    },
    ...(screen && displays.length > 1
      ? [
          {
            disabled,
            label: t("workspace.desktop.display"),
            Icon: MonitorIcon,
            items: displayItems,
          },
        ]
      : []),
    ...(!compact && screen && (hasRemoteResolution || screen.canSetOutputSize)
      ? [
          {
            disabled: disabled && !screen.canSetOutputSize,
            label: t("workspace.desktop.resolution"),
            fitContent: true,
            Icon: ScanIcon,
            items: hasBothSizes ? (
              <DropdownMenuGroup>{sizeSubmenus}</DropdownMenuGroup>
            ) : hasRemoteResolution ? (
              remoteDisplayItems
            ) : (
              transferItems
            ),
          },
        ]
      : []),
    {
      disabled: compact && disabled,
      label: t("workspace.desktop.keys"),
      Icon: CommandIcon,
      fitContent: !compact,
      before: compact ? inputSubmenus : undefined,
      items: compact ? (
        combinationItems
      ) : (
        <>
          <DropdownMenuGroup>{inputSubmenus}</DropdownMenuGroup>
          <DropdownMenuSeparator />
          {combinationItems}
        </>
      ),
    },
  ]
  return (
    <div className="flex h-11 shrink-0 items-center justify-end gap-1 border-b px-2">
      <ToolbarButton
        label={t("workspace.desktop.readOnly")}
        tooltip={
          readOnly
            ? t("workspace.desktop.readOnlyOn")
            : t("workspace.desktop.readOnlyOff")
        }
        aria-pressed={readOnly}
        onClick={() => session.$readOnly.set(!readOnly)}
      >
        <EyeIcon strokeWidth={1.75} />
        {readOnly && t("workspace.desktop.readOnly")}
      </ToolbarButton>
      {!compact &&
        menus.map(({ label, Icon, items, disabled, fitContent }) => (
          <DropdownMenu key={label}>
            <DropdownMenuTrigger
              disabled={disabled}
              render={<ToolbarButton label={label} disabled={disabled} />}
            >
              <Icon strokeWidth={1.75} />
            </DropdownMenuTrigger>
            <DropdownMenuContent
              align="end"
              className={fitContent ? contentWidth : undefined}
            >
              {items}
            </DropdownMenuContent>
          </DropdownMenu>
        ))}
      {mobile && (
        <ToolbarButton
          label={t("workspace.desktop.keyboard")}
          disabled={disabled}
          onClick={onOpenKeyboard}
        >
          <KeyboardIcon strokeWidth={1.75} />
        </ToolbarButton>
      )}
      {(compact || touchDevice.available) && (
        <DropdownMenu>
          <DropdownMenuTrigger
            render={<ToolbarButton label={t("workspace.desktop.more")} />}
          >
            <MoreHorizontalIcon strokeWidth={1.75} />
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" className="min-w-48">
            <DropdownMenuGroup>
              {compact &&
                menus.map(({ label, items, disabled, fitContent, before }) => (
                  <Fragment key={label}>
                    {before}
                    <DropdownMenuSub>
                      <DropdownMenuSubTrigger disabled={disabled}>
                        {label}
                      </DropdownMenuSubTrigger>
                      <DropdownMenuSubContent
                        className={fitContent ? contentWidth : "max-w-40"}
                      >
                        {items}
                      </DropdownMenuSubContent>
                    </DropdownMenuSub>
                  </Fragment>
                ))}
              {compact && sizeSubmenus}
              {touchDevice.available && (
                <DropdownMenuSub>
                  <DropdownMenuSubTrigger>
                    {t("workspace.desktop.touchMode")}
                  </DropdownMenuSubTrigger>
                  <DropdownMenuSubContent>
                    <DropdownMenuRadioGroup
                      value={
                        savedTouchMode ||
                        (touchDevice.primary ? "touchpad" : "direct")
                      }
                      onValueChange={(value) =>
                        $desktopTouchMode.set(value as DesktopTouchMode)
                      }
                    >
                      <DropdownMenuRadioItem value="touchpad">
                        {t("workspace.desktop.touchpad")}
                      </DropdownMenuRadioItem>
                      <DropdownMenuRadioItem value="direct">
                        {t("workspace.desktop.directTouch")}
                      </DropdownMenuRadioItem>
                    </DropdownMenuRadioGroup>
                  </DropdownMenuSubContent>
                </DropdownMenuSub>
              )}
            </DropdownMenuGroup>
          </DropdownMenuContent>
        </DropdownMenu>
      )}
      <Dialog
        open={resolutionOpen}
        onOpenChange={(open) => {
          if (!resolutionPending) setResolutionOpen(open)
        }}
      >
        <DialogContent className="text-body">
          <DialogTitle className="text-section">
            {t("workspace.desktop.resolution")}
          </DialogTitle>
          <form
            className="flex items-end gap-2"
            onSubmit={async (event) => {
              event.preventDefault()
              if (resolutionPending) return
              const form = new FormData(event.currentTarget)
              setResolutionPending(true)
              setResolutionError(false)
              const ok = await session.submitResolution({
                width: Number(form.get("width")),
                height: Number(form.get("height")),
              })
              setResolutionPending(false)
              if (ok) setResolutionOpen(false)
              else if (session.$phase.get() === "connected")
                setResolutionError(true)
            }}
          >
            {(
              [
                ["width", t("workspace.desktop.width")],
                ["height", t("workspace.desktop.height")],
              ] as const
            ).map(([name, label]) => (
              <label key={name} className="flex min-w-0 flex-1 flex-col gap-1">
                <span className="text-ui">{label}</span>
                <Input
                  name={name}
                  type="number"
                  min={1}
                  max={8192}
                  required
                  defaultValue={remoteSize?.[name]}
                  className="text-ui"
                />
              </label>
            ))}
            <Button
              type="submit"
              className="text-ui"
              disabled={resolutionPending || disabled}
            >
              {t("workspace.desktop.apply")}
            </Button>
          </form>
          {resolutionError && (
            <RequestError
              error={
                new Error(
                  t("workspace.desktop.resolutionRejected", {
                    executor: executorID,
                  })
                )
              }
            />
          )}
        </DialogContent>
      </Dialog>
    </div>
  )
}

// 显示传输比例；拖动时只预览，提交时才保存。
function DesktopTransferSizeItems({ remoteSize }: { remoteSize?: Size }) {
  const { t } = useTranslation()
  const saved = useStore($desktopTransferSize)
  const [draft, setDraft] = useState<number>()
  const slider = useRef<HTMLDivElement>(null)
  const automatic = draft === undefined && saved === "auto"
  const percent = draft ?? (saved === "auto" ? 100 : saved)
  const size = remoteSize && getScaledDesktopSize(remoteSize, percent)
  const scaleLabel = t("workspace.desktop.transferScale")
  return (
    <DropdownMenuGroup className="w-56 max-w-full">
      <DropdownMenuRadioGroup value={automatic ? "auto" : "scale"}>
        <DropdownMenuRadioItem
          value="auto"
          closeOnClick={false}
          onClick={() => $desktopTransferSize.set("auto")}
        >
          {t("workspace.desktop.transferAutomatic")}
        </DropdownMenuRadioItem>
        <DropdownMenuRadioItem
          value="scale"
          closeOnClick={false}
          onClick={() => {
            $desktopTransferSize.set(percent)
            slider.current?.querySelector("input")?.focus()
          }}
        >
          {scaleLabel}
          <span className="ms-auto flex shrink-0 gap-2 tabular-nums">
            {percent}%
            {size && (
              <span>
                {size.width}×{size.height}
              </span>
            )}
          </span>
        </DropdownMenuRadioItem>
      </DropdownMenuRadioGroup>
      <Slider
        ref={slider}
        className="px-2"
        thumbLabel={scaleLabel}
        min={20}
        max={100}
        step={5}
        value={percent}
        onValueChange={(value) => setDraft(Number(value))}
        onValueCommitted={(value, { event }) => {
          if (event.type !== "pointercancel" && event.type !== "touchcancel")
            $desktopTransferSize.set(Number(value))
          setDraft(undefined)
        }}
      />
    </DropdownMenuGroup>
  )
}
