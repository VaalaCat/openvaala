import assert from "node:assert/strict"
import { test } from "node:test"
import {
  defaultAppearance,
  getTerminalAppearance,
  parseAppearance,
} from "./preferences"
import { useTestStorageEngine, setTestStorageKey } from "@nanostores/persistent"
import { $browserStream, $desktopTransferSize } from "./preferences"

for (const scenario of [
  { name: "broken JSON", saved: "{broken", expected: defaultAppearance },
  { name: "null", saved: "null", expected: defaultAppearance },
  { name: "non-object", saved: '"dark"', expected: defaultAppearance },
  {
    name: "missing fields",
    saved: '{"mode":"dark"}',
    expected: { ...defaultAppearance, mode: "dark" },
  },
  {
    name: "independent valid fields",
    saved:
      '{"mode":"unknown","theme":"blue","bodyFont":"system","headingFont":"unknown"}',
    expected: { ...defaultAppearance, theme: "blue", bodyFont: "system" },
  },
  {
    name: "all selected fields",
    saved:
      '{"mode":"light","theme":"blue","bodyFont":"jetbrains-mono","headingFont":"noto-serif"}',
    expected: {
      ...defaultAppearance,
      mode: "light",
      theme: "blue",
      bodyFont: "jetbrains-mono",
      headingFont: "noto-serif",
    },
  },
  {
    name: "independent typography groups",
    saved: JSON.stringify({
      body: { fontSize: 18, lineHeight: 28, paragraphSpacing: 16 },
      code: { paddingX: 20 },
      terminal: { lineHeight: 1.05, padding: 0, letterSpacing: 0.5 },
    }),
    expected: {
      ...defaultAppearance,
      body: { fontSize: 18, lineHeight: 28, paragraphSpacing: 16 },
      code: { ...defaultAppearance.code, paddingX: 20 },
      terminal: {
        ...defaultAppearance.terminal,
        lineHeight: 1.05,
        padding: 0,
        letterSpacing: 0.5,
      },
    },
  },
  {
    name: "invalid sizes do not discard valid siblings",
    saved: JSON.stringify({
      body: { fontSize: "18", lineHeight: 22, paragraphSpacing: -4 },
      code: { fontSize: 1000, paddingX: 3 },
      terminal: { lineHeight: 1.01, padding: 12, letterSpacing: null },
    }),
    expected: {
      ...defaultAppearance,
      body: { ...defaultAppearance.body, lineHeight: 22 },
      terminal: { ...defaultAppearance.terminal, padding: 12 },
    },
  },
  {
    name: "invalid types and extra fields",
    saved:
      '{"mode":true,"theme":1,"bodyFont":[],"headingFont":{},"radius":"large"}',
    expected: defaultAppearance,
  },
]) {
  test(`saved appearance: ${scenario.name}`, () => {
    assert.deepEqual(parseAppearance(scenario.saved), scenario.expected)
  })
}

for (const [stored, quality, max_fps] of [
  ["{broken", 85, 30],
  ['{"quality":92,"max_fps":60}', 92, 60],
] as const) {
  test(`restores browser stream preferences from ${stored}`, () => {
    useTestStorageEngine()
    setTestStorageKey("openvaala.browserStream", stored)
    assert.deepEqual($browserStream.get(), { quality, max_fps })
  })
}

for (const { name, saved, isMobile, expected } of [
  {
    name: "desktop defaults",
    saved: "{}",
    isMobile: false,
    expected: [13, 1.1, 8, 8],
  },
  {
    name: "mobile defaults",
    saved: "{}",
    isMobile: true,
    expected: [10, 1, 4, 8],
  },
  {
    name: "explicit desktop-sized preferences on mobile",
    saved: '{"terminal":{"fontSize":13,"lineHeight":1.1,"padding":8}}',
    isMobile: true,
    expected: [13, 1.1, 8, 8],
  },
  {
    name: "minimum font size and zero padding",
    saved: '{"terminal":{"fontSize":4,"padding":0}}',
    isMobile: true,
    expected: [4, 1, 0, 0],
  },
  {
    name: "sizes above the maximum revert to viewport default",
    saved: '{"terminal":{"fontSize":25}}',
    isMobile: true,
    expected: [10, 1, 4, 8],
  },
]) {
  test(`terminal appearance: ${name}`, () => {
    const { fontSize, lineHeight, paddingX, paddingY } = getTerminalAppearance(
      parseAppearance(saved).terminal,
      isMobile
    )
    assert.deepEqual([fontSize, lineHeight, paddingX, paddingY], expected)
  })
}

for (const [stored, expected] of [
  ["original", "auto"],
  ["auto", "auto"],
  ["", "auto"],
  ["50", 50],
  ["75", 75],
  ["20", 20],
  ["100", 100],
  ["19", "auto"],
  ["101", "auto"],
  ["55.5", "auto"],
  ["63", 63],
] as const) {
  test(`saved desktop transfer size: ${JSON.stringify(stored)}`, () => {
    useTestStorageEngine()
    setTestStorageKey("openvaala.desktopTransferSize", stored)
    assert.equal($desktopTransferSize.get(), expected)
  })
}
