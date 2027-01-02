package app

import (
	"context"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/VaalaCat/mygo"
	"github.com/VaalaCat/mygo-kit"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
)

// testDesktop 准备无窗口原生视图的业务数据。
func testDesktop() *Desktop {
	// 1. 设置与真实 Run 相同的主线程容器，不启动后台任务。
	server := &serverConnection{profileID: localServerID, serverID: "fixture", connectionState: runtimeclient.ConnectionConnected, projectsLoaded: true, unreadConversations: map[defs.ConversationID]bool{}}
	return &Desktop{ctx: context.Background(), preferences: defaultPreferences(), translations: loadTranslations(), localServer: remoteServer{ID: localServerID}, serverConnection: server, serverConnections: map[string]*serverConnection{localServerID: server}, sidebarSource: "local", newAgent: "default", newExecutor: "local", parkedDrafts: map[draftKey]*conversationDraft{}, workspace: newDesktopConversation(readingTarget{server: server}, defs.Conversation{}), images: map[imageResourceKey]*imageResource{}, skillCatalogs: map[skillCatalogKey]*skillCatalog{}}
}

// TestWebViewExitShowsNativeDraft 验证 WebView 中退出时能看见原生的确认和草稿。
func TestWebViewExitShowsNativeDraft(t *testing.T) {
	for _, tt := range []struct {
		name string
		quit func(*Desktop)
	}{
		{"window", func(d *Desktop) { d.handleWindowClose(new(mygo.CloseEvent)) }},
		{"tray", (*Desktop).quitFromThisComputerTray},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.preferences.UIMode = UIModeWebView
			d.uiMode.Set(UIModeWebView)
			d.page = "executors"
			d.executorDraft = &executorDraft{Kind: defs.ExecutorKindEnvd, ID: "test-machine", Description: "unsaved change"}
			tt.quit(d)
			if d.uiMode.Peek() != UIModeNative || !d.confirmExit.Peek() || d.page != "executors" || d.executorDraft.Description != "unsaved change" {
				t.Fatal("exit did not reveal the original editor with its confirmation and draft")
			}
		})
	}
}

