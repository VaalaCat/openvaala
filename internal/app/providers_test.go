package app

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
)

type providerSaveForbidden struct{ runtimeclient.Client }

func TestProviderDraftKeepsHarnessToolProfile(t *testing.T) {
	for _, tt := range []struct{ name, provider, model string }{
		{"provider_and_override", "codex", "default"},
		{"provider_inherited", "default", ""},
		{"model_only", "", "codex"},
		{"unset", "", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			draft := providerToDraft(defs.ProviderConfig{
				ID: "provider", HarnessToolProfile: tt.provider,
				Models: map[string]*defs.ProviderModelConfig{"model": {HarnessToolProfile: tt.model}},
			})
			draft.Models[0].Alias = "renamed"
			got, err := draftToProvider(draft, defs.ModelDefaults{})
			if err != nil || got.HarnessToolProfile != tt.provider || got.Models["renamed"].HarnessToolProfile != tt.model {
				t.Fatalf("profile round trip = %+v, %v", got, err)
			}
		})
	}
}

func (providerSaveForbidden) SetProvider(context.Context, defs.ProviderConfig, defs.ModelRef) (runtime.SetDefinitionsResult, error) {
	panic("duplicate or renamed provider must not be submitted")
}

// TestProviderIdentityEditing 检查原生编辑器拒绝重名创建，并将既有服务 ID 设为只读。
func TestProviderIdentityEditing(t *testing.T) {
	// 1. 从实际表单控件输入，不以字段存在替代保存行为。
	for _, edit := range []bool{false, true} {
		name := "duplicate create"
		if edit {
			name = "read only edit"
		}
		t.Run(name, func(t *testing.T) {
			d := testDesktop()
			d.client = providerSaveForbidden{}
			d.catalogRequested = true
			d.page = "providers"
			d.providers = []defs.ProviderConfig{{ID: "existing"}}
			d.providerDraft = providerToDraft(defs.ProviderConfig{ID: "existing", Protocol: "openai_chat"})
			d.providerBaseline = providerToDraft(defs.ProviderConfig{Protocol: "openai_chat"})
			if edit {
				d.providerDraft.EditingID = "existing"
				d.providerBaseline = cloneProviderDraft(d.providerDraft)
			}
			ui.TakeTurn(t)
			tester := ui.NewTester(d.view, 1280, 820)
			tester.Frame()
			if edit {
				if _, found := tester.AccessByRole(ui.RoleTextField, d.t("provider.id")); found {
					t.Fatal("existing ID is editable")
				}
			} else {
				if err := tester.Click(d.t("save")); err != nil {
					t.Fatal(err)
				}
				if !tester.HasText("模型服务 ID 已存在") {
					t.Fatalf("duplicate not rejected: %q", tester.Texts())
				}
			}
		})
	}
}

// TestProviderDraftValues 检查继承、显式 false、空列表与数量原文。
func TestProviderDraftValues(t *testing.T) {
	// 1. 使用具体表单转换验证保存后的公开配置值。
	for _, tt := range []struct {
		name, thinking, quantity string
		inherit                  bool
		wantErr                  bool
	}{{"inherit", "inherit", "256K", true, false}, {"explicit empty", "false", "1.5M", false, false}, {"invalid raw", "true", "oops", false, true}} {
		t.Run(tt.name, func(t *testing.T) {
			draft := providerToDraft(defs.ProviderConfig{ID: "provider", Models: map[string]*defs.ProviderModelConfig{"model": {}}})
			model := draft.Models[0]
			model.Thinking = tt.thinking
			model.ContextWindow = tt.quantity
			model.InheritReasoning = tt.inherit
			model.InheritInputs = tt.inherit
			model.InheritMerge = tt.inherit
			provider, err := draftToProvider(draft, defs.ModelDefaults{})
			if (err != nil) != tt.wantErr {
				t.Fatalf("error=%v", err)
			}
			if model.ContextWindow != tt.quantity {
				t.Fatal("raw input changed")
			}
			if err != nil {
				return
			}
			saved := provider.Models["model"]
			if tt.inherit {
				if saved.Thinking != nil || saved.ReasoningEfforts != nil {
					t.Fatal("inheritance lost")
				}
			} else {
				if saved.Thinking == nil || *saved.Thinking || saved.ReasoningEfforts == nil || len(saved.ReasoningEfforts) != 0 {
					t.Fatalf("explicit empty/false lost: %+v", saved)
				}
			}
		})
	}
}

