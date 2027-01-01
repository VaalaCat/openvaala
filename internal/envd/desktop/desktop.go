// Package desktop 执行桌面环境发现和采集命令。
package desktop

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/VaalaCat/openvaala/internal/desktopwire"

	godesktop "github.com/VaalaCat/go-desktop"
	videohw "github.com/VaalaCat/go-desktop/codec/video/hwcodec"
	gddesktop "github.com/VaalaCat/go-desktop/desktop"
	"github.com/VaalaCat/go-desktop/media"
	"github.com/VaalaCat/go-desktop/protocol/session"
	"github.com/VaalaCat/openvaala/pkg/workspace"
	"github.com/spf13/cobra"
)

var desktopVariables = [...]string{"WAYLAND_DISPLAY", "DISPLAY", "XAUTHORITY", "DBUS_SESSION_BUS_ADDRESS", "XDG_RUNTIME_DIR", "XDG_SESSION_TYPE"}
var virtualLocaleVariables = [...]string{"LC_ALL", "LC_CTYPE", "LANG"}

// NewDesktopCommand 创建桌面宿主命令。
func NewDesktopCommand() *cobra.Command {
	// 1. 注册宿主的采集、环境导出和虚拟桌面入口。
	return &cobra.Command{
		Use: "desktop", Short: "Run the desktop capture host", DisableFlagParsing: true,
		RunE: runDesktopCommand,
	}
}

// runDesktopCommand 分派桌面命令并接入调用方的标准流。
func runDesktopCommand(command *cobra.Command, args []string) error {
	// 1. 分派虚拟桌面子进程和环境导出。
	ctx := command.Context()
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" || args[0] == "help" {
		_, err := fmt.Fprintf(command.OutOrStdout(), "Usage: %s stdio --session-version %d\n       %s env\n", command.CommandPath(), session.Version, command.CommandPath())
		return err
	}
	if args[0] == "virtual" && goruntime.GOOS == "linux" {
		return runVirtualDesktop(ctx)
	}
	if args[0] == "env" {
		if len(args) != 1 {
			return errors.New("desktop env does not accept arguments")
		}
		env, err := getDesktopEnvironment(ctx)
		if err != nil {
			return desktopStartupError(err)
		}
		_, err = io.WriteString(command.OutOrStdout(), quoteDesktopEnvironment(env))
		return err
	}
	stdin, ok := command.InOrStdin().(io.ReadCloser)
	if !ok {
		stdin = io.NopCloser(command.InOrStdin())
	}
	stdout, ok := command.OutOrStdout().(io.WriteCloser)
	if !ok {
		stdout = desktopCommandOutput{command.OutOrStdout()}
	}
	if args[0] != "stdio" {
		return errors.New("expected desktop stdio, env, or virtual")
	}

	// 2. 比较协议版本；版本不符时不查找或启动桌面。
	flags := flag.NewFlagSet("desktop stdio", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	version := flags.Uint("session-version", 0, "GDS1 session version")
	if err := flags.Parse(args[1:]); err != nil {
		return desktopStartupError(err)
	}
	if *version != session.Version {
		return desktopStartupError(&desktopwire.DesktopError{Code: desktopwire.DesktopErrorVersionMismatch, Message: fmt.Sprintf("desktop session version %d is not supported; this host uses %d", *version, session.Version)})
	}
	if flags.NArg() != 0 {
		return desktopStartupError(errors.New("desktop stdio does not accept positional arguments"))
	}

	// 3. 选择已登录桌面或启动私有桌面，并应用所选会话的环境变量。
	started := time.Now()
	var openingCapture atomic.Bool
	slowCapture := time.AfterFunc(10*time.Second, func() {
		if ctx.Err() == nil {
			stage := "desktop_environment"
			if openingCapture.Load() {
				stage = "capture_setup"
			}
			_, _ = fmt.Fprintf(command.ErrOrStderr(), "desktop startup waiting stage=%s elapsed_ms=%d\n", stage, time.Since(started).Milliseconds())
		}
	})
	defer slowCapture.Stop()
	env, err := getDesktopEnvironment(ctx)
	if err != nil {
		return desktopStartupError(err)
	}
	if env != nil {
		for _, name := range desktopVariables {
			if value := env[name]; value != "" {
				err = os.Setenv(name, value)
			} else {
				err = os.Unsetenv(name)
			}
			if err != nil {
				return desktopStartupError(err)
			}
		}
	}

	// 4. 请求系统权限并启动采集，将协议数据和诊断分开写入两路标准流。
	environmentReady := time.Since(started)
	openingCapture.Store(true)
	options := []godesktop.Option{godesktop.WithInput(), godesktop.WithClipboard(), godesktop.WithResize(), godesktop.WithSeparateCursor(), godesktop.WithOptionalCapabilities()}
	switch {
	case env["WAYLAND_DISPLAY"] != "":
		home, err := os.UserHomeDir()
		if err != nil {
			return desktopStartupError(err)
		}
		options = append(options, godesktop.WithPortalRestoreTokenPath(filepath.Join(home, ".local", "state", "openvaala", "desktop", "portal-token")))
	case env["DISPLAY"] != "":
		options = append(options, godesktop.WithX11TemporaryTextKeymap())
	}
	requestDesktopPermissions()
	capture, err := godesktop.Open(ctx, options...)
	if err != nil {
		return desktopStartupError(err)
	}
	defer capture.Close()
	monitor, err := capture.Attach(false)
	if err != nil {
		return desktopStartupError(err)
	}
	defer monitor.Close()
	view, err := capture.AttachScaledViewport(true)
	if err != nil {
		return desktopStartupError(err)
	}
	defer view.Close()
	if _, _, err := gddesktop.ReadPixels(ctx, monitor); err != nil {
		return desktopStartupError(err)
	}
	slowCapture.Stop()
	_, _ = fmt.Fprintf(command.ErrOrStderr(), "desktop capture ready environment_ms=%d capture_ready_ms=%d\n", environmentReady.Milliseconds(), time.Since(started).Milliseconds())
	caps, err := capture.Capabilities(ctx)
	if err != nil {
		return desktopStartupError(err)
	}
	server := session.NewServer(view, session.ServerConfig{
		TrustedStream: true, AllowInput: true, AllowClipboard: caps.Clipboard, DisableCursor: !caps.Cursor,
		AllowResize: caps.Resize, AllowDisplayManagement: caps.Resize,
		Displays:      capture,
		VideoProvider: videohw.Provider{}, VideoCodecs: []media.Codec{media.H264, media.H265, media.AV1},
		AllowJPEG:     true,
		MonitorSource: monitor,
		Hybrid:        &session.AdaptiveVideoPolicy{Region: &session.RegionVideoPolicy{}},
	})
	if err := runDesktopPipe(ctx, server, stdin, stdout); err != nil && ctx.Err() == nil {
		return desktopStartupError(&desktopwire.DesktopError{Code: desktopwire.DesktopErrorConnectionLost, Message: err.Error()})
	}
	return nil
}