// TestDesktopViews 验证主要工作区在正常和窄窗口中能真实构建。
func TestDesktopViews(t *testing.T) {
	ui.TakeTurn(t)
	// 1. 每页用原生 Tester 绘制，检查业务文字而非源码结构。
	for _, tt := range []struct {
		name, page, want string
		width            int
	}{{"new", "", "想一起完成什么？", 1280}, {"narrow", "", "发送", 680}, {"thread", "", "原生工作台已经完成", 1280}, {"thread-dark", "", "原生工作台已经完成", 1280}, {"general", "general", "恢复默认外观", 1280}, {"provider", "providers", "ID", 1280}, {"hooks", "hooks", "Hook", 1280}, {"archive", "", "没有归档的对话", 1280}} {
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
			tester := ui.NewTester(d.view, float32(tt.width), 820)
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

type pinTestWindow struct {
	testUpdateWindow
	pinned bool
}

func (w *pinTestWindow) SetAlwaysOnTop(v bool) { w.pinned = v }

// TestDesktopSmallWindow 验证两种桌面外壳在最小窗口还能读、写、拖动并置顶。
func TestDesktopSmallWindow(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		style, language string
		bar             ui.TitleBar
	}{
		{"workbench", "en", ui.TitleBar{Height: 36, Right: 120}},
		{"floating", "zh-CN", ui.TitleBar{Height: 36, Left: 68}},
	} {
		t.Run(tc.style, func(t *testing.T) {
			d := sessionFooterFixture("root")
			d.preferences.Style, d.preferences.Language = tc.style, tc.language
			d.preferences.Width, d.preferences.Height = 240, 240
			d.preferencesPath = filepath.Join(t.TempDir(), "preferences.json")
			window := &pinTestWindow{testUpdateWindow: testUpdateWindow{updates: make(chan func(), 16)}}
			client := &historyPageClient{Client: &sidebarInvalidationClient{}}
			d.window, d.windowPinSupported, d.client = window, true, client
			tab := d.getSelectedSessionTab()
			tab.items = []viewItem{{Ordinal: 1, Item: &defs.Item{ID: "reply", Kind: defs.ItemMessage, Message: &defs.Message{Content: replaceDraftText(nil, "Desktop companion check")}}}}
			tt := ui.NewTester(d.view, 240, 240)
			defer tt.Close()
			tt.SetTitleBar(tc.bar)
			tt.Advance(time.Second)
			bounds := func(label string) ui.Rect {
				t.Helper()
				r, ok := tt.Find(label)
				if !ok || r.W < 18 || r.H < 18 || r.X < 0 || r.Y < 0 || r.X+r.W > 240 || r.Y+r.H > 240 {
					t.Fatalf("%q 被裁剪：%+v", label, r)
				}
				return r
			}
			click := func(label string) {
				t.Helper()
				if err := tt.Click(label); err != nil {
					t.Fatal(err)
				}
			}
			pin := d.t("window.pin")
			actions := bounds(d.t("window.actions"))
			pinBounds := bounds(pin)
			if pinBounds.X < actions.X+actions.W || pinBounds.X+pinBounds.W > 240-tc.bar.Right {
				t.Fatalf("置顶按钮挡住其他操作：%+v", pinBounds)
			}
			left := tc.bar.Left
			if tc.style == "floating" {
				side := bounds(d.t("toggle.sidebar"))
				left = side.X + side.W
			}
			tt.ClickAt(ui.Point{X: (left + actions.X) / 2, Y: 18})
			if tt.WindowDrags() != 1 {
				t.Fatal("紧凑标题栏没有可拖动区")
			}
			for _, want := range []bool{true, false} {
				click(pin)
				button, _ := tt.AccessByRole(ui.RoleButton, pin)
				restored := testDesktop()
				restored.preferencesPath = d.preferencesPath
				if err := restored.loadPreferences(); err != nil {
					t.Fatal(err)
				}
				if window.pinned != want || button.Checked != want || restored.preferences.WindowPinned != want || restored.preferences.Width != 240 || restored.preferences.Height != 240 {
					t.Fatalf("置顶或尺寸没有同步：窗口 %v，按钮 %+v，偏好 %v %dx%d", window.pinned, button, restored.preferences.WindowPinned, restored.preferences.Width, restored.preferences.Height)
				}
			}
			bounds("Desktop companion check")
			click(d.t("toggle.sidebar"))
			tt.Advance(time.Second)
			bounds(d.t("search.conversations"))
			tt.Key(0, ui.KeyEscape)
			tt.Advance(time.Second)
			message := d.t("message")
			send := d.t("send")
			click(message)
			const draft = "Draft one\nDraft two\nDraft three\nDraft four\nDraft five\nDraft six\nDraft seven\nDraft eight"
			// Tester 直接送入多行文本，不读取系统剪贴板。
			tt.Type(draft)
			checkDraft := func(width, height float32) float32 {
				t.Helper()
				tt.Resize(width, height)
				tt.Advance(time.Second)
				tt.Key(0, ui.KeyEnd)
				field, _ := tt.Find(message)
				button, _ := tt.Find(send)
				last, _ := tt.Find("Desktop companion check")
				caret := tt.TextInputState().Caret
				if field.W == 0 || button.W == 0 || last.H < 18 || last.Y+last.H > field.Y || field.Y < 0 || button.Y+button.H > height || caret.H <= 0 || float32(caret.Y) < field.Y || float32(caret.Y+caret.H) > field.Y+field.H {
					t.Fatalf("%gx%g 下未能同时显示回复、输入光标和发送：回复 %+v，输入 %+v，光标 %+v，发送 %+v", width, height, last, field, caret, button)
				}
				return field.H
			}
			shortField := checkDraft(240, 240)
			for _, width := range []float32{479, 480, 840} {
				checkDraft(width, 240)
			}
			if tallField := checkDraft(840, 820); tallField < shortField+48 {
				t.Fatalf("拉高后输入框不再恢复正常行数：矮窗 %g，高窗 %g", shortField, tallField)
			}
			checkDraft(240, 240)
			tt.Type("!")
			click(d.t("send"))
			d.tasks.Wait()
			if len(client.inputs) != 1 || draftText(client.inputs[0].Content) != draft+"!" {
				t.Fatalf("紧凑窗口没有送出输入：%+v", client.inputs)
			}
			tt.Resize(1280, 820)
			if tt.HasText(d.t("window.actions")) || !tt.HasText(pin) {
				t.Fatal("常规窗口未恢复标题栏操作或遗漏置顶按钮")
			}
		})
	}
}

// TestDesktopTitleBarWorkLocation 验证工作位置和系统窗口按钮的相对布局。
func TestDesktopTitleBarWorkLocation(t *testing.T) {
	ui.TakeTurn(t)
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
			if !d.locationOpen.Peek() {
				t.Fatal("work location settings did not open")
			}
		})
	}
}

