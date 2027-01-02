package app

import (
	"context"
	"fmt"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/mcpclient"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/skill"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestMCPNarrowError 检查 MCP 失败原因在服务行下方完整换行。
func TestMCPNarrowError(t *testing.T) {
	ui.TakeTurn(t)
	for _, width := range []float32{320, 390} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(true)
			message := strings.TrimSpace(strings.Repeat("The service did not respond while loading the available tools. ", 3))
			d.mcpServers = []conversation.MCPServerInfo{{ServerID: "example", State: mcpclient.ConnectionStateFailed, Error: message}}
			tester := ui.NewTester(func() { d.applyAppearance(); d.mcpTab() }, width, 600)
			defer tester.Close()
			row, _ := tester.Find("example")
			errorText, _ := tester.Find(message)
			if row.H <= 0 || errorText.H < 32 || errorText.Y < row.Y+row.H || errorText.X+errorText.W > width {
				t.Fatalf("服务行=%+v，错误=%+v", row, errorText)
			}
		})
	}
}

// TestConversationSkillToggle 检查忙碌对话的开关显示已保存的配置，并提示待空闲后生效。
func TestConversationSkillToggle(t *testing.T) {
	ui.TakeTurn(t)
	for _, step := range []struct {
		name     string
		disabled bool
	}{{"disable while busy", true}, {"enable while busy", false}} {
		t.Run(step.name, func(t *testing.T) {
			d := newWorkLocationTestDesktop()
			d.workspace.sessionInfos[0].ActiveTurnID = "running-turn"
			d.openWorkLocation()
			d.locationPage.Set("skill")
			win := &testUpdateWindow{updates: make(chan func(), 8)}
			d.window = win
			var listRequest runtimeclient.GetSkillsRequest
			var writes []runtimeprotocol.SetSkillDisabledParams
			savedDisabled := !step.disabled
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
			defer tester.Close()
			d.tasks.Wait()
			win.dispatch()
			tester.Frame()
			if !tester.HasText("开关对所有对话生效。") || listRequest.ConversationID != "conversation" || !listRequest.IncludeDisabled {
				t.Fatalf("missing global hint or wrong conversation skill list: %q, %+v", tester.Texts(), listRequest)
			}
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
			if !tester.HasText("配置已保存，待当前对话空闲后生效") {
				t.Fatalf("pending application hint missing: %q", tester.Texts())
			}
			d.tasks.Wait()
			win.dispatch()
		})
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
		page    string
		servers []conversation.MCPServerInfo
		catalog *skillCatalog
		want    []string
		missing []string
	}{
		{"work location", "", nil, nil, []string{"Agent", "reviewer", "Executor", "目录", "可用的 Executor", "local", "sandbox", "保存"}, []string{"openvaala", "内置"}},
		{"mcp states", "mcp", servers, nil, []string{"fake", "已连接", "1 个工具", "broken", "失败", "exec: not found", "slow@sandbox", "连接中"}, []string{"没有 MCP 服务"}},
		{"mcp empty", "mcp", nil, nil, []string{"没有 MCP 服务"}, nil},
		{"skills", "skill", nil, &skillCatalog{Skills: []skill.SkillInfo{{Name: "pdf-reader", Description: "读取 PDF"}}}, []string{"pdf-reader", "读取 PDF", "开关对所有对话生效。"}, []string{"没有可用的 Skill"}},
		{"skills empty", "skill", nil, &skillCatalog{}, []string{"没有可用的 Skill"}, nil},
		{"skills loading", "skill", nil, &skillCatalog{Loading: true}, []string{"加载中…"}, []string{"没有可用的 Skill"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := newWorkLocationTestDesktop()
			d.openWorkLocation()
			d.locationPage.Set(tt.page)
			d.mcpServers = tt.servers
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
		{"agent select with description", []runtime.AgentInfo{{Name: "default", Description: "通用助手", DefaultModel: defs.ModelRef{ProviderID: "p", ModelID: "m"}}}, nil, []string{"Agent", "Executor", "目录"}},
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
				tester.FingerDown(ui.Point{X: 22, Y: 60})
				tester.FingerUp(ui.Point{X: 22, Y: 60})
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
		{"address and subdirectory", "/sandbox/", "alpha", "test", "test", "/sandbox/alpha/test", []string{".", "/sandbox/", "/sandbox/alpha/"}},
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
			tapLabel(d.t("directory"))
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
				field, _ := tester.AccessByRole(ui.RoleTextField, d.t("directory"))
				tap(field.Bounds.Center())
				tester.Key(0, ui.KeyEnd)
				for _, ch := range tc.appendText {
					tester.Type(string(ch))
					drain()
				}
				if got := modelPaths(); len(got) != 0 {
					t.Fatalf("typing the address read models for %v before confirming", got)
				}
			}
			if tc.appendText != "" {
				tapLabel(d.t("workspace.done"))
			}
			if d.newDirectory != tc.directory {
				t.Fatalf("directory = %q, want %q", d.newDirectory, tc.directory)
			}
			tap(ui.Point{X: 22, Y: 60})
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
			if !tester.HasText(tc.directory) {
				t.Fatalf("reopened directory missing: %v", tester.Texts())
			}
			tap(ui.Point{X: 22, Y: 60})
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

// TestWorkLocationSave 覆盖默认执行器、隐藏项、无限制和保存失败。
func TestWorkLocationSave(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name          string
		initial, want []string
		fail          bool
	}{
		{"all becomes unrestricted", []string{"local", "openvaala", "unconnected"}, nil, false},
		{"hidden selections stay restricted", []string{"local", "openvaala", "removed"}, []string{"local", "openvaala", "sandbox", "removed"}, false},
		{"failure keeps the draft", []string{"local"}, []string{"local", "sandbox"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newWorkLocationTestDesktop()
			d.preferences.Language = "en"
			d.executors = append(d.executors, conversation.ExecutorDetails{ID: "unconnected", Status: defs.EnvdNeverConnected})
			d.workspace.record.ExecutorSettings.ExecutorIDs = tc.initial
			d.openWorkLocation()
			window := &testUpdateWindow{updates: make(chan func(), 16)}
			client := &workLocationSettingsClient{save: make(chan defs.ExecutorSettings, 1), release: make(chan struct{}), fail: tc.fail}
			d.window, d.client = window, client
			d.skillCatalogs[skillCatalogKey{ConversationID: d.workspace.record.ID, IncludeDisabled: true}] = &skillCatalog{}
			tt := ui.NewTester(d.view, 1280, 820)
			defer tt.Close()
			click := func(label string) {
				t.Helper()
				if err := tt.Click(label); err != nil {
					t.Fatal(err)
				}
			}
			click("Executor")
			click("sandbox")
			if check, ok := tt.AccessByRole(ui.RoleCheckBox, "sandbox"); !ok || !check.Checked {
				t.Fatalf("new default not checked: %+v", check)
			}
			check, _ := tt.AccessByRole(ui.RoleCheckBox, "sandbox")
			tt.ClickAt(check.Bounds.Center())
			if after, _ := tt.AccessByRole(ui.RoleCheckBox, "sandbox"); !after.Checked {
				t.Fatal("click cleared the mandatory default executor")
			}

			for _, child := range []string{"MCP", "Skill"} {
				click(child)
				if _, ok := tt.AccessByRole(ui.RoleButton, "Save"); ok {
					t.Fatalf("save shown in %s", child)
				}
				click("Back")
				if d.locationDefault != "sandbox" || !tt.HasText("sandbox") {
					t.Fatal("work location draft lost")
				}
			}
			click("Save")
			got := waitBrowserValue(t, client.save)
			if got.DefaultExecutorID != "sandbox" || !slices.Equal(got.ExecutorIDs, tc.want) {
				t.Errorf("saved settings %+v, want %v", got, tc.want)
			}
			if save, _ := tt.AccessByRole(ui.RoleButton, "Save"); !save.Disabled {
				t.Error("save still clickable in flight")
			}
			close(client.release)
			d.tasks.Wait()
			window.dispatch()
			tt.Frame()
			if tc.fail {
				if !d.locationOpen.Peek() || d.locationDefault != "sandbox" || !tt.HasText("could not save settings") {
					t.Fatalf("save failure lost draft: %v", tt.Texts())
				}
			} else if d.locationOpen.Peek() {
				t.Fatal("saved settings did not close dialog")
			}
		})
	}
}

type workLocationSettingsClient struct {
	projectRefreshClient
	save    chan defs.ExecutorSettings
	release chan struct{}
	fail    bool
}

func (c *workLocationSettingsClient) SetConversationExecutorSettings(_ context.Context, id defs.ConversationID, settings defs.ExecutorSettings) (defs.Conversation, error) {
	c.save <- settings
	<-c.release
	if c.fail {
		return defs.Conversation{}, fmt.Errorf("could not save settings")
	}
	return defs.Conversation{ID: id, RootSessionID: "root", ExecutorSettings: settings}, nil
}

// TestWorkDirectoryRequests 用可控的迟到结果和解析失败驱动真实子页。
func TestWorkDirectoryRequests(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name        string
		late, leave bool
	}{{"invalid directory", false, false}, {"old response arrives after new directory", true, false}, {"return while loading", false, true}} {
		t.Run(tc.name, func(t *testing.T) {
			d := newWorkLocationTestDesktop()
			d.preferences.Language = "en"
			d.recentConversations = newRecentConversations()
			d.openWorkLocation()
			window := &testUpdateWindow{updates: make(chan func(), 16)}
			client := &workDirectoryRequestClient{old: make(chan struct{}), requests: make(chan string, 8)}
			d.window, d.client = window, client
			d.skillCatalogs[skillCatalogKey{ConversationID: d.workspace.record.ID, IncludeDisabled: true}] = &skillCatalog{}
			tt := ui.NewTester(d.view, 1280, 820)
			defer tt.Close()
			click := func(label string) {
				t.Helper()
				if err := tt.Click(label); err != nil {
					t.Fatal(err)
				}
			}
			click("Directory")
			if got := waitBrowserValue(t, client.requests); got != "/work/project/" {
				t.Fatalf("requested %q", got)
			}
			if tc.leave {
				click("Back")
				close(client.old)
				d.tasks.Wait()
				window.dispatch()
				tt.Frame()
				if !tt.HasText("Save") || tt.HasText("stale-dir") {
					t.Fatalf("back during read: %v", tt.Texts())
				}
				return
			}
			if field, ok := tt.AccessByRole(ui.RoleTextField, "Directory"); !ok || !field.Focused {
				t.Fatalf("desktop directory not focused: %+v", field)
			}
			tt.Key(ui.Cmd, ui.KeyA)
			tt.Type("/new/cur")
			if got := waitBrowserValue(t, client.requests); got != "/new/" {
				t.Fatalf("requested %q", got)
			}
			waitBrowserValue(t, window.updates)()
			tt.Frame()
			if !tt.HasText("current-dir") || tt.HasText("other-dir") {
				t.Fatalf("filtered directory: %v", tt.Texts())
			}
			close(client.old)
			d.tasks.Wait()
			window.dispatch()
			tt.Frame()
			if tc.late {
				if field, _ := tt.AccessByRole(ui.RoleTextField, "Directory"); field.Value != "/new/cur" || !field.Focused || !tt.HasText("current-dir") || tt.HasText("stale-dir") {
					t.Fatalf("late result replaced field or list: %+v / %v", field, tt.Texts())
				}
				return
			}
			click("Done")
			d.tasks.Wait()
			window.dispatch()
			tt.Frame()
			if field, ok := tt.AccessByRole(ui.RoleTextField, "Directory"); !ok || field.Value != "/new/cur" || !tt.HasText(d.t("directory.invalid")) {
				t.Fatalf("resolve error did not stay below editor: %+v / %v", field, tt.Texts())
			}
		})
	}
}

type workDirectoryRequestClient struct {
	runtimeclient.Client
	old      chan struct{}
	requests chan string
}

func (c *workDirectoryRequestClient) GetWorkspaceDirectories(_ context.Context, req *runtimeclient.GetWorkspaceDirectoriesRequest) (*conversation.WorkspaceDirectories, error) {
	c.requests <- req.Directory
	if req.Directory == "/work/project/" {
		<-c.old
		return &conversation.WorkspaceDirectories{Directory: "/work/project", Directories: []string{"stale-dir"}}, nil
	}
	return &conversation.WorkspaceDirectories{Directory: "/new", Directories: []string{"current-dir", "other-dir"}}, nil
}

func (c *workDirectoryRequestClient) ResolveWorkspaceDirectory(context.Context, *runtimeclient.ResolveWorkspaceDirectoryRequest) (string, error) {
	return "", fmt.Errorf("not a directory")
}

func TestWorkLocationClosesWhenConversationChanges(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		fromDraft, otherServer bool
	}{
		{"same server another conversation", false, false}, {"another server", false, true}, {"new conversation becomes formal", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newWorkLocationTestDesktop()
			server := d.serverConnection
			if tc.fromDraft {
				d.workspace.record = defs.Conversation{}
				d.newWorkLocationOpen.Set(true)
			} else {
				d.openWorkLocation()
				d.locationDirectories["local"] = "/old/draft"
			}
			if tc.otherServer {
				server = &serverConnection{profileID: "other"}
				d.installForegroundServer(server)
			}
			next := newDesktopConversation(readingTarget{server: server}, defs.Conversation{ID: "next", RootSessionID: "next-root"})
			d.displayConversation(next, server)
			if d.locationOpen.Peek() || d.newWorkLocationOpen.Peek() || len(d.locationDirectories) != 0 {
				t.Fatal("previous work location is still open or has a draft")
			}
		})
	}
}

