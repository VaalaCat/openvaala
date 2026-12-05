import { Fragment } from "react"
import {
  Breadcrumb,
  BreadcrumbList,
  BreadcrumbItem,
  BreadcrumbSeparator,
} from "@/components/ui/breadcrumb"

// 跨 Executor 的路径在末段附上来源；路径段保持原顺序，绝对路径保留根标记。
export function FileBreadcrumb({
  path,
  executor,
}: {
  path: string
  executor?: string
}) {
  const parts = path.split("/").filter(Boolean)
  if (path.startsWith("/")) parts[0] = "/" + (parts[0] ?? "")
  return (
    <div className="flex min-w-0 items-center gap-2 text-table font-normal color-supporting">
      <Breadcrumb aria-label={path} className="min-w-0">
        <BreadcrumbList className="flex-nowrap gap-1 overflow-hidden text-table color-supporting">
          {parts.map((part, i) => (
            <Fragment key={i}>
              {i > 0 && <BreadcrumbSeparator className="shrink-0" />}
              <BreadcrumbItem className="min-w-0 last:max-w-full last:shrink-0">
                <span className="truncate">
                  {part}
                  {i === parts.length - 1 && executor && (
                    <span className="color-muted">@{executor}</span>
                  )}
                </span>
              </BreadcrumbItem>
            </Fragment>
          ))}
        </BreadcrumbList>
      </Breadcrumb>
    </div>
  )
}
