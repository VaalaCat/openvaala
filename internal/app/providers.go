package app

import (
	"cmp"
	"fmt"
	"math/big"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/VaalaCat/mygo-kit"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
)

// loadProviders 读取完整配置及默认模型，保留有修改的编辑原文。
func (d *Desktop) loadProviders() {
	// 1. 外部变化不覆盖正在编辑的草稿。
	if d.client == nil || d.providerLoading {
		return
	}
	d.providerLoading = true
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
			d.defaultModel = defaultModel
			d.modelDefaults = defaults
			if d.providerDraft != nil {
				for _, provider := range providers {
					if provider.ID == d.providerDraft.ID {
						fresh := providerToDraft(provider)
						fresh.EditingID = provider.ID
						if defaultModel.ProviderID == provider.ID {
							fresh.DefaultModelKey = defaultModel.ModelID
						}
						if d.isProviderDirty() {
							if !reflect.DeepEqual(fresh, d.providerBaseline) {
								d.showToast(kit.ToastOpt{Title: d.t("configuration.changed.externally.your.draft.is.preserved"), Kind: kit.ToastInfo})
							}
						} else {
							d.providerDraft = fresh
							d.providerBaseline = cloneProviderDraft(fresh)
						}
					}
				}
			}
		})
	})
}

// providersView 绘制模型服务页：服务列表、服务目录、默认模型和编辑表单。
func (d *Desktop) providersView() {
	// 1. 新增表单置顶，目录只在新增时读取。
	creating := d.providerDraft != nil && d.providerDraft.EditingID == ""
	if d.providerError != nil {
		d.errorMessageView(d.providerError)
	}
	if creating {
		d.providerFormView()
	} else if len(d.providers) == 0 && d.providerError == nil && !d.providerLoading && d.providerDraft == nil {
		kit.FieldMessage(kit.MessageDescription, d.t("providers.empty"))
	}
	// 2. 服务列表：服务名、基础地址，行尾是默认标记、模型数量和协议徽标。
	editingID := ""
	if d.providerDraft != nil {
		editingID = d.providerDraft.EditingID
	}
	kit.SettingSection(d.t("settings.providers"), func() {
		for _, provider := range d.providers {
			row := kit.ListRow(kit.ListRowOpt{Setting: true, Title: provider.ID, Description: provider.BaseURL, Selected: provider.ID == editingID, Trailing: func() {
				if d.defaultModel.ProviderID == provider.ID {
					kit.Badge(d.t("default.badge"), kit.BadgeAccent)
				}
				kit.RowDescription(fmt.Sprintf(d.t("model.count"), len(provider.Models))).Style(s.SingleLine(true), s.Shrink(0))
				kit.Badge(getProtocolLabel(provider.Protocol), kit.BadgeNeutral)
			}}).Style(s.Width(s.Fill)).Label(provider.ID)
			row.OnClick(func() {
				d.openProvider(provider, provider.ID, "")
				d.settingsChanged.Notify()
			})
		}
	}, func() {
		if !creating {
			kit.ToolButton(kit.IconPlus, d.t("add.provider"), false).Style(s.AlignSelf(s.Start)).Disabled(d.providerSaving).OnClick(func() {
				d.openProvider(defs.ProviderConfig{Protocol: "openai_chat"}, "", "")
				d.settingsChanged.Notify()
			})
		}
	})
	// 3. 全局默认模型。
	defaults := []string{}
	for _, provider := range d.providers {
		for name := range provider.Models {
			defaults = append(defaults, provider.ID+"/"+name)
		}
	}
	slices.Sort(defaults)
	if len(defaults) > 0 {
		kit.SettingSection(d.t("default.model"), func() {
			kit.FormRow(kit.FormRowOpt{Kind: kit.FormKindValue, Title: d.t("global.default.model"), Description: "", Control: func() {
				defaultModel := d.defaultModel.String()
				d.settingSelectView("global-default", d.t("global.default.model"), &defaultModel, kit.SelectOpt{Options: selectOptions(defaults, defaults), Disabled: func() bool { d.connectionChanged.Get(); return d.client == nil || d.clientStopped || d.providerSaving }}).OnChange(func() {
					d.setDefaultModel(defaultModel)
				})
			}})
		})
	}
	if d.providerDraft != nil && !creating {
		d.providerFormView()
	}
}

