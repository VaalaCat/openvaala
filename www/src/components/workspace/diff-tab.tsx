import { useFileDefaultExecutor } from "@/hooks/use-work-location"
import { fileSelection } from "@/lib/workspace/file-document"
import { ReferenceSelection } from "../conversation/reference-selection"
import type { TabWorkspace } from "@/lib/workspace/tab-workspace"
import { EditorView } from "@codemirror/view"
import { FileBreadcrumb } from "./file-breadcrumb"
import { useEffect, useRef } from "react"
import { MergeView } from "@codemirror/merge"
import { useQuery } from "@tanstack/react-query"
import { useTranslation } from "react-i18next"
import { RefreshCwIcon, ArrowRightIcon } from "lucide-react"
import { useServerConnection } from "@/components/server-connection-provider"
import { FileNotice } from "./file-notice"
import { LatticeLoader } from "@/components/base/lattice-loader"
import { Button } from "@/components/ui/button"
import type { FileLocation, GitFileChange } from "@/lib/api/protocol.gen"
import { diffOptions } from "@/lib/query/files"
import {
  fileEditorExtensions,
  fileLanguage,
  languageCompartment,
} from "@/lib/workspace/file-language"

export function FileComparison({
  left,
  right,
  leftPath,
  rightPath,
}: {
  left: string
  right: string
  leftPath: string
  rightPath: string
}) {
  const host = useRef<HTMLDivElement>(null)
  useEffect(() => {
    const merge = new MergeView({
      parent: host.current!,
      a: { doc: left, extensions: fileEditorExtensions(left, true) },
      b: { doc: right, extensions: fileEditorExtensions(right, true) },
      gutter: true,
    })
    let mounted = true
    for (const [view, path] of [
      [merge.a, leftPath],
      [merge.b, rightPath],
    ] as const) {
      view.dom.dataset.ref = view === merge.a ? "HEAD" : "worktree"
      void fileLanguage(path).then((lang) => {
        if (mounted)
          view.dispatch({ effects: languageCompartment.reconfigure(lang) })
      })
    }
    return () => {
      mounted = false
      merge.destroy()
    }
  }, [left, right, leftPath, rightPath])
  return (
    <div
      ref={host}
      className="file-comparison min-h-0 min-w-0 flex-1 overflow-auto text-code-reading"
    />
  )
}
export function DiffTab({
  location,
  change,
  workspace,
}: {
  location: FileLocation
  workspace: TabWorkspace
  change: GitFileChange
}) {
  const { t } = useTranslation()
  const query = useQuery(diffOptions(useServerConnection(), location, change))
  const defaultID = useFileDefaultExecutor(location.conversation_id)
  const old = change.old_path ?? location.path
  return (
    <section className="file-pane">
      <header className="file-toolbar">
        <div className="flex min-w-0 items-center gap-2 text-table color-supporting">
          <span className="shrink-0">HEAD</span>
          {old !== location.path && <FileBreadcrumb path={old} />}
          <ArrowRightIcon aria-hidden className="size-4 shrink-0" />
          <FileBreadcrumb
            path={location.path}
            executor={
              location.executor_id !== defaultID
                ? location.executor_id
                : undefined
            }
          />
        </div>
        <Button
          variant="ghost"
          size="icon"
          aria-label={t("files.refresh")}
          onClick={() => void query.refetch()}
        >
          <RefreshCwIcon />
        </Button>
      </header>
      {query.isError ? (
        <FileNotice error={query.error} onRetry={() => void query.refetch()} />
      ) : !query.data ? (
        <FileNotice>
          <LatticeLoader aria-label={t("common.loading")} />
        </FileNotice>
      ) : query.data.some((f) => f?.is_binary || f?.too_large) ? (
        <FileNotice>
          {t(
            query.data.some((f) => f?.too_large)
              ? "files.large"
              : "files.binary"
          )}
        </FileNotice>
      ) : (
        <ReferenceSelection
          editor
          workspace={workspace}
          read={(_, target) => {
            const view = EditorView.findFromDOM(target)
            const head = view?.dom.dataset.ref === "HEAD"
            const disk = query.data?.[head ? 0 : 1]
            return view && disk
              ? fileSelection(
                  view,
                  { ...location, path: head ? old : location.path },
                  disk,
                  head ? "HEAD" : "worktree"
                )
              : []
          }}
        >
          <FileComparison
            left={query.data[0]?.content ?? ""}
            right={query.data[1]?.content ?? ""}
            leftPath={old}
            rightPath={location.path}
          />
        </ReferenceSelection>
      )}
    </section>
  )
}
