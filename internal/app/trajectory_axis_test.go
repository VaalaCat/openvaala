package app

import (
	"fmt"
	"image"
	"image/png"
	"math"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/agent"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/storage"
)

func TestTrajectoryAxis(t *testing.T) {
	for _, tc := range []struct {
		name      string
		measure   trajectoryAxisMeasure
		zoom      float64
		reasoning int
		untimed   bool
		wantSplit float64
	}{
		{"duration", trajectoryAxisDuration, 1, 0, false, 1.0 / 3},
		{"equal", trajectoryAxisEqual, 1, 0, false, 1.0 / 3},
		{"equal minimum", trajectoryAxisEqual, .25, 0, false, 1.0 / 3},
		{"token reported reasoning", trajectoryAxisToken, 1, 20, false, .2},
		{"token timed fallback", trajectoryAxisToken, 1, 0, false, 1.0 / 3},
		{"token untimed fallback", trajectoryAxisToken, 1, 0, true, .5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tab := &sessionTab{trajectory: &trajectory{}}
			for _, item := range []*defs.Item{
				{ID: "user", TurnID: "t", Kind: defs.ItemMessage, Message: &defs.Message{From: &defs.Address{Kind: defs.IdentityUser}}, UpdatedAt: 10},
				{ID: "think", TurnID: "t", ModelCallID: "m", Kind: defs.ItemReasoning, UpdatedAt: 1010},
				{ID: "answer", TurnID: "t", ModelCallID: "m", Kind: defs.ItemMessage, UpdatedAt: 3010, ModelCallUsage: &defs.TurnContextUsage{Usage: defs.TokenUsage{Output: 100, Reasoning: tc.reasoning}}},
				{ID: "tool", TurnID: "t", Kind: defs.ItemToolCall, UpdatedAt: 3010, ToolCall: &defs.ToolCall{CallID: "tool"}},
				{ID: "done", TurnID: "t", Kind: defs.ItemToolResult, UpdatedAt: 3500, ToolResult: &defs.ToolResult{CallID: "tool"}},
				{ID: "second", TurnID: "u", Kind: defs.ItemMessage, Message: &defs.Message{From: &defs.Address{Kind: defs.IdentityUser}}, UpdatedAt: 300000},
			} {
				if tc.untimed {
					item.UpdatedAt = 0
				}
				tab.items = append(tab.items, viewItem{Item: item})
			}
			tab.rebuildTrajectory()
			tab.refreshTrajectoryTokens()
			a := getTrajectoryAxis(tab.trajectory, tc.measure, tc.zoom, nil)
			m := a.byItem["think"]
			if a.width > 150 || m == nil || a.hit((m.x+m.split)/2, 1) != "think" || a.hit((m.split+m.right)/2, 1) != "answer" {
				t.Fatalf("axis=%+v model=%+v", a, m)
			}
			if fraction := (m.split - m.x) / (m.right - m.x); math.Abs(fraction-tc.wantSplit) > 1e-6 {
				t.Fatalf("thinking occupies %.3f of Model, want %.3f", fraction, tc.wantSplit)
			}
			if tc.measure == trajectoryAxisEqual {
				input, tool := a.byItem["user"], a.byItem["tool"]
				if input.right-input.x != 16 || m.x-input.right != 1 || tool.x-m.right != 1 {
					t.Fatalf("Equal spacing at zoom %g: Input %+v Model %+v Tool %+v", tc.zoom, input, m, tool)
				}
			}
			p := trajectoryAxisPoint{key: "think", fraction: .7}
			if x := a.getPoint(p); x <= m.split || x >= m.right {
				t.Fatal(x)
			}
		})
	}
}

func TestTrajectoryAxisWaitingAnchor(t *testing.T) {
	for _, tc := range []struct {
		name string
		tool bool
		want defs.ItemID
	}{
		{"only waiting", false, ""},
		{"waiting after tool", true, "tool"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var rows []*trajectoryRow
			if tc.tool {
				rows = append(rows, &trajectoryRow{item: &defs.Item{ID: "tool"}, kind: trajectoryTool, start: 1000, end: 2000})
			}
			waiting := &trajectoryClock{start: 2000, confirmed: 2000, elapsed: 1000}
			a := getTrajectoryTurnAxis(rows, false, false, 3, waiting)
			anchor := a.getAnchor((a.waiting.x + a.waiting.right) / 2)
			if anchor.key != tc.want || anchor.request != "" || !tc.tool && anchor != (trajectoryAxisPoint{}) {
				t.Fatalf("zoom anchor = %+v, want %q", anchor, tc.want)
			}
		})
	}
}

// TestTrajectoryAxisStructureTiming 记录万行历史下事件处理和首帧的花费。
func TestTrajectoryAxisStructureTiming(t *testing.T) {
	if os.Getenv("OV_NATIVE_TRAJ_PERF") == "" {
		t.Skip("manual native frame timing")
	}
	ui.TakeTurn(t)
	d := testDesktop()
	d.preferences.Language = "en"
	openIdleConversation(d, "")
	tab := d.getSelectedSessionTab()
	seedTrajectoryHistory(tab, 3749)
	tab.trajectoryMode.Set(true)
	view := ui.NewTester(d.view, 1440, 844)
	defer view.Close()
	view.Advance(time.Second)
	if n := len(tab.trajectory.rows); n != 10000 {
		t.Fatalf("want 10000 rows; got %d", n)
	}
	const trials = 100
	var elapsed [3][trials]time.Duration
	var allocated, allocs [3]uint64
	saved := tab.items
	turn := defs.TurnID("timed-turn")
	for i := range trials {
		tab.items = saved
		tab.rebuildTrajectory()
		tab.itemsChanged.Notify()
		view.Frame()
		base := int64(1786600000000)
		id := defs.ItemID(fmt.Sprintf("timed-%d", i))
		req := defs.ModelCallID(id)
		call := &defs.Item{ID: id, TurnID: turn, ModelCallID: req, UpdatedAt: base, Kind: defs.ItemToolCall, ToolCall: &defs.ToolCall{CallID: string(id), Name: "read_file", Arguments: `{"path":"readme"}`}}
		result := &defs.Item{ID: id + "-result", TurnID: turn, UpdatedAt: base + 800, Kind: defs.ItemToolResult, ToolResult: &defs.ToolResult{CallID: string(id)}}
		completion := &defs.Item{ID: id + "-answer", TurnID: turn, ModelCallID: req, UpdatedAt: base + 1800, Kind: defs.ItemMessage, Message: &defs.Message{Content: replaceDraftText(nil, "Request complete")}, ModelCallUsage: &defs.TurnContextUsage{ModelCallID: req, Usage: defs.TokenUsage{Input: 100}}}
		for j, event := range []func(){
			func() { tab.applyItemChange(&runtimeclient.ItemChanged{Item: call, Type: agent.AgentEventItemStarted}) },
			func() {
				tab.mergeSavedItems([]runtimeprotocol.LoggedItem{{Ordinal: storage.Ordinal(len(saved) + 1), Item: call}}, true)
				tab.mergeSavedItems([]runtimeprotocol.LoggedItem{{Ordinal: storage.Ordinal(len(saved) + 2), Item: result}}, true)
			},
			func() {
				tab.applyItemChange(&runtimeclient.ItemChanged{Item: completion, Type: agent.AgentEventItemCompleted, ItemIndex: 1})
			},
		} {
			var from, to runtime.MemStats
			runtime.ReadMemStats(&from)
			start := time.Now()
			event()
			tab.itemsChanged.Notify()
			view.Frame()
			elapsed[j][i] = time.Since(start)
			runtime.ReadMemStats(&to)
			allocated[j] += to.TotalAlloc - from.TotalAlloc
			allocs[j] += to.Mallocs - from.Mallocs
		}
	}
	for i, name := range []string{"append", "tool-result", "request-end"} {
		v := elapsed[i][:]
		slices.Sort(v)
		t.Logf("%s n=%d median=%s P95=%s %d B/op %d allocs/op", name, len(v), v[len(v)/2], v[94], allocated[i]/trials, allocs[i]/trials)
	}
}

// TestTrajectoryAxisPinch 用真实触摸消息在万行时间轴上连续缩放。
func TestTrajectoryAxisPinch(t *testing.T) {
	ui.TakeTurn(t)
	d := testDesktop()
	touch := true
	d.mobilePlatform = &touch
	d.preferences.Language = "en"
	openIdleConversation(d, "")
	tab := d.getSelectedSessionTab()
	seedTrajectoryHistory(tab, 3749)
	tab.trajectoryMode.Set(true)
	tt := ui.NewTester(d.view, 390, 844)
	defer tt.Close()
	tt.Advance(time.Second)
	if len(tab.trajectory.rows) != 10000 {
		t.Fatal(len(tab.trajectory.rows))
	}
	r, _ := tt.Find("Duration")
	y := r.Center().Y + 42

	point := ui.Point{X: 205, Y: y}
	before := tab.trajectoryReading.axis.zoom
	saveTrajectoryShot(t, tt, "pinch-before")
	elapsed := make([]time.Duration, 160)
	for i := range elapsed {
		factor := float32(1.07)
		if i%12 >= 6 {
			factor = 1 / factor
		}
		start := time.Now()
		tt.Pinch(point, factor)
		elapsed[i] = time.Since(start)
		if i == 5 {
			saveTrajectoryShot(t, tt, "pinch-after")
		}
	}
	if tab.trajectoryReading.axis.zoom <= before || tt.HasText("Conversations") {
		t.Fatal("pinch did not own gesture", before, tab.trajectoryReading.axis.zoom)
	}
	slices.Sort(elapsed)
	t.Logf("10000 rows / %d pinch frames: median=%s P95=%s", len(elapsed), elapsed[80], elapsed[151])
}

