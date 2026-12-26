import {
  getSessionExecutorID,
  useFileDefaultExecutor,
} from "@/hooks/use-work-location"
import { executorListOptions } from "@/lib/query/executor"
import { conversationOptions } from "@/lib/query/conversation"
import { getExecutorSubtitle } from "@/lib/work-location"
import { useSearchParams } from "react-router"
import {
  Tooltip,
  TooltipTrigger,
  TooltipContent,
} from "@/components/ui/tooltip"
import { useCallback, useState } from "react"
import {
  ChevronDownIcon,
  EllipsisIcon,
  PanelRightCloseIcon,
  PanelRightOpenIcon,
} from "lucide-react"
import { useStore } from "@nanostores/react"
import { useQuery } from "@tanstack/react-query"
import { useTranslation } from "react-i18next"
import { PageActions } from "@/components/base/page-layout"
import { RenameConversationDialog } from "@/components/conversation-list/rename-conversation-dialog"
import { ConversationSettingsDialog } from "@/components/conversation/conversation-settings-dialog"
import { useServerConnection } from "@/components/server-connection-provider"
import { Button } from "@/components/ui/button"
import { ForwardDialog } from "@/components/world/forward-dialog"
import { useIsMobile } from "@/hooks/use-mobile"
import { usePageNavigation } from "@/hooks/use-page-navigation"
import type { ConversationSync } from "@/lib/api/conversation-sync"
import {
  getInboundThreadBindings,
  getWorldSenderLabel,
  parseWorldAddress,
} from "@/lib/api/world"
import type { SessionRuntimeInfo, SessionID } from "@/lib/api/protocol.gen"
import { notifySuccess } from "@/lib/notify"
import {
  getContactsPath,
  getConversationPath,
  getSessionPath,
} from "@/lib/paths"
import { useWorldStatus, worldThreadsOptions } from "@/lib/query/world"
import { getSessionAncestors, getSessionName } from "@/lib/session-tree"
import type { TabWorkspace } from "@/lib/workspace/tab-workspace"
import type { TabWorkspaceTab } from "@/lib/workspace/types"

// RightPanelToggle 是顶栏控制右栏的按钮状态：桌面收起或展开右栏，窄屏打开抽屉（手机上是底部抽屉，按钮显示 ⋯）
export interface RightPanelToggle {
  isOpen: boolean
  isMobile: boolean
  onToggle(): void
}

// 工作区顶栏：标题、面包屑和操作按钮跟着当前选中的标签页走。
// 主对话标签页点标题改名，子 Agent 的面包屑从「主 Agent」起逐级链回上级 Session；
// 旁支和终端的标题只是文字。右侧从左到右是窄屏的标签页列表、对话设置和右栏开关
export function WorkspaceTopBar({
  workspace,
  selectedTabID,
  tab,
  tabCount,
  rightPanel,
  onOpenTabDrawer,
}: {
  workspace: TabWorkspace
  // 当前选中的标签页
  selectedTabID: string
  tab: TabWorkspaceTab
  tabCount: number
  rightPanel: RightPanelToggle
  onOpenTabDrawer(): void
}) {
  const { t } = useTranslation()
  const isMobile = useIsMobile()
  const worldStatus = useWorldStatus()
  const sync = workspace.getConversationSync(selectedTabID)
  const [params, setParams] = useSearchParams()
  // 终端标题跟着 shell 变化
  useStore(workspace.$terminalTitles)
  useStore(workspace.$browserTitles)
  const defaultExecutorID = useFileDefaultExecutor(workspace.conversationID)
  const isSubSession = tab.kind === "sub-agent"
  const RightPanelIcon = rightPanel.isMobile
    ? EllipsisIcon
    : rightPanel.isOpen
      ? PanelRightCloseIcon
      : PanelRightOpenIcon
  return (
    <>
      {(tab.kind === "main" || tab.kind === "sub-agent") && sync ? (
        <ConversationTabTitle
          key={selectedTabID}
          workspace={workspace}
          sync={sync}
          sessionID={tab.kind === "sub-agent" ? tab.sessionID : undefined}
        />
      ) : (
        <PlainTabTitle
          title={workspace.getTabTitle(selectedTabID)}
          suffix={workspace.getTabExecutorSuffix(
            selectedTabID,
            defaultExecutorID
          )}
        />
      )}
      <PageActions>
        {/* 宽屏有标签栏，窄屏才用这个按钮拉起标签页列表 */}
        <Button
          variant="ghost"
          className="selection-value shrink-0 gap-1 px-2 text-ui md:hidden"
          aria-label={t("workspace.tabs.open")}
          onClick={onOpenTabDrawer}
        >
          {tabCount}
          <ChevronDownIcon />
        </Button>
        {/* 对话设置属于整个对话，手机宽度的子 Session 从面包屑回主 Session 打开 */}
        {(tab.kind === "main" || tab.kind === "sub-agent") &&
          !(isSubSession && isMobile) && (
            <ConversationSettingsDialog
              key={workspace.conversationID}
              sync={workspace.getRootSync()}
            />
          )}
        <Tooltip>
          <TooltipTrigger
            render={
              <Button
                variant="ghost"
                size="icon"
                className="shrink-0 aria-pressed:bg-muted"
                aria-pressed={rightPanel.isOpen}
                aria-label={t("conversation.panel.toggle")}
                onClick={rightPanel.onToggle}
              />
            }
          >
            <RightPanelIcon />
          </TooltipTrigger>
          <TooltipContent className="text-caption">
            {t("conversation.panel.toggle")}
          </TooltipContent>
        </Tooltip>
      </PageActions>
      {worldStatus?.enabled && params.has("forward") && (
        <ForwardDialog
          sync={workspace.getRootSync()}
          onClose={() =>
            setParams(
              (previous) => {
                const next = new URLSearchParams(previous)
                next.delete("forward")
                return next
              },
              { replace: true }
            )
          }
        />
      )}
    </>
  )
}