// TestDesktopTitleBarWorkLocationAfterSettings 检查从全局设置返回时恢复工作位置按钮。
func TestDesktopTitleBarWorkLocationAfterSettings(t *testing.T) {
	ui.TakeTurn(t)
	for _, initiallyInSettings := range []bool{false, true} {
		t.Run(fmt.Sprintf("initially in settings=%t", initiallyInSettings), func(t *testing.T) {
			d := testDesktop()
			openIdleConversation(d, "")
			if initiallyInSettings {
				d.navigate("general")
			}
			view := ui.NewTester(d.view, 900, 600)
			defer view.Close()
			if !initiallyInSettings {
				if _, ok := view.Find(d.t("workspace")); !ok {
					t.Fatal("missing workspace button before entering settings")
				}
				d.navigate("general")
				view.Frame()
			}
			if _, ok := view.Find(d.t("workspace")); ok {
				t.Fatal("workspace button shown in global settings")
			}
			d.backFromSettings()
			view.Frame()
			if err := view.Click(d.t("workspace")); err != nil || !d.locationOpen.Peek() {
				t.Fatalf("workspace button did not return: %v; %v", err, view.Texts())
			}
		})
	}
}

// TestDesktopChromeControls 验证两种窗口外壳中侧栏与 Dock 控件的位置和点击行为。
func TestDesktopChromeControls(t *testing.T) {
	ui.TakeTurn(t)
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
				if !found || sidebar.X != 84 || sidebar.X+sidebar.W > location.X || sidebar.Y+sidebar.H > bar.Height ||
					dock.X < width/2 || dock.X+dock.W > width-bar.Right || dock.Y+dock.H > bar.Height {
					t.Fatalf("title controls overlap or fall outside the title bar: sidebar=%+v location=%+v dock=%+v", sidebar, location, dock)
				}
			}
			before := d.preferences.Workspace.SidebarOpen
			if err := tester.Click(sidebarLabel); err != nil || d.preferences.Workspace.SidebarOpen == before {
				t.Fatalf("sidebar did not toggle: %v", err)
			}
			for _, panel := range []struct{ id, label string }{
				{panelAgent, "Agent"}, {panelContext, d.t("context")},
				{panelRPC, "RPC"}, {panelFiles, d.t("files.title")}, {panelDebug, d.t("debug")},
			} {
				bounds, ok := tester.Find(panel.label)
				if !ok || (tt.style != "floating" && bounds.Y < height-32) || (tt.style == "floating" && bounds.Y+bounds.H > bar.Height) {
					t.Fatalf("%q toggle in wrong bar: %+v", panel.label, bounds)
				}
				for _, open := range []bool{true, false} {
					tester.ClickAt(ui.Point{X: bounds.X + bounds.W/2, Y: bounds.Y + bounds.H/2})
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
	ui.TakeTurn(t)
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

// TestDesktopFloatingFrames 检查从已有对话进入设置和新对话时的中心圆角，以及文件面板的统一外框。
func TestDesktopFloatingFrames(t *testing.T) {
	ui.TakeTurn(t)
	for _, page := range []string{"general", "new", "files"} {
		t.Run(page, func(t *testing.T) {
			// 1. 从带标签的对话开始，切页时保持中心区的宽高不变。
			d := testDesktop()
			openIdleConversation(d, "")
			d.preferences.Style = "floating"
			d.preferences.Workspace.SidebarWidth = 264
			d.preferences.Workspace.Right.Open = page == "files"
			d.preferences.Workspace.Right.ActivePanel = panelFiles
			d.preferences.Workspace.Right.Size = 292
			tt := ui.NewTester(d.view, 1440, 900)
			defer tt.Close()
			switch page {
			case "general":
				d.navigate("general")
			case "new":
				d.startNewConversation()
			case "files":
				if !tt.HasText(d.t("files.refresh")) {
					t.Fatal(tt.Texts())
				}
			}
			tt.Advance(time.Second)
			img := tt.Image()
			theme, _ := kit.BuildTheme("floating", "one", false)
			pixel := func(x, y int, want s.Color) {
				t.Helper()
				got := img.RGBAAt(x, y)
				// 下方外角覆盖一层淡阴影，允许每个颜色通道相差一级。
				near := func(a, b uint8) bool { return max(a, b)-min(a, b) <= 1 }
				if !near(got.R, want.R) || !near(got.G, want.G) || !near(got.B, want.B) {
					t.Errorf("pixel (%d,%d)=%v want %v", x, y, got, want)
				}
			}
			// 2. 中心左缘位于侧栏和两段 8pt 间距之后；最外角透出窗底，内侧为标题栏底色。
			if page != "files" {
				pixel(280, 44, theme.Colors.Window)
				bar := theme.Colors.TabBar
				if page == "general" {
					fill := img.RGBAAt(1100, 800)
					bar = s.RGB(fill.R, fill.G, fill.B)
				}
				pixel(296, 46, bar)
				pixel(380, 44, theme.Colors.BorderVariant.Over(bar))
				return
			}
			// 3. 文件标题与正文同用一圈 1pt 描边，内侧不再重复绘制。
			for _, p := range [][2]int{{1140, 44}, {1431, 44}, {1140, 891}, {1431, 891}} {
				pixel(p[0], p[1], theme.Colors.Window)
			}
			for _, p := range [][2]int{{1240, 44}, {1240, 891}, {1140, 400}, {1431, 400}} {
				pixel(p[0], p[1], theme.Colors.BorderVariant.Over(theme.Colors.Panel))
			}
			pixel(1141, 400, theme.Colors.Panel)
			pixel(1430, 400, theme.Colors.Panel)
		})
	}
}

func TestTouchWorkspaceChrome(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name  string
		width float32
	}{{"phone", 390}, {"tablet", 1194}} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(true)
			if err := d.loadPreferences(); err != nil || d.preferences.Workspace.Right.Open {
				t.Fatal("unexpected dock", err)
			}
			tt := ui.NewTester(d.view, tc.width, 844)
			defer tt.Close()
			tt.SetInsets(48, 0, 34, 0)
			tt.Frame()
			for _, label := range []string{"OpenVaala", d.t("toggle.sidebar"), d.t("mobile.tabs"), d.t("toggle.right.dock")} {
				r, ok := tt.Find(label)
				if !ok || r.Y < 48 || r.Y+r.H > 104 {
					t.Fatalf("%s: %v %v", label, r, tt.Texts())
				}
			}
			if tt.HasExactText(d.t("files.title")) {
				t.Fatal("desktop status visible")
			}
			send, _ := tt.Find(d.t("send"))
			input, _ := tt.Find(d.t("message"))
			// 发送按钮与输入卡右下角同心，宽屏输入卡以正文列为中心。
			m := d.getAppearance(false).Metrics
			right, bottom := tc.width-m.ComposerEdge, 844-34-m.ComposerFoot
			if tc.width >= m.MessageMaxWidth {
				right = input.Center().X + m.ComposerContentWidth/2 + m.ComposerInset
				bottom = 844 - 34 - m.ComposerWideFoot
			}
			if send.W < m.MinTargetSize || send.H < m.MinTargetSize || right-send.Center().X != m.ComposerRadius || bottom-send.Center().Y != m.ComposerRadius {
				t.Fatalf("发送按钮 %v 与卡片右下角 (%v, %v) 不同心，半径 %v", send, right, bottom, m.ComposerRadius)
			}
			if input.H > 30 || input.W > 650 {
				t.Fatal("输入区过宽或过高", input)
			}
			if tc.width < 900 {
				// 左侧垂直边为卡片底色，左下外角露出画布；安全区上方再留 10pt。
				img := tt.Image()
				if img.RGBAAt(14, 755) == img.RGBAAt(14, 798) || img.RGBAAt(14, 755) == img.RGBAAt(2, 755) {
					t.Fatal("输入卡片缺失圆角或侧边距")
				}
				if err := tt.Click(d.t("toggle.sidebar")); err != nil {
					t.Fatal(err)
				}
				tt.Advance(time.Second)
			}
			if !tt.HasText(d.t("settings")) || !tt.HasText(d.t("server.local")) || !tt.HasText(d.t("mobile.sidebarHint")) {
				t.Fatal(tt.Texts())
			}
			if err := tt.Click(d.t("settings")); err != nil {
				t.Fatal(err)
			}
			tt.Advance(time.Second)
			reload, _ := tt.Find(d.t("reload.configuration"))
			if reload.Y < 48 || reload.Y+reload.H > 104 || tt.HasText(d.t("links.hint")) {
				t.Fatal("设置操作未并入顶栏", reload)
			}
			if d.page == "" || tt.HasText(d.t("mobile.tabs")) {
				t.Fatal(tt.Texts())
			}
		})
	}
}

