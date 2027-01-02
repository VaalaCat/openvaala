package app

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/VaalaCat/mygo-kit"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/skill"
)

// settingsPages 是设置导航的页面顺序。
var settingsPages = []string{"general", "providers", "agents", "executors", "hooks", "skills", "world"}

// navigate 切换设置页面；未保存 Provider 或 Executor 原文需要确认放弃。
func (d *Desktop) navigate(page string) {
	// 1. 页面变更前检查编辑草稿。
	if page != d.page && (d.isProviderDirty() || d.isExecutorDirty() || d.isAgentDirty() || d.isWorldDirty()) {
		d.confirm = confirmation{Kind: "navigate", Page: page}
		d.confirmOpen = true
		d.dialogsChanged.Notify()
		return
	}
	// 2. 进入设置页时右 Dock 暂时收起、侧栏暂时显示（设置导航在侧栏里），回到对话后各自恢复；临时状态不写入偏好。
	workspace := &d.preferences.Workspace
	if page != "" && d.page == "" {
		d.workspace.getRootSessionTab().composer.focusOnMount = false
		if workspace.Right.Open {
			d.rightDockHiddenBySettings = true
			workspace.Right.Open = false
		}
		// 组件形态选择：手机通过设置标题切换分区，不同时拉开侧栏。
		if !workspace.IsNarrow() || !d.isTouchPlatform() {
			d.sidebarDrawerOpenedBySettings = workspace.IsNarrow()
			d.sidebarShownBySettings = !workspace.IsNarrow() && !workspace.SidebarOpen
			workspace.ShowSidebar()
		}
	}
	if page == "" && d.rightDockHiddenBySettings {
		d.rightDockHiddenBySettings = false
		if workspace.IsNarrow() {
			workspace.Right.Open = true
		} else {
			workspace.ShowPanel(&workspace.Right, workspace.Right.ActivePanel)
		}
	}
	if page == "" && d.sidebarShownBySettings {
		d.sidebarShownBySettings = false
		if workspace.IsNarrow() {
			workspace.SidebarOpen = false
		} else if workspace.SidebarOpen {
			workspace.ToggleSidebar()
		}
	}
	if page == "" && d.sidebarDrawerOpenedBySettings {
		d.closeSidebarDrawer()
	}
	if page != d.page {
		d.closeSettingsEditor(d.page)
		d.settingsItemOpen = false
		if d.page == "world" {
			d.clearWorldSettings()
		}
	}
	d.page = page
	d.settingsRequest++
	d.settingsLoading = false
	d.settingsError = nil
	d.loadSettingsPage(page)
	d.navigationChanged.Notify()
	d.dialogsChanged.Notify()
	d.settingsChanged.Notify()
}

// loadSettingsPage 读取页面需要的服务端数据。
func (d *Desktop) loadSettingsPage(page string) {
	switch page {
	case "world":
		d.loadWorldSettings()
	case "agents":
		d.loadAgentSettings()
	case "providers":
		d.catalogRequested, d.catalogError = false, nil
		d.loadProviders()
	case "executors":
		d.loadExecutors(d.serverConnection)
		d.loadExecutorConfigs()
		d.loadSSHConfigHosts()
	case "hooks", "skills":
		d.loadHooksOrSkills(page)
	}
}

// getSettingsPageTitle 返回设置页面在导航和页头里的名称。
func (d *Desktop) getSettingsPageTitle(page string) string {
	return d.t("settings." + page)
}

var settingsPageIcons = map[string]*ui.SVG{"general": kit.IconSettings, "providers": kit.IconServerCog, "agents": kit.IconBot, "executors": kit.IconTerminal, "hooks": kit.IconWebhook, "skills": kit.IconBookOpen, "world": kit.IconServerCog}

// settingsNavView 绘制设置打开时的左侧栏：标题加返回按钮，下面是各设置页，选中页高亮。
func (d *Desktop) settingsNavView() {
	// 1. 标题栏：返回按钮在最左，其后是「设置」。
	t := kit.GetTheme()

	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(0)).Children(func() {
		header := func() ui.Element {
			return ui.Row().Style(s.Padding(0, t.Space(3)), s.Gap(t.Space(2)), s.Align(s.Center)).Children(func() {
				back := d.t("settings.back")
				kit.IconButtonWith(kit.IconChevronLeft, back, kit.IconButtonOpt{Size: kit.IconButtonRow, Tooltip: back}).OnClick(func() {
					closeInNavigate := t.Style.ChromeStyle == kit.ChromeStyleMinimal && d.sidebarDrawerOpenedBySettings
					d.navigate("")
					if !closeInNavigate {
						d.closeSidebarDrawer()
					}
				})
				t.TextRole(ui.Text(d.t("settings")).Style(s.SingleLine(true), s.Shrink(1)), kit.TextUI)
			})
		}
		kit.SettingsNavigationTopBar(header)
		// 2. 每个页面一行，与对话侧栏共用整宽列表样式。
		panelListViewport(ui.ScrollView().Key("settings-nav-list"), 0).Style(s.Gap(0)).Children(func() {
			ui.Dynamic(func() {
				d.navigationChanged.Get()
				for _, page := range settingsPages {
					title := d.getSettingsPageTitle(page)
					kit.PanelListRow(kit.ListRowOpt{Icon: settingsPageIcons[page], Title: title, Selected: page == d.page}).Style(s.Width(s.Fill)).Label(title).OnClick(func() {
						d.navigate(page)
						d.closeSidebarDrawer()
					})
				}
			})
		})
	})
}

// closeSidebarDrawer 窄窗口里侧栏是抽屉：选定导航项后收起它。
func (d *Desktop) closeSidebarDrawer() {
	d.sidebarDrawerOpenedBySettings = false
	d.preferences.Workspace.CloseSidebarDrawer()
}

// backFromSettings 从子页回编辑页，从编辑页回列表。
func (d *Desktop) backFromSettings() {
	var editor, dirty bool
	switch d.page {
	case "executors":
		if d.envdCommandsOpen.Peek() {
			d.envdCommandsOpen.Set(false)
			d.settingsChanged.Notify()
			return
		}
		editor, dirty = d.executorDraft != nil, d.isExecutorDirty()
	case "providers":
		if d.providerSubpage != "" {
			d.providerSubpage, d.providerModelKey = "", ""
			d.settingsChanged.Notify()
			return
		}
		editor, dirty = d.providerDraft != nil, d.isProviderDirty()
	case "agents":
		if d.agentSubpage != "" {
			d.agentSubpage = ""
			d.settingsChanged.Notify()
			return
		}
		editor, dirty = d.agentDraft != nil, d.isAgentDirty()
	case "world":
		if d.worldTargetName != "" {
			d.worldTargetName, d.worldAddingTarget = "", false
			d.settingsChanged.Notify()
			return
		}
	case "hooks", "skills":
		if d.settingsItemOpen {
			d.settingsItemOpen = false
			d.settingsChanged.Notify()
			return
		}
	}
	if !editor {
		d.navigate("")
		return
	}
	if dirty {
		d.confirm = confirmation{Kind: "close-settings-editor", Page: d.page}
		d.confirmError = nil
		d.confirmOpen = true
		d.dialogsChanged.Notify()
		return
	}
	d.closeSettingsEditor(d.page)
}

