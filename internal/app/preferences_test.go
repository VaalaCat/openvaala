package app

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/pkg/defs"
)

// TestPreferencesFailures 检查坏文件不被默认值覆盖，写入失败不丢本次选择。
func TestPreferencesFailures(t *testing.T) {
	// 1. 外部 JSON 在读取处验证一次，损坏保持原文。
	for _, tt := range []struct{ name, content string }{{"broken", "{broken"}, {"invalid size", `{"width":-1}`}, {"unknown theme", `{"theme":"unavailable"}`}, {"unknown right panel", `{"workspace":{"right":{"active_panel":"missing"}}}`}, {"negative dock size", `{"workspace":{"bottom":{"active_panel":"rpc","size":-1}}}`}} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "preferences.json")
			if err := os.WriteFile(path, []byte(tt.content), 0600); err != nil {
				t.Fatal(err)
			}
			d := testDesktop()
			d.preferencesPath = path
			if err := d.loadPreferences(); err == nil {
				t.Fatal("bad preferences accepted")
			}
			d.preferences.Palette = "neutral"
			if err := d.savePreferences(); err == nil {
				t.Fatal("bad file overwritten")
			}
			data, err := os.ReadFile(path)
			if err != nil || string(data) != tt.content {
				t.Fatalf("original changed: %s %v", data, err)
			}
			if d.preferences.Palette != "neutral" {
				t.Fatal("memory preference lost")
			}
		})
	}
	// 2. 父路径不是目录时保存失败，本次内存值不变。
	t.Run("unwritable", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(path, []byte("file"), 0600); err != nil {
			t.Fatal(err)
		}
		d := testDesktop()
		d.preferencesPath = filepath.Join(path, "preferences.json")
		d.preferences.Language = "en"
		if err := d.savePreferences(); err == nil {
			t.Fatal("write unexpectedly succeeded")
		}
		if d.preferences.Language != "en" {
			t.Fatal("memory value lost")
		}
	})
}

// TestAppearancePreferences 检查缺失和旧 ID 独立回退，有效组合及其他偏好保持不变。
func TestAppearancePreferences(t *testing.T) {
	for _, tt := range []struct{ name, appearanceJSON, style, palette string }{
		{"missing", ``, "workbench", "one"},
		{"empty", `,"style":"","palette":""`, "workbench", "one"},
		{"zed", `,"palette":"zed"`, "workbench", "one"},
		{"blue", `,"palette":"blue"`, "workbench", "one"},
		{"mygo", `,"palette":"mygo"`, "workbench", "one"},
		{"soft", `,"palette":"soft"`, "workbench", "one"},
		{"sharp in palette", `,"style":"floating","palette":"sharp"`, "floating", "one"},
		{"unknown style", `,"style":"future","palette":"stone"`, "workbench", "stone"},
		{"unknown palette", `,"style":"sharp","palette":"future"`, "sharp", "one"},
		{"valid pair", `,"style":"floating","palette":"crimson"`, "floating", "crimson"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "preferences.json")
			d := Desktop{preferencesPath: path, preferences: defaultPreferences()}
			if d.preferences.Style != "workbench" || d.preferences.Palette != "one" || d.preferences.Theme != "system" {
				t.Fatalf("initial appearance = %q/%q/%q", d.preferences.Style, d.preferences.Palette, d.preferences.Theme)
			}
			// 1. 读取文件，只回退缺失或未知的外观项。
			original := `{"language":"en","theme":"dark","body_font":"Noto Serif","workspace":{"sidebar_open":false,"sidebar_width":300},"active_server":"team","remote_servers":[{"id":"team","url":"wss://example.com/api/v1/openvaala"}]` + tt.appearanceJSON + `}`
			if err := os.WriteFile(path, []byte(original), 0600); err != nil {
				t.Fatal(err)
			}
			if err := d.loadPreferences(); err != nil {
				t.Fatal(err)
			}
			p := d.preferences
			if p.Style != tt.style || p.Palette != tt.palette || p.Language != "en" || p.Theme != "dark" || p.BodyFont != "Noto Serif" ||
				p.Workspace.SidebarOpen || p.Workspace.SidebarWidth != 300 || p.ActiveServer != "team" || len(p.RemoteServers) != 1 || p.RemoteServers[0].ID != "team" {
				t.Fatalf("loaded preferences = %+v", p)
			}
			// 2. 加载时不重写文件；主动保存后可重新读取规范 ID。
			data, err := os.ReadFile(path)
			if err != nil || string(data) != original {
				t.Fatalf("original changed: %s %v", data, err)
			}
			if err := d.savePreferences(); err != nil {
				t.Fatal(err)
			}
			data, err = os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var saved map[string]json.RawMessage
			if err := json.Unmarshal(data, &saved); err != nil {
				t.Fatal(err)
			}
			if string(saved["style"]) != `"`+tt.style+`"` || string(saved["palette"]) != `"`+tt.palette+`"` {
				t.Fatalf("saved style = %s, palette = %s", saved["style"], saved["palette"])
			}
		})
	}
}

