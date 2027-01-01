import type { DisplayMode } from "../../generated/desktop/go-desktop"

export type DesktopInput =
  | ({
      kind: "mouse"
      buttons: number
    } & Point)
  | DesktopScroll
  | { kind: "key"; key: string; down: boolean }
  | { kind: "physicalKey"; usage: number; down: boolean }
  | { kind: "text"; text: string }
  | DesktopPaste
  | ({ kind: "resize" } & Size)
  | { kind: "display"; id: string }
  | { kind: "displayMode"; id: string; modeID: string }
  | { kind: "touch"; id: number; phase: 1 | 2; point: Point }
  | { kind: "touch"; id: number; phase: 3 | 4; point?: never }

export type DesktopPasteContent = {
  text?: string
  image?: Blob
  clipboardError?: "files" | "readClipboard"
}

export type DesktopPaste = DesktopPasteContent & {
  kind: "paste"
  key: string
  physical?: boolean
  button?: boolean
  control?: boolean
  textModifiers?: readonly string[]
  read?: Promise<DesktopPasteContent>
}

export type Size = { width: number; height: number }
export type Point = { x: number; y: number }
export type DesktopScroll = Point & {
  kind: "scroll"
  unit: 1 | 2
  dx: number
  dy: number
  buttons: number
  pixelsPerDetent: number
  end?: boolean
}
type FramedPoint = Point & { frameSize: Size }
// 本地显示的缩放倍数和平移的 CSS 像素，只影响面板。
export type ViewZoom = { scale: number; x: number; y: number }
// 画面区域的位置和远端屏幕尺寸。
export type DesktopView = { view: DOMRect; screen: Size }

// DesktopInput.buttons 的位。
export const leftButton = 1
export const middleButton = 2
export const rightButton = 4

const desktopNamedKeys = new Set([
  "Enter",
  "Escape",
  "Tab",
  "Backspace",
  "Delete",
  "Insert",
  "Home",
  "End",
  "PageUp",
  "PageDown",
  "ArrowLeft",
  "ArrowUp",
  "ArrowRight",
  "ArrowDown",
  "Shift",
  "Control",
  "Alt",
  "Meta",
  ...Array.from({ length: 12 }, (_, i) => `F${i + 1}`),
])

// 手指移动超过这么多 CSS 像素才算移动。
const touchSlop = 8
const longPressMs = 500
// 单指滑这么多 CSS 像素算一格滚轮。
const touchPixelsPerTick = 40
const maxZoom = 4

// 把页面坐标换成远端屏幕像素；画面等比缩放居中，黑边返回 undefined，clamp 时落到边缘。
export function getDesktopPoint(
  view: DOMRect,
  screen: Size,
  zoom: ViewZoom,
  x: number,
  y: number,
  clamp = false
): Point | undefined {
  // 1. 按铺满比例和本地缩放算出相对屏幕左上角的像素。
  const scale =
    Math.min(view.width / screen.width, view.height / screen.height) *
    zoom.scale
  if (!scale) return
  const left = (x - view.left - view.width / 2 - zoom.x) / scale
  const top = (y - view.top - view.height / 2 - zoom.y) / scale
  const point = {
    x: Math.floor(left + screen.width / 2),
    y: Math.floor(top + screen.height / 2),
  }
  // 2. 出界时丢弃或落到边缘。
  const inside =
    point.x >= 0 &&
    point.y >= 0 &&
    point.x < screen.width &&
    point.y < screen.height
  if (!inside && !clamp) return
  return {
    x: Math.min(screen.width - 1, Math.max(0, point.x)),
    y: Math.min(screen.height - 1, Math.max(0, point.y)),
  }
}

// 返回要按键名发送的按键；普通可见字符和不认识的键返回 undefined。
export function getDesktopKey(event: KeyboardEvent): string | undefined {
  // 1. 功能键和修饰键直接用名字。
  if (desktopNamedKeys.has(event.key)) return event.key
  if (!event.ctrlKey && !event.altKey && !event.metaKey) return
  // 2. 快捷键的字母数字按物理键取，Shift 按下时保留大写字母。
  const code = /^(?:Key([A-Z])|Digit([0-9]))$/.exec(event.code)
  if (code)
    return code[1]
      ? event.shiftKey
        ? code[1]
        : code[1].toLowerCase()
      : code[2]
  return event.key.length === 1 ? event.key : undefined
}

