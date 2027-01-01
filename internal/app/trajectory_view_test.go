package app

import (
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"math"
	"os"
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

func TestTrajectoryReadingSwitch(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name  string
		width float32
		touch bool
	}{{"desktop", 1180, false}, {"phone", 390, true}} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = &tc.touch
			d.preferences.Language = "en"
			d.preferences.Theme = "light"
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			seedTrajectoryHistory(tab, 39)
			draft := &conversationDraft{Content: replaceDraftText(nil, "unsent draft stays")}
			tab.composer.draft = draft
			tt := ui.NewTester(d.view, tc.width, 740)
			defer tt.Close()
			tt.Advance(time.Second)
			d.openPanel(panelContext)
			tt.Advance(time.Second)
			if err := tt.Click(d.t("trajectory.title")); err != nil {
				t.Fatal(err, tt.Texts())
			}
			tt.Advance(time.Second)
			if tab.trajectory == nil || !tt.HasText("Answer 38:") || tt.HasText("Answer 00:") {
				t.Fatal("轨迹没有从底部打开", tt.Texts())
			}
			if tab.composer.draft != draft || !tt.HasText("unsent draft stays") {
				t.Fatal("输入区重建或草稿丢失", tt.Texts())
			}
			if dir := os.Getenv("OV_NATIVE_TRAJ_SHOTS"); dir != "" {
				f, e := os.Create(dir + "/step3-" + tc.name + ".png")
				if e != nil {
					t.Fatal(e)
				}
				defer f.Close()
				tt.SetScale(2)
				if e = png.Encode(f, tt.Image()); e != nil {
					t.Fatal(e)
				}
			}
			if tc.touch {
				r, ok := tt.Find("Duration")
				if !ok {
					t.Fatal(tt.Texts())
				}
				axisY := r.Center().Y + 50
				before := tab.trajectoryReading.axis.offset
				from, to := ui.Point{X: 140, Y: axisY}, ui.Point{X: 365, Y: axisY}
				tt.FingerDown(from)
				tt.FingerMove(ui.Point{X: 190, Y: axisY})
				tt.FingerMove(to)
				tt.FingerUp(to)
				tt.Advance(time.Second)
				if tab.trajectoryReading.axis.offset >= before || tt.HasText("Conversations") {
					t.Fatal("时间轴横拖未独占", before, tab.trajectoryReading.axis.offset, tt.Texts())
				}
			}
			if err := tt.Click(d.t("trajectory.back")); err != nil {
				t.Fatal(err, tt.Texts())
			}
			tt.Advance(time.Second)
			if tab.trajectory != nil || tab.composer.draft != draft {
				t.Fatal("返回后仍在维护轨迹或草稿丢失")
			}
		})
	}
}

