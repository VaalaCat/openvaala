import assert from "node:assert/strict"
import { test } from "node:test"
import {
  getDesktopKey,
  getDesktopKeyboardAction,
  getDesktopPhysicalTextInputs,
  type DesktopKeyboardEvent,
  type DesktopKeyboardState,
  getDesktopPoint,
  getDesktopResolutionChoices,
  getDesktopTextInputs,
  TouchGestures,
  type DesktopInput,
} from "./remote-desktop-input"

const screen = { width: 640, height: 400 }
// 800×800 的区域里画面放大到 800×500，上下各留 150 黑边。
const view = { left: 10, top: 20, width: 800, height: 800 } as DOMRect
const fitted = { scale: 1, x: 0, y: 0 }
const zoomed = { scale: 2, x: 100, y: -50 }

for (const [code, key, usage] of [
  ["KeyA", "a", 4],
  ["Digit1", "!", 30],
  ["Slash", "?", 56],
  ["Space", " ", 44],
  ["ShiftRight", "Shift", 229],
  ["F12", "F12", 69],
  ["Unidentified", "a", undefined],
] as const) {
  test(`remote input method reads ${code} by physical position`, () => {
    const event = { code, key, repeat: true } as KeyboardEvent
    assert.deepEqual(
      getDesktopKeyboardAction({}, { kind: "keydown", event }, false, true),
      usage === undefined ? undefined : { kind: "physical", value: usage }
    )
  })
}

const physical = (usage: number, down: boolean): DesktopInput => ({
  kind: "physicalKey",
  usage,
  down,
})
for (const { text, held, pending, want } of [
  {
    text: "a ",
    held: [],
    pending: [],
    want: [
      physical(4, true),
      physical(4, false),
      physical(44, true),
      physical(44, false),
    ],
  },
  {
    text: "!",
    held: [],
    pending: [],
    want: [
      physical(225, true),
      physical(30, true),
      physical(30, false),
      physical(225, false),
    ],
  },
  {
    text: "Aa",
    held: [229],
    pending: [],
    want: [
      physical(4, true),
      physical(4, false),
      physical(229, false),
      physical(4, true),
      physical(4, false),
      physical(229, true),
    ],
  },
  {
    text: "中文",
    held: [],
    pending: [],
    want: [{ kind: "text", text: "中文" }],
  },
  {
    text: "c",
    held: [],
    pending: ["Control"],
    want: [
      physical(224, true),
      physical(6, true),
      physical(6, false),
      physical(224, false),
    ],
  },
]) {
  test(`remote input method converts soft keyboard text once: ${text}`, () => {
    assert.deepEqual(getDesktopPhysicalTextInputs(text, held, pending), want)
  })
}

const keydown = (key: string, keyCode = 0): DesktopKeyboardEvent => ({
  kind: "keydown",
  event: { key, keyCode } as KeyboardEvent,
})
const edit = (
  kind: "input" | "beforeinput",
  inputType: string,
  text = ""
): DesktopKeyboardEvent => ({
  kind,
  event: { inputType, data: text } as InputEvent,
  text,
})

for (const [key, ordinary, withPending] of [
  ["a", "text", "tap"],
  ["ArrowLeft", "hold", "tap"],
  ["Backspace", "hold", "tap"],
  ["Shift", "hold", "hold"],
  ["Control", "hold", "hold"],
  ["Alt", "hold", "hold"],
  ["Meta", "hold", "hold"],
] as const) {
  for (const pending of [false, true]) {
    test(`desktop hardware ${key} with pending modifier ${pending}`, () => {
      assert.deepEqual(getDesktopKeyboardAction({}, keydown(key), pending), {
        kind: pending ? withPending : ordinary,
        value: key,
      })
    })
  }
}

