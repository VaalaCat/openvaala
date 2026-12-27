package e2e

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	goruntime "runtime"
	"strings"
	"testing"
	"time"

	"github.com/VaalaCat/go-desktop/backend/memory"
	"github.com/VaalaCat/go-desktop/desktop"
	"github.com/VaalaCat/go-desktop/frame"
	"github.com/VaalaCat/go-desktop/protocol/session"
	"github.com/VaalaCat/go-desktop/transport/stdio"
	"github.com/VaalaCat/openvaala/internal/desktopwire"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/internal/vnctest"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/workspace"
	"github.com/stretchr/testify/require"
)

// TestRemoteDesktopServe 通过真实 serve 和 GDS1 客户端接入本机、VNC 与 SSH 桌面。
func TestRemoteDesktopServe(t *testing.T) {
	if os.Getenv("OV_E2E_TOUCH_HOST") == "1" {
		os.Exit(runDesktopTouchHost())
	}
	for _, name := range []string{"local", "vnc", "ssh", "touch"} {
		t.Run(name, func(t *testing.T) {
			// 1. 为每种桌面启动独立的 serve。
			bin := os.Getenv("OV_DESKTOP_E2E_BIN")
			server := filepath.Join(bin, "openvaala")
			if name == "ssh" && os.Getenv("OV_DESKTOP_E2E_PORT") == "" {
				t.Skip("run testdata/remote-desktop/ssh.sh for real SSH")
			}
			if bin == "" {
				server = buildOpenVaala(t)
			}
			if name == "local" {
				if goruntime.GOOS != "linux" {
					t.Skip("requires Linux Xvfb")
				}
				for _, name := range []string{"Xvfb", "xsetroot"} {
					_, err := exec.LookPath(name)
					require.NoError(t, err, "install %s for the local desktop test", name)
				}
				startDesktopE2EXvfb(t)
				if bin == "" {
					host := filepath.Join(filepath.Dir(server), "openvaala-envd")
					out, err := exec.CommandContext(t.Context(), "go", "build", "-o", host, "../../cmd/openvaala-envd").CombinedOutput()
					require.NoError(t, err, "%s", out)
				}
			}
			config := writeE2EConfig(t, newE2EModel(t).server.URL)
			var touchLog string
			if name == "touch" {
				touchLog = setupDesktopTouchHost(t, config)
			}
			if name == "ssh" {
				path := filepath.Join(filepath.Dir(config), "executors", "desktop-ssh.yaml")
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
				require.NoError(t, os.WriteFile(path, []byte("id: desktop-ssh\nkind: ssh\ndescription: Desktop test\nworkspace_directory: /home/test\nssh:\n  address: test@127.0.0.1:"+os.Getenv("OV_DESKTOP_E2E_PORT")+"\n  identity_file: "+os.Getenv("OV_DESKTOP_E2E_KEY")+"\n"), 0600))
			}
			startE2EServe(t, server, config)
			client, _ := newE2ERuntimeClient(t, config)
			waitWorldConnection(t, client)
			go func() {
				for range client.Events() {
				}
			}()
			ctx, cancel := context.WithTimeout(t.Context(), e2eTimeout)
			defer cancel()
			switch name {
			case "local":
				checkDesktopReattach(t, ctx, client, "local", image.Pt(1920, 1080), image.Pt(32, 32), color.RGBA{0x28, 0x40, 0x60, 255})
				checkDesktopPictureControls(t, ctx, client, true)
			case "vnc":
				vnc := vnctest.NewServer(t, vnctest.ServerOpt{Width: 640, Height: 400})
				fill := color.RGBA{23, 59, 111, 255}
				vnc.Fill(image.Rect(0, 0, 640, 400), fill)
				_, err := client.SetLocalDesktop(ctx, &defs.DesktopConfig{VNCAddress: vnc.Address()})
				require.NoError(t, err)
				checkDesktopReattach(t, ctx, client, "local", image.Pt(640, 400), image.Pt(32, 32), fill)
				checkDesktopPictureControls(t, ctx, client, false)
			case "ssh":
				testRemoteDesktopSSH(t, client)
			case "touch":
				checkDesktopTouchFrames(t, ctx, client, touchLog)
			}
		})
	}
}

