package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	kit "github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/openvaala/pkg/agent"

	"github.com/VaalaCat/mygo"
	"github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/dao"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/session"
	"github.com/VaalaCat/openvaala/pkg/storage"
	"github.com/VaalaCat/openvaala/pkg/world"
	worldpeer "github.com/VaalaCat/openvaala/pkg/world/peer"
	"github.com/VaalaCat/openvaala/pkg/worldprotocol"
	"github.com/coder/websocket"
)

// TestInitialServerDraft 检查首次识别服务器保留输入，已知服务器草稿不互相迁移。
func TestInitialServerDraft(t *testing.T) {
	ui.TakeTurn(t)
	// 1. 原生输入写入未知服务器草稿后，服务身份到达仍显示原内容。
	for _, tt := range []struct {
		name, initial string
		visible       bool
	}{{"first identity", "", true}, {"different known server", "original", false}} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.serverID = tt.initial

			tester := ui.NewTester(d.view, 1280, 820)
			if err := tester.Click("消息输入"); err != nil {
				t.Fatal(err)
			}
			tester.Type("typing before connection")
			original := d.getSelectedSessionTab().composer.draft
			d.setServerIdentity(d.serverConnection, "connected")
			tester.Frame()
			text := draftText(d.getSelectedSessionTab().composer.draft.Content)
			if (text == "typing before connection") != tt.visible {
				t.Fatalf("draft=%q", text)
			}
			if tt.visible && d.getSelectedSessionTab().composer.draft != original {
				t.Fatal("draft identity changed")
			}
			if !tt.visible && d.parkedDrafts[draftKey{ServerID: tt.initial}] != original {
				t.Fatal("known server draft migrated")
			}
		})
	}
}

// TestSessionSourceFilters 检查根子 Session 的迟到事件不会写入新页面。
func TestSessionSourceFilters(t *testing.T) {
	for _, tt := range []struct {
		name         string
		conversation defs.ConversationID
		session      defs.SessionID
		want         bool
	}{{"same", "conversation", "root", true}, {"child", "conversation", "child", false}, {"other", "other", "root", false}} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.workspace.record.ID = "conversation"
			d.getSelectedSessionTab().sessionID = "root"
			if got := d.getSelectedSessionTab().isReading(tt.conversation, tt.session); got != tt.want {
				t.Fatalf("match=%v", got)
			}
		})
	}
}

type serverMenuRetryClient struct {
	runtimeclient.Client
	requests chan struct{}
}

func (c *serverMenuRetryClient) Reconnect(context.Context) error {
	c.requests <- struct{}{}
	return nil
}

// TestServerMenuConnectionFeedback 检查连接状态只出现在菜单中，按钮仍使用前台连接。
func TestServerMenuConnectionFeedback(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name    string
		state   runtimeclient.ConnectionState
		err     error
		stopped bool
	}{
		{"connected", runtimeclient.ConnectionConnected, nil, false},
		{"reconnecting", runtimeclient.ConnectionReconnecting, nil, false},
		{"disconnected with error", runtimeclient.ConnectionReconnecting, errors.New("socket closed unexpectedly"), false},
		{"stopped", runtimeclient.ConnectionConnected, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.preferences.Language = "en"
			d.preferences.RemoteServers = []remoteServer{{ID: "remote", Name: "Remote", URL: "ws://example.test"}}
			server := d.serverConnection
			server.profileID, server.connectionState, server.connectionError, server.clientStopped = "remote", tc.state, tc.err, tc.stopped
			d.serverConnections["remote"] = server
			server.ctx = t.Context()
			client := &serverMenuRetryClient{requests: make(chan struct{}, 1)}
			server.client = client
			win := &testUpdateWindow{Window: &mygo.Window{}, updates: make(chan func(), 16)}
			d.window = win
			tester := ui.NewTester(func() {
				d.applyAppearance()
				d.serverMenuPopover(kit.StatusButton(kit.IconServer, "Servers", false), ui.NewSignal(false))
			}, 480, 640)
			defer tester.Close()
			if tester.HasText(d.getConnectionMessage(server)) {
				t.Fatal("connection details shown before opening menu")
			}
			if err := tester.Click("Servers"); err != nil {
				t.Fatal(err)
			}
			tester.Advance(time.Second)
			wantActions := tc.state == runtimeclient.ConnectionReconnecting || tc.stopped
			if tester.HasText(d.t("retry")) != wantActions || tester.HasText(d.t("server.switch.local")) != wantActions || tester.HasText(d.t("connection.copyError")) != (tc.err != nil) {
				t.Fatalf("wrong connection actions: %q", tester.Texts())
			}
			if tc.err != nil {
				if !tester.HasText(tc.err.Error()) {
					t.Fatal(tester.Texts())
				}
				if err := tester.Click(d.t("connection.copyError")); err != nil {
					t.Fatal(err)
				}
				if got := tester.Clipboard(); got != tc.err.Error() {
					t.Fatalf("copied %q", got)
				}
				if err := tester.Click(d.t("retry")); err != nil {
					t.Fatal(err)
				}
				d.tasks.Wait()
				win.dispatch()
				if len(client.requests) != 1 {
					t.Fatal("retry did not reach foreground connection")
				}
			}
		})
	}
}

// TestDisconnectedHeaderServerButton 检查无底栏时才在顶栏补入异常状态按钮。
func TestDisconnectedHeaderServerButton(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name, style string
		touch, want bool
	}{
		{"floating", "floating", false, true}, {"workbench", "workbench", false, false}, {"sharp", "sharp", false, false}, {"touch", "floating", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.preferences.Style, d.preferences.Language = tc.style, "en"
			d.mobilePlatform = &tc.touch
			openIdleConversation(d, "")
			d.workspace.record.Title = "Reading now"
			serversOpen := ui.NewSignal(false)
			width := float32(1000)
			if tc.touch {
				width = 390
			}
			view := ui.NewTester(func() {
				d.applyAppearance()
				if tc.touch {
					tabs, settings := ui.NewSignal(false), ui.NewSignal(false)
					ui.DynamicOn(func() bool { d.connectionChanged.Get(); return d.serverConnection.isDisconnected() }, func(bool) { d.touchWorkspaceHeader(conversationLocationHeader{}, tabs, settings, serversOpen) })
				} else {
					kit.TitleBar(func() {
						d.titleBarView(nil, func() conversationLocationHeader { return d.getConversationLocationHeader(d.workspace) })
					})
				}
			}, width, 800)
			defer view.Close()
			label := d.t("server.switch.menu")
			for _, state := range []runtimeclient.ConnectionState{runtimeclient.ConnectionConnected, runtimeclient.ConnectionReconnecting, runtimeclient.ConnectionConnected} {
				d.connectionState = state
				d.connectionChanged.Notify()
				view.Frame()
				if view.HasText(label) != (tc.want && state == runtimeclient.ConnectionReconnecting) || view.HasText(d.getConnectionMessage(d.serverConnection)) {
					t.Fatalf("wrong header for %v: %q", state, view.Texts())
				}
				if !tc.touch && tc.want && state == runtimeclient.ConnectionReconnecting {
					if err := view.Click(label); err != nil {
						t.Fatal(err)
					}
					view.Advance(time.Second)
					if !view.HasText(d.t("retry")) {
						t.Fatal("server menu did not open")
					}
				}
				if state == runtimeclient.ConnectionConnected {
					view.Advance(time.Second)
					if view.HasText(d.t("retry")) || view.HasText(d.t("server.manage.ellipsis")) {
						t.Fatal("stale server menu after connection recovered")
					}
				}
				if tc.touch && state == runtimeclient.ConnectionReconnecting {
					if err := view.Click(label); err != nil {
						t.Fatal(err)
					}
					if !serversOpen.Peek() {
						t.Fatal("touch status did not open server menu")
					}
				}
			}
		})
	}
}

// TestServerListLoadErrorsStayInline 检查 Agent 和 Executor 后台请求失败后不弹 Toast。
func TestServerListLoadErrorsStayInline(t *testing.T) {
	for _, list := range []string{"agents", "executors"} {
		t.Run(list, func(t *testing.T) {
			d := testDesktop()
			err := errors.New("list request failed")
			server := d.serverConnection
			if list == "agents" {
				result := make(chan serverListResult[[]runtime.AgentInfo], 1)
				result <- serverListResult[[]runtime.AgentInfo]{err: err}
				server.agentsRequested, server.agentsRead = true, result
			} else {
				result := make(chan serverListResult[[]conversation.ExecutorDetails], 1)
				result <- serverListResult[[]conversation.ExecutorDetails]{err: err}
				server.executorsRequested, server.executorsRead = true, result
			}
			d.receiveServerLists(server)
			if !errors.Is(server.agentsError, err) && !errors.Is(server.executorsError, err) || len(d.pendingToasts) != 0 {
				t.Fatalf("load error not kept inline: %+v", d.pendingToasts)
			}
		})
	}
}

