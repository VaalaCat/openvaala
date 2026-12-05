import {
  EditorState,
  Compartment,
  StateField,
  StateEffect,
} from "@codemirror/state"
import {
  EditorView,
  Decoration,
  type DecorationSet,
  highlightActiveLine,
  highlightActiveLineGutter,
  keymap,
  lineNumbers,
} from "@codemirror/view"
import { defaultKeymap, history, historyKeymap } from "@codemirror/commands"
import { getFileLanguage } from "../language-id"
import {
  HighlightStyle,
  syntaxHighlighting,
  LanguageDescription,
} from "@codemirror/language"
import { tags } from "@lezer/highlight"

export const languageCompartment = new Compartment()
export const revealLines = StateEffect.define<DecorationSet>()
const sourceLines = StateField.define<DecorationSet>({
  create: () => Decoration.none,
  update: (value, tr) =>
    tr.effects.find((e) => e.is(revealLines))?.value ?? value.map(tr.changes),
  provide: (field) => EditorView.decorations.from(field),
})
const editorSurface = EditorView.theme({
  "&": { backgroundColor: "var(--background)", color: "var(--foreground)" },
  ".cm-gutters": {
    backgroundColor: "var(--background)",
    color: "var(--muted-foreground)",
    border: "none",
  },
  ".cm-activeLine, .cm-activeLineGutter": {
    backgroundColor: "color-mix(in srgb, var(--foreground) 4%, transparent)",
  },
})
const colors = HighlightStyle.define([
  { tag: [tags.keyword, tags.operator], color: "var(--ansi-magenta)" },
  { tag: [tags.string, tags.special(tags.string)], color: "var(--success)" },
  { tag: [tags.number, tags.bool, tags.literal], color: "var(--warning)" },
  {
    tag: [tags.propertyName, tags.attributeName, tags.labelName, tags.meta],
    color: "var(--ansi-cyan)",
  },
  { tag: [tags.attributeValue, tags.url], color: "var(--success)" },
  { tag: tags.comment, color: "var(--muted-foreground)", fontStyle: "italic" },
  {
    tag: [
      tags.typeName,
      tags.className,
      tags.function(tags.variableName),
      tags.function(tags.propertyName),
      tags.tagName,
      tags.heading,
      tags.link,
    ],
    color: "var(--info)",
  },
])
export function fileEditorExtensions(content: string, readOnly: boolean) {
  return [
    EditorState.allowMultipleSelections.of(true),
    lineNumbers(),
    editorSurface,
    sourceLines,
    highlightActiveLine(),
    highlightActiveLineGutter(),
    history(),
    keymap.of([...defaultKeymap, ...historyKeymap]),
    EditorState.readOnly.of(readOnly),
    EditorView.editable.of(!readOnly),
    EditorState.lineSeparator.of(
      content.includes("\r\n") && !/(?:^|[^\r])\n/.test(content) ? "\r\n" : "\n"
    ),
    syntaxHighlighting(colors),
    languageCompartment.of([]),
  ]
}
// Shiki 与 CM6 仅在语法包命名不同时转换；catalog 负责精确文件名和其余语言。
const editorNames: Record<string, string> = {
  shellscript: "Shell",
  docker: "Dockerfile",
  jsonc: "JSON",
  proto: "ProtoBuf",
}
export async function fileLanguage(path: string) {
  const id = getFileLanguage(path)
  if (id === "csv") return []
  try {
    const { languages } = await import("@codemirror/language-data")
    const filename = path.split(/[\\/]/).at(-1) ?? path
    const desc =
      LanguageDescription.matchFilename(languages, filename) ??
      LanguageDescription.matchLanguageName(
        languages,
        Object.hasOwn(editorNames, id) ? editorNames[id] : id,
        false
      )
    return desc ? await desc.load() : []
  } catch (error) {
    console.error("Cannot load editor language:", path, error)
    return []
  }
}