// TestTerminalFontSizePreferences 检查终端字号与正文、代码的范围分别生效。
func TestTerminalFontSizePreferences(t *testing.T) {
	for _, tc := range []struct {
		name, prefs          string
		body, code, terminal int
	}{
		{"default", `{}`, 0, 0, 0},
		{"custom", `{"body_font_size":8,"code_font_size":8,"terminal_font_size":8}`, 10, 10, 8},
		{"below minimum", `{"terminal_font_size":1}`, 0, 0, 4},
		{"above maximum", `{"terminal_font_size":30}`, 0, 0, 24},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 加载显式设置并比较各项字号。
			path := filepath.Join(t.TempDir(), "preferences.json")
			if err := os.WriteFile(path, []byte(tc.prefs), 0600); err != nil {
				t.Fatal(err)
			}
			d := Desktop{preferencesPath: path}
			if err := d.loadPreferences(); err != nil {
				t.Fatal(err)
			}
			if p := d.preferences; p.BodyFontSize != tc.body || p.CodeFontSize != tc.code || p.TerminalFontSize != tc.terminal {
				t.Fatalf("字号：正文 %d，代码 %d，终端 %d", p.BodyFontSize, p.CodeFontSize, p.TerminalFontSize)
			}
		})
	}
}

// TestProcessAggregationPreferences 检查旧文件和局部设置继承默认值，显式选择能保存并重载。
func TestProcessAggregationPreferences(t *testing.T) {
	for _, tt := range []struct {
		name, content string
		want          processAggregation
	}{
		{"old file", `{"language":"en","notify_on_finish":false}`, processAggregation{Reasoning: true, Tools: true, SubagentMessages: true}},
		{"partial", `{"process_aggregation":{"tools":false,"progress_replies":true}}`, processAggregation{Reasoning: true, ProgressReplies: true, SubagentMessages: true}},
		{"explicit off", `{"process_aggregation":{"reasoning":false,"tools":false,"progress_replies":false,"subagent_messages":false}}`, processAggregation{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "preferences.json")
			if err := os.WriteFile(path, []byte(tt.content), 0600); err != nil {
				t.Fatal(err)
			}
			d := Desktop{preferencesPath: path}
			if err := d.loadPreferences(); err != nil {
				t.Fatal(err)
			}
			if got := d.preferences.ProcessAggregation; got != tt.want {
				t.Fatalf("loaded %+v, want %+v", got, tt.want)
			}
			if err := d.savePreferences(); err != nil {
				t.Fatal(err)
			}
			reloaded := Desktop{preferencesPath: path}
			if err := reloaded.loadPreferences(); err != nil {
				t.Fatal(err)
			}
			if got := reloaded.preferences.ProcessAggregation; got != tt.want {
				t.Fatalf("reloaded %+v, want %+v", got, tt.want)
			}
		})
	}
}

