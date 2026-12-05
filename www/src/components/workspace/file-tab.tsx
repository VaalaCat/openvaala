import { useFileDefaultExecutor } from "@/hooks/use-work-location"
import { ImageViewer } from "@/components/base/image-preview"
import { fileSelection } from "@/lib/workspace/file-document"
import { ReferenceSelection } from "../conversation/reference-selection"
import type { TabWorkspace } from "@/lib/workspace/tab-workspace"
import { FileBreadcrumb } from "./file-breadcrumb"
import { useEffect, useRef, useState } from "react"
import { Decoration, EditorView } from "@codemirror/view"
import { useStore } from "@nanostores/react"
import { useTranslation } from "react-i18next"
import { SaveIcon } from "lucide-react"
import { FileComparison } from "./diff-tab"
import type { FileDocument } from "@/lib/workspace/file-document"
import {
  fileLanguage,
  languageCompartment,
  revealLines,
} from "@/lib/workspace/file-language"
import { Button } from "@/components/ui/button"
import { FileNotice } from "./file-notice"
import { LatticeLoader } from "@/components/base/lattice-loader"

export function FileTab({
  file,
  onAcceptDeletion,
  workspace,
}: {
  workspace: TabWorkspace
  file: FileDocument
  onAcceptDeletion: () => void
}) {
  const { t } = useTranslation()
  const disk = useStore(file.$disk)
  const defaultID = useFileDefaultExecutor(file.location.conversation_id)
  const executor =
    disk?.executor_id !== defaultID ? disk?.executor_id : undefined
  const conflict = useStore(file.$conflict)
  const error = useStore(file.$error)
  const busy = useStore(file.$busy)
  const dirty = useStore(file.$dirty)
  const [compare, setCompare] = useState(false)
  const host = useRef<HTMLDivElement>(null)
  const showCompare = compare && !!conflict
  useEffect(() => {
    void file.load()
  }, [file])
  useEffect(() => {
    if (!host.current || !disk || !file.editor || showCompare) return
    const view = new EditorView({
      state: file.editor,
      parent: host.current,
      dispatchTransactions(tr, v) {
        v.update(tr)
        file.update(v.state)
      },
    })
    let flashTimer: ReturnType<typeof setTimeout> | undefined
    const stop = file.$position.subscribe((pos) => {
      if (!pos) return
      const l = view.state.doc.line(
        Math.max(1, Math.min(pos.line, view.state.doc.lines))
      )
      const at = Math.min(l.to, l.from + (pos.column ?? 1) - 1)
      const last = pos.endLine
        ? view.state.doc.line(
            Math.min(view.state.doc.lines, Math.max(l.number, pos.endLine))
          )
        : l
      const effects = [EditorView.scrollIntoView(at, { y: "center" })]
      clearTimeout(flashTimer)
      if (pos.endLine) {
        const line = Decoration.line({ class: "reference-source-line" })
        effects.push(
          revealLines.of(
            Decoration.set(
              Array.from({ length: last.number - l.number + 1 }, (_, i) =>
                line.range(view.state.doc.line(l.number + i).from)
              )
            )
          )
        )
        flashTimer = setTimeout(
          () => view.dispatch({ effects: revealLines.of(Decoration.none) }),
          1800
        )
      } else effects.push(revealLines.of(Decoration.none))
      view.dispatch({
        selection: { anchor: at, head: pos.endLine ? last.to : at },
        effects,
      })
      file.$position.set(undefined)
    })
    let mounted = true
    void fileLanguage(file.location.path).then((lang) => {
      if (mounted)
        view.dispatch({ effects: languageCompartment.reconfigure(lang) })
    })
    return () => {
      mounted = false
      stop()
      clearTimeout(flashTimer)
      if (flashTimer)
        view.dispatch({ effects: revealLines.of(Decoration.none) })
      view.destroy()
    }
  }, [file, disk, showCompare])
  return (
    <section
      className="file-pane"
      onKeyDown={(e) => {
        if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "s") {
          e.preventDefault()
          if (dirty && !conflict) void file.save()
        }
      }}
    >
      {!disk?.image && (
        <header className="file-toolbar">
          <FileBreadcrumb path={file.location.path} executor={executor} />
          <Button
            variant="ghost"
            disabled={!dirty || busy || !!conflict}
            onClick={() => void file.save()}
          >
            <SaveIcon data-icon="inline-start" />
            {t("files.save")}
          </Button>
        </header>
      )}
      {!!error && (
        <FileNotice
          error={error}
          onRetry={() => void (disk ? file.save(!!conflict) : file.load())}
        />
      )}
      {disk?.read_only && (
        <FileNotice warning>{t("files.readOnly")}</FileNotice>
      )}
      {conflict && (
        <FileNotice>
          <div className="flex flex-wrap items-center gap-1 text-ui">
            <span>{t("files.changed")}</span>
            <Button variant="ghost" onClick={() => setCompare(!compare)}>
              {t(showCompare ? "files.back" : "files.compare")}
            </Button>
            <Button
              variant="ghost"
              disabled={busy}
              onClick={() => {
                setCompare(false)
                if (conflict === "missing") onAcceptDeletion()
                else file.useDisk(conflict)
              }}
            >
              {t("files.useDisk")}
            </Button>
            <Button
              variant="outline"
              disabled={busy || (conflict !== "missing" && conflict.too_large)}
              onClick={() => {
                setCompare(false)
                void file.save(true)
              }}
            >
              {t("files.overwrite")}
            </Button>
          </div>
        </FileNotice>
      )}
      {!disk && !error ? (
        <FileNotice>
          <LatticeLoader aria-label={t("common.loading")} />
        </FileNotice>
      ) : disk?.image ? (
        <ImageViewer
          key={file.location.path}
          alt={file.location.path}
          src={`data:${disk.image.mime};base64,${disk.image.data}`}
          title={
            <FileBreadcrumb path={file.location.path} executor={executor} />
          }
        />
      ) : disk?.too_large || disk?.is_binary ? (
        <FileNotice>
          {t(disk.too_large ? "files.large" : "files.binary")}
        </FileNotice>
      ) : showCompare && conflict ? (
        conflict !== "missing" && (conflict.too_large || conflict.is_binary) ? (
          <FileNotice>
            {t(conflict.too_large ? "files.large" : "files.binary")}
          </FileNotice>
        ) : (
          <>
            <FileNotice>
              {t(
                conflict === "missing"
                  ? "files.deletedCompare"
                  : "files.diskCompare"
              )}
            </FileNotice>
            <FileComparison
              left={conflict === "missing" ? "" : conflict.content}
              right={file.editor?.sliceDoc() ?? ""}
              leftPath={file.location.path}
              rightPath={file.location.path}
            />
          </>
        )
      ) : (
        <ReferenceSelection
          editor
          workspace={workspace}
          read={(_, target) => {
            const view = EditorView.findFromDOM(target)
            return view && disk
              ? fileSelection(view, file.location, disk, "worktree")
              : []
          }}
        >
          <div
            className="file-editor min-h-0 flex-1 text-code-reading"
            ref={host}
          />
        </ReferenceSelection>
      )}
    </section>
  )
}
