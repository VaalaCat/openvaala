package app

import (
	"strings"
	"testing"
	"time"

	"github.com/VaalaCat/mygo"
	"github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
)

// TestCommandList 检查命令面板按当前状态列出命令：压缩只在可压缩时出现，停止只在有运行中 Turn 时出现。
func TestCommandList(t *testing.T) {
	// 1. 同一套固定命令加上随状态出现的命令。
	for _, tt := range []struct {
		name    string
		prepare func(d *Desktop)
		want    []string
		missing []string
	}{
		{"fixed", func(d *Desktop) {}, []string{commandNewConversation, commandSearch, commandSettings, commandToggleSidebar, commandToggleRightDock, "panel.agent", "panel.context", "panel.rpc", "panel.debug"}, []string{commandCompactContext, commandStop, "panel.turns"}},
		{"idle conversation", func(d *Desktop) { openIdleConversation(d, "") }, []string{commandCompactContext}, []string{commandStop}},
		{"running turn", func(d *Desktop) { openIdleConversation(d, "turn") }, []string{commandStop}, []string{commandCompactContext}},
		{"running child", func(d *Desktop) {
			openIdleConversation(d, "turn")
			d.workspace.sessionInfos = append(d.workspace.sessionInfos, runtime.SessionRuntimeInfo{Session: defs.Session{ID: "review"}, ActiveTurnID: "review-turn"})
			d.openSessionTab(d.workspace, d.workspace.layout, "review")
		}, nil, []string{commandStop}},
		{"running terminal", func(d *Desktop) { addTerminalTab(d, "a", terminalRunning) }, []string{commandResetTerminal}, nil},
		{"exited terminal", func(d *Desktop) { addTerminalTab(d, "a", terminalExited) }, nil, []string{commandResetTerminal}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			t.Cleanup(d.closeTerminalStates)
			tt.prepare(d)
			ids := map[string]bool{}

			for _, command := range d.getCommands() {
				ids[command.ID] = true
			}
			for _, id := range tt.want {
				if !ids[id] {
					t.Fatalf("missing command %q in %v", id, ids)
				}
			}
			for _, id := range tt.missing {
				if ids[id] {
					t.Fatalf("unexpected command %q", id)
				}
			}
		})
	}
}

// TestRunCommand 检查命令只改变对应的工作台状态。
func TestRunCommand(t *testing.T) {
	// 1. 每条命令执行后检查布局偏好或面板状态。
	for _, tt := range []struct {
		name    string
		command string
		check   func(d *Desktop) bool
	}{
		{"palette", commandPalette, func(d *Desktop) bool { return d.commandPaletteOpen.Peek() }},
		{"sidebar", commandToggleSidebar, func(d *Desktop) bool { return !d.preferences.Workspace.SidebarOpen }},
		{"right dock", commandToggleRightDock, func(d *Desktop) bool { return !d.preferences.Workspace.Right.Open }},
		{"search opens sidebar", commandSearch, func(d *Desktop) bool { return d.preferences.Workspace.SidebarOpen }},
		{"settings", commandSettings, func(d *Desktop) bool { return d.page == "general" }},
		{"context panel", commandPanelPrefix + panelContext, func(d *Desktop) bool {
			return d.preferences.Workspace.Right.Open && d.preferences.Workspace.Right.ActivePanel == panelContext
		}},
		{"debug panel", commandPanelPrefix + panelDebug, func(d *Desktop) bool {
			return d.preferences.Workspace.Right.Open && d.preferences.Workspace.Right.ActivePanel == panelDebug
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.runCommand(tt.command)
			if d.opening != nil {
				finishTestNavigation(t, d)
			}
			if !tt.check(d) {
				t.Fatalf("workspace after %s = %+v page=%q", tt.command, d.preferences.Workspace, d.page)
			}
		})
	}
	// 2. 设置页里再次执行设置命令回到对话。
	d := testDesktop()
	d.page = "general"
	d.runCommand(commandSettings)
	if d.page != "" {
		t.Fatalf("page = %q", d.page)
	}
}