func (d *Desktop) closeSettingsEditor(page string) {
	switch page {
	case "executors":
		d.closeExecutorEditor()
	case "providers":
		d.providerDraft, d.providerBaseline = nil, nil
		d.providerSubpage, d.providerModelKey = "", ""
		d.providerEditorScroll = nil
		d.catalogModels, d.fetchedModels = nil, nil
		d.selectedCatalog, d.manualModel = "", ""
	case "agents":
		d.agentDraft = nil
		d.mcpAddedNames = nil
		d.agentSubpage = ""
		d.agentEditorScroll = nil
		d.agentError = nil
		d.agentOpenRequest++
	}
	d.settingsChanged.Notify()
}

// settingsContentTitle 返回列表、编辑页或子页的标题。
func (d *Desktop) settingsContentTitle() string {
	switch d.page {
	case "executors":
		return d.executorSettingsTitle()
	case "providers":
		if draft := d.providerDraft; draft != nil {
			switch d.providerSubpage {
			case "model":
				for _, model := range draft.Models {
					if model.Key == d.providerModelKey {
						return model.Alias
					}
				}
			case "add":
				return d.t("add.model")
			case "endpoints":
				return d.t("provider.section.endpoints")
			case "headers":
				return d.t("provider.section.headers")
			}
			return cmp.Or(draft.EditingID, d.t("add.provider"))
		}
	case "agents":
		if draft := d.agentDraft; draft != nil {
			switch d.agentSubpage {
			case "tools":
				return d.t("agent.tools")
			case "skills":
				return d.t("agent.skills")
			case "mcp":
				return d.t("agent.mcp")
			case "environment":
				return d.t("agent.env")
			}
			return cmp.Or(draft.editingName, d.t("agent.add"))
		}
	case "world":
		if d.worldTargetName != "" {
			if d.worldAddingTarget {
				return d.t("world.target.add")
			}
			return d.worldTargetName
		}
	case "hooks":
		if d.settingsItemOpen && d.settingsItem < len(d.hooks) {
			return string(d.hooks[d.settingsItem].Event)
		}
	case "skills":
		if d.settingsItemOpen && d.settingsItem < len(d.configuredSkills) {
			return d.configuredSkills[d.settingsItem].Name
		}
	}
	return d.getSettingsPageTitle(d.page)
}

func (d *Desktop) isSettingsDetail() bool {
	return d.page == "world" && d.worldTargetName != "" || d.page == "providers" && d.providerDraft != nil || d.page == "agents" && d.agentDraft != nil || d.page == "executors" && d.executorDraft != nil || (d.page == "hooks" || d.page == "skills") && d.settingsItemOpen
}

// closeExecutorEditor 清理草稿和该编辑器发出的连接验证。
func (d *Desktop) closeExecutorEditor() {
	d.executorDraft, d.executorBaseline = nil, nil
	d.executorTestRequest++
	d.executorTesting = false
	d.envdCommandsOpen.Set(false)
	d.settingsChanged.Notify()
}

func (d *Desktop) executorSettingsTitle() string {
	draft := d.executorDraft
	switch {
	case draft == nil:
		return d.getSettingsPageTitle("executors")
	case d.envdCommandsOpen.Peek():
		return d.t("executor.envd.commands")
	case draft.EditingID != "":
		return draft.EditingID
	case draft.Kind == defs.ExecutorKindEnvd:
		return d.t("executor.envd.other")
	default:
		return d.t("executor.add.ssh")
	}
}

func (d *Desktop) executorSettingsPage() ui.Element {
	if d.executorListScroll == nil {
		d.executorListScroll = ui.NewScrollState()
	}
	draft := d.executorDraft
	commands := d.envdCommandsOpen.Peek()
	opt := kit.SettingPageOpt{Title: d.executorSettingsTitle()}
	if draft == nil {
		opt.Actions = d.settingsHeaderActions
		opt.Scroll = d.executorListScroll
	} else {
		opt.Back = d.backFromSettings
		if !commands {
			opt.Scroll = d.executorEditorScroll
			if draft.ReadOnly == nil {
				opt.Actions = d.settingsHeaderActions
			}
		}
		if draft.Kind == defs.ExecutorKindEnvd && draft.EditingID != "" {
			id := draft.EditingID
			opt.Status = func() {
				ui.DynamicOn(func() defs.EnvdStatus { d.settingsChanged.Get(); return d.getEnvdStatus(id) }, func(status defs.EnvdStatus) { d.envdStatusView(status, kit.TextCaption) })
			}
		}
	}
	// 1. 手机保留工作区导航栏，标题和返回走同一套状态。
	if d.isTouchPlatform() {
		opt.Title, opt.Back, opt.Status, opt.Actions = "", nil, nil, nil
	}
	return kit.SettingPage(opt, func() {
		switch {
		case draft == nil:
			d.executorsSettingsView()
		case commands:
			d.envdConnectCommandsView(draft.EditingID)
		default:
			type editorFormKey struct {
				draft             *executorDraft
				idError, vncError string
				sshImport         bool
			}
			ui.DynamicOn(func() editorFormKey {
				d.settingsChanged.Get()
				return editorFormKey{draft: d.executorDraft, idError: d.executorDraft.IDError, vncError: d.getExecutorVNCError(), sshImport: d.executorDraft.Kind == defs.ExecutorKindSSH && d.executorDraft.EditingID == "" && len(d.sshConfigHosts) > 0}
			}, func(k editorFormKey) { d.executorFormView(k.draft, k.vncError) })
		}
	})
}

