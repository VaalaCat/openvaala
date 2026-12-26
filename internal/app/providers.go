package app

import (
	"cmp"
	"fmt"
	"maps"
	"math/big"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/pkg/defs"
)

// loadProviders 读取完整配置及默认模型，保留有修改的编辑原文。
func (d *Desktop) loadProviders() {
	// 1. 外部变化不覆盖正在编辑的草稿。
	if d.client == nil || d.providerLoading {
		return
	}
	d.providerLoading = true
	defaultRevision := d.defaultModelRevision
	client := d.client
	server, foreground, ctx := d.serverConnection, d.foregroundRequest, cmp.Or(d.foregroundCtx, d.ctx)
	d.tasks.Go(func() {
		providers, defaultModel, defaults, err := client.ListProviders(ctx)
		d.window.Update(func() {
			defer d.settingsChanged.Notify()
			if !d.isForegroundServerRequest(server, foreground) {
				return
			}
			d.providerLoading = false
			d.providerError = err
			if err != nil {
				return
			}
			d.providers = providers
			if defaultRevision == d.defaultModelRevision && !d.defaultModelSaving && !d.providerSaving {
				d.defaultModel = defaultModel
			}
			d.modelDefaults = defaults
			if d.providerDraft != nil {
				for _, provider := range providers {
					if provider.ID == d.providerDraft.ID {
						fresh := providerToDraft(provider)
						fresh.EditingID = provider.ID
						if d.defaultModel.ProviderID == provider.ID {
							fresh.DefaultModelKey = d.defaultModel.ModelID
						}
						if d.isProviderDirty() {
							if !reflect.DeepEqual(fresh, d.providerBaseline) {
								d.showToast(kit.ToastOpt{Title: d.t("configuration.changed.externally.your.draft.is.preserved"), Kind: kit.ToastInfo})
							}
						} else {
							if d.providerSubpage == "model" {
								for _, m := range d.providerDraft.Models {
									if m.Key == d.providerModelKey {
										d.providerModelKey = m.Alias
										break
									}
								}
							}
							d.providerDraft = fresh
							d.providerBaseline = cloneProviderDraft(fresh)
						}
					}
				}
			}
		})
	})
}

// providersView 显示模型服务列表或当前编辑页。
func (d *Desktop) providersView() {
	if d.providerError != nil && (d.providerDraft != nil || d.providers == nil || shouldShowLoadError(d.serverConnection, d.providerError)) {
		d.errorMessageView(d.providerError)
		if d.providerDraft == nil {
			kit.FormRow(kit.FormRowOpt{Title: d.t("retry"), Action: d.loadProviders})
		}
	}
	if draft := d.providerDraft; draft != nil {
		d.providerFormView(draft)
		return
	}
	kit.SettingSection(kit.SettingSectionOpt{}, func() {
		for _, provider := range d.providers {
			kit.FormRow(kit.FormRowOpt{Title: provider.ID, Description: provider.BaseURL, Open: func() { d.openProvider(provider, provider.ID, "") }, Trailing: func() {
				if d.defaultModel.ProviderID == provider.ID {
					kit.SettingValue(d.t("default.badge"))
				}
				kit.SettingValue(fmt.Sprintf(d.t("model.count"), len(provider.Models)))
			}}).Key(provider.ID)
		}
		kit.FormRow(kit.FormRowOpt{Title: d.t("settings.add"), Open: func() { d.openProvider(defs.ProviderConfig{Protocol: "openai_chat"}, "", "") }, Disabled: func() bool { return d.providerSaving }})
	})
	var options []string
	for _, provider := range d.providers {
		for alias := range provider.Models {
			options = append(options, provider.ID+"/"+alias)
		}
	}
	slices.Sort(options)
	if len(options) > 0 {
		kit.SettingSection(kit.SettingSectionOpt{}, func() {
			ref := d.defaultModel
			if d.defaultModelSelection != (defs.ModelRef{}) {
				ref = d.defaultModelSelection
			}
			selected := ui.NewSignal(ref.String())
			kit.FormRow(kit.FormRowOpt{Title: d.t("default.model"), Select: selected, Choices: kit.SelectOpt{Options: selectOptions(options, options), Searchable: true}, Disabled: func() bool { d.connectionChanged.Get(); return d.client == nil || d.clientStopped }}).OnChange(func() { d.setDefaultModel(selected.Peek()) })
		})
	}
}

// setDefaultModel 记录最新的选择；同一时间只提交一次默认模型修改。
func (d *Desktop) setDefaultModel(model string) {
	ref, err := defs.ParseModelRef(model)
	if err != nil || d.client == nil || d.clientStopped {
		return
	}
	d.defaultModelSelection = ref
	d.saveDefaultModelSelection()
	d.settingsChanged.Notify()
}

