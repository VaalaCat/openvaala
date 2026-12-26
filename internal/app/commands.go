package app

import (
	"fmt"
	"github.com/VaalaCat/mygo-kit"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/defs"
	goruntime "runtime"
	"slices"
	"strings"
)

// 命令面板与菜单加速键共用的命令 ID。
const (
	commandCloseTab             = "close-tab"
	commandCloseWindow          = "close-window"
	commandSplitRight           = "split-right"
	commandPalette              = "palette"
	commandNewConversation      = "new-conversation"
	commandSearch               = "search-conversations"
	commandSettings             = "settings"
	commandToggleSidebar        = "toggle-sidebar"
	commandToggleRightDock      = "toggle-right-dock"
	commandTerminal             = "terminal"
	commandNewTerminal          = "new-terminal"
	commandResetTerminal        = "reset-terminal"
	commandRestartTerminal      = "restart-terminal"
	commandCompactContext       = "compact-context"
	commandStop                 = "stop"
	commandPreviousConversation = "previous-conversation"
	commandRename               = "rename"
	commandArchive              = "archive"
	commandFork                 = "fork"
	commandExport               = "export"
	commandDelete               = "delete"
	commandSwitchModel          = "switch-model"
	commandSwitchReasoning      = "switch-reasoning"
	commandOpenWorkLocation     = "open-work-location"
	commandReloadConfig         = "reload-config"
	commandManageServers        = "manage-servers"
	commandSwitchTheme          = "switch-theme"
	commandSwitchLanguage       = "switch-language"
	commandPanelPrefix          = "panel."
	commandJumpPrefix           = "jump:"
)

