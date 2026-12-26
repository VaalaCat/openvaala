package defs

// ExecutorConfig 是 executors/<id>.yaml 声明的额外 Executor 配置。
type ExecutorConfig struct {
	ID string `yaml:"id" json:"id"`
	// Kind 是 local（本机）、virtual（go-bash 内存环境）、ssh（主动访问远端）或 envd（远端反向连接）。
	Kind ExecutorKind `yaml:"kind" json:"kind"`
	// Description 是给模型看的说明，模型据此选 Executor。
	Description string `yaml:"description,omitempty" json:"description,omitempty"`
	// WorkspaceDirectory 是内置工具的根目录；ssh 和 envd 使用远端的绝对路径。
	WorkspaceDirectory string `yaml:"workspace_directory,omitempty" json:"workspace_directory,omitempty"`
	// SSH 是 kind 为 ssh 时的连接参数，其他 kind 不使用。
	SSH *SSHExecutorConfig `yaml:"ssh,omitempty" json:"ssh,omitempty"`
	// Desktop 是 local、ssh 和 envd 的 VNC 连接参数。
	Desktop *DesktopConfig `yaml:"desktop,omitempty" json:"desktop,omitempty"`
	// Capabilities 是 envd 允许的操作；未配置时允许全部操作。
	Capabilities []ExecutorCapability `yaml:"capabilities,omitempty" json:"capabilities,omitzero"`
	Envd         *EnvdExecutorConfig  `yaml:"envd,omitempty" json:"envd,omitempty"`
}

// EnvdExecutorConfig 保存反向连接令牌、命令设置及机器上报的信息。
type EnvdExecutorConfig struct {
	Token       string           `yaml:"token" json:"-"`
	Shell       string           `yaml:"shell,omitempty" json:"shell,omitempty"`
	OfflineKeep string           `yaml:"offline_keep,omitempty" json:"offline_keep,omitempty"`
	OfflineWait string           `yaml:"offline_wait,omitempty" json:"offline_wait,omitempty"`
	Machine     *EnvdMachineInfo `yaml:"machine,omitempty" json:"machine,omitempty"`
}

// EnvdEnvironment 是待连接机器所采用的安装方式。
type EnvdEnvironment string

const (
	EnvdEnvironmentLinux     EnvdEnvironment = "linux"
	EnvdEnvironmentMac       EnvdEnvironment = "mac"
	EnvdEnvironmentWindows   EnvdEnvironment = "windows"
	EnvdEnvironmentDocker    EnvdEnvironment = "docker"
	EnvdEnvironmentGo        EnvdEnvironment = "go"
	EnvdEnvironmentOpenVaala EnvdEnvironment = "openvaala"
)

// ExecutorConnectOption 是指定环境的安装及连接命令。
type ExecutorConnectOption struct {
	Environment             EnvdEnvironment `json:"environment"`
	InstallCommand          string          `json:"install_command,omitempty"`
	ConnectCommand          string          `json:"connect_command"`
	AutoStartConnectCommand string          `json:"auto_start_connect_command,omitempty"`
}

// EnvdMachineInfo 是机器上报的路径规则、主目录及可用 shell。
type EnvdMachineInfo struct {
	PathStyle     PathStyle `yaml:"path_style" json:"path_style"`
	HomeDirectory string    `yaml:"home_directory" json:"home_directory"`
	// Shells 的第一项是机器的默认 shell。
	Shells []string `yaml:"shells" json:"shells"`
}

// EnvdStatus 表示反向连接机器的在线状态。
type EnvdStatus string

const (
	EnvdOnline         EnvdStatus = "online"
	EnvdOffline        EnvdStatus = "offline"
	EnvdNeverConnected EnvdStatus = "never_connected"
)

// DesktopConfig 是一台机器上 VNC server 的连接参数。
type DesktopConfig struct {
	// VNCAddress 是 host:port。
	VNCAddress string `yaml:"vnc_address" json:"vnc_address" mapstructure:"vnc_address"`
	// VNCPassword 是 VNC 密码，server 不要密码时为空。
	VNCPassword string `yaml:"vnc_password,omitempty" json:"vnc_password,omitempty" mapstructure:"vnc_password"`
}

// SSHExecutorConfig 是 kind 为 ssh 时的连接参数。
type SSHExecutorConfig struct {
	// Address 是 [user@]host[:port]。
	Address string `yaml:"address" json:"address"`
	// IdentityFile 是 serve 所在机器上的私钥路径，加载时展开 ~；为空时依次用 ssh-agent 和默认私钥。
	IdentityFile string `yaml:"identity_file,omitempty" json:"identity_file,omitempty"`
}

// SSHConfigHost 是从 serve 机器 ~/.ssh/config 解析出的单条非通配符主机项，供客户端快捷填表。
type SSHConfigHost struct {
	// Alias 是 Host 段的名字，可直接作为默认 Executor ID。
	Alias string `json:"alias"`
	// Address 是按 User、HostName、Port 拼好的 [user@]host[:port]。
	Address string `json:"address"`
	// IdentityFile 是该 Host 配置的首个私钥路径（原样保留 ~ 便于阅读），未配置时为空。
	IdentityFile string `json:"identity_file,omitempty"`
}