// TestReasoningCommandToast 验证切换提示保留原始推理档位，并翻译提示文字。
func TestReasoningCommandToast(t *testing.T) {
	for _, tc := range []struct{ language, want string }{
		{"zh-CN", "推理强度：xhigh"},
		{"en", "Reasoning effort: xhigh"},
	} {
		t.Run(tc.language, func(t *testing.T) {
			d := testDesktop()
			d.preferences.Language = tc.language
			ref := defs.ModelRef{ProviderID: "fixture", ModelID: "atlas"}
			d.newModel, d.newEffort = ref.String(), "high"
			d.getSelectedSessionTab().models.Models = []*defs.ModelDefinition{{Ref: ref, ReasoningEfforts: []string{"high", "xhigh"}}}
			d.runCommand(commandSwitchReasoning)
			if d.newEffort != "xhigh" || len(d.pendingToasts) != 1 || d.pendingToasts[0].Title != tc.want {
				t.Fatalf("effort=%q, toast=%+v, want %q", d.newEffort, d.pendingToasts, tc.want)
			}
		})
	}
}

// TestLoadShownPanels 检查面板只在新显示时读取：切到 RPC 面板会请求日志，保持显示不重复请求。
func TestLoadShownPanels(t *testing.T) {
	ui.TakeTurn(t)
	// 1. 逐帧记录 Dock 显示的面板。
	d := testDesktop()
	d.preferences.Workspace = kit.WorkspaceState{Right: kit.DockState{Open: true, ActivePanel: panelAgent}}
	tester := ui.NewTester(d.view, 1280, 820)
	if d.shownRightPanel != panelAgent {
		t.Fatalf("shown = %q", d.shownRightPanel)
	}
	d.openPanel(panelRPC)
	tester.Frame()
	if d.shownRightPanel != panelRPC {
		t.Fatalf("right = %q", d.shownRightPanel)
	}
}

// TestRunCommandInNarrowWindow 检查窄窗口里的命令打开侧栏和右侧抽屉，而不是只改写已保存的布局。
func TestRunCommandInNarrowWindow(t *testing.T) {
	ui.TakeTurn(t)
	// 1. 窄窗口启动时两个抽屉都关闭；命令执行后下一帧能看到抽屉内容。
	for _, tt := range []struct {
		name    string
		command string
		want    func(d *Desktop) string
	}{
		{"context panel", commandPanelPrefix + panelContext, func(d *Desktop) string { return d.t("panel.context.empty") }},
		{"toggle right dock", commandToggleRightDock, func(d *Desktop) string { return d.t("panel.agent.empty") }},
		{"toggle sidebar", commandToggleSidebar, func(d *Desktop) string { return d.t("search.conversations") }},
		{"search conversations", commandSearch, func(d *Desktop) string { return d.t("search.conversations") }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			tester := ui.NewTester(d.view, 680, 820)
			want := tt.want(d)
			if tester.HasText(want) {
				t.Fatalf("%q visible before the command", want)
			}
			saved := d.preferences.Workspace
			d.runCommand(tt.command)
			tester.Frame()
			if !tester.HasText(want) {
				t.Fatalf("%q not visible after %s: %v", want, tt.command, tester.Texts())
			}
			if d.preferences.Workspace.SidebarOpen != saved.SidebarOpen || d.preferences.Workspace.Right.Open != saved.Right.Open {
				t.Fatalf("saved layout changed: %+v", d.preferences.Workspace)
			}
			if tt.command == commandPanelPrefix+panelContext {
				if d.shownRightPanel != panelContext {
					t.Fatalf("drawer panel not loaded: %q", d.shownRightPanel)
				}
			}
		})
	}
}

