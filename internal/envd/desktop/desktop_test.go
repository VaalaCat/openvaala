package desktop

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/VaalaCat/go-desktop/backend/memory"
	gddesktop "github.com/VaalaCat/go-desktop/desktop"
	"github.com/VaalaCat/go-desktop/frame"
	"github.com/VaalaCat/go-desktop/protocol/session"
	"github.com/VaalaCat/go-desktop/transport/stdio"
	"github.com/VaalaCat/openvaala/internal/desktopwire"
	"github.com/stretchr/testify/require"
)

// TestDesktopCommand 检查真实命令的版本校验和缺软件错误。
func TestDesktopCommand(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		code desktopwire.DesktopErrorCode
	}{
		{name: "version before discovery", args: []string{"stdio", "--session-version", strconv.Itoa(session.Version + 1)}, code: desktopwire.DesktopErrorVersionMismatch},
		{name: "invalid argument", args: []string{"stdio", "--bad"}, code: desktopwire.DesktopErrorConnectFailed},
		{name: "missing tools", args: []string{"stdio", "--session-version", strconv.Itoa(session.Version)}, code: desktopwire.DesktopErrorEnvironmentMissing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 隔离桌面和命令路径，再执行宿主命令。
			if tc.name == "missing tools" {
				if goruntime.GOOS != "linux" {
					t.Skip("virtual desktop requires Linux")
				}
				for _, name := range desktopVariables {
					t.Setenv(name, "")
				}
				if _, err := getDesktopEnvironmentWithoutTools(t); err == nil {
					t.Skip("an existing desktop is reachable")
				}
			} else {
				// 版本或参数错误必须先于读取状态目录。
				t.Setenv("HOME", filepath.Join(t.TempDir(), "missing", "not-a-directory"))
			}
			var stdout, stderr bytes.Buffer
			command := NewDesktopCommand()
			command.SilenceErrors, command.SilenceUsage = true, true
			command.SetOut(&stdout)
			command.SetErr(&stderr)
			command.SetArgs(tc.args)
			err := command.ExecuteContext(t.Context())
			if stdout.Len() != 0 || stderr.Len() != 0 || err == nil {
				t.Fatalf("err=%v stdout=%q stderr=%q", err, &stdout, &stderr)
			}
			failure := readDesktopFailure(t, err.Error())
			if tc.name == "missing tools" && failure.Code == desktopwire.DesktopErrorNotSupported {
				t.Skip("no install command for this distribution")
			}
			if failure.Code != tc.code || (tc.name == "missing tools" && failure.InstallCommand == "") {
				t.Fatalf("unexpected failure: %+v", failure)
			}
		})
	}
}

// getDesktopEnvironmentWithoutTools 为缺软件用例隔离命令路径，并检查是否有已登录桌面。
func getDesktopEnvironmentWithoutTools(t *testing.T) (map[string]string, error) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", "")
	return getDesktopEnvironment(t.Context())
}

// TestDesktopStartupError 检查采集层的类型和底层说明被保留。
func TestDesktopStartupError(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		code desktopwire.DesktopErrorCode
	}{
		{"permission", fmt.Errorf("denied: %w", gddesktop.ErrPermissionRequired), desktopwire.DesktopErrorPermissionRequired},
		{"generic", errors.New("start failed"), desktopwire.DesktopErrorConnectFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			failure := readDesktopFailure(t, desktopStartupError(tc.err).Error())
			if failure.Code != tc.code || failure.Message != tc.err.Error() {
				t.Fatalf("unexpected failure: %+v", failure)
			}
		})
	}
}

// TestDesktopEnv 用 Bash 加载脚本并核对实际设置和清除的变量。
func TestDesktopEnv(t *testing.T) {
	const auth = `/tmp/Agent's "desktop" $HOME.$(printf wrong)/Xauthority`
	if got := quoteDesktopEnvironment(nil); got != "" {
		t.Fatalf("native platform output: %q", got)
	}
	script := quoteDesktopEnvironment(map[string]string{"DISPLAY": ":5", "XAUTHORITY": auth, "XDG_SESSION_TYPE": "x11", "HOME": "wrong"})
	if strings.Count(script, "\n") != 6 {
		t.Fatalf("unexpected script: %q", script)
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("requires Bash")
	}
	cmd := exec.CommandContext(t.Context(), bash, "-ec", `
export HOME=original WAYLAND_DISPLAY=old DBUS_SESSION_BUS_ADDRESS=old XDG_RUNTIME_DIR=old
eval "$1"
[[ ! -v WAYLAND_DISPLAY && ! -v DBUS_SESSION_BUS_ADDRESS && ! -v XDG_RUNTIME_DIR ]]
printf '%s\x00' "$DISPLAY" "$XAUTHORITY" "$XDG_SESSION_TYPE" "$HOME"
`, "bash", script)
	output, err := cmd.CombinedOutput()
	if err != nil || string(output) != ":5\x00"+auth+"\x00x11\x00original\x00" {
		t.Fatalf("bash: %v, output=%q", err, output)
	}
}

