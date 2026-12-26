package app

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/VaalaCat/mygo/plugins/permissionflow"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/dao"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/externalagent"
	worldpeer "github.com/VaalaCat/openvaala/pkg/world/peer"
	"github.com/VaalaCat/openvaala/pkg/worldprotocol"
)

// TestServerQRCode 检查连接码只回填表单，无效二维码不覆盖原输入。
func TestServerQRCode(t *testing.T) {
	for _, tc := range []struct {
		name, code, address, token string
		valid                      bool
	}{
		{"server link", "https://server.example/#token=scanned", "wss://server.example/api/v1/openvaala", "scanned", true},
		{"web path", "https://server.example/web/v1/", "https://server.example/web/v1/", "", true},
		{"websocket", "ws://server.example:8790/rpc", "ws://server.example:8790/rpc", "", true},
		{"invalid", "mailto://unrelated.example", "wss://old.example/rpc", "existing", false},
		{"plain text", "hello", "wss://old.example/rpc", "existing", false},
		{"digits", "123456", "wss://old.example/rpc", "existing", false},
		{"news link", "https://example.com/news", "wss://old.example/rpc", "existing", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.serverForm.URL, d.serverForm.Token = "wss://old.example/rpc", "existing"
			if valid := d.applyServerQRCode(tc.code); valid != tc.valid || d.serverForm.URL != tc.address || d.serverForm.Token != tc.token || len(d.preferences.RemoteServers) != 0 {
				t.Fatalf("扫码回填不符：valid=%t form=%+v servers=%v", valid, d.serverForm, d.preferences.RemoteServers)
			}
		})
	}
}

// TestServerQRPermissionDenied 验证系统拒绝相机权限后仍可粘贴服务器链接。
func TestServerQRPermissionDenied(t *testing.T) {
	ui.TakeTurn(t)
	for _, permission := range []permissionflow.Status{permissionflow.Denied, permissionflow.Unknown} {
		t.Run(permission.String(), func(t *testing.T) {
			d := testDesktop()
			window := &testUpdateWindow{updates: make(chan func(), 8)}
			d.window = window
			var edited ui.Signal[struct{}]
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Children(func() {
					d.serverQRScanner(func() {}, func(context.Context, permissionflow.Permission) (permissionflow.Status, error) {
						return permission, nil
					})
					d.serverFormView(&edited)
				})
			}, 390, 740)
			defer tester.Close()
			if err := tester.Click(d.t("server.scan")); err != nil {
				t.Fatal(err)
			}
			d.tasks.Wait()
			window.dispatch()
			tester.Advance(time.Second)
			if !tester.HasText(d.t("server.scan.permission")) {
				t.Fatal(tester.Texts())
			}
			if err := tester.Click(d.t("server.scan.manual")); err != nil {
				t.Fatal(err)
			}
			tester.Advance(time.Second)
			if err := tester.Click(d.t("server.address")); err != nil {
				t.Fatal(err, tester.Texts())
			}
			tester.SetClipboard("https://server.example/#token=pasted")
			tester.Key(ui.Cmd, ui.KeyV)
			if d.serverForm.Token != "pasted" {
				t.Fatal("拒绝相机权限后无法粘贴链接", tester.Texts())
			}
		})
	}
}