// settingsView 绘制当前设置页：页标题、页头操作和各页内容。
func (d *Desktop) settingsView() {
	// 1. 子路由切换时重建页壳，草稿输入只更新页头。
	shown := d.page
	ui.Shortcut(0, ui.KeyBack, func() {
		if !d.isDialogOpen() {
			d.backFromSettings()
		}
	})
	type pageKey struct {
		page, id, subpage, model string
		item                     int
		editing                  bool
		creating                 defs.ExecutorKind
		commands                 bool
	}
	ui.DynamicOn(func() pageKey {
		d.navigationChanged.Get()
		d.settingsChanged.Get()
		if d.page == "providers" && d.providerDraft != nil {
			return pageKey{page: d.page, id: d.providerDraft.EditingID, subpage: d.providerSubpage, model: d.providerModelKey, editing: true}
		}
		if d.page == "agents" && d.agentDraft != nil {
			return pageKey{page: d.page, id: d.agentDraft.editingName, subpage: d.agentSubpage, editing: true}
		}
		if d.page == "world" && d.worldTargetName != "" {
			return pageKey{page: d.page, id: d.worldTargetName, editing: true}
		}
		if d.settingsItemOpen {
			return pageKey{page: d.page, item: d.settingsItem, editing: true}
		}
		if d.page == "executors" && d.executorDraft != nil {
			return pageKey{page: d.page, id: d.executorDraft.EditingID, creating: d.executorDraft.Kind, commands: d.envdCommandsOpen.Get()}
		}
		return pageKey{page: d.page}
	}, func(key pageKey) {
		if d.page == "executors" {
			d.executorSettingsPage()
			return
		}
		opt := kit.SettingPageOpt{Title: d.settingsContentTitle(), Actions: d.settingsHeaderActions}
		if key.page == "world" && key.editing {
			opt.LiveTitle = func() string { d.settingsDraftChanged.Get(); return d.settingsContentTitle() }
		}
		if key.editing {
			opt.Back = d.backFromSettings
		}
		if key.subpage == "" {
			var scroll **ui.ScrollState
			switch key.page {
			case "providers":
				scroll = &d.providerListScroll
				if key.editing {
					scroll = &d.providerEditorScroll
				}
			case "agents":
				scroll = &d.agentListScroll
				if key.editing {
					scroll = &d.agentEditorScroll
				}
			}
			if scroll != nil {
				if *scroll == nil {
					*scroll = ui.NewScrollState()
				}
				opt.Scroll = *scroll
			}
		}
		// 组件形态选择：触控设置页复用工作区导航栏。
		if d.isTouchPlatform() {
			opt.Title, opt.LiveTitle, opt.Actions, opt.Back = "", nil, nil, nil
		}
		page := kit.SettingPage(opt, func() {
			hasData := func() bool {
				switch d.page {
				case "world":
					return d.worldSaved != nil
				case "agents":
					return d.agents != nil
				case "providers":
					return d.providers != nil
				case "executors":
					return d.executors != nil || d.executorConfigs != nil
				case "hooks":
					return d.hooks != nil
				case "skills":
					return d.configuredSkills != nil
				}
				return true
			}
			ui.Show(func() bool {
				d.settingsChanged.Get()
				d.connectionChanged.Get()
				return !hasData() && (d.settingsLoading || d.page == "agents" && d.agentsRead != nil || d.page == "providers" && d.providerLoading || d.page == "executors" && (d.executorsRead != nil || d.executorConfigsLoading))
			}, func() { kit.SkeletonBlock() }, func() {
				ui.Dynamic(func() {
					d.settingsChanged.Get()
					d.connectionChanged.Get()
					if d.settingsError != nil && (!hasData() || shouldShowLoadError(d.serverConnection, d.settingsError)) {
						ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(kit.GetTheme().Space(2))).Children(func() {
							d.errorMessageView(d.settingsError).Style(s.Width(s.Fill), s.MinWidth(0))
							kit.Button(d.t("retry")).Style(s.AlignSelf(s.Start)).OnClick(func() {
								if d.page == "agents" && d.agentsError != nil {
									d.agentsRequested = false
								}
								d.navigate(d.page)
							})
						})
					}
					switch d.page {
					case "world":
						d.worldSettingsView()
					case "general":
						d.generalSettingsView()
					case "providers":
						d.providersView()
					case "agents":
						d.agentsSettingsView()
					case "hooks":
						d.hooksSettingsView()
					case "skills":
						d.skillsSettingsView()
					}
				})
			})
		})
		// 2. 切换页面时渐显。
		if shown != d.page {
			page.Style(kit.FadeTransition(kit.GetTheme()))
		}
		shown = d.page
	})
}

// revertSettings 恢复当前设置页的草稿和编辑目标。
func (d *Desktop) revertSettings() {
	// 1. 按页面恢复保存基线，退出新增表单。
	defer d.settingsChanged.Notify()

	if d.page == "world" {
		d.resetWorldDraft()
	} else if d.page == "providers" {
		d.providerDraft = cloneProviderDraft(d.providerBaseline)
		d.providerError = nil
		if d.providerSubpage == "model" && !slices.ContainsFunc(d.providerDraft.Models, func(m *providerModelDraft) bool { return m.Key == d.providerModelKey }) {
			d.providerSubpage, d.providerModelKey = "", ""
		}
	} else if d.page == "agents" {
		page := d.agentSubpage
		draft := d.agentBaseline
		draft.env = nil
		for _, row := range d.agentBaseline.env {
			copy := *row
			draft.env = append(draft.env, &copy)
		}
		d.agentDraft = &draft
		d.mcpAddedNames = nil
		if page != "environment" || d.agentDraft.kind == "acp" {
			d.agentSubpage = page
		}
		d.agentError = nil
	} else if d.page == "executors" {
		if d.executorDraft == nil {
			return
		}
		d.sshImportSelected = ""
		d.executorDraft = cloneExecutorDraft(d.executorBaseline)
		d.executorTestRequest++
		d.executorTesting = false
		d.executorTestSuccess = ""
		d.executorTestError = nil
		d.executorError = nil
	}
}

// applySettings 提交当前设置页的草稿。
func (d *Desktop) applySettings() {
	// 1. World 先确认重启，其他页面直接保存。
	defer d.settingsChanged.Notify()
	if d.page == "world" {
		d.confirmWorldSave(false)
	} else if d.page == "providers" {
		d.saveProvider()
	} else if d.page == "agents" {
		d.saveAgentSettings(d.agentDraft)
	} else if d.page == "executors" {
		d.saveExecutor()
	}
}

// settingsHeaderActions 在当前页面唯一的导航栏内更新草稿操作和刷新入口。
func (d *Desktop) settingsHeaderActions() {
	ui.Dynamic(func() {
		d.settingsChanged.Get()
		d.settingsDraftChanged.Get()
		d.connectionChanged.Get()
		d.settingsActionsView(nil)
	})
}

// settingsActionsView 绘制当前设置页右侧的配置和草稿操作。
func (d *Desktop) settingsActionsView(nav *kit.NavBarOpt) {
	// 1. 只有编辑中的草稿显示撤销和提交；World 保存时会重启服务。
	t := kit.GetTheme()
	revertLabel, applyLabel := d.t("revert"), d.t("save")
	var editing, changed, saving, invalid bool
	switch d.page {
	case "providers":
		editing = d.providerDraft != nil
		changed, saving = d.isProviderDirty(), d.providerSaving || d.defaultModelSaving
	case "agents":
		editing = d.agentDraft != nil
		changed, saving = d.isAgentDirty(), d.agentSaving
		invalid = editing && d.agentDraft.isCapabilitySelectionInvalid()
	case "executors":
		editing = d.executorDraft != nil && d.executorDraft.ReadOnly == nil && !d.envdCommandsOpen.Get()
		changed, saving = d.isExecutorDirty(), d.executorSaving
	case "world":
		editing, changed, saving = true, d.isWorldDirty() && !d.worldRestarting, d.worldSaving || d.worldRestarting
		applyLabel = d.t("world.save")
	}
	reload := func() { d.reloadConfiguration(); d.settingsChanged.Notify() }
	if nav != nil {
		if editing {
			if changed {
				nav.Secondary = &kit.NavAction{Label: revertLabel, OnClick: d.revertSettings, Disabled: func() bool { return saving }}
			}
			nav.Primary = &kit.NavAction{Label: applyLabel, OnClick: d.applySettings, Disabled: func() bool { return !changed || saving || invalid || d.client == nil || d.clientStopped }}
		} else if d.page != "world" && !d.isSettingsDetail() {
			nav.Trailing = []kit.IconAction{{Icon: kit.IconRefresh, Label: d.t("reload.configuration"), OnClick: reload, Disabled: func() bool { return d.client == nil || d.clientStopped }}}
		}
		return
	}
	if editing {
		ui.Row().Style(s.Gap(t.Space(1)), s.Align(s.Center)).Children(func() {
			if changed {
				kit.GhostButton(revertLabel).Disabled(saving).OnClick(d.revertSettings)
			}
			kit.PrimaryButton(applyLabel).Disabled(!changed || saving || invalid || d.client == nil || d.clientStopped).OnClick(d.applySettings)
		})
	}
	// 2. 重载配置与草稿操作分开，World 使用自身的重启流程。
	if d.page != "world" && !editing && !d.isSettingsDetail() {
		kit.IconButtonWith(kit.IconRefresh, d.t("reload.configuration"), kit.IconButtonOpt{Size: kit.IconButtonToolbar, Tooltip: d.t("reload.configuration")}).Disabled(d.client == nil || d.clientStopped).OnClick(reload)
	}
}