// TestTouchTabSheet 通过工作区实际入口打开浏览器，再切回原对话。
func TestTouchTabSheet(t *testing.T) {
	ui.TakeTurn(t)
	for _, width := range []float32{390, 1194} {
		d := testDesktop()
		d.mobilePlatform = new(true)
		d.preferences.Workspace.Right.Open = false
		openIdleConversation(d, "")
		d.workspace.record.Title = "Project notes"
		d.executors = []conversation.ExecutorDetails{{ID: "work", Kind: defs.ExecutorKindSSH, Capabilities: []defs.ExecutorCapability{defs.ExecutorCapabilityTerminal, defs.ExecutorCapabilityBrowser}}}
		d.workspace.record.ExecutorSettings.DefaultExecutorID = "work"
		tt := ui.NewTester(d.view, width, 844)
		defer tt.Close()
		if !tt.HasText("Project notes") || width < 900 && tt.HasText(d.t("pane.new")) {
			t.Fatal(tt.Texts())
		}
		click := func(label string) {
			t.Helper()
			if err := tt.Click(label); err != nil {
				t.Fatal(label, err, tt.Texts())
			}
			tt.Advance(time.Second)
		}
		if tt.HasExactText(d.t("terminal")) {
			t.Fatal("终端入口应只在标签面板里", tt.Texts())
		}
		click(d.t("mobile.tabs"))
		if !tt.HasExactText(d.t("terminal")) {
			t.Fatal(tt.Texts())
		}
		click(d.t("browser.new"))
		if _, ok := d.workspace.selectedPane.getSelectedTab().(*browserTab); !ok {
			t.Fatal("没有打开浏览器")
		}
		// 浏览器还没接入时，也可直接从数字按钮切回对话。
		click(d.t("browser.tabs"))
		if !tt.HasExactText("工作区") || !tt.HasExactText(d.t("terminal")) {
			t.Fatal("浏览器抽屉没有保留工作区入口", tt.Texts())
		}
		if newPage, ok := tt.AccessByRole(ui.RoleButton, d.t("browser.newTab")); !ok || !newPage.Disabled {
			t.Fatal("浏览器未接入时不应能新建网页", tt.Texts())
		}
		click("Project notes")
		if _, ok := d.workspace.selectedPane.getSelectedTab().(*sessionTab); !ok {
			t.Fatal("未切回对话")
		}
		click(d.t("toggle.right.dock"))
		if tt.HasExactText(d.t("files.title")) {
			t.Fatal("工具面板入口不应常驻")
		}
		click("Agent")
		if !tt.HasExactText(d.t("files.title")) {
			t.Fatal(tt.Texts())
		}
		click(d.t("files.title"))
		if d.preferences.Workspace.Right.ActivePanel != panelFiles {
			t.Fatal("未切换文件面板")
		}
	}
}

