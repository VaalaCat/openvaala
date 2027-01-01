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
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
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
				d.agentModels = models
				d.agentPresets = presets
			}
		})
	})
}

// agentsSettingsView 显示 Agent 列表或当前草稿。
func (d *Desktop) agentsSettingsView() {
	if draft := d.agentDraft; draft != nil {
		d.agentFormView(draft)
		return
	}
	kit.SettingSection(kit.SettingSectionOpt{}, func() {
		for _, info := range d.agents {
			label := d.t("agent.native")
			if info.Type.IsExternal() {
				label = string(info.Type)
				if info.Type == defs.AgentTypeACP {
					label = "ACP"
				}
			}
			kit.FormRow(kit.FormRowOpt{Title: info.Name, Description: info.Description, Open: func() { d.openAgentSettings(info.Name) }, Trailing: func() { kit.SettingValue(label) }}).Key(info.Name)
		}
		kit.FormRow(kit.FormRowOpt{Title: d.t("settings.add"), Open: func() { d.openAgentSettings("") }, Disabled: func() bool { return d.agentSaving || d.settingsLoading || d.settingsError != nil }})
	})
}

// openAgentSettings 打开草稿或读取已保存的配置。
func (d *Desktop) openAgentSettings(name string) {
	d.agentOpenRequest++
	d.agentSubpage = ""
	d.agentEditorScroll = nil
	d.agentSettingsSkills, d.agentSkillsLoading, d.agentSkillsError = nil, false, nil
	d.settingsError = nil
	if name == "" {
		d.setAgentDraft(defs.AgentConfig{Type: defs.AgentTypeNative}, "")
		d.settingsChanged.Notify()
		return
	}
	if d.client == nil {
		return
	}
	client, request := d.client, d.agentOpenRequest
	d.tasks.Go(func() {
		definition, err := client.GetAgent(d.ctx, name)
		d.window.Update(func() {
			defer d.settingsChanged.Notify()
			if d.closed || d.agentOpenRequest != request || d.page != "agents" {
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
	d.agentPresetQuery = ""
	d.mcpAddedNames = nil
	draft := newAgentSettingsDraft(definition, name)
	d.agentDraft = &draft
	d.agentBaseline = newAgentSettingsDraft(definition, name)
}

// newAgentSettingsDraft 把 Agent 配置转成表单字段。
func newAgentSettingsDraft(definition defs.AgentConfig, name string) agentSettingsDraft {
	draft := agentSettingsDraft{
		definition: definition, editingName: name, kind: string(definition.Type),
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

// isCapabilitySelectionInvalid 工具或 Skill 的名单是否明确一个也不选？
func (draft *agentSettingsDraft) isCapabilitySelectionInvalid() bool {
	tools, skills := draft.definition.Tools, draft.definition.Skills
	return tools != nil && len(tools) == 0 || skills != nil && len(skills) == 0
}

// agentFormView 显示原生或外部 Agent 的字段，子页直接编辑草稿。
func (d *Desktop) agentFormView(draft *agentSettingsDraft) {
	if d.agentError != nil {
		d.errorMessageView(d.agentError)
	}
	kind := defs.AgentType(draft.kind)
	switch d.agentSubpage {
	case "tools", "skills", "mcp":
		d.agentCapabilityView(draft, d.agentSubpage)
		return
	case "environment":
		d.keyValueSection("", &draft.env, keyValueSectionOpt{addLabel: d.t("agent.add.env"), removeLabel: d.t("delete")})
		return
	}
	if draft.editingName == "" {
		kit.SettingSection(kit.SettingSectionOpt{}, func() {
			d.agentPresetView(draft)
			d.settingChoiceRow(d.t("agent.type"), &draft.kind, kit.SelectOpt{Options: selectOptions([]string{"native", "acp"}, []string{d.t("agent.native"), "ACP"})}).OnChange(d.settingsChanged.Notify)
			d.settingInputRow("agent-name", d.t("agent.name"), "", &draft.definition.Name, settingInputOpt{})
		})
	}
	kit.SettingSection(kit.SettingSectionOpt{Title: d.t("executor.section.basic")}, func() {
		d.settingInputRow("agent-description", d.t("agent.description"), "", &draft.definition.Description, settingInputOpt{})
	})
	if kind == defs.AgentTypeACP {
		kit.SettingSection(kit.SettingSectionOpt{Title: d.t("agent.launch")}, func() {
			d.settingInputRow("agent-command", d.t("agent.command"), "", &draft.command, settingInputOpt{})
			args := ui.NewSignal(draft.args)
			kit.FormRow(kit.FormRowOpt{Title: d.t("agent.args"), Multiline: args}).OnChange(func() { draft.args = args.Peek(); d.settingsDraftChanged.Notify() })
			d.settingsSubpageRow(d.t("agent.env"), d.settingsCount(len(draft.env), "settings.unset"), func() { d.agentSubpage = "environment"; d.settingsChanged.Notify() })
		})
	} else if !kind.IsExternal() {
		kit.SettingSection(kit.SettingSectionOpt{Title: d.t("model")}, func() {
			d.agentModelRow("agent-model", d.t("default.model"), &draft.definition.Model)
			d.agentModelRow("agent-compact-model", d.t("agent.compact.model"), &draft.definition.CompactModel)
			d.settingInputRow("agent-max-steps", d.t("agent.max.steps"), "", &draft.maxSteps, settingInputOpt{Placeholder: d.t("agent.max.steps.placeholder")})
		})
		kit.SettingSection(kit.SettingSectionOpt{Title: d.t("agent.instructions")}, func() {
			d.settingMultilineRow(d.t("agent.instructions"), "", &draft.definition.Instructions).Key("instructions")
		})
		kit.SettingSection(kit.SettingSectionOpt{Title: d.t("agent.root.instructions"), Footer: d.t("agent.root.instructions.hint")}, func() {
			d.settingMultilineRow(d.t("agent.root.instructions"), "", &draft.definition.RootInstructions).Key("root-instructions")
		})
	}
	title, footer := d.t("agent.capabilities"), ""
	if kind.IsExternal() {
		title, footer = d.t("agent.external.capabilities"), d.t("agent.external.hint")
	}
	kit.SettingSection(kit.SettingSectionOpt{Title: title, Footer: footer}, func() {
		if !kind.IsExternal() {
			checked := ui.NewSignal(draft.definition.CodeMode == nil || *draft.definition.CodeMode)
			kit.FormRow(kit.FormRowOpt{Title: "Code Mode", Description: d.t("agent.code.mode.description"), Check: checked}).OnChange(func() {
				enabled := checked.Peek()
				draft.definition.CodeMode = new(enabled)
				if enabled && d.agentBaseline.definition.CodeMode == nil {
					draft.definition.CodeMode = nil
				}
				d.settingsDraftChanged.Notify()
			})
		}
		d.settingsSubpageRow(d.t("agent.tools"), d.agentCapabilitySummary(draft.definition.Tools, "settings.no.selection"), func() { d.agentSubpage = "tools"; d.settingsChanged.Notify() })
		d.settingsSubpageRow(d.t("agent.skills"), d.agentCapabilitySummary(draft.definition.Skills, "settings.no.selection"), func() { d.agentSubpage = "skills"; d.loadAgentSettingsSkills(); d.settingsChanged.Notify() })
		d.settingsSubpageRow(d.t("agent.mcp"), d.agentCapabilitySummary(draft.definition.MCPServers, "agent.mcp.disabled"), func() { d.agentSubpage = "mcp"; d.settingsChanged.Notify() })
	})
	if draft.editingName != "" && draft.editingName != "default" {
		d.settingsDeleteRow(func() bool { return d.isAgentDirty() || d.agentSaving }, func() {
			d.confirm = confirmation{Kind: "delete-agent", Name: draft.editingName}
			d.confirmError = nil
			d.confirmOpen = true
			d.dialogsChanged.Notify()
		})
	}
}

func (d *Desktop) loadAgentSettingsSkills() {
	if d.client == nil || d.agentSkillsLoading || d.agentSettingsSkills != nil {
		return
	}
	d.agentSkillsLoading, d.agentSkillsError = true, nil
	client, ctx := d.client, cmp.Or(d.foregroundCtx, d.ctx)
	request := d.settingsRequest
	d.tasks.Go(func() {
		items, err := client.GetSkills(ctx, &runtimeclient.GetSkillsRequest{AgentName: "default", IncludeDisabled: true})
		d.window.Update(func() {
			if d.closed || d.settingsRequest != request {
				return
			}
			d.agentSkillsLoading, d.agentSkillsError = false, err
			d.agentSettingsSkills = items
			d.settingsChanged.Notify()
		})
	})
}

func (d *Desktop) agentCapabilitySummary(selected []string, emptyLabel string) string {
	if selected == nil {
		return d.t("settings.all")
	}
	return d.settingsCount(len(selected), emptyLabel)
}

// agentCapabilityView 共用工具、Skill 和 MCP 的选择行。
func (d *Desktop) agentCapabilityView(draft *agentSettingsDraft, capability string) {
	// 1. 从目录、草稿和编辑时添加的名称整理选项。
	var selection *[]string
	var names []string
	var addLabel, emptyHint string
	emptyHint = "agent.select.at.least.one"
	switch capability {
	case "tools":
		selection = &draft.definition.Tools
		names = []string{"read_file", "write_file", "edit_file", "apply_patch", "glob", "grep", "bash", "read_command_output", "write_stdin", "stop_command", "list_commands"}
	case "skills":
		selection, addLabel = &draft.definition.Skills, "agent.skill.name"
		for _, info := range d.agentSettingsSkills {
			names = append(names, info.Name)
		}
	case "mcp":
		selection, addLabel, emptyHint = (*[]string)(&draft.definition.MCPServers), "agent.mcp.name", "agent.mcp.disabled.hint"
		names = slices.Concat(d.agentBaseline.definition.MCPServers, d.mcpAddedNames)
	}
	names = append(names, (*selection)...)
	slices.Sort(names)
	names = slices.Compact(names)
	isAll := func() bool { return *selection == nil }
	getSelected := func() []string {
		if isAll() {
			return slices.Clone(names)
		}
		return slices.Clone(*selection)
	}
	setSelected := func(selected []string, all bool) {
		next := append([]string{}, selected...)
		slices.Sort(next)
		next = slices.Compact(next)
		if all || capability == "tools" && len(names) != 0 && slices.Equal(next, names) {
			next = nil
		}
		*selection = next
		d.settingsDraftChanged.Notify()
	}
	// 2. 画全选和名称行；只有 MCP 可以保存空名单。
	kit.SettingSection(kit.SettingSectionOpt{LiveFooter: func() string {
		d.settingsDraftChanged.Get()
		if !isAll() && len(*selection) == 0 {
			return d.t(emptyHint)
		}
		return ""
	}}, func() {
		if capability == "skills" && d.agentSkillsError != nil {
			kit.FormRow(kit.FormRowOpt{Title: d.t("retry"), Error: d.agentSkillsError.Error(), Action: func() { d.loadAgentSettingsSkills(); d.settingsChanged.Notify() }})
		}
		all := ui.NewSignal(isAll())
		ui.Effect(func() { d.settingsDraftChanged.Get(); all.Set(isAll()) })
		kit.FormRow(kit.FormRowOpt{Title: d.t("settings.all"), Check: all, CheckMixed: func() bool {
			d.settingsDraftChanged.Get()
			return len(*selection) != 0
		}}).OnChange(func() { setSelected(nil, all.Peek()) })
		for _, name := range names {
			checked := ui.NewSignal(false)
			ui.Effect(func() {
				d.settingsDraftChanged.Get()
				checked.Set(isAll() || slices.Contains(*selection, name))
			})
			kit.FormRow(kit.FormRowOpt{Title: name, Check: checked}).OnChange(func() {
				selected := getSelected()
				if checked.Peek() {
					selected = append(selected, name)
				} else {
					selected = slices.DeleteFunc(selected, func(item string) bool { return item == name })
				}
				setSelected(selected, false)
			})
		}
		if addLabel != "" {
			added := ""
			d.settingAddRow(d.t(addLabel), "", &added, func() bool {
				name := strings.TrimSpace(added)
				return name == "" || capability == "mcp" && slices.Contains(names, name)
			}, func() {
				addedNames := strings.Fields(added)
				if capability == "mcp" {
					addedNames = []string{strings.TrimSpace(added)}
					d.mcpAddedNames = append(d.mcpAddedNames, addedNames...)
				}
				setSelected(append(getSelected(), addedNames...), false)
				d.settingsChanged.Notify()
			})
		}
	})
}

// agentPresetView 展开并搜索带品牌图标的 ACP 预设。
func (d *Desktop) agentPresetView(draft *agentSettingsDraft) {
	label := d.t("agent.preset")
	options := make([]kit.SelectOption, 0, len(d.agentPresets))
	for _, preset := range d.agentPresets {
		options = append(options, kit.SelectOption{Value: preset.Name, Label: preset.DisplayName, Icon: agentBrandIcon(preset.Icon)})
	}
	picked := ui.NewSignal(d.agentPresetQuery)
	kit.FormRow(kit.FormRowOpt{Title: label, Select: picked, Choices: kit.SelectOpt{Options: options, Searchable: true, Placeholder: d.t("agent.preset.placeholder")}, Disabled: func() bool { return len(options) == 0 || d.agentSaving }}).OnChange(func() {
		for _, preset := range d.agentPresets {
			if preset.Name != picked.Peek() {
				continue
			}
			used := make([]string, 0, len(d.agents))
			for _, info := range d.agents {
				used = append(used, info.Name)
			}
			filled := newAgentSettingsDraft(defs.AgentConfig{Name: agent.GetAgentPresetName(preset.Name, used), Type: defs.AgentTypeACP, Description: preset.Description, ACP: &defs.ACPCommand{Command: preset.Command, Args: preset.Args, Env: preset.Env, EphemeralParamOverwrite: preset.EphemeralParamOverwrite}}, "")
			draft.definition.Name, draft.definition.Description, draft.definition.ACP = filled.definition.Name, filled.definition.Description, filled.definition.ACP
			draft.kind, draft.command, draft.args, draft.env = filled.kind, filled.command, filled.args, filled.env
			d.agentPresetQuery = preset.Name
			d.settingsChanged.Notify()
			break
		}
	})
}

// agentModelRow 使用与其他设置项一致的下拉选择原生模型。
func (d *Desktop) agentModelRow(key, label string, model **defs.AgentModelConfig) {
	options := []kit.SelectOption{{Label: d.t("agent.use.default")}}
	selected := ""
	if *model != nil {
		selected = (*model).Provider + "/" + (*model).Model
	}
	for _, definition := range d.agentModels {
		ref := definition.Ref.String()
		options = append(options, kit.SelectOption{Value: ref, Label: ref})
	}
	d.settingChoiceRow(label, &selected, kit.SelectOpt{Options: options, Searchable: true}).Key(key).OnChange(func() {
		*model = nil
		if selected != "" {
			ref, _ := defs.ParseModelRef(selected)
			*model = &defs.AgentModelConfig{Provider: ref.ProviderID, Model: ref.ModelID}
		}
	})
}

// saveAgentSettings 提交完整定义，成功后更新列表与草稿基线。
func (d *Desktop) saveAgentSettings(draft *agentSettingsDraft) {
	if d.agentSaving || draft.isCapabilitySelectionInvalid() {
		return
	}
	tab := d.workspace.getRootSessionTab()
	value := draft.definition
	value.Type = defs.AgentType(draft.kind)
	value.Name = strings.TrimSpace(value.Name)
	if draft.editingName == "" && slices.ContainsFunc(d.agents, func(info runtime.AgentInfo) bool { return info.Name == value.Name }) {
		d.agentError = fmt.Errorf(d.t("agent.name.already.exists"), value.Name)
		return
	}
	if value.Type == defs.AgentTypeACP {
		if draft.editingName == "" {
			value.CodeMode = nil
		}
		value.Model, value.CompactModel, value.Instructions, value.MaxSteps = nil, nil, "", nil
		value.RootInstructions = ""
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
	submitted := *draft
	submitted.env = nil
	for _, row := range draft.env {
		copy := *row
		submitted.env = append(submitted.env, &copy)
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
				if d.agentDraft == draft {
					submitted.editingName, submitted.definition.Name = value.Name, value.Name
					draft.editingName, draft.definition.Name = value.Name, value.Name
					d.agentBaseline = submitted
				}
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
