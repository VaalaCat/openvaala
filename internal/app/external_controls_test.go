package app

import (
	"context"
	"strconv"
	"testing"
	"time"

	kit "github.com/VaalaCat/mygo-kit"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
)

type draftModelOptionsClient struct {
	runtimeclient.Client
	models runtime.ModelList
	probes int
}

func (c *draftModelOptionsClient) ListModels(context.Context, *runtime.ListModelsRequest) (runtime.ModelList, error) {
	return c.models, nil
}

func (c *draftModelOptionsClient) GetAgentOptions(context.Context, *runtime.AgentOptionsRequest) (defs.ExternalOptions, error) {
	c.probes++
	return defs.ExternalOptions{Thought: &defs.ExternalOptionGroup{Kind: "config", ID: "effort", CurrentValue: "low", Options: []defs.ExternalOptionChoice{{Value: "low", Label: "Low"}, {Value: "high", Label: "High"}}}}, nil
}

// TestExternalDraftEffort 验证新对话在本地选择外部推理档位，重开面板仍保留选择。
func TestExternalDraftEffort(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct{ label, value string }{{"High", "high"}, {"Low", "low"}} {
		t.Run(tc.value, func(t *testing.T) {
			// 1. 加载服务返回的默认档位。
			d := testDesktop()
			d.preferences.Language = "en"
			d.mobilePlatform = new(true)
			d.newAgent, d.newModel = "external", "external/a"
			d.agents = []runtime.AgentInfo{{Name: "external", Type: defs.AgentTypeACP}}
			ref := defs.ModelRef{ProviderID: "external", ModelID: "a"}
			client := &draftModelOptionsClient{models: runtime.ModelList{AgentDefaultModel: ref, Models: []*defs.ModelDefinition{{Ref: ref, DisplayName: "Atlas"}}}}
			win := &testUpdateWindow{updates: make(chan func(), 16)}
			d.window, d.client = win, client
			tab := d.getSelectedSessionTab()
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Justify(s.End)).Children(func() { d.composerView(tab) })
			}, 390, 844)
			defer tester.Close()
			drain := func() {
				for range 4 {
					d.tasks.Wait()
					win.dispatch()
					tester.Advance(time.Second)
				}
			}
			point := func(label string) ui.Point {
				t.Helper()
				rect, ok := tester.Find(label)
				if !ok || rect.H == 0 {
					t.Fatalf("missing %q: %v", label, tester.Texts())
				}
				return rect.Center()
			}
			tap := func(p ui.Point) { tester.FingerDown(p); tester.FingerUp(p); drain() }
			drain()
			if client.probes != 1 || !tester.HasText("low") {
				t.Fatalf("initial draft: probes=%d, %v", client.probes, tester.Texts())
			}
			// 2. 先选 High，再提交测试档位；关闭后检查胶囊，重开检查选中段。
			tap(point(d.t("model")))
			tap(point("High"))
			if tc.value != "high" {
				tap(point(tc.label))
			}
			tap(ui.Point{X: 40, Y: 130})
			if !tester.HasText(tc.value) || tester.HasText(d.t("filter.provider.model")) {
				t.Fatalf("want %q on the closed model pill: %v", tc.value, tester.Texts())
			}
			tap(point(d.t("model")))
			choice, ok := tester.AccessByRole(ui.RoleRadio, tc.label)
			if !ok || !choice.Checked || client.probes != 1 {
				t.Fatalf("want %q selected without probing: %+v, probes=%d", tc.label, choice, client.probes)
			}
		})
	}
}

// TestModelSheetTracksAgent 验证触摸换模型后，同一 Agent 可在原面板继续选档，跨 Agent 会关闭面板。
func TestModelSheetTracksAgent(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name, choice, nextModel, nextAgent string
		stayOpen                           bool
		filter                             string
	}{
		{"same agent, different provider", "Model B", "second/b", "default", true, ""},
		{"another native agent", "reviewer", "", "reviewer", false, ""},
		{"external agent", "External model", "external/c", "default", false, "  EXTERNAL/C "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 打开新对话并触摸模型胶囊，Model A 的档位已显示。
			d := testDesktop()
			d.mobilePlatform = new(true)
			d.preferences.Language = "en"
			d.agents = []runtime.AgentInfo{{Name: "default", Type: defs.AgentTypeNative}, {Name: "reviewer", Type: defs.AgentTypeNative}, {Name: "external", Type: defs.AgentTypeACP}}
			d.newModel, d.newEffort = "first/a", "low"
			tab := d.getSelectedSessionTab()
			tab.models.Models = []*defs.ModelDefinition{
				{Ref: defs.ModelRef{ProviderID: "first", ModelID: "a"}, DisplayName: "Model A", ReasoningEfforts: []string{"low", "minimal"}},
				{Ref: defs.ModelRef{ProviderID: "second", ModelID: "b"}, DisplayName: "Model B", ReasoningEfforts: []string{"medium", "high"}, DefaultReasoningEffort: "medium"},
				{Ref: defs.ModelRef{ProviderID: "external", ModelID: "c"}, DisplayName: "External model", Icon: "antigravity"},
			}
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Justify(s.End)).Children(func() { d.composerView(tab) })
			}, 390, 844)
			defer tester.Close()
			tester.Advance(time.Second)
			tap := func(label string) {
				t.Helper()
				rect, ok := tester.Find(label)
				if !ok || rect.H == 0 {
					t.Fatalf("missing %q: %v", label, tester.Texts())
				}
				tester.FingerDown(rect.Center())
				tester.FingerUp(rect.Center())
				tester.Advance(time.Second)
			}
			tap(d.t("model"))
			if !tester.HasExactText("minimal") {
				t.Fatalf("Model A's efforts not visible: %v", tester.Texts())
			}
			// 2. 选择新模型；同一 Agent 可继续直接触摸新档位。
			if tc.filter != "" {
				tap(d.t("filter.provider.model"))
				tester.Type(tc.filter)
				tester.Advance(time.Second)
				if tester.HasExactText("Model B") || !tester.HasExactText("external") {
					t.Fatalf("unexpected filtered groups: %v", tester.Texts())
				}
			}
			tap(tc.choice)
			if d.newModel != tc.nextModel || d.newAgent != tc.nextAgent {
				t.Fatalf("draft model, agent = %q, %q; want %q, %q", d.newModel, d.newAgent, tc.nextModel, tc.nextAgent)
			}
			if open := tester.HasText(d.t("filter.provider.model")); open != tc.stayOpen {
				t.Fatalf("model sheet open = %t, want %t: %v", open, tc.stayOpen, tester.Texts())
			}
			if !tc.stayOpen {
				return
			}
			if tester.HasExactText("minimal") || !tester.HasExactText("medium") || d.newEffort != "" {
				t.Fatalf("Model B's default effort not shown: effort=%q, %v", d.newEffort, tester.Texts())
			}
			tap("high")
			if d.newModel != "second/b" || d.newEffort != "high" {
				t.Fatalf("draft model, effort = %q, %q; want second/b, high", d.newModel, d.newEffort)
			}
		})
	}
}

