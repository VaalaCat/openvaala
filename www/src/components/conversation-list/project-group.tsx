import { useState } from "react"
import { useStore } from "@nanostores/react"
import { useSortable } from "@dnd-kit/sortable"
import {
  useInfiniteQuery,
  useMutation,
  useQueryClient,
} from "@tanstack/react-query"
import {
  ChevronDownIcon,
  ChevronRightIcon,
  MonitorIcon,
  MoreHorizontalIcon,
  PencilIcon,
  PlusIcon,
  ServerIcon,
  Trash2Icon,
} from "lucide-react"
import { useTranslation } from "react-i18next"
import { useLocation } from "react-router"
import { ConfigurationChangeDialog } from "@/components/base/configuration-change-dialog"
import { InfiniteList } from "@/components/base/infinite-list"
import { sidebarIconButtonProps } from "@/components/base/sidebar-icon-button"
import { NavigationButton } from "@/components/base/navigation-button"
import { RequestError } from "@/components/base/request-error"
import { StatusDot } from "@/components/base/status-dot"
import { RenameDialog } from "@/components/conversation-list/rename-conversation-dialog"
import { ConversationListItem } from "@/components/conversation-list/conversation-list-item"
import { SidebarWorkPath } from "@/components/conversation-list/sidebar-work-path"
import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { SidebarMenuButton, useSidebar } from "@/components/ui/sidebar"
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip"
import type { Conversation, Project, Session } from "@/lib/api/protocol.gen"
import type { RunningConversationsSync } from "@/lib/api/running-conversations-sync"
import type { ServerConnection } from "@/lib/api/server-connection"
import type { WorldThreadBinding } from "@/lib/api/world"
import { getProjectMachineName } from "@/lib/conversation-display"
import { notifySuccess } from "@/lib/notify"
import { getConversationListSearch, getServerPath } from "@/lib/paths"
import {
  conversationListOptions,
  conversationListOrder,
  deleteProjectOptions,
  getCachedConversationListEntry,
  renameProjectOptions,
  type ConversationListFilter,
} from "@/lib/query/conversation"
import { shouldShowLoadError } from "@/lib/rpc-error"
import {
  getWorkDirectoryParts,
  getWorkLocationSettings,
} from "@/lib/work-location"

