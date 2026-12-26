package app

import (
	"cmp"
	"slices"

	kit "github.com/VaalaCat/mygo-kit"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
)

// getExternalAgent 返回实际阅读的外部会话或草稿选中的外部模型提供方。
func (d *Desktop) getExternalAgent(tab *sessionTab) *runtime.AgentInfo {
	name := d.newAgent
	var binding *defs.ExternalSession
	if tab.workspace.record.ID != "" {
		record := tab.getSessionInfo().Session
		binding = record.External
		if binding == nil {
			return nil
		}
		name = record.AgentName

	}
	for i := range d.agents {
		if d.agents[i].Name == name && d.agents[i].Type.IsExternal() {
			return &d.agents[i]
		}
	}
	if binding != nil {
		return &runtime.AgentInfo{Name: name, Type: binding.AgentType}
	}
	return nil
}

// probeDraftOptions 在位置或选择改变时请求实际选项；过期响应不能覆盖新选择。
func (d *Desktop) probeDraftOptions(tab *sessionTab, agent *runtime.AgentInfo, refresh bool) {
	if agent == nil {
		d.draftProbe = nil
		d.draftOptions = nil
		tab.externalOptions = nil
		tab.externalMoreOpen.Set(false)
		return
	}
	location := runtime.ExternalAgentLocation{AgentName: agent.Name, ExecutorID: d.newExecutor, Cwd: d.newDirectory}
	if d.draftProbe == nil || d.draftProbe.ExternalAgentLocation != location {
		tab.externalOptions = nil
		d.draftOptions = nil
		tab.externalMoreOpen.Set(false)
	}
	selections := slices.Clone(d.draftOptions)
	if ref, err := defs.ParseModelRef(d.newModel); err == nil && ref.ModelID != "default" {
		selections = append([]defs.ExternalOptionSelection{{Kind: "model", Value: ref.ModelID}}, selections...)
	}
	if !refresh && d.draftProbe != nil && d.draftProbe.ExternalAgentLocation == location && slices.Equal(d.draftProbe.Selections, selections) {
		return
	}
	req := &runtime.AgentOptionsRequest{ExternalAgentLocation: location, Selections: selections, Refresh: refresh}
	d.draftProbe = req
	client := d.client
	d.tasks.Go(func() {
		options, err := client.GetAgentOptions(d.ctx, req)
		d.window.Update(func() {
			defer tab.optionsChanged.Notify()
			if d.closed || d.draftProbe != req || d.client != client {
				return
			}
			if err != nil {
				tab.externalOptions = nil
				tab.externalMoreOpen.Set(false)
				return
			}
			tab.externalOptions = &options
			d.loadModels(tab, tab.getReadingTarget())
		})
	})
}

func (d *Desktop) changeExternalOption(tab *sessionTab, choice defs.ExternalOptionSelection) {
	if tab.workspace.record.ID == "" {
		d.draftOptions = slices.DeleteFunc(d.draftOptions, func(v defs.ExternalOptionSelection) bool { return v.Kind == choice.Kind && v.ID == choice.ID })
		d.draftOptions = append(d.draftOptions, choice)
		return
	}
	client := d.client
	params := runtimeprotocol.SetSessionOptionParams{SessionParams: runtimeprotocol.SessionParams{ConversationID: tab.workspace.record.ID, SessionID: tab.sessionID}, ExternalOptionSelection: choice}
	d.tasks.Go(func() {
		if err := client.SetSessionOption(d.ctx, &params); err != nil {
			d.window.Update(func() {
				defer tab.optionsChanged.Notify()
				if !d.closed {
					d.showFailure(err)
				}
			})
		}
	})
}

func (d *Desktop) externalOptionSelect(tab *sessionTab, key, label string, g *defs.ExternalOptionGroup, ready, showLabel bool) {
	options := make([]kit.SelectOption, 0, len(g.Options))
	for _, v := range g.Options {
		options = append(options, kit.SelectOption{Value: v.Value, Label: cmp.Or(v.Label, v.Value)})
	}
	value := d.externalOptionValue(tab, g)
	kit.Select(value, kit.SelectOpt{Options: options, Label: label, ShowLabel: showLabel, Disabled: func() bool { return !ready }}).Key(key).Style(kit.ComposerTransition(kit.GetTheme())).OnChange(func() {
		d.changeExternalOption(tab, defs.ExternalOptionSelection{Kind: g.Kind, ID: g.ID, Value: value.Peek()})
		tab.optionsChanged.Notify()
	})
}

