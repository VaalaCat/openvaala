import { useFileDefaultExecutor } from "@/hooks/use-work-location"
import {
  Tooltip,
  TooltipTrigger,
  TooltipContent,
} from "@/components/ui/tooltip"
import { createContext, use, useState, type ReactNode } from "react"
import {
  useQuery,
  useQueryClient,
  type UseQueryResult,
} from "@tanstack/react-query"
import { useTranslation } from "react-i18next"
import {
  FolderIcon,
  FolderOpenIcon,
  FileCodeIcon,
  RefreshCwIcon,
  GitBranchIcon,
} from "lucide-react"
import { Button } from "@/components/ui/button"
import { FileNotice } from "./file-notice"
import { LatticeLoader } from "@/components/base/lattice-loader"
import { useServerConnection } from "@/components/server-connection-provider"
import type {
  FileLocation,
  ListFilesResult,
  GitFileChange,
  GitStatusResult,
} from "@/lib/api/protocol.gen"
import { directoryOptions, sessionFilesKey } from "@/lib/query/files"

export type OpenWorkspaceFile = (
  location: FileLocation,
  change?: GitFileChange
) => void
const letters: Record<string, string> = {
  added: "A",
  modified: "M",
  renamed: "R",
  deleted: "D",
  untracked: "?",
}
const FileSelection = createContext<[string, (path: string) => void] | null>(
  null
)

// 文件、目录与改动共用整行点击区域，层级只移动图标和文字。
function FileRow({
  path,
  depth = 0,
  icon,
  label,
  expanded,
  onClick,
}: {
  path: string
  depth?: number
  icon: ReactNode
  label: string
  expanded?: boolean
  onClick(): void
}) {
  const [selected, select] = use(FileSelection)!
  return (
    <Button
      variant="ghost"
      className="file-row"
      aria-current={selected === path || undefined}
      aria-expanded={expanded}
      style={{ paddingInlineStart: 6 + depth * 20 }}
      onClick={() => {
        select(path)
        onClick()
      }}
    >
      {icon}
      <span className="text-table font-normal whitespace-nowrap">{label}</span>
    </Button>
  )
}

export function FilesPanel({
  location,
  onOpen,
  changes,
}: {
  location: FileLocation
  onOpen: OpenWorkspaceFile
  changes?: GitStatusResult
}) {
  const { t } = useTranslation()
  const connection = useServerConnection()
  const client = useQueryClient()
  const defaultID = useFileDefaultExecutor(location.conversation_id)
  const selection = useState("")
  const root = useQuery({
    ...directoryOptions(connection, location),
    enabled: !changes,
  })
  const listing = changes ?? root.data
  return (
    <section className="file-pane file-panel-section">
      <header className="file-toolbar">
        <div className="flex min-w-0 items-center gap-1 text-table font-normal color-supporting">
          {listing && (
            <>
              <Tooltip>
                <TooltipTrigger
                  render={<span tabIndex={0} className="ms-1 truncate" />}
                >
                  {listing.cwd.split("/").filter(Boolean).at(-1) ?? listing.cwd}
                  {listing.executor_id && listing.executor_id !== defaultID && (
                    <span className="color-muted">@{listing.executor_id}</span>
                  )}
                </TooltipTrigger>
                <TooltipContent className="text-caption wrap-anywhere">
                  {listing.cwd}
                </TooltipContent>
              </Tooltip>
            </>
          )}
          {changes ? (
            <>
              <GitBranchIcon className="ms-1 size-4 shrink-0" />
              <span className="truncate">{changes.branch || "HEAD"}</span>
            </>
          ) : (
            !listing && t("files.title")
          )}
        </div>
        <Button
          variant="ghost"
          size="icon"
          aria-label={t("files.refresh")}
          onClick={() =>
            void client.invalidateQueries({
              queryKey: sessionFilesKey(connection.getServerID(), location),
            })
          }
        >
          <RefreshCwIcon />
        </Button>
      </header>
      <div
        className="min-h-0 min-w-0 flex-1 overflow-auto"
        data-scroll-density="thin"
      >
        <div className="w-max min-w-full [&_.file-notice]:[contain:inline-size]">
          <FileSelection value={selection}>
            {changes ? (
              changes.files.length ? (
                changes.files.map((change) => (
                  <FileRow
                    key={change.path}
                    path={change.path}
                    icon={
                      <span
                        className="w-4 shrink-0 text-table font-normal"
                        data-file-kind={change.kind}
                      >
                        {letters[change.kind]}
                      </span>
                    }
                    label={
                      change.old_path
                        ? `${change.old_path} → ${change.path}`
                        : change.path
                    }
                    onClick={() =>
                      onOpen(
                        {
                          ...location,
                          executor_id: changes.executor_id,
                          path: change.path,
                        },
                        change
                      )
                    }
                  />
                ))
              ) : (
                <FileNotice>{t("files.clean")}</FileNotice>
              )
            ) : (
              <DirectoryContents
                query={root}
                location={location}
                onOpen={onOpen}
              />
            )}
          </FileSelection>
        </div>
      </div>
    </section>
  )
}
function DirectoryContents({
  query,
  location,
  onOpen,
}: {
  query: UseQueryResult<ListFilesResult>
  location: FileLocation
  onOpen: OpenWorkspaceFile
}) {
  const { t } = useTranslation()
  if (query.isError)
    return (
      <FileNotice error={query.error} onRetry={() => void query.refetch()} />
    )
  if (!query.data)
    return (
      <FileNotice>
        <LatticeLoader aria-label={t("common.loading")} />
      </FileNotice>
    )
  const { executor_id, entries } = query.data

  return entries.length ? (
    entries.map((e) => {
      const child = {
        ...location,
        path: location.path ? `${location.path}/${e.name}` : e.name,
      }
      return e.is_directory ? (
        <Directory
          key={e.name}
          name={e.name}
          location={child}
          onOpen={onOpen}
        />
      ) : (
        <FileRow
          key={e.name}
          path={child.path}
          depth={child.path.split("/").length - 1}
          icon={<FileCodeIcon />}
          label={e.name}
          onClick={() => onOpen({ ...child, executor_id })}
        />
      )
    })
  ) : !location.path ? (
    <FileNotice>{t("files.empty")}</FileNotice>
  ) : null
}
function Directory({
  name,
  location,
  onOpen,
}: {
  name: string
  location: FileLocation
  onOpen: OpenWorkspaceFile
}) {
  const [open, setOpen] = useState(false)
  const query = useQuery({
    ...directoryOptions(useServerConnection(), location),
    enabled: open,
  })
  return (
    <>
      <FileRow
        path={location.path}
        depth={location.path.split("/").length - 1}
        expanded={open}
        icon={open ? <FolderOpenIcon /> : <FolderIcon />}
        label={name}
        onClick={() => setOpen(!open)}
      />
      {open && (
        <DirectoryContents query={query} location={location} onOpen={onOpen} />
      )}
    </>
  )
}