// saveDefaultModelSelection 写入尚未保存的最新选择。
func (d *Desktop) saveDefaultModelSelection() {
	ref := d.defaultModelSelection
	if d.defaultModelSaving || d.providerSaving || ref == (defs.ModelRef{}) {
		return
	}
	if ref == d.defaultModel {
		d.defaultModelSelection = defs.ModelRef{}
		return
	}
	d.defaultModelSaving = true
	d.defaultModelRevision++
	client := d.client
	server, foreground, ctx := d.serverConnection, d.foregroundRequest, cmp.Or(d.foregroundCtx, d.ctx)
	d.tasks.Go(func() {
		result, err := client.SetDefaultModel(ctx, ref)
		d.window.Update(func() {
			if !d.isForegroundServerRequest(server, foreground) {
				return
			}
			d.defaultModelSaving = false
			if err == nil {
				d.defaultModel = ref
			}
			if d.defaultModelSelection != ref {
				d.saveDefaultModelSelection()
			} else {
				d.defaultModelSelection = defs.ModelRef{}
				if err != nil {
					d.showFailure(err)
				} else {
					d.showSuccess(d.t("default.model.saved"), "")
					if len(result.PendingConversationIDs) > 0 {
						d.showToast(kit.ToastOpt{Title: fmt.Sprintf(d.t("pending.conversations.apply.when.idle"), len(result.PendingConversationIDs)), Description: joinConversationIDs(result.PendingConversationIDs), Kind: kit.ToastInfo})
					}
				}
			}
			d.settingsChanged.Notify()
		})
	})
}

// providerFormView 绘制连接、模型和高级设置，子页直接编辑同一草稿。
func (d *Desktop) providerFormView(draft *providerDraft) {
	protocols := []string{"openai_chat", "openai_responses", "claude"}
	labels := make([]string, len(protocols))
	for i, p := range protocols {
		labels[i] = getProtocolLabel(p)
	}
	switch d.providerSubpage {
	case "model":
		for _, model := range draft.Models {
			if model.Key == d.providerModelKey {
				d.providerModelRows(model, protocols, labels)
				return
			}
		}
	case "add":
		d.addProviderModelsView(draft)
		return
	case "endpoints":
		kit.SettingSection(kit.SettingSectionOpt{}, func() {
			for i, p := range protocols {
				value := draft.Endpoints[p]
				d.settingInputRow("provider-endpoint:"+p, labels[i], "", &value, settingInputOpt{Placeholder: d.t("provider.endpoint.default")}).OnChange(func() { draft.Endpoints[p] = value })
			}
		})
		return
	case "headers":
		d.keyValueSection("", &draft.Headers, keyValueSectionOpt{addLabel: d.t("add.header"), addHint: d.t("headers.hint"), removeLabel: d.t("remove.header")})
		return
	}
	if draft.EditingID == "" {
		kit.SettingSection(kit.SettingSectionOpt{}, d.providerPresetView)
	}
	kit.SettingSection(kit.SettingSectionOpt{Title: d.t("executor.section.connection")}, func() {
		if draft.EditingID == "" {
			d.settingInputRow("provider-id", d.t("provider.id"), "", &draft.ID, settingInputOpt{Error: draft.IDError})
		}
		d.settingChoiceRow(d.t("protocol"), &draft.Protocol, kit.SelectOpt{Options: selectOptions(protocols, labels)})
		d.settingInputRow("provider-base-url", d.t("provider.url"), "", &draft.BaseURL, settingInputOpt{Placeholder: "https://api.example.org/v1"})
		d.settingInputRow("provider-api-key", d.t("provider.key"), "", &draft.APIKey, settingInputOpt{RevealPassword: true, Placeholder: d.t("settings.unset")})
	})
	kit.SettingSection(kit.SettingSectionOpt{Title: d.t("provider.section.models")}, func() {
		keys, labels := []string{""}, []string{d.t("keep.global.default")}
		for _, model := range draft.Models {
			upstream := model.UpstreamModel
			if upstream == model.Alias {
				upstream = ""
			}
			kit.FormRow(kit.FormRowOpt{Title: model.Alias, Description: upstream, Open: func() { d.providerModelKey = model.Key; d.openProviderSubpage("model") }, Trailing: func() {
				ui.Show(func() bool { d.settingsDraftChanged.Get(); return draft.DefaultModelKey == model.Key }, func() { kit.SettingValue(d.t("default.badge")) })
			}}).Key(model.Key)
			keys, labels = append(keys, model.Key), append(labels, model.Alias)
		}
		kit.FormRow(kit.FormRowOpt{Title: d.t("add.model"), Open: func() { d.openProviderSubpage("add") }})
		d.settingChoiceRow(d.t("default.model"), &draft.DefaultModelKey, kit.SelectOpt{Options: selectOptions(keys, labels)})
	})
	kit.SettingSection(kit.SettingSectionOpt{Title: d.t("executor.section.advanced")}, func() {
		var endpoints int
		for _, v := range draft.Endpoints {
			if strings.TrimSpace(v) != "" {
				endpoints++
			}
		}
		d.settingsSubpageRow(d.t("provider.section.endpoints"), d.settingsCount(endpoints, "settings.unset"), func() { d.openProviderSubpage("endpoints") })
		d.settingsSubpageRow(d.t("provider.section.headers"), d.settingsCount(len(draft.Headers), "settings.unset"), func() { d.openProviderSubpage("headers") })
	})
	if draft.EditingID != "" {
		d.settingsDeleteRow(d.isProviderDirty, func() {
			d.confirm = confirmation{Kind: "delete-provider", ProviderID: draft.EditingID}
			d.confirmError = nil
			d.confirmOpen = true
			d.dialogsChanged.Notify()
		})
	}
}

func (d *Desktop) openProviderSubpage(page string) {
	d.providerSubpage = page
	if page == "add" {
		d.providerUpstreamQuery.Set("")
		d.providerCatalogQuery.Set("")
	}
	d.settingsChanged.Notify()
}

