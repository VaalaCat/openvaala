import {
  ChevronDownIcon,
  GlobeIcon,
  ScreenShareIcon,
  TerminalIcon,
  type LucideIcon,
} from "lucide-react"
import { useTranslation } from "react-i18next"
import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuShortcut,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import type { useWorkspaceActionExecutors } from "@/hooks/use-work-location"
import type { TabWorkspace } from "@/lib/workspace/tab-workspace"

// 桌面菜单和手机标签抽屉共用三个新建入口。
export function WorkspaceOpenEntries({
  workspace,
  actions,
  tabSetID,
  onTerminal,
  onOpened,
}: {
  workspace: TabWorkspace
  actions: ReturnType<typeof useWorkspaceActionExecutors>
  tabSetID?: string
  onTerminal?: () => void
  onOpened?: () => void
}) {
  const { t } = useTranslation()
  const { executors, desktop, defaultExecutorID, retry } = actions
  // 1. 绑定每项操作，选择机器后才打开标签。
  const entries = [
    {
      title: t("workspace.terminal.screen"),
      Icon: TerminalIcon,
      ids: executors?.terminal,
      open: (id: string) => {
        onTerminal?.()
        void workspace.openTerminal(id, tabSetID)
      },
    },
    {
      title: t("workspace.browser.title"),
      Icon: GlobeIcon,
      ids: executors?.browser,
      open: (id: string) => {
        workspace.openBrowser(
          id,
          workspace.getDefaultBrowserSessionName(),
          tabSetID
        )
      },
    },
    {
      title: t("workspace.desktop.title"),
      Icon: ScreenShareIcon,
      ids: desktop,
      open: (id: string) => {
        workspace.openDesktop(id, tabSetID)
      },
    },
  ]
  return entries.map(({ title, Icon, ids, open }) => (
    <WorkspaceOpenEntry
      key={title}
      title={title}
      Icon={Icon}
      ids={ids}
      defaultExecutorID={defaultExecutorID}
      retry={retry}
      onOpened={onOpened}
      open={open}
    />
  ))
}

// 只有一台时直接打开，多台时复用各端已有的桌面选机菜单。
function WorkspaceOpenEntry({
  title,
  Icon,
  ids,
  defaultExecutorID,
  retry,
  onOpened,
  open,
}: {
  title: string
  Icon: LucideIcon
  ids?: string[]
  defaultExecutorID?: string
  retry?: () => void
  onOpened?: () => void
  open(id: string): void
}) {
  // 1. 多台机器时，窄屏用独立菜单，宽屏用二级菜单。
  if (ids?.length === 0) return null
  const select = (id: string) => {
    open(id)
    onOpened?.()
  }
  if (ids && ids.length > 1) {
    const items = (
      <DropdownMenuGroup>
        {ids.map((id) => (
          <DropdownMenuItem key={id} onClick={() => select(id)}>
            <span className="min-w-0 truncate">{id}</span>
          </DropdownMenuItem>
        ))}
      </DropdownMenuGroup>
    )
    return onOpened ? (
      <DropdownMenu modal={false}>
        <DropdownMenuTrigger
          render={<Button variant="outline" className="flex-1 text-ui" />}
        >
          <Icon data-icon="inline-start" />
          {title}
          <ChevronDownIcon data-icon="inline-end" />
        </DropdownMenuTrigger>
        <DropdownMenuContent
          side="top"
          className="w-max max-w-[calc(100dvw-1.5rem)]"
        >
          {items}
        </DropdownMenuContent>
      </DropdownMenu>
    ) : (
      <DropdownMenuSub>
        <DropdownMenuSubTrigger>
          <Icon />
          {title}
        </DropdownMenuSubTrigger>
        <DropdownMenuSubContent className="max-w-56">
          {items}
        </DropdownMenuSubContent>
      </DropdownMenuSub>
    )
  }
  // 2. 单机、禁用和重试共用原有的按钮和菜单行。
  const id = ids?.[0]
  const suffix = id && defaultExecutorID && id !== defaultExecutorID && (
    <DropdownMenuShortcut className="min-w-0 truncate">
      @{id}
    </DropdownMenuShortcut>
  )
  const choose = () => (id ? select(id) : retry?.())
  const disabled = !id && !retry
  return onOpened ? (
    <Button
      variant="outline"
      className="min-w-0 flex-1 text-ui"
      disabled={disabled}
      onClick={choose}
    >
      <Icon data-icon="inline-start" />
      {title}
      {suffix}
    </Button>
  ) : (
    <DropdownMenuItem disabled={disabled} onClick={choose}>
      <Icon />
      {title}
      {suffix}
    </DropdownMenuItem>
  )
}