export type DesktopKeyboardEvent =
  | { kind: "keydown"; event: KeyboardEvent }
  | { kind: "beforeinput" | "input"; event: InputEvent; text: string }
  | { kind: "compositionstart" | "compositionend"; text: string }

export type DesktopKeyboardState = { composing?: boolean; committed?: string }
type DesktopKeyboardAction =
  | {
      kind: "hold" | "tap" | "text" | "commit"
      value: string
    }
  | { kind: "physical"; value: number }

// 实体键在 keydown 处理并阻止默认编辑；虚拟键和输入法走输入事件。
export function getDesktopKeyboardAction(
  state: DesktopKeyboardState,
  input: DesktopKeyboardEvent,
  pending: boolean,
  remoteIME = false
): DesktopKeyboardAction | undefined {
  switch (input.kind) {
    case "compositionstart":
      state.composing = true
      state.committed = undefined
      return
    case "compositionend":
      state.composing = false
      state.committed = input.text || undefined
      if (input.text) return { kind: "commit", value: input.text }
      return
    case "keydown": {
      const { event } = input
      if (remoteIME) {
        const usage = desktopPhysicalUsages.get(event.code)
        if (usage !== undefined) {
          state.committed = undefined
          return { kind: "physical", value: usage }
        }
        // 无物理键位的软键盘事件由 beforeinput/input 提交。
        return
      }
      if (
        state.composing ||
        event.isComposing ||
        event.keyCode === 229 ||
        event.key === "Unidentified"
      )
        return
      state.committed = undefined
      const key = getDesktopKey(event)
      if (key) {
        // 实体修饰键照常按住，待用组合留给下一个非修饰键。
        const modifier =
          key === "Shift" ||
          key === "Control" ||
          key === "Alt" ||
          key === "Meta"
        return { kind: pending && !modifier ? "tap" : "hold", value: key }
      }
      if (event.key.length === 1)
        return { kind: pending ? "tap" : "text", value: event.key }
      return
    }
    case "beforeinput": {
      const { event } = input
      if (state.composing || event.isComposing) return
      const key =
        event.inputType === "deleteContentBackward"
          ? "Backspace"
          : event.inputType === "insertLineBreak" ||
              event.inputType === "insertParagraph"
            ? "Enter"
            : undefined
      if (key) {
        state.committed = undefined
        return { kind: "tap", value: key }
      }
      return
    }
    case "input": {
      if (state.composing || input.event.isComposing) return
      const committed = state.committed
      state.committed = undefined
      if (committed && (input.event.data ?? input.text) === committed) return
      if (input.text)
        return {
          kind: pending && /^[\x20-\x7e]$/.test(input.text) ? "tap" : "text",
          value: input.text,
        }
    }
  }
}

// 用面板记录的实体键生成一次文本提交的操作序列。
export function getDesktopTextInputs(
  text: string,
  heldKeys: ReadonlyMap<string, string | number>
): DesktopInput[] {
  // 1. 只按住 Shift 时临时松开，发完文本恢复同一个远端键。
  const textInput: DesktopInput = { kind: "text", text }
  if (!heldKeys.size) return [textInput]
  for (const key of heldKeys.values()) {
    if (key !== "Shift") return [textInput]
  }
  return [
    { kind: "key", key: "Shift", down: false },
    textInput,
    { kind: "key", key: "Shift", down: true },
  ]
}