// reloadConfiguration 请求 serve 重新读取 config.yaml，成功后刷新依赖配置的列表。
func (d *Desktop) reloadConfiguration() {
	tab := d.workspace.getRootSessionTab()
	if d.client == nil {
		return
	}
	client := d.client
	server, foreground, ctx := d.serverConnection, d.foregroundRequest, cmp.Or(d.foregroundCtx, d.ctx)
	d.tasks.Go(func() {
		result, err := client.ReloadConfig(ctx)
		d.window.Update(func() {
			defer d.settingsChanged.Notify()
			if err == nil && d.isPooledServer(server) {
				server.agentsRequested, server.executorsRequested = false, false
				d.loadAgents(server)
				d.loadExecutors(server)
			}
			if !d.isForegroundServerRequest(server, foreground) {
				return
			}
			if err != nil {
				d.showFailure(err)
				return
			}
			detail := ""
			if len(result.PendingConversationIDs) > 0 {
				detail = fmt.Sprintf("%s: %s", fmt.Sprintf(d.t("pending.conversations.apply.when.idle"), len(result.PendingConversationIDs)), joinConversationIDs(result.PendingConversationIDs))
			}
			// 配置变了：技能、Agent、Executor 和当前设置页的列表都要重新读取。
			clear(d.skillCatalogs)
			d.loadModels(tab, tab.getReadingTarget())
			d.loadSettingsPage(d.page)
			d.showSuccess(d.t("configuration.reloaded"), detail)
		})
	})
}

// settingsTextInput 将输入直接写回草稿，通知校验和页头操作。
func (d *Desktop) settingsTextInput(value *string, opt kit.InputOpt) *ui.TextInputElement {
	text := ui.NewSignal(*value)
	return kit.TextInputWith(text, opt).OnChange(func() { *value = text.Peek(); d.settingsDraftChanged.Notify() })
}

func (d *Desktop) settingChoiceRow(label string, value *string, opt kit.SelectOpt) ui.Element {
	selected := ui.NewSignal(*value)
	return kit.FormRow(kit.FormRowOpt{Title: label, Select: selected, Choices: opt}).OnChange(func() { *value = selected.Peek(); d.settingsDraftChanged.Notify() })
}

func (d *Desktop) settingMultilineRow(label, description string, value *string) ui.Element {
	text := ui.NewSignal(*value)
	return kit.FormRow(kit.FormRowOpt{Description: description, Multiline: text, InputLabel: label}).OnChange(func() { *value = text.Peek(); d.settingsDraftChanged.Notify() })
}

func (d *Desktop) settingAddRow(label, placeholder string, value *string, disabled func() bool, add func()) {
	text := ui.NewSignal(*value)
	kit.FormRow(kit.FormRowOpt{InputLabel: label, Text: text, Input: kit.InputOpt{Placeholder: cmp.Or(placeholder, label)}, Trailing: func() {
		kit.SettingButton(d.t("settings.add.item")).Disabled(func() bool { d.settingsDraftChanged.Get(); return disabled() }).OnClick(add)
	}}).OnChange(func() { *value = text.Peek(); d.settingsDraftChanged.Notify() })
}

func (d *Desktop) settingsCount(count int, empty string) string {
	if count == 0 {
		return d.t(empty)
	}
	return fmt.Sprintf(d.t("settings.item.count"), count)
}

func (d *Desktop) settingsSubpageRow(label, status string, open func()) {
	kit.FormRow(kit.FormRowOpt{Title: label, Open: open, Trailing: func() { kit.SettingValue(status) }})
}

func (d *Desktop) settingsDeleteRow(disabled func() bool, remove func()) {
	kit.SettingSection(kit.SettingSectionOpt{}, func() {
		kit.FormRow(kit.FormRowOpt{Title: d.t("delete"), Action: remove, Danger: true, Disabled: func() bool { d.settingsDraftChanged.Get(); return disabled() }})
	})
}

// keyValueSection 在同一卡片中编辑键值并添加或删除条目。
func (d *Desktop) keyValueSection(title string, rows *[]*keyValueDraft, opt keyValueSectionOpt) {
	var rowsChanged ui.Signal[struct{}]
	focus := -1
	kit.SettingSection(kit.SettingSectionOpt{Title: title, Footer: opt.addHint}, func() {
		ui.Dynamic(func() {
			rowsChanged.Get()
			for i, item := range *rows {
				name, value := ui.NewSignal(item.Name), ui.NewSignal(item.Value)
				kit.FormRow(kit.FormRowOpt{
					Text: name, Input: kit.InputOpt{Placeholder: d.t("header.name"), AutoFocus: focus == i && !d.isTouchPlatform()},
					SecondText: value, SecondInput: kit.InputOpt{Placeholder: d.t("header.value")},
					Trailing: func() {
						kit.SettingIconButton(kit.IconX, opt.removeLabel).OnClick(func() {
							*rows = slices.Delete(*rows, i, i+1)
							focus = i
							rowsChanged.Notify()
							d.settingsDraftChanged.Notify()
						})
					},
				}).OnChange(func() { item.Name, item.Value = name.Peek(), value.Peek(); d.settingsDraftChanged.Notify() })
			}
			add := kit.FormRow(kit.FormRowOpt{Title: opt.addLabel, Action: func() {
				focus = len(*rows)
				*rows = append(*rows, &keyValueDraft{})
				rowsChanged.Notify()
				d.settingsDraftChanged.Notify()
			}})
			if focus == len(*rows) && !d.isTouchPlatform() {
				add.AutoFocus()
			}
		})
	})
}