// TestWorkspacePreferences 检查工作台布局默认值、局部覆盖及旧字段被丢弃。
func TestWorkspacePreferences(t *testing.T) {
	// 1. 通过真实偏好文件读取，不迁移旧的 sidebar/details 字段。
	for _, tt := range []struct {
		name, content string
		sidebar       bool
		right         string
		bottomOpen    bool
	}{
		{"default", ``, true, "agent", false},
		{"old fields dropped", `{"sidebar":false,"details":false,"details_tab":2}`, true, "agent", false},
		{"saved layout", `{"workspace":{"sidebar_open":false,"right":{"open":true,"active_panel":"debug"},"bottom":{"open":true}}}`, false, "debug", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.preferencesPath = filepath.Join(t.TempDir(), "preferences.json")
			if tt.content != "" {
				if err := os.WriteFile(d.preferencesPath, []byte(tt.content), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := d.loadPreferences(); err != nil {
				t.Fatal(err)
			}
			workspace := d.preferences.Workspace
			if workspace.SidebarOpen != tt.sidebar || workspace.Right.ActivePanel != tt.right || workspace.Bottom.Open != tt.bottomOpen {
				t.Fatalf("workspace = %+v", workspace)
			}
		})
	}
}

// TestRemoteServerPreferences 检查无效 ID 被跳过、坏地址保留，且失效的 ActiveServer 退回默认。
func TestRemoteServerPreferences(t *testing.T) {
	path := filepath.Join(t.TempDir(), "preferences.json")
	content := `{
		"active_server": "deleted-id",
		"remote_servers": [
			{"id": "", "url": "ws://10.0.0.1:8790"},
			{"id": "local", "url": "ws://10.0.0.2:8790"},
			{"id": "bad-scheme", "url": "ftp://10.0.0.3:21"},
			{"id": "dev", "name": "Dev Box", "url": "http://10.0.0.5:8790/web/v1/#token=tok1"}
		]
	}`
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	d := testDesktop()
	d.preferencesPath = path
	if err := d.loadPreferences(); err != nil {
		t.Fatalf("loadPreferences() err = %v, want nil", err)
	}
	if d.preferences.ActiveServer != "" {
		t.Fatalf("ActiveServer = %q, want empty fallback", d.preferences.ActiveServer)
	}
	if !slices.Equal(d.preferences.RemoteServers, []remoteServer{
		{ID: "bad-scheme", URL: "ftp://10.0.0.3:21"},
		{ID: "dev", Name: "Dev Box", URL: "ws://10.0.0.5:8790/api/v1/openvaala", Token: "tok1"},
	}) {
		t.Fatalf("RemoteServers = %+v", d.preferences.RemoteServers)
	}
}

// TestSidebarPreferences 检查旧文件默认值、四项落盘及文件损坏时窗口内的排序。
func TestSidebarPreferences(t *testing.T) {
	for _, tc := range []struct {
		name, json string
		broken     bool
	}{
		{"old fields", `{"language":"en"}`, false},
		{"invalid file kept", `{"language":`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.preferencesPath = filepath.Join(t.TempDir(), "preferences.json")
			if err := os.WriteFile(d.preferencesPath, []byte(tc.json), 0600); err != nil {
				t.Fatal(err)
			}
			if err := d.loadPreferences(); (err != nil) != tc.broken {
				t.Fatalf("load error=%v", err)
			}
			if d.preferences.SidebarView != "directory" || len(d.preferences.HiddenServers)+len(d.preferences.ProjectExpanded)+len(d.preferences.ProjectManualOrder) != 0 {
				t.Fatalf("old defaults=%+v", d.preferences)
			}
			d.preferences.SidebarView = "time"
			d.preferences.HiddenServers = []string{"hidden"}
			d.preferences.ProjectExpanded = map[string]bool{"A": false, "B": true}
			d.preferences.ProjectManualOrder = []string{"A", "X", "B"}
			d.moveSidebarProject([]string{"A", "B"}, "B", 0)
			if want := []string{"B", "X", "A"}; !slices.Equal(d.preferences.ProjectManualOrder, want) {
				t.Fatalf("window order=%v", d.preferences.ProjectManualOrder)
			}
			if tc.broken {
				data, err := os.ReadFile(d.preferencesPath)
				if err != nil || string(data) != tc.json || len(d.pendingToasts) != 1 {
					t.Fatalf("file=%q error=%v preference warnings=%d", data, err, len(d.pendingToasts))
				}
				return
			}
			loaded := Desktop{preferencesPath: d.preferencesPath}
			if err := loaded.loadPreferences(); err != nil {
				t.Fatal(err)
			}
			if loaded.preferences.SidebarView != "time" || !slices.Equal(loaded.preferences.HiddenServers, []string{"hidden"}) || !maps.Equal(loaded.preferences.ProjectExpanded, d.preferences.ProjectExpanded) || !slices.Equal(loaded.preferences.ProjectManualOrder, []string{"B", "X", "A"}) {
				t.Fatalf("reloaded=%+v", loaded.preferences)
			}
		})
	}
}