// DOM code 对应 USB HID 键盘页；连续键位按组编号。
const desktopPhysicalUsages = new Map<string, number>()
for (const [start, codes] of [
  [4, Array.from("ABCDEFGHIJKLMNOPQRSTUVWXYZ", (c) => `Key${c}`)],
  [30, Array.from("1234567890", (c) => `Digit${c}`)],
  [
    40,
    "Enter Escape Backspace Tab Space Minus Equal BracketLeft BracketRight Backslash - Semicolon Quote Backquote Comma Period Slash CapsLock".split(
      " "
    ),
  ],
  [58, Array.from({ length: 12 }, (_, i) => `F${i + 1}`)],
  [
    70,
    "PrintScreen ScrollLock Pause Insert Home PageUp Delete End PageDown ArrowRight ArrowLeft ArrowDown ArrowUp NumLock NumpadDivide NumpadMultiply NumpadSubtract NumpadAdd NumpadEnter Numpad1 Numpad2 Numpad3 Numpad4 Numpad5 Numpad6 Numpad7 Numpad8 Numpad9 Numpad0 NumpadDecimal IntlBackslash ContextMenu Power NumpadEqual".split(
      " "
    ),
  ],
  [104, Array.from({ length: 12 }, (_, i) => `F${i + 13}`)],
  [127, ["AudioVolumeMute", "AudioVolumeUp", "AudioVolumeDown"]],
  [133, ["NumpadComma"]],
  [135, ["IntlRo", "KanaMode", "IntlYen", "Convert", "NonConvert"]],
  [144, ["Lang1", "Lang2", "Lang3", "Lang4", "Lang5"]],
  [
    224,
    "ControlLeft ShiftLeft AltLeft MetaLeft ControlRight ShiftRight AltRight MetaRight".split(
      " "
    ),
  ],
] as const) {
  codes.forEach((code, i) => {
    if (code !== "-") desktopPhysicalUsages.set(code, start + i)
  })
}

const desktopASCIIKeys = new Map<string, { usage: number; shift: boolean }>()
for (const [start, base, shifted] of [
  [4, "abcdefghijklmnopqrstuvwxyz", "ABCDEFGHIJKLMNOPQRSTUVWXYZ"],
  [30, "1234567890", "!@#$%^&*()"],
  [44, " -=[]\\", " _+{}|"],
  [51, ";'`,./", ':"~<>?'],
] as const) {
  Array.from(base).forEach((c, i) => {
    desktopASCIIKeys.set(c, { usage: start + i, shift: false })
    if (c !== shifted[i])
      desktopASCIIKeys.set(shifted[i], { usage: start + i, shift: true })
  })
}

export function getDesktopKeyInput(
  key: string | number,
  down: boolean
): DesktopInput {
  return typeof key === "number"
    ? { kind: "physicalKey", usage: key, down }
    : { kind: "key", key, down }
}

// macOS 松开 Command 时，为没有 keyup 的其他键补发松开。
export function releaseDesktopKey(
  held: Map<string, string | number>,
  code: string,
  isMac: boolean
): DesktopInput[] {
  const key = held.get(code)
  if (key === undefined) return []
  held.delete(code)
  const remaining = new Set(held.values())
  if (remaining.has(key)) return []
  if (isMac && (key === "Meta" || key === 227 || key === 231)) {
    held.clear()
    return [key, ...remaining].map((value) => getDesktopKeyInput(value, false))
  }
  return [getDesktopKeyInput(key, false)]
}

// 临时按下组合键，已由实体键按住的修饰键保持原样。
export function getDesktopPhysicalChord(
  keys: readonly (string | number)[],
  held: readonly number[] = []
): DesktopInput[] {
  const usages = [
    ...new Set(
      keys.flatMap((key) => {
        if (typeof key === "number") return [key]
        const ascii = desktopASCIIKeys.get(key)
        if (ascii) return ascii.shift ? [225, ascii.usage] : [ascii.usage]
        const usage = desktopPhysicalUsages.get(
          ["Control", "Alt", "Shift", "Meta"].includes(key) ? `${key}Left` : key
        )
        return usage === undefined ? [] : [usage]
      })
    ),
  ].filter(
    (usage) =>
      !held.includes(usage) &&
      !(usage >= 224 && usage <= 227 && held.includes(usage + 4))
  )
  return [
    ...usages.map((usage) => getDesktopKeyInput(usage, true)),
    ...usages.toReversed().map((usage) => getDesktopKeyInput(usage, false)),
  ]
}

