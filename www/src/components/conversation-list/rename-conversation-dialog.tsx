import { useState, type FormEvent } from "react"
import { useMutation } from "@tanstack/react-query"
import { useStore } from "@nanostores/react"
import { useTranslation } from "react-i18next"
import { RequestError } from "@/components/base/request-error"
import type { ServerConnection } from "@/lib/api/server-connection"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Input } from "@/components/ui/input"
import { LatticeLoader } from "@/components/base/lattice-loader"
import type { ConversationID } from "@/lib/api/protocol.gen"
import { renameConversationOptions } from "@/lib/query/conversation"

// 改名对话框；标题留空表示清除标题。对话列表的行菜单和对话页点顶栏标题共用
export function RenameConversationDialog({
  connection,
  conversationID,
  title,
  open,
  onOpenChange,
  onRenamed,
}: {
  connection: ServerConnection
  conversationID: ConversationID
  title: string
  open: boolean
  onOpenChange(open: boolean): void
  onRenamed(): void
}) {
  const { t } = useTranslation()
  const connected = useStore(connection.$state) === "connected"
  const rename = useMutation(renameConversationOptions(connection))
  return (
    <RenameDialog
      open={open}
      onOpenChange={(next) => {
        if (!next) rename.reset()
        onOpenChange(next)
      }}
      heading={t("conversationList.rename.title")}
      label={t("conversationList.rename.label")}
      initialTitle={title}
      pending={rename.isPending}
      disabled={!connected}
      error={rename.error}
      onSubmit={(next) =>
        rename.mutate({ conversationID, title: next }, { onSuccess: onRenamed })
      }
    />
  )
}

// 对话和项目用同一套名称表单，只有项目不允许空名称。
export function RenameDialog({
  open,
  onOpenChange,
  heading,
  ...form
}: {
  open: boolean
  onOpenChange(open: boolean): void
  heading: string
} & Omit<React.ComponentProps<typeof RenameForm>, "onCancel">) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent showCloseButton={false} className="text-body">
        <DialogHeader>
          <DialogTitle className="text-section">{heading}</DialogTitle>
        </DialogHeader>
        <RenameForm {...form} onCancel={() => onOpenChange(false)} />
      </DialogContent>
    </Dialog>
  )
}

function RenameForm({
  initialTitle,
  label,
  disabled,
  requireName,
  pending,
  error,
  onSubmit,
  onCancel,
}: {
  initialTitle: string
  label: string
  disabled?: boolean
  requireName?: boolean
  pending: boolean
  error: Error | null
  onSubmit(name: string): void
  onCancel(): void
}) {
  const { t } = useTranslation()
  const [title, setTitle] = useState(initialTitle)
  const cannotSubmit = disabled || pending || (requireName && !title.trim())
  function handleSubmit(event: FormEvent) {
    event.preventDefault()
    if (!cannotSubmit) onSubmit(title.trim())
  }
  return (
    <form className="flex flex-col gap-4" onSubmit={handleSubmit}>
      <Input
        className="text-ui"
        aria-label={label}
        value={title}
        autoFocus
        autoComplete="off"
        onChange={(event) => setTitle(event.target.value)}
      />
      {error && <RequestError error={error} />}
      <DialogFooter>
        <Button
          className="text-ui"
          type="button"
          variant="outline"
          onClick={onCancel}
        >
          {t("common.actions.cancel")}
        </Button>
        <Button className="text-ui" type="submit" disabled={cannotSubmit}>
          {pending && (
            <LatticeLoader
              data-icon="inline-start"
              aria-label={t("common.loading")}
            />
          )}
          {t("conversationList.rename.save")}
        </Button>
      </DialogFooter>
    </form>
  )
}