// TestTrajectoryAxisSelection 以鼠标从任一方向拖到轴边后继续等平移。
func TestTrajectoryAxisSelection(t *testing.T) {
	ui.TakeTurn(t)
	for _, edge := range []float32{304, 1537} {
		t.Run(fmt.Sprint(edge), func(t *testing.T) {
			d := testDesktop()
			d.preferences.Language = "en"
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			seedTrajectoryHistory(tab, 100)
			tab.trajectoryMode.Set(true)
			view := ui.NewTester(d.view, 1880, 844)
			defer view.Close()
			view.Advance(time.Second)
			r, _ := view.Find("Duration")
			from := ui.Point{X: 800, Y: r.Center().Y + 50}
			to := ui.Point{X: edge, Y: from.Y}
			view.Scroll(from, -600, 0)
			view.Advance(time.Second)
			view.Press(from, 0)
			view.MoveTo(to)
			view.Advance(50 * time.Millisecond)
			span := tab.trajectoryReading.axis.span
			offset := tab.trajectoryReading.axis.offset
			view.Advance(500 * time.Millisecond)
			if next := tab.trajectoryReading.axis.span; next[0] != span[0] || next[1] == span[1] || tab.trajectoryReading.axis.offset == offset {
				t.Fatal("edge scroll moved the wrong end", edge, span, next, offset, tab.trajectoryReading.axis.offset)
			}
			view.Release(to)
			view.Advance(time.Second)
			if span[0] != tab.trajectoryReading.axis.span[0] {
				t.Fatal("release moved the anchor")
			}
			saveTrajectoryShot(t, view, fmt.Sprintf("axis-range-%g", edge))
		})
	}
}

// TestTrajectoryAxisTicks 从长模型调用中部读刻度，不扫描前面的所有时间。
func TestTrajectoryAxisTicks(t *testing.T) {
	ui.TakeTurn(t)
	d := testDesktop()
	d.preferences.Language = "en"
	openIdleConversation(d, "")
	tab := d.getSelectedSessionTab()
	seedTrajectoryHistory(tab, 1)
	tab.items[1].Item.UpdatedAt = tab.items[0].Item.UpdatedAt + 120_000
	tab.trajectoryMode.Set(true)
	view := ui.NewTester(d.view, 1440, 844)
	defer view.Close()
	view.Advance(time.Second)
	saveTrajectoryShot(t, view, "axis-turn-times")
	axis := getTrajectoryAxis(tab.trajectory, trajectoryAxisDuration, 1, nil)
	var ticks []int64
	axis.turns[0].eachTick(1000, 1400, trajectoryTimeScale, 1, func(_, _ float64, s int64) { ticks = append(ticks, s) })
	if !slices.Equal(ticks, []int64{80, 90, 100}) {
		t.Fatal(ticks)
	}
}

// TestTrajectoryAxisDirectToolRequest 在结果到达前后点同一个 Model 块。
func TestTrajectoryAxisDirectToolRequest(t *testing.T) {
	ui.TakeTurn(t)
	d := testDesktop()
	d.preferences.Language = "en"
	openIdleConversation(d, "")
	tab := d.getSelectedSessionTab()
	seedTrajectoryHistory(tab, 1)
	turn, at := tab.items[0].Item.TurnID, tab.items[0].Item.UpdatedAt
	call := &defs.Item{ID: "tool-first", TurnID: turn, UpdatedAt: at + 2000, ModelCallID: "direct-tool", Kind: defs.ItemToolCall, ToolCall: &defs.ToolCall{CallID: "direct", Name: "read_file", Arguments: `{"path":"direct-tool.txt"}`}}
	tab.items = []viewItem{tab.items[0], {Item: call, Ordinal: 2}}
	tab.trajectoryMode.Set(true)
	view := ui.NewTester(d.view, 1440, 844)
	defer view.Close()
	view.Advance(time.Second)
	back, _ := view.Find(d.t("trajectory.back"))
	point := ui.Point{X: back.X + 64, Y: back.Center().Y + 49}
	pick := func() {
		view.ClickAt(point)
		view.Advance(time.Second)
		if !view.HasText(d.t("trajectory.in.conversation")) || tab.trajectoryReading.selected.Peek().item != call.ID {
			t.Fatalf("Model block missed at %v: %v", point, view.Texts())
		}
	}
	pick()
	trajectoryClick(t, view, d.t("close"))
	tab.mergeSavedItems([]runtimeprotocol.LoggedItem{{Ordinal: 3, Item: &defs.Item{ID: "direct-result", TurnID: turn, UpdatedAt: at + 3600, Kind: defs.ItemToolResult, ToolResult: &defs.ToolResult{CallID: "direct"}}}}, true)
	tab.itemsChanged.Notify()
	view.Advance(time.Second)
	pick()
}

// TestTrajectoryAxisTailMatchesRebuild 对照实时事件与重新打开后读到的色块和锚点。
func TestTrajectoryAxisTailMatchesRebuild(t *testing.T) {
	for _, uniform := range []bool{false, true} {
		measure := trajectoryAxisDuration
		if uniform {
			measure = trajectoryAxisEqual
		}
		t.Run(fmt.Sprint(uniform), func(t *testing.T) {
			tab := &sessionTab{trajectory: &trajectory{}, turns: make(map[defs.TurnID]defs.Turn)}
			seedTrajectoryHistory(tab, 2)
			tab.items = slices.Clone(tab.items[:3])
			at, turn := tab.items[2].Item.UpdatedAt, tab.items[2].Item.TurnID
			tab.rebuildTrajectory()
			tr := tab.trajectory
			axis := getTrajectoryAxis(tr, measure, 1, nil)
			tr.axisDirty = len(tr.order)
			compare := func(step string) {
				t.Helper()
				axis = getTrajectoryAxis(tr, measure, 1, axis)
				tr.axisDirty = len(tr.order)
				full := getTrajectoryAxis(tr, measure, 1, nil)
				for lane, spans := range axis.lanes {
					if len(spans) != len(full.lanes[lane]) {
						t.Fatalf("%s lane %d: %d spans, want %d", step, lane, len(spans), len(full.lanes[lane]))
					}
					for i, span := range spans {
						want := full.lanes[lane][i]
						if span.row.item.ID != want.row.item.ID || span.lane != want.lane || span.x != want.x || span.right-span.x != want.right-want.x || span.split != want.split {
							t.Fatalf("%s lane %d item %s: x=%g width=%g, want %g/%g", step, lane, span.row.item.ID, span.x, span.right-span.x, want.x, want.right-want.x)
						}
					}
				}
			}
			save := func(item *defs.Item) {
				item.TurnID = turn
				item.UpdatedAt += at
				tab.mergeSavedItems([]runtimeprotocol.LoggedItem{{Ordinal: storage.Ordinal(len(tab.items) + 2), Item: item}}, true)
				compare(string(item.ID))
			}
			save(&defs.Item{ID: "direct", ModelCallID: "request-direct", Kind: defs.ItemToolCall, UpdatedAt: 2000, ToolCall: &defs.ToolCall{CallID: "direct"}})
			span := axis.requests["request-direct"]
			x := span.x + (span.right-span.x)/2
			if got := axis.getPoint(axis.getAnchor(x)); got != x {
				t.Fatalf("request anchor = %g, want %g", got, x)
			}
			save(&defs.Item{ID: "parallel", ModelCallID: "request-direct", Kind: defs.ItemToolCall, UpdatedAt: 2001, ToolCall: &defs.ToolCall{CallID: "parallel"}})
			save(&defs.Item{ID: "result-b", Kind: defs.ItemToolResult, UpdatedAt: 2400, ToolResult: &defs.ToolResult{CallID: "parallel"}})
			save(&defs.Item{ID: "result-a", Kind: defs.ItemToolResult, UpdatedAt: 7000, ToolResult: &defs.ToolResult{CallID: "direct"}})
			save(&defs.Item{ID: "hook", Kind: defs.ItemHookRun, UpdatedAt: 7510, HookRun: &defs.HookRun{Status: defs.HookRunCompleted, StartedAt: at + 7010, CompletedAt: at + 7510}})
			save(&defs.Item{ID: "error", Kind: defs.ItemModelError, UpdatedAt: 9000, ModelCallID: "failed-model", ModelError: &defs.ModelError{Message: "Model error"}})
			tab.mergeSavedItems([]runtimeprotocol.LoggedItem{{Ordinal: 1, Item: &defs.Item{ID: "paged", TurnID: "older", Kind: defs.ItemMessage, UpdatedAt: at - 30000, Message: &defs.Message{From: &defs.Address{Kind: defs.IdentityUser}}}}}, false)
			tab.rebuildTrajectory()
			compare("earlier page")
		})
	}
}

func TestTrajectoryAxisStreamStages(t *testing.T) {
	for _, stages := range [][]defs.ItemKind{{defs.ItemReasoning, defs.ItemMessage, defs.ItemToolCall}, {defs.ItemToolCall, defs.ItemToolCall}} {
		t.Run(fmt.Sprint(stages), func(t *testing.T) {
			tab := &sessionTab{trajectory: &trajectory{}}
			tab.items = []viewItem{{Item: &defs.Item{ID: "u", TurnID: "t", Kind: defs.ItemMessage, UpdatedAt: 10000, Message: &defs.Message{From: &defs.Address{Kind: defs.IdentityUser}}}}}
			tab.rebuildTrajectory()
			var savedWidth float64
			for i, kind := range stages {
				id := defs.ItemID(fmt.Sprint(i))
				v := &defs.Item{ID: id, TurnID: "t", ModelCallID: "req", Kind: kind}
				if kind == defs.ItemToolCall {
					v.ToolCall = &defs.ToolCall{CallID: string(id), Name: "read_file"}
				}
				tab.items = append(tab.items, viewItem{Item: v, Streaming: true})
				tab.trajectory.appendItems(tab.items[len(tab.items)-1:], len(tab.items)-1)
				a := getTrajectoryAxis(tab.trajectory, trajectoryAxisDuration, 1, nil).requests["req"]
				if width := a.right - a.x; width < savedWidth {
					t.Errorf("stage %d %s reset width from %g to %g", i, kind, savedWidth, width)
				}
				req := tab.trajectory.requests["req"]
				if kind == defs.ItemToolCall {
					row := tab.trajectory.byItem[id]
					row.clock.elapsed = 1000
					live := getTrajectoryAxis(tab.trajectory, trajectoryAxisDuration, 1, nil)
					if live.requests["req"].right != a.right || live.byItem[id].right-live.byItem[id].x < 13.9 {
						t.Fatal("tool must grow without stretching the request")
					}
					continue
				}
				req.clock.elapsed = 1000
				live := getTrajectoryAxis(tab.trajectory, trajectoryAxisDuration, 1, nil).requests["req"]
				if live.right-live.x <= a.right-a.x || i > 0 && stages[0] == defs.ItemReasoning && math.Abs(live.split-a.split) > 1e-9 {
					t.Fatalf("stage %d did not grow without moving the split: %+v %+v", i, a, live)
				}
				v.UpdatedAt = 10000 + int64(i+1)*1800
				tab.items[len(tab.items)-1].Streaming = false
				tab.refreshTrajectoryTail(len(tab.items) - 1)
				a = getTrajectoryAxis(tab.trajectory, trajectoryAxisDuration, 1, nil).requests["req"]
				savedWidth = a.right - a.x
			}
		})
	}
}

