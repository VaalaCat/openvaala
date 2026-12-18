package app

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	kit "github.com/VaalaCat/mygo-kit"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
)

// TestRPCLogActionSize 检查暂停和恢复日志后，操作按钮不改变尺寸。
func TestRPCLogActionSize(t *testing.T) {
	ui.TakeTurn(t)
	d := testDesktop()
	d.preferences.Style = "workbench"
	tester := ui.NewTester(func() { d.applyAppearance(); d.rpcLogView() }, 650, 400)
	for _, status := range []struct {
		paused bool
		label  string
	}{{false, "pause"}, {true, "resume"}, {false, "pause"}} {
		d.handleRPCLogPaused(d.serverConnection, d.foregroundRequest, status.paused, nil)
		tester.Frame()
		for _, action := range []string{status.label, "clear", "export.jsonl"} {
			bounds, found := tester.Find(d.t(action))
			if !found || bounds.W != 22 || bounds.H != 22 {
				t.Errorf("paused=%v: %s bounds=%+v, want 22×22", status.paused, action, bounds)
			}
		}
	}
}

// TestRPCLogRowCorners 检查选中底色和键盘焦点的实际轮廓。
func TestRPCLogRowCorners(t *testing.T) {
	ui.TakeTurn(t)
	for _, tt := range []struct {
		style, palette string
		rounded        bool
	}{{"workbench", "one", false}, {"sharp", "one", false}, {"floating", "neutral", true}} {
		t.Run(tt.style+"/"+tt.palette, func(t *testing.T) {
			theme, _ := kit.BuildTheme(tt.style, tt.palette, false)
			d := testDesktop()
			d.rpcSelected = 42
			row := rpcRow{Frame: runtimeclient.RPCFrame{Sequence: 42, Direction: runtimeclient.RPCSent}, Method: "conversation/get"}
			tester := ui.NewTester(func() {
				kit.ApplyTheme(theme)

				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16), s.Background(theme.Colors.Panel)).Children(func() { d.rpcRowView(row, false) })
			}, 320, 80)
			bounds, found := tester.Find("42 sent conversation/get  0 B")
			if !found {
				t.Fatalf("missing RPC row: %v", tester.Texts())
			}
			fill := bounds
			if tt.rounded {
				fill.X, fill.Y, fill.W = bounds.X+2, bounds.Y+2, bounds.W-4
			}
			assertSurfaceCorner(t, tester, fill, tt.rounded)
			x, y := int(bounds.X+bounds.W/2), int(bounds.Y)
			before := tester.Image().RGBAAt(x, y)
			tester.Key(0, ui.KeyTab)
			assertSurfaceCorner(t, tester, bounds, tt.rounded)
			if before == tester.Image().RGBAAt(x, y) {
				t.Fatal("keyboard focus did not change the row edge")
			}
		})
	}
}

// TestRPCLogPresentation 检查重复请求 ID 的连接归属与嵌套凭据遮罩。
func TestRPCLogPresentation(t *testing.T) {
	// 1. 相同 ID 在不同连接上独立配对。
	for _, connection := range []uint64{1, 2} {
		t.Run(string(rune('0'+connection)), func(t *testing.T) {
			frames := []runtimeclient.RPCFrame{{ConnectionID: 1, Direction: runtimeclient.RPCSent, Time: time.Unix(1, 0), Payload: json.RawMessage(`{"id":1,"method":"first"}`)}, {ConnectionID: 2, Direction: runtimeclient.RPCSent, Time: time.Unix(2, 0), Payload: json.RawMessage(`{"id":1,"method":"second"}`)}, {ConnectionID: connection, Direction: runtimeclient.RPCReceived, Time: time.Unix(3, 0), Payload: json.RawMessage(`{"id":1,"result":{}}`)}}
			rows := pairRPCFrames(frames)
			want := "first"
			if connection == 2 {
				want = "second"
			}
			if rows[2].Method != want {
				t.Fatalf("method=%s", rows[2].Method)
			}
		})
	}
	// 2. 展示与导出使用同一脱敏数据，不改变原始记录。
	data := []byte(`{"api_key":"secret","child":{"Authorization":"Bearer credential","token":"private","api_key":""},"message":"keep"}`)
	masked := string(maskRPCPayload(data))
	for _, secret := range []string{"secret", "credential", "private"} {
		if strings.Contains(masked, secret) {
			t.Fatalf("secret visible: %s", masked)
		}
	}
	if !strings.Contains(masked, "keep") {
		t.Fatal("normal content lost")
	}
}