// TestProviderModelDescription 检查模型描述在设置表单中的编辑和保存。
func TestProviderModelDescription(t *testing.T) {
	// 1. 从已保存配置生成实际控件，编辑后写回完整模型配置。
	for _, tt := range []struct {
		name, before, after string
		edit                bool
	}{
		{
			name: "empty",
		},
		{
			name:   "preserve",
			before: "Fast extraction",
			after:  "Fast extraction",
		},
		{
			name:  "add",
			after: "Careful code review",
			edit:  true,
		},
		{
			name:   "clear",
			before: "Fast extraction",
			edit:   true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.navigate("providers")
			d.providerDraft = providerToDraft(defs.ProviderConfig{
				ID: "provider",
				Models: map[string]*defs.ProviderModelConfig{
					"model": {Description: tt.before},
				},
			})
			d.providerBaseline = cloneProviderDraft(d.providerDraft)
			model := d.providerDraft.Models[0]
			ui.TakeTurn(t)
			tester := ui.NewTester(d.view, 1280, 2400)
			tester.Frame()
			if err := tester.Click("model"); err != nil {
				t.Fatal(err)
			}
			if tt.edit {
				input, found := tester.AccessByRole(ui.RoleTextField, d.t("model.description"))
				if !found {
					t.Fatal("model description row missing")
				}
				// 设置标题在左，输入框在同一行右侧。
				tester.ClickAt(input.Bounds.Center())
				tester.Key(ui.Cmd, ui.KeyA)
				tester.Key(0, ui.KeyBackspace)
				tester.Type(tt.after)
			}
			model.DisplayName = "Renamed"
			provider, err := draftToProvider(d.providerDraft, defs.ModelDefaults{})
			if err != nil {
				t.Fatal(err)
			}
			if got := provider.Models["model"].Description; got != tt.after {
				t.Fatalf("description = %q, want %q", got, tt.after)
			}
		})
	}
}

// TestProviderDraftHeaders 检查请求头行与配置的互相转换：行按名称排序，保存时名称去空白、空名称的行忽略、空值照常保留。
func TestProviderDraftHeaders(t *testing.T) {
	// 1. 从配置生成草稿，追加编辑行后写回，比较保存的 headers。
	for _, tt := range []struct {
		name    string
		headers map[string]string
		added   []*keyValueDraft
		want    map[string]string
	}{
		{"round_trip", map[string]string{"X-Title": "MyTool", "Session-Id": ""}, nil, map[string]string{"X-Title": "MyTool", "Session-Id": ""}},
		{"skip_empty_name_trim_name", nil, []*keyValueDraft{{Name: "  ", Value: "x"}, {Name: " X-Team ", Value: "infra"}}, map[string]string{"X-Team": "infra"}},
		{"only_blank_rows_omit_headers", nil, []*keyValueDraft{{}}, nil},
		{"no_headers", nil, nil, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			draft := providerToDraft(defs.ProviderConfig{ID: "provider", Headers: tt.headers, Models: map[string]*defs.ProviderModelConfig{"model": {}}})
			names := make([]string, len(draft.Headers))
			for index, header := range draft.Headers {
				names[index] = header.Name
			}
			if !slices.IsSorted(names) || len(names) != len(tt.headers) {
				t.Fatalf("header rows = %v, want sorted names of %v", names, tt.headers)
			}
			// 2. 刚载入的草稿与基线逐字段相等，基线是独立的副本。
			baseline := cloneProviderDraft(draft)
			if !reflect.DeepEqual(draft, baseline) {
				t.Fatalf("loaded draft differs from baseline: %+v vs %+v", draft.Headers, baseline.Headers)
			}
			if len(baseline.Headers) > 0 {
				baseline.Headers[0].Value = "changed"
				if draft.Headers[0].Value == "changed" {
					t.Fatal("baseline shares header rows with the draft")
				}
			}
			// 3. 追加编辑行后写回配置。
			draft.Headers = append(draft.Headers, tt.added...)
			provider, err := draftToProvider(draft, defs.ModelDefaults{})
			if err != nil {
				t.Fatal(err)
			}
			if !maps.Equal(provider.Headers, tt.want) || (provider.Headers == nil) != (tt.want == nil) {
				t.Fatalf("headers = %#v, want %#v", provider.Headers, tt.want)
			}
		})
	}
}

