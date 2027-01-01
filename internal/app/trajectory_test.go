package app

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/agent"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/storage"
)

func TestTrajectoryAssembly(t *testing.T) {
	for _, resultTime := range []int64{0, 2700} {
		t.Run(fmt.Sprint(resultTime), func(t *testing.T) {
			tab := &sessionTab{}
			records := []*defs.Item{
				{ID: "user", TurnID: "t", Kind: defs.ItemMessage, UpdatedAt: 100, Message: &defs.Message{From: &defs.Address{Kind: defs.IdentityUser}}},
				{ID: "think", TurnID: "t", ModelCallID: "model", Kind: defs.ItemReasoning, UpdatedAt: 1100, Reasoning: &defs.Reasoning{}},
				{ID: "bash", TurnID: "t", ModelCallID: "model", Kind: defs.ItemToolCall, UpdatedAt: 1500, ToolCall: &defs.ToolCall{CallID: "call", Name: "bash"}},
				{ID: "usage", TurnID: "t", Kind: defs.ItemModelCallResult, UpdatedAt: 1600, ModelCallUsage: &defs.TurnContextUsage{ModelCallID: "model", Usage: defs.TokenUsage{Input: 100}}},
			}
			for i, v := range records {
				tab.items = append(tab.items, viewItem{Item: v, Ordinal: storage.Ordinal(i + 1)})
			}
			tab.trajectory = &trajectory{}
			tab.rebuildTrajectory()
			result := &defs.Item{ID: "result", TurnID: "t", UpdatedAt: resultTime, Kind: defs.ItemToolResult, ToolResult: &defs.ToolResult{CallID: "call", Content: json.RawMessage(`{"exit_code":1,"output":"failed"}`)}}
			tab.mergeSavedItems([]runtimeprotocol.LoggedItem{{Ordinal: 5, Item: result}}, true)
			tr := tab.trajectory
			r := tr.requests["model"]
			row := tr.byItem["bash"]
			if len(tr.rows) != 3 || r.start != 100 || r.thinkingEnd != 1100 || r.end != 1500 || r.usage.Input != 100 || tr.byItem["result"] != row || !row.failed || row.end != resultTime {
				t.Fatalf("rows=%d row=%+v request=%+v", len(tr.rows), row, r)
			}
		})
	}
}

func TestTrajectoryDraft(t *testing.T) {
	for _, visible := range []bool{false, true} {
		t.Run(fmt.Sprint(visible), func(t *testing.T) {
			tab := &sessionTab{}
			if visible {
				tab.trajectory = &trajectory{}
				tab.rebuildTrajectory()
			}
			tab.applyItemChange(&runtimeclient.ItemChanged{Item: &defs.Item{ID: "draft", TurnID: "turn", Kind: defs.ItemToolCall, ToolCall: &defs.ToolCall{CallID: "call"}}})
			tab.applyItemChange(&runtimeclient.ItemChanged{TurnID: "turn", Delta: &agent.AgentItemDelta{Arguments: `{"x":0}`}})
			if !visible {
				if tab.trajectory != nil {
					t.Fatal("轨迹未开不应构建")
				}
				return
			}
			row := tab.trajectory.byItem["draft"]
			if row == nil || row.item.ToolCall.Arguments != `{"x":0}` {
				t.Fatal(row)
			}
			tab.applyItemChange(&runtimeclient.ItemChanged{TurnID: "turn", Type: agent.AgentEventItemInterrupted})
			if len(tab.trajectory.rows) != 0 {
				t.Fatal("被丢弃的草稿不能保留")
			}
		})
	}
}

func BenchmarkTrajectoryDelta(b *testing.B) {
	for _, n := range []int{100, 10000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			for _, visible := range []bool{true, false} {
				b.Run(fmt.Sprint(visible), func(b *testing.B) {
					tab := &sessionTab{}
					for i := range n {
						tab.items = append(tab.items, viewItem{Ordinal: storage.Ordinal(i + 1), Item: &defs.Item{ID: defs.ItemID(fmt.Sprint(i)), TurnID: "turn", Kind: defs.ItemContextSummary}})
					}
					draft := &defs.Item{ID: "draft", TurnID: "turn", Kind: defs.ItemMessage, Message: &defs.Message{Content: []*defs.Content{{Text: &defs.TextContent{}}}}}
					tab.items = append(tab.items, viewItem{Item: draft, Streaming: true})
					if visible {
						tab.trajectory = &trajectory{}
						tab.rebuildTrajectory()
					}
					delta := &runtimeclient.ItemChanged{TurnID: "turn", Delta: &agent.AgentItemDelta{Text: "x"}}
					b.ReportAllocs()
					b.ResetTimer()
					for range b.N {
						draft.Message.Content[0].Text.Text = ""
						tab.applyItemChange(delta)
					}
				})
			}
		})
	}
}

