package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/VaalaCat/openvaala/internal/desktopwire"

	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/spf13/cobra"
)

// DesktopHostExitError 携带桌面宿主的非零退出码，宿主已自行输出诊断。
type DesktopHostExitError struct{ exit *exec.ExitError }

// Error 返回桌面宿主的退出信息。
func (e *DesktopHostExitError) Error() string { return e.exit.Error() }

// ExitCode 返回桌面宿主的退出码。
func (e *DesktopHostExitError) ExitCode() int { return e.exit.ExitCode() }

// NewDesktopForwardCommand 准备由独立桌面宿主执行的 desktop 命令。
func NewDesktopForwardCommand() *cobra.Command {
	return &cobra.Command{
		Use: "desktop", Short: "Run the separate openvaala-envd desktop host", DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			// 1. 按可执行文件相邻目录、PATH、用户安装目录依次查找。
			const executableName = "openvaala-envd"
			var sibling, userInstall string
			var self os.FileInfo
			if executable, err := os.Executable(); err == nil {
				self, _ = os.Stat(executable)
				sibling = filepath.Join(filepath.Dir(executable), executableName)
			}
			if home, err := os.UserHomeDir(); err == nil {
				userInstall = filepath.Join(home, ".local", "bin", executableName)
			}
			var host string
			for _, candidate := range []string{sibling, executableName, userInstall} {
				if candidate != "" {
					if path, err := exec.LookPath(candidate); err == nil {
						if info, err := os.Stat(path); err == nil && self != nil && os.SameFile(self, info) {
							continue
						}
						host = path
						break
					}
				}
			}
			if host == "" {
				if runtime.GOOS == "windows" {
					return desktopwire.EnvdCommandError{DesktopError: &desktopwire.DesktopError{Code: desktopwire.DesktopErrorConnectFailed, Message: "Place openvaala-envd.exe for this architecture next to openvaala.exe, then retry."}}
				}
				return desktopwire.EnvdCommandError{DesktopError: &desktopwire.DesktopError{
					Code: desktopwire.DesktopErrorEnvdMissing, Message: "openvaala-envd not found",
					InstallCommand: defs.GetEnvdInstallCommand(defs.GetBuildVersion()),
				}}
			}

			// 2. 让桌面宿主继承标准流、参数和退出状态。
			if err := forwardDesktopProcess(cmd.Context(), host, append([]string{"envd", "desktop"}, args...)); err != nil {
				var exit *exec.ExitError
				if errors.As(err, &exit) {
					return &DesktopHostExitError{exit: exit}
				}
				return desktopwire.EnvdCommandError{DesktopError: &desktopwire.DesktopError{Code: desktopwire.DesktopErrorConnectFailed, Message: fmt.Sprintf("could not run openvaala-envd: %v", err)}}
			}
			return nil
		},
	}
}