// getCommands 返回此刻可见的命令；只在可执行时才出现的命令（打开了对话、有运行中的 Turn 等）按条件列出。
func (d *Desktop) getCommands() []kit.Command {
	// 1. 对话命令：新建、搜索、上一个对话，以及当前对话上的操作。
	conversationGroup, viewGroup, composerGroup, terminalGroup, settingsGroup := d.t("conversations"), d.t("view"), d.t("composer"), d.t("terminal"), d.t("settings")
	commands := []kit.Command{
		{ID: commandNewConversation, Title: d.t("new.conversation"), Group: conversationGroup, Keys: shortcutHint(ui.Cmd, "N"), Icon: kit.IconPlus},
		{ID: commandSearch, Title: d.t("search.conversations"), Group: conversationGroup, Icon: kit.IconSearch},
	}
	if d.previousConversation.ID != "" {
		commands = append(commands, kit.Command{ID: commandPreviousConversation, Title: d.t("command.previous.conversation"), Group: conversationGroup, Keys: shortcutHint(ui.Ctrl, "Tab"), Icon: kit.IconMessageSquare})
	}
	canEditConversation := d.page == "" && d.workspace.record.ID != "" && !d.isReadingChildSession(d.getSelectedSessionTab())
	if canEditConversation {
		commands = append(commands,
			kit.Command{ID: commandRename, Title: d.t("rename.conversation"), Group: conversationGroup, Icon: kit.IconPencil},
			kit.Command{ID: commandArchive, Title: d.t("command.archive"), Group: conversationGroup, Icon: kit.IconArchive},
			kit.Command{ID: commandFork, Title: d.t("command.fork"), Group: conversationGroup, Icon: kit.IconGitFork},
			kit.Command{ID: commandExport, Title: d.t("export.markdown"), Group: conversationGroup, Icon: kit.IconFileText},
			kit.Command{ID: commandDelete, Title: d.t("command.delete"), Group: conversationGroup, Icon: kit.IconTrash},
		)
	}
	if d.compactDisabledReason(d.getSelectedSessionTab()) == "" {
		commands = append(commands, kit.Command{ID: commandCompactContext, Title: d.t("compact.context"), Group: conversationGroup, Icon: kit.IconFold})
	}
	if canEditConversation && d.getSelectedSessionTab().getSessionInfo().ActiveTurnID != "" {
		commands = append(commands, kit.Command{ID: commandStop, Title: d.t("stop"), Group: conversationGroup, Keys: "Esc", Icon: kit.IconStop})
	}
	// 2. 输入区命令：只在输入区可见时列出。
	if d.page == "" && !d.isReadingChildSession(d.getSelectedSessionTab()) {
		model, _ := d.getModelSelection(d.getSelectedSessionTab())
		commands = append(commands, kit.Command{ID: commandSwitchModel, Title: d.t("command.switch.model"), Group: composerGroup, Icon: kit.IconBot})
		if len(getReasoningEfforts(d.getSelectedSessionTab().models, model)) > 0 {
			commands = append(commands, kit.Command{ID: commandSwitchReasoning, Title: d.t("command.switch.reasoning"), Group: composerGroup, Icon: kit.IconBrain})
		}
		commands = append(commands, kit.Command{ID: commandOpenWorkLocation, Title: d.t("command.open.workspace"), Group: composerGroup, Icon: kit.IconFolder})
	}
	// 3. 终端命令只作用于当前对话最近进入的组。
	if d.page == "" && d.workspace.record.ID != "" {
		commands = append(commands,
			kit.Command{ID: commandTerminal, Title: d.t("terminal.focus"), Group: terminalGroup, Keys: shortcutHint(ui.Ctrl, "`"), Icon: kit.IconTerminal},
			kit.Command{ID: commandNewTerminal, Title: d.t("terminal.new"), Group: terminalGroup, Keys: shortcutHint(ui.Ctrl|ui.Shift, "`"), Icon: kit.IconPlus},
		)
		if tab := d.getSelectedTerminal(); tab != nil {
			switch tab.phase {
			case terminalRunning:
				commands = append(commands, kit.Command{ID: commandResetTerminal, Title: d.t("terminal.reset"), Group: terminalGroup, Icon: kit.IconRotateCcw})
			case terminalExited:
				commands = append(commands, kit.Command{ID: commandRestartTerminal, Title: d.t("terminal.restart.command"), Group: terminalGroup, Icon: kit.IconRotateCcw})
			}
		}
	}
	// 4. 视图命令按选中组的标签类型显示。
	if d.page == "" && d.workspace.record.ID != "" {
		pane := d.workspace.selectedPane
		tab := pane.getSelectedTab()
		if tab != d.workspace.getRootSessionTab() {
			keys := shortcutHint(ui.Cmd, "W")
			if _, terminal := tab.(*terminalTab); terminal && ui.Cmd == ui.Ctrl {
				keys = shortcutHint(ui.Ctrl, "F4")
			}
			commands = append(commands, kit.Command{ID: commandCloseTab, Title: d.t("pane.close.tab"), Group: viewGroup, Keys: keys, Icon: kit.IconX})
		}
		commands = append(commands, kit.Command{ID: commandSplitRight, Title: d.t("pane.split.right"), Group: viewGroup, Keys: shortcutHint(ui.Cmd, "\\"), Icon: kit.IconColumns2})
	}
	commands = append(commands, kit.Command{ID: commandCloseWindow, Title: d.t("window.close"), Group: viewGroup, Keys: shortcutHint(ui.Cmd|ui.Shift, "W"), Icon: kit.IconX})
	commands = append(commands,
		kit.Command{ID: commandToggleSidebar, Title: d.t("toggle.sidebar"), Group: viewGroup, Keys: shortcutHint(ui.Cmd, "B"), Icon: kit.IconPanelLeft},
		kit.Command{ID: commandToggleRightDock, Title: d.t("toggle.right.dock"), Group: viewGroup, Keys: shortcutHint(ui.Cmd|ui.Alt, "B"), Icon: kit.IconPanelRight},
	)
	for _, panel := range d.getRightPanels() {
		commands = append(commands, kit.Command{ID: commandPanelPrefix + panel.ID, Title: d.getPanelCommandTitle(panel.Title), Group: viewGroup, Icon: panel.Icon})
	}
	// 5. 设置：打开设置、重载配置、切换主题与语言。
	commands = append(commands,
		kit.Command{ID: commandSettings, Title: d.t("settings"), Group: settingsGroup, Keys: shortcutHint(ui.Cmd, ","), Icon: kit.IconSettings},
		kit.Command{ID: commandManageServers, Title: d.t("server.manage"), Group: settingsGroup, Icon: kit.IconServerCog},
		kit.Command{ID: commandReloadConfig, Title: d.t("reload.configuration"), Group: settingsGroup, Icon: kit.IconRefresh, Disabled: d.client == nil},
		kit.Command{ID: commandSwitchTheme, Title: d.t("command.switch.theme"), Group: settingsGroup, Icon: kit.IconSettings},
		kit.Command{ID: commandSwitchLanguage, Title: d.t("command.switch.language"), Group: settingsGroup, Icon: kit.IconSettings},
	)
	// 6. 跳转到已加载列表里的对话，标题就是命令名，只按标题搜索。
	for _, entry := range d.recentConversations {
		if entry.ID != d.workspace.record.ID {
			commands = append(commands, kit.Command{ID: commandJumpPrefix + string(entry.ID), Title: conversationTitle(entry), Group: d.t("command.group.jump"), Icon: kit.IconMessageSquare})
		}
	}
	return commands
}