// TestServerFormNarrowActions 检查 320/390pt 的服务器表单可以显示全部操作。
func TestServerFormNarrowActions(t *testing.T) {
	ui.TakeTurn(t)
	for _, width := range []int{320, 390} {
		t.Run(strconv.Itoa(width), func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(true)
			d.preferences.Language = "en"
			d.serversDialogOpen = true
			d.openServerForm(nil)
			d.serverForm.URL = "https://server.example"
			tester := ui.NewTester(d.view, float32(width), 780)
			defer tester.Close()
			tester.Advance(time.Second)
			var firstY float32
			wrapped := false
			for i, key := range []string{"server.test", "server.back", "server.save.only", "server.save.and.switch"} {
				button, ok := tester.AccessByRole(ui.RoleButton, d.t(key))
				bounds, _ := tester.Find(d.t(key))
				if !ok || bounds.W <= 0 || bounds.X < 0 || bounds.X+bounds.W > float32(width) || button.Disabled {
					t.Fatalf("%s 超出表单或不可用：%+v %v", key, bounds, tester.Texts())
				}
				if i == 0 {
					firstY = bounds.Y
				} else {
					wrapped = wrapped || bounds.Y > firstY
				}
			}
			if !wrapped && width == 320 {
				t.Fatal("320pt 下四个按钮仍挤在一行")
			}
		})
	}
}

// TestSidebarServerRowsLive 检查打开的显示设置菜单同步档案与至少一个可见档案的说明。
func TestSidebarServerRowsLive(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name  string
		touch bool
	}{{"desktop", false}, {"touch", true}} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = &tc.touch
			d.preferences.Language = "en"
			d.profileID = localServerID
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Align(s.Start), s.Padding(8)).Children(func() {
					d.sidebarDisplayMenu(ui.Button("Display"), "Archive")
				})
			}, 700, 600)
			defer tester.Close()
			for _, label := range []string{"Display", d.t("sidebar.servers")} {
				if err := tester.Click(label); err != nil {
					t.Fatal(err)
				}
				tester.Advance(time.Second)
			}
			local, ok := tester.AccessByRole(ui.RoleMenuItem, d.t("server.local"))
			if !ok || !local.Disabled || !tester.HasText("1 / 1") {
				t.Fatalf("仅有一个服务器时应禁用：%+v %v", local, tester.Texts())
			}
			if !tc.touch {
				if tester.HasText(d.t("server.keepOne")) {
					t.Fatal("悬停前即显示了桌面提示")
				}
				tester.MoveTo(local.Bounds.Center())
				tester.Advance(time.Second)
			}
			if !tester.HasText(d.t("server.keepOne")) {
				t.Fatalf("未显示禁用原因：%v", tester.Texts())
			}
			d.preferences.RemoteServers = []remoteServer{{ID: "remote", Name: "New server", URL: "wss://remote.test"}}
			d.sidebarChanged.Notify()
			tester.Advance(time.Second)
			local, _ = tester.AccessByRole(ui.RoleMenuItem, d.t("server.local"))
			if local.Disabled || !tester.HasText("New server") || !tester.HasText("2 / 2") {
				t.Fatalf("打开的菜单未更新档案和计数：%+v %v", local, tester.Texts())
			}
		})
	}
}