// TestDesktopStdioExit 在真实宿主上验证启动、首帧和不同的退出原因。
func TestDesktopStdioExit(t *testing.T) {
	if goruntime.GOOS != "linux" {
		t.Skip("requires Linux Xvfb")
	}
	xvfb, err := exec.LookPath("Xvfb")
	if err != nil {
		t.Skip("requires Xvfb")
	}
	envd := filepath.Join(t.TempDir(), "openvaala-envd")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", envd, "./cmd/openvaala-envd")
	build.Dir = "../../.."
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build envd: %v\n%s", err, out)
	}

	for _, tc := range []struct {
		name     string
		attempts int
		failure  desktopwire.DesktopErrorCode
	}{
		{"capture disappears", 10, desktopwire.DesktopErrorConnectionLost},
		{"SIGTERM", 10, ""},
		{"stdin EOF", 1, ""},
		{"truncated request", 1, desktopwire.DesktopErrorConnectionLost},
		{"truncated segment", 1, desktopwire.DesktopErrorConnectionLost},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for i := range tc.attempts {
				t.Run(strconv.Itoa(i+1), func(t *testing.T) {
					ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
					defer cancel()
					displayReader, displayWriter, err := os.Pipe()
					if err != nil {
						t.Fatal(err)
					}
					defer displayReader.Close()
					server := exec.CommandContext(ctx, xvfb, "-displayfd", "3", "-screen", "0", "640x480x24", "-nolisten", "tcp", "-noreset")
					server.ExtraFiles = []*os.File{displayWriter}
					if err := server.Start(); err != nil {
						displayWriter.Close()
						t.Fatal(err)
					}
					displayWriter.Close()
					serverDone := make(chan struct{})
					go func() { _ = server.Wait(); close(serverDone) }()
					defer func() { _ = server.Process.Kill(); <-serverDone }()
					if deadline, ok := ctx.Deadline(); ok {
						_ = displayReader.SetReadDeadline(deadline)
					}
					display, err := bufio.NewReader(displayReader).ReadString('\n')
					if err != nil {
						t.Fatal(err)
					}

					// 1. 建立 GDS1 会话，检查首帧和已授权的键鼠能力。
					cmd := exec.CommandContext(ctx, envd, "envd", "desktop", "stdio", "--session-version", strconv.Itoa(session.Version))
					cmd.Env = append(os.Environ(), "HOME="+t.TempDir(), "DISPLAY=:"+strings.TrimSpace(display), "XAUTHORITY=", "XDG_SESSION_TYPE=x11", "WAYLAND_DISPLAY=", "DBUS_SESSION_BUS_ADDRESS=", "XDG_RUNTIME_DIR=")
					var stderr bytes.Buffer
					cmd.Stderr = &stderr
					in, err := cmd.StdinPipe()
					if err != nil {
						t.Fatal(err)
					}
					defer in.Close()
					out, err := cmd.StdoutPipe()
					if err != nil {
						t.Fatal(err)
					}
					defer out.Close()
					// 接收端结束时保留 stdin；测试自行决定何时关闭写端。
					reader := struct {
						io.Reader
						io.Closer
					}{&desktopwire.ControlReader{In: out}, out}
					writer := struct {
						io.Writer
						io.Closer
					}{&desktopwire.Writer{Out: in}, desktopCommandOutput{in}}
					conn, err := stdio.New(reader, writer)
					if err != nil {
						t.Fatal(err)
					}
					defer conn.Close()
					if err := cmd.Start(); err != nil {
						t.Fatal(err)
					}
					done := make(chan struct{})
					var waitErr error
					go func() { waitErr = cmd.Wait(); close(done) }()
					defer func() { _ = cmd.Process.Kill(); <-done }()
					peer, err := session.Connect(ctx, conn, session.ClientConfig{TrustedStream: true, Requested: session.FeatureFrames | session.FeatureInput | session.FeatureTypeText})
					if err != nil {
						_ = cmd.Process.Kill()
						<-done
						t.Fatalf("connect: %v\n%s", err, &stderr)
					}
					defer peer.Close()
					f, err := peer.NextFrame(ctx)
					if err != nil || f.Buffer.Width != 640 || f.Buffer.Height != 480 || !peer.Features().Has(session.FeatureInput|session.FeatureTypeText) {
						t.Fatalf("first frame: %v, features=%v", err, peer.Features())
					}

					// 2. 中断连接；除截断请求外，客户端保持 stdin 打开。
					switch tc.name {
					case "capture disappears":
						if err := server.Process.Kill(); err != nil {
							t.Fatal(err)
						}
					case "SIGTERM":
						if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
							t.Fatal(err)
						}
					case "truncated request":
						if _, err := conn.Write([]byte{1}); err != nil {
							t.Fatal(err)
						}
					case "truncated segment":
						if _, err := in.Write([]byte{desktopwire.Control, 0, 0, 0, 1}); err != nil {
							t.Fatal(err)
						}
					}
					switch tc.name {
					case "stdin EOF", "truncated request", "truncated segment":
						if err := in.Close(); err != nil {
							t.Fatal(err)
						}
					}
					select {
					case <-done:
					case <-time.After(2 * time.Second):
						t.Fatal("envd did not exit within two seconds")
					}
					if tc.failure == "" {
						if waitErr != nil {
							t.Fatalf("%s: %v\n%s", tc.name, waitErr, &stderr)
						}
						return
					}
					failure := readDesktopFailure(t, stderr.String())
					if waitErr == nil || failure.Code != tc.failure {
						t.Fatalf("exit=%v, failure=%+v; want nonzero exit and desktop error code %q", waitErr, failure, tc.failure)
					}
				})
			}
		})
	}
}