// externalSessionControls 显示会话订阅或草稿探测返回的思考、模式和额外选项。
func (d *Desktop) externalSessionControls(tab *sessionTab, agent *runtime.AgentInfo, ready bool) {
	t := kit.GetTheme()
	opts := tab.externalOptions
	if opts != nil {
		if opts.Thought != nil && len(opts.Thought.Options) > 0 {
			d.externalOptionSelect(tab, "reasoning", d.t("reasoning.effort"), opts.Thought, ready, false)
		}
		if opts.Mode != nil && len(opts.Mode.Options) > 0 || slices.ContainsFunc(opts.Others, func(g defs.ExternalOptionGroup) bool { return len(g.Options) > 0 }) {
			label := d.t("more")
			button := kit.IconButtonWith(kit.IconEllipsis, label, kit.IconButtonOpt{ActiveFunc: tab.externalMoreOpen.Get, Tooltip: label}).Disabled(!ready)
			open := &tab.externalMoreOpen
			button.OnClick(func() { open.Set(!open.Peek()) })

			kit.Popover(button, open, func(panel ui.Element, _ *ui.Signal[ui.Element]) {
				panel.Style(s.Gap(t.Space(1))).Style(s.MinWidth(176))
				panel.Children(func() {
					render := func(key string, g *defs.ExternalOptionGroup) {
						if len(g.Options) == 0 {
							return
						}
						d.externalOptionSelect(tab, key, cmp.Or(g.Label, g.ID), g, ready, true)
					}
					if opts.Mode != nil {
						render("external-mode", opts.Mode)
					}
					for i := range opts.Others {
						render("external-"+opts.Others[i].ID, &opts.Others[i])
					}
					if tab.workspace.record.ID == "" {
						kit.ToolButton(kit.IconRefresh, d.t("refresh.options"), false).OnClick(func() {
							d.probeDraftOptions(tab, agent, true)
						})
					}
				})
			})
		}
	}
}

// modelSheetOptions 保留模型面板中的权限选择与推理分段。
func modelSheetOptions(label string, value *ui.Signal[string], choices []kit.SelectOption, ready, segmented bool) ui.Element {
	if !segmented || len(choices) > 5 {
		return kit.SheetSelect(value, kit.SelectOpt{Label: label, Options: choices, Disabled: func() bool { return !ready }})
	}
	t := kit.GetTheme()
	items := make([]kit.SegmentedItem, len(choices))
	index := -1
	for i, choice := range choices {
		items[i] = kit.SegmentedItem{Label: choice.Label}
		if choice.Value == value.Peek() {
			index = i
		}
	}
	selected := ui.NewSignal(index)
	row := ui.Column().Style(s.Width(s.Fill), s.PaddingY(t.Space(2)), s.Gap(t.Space(2)), s.Align(s.Stretch))
	return row.Children(func() {
		kit.RowTitle(label).Style(s.MarginX(t.Metrics.HighlightInset))
		kit.SegmentedWith(selected, items, kit.SegmentedOpt{FullWidth: true}).Disabled(!ready).OnChange(func() { value.Set(choices[selected.Peek()].Value); row.SetChanged() })
	})
}