for (const { name, keys, text, pauseShift } of [
  { name: "plain letter", keys: [], text: "a", pauseShift: false },
  { name: "CapsLock", keys: [], text: "A", pauseShift: false },
  {
    name: "left Shift and letter",
    keys: [["ShiftLeft", "Shift"]],
    text: "A",
    pauseShift: true,
  },
  {
    name: "right Shift and digit",
    keys: [["ShiftRight", "Shift"]],
    text: "!",
    pauseShift: true,
  },
  {
    name: "both Shift keys and IME commit",
    keys: [
      ["ShiftLeft", "Shift"],
      ["ShiftRight", "Shift"],
    ],
    text: "中",
    pauseShift: true,
  },
  {
    name: "another held key",
    keys: [
      ["ShiftLeft", "Shift"],
      ["ControlLeft", "Control"],
    ],
    text: "A",
    pauseShift: false,
  },
] as const) {
  test(`desktop text while holding ${name}`, () => {
    const heldKeys = new Map<string, string>(keys)
    const textInput = { kind: "text", text }
    assert.deepEqual(
      getDesktopTextInputs(text, heldKeys),
      pauseShift
        ? [
            { kind: "key", key: "Shift", down: false },
            textInput,
            { kind: "key", key: "Shift", down: true },
          ]
        : [textInput]
    )
    assert.deepEqual([...heldKeys], keys)
  })
}

test("desktop Android 229 dispatches each of three backspaces once", () => {
  const state = {}
  for (let i = 0; i < 3; i++) {
    assert.equal(
      getDesktopKeyboardAction(state, keydown("Unidentified", 229), false),
      undefined
    )
    assert.deepEqual(
      getDesktopKeyboardAction(
        state,
        edit("beforeinput", "deleteContentBackward"),
        false
      ),
      { kind: "tap", value: "Backspace" }
    )
  }
})

for (const trailing of [false, true]) {
  test(`desktop IME sends one commit with ${trailing ? "trailing" : "preceding"} input`, () => {
    const state: DesktopKeyboardState = {}
    const start = { kind: "compositionstart", text: "" } as const
    const end = { kind: "compositionend", text: "中文" } as const
    const input = edit("input", "insertText", "中文")
    const sequence = [
      start,
      keydown("Backspace"),
      edit("beforeinput", "deleteContentBackward"),
      ...(trailing ? [end, input] : [input, end]),
    ]
    assert.deepEqual(
      sequence.flatMap(
        (event) => getDesktopKeyboardAction(state, event, true) ?? []
      ),
      [{ kind: "commit", value: "中文" }]
    )
  })
}

for (const { name, zoom = fitted, at, clamp, point } of [
  { name: "center", at: [410, 420], point: { x: 320, y: 200 } },
  { name: "image corner", at: [10, 170], point: { x: 0, y: 0 } },
  { name: "letterbox", at: [15, 120], point: undefined },
  { name: "letterbox clamped", at: [15, 120], clamp: true, point: [4, 0] },
  { name: "right edge", at: [810, 420], point: undefined },
  { name: "outside clamped", at: [900, 900], clamp: true, point: [639, 399] },
  { name: "zoomed center", zoom: zoomed, at: [510, 370], point: [320, 200] },
  { name: "zoomed offset", zoom: zoomed, at: [760, 370], point: [420, 200] },
]) {
  test(`desktop point: ${name}`, () => {
    assert.deepEqual(
      getDesktopPoint(view, screen, zoom, at[0], at[1], clamp),
      Array.isArray(point) ? { x: point[0], y: point[1] } : point
    )
  })
}

for (const { name, key, code = "", modifiers = [], want } of [
  { name: "function key", key: "F5", want: "F5" },
  { name: "plain letter is text", key: "a", code: "KeyA", want: undefined },
  {
    name: "dead key is left to the input method",
    key: "Dead",
    want: undefined,
  },
  { name: "unsupported key", key: "CapsLock", want: undefined },
  {
    name: "ctrl letter",
    key: "c",
    code: "KeyC",
    modifiers: ["ctrl"],
    want: "c",
  },
  {
    name: "ctrl shift letter is uppercase",
    key: "C",
    code: "KeyC",
    modifiers: ["ctrl", "shift"],
    want: "C",
  },
  {
    name: "mac option letter",
    key: "å",
    code: "KeyA",
    modifiers: ["alt"],
    want: "a",
  },
  {
    name: "mac option dead key",
    key: "Dead",
    code: "KeyE",
    modifiers: ["alt"],
    want: "e",
  },
  {
    name: "command digit",
    key: "!",
    code: "Digit1",
    modifiers: ["meta"],
    want: "1",
  },
  {
    name: "ctrl punctuation",
    key: "/",
    code: "Slash",
    modifiers: ["ctrl"],
    want: "/",
  },
]) {
  test(`desktop key: ${name}`, () => {
    const event = {
      key,
      code,
      ctrlKey: modifiers.includes("ctrl"),
      altKey: modifiers.includes("alt"),
      metaKey: modifiers.includes("meta"),
      shiftKey: modifiers.includes("shift"),
    } as KeyboardEvent
    assert.equal(getDesktopKey(event), want)
  })
}

