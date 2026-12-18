package app

import (
	"cmp"
	"embed"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/VaalaCat/mygo-kit"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/pkg/agent"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
)

//go:embed agent_icons/*.svg
var agentIconFiles embed.FS

var agentIcons = func() map[string]*ui.SVG {
	icons := map[string]*ui.SVG{}
	files, _ := agentIconFiles.ReadDir("agent_icons")
	for _, file := range files {
		data, _ := agentIconFiles.ReadFile("agent_icons/" + file.Name())
		icons[strings.TrimSuffix(file.Name(), ".svg")] = ui.MustParseSVG(data)
	}
	return icons
}()

// loadAgentSettings 读取 Agent 列表和原生模型选项。
func (d *Desktop) loadAgentSettings() {
	if d.client == nil || d.settingsLoading {
		return
	}
	client, request := d.client, d.settingsRequest
	server, foreground, ctx := d.serverConnection, d.foregroundRequest, cmp.Or(d.foregroundCtx, d.ctx)
	d.loadAgents(server)
	if server.agentsRead != nil {
		return
	}
	if server.agentsError != nil {
		d.settingsError = server.agentsError
		return
	}
	agents := server.agents
	d.settingsLoading = true
	d.tasks.Go(func() {
		var err error
		commands := make(map[string]string)
		for _, info := range agents {
			if err == nil && info.Type.IsExternal() {
				var definition defs.AgentConfig
				definition, err = client.GetAgent(ctx, info.Name)
				if err == nil && definition.ACP != nil {
					commands[info.Name] = definition.ACP.Command
				}
			}
		}
		var models []*defs.ModelDefinition
		var presets []agent.AgentPreset
		if err == nil {
			presets, err = client.ListAgentPresets(ctx)
		}
		if err == nil {
			var list runtime.ModelList
			list, err = client.ListModels(ctx, &runtime.ListModelsRequest{})
			models = slices.DeleteFunc(list.Models, func(model *defs.ModelDefinition) bool {
				return slices.ContainsFunc(agents, func(info runtime.AgentInfo) bool {
					return info.Type.IsExternal() && info.Name == model.Ref.ProviderID
				})
			})
		}
		d.window.Update(func() {
			defer d.settingsChanged.Notify()
			if !d.isForegroundServerRequest(server, foreground) || d.settingsRequest != request {
				return
			}
			d.settingsLoading, d.settingsError = false, err
			if err == nil {
				d.agentCommands, d.agentModels = commands, models
				d.agentPresets = presets
			}
		})
	})
}

// agentsSettingsView 将新增和编辑表单放在 Agent 列表上方。
func (d *Desktop) agentsSettingsView() {
	if d.agentDraft != nil {
		d.agentFormView()
	}
	kit.SettingSection(d.t("settings.agents"), func() {
		for _, info := range d.agents {
			description := d.agentCommands[info.Name]
			if !info.Type.IsExternal() && info.DefaultModel != (defs.ModelRef{}) {
				description = info.DefaultModel.String()
			}
			icon := agentBrandIcon(info.Icon)
			kit.ListRow(kit.ListRowOpt{Setting: true,
				Title: info.Name, Description: description, Icon: icon,
				Selected: d.agentDraft != nil && d.agentDraft.editingName == info.Name,
			}).Label(info.Name).Style(s.Width(s.Fill)).OnClick(func() {
				d.openAgentSettings(info.Name)
				d.settingsChanged.Notify()
			})
		}
	}, func() {
		if d.agentDraft == nil || d.agentDraft.editingName != "" {
			kit.ToolButton(kit.IconPlus, d.t("agent.add"), false).Style(s.AlignSelf(s.Start)).Disabled(d.agentSaving || d.settingsLoading || d.settingsError != nil).OnClick(func() {
				d.openAgentSettings("")
				d.settingsChanged.Notify()
			})
		}
	})
}

// openAgentSettings 打开草稿或读取已保存的配置。
func (d *Desktop) openAgentSettings(name string) {
	if d.isAgentDirty() {
		d.confirm = confirmation{Kind: "select-agent", Name: name}
		d.confirmOpen = true
		d.dialogsChanged.Notify()
		return
	}
	d.settingsError = nil
	if name == "" {
		d.setAgentDraft(defs.AgentConfig{Type: defs.AgentTypeNative}, "")
		return
	}
	if d.client == nil {
		return
	}
	client, request := d.client, d.settingsRequest
	d.tasks.Go(func() {
		definition, err := client.GetAgent(d.ctx, name)
		d.window.Update(func() {
			defer d.settingsChanged.Notify()
			if d.closed || d.settingsRequest != request {
				return
			}
			d.settingsError = err
			if err == nil {
				d.setAgentDraft(definition, name)
			}
		})
	})
}

