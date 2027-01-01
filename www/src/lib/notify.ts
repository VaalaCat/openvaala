import { createElement, useEffect, useRef } from "react"
import type { TFunction } from "i18next"
import { toast } from "sonner"
import type { SetDefinitionsResult } from "@/lib/api/protocol.gen"
import { getRpcErrorDetail, getRpcErrorMessage } from "@/lib/rpc-error"

// 全站唯一调用 sonner 的地方；页面和组件只通过这里发 toast。
export function notifySuccess(
  message: string,
  details?: string | { label: string; onClick(): void }
): void {
  toast.success(message, {
    duration: 4000,
    ...(typeof details === "string"
      ? { description: details }
      : details && { action: details }),
  })
}

// 不是成功也不是失败的普通提示，例如旁支已经结束
export function notifyInfo(message: string): void {
  toast.info(message, { duration: 4000 })
}

// 即时操作的短提示；同一条仍显示时不重置计时。
export function notifyTransient(
  id: string,
  message: string,
  kind: "info" | "error",
  action?: { label: string; onClick(): void }
): void {
  if (toast.getToasts().some((item) => item.id === id)) return
  toast[kind](message, { id, duration: 4000, action, position: "bottom-right" })
}

export function dismissNotice(id: string): void {
  if (toast.getToasts().some((item) => item.id === id)) toast.dismiss(id)
}

// 分块已更新时保留一条提示，由用户决定何时刷新。
export function notifyPageUpdated(t: TFunction): void {
  toast.info(
    createElement(
      "button",
      {
        type: "button",
        className: "text-link",
        onClick: () => location.reload(),
      },
      t("common.toast.pageUpdated")
    ),
    { id: "page-updated", duration: Infinity }
  )
}

export function notifyFailure(error: unknown, t: TFunction): void {
  const detail = getRpcErrorDetail(error)
  toast.error(getRpcErrorMessage(error, t), {
    duration: Infinity,
    closeButton: true,
    description: detail
      ? createElement(
          "details",
          null,
          createElement(
            "summary",
            { className: "cursor-pointer" },
            t("common.errors.detail")
          ),
          createElement("p", { className: "wrap-anywhere" }, detail)
        )
      : undefined,
  })
}

// 当前编辑区已关闭时，通过全局反馈显示提交结果。
export function useNotifyIfUnmounted(t: TFunction, successMessage?: string) {
  const mounted = useRef(false)
  useEffect(() => {
    mounted.current = true
    return () => {
      mounted.current = false
    }
  }, [])
  return (error: unknown) => {
    if (mounted.current) return
    if (error !== undefined) notifyFailure(error, t)
    else if (successMessage) notifySuccess(successMessage)
  }
}

// 配置改动接收后的提示：有待用配置时，说明对话空闲后会自动应用
export function notifyDefinitionsUpdated(
  message: string,
  result: SetDefinitionsResult,
  t: TFunction
): void {
  const count = result.pending_conversation_ids.length
  notifySuccess(
    message,
    count > 0 ? t("settings.pendingConversations", { count }) : undefined
  )
}
