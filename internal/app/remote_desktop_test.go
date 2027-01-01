package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io"
	"net"
	"os"
	"path/filepath"
	goruntime "runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/VaalaCat/openvaala/internal/desktopwire"

	"github.com/VaalaCat/go-desktop/backend/memory"
	"github.com/VaalaCat/go-desktop/codec/video"
	"github.com/VaalaCat/go-desktop/desktop"
	"github.com/VaalaCat/go-desktop/frame"
	"github.com/VaalaCat/go-desktop/media"
	"github.com/VaalaCat/go-desktop/protocol/session"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/telemetry"
	"github.com/VaalaCat/openvaala/pkg/telemetry/telemetrytest"
	"github.com/stretchr/testify/require"
)

// remoteDesktopTestClient 让应用通过 net.Pipe 接入真实的 GDS1 服务端。
type remoteDesktopTestClient struct {
	runtimeclient.Client
	attaches            chan string
	streams             chan io.ReadWriteCloser
	hostVersionMismatch chan runtimeprotocol.DesktopHostVersionMismatchParams
}

func (c *remoteDesktopTestClient) AttachDesktop(ctx context.Context, executorID string, _ *atomic.Uint64) (runtimeclient.DesktopAttachment, error) {
	// 1. 记录请求，等待交给本次接入的流或取消。
	c.attaches <- executorID
	select {
	case stream := <-c.streams:
		return runtimeclient.DesktopAttachment{Lanes: session.Lanes{Control: stream}, HostVersionMismatch: c.hostVersionMismatch}, nil
	case <-ctx.Done():
		return runtimeclient.DesktopAttachment{}, ctx.Err()
	}
}

// TestRemoteDesktopEntry 验证桌面入口跟随当前执行器能力和连接位置。
func TestRemoteDesktopEntry(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name                       string
		touch, embedded, available bool
		want                       bool
	}{
		{"desktop", false, true, true, true},
		{"desktop unconfigured", false, true, false, false},
		{"touch remote", true, false, true, true},
		{"touch remote unconfigured", true, false, false, false},
		{"touch embedded", true, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = &tc.touch
			openIdleConversation(d, "")
			if tc.embedded {
				d.profileID = localServerID
			} else {
				d.profileID = "remote"
			}
			var capabilities []defs.ExecutorCapability
			if !tc.touch {
				capabilities = append(capabilities, defs.ExecutorCapabilityBrowser)
			}
			if tc.available {
				capabilities = append(capabilities, defs.ExecutorCapabilityDesktop)
			}
			d.executors = []conversation.ExecutorDetails{{ID: defs.LocalExecutorID, Kind: defs.ExecutorKindLocal, Capabilities: capabilities}}
			pane := d.workspace.selectedPane
			if !tc.touch {
				browser := &browserTab{workspace: d.workspace, executorID: defs.LocalExecutorID, pageTitle: "Before rename"}
				pane.tabs = append(pane.tabs, browser)
				tester := ui.NewTester(d.view, 1280, 820)
				if err := tester.Click(d.t("pane.new")); err != nil {
					t.Fatal(err)
				}
				d.connectionChanged.Notify()
				d.workspace.getRootSessionTab().optionsChanged.Notify()
				tester.Frame()
				if !tester.HasText(d.t("browser.new")) || tester.HasText(d.t("desktop.title")) != tc.want {
					t.Fatal(tester.Texts())
				}
				d.handleBrowserEvent(browser, json.RawMessage(`{"type":"tabs","tabs":[{"active":true,"title":"After rename"}]}`))
				tester.Frame()
				if !tester.HasText("After rename") || !tester.HasText(d.t("browser.new")) || tester.HasText(d.t("desktop.title")) != tc.want {
					t.Fatal(tester.Texts())
				}
				return
			}
			tester := ui.NewTester(func() {
				d.themed(func() {
					for _, action := range d.getPaneActions(d.workspace, d.getPaneActionKey(d.workspace, pane)) {
						ui.Button(action.Title).OnClick(action.OnSelect)
					}
				})
			}, 600, 400)
			title := d.t("desktop.title")
			if tester.HasText(title) != tc.want {
				t.Fatal(tester.Texts())
			}
			if tc.want {
				if err := tester.Click(title); err != nil {
					t.Fatal(err)
				}
				if _, ok := pane.getSelectedTab().(*remoteDesktopTab); !ok {
					t.Fatal("未打开桌面标签")
				}
			}
		})
	}
}

// TestRemoteDesktopDefaultReadOnly 验证新桌面标签默认只读，不继承旧标签的控制权。
func TestRemoteDesktopDefaultReadOnly(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name, profileID, executorID string
	}{
		{"本机服务器的本机执行器", localServerID, defs.LocalExecutorID},
		{"远端服务器的本机执行器", "remote", defs.LocalExecutorID},
		{"本机服务器的 SSH 执行器", localServerID, "lab-ssh"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			openIdleConversation(d, "")
			d.workspace.server.profileID = tc.profileID
			d.workspace.openRemoteDesktop(d.workspace.selectedPane, tc.executorID)
			tab := d.workspace.selectedPane.getSelectedTab().(*remoteDesktopTab)
			require.True(t, tab.readOnly.Peek())
			tab.setReadOnly(false)
			d.workspace.openRemoteDesktop(d.workspace.selectedPane, tc.executorID)
			require.False(t, d.workspace.selectedPane.getSelectedTab().(*remoteDesktopTab).readOnly.Peek())
			require.True(t, newRemoteDesktopTab(d.workspace, tc.executorID).readOnly.Peek())
		})
	}
}

// newRemoteDesktopTestWindow 挂载真实桌面视图，测试线程执行窗口更新。
func newRemoteDesktopTestWindow(t *testing.T, providers ...video.Provider) (*Desktop, *remoteDesktopTab, *remoteDesktopTestClient, *testUpdateWindow) {
	t.Helper()
	ui.TakeTurn(t)
	d := testDesktop()
	openIdleConversation(d, "")
	d.ctx, d.cancel = context.WithCancel(t.Context())
	window := &testUpdateWindow{updates: make(chan func(), 256)}
	d.window = window
	client := &remoteDesktopTestClient{attaches: make(chan string, 4), streams: make(chan io.ReadWriteCloser)}
	d.client = client
	pane := d.workspace.selectedPane
	d.workspace.openRemoteDesktop(pane, defs.LocalExecutorID)
	tab := pane.getSelectedTab().(*remoteDesktopTab)
	// 用这个视图的用例要发送键鼠，先关掉本机桌面的默认只读。
	tab.setReadOnly(false)
	if len(providers) != 0 {
		tab.videoProvider = providers[0]
	}
	t.Cleanup(func() { d.cancel(); d.tasks.Wait() })
	d.syncRemoteDesktopVisibility()
	require.Equal(t, defs.LocalExecutorID, waitBrowserValue(t, client.attaches))
	return d, pane.getSelectedTab().(*remoteDesktopTab), client, window
}

// TestRemoteDesktopFrame 检查实际 Session 的首帧、增量和尺寸变化。
func TestRemoteDesktopFrame(t *testing.T) {
	d, tab, client, window := newRemoteDesktopTestWindow(t)
	tester := ui.NewTester(func() {
		d.themed(func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.remoteDesktopView(tab) })
		})
	}, 512, 256)
	red, blue := color.RGBA{R: 255, A: 255}, color.RGBA{B: 255, A: 255}
	var previous []*ui.Bitmap
	var capture *memory.Desktop
	for i, tc := range []struct {
		height      int
		left, right color.RGBA
	}{{256, red, red}, {256, blue, red}, {256, blue, blue}, {128, red, red}} {
		// 1. 每次发布完整的源像素，GDS1 选择线上增量表示。
		pixels, err := frame.New(512, tc.height, 0)
		require.NoError(t, err)
		for y := range tc.height {
			for x := range 512 {
				c := tc.left
				if x >= 256 {
					c = tc.right
				}
				copy(pixels.Row(y, x, 1), []byte{c.B, c.G, c.R, 255})
			}
		}
		if i == 0 {
			capture, err = memory.NewOwned(pixels)
			require.NoError(t, err)
			startRemoteDesktopTestSession(t, client, capture, nil)
			waitBrowserValue(t, window.updates)()
		} else {
			require.NoError(t, capture.PublishOwned(pixels))
		}
		// 2. 只在窗口线程执行更新，检查真正画出的像素和图块复用。
		waitBrowserValue(t, window.updates)()
		tester.Frame()
		require.Equal(t, tc.left, tester.Image().RGBAAt(128, 128))
		require.Equal(t, tc.right, tester.Image().RGBAAt(384, 128))
		require.Equal(t, tc.height, tab.screen.Dy())
		if i == 0 {
			previous = append(previous, tab.tiles...)
		}
		if i == 1 || i == 2 {
			require.True(t, tab.tiles[0] == previous[0] && tab.tiles[1] == previous[1])
		}
	}
}

// TestRemoteDesktopPresentation 验证宿主只在可见画布提交后收到呈现反馈。
func TestRemoteDesktopPresentation(t *testing.T) {
	for _, tc := range []struct {
		name string
		draw bool
	}{
		{name: "只安装图块不报告也不降帧"},
		{name: "慢画布提交后报告并降低帧率目标", draw: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, tab, client, window := newRemoteDesktopTestWindow(t)
			tester := ui.NewTester(func() { d.themed(func() { d.remoteDesktopView(tab) }) }, 512, 256)
			defer tester.Close()
			samples := make(chan session.PacingSample, 64)
			capture := newRemoteDesktopTestSource(t)
			startRemoteDesktopTestVisualSession(t, client, capture, nil, session.ServerConfig{
				TrustedStream: true, AllowJPEG: true, Hybrid: &session.AdaptiveVideoPolicy{},
				Pacing: &session.PacingPolicy{OnSample: func(sample session.PacingSample) { samples <- sample }},
			})
			for tab.canvas == nil {
				waitBrowserValue(t, window.updates)()
			}
			initialFPS := waitBrowserValue(t, samples).TargetFPS
			reported, targetFPS := false, initialFPS
			for i := range 8 {
				time.Sleep(150 * time.Millisecond)
				if tc.draw {
					tester.Frame()
				}
				pixels, err := frame.New(128, 96, 0)
				require.NoError(t, err)
				for j := 0; j < len(pixels.Pix); j += 4 {
					copy(pixels.Pix[j:j+4], []byte{0, 0, byte(60 + i*20), 255})
				}
				require.NoError(t, capture.PublishOwned(pixels))
				seq := tab.canvasSequence
				for seq == tab.canvasSequence {
					waitBrowserValue(t, window.updates)()
				}
				sample := waitBrowserValue(t, samples)
				reported = reported || sample.Feedback[session.VisualSubmitted-1].DeliveryID != 0
				targetFPS = min(targetFPS, sample.TargetFPS)
			}
			t.Logf("画布提交=%t，宿主收到反馈=%t，帧率目标 %.1f → %.1f", tc.draw, reported, initialFPS, targetFPS)
			require.Equal(t, tc.draw, reported)
			require.Equal(t, tc.draw, targetFPS < initialFPS)
		})
	}
}

// TestRemoteDesktopVisibility 检查离开标签或断线后关闭旧 Session，并可重新接入。
func TestRemoteDesktopVisibility(t *testing.T) {
	for _, scenario := range []string{"switch", "pending", "disconnect", "opening skeleton"} {
		t.Run(scenario, func(t *testing.T) {
			d, tab, client, window := newRemoteDesktopTestWindow(t)
			pane := d.workspace.selectedPane
			var stopped <-chan struct{}
			if scenario != "pending" {
				stopped = startRemoteDesktopTestSession(t, client, newRemoteDesktopTestSource(t), nil)
				waitBrowserValue(t, window.updates)()
				require.True(t, tab.attached)
			}
			if scenario == "opening skeleton" {
				target := newDesktopConversation(readingTarget{server: d.workspace.server}, defs.Conversation{ID: "next", RootSessionID: "next-root"})
				d.opening = &conversationOpening{tab: target.getRootSessionTab()}
				d.syncRemoteDesktopVisibility()
				require.True(t, tab.visible && tab.attached)
				d.opening.showLoading = true
			} else if scenario == "disconnect" {
				d.connectionState = runtimeclient.ConnectionReconnecting
			} else {
				d.workspace.selectTab(pane, 0)
			}
			d.syncRemoteDesktopVisibility()
			require.False(t, tab.visible || tab.attached)
			if stopped != nil {
				waitBrowserValue(t, stopped)
			}
			if scenario == "opening skeleton" {
				d.opening = nil
			} else if scenario == "disconnect" {
				d.connectionState = runtimeclient.ConnectionConnected
			} else {
				d.workspace.selectTab(pane, 1)
			}
			d.syncRemoteDesktopVisibility()
			waitBrowserValue(t, client.attaches)
			stopped = startRemoteDesktopTestSession(t, client, newRemoteDesktopTestSource(t), nil)
			for !tab.attached {
				waitBrowserValue(t, window.updates)()
			}
			d.closePaneTab(d.workspace, pane, 1)
			waitBrowserValue(t, stopped)
		})
	}
}

