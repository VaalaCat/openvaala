import { type ComponentProps, type ReactNode, useId } from "react"
import {
  ChevronDownIcon,
  ChevronRightIcon,
  ExternalLinkIcon,
  XIcon,
} from "lucide-react"
import { useTranslation } from "react-i18next"
import { Link, type LinkProps } from "react-router"
import { OverflowTooltip } from "@/components/base/overflow-tooltip"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/base/checkbox"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { Input } from "@/components/ui/input"
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip"
import { Textarea } from "@/components/ui/textarea"
import { Switch } from "@/components/ui/switch"
import { cn } from "@/lib/utils"

type SettingsChoice = {
  value: string | null
  label: string
  disabled?: boolean
}
type SettingsSelection = {
  value: string | null
  choices: SettingsChoice[]
  placeholder?: string
  onValueChange(value: string | null): void
}

type SettingsBooleanControl = {
  checked: boolean
  onCheckedChange(checked: boolean): void
}

type SettingsRowContent = {
  textarea: Omit<ComponentProps<typeof Textarea>, "className">
  input: Omit<ComponentProps<typeof Input>, "className">
  select: SettingsSelection
  switch: SettingsBooleanControl
  check: SettingsBooleanControl & { indeterminate?: boolean }
  open:
    | Pick<LinkProps, "to" | "state">
    | { href: string; target?: "_blank" }
    | { onClick(): void }
  menu: ReactNode
  action: { onClick(): void; danger?: boolean; plain?: boolean }
  body: ReactNode
}

type SettingsRowKind =
  | {
      [Kind in keyof SettingsRowContent]: Pick<SettingsRowContent, Kind> &
        Partial<Record<Exclude<keyof SettingsRowContent, Kind>, never>>
    }[keyof SettingsRowContent]
  | Partial<Record<keyof SettingsRowContent, never>>
  | ({
      open: Pick<LinkProps, "to" | "state">
      switch: SettingsBooleanControl
    } & Partial<
      Record<Exclude<keyof SettingsRowContent, "open" | "switch">, never>
    >)

type SettingsRowProps = SettingsRowKind & {
  title?: string
  description?: string
  wrapDescription?: boolean
  compactDescription?: boolean
  error?: string
  trailing?: ReactNode
  disabled?: boolean
}