// TestTouchWelcomeActions 从快捷建议填入草稿，切换设置分区，并检查本地执行能力。
func TestTouchWelcomeActions(t *testing.T) {
	ui.TakeTurn(t)
	for _, theme := range []string{"light", "dark"} {
		t.Run(theme, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(true)
			d.preferences.Theme = theme
			tab := d.getSelectedSessionTab()
			tab.modelsLoaded = true
			tab.models.Models = []*defs.ModelDefinition{{DisplayName: "Model"}}
			tt := ui.NewTester(d.view, 390, 844)
			defer tt.Close()
			click := func(label string) {
				t.Helper()
				if err := tt.Click(label); err != nil {
					t.Fatal(err, tt.Texts())
				}
				tt.Advance(time.Second)
			}
			click(d.t("mobile.review"))
			if draftText(tab.composer.draft.Content) != d.t("mobile.review") || !tt.Focused(d.t("message")) {
				t.Fatal("未填入建议或激活编辑器")
			}
			click(d.t("mobile.tabs"))
			if tt.HasExactText(d.t("terminal")) || tt.HasExactText(d.t("browser.new")) {
				t.Fatal(tt.Texts())
			}
			tt.ClickAt(ui.Point{X: 160, Y: 170})
			tt.Advance(time.Second)
			click(d.t("toggle.sidebar"))
			click(d.t("settings"))
			click(d.getSettingsPageTitle("general"))
			if !tt.HasText(d.t("server.manage")) {
				t.Fatal(tt.Texts())
			}
			click(d.getSettingsPageTitle("agents"))
			if d.page != "agents" {
				t.Fatal(d.page)
			}
		})
	}
}

