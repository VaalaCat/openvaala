import { useQueryClient } from "@tanstack/react-query"
import {
  useServerConnection,
  useSharedConversationWorkspaces,
} from "@/components/server-connection-provider"
import {
  createConversationWorkspaces,
  type ConversationWorkspaces,
} from "@/lib/workspace/conversation-workspaces"

// 当前 serve 的对话工作区；第一次使用时从 localStorage 读回保存的布局
export function useConversationWorkspaces(): ConversationWorkspaces {
  const connection = useServerConnection()
  const queryClient = useQueryClient()
  const serverID = connection.getServerID()
  return useSharedConversationWorkspaces(serverID, (runningTerminals) =>
    createConversationWorkspaces(
      serverID,
      connection,
      queryClient,
      runningTerminals
    )
  )
}
