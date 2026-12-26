import {
  $appState,
  $appBootstrapStatus,
  getAppBootstrap,
  getAppProxyBase,
  setAppActiveConversation,
} from "@/lib/api/app-bridge"
import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react"
import { computed } from "nanostores"
import { useLocation, useMatch, useNavigate } from "react-router"
import { useStore } from "@nanostores/react"
import { useQueryClient } from "@tanstack/react-query"
import { ScanLineIcon, ServerIcon } from "lucide-react"
import { useTranslation } from "react-i18next"
import { NavigationButton } from "@/components/base/navigation-button"
import { TokenEntryPage } from "@/app/token-entry"
import { StandalonePage } from "@/components/base/standalone-page"
import { LatticeLoader } from "@/components/base/lattice-loader"
import { ServerListLabel } from "@/components/server-list-label"
import { ServerManagerDialog } from "@/components/server-manager-dialog"
import { ServerQRScanner } from "@/components/server-qr-scanner"
import { Input } from "@/components/ui/input"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogTrigger } from "@/components/ui/dialog"
import { getWorldTargetName } from "@/lib/api/world-transport"
import { ServerConnection } from "@/lib/api/server-connection"
import { RunningConversationsSync } from "@/lib/api/running-conversations-sync"
import { RunningTerminalsSync } from "@/lib/api/running-terminals-sync"
import {
  $activeServerURL,
  $hiddenSidebarServers,
  getServerConnectionPlan,
  setSidebarServerVisible,
  $servers,
  getPageServerURL,
  getServerDisplay,
  getServerIdentityKey,
  saveServerIdentity,
  saveServerToken,
  setActiveServerURL,
  takeTokenFromHash,
  upsertServer,
  parseRemoteServerLink,
  parseServerInput,
  type ServerEntry,
} from "@/lib/api/servers"
import { getConversationListSearch, getServerPath } from "@/lib/paths"
import { parseServerQRCode } from "@/lib/server-qr-scanner"
import { invalidateConversations } from "@/lib/query/conversation"
import { invalidateAfterReconnect } from "@/lib/query/invalidation"
import type { ConversationWorkspaces } from "@/lib/workspace/conversation-workspaces"

const ServerConnectionContext = createContext<ServerConnection | undefined>(
  undefined
)
const RecordSidebarServerNameContext = createContext<(name: string) => boolean>(
  () => false
)

// 记录侧栏实际显示的名称。这次显示是否换了名称？
// eslint-disable-next-line react-refresh/only-export-components
export function useRecordSidebarServerName() {
  return useContext(RecordSidebarServerNameContext)
}

type CreateConversationWorkspaces = (
  runningTerminals: RunningTerminalsSync["$terminals"]
) => ConversationWorkspaces
const ConversationWorkspacesContext = createContext<
  | ((
      serverID: string,
      create: CreateConversationWorkspaces
    ) => ConversationWorkspaces)
  | undefined
>(undefined)

// 一个连接共用运行中终端列表和浏览器工作区，工作区首次使用时创建。
function createConnectionWorkspaces(connection: ServerConnection) {
  const terminalSync = new RunningTerminalsSync(connection)
  let workspaces: ConversationWorkspaces | undefined
  return {
    terminalSync,
    getWorkspaces(serverID: string, create: CreateConversationWorkspaces) {
      if (workspaces?.serverID !== serverID) {
        workspaces?.release()
        workspaces = create(terminalSync.$terminals)
      }
      return workspaces
    },
    releaseWorkspaces() {
      workspaces?.release()
      workspaces = undefined
    },
  }
}

// 取出本连接共享的工作区，首次使用时创建。
// eslint-disable-next-line react-refresh/only-export-components
export function useSharedConversationWorkspaces(
  serverID: string,
  create: CreateConversationWorkspaces
): ConversationWorkspaces {
  // 1. 从连接作用域取出工作区。
  const getWorkspaces = useContext(ConversationWorkspacesContext)
  if (!getWorkspaces)
    throw new Error("Missing conversation workspaces provider")
  return getWorkspaces(serverID, create)
}

// 当前活跃 serve 的连接，只在 ServerConnectionProvider 连上之后的子树里可用
// eslint-disable-next-line react-refresh/only-export-components
export function useServerConnection(): ServerConnection {
  const connection = useContext(ServerConnectionContext)
  if (!connection)
    throw new Error(
      "useServerConnection needs a connected ServerConnectionProvider"
    )
  return connection
}

