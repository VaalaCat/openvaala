import { useStore } from "@nanostores/react"
import { notifyFailure } from "@/lib/notify"
import type { ReactElement } from "react"
import { LanguagesIcon } from "lucide-react"
import { useTranslation } from "react-i18next"
import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import {
  $languagePreferencePending,
  setLanguage,
  supportedLanguages,
} from "@/i18n"

// 菜单按钮显示当前语言，读屏读作「语言 + 当前语言」；render 换成调用方的按钮外观，例如左栏菜单按钮
export function LanguageSwitcher({
  render = <Button className="selection-value text-ui" variant="ghost" />,
}: {
  render?: ReactElement
}) {
  const { t, i18n } = useTranslation()
  const pending = useStore($languagePreferencePending)
  const current = supportedLanguages.find(
    ({ value }) => value === i18n.resolvedLanguage
  )
  return (
    <DropdownMenu>
      <DropdownMenuTrigger render={render} disabled={pending}>
        <LanguagesIcon />
        <span className="sr-only">{t("common.language")}</span>
        <span className="truncate">{current?.label}</span>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="start" className="min-w-32">
        <DropdownMenuRadioGroup
          value={i18n.resolvedLanguage}
          onValueChange={(value) =>
            void setLanguage(value).catch((error) => notifyFailure(error, t))
          }
        >
          {supportedLanguages.map(({ value, label }) => (
            <DropdownMenuRadioItem key={value} value={value} closeOnClick>
              {label}
            </DropdownMenuRadioItem>
          ))}
        </DropdownMenuRadioGroup>
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