// TestServerMenusInShortWindow 检查菜单在触发器上下的滚动、焦点和末尾操作。
func TestServerMenusInShortWindow(t *testing.T) {
	for _, tc := range []struct {
		name      string
		sidebar   bool
		bottom    bool
		long      bool
		lastFocus bool
	}{
		{name: "switch-above", bottom: true, long: true},
		{name: "switch-selected-at-end", long: true, lastFocus: true},
		{name: "switch-short"},
		{name: "display-below", sidebar: true, long: true},
		{name: "display-above", sidebar: true, bottom: true, long: true},
		{name: "display-short", sidebar: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 把同一个菜单触发器放在窗口顶部或底部。
			d := testDesktop()
			d.preferences.Language = "en"
			d.profileID = localServerID
			const triggerLabel = "Open test menu"
			const archiveLabel = "Show archived projects"
			first, action := d.t("server.local"), d.t("server.manage.ellipsis")
			if tc.sidebar {
				first, action = d.t("sidebar.views"), archiveLabel
				d.preferences.ProjectManualOrder = []string{"workspace"}
			}
			lastProfile := ""
			if tc.long {
				for i := range 22 {
					id := "node-" + strconv.Itoa(i)
					lastProfile = "Server " + strconv.Itoa(i)
					d.preferences.RemoteServers = append(d.preferences.RemoteServers, remoteServer{ID: id, Name: lastProfile, URL: "wss://" + id + ".example"})
					d.preferences.HiddenServers = append(d.preferences.HiddenServers, id)
				}
				if tc.lastFocus {
					d.profileID = d.preferences.RemoteServers[len(d.preferences.RemoteServers)-1].ID
				}
			}
			const height = 330
			ui.TakeTurn(t)
			tester := ui.NewTester(func() {
				d.applyAppearance()
				column := ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Start), s.Padding(8))
				if tc.bottom {
					column.Style(s.Justify(s.End))
				}
				column.Children(func() {
					trigger := ui.Button(triggerLabel)
					if tc.sidebar {
						d.sidebarDisplayMenu(trigger, archiveLabel)
					} else {
						d.serverMenuPopover(trigger, ui.NewSignal(false))
					}
				})
			}, 520, height)
			if err := tester.Click(triggerLabel); err != nil {
				t.Fatal(err)
			}
			tester.Advance(time.Second)
			trigger, _ := tester.Find(triggerLabel)
			assertVisible := func(label string) ui.Rect {
				t.Helper()
				r, ok := tester.Find(label)
				if !ok || r.H < 24 || r.Y < 0 || r.Y+r.H > height ||
					tc.bottom && r.Y+r.H > trigger.Y || !tc.bottom && r.Y < trigger.Y+trigger.H {
					t.Fatalf("%q is not fully visible on the expected side: row=%+v trigger=%+v", label, r, trigger)
				}
				return r
			}

			// 2. 打开时显示聚焦行；长菜单用滚轮或方向键找到末尾。
			focus := first
			if tc.lastFocus {
				focus = lastProfile
			}
			focusBounds := assertVisible(focus)
			if tc.sidebar {
				if err := tester.Click(d.t("sidebar.servers")); err != nil {
					t.Fatal(err)
				}
				tester.Advance(time.Second)
				if !tester.HasText(d.t("server.local")) {
					t.Fatal(tester.Texts())
				}
				if tc.long {
					r0, _ := tester.Find(d.t("server.local"))
					for range 10 {
						tester.Scroll(r0.Center(), 0, 120)
					}
					tester.Advance(time.Second)
					r, ok := tester.Find(lastProfile)
					if !ok || r.Y < 0 || r.Y+r.H > height {
						t.Fatal(r, tester.Texts())
					}
				}
				return
			}
			if !tester.Focused(focus) {
				t.Fatalf("opening did not focus %q", focus)
			}
			if tc.long || tc.sidebar {
				if tc.long && !tc.lastFocus {
					if tail, found := tester.Find(lastProfile); found && tail.H > 0 && tail.Y < height && tail.Y+tail.H > 0 {
						t.Fatalf("last profile shown before scrolling: %+v", tail)
					}
					x, y := focusBounds.X+focusBounds.W/2, focusBounds.Y+focusBounds.H/2
					for range 12 {
						tester.Scroll(ui.Point{X: x, Y: y}, 0, 120)
					}
					assertVisible(lastProfile)
				}
				tester.Key(0, ui.KeyEnd)
				if !tester.Focused(action) {
					t.Fatalf("End did not focus %q", action)
				}
			} else {
				// 3. 短菜单的末项之后是窗口内容，点击可关闭菜单。
				if tc.sidebar {
					assertVisible(d.t("server.local"))
					if err := tester.Click(d.t("server.local")); err != nil {
						t.Fatal(err)
					}
					if len(d.preferences.HiddenServers) != 0 {
						t.Fatal("the only visible server was hidden")
					}
				}
				tail := assertVisible(action)
				tester.ClickAt(ui.Point{X: tail.X + tail.W/2, Y: tail.Y + tail.H + 12})
				if tester.HasText(action) {
					t.Fatal("short menu did not shrink to its content")
				}
				return
			}

			// 4. 最后一项可以执行，真正进入管理窗口或清空手动排序。
			assertVisible(action)
			tester.Key(0, ui.KeyEnter)
			if tc.sidebar && !d.archived || !tc.sidebar && !d.serversDialogOpen {
				t.Fatalf("action %q did not run", action)
			}
		})
	}
}