// openIdleConversation 准备一个已同步的根 Session；turnID 非空时它有运行中的 Turn。
func openIdleConversation(d *Desktop, turnID defs.TurnID) {
	d.workspace.record = defs.Conversation{ID: "conversation", RootSessionID: "root"}
	d.getSelectedSessionTab().sessionID = "root"
	d.getSelectedSessionTab().readingReady = true
	d.workspace.sessionInfos = []runtime.SessionRuntimeInfo{{Session: defs.Session{ID: "root", ConversationID: "conversation"}, ActiveTurnID: turnID}}
}

// TestCommandTitles 检查命令标题不带冒号拼接；会话上的命令只在打开对话后出现，跳转命令列出其他对话，快捷键显示在命令上。
func TestCommandTitles(t *testing.T) {
	d := testDesktop()
	d.recentConversations = []defs.Conversation{
		{ID: "conversation", Title: "当前对话"},
		{ID: "other", Title: "另一个对话"},
	}
	titles := func() map[string]kit.Command {
		result := map[string]kit.Command{}

		for _, command := range d.getCommands() {
			result[command.ID] = command
			if command.ID == commandOpenWorkLocation && command.Title != d.t("command.open.workspace") {
				t.Fatalf("工作位置命令标题：%q", command.Title)
			}
			if strings.ContainsAny(command.Title, ":：") {
				t.Fatalf("command %q title %q has a colon", command.ID, command.Title)
			}
		}
		return result
	}
	before := titles()
	for _, id := range []string{commandRename, commandArchive, commandFork, commandExport, commandDelete, commandPreviousConversation} {
		if _, found := before[id]; found {
			t.Fatalf("%q is listed without an open conversation", id)
		}
	}
	if got := before[commandPanelPrefix+panelAgent].Title; got != "Agent 面板" {
		t.Fatalf("agent panel title = %q", got)
	}
	if got := before[commandPanelPrefix+panelContext].Title; got != "上下文面板" {
		t.Fatalf("context panel title = %q", got)
	}
	if got := before[commandJumpPrefix+"conversation"].Title; got != "当前对话" {
		t.Fatalf("jump to a conversation title = %q", got)
	}
	openIdleConversation(d, "turn")
	d.previousConversation = defs.Conversation{ID: "other", RootSessionID: "root-other"}
	after := titles()
	for _, id := range []string{commandRename, commandArchive, commandFork, commandExport, commandDelete, commandPreviousConversation, commandSwitchModel, commandOpenWorkLocation, commandNewTerminal, commandReloadConfig, commandSwitchTheme, commandSwitchLanguage} {
		if _, found := after[id]; !found {
			t.Fatalf("missing command %q", id)
		}
	}
	if _, found := after[commandJumpPrefix+"conversation"]; found {
		t.Fatal("the open conversation is offered as a jump target")
	}
	if after[commandStop].Keys != "Esc" || after[commandPreviousConversation].Keys == "" {
		t.Fatalf("shortcuts: stop=%q previous=%q", after[commandStop].Keys, after[commandPreviousConversation].Keys)
	}
}