// TestConversationLayoutPreferences 重启桌面后恢复独立服务器的布局及可关闭标签。
func TestConversationLayoutPreferences(t *testing.T) {
	ui.TakeTurn(t)
	path := filepath.Join(t.TempDir(), "preferences.json")
	original := testDesktop()
	original.preferencesPath = path
	tests := []struct {
		server            string
		outer, inner      kit.SplitDirection
		terminalSelection bool
	}{{"red", kit.SplitRow, kit.SplitColumn, true}, {"blue", kit.SplitColumn, kit.SplitRow, false}}
	for _, tc := range tests {
		server := &serverConnection{serverID: tc.server}
		conversation := newDesktopConversation(readingTarget{server: server, ConversationID: "same-id", SessionID: "root"}, defs.Conversation{Title: "Same title", RootSessionID: "root"})
		original.displayConversation(conversation, server)
		left := conversation.layout
		original.openSessionTab(conversation, left, "review-"+defs.SessionID(tc.server))
		review := conversation.lastSessionTab
		conversation.splitTab(review, left, left, tc.outer)
		right := conversation.layout.second
		terminal := addTerminalTab(original, "pty-"+tc.server, terminalExited)
		conversation.splitTab(terminal, right, right, tc.inner)
		conversation.openRemoteDesktop(right, "remote-"+tc.server)
		conversation.layout.ratio, conversation.layout.second.ratio = 38, 62
		if !tc.terminalSelection {
			original.openSessionTab(conversation, left, "another-"+defs.SessionID(tc.server))
		}
		// 还没有拿到终端 ID 的叶子不会恢复成另一个新进程。
		conversation.selectTab(left, 0)
		pending := addTerminalTab(original, "", terminalOpening)
		conversation.splitTab(pending, left, left, tc.outer)
		conversation.selectTab(left, len(left.tabs)-1)
		conversation.getRootSessionTab().composer.draft = &conversationDraft{Content: replaceDraftText(nil, "memory only")}
	}
	defer original.closeTerminalStates()
	if err := original.savePreferences(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range tests {
		t.Run(tc.server, func(t *testing.T) {
			d := testDesktop()
			d.preferencesPath = path
			if err := d.loadPreferences(); err != nil {
				t.Fatal(err)
			}
			server := &serverConnection{serverID: tc.server}
			conversation := newDesktopConversation(readingTarget{server: server, ConversationID: "same-id", SessionID: "root"}, defs.Conversation{Title: "Same title", RootSessionID: "root"})
			d.restoreLayout(conversation, d.preferences.ConversationLayouts[tc.server]["same-id"])
			d.displayConversation(conversation, server)
			defer d.closeTerminalStates()
			if conversation.layout.direction != tc.outer || conversation.layout.ratio != 38 || conversation.layout.second.direction != tc.inner || conversation.layout.second.ratio != 62 {
				t.Fatalf("分割方向或比例不一致：%+v / %+v", conversation.layout, conversation.layout.second)
			}
			terminal, ok := conversation.layout.second.second.getSelectedTab().(*terminalTab)
			if !ok || terminal.terminalID != "pty-"+tc.server || terminal.receivedCursor != 0 || terminal.phase != terminalReconnecting || terminal.directory != "/work/repo" || terminal.executorID != "local" {
				t.Fatalf("终端描述恢复错误：%+v", terminal)
			}
			remote, ok := conversation.layout.second.first.getSelectedTab().(*remoteDesktopTab)
			if !ok || remote.executorID != "remote-"+tc.server || remote.attached {
				t.Fatalf("桌面标签恢复错误：%+v", remote)
			}
			root := conversation.getRootSessionTab()
			if root.composer.draft != nil {
				t.Fatal("草稿不应跨进程恢复")
			}
			if tc.terminalSelection != (conversation.layout.first.getSelectedTab() == root) {
				t.Fatal("左组没有恢复原选中项")
			}
			tester := ui.NewTester(d.view, 1440, 900)
			if !tester.HasText("review-"+tc.server) || !tester.HasText("repo") || !tester.HasText(d.t("terminal.close")) || !tester.HasText(d.t("desktop.title")+"@"+remote.executorID) || tester.HasText("pending") {
				t.Fatal(tester.Texts())
			}
			d.closeSessionTab(root)
			d.closeSessionTab(conversation.getSessionTab("same-id", "review-"+defs.SessionID(tc.server)))
			if conversation.getRootSessionTab() != root || conversation.getSessionTab("same-id", "review-"+defs.SessionID(tc.server)) != nil {
				t.Fatal("重开标签可关闭性错误")
			}
		})
	}
}

// TestLinkOpenBehavior 检查链接偏好的默认值、无效输入和持久化。
func TestLinkOpenBehavior(t *testing.T) {
	for _, tc := range []struct{ input, want string }{{"", "ask"}, {"invalid", "ask"}, {"ask", "ask"}, {"system", "system"}, {"workspace", "workspace"}} {
		t.Run(tc.input, func(t *testing.T) {
			d := testDesktop()
			if d.preferences.LinkOpenBehavior != "ask" {
				t.Fatal(d.preferences.LinkOpenBehavior)
			}
			d.preferencesPath = filepath.Join(t.TempDir(), "preferences.json")
			d.preferences.LinkOpenBehavior = tc.input
			if err := d.savePreferences(); err != nil {
				t.Fatal(err)
			}
			loaded := testDesktop()
			loaded.preferencesPath = d.preferencesPath
			if err := loaded.loadPreferences(); err != nil || loaded.preferences.LinkOpenBehavior != tc.want {
				t.Fatalf("got %q, %v", loaded.preferences.LinkOpenBehavior, err)
			}
		})
	}
}

// TestBrowserStreamPreferences 检查偏好写入后重新读取，以及缺文件时的默认值。
func TestBrowserStreamPreferences(t *testing.T) {
	for _, tt := range []struct {
		name         string
		saved        bool
		quality, fps int
	}{{"default", false, 85, 30}, {"saved", true, 92, 60}} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "preferences.json")
			if tt.saved {
				d := testDesktop()
				d.preferencesPath = path
				d.preferences.BrowserStream = browserStreamPreferences{tt.quality, tt.fps}
				if err := d.savePreferences(); err != nil {
					t.Fatal(err)
				}
			}
			d := testDesktop()
			d.preferences = defaultPreferences()
			d.preferencesPath = path
			if err := d.loadPreferences(); err != nil {
				t.Fatal(err)
			}
			if got := d.preferences.BrowserStream; got.Quality != tt.quality || got.MaxFPS != tt.fps {
				t.Fatal(got)
			}
		})
	}
}

