package desktop

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/skill"
	"github.com/egoist/mygo/ui"
)

// settingsPages 是设置导航的页面顺序。
var settingsPages = []string{"general", "providers", "agents", "executors", "hooks", "skills", "world"}

// settingControlWidth 是设置行右侧下拉和输入控件的统一宽度。
const settingControlWidth = 200

// navigate 切换设置页面；未保存 Provider 或 Executor 原文需要确认放弃。
func (d *Desktop) navigate(page string) {
	// 1. 页面变更前检查编辑草稿。
	if page != d.page && (d.isProviderDirty() || d.isExecutorDirty() || d.isAgentDirty() || d.isWorldDirty()) {
		d.confirm = confirmation{Kind: "navigate", Page: page}
		d.confirmOpen = true
		return
	}
	// 2. 进入设置页时右 Dock 暂时收起、侧栏暂时显示（设置导航在侧栏里），回到对话后各自恢复；临时状态不写入偏好。
	workspace := &d.preferences.Workspace
	if page != "" && d.page == "" {
		if workspace.Right.Open {
			d.rightDockHiddenBySettings = true
			workspace.Right.Open = false
		}
		if workspace.IsNarrow() {
			d.sidebarDrawerOpenedBySettings = true
		} else if !workspace.SidebarOpen {
			d.sidebarShownBySettings = true
		}
		workspace.ShowSidebar()
	}
	if page == "" && d.rightDockHiddenBySettings {
		d.rightDockHiddenBySettings = false
		workspace.Right.Open = true
	}
	if page == "" && d.sidebarShownBySettings {
		d.sidebarShownBySettings = false
		workspace.SidebarOpen = false
	}
	if page == "" && d.sidebarDrawerOpenedBySettings {
		d.closeSidebarDrawer()
	}
	if page != d.page {
		if d.cancelWorldSettings != nil {
			d.cancelWorldSettings()
			d.cancelWorldSettings = nil
		}
		d.worldSaved = nil
		d.worldRestarting = false
		d.worldChangeOpen = false
		d.worldSaving = false
	}
	d.page = page
	d.settingsRequest++
	d.settingsLoading = false
	d.settingsError = nil
	d.loadSettingsPage(page)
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

// settingsNavView 绘制设置打开时的左侧栏：标题加返回按钮，下面是各设置页，选中页高亮。
func (d *Desktop) settingsNavView(c *ui.Context) {
	// 1. 标题栏：返回按钮在最左，其后是「设置」。
	t := kit.GetTheme(c)
	icons := map[string]*ui.SVG{"general": kit.IconSettings, "providers": kit.IconServerCog, "agents": kit.IconBot, "executors": kit.IconTerminal, "hooks": kit.IconWebhook, "skills": kit.IconBookOpen, "world": kit.IconServerCog}
	ui.Column(c).Fill().Gap(0).Children(func() {
		header := func() ui.Element {
			return ui.Row(c).Padding(0, t.Space(3)).Gap(t.Space(2)).AlignItems(ui.Center).Children(func() {
				back := d.t("settings.back")
				if kit.IconButtonWith(c.Key("settings-back"), kit.IconChevronLeft, back, kit.IconButtonOpt{Size: kit.IconButtonCompact, Tooltip: back}).Clicked() {
					closeInNavigate := t.Style.ChromeStyle == kit.ChromeStyleMinimal && d.sidebarDrawerOpenedBySettings
					d.navigate("")
					if !closeInNavigate {
						d.closeSidebarDrawer()
					}
				}
				t.TextRole(ui.Text(c, d.t("settings")).SingleLine().Shrink(1), kit.TextUI)
			})
		}
		if t.Style.WorkspaceStyle == kit.WorkspaceStyleIsland {
			header().Height(t.Metrics.TabBarHeight).Shrink(0)
		} else {
			kit.PanelTopBar(c, header)
		}
		// 2. 每个页面一行，与对话侧栏共用整宽列表样式。
		panelListViewport(ui.Scroll(c.Key("settings-nav-list")), 0).Gap(0).Children(func() {
			for _, page := range settingsPages {
				title := d.getSettingsPageTitle(page)
				if kit.PanelListRow(c.Key("settings-nav:"+page), kit.ListRowOpt{Icon: icons[page], Title: title, Selected: page == d.page}).FillWidth().Label(title).Clicked() {
					d.navigate(page)
					d.closeSidebarDrawer()
				}
			}
		})
	})
}

// closeSidebarDrawer 窄窗口里侧栏是抽屉：选定导航项后收起它。
func (d *Desktop) closeSidebarDrawer() {
	d.sidebarDrawerOpenedBySettings = false
	if d.preferences.Workspace.IsNarrow() {
		d.preferences.Workspace.ToggleSidebar()
	}
}

// settingsView 绘制当前设置页：页标题、页头操作和各页内容。
func (d *Desktop) settingsView(c *ui.Context) {
	// 1. 页头的应用与撤销只记录意图，等本页字段处理完本帧输入后再执行。
	apply, revert := false, false
	pageKey := d.page
	if d.page == "providers" && d.providerDraft != nil && d.providerDraft.EditingID == "" {
		pageKey = "providers:new"
	}
	page := kit.SettingPage(c.Key(pageKey), d.getSettingsPageTitle(d.page), func() { d.settingsActionsView(c, &apply, &revert) }, func() {
		if d.settingsError != nil {
			ui.Row(c).Gap(kit.GetTheme(c).Space(2)).AlignItems(ui.Center).Children(func() {
				d.errorMessageView(c, d.settingsError).Shrink(1)
				if kit.Button(c, d.t("retry")).Clicked() {
					d.navigate(d.page)
				}
			})
		}
		if d.settingsLoading {
			kit.InlineHint(c, d.t("loading"), true)
		}
		switch d.page {
		case "world":
			d.worldSettingsView(c)
		case "general":
			d.generalSettingsView(c)
		case "providers":
			d.providersView(c)
		case "agents":
			d.agentsSettingsView(c)
		case "executors":
			d.executorsSettingsView(c)
		case "hooks":
			d.configNoteView(c)
			d.hooksSettingsView(c)
		case "skills":
			d.configNoteView(c)
			d.skillsSettingsView(c)
		}
	})
	// 2. 切换页面时渐显。
	shown := ui.Local(page, settingsPageKey{}, func() string { return d.page })
	changed := ui.Local(page, settingsChangedKey{}, func() time.Time { return time.Time{} })
	if *shown != d.page {
		*shown = d.page
		*changed = c.Now()
	}
	if !changed.IsZero() {
		elapsed := c.Now().Sub(*changed)
		if elapsed < panelFadeDuration {
			page.Opacity(max(0, float32(elapsed)/float32(panelFadeDuration)))
			c.AnimationFrame()
		}
	}
	if revert {
		if d.page == "world" {
			d.resetWorldDraft()
		} else if d.page == "providers" {
			d.providerDraft = cloneProviderDraft(d.providerBaseline)
		} else if d.page == "agents" {
			d.setAgentDraft(d.agentBaseline.definition, d.agentBaseline.editingName)
			d.agentError = nil
		} else if d.page == "executors" {
			d.executorDraft = cloneExecutorDraft(d.executorBaseline)
			d.executorTestSuccess = ""
			d.executorTestError = nil
			d.executorError = nil
		}
	}
	if apply {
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
}

// settingsActionsView 绘制当前设置页右侧的配置和草稿操作。
func (d *Desktop) settingsActionsView(c *ui.Context, apply, revert *bool) {
	// 1. 模型服务和 Agent 都把新增、撤销和保存放在页头，草稿可以提交时突出主按钮。
	draftActions := func(saving, changedOrNew bool, saveLabel string) {
		if kit.Button(c, d.t("revert")).Disabled(saving).Clicked() {
			*revert = true
		}
		canApply := d.client != nil && !d.clientStopped && !saving && changedOrNew
		applyButton := kit.Button
		if canApply {
			applyButton = kit.PrimaryButton
		}
		if applyButton(c.Key("apply"), saveLabel).Disabled(!canApply).Clicked() {
			*apply = true
		}
	}
	if d.page == "providers" {
		if kit.Button(c, d.t("add.provider")).Clicked() {
			d.openProvider(defs.ProviderConfig{Protocol: "openai_chat"}, "", "")
		}
		if d.providerDraft != nil {
			draftActions(d.providerSaving, d.isProviderDirty() || d.providerDraft.EditingID == "", d.t("apply"))
		}
	}
	if d.page == "agents" {
		if kit.Button(c, d.t("agent.add")).Disabled(d.agentSaving || d.settingsLoading || d.settingsError != nil).Clicked() {
			d.openAgentSettings("")
		}
		if d.agentDraft != nil {
			draftActions(d.agentSaving, d.isAgentDirty() || d.agentDraft.editingName == "", d.t("agent.save"))
		}
	}
	// 2. Executor 页：新增 SSH Executor；编辑草稿时提供撤销、测试连接与应用。
	if d.page == "executors" {
		if kit.Button(c.Key("add-ssh-executor"), d.t("executor.add.ssh")).Clicked() {
			d.openExecutor(defs.ExecutorConfig{Kind: defs.ExecutorKindSSH}, "")
		}
		if d.executorDraft != nil {
			if kit.Button(c.Key("executor-revert"), d.t("revert")).Disabled(d.executorSaving).Clicked() {
				*revert = true
			}
			testLabel := d.t("executor.test")
			if d.executorTesting {
				testLabel = d.t("executor.testing")
			}
			canTest := d.client != nil && !d.clientStopped && !d.executorTesting && d.executorDraft.Address != "" && d.executorDraft.WorkspaceDirectory != ""
			if kit.Button(c.Key("executor-test"), testLabel).Disabled(!canTest).Clicked() {
				d.testExecutor()
			}
			canApply := d.client != nil && !d.clientStopped && !d.executorSaving && (d.isExecutorDirty() || d.executorDraft.EditingID == "")
			applyButton := kit.Button
			if canApply {
				applyButton = kit.PrimaryButton
			}
			if applyButton(c.Key("apply"), d.t("apply")).Disabled(!canApply).Clicked() {
				*apply = true
			}
		}
	}
	if d.isWorldDirty() && !d.worldRestarting {
		kit.RowDescription(c, d.t("world.dirty"))
		if kit.Button(c, d.t("world.discard")).Disabled(d.worldSaving).Clicked() {
			*revert = true
		}
		if kit.PrimaryButton(c, d.t("world.save")).Disabled(d.worldSaving).Clicked() {
			*apply = true
		}
	}
	// 3. World 通过保存并重启应用设置，其他页提供重载配置。
	if d.page != "world" && kit.GhostButton(c, d.t("reload.configuration")).Disabled(d.client == nil).Clicked() {
		d.reloadConfiguration()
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

// configNoteView 在只读设置页顶部说明数据来自 config.yaml。
func (d *Desktop) configNoteView(c *ui.Context) {
	kit.FieldMessage(c, kit.MessageDescription, d.t("settings.config.note"))
}

// settingSelectView 绘制设置行右侧的带边线下拉，返回本帧是否改动。
func (d *Desktop) settingSelectView(c *ui.Context, key, label string, value *string, opt kit.SelectOpt) bool {
	opt.Label, opt.Placeholder, opt.Bordered = label, label, true
	return kit.Select(c.Key(key), value, opt).Width(settingControlWidth).Changed()
}

// keyValueSection 按行编辑键值。删除后聚焦下一行的名称，末行删除后聚焦添加按钮。
func (d *Desktop) keyValueSection(c *ui.Context, title string, rows *[]*keyValueDraft, opt keyValueSectionOpt) {
	removed := -1
	kit.SettingSection(c, title, func() {
		for i, row := range *rows {
			kit.SettingRow(c.Key(row), "", "", func() {
				name := kit.TextInput(c.Key("name"), &row.Name).Label(d.t("header.name")).Placeholder(d.t("header.name")).Width(opt.nameWidth)
				if removed >= 0 && i == removed+1 {
					name.Focus()
				}
				kit.TextInput(c.Key("value"), &row.Value).Label(d.t("header.value")).Placeholder(d.t("header.value")).Width(opt.valueWidth)
				var remove ui.Element
				if opt.removeIcon != nil {
					remove = kit.IconButtonTip(c.Key("remove"), opt.removeIcon, opt.removeLabel)
				} else {
					remove = kit.Button(c.Key("remove"), opt.removeLabel)
				}
				if remove.Clicked() {
					removed = i
				}
			})
		}
		kit.SettingRow(c.Key("add"), opt.addTitle, opt.addHint, func() {
			add := kit.Button(c, opt.addLabel)
			if removed >= 0 && removed == len(*rows)-1 {
				add.Focus()
			}
			if add.Clicked() {
				*rows = append(*rows, &keyValueDraft{})
			}
		})
	})
	if removed >= 0 {
		*rows = slices.Delete(*rows, removed, removed+1)
	}
}

// generalSettingsView 绘制通用设置，即时应用并保存偏好。
func (d *Desktop) generalSettingsView(c *ui.Context) {
	// 1. 分别选择明暗、样式和配色；标记默认样式和配色。
	before := d.preferences
	kit.SettingSection(c, d.t("settings.theme"), func() {
		kit.SettingRow(c, d.t("appearance"), d.t("appearance.hint"), func() {
			options := selectOptions([]string{"system", "light", "dark"}, []string{d.t("system"), d.t("light"), d.t("dark")})
			d.settingSelectView(c, "appearance", d.t("appearance"), &d.preferences.Theme, kit.SelectOpt{Options: options})
		})
		kit.SettingRow(c, d.t("style"), d.t("style.hint"), func() {
			presets := kit.StylePresets()
			options := make([]kit.SelectOption, 0, len(presets))
			for _, preset := range presets {
				label := cmp.Or(d.translations[d.preferences.Language]["style."+preset.ID], preset.Name)
				if preset.ID == defaultStyle {
					label = fmt.Sprintf(d.t("default.marker"), label)
				}
				options = append(options, kit.SelectOption{Value: preset.ID, Label: label})
			}
			d.settingSelectView(c, "style", d.t("style"), &d.preferences.Style, kit.SelectOpt{Options: options})
		})
		kit.SettingRow(c, d.t("palette"), d.t("palette.hint"), func() {
			presets := kit.PalettePresets()
			options := make([]kit.SelectOption, 0, len(presets))
			for _, preset := range presets {
				label := cmp.Or(d.translations[d.preferences.Language]["palette."+preset.ID], preset.Name)
				if preset.ID == defaultPalette {
					label = fmt.Sprintf(d.t("default.marker"), label)
				}
				options = append(options, kit.SelectOption{Value: preset.ID, Label: label})
			}
			d.settingSelectView(c, "palette", d.t("palette"), &d.preferences.Palette, kit.SelectOpt{Options: options})
		})
	})
	// 2. 界面：字体和恢复默认。
	fontNames := []string{"", kit.FontSans, "Noto Serif"}
	fontLabels := []string{d.t("font.system"), kit.FontSans, "Noto Serif"}
	kit.SettingSection(c, d.t("settings.interface"), func() {
		kit.SettingRow(c, d.t("body.font"), d.t("body.font.hint"), func() {
			d.settingSelectView(c, "body-font", d.t("body.font"), &d.preferences.BodyFont, kit.SelectOpt{Options: selectOptions(fontNames, fontLabels)})
		})
		kit.SettingRow(c, d.t("title.font"), d.t("title.font.hint"), func() {
			d.settingSelectView(c, "title-font", d.t("title.font"), &d.preferences.TitleFont, kit.SelectOpt{Options: selectOptions(fontNames, fontLabels)})
		})
		kit.SettingRow(c, d.t("restore.appearance.defaults"), "", func() {
			if kit.Button(c, d.t("restore")).Label(d.t("restore.appearance.defaults")).Clicked() {
				defaults := defaultPreferences()
				d.preferences.Theme = defaults.Theme
				d.preferences.Style = defaults.Style
				d.preferences.Palette = defaults.Palette
				d.preferences.BodyFont = ""
				d.preferences.TitleFont = ""
			}
		})
	})
	// 3. 语言与通知。
	kit.SettingSection(c, d.t("language"), func() {
		kit.SettingRow(c, d.t("language"), d.t("language.hint"), func() {
			d.settingSelectView(c, "language", d.t("language"), &d.preferences.Language, kit.SelectOpt{Options: selectOptions([]string{"zh-CN", "en"}, []string{"简体中文", "English"})})
		})
	})
	kit.SettingSection(c, d.t("settings.notifications"), func() {
		kit.SettingRow(c, d.t("notify.on.finish"), d.t("notify.on.finish.hint"), func() {
			kit.Switch(c.Key("notify-on-finish"), &d.preferences.NotifyOnFinish, "").Label(d.t("notify.on.finish"))
		})
	})
	// 4. 过程聚合：分别控制四类条目是否进组。
	aggregation := &d.preferences.ProcessAggregation
	ui.Column(c).Gap(kit.GetTheme(c).Space(2)).Children(func() {
		kit.SettingSection(c, d.t("settings.process.aggregation"), func() {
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
				kit.SettingRow(c.Key(option.label), label, "", func() {
					kit.Switch(c, option.enabled, "").Label(fmt.Sprintf(d.t("settings.process.toggle"), label))
				})
			}
		})
		kit.RowDescription(c, d.t("settings.process.aggregation.hint"))
	})
	// 5. 保存这次改动。
	if before.Theme != d.preferences.Theme || before.Style != d.preferences.Style || before.Palette != d.preferences.Palette || before.BodyFont != d.preferences.BodyFont || before.TitleFont != d.preferences.TitleFont || before.Language != d.preferences.Language || before.NotifyOnFinish != d.preferences.NotifyOnFinish || before.ProcessAggregation != d.preferences.ProcessAggregation {
		d.installMenu()
		if err := d.savePreferences(); err != nil {
			d.showToast(kit.ToastOpt{Title: d.t("preferences.were.not.saved"), Description: err.Error(), Kind: kit.ToastError})
		}
	}
}

// settingsItemView 绘制一条可展开的设置项及其行尾控件。
func (d *Desktop) settingsItemView(c *ui.Context, key, title, description, source string, raw any, muted bool, control, details func()) {
	if d.settingsExpanded == nil {
		d.settingsExpanded = make(map[string]bool)
	}
	// 1. 展开状态按设置项记在桌面上。
	t := kit.GetTheme(c)
	expandedKey := "settings:" + key
	expanded := d.settingsExpanded[expandedKey]
	chevron := kit.IconChevronRight
	if expanded {
		chevron = kit.IconChevronDown
	}
	ui.Column(c.Key(key)).Gap(0).Children(func() {
		item := ui.Row(c).FillWidth().Gap(t.Space(2)).AlignItems(ui.Center)
		if control != nil {
			item.Padding(0, t.Space(3), 0, 0)
		}
		item.Children(func() {
			row := kit.ListRow(c, kit.ListRowOpt{Icon: chevron, Title: title, Description: getSingleLine(description), Trailing: func() {
				if source != "" {
					kit.Badge(c, source, kit.BadgeNeutral)
				}
			}}).Grow(1).Shrink(1).MinWidth(0).Label(title).Expanded(expanded)
			if control != nil {
				row.Clip()
			}
			if muted {
				row.Opacity(.6)
			}
			if row.Clicked() {
				expanded = !expanded
				d.settingsExpanded[expandedKey] = expanded
			}
			if control != nil {
				control()
			}
		})
		// 2. 详情缩进到标题的文字起点：行首 12 + 图标位 16 + 间距 8。
		kit.DisclosureBody(c, expanded, func() {
			ui.Column(c).Gap(t.Space(2)).Padding(t.Space(1), t.Space(3), t.Space(3), t.Space(9)).Background(t.Colors.Editor).Children(func() {
				details()
				open := d.settingsExpanded["settings-raw:"+key]
				kit.Disclosure(c, d.t("raw.data"), &open, func() { d.jsonView(c, "raw:"+key, title, raw, kit.JSONOpt{}) })
				d.settingsExpanded["settings-raw:"+key] = open
			})
		})
	})
}

// executorsSettingsView 已移至 executors.go。

// hooksSettingsView 列出 Hook：事件、来源徽标（插件名或 config.yaml）、命令，点开看匹配条件、超时和来源文件。
func (d *Desktop) hooksSettingsView(c *ui.Context) {
	if len(d.hooks) == 0 && !d.settingsLoading {
		kit.FieldMessage(c, kit.MessageDescription, d.t("settings.hooks.empty"))
		return
	}
	kit.SettingSection(c, d.t("settings.hooks"), func() {
		for index, info := range d.hooks {
			source := cmp.Or(info.PluginName, "config.yaml")
			d.settingsItemView(c, fmt.Sprintf("hook:%d:%s", index, info.Key), string(info.Event), info.Handler, source, info, false, nil, func() {
				facts := []kit.Fact{{Label: d.t("hook.event"), Value: string(info.Event)}}
				if info.Matcher != "" {
					facts = append(facts, kit.Fact{Label: d.t("hook.matcher"), Value: info.Matcher})
				}
				facts = append(facts, kit.Fact{Label: d.t("hook.handler"), Value: info.Handler}, kit.Fact{Label: d.t("hook.timeout"), Value: fmt.Sprintf(d.t("hook.timeout.value"), info.TimeoutSeconds)})
				if info.PluginName != "" {
					facts = append(facts, kit.Fact{Label: d.t("hook.plugin"), Value: info.PluginName})
				}
				facts = append(facts, kit.Fact{Label: d.t("hook.source"), Value: info.SourcePath})
				kit.Facts(c, facts...)
			})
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
func (d *Desktop) skillsSettingsView(c *ui.Context) {
	// 1. 有 Agent 列表时可以按 Agent 筛选。
	if len(d.agents) > 0 {
		names := make([]string, len(d.agents))
		for index, agent := range d.agents {
			names[index] = agent.Name
		}
		kit.SettingSection(c, d.t("agent"), func() {
			kit.SettingRow(c, d.t("agent"), d.t("skills.agent.hint"), func() {
				agent := d.getSkillsAgent()
				if d.settingSelectView(c, "skills-agent", d.t("agent"), &agent, kit.SelectOpt{Options: selectOptions(names, names), Searchable: true, SearchPlaceholder: d.t("filter.agents")}) {
					d.skillsAgent = agent
					d.loadHooksOrSkills("skills")
				}
			})
		})
	}
	// 2. 技能列表。
	if len(d.configuredSkills) == 0 && !d.settingsLoading {
		kit.FieldMessage(c, kit.MessageDescription, d.t("no.skills.available"))
		return
	}
	kit.SettingSection(c, d.t("settings.skills"), func() {
		for _, info := range d.configuredSkills {
			d.settingsItemView(c, "skill:"+info.Executor+"/"+info.Name, info.Name, info.Description, info.Executor, info, info.Disabled, func() {
				d.skillSwitch(c, info, d.settingsLoading || d.settingsError != nil)
			}, func() {
				kit.Facts(c, kit.Fact{Label: d.t("executor"), Value: info.Executor}, kit.Fact{Label: d.t("skill.path"), Value: info.Path})
			})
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

// skillSwitch 显示服务端返回的 Skill 状态，点击后保存全局配置。
func (d *Desktop) skillSwitch(c *ui.Context, info skill.SkillInfo, loading bool) {
	// 1. 从已读取的目录取开关值，本帧点击只提交新值。
	server := d.serverConnection
	enabled := !info.Disabled
	blocked := loading || server.client == nil || server.skillSaving
	switchControl := kit.Switch(c.Key("skill-switch:"+info.Name), &enabled, "").
		Shrink(0).Label(fmt.Sprintf(d.t("skill.enable"), info.Name)).Disabled(blocked)
	if !switchControl.Changed() || blocked {
		return
	}
	// 2. 每台服务器一次保存一个开关，回执在窗口线程处理。
	server.skillSaving = true
	client, ctx := server.client, cmp.Or(server.ctx, d.ctx)
	d.tasks.Go(func() {
		result, err := client.SetSkillDisabled(ctx, info.Name, !enabled)
		d.window.Update(func() {
			server.skillSaving = false
			if d.closed || server != d.serverConnection {
				return
			}
			if err != nil {
				d.showFailure(err)
				return
			}
			// 3. 清理前台服务器的目录，重读设置页和已请求的输入补全。
			conversationID := d.workspace.record.ID
			completionKey := getSkillCatalogKey(conversationID, d.newAgent, d.newExecutor, d.newDirectory)
			reloadCompletion := d.skillCatalogs[completionKey] != nil
			clear(d.skillCatalogs)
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
func (d *Desktop) confirmationView(c *ui.Context) {
	// 1. 弹窗不依赖已隐藏的列表行；标题和确认按钮随确认类型变化。
	opt := kit.DialogOpt{Title: d.t("discard.unsaved.changes"), ConfirmLabel: d.t("discard"), ConfirmDisabled: d.confirmPending}
	switch d.confirm.Kind {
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
	var body func()
	if rename || d.confirmError != nil {
		body = func() {
			if rename {
				kit.Field(c, kit.FieldOpt{Label: d.t("title")}, func() ui.Element {
					return kit.TextInputWith(c.Key("rename"), &d.renameText, kit.InputOpt{}).AutoFocus()
				})
			}
			if d.confirmError != nil {
				if d.confirm.Kind == "rename-project" || d.confirm.Kind == "delete-project" {
					kit.FieldMessage(c, kit.MessageError, d.confirmError.Error()).FillWidth().MinWidth(0)
				} else {
					d.errorMessageView(c, d.confirmError)
				}
			}
		}
	}
	confirmed := kit.DialogWith(c, &d.confirmOpen, opt, body)
	if confirmed {
		d.submitConfirmation()
	}
	if !d.confirmOpen {
		d.confirmError, d.confirmPending = nil, false
	}
}

// submitConfirmation 执行弹窗原目标，失败保持弹窗与错误可见。
func (d *Desktop) submitConfirmation() {
	// 1. 离开只放弃设置草稿，不丢其他对话输入。
	request := d.confirm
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
	if request.Kind == "select-agent" {
		d.agentDraft = nil
		d.confirmOpen = false
		d.openAgentSettings(request.Name)
		return
	}
	if request.Kind == "select-provider" {
		d.providerDraft = nil
		d.providerBaseline = nil
		d.confirmOpen = false
		d.openProvider(request.Provider, request.ProviderID, request.CatalogID)
		return
	}
	if request.Kind == "select-executor" {
		d.executorDraft = nil
		d.executorBaseline = nil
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
		d.window.Update(func() { d.handleConfirmationWriteResult(server, request, requestID, foreground, err) })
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
		d.agentDraft = nil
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
		d.providerDraft = nil
		d.providerBaseline = nil
		d.loadProviders()
		d.loadModels(tab, tab.getReadingTarget())
	}
	if request.Kind == "delete-executor" {
		d.executorDraft = nil
		d.executorBaseline = nil
		d.executorTestSuccess = ""
		d.executorTestError = nil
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
