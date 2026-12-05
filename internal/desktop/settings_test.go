package desktop

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/openvaala/internal/config"
	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/dao"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/hook"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/skill"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// TestProjectWriteAfterDialogDismissal 检查关闭弹窗后完成的项目改名或删除仍会更新侧栏。
func TestProjectWriteAfterDialogDismissal(t *testing.T) {
	for _, tc := range []struct{ kind, want string }{
		{"rename-project", "Renamed project"},
		{"delete-project", ""},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			d := testDesktop()
			d.preferences.Language = "en"
			d.window = &mygo.Window{}
			server := d.serverConnection
			project := runtimeprotocol.Project{Name: "Old project", ExecutorID: "local", Directory: "/project"}
			client := &projectRefreshClient{}
			if tc.want != "" {
				updated := project
				updated.Name = tc.want
				client.projects = []runtimeprotocol.Project{updated}
			}
			server.client = client
			server.projects = []runtimeprotocol.Project{project}
			location := defs.WorkLocation{ExecutorID: project.ExecutorID, Directory: project.Directory}
			server.projectPages = map[defs.WorkLocation]*sidebarConversationPage{location: {loaded: true}}
			request := confirmation{Kind: tc.kind, Server: server, Location: location, Name: project.Name}
			d.confirm, d.confirmOpen, d.confirmPending, d.confirmRequest = request, true, true, 1
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				d.sidebarView(c)
				d.confirmationView(c)
			}, 860, 600)
			tester.Key(0, ui.KeyEscape)
			if d.confirmOpen || !tester.HasText(project.Name) {
				t.Fatalf("expected closed dialog and old project while waiting: %v", tester.Texts())
			}
			// 无头测试直接交付窗口回调，再交付刷新请求读取的项目。
			d.handleConfirmationWriteResult(server, request, 1, d.foregroundRequest, nil)
			d.tasks.Wait()
			if !client.listed || server.projectPages[location] != nil {
				t.Fatal("successful write did not refresh projects and invalidate the project page")
			}
			d.handleSidebarProjects(server, server.projectsRequest, client.projects, nil)
			tester.Frame()
			if d.confirmOpen || tester.HasText(project.Name) || tc.want != "" && !tester.HasText(tc.want) {
				t.Fatalf("sidebar did not reflect successful write: %v", tester.Texts())
			}
		})
	}
}

type projectRefreshClient struct {
	conversationListClient
	projects []runtimeprotocol.Project
	listed   bool
}

func (c *projectRefreshClient) ListProjects(context.Context, string) ([]runtimeprotocol.Project, error) {
	c.listed = true
	return c.projects, nil
}

// TestGeneralSettingsProcessAggregation 检查通用设置各开关独立生效并立即保存。
func TestGeneralSettingsProcessAggregation(t *testing.T) {
	for _, tt := range []struct {
		label string
		want  processAggregation
	}{
		{"思考", processAggregation{Tools: true, SubagentMessages: true}},
		{"工具调用", processAggregation{Reasoning: true, SubagentMessages: true}},
		{"中途回复", processAggregation{Reasoning: true, Tools: true, ProgressReplies: true, SubagentMessages: true}},
		{"子 Agent 来信", processAggregation{Reasoning: true, Tools: true}},
	} {
		t.Run(tt.label, func(t *testing.T) {
			d := testDesktop()
			d.preferencesPath = filepath.Join(t.TempDir(), "preferences.json")
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Children(func() { d.generalSettingsView(c) })
			}, 760, 940)
			if err := tester.Click("聚合" + tt.label); err != nil {
				t.Fatal(err)
			}
			if got := d.preferences.ProcessAggregation; got != tt.want {
				t.Fatalf("settings changed to %+v, want %+v", got, tt.want)
			}
			reloaded := Desktop{preferencesPath: d.preferencesPath}
			if err := reloaded.loadPreferences(); err != nil {
				t.Fatal(err)
			}
			if got := reloaded.preferences.ProcessAggregation; got != tt.want {
				t.Fatalf("saved %+v, want %+v", got, tt.want)
			}
		})
	}
}

