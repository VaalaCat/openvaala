import { useRef, useState } from "react"
import {
  Actions,
  I18nLabelDefaults,
  Layout,
  PopupMenu,
  type IPopupMenuProps,
  type ITabRenderValues,
  type TabNode,
} from "flexlayout-react"
import { ConfigurationChangeDialog } from "@/components/base/configuration-change-dialog"
import { BrowserEntry, BrowserPanel } from "./browser-panel"
import { RemoteDesktopEntry, RemoteDesktopPanel } from "./remote-desktop-panel"
import { FileTab } from "./file-tab"
import { DiffTab } from "./diff-tab"
import { SessionMenu } from "@/components/conversation/session-menu"
import { useStore } from "@nanostores/react"
import type { ParseKeys } from "i18next"
import {
  ArrowDownIcon,
  ArrowRightIcon,
  ChevronDownIcon,
  MaximizeIcon,
  MinimizeIcon,
  PlusIcon,
  RotateCcwIcon,
  TerminalIcon,
} from "lucide-react"
import { useTranslation } from "react-i18next"
import { ConversationTab } from "@/components/workspace/conversation-tab"
import { TerminalTab } from "@/components/workspace/terminal-tab"
import {
  WorkspaceTabIcon,
  WorkspaceTabCloseIcon,
  WorkspaceTabTitle,
} from "@/components/workspace/workspace-tab-label"
import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { useIsTerminalRunning } from "@/hooks/use-terminal-running"
import {
  useFileDefaultExecutor,
  useWorkspaceActionExecutors,
} from "@/hooks/use-work-location"
import type { ConversationSync } from "@/lib/api/conversation-sync"
import type { ItemDebugTarget } from "@/lib/item-renderers"
import type { TabWorkspace } from "@/lib/workspace/tab-workspace"
import type { SplitDirection } from "@/lib/workspace/types"
import "@/components/base/tab-bar.css"
import "flexlayout-react/style/light.css"
import "./workspace.css"

type InspectItem = (
  tabID: string,
  sync: ConversationSync,
  target: ItemDebugTarget
) => void

const splitDirections = [
  {
    direction: "RIGHT",
    Icon: ArrowRightIcon,
    labelKey: "workspace.splitRight",
  },
  { direction: "BOTTOM", Icon: ArrowDownIcon, labelKey: "workspace.splitDown" },
] as const satisfies readonly {
  direction: SplitDirection
  Icon: unknown
  labelKey: ParseKeys
}[]