// checkDesktopPictureControls 在同一次连接中改变传输尺寸和画质。
func checkDesktopPictureControls(t *testing.T, ctx context.Context, client runtimeclient.Client, canSize bool) {
	t.Helper()
	lanes, err := client.AttachDesktop(ctx, "local", nil)
	require.NoError(t, err)
	defer lanes.Control.Close()
	peer, err := session.ConnectLanes(ctx, lanes.Lanes, session.ClientConfig{TrustedStream: true,
		Requested: session.FeatureFrames | session.FeatureVisualRaster | session.FeatureHybridVisual | session.FeatureOutputSize | session.FeaturePictureLatency,
	})
	require.NoError(t, err)
	defer peer.Close()
	require.Equal(t, canSize, peer.Features().Has(session.FeatureOutputSize))
	require.True(t, peer.Features().Has(session.FeaturePictureLatency))
	visual, err := peer.NextVisual(ctx)
	require.NoError(t, err)
	original := visual.Size()
	for _, tc := range []struct {
		percent int
		latency time.Duration
	}{{75, 60 * time.Millisecond}, {50, 0}, {100, 120 * time.Millisecond}} {
		require.NoError(t, peer.SetPictureLatency(ctx, tc.latency))
		if canSize {
			require.NoError(t, peer.SetOutputSize(ctx, tc.percent, image.Point{}))
			want := original.Mul(tc.percent).Div(100)
			for visual.Size() != want {
				visual, err = peer.NextVisual(ctx)
				require.NoError(t, err)
			}
			require.True(t, visual.Reset)
		}
	}
}

// setupDesktopTouchHost 将可记录触点的宿主装进临时 SSH 工作区。
func setupDesktopTouchHost(t *testing.T, config string) string {
	t.Helper()
	home := t.TempDir()
	address, identity := startExternalTestSSH(t, home)
	bin := filepath.Join(home, ".local", "bin")
	require.NoError(t, os.MkdirAll(bin, 0700))
	testBin, err := os.Executable()
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(bin, "openvaala-envd"), []byte("#!/bin/sh\n[ \"$1\" != --version ] || exit 1\nOV_E2E_TOUCH_HOST=1 exec "+workspace.QuoteShellWord(testBin)+" -test.run '^TestRemoteDesktopServe$'\n"), 0700))
	path := filepath.Join(filepath.Dir(config), "executors", "desktop-touch.yaml")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
	require.NoError(t, os.WriteFile(path, fmt.Appendf(nil, "id: desktop-touch\nkind: ssh\ndescription: Touch fixture\nworkspace_directory: %q\nssh:\n  address: %q\n  identity_file: %q\n", home, address, identity), 0600))
	return filepath.Join(home, "touch.jsonl")
}

// checkDesktopTouchFrames 验证两根手指经 serve 与 SSH 到达 GDS1 宿主。
func checkDesktopTouchFrames(t *testing.T, ctx context.Context, client runtimeclient.Client, log string) {
	t.Helper()
	lanes, err := client.AttachDesktop(ctx, "desktop-touch", nil)
	require.NoError(t, err)
	defer lanes.Control.Close()
	peer, err := session.ConnectLanes(ctx, lanes.Lanes, session.ClientConfig{TrustedStream: true, Requested: session.FeatureFrames | session.FeatureTouch | session.FeatureInput | session.FeatureHybridVisual})
	require.NoError(t, err)
	defer peer.Close()
	visual, err := peer.NextVisual(ctx)
	require.NoError(t, err)
	info, err := peer.Digitizer(ctx, visual.Sequence())
	require.NoError(t, err)
	require.EqualValues(t, 2, info.Capabilities.MaxTouches)
	var want []desktop.TouchFrame
	for _, tc := range []struct {
		phase       desktop.ContactPhase
		left, right image.Point
	}{
		{desktop.ContactDown, image.Pt(20, 30), image.Pt(80, 30)},
		{desktop.ContactMove, image.Pt(10, 25), image.Pt(100, 40)},
		{desktop.ContactUp, image.Pt(10, 25), image.Pt(100, 40)},
	} {
		update := desktop.TouchFrame{Geometry: info.Geometry, Contacts: []desktop.TouchContact{
			{ID: 1, Phase: tc.phase, Position: tc.left}, {ID: 2, Phase: tc.phase, Position: tc.right},
		}}
		require.NoError(t, peer.Touch(ctx, update))
		want = append(want, update)
	}
	var got []desktop.TouchFrame
	desktopEventually(t, ctx, "双指触摸帧到达宿主", func() bool {
		raw, _ := os.ReadFile(log)
		lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
		if len(lines) != len(want) {
			return false
		}
		got = make([]desktop.TouchFrame, len(lines))
		for i, line := range lines {
			if json.Unmarshal([]byte(line), &got[i]) != nil {
				return false
			}
		}
		return true
	})
	require.Equal(t, want, got)
}