// TestNavigateWorkspace 检查进入设置页时右 Dock 暂时收起、侧栏暂时显示，回到对话后各自恢复；临时状态不写进偏好文件，原本的开关状态不被改动。
func TestNavigateWorkspace(t *testing.T) {
	for _, tt := range []struct {
		name             string
		dockOpen         bool
		sidebarOpen      bool
		pages            []string
		wantDockOpen     bool
		wantSidebarOpen  bool
		wantSavedDock    bool // 偏好文件里右 Dock 的 open
		wantSavedSidebar bool // 偏好文件里 sidebar_open
	}{
		{"open dock collapses in settings", true, true, []string{"general"}, false, true, true, true},
		{"open dock is restored after leaving settings", true, true, []string{"general", "hooks", ""}, true, true, true, true},
		{"closed dock stays closed", false, true, []string{"general", ""}, false, true, false, true},
		{"collapsed sidebar is shown in settings", false, false, []string{"general"}, false, true, false, false},
		{"collapsed sidebar stays shown between pages", false, false, []string{"general", "hooks"}, false, true, false, false},
		{"collapsed sidebar is restored after leaving settings", false, false, []string{"general", ""}, false, false, false, false},
		{"open sidebar is kept after leaving settings", false, true, []string{"general", ""}, false, true, false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.preferencesPath = filepath.Join(t.TempDir(), "preferences.json")
			d.preferences.Workspace.Right = kit.DockState{Open: tt.dockOpen, ActivePanel: panelAgent}
			d.preferences.Workspace.SidebarOpen = tt.sidebarOpen
			for _, page := range tt.pages {
				d.navigate(page)
			}
			if got := d.preferences.Workspace.Right.Open; got != tt.wantDockOpen {
				t.Fatalf("right dock open = %v, want %v", got, tt.wantDockOpen)
			}
			if got := d.preferences.Workspace.SidebarOpen; got != tt.wantSidebarOpen {
				t.Fatalf("sidebar open = %v, want %v", got, tt.wantSidebarOpen)
			}
			if err := d.savePreferences(); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(d.preferencesPath)
			if err != nil {
				t.Fatal(err)
			}
			var saved preferences
			if err := json.Unmarshal(data, &saved); err != nil {
				t.Fatal(err)
			}
			if saved.Workspace.Right.Open != tt.wantSavedDock || saved.Workspace.SidebarOpen != tt.wantSavedSidebar {
				t.Fatalf("saved dock open = %v sidebar open = %v", saved.Workspace.Right.Open, saved.Workspace.SidebarOpen)
			}
		})
	}
}

// TestSettingsDrawerInNarrowWindow 检查窄窗口里侧栏是抽屉：进入设置时抽屉带着设置导航打开，Esc 回到对话时抽屉收起；点导航项同样收起。
func TestSettingsDrawerInNarrowWindow(t *testing.T) {
	for _, tt := range []struct {
		name string
		exit func(d *Desktop, tester *ui.Tester)
	}{
		{"leave with the command", func(d *Desktop, tester *ui.Tester) { d.runCommand(commandSettings) }},
		{"pick a page", func(d *Desktop, tester *ui.Tester) {
			if err := tester.Click("模型服务"); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			tester := ui.NewTester(d.view, 680, 820)
			tester.SetLocale("zh-Hans")
			d.runCommand(commandSettings)
			tester.Frame()
			if !tester.HasText("模型服务") {
				t.Fatalf("settings navigation is not shown in the drawer: %q", tester.Texts())
			}
			tt.exit(d, tester)
			tester.Frame()
			if tester.HasText("Executor") {
				t.Fatalf("the drawer stayed open: %q", tester.Texts())
			}
		})
	}
}