// providerPresetView 在新增表单中显示可搜索的服务预设。
func (d *Desktop) providerPresetView() {
	if !d.catalogRequested {
		d.loadCatalogProviders()
	}
	label := d.t("provider.preset")
	if d.catalogError != nil {
		kit.FormRow(kit.FormRowOpt{Title: label, Description: d.catalogError.Error(), Trailing: func() {
			kit.SettingButton(d.t("retry")).OnClick(func() {
				d.catalogError = nil
				d.loadCatalogProviders()
				d.settingsChanged.Notify()
			})
		}})
		return
	}

	options := make([]kit.SelectOption, 0, len(d.catalogProviders))
	for _, provider := range d.catalogProviders {
		options = append(options, kit.SelectOption{Value: provider.ID, Label: provider.Name, Description: provider.ID})
	}
	selected := ui.NewSignal(d.selectedCatalog)
	kit.FormRow(kit.FormRowOpt{Title: label, Select: selected, Choices: kit.SelectOpt{
		Options: options, Label: label, Placeholder: d.t("provider.preset.placeholder"),
		Disabled: func() bool { return len(options) == 0 || d.providerSaving }, Searchable: true,
	}}).OnChange(func() {
		for _, provider := range d.catalogProviders {
			if provider.ID == selected.Peek() {
				d.openProvider(defs.ProviderConfig{ID: provider.ID, Protocol: provider.Protocol, BaseURL: provider.BaseURL}, "", provider.ID)
				break
			}
		}
		d.settingsChanged.Notify()
	})
}

// addProviderModelsView 汇集手填、服务拉取和目录选择。
func (d *Desktop) addProviderModelsView(draft *providerDraft) {
	kit.SettingSection(kit.SettingSectionOpt{Title: d.t("model.add.manual")}, func() {
		d.settingAddRow(d.t("upstream.model.id"), d.t("model.ids.comma.placeholder"), &d.manualModel, func() bool { return strings.TrimSpace(d.manualModel) == "" }, func() { addManualModels(draft, d.manualModel); d.manualModel = ""; d.backFromSettings() })
	})
	errText := ""
	if d.providerFetchError != nil {
		errText = d.providerFetchError.Error()
	}
	kit.SettingSection(kit.SettingSectionOpt{Title: d.t("model.add.upstream")}, func() {
		kit.FormRow(kit.FormRowOpt{Title: d.t("fetch.upstream.models"), Error: errText, Action: d.fetchProviderModels, Disabled: func() bool { return d.client == nil || d.clientStopped || d.modelsFetching }})
		d.providerModelChoices(draft, d.fetchedModels, &d.providerUpstreamQuery, d.t("search.model"))
	})
	if d.selectedCatalog != "" {
		kit.SettingSection(kit.SettingSectionOpt{Title: d.t("catalog.models")}, func() {
			if d.catalogModels == nil {
				kit.FormRow(kit.FormRowOpt{Title: d.t("retry"), Action: func() { d.loadCatalogModels(d.selectedCatalog) }})
			}
			d.providerModelChoices(draft, d.catalogModels, &d.providerCatalogQuery, d.t("search.catalog"))
		})
	}
}