// 软键盘字符按美式键位发送；非 ASCII 保留原文，文字发送前临时松键。
export function getDesktopPhysicalTextInputs(
  text: string,
  held: readonly number[],
  pending: readonly string[]
): DesktopInput[] {
  const inputs: DesktopInput[] = []
  let fallback = ""
  const flush = () => {
    if (!fallback) return
    inputs.push(
      ...held.map((usage) => getDesktopKeyInput(usage, false)),
      { kind: "text", text: fallback },
      ...held.map((usage) => getDesktopKeyInput(usage, true))
    )
    fallback = ""
  }
  for (const [index, char] of Array.from(text).entries()) {
    const key = desktopASCIIKeys.get(char)
    if (!key) {
      fallback += char
      continue
    }
    flush()
    const modifiers = index === 0 ? pending : []
    const keepShift = char === " " || key.shift || modifiers.includes("Shift")
    const suspended = keepShift
      ? []
      : held.filter((usage) => usage === 225 || usage === 229)
    inputs.push(
      ...suspended.map((usage) => getDesktopKeyInput(usage, false)),
      ...getDesktopPhysicalChord([...modifiers, char], held),
      ...suspended.map((usage) => getDesktopKeyInput(usage, true))
    )
  }
  flush()
  return inputs
}

export type DesktopTouchMode = "touchpad" | "direct"

type Touch = {
  point: Point
  start: Point
  startedAt: number
  firstMoveAt?: number
}
type Gesture =
  | "press"
  | "drag"
  | "move"
  | "scroll"
  | "pinch"
  | "tap-waiting"
  | "tap-drag-press"
  | "pair-press"
  | "pair-after-move"
  | "pair-tap"
  | "pair-scroll"
  | "consumed"

type TouchOptions = {
  mode?: DesktopTouchMode
  getPointer?: () => Point | undefined
  isReadOnly?: () => boolean
  supportsNativeTouch?: () => boolean | undefined
  takeModifiers?: () => string[]
}

const tapReleaseDelay = 200
const singleFingerPinchDelay = 50
const touchpadGain = 1.5
const distance = (a: Point, b: Point) => Math.hypot(a.x - b.x, a.y - b.y)
const clamp = (n: number, min: number, max: number) =>
  Math.min(max, Math.max(min, n))
const fitScale = ({ view, screen }: DesktopView) =>
  Math.min(view.width / screen.width, view.height / screen.height)
const mouse = ({ x, y }: Point, buttons: number): DesktopInput => ({
  kind: "mouse",
  x,
  y,
  buttons,
})

// 两种触摸模式共用触点、缩放和滚轮；触摸板把单指位移交给远端光标。
export class TouchGestures {
  zoom: ViewZoom = { scale: 1, x: 0, y: 0 }
  pointer?: Point
  tapReleaseAt?: number
  private readonly touches = new Map<number, Touch>()
  private readonly nativeTouchIDs = new Set<number>()
  private gesture: Gesture = "press"
  private lastScroll?: DesktopScroll
  private buttons = 0
  private buttonPoint?: FramedPoint
  private buttonModifiers: string[] = []
  private lastClick?: FramedPoint
  private keyboardFocused = false
  private keepClickVisible = false
  private touchMode: DesktopTouchMode
  private readonly getView: () => DesktopView | undefined
  private readonly options: TouchOptions

  constructor(
    getView: () => DesktopView | undefined,
    options: TouchOptions = {}
  ) {
    this.getView = getView
    this.options = options
    this.touchMode = options.mode ?? "direct"
  }

  setMode(mode: DesktopTouchMode): DesktopInput[] {
    if (this.touchMode === mode) return []
    const inputs = this.cancel()
    this.touchMode = mode
    this.pointer = undefined
    this.lastClick = undefined
    const view = this.getView()
    if (mode === "touchpad" && view) {
      this.seedPointer(view)
      this.centerView(view)
    }
    return inputs
  }

  // 键盘打开时保留最近的点击，收起时恢复追随鼠标。
  setKeyboardFocused(focused: boolean): void {
    if (this.keyboardFocused === focused) return
    this.keyboardFocused = this.keepClickVisible = focused
    const target = this.getView()
    if (target) this.centerView(target)
  }

  cancel(): DesktopInput[] {
    this.touches.clear()
    this.gesture = "consumed"
    const inputs = [...this.releaseButton(), ...this.endScroll()]
    for (const id of this.nativeTouchIDs)
      inputs.push({ kind: "touch", id, phase: 4 })
    this.nativeTouchIDs.clear()
    return inputs
  }

  expireTap(now: number): DesktopInput[] {
    return this.tapReleaseAt !== undefined && now >= this.tapReleaseAt
      ? this.releasePendingTap()
      : []
  }