// quoteDesktopEnvironment 输出可由 Bash 加载的桌面变量。
func quoteDesktopEnvironment(env map[string]string) string {
	// 1. 非 Linux 平台不改 shell 环境；其余按白名单设置或清除。
	if env == nil {
		return ""
	}
	var script strings.Builder
	for _, name := range desktopVariables {
		if value := env[name]; value != "" {
			fmt.Fprintf(&script, "export %s=%s\n", name, workspace.QuoteShellWord(value))
		} else {
			fmt.Fprintf(&script, "unset %s\n", name)
		}
	}
	// 2. 只有虚拟桌面记录了字符集设置；已登录桌面不改调用方的语言环境。
	for _, name := range virtualLocaleVariables {
		if value, ok := env[name]; ok {
			if value == "" {
				fmt.Fprintf(&script, "unset %s\n", name)
			} else {
				fmt.Fprintf(&script, "export %s=%s\n", name, workspace.QuoteShellWord(value))
			}
		}
	}
	return script.String()
}

// desktopStartupError 将启动或采集失败转换成 stderr 上的桌面错误行。
func desktopStartupError(err error) error {
	// 1. 保留环境准备阶段的错误；区分权限问题、启动失败和已启动的会话断开。
	var desktopErr *desktopwire.DesktopError
	if !errors.As(err, &desktopErr) {
		desktopErr = &desktopwire.DesktopError{Code: desktopwire.DesktopErrorConnectFailed, Message: err.Error()}
		switch {
		case errors.Is(err, gddesktop.ErrPermissionRequired):
			desktopErr.Code = desktopwire.DesktopErrorPermissionRequired
		}
	}
	return desktopwire.EnvdCommandError{DesktopError: desktopErr}
}

type desktopCommandOutput struct{ io.Writer }

func (desktopCommandOutput) Close() error { return nil }
