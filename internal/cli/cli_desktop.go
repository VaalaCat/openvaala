package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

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

			// 2. stdio 接入报告该宿主的版本和实际路径。
			if len(args) > 0 && args[0] == "stdio" {
				reportDesktopHostVersion(cmd.Context(), host, os.Stderr)
			}
			// 3. 让桌面宿主继承标准流、参数和退出状态。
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

// reportDesktopHostVersion 查询选中的宿主并输出一行版本信息。
func reportDesktopHostVersion(ctx context.Context, host string, stderr io.Writer) {
	// 1. 读取版本，查询失败或输出格式不符时保留空版本。
	var version string
	if output, err := exec.CommandContext(ctx, host, "--version").Output(); err == nil {
		if value, ok := strings.CutPrefix(strings.TrimSpace(string(output)), "openvaala-envd version "); ok {
			version = value
		}
	}
	// 2. 在支持替换的系统上取绝对路径并解析符号链接。
	var path string
	if runtime.GOOS != "windows" {
		if absolute, err := filepath.Abs(host); err == nil {
			path, _ = filepath.EvalSymlinks(absolute)
		}
	}
	fmt.Fprintf(stderr, "%s%s\t%s\n", desktopwire.ProcessVersionPrefix, version, path)
}