type desktopTouchHost struct {
	*memory.Desktop
	log *json.Encoder
}

func (*desktopTouchHost) PointerCapabilities() desktop.PointerCapabilities {
	return desktop.PointerCapabilities{MaxTouches: 2}
}
func (*desktopTouchHost) InputGeometry(context.Context) (desktop.InputGeometry, error) {
	return desktop.InputGeometry{Generation: 1, Size: image.Pt(120, 80)}, nil
}
func (h *desktopTouchHost) Touch(_ context.Context, update desktop.TouchFrame) error {
	return h.log.Encode(update)
}
func (*desktopTouchHost) ResetInput(context.Context) error { return nil }

// runDesktopTouchHost 在测试子进程的标准流上提供真实 GDS1 服务。
func runDesktopTouchHost() int {
	pixels, _ := frame.New(120, 80, 120*80)
	display, _ := memory.New(pixels)
	defer display.Close()
	log, err := os.Create("touch.jsonl")
	if err != nil {
		return 1
	}
	defer log.Close()
	reader := struct {
		io.Reader
		io.Closer
	}{&desktopwire.ControlReader{In: os.Stdin}, os.Stdin}
	writer := struct {
		io.Writer
		io.Closer
	}{&desktopwire.Writer{Out: os.Stdout}, os.Stdout}
	stream, err := stdio.New(reader, writer)
	if err != nil {
		return 1
	}
	host := &desktopTouchHost{Desktop: display, log: json.NewEncoder(log)}
	_ = session.NewServer(host, session.ServerConfig{TrustedStream: true, AllowInput: true}).ServeConn(context.Background(), stream)
	return 0
}

// startDesktopE2EXvfb 为本机验收启动独立的无窗口管理器 X Server。
func startDesktopE2EXvfb(t *testing.T) {
	t.Helper()
	// 1. 取 Xvfb 分配的显示号，不碰调用方已有桌面。
	r, w, err := os.Pipe()
	require.NoError(t, err)
	defer r.Close()
	server := exec.CommandContext(t.Context(), "Xvfb", "-displayfd", "3", "-screen", "0", "1920x1080x24", "-noreset", "-nolisten", "tcp")
	server.ExtraFiles = []*os.File{w}
	server.Stderr = os.Stderr
	err = server.Start()
	w.Close()
	require.NoError(t, err)
	t.Cleanup(func() { _ = server.Process.Kill(); _ = server.Wait() })
	require.NoError(t, r.SetReadDeadline(time.Now().Add(e2eTimeout)))
	display, err := bufio.NewReader(r).ReadString('\n')
	require.NoError(t, err)
	t.Setenv("DISPLAY", ":"+strings.TrimSpace(display))
	t.Setenv("XAUTHORITY", "")
	t.Setenv("WAYLAND_DISPLAY", "")
	out, err := exec.CommandContext(t.Context(), "xsetroot", "-solid", "#284060").CombinedOutput()
	require.NoError(t, err, "%s", out)
}