// seedTrajectoryHistory 使用与网页验收相同的消息、文件读取和思考样例。
func seedTrajectoryHistory(tab *sessionTab, count int) {
	text := func(v string) []*defs.Content {
		return []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: v}}}
	}
	for i := range count {
		n := fmt.Sprintf("%02d", i)
		turn := defs.TurnID("turn-" + n)
		req := defs.ModelCallID("model-" + n)
		at := int64(1786505000000) + 12000*int64(i)
		tab.turnIDs = append([]defs.TurnID{turn}, tab.turnIDs...)
		tab.turns[turn] = defs.Turn{ID: turn, Status: defs.TurnStatusCompleted}
		add := func(v *defs.Item, ms int64) {
			v.TurnID = turn
			v.UpdatedAt = at + ms
			tab.items = append(tab.items, viewItem{Item: v, Ordinal: storage.Ordinal(len(tab.items) + 1)})
		}
		add(&defs.Item{ID: defs.ItemID("user-" + n), Kind: defs.ItemMessage, Message: &defs.Message{From: &defs.Address{Kind: defs.IdentityUser}, Content: text("Trace fixture user " + n)}}, 100)
		if i%3 == 2 {
			add(&defs.Item{ID: defs.ItemID("reason-" + n), ModelCallID: req, Kind: defs.ItemReasoning, Reasoning: &defs.Reasoning{Summary: []string{"Reason " + n + ": details for the verified trace history"}, Status: defs.ReasoningCompleted}}, 650)
			add(&defs.Item{ID: defs.ItemID("call-" + n), ModelCallID: req, Kind: defs.ItemToolCall, ToolCall: &defs.ToolCall{CallID: "call-" + n, Name: "read_file", Arguments: `{"path":"readme.txt"}`}}, 1100)
			add(&defs.Item{ID: defs.ItemID("result-" + n), Kind: defs.ItemToolResult, ToolResult: &defs.ToolResult{CallID: "call-" + n, Executor: "local", Content: json.RawMessage(`{"content":"Read the project notes.\nOpen readme.txt for the fixture."}`)}}, 1900)
			if i == 38 {
				add(&defs.Item{ID: "bad-call", ModelCallID: req, Kind: defs.ItemToolCall, ToolCall: &defs.ToolCall{CallID: "bad-call", Name: "read_file", Arguments: `{"path":"missing.txt"}`}}, 1950)
				add(&defs.Item{ID: "bad-result", Kind: defs.ItemToolResult, ToolResult: &defs.ToolResult{CallID: "bad-call", Executor: "local", Error: &defs.ToolError{Code: "not_found", Message: "missing.txt not found"}}}, 2030)
				add(&defs.Item{ID: "hook", Kind: defs.ItemHookRun, HookRun: &defs.HookRun{Event: "PostToolUse", Handler: "print working directory", StartedAt: at + 2040, CompletedAt: at + 2070}}, 2070)
				add(&defs.Item{ID: "agent-message", Kind: defs.ItemMessage, Message: &defs.Message{From: &defs.Address{Kind: defs.IdentityAgent}, AgentSender: &defs.AgentSender{TaskName: "Review"}, Content: text("Review completed")}}, 2200)
				add(&defs.Item{ID: "model-error", ModelCallID: req + "-retry", Kind: defs.ItemModelError, ModelError: &defs.ModelError{Message: "Model overloaded"}}, 2400)
			}
			req += "-final"
		}
		add(&defs.Item{ID: defs.ItemID("answer-" + n), ModelCallID: req, Kind: defs.ItemMessage, Message: &defs.Message{Content: text("Answer " + n + ": " + strings.Repeat("Words for layout with selectable reference content and enough height. ", 6))}, ModelCallUsage: &defs.TurnContextUsage{ModelCallID: req, Usage: defs.TokenUsage{Input: 10241 + i*10, CacheRead: 7680, Output: 212}}}, 2900)
	}
}

// TestTrajectoryFrameTiming 用实挂列表记录输入和画帧成本；只在手动性能验收时运行。
func TestTrajectoryFrameTiming(t *testing.T) {
	if os.Getenv("OV_NATIVE_TRAJ_PERF") == "" {
		t.Skip("manual native frame timing")
	}
	ui.TakeTurn(t)
	if err := registerFonts(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		w     float32
		touch bool
	}{{"desktop", 1440, false}, {"phone", 390, true}} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = &tc.touch
			d.preferences.Language = "en"
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			seedTrajectoryHistory(tab, 3750)
			tab.trajectoryMode.Set(true)
			view := ui.NewTester(d.view, tc.w, 844)
			defer view.Close()
			view.Advance(time.Second)
			p := ui.Point{X: tc.w / 2, Y: 430}
			first := tab.trajectoryReading.axis.offset
			samples := make([]time.Duration, 240)
			if tc.touch {
				view.FingerDown(p)
				view.FingerMove(ui.Point{X: p.X, Y: p.Y + 30})
			}
			for i := range samples {
				start := time.Now()
				if tc.touch {
					view.FingerMove(ui.Point{X: p.X, Y: p.Y + 30 + float32(i%32)*6})
					view.Frame()
				} else {
					view.Scroll(p, 0, -32)
				}
				samples[i] = time.Since(start)
				if tc.touch && i%32 == 31 {
					view.FingerUp(ui.Point{X: p.X, Y: p.Y + 216})
					view.FingerDown(p)
					view.FingerMove(ui.Point{X: p.X, Y: p.Y + 30})
				}
			}
			if tc.touch {
				view.FingerUp(p)
			}
			if tab.trajectoryReading.axis.offset == first {
				t.Fatal("list did not scroll")
			}
			slices.Sort(samples)
			t.Logf("%d rows / %d frames; median=%s p95=%s worst=%s", len(tab.trajectory.rows), len(samples), samples[120], samples[228], samples[239])
		})
	}
	for _, n := range []int{100, 10000} {
		for _, mode := range []bool{false, true} {
			t.Run(fmt.Sprintf("delta/%d/visible=%t", n, mode), func(t *testing.T) {
				d := testDesktop()
				d.preferences.Language = "en"
				openIdleConversation(d, "")
				tab := d.getSelectedSessionTab()
				seedTrajectoryHistory(tab, n*3/8)
				item := &defs.Item{ID: "perf-draft", TurnID: "perf-turn", Kind: defs.ItemMessage, Message: &defs.Message{Content: replaceDraftText(nil, "Streaming")}}
				tab.applyItemChange(&runtimeclient.ItemChanged{Item: item})
				tab.trajectoryMode.Set(mode)
				view := ui.NewTester(d.view, 1180, 740)
				defer view.Close()
				view.Advance(time.Second)
				delta := &runtimeclient.ItemChanged{TurnID: item.TurnID, Delta: &agent.AgentItemDelta{Text: "x"}}
				samples := make([]time.Duration, 200)
				for i := range samples {
					start := time.Now()
					tab.applyItemChange(delta)
					view.Frame()
					samples[i] = time.Since(start)
				}
				slices.Sort(samples)
				t.Logf("%d items / %d frames; median=%s p95=%s worst=%s", len(tab.items), len(samples), samples[100], samples[190], samples[199])
			})
		}
	}
}

