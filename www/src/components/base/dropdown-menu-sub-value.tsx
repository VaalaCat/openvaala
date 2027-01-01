import { DropdownMenuSubTrigger } from "@/components/ui/dropdown-menu"

export function DropdownMenuSubValue({
  title,
  value,
  disabled,
}: {
  title: string
  value?: string
  disabled?: boolean
}) {
  return (
    <DropdownMenuSubTrigger disabled={disabled} className="[&>svg]:ml-0">
      <span className="flex-1">{title}</span>
      <span className="ms-auto shrink-0 color-subtle tabular-nums">
        {value}
      </span>
    </DropdownMenuSubTrigger>
  )
}
