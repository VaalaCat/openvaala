package app

import (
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