// setAgentDraft 用服务端配置建立可编辑的原文和保存基线。
func (d *Desktop) setAgentDraft(definition defs.AgentConfig, name string) {
	if name == "" && d.agentBaseline.editingName != "" {
		d.agentBeforeAdd = d.agentBaseline
	} else {
		d.agentBeforeAdd = agentSettingsDraft{}
	}
	d.agentPresetQuery = ""
	draft := newAgentSettingsDraft(definition, name)
	d.agentDraft = &draft
	d.agentBaseline = newAgentSettingsDraft(definition, name)
}

// newAgentSettingsDraft 把 Agent 配置转成表单字段。
func newAgentSettingsDraft(definition defs.AgentConfig, name string) agentSettingsDraft {
	draft := agentSettingsDraft{
		definition: definition, editingName: name, kind: string(definition.Type),
		tools: strings.Join(definition.Tools, " "), skills: strings.Join(definition.Skills, " "),
		mcp: strings.Join(definition.MCPServers, " "),
	}
	if draft.kind == "" {
		draft.kind = string(defs.AgentTypeNative)
	}
	if definition.MaxSteps != nil {
		draft.maxSteps = strconv.Itoa(*definition.MaxSteps)
	}
	if definition.ACP != nil {
		draft.command = definition.ACP.Command
		draft.args = strings.Join(definition.ACP.Args, "\n")
		draft.env = newKeyValueRows(definition.ACP.Env)
	}
	return draft
}

func (d *Desktop) isAgentDirty() bool {
	return d.agentDraft != nil && !reflect.DeepEqual(*d.agentDraft, d.agentBaseline)
}

// agentFormView 绘制对应执行类型的 Agent 字段。
func (d *Desktop) agentFormView() {
	draft := d.agentDraft
	title := draft.editingName
	if title == "" {
		title = d.t("agent.add")
	}
	kit.SettingSection(title, func() {
		if draft.editingName == "" {
			d.agentPresetView(draft)
			kit.FormRow(kit.FormRowOpt{Kind: kit.FormKindValue, Title: d.t("agent.type"), Description: "", Control: func() {
				d.settingSelectView("agent-type", d.t("agent.type"), &draft.kind, kit.SelectOpt{
					Options: selectOptions([]string{"native", "acp"}, []string{d.t("agent.native"), "ACP"}),
				})
			}})
		}
		d.settingInputRow("agent-name", d.t("agent.name"), "", &draft.definition.Name, settingInputOpt{ReadOnly: draft.editingName != ""})
		d.settingInputRow("agent-description", d.t("agent.description"), "", &draft.definition.Description, settingInputOpt{})
		kind := defs.AgentType(draft.kind)
		if kind == defs.AgentTypeACP {
			d.settingInputRow("agent-command", d.t("agent.command"), "", &draft.command, settingInputOpt{})
			kit.FormRow(kit.FormRowOpt{Kind: kit.FormKindText, Title: d.t("agent.args"), Description: "", Control: func() {
				text := ui.NewSignal(draft.args)
				kit.TextArea(text).OnChange(func() { draft.args = text.Peek(); d.settingsDraftChanged.Notify() }).Label(d.t("agent.args")).Style(s.Height(kit.GetTheme().Space(16)))
			}})
		} else if !kind.IsExternal() {
			d.agentModelRow("agent-model", d.t("agent.model"), &draft.definition.Model)
			d.agentModelRow("agent-compact-model", d.t("agent.compact.model"), &draft.definition.CompactModel)
			kit.FormRow(kit.FormRowOpt{Kind: kit.FormKindText, Title: d.t("agent.instructions"), Description: "", Control: func() {
				text := ui.NewSignal(draft.definition.Instructions)
				kit.TextArea(text).OnChange(func() { draft.definition.Instructions = text.Peek(); d.settingsDraftChanged.Notify() }).Label(d.t("agent.instructions")).Style(s.Height(kit.GetTheme().Space(24)))
			}})
			d.settingInputRow("agent-max-steps", d.t("agent.max.steps"), "", &draft.maxSteps, settingInputOpt{})
		}
		tools, skills, hint := d.t("agent.tools"), d.t("agent.skills"), ""
		if kind.IsExternal() {
			tools, skills, hint = d.t("agent.external.tools"), d.t("agent.external.skills"), d.t("agent.external.hint")
		}
		d.settingInputRow("agent-tools", tools, hint, &draft.tools, settingInputOpt{})
		d.settingInputRow("agent-skills", skills, hint, &draft.skills, settingInputOpt{})
		d.settingInputRow("agent-mcp", "MCP", "", &draft.mcp, settingInputOpt{})
	})
	if defs.AgentType(draft.kind) == defs.AgentTypeACP {
		d.keyValueSection(d.t("agent.env"), &draft.env, keyValueSectionOpt{
			nameWidth: 160, valueWidth: settingInputWidth, addLabel: d.t("agent.add.env"),
			removeLabel: d.t("delete"), removeIcon: kit.IconX,
		})
	}
	if draft.editingName != "" && draft.editingName != "default" {
		kit.DangerButton(d.t("agent.delete")).Style(s.AlignSelf(s.Start)).Disabled(func() bool { d.settingsDraftChanged.Get(); return d.isAgentDirty() || d.agentSaving }).OnClick(func() {
			d.confirm = confirmation{Kind: "delete-agent", Name: draft.editingName}
			d.confirmError = nil
			d.confirmOpen = true
			d.dialogsChanged.Notify()
		})
	}
	if d.agentError != nil {
		d.errorMessageView(d.agentError)
	}
}

