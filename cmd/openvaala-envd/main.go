package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/VaalaCat/openvaala/internal/envd"
	"github.com/VaalaCat/openvaala/internal/envd/connect"
	"github.com/VaalaCat/openvaala/internal/envd/desktop"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/spf13/cobra"
)

// main 执行环境侧命令并输出退出错误。
func main() {
	// 1. 收到终止信号时取消命令；执行结束后输出一次错误。
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	command := &cobra.Command{Use: "openvaala-envd", Version: defs.GetBuildVersion(), SilenceErrors: true, SilenceUsage: true}
	command.CompletionOptions.DisableDefaultCmd = true
	command.AddCommand(envd.NewEnvdCommand(desktop.NewDesktopCommand()), connect.NewConnectCommand(), desktop.NewDesktopCommand())
	err := command.ExecuteContext(ctx)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