// setDefaultModel 保存全局默认模型。
func (d *Desktop) setDefaultModel(model string) {
	ref, _ := defs.ParseModelRef(model)
	client := d.client
	server, foreground, ctx := d.serverConnection, d.foregroundRequest, cmp.Or(d.foregroundCtx, d.ctx)
	d.tasks.Go(func() {
		result, err := client.SetDefaultModel(ctx, ref)
		d.window.Update(func() {
			defer d.settingsChanged.Notify()
			d.handleDefaultModelSaved(server, foreground, ref, result, err)
		})
	})
}

// handleDefaultModelSaved 更新发起保存的前台模型和通知。
func (d *Desktop) handleDefaultModelSaved(server *serverConnection, foreground uint64, ref defs.ModelRef, result runtime.SetDefinitionsResult, err error) {
	// 1. 切服前的结果不再更新前台。
	if !d.isForegroundServerRequest(server, foreground) {
		return
	}
	if err != nil {
		d.showFailure(err)
		return
	}
	d.defaultModel = ref
	d.showSuccess(d.t("default.model.saved"), "")
	if len(result.PendingConversationIDs) > 0 {
		d.showToast(kit.ToastOpt{Title: fmt.Sprintf(d.t("pending.conversations.apply.when.idle"), len(result.PendingConversationIDs)), Description: joinConversationIDs(result.PendingConversationIDs), Kind: kit.ToastInfo})
	}
}

// providerFormView 绘制服务编辑表单：基本信息、自定义端点、请求头、模型；应用和撤销在页头。
func (d *Desktop) providerFormView() {
	// 1. 基本信息：已有服务的 ID 不可改，只读显示。
	draft := d.providerDraft
	title := d.t("add.provider")
	if draft.EditingID != "" {
		title = draft.EditingID
	}
	protocols := []string{"openai_chat", "openai_responses", "claude"}
	protocolLabels := make([]string, len(protocols))
	for index, protocol := range protocols {
		protocolLabels[index] = getProtocolLabel(protocol)
	}
	kit.SettingSection(title, func() {
		if draft.EditingID == "" {
			d.providerPresetView()
		}
		d.settingInputRow("provider-id", d.t("provider.id"), "", &draft.ID, settingInputOpt{ReadOnly: draft.EditingID != "", Error: draft.IDError})
		kit.FormRow(kit.FormRowOpt{Kind: kit.FormKindValue, Title: d.t("protocol"), Description: "", Control: func() {
			protocol := ui.NewSignal(draft.Protocol)
			control := kit.Select(protocol, kit.SelectOpt{
				Options: selectOptions(protocols, protocolLabels), Label: d.t("protocol"), Bordered: true,
			})

			control.OnChange(func() { draft.Protocol = protocol.Peek(); d.settingsDraftChanged.Notify() })
		}})
		d.settingInputRow("provider-base-url", d.t("provider.url"), "", &draft.BaseURL, settingInputOpt{Placeholder: "https://api.example.org/v1"})
		d.settingInputRow("provider-api-key", d.t("provider.key"), "", &draft.APIKey, settingInputOpt{Password: true, Placeholder: "sk-…"})
	})
	// 2. 自定义端点：每个协议一行。
	kit.SettingSection(d.t("provider.section.endpoints"), func() {
		for index, protocol := range protocols {
			value := draft.Endpoints[protocol]
			d.settingInputRow("provider-endpoint:"+protocol, fmt.Sprintf(d.t("endpoint.label"), protocolLabels[index]), "", &value, settingInputOpt{Placeholder: d.t("provider.endpoint.default")}).OnChange(func() {
				draft.Endpoints[protocol] = value
			})
		}
	})
	// 3. 请求头：一行一条，可添加和删除。
	d.keyValueSection(d.t("provider.section.headers"), &draft.Headers, keyValueSectionOpt{
		nameWidth: settingControlWidth, valueWidth: settingControlWidth, addLabel: d.t("add.header"),
		addTitle: d.t("add.header"), addHint: d.t("headers.hint"), removeLabel: d.t("remove.header"),
	})
	// 4. 模型：手填、拉取上游、目录模型和应用时的默认模型。
	d.providerModelsView(draft, protocols, protocolLabels)
	if d.providerBaseline != nil && d.providerBaseline.ID != "" {
		kit.DangerButton(d.t("delete.provider")).Style(s.AlignSelf(s.Start)).Disabled(func() bool { d.settingsDraftChanged.Get(); return d.isProviderDirty() }).OnClick(func() {
			d.confirm = confirmation{Kind: "delete-provider", ProviderID: d.providerBaseline.ID}
			d.confirmOpen = true
			d.dialogsChanged.Notify()
		})
	}
}