func TestWorkLocationSaveFailureDestination(t *testing.T) {
	for _, name := range []string{"open", "closed", "another conversation", "another server", "reopened"} {
		t.Run(name, func(t *testing.T) {
			d := newWorkLocationTestDesktop()
			d.openWorkLocation()
			d.locationDirectories["local"] = "/edited"
			w := &testUpdateWindow{updates: make(chan func(), 8)}
			d.window = w
			c := &workLocationSettingsClient{save: make(chan defs.ExecutorSettings, 1), release: make(chan struct{}), fail: true}
			d.client = c
			d.saveConversationSettings()
			waitBrowserValue(t, c.save)
			switch name {
			case "closed":
				d.locationOpen.Set(false)
			case "another conversation":
				d.displayConversation(newDesktopConversation(readingTarget{server: d.serverConnection}, defs.Conversation{ID: "other"}), d.serverConnection)
			case "another server":
				d.installForegroundServer(&serverConnection{profileID: "other"})
			case "reopened":
				d.locationOpen.Set(false)
				d.client = nil
				d.openWorkLocation()
				d.client = c
			}
			close(c.release)
			d.tasks.Wait()
			w.dispatch()
			if (d.locationError != nil) != (name == "open") || len(d.pendingToasts) != map[bool]int{true: 0, false: 1}[name == "open"] {
				t.Fatalf("inline=%v toasts=%d", d.locationError, len(d.pendingToasts))
			}
		})
	}
}