// TestSettingsNavigation 检查设置打开时左侧栏换成设置导航，五页各自渲染页标题和内容，点导航切页，返回按钮和 Esc 回到对话。
func TestSettingsNavigation(t *testing.T) {
	// 1. 每页：侧栏是导航（没有对话列表），中间区是 SettingPage。
	for _, tt := range []struct {
		page  string
		title string
		want  string
	}{
		{"general", "通用", "完成时发送系统通知"},
		{"providers", "模型服务", "重载配置"},
		{"executors", "Executor", "新增 SSH"},
		{"hooks", "Hook", "来自 config.yaml，编辑后点重载配置"},
		{"skills", "Skill", "来自 config.yaml，编辑后点重载配置"},
	} {
		t.Run(tt.page, func(t *testing.T) {
			d := testDesktop()
			d.preferences.SidebarView = "time"
			d.timePage = &sidebarConversationPage{loaded: true, entries: []dao.ConversationListEntry{{Conversation: defs.Conversation{ID: "c1", Title: "侧栏对话"}}}}
			d.page = tt.page
			tester := ui.NewTester(d.view, 1280, 820)
			tester.SetLocale("zh-Hans")
			for _, text := range []string{"设置", "通用", "模型服务", "Executor", "Hook", "Skill", tt.want} {
				if !tester.HasText(text) {
					t.Fatalf("missing %q in %q", text, tester.Texts())
				}
			}
			if tester.HasText("侧栏对话") || tester.HasText("搜索对话") {
				t.Fatalf("conversation list still shown in settings: %q", tester.Texts())
			}
		})
	}
	// 2. 点导航切页；返回按钮、Esc 都回到对话并恢复对话列表。
	for _, leave := range []string{"back button", "escape"} {
		t.Run(leave, func(t *testing.T) {
			d := testDesktop()
			d.preferences.SidebarView = "time"
			d.timePage = &sidebarConversationPage{loaded: true, entries: []dao.ConversationListEntry{{Conversation: defs.Conversation{ID: "c1", Title: "侧栏对话"}}}}
			d.page = "general"
			tester := ui.NewTester(d.view, 1280, 820)
			tester.SetLocale("zh-Hans")
			if err := tester.Click("Hook"); err != nil || d.page != "hooks" {
				t.Fatalf("page = %q, %v", d.page, err)
			}
			if leave == "back button" {
				if err := tester.Click("返回对话"); err != nil {
					t.Fatal(err)
				}
			} else {
				tester.Key(0, ui.KeyEscape)
			}
			if d.page != "" {
				t.Fatalf("page = %q after leaving", d.page)
			}
			tester.Frame()
			if !tester.HasText("侧栏对话") {
				t.Fatalf("conversation list not restored: %q", tester.Texts())
			}
		})
	}
}

// TestGeneralSettings 检查通用页：外观分段和系统通知开关写进偏好；通知默认开启。
func TestGeneralSettings(t *testing.T) {
	d := testDesktop()
	if !d.preferences.NotifyOnFinish {
		t.Fatal("notifications are off by default")
	}
	d.navigate("general")
	tester := ui.NewTester(d.view, 1280, 820)
	tester.SetLocale("zh-Hans")
	// 开关在设置行右端：点标题所在行靠右的位置（侧栏 241 + 页边距 24 + 内容 672 - 行内边距 12 - 半个开关 18）。
	for _, tt := range []struct {
		name  string
		click func() error
		check func() bool
	}{
		{"dark", func() error { return tester.Click("深色") }, func() bool { return d.preferences.Theme == "dark" }},
		{"notification switch", func() error { return clickSettingSwitch(tester, "完成时发送系统通知") }, func() bool { return !d.preferences.NotifyOnFinish }},
	} {
		if err := tt.click(); err != nil {
			t.Fatal(err)
		}
		if !tt.check() {
			t.Fatalf("%s did not update the preferences: %+v", tt.name, d.preferences)
		}
	}
}

// TestGeneralSettingsControls 检查中英文通用页只显示现有外观和通知控件。
func TestGeneralSettingsControls(t *testing.T) {
	// 1. 渲染完整通用页并核对可交互控件。
	for _, tt := range []struct {
		language, locale, restore, notification, removed string
	}{
		{"zh-CN", "zh-Hans", "恢复默认外观", "完成时发送系统通知", "减少动画"},
		{"en", "en", "Restore appearance defaults", "Send a system notification when finished", "Reduce motion"},
	} {
		t.Run(tt.language, func(t *testing.T) {
			d := testDesktop()
			d.preferences.Language = tt.language
			d.navigate("general")
			tester := ui.NewTester(d.view, 1280, 1000)
			tester.SetLocale(tt.locale)
			for _, label := range []string{tt.restore, tt.notification} {
				if _, found := tester.Find(label); !found {
					t.Fatalf("missing setting %q", label)
				}
			}
			if _, found := tester.Find(tt.removed); found {
				t.Fatalf("removed setting is still available: %q", tt.removed)
			}
		})
	}
}

// clickSettingSwitch 点击标题所在设置行右端的开关。
func clickSettingSwitch(tester *ui.Tester, title string) error {
	rect, found := tester.Find(title)
	if !found {
		return fmt.Errorf("no row %q", title)
	}
	tester.ClickAt(907, rect.Y+rect.H/2)
	return nil
}

