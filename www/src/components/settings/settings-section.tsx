import { useId, type ReactNode } from "react"

// 将组名、设置卡片和组说明放在同一条左线上。
export function SettingsSection({
  id: sectionID,
  title,
  footer,
  children,
}: {
  id?: string
  title?: ReactNode
  footer?: ReactNode
  children: ReactNode
}) {
  const id = useId()
  return (
    <section
      id={sectionID}
      className="settings-section"
      aria-labelledby={title ? id : undefined}
    >
      {title && (
        <h2 id={id} className="settings-section-title">
          {title}
        </h2>
      )}
      <div className="settings-section-card">{children}</div>
      {footer && <div className="settings-section-footer">{footer}</div>}
    </section>
  )
}