// generalSettingsView 绘制通用设置，即时应用并保存偏好。
func (d *Desktop) generalSettingsView() {
	// 1. 分别选择明暗、样式和配色；标记默认样式和配色。
	save := func(change func()) { d.savePreferenceChange(func() error { change(); return nil }) }
	selectRow := func(key, title, description string, value *string, opt kit.SelectOpt) {
		selected := ui.NewSignal(*value)
		kit.FormRow(kit.FormRowOpt{Title: title, Description: description, Select: selected, Choices: opt}).Key(key).OnChange(func() { save(func() { *value = selected.Peek() }) })
	}
	toggle := func(value *bool, label string) {
		enabled := ui.NewSignal(*value)
		kit.Switch(enabled, "").Label(label).OnChange(func() { save(func() { *value = enabled.Peek() }) })
	}
	kit.SettingSection(kit.SettingSectionOpt{Title: d.t("settings.theme")}, func() {
		mode := ui.NewSignal(string(d.preferences.UIMode))
		kit.FormRow(kit.FormRowOpt{Title: d.t("ui.mode"), Select: mode, Choices: kit.SelectOpt{Options: selectOptions([]string{"native", "webview"}, []string{d.t("ui.native"), "WebView"})}}).Key("ui.mode").OnChange(func() {
			d.savePreferenceChange(func() error { return d.switchUIMode(UIMode(mode.Peek())) })
		})
		options := selectOptions([]string{"system", "light", "dark"}, []string{d.t("system"), d.t("light"), d.t("dark")})
		selectRow("appearance", d.t("appearance"), d.t("appearance.hint"), &d.preferences.Theme, kit.SelectOpt{Options: options})
		presets := kit.StylePresets()
		styleOptions := make([]kit.SelectOption, 0, len(presets))
		for _, preset := range presets {
			label := cmp.Or(d.translations[d.preferences.Language]["style."+preset.ID], preset.Name)
			if preset.ID == defaultStyle {
				label = fmt.Sprintf(d.t("default.marker"), label)
			}
			styleOptions = append(styleOptions, kit.SelectOption{Value: preset.ID, Label: label})
		}
		selectRow("style", d.t("style"), d.t("style.hint"), &d.preferences.Style, kit.SelectOpt{Options: styleOptions})
		palettes := kit.PalettePresets()
		paletteOptions := make([]kit.SelectOption, 0, len(palettes))
		for _, preset := range palettes {
			label := cmp.Or(d.translations[d.preferences.Language]["palette."+preset.ID], preset.Name)
			if preset.ID == defaultPalette {
				label = fmt.Sprintf(d.t("default.marker"), label)
			}
			paletteOptions = append(paletteOptions, kit.SelectOption{Value: preset.ID, Label: label})
		}
		selectRow("palette", d.t("palette"), d.t("palette.hint"), &d.preferences.Palette, kit.SelectOpt{Options: paletteOptions})
	})
	d.fontSizeSettings(save)
	// 2. 界面：字体和恢复默认。
	fontNames := []string{"", kit.FontSans, "Noto Serif"}
	fontLabels := []string{d.t("font.system"), kit.FontSans, "Noto Serif"}
	kit.SettingSection(kit.SettingSectionOpt{Title: d.t("settings.interface")}, func() {
		hint := d.t("links.hint")
		// 平台行为：触控设备不显示 Alt 快捷键提示。
		if d.isTouchPlatform() {
			hint = ""
		}
		options := selectOptions([]string{"ask", "workspace", "system"}, []string{d.t("links.ask"), d.t("links.workspace"), d.t("links.system")})
		selectRow("link-open-behavior", d.t("links.behavior"), hint, &d.preferences.LinkOpenBehavior, kit.SelectOpt{Options: options})
		selectRow("body-font", d.t("body.font"), d.t("body.font.hint"), &d.preferences.BodyFont, kit.SelectOpt{Options: selectOptions(fontNames, fontLabels)})
		selectRow("title-font", d.t("title.font"), d.t("title.font.hint"), &d.preferences.TitleFont, kit.SelectOpt{Options: selectOptions(fontNames, fontLabels)})
		kit.FormRow(kit.FormRowOpt{Title: d.t("restore.appearance.defaults"), Action: func() {
			save(func() {
				defaults := defaultPreferences()
				d.preferences.Theme = defaults.Theme
				d.preferences.Style = defaults.Style
				d.preferences.Palette = defaults.Palette
				d.preferences.BodyFont = ""
				d.preferences.TitleFont = ""
				d.preferences.BodyFontSize, d.preferences.CodeFontSize, d.preferences.TerminalFontSize = 0, 0, 0
				d.preferences.LineSpacing, d.preferences.RowDensity = 0, 0
			})
		}})
	})
	// 3. 语言与通知。
	kit.SettingSection(kit.SettingSectionOpt{Title: d.t("language")}, func() {
		selectRow("language", d.t("language"), d.t("language.hint"), &d.preferences.Language, kit.SelectOpt{Options: selectOptions([]string{"zh-CN", "en"}, []string{"简体中文", "English"})})
	})
	kit.SettingSection(kit.SettingSectionOpt{Title: d.t("settings.notifications")}, func() {
		kit.FormRow(kit.FormRowOpt{Title: d.t("notify.on.finish"), Description: d.t("notify.on.finish.hint"), Trailing: func() {
			toggle(&d.preferences.NotifyOnFinish, d.t("notify.on.finish"))
		}})
	})
	// 4. 过程聚合：分别控制四类条目是否进组。
	aggregation := &d.preferences.ProcessAggregation
	ui.Column().Style(s.Gap(kit.GetTheme().Space(2))).Children(func() {
		kit.SettingSection(kit.SettingSectionOpt{Title: d.t("settings.process.aggregation")}, func() {
			for _, option := range []struct {
				label   string
				enabled *bool
			}{
				{"settings.process.reasoning", &aggregation.Reasoning},
				{"settings.process.tools", &aggregation.Tools},
				{"settings.process.progress.replies", &aggregation.ProgressReplies},
				{"settings.process.subagent.messages", &aggregation.SubagentMessages},
			} {
				label := d.t(option.label)
				kit.FormRow(kit.FormRowOpt{Title: label, Description: "", Trailing: func() {
					toggle(option.enabled, fmt.Sprintf(d.t("settings.process.toggle"), label))
				}})
			}
		})
		kit.RowDescription(d.t("settings.process.aggregation.hint"))
	})
}

// hooksSettingsView 显示 Hook 列表或一项的配置详情。
func (d *Desktop) hooksSettingsView() {
	if d.settingsItemOpen && d.settingsItem < len(d.hooks) {
		info := d.hooks[d.settingsItem]
		matcher := info.Matcher
		if matcher == "" || matcher == "*" {
			matcher = d.t("settings.all")
		}
		kit.SettingSection(kit.SettingSectionOpt{}, func() {
			kit.FormRow(kit.FormRowOpt{Title: d.t("hook.event"), Trailing: func() { kit.SettingValue(string(info.Event)) }})
			kit.FormRow(kit.FormRowOpt{Title: d.t("hook.matcher"), Description: matcher})
			kit.FormRow(kit.FormRowOpt{Title: d.t("hook.handler"), Description: cmp.Or(info.Handler, d.t("settings.unset"))})
			kit.FormRow(kit.FormRowOpt{Title: d.t("hook.timeout"), Trailing: func() { kit.SettingValue(fmt.Sprintf(d.t("hook.timeout.value"), info.TimeoutSeconds)) }})
			kit.FormRow(kit.FormRowOpt{Title: d.t("hook.source"), Description: cmp.Or(info.SourcePath, d.t("settings.unset"))})
		})
		return
	}
	if len(d.hooks) == 0 {
		kit.FieldMessage(kit.MessageDescription, d.t("settings.hooks.empty"))
		return
	}
	kit.SettingSection(kit.SettingSectionOpt{Footer: d.t("settings.config.note")}, func() {
		for i, info := range d.hooks {
			kit.FormRow(kit.FormRowOpt{Title: string(info.Event), Description: info.Handler, Open: func() { d.settingsItem, d.settingsItemOpen = i, true; d.settingsChanged.Notify() }})
		}
	})
}

// getSkillsAgent 返回 Skill 页筛选的 Agent：用户选过的，否则 default，没有 default 时取第一个 Agent。
func (d *Desktop) getSkillsAgent() string {
	if d.skillsAgent != "" {
		return d.skillsAgent
	}
	if len(d.agents) > 0 && !slices.ContainsFunc(d.agents, func(agent runtime.AgentInfo) bool { return agent.Name == "default" }) {
		return d.agents[0].Name
	}
	return "default"
}