// 工作区内容区：flexlayout 的分栏和标签栏。窄屏（宽度 < 768）仍然是同一个 Layout，只是用样式隐藏标签栏和分栏、
// 让选中的标签页铺满，这样跨过窄屏分界时标签页的内容不重新挂载，布局本身也不变
export function WorkspaceLayout({
  workspace,
  onInspect,
}: {
  workspace: TabWorkspace
  onInspect: InspectItem
}) {
  const [overflowMenu, setOverflowMenu] = useState<IPopupMenuProps>()
  const pending = useStore(workspace.$pendingClose)
  const selectedTabID = useStore(workspace.$selectedTabID)
  const defaultExecutorID = useFileDefaultExecutor(workspace.conversationID)
  const browserTitles = useStore(workspace.$browserTitles)
  const tabName = (tabID: string) =>
    workspace.getTabTitle(tabID) +
    workspace.getTabExecutorSuffix(tabID, defaultExecutorID)
  const { t } = useTranslation()
  const labels: Record<string, string> = {
    "flexlayout.ui.close.tab": t("workspace.closeTab"),
    "flexlayout.ui.overflow.menu.tooltip": t("workspace.hiddenTabs"),
    "flexlayout.ui.splitter": t("workspace.resizeArea"),
  }
  return (
    <div className="workspace-layout relative min-h-0 min-w-0 flex-1 text-ui">
      {/* 窄屏只留选中的标签页，其余区域的内容面板收起 */}
      {selectedTabID && (
        <style>
          {`@media (max-width: 767px) { .workspace-layout .flexlayout__tab:not(#flexlayout-tab-${CSS.escape(selectedTabID)}) { display: none !important; } }`}
        </style>
      )}
      <Layout
        model={workspace.$layout.get()}
        onAction={(action) => {
          if (action.type === Actions.DELETE_TAB) {
            void workspace.closeTab(action.data.node)
            return undefined
          }
          return action
        }}
        factory={(node: TabNode) => (
          <WorkspaceTabContent
            workspace={workspace}
            tabID={node.getId()}
            onInspect={onInspect}
          />
        )}
        // 拖动分隔条的中间帧不保存，松手后的那一次才保存
        onModelChange={(_, action) => {
          if (!action.isAdjusting()) workspace.handleLayoutChanged()
        }}
        realtimeResize
        i18nTranslator={(key) =>
          labels[key] ??
          (I18nLabelDefaults as Record<string, string>)[key] ??
          key
        }
        onRenderTab={(node, values) => {
          const tabID = node.getId()
          values.content = (
            <WorkspaceTabLabel
              workspace={workspace}
              tabID={tabID}
              closable={node.isEnableClose()}
              browserTitle={browserTitles[tabID] || undefined}
              suffix={workspace.getTabExecutorSuffix(tabID, defaultExecutorID)}
            />
          )
          // name 是标签按钮的无障碍名称和溢出菜单里的名字，运行时有、类型里没有
          const named = values as ITabRenderValues & { name: string }
          named.name = tabName(tabID)
        }}
        // 菜单留在工作区的 React 树里；菜单项只显示标题，选中后交回原分栏。
        onShowOverflowMenu={(tabSet, event, hidden, select) => {
          setOverflowMenu({
            anchor: event.currentTarget,
            container: tabSet.getLayoutRef() ?? undefined,
            title: t("workspace.hiddenTabs"),
            items: hidden.map((item) => ({
              key: item.node.getId(),
              label: tabName(item.node.getId()),
              onSelect: () => select(item),
            })),
            onClose: () => setOverflowMenu(undefined),
          })
        }}
        onRenderTabSet={(node, values) => {
          // 区域的标签栏右端只有一个「+」按钮，所有区域操作都在它的菜单里；排在溢出按钮的右边
          values.buttons.push(
            <AreaMenu
              key="area"
              workspace={workspace}
              tabSetID={node.getId()}
            />
          )
        }}
        icons={{
          close: (node) => (
            <WorkspaceTabCloseIcon workspace={workspace} tabID={node.getId()} />
          ),
          more: <ChevronDownIcon className="size-4" />,
        }}
      />
      {overflowMenu && <PopupMenu {...overflowMenu} />}
      <ConfigurationChangeDialog
        open={!!pending}
        title={t("files.discardTitle", {
          name: pending ? workspace.getTabTitle(pending) : "",
        })}
        description={t("files.discardDescription")}
        confirmLabel={t("files.discard")}
        destructive
        pending={false}
        onConfirm={() => {
          if (pending) void workspace.closeTab(pending, true)
        }}
        onOpenChange={(open) => {
          if (!open) workspace.$pendingClose.set(undefined)
        }}
      />
    </div>
  )
}

// 标签页的图标和标题共用右键入口，关闭和拖动仍由 flexlayout 处理。
function WorkspaceTabLabel({
  workspace,
  tabID,
  closable,
  browserTitle,
  suffix,
}: {
  workspace: TabWorkspace
  tabID: string
  closable: boolean
  browserTitle?: string
  suffix: string
}) {
  const tab = useStore(workspace.$tabs)[tabID]
  const sync = workspace.getConversationSync(tabID)
  const labelSync = sync ?? workspace.getRootSync()
  const rootSessionID = useStore(labelSync.$rootSessionID)
  const sessionID =
    (tab?.kind === "sub-agent" ? tab.sessionID : rootSessionID) ?? ""
  const session = useStore(labelSync.$sessions, { keys: [sessionID] })[
    sessionID
  ]?.session
  const label = (
    <span className="flex h-full min-w-0 items-center gap-icon-label">
      <WorkspaceTabIcon
        workspace={workspace}
        tabID={tabID}
        className="size-4 shrink-0"
        data-tab-closable={closable}
      />
      <WorkspaceTabTitle
        workspace={workspace}
        tabID={tabID}
        suffix={suffix}
        browserTitle={browserTitle}
        className="max-w-48"
      />
    </span>
  )
  return sync && session ? (
    <SessionMenu session={session} sync={sync} trigger={label} />
  ) : (
    label
  )
}