// TestProviderHeadersForm 检查服务表单的请求头小节：已有行显示，添加和删除作用在草稿上，名称输入写回对应行。
func TestProviderHeadersForm(t *testing.T) {
	// 1. 每个用例从一条已保存的请求头开始，点击实际控件。
	for _, tt := range []struct {
		name   string
		action func(t *testing.T, tester *ui.Tester)
		want   []keyValueDraft
	}{
		{"add", func(t *testing.T, tester *ui.Tester) {
			add, found := tester.AccessByRole(ui.RoleButton, "添加请求头")
			if !found {
				t.Fatalf("missing add-header button in %q", tester.Texts())
			}
			tester.ClickAt(add.Bounds.Center())
		}, []keyValueDraft{{"X-Title", "MyTool"}, {}}},
		{"remove", func(t *testing.T, tester *ui.Tester) {
			if err := tester.Click("删除请求头"); err != nil {
				t.Fatal(err)
			}
		}, nil},
		{"edit_name", func(t *testing.T, tester *ui.Tester) {
			if err := tester.Click("名称"); err != nil {
				t.Fatal(err)
			}
			tester.Key(ui.Cmd, ui.KeyA)
			tester.Type("X-Team")
		}, []keyValueDraft{{"X-Team", "MyTool"}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.navigate("providers")
			d.providerDraft = providerToDraft(defs.ProviderConfig{ID: "sample", Protocol: "openai_chat", Headers: map[string]string{"X-Title": "MyTool"}})
			d.providerBaseline = cloneProviderDraft(d.providerDraft)
			ui.TakeTurn(t)
			tester := ui.NewTester(d.view, 1280, 1600)
			tester.SetLocale("zh-Hans")
			tester.Frame()
			if err := tester.Click("请求头"); err != nil {
				t.Fatal(err)
			}
			for _, text := range []string{"请求头", "添加请求头", "值可写 ${OPENVAALA_SESSION_ID} 等变量；值留空表示不发全局同名的 header。"} {
				if !tester.HasText(text) {
					t.Fatalf("missing %q in %q", text, tester.Texts())
				}
			}
			tt.action(t, tester)
			var got []keyValueDraft
			for _, header := range d.providerDraft.Headers {
				got = append(got, *header)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("header rows = %+v, want %+v", got, tt.want)
			}
			if !d.isProviderDirty() {
				t.Fatal("editing header rows did not mark the provider dirty")
			}
		})
	}
}

// providerFetchRecorder 记录拉取上游模型时收到的 Provider。
type providerFetchRecorder struct {
	runtimeclient.Client
	provider defs.ProviderConfig
}

func (r *providerFetchRecorder) FetchProviderModels(_ context.Context, provider defs.ProviderConfig) (map[string]*defs.ProviderModelConfig, error) {
	r.provider = provider
	return nil, nil
}

// TestProviderFetchModelsHeaders 检查拉取上游模型用正在编辑的请求头，未保存的修改也生效。
func TestProviderFetchModelsHeaders(t *testing.T) {
	for _, tt := range []struct {
		name    string
		headers []*keyValueDraft
		want    map[string]string
	}{
		{"edited_rows", []*keyValueDraft{{Name: " X-Title ", Value: "MyTool"}, {Name: "Session-Id"}, {Name: " ", Value: "dropped"}}, map[string]string{"X-Title": "MyTool", "Session-Id": ""}},
		{"no_rows", nil, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			recorder := &providerFetchRecorder{}
			d.window = &testUpdateWindow{updates: make(chan func(), 1)}
			d.client = recorder
			d.providerDraft = providerToDraft(defs.ProviderConfig{ID: "provider", Protocol: "openai_chat", BaseURL: "https://upstream.example/v1"})
			d.providerDraft.Headers = tt.headers
			d.fetchProviderModels()
			d.tasks.Wait()
			if !maps.Equal(recorder.provider.Headers, tt.want) || (recorder.provider.Headers == nil) != (tt.want == nil) {
				t.Fatalf("fetched headers = %#v, want %#v", recorder.provider.Headers, tt.want)
			}
			if recorder.provider.BaseURL != "https://upstream.example/v1" {
				t.Fatalf("fetched provider = %+v", recorder.provider)
			}
		})
	}
}