// skillsSettingsView 绘制 Agent 筛选和对应的 Skill 开关及详情。
func (d *Desktop) skillsSettingsView() {
	if d.settingsItemOpen && d.settingsItem < len(d.configuredSkills) {
		info := d.configuredSkills[d.settingsItem]
		kit.SettingSection(kit.SettingSectionOpt{}, func() {
			kit.FormRow(kit.FormRowOpt{Title: d.t("skill.description"), Description: cmp.Or(info.Description, d.t("settings.unset"))})
			kit.FormRow(kit.FormRowOpt{Title: d.t("executor"), Trailing: func() { kit.SettingValue(info.Executor) }})
			kit.FormRow(kit.FormRowOpt{Title: d.t("skill.path"), Description: info.Path})
		})
		return
	}
	// 1. 有 Agent 列表时可以按 Agent 筛选。
	if len(d.agents) > 0 {
		names := make([]string, len(d.agents))
		for index, agent := range d.agents {
			names[index] = agent.Name
		}
		kit.SettingSection(kit.SettingSectionOpt{}, func() {
			agent := d.getSkillsAgent()
			selected := ui.NewSignal(agent)
			kit.FormRow(kit.FormRowOpt{Title: d.t("agent"), Description: d.t("skills.agent.hint"), Select: selected, Choices: kit.SelectOpt{Options: selectOptions(names, names), Searchable: true, SearchPlaceholder: d.t("filter.agents")}}).OnChange(func() { d.skillsAgent = selected.Peek(); d.loadHooksOrSkills("skills") })
		})
	}
	// 2. 技能列表。
	if len(d.configuredSkills) == 0 && !d.settingsLoading {
		kit.FieldMessage(kit.MessageDescription, d.t("no.skills.available"))
		return
	}
	kit.SettingSection(kit.SettingSectionOpt{}, func() {
		for i, info := range d.configuredSkills {
			on := ui.NewSignal(!info.Disabled)
			kit.FormRow(kit.FormRowOpt{Title: info.Name, Description: info.Description, Open: func() { d.settingsItem, d.settingsItemOpen = i, true; d.settingsChanged.Notify() }, Switch: on, SwitchLabel: fmt.Sprintf(d.t("skill.enable"), info.Name), Disabled: func() bool {
				return d.settingsLoading || d.settingsError != nil || d.client == nil || d.serverConnection.skillSaving
			}}).OnChange(func() { d.setSkillDisabled(info, !on.Peek(), nil) })
		}

	})
}

// loadHooksOrSkills 读取设置页的 Hook 或所选 Agent 的完整 Skill 目录。
func (d *Desktop) loadHooksOrSkills(page string) {
	// 1. 绑定当前设置查询，迟到结果不串页。
	if d.client == nil {
		return
	}
	d.settingsRequest++
	request := d.settingsRequest
	d.settingsLoading = true
	client := d.client
	server, foreground, ctx := d.serverConnection, d.foregroundRequest, cmp.Or(d.foregroundCtx, d.ctx)
	if page == "hooks" {
		d.tasks.Go(func() {
			hooks, err := client.GetHooks(ctx)
			d.window.Update(func() {
				defer d.settingsChanged.Notify()
				if !d.isForegroundServerRequest(server, foreground) || d.settingsRequest != request {
					return
				}
				d.settingsLoading = false
				d.settingsError = err
				if err == nil {
					d.hooks = hooks
				}
			})
		})
		return
	}
	agentName := d.getSkillsAgent()
	d.tasks.Go(func() {
		skills, err := client.GetSkills(ctx, &runtimeclient.GetSkillsRequest{AgentName: agentName, IncludeDisabled: true})
		d.window.Update(func() {
			defer d.settingsChanged.Notify()
			if !d.isForegroundServerRequest(server, foreground) || d.settingsRequest != request {
				return
			}
			d.settingsLoading = false
			d.settingsError = err
			if err == nil {
				d.configuredSkills = skills
			}
		})
	})
}

// setSkillDisabled 保存即时开关，详情入口不写配置。
func (d *Desktop) setSkillDisabled(info skill.SkillInfo, disabled bool, onError func(error)) {
	server := d.serverConnection
	// 2. 每台服务器一次保存一个开关，回执在窗口线程处理。
	server.skillSaving = true
	d.settingsChanged.Notify()
	client, ctx := server.client, cmp.Or(server.ctx, d.ctx)
	d.tasks.Go(func() {
		result, err := client.SetSkillDisabled(ctx, info.Name, disabled)
		d.window.Update(func() {
			defer d.settingsChanged.Notify()
			server.skillSaving = false
			if d.closed {
				return
			}
			if err != nil {
				if onError != nil {
					onError(err)
				} else {
					d.showFailure(err)
				}
				return
			}
			if server != d.serverConnection {
				return
			}
			// 3. 刷新当前管理目录和已请求的输入补全。
			conversationID := d.workspace.record.ID
			completionKey := getSkillCatalogKey(conversationID, d.newAgent, d.newExecutor, d.newDirectory)
			managementKey := skillCatalogKey{ConversationID: conversationID, IncludeDisabled: true}
			management := d.skillCatalogs[managementKey]
			reloadCompletion := d.skillCatalogs[completionKey] != nil
			clear(d.skillCatalogs)
			if management != nil {
				skills := slices.Clone(management.Skills)
				if i := slices.IndexFunc(skills, func(item skill.SkillInfo) bool { return item.Name == info.Name }); i >= 0 {
					skills[i].Disabled = disabled
				}
				d.refreshSkillCatalog(managementKey, skills)
			}
			if reloadCompletion {
				d.loadSkillCatalog(completionKey)
			}
			if d.page == "skills" {
				d.loadHooksOrSkills("skills")
			}
			if slices.Contains(result.PendingConversationIDs, conversationID) {
				d.showToast(kit.ToastOpt{Title: d.t("skill.saved.pending"), Kind: kit.ToastInfo})
			}
		})
	})
}

// confirmationView 在独立弹窗中处理删除、撤回、改名与离开确认；Enter 确认、Esc 取消，改名时输入框按 Enter 提交。
func (d *Desktop) confirmationView() {
	// 1. 弹窗不依赖已隐藏的列表行；标题和确认按钮随确认类型变化。
	open := ui.NewSignal(d.confirmOpen)
	ui.Watch(func() bool { d.dialogsChanged.Get(); return d.confirmOpen }, func(v, _ bool) { open.Set(v) })
	ui.Watch(open.Get, func(v, _ bool) {
		if !v && d.confirmOpen {
			d.confirmOpen = false
			d.confirmError, d.confirmPending = nil, false
			d.dialogsChanged.Notify()
		}
	})
	build := func() kit.DialogOpt {
		opt := kit.DialogOpt{Title: d.t("discard.unsaved.changes"), ConfirmLabel: d.t("discard"), ConfirmDisabled: func() bool { d.dialogsChanged.Get(); return d.confirmPending }, OnConfirm: func() { d.submitConfirmation(); open.Set(d.confirmOpen) }}
		switch d.confirm.Kind {
		case "session-agent":
			opt.Title = fmt.Sprintf(d.t("session.agent.confirm"), d.confirm.Name)
			opt.Description = d.t("session.agent.handoff")
			opt.ConfirmLabel = d.t("session.agent.switch")
		case "world-save", "world-join":
			if d.confirmOpen {
				opt.Title, opt.Description, opt.ConfirmLabel = d.t("world.confirm"), d.worldRestartWarning(), d.t("world.save")
			}
		case "delete-conversation":
			opt.Title, opt.ConfirmLabel, opt.Danger = fmt.Sprintf(d.t("delete.conversation.confirm"), d.confirm.Name), d.t("delete"), true
		case "delete-agent":
			opt.Title, opt.ConfirmLabel, opt.Danger = fmt.Sprintf(d.t("agent.delete.confirm"), d.confirm.Name), d.t("delete"), true
			opt.Description = d.t("agent.delete.warning")
		case "delete-provider":
			opt.Title, opt.ConfirmLabel, opt.Danger = fmt.Sprintf(d.t("delete.provider.confirm"), d.confirm.ProviderID), d.t("delete"), true
		case "delete-executor":
			opt.Title, opt.ConfirmLabel, opt.Danger = fmt.Sprintf(d.t("executor.delete.confirm"), d.confirm.ExecutorID), d.t("delete"), true
		case "withdraw":
			opt.Title, opt.ConfirmLabel, opt.Danger = fmt.Sprintf(d.t("withdraw.input.confirm"), d.confirm.Name), d.t("withdraw"), true
		case "rename-project":
			opt.Title, opt.ConfirmLabel = d.t("sidebar.project.rename"), d.t("rename")
		case "delete-project":
			opt.Title, opt.ConfirmLabel, opt.Danger = fmt.Sprintf(d.t("sidebar.project.deleteConfirm"), d.confirm.Name), d.t("delete"), true
		case "rename":
			opt.Title, opt.ConfirmLabel = d.t("rename.conversation"), d.t("rename")
		}
		// 2. 改名弹窗有标题输入；失败的错误显示在正文里。
		rename := d.confirm.Kind == "rename" || d.confirm.Kind == "rename-project"
		opt.FocusInput = rename
		return opt
	}
	body := func(confirm func()) {
		if d.confirm.Kind == "rename" || d.confirm.Kind == "rename-project" {
			kit.Field(kit.FieldOpt{Label: d.t("title")}, func() ui.Element {
				return d.settingsTextInput(&d.renameText, kit.InputOpt{}).OnSubmit(confirm).Element.AutoFocus()
			})
		}
		ui.Dynamic(func() {
			d.dialogsChanged.Get()
			if d.confirmError == nil {
				return
			}
			if d.confirm.Kind == "rename-project" || d.confirm.Kind == "delete-project" {
				kit.FieldMessage(kit.MessageError, d.confirmError.Error()).Style(s.Width(s.Fill), s.MinWidth(0))
			} else {
				d.errorMessageView(d.confirmError)
			}
		})
	}
	// 3. 普通确认不占用正文空间，只有改名和错误提示需要正文。
	ui.DynamicOn(func() bool {
		d.dialogsChanged.Get()
		return d.confirm.Kind == "rename" || d.confirm.Kind == "rename-project" || d.confirmError != nil
	}, func(hasBody bool) {
		if hasBody {
			kit.DialogDynamic(open, build, body)
		} else {
			kit.DialogDynamic(open, build, nil)
		}
	})
}

