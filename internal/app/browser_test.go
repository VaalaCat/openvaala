package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
)

// browserTestClient 记录原生标签页提交的浏览器请求。
type browserTestClient struct {
	attachError  error
	controlError error
	picks        chan runtimeprotocol.BrowserPickParams
	elements     chan *runtime.BrowserElementInfo
	runtimeclient.Client
	// attached 保存接入时的导航地址。
	attached chan string
	// replies 由测试控制接入成功时机。
	replies chan string
	// detached 保存已释放的接入。
	detached chan string
	// controls 保存页面操作。
	controls    chan runtime.ControlBrowserParams
	sendBrowser func(context.Context, *runtimeprotocol.BrowserMessageParams) error
}

// ListBrowserSessions 返回一个已开启串流的会话。
func (c *browserTestClient) ListBrowserSessions(ctx context.Context, p *runtime.ListBrowserSessionsParams) (*runtime.ListBrowserSessionsResult, error) {
	// 1. 对应当前执行器提供测试会话。
	return &runtime.ListBrowserSessionsResult{ExecutorID: p.ExecutorID, Sessions: []runtime.BrowserSessionInfo{{SessionName: "shared", Enabled: true}}}, nil
}

// AttachBrowser 保存导航请求后等待测试回复。
func (c *browserTestClient) AttachBrowser(ctx context.Context, p *runtime.AttachBrowserParams) (*runtimeprotocol.BrowserAttachResult, error) {
	// 1. 等待指定 ID 或取消。
	c.attached <- p.OpenURL
	if c.attachError != nil {
		return nil, c.attachError
	}
	select {
	case id := <-c.replies:
		return &runtimeprotocol.BrowserAttachResult{AttachmentID: id, StreamID: 1}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// DetachBrowser 记录已断开的接入。
func (c *browserTestClient) DetachBrowser(ctx context.Context, p *runtimeprotocol.BrowserDetachParams) error {
	// 1. 记录接入 ID。
	c.detached <- p.AttachmentID
	return nil
}

// SendBrowser 交付测试接入的输入。
func (c *browserTestClient) SendBrowser(ctx context.Context, p *runtimeprotocol.BrowserMessageParams) error {
	// 1. 按用例控制发送完成时机。
	if c.sendBrowser != nil {
		return c.sendBrowser(ctx, p)
	}
	return nil
}

// ControlBrowser 保存操作及其目标标签页。
func (c *browserTestClient) ControlBrowser(ctx context.Context, p *runtime.ControlBrowserParams) error {
	// 1. 记录请求。
	c.controls <- *p
	return c.controlError
}

// newBrowserTestDesktop 建立一个接入测试浏览器的原生分栏。
func newBrowserTestDesktop(t *testing.T) (*Desktop, *browserTab, *browserTestClient, *testUpdateWindow) {
	t.Helper()
	// 1. 创建可手动调度主线程回执的窗口。
	ui.TakeTurn(t)
	d := testDesktop()
	openIdleConversation(d, "")
	d.ctx, d.cancel = context.WithCancel(t.Context())
	window := &testUpdateWindow{updates: make(chan func(), 32)}
	d.window = window
	client := &browserTestClient{picks: make(chan runtimeprotocol.BrowserPickParams, 1), elements: make(chan *runtime.BrowserElementInfo, 1), attached: make(chan string, 8), replies: make(chan string, 8), detached: make(chan string, 8), controls: make(chan runtime.ControlBrowserParams, 8)}
	d.client = client
	pane := d.workspace.selectedPane
	d.workspace.openBrowser(pane, "local", "shared")
	tab := pane.getSelectedTab().(*browserTab)
	t.Cleanup(func() { d.cancel(); d.tasks.Wait() })
	return d, tab, client, window
}

// waitBrowserValue 等待一次异步请求或界面回执。
func waitBrowserValue[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	// 1. 等待后台任务交付结果。
	select {
	case v := <-ch:
		return v
	case <-time.After(3 * time.Second):
		t.Fatal("browser callback timed out")
		var zero T
		return zero
	}
}

// TestBrowserVisibility 检查重用、切换分栏、最小化与迟到接入。
func TestBrowserVisibility(t *testing.T) {
	// 1. 打开相同目标只切换到已有标签。
	for _, scenario := range []string{"switch", "minimize", "late", "disconnect"} {
		t.Run(scenario, func(t *testing.T) {
			d, tab, client, window := newBrowserTestDesktop(t)
			pane := d.workspace.selectedPane
			d.workspace.openBrowser(pane, "local", "shared")
			if pane.getSelectedTab() != tab || len(pane.tabs) != 2 {
				t.Fatal("duplicate browser")
			}
			tab.visible = true
			d.browserWorkspace = d.workspace
			d.attachBrowser(tab, "https://example.org")
			if got := waitBrowserValue(t, client.attached); got != "https://example.org" {
				t.Fatal(got)
			}
			if scenario != "late" {
				client.replies <- "first"
				waitBrowserValue(t, window.updates)()
			}
			// 2. 隐藏接入，晚到的回复也只释放一次。
			switch scenario {
			case "minimize":
				d.windowHidden = true
			case "disconnect":
				d.connectionState = runtimeclient.ConnectionReconnecting
			default:
				d.workspace.selectTab(pane, 0)
			}
			d.syncBrowserVisibility()
			if scenario == "late" {
				client.replies <- "first"
				waitBrowserValue(t, window.updates)()
			}
			if scenario != "disconnect" && waitBrowserValue(t, client.detached) != "first" {
				t.Fatal("wrong detach")
			}
			if tab.attachmentID != "" || tab.visible {
				t.Fatal("hidden stream still active")
			}
			// 3. 恢复可见时重新发现会话，不重放首次地址。
			d.windowHidden = false
			d.connectionState = runtimeclient.ConnectionConnected
			d.workspace.selectTab(pane, 1)
			d.syncBrowserVisibility()
			waitBrowserValue(t, window.updates)()
			if got := waitBrowserValue(t, client.attached); got != "" {
				t.Fatalf("replayed %q", got)
			}
			client.replies <- "second"
			waitBrowserValue(t, window.updates)()
			d.closePaneTab(d.workspace, pane, 1)
			if waitBrowserValue(t, client.detached) != "second" || len(client.controls) != 0 {
				t.Fatal("close should only detach")
			}
		})
	}
}

// TestBrowserKeyReleaseOnDetach 检查隐藏和队列过载时的发送收尾。
func TestBrowserKeyReleaseOnDetach(t *testing.T) {
	for _, scenario := range []string{"hide", "overload"} {
		t.Run(scenario, func(t *testing.T) {
			d, tab, client, window := newBrowserTestDesktop(t)
			keyDownStarted, keyDownCanceled := make(chan struct{}), make(chan struct{})
			allowKeyDown, allowKeyUp := make(chan struct{}), make(chan struct{})
			keyUps := make(chan string, 1)
			client.sendBrowser = func(ctx context.Context, p *runtimeprotocol.BrowserMessageParams) error {
				var msg struct{ EventType, Key string }
				if err := json.Unmarshal(p.Payload, &msg); err != nil {
					return err
				}
				switch msg.EventType {
				case "keyDown":
					close(keyDownStarted)
					select {
					case <-allowKeyDown:
					case <-ctx.Done():
						close(keyDownCanceled)
						return ctx.Err()
					}
				case "keyUp":
					keyUps <- msg.Key
					select {
					case <-allowKeyUp:
					case <-ctx.Done():
						return ctx.Err()
					}
				}
				return nil
			}
			tab.visible = true
			d.attachBrowser(tab, "")
			waitBrowserValue(t, client.attached)
			client.replies <- "a"
			waitBrowserValue(t, window.updates)()
			tab.handleBrowserKey(ui.KeyEvent{Key: ui.KeyLeft}, false)
			waitBrowserValue(t, keyDownStarted)

			if scenario == "hide" {
				d.hideBrowser(tab)
				close(allowKeyDown)
				if got := waitBrowserValue(t, keyUps); got != "ArrowLeft" {
					t.Fatalf("released %q instead of ArrowLeft", got)
				}
				select {
				case <-client.detached:
					t.Fatal("detached before keyUp was sent")
				default:
				}
				close(allowKeyUp)
			} else {
				for range cap(tab.sendQueue) {
					tab.send(map[string]any{"type": "config"})
				}
				tab.setReadOnly(true)
				waitBrowserValue(t, keyDownCanceled)
				if !tab.visible || tab.failure != "browser.overload" {
					t.Fatal("overloaded browser did not keep its retry state")
				}
			}
			if waitBrowserValue(t, client.detached) != "a" || tab.attachmentID != "" || len(tab.pressedKeys) != 0 || tab.sendQueue != nil || tab.stopSending != nil {
				t.Fatal("browser attachment was not fully released")
			}
		})
	}
}

// TestBrowserFrame 检查串行解码、候选覆盖和清屏。
func TestBrowserFrame(t *testing.T) {
	for _, scenario := range []string{"latest", "clear", "switch"} {
		t.Run(scenario, func(t *testing.T) {
			d, tab, _, window := newBrowserTestDesktop(t)
			tab.attachmentID = "a"
			frame := func(width int) {
				var raw bytes.Buffer
				if err := jpeg.Encode(&raw, image.NewRGBA(image.Rect(0, 0, width, 50)), nil); err != nil {
					t.Fatal(err)
				}
				d.handleBrowserFrame(tab, &runtimeclient.BrowserFrameReceived{AttachmentID: tab.attachmentID, JPEG: raw.Bytes()})
			}
			// 1. 主线程尚未接收第 7 帧结果时，再提交两帧。
			frame(7)
			first := waitBrowserValue(t, window.updates)
			frame(8)
			frame(9)
			// 2. 按场景交付结果或丢弃失效的画面。
			switch scenario {
			case "latest":
				first()
				if !tab.frameVisible || tab.frame.pixels.Bounds().Dx() != 7 {
					t.Fatal("first image was not displayed")
				}
				waitBrowserValue(t, window.updates)()
				if tab.frame.pixels.Bounds().Dx() != 9 {
					t.Fatal("latest image was not displayed")
				}
			case "clear", "switch":
				if scenario == "clear" {
					d.handleBrowserEvent(tab, json.RawMessage(`{"type":"frame_clear"}`))
				} else {
					d.hideBrowser(tab)
					tab.attachmentID = "b"
				}
				first()
				if tab.frameVisible {
					t.Fatal("stale image was displayed")
				}
				frame(10)
				waitBrowserValue(t, window.updates)()
				if !tab.frameVisible || tab.frame.pixels.Bounds().Dx() != 10 {
					t.Fatal("new image was not displayed")
				}
			}
		})
	}
}

// TestBrowserInput 检查留白、设备尺寸、组合输入和功能键。
func TestBrowserInput(t *testing.T) {
	// 1. JPEG 比例为 2:1，实际页面宽度为 1200。
	tab := &browserTab{frameVisible: true, bitmap: ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 100, 50))), frame: browserFrame{device: browserDevice{Width: 1200, Height: 600}}, sendQueue: make(chan json.RawMessage, 16)}
	for _, tt := range []struct {
		// box 是测试画布尺寸。
		box ui.Rect
		// point 是点击位置。
		point ui.Point
		// want 是预期远端坐标。
		want ui.Point
		// inside 是点击是否位于画面内。
		inside bool
	}{{ui.Rect{W: 400, H: 300}, ui.Point{X: 100, Y: 100}, ui.Point{X: 300, Y: 150}, true}, {ui.Rect{W: 400, H: 300}, ui.Point{Y: 25}, ui.Point{}, false}, {ui.Rect{W: 600, H: 200}, ui.Point{X: 50}, ui.Point{}, false}, {ui.Rect{W: 600, H: 200}, ui.Point{X: 300, Y: 100}, ui.Point{X: 600, Y: 300}, true}} {
		tab.bounds = tt.box
		x, y, ok := tab.getBrowserPoint(tt.point.X, tt.point.Y)
		if ok != tt.inside || x != tt.want.X || y != tt.want.Y {
			t.Fatalf("%+v -> %v %v %v", tt, x, y, ok)
		}
	}
	// 2. 字符键不重复发送，组合结束只提交确认文字。
	tab.handleBrowserKey(ui.KeyEvent{Key: ui.KeyA}, false)
	tab.ReplaceText(nil, "a")
	tab.handleBrowserKey(ui.KeyEvent{Key: ui.KeyA}, true)
	tab.SetMarkedText(nil, "zhong", ui.TextInputRange{Start: 5, End: 5})
	tab.handleBrowserKey(ui.KeyEvent{Key: ui.KeyEnter}, false)
	tab.ReplaceText(nil, "中")
	tab.handleBrowserKey(ui.KeyEvent{Key: ui.KeyLeft}, false)
	tab.handleBrowserKey(ui.KeyEvent{Key: ui.KeyLeft}, true)
	if len(tab.sendQueue) != 4 {
		t.Fatalf("events = %d", len(tab.sendQueue))
	}
	for _, want := range []string{"a", "中", "keyDown", "keyUp"} {
		var got map[string]any
		if err := json.Unmarshal(<-tab.sendQueue, &got); err != nil || got["text"] != want && got["eventType"] != want {
			t.Fatalf("%v, %v", got, err)
		}
	}
	// 3. 原生点击保留系统计数，点击前的合并移动不会迟发。
	for _, count := range []int{1, 2, 3} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			d, tab, _, _ := newBrowserTestDesktop(t)
			tab.attachmentID = "test"
			tab.sendQueue = make(chan json.RawMessage, 8)
			tab.frameVisible = true
			tab.bitmap = ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 100, 50)))
			tab.frame.device = browserDevice{Width: 100, Height: 50}
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.browserView(tab) })
			}, 640, 400)
			defer tester.Close()
			point := ui.Point{X: 320, Y: 200}
			tester.PressButton(point, 0, count)
			tester.ReleaseButton(point, 0)
			tester.Advance(40 * time.Millisecond)
			for _, want := range []string{"mousePressed", "mouseReleased"} {
				var event struct {
					EventType  string
					ClickCount int
				}
				if err := json.Unmarshal(waitBrowserValue(t, tab.sendQueue), &event); err != nil || event.EventType != want || event.ClickCount != count {
					t.Fatalf("event %+v: %v", event, err)
				}
			}
			if len(tab.sendQueue) != 0 {
				t.Fatal("late mouse move")
			}
		})
	}

}

