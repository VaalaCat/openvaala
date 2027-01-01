import {
  isOpenVaalaAppHost,
  subscribeAppState,
  setAppPreference,
} from "../api/app-bridge"
import { persistentAtom } from "@nanostores/persistent"
import type { AgentSort } from "@/lib/session-tree"
import { atom, onSet } from "nanostores"
import { getIsMobile } from "../../hooks/use-mobile"
import type { DesktopColorDepth } from "../../generated/desktop/desktop-viewer"

export type AppearanceMode = "light" | "dark" | "system"
export type AppearancePreferences = {
  mode: AppearanceMode
  theme: "stone" | "blue"
  bodyFont: "noto-serif" | "jetbrains-mono" | "system"
  headingFont: "noto-serif" | "jetbrains-mono" | "system"
  body: { fontSize: number; lineHeight: number; paragraphSpacing: number }
  code: {
    fontSize: number
    lineHeight: number
    paddingX: number
    paddingY: number
  }
  terminal: {
    fontSize?: number
    lineHeight?: number
    letterSpacing: number
    padding?: number
  }
}

export const defaultAppearance: AppearancePreferences = {
  mode: "system",
  theme: "stone",
  bodyFont: "system",
  headingFont: "system",
  body: { fontSize: 14, lineHeight: 24, paragraphSpacing: 12 },
  code: { fontSize: 12, lineHeight: 20, paddingX: 12, paddingY: 8 },
  terminal: { letterSpacing: 0 },
}

// 将用户选定的终端外观和当前视口的默认值合并。
export function getTerminalAppearance(
  terminal: AppearancePreferences["terminal"],
  isMobile = typeof window !== "undefined" && getIsMobile()
) {
  // 1. 按视口补齐未设置的字号、行高和内边距。
  return {
    fontSize: terminal.fontSize ?? (isMobile ? 10 : 13),
    lineHeight: terminal.lineHeight ?? (isMobile ? 1 : 1.1),
    letterSpacing: terminal.letterSpacing,
    paddingX: terminal.padding ?? (isMobile ? 4 : 8),
    paddingY: terminal.padding ?? 8,
  }
}
// 阅读和终端数值的可选范围、步长；菜单和已保存设置使用同一份尺度。
export const appearanceNumberRanges = {
  body: {
    fontSize: { min: 10, max: 24, step: 1 },
    lineHeight: { min: 16, max: 40, step: 2 },
    paragraphSpacing: { min: 0, max: 32, step: 4 },
  },
  code: {
    fontSize: { min: 10, max: 24, step: 1 },
    lineHeight: { min: 16, max: 40, step: 2 },
    paddingX: { min: 0, max: 32, step: 4 },
    paddingY: { min: 0, max: 32, step: 4 },
  },
  terminal: {
    fontSize: { min: 4, max: 24, step: 1 },
    lineHeight: { min: 1, max: 1.6, step: 0.05 },
    letterSpacing: { min: 0, max: 4, step: 0.5 },
    padding: { min: 0, max: 32, step: 4 },
  },
} as const
const choices = {
  mode: ["light", "dark", "system"],
  theme: ["stone", "blue"],
  bodyFont: ["noto-serif", "jetbrains-mono", "system"],
  headingFont: ["noto-serif", "jetbrains-mono", "system"],
}

// 解析已保存的外观，不认识的字段值使用对应默认值。
export function parseAppearance(value: string): AppearancePreferences {
  // 1. 逐项读取合法选择。
  const appearance = {
    ...defaultAppearance,
    body: { ...defaultAppearance.body },
    code: { ...defaultAppearance.code },
    terminal: { ...defaultAppearance.terminal },
  }
  try {
    const saved = JSON.parse(value) as unknown
    if (!saved || typeof saved !== "object") return appearance
    for (const key of Object.keys(choices) as (keyof typeof choices)[]) {
      const candidate = (saved as Record<string, unknown>)[key]
      if (typeof candidate === "string" && choices[key].includes(candidate))
        Object.assign(appearance, { [key]: candidate })
    }
    // 2. 数值逐字段校验，损坏字段不影响同组合法选择。
    for (const group of ["body", "code", "terminal"] as const) {
      const values = (saved as Record<string, unknown>)[group]
      if (!values || typeof values !== "object") continue
      for (const [key, { min, max, step }] of Object.entries(
        appearanceNumberRanges[group]
      )) {
        const candidate = (values as Record<string, unknown>)[key]
        if (
          typeof candidate === "number" &&
          Number.isFinite(candidate) &&
          candidate >= min &&
          candidate <= max &&
          Math.abs(
            (candidate - min) / step - Math.round((candidate - min) / step)
          ) < 0.000001
        )
          Object.assign(appearance[group], { [key]: candidate })
      }
    }
  } catch {
    // 用默认外观
  }
  return appearance
}

// 读取本机保存的主题，存储不可用时使用系统主题。
function getSavedAppearance(): AppearancePreferences {
  // 1. 读取已保存的主题。
  try {
    const saved = localStorage.getItem("openvaala.appearance")
    if (saved) return parseAppearance(saved)
  } catch {
    // 本次使用默认外观。
  }
  return { ...defaultAppearance }
}