// 读出地址里的 token 存下来并去掉 #；重复执行时 # 已经不在，不会覆盖已存的 token
function takePageToken(): boolean {
  const token = takeTokenFromHash(window.location.hash)
  if (!token) return false
  saveServerToken(getPageServerURL(window.location), token)
  window.history.replaceState(
    window.history.state,
    "",
    window.location.pathname + window.location.search
  )
  return true
}

// 宿主启动完成后才进入服务器选择与连接流程。
export function ServerConnectionProvider({
  children,
}: {
  children: ReactNode
}) {
  // 1. 等待期间只显示加载提示，超时后允许重新握手。
  const status = useStore($appBootstrapStatus)
  const { t } = useTranslation()
  if (status === "loading")
    return (
      <StandalonePage title={t("connection.connecting.title")}>
        <LatticeLoader aria-label={t("common.loading")} />
      </StandalonePage>
    )
  if (status === "failed")
    return (
      <StandalonePage title={t("connection.hostUnavailable")}>
        <Button className="text-ui" onClick={() => void getAppBootstrap()}>
          {t("common.actions.retry")}
        </Button>
      </StandalonePage>
    )
  // 2. 普通网页和已获取宿主档案的页面进入连接池。
  return <ServerConnections>{children}</ServerConnections>
}