// 触摸步骤是「类型 手指 x y 时刻」；区域和屏幕一样大，坐标不换算。
function runTouches(
  steps: string[],
  options?: ConstructorParameters<typeof TouchGestures>[1]
) {
  let height = 400
  const getView = () => ({
    view: { left: 0, top: 0, width: 640, height } as DOMRect,
    screen,
  })
  const gestures = new TouchGestures(getView, options)
  const inputs = steps.flatMap((step) => {
    const [type, pointerId, clientX, clientY, now] = step.split(" ")
    if (type === "expire") return gestures.expireTap(Number(pointerId))
    if (type === "key") return gestures.releasePendingTap()
    if (type === "reset") return gestures.cancel()
    if (type === "zoom") {
      assert.equal(gestures.zoom.scale, Number(pointerId))
      return []
    }
    if (type === "keyboard") {
      gestures.setKeyboardFocused(pointerId === "open")
      return []
    }
    if (type === "resize") {
      height = Number(pointerId)
      gestures.centerView(getView())
      return []
    }
    return gestures.handle(
      {
        type: `pointer${type}`,
        pointerId: Number(pointerId),
        clientX: Number(clientX),
        clientY: Number(clientY),
      } as PointerEvent,
      Number(now)
    )
  })
  return { inputs, zoom: gestures.zoom }
}

const mouse = (x: number, y: number, buttons: number): DesktopInput => ({
  kind: "mouse",
  x,
  y,
  buttons,
})

const scroll = (x: number, y: number, ...deltas: number[]): DesktopInput[] =>
  deltas.map((dy) => ({
    kind: "scroll",
    x,
    y,
    dx: 0,
    dy,
    buttons: 0,
    unit: 1,
    pixelsPerDetent: 40,
    ...(dy === 0 && { end: true }),
  }))

for (const { name, steps, want, zoom = fitted } of [
  {
    name: "tap is a left click",
    steps: ["down 1 100 100 0", "move 1 105 103 50", "up 1 105 103 100"],
    want: [mouse(100, 100, 1), mouse(100, 100, 0)],
  },
  {
    name: "long press is a right click",
    steps: ["down 1 100 100 0", "up 1 100 100 500"],
    want: [mouse(100, 100, 4), mouse(100, 100, 0)],
  },
  {
    name: "long press then move drags with the left button",
    steps: [
      "down 1 100 100 0",
      "move 1 130 100 600",
      "move 1 150 110 620",
      "up 1 150 110 640",
    ],
    want: [
      mouse(100, 100, 1),
      mouse(130, 100, 1),
      mouse(150, 110, 1),
      mouse(150, 110, 0),
    ],
  },
  {
    name: "swipe sends every pixel and ends on release",
    steps: [
      "down 1 100 300 0",
      "move 1 100 250 50",
      "move 1 100 221 70",
      "move 1 100 220 90",
      "up 1 100 220 100",
    ],
    want: scroll(100, 300, 50, 29, 1, 0),
  },
  {
    name: "two fingers zoom and pan without input",
    steps: [
      "down 1 220 200 0",
      "down 2 420 200 10",
      "move 2 620 200 50",
      "up 2 620 200 60",
      "up 1 220 200 70",
    ],
    want: [],
    zoom: { scale: 2, x: 100, y: 0 },
  },
  {
    name: "zoom stays within 1 to 4",
    steps: ["down 1 320 200 0", "down 2 330 200 10", "move 2 620 200 50"],
    want: [],
    zoom: { scale: 4, x: 130, y: 0 },
  },
  {
    name: "a second finger releases a drag",
    steps: ["down 1 100 100 0", "move 1 130 100 600", "down 2 300 100 620"],
    want: [mouse(100, 100, 1), mouse(130, 100, 1), mouse(130, 100, 0)],
  },
  {
    name: "cancelled press sends nothing",
    steps: ["down 1 100 100 0", "cancel 1 100 100 50"],
    want: [],
  },
]) {
  test(`touch gestures: ${name}`, () => {
    assert.deepEqual(runTouches(steps), { inputs: want, zoom })
  })
}