func TestWorkLocationRetainsAllDirectories(t *testing.T) {
	for _, tc := range []struct{ name, next, edited string }{{"switch default", "sandbox", "/edited"}, {"nondefault edit", "local", "/edited"}, {"clear directory", "sandbox", ""}} {
		t.Run(tc.name, func(t *testing.T) {
			d := newWorkLocationTestDesktop()
			d.workspace.record.ExecutorSettings.WorkspaceDirectories["sandbox"] = "/old/sandbox"
			d.openWorkLocation()
			// 先编辑原默认项（或已切过的非默认项），再改变默认选择。
			key := "local"
			if tc.next == "local" {
				key = "sandbox"
			}
			if tc.edited == "" {
				delete(d.locationDirectories, key)
			} else {
				d.locationDirectories[key] = tc.edited
			}
			d.locationDefault = tc.next
			if !d.isWorkLocationDirty() {
				t.Fatal("non-default edit was missed")
			}
			w := &testUpdateWindow{updates: make(chan func(), 8)}
			d.window = w
			c := &workLocationSettingsClient{save: make(chan defs.ExecutorSettings, 1), release: make(chan struct{}), fail: true}
			d.client = c
			d.saveConversationSettings()
			got := waitBrowserValue(t, c.save)
			close(c.release)
			d.tasks.Wait()
			w.dispatch()
			if !maps.Equal(got.WorkspaceDirectories, d.locationDirectories) {
				t.Fatalf("saved directories %v, want %v", got.WorkspaceDirectories, d.locationDirectories)
			}
		})
	}
}