// agentPresetView 展开并搜索带品牌图标的 ACP 预设。
func (d *Desktop) agentPresetView(draft *agentSettingsDraft) {
	label := d.t("provider.preset")
	kit.FormRow(kit.FormRowOpt{Kind: kit.FormKindText, Title: label, Description: "", Control: func() {
		theme := kit.GetTheme()
		query := ui.NewSignal(d.agentPresetQuery)
		picker := ui.ComboboxBase(query)
		input := picker.Input.Placeholder(d.t("agent.preset.placeholder")).OnChange(func() { d.agentPresetQuery = query.Peek() }).Label(label).Disabled(len(d.agentPresets) == 0 || d.agentSaving)
		theme.TextRole(input, kit.TextUI).Style(s.Width(settingInputWidth), s.Height(theme.Metrics.ControlHeight), s.Padding(0, theme.Space(2)), s.Background(theme.Colors.Input), s.BorderWidth(1), s.BorderColor(theme.Colors.Border))
		kit.StyleControlFocus(input)
		picker.Popup(func(panel ui.Element) {
			panel.Style(s.Width(settingInputWidth), s.MaxHeight(320), s.Padding(theme.Space(1)), s.Margin(theme.Space(1), 0, 0, 0), s.Background(theme.Colors.Raised), s.BorderWidth(1), s.BorderColor(theme.Colors.Border), s.Radius(theme.Metrics.RadiusLarge))
			ui.ScrollView().Style(s.MaxHeight(312)).Children(func() {
				ui.Dynamic(func() {
					filter := strings.ToLower(picker.Filter())
					for _, preset := range d.agentPresets {
						if !strings.Contains(strings.ToLower(preset.DisplayName+" "+preset.Name+" "+preset.Command), filter) {
							continue
						}
						row := picker.Item(preset.Name).Label(preset.DisplayName).Style(s.Height(theme.Metrics.ControlHeight), s.Padding(0, theme.Space(2)), s.Gap(theme.Space(2)), s.Align(s.Center), s.Radius(theme.Metrics.Radius), s.Background(func() s.Color {
							if name, ok := picker.Highlighted(); ok && name == preset.Name {
								return theme.Colors.Hover
							}
							return s.Transparent
						}))
						row.Children(func() {
							ui.Icon(agentIcons[preset.Icon]).Style(s.Width(kit.IconSizeLarge), s.Height(kit.IconSizeLarge))
							theme.TextRole(ui.Text(preset.DisplayName).Style(s.SingleLine(true)), kit.TextUI)
						})
						row.OnClick(func() {
							used := make([]string, 0, len(d.agents))
							for _, info := range d.agents {
								used = append(used, info.Name)
							}
							filled := newAgentSettingsDraft(defs.AgentConfig{
								Name: agent.GetAgentPresetName(preset.Name, used), Type: defs.AgentTypeACP, Description: preset.Description,
								ACP: &defs.ACPCommand{Command: preset.Command, Args: preset.Args, Env: preset.Env, EphemeralParamOverwrite: preset.EphemeralParamOverwrite},
							}, "")
							draft.definition.Name, draft.definition.Description = filled.definition.Name, filled.definition.Description
							draft.definition.ACP = filled.definition.ACP
							draft.kind, draft.command, draft.args, draft.env = filled.kind, filled.command, filled.args, filled.env
							d.agentPresetQuery = preset.DisplayName
							d.settingsChanged.Notify()
						})
					}
				})
			})
		})
	}})
}