  // 等待第二次点按期间，键盘输入先结束第一下点按。
  releasePendingTap(): DesktopInput[] {
    if (this.gesture !== "tap-waiting") return []
    this.gesture = "consumed"
    return this.releaseButton()
  }

  handle(event: PointerEvent, now: number): DesktopInput[] {
    const { pointerId, clientX: x, clientY: y, type } = event
    const target = this.getView()
    if (!target) return this.cancel()
    const point = { x, y }
    const touchpad = this.touchMode === "touchpad"
    const readOnly = this.options.isReadOnly?.()
    if (!touchpad && !readOnly && this.options.supportsNativeTouch?.()) {
      if (type === "pointercancel" || type === "lostpointercapture")
        return this.nativeTouchIDs.has(pointerId) ? this.cancel() : []
      if (type === "pointerup")
        return this.nativeTouchIDs.delete(pointerId)
          ? [{ kind: "touch", id: pointerId, phase: 3 }]
          : []
      const down = type === "pointerdown"
      if (!down && !this.nativeTouchIDs.has(pointerId)) return []
      const at = this.directPoint(target, point, !down)
      if (!at) return []
      if (down) {
        this.lastClick = at
        this.nativeTouchIDs.add(pointerId)
      }
      return [
        {
          kind: "touch",
          id: pointerId,
          phase: down ? 1 : 2,
          point: { x: at.x, y: at.y },
        },
      ]
    }
    if (type === "pointerdown") {
      // 1. 第一指开始时初始化触摸板光标；第二指加入时先松开拖拽。
      const inputs = this.expireTap(now)
      if (!this.touches.size) {
        this.gesture =
          this.gesture === "tap-waiting" ? "tap-drag-press" : "press"
        this.tapReleaseAt = undefined
        if (touchpad) this.seedPointer(target)
      } else if (!touchpad) {
        inputs.push(...this.releaseButton(), ...this.endScroll())
        this.gesture = "pinch"
      } else if (this.touches.size === 1) {
        switch (this.gesture) {
          case "press":
          case "move":
          case "drag":
          case "tap-drag-press":
            inputs.push(...this.releaseButton())
            for (const touch of this.touches.values()) {
              touch.start = touch.point
              touch.firstMoveAt = undefined
            }
            this.gesture = readOnly
              ? "pinch"
              : this.gesture === "press"
                ? "pair-press"
                : "pair-after-move"
            break
          case "pair-tap":
            this.gesture = "consumed"
        }
      } else if (
        this.gesture === "pair-press" ||
        this.gesture === "pair-after-move"
      ) {
        this.gesture = "consumed"
      }
      this.touches.set(pointerId, { point, start: point, startedAt: now })
      return inputs
    }
    const touch = this.touches.get(pointerId)
    if (!touch) return []
    if (type === "pointercancel") return this.cancel()
    if (type !== "pointermove") {
      // 2. 松手时结束拖拽、点按或双指轻点。
      this.touches.delete(pointerId)
      if (this.gesture === "scroll" || this.gesture === "pair-scroll")
        return this.endScroll()
      if (this.gesture === "drag") {
        if (!touchpad && this.buttons)
          this.buttonPoint = this.directPoint(target, point, true)
        return this.releaseButton()
      }
      if (readOnly) return []
      if (this.gesture === "tap-drag-press") {
        const at = this.buttonPoint!
        return [mouse(at, 0), mouse(at, leftButton), ...this.releaseButton()]
      }
      if (this.gesture === "press") {
        const button =
          now - touch.startedAt >= longPressMs ? rightButton : leftButton
        const at = touchpad
          ? this.pointerPixel(target.screen)
          : this.directPoint(target, touch.start)
        const pressed = this.pressButton(at, button, target)
        if (touchpad && button === leftButton) {
          this.gesture = "tap-waiting"
          this.tapReleaseAt = now + tapReleaseDelay
          return pressed
        }
        return [...pressed, ...this.releaseButton()]
      }
      if (this.gesture === "pair-press" || this.gesture === "pair-tap") {
        if (
          now - touch.startedAt >= longPressMs ||
          distance(point, touch.start) > touchSlop
        ) {
          this.gesture = "consumed"
        } else if (this.touches.size === 0) {
          return [
            ...this.pressButton(
              this.pointerPixel(target.screen),
              rightButton,
              target
            ),
            ...this.releaseButton(),
          ]
        } else this.gesture = "pair-tap"
      }
      return []
    }
    // 3. 移动时双指在判定后保持同一种手势。
    let previous = touch.point
    touch.point = point
    if (distance(previous, point)) touch.firstMoveAt ??= now
    switch (this.gesture) {
      case "pinch":
      case "pair-press":
      case "pair-after-move":
      case "pair-scroll": {
        if (this.touches.size !== 2) return []
        const other = [...this.touches.values()].find(
          (finger) => finger !== touch
        )!
        return this.movePair(target, touch, other, previous, now)
      }
      case "pair-tap":
        if (distance(point, touch.start) > touchSlop) this.gesture = "consumed"
        return []
      case "consumed":
        return []
    }
    if (readOnly) return []
    // 4. 单指越过阈值后选择拖拽、相对移动或直接滚动。
    let pressed: DesktopInput[] = []
    if (this.gesture === "press" || this.gesture === "tap-drag-press") {
      if (distance(point, touch.start) <= touchSlop) return []
      if (this.gesture === "tap-drag-press") this.gesture = "drag"
      else if (now - touch.startedAt >= longPressMs) {
        this.gesture = "drag"
        pressed = this.pressButton(
          touchpad
            ? this.pointerPixel(target.screen)
            : this.directPoint(target, touch.start),
          leftButton,
          target
        )
      } else this.gesture = touchpad ? "move" : "scroll"
      previous = touch.start
    }
    if (touchpad) {
      const before = this.pointerPixel(target.screen)
      const gain = touchpadGain / (fitScale(target) * this.zoom.scale)
      this.pointer = {
        x: clamp(
          this.pointer!.x + (point.x - previous.x) * gain,
          0,
          target.screen.width - 1
        ),
        y: clamp(
          this.pointer!.y + (point.y - previous.y) * gain,
          0,
          target.screen.height - 1
        ),
      }
      const after = this.pointerPixel(target.screen)
      if (distance(point, previous)) this.keepClickVisible = false
      this.centerView(target)
      if (distance(after, before)) {
        if (this.buttons) this.buttonPoint = after
        pressed.push(mouse(after, this.buttons))
      }
      return pressed
    }
    if (this.gesture === "drag") {
      const at = this.directPoint(target, point, true)
      if (!at) return pressed
      this.buttonPoint = at
      this.buttons = leftButton
      return [...pressed, mouse(at, leftButton)]
    }
    return this.scroll(
      this.directPoint(target, touch.start),
      previous.x - x,
      previous.y - y
    )
  }