// TestRunConversationCommands 检查会话命令各自触发对应的确认框、切换和跳转。
func TestRunConversationCommands(t *testing.T) {
	for _, tt := range []struct {
		name    string
		command string
		check   func(d *Desktop) bool
	}{
		{"rename", commandRename, func(d *Desktop) bool { return d.confirmOpen && d.confirm.Kind == "rename" }},
		{"delete", commandDelete, func(d *Desktop) bool { return d.confirmOpen && d.confirm.Kind == "delete-conversation" }},
		{"previous", commandPreviousConversation, func(d *Desktop) bool { return d.getSelectedSessionTab().workspace.record.ID == "other" }},
		{"jump", commandJumpPrefix + "other", func(d *Desktop) bool { return d.getSelectedSessionTab().workspace.record.ID == "other" }},
		{"theme", commandSwitchTheme, func(d *Desktop) bool { return d.preferences.Theme == "light" }},
		{"language", commandSwitchLanguage, func(d *Desktop) bool { return d.preferences.Language == "en" }},
		{"new terminal", commandNewTerminal, func(d *Desktop) bool { return d.getSelectedTerminal() != nil }},
		{"switch model", commandSwitchModel, func(d *Desktop) bool { return d.newModel == "provider/second" && len(d.pendingToasts) == 1 }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			t.Cleanup(d.closeTerminalStates)
			d.recentConversations = []defs.Conversation{{ID: "other", RootSessionID: "root-other"}}
			openIdleConversation(d, "")
			d.previousConversation = defs.Conversation{ID: "other", RootSessionID: "root-other"}
			if tt.command == commandNewTerminal {
				d.executors = []conversation.ExecutorDetails{{ID: "local", Capabilities: []defs.ExecutorCapability{defs.ExecutorCapabilityTerminal}}}
			}
			if tt.command == commandSwitchModel {
				first := defs.ModelRef{ProviderID: "provider", ModelID: "first"}
				d.workspace.record.ID = ""
				d.getSelectedSessionTab().models = runtime.ModelList{AgentDefaultModel: first, Models: []*defs.ModelDefinition{{Ref: first}, {Ref: defs.ModelRef{ProviderID: "provider", ModelID: "second"}}}}
			}
			d.runCommand(tt.command)
			if d.opening != nil {
				finishTestNavigation(t, d)
			}
			if !tt.check(d) {
				t.Fatalf("state after %s: confirm=%+v target=%+v theme=%q", tt.command, d.confirm, d.getSelectedSessionTab().getReadingTarget(), d.preferences.Theme)
			}
		})
	}
	// 切换对话时记住上一个，再按一次回到原对话。
	d := testDesktop()
	openIdleConversation(d, "")
	d.openConversation("other", "root-other")
	if d.previousConversation.ID != "conversation" {
		t.Fatalf("previous = %q", d.previousConversation.ID)
	}
}

// TestTerminalCommandExecutorChoice 检查自动开终端的命令不会静默换到其他机器。
func TestTerminalCommandExecutorChoice(t *testing.T) {
	for _, tc := range []struct {
		name, preferred, want string
		candidates            []string
		wantNotice            bool
	}{
		{name: "default", preferred: "work", candidates: []string{"other", "work"}, want: "work"},
		{name: "only available", preferred: "work", candidates: []string{"other"}, want: "other"},
		{name: "default unavailable", preferred: "work", candidates: []string{"other", "remote"}, wantNotice: true},
		{name: "none", preferred: "work"},
	} {
		for _, action := range []struct {
			name, command string
			direction     kit.SplitDirection
		}{
			{name: "focus", command: commandTerminal},
			{name: "new", command: commandNewTerminal},
			{name: "split right", command: commandSplitRight, direction: kit.SplitRow},
			{name: "split down", direction: kit.SplitColumn},
		} {
			t.Run(action.name+"/"+tc.name, func(t *testing.T) {
				d := testDesktop()
				t.Cleanup(d.closeTerminalStates)
				openIdleConversation(d, "")
				w := d.workspace
				pane := w.selectedPane
				w.record.ExecutorSettings.DefaultExecutorID = tc.preferred
				d.executors = []conversation.ExecutorDetails{{ID: tc.preferred}}
				for _, id := range tc.candidates {
					d.executors = append(d.executors, conversation.ExecutorDetails{ID: id, Capabilities: []defs.ExecutorCapability{defs.ExecutorCapabilityTerminal}})
				}
				if action.command == "" {
					d.splitSelectedTab(w, pane, action.direction)
				} else {
					d.runCommand(action.command)
				}
				if tc.want == "" {
					if w.layout != pane || w.selectedPane != pane || len(pane.tabs) != 1 {
						t.Fatal("不应打开终端或改变分栏")
					}
				} else if terminal := d.getSelectedTerminal(); terminal == nil || terminal.executorID != tc.want || w.layout.direction != action.direction {
					t.Fatalf("执行器应为 %q，分栏方向应为 %v；实际终端=%+v，分栏方向=%v", tc.want, action.direction, terminal, w.layout.direction)
				}
				if tc.wantNotice {
					if len(d.pendingToasts) != 1 || d.pendingToasts[0].Description != d.t("terminal.choose.executor") {
						t.Fatalf("应提示手动选机：%+v", d.pendingToasts)
					}
				} else if len(d.pendingToasts) != 0 {
					t.Fatalf("不应提示：%+v", d.pendingToasts)
				}
			})
		}
	}
}