// agentModelRow 使用与其他设置项一致的下拉选择原生模型。
func (d *Desktop) agentModelRow(key, label string, model **defs.AgentModelConfig) {
	options := []kit.SelectOption{{Label: d.t("default.badge")}}
	selected := ""
	if *model != nil {
		selected = (*model).Provider + "/" + (*model).Model
	}
	for _, definition := range d.agentModels {
		ref := definition.Ref.String()
		options = append(options, kit.SelectOption{Value: ref, Label: ref})
	}
	kit.FormRow(kit.FormRowOpt{Kind: kit.FormKindValue, Title: label, Description: "", Control: func() {
		d.settingSelectView(key, label, &selected, kit.SelectOpt{Options: options, Searchable: true}).OnChange(func() {
			*model = nil
			if selected != "" {
				ref, _ := defs.ParseModelRef(selected)
				*model = &defs.AgentModelConfig{Provider: ref.ProviderID, Model: ref.ModelID}
			}
		})
	}})
}

// saveAgentSettings 提交完整定义，成功后更新列表与草稿基线。
func (d *Desktop) saveAgentSettings(draft *agentSettingsDraft) {
	tab := d.workspace.getRootSessionTab()
	value := draft.definition
	value.Type = defs.AgentType(draft.kind)
	value.Name = strings.TrimSpace(value.Name)
	if draft.editingName == "" && slices.ContainsFunc(d.agents, func(info runtime.AgentInfo) bool { return info.Name == value.Name }) {
		d.agentError = fmt.Errorf(d.t("agent.name.already.exists"), value.Name)
		return
	}
	value.Tools, value.Skills = strings.Fields(draft.tools), strings.Fields(draft.skills)
	value.MCPServers = nil
	if fields := strings.Fields(draft.mcp); len(fields) > 0 {
		value.MCPServers = fields
	}
	if value.Type == defs.AgentTypeACP {
		value.Model, value.CompactModel, value.Instructions, value.MaxSteps = nil, nil, "", nil
		command := defs.ACPCommand{Command: strings.TrimSpace(draft.command), Env: keyValueMap(draft.env)}
		if value.ACP != nil {
			command.ParamOverwrite = value.ACP.ParamOverwrite
			command.EphemeralParamOverwrite = value.ACP.EphemeralParamOverwrite
		}
		value.ACP = &command
		if draft.args != "" {
			value.ACP.Args = strings.Split(draft.args, "\n")
		}
	} else if !value.Type.IsExternal() {
		value.ACP = nil
		value.MaxSteps = nil
		if strings.TrimSpace(draft.maxSteps) != "" {
			steps, err := strconv.Atoi(strings.TrimSpace(draft.maxSteps))
			if err != nil {
				d.agentError = fmt.Errorf("%s: %w", d.t("agent.max.steps"), err)
				return
			}
			value.MaxSteps = new(steps)
		}
	}
	d.agentSaving, d.agentError = true, nil
	client := d.client
	server, foreground, ctx := d.serverConnection, d.foregroundRequest, cmp.Or(d.foregroundCtx, d.ctx)
	d.tasks.Go(func() {
		_, err := client.SetAgent(ctx, value)
		d.window.Update(func() {
			defer d.settingsChanged.Notify()
			if err == nil && d.isPooledServer(server) {
				server.agentsRequested = false
				d.loadAgents(server)
			}
			if !d.isForegroundServerRequest(server, foreground) {
				return
			}
			d.agentSaving, d.agentError = false, err
			if err == nil {
				d.setAgentDraft(value, value.Name)
				d.loadAgentSettings()
				d.loadModels(tab, tab.getReadingTarget())
				d.showSuccess(d.t("agent.saved"), value.Name)
			}
		})
	})
}

// agentBrandIcon 按服务端上报的图标键取内嵌 SVG。
func agentBrandIcon(key string) *ui.SVG {
	if icon := agentIcons[key]; icon != nil {
		return icon
	}
	return kit.IconBot
}