// TestNumberUnit 检查十进制单位和非法数量。
func TestNumberUnit(t *testing.T) {
	for _, tt := range []struct {
		raw   string
		want  int
		error bool
	}{{"", 0, false}, {"256K", 256000, false}, {"1.5M", 1500000, false}, {"0", 0, false}, {"-1", 0, true}, {"1.5", 0, true}, {"abc", 0, true}} {
		t.Run(tt.raw, func(t *testing.T) {
			got, err := parseNumberUnit(tt.raw)
			if got != tt.want || (err != nil) != tt.error {
				t.Fatalf("got=%d err=%v", got, err)
			}
		})
	}
}

// TestProviderDefaultReference 检查默认模型随稳定行别名变化并支持替代选择。
func TestProviderDefaultReference(t *testing.T) {
	// 1. 本次 Provider 与默认引用一次提交，删除默认模型不能静默改为零值。
	for _, tt := range []struct {
		name, selected, want string
		remove               bool
		wantErr              bool
	}{{"rename", "main", "renamed", false, false}, {"removed", "main", "", true, true}, {"replacement", "replacement", "replacement", true, false}} {
		t.Run(tt.name, func(t *testing.T) {
			draft := providerToDraft(defs.ProviderConfig{ID: "provider", Models: map[string]*defs.ProviderModelConfig{"main": {}}})
			draft.Models[0].Alias = "renamed"
			if tt.remove {
				draft.Models = nil
			}
			addManualModels(draft, "replacement")
			draft.DefaultModelKey = tt.selected
			provider, err := draftToProvider(draft, defs.ModelDefaults{})
			if err != nil {
				t.Fatal(err)
			}
			ref, err := getProviderDefaultModel(draft, nil, defs.ModelRef{ProviderID: "provider", ModelID: "main"})
			if (err != nil) != tt.wantErr {
				t.Fatalf("error=%v", err)
			}
			if err == nil {
				if ref.ModelID != tt.want || provider.Models[ref.ModelID] == nil {
					t.Fatalf("reference=%+v provider=%+v", ref, provider)
				}
			}
		})
	}
}

// TestProviderModelReselection 检查移除后重选目录模型仍保留未保存的完整原文。
func TestProviderModelReselection(t *testing.T) {
	// 1. 使用目录复选框移除和恢复，不把手填值替换为目录默认值。
	for _, raw := range []string{"1.5M", "invalid raw"} {
		t.Run(raw, func(t *testing.T) {
			d := testDesktop()
			d.providerDraft = providerToDraft(defs.ProviderConfig{ID: "provider", Models: map[string]*defs.ProviderModelConfig{"upstream-model": {}}})
			d.providerBaseline = cloneProviderDraft(d.providerDraft)
			d.providerDraft.Models[0].ContextWindow = raw
			d.providerDraft.Models[0].Thinking = "false"
			d.selectedCatalog = "catalog"
			d.providerSubpage = "add"
			d.catalogModels = map[string]*defs.ProviderModelConfig{"upstream-model": {ContextWindow: 1024}}
			ui.TakeTurn(t)
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.ScrollView().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.providersView() })
			}, 900, 1200)
			if err := tester.Click("upstream-model"); err != nil {
				t.Fatal(err)
			}
			if len(d.providerDraft.Models) != 0 {
				t.Fatal("model not removed")
			}
			if err := tester.Click("upstream-model"); err != nil {
				t.Fatal(err)
			}
			if len(d.providerDraft.Models) != 1 || d.providerDraft.Models[0].ContextWindow != raw || d.providerDraft.Models[0].Thinking != "false" {
				t.Fatalf("model draft lost: %+v", d.providerDraft.Models)
			}
		})
	}
}