for (const {
  name,
  steps,
  want,
  zoom = fitted,
  pointer,
  readOnly,
  modifiers,
} of [
  {
    name: "moves relative to the latest remote pointer",
    pointer: { x: 130, y: 90 },
    steps: ["down 1 100 100 0", "move 1 120 90 50", "up 1 120 90 70"],
    want: [mouse(160, 75, 0)],
  },
  {
    name: "tap waits 200 ms to release",
    steps: ["down 1 100 100 0", "up 1 100 100 50", "expire 249"],
    want: [mouse(320, 200, 1)],
  },
  {
    name: "tap releases at the deadline",
    steps: ["down 1 100 100 0", "up 1 100 100 50", "expire 250"],
    want: [mouse(320, 200, 1), mouse(320, 200, 0)],
  },
  {
    name: "double tap without motion clicks twice",
    steps: [
      "down 1 100 100 0",
      "up 1 100 100 50",
      "down 1 100 100 100",
      "up 1 100 100 150",
    ],
    want: [
      mouse(320, 200, 1),
      mouse(320, 200, 0),
      mouse(320, 200, 1),
      mouse(320, 200, 0),
    ],
  },
  {
    name: "tap then drag keeps the first down and modifier",
    modifiers: ["Control"],
    steps: [
      "down 1 100 100 0",
      "up 1 100 100 50",
      "down 1 100 100 100",
      "move 1 120 100 150",
      "up 1 120 100 180",
    ],
    want: [
      { kind: "key", key: "Control", down: true },
      mouse(320, 200, 1),
      mouse(350, 200, 1),
      mouse(350, 200, 0),
      { kind: "key", key: "Control", down: false },
    ],
  },
  {
    name: "long press drags from the cursor",
    steps: ["down 1 100 100 0", "move 1 120 100 501", "up 1 120 100 510"],
    want: [mouse(320, 200, 1), mouse(350, 200, 1), mouse(350, 200, 0)],
  },
  {
    name: "long press released in place is right click",
    steps: ["down 1 100 100 0", "up 1 100 100 501"],
    want: [mouse(320, 200, 4), mouse(320, 200, 0)],
  },
  {
    name: "two finger tap is right click",
    steps: [
      "down 1 100 100 0",
      "down 2 140 100 20",
      "up 2 140 100 60",
      "up 1 100 100 80",
    ],
    want: [mouse(320, 200, 4), mouse(320, 200, 0)],
  },
  {
    name: "two fingers moving together scroll despite changing distance",
    steps: [
      "down 1 100 100 0",
      "down 2 140 100 20",
      "move 1 100 90 30",
      "move 2 140 85 40",
      "move 1 100 55 50",
      "move 2 140 45 60",
      "up 1 100 55 70",
      "up 2 140 45 80",
    ],
    want: scroll(320, 200, 12.5, 17.5, 20, 0),
  },
  {
    name: "two fingers moving 25 px along their axis do not zoom between events",
    steps: [
      "down 1 100 100 0",
      "down 2 100 150 10",
      "move 1 100 75 80",
      "zoom 1",
      "move 2 100 125 90",
      "move 1 100 50 100",
      "move 2 100 100 110",
      "zoom 1",
      "up 1 100 50 120",
      "up 2 100 100 130",
    ],
    want: scroll(320, 200, 25, 12.5, 12.5, 0),
  },
  {
    name: "one large event per finger still scrolls without zoom",
    steps: [
      "down 1 100 150 0",
      "down 2 100 200 10",
      "move 1 100 50 200",
      "zoom 1",
      "move 2 100 100 205",
      "up 1 100 50 215",
      "up 2 100 100 220",
    ],
    want: scroll(320, 200, 100, 0),
  },
  {
    name: "one stationary finger permits a pinch after 50 ms of movement",
    steps: [
      "down 1 100 100 0",
      "down 2 150 100 10",
      "move 2 175 100 80",
      "zoom 1",
      "move 2 190 100 129",
      "zoom 1",
      "move 2 200 100 130",
      "zoom 2",
      "up 2 200 100 135",
      "up 1 100 100 140",
    ],
    want: [],
    zoom: { scale: 2, x: 0, y: 0 },
  },
  {
    name: "a new finger releases the drag, then scrolls without right click",
    steps: [
      "down 1 100 100 0",
      "move 1 120 100 500",
      "down 2 160 100 510",
      "move 1 120 88 520",
      "move 2 160 88 530",
      "move 1 120 50 540",
      "move 2 160 50 550",
      "up 1 120 50 560",
      "up 2 160 50 570",
    ],
    want: [
      mouse(320, 200, 1),
      mouse(350, 200, 1),
      mouse(350, 200, 0),
      ...scroll(350, 200, 12, 19, 19, 0),
    ],
  },
  {
    name: "pinch follows pointer; the frame stops at the lower right",
    pointer: { x: 550, y: 300 },
    steps: [
      "down 1 180 200 0",
      "down 2 380 200 10",
      "move 2 550 200 30",
      "move 2 580 200 80",
      "up 2 580 200 90",
      "up 1 180 200 100",
      "down 1 100 100 120",
      "move 1 420 390 140",
    ],
    want: [mouse(639, 399, 0)],
    zoom: { scale: 2, x: -320, y: -200 },
  },
  {
    name: "read-only still zooms with two fingers",
    readOnly: true,
    steps: [
      "down 1 180 200 0",
      "down 2 380 200 10",
      "move 2 580 200 30",
      "up 2 580 200 40",
      "up 1 180 200 50",
      "down 1 100 100 70",
      "up 1 100 100 95",
    ],
    want: [],
    zoom: { scale: 2, x: 0, y: 0 },
  },
  {
    name: "key input flushes a pending left release",
    steps: ["down 1 100 100 0", "up 1 100 100 50", "key", "expire 250"],
    want: [mouse(320, 200, 1), mouse(320, 200, 0)],
  },
  {
    name: "tap after a swipe keeps the local position",
    steps: [
      "down 1 100 100 0",
      "move 1 120 100 20",
      "up 1 120 100 40",
      "down 1 100 100 50",
      "up 1 100 100 70",
      "expire 270",
    ],
    want: [mouse(350, 200, 0), mouse(350, 200, 1), mouse(350, 200, 0)],
  },
  {
    name: "cancelled swipe keeps the local position for the next tap",
    steps: [
      "down 1 100 100 0",
      "move 1 120 100 20",
      "cancel 1 120 100 40",
      "down 2 100 100 50",
      "up 2 100 100 70",
      "expire 270",
    ],
    want: [mouse(350, 200, 0), mouse(350, 200, 1), mouse(350, 200, 0)],
  },
  {
    name: "cancel releases once and ignores the remaining touch",
    steps: [
      "down 1 100 100 0",
      "move 1 120 100 501",
      "cancel 1 120 100 510",
      "reset",
      "up 1 120 100 520",
    ],
    want: [mouse(320, 200, 1), mouse(350, 200, 1), mouse(350, 200, 0)],
  },
]) {
  test(`touchpad: ${name}`, () => {
    assert.deepEqual(
      runTouches(steps, {
        mode: "touchpad",
        getPointer: () => pointer,
        isReadOnly: () => !!readOnly,
        takeModifiers: () => modifiers ?? [],
      }),
      { inputs: want, zoom }
    )
  })
}

