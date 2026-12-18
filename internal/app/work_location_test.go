package app

import (
	"context"
	"errors"
	"fmt"
	kit "github.com/VaalaCat/mygo-kit"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/mcpclient"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/skill"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestConversationSkillSwitchInset 检查对话设置 Skill 卡片与保存按钮的右侧对齐，以及卡内开关留白。
func TestConversationSkillSwitchInset(t *testing.T) {
	ui.TakeTurn(t)
	for _, tt := range []struct {
		name  string
		width int
		info  skill.SkillInfo
	}{
		{"regular row", 1280, skill.SkillInfo{Name: "review", Description: "Review changes"}},
		{"long text in narrow dialog", 440, skill.SkillInfo{Name: strings.Repeat("review-", 20), Description: strings.Repeat("Review changes ", 30)}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := newWorkLocationTestDesktop()
			d.preferences.Language = "en"
			d.openWorkLocation()
			d.locationTab = 2
			key := skillCatalogKey{ConversationID: d.workspace.record.ID, IncludeDisabled: true}
			d.skillCatalogs[key] = &skillCatalog{Skills: []skill.SkillInfo{tt.info}}
			tester := ui.NewTester(d.view, float32(tt.width), float32(820))
			tester.Advance(time.Second)
			tester.Advance(time.Second)
			track := assertSkillSwitchCardInset(t, tester, tt.info.Name)
			save, found := tester.Find("Save")
			if !found || save.X+save.W-track.X-track.W != 13 {
				t.Fatalf("save button %v (found %t), switch %v; want 12pt inset plus the 1pt card border", save, found, track)
			}
		})
	}
}

// TestConversationSkillCardCorners 检查工作位置的技能列表卡片随样式切换。
func TestConversationSkillCardCorners(t *testing.T) {
	ui.TakeTurn(t)
	for _, tt := range []struct {
		style, palette string
		rounded        bool
	}{{"workbench", "one", true}, {"sharp", "one", false}, {"floating", "neutral", true}} {
		t.Run(tt.style+"/"+tt.palette, func(t *testing.T) {
			theme, _ := kit.BuildTheme(tt.style, tt.palette, false)
			d := newWorkLocationTestDesktop()
			key := skillCatalogKey{ConversationID: d.workspace.record.ID, IncludeDisabled: true}
			d.skillCatalogs[key] = &skillCatalog{Skills: []skill.SkillInfo{{Name: "review"}}}
			tester := ui.NewTester(func() {
				kit.ApplyTheme(theme)
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16), s.Background(theme.Colors.Panel)).Children(func() { d.conversationSkillsTab() })
			}, 320, 160)
			if !tester.HasText("review") {
				t.Fatal("missing skill")
			}
			assertSurfaceCorner(t, tester, ui.Rect{X: 16, Y: 16 + theme.Metrics.ControlHeight, W: 288}, tt.rounded)
		})
	}
}

// TestConversationSkillToggle 检查忙碌对话的开关显示已保存的配置，并提示待空闲后生效。
func TestConversationSkillToggle(t *testing.T) {
	ui.TakeTurn(t)
	d := newWorkLocationTestDesktop()
	d.workspace.sessionInfos[0].ActiveTurnID = "running-turn"
	d.openWorkLocation()
	d.locationTab = 2
	win := &testUpdateWindow{updates: make(chan func(), 8)}
	d.window = win
	var listRequest runtimeclient.GetSkillsRequest
	var writes []runtimeprotocol.SetSkillDisabledParams
	var savedDisabled bool
	d.client = &skillSettingsTestClient{
		listSkills: func(request runtimeclient.GetSkillsRequest) []skill.SkillInfo {
			listRequest = request
			return []skill.SkillInfo{{Name: "pdf-reader", Disabled: savedDisabled}}
		},
		saveSkill: func(request runtimeprotocol.SetSkillDisabledParams) (runtime.SetDefinitionsResult, error) {
			writes = append(writes, request)
			savedDisabled = request.Disabled
			return runtime.SetDefinitionsResult{PendingConversationIDs: []defs.ConversationID{"conversation"}}, nil
		},
	}
	tester := ui.NewTester(d.view, 1280, 820)
	d.tasks.Wait()
	win.dispatch()
	tester.Frame()
	if !tester.HasText("此开关对所有对话生效") || listRequest.ConversationID != "conversation" || !listRequest.IncludeDisabled {
		t.Fatalf("missing global hint or wrong conversation skill/list: %q, %+v", tester.Texts(), listRequest)
	}
	for _, step := range []struct {
		name     string
		disabled bool
	}{
		{"disable while busy", true},
		{"enable again without waiting for idle", false},
	} {
		if !t.Run(step.name, func(t *testing.T) {
			const pendingHint = "配置已保存，待当前对话空闲后生效"
			if tester.HasText(pendingHint) {
				tester.Advance(10 * time.Second)
				if tester.HasText(pendingHint) {
					t.Fatal("previous pending application hint did not disappear")
				}
			}
			writes = nil
			if err := tester.Click("启用 pdf-reader"); err != nil {
				t.Fatal(err)
			}
			d.tasks.Wait()
			want := runtimeprotocol.SetSkillDisabledParams{Name: "pdf-reader", Disabled: step.disabled}
			if !slices.Equal(writes, []runtimeprotocol.SetSkillDisabledParams{want}) {
				t.Fatalf("conversation setDisabled calls = %+v, want %+v", writes, want)
			}
			win.dispatch()
			tester.Frame()
			if !tester.HasText(pendingHint) {
				t.Fatalf("pending application hint missing: %q", tester.Texts())
			}
			d.tasks.Wait()
			win.dispatch()
			tester.Frame()
		}) {
			return
		}
	}
}