// TestWorkspaceHostTitle 切换执行器时，只有远端机器名进入导航栏。
func TestWorkspaceHostTitle(t *testing.T) {
	ui.TakeTurn(t)
	for _, width := range []float32{390, 1194, 1280} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(width != 1280)
			openIdleConversation(d, "")
			d.executors = []conversation.ExecutorDetails{{ID: "work", Kind: defs.ExecutorKindSSH, Description: "Studio Mac"}, {ID: "here", Kind: defs.ExecutorKindLocal, Description: "Local host"}}
			d.workspace.record.ExecutorSettings.DefaultExecutorID = "work"
			tt := ui.NewTester(d.view, width, 844)
			defer tt.Close()
			if !tt.HasText("Studio Mac") {
				t.Fatal(tt.Texts())
			}
			d.workspace.record.ExecutorSettings.DefaultExecutorID = "here"
			d.workspace.getRootSessionTab().optionsChanged.Notify()
			tt.Frame()
			if tt.HasText("Studio Mac") || tt.HasText("Local host") {
				t.Fatal(tt.Texts())
			}
		})
	}
}

// TestTabSheetFileAlignment 文件图标和关闭按钮与标题行垂直居中。
func TestTabSheetFileAlignment(t *testing.T) {
	ui.TakeTurn(t)
	for _, theme := range []string{"light", "dark"} {
		t.Run(theme, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(true)
			d.preferences.Theme = theme
			openIdleConversation(d, "")
			pane := d.workspace.selectedPane
			pane.tabs = append(pane.tabs, &fileTab{fileDocument: &fileDocument{}, location: defs.FileLocation{Path: "AGENTS.md"}})
			tt := ui.NewTester(d.view, 390, 844)
			defer tt.Close()
			tt.SetInsets(40, 0, 24, 0)
			if err := tt.Click(d.t("mobile.tabs")); err != nil {
				t.Fatal(err)
			}
			tt.Advance(time.Second)
			title, ok := tt.Find("AGENTS.md")
			closeButton, found := tt.Find(d.t("close"))
			if !ok || !found {
				t.Fatal(tt.Texts())
			}
			frame := tt.Image()
			top, bottom := frame.Bounds().Dy(), 0
			for y := int(title.Y) + 1; y < int(title.Y+title.H)-1; y++ {
				bg := frame.RGBAAt(int(title.X)+2, y)
				for x := int(title.X) + 8; x < int(title.X)+34; x++ {
					v := frame.RGBAAt(x, y)
					if abs := int(v.R) - int(bg.R); abs > 40 || abs < -40 {
						top = min(top, y)
						bottom = max(bottom, y)
					}
				}
			}
			iconY := float32(top+bottom+1) / 2
			for _, center := range []float32{iconY, closeButton.Center().Y} {
				if delta := center - title.Center().Y; delta < -0.5 || delta > 0.5 {
					t.Fatalf("icon=%v title=%v close=%v", iconY, title, closeButton)
				}
			}
		})
	}
}