// startRemoteDesktopTestSession 接入真实 GDS1 服务端并返回它的结束信号。
func startRemoteDesktopTestSession(t *testing.T, client *remoteDesktopTestClient, capture *memory.Desktop, wrap func(net.Conn) net.Conn) <-chan struct{} {
	t.Helper()
	return startRemoteDesktopTestVisualSession(t, client, capture, wrap, session.ServerConfig{TrustedStream: true, AllowInput: true})
}

// startRemoteDesktopTestVisualSession 接入配置了 JPEG 或视频的测试端。
func startRemoteDesktopTestVisualSession(t *testing.T, client *remoteDesktopTestClient, capture desktop.Source, wrap func(net.Conn) net.Conn, config session.ServerConfig) <-chan struct{} {
	t.Helper()
	// 1. 在独立的全双工管道里连接应用和受控采集源。
	panel, stream := net.Pipe()
	if wrap != nil {
		stream = wrap(stream)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = session.NewServer(capture, config).ServeConn(ctx, stream)
	}()
	t.Cleanup(func() { cancel(); _ = panel.Close(); <-done })
	select {
	case client.streams <- panel:
	case <-time.After(3 * time.Second):
		t.Fatal("应用没有接入桌面流")
	}
	return done
}

// newRemoteDesktopTestSource 创建小尺寸的可控画面和键鼠来源。
func newRemoteDesktopTestSource(t *testing.T) *memory.Desktop {
	t.Helper()
	// 1. 发布一张初始画面，后续可以观察操作或替换画面。
	pixels, err := frame.New(64, 48, 0)
	require.NoError(t, err)
	capture, err := memory.NewOwned(pixels)
	require.NoError(t, err)
	return capture
}

func TestRemoteDesktopTouchMenuStaysOpen(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name    string
		refresh func(*desktopConversation)
	}{
		{"根会话选项刷新", func(w *desktopConversation) { w.getRootSessionTab().optionsChanged.Notify() }},
		{"标签列表刷新", func(w *desktopConversation) { w.tabListChanged.Notify() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			touch := true
			d.mobilePlatform = &touch
			openIdleConversation(d, "")
			d.workspace.openRemoteDesktop(d.workspace.selectedPane, defs.LocalExecutorID)
			tester := ui.NewTester(d.view, 390, 720)
			more, readOnly := d.t("desktop.more"), d.t("desktop.readOnly")
			if err := tester.Click(more); err != nil {
				t.Fatal(err)
			}
			_, duplicate := tester.AccessByRole(ui.RoleMenuItemCheckBox, readOnly)
			if !tester.HasText(d.t("desktop.touchMode")) || duplicate {
				t.Fatal("桌面菜单应有触摸模式，不应重复列出工具栏上的只读", tester.Texts())
			}
			tc.refresh(d.workspace)
			tester.Advance(250 * time.Millisecond)
			require.NoError(t, tester.Click(d.t("desktop.touchMode")))
			tester.Advance(250 * time.Millisecond)
			require.True(t, tester.HasText(d.t("desktop.directTouch")))
		})
	}
}

func TestRemoteDesktopResolutionMenu(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name                       string
		compact, display, transfer bool
	}{
		{"wide display only", false, true, false}, {"wide both", false, true, true},
		{"compact both", true, true, true}, {"wide transfer only", false, false, true},
		{"compact none", true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			tab := &remoteDesktopTab{attached: true, canSetOutputSize: tc.transfer, screen: image.Rect(0, 0, 640, 480), sendQueue: &remoteDesktopInputQueue{}}
			tab.canResize.Set(tc.display)
			width := float32(640)
			if tc.compact {
				width = 390
			}
			tt := ui.NewTester(func() { d.themed(func() { d.remoteDesktopToolbar(tab, false, nil) }) }, width, 480)
			tt.Frame()
			defer tt.Close()
			click := func(label string) { t.Helper(); require.NoError(t, tt.Click(label)); tt.Advance(time.Second) }
			resolution, remoteDisplay, transfer := d.t("desktop.resolution"), d.t("desktop.remoteDisplay"), d.t("desktop.transferSize")
			if tc.compact {
				click(d.t("desktop.more"))
				require.False(t, tt.HasText(resolution))
			} else {
				click(resolution)
			}
			if tc.compact || tc.display && tc.transfer {
				require.Equal(t, tc.display, tt.HasText(remoteDisplay))
				require.Equal(t, tc.transfer, tt.HasText(transfer))
				if tc.display {
					click(remoteDisplay)
				} else if tc.transfer {
					click(transfer)
				}
			}
			if tc.display {
				click(d.t("desktop.customResolution"))
				require.True(t, tab.resolutionOpen.Peek())
			} else if tc.transfer {
				require.True(t, tt.HasText(d.t("desktop.transferAutomatic")))
			}
		})
	}
}

func TestSelectRemoteDesktopModes(t *testing.T) {
	mode := func(id string, w, h int) desktop.DisplayMode {
		return desktop.DisplayMode{ID: id, PixelSize: image.Pt(w, h)}
	}
	current := mode("current 4:3", 1600, 1200)
	current.Current = true
	portrait := mode("portrait", 1440, 2560)
	hidpi := mode("active 2x", 2560, 1600)
	hidpi.LogicalSize, hidpi.Current = image.Pt(1280, 800), true
	activeFast := hidpi
	activeFast.ID, activeFast.RefreshMilliHz, activeFast.Current = "not active", 144000, false
	regular := mode("1x fast", 1920, 1080)
	regular.RefreshMilliHz = 144000
	scaled := regular
	scaled.ID, scaled.RefreshMilliHz, scaled.LogicalSize = "2x slow", 60000, image.Pt(960, 540)
	fast := scaled
	fast.ID, fast.RefreshMilliHz = "2x fast", 120000
	for _, tc := range []struct {
		name       string
		modes      []desktop.DisplayMode
		main, more []string
	}{
		{"small set includes old sizes", []desktop.DisplayMode{mode("VGA", 640, 480), portrait, mode("4:3", 800, 600)}, []string{"portrait", "4:3", "VGA"}, nil},
		{"refresh without current", []desktop.DisplayMode{regular, scaled, fast}, []string{"1x fast"}, nil},
		{"current then same scale then refresh", []desktop.DisplayMode{activeFast, regular, scaled, fast, hidpi}, []string{"active 2x", "2x fast"}, nil},
		{"large set inserts current, includes portrait and puts excess in More", []desktop.DisplayMode{mode("4K", 3840, 2160), portrait, current, mode("1440p", 2560, 1440), mode("1080p", 1920, 1080), mode("900p", 1600, 900), mode("720p", 1280, 720), mode("small 16:9", 1024, 576), mode("4:3", 1024, 768)}, []string{"4K", "1440p", "portrait", "1080p", "current 4:3", "900p", "720p"}, []string{"4:3", "small 16:9"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ids := func(modes []desktop.DisplayMode) []string {
				var out []string
				for _, m := range modes {
					out = append(out, m.ID)
				}
				return out
			}
			main, more := selectRemoteDesktopModes(tc.modes)
			require.Equal(t, tc.main, ids(main))
			require.Equal(t, tc.more, ids(more))
		})
	}
}

func TestRemoteDesktopTransferSize(t *testing.T) {
	for _, tc := range []struct {
		choice string
		want   int
	}{{"", 0}, {"original", 0}, {"20", 20}, {"61", 61}, {"100", 100}, {"19", 0}, {"101", 0}, {"75.0", 0}, {"60%", 0}} {
		t.Run(tc.choice, func(t *testing.T) {
			require.Equal(t, tc.want, parseRemoteDesktopTransferSize(tc.choice))
			size := getRemoteDesktopOutputSize(tc.choice, ui.Size{Width: 600, Height: 400}, 2, 1)
			if tc.want == 0 {
				require.Equal(t, remoteDesktopOutputSize{percent: 100, limit: image.Pt(1200, 800)}, size)
			} else {
				require.Equal(t, remoteDesktopOutputSize{percent: tc.want}, size)
			}
		})
	}
}

func TestRemoteDesktopTransferSlider(t *testing.T) {
	ui.TakeTurn(t)
	for _, touch := range []bool{false, true} {
		t.Run(fmt.Sprint("touch=", touch), func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = &touch
			tab := &remoteDesktopTab{visible: true, attached: true, canSetOutputSize: true, screen: image.Rect(0, 0, 1920, 1080), remotePictureSize: image.Pt(1920, 1080), sendQueue: &remoteDesktopInputQueue{}, viewScale: 1, outputViewSize: ui.Size{Width: 640, Height: 360}}
			width := float32(900)
			if touch {
				width = 390
			}
			tt := ui.NewTester(func() {
				d.themed(func() {
					tab.viewContext = ui.Current()
					d.remoteDesktopToolbar(tab, touch, nil)
					d.updateRemoteDesktopOutputSize(tab, true)
				})
			}, width, 600)
			defer tt.Close()
			inputs := func() []remoteDesktopInput { events := tab.sendQueue.inputs; tab.sendQueue.inputs = nil; return events }
			require.Len(t, inputs(), 1, "first request is immediate")
			if touch {
				require.NoError(t, tt.Click(d.t("desktop.more")))
				tt.Advance(time.Second)
				require.NoError(t, tt.Click(d.t("desktop.transferSize")))
			} else {
				require.NoError(t, tt.Click(d.t("desktop.resolution")))
			}
			tt.Advance(time.Second)
			slider, ok := tt.AccessByRole(ui.RoleSlider, d.t("desktop.transferRatio"))
			require.True(t, ok)
			p := slider.Bounds.Center()
			tt.FingerDown(p)
			tt.FingerMove(ui.Point{X: p.X + 12, Y: p.Y})
			tt.FingerMove(p)
			tt.Advance(400 * time.Millisecond)
			require.Empty(t, inputs())
			require.Empty(t, d.preferences.DesktopTransferSize)
			require.True(t, tt.HasText("60%  1152×648"), tt.Texts())
			tt.FingerUp(p)
			require.Equal(t, "60", d.preferences.DesktopTransferSize)
			require.Empty(t, inputs())
			tt.Advance(310 * time.Millisecond)
			require.Equal(t, []remoteDesktopInput{{Kind: "outputSize", OutputSize: remoteDesktopOutputSize{percent: 60}}}, inputs())
			tt.Key(0, ui.KeyLeft)
			tt.Advance(120 * time.Millisecond)
			tt.Key(0, ui.KeyLeft)
			tt.Advance(120 * time.Millisecond)
			tt.Key(0, ui.KeyRight)
			require.Empty(t, inputs())
			tt.Advance(310 * time.Millisecond)
			require.Equal(t, []remoteDesktopInput{{Kind: "outputSize", OutputSize: remoteDesktopOutputSize{percent: 55}}}, inputs())
		})
	}
}

