import {
  conversationOptions,
  recentConversationsOptions,
} from "@/lib/query/conversation"
import {
  executorListOptions,
  getDirectorySearch,
  workspaceDirectoriesOptions,
} from "@/lib/query/executor"
import { useState } from "react"
import { useMutation, useQuery } from "@tanstack/react-query"
import { useTranslation } from "react-i18next"
import type { TFunction } from "i18next"
import {
  getRpcErrorDetail,
  getRpcErrorMessage,
  shouldShowLoadError,
} from "@/lib/rpc-error"
import { useServerConnection } from "@/components/server-connection-provider"
import type { ExecutorDetails, ExecutorSettings } from "@/lib/api/protocol.gen"
import { notifyFailure } from "@/lib/notify"
import {
  getWorkspaceActionExecutors,
  getImplicitWorkspaceExecutor,
  getRecentDirectories,
  recentDirectoryLimit,
  type WorkLocationEdits,
} from "@/lib/work-location"

// WorkLocation 是正在编辑的工作位置：用哪个 Executor、在它的哪个目录；新对话页和对话设置共用
export interface WorkLocation {
  // 用户选过的 Executor；没选时为空
  chosenExecutorID?: string
  // 实际使用的 Executor：选过的，否则是已保存设置的默认，再否则是列表里第一个可用且不是 memory 的
  executorID?: string
  executor?: ExecutorDetails
  // 输入框里的目录文字；没改过时是已保存设置里这个 Executor 的目录
  directory: string
  // 已保存的目录是相对路径补全和校验共用的起点。
  baseDirectory?: string
  // 输入框文字已经是解析好的绝对路径时为这个路径
  resolvedDirectory?: string
  // 最近一次解析失败的错误
  directoryError: unknown
  isResolvingDirectory: boolean
  // 输入框里的目录是用户自己输入的吗？预填值、已保存值和点选「最近用过」填入的值都不算；点选子目录往下走算
  isDirectoryTyped: boolean
  chooseExecutor(executorID: string): void
  setDirectory(directory: string): void
  // 点选一个已经解析好的绝对路径：填入输入框并记为已解析，发送时不再解析
  chooseDirectory(directory: string): void
  // 解析输入框里的目录并换成绝对路径；留空时为空（用 Executor 的默认根目录），失败时抛错
  resolveDirectory(): Promise<string | undefined>
}

// 编辑工作位置：每个 Executor 各自记目录文字，已保存的目录视为已解析；
// 解析用 executor/resolveDirectory，以这个 Executor 已保存的目录为相对路径的起点
export function useWorkLocation(
  executors: ExecutorDetails[],
  saved?: ExecutorSettings,
  draft?: {
    edits?: WorkLocationEdits
    setEdits(update: (previous: WorkLocationEdits) => WorkLocationEdits): void
  }
): WorkLocation {
  const connection = useServerConnection()
  const [localEdits, setLocalEdits] = useState<WorkLocationEdits>({})
  const {
    chosenExecutorID,
    editedDirectories,
    resolvedDirectories,
    isDirectoryTyped,
  } = draft ? (draft.edits ?? {}) : localEdits
  const setEdits = draft?.setEdits ?? setLocalEdits
  const resolve = useMutation({
    mutationFn: (variables: { executorID: string; directory: string }) =>
      connection.call("executor/resolveDirectory", {
        executor_id: variables.executorID,
        directory: variables.directory,
        base_directory: saved?.workspace_directories?.[variables.executorID],
      }),
  })
  const executorID = chosenExecutorID ?? getDefaultExecutorID(saved, executors)
  const executor = executors.find((each) => each.id === executorID)
  const savedDirectory = executorID
    ? saved?.workspace_directories?.[executorID]
    : undefined
  const directory = executorID
    ? (editedDirectories?.[executorID] ?? savedDirectory ?? "")
    : ""
  const knownDirectory = executorID
    ? (resolvedDirectories?.[executorID] ?? savedDirectory)
    : undefined
  const resolvedDirectory =
    directory.trim() && knownDirectory === directory.trim()
      ? knownDirectory
      : undefined

  async function resolveDirectory(): Promise<string | undefined> {
    const input = directory.trim()
    if (!input || !executorID) return undefined
    if (resolvedDirectory) return resolvedDirectory
    const result = await resolve.mutateAsync({ executorID, directory: input })
    const resolved = result.workspace_directory
    setEdits((previous) => ({
      ...previous,
      editedDirectories: {
        ...previous.editedDirectories,
        [executorID]: resolved,
      },
      resolvedDirectories: {
        ...previous.resolvedDirectories,
        [executorID]: resolved,
      },
    }))
    return resolved
  }

  return {
    chosenExecutorID,
    executorID,
    executor,
    directory,
    baseDirectory: savedDirectory,
    resolvedDirectory,
    directoryError: resolve.error,
    isResolvingDirectory: resolve.isPending,
    isDirectoryTyped: !!isDirectoryTyped,
    chooseExecutor(next) {
      setEdits((previous) => ({
        ...previous,
        chosenExecutorID: next,
        isDirectoryTyped: false,
      }))
      resolve.reset()
    },
    setDirectory(next) {
      if (!executorID) return
      setEdits((previous) => ({
        ...previous,
        editedDirectories: {
          ...previous.editedDirectories,
          [executorID]: next,
        },
        isDirectoryTyped: true,
      }))
      resolve.reset()
    },
    chooseDirectory(next) {
      if (!executorID) return
      setEdits((previous) => ({
        ...previous,
        editedDirectories: {
          ...previous.editedDirectories,
          [executorID]: next,
        },
        resolvedDirectories: {
          ...previous.resolvedDirectories,
          [executorID]: next,
        },
        isDirectoryTyped: false,
      }))
      resolve.reset()
    },
    resolveDirectory,
  }
}

