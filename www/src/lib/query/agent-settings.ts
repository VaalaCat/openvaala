import {
  mutationOptions,
  queryOptions,
  type QueryClient,
} from "@tanstack/react-query"
import type { AgentConfig } from "../api/protocol.gen"
import { cacheSavedSettings } from "./client"
import type { ServerConnection } from "../api/server-connection"

export function agentCatalogOptions(connection: ServerConnection) {
  return queryOptions({
    queryKey: [connection.getServerID(), "agentCatalog"],
    queryFn: () => connection.call("agent/list", {}),
  })
}

export function agentPresetCatalogOptions(connection: ServerConnection) {
  return queryOptions({
    queryKey: [connection.getServerID(), "agentPresets"],
    queryFn: () => connection.call("catalog/agents/list", {}),
  })
}

export function getAgentPresetName(name: string, existingNames: string[]) {
  let available = name
  for (let suffix = 2; existingNames.includes(available); suffix++) {
    available = `${name}-${suffix}`
  }
  return available
}

export function agentDefinitionOptions(
  connection: ServerConnection,
  name: string
) {
  return queryOptions({
    queryKey: [connection.getServerID(), "agentDefinitions", name],
    refetchOnWindowFocus: true,
    queryFn: () => connection.call("agent/get", { name }),
  })
}

function invalidateAgents(
  client: QueryClient,
  connection: ServerConnection,
  definitionSaved = false
) {
  for (const segment of [
    "agentCatalog",
    ...(definitionSaved ? [] : ["agentDefinitions"]),
    "models",
    "agentOptions",
  ]) {
    void client.invalidateQueries({
      queryKey: [connection.getServerID(), segment],
    })
  }
}

export function setAgentOptions(
  connection: ServerConnection,
  prepare: (
    definition: AgentConfig,
    client: QueryClient
  ) => Promise<AgentConfig>
) {
  return mutationOptions({
    mutationFn: async (draft: AgentConfig, { client }) => {
      const definition = await prepare(draft, client)
      const result = await connection.call("agent/set", { definition })
      await cacheSavedSettings<AgentConfig>(
        client,
        agentDefinitionOptions(connection, definition.name).queryKey,
        () => definition
      )
      invalidateAgents(client, connection, true)
      return result
    },
  })
}

export function deleteAgentOptions(connection: ServerConnection) {
  return mutationOptions({
    mutationFn: (name: string) => connection.call("agent/delete", { name }),
    onSuccess: (_result, _name, _mutation, { client }) =>
      invalidateAgents(client, connection),
  })
}