// TestBrowserReadOnly 检查只读阻止页面输入，不阻止工具栏与选取。
func TestBrowserReadOnly(t *testing.T) {
	for _, tc := range []struct {
		input, press, release string
	}{{"input_mouse", "mousePressed", "mouseReleased"}, {"input_touch", "touchStart", "touchCancel"}} {
		t.Run(tc.input, func(t *testing.T) {
			d, tab, client, _ := newBrowserTestDesktop(t)
			touch := tc.input == "input_touch"
			d.mobilePlatform = &touch
			tab.attachmentID = "a"
			tab.sendQueue = make(chan json.RawMessage, 16)
			pixels := image.NewRGBA(image.Rect(0, 0, 100, 50))
			tab.displayBrowserFrame(browserFrame{pixels: pixels, device: browserDevice{Width: 100, Height: 50}})
			tt := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					d.browserToolbar(d.workspace.selectedPane, tab)
					d.browserView(tab)
				})
			}, 800, 500)
			defer tt.Close()
			point := tab.canvas.Bounds().Center()
			if touch {
				tt.Touch(1, ui.TouchBegan, point)
			} else {
				tt.PressButton(point, 2, 1)
			}
			arrow := ui.KeyEvent{Key: ui.KeyLeft}
			tab.handleBrowserKey(arrow, false)
			tab.setReadOnly(true)
			if touch {
				tt.Touch(1, ui.TouchEnded, point)
				tt.Touch(2, ui.TouchBegan, point)
				tt.Touch(2, ui.TouchEnded, point)
			} else {
				tt.ReleaseButton(point, 2)
				tt.ClickAt(point)
				tt.Wheel(point, 0, 40, false, 0)
			}
			tt.Key(0, ui.KeyLeft)
			tt.Key(ui.Cmd, ui.KeyC)
			tab.ReplaceText(nil, "中文")
			for _, kind := range []string{"input_keyboard", "input_insert_text", "input_read_clipboard"} {
				tab.send(map[string]any{"type": kind})
			}
			tab.send(map[string]any{"type": "config", "maxFps": 15})
			tt.Advance(40 * time.Millisecond)
			for _, want := range []string{tc.press, "keyDown", "keyUp", tc.release, "config"} {
				var msg struct{ Type, EventType string }
				if err := json.Unmarshal(waitBrowserValue(t, tab.sendQueue), &msg); err != nil || msg.EventType != want && msg.Type != want {
					t.Fatalf("want %s, got %+v: %v", want, msg, err)
				}
			}
			if len(tab.sendQueue) != 0 {
				t.Fatal("read-only forwarded page input")
			}
			tab.setReadOnly(false)
			tab.handleBrowserKey(arrow, true)
			tab.handleBrowserKey(arrow, false)
			tab.handleBrowserKey(arrow, true)
			for _, want := range []string{"keyDown", "keyUp"} {
				var msg struct{ EventType, Key string }
				if err := json.Unmarshal(waitBrowserValue(t, tab.sendQueue), &msg); err != nil || msg.EventType != want || msg.Key != "ArrowLeft" {
					t.Fatalf("want ArrowLeft %s, got %+v: %v", want, msg, err)
				}
			}
			if len(tab.sendQueue) != 0 {
				t.Fatal("physical key release was forwarded twice")
			}
			tab.setReadOnly(true)
			if err := tt.Click(d.t("browser.pick")); err != nil {
				t.Fatal(err)
			}
			tt.ClickAt(point)
			if got := waitBrowserValue(t, client.picks); got.AttachmentID != "a" {
				t.Fatal(got)
			}
		})
	}
}

// TestBrowserTabs 检查原生窄栏的网页标签列表的切换、新建和关闭。
func TestBrowserTabs(t *testing.T) {
	// 1. 接收包含当前页和另一个页面的上游通知。
	for _, tt := range []struct {
		// label 是点击的菜单项。
		label string
		// action 是预期请求。
		action runtime.BrowserAction
		// id 是目标标签页。
		id string
	}{{"Second", "tab_select", "t2"}, {"新建标签页", "tab_new", ""}, {"关闭标签页", "tab_close", "t1"}} {
		t.Run(string(tt.action), func(t *testing.T) {
			d, tab, client, _ := newBrowserTestDesktop(t)
			tab.attachmentID = "a"
			tab.visible = true
			d.handleBrowserEvent(tab, json.RawMessage(`{"type":"tabs","tabs":[{"tabId":"t1","active":true,"title":"First","url":"https://first"},{"tabId":"t2","title":"Second","url":"https://second"},{"tabId":"t3","title":"untitled.local/path","url":"https://untitled.local/path"}]}`))
			if tab.address.Peek() != "https://first" || len(tab.tabs) != 3 {
				t.Fatal(tab.tabs)
			}
			// 2. 点击原生计数按钮和对应菜单，核对 RPC 实参。
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Row().Style(s.Width(s.Fill)).Children(func() { d.browserToolbar(d.workspace.selectedPane, tab) })
			}, 400, 500)
			defer tester.Close()
			if err := tester.Click(d.t("browser.tabs")); err != nil {
				t.Fatal(err)
			}
			tester.Advance(time.Second)
			row, _ := tester.Find("Second")
			description, _ := tester.Find("https://second")
			if row.H != 40 || description.X-row.X != d.getAppearance(false).RowInset() {
				t.Fatalf("browser tab row=%+v description=%+v", row, description)
			}
			if !tester.HasExactText("https://untitled.local/path") || tester.HasExactText("untitled.local/path") {
				t.Fatal("没有标题的网页应只显示完整地址", tester.Texts())
			}
			d.browserChanged.Notify()
			tester.Frame()
			updatedRow, _ := tester.Find("Second")
			updatedDescription, _ := tester.Find("https://second")
			if row != updatedRow || description != updatedDescription {
				t.Fatalf("tab row changed: %v→%v, description: %v→%v", row, updatedRow, description, updatedDescription)
			}
			if err := tester.Click(tt.label); err != nil {
				t.Fatal(err)
			}
			got := waitBrowserValue(t, client.controls)
			if got.Action != tt.action || got.TabID != tt.id || got.SessionName != "shared" {
				t.Fatalf("%+v", got)
			}
		})
	}
}