// TestNavigationSheetContinuity 后台通知只更新顶栏与列表，不关闭已打开的面板。
func TestNavigationSheetContinuity(t *testing.T) {
	ui.TakeTurn(t)
	for _, settings := range []bool{false, true} {
		t.Run(fmt.Sprint(settings), func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(true)
			openIdleConversation(d, "")
			d.workspace.record.Title = "Notes"
			trigger, marker := d.t("mobile.tabs"), d.t("new.conversation")
			if settings {
				d.page = "general"
				trigger = d.getSettingsPageTitle(d.page)
				marker = d.t("server.manage")
			}
			tt := ui.NewTester(d.view, 390, 844)
			defer tt.Close()
			tt.Advance(time.Second)
			if err := tt.Click(trigger); err != nil {
				t.Fatal(err, tt.Texts())
			}
			tt.Advance(time.Second)
			for cycle := range 20 {
				notifyWorkspaceActivity(d, cycle)
				for i, change := range []func(){func() {
					d.handleClientEvent(d.serverConnection, &runtimeclient.SessionPendingInputsChanged{ConversationID: "conversation", SessionID: "root"})
				}, func() { d.workspace.getRootSessionTab().optionsChanged.Notify() }, func() { d.workspace.tabListChanged.Notify() }, func() {
					d.handleClientEvent(d.serverConnection, &runtimeclient.ConversationTitleChanged{ConversationID: "conversation", Title: "New title"})
				}} {
					change()
					tt.Advance(time.Second)
					if !tt.HasText(marker) {
						t.Fatal(i, tt.Texts())
					}
				}
			}
			if !settings {
				if err := tt.Click("New title"); err != nil {
					t.Fatal(err, tt.Texts())
				}
				tt.Advance(time.Second)
				if tt.HasText(marker) {
					t.Fatal(tt.Texts())
				}
			}
		})
	}
}

// notifyWorkspaceActivity 模拟同一窗口在输入、接收消息和刷新标签时的真实通知。
func notifyWorkspaceActivity(d *Desktop, i int) {
	tab := d.workspace.getRootSessionTab()
	if tab.composer.draft != nil {
		tab.composer.draft.setText(fmt.Sprint(i))
		tab.composer.draft.draftChanged.Notify()
	}
	d.handleClientEvent(d.serverConnection, &runtimeclient.ItemsSaved{ConversationID: tab.workspace.record.ID, SessionID: tab.sessionID, Items: []runtimeprotocol.LoggedItem{fingerMessage(100 + i)}})
	d.workspace.tabListChanged.Notify()
	d.dialogsChanged.Notify()
}

// tapTouchControl 用手指点击当前可见控件并等待浮层动画结束。
func tapTouchControl(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	// 1. 只点击当前浮层可访问的控件。
	control, ok := tt.AccessNamed(label)
	if !ok || control.Bounds.Empty() {
		t.Fatalf("未找到 %q: %v", label, tt.Texts())
	}
	tt.FingerDown(control.Bounds.Center())
	tt.FingerUp(control.Bounds.Center())
	tt.Advance(time.Second)
}