// submitConfirmation 执行弹窗原目标，失败保持弹窗与错误可见。
func (d *Desktop) submitConfirmation() {
	defer d.dialogsChanged.Notify()
	defer d.settingsChanged.Notify()
	// 1. 离开只放弃设置草稿，不丢其他对话输入。
	request := d.confirm
	if request.Kind == "session-agent" {
		d.confirmOpen = false
		d.confirm = confirmation{}
		d.setSessionAgent(request.agentTab, request.previousAgent, request.agentRequest)
		return
	}
	if request.Kind == "close-file-tabs" {
		d.discardFileTabs(request.closingWorkspace, request.closingTab)
		d.confirmOpen = false
		d.confirm = confirmation{}
		return
	}
	if request.Kind == "world-save" || request.Kind == "world-join" {
		d.saveWorldSettings(request.Kind == "world-join")
		return
	}
	if request.Kind == "close-settings-editor" {
		d.confirmOpen = false
		d.closeSettingsEditor(request.Page)
		return
	}
	if request.Kind == "select-executor" {
		d.executorDraft = nil
		d.confirmOpen = false
		d.openExecutor(request.Executor, request.ExecutorID)
		return
	}
	if request.Kind == "switch-server" {
		d.worldSaved = nil
		d.agentDraft = nil
		d.providerDraft = nil
		d.providerBaseline = nil
		d.executorDraft = nil
		d.executorBaseline = nil
		d.confirmOpen = false
		d.forceSwitchServer(request.ServerID)
		return
	}
	if request.Kind == "navigate" || request.Kind == "navigate-conversation" || request.Kind == "navigate-project" {
		d.worldSaved = nil
		d.agentDraft = nil
		d.providerDraft = nil
		d.providerBaseline = nil
		d.executorDraft = nil
		d.executorBaseline = nil
		d.confirmOpen = false
		switch {
		case request.Kind == "navigate":
			d.navigate(request.Page)
		case request.Kind == "navigate-project":
			d.startProjectConversation(request.Server, request.Location)
		case request.Conversation.ID == "":
			d.openNewConversation()
		default:
			d.openSidebarConversation(cmp.Or(request.Server, d.serverConnection), request.Conversation)
		}
		return
	}
	// 2. 写请求捕获弹窗目标，返回错误时不关闭。
	d.confirmOpen = true
	server := cmp.Or(request.Server, d.serverConnection)
	projectWrite := request.Kind == "rename-project" || request.Kind == "delete-project"
	if !d.isPooledServer(server) || server.client == nil || server.clientStopped {
		d.confirmError = runtimeclient.ErrConnectionLost
		if projectWrite {
			d.confirmError = d.getProjectOperationError(d.confirmError)
		}
		return
	}
	d.confirmPending = true
	d.confirmError = nil
	client, ctx := server.client, cmp.Or(server.ctx, d.ctx)
	if request.Server == nil {
		ctx = cmp.Or(d.foregroundCtx, d.ctx)
	}
	foreground := d.foregroundRequest
	d.confirmRequest++
	requestID := d.confirmRequest
	title := d.renameText
	d.tasks.Go(func() {
		var err error
		switch request.Kind {
		case "rename-project":
			err = client.SetProjectName(ctx, request.Location, strings.TrimSpace(title))
		case "delete-project":
			err = client.DeleteProject(ctx, request.Location)
		case "delete-conversation":
			err = client.DeleteConversation(ctx, &runtimeclient.DeleteConversationRequest{ConversationID: request.Conversation.ID})
		case "delete-agent":
			_, err = client.DeleteAgent(ctx, request.Name)
		case "delete-provider":
			_, err = client.DeleteProvider(ctx, request.ProviderID)
		case "delete-executor":
			_, err = client.DeleteExecutor(ctx, request.ExecutorID)
		case "withdraw":
			_, err = client.WithdrawInput(ctx, request.Conversation.ID, request.ItemID, false)
		case "rename":
			err = client.SetConversationTitle(ctx, request.Conversation.ID, title)
		}
		d.window.Update(func() {
			defer d.dialogsChanged.Notify()
			defer d.settingsChanged.Notify()
			d.handleConfirmationWriteResult(server, request, requestID, foreground, err)
		})
	})
}

