package desktop

import (
	"cmp"
	"slices"
	"strings"
	"time"

	kit "github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/egoist/mygo/ui"
)

// composerTransition 使用原生布局方向，在操作条中收放宽度，在导入列表中收放高度。
var composerTransition = ui.ElementTransition{Duration: 150 * time.Millisecond, Position: true, Size: true, Enter: &ui.Motion{Collapse: true}, Exit: &ui.Motion{Collapse: true}}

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
	} else if ref, err := defs.ParseModelRef(d.newModel); err == nil {
		name = ref.ProviderID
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
		tab.composer.externalMoreOpen = false
		return
	}
	location := runtime.ExternalAgentLocation{AgentName: agent.Name, ExecutorID: d.newExecutor, Cwd: d.newDirectory}
	if d.draftProbe == nil || d.draftProbe.ExternalAgentLocation != location {
		tab.externalOptions = nil
		d.draftOptions = nil
		tab.composer.externalMoreOpen = false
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
			if d.closed || d.draftProbe != req || d.client != client {
				return
			}
			if err != nil {
				tab.externalOptions = nil
				tab.composer.externalMoreOpen = false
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
				if !d.closed {
					d.showFailure(err)
				}
			})
		}
	})
}

func (d *Desktop) externalOptionSelect(tab *sessionTab, c *ui.Context, key, label string, g *defs.ExternalOptionGroup, ready, showLabel bool) {
	options := make([]kit.SelectOption, 0, len(g.Options))
	for _, v := range g.Options {
		options = append(options, kit.SelectOption{Value: v.Value, Label: cmp.Or(v.Label, v.Value)})
	}
	value := g.CurrentValue
	if kit.Select(c.Key(key), &value, kit.SelectOpt{Options: options, Label: label, ShowLabel: showLabel, Disabled: !ready}).Transition(composerTransition).Changed() {
		d.changeExternalOption(tab, defs.ExternalOptionSelection{Kind: g.Kind, ID: g.ID, Value: value})
	}
}

// externalSessionControls 显示会话订阅或草稿探测返回的思考、模式和额外选项。
func (d *Desktop) externalSessionControls(tab *sessionTab, c *ui.Context, agent *runtime.AgentInfo, ready bool) {
	t := kit.GetTheme(c)
	opts := tab.externalOptions
	if opts != nil {
		if opts.Thought != nil && len(opts.Thought.Options) > 0 {
			d.externalOptionSelect(tab, c, "reasoning", d.t("reasoning.effort"), opts.Thought, ready, false)
		}
		if opts.Mode != nil && len(opts.Mode.Options) > 0 || slices.ContainsFunc(opts.Others, func(g defs.ExternalOptionGroup) bool { return len(g.Options) > 0 }) {
			label := d.t("more")
			button := kit.IconButtonWith(c.Key("external-more"), kit.IconEllipsis, label, kit.IconButtonOpt{Active: tab.composer.externalMoreOpen, Tooltip: label}).Disabled(!ready)
			if button.Clicked() {
				tab.composer.externalMoreOpen = !tab.composer.externalMoreOpen
			}
			ui.PopoverBase(c, button, &tab.composer.externalMoreOpen, func(panel ui.Element) {
				kit.StylePopupPanel(c, panel).Gap(t.Space(1)).MinWidth(176)
				panel.Children(func() {
					render := func(key string, g *defs.ExternalOptionGroup) {
						if len(g.Options) == 0 {
							return
						}
						d.externalOptionSelect(tab, c, key, cmp.Or(g.Label, g.ID), g, ready, true)
					}
					if opts.Mode != nil {
						render("external-mode", opts.Mode)
					}
					for i := range opts.Others {
						render("external-"+opts.Others[i].ID, &opts.Others[i])
					}
					if tab.workspace.record.ID == "" && kit.ToolButton(c, kit.IconRefresh, d.t("refresh.options"), false).Clicked() {
						d.probeDraftOptions(tab, agent, true)
					}
				})
			})
		}
	}
}