// TestWorldConnectionNoticeRecovery 用两个不可达的 relay 打开对话，恢复其中一条后等待首屏自动显示。
func TestWorldConnectionNoticeRecovery(t *testing.T) {
	ui.TakeTurn(t)
	for _, crossServer := range []bool{false, true} {
		t.Run(fmt.Sprintf("cross server=%t", crossServer), func(t *testing.T) {
			// 1. 启动两条 relay 线路，第一条恢复后接入真实 World 通道握手和 RPC 客户端。
			identity, err := worldpeer.LoadOrCreateIdentity(filepath.Join(t.TempDir(), "world", "identity.json"))
			if err != nil {
				t.Fatal(err)
			}
			var online atomic.Bool
			var restored atomic.Bool
			var summariesRequested atomic.Int32
			sockets := make(chan *websocket.Conn, 4)
			conv := defs.Conversation{ID: "summary", Title: "总结一下", RootSessionID: "root", UpdatedAt: time.Now().UnixMilli()}
			root := defs.Session{ID: conv.RootSessionID, ConversationID: conv.ID, AgentName: "default"}
			entry := dao.ConversationListEntry{Conversation: conv, RootSession: root}
			const history = "连接恢复后自动显示历史"
			startRelay := func(recoverable bool) *httptest.Server {
				return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if !strings.HasSuffix(r.URL.Path, "/relay/dial") {
						http.NotFound(w, r)
						return
					}
					if !recoverable || !online.Load() {
						// HTTP 升级失败属于底层的线路失败。
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					}
					socket, err := websocket.Accept(w, r, nil)
					if err != nil {
						return
					}
					ctx := r.Context()
					defer socket.CloseNow()
					accepted, err := worldpeer.AcceptSecureChannel(ctx, &testRelayFrameTransport{socket}, identity)
					if err != nil {
						return
					}
					channel := accepted.Channel
					if _, err := channel.ReadMessage(ctx); err != nil || channel.WriteMessage(ctx, []byte(`{"ok":true}`)) != nil {
						return
					}
					sockets <- socket
					for {
						data, err := channel.ReadMessage(ctx)
						if err != nil {
							return
						}
						var request runtimeprotocol.JSONRPCRequest
						if json.Unmarshal(data, &request) != nil {
							return
						}
						var result any = runtimeprotocol.EmptyResult{}
						switch request.Method {
						case "initialize":
							result = runtimeprotocol.InitializeResult{ProtocolVersion: runtimeprotocol.ProtocolVersion, ServerID: "dev"}
						case "conversation/open":
							summariesRequested.Add(1)
							result = runtimeprotocol.ConversationResult{Conversation: conv}
						case "conversation/subscribe":
							task := "核对来源"
							if restored.Load() {
								task = "复核结果"
							}
							child := defs.Session{ID: "verify", ConversationID: conv.ID, ParentSessionID: root.ID, AgentName: "default", TaskName: task}
							result = runtimeprotocol.SubscribeConversationResult{Title: conv.Title, Sessions: []runtime.SessionRuntimeInfo{{Session: root, State: "idle"}, {Session: child, State: "idle"}}}
						case "conversation/list":
							result = runtimeprotocol.ListConversationsResult{Conversations: []dao.ConversationListEntry{entry}}
						case "session/subscribe":
							result = runtimeprotocol.SubscribeSessionResult{LastSavedOrdinal: 1}
						case "session/items/list":
							item := &defs.Item{ID: "saved", Kind: defs.ItemMessage, Message: &defs.Message{From: &defs.Address{Kind: defs.IdentityUser}, Content: replaceDraftText(nil, history)}}
							result = runtimeprotocol.ListItemsResult{Items: []runtimeprotocol.LoggedItem{{Ordinal: 1, Item: item}}}
						}
						response, err := json.Marshal(runtimeprotocol.JSONRPCMessage{ID: request.ID, Result: result})
						if err != nil || channel.WriteMessage(ctx, response) != nil {
							return
						}
					}
				}))
			}
			relayA, relayB := startRelay(true), startRelay(false)
			defer relayA.Close()
			defer relayB.Close()
			link, err := worldpeer.FormatRemoteAccessURL(relayA.URL, worldpeer.RemoteAccessTarget{Name: "dev", PublicKey: identity.SignPublic, Entries: worldprotocol.PeerEntries{Relays: []string{relayA.URL, relayB.URL}}})
			if err != nil {
				t.Fatal(err)
			}

			// 2. 从侧栏选择远端对话，驱动窗口直到显示唯一的连接卡片。
			d := testDesktop()
			d.preferencesPath = filepath.Join(t.TempDir(), "preferences.json")
			ctx, cancel := context.WithCancel(t.Context())
			d.ctx, d.foregroundCtx = ctx, ctx
			window := &testUpdateWindow{&mygo.Window{}, make(chan func(), 256)}
			d.window = window
			defer func() { cancel(); d.tasks.Wait() }()
			d.preferences.RemoteServers = []remoteServer{{ID: "dev", Name: "dev", URL: link}}
			d.preferences.SidebarView = "time"
			remote := &serverConnection{profileID: "dev", url: link, connectionState: runtimeclient.ConnectionConnecting,
				timePage: &sidebarConversationPage{loaded: true, entries: []dao.ConversationListEntry{entry}}}
			d.serverConnections["dev"] = remote
			if !crossServer {
				d.preferences.ActiveServer = "dev"
				d.serverConnection, d.workspace.server = remote, remote
			}
			d.startServerConnection(remote, nil)
			d.openSidebarConversation(remote, conv)
			tester := ui.NewTester(d.view, 1280, 820)
			waitFor := func(text string) {
				t.Helper()
				deadline := time.Now().Add(8 * time.Second)
				for time.Now().Before(deadline) {
					window.dispatch()
					tester.Frame()
					if tester.HasText(text) || strings.Contains(strings.Join(tester.Texts(), "\n"), text) {
						return
					}
					time.Sleep(20 * time.Millisecond)
				}
				t.Fatalf("%q not visible: %q", text, tester.Texts())
			}
			capture := func(name string) {
				t.Helper()
				if input, ok := tester.Find("消息输入"); !ok || input.Y < 600 {
					t.Fatalf("%s: composer not at bottom: %+v", name, input)
				}
				if dir := os.Getenv("OPENVAALA_DESKTOP_TEST_CAPTURE"); dir != "" && !crossServer {
					file, err := os.Create(filepath.Join(dir, "openvaala-conn-error-"+name+".png"))
					if err != nil {
						t.Fatal(err)
					}
					defer file.Close()
					if err := png.Encode(file, tester.Image()); err != nil {
						t.Fatal(err)
					}
				}
			}
			waitDisconnected := func() {
				deadline := time.Now().Add(8 * time.Second)
				for time.Now().Before(deadline) {
					window.dispatch()
					tester.Frame()
					if remote.connectionError != nil {
						return
					}
					time.Sleep(20 * time.Millisecond)
				}
				t.Fatal("remote connection did not report an error")
			}
			waitDisconnected()
			text := strings.Join(tester.Texts(), "\n")
			if strings.Contains(text, "无法连接「dev」") || strings.Contains(text, " via ") || strings.Contains(text, "切回本机") {
				t.Fatalf("connection details leaked outside server menu: %q", text)
			}
			// 3. 恢复线路，不按重试，检查同一对话的历史及错误卡片已经消失。
			online.Store(true)
			waitFor(history)
			if tester.HasText("无法连接「dev」") || summariesRequested.Load() != 1 {
				t.Fatalf("recovery did not open just the selected conversation: %q", tester.Texts())
			}
			waitFor("核对来源")
			// 4. 再切断已经打开的连接，缓存首屏和 Agent 树仍可阅读。
			online.Store(false)
			select {
			case socket := <-sockets:
				_ = socket.CloseNow()
			default:
				t.Fatal("relay did not register a connected socket")
			}
			waitDisconnected()
			if !tester.HasText(history) || !tester.HasText("核对来源") {
				t.Fatalf("offline page lost history or Agent tree: %q", tester.Texts())
			}
			capture("offline-after-open")
			// 5. 再连上时 Agent 树从新订阅更新，已有历史仍在。
			restored.Store(true)
			online.Store(true)
			waitFor("复核结果")
			if tester.HasText("核对来源") || tester.HasText("无法连接「dev」") || !tester.HasText(history) {
				t.Fatalf("recovered page did not update its Agent tree: %q", tester.Texts())
			}
			capture("restored")
		})
	}
}

// testRelayFrameTransport 把测试 relay 的二进制 WebSocket 消息交给 World 握手。
type testRelayFrameTransport struct{ socket *websocket.Conn }

func (t *testRelayFrameTransport) WriteFrame(ctx context.Context, frame []byte) error {
	return t.socket.Write(ctx, websocket.MessageBinary, frame)
}

func (t *testRelayFrameTransport) ReadFrame(ctx context.Context) ([]byte, error) {
	_, frame, err := t.socket.Read(ctx)
	return frame, err
}

func (t *testRelayFrameTransport) Close() error { return t.socket.CloseNow() }

// TestConnectionStatusBar 检查状态栏只显示服务器名字，按钮的无障碍名称保留连接状态。
func TestConnectionStatusBar(t *testing.T) {
	ui.TakeTurn(t)
	const raw = "dial tcp: connection refused"
	for _, tt := range []struct {
		name       string
		prepare    func(d *Desktop)
		wantStatus string
	}{
		{"connected", func(d *Desktop) {}, "已连接"},
		{"reconnecting", func(d *Desktop) { d.connectionState = runtimeclient.ConnectionReconnecting }, "正在重连…"},
		{"failed", func(d *Desktop) {
			d.connectionState, d.connectionError = runtimeclient.ConnectionConnecting, errors.New(raw)
		}, "连接失败"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.localServer = remoteServer{ID: localServerID, Name: "Workstation", URL: "ws://localhost:8790"}
			tt.prepare(d)
			tester := ui.NewTester(d.view, 1280, 820)
			tester.SetLocale("zh-Hans")
			// 状态栏的文字从侧栏开关排到调试按钮，后面可能接着悬浮提示。
			texts := tester.Texts()
			start, end := slices.Index(texts, "切换侧栏"), slices.Index(texts, "调试")
			if start < 0 || end < start {
				t.Fatalf("status bar not found: %q", texts)
			}
			bar := texts[start : end+1]
			if !slices.Contains(bar, "切换服务器  Workstation  "+tt.wantStatus) || !slices.Contains(bar, "Workstation") || slices.Contains(bar, "localhost:8790") || slices.Contains(bar, "重试") || slices.ContainsFunc(bar, func(s string) bool { return strings.Contains(s, raw) }) {
				t.Fatalf("status bar texts %q, want server name with accessible status %q", bar, tt.wantStatus)
			}
		})
	}
}