// 根据内容选用行内控件；只有输入框会在窄卡片里换行。
export function SettingsRow({
  title,
  description,
  wrapDescription,
  compactDescription,
  error,
  trailing,
  disabled,
  input,
  textarea,
  select,
  switch: toggle,
  check,
  open,
  menu,
  action,
  body,
}: SettingsRowProps) {
  // 1. 关联行名、控件和说明。
  const id = useId()
  const controlID = input?.id ?? textarea?.id ?? id
  const titleID = `${id}-title`
  const hintID = `${id}-hint`
  const hasField = !open && (input || textarea || select || toggle || check)
  const hint = error ?? description
  const hintBelowControl = !!input || (!!error && (hasField || !!textarea))
  const hintPlacement = hint
    ? hintBelowControl
      ? "control"
      : title
        ? "name"
        : undefined
    : undefined
  const accessibility = {
    id: controlID,
    "aria-labelledby": title ? titleID : undefined,
    "aria-describedby": hint ? hintID : undefined,
    "aria-invalid": error ? true : undefined,
    disabled,
  }
  const hintText =
    hint &&
    (open && !error && !wrapDescription ? (
      <OverflowTooltip
        render={
          <span id={hintID} className="settings-row-description truncate" />
        }
      >
        {hint}
      </OverflowTooltip>
    ) : (
      <span
        id={hintID}
        className={
          error
            ? "settings-row-error"
            : cn(
                "settings-row-description",
                compactDescription && "line-clamp-2"
              )
        }
      >
        {hint}
      </span>
    ))
  const name = (title || (!hintBelowControl && hint)) && (
    <span className="settings-row-label">
      {title &&
        (hasField ? (
          <label id={titleID} htmlFor={controlID} className="wrap-anywhere">
            {title}
          </label>
        ) : (
          <OverflowTooltip
            render={
              <span
                id={titleID}
                className={cn(
                  "block truncate",
                  action && !action.danger && !action.plain && "text-link"
                )}
              />
            }
          >
            {title}
          </OverflowTooltip>
        ))}
      {!hintBelowControl && hintText}
    </span>
  )
  const trailingContent =
    typeof trailing === "string" ? (
      <OverflowTooltip render={<span className="min-w-0 truncate" />}>
        {trailing}
      </OverflowTooltip>
    ) : (
      trailing
    )
  const rowEnd = (indicator?: ReactNode) => (
    <span className="settings-row-end">
      {trailingContent}
      {indicator}
    </span>
  )

  // 2. 导航、菜单和操作使用整行作为触发范围。
  if (open && toggle && "to" in open) {
    return (
      <div
        className="settings-row settings-row-split"
        data-hint={hintPlacement}
      >
        <Link className="settings-row-trigger" {...open}>
          {name}
          {trailing != null && rowEnd()}
        </Link>
        <div className="settings-row-split-control">
          <Switch {...toggle} {...accessibility} />
        </div>
      </div>
    )
  }
  if (open && "onClick" in open) {
    return (
      <Button
        type="button"
        variant="ghost"
        className="settings-row settings-row-trigger"
        data-hint={hintPlacement}
        disabled={disabled}
        onClick={open.onClick}
      >
        {name}
        {rowEnd(
          <ChevronRightIcon className="settings-row-chevron" aria-hidden />
        )}
      </Button>
    )
  }
  if (open) {
    const Indicator = "to" in open ? ChevronRightIcon : ExternalLinkIcon
    const indicator = <Indicator className="settings-row-chevron" aria-hidden />
    return "to" in open ? (
      <Link
        className="settings-row settings-row-trigger"
        data-hint={hintPlacement}
        {...open}
      >
        {name}
        {rowEnd(indicator)}
      </Link>
    ) : (
      <a
        className="settings-row settings-row-trigger"
        data-hint={hintPlacement}
        {...open}
        rel={open.target ? "noreferrer" : undefined}
      >
        {name}
        {rowEnd(indicator)}
      </a>
    )
  }
  if (menu) {
    return (
      <DropdownMenu>
        <DropdownMenuTrigger
          disabled={disabled}
          render={
            <Button
              variant="ghost"
              className="settings-row settings-row-trigger"
              data-hint={hintPlacement}
            />
          }
        >
          {name}
          {rowEnd(
            <ChevronDownIcon className="settings-row-chevron" aria-hidden />
          )}
        </DropdownMenuTrigger>
        <DropdownMenuContent
          align="end"
          className="w-max max-w-(--available-width)"
        >
          <DropdownMenuGroup>{menu}</DropdownMenuGroup>
        </DropdownMenuContent>
      </DropdownMenu>
    )
  }
  if (action) {
    return (
      <Button
        type="button"
        variant="ghost"
        className="settings-row settings-row-trigger"
        data-hint={hintPlacement}
        data-danger={action.danger || undefined}
        disabled={disabled}
        onClick={action.onClick}
      >
        {name}
        {trailing != null && rowEnd()}
      </Button>
    )
  }

  // 3. 输入、选择和布尔控件在行尾，整行内容独占一行。
  if (textarea)
    return (
      <div className="settings-row" data-textarea="" data-hint={hintPlacement}>
        {name}
        <Textarea
          {...textarea}
          {...accessibility}
          className="settings-row-textarea"
        />
        {hintBelowControl && hintText}
      </div>
    )
  const control = input ? (
    <Input
      {...input}
      {...accessibility}
      placeholder={
        input.placeholder ?? (!title ? input["aria-label"] : undefined)
      }
      className="settings-row-input"
    />
  ) : select ? (
    <Select
      items={select.choices}
      value={select.value}
      onValueChange={select.onValueChange}
      disabled={disabled}
    >
      <SelectTrigger {...accessibility} className="settings-row-select">
        <SelectValue placeholder={select.placeholder}>
          {(value: string | null) => {
            const label =
              select.choices.find((choice) => choice.value === value)?.label ??
              select.placeholder
            return (
              label && (
                <OverflowTooltip
                  render={<span className="block min-w-0 truncate" />}
                >
                  {label}
                </OverflowTooltip>
              )
            )
          }}
        </SelectValue>
      </SelectTrigger>
      <SelectContent
        align="end"
        alignItemWithTrigger={false}
        className="w-max max-w-(--available-width)"
      >
        <SelectGroup>
          {select.choices.map(({ value, label, disabled }) => (
            <SelectItem key={value ?? ""} value={value} disabled={disabled}>
              <span className="min-w-0 truncate">{label}</span>
            </SelectItem>
          ))}
        </SelectGroup>
      </SelectContent>
    </Select>
  ) : toggle ? (
    <Switch {...toggle} {...accessibility} />
  ) : check ? (
    <Checkbox {...check} {...accessibility} />
  ) : null
  return (
    <div
      className="settings-row"
      data-hint={hintPlacement}
      data-compact-description={compactDescription || undefined}
      data-input={input ? (title ? "named" : "unnamed") : undefined}
      onClick={
        input && !disabled
          ? (event) => {
              const row = event.currentTarget
              const hit = event.target
              if (
                !(hit instanceof Element) ||
                hit.closest("input, label, button, a")
              )
                return
              if (
                getComputedStyle(row)
                  .getPropertyValue("--settings-focus-row")
                  .trim() === "1"
              ) {
                row.querySelector("input")?.focus()
              }
            }
          : undefined
      }
      data-body={body != null ? "" : undefined}
    >
      {(name || control || trailing != null) && (
        <div className="settings-row-main">
          {name}
          {(control || trailing != null) && (
            <div className="settings-row-controls">
              <div className="settings-row-end">
                {!input && trailingContent}
                {control}
                {input && trailingContent}
              </div>
              {hintBelowControl && hintText}
            </div>
          )}
        </div>
      )}
      {body}
    </div>
  )
}

// 添加按钮与同一行的输入或选择控件配对。
export function SettingsAddButton({
  disabled,
  onClick,
}: {
  disabled?: boolean
  onClick(): void
}) {
  const { t } = useTranslation()
  return (
    <SettingsTextButton disabled={disabled} onClick={onClick}>
      {t("settings.addItem")}
    </SettingsTextButton>
  )
}

// 文本留在行尾线内，按钮底色可以延伸到方块边距。
export function SettingsTextButton({
  children,
  disabled,
  onClick,
}: {
  children: ReactNode
  disabled?: boolean
  onClick(): void
}) {
  return (
    <Button
      type="button"
      variant="ghost"
      className="settings-row-text-button text-ui"
      disabled={disabled}
      onClick={onClick}
    >
      {children}
    </Button>
  )
}

// 行尾的移除按钮使用与选择箭头相同的图标中心线。
export function SettingsRemoveButton({
  label,
  onClick,
}: {
  label: string
  onClick(): void
}) {
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            className="settings-row-remove-button color-subtle"
            aria-label={label}
            onClick={onClick}
          />
        }
      >
        <XIcon className="size-icon-secondary" />
      </TooltipTrigger>
      <TooltipContent className="text-caption">{label}</TooltipContent>
    </Tooltip>
  )
}
