package app

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/VaalaCat/mygo/ui"
)

// TestWebViewTitleBar 检查首屏和标题栏更新发送的网页状态。
func TestWebViewTitleBar(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name, initial, resized string
		mobile                 bool
	}{
		{"desktop", `{"height":0,"insetLeft":0,"insetRight":0}`, `{"height":28,"insetLeft":78,"insetRight":10}`, false},
		{"mobile", "", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = &tc.mobile
			d.webviewProxy = newWebviewProxy()
			defer d.webviewProxy.Close()
			encode := func() string {
				payload, err := json.Marshal(d.appBootstrap())
				if err != nil {
					t.Fatal(err)
				}
				var fields map[string]json.RawMessage
				if err := json.Unmarshal(payload, &fields); err != nil {
					t.Fatal(err)
				}
				return string(fields["titleBar"])
			}
			var pushed []string
			var uiContext *ui.Context
			tester := ui.NewTester(func() {
				uiContext = ui.Current()
				d.watchWebViewTitleBar(func() { pushed = append(pushed, encode()) })
			}, 800, 600)
			defer tester.Close()
			if got := encode(); got != tc.initial {
				t.Fatalf("首屏 titleBar = %q，期望 %q", got, tc.initial)
			}
			bar := ui.TitleBar{Height: 28, Left: 78, Right: 10}
			tester.SetScale(2)
			tester.SetTitleBar(bar)
			tester.Frame()
			if got := encode(); got != tc.resized {
				t.Fatalf("调整标题栏后的 titleBar = %q，期望 %q", got, tc.resized)
			}
			uiContext.SetZoom(2)
			tester.Frame()
			if got := encode(); got != tc.resized {
				t.Fatalf("原生 UI 缩放改变了 WebView 逻辑点：%q", got)
			}
			tester.SetTitleBar(ui.TitleBar{})
			tester.Frame()
			if tc.mobile && len(pushed) != 0 || !tc.mobile && (len(pushed) != 3 || pushed[1] != tc.resized || pushed[2] != tc.initial) {
				t.Fatalf("标题栏更新推送 = %v", pushed)
			}
		})
	}
}

func TestWebviewKeyboardFrame(t *testing.T) {
	ui.TakeTurn(t)
	type step struct {
		stream bool
		inset  float32
		want   float32
	}
	for _, tc := range []struct {
		name       string
		android    bool
		bottom     float32
		lastHeight float32
		steps      []step
	}{
		{"android", true, 24, 276, []step{{false, 24, 772}, {true, 24, 772}, {true, 86, 772}, {true, 364, 772}, {true, 320, 772}, {true, 180, 772}, {true, 24, 772}, {false, 300, 496}, {true, 300, 772}, {false, 300, 496}}},
		{"android without bottom inset, keyboard already open", true, 0, 300, []step{{false, 0, 796}, {false, 300, 496}, {true, 300, 796}}},
		{"other platform", false, 24, 0, []step{{true, 24, 772}, {true, 300, 496}, {false, 24, 772}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			var view ui.Element
			var mounted ui.Signal[bool]
			tester := ui.NewTester(func() {
				ui.Show(mounted.Get, func() { view = d.showEmbeddedWebview(tc.android) })
			}, 390, 820)
			defer tester.Close()
			tester.SetInsets(24, 0, tc.bottom, 0)
			mounted.Set(true)
			tester.Frame()
			heights := make(chan float32, 1)
			stream := &webviewKeyboardStream{stop: func() {}, heights: heights}
			for _, step := range tc.steps {
				if step.stream {
					d.webviewKeyboard.Set(stream)
				} else {
					d.webviewKeyboard.Set(nil)
				}
				tester.SetInsets(24, 0, step.inset, 0)
				tester.Frame()
				if got := view.Bounds(); got != (ui.Rect{Y: 24, W: 390, H: step.want}) {
					t.Fatalf("高度流 %t，底部 inset %g：WebView 外框 = %+v，期望高度 %g", step.stream, step.inset, got, step.want)
				}
			}
			if tc.android {
				if len(heights) != 1 || <-heights != tc.lastHeight {
					t.Fatalf("流只应保留最后一次发送的覆盖高度 %g", tc.lastHeight)
				}
			} else if len(heights) != 0 {
				t.Fatal("非安卓没有高度推送")
			}
		})
	}
}

func TestWebviewKeyboardResize(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name                  string
		width, height, bottom float32
	}{{"landscape", 844, 390, 48}, {"split", 390, 610, 0}} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			var view ui.Element
			var mounted ui.Signal[bool]
			tester := ui.NewTester(func() {
				ui.Show(mounted.Get, func() { view = d.showEmbeddedWebview(true) })
			}, 390, 844)
			defer tester.Close()
			tester.SetInsets(24, 0, 24, 0)
			mounted.Set(true)
			tester.Frame()
			heights := make(chan float32, 1)
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			d.webviewKeyboard.Set(&webviewKeyboardStream{stop: stop, heights: heights})
			tester.SetInsets(24, 0, 250, 0)
			tester.Resize(tc.width, tc.height)
			tester.SetInsets(24, 0, tc.bottom, 0)
			if d.webviewKeyboard.Peek() != nil || ctx.Err() == nil || view.Bounds().H != tc.height-24-tc.bottom {
				t.Fatalf("窗口变化后仍使用旧高度流：frame=%+v, flow=%t", view.Bounds(), d.webviewKeyboard.Peek() != nil)
			}
			d.webviewKeyboard.Set(&webviewKeyboardStream{stop: func() {}, heights: heights})
			tester.SetInsets(24, 0, 265, 0)
			if view.Bounds().H != tc.height-24-tc.bottom || len(heights) != 1 || <-heights != 265-tc.bottom {
				t.Fatal("重新聚焦后没有按新窗口取遮挡高度")
			}
		})
	}
}