// handleConfirmationWriteResult 接收确认操作的写入结果。
func (d *Desktop) handleConfirmationWriteResult(server *serverConnection, request confirmation, requestID, foreground uint64, err error) {
	tab := d.workspace.getRootSessionTab()
	projectWrite := request.Kind == "rename-project" || request.Kind == "delete-project"
	// 1. 写入成功后先刷新侧栏，不依赖发起操作的弹窗是否还在。
	if err == nil {
		switch request.Kind {
		case "delete-agent":
			if d.isPooledServer(server) {
				server.agentsRequested = false
				d.loadAgents(server)
			}
		case "delete-executor":
			if d.isPooledServer(server) {
				server.executorsRequested = false
				d.loadExecutors(server)
			}
		case "rename-project", "delete-project":
			d.refreshSidebarServer(server, request.Location)
		case "delete-conversation":
			key := draftKey{cmp.Or(server.serverID, server.profileID), request.Conversation.ID}
			if workspace := d.openedConversations[key]; workspace != nil {
				for terminal := range workspace.terminalTabs {
					terminal.phase = terminalExited
					terminal.state.Close()
				}
				delete(d.openedConversations, key)
			}
			delete(d.parkedDrafts, key)
			delete(d.preferences.ConversationLayouts[key.ServerID], key.ConversationID)
			d.savePreferencesWithToast()
			fallthrough
		case "rename":
			d.refreshSidebarServer(server, getSidebarWorkLocation(request.Conversation))
		}
	}
	// 2. 只有仍匹配的弹窗可以关闭或显示错误。
	if d.closed || d.confirmRequest != requestID || !d.confirmOpen || d.confirm.Kind != request.Kind || d.confirm.Server != request.Server || d.confirm.Location != request.Location || d.confirm.Conversation.ID != request.Conversation.ID || request.Server == nil && (d.serverConnection != server || foreground != d.foregroundRequest) {
		return
	}
	d.confirmPending = false
	if !d.isPooledServer(server) {
		err = cmp.Or(err, runtimeclient.ErrConnectionLost)
	}
	if projectWrite {
		d.handleProjectWriteResult(server, request.Location, err)
		return
	}
	d.confirmError = err
	if err != nil {
		return
	}
	d.confirmOpen = false
	d.showConfirmationSuccess(request)
	if request.Kind == "delete-agent" {
		d.closeSettingsEditor("agents")
		if d.newAgent == request.Name {
			d.newAgent = "default"
		}
		if strings.HasPrefix(d.newModel, request.Name+"/") && slices.ContainsFunc(d.agents, func(info runtime.AgentInfo) bool {
			return info.Name == request.Name && info.Type.IsExternal()
		}) {
			d.newModel, d.newEffort = "", ""
		}
		d.loadAgentSettings()
		d.loadModels(tab, tab.getReadingTarget())
	}
	if request.Kind == "delete-provider" {
		d.closeSettingsEditor("providers")
		d.loadProviders()
		d.loadModels(tab, tab.getReadingTarget())
	}
	if request.Kind == "delete-executor" {
		d.closeExecutorEditor()
		d.executorConfigs = slices.DeleteFunc(d.executorConfigs, func(cfg defs.ExecutorConfig) bool { return cfg.ID == request.ExecutorID })
		if d.getThisComputer(d.profileID).ExecutorID == request.ExecutorID {
			d.forgetThisComputer(d.profileID)
			d.savePreferencesWithToast()
		}
		clear(d.skillCatalogs)
		d.loadExecutorConfigs()
	}
	if request.Kind == "delete-conversation" && server == d.serverConnection && tab.workspace.record.ID == request.Conversation.ID {
		d.openConversation(defs.ConversationID(""), "")
	}
}

// handleProjectWriteResult 更新项目操作对话框；删除遇到新对话时刷新项目。
func (d *Desktop) handleProjectWriteResult(server *serverConnection, location defs.WorkLocation, err error) {
	// 1. 写入成功后关闭；其余错误留在对话框内供重试。
	if err == nil {
		d.confirmError, d.confirmOpen = nil, false
		return
	}
	d.confirmError = d.getProjectOperationError(err)
	var rpcErr *runtimeclient.ResponseError
	if errors.As(err, &rpcErr) && rpcErr.Code == runtimeprotocol.ErrorCodeRuntime && rpcErr.Message == "project still has conversations" {
		d.refreshSidebarServer(server, location)
	}
}

// showConfirmationSuccess 提示弹窗确认的写操作已完成。
func (d *Desktop) showConfirmationSuccess(request confirmation) {
	switch request.Kind {
	case "delete-conversation":
		d.showSuccess(d.t("conversation.deleted"), request.Name)
	case "rename":
		d.showSuccess(d.t("conversation.renamed"), d.renameText)
	case "withdraw":
		d.showSuccess(d.t("input.withdrawn"), request.Name)
	case "delete-agent":
		d.showSuccess(d.t("agent.deleted"), request.Name)
	case "delete-provider":
		d.showSuccess(d.t("provider.deleted"), request.ProviderID)
	case "delete-executor":
		d.showSuccess(d.t("executor.deleted"), request.ExecutorID)
	}
}

// fontSizeSettings 五档预设只写入三项字号，微调后按实际字号重新匹配。
func (d *Desktop) fontSizeSettings(save func(func())) {
	// 1. 平台行为：触控和桌面使用各自的阅读字号。
	presets := [5][3]int{{12, 11, 11}, {13, 12, 12}, {14, 12, desktopTerminalFontSize}, {16, 14, 15}, {18, 16, 17}}
	if d.isTouchPlatform() {
		presets = [5][3]int{{13, 11, 8}, {14, 12, 9}, {15, 13, touchTerminalFontSize}, {17, 15, 12}, {19, 17, 14}}
	}
	p := &d.preferences
	fields := [3]*int{&p.BodyFontSize, &p.CodeFontSize, &p.TerminalFontSize}
	sizes := [3]int{p.BodyFontSize, p.CodeFontSize, p.TerminalFontSize}
	for i, v := range sizes {
		if v == 0 {
			sizes[i] = presets[2][i]
		}
	}
	reset := func() {
		save(func() {
			p.BodyFontSize, p.CodeFontSize, p.TerminalFontSize = 0, 0, 0
			p.LineSpacing, p.RowDensity = 0, 0
		})
	}
	// 2. 标准档随平台默认值，其余档位与独立微调写入实际值。
	kit.SettingSection(kit.SettingSectionOpt{Title: d.t("fontsize.title")}, func() {
		segments := func(title string, keys []string, index int, change func(int)) {
			options := make([]kit.SelectOption, len(keys))
			for i, key := range keys {
				options[i] = kit.SelectOption{Value: key, Label: d.t("fontsize." + key)}
			}
			selected := ""
			if index >= 0 && index < len(keys) {
				selected = keys[index]
			}
			value := ui.NewSignal(selected)
			kit.FormRow(kit.FormRowOpt{Title: d.t("fontsize." + title), Select: value, Choices: kit.SelectOpt{Options: options, Placeholder: d.t("fontsize.custom")}}).OnChange(func() { save(func() { change(slices.Index(keys, value.Peek())) }) })
		}
		selected := slices.Index(presets[:], sizes)
		segments("preset", []string{"tiny", "small", "standard", "large", "xl"}, selected, func(index int) {
			for i, v := range presets[index] {
				if index == 2 {
					v = 0
				}
				*fields[i] = v
			}
		})
		for i, key := range []string{"fontsize.body", "fontsize.code", "terminal"} {
			kit.FormRow(kit.FormRowOpt{Title: d.t(key), Trailing: func() {
				sig := ui.NewSignal(sizes[i])
				minSize, maxSize := 10, 24
				if key == "terminal" {
					minSize, maxSize = kit.TerminalFontSizeMin, kit.TerminalFontSizeMax
				}
				kit.Stepper(sig, minSize, maxSize, "pt").OnChange(func() { save(func() { *fields[i] = sig.Peek() }) })
			}})
		}
		spacing := []float32{.9, 0, 1.15}
		for _, key := range []string{"line", "row"} {
			index := p.RowDensity + 1
			if key == "line" {
				index = slices.Index(spacing, p.LineSpacing)
			}
			kit.FormRow(kit.FormRowOpt{Title: d.t("fontsize." + key), Trailing: func() {
				sig := ui.NewSignal(max(0, min(index, 2)))
				kit.StepperOptions(sig, []string{d.t("fontsize.tight"), d.t("fontsize.standard"), d.t("fontsize.loose")}).OnChange(func() {
					save(func() {
						index := sig.Peek()
						if key == "line" {
							p.LineSpacing = spacing[index]
						} else {
							p.RowDensity = index - 1
						}
					})
				})
			}})
		}

		kit.FormRow(kit.FormRowOpt{Title: d.t("fontsize.reset"), Action: reset})
	})
}
