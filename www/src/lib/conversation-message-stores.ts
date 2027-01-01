import { computed, type ReadableAtom } from "nanostores"
import {
  useCallback,
  useLayoutEffect,
  useRef,
  useSyncExternalStore,
} from "react"
import type { ConversationSync } from "./api/conversation-sync"
import {
  $processAggregation,
  defaultProcessAggregation,
} from "./conversation-display"
import { getMessageRows, type MessageRow } from "./item-renderers"

// ConversationMessageStores 是一个 Sync 的消息展示行：阅读区和右栏调试页签共用
export interface ConversationMessageStores {
  $messageRows: ReadableAtom<MessageRow[]>
  // 对话里是否已有 Item？还没保存的新对话没有；流式增量不触发订阅它的组件重绘
  $hasItems: ReadableAtom<boolean>
}

const emptyMessageRows: MessageRow[] = []
const messageStores = new WeakMap<ConversationSync, ConversationMessageStores>()

// 隐藏的阅读区保留上次显示的行和滚动位置，切回时一次读最新数据。
export function useVisibleConversationStore<T>(
  store: ReadableAtom<T>,
  visible: boolean
): T {
  const displayed = useRef<{ store: ReadableAtom<T>; value: T }>(undefined)
  const subscribe = useCallback(
    (notify: () => void) => (visible ? store.listen(notify) : () => {}),
    [store, visible]
  )
  const getSnapshot = useCallback(
    () =>
      !visible && displayed.current?.store === store
        ? displayed.current.value
        : store.get(),
    [store, visible]
  )
  const value = useSyncExternalStore(subscribe, getSnapshot, getSnapshot)
  useLayoutEffect(() => {
    displayed.current = { store, value }
  }, [store, value])
  return value
}

// 返回 Sync 的消息展示行；对话标签页和右栏拿到的是同一份，历史页接缝和行引用只算一次
export function getConversationMessageStores(
  sync: ConversationSync
): ConversationMessageStores {
  // 1. 已经建过的直接复用。
  const existing = messageStores.get(sync)
  if (existing) return existing
  // 2. 从唯一消息源派生展示行，保留前一次行引用和历史页接缝。
  let firstKey: string | undefined
  let previous = {
    rows: emptyMessageRows,
    pageSeams: new Set<string>(),
    aggregation: defaultProcessAggregation,
  }
  const $messageRows = computed(
    [sync.$items, $processAggregation],
    (items, aggregation) => {
      let pageSeams = previous.pageSeams
      if (firstKey !== items[0]?.key) {
        if (firstKey && items.some((view) => view.key === firstKey))
          pageSeams = new Set([...pageSeams, firstKey])
        firstKey = items[0]?.key
      }
      const rows = getMessageRows(items, pageSeams, previous, aggregation)
      previous = { rows, pageSeams, aggregation }
      return rows
    }
  )
  const $hasItems = computed(sync.$items, (items) => items.length > 0)
  const stores = { $messageRows, $hasItems }
  messageStores.set(sync, stores)
  return stores
}
