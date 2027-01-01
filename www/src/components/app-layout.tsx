import { getSettingsEditorRoot } from "@/lib/paths"
import { useWarmConversationPanel } from "@/hooks/use-conversation-panel-swipe"
import { OverflowTooltip } from "@/components/base/overflow-tooltip"
import {
  Fragment,
  Suspense,
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react"
import { Outlet, useLocation, useMatch } from "react-router"
import { sidebarIconButtonProps } from "@/components/base/sidebar-icon-button"
import { NavigationButton } from "@/components/base/navigation-button"
import { useTranslation } from "react-i18next"
import { useQuery } from "@tanstack/react-query"
import { useStore } from "@nanostores/react"
import { AnimatePresence, LayoutGroup, motion } from "motion/react"
import {
  ChevronLeftIcon,
  MailIcon,
  PlusIcon,
  SettingsIcon,
  UsersIcon,
} from "lucide-react"
import {
  Breadcrumb,
  BreadcrumbItem,
  BreadcrumbLink,
  BreadcrumbList,
  BreadcrumbPage,
  BreadcrumbSeparator,
} from "@/components/ui/breadcrumb"
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarGroup,
  SidebarHeader,
  SidebarInset,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarProvider,
  SidebarRail,
  SidebarTrigger,
  useSidebar,
  useSidebarMobileOpen,
} from "@/components/ui/sidebar"
import { Skeleton } from "@/components/ui/skeleton"
import {
  Tooltip,
  TooltipTrigger,
  TooltipContent,
} from "@/components/ui/tooltip"
import { Drawer, DrawerContent, DrawerTitle } from "@/components/ui/drawer"
import {
  PageActionsTargetContext,
  type PageNavigation,
} from "@/components/base/page-layout"
import { ConversationList } from "@/components/conversation-list/conversation-list"
import {
  useRecordSidebarServerName,
  useServerConnection,
} from "@/components/server-connection-provider"
import { ServerConnectionControl } from "@/components/server-connection-control"
import { WorldIconWithStatus } from "@/components/world/contact-list"
import {
  $servers,
  getServerDisplay,
  getServerIdentityKey,
} from "@/lib/api/servers"
import type { WorldStatus } from "@/lib/api/world"
import { isAppContainerViewport } from "@/lib/api/app-bridge"
import type { ConversationID } from "@/lib/api/protocol.gen"
import { $isSidebarOpen } from "@/lib/appearance/preferences"
import {
  getContactsPath,
  getConversationListSearch,
  getServerPath,
  getSettingsPath,
} from "@/lib/paths"
import { conversationOptions } from "@/lib/query/conversation"
import { WorldStatusContext, useWorldConnection } from "@/lib/query/world"
import { cn } from "@/lib/utils"
import {
  getConversationWorkLocation,
  getWorkLocationSettings,
  type NewConversationLocationState,
} from "@/lib/work-location"