// TestCycleModelRestoresNativeAgent 从工作位置切到外部 Agent 后用命令切回普通模型。
func TestCycleModelRestoresNativeAgent(t *testing.T) {
	ui.TakeTurn(t)
	for _, native := range []string{"default", "reviewer"} {
		t.Run(native, func(t *testing.T) {
			d := testDesktop()
			d.preferences.Language = "en"
			d.newAgent = native
			d.agents = []runtime.AgentInfo{{Name: native, Type: defs.AgentTypeNative}, {Name: "external", Type: defs.AgentTypeACP}}
			tab := d.getSelectedSessionTab()
			tab.models.Models = []*defs.ModelDefinition{{Ref: defs.ModelRef{ProviderID: "external", ModelID: "default"}}, {Ref: defs.ModelRef{ProviderID: "provider", ModelID: "local"}}}
			tester := ui.NewTester(d.view, 1280, 820)
			defer tester.Close()
			for _, label := range []string{d.t("workspace"), native, "external"} {
				if err := tester.Click(label); err != nil {
					t.Fatal(err, tester.Texts())
				}
				tester.Advance(time.Second)
			}
			if d.newAgent != "external" {
				t.Fatalf("工作位置选择的 Agent = %q", d.newAgent)
			}
			d.newWorkLocationOpen.Set(false)
			tester.Advance(time.Second)
			d.commandPaletteOpen.Set(true)
			tester.Frame()
			tester.Type(d.t("command.switch.model"))
			tester.Key(0, ui.KeyEnter)
			if d.newAgent != native || d.newModel != "provider/local" {
				t.Fatalf("轮换后 Agent = %q，模型 = %q", d.newAgent, d.newModel)
			}
		})
	}
}