// TestTrajectoryAxisWheelAnchors 逐帧确认缩放在指针处固定，并验证上下限和流式追加。
func TestTrajectoryAxisWheelAnchors(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name   string
		x      float32
		stream bool
	}{{"lead", 24, false}, {"left", 64, false}, {"middle", 210, true}, {"right", 370, false}} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			touch := true
			d.mobilePlatform = &touch
			d.preferences.Language = "en"
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			seedTrajectoryHistory(tab, 100)
			tab.trajectoryMode.Set(true)
			tt := ui.NewTester(d.view, 390, 844)
			defer tt.Close()
			tt.Advance(time.Second)
			back, ok := tt.Find("Back to conversation")
			if !ok {
				t.Fatal(tt.Texts())
			}
			at := ui.Point{X: tc.x, Y: back.Center().Y + 52}
			axis := &tab.trajectoryReading.axis
			tt.Scroll(at, -600, 0)
			tt.Advance(160 * time.Millisecond)
			rel := float64(max(0, tc.x-56))
			geometry := getTrajectoryAxis(tab.trajectory, trajectoryAxisDuration, axis.zoom, nil)
			anchor := geometry.getAnchor((axis.offset + rel) / axis.zoom)
			errorMax := 0.
			for i := range 24 {
				dx := float32(i%3-1) * .8
				tt.SendScroll(at, ui.ScrollEvent{DX: dx, DY: -2, Mods: ui.Ctrl, Precise: true})
				geometry = getTrajectoryAxis(tab.trajectory, trajectoryAxisDuration, axis.zoom, nil)
				errorMax = max(errorMax, math.Abs(geometry.getPoint(anchor)*axis.zoom-axis.offset-rel))
				if tc.stream && i == 8 {
					item := &defs.Item{ID: "new-live", TurnID: "new-turn", ModelCallID: "new-req", Kind: defs.ItemMessage, Message: &defs.Message{}}
					tab.applyItemChange(&runtimeclient.ItemChanged{Item: item, Type: agent.AgentEventItemStarted})
					req := tab.trajectory.requests[item.ModelCallID]
					req.clock.elapsed = 1000
					tab.trajectory.axisChanged.Notify()
					tt.Frame()
				}
				if tc.stream {
					saveTrajectoryShot(t, tt, fmt.Sprintf("d4-zoom-frame-%02d", i))
				}
			}
			if errorMax > 1 {
				t.Fatalf("anchor drift %.4fpt", errorMax)
			}
			t.Logf("maximum logical anchor drift %.8fpt", errorMax)
			for _, dy := range []float32{-40, 40} {
				for range 150 {
					tt.SendScroll(at, ui.ScrollEvent{DY: dy, Mods: ui.Ctrl})
				}
				before := *axis
				tt.SendScroll(at, ui.ScrollEvent{DY: dy, Mods: ui.Ctrl})
				if *axis != before {
					t.Fatal("continued zoom moved the viewport at its limit", dy, before, *axis)
				}
			}
		})
	}
}

// TestTrajectoryAxisLiveFrames 逐帧检查无输出时的增长、工具顺排及贴尾。
func TestTrajectoryAxisLiveFrames(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		zoom          float64
		tail, reduced bool
	}{{1, true, false}, {1, false, false}, {8, true, false}, {8, false, false}, {1, true, true}} {
		t.Run(fmt.Sprintf("%.0fx/tail=%v/reduced=%v", tc.zoom, tc.tail, tc.reduced), func(t *testing.T) {
			d := testDesktop()
			d.preferences.Language = "en"
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			history := 5
			if os.Getenv("OV_NATIVE_TRAJ_PERF") != "" {
				history = 3750
			}
			seedTrajectoryHistory(tab, history)
			tab.trajectoryMode.Set(true)
			tt := ui.NewTester(d.view, 1440, 844)
			defer tt.Close()
			tt.SetReduceMotion(tc.reduced)
			tt.Advance(time.Second)
			const turn defs.TurnID = "live-turn"
			base := tab.items[len(tab.items)-1].Item.UpdatedAt + 1000
			tab.turns[turn] = defs.Turn{ID: turn, Status: defs.TurnStatusRunning}
			tab.activeTurnChanged.Notify()
			live := func(item *defs.Item) {
				item.TurnID = turn
				tab.applyItemChange(&runtimeclient.ItemChanged{Item: item, Type: agent.AgentEventItemStarted})
				tt.Frame()
			}
			ordinal := storage.Ordinal(len(tab.items) + 1)
			save := func(item *defs.Item) {
				item.TurnID = turn
				ordinal++
				tab.mergeSavedItems([]runtimeprotocol.LoggedItem{{Ordinal: ordinal, Item: item}}, true)
				tt.Frame()
			}
			save(&defs.Item{ID: "live-user", Kind: defs.ItemMessage, UpdatedAt: base, Message: &defs.Message{From: &defs.Address{Kind: defs.IdentityUser}}})
			ar := &tab.trajectoryReading.axis
			ar.zoom, ar.manual = tc.zoom, true
			ar.atEnd = true
			tab.trajectory.axisChanged.Notify()
			tt.Frame()
			live(&defs.Item{ID: "live-think", Kind: defs.ItemReasoning, ModelCallID: "live-req", Reasoning: &defs.Reasoning{}})
			if !tc.tail { // 把同一个块留在视口右端，但解除贴尾。
				ar.atEnd = false
			}
			durations := make([]time.Duration, 0, 3800)
			widthOf := func(e *trajectoryAxisSpan) float64 { return math.Round((e.right - e.x) * tc.zoom) }
			measure := func(label string, seconds int, ids ...defs.ItemID) {
				t.Helper()
				tr := tab.trajectory
				frozen := tr.order[len(tr.order)-2].firstRow
				a := getTrajectoryAxis(tr, trajectoryAxisDuration, 1, nil)
				tr.axisDirty = len(tr.order)
				if !tc.tail {
					back, _ := tt.Find("Back to conversation")
					point := ui.Point{X: back.X + 100, Y: back.Center().Y + 52}
					dx := max(0, a.byItem[ids[0]].x*ar.zoom-ar.offset-180)
					if dx > 0 {
						tt.SendScroll(point, ui.ScrollEvent{DX: float32(dx)})
						tt.Frame()
					}
					ar.atEnd = false
					a = getTrajectoryAxis(tr, trajectoryAxisDuration, 1, nil)
					tr.axisDirty = len(tr.order)
				}
				widths := make([]float64, len(ids))
				positions := make([]float64, len(ids))
				for i, id := range ids {
					e := a.byItem[id]
					widths[i], positions[i] = widthOf(e), e.x
				}
				first := slices.Clone(widths)
				oldOffset := ar.offset
				oldWidth := widthOf(a.byItem[tr.rows[frozen].item.ID])
				changed := 0
				for frame := 0; frame < seconds*1000/16; frame++ {
					before := time.Now()
					tt.Frame()
					cost := time.Since(before)
					changedFrame := false
					for _, id := range ids {
						if e := a.byItem[id]; e.req != nil && e.req.clock.elapsed+e.req.clock.confirmed != e.end || e.req == nil && e.row.clock.elapsed+e.row.clock.confirmed != e.end {
							changedFrame = true
						}
					}
					if changedFrame {
						changed++
						durations = append(durations, cost)
						tr.axisDirty = len(tr.order) - 1
						a = getTrajectoryAxis(tr, trajectoryAxisDuration, 1, a)
						tr.axisDirty = len(tr.order)
					}
					if widthOf(a.byItem[tr.rows[frozen].item.ID]) != oldWidth {
						t.Fatal("history width changed")
					}
					if !tc.tail && ar.offset != oldOffset {
						t.Fatalf("unpinned viewport moved: %.2f → %.2f", oldOffset, ar.offset)
					}
					for i, id := range ids {
						e := a.byItem[id]
						w := widthOf(e)
						maxStep := math.Ceil(17 * trajectoryTimeScale * tc.zoom)
						if tc.reduced {
							maxStep = math.Ceil(1020 * trajectoryTimeScale * tc.zoom)
						}
						if w < widths[i] || w-widths[i] > maxStep || e.x < positions[i] {
							t.Fatalf("%s frame %d: %s width %.0f → %.0f, x %.3f → %.3f", label, frame, id, widths[i], w, positions[i], e.x)
						}
						widths[i], positions[i] = w, e.x
					}
					if tc.tail && ar.offset < oldOffset {
						t.Fatal("tail moved backwards")
					}
					oldOffset = ar.offset
				}
				if slices.Equal(first, widths) {
					t.Fatalf("%s did not grow in %d seconds", label, seconds)
				}
				t.Logf("%s (%ds): %d redraws; widths %v → %v", label, seconds, changed, first, widths)
			}
			measure("thinking", 2, "live-think")
			save(&defs.Item{ID: "live-think", Kind: defs.ItemReasoning, ModelCallID: "live-req", UpdatedAt: base + 2000, Reasoning: &defs.Reasoning{}})
			measure("pause", 5, "live-think")
			live(&defs.Item{ID: "live-answer", Kind: defs.ItemMessage, ModelCallID: "live-req", Message: &defs.Message{}})
			measure("answer", 2, "live-answer")
			save(&defs.Item{ID: "live-answer", Kind: defs.ItemMessage, ModelCallID: "live-req", UpdatedAt: base + 9000, Message: &defs.Message{}})
			tool := func(id string, at int64) {
				save(&defs.Item{ID: defs.ItemID(id), Kind: defs.ItemToolCall, UpdatedAt: base + at, ToolCall: &defs.ToolCall{CallID: id, Name: "read_file", Status: defs.ToolCallReady}})
			}
			result := func(id string, at int64) {
				save(&defs.Item{ID: defs.ItemID(id + "-result"), Kind: defs.ItemToolResult, UpdatedAt: base + at, ToolResult: &defs.ToolResult{CallID: id}})
			}
			tool("single", 9000)
			seconds := 20
			if history > 5 {
				seconds = 60
			}
			measure("single tool", seconds, "single")
			result("single", 9000+int64(seconds)*1000)
			parallel := 10000 + int64(seconds)*1000
			tool("parallel-a", parallel)
			tool("parallel-b", parallel+1)
			tool("parallel-c", parallel+2)
			measure("parallel", 5, "parallel-a", "parallel-b", "parallel-c")
			result("parallel-a", parallel+5000)
			if a := getTrajectoryAxis(tab.trajectory, trajectoryAxisDuration, 1, nil); a.waiting != nil {
				t.Fatal("the first parallel result started a wait while other tools were running")
			}
			result("parallel-b", parallel+5001)
			result("parallel-c", parallel+5002)
			tab.turns[turn] = defs.Turn{ID: turn, Status: defs.TurnStatusCompleted}
			tab.activeTurnChanged.Notify()
			tt.Frame()
			if tt.FrameRequested() {
				t.Fatal("finished work kept a frame loop running")
			}
			if len(durations) > 0 {
				slices.Sort(durations)
				t.Logf("frame redraw time median=%s p95=%s", durations[len(durations)/2], durations[len(durations)*95/100])
			}
		})
	}
	for _, mode := range []string{"remount", "reconnect"} {
		t.Run(mode, func(t *testing.T) {
			d := testDesktop()
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			seedTrajectoryHistory(tab, 3)
			turn := tab.items[len(tab.items)-1].Item.TurnID
			tab.turns[turn] = defs.Turn{ID: turn, Status: defs.TurnStatusRunning}
			tab.trajectoryMode.Set(true)
			tt := ui.NewTester(d.view, 1440, 844)
			defer tt.Close()
			tt.Advance(time.Second)
			item := &defs.Item{ID: "resumed", TurnID: turn, Kind: defs.ItemReasoning, ModelCallID: "resumed", Reasoning: &defs.Reasoning{}}
			tab.applyItemChange(&runtimeclient.ItemChanged{Type: agent.AgentEventItemStarted, Item: item})
			tt.Advance(9 * time.Second)
			width := func() float64 {
				a := getTrajectoryAxis(tab.trajectory, trajectoryAxisDuration, 1, nil)
				e := a.requests[item.ModelCallID]
				return math.Round(e.right - e.x)
			}
			before := width()
			if mode == "remount" {
				tab.trajectoryMode.Set(false)
				tt.Frame()
				if tab.trajectory != nil {
					t.Fatal("trajectory never unmounted")
				}
				tt.Advance(time.Minute)
				tab.trajectoryMode.Set(true)
			} else {
				server := tab.workspace.server
				server.connectionState = runtimeclient.ConnectionReconnecting
				d.connectionChanged.Notify()
				tt.Advance(time.Minute)
				server.connectionState = runtimeclient.ConnectionConnected
				d.connectionChanged.Notify()
				tab.rebuildTrajectory()
			}
			tt.Frame()
			after := width()
			t.Logf("%s: %.0fpt before, %.0fpt after", mode, before, after)
			if before < 100 || after < before+830 || after > before+860 {
				t.Errorf("running request did not retain the hidden minute: %.0f → %.0fpt", before, after)
			}
		})
	}

}