func (d *Desktop) providerModelChoices(draft *providerDraft, models map[string]*defs.ProviderModelConfig, query *ui.Signal[string], searchPlaceholder string) {
	if len(models) == 0 {
		return
	}
	kit.FormRow(kit.FormRowOpt{Text: query, Search: true, Input: kit.InputOpt{Placeholder: searchPlaceholder}})
	keys := make([]string, 0, len(models))
	for key := range models {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	ui.DynamicOn(func() string { return strings.ToLower(query.Get()) }, func(filter string) {
		// 1. 同一名字前缀为一组，余项归入「其他」。
		groups := make(map[string][]string)
		var groupOrder []string
		for _, name := range keys {
			if !strings.Contains(strings.ToLower(name), filter) {
				continue
			}
			group, _, ok := strings.Cut(name, "-")
			if !ok {
				group = ""
			}
			if groups[group] == nil {
				groupOrder = append(groupOrder, group)
			}
			groups[group] = append(groups[group], name)
		}
		var other []string
		for _, group := range groupOrder {
			if group == "" || len(groups[group]) < 2 {
				other = append(other, groups[group]...)
				delete(groups, group)
			}
		}
		groupOrder = slices.DeleteFunc(groupOrder, func(g string) bool { return len(groups[g]) == 0 })
		if len(other) > 0 {
			slices.Sort(other)
			groups[""] = other
			groupOrder = append(groupOrder, "")
		}
		// 2. 全选和单项写回同一草稿，并同步目录和拉取结果中重复的模型。
		for _, group := range groupOrder {
			names := groups[group]
			signals := make(map[string]*ui.Signal[bool], len(names))
			all := ui.NewSignal(false)
			var selected ui.Signal[int]
			for _, name := range names {
				signals[name] = ui.NewSignal(false)
			}
			ui.Effect(func() {
				d.settingsDraftChanged.Get()
				n := 0
				for _, name := range names {
					checked := slices.ContainsFunc(draft.Models, func(m *providerModelDraft) bool { return m.Key == name })
					signals[name].Set(checked)
					if checked {
						n++
					}
				}
				all.Set(n == len(names))
				selected.Set(n)
			})
			selectAllLabel := d.t("model.select.other.all")
			if group != "" {
				selectAllLabel = fmt.Sprintf(d.t("model.select.all"), group)
			}
			kit.FormRow(kit.FormRowOpt{Title: selectAllLabel, Check: all, CheckMixed: func() bool { n := selected.Get(); return n > 0 && n < len(names) }}).OnChange(func() {
				for _, name := range names {
					if signals[name].Peek() != all.Peek() {
						d.setCatalogModelChosen(draft, name, models[name], all.Peek())
					}
				}
				d.settingsDraftChanged.Notify()
			})
			for _, name := range names {
				checked := signals[name]
				kit.FormRow(kit.FormRowOpt{Title: name, Check: checked}).OnChange(func() {
					d.setCatalogModelChosen(draft, name, models[name], checked.Peek())
					d.settingsDraftChanged.Notify()
				})
			}
		}
	})
}

// setCatalogModelChosen 勾选时把目录模型加进草稿（优先恢复刚移除的同名模型），取消时移除并保留以便恢复。
func (d *Desktop) setCatalogModelChosen(draft *providerDraft, name string, config *defs.ProviderModelConfig, chosen bool) {
	if chosen {
		model := draft.RemovedModels[name]
		if model == nil {
			model = modelToDraft(name, config)
		}
		delete(draft.RemovedModels, name)
		draft.Models = append(draft.Models, model)
		return
	}
	for _, model := range draft.Models {
		if model.Key == name {
			draft.RemovedModels[name] = model
		}
	}
	draft.Models = slices.DeleteFunc(draft.Models, func(model *providerModelDraft) bool { return model.Key == name })
}

// providerModelRows 编辑一个模型；继承与显式空列表分别保存。
func (d *Desktop) providerModelRows(model *providerModelDraft, protocols, labels []string) {
	kit.SettingSection(kit.SettingSectionOpt{Title: d.t("executor.section.basic")}, func() {
		oldAlias := model.Alias
		var upstreamChanged ui.Signal[struct{}]
		d.settingInputRow("model-alias", d.t("alias"), "", &model.Alias, settingInputOpt{Error: model.Error}).OnChange(func() {
			if model.UpstreamModel == "" && strings.TrimSpace(model.Alias) != strings.TrimSpace(oldAlias) {
				model.UpstreamModel = strings.TrimSpace(oldAlias)
				upstreamChanged.Notify()
			}
		})
		ui.Dynamic(func() {
			upstreamChanged.Get()
			d.settingInputRow("model-upstream", d.t("upstream.id"), "", &model.UpstreamModel, settingInputOpt{})
		})
		d.settingInputRow("model-display", d.t("display.name"), "", &model.DisplayName, settingInputOpt{})
		d.settingInputRow("model-description", d.t("model.description"), "", &model.Description, settingInputOpt{})
		d.settingChoiceRow(d.t("protocol"), &model.Protocol, kit.SelectOpt{Options: selectOptions(append([]string{""}, protocols...), append([]string{d.modelInheritedLabel(getProtocolLabel(d.providerDraft.Protocol))}, labels...))})
	})
	kit.SettingSection(kit.SettingSectionOpt{Title: d.t("model.capacity")}, func() {
		d.settingInputRow("model-context", d.t("context.window.k.m"), "", &model.ContextWindow, settingInputOpt{Placeholder: "128k"})
		d.settingInputRow("model-output", d.t("max.output.k.m"), "", &model.MaxOutputTokens, settingInputOpt{Placeholder: "16k"})
	})
	kit.SettingSection(kit.SettingSectionOpt{Title: d.t("model.reasoning")}, func() {
		thinking := d.t("settings.off")
		if d.modelDefaults.Thinking {
			thinking = d.t("settings.on")
		}
		d.settingChoiceRow(d.t("thinking"), &model.Thinking, kit.SelectOpt{Options: selectOptions([]string{"inherit", "true", "false"}, []string{d.modelInheritedLabel(thinking), d.t("thinking.enabled"), d.t("thinking.disabled")})})
		inherit := d.modelInheritanceRow(d.t("model.reasoning.list"), strings.Join(d.modelDefaults.ReasoningEfforts, ", "), &model.InheritReasoning)
		ui.Show(inherit, func() {
			d.settingInputRow("model-efforts", d.t("model.reasoning.efforts"), "", &model.ReasoningEfforts, settingInputOpt{Placeholder: "low, medium, high"})
		})
		ui.DynamicOn(func() string {
			d.settingsDraftChanged.Get()
			if model.InheritReasoning {
				return strings.Join(d.modelDefaults.ReasoningEfforts, ",")
			}
			return model.ReasoningEfforts
		}, func(raw string) {
			values := strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ' ' })
			if model.DefaultReasoningEffort != "" && !slices.Contains(values, model.DefaultReasoningEffort) {
				values = append(values, model.DefaultReasoningEffort)
			}
			d.settingChoiceRow(d.t("default.reasoning.effort"), &model.DefaultReasoningEffort, kit.SelectOpt{Options: selectOptions(append([]string{""}, values...), append([]string{d.modelInheritedLabel(d.modelDefaults.DefaultReasoningEffort)}, values...))})
		})
	})
	for _, group := range []struct {
		title, label string
		inherited    *bool
		value        *string
		options      []string
	}{
		{"model.input.capabilities", "model.input.types", &model.InheritInputs, &model.Inputs, []string{"text", "image", "audio", "video", "pdf"}},
		{"model.merge.messages", "model.merge.messages", &model.InheritMerge, &model.MergeRoles, []string{"system", "user", "assistant", "tool"}},
	} {
		kit.SettingSection(kit.SettingSectionOpt{Title: d.t(group.title)}, func() {
			inheritedValue := strings.Join(d.modelDefaults.MergeMessageRoles, ", ")
			if inheritedValue == "" {
				inheritedValue = d.t("model.merge.none")
			}
			if group.title == "model.input.capabilities" {
				inputs := d.modelDefaults.Capabilities.Input
				if len(inputs) == 0 {
					inputs = []string{"text"}
				}
				inputLabels := make([]string, 0, len(inputs))
				for _, input := range inputs {
					if slices.Contains(group.options, input) {
						input = d.t("model.input." + input)
					}
					inputLabels = append(inputLabels, input)
				}
				inheritedValue = strings.Join(inputLabels, ", ")
			}
			label := d.t(group.label)
			if group.title == "model.merge.messages" {
				label = d.t("model.merge.roles")
			}
			inherit := d.modelInheritanceRow(label, inheritedValue, group.inherited)
			ui.Show(inherit, func() {
				kit.FormRow(kit.FormRowOpt{Body: func() {
					values := strings.FieldsFunc(*group.value, func(r rune) bool { return r == ',' || r == ' ' })
					options := append([]string(nil), group.options...)
					for _, v := range values {
						if !slices.Contains(options, v) {
							options = append(options, v)
						}
					}
					signal := ui.NewSignal(strings.Join(values, ", "))
					kit.SettingTags(options, func(i int) bool { return slices.Contains(strings.Split(signal.Get(), ", "), options[i]) }, func(i int) {
						name := options[i]
						cur := strings.FieldsFunc(signal.Peek(), func(r rune) bool { return r == ',' || r == ' ' })
						if slices.Contains(cur, name) {
							cur = slices.DeleteFunc(cur, func(v string) bool { return v == name })
						} else {
							cur = append(cur, name)
						}
						signal.Set(strings.Join(cur, ", "))
						*group.value = strings.Join(cur, ", ")
						d.settingsDraftChanged.Notify()
					}, true)
				}})
			})
		})
	}
	kit.SettingSection(kit.SettingSectionOpt{}, func() {
		kit.FormRow(kit.FormRowOpt{Title: d.t("remove.model"), Danger: true, Action: func() { d.setCatalogModelChosen(d.providerDraft, model.Key, nil, false); d.backFromSettings() }})
	})
}

