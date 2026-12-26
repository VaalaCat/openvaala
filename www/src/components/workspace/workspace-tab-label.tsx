import { useQuery } from "@tanstack/react-query"
import { useServerConnection } from "@/components/server-connection-provider"
import { agentCatalogOptions } from "@/lib/query/agent-settings"
import { BrandIcon } from "@/components/base/brand-icon"
import { OverflowTooltip } from "@/components/base/overflow-tooltip"
import { cn } from "@/lib/utils"
import type { ComponentProps } from "react"
import {
  BotIcon,
  CircleIcon,
  XIcon,
  FileCodeIcon,
  FileDiffIcon,
  GitBranchIcon,
  GlobeIcon,
  MessageSquareIcon,
  ScreenShareIcon,
  TerminalIcon,
} from "lucide-react"
import { useStore } from "@nanostores/react"
import { useTranslation } from "react-i18next"
import type { TabWorkspace } from "@/lib/workspace/tab-workspace"
import type { TabWorkspaceTab } from "@/lib/workspace/types"

const tabIcons = {
  file: FileCodeIcon,
  diff: FileDiffIcon,
  main: MessageSquareIcon,
  "sub-agent": BotIcon,
  "side-conversation": GitBranchIcon,
  terminal: TerminalIcon,
  browser: GlobeIcon,
  desktop: ScreenShareIcon,
} as const satisfies Record<TabWorkspaceTab["kind"], unknown>

// 标签页的图标：按标签种类选取；标签页换了种类时跟着更新
export function WorkspaceTabIcon({
  workspace,
  tabID,
  ...props
}: {
  workspace: TabWorkspace
  tabID: string
} & ComponentProps<"svg"> & { "data-tab-closable"?: boolean }) {
  const tab = useStore(workspace.$tabs)[tabID]
  const kind = tab?.kind
  const sync = workspace.getConversationSync(tabID) ?? workspace.getRootSync()
  const root = useStore(sync.$rootSessionID)
  const sessionID = tab?.kind === "sub-agent" ? tab.sessionID : root
  const session = useStore(sync.$sessions, { keys: [sessionID ?? ""] })[
    sessionID ?? ""
  ]?.session
  const agents = useQuery(agentCatalogOptions(useServerConnection()))
  if (
    (kind === "main" || kind === "side-conversation" || kind === "sub-agent") &&
    session?.external
  )
    return (
      <span
        data-tab-closable={props["data-tab-closable"]}
        className="inline-flex"
      >
        <BrandIcon
          className={props.className}
          icon={
            agents.data?.agents?.find((a) => a.name === session.agent_name)
              ?.icon ?? ""
          }
        />
      </span>
    )
  if (!kind) return null
  const Icon = tabIcons[kind]
  return <Icon {...props} />
}

// 标签页的标题：标签栏和窄屏抽屉共用，对话标题、子 Agent 的 Session 信息、终端标题变化和切换语言时跟着更新
export function WorkspaceTabTitle({
  workspace,
  tabID,
  suffix,
  browserTitle,
  className,
}: {
  workspace: TabWorkspace
  tabID: string
  suffix: string
  browserTitle?: string
  className?: string
}) {
  // 1. 标签页内容、对话标题、子 Agent 的 Session 信息或终端标题变化时重新取标题；语言切换由 useTranslation 触发。
  useTranslation()
  const tab = useStore(workspace.$tabs)[tabID]
  const rootSync = workspace.getRootSync()
  useStore(rootSync.$title)
  // 首次同步完成后，没有标题的对话从加载中换成未命名
  useStore(rootSync.$syncState)
  useStore(rootSync.$sessions, {
    keys: [tab?.kind === "sub-agent" ? tab.sessionID : ""],
  })
  useStore(workspace.$terminalTitles)
  const title = browserTitle ?? workspace.getTabTitle(tabID)
  return (
    <OverflowTooltip
      className={cn("min-w-0 truncate", className)}
      content={title + suffix}
    >
      {title}
      {suffix && <span className="color-muted">{suffix}</span>}
    </OverflowTooltip>
  )
}

// 文件标签沿用原关闭按钮；未保存时同一位置显示实心圆，悬停或键盘聚焦时显示关闭图标。
export function WorkspaceTabCloseIcon({
  workspace,
  tabID,
}: {
  workspace: TabWorkspace
  tabID: string
}) {
  const file = workspace.getFileDocument(tabID)
  return file ? <FileCloseIcon file={file} /> : <XIcon className="size-4" />
}
function FileCloseIcon({
  file,
}: {
  file: NonNullable<ReturnType<TabWorkspace["getFileDocument"]>>
}) {
  const { t } = useTranslation()
  const dirty = useStore(file.$dirty)
  return (
    <>
      {dirty && (
        <CircleIcon
          role="img"
          aria-label={t("files.unsaved")}
          className="file-dirty-dot size-1.5 fill-current"
        />
      )}
      <XIcon className="size-4" />
    </>
  )
}