func TestTrajectoryAxisListContinuous(t *testing.T) {
	ui.TakeTurn(t)
	for _, reduce := range []bool{false, true} {
		t.Run(fmt.Sprintf("reduced=%v", reduce), func(t *testing.T) {
			d := testDesktop()
			d.preferences.Language = "en"
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			seedTrajectoryHistory(tab, 40)
			tab.trajectoryMode.Set(true)
			// 把中间的工具变成一分钟，但保持之后的记录按时间排序。
			for i := range tab.items {
				item := tab.items[i].Item
				if item.ID == "result-20" {
					for j := i; j < len(tab.items); j++ {
						tab.items[j].Item.UpdatedAt += 60_000
					}
					break
				}
			}
			tt := ui.NewTester(d.view, 1440, 844)
			defer tt.Close()
			tt.SetReduceMotion(reduce)
			tt.Advance(time.Second)
			if err := tt.Click("Reasoning"); err != nil {
				t.Fatal(err)
			}
			back, _ := tt.Find("Back to conversation")
			at := ui.Point{X: back.X + 250, Y: back.Y + 250}
			axis := &tab.trajectoryReading.axis
			tt.Scroll(at, 0, -100000)
			tt.Advance(145 * time.Millisecond)
			if axis.offset != 0 {
				t.Fatalf("list top gave axis offset %g", axis.offset)
			}
			prev, biggest, moving := 0.0, 0.0, 0
			for range 2600 {
				tt.SendScroll(at, ui.ScrollEvent{DY: 2, Precise: true})
				tt.Frame()
				now := axis.offset
				if now+1e-6 < prev {
					t.Fatalf("axis went backward: %.5f → %.5f", prev, now)
				}
				if now > prev {
					moving++
					biggest = max(biggest, now-prev)
				}
				prev = now
			}
			tt.Advance(145 * time.Millisecond)
			if !axis.atEnd || moving < 50 || biggest > 110 {
				t.Fatalf("continuous follow: end=%v moving frames=%d max step=%.3f", axis.atEnd, moving, biggest)
			}
			t.Logf("2pt list input: %d moving frames; max step %.2fpt; final %.2fpt", moving, biggest, axis.offset)
		})
	}
}

// TestTrajectoryAxisEarlier 检查入口的滚动、分页锚点及触控命中优先级。
func TestTrajectoryAxisEarlier(t *testing.T) {
	ui.TakeTurn(t)
	if err := registerFonts(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		device, theme string
		touch         bool
		width         float32
	}{
		{"desktop", "light", false, 1240}, {"desktop", "dark", false, 1240},
		{"phone", "light", true, 390}, {"phone", "dark", true, 390},
	} {
		t.Run(tc.device+"/"+tc.theme, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = &tc.touch
			d.preferences.Theme = tc.theme
			d.preferences.Language = "en"
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			seedTrajectoryHistory(tab, 54)
			all := tab.items
			makePage := func(a, b int) []runtimeprotocol.LoggedItem {
				var page []runtimeprotocol.LoggedItem
				for _, v := range all[a:b] {
					page = append(page, runtimeprotocol.LoggedItem{Ordinal: v.Ordinal, Item: v.Item})
				}
				return page
			}
			cl := &trajectoryLocationClient{old: makePage(0, 30)}
			win := &testUpdateWindow{updates: make(chan func(), 16)}
			d.window, d.client = win, cl
			tab.workspace.server.client = cl
			tab.readingCtx = t.Context()
			tab.items = slices.Clone(all[30:])
			first := tab.items[0].Item.ID
			tab.itemCursor = tab.items[0].Ordinal
			tab.trajectoryMode.Set(true)
			tt := ui.NewTester(d.view, tc.width, 660)
			defer tt.Close()
			tt.SetScale(2)
			tt.Advance(time.Second)
			back, _ := tt.Find(d.t("trajectory.back"))
			origin := ui.Point{X: back.X - 4, Y: back.Center().Y + 16}
			if tc.touch {
				origin.Y += 2
			}
			axisName := d.t("trajectory.earlier")
			find := func() (ui.Rect, bool) {
				for _, node := range tt.AccessAll() {
					if node.Role == ui.RoleButton && node.Name == axisName && node.Bounds.H <= 44 && node.Bounds.W <= 28 && node.Bounds.W > 0 {
						return node.Bounds, true
					}
				}
				return ui.Rect{}, false
			}
			shot := func(stage string) {
				folder := os.Getenv("OV_NATIVE_TRAJ_EARLIER_SHOTS")
				if folder == "" {
					return
				}
				img := tt.Image()
				x, y := int(origin.X*2), int(origin.Y*2)-2
				file, err := os.Create(fmt.Sprintf("%s/earlier-%s-%s-%s.png", folder, tc.device, tc.theme, stage))
				if err != nil {
					t.Fatal(err)
				}
				defer file.Close()
				if err = png.Encode(file, img.SubImage(image.Rect(x, y, min(x+780, img.Bounds().Max.X), y+166))); err != nil {
					t.Fatal(err)
				}
			}
			body := ui.Point{X: origin.X + 130, Y: origin.Y + 231}
			axis := ui.Point{X: origin.X + 140, Y: origin.Y + 33}
			if _, ok := find(); ok {
				t.Fatal("earlier button stuck at tail")
			}
			shot("tail")
			end := tab.trajectoryReading.axis.offset
			tt.Scroll(axis, -float32(end/2), 0)
			tt.Frame()
			if _, ok := find(); ok {
				t.Fatal("earlier button stuck at middle")
			}
			shot("middle")
			tt.Scroll(body, 0, -100000)
			tt.Advance(150 * time.Millisecond)
			button, ok := find()
			if !ok || button.W != 28 || math.Abs(float64(button.X-origin.X-56)) > 1 || math.Abs(float64(button.Center().Y-origin.Y-33)) > 1 || tab.trajectoryReading.axis.offset != 0 {
				t.Fatal("invalid leftmost button", button, origin, tab.trajectoryReading.axis.offset)
			}
			if !tc.touch {
				tt.MoveTo(button.Center())
				tt.Frame()
			}
			shot("left")
			tt.Pinch(axis, 1.08)
			tt.Frame()
			// 列表重新滚到最顶；缩放前后留白不变。
			tt.Scroll(body, 0, 80)
			tt.Advance(150 * time.Millisecond)
			tt.Scroll(body, 0, -100000)
			tt.Advance(150 * time.Millisecond)
			if b, ok := find(); !ok || b.W != 28 || b.X != button.X {
				t.Fatal("earlier space scaled", b)
			}
			screenX := func(id defs.ItemID, prefix float64) float64 {
				a := getTrajectoryAxis(tab.trajectory, trajectoryAxisDuration, 1, nil)
				ar := tab.trajectoryReading.axis
				return a.byItem[id].x*ar.zoom + prefix - ar.offset
			}
			if got := screenX(first, 28); got < 28 || got > 33 {
				t.Fatal("first block is not after the reserved space", got, first)
			}
			if tc.touch {
				tt.FingerDown(ui.Point{X: button.X + 29, Y: origin.Y + 33})
				tt.FingerUp(ui.Point{X: button.X + 29, Y: origin.Y + 33})
				tt.Frame()
				if tab.trajectoryReading.selected.Peek().item == "" || tab.historyLoading {
					t.Fatal("earlier touch target stole the first block", tab.trajectoryReading.selected.Peek(), tab.historyLoading)
				}
				tab.trajectoryReading.detailsOpen.Set(false)
				tt.Advance(400 * time.Millisecond)
				tt.Scroll(body, 0, -100000)
				tt.Advance(150 * time.Millisecond)
			}
			// 首轮在分页边界被补全；原本完整的轮仍留在相同的物理像素位置。
			stable := tab.trajectory.order[1].firstUser.item.ID
			before := screenX(stable, 28)
			shot("before")
			if tc.touch {
				tt.FingerDown(button.Center())
				tt.FingerUp(button.Center())
			} else {
				tt.ClickAt(button.Center())
			}
			if !tab.historyLoading {
				t.Fatal("earlier button did not request a page")
			}
			d.tasks.Wait()
			win.dispatch()
			tt.Advance(150 * time.Millisecond)
			if after := screenX(stable, 0); math.Abs(before-after) > .25 {
				t.Fatalf("visible block shifted across the page boundary: %.2f → %.2f", before, after)
			}
			if cl.reads != 1 || tab.itemCursor != 0 {
				t.Fatal(cl.reads, tab.itemCursor)
			}
			shot("after")
			tt.Scroll(axis, -100000, 0)
			tt.Frame()
			if _, ok := find(); ok || tab.trajectoryReading.axis.offset != 0 {
				t.Fatal("completed history retained an earlier button or offset")
			}
			shot("none")
		})
	}
}