func (d *Desktop) modelInheritedLabel(value string) string {
	if value == "" {
		return d.t("settings.inherit")
	}
	return fmt.Sprintf(d.t("settings.inherit.value"), value)
}

func (d *Desktop) modelInheritanceRow(title, inheritedValue string, inherit *bool) func() bool {
	value := "inherit"
	if !*inherit {
		value = "custom"
	}
	signal := ui.NewSignal(value)
	kit.FormRow(kit.FormRowOpt{Title: title, Select: signal, Choices: kit.SelectOpt{Options: selectOptions([]string{"inherit", "custom"}, []string{d.modelInheritedLabel(inheritedValue), d.t("settings.custom")})}}).OnChange(func() { *inherit = signal.Peek() == "inherit"; d.settingsDraftChanged.Notify() })
	return func() bool { return signal.Get() == "custom" }
}

func (d *Desktop) settingInputRow(key, title, description string, value *string, opt settingInputOpt) ui.Element {
	text := ui.NewSignal(*value)
	return kit.FormRow(kit.FormRowOpt{Title: title, Description: description, Error: opt.Error, Text: text, RevealPassword: opt.RevealPassword, Input: kit.InputOpt{
		ReadOnly: opt.ReadOnly, Placeholder: opt.Placeholder, Password: opt.Password, AutoFocus: opt.AutoFocus, OnSubmit: opt.OnSubmit,
	}}).Key(key).OnChange(func() { *value = text.Peek(); d.settingsDraftChanged.Notify() })

}

// openProvider 切换模型服务编辑目标，有未保存原文时先确认放弃。
func (d *Desktop) openProvider(provider defs.ProviderConfig, editingID, catalogID string) {
	d.providerSubpage, d.providerModelKey = "", ""
	d.catalogModels, d.fetchedModels = nil, nil
	d.providerFetchError = nil
	d.manualModel = ""
	defer d.settingsChanged.Notify()
	d.providerDraft = providerToDraft(provider)
	d.providerDraft.EditingID = editingID
	if d.defaultModel.ProviderID == editingID && editingID != "" {
		d.providerDraft.DefaultModelKey = d.defaultModel.ModelID
	}
	d.providerBaseline = cloneProviderDraft(d.providerDraft)
	d.providerError = nil
	d.catalogModels = nil
	d.selectedCatalog = catalogID
	if catalogID != "" {
		d.loadCatalogModels(catalogID)
	}
}

