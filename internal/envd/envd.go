// Package envd 组装环境侧的命令行。
package envd

import (
	"github.com/VaalaCat/openvaala/internal/envd/connect"
	"github.com/spf13/cobra"
)

// NewEnvdCommand 创建带连接和桌面命令的环境命令组。
func NewEnvdCommand(desktop *cobra.Command) *cobra.Command {
	// 1. 注册连接和桌面子命令。
	command := &cobra.Command{Use: "envd", Short: "Connect a machine or run its desktop host"}
	command.AddCommand(connect.NewConnectCommand(), desktop)
	return command
}