// newWorkLocationTestDesktop 返回已打开一个对话、有 local、openvaala 和 sandbox 三个 Executor 的桌面。
func newWorkLocationTestDesktop() *Desktop {
	d := testDesktop()
	d.workspace.record.ID = "conversation"
	d.getSelectedSessionTab().sessionID = "root"
	d.workspace.record = defs.Conversation{ID: "conversation", RootSessionID: "root", ExecutorSettings: defs.ExecutorSettings{DefaultExecutorID: "local", WorkspaceDirectories: map[string]string{"local": "/work/project"}}}
	d.getSelectedSessionTab().readingReady = true
	d.workspace.sessionInfos = []runtime.SessionRuntimeInfo{{Session: defs.Session{ID: "root", ConversationID: "conversation", AgentName: "reviewer"}}}
	d.executors = []conversation.ExecutorDetails{{ID: "local", Description: "本机", WorkspaceDirectory: "/work"}, {ID: "openvaala", Description: "内置"}, {ID: "sandbox", Description: "沙箱", WorkspaceDirectory: "/sandbox"}}
	return d
}

// TestWorkLocationDialog 检查对话工作位置弹窗的三页：不出现内置 openvaala，MCP 显示状态和失败原因，Skill 显示名称和描述。
func TestWorkLocationDialog(t *testing.T) {
	ui.TakeTurn(t)
	servers := []conversation.MCPServerInfo{
		{ExecutorID: "local", ConnectionInfo: mcpclient.ConnectionInfo{ServerID: "fake", State: mcpclient.ConnectionStateConnected, Tools: []mcpclient.ConnectionTool{{Name: "echo"}}}},
		{ExecutorID: "local", ConnectionInfo: mcpclient.ConnectionInfo{ServerID: "broken", State: mcpclient.ConnectionStateFailed, Error: "exec: not found"}},
		{ExecutorID: "sandbox", ConnectionInfo: mcpclient.ConnectionInfo{ServerID: "slow", State: mcpclient.ConnectionStateConnecting}},
	}
	for _, tt := range []struct {
		name    string
		tab     int
		servers []conversation.MCPServerInfo
		catalog *skillCatalog
		want    []string
		missing []string
	}{
		{"work location", 0, nil, nil, []string{"Agent", "reviewer", "默认 Executor", "目录", "可用的 Executor", "local", "sandbox", "保存"}, []string{"openvaala", "内置"}},
		{"mcp states", 1, servers, nil, []string{"fake", "已连接", "1 个工具", "broken", "失败", "exec: not found", "slow@sandbox", "连接中"}, []string{"没有 MCP 服务"}},
		{"mcp empty", 1, nil, nil, []string{"没有 MCP 服务"}, nil},
		{"skills", 2, nil, &skillCatalog{Skills: []skill.SkillInfo{{Name: "pdf-reader", Description: "读取 PDF"}}}, []string{"pdf-reader", "读取 PDF", "此开关对所有对话生效"}, []string{"没有可用的 Skill"}},
		{"skills empty", 2, nil, &skillCatalog{}, []string{"没有可用的 Skill"}, nil},
		{"skills loading", 2, nil, &skillCatalog{Loading: true}, []string{"加载中…"}, []string{"没有可用的 Skill"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := newWorkLocationTestDesktop()
			d.openWorkLocation()
			d.locationTab, d.mcpServers = tt.tab, tt.servers
			if tt.catalog != nil {
				d.skillCatalogs[skillCatalogKey{ConversationID: "conversation", IncludeDisabled: true}] = tt.catalog
			}
			tester := ui.NewTester(d.view, 1280, 820)
			tester.SetLocale("zh-Hans")
			texts := tester.Texts()
			for _, name := range tt.want {
				if !slices.Contains(texts, name) {
					t.Fatalf("%q is missing in %q", name, texts)
				}
			}
			for _, name := range tt.missing {
				if slices.Contains(texts, name) {
					t.Fatalf("%q must not be shown in %q", name, texts)
				}
			}
		})
	}
}