// 左栏加页面区；页面通过 outlet context 登记标题和面包屑父级，顶栏和文档标题跟着显示；
// 自己排版的整页（对话页）用 PageActions 把控件放进顶栏右侧
export function AppLayout() {
  const { t } = useTranslation()
  const connection = useServerConnection()
  const location = useLocation()
  const conversationRoute = useMatch("/s/:serverID/c/:conversationID/*")
  const settingsRoute = useMatch("/s/:serverID/settings/*")
  const isSidebarOpen = useStore($isSidebarOpen)
  const viewportRef = useRef<HTMLDivElement>(null)
  const [navigation, setNavigation] = useState<PageNavigation | null>(null)
  const [pageActionsTarget, setPageActionsTarget] =
    useState<HTMLDivElement | null>(null)
  const worldStatusState = useWorldConnection(connection)
  const page = navigation?.locationKey === location.key ? navigation : undefined
  const title = page?.title ?? t("common.loading")
  const titleSuffix = page?.titleSuffix ?? ""
  const parent = page?.parent
  const parents = page?.parents ?? (parent ? [parent] : [])
  const settingsParent = settingsRoute ? parents.at(-1) : undefined
  const compactBreadcrumb = !!settingsParent?.to
  useEffect(() => {
    document.title = title + titleSuffix + " OpenVaala"
  }, [title, titleSuffix])
  useLayoutEffect(() => {
    if (isAppContainerViewport()) return
    // 1. 独立窗口支持键盘覆盖时，由 CSS 预留键盘空间。
    const keyboard = (
      navigator as Navigator & {
        virtualKeyboard?: { overlaysContent: boolean }
      }
    ).virtualKeyboard
    if (keyboard && window.matchMedia("(display-mode: standalone)").matches) {
      const previous = keyboard.overlaysContent
      keyboard.overlaysContent = true
      if (keyboard.overlaysContent) {
        const root = document.documentElement
        root.dataset.keyboardOverlay = ""
        return () => {
          delete root.dataset.keyboardOverlay
          keyboard.overlaysContent = previous
        }
      }
    }
    // 2. 其余页面框使用可见视口的实际高度和偏移。
    const viewport = window.visualViewport
    if (!viewport || !viewportRef.current) return
    const container = viewportRef.current
    const updateViewport = () => {
      if (viewport.scale !== 1) return
      container.style.height = `${viewport.height}px`
      container.style.top = `${viewport.offsetTop}px`
      // 可见视口已避开的底部区域不再计入安全区。
      container.style.setProperty(
        "--viewport-covered-bottom",
        `${Math.max(0, window.innerHeight - viewport.height - viewport.offsetTop)}px`
      )
    }
    updateViewport()
    viewport.addEventListener("resize", updateViewport)
    viewport.addEventListener("scroll", updateViewport)
    // 3. 离开应用布局时停止跟随可见区域。
    return () => {
      viewport.removeEventListener("resize", updateViewport)
      viewport.removeEventListener("scroll", updateViewport)
    }
  }, [])
  return (
    <LayoutGroup id="app-navigation">
      <SidebarProvider
        ref={viewportRef}
        className="app-viewport fixed inset-x-0 top-0 h-dvh min-h-0"
        open={isSidebarOpen}
        onOpenChange={(open) => $isSidebarOpen.set(open)}
      >
        {/* 桌面窗口的标题栏底线横贯全宽，不随侧栏动画。 */}
        <div
          aria-hidden
          className="pointer-events-none absolute inset-x-0 top-[calc(var(--mygo-titlebar-height,0px)-1px)] z-20 hidden h-px bg-border in-data-[desktop-title-bar]:block"
        />
        <AppSidebar
          viewedServerID={conversationRoute?.params.serverID}
          conversationID={conversationRoute?.params.conversationID}
          worldStatus={worldStatusState.status}
        />
        {/* 页面区填满可见区域，只有下面的内容区滚动。 */}
        <SidebarInset className="h-full min-h-0 min-w-0 [--header-bleed:0px] [--sidebar-occupied:0px] md:peer-data-[state=collapsed]:[--header-bleed:var(--sidebar-width-icon)] md:peer-data-[state=collapsed]:[--sidebar-occupied:var(--sidebar-width-icon)] md:peer-data-[state=expanded]:[--sidebar-occupied:var(--sidebar-width)]">
          {/* 桌面窗口的顶栏可拖动，左右给系统窗口按钮留白；侧栏收起时，顶栏延伸到窗口左缘。 */}
          <header
            data-app-title-bar
            data-subtitle={page?.subtitle ? "" : undefined}
            className="relative z-10 flex h-10 shrink-0 items-center gap-2 border-b bg-background px-4 in-data-[desktop-title-bar]:-ml-(--header-bleed) in-data-[desktop-title-bar]:h-(--mygo-titlebar-height) in-data-[desktop-title-bar]:border-b-0 in-data-[desktop-title-bar]:pr-[calc(1rem+var(--mygo-titlebar-inset-right,0px))] in-data-[desktop-title-bar]:pl-[max(1rem,calc(var(--mygo-titlebar-inset-left,0px)-var(--sidebar-occupied)+var(--header-bleed)+0.5rem))] in-data-[desktop-title-bar]:transition-[margin,padding] in-data-[desktop-title-bar]:duration-200 in-data-[desktop-title-bar]:ease-linear in-data-[desktop-title-bar]:[--app-region:drag] max-md:data-subtitle:not-in-data-[desktop-title-bar]:min-h-12"
          >
            <div
              className={cn(
                "flex min-w-0 flex-1 items-center gap-2",
                page?.compactTopBar && "max-w-[var(--settings-content-width)]"
              )}
            >
              <Tooltip>
                <TooltipTrigger
                  render={
                    <SidebarTrigger
                      aria-label={t("common.actions.toggleSidebar")}
                      {...sidebarIconButtonProps}
                      className={`${sidebarIconButtonProps.className} shrink-0`}
                    />
                  }
                />
                <TooltipContent className="text-caption">
                  {t("common.actions.toggleSidebar")}
                </TooltipContent>
              </Tooltip>
              <MobileServerConnectionControl />
              <motion.div
                layout={page?.compactTopBar ? false : "position"}
                transition={{
                  duration: 0.2,
                  ease: "easeInOut",
                }}
                className="min-w-0 flex-1"
              >
                <Breadcrumb
                  aria-label={t("common.breadcrumb")}
                  className="min-w-0 flex-1"
                >
                  <BreadcrumbList className="min-w-0 flex-nowrap text-ui">
                    {settingsParent?.to && (
                      <BreadcrumbItem className="shrink-0 md:hidden">
                        <BreadcrumbLink
                          className="inline-flex size-6 items-center justify-center color-muted hover:bg-muted focus-visible:ring-1 focus-visible:ring-ring"
                          aria-label={settingsParent.label}
                          render={<NavigationButton to={settingsParent.to} />}
                        >
                          <ChevronLeftIcon
                            className="size-icon-standard"
                            aria-hidden
                          />
                        </BreadcrumbLink>
                      </BreadcrumbItem>
                    )}
                    {parents.map((ancestor, index) => (
                      <Fragment key={`${ancestor.label}:${index}`}>
                        {/* 设置子页在窄屏用返回箭头，其余页面仍保留最近的父级。 */}
                        <BreadcrumbItem
                          className={cn(
                            index === 0 && ancestor.icon !== "mail"
                              ? "shrink-0"
                              : "min-w-0",
                            (compactBreadcrumb || index < parents.length - 1) &&
                              "hidden md:inline-flex"
                          )}
                        >
                          {ancestor.icon === "mail" && ancestor.to ? (
                            <Tooltip>
                              <TooltipTrigger
                                render={
                                  <BreadcrumbLink
                                    className="inline-flex max-w-48 min-w-0 text-link items-center gap-1 color-muted"
                                    render={
                                      <NavigationButton to={ancestor.to} />
                                    }
                                  />
                                }
                              >
                                <MailIcon
                                  className="size-3.5 shrink-0"
                                  aria-hidden
                                />
                                <span className="min-w-0 truncate">
                                  {ancestor.label}
                                </span>
                              </TooltipTrigger>
                              <TooltipContent className="text-caption wrap-anywhere">
                                {ancestor.tooltip ?? ancestor.label}
                              </TooltipContent>
                            </Tooltip>
                          ) : ancestor.to ? (
                            <OverflowTooltip
                              data-slot="breadcrumb-link"
                              render={
                                <BreadcrumbLink
                                  className="max-w-48 min-w-0 text-link truncate color-muted"
                                  render={<NavigationButton to={ancestor.to} />}
                                />
                              }
                            >
                              {ancestor.label}
                            </OverflowTooltip>
                          ) : (
                            <span className="inline-flex min-w-0 items-center gap-1 color-muted">
                              {ancestor.icon === "mail" && (
                                <MailIcon
                                  className="size-3.5 shrink-0"
                                  aria-hidden
                                />
                              )}
                              <span className="truncate">{ancestor.label}</span>
                            </span>
                          )}
                        </BreadcrumbItem>
                        <BreadcrumbSeparator
                          className={cn(
                            "shrink-0 color-muted",
                            (compactBreadcrumb || index < parents.length - 1) &&
                              "hidden md:block"
                          )}
                        />
                      </Fragment>
                    ))}
                    <BreadcrumbItem
                      className={cn(
                        "min-w-0",
                        page?.titleStatus && "gap-2",
                        page?.subtitle &&
                          "flex-col items-start gap-0 md:flex-row md:items-center md:gap-2"
                      )}
                    >
                      {page?.onTitleClick ? (
                        // 能改名的标题是按钮，点开改名弹窗
                        <OverflowTooltip
                          render={
                            <button
                              type="button"
                              aria-current="page"
                              aria-haspopup="dialog"
                              aria-description={t("common.actions.rename")}
                              className="max-w-full min-w-0 truncate text-foreground outline-none hover:bg-muted focus-visible:ring-1 focus-visible:ring-ring"
                              onClick={page.onTitleClick}
                            />
                          }
                        >
                          {title}
                        </OverflowTooltip>
                      ) : (
                        <OverflowTooltip
                          data-slot="breadcrumb-page"
                          render={
                            <BreadcrumbPage
                              className="max-w-full truncate"
                              aria-label={title + titleSuffix}
                            />
                          }
                        >
                          {title}
                          {titleSuffix && (
                            <span className="color-muted">{titleSuffix}</span>
                          )}
                        </OverflowTooltip>
                      )}
                      {page?.titleStatus &&
                        (compactBreadcrumb ? (
                          <span className="max-md:shrink-0 max-md:whitespace-nowrap">
                            {page.titleStatus}
                          </span>
                        ) : (
                          page.titleStatus
                        ))}
                      {page?.subtitle && (
                        <OverflowTooltip
                          render={
                            <span className="max-w-full truncate text-caption color-muted md:max-w-56" />
                          }
                        >
                          {page.subtitle}
                        </OverflowTooltip>
                      )}
                    </BreadcrumbItem>
                  </BreadcrumbList>
                </Breadcrumb>
              </motion.div>
              <motion.div
                layout={page?.compactTopBar ? false : "position"}
                transition={{
                  duration: 0.2,
                  ease: "easeInOut",
                }}
                ref={setPageActionsTarget}
                className={cn(
                  "flex min-w-0 items-center gap-2 empty:hidden",
                  (page?.compactTopBar || compactBreadcrumb) && "shrink-0"
                )}
              />
            </div>
          </header>
          {/* relative 让页面里 sr-only 这类绝对定位的文字随页面区滚动，不撑出整页滚动 */}
          <div className="relative flex min-h-0 min-w-0 flex-1 flex-col gap-4 overflow-y-auto">
            {/* 对话之间复用公共布局；其他页面首次加载时立即占位，不留旧页面操作。 */}
            <Suspense
              key={
                conversationRoute
                  ? "conversation"
                  : (getSettingsEditorRoot(location.pathname) ??
                    location.pathname)
              }
              fallback={<Skeleton className="m-4 h-64" />}
            >
              <PageActionsTargetContext.Provider value={pageActionsTarget}>
                <WorldStatusContext.Provider
                  key={getServerIdentityKey(connection.entry)}
                  value={worldStatusState}
                >
                  <Outlet context={setNavigation} />
                </WorldStatusContext.Provider>
              </PageActionsTargetContext.Provider>
            </Suspense>
          </div>
        </SidebarInset>
      </SidebarProvider>
    </LayoutGroup>
  )
}