for (const { name, spread, wantZoom } of [
  { name: "zoom out after enabling read-only", spread: 100, wantZoom: fitted },
  {
    name: "read-only pinch follows the latest remote pointer",
    spread: 250,
    wantZoom: { scale: 2.5, x: 480, y: 300 },
  },
]) {
  test(`touchpad: ${name}`, () => {
    let readOnly = false
    let remote = { x: 540, y: 350 }
    const gestures = new TouchGestures(
      () => ({
        view: { left: 0, top: 0, width: 640, height: 400 } as DOMRect,
        screen,
      }),
      { mode: "touchpad", getPointer: () => remote, isReadOnly: () => readOnly }
    )
    let now = 0
    const finger = (type: string, pointerId: number, clientX: number) =>
      gestures.handle(
        {
          type: `pointer${type}`,
          pointerId,
          clientX,
          clientY: 200,
        } as PointerEvent,
        (now += 10)
      )
    const pinch = (before: number, after: number) => {
      finger("down", 1, 320 - before)
      finger("down", 2, 320 + before)
      finger("move", 1, 320 - after)
      finger("move", 2, 320 + after)
      finger("up", 1, 320 - after)
      finger("up", 2, 320 + after)
    }
    pinch(100, 200)
    assert.deepEqual(gestures.zoom, { scale: 2, x: -320, y: -200 })
    readOnly = true
    gestures.pointer = undefined
    gestures.cancel()
    finger("down", 1, 320)
    finger("up", 1, 320)
    remote = { x: 100, y: 50 }
    pinch(200, spread)
    assert.deepEqual(gestures.zoom, wantZoom)
  })
}