// TestWorkLocationDialogSections 检查弹窗顶部的分段切换：点击 MCP、Skill 后分别显示对应的页。
func TestWorkLocationDialogSections(t *testing.T) {
	ui.TakeTurn(t)
	for _, tt := range []struct {
		name    string
		clicks  []string
		want    string
		wantTab int
	}{
		{"mcp", []string{"MCP"}, "没有 MCP 服务", 1},
		{"skill", []string{"Skill"}, "没有可用的 Skill", 2},
		{"skill then mcp", []string{"Skill", "MCP"}, "没有 MCP 服务", 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := newWorkLocationTestDesktop()
			d.openWorkLocation()
			d.skillCatalogs[skillCatalogKey{ConversationID: "conversation", IncludeDisabled: true}] = &skillCatalog{}
			d.mcpLoading = false
			tester := ui.NewTester(d.view, 1280, 820)
			tester.SetLocale("zh-Hans")
			for _, label := range tt.clicks {
				if err := tester.Click(label); err != nil {
					t.Fatalf("click %q: %v", label, err)
				}
			}
			if d.locationTab != tt.wantTab || !slices.Contains(tester.Texts(), tt.want) {
				t.Fatalf("tab=%d want %d, %q missing in %q", d.locationTab, tt.wantTab, tt.want, tester.Texts())
			}
		})
	}
}

// TestNewConversationFields 检查新对话的工作位置表单：每个控件有标签，Executor 不含内置 openvaala，没有「候选」「解析」按钮；
// agent/list 不可用时 Agent 是带标签的文本框。
func TestNewConversationFields(t *testing.T) {
	ui.TakeTurn(t)
	for _, tt := range []struct {
		name   string
		agents []runtime.AgentInfo
		err    error
		want   []string
	}{
		{"agent select with description", []runtime.AgentInfo{{Name: "default", Description: "通用助手", DefaultModel: defs.ModelRef{ProviderID: "p", ModelID: "m"}}}, nil, []string{"Agent", "通用助手  p/m", "Executor", "目录"}},
		{"agent list unavailable", nil, runtime.ErrConversationNotFound, []string{"Agent", "Executor", "目录"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := newWorkLocationTestDesktop()
			d.workspace.record = defs.Conversation{}
			d.getSelectedSessionTab().sessionID = ""
			d.agents, d.agentsError = tt.agents, tt.err
			tester := ui.NewTester(d.view, 1280, 820)
			defer tester.Close()
			tester.SetLocale("zh-Hans")
			if err := tester.Click(d.t("workspace")); err != nil {
				t.Fatal(err)
			}
			texts := tester.Texts()
			for _, name := range tt.want {
				if !slices.Contains(texts, name) {
					t.Fatalf("%q is missing in %q", name, texts)
				}
			}
			for _, name := range []string{"候选", "解析", "openvaala"} {
				if slices.Contains(texts, name) {
					t.Fatalf("%q must not be shown in %q", name, texts)
				}
			}
		})
	}
}