// TestRemoteDesktopAppVisuals 截取中文浅色和英文深色的真实桌面面板。
func TestRemoteDesktopAppVisuals(t *testing.T) {
	out := os.Getenv("OPENVAALA_DESKTOP_TEST_CAPTURE")
	if out == "" {
		t.Skip("未指定截图目录")
	}
	for _, tt := range []struct {
		locale, theme string
		width, height int
		touch         bool
	}{{"zh-Hans", "light", 1280, 820, false}, {"en", "dark", 390, 844, true}} {
		t.Run(tt.locale, func(t *testing.T) {
			decoder := &remoteDesktopFixtureCodec{color: color.RGBA{R: 44, G: 80, B: 112, A: 255}}
			encoder := &remoteDesktopFixtureCodec{}
			d, tab, client, window := newRemoteDesktopTestWindow(t, decoder)
			d.preferences.Theme, d.preferences.Language = tt.theme, tt.locale
			if tt.locale == "zh-Hans" {
				d.preferences.Language = "zh-CN"
			}
			d.mobilePlatform = &tt.touch
			tester := ui.NewTester(d.view, float32(tt.width), float32(tt.height))
			tester.SetLocale(tt.locale)
			capture := newRemoteDesktopTestSource(t)
			pixels, err := frame.New(960, 600, 0)
			require.NoError(t, err)
			for y := range pixels.Height {
				for x := range pixels.Width {
					if (x/120+y/120)%2 == 0 {
						copy(pixels.Row(y, x, 1), []byte{70, 53, 34, 255})
					} else {
						copy(pixels.Row(y, x, 1), []byte{88, 72, 52, 255})
					}
				}
			}
			require.NoError(t, capture.PublishOwned(pixels))
			startRemoteDesktopTestVisualSession(t, client, capture, nil, session.ServerConfig{
				TrustedStream: true, Hybrid: &session.AdaptiveVideoPolicy{EnterFrames: 1, IdleRepair: 2 * time.Second}, AllowJPEG: true,
				VideoProvider: encoder, VideoCodecs: []media.Codec{media.AV1},
			})
			for tab.screen.Empty() {
				waitBrowserValue(t, window.updates)()
			}
			save := func(prefix, state string) {
				t.Helper()
				img := tester.Image()
				require.Equal(t, image.Pt(tt.width, tt.height), img.Bounds().Size())
				file, err := os.Create(filepath.Join(out, fmt.Sprintf("app-%s-%s-%d-%s.png", prefix, tt.locale, tt.width, state)))
				require.NoError(t, err)
				require.NoError(t, png.Encode(file, img))
				require.NoError(t, file.Close())
			}
			// 1. 通过真实 Session 显示视频，并在修复前截取展开状态。
			require.NoError(t, capture.PublishOwned(remoteDesktopPattern(t, image.Pt(960, 600), 7)))
			for decoder.releases.Load() == 0 {
				waitBrowserValue(t, window.updates)()
			}
			// 解码器释放后，下一次画面提交包含视频像素。
			for {
				tester.Frame()
				img := tester.Image()
				if bytes.Contains(img.Pix, []byte{44, 80, 112, 255, 44, 80, 112, 255}) {
					break
				}
				waitBrowserValue(t, window.updates)()
			}
			if tt.touch {
				require.NoError(t, tester.Click(d.t("desktop.more")))
			} else {
				require.NoError(t, tester.Click(d.t("desktop.keys")))
			}
			tester.Advance(250 * time.Millisecond)
			save("video", "expanded")
			tab.moreOpen.Set(false)
			tab.keysOpen.Set(false)
			// 2. 采集不再变化时，服务端发送同序号无损修复。
			waitBrowserValue(t, window.updates)()
			tab.setReadOnly(true)
			tester.Advance(250 * time.Millisecond)
			if tt.touch {
				require.NoError(t, tester.Click(d.t("desktop.more")))
				tester.Advance(250 * time.Millisecond)
			}
			save("repair", "readonly")
			// 3. 关闭来源，检查失败状态仍允许重试。
			require.NoError(t, capture.Close())
			for tab.failureCause == nil {
				waitBrowserValue(t, window.updates)()
			}
			tester.Advance(250 * time.Millisecond)
			require.True(t, tester.HasText(d.t("desktop.reconnect")))
			save("repair", "retry")
			require.NoError(t, tester.Click(d.t("desktop.reconnect")))
			require.Equal(t, defs.LocalExecutorID, waitBrowserValue(t, client.attaches))
		})
	}
}

// TestRemoteDesktopVisual 检查有损区域、整屏修复和解码器释放。
func TestRemoteDesktopVisual(t *testing.T) {
	const side = 257
	bounds := image.Rect(0, 0, side, side)
	region := image.Rect(254, 254, 257, 257)
	pngRegion := image.Rect(17, 20, 20, 22)
	red := color.RGBA{R: 180, A: 255}
	blue := color.RGBA{B: 200, A: 255}
	for _, tt := range []struct {
		name    string
		mode    session.VisualMode
		changed image.Rectangle
	}{
		{"JPEG 和 PNG", session.VisualRaster, region},
		{"局部视频", session.VisualRegion, region},
		{"全屏视频", session.VisualVideo, bounds},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// 1. 从精确底图开始，只在有损画面覆盖的区域看到新颜色。
			exact := remoteDesktopSolidFrame(t, bounds.Size(), red)
			exactFrame := frame.Frame{Buffer: exact, Sequence: 1}
			screen, _, err := drawRemoteDesktopVisual(t.Context(), nil, session.VisualUpdate{Mode: session.VisualLossless, Frame: exactFrame}, nil)
			require.NoError(t, err)
			provider := &remoteDesktopFixtureCodec{color: blue}
			decoder := &session.CodecDecoder{Provider: provider}
			defer decoder.Close()
			update := session.VisualUpdate{Mode: tt.mode, Frame: exactFrame, Region: region}
			update.Video = session.VideoPacket{Codec: media.AV1, Size: tt.changed.Size(), Sequence: 2, Reset: true, Keyframe: true, TimeScale: 90_000, Data: []byte{1}}
			want := blue
			var wantDamage []image.Rectangle
			pngPixels := image.NewRGBA(image.Rectangle{Max: pngRegion.Size()})
			if tt.mode == session.VisualRaster {
				img := image.NewRGBA(image.Rectangle{Max: region.Size()})
				for y := range region.Dy() {
					for x := range region.Dx() {
						img.SetRGBA(x, y, blue)
					}
				}
				var payload bytes.Buffer
				require.NoError(t, jpeg.Encode(&payload, img, nil))
				decoded, err := jpeg.Decode(bytes.NewReader(payload.Bytes()))
				require.NoError(t, err)
				want = color.RGBAModel.Convert(decoded.At(0, 0)).(color.RGBA)
				for y := range pngRegion.Dy() {
					for x := range pngRegion.Dx() {
						pngPixels.SetRGBA(x, y, color.RGBA{R: uint8(x * 50), G: uint8((y + 1) * 90), B: 64, A: 255})
					}
				}
				var pngPayload bytes.Buffer
				require.NoError(t, png.Encode(&pngPayload, pngPixels))
				update.Raster = session.RasterUpdate{Sequence: 2, Size: bounds.Size(), Rects: []session.RasterRect{
					{Rect: region, Codec: session.RasterJPEG, Data: payload.Bytes()},
					{Rect: pngRegion, Codec: session.RasterPNG, Data: pngPayload.Bytes()},
				}}
				wantDamage = []image.Rectangle{region, pngRegion}
			}
			screen, damage, err := drawRemoteDesktopVisual(t.Context(), screen, update, decoder)
			require.NoError(t, err)
			if tt.mode == session.VisualRaster {
				require.Equal(t, wantDamage, damage)
			}
			for y := range side {
				for x := range side {
					c := red
					if image.Pt(x, y).In(tt.changed) {
						c = want
					}
					if tt.mode == session.VisualRaster && image.Pt(x, y).In(pngRegion) {
						c = pngPixels.RGBAAt(x-pngRegion.Min.X, y-pngRegion.Min.Y)
					}
					if screen.RGBAAt(x, y) != c {
						t.Fatalf("(%d,%d) = %v, want %v", x, y, screen.RGBAAt(x, y), c)
					}
				}
			}
			if tt.mode != session.VisualRaster {
				require.EqualValues(t, 1, provider.releases.Load())
			}
			require.Equal(t, []byte{0, 0, 180, 255}, exact.Row(256, 256, 1))
			// 2. 同一个采集序号的修复帧覆盖整屏，不依赖增量区域。
			exactFrame.Sequence = 2
			exactFrame.Damage = []image.Rectangle{image.Rect(0, 0, 1, 1)}
			screen, damage, err = drawRemoteDesktopVisual(t.Context(), screen, session.VisualUpdate{Mode: session.VisualLossless, Frame: exactFrame, Reset: true}, decoder)
			require.NoError(t, err)
			require.Equal(t, []image.Rectangle{bounds}, damage)
			for y := range side {
				for x := range side {
					if screen.RGBAAt(x, y) != red {
						t.Fatalf("修复后 (%d,%d) = %v", x, y, screen.RGBAAt(x, y))
					}
				}
			}
		})
	}
}

// remoteDesktopFixtureCodec 通过真实 Session 协商 AV1，测试只替换编解码器。
type remoteDesktopFixtureCodec struct {
	color                                color.RGBA
	decodeErr                            error
	probes, decoders, encoders, releases atomic.Int32
}

func (p *remoteDesktopFixtureCodec) Probe(context.Context) ([]video.Capability, error) {
	p.probes.Add(1)
	return []video.Capability{{Codec: media.AV1, Decode: true, Encode: true}, {Codec: media.H265, Decode: true, NativeOnly: true}, {Codec: media.VP9, Encode: true}}, nil
}
func (p *remoteDesktopFixtureCodec) OpenDecoder(_ context.Context, cfg video.DecoderConfig) (video.Decoder, error) {
	p.decoders.Add(1)
	if p.decodeErr != nil {
		return nil, p.decodeErr
	}
	pixels, err := frame.New(cfg.Size.X, cfg.Size.Y, 0)
	if err != nil {
		return nil, err
	}
	fillRemoteDesktopTestPixels(pixels, p.color)
	return &remoteDesktopFixtureDecoder{pixels: pixels, releases: &p.releases}, nil
}
func (p *remoteDesktopFixtureCodec) OpenEncoder(_ context.Context, cfg video.EncoderConfig) (video.Encoder, error) {
	p.encoders.Add(1)
	return &remoteDesktopFixtureEncoder{codec: cfg.Codec}, nil
}

type remoteDesktopFixtureDecoder struct {
	pixels   *frame.Buffer
	sample   media.Sample
	releases *atomic.Int32
}

func (d *remoteDesktopFixtureDecoder) Send(_ context.Context, sample media.Sample) error {
	d.sample = sample
	return nil
}
func (d *remoteDesktopFixtureDecoder) Receive(context.Context) (*video.Picture, error) {
	return video.NewPixels(d.pixels, d.sample.PTS, d.sample.TimeScale, func() { d.releases.Add(1) })
}
func (*remoteDesktopFixtureDecoder) Flush(context.Context) error { return nil }
func (*remoteDesktopFixtureDecoder) Close() error                { return nil }

type remoteDesktopFixtureEncoder struct {
	codec  media.Codec
	sample media.Sample
}

func (e *remoteDesktopFixtureEncoder) Send(_ context.Context, i video.Input) error {
	e.sample = media.Sample{Codec: e.codec, TimeScale: i.TimeScale, PTS: i.PTS, Keyframe: i.ForceKeyframe, Data: []byte{1}}
	return nil
}
func (e *remoteDesktopFixtureEncoder) Receive(context.Context) (media.Sample, error) {
	return e.sample, nil
}
func (*remoteDesktopFixtureEncoder) Flush(context.Context) error { return nil }
func (*remoteDesktopFixtureEncoder) Close() error                { return nil }

// remoteDesktopSolidFrame 为测试生成指定颜色的画面。
func remoteDesktopSolidFrame(t *testing.T, size image.Point, c color.RGBA) *frame.Buffer {
	t.Helper()
	pixels, err := frame.New(size.X, size.Y, 0)
	require.NoError(t, err)
	fillRemoteDesktopTestPixels(pixels, c)
	return pixels
}
func fillRemoteDesktopTestPixels(pixels *frame.Buffer, c color.RGBA) {
	for y := range pixels.Height {
		for x := range pixels.Width {
			copy(pixels.Row(y, x, 1), []byte{c.B, c.G, c.R, 255})
		}
	}
}