export const $appearance = atom<AppearancePreferences>(getSavedAppearance())

subscribeAppState(({ theme }) => {
  if (
    (theme === "light" || theme === "dark" || theme === "system") &&
    $appearance.get().mode !== theme
  )
    $appearance.set({ ...$appearance.get(), mode: theme })
})

onSet($appearance, ({ newValue }) => {
  if (isOpenVaalaAppHost() && newValue.mode !== $appearance.get().mode)
    void setAppPreference({ theme: newValue.mode }).catch(console.error)
  try {
    localStorage.setItem(
      "openvaala.appearance",
      JSON.stringify(
        isOpenVaalaAppHost() ? { ...newValue, mode: undefined } : newValue
      )
    )
  } catch {
    // 本次选择仍写入内存。
  }
})

// 在页面根节点应用明暗、配色和字体，并同步系统与其他标签页的变化。
export function initializeAppearance(): void {
  // 1. 订阅本机偏好和系统明暗变化。
  const media = window.matchMedia("(prefers-color-scheme: dark)")
  const themeColor = document.querySelector<HTMLMetaElement>(
    'meta[name="theme-color"]'
  )!
  const colorScheme = document.querySelector<HTMLMetaElement>(
    'meta[name="color-scheme"]'
  )!
  const applyAppearance = () => {
    const { mode, theme, bodyFont, headingFont, body, code, terminal } =
      $appearance.get()
    const root = document.documentElement
    const dark = mode === "dark" || (mode === "system" && media.matches)
    root.classList.toggle("dark", dark)
    root.dataset.theme = theme
    root.dataset.bodyFont = bodyFont
    root.dataset.headingFont = headingFont
    root.style.setProperty("--reading-font-size", `${body.fontSize}px`)
    root.style.setProperty("--reading-line-height", `${body.lineHeight}px`)
    root.style.setProperty(
      "--reading-paragraph-spacing",
      `${body.paragraphSpacing}px`
    )
    root.style.setProperty("--code-font-size", `${code.fontSize}px`)
    root.style.setProperty("--code-line-height", `${code.lineHeight}px`)
    root.style.setProperty("--code-padding-x", `${code.paddingX}px`)
    root.style.setProperty("--code-padding-y", `${code.paddingY}px`)
    const { paddingX, paddingY } = getTerminalAppearance(terminal)
    root.style.setProperty("--terminal-padding-x", `${paddingX}px`)
    root.style.setProperty("--terminal-padding-y", `${paddingY}px`)

    // 2. 同步页面背景和明暗模式给浏览器。
    colorScheme.content = dark ? "dark" : "light"
    themeColor.content = getThemeColorHex(
      getComputedStyle(document.body).backgroundColor
    )
  }
  media.addEventListener("change", applyAppearance)
  window
    .matchMedia("(width < 768px)")
    .addEventListener("change", applyAppearance)
  $appearance.subscribe(applyAppearance)
  // 3. 同步其他标签页保存或清除的外观。
  window.addEventListener("storage", (event) => {
    if (event.key === "openvaala.appearance" || event.key === null)
      $appearance.set(
        event.newValue
          ? parseAppearance(event.newValue)
          : { ...defaultAppearance }
      )
  })
}

// 将页面底色转换成浏览器界面可读取的 sRGB 十六进制颜色。
export function getThemeColorHex(color: string): string {
  // 1. 绘制一个像素后读取三个 sRGB 通道。
  const canvas = document.createElement("canvas")
  canvas.width = canvas.height = 1
  const context = canvas.getContext("2d")
  if (!context) return ""
  context.fillStyle = color
  context.fillRect(0, 0, 1, 1)
  const rgb = context.getImageData(0, 0, 1, 1).data.slice(0, 3)
  return (
    "#" +
    Array.from(rgb, (channel) => channel.toString(16).padStart(2, "0")).join("")
  )
}

// 桌面左栏是否展开？收起时只显示图标
export const $isSidebarOpen = persistentAtom<boolean>(
  "openvaala.sidebarOpen",
  true,
  { encode: String, decode: (value) => value !== "false" }
)

// Git 改动标签共用手动选择的布局，未选择时跟随视口宽度。
export type GitDiffLayout = "split" | "unified"
export const $gitDiffLayout = persistentAtom<GitDiffLayout | undefined>(
  "openvaala.gitDiffLayout"
)

// RightPanelTab 是对话页右栏的页签
export type RightPanelTab =
  "agents" | "context" | "rpc" | "debug" | "files" | "changes"
const rightPanelTabs: readonly RightPanelTab[] = [
  "agents",
  "context",
  "rpc",
  "debug",
  "files",
  "changes",
]