// TestTouchNewConversationWorkLocation 从手机输入框打开工作位置，检查面板位置和关闭后草稿。
func TestTouchNewConversationWorkLocation(t *testing.T) {
	ui.TakeTurn(t)
	if err := registerFonts(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ dismissal, language, theme string }{
		{"scrim", "en", "light"},
		{"drag", "zh-CN", "dark"},
	} {
		t.Run(tc.dismissal, func(t *testing.T) {
			d := newWorkLocationTestDesktop()
			d.workspace.record = defs.Conversation{}
			d.getSelectedSessionTab().sessionID = ""
			d.mobilePlatform = new(true)
			d.preferences.Language, d.preferences.Style, d.preferences.Theme = tc.language, "floating", tc.theme
			d.preferences.Workspace.Right.Open = false
			d.newDirectory = "/work/project"
			d.agents = []runtime.AgentInfo{{Name: "default", Description: "General purpose"}, {Name: "reviewer", Description: "Reviews code"}}
			tester := ui.NewTester(d.view, 390, 844)
			defer tester.Close()
			tester.SetInsets(48, 0, 34, 0)
			tester.Advance(time.Second)
			tap := func(label string) {
				t.Helper()
				r, ok := tester.Find(label)
				if !ok {
					t.Fatalf("missing %q: %v", label, tester.Texts())
				}
				tester.FingerDown(r.Center())
				tester.FingerUp(r.Center())
				tester.Advance(time.Second)
				tester.Advance(time.Second)
			}
			tap(d.t("message"))
			tester.Type("Unsaved draft")
			message, _ := tester.AccessByRole(ui.RoleTextField, d.t("message"))
			if message.Value != "Unsaved draft" {
				t.Fatalf("composer did not receive draft: %+v", message)
			}
			tap(d.t("workspace"))
			panel, ok := tester.AccessByRole(ui.RoleDialog, d.t("workspace"))
			if !ok || panel.Bounds.X != 0 || panel.Bounds.W != 390 || panel.Bounds.Y+panel.Bounds.H != 844 {
				t.Fatalf("work location must reach both sides and the bottom, got %v, found %t", panel, ok)
			}
			for _, node := range tester.AccessAll() {
				if node.Role == ui.RoleTextField && node.Focused {
					t.Fatalf("opening the work location sheet focused %q", node.Name)
				}
			}
			if tc.dismissal == "scrim" {
				tester.FingerDown(ui.Point{X: 22, Y: 160})
				tester.FingerUp(ui.Point{X: 22, Y: 160})
			} else {
				grabber := ui.Point{X: 195, Y: panel.Bounds.Y + 10}
				tester.FingerDown(grabber)
				grabber.Y += 85
				tester.FingerMove(grabber)
				grabber.Y = 833
				tester.FingerMove(grabber)
				tester.FingerUp(grabber)
			}
			tester.Advance(time.Second)
			if _, ok := tester.AccessByRole(ui.RoleDialog, d.t("workspace")); ok {
				t.Fatal("work location sheet remained open")
			}
			message, _ = tester.AccessByRole(ui.RoleTextField, d.t("message"))
			if message.Value != "Unsaved draft" {
				t.Fatalf("composer draft was lost: %+v", message)
			}
		})
	}
}

// TestTouchWorkLocationSelection 从抽屉选择 Agent、Executor 和目录，关掉后仍能继续编辑草稿。
func TestTouchWorkLocationSelection(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name, address, choice, appendText, summary, directory string
		requests                                              []string
	}{
		{"recent directory", "", "/sandbox/saved", "", "saved", "/sandbox/saved", []string{"."}},
		{"address and subdirectory", "/sandbox/", "alpha/", "test", "test", "/sandbox/alpha/test", []string{".", "/sandbox/", "/sandbox/alpha/"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newWorkLocationTestDesktop()
			d.workspace.record = defs.Conversation{}
			d.getSelectedSessionTab().sessionID = ""
			d.mobilePlatform = new(true)
			d.preferences.Language = "en"
			d.connectionState = runtimeclient.ConnectionConnected
			d.newDirectory = "/work/project"
			d.agents = []runtime.AgentInfo{{Name: "default"}, {Name: "reviewer"}}
			d.recentConversations = []defs.Conversation{{ID: "recent", ExecutorSettings: defs.ExecutorSettings{DefaultExecutorID: "sandbox", WorkspaceDirectories: map[string]string{"sandbox": "/sandbox/saved"}}}}
			window := &testUpdateWindow{updates: make(chan func(), 24)}
			d.window = window
			tester := ui.NewTester(d.view, 390, 844)
			defer tester.Close()
			tester.SetInsets(48, 0, 34, 0)
			client := &workLocationDirectoryClient{
				directoryRequests: make(chan runtimeclient.GetWorkspaceDirectoriesRequest, 24),
				modelRequests:     make(chan runtime.ListModelsRequest, 24),
			}
			d.client = client
			drain := func() {
				d.tasks.Wait()
				window.dispatch()
				tester.Advance(time.Second)
				tester.Advance(time.Second)
				d.tasks.Wait()
				window.dispatch()
			}
			tap := func(point ui.Point) {
				tester.FingerDown(point)
				tester.FingerUp(point)
				drain()
			}
			tapLabel := func(label string) {
				t.Helper()
				r, ok := tester.Find(label)
				if !ok {
					t.Fatalf("missing %q: %v", label, tester.Texts())
				}
				tap(r.Center())
			}
			assertOption := func(label string, selected bool) {
				t.Helper()
				option, ok := tester.AccessByRole(ui.RoleListItem, label)
				if !ok || option.Selected != selected {
					t.Fatalf("option %q: found %v, selected %v; want selected %v (%v)", label, ok, option.Selected, selected, tester.Texts())
				}
			}
			drain()
			tapLabel(d.t("message"))
			tester.Type("Unsaved draft")
			tapLabel(d.t("workspace"))
			tapLabel("default")
			assertOption("default", true)
			tapLabel(d.t("filter.agents"))
			tester.Type("rev")
			drain()
			assertOption("reviewer", false)
			tapLabel("reviewer")
			tapLabel("local")
			assertOption("local", true)
			tapLabel("sandbox")
			modelPaths := func() []string {
				var paths []string
				for len(client.modelRequests) > 0 {
					paths = append(paths, (<-client.modelRequests).Cwd)
				}
				return paths
			}
			modelPaths()
			directoryField, ok := tester.AccessByRole(ui.RoleTextField, d.t("directory"))
			if !ok || directoryField.Value != "" || directoryField.Placeholder != "/sandbox" {
				t.Fatalf("switching executor did not reset the address: %+v", directoryField)
			}
			tap(directoryField.Bounds.Center())
			if tc.address != "" {
				tester.Type(tc.address)
				drain()
			}
			tapLabel(tc.choice)
			if tc.appendText != "" {
				for _, ch := range tc.appendText {
					tester.Type(string(ch))
					drain()
				}
				if got := modelPaths(); len(got) != 0 {
					t.Fatalf("typing the address read models for %v before confirming", got)
				}
			}
			directoryField, _ = tester.AccessByRole(ui.RoleTextField, d.t("directory"))
			if directoryField.Value != tc.directory {
				t.Fatalf("directory choice = %q, want %q", directoryField.Value, tc.directory)
			}
			tap(ui.Point{X: 22, Y: 160})
			if !tester.HasText(tc.summary) {
				t.Fatalf("composer summary should show %q: %v", tc.summary, tester.Texts())
			}
			if got := modelPaths(); !slices.Equal(got, []string{tc.directory}) {
				t.Fatalf("confirming the directory read models for %v, want [%q]", got, tc.directory)
			}
			tapLabel(d.t("workspace"))
			if !tester.HasText("reviewer") || !tester.HasText("sandbox") {
				t.Fatalf("agent or executor was not preserved: %v", tester.Texts())
			}
			directoryField, _ = tester.AccessByRole(ui.RoleTextField, d.t("directory"))
			if directoryField.Value != tc.directory {
				t.Fatalf("reopened directory = %q, want %q", directoryField.Value, tc.directory)
			}
			tap(ui.Point{X: 22, Y: 160})
			if got := modelPaths(); len(got) != 0 {
				t.Fatalf("reopening without edits read models for %v", got)
			}
			message, _ := tester.AccessByRole(ui.RoleTextField, d.t("message"))
			if message.Value != "Unsaved draft" {
				t.Fatalf("composer draft = %q", message.Value)
			}
			var paths []string
			for len(client.directoryRequests) > 0 {
				request := <-client.directoryRequests
				if request.ExecutorID != "sandbox" {
					t.Fatalf("directory request used old executor: %+v", request)
				}
				paths = append(paths, request.Directory)
			}
			if !slices.Equal(paths, tc.requests) {
				t.Fatalf("directory requests = %q, want %q", paths, tc.requests)
			}
		})
	}
}