// TestRemoteDesktopDecodeRetry 验证解码失败只重连一次，且保留最后一帧。
func TestRemoteDesktopDecodeRetry(t *testing.T) {
	for _, mode := range []string{"继续看 JPEG 或无损", "第二次接入失败"} {
		t.Run(mode, func(t *testing.T) {
			// 1. 协商视频，先显示无损底图，再让解码器报告失败。
			decoder := &remoteDesktopFixtureCodec{decodeErr: fmt.Errorf("test decode failure")}
			encoder := &remoteDesktopFixtureCodec{}
			d, tab, client, window := newRemoteDesktopTestWindow(t, decoder)
			capture := newRemoteDesktopTestSource(t)
			config := session.ServerConfig{TrustedStream: true, Hybrid: &session.AdaptiveVideoPolicy{EnterFrames: 1}, AllowJPEG: true, VideoProvider: encoder, VideoCodecs: []media.Codec{media.AV1}}
			firstStopped := startRemoteDesktopTestVisualSession(t, client, capture, nil, config)
			for tab.screen.Empty() {
				waitBrowserValue(t, window.updates)()
			}
			first := tab.tiles[0]
			require.NoError(t, capture.PublishOwned(remoteDesktopPattern(t, image.Pt(64, 48), 7)))
			waitBrowserValue(t, client.attaches)
			waitBrowserValue(t, firstStopped)
			require.Same(t, first, tab.tiles[0])
			require.EqualValues(t, 1, decoder.decoders.Load())
			require.EqualValues(t, 1, decoder.probes.Load())

			// 2. 第二次不探测也不协商视频，失败后只在本标签报错。
			if mode == "第二次接入失败" {
				want := &desktopwire.DesktopError{Code: desktopwire.DesktopErrorEnvdMissing, Message: "missing", InstallCommand: "install"}
				sendRemoteDesktopTestStream(t, client, remoteDesktopErrorStream{err: want})
				for tab.failureCause == nil {
					waitBrowserValue(t, window.updates)()
				}
				require.ErrorIs(t, tab.failureCause, want)
				require.Empty(t, client.attaches)
				require.Empty(t, tab.tiles)
				require.Nil(t, tab.sendQueue)
				tab.sendInput(remoteDesktopInput{Kind: "key", Key: "a", Down: true})
				require.Empty(t, capture.Events())
				tester := ui.NewTester(d.view, 800, 600)
				require.NoError(t, tester.Click(d.t("retry")))
				waitBrowserValue(t, client.attaches)
				require.EqualValues(t, 2, decoder.probes.Load())
				return
			}
			startRemoteDesktopTestVisualSession(t, client, capture, nil, config)
			for tab.tiles[0] == first {
				waitBrowserValue(t, window.updates)()
			}
			require.NoError(t, capture.PublishOwned(remoteDesktopPattern(t, image.Pt(64, 48), 29)))
			waitBrowserValue(t, window.updates)()
			require.EqualValues(t, 1, encoder.encoders.Load())
			require.EqualValues(t, 1, decoder.probes.Load())
			require.Greater(t, len(d.remoteDesktopViewMenu(tab)[1].Rows()), 0, "自动回退后仍可手选编码")
		})
	}
}

type remoteDesktopErrorStream struct{ err error }

func (s remoteDesktopErrorStream) Read([]byte) (int, error)  { return 0, s.err }
func (s remoteDesktopErrorStream) Write([]byte) (int, error) { return 0, s.err }
func (remoteDesktopErrorStream) Close() error                { return nil }

func sendRemoteDesktopTestStream(t *testing.T, client *remoteDesktopTestClient, stream io.ReadWriteCloser) {
	t.Helper()
	select {
	case client.streams <- stream:
	case <-time.After(3 * time.Second):
		t.Fatal("应用没有接入桌面流")
	}
}

// remoteDesktopPattern 构造变化足够多的画面，触发真实 Session 的视频或 JPEG 路径。
func remoteDesktopPattern(t *testing.T, size image.Point, seed int) *frame.Buffer {
	t.Helper()
	pixels, err := frame.New(size.X, size.Y, 0)
	require.NoError(t, err)
	var n = uint32(seed)
	for y := range size.Y {
		for x := range size.X {
			n = n*1664525 + 1013904223
			copy(pixels.Row(y, x, 1), []byte{byte(n >> 24), byte(n >> 16), byte(n >> 8), 255})
		}
	}
	return pixels
}

// TestRemoteDesktopVisualResize 检查边缘图块和尺寸改变后的输入坐标。
func TestRemoteDesktopVisualResize(t *testing.T) {
	for _, side := range []int{257, 256} {
		t.Run(fmt.Sprint(side), func(t *testing.T) {
			// 1. 显示 64 像素宽的桌面后，更新为新尺寸。
			d, tab, client, window := newRemoteDesktopTestWindow(t, nil)
			tester := ui.NewTester(func() { d.themed(func() { d.remoteDesktopView(tab) }) }, 257, 257)
			capture := newRemoteDesktopTestSource(t)
			startRemoteDesktopTestSession(t, client, capture, nil)
			for tab.screen.Empty() {
				waitBrowserValue(t, window.updates)()
			}
			red := color.RGBA{R: 255, A: 255}
			require.NoError(t, capture.PublishOwned(remoteDesktopSolidFrame(t, image.Pt(side, side), red)))
			for tab.screen.Dx() != side {
				waitBrowserValue(t, window.updates)()
			}
			tester.Frame()
			// 2. 右下角显示新画面，并映射到调整尺寸后的像素。
			require.Equal(t, red, tester.Image().RGBAAt(256, 256))
			x, y, ok := tab.getRemotePoint(256.5, 256.5)
			require.True(t, ok)
			require.Equal(t, image.Pt(side-1, side-1), image.Pt(x, y))
		})
	}
}

// remoteDesktopControlSource 提供可换的两台显示器及一次可控的尺寸拒绝。
type remoteDesktopControlSource struct {
	*memory.Desktop
	operations chan string
	count      int
}

func (p *remoteDesktopControlSource) ListDisplays(context.Context) ([]desktop.Display, error) {
	return []desktop.Display{{ID: "main", Name: "Studio", PixelSize: image.Pt(64, 48)}, {ID: "other", Name: "Side", PixelSize: image.Pt(96, 72)}}[:p.count], nil
}
func (*remoteDesktopControlSource) DisplayModes(_ context.Context, id string) ([]desktop.DisplayMode, error) {
	if id == "other" {
		return []desktop.DisplayMode{{ID: "mode-2", PixelSize: image.Pt(96, 72), Current: true}}, nil
	}
	return []desktop.DisplayMode{{ID: "mode-1", PixelSize: image.Pt(64, 48), Current: true}}, nil
}
func (p *remoteDesktopControlSource) SetDisplayMode(_ context.Context, id, mode string) error {
	p.operations <- "mode:" + id + ":" + mode
	return nil
}
func (p *remoteDesktopControlSource) Switch(_ context.Context, spec desktop.Spec) error {
	p.operations <- "switch:" + spec.DisplayID
	if spec.DisplayID == "main" {
		return fmt.Errorf("display rejected")
	}
	pixels, err := frame.New(96, 72, 0)
	if err != nil {
		return err
	}
	return p.PublishOwned(pixels)
}
func (p *remoteDesktopControlSource) Resize(_ context.Context, size image.Point) error {
	p.operations <- fmt.Sprintf("resize:%dx%d", size.X, size.Y)
	return fmt.Errorf("size rejected")
}

// TestRemoteDesktopControls 通过真实会话验证菜单取远端数据以及操作失败后仍能输入。
func TestRemoteDesktopControls(t *testing.T) {
	for _, tc := range []struct {
		name   string
		count  int
		resize bool
	}{{"无能力", 0, false}, {"单显示器", 1, false}, {"两台显示器和任意尺寸", 2, true}} {
		t.Run(tc.name, func(t *testing.T) {
			d, tab, client, window := newRemoteDesktopTestWindow(t)
			capture := &remoteDesktopControlSource{Desktop: newRemoteDesktopTestSource(t), operations: make(chan string, 8), count: tc.count}
			d.preferences.Language = "en"
			cfg := session.ServerConfig{TrustedStream: true, AllowInput: true, AllowResize: tc.resize}
			if tc.count != 0 {
				cfg.Displays = capture
				cfg.AllowDisplayManagement = true
			}
			startRemoteDesktopTestVisualSession(t, client, capture, nil, cfg)
			for tab.screen.Empty() || len(tab.displays.Peek()) != tc.count {
				waitBrowserValue(t, window.updates)()
			}
			tester := ui.NewTester(d.view, 1280, 820)
			_, display := tester.Find(d.t("desktop.display"))
			_, resolution := tester.Find(d.t("desktop.resolution"))
			require.Equal(t, tc.count > 1, display)
			require.Equal(t, tc.count > 0, resolution)
			if tc.count == 1 {
				require.NoError(t, tester.Click(d.t("desktop.resolution")))
				require.True(t, tester.HasText("64×48"))
				require.False(t, tester.HasText(d.t("desktop.customResolution")))
			}
			if tc.count != 2 {
				return
			}
			// 1. 菜单展示远端显示器，切换后使用新显示器的模式。
			require.Empty(t, tab.displayID.Peek())
			require.NoError(t, tester.Click(d.t("desktop.resolution")))
			require.False(t, tester.HasText("64×48"))
			require.True(t, tester.HasText(d.t("desktop.customResolution")))
			tab.presetsOpen.Set(false)
			tester.Frame()
			require.NoError(t, tester.Click(d.t("desktop.display")))
			require.NoError(t, tester.Click("Side"))
			require.Equal(t, "switch:other", waitBrowserValue(t, capture.operations))
			for tab.screen.Dx() != 96 || tab.displayID.Peek() != "other" {
				waitBrowserValue(t, window.updates)()
			}
			tester.Frame()
			require.NoError(t, tester.Click(d.t("desktop.resolution")))
			require.NoError(t, tester.Click("96×72"))
			require.Equal(t, "mode:other:mode-2", waitBrowserValue(t, capture.operations))
			// 2. 自定义尺寸失败留在弹窗，切换显示器失败用 Toast。
			require.NoError(t, tester.Click(d.t("desktop.resolution")))
			require.NoError(t, tester.Click(d.t("desktop.customResolution")))
			tester.Advance(250 * time.Millisecond)
			require.NoError(t, tester.Click("Confirm"))
			require.Equal(t, "resize:96x72", waitBrowserValue(t, capture.operations))
			for !tab.resolutionRejected.Peek() {
				waitBrowserValue(t, window.updates)()
			}
			tester.Advance(250 * time.Millisecond)
			require.True(t, tester.HasText("local did not accept this resolution."))
			require.NoError(t, tester.Click(d.t("cancel")))
			tester.Advance(250 * time.Millisecond)
			require.NoError(t, tester.Click(d.t("desktop.display")))
			require.NoError(t, tester.Click("Studio"))
			require.Equal(t, "switch:main", waitBrowserValue(t, capture.operations))
			for !tester.HasText("local did not switch displays.") {
				waitBrowserValue(t, window.updates)()
				tester.Frame()
			}
			tester.Frame()
			require.True(t, tester.HasText("local did not switch displays."))
			require.NoError(t, tester.Focus(fmt.Sprintf(d.t("desktop.canvas"), "local")))
			tester.Key(0, ui.KeyEnter)
			require.Equal(t, desktop.Event{Kind: desktop.Key, Keysym: 0xff0d, Down: true}, waitBrowserValue(t, capture.Events()))
			require.Equal(t, 96, tab.screen.Dx())
		})
	}
}

