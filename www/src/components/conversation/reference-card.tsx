import { parseURL } from "@/lib/utils"
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip"
import { useContext, useRef, useState } from "react"
import { defaultComponents } from "streamdown"
import { useTranslation } from "react-i18next"
import {
  ArrowUpRightIcon,
  FileTextIcon,
  QuoteIcon,
  XIcon,
  ScanSearchIcon,
  GlobeIcon,
  TerminalIcon,
} from "lucide-react"
import { ReferenceComment } from "./reference-comment"
import {
  getBrowserElementTitle,
  getBrowserLogLocation,
} from "@/lib/workspace/browser-session"
import { OverflowTooltip } from "@/components/base/overflow-tooltip"
import { Separator } from "@/components/ui/separator"
import { Button } from "@/components/ui/button"
import { Popover, PopoverTrigger } from "@/components/ui/popover"
import { Popover as Panel } from "@base-ui/react/popover"
import type { ReferenceContent } from "@/lib/api/protocol.gen"
import { ToolWorkspaceContext } from "@/lib/item-renderers"

export function ReferenceCard({
  reference,
  onChange,
  onRemove,
}: {
  reference: ReferenceContent
  onChange?: (comment: string) => void
  onRemove?: () => void
}) {
  const { t } = useTranslation()
  const scope = useContext(ToolWorkspaceContext)
  const workspace = scope?.workspace
  const { source, excerpt, comment } = reference
  const loc = source.location
  const element = source.browser_element
  const browserLog = source.kind === "browser_log"
  const logLocation = browserLog ? getBrowserLogLocation(source) : undefined
  const pathname =
    element && source.uri ? parseURL(source.uri)?.pathname : undefined
  const popup = useRef<HTMLDivElement>(null)
  const [boundary, setBoundary] = useState<HTMLElement | null>(null)
  const lines =
    source.start_line === source.end_line
      ? String(source.start_line)
      : `${source.start_line}-${source.end_line}`
  const snippet =
    loc || element || browserLog
      ? []
      : Array.from(excerpt.trim().replace(/\s+/g, " "))
  const label = browserLog
    ? excerpt.split(/\r?\n/, 1)[0].trim() || t("workspace.browser.console")
    : element
      ? getBrowserElementTitle(element, excerpt)
      : loc
        ? `${loc.path.split("/").at(-1)}:${lines}`
        : snippet.slice(0, 16).join("").trimEnd() +
            (snippet.length > 16 ? "…" : "") || t("reference.quoteSelection")
  const Icon = browserLog
    ? TerminalIcon
    : element
      ? ScanSearchIcon
      : loc
        ? FileTextIcon
        : QuoteIcon
  const contents = (
    <>
      <Icon className="size-4 shrink-0" />
      {element ? (
        <>
          <OverflowTooltip className="min-w-0 truncate text-code color-subtle">
            {label}
          </OverflowTooltip>
          <GlobeIcon className="size-3 shrink-0" aria-hidden />
          <OverflowTooltip className="max-w-1/3 shrink-0 truncate text-code">
            {pathname}
          </OverflowTooltip>
        </>
      ) : (
        <span
          className={loc ? "min-w-0 truncate text-code" : "min-w-0 truncate"}
        >
          {label}
        </span>
      )}
      {source.ref === "HEAD" && <span className="text-caption">HEAD</span>}
    </>
  )
  const jumpToSource = !workspace
    ? undefined
    : element
      ? () => workspace.openBrowser(element.executor_id, element.session_name)
      : loc?.conversation_id && loc.session_id
        ? () =>
            workspace.openFileAt(
              loc,
              source.start_line,
              1,
              source.end_line ?? source.start_line
            )
        : source.kind === "reply" &&
            source.conversation_id &&
            source.session_id &&
            source.item_id
          ? () =>
              workspace.openReplyAt(
                source.conversation_id!,
                source.session_id!,
                source.item_id!,
                excerpt
              )
          : undefined
  const header = (
    <div className="flex min-w-0 items-center gap-2 px-2 py-1 text-ui color-muted">
      <div className="flex min-w-0 flex-1 items-center gap-1 whitespace-nowrap">
        <Icon aria-hidden className="size-4 shrink-0" />
        {element ? (
          <OverflowTooltip className="truncate text-code">
            {pathname}
          </OverflowTooltip>
        ) : logLocation ? (
          <Tooltip>
            <TooltipTrigger
              delay={600}
              render={
                <span
                  dir="rtl"
                  className="block min-w-0 truncate text-left text-code"
                />
              }
            >
              <bdi dir="ltr">{logLocation.label}</bdi>
            </TooltipTrigger>
            <TooltipContent className="text-caption wrap-anywhere">
              {logLocation.full}
            </TooltipContent>
          </Tooltip>
        ) : loc ? (
          <span className="inline-flex max-w-full min-w-0 items-baseline">
            <span
              dir="rtl"
              title={`${loc.path}:${lines}`}
              className="min-w-0 truncate text-left text-code"
            >
              <bdi dir="ltr">{`${loc.path}:${lines}`}</bdi>
            </span>
            {loc.executor_id &&
              loc.executor_id !== scope?.defaultExecutorID && (
                <span
                  title={loc.executor_id}
                  className="max-w-1/4 shrink-0 truncate text-code color-muted"
                >
                  @{loc.executor_id}
                </span>
              )}
          </span>
        ) : (
          <span>{t("reference.quoteSelection")}</span>
        )}
      </div>
      {jumpToSource && (
        <Panel.Close
          render={
            <Button
              type="button"
              size="sm"
              variant="ghost"
              className="ms-auto shrink-0 cursor-pointer rounded-none px-1 text-ui pointer-coarse:min-h-11"
            />
          }
          onClick={jumpToSource}
        >
          <ArrowUpRightIcon data-icon="inline-start" aria-hidden />
          {element ? t("reference.openBrowser") : t("reference.jumpToSource")}
        </Panel.Close>
      )}
    </div>
  )
  const preview = (
    <div className={loc ? "text-code-reading" : "text-caption"}>
      <defaultComponents.blockquote
        data-scroll-density="thin"
        className={
          loc
            ? "my-0 max-h-[6lh] overflow-auto whitespace-pre not-italic"
            : "my-0 max-h-[6lh] overflow-auto break-words whitespace-pre-wrap text-foreground"
        }
      >
        {excerpt}
      </defaultComponents.blockquote>
    </div>
  )
  const trigger = (
    <button
      type="button"
      className="inline-flex h-full min-w-0 cursor-pointer items-center gap-2 rounded-none px-2 text-ui text-foreground hover:bg-accent aria-expanded:bg-accent"
    />
  )
  return (
    <span
      className={
        onRemove
          ? "inline-flex h-10 max-w-full min-w-0 items-center rounded-none bg-muted/50"
          : "inline-flex h-10 max-w-full min-w-0 items-center rounded-none border border-input bg-background"
      }
    >
      <Popover>
        <PopoverTrigger
          render={trigger}
          ref={(node) => {
            setBoundary(node?.closest<HTMLElement>(".flexlayout__tab") ?? null)
          }}
        >
          {contents}
        </PopoverTrigger>
        <Panel.Portal>
          <Panel.Positioner
            side="top"
            align="start"
            sideOffset={4}
            collisionBoundary={boundary ?? "clipping-ancestors"}
            collisionPadding={4}
            className="z-50"
          >
            <Panel.Popup
              data-slot="reference-preview"
              ref={popup}
              initialFocus={
                onChange
                  ? (type) =>
                      type === "touch" ||
                      popup.current?.querySelector("textarea")
                  : undefined
              }
              className="flex max-h-(--available-height) w-80 max-w-(--available-width) flex-col overflow-auto rounded-none border bg-popover text-ui text-popover-foreground shadow-md outline-none select-text"
            >
              {header}
              <Separator />
              <div className="flex min-w-0 flex-col gap-2 p-2">
                {element && (
                  <dl className="flex min-w-0 flex-col gap-1">
                    <dt className="text-caption color-muted">
                      {t("reference.selector")}
                    </dt>
                    <dd className="max-h-32 overflow-auto text-code wrap-anywhere select-text">
                      {element.selector}
                    </dd>
                    {element.component && (
                      <>
                        <dt className="mt-1 text-caption color-muted">
                          {t("reference.component")}
                        </dt>
                        <dd className="text-code wrap-anywhere">
                          {element.component}
                        </dd>
                      </>
                    )}
                  </dl>
                )}
                {excerpt && preview}
                {onChange ? (
                  <ReferenceComment comment={comment} onChange={onChange} />
                ) : (
                  comment && (
                    <span className="border border-transparent px-2 py-1 text-ui wrap-break-word whitespace-pre-wrap">
                      {comment}
                    </span>
                  )
                )}
              </div>
            </Panel.Popup>
          </Panel.Positioner>
        </Panel.Portal>
      </Popover>
      {onRemove && (
        <Button
          type="button"
          size="icon-xs"
          variant="ghost"
          className="mr-1 rounded-none"
          aria-label={t("reference.remove")}
          onClick={onRemove}
        >
          <XIcon />
        </Button>
      )}
    </span>
  )
}
