import { useLayoutEffect, useRef } from "react"
import { useQuery } from "@tanstack/react-query"
import { gitStatusOptions } from "@/lib/query/files"
import {
  FilesPanel,
  type OpenWorkspaceFile,
} from "@/components/workspace/files-panel"
import { useServerConnection } from "@/components/server-connection-provider"
import { FileNotice } from "@/components/workspace/file-notice"
import { Skeleton } from "@/components/ui/skeleton"
import { motion } from "motion/react"
import { useIsMobile } from "@/hooks/use-mobile"
import {
  Tooltip,
  TooltipTrigger,
  TooltipContent,
} from "@/components/ui/tooltip"
import type { ParseKeys } from "i18next"
import { XIcon } from "lucide-react"
import { useStore } from "@nanostores/react"
import { useTranslation } from "react-i18next"
import { TabBar } from "@/components/base/tab-bar"
import { AgentsTree } from "@/components/conversation/agents-tree"
import { ContextTab } from "@/components/conversation/context-tab"
import { ItemDebugTab } from "@/components/conversation/item-debug-tab"
import { RpcLogPanel } from "@/components/debug/rpc-log-panel"
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs"
import { Button } from "@/components/ui/button"
import type { ConversationSync } from "@/lib/api/conversation-sync"
import type { ItemDebugTarget } from "@/lib/item-renderers"
import {
  $rightPanelTab,
  type RightPanelTab,
} from "@/lib/appearance/preferences"

const tabLabelKeys = {
  files: "files.title",
  changes: "files.changes",
  agents: "conversation.panel.tabs.agents",
  context: "conversation.panel.tabs.context",
  rpc: "conversation.panel.tabs.rpc",
  debug: "conversation.panel.tabs.debug",
} as const satisfies Record<RightPanelTab, ParseKeys>

// 对话页右栏：Agent、上下文、Turn、RPC、Item 调试，内容跟随这个页面的 Sync；
// 上次打开的页签记在本机，进子 Session 页、换对话时保留。桌面放在可拖宽的右栏里，窄屏放在抽屉里
export function RightPanel({
  onOpenFile,
  sync,
  onClose,
  debugTarget,
  onOpenMessage,
  onToggleTrajectory,
  onViewInTrajectory,
}: {
  onOpenFile: OpenWorkspaceFile
  sync: ConversationSync
  onClose(): void
  debugTarget?: ItemDebugTarget
  onOpenMessage(id: string): void
  onToggleTrajectory?(): void
  onViewInTrajectory?(target: ItemDebugTarget): void
}) {
  const { t } = useTranslation()
  const isMobile = useIsMobile()
  const selected = useStore($rightPanelTab)
  const syncState = useStore(sync.$syncState)
  let isReady = sync.hasInitialData() && syncState !== "failed"
  const root = {
    conversation_id: sync.conversationID,
    session_id: isReady ? sync.getFollowedSessionID() : "",
    path: "",
  }
  const status = useQuery(gitStatusOptions(useServerConnection(), root))
  const tab =
    selected === "changes" && status.data?.is_repository === false
      ? "files"
      : selected
  const restoring = useStore(sync.$restoring)
  const externalHistory = useStore(sync.$historyGeneration) > 0
  if (tab === "debug")
    isReady =
      isReady && !restoring && (!externalHistory || syncState === "synced")
  const canShowTab = isReady || tab === "agents" || tab === "rpc"
  const targetKey =
    isReady && tab !== "agents"
      ? sync.conversationID + ":" + sync.getFollowedSessionID()
      : sync.conversationID
  const tabs = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    const strip = tabs.current?.parentElement
    if (!strip) return
    const revealSelected = () =>
      tabs.current
        ?.querySelector('[aria-selected="true"]')
        ?.scrollIntoView({ block: "nearest", inline: "nearest" })
    revealSelected()
    const observer = new ResizeObserver(revealSelected)
    observer.observe(strip)
    return () => observer.disconnect()
  }, [tab])
  return (
    <Tabs
      value={tab}
      data-context-panel={tab === "context" || undefined}
      onValueChange={(next: RightPanelTab) => $rightPanelTab.set(next)}
      className="h-full min-h-0 min-w-0 gap-0"
    >
      <TabBar
        actions={
          <Tooltip disabled={isMobile}>
            <TooltipTrigger
              render={
                <Button
                  variant="ghost"
                  size="icon"
                  className="shrink-0"
                  aria-label={t("conversation.panel.close")}
                  onClick={onClose}
                />
              }
            >
              <XIcon />
            </TooltipTrigger>
            <TooltipContent className="text-caption">
              {t("conversation.panel.close")}
            </TooltipContent>
          </Tooltip>
        }
      >
        <TabsList ref={tabs}>
          {Object.entries(tabLabelKeys)
            .filter(
              ([k]) => k !== "changes" || status.data?.is_repository !== false
            )
            .map(([value, labelKey]) => (
              <TabsTrigger key={value} value={value} className="text-ui">
                {t(labelKey)}
              </TabsTrigger>
            ))}
        </TabsList>
      </TabBar>
      {!canShowTab && <Skeleton className="m-3 h-28" />}
      {canShowTab && (
        <motion.div
          key={`${tab}:${targetKey}`}
          className="flex min-h-0 min-w-0 flex-1 flex-col"
          initial={{ opacity: 0 }}
          animate={{ opacity: 1 }}
          transition={{ duration: 0.12 }}
        >
          {isReady && (tab === "files" || tab === "changes") && (
            <TabsContent value={tab} className="min-h-0">
              <>
                {tab === "files" ? (
                  <FilesPanel location={root} onOpen={onOpenFile} />
                ) : status.isError ? (
                  <FileNotice
                    error={status.error}
                    onRetry={() => void status.refetch()}
                  />
                ) : status.data ? (
                  <FilesPanel
                    location={root}
                    changes={status.data}
                    onOpen={onOpenFile}
                  />
                ) : (
                  <Skeleton className="m-3 h-12" />
                )}
              </>
            </TabsContent>
          )}
          <TabsContent
            value="agents"
            className="flex min-h-0 flex-col px-3 pt-2 pb-3 text-body"
          >
            {tab === "agents" && <AgentsTree key={targetKey} sync={sync} />}
          </TabsContent>
          <TabsContent
            value="context"
            className="min-h-0 overflow-hidden text-body"
          >
            {isReady && tab === "context" && (
              <ContextTab
                key={targetKey}
                sync={sync}
                onOpenMessage={onOpenMessage}
                onToggleTrajectory={onToggleTrajectory}
              />
            )}
          </TabsContent>
          <TabsContent value="rpc" className="flex min-h-0 flex-col text-body">
            {tab === "rpc" && (
              <RpcLogPanel conversationID={sync.conversationID} />
            )}
          </TabsContent>
          <TabsContent
            value="debug"
            className="flex min-h-0 flex-col overflow-y-auto p-3 text-body"
          >
            {isReady && tab === "debug" && (
              <ItemDebugTab
                key={targetKey}
                sync={sync}
                target={debugTarget}
                onViewInTrajectory={onViewInTrajectory}
              />
            )}
          </TabsContent>
        </motion.div>
      )}
    </Tabs>
  )
}