// TestBrowserCanvasFocus 从原生画布点击、滚轮和文字事件检查输入分发。
func TestBrowserCanvasFocus(t *testing.T) {
	// 1. 在原生窗口中显示一张画面。
	for _, width := range []int{400, 800} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			d, tab, _, _ := newBrowserTestDesktop(t)
			tab.attachmentID = "a"
			tab.frameVisible = true
			tab.bitmap = ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 100, 50)))
			tab.sendQueue = make(chan json.RawMessage, 32)
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					ui.Row().Style(s.Width(s.Fill)).Children(func() { d.browserToolbar(d.workspace.selectedPane, tab) })
					d.browserView(tab)
				})
			}, float32(width), 500)
			// 2. 点击画面后滚动并提交组字，再切到地址栏输入。
			tester.ClickAt(ui.Point{X: float32(width) / 2, Y: 250})
			tester.Wheel(ui.Point{X: float32(width) / 2, Y: 250}, 0, 40, false, 0)
			tester.Compose("zhong", 5)
			tester.Type("中")
			if err := tester.Click(d.t("browser.address")); err != nil {
				t.Fatal(err)
			}
			tester.Type("x")
			var kinds []string
			for len(tab.sendQueue) > 0 {
				var m map[string]any
				if err := json.Unmarshal(<-tab.sendQueue, &m); err != nil {
					t.Fatal(err)
				}
				if m["type"] == "input_insert_text" {
					kinds = append(kinds, m["text"].(string))
				} else {
					kinds = append(kinds, m["eventType"].(string))
				}
			}
			if fmt.Sprint(kinds) != "[mousePressed mouseReleased mouseWheel 中]" {
				t.Fatalf("sent %v", kinds)
			}
		})
	}
}

// TestBrowserMalformedFrame 检查跳过坏图后继续显示下一张好图。
func TestBrowserMalformedFrame(t *testing.T) {
	for _, tc := range []struct {
		name     string
		metadata json.RawMessage
	}{
		{"bad JPEG", nil}, {"bad metadata", json.RawMessage(`{"deviceWidth":[]}`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, tab, _, window := newBrowserTestDesktop(t)
			tab.attachmentID = "a"
			d.handleBrowserFrame(tab, &runtimeclient.BrowserFrameReceived{AttachmentID: "a", Metadata: tc.metadata, JPEG: []byte("bad")})
			var raw bytes.Buffer
			if err := jpeg.Encode(&raw, image.NewRGBA(image.Rect(0, 0, 100, 50)), nil); err != nil {
				t.Fatal(err)
			}
			d.handleBrowserFrame(tab, &runtimeclient.BrowserFrameReceived{AttachmentID: "a", JPEG: raw.Bytes()})
			if tc.metadata == nil {
				waitBrowserValue(t, window.updates)()
				if tab.frameVisible {
					t.Fatal("bad image was displayed")
				}
			}
			waitBrowserValue(t, window.updates)()
			if !tab.frameVisible || tab.frame.pixels.Bounds().Dx() != 100 {
				t.Fatal("good image was not displayed")
			}
		})
	}
}

// TestBrowserViewportAndClose 检查视口只由用户主动修改，结束远端会话需要确认。
func TestBrowserViewportAndClose(t *testing.T) {
	// 1. 在原生界面打开菜单并选择操作。
	for _, scenario := range []string{"viewport", "confirm", "cancel"} {
		t.Run(scenario, func(t *testing.T) {
			d, tab, client, _ := newBrowserTestDesktop(t)
			tab.visible = true
			tab.attachmentID = "a"
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					ui.Row().Style(s.Width(s.Fill)).Children(func() { d.browserToolbar(d.workspace.selectedPane, tab) })
					d.browserView(tab)
				})
			}, 800, 500)
			click := func(key string) {
				t.Helper()
				if err := tester.Click(d.t(key)); err != nil {
					t.Fatal(err)
				}
			}
			tester.Frame()
			tester.Advance(time.Second)
			d.tasks.Wait()
			if len(client.controls) != 0 {
				t.Fatal("initial viewport changed")
			}
			// 2. 用户选择自适应后发送尺寸，恢复时保持远端尺寸。
			if scenario == "viewport" {
				click("browser.viewport")
				click("browser.auto")
				tester.Advance(time.Second)
				if got := waitBrowserValue(t, client.controls); got.Action != "viewport" || got.Width <= 0 || got.Height <= 0 {
					t.Fatal(got)
				}
				d.hideBrowser(tab)
				tab.visible = true
				tab.attachmentID = "b"
				tester.Resize(900, 650)
				tester.Frame()
				tester.Advance(time.Second)
				d.tasks.Wait()
				if len(client.controls) != 0 {
					t.Fatal("restored viewport changed")
				}
				return
			}
			// 3. 首次点击和取消都不调用关闭，确认后只发送一次。
			click("browser.more")
			click("browser.end")
			d.tasks.Wait()
			if len(client.controls) != 0 {
				t.Fatal("closed without confirmation")
			}
			if scenario == "cancel" {
				click("cancel")
				d.tasks.Wait()
				if len(client.controls) != 0 {
					t.Fatal("closed on cancel")
				}
				return
			}
			click("browser.confirmEnd")
			d.tasks.Wait()
			if len(client.controls) != 1 || (<-client.controls).Action != runtime.BrowserActionClose {
				t.Fatal("missing close")
			}
		})
	}
}

// TestBrowserSelection 检查画布点选、取消、定帧和迟到回复。
func TestBrowserSelection(t *testing.T) {
	for _, scenario := range []string{"confirm", "cancel", "navigate", "resize", "clear", "error", "screenshot", "click", "camera", "enter", "dismiss", "escape", "redraw", "outside", "resizeCanvas", "edge"} {
		t.Run(scenario, func(t *testing.T) {
			d, tab, client, window := newBrowserTestDesktop(t)
			tab.attachmentID = "test"
			tab.sendQueue = make(chan json.RawMessage, 16)
			tab.addressFocused = true
			tab.address.Set("not-sent")
			d.handleBrowserEvent(tab, json.RawMessage(`{"type":"url","url":"http://me:secret@localhost/settings"}`))
			frame := func(width int) {
				var buf bytes.Buffer
				_ = jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 160, 80)), nil)
				d.handleBrowserFrame(tab, &runtimeclient.BrowserFrameReceived{AttachmentID: tab.attachmentID, JPEG: buf.Bytes(), Metadata: json.RawMessage(fmt.Sprintf(`{"deviceWidth":%d,"deviceHeight":500}`, width))})
				waitBrowserValue(t, window.updates)()
			}
			frame(1000)
			tt := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(0)).Children(func() {
					ui.Row().Style(s.Height(40)).Children(func() { d.browserToolbar(tab.workspace.selectedPane, tab) })
					d.browserView(tab)
				})
			}, 600, 440)
			tt.Frame()
			window.dispatch()
			if err := tt.Click(d.t("browser.pick")); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			tt.ClickAt(ui.Point{X: 100, Y: 52})
			tt.Wheel(ui.Point{X: 100, Y: 180}, 0, 1, false, 0)
			tab.ReplaceText(nil, "中文")
			tt.Key(0, ui.KeyEnter)
			if len(tab.sendQueue) != 0 {
				t.Fatal("选择期间转发了输入")
			}
			area := scenario == "screenshot" || scenario == "enter" || scenario == "dismiss" || scenario == "escape" || scenario == "redraw" || scenario == "outside" || scenario == "resizeCanvas"
			if area {
				tt.Press(ui.Point{X: 450, Y: 315}, 0)
				tt.Release(ui.Point{X: 150, Y: 165})
				tt.Frame()
				if !tt.HasText(d.t("browser.add")) || !tt.HasText(d.t("cancel")) || tt.HasText(d.t("reference.comment")) || len(window.updates) > 0 {
					t.Fatal("松手没有停在框选确认", tt.Texts())
				}
				switch scenario {
				case "dismiss", "escape":
					if scenario == "dismiss" {
						if err := tt.Click(d.t("cancel")); err != nil {
							t.Fatal(err)
						}
					} else {
						tt.KeyPress(0, ui.KeyEscape)
						tt.KeyPress(0, ui.KeyEscape)
						tt.KeyUp(0, ui.KeyEscape)
					}
					tt.Frame()
					if tab.pick == nil || tt.HasText(d.t("browser.add")) || len(tab.sendQueue) > 0 {
						t.Fatal("取消框选后未继续选取或泄漏输入")
					}
					before := tab.frame.pixels
					frame(1000)
					if tab.frame.pixels != before || tab.pick.latest.pixels == nil {
						t.Fatal("取消后没有定帧并缓存新帧")
					}
					return
				case "redraw":
					tt.Press(ui.Point{X: 75, Y: 120}, 0)
					tt.Release(ui.Point{X: 225, Y: 195})
					tt.Frame()
					tt.Key(0, ui.KeyEnter)
				case "resizeCanvas":
					tt.Resize(480, 440)
					tt.Frame()
					tt.Key(0, ui.KeyEnter)
				case "enter":
					tt.Key(0, ui.KeyEnter)
				case "outside":
					tt.ClickAt(ui.Point{X: 75, Y: 120})
					req := waitBrowserValue(t, client.picks)
					if req.X != 125 || req.Y != 50 {
						t.Fatal(req)
					}
					tt.Key(0, ui.KeyEscape)
					return
				default:
					if err := tt.Click(d.t("browser.add")); err != nil {
						t.Fatal(err)
					}
				}
			} else {
				if scenario == "edge" {
					tt.Press(ui.Point{X: 300, Y: 100}, 0)
					tt.Release(ui.Point{X: 300, Y: 45})
					if tt.HasText(d.t("browser.add")) {
						t.Fatal("画面外移动不应计入阈值")
					}
				} else if scenario == "click" {
					tt.Press(ui.Point{X: 300, Y: 240}, 0)
					tt.Release(ui.Point{X: 315, Y: 240})
				} else {
					tt.ClickAt(ui.Point{X: 300, Y: 240})
				}
				req := waitBrowserValue(t, client.picks)
				wantY := 250
				if scenario == "edge" {
					wantY = 17
				}
				if req.X != 500 || req.Y != wantY || req.AttachmentID != "test" {
					t.Fatal(req)
				}
				switch scenario {
				case "cancel":
					tt.KeyPress(0, ui.KeyEscape)
					tt.KeyPress(0, ui.KeyEscape)
					tt.KeyPress(0, ui.KeyEscape)
					tt.KeyUp(0, ui.KeyEscape)
					if len(tab.sendQueue) != 0 {
						t.Fatal("Esc 泄漏到浏览器")
					}
				case "navigate":
					d.handleBrowserEvent(tab, json.RawMessage(`{"type":"url","url":"http://localhost/other"}`))
				case "resize":
					// 尺寸变化先于拾取回复，即使随后恢复也不能复用旧选择。
					d.handleBrowserFrame(tab, &runtimeclient.BrowserFrameReceived{AttachmentID: tab.attachmentID, Metadata: json.RawMessage(`{"deviceWidth":1200,"deviceHeight":500}`)})
					if tab.pick != nil || tab.pickError != d.t("browser.changed") {
						t.Fatal("视口变化后仍在等待拾取结果")
					}
					waitBrowserValue(t, window.updates)()
				case "clear":
					d.handleBrowserEvent(tab, json.RawMessage(`{"type":"frame_clear"}`))
				case "confirm":
					frame(1000)
					if tab.pick.latest.pixels == nil {
						t.Fatal("定帧时未缓存新帧")
					}
				}
				info := &runtime.BrowserElementInfo{URL: "http://localhost/settings", Selector: "main > button#save", Text: "保存", ViewportWidth: 1000, ViewportHeight: 500, Rect: runtime.BrowserRect{X: 400, Y: 200, Width: 200, Height: 100}}
				if scenario == "error" {
					info = nil
				}
				client.elements <- info
			}
			waitBrowserValue(t, window.updates)()
			tt.Frame()
			root := tab.workspace.getRootSessionTab()
			if scenario == "confirm" || scenario == "click" || scenario == "camera" || scenario == "edge" {
				tt.Type("按钮移到右侧")
				if scenario == "camera" {
					if err := tt.Click(d.t("browser.addScreenshot")); err != nil {
						t.Fatal(err)
					}
					waitBrowserValue(t, window.updates)()
				} else if scenario == "click" {
					if err := tt.Click(d.t("browser.add")); err != nil {
						t.Fatal(err)
					}
				} else {
					tt.Key(0, ui.KeyEnter)
				}
				tt.Frame()
				draft := root.composer.draft
				want := 1
				if scenario == "camera" {
					want = 2
				}
				if draft == nil || len(draft.Content) != want || draft.Content[0].Reference.Comment != "按钮移到右侧" || want == 2 && (draft.Content[1].Image == nil || d.images[imageResourceKey{url: draft.Content[1].Image.DataURL}] == nil) {
					t.Fatalf("引用未加入：%+v", draft)
				}
				return
			}
			if area {
				draft := root.composer.draft
				if draft == nil || len(draft.Content) != 1 || draft.Content[0].Image == nil || strings.Contains(draft.Content[0].Image.Alt, "secret") {
					t.Fatal(draft)
				}
				img := d.images[imageResourceKey{url: draft.Content[0].Image.DataURL}].Source
				w, h := img.(*ui.Bitmap).Size()
				wantW, wantH := 80, 40
				if scenario == "redraw" {
					wantW, wantH = 40, 20
				}
				if w != wantW || h != wantH || tab.pick != nil {
					t.Fatal(w, h)
				}
				return
			}
			if tab.pick != nil || tab.failure != "" {
				t.Fatal("错误或迟到回复影响了预览")
			}
		})
	}
}