// TestConversationSettingsSave 检查对话设置的提交顺序、原位校验和部分成功后的重试。
func TestConversationSettingsSave(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name, title                             string
		changeLocation, failTitle, failLocation bool
		want                                    []string
		inline                                  string
	}{
		{"unchanged", "Original", false, false, false, nil, ""},
		{"title only", "  Renamed  ", false, false, false, []string{"title:Renamed"}, ""},
		{"location only", "Original", true, false, false, []string{"location:/edited"}, ""},
		{"both", "Renamed", true, false, false, []string{"title:Renamed", "location:/edited"}, ""},
		{"blank title", "  ", true, false, false, nil, "Title cannot be empty"},
		{"title failure", "Renamed", true, true, false, []string{"title:Renamed"}, "title rejected"},
		{"location failure and retry", "Renamed", true, false, true, []string{"title:Renamed", "location:/edited"}, "location rejected"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newWorkLocationTestDesktop()
			d.preferences.Language = "en"
			d.workspace.record.Title = "Original"
			d.openWorkLocation()
			w := &testUpdateWindow{updates: make(chan func(), 16)}
			client := &conversationSettingsTestClient{failTitle: tc.failTitle, failLocation: tc.failLocation, title: "Original"}
			d.window, d.client = w, client
			d.skillCatalogs[skillCatalogKey{ConversationID: d.workspace.record.ID, IncludeDisabled: true}] = &skillCatalog{}
			view := ui.NewTester(func() { d.applyAppearance(); d.workLocationDialog() }, 820, 720)
			defer view.Close()
			d.locationTitle.Set(tc.title)
			if tc.changeLocation {
				d.locationDirectories["local"] = "/edited"
			}
			if err := view.Click("Save"); err != nil {
				t.Fatal(err)
			}
			d.tasks.Wait()
			w.dispatch()
			view.Frame()
			if !slices.Equal(client.calls, tc.want) {
				t.Fatalf("writes %v, want %v", client.calls, tc.want)
			}
			if tc.inline == "" {
				if d.locationOpen.Peek() {
					t.Fatal("settings remained open")
				}
				return
			}
			if !d.locationOpen.Peek() || !view.HasText(tc.inline) || len(d.pendingToasts) != 0 || d.locationTitle.Peek() != tc.title || d.locationDirectories["local"] != "/edited" {
				t.Fatalf("failed save lost its draft or did not display inline: %v", view.Texts())
			}
			if tc.failLocation {
				client.failLocation = false
				if err := view.Click("Save"); err != nil {
					t.Fatal(err)
				}
				d.tasks.Wait()
				w.dispatch()
				view.Frame()
				want := append(slices.Clone(tc.want), "location:/edited")
				if !slices.Equal(client.calls, want) || d.locationOpen.Peek() {
					t.Fatalf("retry wrote %v, want %v", client.calls, want)
				}
			}
		})
	}
}