// 这个 Executor 在设置下可用吗？可用列表为空时全部可用
export function isExecutorAvailable(
  settings: ExecutorSettings | undefined,
  executorID: string
): boolean {
  const executorIDs = settings?.executor_ids
  return !executorIDs?.length || executorIDs.includes(executorID)
}

export function getDefaultExecutorID(
  settings?: ExecutorSettings,
  executors?: ExecutorDetails[]
) {
  return (
    settings?.default_executor_id ||
    executors?.find(
      (e) => e.kind !== "memory" && isExecutorAvailable(settings, e.id)
    )?.id
  )
}

// 顶栏和输入区优先使用当前会话绑定的机器，再取对话的默认执行器。
export function getSessionExecutorID(
  boundID: string | undefined,
  settings: ExecutorSettings | undefined,
  executors: ExecutorDetails[] | undefined
) {
  // 1. 对话配置尚未加载时只使用已知绑定。
  return boundID || (settings && getDefaultExecutorID(settings, executors))
}

// 文件标签和右栏按来源对话读取工作位置，不跟随最新获得焦点的标签。
export function useFileDefaultExecutor(conversationID: string) {
  const connection = useServerConnection()
  const conversation = useQuery(conversationOptions(connection, conversationID))
  const executors = useQuery(executorListOptions(connection))
  return (
    conversation.data &&
    getDefaultExecutorID(
      conversation.data.conversation.executor_settings,
      executors.data?.executors
    )
  )
}

// 共用桌面菜单与手机抽屉的入口选择和首次读取失败的重试。
export function useWorkspaceActionExecutors(conversationID: string) {
  const { t } = useTranslation()
  const connection = useServerConnection()
  const conversation = useQuery(conversationOptions(connection, conversationID))
  const executorList = useQuery(executorListOptions(connection))
  const failed =
    !executorList.data && executorList.isError
      ? executorList
      : !conversation.data && conversation.isError
        ? conversation
        : undefined
  const settings = conversation.data?.conversation.executor_settings
  const executors = executorList.data?.executors
  const defaultExecutorID =
    settings && getDefaultExecutorID(settings, executors)
  const choices =
    executors &&
    getWorkspaceActionExecutors(
      settings ?? {},
      executors,
      defaultExecutorID ?? null
    )
  return {
    executors: settings ? choices : undefined,
    implicitTerminalExecutorID:
      settings && choices
        ? getImplicitWorkspaceExecutor(settings, choices.terminal)
        : undefined,
    desktop: choices?.desktop ?? [],
    defaultExecutorID,
    retry:
      failed &&
      (() => {
        notifyFailure(failed.error, t)
        void failed.refetch({ cancelRefetch: false })
      }),
  }
}

// 目录下拉里最近用过的一项，值是绝对路径
interface RecentDirectoryChoice {
  kind: "recent"
  directory: string
}

// 目录下拉里当前层的一个子目录，值是目录名
interface SubdirectoryChoice {
  kind: "subdirectory"
  name: string
}

export type DirectoryChoice = RecentDirectoryChoice | SubdirectoryChoice

// 目录列表与最近用过共用按 Executor 和父目录区分的查询。
export function useWorkDirectoryChoices(
  location: WorkLocation,
  open: boolean,
  browseResolved = false
) {
  const connection = useServerConnection()
  const { directory, keyword } =
    browseResolved && location.resolvedDirectory
      ? { directory: location.resolvedDirectory, keyword: "" }
      : getDirectorySearch(location.directory)
  const directories = useQuery({
    ...workspaceDirectoriesOptions(connection, {
      executor_id: location.executorID!,
      directory,
      base_directory: location.baseDirectory,
    }),
    enabled: (query) =>
      open &&
      (query.state.status !== "error" ||
        !shouldShowLoadError(query.state.error)),
  })
  const subdirectoryChoices = (directories.data?.directories ?? [])
    .filter((name) => name.startsWith(keyword))
    .map((name): SubdirectoryChoice => ({ kind: "subdirectory", name }))
  // 2. 最近对话读不到时不显示「最近用过」；用户打过字后才按输入前缀过滤，预填值和点选的值显示全部。
  const recentConversations = useQuery(recentConversationsOptions(connection))
  const recentChoices = getRecentDirectories(
    (recentConversations.data?.conversations ?? []).map(
      (entry) => entry.conversation
    ),
    location.executorID!,
    recentDirectoryLimit
  )
    .filter(
      (recentDirectory) =>
        !location.isDirectoryTyped ||
        recentDirectory.startsWith(location.directory.trim())
    )
    .map((recentDirectory): RecentDirectoryChoice => ({
      kind: "recent",
      directory: recentDirectory,
    }))

  return { directories, recentChoices, subdirectoryChoices }
}

// 将目录解析失败的原因显示在输入行下方。
export function getWorkDirectoryError(error: unknown, t: TFunction) {
  if (!error) return undefined
  const detail = getRpcErrorDetail(error)
  return detail
    ? t("workLocation.directoryInvalid", { detail })
    : getRpcErrorMessage(error, t)
}