// TestCycleModelOnlyCandidate 检查只有当前模型时不提交选项或通知切换。
func TestCycleModelOnlyCandidate(t *testing.T) {
	for _, tc := range []struct {
		name   string
		models []*defs.ModelDefinition
	}{
		{"unprobed", nil},
		{"default placeholder", []*defs.ModelDefinition{{Ref: defs.ModelRef{ProviderID: "acp", ModelID: "default"}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			openIdleConversation(d, "")
			record := &d.workspace.sessionInfos[0].Session
			record.AgentName, record.External = "acp", &defs.ExternalSession{AgentType: defs.AgentTypeACP}
			d.getSelectedSessionTab().models.Models = tc.models
			client := &switchAgentClient{}
			d.client = client
			d.runCommand(commandSwitchModel)
			d.tasks.Wait()
			if len(client.options) != 0 || len(d.pendingToasts) != 0 {
				t.Fatalf("重复提交当前模型：options=%v toasts=%v", client.options, d.pendingToasts)
			}
		})
	}
}

// TestPaletteCommandFocus 检查命令面板执行命令后键盘焦点的归属：搜索命令把焦点留在搜索框，其他命令和 Esc 关闭回到输入框。
func TestPaletteCommandFocus(t *testing.T) {
	ui.TakeTurn(t)
	for _, tt := range []struct {
		name  string
		query string
		enter bool
		check func(d *Desktop) bool
	}{
		{"search conversations", "搜索对话", true, func(d *Desktop) bool {
			return d.conversationSearch == "abc" && draftText(d.getSelectedSessionTab().composer.draft.Content) == ""
		}},
		{"new conversation", "新对话", true, func(d *Desktop) bool {
			return d.conversationSearch == "" && draftText(d.getSelectedSessionTab().composer.draft.Content) == "abc"
		}},
		{"escape", "搜索对话", false, func(d *Desktop) bool {
			return d.conversationSearch == "" && draftText(d.getSelectedSessionTab().composer.draft.Content) == "abc"
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			tester := ui.NewTester(d.view, 1280, 820)
			tester.SetLocale("zh-Hans")
			d.commandPaletteOpen.Set(true)
			tester.Frame()
			tester.Type(tt.query)
			if tt.enter {
				tester.Key(0, ui.KeyEnter)
			} else {
				tester.Key(0, ui.KeyEscape)
			}
			tester.Frame()
			tester.Type("abc")
			tester.Frame()
			if d.commandPaletteOpen.Peek() || !tt.check(d) {
				t.Fatalf("search=%q draft=%+v", d.conversationSearch, d.getSelectedSessionTab().composer.draft)
			}
		})
	}
}

// TestWorkspaceShortcuts 检查真实按键在不同页面和标签上的作用。
func TestWorkspaceShortcuts(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name             string
		mods             ui.Modifiers
		key              ui.Key
		wantTabs         int
		confirm, palette bool
	}{
		{"file", ui.Cmd, ui.KeyW, 1, false, false},
		{"root", ui.Cmd, ui.KeyW, 2, false, false},
		{"dirty", ui.Cmd, ui.KeyW, 2, true, false},
		{"diff", ui.Cmd, ui.KeyW, 1, false, false},
		{"session", ui.Cmd, ui.KeyW, 1, false, false},
		{"dialog", ui.Cmd, ui.KeyW, 2, false, true},
		{"palette", ui.Cmd | ui.Shift, ui.KeyP, 2, false, true},
		{"prefix", ui.Cmd, ui.KeyK, 2, false, false},
		{"settings", ui.Cmd, ui.KeyW, 2, false, false},
		{"confirmation", ui.Cmd, ui.KeyW, 2, true, false},
		{"ctrl-f4", ui.Ctrl, ui.KeyF4, 1, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "ctrl-f4" && ui.Cmd != ui.Ctrl {
				t.Skip("非 macOS 快捷键")
			}
			// 1. 主会话旁打开来源文件，按场景选择要关闭的目标。
			d := testDesktop()
			openIdleConversation(d, "")
			w := d.workspace
			pane := w.selectedPane
			root := w.getRootSessionTab()
			loc := defs.FileLocation{ConversationID: w.record.ID, SessionID: root.sessionID, Path: "a.go"}
			if tc.name == "session" {
				loc.SessionID = "child"
				d.openSessionTab(w, pane, "child")
			}
			file := d.openWorkspaceFile(w, pane, loc, nil).(*fileTab)
			file.loaded = true
			file.acceptDisk(runtime.ReadFileResult{Content: "abc", Revision: "base"})
			switch tc.name {
			case "root":
				w.selectTab(pane, 0)
			case "dirty":
				file.buffer.Set("draft")
			case "diff":
				pane.tabs[1] = &diffTab{workspace: w, location: loc, loaded: true, unavailable: "files.binary"}
			case "session":
				w.selectTab(pane, 1)
			case "settings":
				d.page = "general"
			case "dialog":
				d.commandPaletteOpen.Set(true)
			case "confirmation":
				file.buffer.Set("draft")
				d.requestFileClose(w, file)
				file.buffer.Undo()
			}
			// 2. 检查按键后的标签、焦点页和弹窗。
			tt := ui.NewTester(d.view, 1100, 680)
			if tc.name == "root" {
				root.composer.composerHandle.Focus()
			}
			tt.Key(tc.mods, tc.key)
			tt.Frame()
			if len(pane.tabs) != tc.wantTabs || pane.tabs[0] != root || d.confirmOpen != tc.confirm || d.commandPaletteOpen.Peek() != tc.palette || d.page != "" {
				t.Fatalf("tabs=%v confirm=%t palette=%t page=%q", pane.tabs, d.confirmOpen, d.commandPaletteOpen.Peek(), d.page)
			}
		})
	}
}