type conversationSettingsTestClient struct {
	projectRefreshClient
	calls                   []string
	title                   string
	failTitle, failLocation bool
}

func (c *conversationSettingsTestClient) SetConversationTitle(_ context.Context, _ defs.ConversationID, title string) error {
	c.calls = append(c.calls, "title:"+title)
	if c.failTitle {
		return fmt.Errorf("title rejected")
	}
	c.title = title
	return nil
}

func (c *conversationSettingsTestClient) SetConversationExecutorSettings(_ context.Context, id defs.ConversationID, settings defs.ExecutorSettings) (defs.Conversation, error) {
	c.calls = append(c.calls, "location:"+settings.WorkspaceDirectories["local"])
	if c.failLocation {
		return defs.Conversation{}, fmt.Errorf("location rejected")
	}
	return defs.Conversation{ID: id, Title: c.title, RootSessionID: "root", ExecutorSettings: settings}, nil
}

// TestConversationSkillToggleKeepsScroll 检查保存与订阅重同步期间的列表位置和失败反馈。
func TestConversationSkillToggleKeepsScroll(t *testing.T) {
	ui.TakeTurn(t)
	for _, viewport := range []struct {
		name  string
		width float32
		touch bool
	}{{"phone", 390, true}, {"desktop", 1280, false}} {
		for _, mode := range []string{"success", "inline error", "closed panel", "other conversation"} {
			t.Run(viewport.name+"/"+mode, func(t *testing.T) {
				d := newWorkLocationTestDesktop()
				d.mobilePlatform = &viewport.touch
				d.openWorkLocation()
				d.locationPage.Set("skill")
				win := &testUpdateWindow{updates: make(chan func(), 16)}
				d.window = win
				const target = "skill-16"
				writes := make(chan runtimeprotocol.SetSkillDisabledParams, 1)
				releaseSave := make(chan struct{})
				refreshStarted, releaseRefresh := make(chan struct{}, 1), make(chan struct{})
				var syncing bool
				d.client = &skillSettingsTestClient{
					listSkills: func(req runtimeclient.GetSkillsRequest) []skill.SkillInfo {
						if syncing && req.IncludeDisabled {
							refreshStarted <- struct{}{}
							<-releaseRefresh
						}
						skills := make([]skill.SkillInfo, 40)
						for i := range skills {
							skills[i] = skill.SkillInfo{Name: fmt.Sprintf("skill-%02d", i), Description: "A sample skill", Disabled: i == 16 && syncing}
						}
						return skills
					},
					saveSkill: func(req runtimeprotocol.SetSkillDisabledParams) (runtime.SetDefinitionsResult, error) {
						writes <- req
						<-releaseSave
						if mode != "success" {
							return runtime.SetDefinitionsResult{}, fmt.Errorf("skill save rejected")
						}
						return runtime.SetDefinitionsResult{}, nil
					},
				}
				tt := ui.NewTester(func() { d.applyAppearance(); d.workLocationDialog() }, viewport.width, 820)
				defer tt.Close()
				flush := func() { d.tasks.Wait(); win.dispatch(); tt.Frame() }
				flush()
				tt.Advance(time.Second) // 推进测试时钟，完成弹层动画。
				initial, ok := tt.Find("skill-00")
				if !ok {
					t.Fatal(tt.Texts())
				}
				label := fmt.Sprintf(d.t("skill.enable"), target)
				if err := tt.ScrollIntoView(label); err != nil {
					t.Fatal(err)
				}
				offset := func() float32 {
					if row, found := tt.Find("skill-00"); found {
						return initial.Y - row.Y
					}
					return -1
				}
				before := offset()
				if before < 200 {
					t.Fatalf("did not scroll: %v", before)
				}
				if err := tt.Click(label); err != nil {
					t.Fatal(err)
				}
				clicked := offset()
				req := waitBrowserValue(t, writes)
				if req.Name != target || !req.Disabled {
					t.Errorf("wrong request %+v", req)
				}
				switch mode {
				case "closed panel":
					d.locationOpen.Set(false)
				case "other conversation":
					other := newDesktopConversation(readingTarget{server: d.serverConnection, ConversationID: "other"}, defs.Conversation{})
					d.displayConversation(other, d.serverConnection)
				}
				close(releaseSave)
				flush()
				if mode == "success" {
					saved := offset()
					d.tasks.Wait()
					syncing = true
					d.handleClientEvent(d.serverConnection, &runtimeclient.ConversationSynced{ConversationID: d.workspace.record.ID, Conversation: d.workspace.record, SessionInfos: d.workspace.sessionInfos})
					tt.Frame()
					waitBrowserValue(t, refreshStarted)
					duringRefresh := offset()
					close(releaseRefresh)
					flush()
					after := offset()
					t.Logf("offset before=%v clicked=%v saved=%v refreshing=%v reloaded=%v", before, clicked, saved, duringRefresh, after)
					if before != clicked || before != saved || before != duringRefresh || before != after {
						t.Error("Skill list moved during update")
					}
					sw, ok := tt.AccessByRole(ui.RoleSwitch, label)
					if !ok || sw.Checked {
						t.Error("switch did not reflect refreshed server state")
					}
					return
				}
				if mode == "inline error" {
					sw, ok := tt.AccessByRole(ui.RoleSwitch, label)
					if offset() != before || !ok || !sw.Checked || !tt.HasText("skill save rejected") || len(d.pendingToasts) != 0 {
						t.Errorf("want rollback and inline error only; offset=%v, toasts=%v", offset(), d.pendingToasts)
					}
				} else if tt.HasText("skill save rejected") || len(d.pendingToasts) != 1 || d.pendingToasts[0].Description != "skill save rejected" {
					t.Errorf("want exactly one error toast after leaving; toasts=%v", d.pendingToasts)
				}
			})
		}
	}
}

