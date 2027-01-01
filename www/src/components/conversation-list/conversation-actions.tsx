import { worldStatusOptions } from "@/lib/query/world"
import { useState, type ReactElement } from "react"
import { useMutation, useQuery } from "@tanstack/react-query"
import { useStore } from "@nanostores/react"
import {
  ArchiveIcon,
  ArchiveRestoreIcon,
  GitForkIcon,
  ForwardIcon,
  MoreHorizontalIcon,
  PencilIcon,
  Trash2Icon,
} from "lucide-react"
import { useTranslation } from "react-i18next"
import { useLocation, useNavigate } from "react-router"
import { ConfigurationChangeDialog } from "@/components/base/configuration-change-dialog"
import { RequestError } from "@/components/base/request-error"
import { RenameConversationDialog } from "@/components/conversation-list/rename-conversation-dialog"
import { useServerConnection } from "@/components/server-connection-provider"
import { useConversationWorkspaces } from "@/hooks/use-conversation-workspaces"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { useSidebar } from "@/components/ui/sidebar"
import type { ServerConnection } from "@/lib/api/server-connection"
import type { Conversation } from "@/lib/api/protocol.gen"
import { notifyFailure, notifySuccess } from "@/lib/notify"
import {
  archiveConversationOptions,
  deleteConversationOptions,
  getForkSourceModel,
} from "@/lib/query/conversation"
import {
  getConversationListSearch,
  getServerPath,
  getConversationPath,
} from "@/lib/paths"

// 对话行的「⋯」菜单：改名、分叉、归档或取消归档、删除；改名和删除的对话框跟着菜单一起挂载
export function ConversationActions({
  conversation,
  connection,
  name,
  trigger,
}: ConversationActionsProps) {
  const { t } = useTranslation()
  const [ready, setReady] = useState(false)
  const [open, setOpen] = useState(false)
  const prepare = () => setReady(true)
  return (
    <DropdownMenu
      open={open}
      onOpenChange={(next) => {
        if (next) prepare()
        setOpen(next)
      }}
    >
      <DropdownMenuTrigger
        render={trigger}
        aria-label={t("conversationList.actions.more", { name })}
        onPointerEnter={prepare}
        onFocus={prepare}
        onPointerDown={prepare}
        onContextMenu={(event) => {
          event.preventDefault()
          prepare()
          setOpen(true)
        }}
      >
        <MoreHorizontalIcon />
      </DropdownMenuTrigger>
      {ready && (
        <ConversationActionContent
          conversation={conversation}
          connection={connection}
          name={name}
          menuOpen={open}
        />
      )}
    </DropdownMenu>
  )
}

type ConversationActionsProps = ConversationActionContentProps & {
  trigger: ReactElement
}
type ConversationActionContentProps = {
  conversation: Conversation
  connection: ServerConnection
  // 对话的显示名，没有标题时是「新对话」
  name: string
}

