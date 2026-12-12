import { useTranslation } from "react-i18next"
import { StatusDot } from "@/components/base/status-dot"
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip"
import { getServerDisplay, type ServerEntry } from "@/lib/api/servers"
import type { WorldConnectionRoute } from "@/lib/api/world-transport"
import { cn } from "@/lib/utils"

// 第一行展示名称和节点身份，第二行展示连接地址和状态。
export function ServerListLabel({
  server,
  statusLabel,
  projectListUnsupported = false,
  route,
}: {
  statusLabel?: string
  projectListUnsupported?: boolean
  route?: WorldConnectionRoute
  server: Pick<ServerEntry, "url" | "name" | "nodeAddr">
}) {
  // 1. 同一行用留白分隔连接地址和状态。
  const { name, nodeAddr, host, isWorld } = getServerDisplay(server, route)
  const sameNodeName = nodeAddr?.startsWith(name + "@")
  return (
    <span className="flex min-w-0 flex-col text-left">
      <span
        className={cn(
          "flex min-w-0 items-baseline text-ui",
          nodeAddr && !sameNodeName && "gap-1.5"
        )}
      >
        <span className="truncate">{name}</span>
        {nodeAddr && (
          <span className="truncate font-normal text-muted-foreground">
            {sameNodeName ? nodeAddr.slice(name.length) : nodeAddr}
          </span>
        )}
        {projectListUnsupported && <ServerUpgradeWarning />}
      </span>
      {(isWorld || host !== name || statusLabel) && (
        <span className="flex min-w-0 gap-2 text-caption color-muted">
          <span className="truncate">{host}</span>
          {statusLabel && <span className="shrink-0">{statusLabel}</span>}
        </span>
      )}
    </span>
  )
}

// 名单中的旧版警告和离线共用状态点；鼠标停在点上显示升级说明。
export function ServerUpgradeWarning() {
  const { t } = useTranslation()
  const label = t("conversationList.serverUpgradeRequired")
  return (
    <Tooltip>
      <TooltipTrigger
        delay={600}
        render={<span className="ml-1 inline-flex shrink-0 self-center" />}
      >
        <StatusDot
          tone="warning"
          label={label}
          className="pointer-events-auto"
        />
      </TooltipTrigger>
      <TooltipContent side="right" className="text-caption">
        {label}
      </TooltipContent>
    </Tooltip>
  )
}