// saveProvider 校验具体字段并提交整份 Provider。
func (d *Desktop) saveProvider() {
	tab := d.workspace.getRootSessionTab()
	if d.client == nil || d.clientStopped || d.providerSaving || d.defaultModelSaving {
		return
	}
	// 1. 无效原文留在各自字段，服务端失败留在表单。
	draft := d.providerDraft
	draft.IDError = ""
	if draft.EditingID != "" && draft.ID != draft.EditingID {
		draft.IDError = d.t("an.existing.provider.id.cannot.be.changed")
		return
	}
	if draft.EditingID == "" && slices.ContainsFunc(d.providers, func(provider defs.ProviderConfig) bool { return provider.ID == strings.TrimSpace(draft.ID) }) {
		draft.IDError = d.t("provider.id.already.exists")
		return
	}
	provider, err := draftToProvider(draft, d.modelDefaults)
	if err != nil {
		d.providerError = err
		return
	}
	defaultModel, err := getProviderDefaultModel(draft, d.providerBaseline, d.defaultModel)
	if err != nil {
		d.providerError = err
		return
	}
	d.providerSaving = true
	d.providerError = nil
	client := d.client
	server, foreground, ctx := d.serverConnection, d.foregroundRequest, cmp.Or(d.foregroundCtx, d.ctx)
	submitted := cloneProviderDraft(draft)
	d.tasks.Go(func() {
		result, err := client.SetProvider(ctx, provider, defaultModel)
		d.window.Update(func() {
			defer d.settingsChanged.Notify()
			if !d.isForegroundServerRequest(server, foreground) {
				return
			}
			d.providerSaving = false
			defer d.saveDefaultModelSelection()
			if err == nil && defaultModel != (defs.ModelRef{}) {
				d.defaultModel = defaultModel
				d.defaultModelRevision++
			}
			if d.providerDraft != draft {
				if err != nil {
					d.showFailure(err)
				}
				return
			}
			d.providerError = err
			if err != nil {
				return
			}
			submitted.EditingID = provider.ID
			draft.EditingID = provider.ID
			d.providerBaseline = submitted
			detail := ""
			if len(result.PendingConversationIDs) > 0 {
				detail = fmt.Sprintf("%s: %s", fmt.Sprintf(d.t("pending.conversations.apply.when.idle"), len(result.PendingConversationIDs)), joinConversationIDs(result.PendingConversationIDs))
			}
			d.showSuccess(d.t("provider.saved"), detail)
			d.loadProviders()
			d.loadModels(tab, tab.getReadingTarget())
		})
	})
}

// getProviderDefaultModel 按模型稳定行选择同次保存的默认引用。
func getProviderDefaultModel(draft, baseline *providerDraft, existing defs.ModelRef) (defs.ModelRef, error) {
	// 1. 别名改变时使用该行的新别名，删除默认行要求选择替代模型。
	key := ""
	if draft.DefaultModelKey != "" && (baseline == nil || draft.DefaultModelKey != baseline.DefaultModelKey) {
		key = draft.DefaultModelKey
	} else if existing.ProviderID == draft.ID {
		key = existing.ModelID
		if baseline != nil {
			for _, model := range baseline.Models {
				if strings.TrimSpace(model.Alias) == existing.ModelID {
					key = model.Key
					break
				}
			}
		}
	}
	if key == "" {
		return defs.ModelRef{}, nil
	}
	for _, model := range draft.Models {
		if model.Key == key {
			ref := defs.ModelRef{ProviderID: strings.TrimSpace(draft.ID), ModelID: strings.TrimSpace(model.Alias)}
			if ref == existing {
				return defs.ModelRef{}, nil
			}
			return ref, nil
		}
	}
	return defs.ModelRef{}, fmt.Errorf("select a replacement default model")
}

