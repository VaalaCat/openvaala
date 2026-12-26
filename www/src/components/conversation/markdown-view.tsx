import {
  parseReplyFileTarget,
  remarkReplyFiles,
  replyFilePrefix,
} from "@/lib/reply-file-links"
import {
  createContext,
  memo,
  useContext,
  useState,
  type ImgHTMLAttributes,
} from "react"
import {
  CheckIcon,
  GlobeIcon,
  ExternalLinkIcon,
  CopyIcon,
  DownloadIcon,
  Maximize2Icon,
  XIcon,
} from "lucide-react"
import {
  Block,
  Streamdown,
  defaultRemarkPlugins,
  type BlockProps,
  type Components,
  type ExtraProps,
} from "streamdown"
import { ToolWorkspaceContext, ToolTurnContext } from "@/lib/item-renderers"
import { getSessionFileSource, getToolFileLocation } from "@/lib/tool-arguments"
import type { ReactNode } from "react"
import { createPortal } from "react-dom"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/base/checkbox"
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover"
import {
  ContextMenu,
  ContextMenuTrigger,
  ContextMenuContent,
  ContextMenuGroup,
  ContextMenuItem,
  ContextMenuSeparator,
} from "@/components/ui/context-menu"
import {
  $linkOpenBehavior,
  setLinkOpenBehavior,
} from "@/lib/conversation-display"
import { copyText } from "@/lib/clipboard"
import { notifyFailure } from "@/lib/notify"
import { isExecutorAvailable } from "@/hooks/use-work-location"
import type { TabWorkspace } from "@/lib/workspace/tab-workspace"
import { CodeView } from "@/components/base/code-view"
import { ImagePreview } from "@/components/base/image-preview"
import { useTranslation } from "react-i18next"
import {
  ImageItemKeyContext,
  getMarkdownImageFilePath,
  getMarkdownImageKey,
  markdownImagePlugins,
  unsupportedMarkdownImage,
} from "@/lib/conversation-images"

// 显示一段 Markdown（模型回复、思考过程、摘要）：生成中由 streamdown 补齐没闭合的语法；
// 代码块与图片使用共用输出和预览组件
export const MarkdownView = memo(function MarkdownView({
  text,
  isStreaming = false,
  viewStateKey,
  imageSection,
  reply = false,
}: {
  text: string
  isStreaming?: boolean
  // 给出时，代码块的展开选择保存在消息区里，重新挂载后保留
  viewStateKey?: string
  imageSection?: string
  reply?: boolean
}) {
  const itemKey = useContext(ImageItemKeyContext)
  const imageItemKey =
    itemKey && imageSection
      ? `${itemKey}:${imageSection}`
      : (viewStateKey ?? itemKey)
  return (
    <ReplyContext value={reply}>
      <MarkdownViewStateKeyContext value={viewStateKey}>
        <ImageItemKeyContext value={imageItemKey}>
          <Streamdown
            className="markdown-view text-reading"
            isAnimating={isStreaming}
            remend={{ pendingInlineMarkers: isStreaming }}
            remarkPlugins={reply ? replyPlugins : undefined}
            rehypePlugins={markdownImagePlugins}
            controls={markdownControls}
            icons={tableIcons}
            lineNumbers={false}
            components={markdownComponents}
            BlockComponent={MarkdownBlock}
          >
            {text}
          </Streamdown>
        </ImageItemKeyContext>
      </MarkdownViewStateKeyContext>
    </ReplyContext>
  )
})

// 这段 Markdown 的 viewStateKey，交给模块级 markdownComponents 里的代码块
const MarkdownViewStateKeyContext = createContext<string | undefined>(undefined)
const MarkdownBlockIndexContext = createContext(0)

const tableIcons = { CheckIcon, CopyIcon, DownloadIcon, Maximize2Icon, XIcon }

const markdownControls = {
  table: { copy: true, download: true, fullscreen: true },
  code: false,
  mermaid: false,
  image: false,
}

// 保留 Markdown 块的位置，供块内的缩略图定位。
function MarkdownBlock(props: BlockProps) {
  // 1. 向块内图片提供块序号。
  return (
    <MarkdownBlockIndexContext value={props.index}>
      <Block {...props} />
    </MarkdownBlockIndexContext>
  )
}