// providerPresetView 在新增表单中显示可搜索的服务预设。
func (d *Desktop) providerPresetView() {
	if !d.catalogRequested {
		d.loadCatalogProviders()
	}
	label := d.t("provider.preset")
	if d.catalogError != nil {
		kit.FormRow(kit.FormRowOpt{Kind: kit.FormKindValue, Title: label, Description: d.catalogError.Error(), Control: func() {
			kit.Button(d.t("retry")).OnClick(func() {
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
	kit.FormRow(kit.FormRowOpt{Kind: kit.FormKindValue, Title: label, Description: "", Control: func() {
		control := kit.Select(selected, kit.SelectOpt{
			Options: options, Label: label, Placeholder: d.t("provider.preset.placeholder"),
			Disabled: func() bool { return len(options) == 0 || d.providerSaving }, Searchable: true, Bordered: true,
		})

		control.OnChange(func() {
			for _, provider := range d.catalogProviders {
				if provider.ID == selected.Peek() {
					d.openProvider(defs.ProviderConfig{ID: provider.ID, Protocol: provider.Protocol, BaseURL: provider.BaseURL}, "", provider.ID)
					break
				}
			}
			d.settingsChanged.Notify()
		})
	}})
}

// providerModelsView 绘制表单的模型部分：添加入口、目录模型选择、默认模型，以及每个模型一个小节。
func (d *Desktop) providerModelsView(draft *providerDraft, protocols, protocolLabels []string) {
	kit.SettingSection(d.t("provider.section.models"), func() {
		kit.FormRow(kit.FormRowOpt{Kind: kit.FormKindText, Title: d.t("add.model"), Description: d.t("model.ids.separated.by.spaces"), Control: func() {
			d.settingsTextInput(&d.manualModel, kit.InputOpt{}).Label(d.t("upstream.model.id")).Style(s.Width(settingControlWidth))
			kit.Button(d.t("add.model")).OnClick(func() {
				addManualModels(draft, d.manualModel)
				d.manualModel = ""
				d.settingsChanged.Notify()
			})
		}})
		kit.FormRow(kit.FormRowOpt{Kind: kit.FormKindValue, Title: d.t("fetch.upstream.models"), Description: "", Control: func() {
			kit.Button(d.t("fetch.upstream.models")).Disabled(d.client == nil || d.clientStopped || d.modelsFetching).OnClick(func() {
				d.fetchProviderModels()
				d.settingsChanged.Notify()
			})
		}})
		if d.selectedCatalog != "" {
			kit.FormRow(kit.FormRowOpt{Kind: kit.FormKindValue, Title: d.t("catalog.models"), Description: "", Control: func() {
				kit.Button(d.t("catalog.models")).OnClick(func() {
					d.loadCatalogModels(d.selectedCatalog)
					d.settingsChanged.Notify()
				})
			}})
		}
		defaultKeys := []string{""}
		defaultLabels := []string{d.t("keep.global.default")}
		for _, model := range draft.Models {
			defaultKeys = append(defaultKeys, model.Key)
			defaultLabels = append(defaultLabels, model.Alias)
		}
		kit.FormRow(kit.FormRowOpt{Kind: kit.FormKindValue, Title: d.t("default.model.on.apply"), Description: "", Control: func() {
			d.settingSelectView("provider-default-model", d.t("default.model.on.apply"), &draft.DefaultModelKey, kit.SelectOpt{Options: selectOptions(defaultKeys, defaultLabels)})
		}})
	})
	if len(d.catalogModels) > 0 {
		d.catalogModelsView(draft)
	}
	// 每行模型使用稳定 Key，显式 false 和空列表不等同继承。
	for _, model := range draft.Models {
		kit.SettingSection(model.Alias, func() { d.providerModelRows(model, protocols, protocolLabels) }).Key(model.Key)
	}
}

// catalogModelsView 绘制可勾选的目录模型：搜索框加有最大高度的滚动列表。
func (d *Desktop) catalogModelsView(draft *providerDraft) {
	t := kit.GetTheme()
	kit.SettingSection(d.t("catalog.models"), func() {
		query := ui.NewSignal(d.providerModelSearch)
		kit.FormRow(kit.FormRowOpt{Kind: kit.FormKindText, Control: func() {
			kit.SearchField(query, kit.SearchFieldOpt{Placeholder: d.t("search.catalog")}).OnChange(func() { d.providerModelSearch = query.Peek(); d.settingsDraftChanged.Notify() })
		}})
		keys := []string{}
		for name := range d.catalogModels {
			keys = append(keys, name)
		}
		slices.Sort(keys)
		ui.ScrollView().Style(s.MaxHeight(280)).Children(func() {
			ui.Column().Style(s.Padding(t.Space(1), t.Space(3))).Children(func() {
				ui.DynamicOn(func() string { d.settingsDraftChanged.Get(); return d.providerModelSearch }, func(query string) {
					for _, name := range keys {
						if query != "" && !strings.Contains(strings.ToLower(name), strings.ToLower(query)) {
							continue
						}
						chosen := slices.ContainsFunc(draft.Models, func(model *providerModelDraft) bool { return model.Key == name })
						checked := ui.NewSignal(chosen)
						kit.Checkbox(checked, name).OnChange(func() { d.setCatalogModelChosen(draft, name, checked.Peek()); d.settingsChanged.Notify() })
					}
				})
			})
		})
	})
}

// setCatalogModelChosen 勾选时把目录模型加进草稿（优先恢复刚移除的同名模型），取消时移除并保留以便恢复。
func (d *Desktop) setCatalogModelChosen(draft *providerDraft, name string, chosen bool) {
	if chosen {
		model := draft.RemovedModels[name]
		if model == nil {
			model = modelToDraft(name, d.catalogModels[name])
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

// providerModelRows 绘制一个模型小节的所有设置行。
func (d *Desktop) providerModelRows(model *providerModelDraft, protocols, protocolLabels []string) {
	// 1. 别名改动且还没有上游 ID 时，把旧别名记作上游 ID。
	oldAlias := model.Alias
	var upstreamChanged ui.Signal[struct{}]
	d.settingInputRow("model-alias", d.t("alias"), "", &model.Alias, settingInputOpt{}).OnChange(func() {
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
	kit.FormRow(kit.FormRowOpt{Kind: kit.FormKindValue, Title: d.t("protocol"), Description: "", Control: func() {
		d.settingSelectView("model-protocol", d.t("protocol"), &model.Protocol, kit.SelectOpt{Options: selectOptions(append([]string{""}, protocols...), append([]string{d.t("inherit.provider.protocol")}, protocolLabels...))})
	}})
	d.settingInputRow("model-context", d.t("context.window.k.m"), "", &model.ContextWindow, settingInputOpt{})
	d.settingInputRow("model-output", d.t("max.output.k.m"), "", &model.MaxOutputTokens, settingInputOpt{})
	kit.FormRow(kit.FormRowOpt{Kind: kit.FormKindValue, Title: d.t("thinking"), Description: "", Control: func() {
		d.settingSelectView("thinking", d.t("thinking"), &model.Thinking, kit.SelectOpt{Options: selectOptions([]string{"inherit", "true", "false"}, []string{d.t("inherit.thinking"), d.t("thinking.enabled"), d.t("thinking.disabled")})})
	}})
	// 2. 继承开关：开启时使用全局设置，关闭后才出现对应的输入。
	kit.FormRow(kit.FormRowOpt{Kind: kit.FormKindValue, Title: d.t("inherit.reasoning.efforts"), Description: d.t("inherit.reasoning.efforts.hint"), Control: func() {
		enabled := ui.NewSignal(model.InheritReasoning)
		kit.Switch(enabled, "").OnChange(func() { model.InheritReasoning = enabled.Peek(); d.settingsChanged.Notify() }).Label(d.t("inherit.reasoning.efforts"))
	}})
	if !model.InheritReasoning {
		d.settingInputRow("model-efforts", d.t("reasoning.efforts.comma.separated.blank.none"), "", &model.ReasoningEfforts, settingInputOpt{})
	}
	d.settingInputRow("model-default-effort", d.t("default.reasoning.effort"), "", &model.DefaultReasoningEffort, settingInputOpt{})
	kit.FormRow(kit.FormRowOpt{Kind: kit.FormKindValue, Title: d.t("inherit.input.types"), Description: d.t("inherit.input.types.hint"), Control: func() {
		enabled := ui.NewSignal(model.InheritInputs)
		kit.Switch(enabled, "").OnChange(func() { model.InheritInputs = enabled.Peek(); d.settingsChanged.Notify() }).Label(d.t("inherit.input.types"))
	}})
	if !model.InheritInputs {
		d.settingInputRow("model-inputs", d.t("input.types.text.image.audio.video.pdf"), "", &model.Inputs, settingInputOpt{})
	}
	kit.FormRow(kit.FormRowOpt{Kind: kit.FormKindValue, Title: d.t("inherit.merged.message.roles"), Description: d.t("inherit.merged.message.roles.hint"), Control: func() {
		enabled := ui.NewSignal(model.InheritMerge)
		kit.Switch(enabled, "").OnChange(func() { model.InheritMerge = enabled.Peek(); d.settingsChanged.Notify() }).Label(d.t("inherit.merged.message.roles"))
	}})
	if !model.InheritMerge {
		d.settingInputRow("model-merge", d.t("merged.roles.blank.none"), "", &model.MergeRoles, settingInputOpt{})
	}
	// 3. 模型自己的校验错误在小节末尾，最后一行是移除。
	if model.Error != "" {
		t := kit.GetTheme()
		ui.Column().Style(s.Padding(t.Space(2), t.Space(3))).Children(func() { kit.FieldMessage(kit.MessageError, model.Error) })
	}
	kit.FormRow(kit.FormRowOpt{Kind: kit.FormKindValue, Title: d.t("remove.model"), Description: "", Control: func() {
		kit.Button(d.t("remove.model")).OnClick(func() { d.setCatalogModelChosen(d.providerDraft, model.Key, false); d.settingsChanged.Notify() })
	}})
}

// settingInputRow 绘制标题、输入框与校验消息。
func (d *Desktop) settingInputRow(key, title, description string, value *string, opt settingInputOpt) ui.Element {
	var input ui.Element
	draw := func() {
		input = d.settingsTextInput(value, kit.InputOpt{ReadOnly: opt.ReadOnly, Invalid: opt.Error != "", Placeholder: opt.Placeholder}).Password(opt.Password).OnSubmit(opt.OnSubmit).Label(title)
		if opt.AutoFocus {
			input.AutoFocus()
		}
		if opt.Error != "" {
			kit.FieldMessage(kit.MessageError, opt.Error)
		}
	}
	kit.FormRow(kit.FormRowOpt{Title: title, Description: description, Kind: kit.FormKindText, Control: draw}).Key(key)
	return input
}

// openProvider 切换模型服务编辑目标，有未保存原文时先确认放弃。
func (d *Desktop) openProvider(provider defs.ProviderConfig, editingID, catalogID string) {
	// 1. 保留完整待切换目标，取消确认不改当前编辑器。
	if d.isProviderDirty() {
		d.confirm = confirmation{Kind: "select-provider", Provider: provider, ProviderID: editingID, CatalogID: catalogID}
		d.confirmError = nil
		d.confirmOpen = true
		d.dialogsChanged.Notify()
		return
	}
	// 2. 建立本次字段草稿及默认模型的稳定行身份。
	if editingID != "" {
		d.providerBeforeAdd = nil
	} else if d.providerBaseline != nil && d.providerBaseline.EditingID != "" {
		d.providerBeforeAdd = d.providerBaseline
	} else if d.providerBaseline == nil {
		d.providerBeforeAdd = nil
	}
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
	if d.client == nil || d.clientStopped {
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
	defaultModel, err := getProviderDefaultModel(draft, d.defaultModel)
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
			d.providerBeforeAdd = nil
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
func getProviderDefaultModel(draft *providerDraft, existing defs.ModelRef) (defs.ModelRef, error) {
	// 1. 别名改变时使用该行的新别名，删除默认行要求选择替代模型。
	if draft.DefaultModelKey != "" {
		for _, model := range draft.Models {
			if model.Key == draft.DefaultModelKey {
				return defs.ModelRef{ProviderID: strings.TrimSpace(draft.ID), ModelID: strings.TrimSpace(model.Alias)}, nil
			}
		}
		return defs.ModelRef{}, fmt.Errorf("select a replacement default model")
	}
	if existing.ProviderID == draft.ID && !slices.ContainsFunc(draft.Models, func(model *providerModelDraft) bool { return strings.TrimSpace(model.Alias) == existing.ModelID }) {
		return defs.ModelRef{}, fmt.Errorf("select a replacement default model")
	}
	return defs.ModelRef{}, nil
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
		model := &defs.ProviderModelConfig{Protocol: draftModel.Protocol, UpstreamModel: strings.TrimSpace(draftModel.UpstreamModel), DisplayName: draftModel.DisplayName, ContextWindow: context, MaxOutputTokens: output, DefaultReasoningEffort: draftModel.DefaultReasoningEffort}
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
	provider := defs.ProviderConfig{ID: draft.ID, Protocol: draft.Protocol, BaseURL: draft.BaseURL, APIKey: draft.APIKey, Endpoints: draft.Endpoints, Headers: keyValueMap(draft.Headers)}
	client := d.client
	server, foreground, ctx := d.serverConnection, d.foregroundRequest, cmp.Or(d.foregroundCtx, d.ctx)
	d.modelsFetching = true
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
				d.showFailure(err)
				return
			}
			d.catalogModels = models
		})
	})
}