// TestConversationSkillToggleReopen 检查刷新等待和失败时重新打开面板仍显示已保存的开关。
func TestConversationSkillToggleReopen(t *testing.T) {
	ui.TakeTurn(t)
	for _, viewport := range []struct {
		name  string
		width float32
		touch bool
	}{{"phone", 390, true}, {"desktop", 1280, false}} {
		for _, fail := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/refresh_fail=%t", viewport.name, fail), func(t *testing.T) {
				d := newWorkLocationTestDesktop()
				d.mobilePlatform = &viewport.touch
				d.openWorkLocation()
				d.locationPage.Set("skill")
				win := &testUpdateWindow{updates: make(chan func(), 16)}
				d.window = win
				initial := []skill.SkillInfo{{Name: "review"}, {Name: "other", Disabled: true}}
				started, release := make(chan struct{}, 1), make(chan struct{})
				var saved bool
				d.client = &skillRefreshTestClient{
					skillSettingsTestClient: skillSettingsTestClient{saveSkill: func(req runtimeprotocol.SetSkillDisabledParams) (runtime.SetDefinitionsResult, error) {
						saved = req.Name == "review" && req.Disabled
						return runtime.SetDefinitionsResult{}, nil
					}},
					refresh: func() ([]skill.SkillInfo, error) {
						if !saved {
							return initial, nil
						}
						started <- struct{}{}
						<-release
						if fail {
							return nil, fmt.Errorf("refresh rejected")
						}
						// 服务端返回更新后的另一份状态，界面仍以查询结果为准。
						return []skill.SkillInfo{{Name: "review"}, {Name: "other", Disabled: true}}, nil
					},
				}
				tt := ui.NewTester(func() { d.applyAppearance(); d.workLocationDialog() }, viewport.width, 820)
				defer tt.Close()
				flush := func() { d.tasks.Wait(); win.dispatch(); tt.Advance(time.Second) }
				flush()
				label := fmt.Sprintf(d.t("skill.enable"), "review")
				if err := tt.Click(label); err != nil {
					t.Fatal(err)
				}
				d.tasks.Wait()
				win.dispatch()
				waitBrowserValue(t, started)
				openAgain := func() {
					d.locationOpen.Set(false)
					tt.Advance(time.Second)
					client := d.client
					d.client = nil
					d.openWorkLocation()
					d.client = client
					d.locationPage.Set("skill")
					tt.Advance(time.Second)
				}
				assertSwitch := func(stage string, checked bool) {
					sw, found := tt.AccessByRole(ui.RoleSwitch, label)
					t.Logf("%s: found=%t checked=%t want=%t", stage, found, sw.Checked, checked)
					if !found || sw.Checked != checked {
						t.Errorf("%s: reopened switch has wrong state", stage)
					}
				}
				openAgain()
				assertSwitch("refresh blocked", false)
				if initial[0].Disabled {
					t.Error("save changed the client response's backing slice")
				}
				close(release)
				flush()
				openAgain()
				assertSwitch("refresh finished", !fail)
			})
		}
	}
}

type skillRefreshTestClient struct {
	skillSettingsTestClient
	refresh func() ([]skill.SkillInfo, error)
}

func (c *skillRefreshTestClient) GetSkills(context.Context, *runtimeclient.GetSkillsRequest) ([]skill.SkillInfo, error) {
	return c.refresh()
}
