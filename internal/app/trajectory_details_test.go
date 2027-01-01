package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/agent"
	"github.com/VaalaCat/openvaala/pkg/agent/agent_context"
	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/storage"
)

func TestTrajectoryDetailsAndLocate(t *testing.T) {
	ui.TakeTurn(t)
	if err := registerFonts(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name            string
		w               float32
		touch           bool
		theme, language string
	}{{"desktop", 1880, false, "light", "en"}, {"narrow", 1090, false, "light", "en"}, {"phone", 390, true, "light", "en"}, {"desktop-dark", 1880, false, "dark", "en"}, {"narrow-dark", 1090, false, "dark", "en"}, {"phone-dark", 390, true, "dark", "en"}, {"desktop-zh", 1880, false, "light", "zh-CN"}, {"phone-zh", 390, true, "light", "zh-CN"}} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = &tc.touch
			d.preferences.Language = tc.language
			d.preferences.Theme = tc.theme
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			seedTrajectoryHistory(tab, 39)
			longText := "Trace fixture user 38" + strings.Repeat(" mmnnoo", 90)
			for _, v := range tab.items {
				if v.Item.ID == "user-38" {
					v.Item.Message.Content[0].Text.Text = longText
					break
				}
			}
			tab.sessionDetails = &conversation.SessionDetails{Tools: []defs.ToolDefinition{{Name: "read_file", Description: "Read a range of lines.", InputSchema: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}}}`)}}}
			tab.contextUsage = &runtime.SessionContextUsage{Window: 32000, ThresholdTokens: 25600, NextRequest: runtime.ContextUsage{Tokens: 10240, Source: runtime.ContextUsageSourceActual}, SystemTokens: 896, ToolTokens: 6110, LastRequest: &runtime.LastRequestUsage{Model: defs.ModelRef{ProviderID: "local", ModelID: "default"}, Usage: defs.TokenUsage{Input: 10240, CacheRead: 7680, Output: 212}}, Items: []agent_context.ItemTokens{{ItemID: "user-38", Tokens: 1700, Category: agent_context.ContextCategoryUserInput}, {ItemID: "answer-38", Tokens: 450, Category: agent_context.ContextCategoryAssistantText}, {ItemID: "result-38", Tokens: 214, Category: agent_context.ContextCategoryToolResult}, {ItemID: "reason-38", Tokens: 721, Category: agent_context.ContextCategoryReasoning}, {ItemID: "older-entry", Tokens: 55, Category: agent_context.ContextCategoryUserInput}}}
			tab.composer.draft = &conversationDraft{Content: replaceDraftText(nil, "unsent draft stays")}
			tt := ui.NewTester(d.view, tc.w, 844)
			defer tt.Close()
			tt.Advance(time.Second)
			draw := func(suffix string) {
				if dir := os.Getenv("OV_NATIVE_TRAJ_SHOTS"); dir != "" {
					name := "final-" + tc.name + "-" + suffix
					if strings.HasPrefix(suffix, "right-wrap-") || strings.HasPrefix(suffix, "tabs-") {
						name = suffix + "-" + tc.name
					}
					f, e := os.Create(dir + "/" + name + ".png")
					if e != nil {
						t.Fatal(e)
					}
					defer f.Close()
					tt.SetScale(2)
					if e = png.Encode(f, tt.Image()); e != nil {
						t.Fatal(e)
					}
				}
			}
			bounds, ok := tt.Find(d.t("message"))
			if !ok {
				t.Fatal(tt.Texts())
			}
			tt.SetScale(2)
			before := tt.Image()
			draw("conversation")
			tab.trajectoryMode.Set(true)
			tt.Advance(time.Second)
			after := tt.Image()
			// 从输入框实际文字行顶部往下，比较整块中栏，不选内部的局部像素。
			x1, x2 := 0, int(tc.w*2)
			if !tc.touch {
				x1, x2 = 480, x2-720
			}
			box := image.Rect(x1, int(bounds.Y*2), x2, before.Bounds().Max.Y-60)
			for y := box.Min.Y; y < box.Max.Y; y++ {
				for x := box.Min.X; x < box.Max.X; x++ {
					if before.At(x, y) != after.At(x, y) {
						t.Fatalf("输入区像素在 (%d,%d) 不同：%v -> %v", x, y, before.At(x, y), after.At(x, y))
					}
				}
			}

			if !tc.touch {
				d.openPanel(panelContext)
				tt.Advance(time.Second)
				draw("context")
				if err := tt.Click(d.t("context.messages")); err != nil {
					t.Fatal(err)
				}
			}
			if !tc.touch && tc.w >= 1880 {
				if !tt.HasText("73%") || !tt.HasText(d.t("trajectory.cache.short")) {
					t.Fatal(tt.Texts())
				}
			}
			draw("default")
			if !tc.touch && tc.w >= 1880 {
				d.selectTrajectoryRow(tab, "call-38", true)
				tt.Advance(time.Second)
				draw("tool")
				if err := tt.Click(d.t(trajectoryResult)); err != nil {
					t.Fatal(err, tt.Texts())
				}
				tt.Advance(time.Second)
				if !tt.HasText("Read the project notes.") {
					t.Fatal(tt.Texts())
				}
				draw("tool-result")
				if err := tt.Click(d.t(trajectoryOverview)); err != nil {
					t.Fatal(err)
				}
				tt.Advance(time.Second)
			}

			if err := tt.Click(trajectoryExcerpt(longText, 320)); err != nil {
				t.Fatal(err, tt.Texts())
			}
			tt.Advance(time.Second)
			if !tt.HasText(d.t("trajectory.turn.summary")) {
				t.Fatal("详情未打开", tt.Texts())
			}
			overview, tabOK := tt.Find(d.t(trajectoryOverview))
			status, statusOK := tt.Find(d.t("trajectory.status"))
			summary, summaryOK := tt.Find(d.t("trajectory.turn.summary"))
			completed, completedOK := tt.Find(d.t("trajectory.complete"))
			if !tabOK || !statusOK || !summaryOK || overview.X != status.X || status.X != summary.X || tc.touch && status.X != 16 {
				t.Fatalf("tabs, facts and heading must share a left edge: %v %v %v", overview, status, summary)
			}
			draw("details")
			draw("tabs-overview")
			checkSurface := func() {}
			if tc.touch {
				c := d.getAppearance(tc.theme == "dark").Colors.Raised
				want := color.RGBA{R: c.R, G: c.G, B: c.B, A: c.A}
				checkSurface = func() {
					t.Helper()
					img := tt.Image()
					if got := img.RGBAAt(20, 1476); got != want {
						t.Fatalf("drawer background = %v, want %v", got, want)
					}
					if got := img.RGBAAt(0, 712); got == want {
						t.Fatal("drawer background fills the top corner before the curve ends")
					}
				}
			}
			checkSurface()
			trajectoryClick(t, tt, "JSON")
			checkSurface()
			draw("details-json")
			img := tt.Image()
			copyBounds, ok := tt.Find(d.t("copy.json"))
			if !ok {
				t.Fatal(tt.Texts())
			}
			var closeBounds ui.Rect
			for _, node := range tt.AccessAll() {
				r := node.Bounds
				if node.Role == ui.RoleButton && node.Name == d.t("close") && r.W > 0 && r.Y < copyBounds.Y && r.Y > closeBounds.Y && r.X+r.W >= copyBounds.X {
					closeBounds = r
				}
			}
			if closeBounds.W == 0 {
				t.Fatal("missing detail close button", tt.Texts())
			}
			iconEdge := func(r ui.Rect, right bool) int {
				t.Helper()
				x0, x1 := int(r.X*2), int((r.X+r.W)*2)
				y := int(r.Center().Y * 2)
				bg := img.RGBAAt(x1-1, y-13)
				for i := 0; i < x1-x0; i++ {
					x := x0 + i
					if right {
						x = x1 - 1 - i
					}
					for yy := y - 13; yy <= y+13; yy++ {
						if delta := int(img.RGBAAt(x, yy).R) - int(bg.R); delta > 30 || delta < -30 {
							return x
						}
					}
				}
				t.Fatal("missing visible icon", r)
				return 0
			}
			closeEnd, copyEnd := iconEdge(closeBounds, true), iconEdge(copyBounds, true)
			if delta := closeEnd - copyEnd; delta < -1 || delta > 1 || tc.touch && (closeEnd < img.Bounds().Max.X-34 || closeEnd > img.Bounds().Max.X-32) {
				t.Fatalf("close and copy icon right edges (2×): %d and %d", closeEnd, copyEnd)
			}
			if !completedOK || (completed.X+completed.W)*2 > float32(closeEnd+2) {
				t.Fatalf("overview fact ends outside the right guide: %v", completed)
			}
			if root, ok := tt.Find("Collapse node"); !ok || iconEdge(root, false) < int(status.X*2)-1 || iconEdge(root, false) > int(status.X*2)+1 {
				t.Fatalf("JSON root arrow is outside the left guide: %v, want %v", root, status.X)
			}
			trajectoryClick(t, tt, "Expand all")
			draw("right-wrap-off")
			trajectoryClick(t, tt, "Wrap lines")
			draw("right-wrap-on")
			draw("tabs-json")
			// 在长字符串所在的 JSON 正文中找绿色笔画，不把工具栏或面板边线算进去。
			img = tt.Image()
			var textEnd int
			for y := int((copyBounds.Y + copyBounds.H) * 2); y < img.Bounds().Max.Y-10; y++ {
				for x := closeEnd - 80; x < closeEnd+30; x++ {
					c := img.RGBAAt(x, y)
					if int(c.G)-int(c.R) > 14 && int(c.G)-int(c.B) > 14 {
						textEnd = max(textEnd, x)
					}
				}
			}
			if textEnd == 0 || textEnd > closeEnd+1 {
				t.Fatalf("wrapped JSON text ends at %d, want within the 16pt guide at %d (2×)", textEnd, closeEnd)
			}
			trajectoryClick(t, tt, d.t(trajectoryPreview))
			draw("tabs-preview")
			getBodyText := func() (ui.Rect, bool) {
				for _, n := range tt.AccessAll() {
					if n.Name == longText && n.Bounds.X >= status.X-16 && n.Bounds.X*2 < float32(closeEnd) && n.Bounds.Y > overview.Y+overview.H {
						return n.Bounds, true
					}
				}
				return ui.Rect{}, false
			}
			if r, ok := getBodyText(); !ok || r.X != status.X || (r.X+r.W)*2 > float32(closeEnd+2) {
				t.Fatalf("preview outside the detail guides: %v, left=%v right=%v", r, status.X, float32(closeEnd)/2)
			}
			trajectoryClick(t, tt, d.t(trajectorySource))
			draw("tabs-source")
			img = tt.Image()
			sourceCopy, ok := tt.Find("Copy output")
			if !ok {
				t.Fatal("missing source copy button")
			}
			if end := iconEdge(sourceCopy, true); end < closeEnd-1 || end > closeEnd+1 {
				t.Fatalf("source copy button is not aligned with close: %v", sourceCopy)
			}
			if r, ok := getBodyText(); !ok || r.X != status.X || (r.X+r.W)*2 > float32(closeEnd+2) {
				t.Fatalf("source outside the detail guides: %v, left=%v right=%v", r, status.X, float32(closeEnd)/2)
			}
			trajectoryClick(t, tt, "Copy output")
			if tt.Clipboard() != longText {
				t.Fatal("copying source changed the text")
			}
			trajectoryClick(t, tt, d.t(trajectoryOverview))
			if err := tt.Click(d.t("trajectory.in.conversation")); err != nil {
				t.Fatal(err, tt.Texts())
			}
			if tab.trajectoryMode.Peek() {
				t.Fatal("抽屉退场之前应已切到对话")
			}
			if tc.touch {
				draw("closing")
			}
			tt.Advance(time.Second)
			if tab.itemLocation.Peek() != (sessionItemLocation{}) || !tt.HasText("Trace fixture user 38") || tt.HasText(d.t("trajectory.turn.summary")) {
				t.Fatal(tt.Texts())
			}
		})
	}
}

func TestTrajectoryDetailsLocationFallback(t *testing.T) {
	for _, tc := range []struct {
		call defs.ModelCallID
		want int
	}{{"shared", 1}, {"hidden", 0}} {
		items := []viewItem{{Item: &defs.Item{ID: "user", TurnID: "turn"}}, {Item: &defs.Item{ID: "answer", TurnID: "turn", ModelCallID: "shared"}}, {Item: &defs.Item{ID: "hidden", TurnID: "turn", ModelCallID: tc.call}}}
		rows := []messageRow{{Index: 0, turn: "turn", view: items[0]}, {Index: 1, turn: "turn", view: items[1]}}
		if row, loaded := getLocatedMessageRow(rows, items, sessionItemLocation{item: "hidden"}); row != tc.want || !loaded {
			t.Fatalf("%s => %d %v", tc.call, row, loaded)
		}
	}
}

func TestTrajectoryTouchDrawerDismiss(t *testing.T) {
	ui.TakeTurn(t)
	for _, theme := range []string{"light", "dark"} {
		for _, way := range []string{"jump", "close", "swipe", "mask"} {
			t.Run(theme+"/"+way, func(t *testing.T) {
				d := testDesktop()
				touch := true
				d.mobilePlatform = &touch
				d.preferences.Theme = theme
				d.preferences.Language = "en"
				openIdleConversation(d, "")
				tab := d.getSelectedSessionTab()
				seedTrajectoryHistory(tab, 39)
				tab.trajectoryMode.Set(true)
				tt := ui.NewTester(d.view, 390, 844)
				defer tt.Close()
				tt.Advance(time.Second)
				trajectoryClick(t, tt, "Trace fixture user 38")
				if !tt.HasText(d.t("trajectory.turn.summary")) {
					t.Fatal(tt.Texts())
				}
				saveTrajectoryShot(t, tt, "drawer-"+theme+"-"+way+"-open")
				switch way {
				case "jump":
					trajectoryClick(t, tt, d.t("trajectory.in.conversation"))
				case "close":
					trajectoryClick(t, tt, d.t("close"))
				case "mask":
					tt.FingerDown(ui.Point{X: 200, Y: 150})
					tt.FingerUp(ui.Point{X: 200, Y: 150})
					tt.Advance(time.Second)
				case "swipe":
					r, ok := tt.Find(d.t("trajectory.in.conversation"))
					if !ok {
						t.Fatal(tt.Texts())
					}
					p := ui.Point{X: 195, Y: r.Y - 8}
					tt.FingerDown(p)
					for range 6 {
						p.Y += 55
						tt.FingerMove(p)
					}
					tt.FingerUp(p)
					tt.Advance(time.Second)
				}
				if tt.HasText(d.t("trajectory.turn.summary")) || tab.trajectoryMode.Peek() == (way == "jump") {
					t.Fatal(tt.Texts())
				}
				saveTrajectoryShot(t, tt, "drawer-"+theme+"-"+way+"-closed")
			})
		}
	}
}

func trajectoryClick(t *testing.T, view *ui.Tester, label string) {
	t.Helper()
	if err := view.Click(label); err != nil {
		t.Fatal(err, view.Texts())
	}
	view.Advance(time.Second)
}

func saveTrajectoryShot(t *testing.T, view *ui.Tester, name string) {
	t.Helper()
	if dir := os.Getenv("OV_NATIVE_TRAJ_SHOTS"); dir != "" {
		f, err := os.Create(dir + "/verify-" + name + ".png")
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		view.SetScale(2)
		if err = png.Encode(f, view.Image()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTrajectoryDetailsLiveAndReplacement(t *testing.T) {
	ui.TakeTurn(t)
	for _, touch := range []bool{false, true} {
		d := testDesktop()
		d.mobilePlatform = &touch
		d.preferences.Language = "en"
		openIdleConversation(d, "")
		tab := d.getSelectedSessionTab()
		seedTrajectoryHistory(tab, 39)
		tab.trajectoryMode.Set(true)
		w := float32(1880)
		if touch {
			w = 390
		}
		view := ui.NewTester(d.view, w, 844)
		view.Advance(time.Second)
		item := &defs.Item{ID: "draft-live", TurnID: "live", Kind: defs.ItemMessage, Message: &defs.Message{Content: replaceDraftText(nil, "Probe draft")}}
		tab.applyItemChange(&runtimeclient.ItemChanged{Item: item})
		view.Advance(time.Second)
		trajectoryClick(t, view, "Probe draft")
		tab.applyItemChange(&runtimeclient.ItemChanged{TurnID: "live", Delta: &agent.AgentItemDelta{Text: " sentinel"}})
		view.Advance(time.Second)
		n := 0
		for _, v := range view.Texts() {
			if v == "Probe draft sentinel" {
				n++
			}
		}
		if n < 2 {
			t.Fatal("expected updated row and excerpt", n, view.Texts())
		}
		tab.applyItemChange(&runtimeclient.ItemChanged{TurnID: "live", Type: agent.AgentEventItemInterrupted})
		view.Advance(time.Second)
		if view.HasText("Overview") {
			t.Fatal("discarded draft retained details", view.Texts())
		}
		trajectoryClick(t, view, "Trace fixture user 38")
		trajectoryClick(t, view, d.t(trajectorySource))
		tab.items = tab.items[:10]
		tab.rebuildTrajectory()
		tab.itemsChanged.Notify()
		view.Advance(time.Second)
		if view.HasText("Overview") {
			t.Fatal("replacement retained details", view.Texts())
		}
		view.Close()
	}
}

type trajectoryLocationClient struct {
	runtimeclient.Client
	old   []runtimeprotocol.LoggedItem
	reads int
	fail  bool
}

func (c *trajectoryLocationClient) ListItems(_ context.Context, r *runtimeclient.ListItemsRequest) (runtimeclient.ListItemsResult, error) {
	c.reads++
	if c.fail {
		c.fail = false
		return runtimeclient.ListItemsResult{}, errors.New("Earlier records temporarily unavailable")
	}
	return runtimeclient.ListItemsResult{Items: c.old}, nil
}
func (c *trajectoryLocationClient) GetTurns(context.Context, *runtimeclient.GetTurnsRequest) ([]defs.Turn, error) {
	return nil, nil
}
func (c *trajectoryLocationClient) GetSessionDetails(context.Context, defs.ConversationID, defs.SessionID) (conversation.SessionDetails, error) {
	return conversation.SessionDetails{}, nil
}

func TestTrajectoryBidirectionalLocation(t *testing.T) {
	ui.TakeTurn(t)
	for _, device := range []struct {
		name  string
		w     float32
		touch bool
	}{{"desktop", 1440, false}, {"phone", 390, true}} {
		for _, far := range []bool{false, true} {
			for _, kind := range []struct {
				name    string
				id      defs.ItemID
				message string
			}{{"User", "user-02", "Trace fixture user 02"}, {"Reasoning", "reason-02", "Thinking complete"}, {"Tool", "call-02", "readme.txt"}, {"Assistant", "answer-02", "Answer 02:"}, {"Encrypted", "encrypted", "Trace fixture user 02"}} {
				t.Run(fmt.Sprintf("%s/%s/far=%t", device.name, kind.name, far), func(t *testing.T) {
					d := testDesktop()
					d.mobilePlatform = &device.touch
					d.preferences.Language = "en"
					openIdleConversation(d, "")
					d.preferences.ProcessAggregation.Tools = false
					d.preferences.ProcessAggregation.Reasoning = false
					tab := d.getSelectedSessionTab()
					seedTrajectoryHistory(tab, 39)
					encrypted := viewItem{Ordinal: 9, Item: &defs.Item{ID: "encrypted", TurnID: "turn-02", Kind: defs.ItemReasoning, Reasoning: &defs.Reasoning{Encrypted: "opaque fixture"}}}
					// 第 3 轮保留完整模型请求，把仅密文思考插在请求结尾之前。
					ix := slices.IndexFunc(tab.items, func(v viewItem) bool { return v.Item.ID == "answer-02" })
					encrypted.Item.ModelCallID = tab.items[ix].Item.ModelCallID
					encrypted.Item.UpdatedAt = tab.items[ix].Item.UpdatedAt - 100
					tab.items = slices.Insert(tab.items, ix, encrypted)
					for i := range tab.items {
						tab.items[i].Ordinal = storage.Ordinal(i + 1)
					}
					old := tab.items[:ix+2]
					cl := &trajectoryLocationClient{fail: far}
					for _, v := range old {
						cl.old = append(cl.old, runtimeprotocol.LoggedItem{Ordinal: v.Ordinal, Item: v.Item})
					}
					win := &testUpdateWindow{updates: make(chan func(), 16)}
					d.window, d.client = win, cl
					tab.readingCtx = t.Context()
					tab.sessionDetails = &conversation.SessionDetails{}
					if far {
						tab.itemCursor = old[len(old)-1].Ordinal + 1
						tab.items = tab.items[len(old):]
					}
					tab.trajectoryMode.Set(true)
					view := ui.NewTester(d.view, device.w, 844)
					defer view.Close()
					view.Advance(time.Second)
					if far && kind.name == "User" {
						// 对话读不到尚未加载的记录，使用 Context 来源的同一定位入口。
						tab.trajectoryMode.Set(false)
						d.locateSessionItem(tab, kind.id)
						view.Frame()
						d.tasks.Wait()
						win.dispatch()
						view.Advance(time.Second)
						saveTrajectoryShot(t, view, "history-retry-"+device.name)
						trajectoryClick(t, view, d.t("retry"))
						d.tasks.Wait()
						win.dispatch()
						view.Advance(time.Second)
						if !view.HasText(kind.message) || cl.reads != 2 {
							t.Fatal(cl.reads, view.Texts())
						}
						d.showTrajectory(tab)
						view.Advance(time.Second)
					} else if far {
						// 调试允许保留来自远处的 Item ID，翻页失败后重新定位。
						tab.inspectedItem = string(kind.id)
						tab.inspectionChanged.Notify()
						d.openPanel(panelDebug)
						view.Advance(time.Second)
						trajectoryClick(t, view, d.t("trajectory.in.trajectory"))
						d.tasks.Wait()
						win.dispatch()
						view.Advance(time.Second)
						if tab.historyError == nil {
							t.Fatal("failure missing")
						}
						// 历史行在虚拟列表顶部，时间轴的较早入口可从当前视口重试。
						trajectoryClick(t, view, d.t("retry"))
						d.tasks.Wait()
						win.dispatch()
						view.Advance(time.Second)
						if cl.reads != 2 || tab.trajectoryReading.selected.Peek().item != kind.id {
							t.Fatal(cl.reads, view.Texts())
						}
					}
					d.selectTrajectoryRow(tab, kind.id, true)
					view.Advance(time.Second)
					trajectoryClick(t, view, d.t("trajectory.in.conversation"))
					if tab.trajectoryMode.Peek() || tab.itemLocation.Peek() != (sessionItemLocation{}) || !view.HasText(kind.message) {
						t.Fatal(view.Texts())
					}
					tab.inspectedItem = string(kind.id)
					tab.inspectionChanged.Notify()
					d.openPanel(panelDebug)
					view.Advance(time.Second)
					trajectoryClick(t, view, d.t("trajectory.in.trajectory"))
					if !tab.trajectoryMode.Peek() || tab.trajectoryReading.selected.Peek().item != kind.id {
						t.Fatal(view.Texts())
					}
					if kind.name == "Encrypted" {
						saveTrajectoryShot(t, view, fmt.Sprintf("locate-%s-encrypted-%t", device.name, far))
					}
				})
			}
		}
	}
}

// TestTrajectoryDetailsStatus 区分模型请求与其触发的工具；运行中的钩子和中断也不写成完成。
func TestTrajectoryDetailsStatus(t *testing.T) {
	ui.TakeTurn(t)
	d := testDesktop()
	d.preferences.Language = "en"
	openIdleConversation(d, "")
	tab := d.getSelectedSessionTab()
	seedTrajectoryHistory(tab, 39)
	tab.sessionDetails = &conversation.SessionDetails{}
	turn := tab.turns["turn-38"]
	turn.Model.Ref = defs.ModelRef{ProviderID: "test", ModelID: "status-model"}
	turn.Status = defs.TurnStatusInterrupted
	tab.turns[turn.ID] = turn
	// 先由模型直接发工具，模型自身结束成功，工具失败。
	tab.items = slices.DeleteFunc(tab.items, func(v viewItem) bool {
		return v.Item.ID == "reason-38" || v.Item.ID == "call-38" || v.Item.ID == "result-38"
	})
	for _, v := range tab.items {
		if v.Item.HookRun != nil {
			v.Item.HookRun.Status = defs.HookRunRunning
			v.Item.HookRun.CompletedAt = 0
		}
	}
	for i, kind := range []defs.ItemKind{defs.ItemEncryptedReasoningRejected, defs.ItemTurnInterrupted} {
		tab.items = append(tab.items, viewItem{Item: &defs.Item{ID: defs.ItemID(kind), Kind: kind, TurnID: turn.ID, UpdatedAt: 1786505459900 + int64(i)*1000}, Ordinal: storage.Ordinal(len(tab.items) + 1)})
	}
	tab.turns["only-interrupted"] = defs.Turn{ID: "only-interrupted", Status: defs.TurnStatusInterrupted}
	tab.turnIDs = append([]defs.TurnID{"only-interrupted"}, tab.turnIDs...)
	for _, item := range []*defs.Item{
		{ID: "only-user", Kind: defs.ItemMessage, TurnID: "only-interrupted", UpdatedAt: 1786505461900, Message: &defs.Message{From: &defs.Address{Kind: defs.IdentityUser}, Content: replaceDraftText(nil, "Cancel this run")}},
		{ID: "only-stop", Kind: defs.ItemTurnInterrupted, TurnID: "only-interrupted", UpdatedAt: 1786505462300},
	} {
		tab.items = append(tab.items, viewItem{Item: item, Ordinal: storage.Ordinal(len(tab.items) + 1)})
	}
	tab.trajectoryMode.Set(true)
	view := ui.NewTester(d.view, 1880, 844)
	defer view.Close()
	view.Advance(time.Second)
	for _, tc := range []struct {
		id                defs.ItemID
		link              bool
		status, text      string
		summary, duration string
		failures          string
		folded            [2]string
	}{
		{"bad-call", false, "Failed", "missing.txt not found", "", "", "", [2]string{}},
		{"bad-call", true, "Completed", "status-model", "", "", "", [2]string{}},
		{"model-error", true, "Failed", "Model overloaded", "", "", "", [2]string{}},
		{"hook", false, "Interrupted", "", "", "", "", [2]string{}},
		{"encrypted_reasoning_rejected", false, "Failed", "", "reasoning.rejected", "Failed 1.0s", "", [2]string{}},
		{"turn_interrupted", false, "Interrupted", "", "process.interrupted", "1.0s", "", [2]string{}},
		{"only-user", false, "Interrupted", "", "", "", "0", [2]string{"", "Interrupted"}},
		{"user-38", false, "Interrupted", "", "", "", "3", [2]string{"Requests × 3   Tool × 1", "Interrupted   Failed × 3"}},
	} {
		t.Run(string(tc.id)+tc.status, func(t *testing.T) {
			if tc.summary != "" {
				tab.trajectoryReading.query.Set(d.t(tc.summary))
				view.Advance(time.Second)
				matches := "1 matches"
				if tc.id == "turn_interrupted" {
					matches = "2 matches"
				}
				if !view.HasExactText(matches) || !view.HasExactText(tc.duration) || tc.id == "turn_interrupted" && view.HasExactText("Failed 1.0s") {
					t.Fatal(view.Texts())
				}
			}
			d.selectTrajectoryRow(tab, tc.id, true)
			view.Advance(time.Second)
			if tc.link {
				source, ok := view.Find(d.t("source"))
				if !ok {
					t.Fatal(view.Texts())
				}
				view.ClickAt(ui.Point{X: source.X + source.W + 40, Y: source.Center().Y})
				view.Advance(time.Second)
			}
			label, _ := view.Find(d.t("trajectory.status"))
			if !slices.ContainsFunc(view.AccessAll(), func(n ui.AccessInfo) bool {
				delta := n.Bounds.Center().Y - label.Center().Y
				return n.Name == tc.status && n.Bounds.X > label.X && delta >= -4 && delta <= 4
			}) || tc.text != "" && !slices.ContainsFunc(view.Texts(), func(s string) bool { return strings.Contains(s, tc.text) }) {
				t.Fatal(view.Texts())
			}
			if tc.failures != "" {
				failureLabel, _ := view.Find(d.t("trajectory.failed"))
				if !slices.ContainsFunc(view.AccessAll(), func(n ui.AccessInfo) bool {
					delta := n.Bounds.Center().Y - failureLabel.Center().Y
					return n.Name == tc.failures && n.Bounds.X > failureLabel.X && delta >= -4 && delta <= 4
				}) {
					t.Fatal("wrong failure count in turn summary", view.Texts())
				}
				tab.trajectoryReading.folds.Set([3]bool{true})
				view.Advance(time.Second)
				status, ok := view.Find(tc.folded[1])
				if !ok {
					t.Fatal("wrong collapsed status", view.Texts())
				}
				if tc.folded[0] != "" {
					counts, ok := view.Find(tc.folded[0])
					if !ok || counts.Y != status.Y || counts.X+counts.W > status.X {
						t.Fatal("collapsed counts must precede status on the same line", counts, status, view.Texts())
					}
				}
				tab.trajectoryReading.folds.Set([3]bool{})
			}
		})
	}
}
