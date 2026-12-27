package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/VaalaCat/mygo"
	"github.com/VaalaCat/mygo-kit"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/agent"
	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/dao"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/hook"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/skill"
)

// TestSkillSettingsSwitchInset 检查全局 Skill 在不同页面宽度和文字长度下的开关留白。
func TestSkillSettingsSwitchInset(t *testing.T) {
	for _, tt := range []struct {
		name  string
		width int
		info  skill.SkillInfo
	}{
		{"regular row", 1280, skill.SkillInfo{Name: "review", Description: "Review changes", Executor: "local"}},
		{"long text and source", 900, skill.SkillInfo{Name: strings.Repeat("review-", 20), Description: strings.Repeat("Review changes ", 30), Executor: strings.Repeat("remote-executor-", 30)}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.preferences.Language = "en"
			d.page = "skills"
			d.configuredSkills = []skill.SkillInfo{tt.info}
			ui.TakeTurn(t)
			tester := ui.NewTester(d.view, float32(tt.width), 820)
			tester.Frame()

			row, found := tester.Find(tt.info.Name)
			track, ok := tester.Find("Enable " + tt.info.Name)
			if !found || !ok || track.W != 36 || track.X != row.X+row.W+13 || track.X+track.W != min(row.X+688, float32(tt.width)-d.preferences.Workspace.Right.Size-16)-12 {
				t.Fatalf("技能开关未对齐分组右侧：%v %v", row, track)
			}
		})
	}
}

// TestSettingsReloadButton 检查设置顶栏的重载操作常态无框，悬停时有反馈。
func TestSettingsReloadButton(t *testing.T) {
	for _, preset := range kit.StylePresets() {
		t.Run(preset.ID, func(t *testing.T) {
			d := testDesktop()
			d.preferences.Language = "en"
			d.preferences.Style = preset.ID
			d.client = &settingsModelClient{}
			d.page = "skills"
			ui.TakeTurn(t)
			tester := ui.NewTester(d.view, 1000, 640)
			tester.Frame()
			button, ok := tester.Find(d.t("reload.configuration"))
			if !ok {
				t.Fatal("missing reload configuration button")
			}
			x, y := int(button.X), int(button.Y+button.H/2)
			background := tester.Image().RGBAAt(x-1, y)
			for _, dx := range []int{0, 2} {
				if got := tester.Image().RGBAAt(x+dx, y); got != background {
					t.Errorf("resting reload button pixel %d = %v, want top bar background %v", dx, got, background)
				}
			}
			tester.MoveTo(ui.Point{X: button.X + button.W/2, Y: float32(y)})
			if tester.Image().RGBAAt(x+2, y) == background {
				t.Error("hover did not paint the reload button")
			}
		})
	}
}

// assertSkillSwitchCardInset 测量开关和实际绘制的卡片右边线之间的留白。
func assertSkillSwitchCardInset(t *testing.T, tester *ui.Tester, name string) ui.Rect {
	t.Helper()
	// 1. 开关保留完整轨道宽度，且不与文字区域相交。
	row, foundRow := tester.Find(name)
	track, foundTrack := tester.Find("Enable " + name)
	if !foundRow || !foundTrack || track.W != 36 || track.X < row.X+row.W {
		t.Fatalf("row %v (found %t), switch %v (found %t), want a separate 36pt switch", row, foundRow, track, foundTrack)
	}
	// 2. 沿轨道中线测量空白，下一像素必须是卡片边线。
	img := tester.Image()
	right, y := int(track.X+track.W), int(track.Y+track.H/2)
	background := img.RGBAAt(right, y)
	if img.RGBAAt(right-1, y) == background {
		t.Fatal("switch track is not visible at its right edge")
	}
	for x := right; x <= right+12; x++ {
		if (img.RGBAAt(x, y) == background) != (x < right+12) {
			t.Fatalf("card border does not start 12pt after the switch: switch right %d, unexpected pixel at %d", right, x)
		}
	}
	return track
}

// TestSettingsNavigationBackInset 检查设置导航顶栏内返回按钮的对齐和留白。
func TestSettingsNavigationBackInset(t *testing.T) {
	for _, tt := range []struct {
		language, back, firstPage string
	}{
		{"en", "Back to conversations", "General"},
		{"zh-CN", "返回对话", "通用"},
	} {
		t.Run(tt.language, func(t *testing.T) {
			d := testDesktop()
			d.preferences.Language = tt.language
			d.page = "general"
			ui.TakeTurn(t)
			tester := ui.NewTester(func() { d.applyAppearance(); d.settingsNavView() }, 240, 320)
			button, foundButton := tester.Find(tt.back)
			nav, foundNav := tester.Find(tt.firstPage)
			if !foundButton || !foundNav {
				t.Fatalf("missing back button or first navigation row: %v", tester.Texts())
			}
			left, top, bottom := button.X-nav.X, button.Y, nav.Y-button.Y-button.H
			if left != 12 || top != 10 || bottom != 10 {
				t.Fatalf("back button left/top/bottom insets = %g/%g/%gpt, want 12/10/10pt", left, top, bottom)
			}
		})
	}
}