// TestTrajectoryAxisWaitingAndCompletion 验证等待、工具及请求的交接和历史宽度。
func TestTrajectoryAxisWaitingAndCompletion(t *testing.T) {
	ui.TakeTurn(t)
	for _, external := range []bool{false, true} {
		for _, zoom := range []float64{.25, 1, 8} {
			for _, tail := range []bool{false, true} {
				t.Run(fmt.Sprintf("external=%v/zoom=%g/tail=%v", external, zoom, tail), func(t *testing.T) {
					d := testDesktop()
					d.preferences.Language = "en"
					openIdleConversation(d, "")
					tab := d.getSelectedSessionTab()
					seedTrajectoryHistory(tab, 2)
					tab.trajectoryMode.Set(true)
					tt := ui.NewTester(d.view, 2700, 800)
					defer tt.Close()
					tt.Advance(time.Second)
					const turn defs.TurnID = "live-test-turn"
					base := tab.items[len(tab.items)-1].Item.UpdatedAt + 1000
					tab.turns[turn] = defs.Turn{ID: turn, Status: defs.TurnStatusRunning}
					tab.activeTurnChanged.Notify()
					ordinal := tab.items[len(tab.items)-1].Ordinal
					save := func(items ...*defs.Item) {
						var logged []runtimeprotocol.LoggedItem
						for _, item := range items {
							item.TurnID = turn
							ordinal++
							logged = append(logged, runtimeprotocol.LoggedItem{Ordinal: ordinal, Item: item})
						}
						tab.mergeSavedItems(logged, true)
						tt.Frame()
					}
					start := func(item *defs.Item) {
						item.TurnID = turn
						tab.applyItemChange(&runtimeclient.ItemChanged{Type: agent.AgentEventItemStarted, Item: item})
						tt.Frame()
					}
					ar := &tab.trajectoryReading.axis
					ar.zoom, ar.manual, ar.atEnd = zoom, true, true
					save(&defs.Item{ID: "live-input", Kind: defs.ItemMessage, UpdatedAt: base, Message: &defs.Message{From: &defs.Address{Kind: defs.IdentityUser}}})
					ar.atEnd = tail
					axis := func() *trajectoryAxis { return getTrajectoryAxis(tab.trajectory, trajectoryAxisDuration, 1, nil) }
					edges := func(span *trajectoryAxisSpan) [2]float64 {
						t.Helper()
						if span == nil {
							t.Fatal("missing axis block")
						}
						return [2]float64{span.x * zoom, span.right * zoom}
					}
					width := func(v [2]float64) float64 { return v[1] - v[0] }
					modelBlocks := func(a *trajectoryAxis, want int) {
						t.Helper()
						if got := len(a.turns[len(a.turns)-1].local.lanes[1]); got != want {
							t.Fatalf("Model lane has %d blocks, want %d", got, want)
						}
					}
					grow := func(label string, block func(*trajectoryAxis) *trajectoryAxisSpan, steps, models int) [2]float64 {
						t.Helper()
						before := edges(block(axis()))
						offset := ar.offset
						last := before
						seen := width(before) != 0
						for range steps {
							tt.Advance(84 * time.Millisecond)
							a := axis()
							next := edges(block(a))
							if width(next) == 0 {
								modelBlocks(a, models-1)
								continue
							}
							modelBlocks(a, models)
							if !seen {
								before[0], last, seen = next[0], next, true
							}
							if math.Abs(next[0]-before[0]) > .01 || next[1] < last[1] {
								t.Fatalf("%s moved or shrank: %v → %v", label, last, next)
							}
							last = next
						}
						if width(last) <= width(before) || !tail && ar.offset != offset {
							t.Fatalf("%s: edges %v → %v; offset %.2f → %.2f", label, before, last, offset, ar.offset)
						}
						t.Logf("%s edges: %.2f → %.2f", label, before, last)
						return last
					}
					shot := func(stage string) {
						if external && zoom == 1 && tail {
							saveD6TrajectoryShot(t, tt, stage)
						}
					}
					wait := func(a *trajectoryAxis) *trajectoryAxisSpan { return a.waiting }
					model := func(a *trajectoryAxis) *trajectoryAxisSpan { return a.requests["first-request"] }
					tool := func(a *trajectoryAxis) *trajectoryAxisSpan { return a.byItem["live-tool"] }
					waiting := grow("initial wait", wait, 50, 1)
					shot("waiting")
					a := axis()
					if a.hit((a.waiting.x+a.waiting.right)/2, 1) != "" {
						t.Fatal("wait is selectable")
					}
					start(&defs.Item{ID: "live-thought", Kind: defs.ItemReasoning, ModelCallID: "first-request", Reasoning: &defs.Reasoning{}})
					if got := edges(model(axis())); got[0] != waiting[0] || math.Abs(got[1]-waiting[1]) > math.Ceil(16*trajectoryTimeScale*zoom) {
						t.Fatalf("request did not replace wait in place: %v → %v", waiting, got)
					}
					shot("handoff")
					grow("thinking", model, 10, 1)
					save(&defs.Item{ID: "live-thought", Kind: defs.ItemReasoning, ModelCallID: "first-request", UpdatedAt: model(axis()).end, Reasoning: &defs.Reasoning{Status: defs.ReasoningCompleted}})
					thinking := edges(model(axis()))
					call := &defs.Item{ID: "live-tool", Kind: defs.ItemToolCall, ModelCallID: "first-request", ToolCall: &defs.ToolCall{CallID: "observed-tool", Name: "read_file", Status: defs.ToolCallReady}}
					if external {
						start(call)
					} else {
						call.UpdatedAt = model(axis()).end
						save(call)
					}
					if got := edges(tool(axis())); math.Abs(got[0]-thinking[1]) > 3 {
						t.Fatalf("tool did not take over at request endpoint: %v → %v", thinking, got)
					}
					steps := 50
					if zoom < 1 {
						steps = 10 // 放大前不足 3pt 的工具仍应保留已显示时长。
					}
					toolWidth := grow("tool", tool, steps, 1)
					shot("tool-before")
					if got := edges(model(axis())); math.Abs(got[1]-thinking[1]) > 3 {
						t.Fatalf("request grew while tool ran: %v → %v", thinking, got)
					}
					result := &defs.Item{ID: "live-result", Kind: defs.ItemToolResult, ModelCallID: "first-request", UpdatedAt: base + 11000, ToolResult: &defs.ToolResult{CallID: "observed-tool"}}
					if external {
						call.UpdatedAt = result.UpdatedAt - 1
						save(call, result)
					} else {
						result.UpdatedAt = call.UpdatedAt + 5000
						if zoom < 1 {
							result.UpdatedAt = call.UpdatedAt + 1
						}
						save(result)
					}
					done := edges(tool(axis()))
					modelBlocks(axis(), 1)
					shot("tool-after")
					if done[0] != toolWidth[0] || width(done)+.01 < width(toolWidth) || width(done)-width(toolWidth) > 1 {
						t.Fatalf("tool jumped on completion: %v → %v", toolWidth, done)
					}
					waiting = grow("post-tool wait", wait, 50, 2)
					start(&defs.Item{ID: "live-reply", Kind: defs.ItemMessage, ModelCallID: "second-request", Message: &defs.Message{}})
					if got := edges(axis().requests["second-request"]); got[0] != waiting[0] || math.Abs(got[1]-waiting[1]) > math.Ceil(16*trajectoryTimeScale*zoom) {
						t.Fatalf("reply did not replace wait in place: %v → %v", waiting, got)
					}
					before := edges(axis().requests["second-request"])
					save(&defs.Item{ID: "live-reply", Kind: defs.ItemMessage, ModelCallID: "second-request", UpdatedAt: base + 11001, Message: &defs.Message{}})
					// 脱敏重放：保存正文到轮次结束，Claude/Codex 分别相隔 55/36ms。
					modelBlocks(axis(), 2)
					widthOnSave, offsetOnSave := axis().width, ar.offset
					gap := 36 * time.Millisecond
					if external {
						gap = 55 * time.Millisecond
					}
					tt.Advance(gap)
					if axis().width != widthOnSave || ar.offset != offsetOnSave {
						t.Fatal("axis moved before turn completion")
					}
					tab.turns[turn] = defs.Turn{ID: turn, Status: defs.TurnStatusCompleted}
					tab.activeTurnChanged.Notify()
					tt.Frame()
					if a := axis(); a.waiting != nil || a.width != widthOnSave || ar.offset != offsetOnSave || edges(a.requests["second-request"]) != before {
						t.Fatal("finish left a waiting block or shrank reply")
					}
					save(&defs.Item{ID: "next-input", Kind: defs.ItemMessage, UpdatedAt: base + 17000, Message: &defs.Message{From: &defs.Address{Kind: defs.IdentityUser}}})
					tab.items[len(tab.items)-1].Item.TurnID = "next"
					tab.rebuildTrajectory()
					tt.Frame()
					if got := edges(tool(axis())); got != done {
						t.Fatalf("tool changed after new turn and rebuild: %v → %v", done, got)
					}
				})
			}
		}
	}
}