// TestDesktopSwitchServer 检查切服取消旧连接、清空旧会话数据、保留按 serverID 隔离的草稿，并在远端失败横幅提供「切回本机」。
func TestDesktopSwitchServer(t *testing.T) {
	ui.TakeTurn(t)
	// 1. 准备带远端档案和本机草稿的桌面状态。
	d := testDesktop()
	d.preferencesPath = filepath.Join(t.TempDir(), "preferences.json")
	d.preferences.RemoteServers = []remoteServer{{
		ID:    "remote-1",
		Name:  "公司开发机",
		URL:   "ws://10.0.0.5:8790/api/v1/openvaala",
		Token: "tok",
	}}
	connCtx, connCancel := context.WithCancel(context.Background())
	d.serverConnection.ctx = connCtx
	d.serverConnection.cancel = connCancel
	t.Cleanup(connCancel)
	d.conversations = []dao.ConversationListEntry{{Conversation: defs.Conversation{ID: "c1", Title: "旧会话"}}}
	d.getSelectedSessionTab().composer.draft = &conversationDraft{
		Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: "本机未发送草稿"}}},
	}

	// 2. 切到远端：旧连接仍服务侧栏，归档页清空，草稿保留。
	d.switchServer("remote-1")
	if connCtx.Err() != nil {
		t.Fatalf("previous client context canceled: %v", connCtx.Err())
	}
	if len(d.conversations) != 0 {
		t.Fatalf("conversations not cleared: %+v", d.conversations)
	}
	if got := draftText(d.parkedDrafts[draftKey{ServerID: "fixture"}].Content); got != "本机未发送草稿" {
		t.Fatalf("local draft lost: %q", got)
	}
	if d.preferences.ActiveServer != "remote-1" {
		t.Fatalf("ActiveServer = %q, want remote-1", d.preferences.ActiveServer)
	}

	// 3. 远端失败后从服务器菜单切回本机。
	d.connectionError = errors.New("dial tcp: connection refused")
	tester := ui.NewTester(d.view, 1280, 820)
	tester.SetLocale("zh-Hans")
	if tester.HasText("无法连接「公司开发机」") {
		t.Fatalf("connection reason shown outside the server menu: %q", tester.Texts())
	}
	if err := tester.Click(d.t("server.switch.menu") + "  公司开发机  " + d.t("connection.failed")); err != nil {
		t.Fatal(err)
	}
	tester.Advance(time.Second)
	if !tester.HasText("无法连接「公司开发机」") {
		t.Fatalf("missing menu error: %q", tester.Texts())
	}
	if !tester.HasText("切回本机") {
		t.Fatalf("missing switch-to-local button in %q", tester.Texts())
	}
	if err := tester.Click("切回本机"); err != nil {
		t.Fatalf("click switch-to-local: %v", err)
	}
	if d.preferences.ActiveServer != localServerID {
		t.Fatalf("ActiveServer after switch back = %q, want %q", d.preferences.ActiveServer, localServerID)
	}
}

// TestSwitchServerWithAgentDraft 检查切服先确认是否放弃未保存的 Agent 配置。
func TestSwitchServerWithAgentDraft(t *testing.T) {
	for _, dirty := range []bool{false, true} {
		t.Run(fmt.Sprintf("dirty=%t", dirty), func(t *testing.T) {
			d := testDesktop()
			d.preferencesPath = filepath.Join(t.TempDir(), "preferences.json")
			d.preferences.RemoteServers = []remoteServer{{ID: "remote-1", URL: "ws://127.0.0.1:1/api/v1/openvaala"}}
			d.setAgentDraft(defs.AgentConfig{Name: "worker"}, "worker")
			if dirty {
				d.agentDraft.definition.Description = "unsaved"
			}
			d.switchServer("remote-1")
			if dirty {
				if !d.confirmOpen || d.confirm.Kind != "switch-server" || d.agentDraft == nil || d.preferences.ActiveServer == "remote-1" {
					t.Fatal("switch discarded the Agent draft before confirmation")
				}
				d.submitConfirmation()
			}
			if d.preferences.ActiveServer != "remote-1" || d.agentDraft != nil {
				t.Fatal("switch did not clear the previous server's Agent draft")
			}
		})
	}
}

// TestServersDialogPasteAndSave 检查「管理服务器」弹窗粘贴 openvaala web 链接时自动拆出 URL 与 Token，并可保存。
func TestServersDialogPasteAndSave(t *testing.T) {
	d := testDesktop()
	d.preferencesPath = filepath.Join(t.TempDir(), "preferences.json")
	d.openServersDialog()
	d.openServerForm(nil)
	d.serverForm.Name = "云端 GPU"
	d.serverForm.URL = "https://gpu.vaala.dev/web/v1/#token=paste-secret"
	d.handleServerAddressChanged()
	if d.serverForm.URL != "wss://gpu.vaala.dev/api/v1/openvaala" || d.serverForm.Token != "paste-secret" {
		t.Fatalf("form after paste = %+v", d.serverForm)
	}
	d.saveServerForm(false)
	if len(d.preferences.RemoteServers) != 1 || d.preferences.RemoteServers[0].Name != "云端 GPU" || d.preferences.RemoteServers[0].Token != "paste-secret" {
		t.Fatalf("saved servers = %+v", d.preferences.RemoteServers)
	}
}

// historyPageClient 记录桌面阅读器自己发出的分页请求。
type historyPageClient struct {
	runtimeclient.Client
	requests []runtimeclient.ListItemsRequest
	opened   chan runtimeclient.OpenConversationRequest
	inputs   []runtimeclient.SubmitInputRequest
}

func (c *historyPageClient) ListItems(_ context.Context, request *runtimeclient.ListItemsRequest) (runtimeclient.ListItemsResult, error) {
	c.requests = append(c.requests, *request)
	return runtimeclient.ListItemsResult{}, nil
}

func (c *historyPageClient) OpenConversationSession(_ context.Context, request *runtimeclient.OpenConversationRequest) (defs.Conversation, error) {
	c.opened <- *request
	return defs.Conversation{ID: request.ConversationID, RootSessionID: "s1"}, nil
}

func (c *historyPageClient) SubmitInput(_ context.Context, request *runtimeclient.SubmitInputRequest) (defs.ItemID, error) {
	c.inputs = append(c.inputs, *request)
	return "queued", nil
}