// 旁支和终端标签页的标题：只是文字，点了没有反应
function PlainTabTitle({ title, suffix }: { title: string; suffix: string }) {
  usePageNavigation(title, undefined, undefined, undefined, undefined, suffix)
  return <h1 className="sr-only">{title + suffix}</h1>
}

// 对话标签页的标题（主 Session 点标题改名；子 Session 的标题是子 Agent 名，面包屑链回上级 Session）和改名对话框
function ConversationTabTitle({
  workspace,
  sync,
  sessionID,
}: {
  workspace: TabWorkspace
  sync: ConversationSync
  sessionID?: SessionID
}) {
  const { t } = useTranslation()
  const connection = useServerConnection()
  const isSubSession = !!sessionID
  const worldStatus = useWorldStatus()
  const threads = useQuery({
    ...worldThreadsOptions(connection),
    enabled: !isSubSession && worldStatus?.enabled === true,
    select: getInboundThreadBindings,
  })
  const threadBinding =
    !isSubSession && worldStatus?.enabled && threads.isSuccess
      ? threads.data.get(sync.conversationID)
      : undefined
  const localDomain = worldStatus?.enabled
    ? parseWorldAddress(worldStatus.node_addr)?.domain
    : undefined
  useStore(sync.$syncState)
  const isReady = sync.hasInitialData()
  const conversationTitle = useStore(sync.$title)
  const sessions = useStore(sync.$sessions)
  const title = workspace.getConversationTitle()
  const [isRenaming, setIsRenaming] = useState(false)
  const openRenameDialog = useCallback(
    () => setIsRenaming(true),
    [setIsRenaming]
  )
  const rootName = t("conversation.session.root")
  const followedSessionID = isReady
    ? sync.getFollowedSessionID()
    : (sessionID ?? "")
  const sessionInfo = sessions[followedSessionID]
  const record = useQuery(conversationOptions(connection, sync.conversationID))
    .data?.conversation
  // 外部会话可以绑定到不同机器，其余会话和输入框共用默认执行器。
  const executors = useQuery(executorListOptions(connection)).data?.executors
  const executorID = getSessionExecutorID(
    sessionInfo?.session.external?.executor_id,
    record?.executor_settings,
    executors
  )
  const executor = executors?.find((item) => item.id === executorID)
  const pageTitle = isSubSession
    ? sessionInfo
      ? getSessionName(sessionInfo, rootName)
      : t("common.loading")
    : title
  usePageNavigation(
    pageTitle,
    undefined,
    isSubSession
      ? getSubSessionCrumbs(
          connection.getServerID(),
          sync.conversationID,
          getSessionAncestors(sessions, followedSessionID),
          rootName
        )
      : threadBinding
        ? [
            {
              icon: "mail",
              label: getWorldSenderLabel(threadBinding.peer_addr, localDomain),
              tooltip: threadBinding.peer_addr,
              to: getContactsPath(connection.getServerID(), {
                peer: threadBinding.peer_addr,
              }),
            },
          ]
        : undefined,
    isSubSession || !isReady ? undefined : openRenameDialog,
    getExecutorSubtitle(executor)
  )
  return (
    <>
      <h1 className="sr-only">{pageTitle}</h1>
      {!isSubSession && (
        <RenameConversationDialog
          connection={connection}
          conversationID={sync.conversationID}
          title={conversationTitle}
          open={isRenaming}
          onOpenChange={setIsRenaming}
          onRenamed={() => {
            setIsRenaming(false)
            notifySuccess(t("conversationList.rename.success"))
          }}
        />
      )}
    </>
  )
}

// 子 Session 页的面包屑父级：第一级总是「主 Agent」，链回主 Session；之后是中间各级子 Agent
function getSubSessionCrumbs(
  serverID: string,
  conversationID: string,
  ancestors: SessionRuntimeInfo[],
  rootName: string
): { label: string; to: string }[] {
  const crumbs = ancestors
    .filter((info) => info.session.parent_session_id)
    .map((info) => ({
      label: getSessionName(info, rootName),
      to: getSessionPath(serverID, conversationID, info.session.id),
    }))
  return [
    { label: rootName, to: getConversationPath(serverID, conversationID) },
    ...crumbs,
  ]
}