// 建立并保持当前选定 serve 的连接；连上之前显示 token 输入页、连接中或版本不一致的提示，连上之后渲染子树
function ServerConnections({ children }: { children: ReactNode }) {
  const pageURL = getPageServerURL(window.location)
  const routeServerID = useMatch("/s/:serverID/*")?.params.serverID
  const navigate = useNavigate()
  const role = document.documentElement.dataset.pageRole
  const app = useStore($appState)
  const hasPageRuntime = !app && role === "runtime"
  const conversationID = useMatch("/s/:serverID/c/:conversationID/*")?.params
    .conversationID
  const previousApp = useRef<typeof app>(undefined)
  useEffect(() => {
    if (!app) return
    // 1. 仅在宿主切换服务器或对话时更新路由，不打断设置页操作。
    const previous = previousApp.current
    previousApp.current = app
    if (
      previous?.activeServerId === app.activeServerId &&
      previous.activeConversationId === app.activeConversationId
    )
      return
    if (!app.activeServerId || (!previous && routeServerID)) return
    const path =
      getServerPath(app.activeServerId) +
      (app.activeConversationId ? "/c/" + app.activeConversationId : "")
    if (
      routeServerID !== app.activeServerId ||
      conversationID !== app.activeConversationId
    )
      void navigate(path, { replace: true })
  }, [app, conversationID, navigate, routeServerID])
  useEffect(() => {
    if (routeServerID && conversationID)
      void setAppActiveConversation(routeServerID, conversationID)
  }, [routeServerID, conversationID])
  const [showHome, setShowHome] = useState(
    () =>
      !app &&
      !window.location.hash &&
      new URLSearchParams(window.location.search).get("launch") !== "pwa" &&
      ["/", "/web/v1/"].includes(window.location.pathname)
  )
  const [worldLink, setWorldLink] = useState<string>()
  const [routeLink, setRouteLink] = useState<{
    serverID: string
    url: string
  }>()
  const [managerOpen, setManagerOpen] = useState(false)
  // 切换连接会重建侧栏，上一名称留在连接池这一层。
  const previousSidebarServerName = useRef<string>(undefined)
  const recordSidebarServerName = useCallback((name: string) => {
    const previousName = previousSidebarServerName.current
    previousSidebarServerName.current = name
    return previousName !== undefined && previousName !== name
  }, [])
  useEffect(() => {
    function importPageLink() {
      const hash = window.location.hash
      if (!hash.startsWith("#world=")) {
        if (hasPageRuntime && takePageToken() && routeServerID)
          setRouteLink({ serverID: routeServerID, url: pageURL })
        return
      }
      const link = window.location.origin + "/web/v1/" + hash
      const parsed = parseServerInput(link)
      setShowHome(false)
      setManagerOpen(false)
      if (parsed.ok && parsed.token && globalThis.crypto?.subtle) {
        const url = upsertServer({ url: parsed.url, token: parsed.token })
        if (url) {
          setSidebarServerVisible(url, true)
          if (routeServerID) setRouteLink({ serverID: routeServerID, url })
          else setActiveServerURL(url, pageURL)
        }
        setWorldLink(undefined)
      } else {
        setWorldLink(link)
      }
      window.history.replaceState(
        window.history.state,
        "",
        window.location.pathname + window.location.search
      )
    }
    importPageLink()
    window.addEventListener("hashchange", importPageLink)
    return () => window.removeEventListener("hashchange", importPageLink)
  }, [pageURL, hasPageRuntime, routeServerID])
  const servers = useStore($servers)
  const activeServerURL = useStore($activeServerURL)
  const hidden = useStore($hiddenSidebarServers)
  const entries =
    hasPageRuntime && !servers.some((server) => server.url === pageURL)
      ? [{ url: pageURL, token: "" }, ...servers]
      : servers
  const routeEntry = routeServerID
    ? servers.find((server) => server.serverID === routeServerID)
    : undefined
  // 带连接凭证打开尚未保存的子页时，先握手确认它就是地址里的服务器。
  const routeLinkEntry =
    routeServerID === routeLink?.serverID
      ? servers.find(
          (server) => server.url === routeLink?.url && !server.serverID
        )
      : undefined
  const unknownServer =
    !!routeServerID && !routeEntry && !routeLinkEntry && !worldLink
  const activeURL =
    worldLink ??
    routeEntry?.url ??
    routeLinkEntry?.url ??
    (app ? activeServerURL : activeServerURL || pageURL)
  const isRemote = activeURL !== pageURL
  const activeEntry = servers.find((server) => server.url === activeURL)
  const parsed = useMemo(() => parseServerInput(activeURL), [activeURL])
  const invalidAddress =
    !parsed.ok || (!!app && !!activeEntry && !getAppProxyBase(activeURL))
  const showServerList =
    invalidAddress ||
    unknownServer ||
    (!hasPageRuntime &&
      !worldLink &&
      (showHome || !activeServerURL) &&
      !routeEntry &&
      !routeLinkEntry)
  const target = parsed.ok ? parsed.worldTarget : undefined
  const needsSecurePage = !app && !!target && !globalThis.crypto?.subtle
  const token = worldLink ? undefined : activeEntry?.token
  const serverLabel =
    isRemote && parsed.ok
      ? activeEntry?.name ||
        (target
          ? getWorldTargetName(target)
          : getServerDisplay({ url: activeURL }).host)
      : undefined

  const { connections: desired, overflow } = showServerList
    ? { connections: [], overflow: [] }
    : getServerConnectionPlan(
        servers.filter((entry) =>
          app
            ? !!getAppProxyBase(entry.url)
            : !entry.publicKey || !!globalThis.crypto?.subtle
        ),
        activeEntry &&
          (!app || getAppProxyBase(activeEntry.url)) &&
          !needsSecurePage &&
          !worldLink
          ? activeEntry
          : undefined,
        hidden
      )
  const [pool, setPool] = useState<PoolConnection[]>([])
  const desiredKeys = desired.map(getServerIdentityKey)
  if (
    desiredKeys.length !== pool.length ||
    desiredKeys.some(
      (key, index) =>
        pool[index]?.key !== key ||
        pool[index]?.connection.entry.token !== desired[index].token ||
        pool[index]?.connection.proxyBase !==
          getAppProxyBase(desired[index].url)
    )
  ) {
    setPool(
      desired.map((entry, index) => {
        const key = desiredKeys[index]
        const existing = pool.find(
          (item) =>
            item.key === key &&
            item.connection.entry.token === entry.token &&
            item.connection.proxyBase === getAppProxyBase(entry.url)
        )
        if (existing) return existing
        const connection = new ServerConnection({ ...entry })
        return {
          key,
          connection,
          running: new RunningConversationsSync(connection),
        }
      })
    )
  }
  const active =
    activeEntry &&
    pool.find(({ key }) => key === getServerIdentityKey(activeEntry))
  const connection = token === undefined ? undefined : active?.connection
  const routeURL = routeEntry?.url
  useEffect(() => {
    if (routeURL) setActiveServerURL(routeURL, pageURL)
  }, [routeURL, pageURL])

  const { t } = useTranslation()
  if (
    window.location.hash.startsWith("#world=") ||
    (hasPageRuntime && takeTokenFromHash(window.location.hash))
  )
    return <StandalonePage title={t("connection.connecting.title")} />
  if (needsSecurePage)
    return <StandalonePage title={t("worldSettings.securePage")} />
  function submitToken(value: string) {
    if (worldLink && parsed?.ok) {
      const url = upsertServer({ url: parsed.url, token: value })
      if (url) {
        setSidebarServerVisible(url, true)
        if (routeServerID) setRouteLink({ serverID: routeServerID, url })
        else setActiveServerURL(url, pageURL)
      }
      setWorldLink(undefined)
    } else saveServerToken(activeURL, value)
  }
  const fallbackActions = !worldLink ? (
    <ServerFallbackActions
      onSwitchDefault={
        isRemote && hasPageRuntime
          ? () => {
              setActiveServerURL("", pageURL)
              setShowHome(false)
              void navigate("/", { replace: true })
            }
          : undefined
      }
      onManageServers={() => setManagerOpen(true)}
    />
  ) : undefined

  const runtimePage = (
    <>
      {app && !connection ? (
        <StandalonePage title={t("connection.connecting.title")} />
      ) : !connection ? (
        <TokenEntryPage
          isTokenInvalid={false}
          serverLabel={serverLabel}
          onSubmit={submitToken}
          footer={fallbackActions}
        />
      ) : (
        <ConnectionGate
          key={active?.key}
          connection={connection}
          serverLabel={serverLabel}
          fallbackActions={fallbackActions}
          onSubmitToken={submitToken}
        >
          {children}
        </ConnectionGate>
      )}
      <ServerManagerDialog
        connection={connection}
        open={managerOpen}
        onOpenChange={setManagerOpen}
        pageURL={pageURL}
        entries={entries}
      />
    </>
  )
  if (showServerList)
    return (
      <StandalonePage
        title={t("connection.servers.myServers")}
        description={
          invalidAddress
            ? t(
                activeURL.includes("#world=")
                  ? "worldSettings.invalidLink"
                  : "connection.servers.errors.invalid"
              )
            : undefined
        }
      >
        <div className="flex flex-col gap-4">
          {entries.map((server) => (
            <Button
              key={server.serverID ?? server.url}
              variant="outline"
              className="selection-value h-auto min-w-0 justify-start py-2 text-ui"
              onClick={() => {
                setActiveServerURL(server.url, pageURL)
                setSidebarServerVisible(server.url, true)
                setShowHome(false)
                void navigate(
                  server.serverID ? getServerPath(server.serverID) : "/"
                )
              }}
            >
              <ServerIcon />
              <ServerListLabel server={server} />
            </Button>
          ))}
          <RemoteLinkInput onConnect={() => setShowHome(false)} />
          <Button
            variant="ghost"
            className="self-start text-ui"
            onClick={() => setManagerOpen(true)}
          >
            {invalidAddress
              ? t("connection.servers.manageAction")
              : t("connection.servers.connectByAddress")}
          </Button>
          {role === "control" && (
            <NavigationButton className="text-link" to="/world/admin">
              {t("worldSettings.admin")}
            </NavigationButton>
          )}
        </div>
        <ServerManagerDialog
          open={managerOpen}
          onOpenChange={setManagerOpen}
          onSwitch={() => setShowHome(false)}
          initialMode={invalidAddress ? "list" : "form"}
          entries={entries}
          pageURL={pageURL}
        />
      </StandalonePage>
    )
  return (
    <PageServersContext.Provider value={entries}>
      <ServerPoolContext.Provider value={{ pool, overflow }}>
        {pool.map((item) => (
          <PooledConnection
            key={item.key}
            item={item}
            entry={desired[desiredKeys.indexOf(item.key)]}
            foreground={item === active}
          />
        ))}
        <RecordSidebarServerNameContext.Provider
          value={recordSidebarServerName}
        >
          {runtimePage}
        </RecordSidebarServerNameContext.Provider>
      </ServerPoolContext.Provider>
    </PageServersContext.Provider>
  )
}