func TestAppPreferences(t *testing.T) {
	for _, tc := range []struct {
		mode string
		want UIMode
	}{{"", UIModeNative}, {"other", UIModeNative}, {"webview", UIModeWebView}} {
		t.Run(tc.mode, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(true)
			d.preferencesPath = filepath.Join(t.TempDir(), "preferences.json")
			if err := os.WriteFile(d.preferencesPath, []byte(`{"width":375,"height":440,"ui_mode":"`+tc.mode+`"}`), 0600); err != nil {
				t.Fatal(err)
			}
			if err := d.loadPreferences(); err != nil || d.preferences.UIMode != tc.want {
				t.Fatal(err, d.preferences.UIMode)
			}
			if err := d.savePreferences(); err != nil {
				t.Fatal(err)
			}
			var saved map[string]json.RawMessage
			data, err := os.ReadFile(d.preferencesPath)
			if err != nil || json.Unmarshal(data, &saved) != nil || saved["width"] != nil || saved["height"] != nil {
				t.Fatal(string(data), err)
			}
			if st, err := os.Stat(d.preferencesPath); err != nil || (runtime.GOOS != "windows" && st.Mode().Perm() != 0600) {
				t.Fatal(st, err)
			}
			if d.getAppearance(false).Metrics.ControlHeight != 36 {
				t.Fatal("移动端控件未使用触控尺寸")
			}
		})
	}
}

func TestGeneralPreferencesRollBackFailedSave(t *testing.T) {
	ui.TakeTurn(t)
	d := testDesktop()
	d.page = "general"
	d.preferencesPath = filepath.Join(t.TempDir(), "prefs.json")
	d.preferences.Theme = "light"
	tt := ui.NewTester(d.view, 1280, 950)
	defer tt.Close()
	tt.SetLocale("zh-Hans")
	d.preferencesBroken = true
	if err := tt.Click(d.t("light")); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click(d.t("dark")); err != nil {
		t.Fatal(err)
	}
	if d.preferences.Theme != "light" || !tt.HasText(d.t("preferences.were.not.saved")) {
		t.Fatalf("failed preference persisted in UI: %q %v", d.preferences.Theme, tt.Texts())
	}
}