// TestExternalClientRestore 验证外部库更换时重新读桌面倒序页，以及等待、失败时的聊天视图。
func TestExternalClientRestore(t *testing.T) {
	ui.TakeTurn(t)
	for _, action := range []string{"cold_open", "ready_same_tail", "restoring_then_ready", "restoring_then_failure", "native_incremental"} {
		t.Run(action, func(t *testing.T) {
			d := testDesktop()
			client := &historyPageClient{}
			d.client = client
			d.getSelectedSessionTab().readingCtx = t.Context()
			d.window = &mygo.Window{}
			d.workspace.record = defs.Conversation{ID: "c1", RootSessionID: "s1"}
			d.getSelectedSessionTab().sessionID = "s1"
			if action == "cold_open" {
				d.workspace = newDesktopConversation(readingTarget{server: d.serverConnection}, defs.Conversation{})
				d.ctx, d.cancel = context.WithCancel(t.Context())
				client.opened = make(chan runtimeclient.OpenConversationRequest, 1)
				d.openConversation("c1", "s1")
				request := <-client.opened
				d.cancel()
				d.tasks.Wait()
				if !request.SkipHistory || len(client.requests) != 0 {
					t.Fatalf("open=%v premature pages=%v", request, client.requests)
				}
				return
			}
			snapshot := runtimeclient.SessionSynced{ConversationID: "c1", SessionID: "s1", External: action != "native_incremental", LastSavedOrdinal: 53}
			if snapshot.External {
				snapshot.HistoryAction = runtimeclient.HistoryReplace
			}
			d.handleClientEvent(d.serverConnection, &snapshot)
			d.tasks.Wait()
			want := runtimeclient.ListItemsRequest{ConversationID: "c1", SessionID: "s1", Order: storage.DirectionDesc, Limit: 50}
			if !slices.Equal(client.requests, []runtimeclient.ListItemsRequest{want}) {
				t.Fatalf("first ready requests=%v", client.requests)
			}
			client.requests = nil
			oldTarget := d.getSelectedSessionTab().getReadingTarget()
			d.handleHistoryPage(d.getSelectedSessionTab(), oldTarget, runtimeclient.ListItemsResult{
				Items:      []runtimeprotocol.LoggedItem{{Ordinal: 53, Item: &defs.Item{ID: "old-tail"}}, {Ordinal: 3, Item: &defs.Item{ID: "outside"}}},
				NextCursor: 3,
			}, nil)
			if strings.HasPrefix(action, "restoring") {
				waiting := runtimeclient.SessionSynced{ConversationID: "c1", SessionID: "s1", External: true, Restoring: true, HistoryAction: runtimeclient.HistoryWait}
				d.handleClientEvent(d.serverConnection, &waiting)
				d.loadHistory(d.getSelectedSessionTab())
				d.tasks.Wait()
				if d.getSelectedSessionTab().readingReady || d.getSelectedSessionTab().itemCursor != 3 || len(client.requests) != 0 {
					t.Fatalf("restoring ready=%v cursor=%d requests=%v", d.getSelectedSessionTab().readingReady, d.getSelectedSessionTab().itemCursor, client.requests)
				}
				render := func() string {
					tester := ui.NewTester(d.conversationView, 800, 600)
					tester.SetLocale("zh-Hans")
					return strings.Join(tester.Texts(), " ")
				}
				if view := render(); !strings.Contains(view, "正在从外部 Agent 恢复历史") {
					t.Fatalf("restoring view=%s", view)
				}
				// 恢复中的会话仍可接收输入，历史读取独立等待 Ready。
				key := draftKey{d.serverID, d.workspace.record.ID}
				d.getSelectedSessionTab().composer.draft = &conversationDraft{Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: "during restoration"}}}}
				d.submitDraft(d.getSelectedSessionTab(), key, session.SessionInputModeNormal)
				d.tasks.Wait()
				if len(client.inputs) != 1 || client.inputs[0].ConversationID != "c1" {
					t.Fatalf("restoring submissions=%v", client.inputs)
				}
				if action == "restoring_then_failure" {
					d.handleClientEvent(d.serverConnection, &runtimeclient.ConversationSyncFailed{ConversationID: "c1", Err: errors.New("peer refused history")})
					d.loadHistory(d.getSelectedSessionTab())
					if view := render(); !strings.Contains(view, "peer refused history") || strings.Contains(view, "正在从外部") || d.getSelectedSessionTab().readingReady || d.getSelectedSessionTab().historyLoading || len(client.requests) != 0 {
						t.Fatalf("failed view=%s requests=%v", view, client.requests)
					}
					return
				}
			}
			d.handleClientEvent(d.serverConnection, &snapshot)
			d.tasks.Wait()
			if !snapshot.External {
				if len(client.requests) != 0 || len(d.getSelectedSessionTab().items) != 2 || d.getSelectedSessionTab().itemCursor != 3 {
					t.Fatalf("native requests=%v items=%v", client.requests, d.getSelectedSessionTab().items)
				}
				return
			}
			if !slices.Equal(client.requests, []runtimeclient.ListItemsRequest{want}) || len(d.getSelectedSessionTab().items) != 0 || d.getSelectedSessionTab().itemCursor != 0 {
				t.Fatalf("requests=%v items=%v cursor=%d", client.requests, d.getSelectedSessionTab().items, d.getSelectedSessionTab().itemCursor)
			}
			// 窗口主线程先收到新实时条目，再收到当前页和上一代的分页回调。
			d.getSelectedSessionTab().mergeSavedItems([]runtimeprotocol.LoggedItem{{Ordinal: 54, Item: &defs.Item{ID: "live"}}}, true)
			page := runtimeclient.ListItemsResult{Items: []runtimeprotocol.LoggedItem{{Ordinal: 53, Item: &defs.Item{ID: "new-tail"}}}, NextCursor: 53}
			d.handleHistoryPage(d.getSelectedSessionTab(), d.getSelectedSessionTab().getReadingTarget(), page, nil)
			d.handleHistoryPage(d.getSelectedSessionTab(), oldTarget, runtimeclient.ListItemsResult{}, errors.New("late response"))
			if len(d.getSelectedSessionTab().items) != 2 || d.getSelectedSessionTab().items[0].Item.ID != "new-tail" || d.getSelectedSessionTab().items[1].Item.ID != "live" || d.getSelectedSessionTab().itemCursor != 53 || d.getSelectedSessionTab().historyError != nil {
				t.Fatalf("page=%v cursor=%d err=%v", d.getSelectedSessionTab().items, d.getSelectedSessionTab().itemCursor, d.getSelectedSessionTab().historyError)
			}
		})
	}
}

// TestExternalInitialRestoreFailure 验证首次打开失败时保留所选会话和服务端原文，迟到的历史页不能覆盖原因。
func TestExternalInitialRestoreFailure(t *testing.T) {
	ui.TakeTurn(t)
	for _, method := range []string{"conversation/open", "session/subscribe"} {
		t.Run(method, func(t *testing.T) {
			d := testDesktop()
			d.workspace.record = defs.Conversation{ID: "c7", RootSessionID: "s7"}
			d.getSelectedSessionTab().sessionID = "s7"
			d.getSelectedSessionTab().readingRequest = 1
			d.getSelectedSessionTab().historyLoading = true
			cause := "external session cannot be restored: executor archive not found"
			err := fmt.Errorf("%s: %w", method, &runtimeclient.ResponseError{Code: runtimeprotocol.ErrorCodeRuntime, Message: cause})
			d.handleReadingFailed(d.getSelectedSessionTab().getReadingTarget(), err)
			tester := ui.NewTester(d.conversationView, 1000, 600)
			d.handleHistoryPage(d.getSelectedSessionTab(), d.getSelectedSessionTab().getReadingTarget(), runtimeclient.ListItemsResult{}, nil)
			tester.Advance(time.Minute)
			text := strings.Join(tester.Texts(), " ")
			if d.getSelectedSessionTab().workspace.record.ID != "c7" || d.getSelectedSessionTab().readingReady || d.getSelectedSessionTab().historyLoading || !strings.Contains(text, cause) {
				t.Fatalf("target=%+v view=%s", d.getSelectedSessionTab().getReadingTarget(), text)
			}
		})
	}
}

// TestSidebarConnectionPool 核对右侧优先、复用、取消与容量提示。
func TestSidebarConnectionPool(t *testing.T) {
	for _, tc := range []struct {
		name, switchID, hideID string
		want                   []string
		released               string
	}{
		{"same pool on switching", "B", "", []string{"local", "B", "C"}, ""},
		{"fourth takes last slot", "D", "", []string{"local", "B", "D"}, "C"},
		{"hide foreground keeps it", "B", "B", []string{"local", "B", "C"}, ""},
		{"hide background fills spare", "B", "C", []string{"local", "B", "D"}, "C"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			for _, id := range []string{"B", "C", "D"} {
				d.preferences.RemoteServers = append(d.preferences.RemoteServers, remoteServer{ID: id, Name: id, URL: "ws://127.0.0.1:8/api/v1/openvaala"})
			}
			d.updateServerConnections()
			if len(d.serverConnections) != 3 || d.serverConnections["D"] != nil {
				t.Fatalf("initial=%v", d.serverConnections)
			}
			if got := d.getSidebarServerStatus(d.preferences.RemoteServers[2]); got != "已达到 3 台连接上限" {
				t.Fatalf("D status=%q", got)
			}
			oldB, oldC := d.serverConnections["B"], d.serverConnections["C"]
			oldC.ctx, oldC.cancel = context.WithCancel(t.Context())
			defer oldC.cancel()
			d.forceSwitchServer(tc.switchID)
			if tc.hideID != "" {
				d.preferences.HiddenServers = []string{tc.hideID}
				d.updateServerConnections()
			}
			if len(d.serverConnections) != len(tc.want) {
				t.Fatalf("pool=%v", d.serverConnections)
			}
			for _, id := range tc.want {
				if d.serverConnections[id] == nil {
					t.Fatalf("missing %q", id)
				}
			}
			if d.serverConnections["B"] != oldB || tc.switchID == "B" && d.serverConnection != oldB {
				t.Fatal("B was redialed")
			}
			if (oldC.ctx.Err() != nil) != (tc.released == "C") {
				t.Fatalf("C context=%v", oldC.ctx.Err())
			}
		})
	}
}

// TestSidebarBackgroundConnection 连接后台服时只读取项目和运行订阅。
func TestSidebarBackgroundConnection(t *testing.T) {
	for _, state := range []runtimeclient.ConnectionState{runtimeclient.ConnectionConnected, runtimeclient.ConnectionReconnecting} {
		t.Run(string(state), func(t *testing.T) {
			d := testDesktop()
			d.window = &mygo.Window{}
			client := &sidebarBackgroundClient{}
			background := &serverConnection{profileID: "b", ctx: t.Context(), client: client}
			d.serverConnections["b"] = background
			d.handleClientEvent(background, &runtimeclient.ConnectionChanged{State: state, ServerID: "runtime-b"})
			d.tasks.Wait()
			want := 1
			if state != runtimeclient.ConnectionConnected {
				want = 0
			}
			if client.projects != want || client.subscribes != want || d.profileID != "local" {
				t.Fatalf("projects=%d subscriptions=%d foreground=%q", client.projects, client.subscribes, d.profileID)
			}
		})
	}
}

type sidebarBackgroundClient struct {
	runtimeclient.Client
	projects, subscribes int
}

func (c *sidebarBackgroundClient) ListProjects(context.Context, string) ([]runtimeprotocol.Project, error) {
	c.projects++
	return nil, nil
}
func (c *sidebarBackgroundClient) SubscribeRunningConversations(context.Context) error {
	c.subscribes++
	return nil
}

// TestSidebarReadingAfterServerRoundTrip 检查同一服务器再选中时不接受上次阅读的错误。
func TestSidebarReadingAfterServerRoundTrip(t *testing.T) {
	d := testDesktop()
	d.preferences.RemoteServers = []remoteServer{{ID: "b", URL: "ws://127.0.0.1:8/api/v1/openvaala"}}
	d.openConversation("same", "root")
	old := d.getSelectedReadingTarget()
	d.forceSwitchServer("b")
	d.forceSwitchServer("local")
	d.openConversation("same", "root")
	d.handleReadingFailed(old, context.DeadlineExceeded)
	if d.opening == nil || d.opening.openError != nil {
		t.Fatalf("stale error=%+v", d.opening)
	}
}

