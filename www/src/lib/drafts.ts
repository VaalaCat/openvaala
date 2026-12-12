import { map } from "nanostores"
import type {
  Content,
  ConversationID,
  ExecutorSettings,
  ExternalOptionSelection,
  InputID,
  ModelSelection,
  TurnID,
} from "./api/protocol.gen"
import { attachmentStatus } from "./attachments"
import { createTimeOrderedUUID } from "./utils"
import type { WorkLocationEdits } from "./work-location"

// 每个服务器的普通新对话使用空 ID。
export const newConversationDraftID: ConversationID = ""
export type ConversationDraft = {
  content: Content[]
  inputID?: InputID
  model?: ModelSelection
  externalOptions?: ExternalOptionSelection[]
  workLocation?: WorkLocationEdits
  workLocationPreset?: ExecutorSettings
}
const emptyDraft: ConversationDraft = { content: [] }

// 每个对话未发送的完整内容；切换对话保留，刷新后清空。
export const $drafts = map<Record<string, ConversationDraft>>({})

// Fork 草稿以来源对话和截取轮区分，普通新对话仍用空 ID。
export function getNewConversationDraftID(
  forkFrom: ConversationID | null,
  forkBefore: TurnID | null
): ConversationID {
  return forkFrom
    ? JSON.stringify([forkFrom, forkBefore])
    : newConversationDraftID
}

// 返回服务器和对话共同组成的草稿身份。
export function getDraftKey(
  serverID: string,
  conversationID: ConversationID
): string {
  // 1. 空对话 ID 只对应这一服务器的新对话草稿。
  return JSON.stringify([serverID, conversationID])
}

// 更新对话草稿的指定字段；编辑内容后清除旧的输入编号。
export function setDraft(
  serverID: string,
  conversationID: ConversationID,
  draft: Partial<ConversationDraft>
): void {
  // 1. 只编辑设置时保留编号；迁移整份草稿可以指定编号。
  const previousDraft = getDraft(serverID, conversationID)
  const replacement = { ...previousDraft, ...draft }
  if (
    draft.content &&
    draft.content !== previousDraft.content &&
    !("inputID" in draft)
  )
    delete replacement.inputID
  $drafts.setKey(getDraftKey(serverID, conversationID), replacement)
}

// 清除这一份草稿。
export function clearDraft(
  serverID: string,
  conversationID: ConversationID
): void {
  $drafts.setKey(getDraftKey(serverID, conversationID), undefined)
}

// 转移整份草稿，并记下正在读取的内容之后写入的草稿身份。
export function moveDraft(
  serverID: string,
  draftID: ConversationID,
  targetID: ConversationID,
  edits: Omit<ConversationDraft, "content">
): void {
  const draft = getDraft(serverID, draftID)
  for (const item of draft.content) {
    const attachment = attachmentStatus.get(item)
    if (attachment?.loading) attachment.draftID = targetID
  }
  setDraft(serverID, targetID, { ...draft, ...edits })
  clearDraft(serverID, draftID)
}

// 读取对话草稿。
export function getDraft(
  serverID: string,
  conversationID: ConversationID
): ConversationDraft {
  // 1. 没有草稿时返回空内容。
  return $drafts.get()[getDraftKey(serverID, conversationID)] ?? emptyDraft
}

// 第一次发送给草稿分配输入编号，重发未修改的草稿时沿用。
export function getDraftInputID(
  serverID: string,
  draftID: ConversationID
): InputID {
  // 1. 只给尚未分配编号的草稿生成 UUID。
  const draft = getDraft(serverID, draftID)
  if (draft.inputID) return draft.inputID
  const inputID = createTimeOrderedUUID()
  setDraft(serverID, draftID, { inputID })
  return inputID
}

// 这段内容是可编辑的普通正文吗？
export function isDraftText(content: Content): boolean {
  // 1. 附带材料不属于普通正文。
  return content.kind === "text" && !content.text?.is_context
}

// 按内容顺序连接普通正文。
export function getDraftText(content: Content[]): string {
  // 1. 仅连接普通文本，不插入分隔符或修改空白。
  return content
    .filter(isDraftText)
    .map((each) => each.text?.text ?? "")
    .join("")
}

// 编辑正文时合并普通文本，保留其他内容的顺序。
export function replaceDraftText(content: Content[], text: string): Content[] {
  // 1. 新正文放在原第一段普通文本处，没有普通文本时放开头。
  const first = content.findIndex(isDraftText)
  const remaining = content.filter((each) => !isDraftText(each))
  if (!text) return remaining
  const position =
    first < 0
      ? 0
      : content.slice(0, first).filter((each) => !isDraftText(each)).length
  return [
    ...remaining.slice(0, position),
    { kind: "text", text: { text } },
    ...remaining.slice(position),
  ]
}

// 发送结束后，移除已发送正文，保留期间追加或重写的文字。
export function removeSentText(draft: string, sentText: string): string {
  // 1. 未改就清空，追加则只保留后面的内容，重写则保留原样。
  if (draft === sentText) return ""
  if (!sentText.trim() || !draft.startsWith(sentText)) return draft
  return draft.slice(sentText.length).trimStart()
}

// 发送成功后移除本次内容，保留新正文、图片和材料。
export function removeSentContent(
  draft: ConversationDraft,
  sent: Content[]
): ConversationDraft {
  // 1. 按原内容引用移除已发图片和材料，保留后来加入的内容。
  const sentOther = sent.filter((each) => !isDraftText(each))
  const content = draft.content.filter((each) => {
    if (isDraftText(each)) return true
    const index = sentOther.indexOf(each)
    if (index < 0) return true
    sentOther.splice(index, 1)
    return false
  })
  // 2. 普通正文沿追加规则清除，仅发生变化时合并文本。
  const text = getDraftText(content)
  const remainingText = removeSentText(text, getDraftText(sent))
  return {
    content:
      text === remainingText
        ? content
        : replaceDraftText(content, remainingText),
  }
}