// TestExternalModelPopupScroll 验证长列表在弹层内滚动，搜索输入不会随列表移走。
func TestExternalModelPopupScroll(t *testing.T) {
	ui.TakeTurn(t)
	for _, height := range []int{240, 420} {
		t.Run(strconv.Itoa(height), func(t *testing.T) {
			// 1. 将已选 agy/default 的切换按钮放在短窗口的输入区。
			d := testDesktop()
			d.preferences.Language = "en"
			agent := &runtime.AgentInfo{Name: "agy", Type: defs.AgentTypeACP, Icon: "antigravity"}
			value := ui.NewSignal("agy/default")
			lastLabel, lastValue := "Orchestrator (Carbon)", "agy/model-17"
			for i := range 18 {
				id, label := "model-"+strconv.Itoa(i), "Gemini "+strconv.Itoa(i)
				switch i {
				case 0:
					id, label = "default", "Default"
				case 17:
					label = lastLabel
				}
				d.getSelectedSessionTab().models.Models = append(d.getSelectedSessionTab().models.Models, &defs.ModelDefinition{Ref: defs.ModelRef{ProviderID: "agy", ModelID: id}, DisplayName: label, Icon: agent.Icon})
			}
			var theme kit.Theme
			tester := ui.NewTester(func() {
				d.applyAppearance()
				theme = kit.GetTheme()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Justify(s.End), s.Padding(8)).Children(func() { d.modelSelect(d.getSelectedSessionTab(), value, agent, true) })
			}, 480, float32(height))
			defer tester.Close()
			if err := tester.Click(d.t("model")); err != nil {
				t.Fatal(err)
			}
			tester.Advance(time.Second)
			search, _ := tester.Find(d.t("filter.provider.model"))
			firstOption, _ := tester.Find(d.t("agent.default"))
			if search.H == 0 || firstOption.H == 0 || firstOption.Y-(search.Y+search.H) != 4 {
				t.Fatalf("search = %+v, first option = %+v; want a 4pt gap", search, firstOption)
			}
			if last, _ := tester.Find(lastLabel); last.H != 0 && last.Y < float32(height) && last.Y+last.H > 0 {
				t.Fatalf("last option painted outside the initial scroll viewport: %+v", last)
			}
			// 2. 滚到末尾，末项要仍在触发器上方；搜索仍可键入并提交。
			first, _ := tester.Find("Gemini 1")
			trigger, _ := tester.Find(d.t("model"))
			x, y := first.X+first.W/2, first.Y+first.H/2
			tester.MoveTo(ui.Point{X: x, Y: y})
			for range 10 {
				tester.Scroll(ui.Point{X: x, Y: y}, 0, 120)
			}
			if last, ok := tester.Find(lastLabel); !ok || last.H != 24 || last.Y+last.H >= trigger.Y {
				t.Fatalf("last option not scrolled into popup: %+v, trigger=%+v", last, trigger)
			}
			tester.Type("carbon")
			last, ok := tester.Find(lastLabel)
			if !ok || last.H != 24 || tester.HasText("Gemini 1") || !tester.HasExactText("agy") {
				t.Fatalf("search not available after scrolling: %v", tester.Texts())
			}
			// 3. 过滤结果仍绘制品牌图标，然后用 Enter 选中。
			image := tester.Image()
			ink := false
			for x := int(last.X + theme.RowInset()); x < int(last.X+theme.RowInset()+theme.RowIcons().Slot); x++ {
				for y := int(last.Y + 4); y < int(last.Y+last.H-4); y++ {
					if image.RGBAAt(x, y).R < 170 {
						ink = true
						break
					}
				}
			}
			if !ink {
				t.Fatalf("filtered model is missing its brand icon: %v", last)
			}
			tester.Key(0, ui.KeyEnter)
			if value.Peek() != lastValue {
				t.Fatalf("selected %q, want %q", value.Peek(), lastValue)
			}
		})
	}
}