  private movePair(
    target: DesktopView,
    touch: Touch,
    other: Touch,
    previous: Point,
    now: number
  ): DesktopInput[] {
    if (this.gesture === "pair-press" || this.gesture === "pair-after-move") {
      const a = {
        x: touch.point.x - touch.start.x,
        y: touch.point.y - touch.start.y,
      }
      const b = {
        x: other.point.x - other.start.x,
        y: other.point.y - other.start.y,
      }
      const da = Math.hypot(a.x, a.y),
        db = Math.hypot(b.x, b.y)
      if (Math.max(da, db) > touchSlop) this.gesture = "pair-after-move"
      if (Math.min(da, db) > touchSlop / 2 && Math.max(da, db) > touchSlop) {
        this.gesture = a.x * b.x + a.y * b.y > 0 ? "pair-scroll" : "pinch"
      } else {
        // 单指先动时等待另一指的事件，判定前保持当前画面。
        if (
          touch.firstMoveAt === undefined ||
          other.firstMoveAt !== undefined ||
          now - touch.firstMoveAt < singleFingerPinchDelay
        )
          return []
        const spread = Math.abs(
          distance(touch.point, other.point) -
            distance(touch.start, other.start)
        )
        if (spread <= 2.5 * touchSlop || spread < Math.max(da, db) * 0.65)
          return []
        this.gesture = "pinch"
      }
      if (this.gesture === "pair-scroll")
        return this.scroll(
          this.pointerPixel(target.screen),
          -(a.x + b.x) / 2,
          -(a.y + b.y) / 2
        )
      this.pinch(target, touch.start, touch.point, other.start, other.point)
    } else if (this.gesture === "pinch") {
      this.pinch(target, previous, touch.point, other.point, other.point)
    } else {
      return this.scroll(
        this.pointerPixel(target.screen),
        (previous.x - touch.point.x) / 2,
        (previous.y - touch.point.y) / 2
      )
    }
    return []
  }