func TestTrajectoryAxisUntimedHistory(t *testing.T) {
	ui.TakeTurn(t)
	if err := registerFonts(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		theme string
		touch bool
		width float32
	}{{"light", false, 1280}, {"dark", true, 390}} {
		t.Run(tc.theme, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = &tc.touch
			d.preferences.Theme = tc.theme
			d.preferences.Language = "en"
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			seedTrajectoryHistory(tab, 4)
			// 前面三轮来自没有真实时间的历史；末轮仍用保存时间。
			var thirdTurnTimes []int64
			for _, v := range tab.items {
				if v.Item.TurnID == "turn-02" {
					thirdTurnTimes = append(thirdTurnTimes, v.Item.UpdatedAt)
				}
				if v.Item.TurnID != "turn-03" {
					v.Item.UpdatedAt = 0
				}
			}
			tab.trajectoryMode.Set(true)
			tt := ui.NewTester(d.view, tc.width, 760)
			defer tt.Close()
			tt.Advance(time.Second)
			tr := tab.trajectory
			a := getTrajectoryAxis(tr, trajectoryAxisDuration, 1, nil)
			uniform := getTrajectoryAxis(tr, trajectoryAxisEqual, 1, nil)
			for _, id := range []defs.ItemID{"user-02", "reason-02", "call-02", "answer-02"} {
				s, u := a.byItem[id], uniform.byItem[id]
				if s == nil || u == nil || s.x != u.x || s.right-s.x != 16 || a.hit(s.x+1, s.lane) != id {
					t.Fatalf("untimed %s has no selectable equal-width block: %v / %v", id, s, u)
				}
			}
			if s := a.byItem["answer-03"]; s.right-s.x <= 16 || tr.order[2].timed || !tr.order[3].timed {
				t.Fatal("new timed turn did not retain duration geometry")
			}
			if tt.FrameRequested() {
				t.Fatal("untimed history requested animation")
			}
			d.selectTrajectoryRow(tab, "call-02", true)
			tt.Advance(time.Second)
			if tt.HasText(d.t("trajectory.started")) || tt.HasText("0ms") || tt.HasText("00:00:00") {
				t.Fatal("untimed tool shows invented timestamp", tt.Texts())
			}
			checkSpacing := func(labels ...string) {
				t.Helper()
				prev, step := float32(0), float32(0)
				for i, label := range labels {
					r, ok := tt.Find(d.t(label))
					if label == "trajectory.duration" {
						for _, n := range tt.AccessAll() {
							if n.Name == d.t(label) && n.Bounds.Y > prev {
								r, ok = n.Bounds, true
								break
							}
						}
					}
					if !ok {
						t.Fatalf("missing fact: %s", label)
					}
					if i == 1 {
						step = r.Y - prev
					}
					if i >= 2 && math.Abs(float64(r.Y-prev-step)) > 1 {
						t.Fatalf("fact %s spacing %.1f, want %.1f", label, r.Y-prev, step)
					}
					prev = r.Y
				}
			}
			checkSpacing("trajectory.status", "source", "executor")
			saveD6TrajectoryShot(t, tt, "untimed-"+tc.theme)
			// 第二张图恢复整轮时间，包括请求的输入和思考，不混用零时间。
			i := 0
			for _, v := range tab.items {
				if v.Item.TurnID == "turn-02" {
					v.Item.UpdatedAt = thirdTurnTimes[i]
					i++
				}
			}
			tab.rebuildTrajectory()
			tt.Advance(time.Second)
			a = getTrajectoryAxis(tr, trajectoryAxisDuration, 1, nil)
			model, tool := a.requests["model-02"], a.byItem["call-02"]
			if math.Abs(model.right-tool.x) > 1e-6 || model.end != tool.start {
				t.Fatalf("Model ends at %g (%d); Tool starts at %g (%d)", model.right, model.end, tool.x, tool.start)
			}
			checkSpacing("trajectory.status", "source", "trajectory.started", "trajectory.duration", "executor")
			saveD6TrajectoryShot(t, tt, "timed-facts-"+tc.theme)
			tab.trajectoryMode.Set(false)
			tt.Advance(time.Second)
			if tt.HasText("1970") || tt.HasText("Jan 1, 1970") {
				t.Fatal("untimed chat shows epoch")
			}
		})
	}
}

func TestTrajectoryAxisParallelTools(t *testing.T) {
	for _, tc := range []struct {
		name       string
		start, end []int64
		track      []int
		tracks     int
	}{
		{"two", []int64{0, 1000}, []int64{4000, 3000}, []int{0, 1}, 2},
		{"five", []int64{0, 0, 0, 0, 0}, []int64{5000, 4000, 3000, 2000, 1000}, []int{0, 1, 2, 0, 1}, 3},
		{"six equal", []int64{0, 0, 0, 0, 0, 0}, []int64{2000, 2000, 2000, 2000, 2000, 2000}, []int{0, 1, 2, 0, 1, 2}, 3},
		{"shorts reuse", []int64{0, 1000, 2000, 3000, 4000}, []int64{6000, 2000, 3000, 4000, 5000}, []int{0, 1, 1, 1, 1}, 2},
		{"first ends first", []int64{0, 1000, 2000}, []int64{2000, 4000, 3000}, []int{0, 1, 0}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const base int64 = 100000
			var rows []*trajectoryRow
			for i, start := range tc.start {
				rows = append(rows, &trajectoryRow{kind: trajectoryTool, item: &defs.Item{ID: defs.ItemID(fmt.Sprint(i))}, start: base + start, end: base + tc.end[i]})
			}
			a := getTrajectoryTurnAxis(rows, false, false, 3, nil)
			for i, row := range rows {
				s := a.byItem[row.item.ID]
				if s.track != tc.track[i] || s.tracks != tc.tracks || math.Abs(s.x-float64(tc.start[i])*trajectoryTimeScale) > 1e-6 || math.Abs(s.right-float64(tc.end[i])*trajectoryTimeScale) > 1e-6 {
					t.Fatalf("tool %d: %+v", i, s)
				}
			}
		})
	}
}