// PickBrowserElement 等待测试交付指定页面的元素或错误。
func (c *browserTestClient) PickBrowserElement(ctx context.Context, p *runtimeprotocol.BrowserPickParams) (*runtime.BrowserElementInfo, error) {
	c.picks <- *p
	select {
	case result := <-c.elements:
		if result == nil {
			return nil, runtime.ErrBrowserElementNotFound
		}
		return result, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// TestCropBrowserFrame 检查 CSS 小数边界按原像素向外取整，截图只包含选区。
func TestCropBrowserFrame(t *testing.T) {
	for _, tc := range []struct {
		name string
		rect runtime.BrowserRect
		want image.Rectangle
	}{{"fraction", runtime.BrowserRect{X: 10.25, Y: 6.5, Width: 20, Height: 10}, image.Rect(20, 13, 61, 33)}, {"clip", runtime.BrowserRect{X: -10, Y: 24, Width: 20, Height: 50}, image.Rect(0, 48, 20, 100)}} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 每个像素的红绿通道标明原图坐标。
			src := image.NewRGBA(image.Rect(0, 0, 200, 100))
			for y := range 100 {
				for x := range 200 {
					src.SetRGBA(x, y, color.RGBA{R: uint8(x), G: uint8(y), A: 255})
				}
			}
			a, err := cropBrowserFrame(src, browserDevice{Width: 100, Height: 50}, tc.rect, "page")
			if err != nil {
				t.Fatal(err)
			}
			_, encoded, _ := strings.Cut(a.Content.Image.DataURL, ",")
			data, err := base64.StdEncoding.DecodeString(encoded)
			if err != nil {
				t.Fatal(err)
			}
			im, err := png.Decode(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			// 2. 检查尺寸与左上像素，排除缩放和错位。
			if im.Bounds().Size() != tc.want.Size() || im.At(0, 0) != src.At(tc.want.Min.X, tc.want.Min.Y) {
				t.Fatalf("裁图位置或尺寸错误：%v %v", im.Bounds(), im.At(0, 0))
			}
		})
	}
}

// TestBrowserElementTitle 验证卡片和选中框共用短标题，不显示样式类与属性。
func TestBrowserElementTitle(t *testing.T) {
	for _, tc := range []struct{ component, selector, text, want string }{
		{"Panel > Button", "button#connect.inline-flex", "  连接  ", "Button「连接」"},
		{"", `main > button#save.text-sm[aria-label="A > B"]`, "Save\n changes", "button#save「Save changes」"},
		{"", `nav > button.flex.hover\:bg-blue-500`, "", "button"},
		{"", `main > #a\>b`, "", "#a\\>b"},
		{"", `button[type="submit"]`, "一二三四五六七八九十一二三四五六七", "button「一二三四五六七八九十一二三四五六…」"},
	} {
		t.Run(tc.selector, func(t *testing.T) {
			if got := getBrowserElementTitle(tc.component, tc.selector, tc.text); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// TestBrowserVisibilityEffect 检查外壳随标签切换和窗口显隐自动断开并重新接入浏览器。
func TestBrowserVisibilityEffect(t *testing.T) {
	for _, scenario := range []string{"tab", "window"} {
		t.Run(scenario, func(t *testing.T) {
			// 1. 挂载真实外壳，交付发现结果和首次接入回执。
			d, tab, client, window := newBrowserTestDesktop(t)
			pane := d.workspace.selectedPane
			tt := ui.NewTester(d.view, 1280, 820)
			defer tt.Close()
			attach := func(id string) {
				t.Helper()
				waitBrowserValue(t, window.updates)()
				if address := waitBrowserValue(t, client.attached); address != "" {
					t.Fatalf("unexpected navigation: %s", address)
				}
				client.replies <- id
				waitBrowserValue(t, window.updates)()
				tt.Frame()
				if !tab.visible || tab.attachmentID != id {
					t.Fatalf("visible=%v attachment=%q", tab.visible, tab.attachmentID)
				}
			}
			attach("first")
			// 2. 只改变标签或窗口状态，检查旧接入已经释放。
			if scenario == "tab" {
				d.workspace.selectTab(pane, 0)
			} else {
				d.windowHidden = true
				d.visibilityChanged.Notify()
			}
			tt.Frame()
			if id := waitBrowserValue(t, client.detached); id != "first" || tab.visible || tab.attachmentID != "" {
				t.Fatalf("detached=%q visible=%v attachment=%q", id, tab.visible, tab.attachmentID)
			}
			// 3. 重新可见后使用新的接入编号。
			if scenario == "tab" {
				d.workspace.selectTab(pane, 1)
			} else {
				d.windowHidden = false
				d.visibilityChanged.Notify()
			}
			tt.Frame()
			attach("second")
		})
	}
}

// TestBrowserClipboard 检查画布的复制、剪切、粘贴以及远端剪贴板回写。
func TestBrowserClipboard(t *testing.T) {
	for _, tc := range []struct {
		name string
		key  ui.Key
	}{{"copy", ui.KeyC}, {"cut", ui.KeyX}, {"paste", ui.KeyV}} {
		t.Run(tc.name, func(t *testing.T) {
			d, tab, _, _ := newBrowserTestDesktop(t)
			tab.attachmentID = "active"
			tab.frameVisible = true
			tab.bitmap = ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 100, 50)))
			tab.sendQueue = make(chan json.RawMessage, 16)
			tt := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.browserView(tab) })
			}, 640, 400)
			defer tt.Close()
			tab.canvas.Focus()
			tt.Frame()
			tt.SetClipboard("本地\ntext")
			d.handleBrowserEvent(tab, json.RawMessage(`{"type":"clipboard","text":"unsolicited"}`))
			if tt.Clipboard() != "本地\ntext" {
				t.Fatal("unsolicited clipboard write")
			}
			tt.Key(ui.Cmd, tc.key)
			next := func() map[string]any {
				t.Helper()
				var msg map[string]any
				if err := json.Unmarshal(waitBrowserValue(t, tab.sendQueue), &msg); err != nil {
					t.Fatal(err)
				}
				return msg
			}
			first := next()
			if tc.key == ui.KeyV {
				if first["type"] != "input_insert_text" || first["text"] != "本地\ntext" || len(tab.sendQueue) != 0 {
					t.Fatal(first)
				}
				return
			}
			if first["type"] != "input_keyboard" || first["eventType"] != "rawKeyDown" {
				t.Fatal(first)
			}
			read := next()
			if read["type"] != "input_read_clipboard" || tc.key == ui.KeyX && (read["cut"] != true || read["modifiers"] != float64(getBrowserModifiers(ui.Cmd))) {
				t.Fatal(read)
			}
			for _, payload := range []string{`{"type":"clipboard","text":"远端"}`, `{"type":"clipboard","text":"duplicate"}`, `{"type":"clipboard","text":""}`, `{"type":"clipboard","text":"ignored","error":"denied"}`} {
				d.handleBrowserEvent(tab, json.RawMessage(payload))
				if tt.Clipboard() != "远端" {
					t.Fatal(tt.Clipboard())
				}
			}
		})
	}
}

