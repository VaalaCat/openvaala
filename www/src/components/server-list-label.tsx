import { useTranslation } from "react-i18next"
import { getServerDisplay, type ServerEntry } from "@/lib/api/servers"
import type { WorldConnectionRoute } from "@/lib/api/world-transport"
import { cn } from "@/lib/utils"

// 第一行展示名称和节点身份，第二行展示连接地址。
export function ServerListLabel({
  server,
  disconnected = false,
  route,
}: {
  disconnected?: boolean
  route?: WorldConnectionRoute
  server: Pick<ServerEntry, "url" | "name" | "nodeAddr">
}) {
  const { t } = useTranslation()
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
      </span>
      {(isWorld || host !== name || disconnected) && (
        <span className="flex min-w-0 gap-1 text-caption color-muted">
          <span className="truncate">{host}</span>
          {disconnected && (
            <span className="shrink-0">
              · {t("connection.state.disconnected")}
            </span>
          )}
        </span>
      )}
    </span>
  )
}