func TestTrajectoryFollowAndSearch(t *testing.T) {
	ui.TakeTurn(t)
	d := testDesktop()
	d.preferences.Language = "en"
	openIdleConversation(d, "")
	tab := d.getSelectedSessionTab()
	seedTrajectoryHistory(tab, 100)
	tab.trajectoryMode.Set(true)
	tt := ui.NewTester(d.view, 1880, 844)
	defer tt.Close()
	tt.Advance(time.Second)
	header, _ := tt.Find("Duration")
	axis := ui.Point{X: 800, Y: header.Center().Y + 48}
	body := ui.Point{X: 800, Y: 420}
	send := func(i int) {
		title := fmt.Sprintf("live line %d", i)
		id := defs.ItemID(title)
		tab.applyItemChange(&runtimeclient.ItemChanged{ItemIndex: i, Item: &defs.Item{ID: id, TurnID: defs.TurnID(id), UpdatedAt: 1786506500000 + int64(i)*500, Kind: defs.ItemMessage, Message: &defs.Message{Content: replaceDraftText(nil, title)}, ModelCallID: defs.ModelCallID(id)}})
		tab.itemsChanged.Notify()
		tt.Advance(time.Second)
	}
	tt.Scroll(axis, -450, 0)
	tt.Advance(time.Second)
	before := tab.trajectoryReading.axis.offset
	send(1)
	if !tt.HasText("live line 1") || tab.trajectoryReading.axis.offset != before {
		t.Fatal("manual axis pan or list follow lost", before, tab.trajectoryReading.axis.offset, tt.Texts())
	}
	tt.Scroll(body, 0, -580)
	tt.Advance(time.Second)
	send(2)
	if tt.HasText("live line 2") {
		t.Fatal("list jumped while reading earlier rows")
	}
	trajectoryClick(t, tt, "Jump to latest")
	if !tt.HasText("live line 2") {
		t.Fatal(tt.Texts())
	}
	send(3)
	if !tt.HasText("live line 3") {
		t.Fatal(tt.Texts())
	}
	saveTrajectoryShot(t, tt, "following")
	trajectoryClick(t, tt, d.t("trajectory.back"))
	send(4)
	if tab.trajectory != nil {
		t.Fatal("hidden trajectory is still mounted")
	}
	d.showTrajectory(tab)
	tt.Advance(time.Second)
	if !tt.HasText("live line 4") {
		t.Fatal(tt.Texts())
	}
	if err := tt.Focus(d.t("trajectory.search")); err != nil {
		t.Fatal(err, tt.Texts())
	}
	tt.Type("Trace fixture user 9")
	tt.Advance(time.Second)
	trajectoryClick(t, tt, "Trace fixture user 99")
	if !tt.HasText("10 matches") {
		t.Fatal("search should survive picking a match", tt.Texts())
	}
	saveTrajectoryShot(t, tt, "search")
}