func TestTrajectoryTokenMeasure(t *testing.T) {
	ui.TakeTurn(t)
	if err := registerFonts(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, theme string
		touch       bool
		width       float32
	}{
		{"desktop", "light", false, 1280}, {"desktop", "dark", false, 1280}, {"phone390", "light", true, 390}, {"phone390", "dark", true, 390}, {"phone375", "light", true, 375}, {"phone360", "dark", true, 360}, {"phone320", "light", true, 320}, {"phone320", "dark", true, 320}, {"phone360-large", "dark", true, 360}, {"phone360-large", "light", true, 360},
	} {
		t.Run(tc.name+"/"+tc.theme, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = &tc.touch
			d.preferences.Theme = tc.theme
			d.preferences.Language = "en"
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			seedTrajectoryHistory(tab, 7)
			for _, v := range tab.items {
				if u := v.Item.ModelCallUsage; u != nil {
					u.Usage.Output = 4600
					u.Usage.Reasoning = 1200
				}
			}
			tab.trajectoryMode.Set(true)
			tt := ui.NewTester(d.view, tc.width, 760)
			defer tt.Close()
			tt.Advance(time.Second)
			tt.SetScale(2)
			large := tc.name == "phone360-large"
			if large {
				tt.SetZoom(1.2)
				tt.Advance(time.Second)
			}
			choose := func(label string) {
				t.Helper()
				trajectoryClick(t, tt, "Block length")
				tt.Advance(time.Second)
				if label == "Token" && (tc.name == "desktop" || tc.name == "phone390") {
					saveD6TrajectoryShot(t, tt, "token-menu-"+tc.name+"-"+tc.theme)
				}
				trajectoryClick(t, tt, label)
				tt.Advance(time.Second)
			}
			if i, ok := tt.Find("Block length"); !ok || i.W <= 0 {
				t.Fatal("missing accessible measure trigger")
			}
			toolbarSurface := func(stage string) {
				t.Helper()
				back, _ := tt.Find("Back to conversation")
				search, _ := tt.Find("Search steps")
				y := int(2*(back.Center().Y-d.getAppearance(false).TrajectoryRowHeight()/2) + 3)
				left, right := int(2*back.Center().X), int(2*search.Center().X)
				img := tt.Image()
				want := img.RGBAAt(left, y)
				for x := left; x <= right; x++ {
					if got := img.RGBAAt(x, y); got != want {
						t.Errorf("%s toolbar background at (%d,%d) = %v, beside Back = %v", stage, x, y, got, want)
						return
					}
				}
				t.Logf("%s toolbar background across Back / strip / Search: #%02X%02X%02X", stage, want.R, want.G, want.B)
			}
			if tc.name == "desktop" || tc.name == "phone390" || tc.name == "phone320" {
				toolbarSurface("initial")
				saveD6TrajectoryShot(t, tt, "toolbar-surface-"+tc.name+"-"+tc.theme)
			}
			if !tc.touch || tc.width >= 360 && !large {
				back, _ := tt.Find("Back to conversation")
				before, ok := tt.Find("Tool")
				s, _ := tt.Find("Search steps")
				if !ok || before.X+before.W > s.X || before.X <= back.X+back.W {
					t.Fatalf("toolbar controls clipped: back=%+v, Tool=%+v, search=%+v", back, before, s)
				}
			}
			choose("Token")
			a := getTrajectoryAxis(tab.trajectory, trajectoryAxisToken, 1, nil)
			e := a.requests["model-02-final"]
			if e.right-e.x != 230 || math.Abs(e.split-e.x-60) > 1e-6 || a.waiting != nil {
				t.Fatalf("reported Model width/split: %+v", e)
			}
			for _, entry := range a.turns {
				for i, span := range entry.tokenSpans {
					if i > 0 && math.Abs(entry.tokenSpans[i-1].right+1-span.x) > 1e-6 {
						t.Fatalf("blocks not consecutive: %+v", span)
					}
				}
			}
			if tab.trajectoryReading.axis.measure != trajectoryAxisToken {
				t.Fatal("token menu did not switch")
			}
			if tc.name == "desktop" || tc.name == "phone390" {
				for _, req := range []struct {
					id        defs.ItemID
					name      string
					estimated bool
				}{
					{"answer-06", "actual", false}, {"reason-05", "estimated", true},
				} {
					d.selectTrajectoryRow(tab, req.id, false)
					selection := trajectorySelection{req.id, true}
					tab.trajectoryReading.selected.Set(selection)
					d.showTrajectoryDetails(tab, selection)
					tt.Advance(time.Second)
					if tt.HasText(d.t("trajectory.added.tokens")) != req.estimated {
						t.Fatalf("request %s: wrong added-token fact", req.name)
					}
					saveD6TrajectoryShot(t, tt, "token-request-"+req.name+"-"+tc.name+"-"+tc.theme)
				}
			}
			d.selectTrajectoryRow(tab, "answer-06", true)
			tt.Advance(time.Second)
			if !tt.HasText(d.t("trajectory.added.tokens")) {
				t.Fatal("missing token detail")
			}
			saveD6TrajectoryShot(t, tt, "token-token-"+tc.name+"-"+tc.theme)
			tab.trajectoryReading.detailsOpen.Set(false)
			tt.Advance(time.Second)
			choose("Equal")
			if tab.trajectoryReading.axis.measure != trajectoryAxisEqual || tab.trajectoryReading.selected.Peek().item != "answer-06" {
				t.Fatal("mode switch lost selection")
			}
			saveD6TrajectoryShot(t, tt, "token-equal-"+tc.name+"-"+tc.theme)
			choose("Duration")
			if tab.trajectoryReading.axis.measure != trajectoryAxisDuration {
				t.Fatal("duration menu did not switch")
			}
			if !tc.touch {
				if err := tt.Focus("Block length"); err != nil {
					t.Fatal(err)
				}
				tt.Key(0, ui.KeyEnter)
				tt.Advance(time.Second)
				if !tt.HasText("Equal") {
					t.Fatal("keyboard did not open menu")
				}
				tt.Key(0, ui.KeyEscape)
				tt.Advance(time.Second)
				if tt.HasText("Equal") {
					t.Fatal("Escape did not close menu")
				}
			}
			saveD6TrajectoryShot(t, tt, "token-duration-"+tc.name+"-"+tc.theme)
			if tc.width == 320 || large {
				back, _ := tt.Find("Back to conversation")
				search, _ := tt.Find("Search steps")
				before, _ := tt.Find("Tool")
				offset := tab.trajectoryReading.axis.offset
				start := ui.Point{X: search.X - 12, Y: back.Center().Y}
				end := ui.Point{X: back.X + back.W + 12, Y: start.Y}
				tt.FingerDown(start)
				tt.FingerMove(end)
				tt.FingerUp(end)
				tt.Advance(500 * time.Millisecond)
				after, ok := tt.Find("Tool")
				fixedBack, _ := tt.Find("Back to conversation")
				fixedSearch, _ := tt.Find("Search steps")
				if !ok || after.X >= before.X || after.X+after.W > search.X || fixedBack != back || fixedSearch != search || offset != tab.trajectoryReading.axis.offset {
					t.Fatalf("strip did not pan alone: Tool=%+v → %+v, ends=%+v/%+v, axis offset=%g → %g", before, after, fixedBack, fixedSearch, offset, tab.trajectoryReading.axis.offset)
				}
				saveD6TrajectoryShot(t, tt, "token-strip-scrolled-"+tc.name+"-"+tc.theme)
				if tc.width == 320 {
					toolbarSurface("scrolled")
					saveD6TrajectoryShot(t, tt, "toolbar-surface-scrolled-"+tc.name+"-"+tc.theme)
				}
			}
		})
	}
}

func TestTrajectoryTokenCorrection(t *testing.T) {
	ui.TakeTurn(t)
	for _, tail := range []bool{true, false} {
		t.Run(fmt.Sprintf("tail=%v", tail), func(t *testing.T) {
			d := testDesktop()
			d.preferences.Language = "en"
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			seedTrajectoryHistory(tab, 20)
			for _, v := range tab.items {
				if u := v.Item.ModelCallUsage; u != nil {
					u.Usage.Output = 4100
				}
			}
			turn := defs.TurnID("turn-19")
			tab.turns[turn] = defs.Turn{ID: turn, Status: defs.TurnStatusRunning}
			draft := &defs.Item{ID: "draft-new", TurnID: turn, ModelCallID: "live-token", Kind: defs.ItemMessage, Message: &defs.Message{Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: strings.Repeat("x", 400)}}}}}
			tab.items = append(tab.items, viewItem{Item: draft, Streaming: true})
			tab.trajectoryMode.Set(true)
			tab.trajectoryReading.measure.Set(trajectoryAxisToken)
			tt := ui.NewTester(d.view, 1280, 760)
			defer tt.Close()
			tt.Advance(time.Second)
			ar := &tab.trajectoryReading.axis
			back, _ := tt.Find(d.t("trajectory.back"))
			point := ui.Point{X: back.X + 250, Y: back.Y + 64}
			if !tail {
				tt.Scroll(point, -320, 0)
				tt.Advance(time.Second)
			}
			if ar.atEnd != tail {
				t.Fatalf("fixture atEnd=%v", ar.atEnd)
			}
			previous := ar.offset
			tt.Advance(time.Second)
			if ar.offset != previous {
				t.Fatal("token offset grew while waiting")
			}
			for _, want := range []int{100, 300} {
				if want > 100 {
					draft.Message.Content[0].Text.Text = strings.Repeat("x", 1200)
					tab.updateTrajectoryItem(viewItem{Item: draft, Streaming: true})
					tt.Frame()
				}
				if count := tab.trajectory.requests["live-token"].tokens; count != (trajectoryTokens{want, true}) {
					t.Fatalf("expected estimated %d, got %+v", want, count)
				}
			}
			if tail && ar.offset <= previous || !tail && ar.offset != previous {
				t.Fatalf("stream offset %g -> %g", previous, ar.offset)
			}
			draft.ModelCallUsage = &defs.TurnContextUsage{ModelCallID: "live-token", Usage: defs.TokenUsage{Input: 30000, Output: 34}}
			tab.items[len(tab.items)-1].Streaming = false
			tab.rebuildTrajectory()
			tt.Frame()
			if count := tab.trajectory.requests["live-token"].tokens; count != (trajectoryTokens{34, false}) {
				t.Fatalf("report did not correct estimate: %+v", count)
			}
			if ar.atEnd != tail || !tail && ar.offset != previous {
				t.Fatalf("correction displaced reading: atEnd=%v, %g -> %g", ar.atEnd, previous, ar.offset)
			}
		})
	}
}

func TestTrajectoryAxisTokenReview(t *testing.T) {
	for _, tc := range []struct {
		name           string
		viewport, zoom float64
		counts         [4]int
		widths         [4]float64
	}{
		{"short input does not enlarge the model", 800, 1, [4]int{1, 200, 600, 400}, [4]float64{3, 10, 30, 20}},
		{"minimum applies after enlarging", 800, 4, [4]int{1, 40, 600, 400}, [4]float64{3, 8, 120, 80}},
		{"fill before shortest reaches eight", 48, 2, [4]int{1, 40, 310, 60}, [4]float64{3, 4, 31, 6}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			turn := &trajectoryTurn{id: "t"}
			rows := []*trajectoryRow{
				{turn: turn, item: &defs.Item{ID: "input"}, kind: trajectoryUser, tokens: trajectoryTokens{count: tc.counts[0]}},
				{turn: turn, item: &defs.Item{ID: "model-row"}, kind: trajectoryReasoning},
				{turn: turn, item: &defs.Item{ID: "tool"}, kind: trajectoryTool, tokens: trajectoryTokens{count: tc.counts[2]}},
				{turn: turn, item: &defs.Item{ID: "answer-row"}, kind: trajectoryAssistant},
			}
			q := &trajectoryRequest{id: "model", first: rows[1], tokens: trajectoryTokens{count: tc.counts[1]}}
			last := &trajectoryRequest{id: "answer", first: rows[3], tokens: trajectoryTokens{count: tc.counts[3]}}
			rows[1].request, rows[2].request, rows[3].request = q, q, last
			tr := &trajectory{rows: rows, order: []*trajectoryTurn{turn}, requests: map[defs.ModelCallID]*trajectoryRequest{q.id: q, last.id: last}}
			a := getTrajectoryAxis(tr, trajectoryAxisToken, 1, nil)
			zoom := getTrajectoryZoom(a, false, tc.viewport)
			if math.Abs(zoom-tc.zoom) > .0001 {
				t.Fatalf("zoom=%v want %v", zoom, tc.zoom)
			}
			a = getTrajectoryAxis(tr, trajectoryAxisToken, zoom, a)
			for i, s := range a.tokenStorage {
				if got := (s.right - s.x) * zoom; math.Abs(got-tc.widths[i]) > .002 {
					t.Fatalf("block %d = %gpt, want %g", i, got, tc.widths[i])
				}
			}
			model := a.requests[q.id]
			left := model.x + .95*(model.right-model.x)
			if anchor := a.getAnchor(left); anchor.request != q.id || math.Abs(a.getPoint(anchor)-left) > 1e-6 {
				t.Fatalf("left edge inside Model anchored to %+v", anchor)
			}
			if !a.intersects(rows[2], model.x, left) || a.intersects(rows[3], model.x, left) {
				t.Fatal("range did not retain just the related tool")
			}
		})
	}
}