// runCommand 执行命令面板或菜单加速键选定的命令。
func (d *Desktop) runCommand(commandID string) {
	// 1. 全局入口：面板、新对话、设置、搜索。
	workspace := &d.preferences.Workspace
	defer d.dialogsChanged.Notify()
	switch commandID {
	case commandCloseWindow:
		d.window.Close()
	case commandCloseTab:
		pane := d.workspace.selectedPane
		d.closePaneTab(d.workspace, pane, pane.selectedTabIndex)
	case commandSplitRight:
		d.splitSelectedTab(d.workspace, d.workspace.selectedPane, kit.SplitRow)
	case commandPalette:
		d.commandPaletteOpen.Set(true)
	case commandNewConversation:
		d.startNewConversation()
	case commandSettings:
		if d.page != "" {
			d.backFromSettings()
		} else {
			d.navigate("general")
		}
	case commandSearch:
		d.openSidebarSearch()
	// 2. 工作台开关：侧栏与右 Dock。
	case commandToggleSidebar:
		d.sidebarDrawerOpenedBySettings = false
		workspace.ToggleSidebar()
	case commandToggleRightDock:
		workspace.ToggleDock(&workspace.Right)
	case commandTerminal:
		defer d.terminalChanged.Notify()
		if d.page != "" || d.workspace.record.ID == "" {
			return
		}
		pane := d.workspace.selectedPane
		if tab := d.getSelectedTerminal(); tab != nil {
			tab.focusRequested = true
		} else {
			for i, item := range pane.tabs {
				if tab, ok := item.(*terminalTab); ok {
					d.workspace.selectTab(pane, i)
					tab.focusRequested = true
					return
				}
			}
			d.openTerminal(d.workspace, pane)
		}
	case commandNewTerminal:
		if d.page == "" {
			d.openTerminal(d.workspace, d.workspace.selectedPane)
		}
	case commandResetTerminal:
		d.resetTerminal(d.getSelectedTerminal())
	case commandRestartTerminal:
		d.restartTerminal(d.getSelectedTerminal())
	// 3. 当前对话上的操作。
	case commandCompactContext:
		d.compactContext(d.getSelectedSessionTab())
	case commandStop:
		tab := d.getSelectedSessionTab()
		if tab.composer != nil && tab.getSessionInfo().ActiveTurnID != "" {
			d.interruptTurn(tab.workspace.record.ID)
		}
	case commandRename:
		d.requestRename(d.serverConnection, d.workspace.record)
	case commandArchive:
		d.archiveConversation(d.serverConnection, d.workspace.record)
	case commandFork:
		d.forkConversation(d.serverConnection, d.workspace.record, "")
	case commandExport:
		d.exportConversation(d.getSelectedSessionTab(), d.workspace.record)
	case commandDelete:
		d.requestDelete(d.serverConnection, d.workspace.record)
	case commandPreviousConversation:
		d.openSidebarConversation(d.serverConnection, d.previousConversation)
	// 4. 输入区：切换模型和推理强度逐档轮换并提示结果，工作位置打开表单或弹窗。
	case commandSwitchModel:
		d.cycleModel()
	case commandSwitchReasoning:
		d.cycleReasoning()
	case commandOpenWorkLocation:
		d.openWorkLocationFor(true)
	// 5. 设置。
	case commandReloadConfig:
		d.reloadConfiguration()
	case commandManageServers:
		d.openServersDialog()
	case commandSwitchTheme:
		d.cycleTheme()
	case commandSwitchLanguage:
		d.cycleLanguage()
	default:
		d.runDynamicCommand(commandID)
	}
}

