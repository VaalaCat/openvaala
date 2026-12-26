package desktophost

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/VaalaCat/openvaala/internal/desktopwire"

	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/workspace"
	"github.com/stretchr/testify/require"
)

// TestDesktopProcessExit 检查没有客户端输入时也能报告进程退出原因。
func TestDesktopProcessExit(t *testing.T) {
	for _, tt := range []struct {
		name string
		body string
		want desktopwire.DesktopError
	}{
		{
			name: "分两次写错误行",
			body: `printf '%s' 'openvaala-envd-error: {"code":' >&2
printf '%s\n' '"version_mismatch","message":"wrong version"}' >&2
exit 1`,
			want: desktopwire.DesktopError{Code: desktopwire.DesktopErrorVersionMismatch, Message: "wrong version"},
		},
		{
			name: "前后日志与退出码127不覆盖结构化错误",
			body: `printf '%s\n' 'before' 'openvaala-envd-error: {"code":"environment_missing","message":"no desktop","install_command":"sudo apt install xvfb"}' 'after' >&2
exit 127`,
			want: desktopwire.DesktopError{
				Code:           desktopwire.DesktopErrorEnvironmentMissing,
				Message:        "no desktop",
				InstallCommand: "",
			},
		},
		{
			name: "保留匹配发行版表的安装命令",
			body: `printf '%s\n' 'openvaala-envd-error: {"code":"environment_missing","message":"no desktop","install_command":"sudo dnf install -y xorg-x11-server-Xvfb @xfce-desktop-environment xfce4-terminal dbus-x11"}' >&2; exit 1`,
			want: desktopwire.DesktopError{Code: desktopwire.DesktopErrorEnvironmentMissing, Message: "no desktop", InstallCommand: "sudo dnf install -y xorg-x11-server-Xvfb @xfce-desktop-environment xfce4-terminal dbus-x11"},
		},
		{
			name: "缺少 envd 时替换来源提供的安装命令",
			body: `printf '%s\n' 'openvaala-envd-error: {"code":"envd_missing","message":"remote message","install_command":"not the host installer"}' >&2; exit 1`,
			want: desktopwire.DesktopError{Code: desktopwire.DesktopErrorEnvdMissing, Message: "remote message", InstallCommand: defs.GetEnvdInstallCommand(defs.GetBuildVersion())},
		},
		{
			name: "其他错误即使带已知安装命令也丢弃",
			body: `printf '%s\n' 'openvaala-envd-error: {"code":"permission_required","message":"share screen","install_command":"sudo dnf install -y xorg-x11-server-Xvfb @xfce-desktop-environment xfce4-terminal dbus-x11"}' >&2; exit 1`,
			want: desktopwire.DesktopError{Code: desktopwire.DesktopErrorPermissionRequired, Message: "share screen"},
		},
		{
			name: "没有结构化错误的127",
			body: "exit 127",
			want: desktopwire.DesktopError{
				Code:           desktopwire.DesktopErrorEnvdMissing,
				Message:        "openvaala-envd not found",
				InstallCommand: defs.GetEnvdInstallCommand(defs.GetBuildVersion()),
			},
		},
		{
			name: "进程被杀",
			body: `kill -KILL "$$"`,
			want: desktopwire.DesktopError{Code: desktopwire.DesktopErrorConnectionLost, Message: "desktop connection lost"},
		},
		{
			name: "丢弃含CR的安装命令",
			body: `printf '%s\n' 'openvaala-envd-error: {"code":"environment_missing","message":"no desktop","install_command":"one\rtwo"}' >&2
exit 1`,
			want: desktopwire.DesktopError{Code: desktopwire.DesktopErrorEnvironmentMissing, Message: "no desktop"},
		},
		{
			name: "丢弃含LF的安装命令",
			body: `printf '%s\n' 'openvaala-envd-error: {"code":"environment_missing","message":"no desktop","install_command":"one\ntwo"}' >&2
exit 1`,
			want: desktopwire.DesktopError{Code: desktopwire.DesktopErrorEnvironmentMissing, Message: "no desktop"},
		},
		{
			name: "丢弃含ESC的安装命令",
			body: `printf '%s\n' 'openvaala-envd-error: {"code":"environment_missing","message":"no desktop","install_command":"one\u001btwo"}' >&2
exit 1`,
			want: desktopwire.DesktopError{Code: desktopwire.DesktopErrorEnvironmentMissing, Message: "no desktop"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			ws, command := newDesktopProcessTestWorkspace(t, tt.body)
			defer ws.Close()
			client, server := net.Pipe()
			defer client.Close()
			done := make(chan error, 1)
			go func() { done <- RunProcess(ctx, ws, workspace.ProcessRequest{Command: command}, server, nil) }()
			select {
			case err := <-done:
				var desktopErr *desktopwire.DesktopError
				require.ErrorAs(t, err, &desktopErr)
				require.Equal(t, &tt.want, desktopErr)
			case <-ctx.Done():
				t.Fatal("没有客户端输入时仍在等 stdin")
			}
			_, err := client.Read(make([]byte, 1))
			require.ErrorIs(t, err, io.EOF)
		})
	}
}

