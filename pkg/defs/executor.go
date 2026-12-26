package defs

import "slices"

// ExecutorCapability 是执行器允许的操作。
type ExecutorCapability string

const (
	ExecutorCapabilityFile     ExecutorCapability = "file"
	ExecutorCapabilityCommand  ExecutorCapability = "command"
	ExecutorCapabilityTerminal ExecutorCapability = "terminal"
	ExecutorCapabilityBrowser  ExecutorCapability = "browser"
	ExecutorCapabilityDesktop  ExecutorCapability = "desktop"
)

// PathStyle 是工作区所在机器的路径写法。
type PathStyle string

const (
	PathStylePOSIX   PathStyle = "posix"
	PathStyleWindows PathStyle = "windows"
)

// ExecutorKind 是 Executor 的种类；自定义 Executor 可以用自己的种类。
type ExecutorKind string

const (
	ExecutorKindLocal   ExecutorKind = "local"
	ExecutorKindSSH     ExecutorKind = "ssh"
	ExecutorKindEnvd    ExecutorKind = "envd"
	ExecutorKindVirtual ExecutorKind = "virtual"
	// ExecutorKindMemory 是内置的跨对话记忆 Executor；没有工作区目录，不能当默认 Executor，工作区要实现 workspace.MemoryWorkspace。
	ExecutorKindMemory ExecutorKind = "memory"
	ExecutorKindClient ExecutorKind = "client"
)

// ExecutorDefinition 是一个 Executor 的 ID、种类、说明和默认目录。
type ExecutorDefinition struct {
	ID          string
	Kind        ExecutorKind
	Description string
	// Capabilities 是执行器允许的操作。
	Capabilities []ExecutorCapability
	// WorkspaceDirectory 是对话设置里没给目录时用的根目录：local 是 server.workspace_directory，
	// 没配时是 serve 的启动目录；virtual 没配时是 /workspace。
	WorkspaceDirectory string
	// DisableLocalExec 是否禁止本机工作区启动子进程？
	DisableLocalExec bool `json:"-"`
	// Desktop 是桌面的 VNC 连接参数，没配时为 nil。
	Desktop *DesktopConfig `json:"-"`
	// Shell 是 envd 运行命令所用的 shell。
	Shell         string    `json:"-"`
	EnvdPathStyle PathStyle `json:"-"`
}

// IsCapable 这个执行器允许指定操作吗？
func (d *ExecutorDefinition) IsCapable(capability ExecutorCapability) bool {
	return slices.Contains(d.Capabilities, capability)
}