type skillSettingsTestClient struct {
	runtimeclient.Client
	listSkills func(runtimeclient.GetSkillsRequest) []skill.SkillInfo
	saveSkill  func(runtimeprotocol.SetSkillDisabledParams) (runtime.SetDefinitionsResult, error)
}

func (c *skillSettingsTestClient) GetSkills(_ context.Context, request *runtimeclient.GetSkillsRequest) ([]skill.SkillInfo, error) {
	return c.listSkills(*request), nil
}

func (c *skillSettingsTestClient) SetSkillDisabled(_ context.Context, name string, disabled bool) (runtime.SetDefinitionsResult, error) {
	return c.saveSkill(runtimeprotocol.SetSkillDisabledParams{Name: name, Disabled: disabled})
}

// TestSkillSettingsToggle 检查全局页的查询、保存、写入期间防重和失败重试。
func TestSkillSettingsToggle(t *testing.T) {
	for _, tt := range []struct {
		name            string
		initialDisabled bool
		writeErr        error
	}{
		{"disable", false, nil},
		{"failed enable", true, errors.New("skill configuration is read-only")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.preferences.Language = "en"
			win := &testUpdateWindow{updates: make(chan func(), 8)}
			d.window = win
			d.skillsAgent = "reviewer"
			var reads []runtimeclient.GetSkillsRequest
			var writes []runtimeprotocol.SetSkillDisabledParams
			disabled := tt.initialDisabled
			d.client = &skillSettingsTestClient{
				listSkills: func(request runtimeclient.GetSkillsRequest) []skill.SkillInfo {
					reads = append(reads, request)
					return []skill.SkillInfo{{Name: "review", Disabled: disabled}}
				},
				saveSkill: func(request runtimeprotocol.SetSkillDisabledParams) (runtime.SetDefinitionsResult, error) {
					writes = append(writes, request)
					if tt.writeErr == nil {
						disabled = request.Disabled
					}
					return runtime.SetDefinitionsResult{}, tt.writeErr
				},
			}
			d.navigate("skills")
			d.tasks.Wait()
			win.dispatch()
			ui.TakeTurn(t)
			tester := ui.NewTester(d.view, 1280, 820)
			tester.Frame()
			click := func() {
				t.Helper()
				if err := tester.Click("Enable review"); err != nil {
					t.Fatal(err)
				}
				d.tasks.Wait()
			}
			if err := tester.Click("review"); err != nil {
				t.Fatal(err)
			}
			if !tester.HasText(d.t("skill.path")) || len(writes) != 0 {
				t.Fatal("detail click wrote to skill configuration")
			}
			tester.Key(0, ui.KeyBack)
			click()
			click()
			if tester.HasText(d.t("skill.path")) {
				t.Fatal("switch click opened details")
			}
			wantWrite := runtimeprotocol.SetSkillDisabledParams{Name: "review", Disabled: !tt.initialDisabled}
			if !slices.Equal(writes, []runtimeprotocol.SetSkillDisabledParams{wantWrite}) {
				t.Fatalf("setDisabled calls while saving = %+v, want one %+v", writes, wantWrite)
			}
			win.dispatch()
			d.tasks.Wait()
			win.dispatch()
			tester.Frame()
			if tt.writeErr != nil {
				if !tester.HasText(tt.writeErr.Error()) {
					t.Fatalf("write error missing: %q", tester.Texts())
				}
				tester.MoveTo(ui.Point{X: 20, Y: 600})
				tester.Advance(10 * time.Second)
				click()
				if !slices.Equal(writes, []runtimeprotocol.SetSkillDisabledParams{wantWrite, wantWrite}) {
					t.Fatalf("failed write changed the switch state: %+v", writes)
				}
			} else if len(reads) != 2 {
				t.Fatalf("expected the global list to refresh after writing, reads = %+v", reads)
			}
			for _, request := range reads {
				if !request.IncludeDisabled || request.AgentName != "reviewer" || request.ConversationID != "" {
					t.Fatalf("wrong global skill/list request: %+v", request)
				}
			}
		})
	}
}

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
			ui.TakeTurn(t)
			tester := ui.NewTester(func() {
				d.applyAppearance()
				d.sidebarView()
				d.confirmationView()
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
			d.sidebarChanged.Notify()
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
			ui.TakeTurn(t)
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.generalSettingsView() })
			}, 760, 1280)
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
			ui.TakeTurn(t)
			tester := ui.NewTester(d.view, 680, 820)
			tester.SetLocale("zh-Hans")
			tester.Frame()
			d.runCommand(commandSettings)
			tester.Advance(time.Second)
			if !tester.HasText("模型服务") {
				t.Fatalf("settings navigation is not shown in the drawer: %q", tester.Texts())
			}
			tt.exit(d, tester)
			tester.Advance(time.Second)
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
		{"executors", "Executor", "新增"},
		{"hooks", "Hook", "没有配置 Hook"},
		{"skills", "Skill", "没有可用的 Skill"},
	} {
		t.Run(tt.page, func(t *testing.T) {
			d := testDesktop()
			d.preferences.SidebarView = "time"
			d.timePage = &sidebarConversationPage{loaded: true, entries: []dao.ConversationListEntry{{Conversation: defs.Conversation{ID: "c1", Title: "侧栏对话"}}}}
			d.page = tt.page
			ui.TakeTurn(t)
			tester := ui.NewTester(d.view, 1280, 820)
			tester.SetLocale("zh-Hans")
			tester.Frame()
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
			ui.TakeTurn(t)
			tester := ui.NewTester(d.view, 1280, 820)
			tester.SetLocale("zh-Hans")
			tester.Frame()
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

// TestGeneralSettingsAppearance 检查下拉独立即时生效，设置落盘后可在新窗口恢复。
func TestGeneralSettingsAppearance(t *testing.T) {
	for _, tt := range []struct {
		language, locale                           string
		modeTrigger, styleTrigger, paletteTrigger  string
		followSystem, defaultStyle, defaultPalette string
		dark, floating, sharp, crimson             string
	}{
		{"en", "en", "Color mode", "Appearance style", "Color scheme", "System", "Workbench (default)", "One (default)", "Dark", "Floating", "Sharp", "Crimson"},
		{"zh-CN", "zh-Hans", "明暗模式", "外观样式", "配色方案", "跟随系统", "工作台（默认）", "One（默认）", "深色", "浮卡", "Sharp", "绯红"},
	} {
		t.Run(tt.language, func(t *testing.T) {
			d := testDesktop()
			d.preferences.Language = tt.language
			d.preferences.BodyFont = "Noto Serif"
			d.preferences.TitleFont = kit.FontSans
			d.preferencesPath = filepath.Join(t.TempDir(), "preferences.json")
			delete(d.translations[tt.language], "style.sharp")
			d.navigate("general")
			var applied kit.Theme
			ui.TakeTurn(t)
			tester := ui.NewTester(func() {
				d.themed(func() { applied = kit.GetTheme(); d.workspaceView() })
			}, 1280, 1250)
			tester.SetLocale(tt.locale)
			// 1. 更改其中一项，其他两项保留；当前窗口和重新载入的偏好一致。
			for _, selection := range []struct {
				trigger, option, mode, style, palette string
			}{
				{tt.defaultStyle, tt.floating, "system", "floating", "one"},
				{tt.defaultPalette, tt.crimson, "system", "floating", "crimson"},
				{tt.followSystem, tt.dark, "dark", "floating", "crimson"},
				{tt.floating, tt.sharp, "dark", "sharp", "crimson"},
			} {
				if err := tester.Click(selection.trigger); err != nil {
					t.Fatal(err)
				}
				if err := tester.Click(selection.option); err != nil {
					t.Fatalf("select %s: %v; visible: %v", selection.option, err, tester.Texts())
				}
				tester.Frame()
				want, _ := kit.BuildTheme(selection.style, selection.palette, selection.mode == "dark", kit.ThemeOptions{TerminalSize: 13})
				want.Typography.Font = "Noto Serif"
				if applied != want {
					t.Fatalf("%s did not apply %s/%s/%s: prefs %s theme %v", selection.option, selection.style, selection.palette, selection.mode, d.preferences.Style, applied.Style.WorkspaceStyle)
				}
				reloaded := Desktop{preferencesPath: d.preferencesPath}
				if err := reloaded.loadPreferences(); err != nil {
					t.Fatal(err)
				}
				if p := reloaded.preferences; p.Style != selection.style || p.Palette != selection.palette || p.Language != tt.language || p.Theme != selection.mode {
					t.Fatalf("reloaded style=%q palette=%q language=%q mode=%q", p.Style, p.Palette, p.Language, p.Theme)
				}
			}
			// 2. 恢复三个外观项和字体，不改语言及通知。
			for _, label := range []string{tt.modeTrigger, tt.styleTrigger, tt.paletteTrigger} {
				if _, found := tester.Find(label); !found {
					t.Fatalf("missing setting %q", label)
				}
			}
			if err := tester.Click(d.t("restore.appearance.defaults")); err != nil {
				t.Fatal(err)
			}
			reloaded := Desktop{preferencesPath: d.preferencesPath}
			if err := reloaded.loadPreferences(); err != nil {
				t.Fatal(err)
			}
			for _, p := range []preferences{d.preferences, reloaded.preferences} {
				if p.Style != "workbench" || p.Palette != "one" || p.Theme != "system" || p.BodyFont != "" || p.TitleFont != "" || p.Language != tt.language || !p.NotifyOnFinish {
					t.Fatalf("restored preferences = %+v", p)
				}
			}
		})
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
			ui.TakeTurn(t)
			tester := ui.NewTester(d.view, 1280, 1350)
			tester.SetLocale(tt.locale)
			tester.Frame()
			for _, label := range []string{tt.restore, tt.notification} {
				if _, found := tester.Find(label); !found {
					t.Fatalf("missing setting %q", label)
				}
			}
			if _, found := tester.Find(tt.removed); found {
				t.Fatalf("removed setting is still available: %q", tt.removed)
			}
			if !d.preferences.NotifyOnFinish {
				t.Fatal("notifications are off by default")
			}
			if err := clickSettingSwitch(tester, tt.notification); err != nil {
				t.Fatal(err)
			}
			if d.preferences.NotifyOnFinish {
				t.Fatal("click did not turn off notifications")
			}
		})
	}
}

// clickSettingSwitch 点击标题所在设置行右端的开关。
func clickSettingSwitch(tester *ui.Tester, title string) error {
	control, found := tester.AccessByRole(ui.RoleSwitch, title)
	if !found {
		return fmt.Errorf("no switch %q", title)
	}
	tester.ClickAt(control.Bounds.Center())
	return nil
}

// TestSettingsItems 检查 Executor、Hook、Skill 页的详情高度过渡及独立的原始数据开关。
func TestSettingsItems(t *testing.T) {
	for _, tt := range []struct{ page, row, detail string }{
		{"hooks", "Stop", "/etc/hook.yaml"}, {"skills", "review", "/skills/review/SKILL.md"},
	} {
		t.Run(tt.page, func(t *testing.T) {
			d := testDesktop()
			d.page = tt.page
			d.hooks = []*hook.HookInfo{{Event: "Stop", Handler: "echo hi", TimeoutSeconds: 5, SourcePath: "/etc/hook.yaml"}}
			d.configuredSkills = []skill.SkillInfo{{Name: "review", Description: "审查代码", Path: "/skills/review/SKILL.md", Executor: "local"}}
			ui.TakeTurn(t)
			tester := ui.NewTester(d.view, 1280, 820)
			if tester.HasText(tt.detail) {
				t.Fatal("details shown before opening")
			}
			if err := tester.Click(tt.row); err != nil {
				t.Fatal(err)
			}
			if !tester.HasText(tt.detail) {
				t.Fatal(tester.Texts())
			}
			tester.Key(0, ui.KeyBack)
			if tester.HasText(tt.detail) || !tester.HasText(tt.row) {
				t.Fatal("back did not restore settings list")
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
		Desktop: &defs.DesktopConfig{VNCAddress: "127.0.0.1:5900", VNCPassword: "12345678"},
	}}
	ui.TakeTurn(t)
	tester := ui.NewTester(d.view, 1280, 900)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	if !tester.HasText("SSH") || !tester.HasText("新增") {
		t.Fatalf("missing SSH badge or add button in %q", tester.Texts())
	}

	// 2. 从新增菜单选择 SSH；只有读到主机时才显示导入行。
	for _, label := range []string{"新增", "通过 SSH 连接"} {
		if err := tester.Click(label); err != nil {
			t.Fatalf("click %s: %v", label, err)
		}
		tester.Frame()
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
	d.settingsChanged.Notify()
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
	d.settingsChanged.Notify()
	tester.Frame()
	if !tester.HasText("已连接：/home/coder/workspace") {
		t.Fatalf("test success message missing in %q", tester.Texts())
	}
	d.executorDraft = nil
	d.executorBaseline = nil
	d.openExecutor(d.executorConfigs[0], "dev-box")
	d.settingsChanged.Notify()
	tester.Frame()
	if !tester.HasText("删除") {
		t.Fatalf("delete button missing in edit mode: %q", tester.Texts())
	}
	if !tester.HasText("VNC 地址") || !tester.HasText("VNC 密码") {
		t.Fatal("VNC fields missing in SSH form")
	}
	client := &executorSettingsClient{saved: make(chan defs.ExecutorConfig, 1)}
	d.client = client
	d.executorDraft.Description = "Updated description"
	d.saveExecutor()
	select {
	case saved := <-client.saved:
		if saved.Description != "Updated description" || saved.Desktop == nil || *saved.Desktop != *d.executorConfigs[0].Desktop {
			t.Fatal("editing the description did not preserve the VNC configuration")
		}
	case <-time.After(time.Second):
		t.Fatal("SSH save did not submit a configuration")
	}
}

type executorSettingsClient struct {
	runtimeclient.Client
	saved chan defs.ExecutorConfig
}

func (c *executorSettingsClient) SetExecutor(_ context.Context, cfg defs.ExecutorConfig) (runtime.SetDefinitionsResult, error) {
	c.saved <- cfg
	return runtime.SetDefinitionsResult{}, nil
}

// TestKeyValueRowDeletion 删除中间行后继续输入，应修改下一行并保留其值。
func TestKeyValueRowDeletion(t *testing.T) {
	for _, tt := range []struct{ page, subpage, addLabel string }{{"agents", "agent.env", "agent.add.env"}, {"providers", "provider.section.headers", "add.header"}} {
		t.Run(tt.page, func(t *testing.T) {
			d := testDesktop()
			d.navigate(tt.page)
			values := map[string]string{"alpha": "1", "bravo": "2", "charlie": "3"}
			if tt.page == "agents" {
				d.setAgentDraft(defs.AgentConfig{Name: "external", Type: defs.AgentTypeACP, ACP: &defs.ACPCommand{Env: values}}, "external")
			} else {
				d.providerDraft = providerToDraft(defs.ProviderConfig{ID: "test", Headers: values})
			}
			ui.TakeTurn(t)
			tester := ui.NewTester(d.view, 1280, 1600)
			tester.Frame()
			if err := tester.Click(d.t(tt.subpage)); err != nil {
				t.Fatal(err)
			}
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

// settingsModelClient 将设置更新后的目录返回给实际请求的 Agent。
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
	return runtime.ModelList{Models: []*defs.ModelDefinition{{DisplayName: "new for " + r.AgentName}}}, nil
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
			models := d.getSelectedSessionTab().models.Models
			if len(models) != 1 || models[0].DisplayName != "new for main" {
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

// TestSettingsNewDraft 检查新增草稿的撤销和保存按钮，返回后恢复列表。
func TestSettingsNewDraft(t *testing.T) {
	for _, tc := range []struct{ page, field string }{{"providers", "provider.id"}, {"agents", "agent.name"}} {
		t.Run(tc.page, func(t *testing.T) {
			d := testDesktop()
			d.page = tc.page
			d.catalogRequested = true
			d.client = &settingsModelClient{}
			ui.TakeTurn(t)
			uiTest := ui.NewTester(d.view, 1280, 920)
			if err := uiTest.Click(d.t("settings.add")); err != nil {
				t.Fatal(err)
			}
			if uiTest.HasText(d.t("revert")) || !uiTest.HasText(d.t("save")) {
				t.Fatal(uiTest.Texts())
			}
			input, ok := uiTest.AccessByRole(ui.RoleTextField, d.t(tc.field))
			if !ok {
				t.Fatal(uiTest.Texts())
			}
			uiTest.ClickAt(input.Bounds.Center())
			uiTest.Type("new-name")
			uiTest.Frame()
			if !uiTest.HasText(d.t("revert")) {
				t.Fatal("edited form did not show undo")
			}
			if err := uiTest.Click(d.t("revert")); err != nil {
				t.Fatal(err)
			}
			if uiTest.HasText(d.t("revert")) || uiTest.HasText("new-name") {
				t.Fatal("revert did not clear draft changes")
			}
			uiTest.Key(0, ui.KeyBack)
			if !uiTest.HasText(d.t("settings.add")) || d.confirmOpen {
				t.Fatal("clean draft did not close")
			}
		})
	}
}

type settingsEditorTestClient struct {
	settingsModelClient
	agent     defs.AgentConfig
	providers []defs.ProviderConfig
	model     defs.ModelRef
}

func (c *settingsEditorTestClient) GetAgent(context.Context, string) (defs.AgentConfig, error) {
	return c.agent, nil
}
func (c *settingsEditorTestClient) ListAgents(context.Context) ([]runtime.AgentInfo, error) {
	return []runtime.AgentInfo{{Name: c.agent.Name, Type: c.agent.Type}}, nil
}
func (c *settingsEditorTestClient) ListAgentPresets(context.Context) ([]agent.AgentPreset, error) {
	return nil, nil
}
func (c *settingsEditorTestClient) SetAgent(_ context.Context, v defs.AgentConfig) (runtime.SetDefinitionsResult, error) {
	c.agent = v
	return runtime.SetDefinitionsResult{}, nil
}
func (c *settingsEditorTestClient) SetProvider(_ context.Context, v defs.ProviderConfig, ref defs.ModelRef) (runtime.SetDefinitionsResult, error) {
	c.providers = []defs.ProviderConfig{v}
	if ref.ProviderID != "" {
		c.model = ref
	}
	return runtime.SetDefinitionsResult{}, nil
}
func (c *settingsEditorTestClient) SetDefaultModel(_ context.Context, ref defs.ModelRef) (runtime.SetDefinitionsResult, error) {
	c.model = ref
	return runtime.SetDefinitionsResult{}, nil
}
func (c *settingsEditorTestClient) ListProviders(context.Context) ([]defs.ProviderConfig, defs.ModelRef, defs.ModelDefaults, error) {
	return c.providers, c.model, defs.ModelDefaults{}, nil
}

// TestSettingsEditors 从列表编辑子页，返回保留草稿，提交后停在编辑页或子页。
func TestSettingsEditors(t *testing.T) {
	for _, tc := range []struct{ page, title, subpage, field, value string }{
		{"providers", "models", "fast", "model.description", "Reasoning model"},
		{"agents", "review", "agent.env", "header.value", "/other"},
	} {
		t.Run(tc.page, func(t *testing.T) {
			d := testDesktop()
			d.page = tc.page
			win := &testUpdateWindow{updates: make(chan func(), 12)}
			d.window = win
			fixture := &settingsEditorTestClient{
				providers: []defs.ProviderConfig{{ID: "models", Protocol: "openai_chat", BaseURL: "https://example.test", Models: map[string]*defs.ProviderModelConfig{"fast": {}, "slow": {}}}}, model: defs.ModelRef{ProviderID: "models", ModelID: "slow"},
				agent: defs.AgentConfig{Name: "review", Type: defs.AgentTypeACP, MCPServers: defs.OptionalStringList{}, ACP: &defs.ACPCommand{Command: "agent", Env: map[string]string{"DIR": "/work"}}},
			}
			d.client = fixture
			d.agents = []runtime.AgentInfo{{Name: fixture.agent.Name, Type: fixture.agent.Type}}
			d.providers = fixture.providers
			d.defaultModel = fixture.model
			ui.TakeTurn(t)
			tt := ui.NewTester(d.view, 1280, 980)
			defer tt.Close()
			flush := func() {
				for range 4 {
					d.tasks.Wait()
					win.dispatch()
				}
				tt.Frame()
			}
			click := func(label string) {
				t.Helper()
				if err := tt.Click(label); err != nil {
					t.Fatal(err)
				}
				flush()
			}
			if tc.page == "providers" {
				click("models/slow")
				click("models/fast")
				if fixture.model.ModelID != "fast" || d.providerDraft != nil {
					t.Fatal("global default did not take effect in the list")
				}
			}
			click(tc.title)
			subpage := tc.subpage
			if tc.page == "agents" {
				subpage = d.t(subpage)
			}
			click(subpage)
			edit := func(value string) {
				t.Helper()
				input, ok := tt.AccessByRole(ui.RoleTextField, d.t(tc.field))
				if !ok {
					t.Fatal(tt.Texts())
				}
				tt.ClickAt(input.Bounds.Center())
				tt.Key(ui.Cmd, ui.KeyA)
				tt.Type(value)
				tt.Frame()
			}
			edit(tc.value)
			tt.Key(0, ui.KeyBack)
			tt.Frame()
			if d.confirmOpen || !tt.HasExactText(d.t("revert")) {
				t.Fatal("subpage back did not retain the draft")
			}
			click(subpage)
			click(d.t("save"))
			if !tt.HasExactText(subpage) || tt.HasExactText(d.t("revert")) {
				t.Fatal("save left the subpage or changed the baseline")
			}
			if tc.page == "providers" && fixture.providers[0].Models["fast"].Description != tc.value {
				t.Fatal("provider did not save the edited description")
			}
			if tc.page == "agents" && (fixture.agent.ACP.Env["DIR"] != tc.value || fixture.agent.MCPServers == nil || len(fixture.agent.MCPServers) != 0) {
				t.Fatal("agent did not save environment or lost explicit empty MCP selection")
			}
			edit("another")
			tt.Key(0, ui.KeyBack)
			tt.Frame()
			if d.confirmOpen {
				t.Fatal("subpage back asked to discard")
			}
			tt.Key(0, ui.KeyBack)
			tt.Frame()
			if !d.confirmOpen {
				t.Fatal("editor back did not ask to discard")
			}
		})
	}
}

func TestGeneralSettingsLinks(t *testing.T) {
	ui.TakeTurn(t)
	for _, language := range []string{"en", "zh-CN"} {
		t.Run(language, func(t *testing.T) {
			d := testDesktop()
			d.preferences.Language = language
			d.preferencesPath = filepath.Join(t.TempDir(), "preferences.json")
			d.navigate("general")
			tt := ui.NewTester(d.view, 1440, 900)
			defer tt.Close()
			for _, next := range []string{"workspace", "system", "ask"} {
				if err := tt.Click(d.t("links." + d.preferences.LinkOpenBehavior)); err != nil {
					t.Fatal(err)
				}
				if err := tt.Click(d.t("links." + next)); err != nil {
					t.Fatal(err)
				}
				loaded := testDesktop()
				loaded.preferencesPath = d.preferencesPath
				if err := loaded.loadPreferences(); err != nil || loaded.preferences.LinkOpenBehavior != next {
					t.Fatalf("got %s: %v", loaded.preferences.LinkOpenBehavior, err)
				}
			}
		})
	}
}

// TestFontSizePresets 从真实设置控件调整字号并在明暗间切换。
func TestFontSizePresets(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		touch bool
		sizes [5][3]int
	}{{true, [5][3]int{{13, 11, 8}, {14, 12, 9}, {15, 13, 10}, {17, 15, 12}, {19, 17, 14}}}, {false, [5][3]int{{12, 11, 11}, {13, 12, 12}, {14, 12, 13}, {16, 14, 15}, {18, 16, 17}}}} {
		t.Run(fmt.Sprint(tc.touch), func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = &tc.touch
			d.preferencesPath = filepath.Join(t.TempDir(), "preferences.json")
			d.preferences.Language = "zh-CN"
			tt := ui.NewTester(func() { d.themed(func() { ui.Column().Style(s.Width(s.Fill)).Children(d.generalSettingsView) }) }, 720, 1800)
			defer tt.Close()
			tt.Advance(time.Second)
			click := func(label string) {
				t.Helper()
				if err := tt.Click(label); err != nil {
					t.Fatal(err, tt.Texts())
				}
				tt.Advance(time.Second)
			}
			check := func(want [3]int) {
				t.Helper()
				for _, dark := range []bool{false, true} {
					theme := d.getAppearance(dark)
					ty := theme.Typography
					if theme.Touch != tc.touch || [3]int{int(ty.BodySize), int(ty.CodeSize), int(ty.TerminalSize)} != want {
						t.Fatal(want, ty)
					}
				}
			}
			choose := func(title, option string) {
				t.Helper()
				control, ok := tt.AccessByRole(ui.RolePopUpButton, title)
				if !ok {
					t.Fatalf("missing select %s", title)
				}
				tt.ClickAt(control.Bounds.Center())
				tt.Advance(time.Second)
				click(option)
			}
			for i, label := range []string{"极小", "小", "标准", "大", "特大"} {
				choose("预设", label)
				check(tc.sizes[i])
			}
			click("+")
			if !tt.HasText("已自定义") {
				t.Fatal(tt.Texts())
			}
			// 1. 按行点击加减按钮，达到下限后继续点击不降低。
			step := func(title, button string) {
				t.Helper()
				label, ok := tt.Find(title)
				if !ok {
					t.Fatal(tt.Texts())
				}
				for _, node := range tt.AccessAll() {
					box := node.UnclippedBounds
					cy := float32(box.Y + box.H/2)
					if node.Name == button && cy >= label.Y && cy <= label.Y+label.H {
						tt.ClickAt(ui.Point{X: float32(box.X + box.W/2), Y: cy})
						tt.Advance(time.Second)
						return
					}
				}
				t.Fatalf("missing %s for %s", button, title)
			}
			for range tc.sizes[4][2] - 3 {
				step(d.t("terminal"), "−")
			}
			step(d.t("fontsize.line"), "−")
			if d.preferences.LineSpacing != .9 {
				t.Fatal(d.preferences.LineSpacing)
			}
			step(d.t("fontsize.row"), "+")
			restored := testDesktop()
			restored.preferencesPath = d.preferencesPath
			if err := restored.loadPreferences(); err != nil || restored.preferences.RowDensity != 1 || restored.preferences.LineSpacing != .9 || restored.preferences.BodyFontSize != tc.sizes[4][0]+1 || restored.preferences.TerminalFontSize != 4 {
				t.Fatal(err, restored.preferences.RowDensity, restored.preferences.LineSpacing, restored.preferences.TerminalFontSize)
			}
			click("恢复默认")
			if d.preferences.LineSpacing != 0 || d.preferences.RowDensity != 0 || d.preferences.BodyFontSize != 0 || d.preferences.CodeFontSize != 0 || d.preferences.TerminalFontSize != 0 {
				t.Fatal("恢复字号和密度失败")
			}
			check(tc.sizes[2])
		})
	}
}

func TestAgentSaveKeepsLaterDraft(t *testing.T) {
	d := testDesktop()
	d.page = "agents"
	w := &testUpdateWindow{updates: make(chan func(), 16)}
	d.window = w
	cfg := defs.AgentConfig{Name: "sample", Type: defs.AgentTypeNative}
	c := &settingsEditorTestClient{agent: cfg}
	d.client = c
	d.serverConnection.client = c
	d.setAgentDraft(cfg, "sample")
	d.agentDraft.definition.Description = "submitted"
	d.saveAgentSettings(d.agentDraft)
	d.tasks.Wait()
	d.agentDraft.definition.Description = "later"
	w.dispatch()
	d.tasks.Wait()
	if d.agentDraft.definition.Description != "later" || d.agentBaseline.definition.Description != "submitted" || !d.isAgentDirty() {
		t.Fatal("save replaced later edit")
	}
}

func TestAgentCapabilitySelection(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct{ page, one, two string }{{"tools", "bash", "grep"}, {"skills", "demo-one", "demo-two"}, {"mcp", "docs", "search"}} {
		t.Run(tc.page, func(t *testing.T) {
			d := testDesktop()
			d.page = "agents"
			d.setAgentDraft(defs.AgentConfig{Name: "sample"}, "sample")
			d.agentSubpage = tc.page
			var request runtimeclient.GetSkillsRequest
			if tc.page == "skills" {
				w := &testUpdateWindow{updates: make(chan func(), 8)}
				d.window = w
				d.client = &skillSettingsTestClient{listSkills: func(r runtimeclient.GetSkillsRequest) []skill.SkillInfo {
					request = r
					return []skill.SkillInfo{{Name: "demo-one"}, {Name: "demo-two"}}
				}}
				d.loadAgentSettingsSkills()
				d.tasks.Wait()
				w.dispatch()
				d.client = nil
			}
			tt := ui.NewTester(d.view, 1280, 1200)
			defer tt.Close()
			check := func(label string, on, mixed bool) {
				t.Helper()
				got, ok := tt.AccessByRole(ui.RoleCheckBox, label)
				if !ok || got.Checked != on || got.Mixed != mixed {
					t.Fatalf("check %q = checked %v mixed %v: %+v", label, on, mixed, got)
				}
			}
			click := func(label string) {
				t.Helper()
				if err := tt.Click(label); err != nil {
					t.Fatal(err)
				}
			}
			all := d.t("settings.all")
			if tc.page == "mcp" {
				win := &testUpdateWindow{updates: make(chan func(), 12)}
				fixture := &settingsEditorTestClient{agent: defs.AgentConfig{Name: "sample", MCPServers: defs.OptionalStringList{tc.one}}}
				d.window, d.client = win, fixture
				d.setAgentDraft(fixture.agent, "sample")
				d.agentSubpage = ""
				d.settingsChanged.Notify()
				tt.Frame()
				click("MCP")
				check(all, false, true)
				click(tc.one)
				check(all, false, false)
				if !tt.HasText("不使用 MCP。") {
					t.Fatal(tt.Texts())
				}
				save := func(want string) {
					t.Helper()
					click(d.t("save"))
					for range 4 {
						d.tasks.Wait()
						win.dispatch()
					}
					tt.Frame()
					data, err := json.Marshal(fixture.agent)
					var fields map[string]json.RawMessage
					if err != nil || json.Unmarshal(data, &fields) != nil || string(fields["mcp_servers"]) != want {
						t.Fatalf("submitted mcp_servers = %s, want %q", fields["mcp_servers"], want)
					}
				}
				save(`[]`)
				click(d.t("agent.mcp.name"))
				tt.Type(tc.two)
				click(d.t("settings.add.item"))
				check(tc.two, true, false)
				click(tc.two)
				tt.Key(0, ui.KeyBack)
				click("MCP")
				check(tc.two, false, false)
				click(tc.two)
				check(all, false, true)
				save(`["search"]`)
				click(all)
				check(all, true, false)
				save("")
				return
			}
			check(all, true, false)
			check(tc.one, true, false)
			check(tc.two, true, false)
			click(tc.one)
			check(all, false, true)
			check(tc.one, false, false)
			check(tc.two, true, false)
			click(tc.one)
			if tc.page == "skills" {
				check(all, false, true)
				click(all)
				check(all, true, false)
			} else {
				check(all, true, false)
			}
			click(all)
			check(all, false, false)
			check(tc.one, false, false)
			check(tc.two, false, false)
			if save, ok := tt.AccessByRole(ui.RoleButton, d.t("save")); !ok || !save.Disabled || !tt.HasText(d.t("agent.select.at.least.one")) {
				t.Fatal("empty subset can be saved")
			}
			click(tc.two)
			check(all, false, true)
			click(tc.two)
			check(all, false, false)
			tt.Key(0, ui.KeyBack)
			tt.Frame()
			if !tt.HasExactText(d.t("settings.no.selection")) {
				t.Fatal(tt.Texts())
			}
			if tc.page == "skills" && (request.AgentName != "default" || !request.IncludeDisabled) {
				t.Fatalf("skill query %+v", request)
			}
		})
	}
}