// isCommandFocusing 命令是否自己把键盘焦点交给搜索框、终端或标题输入框？
func isCommandFocusing(commandID string) bool {
	switch commandID {
	case commandSearch, commandTerminal, commandNewTerminal, commandRestartTerminal, commandRename:
		return true
	}
	return false
}

// runDynamicCommand 执行 ID 带前缀的命令：打开面板，或跳转到对话。
func (d *Desktop) runDynamicCommand(commandID string) {
	if panelID, found := strings.CutPrefix(commandID, commandPanelPrefix); found {
		d.openPanel(panelID)
		return
	}
	conversationID, found := strings.CutPrefix(commandID, commandJumpPrefix)
	if !found {
		return
	}
	if index := slices.IndexFunc(d.recentConversations, func(entry defs.Conversation) bool { return string(entry.ID) == conversationID }); index >= 0 {
		d.openSidebarConversation(d.serverConnection, d.recentConversations[index])
	}
}

// cycleModel 按模型目录顺序轮换当前模型。
func (d *Desktop) cycleModel() {
	tab := d.getSelectedSessionTab()
	if tab.composer == nil {
		return
	}
	// 1. 已有会话的快捷键只轮换同一 Agent 的模型。
	choices := d.getModelChoices(tab, tab.workspace.record.ID != "")
	if len(choices) == 0 {
		return
	}
	current := d.getModelChoiceKey(tab)
	index := slices.IndexFunc(choices, func(choice sessionModelChoice) bool {
		return modelChoiceKey(choice.Agent.Name, choice.Model.Ref) == current
	})
	next := choices[(index+1)%len(choices)]
	if modelChoiceKey(next.Agent.Name, next.Model.Ref) == current {
		return
	}
	// 2. 只有选中项变化才提交并提示。
	defer tab.optionsChanged.Notify()
	_, effort := d.getModelSelection(tab)
	d.selectModelOrAgent(tab, next, effort)
	d.showToast(kit.ToastOpt{Title: fmt.Sprintf(d.t("command.model.switched"), getModelTooltip([]*defs.ModelDefinition{next.Model}, next.Model.Ref.String(), d.t("agent.default"))), Kind: kit.ToastInfo})
}

// cycleReasoning 换成所选模型的下一档推理强度：自动之后依次是各档，最后回到自动。
func (d *Desktop) cycleReasoning() {
	defer d.getSelectedSessionTab().optionsChanged.Notify()
	tab := d.getSelectedSessionTab()
	if tab.composer == nil {
		return
	}
	if d.getExternalAgent(tab) != nil {
		if tab.externalOptions == nil || tab.externalOptions.Thought == nil {
			return
		}
		group := tab.externalOptions.Thought
		if len(group.Options) == 0 {
			return
		}
		index := slices.IndexFunc(group.Options, func(v defs.ExternalOptionChoice) bool { return v.Value == group.CurrentValue })
		next := group.Options[(index+1)%len(group.Options)]
		d.changeExternalOption(tab, defs.ExternalOptionSelection{Kind: group.Kind, ID: group.ID, Value: next.Value})
		return
	}
	model, effort := d.getModelSelection(tab)
	candidates := append([]string{""}, getReasoningEfforts(tab.models, model)...)
	next := candidates[(slices.Index(candidates, effort)+1)%len(candidates)]
	d.setModelSelection(tab, model, next)
	label := next
	if label == "" {
		label = d.t("automatic")
	}
	d.showToast(kit.ToastOpt{Title: fmt.Sprintf(d.t("command.reasoning.switched"), label), Kind: kit.ToastInfo})
}