// TestRemoteDesktopAppControls 截取实际工作区里的显示器菜单、只读、安装和预填终端。
func TestRemoteDesktopAppControls(t *testing.T) {
	out := os.Getenv("OPENVAALA_DESKTOP_CONTROLS_CAPTURE")
	for _, tc := range []struct {
		locale, lang, theme string
		width, height       int
		touch               bool
	}{
		{"zh-Hans", "zh-CN", "light", 1280, 820, false},
		{"en", "en", "dark", 390, 844, true},
		{"en", "en", "dark", 320, 844, true},
	} {
		t.Run(tc.locale, func(t *testing.T) {
			// 1. 截取真实 GDS1 首屏上的操作菜单，窄屏入口在「更多」。
			d, tab, client, window := newRemoteDesktopTestWindow(t)
			tab.executorID = "lab-ssh"
			d.openedConversations = map[draftKey]*desktopConversation{{d.serverID, d.workspace.record.ID}: d.workspace}
			d.preferences.Language, d.preferences.Theme = tc.lang, tc.theme
			d.mobilePlatform = &tc.touch
			if tc.width == 320 {
				d.translations = loadTranslations()
				d.translations[tc.lang]["desktop.title"] = "Remote desktop with an unusually long title"
			}
			tester := ui.NewTester(d.view, float32(tc.width), float32(tc.height))
			tester.SetLocale(tc.locale)
			save := func(name string) {
				t.Helper()
				if out == "" {
					return
				}
				tester.Advance(250 * time.Millisecond)
				img := tester.Image()
				require.Equal(t, image.Pt(tc.width, tc.height), img.Bounds().Size())
				file, err := os.Create(filepath.Join(out, fmt.Sprintf("%s-%s-%d.png", name, tc.locale, tc.width)))
				require.NoError(t, err)
				require.NoError(t, png.Encode(file, img))
				require.NoError(t, file.Close())
			}
			source := &remoteDesktopControlSource{Desktop: newRemoteDesktopTestSource(t), count: 2}
			startRemoteDesktopTestVisualSession(t, client, source, nil, session.ServerConfig{TrustedStream: true, AllowInput: true, AllowResize: true, Displays: source, AllowDisplayManagement: true})
			for tab.screen.Empty() || len(tab.displays.Peek()) != 2 {
				waitBrowserValue(t, window.updates)()
			}
			tester.Frame()
			if tc.touch {
				tab.setReadOnly(true)
				save("touch-readonly")
				eye, ok := tester.AccessByRole(ui.RoleButton, d.t("desktop.readOnly"))
				require.True(t, ok)
				keyboard, ok := tester.AccessByRole(ui.RoleButton, d.t("desktop.keyboard"))
				require.True(t, ok)
				require.True(t, eye.Checked)
				require.Equal(t, keyboard.Bounds.W, eye.Bounds.W)
				require.Equal(t, keyboard.Bounds.H, eye.Bounds.H)
				require.NoError(t, tester.Click(d.t("desktop.readOnly")))
				require.False(t, tab.readOnly.Peek())
				tester.MoveTo(ui.Point{X: 40, Y: 100})
				save("touch-control")
				require.NoError(t, tester.Click(d.t("desktop.more")))
				tester.Advance(250 * time.Millisecond)
				require.False(t, tester.HasText(d.t("desktop.customResolution")), tester.Texts())
				require.True(t, tester.HasText(d.t("desktop.remoteDisplay")), tester.Texts())
				require.False(t, tester.HasText(d.t("desktop.resolution")), tester.Texts())
			} else {
				require.NoError(t, tester.Click(d.t("desktop.display")))
			}
			require.True(t, tester.HasText("Studio"), tester.Texts())
			save("app-toolbar")
			tester.Key(0, ui.KeyEscape)
			tester.Advance(250 * time.Millisecond)
			inputMenu := "desktop.keys"
			if tc.touch {
				inputMenu = "desktop.more"
			}
			for _, choice := range []struct{ title, initial, selected string }{
				{"desktop.inputMethod", "desktop.localIMEShort", "desktop.remoteIME"},
				{"desktop.scrollDirection", "desktop.scrollDefault", "desktop.scrollReverse"},
			} {
				require.NoError(t, tester.Click(d.t(inputMenu)))
				require.True(t, tester.HasText(d.t(choice.initial)), tester.Texts())
				save("app-input-menu")
				require.NoError(t, tester.Click(d.t(choice.title)))
				require.True(t, tester.HasText(d.t(choice.selected)), tester.Texts())
				save(choice.title)
				require.NoError(t, tester.Click(d.t(choice.selected)))
				tester.Advance(250 * time.Millisecond)
			}
			require.True(t, d.preferences.DesktopRemoteIME)
			require.True(t, d.preferences.DesktopReverseScroll)
			require.NoError(t, tester.Click(d.t("desktop.readOnly")))
			require.True(t, tab.readOnly.Peek())
			save("app-readonly")
			// 2. 检查授权错误页和实际握手的安装入口，再点击安装按钮打开终端。
			d.hideRemoteDesktop(tab)
			for _, failure := range []struct {
				code                                desktopwire.DesktopErrorCode
				executor, profileID, title, install string
				wantSystemSettings                  bool
			}{
				{desktopwire.DesktopErrorPermissionRequired, "local", localServerID, "desktop.permissionRequired", "", goruntime.GOOS == "darwin"},
				{desktopwire.DesktopErrorPermissionRequired, "lab-ssh", localServerID, "desktop.permissionRequired", "", false},
				{desktopwire.DesktopErrorPermissionRequired, "local", "remote", "desktop.permissionRequired", "", false},
				{desktopwire.DesktopErrorEnvdMissing, "lab-ssh", localServerID, "desktop.envdMissing", "desktop.installHost", false},
				{desktopwire.DesktopErrorEnvironmentMissing, "lab-ssh", localServerID, "desktop.environmentMissing", "desktop.installEnvironment", false},
			} {
				if failure.install == "" {
					// 每个执行器用自己的标签，已挂载的视图不会更换来源。
					permissionDesktop := testDesktop()
					permissionDesktop.mobilePlatform = &tc.touch
					permissionDesktop.preferences.Language = tc.lang
					openIdleConversation(permissionDesktop, "")
					w := permissionDesktop.workspace
					w.server.profileID = failure.profileID
					w.openRemoteDesktop(w.selectedPane, failure.executor)
					permissionTab := w.selectedPane.getSelectedTab().(*remoteDesktopTab)
					permissionTab.failureCause = &desktopwire.DesktopError{Code: failure.code}
					view := ui.NewTester(permissionDesktop.view, float32(tc.width), float32(tc.height))
					require.True(t, view.HasText(fmt.Sprintf(d.t(failure.title), failure.executor)), view.Texts())
					require.True(t, view.HasText(d.t("desktop.permissionRequiredHint")), view.Texts())
					require.True(t, view.HasText(d.t("retry")), view.Texts())
					require.Equal(t, failure.wantSystemSettings, view.HasText(d.t("desktop.openSystemSettings")), view.Texts())
					view.Close()
					continue
				}
				tab.visible = true
				d.executors = []conversation.ExecutorDetails{{ID: failure.executor, Capabilities: []defs.ExecutorCapability{defs.ExecutorCapabilityDesktop, defs.ExecutorCapabilityTerminal}}}
				d.attachRemoteDesktop(tab)
				require.Equal(t, failure.executor, waitBrowserValue(t, client.attaches))
				message := "A long native diagnostic with a path: /opt/openvaala/desktop/very-long-executor-home-directory-without-spaces/session-probe/desktop-not-found."
				command := "printf 'install desktop'"
				sendRemoteDesktopTestStream(t, client, remoteDesktopErrorStream{err: &desktopwire.DesktopError{Code: failure.code, Message: message, InstallCommand: command}})
				for tab.failureCause == nil {
					waitBrowserValue(t, window.updates)()
				}
				tester.Frame()
				require.True(t, tester.HasText(fmt.Sprintf(d.t(failure.title), failure.executor)), tester.Texts())
				require.True(t, tester.HasText(d.t("retry")))
				require.Equal(t, failure.wantSystemSettings, tester.HasText(d.t("desktop.openSystemSettings")), tester.Texts())
				require.True(t, tester.HasText(d.t(failure.install)), tester.Texts())
				retry, retryOK := tester.Find(d.t("retry"))
				primary, primaryOK := tester.Find(d.t(failure.install))
				require.True(t, retryOK && primaryOK)
				require.InDelta(t, primary.Y+primary.H/2, retry.Y+retry.H/2, 1)
				require.LessOrEqual(t, retry.X+retry.W, primary.X)
				save("app-install-" + string(failure.code))
				if failure.code == desktopwire.DesktopErrorEnvdMissing {
					d.hideRemoteDesktop(tab)
					continue
				}
				recorded := &terminalClient{}
				d.client = recorded
				d.executors = []conversation.ExecutorDetails{{ID: "lab-ssh", Kind: defs.ExecutorKindSSH, WorkspaceDirectory: "/home/lab/work"}}
				require.NoError(t, tester.Click(d.t(failure.install)))
				term, ok := d.workspace.selectedPane.getSelectedTab().(*terminalTab)
				require.True(t, ok)
				for term.phase != terminalRunning {
					waitBrowserValue(t, window.updates)()
				}
				d.handleTerminalOutput(d.serverConnection, &runtimeclient.TerminalOutput{TerminalID: "opened", Data: []byte("lab-ssh:~/work$ ")})
				for len(recorded.written) == 0 {
					waitBrowserValue(t, window.updates)()
				}
				require.Equal(t, []string{"opened:" + command}, recorded.written)
				require.Equal(t, "lab-ssh", recorded.opened[0].ExecutorID)
				require.Empty(t, recorded.opened[0].Directory)
				term.state.Write([]byte(command))
				t.Cleanup(term.state.Close)
				save("app-install-terminal")
			}
		})
	}
}

// TestRemoteDesktopMachineMenu 检查机器按工作位置排序，选择不会改变工作位置。
func TestRemoteDesktopMachineMenu(t *testing.T) {
	for _, tc := range []struct {
		name     string
		machines []string
		want     []string
		suffix   string
	}{
		{"none", nil, nil, ""},
		{"work location", []string{"local"}, []string{"local"}, ""},
		{"other machine", []string{"remote"}, []string{"remote"}, "@remote"},
		{"work location first", []string{"remote", "local"}, []string{"local", "remote"}, ""},
		{"keep listed order", []string{"third", "remote"}, []string{"third", "remote"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 保留不支持桌面的执行器，检查它不会列在菜单里。
			d := testDesktop()
			openIdleConversation(d, "")
			w, pane := d.workspace, d.workspace.selectedPane
			w.server.executors = []conversation.ExecutorDetails{{ID: "disabled"}}
			for _, id := range tc.machines {
				w.server.executors = append(w.server.executors, conversation.ExecutorDetails{ID: id, Capabilities: []defs.ExecutorCapability{defs.ExecutorCapabilityDesktop}})
			}
			actions := d.getPaneActions(w, d.getPaneActionKey(w, pane))
			if len(tc.want) == 0 {
				require.Empty(t, actions)
				return
			}
			require.Len(t, actions, 1)
			action := actions[0]
			require.Equal(t, d.t("desktop.title"), action.Title)
			require.Equal(t, tc.suffix, action.Value)
			open := []func(){action.OnSelect}
			if len(tc.want) > 1 {
				require.Len(t, action.Children, len(tc.want))
				open = nil
				for i, child := range action.Children {
					require.Equal(t, tc.want[i], child.Title)
					open = append(open, child.OnSelect)
				}
			}
			// 2. 新建与重复选择都命中该机器，不改对话设置。
			for i, selectMachine := range open {
				selectMachine()
				tab := pane.getSelectedTab().(*remoteDesktopTab)
				require.Equal(t, tc.want[i], tab.executorID)
				selectMachine()
				require.Same(t, tab, pane.getSelectedTab())
				require.Len(t, pane.tabs, i+2)
			}
			id, _ := getWorkLocation(w.record)
			require.Equal(t, "local", id)
		})
	}
}