// TestRPCLogControlsAfterSwitch 检查前一台服务器的控制结果不能暂停或清空新服日志。
func TestRPCLogControlsAfterSwitch(t *testing.T) {
	for _, tc := range []struct {
		name       string
		clear      bool
		switches   []string
		err        error
		wantPaused bool
		wantRows   int
	}{
		{"pause current", false, nil, nil, true, 1},
		{"clear current", true, nil, nil, false, 0},
		{"pause response after switching", false, []string{"b"}, nil, false, 1},
		{"clear response after round trip", true, []string{"b", localServerID}, nil, false, 1},
		{"pause error after round trip", false, []string{"b", localServerID}, errors.New("old pause error"), false, 1},
		{"clear error after switching", true, []string{"b"}, errors.New("old clear error"), false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.preferences.RemoteServers = []remoteServer{{ID: "b", URL: "ws://127.0.0.1:8/api/v1/openvaala"}}
			server, foreground := d.serverConnection, d.foregroundRequest
			for _, id := range tc.switches {
				d.forceSwitchServer(id)
			}
			d.rpcFrames = []runtimeclient.RPCFrame{{Sequence: 42}}
			d.rpcRows = pairRPCFrames(d.rpcFrames)
			if tc.clear {
				d.handleRPCLogCleared(server, foreground, tc.err)
			} else {
				d.handleRPCLogPaused(server, foreground, true, tc.err)
			}
			if d.rpcPaused != tc.wantPaused || len(d.rpcFrames) != tc.wantRows || len(d.rpcRows) != tc.wantRows || d.rpcError != nil {
				t.Fatalf("paused=%t frames=%d rows=%d error=%v", d.rpcPaused, len(d.rpcFrames), len(d.rpcRows), d.rpcError)
			}
		})
	}
}

// TestRPCPayloadLiterals 检查脱敏不转换数值、不重排键，也不会漏过重复字段。
func TestRPCPayloadLiterals(t *testing.T) {
	for _, tc := range []struct{ name, source, want string }{
		{"numeric lexemes", ` {"z":9007199254740993,"a":[1e-7,-0,9223372036854775807]} `, ` {"z":9007199254740993,"a":[1e-7,-0,9223372036854775807]} `},
		{"duplicate and escaped keys", `{"z":[{"to\u006ben":"secret","TOKEN":"other"}],"a":-0}`, `{"z":[{"to\u006ben":"••••••","TOKEN":"••••••"}],"a":-0}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := string(maskRPCPayload([]byte(tc.source))); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// TestRPCFilterToolbar 检查两行筛选控件在常规和窄面板里的间隔及右侧对齐。
func TestRPCFilterToolbar(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		style  string
		width  int
		paused bool
	}{{"floating", 300, false}, {"floating", 236, true}, {"workbench", 320, false}} {
		t.Run(tc.style, func(t *testing.T) {
			// 1. 用真实的输入框、方向下拉和三个操作按钮绘制筛选区。
			d := testDesktop()
			d.rpcPaused = tc.paused
			theme, _ := kit.BuildTheme(tc.style, "neutral", false)
			tt := ui.NewTester(func() {
				kit.ApplyTheme(theme)
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(0)).Children(func() { d.rpcLogView() })
			}, float32(tc.width), 400)
			find := func(key string) ui.Rect {
				t.Helper()
				r, ok := tt.Find(d.t(key))
				if !ok {
					t.Fatalf("missing %s: %v", key, tt.Texts())
				}
				return r
			}
			method, conversation, direction := find("rpc.method.filter"), find("rpc.conversation.filter"), find("direction")
			label := "pause"
			if tc.paused {
				label = "resume"
			}
			pause, clear, export := find(label), find("clear"), find("export.jsonl")
			// 2. 上下两行共用左右边线，按钮与方向筛选的间隔也为 8。
			if method.X != 12 || method.Y != 8 || method.W != conversation.W || conversation.X-method.X-method.W != 8 || direction.X != method.X || direction.Y-method.Y-method.H != 8 || export.X+export.W != conversation.X+conversation.W || export.X+export.W != float32(tc.width-12) {
				t.Fatalf("筛选框布局：%v %v %v %v", method, conversation, direction, export)
			}
			prev := direction
			for _, button := range []ui.Rect{pause, clear, export} {
				if button.X-prev.X-prev.W != 8 || button.Y != direction.Y || button.H != method.H || button.H != theme.Metrics.TabActionSize {
					t.Fatalf("操作区位置：%v %v", prev, button)
				}
				prev = button
			}
		})
	}
}