// TestServerMenuWorldRoute 检查同一台服务器断开并重连时，状态提示和切换菜单显示本次连接路径。
func TestServerMenuWorldRoute(t *testing.T) {
	for _, tc := range []struct {
		language, locale, trigger, connected, reconnecting, direct, relay, instance, offline string
	}{
		{"en", "en", "Switch server", "Connected", "Reconnecting…", "Direct: studio.lan:8790", "Relay: edge.example", "Relay: edge-2.example (edge.example)", "Disconnected, reconnecting\nconfigured.example"},
		{"zh-CN", "zh-Hans", "切换服务器", "已连接", "正在重连…", "直连：studio.lan:8790", "中继：edge.example", "中继：edge-2.example（edge.example）", "已断开，正在重连\nconfigured.example"},
	} {
		t.Run(tc.language, func(t *testing.T) {
			d := testDesktop()
			d.preferences.Language = tc.language
			const profileID = "studio"
			d.preferences.RemoteServers = []remoteServer{{ID: profileID, Name: "Studio", URL: "wss://configured.example/api/v1/openvaala"}}
			server := &serverConnection{profileID: profileID, serverID: "studio-runtime"}
			d.serverConnections[profileID], d.serverConnection = server, server
			ui.TakeTurn(t)
			tester := ui.NewTester(d.view, 1000, 720)
			tester.SetLocale(tc.locale)
			for _, step := range []struct {
				name, status, host, route, absent string
				event                             runtimeclient.ConnectionChanged
			}{
				{"direct", tc.connected, "studio.lan:8790", tc.direct, tc.relay, runtimeclient.ConnectionChanged{State: runtimeclient.ConnectionConnected, ServerID: "studio-runtime", WorldRoute: worldpeer.PeerRoute{URL: "http://studio.lan:8790/deploy"}}},
				{"disconnected", tc.reconnecting, "configured.example", tc.offline, tc.direct, runtimeclient.ConnectionChanged{State: runtimeclient.ConnectionReconnecting}},
				{"single relay", tc.connected, "edge.example", tc.relay, tc.direct, runtimeclient.ConnectionChanged{State: runtimeclient.ConnectionConnected, ServerID: "studio-runtime", WorldRoute: worldpeer.PeerRoute{URL: "wss://edge.example/relay", RelayEntry: "https://edge.example"}}},
				{"relay instance", tc.connected, "edge-2.example", tc.instance, tc.relay, runtimeclient.ConnectionChanged{State: runtimeclient.ConnectionConnected, ServerID: "studio-runtime", WorldRoute: worldpeer.PeerRoute{URL: "wss://edge-2.example/relay", RelayEntry: "https://edge.example"}}},
			} {
				t.Run(step.name, func(t *testing.T) {
					d.handleClientEvent(server, &step.event)
					tester.Frame()
					trigger := tc.trigger + "  Studio  " + step.status
					bounds, ok := tester.Find(trigger)
					if !ok {
						t.Fatalf("missing status button %q in %q", trigger, tester.Texts())
					}
					tester.MoveTo(ui.Point{X: bounds.X + bounds.W/2, Y: bounds.Y + bounds.H/2})
					tester.Advance(700 * time.Millisecond)
					tooltip := step.status
					if step.event.State == runtimeclient.ConnectionConnected {
						tooltip += "\n" + step.route
					}
					if !tester.HasText(tooltip) || tester.HasText(step.absent) {
						t.Fatalf("tooltip = %q, want %q without %q", tester.Texts(), tooltip, step.absent)
					}
					if err := tester.Click(trigger); err != nil {
						t.Fatal(err)
					}
					host, ok := tester.Find(step.host)
					if !ok || tester.HasText(step.route) {
						t.Fatalf("expected menu host %q without tooltip, got %q", step.host, tester.Texts())
					}
					tester.MoveTo(ui.Point{X: host.X + host.W/2, Y: host.Y + host.H/2})
					tester.Advance(700 * time.Millisecond)
					if !tester.HasText(step.route) || tester.HasText(step.absent) {
						t.Fatalf("server menu tooltip = %q, want %q without %q", tester.Texts(), step.route, step.absent)
					}
					tester.MoveTo(ui.Point{X: 400, Y: 300})
					tester.Key(0, ui.KeyEscape)
					// 关闭菜单后焦点还在原触发器；下一次悬停前让焦点离开它。
					tester.Key(0, ui.KeyTab)
				})
			}
		})
	}
}

