import { useState, type Ref } from "react"
import { useStore } from "@nanostores/react"
import { RefreshCw, Server } from "lucide"
import { MorphIcon } from "morphicons/react"
import { motion, useIsPresent } from "motion/react"
import type { ParseKeys } from "i18next"
import { useTranslation } from "react-i18next"
import { sidebarIconButtonProps } from "@/components/base/sidebar-icon-button"
import { StatusDot } from "@/components/base/status-dot"
import { ServerListLabel } from "@/components/server-list-label"
import { ServerManagerDialog } from "@/components/server-manager-dialog"
import {
  useServerConnection,
  useSidebarServerPool,
  useSelectServer,
} from "@/components/server-connection-provider"
import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip"
import type { ConnectionState } from "@/lib/api/server-connection"
import { getPageServerURL, getServerDisplay } from "@/lib/api/servers"
import { cn } from "@/lib/utils"
import { formatWorldConnectionRoute } from "@/lib/api/world-transport"

const connectionStatuses = {
  connected: { tone: "success", labelKey: "connection.state.connected" },
  connecting: { tone: "warning", labelKey: "connection.state.connecting" },
  reconnecting: { tone: "warning", labelKey: "connection.state.reconnecting" },
  unauthorized: {
    tone: "destructive",
    labelKey: "connection.state.unauthorized",
  },
  incompatible: {
    tone: "destructive",
    labelKey: "connection.state.incompatible",
  },
} as const satisfies Record<
  ConnectionState,
  { tone: "success" | "warning" | "destructive"; labelKey: ParseKeys }
>

// 服务器图标显示连接状态，断线时可从切换菜单原地重连。
export function ServerConnectionControl({
  className,
  layoutId,
  showTooltip = true,
  ref,
}: {
  className?: string
  layoutId?: string
  showTooltip?: boolean
  ref?: Ref<HTMLDivElement>
}) {
  const { t } = useTranslation()
  const connection = useServerConnection()
  const { state, reason, route } = useStore(connection.$status)
  const pending = useStore(connection.$isManualReconnectPending)
  const servers = useSidebarServerPool()
  const entries = servers.map(({ entry }) => entry)
  const selectServer = useSelectServer()
  const isPresent = useIsPresent()
  const [menuOpen, setMenuOpen] = useState(false)
  const [managerOpen, setManagerOpen] = useState(false)

  const pageURL = getPageServerURL(window.location)
  const activeURL = connection.entry.url
  const activeName = getServerDisplay(
    entries.find((s) => s.url === activeURL) ?? connection.entry
  ).name

  const { tone, labelKey } = connectionStatuses[state]
  const tooltipLabel = `${activeName} ${t(labelKey)}`

  return (
    <>
      <motion.div
        ref={ref}
        layoutId={layoutId}
        layout="position"
        transition={{ duration: 0.2, ease: "easeInOut" }}
        className="size-8 shrink-0"
        inert={!isPresent}
        aria-hidden={!isPresent || undefined}
      >
        <DropdownMenu open={menuOpen} onOpenChange={setMenuOpen}>
          <Tooltip disabled={!showTooltip || !isPresent || menuOpen}>
            <TooltipTrigger
              delay={600}
              closeOnClick
              render={
                <DropdownMenuTrigger
                  render={
                    <Button
                      variant="ghost"
                      size="icon"
                      {...sidebarIconButtonProps}
                      className={cn(
                        sidebarIconButtonProps.className,
                        "relative text-ui transition-colors",
                        className
                      )}
                      aria-label={tooltipLabel}
                      aria-busy={pending}
                    />
                  }
                />
              }
            >
              <span className="relative flex size-4">
                <span
                  className={cn(
                    "server-reconnect-icon flex",
                    pending && "animate-spin"
                  )}
                >
                  <MorphIcon
                    icon={pending ? RefreshCw : Server}
                    size={16}
                    aria-hidden
                  />
                </span>
                <StatusDot
                  tone={tone}
                  label={t(labelKey)}
                  className="absolute -right-1 -bottom-1 ring-2 ring-background"
                />
              </span>
            </TooltipTrigger>
            <TooltipContent className="text-caption">
              {route ? (
                <span className="flex min-w-0 flex-col">
                  <span>{tooltipLabel}</span>
                  <span className="wrap-anywhere">
                    {formatWorldConnectionRoute(route, t)}
                  </span>
                </span>
              ) : reason && connection.entry.worldTarget ? (
                t("connection.servers.offline", { name: activeName })
              ) : (
                reason || tooltipLabel
              )}
            </TooltipContent>
          </Tooltip>

          <DropdownMenuContent
            align="start"
            className="w-max max-w-(--available-width) min-w-40"
          >
            <DropdownMenuRadioGroup
              value={activeURL}
              onValueChange={(url) => {
                if (url !== activeURL) selectServer(url)
              }}
            >
              {servers.map((sidebarServer) => {
                const {
                  entry: server,
                  state: serverState,
                  overLimit,
                  projectListUnsupported,
                } = sidebarServer
                const disconnected =
                  server.url === activeURL && state === "reconnecting"
                const statusLabel = overLimit
                  ? t("connection.state.overLimit")
                  : serverState === "connecting"
                    ? t("connection.state.connecting")
                    : serverState && serverState !== "connected"
                      ? t("connection.state.disconnected")
                      : undefined
                const serverStatus =
                  !overLimit && serverState
                    ? connectionStatuses[serverState]
                    : undefined
                const statusTone =
                  serverStatus && serverStatus.tone !== "destructive"
                    ? serverStatus.tone
                    : "neutral"
                const statusDescription = serverStatus
                  ? t(serverStatus.labelKey)
                  : (statusLabel ?? t("connection.state.disconnected"))
                return (
                  <DropdownMenuRadioItem
                    key={server.url}
                    value={server.url}
                    onClick={
                      server.url === activeURL
                        ? () => {
                            if (connection.$state.get() !== "connected")
                              connection.reconnect()
                            else selectServer(server.url)
                          }
                        : undefined
                    }
                    closeOnClick={!disconnected}
                    disabled={disconnected && pending}
                    aria-description={
                      statusDescription !== statusLabel
                        ? statusDescription
                        : undefined
                    }
                    className="text-ui"
                  >
                    <span
                      aria-hidden
                      className="flex h-5 shrink-0 items-center self-start"
                    >
                      <StatusDot tone={statusTone} label={statusDescription} />
                    </span>
                    <ServerListLabel
                      server={server}
                      statusLabel={statusLabel}
                      projectListUnsupported={projectListUnsupported}
                      route={server.url === activeURL ? route : undefined}
                    />
                  </DropdownMenuRadioItem>
                )
              })}
            </DropdownMenuRadioGroup>
            <DropdownMenuSeparator />
            <DropdownMenuItem
              className="text-ui"
              onClick={() => setManagerOpen(true)}
            >
              {t("connection.servers.manageAction")}
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </motion.div>

      <ServerManagerDialog
        connection={connection}
        entries={entries}
        open={managerOpen}
        onOpenChange={setManagerOpen}
        pageURL={pageURL}
      />
    </>
  )
}