function ConversationActionContent({
  conversation,
  connection,
  name,
  menuOpen,
}: ConversationActionContentProps & { menuOpen: boolean }) {
  const { t } = useTranslation()
  const foreground = useServerConnection() === connection
  const connected = useStore(connection.$state) === "connected"
  const navigate = useNavigate()
  const { search } = useLocation()
  const { setOpenMobile } = useSidebar()
  const workspaces = useConversationWorkspaces()
  const [dialog, setDialog] = useState<"rename" | "delete">()
  const world = useQuery({
    ...worldStatusOptions(connection),
    enabled: menuOpen && connected,
  })
  const archive = useMutation(archiveConversationOptions(connection))
  const isArchived = !!conversation.archived_at
  function handleFork() {
    const serverID = connection.getServerID()
    const sync = foreground
      ? workspaces.getWorkspace(conversation.id)?.getRootSync()
      : undefined
    const params = new URLSearchParams(getConversationListSearch(search))
    params.set("fork_from", conversation.id)
    setOpenMobile(false)
    void navigate(
      { pathname: getServerPath(serverID), search: params.toString() },
      {
        state: {
          forkModel: getForkSourceModel(
            sync?.$sessions.get()[conversation.root_session_id]?.session,
            sync?.$externalState.get().options?.model?.current_value
          ),
        },
      }
    )
  }
  async function handleArchive() {
    try {
      await archive.mutateAsync({
        conversationID: conversation.id,
        archived: !isArchived,
      })
      notifySuccess(
        t(
          isArchived
            ? "conversationList.unarchive.success"
            : "conversationList.archive.success",
          { name }
        )
      )
    } catch (error) {
      notifyFailure(error, t)
    }
  }
  return (
    <>
      <DropdownMenuContent align="end" className="sidebar-action-menu min-w-40">
        <DropdownMenuGroup>
          <DropdownMenuItem onClick={() => setDialog("rename")}>
            <PencilIcon />
            {t("common.actions.rename")}
          </DropdownMenuItem>
          {world.data?.enabled && (
            <DropdownMenuItem
              onClick={() => {
                setOpenMobile(false)
                const params = new URLSearchParams(
                  getConversationListSearch(search)
                )
                params.set("forward", "1")
                void navigate({
                  pathname: getConversationPath(
                    connection.getServerID(),
                    conversation.id
                  ),
                  search: params.toString(),
                })
              }}
            >
              <ForwardIcon />
              {t("world.forward")}
            </DropdownMenuItem>
          )}
          <DropdownMenuItem onClick={handleFork}>
            <GitForkIcon />
            {t("conversationList.actions.fork")}
          </DropdownMenuItem>
          <DropdownMenuItem
            disabled={archive.isPending || !connected}
            onClick={() => void handleArchive()}
          >
            {isArchived ? <ArchiveRestoreIcon /> : <ArchiveIcon />}
            {t(
              isArchived
                ? "conversationList.actions.unarchive"
                : "conversationList.actions.archive"
            )}
          </DropdownMenuItem>
        </DropdownMenuGroup>
        <DropdownMenuSeparator />
        <DropdownMenuGroup>
          <DropdownMenuItem
            variant="destructive"
            disabled={!connected}
            onClick={() => setDialog("delete")}
          >
            <Trash2Icon />
            {t("conversationList.actions.delete")}
          </DropdownMenuItem>
        </DropdownMenuGroup>
      </DropdownMenuContent>
      {dialog === "rename" && (
        <RenameConversationDialog
          connection={connection}
          conversationID={conversation.id}
          title={conversation.title ?? ""}
          open={dialog === "rename"}
          onOpenChange={(open) => setDialog(open ? "rename" : undefined)}
          onRenamed={() => {
            setDialog(undefined)
            notifySuccess(t("conversationList.rename.success"))
          }}
        />
      )}
      {dialog === "delete" && (
        <DeleteConversationDialog
          connection={connection}
          conversation={conversation}
          name={name}
          open={dialog === "delete"}
          onOpenChange={(open) => setDialog(open ? "delete" : undefined)}
        />
      )}
    </>
  )
}

// 删除对话的确认框；失败时留在框内显示原因。删除的正是当前打开的对话时，回到新对话页
function DeleteConversationDialog({
  conversation,
  connection,
  name,
  open,
  onOpenChange,
}: {
  conversation: Conversation
  connection: ServerConnection
  name: string
  open: boolean
  onOpenChange(open: boolean): void
}) {
  const { t } = useTranslation()
  const foreground = useServerConnection() === connection
  const connected = useStore(connection.$state) === "connected"
  const navigate = useNavigate()
  const { search } = useLocation()
  const workspaces = useConversationWorkspaces()
  const remove = useMutation(deleteConversationOptions(connection))
  function handleOpenChange(next: boolean) {
    if (!next) remove.reset()
    onOpenChange(next)
  }
  function handleConfirm() {
    remove.mutate(conversation.id, {
      onSuccess: () => {
        handleOpenChange(false)
        notifySuccess(t("conversationList.delete.success", { name }))
        if (!foreground) return
        const isOpened =
          workspaces.$currentConversationID.get() === conversation.id
        workspaces.forget(conversation.id)
        if (isOpened)
          void navigate({
            pathname: getServerPath(connection.getServerID()),
            search: getConversationListSearch(search),
          })
      },
    })
  }
  return (
    <ConfigurationChangeDialog
      open={open}
      title={t("conversationList.delete.title", { name })}
      description={t("conversationList.delete.description")}
      preview={remove.isError && <RequestError error={remove.error} />}
      confirmLabel={t("conversationList.delete.confirm")}
      destructive
      pending={remove.isPending}
      confirmDisabled={!connected}
      onConfirm={handleConfirm}
      onOpenChange={handleOpenChange}
    />
  )
}