func TestTrajectoryToolListSummary(t *testing.T) {
	ui.TakeTurn(t)
	if err := registerFonts(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name               string
		width              float32
		mobile, showResult bool
	}{
		{"wide", 1440, false, true}, {"narrow", 1260, false, true}, {"phone", 390, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = &tc.mobile
			d.preferences.Language, d.preferences.Theme = "en", "light"
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			const turn defs.TurnID = "sample"
			tab.turnIDs = []defs.TurnID{turn}
			tab.turns[turn] = defs.Turn{ID: turn, Status: defs.TurnStatusCompleted}
			for i, fixture := range []struct {
				command, output string
				failed          bool
			}{
				{"echo ready", "ready", false},
				{"sleep 1; echo bg-replay", "Command running in background with ID: " + strings.Repeat("background-job ", 18), false},
				{"printf '" + strings.Repeat("detailed command ", 16) + "'", "short-tail", false},
				{"printf '" + strings.Repeat("command words ", 18) + "'", "long-result " + strings.Repeat("more output ", 18), false},
				{"printf colored", "color\x1b[31mprobe\x1b[0m\r\nnext line", false},
				{"echo failed; exit 7", "fixture command failed", true},
				{"echo waiting", "", false},
			} {
				id := fmt.Sprintf("tool-%d", i)
				raw, _ := json.Marshal(fixture.output)
				args, _ := json.Marshal(map[string]string{"command": fixture.command})
				at := int64(1786505000000 + i*1000)
				call := &defs.Item{ID: defs.ItemID(id), Kind: defs.ItemToolCall, TurnID: turn, UpdatedAt: at, ToolCall: &defs.ToolCall{CallID: id, Name: "bash", Arguments: string(args)}}
				result := &defs.Item{ID: defs.ItemID(id + "-result"), Kind: defs.ItemToolResult, TurnID: turn, UpdatedAt: at + 900, ToolResult: &defs.ToolResult{CallID: id, Content: raw}}
				if fixture.failed {
					result.ToolResult.Error = &defs.ToolError{Message: fixture.output}
				}
				tab.items = append(tab.items, viewItem{Item: call, Ordinal: storage.Ordinal(2*i + 1)}, viewItem{Item: result, Ordinal: storage.Ordinal(2*i + 2)})
			}
			tab.trajectoryMode.Set(true)
			tt := ui.NewTester(d.view, tc.width, 620)
			defer tt.Close()
			tt.SetScale(2)
			tt.Advance(time.Second)
			if got := tt.HasText("colorprobe next line"); got != tc.showResult {
				t.Errorf("color-free summary shown=%v, want %v; texts %q", got, tc.showResult, tt.Texts())
			}
			if !tt.HasText("sleep 1; echo bg-replay") || tt.HasText("short-tail") != tc.showResult || tt.HasText("long-result") != tc.showResult {
				t.Errorf("command or result layout wrong: %q", tt.Texts())
			}
			saveD6TrajectoryShot(t, tt, "tool-list-"+tc.name)
			tab.trajectoryReading.query.Set("colorprobe next line")
			tt.Advance(time.Second)
			if !tt.HasText("printf colored") || tt.HasText("echo ready") {
				t.Fatal("search did not isolate clean output", tt.Texts())
			}
		})
	}
}

