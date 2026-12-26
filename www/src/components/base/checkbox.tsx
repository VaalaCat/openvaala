import type { ComponentProps } from "react"
import { Checkbox as CheckboxPrimitive } from "@base-ui/react/checkbox"
import { CheckIcon, MinusIcon } from "lucide-react"
import { Checkbox as CheckboxRoot } from "@/components/ui/checkbox"
import { cn } from "@/lib/utils"

// 勾选框使用同一个指示器呈现选中和半选状态。
export function Checkbox({
  className,
  ...props
}: Omit<ComponentProps<typeof CheckboxRoot>, "render">) {
  return (
    <CheckboxRoot
      {...props}
      className={cn(
        "data-indeterminate:border-primary data-indeterminate:bg-primary data-indeterminate:text-primary-foreground dark:data-indeterminate:bg-primary",
        className
      )}
      render={(rootProps) => (
        <span {...rootProps}>
          <CheckboxPrimitive.Indicator
            data-slot="checkbox-indicator"
            className="grid place-content-center text-current transition-none [&>svg]:size-icon-secondary"
            render={(indicatorProps, state) => (
              <span {...indicatorProps}>
                {state.indeterminate ? <MinusIcon /> : <CheckIcon />}
              </span>
            )}
          />
        </span>
      )}
    />
  )
}