// TestWorkspaceBrowserLinks 检查从对话打开网页时的会话复用、首次导航和启动失败降级。
func TestWorkspaceBrowserLinks(t *testing.T) {
	const address = "https://docs.example.org/workspaces"
	for _, tc := range []struct {
		name                  string
		reuse, attached, fail bool
	}{{"start", false, false, false}, {"running", true, false, false}, {"connected", true, true, false}, {"missing agent-browser", false, false, true}, {"new tab failed", true, true, true}} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 在已有对话中设置 SSH 执行器，保留或移除原浏览器标签。
			d, tab, client, window := newBrowserTestDesktop(t)
			w, pane := d.workspace, d.workspace.selectedPane
			w.record.ID = "01938fd1-1747-79b5-83de-3bec5e691f81"
			w.record.ExecutorSettings = defs.ExecutorSettings{DefaultExecutorID: "server"}
			capabilities := []defs.ExecutorCapability{defs.ExecutorCapabilityBrowser}
			d.executors = []conversation.ExecutorDetails{{ID: "server", Kind: defs.ExecutorKindSSH, Capabilities: capabilities}, {ID: "local", Kind: defs.ExecutorKindLocal, Capabilities: capabilities}}
			if !tc.reuse {
				w.removePaneTab(pane, 1)
			} else if !tc.attached {
				w.selectTab(pane, 0)
			} else {
				tab.visible = true
				tab.attachmentID = "existing"
			}
			if tc.fail && tc.attached {
				client.controlError = runtime.ErrBrowserNotExecutable
			} else if tc.fail {
				client.attachError = runtime.ErrBrowserNotExecutable
			}
			tt := ui.NewTester(d.view, 1280, 820)
			defer tt.Close()
			d.openWorkspaceLink(w, address)
			tt.Frame()
			selected := pane.getSelectedTab().(*browserTab)
			if len(pane.tabs) != 2 || tc.reuse && selected != tab || !tc.reuse && (selected.sessionName != "ov-3bec5e691f81" || selected.executorID != "server") {
				t.Fatalf("unexpected target %s/%s", selected.executorID, selected.sessionName)
			}
			// 2. 已运行的会话只接入，不重放目标地址；未启动的会话首次接入即打开网址。
			if !tc.attached {
				waitBrowserValue(t, window.updates)()
				got := waitBrowserValue(t, client.attached)
				if tc.reuse && got != "" || !tc.reuse && got != address {
					t.Fatalf("open_url=%q", got)
				}
				if !tc.fail {
					client.replies <- "new"
				}
				waitBrowserValue(t, window.updates)()
				tt.Frame()
			}
			if tc.fail {
				if tc.attached {
					waitBrowserValue(t, window.updates)()
					tt.Frame()
				}
				if selected.pendingLink != "" || selected.failedLink != address {
					t.Fatalf("pending=%q failed=%q", selected.pendingLink, selected.failedLink)
				}
				if !tt.HasText(d.t("browser.install")) && !strings.Contains(strings.Join(tt.Texts(), " "), d.t("browser.install")) {
					t.Fatal(tt.Texts())
				}
				if err := tt.Click(d.t("links.fallback")); err != nil || len(tt.OpenedURLs()) != 1 || tt.OpenedURLs()[0] != address {
					t.Fatalf("fallback %v %v", err, tt.OpenedURLs())
				}
				return
			}
			if tc.reuse {
				p := waitBrowserValue(t, client.controls)
				if p.Action != runtime.BrowserActionTabNew || p.URL != address || p.SessionName != "shared" || p.ExecutorID != "local" {
					t.Fatal(p)
				}
			} else if len(client.controls) != 0 || selected.pendingLink != "" {
				t.Fatal("duplicated initial navigation")
			}
		})
	}
}

// TestBrowserClipboardRequestLifetime 检查失败、空回复或接入切换后不再接收旧请求的剪贴板内容。
func TestBrowserClipboardRequestLifetime(t *testing.T) {
	for _, scenario := range []string{"empty", "error", "reconnect"} {
		t.Run(scenario, func(t *testing.T) {
			// 1. 通过画布发起一次复制。
			d, tab, _, _ := newBrowserTestDesktop(t)
			tab.visible = true
			tab.attachmentID = "before"
			tab.sendQueue = make(chan json.RawMessage, 8)
			tt := ui.NewTester(func() { d.applyAppearance(); d.browserView(tab) }, 640, 400)
			defer tt.Close()
			tt.SetClipboard("original")
			tab.canvas.Focus()
			tt.Frame()
			tt.Key(ui.Cmd, ui.KeyC)
			if len(tab.sendQueue) < 2 {
				t.Fatal("copy not sent")
			}
			// 2. 已消费的请求和已断开的接入都不能再次写入剪贴板。
			switch scenario {
			case "empty":
				d.handleBrowserEvent(tab, json.RawMessage(`{"type":"clipboard","text":""}`))
			case "error":
				d.handleBrowserEvent(tab, json.RawMessage(`{"type":"clipboard","text":"denied","error":"failed"}`))
			case "reconnect":
				d.hideBrowser(tab)
				tab.visible = true
				tab.attachmentID = "after"
			}
			d.handleBrowserEvent(tab, json.RawMessage(`{"type":"clipboard","text":"late"}`))
			if got := tt.Clipboard(); got != "original" {
				t.Fatal(got)
			}
		})
	}
}

// TestBrowserLinkNotReplayed 检查离开标签时丢弃未提交的链接，切回后仅打开手动输入的新地址。
func TestBrowserLinkNotReplayed(t *testing.T) {
	for _, scenario := range []string{"discovery", "failed attach"} {
		t.Run(scenario, func(t *testing.T) {
			// 1. 在新会话上开始打开对话链接，分别在发现期间或接入失败后切走。
			d, tab, client, window := newBrowserTestDesktop(t)
			tab.sessionName = "new-session"
			w, pane := d.workspace, d.workspace.selectedPane
			client.attachError = runtime.ErrBrowserNotExecutable
			tt := ui.NewTester(d.view, 1280, 820)
			defer tt.Close()
			d.openWorkspaceLink(w, "https://example.org/old")
			discovered := waitBrowserValue(t, window.updates)
			if scenario == "failed attach" {
				discovered()
				if got := waitBrowserValue(t, client.attached); got != "https://example.org/old" || tab.pendingLink != "" {
					t.Fatalf("open=%s pending=%s", got, tab.pendingLink)
				}
				waitBrowserValue(t, window.updates)()
				if tab.failedLink == "" {
					t.Fatal("missing fallback")
				}
			}
			w.selectTab(pane, 0)
			if scenario == "discovery" {
				discovered()
			}
			w.selectTab(pane, 1)
			waitBrowserValue(t, window.updates)()
			tt.Frame()
			// 2. 切回只发现会话，手动导航不再提交原链接。
			if tab.loading || tab.pendingLink != "" || len(client.attached) != 0 {
				t.Fatal("link replayed")
			}
			client.attachError = nil
			const manual = "https://example.org/manual"
			d.attachBrowser(tab, manual)
			if got := waitBrowserValue(t, client.attached); got != manual {
				t.Fatal(got)
			}
			client.replies <- "manual"
			waitBrowserValue(t, window.updates)()
			if tab.failedLink != "" || len(client.controls) != 0 {
				t.Fatal("old link survived manual navigation")
			}
		})
	}
}

// TestBrowserStreamSettings 检查菜单切换帧率与画质，只有帧率立即发送。
func TestBrowserStreamSettings(t *testing.T) {
	for _, tt := range []struct {
		label        string
		quality, fps int
	}{{"60 FPS", 85, 60}, {"清晰", 92, 30}} {
		t.Run(tt.label, func(t *testing.T) {
			d, tab, _, _ := newBrowserTestDesktop(t)
			tab.attachmentID = "a"
			tab.sendQueue = make(chan json.RawMessage, 1)
			d.preferences.BrowserStream = defaultPreferences().BrowserStream
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					ui.Row().Style(s.Width(s.Fill)).Children(func() { d.browserToolbar(tab.workspace.selectedPane, tab) })
					d.browserView(tab)
				})
			}, 800, 480)
			defer tester.Close()
			tester.Advance(time.Second)
			if err := tester.Click(d.t("browser.streamSettings")); err != nil {
				t.Fatal(err)
			}
			if dir := os.Getenv("OPENVAALA_BROWSER_ARTIFACTS"); dir != "" && tt.fps == 60 {
				if box, ok := tester.Find(tt.label); ok {
					tester.MoveTo(ui.Point{X: box.X + box.W/2, Y: box.Y + box.H/2})
				}
				tester.Advance(time.Second)
				file, err := os.Create(filepath.Join(dir, "desktop-stream-settings-hover.png"))
				if err != nil {
					t.Fatal(err)
				}
				err = png.Encode(file, tester.Image())
				_ = file.Close()
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := tester.Click(tt.label); err != nil {
				t.Fatal(err)
			}
			if got := d.preferences.BrowserStream; got.Quality != tt.quality || got.MaxFPS != tt.fps {
				t.Fatal(got)
			}
			if tt.fps == 60 {
				if got := string(waitBrowserValue(t, tab.sendQueue)); got != `{"maxFps":60,"pacing":"push","type":"config"}` {
					t.Fatal(got)
				}
			} else if len(tab.sendQueue) != 0 {
				t.Fatal("quality was sent to existing attachment")
			}
			// 2. 不重新打开菜单就能调整另一项，原选择和新选择同时打勾。
			next := "60 FPS"
			if tt.fps == 60 {
				next = d.t("browser.qualityHigh")
			}
			if err := tester.Click(next); err != nil {
				t.Fatal(err, tester.Texts())
			}
			for label, checked := range map[string]bool{"60 FPS": true, "30 FPS": false, d.t("browser.qualityHigh"): true, d.t("browser.qualityStandard"): false} {
				if node, ok := tester.AccessNamed(label); !ok || node.Checked != checked {
					t.Fatalf("%s: checked=%v want=%v, %v", label, node.Checked, checked, tester.Texts())
				}
			}
		})
	}
}

