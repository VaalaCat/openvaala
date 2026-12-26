import assert from "node:assert/strict"
import test from "node:test"
import type { ExecutorConfig } from "@/lib/api/protocol.gen"
import {
  buildExecutorConfig,
  envdCapabilities,
  toSSHExecutorDraft,
} from "./executor-form"

const desktop = { vnc_address: "127.0.0.1:5901", vnc_password: "fixture" }
const remote: ExecutorConfig = {
  id: "envd-host",
  kind: "envd",
  description: "Before",
  workspace_directory: "/src",
  desktop,
  capabilities: ["file", "desktop"],
  envd: { shell: "/bin/bash", offline_keep: "25m", offline_wait: "7s" },
}

for (const [name, original] of [
  ["envd with explicit permissions", remote],
  ["envd with no permissions", { ...remote, capabilities: [] }],
  ["envd with default permissions", { ...remote, capabilities: undefined }],
  [
    "ssh",
    {
      id: "ssh-host",
      kind: "ssh",
      description: "Before",
      workspace_directory: "/srv/ssh",
      desktop,
      ssh: { address: "user@host:2222", identity_file: "~/.ssh/test" },
    },
  ],
] satisfies [string, ExecutorConfig][]) {
  test(`changing description preserves ${name} settings`, () => {
    const description = "Edited description"
    const config =
      original.kind === "envd"
        ? buildExecutorConfig(
            "envd",
            {
              id: original.id,
              description,
              workspaceDirectory: original.workspace_directory ?? "",
              capabilities: original.capabilities ?? envdCapabilities,
              shell: original.envd?.shell ?? "",
              offlineKeep: original.envd?.offline_keep ?? "",
            },
            original
          )
        : buildExecutorConfig("ssh", {
            ...toSSHExecutorDraft(original),
            description,
          })
    assert.deepEqual(
      JSON.parse(JSON.stringify(config)),
      JSON.parse(JSON.stringify({ ...original, description }))
    )
  })
}