// cycleTheme 按跟随系统、浅色、深色的顺序切换外观并保存偏好。
func (d *Desktop) cycleTheme() {
	defer d.appearanceChanged.Notify()
	themes := []string{"system", "light", "dark"}
	d.preferences.Theme = themes[(slices.Index(themes, d.preferences.Theme)+1)%len(themes)]
	d.showToast(kit.ToastOpt{Title: fmt.Sprintf(d.t("command.theme.switched"), d.t(d.preferences.Theme)), Kind: kit.ToastInfo})
	d.savePreferencesWithToast()
}

// cycleLanguage 在简体中文和 English 之间切换并保存偏好。
func (d *Desktop) cycleLanguage() {
	defer d.appearanceChanged.Notify()
	if d.preferences.Language == "en" {
		d.preferences.Language = "zh-CN"
	} else {
		d.preferences.Language = "en"
	}
	d.installMenu()
	d.savePreferencesWithToast()
}

// savePreferencesWithToast 保存已应用的界面布局等偏好，失败时通知。
func (d *Desktop) savePreferencesWithToast() {
	if err := d.savePreferences(); err != nil {
		d.showToast(kit.ToastOpt{Title: d.t("preferences.were.not.saved"), Description: err.Error(), Kind: kit.ToastError})
	}
}

// savePreferenceChange 保存一次即时偏好修改；落盘失败时还原再刷新控件。
func (d *Desktop) savePreferenceChange(change func() error) {
	before := d.preferences
	defer d.settingsChanged.Notify()
	defer d.appearanceChanged.Notify()
	if err := change(); err != nil {
		d.showFailure(err)
		return
	}
	if err := d.savePreferences(); err != nil {
		modeChanged := d.preferences.UIMode != before.UIMode
		d.preferences = before
		if modeChanged {
			d.setUIMode(before.UIMode)
		}
		d.showToast(kit.ToastOpt{Title: d.t("preferences.were.not.saved"), Description: err.Error(), Kind: kit.ToastError})
		return
	}
	d.installMenu()
}

// openPanel 显示右侧面板；窄窗口里打开抽屉。
func (d *Desktop) openPanel(panelID string) {
	workspace := &d.preferences.Workspace
	workspace.ShowPanel(&workspace.Right, panelID)
}

// compactDisabledReason 返回根会话当前不能压缩的原因，可执行时为空。
func (d *Desktop) compactDisabledReason(tab *sessionTab) string {
	switch {
	case tab.workspace.record.ID == "" || d.isReadingChildSession(tab) || tab.getSessionInfo().Session.External != nil:
		return d.t("compact.root.only")
	case d.connectionState != runtimeclient.ConnectionConnected:
		return d.t("connecting")
	case !tab.readingReady || tab.getSessionInfo().Session.ID == "" || tab.modelLoading:
		return d.t("loading")
	case tab.composer.compacting:
		return d.t("context.compressing")
	case tab.getSessionInfo().ActiveTurnID != "":
		return d.t("compact.while.running")
	}
	return ""
}

// getPanelCommandTitle 返回打开面板命令的标题，例如「Agent 面板」「上下文面板」；中文里汉字和汉字之间不加空格。
func (d *Desktop) getPanelCommandTitle(panelTitle string) string {
	if d.preferences.Language == "zh-CN" && panelTitle != "" && panelTitle[0] >= 0x80 {
		return panelTitle + "面板"
	}
	return fmt.Sprintf(d.t("panel.title"), panelTitle)
}