// TestDesktopProcessStderr 检查跨写入的超长行不会冒充后续错误。
func TestDesktopProcessStderr(t *testing.T) {
	const limit = 16 << 10
	const fabricated = `openvaala-envd-error: {"code":"permission_required","message":"line suffix"}`
	const valid = `openvaala-envd-error: {"code":"connection_lost","message":"last error"}`
	for _, tt := range []struct {
		name   string
		chunks []string
		want   *desktopwire.DesktopError
	}{
		{"超长结构化行整行丢弃", []string{`openvaala-envd-error: {"code":"connection_lost","message":"` + strings.Repeat("x", limit) + `"}` + "\n"}, nil},
		{"超长行后缀不构成新行", []string{strings.Repeat("x", limit), fabricated + "\n"}, nil},
		{"超长行后仍解析正常行", []string{strings.Repeat("x", limit+1), fabricated + "\n" + valid + "\n"}, &desktopwire.DesktopError{Code: desktopwire.DesktopErrorConnectionLost, Message: "last error"}},
		{"正好16 KiB仍保留", []string{`openvaala-envd-error: {"code":"connection_lost","message":"last error"}` + strings.Repeat(" ", limit-len(valid)) + "\n"}, &desktopwire.DesktopError{Code: desktopwire.DesktopErrorConnectionLost, Message: "last error"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// 1. 分块交付原始 stderr，核对只留下完整且未超限的错误。
			stderr := desktopProcessStderr{logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
			for _, p := range tt.chunks {
				n, err := io.WriteString(&stderr, p)
				require.NoError(t, err)
				require.Equal(t, len(p), n)
				require.LessOrEqual(t, len(stderr.partialLine), limit)
			}
			require.Equal(t, tt.want, stderr.desktopError)
		})
	}
}

// TestDesktopProcessStartupCancel 取消时通过关闭独占工作区解除 SSH 启动阻塞。
func TestDesktopProcessStartupCancel(t *testing.T) {
	for _, phase := range []string{"检查远端目录", "等待启动回复"} {
		t.Run(phase, func(t *testing.T) {
			// 1. 启动期间不读取 ctx，只能由工作区关闭解除阻塞。
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			local, command := newDesktopProcessTestWorkspace(t, "exit 0")
			ws := &desktopProcessTestWorkspace{Workspace: local, closed: make(chan struct{}), starting: make(chan struct{}), releaseStart: make(chan struct{})}
			defer close(ws.releaseStart)
			client, server := net.Pipe()
			defer client.Close()
			done := make(chan error, 1)
			go func() { done <- RunProcess(ctx, ws, workspace.ProcessRequest{Command: command}, server, nil) }()
			select {
			case <-ws.starting:
			case <-time.After(time.Second):
				t.Fatal("未进入 StartProcess")
			}
			cancel()
			select {
			case err := <-done:
				var failure *desktopwire.DesktopError
				require.ErrorAs(t, err, &failure)
				require.Equal(t, desktopwire.DesktopErrorConnectFailed, failure.Code)
				require.Contains(t, failure.Message, net.ErrClosed.Error())
			case <-time.After(time.Second):
				t.Fatal("取消后一秒内未关闭工作区")
			}
		})
	}
}

// TestDesktopProcessCancel 用本机进程和管道检查阻塞时的收尾顺序。
func TestDesktopProcessCancel(t *testing.T) {
	for _, tt := range []struct {
		name           string
		body           string
		cancel         func(*testing.T, net.Conn, context.CancelFunc)
		waitBeforeRead bool
		wantTerminate  bool
		blockTerminate bool
		wantFallback   bool
	}{
		{
			name:           "进程退出后仍排完最后一段",
			body:           `printf '\001\000\000\000\015first\000\377tail\000\377'`,
			waitBeforeRead: true,
			cancel: func(t *testing.T, client net.Conn, _ context.CancelFunc) {
				t.Helper()
				output, err := io.ReadAll(client)
				require.NoError(t, err)
				require.Equal(t, []byte("first\x00\xfftail\x00\xff"), output)
			},
		},
		{
			name: "二进制回显后客户端关闭",
			body: `exec cat`,
			cancel: func(t *testing.T, client net.Conn, _ context.CancelFunc) {
				t.Helper()
				payload := []byte{0, 255, 3, 1, 2}
				_, err := client.Write(payload)
				require.NoError(t, err)
				reply := make([]byte, len(payload))
				_, err = io.ReadFull(client, reply)
				require.NoError(t, err)
				require.Equal(t, payload, reply)
				require.NoError(t, client.Close())
			},
		},
		{
			name:          "进程不读EOF则五秒后终止",
			body:          `printf '\001\000\000\000\001r'; exec sleep 60`,
			cancel:        cancelRunningDesktopProcess,
			wantTerminate: true,
		},
		{
			name:   "取消时stdout正阻塞",
			body:   `printf '\001\000\000\000\001r'; while :; do printf '\001\000\000\000\007desktop'; done`,
			cancel: cancelRunningDesktopProcess,
		},
		{
			name:           "SSH终止卡住时强关独占工作区",
			body:           `printf '\001\000\000\000\001r'; exec sleep 60`,
			cancel:         cancelRunningDesktopProcess,
			wantTerminate:  true,
			blockTerminate: true,
			wantFallback:   true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			local, command := newDesktopProcessTestWorkspace(t, tt.body)
			ws := &desktopProcessTestWorkspace{
				Workspace: local,
				closed:    make(chan struct{}),
				process: &desktopProcessTestProcess{
					terminated: make(chan time.Time, 1),
					closed:     make(chan struct{}, 1),
					waited:     make(chan struct{}),
				},
			}
			if tt.blockTerminate {
				ws.process.releaseTerminate = ws.closed
			}
			client, server := net.Pipe()
			defer client.Close()
			require.NoError(t, client.SetDeadline(time.Now().Add(4*time.Second)))
			done := make(chan error, 1)
			go func() { done <- RunProcess(ctx, ws, workspace.ProcessRequest{Command: command}, server, nil) }()
			// 1. 最后一段已在转发任务中，但客户端仍未读取任何输出。
			if tt.waitBeforeRead {
				select {
				case <-ws.process.waited:
				case <-time.After(3 * time.Second):
					t.Fatal("客户端未读取最后一段时，进程未能退出")
				}
			}
			started := time.Now()
			tt.cancel(t, client, cancel)
			select {
			case err := <-done:
				var desktopErr *desktopwire.DesktopError
				require.ErrorAs(t, err, &desktopErr)
				require.Equal(t, desktopwire.DesktopErrorConnectionLost, desktopErr.Code)
			case <-time.After(12 * time.Second):
				t.Fatal("没有等到进程和复制任务收尾")
			}
			select {
			case <-ws.process.waited:
			default:
				t.Fatal("进程未完成 Wait")
			}
			select {
			case <-ws.closed:
			default:
				t.Fatal("独占工作区未关闭")
			}
			if tt.wantTerminate {
				require.Len(t, ws.process.terminated, 1)
				require.GreaterOrEqual(t, (<-ws.process.terminated).Sub(started), 5*time.Second)
			} else {
				require.Empty(t, ws.process.terminated)
			}
			require.Equal(t, tt.wantFallback, len(ws.process.closed) == 1)
		})
	}
}

