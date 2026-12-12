package desktop

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	kit "github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/egoist/mygo/ui"
)

// TestRPCLogRowCorners 检查选中底色和键盘焦点的实际轮廓。
func TestRPCLogRowCorners(t *testing.T) {
	for _, tt := range []struct {
		style, palette string
		rounded        bool
	}{{"workbench", "one", false}, {"sharp", "one", false}, {"floating", "neutral", true}} {
		t.Run(tt.style+"/"+tt.palette, func(t *testing.T) {
			theme, _ := kit.BuildTheme(tt.style, tt.palette, false)
			d := testDesktop()
			d.rpcSelected = 42
			row := rpcRow{Frame: runtimeclient.RPCFrame{Sequence: 42, Direction: runtimeclient.RPCSent}, Method: "conversation/get"}
			tester := ui.NewTester(func(c *ui.Context) {
				kit.ApplyTheme(c, theme)
				ui.Column(c).Fill().Padding(16).Background(theme.Colors.Panel).Children(func() { d.rpcRowView(c, row, false) })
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
