import { useLayoutEffect } from "react"
import { useLocation, useOutletContext } from "react-router"
import type { PageNavigation } from "@/components/base/page-layout"

// 向 AppLayout 登记页面标题和面包屑父级，顶栏和文档标题跟着显示；PageLayout 和自己排版的整页（对话页）共用。
// onTitleClick 要保持同一个函数，换函数会重新登记
export function usePageNavigation(
  title: string,
  parent?: PageNavigation["parent"],
  parents?: PageNavigation["parents"],
  onTitleClick?: PageNavigation["onTitleClick"],
  subtitle?: string,
  titleSuffix?: string,
  {
    titleStatus,
    compactTopBar,
  }: Pick<PageNavigation, "titleStatus" | "compactTopBar"> = {}
): void {
  const { key } = useLocation()
  const setNavigation = useOutletContext<
    ((navigation: PageNavigation) => void) | null
  >()
  const parentLabel = parent?.label
  const parentPath = parent?.to
  const parentIcon = parent?.icon
  const parentTooltip = parent?.tooltip
  const parentsKey = JSON.stringify(parents)
  useLayoutEffect(() => {
    setNavigation?.({
      locationKey: key,
      title,
      titleSuffix,
      titleStatus,
      compactTopBar,
      subtitle,
      parents: parentsKey ? JSON.parse(parentsKey) : undefined,
      parent: parentLabel
        ? {
            label: parentLabel,
            to: parentPath,
            icon: parentIcon,
            tooltip: parentTooltip,
          }
        : undefined,
      onTitleClick,
    })
  }, [
    key,
    title,
    titleSuffix,
    titleStatus,
    compactTopBar,
    subtitle,
    parentLabel,
    parentPath,
    parentIcon,
    parentTooltip,
    parentsKey,
    onTitleClick,
    setNavigation,
  ])
}