  private scroll(
    point: FramedPoint | undefined,
    dx: number,
    dy: number
  ): DesktopInput[] {
    if (!point || (!dx && !dy)) return []
    this.lastScroll = {
      kind: "scroll",
      x: point.x,
      y: point.y,
      unit: 1,
      dx: dx || 0,
      dy: dy || 0,
      buttons: 0,
      pixelsPerDetent: touchPixelsPerTick,
    }
    return [this.lastScroll]
  }

  private endScroll(): DesktopInput[] {
    const last = this.lastScroll
    this.lastScroll = undefined
    return last ? [{ ...last, dx: 0, dy: 0, end: true }] : []
  }

  zoomByWheel(point: Point, deltaY: number): void {
    const target = this.getView()
    if (target)
      this.zoomAt(
        target,
        this.zoom.scale * Math.exp(-deltaY / 500),
        point,
        point
      )
  }

  private pinch(
    target: DesktopView,
    previous: Point,
    point: Point,
    otherBefore: Point,
    otherAfter: Point
  ): void {
    const before = distance(previous, otherBefore)
    this.zoomAt(
      target,
      this.zoom.scale * (before ? distance(point, otherAfter) / before : 1),
      {
        x: (previous.x + otherBefore.x) / 2,
        y: (previous.y + otherBefore.y) / 2,
      },
      { x: (point.x + otherAfter.x) / 2, y: (point.y + otherAfter.y) / 2 }
    )
  }

  private zoomAt(
    target: DesktopView,
    next: number,
    before: Point,
    after: Point
  ): void {
    const scale = clamp(next, 1, maxZoom)
    if (this.touchMode === "touchpad") {
      this.zoom = { ...this.zoom, scale }
      this.centerView(target)
      return
    }
    // 直接触控保留两指中点锚定和平移范围。
    const { view } = target
    const pan = (
      size: number,
      center: number,
      offset: number,
      oldMid: number,
      newMid: number
    ) => {
      const limit = ((scale - 1) * size) / 2
      return clamp(
        newMid -
          center -
          ((oldMid - center - offset) * scale) / this.zoom.scale,
        -limit,
        limit
      )
    }
    this.zoom = {
      scale,
      x: pan(
        view.width,
        view.left + view.width / 2,
        this.zoom.x,
        before.x,
        after.x
      ),
      y: pan(
        view.height,
        view.top + view.height / 2,
        this.zoom.y,
        before.y,
        after.y
      ),
    }
  }

  private seedPointer(target: DesktopView): void {
    if (this.pointer && !this.options.isReadOnly?.()) return
    const remote = this.options.getPointer?.()
    if (remote) this.pointer = remote
    else if (!this.pointer) {
      const scale = fitScale(target) * this.zoom.scale
      this.pointer = {
        x: target.screen.width / 2 - this.zoom.x / scale,
        y: target.screen.height / 2 - this.zoom.y / scale,
      }
    }
  }

  // 触摸板放大后按实际画面而非视口大小限制平移。
  centerView(target: DesktopView): void {
    if (this.touchMode !== "touchpad" || !this.pointer) return
    const scale = fitScale(target) * this.zoom.scale
    const pan = (
      pointer: number,
      click: number | undefined,
      screen: number,
      view: number
    ) => {
      const limit = Math.max(0, screen * scale - view) / 2
      const centered = clamp((screen / 2 - pointer) * scale, -limit, limit)
      if (this.keepClickVisible && click !== undefined) {
        const position = view / 2 + centered + (click - screen / 2) * scale
        if (position < 0 || position >= view) {
          const visible = clamp(position, view / 10, view * 0.9)
          return clamp(centered + visible - position, -limit, limit) || 0
        }
      }
      return centered || 0
    }
    this.zoom = {
      scale: this.zoom.scale,
      x: pan(
        this.pointer.x,
        this.lastClick &&
          (this.lastClick.x * target.screen.width) /
            this.lastClick.frameSize.width,
        target.screen.width,
        target.view.width
      ),
      y: pan(
        this.pointer.y,
        this.lastClick &&
          (this.lastClick.y * target.screen.height) /
            this.lastClick.frameSize.height,
        target.screen.height,
        target.view.height
      ),
    }
  }