// TestForegroundReleaseOnSwitch 验证清理读订阅不阻塞复用连接和关闭窗口。
func TestForegroundReleaseOnSwitch(t *testing.T) {
	for _, tc := range []struct {
		name                                      string
		stallReading, stallTerminals, closeWindow bool
	}{
		{"no World subscription to remove", false, false, false},
		{"unanswered terminal unsubscribe then reopen", false, true, false},
		{"unanswered reading close still unsubscribes terminals", true, false, false},
		{"close while unsubscribe is pending", false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.ctx, d.cancel = context.WithCancel(t.Context())
			defer d.cancel()
			old := d.serverConnection
			old.ctx, old.cancel = context.WithCancel(d.ctx)
			defer old.cancel()
			client := &sidebarReleaseClient{opened: make(chan runtimeclient.OpenConversationRequest, 1), stallReading: tc.stallReading, stallTerminals: tc.stallTerminals, releaseStarted: make(chan struct{})}
			old.client = client
			d.preferences.RemoteServers = []remoteServer{{ID: "b", URL: "ws://127.0.0.1:8/api/v1/openvaala"}}
			d.forceSwitchServer("b")
			release := old.foregroundRelease
			d.window = &mygo.Window{}
			select {
			case <-client.releaseStarted:
			case <-time.After(3 * time.Second):
				t.Fatal("terminal cleanup did not start")
			}
			if !tc.closeWindow {
				d.openSidebarConversation(old, defs.Conversation{ID: "conversation", RootSessionID: "root"})
				select {
				case <-release:
				case <-time.After(3 * time.Second):
					t.Fatal("cleanup blocked return to connected server")
				}
				// 处理上面完成通知所对应的窗口回调；无头 Tester 不运行系统事件循环。
				d.handleForegroundReleased(old, d.foregroundRequest, release)
				select {
				case opened := <-client.opened:
					if opened.ConversationID != "conversation" || opened.SessionID != "root" {
						t.Fatalf("opened=%+v", opened)
					}
				case <-time.After(time.Second):
					t.Fatal("reading did not resume")
				}
				if old.ctx.Err() != nil || d.opening == nil || d.opening.tab.workspace.server != old || d.serverConnection == old {
					t.Fatal("connection was not reused")
				}
			}
			// 与关窗时一致：取消桌面上下文并等任务退出。
			d.cancel()
			tasksDone := make(chan struct{})
			go func() { d.tasks.Wait(); close(tasksDone) }()
			select {
			case <-tasksDone:
			case <-time.After(time.Second):
				t.Fatal("desktop left pending cleanup tasks after closing")
			}
			if !client.readingClosed || client.worldUnsubscribed {
				t.Fatalf("cleanup reading=%t world=%t", client.readingClosed, client.worldUnsubscribed)
			}
			if tc.stallReading && !errors.Is(client.readingErr, context.DeadlineExceeded) {
				t.Fatalf("reading close = %v, want deadline exceeded", client.readingErr)
			}
			if !tc.stallTerminals && client.terminalsErr != nil {
				t.Fatalf("terminal unsubscribe did not complete: %v", client.terminalsErr)
			}
		})
	}
}

type sidebarReleaseClient struct {
	runtimeclient.Client
	opened                           chan runtimeclient.OpenConversationRequest
	stallReading, stallTerminals     bool
	releaseStarted                   chan struct{}
	readingClosed, worldUnsubscribed bool
	readingErr, terminalsErr         error
}

func (c *sidebarReleaseClient) CloseConversation(ctx context.Context) error {
	c.readingClosed = true
	if c.stallReading {
		<-ctx.Done()
	}
	c.readingErr = ctx.Err()
	return c.readingErr
}
func (c *sidebarReleaseClient) UnsubscribeTerminals(ctx context.Context) error {
	close(c.releaseStarted)
	if c.stallTerminals {
		<-ctx.Done()
	}
	c.terminalsErr = ctx.Err()
	return c.terminalsErr
}
func (c *sidebarReleaseClient) UnsubscribeWorld(ctx context.Context) error {
	c.worldUnsubscribed = true
	<-ctx.Done()
	return ctx.Err()
}
func (c *sidebarReleaseClient) OpenConversationSession(_ context.Context, req *runtimeclient.OpenConversationRequest) (defs.Conversation, error) {
	c.opened <- *req
	return defs.Conversation{}, nil
}
func (*sidebarReleaseClient) GetWorldStatus(context.Context) (world.NodeStatus, error) {
	return world.NodeStatus{}, nil
}
func (*sidebarReleaseClient) ListConversations(context.Context, *runtimeclient.ListConversationsRequest) (runtimeclient.ListConversationsResult, error) {
	return runtimeclient.ListConversationsResult{}, nil
}
func (*sidebarReleaseClient) ListExecutors(context.Context) ([]conversation.ExecutorDetails, error) {
	return nil, nil
}
func (*sidebarReleaseClient) ListAgents(context.Context) ([]runtime.AgentInfo, error) {
	return nil, nil
}
func (*sidebarReleaseClient) SubscribeTerminals(context.Context) error { return nil }

// TestCrossServerReading 在目标未就绪、失败或被同 ID 的另一台服务器取代时保留已显示的工作台。
func TestCrossServerReading(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name            string
		fail, supersede bool
	}{{name: "commit"}, {name: "failed then retry", fail: true}, {name: "another server with same IDs", supersede: true}} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 两个远端都含同名 Session，原服务器有自己的阅读内容。
			d := testDesktop()
			d.preferencesPath = filepath.Join(t.TempDir(), "preferences.json")
			d.localServer.Name = "First"
			old := d.serverConnection
			openIdleConversation(d, "")
			d.workspace.record.Title = "Original"
			d.preferences.RemoteServers = []remoteServer{{ID: "B", URL: "ws://b", Name: "B"}, {ID: "C", URL: "ws://c", Name: "C"}}
			d.updateServerConnections()
			server := d.serverConnections["B"]
			conv := defs.Conversation{ID: "same", RootSessionID: "root", Title: "Second"}
			d.openSidebarConversation(server, conv)
			tester := ui.NewTester(d.view, 1000, 700)
			if d.serverConnection != old || !tester.HasText("Original") || !tester.HasText(d.t("server.switch.menu")+"  First  "+d.t("connected")) {
				t.Fatal("opening changed displayed workbench")
			}
			// 2. 失败保留原服务器，重试仍去原目标；后选中的档案不接收前一台返回的同名记录。
			stale := d.getSelectedReadingTarget()
			if tc.fail {
				server.connectionState = runtimeclient.ConnectionConnected
				d.handleReadingFailed(stale, runtime.ErrConversationNotFound)
				tester.Frame()
				if !tester.HasText("Second") || tester.HasText("Original") || !tester.HasText(d.t("server.switch.menu")+"  First  "+d.t("connected")) || d.serverConnection != old {
					t.Fatal(tester.Texts())
				}
				if err := tester.Click(d.t("retry")); err != nil {
					t.Fatal(err)
				}
			}
			if tc.supersede {
				server = d.serverConnections["C"]
				conv.Title = "Third"
				d.openSidebarConversation(server, conv)
				d.handleReadingFailed(stale, errors.New("stale open"))
			}
			if d.opening == nil || d.opening.tab.workspace.server != server {
				t.Fatal("wrong selected server")
			}
			finishTestNavigation(t, d)
			tester.Frame()
			trigger := d.t("server.switch.menu") + "  " + server.profileID + "  " + d.t("connected")
			if err := tester.Click(trigger); err != nil {
				t.Fatal(err)
			}
			tester.Frame()
			if !tester.Focused(server.profileID) {
				t.Fatalf("menu did not focus current server %q: %s", server.profileID, tester.Texts())
			}
			if d.serverConnection != server || d.workspace.record.Title != conv.Title || d.preferences.ActiveServer != server.profileID {
				t.Fatalf("committed %s: %+v", d.profileID, d.workspace.record)
			}
		})
	}
}

// catalogClient 为不同服务器返回可区分的目录与对话，并分别记录四项读取次数。
type catalogClient struct {
	sidebarReleaseClient
	name  string
	calls [4]int
	err   error
}

func (c *catalogClient) ListAgents(context.Context) ([]runtime.AgentInfo, error) {
	c.calls[0]++
	return []runtime.AgentInfo{{Name: c.name, Icon: "claude"}}, c.err
}
func (c *catalogClient) ListExecutors(context.Context) ([]conversation.ExecutorDetails, error) {
	c.calls[1]++
	return []conversation.ExecutorDetails{{ID: c.name}}, c.err
}
func (c *catalogClient) ListConversations(_ context.Context, r *runtimeclient.ListConversationsRequest) (runtimeclient.ListConversationsResult, error) {
	i := 2
	if r.Archived {
		i = 3
	}
	c.calls[i]++
	return runtimeclient.ListConversationsResult{Conversations: []dao.ConversationListEntry{{Conversation: defs.Conversation{ID: defs.ConversationID(c.name)}}}}, c.err
}
func (c *catalogClient) UnsubscribeTerminals(context.Context) error { return nil }

