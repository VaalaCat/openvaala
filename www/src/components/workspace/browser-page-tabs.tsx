import { useLayoutEffect, useRef, useState } from "react"
import { useTranslation } from "react-i18next"
import { CheckIcon, PlusIcon, XIcon } from "lucide-react"
import { TabBar } from "@/components/base/tab-bar"
import { Button } from "@/components/ui/button"
import {
  Drawer,
  DrawerContent,
  DrawerFooter,
  DrawerHeader,
  DrawerTitle,
  DrawerTrigger,
} from "@/components/ui/drawer"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { Tabs, TabsList, TabsTrigger } from "@/components/ui/tabs"
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip"

type BrowserPageTabsProps = {
  tabs: readonly {
    tabId: string
    title: string
    url: string
    active: boolean
  }[]
  onSelect(id: string): void
  onClose(id: string): void
  onNew(): void
}

// 上游可能用省略协议的网址充当标题；这时提示和列表只显示完整地址。
function getPageTabLabels(title: string, url: string, fallback: string) {
  const name = title.trim()
  const shortAddress = url.replace(/^https?:\/\//, "")
  if (!name || name === url || name === shortAddress) {
    return {
      name: url || fallback,
      label: shortAddress || fallback,
      address: "",
      addressOnly: !!url,
    }
  }
  return { name, label: name, address: url, addressOnly: false }
}

// 网页标签在浏览器内部横向滚动，新建按钮留在滚动区外。
export function BrowserPageTabBar({
  tabs,
  onSelect,
  onClose,
  onNew,
}: BrowserPageTabsProps) {
  const { t } = useTranslation()
  const active = tabs.find((tab) => tab.active)?.tabId
  const activeTab = useRef<HTMLDivElement>(null)
  const list = useRef<HTMLDivElement>(null)
  // 1. 当前标签或可用宽度变化时，只滚动标签条。
  useLayoutEffect(() => {
    const strip = list.current?.parentElement
    if (!strip) return
    const reveal = () =>
      activeTab.current?.scrollIntoView({ block: "nearest", inline: "nearest" })
    reveal()
    const observer = new ResizeObserver(reveal)
    observer.observe(strip)
    return () => observer.disconnect()
  }, [active, tabs])

  // 2. 关闭按钮是标签按钮的同级元素，关闭时不触发选择。
  return (
    <Tabs
      value={active ?? null}
      onValueChange={(id) => onSelect(id as string)}
      className="shrink-0"
    >
      <TabBar actions={<BrowserNewPageButton onClick={onNew} />}>
        <TabsList
          ref={list}
          aria-label={t("workspace.browser.chromeTabs", { total: tabs.length })}
        >
          {tabs.map(({ tabId, title, url, active }) => {
            const { name, label, address, addressOnly } = getPageTabLabels(
              title,
              url,
              t("workspace.browser.newTab")
            )
            return (
              <div
                key={tabId}
                ref={active ? activeTab : undefined}
                className="tab-bar-tab"
                onAuxClick={(event) => {
                  if (event.button !== 1) return
                  event.preventDefault()
                  onClose(tabId)
                }}
                onMouseDown={(event) => {
                  if (event.button === 1) event.preventDefault()
                }}
              >
                <Tooltip>
                  <TooltipTrigger
                    delay={600}
                    render={<TabsTrigger value={tabId} />}
                  >
                    <span className="truncate">{label}</span>
                  </TooltipTrigger>
                  <TooltipContent className="max-w-xs text-caption">
                    <div className="flex min-w-0 flex-col gap-1">
                      <span
                        className={addressOnly ? "truncate" : "wrap-anywhere"}
                      >
                        {name}
                      </span>
                      {address && (
                        <span className="truncate opacity-75">{address}</span>
                      )}
                    </div>
                  </TooltipContent>
                </Tooltip>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-xs"
                  className="tab-bar-tab-close"
                  aria-label={t("workspace.browser.closeTab", { name })}
                  onClick={() => onClose(tabId)}
                >
                  <XIcon />
                </Button>
              </div>
            )
          })}
        </TabsList>
      </TabBar>
    </Tabs>
  )
}

// 单网页时把同一个新建入口放在地址栏旁。
export function BrowserNewPageButton({
  onClick,
  disabled,
}: {
  onClick(): void
  disabled?: boolean
}) {
  const { t } = useTranslation()
  const label = t("workspace.browser.newTab")
  return (
    <Tooltip>
      <TooltipTrigger
        delay={600}
        render={
          <Button
            type="button"
            variant="ghost"
            size="icon"
            className="w-7 shrink-0 rounded-none color-subtle"
            aria-label={label}
            disabled={disabled}
            onClick={onClick}
          />
        }
      >
        <PlusIcon />
      </TooltipTrigger>
      <TooltipContent>{label}</TooltipContent>
    </Tooltip>
  )
}

// 窄面板用数字入口；手机在底部抽屉显示同一组网页。
export function BrowserPageTabPicker({
  tabs,
  onSelect,
  onClose,
  onNew,
  mobile,
  disabled,
}: BrowserPageTabsProps & { mobile: boolean; disabled: boolean }) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const label = t("workspace.browser.chromeTabs", {
    total: Math.max(1, tabs.length),
  })
  const count = tabs.length > 99 ? "99+" : Math.max(1, tabs.length)
  const trigger = (
    <Button
      type="button"
      variant="ghost"
      size="icon"
      className="w-8 shrink-0 rounded-none color-subtle"
      disabled={disabled}
      aria-label={label}
    >
      <span
        aria-hidden="true"
        className="flex h-4 min-w-4 items-center justify-center border px-0.5 text-caption tabular-nums"
      >
        {count}
      </span>
    </Button>
  )
  const select = (id: string) => {
    setOpen(false)
    onSelect(id)
  }
  const add = () => {
    setOpen(false)
    onNew()
  }

  // 1. 选中或新建时收起，关闭一项时保留列表和新建入口。
  const rows = tabs.map(({ tabId, title, url, active }) => {
    const { name, address } = getPageTabLabels(
      title,
      url,
      t("workspace.browser.newTab")
    )
    const closeLabel = t("workspace.browser.closeTab", { name })
    const text = (
      <>
        <span className="size-4 shrink-0">
          {active && <CheckIcon className="size-4 color-muted" />}
        </span>
        <span className="flex min-w-0 flex-col text-left">
          <span className="truncate">{name}</span>
          {address && (
            <span className="truncate text-caption color-muted">{address}</span>
          )}
        </span>
      </>
    )
    return (
      <div key={tabId} className="flex items-center">
        {mobile ? (
          <Button
            variant="ghost"
            className="min-h-11 min-w-0 flex-1 justify-start gap-2 px-2"
            aria-current={active ? "page" : undefined}
            onClick={() => select(tabId)}
          >
            {text}
          </Button>
        ) : (
          <DropdownMenuItem
            className="min-w-0 flex-1"
            aria-current={active ? "page" : undefined}
            onClick={() => select(tabId)}
          >
            {text}
          </DropdownMenuItem>
        )}
        {tabs.length > 1 &&
          (mobile ? (
            <Button
              variant="ghost"
              size="icon"
              className="size-11 shrink-0"
              aria-label={closeLabel}
              onClick={() => onClose(tabId)}
            >
              <XIcon />
            </Button>
          ) : (
            <DropdownMenuItem
              className="size-8 shrink-0 justify-center p-0"
              aria-label={closeLabel}
              closeOnClick={false}
              onClick={() => onClose(tabId)}
            >
              <XIcon />
            </DropdownMenuItem>
          ))}
      </div>
    )
  })
  const newPage = (
    <>
      <PlusIcon />
      {t("workspace.browser.newTab")}
    </>
  )
  if (mobile) {
    return (
      <Drawer showSwipeHandle open={open} onOpenChange={setOpen}>
        <DrawerTrigger render={trigger} />
        <DrawerContent>
          <DrawerHeader className="px-3 pt-2 pb-1">
            <DrawerTitle className="text-section">
              {t("workspace.browser.tabs")}
            </DrawerTitle>
          </DrawerHeader>
          <div className="min-h-0 overflow-y-auto px-3">{rows}</div>
          <DrawerFooter className="border-t p-3">
            <Button
              variant="ghost"
              className="min-h-11 justify-start px-2"
              onClick={add}
            >
              {newPage}
            </Button>
          </DrawerFooter>
        </DrawerContent>
      </Drawer>
    )
  }
  return (
    <DropdownMenu open={open} onOpenChange={setOpen}>
      <DropdownMenuTrigger render={trigger} />
      <DropdownMenuContent align="end" className="w-72 max-w-[90vw]">
        {tabs.length > 0 && (
          <>
            <DropdownMenuGroup className="max-h-64 overflow-y-auto">
              {rows}
            </DropdownMenuGroup>
            <DropdownMenuSeparator />
          </>
        )}
        <DropdownMenuGroup>
          <DropdownMenuItem onClick={add}>{newPage}</DropdownMenuItem>
        </DropdownMenuGroup>
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
