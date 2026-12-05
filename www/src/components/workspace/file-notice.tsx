import type { ReactNode } from "react"
import { useTranslation } from "react-i18next"
import { Button } from "@/components/ui/button"
import { getRpcErrorDetail, getRpcErrorMessage } from "@/lib/rpc-error"

// 文件树、编辑器和差异页里的提示、错误详情及重试操作。
export function FileNotice({
  children,
  error,
  onRetry,
  warning,
}: {
  children?: ReactNode
  error?: unknown
  onRetry?: () => void
  warning?: boolean
}) {
  const { t } = useTranslation()
  const detail = getRpcErrorDetail(error)
  return (
    <div className="file-notice text-ui" role={error ? "alert" : undefined}>
      {error ? (
        <>
          <span className="color-destructive">
            {getRpcErrorMessage(error, t)}
          </span>
          {detail && (
            <details>
              <summary>{t("common.errors.detail")}</summary>
              {detail}
            </details>
          )}
        </>
      ) : (
        <div className={warning ? "color-warning" : undefined}>{children}</div>
      )}
      {onRetry && (
        <Button className="self-start" variant="outline" onClick={onRetry}>
          {t("common.actions.retry")}
        </Button>
      )}
    </div>
  )
}
