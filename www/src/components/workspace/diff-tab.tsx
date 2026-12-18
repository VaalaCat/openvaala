import { useFileDefaultExecutor } from "@/hooks/use-work-location"
import { useIsMobile } from "@/hooks/use-mobile"
import { useStore } from "@nanostores/react"
import {
  $gitDiffLayout,
  type GitDiffLayout,
} from "@/lib/appearance/preferences"
import { fileSelection } from "@/lib/workspace/file-document"
import { ReferenceSelection } from "../conversation/reference-selection"
import type { TabWorkspace } from "@/lib/workspace/tab-workspace"
import { EditorState } from "@codemirror/state"
import { EditorView } from "@codemirror/view"
import { FileBreadcrumb } from "./file-breadcrumb"
import { useEffect, useRef } from "react"
import { MergeView, unifiedMergeView } from "@codemirror/merge"
import { useQuery } from "@tanstack/react-query"
import { useTranslation } from "react-i18next"
import {
  RefreshCwIcon,
  ArrowRightIcon,
  Columns2Icon,
  Rows2Icon,
} from "lucide-react"
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip"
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
  gitLayout,
}: {
  left: string
  right: string
  leftPath: string
  rightPath: string
  gitLayout?: GitDiffLayout
}) {
  const { t } = useTranslation()
  const host = useRef<HTMLDivElement>(null)
  useEffect(() => {
    const expandLines = t("files.expandLines", { lines: "$" })
    const phrases = EditorState.phrases.of({
      "$ unchanged lines": expandLines,
      "$ more lines": expandLines,
    })
    const parent = host.current!
    const collapseUnchanged = gitLayout ? { margin: 3, minSize: 4 } : undefined
    const extensions = [fileEditorExtensions(right, true), phrases]
    const merge =
      gitLayout === "unified"
        ? new EditorView({
            parent,
            doc: right,
            extensions: [
              extensions,
              unifiedMergeView({
                original: left,
                mergeControls: false,
                collapseUnchanged,
              }),
            ],
          })
        : new MergeView({
            parent,
            a: {
              doc: left,
              extensions: [fileEditorExtensions(left, true), phrases],
            },
            b: { doc: right, extensions },
            gutter: true,
            collapseUnchanged,
          })
    let mounted = true
    const views: [EditorView, string, string][] =
      merge instanceof MergeView
        ? [
            [merge.a, leftPath, "HEAD"],
            [merge.b, rightPath, "worktree"],
          ]
        : [[merge, rightPath, "worktree"]]
    for (const [view, path, ref] of views) {
      view.dom.dataset.ref = ref
      void fileLanguage(path).then((lang) => {
        if (mounted)
          view.dispatch({ effects: languageCompartment.reconfigure(lang) })
      })
    }
    return () => {
      mounted = false
      merge.destroy()
    }
  }, [left, right, leftPath, rightPath, gitLayout, t])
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
  const isMobile = useIsMobile()
  const layout = useStore($gitDiffLayout) ?? (isMobile ? "unified" : "split")
  const unified = layout === "unified"
  const switchLabel = t(
    unified ? "files.switchToSplit" : "files.switchToUnified"
  )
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
        <div className="flex shrink-0 items-center">
          <Tooltip>
            <TooltipTrigger
              render={
                <Button
                  variant="ghost"
                  size="icon"
                  aria-label={switchLabel}
                  onClick={() =>
                    $gitDiffLayout.set(unified ? "split" : "unified")
                  }
                />
              }
            >
              {unified ? <Columns2Icon /> : <Rows2Icon />}
            </TooltipTrigger>
            <TooltipContent className="text-caption">
              {switchLabel}
            </TooltipContent>
          </Tooltip>
          <Button
            variant="ghost"
            size="icon"
            aria-label={t("files.refresh")}
            onClick={() => void query.refetch()}
          >
            <RefreshCwIcon />
          </Button>
        </div>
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
            gitLayout={layout}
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