// TestServerListsAcrossSwitches 检查切回已有服务器时直接显示四类列表，刷新失败时仍显示原来的记录。
func TestServerListsAcrossSwitches(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprintf("refresh_failure=%t", fail), func(t *testing.T) {
			d := testDesktop()
			d.window = &mygo.Window{}
			d.archived = true
			openIdleConversation(d, "")
			a, b := d.serverConnection, &serverConnection{profileID: "b", connectionState: runtimeclient.ConnectionConnected}
			d.serverConnections["b"] = b
			aa, bb := &catalogClient{name: "first"}, &catalogClient{name: "second"}
			a.client, b.client = aa, bb
			load := func(s *serverConnection) {
				d.activateForegroundServer(s)
				d.loadAgents(s)
				d.loadExecutors(s)
				d.loadRecentConversations(s)
				d.loadArchivedConversations(true)
			}
			check := func(want string) {
				t.Helper()
				if len(d.agents) != 1 || d.agents[0].Name != want || len(d.executors) != 1 || d.executors[0].ID != want || len(d.recentConversations) != 1 || string(d.recentConversations[0].ID) != want || len(d.conversations) != 1 || string(d.conversations[0].Conversation.ID) != want {
					t.Fatalf("%s: agents=%v executors=%v recent=%v archived=%v", want, d.agents, d.executors, d.recentConversations, d.conversations)
				}
			}
			d.installForegroundServer(a)
			a.foregroundRelease = nil
			load(a)
			d.tasks.Wait()
			d.receiveServerLists(a)
			check("first")
			d.installForegroundServer(b)
			load(b)
			d.tasks.Wait()
			d.receiveServerLists(b)
			check("second")
			d.installForegroundServer(a)
			check("first")
			a.foregroundRelease = nil
			load(a)
			d.tasks.Wait()
			if aa.calls != [4]int{1, 1, 1, 1} || bb.calls != aa.calls {
				t.Fatalf("repeat RPCs: A=%v B=%v", aa.calls, bb.calls)
			}
			if fail {
				aa.err = errors.New("server unavailable")
				aa.name = "unusable"
				a.agentsRequested, a.executorsRequested, a.recentRequested, a.archivedRequested = false, false, false, false
				load(a)
				check("first")
				d.tasks.Wait()
				d.receiveServerLists(a)
				check("first")
				if a.agentsError != aa.err || a.executorsError != aa.err || a.conversationError != aa.err {
					t.Fatal("refresh failure not reported")
				}
			}
		})
	}
}

// TestSessionTabReading 检查交错的推送、迟到的历史页和恢复错误都只修改发起标签。
func TestSessionTabReading(t *testing.T) {
	for _, selected := range []defs.SessionID{"root", "review"} {
		t.Run(string(selected), func(t *testing.T) {
			// 1. 根页先有输入草稿，打开子页后在两页之间来回选择。
			d := testDesktop()
			openIdleConversation(d, "")
			root := d.getSelectedSessionTab()
			root.composer.draft = &conversationDraft{Content: replaceDraftText(nil, "keep root draft")}
			d.openSessionTab(d.workspace, d.workspace.layout, "review")
			review := d.getSelectedSessionTab()
			review.readingReady = true
			d.openSessionTab(d.workspace, d.workspace.layout, selected)
			// 2. 两个会话使用相同的 CallID；在另一页选中期间，各自的内容仍按会话合并。
			for _, tab := range []*sessionTab{review, root} {
				target := tab.getReadingTarget()
				d.handleClientEvent(d.serverConnection, &runtimeclient.ToolProgress{ConversationID: target.ConversationID, SessionID: target.SessionID, Progress: agent.AgentToolProgress{CallID: "call", Content: json.RawMessage(strconv.Quote(string(target.SessionID)))}})

			}
			d.handleClientEvent(d.serverConnection, &runtimeclient.ConversationSyncFailed{ConversationID: "conversation", SessionID: "review", Err: errors.New("child unavailable")})
			if root.toolProgress["call"].Peek() != "root" || review.toolProgress["call"].Peek() != "review" || !root.readingReady || root.historyError != nil || review.historyError == nil {
				t.Fatalf("错页：根 %v %v，子 %v %v", root.items, root.toolProgress, review.items, review.toolProgress)
			}
			// 3. 再次打开主标签直接选中，草稿可发送，子页从未创建输入草稿。
			d.openSessionTab(d.workspace, d.workspace.layout, "root")
			if d.getSelectedSessionTab() != root || len(d.workspace.layout.tabs) != 2 || review.composer != nil || draftText(root.composer.draft.Content) != "keep root draft" {
				t.Fatal("选择标签改变了阅读目标或草稿")
			}
			client := &historyPageClient{}
			d.client = client
			d.window = &mygo.Window{}
			d.submitDraft(root, draftKey{d.serverID, "conversation"}, session.SessionInputModeNormal)
			d.tasks.Wait()
			if len(client.inputs) != 1 || client.inputs[0].ConversationID != "conversation" || draftText(client.inputs[0].Content) != "keep root draft" {
				t.Fatalf("发送的草稿不属于根标签：%v", client.inputs)
			}
		})
	}
}

// TestReadingHandoff 验证同服打开期间，旧页不能重订阅，回到当前对话保留已有标签。
func TestReadingHandoff(t *testing.T) {
	for _, action := range []string{"open from previous page", "retry previous page", "select current conversation", "leave for blank page"} {
		t.Run(action, func(t *testing.T) {
			d := testDesktop()
			openIdleConversation(d, "")
			root := d.getSelectedSessionTab()

			server := d.serverConnection
			server.foregroundEvents.Store(42)
			d.openSessionTab(d.workspace, d.workspace.layout, "review")
			review := d.getSelectedSessionTab()
			client := &sidebarReleaseClient{opened: make(chan runtimeclient.OpenConversationRequest, 2)}
			d.client = client
			d.window = &mygo.Window{}
			server.ctx = t.Context()
			switch action {
			case "open from previous page", "retry previous page":
				d.openSidebarConversation(server, defs.Conversation{ID: "another", RootSessionID: "other"})
				if action == "retry previous page" {
					d.subscribeSessionTab(review)
				} else {
					d.openConversation("conversation", "new-agent")
				}
				d.tasks.Wait()
				if len(client.opened) != 1 || (<-client.opened).ConversationID != "another" || d.getSelectedSessionTab() != review {
					t.Fatal("旧页替换了正在准备的订阅")
				}
			case "select current conversation":
				d.openSidebarConversation(server, d.workspace.record)
				if d.opening != nil || d.getSelectedSessionTab() != root || len(d.workspace.layout.tabs) != 2 {
					t.Fatal("重复选择侧栏丢失已有标签")
				}
			case "leave for blank page":
				// 现有主标签已经完成首次订阅。
				opened := make(chan struct{})
				close(opened)
				root.openDone = opened
				term := addTerminalTab(d, "terminal", terminalRunning)
				t.Cleanup(d.closeTerminalStates)
				d.newAgent = ""
				d.openConversation("", "")
				d.tasks.Wait()
				d.handleServerEvent(server, server.foregroundEvents.Load(), &runtimeclient.TerminalOutput{TerminalID: "terminal", Data: []byte("hello"), NextCursor: 5})
				if !client.readingClosed || term.receivedCursor != 5 {
					t.Fatal("新建页没有只关闭对话订阅")
				}
			}
			d.tasks.Wait()
		})
	}
}

// delayedTabClient 在测试点击另一个标签后才返回分页或静态详情。
type delayedTabClient struct {
	runtimeclient.Client
	started chan defs.SessionID
	release chan struct{}
}

func (c *delayedTabClient) ListItems(ctx context.Context, req *runtimeclient.ListItemsRequest) (runtimeclient.ListItemsResult, error) {
	c.started <- req.SessionID
	<-c.release
	return runtimeclient.ListItemsResult{Items: []runtimeprotocol.LoggedItem{{Ordinal: 1, Item: &defs.Item{ID: "old", Kind: defs.ItemMessage, Message: &defs.Message{Content: replaceDraftText(nil, "Earlier root message")}}}}}, nil
}
func (c *delayedTabClient) GetSessionDetails(_ context.Context, _ defs.ConversationID, id defs.SessionID) (conversation.SessionDetails, error) {
	c.started <- id
	<-c.release
	return conversation.SessionDetails{Session: defs.Session{ID: id, AgentName: "Root configuration"}}, nil
}

// TestSessionTabDelayedReply 通过界面发起查询，在子标签已选中时返回，再检查两页实际绘制的内容。
func TestSessionTabDelayedReply(t *testing.T) {
	ui.TakeTurn(t)
	for _, query := range []string{"history", "details"} {
		t.Run(query, func(t *testing.T) {
			d := testDesktop()
			d.preferences.Language = "en"
			openIdleConversation(d, "")
			root := d.getSelectedSessionTab()
			root.readingCtx = t.Context()
			d.openSessionTab(d.workspace, d.workspace.layout, "review")
			review := d.getSelectedSessionTab()
			review.readingReady = true
			review.historyLoading = false
			review.items = []viewItem{{Ordinal: 1, Item: &defs.Item{ID: "child", Kind: defs.ItemMessage, Message: &defs.Message{Content: replaceDraftText(nil, "Child message")}}}}
			d.openSessionTab(d.workspace, d.workspace.layout, "root")
			client := &delayedTabClient{started: make(chan defs.SessionID, 2), release: make(chan struct{})}
			d.client = client
			win := &testUpdateWindow{&mygo.Window{}, make(chan func(), 8)}
			d.window = win
			root.historyError = errors.New("paging failed")
			root.contextUsage = &runtime.SessionContextUsage{}
			review.contextUsage = &runtime.SessionContextUsage{}
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Row().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
					ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Height(style.Fill)).Children(func() { d.conversationView() })
					if query == "details" {
						ui.Column().Style(style.Width(380), style.Height(style.Fill)).Children(func() { ui.DynamicOn(d.getDockSession, d.contextPanel) })
					}
				})
			}, 1100, 600)
			click := func(label string) {
				t.Helper()
				if err := tester.Click(label); err != nil {
					t.Fatalf("%s: %v %v", label, err, tester.Texts())
				}
			}
			want := "Earlier root message"
			if query == "history" {
				click(d.t("retry"))
			} else {
				want = "Root configuration"
				click(d.t("session.configuration"))
			}
			select {
			case id := <-client.started:
				if id != "root" {
					t.Fatal(id)
				}
			case <-time.After(time.Second):
				t.Fatalf("%s 未发起查询：%s", query, tester.Texts())
			}
			click("review")
			close(client.release)
			d.tasks.Wait()
			win.dispatch()
			if root.historyLoading || root.sessionDetailsLoading {
				t.Fatal("根标签在后台收到回复后仍在加载")
			}
			tester.Frame()
			if tester.HasText(want) || !tester.HasText("Child message") {
				t.Fatalf("子页：%s", tester.Texts())
			}
			click(d.t("root.session"))
			tester.Frame()
			tester.Advance(time.Second)
			if !tester.HasText(want) || tester.HasText("Child message") {
				t.Fatalf("根页 open=%t details=%+v：%s", root.contextPage == contextSessionPage, root.sessionDetails, tester.Texts())
			}
		})
	}
}