// isProviderDirty Provider 编辑草稿是否与已保存基线不同？
func (d *Desktop) isProviderDirty() bool {
	return d.providerDraft != nil && !reflect.DeepEqual(d.providerDraft, d.providerBaseline)
}
func providerToDraft(provider defs.ProviderConfig) *providerDraft {
	protocol := provider.Protocol
	if protocol == "" {
		protocol = "openai_responses"
	}
	draft := &providerDraft{ID: provider.ID, Protocol: protocol, BaseURL: provider.BaseURL, APIKey: provider.APIKey, Endpoints: map[string]string{}, RemovedModels: map[string]*providerModelDraft{}}
	draft.HarnessToolProfile = provider.HarnessToolProfile
	draft.ClearReasoningOnErrors = slices.Clone(provider.ClearReasoningOnErrors)
	for key, value := range provider.Endpoints {
		draft.Endpoints[key] = value
	}
	draft.Headers = newKeyValueRows(provider.Headers)
	keys := []string{}
	for key := range provider.Models {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		draft.Models = append(draft.Models, modelToDraft(key, provider.Models[key]))
	}
	return draft
}
func modelToDraft(alias string, model *defs.ProviderModelConfig) *providerModelDraft {
	if model == nil {
		model = &defs.ProviderModelConfig{}
	}
	draft := &providerModelDraft{Key: alias, Alias: alias, UpstreamModel: model.UpstreamModel, DisplayName: model.DisplayName, Protocol: model.Protocol, Thinking: "inherit", InheritReasoning: model.ReasoningEfforts == nil, InheritInputs: model.Capabilities.Input == nil, InheritMerge: model.MergeMessageRoles == nil, ReasoningEfforts: strings.Join(model.ReasoningEfforts, ", "), DefaultReasoningEffort: model.DefaultReasoningEffort, Inputs: strings.Join(model.Capabilities.Input, ", "), MergeRoles: strings.Join(model.MergeMessageRoles, ", ")}
	draft.original = *model
	draft.Description = model.Description
	draft.HarnessToolProfile = model.HarnessToolProfile
	draft.ClearReasoningOnErrors = slices.Clone(model.ClearReasoningOnErrors)
	if model.ContextWindow != 0 {
		draft.ContextWindow = strconv.Itoa(model.ContextWindow)
	}
	if model.MaxOutputTokens != 0 {
		draft.MaxOutputTokens = strconv.Itoa(model.MaxOutputTokens)
	}
	if model.Thinking != nil {
		draft.Thinking = strconv.FormatBool(*model.Thinking)
	}
	return draft
}
func cloneProviderDraft(draft *providerDraft) *providerDraft {
	if draft == nil {
		return nil
	}
	copy := *draft
	copy.ClearReasoningOnErrors = slices.Clone(draft.ClearReasoningOnErrors)
	copy.Endpoints = map[string]string{}
	for key, value := range draft.Endpoints {
		copy.Endpoints[key] = value
	}
	copy.Headers = nil
	for _, header := range draft.Headers {
		value := *header
		copy.Headers = append(copy.Headers, &value)
	}
	copy.Models = nil
	copy.RemovedModels = map[string]*providerModelDraft{}
	for key, model := range draft.RemovedModels {
		value := *model
		value.ClearReasoningOnErrors = slices.Clone(model.ClearReasoningOnErrors)
		copy.RemovedModels[key] = &value
	}
	for _, model := range draft.Models {
		value := *model
		value.ClearReasoningOnErrors = slices.Clone(model.ClearReasoningOnErrors)
		copy.Models = append(copy.Models, &value)
	}
	return &copy
}
func addManualModels(draft *providerDraft, raw string) {
	for _, name := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\t' }) {
		if slices.ContainsFunc(draft.Models, func(model *providerModelDraft) bool { return model.Alias == name || model.UpstreamModel == name }) {
			continue
		}
		restored := false
		for key, model := range draft.RemovedModels {
			if model.Alias == name || model.UpstreamModel == name {
				draft.Models = append(draft.Models, model)
				delete(draft.RemovedModels, key)
				restored = true
				break
			}
		}
		if restored {
			continue
		}
		alias := defs.GetProviderModelKey(name)
		base := alias
		for i := 2; slices.ContainsFunc(draft.Models, func(model *providerModelDraft) bool { return model.Alias == alias }); i++ {
			alias = fmt.Sprintf("%s-%d", base, i)
		}
		model := modelToDraft(alias, nil)
		for suffix := 2; slices.ContainsFunc(draft.Models, func(existing *providerModelDraft) bool { return existing.Key == model.Key }) || draft.RemovedModels[model.Key] != nil; suffix++ {
			model.Key = fmt.Sprintf("%s-%d", alias, suffix)
		}
		if alias != name {
			model.UpstreamModel = name
		}
		draft.Models = append(draft.Models, model)
	}
}

// draftToProvider 逐字段校验并保留可选列表与布尔的继承区别。
func draftToProvider(draft *providerDraft, defaults defs.ModelDefaults) (defs.ProviderConfig, error) {
	// 1. 校验服务 ID、模型别名和数量原文。
	provider := defs.ProviderConfig{ID: strings.TrimSpace(draft.ID), Protocol: draft.Protocol, BaseURL: strings.TrimSpace(draft.BaseURL), APIKey: strings.TrimSpace(draft.APIKey), Endpoints: map[string]string{}, Models: map[string]*defs.ProviderModelConfig{}}
	provider.HarnessToolProfile = draft.HarnessToolProfile
	provider.ClearReasoningOnErrors = slices.Clone(draft.ClearReasoningOnErrors)
	if !validConfigID(provider.ID) {
		return provider, fmt.Errorf("invalid provider ID")
	}
	for protocol, url := range draft.Endpoints {
		if strings.TrimSpace(url) != "" {
			provider.Endpoints[protocol] = strings.TrimSpace(url)
		}
	}
	provider.Headers = keyValueMap(draft.Headers)
	for _, draftModel := range draft.Models {
		draftModel.Error = ""
		alias := strings.TrimSpace(draftModel.Alias)
		if !validConfigID(alias) {
			draftModel.Error = "invalid model alias"
			return provider, fmt.Errorf("%s: %s", alias, draftModel.Error)
		}
		if _, exists := provider.Models[alias]; exists {
			draftModel.Error = "duplicate model alias"
			return provider, fmt.Errorf("%s: %s", alias, draftModel.Error)
		}
		context, err := parseNumberUnit(draftModel.ContextWindow)
		if err != nil {
			draftModel.Error = "context_window: " + err.Error()
			return provider, err
		}
		output, err := parseNumberUnit(draftModel.MaxOutputTokens)
		if err != nil {
			draftModel.Error = "max_output_tokens: " + err.Error()
			return provider, err
		}
		model := new(draftModel.original)
		model.Protocol, model.UpstreamModel, model.DisplayName = draftModel.Protocol, strings.TrimSpace(draftModel.UpstreamModel), draftModel.DisplayName
		model.ContextWindow, model.MaxOutputTokens, model.DefaultReasoningEffort = context, output, draftModel.DefaultReasoningEffort
		model.Thinking, model.ReasoningEfforts, model.Capabilities.Input, model.MergeMessageRoles = nil, nil, nil, nil
		model.Description = draftModel.Description
		model.HarnessToolProfile = draftModel.HarnessToolProfile
		model.ClearReasoningOnErrors = slices.Clone(draftModel.ClearReasoningOnErrors)
		if draftModel.Thinking != "inherit" {
			enabled := draftModel.Thinking == "true"
			model.Thinking = &enabled
		}
		if !draftModel.InheritReasoning {
			model.ReasoningEfforts, err = parseOptionalList(draftModel.ReasoningEfforts)
			if err != nil {
				draftModel.Error = err.Error()
				return provider, err
			}
		}
		if !draftModel.InheritInputs {
			model.Capabilities.Input, err = parseOptionalList(draftModel.Inputs)
			if err != nil {
				return provider, err
			}
		}
		if !draftModel.InheritMerge {
			model.MergeMessageRoles, err = parseOptionalList(draftModel.MergeRoles)
			if err != nil {
				return provider, err
			}
		}
		efforts := model.ReasoningEfforts
		if efforts == nil {
			efforts = defaults.ReasoningEfforts
		}
		if model.DefaultReasoningEffort != "" && !slices.Contains(efforts, model.DefaultReasoningEffort) {
			draftModel.Error = "default reasoning effort is unavailable"
			return provider, fmt.Errorf("%s", draftModel.Error)
		}
		provider.Models[alias] = model
	}
	return provider, nil
}