// connectDesktopE2E 协商仅无损画面的 GDS1 会话。
func connectDesktopE2E(ctx context.Context, client runtimeclient.Client, id string) (*session.Client, error) {
	// 1. 让握手读到服务端报告的启动错误。
	lanes, err := client.AttachDesktop(ctx, id, nil)
	if err != nil {
		return nil, err
	}
	return session.ConnectLanes(ctx, lanes.Lanes, session.ClientConfig{TrustedStream: true, HandshakeTimeout: 30 * time.Second, Requested: session.FeatureFrames | session.FeatureInput | session.FeatureTypeText | session.FeatureClipboard | session.FeatureResize})
}

// checkDesktopReattach 检查帧、普通 RPC 与重新接入共享同一个客户端连接。
func checkDesktopReattach(t *testing.T, ctx context.Context, client runtimeclient.Client, id string, size, point image.Point, want color.RGBA) {
	t.Helper()
	// 1. 每次都在拉取画面时交付普通 RPC。
	for range 2 {
		peer, err := connectDesktopE2E(ctx, client, id)
		require.NoError(t, err)
		defer peer.Close()
		listed := make(chan error, 1)
		go func() { _, err := client.ListExecutors(ctx); listed <- err }()
		checkDesktopVisual(t, ctx, peer, size, point, want)
		require.NoError(t, <-listed)
		require.NoError(t, peer.Close())
	}
}

// checkDesktopVisual 等到指定像素到达并核对尺寸。
func checkDesktopVisual(t *testing.T, ctx context.Context, peer *session.Client, size, point image.Point, want color.RGBA, previousSizes ...image.Point) {
	t.Helper()
	// 1. 画面变化可能排在已经请求的帧之后，持续读取到目标像素。
	for {
		visual, err := peer.NextVisual(ctx)
		require.NoError(t, err)
		if len(previousSizes) != 0 && visual.Size() == previousSizes[0] {
			continue
		}
		require.Equal(t, size, visual.Size())
		require.Equal(t, session.VisualLossless, visual.Mode)
		pixel := visual.Frame.Buffer.Row(point.Y, point.X, 1)
		if (color.RGBA{R: pixel[2], G: pixel[1], B: pixel[0], A: 255}) == want {
			return
		}
	}
}

