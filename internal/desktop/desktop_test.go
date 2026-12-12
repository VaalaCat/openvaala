package desktop

import (
	"context"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// testDesktop 准备无窗口原生视图的业务数据。
func testDesktop() *Desktop {
	// 1. 设置与真实 Run 相同的主线程容器，不启动后台任务。
	server := &serverConnection{profileID: localServerID, serverID: "fixture", connectionState: runtimeclient.ConnectionConnected, projectsLoaded: true, unreadConversations: map[defs.ConversationID]bool{}}
	return &Desktop{ctx: context.Background(), preferences: defaultPreferences(), translations: loadTranslations(), localServer: remoteServer{ID: localServerID}, serverConnection: server, serverConnections: map[string]*serverConnection{localServerID: server}, sidebarSource: "local", newAgent: "default", newExecutor: "local", parkedDrafts: map[draftKey]*conversationDraft{}, workspace: newDesktopConversation(readingTarget{server: server}, defs.Conversation{}), images: map[imageResourceKey]*imageResource{}, skillCatalogs: map[skillCatalogKey]*skillCatalog{}}
}

// TestDesktopViews 验证主要工作区在正常和窄窗口中能真实构建。
func TestDesktopViews(t *testing.T) {
	// 1. 每页用原生 Tester 绘制，检查业务文字而非源码结构。
	for _, tt := range []struct {
		name, page, want string
		width            int
	}{{"new", "", "想一起完成什么？", 1280}, {"narrow", "", "发送", 680}, {"thread", "", "原生工作台已经完成", 1280}, {"thread-dark", "", "原生工作台已经完成", 1280}, {"general", "general", "恢复默认外观", 1280}, {"provider", "providers", "Provider ID", 1280}, {"hooks", "hooks", "Hook", 1280}, {"archive", "", "没有归档的对话", 1280}} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.page = tt.page
			d.archived = tt.name == "archive"
			if tt.name == "thread" || tt.name == "thread-dark" {
				d.workspace.record = defs.Conversation{ID: "conversation", RootSessionID: "root", Title: "OpenVaala 原生工作台"}
				d.getSelectedSessionTab().sessionID = "root"
				d.getSelectedSessionTab().readingReady = true
				d.workspace.sessionInfos = []runtime.SessionRuntimeInfo{{Session: defs.Session{ID: "root", ConversationID: "conversation", AgentName: "default"}}}
				d.getSelectedSessionTab().turns["turn"] = defs.Turn{ID: "turn", Status: defs.TurnStatusCompleted}
				d.getSelectedSessionTab().items = []viewItem{
					{Ordinal: 1, Item: &defs.Item{ID: "user", Kind: defs.ItemMessage, Message: &defs.Message{From: &defs.Address{Kind: defs.IdentityUser}, Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: "检查原生桌面布局和代码显示"}}}}}},
					{Ordinal: 2, Item: &defs.Item{ID: "reasoning", TurnID: "turn", Kind: defs.ItemReasoning, Reasoning: &defs.Reasoning{Summary: []string{"检查布局与基础控件。"}}}},
					{Ordinal: 3, Item: &defs.Item{ID: "reply", TurnID: "turn", ModelCallID: "model-call", Kind: defs.ItemMessage, Message: &defs.Message{Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: "原生工作台已经完成\n\n使用连续分隔区域、共享主题与原生输入。\n\n```go\nfunc main() {\n    fmt.Println(\"OpenVaala\")\n}\n```\n\n| 组件 | 状态 |\n| --- | --- |\n| 对话工作区 | 已连接 |\n| 模型服务 | 可配置 |"}}}}}},
				}
				if tt.name == "thread-dark" {
					d.preferences.Theme = "dark"
				}
			}
			if tt.page == "providers" {
				d.providerDraft = providerToDraft(defs.ProviderConfig{ID: "sample", Protocol: "openai_chat", Models: map[string]*defs.ProviderModelConfig{"model": {}}})
				d.providerBaseline = cloneProviderDraft(d.providerDraft)
			}
			tester := ui.NewTester(d.view, tt.width, 820)
			tester.SetLocale("zh-Hans")
			if !tester.HasText(tt.want) {
				t.Fatalf("missing %q in %q", tt.want, tester.Texts())
			}
			if dir := os.Getenv("OPENVAALA_DESKTOP_TEST_CAPTURE"); dir != "" {
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
				file, err := os.Create(filepath.Join(dir, "workbench-"+tt.name+".png"))
				if err != nil {
					t.Fatal(err)
				}
				defer file.Close()
				if err := png.Encode(file, tester.Image()); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

// TestDesktopTitleBarWorkLocation 验证工作位置和系统窗口按钮的相对布局。
func TestDesktopTitleBarWorkLocation(t *testing.T) {
	for _, tt := range []struct {
		name          string
		bar           ui.TitleBar
		left, centerY float32
	}{
		{"traffic-lights", ui.TitleBar{Height: 36, Left: 68}, 80, 18},
		{"off-grid-traffic-lights", ui.TitleBar{Height: 36, Left: 69}, 84, 18},
		{"right-window-buttons", ui.TitleBar{Height: 36, Right: 120}, 12, 18},
		{"no-window-buttons", ui.TitleBar{}, 12, 18},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// 1. 打开已有对话，模拟窗口按钮占位并测量标题栏。
			d := testDesktop()
			d.workspace.record = defs.Conversation{ID: "titlebar", Title: "Title bar layout", ExecutorSettings: defs.ExecutorSettings{
				DefaultExecutorID: defs.LocalExecutorID,
				WorkspaceDirectories: map[string]string{
					defs.LocalExecutorID: "/work/openvaala-oss",
				},
			}}
			d.getSelectedSessionTab().sessionID = ""
			d.getSelectedSessionTab().readingReady = true
			tester := ui.NewTester(d.view, 900, 480)
			tester.SetTitleBar(tt.bar)
			button, ok := tester.Find(d.t("workspace"))
			if !ok || button.X != tt.left || button.H != 28 || button.Y+button.H/2 != tt.centerY {
				t.Fatalf("work location button: %+v; want x=%v, height=28, center y=%v", button, tt.left, tt.centerY)
			}
			if tester.HasText("OpenVaala") {
				t.Fatal("app name is still drawn in the workbench")
			}
			// 2. 点击标题栏按钮，打开工作位置设置。
			if err := tester.Click(d.t("workspace")); err != nil {
				t.Fatal(err)
			}
			if !d.locationOpen {
				t.Fatal("work location settings did not open")
			}
		})
	}
}