func TestTrajectoryAxisZoomOverview(t *testing.T) {
	ui.TakeTurn(t)
	if err := registerFonts(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		width float32
		touch bool
		turns int
	}{
		{"desktop", 1280, false, 100}, {"phone", 390, true, 100}, {"phone-1k", 390, true, 374}, {"phone-1000-turns", 390, true, 999}, {"phone-10k", 390, true, 3749},
	} {
		for _, measure := range []trajectoryAxisMeasure{trajectoryAxisDuration, trajectoryAxisToken, trajectoryAxisEqual} {
			if tc.turns == 999 && measure != trajectoryAxisDuration {
				continue
			}
			for _, theme := range []string{"light", "dark"} {
				if tc.turns > 100 && theme == "dark" {
					continue
				}
				label := string(measure)
				if measure == trajectoryAxisDuration {
					label = "Duration"
				}
				t.Run(tc.name+"/"+label+"/"+theme, func(t *testing.T) {
					d := testDesktop()
					d.mobilePlatform = &tc.touch
					d.preferences.Language, d.preferences.Theme = "en", theme
					openIdleConversation(d, "")
					tab := d.getSelectedSessionTab()
					seedTrajectoryHistory(tab, tc.turns)
					tab.trajectoryMode.Set(true)
					tab.trajectoryReading.measure.Set(measure)
					tt := ui.NewTester(d.view, tc.width, 760)
					defer tt.Close()
					tt.Advance(time.Second)
					if tc.turns == 100 {
						tt.SetScale(2)
					}
					trigger, ok := tt.Find("Block length")
					if !ok {
						t.Fatal("no measure trigger")
					}
					at := ui.Point{X: trigger.X + 120, Y: trigger.Center().Y + 52}
					axis := &tab.trajectoryReading.axis
					standard := getTrajectoryAxis(tab.trajectory, measure, 1, nil)
					// 跨过标准倍率后反向拉回，仍在同一内容附近。
					tt.Pinch(at, .99)
					old := axis.offset
					tt.Pinch(at, 1.02)
					tt.Pinch(at, 1/1.02)
					if math.Abs(axis.offset-old) > 1 {
						t.Fatalf("crossing 1× moved %gpt", axis.offset-old)
					}
					var repeat [160]time.Duration
					if tc.turns > 100 {
						for i := range repeat {
							factor := float32(1.07)
							if i%12 >= 6 {
								factor = 1 / factor
							}
							now := time.Now()
							tt.Pinch(at, factor)
							repeat[i] = time.Since(now)
						}
						slices.Sort(repeat[:])
						t.Logf("%d rows; pinch P95=%s", len(tab.trajectory.rows), repeat[151])
					}
					if tc.turns == 100 && tc.name == "desktop" && label == "Token" && theme == "light" {
						tt.Pinch(at, float32(.5/axis.zoom))
						saveD6TrajectoryShot(t, tt, "zoom-overview-half")
					}
					for range 16 {
						tt.Pinch(at, .5)
					}
					wantWidth := float64(tc.width) - 56
					if !tc.touch {
						wantWidth -= 600
					}
					if axis.offset > 1 || math.Abs(standard.width*axis.zoom-wantWidth) > 1 {
						t.Fatalf("full axis not fitted: x=%g zoom=%g content=%g", axis.offset, axis.zoom, standard.width*axis.zoom)
					}
					before := axis.zoom
					tt.Pinch(at, .5)
					if axis.zoom != before {
						t.Fatal("zoom moved below fit")
					}
					if tc.turns == 100 {
						saveD6TrajectoryShot(t, tt, "zoom-overview-"+tc.name+"-"+label+"-"+theme)
						if tc.touch {
							tt.Resize(780, 760)
							if got := standard.width * axis.zoom; math.Abs(got-724) > 1 || axis.offset != 0 {
								t.Fatalf("wider viewport must fit immediately: content %gpt, offset %gpt, want 724pt and 0", got, axis.offset)
							}
							before := axis.zoom
							tt.Pinch(at, .5)
							if axis.zoom != before {
								t.Fatal("pinching after widening jumped to a different zoom")
							}
						}
					}
					if tc.turns > 100 {
						for i := range repeat {
							now := time.Now()
							tt.Scroll(at, 0, 2)
							repeat[i] = time.Since(now)
						}
						slices.Sort(repeat[:])
						t.Logf("fit: axis wheel P95=%s", repeat[151])
						for i := range repeat {
							now := time.Now()
							tt.Pinch(at, 1.01)
							tt.Pinch(at, 1/1.01)
							repeat[i] = (time.Since(now)) / 2
						}
						slices.Sort(repeat[:])
						t.Logf("fit: alternating pinch repaint P95=%s", repeat[151])
						if tc.turns == 999 {
							tt.SetScale(2)
							const turn defs.TurnID = "overview-live"
							tab.turns[turn] = defs.Turn{ID: turn, Status: defs.TurnStatusRunning}
							base := tab.items[len(tab.items)-1].Item.UpdatedAt + 1000
							item := &defs.Item{ID: "overview-user", TurnID: turn, Kind: defs.ItemMessage, UpdatedAt: base, Message: &defs.Message{From: &defs.Address{Kind: defs.IdentityUser}}}
							tab.mergeSavedItems([]runtimeprotocol.LoggedItem{{Ordinal: storage.Ordinal(len(tab.items) + 1), Item: item}}, true)
							tab.applyItemChange(&runtimeclient.ItemChanged{Type: agent.AgentEventItemStarted, Item: &defs.Item{ID: "overview-think", TurnID: turn, ModelCallID: "overview-request", Kind: defs.ItemReasoning, Reasoning: &defs.Reasoning{}}})
							tt.Frame()
							for range 8 {
								tt.Pinch(at, .5)
							}
							clock := tab.trajectory.requests["overview-request"].clock
							frames := make([]time.Duration, 0, 20)
							for i := 0; i < 12000 && len(frames) < cap(frames); i++ {
								before := clock.elapsed
								now := time.Now()
								tt.Frame()
								if clock.elapsed > before {
									frames = append(frames, time.Since(now))
								}
							}
							if len(frames) < cap(frames) {
								t.Fatalf("live model only repainted %d times in the overview", len(frames))
							}
							slices.Sort(frames)
							t.Logf("1000 turns at minimum: live growth frame P95=%s (%d repaint frames)", frames[(len(frames)*95+99)/100-1], len(frames))
						}
					}
				})
			}
		}
	}
}

func TestTrajectoryAxisTokenReviewShots(t *testing.T) {
	ui.TakeTurn(t)
	if err := registerFonts(); err != nil {
		t.Fatal(err)
	}
	d := testDesktop()
	d.preferences.Language, d.preferences.Theme = "en", "light"
	openIdleConversation(d, "")
	tab := d.getSelectedSessionTab()
	seedTrajectoryHistory(tab, 3)
	for _, v := range tab.items {
		switch v.Item.ID {
		case "user-02":
			v.Item.Message.Content = replaceDraftText(nil, "中")
		case "call-02":
			v.Item.ModelCallUsage = &defs.TurnContextUsage{ModelCallID: "model-02", InputThroughItemID: "user-02", Usage: defs.TokenUsage{Input: 10800, Output: 200}}
		case "answer-02":
			v.Item.ModelCallUsage = &defs.TurnContextUsage{ModelCallID: "model-02-final", InputThroughItemID: "result-02", Usage: defs.TokenUsage{Input: 11600, Output: 400}}
		}
	}
	tab.items = tab.items[len(tab.items)-5:]
	tab.trajectoryMode.Set(true)
	tab.trajectoryReading.measure.Set(trajectoryAxisToken)
	tt := ui.NewTester(d.view, 1280, 740)
	defer tt.Close()
	tt.Advance(time.Second)
	tt.SetScale(2)
	if tab.trajectoryReading.axis.zoom != 1 {
		t.Fatalf("small Input expanded token axis: %g", tab.trajectoryReading.axis.zoom)
	}
	saveD6TrajectoryShot(t, tt, "token-review-auto")
	trigger, _ := tt.Find("Block length")
	a := getTrajectoryAxis(tab.trajectory, trajectoryAxisToken, 1, nil)
	model := a.requests["model-02"]
	back, _ := tt.Find("Back to conversation")
	from := ui.Point{X: back.X + 52 + float32(model.x) + 1, Y: trigger.Center().Y + 48}
	to := ui.Point{X: from.X + float32(model.right-model.x) - 2, Y: from.Y}
	tt.Press(from, 0)
	tt.MoveTo(to)
	tt.Release(to)
	tt.MoveTo(ui.Point{X: trigger.X, Y: trigger.Y})
	tt.Advance(time.Second)
	if tab.trajectoryReading.axis.span[0] == (trajectoryAxisPoint{}) || tab.trajectory.axisDimmed(tab.trajectory.byItem["call-02"]) || !tab.trajectory.axisDimmed(tab.trajectory.byItem["answer-02"]) {
		t.Fatal("actual range did not retain the related tool")
	}
	saveD6TrajectoryShot(t, tt, "token-review-range")
}