// 以 Markdown 块内位置打开图片。
function MarkdownImage({
  src,
  alt,
  node,
}: ImgHTMLAttributes<HTMLImageElement> & ExtraProps) {
  // 1. 把 Markdown 的块序号和偏移交给缩略图。
  const itemKey = useContext(ImageItemKeyContext)
  const block = useContext(MarkdownBlockIndexContext)
  const reply = useContext(ReplyContext)
  const { t } = useTranslation()
  const offset = node?.position?.start.offset
  if (typeof src !== "string") return null
  if (
    src === unsupportedMarkdownImage ||
    (!reply && getMarkdownImageFilePath(src))
  )
    return (
      <span className="block text-caption color-muted">
        {t("imagePreview.unsupported")}
      </span>
    )
  return (
    <ImagePreview
      src={src}
      alt={alt}
      imageKey={
        itemKey !== undefined && offset !== undefined
          ? getMarkdownImageKey(itemKey, block, offset)
          : undefined
      }
    />
  )
}

// 回复里的代码块：按所在 Markdown 的 key、语言和代码原文区分展开选择
function MarkdownCode({ code, lang }: { code: string; lang: string }) {
  // 1. 没给 key 时不保存展开选择。
  const viewStateKey = useContext(MarkdownViewStateKeyContext)
  return (
    <CodeView
      code={code}
      lang={lang}
      viewStateKey={
        viewStateKey === undefined
          ? undefined
          : `${viewStateKey}:code:${lang}:${code}`
      }
    />
  )
}

// 标题、链接和代码换成项目的文字角色；其余标签用 streamdown 自带的样式。
// 回复里的标题从 h3 起，不和页面标题抢层级
const replyPlugins = [...Object.values(defaultRemarkPlugins), remarkReplyFiles]

const ReplyContext = createContext(false)

function ReplyPath({ raw, children }: { raw: string; children: ReactNode }) {
  const reply = useContext(ReplyContext),
    ctx = useContext(ToolWorkspaceContext),
    turn = useContext(ToolTurnContext)
  const fileLink = reply && raw.startsWith(replyFilePrefix)
  if (fileLink) raw = decodeURIComponent(raw.slice(replyFilePrefix.length))
  const target = fileLink ? parseReplyFileTarget(raw) : undefined
  const content =
    children === raw && (target || /^(https?:|mailto:)/i.test(raw)) ? (
      <span className="text-code">{children}</span>
    ) : (
      children
    )
  if (!fileLink && ctx && /^https?:\/\//i.test(raw)) {
    const available = ctx.executors?.filter(
      (e) =>
        e.capabilities.includes("browser") &&
        isExecutorAvailable(ctx.settings, e.id)
    )
    const executor =
      available?.find((e) => e.id === ctx.defaultExecutorID) ?? available?.[0]
    return (
      <ConversationLink
        url={raw}
        workspace={ctx.workspace}
        executorID={executor?.id}
      >
        {content}
      </ConversationLink>
    )
  }
  if (!fileLink)
    return (
      <a
        className="text-link wrap-anywhere"
        href={raw === "streamdown:incomplete-link" ? undefined : raw}
        target="_blank"
        rel="noreferrer"
      >
        {content}
      </a>
    )
  if (!target || !ctx?.session || !ctx.settings || !ctx.executors)
    return <>{content}</>
  const loc = getToolFileLocation(
    getSessionFileSource(
      ctx.session,
      turn,
      ctx.settings,
      ctx.executors,
      ctx.session.external
        ? ctx.session.external.executor_id
        : turn?.executors?.[0]?.id
    ),
    target.path
  )
  if (!loc) return <>{content}</>
  const openFile = () =>
    ctx.workspace.openFileAt(loc, target.line, target.column, target.endLine)
  return (
    <span
      role="link"
      tabIndex={0}
      className="text-link cursor-pointer wrap-anywhere"
      onClick={openFile}
      onKeyDown={(e) => {
        if (e.key === "Enter") {
          e.preventDefault()
          openFile()
        }
      }}
    >
      {content}
    </span>
  )
}

const markdownComponents: Components = {
  img: MarkdownImage,
  h1: ({ children }) => <h3 className="mt-4 text-title">{children}</h3>,
  h2: ({ children }) => <h3 className="mt-4 text-title">{children}</h3>,
  h3: ({ children }) => <h4 className="mt-4 text-section">{children}</h4>,
  h4: ({ children }) => <h5 className="mt-3 text-section">{children}</h5>,
  h5: ({ children }) => <h6 className="mt-3 text-section">{children}</h6>,
  h6: ({ children }) => <h6 className="mt-3 text-section">{children}</h6>,
  a: ({ href, children }) => <ReplyPath raw={href ?? ""}>{children}</ReplyPath>,
  inlineCode: ({ children }) => (
    <code className="bg-muted px-1 text-code-reading">{children}</code>
  ),
  code: ({ className, children }) => (
    <MarkdownCode
      code={String(children ?? "")}
      lang={/language-(\S+)/.exec(className ?? "")?.[1] ?? "text"}
    />
  ),
}