// readDesktopFailure 读取 stderr 中唯一带协议前缀的错误行。
func readDesktopFailure(t *testing.T, stderr string) desktopwire.DesktopError {
	t.Helper()
	var failure desktopwire.DesktopError
	count := 0
	for line := range strings.SplitSeq(stderr, "\n") {
		if data, ok := strings.CutPrefix(line, "openvaala-envd-error: "); ok {
			count++
			if err := json.Unmarshal([]byte(data), &failure); err != nil {
				t.Fatal(err)
			}
		}
	}
	if count != 1 {
		t.Fatalf("wanted one structured error, got %q", stderr)
	}
	return failure
}

func TestDesktopPipePreservesProtocolError(t *testing.T) {
	for _, tc := range []struct {
		name string
		ack  uint64
	}{
		{"skipped_ack", 2},
		{"stale_ack", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for range 20 {
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				pixels, err := frame.New(16, 16, 0)
				require.NoError(t, err)
				source, err := memory.New(pixels)
				require.NoError(t, err)
				host, viewer := net.Pipe()
				stop := context.AfterFunc(ctx, func() { viewer.Close() })
				done := make(chan error, 1)
				server := session.NewServer(source, session.ServerConfig{TrustedStream: true, AllowJPEG: true, Hybrid: &session.AdaptiveVideoPolicy{}})
				go func() { done <- runDesktopPipe(ctx, server, host, host) }()
				writer := &desktopwire.Writer{Out: viewer}
				reader := &desktopwire.ControlReader{In: viewer}
				// 1. 通过真实桌面管道协商使用可靠画面 ACK 的旧版预览格式。
				var hello [60]byte
				hello[0], hello[11] = 1, 48
				copy(hello[12:], "GDS1")
				binary.BigEndian.PutUint32(hello[16:], session.Version)
				binary.BigEndian.PutUint64(hello[44:], uint64(session.FeatureHybridVisual|session.FeatureVisualRaster|session.FeatureRetainedExact)|1<<37)
				binary.BigEndian.PutUint32(hello[52:], 256)
				binary.BigEndian.PutUint32(hello[56:], 65536)
				_, err = writer.Write(hello[:])
				require.NoError(t, err)
				_, err = io.ReadFull(reader, hello[:])
				require.NoError(t, err)
				var bind [28]byte
				bind[0], bind[11] = 6, 16
				_, err = writer.Write(bind[:])
				require.NoError(t, err)
				// 2. 同段尾部还留一个字节，让转发端在会话关闭时遇到 closed pipe。
				var badACK [21]byte
				badACK[0], badACK[11] = 7, 8
				binary.BigEndian.PutUint64(badACK[12:], tc.ack)
				_, err = writer.Write(badACK[:])
				require.NoError(t, err)
				select {
				case err = <-done:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				require.ErrorIs(t, err, session.ErrProtocol)
				require.ErrorContains(t, err, fmt.Sprintf("host.visual_ack expected=1 received=%d", tc.ack))
				if stop() {
					viewer.Close()
				}
				cancel()
				source.Close()
				if i := tc.ack; i == 2 {
					t.Log(err)
				}
			}
		})
	}
}