// workspaceReadingClient 提供可区分的首屏并记录实际打开和关闭顺序。
type workspaceReadingClient struct {
	catalogClient
	operations    chan string
	history       string
	terminalCalls chan string
}

func (c *workspaceReadingClient) OpenConversationSession(_ context.Context, req *runtimeclient.OpenConversationRequest) (defs.Conversation, error) {
	c.operations <- "open:" + string(req.ConversationID) + ":" + string(req.SessionID)
	return defs.Conversation{}, nil
}
func (c *workspaceReadingClient) CloseConversation(context.Context) error {
	c.operations <- "close"
	return nil
}
func (c *workspaceReadingClient) ListItems(_ context.Context, req *runtimeclient.ListItemsRequest) (runtimeclient.ListItemsResult, error) {
	if req.Cursor != 0 {
		return runtimeclient.ListItemsResult{}, nil
	}
	item := &defs.Item{ID: defs.ItemID(req.SessionID + "-saved"), Kind: defs.ItemMessage, Message: &defs.Message{Content: replaceDraftText(nil, c.history+" "+string(req.SessionID))}}
	return runtimeclient.ListItemsResult{Items: []runtimeprotocol.LoggedItem{{Ordinal: 1, Item: item}}}, nil
}
func (*workspaceReadingClient) ListModels(context.Context, *runtime.ListModelsRequest) (runtime.ModelList, error) {
	return runtime.ModelList{}, nil
}
func (c *workspaceReadingClient) SubmitInput(_ context.Context, req *runtimeclient.SubmitInputRequest) (defs.ItemID, error) {
	c.operations <- "send:" + string(req.ConversationID) + ":" + draftText(req.Content)
	return "sent", nil
}

func (c *workspaceReadingClient) SubscribeTerminals(context.Context) error {
	if c.terminalCalls != nil {
		c.terminalCalls <- "subscribe"
	}
	return nil
}

func (c *workspaceReadingClient) AttachTerminal(_ context.Context, id string, cursor uint64) (*runtimeprotocol.TerminalAttachResult, error) {
	c.terminalCalls <- fmt.Sprintf("attach:%s:%d", id, cursor)
	return &runtimeprotocol.TerminalAttachResult{Rows: 30, Cols: 100}, nil
}

// TestConversationWorkspaceHandoff 验证切换释放原订阅，返回时完整地重新同步原标签对象。
func TestConversationWorkspaceHandoff(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name                                        string
		cross, failExternal, replaceRoot, supersede bool
	}{
		{name: "same server"},
		{name: "cross server", cross: true},
		{name: "external child fails", failExternal: true},
		{name: "external root history replaced", replaceRoot: true},
		{name: "cached cross-server opening superseded", cross: true, supersede: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			d.ctx = ctx
			defer func() { cancel(); d.tasks.Wait() }()
			window := &testUpdateWindow{&mygo.Window{}, make(chan func(), 32)}
			d.window = window
			serverA := d.serverConnection
			clientA := &workspaceReadingClient{operations: make(chan string, 16), history: "before departure"}
			serverA.client, serverA.ctx = clientA, ctx
			serverB, clientB := serverA, clientA
			if tc.cross {
				d.preferences.RemoteServers = []remoteServer{{ID: "B", URL: "ws://b"}}
				clientA.terminalCalls = make(chan string, 8)
				clientB = &workspaceReadingClient{operations: make(chan string, 16), history: "server B"}
				serverB = &serverConnection{profileID: "B", serverID: "id-B", url: "ws://b", ctx: ctx, client: clientB, connectionState: runtimeclient.ConnectionConnected}
				d.serverConnections["B"] = serverB
			}
			convA := defs.Conversation{ID: "A", RootSessionID: "root-A", Title: "Conversation A"}
			convB := defs.Conversation{ID: "B", RootSessionID: "root-B", Title: "Conversation B"}
			settle := func() {
				d.tasks.Wait()
				window.dispatch()
				d.tasks.Wait()
				window.dispatch()
			}
			opened := func(client *workspaceReadingClient, want string) {
				t.Helper()
				select {
				case got := <-client.operations:
					if got != want {
						t.Fatalf("操作 %s，预期 %s", got, want)
					}
				case <-time.After(time.Second):
					t.Fatalf("没有执行 %s", want)
				}
			}
			syncRoot := func(server *serverConnection, conv defs.Conversation) {
				t.Helper()
				seq := server.foregroundEvents.Load()
				snapshot := &runtimeclient.SessionSynced{ConversationID: conv.ID, SessionID: conv.RootSessionID}
				info := runtime.SessionRuntimeInfo{Session: defs.Session{ID: conv.RootSessionID, ConversationID: conv.ID}}
				if tc.replaceRoot && conv.ID == convA.ID {
					info.Session.External = &defs.ExternalSession{AgentType: defs.AgentTypeACP}
					snapshot.External = true
					snapshot.HistoryAction = runtimeclient.HistoryReplace
				}
				d.handleServerEvent(server, seq, &runtimeclient.ConversationSynced{ConversationID: conv.ID, Conversation: conv, OpenRequest: seq, SessionInfos: []runtime.SessionRuntimeInfo{info}})
				d.handleServerEvent(server, seq, snapshot)
				if tc.replaceRoot && conv.ID == convA.ID && d.workspace.record.ID == convA.ID {
					test := ui.NewTester(func() {
						d.applyAppearance()
						ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() { d.itemsView(d.workspace.getRootSessionTab(), nil) })
					}, 800, 600)
					defer test.Close()
					if !test.HasText("before departure root-A") {
						t.Fatalf("HistoryReplace cleared the visible cache before the page arrived: %v", test.Texts())
					}
				}
				settle()
			}
			assertTerminal := func(terminal *terminalTab) {
				t.Helper()
				var calls []string
				for len(clientA.terminalCalls) != 0 {
					calls = append(calls, <-clientA.terminalCalls)
				}
				slices.Sort(calls)
				if !slices.Equal(calls, []string{"attach:terminal-A:24", "subscribe"}) || terminal.phase != terminalRunning {
					t.Fatalf("terminal subscriptions not restored: %v, phase=%v", calls, terminal.phase)
				}
			}
			d.beginConversationReading(serverA, convA.ID, convA.RootSessionID, convA)
			opened(clientA, "open:A:root-A")
			syncRoot(serverA, convA)
			workspaceA := d.workspace
			root := workspaceA.getRootSessionTab()
			root.composer.draft = &conversationDraft{Content: replaceDraftText(nil, "keep draft")}
			d.openSessionTab(workspaceA, workspaceA.layout, "hidden")
			hidden := workspaceA.lastSessionTab
			opened(clientA, "open:A:hidden")
			d.handleServerEvent(serverA, serverA.foregroundEvents.Load(), &runtimeclient.SessionSynced{ConversationID: "A", SessionID: "hidden"})
			d.tasks.Wait()
			window.dispatch()
			if len(hidden.items) != 1 || draftText(hidden.items[0].Item.Message.Content) != "before departure hidden" {
				t.Fatal("initial native child session did not load")
			}
			hidden.items = append([]viewItem{{Ordinal: 1, Item: &defs.Item{ID: "older-page"}}}, hidden.items...)
			hidden.itemCursor = 50
			var terminal *terminalTab
			if tc.cross {
				terminal = newTerminalTab(workspaceA, "local", "/work")
				terminal.terminalID, terminal.phase, terminal.receivedCursor = "terminal-A", terminalRunning, 24
				workspaceA.layout.tabs = append(workspaceA.layout.tabs, terminal)
				defer terminal.state.Close()
			}
			d.openSessionTab(workspaceA, workspaceA.layout, "external")
			external := workspaceA.lastSessionTab
			opened(clientA, "open:A:external")
			workspaceA.splitTab(external, workspaceA.layout, workspaceA.layout, kit.SplitRow)
			workspaceA.selectTab(workspaceA.layout.first, 0)
			originalCtx, oldSequence := hidden.readingCtx, serverA.foregroundEvents.Load()
			d.beginConversationReading(serverB, convB.ID, convB.RootSessionID, convB)
			if !tc.cross {
				opened(clientA, "close")
			}
			opened(clientB, "open:B:root-B")
			syncRoot(serverB, convB)
			if tc.cross {
				opened(clientA, "close")
			}
			if originalCtx.Err() == nil || d.workspace.record.ID != "B" {
				t.Fatal("旧阅读没有停止，或新工作区未提交")
			}
			put := func(server *serverConnection, seq uint64, conv defs.Conversation, text string) {
				d.handleServerEvent(server, seq, &runtimeclient.ItemsSaved{ConversationID: conv.ID, SessionID: conv.RootSessionID, Items: []runtimeprotocol.LoggedItem{{Ordinal: 2, Item: &defs.Item{ID: "live", Kind: defs.ItemMessage, Message: &defs.Message{Content: replaceDraftText(nil, text)}}}}})
			}
			put(serverA, oldSequence, convA, "stale A event")
			put(serverB, serverB.foregroundEvents.Load(), convB, "live B event")
			if len(root.items) != 1 || d.workspace.getRootSessionTab().items[1].Item.ID != "live" {
				t.Fatal("窗口事件串到了旧工作区")
			}
			clientA.history = "written while away"
			d.beginConversationReading(serverA, convA.ID, convA.RootSessionID, convA)
			if d.workspace != workspaceA || len(root.items) != 1 || draftText(root.items[0].Item.Message.Content) != "before departure root-A" || len(hidden.items) != 2 || d.getVisibleConversationOpening() != nil {
				t.Fatal("cached conversation did not become visible before resync")
			}
			if !tc.cross {
				opened(clientB, "close")
			}
			opened(clientA, "open:A:root-A")
			if tc.supersede {
				// 缓存页还没收到快照，用户已在同一台服务器选择了另一个对话。
				next := defs.Conversation{ID: "A2", RootSessionID: "root-A2", Title: "Conversation A2"}
				d.beginConversationReading(serverA, next.ID, next.RootSessionID, next)
				opened(clientA, "close")
				opened(clientA, "open:A2:root-A2")
				settle()
				// 等新的同服退订回执触发终端请求，并把挂接结果交给窗口。
				d.tasks.Wait()
				window.dispatch()
				assertTerminal(terminal)
				syncRoot(serverA, next)
				if d.workspace.record.ID != next.ID {
					t.Fatal("replacement conversation did not open")
				}
				return
			}
			syncRoot(serverA, convA)
			if tc.cross {
				opened(clientB, "close")
				assertTerminal(terminal)
			}
			var reopened []string
			for range 2 {
				select {
				case req := <-clientA.operations:
					reopened = append(reopened, req)
				case <-time.After(time.Second):
					t.Fatal("未恢复全部子会话")
				}
			}
			slices.Sort(reopened)
			if !slices.Equal(reopened, []string{"open:A:external", "open:A:hidden"}) {
				t.Fatal(reopened)
			}
			if d.workspace != workspaceA || workspaceA.getRootSessionTab() != root || workspaceA.getSessionTab("A", "hidden") != hidden || workspaceA.layout.second.getSelectedTab() != external || draftText(root.composer.draft.Content) != "keep draft" || draftText(root.items[0].Item.Message.Content) != "written while away root-A" {
				t.Fatal("切回没有保留对象/草稿，或未重新取首屏")
			}
			seq := serverA.foregroundEvents.Load()
			d.handleServerEvent(serverA, seq, &runtimeclient.SessionSynced{ConversationID: "A", SessionID: "hidden"})
			d.tasks.Wait()
			window.dispatch()
			if len(hidden.items) != 1 || draftText(hidden.items[0].Item.Message.Content) != "written while away hidden" {
				t.Fatal("未选中的标签未读取新历史")
			}
			if tc.failExternal {
				d.handleServerEvent(serverA, seq, &runtimeclient.ConversationSyncFailed{ConversationID: "A", SessionID: "external", Err: runtimeclient.ErrExternalSessionRestore})
				d.submitDraft(root, draftKey{serverA.serverID, "A"}, session.SessionInputModeNormal)
				d.tasks.Wait()
				opened(clientA, "send:A:keep draft")
				if external.historyError == nil || !root.readingReady || root.historyError != nil || len(root.items) == 0 {
					t.Fatal("子标签失败影响根会话")
				}
			}
		})
	}
}

