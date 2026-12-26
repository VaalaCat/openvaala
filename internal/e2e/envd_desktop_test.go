//go:build linux

package e2e

import (
	"context"
	"image"
	"image/color"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/VaalaCat/go-desktop/desktop"
	"github.com/VaalaCat/openvaala/internal/desktopwire"
	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/defs"
	worldpeer "github.com/VaalaCat/openvaala/pkg/world/peer"
	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"
	"github.com/stretchr/testify/require"
)

// TestReverseDesktop 验证真采集进程通过直连和 World relay 收发画面与输入。
func TestReverseDesktop(t *testing.T) {
	if _, err := exec.LookPath("xterm"); err != nil {
		t.Skip("requires xterm")
	}
	envd := filepath.Join(t.TempDir(), "openvaala-envd")
	output, err := exec.CommandContext(t.Context(), "go", "build", "-o", envd, "../../cmd/openvaala-envd").CombinedOutput()
	require.NoError(t, err, "%s", output)
	serve := startRemoteRuntime(t)
	for _, route := range []struct {
		name  string
		relay bool
	}{{"direct", false}, {"relay", true}} {
		t.Run(route.name, func(t *testing.T) {
			// 1. 启动独立的 X11 画面和输入窗口，让机器主动拨号。
			startDesktopE2EXvfb(t)
			ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
			defer cancel()
			root := t.TempDir()
			typed := filepath.Join(root, "typed")
			terminal := exec.CommandContext(ctx, "xterm", "-title", "reverse desktop test", "-geometry", "48x12+30+30", "-e", "sh", "-c", `IFS= read -r line; printf '%s' "$line" > "$1"; sleep 60`, "xterm", typed)
			var terminalDiagnostic e2eOutput
			terminal.Stderr = &terminalDiagnostic
			require.NoError(t, terminal.Start())
			defer func() { _ = terminal.Process.Kill(); _ = terminal.Wait() }()
			x11, err := xgb.NewConn()
			require.NoError(t, err)
			defer x11.Close()
			windowRoot := xproto.Setup(x11).DefaultScreen(x11).Root
			// Xvfb 没有窗口管理器；先聚焦本次测试的终端。
			require.Eventually(t, func() bool {
				tree, err := xproto.QueryTree(x11, windowRoot).Reply()
				if err != nil {
					return false
				}
				for _, window := range tree.Children {
					name, err := xproto.GetProperty(x11, false, window, xproto.AtomWmName, xproto.GetPropertyTypeAny, 0, 64).Reply()
					if err == nil && string(name.Value) == "reverse desktop test" {
						return xproto.SetInputFocusChecked(x11, xproto.InputFocusPointerRoot, window, xproto.TimeCurrentTime).Check() == nil
					}
				}
				return false
			}, 4*time.Second, 20*time.Millisecond, "%s", terminalDiagnostic.String())
			control := serve.node.control
			client := control
			server, err := getE2EServerConnection(getE2EServerConnectionPath(serve.node.config))
			require.NoError(t, err)
			serverURL := server.URL
			if route.relay {
				var pathRelay bool
				viaRelay, path := serve.connect(t, serve.link, serve.token)
				client, pathRelay = viaRelay, path.RelayEntry != ""
				require.True(t, pathRelay)
				go func() {
					for range client.Events() {
					}
				}()
				serverURL = serve.link
			}
			cfg := defs.ExecutorConfig{ID: "reverse-" + route.name, Description: "Reverse desktop", Kind: defs.ExecutorKindEnvd, WorkspaceDirectory: root, Envd: &defs.EnvdExecutorConfig{}, Capabilities: []defs.ExecutorCapability{defs.ExecutorCapabilityDesktop}}
			_, err = control.SetExecutor(ctx, cfg)
			require.NoError(t, err)
			commands, err := control.GetExecutorConnectCommands(ctx, cfg.ID, serverURL)
			require.NoError(t, err)
			machineLink := commands.Link
			var cut func() func()
			if !route.relay {
				target, err := worldpeer.ParseRemoteAccessURL(commands.Link)
				require.NoError(t, err)
				link, err := url.Parse(serverURL)
				require.NoError(t, err)
				link.Fragment = url.Values{"token": {target.Token}}.Encode()
				var proxy string
				proxy, cut = newEnvdTestProxy(t, link)
				link.Host = proxy
				machineLink = link.String()
			}
			machine := exec.CommandContext(ctx, envd, "connect", machineLink, "--envd-config", filepath.Join(root, "envd.yaml"))
			var diagnostic e2eOutput
			machine.Stderr = &diagnostic
			require.NoError(t, machine.Start())
			defer func() { _ = machine.Process.Signal(os.Interrupt); _ = machine.Wait() }()
			require.Eventually(t, func() bool {
				list, err := control.ListExecutors(ctx)
				return err == nil && slices.ContainsFunc(list, func(e conversation.ExecutorDetails) bool { return e.ID == cfg.ID && e.Status == defs.EnvdOnline })
			}, 6*time.Second, 30*time.Millisecond, "%s", diagnostic.String())
			captureRunning := func() bool {
				output, _ := exec.CommandContext(ctx, "ps", "-o", "args=", "--ppid", strconv.Itoa(machine.Process.Pid)).Output()
				return strings.Contains(string(output), "envd desktop stdio")
			}

			// 2. 与机器上的终端交互，关闭接入进程后可再次打开。
			peer, err := connectDesktopE2E(ctx, client, cfg.ID)
			require.NoError(t, err)
			defer peer.Close()
			checkDesktopVisual(t, ctx, peer, image.Pt(1920, 1080), image.Pt(1000, 750), color.RGBA{0x28, 0x40, 0x60, 255})
			require.True(t, captureRunning())
			for _, buttons := range []uint8{1, 0} {
				require.NoError(t, peer.Input(ctx, desktop.Event{Kind: desktop.Pointer, Position: image.Pt(75, 75), Buttons: buttons}))
			}
			require.Eventually(t, func() bool {
				pointer, err := xproto.QueryPointer(x11, windowRoot).Reply()
				return err == nil && pointer.RootX == 75 && pointer.RootY == 75
			}, 4*time.Second, 20*time.Millisecond)
			require.NoError(t, peer.TypeText(ctx, "hello reverse"))
			for _, down := range []bool{true, false} {
				require.NoError(t, peer.Input(ctx, desktop.Event{Kind: desktop.Key, Keysym: 0xff0d, Down: down}))
			}
			require.Eventually(t, func() bool { data, _ := os.ReadFile(typed); return string(data) == "hello reverse" }, 4*time.Second, 25*time.Millisecond)
			if cut != nil {
				restore := cut()
				defer restore()
				select {
				case <-peer.Done():
				case <-time.After(4 * time.Second):
					list, _ := control.ListExecutors(ctx)
					t.Fatalf("desktop survived the loss of the main Link: capture=%t status=%v envd=%s", captureRunning(), list, diagnostic.String())
				}
				restore()
			} else {
				require.NoError(t, peer.Close())
			}
			require.Eventually(t, func() bool { return !captureRunning() }, 6*time.Second, 25*time.Millisecond)
			require.Eventually(t, func() bool {
				list, err := control.ListExecutors(ctx)
				return err == nil && slices.ContainsFunc(list, func(e conversation.ExecutorDetails) bool { return e.ID == cfg.ID && e.Status == defs.EnvdOnline })
			}, 6*time.Second, 30*time.Millisecond)
			again, err := connectDesktopE2E(ctx, client, cfg.ID)
			require.NoError(t, err)
			defer again.Close()
			checkDesktopVisual(t, ctx, again, image.Pt(1920, 1080), image.Pt(1000, 750), color.RGBA{0x28, 0x40, 0x60, 255})
			require.NoError(t, again.Close())
			require.Eventually(t, func() bool { return !captureRunning() }, 6*time.Second, 25*time.Millisecond)

			// 3. 撤掉能力后，在线连接不再接收新的桌面。
			cfg.Capabilities = []defs.ExecutorCapability{defs.ExecutorCapabilityFile}
			_, err = control.SetExecutor(ctx, cfg)
			require.NoError(t, err)
			_, err = connectDesktopE2E(ctx, client, cfg.ID)
			var desktopErr *desktopwire.DesktopError
			require.ErrorAs(t, err, &desktopErr)
			require.Equal(t, desktopwire.DesktopErrorNotSupported, desktopErr.Code)
		})
	}
}
