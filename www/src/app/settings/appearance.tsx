import { useLayoutEffect, useRef } from "react"
import type { ParseKeys } from "i18next"
import { useStore } from "@nanostores/react"
import { useTranslation } from "react-i18next"
import { Terminal } from "@xterm/xterm"
import { FitAddon } from "@xterm/addon-fit"
import { MinusIcon, PlusIcon } from "lucide-react"
import { MarkdownView } from "@/components/conversation/markdown-view"
import { CodeView } from "@/components/base/code-view"
import { SettingsSection } from "@/components/settings/settings-section"
import { SettingsRow } from "@/components/settings/settings-row"
import { SettingsLayout } from "@/components/settings/settings-layout"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { $pendingAppPreferences } from "@/lib/api/app-bridge"
import { useIsMobile } from "@/hooks/use-mobile"
import {
  $appearance,
  defaultAppearance,
  appearanceNumberRanges,
  getTerminalAppearance,
} from "@/lib/appearance/preferences"
import { getTerminalTheme } from "@/lib/workspace/terminal-session"
import "@xterm/xterm/css/xterm.css"

const appearanceGroups = [
  { name: "body", label: "settings.appearance.body" },
  { name: "code", label: "settings.appearance.code" },
  { name: "terminal", label: "settings.appearance.terminal" },
] as const
const numberLabels = {
  fontSize: "settings.appearance.fontSize",
  lineHeight: "settings.appearance.lineHeight",
  paragraphSpacing: "settings.appearance.paragraphSpacing",
  paddingX: "settings.appearance.paddingX",
  paddingY: "settings.appearance.paddingY",
  letterSpacing: "settings.appearance.letterSpacing",
  padding: "settings.appearance.padding",
} as const satisfies Record<string, ParseKeys>

// 外观按主题、字体和阅读区域分组，即时保存并更新预览。
export function AppearanceSettingsPage() {
  const { t } = useTranslation()
  const appearance = useStore($appearance)
  const savingTheme = useStore($pendingAppPreferences).has("theme")
  const terminal = getTerminalAppearance(appearance.terminal, useIsMobile())
  const values = {
    ...appearance,
    terminal: { ...terminal, padding: terminal.paddingX },
  }
  const fonts = [
    { value: "noto-serif", label: "Noto Serif" },
    { value: "jetbrains-mono", label: "JetBrains Mono" },
    { value: "system", label: t("settings.appearance.systemFont") },
  ] as const
  const modeChoices = [
    { value: "light", label: t("common.theme.light") },
    { value: "dark", label: t("common.theme.dark") },
    { value: "system", label: t("common.theme.system") },
  ]
  return (
    <SettingsLayout section="appearance">
      <div className="settings-groups">
        <SettingsSection title={t("settings.appearance.themeAndFonts")}>
          <SettingsRow
            title={t("common.theme.title")}
            disabled={savingTheme}
            select={{
              value: appearance.mode,
              choices: modeChoices,
              onValueChange: (mode) => {
                if (mode === "light" || mode === "dark" || mode === "system")
                  $appearance.set({ ...$appearance.get(), mode })
              },
            }}
          />
          <SettingsRow
            title={t("settings.appearance.color")}
            select={{
              value: appearance.theme,
              choices: [
                { value: "stone", label: t("settings.appearance.stone") },
                { value: "blue", label: t("settings.appearance.blue") },
              ],
              onValueChange: (theme) => {
                if (theme === "stone" || theme === "blue")
                  $appearance.set({ ...$appearance.get(), theme })
              },
            }}
          />
          {(
            [
              ["bodyFont", "settings.appearance.bodyFont"],
              ["headingFont", "settings.appearance.headingFont"],
            ] as const
          ).map(([name, label]) => (
            <SettingsRow
              key={name}
              title={t(label)}
              select={{
                value: appearance[name],
                choices: [...fonts],
                onValueChange: (value) => {
                  const font = fonts.find((font) => font.value === value)?.value
                  if (font)
                    $appearance.set({ ...$appearance.get(), [name]: font })
                },
              }}
            />
          ))}
          <SettingsRow
            title={t("settings.appearance.resetGroup")}
            disabled={savingTheme}
            action={{
              onClick: () =>
                $appearance.set({
                  ...$appearance.get(),
                  mode: defaultAppearance.mode,
                  theme: defaultAppearance.theme,
                  bodyFont: defaultAppearance.bodyFont,
                  headingFont: defaultAppearance.headingFont,
                }),
            }}
          />
        </SettingsSection>
        {appearanceGroups.map(({ name, label }) => (
          <SettingsSection key={name} title={t(label)}>
            {Object.entries(appearanceNumberRanges[name]).map(
              ([field, range]) => {
                const fieldLabel = t(
                  numberLabels[field as keyof typeof numberLabels]
                )
                const value = (values[name] as Record<string, number>)[field]
                const setValue = (next: number) =>
                  $appearance.set({
                    ...$appearance.get(),
                    [name]: { ...$appearance.get()[name], [field]: next },
                  })
                return (
                  <SettingsRow
                    key={field}
                    title={fieldLabel}
                    trailing={
                      <>
                        <Button
                          variant="ghost"
                          size="icon-sm"
                          disabled={value <= range.min}
                          aria-label={t("settings.appearance.decrease", {
                            field: fieldLabel,
                          })}
                          onClick={() =>
                            setValue(
                              Math.max(
                                range.min,
                                Number((value - range.step).toFixed(2))
                              )
                            )
                          }
                        >
                          <MinusIcon />
                        </Button>
                        <AppearanceNumberInput
                          label={fieldLabel}
                          value={value}
                          range={range}
                          onChange={setValue}
                        />
                        <span className="w-5 shrink-0 text-center text-caption color-muted">
                          {name === "terminal" && field === "lineHeight"
                            ? "×"
                            : "px"}
                        </span>
                        <Button
                          variant="ghost"
                          size="icon-sm"
                          disabled={value >= range.max}
                          aria-label={t("settings.appearance.increase", {
                            field: fieldLabel,
                          })}
                          onClick={() =>
                            setValue(
                              Math.min(
                                range.max,
                                Number((value + range.step).toFixed(2))
                              )
                            )
                          }
                        >
                          <PlusIcon />
                        </Button>
                      </>
                    }
                  />
                )
              }
            )}
            <SettingsRow
              title={t("settings.appearance.resetGroup")}
              action={{
                onClick: () =>
                  $appearance.set({
                    ...$appearance.get(),
                    [name]: { ...defaultAppearance[name] },
                  }),
              }}
            />
          </SettingsSection>
        ))}
        <SettingsSection title={t("settings.appearance.preview")}>
          <SettingsRow
            body={
              <MarkdownView
                text={
                  t("settings.appearance.previewBody") +
                  "\n\n" +
                  t("settings.appearance.previewSecondParagraph")
                }
              />
            }
          />
          <SettingsRow
            body={
              <CodeView
                lang="typescript"
                code={'const message = "Hello, 世界";\nconsole.log(message);'}
              />
            }
          />
          <SettingsRow body={<TerminalAppearancePreview />} />
        </SettingsSection>
        <SettingsSection>
          <SettingsRow
            title={t("settings.appearance.reset")}
            action={{
              onClick: () => $appearance.set({ ...defaultAppearance }),
            }}
          />
        </SettingsSection>
      </div>
    </SettingsLayout>
  )
}