func TestTrajectoryTokenBatches(t *testing.T) {
	for _, tc := range []struct {
		name, boundary               string
		input                        int
		first, reset, image, missing bool
		orphan                       bool
		wantA, wantB                 int
		estimated                    bool
	}{
		{name: "single exact", boundary: "ra", input: 170, wantA: 50},
		{name: "fallback boundary", input: 170, wantA: 10, wantB: 40, estimated: true},
		{name: "first request", boundary: "ra", first: true, wantA: 1, wantB: 4, estimated: true},
		{name: "compressed", boundary: "rb", input: 170, reset: true, wantA: 1, wantB: 4, estimated: true},
		{name: "negative", boundary: "rb", input: 119, wantA: 1, wantB: 4, estimated: true},
		{name: "external", boundary: "rb", missing: true, wantA: 1, wantB: 4, estimated: true},
		{name: "tool without a request", boundary: "rb", missing: true, orphan: true, wantA: 2, wantB: 4, estimated: true},
		{name: "single image", boundary: "ra", image: true, input: 170, wantA: 50},
		{name: "image beside text", boundary: "rb", image: true, input: 170, wantB: 50, estimated: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tab := &sessionTab{trajectory: &trajectory{}}
			add := func(i defs.Item) { i.TurnID = "t"; tab.items = append(tab.items, viewItem{Item: &i}) }
			add(defs.Item{ID: "u", Kind: defs.ItemMessage, Message: &defs.Message{From: &defs.Address{Kind: defs.IdentityUser}}})
			for _, id := range []string{"a", "b"} {
				request, args := defs.ModelCallID("first"), "abcd"
				if id == "a" && tc.orphan {
					request, args = "", "{}"
				}
				add(defs.Item{ID: defs.ItemID(id), Kind: defs.ItemToolCall, ModelCallID: request, ToolCall: &defs.ToolCall{CallID: id, Name: "bash", Arguments: args}})
			}
			if !tc.first && !tc.missing {
				add(defs.Item{ID: "usage1", Kind: defs.ItemModelCallResult, ModelCallUsage: &defs.TurnContextUsage{ModelCallID: "first", InputThroughItemID: "u", Usage: defs.TokenUsage{Input: 100, Output: 20}}})
			}
			var resultA json.RawMessage = []byte(`"abcd"`)
			if tc.image {
				resultA = nil
			} else if tc.orphan {
				resultA = []byte(`"x"`)
			}
			add(defs.Item{ID: "ra", Kind: defs.ItemToolResult, ToolResult: &defs.ToolResult{CallID: "a", Content: resultA}})
			if tc.reset {
				add(defs.Item{ID: "summary", Kind: defs.ItemContextSummary, ContextSummary: &defs.ContextSummary{}})
			}
			add(defs.Item{ID: "rb", Kind: defs.ItemToolResult, ToolResult: &defs.ToolResult{CallID: "b", Content: []byte(`"1234567812345678"`)}})
			add(defs.Item{ID: "answer", Kind: defs.ItemMessage, ModelCallID: "second", Message: &defs.Message{Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: "漢한あカabcd"}}}}})
			if !tc.missing {
				add(defs.Item{ID: "usage2", Kind: defs.ItemModelCallResult, ModelCallUsage: &defs.TurnContextUsage{ModelCallID: "second", InputThroughItemID: defs.ItemID(tc.boundary), Usage: defs.TokenUsage{Input: tc.input, Output: 12, Reasoning: 3}}})
			}
			tab.rebuildTrajectory()
			tab.refreshTrajectoryTokens()
			a, b := tab.trajectory.byItem["a"].tokens, tab.trajectory.byItem["b"].tokens
			if tc.boundary == "ra" && tc.wantB == 0 {
				tc.wantB = 4
			}
			if a.count != tc.wantA || b.count != tc.wantB || a.count != 0 && a.estimated != tc.estimated || b.count != 0 && !b.estimated {
				t.Fatalf("a=%+v b=%+v", a, b)
			}
			if m := tab.trajectory.requests["second"].tokens; tc.missing && m != (trajectoryTokens{5, true}) || !tc.missing && m != (trajectoryTokens{12, false}) {
				t.Fatalf("model=%+v", m)
			}
		})
	}
}

func BenchmarkTrajectoryTokenLayout(b *testing.B) {
	tab := &sessionTab{trajectory: &trajectory{}, turns: make(map[defs.TurnID]defs.Turn)}
	seedTrajectoryHistory(tab, 3750)
	tab.rebuildTrajectory()
	tab.refreshTrajectoryTokens()
	b.Logf("%d steps", len(tab.trajectory.rows))
	for _, name := range []string{"switch", "stream"} {
		b.Run(name, func(b *testing.B) {
			var a *trajectoryAxis
			b.ReportAllocs()
			for b.Loop() {
				tab.trajectory.tokensDirty = true
				tab.refreshTrajectoryTokens()
				a = getTrajectoryAxis(tab.trajectory, trajectoryAxisToken, 1, a)
				if name == "switch" {
					a = nil
				}
			}
		})
	}
}