// TestDesktopChromeControls 验证两种窗口外壳中侧栏与 Dock 控件的位置和点击行为。
func TestDesktopChromeControls(t *testing.T) {
	for _, tt := range []struct{ style, palette string }{
		{"workbench", "one"}, {"sharp", "stone"}, {"floating", "one"}, {"floating", "neutral"}, {"floating", "crimson"},
	} {
		t.Run(tt.style+"/"+tt.palette, func(t *testing.T) {
			d := testDesktop()
			d.preferences.Style, d.preferences.Palette = tt.style, tt.palette
			d.preferences.Workspace.Right.Open = false
			d.workspace.record.ID = "chrome"
			d.getSelectedSessionTab().readingReady = true
			const width, height = 1100, 640
			bar := ui.TitleBar{Height: 36, Left: 69, Right: 120}
			tester := ui.NewTester(d.view, width, height)
			tester.SetLocale("zh-Hans")
			tester.SetTitleBar(bar)
			sidebarLabel := d.t("toggle.sidebar")
			sidebar, ok := tester.Find(sidebarLabel)
			if !ok {
				t.Fatalf("missing sidebar toggle %q", sidebarLabel)
			}
			dock, ok := tester.Find("RPC")
			if !ok {
				t.Fatal("missing RPC Dock toggle")
			}
			if tt.style != "floating" {
				if sidebar.Y < height-32 || dock.Y < height-32 {
					t.Fatalf("workbench-style controls not in the bottom status bar: sidebar=%+v dock=%+v", sidebar, dock)
				}
			} else {
				location, found := tester.Find(d.t("workspace"))
				if !found || sidebar.X < bar.Left || sidebar.X+sidebar.W > location.X || sidebar.Y+sidebar.H > bar.Height ||
					dock.X < width/2 || dock.X+dock.W > width-bar.Right || dock.Y+dock.H > bar.Height {
					t.Fatalf("title controls overlap or fall outside the title bar: sidebar=%+v location=%+v dock=%+v", sidebar, location, dock)
				}
			}
			before := d.preferences.Workspace.SidebarOpen
			if err := tester.Click(sidebarLabel); err != nil || d.preferences.Workspace.SidebarOpen == before {
				t.Fatalf("sidebar did not toggle: %v", err)
			}
			for _, panel := range []struct{ id, label string }{
				{panelAgent, "Agent"}, {panelContext, d.t("context")}, {panelTurns, "Turn"},
				{panelRPC, "RPC"}, {panelFiles, d.t("files.title")}, {panelDebug, d.t("debug")},
			} {
				bounds, ok := tester.Find(panel.label)
				if !ok || (tt.style != "floating" && bounds.Y < height-32) || (tt.style == "floating" && bounds.Y+bounds.H > bar.Height) {
					t.Fatalf("%q toggle in wrong bar: %+v", panel.label, bounds)
				}
				for _, open := range []bool{true, false} {
					tester.ClickAt(bounds.X+bounds.W/2, bounds.Y+bounds.H/2)
					workspace := &d.preferences.Workspace
					if workspace.IsPanelShown(&workspace.Right, panel.id) != open {
						t.Fatalf("%q Dock toggle did not set open=%v", panel.label, open)
					}
				}
			}
		})
	}
}