// 右栏上次打开的页签；换对话、进子 Session 页时保留
export const $rightPanelTab = persistentAtom<RightPanelTab>(
  "openvaala.rightPanelTab",
  "agents",
  {
    encode: (tab) => tab,
    decode: (value) =>
      rightPanelTabs.includes(value as RightPanelTab)
        ? (value as RightPanelTab)
        : "agents",
  }
)

// Agent 列表的显示设置应用到所有对话。
export const $agentSort = persistentAtom<AgentSort>(
  "openvaala.agentSort",
  "activity",
  {
    encode: String,
    decode: (value) => (value === "created" ? "created" : "activity"),
  }
)
export const $showBackgroundAgents = persistentAtom<boolean>(
  "openvaala.showBackgroundAgents",
  false,
  { encode: String, decode: (value) => value === "true" }
)

// 桌面对话页右栏最近一次展开时中间区和右栏的宽度比例（Panel id → 百分比）；没拖过时为空，用默认宽度
export const $conversationLayout = persistentAtom<Record<string, number>>(
  "openvaala.conversationLayout",
  {},
  { encode: JSON.stringify, decode: parseLayout }
)

// 轨迹桌面详情和列表沿用上次拖过的宽度比例。
export const $trajectoryLayout = persistentAtom<Record<string, number>>(
  "openvaala.trajectoryLayout",
  {},
  { encode: JSON.stringify, decode: parseLayout }
)

// 桌面对话页的右栏是否收起？默认收起，再展开时按 $conversationLayout 的宽度恢复
export const $isRightPanelCollapsed = persistentAtom<boolean>(
  "openvaala.rightPanelCollapsed",
  true,
  { encode: String, decode: (value) => value === "true" }
)

// 存储里的布局损坏时当作没拖过
function parseLayout(value: string): Record<string, number> {
  try {
    const layout = JSON.parse(value) as unknown
    if (
      layout &&
      typeof layout === "object" &&
      Object.values(layout).every((size) => typeof size === "number")
    )
      return layout as Record<string, number>
  } catch {
    // 用默认布局
  }
  return {}
}

export const browserFrameRates = [15, 30, 60] as const
export const browserQualities = [70, 85, 92] as const
export type BrowserStreamPreferences = { quality: number; max_fps: number }
const defaultBrowserStream: BrowserStreamPreferences = {
  quality: 85,
  max_fps: 30,
}

// 未选过时使用主要指针的设备默认值。
export const $desktopTouchMode = persistentAtom<"touchpad" | "direct" | "">(
  "openvaala.desktopTouchMode",
  "",
  {
    encode: (mode) => mode,
    decode: (saved) =>
      saved === "touchpad" || saved === "direct" ? saved : "",
  }
)

export const $desktopInputMethod = persistentAtom<"local" | "remote">(
  "openvaala.desktopInputMethod",
  "local",
  {
    encode: (value) => value,
    decode: (value) => (value === "remote" ? "remote" : "local"),
  }
)

export const $desktopScrollDirection = persistentAtom<"default" | "reverse">(
  "openvaala.desktopScrollDirection",
  "default",
  {
    encode: (value) => value,
    decode: (value) => (value === "reverse" ? "reverse" : "default"),
  }
)

// 保存新开浏览器的画质与接入帧率。
export type DesktopTransferSize = "auto" | number
export type DesktopQuality = "balanced" | "smooth" | "clear"

export const $desktopTransferSize = persistentAtom<DesktopTransferSize>(
  "openvaala.desktopTransferSize",
  "auto",
  {
    encode: String,
    decode: (saved) => {
      const percent = Number(saved)
      return Number.isInteger(percent) && percent >= 20 && percent <= 100
        ? percent
        : "auto"
    },
  }
)

// 新打开的桌面继承本机上次选择；已打开的标签各自保留颜色。
const defaultDesktopColorDepth = 16
export const $desktopColorDepth = persistentAtom<DesktopColorDepth>(
  "openvaala.desktopColorDepth",
  defaultDesktopColorDepth,
  {
    encode: String,
    decode: (saved) => {
      const depth = Number(saved)
      return depth === 4 || depth === 8 || depth === 16 || depth === 32
        ? depth
        : defaultDesktopColorDepth
    },
  }
)

export const $desktopQuality = persistentAtom<DesktopQuality>(
  "openvaala.desktopQuality",
  "balanced",
  {
    encode: (quality) => quality,
    decode: (quality) =>
      quality === "smooth" || quality === "clear" ? quality : "balanced",
  }
)

// 保存新开浏览器的画质与接入帧率。
export const $browserStream = persistentAtom(
  "openvaala.browserStream",
  defaultBrowserStream,
  {
    encode: JSON.stringify,
    decode(value) {
      // 1. 读取已保存的档位，数据损坏时使用默认档位。
      try {
        const saved = JSON.parse(value) as BrowserStreamPreferences
        return {
          quality: browserQualities.some((option) => option === saved.quality)
            ? saved.quality
            : 85,
          max_fps: browserFrameRates.some((option) => option === saved.max_fps)
            ? saved.max_fps
            : 30,
        }
      } catch {
        return defaultBrowserStream
      }
    },
  }
)