func TestTrajectoryReadingPositions(t *testing.T) {
	ui.TakeTurn(t)
	for _, screen := range []struct {
		width float32
		touch bool
	}{{1440, false}, {390, true}} {
		t.Run(fmt.Sprint(screen.width), func(t *testing.T) {
			d := testDesktop()
			d.preferences.Language = "en"
			d.mobilePlatform = &screen.touch
			openIdleConversation(d, "")
			first := d.workspace
			main := d.getSelectedSessionTab()
			seedTrajectoryHistory(main, 55)
			d.openSessionTab(first, first.layout, "review")
			sub := d.getSelectedSessionTab()
			sub.readingReady = true
			seedTrajectoryHistory(sub, 26)
			d.openSessionTab(first, first.layout, "root")
			record := defs.Conversation{ID: "other", RootSessionID: "other-root", Title: "Other conversation"}
			other := newDesktopConversation(readingTarget{server: first.server, ConversationID: record.ID, SessionID: record.RootSessionID}, record)
			otherRoot := other.getRootSessionTab()
			otherRoot.readingReady = true
			seedTrajectoryHistory(otherRoot, 9)
			view := ui.NewTester(d.view, screen.width, 844)
			defer view.Close()
			view.Advance(time.Second)
			p := ui.Point{X: screen.width / 2, Y: 420}
			scroll := func() {
				if screen.touch {
					view.FingerDown(p)
					view.FingerMove(ui.Point{X: p.X, Y: p.Y + 130})
					view.FingerMove(ui.Point{X: p.X, Y: p.Y + 230})
					view.FingerUp(ui.Point{X: p.X, Y: p.Y + 230})
				} else {
					view.Scroll(p, 0, -1000)
				}
				view.Advance(3 * time.Second)
			}
			enter := func() {
				d.openPanel(panelContext)
				view.Advance(time.Second)
				trajectoryClick(t, view, d.t("trajectory.title"))
			}
			firstUser := func() string {
				for _, text := range view.Texts() {
					if strings.HasPrefix(text, "Trace fixture user ") {
						return text
					}
				}
				t.Fatal(view.Texts())
				return ""
			}
			scroll()
			conversation := firstUser()
			enter()
			scroll()
			trajectory := firstUser()
			if conversation == "Trace fixture user 54" || trajectory == "Trace fixture user 54" {
				t.Fatal(conversation, trajectory)
			}
			d.openSessionTab(first, first.layout, "review")
			view.Advance(time.Second)
			enter()
			scroll()
			review := firstUser()
			switchTo := func(w *desktopConversation) { d.displayConversation(w, w.server); view.Advance(time.Second) }
			switchTo(other)
			switchTo(first)
			if got := firstUser(); got != review {
				t.Fatal("subsession trajectory", review, got)
			}
			d.openSessionTab(first, first.layout, "root")
			view.Advance(time.Second)
			if got := firstUser(); got != trajectory {
				t.Fatal("main trajectory", trajectory, got)
			}
			trajectoryClick(t, view, d.t("trajectory.back"))
			if got := firstUser(); got != conversation {
				t.Fatal("main conversation", conversation, got)
			}
			enter()
			if got := firstUser(); got != trajectory {
				t.Fatal("restored trajectory", trajectory, got)
			}
			saveTrajectoryShot(t, view, fmt.Sprintf("reading-position-%g", screen.width))
		})
	}
}

// TestTrajectoryFoldToggle 展开后的折叠组在开关重新打开时再次折叠。
func TestTrajectoryFoldToggle(t *testing.T) {
	ui.TakeTurn(t)
	d := testDesktop()
	d.preferences.Language = "en"
	openIdleConversation(d, "")
	tab := d.getSelectedSessionTab()
	seedTrajectoryHistory(tab, 3)
	tab.trajectoryMode.Set(true)
	view := ui.NewTester(d.view, 1440, 844)
	defer view.Close()
	view.Advance(time.Second)
	trajectoryClick(t, view, "Reasoning")
	if view.HasText("Reason 02:") {
		t.Fatal("Reasoning was not folded", view.Texts())
	}
	trajectoryClick(t, view, "Reasoning × 1")
	if !view.HasText("Reason 02:") {
		t.Fatal("Reasoning did not expand", view.Texts())
	}
	trajectoryClick(t, view, "Reasoning")
	trajectoryClick(t, view, "Reasoning")
	if view.HasText("Reason 02:") || !view.HasText("Reasoning × 1") {
		t.Fatal("Old expansion survived toggling", view.Texts())
	}
}