// 对话网页链接按偏好打开，临时选择和右键操作保留原始地址。
function ConversationLink({
  url,
  workspace,
  executorID,
  children,
}: {
  url: string
  workspace: TabWorkspace
  executorID?: string
  children: ReactNode
}) {
  // 1. 只有明确勾选时才更新本机偏好。
  const { t } = useTranslation()
  const [picker, setPicker] = useState<{
    x: number
    y: number
    fallback: boolean
  }>()
  const [remember, setRemember] = useState(false)
  const open = (target: "system" | "workspace") => {
    if (picker && remember)
      void setLinkOpenBehavior(target).catch((error) => notifyFailure(error, t))
    setPicker(undefined)
    if (target === "system") window.open(url, "_blank", "noopener,noreferrer")
    else if (executorID) workspace.openBrowserLink(executorID, url)
  }
  // 2. 选中文本时沿用引用菜单，普通右键显示链接操作。
  return (
    <>
      <ContextMenu>
        <ContextMenuTrigger
          className="select-text"
          onContextMenu={(event) => {
            if (window.getSelection()?.toString()) event.preventBaseUIHandler()
          }}
          render={
            <a
              className="text-link wrap-anywhere"
              href={url}
              target="_blank"
              rel="noopener noreferrer"
              onClick={(event) => {
                const behavior = $linkOpenBehavior.get()
                if (!event.altKey && behavior === "system") return
                event.preventDefault()
                if (!event.altKey && behavior === "workspace" && executorID) {
                  open("workspace")
                  return
                }
                const rect = event.currentTarget.getBoundingClientRect()
                setRemember(false)
                setPicker({
                  x: event.detail ? event.clientX : rect.left,
                  y: event.detail ? event.clientY : rect.bottom,
                  fallback: !event.altKey && behavior === "workspace",
                })
              }}
            >
              {children}
            </a>
          }
        />
        <ContextMenuContent className="max-w-72">
          <ContextMenuGroup>
            <ContextMenuItem
              disabled={!executorID}
              onClick={() => open("workspace")}
            >
              <GlobeIcon />
              {t("settings.links.openWorkspace")}
            </ContextMenuItem>
            {!executorID && (
              <p className="px-2 pb-2 text-caption color-muted">
                {t("settings.links.unavailable")}
              </p>
            )}
            <ContextMenuItem onClick={() => open("system")}>
              <ExternalLinkIcon />
              {t("settings.links.openSystem")}
            </ContextMenuItem>
          </ContextMenuGroup>
          <ContextMenuSeparator />
          <ContextMenuGroup>
            <ContextMenuItem
              onClick={() =>
                void copyText(url).catch((error) => notifyFailure(error, t))
              }
            >
              <CopyIcon />
              {t("settings.links.copy")}
            </ContextMenuItem>
          </ContextMenuGroup>
        </ContextMenuContent>
      </ContextMenu>
      {picker &&
        createPortal(
          <Popover
            open
            onOpenChange={(value) => {
              if (!value) setPicker(undefined)
            }}
          >
            <PopoverTrigger
              tabIndex={-1}
              aria-hidden
              className="pointer-events-none fixed size-px opacity-0"
              style={{ left: picker.x, top: picker.y }}
            />
            <PopoverContent
              align="start"
              sideOffset={8}
              className="max-w-[90vw] gap-1 p-2 text-ui"
            >
              <p className="truncate px-2 py-1 text-caption color-muted">
                {url}
              </p>
              {!picker.fallback && (
                <Button
                  variant="ghost"
                  className="justify-start text-ui"
                  disabled={!executorID}
                  onClick={() => open("workspace")}
                >
                  <GlobeIcon />
                  {t("settings.links.openWorkspace")}
                </Button>
              )}
              {!executorID && (
                <p className="px-2 text-caption color-muted">
                  {t("settings.links.unavailable")}
                </p>
              )}
              <Button
                variant="ghost"
                className="justify-start text-ui"
                onClick={() => open("system")}
              >
                <ExternalLinkIcon />
                {picker.fallback
                  ? t("settings.links.fallback")
                  : t("settings.links.openSystem")}
              </Button>
              {!picker.fallback && (
                <label className="mt-1 flex cursor-pointer items-center gap-2 border-t px-2 pt-2 pb-1 text-ui">
                  <Checkbox checked={remember} onCheckedChange={setRemember} />
                  {t("settings.links.remember")}
                </label>
              )}
            </PopoverContent>
          </Popover>,
          document.body
        )}
    </>
  )
}
