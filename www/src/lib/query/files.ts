import { queryOptions } from "@tanstack/react-query"
import type { FileLocation, GitFileChange } from "../api/protocol.gen"
import type { ServerConnection } from "../api/server-connection"

export function sessionFilesKey(
  serverID: string,
  location: Pick<FileLocation, "conversation_id" | "session_id">
) {
  return [
    serverID,
    "files",
    location.conversation_id,
    location.session_id,
  ] as const
}
function fileQueryKey(serverID: string, location: FileLocation) {
  return [
    ...sessionFilesKey(serverID, location),
    location.executor_id ?? "",
  ] as const
}

// 消息缩略图和大图预览共同读取来源会话的磁盘文件。
export function fileImageOptions(
  connection: ServerConnection,
  location: FileLocation
) {
  return queryOptions({
    queryKey: [
      ...fileQueryKey(connection.getServerID(), location),
      "image",
      location.path,
    ],
    queryFn: () => connection.call("file/read", { location }),
    staleTime: 60_000,
    retry: false,
    retryOnMount: false,
  })
}

export function directoryOptions(
  connection: ServerConnection,
  location: FileLocation
) {
  return queryOptions({
    queryKey: [
      ...fileQueryKey(connection.getServerID(), location),
      "directory",
      location.path,
    ],
    queryFn: () => connection.call("file/list", { location }),
    staleTime: 0,
    refetchOnMount: "always",
  })
}
export function gitStatusOptions(
  connection: ServerConnection,
  location: FileLocation
) {
  return queryOptions({
    queryKey: [...fileQueryKey(connection.getServerID(), location), "changes"],
    queryFn: () => connection.call("git/status", { location }),
    enabled: !!location.session_id,
    staleTime: 0,
    refetchOnMount: "always",
  })
}
export function diffOptions(
  connection: ServerConnection,
  location: FileLocation,
  change: GitFileChange
) {
  return queryOptions({
    queryKey: [
      ...fileQueryKey(connection.getServerID(), location),
      "diff",
      change,
    ],
    queryFn: () =>
      Promise.all([
        change.kind === "added" || change.kind === "untracked"
          ? null
          : connection.call("file/read", {
              location: { ...location, path: change.old_path ?? location.path },
              ref: "HEAD",
            }),
        change.kind === "deleted"
          ? null
          : connection.call("file/read", { location }),
      ]),
    staleTime: 0,
    refetchOnMount: "always",
  })
}