// TestNormalizeBrowserURL 检查短地址和浏览器支持的协议。
func TestNormalizeBrowserURL(t *testing.T) {
	for _, tt := range []struct{ address, want string }{
		{" :3000 ", "http://localhost:3000"}, {"localhost:5173/a", "http://localhost:5173/a"},
		{"[::1]:8080", "http://[::1]:8080"}, {"192.168.1.2", "http://192.168.1.2"},
		{"example.org/a?b=2#c", "https://example.org/a?b=2#c"}, {"file:///etc/hosts", ""}, {"javascript:alert(1)", ""},
	} {
		t.Run(tt.address, func(t *testing.T) {
			if got := normalizeBrowserURL(tt.address); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

// TestBrowserCommandBanner 检查有命令正在运行时，控制台事件不重播提示进场。
func TestBrowserCommandBanner(t *testing.T) {
	for _, event := range []string{`{"type":"console","text":"notice"}`, `{"type":"page_error","text":"warning"}`} {
		t.Run(event, func(t *testing.T) {
			d, tab, _, _ := newBrowserTestDesktop(t)
			tab.attachmentID = "a"
			tester := ui.NewTester(func() {
				d.applyAppearance()
				d.browserView(tab)
			}, 800, 480)
			defer tester.Close()
			d.handleBrowserEvent(tab, json.RawMessage(`{"type":"command","id":"1","action":"open"}`))
			tester.Advance(time.Second)
			message := fmt.Sprintf(d.t("browser.runningCommand"), "open")
			r, ok := tester.Find(message)
			if !ok || r.W == 0 {
				t.Fatal("命令提示未显示", tester.Texts())
			}
			before := tester.Image()
			for range 3 {
				d.handleBrowserEvent(tab, json.RawMessage(event))
				tester.Frame()
				after := tester.Image()
				area := image.Rect(int(r.X), int(r.Y), int(r.X+r.W), int(r.Y+r.H))
				for y := area.Min.Y; y < area.Max.Y; y++ {
					for x := area.Min.X; x < area.Max.X; x++ {
						if before.RGBAAt(x, y) != after.RGBAAt(x, y) {
							t.Fatal("日志更新重播了命令提示进场", x, y)
						}
					}
				}
			}
			d.handleBrowserEvent(tab, json.RawMessage(`{"type":"result","id":"1"}`))
			tester.Advance(time.Second)
			if tester.HasText(message) {
				t.Fatal("命令完成后提示未关闭")
			}
		})
	}
}

// TestBrowserConsole 检查日志淘汰、来源和命令提示不会被旧结果清除。
func TestBrowserConsole(t *testing.T) {
	for _, tc := range []struct {
		name, page string
		commands   bool
	}{
		{"retention", "https://example.org/old", false},
		{"overlap", "", true},
		{"invalid origin", "about:blank", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, tab, _, _ := newBrowserTestDesktop(t)
			tab.attachmentID = "a"
			send := func(payload string) { d.handleBrowserEvent(tab, json.RawMessage(payload)) }
			if tc.commands {
				for _, payload := range []string{`{"type":"command","id":"old","action":"click"}`, `{"type":"command","id":"new","action":"open"}`, `{"type":"command","id":"layout","action":"set_viewport"}`, `{"type":"result","id":"old"}`} {
					send(payload)
				}
				if tab.commandAction != "open" {
					t.Fatal(tab.commandAction)
				}
				send(`{"type":"result","id":"new"}`)
				if tab.commandAction != "" {
					t.Fatal(tab.commandAction)
				}
				return
			}
			send(fmt.Sprintf(`{"type":"url","url":%q}`, tc.page))
			send(`{"type":"console","level":"error","text":"evicted"}`)
			for range 199 {
				send(`{"type":"console","level":"warning","text":"notice"}`)
			}
			send(`{"type":"page_error","text":"kept","url":"https://example.org/app.js","line":3}`)
			d.hideBrowser(tab)
			if len(tab.logs) != 200 || tab.getBrowserErrorCount() != 1 {
				t.Fatal("incorrect retention after hiding")
			}
			tab.attachmentID = "b"
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					ui.Row().Children(func() { d.browserToolbar(tab.workspace.selectedPane, tab) })
					d.browserView(tab)
				})
			}, 800, 480)
			defer tester.Close()
			if err := tester.Click(d.t("browser.console")); err != nil {
				t.Fatal(err)
			}
			if err := tester.Click(d.t("browser.addErrors")); err != nil {
				t.Fatal(err)
			}
			draft := tab.workspace.getRootSessionTab().composer.draft
			if tc.name == "invalid origin" {
				if draft != nil && len(draft.Content) != 0 {
					t.Fatal(draft.Content)
				}
				return
			}
			if draft == nil || len(draft.Content) != 1 {
				t.Fatal(draft)
			}
			if ref := draft.Content[0].Reference; ref.Source.URI != tc.page || ref.Source.LogLevel != "error" || ref.Excerpt != "kept" {
				t.Fatal(ref)
			}
		})
	}
}

func TestBrowserTouchPoints(t *testing.T) {
	d, tab, _, _ := newBrowserTestDesktop(t)
	d.mobilePlatform = new(true)
	tab.attachmentID = "a"
	tab.frameVisible = true
	tab.bitmap = ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 100, 50)))
	tab.frame.device.Width, tab.frame.device.Height = 100, 50
	tab.sendQueue = make(chan json.RawMessage, 32)
	tt := ui.NewTester(func() { d.applyAppearance(); d.browserView(tab) }, 400, 400)
	defer tt.Close()
	tt.Frame()
	r := tab.canvas.Bounds()
	for _, tc := range []struct {
		id     uint64
		phase  ui.TouchPhase
		x      float32
		event  string
		points string
	}{{1, ui.TouchBegan, 100, "touchStart", `[{"id":1,"x":25,"y":25}]`}, {2, ui.TouchBegan, 200, "touchStart", `[{"id":1,"x":25,"y":25},{"id":2,"x":50,"y":25}]`}, {1, ui.TouchMoved, 150, "touchMove", `[{"id":1,"x":37.5,"y":25},{"id":2,"x":50,"y":25}]`}, {1, ui.TouchEnded, 150, "touchEnd", `[{"id":2,"x":50,"y":25}]`}, {3, ui.TouchBegan, 100, "touchStart", `[{"id":2,"x":50,"y":25},{"id":3,"x":25,"y":25}]`}, {2, ui.TouchCanceled, 200, "touchCancel", `[]`}} {
		tt.Touch(tc.id, tc.phase, ui.Point{X: r.X + tc.x, Y: r.Y + r.H/4})
		if len(tab.sendQueue) != 1 {
			t.Fatalf("%s: %d messages, bounds=%v", tc.event, len(tab.sendQueue), r)
		}
		payload := <-tab.sendQueue
		var msg struct {
			Type, EventType string
			TouchPoints     json.RawMessage
		}
		if json.Unmarshal(payload, &msg) != nil || msg.Type != "input_touch" || msg.EventType != tc.event || string(msg.TouchPoints) != tc.points {
			t.Fatalf("%s: %s", tc.event, payload)
		}
	}
}

// TestBrowserFrameClearEndsPointerTracking 检查清屏前的手势不进入下一帧。
func TestBrowserFrameClearEndsPointerTracking(t *testing.T) {
	for _, tc := range []struct {
		name           string
		touch          bool
		first, resumed string
	}{
		{"mouse", false, "mousePressed", "mouseMoved"},
		{"touch", true, "touchStart", "touchStart"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, tab, _, window := newBrowserTestDesktop(t)
			d.mobilePlatform = &tc.touch
			tab.attachmentID = "a"
			tab.sendQueue = make(chan json.RawMessage, 8)
			var jpegData bytes.Buffer
			if err := jpeg.Encode(&jpegData, image.NewRGBA(image.Rect(0, 0, 100, 50)), nil); err != nil {
				t.Fatal(err)
			}
			frame := func() {
				d.handleBrowserFrame(tab, &runtimeclient.BrowserFrameReceived{AttachmentID: "a", JPEG: jpegData.Bytes(), Metadata: json.RawMessage(`{"deviceWidth":100,"deviceHeight":50}`)})
				waitBrowserValue(t, window.updates)()
			}
			frame()
			tt := ui.NewTester(func() { d.applyAppearance(); d.browserView(tab) }, 400, 400)
			defer tt.Close()
			bounds := tab.canvas.Bounds()
			point := ui.Point{X: bounds.X + bounds.W/2, Y: bounds.Y + bounds.H/4}
			read := func(want string) json.RawMessage {
				t.Helper()
				msg := waitBrowserValue(t, tab.sendQueue)
				var event struct{ EventType string }
				if err := json.Unmarshal(msg, &event); err != nil || event.EventType != want {
					t.Fatalf("want %s, got %s: %v", want, msg, err)
				}
				return msg
			}
			if tc.touch {
				tt.Touch(1, ui.TouchBegan, point)
			} else {
				tt.PressButton(point, 0, 1)
			}
			read(tc.first)
			d.handleBrowserEvent(tab, json.RawMessage(`{"type":"frame_clear"}`))
			if tc.touch {
				tt.Touch(1, ui.TouchEnded, point)
			} else {
				tt.ReleaseButton(point, 0)
			}
			frame()
			if tc.touch {
				tt.Touch(2, ui.TouchBegan, point)
				var event struct{ TouchPoints []struct{ ID uint64 } }
				msg := read(tc.resumed)
				if err := json.Unmarshal(msg, &event); err != nil || len(event.TouchPoints) != 1 || event.TouchPoints[0].ID != 2 {
					t.Fatalf("resumed frame got old touch: %s", msg)
				}
			} else {
				tt.MoveTo(ui.Point{X: point.X + 10, Y: point.Y})
				tt.Advance(40 * time.Millisecond)
				var event struct{ Buttons int }
				msg := read(tc.resumed)
				if err := json.Unmarshal(msg, &event); err != nil || event.Buttons != 0 {
					t.Fatalf("resumed frame got pressed mouse: %s", msg)
				}
			}
		})
	}
}

func TestTouchBrowserToolbar(t *testing.T) {
	ui.TakeTurn(t)
	for _, width := range []float32{390, 560, 1194} {
		d := testDesktop()
		d.mobilePlatform = new(true)
		d.preferences.Workspace.Right.Open = false
		d.preferences.Workspace.SidebarOpen = false
		openIdleConversation(d, "")
		w := d.workspace
		w.openBrowser(w.selectedPane, "local", "preview")
		tt := ui.NewTester(d.view, width, 844)
		tt.Frame()
		address, _ := tt.Find(d.t("browser.address"))
		nav, _ := tt.Find(d.t("toggle.sidebar"))
		if address.Y+address.H/2 != nav.Y+nav.H/2 || tt.HasText(d.t("browser.pick")) {
			t.Fatalf("浏览器应和侧栏开关共用一行，地址栏=%v，导航=%v", address, nav)
		}
		more, _ := tt.Find(d.t("browser.more"))
		tt.Close()
		if address.W < 150 || more.X+more.W > width || more.W < 44 {
			t.Errorf("%v: address=%v more=%v", width, address, more)
		}
	}
}