func validConfigID(id string) bool {
	if id == "" || id == "." || id == ".." {
		return false
	}
	for _, r := range id {
		if !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}
func parseNumberUnit(raw string) (int, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return 0, nil
	}
	match := regexp.MustCompile(`(?i)^(\d+(?:\.\d+)?|\.\d+)([km])?$`).FindStringSubmatch(text)
	if match == nil {
		return 0, fmt.Errorf("invalid nonnegative quantity: %s", raw)
	}
	number, _ := new(big.Rat).SetString(match[1])
	switch strings.ToLower(match[2]) {
	case "k":
		number.Mul(number, big.NewRat(1000, 1))
	case "m":
		number.Mul(number, big.NewRat(1000000, 1))
	}
	if !number.IsInt() || !number.Num().IsInt64() || number.Num().Int64() > 1<<53-1 {
		return 0, fmt.Errorf("quantity must be a safe integer")
	}
	return int(number.Num().Int64()), nil
}
func parseOptionalList(raw string) (defs.OptionalStringList, error) {
	result := defs.OptionalStringList{}
	if strings.TrimSpace(raw) == "" {
		return result, nil
	}
	for _, part := range strings.Split(raw, ",") {
		value := strings.TrimSpace(part)
		if value == "" || slices.Contains(result, value) {
			return nil, fmt.Errorf("list contains an empty or duplicate value")
		}
		result = append(result, value)
	}
	return result, nil
}

// loadCatalogProviders 查询辅助目录，失败不影响手填草稿；失败后由「重试」或重新进入页面再查询。
func (d *Desktop) loadCatalogProviders() {
	client := d.client
	server, foreground, ctx := d.serverConnection, d.foregroundRequest, cmp.Or(d.foregroundCtx, d.ctx)
	if client == nil {
		return
	}
	d.catalogRequested = true
	d.tasks.Go(func() {
		providers, err := client.ListCatalogProviders(ctx)
		d.window.Update(func() {
			defer d.settingsChanged.Notify()
			if !d.isForegroundServerRequest(server, foreground) {
				return
			}
			d.catalogError = err
			if err != nil {
				return
			}
			d.catalogProviders = providers
		})
	})
}

// loadCatalogModels 查询选中目录的模型定义。
func (d *Desktop) loadCatalogModels(id string) {
	client, draft := d.client, d.providerDraft
	server, foreground, ctx := d.serverConnection, d.foregroundRequest, cmp.Or(d.foregroundCtx, d.ctx)
	if client == nil {
		return
	}
	d.tasks.Go(func() {
		models, err := client.ListCatalogModels(ctx, id)
		d.window.Update(func() {
			defer d.settingsChanged.Notify()
			if !d.isForegroundServerRequest(server, foreground) || d.providerDraft != draft {
				return
			}
			if err != nil {
				d.showFailure(err)
				return
			}
			d.catalogModels = models
		})
	})
}

// fetchProviderModels 使用服务草稿连接上游，不要求先保存模型设置。
func (d *Desktop) fetchProviderModels() {
	if d.client == nil || d.clientStopped {
		return
	}
	draft := d.providerDraft
	provider := defs.ProviderConfig{ID: draft.ID, Protocol: draft.Protocol, BaseURL: draft.BaseURL, APIKey: draft.APIKey, Endpoints: maps.Clone(draft.Endpoints), Headers: keyValueMap(draft.Headers)}
	client := d.client
	server, foreground, ctx := d.serverConnection, d.foregroundRequest, cmp.Or(d.foregroundCtx, d.ctx)
	d.modelsFetching = true
	d.providerFetchError = nil
	d.settingsChanged.Notify()
	d.tasks.Go(func() {
		models, err := client.FetchProviderModels(ctx, provider)
		d.window.Update(func() {
			defer d.settingsChanged.Notify()
			if !d.isForegroundServerRequest(server, foreground) {
				return
			}
			d.modelsFetching = false
			if d.providerDraft != draft {
				return
			}
			if err != nil {
				d.providerFetchError = err
				return
			}
			d.fetchedModels = models
		})
	})
}