type workLocationDirectoryClient struct {
	runtimeclient.Client
	directoryRequests chan runtimeclient.GetWorkspaceDirectoriesRequest
	modelRequests     chan runtime.ListModelsRequest
}

func (c *workLocationDirectoryClient) ListModels(_ context.Context, request *runtime.ListModelsRequest) (runtime.ModelList, error) {
	c.modelRequests <- *request
	return runtime.ModelList{}, nil
}

func (c *workLocationDirectoryClient) GetWorkspaceDirectories(_ context.Context, request *runtimeclient.GetWorkspaceDirectoriesRequest) (*conversation.WorkspaceDirectories, error) {
	c.directoryRequests <- *request
	if request.Directory == "/sandbox/alpha/" {
		return &conversation.WorkspaceDirectories{Directory: "/sandbox/alpha"}, nil
	}
	return &conversation.WorkspaceDirectories{Directory: "/sandbox", Directories: []string{"alpha", "beta"}}, nil
}

func (c *workLocationDirectoryClient) ResolveWorkspaceDirectory(_ context.Context, request *runtimeclient.ResolveWorkspaceDirectoryRequest) (string, error) {
	return request.Directory, nil
}

// TestGetSelectableExecutors 检查工作位置可选的 Executor 不含内置 openvaala，列表未读到时只有 local。
func TestGetSelectableExecutors(t *testing.T) {
	for _, tt := range []struct {
		name      string
		executors []conversation.ExecutorDetails
		want      []string
	}{
		{"hides builtin", []conversation.ExecutorDetails{{ID: "local"}, {ID: "openvaala"}, {ID: "sandbox"}}, []string{"local", "sandbox"}},
		{"not loaded yet", nil, []string{"local"}},
		{"only builtin", []conversation.ExecutorDetails{{ID: "openvaala"}}, []string{"local"}},
		{"keeps memory for the available switches", []conversation.ExecutorDetails{{ID: "local"}, {ID: "memory", Kind: defs.ExecutorKindMemory}}, []string{"local", "memory"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.executors = tt.executors
			got := []string{}
			for _, executor := range d.getSelectableExecutors() {
				got = append(got, executor.ID)
			}
			if !slices.Equal(got, tt.want) {
				t.Fatalf("executors=%v want %v", got, tt.want)
			}
		})
	}
}

