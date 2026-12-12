package desktop

import (
	"strconv"
	"testing"
	"time"

	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/world"
	"github.com/egoist/mygo/ui"
)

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
				first, action = archiveLabel, d.t("sidebar.order.reset")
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
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				column := ui.Column(c).Fill().AlignItems(ui.Start).Padding(8)
				if tc.bottom {
					column.Justify(ui.End)
				}
				column.Children(func() {
					trigger := ui.Button(c, triggerLabel)
					if tc.sidebar {
						d.sidebarDisplayMenu(c, trigger, archiveLabel)
					} else {
						d.serverMenuView(c, trigger)
					}
				})
			}, 520, height)
			if err := tester.Click(triggerLabel); err != nil {
				t.Fatal(err)
			}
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
			if !tester.Focused(focus) {
				t.Fatalf("opening did not focus %q", focus)
			}
			if tc.long {
				if !tc.lastFocus {
					if tail, _ := tester.Find(lastProfile); tail.H > 0 {
						t.Fatalf("last profile shown before scrolling: %+v", tail)
					}
					x, y := focusBounds.X+focusBounds.W/2, focusBounds.Y+focusBounds.H/2
					for range 12 {
						tester.Scroll(x, y, 0, 120)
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
				tester.ClickAt(tail.X+tail.W/2, tail.Y+tail.H+12)
				if tester.HasText(action) {
					t.Fatal("short menu did not shrink to its content")
				}
				return
			}

			// 4. 最后一项可以执行，真正进入管理窗口或清空手动排序。
			assertVisible(action)
			tester.Key(0, ui.KeyEnter)
			if tc.sidebar && len(d.preferences.ProjectManualOrder) != 0 || !tc.sidebar && !d.serversDialogOpen {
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
			tester := ui.NewTester(d.view, 1000, 720)
			tester.SetLocale(tc.locale)
			for _, step := range []struct {
				name, status, host, route, absent string
				event                             runtimeclient.ConnectionChanged
			}{
				{"direct", tc.connected, "studio.lan:8790", tc.direct, tc.relay, runtimeclient.ConnectionChanged{State: runtimeclient.ConnectionConnected, ServerID: "studio-runtime", WorldRoute: world.PeerRoute{URL: "http://studio.lan:8790/deploy"}}},
				{"disconnected", tc.reconnecting, "configured.example", tc.offline, tc.direct, runtimeclient.ConnectionChanged{State: runtimeclient.ConnectionReconnecting}},
				{"single relay", tc.connected, "edge.example", tc.relay, tc.direct, runtimeclient.ConnectionChanged{State: runtimeclient.ConnectionConnected, ServerID: "studio-runtime", WorldRoute: world.PeerRoute{URL: "wss://edge.example/relay", RelayEntry: "https://edge.example"}}},
				{"relay instance", tc.connected, "edge-2.example", tc.instance, tc.relay, runtimeclient.ConnectionChanged{State: runtimeclient.ConnectionConnected, ServerID: "studio-runtime", WorldRoute: world.PeerRoute{URL: "wss://edge-2.example/relay", RelayEntry: "https://edge.example"}}},
			} {
				t.Run(step.name, func(t *testing.T) {
					d.handleClientEvent(server, &step.event)
					tester.Frame()
					trigger := tc.trigger + "  Studio  " + step.status
					bounds, ok := tester.Find(trigger)
					if !ok {
						t.Fatalf("missing status button %q in %q", trigger, tester.Texts())
					}
					tester.Move(bounds.X+bounds.W/2, bounds.Y+bounds.H/2)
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
					tester.Move(host.X+host.W/2, host.Y+host.H/2)
					tester.Advance(700 * time.Millisecond)
					if !tester.HasText(step.route) || tester.HasText(step.absent) {
						t.Fatalf("server menu tooltip = %q, want %q without %q", tester.Texts(), step.route, step.absent)
					}
					tester.Move(400, 300)
					tester.Key(0, ui.KeyEscape)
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
		{"Studio", "studio.example", "studio.lan:8790", "已连接\n直连：studio.lan:8790", "Connected\nDirect: studio.lan:8790", &serverConnection{connectionState: runtimeclient.ConnectionConnected, worldRoute: world.PeerRoute{URL: "https://studio.lan:8790"}}},
		{"Build", "build.example", "edge-2.example", "已连接\n中继：edge-2.example（edge.example）", "Connected\nRelay: edge-2.example (edge.example)", &serverConnection{connectionState: runtimeclient.ConnectionConnected, worldRoute: world.PeerRoute{URL: "wss://edge-2.example", RelayEntry: "https://edge.example"}}},
		{"Retry", "retry.example", "retry.example", "已断开，正在重连\nretry.example", "Disconnected, reconnecting\nretry.example", &serverConnection{connectionState: runtimeclient.ConnectionReconnecting}},
		{"Standby", "standby.example", "standby.example", "连接中\nstandby.example", "Connecting\nstandby.example", &serverConnection{connectionState: runtimeclient.ConnectionConnecting}},
		{"Offline", "offline.example", "offline.example", "已断开\noffline.example", "Disconnected\noffline.example", &serverConnection{connectionState: runtimeclient.ConnectionReconnecting, clientStopped: true}},
		{"Hidden", "hidden.example", "hidden.example", "已隐藏\nhidden.example", "Hidden\nhidden.example", nil},
		{"Later", "later.example", "later.example", "已达到 3 台连接上限\nlater.example", "3-server connection limit reached\nlater.example", nil},
		{"Plain", "plain.example", "plain.example", "已连接\n直连：plain.example", "Connected\nDirect: plain.example", &serverConnection{connectionState: runtimeclient.ConnectionConnected}},
	}
	d.preferences.HiddenServers = []string{"Hidden"}
	tester := ui.NewTester(d.view, 1000, 720)
	for _, language := range []struct{ preference, locale, local, trigger string }{
		{"zh-CN", "zh-Hans", "本机", "切换服务器  本机  已连接"},
		{"en", "en", "Local", "Switch server  Local  Connected"},
	} {
		t.Run(language.preference, func(t *testing.T) {
			d.preferences.Language = language.preference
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
				tester.Frame()
				if err := tester.Click(language.trigger); err != nil {
					t.Fatal(err)
				}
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
					tester.Move(row.X+row.W/2, row.Y+row.H/2)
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
				tester.Move(400, 300)
				tester.Key(0, ui.KeyEscape)
			}
		})
	}
}
