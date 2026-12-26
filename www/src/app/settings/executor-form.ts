import type {
  DesktopConfig,
  ExecutorCapability,
  ExecutorConfig,
} from "@/lib/api/protocol.gen"

export interface SSHExecutorDraft {
  id: string
  description: string
  address: string
  identityFile: string
  workspaceDirectory: string
  vncAddress: string
  vncPassword: string
}

export function toSSHExecutorDraft(cfg?: ExecutorConfig): SSHExecutorDraft {
  return {
    id: cfg?.id ?? "",
    description: cfg?.description ?? "",
    address: cfg?.ssh?.address ?? "",
    identityFile: cfg?.ssh?.identity_file ?? "",
    workspaceDirectory: cfg?.workspace_directory ?? "",
    vncAddress: cfg?.desktop?.vnc_address ?? "",
    vncPassword: cfg?.desktop?.vnc_password ?? "",
  }
}

export const envdCapabilities: ExecutorCapability[] = [
  "file",
  "command",
  "terminal",
  "browser",
  "desktop",
]
// 桌面地址为空时不保存桌面，也不保留密码。
export function desktopConfig(
  address: string,
  password: string
): DesktopConfig | null {
  const vnc_address = address.trim()
  return vnc_address ? { vnc_address, vnc_password: password } : null
}

export interface EnvdExecutorDraft {
  id: string
  description: string
  workspaceDirectory: string
  capabilities: ExecutorCapability[]
  shell: string
  offlineKeep: string
}

// 读取反向连接可修改的字段。
export function toEnvdExecutorDraft(cfg?: ExecutorConfig): EnvdExecutorDraft {
  return {
    id: cfg?.id ?? "",
    description: cfg?.description ?? "",
    workspaceDirectory: cfg?.workspace_directory ?? "",
    capabilities: envdCapabilities.filter(
      (value) => !cfg?.capabilities || cfg.capabilities.includes(value)
    ),
    shell: cfg?.envd?.shell ?? "",
    offlineKeep: cfg?.envd?.offline_keep ?? "",
  }
}

export function buildExecutorConfig(
  kind: "envd",
  draft: EnvdExecutorDraft,
  saved?: ExecutorConfig
): ExecutorConfig
export function buildExecutorConfig(
  kind: "ssh",
  draft: SSHExecutorDraft
): ExecutorConfig
// 将说明、机器目录和各类型的连接字段一并发送给 serve。
export function buildExecutorConfig(
  kind: "envd" | "ssh",
  draft: EnvdExecutorDraft | SSHExecutorDraft,
  saved?: ExecutorConfig
): ExecutorConfig {
  const base = {
    id: draft.id.trim(),
    description: draft.description.trim(),
    workspace_directory: draft.workspaceDirectory.trim(),
  }
  if ("capabilities" in draft) {
    return {
      ...base,
      kind,
      desktop: saved?.desktop,
      capabilities:
        saved &&
        !saved.capabilities &&
        envdCapabilities.every((capability) =>
          draft.capabilities.includes(capability)
        )
          ? undefined
          : draft.capabilities,
      envd: {
        shell: draft.shell,
        offline_keep: draft.offlineKeep.trim(),
        offline_wait: saved?.envd?.offline_wait,
        machine: saved?.envd?.machine,
      },
    }
  }
  const desktop = desktopConfig(draft.vncAddress, draft.vncPassword)
  const identityFile = draft.identityFile.trim()
  return {
    ...base,
    kind,
    ...(desktop && { desktop }),
    ssh: {
      address: draft.address.trim(),
      ...(identityFile && { identity_file: identityFile }),
    },
  }
}