// TestExecutorSettingsSource 检查 Executor 页的来源徽标：local、openvaala、memory 是内置的，其余来自 config.yaml。
func TestExecutorSettingsSource(t *testing.T) {
	// 1. 每种 Executor 单独列一页，核对它的来源徽标。
	tests := []struct {
		name         string
		executorID   string
		wantSource   string
		wantNoSource string
	}{
		{name: "local", executorID: defs.LocalExecutorID, wantSource: "内置", wantNoSource: "config.yaml"},
		{name: "openvaala", executorID: config.BuiltinExecutorID, wantSource: "内置", wantNoSource: "config.yaml"},
		{name: "memory", executorID: defs.MemoryExecutorID, wantSource: "内置", wantNoSource: "config.yaml"},
		{name: "custom", executorID: "sandbox", wantSource: "config.yaml", wantNoSource: "内置"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.page = "executors"
			d.executors = []conversation.ExecutorDetails{{ID: tt.executorID}}
			tester := ui.NewTester(d.view, 1280, 820)
			tester.SetLocale("zh-Hans")
			if !slices.Contains(tester.Texts(), tt.wantSource) || slices.Contains(tester.Texts(), tt.wantNoSource) {
				t.Fatalf("texts = %q, want source %q and no %q", tester.Texts(), tt.wantSource, tt.wantNoSource)
			}
		})
	}
}

// TestSettingsItems 检查 Executor、Hook、Skill 页：一项一行，点开才显示详情，原始数据默认收起。
func TestSettingsItems(t *testing.T) {
	for _, tt := range []struct {
		page    string
		prepare func(d *Desktop)
		row     string
		detail  string
	}{
		{"executors", func(d *Desktop) {
			d.executors = []conversation.ExecutorDetails{{ID: "sandbox", Description: "第二个执行器", WorkspaceDirectory: "/work/sandbox"}}
		}, "sandbox", "/work/sandbox"},
		{"hooks", func(d *Desktop) {
			d.hooks = []*hook.HookInfo{{Key: "k", Event: "pre_tool_use", Matcher: "bash", Handler: "echo hi", TimeoutSeconds: 5, SourcePath: "/etc/hook.yaml"}}
		}, "pre_tool_use", "/etc/hook.yaml"},
		{"skills", func(d *Desktop) {
			d.configuredSkills = []skill.SkillInfo{{Name: "review", Description: "审查代码", Path: "/skills/review/SKILL.md", Executor: "local"}}
		}, "review", "/skills/review/SKILL.md"},
	} {
		t.Run(tt.page, func(t *testing.T) {
			d := testDesktop()
			d.page = tt.page
			tt.prepare(d)
			tester := ui.NewTester(d.view, 1280, 820)
			tester.SetLocale("zh-Hans")
			if tester.HasText(tt.detail) || tester.HasText("原始数据") {
				t.Fatalf("details shown before the row is opened: %q", tester.Texts())
			}
			if err := tester.Click(tt.row); err != nil {
				t.Fatal(err)
			}
			tester.Frame()
			if !tester.HasText(tt.detail) || !tester.HasText("原始数据") {
				t.Fatalf("details missing after opening the row: %q", tester.Texts())
			}
			if tester.HasText("\"name\"") && tt.page == "skills" {
				t.Fatal("raw data is expanded by default")
			}
		})
	}
}

