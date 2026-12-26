import {
  mutationOptions,
  queryOptions,
  type QueryClient,
} from "@tanstack/react-query"
import { cacheSavedSettings } from "./client"
import type { ServerConnection } from "../api/server-connection"
import type {
  DesktopConfig,
  ExecutorConfig,
  ListDirectoriesParams,
  ListExecutorConfigsResult,
  TestSSHExecutorParams,
} from "../api/protocol.gen"

const executorInvalidationSegments = [
  "executors",
  "executorConfigs",
  "workspaceDirectories",
  "skills",
]

function invalidateExecutors(
  queryClient: QueryClient,
  connection: ServerConnection,
  configSaved = false
): Promise<void[]> {
  return Promise.all(
    executorInvalidationSegments
      .filter((segment) => !configSaved || segment !== "executorConfigs")
      .map((segment) =>
        queryClient.invalidateQueries({
          queryKey: [connection.getServerID(), segment],
        })
      )
  )
}

// 全部 Executor 和它们的默认根目录（运行时列表，含内置 Executor）
export function executorListOptions(connection: ServerConnection) {
  return queryOptions({
    queryKey: [connection.getServerID(), "executors"],
    queryFn: () => connection.call("executor/list", {}),
  })
}

// executors/*.yaml 里的原样 Executor 配置，含 SSH 地址和私钥路径
export function executorConfigListOptions(connection: ServerConnection) {
  return queryOptions({
    queryKey: [connection.getServerID(), "executorConfigs"],
    refetchOnWindowFocus: true,
    queryFn: () => connection.call("executor/config/list", {}),
  })
}

// 安装命令含机器令牌，不写入持久缓存。
export function executorConnectCommandsOptions(
  connection: ServerConnection,
  id: string
) {
  return queryOptions({
    queryKey: [connection.getServerID(), "executorConnectCommands", id],
    queryFn: () =>
      connection.call("executor/getConnectCommands", {
        executor_id: id,
        server_url: connection.entry.url,
      }),
    gcTime: 0,
  })
}

// serve 本机 ~/.ssh/config 里的非通配符 Host 列表（弱依赖，失败时当空处理）
export function sshConfigHostsOptions(connection: ServerConnection) {
  return queryOptions({
    queryKey: [connection.getServerID(), "sshConfigHosts"],
    queryFn: () => connection.call("executor/sshConfigHosts", {}),
    retry: false,
  })
}

// 原子写入 Executor 配置并热重载
export function setExecutorOptions(
  connection: ServerConnection,
  prepare?: (
    config: ExecutorConfig,
    client: QueryClient
  ) => Promise<ExecutorConfig>
) {
  return mutationOptions({
    mutationFn: async (draft: ExecutorConfig, { client }) => {
      const executor = prepare ? await prepare(draft, client) : draft
      const { envd } = executor
      const result = await connection.call("executor/set", {
        executor: envd
          ? { ...executor, envd: { ...envd, machine: undefined } }
          : executor,
      })
      await cacheSavedSettings<ListExecutorConfigsResult>(
        client,
        executorConfigListOptions(connection).queryKey,
        (previous) =>
          previous && {
            ...previous,
            executors: [
              ...previous.executors.filter(({ id }) => id !== executor.id),
              envd
                ? {
                    ...executor,
                    envd: {
                      ...envd,
                      machine:
                        previous.executors.find(({ id }) => id === executor.id)
                          ?.envd?.machine ?? envd.machine,
                    },
                  }
                : executor,
            ].sort((a, b) => a.id.localeCompare(b.id)),
          }
      )
      void invalidateExecutors(client, connection, true)
      return result
    },
  })
}

// 保存内置 local 的桌面配置并热重载。
export function setLocalDesktopOptions(connection: ServerConnection) {
  return mutationOptions({
    mutationFn: (desktop: DesktopConfig | null) =>
      connection.call("executor/setLocalDesktop", { desktop }),
    onSuccess: async (_result, desktop, _onMutateResult, { client }) => {
      await cacheSavedSettings<ListExecutorConfigsResult>(
        client,
        executorConfigListOptions(connection).queryKey,
        (previous) =>
          previous && { ...previous, local_desktop: desktop ?? undefined }
      )
      void invalidateExecutors(client, connection, true)
    },
  })
}

// 删除 Executor 配置并热重载
export function deleteExecutorOptions(connection: ServerConnection) {
  return mutationOptions({
    mutationFn: (executorID: string) =>
      connection.call("executor/delete", { executor_id: executorID }),
    onSuccess: (_result, _variables, _onMutateResult, context) => {
      void invalidateExecutors(context.client, connection)
    },
  })
}

// 测试 SSH 连接与远端工作目录，不写入任何文件
export function testSSHExecutorOptions(connection: ServerConnection) {
  return mutationOptions({
    mutationFn: (params: TestSSHExecutorParams) =>
      connection.call("executor/test", params),
  })
}

// 读取一个 Executor 的直接子目录；失败后由用户显式重试。
export function workspaceDirectoriesOptions(
  connection: ServerConnection,
  params: ListDirectoriesParams
) {
  // 1. 按服务、Executor、目录和相对路径起点缓存同层候选。
  return queryOptions({
    queryKey: [
      connection.getServerID(),
      "workspaceDirectories",
      params.executor_id,
      params.directory,
      params.base_directory,
    ],
    queryFn: () => connection.call("executor/listDirectories", params),
    staleTime: 60_000,
    retry: false,
    retryOnMount: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  })
}

// 将输入拆成待查询的目录和在前端筛选的末段名称。
export function getDirectorySearch(input: string): {
  directory: string
  keyword: string
} {
  // 1. 显式目录直接读取，其余取最后一个分隔符前的路径。
  const path = input.trim()
  if (path === "." || path === ".." || path === "~")
    return { directory: path + "/", keyword: "" }
  const separator = Math.max(path.lastIndexOf("/"), path.lastIndexOf("\\"))
  return {
    directory: separator < 0 ? "." : path.slice(0, separator + 1),
    keyword: path.slice(separator + 1),
  }
}

// 将服务端返回的父目录与所选子目录拼接，保留末尾的补全分隔符。
export function getDirectoryCompletion(
  directory: string,
  name: string
): string {
  // 1. Windows 目录用反斜杠，POSIX 目录用斜杠。
  if (/^[a-z]:/i.test(directory) || directory.includes("\\"))
    return directory.replaceAll("/", "\\").replace(/\\+$/, "") + `\\${name}\\`
  return directory.replace(/\/+$/, "") + `/${name}/`
}