// TestBrowserCustomViewport 验证宽窄工具栏都可提交自定义视口，错误输入不发送请求。
func TestBrowserCustomViewport(t *testing.T) {
	for _, tc := range []struct {
		name           string
		width, resized float32
		compact        bool
		viewportWidth  int
	}{{"wide", 680, 0, false, 8192}, {"compact", 380, 0, true, 8192}, {"wide to narrow", 680, 380, false, 666}} {
		t.Run(tc.name, func(t *testing.T) {
			d, tab, client, _ := newBrowserTestDesktop(t)
			tab.attachmentID = "a"
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Row().Style(s.Width(tc.width), s.MaxWidth(s.Fill)).Children(func() { d.browserToolbar(d.workspace.selectedPane, tab) })
				d.browserCustomViewportDialog(tab)
			}, 800, 600)
			defer tester.Close()
			tester.Frame()
			click := func(key string) {
				t.Helper()
				if err := tester.Click(d.t(key)); err != nil {
					t.Fatal(err, tester.Texts())
				}
				tester.Advance(time.Second)
			}
			if tc.compact {
				click("browser.more")
			}
			click("browser.viewport")
			click("browser.custom")
			typeSize := func(key, value string) {
				field, ok := tester.AccessByRole(ui.RoleTextField, d.t(key))
				if !ok {
					t.Fatal("找不到视口输入：", key, tester.Texts())
				}
				tester.ClickAt(field.Bounds.Center())
				tester.KeyPress(ui.Ctrl, ui.KeyA)
				tester.Type(value)
			}
			typeSize("browser.viewportWidth", "0")
			tester.KeyPress(0, ui.KeyEnter)
			if !tab.customViewportOpen.Peek() || tab.viewport == "custom" {
				t.Fatal("无效宽度被提交")
			}
			expectedWidth := fmt.Sprint(tc.viewportWidth)
			typeSize("browser.viewportWidth", expectedWidth)
			if tc.resized > 0 {
				tester.Resize(tc.resized, 600)
				tester.Advance(time.Second)
				if field, ok := tester.AccessByRole(ui.RoleTextField, d.t("browser.viewportWidth")); !ok || field.Value != expectedWidth {
					t.Fatalf("调整窗口后丢失宽度：%+v，期望 %s", field, expectedWidth)
				}
			}
			typeSize("browser.viewportHeight", "1")
			tester.KeyPress(0, ui.KeyEnter)
			got := waitBrowserValue(t, client.controls)
			if got.Action != runtime.BrowserActionViewport || got.Width != tc.viewportWidth || got.Height != 1 || tab.viewport != "custom" || tab.customViewportOpen.Peek() {
				t.Fatalf("未固定自定义视口：请求=%+v，模式=%q", got, tab.viewport)
			}
		})
	}
}

// TestCompactBrowserMenu 验证窄分栏收起的工具仍能从更多菜单访问。
func TestCompactBrowserMenu(t *testing.T) {
	for _, touch := range []bool{true, false} {
		t.Run(fmt.Sprint(touch), func(t *testing.T) {
			d, tab, client, window := newBrowserTestDesktop(t)
			d.mobilePlatform = &touch
			tab.attachmentID = "a"
			tab.visible = true
			d.handleBrowserEvent(tab, json.RawMessage(`{"type":"tabs","tabs":[{"tabId":"1","active":true,"title":"First"},{"tabId":"2","title":"Second"}]}`))
			tab.address.Set("https://fieldnotes.org/lake")
			width := float32(800)
			if touch {
				width = 390
			}
			tt := ui.NewTester(func() {
				d.applyAppearance()
				if touch {
					d.touchWorkspaceHeader(conversationLocationHeader{}, ui.NewSignal(false), ui.NewSignal(false), ui.NewSignal(false))
				} else {
					ui.Row().Style(s.Width(390)).Children(func() { d.browserToolbar(d.workspace.selectedPane, tab) })
				}
			}, width, 844)
			defer tt.Close()
			tt.Frame()
			if _, ok := tt.Find(d.t("browser.tabs")); !ok {
				t.Fatal(tt.Texts())
			}
			if err := tt.Click(d.t("browser.more")); err != nil {
				t.Fatal(err)
			}
			if touch {
				waitBrowserValue(t, window.updates)()
			}
			tt.Advance(time.Second)
			labels := []string{"browser.forward", "browser.reload", "browser.readOnly", "browser.viewport", "browser.streamSettings", "browser.refresh", "browser.end"}
			for _, key := range labels {
				if _, ok := tt.AccessByRole(ui.RoleMenuItem, d.t(key)); !ok {
					t.Fatalf("未显示 %s：%v", key, tt.Texts())
				}
			}
			if _, ok := tt.AccessByRole(ui.RoleMenuItem, d.t("browser.tabs")); ok {
				t.Fatal("更多菜单不应含网页标签列表")
			}

			// 1. 串流设置在二级菜单内连续切换，只有帧率发给当前接入。
			tab.sendQueue = make(chan json.RawMessage, 2)
			for _, label := range []string{d.t("browser.streamSettings"), "60 FPS", d.t("browser.qualityHigh")} {
				if err := tt.Click(label); err != nil {
					t.Fatal(err, tt.Texts())
				}
				tt.Advance(time.Second)
			}
			for label, checked := range map[string]bool{"60 FPS": true, "30 FPS": false, d.t("browser.qualityHigh"): true, d.t("browser.qualityStandard"): false} {
				if row, ok := tt.AccessByRole(ui.RoleMenuItem, label); !ok || row.Checked != checked {
					t.Fatalf("串流选项 %q 勾选状态错误：%+v", label, row)
				}
			}
			if payload := string(waitBrowserValue(t, tab.sendQueue)); payload != `{"maxFps":60,"pacing":"push","type":"config"}` || len(tab.sendQueue) != 0 {
				t.Fatal("串流配置发送错误", payload)
			}
			tt.Key(0, ui.KeyEscape)
			tt.Advance(time.Second)
			tt.Key(0, ui.KeyEscape)
			tt.Advance(time.Second)
			for _, label := range []string{"browser.tabs"} {
				if err := tt.Click(d.t(label)); err != nil {
					t.Fatal(label, err, tt.Texts())
				}
				tt.Advance(time.Second)
			}
			if !tt.HasText(d.t("browser.newTab")) {
				t.Fatal(tt.Texts())
			}
			if touch {
				if _, ok := tt.AccessByRole(ui.RoleDialog, d.t("mobile.tabs")); !ok {
					t.Fatal("网页标签抽屉缺少标题", tt.Texts())
				}
			}
			// 2. 远端切换标签时保留子菜单，关闭操作指向新选中页。
			d.handleBrowserEvent(tab, json.RawMessage(`{"type":"tabs","tabs":[{"tabId":"2","active":true,"title":"Second"},{"tabId":"1","title":"First"}]}`))
			tt.Frame()
			if _, ok := tt.AccessNamed("Second"); !ok {
				t.Fatal("切换后未保留菜单选中项", tt.Texts())
			}
			if err := tt.Click(d.t("browser.closeTab")); err != nil {
				t.Fatal(err, tt.Texts())
			}
			if got := waitBrowserValue(t, client.controls); got.Action != runtime.BrowserActionTabClose || got.TabID != "2" {
				t.Fatal(got)
			}
			waitBrowserValue(t, window.updates)()
			d.handleBrowserEvent(tab, json.RawMessage(`{"type":"tabs","tabs":[{"tabId":"1","active":true,"title":"First"}]}`))
			tt.Advance(time.Second)
			if !tt.HasExactText("First") || tt.HasExactText("Second") {
				t.Fatal("关闭网页后应保留其余标签", tt.Texts())
			}
			// 3. 返回主菜单并刷新会话，刷新完成后仍停在原菜单。
			tt.Key(0, ui.KeyEscape)
			tt.Advance(time.Second)
			if err := tt.Click(d.t("browser.more")); err != nil {
				t.Fatal(err, tt.Texts())
			}
			waitBrowserValue(t, window.updates)()
			tt.Advance(time.Second)
			if err := tt.Click(d.t("browser.refresh")); err != nil {
				t.Fatal(err, tt.Texts())
			}
			waitBrowserValue(t, window.updates)()
			tt.Advance(time.Second)
			if !tt.HasExactText("shared") || !tt.HasExactText(d.t("browser.refresh")) {
				t.Fatal("刷新会话后菜单丢失", tt.Texts())
			}
			tab.sessions = append(tab.sessions, runtime.BrowserSessionInfo{SessionName: "other", Enabled: true})
			d.browserChanged.Notify()
			tt.Advance(time.Second)
			if node, ok := tt.AccessNamed("shared"); !ok || !node.Checked {
				t.Fatal("未勾选当前会话", tt.Texts())
			}
			if err := tt.Click("other"); err != nil {
				t.Fatal(err, tt.Texts())
			}
			if selected, ok := d.workspace.selectedPane.getSelectedTab().(*browserTab); !ok || selected.sessionName != "other" {
				t.Fatal("未切换会话")
			}
		})
	}
}

// TestBrowserToolbarResize 验证跨三档仍可继续编辑同一个地址栏。
func TestBrowserToolbarResize(t *testing.T) {
	for _, widths := range [][3]float32{{800, 550, 390}, {390, 550, 800}} {
		t.Run(fmt.Sprint(widths), func(t *testing.T) {
			d, tab, client, _ := newBrowserTestDesktop(t)
			tab.attachmentID = "a"
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Row().Style(s.Width(s.Fill)).Children(func() { d.browserToolbar(d.workspace.selectedPane, tab) })
			}, widths[0], 500)
			defer tester.Close()
			if err := tester.Click(d.t("browser.address")); err != nil {
				t.Fatal(err)
			}
			tester.Type("http://localhost")
			for _, width := range widths[1:] {
				tester.Resize(width, 500)
				tester.Frame()
			}
			tester.Type("/page")
			tester.KeyPress(0, ui.KeyEnter)
			if got := waitBrowserValue(t, client.controls); got.Action != runtime.BrowserActionOpen || got.URL != "http://localhost/page" {
				t.Fatal(got)
			}
		})
	}
}