// TestGetDefaultExecutorChoices 检查默认 Executor 的选项不含 memory 和内置 openvaala，memory 只能当可用的 Executor。
func TestGetDefaultExecutorChoices(t *testing.T) {
	for _, tt := range []struct {
		name      string
		executors []conversation.ExecutorDetails
		want      []string
	}{
		{"hides memory and builtin", []conversation.ExecutorDetails{{ID: "local"}, {ID: "openvaala"}, {ID: "memory", Kind: defs.ExecutorKindMemory}, {ID: "sandbox"}}, []string{"local", "sandbox"}},
		{"memory only gives no choice", []conversation.ExecutorDetails{{ID: "memory", Kind: defs.ExecutorKindMemory}}, []string{}},
		{"not loaded yet", nil, []string{"local"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.executors = tt.executors
			got := []string{}
			for _, executor := range d.getDefaultExecutorChoices() {
				got = append(got, executor.ID)
			}
			if !slices.Equal(got, tt.want) {
				t.Fatalf("choices=%v want %v", got, tt.want)
			}
		})
	}
}

// TestWorkLocationDialogMemory 检查弹窗里 memory 只出现在「可用的 Executor」开关里，不进默认 Executor 的分段。
func TestWorkLocationDialogMemory(t *testing.T) {
	ui.TakeTurn(t)
	// 1. 默认 Executor 分段和「可用的 Executor」各显示一次选项文字；memory 只能有那一行。
	d := newWorkLocationTestDesktop()
	d.executors = append(d.executors, conversation.ExecutorDetails{ID: "memory", Kind: defs.ExecutorKindMemory, Description: "跨对话记忆"})
	d.openWorkLocation()
	tester := ui.NewTester(d.view, 1280, 820)
	tester.SetLocale("zh-Hans")
	counts := map[string]int{}
	for _, text := range tester.Texts() {
		counts[text]++
	}
	// 2. memory 的开关还在，用户能在这里关掉记忆；分段里只有 local 和 sandbox。
	if counts["memory  可用"] != 1 || counts["memory"] != 1 || counts["sandbox"] != counts["memory"]+1 || counts["local"] != counts["sandbox"] {
		t.Fatalf("memory 只能显示在可用开关里，默认分段应只有 local 和 sandbox：%v", counts)
	}
}

// newRecentConversations 返回按更新时间从新到旧排列的最近对话：local 的 /work/a、/work/b、/other/c 和 ssh 的 /srv/app。
func newRecentConversations() []defs.Conversation {
	withLocation := func(id, executorID, directory string) defs.Conversation {
		return defs.Conversation{ID: defs.ConversationID(id), ExecutorSettings: defs.ExecutorSettings{DefaultExecutorID: executorID, WorkspaceDirectories: map[string]string{executorID: directory}}}
	}
	return []defs.Conversation{
		withLocation("a", "local", "/work/a"),
		withLocation("ssh", "ssh", "/srv/app"),
		withLocation("b", "local", "/work/b"),
		withLocation("c", "local", "/other/c"),
		withLocation("a-again", "local", "/work/a"),
	}
}

// TestHandleRecentConversationsLoaded 检查最近对话读到后：总是保存，只在新对话表单还没动过、也没打开对话时用第一条预填。
func TestHandleRecentConversationsLoaded(t *testing.T) {
	ssh := defs.Conversation{ID: "ssh", ExecutorSettings: defs.ExecutorSettings{DefaultExecutorID: "ssh", WorkspaceDirectories: map[string]string{"ssh": "/srv/app"}}}
	local := defs.Conversation{ID: "local", ExecutorSettings: defs.ExecutorSettings{WorkspaceDirectories: map[string]string{"local": "/work/a"}}}
	for _, tt := range []struct {
		name                        string
		executor, directory         string
		viewing                     defs.ConversationID
		loaded                      []defs.Conversation
		wantExecutor, wantDirectory string
	}{
		{"untouched form is prefilled", "local", "", "", []defs.Conversation{ssh, local}, "ssh", "/srv/app"},
		{"empty default executor is local", "local", "", "", []defs.Conversation{local}, "local", "/work/a"},
		{"chosen executor is kept", "sandbox", "", "", []defs.Conversation{ssh}, "sandbox", ""},
		{"typed directory is kept", "local", "/typed", "", []defs.Conversation{ssh}, "local", "/typed"},
		{"viewing a conversation is kept", "local", "", "open", []defs.Conversation{ssh}, "local", ""},
		{"no recent conversation", "local", "", "", nil, "local", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.newExecutor, d.newDirectory = tt.executor, tt.directory
			d.workspace.record = defs.Conversation{ID: tt.viewing}
			d.handleRecentConversationsLoaded(tt.loaded)
			if d.newExecutor != tt.wantExecutor || d.newDirectory != tt.wantDirectory {
				t.Fatalf("form = %q %q, want %q %q", d.newExecutor, d.newDirectory, tt.wantExecutor, tt.wantDirectory)
			}
			if len(d.recentConversations) != len(tt.loaded) {
				t.Fatalf("recent conversations = %d, want %d", len(d.recentConversations), len(tt.loaded))
			}
		})
	}
}