// TestSessionSyncPaging 检查重订阅期间不再请求旧页，且过期回执无法混入新库。
func TestSessionSyncPaging(t *testing.T) {
	for _, replace := range []bool{false, true} {
		t.Run(fmt.Sprint(replace), func(t *testing.T) {
			d := testDesktop()
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			client := &historyPageClient{}
			d.client = client
			d.window = &mygo.Window{}
			tab.readingCtx = t.Context()
			tab.itemCursor = 8
			tab.items = []viewItem{{Ordinal: 8, Item: &defs.Item{ID: "old"}}}
			target := tab.getReadingTarget()
			d.handleClientEvent(d.serverConnection, &runtimeclient.SessionSyncing{ConversationID: "conversation", SessionID: "root"})
			d.loadHistory(tab)
			d.tasks.Wait()
			if len(client.requests) != 0 || len(tab.items) != 1 {
				t.Fatal(client.requests, tab.items)
			}
			snap := &runtimeclient.SessionSynced{ConversationID: "conversation", SessionID: "root"}
			if replace {
				snap.HistoryAction = runtimeclient.HistoryReplace
				snap.Items = []runtimeprotocol.LoggedItem{{Ordinal: 1, Item: &defs.Item{ID: "new"}}}
			}
			d.handleClientEvent(d.serverConnection, snap)
			d.tasks.Wait()
			if replace {
				d.handleHistoryPage(tab, target, runtimeclient.ListItemsResult{Items: []runtimeprotocol.LoggedItem{{Ordinal: 2, Item: &defs.Item{ID: "late"}}}}, nil)
				if len(tab.items) != 1 || tab.items[0].Item.ID != "new" || tab.itemCursor != 0 {
					t.Fatal(tab.items)
				}
			} else if len(tab.items) != 1 || tab.itemCursor != 8 {
				t.Fatal(tab.items)
			}
		})
	}
}

// TestSessionSyncTrailingReasoning 检查重连后已结束但未保存的空思考不遮住最终回复。
func TestSessionSyncTrailingReasoning(t *testing.T) {
	ui.TakeTurn(t)
	for _, touch := range []bool{false, true} {
		for _, tc := range []struct {
			name       string
			status     defs.ReasoningStatus
			showAnswer bool
		}{
			{"completed", defs.ReasoningCompleted, true},
			{"interrupted", defs.ReasoningInterrupted, true},
			{"still streaming", "", false},
		} {
			t.Run(fmt.Sprintf("touch=%t/%s", touch, tc.name), func(t *testing.T) {
				d := testDesktop()
				d.mobilePlatform = &touch
				d.preferences.ProcessAggregation.Reasoning = true
				d.preferences.ProcessAggregation.ProgressReplies = true
				openIdleConversation(d, "turn")
				tab := d.getSelectedSessionTab()
				tab.readingReady = true
				tester := ui.NewTester(func() { d.applyAppearance(); d.itemsView(tab, nil) }, 390, 460)
				defer tester.Close()
				d.handleClientEvent(d.serverConnection, &runtimeclient.SessionSyncing{ConversationID: "conversation", SessionID: "root"})
				d.handleClientEvent(d.serverConnection, &runtimeclient.SessionSynced{
					ConversationID: "conversation", SessionID: "root",
					StreamingItems: []runtimeprotocol.StreamingItem{
						{ItemIndex: 0, Item: &defs.Item{ID: "answer", Kind: defs.ItemMessage, TurnID: "turn", ModelCallID: "call", Message: &defs.Message{
							Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: "Final answer after reconnect"}}},
						}}},
						{ItemIndex: 1, Item: &defs.Item{ID: "reason", Kind: defs.ItemReasoning, TurnID: "turn", ModelCallID: "call", Reasoning: &defs.Reasoning{
							Status: tc.status, Encrypted: "opaque",
						}}},
					},
				})
				tester.Frame()
				if got := tester.HasText("Final answer after reconnect"); got != tc.showAnswer {
					t.Fatalf("最终回复可见=%t，期望 %t：%v", got, tc.showAnswer, tester.Texts())
				}
				if got := tester.HasText(d.t("reasoning.thinking")); got == tc.showAnswer {
					t.Fatalf("重连后思考提示可见=%t：%v", got, tester.Texts())
				}
			})
		}
	}
}

// TestRepeatedHistorySync 在替换页返回前再次同步，迟到的首个回执不能遮住新消息。
func TestRepeatedHistorySync(t *testing.T) {
	ui.TakeTurn(t)
	for _, action := range []runtimeclient.SessionHistoryAction{runtimeclient.HistoryAppend, runtimeclient.HistoryReplace} {
		t.Run(fmt.Sprint(action), func(t *testing.T) {
			d := testDesktop()
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			tab.readingCtx = t.Context()
			tab.mergeSavedItems([]runtimeprotocol.LoggedItem{fingerMessage(99)}, false)
			client := &fingerHistoryClient{}
			win := &testUpdateWindow{updates: make(chan func(), 8)}
			d.window = win
			d.client = client
			tt := ui.NewTester(func() { d.applyAppearance(); d.itemsView(tab, nil) }, 390, 420)
			defer tt.Close()
			syncPage := func(a runtimeclient.SessionHistoryAction) {
				d.handleClientEvent(d.serverConnection, &runtimeclient.SessionSynced{ConversationID: "conversation", SessionID: "root", HistoryAction: a})
				d.tasks.Wait()
			}
			syncPage(runtimeclient.HistoryReplace)
			late := <-win.updates
			d.handleClientEvent(d.serverConnection, &runtimeclient.SessionSyncing{ConversationID: "conversation", SessionID: "root"})
			syncPage(action)
			tt.Frame()
			if len(client.requests) != 2 || !tt.HasText("entry 99") {
				t.Fatal(client.requests, tt.Texts())
			}
			win.dispatch()
			d.handleClientEvent(d.serverConnection, &runtimeclient.ItemsSaved{ConversationID: "conversation", SessionID: "root", Items: []runtimeprotocol.LoggedItem{fingerMessage(11)}})
			late()
			tt.Advance(time.Second)
			if tt.HasText("entry 99") || !tt.HasText("entry 10") || !tt.HasText("entry 11") {
				t.Fatal(tt.Texts())
			}
		})
	}
}