// testRemoteDesktopSSH 在缺软件、安装、输入和断开的各阶段复用同一个 serve 客户端。
func testRemoteDesktopSSH(t *testing.T, client runtimeclient.Client) {
	t.Helper()
	const id = "desktop-ssh"
	const env = `desktop_env=$(~/.local/bin/openvaala-envd envd desktop env) && eval "$desktop_env" && `
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Minute)
	defer cancel()
	remote := func(command string) string {
		t.Helper()
		return desktopSSHCommand(t, ctx, command)
	}
	release := os.Getenv("OV_DESKTOP_E2E_RELEASE") == "1"
	if release {
		out, err := exec.CommandContext(ctx, filepath.Join(os.Getenv("OV_DESKTOP_E2E_BIN"), "openvaala"), "--version").Output()
		require.NoError(t, err)
		require.Equal(t, "openvaala version dev-desktop", strings.TrimSpace(string(out)))
	}
	// 1. 启动错误走 GDS1 握手返回，测试账户随后执行安装命令。
	for _, code := range []desktopwire.DesktopErrorCode{desktopwire.DesktopErrorEnvdMissing, desktopwire.DesktopErrorEnvironmentMissing} {
		peer, err := connectDesktopE2E(ctx, client, id)
		if peer != nil {
			peer.Close()
		}
		var failure *desktopwire.DesktopError
		require.ErrorAs(t, err, &failure)
		require.Equal(t, code, failure.Code, "桌面返回原因：%s", failure.Message)
		require.NotEmpty(t, failure.InstallCommand)
		require.NotContains(t, failure.InstallCommand, "\n")
		if code == desktopwire.DesktopErrorEnvdMissing {
			require.Equal(t, defs.GetEnvdInstallCommand(defs.GetBuildVersion()), failure.InstallCommand)
			remote(failure.InstallCommand + ` && test -x ~/.local/bin/openvaala-envd`)
		} else {
			require.Equal(t, "sudo apt update && sudo env DEBIAN_FRONTEND=noninteractive apt install -y xvfb xfce4 xfce4-terminal dbus-x11", failure.InstallCommand)
			remote(failure.InstallCommand + " && sudo apt install -y --no-install-recommends xdotool xclip x11-utils")
		}
		t.Logf("%s: %s", code, failure.InstallCommand)
	}
	// 2. 用真实 X11 窗口填充可识别的颜色，并在另一个终端读 stdin 数据。
	peer, err := connectDesktopE2E(ctx, client, id)
	require.NoError(t, err)
	defer peer.Close()
	saved := remote(env + `printf '%s\n' "$DISPLAY" "$XAUTHORITY"; pgrep -x -u "$(id -u)" Xvfb`)
	require.Equal(t, saved, remote(env+`printf '%s\n' "$DISPLAY" "$XAUTHORITY"; pgrep -x -u "$(id -u)" Xvfb`))
	t.Logf("重用桌面的 DISPLAY、Xauthority 和 Xvfb PID：%q", saved)
	remote(env + `{ nohup xmessage -name ov-t18-color -geometry 400x400+200+160 -bg '#284060' t18 </dev/null >~/t18-color.log 2>&1 & }`)
	visualCtx, stopVisual := context.WithTimeout(ctx, 15*time.Second)
	defer stopVisual()
	checkDesktopVisual(t, visualCtx, peer, image.Pt(1920, 1080), image.Pt(450, 280), color.RGBA{0x28, 0x40, 0x60, 255})
	inputCount := 1
	if release {
		inputCount = 10
		require.Empty(t, remote(`printenv LANG LC_CTYPE LC_ALL || true`), "夹具不应传入本机语言环境")
		require.Equal(t, "UTF-8", remote(env+`locale charmap`))
	}
	remote(env + `{ nohup xfce4-terminal --disable-server --title=ov-t18-input --geometry=85x20+520+100 --execute sh -c 'while IFS= read -r line; do printf "%s\n" "$line" >>"$HOME/t18-input"; done' </dev/null >~/t18-terminal.log 2>&1 & }`)
	window := remote(env + `timeout 15 xdotool search --sync --onlyvisible --name '^ov-t18-input$' | head -n1`)
	require.Regexp(t, `^[0-9]+$`, window)
	remote(env + "xdotool windowactivate --sync " + window)
	for i := range inputCount {
		require.NoError(t, peer.TypeText(ctx, "hello 中文"))
		for _, down := range []bool{true, false} {
			require.NoError(t, peer.Input(ctx, desktop.Event{Kind: desktop.Key, Keysym: 0xff0d, Down: down}))
		}
		typedCtx, stopTyped := context.WithTimeout(ctx, 5*time.Second)
		desktopEventually(t, typedCtx, "SSH 终端收到 UTF-8 输入", func() bool {
			select {
			case err := <-peer.InputErrors():
				require.NoError(t, err)
			default:
			}
			typed := strings.TrimSuffix(remote(`cat ~/t18-input 2>/dev/null || true`), "\n")
			if typed == "" || strings.Count(typed, "\n") < i {
				return false
			}
			require.Equal(t, strings.TrimSuffix(strings.Repeat("hello 中文\n", i+1), "\n"), typed)
			return true
		})
		stopTyped()
	}
	t.Logf("SSH 终端精确收到 %d 次 hello 中文", inputCount)
	for _, buttons := range []uint8{1, 0} {
		require.NoError(t, peer.Input(ctx, desktop.Event{Kind: desktop.Pointer, Position: image.Pt(600, 220), Buttons: buttons}))
	}
	federationEventually(t, "SSH mouse position", func() bool { return strings.Contains(remote(env+"xdotool getmouselocation"), "x:600 y:220") })
	require.NoError(t, peer.SetClipboard(ctx, desktop.ClipboardContent{Text: "发送中文"}))
	require.Equal(t, "发送中文", remote(env+"xclip -out -selection clipboard"))
	remote(env + `printf '返回中文' | xclip -in -selection clipboard >/dev/null 2>&1`)
	federationEventually(t, "SSH clipboard return", func() bool {
		clip, err := peer.Clipboard(ctx)
		return err == nil && clip.Content.Text == "返回中文"
	})
	// 3. 关闭流再接入，核对仍是显示着同一个窗口的 Xvfb。
	require.NoError(t, peer.Close())
	again, err := connectDesktopE2E(ctx, client, id)
	require.NoError(t, err)
	defer again.Close()
	require.Equal(t, saved, remote(env+`printf '%s\n' "$DISPLAY" "$XAUTHORITY"; pgrep -x -u "$(id -u)" Xvfb`))
	checkDesktopVisual(t, ctx, again, image.Pt(1920, 1080), image.Pt(450, 280), color.RGBA{0x28, 0x40, 0x60, 255})
	if release {
		// 4. 在原桌面正常注销，再用同一个客户端新开桌面。
		pid := strings.Split(saved, "\n")[2]
		require.Regexp(t, `^[0-9]+$`, pid)
		remote(env + `xfce4-session-logout --logout --fast`)
		logoutCtx, stopLogout := context.WithTimeout(ctx, 15*time.Second)
		defer stopLogout()
		desktopEventually(t, logoutCtx, "旧 Xvfb 注销", func() bool {
			return remote("ps -o stat= -p "+pid+" || true") == ""
		})
		require.NoError(t, again.Close())
		again, err = connectDesktopE2E(ctx, client, id)
		require.NoError(t, err)
		defer again.Close()
		visual, err := again.NextVisual(ctx)
		require.NoError(t, err)
		require.Equal(t, image.Pt(1920, 1080), visual.Size())
		newPID := remote(`pgrep -x -u "$(id -u)" Xvfb`)
		require.Regexp(t, `^[0-9]+$`, newPID)
		require.NotEqual(t, pid, newPID)
		t.Logf("XFCE 注销后重开：Xvfb PID %s → %s", pid, newPID)

		// 5. 同一 SSH 容器中验收两个实际 VNC 服务，然后只断开 envd 流。
		testDesktopReleaseVNC(t, ctx, client)
	}
	// 6. 只停由 ssh.sh 启动的容器，检查原客户端继续工作。
	cid := os.Getenv("OV_DESKTOP_E2E_CONTAINER")
	require.Regexp(t, `^[0-9a-f]{64}$`, cid)
	if out, err := exec.CommandContext(ctx, "docker", "stop", "-t", "1", cid).CombinedOutput(); err != nil {
		t.Fatalf("docker stop: %v %s", err, out)
	}
	disconnected, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	for {
		_, err := again.NextVisual(disconnected)
		if err == nil {
			continue
		}
		var failure *desktopwire.DesktopError
		require.ErrorAs(t, err, &failure)
		require.Equal(t, desktopwire.DesktopErrorConnectionLost, failure.Code)
		require.NotEmpty(t, failure.Message)
		t.Logf("断开原因：%s", failure.Message)
		break
	}
	_, err = client.ListExecutors(disconnected)
	require.NoError(t, err)
}