// TestDirectoryFieldRecentDirectories 检查点击目录输入框打开候选：最近用过的目录在子目录前面，只列所选 Executor 的目录；
// 打过字之后「最近用过」按输入前缀过滤；选中最近用过的目录直接填入并关闭，选中子目录进入下一层。
func TestDirectoryFieldRecentDirectories(t *testing.T) {
	ui.TakeTurn(t)
	for _, tt := range []struct {
		name        string
		isDialog    bool
		directory   string
		typed       string
		clicked     string
		want        []string
		missing     []string
		wantInput   string
		wantOrdered bool
	}{
		{name: "prefilled value shows every recent directory", directory: "/work/a", want: []string{"/work/a", "/work/b", "/other/c", "alpha/"}, missing: []string{"/srv/app", "beta/"}, wantInput: "/work/a", wantOrdered: true},
		{name: "typed prefix keeps matching recent directories", typed: "/work/", want: []string{"/work/a", "/work/b", "alpha/", "beta/"}, missing: []string{"/other/c", "/srv/app"}, wantInput: "/work/", wantOrdered: true},
		{name: "typed prefix without a match hides recent directories", typed: "/none", missing: []string{"/work/a", "/work/b", "/other/c"}, wantInput: "/none"},
		{name: "recent directory is filled and closes the menu", directory: "/work/a", clicked: "/other/c", missing: []string{"/work/b", "alpha/"}, wantInput: "/other/c"},
		{name: "dialog lists recent directories of its executor", isDialog: true, clicked: "/work/b", missing: []string{"/srv/app", "/other/c"}, wantInput: "/work/b"},
		{name: "subdirectory goes one level down", typed: "/work/", clicked: "beta/", missing: []string{"/work/b", "alpha/"}, wantInput: "/work/beta/"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := newWorkLocationTestDesktop()
			d.workspace.record = defs.Conversation{}
			d.getSelectedSessionTab().sessionID = ""
			d.newDirectory = tt.directory
			d.recentConversations = newRecentConversations()
			if tt.isDialog {
				d.workspace.record = newWorkLocationTestDesktop().workspace.record
				d.workspace.record.ID = "conversation"
				d.getSelectedSessionTab().sessionID = "root"
				d.openWorkLocation()
			}
			d.directoryListing = directoryListing{ExecutorID: "local", Parent: "/work/", Directory: "/work", Names: []string{"alpha", "beta"}}
			tester := ui.NewTester(d.view, 1280, 820)
			defer tester.Close()
			tester.SetLocale("zh-Hans")
			if !tt.isDialog {
				if err := tester.Click(d.t("workspace")); err != nil {
					t.Fatal(err)
				}
			}
			// 弹窗打开时目录框已自动聚焦，但候选要等点击输入框才打开。
			if tt.isDialog && slices.Contains(tester.Texts(), tt.clicked) {
				t.Fatalf("%q is shown before clicking the directory field", tt.clicked)
			}
			clickDirectoryInput(t, tester)
			tester.Type(tt.typed)
			if tt.clicked != "" {
				if err := tester.Click(tt.clicked); err != nil {
					t.Fatal(err)
				}
			}
			texts := tester.Texts()
			for _, name := range tt.want {
				if !slices.Contains(texts, name) {
					t.Fatalf("%q is missing in %q", name, texts)
				}
			}
			for _, name := range tt.missing {
				if slices.Contains(texts, name) {
					t.Fatalf("%q must not be shown in %q", name, texts)
				}
			}
			if tt.wantOrdered && !slices.IsSortedFunc(tt.want, func(a, b string) int { return slices.Index(texts, a) - slices.Index(texts, b) }) {
				t.Fatalf("candidates are not in order %q within %q", tt.want, texts)
			}
			directory := d.newDirectory
			if tt.isDialog {
				directory = d.locationDirectories["local"]
			}
			if directory != tt.wantInput {
				t.Fatalf("directory = %q, want %q", directory, tt.wantInput)
			}
		})
	}
}