// 区域标签栏的「+」菜单：在这个区域新开标签页、分栏、最大化或还原；区域里选中的是运行中的终端时还能重置它。
// 和桌面端一样，标签栏上只有它一个操作按钮
function AreaMenu({
  workspace,
  tabSetID,
}: {
  workspace: TabWorkspace
  tabSetID: string
}) {
  const { t } = useTranslation()
  const terminalAction = useRef<"open" | "reset" | undefined>(undefined)
  const maximizeAction = workspace.getAreaMaximizeAction(tabSetID)
  const selectedTabID = workspace.getAreaSelectedTabID(tabSetID)
  const isTerminalRunning = useIsTerminalRunning(workspace, selectedTabID)
  const { executors, retry } = useWorkspaceActionExecutors(
    workspace.conversationID
  )
  return (
    <DropdownMenu
      onOpenChange={(open) => {
        if (open) terminalAction.current = undefined
      }}
    >
      <DropdownMenuTrigger
        render={
          <Button
            variant="ghost"
            size="icon"
            className="flexlayout__tab_toolbar_button text-ui"
            aria-label={t("workspace.areaActions")}
          />
        }
      >
        <PlusIcon />
      </DropdownMenuTrigger>
      <DropdownMenuContent
        align="end"
        finalFocus={() => {
          if (terminalAction.current === "open") return false
          if (terminalAction.current === "reset" && selectedTabID)
            return (
              workspace.getTerminalSession(selectedTabID)?.terminal.textarea ??
              false
            )
          return true
        }}
      >
        <DropdownMenuGroup>
          {(!executors || executors.terminal) && (
            <DropdownMenuItem
              disabled={!executors?.terminal && !retry}
              onClick={() => {
                if (retry) return retry()
                terminalAction.current = "open"
                void workspace.openTerminal(tabSetID)
              }}
            >
              <TerminalIcon />
              {t("workspace.terminal.screen")}
            </DropdownMenuItem>
          )}
          {(!executors || executors.browser) && (
            <BrowserEntry
              workspace={workspace}
              tabSetID={tabSetID}
              executorID={executors?.browser}
              retry={retry}
            />
          )}
          <RemoteDesktopEntry workspace={workspace} tabSetID={tabSetID} />
          {isTerminalRunning && (
            <DropdownMenuItem
              onClick={() => {
                terminalAction.current = "reset"
                workspace.resetTerminal(selectedTabID!)
              }}
            >
              <RotateCcwIcon />
              {t("workspace.terminal.reset")}
            </DropdownMenuItem>
          )}
        </DropdownMenuGroup>
        <DropdownMenuSeparator />
        <DropdownMenuGroup>
          {splitDirections.map(({ direction, Icon, labelKey }) => (
            <DropdownMenuItem
              key={direction}
              disabled={!executors?.terminal}
              onClick={() => {
                terminalAction.current = "open"
                void workspace.split(tabSetID, direction)
              }}
            >
              <Icon />
              {t(labelKey)}
            </DropdownMenuItem>
          ))}
          {maximizeAction && (
            <DropdownMenuItem
              onClick={() => workspace.toggleMaximize(tabSetID)}
            >
              {maximizeAction === "maximize" ? (
                <MaximizeIcon />
              ) : (
                <MinimizeIcon />
              )}
              {t(
                maximizeAction === "maximize"
                  ? "workspace.maximizeArea"
                  : "workspace.restoreArea"
              )}
            </DropdownMenuItem>
          )}
        </DropdownMenuGroup>
      </DropdownMenuContent>
    </DropdownMenu>
  )
}

// 按标签页的种类显示内容；主对话、子 Agent 和旁支共用一个标签页组件
function WorkspaceTabContent({
  workspace,
  tabID,
  onInspect,
}: {
  workspace: TabWorkspace
  tabID: string
  onInspect: InspectItem
}) {
  const tab = useStore(workspace.$tabs)[tabID]
  switch (tab?.kind) {
    case "main":
    case "sub-agent":
    case "side-conversation":
      return (
        <ConversationTab
          workspace={workspace}
          tabID={tabID}
          tab={tab}
          onInspect={onInspect}
        />
      )
    case "file":
      return (
        <FileTab
          workspace={workspace}
          file={workspace.getFileDocument(tabID)!}
          onAcceptDeletion={() => void workspace.closeTab(tabID, true)}
        />
      )
    case "diff":
      return (
        <DiffTab
          workspace={workspace}
          location={tab.location}
          change={tab.change}
        />
      )
    case "browser":
      return (
        <BrowserPanel
          workspace={workspace}
          tabID={tabID}
          tab={tab}
          session={workspace.getBrowserSession(tabID)!}
        />
      )
    case "desktop":
      return (
        <RemoteDesktopPanel
          workspace={workspace}
          executorID={tab.executorID}
          session={workspace.getRemoteDesktopSession(tabID)!}
        />
      )
    case "terminal":
      return <TerminalTab workspace={workspace} tabID={tabID} />
    default:
      return null
  }
}