// desktopSSHCommand 以容器普通用户运行命令，失败时保留 stderr。
func desktopSSHCommand(t *testing.T, ctx context.Context, command string) string {
	t.Helper()
	// 1. 使用 ssh.sh 的临时身份和首次连接保存的主机密钥。
	key := os.Getenv("OV_DESKTOP_E2E_KEY")
	cmd := exec.CommandContext(ctx, "ssh", "-F", "/dev/null", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes", "-o", "UserKnownHostsFile="+filepath.Join(filepath.Dir(key), "known_hosts"), "-i", key, "-p", os.Getenv("OV_DESKTOP_E2E_PORT"), "test@127.0.0.1", command)
	out, err := cmd.Output()
	if e, ok := err.(*exec.ExitError); ok {
		t.Fatalf("SSH %q: %v\n%s\n%s", command, err, out, e.Stderr)
	}
	require.NoError(t, err)
	return strings.TrimSpace(string(out))
}

// desktopEventually 在给定的验收时限内轮询远端状态。
func desktopEventually(t *testing.T, ctx context.Context, description string, ready func() bool) {
	t.Helper()
	// 1. 首次立刻检查，之后每 100 毫秒重试。
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for ctx.Err() == nil {
		if ready() {
			return
		}
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}
	t.Fatalf("等待 %s：%v", description, ctx.Err())
}

// testDesktopReleaseVNC 用同一台 Debian SSH 测试机的两个回环 VNC 服务验收真实输入和画面。
func testDesktopReleaseVNC(t *testing.T, ctx context.Context, client runtimeclient.Client) {
	t.Helper()
	// 1. 以普通用户启动 TigerVNC 和固定尺寸的 Xvfb + x11vnc。
	desktopSSHCommand(t, ctx, `sudo apt install -y --no-install-recommends tigervnc-standalone-server tigervnc-tools x11vnc`)
	desktopSSHCommand(t, ctx, `
set -e
export XAUTHORITY=$HOME/t25.xauth
for display in :91 :92; do
  xauth add "$display" MIT-MAGIC-COOKIE-1 "$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')"
done
nohup Xtigervnc :91 -geometry 640x480 -depth 24 -nolisten tcp -noreset -localhost yes -rfbport 5991 -SecurityTypes None -auth "$XAUTHORITY" </dev/null >~/t25-tiger.log 2>&1 &
nohup Xvfb :92 -screen 0 640x480x24 -nolisten tcp -noreset -auth "$XAUTHORITY" </dev/null >~/t25-xvfb.log 2>&1 &
for display in :91 :92; do
  DISPLAY=$display timeout 10 bash -c 'until xdpyinfo >/dev/null 2>&1; do sleep .1; done' || { cat ~/t25-{tiger,xvfb}.log; exit 1; }
  DISPLAY=$display xsetroot -solid '#315e82'
done
DISPLAY=:91 nohup vncconfig -nowin </dev/null >~/t25-vncconfig.log 2>&1 &
# 这个 Xvfb 没有登录管理器，允许 x11vnc 立即建选区窗口。
X11VNC_AVOID_WINDOWS=never nohup x11vnc -display :92 -localhost -rfbport 5992 -nopw -forever -shared -xrandr </dev/null >~/t25-x11vnc.log 2>&1 &
for port in 5991 5992; do
  timeout 10 bash -c 'until (exec 3<>/dev/tcp/127.0.0.1/"$1") 2>/dev/null; do sleep .1; done' _ "$port" || { cat ~/t25-{tiger,x11vnc}.log; exit 1; }
done
`)
	for _, test := range []struct {
		name, display, port string
		resize              bool
	}{
		{"TigerVNC", ":91", "5991", true}, {"x11vnc", ":92", "5992", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
			defer cancel()
			remote := func(command string) string {
				t.Helper()
				return desktopSSHCommand(t, ctx, "export DISPLAY="+test.display+" XAUTHORITY=$HOME/t25.xauth; "+command)
			}
			// 2. 从现有 serve 配置一个真实的 SSH Executor，经 SSH 通道拨容器回环。
			id := "desktop-ssh-vnc"
			_, err := client.SetExecutor(ctx, defs.ExecutorConfig{ID: id, Kind: defs.ExecutorKindSSH, Description: "VNC release fixture", WorkspaceDirectory: "/home/test", SSH: &defs.SSHExecutorConfig{Address: "test@127.0.0.1:" + os.Getenv("OV_DESKTOP_E2E_PORT"), IdentityFile: os.Getenv("OV_DESKTOP_E2E_KEY")}, Desktop: &defs.DesktopConfig{VNCAddress: "127.0.0.1:" + test.port}})
			require.NoError(t, err)
			peer, err := connectDesktopE2E(ctx, client, id)
			require.NoError(t, err)
			defer peer.Close()
			size := image.Pt(640, 480)
			point := image.Pt(32, 32)
			checkDesktopVisual(t, ctx, peer, size, point, color.RGBA{0x31, 0x5e, 0x82, 255})
			// 3. 在目标 X11 窗口读取实际收到的拖动事件。
			remote(`{ nohup stdbuf -oL xev -name ov-t25-drag -geometry 250x200+150+100 -event mouse </dev/null >~/t25-drag.log 2>&1 & }; timeout 10 xdotool search --sync --onlyvisible --name '^ov-t25-drag$'`)
			for _, ev := range []desktop.Event{
				{Kind: desktop.Pointer, Position: image.Pt(220, 160), Buttons: 1},
				{Kind: desktop.Pointer, Position: image.Pt(300, 220), Buttons: 1},
				{Kind: desktop.Pointer, Position: image.Pt(300, 220), Buttons: 0},
			} {
				require.NoError(t, peer.Input(ctx, ev))
			}
			drag := regexp.MustCompile(`(?s)ButtonPress event.*?\(220,160\).*?button 1.*?MotionNotify event.*?\(300,220\).*?state 0x100.*?ButtonRelease event.*?\(300,220\).*?button 1`)
			dragCtx, stopDrag := context.WithTimeout(ctx, 5*time.Second)
			defer stopDrag()
			desktopEventually(t, dragCtx, "X11 窗口收到按下、带左键移动、松开", func() bool { return drag.MatchString(remote(`cat ~/t25-drag.log`)) })
			// 4. 两个方向读出实际剪贴板；x11vnc 只轮询 XA_STRING。
			args := ""
			if !test.resize {
				args = " -noutf8"
				readyCtx, stopReady := context.WithTimeout(ctx, 20*time.Second)
				defer stopReady()
				desktopEventually(t, readyCtx, "x11vnc 创建选区窗口", func() bool { return remote(`grep -F 'created selwin:' ~/t25-x11vnc.log || true`) != "" })
			}
			require.NoError(t, peer.SetClipboard(ctx, desktop.ClipboardContent{Text: "from viewer ASCII"}))
			toCtx, stopTo := context.WithTimeout(ctx, 5*time.Second)
			defer stopTo()
			desktopEventually(t, toCtx, "X11 收到英文剪贴板", func() bool {
				return remote(`timeout 1 xclip -o -selection clipboard`+args+` 2>/dev/null || true`) == "from viewer ASCII"
			})
			remote(`printf 'from X11 ASCII' | xclip -i -selection clipboard` + args + ` >/dev/null 2>&1`)
			fromCtx, stopFrom := context.WithTimeout(ctx, 20*time.Second)
			defer stopFrom()
			desktopEventually(t, fromCtx, "GDS1 收到英文剪贴板", func() bool {
				clip, err := peer.Clipboard(fromCtx)
				return err == nil && clip.Content.Text == "from X11 ASCII"
			})
			// 5. 核对改尺寸及改尺寸后持续收到的变化帧和输入。
			nextSize := image.Pt(800, 600)
			var previousSizes []image.Point
			err = peer.ResizeDesktop(ctx, nextSize)
			if test.resize {
				require.NoError(t, err)
				require.Contains(t, remote(`xrandr`), "current 800 x 600")
				previousSizes = append(previousSizes, size)
				size = nextSize
			} else {
				require.ErrorContains(t, err, "rfb: resize rejected")
				t.Logf("固定尺寸 Xvfb 拒绝改尺寸：%v", err)
			}
			remote(`xsetroot -solid '#b95c27'`)
			checkDesktopVisual(t, ctx, peer, size, point, color.RGBA{0xb9, 0x5c, 0x27, 255}, previousSizes...)
			require.NoError(t, peer.Input(ctx, desktop.Event{Kind: desktop.Pointer, Position: image.Pt(120, 80)}))
			desktopEventually(t, ctx, "改尺寸后鼠标仍可用", func() bool { return strings.Contains(remote(`xdotool getmouselocation`), "x:120 y:80") })
			t.Logf("首帧、X11 窗口拖动、双向英文剪贴板及改尺寸后 %v 画面和鼠标通过", size)
		})
	}
}