// modelOptionsContent 在模型列表上方显示该会话支持的推理和权限选项。
func (d *Desktop) modelOptionsContent(tab *sessionTab, open *ui.Signal[bool]) {

	// 1. 查询文字独立于运行通知和当前选项。
	query := ui.NewSignal("")
	search := d.t("filter.provider.model")

	ui.DynamicOn(func() sessionControlKey { return d.getSessionControlKey(tab) }, func(_ sessionControlKey) {
		agent := d.getExternalAgent(tab)
		ready := d.connectionState == runtimeclient.ConnectionConnected && !tab.agentSwitching && !tab.modelLoading && (tab.workspace.record.ID == "" || tab.readingReady)
		// 2. 选项继续调用同一会话的模型或外部配置接口。
		if agent != nil {
			if opts := tab.externalOptions; opts != nil {
				groups := []*defs.ExternalOptionGroup{opts.Thought, opts.Mode}
				for i := range opts.Others {
					groups = append(groups, &opts.Others[i])
				}
				for _, g := range groups {
					if g == nil || len(g.Options) == 0 {
						continue
					}
					label := cmp.Or(g.Label, g.ID)
					if g == opts.Thought {
						label = d.t("reasoning.effort")
					}
					choices := make([]kit.SelectOption, 0, len(g.Options))
					for _, v := range g.Options {
						choices = append(choices, kit.SelectOption{Value: v.Value, Label: cmp.Or(v.Label, v.Value)})
					}
					value := d.externalOptionValue(tab, g)
					modelSheetOptions(label, value, choices, ready, g == opts.Thought).OnChange(func() {
						d.changeExternalOption(tab, defs.ExternalOptionSelection{Kind: g.Kind, ID: g.ID, Value: value.Peek()})
						tab.optionsChanged.Notify()
					})
				}
			}
			if tab.workspace.record.ID == "" {
				kit.SheetItem(kit.ListRowOpt{Title: d.t("refresh.options"), Icon: kit.IconRefresh}).OnClick(func() { d.probeDraftOptions(tab, agent, true) })
				kit.SheetItem(kit.ListRowOpt{Title: d.t("import.session"), Icon: kit.IconDownload}).OnClick(func() { open.Set(false); d.openSessionImport(agent); d.dialogsChanged.Notify() })
			}
		} else {
			ui.DynamicOn(func() *defs.ModelDefinition {
				tab.optionsChanged.Get()
				model, _ := d.getModelSelection(tab)
				return getSelectedModelDefinition(tab.models, model)
			}, func(definition *defs.ModelDefinition) {
				if definition == nil || len(definition.ReasoningEfforts) == 0 {
					return
				}
				value := d.modelEffortValue(tab, definition)
				modelSheetOptions(d.t("reasoning.effort"), value, getModelEffortOptions(definition), ready, true).OnChange(func() {
					d.setModelSelection(tab, definition.Ref.String(), value.Peek())
					tab.optionsChanged.Notify()
				})
			})
		}
	})
	// 3. 搜索框与候选列表相邻，通知刷新选项时保留搜索焦点。
	kit.SheetSeparator()
	kit.SheetSearch(query, kit.SearchFieldOpt{Placeholder: search})
	ui.DynamicOn(func() sessionControlKey { return d.getSessionControlKey(tab) }, func(_ sessionControlKey) {
		info := tab.getSessionInfo()
		ready := d.connectionState == runtimeclient.ConnectionConnected && !tab.agentSwitching && !tab.modelLoading && (tab.workspace.record.ID == "" || tab.readingReady)
		options, choices := getModelOptions(d.getModelChoices(tab, info.ActiveTurnID != ""))
		if len(options) == 0 && tab.modelError != nil {
			kit.FieldMessage(kit.MessageError, tab.modelError.Error())
			kit.SheetItem(kit.ListRowOpt{Title: d.t("retry"), Icon: kit.IconRefresh}).Disabled(!ready).OnClick(func() {
				d.loadModels(tab, tab.getReadingTarget())
			})
			return
		}
		selected := func() string {
			tab.optionsChanged.Get()
			return d.getModelChoiceKey(tab)
		}
		kit.SelectOptions(kit.SelectOptionsOpt{
			Options: options, Query: query.Get, Selected: selected, Disabled: func() bool { return !ready }, EmptyText: d.t("no.matching.models"),
			OnSelect: func(option kit.SelectOption) {
				choice, ok := choices[option.Value]
				if !ok || option.Value == selected() {
					return
				}
				if choice.Agent.Name != d.getModelAgentName(tab) {
					open.Set(false)
				}
				_, effort := d.getModelSelection(tab)
				d.selectModelOrAgent(tab, choice, effort)
				tab.optionsChanged.Notify()
			},
		})
	})
}

// getExternalOptionValue 返回草稿待提交值，未选择时返回外部 Agent 上报的值。
func (d *Desktop) getExternalOptionValue(tab *sessionTab, group *defs.ExternalOptionGroup) string {
	// 1. 新对话的本地选择优先于探测结果。
	if tab.workspace.record.ID == "" {
		for _, choice := range d.draftOptions {
			if choice.Kind == group.Kind && choice.ID == group.ID {
				return choice.Value
			}
		}
	}
	return group.CurrentValue
}

// externalOptionValue 同步同一选项的新值，不替换展开面板和输入焦点。
func (d *Desktop) externalOptionValue(tab *sessionTab, g *defs.ExternalOptionGroup) *ui.Signal[string] {
	// 1. 按选项标识获取最新的选项组和显示值。
	getValue := func() string {
		tab.optionsChanged.Get()
		opts := tab.externalOptions
		if opts != nil {
			groups := []*defs.ExternalOptionGroup{opts.Mode, opts.Thought, opts.Model}
			for i := range opts.Others {
				groups = append(groups, &opts.Others[i])
			}
			for _, next := range groups {
				if next != nil && next.Kind == g.Kind && next.ID == g.ID {
					return d.getExternalOptionValue(tab, next)
				}
			}
		}
		return d.getExternalOptionValue(tab, g)
	}
	value := ui.NewSignal(ui.Untrack(getValue))
	ui.Watch(getValue, func(next, _ string) { value.Set(next) })
	return value
}