  private pointerPixel(screen: Size): FramedPoint {
    return {
      x: clamp(Math.round(this.pointer!.x), 0, screen.width - 1),
      y: clamp(Math.round(this.pointer!.y), 0, screen.height - 1),
      frameSize: { width: screen.width, height: screen.height },
    }
  }

  private directPoint(
    { view, screen }: DesktopView,
    point: Point,
    bounded = false
  ): FramedPoint | undefined {
    const at = getDesktopPoint(
      view,
      screen,
      this.zoom,
      point.x,
      point.y,
      bounded
    )
    return (
      at && { ...at, frameSize: { width: screen.width, height: screen.height } }
    )
  }

  private pressButton(
    point: FramedPoint | undefined,
    buttons: number,
    target: DesktopView
  ): DesktopInput[] {
    if (!point) return []
    this.buttonPoint = point
    this.buttons = buttons
    if (this.touchMode === "touchpad") {
      this.buttonModifiers = this.options.takeModifiers?.() ?? []
      this.lastClick = point
      if (this.keyboardFocused) {
        this.keepClickVisible = true
        this.centerView(target)
      }
    }
    return [
      ...this.buttonModifiers.map((key): DesktopInput => ({
        kind: "key",
        key,
        down: true,
      })),
      mouse(point, buttons),
    ]
  }

  private releaseButton(): DesktopInput[] {
    this.tapReleaseAt = undefined
    if (!this.buttons) return []
    const inputs = [
      mouse(this.buttonPoint!, 0),
      ...this.buttonModifiers
        .toReversed()
        .map((key): DesktopInput => ({ kind: "key", key, down: false })),
    ]
    this.buttons = 0
    this.buttonPoint = undefined
    this.buttonModifiers = []
    return inputs
  }
}

// 合并相同像素尺寸，并划分常用分辨率和更多分辨率。
export function getDesktopResolutionChoices(
  modes: readonly (DisplayMode & {
    LogicalSize?: { X: number; Y: number }
    RefreshMilliHz?: number
  })[]
) {
  // 1. 同尺寸优先保留当前模式、相同缩放，再看刷新率。
  type ResolutionMode = (typeof modes)[number]
  const scale = (
    { PixelSize, LogicalSize }: ResolutionMode,
    axis: "X" | "Y"
  ) => (LogicalSize?.[axis] ? PixelSize[axis] / LogicalSize[axis] : 1)
  const selected = modes.find((mode) => mode.Current)
  const bySize = new Map<string, ResolutionMode>()
  const priority = (mode: ResolutionMode) =>
    mode.Current
      ? 2
      : selected &&
          scale(mode, "X") === scale(selected, "X") &&
          scale(mode, "Y") === scale(selected, "Y")
        ? 1
        : 0
  for (const mode of modes) {
    const { X, Y } = mode.PixelSize
    const key = `${X}×${Y}`
    const previous = bySize.get(key)
    if (
      !previous ||
      priority(mode) > priority(previous) ||
      (priority(mode) === priority(previous) &&
        (mode.RefreshMilliHz ?? 0) > (previous.RefreshMilliHz ?? 0))
    )
      bySize.set(key, mode)
  }
  // 2. 按面积排序，保留常用宽屏尺寸及当前尺寸。
  const sorted = [...bySize.values()].sort(
    (a, b) =>
      b.PixelSize.X * b.PixelSize.Y - a.PixelSize.X * a.PixelSize.Y ||
      b.PixelSize.X - a.PixelSize.X ||
      b.PixelSize.Y - a.PixelSize.Y
  )
  if (sorted.length <= 6) return { common: sorted, more: [] }
  const common = new Set(
    sorted
      .filter(({ PixelSize: { X, Y } }) => {
        const long = Math.max(X, Y)
        return long >= 1280 && long >= Math.min(X, Y) * 1.5
      })
      .slice(0, 6)
  )
  if (selected) common.add(selected)
  return {
    common: sorted.filter((mode) => common.has(mode)),
    more: sorted.filter((mode) => !common.has(mode)),
  }
}
