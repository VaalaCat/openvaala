import { CheckIcon, RotateCcwIcon, TerminalIcon } from "lucide-react"
import { useStore } from "@nanostores/react"
import type { Model } from "flexlayout-react"
import { useTranslation } from "react-i18next"
import {
  WorkspaceTabIcon,
  WorkspaceTabCloseIcon,
  WorkspaceTabTitle,
} from "@/components/workspace/workspace-tab-label"
import { BrowserEntry } from "./browser-panel"
import { RemoteDesktopEntry } from "./remote-desktop-panel"
import { Button } from "@/components/ui/button"
import {
  Drawer,
  DrawerContent,
  DrawerFooter,
  DrawerTitle,
} from "@/components/ui/drawer"
import { useIsTerminalRunning } from "@/hooks/use-terminal-running"
import {
  useFileDefaultExecutor,
  useWorkspaceActionExecutors,
} from "@/hooks/use-work-location"
import type { TabWorkspace } from "@/lib/workspace/tab-workspace"

// 窄屏的标签页列表：从底部拉起，按区域顺序列出全部标签页，当前那一个打勾；
// 点一行切过去并收起，能关的标签页行尾有 ×；底部新开终端，当前标签页是运行中的终端时还能重置它
export function WorkspaceTabDrawer({
  workspace,
  open,
  onOpenChange,
}: {
  workspace: TabWorkspace
  open: boolean
  onOpenChange(open: boolean): void
}) {
  const { t } = useTranslation()
  const tabs = useStore(workspace.$tabs)
  const selectedTabID = useStore(workspace.$selectedTabID)
  const defaultExecutorID = useFileDefaultExecutor(workspace.conversationID)
  const browserTitles = useStore(workspace.$browserTitles)
  const isTerminalRunning = useIsTerminalRunning(workspace, selectedTabID)
  const { executors, retry } = useWorkspaceActionExecutors(
    workspace.conversationID
  )
  return (
    <Drawer open={open} onOpenChange={onOpenChange}>
      <DrawerContent className="text-body [--drawer-content-max-height:85svh]">
        <DrawerTitle className="sr-only text-section">
          {t("workspace.tabs.title")}
        </DrawerTitle>
        <ul className="flex min-h-0 flex-col overflow-y-auto py-2">
          {getTabIDsInLayoutOrder(workspace.$layout.get()).map((tabID) => {
            const tab = tabs[tabID]
            if (!tab) return null
            const isSelected = tabID === selectedTabID
            const suffix = workspace.getTabExecutorSuffix(
              tabID,
              defaultExecutorID
            )
            const name = workspace.getTabTitle(tabID) + suffix
            return (
              <li key={tabID} className="flex items-center pr-2">
                <Button
                  variant="ghost"
                  className="selection-value h-10 min-w-0 flex-1 justify-start gap-2 px-4 text-ui"
                  aria-current={isSelected ? "true" : undefined}
                  aria-label={name}
                  onClick={() => {
                    workspace.selectTab(tabID)
                    onOpenChange(false)
                  }}
                >
                  <CheckIcon className={isSelected ? undefined : "invisible"} />
                  <WorkspaceTabIcon workspace={workspace} tabID={tabID} />
                  <WorkspaceTabTitle
                    workspace={workspace}
                    tabID={tabID}
                    suffix={suffix}
                    browserTitle={browserTitles[tabID] || undefined}
                  />
                </Button>
                {workspace.isTabClosable(tabID) && (
                  <Button
                    variant="ghost"
                    size="icon"
                    className="size-10 shrink-0"
                    aria-label={t("workspace.tabs.close", {
                      name,
                    })}
                    onClick={() => void workspace.closeTab(tabID)}
                  >
                    <WorkspaceTabCloseIcon
                      workspace={workspace}
                      tabID={tabID}
                    />
                  </Button>
                )}
              </li>
            )
          })}
        </ul>
        <DrawerFooter className="flex-row flex-wrap border-t pt-4 [&>button]:min-h-10 [&>button]:gap-icon-label">
          {(!executors || executors.terminal) && (
            <Button
              variant="outline"
              className="flex-1 text-ui"
              disabled={!executors?.terminal && !retry}
              onClick={() => {
                if (retry) return retry()
                void workspace.openTerminal()
                onOpenChange(false)
              }}
            >
              <TerminalIcon data-icon="inline-start" />
              {t("workspace.terminal.screen")}
            </Button>
          )}
          {(!executors || executors.browser) && (
            <BrowserEntry
              workspace={workspace}
              executorID={executors?.browser}
              retry={retry}
              onOpened={() => onOpenChange(false)}
            />
          )}
          <RemoteDesktopEntry
            workspace={workspace}
            onOpened={() => onOpenChange(false)}
          />
          {isTerminalRunning && (
            <Button
              variant="outline"
              className="flex-1 text-ui"
              onClick={() => {
                workspace.resetTerminal(selectedTabID)
                onOpenChange(false)
              }}
            >
              <RotateCcwIcon data-icon="inline-start" />
              {t("workspace.terminal.reset")}
            </Button>
          )}
        </DrawerFooter>
      </DrawerContent>
    </Drawer>
  )
}

// 全部标签页的 ID，按区域顺序、区域内的标签页顺序排列
function getTabIDsInLayoutOrder(model: Model): string[] {
  const tabIDs: string[] = []
  model.visitNodes((node) => {
    if (node.getType() === "tab") tabIDs.push(node.getId())
  })
  return tabIDs
}