// TestExecutorSettingsSSHForm 检查设置 → Executor 页的 SSH 列表、新增表单、~/.ssh/config 导入填充（弱依赖隐藏）与测试结果展示。
func TestExecutorSettingsSSHForm(t *testing.T) {
	// 1. 列表同时展示内置只读项和可编辑 SSH 项。
	d := testDesktop()
	d.page = "executors"
	d.executors = []conversation.ExecutorDetails{
		{ID: defs.LocalExecutorID, Kind: defs.ExecutorKindLocal, WorkspaceDirectory: "/home/coder"},
		{ID: "dev-box", Kind: defs.ExecutorKindSSH, Description: "Linux 编译机", WorkspaceDirectory: "/home/coder/workspace"},
	}
	d.executorConfigs = []defs.ExecutorConfig{{
		ID:                 "dev-box",
		Kind:               defs.ExecutorKindSSH,
		Description:        "Linux 编译机",
		WorkspaceDirectory: "/home/coder/workspace",
		SSH: &defs.SSHExecutorConfig{
			Address:      "coder@10.0.0.5:2222",
			IdentityFile: "~/.ssh/id_ed25519",
		},
	}}
	tester := ui.NewTester(d.view, 1280, 900)
	tester.SetLocale("zh-Hans")
	if !tester.HasText("SSH") || !tester.HasText("新增 SSH") {
		t.Fatalf("missing SSH badge or add button in %q", tester.Texts())
	}

	// 2. 点击「新增 SSH」进入表单；~/.ssh/config 为空时隐藏导入行（弱依赖），有主机时展示并可自动填入。
	if err := tester.Click("新增 SSH"); err != nil {
		t.Fatalf("click add ssh executor: %v", err)
	}
	tester.Frame()
	if tester.HasText("~/.ssh/config") {
		t.Fatalf("import row should hide when sshConfigHosts is empty: %q", tester.Texts())
	}
	d.sshConfigHosts = []defs.SSHConfigHost{{
		Alias:        "gpu-box",
		Address:      "root@gpu.vaala.dev:2222",
		IdentityFile: "~/.ssh/id_gpu",
	}}
	tester.Frame()
	if !tester.HasText("~/.ssh/config") {
		t.Fatalf("import row missing when sshConfigHosts present: %q", tester.Texts())
	}
	d.applySSHConfigHost("gpu-box")
	if d.executorDraft.ID != "gpu-box" || d.executorDraft.Address != "root@gpu.vaala.dev:2222" || d.executorDraft.IdentityFile != "~/.ssh/id_gpu" {
		t.Fatalf("applySSHConfigHost() draft = %+v", d.executorDraft)
	}

	// 3. 测试通过反馈在表单原位展示；点已有 SSH 项进入编辑态后底部出现删除按钮。
	d.executorTestSuccess = "/home/coder/workspace"
	tester.Frame()
	if !tester.HasText("已连接：/home/coder/workspace") {
		t.Fatalf("test success message missing in %q", tester.Texts())
	}
	d.executorDraft = nil
	d.executorBaseline = nil
	d.openExecutor(d.executorConfigs[0], "dev-box")
	tester.Frame()
	if !tester.HasText("删除") {
		t.Fatalf("delete button missing in edit mode: %q", tester.Texts())
	}
}

// TestKeyValueRowDeletion 删除中间行后继续输入，应修改下一行并保留其值。
func TestKeyValueRowDeletion(t *testing.T) {
	for _, tt := range []struct{ page, addLabel string }{{"agents", "agent.add.env"}, {"providers", "add.header"}} {
		t.Run(tt.page, func(t *testing.T) {
			d := testDesktop()
			d.navigate(tt.page)
			values := map[string]string{"alpha": "1", "bravo": "2", "charlie": "3"}
			if tt.page == "agents" {
				d.setAgentDraft(defs.AgentConfig{Name: "external", Type: defs.AgentTypeACP, ACP: &defs.ACPCommand{Env: values}}, "external")
			} else {
				d.providerDraft = providerToDraft(defs.ProviderConfig{ID: "test", Headers: values})
			}
			tester := ui.NewTester(d.view, 1280, 1600)
			if err := tester.Click(d.t("header.value")); err != nil {
				t.Fatal(err)
			}
			// 从第一行的值移到第二行的删除按钮，再直接键入新名称。
			for range 4 {
				tester.Key(0, ui.KeyTab)
			}
			tester.Key(0, ui.KeyEnter)
			tester.Key(ui.Cmd, ui.KeyA)
			tester.Type("renamed")
			var rows []*keyValueDraft
			if tt.page == "agents" {
				rows = d.agentDraft.env
			} else {
				rows = d.providerDraft.Headers
			}
			if got := keyValueMap(rows); len(rows) != 2 || got["alpha"] != "1" || got["renamed"] != "3" {
				t.Fatalf("rows after deleting bravo: %+v", got)
			}
			// 删掉现在的末行，焦点应落在添加按钮上。
			tester.Key(0, ui.KeyTab)
			tester.Key(0, ui.KeyTab)
			tester.Key(0, ui.KeyEnter)
			if !tester.Focused(d.t(tt.addLabel)) {
				t.Fatalf("expected focus on %s after removing the last row", d.t(tt.addLabel))
			}
		})
	}
}

