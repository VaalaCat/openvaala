package desktop

import (
	"strconv"
	"testing"

	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/egoist/mygo/ui"
)

// TestExternalModelPopupScroll 验证长列表在弹层内滚动，搜索输入不会随列表移走。
func TestExternalModelPopupScroll(t *testing.T) {
	for _, height := range []int{240, 420} {
		t.Run(strconv.Itoa(height), func(t *testing.T) {
			// 1. 将已选 agy/default 的切换按钮放在短窗口的输入区。
			d := testDesktop()
			d.preferences.Language = "en"
			agent := &runtime.AgentInfo{Name: "agy", Type: defs.AgentTypeACP, Icon: "antigravity"}
			value := "agy/default"
			lastLabel, lastValue := "Orchestrator (Carbon)", "agy/model-17"
			for i := range 18 {
				id, label := "model-"+strconv.Itoa(i), "Gemini "+strconv.Itoa(i)
				switch i {
				case 0:
					id, label = "default", "Default"
				case 17:
					label = lastLabel
				}
				d.getSelectedSessionTab().composer.models.Models = append(d.getSelectedSessionTab().composer.models.Models, &defs.ModelDefinition{Ref: defs.ModelRef{ProviderID: "agy", ModelID: id}, DisplayName: label, Icon: agent.Icon})
			}
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Justify(ui.End).Padding(8).Children(func() { d.modelSelect(d.getSelectedSessionTab(), c, &value, agent, true) })
			}, 480, height)
			if err := tester.Click(d.t("model")); err != nil {
				t.Fatal(err)
			}
			search, _ := tester.Find(d.t("filter.provider.model"))
			firstOption, _ := tester.Find(d.t("agent.default"))
			if search.H == 0 || firstOption.H == 0 || firstOption.Y-(search.Y+search.H) != 4 {
				t.Fatalf("search = %+v, first option = %+v; want a 4pt gap", search, firstOption)
			}
			if last, _ := tester.Find(lastLabel); last.H != 0 {
				t.Fatalf("last option painted outside the initial scroll viewport: %+v", last)
			}

			// 2. 滚到末尾，末项要仍在触发器上方；搜索仍可键入并提交。
			first, _ := tester.Find("Gemini 1")
			trigger, _ := tester.Find(d.t("model"))
			x, y := first.X+first.W/2, first.Y+first.H/2
			tester.Move(x, y)
			for range 10 {
				tester.Scroll(x, y, 0, 120)
			}
			if last, ok := tester.Find(lastLabel); !ok || last.H != 24 || last.Y+last.H >= trigger.Y {
				t.Fatalf("last option not scrolled into popup: %+v, trigger=%+v", last, trigger)
			}
			tester.Type("carbon")
			if last, ok := tester.Find(lastLabel); !ok || last.H != 24 || tester.HasText("Gemini 1") {
				t.Fatalf("search not available after scrolling: %v", tester.Texts())
			}
			tester.Key(0, ui.KeyEnter)
			if value != lastValue {
				t.Fatalf("selected %q, want %q", value, lastValue)
			}
		})
	}
}