// clickDirectoryInput 点击目录输入框本身：输入框在字段标签「目录」正下方，点标签只会聚焦、不打开候选。
func clickDirectoryInput(t *testing.T, tester *ui.Tester) {
	t.Helper()
	// 1. 标签和输入框之间隔一个 Space(1)，点输入框的垂直中线。
	label, ok := tester.Find("目录")
	if !ok {
		t.Fatal("directory label is missing")
	}
	tester.ClickAt(ui.Point{X: label.X + label.W/2, Y: label.Y + label.H + 18})
}

// TestStartProjectConversation 验证后台项目入口切服、预填、不创建对话并保留原草稿。
func TestStartProjectConversation(t *testing.T) {
	ui.TakeTurn(t)
	for _, dirty := range []bool{false, true} {
		t.Run(fmt.Sprint("dirty=", dirty), func(t *testing.T) {
			d := testDesktop()
			d.preferences.RemoteServers = []remoteServer{{ID: "b", Name: "Beta", URL: "ws://127.0.0.1:1"}}
			remote := &serverConnection{profileID: "b", serverID: "runtime-b", url: "ws://127.0.0.1:1", projectsLoaded: true, connectionState: runtimeclient.ConnectionConnected, projects: []runtimeprotocol.Project{{Name: "Peer project", ExecutorID: "ssh", Directory: "/srv/project", CreatedAt: 10}}}
			d.serverConnections["b"] = remote
			oldDraft := draftKey{ServerID: d.serverID}
			d.getSelectedSessionTab().composer.draft = &conversationDraft{Content: replaceDraftText(nil, "not sent on A")}
			if dirty {
				d.setAgentDraft(defs.AgentConfig{Name: "worker"}, "worker")
				d.agentDraft.definition.Description = "edited"
			}
			tester := ui.NewTester(d.view, 1280, 820)
			tester.Frame()
			bounds, ok := tester.Find("Peer project")
			if !ok {
				t.Fatalf("projects=%v", tester.Texts())
			}
			tester.MoveTo(ui.Point{X: bounds.X + 40, Y: bounds.Y + 10})
			if err := tester.Click("在项目中新建对话"); err != nil {
				t.Fatal(err)
			}
			if dirty {
				if !d.confirmOpen || d.profileID != "local" {
					t.Fatal("switched before discarding settings")
				}
				d.submitConfirmation()
			}
			d.handleRecentConversationsLoaded([]defs.Conversation{{ID: "old", ExecutorSettings: defs.ExecutorSettings{WorkspaceDirectories: map[string]string{"local": "/ignored"}}}})
			if d.serverConnection != remote || d.newExecutor != "ssh" || d.newDirectory != "/srv/project" || d.getSelectedSessionTab().workspace.record.ID != "" || draftText(d.parkedDrafts[oldDraft].Content) != "not sent on A" {
				t.Fatalf("foreground=%q location=%s:%s target=%+v", d.profileID, d.newExecutor, d.newDirectory, d.getSelectedSessionTab().getReadingTarget())
			}
		})
	}
}

// TestDirectoryResolvedAfterEditing 检查目录输入不接受其他前台批次、已改文字或旧对话弹窗的结果。
func TestDirectoryResolvedAfterEditing(t *testing.T) {
	for _, tc := range []struct {
		name     string
		switches []string
		dialog   bool
		text     string
		err      error
		want     string
	}{
		{"same input", nil, false, "project", nil, "/resolved/project"},
		{"same dialog input", nil, true, "project", nil, "/resolved/project"},
		{"different server same text", []string{"b"}, false, "project", nil, "project"},
		{"same server selected again", []string{"b", localServerID}, true, "project", nil, "project"},
		{"retyped while waiting", nil, false, "new input", nil, "new input"},
		{"dialog retyped before error", nil, true, "new input", errors.New("old directory was invalid"), "new input"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.preferences.RemoteServers = []remoteServer{{ID: "b", URL: "ws://127.0.0.1:8/api/v1/openvaala"}}
			server, foreground := d.serverConnection, d.foregroundRequest
			for _, id := range tc.switches {
				d.forceSwitchServer(id)
			}
			d.locationOpen, d.locationDefault = tc.dialog, "local"
			d.locationDirectories = map[string]string{"local": tc.text}
			d.newExecutor, d.newDirectory = "local", tc.text
			d.handleDirectoryResolved(server, foreground, tc.dialog, "local", "project", "/resolved/project", tc.err)
			got := d.newDirectory
			if tc.dialog {
				got = d.locationDirectories["local"]
			}
			if got != tc.want || d.directoryError != nil {
				t.Fatalf("directory=%q error=%v, want %q without error", got, d.directoryError, tc.want)
			}
		})
	}
}