const PageServersContext = createContext<ServerEntry[]>([])
// eslint-disable-next-line react-refresh/only-export-components
export function usePageServers() {
  return useContext(PageServersContext)
}

type PoolConnection = {
  key: string
  connection: ServerConnection
  running: RunningConversationsSync
}

const ServerPoolContext = createContext<{
  pool: PoolConnection[]
  overflow: ServerEntry[]
}>({ pool: [], overflow: [] })

// 侧栏读取池中每台服务器的连接状态，不打开对话。
// eslint-disable-next-line react-refresh/only-export-components
export function useSidebarServerPool() {
  const entries = usePageServers()
  const { pool, overflow } = useContext(ServerPoolContext)
  const $statuses = useMemo(
    () =>
      computed(
        pool.flatMap(({ connection }) => [
          connection.$state,
          connection.$projectListUnsupported,
        ]),
        () =>
          pool.map(({ connection }) => ({
            state: connection.$state.get(),
            projectListUnsupported: connection.$projectListUnsupported.get(),
          }))
      ),
    [pool]
  )
  const statuses = useStore($statuses)
  return entries.map((entry) => {
    const index = pool.findIndex(
      ({ key }) => key === getServerIdentityKey(entry)
    )
    return {
      entry,
      pool: pool[index],
      state: statuses[index]?.state,
      projectListUnsupported: statuses[index]?.projectListUnsupported ?? false,
      overLimit: overflow.includes(entry),
    }
  })
}