// TestServerMenuProfiles 检查切换菜单用同一批档案显示各自的路径、状态和本机译名。
func TestServerMenuProfiles(t *testing.T) {
	d := testDesktop()
	d.localServer.URL = "ws://127.0.0.1:8790/api/v1/openvaala"
	d.serverConnection.name = "workstation-hostname"
	servers := []struct {
		name, configuredHost, host, zh, en string
		connection                         *serverConnection
	}{
		{"Studio", "studio.example", "studio.lan:8790", "已连接\n直连：studio.lan:8790", "Connected\nDirect: studio.lan:8790", &serverConnection{connectionState: runtimeclient.ConnectionConnected, worldRoute: worldpeer.PeerRoute{URL: "https://studio.lan:8790"}}},
		{"Build", "build.example", "edge-2.example", "已连接\n中继：edge-2.example（edge.example）", "Connected\nRelay: edge-2.example (edge.example)", &serverConnection{connectionState: runtimeclient.ConnectionConnected, worldRoute: worldpeer.PeerRoute{URL: "wss://edge-2.example", RelayEntry: "https://edge.example"}}},
		{"Retry", "retry.example", "retry.example", "已断开，正在重连\nretry.example", "Disconnected, reconnecting\nretry.example", &serverConnection{connectionState: runtimeclient.ConnectionReconnecting}},
		{"Standby", "standby.example", "standby.example", "连接中\nstandby.example", "Connecting\nstandby.example", &serverConnection{connectionState: runtimeclient.ConnectionConnecting}},
		{"Offline", "offline.example", "offline.example", "已断开\noffline.example", "Disconnected\noffline.example", &serverConnection{connectionState: runtimeclient.ConnectionReconnecting, clientStopped: true}},
		{"Hidden", "hidden.example", "hidden.example", "已隐藏\nhidden.example", "Hidden\nhidden.example", nil},
		{"Later", "later.example", "later.example", "已达到 3 台连接上限\nlater.example", "3-server connection limit reached\nlater.example", nil},
		{"Plain", "plain.example", "plain.example", "已连接\n直连：plain.example", "Connected\nDirect: plain.example", &serverConnection{connectionState: runtimeclient.ConnectionConnected}},
	}
	d.preferences.HiddenServers = []string{"Hidden"}
	ui.TakeTurn(t)
	tester := ui.NewTester(d.view, 1000, 720)
	for _, language := range []struct{ preference, locale, local, trigger string }{
		{"zh-CN", "zh-Hans", "本机", "切换服务器  本机  已连接"},
		{"en", "en", "Local", "Switch server  Local  Connected"},
	} {
		t.Run(language.preference, func(t *testing.T) {
			d.preferences.Language = language.preference
			d.appearanceChanged.Notify()
			tester.SetLocale(language.locale)
			// 1. 每次打开菜单时只准备本机和至多两条池内连接。
			for _, indices := range [][]int{{0, 1, 5, 6}, {2, 4}, {3, 7}} {
				d.preferences.RemoteServers = nil
				d.serverConnections = map[string]*serverConnection{localServerID: d.serverConnection}
				for _, index := range indices {
					server := servers[index]
					d.preferences.RemoteServers = append(d.preferences.RemoteServers, remoteServer{ID: server.name, Name: server.name, URL: "wss://" + server.configuredHost + "/api/v1/openvaala"})
					if server.connection != nil {
						server.connection.profileID = server.name
						d.serverConnections[server.name] = server.connection
					}
				}
				d.connectionChanged.Notify()
				tester.Frame()
				if err := tester.Click(language.trigger); err != nil {
					t.Fatal(err)
				}
				tester.Advance(time.Second)
				// 2. 所有地址在同一列；悬停才显示完整连接信息。
				localHost, _ := tester.Find("127.0.0.1:8790")
				for _, index := range indices {
					server := servers[index]
					want := server.zh
					if language.preference == "en" {
						want = server.en
					}
					row, ok := tester.Find(server.name)
					host, found := tester.Find(server.host)
					if !ok || row.H != 24 || !found || host.X != localHost.X || host.Y < row.Y || host.Y+host.H > row.Y+row.H {
						t.Errorf("%s row=%+v, host %q=%+v, local host x=%v", server.name, row, server.host, host, localHost.X)
					}
					if tester.HasText(want) {
						t.Errorf("%s: tooltip visible before hover", server.name)
					}
					tester.MoveTo(ui.Point{X: row.X + row.W/2, Y: row.Y + row.H/2})
					tester.Advance(700 * time.Millisecond)
					if !tester.HasText(want) {
						t.Errorf("%s: tooltip = %q, want %q", server.name, tester.Texts(), want)
					}
				}
				if !tester.Focused(language.local) || !tester.HasText("127.0.0.1:8790") {
					t.Errorf("missing selected local row %q with host: %q", language.local, tester.Texts())
				}
				if d.serverConnections["Hidden"] != nil || d.serverConnections["Later"] != nil {
					t.Fatal("opening the menu started a connection")
				}
				tester.MoveTo(ui.Point{X: 400, Y: 300})
				tester.Key(0, ui.KeyEscape)
			}
		})
	}
}