// TestProviderUnsavedNavigation 检查切换服务的放弃确认及取消后原文保留。
func TestProviderUnsavedNavigation(t *testing.T) {
	// 1. 实际点击列表目标与确认按钮，不在原表单上覆盖草稿。
	for _, confirm := range []bool{false, true} {
		name := "cancel"
		if confirm {
			name = "discard"
		}
		t.Run(name, func(t *testing.T) {
			d := testDesktop()
			d.page = "providers"
			d.providers = []defs.ProviderConfig{{ID: "first"}, {ID: "second"}}

			ui.TakeTurn(t)
			tester := ui.NewTester(d.view, 1280, 820)
			tester.SetLocale("zh-Hans")
			tester.Frame()
			if err := tester.Click("first"); err != nil {
				t.Fatal(err)
			}
			d.providerDraft.BaseURL = "invalid raw url"
			d.settingsDraftChanged.Notify()
			tester.Key(0, ui.KeyBack)
			if !tester.HasText("放弃未保存设置？") {
				t.Fatal("no unsaved confirmation")
			}
			label := "取消"
			if confirm {
				label = "放弃"
			}
			if err := tester.Click(label); err != nil {
				t.Fatal(err)
			}
			if confirm {
				if d.providerDraft != nil || !tester.HasText("second") {
					t.Fatal("did not navigate")
				}
			} else if d.providerDraft.ID != "first" || d.providerDraft.BaseURL != "invalid raw url" {
				t.Fatal("cancel lost original draft")
			}
		})
	}
}

// TestProvidersPage 检查空配置的提示和已有服务的列表信息。
func TestProvidersPage(t *testing.T) {
	catalog := []defs.CatalogProvider{{ID: "compat", Name: "Compat Gateway", Protocol: "openai_chat", BaseURL: "https://compat.example/v1"}}
	for _, tt := range []struct {
		name    string
		prepare func(d *Desktop)
		want    []string
		missing []string
	}{
		{"empty list", func(d *Desktop) {}, []string{"新增"}, []string{"Compat Gateway"}},
		{"list rows", func(d *Desktop) {
			d.providers = []defs.ProviderConfig{{ID: "local", Protocol: "claude", BaseURL: "http://local/v1", Models: map[string]*defs.ProviderModelConfig{"a": {}, "b": {}}}}
			d.defaultModel = defs.ModelRef{ProviderID: "local", ModelID: "a"}
		}, []string{"local", "默认", "2 个模型", "默认模型"}, []string{"Compat Gateway"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.page = "providers"
			d.catalogProviders, d.catalogRequested = catalog, true
			tt.prepare(d)
			ui.TakeTurn(t)
			tester := ui.NewTester(d.view, 1280, 820)
			tester.SetLocale("zh-Hans")
			tester.Frame()
			for _, text := range tt.want {
				if !tester.HasText(text) {
					t.Fatalf("missing %q in %q", text, tester.Texts())
				}
			}
			for _, text := range tt.missing {
				if tester.HasText(text) {
					t.Fatalf("unexpected %q in %q", text, tester.Texts())
				}
			}
		})
	}
}

// TestProviderPresetForm 检查新增表单首屏和选择预设后的连接字段。
func TestProviderPresetForm(t *testing.T) {
	for _, tt := range []struct {
		name     string
		existing int
		preset   defs.CatalogProvider
	}{
		{name: "empty configuration", preset: defs.CatalogProvider{ID: "compat", Name: "Compat Gateway", Protocol: "openai_responses", BaseURL: "https://compat.example/v1"}},
		{name: "many existing providers", existing: 12, preset: defs.CatalogProvider{ID: "claude-preset", Name: "Claude Preset", Protocol: "claude", BaseURL: "https://claude.example"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.page = "providers"
			d.catalogProviders, d.catalogRequested = []defs.CatalogProvider{tt.preset}, true
			for i := range tt.existing {
				d.providers = append(d.providers, defs.ProviderConfig{ID: fmt.Sprintf("existing-%d", i), Protocol: "openai_chat"})
			}
			ui.TakeTurn(t)
			tester := ui.NewTester(d.view, 1280, 800)
			tester.SetLocale("zh-Hans")
			tester.Frame()
			if err := tester.Click("新增"); err != nil {
				t.Fatal(err)
			}
			for _, label := range []string{"ID", "服务地址", "API 密钥", "从目录填充"} {
				if bounds, found := tester.Find(label); !found || bounds.W <= 0 || bounds.H <= 0 || bounds.Y+bounds.H > 772 {
					t.Fatalf("%q is not on the first screen: %+v", label, bounds)
				}
			}
			if tester.HasText(tt.preset.Name) {
				t.Fatalf("preset %q is visible before opening the select", tt.preset.Name)
			}
			for _, label := range []string{"选择服务", tt.preset.Name} {
				if err := tester.Click(label); err != nil {
					t.Fatal(err)
				}
			}
			draft := d.providerDraft
			if draft.ID != tt.preset.ID || draft.Protocol != tt.preset.Protocol || draft.BaseURL != tt.preset.BaseURL {
				t.Fatalf("preset fields = %q, %q, %q, want %+v", draft.ID, draft.Protocol, draft.BaseURL, tt.preset)
			}
		})
	}
}