// TestRemoteDesktopMachineMenuView 验证宽屏和触控菜单都能点击机器，并按需保存当前画面。
func TestRemoteDesktopMachineMenuView(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name          string
		width, height float32
		touch, single bool
	}{{"wide", 1280, 820, false, false}, {"phone", 390, 844, true, false}, {"phone-single", 390, 844, true, true}} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 在不同机器上保留浏览器和桌面标签。
			d := testDesktop()
			d.mobilePlatform = &tc.touch
			d.preferences.Theme = "light"
			d.preferences.Workspace.SidebarOpen, d.preferences.Workspace.Right.Open = false, false
			openIdleConversation(d, "")
			w, pane := d.workspace, d.workspace.selectedPane
			w.server.profileID = "remote-server"
			w.server.executors = []conversation.ExecutorDetails{
				{ID: "studio", Kind: defs.ExecutorKindSSH, Capabilities: []defs.ExecutorCapability{defs.ExecutorCapabilityDesktop}},
				{ID: "local", Kind: defs.ExecutorKindLocal, Capabilities: []defs.ExecutorCapability{defs.ExecutorCapabilityDesktop}},
			}
			if tc.single {
				w.server.executors = w.server.executors[:1]
			}
			name := w.record.ID.GetBrowserSessionName()
			w.openBrowser(pane, "studio", name)
			browser := pane.getSelectedTab().(*browserTab)
			browser.pageTitle = "Field notes and a much longer browser page title for the workspace"
			browser.address.Set("https://fieldnotes.example/notes")
			browser.sessions = []runtime.BrowserSessionInfo{{SessionName: name}, {SessionName: "reference"}}
			if !tc.single {
				w.openRemoteDesktop(pane, "studio")
			}
			w.selectTab(pane, 0)
			tt := ui.NewTester(d.view, tc.width, tc.height)
			defer tt.Close()
			if tc.touch {
				tt.SetInsets(40, 0, 24, 0)
			}
			click := func(label string) {
				t.Helper()
				if tc.touch {
					node, ok := tt.AccessNamed(label)
					require.True(t, ok, "%s: %v", label, tt.Texts())
					tt.FingerDown(node.Bounds.Center())
					tt.FingerUp(node.Bounds.Center())
				} else {
					require.NoError(t, tt.Click(label))
				}
				tt.Advance(time.Second)
			}
			save := func(name string) {
				t.Helper()
				if dir := os.Getenv("OPENVAALA_TAB_NAMES_CAPTURE"); dir != "" {
					var data bytes.Buffer
					require.NoError(t, png.Encode(&data, tt.Image()))
					require.NoError(t, os.WriteFile(filepath.Join(dir, tc.name+"-"+name+".png"), data.Bytes(), 0644))
				}
			}
			// 2. 打开选机器菜单并检查顺序和范围，再选择已打开的桌面。
			if tc.touch {
				click(d.t("mobile.tabs"))
			}
			if tc.single {
				require.True(t, tt.HasExactText("@studio"), tt.Texts())
				save("desktop-menu")
				click(d.t("desktop.title"))
				require.Equal(t, "studio", pane.getSelectedTab().(*remoteDesktopTab).executorID)
				return
			}
			save("tabs")
			if !tc.touch {
				click(d.t("pane.new"))
			}
			click(d.t("desktop.title"))
			first, firstOK := tt.Find("local")
			other, otherOK := tt.Find("studio")
			require.True(t, firstOK && otherOK, "%v", tt.Texts())
			require.Less(t, first.Y, other.Y)
			require.LessOrEqual(t, other.X+other.W, tc.width)
			require.LessOrEqual(t, other.Y+other.H, tc.height)
			save("desktop-menu")
			click("studio")
			require.Equal(t, "studio", pane.getSelectedTab().(*remoteDesktopTab).executorID)
			require.Len(t, pane.tabs, 3)
			// 3. 浏览器菜单只改显示名，其他会话保留原名。
			if !tc.touch {
				w.selectTab(pane, 1)
				tt.Frame()
				click(d.t("browser.more"))
				require.True(t, tt.HasExactText(d.t("browser.thisConversation")), "%v", tt.Texts())
				require.True(t, tt.HasExactText("reference"))
				require.False(t, tt.HasExactText(name))
				save("browser-sessions")
			}
		})
	}
}

// TestRemoteDesktopReadOnlyCursor 验证不移动鼠标也能切换箭头和远端光标位置。
func TestRemoteDesktopReadOnlyCursor(t *testing.T) {
	ui.TakeTurn(t)
	for _, separate := range []bool{false, true} {
		t.Run(fmt.Sprint(separate), func(t *testing.T) {
			// 1. 绘制固定底色和白色独立光标，区分本地与远端位置。
			d := testDesktop()
			tab := &remoteDesktopTab{workspace: d.workspace, attached: true, screen: image.Rect(0, 0, 200, 100), separateCursor: separate}
			bg := color.RGBA{B: 180, A: 255}
			pixels := image.NewRGBA(tab.screen)
			draw.Draw(pixels, pixels.Bounds(), image.NewUniform(bg), image.Point{}, draw.Src)
			cursor := image.NewRGBA(image.Rect(0, 0, 8, 8))
			white := color.RGBA{255, 255, 255, 255}
			draw.Draw(cursor, cursor.Bounds(), image.NewUniform(white), image.Point{}, draw.Src)
			tab.canvas, tab.canvasDirty = ui.NewCanvas(200, 100), true
			tab.tiles, tab.cursor = []*ui.Bitmap{ui.NewBitmap(pixels)}, ui.NewBitmap(cursor)
			remote := image.Pt(130, 50)
			tab.pointer = &remote
			tt := ui.NewTester(func() { d.themed(func() { d.remoteDesktopView(tab) }) }, 200, 100)
			defer tt.Close()
			tt.MoveTo(ui.Point{X: 40, Y: 50})
			// 2. 同一鼠标位置来回切换，验证系统光标及实际画出的像素。
			for _, mode := range []struct {
				readOnly bool
				cursor   s.CursorShape
			}{{false, s.CursorNone}, {true, s.CursorDefault}, {false, s.CursorNone}} {
				tab.setReadOnly(mode.readOnly)
				tt.Frame()
				require.Equal(t, mode.cursor, tt.Cursor())
				localColor, remoteColor := bg, bg
				if separate && mode.readOnly {
					remoteColor = white
				}
				if separate && !mode.readOnly {
					localColor = white
				}
				img := tt.Image()
				require.Equal(t, localColor, img.RGBAAt(42, 52))
				require.Equal(t, remoteColor, img.RGBAAt(132, 52))
			}
		})
	}
}

// TestRemoteDesktopStreamView 检查统计菜单、采样和与桌面提示的排布。
func TestRemoteDesktopStreamView(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name, theme string
		width       float32
		compact     bool
		background  color.RGBA
	}{
		{"wide-light", "light", 900, false, color.RGBA{235, 235, 235, 255}},
		{"wide-dark", "dark", 900, false, color.RGBA{30, 36, 40, 255}},
		{"phone", "light", 390, true, color.RGBA{235, 235, 235, 255}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 用固定画面和协商结果打开实际菜单。
			d := testDesktop()
			d.preferences.Theme = tc.theme
			d.mobilePlatform = &tc.compact
			tab := &remoteDesktopTab{workspace: d.workspace, executorID: defs.LocalExecutorID, visible: true, attached: true, sendQueue: &remoteDesktopInputQueue{}, screen: image.Rect(0, 0, int(tc.width), 464), decodeCodecs: []media.Codec{media.H264, media.AV1}, offeredVideo: true, streamMode: session.VisualVideo, streamCodec: media.H264}
			pixels := image.NewRGBA(tab.screen)
			draw.Draw(pixels, pixels.Bounds(), image.NewUniform(tc.background), image.Point{}, draw.Src)
			// 固定背景按生产画块尺寸切分。
			for y := 0; y < tab.screen.Dy(); y += remoteDesktopTileSize {
				for x := 0; x < tab.screen.Dx(); x += remoteDesktopTileSize {
					tab.tiles = append(tab.tiles, ui.NewBitmap(pixels.SubImage(image.Rect(x, y, x+remoteDesktopTileSize, y+remoteDesktopTileSize))))
				}
			}
			tab.canvas, tab.canvasDirty = ui.NewCanvas(tab.screen.Dx(), tab.screen.Dy()), true
			tt := ui.NewTester(func() {
				d.themed(func() {
					ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
						ui.Box().Style(s.Height(36), s.NoShrink(true)).Children(func() { d.remoteDesktopToolbar(tab, tc.compact, nil) })
						d.remoteDesktopView(tab)
					})
				})
			}, tc.width, 500)
			defer tt.Close()
			save := func(suffix string) {
				t.Helper()
				if out := os.Getenv("OPENVAALA_STREAM_VIEW_CAPTURE"); out != "" {
					var data bytes.Buffer
					require.NoError(t, png.Encode(&data, tt.Image()))
					require.NoError(t, os.WriteFile(filepath.Join(out, tc.name+suffix+".png"), data.Bytes(), 0644))
				}
			}
			open := func() {
				if tc.compact {
					require.NoError(t, tt.Click(d.t("desktop.more")))
					tt.Advance(time.Second)
				}
				require.NoError(t, tt.Click(d.t("desktop.view")))
				tt.Advance(time.Second)
			}
			open()
			require.True(t, tt.HasText("H.264"), tt.Texts())
			require.False(t, tt.HasExactText("H.265"))
			save("-menu")
			// 2. 每秒采样，只统计可见后的增量。
			require.NoError(t, tt.Click(d.t("desktop.streamInfo")))
			tt.Frame()
			tab.streamUpdates += 28
			tab.streamBytes.Add(387500)
			tt.Advance(time.Second)
			require.True(t, tt.HasText("3.1 Mbps"), tt.Texts())
			require.True(t, tt.HasText("28 帧/秒"), tt.Texts())
			save("-info")
			statsTitle := fmt.Sprintf(d.t("desktop.streamVideo"), "H.264")
			standalone, ok := tt.Find(statsTitle)
			require.True(t, ok)
			// 3. 显示版本提示，检查统计排在提示下方，取消提示后回到原位。
			tab.hostVersionMismatch.Set(&runtimeprotocol.DesktopHostVersionMismatchParams{UpgradeCommand: "echo upgrade"})
			tt.Frame()
			stats, ok := tt.Find(statsTitle)
			require.True(t, ok)
			for _, label := range []string{fmt.Sprintf(d.t("desktop.hostVersionNotice"), tab.executorID), d.t("desktop.copyUpgradeCommand"), d.t("desktop.dismissHostVersionNotice")} {
				notice, ok := tt.Find(label)
				require.True(t, ok, label)
				require.Less(t, notice.Y+notice.H, stats.Y, label)
			}
			save("-info-with-notices")
			tt.Advance(time.Second)
			require.True(t, tt.HasText("0 帧/秒"))
			tab.hostVersionMismatch.Set(nil)
			tt.Frame()
			stats, ok = tt.Find(statsTitle)
			require.True(t, ok)
			require.Equal(t, standalone.Y, stats.Y)
			// 4. 取消勾选后隐藏统计。
			open()
			require.NoError(t, tt.Click(d.t("desktop.streamInfo")))
			tt.Advance(time.Second)
			require.False(t, tt.HasText("0 帧/秒"))
		})
	}
}

// TestRemoteDesktopKeyboardBar 检查触控软键盘的按键位置、待用修饰键和关闭动作。
func TestRemoteDesktopKeyboardBar(t *testing.T) {
	ui.TakeTurn(t)
	for _, kind := range []string{"terminal", "desktop"} {
		t.Run(kind, func(t *testing.T) {
			d, _ := newTerminalTestDesktop(t)
			touch := true
			d.mobilePlatform = &touch
			term := addTerminalTab(d, "fixture", terminalRunning)
			remote := &remoteDesktopTab{workspace: d.workspace, attached: true, sendQueue: &remoteDesktopInputQueue{}, screen: image.Rect(0, 0, 200, 100)}
			tt := ui.NewTester(func() {
				d.themed(func() {
					ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
						if kind == "terminal" {
							d.terminalTabView(term)
							return
						}
						d.remoteDesktopToolbar(remote, true, nil)
						d.remoteDesktopView(remote)
					})
				})
			}, 390, 490)
			defer tt.Close()
			if kind == "desktop" {
				require.NoError(t, tt.Click(d.t("desktop.keyboard")))
				require.True(t, tt.Focused(fmt.Sprintf(d.t("desktop.canvas"), "")))
				require.NoError(t, tt.Click("Ctrl"))
			} else {
				term.screen.Focus()
			}
			tt.Frame()
			arrow, ok := tt.AccessByRole(ui.RoleButton, d.t("terminal.arrow.keys"))
			require.True(t, ok, tt.Texts())
			esc, ok := tt.AccessByRole(ui.RoleButton, "Esc")
			require.True(t, ok)
			require.InDelta(t, esc.Bounds.W, arrow.Bounds.W, 1)
			hide, ok := tt.AccessByRole(ui.RoleButton, d.t("terminal.hide.keyboard"))
			require.True(t, ok)
			secondLabel := "Esc"
			if kind == "terminal" {
				secondLabel = d.t("terminal.paste")
			}
			second, ok := tt.AccessByRole(ui.RoleButton, secondLabel)
			require.True(t, ok)
			require.InDelta(t, 4*(second.Bounds.X-hide.Bounds.X), arrow.Bounds.X-hide.Bounds.X, 1)
			if dir := os.Getenv("OPENVAALA_STREAM_VIEW_CAPTURE"); dir != "" {
				var data bytes.Buffer
				require.NoError(t, png.Encode(&data, tt.Image()))
				require.NoError(t, os.WriteFile(filepath.Join(dir, "phone-"+kind+"-keys.png"), data.Bytes(), 0600))
			}
			if kind == "desktop" {
				tt.Type("a")
				require.Equal(t, []remoteDesktopInput{{Kind: "key", Key: "Control", Down: true}, {Kind: "key", Key: "a", Down: true}, {Kind: "key", Key: "a"}, {Kind: "key", Key: "Control"}}, remote.sendQueue.inputs)
				require.NoError(t, tt.Click("Alt"))
				tt.Type("中文")
				require.Equal(t, remoteDesktopInput{Kind: "text", Text: "中文"}, remote.sendQueue.inputs[4])
				require.Zero(t, remote.keyboardModifiers.Peek())
			}
			require.NoError(t, tt.Click(d.t("terminal.hide.keyboard")))
			tt.Frame()
			_, ok = tt.AccessByRole(ui.RoleButton, d.t("terminal.arrow.keys"))
			require.False(t, ok)
		})
	}
}