// 服务器选择只在尚未取到身份时经过首页握手。
// eslint-disable-next-line react-refresh/only-export-components
export function useSelectServer() {
  const navigate = useNavigate()
  const { search } = useLocation()
  return (url: string) => {
    setSidebarServerVisible(url, true)
    setActiveServerURL(url, getPageServerURL(window.location))
    const serverID = $servers.get().find((entry) => entry.url === url)?.serverID
    void navigate({
      pathname: serverID ? getServerPath(serverID) : "/",
      search: getConversationListSearch(search),
    })
  }
}

// 池只维持连接和运行集合；右侧切换不重启这两项。
function PooledConnection({
  item,
  entry,
  foreground,
}: {
  item: PoolConnection
  entry: ServerEntry
  foreground: boolean
}) {
  const queryClient = useQueryClient()
  const { connection, running } = item
  useEffect(() => {
    if (connection.entry.url !== entry.url) {
      const parsed = parseServerInput(entry.url)
      if (parsed.ok && parsed.worldTarget)
        connection.updateWorldTarget(entry.url, parsed.worldTarget)
    }
  }, [connection, entry.url])
  useEffect(() => {
    const offConnected = connection.onConnected(() => {
      saveServerIdentity(connection.entry, connection.$identity.get()!)
      invalidateAfterReconnect(queryClient, connection.getServerID())
    })
    const stopRunning = running.run()
    const stop = connection.run()
    return () => {
      offConnected()
      stopRunning()
      stop()
    }
  }, [connection, queryClient, running])
  useEffect(() => {
    if (foreground) return
    return running.$conversationIDs.listen((ids, previous) => {
      if (
        ids &&
        previous &&
        (ids.size !== previous.size || [...ids].some((id) => !previous.has(id)))
      )
        invalidateConversations(queryClient, connection)
    })
  }, [connection, foreground, queryClient, running])
  return null
}

function RemoteLinkInput({
  onConnect,
  publicKey,
}: {
  onConnect?: () => void
  publicKey?: string
}) {
  const { t } = useTranslation()
  const selectServer = useSelectServer()
  const [value, setValue] = useState("")
  const [invalid, setInvalid] = useState(false)
  const [scannerOpen, setScannerOpen] = useState(false)
  function connect() {
    const p = parseRemoteServerLink(value, publicKey)
    if (!p) {
      setInvalid(true)
      return
    }
    if (!p.token) {
      window.location.hash = value.slice(value.indexOf("#") + 1)
      return
    }
    const url = upsertServer({ url: p.url, token: p.token })
    if (!url) return
    selectServer(url)
    onConnect?.()
  }
  return (
    <form
      className="flex min-w-0 flex-col gap-2"
      onSubmit={(e) => {
        e.preventDefault()
        connect()
      }}
    >
      <label className="text-ui" htmlFor="paste-world-link">
        {t("connection.servers.pasteLink")}
      </label>
      <div className="flex items-center gap-2">
        <Input
          id="paste-world-link"
          className="text-ui"
          value={value}
          onChange={(e) => {
            setValue(e.target.value)
            setInvalid(false)
          }}
          autoComplete="off"
          type="password"
        />
        <Dialog open={scannerOpen} onOpenChange={setScannerOpen}>
          <DialogTrigger
            render={
              <Button type="button" variant="outline" className="text-ui" />
            }
          >
            <ScanLineIcon data-icon="inline-start" />
            {t("connection.servers.scan")}
          </DialogTrigger>
          <DialogContent className="max-h-[90dvh] overflow-y-auto">
            {scannerOpen && (
              <ServerQRScanner
                onScan={(link) => {
                  if (!parseServerQRCode(link)?.worldTarget) return false
                  setValue(link.trim())
                  setInvalid(false)
                  setScannerOpen(false)
                  return true
                }}
                onManualEntry={() => setScannerOpen(false)}
              />
            )}
          </DialogContent>
        </Dialog>
      </div>
      {invalid && (
        <p role="alert" className="text-caption color-destructive">
          {t("worldSettings.invalidLink")}
        </p>
      )}
      <Button type="submit" className="text-ui" disabled={!value.trim()}>
        {t("connection.servers.connect")}
      </Button>
    </form>
  )
}