// TestProviderFormSwitches 检查继承默认值及切换到自定义后的编辑项。
func TestProviderFormSwitches(t *testing.T) {
	d := testDesktop()
	d.page = "providers"
	d.providers = []defs.ProviderConfig{{ID: "sample", Protocol: "openai_chat", Models: map[string]*defs.ProviderModelConfig{"example": {}}}}
	ui.TakeTurn(t)
	tester := ui.NewTester(d.view, 1280, 1600)
	for _, label := range []string{"sample", "example"} {
		if err := tester.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	if tester.HasExactText(d.t("model.reasoning.efforts")) {
		t.Fatal("custom efforts shown while inheriting")
	}
	selectBox, ok := tester.AccessByRole(ui.RolePopUpButton, d.t("model.reasoning.list"))
	if !ok {
		t.Fatalf("missing inheritance select: %v", tester.Texts())
	}
	tester.ClickAt(selectBox.Bounds.Center())
	if err := tester.Click(d.t("settings.custom")); err != nil {
		t.Fatal(err)
	}
	if !tester.HasExactText(d.t("model.reasoning.efforts")) {
		t.Fatal("missing custom efforts input")
	}
	tester.Key(0, ui.KeyBack)
	if d.confirmOpen || d.providerDraft == nil {
		t.Fatal("return from subpage did not keep draft")
	}
	tester.Key(0, ui.KeyBack)
	if !d.confirmOpen {
		t.Fatal("leaving dirty editor did not ask for confirmation")
	}
}

type defaultModelResultClient struct {
	settingsEditorTestClient
	err error
}

func (c *defaultModelResultClient) SetDefaultModel(context.Context, defs.ModelRef) (runtime.SetDefinitionsResult, error) {
	return runtime.SetDefinitionsResult{}, c.err
}

// TestDefaultModelSavedAfterSwitch 检查换服或重新选中同一档案后的旧保存结果不会改变模型或通知。
func TestDefaultModelSavedAfterSwitch(t *testing.T) {
	for _, tc := range []struct {
		name      string
		switches  []string
		err       error
		wantSaved bool
	}{
		{"still on server", nil, nil, true},
		{"another server", []string{"b"}, nil, false},
		{"same server in new selection", []string{"b", localServerID}, nil, false},
		{"error from old server", []string{"b"}, errors.New("old model error"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.preferences.RemoteServers = []remoteServer{{ID: "b", URL: "ws://127.0.0.1:8/api/v1/openvaala"}}
			w := &testUpdateWindow{updates: make(chan func(), 8)}
			d.window = w
			client := &defaultModelResultClient{err: tc.err}
			d.client = client
			saved := defs.ModelRef{ProviderID: "origin", ModelID: "saved"}
			d.setDefaultModel(saved.String())
			d.tasks.Wait()
			for _, id := range tc.switches {
				d.forceSwitchServer(id)
			}
			model := defs.ModelRef{ProviderID: "other", ModelID: "selected"}
			d.defaultModel = model
			notices := len(d.pendingToasts)
			w.dispatch()
			if tc.wantSaved {
				model = saved
				notices++
			}
			if d.defaultModel != model || len(d.pendingToasts) != notices {
				t.Fatalf("model=%v notifications=%d", d.defaultModel, len(d.pendingToasts))
			}
		})
	}
}

func TestProviderDraftKeepsReasoningRejectionKeywords(t *testing.T) {
	for _, tt := range []struct {
		name            string
		provider, model []string
	}{
		{"provider only", []string{"-4003"}, nil}, {"provider and model", []string{"-4003"}, []string{"cannot decode reasoning"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			draft := cloneProviderDraft(providerToDraft(defs.ProviderConfig{ID: "provider", ClearReasoningOnErrors: tt.provider, Models: map[string]*defs.ProviderModelConfig{"original": {ClearReasoningOnErrors: tt.model}}}))
			draft.Models[0].Alias = "renamed"
			provider, err := draftToProvider(draft, defs.ModelDefaults{})
			if err != nil || !slices.Equal(provider.ClearReasoningOnErrors, tt.provider) || !slices.Equal(provider.Models["renamed"].ClearReasoningOnErrors, tt.model) {
				t.Fatalf("provider round-trip = %+v, %v", provider, err)
			}
		})
	}
}

func TestProviderReviewRoundTrip(t *testing.T) {
	for _, context := range []string{"all_turns", "current_turn"} {
		t.Run(context, func(t *testing.T) {
			draft := providerToDraft(defs.ProviderConfig{ID: "p", Models: map[string]*defs.ProviderModelConfig{"m": {ReasoningContext: context}}})
			draft.Models[0].DisplayName = "Edited"
			got, err := draftToProvider(draft, defs.ModelDefaults{})
			if err != nil || got.Models["m"].ReasoningContext != context {
				t.Fatalf("hidden reasoning context lost: %+v %v", got.Models["m"], err)
			}
		})
	}
}
func TestProviderSearchSurvivesRefresh(t *testing.T) {
	ui.TakeTurn(t)
	d := testDesktop()
	d.page = "providers"
	d.providerDraft = providerToDraft(defs.ProviderConfig{ID: "p"})
	d.providerSubpage = "add"
	d.fetchedModels = map[string]*defs.ProviderModelConfig{"apple": {}, "banana": {}}
	tt := ui.NewTester(d.view, 1280, 950)
	defer tt.Close()
	field, ok := tt.AccessByRole(ui.RoleTextField, d.t("search.model"))
	if !ok {
		t.Fatal(tt.Texts())
	}
	tt.ClickAt(field.Bounds.Center())
	tt.Type("banana")
	d.settingsChanged.Notify()
	tt.Frame()
	field, _ = tt.AccessByRole(ui.RoleTextField, d.t("search.model"))
	if field.Value != "banana" {
		t.Fatalf("lost search: %q", field.Value)
	}
}
func TestProviderUnchangedDefaultIsNotWritten(t *testing.T) {
	d := testDesktop()
	d.page = "providers"
	client := &settingsEditorTestClient{model: defs.ModelRef{ProviderID: "another", ModelID: "new"}}
	d.client = client
	d.serverConnection.client = client
	w := &testUpdateWindow{updates: make(chan func(), 16)}
	d.window = w
	d.defaultModel = defs.ModelRef{ProviderID: "p", ModelID: "old"}
	d.openProvider(defs.ProviderConfig{ID: "p", Models: map[string]*defs.ProviderModelConfig{"old": {}}}, "p", "")
	d.defaultModel = client.model
	d.providerDraft.BaseURL = "https://example.test"
	d.saveProvider()
	d.tasks.Wait()
	if client.model.ProviderID != "another" {
		t.Fatalf("overwrote another provider's default: %+v", client.model)
	}
}

// delayedDefaultModelClient 保留首个保存请求，直到测试释放回执。
type delayedDefaultModelClient struct {
	settingsEditorTestClient
	first, second, release chan struct{}
	mu                     sync.Mutex
	saved                  defs.ModelRef
}

func (c *delayedDefaultModelClient) SetDefaultModel(_ context.Context, model defs.ModelRef) (runtime.SetDefinitionsResult, error) {
	if model.ModelID == "first" {
		close(c.first)
		<-c.release
	}
	c.mu.Lock()
	c.saved = model
	c.mu.Unlock()
	if model.ModelID == "second" {
		close(c.second)
	}
	return runtime.SetDefinitionsResult{}, nil
}

func TestDefaultModelLastSelectionWins(t *testing.T) {
	d := testDesktop()
	w := &testUpdateWindow{updates: make(chan func(), 8)}
	d.window = w
	c := &delayedDefaultModelClient{first: make(chan struct{}), second: make(chan struct{}), release: make(chan struct{})}
	d.client = c
	d.serverConnection.client = c
	d.setDefaultModel("p/first")
	<-c.first
	d.setDefaultModel("p/second")
	select {
	case <-c.second: // 旧实现先完成第二个请求，首个请求随后覆盖它。
	case <-time.After(25 * time.Millisecond):
	}
	close(c.release)
	for range 3 {
		d.tasks.Wait()
		w.dispatch()
	}
	if c.saved.ModelID != "second" || d.defaultModel.ModelID != "second" {
		t.Fatalf("last selection lost: server %s, app %s", c.saved, d.defaultModel)
	}
}