// cancelRunningDesktopProcess 等待 stdout 确认进程已启动，再取消桌面流。
func cancelRunningDesktopProcess(t *testing.T, client net.Conn, cancel context.CancelFunc) {
	t.Helper()
	var ready [1]byte
	_, err := io.ReadFull(client, ready[:])
	require.NoError(t, err)
	require.Equal(t, byte('r'), ready[0])
	cancel()
}

// newDesktopProcessTestWorkspace 把测试脚本放入真实的本机工作区。
func newDesktopProcessTestWorkspace(t *testing.T, script string) (workspace.Workspace, string) {
	t.Helper()
	root := t.TempDir()
	path := filepath.Join(root, "desktop-host")
	require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0o700))
	ws, err := workspace.NewLocalWorkspace(workspace.NewLocalWorkspaceOpt(root))
	require.NoError(t, err)
	return ws, "exec " + workspace.QuoteShellWord(path)
}

// desktopProcessTestWorkspace 用真实本机进程测试管道，并让测试能看到工作区关闭。
type desktopProcessTestWorkspace struct {
	workspace.Workspace
	closed       chan struct{}
	process      *desktopProcessTestProcess
	starting     chan struct{}
	releaseStart chan struct{}
}

func (w *desktopProcessTestWorkspace) StartProcess(ctx context.Context, request *workspace.ProcessRequest) (workspace.Process, error) {
	if w.starting != nil {
		close(w.starting)
		select {
		case <-w.closed:
		case <-w.releaseStart:
		}
		return nil, net.ErrClosed
	}
	process, err := w.Workspace.StartProcess(ctx, request)
	if err != nil {
		return nil, err
	}
	w.process.Process = process
	return w.process, nil
}

func (w *desktopProcessTestWorkspace) Close() error {
	close(w.closed)
	return w.Workspace.Close()
}

// desktopProcessTestProcess 标记收尾调用，并在指定用例中模拟等待网络恢复的 Terminate。
type desktopProcessTestProcess struct {
	workspace.Process
	releaseTerminate <-chan struct{}
	terminated       chan time.Time
	closed           chan struct{}
	waited           chan struct{}
}

func (p *desktopProcessTestProcess) Terminate() error {
	p.terminated <- time.Now()
	if p.releaseTerminate != nil {
		<-p.releaseTerminate
		return errors.New("SSH connection closed")
	}
	return p.Process.Terminate()
}

func (p *desktopProcessTestProcess) Close() error {
	p.closed <- struct{}{}
	return p.Process.Close()
}

func (p *desktopProcessTestProcess) Wait() (int, error) {
	code, err := p.Process.Wait()
	close(p.waited)
	return code, err
}