// 连接前可以选择其他服务器，连接远端时也可以切回本页服务器。
function ServerFallbackActions({
  onSwitchDefault,
  onManageServers,
}: {
  onSwitchDefault?: () => void
  onManageServers: () => void
}) {
  const { t } = useTranslation()
  return (
    <div className="flex flex-wrap items-center justify-center gap-2 border-t border-border pt-3">
      {onSwitchDefault && (
        <Button size="sm" variant="outline" onClick={onSwitchDefault}>
          {t("connection.servers.switchDefault")}
        </Button>
      )}
      <Button size="sm" variant="ghost" onClick={onManageServers}>
        {t("connection.servers.switchOther")}
      </Button>
    </div>
  )
}

// 右侧跟随当前连接，离开时释放浏览器工作区和终端订阅。
function ConnectionGate({
  connection,
  serverLabel,
  fallbackActions,
  onSubmitToken,
  children,
}: {
  connection: ServerConnection
  serverLabel?: string
  onSubmitToken: (value: string) => void
  fallbackActions?: ReactNode
  children: ReactNode
}) {
  const { t } = useTranslation()
  const { state, reason } = useStore(connection.$status)
  const serverID = useStore(connection.$serverID)
  const terminalWorkspaces = useMemo(
    () => createConnectionWorkspaces(connection),
    [connection]
  )
  useEffect(() => {
    const stop = terminalWorkspaces.terminalSync.run()
    return () => {
      terminalWorkspaces.releaseWorkspaces()
      stop()
    }
  }, [terminalWorkspaces])
  if (state === "unauthorized" && connection.entry.worldTarget)
    return (
      <StandalonePage
        title={t("connection.servers.tokenExpired")}
        titleClassName="font-(family-name:--appearance-body)"
        description={t("connection.servers.tokenChanged")}
      >
        <div className="flex flex-col gap-4">
          <RemoteLinkInput
            publicKey={connection.entry.worldTarget.public_key}
          />
          {fallbackActions}
        </div>
      </StandalonePage>
    )
  if (state === "unauthorized")
    return (
      <TokenEntryPage
        isTokenInvalid
        serverLabel={serverLabel}
        onSubmit={onSubmitToken}
        footer={fallbackActions}
      />
    )
  if (state === "incompatible")
    return (
      <StandalonePage
        title={t("connection.incompatible.title")}
        description={t("connection.incompatible.description")}
      >
        {fallbackActions}
      </StandalonePage>
    )
  if (serverID === undefined) {
    const { nodeAddr, host } = getServerDisplay(connection.entry)
    if (connection.entry.worldTarget && reason)
      return (
        <StandalonePage
          title={t("connection.servers.offline", {
            name: serverLabel || nodeAddr || host,
          })}
        >
          {fallbackActions}
        </StandalonePage>
      )
    return (
      <StandalonePage
        title={
          serverLabel
            ? t("connection.connecting.remoteTitle", { name: serverLabel })
            : t("connection.connecting.title")
        }
        description={
          state === "reconnecting" && !connection.entry.worldTarget
            ? reason ||
              t("connection.connecting.retrying", { host: nodeAddr || host })
            : undefined
        }
      >
        <div className="flex flex-col gap-4">
          <LatticeLoader aria-label={t("common.loading")} />
          {fallbackActions}
        </div>
      </StandalonePage>
    )
  }
  return (
    <ServerConnectionContext.Provider key={serverID} value={connection}>
      <ConversationWorkspacesContext.Provider
        value={terminalWorkspaces.getWorkspaces}
      >
        {children}
      </ConversationWorkspacesContext.Provider>
    </ServerConnectionContext.Provider>
  )
}
