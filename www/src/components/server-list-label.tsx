import { useTranslation } from "react-i18next"
import { getServerDisplay, type ServerEntry } from "@/lib/api/servers"
import {
  formatWorldConnectionRoute,
  type WorldConnectionRoute,
} from "@/lib/api/world-transport"

// 服务器列表首行是名字，次行是可区分这台服务器的地址。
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
  const { name, address } = getServerDisplay(server)
  return (
    <span className="flex min-w-0 flex-col text-left">
      <span className="truncate text-ui">{name}</span>
      {(address !== name || disconnected || route) && (
        <span className="flex min-w-0 gap-1 text-caption color-muted">
          {(address !== name || disconnected) && (
            <span className="truncate">{address}</span>
          )}
          {disconnected && (
            <span className="shrink-0">
              · {t("connection.state.disconnected")}
            </span>
          )}
          {route && (
            <span className="truncate">
              {address !== name && "· "}
              {formatWorldConnectionRoute(route, t)}
            </span>
          )}
        </span>
      )}
    </span>
  )
}
