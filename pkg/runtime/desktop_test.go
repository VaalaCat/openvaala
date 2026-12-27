package runtime

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"image"
	"image/color"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/VaalaCat/openvaala/internal/desktopwire"

	"github.com/VaalaCat/go-desktop/backend/memory"
	desktop "github.com/VaalaCat/go-desktop/desktop"
	"github.com/VaalaCat/go-desktop/frame"
	"github.com/VaalaCat/go-desktop/protocol/rfb"
	"github.com/VaalaCat/go-desktop/protocol/session"
	"github.com/VaalaCat/openvaala/internal/vnctest"
	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/executor"
	"github.com/VaalaCat/openvaala/pkg/workspace"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

func TestSSHDesktopHostVersion(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("SSH 桌面只支持 Linux 和 macOS 目标")
	}
	for _, shell := range []string{"sh", "bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			if _, err := exec.LookPath(shell); err != nil {
				t.Skipf("%s not installed", shell)
			}
			for _, tc := range []struct{ name, probe, version string }{
				{"new envd", "echo 'openvaala-envd version v0.11.5'; exit 0", "v0.11.5"},
				{"old envd", "echo 'unknown flag: --version' >&2; exit 1", ""},
			} {
				t.Run(tc.name, func(t *testing.T) {
					home := filepath.Join(t.TempDir(), "the user's home")
					path := filepath.Join(home, ".local", "bin", "openvaala-envd")
					require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
					require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\nif [ \"$1\" = --version ]; then "+tc.probe+"; fi\nprintf '%s\\n' \"$@\"\n"), 0700))
					request, err := getDesktopProcessRequest(defs.ExecutorKindSSH, 20)
					require.NoError(t, err)
					// SSH 登录 shell 解析外层命令，内层命令由 Bash 解析。
					script := "bash -c " + workspace.QuoteShellWord(request.Command)
					encoded := base64.StdEncoding.EncodeToString([]byte(script))
					cmd := exec.CommandContext(t.Context(), shell, "-lc", "bash -c 'eval \"$(echo "+encoded+" | base64 -d)\"'")
					cmd.Env = append(os.Environ(), "HOME="+home)
					var stderr bytes.Buffer
					cmd.Stderr = &stderr
					out, err := cmd.Output()
					require.NoError(t, err, stderr.String())
					require.Equal(t, "envd\ndesktop\nstdio\n--session-version\n20\n", string(out))
					resolved, err := filepath.EvalSymlinks(path)
					require.NoError(t, err)
					require.Equal(t, desktopwire.ProcessVersionPrefix+tc.version+"\t"+resolved+"\n", stderr.String())
				})
			}
		})
	}
}

// desktopDialWorkspace 只接受拨 address，实际连到 target。
type desktopDialWorkspace struct {
	workspace.Workspace
	address, target string
	// wrap 非 nil 时包住拨出的连接。
	wrap           func(net.Conn) net.Conn
	closeTransport func() error
}

// Dial 核对地址后连到 target。
func (w *desktopDialWorkspace) Dial(ctx context.Context, network, address string) (net.Conn, error) {
	// 1. 地址不对时拒绝。
	if address != w.address {
		return nil, fmt.Errorf("unexpected address %q", address)
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, network, w.target)
	if err != nil || w.wrap == nil {
		return conn, err
	}
	return w.wrap(conn), nil
}

// Close 释放模拟的 SSH 底层连接。
func (w *desktopDialWorkspace) Close() error {
	if w.closeTransport != nil {
		return w.closeTransport()
	}
	return nil
}

// desktopSSHExecutor 是返回假工作区的 ssh Executor。
type desktopSSHExecutor struct {
	definition *defs.ExecutorDefinition
	workspace  *desktopDialWorkspace
}

// GetDefinition 返回定义。
func (e *desktopSSHExecutor) GetDefinition() *defs.ExecutorDefinition { return e.definition }

// NewWorkspace 返回假工作区。
func (e *desktopSSHExecutor) NewWorkspace(context.Context, *executor.NewWorkspaceRequest) (workspace.Workspace, error) {
	return e.workspace, nil
}