for (const { name, afterKeyboard, want, y } of [
  {
    name: "show the last remote click after opening and shrinking",
    afterKeyboard: [],
    want: [],
    y: -7.5,
  },
  {
    name: "follow the pointer again on movement",
    afterKeyboard: ["down 1 100 100 470", "move 1 130 100 490"],
    want: [mouse(350, 365, 0)],
    y: -150,
  },
  {
    name: "follow the pointer again when the keyboard closes",
    afterKeyboard: ["keyboard close"],
    want: [],
    y: -150,
  },
]) {
  test(`touchpad keyboard: ${name}`, () => {
    const { inputs, zoom } = runTouches(
      [
        "down 1 180 200 0",
        "down 2 380 200 10",
        "move 1 80 200 30",
        "move 2 480 200 40",
        "up 1 80 200 50",
        "up 2 480 200 60",
        "down 1 100 150 70",
        "move 1 100 50 85",
        "up 1 100 50 90",
        "down 1 100 50 100",
        "up 1 100 50 120",
        "expire 320",
        "down 1 100 50 330",
        "move 1 100 370 350",
        "up 1 100 370 370",
        "keyboard open",
        "resize 300",
        ...afterKeyboard,
      ],
      { mode: "touchpad", getPointer: () => undefined }
    )
    assert.deepEqual(inputs, [
      mouse(320, 125, 0),
      mouse(320, 125, 1),
      mouse(320, 125, 0),
      mouse(320, 365, 0),
      ...want,
    ])
    assert.equal(zoom.y, y)
  })
}

const resolution = (
  ID: string,
  X: number,
  Y: number,
  Current = false,
  RefreshMilliHz = 60000,
  scale = 1
) => ({
  ID,
  PixelSize: { X, Y },
  LogicalSize: { X: X / scale, Y: Y / scale },
  Current,
  RefreshMilliHz,
})
const wideModes = [
  resolution("4k", 3840, 2160),
  resolution("1440p", 2560, 1440),
  resolution("1080p", 1920, 1080),
  resolution("portrait", 1080, 1920),
  resolution("1050p", 1680, 1050),
  resolution("900p", 1600, 900),
  resolution("720p", 1280, 720),
]
for (const { name, modes, common, more } of [
  {
    name: "at most six including portrait and 4:3",
    modes: [
      resolution("small", 800, 600),
      resolution("portrait", 600, 800),
      resolution("wide", 1280, 720),
    ],
    common: ["wide", "small", "portrait"],
    more: [],
  },
  {
    name: "current and refresh rate win within matching sizes",
    modes: [
      resolution("current", 1920, 1080, true),
      resolution("faster-current-size", 1920, 1080, false, 120000),
      resolution("slow", 1280, 720),
      resolution("fast", 1280, 720, false, 120000),
    ],
    common: ["current", "fast"],
    more: [],
  },
  {
    name: "HiDPI matching scale wins before refresh rate",
    modes: [
      resolution("current", 1920, 1080, true, 60000, 2),
      resolution("fast", 1280, 720, false, 120000),
      resolution("hidpi", 1280, 720, false, 60000, 2),
    ],
    common: ["current", "hidpi"],
    more: [],
  },
  {
    name: "current 4:3 stays among sorted wide and portrait modes",
    modes: [
      ...wideModes,
      resolution("current", 2400, 1800, true),
      resolution("small", 640, 480),
    ],
    common: ["4k", "current", "1440p", "1080p", "portrait", "1050p", "900p"],
    more: ["720p", "small"],
  },
])
  test(`desktop resolutions: ${name}`, () => {
    const choices = getDesktopResolutionChoices(modes)
    assert.deepEqual(
      choices.common.map(({ ID }) => ID),
      common
    )
    assert.deepEqual(
      choices.more.map(({ ID }) => ID),
      more
    )
  })