func TestMobileLocalRuntimeOnDemand(t *testing.T) {
	for _, mobile := range []bool{true, false} {
		d := testDesktop()
		d.mobilePlatform = &mobile
		d.preferences.RemoteServers = []remoteServer{{ID: "remote", URL: "ws://example.com"}}
		d.preferences.ActiveServer = "remote"
		d.updateServerConnections()
		if (d.serverConnections[localServerID] != nil) == mobile {
			t.Fatalf("mobile=%v: local connection while remote selected", mobile)
		}
		d.forceSwitchServer(localServerID)
		if d.serverConnections[localServerID] == nil || d.profileID != localServerID {
			t.Fatal("切换本机后没有建立连接")
		}
	}
}

// TestServerAddressActions 输入和清空地址时，三个操作立即更新且地址框保留焦点。
func TestServerAddressActions(t *testing.T) {
	ui.TakeTurn(t)
	relay, err := worldpeer.FormatRemoteAccessURL("", worldpeer.RemoteAccessTarget{Name: "Studio", PublicKey: make([]byte, 32), Entries: worldprotocol.PeerEntries{Relays: []string{"https://relay.test"}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, link string
		mobile     bool
	}{{"直连", "https://studio.test/#token=example", false}, {"中继", relay, true}} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = &tc.mobile
			d.openServersDialog()
			tt := ui.NewTester(func() { d.applyAppearance(); d.serversDialogView() }, 390, 844)
			defer tt.Close()
			address := d.t("server.address")
			for _, label := range []string{d.t("server.add"), address} {
				tt.Advance(time.Second)
				if err := tt.Click(label); err != nil {
					t.Fatal(err)
				}
			}
			check := func(disabled bool) {
				t.Helper()
				tt.Frame()
				if !tt.Focused(address) {
					t.Fatal("地址框失焦", tt.Texts())
				}
				for _, key := range []string{"server.test", "server.save.only", "server.save.and.switch"} {
					button, ok := tt.AccessNamed(d.t(key))
					if !ok || button.Disabled != disabled {
						t.Errorf("%s: 找到=%t，禁用=%t，预期=%t", key, ok, button.Disabled, disabled)
					}
				}
			}
			check(true)
			tt.Type(tc.link)
			check(false)
			tt.Key(ui.Cmd, ui.KeyA)
			tt.Key(0, ui.KeyBackspace)
			check(true)
		})
	}
}