func TestTrajectoryListLoadEarlier(t *testing.T) {
	ui.TakeTurn(t)
	if err := registerFonts(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, theme        string
		touch, short, fail bool
		key                ui.Key
		search             string
		continuePull, hold bool
	}{
		{name: "desktop", theme: "light", fail: true},
		{name: "desktop", theme: "dark", key: ui.KeyHome},
		{name: "short", theme: "light", short: true},
		{name: "phone", theme: "light", touch: true},
		{name: "phone", theme: "dark", touch: true, fail: true},
		{name: "short-phone", theme: "light", touch: true, short: true},
		{name: "search-phone", theme: "light", touch: true, search: "Trace fixture user 36"},
		{name: "follow-phone", theme: "dark", touch: true, continuePull: true},
		{name: "held-phone", theme: "dark", touch: true, continuePull: true, hold: true},
	} {
		t.Run(tc.name+"/"+tc.theme, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = &tc.touch
			d.preferences.Theme = tc.theme
			d.preferences.Language = "en"
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			seedTrajectoryHistory(tab, 80)
			all := tab.items
			seam := 105
			if tc.short {
				seam = len(all) - 2
			}
			var page []runtimeprotocol.LoggedItem
			for _, v := range all[seam-50 : seam] {
				page = append(page, runtimeprotocol.LoggedItem{Ordinal: v.Ordinal, Item: v.Item})
			}
			cl := &trajectoryPullClient{trajectoryLocationClient: trajectoryLocationClient{old: page, fail: tc.fail}, hasEarlier: tc.continuePull}
			win := &testUpdateWindow{updates: make(chan func(), 32)}
			d.window, d.client = win, cl
			tab.workspace.server.client = cl
			tab.readingCtx = t.Context()
			tab.items = slices.Clone(all[seam:])
			tab.itemCursor = tab.items[0].Ordinal
			tab.trajectoryMode.Set(true)
			tab.trajectoryReading.query.Set(tc.search)
			width := float32(1280)
			if tc.touch {
				width = 390
			}
			tt := ui.NewTester(d.view, width, 760)
			defer tt.Close()
			tt.Advance(time.Second)
			back, _ := tt.Find(d.t("trajectory.back"))
			target := ui.Point{X: back.X + 169, Y: back.Y + 168}
			if tc.continuePull {
				checkTrajectoryPullTravel(t, tt, d, tab, win, target, tc.hold)
				cl.hasEarlier = false
				cl.old = nil
				for _, v := range all[seam-100 : seam-50] {
					cl.old = append(cl.old, runtimeprotocol.LoggedItem{Ordinal: v.Ordinal, Item: v.Item})
				}
			}
			if tc.touch {
				for range 16 {
					tt.FingerDown(target)
					end := ui.Point{X: target.X, Y: target.Y + 510}
					tt.FingerMove(end)
					tt.FingerUp(end)
					tt.Advance(400 * time.Millisecond)
					if tab.historyLoading {
						break
					}
				}
			} else if tc.key != ui.KeyUnknown {
				tt.ClickAt(target)
				tt.Key(0, tc.key)
				tt.Advance(time.Second)
			} else {
				tt.Scroll(target, 0, -5000)
				tt.Advance(200 * time.Millisecond)
			}
			if !tab.historyLoading {
				t.Fatal("did not request previous page", tt.Texts())
			}
			if tc.touch && tt.HasText(d.t("loading")) {
				t.Fatal("pull-to-refresh duplicated the loading text")
			}
			if !tc.short {
				saveD6TrajectoryShot(t, tt, "earlier-"+tc.name+"-"+tc.theme)
			}
			d.tasks.Wait()
			win.dispatch()
			tt.Advance(time.Second)
			if tc.fail {
				if tab.historyError == nil {
					t.Fatal("request did not fail in place")
				}
				trajectoryClick(t, tt, "Retry: Earlier records temporarily unavailable")
				d.tasks.Wait()
				win.dispatch()
				tt.Advance(time.Second)
			}
			if tc.fail && tt.HasText("Retry: Earlier records temporarily unavailable") {
				t.Fatal("retry row survived a successful request")
			}
			if tab.historyError != nil || tab.historyLoading || len(tab.items) != len(all)-seam+50*(1+boolInt(tc.continuePull)) || cl.reads != 1+boolInt(tc.fail)+boolInt(tc.continuePull) {
				t.Fatalf("pagination complete: reads=%d items=%d err=%v", cl.reads, len(tab.items), tab.historyError)
			}
		})
	}
}

func saveD6TrajectoryShot(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	if dir := os.Getenv("OV_NATIVE_TRAJ_D6_SHOTS"); dir != "" {
		f, err := os.Create(dir + "/d6-" + name + ".png")
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}
}

type trajectoryPullClient struct {
	trajectoryLocationClient
	hasEarlier bool
}

func (c *trajectoryPullClient) ListItems(ctx context.Context, req *runtimeclient.ListItemsRequest) (runtimeclient.ListItemsResult, error) {
	page, err := c.trajectoryLocationClient.ListItems(ctx, req)
	if err == nil && c.hasEarlier {
		page.NextCursor = page.Items[0].Ordinal
	}
	return page, err
}