// TestDisconnectedActions 检查未建立 Client 的真实页面仍能编辑，不启动写请求。
func TestDisconnectedActions(t *testing.T) {
	// 1. 通过原生控件点击测试连接失败时的设置和日志入口。
	for _, name := range []string{"provider", "rpc"} {
		t.Run(name, func(t *testing.T) {
			d := testDesktop()
			d.connectionState = runtimeclient.ConnectionConnecting
			if name == "provider" {
				d.page = "providers"
				d.providerDraft = providerToDraft(defs.ProviderConfig{ID: "valid"})
				d.providerBaseline = providerToDraft(defs.ProviderConfig{})
			} else {
				d.preferences.Workspace.Right = kit.DockState{Open: true, ActivePanel: panelRPC}
			}
			tester := ui.NewTester(d.view, 1280, 820)
			if name == "provider" {
				_ = tester.Click("应用")
				if d.providerSaving {
					t.Fatal("disconnected provider submitted")
				}
			} else {
				_ = tester.Click("暂停")
				_ = tester.Click("清空")
				if d.rpcPaused {
					t.Fatal("disconnected RPC action ran")
				}
			}
		})
	}
}

// TestDesktopUnsavedChecks 检查所有会话及仅图片草稿都触发退出确认。
func TestDesktopUnsavedChecks(t *testing.T) {
	// 1. 不依赖当前选择会话判断未发送内容。
	for _, tt := range []struct {
		name    string
		content []*defs.Content
		want    bool
	}{{"empty", nil, false}, {"text", []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: "draft"}}}, true}, {"image", []*defs.Content{{Kind: defs.ContentImage, Image: &defs.ImageContent{DataURL: "data:image/png;base64,AA=="}}}, true}} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.parkedDrafts[draftKey{"other-server", "other-conversation"}] = &conversationDraft{Content: tt.content}
			if got := d.isUnsavedWorkPresent(); got != tt.want {
				t.Fatalf("unsaved=%v want=%v", got, tt.want)
			}
		})
	}
}

// testUpdateWindow 将异步窗口回执排队，由测试在 UI 线程上逐一执行。
type testUpdateWindow struct {
	*mygo.Window
	updates chan func()
}

func (w *testUpdateWindow) Update(fn func()) { w.updates <- fn }
func (w *testUpdateWindow) dispatch() {
	for {
		select {
		case fn := <-w.updates:
			fn()
		default:
			return
		}
	}
}