// TestServerFormFocus 编辑服务器名称时，其他弹窗和会话更新不应重建输入框。
func TestServerFormFocus(t *testing.T) {
	ui.TakeTurn(t)
	for _, name := range []string{"work", "studio"} {
		t.Run(name, func(t *testing.T) {
			d := testDesktop()
			d.serversDialogOpen = true
			d.serverFormOpen = true
			tt := ui.NewTester(func() { d.applyAppearance(); d.serversDialogView() }, 640, 700)
			defer tt.Close()
			tt.Advance(time.Second)
			label := d.t("server.name")
			if err := tt.Click(label); err != nil {
				t.Fatal(err)
			}
			for range 20 {
				tt.Type(name)
				d.dialogsChanged.Notify()
				tt.Frame()
				if !tt.Focused(label) {
					t.Fatal("编辑失焦", tt.Texts())
				}
			}
		})
	}
}

// TestDialogListAlignment 同宽面板的列表从同一位置开始，表头与输入框不叠加行内边距。
func TestDialogListAlignment(t *testing.T) {
	ui.TakeTurn(t)
	for _, kind := range []string{"servers", "search", "import"} {
		t.Run(kind, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(true)
			title := "Studio"
			var draw func()
			switch kind {
			case "servers":
				d.openServersDialog()
				d.preferences.RemoteServers = []remoteServer{{ID: "studio", Name: title, URL: "https://studio.example.org"}}
				draw = d.serversDialogView
			case "search":
				d.conversationSearch = title
				d.openSidebarSearch()
				d.searchPage = &sidebarConversationPage{loaded: true, entries: []dao.ConversationListEntry{{Conversation: defs.Conversation{ID: "chat", RootSessionID: "root", Title: title}}}}
				draw = d.sidebarSearchDialogView
			case "import":
				d.importDialog = &sessionImportDialog{sessions: []externalagent.ExternalSessionInfo{{SessionID: "one", Title: title, Cwd: "/work"}}}
				draw = d.importSessionView
			}
			tt := ui.NewTester(func() { d.applyAppearance(); draw() }, 390, 844)
			defer tt.Close()
			for range 30 {
				tt.Advance(30 * time.Millisecond)
			}
			r, ok := tt.Find(title)
			if !ok || r.X != 16 || r.X+r.W != 374 {
				t.Fatal(r, tt.Texts())
			}
		})
	}
}

// TestMobilePoolStatus 按需启动的本机与连接池已满的远端分别显示原因。
func TestMobilePoolStatus(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		id    string
		count int
		want  string
	}{{localServerID, 1, "server.onDemand"}, {"other", 2, "server.disconnected"}, {"other", 3, "sidebar.server.limit"}} {
		t.Run(tc.id+strconv.Itoa(tc.count), func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(true)
			d.profileID = "0"
			d.serverConnections = map[string]*serverConnection{}
			for i := range tc.count {
				d.serverConnections[strconv.Itoa(i)] = &serverConnection{}
			}
			profile := remoteServer{ID: tc.id, Name: "Test"}
			tt := ui.NewTester(func() { d.applyAppearance(); d.serverRowView(&profile, false, nil) }, 390, 100)
			defer tt.Close()
			if got := d.getSidebarServerStatus(profile); got != d.t(tc.want) || !tt.HasText(d.t(tc.want)) {
				t.Fatal(got, tt.Texts())
			}
		})
	}
}

