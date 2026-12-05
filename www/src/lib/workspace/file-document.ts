import type { EditorView } from "@codemirror/view"
import type { ReferenceContent } from "../api/protocol.gen"
import { EditorState, type Text } from "@codemirror/state"
import { atom } from "nanostores"
import type { QueryClient } from "@tanstack/react-query"
import type { FileLocation, ReadFileResult } from "../api/protocol.gen"
import type { ServerConnection } from "../api/server-connection"
import { RpcError } from "../rpc-error"
import { sessionFilesKey } from "../query/files"
import { fileEditorExtensions } from "./file-language"

// 一个 file 标签持有唯一的编辑文档。离开页面后保留选择区、撤销栈、磁盘基线和保存结果。
export class FileDocument {
  editor?: EditorState
  private baseline?: Text
  private revision = ""
  readonly $position = atom<
    { line: number; column?: number; endLine?: number } | undefined
  >()
  readonly $dirty = atom(false)
  readonly $busy = atom(false)
  readonly $error = atom<unknown>(null)
  readonly $disk = atom<ReadFileResult | undefined>()
  readonly $conflict = atom<ReadFileResult | "missing" | undefined>()
  readonly location: FileLocation
  private connection: ServerConnection
  private queries: QueryClient
  constructor(
    location: FileLocation,
    connection: ServerConnection,
    queries: QueryClient
  ) {
    this.location = location
    this.connection = connection
    this.queries = queries
  }
  async load() {
    if (this.$busy.get() || this.$disk.get()) return
    this.$busy.set(true)
    this.$error.set(null)
    try {
      this.useDisk(
        await this.connection.call("file/read", { location: this.location })
      )
    } catch (error) {
      this.$error.set(error)
    } finally {
      this.$busy.set(false)
    }
  }
  useDisk(disk: ReadFileResult) {
    this.editor =
      disk.is_binary || disk.too_large
        ? undefined
        : EditorState.create({
            doc: disk.content,
            extensions: fileEditorExtensions(disk.content, disk.read_only),
          })
    this.baseline = this.editor?.doc
    this.revision = disk.revision
    this.$disk.set({ ...disk, content: "" })
    this.$dirty.set(false)
    this.$conflict.set(undefined)
    this.$error.set(null)
  }
  update(state: EditorState) {
    const changed = state.doc !== this.editor?.doc
    this.editor = state
    if (changed) this.$dirty.set(!this.baseline?.eq(state.doc))
  }
  async save(overwrite = false) {
    const editor = this.editor
    if (!editor || this.$busy.get() || this.$disk.get()?.read_only) return
    const conflict = this.$conflict.get()
    if (conflict && !overwrite) return
    this.$busy.set(true)
    this.$error.set(null)
    try {
      const saved = await this.connection.call("file/write", {
        location: this.location,
        content: editor.sliceDoc(),
        base_revision:
          overwrite && conflict
            ? conflict === "missing"
              ? "missing"
              : conflict.revision
            : this.revision,
      })
      this.baseline = editor.doc
      this.revision = saved.revision
      this.$dirty.set(!this.editor?.doc.eq(editor.doc))
      this.$conflict.set(undefined)
      void this.queries.invalidateQueries({
        queryKey: sessionFilesKey(this.connection.getServerID(), this.location),
      })
    } catch (error) {
      if (error instanceof RpcError && error.data?.code === "file_changed") {
        try {
          this.$conflict.set(
            await this.connection.call("file/read", { location: this.location })
          )
        } catch (readError) {
          if (
            readError instanceof RpcError &&
            readError.data?.code === "file_not_found"
          )
            this.$conflict.set("missing")
          else this.$error.set(readError)
        }
      } else this.$error.set(error)
    } finally {
      this.$busy.set(false)
    }
  }
}

// 用选区当时的文档取整行，而不是重读文件或从高亮后的 DOM 拼正文。
export function fileSelection(
  view: EditorView,
  location: FileLocation,
  disk: ReadFileResult,
  ref: string
): ReferenceContent[] {
  const { doc, selection } = view.state
  return selection.ranges.flatMap((range) => {
    if (range.empty) return []
    const start = doc.lineAt(range.from),
      end = doc.lineAt(range.to - 1)
    const absolute = disk.cwd.replace(/\/$/, "") + "/" + location.path
    const uri =
      "file://" +
      absolute.split("/").map(encodeURIComponent).join("/") +
      `#L${start.number}:${end.number}`
    return [
      {
        source: {
          kind: "file",
          location: { ...location, executor_id: disk.executor_id },
          uri,
          start_line: start.number,
          end_line: end.number,
          ref,
        },
        excerpt: view.state.sliceDoc(start.from, end.to),
        comment: "",
      },
    ]
  })
}
