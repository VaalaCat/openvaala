import { useTranslation } from "react-i18next"
import { OverflowTooltip } from "@/components/base/overflow-tooltip"
import { OutputBlock } from "@/components/base/output-block"
import { DetailSection } from "@/components/conversation/item-notice"
import { MarkdownView } from "@/components/conversation/markdown-view"
import { ToolCard, ToolMeta } from "@/components/conversation/tool-call-view"
import type { ToolRendererProps } from "@/lib/item-renderers"
import {
  getStringField,
  getToolArgumentPreview,
  parseSkillListResult,
} from "@/lib/tool-arguments"

// list_skills 和 search_skills：显示可用 Skill 的名称、说明和来源。
export function ListSkillsTool(props: ToolRendererProps) {
  // 1. 读取 Skill 列表并显示来源。
  const { t } = useTranslation()
  const skills =
    props.state === "succeeded"
      ? parseSkillListResult(props.result?.content)
      : undefined
  return (
    <ToolCard
      {...props}
      argumentSummary={getToolArgumentPreview(
        props.call.name,
        props.arguments.value
      )}
      resultSummary={
        skills && t("conversation.tool.skill.count", { count: skills.length })
      }
    >
      {skills ? (
        skills.length ? (
          <ul className="min-w-0 divide-y">
            {skills.map((skill) => (
              <li
                key={`${skill.executor ?? ""}:${skill.path ?? skill.name}`}
                className="flex min-w-0 flex-col gap-1 py-2"
              >
                <OverflowTooltip className="truncate text-table">
                  {skill.name}
                </OverflowTooltip>
                {skill.description && (
                  <p className="text-caption wrap-anywhere color-subtle">
                    {skill.description}
                  </p>
                )}
                {(skill.executor || skill.path) && (
                  <OverflowTooltip className="truncate text-code color-muted">
                    {skill.executor ? `@${skill.executor} ` : ""}
                    {skill.path}
                  </OverflowTooltip>
                )}
              </li>
            ))}
          </ul>
        ) : (
          false
        )
      ) : undefined}
    </ToolCard>
  )
}

// get_skill：主文档按 Markdown 展示，附带文件按原文展示。
export function GetSkillTool(props: ToolRendererProps) {
  // 1. 根据所读文件选择 Markdown 或纯文本。
  const { t } = useTranslation()
  const {
    call,
    result,
    viewKey,
    arguments: { value },
  } = props
  const file = getStringField(value, "file")
  const content = result?.content
  const text = typeof content === "string" ? content : undefined
  return (
    <ToolCard
      {...props}
      argumentSummary={getToolArgumentPreview(call.name, value)}
    >
      {text !== undefined ? (
        <DetailSection label={t("conversation.tool.result")}>
          {!text ? (
            <ToolMeta items={[t("conversation.tool.readFile.empty")]} />
          ) : !result?.error && (!file || /\.md$/i.test(file)) ? (
            <MarkdownView text={text} />
          ) : (
            <OutputBlock copyValue={text} viewStateKey={viewKey + ":skill"}>
              <pre className="code-padding text-code-reading whitespace-pre">
                {text}
              </pre>
            </OutputBlock>
          )}
        </DetailSection>
      ) : undefined}
    </ToolCard>
  )
}