// settingsModelClient 将设置更新后的目录返回给实际请求的 Session。
type settingsModelClient struct{ sidebarReleaseClient }

func (*settingsModelClient) SetAgent(context.Context, defs.AgentConfig) (runtime.SetDefinitionsResult, error) {
	return runtime.SetDefinitionsResult{}, nil
}
func (*settingsModelClient) SetProvider(context.Context, defs.ProviderConfig, defs.ModelRef) (runtime.SetDefinitionsResult, error) {
	return runtime.SetDefinitionsResult{}, nil
}
func (*settingsModelClient) ReloadConfig(context.Context) (runtime.SetDefinitionsResult, error) {
	return runtime.SetDefinitionsResult{}, nil
}
func (*settingsModelClient) ListProviders(context.Context) ([]defs.ProviderConfig, defs.ModelRef, defs.ModelDefaults, error) {
	return nil, defs.ModelRef{}, defs.ModelDefaults{}, nil
}
func (*settingsModelClient) ListModels(_ context.Context, r *runtime.ListModelsRequest) (runtime.ModelList, error) {
	return runtime.ModelList{Models: []*defs.ModelDefinition{{DisplayName: "new for " + string(r.SessionID)}}}, nil
}

// TestSettingsRefreshRootModels 在子标签进入设置保存或重载，回主标签后看到更新的目录。
func TestSettingsRefreshRootModels(t *testing.T) {
	for _, action := range []string{"provider", "agent", "configuration"} {
		t.Run(action, func(t *testing.T) {
			d := testDesktop()
			openIdleConversation(d, "")
			d.workspace.sessionInfos[0].Session.AgentName = "main"
			d.openSessionTab(d.workspace, d.workspace.layout, "review")
			win := &testUpdateWindow{&mygo.Window{}, make(chan func(), 16)}
			d.window = win
			d.client = &settingsModelClient{}
			switch action {
			case "provider":
				d.providerDraft = providerToDraft(defs.ProviderConfig{ID: "p", Protocol: "openai_chat", BaseURL: "https://example.org"})
				d.saveProvider()
			case "agent":
				d.setAgentDraft(defs.AgentConfig{Name: "main"}, "main")
				d.saveAgentSettings(d.agentDraft)
			default:
				d.reloadConfiguration()
			}
			for range 2 {
				d.tasks.Wait()
				win.dispatch()
			}
			d.openSessionTab(d.workspace, d.workspace.layout, "root")
			models := d.getSelectedSessionTab().composer.models.Models
			if len(models) != 1 || models[0].DisplayName != "new for root" {
				t.Fatalf("根标签模型目录：%v", models)
			}
		})
	}
}

// TestDeleteBackgroundWorkspace 删除离开的会话后退出不再提示该会话的草稿，失败时保留草稿和布局。
func TestDeleteBackgroundWorkspace(t *testing.T) {
	for _, failed := range []bool{false, true} {
		t.Run(fmt.Sprint("failed=", failed), func(t *testing.T) {
			d := testDesktop()
			server := d.serverConnection
			openIdleConversation(d, "")
			a := d.workspace
			d.displayConversation(a, server)
			a.getRootSessionTab().composer.draft = &conversationDraft{Content: replaceDraftText(nil, "draft")}
			b := newDesktopConversation(readingTarget{server: server, ConversationID: "B", SessionID: "root-B"}, defs.Conversation{ID: "B", RootSessionID: "root-B"})
			d.displayConversation(b, server)
			d.preferencesPath = filepath.Join(t.TempDir(), "preferences.json")
			if err := d.savePreferences(); err != nil {
				t.Fatal(err)
			}
			var err error
			if failed {
				err = fmt.Errorf("delete failed")
			}
			d.handleConfirmationWriteResult(server, confirmation{Kind: "delete-conversation", Conversation: a.record, Server: server}, 0, 0, err)
			if d.isUnsavedWorkPresent() != failed {
				t.Fatal("退出时草稿状态不对")
			}
			restored := testDesktop()
			restored.preferencesPath = d.preferencesPath
			if err := restored.loadPreferences(); err != nil {
				t.Fatal(err)
			}
			_, ok := restored.preferences.ConversationLayouts[server.serverID][a.record.ID]
			if ok != failed {
				t.Fatal("磁盘布局状态不对")
			}
		})
	}
}