// 数字输入失焦时恢复最后一个合法值。
function AppearanceNumberInput({
  label,
  value,
  range,
  onChange,
}: {
  label: string
  value: number
  range: { min: number; max: number; step: number }
  onChange(value: number): void
}) {
  const inputRef = useRef<HTMLInputElement>(null)
  useLayoutEffect(() => {
    inputRef.current!.value = String(value)
  }, [value])
  return (
    <Input
      ref={inputRef}
      aria-label={label}
      type="number"
      inputMode="decimal"
      className="settings-row-input w-16 text-center"
      min={range.min}
      max={range.max}
      step={range.step}
      defaultValue={value}
      onChange={(e) => {
        if (e.target.value && e.target.validity.valid)
          onChange(e.target.valueAsNumber)
      }}
      onBlur={(e) => {
        e.target.value = String(value)
      }}
    />
  )
}

// 终端预览只写入本地样例，不创建 shell 或发送请求。
function TerminalAppearancePreview() {
  const hostRef = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    // 1. 字体加载后建立独立显示终端，按外观变化重新排版。
    const host = hostRef.current!
    const terminal = new Terminal({
      disableStdin: true,
      cursorBlink: false,
      scrollback: 0,
      fontFamily: getComputedStyle(host).fontFamily,
    })
    const fit = new FitAddon()
    terminal.loadAddon(fit)
    let disposed = false
    let frame = 0
    const update = () => {
      if (disposed) return
      const { fontSize, lineHeight, letterSpacing } = getTerminalAppearance(
        $appearance.get().terminal
      )
      terminal.options = {
        fontSize,
        lineHeight,
        letterSpacing,
        theme: getTerminalTheme(host),
      }
      cancelAnimationFrame(frame)
      frame = requestAnimationFrame(() => {
        if (terminal.element) fit.fit()
      })
    }
    const stopAppearance = $appearance.subscribe(update)
    const observer = new ResizeObserver(update)
    const themeObserver = new MutationObserver(update)
    observer.observe(host)
    themeObserver.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ["class", "data-theme"],
    })
    const mount = () => {
      if (disposed) return
      terminal.open(host)
      terminal.write(
        '\x1b[?25l$ printf "Hello, 世界"\r\nHello, 世界\r\n0123456789 _ → ─│┌┐└┘\r\n\x1b[32mready\x1b[0m'
      )
      update()
    }
    void document.fonts
      .load(`${terminal.options.fontSize}px ${terminal.options.fontFamily}`)
      .then(mount, mount)
    // 2. 离开设置页时释放显示终端与订阅。
    return () => {
      disposed = true
      stopAppearance()
      observer.disconnect()
      themeObserver.disconnect()
      cancelAnimationFrame(frame)
      terminal.dispose()
    }
  }, [])
  return (
    <div
      ref={hostRef}
      className="appearance-terminal-preview h-40 min-w-0 overflow-hidden bg-background text-code"
    />
  )
}