// TestRemoteDesktopTouchModeMenu 从手机菜单切换模式，并检查重载时沿用选择。
func TestRemoteDesktopTouchModeMenu(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name, json string
		touchpad   bool
	}{
		{"首次打开", "", true}, {"恢复直接触控", `{"desktop_direct_touch":true}`, false}, {"旧偏好不迁移", `{"desktop_touchpad":false}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 在真实手机菜单打开单选项。
			d := testDesktop()
			touch := true
			d.mobilePlatform = &touch
			d.preferencesPath = filepath.Join(t.TempDir(), "preferences.json")
			if tc.json != "" {
				require.NoError(t, os.WriteFile(d.preferencesPath, []byte(tc.json), 0600))
				d.loadPreferences()
			}
			openIdleConversation(d, "")
			d.workspace.openRemoteDesktop(d.workspace.selectedPane, defs.LocalExecutorID)
			tab := d.workspace.selectedPane.getSelectedTab().(*remoteDesktopTab)
			d.ctx, d.cancel = context.WithCancel(t.Context())
			defer func() { d.cancel(); d.tasks.Wait() }()
			window := &testUpdateWindow{updates: make(chan func(), 256)}
			client := &remoteDesktopTestClient{attaches: make(chan string, 4), streams: make(chan io.ReadWriteCloser)}
			d.window, d.client = window, client
			d.syncRemoteDesktopVisibility()
			require.Equal(t, defs.LocalExecutorID, waitBrowserValue(t, client.attaches))
			startRemoteDesktopTestSession(t, client, newRemoteDesktopTestSource(t), nil)
			for tab.canvas == nil {
				waitBrowserValue(t, window.updates)()
			}
			require.Equal(t, tc.touchpad, tab.touchpad)
			tt := ui.NewTester(d.view, 390, 820)
			defer tt.Close()
			_, desktopMore := tt.AccessNamed(d.t("desktop.more"))
			_, dockMore := tt.AccessNamed(d.t("toggle.right.dock"))
			require.True(t, desktopMore)
			require.False(t, dockMore, "手机桌面顶栏不应另有面板按钮")
			require.NoError(t, tt.Click(d.t("desktop.more")))
			_, duplicate := tt.AccessByRole(ui.RoleMenuItemCheckBox, d.t("desktop.readOnly"))
			require.False(t, duplicate)
			require.True(t, tt.HasText(d.t("mobile.panels")))
			require.NoError(t, tt.Click(d.t("desktop.touchMode")))
			tt.Advance(time.Second)
			if dir := os.Getenv("OPENVAALA_TOUCHPAD_SCREENSHOTS"); dir != "" && tc.json == "" {
				var image bytes.Buffer
				require.NoError(t, png.Encode(&image, tt.Image()))
				require.NoError(t, os.WriteFile(filepath.Join(dir, "default-touchpad.png"), image.Bytes(), 0644))
			}
			target := "desktop.touchpad"
			if tc.touchpad {
				target = "desktop.directTouch"
			}
			require.NoError(t, tt.Click(d.t(target)))
			require.Equal(t, !tc.touchpad, tab.touchpad)
			// 2. 重新读取偏好，得到最后一次选择。
			restored := Desktop{preferencesPath: d.preferencesPath}
			restored.loadPreferences()
			require.False(t, restored.preferencesBroken)
			if tc.touchpad {
				require.JSONEq(t, "true", string(readDesktopTouchPreference(t, restored.preferencesPath)))
			} else {
				require.Empty(t, readDesktopTouchPreference(t, restored.preferencesPath))
			}
		})
	}
	t.Run("切换标签后保留面板入口", func(t *testing.T) {
		// 1. 不连接桌面也能从顶栏菜单打开工具面板。
		d := testDesktop()
		d.mobilePlatform = new(true)
		openIdleConversation(d, "")
		pane := d.workspace.selectedPane
		d.workspace.openRemoteDesktop(pane, defs.LocalExecutorID)
		tt := ui.NewTester(d.view, 390, 820)
		defer tt.Close()
		require.False(t, tt.HasExactText("Agent"))
		require.NoError(t, tt.Click(d.t("desktop.more")))
		require.NoError(t, tt.Click(d.t("mobile.panels")))
		tt.Advance(time.Second)
		require.True(t, tt.HasExactText("Agent"))
		// 2. 切回对话后点顶栏原有的按钮直接打开面板。
		ws := &d.preferences.Workspace
		ws.ToggleDock(&ws.Right)
		d.workspace.selectTab(pane, 0)
		tt.Advance(time.Second)
		_, desktopMore := tt.AccessNamed(d.t("desktop.more"))
		require.False(t, desktopMore)
		require.False(t, tt.HasExactText("Agent"))
		require.NoError(t, tt.Click(d.t("toggle.right.dock")))
		tt.Advance(time.Second)
		require.True(t, tt.HasExactText("Agent"))
	})
}

// readDesktopTouchPreference 读取保存到本机的触控选择。
func readDesktopTouchPreference(t *testing.T, path string) json.RawMessage {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var fields map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(data, &fields))
	return fields["desktop_direct_touch"]
}

// TestRemoteDesktopTouchpadCursor 检查画面使用预测位置，并且不重复绘制帧内光标。
func TestRemoteDesktopTouchpadCursor(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name     string
		separate bool
	}{{"独立光标", true}, {"帧内光标", false}} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 远端回报的旧位置与手指滑动后的本地位置不同。
			d := testDesktop()
			remote := image.Pt(60, 50)
			tab := &remoteDesktopTab{workspace: d.workspace, attached: true, screen: image.Rect(0, 0, 200, 100), touchpad: true, separateCursor: tc.separate, pointer: &remote, sendQueue: &remoteDesktopInputQueue{wake: make(chan struct{}, 1)}}
			bg := color.RGBA{B: 180, A: 255}
			fg := color.RGBA{255, 255, 255, 255}
			pixels := image.NewRGBA(tab.screen)
			draw.Draw(pixels, pixels.Bounds(), image.NewUniform(bg), image.Point{}, draw.Src)
			cursor := image.NewRGBA(image.Rect(0, 0, 8, 8))
			draw.Draw(cursor, cursor.Bounds(), image.NewUniform(fg), image.Point{}, draw.Src)
			if !tc.separate {
				draw.Draw(pixels, cursor.Bounds().Add(image.Pt(90, 50)), cursor, image.Point{}, draw.Src)
			}
			tab.canvas, tab.canvasDirty = ui.NewCanvas(200, 100), true
			tab.tiles, tab.cursor = []*ui.Bitmap{ui.NewBitmap(pixels)}, ui.NewBitmap(cursor)
			tt := ui.NewTester(func() { d.themed(func() { d.remoteDesktopView(tab) }) }, 200, 100)
			defer tt.Close()
			tt.Touch(1, ui.TouchBegan, ui.Point{X: 20, Y: 40})
			tt.Touch(1, ui.TouchMoved, ui.Point{X: 40, Y: 40})
			// 2. 预测位置只有一枚光标，旧位置不再绘制。
			img := tt.Image()
			require.Equal(t, fg, img.RGBAAt(92, 52))
			require.Equal(t, bg, img.RGBAAt(62, 52))
			if !tc.separate {
				// 3. 避开帧内图标再移动，App 不会额外叠一枚箭头。
				tt.Touch(1, ui.TouchMoved, ui.Point{X: 60, Y: 40})
				require.Equal(t, bg, tt.Image().RGBAAt(122, 52))
			}
		})
	}
}

// TestRemoteDesktopTouchpadCursorFallback 检查仅触摸板预测光标会替换看不清的图案。
func TestRemoteDesktopTouchpadCursorFallback(t *testing.T) {
	bg := color.RGBA{R: 37, G: 54, B: 75, A: 255}
	opaque := color.NRGBA{R: 250, G: 130, B: 150, A: 255}
	for _, tc := range []struct {
		name                  string
		shape                 image.Point
		transparent, separate bool
		mode, want            string
	}{
		{"small", image.Pt(8, 8), false, true, "touchpad", "arrow"},
		{"transparent", image.Pt(20, 20), true, true, "touchpad", "arrow"},
		{"normal", image.Pt(15, 16), false, true, "touchpad", "bitmap"},
		{"no-shape", image.Point{}, false, true, "touchpad", "arrow"},
		{"direct-touch", image.Pt(8, 8), false, true, "direct", "bitmap"},
		{"physical-mouse", image.Pt(8, 8), false, true, "mouse", "bitmap"},
		{"read-only", image.Pt(8, 8), false, true, "readonly", "bitmap"},
		{"embedded-cursor", image.Pt(8, 8), false, false, "touchpad", "none"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, tab, client, window := newRemoteDesktopTestWindow(t)
			touch := true
			d.mobilePlatform = &touch
			tab.touchpad = tc.mode != "direct"
			tab.setReadOnly(tc.mode == "readonly")
			tt := ui.NewTester(func() { d.themed(func() { d.remoteDesktopView(tab) }) }, 390, 844)
			defer tt.Close()
			var shape *image.NRGBA
			if tc.shape != (image.Point{}) {
				shape = image.NewNRGBA(image.Rectangle{Max: tc.shape})
				if !tc.transparent {
					// 图案从透明像素开始，末尾包含一枚可见像素。
					shape.SetNRGBA(tc.shape.X-1, tc.shape.Y-1, opaque)
				}
			}
			position := image.Pt(194, 124)
			source := &remoteDesktopCursorSource{Desktop: newRemoteDesktopTestSource(t), cursor: desktop.Cursor{Shape: shape, ShapeID: 1, Visible: shape != nil, Position: position}, updated: make(chan struct{})}
			require.NoError(t, source.PublishOwned(remoteDesktopSolidFrame(t, image.Pt(390, 250), bg)))
			startRemoteDesktopTestVisualSession(t, client, source, nil, session.ServerConfig{TrustedStream: true, AllowInput: true, DisableCursor: !tc.separate})
			for tab.screen.Empty() || tc.separate && tab.cursorShapeID != 1 {
				waitBrowserValue(t, window.updates)()
			}
			tt.Frame()
			if tc.mode == "touchpad" {
				tt.Touch(1, ui.TouchBegan, ui.Point{X: 170, Y: 400})
				if shape == nil {
					position = image.Pt(195, 125)
				}
			} else if tc.mode == "mouse" {
				tt.MoveTo(ui.Point{X: float32(position.X), Y: float32(position.Y + 297)})
			}
			img := tt.Image()
			x, y := position.X, position.Y+297
			hasArrowTail := false
			for cy := y + 10; cy < y+24; cy++ {
				for cx := x; cx < x+16; cx++ {
					hasArrowTail = hasArrowTail || img.RGBAAt(cx, cy) != bg
				}
			}
			switch tc.want {
			case "arrow":
				require.True(t, hasArrowTail, "默认箭头应超过小图案的高度")
			case "bitmap":
				r, g, b, a := opaque.RGBA()
				require.Equal(t, color.RGBA{R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(b >> 8), A: uint8(a >> 8)}, img.RGBAAt(x+tc.shape.X-1, y+tc.shape.Y-1))
			case "none":
				require.False(t, hasArrowTail)
				require.Equal(t, bg, img.RGBAAt(x+7, y+7))
			}
		})
	}
}

// remoteDesktopCursorSource 允许测试在画面和输入事件之外单独发布光标。
type remoteDesktopCursorSource struct {
	*memory.Desktop
	mu      sync.Mutex
	cursor  desktop.Cursor
	updated chan struct{}
}

func (s *remoteDesktopCursorSource) CursorSnapshot(context.Context) (desktop.Cursor, <-chan struct{}, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cursor, s.updated, nil
}

func (s *remoteDesktopCursorSource) moveCursor(position image.Point) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cursor.Position = position
	close(s.updated)
	s.updated = make(chan struct{})
}

// TestRemoteDesktopTouchpadCursorUpdates 检查迟到的 GDS1 光标回报不会移动本地光标或改变点击位置。
func TestRemoteDesktopTouchpadCursorUpdates(t *testing.T) {
	d, tab, client, window := newRemoteDesktopTestWindow(t)
	tab.touchpad = true
	tt := ui.NewTester(func() { d.themed(func() { d.remoteDesktopView(tab) }) }, 200, 200)
	defer tt.Close()
	shape := image.NewNRGBA(image.Rect(0, 0, 16, 16))
	draw.Draw(shape, image.Rect(0, 0, 4, 4), image.White, image.Point{}, draw.Src)
	source := &remoteDesktopCursorSource{Desktop: newRemoteDesktopTestSource(t), cursor: desktop.Cursor{Shape: shape, ShapeID: 1, Visible: true, Position: image.Pt(80, 90)}, updated: make(chan struct{})}
	bg := color.RGBA{B: 180, A: 255}
	fg := color.RGBA{255, 255, 255, 255}
	require.NoError(t, source.PublishOwned(remoteDesktopSolidFrame(t, image.Pt(200, 200), bg)))
	startRemoteDesktopTestVisualSession(t, client, source, nil, session.ServerConfig{TrustedStream: true, AllowInput: true})
	waitForCursor := func(want image.Point) {
		t.Helper()
		for tab.screen.Empty() || tab.pointer == nil || *tab.pointer != want {
			waitBrowserValue(t, window.updates)()
		}
		tt.Frame()
	}
	waitForCursor(image.Pt(80, 90))
	tt.Touch(1, ui.TouchBegan, ui.Point{X: 40, Y: 80})
	tt.Touch(1, ui.TouchMoved, ui.Point{X: 60, Y: 80})
	tt.Touch(1, ui.TouchEnded, ui.Point{X: 60, Y: 80})
	require.Equal(t, desktop.Event{Kind: desktop.Pointer, Position: image.Pt(110, 90), FrameSize: image.Pt(200, 200)}, waitBrowserValue(t, source.Events()))
	source.moveCursor(image.Pt(60, 70))
	waitForCursor(image.Pt(60, 70))
	require.Equal(t, fg, tt.Image().RGBAAt(111, 91))
	require.Equal(t, bg, tt.Image().RGBAAt(61, 71))
	// 画面像素尺寸变化后，同一相对位置仍可见，发送新像素坐标。
	require.NoError(t, source.PublishOwned(remoteDesktopSolidFrame(t, image.Pt(400, 400), bg)))
	for tab.screen.Dx() != 400 {
		waitBrowserValue(t, window.updates)()
	}
	tt.Frame()
	require.Equal(t, fg, tt.Image().RGBAAt(111, 91))
	p := ui.Point{X: 40, Y: 80}
	tt.Touch(2, ui.TouchBegan, p)
	tt.Touch(2, ui.TouchEnded, p)
	require.Equal(t, desktop.Event{Kind: desktop.Pointer, Position: image.Pt(220, 180), FrameSize: image.Pt(400, 400), Buttons: 1}, waitBrowserValue(t, source.Events()))
	tt.Advance(250 * time.Millisecond)
	require.Equal(t, desktop.Event{Kind: desktop.Pointer, Position: image.Pt(220, 180), FrameSize: image.Pt(400, 400)}, waitBrowserValue(t, source.Events()))
	// 只读时观察远端的新位置，恢复操作后从最后报告的位置开始。
	tab.setReadOnly(true)
	for _, x := range []int{40, 60} {
		remote := image.Pt(x, 100)
		source.moveCursor(remote)
		waitForCursor(remote)
		tt.Touch(3, ui.TouchBegan, p)
		require.Equal(t, fg, tt.Image().RGBAAt(x/2, 50))
		require.Equal(t, remote, tab.getTouchpadPixel())
		tt.Touch(3, ui.TouchEnded, p)
		require.Empty(t, source.Events())
	}
	tab.setReadOnly(false)
	tt.Touch(4, ui.TouchBegan, p)
	tt.Touch(4, ui.TouchEnded, p)
	require.Equal(t, desktop.Event{Kind: desktop.Pointer, Position: image.Pt(60, 100), FrameSize: image.Pt(400, 400), Buttons: 1}, waitBrowserValue(t, source.Events()))
}

// TestRemoteDesktopNotices 检查即时操作提示按标签去重。
func TestRemoteDesktopNotices(t *testing.T) {
	for _, notice := range []string{"desktop.inputRejected", "desktop.clipboardRejected", "desktop.resolutionRejected", "desktop.displayRejected", "desktop.remoteIMEUnavailable"} {
		t.Run(notice, func(t *testing.T) {
			d := testDesktop()
			tab := &remoteDesktopTab{executorID: "local", sendQueue: &remoteDesktopInputQueue{}}
			d.showRemoteDesktopNotice(tab, notice)
			d.showRemoteDesktopNotice(tab, notice)
			require.Len(t, d.pendingToasts, 1)
			tab.noticeTimes[notice] = time.Now().Add(-9 * time.Second)
			d.showRemoteDesktopNotice(tab, notice)
			require.Len(t, d.pendingToasts, 2)
			tab.sendQueue = nil
			delete(tab.noticeTimes, notice)
			d.showRemoteDesktopNotice(tab, notice)
			require.Len(t, d.pendingToasts, 2)
		})
	}
}

func TestRemoteDesktopHostVersionNoticeLayout(t *testing.T) {
	for _, test := range []struct {
		name, theme, language string
		width, height         int
		touch                 bool
	}{
		{"desktop", "light", "zh-CN", 1280, 800, false},
		{"phone", "dark", "en", 390, 844, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			d, tab, client, window := newRemoteDesktopTestWindow(t)
			d.mobilePlatform = &test.touch
			d.preferences.Theme, d.preferences.Language = test.theme, test.language
			tester := ui.NewTester(d.view, float32(test.width), float32(test.height))
			defer tester.Close()
			client.hostVersionMismatch = make(chan runtimeprotocol.DesktopHostVersionMismatchParams, 1)
			client.hostVersionMismatch <- runtimeprotocol.DesktopHostVersionMismatchParams{EnvdVersion: "v0.11.5", ServeVersion: "v0.11.6", UpgradeCommand: "echo upgrade"}
			capture, err := memory.NewOwned(remoteDesktopPattern(t, image.Pt(960, 600), 7))
			require.NoError(t, err)
			defer capture.Close()
			startRemoteDesktopTestSession(t, client, capture, nil)
			for tab.screen.Empty() || tab.hostVersionMismatch.Peek() == nil {
				waitBrowserValue(t, window.updates)()
			}
			tester.Frame()
			d.showRemoteDesktopNotice(tab, "desktop.inputRejected")
			tester.Advance(300 * time.Millisecond)
			message := fmt.Sprintf(d.t("desktop.hostVersionNotice"), "local")
			versionBounds, ok := tester.Find(message)
			require.True(t, ok)
			operationBounds, ok := tester.Find(fmt.Sprintf(d.t("desktop.inputRejected"), "local"))
			require.True(t, ok)
			require.True(t, operationBounds.Y+operationBounds.H <= versionBounds.Y || versionBounds.Y+versionBounds.H <= operationBounds.Y || versionBounds.X+versionBounds.W <= operationBounds.X || operationBounds.X+operationBounds.W <= versionBounds.X, "version=%+v toast=%+v", versionBounds, operationBounds)
			if out := os.Getenv("OPENVAALA_DESKTOP_TEST_CAPTURE"); out != "" {
				file, err := os.Create(filepath.Join(out, "native-"+test.name+"-version.png"))
				require.NoError(t, err)
				require.NoError(t, png.Encode(file, tester.Image()))
				require.NoError(t, file.Close())
			}
			require.NoError(t, tester.Click(d.t("desktop.dismissHostVersionNotice")))
			require.Nil(t, tab.hostVersionMismatch.Peek())
			require.False(t, tester.HasText(message))
		})
	}
}

// TestRemoteDesktopFirstPictureColor 验证重连首帧使用标签在断开期间选定的档位。
func TestRemoteDesktopFirstPictureColor(t *testing.T) {
	for _, tc := range []struct {
		name    string
		depth   frame.ColorDepth
		reduced bool
	}{
		{"32 位", frame.ColorDepthOriginal, false}, {"8 位", frame.ColorDepthOffice, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, tab, client, window := newRemoteDesktopTestWindow(t)
			d.hideRemoteDesktop(tab)
			tab.colorDepth = tc.depth
			d.syncRemoteDesktopVisibility()
			waitBrowserValue(t, client.attaches)
			show := func() uint64 {
				pixels, err := frame.New(64, 48, 0)
				require.NoError(t, err)
				for i := 0; i < len(pixels.Pix); i += 4 {
					p := i / 4
					copy(pixels.Pix[i:], []byte{byte(p), byte(p / 8), byte(p / 16), 255})
				}
				capture, err := memory.NewOwned(pixels)
				require.NoError(t, err)
				t.Cleanup(func() { capture.Close() })
				source := &remoteDesktopColorTestSource{Desktop: capture, original: pixels, firstColors: make(chan int, 1)}
				before := tab.streamBytes.Load()
				startRemoteDesktopTestVisualSession(t, client, source, nil, session.ServerConfig{TrustedStream: true})
				for tab.canvas == nil {
					waitBrowserValue(t, window.updates)()
				}
				n := waitBrowserValue(t, source.firstColors)
				require.Equal(t, tc.reduced, n <= 256)
				received := tab.streamBytes.Load() - before
				t.Logf("首帧源色数 %d，收到 %d 字节（含握手）", n, received)
				return received
			}
			first := show()
			d.hideRemoteDesktop(tab)
			d.syncRemoteDesktopVisibility()
			waitBrowserValue(t, client.attaches)
			require.Equal(t, first, show())
		})
	}
}

type remoteDesktopColorTestSource struct {
	*memory.Desktop
	original    *frame.Buffer
	firstColors chan int
	first       sync.Once
}

func (s *remoteDesktopColorTestSource) SetColorDepth(_ context.Context, depth frame.ColorDepth) error {
	pixels, err := depth.ReduceColors(s.original)
	if err != nil {
		return err
	}
	return s.PublishOwned((frame.PixelFrame{Buffer: pixels}).Materialize().Buffer)
}

func (s *remoteDesktopColorTestSource) Snapshot(ctx context.Context) (frame.Frame, <-chan struct{}, error) {
	picture, updated, err := s.Desktop.Snapshot(ctx)
	if err == nil {
		s.first.Do(func() {
			colors := map[[4]byte]struct{}{}
			for i := 0; i < len(picture.Buffer.Pix); i += 4 {
				colors[[4]byte(picture.Buffer.Pix[i:])] = struct{}{}
			}
			s.firstColors <- len(colors)
		})
	}
	return picture, updated, err
}

func TestRemoteDesktopSessionWarning(t *testing.T) {
	for _, tc := range []struct {
		name        string
		wantWarning bool
	}{
		{"user closed", false},
		{"invalid wire header", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := telemetrytest.NewPipeline(t)
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			d := &Desktop{ctx: telemetry.ContextWithTelemetry(ctx, logs.Telemetry)}
			client := &remoteDesktopTestClient{attaches: make(chan string, 1), streams: make(chan io.ReadWriteCloser, 1)}
			permissionTimer := time.NewTimer(time.Minute)
			defer permissionTimer.Stop()
			if tc.wantWarning {
				viewer, host := net.Pipe()
				defer host.Close()
				stop := context.AfterFunc(ctx, func() { host.Close() })
				defer stop()
				client.streams <- viewer
				go func() {
					// 1. 接收握手后发一条保留字段不为零的响应。
					if _, err := io.CopyN(io.Discard, host, 60); err == nil {
						var badHeader [12]byte
						badHeader[0], badHeader[1] = 1, 1
						_, _ = host.Write(badHeader[:])
					}
				}()
			} else {
				cancel()
			}
			err := d.runRemoteDesktopSession(ctx, client, &remoteDesktopTab{}, 0, "test-executor", nil, nil, nil, nil, false, permissionTimer)
			warnings := logs.GetLogRecords(t, "desktop viewer session ended")
			if !tc.wantWarning {
				require.ErrorIs(t, err, context.Canceled)
				require.Empty(t, warnings)
				return
			}
			require.ErrorIs(t, err, session.ErrProtocol)
			require.Len(t, warnings, 1)
			require.Equal(t, "WARN", warnings[0]["level"])
			require.Equal(t, "test-executor", warnings[0]["executor"])
			require.Equal(t, err.Error(), warnings[0]["error"])
			require.Contains(t, warnings[0], "desktop_id")
			require.Contains(t, warnings[0], "visual_sequence")
			require.Contains(t, warnings[0], "visual_mode")
			t.Log(warnings[0])
		})
	}
}