// expectUpdateRequest 等假 server 收到下一条画面请求。
func expectUpdateRequest(t *testing.T, server *vnctest.Server, isIncremental bool, width, height int) {
	t.Helper()
	// 1. 最多等 5 秒。
	want := vnctest.Event{Kind: vnctest.EventUpdateRequest, IsIncremental: isIncremental, Width: width, Height: height}
	select {
	case event := <-server.Events():
		if event != want {
			t.Fatalf("event = %+v, want %+v", event, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("no update request, want %+v", want)
	}
}

// faultyDesktopConn 模拟只能靠独占工作区关闭解开的 SSH 通道。
type faultyDesktopConn struct {
	net.Conn
	isBlocking atomic.Bool
	// blocked 在有写操作开始阻塞时收到信号。
	blocked   chan struct{}
	closed    chan struct{}
	closeOnce sync.Once
}

// Write 按故障开关处理。
func (c *faultyDesktopConn) Write(data []byte) (int, error) {
	// 1. 模拟卡住的 SSH 写入。
	if c.isBlocking.Load() {
		select {
		case c.blocked <- struct{}{}:
		default:
		}
		<-c.closed
		return 0, net.ErrClosed
	}
	return c.Conn.Write(data)
}

// Close 等待工作区释放底层传输。
func (c *faultyDesktopConn) Close() error {
	// 1. SSH 通道本身不能解除阻塞。
	<-c.closed
	return net.ErrClosed
}

// abortTransport 断开 SSH 底层并释放通道。
func (c *faultyDesktopConn) abortTransport() {
	c.closeOnce.Do(func() {
		if c.Conn != nil {
			_ = c.Conn.Close()
		}
		close(c.closed)
	})
}

// TestRunDesktop 检查真实 GDS1 客户端的画面和输入，以及无法接入时的错误。
func TestRunDesktop(t *testing.T) {
	const password = "vnc-secret-do-not-report"
	for _, tt := range []struct {
		name                                            string
		kind                                            defs.ExecutorKind
		version                                         uint32
		useVNC                                          bool
		forwardVNC, blockWrite, detach, cancelHandshake bool
		oldHostOnly                                     bool
		disable                                         bool
		password                                        string
		wantCode                                        desktopwire.DesktopErrorCode
		wantCause                                       string
		failBeforeFrame, truncateRequest, disconnectVNC bool
	}{
		{name: "VNC 优先于禁止执行的本机", kind: defs.ExecutorKindLocal, useVNC: true, disable: true, password: password, version: session.Version},
		{name: "SSH 转发 VNC 后底层失联", kind: defs.ExecutorKindSSH, useVNC: true, forwardVNC: true, password: password, version: session.Version, wantCode: desktopwire.DesktopErrorConnectionLost},
		{name: "SSH 写入阻塞后释放独占工作区", kind: defs.ExecutorKindSSH, useVNC: true, forwardVNC: true, blockWrite: true, password: password, version: session.Version, wantCode: desktopwire.DesktopErrorConnectionLost},
		{name: "取消接入时释放 Ctrl", kind: defs.ExecutorKindLocal, useVNC: true, detach: true, password: password, version: session.Version},
		{name: "松开 Ctrl 写入阻塞时也能退出", kind: defs.ExecutorKindSSH, useVNC: true, forwardVNC: true, detach: true, blockWrite: true, password: password, version: session.Version},
		{name: "取消未完成的 VNC 握手", kind: defs.ExecutorKindLocal, cancelHandshake: true, version: session.Version},
		{name: "VNC 密码不对", kind: defs.ExecutorKindLocal, useVNC: true, password: "wrong-private-password", version: session.Version, wantCode: desktopwire.DesktopErrorPasswordRejected},
		{name: "VNC 版本不同", kind: defs.ExecutorKindLocal, useVNC: true, password: password, version: session.Version + 1, wantCode: desktopwire.DesktopErrorVersionMismatch},
		{name: "VNC 首帧前返回协议错误", kind: defs.ExecutorKindLocal, failBeforeFrame: true, version: session.Version, wantCode: desktopwire.DesktopErrorConnectFailed, wantCause: "rfb: unsupported server message 255"},
		{name: "面板首帧后截断请求", kind: defs.ExecutorKindLocal, useVNC: true, password: password, truncateRequest: true, version: session.Version, wantCode: desktopwire.DesktopErrorConnectionLost, wantCause: "unexpected EOF"},
		{name: "VNC 首帧后断开", kind: defs.ExecutorKindLocal, disconnectVNC: true, version: session.Version, wantCode: desktopwire.DesktopErrorConnectionLost, wantCause: "EOF"},
		{name: "SSH 不可达", kind: defs.ExecutorKindSSH, version: session.Version, wantCode: desktopwire.DesktopErrorConnectFailed, wantCause: "connection refused"},
		{name: "SSH 只有旧 openvaala", kind: defs.ExecutorKindSSH, version: session.Version, oldHostOnly: true, wantCode: desktopwire.DesktopErrorEnvdMissing},
		{name: "本机禁执行", kind: defs.ExecutorKindLocal, disable: true, version: session.Version, wantCode: desktopwire.DesktopErrorNotSupported},
		{name: "virtual", kind: defs.ExecutorKindVirtual, version: session.Version, wantCode: desktopwire.DesktopErrorNotSupported},
		{name: "没有指定的 Executor", version: session.Version, wantCode: desktopwire.DesktopErrorNotSupported},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// 1. 各分支使用独立配置与上下文。
			if tt.oldHostOnly && goruntime.GOOS == "windows" {
				t.Skip("the local SSH fixture uses a POSIX shell and a shebang executable")
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			localDefinition := &defs.ExecutorDefinition{ID: defs.LocalExecutorID, Kind: defs.ExecutorKindLocal, WorkspaceDirectory: t.TempDir(), DisableLocalExec: tt.disable}
			var upstream *vnctest.Server
			if tt.useVNC {
				upstream = vnctest.NewServer(t, vnctest.ServerOpt{Width: 32, Height: 24, Password: password, EnableResize: true})
				upstream.Fill(image.Rect(0, 0, 32, 24), color.RGBA{R: 20, G: 20, B: 20, A: 255})
				localDefinition.Desktop = &defs.DesktopConfig{VNCAddress: upstream.Address(), VNCPassword: tt.password}
			}
			var disconnectVNC context.CancelFunc
			if tt.failBeforeFrame || tt.disconnectVNC {
				address, disconnect := serveDesktopFailureVNC(t, ctx, tt.failBeforeFrame)
				disconnectVNC = disconnect
				localDefinition.Desktop = &defs.DesktopConfig{VNCAddress: address}
			}
			var listener net.Listener
			if tt.cancelHandshake {
				var err error
				listener, err = net.Listen("tcp", "127.0.0.1:0")
				require.NoError(t, err)
				defer listener.Close()
				localDefinition.Desktop = &defs.DesktopConfig{VNCAddress: listener.Addr().String()}
			}
			executors := []executor.Executor{executor.NewLocalExecutor(localDefinition), &desktopAvailabilityExecutor{definition: &defs.ExecutorDefinition{ID: "virtual", Kind: defs.ExecutorKindVirtual}}}
			executorID := string(tt.kind)
			var lostTransport *faultyDesktopConn
			var workspaceCloses atomic.Int32
			var oldHostStarted string
			switch tt.kind {
			case defs.ExecutorKindLocal:
				executorID = "" // 覆盖默认 local。
			case defs.ExecutorKindSSH:
				definition := &defs.ExecutorDefinition{ID: executorID, Kind: defs.ExecutorKindSSH, WorkspaceDirectory: "/", Capabilities: []defs.ExecutorCapability{defs.ExecutorCapabilityDesktop}}
				if tt.forwardVNC {
					lostTransport = &faultyDesktopConn{closed: make(chan struct{}), blocked: make(chan struct{}, 1)}
					defer lostTransport.abortTransport()
					definition.Desktop = &defs.DesktopConfig{VNCAddress: "vnc:5900", VNCPassword: tt.password}
					ws := &desktopDialWorkspace{address: "vnc:5900", target: upstream.Address(), wrap: func(conn net.Conn) net.Conn {
						lostTransport.Conn = conn
						return lostTransport
					}, closeTransport: func() error {
						workspaceCloses.Add(1)
						lostTransport.abortTransport()
						return nil
					}}
					executors = append(executors, &desktopSSHExecutor{definition: definition, workspace: ws})
					break
				}
				if tt.oldHostOnly {
					root := t.TempDir()
					bin := filepath.Join(root, ".local", "bin")
					require.NoError(t, os.MkdirAll(bin, 0700))
					oldHostStarted = filepath.Join(root, "old-host-started")
					oldExecutable := "#!/bin/sh\n: > " + workspace.QuoteShellWord(oldHostStarted) + "\nexit 1\n"
					require.NoError(t, os.WriteFile(filepath.Join(bin, "openvaala"), []byte(oldExecutable), 0700))
					ws, err := workspace.NewLocalWorkspace(workspace.NewLocalWorkspaceOpt(root).WithEnvironment([]string{"HOME=" + root, "PATH=" + bin}))
					require.NoError(t, err)
					definition.WorkspaceDirectory = root
					executors = append(executors, &desktopSSHExecutor{definition: definition, workspace: &desktopDialWorkspace{Workspace: ws}})
					break
				}
				listener, err := net.Listen("tcp", "127.0.0.1:0")
				require.NoError(t, err)
				address := listener.Addr().String()
				require.NoError(t, listener.Close())
				_, key, err := ed25519.GenerateKey(rand.Reader)
				require.NoError(t, err)
				keyBlock, err := ssh.MarshalPrivateKey(key, "runtime test identity")
				require.NoError(t, err)
				identity := filepath.Join(t.TempDir(), "key")
				require.NoError(t, os.WriteFile(identity, pem.EncodeToMemory(keyBlock), 0600))
				executors = append(executors, executor.NewSSHExecutor(executor.NewSSHExecutorOpt(definition, "test@"+address, identity)))
			case "":
				executorID = "missing"
			}

			rt := newDesktopTestRuntime(executors...)
			panel, stream := net.Pipe()
			defer panel.Close()
			result := make(chan error, 1)
			go func() {
				result <- rt.RunDesktop(ctx, &AttachDesktopParams{ExecutorID: executorID, ProtocolVersion: tt.version}, stream, nil)
			}()
			defer func() {
				cancel()
				_ = panel.Close()
				<-result
			}()

			if tt.cancelHandshake {
				require.NoError(t, listener.(*net.TCPListener).SetDeadline(time.Now().Add(time.Second)))
				upstreamConn, err := listener.Accept()
				require.NoError(t, err)
				defer upstreamConn.Close()
				cancel()
				select {
				case err := <-result:
					result <- err
					require.ErrorContains(t, err, "context canceled")
				case <-time.After(time.Second):
					t.Fatal("握手取消后没有及时退出")
				}
				return
			}

			// 2. 错误需要保留可显示的原因，不含凭证。
			expectFailure := func() {
				t.Helper()
				var desktopError *desktopwire.DesktopError
				select {
				case err := <-result:
					result <- err
					require.ErrorAs(t, err, &desktopError)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				require.Equal(t, tt.wantCode, desktopError.Code)
				if tt.disconnectVNC {
					// 上游关闭时有未读的画面请求，TCP 也可能返回连接重置。
					cause := `EOF|connection reset by peer`
					if goruntime.GOOS == "windows" {
						cause = `(?i)EOF|connection reset by peer|forcibly closed by the remote host`
					}
					require.Regexp(t, cause, desktopError.Message)
				} else if tt.wantCause == "connection refused" && goruntime.GOOS == "windows" {
					require.Regexp(t, `(?i)connection refused|actively refused it`, desktopError.Message)
				} else if tt.wantCause != "" {
					require.Contains(t, desktopError.Message, tt.wantCause)
				}
				require.NotContains(t, desktopError.Message, password)
				require.NotContains(t, desktopError.Message, "wrong-private-password")
				if tt.oldHostOnly {
					require.Equal(t, "openvaala-envd not found", desktopError.Message)
					require.Equal(t, defs.GetEnvdInstallCommand(defs.GetBuildVersion()), desktopError.InstallCommand)
					require.NoFileExists(t, oldHostStarted)
				}
			}
			if tt.wantCode != "" && !tt.truncateRequest && !tt.disconnectVNC && !tt.forwardVNC {
				expectFailure()
				return
			}

			// 3. 读首帧与变化帧，核对 GDS1 送到 VNC 的输入和改尺寸请求。
			client, err := session.Connect(ctx, panel, session.ClientConfig{TrustedStream: true,
				Requested: session.FeatureFrames | session.FeatureInput | session.FeatureClipboard | session.FeatureResize})
			require.NoError(t, err)
			defer client.Close()
			first, err := client.NextFrame(ctx)
			require.NoError(t, err)
			require.Equal(t, image.Rect(0, 0, 32, 24), first.Buffer.Bounds())
			if tt.truncateRequest {
				// 发出 GDS1 请求头的第一个字节，并在服务端读齐前断开。
				_, err := panel.Write([]byte{2})
				require.NoError(t, err)
				require.NoError(t, panel.Close())
				expectFailure()
				return
			}
			if tt.disconnectVNC {
				disconnectVNC()
				expectFailure()
				return
			}
			require.True(t, client.Features().Has(session.FeatureResize))
			require.Equal(t, []byte{20, 20, 20, 255}, first.Buffer.Pix[:4])
			upstream.Fill(image.Rect(0, 0, 8, 8), color.RGBA{R: 80, G: 80, B: 80, A: 255})
			second, err := client.NextFrame(ctx)
			require.NoError(t, err)
			require.Greater(t, second.Sequence, first.Sequence)
			require.Equal(t, []byte{80, 80, 80, 255}, second.Buffer.Pix[:4])
			require.Equal(t, []byte{20, 20, 20, 255}, first.Buffer.Pix[:4])
			require.NoError(t, client.Input(ctx, desktop.Event{Kind: desktop.Key, Keysym: 'a', Down: true}))
			expectVNCTestEvent(t, ctx, upstream, vnctest.Event{Kind: vnctest.EventKey, Keysym: 'a', IsDown: true})
			require.NoError(t, client.SetClipboard(ctx, desktop.ClipboardContent{Text: "to VNC"}))
			expectVNCTestEvent(t, ctx, upstream, vnctest.Event{Kind: vnctest.EventClipboard, Text: "to VNC"})
			payload := []byte("从 VNC 来")
			upstream.SendRaw(append(binary.BigEndian.AppendUint32([]byte{3, 0, 0, 0}, uint32(len(payload))), payload...))
			for {
				clipboard, err := client.Clipboard(ctx)
				require.NoError(t, err)
				if clipboard.Content.Text == string(payload) {
					break
				}
				select {
				case <-client.ClipboardUpdates():
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			resized := make(chan error, 1)
			go func() { resized <- client.ResizeDesktop(ctx, image.Pt(38, 28)) }()
			expectVNCTestEvent(t, ctx, upstream, vnctest.Event{Kind: vnctest.EventResize, Width: 38, Height: 28})
			upstream.SendRects(vncLayoutRect(1, 38, 28))
			require.NoError(t, <-resized)
			third, err := client.NextFrame(ctx)
			require.NoError(t, err)
			require.Equal(t, image.Rect(0, 0, 38, 28), third.Buffer.Bounds())

			if tt.detach {
				// 4. 在 Ctrl 按下后模拟服务端 detach，先取消入参上下文。
				const ctrl = 0xffe3
				require.NoError(t, client.Input(ctx, desktop.Event{Kind: desktop.Key, Keysym: ctrl, Down: true}))
				expectVNCTestEvent(t, ctx, upstream, vnctest.Event{Kind: vnctest.EventKey, Keysym: ctrl, IsDown: true})
				if tt.blockWrite {
					lostTransport.isBlocking.Store(true)
				}
				cancel()
				waitCtx, stop := context.WithTimeout(t.Context(), 2*time.Second)
				defer stop()
				if tt.blockWrite {
					select {
					case <-lostTransport.blocked:
					case <-waitCtx.Done():
						t.Fatal("没有尝试发送阻塞的松键消息")
					}
				} else {
					// 已经按下的普通键也会释放；只检查 Ctrl 的松开。
					for {
						select {
						case event := <-upstream.Events():
							if event.Kind != vnctest.EventKey || event.Keysym != ctrl {
								continue
							}
							require.False(t, event.IsDown)
						case <-waitCtx.Done():
							t.Fatal("VNC 没有收到 Ctrl 松开")
						}
						break
					}
				}
				select {
				case err := <-result:
					result <- err
				case <-waitCtx.Done():
					if lostTransport != nil {
						lostTransport.abortTransport()
					}
					t.Fatal("detach 后没有及时退出")
				}
				return
			}

			// 4. 模拟断网或取消卡住的写入，检查独占工作区只关闭一次。
			if lostTransport != nil {
				if tt.blockWrite {
					lostTransport.isBlocking.Store(true)
					require.NoError(t, client.Input(ctx, desktop.Event{Kind: desktop.Key, Keysym: 'b', Down: true}))
					select {
					case <-lostTransport.blocked:
					case <-ctx.Done():
						t.Fatal("VNC 写入没有阻塞")
					}
					cancel()
				} else {
					lostTransport.abortTransport()
				}
				select {
				case err := <-result:
					result <- err
					var desktopError *desktopwire.DesktopError
					require.ErrorAs(t, err, &desktopError)
					require.Equal(t, tt.wantCode, desktopError.Code)
				case <-time.After(3 * time.Second):
					lostTransport.abortTransport()
					t.Fatal("Runtime 未及时关闭独占工作区")
				}
				require.EqualValues(t, 1, workspaceCloses.Load())
				return
			}
			require.NoError(t, client.Close())
			require.NoError(t, upstream.WaitClosed(ctx))
			select {
			case err := <-result:
				result <- err
				require.NoError(t, err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		})
	}
}

// serveDesktopFailureVNC 启动可在首帧前发协议错误或主动断开的 VNC 服务端。
func serveDesktopFailureVNC(t *testing.T, ctx context.Context, failBeforeFrame bool) (string, context.CancelFunc) {
	t.Helper()
	// 1. 在独立端口接受一条连接，结束测试时关停监听与服务任务。
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	pixels, err := frame.New(32, 24, 0)
	require.NoError(t, err)
	capture, err := memory.NewOwned(pixels)
	require.NoError(t, err)
	serverCtx, disconnect := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		var source desktop.Source = capture
		if failBeforeFrame {
			source = &desktopFirstFrameFailureSource{Source: source, peer: conn}
		}
		_ = rfb.NewServer(source, rfb.ServerConfig{AllowNone: true}).ServeConn(serverCtx, conn)
	}()
	t.Cleanup(func() {
		disconnect()
		_ = listener.Close()
		<-done
		_ = capture.Close()
	})
	return listener.Addr().String(), disconnect
}

// desktopFirstFrameFailureSource 允许握手读取尺寸，在首个画面请求时发送 RFB 协议错误。
type desktopFirstFrameFailureSource struct {
	desktop.Source
	peer           io.Writer
	hasInitialSize bool
}

func (s *desktopFirstFrameFailureSource) Snapshot(ctx context.Context) (frame.Frame, <-chan struct{}, error) {
	// 1. 首次读取给握手用；下一次以未知消息替代像素更新。
	if !s.hasInitialSize {
		s.hasInitialSize = true
		return s.Source.Snapshot(ctx)
	}
	_, _ = s.peer.Write([]byte{255})
	return frame.Frame{}, nil, errors.New("first frame fixture sent an invalid message")
}

// TestLateDesktopSize 检查首屏后才广告的 EDS 不会改变已经协商的 GDS1 功能。
func TestLateDesktopSize(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	upstream := vnctest.NewServer(t, vnctest.ServerOpt{Width: 32, Height: 24})
	upstream.Fill(image.Rect(0, 0, 32, 24), color.RGBA{A: 255})
	local := executor.NewLocalExecutor(&defs.ExecutorDefinition{ID: defs.LocalExecutorID, Kind: defs.ExecutorKindLocal, WorkspaceDirectory: t.TempDir()})
	local.GetDefinition().Desktop = &defs.DesktopConfig{VNCAddress: upstream.Address()}

	rt := newDesktopTestRuntime(local)
	panel, stream := net.Pipe()
	defer panel.Close()
	finished := make(chan error, 1)
	go func() {
		finished <- rt.RunDesktop(ctx, &AttachDesktopParams{ProtocolVersion: session.Version}, stream, nil)
	}()
	defer func() { cancel(); <-finished }()
	client, err := session.Connect(ctx, panel, session.ClientConfig{TrustedStream: true, Requested: session.FeatureFrames | session.FeatureResize})
	require.NoError(t, err)
	defer client.Close()
	first, err := client.NextFrame(ctx)
	require.NoError(t, err)
	require.False(t, client.Features().Has(session.FeatureResize))
	expectUpdateRequest(t, upstream, false, 32, 24)
	expectUpdateRequest(t, upstream, true, 32, 24)
	upstream.SendRects(vncLayoutRect(0, 32, 24))
	expectUpdateRequest(t, upstream, true, 32, 24)
	upstream.Fill(image.Rect(0, 0, 4, 4), color.RGBA{R: 80, G: 80, B: 80, A: 255})
	second, err := client.NextFrame(ctx)
	require.NoError(t, err)
	require.Greater(t, second.Sequence, first.Sequence)
	require.Equal(t, []byte{80, 80, 80, 255}, second.Buffer.Pix[:4])
	require.ErrorIs(t, client.ResizeDesktop(ctx, image.Pt(38, 28)), session.ErrUnsupported)
}

// expectVNCTestEvent 等 VNC 收到指定动作，期间忽略自动画面请求。
func expectVNCTestEvent(t *testing.T, ctx context.Context, server *vnctest.Server, want vnctest.Event) {
	t.Helper()
	// 1. 自动增量请求可夹在输入消息之间。
	for {
		select {
		case event := <-server.Events():
			if event.Kind != vnctest.EventUpdateRequest {
				require.Equal(t, want, event)
				return
			}
		case <-ctx.Done():
			t.Fatalf("waiting for VNC event %+v: %v", want, ctx.Err())
		}
	}
}

// vncLayoutRect 构造单屏 EDS 通知或成功回复。
func vncLayoutRect(reason, width, height int) vnctest.Rect {
	// 1. 发送与假服务端首个布局相同的屏幕 ID。
	layout := binary.BigEndian.AppendUint16([]byte{1, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 0}, uint16(width))
	layout = binary.BigEndian.AppendUint16(layout, uint16(height))
	layout = binary.BigEndian.AppendUint32(layout, 0)
	return vnctest.Rect{X: reason, Width: width, Height: height, Encoding: vnctest.EncodingExtendedDesktopSize, Data: layout}
}

// TestDesktopAvailability 检查只按配置列出桌面入口，不建立连接。
// desktopAvailabilityExecutor 只提供列表所需的静态定义。
type desktopAvailabilityExecutor struct {
	definition *defs.ExecutorDefinition
}

func (e *desktopAvailabilityExecutor) GetDefinition() *defs.ExecutorDefinition { return e.definition }

func (e *desktopAvailabilityExecutor) NewWorkspace(context.Context, *executor.NewWorkspaceRequest) (workspace.Workspace, error) {
	panic("listing desktop availability must not open a workspace")
}

// newDesktopTestRuntime 装配桌面和 Executor 列表使用的定义。
func newDesktopTestRuntime(executors ...executor.Executor) *runtimeImpl {
	rt := &runtimeImpl{}
	rt.definitions.Store(&runtimeDefinitions{conversationDefinitions: &conversation.ConversationDefinitions{Executors: executor.NewConfigExecutorProvider(executors)}})
	return rt
}
