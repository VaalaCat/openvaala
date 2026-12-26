import { useTranslation } from "react-i18next"
import { cn } from "@/lib/utils"
import { StatusDot } from "@/components/base/status-dot"
import type { EnvdStatus } from "@/lib/api/protocol.gen"

export function EnvdStatusLabel({
  status = "never_connected",
  className = "text-caption",
}: {
  status?: EnvdStatus
  className?: string
}) {
  const { t } = useTranslation()
  const text =
    status === "online"
      ? t("settings.executors.online")
      : status === "offline"
        ? t("settings.executors.offline")
        : t("settings.executors.neverConnected")
  return (
    <span
      className={cn(
        "inline-flex shrink-0 items-center gap-2 color-subtle",
        className
      )}
    >
      <StatusDot tone={status === "online" ? "success" : "neutral"} label="" />{" "}
      {text}
    </span>
  )
}