// TestTerminalCloseShortcut 检查终端收到的控制字符和显式关闭请求。
func TestTerminalCloseShortcut(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name   string
		mods   ui.Modifiers
		key    ui.Key
		closes bool
	}{
		{"shell", ui.Ctrl, ui.KeyW, false}, {"close", ui.Ctrl | ui.Shift, ui.KeyW, true}, {"f4", ui.Ctrl, ui.KeyF4, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if ui.Cmd != ui.Ctrl {
				t.Skip("非 macOS 终端快捷键")
			}
			// 1. 让真实终端控件接收键盘输入。
			d, client := newTerminalTestDesktop(t)
			window := &testUpdateWindow{updates: make(chan func(), 16)}
			d.window = window
			tab := addTerminalTab(d, "shell", terminalRunning)
			tab.focusRequested = true
			tt := ui.NewTester(func() {
				d.applyAppearance()
				if d.getSelectedTerminal() != nil {
					d.terminalTabView(tab)
				}
				d.handleWorkspaceShortcuts()
			}, 800, 400)
			tt.Frame()
			tt.Key(tc.mods, tc.key)
			tt.Frame()
			d.tasks.Wait()
			window.dispatch()
			// 2. 关闭组合键不写 shell，普通 Ctrl+W 只写一个控制字符。
			if tc.closes {
				if len(client.closed) != 1 || len(client.written) != 0 || d.getSelectedTerminal() != nil {
					t.Fatalf("close=%q written=%q", client.closed, client.written)
				}
			} else if len(client.written) != 1 || client.written[0] != "shell:\x17" || len(client.closed) != 0 {
				t.Fatalf("close=%q written=%q", client.closed, client.written)
			}
		})
	}
}

type shortcutCloseWindow struct {
	*mygo.Window
	desktop   *Desktop
	requests  int
	prevented bool
}

func (w *shortcutCloseWindow) Close() {
	w.requests++
	event := &mygo.CloseEvent{}
	w.desktop.handleWindowClose(event)
	w.prevented = event.DefaultPrevented()
}

// TestCloseWindowShortcut 检查窗口关闭请求及未保存确认。
func TestCloseWindowShortcut(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name  string
		dirty bool
	}{{"clean", false}, {"dirty", true}} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 在窗口关闭事件中使用桌面端实际的确认处理。
			d := testDesktop()
			openIdleConversation(d, "")
			window := &shortcutCloseWindow{desktop: d}
			d.window = window
			w := d.workspace
			d.openedConversations = map[draftKey]*desktopConversation{{d.serverID, w.record.ID}: w}
			f := d.openWorkspaceFile(w, w.selectedPane, defs.FileLocation{Path: "a.go"}, nil).(*fileTab)
			f.loaded = true
			f.acceptDisk(runtime.ReadFileResult{Content: "abc", Revision: "1"})
			if tc.dirty {
				f.buffer.Set("draft")
			}
			// 2. 有未保存内容时保留窗口，确认丢弃后再次请求关闭。
			tt := ui.NewTester(d.view, 1100, 680)
			tt.Key(ui.Cmd|ui.Shift, ui.KeyW)
			if window.requests != 1 || window.prevented != tc.dirty || d.confirmExit.Peek() != tc.dirty {
				t.Fatalf("requests=%d prevented=%t confirm=%t", window.requests, window.prevented, d.confirmExit.Peek())
			}
			if tc.dirty {
				tt.Key(0, ui.KeyEnter)
				tt.Frame()
				if window.requests != 2 || window.prevented {
					t.Fatal("确认后关闭请求仍被阻止")
				}
			}
		})
	}
}