export function ProjectGroup({
  project,
  sortableID,
  canReorder,
  connection,
  running,
  serverName,
  executor,
  source,
  expanded,
  hasRunningConversation,
  onToggle,
  viewedConversationID,
  viewedConversation,
  inboundThreads,
}: {
  project: Project
  sortableID: string
  canReorder: boolean
  connection: ServerConnection
  running: RunningConversationsSync
  serverName: string
  executor?: { name?: string; kind?: string }
  source: ConversationListFilter["source"]
  expanded: boolean
  hasRunningConversation: boolean
  onToggle(): void
  viewedConversationID?: Conversation["id"]
  viewedConversation?: Conversation
  inboundThreads?: Map<string, WorldThreadBinding>
}) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const { search } = useLocation()
  const { isMobile, setOpenMobile } = useSidebar()
  const [menuOpen, setMenuOpen] = useState(false)
  const [dialog, setDialog] = useState<"rename" | "delete">()
  const { directory, executor_id: executorID } = project
  const position = { directory, executor_id: executorID }
  const name = directory
    ? project.name
    : t("conversationList.directory.unspecified")
  const {
    activeIndex,
    overIndex,
    isOver,
    isDragging,
    listeners,
    setActivatorNodeRef,
    setDraggableNodeRef,
    setDroppableNodeRef,
  } = useSortable({
    id: sortableID,
    disabled: { draggable: !canReorder, droppable: !canReorder },
    data: { projectName: name },
  })
  const insertion =
    isOver && !isDragging && activeIndex >= 0
      ? activeIndex < overIndex
        ? "after"
        : "before"
      : undefined
  const { parent } = getWorkDirectoryParts(directory)
  const machineName = getProjectMachineName(
    serverName,
    executorID,
    executor?.name
  )
  const Icon = !executorID || executorID === "local" ? MonitorIcon : ServerIcon
  const Arrow = expanded ? ChevronDownIcon : ChevronRightIcon
  const where = {
    pathname: getServerPath(connection.getServerID()),
    search: getConversationListSearch(search),
  }
  const preset = { preset: getWorkLocationSettings({ executorID, directory }) }
  const hasConversations = project.has_conversations
  const rename = useMutation(renameProjectOptions(connection))
  const remove = useMutation(deleteProjectOptions(connection))
  const deleteItem = (
    <DropdownMenuItem
      variant={hasConversations ? "default" : "destructive"}
      disabled={hasConversations}
      className="data-disabled:pointer-events-auto"
      onClick={() => {
        remove.reset()
        setDialog("delete")
      }}
    >
      <Trash2Icon />
      {t("conversationList.project.delete")}
    </DropdownMenuItem>
  )
  function renderConversation(
    conversation: Conversation,
    rootSession?: Session
  ) {
    const session =
      rootSession ??
      getCachedConversationListEntry(
        queryClient,
        connection.getServerID(),
        conversation.id
      )?.root_session
    return (
      <ConversationListItem
        key={conversation.id}
        conversation={conversation}
        rootSession={session}
        connection={connection}
        running={running}
        isOpened={conversation.id === viewedConversationID}
        threadBinding={inboundThreads?.get(conversation.id)}
      />
    )
  }
  const showRunning = !expanded && hasRunningConversation
  const runningLabel = t("conversationList.status.running")
  const toggle = (
    <SidebarMenuButton
      ref={setActivatorNodeRef}
      className="h-10 min-w-0 flex-1 items-start gap-2 overflow-visible p-0 pl-2 text-ui [&_svg[data-executor-icon]]:size-3 [&>span:last-child]:overflow-visible"
      aria-label={name}
      aria-description={showRunning ? runningLabel : undefined}
      aria-expanded={expanded}
      onClick={onToggle}
      {...listeners}
    >
      <Arrow aria-hidden className="mt-1 color-muted" />
      <span className="flex min-w-0 flex-1 flex-col py-0.5">
        <span className="flex min-w-0 items-center gap-2">
          <span className="truncate text-table font-normal color-supporting">
            {name}
          </span>
          {showRunning && <StatusDot tone="info" ripple label={runningLabel} />}
        </span>
        <span className="flex min-w-0 items-center gap-2 text-caption color-muted">
          <Icon aria-hidden data-executor-icon="" className="shrink-0" />
          <span data-project-machine="" className="max-w-1/2 shrink-0 truncate">
            {machineName}
          </span>
          {parent && <SidebarWorkPath projectParent path={parent} />}
        </span>
      </span>
    </SidebarMenuButton>
  )
  const actionStyle = `${sidebarIconButtonProps.className} project-action color-subtle`
  return (
    <li
      ref={setDroppableNodeRef}
      className="relative not-first:mt-2 data-[project-dragging]:opacity-50"
      data-project-directory={directory}
      data-project-insertion={insertion}
      data-project-dragging={isDragging ? "" : undefined}
    >
      <div
        ref={setDraggableNodeRef}
        className="project-header flex items-center"
      >
        {directory ? (
          <Tooltip
            disabled={menuOpen || activeIndex >= 0}
            disableHoverablePopup
          >
            <TooltipTrigger delay={600} closeOnClick render={toggle} />
            <TooltipContent
              side={isMobile ? "bottom" : "right"}
              sideOffset={isMobile ? 4 : 72}
              align="start"
              className="sidebar-tooltip text-caption"
            >
              <div className="text-ui wrap-anywhere">{name}</div>
              <div className="flex gap-2 color-muted">
                <span className="max-w-1/2 shrink-0 truncate">
                  {!executorID || executorID === "local"
                    ? serverName
                    : t("conversationList.project.remoteMachine", {
                        server: serverName,
                        kind: executor?.kind ?? "",
                        name: machineName,
                      })}
                </span>
                <span className="min-w-0">
                  {directory.split(/(?<=\/)/).map((part, index) => (
                    <span key={index}>
                      <span className="whitespace-nowrap">{part}</span>
                      <wbr />
                    </span>
                  ))}
                </span>
              </div>
            </TooltipContent>
          </Tooltip>
        ) : (
          toggle
        )}
        {directory && (
          <div className="flex shrink-0 gap-1">
            <Button
              variant="ghost"
              size="icon"
              {...sidebarIconButtonProps}
              className={actionStyle}
              render={
                <NavigationButton
                  to={where}
                  state={preset}
                  aria-label={t("conversationList.project.createConversation", {
                    name,
                  })}
                  onClick={() => setOpenMobile(false)}
                />
              }
            >
              <PlusIcon />
            </Button>
            <DropdownMenu open={menuOpen} onOpenChange={setMenuOpen}>
              <DropdownMenuTrigger
                render={
                  <Button
                    variant="ghost"
                    size="icon"
                    {...sidebarIconButtonProps}
                    className={actionStyle}
                    aria-label={t("conversationList.project.actions", { name })}
                  />
                }
              >
                <MoreHorizontalIcon />
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end" className="sidebar-action-menu">
                <DropdownMenuGroup>
                  <DropdownMenuItem
                    onClick={() => {
                      rename.reset()
                      setDialog("rename")
                    }}
                  >
                    <PencilIcon />
                    {t("common.actions.rename")}
                  </DropdownMenuItem>
                </DropdownMenuGroup>
                <DropdownMenuSeparator />
                <DropdownMenuGroup>
                  {hasConversations ? (
                    <Tooltip disableHoverablePopup>
                      <TooltipTrigger
                        delay={600}
                        closeOnClick
                        render={deleteItem}
                      />
                      <TooltipContent
                        side="right"
                        className="sidebar-tooltip text-caption"
                      >
                        {t("conversationList.project.notEmpty")}
                      </TooltipContent>
                    </Tooltip>
                  ) : (
                    deleteItem
                  )}
                </DropdownMenuGroup>
              </DropdownMenuContent>
            </DropdownMenu>
            <RenameDialog
              open={dialog === "rename"}
              onOpenChange={(open) => setDialog(open ? "rename" : undefined)}
              heading={t("conversationList.project.rename")}
              label={t("conversationList.project.name")}
              initialTitle={name}
              disabled={rename.isPending}
              pending={rename.isPending}
              error={rename.error}
              requireName
              onSubmit={(next) =>
                rename.mutate(
                  { ...position, name: next },
                  {
                    onSuccess: () => {
                      setDialog(undefined)
                      notifySuccess(t("conversationList.rename.success"))
                    },
                  }
                )
              }
            />
            <ConfigurationChangeDialog
              open={dialog === "delete"}
              onOpenChange={(open) => setDialog(open ? "delete" : undefined)}
              title={t("conversationList.project.deleteTitle", { name })}
              confirmLabel={t("conversationList.project.delete")}
              destructive
              pending={remove.isPending}
              preview={remove.isError && <RequestError error={remove.error} />}
              onConfirm={() =>
                remove.mutate(position, {
                  onSuccess: () => {
                    setDialog(undefined)
                    notifySuccess(
                      t("conversationList.project.deleted", { name })
                    )
                  },
                })
              }
            />
          </div>
        )}
      </div>
      {expanded ? (
        <ProjectConversations
          connection={connection}
          filter={{
            project: position,
            source,
            order: conversationListOrder,
            limit: 5,
          }}
          viewedConversation={viewedConversation}
          renderConversation={renderConversation}
        />
      ) : (
        viewedConversation && <ul>{renderConversation(viewedConversation)}</ul>
      )}
    </li>
  )
}