// getRightPanels 返回右 Dock 的面板。
func (d *Desktop) getRightPanels() []kit.Panel {
	// 1. 切换工作区或会话时只替换已显示的面板内容。
	sessionContent := func(draw func(*sessionTab)) func() { return func() { ui.DynamicOn(d.getDockSession, draw) } }
	return []kit.Panel{
		{ID: panelAgent, Title: "Agent", Icon: kit.IconBot, Content: sessionContent(d.agentPanel)},
		{ID: panelContext, Title: d.t("context"), Icon: kit.IconGauge, Content: sessionContent(d.contextPanel)},
		{ID: panelTurns, Title: "Turn", Icon: kit.IconListTree, Content: sessionContent(d.turnsPanel), Actions: sessionContent(d.turnsRefreshView)},
		{ID: panelRPC, Title: "RPC", Icon: kit.IconActivity, Content: d.rpcPanel},
		{ID: panelFiles, Title: d.t("files.title"), Icon: kit.IconFolder, Content: sessionContent(d.filesPanel), Header: func() ([]ui.Element, int) {
			ui.DynamicOn(func() string {
				tab := d.getDockSession()
				d.filesChanged.Get()
				if root := tab.files.directories[""]; root != nil {
					return tab.workspace.executorSuffix(root.result.ExecutorID)
				}
				return ""
			}, func(suffix string) {
				kit.TextWithMutedSuffix(d.t("files.title"), suffix).Style(s.AlignSelf(s.Center), s.MarginStart(kit.GetTheme().Space(3)))
			})
			return nil, 0
		}, Actions: sessionContent(func(tab *sessionTab) {
			label := d.t("files.refresh")
			kit.IconButtonWith(kit.IconRefresh, label, kit.IconButtonOpt{Size: kit.IconButtonToolbar, Tooltip: label}).Disabled(tab.workspace.record.ID == "").OnClick(func() { d.refreshFiles(tab) })
		})},
		{ID: panelDebug, Title: d.t("debug"), Icon: kit.IconBug, Content: sessionContent(d.debugPanel)},
	}
}

// getDockSession 跟随前台工作区与最近选中的会话标签。
func (d *Desktop) getDockSession() *sessionTab {
	// 1. 文件、浏览器和终端不改变右侧面板的会话。
	d.navigationChanged.Get()
	d.workspace.tabListChanged.Get()
	return d.workspace.lastSessionTab
}

// handleWorkspaceShortcuts 注册窗口级快捷键，按按键发生时的焦点和页面分发。
func (d *Desktop) handleWorkspaceShortcuts() {
	// 1. 弹窗独占快捷键；终端保留自己的 Ctrl+W。
	bind := func(mods ui.Modifiers, key ui.Key, action func()) {
		ui.Shortcut(mods, key, func() {
			if !d.isDialogOpen() {
				action()
			}
		})
	}
	shellFocused := func() bool {
		tab := d.getSelectedTerminal()
		return ui.Cmd == ui.Ctrl && tab != nil && tab.screen.Focused()
	}
	closeTab := func() {
		if d.page != "" {
			d.backFromSettings()
			return
		}
		d.runCommand(commandCloseTab)
	}
	bind(ui.Cmd|ui.Shift, ui.KeyW, func() {
		if shellFocused() {
			d.runCommand(commandCloseTab)
		} else {
			d.runCommand(commandCloseWindow)
		}
	})
	bind(ui.Cmd, ui.KeyW, func() {
		if !shellFocused() {
			closeTab()
		}
	})
	if ui.Cmd == ui.Ctrl {
		bind(ui.Ctrl, ui.KeyF4, closeTab)
	}
	bind(0, ui.KeyEscape, func() {
		if d.page != "" {
			d.backFromSettings()
		}
	})
	bind(ui.Ctrl, ui.KeyTab, func() { d.runCommand(commandPreviousConversation) })
	palette := func() { d.runCommand(commandPalette) }
	bind(ui.Cmd|ui.Shift, ui.KeyP, palette)
	if goruntime.GOOS == "linux" {
		bind(0, ui.KeyF1, palette)
	}
	if ui.Cmd == ui.Super {
		bind(ui.Cmd, ui.KeyR, func() { d.runCommand(commandToggleRightDock) })
	}
	// 2. 分屏和标签切换只作用于正在显示的对话。
	bind(ui.Cmd, ui.KeyBackslash, func() {
		if d.page == "" && d.workspace.record.ID != "" {
			d.runCommand(commandSplitRight)
		}
	})
	d.handleTabShortcuts()
}