// dismissTouchDialog 从指定位置下拉至屏幕底部，检查松手时和退场后的键盘状态。
func dismissTouchDialog(t *testing.T, tt *ui.Tester, d *Desktop, start ui.Point) {
	t.Helper()
	// 1. 按住后逐步下拉，覆盖列表行已经显示按压底色的手势。
	tt.FingerDown(start)
	tt.Advance(120 * time.Millisecond)
	p := start
	for i := 1; i <= 10; i++ {
		p.Y = start.Y + (836-start.Y)*float32(i)/10
		tt.FingerMove(p)
		tt.Advance(20 * time.Millisecond)
	}
	tt.FingerUp(p)
	// 2. 确认关闭手势生效，退出时不激活背景输入框。
	if d.isDialogOpen() {
		t.Fatal("下拉没有关闭弹窗", tt.Texts())
	}
	for _, delay := range []time.Duration{0, time.Second} {
		if delay > 0 {
			tt.Advance(delay)
		}
		if active, _ := tt.TextInputActive(); active || tt.Focused(d.t("message")) {
			t.Fatalf("弹窗关闭 %s 后激活了输入框", delay)
		}
	}
}

// TestDesktopTouchDialogFocus 触控端只有明确的编辑动作激活输入，关闭对话框不进入主草稿。
func TestDesktopTouchDialogFocus(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct{ name, editor string }{
		{"search", "search.conversations"}, {"rename", "title"}, {"import", ""}, {"work-location", ""}, {"delete", ""}, {"delete-while-typing", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 用真实工作台挂载所有弹窗及背景编辑器。
			d := testDesktop()
			d.mobilePlatform = new(true)
			openIdleConversation(d, "")
			tt := ui.NewTester(d.view, 390, 844)
			defer tt.Close()
			tt.SetInsets(40, 0, 24, 0)
			switch tc.name {
			case "search":
				tapTouchControl(t, tt, d.t("toggle.sidebar"))
				tapTouchControl(t, tt, d.t("search.conversations"))
			case "rename":
				d.requestRename(d.serverConnection, d.workspace.record)
			case "import":
				d.importDialog = &sessionImportDialog{}
			case "work-location":
				d.openWorkLocation()
			case "delete", "delete-while-typing":
				if tc.name == "delete-while-typing" {
					tapTouchControl(t, tt, d.t("message"))
					tt.Type("保留草稿")
					if !tt.Focused(d.t("message")) {
						t.Fatal("打开弹窗前未进入编辑")
					}
				}
				d.requestDelete(d.serverConnection, d.workspace.record)
			}
			d.dialogsChanged.Notify()
			tt.Advance(time.Second)
			// 2. 明确点击搜索、改名会直接编辑；列表和目录不主动弹键盘。
			dialog, ok := tt.AccessByRole(ui.RoleDialog, "")
			if !ok || !d.isDialogOpen() {
				t.Fatal("未打开弹窗", tt.Texts())
			}
			if active, _ := tt.TextInputActive(); active != (tc.editor != "") || tc.editor != "" && !tt.Focused(d.t(tc.editor)) {
				t.Fatalf("初始焦点错误：active=%v，预期编辑器=%s", active, tc.editor)
			}
			dismissTouchDialog(t, tt, d, ui.Point{X: dialog.Bounds.Center().X, Y: dialog.Bounds.Y + 20})
		})
	}
}

func TestAppMenuHonorsOpenDialogs(t *testing.T) {
	ui.TakeTurn(t)
	before := mygo.App.Menu()
	defer mygo.App.SetMenu(before)
	for _, name := range []string{"none", "confirmation", "conversation settings", "work location"} {
		t.Run(name, func(t *testing.T) {
			d := testDesktop()
			d.window = &testUpdateWindow{}
			switch name {
			case "confirmation":
				d.confirmOpen = true
			case "conversation settings":
				d.locationOpen.Set(true)
			case "work location":
				d.newWorkLocationOpen.Set(true)
			}
			d.installMenu()
			for _, group := range mygo.App.Menu().Items() {
				for _, item := range group.Submenu {
					if item.Accelerator == "CmdOrCtrl+," {
						item.Click(item, nil)
						if (d.page == "general") != (name == "none") {
							t.Fatalf("menu navigated to %q with %s", d.page, name)
						}
						return
					}
				}
			}
			t.Fatal("settings menu accelerator missing")
		})
	}
}