// checkTrajectoryPullTravel 逐帧核对下拉补页与仍在回弹时接上的拖动。
func checkTrajectoryPullTravel(t *testing.T, tt *ui.Tester, d *Desktop, tab *sessionTab, win *testUpdateWindow, p ui.Point, hold bool) {
	t.Helper()
	tt.Scroll(p, 0, -20000)
	tt.Advance(time.Second)
	if !tt.HasText("Trace fixture user 36") {
		t.Fatal("top not visible", tt.Texts())
	}
	track := func() map[string]float32 {
		ys := map[string]float32{}
		for _, s := range tt.Texts() {
			if strings.HasPrefix(s, "Trace fixture user ") {
				r, ok := tt.Find(s)
				if ok {
					ys[s] = r.Y
				}
			}
		}
		return ys
	}
	assertTravel := func(stage string, from, to map[string]float32, want float32) {
		for s, y := range from {
			if z, ok := to[s]; ok && y > 180 && y < 650 {
				if math.Abs(float64(z-y-want)) > 1 {
					t.Errorf("%s: %q moved %.1fpt, want %.1fpt", stage, s, z-y, want)
				}
				return
			}
		}
		t.Errorf("%s: no row stayed in the viewport", stage)
	}
	// 时间轴自己的入口仍在；列表不能再出现同名的入口。
	if len(slices.DeleteFunc(tt.Texts(), func(text string) bool { return text != d.t("trajectory.earlier") })) > 1 {
		t.Error("phone list includes the desktop load row")
	}
	if !hold {
		saveD6TrajectoryShot(t, tt, "pull-d-top")
	}
	atTop := track()
	tt.FingerDown(p)
	for i := 1; i <= 8; i++ {
		tt.Advance(16 * time.Millisecond)
		tt.FingerMove(ui.Point{X: p.X, Y: p.Y + float32(i)*38})
	}
	const firstUser = "Trace fixture user 36"
	if moved := track()[firstUser] - atTop[firstUser]; moved <= 0 || moved >= 296 {
		t.Errorf("pull at the top moved %.1fpt, want elastic travel less than 296pt", moved)
	}
	if !hold {
		saveD6TrajectoryShot(t, tt, "pull-d-drag")
	}
	tt.FingerUp(ui.Point{X: p.X, Y: p.Y + 304})
	if !tab.historyLoading {
		t.Fatal("no load", tt.Texts())
	}
	d.tasks.Wait()
	tt.Advance(200 * time.Millisecond)
	if !hold {
		saveD6TrajectoryShot(t, tt, "pull-d-loading")
	}
	if hold {
		tt.FingerDown(p)
		tt.Advance(16 * time.Millisecond)
		tt.FingerMove(ui.Point{X: p.X, Y: p.Y + 20})
	}
	before := track()
	win.dispatch()
	tt.Frame()
	assertTravel("first frame with the new page", before, track(), 0)
	saveD6TrajectoryShot(t, tt, fmt.Sprintf("pull-d-page-%v", hold))
	if !hold {
		tt.Advance(16 * time.Millisecond)
		saveD6TrajectoryShot(t, tt, "pull-d-rebound")
	}
	if hold {
		prev := track()
		for i := 2; i <= 5; i++ {
			tt.Advance(16 * time.Millisecond)
			tt.FingerMove(ui.Point{X: p.X, Y: p.Y + float32(i)*20})
			now := track()
			assertTravel(fmt.Sprintf("held / frame %d", i), prev, now, 20)
			prev = now
		}
		tt.FingerUp(ui.Point{X: p.X, Y: p.Y + 100})
		tt.Advance(16 * time.Millisecond)
		if travel := track()["Trace fixture user 36"] - prev["Trace fixture user 36"]; travel <= 0 {
			t.Errorf("a moving finger released with no continuing scroll: %.1fpt", travel)
		}
	}
	for i := 0; i < 5; i++ {
		prev := track()
		tt.FingerDown(p)
		for j := 1; j <= 4; j++ {
			tt.Advance(16 * time.Millisecond)
			tt.FingerMove(ui.Point{X: p.X, Y: p.Y + float32(j)*16})
			now := track()
			want := float32(16)
			if j == 1 {
				want = 8 // 首帧先跨过手势识别距离。
			}
			assertTravel(fmt.Sprintf("drag %d / frame %d", i, j), prev, now, want)
			if !hold && i == 0 && j == 2 {
				saveD6TrajectoryShot(t, tt, "pull-d-follow-drag")
			}
			prev = now
		}
		tt.Advance(220 * time.Millisecond)
		tt.FingerUp(ui.Point{X: p.X, Y: p.Y + 64})
		tt.Advance(32 * time.Millisecond)
		assertTravel(fmt.Sprintf("drag %d / released", i), prev, track(), 0)
		if !hold && i == 0 {
			saveD6TrajectoryShot(t, tt, "pull-d-follow-release")
		}
	}
	saveD6TrajectoryShot(t, tt, fmt.Sprintf("pull-d-end-%v", hold))
}
