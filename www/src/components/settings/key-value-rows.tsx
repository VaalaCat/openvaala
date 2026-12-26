import { Input } from "@/components/ui/input"
import {
  SettingsRemoveButton,
  SettingsRow,
} from "@/components/settings/settings-row"

type KeyValue = { name: string; value: string }

// 绘制可增删的键值字段。
export function KeyValueRows({
  rows,
  onChange,
  nameLabel,
  valueLabel,
  addLabel,
  removeLabel,
}: {
  rows: KeyValue[]
  onChange(rows: KeyValue[]): void
  nameLabel: string
  valueLabel: string
  addLabel: string
  removeLabel: string
}) {
  return (
    <>
      {rows.map((row, index) => {
        const change = (patch: Partial<KeyValue>) =>
          onChange(
            rows.map((item, i) => (i === index ? { ...item, ...patch } : item))
          )
        return (
          <div className="settings-row settings-key-value-row" key={index}>
            <Input
              className="settings-row-input"
              value={row.name}
              autoComplete="off"
              spellCheck={false}
              placeholder={nameLabel}
              aria-label={nameLabel}
              onChange={(e) => change({ name: e.target.value })}
            />
            <Input
              className="settings-row-input"
              value={row.value}
              placeholder={valueLabel}
              aria-label={valueLabel}
              onChange={(e) => change({ value: e.target.value })}
            />
            <SettingsRemoveButton
              label={removeLabel}
              onClick={() => onChange(rows.filter((_, i) => i !== index))}
            />
          </div>
        )
      })}
      <SettingsRow
        title={addLabel}
        action={{ onClick: () => onChange([...rows, { name: "", value: "" }]) }}
      />
    </>
  )
}