// 手机抽屉关闭后，顶栏仍能查看连接并手动重连。
function MobileServerConnectionControl() {
  const { isMobile } = useSidebar()
  const openMobile = useSidebarMobileOpen()
  return (
    <AnimatePresence initial={false} mode="popLayout">
      {isMobile && !openMobile && (
        <ServerConnectionControl
          key="header-server"
          layoutId="server-connection"
        />
      )}
    </AnimatePresence>
  )
}

// 左栏显示 serve 连接状态、新对话入口、未归档对话和设置入口；
// 正在看对话时，新对话入口带上这个对话的工作位置作为新对话页的预填。
function AppSidebar({
  viewedServerID,
  conversationID,
  worldStatus,
}: {
  viewedServerID?: string
  conversationID?: ConversationID
  worldStatus?: WorldStatus
}) {
  const { t } = useTranslation()
  const { setOpenMobile, isMobile, state, toggleSidebar } = useSidebar()
  const openMobile = useSidebarMobileOpen()
  const warm = useWarmConversationPanel(isMobile)
  const connection = useServerConnection()
  const { pathname, search } = useLocation()
  const contactsPath = getContactsPath(connection.getServerID())
  const connected = useStore(connection.$state) === "connected"
  const contactsConnected =
    worldStatus?.enabled === true && worldStatus.connected && connected
  const contactsStatusLabel = t(
    contactsConnected ? "world.connected" : "world.disconnected"
  )
  const viewedConversation = useQuery({
    ...conversationOptions(connection, conversationID ?? ""),
    enabled: !!conversationID,
  })
  const newConversationState: NewConversationLocationState | undefined =
    viewedConversation.data
      ? {
          preset: getWorkLocationSettings(
            getConversationWorkLocation(viewedConversation.data.conversation)
          ),
        }
      : undefined
  const servers = useStore($servers)
  const serveName = getServerDisplay(
    servers.find((s) => s.url === connection.entry.url) ?? connection.entry
  ).name
  const recordSidebarServerName = useRecordSidebarServerName()
  const serverNameRef = useCallback(
    (element: HTMLSpanElement | null) => {
      if (!element || !recordSidebarServerName(serveName)) return
      element.dataset.serverNameChanged = ""
      const [animation] = element.getAnimations()
      const clear = () => delete element.dataset.serverNameChanged
      if (animation) void animation.finished.then(clear, clear)
      else clear()
    },
    [recordSidebarServerName, serveName]
  )
  // 收起的桌面左栏靠 tooltip 显示名字；手机抽屉里不包 tooltip，
  // 否则抽屉打开时获得焦点的按钮带着隐藏的 tooltip，第一次 Esc 只关掉它
  const getTooltip = (label: string) =>
    isMobile ? undefined : { children: label, className: "text-caption" }
  const sidebarContent = (
    <>
      {/* 桌面窗口的侧栏顶行是标题栏的一段：顶栏样式、可拖动，左侧窗口按钮后放品牌；
          展开时右竖线由侧栏容器画并贯穿到顶，收起时整行高度归 0；其余环境高度为 0 */}
      <div
        aria-hidden
        className="hidden h-[var(--mygo-titlebar-height,0px)] shrink-0 items-center gap-2 overflow-hidden pl-[calc(var(--mygo-titlebar-inset-left,0px)+0.5rem)] transition-[height] duration-200 ease-linear group-data-[collapsible=icon]:h-0 in-data-[desktop-title-bar]:flex in-data-[desktop-title-bar]:bg-background in-data-[desktop-title-bar]:[--app-region:drag]"
      >
        <img
          src={`${import.meta.env.BASE_URL}icons/openvaala-192.png`}
          alt=""
          loading="lazy"
          className="size-4 shrink-0"
        />
        <span className="text-ui color-muted">OpenVaala</span>
      </div>
      <SidebarHeader
        data-server-connection-header=""
        className="h-10 justify-center px-2 py-0"
      >
        <div className="flex min-w-0 items-center rounded-md hover:bg-sidebar-accent">
          <div className="relative size-8 shrink-0">
            <AnimatePresence initial={false} mode="popLayout">
              {(!isMobile || openMobile) && (
                <ServerConnectionControl
                  key="sidebar-server"
                  layoutId={isMobile ? "server-connection" : undefined}
                  showTooltip={!isMobile}
                />
              )}
            </AnimatePresence>
          </div>
          <SidebarMenuButton
            className="min-w-0 flex-1 pl-0 text-ui group-data-[collapsible=icon]:hidden hover:bg-transparent active:bg-transparent"
            render={
              <NavigationButton to={getServerPath(connection.getServerID())} />
            }
            onClick={() => setOpenMobile(false)}
          >
            <span
              key={serveName}
              ref={serverNameRef}
              className="truncate motion-safe:data-[server-name-changed]:animate-in motion-safe:data-[server-name-changed]:duration-150 motion-safe:data-[server-name-changed]:fade-in-0 motion-safe:data-[server-name-changed]:slide-in-from-bottom-1"
            >
              {serveName}
            </span>
          </SidebarMenuButton>
        </div>
      </SidebarHeader>
      <SidebarContent className="overflow-hidden">
        <SidebarGroup className="shrink-0 pt-0">
          <SidebarMenu>
            <SidebarMenuItem>
              <SidebarMenuButton
                className="sidebar-primary-navigation text-ui"
                aria-label={t("conversationList.newConversation")}
                render={
                  <NavigationButton
                    to={{
                      pathname: getServerPath(connection.getServerID()),
                      search: getConversationListSearch(search),
                    }}
                    state={newConversationState}
                  />
                }
                tooltip={getTooltip(t("conversationList.newConversation"))}
                onClick={() => setOpenMobile(false)}
              >
                <PlusIcon />
                <span>{t("conversationList.newConversation")}</span>
              </SidebarMenuButton>
            </SidebarMenuItem>
            {worldStatus?.enabled && (
              <SidebarMenuItem>
                <SidebarMenuButton
                  className="sidebar-primary-navigation overflow-visible text-ui"
                  isActive={pathname === contactsPath}
                  render={
                    <NavigationButton
                      to={{
                        pathname: contactsPath,
                        search: getConversationListSearch(search),
                      }}
                    />
                  }
                  aria-label={t("world.contacts")}
                  aria-description={contactsStatusLabel}
                  tooltip={
                    state === "collapsed"
                      ? getTooltip(t("world.contacts"))
                      : undefined
                  }
                  onClick={() => setOpenMobile(false)}
                >
                  <WorldIconWithStatus
                    icon={<UsersIcon className="size-icon-primary" />}
                    className="size-icon-primary"
                    online={contactsConnected}
                    label={contactsStatusLabel}
                    ringClassName="ring-sidebar"
                  />
                  <span className="min-w-0 truncate group-data-[collapsible=icon]:hidden">
                    {t("world.contacts")}
                  </span>
                </SidebarMenuButton>
              </SidebarMenuItem>
            )}
          </SidebarMenu>
        </SidebarGroup>
        <ConversationList
          worldStatus={worldStatus}
          viewedServerID={viewedServerID}
          viewedConversationID={conversationID}
          viewedConversation={viewedConversation.data?.conversation}
        />
      </SidebarContent>
      <SidebarFooter>
        <SidebarMenu>
          <SidebarMenuItem>
            <SidebarMenuButton
              className="sidebar-primary-navigation text-ui"
              aria-label={t("settings.title")}
              render={
                <NavigationButton
                  to={{
                    pathname: getSettingsPath(
                      connection.getServerID(),
                      "general"
                    ),
                    search: getConversationListSearch(search),
                  }}
                />
              }
              isActive={pathname.startsWith(
                getServerPath(connection.getServerID()) + "/settings/"
              )}
              tooltip={getTooltip(t("settings.title"))}
              onClick={() => setOpenMobile(false)}
            >
              <SettingsIcon />
              <span>{t("settings.title")}</span>
            </SidebarMenuButton>
          </SidebarMenuItem>
        </SidebarMenu>
      </SidebarFooter>
      <Tooltip>
        <TooltipTrigger
          onClick={toggleSidebar}
          render={
            <SidebarRail
              aria-label={t("common.actions.toggleSidebar")}
              title={undefined}
            />
          }
        />
        <TooltipContent className="text-caption">
          {t("common.actions.toggleSidebar")}
        </TooltipContent>
      </Tooltip>
    </>
  )
  if (isMobile) {
    return (
      <Drawer
        open={openMobile}
        onOpenChange={setOpenMobile}
        swipeDirection={document.dir === "rtl" ? "right" : "left"}
      >
        <DrawerContent
          keepMounted={warm}
          inert={!openMobile}
          aria-hidden={!openMobile || undefined}
          data-sidebar="sidebar"
          data-mobile="true"
          conversationPanel="sidebar"
          className="bg-sidebar p-0 text-sidebar-foreground"
        >
          <DrawerTitle className="sr-only">
            {t("conversationList.heading")}
          </DrawerTitle>
          {sidebarContent}
        </DrawerContent>
      </Drawer>
    )
  }
  return (
    <Sidebar
      collapsible="icon"
      className="transition-[left,right,width,top] group-data-[collapsible=icon]:top-[var(--mygo-titlebar-height,0px)] group-data-[collapsible=icon]:h-[calc(100svh-var(--mygo-titlebar-height,0px))]"
    >
      {sidebarContent}
    </Sidebar>
  )
}