function ProjectConversations({
  connection,
  filter,
  viewedConversation,
  renderConversation,
}: {
  connection: ServerConnection
  filter: ConversationListFilter
  viewedConversation?: Conversation
  renderConversation(
    conversation: Conversation,
    rootSession?: Session
  ): React.ReactNode
}) {
  const { t } = useTranslation()
  const isConnected = useStore(connection.$state) === "connected"
  const query = useInfiniteQuery(
    conversationListOptions(connection, filter, 20)
  )
  const viewedRow = viewedConversation && (
    <ul>{renderConversation(viewedConversation)}</ul>
  )
  return (
    <>
      {!isConnected && !query.data && viewedRow}
      <InfiniteList
        query={query}
        paused={!isConnected}
        direction="down"
        emptyState={viewedRow}
        shouldShowError={shouldShowLoadError}
        getItems={(page) => page.conversations}
        renderItems={(items) => [
          ...items.map(({ conversation, root_session }) =>
            renderConversation(conversation, root_session)
          ),
          viewedConversation &&
          !items.some(
            ({ conversation }) => conversation.id === viewedConversation.id
          )
            ? renderConversation(viewedConversation)
            : null,
        ]}
        renderNextPage={(fetchNextPage, disabled) => (
          <SidebarMenuButton
            className="h-8 pl-8 text-caption color-muted"
            disabled={disabled}
            onClick={fetchNextPage}
          >
            {t("conversationList.directory.showMore")}
          </SidebarMenuButton>
        )}
      />
    </>
  )
}