// modelSelect 沿用原生模型下拉；含 ACP 分组时用同一 SelectBase 在标题与触发器中绘制品牌图标。
func (d *Desktop) modelSelect(tab *sessionTab, c *ui.Context, value *string, agent *runtime.AgentInfo, ready bool) ui.Element {
	options := getModelOptions(tab.composer.models.Models, d.t("agent.default"))
	if agent != nil && tab.workspace.record.ID != "" {
		options = options[1:]
	}
	icons := map[string]*ui.SVG{}
	for _, m := range tab.composer.models.Models {
		if m == nil || icons[m.Ref.ProviderID] != nil {
			continue
		}
		if m.Icon != "" {
			icons[m.Ref.ProviderID] = agentBrandIcon(m.Icon)
		} else if slices.ContainsFunc(d.agents, func(a runtime.AgentInfo) bool { return a.Name == m.Ref.ProviderID && a.Type.IsExternal() }) {
			icons[m.Ref.ProviderID] = kit.IconBot
		}
	}
	if len(icons) == 0 && agent == nil {
		return kit.Select(c.Key("model"), value, kit.SelectOpt{Options: options, Label: d.t("model"), Placeholder: d.t("model"), Searchable: true, SearchPlaceholder: d.t("filter.provider.model"), Disabled: !ready})
	}
	t := kit.GetTheme(c)
	parts := ui.SelectBase(c.Key("model"), value)
	trigger := parts.Trigger.Label(d.t("model")).Disabled(!ready).Height(t.Metrics.ControlHeight).Padding(0, t.Space(2)).Gap(t.Space(1)).AlignItems(ui.Center).Radius(t.Metrics.Radius)
	kit.StyleSelectTrigger(c, trigger, parts.Open(), false)
	label := d.t("agent.default")
	if *value != "" {
		label = *value
		if agent != nil {
			if ref, err := defs.ParseModelRef(*value); err == nil {
				label = ref.ModelID
			}
		}
	}
	for _, option := range options {
		if !option.Header && option.Value == *value {
			label = option.Label
			break
		}
	}
	fade := ui.ContentTransition{Animation: &ui.Animation{Duration: 150 * time.Millisecond, Ease: ui.EaseOut}}
	trigger.Children(func() {
		if agent != nil {
			ui.Icon(c.Key("brand"), agentBrandIcon(agent.Icon)).Size(16, 16).ContentTransition(fade)
		}
		t.TextRole(ui.Text(c.Key("model-label"), label).SingleLine().Shrink(1).ContentTransition(fade), kit.TextUI)
		ui.Icon(c, kit.IconChevronDown).Size(12, 12)
	})
	query := ui.Local(trigger, "model-search", func() string { return "" })
	if !parts.Open() {
		*query = ""
	}
	parts.Popup(func(panel ui.Element) {
		// 1. 搜索框留在弹层顶部，列表占用触发器一侧的剩余高度。
		_, windowHeight := c.Size()
		anchor := trigger.Bounds()
		gap := t.Space(1)
		maxHeight := min(float32(320), max(anchor.Y, windowHeight-anchor.Y-anchor.H)-2*gap)
		kit.StylePopupPanel(c, panel).MinWidth(180).MaxHeight(max(0, maxHeight)).Clip()
		searchLabel := d.t("filter.provider.model")
		search := kit.TextInputWith(c.Key("select-search"), query, kit.InputOpt{Placeholder: searchLabel}).Label(searchLabel).AutoFocus().Shrink(0).Margin(0, 0, gap, 0)
		needle := strings.ToLower(*query)
		header := ""
		var visible []string
		selected := -1
		ui.Scroll(c.Key("model-options")).Gap(0).Shrink(1).MinHeight(0).Children(func() {
			for _, option := range options {
				if option.Header {
					header = option.Label
					continue
				}
				if !strings.Contains(strings.ToLower(option.Value+" "+option.Label+" "+option.Description), needle) {
					continue
				}
				if header != "" {
					ui.Row(c.Key("group-"+header)).Role(ui.RoleListItem).Label(header).AlignItems(ui.Center).Height(24).Gap(8).Padding(0, 8).Children(func() {
						if icon := icons[header]; icon != nil {
							ui.Icon(c, icon).Size(16, 16).Label(header)
						}
						kit.RowDescription(c, header)
					})
					header = ""
				}
				row := parts.Item(option.Value).Label(option.Label)
				if row.Highlighted() {
					selected = len(visible)
				}
				kit.StyleSelectOption(c, row, option.Value == *value, func() { kit.RowTitle(c, option.Label).SingleLine() })
				visible = append(visible, option.Value)
			}
			if len(visible) == 0 {
				kit.InlineHint(c, d.t("no.matching.models"), false)
			}
		})
		if len(visible) > 0 {
			switch {
			case search.Submitted():
				*value = visible[max(selected, 0)]
				trigger.SetChanged()
				*ui.Local(trigger, "open", func() bool { return false }) = false
			case panel.OverlayShortcut(0, ui.KeyDown):
				parts.Highlight(visible[min(selected+1, len(visible)-1)])
			case panel.OverlayShortcut(0, ui.KeyUp):
				parts.Highlight(visible[max(selected-1, 0)])
			}
		}
	})
	return trigger
}