// TestServerMoreMenu 通过管理列表的更多菜单编辑或删除远端档案。
func TestServerMoreMenu(t *testing.T) {
	ui.TakeTurn(t)
	for _, action := range []string{"server.edit.action", "delete"} {
		t.Run(action, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(true)
			d.preferences.RemoteServers = []remoteServer{{ID: "studio", Name: "Studio", URL: "https://studio.example.org"}}
			d.openServersDialog()
			tt := ui.NewTester(func() { d.applyAppearance(); d.serversDialogView() }, 390, 844)
			defer tt.Close()
			for _, key := range []string{"server.actions", action} {
				tt.Advance(time.Second)
				r, ok := tt.Find(d.t(key))
				if !ok {
					t.Fatal(key, tt.Texts())
				}
				tt.FingerDown(r.Center())
				tt.FingerUp(r.Center())
			}
			tt.Advance(time.Second)
			if action == "delete" && len(d.preferences.RemoteServers) != 0 || action != "delete" && d.serverForm.EditingID != "studio" {
				t.Fatal(tt.Texts())
			}
		})
	}
}

// TestServerTouchDialogDismiss 验证从侧栏和设置进入管理服务器，下拉关闭后不切服也不激活消息输入。
func TestServerTouchDialogDismiss(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name, start string
		settings    bool
	}{
		{"local-row", "server.local", false}, {"header", "server.manage", false}, {"settings", "server.manage", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 从未聚焦的对话页进入当前服务器的管理列表。
			d := testDesktop()
			d.mobilePlatform = new(true)
			openIdleConversation(d, "")
			d.preferences.RemoteServers = []remoteServer{{ID: "dev", Name: "dev", URL: "wss://dev.test"}, {ID: "play0", Name: "play0", URL: "wss://play0.test"}}
			delete(d.serverConnections, localServerID)
			d.profileID = "dev"
			d.preferences.ActiveServer = "dev"
			d.serverConnections["dev"] = d.serverConnection
			tt := ui.NewTester(d.view, 390, 844)
			defer tt.Close()
			tt.SetInsets(40, 0, 24, 0)
			if active, _ := tt.TextInputActive(); active {
				t.Fatal("打开侧栏前已激活编辑器")
			}
			tapTouchControl(t, tt, d.t("toggle.sidebar"))
			server := d.t("server.switch.menu") + "  dev  " + d.t("connected")
			if tc.settings {
				tapTouchControl(t, tt, d.t("settings"))
				tapTouchControl(t, tt, d.getSettingsPageTitle("general"))
				tapTouchControl(t, tt, d.t("server.manage"))
			} else {
				tapTouchControl(t, tt, server)
				tapTouchControl(t, tt, d.t("server.manage.ellipsis"))
			}
			// 2. 下拉覆盖点在列表行和标题上的两种手势。
			start, ok := tt.Find(d.t(tc.start))
			if !ok || !d.serversDialogOpen {
				t.Fatal("管理服务器未打开", tt.Texts())
			}
			if active, _ := tt.TextInputActive(); active {
				t.Fatal("打开管理列表时激活了编辑器")
			}
			dismissTouchDialog(t, tt, d, start.Center())
			if d.profileID != "dev" {
				t.Fatal("下拉误选服务器", d.profileID)
			}
			// 3. 侧栏保持打开；从设置返回时也没有待执行的聚焦请求。
			if tc.settings {
				tapTouchControl(t, tt, d.t("settings.back"))
				if active, _ := tt.TextInputActive(); active || d.page != "" {
					t.Fatal("返回对话时意外进入编辑", tt.Texts())
				}
			} else if _, ok := tt.AccessNamed(server); !ok {
				t.Fatal("侧栏已关闭", tt.Texts())
			}
		})
	}
}