// TestBrowserFrameLayout 检查工具栏只占内容高度，网页画面使用剩余空间。
func TestBrowserFrameLayout(t *testing.T) {
	for _, tc := range []struct {
		name     string
		width    float32
		showTabs bool
	}{
		{name: "wide", width: 980, showTabs: true},
		{name: "middle", width: 550, showTabs: true},
		{name: "narrow", width: 390},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, tab, _, _ := newBrowserTestDesktop(t)
			tab.attachmentID = "a"
			pixels := image.NewRGBA(image.Rect(0, 0, 128, 58))
			pageColor := color.RGBA{R: 240, G: 100, B: 5, A: 255}
			for y := range pixels.Bounds().Dy() {
				for x := range pixels.Bounds().Dx() {
					pixels.SetRGBA(x, y, pageColor)
				}
			}
			tab.displayBrowserFrame(browserFrame{pixels: pixels})
			pane := d.workspace.selectedPane
			tester := ui.NewTester(func() { d.applyAppearance(); d.paneLeafView(d.workspace, pane) }, tc.width, 700)
			defer tester.Close()
			check := func(panelHeight float32) ui.Rect {
				t.Helper()
				canvas := tab.canvas.Bounds()
				address, found := tester.Find(d.t("browser.address"))
				gap := canvas.Y - (address.Y + address.H)
				if !found || gap < 0 || gap > address.H/2 || canvas.Y+canvas.H != panelHeight {
					t.Fatalf("画布未紧接工具栏并占满剩余高度：canvas=%v, address=%v, panel=%g", canvas, address, panelHeight)
				}
				img := tester.Image()
				pageTop := canvas.Y + (canvas.H-canvas.W*58/128)/2
				pageBottom := canvas.Y + canvas.H - (pageTop - canvas.Y)
				x, top, bottom := int(canvas.Center().X), int(pageTop+0.5), int(pageBottom+0.5)
				if img.RGBAAt(x, top-1) == pageColor || img.RGBAAt(x, top) != pageColor ||
					img.RGBAAt(x, bottom-1) != pageColor || img.RGBAAt(x, bottom) == pageColor {
					t.Fatalf("网页画面未在画布中等比居中：canvas=%v, expected page y=[%d,%d)", canvas, top, bottom)
				}
				return canvas
			}
			d.handleBrowserEvent(tab, json.RawMessage(`{"type":"tabs","tabs":[{"tabId":"t1","title":"First page","active":true}]}`))
			tester.Frame()
			single := check(700)
			d.handleBrowserEvent(tab, json.RawMessage(`{"type":"tabs","tabs":[{"tabId":"t1","title":"First page"},{"tabId":"t2","title":"Second page","active":true}]}`))
			tester.Frame()
			dual := check(700)
			if (dual.Y > single.Y) != tc.showTabs {
				t.Fatalf("网页标签行与画布不匹配：single=%v, dual=%v", single, dual)
			}
			tester.Resize(tc.width, 884)
			if resized := check(884); resized.Y != dual.Y {
				t.Fatalf("工具栏随面板高度增长：before=%v, after=%v", dual, resized)
			}
		})
	}
}

// TestBrowserTabletViewport 验证平板首次连接使用面板宽度，用户选择设备后保留指定视口。
func TestBrowserTabletViewport(t *testing.T) {
	for _, tc := range []struct {
		name, preset string
		touch, want  bool
	}{{"tablet", "", true, true}, {"explicit phone", "phone", true, false}, {"desktop", "", false, false}} {
		t.Run(tc.name, func(t *testing.T) {
			d, tab, client, _ := newBrowserTestDesktop(t)
			d.mobilePlatform = &tc.touch
			tab.visible = true
			tab.attachmentID = "a"
			tab.viewport = tc.preset
			tt := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.browserView(tab) })
			}, 954, 714)
			defer tt.Close()
			tt.Frame()
			tt.Advance(time.Second)
			d.tasks.Wait()
			if (len(client.controls) > 0) != tc.want {
				t.Fatalf("发送视口次数：%d", len(client.controls))
			}
			if tc.want {
				v := <-client.controls
				if v.Width != 954 || v.Height != 714 || v.Action != runtime.BrowserActionViewport {
					t.Fatal(v)
				}
			}
		})
	}
}

// TestBrowserLogScrollContinuity 滚动到历史日志中段后新记录不抢占阅读位置。
func TestBrowserLogScrollContinuity(t *testing.T) {
	ui.TakeTurn(t)
	for _, width := range []float32{390, 820} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			d, tab, _, _ := newBrowserTestDesktop(t)
			tab.consoleOpen.Set(true)
			for i := range 60 {
				tab.logs = append(tab.logs, browserLog{reference: &defs.ReferenceContent{Excerpt: fmt.Sprintf("line-%02d", i)}})
			}
			tt := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.browserConsoleDrawer(tab) })
			}, width, 420)
			defer tt.Close()
			tt.Advance(time.Second)
			first, ok := tt.Find("line-00")
			if !ok || first.H <= 0 {
				t.Fatal(first, tt.Texts())
			}
			tt.Scroll(first.Center(), 0, 250)
			tt.Advance(time.Second)
			label := ""
			var before ui.Rect
			for i := 5; i < 30; i++ {
				name := fmt.Sprintf("line-%02d", i)
				if r, found := tt.Find(name); found && r.Y > 55 && r.Y < 180 {
					label = name
					before = r
					break
				}
			}
			if label == "" {
				t.Fatal(tt.Texts())
			}
			for i := range 20 {
				tab.logs = append(tab.logs, browserLog{reference: &defs.ReferenceContent{Excerpt: fmt.Sprint(i)}})
				d.browserChanged.Notify()
				d.dialogsChanged.Notify()
				tt.Frame()
				if r, ok := tt.Find(label); !ok || r != before {
					t.Fatal(i, before, r)
				}
			}
		})
	}
}

// TestBrowserSelectionMobile 在浏览器原页编辑，截图完成后才把引用和图片带回根草稿。
func TestBrowserSelectionMobile(t *testing.T) {
	for _, action := range []string{"add", "camera", "crop-error", "cancel", "cancel-capture", "frame-clear"} {
		t.Run(action, func(t *testing.T) {
			// 1. 在实际画布点选，等拾取结果打开工作区评论卡。
			d, tab, client, window := newBrowserTestDesktop(t)
			d.mobilePlatform = new(true)
			tab.attachmentID = "mobile"
			tab.viewport = "phone"
			tab.pageURL = "http://localhost/page"
			tab.displayBrowserFrame(browserFrame{pixels: image.NewRGBA(image.Rect(0, 0, 200, 100)), device: browserDevice{Width: 400, Height: 200}, url: tab.pageURL})
			tab.pick = &browserSelection{phase: browserSelecting}
			tt := ui.NewTester(func() { d.applyAppearance(); d.conversationView() }, 390, 844)
			defer tt.Close()
			tt.Advance(time.Second)
			window.dispatch()
			frame := tab.getBrowserImageRect()
			canvas := tab.canvas.Bounds()
			tt.ClickAt(ui.Point{X: canvas.X + frame.Center().X, Y: canvas.Y + frame.Center().Y})
			waitBrowserValue(t, client.picks)
			rect := runtime.BrowserRect{X: 40, Y: 30, Width: 80, Height: 40}
			if action == "crop-error" {
				rect.X = 500
			}
			client.elements <- &runtime.BrowserElementInfo{URL: tab.pageURL, Selector: "#save", Text: "Save", ViewportWidth: 400, ViewportHeight: 200, Rect: rect}
			waitBrowserValue(t, window.updates)()
			tt.Advance(time.Second)
			if !tt.Focused(d.t("reference.comment")) {
				t.Fatal("未显示评论卡", tt.Texts())
			}
			tt.Type("review")
			root := tab.workspace.getRootSessionTab()
			if action == "frame-clear" {
				d.handleBrowserEvent(tab, json.RawMessage(`{"type":"frame_clear"}`))
				tt.Frame()
				tt.Advance(time.Second)
				if tt.HasText(d.t("reference.comment")) || root.composer.draft != nil {
					t.Fatal("画面失效后仍能确认旧选取")
				}
				return
			}
			// 2. 截图回执到达前允许取消，不能先切页或重复加入。
			button := "browser.addScreenshot"
			if action == "add" {
				button = "browser.add"
			} else if action == "cancel" {
				button = "cancel"
			}
			if err := tt.Click(d.t(button)); err != nil {
				t.Fatal(err)
			}
			if button == "browser.addScreenshot" {
				if tab.workspace.selectedPane.getSelectedTab() != tab || tab.pick == nil || tab.frame.pixels == nil {
					t.Fatal("提前切页或清空定帧")
				}
				if action == "cancel-capture" {
					tt.Key(0, ui.KeyEscape)
				} else {
					tt.Type("late")
					add, _ := tt.Find(d.t("browser.add"))
					tt.ClickAt(add.Center())
				}
				waitBrowserValue(t, window.updates)()
			}
			tt.Advance(time.Second)
			if strings.HasPrefix(action, "cancel") {
				if tab.workspace.selectedPane.getSelectedTab() != tab || tab.pick != nil || root.composer.draft != nil {
					t.Fatal("取消后改变了页面或草稿")
				}
				return
			}
			draft := root.composer.draft
			if active, _ := tt.TextInputActive(); tab.workspace.selectedPane.getSelectedTab() != root || draft == nil || len(draft.Content) == 0 || draft.Content[0].Reference.Comment != "review" || active || tt.Focused(d.t("message")) {
				t.Fatal("浏览器引用应落回主草稿且不弹键盘", draft, tt.Texts())
			}
			if action == "camera" {
				if len(draft.Content) != 2 || draft.Content[1].Image == nil {
					t.Fatal("截图顺序错误", draft.Content)
				}
			} else if len(draft.Content) != 1 {
				t.Fatal(draft.Content)
			}
			if action == "crop-error" && len(d.pendingToasts) == 0 {
				t.Fatal("裁剪失败没有提示")
			}
		})
	}
}

// TestBrowserPageTabTitle 验证活动页的标题、主机名、默认名及断线后的保留。
func TestBrowserPageTabTitle(t *testing.T) {
	for _, tc := range []struct {
		name, title, address, want string
	}{
		{"page title", "Issue tracker", "https://example.org/tasks", "Issue tracker"},
		{"hostname", "", "https://example.org:8443/tasks", "example.org"},
		{"chrome blank", "", "chrome://newtab/", "浏览器"},
		{"about blank", "", "about:blank", "浏览器"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 只从活动页取显示名；丢掉连接后仍显示相同的标签名。
			d, tab, _, _ := newBrowserTestDesktop(t)
			pane := tab.workspace.selectedPane
			data := json.RawMessage(fmt.Sprintf(`{"type":"tabs","tabs":[{"title":"Inactive"},{"active":true,"title":%q,"url":%q}]}`, tc.title, tc.address))
			d.handleBrowserEvent(tab, data)
			if got := d.getPaneTabs(tab.workspace, pane, false)[1].Title; got != tc.want {
				t.Fatalf("浏览器标题 = %q，期望 %q", got, tc.want)
			}
			d.stopBrowser(tab, "Disconnected")
			if got := d.getPaneTabs(tab.workspace, pane, false)[1].Title; got != tc.want || len(tab.tabs) != 0 {
				t.Fatalf("断线后标题 = %q，期望 %q；页面列表 = %v", got, tc.want, tab.tabs)
			}
		})
	}
}
