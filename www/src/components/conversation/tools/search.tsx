import { SummaryParts } from "@/components/base/summary-parts"
import { Fragment } from "react"
import { useTranslation } from "react-i18next"
import { ListEmpty } from "@/components/base/list-empty"
import { OutputBlock } from "@/components/base/output-block"
import { DetailSection } from "@/components/conversation/item-notice"
import {
  ToolCard,
  ToolFilePath,
} from "@/components/conversation/tool-call-view"
import type { ToolRendererProps } from "@/lib/item-renderers"
import {
  getArrayField,
  getBooleanField,
  getNumberField,
  getToolFileLocation,
  getStringArrayField,
  getStringField,
  getToolArgumentPreview,
  normalizeToolName,
} from "@/lib/tool-arguments"

// glob 和 grep：摘要显示搜索条件与命中数，详情显示路径或命中行。
export function FileSearchTool(props: ToolRendererProps) {
  // 1. 读取搜索条件，并按工具渲染命中行。
  const { t } = useTranslation()
  const { call, result, viewKey } = props
  const content = result?.content
  const isGlob = normalizeToolName(call.name) === "glob"
  const resultField = isGlob ? "paths" : "matches"
  const hasResults =
    content != null &&
    typeof content === "object" &&
    Object.hasOwn(content, resultField)
  const lines = isGlob
    ? getStringArrayField(content, "paths").map((path) => ({
        path,
        suffix: "",
      }))
    : getArrayField(content, "matches").map((match) => ({
        path: getStringField(match, "path") ?? "",
        suffix: `:${getNumberField(match, "line")}: ${getStringField(match, "text") ?? ""}`,
      }))

  // 2. 在标题显示命中数与截断提示，展开显示结果。
  const summary = [
    ...getToolArgumentPreview(call.name, props.arguments.value),
    hasResults &&
      t(
        isGlob
          ? "conversation.tool.search.paths"
          : "conversation.tool.search.matches",
        { count: lines.length }
      ),
    getBooleanField(content, "truncated") &&
      t("conversation.tool.search.truncated"),
  ]
  const text = lines.map((line) => line.path + line.suffix).join("\n")
  return (
    <ToolCard {...props} argumentSummary={<SummaryParts parts={summary} />}>
      {hasResults ? (
        <DetailSection label={t("conversation.tool.result")}>
          {lines.length ? (
            <OutputBlock copyValue={text} viewStateKey={viewKey + ":matches"}>
              <pre className="code-padding text-code-reading whitespace-pre">
                {lines.map(({ path, suffix }, i) => (
                  <Fragment key={i}>
                    {i > 0 && "\n"}
                    <ToolFilePath
                      path={path}
                      location={getToolFileLocation(props.fileSource, path)}
                      workspace={props.workspace}
                    />
                    {suffix}
                  </Fragment>
                ))}
              </pre>
            </OutputBlock>
          ) : (
            <ListEmpty title={t("conversation.tool.search.empty")} />
          )}
        </DetailSection>
      ) : undefined}
    </ToolCard>
  )
}
