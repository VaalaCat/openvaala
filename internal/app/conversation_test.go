package app

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/VaalaCat/mygo"
	"github.com/VaalaCat/mygo-kit"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/dao"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/session"
	"github.com/VaalaCat/openvaala/pkg/storage"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"image"
	"image/png"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestConversationStageMessageInset 检查舞台传给消息区的悬浮高度随输入区布局更新。
func TestConversationStageMessageInset(t *testing.T) {
	ui.TakeTurn(t)
	for _, test := range []struct {
		name         string
		touch, input bool
	}{
		{name: "floating", touch: true, input: true},
		{name: "docked", input: true},
		{name: "no composer", touch: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(test.touch)
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			for i := 1; i <= 50; i++ {
				m := fingerMessage(i)
				tab.items = append(tab.items, viewItem{Item: m.Item, Ordinal: m.Ordinal})
			}
			height := ui.NewSignal(float32(80))
			var composer func(func() float32)
			if test.input {
				composer = func(func() float32) { ui.Box().Label("Test composer").Style(s.Height(height)) }
			}
			var suppliedInset func() float32
			const windowHeight = 440
			tt := ui.NewTester(func() {
				d.applyAppearance()
				kit.ConversationStage(func(composerInset func() float32) {
					suppliedInset = composerInset
					d.itemsView(tab, composerInset)
				}, composer)
			}, 620, windowHeight)
			defer tt.Close()
			floating := test.input && test.touch
			if (suppliedInset != nil) != floating {
				t.Fatalf("输入区悬浮=%v，但高度读取函数是否存在=%v", floating, suppliedInset != nil)
			}
			var initialGap float32
			for i, h := range []float32{80, 144, 80} {
				height.Set(h)
				tt.Advance(time.Second)
				if floating && suppliedInset() != h {
					t.Fatalf("悬浮高度=%v，期望 %v", suppliedInset(), h)
				}
				composerTop := float32(windowHeight)
				if test.input {
					composerTop -= h
				}
				row, ok := tt.Find("entry 50")
				gap := composerTop - row.Y - row.H
				if i == 0 {
					initialGap = gap
				}
				if !ok || gap < 8 || math.Abs(float64(gap-initialGap)) > 1 {
					t.Fatalf("末条消息=%+v，输入区顶边=%g：%q", row, composerTop, tt.Texts())
				}
			}
		})
	}
}

// TestConversationSwitchKeepsActivityMoving 验证切换对话后，窗口里正在运行的活动提示仍会重绘。
func TestConversationSwitchKeepsActivityMoving(t *testing.T) {
	ui.TakeTurn(t)
	d := testDesktop()
	d.preferences.Language, d.preferences.Style, d.preferences.SidebarView = "en", "workbench", "time"
	d.timePage = &sidebarConversationPage{loaded: true, entries: []dao.ConversationListEntry{
		{Conversation: defs.Conversation{ID: "first", RootSessionID: "first-root", Title: "First conversation"}},
		{Conversation: defs.Conversation{ID: "second", RootSessionID: "second-root", Title: "Second conversation"}},
	}}
	d.runningConversations = []defs.ConversationID{"first", "second"}
	const shimmerLabel = "Persistent activity indicator"
	tester := ui.NewTester(func() {
		ui.Column().Children(func() {
			kit.Shimmer(shimmerLabel)
			d.view()
		})
	}, 1100, 720)
	for _, tc := range []struct {
		title string
		id    defs.ConversationID
	}{{"First conversation", "first"}, {"Second conversation", "second"}, {"First conversation", "first"}} {
		// 1. 点击侧栏并交付首屏，提交新打开的对话。
		if err := tester.Click(tc.title); err != nil {
			t.Fatal(err)
		}
		if d.opening == nil {
			t.Fatalf("%s did not start opening", tc.title)
		}
		firstPage := make(chan conversationFirstPage, 1)
		firstPage <- conversationFirstPage{}
		d.opening.firstPage = firstPage
		d.showOpeningPage(d.opening)
		d.navigationChanged.Notify()
		d.workspace.getRootSessionTab().optionsChanged.Notify()
		d.sidebarChanged.Notify()
		d.workspace.getRootSessionTab().optionsChanged.Notify()
		tester.Advance(120 * time.Millisecond)
		if d.workspace.record.ID != tc.id {
			t.Fatalf("%s did not open", tc.title)
		}

		// 2. 比较相邻时刻的转圈和扫光像素，并检查窗口仍请求下一帧。
		before := tester.Image()
		if !tester.FrameRequested() {
			t.Errorf("%s stopped requesting frames", tc.title)
		}
		tester.Advance(172 * time.Millisecond)
		after := tester.Image()
		for _, label := range []string{d.t("running"), shimmerLabel} {
			bounds, found := tester.Find(label)
			if !found {
				t.Fatalf("%s is missing %s", tc.title, label)
			}
			area := image.Rect(int(bounds.X), int(bounds.Y), int(bounds.X+bounds.W), int(bounds.Y+bounds.H))
			changedPixels := 0
			for y := area.Min.Y; y < area.Max.Y; y++ {
				for x := area.Min.X; x < area.Max.X; x++ {
					if before.RGBAAt(x, y) != after.RGBAAt(x, y) {
						changedPixels++
					}
				}
			}
			if changedPixels == 0 {
				t.Errorf("%s stopped animating %s", tc.title, label)
			}
		}
	}
}

type returningConversationClient struct {
	workspaceReadingClient
	items    map[defs.ConversationID][]runtimeprotocol.LoggedItem
	entries  []dao.ConversationListEntry
	requests []runtimeclient.ListItemsRequest
}

func (c *returningConversationClient) SubmitInput(ctx context.Context, req *runtimeclient.SubmitInputRequest) (defs.ItemID, error) {
	if req.Mode == session.SessionInputModeSteer && draftText(req.Content) != "OK" {
		c.operations <- "steer:" + string(req.ConversationID) + ":" + draftText(req.Content)
		return "steered", nil
	}
	return c.workspaceReadingClient.SubmitInput(ctx, req)
}

func (c *returningConversationClient) ListItems(_ context.Context, req *runtimeclient.ListItemsRequest) (runtimeclient.ListItemsResult, error) {
	c.requests = append(c.requests, *req)
	var page runtimeclient.ListItemsResult
	all := c.items[req.ConversationID]
	for i := len(all) - 1; i >= 0; i-- {
		if req.Cursor != 0 && all[i].Ordinal >= req.Cursor {
			continue
		}
		if len(page.Items) == req.Limit {
			page.NextCursor = page.Items[len(page.Items)-1].Ordinal
			break
		}
		page.Items = append(page.Items, all[i])
	}
	return page, nil
}

func (*returningConversationClient) GetTurns(context.Context, *runtimeclient.GetTurnsRequest) ([]defs.Turn, error) {
	return []defs.Turn{{ID: "previous", Status: defs.TurnStatusCompleted}, {ID: "pending", Status: defs.TurnStatusRunning}}, nil
}

func (*returningConversationClient) ListProjects(context.Context, string) ([]runtimeprotocol.Project, error) {
	return nil, nil
}

func (c *returningConversationClient) ListConversations(context.Context, *runtimeclient.ListConversationsRequest) (runtimeclient.ListConversationsResult, error) {
	return runtimeclient.ListConversationsResult{Conversations: c.entries}, nil
}

// TestEnterConversationShowsLastQuestion 进入会话时把首页中最后一次提问放在消息区顶部，补读历史时内容只随滚动移动；首页没有提问时不留屏。
func TestEnterConversationShowsLastQuestion(t *testing.T) {
	ui.TakeTurn(t)
	if err := registerFonts(); err != nil {
		t.Fatal(err)
	}
	const question = "这是最后一次提问"
	for _, tc := range []struct {
		name       string
		tools      int // 最后一轮的工具调用次数。
		paragraphs int // 最后一轮回复的段落数。
		pinned     bool
		pageStart  bool // 提问是首页第一条，补读时位置不变。
	}{
		{name: "short-reply", tools: 5, paragraphs: 1, pinned: true},
		{name: "long-reply", tools: 5, paragraphs: 40, pinned: true},
		{name: "question-at-page-start", tools: 24, paragraphs: 1, pinned: true, pageStart: true},
		{name: "question-before-first-page", tools: 60, paragraphs: 1},
	} {
		for _, touch := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/touch=%t", tc.name, touch), func(t *testing.T) {
				// 1. 历史由多个轮次组成，每轮的工具调用聚合成一行。
				var history []runtimeprotocol.LoggedItem
				add := func(item *defs.Item) {
					item.ID = defs.ItemID(fmt.Sprint("item-", len(history)+1))
					history = append(history, runtimeprotocol.LoggedItem{Ordinal: storage.Ordinal(len(history) + 1), Item: item})
				}
				addTurn := func(turn defs.TurnID, input, reply string, tools int) {
					add(&defs.Item{TurnID: turn, Kind: defs.ItemMessage, Message: &defs.Message{From: &defs.Address{Kind: defs.IdentityUser}, Content: replaceDraftText(nil, input)}})
					for i := range tools {
						call := fmt.Sprintf("%s-%d", turn, i)
						add(&defs.Item{TurnID: turn, ModelCallID: "tools", Kind: defs.ItemToolCall, ToolCall: &defs.ToolCall{CallID: call, Name: "read_file", Arguments: `{"path":"README.md"}`, Status: defs.ToolCallReady}})
						add(&defs.Item{TurnID: turn, Kind: defs.ItemToolResult, ToolResult: &defs.ToolResult{CallID: call}})
					}
					add(&defs.Item{TurnID: turn, ModelCallID: "reply", Kind: defs.ItemMessage, Message: &defs.Message{Content: replaceDraftText(nil, reply)}})
				}
				for i := range 30 {
					addTurn(defs.TurnID(fmt.Sprint("turn-", i)), fmt.Sprintf("较早提问 %d", i), fmt.Sprintf("较早回复 %d", i), 3)
				}
				addTurn("last", question, strings.Repeat("回复正文段落。\n\n", tc.paragraphs)+"回复到此结束", tc.tools)

				// 2. 进入会话。
				d := testDesktop()
				d.ctx = t.Context()
				d.serverConnection.ctx = d.ctx
				d.mobilePlatform = new(touch)
				d.preferences.Language, d.preferences.Workspace.Right.Open = "zh-CN", false
				conv := defs.Conversation{ID: "A", RootSessionID: "root-A"}
				client := &returningConversationClient{workspaceReadingClient: workspaceReadingClient{operations: make(chan string, 16)}, items: map[defs.ConversationID][]runtimeprotocol.LoggedItem{conv.ID: history}}
				win := &testUpdateWindow{Window: &mygo.Window{}, updates: make(chan func(), 64)}
				d.client, d.window = client, win
				width, height := float32(1280), float32(820)
				if touch {
					width, height = 390, 844
				}
				tt := ui.NewTester(d.view, width, height)
				defer tt.Close()
				tt.SetLocale("zh-Hans")
				settle := func() {
					for range 40 {
						d.tasks.Wait()
						win.dispatch()
						tt.Advance(16 * time.Millisecond)
					}
				}
				settle()
				d.openConversation(conv.ID, conv.RootSessionID, conv)
				d.tasks.Wait()
				seq := d.serverConnection.foregroundEvents.Load()
				d.handleServerEvent(d.serverConnection, seq, &runtimeclient.ConversationSynced{OpenRequest: seq, ConversationID: conv.ID, Conversation: conv})
				d.handleServerEvent(d.serverConnection, seq, &runtimeclient.SessionSynced{ConversationID: conv.ID, SessionID: conv.RootSessionID, HistorySource: "native"})
				settle()
				tab := d.getSelectedSessionTab()
				if len(client.requests) != 1 {
					t.Fatalf("进入时只读一页：%v", client.requests)
				}
				viewport := tab.messageViewport
				center := viewport.Center()
				// 触屏的拖动距离要足以触发短页下拉。
				distance := float32(40)
				if touch {
					distance = 160
				}
				scrollUp := func() {
					if touch {
						tt.FingerDown(center)
						tt.FingerMove(ui.Point{X: center.X, Y: center.Y + distance})
						tt.Advance(160 * time.Millisecond)
						tt.FingerUp(ui.Point{X: center.X, Y: center.Y + distance})
					} else {
						tt.Wheel(center, 0, -distance, false, 0)
					}
					settle()
				}

				// 3. 首页没有提问时不留屏，短页顶对齐，下拉或滚轮读上一页。
				if !tc.pinned {
					end, found := tt.Find("回复到此结束")
					if tab.pinnedTurn != "" || !found || end.Y > center.Y {
						t.Fatalf("首页没有提问的短页应顶对齐且不留屏：pinned=%q %v（找到=%t）", tab.pinnedTurn, end, found)
					}
					scrollUp()
					if len(client.requests) != 2 {
						t.Fatalf("短页没有读取上一页：%v", client.requests)
					}
					return
				}
				position, found := tt.Find(question)
				if !found || position.Y < viewport.Y || position.Y > viewport.Y+60 {
					t.Fatalf("进入后提问应在视口上方：%v，视口 %v", position, viewport)
				}
				if atEnd := tab.messageList.AtEnd(); atEnd != (tc.paragraphs == 1) {
					t.Fatalf("进入后的末尾状态：%t", atEnd)
				}

				// 4. 逐次向上滚到补读出更早一页后再滚两次，可见内容每次只随滚动下移。
				for step, loaded := 0, 0; loaded < 3; step++ {
					if step == 200 {
						t.Fatal("向上滚动没有补读历史")
					}
					var label string
					var before ui.Rect
					for _, text := range tt.Texts() {
						if text != question && !strings.HasPrefix(text, "较早") && text != "回复到此结束" {
							continue
						}
						if rect, ok := tt.Find(text); ok && rect.Y >= viewport.Y && rect.Y+rect.H+distance < viewport.Y+viewport.H {
							label, before = text, rect
							break
						}
					}
					scrollUp()
					if len(client.requests) > 1 {
						loaded++
					}
					if label == "" {
						continue
					}
					after, ok := tt.Find(label)
					limit := distance
					if tc.pageStart && loaded == 1 {
						limit = 0
					}
					if !ok || after.Y < before.Y-1 || after.Y > before.Y+limit+1 {
						t.Fatalf("第 %d 次上滚（读取 %d 页）内容跳动：%q %v → %v（找到=%t）", step+1, len(client.requests), label, before, after, ok)
					}
				}
			})
		}
	}
}

// TestConversationSwitchKeepsReadingPosition 检查真实侧栏重订阅后恢复新提问、手动阅读位置或本轮长回复末尾。
func TestConversationSwitchKeepsReadingPosition(t *testing.T) {
	ui.TakeTurn(t)
	if err := registerFonts(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name             string
		firstOpen        string
		steer            bool
		readHistory      bool
		longReply        bool
		shiftTail        bool
		newerQuestion    bool
		remoteWhileAway  bool
		receiptWhileAway bool
	}{
		{name: "first-streaming-short", firstOpen: "short"},
		{name: "first-streaming-long", firstOpen: "long"},
		{name: "first-waiting", firstOpen: "waiting"},
		{name: "first-completed", firstOpen: "completed"},
		{name: "remote-question-after-open", firstOpen: "remote"},
		{name: "remote-question-after-first-pin", firstOpen: "short", newerQuestion: true},
		{name: "remote-question-while-reading", firstOpen: "short", newerQuestion: true, readHistory: true},
		{name: "local-steer-at-end", steer: true},
		{name: "local-steer-while-reading", steer: true, readHistory: true},
		{name: "waiting"},
		{name: "reading-history", readHistory: true},
		{name: "reading-history-after-tail-shifts", readHistory: true, shiftTail: true},
		{name: "first-pin-read-then-remote-while-away", firstOpen: "short", readHistory: true, remoteWhileAway: true},
		{name: "local-pin-read-then-remote-while-away", readHistory: true, remoteWhileAway: true},
		{name: "first-pin-at-end-then-remote-while-away", firstOpen: "short", remoteWhileAway: true},
		{name: "long-reply", longReply: true},
		{name: "receipt-before-leaving-with-newer-question", newerQuestion: true},
		{name: "receipt-while-away-with-newer-question", newerQuestion: true, receiptWhileAway: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.ctx = t.Context()
			d.serverConnection.ctx = d.ctx
			d.mobilePlatform = new(true)
			d.preferences.Language, d.preferences.Style, d.preferences.SidebarView = "zh-CN", "floating", "time"
			d.preferences.Workspace.Right.Open = false
			convA := defs.Conversation{ID: "A", RootSessionID: "root-A", Title: "长历史对话"}
			convB := defs.Conversation{ID: "B", RootSessionID: "root-B", Title: "另一段对话"}
			d.timePage = &sidebarConversationPage{loaded: true, entries: []dao.ConversationListEntry{{Conversation: convA}, {Conversation: convB}}}
			var history []runtimeprotocol.LoggedItem
			for i := 1; i < 120; i++ {
				history = append(history, fingerMessage(i))
			}
			previous := fingerMessage(120)
			previous.Item.TurnID, previous.Item.ModelCallID = "previous", "previous-call"
			previous.Item.Message.Content = replaceDraftText(nil, strings.Repeat("这是上一轮长回复，当时汇总了许多页面的验收和截图。\n\n", 14)+"复核完毕：上一轮回复的末尾。")
			history = append(history, previous)
			client := &returningConversationClient{workspaceReadingClient: workspaceReadingClient{operations: make(chan string, 16)}, items: map[defs.ConversationID][]runtimeprotocol.LoggedItem{convA.ID: history, convB.ID: {fingerMessage(1)}}, entries: d.timePage.entries}
			win := &testUpdateWindow{Window: &mygo.Window{}, updates: make(chan func(), 64)}
			d.client, d.window = client, win
			tt := ui.NewTester(d.view, 390, 844)
			defer tt.Close()
			tt.SetInsets(40, 0, 24, 0)
			tt.SetScale(2)
			tt.SetLocale("zh-Hans")
			capture := func(stage string) {
				t.Helper()
				if dir := os.Getenv("OPENVAALA_RETURN_CAPTURE"); dir != "" {
					f, err := os.Create(filepath.Join(dir, tc.name+"-"+stage+".png"))
					if err != nil {
						t.Fatal(err)
					}
					err = png.Encode(f, tt.Image())
					f.Close()
					if err != nil {
						t.Fatal(err)
					}
				}
			}
			tap := func(label string) {
				t.Helper()
				r, ok := tt.Find(label)
				if !ok {
					t.Fatalf("找不到 %q：%v", label, tt.Texts())
				}
				tt.FingerDown(r.Center())
				tt.FingerUp(r.Center())
			}
			settle := func() {
				for range 24 {
					tt.Advance(50 * time.Millisecond)
				}
			}
			readBack := func() {
				p := ui.Point{X: 190, Y: 300}
				tt.FingerDown(p)
				p.Y += 240
				tt.FingerMove(p)
				tt.Advance(160 * time.Millisecond)
				tt.FingerUp(p)
				settle()
				if d.getSelectedSessionTab().messageList.AtEnd() {
					t.Fatal("上翻后应离开列表末尾")
				}
			}
			setRunningTurn := func(turnID defs.TurnID) {
				t.Helper()
				seq := d.serverConnection.foregroundEvents.Load()
				d.handleServerEvent(d.serverConnection, seq, &runtimeclient.SessionStatusChanged{ConversationID: convA.ID, Info: runtime.SessionRuntimeInfo{Session: defs.Session{ID: convA.RootSessionID, ConversationID: convA.ID}, ActiveTurnID: turnID}})
				if got := d.getSelectedSessionTab().getRunningTurnID(); got != turnID {
					t.Fatalf("运行轮次 = %q，期望 %q", got, turnID)
				}
			}
			open := func(conv defs.Conversation, active defs.TurnID, streaming ...runtimeprotocol.StreamingItem) {
				t.Helper()
				previous := d.workspace.record.ID
				tap(d.t("toggle.sidebar"))
				settle()
				tap(conv.Title)
				d.tasks.Wait()
				want := "open:" + string(conv.ID) + ":" + string(conv.RootSessionID)
				if previous != "" {
					if len(client.operations) != 2 || <-client.operations != "close" {
						t.Fatalf("打开 %s 前未退订 %s", conv.ID, previous)
					}
				}
				if len(client.operations) != 1 || <-client.operations != want {
					t.Fatalf("未订阅 %s", want)
				}
				seq := d.serverConnection.foregroundEvents.Load()
				requests := len(client.requests)
				d.handleServerEvent(d.serverConnection, seq, &runtimeclient.ConversationSynced{OpenRequest: seq, ConversationID: conv.ID, Conversation: conv, SessionInfos: []runtime.SessionRuntimeInfo{{Session: defs.Session{ID: conv.RootSessionID, ConversationID: conv.ID}, ActiveTurnID: active}}})
				d.handleServerEvent(d.serverConnection, seq, &runtimeclient.SessionSynced{ConversationID: conv.ID, SessionID: conv.RootSessionID, HistorySource: "native", StreamingItems: streaming})
				d.tasks.Wait()
				win.dispatch()
				tt.Frame()
				if d.workspace.record.ID != conv.ID {
					t.Fatalf("未切到 %s：%v", conv.ID, tt.Texts())
				}
				if len(client.requests) != requests+1 || client.requests[requests].ConversationID != conv.ID || client.requests[requests].Limit != 50 || client.requests[requests].Cursor != 0 || client.requests[requests].Order != storage.DirectionDesc {
					t.Fatalf("切换应只读取一次最近 50 条：%v", client.requests[requests:])
				}
			}
			returnAfterRemoteQuestion := func(oldLabel string) {
				t.Helper()
				before, found := tt.Find(oldLabel)
				if !found || d.getSelectedSessionTab().messageList.AtEnd() == tc.readHistory {
					t.Fatalf("切走前未处于预期阅读位置：%v", before)
				}
				open(convB, "")
				settle()
				next := fingerMessage(123)
				next.Item.TurnID = "newer"
				next.Item.Message.From = &defs.Address{Kind: defs.IdentityUser}
				next.Item.Message.Content = replaceDraftText(nil, "另一端发来的新问题")
				client.items[convA.ID] = append(client.items[convA.ID], next)
				open(convA, next.Item.TurnID)
				settle()
				tab := d.getSelectedSessionTab()
				old, found := tt.Find(oldLabel)
				newer, visible := tt.Find(d.t("message") + string(next.Item.ID))
				atEnd := tab.messageList.AtEnd()
				t.Logf("切回：旧提问 Y=%.1f → %.1f，新提问 Y=%.1f，到底=%t", before.Y, old.Y, newer.Y, atEnd)
				if tc.readHistory {
					if !found || math.Abs(float64(old.Y-before.Y)) > 1 || atEnd {
						t.Errorf("切回后未恢复回看位置：%v → %v，到底=%t", before, old, atEnd)
					}
				} else if !visible || !tab.messageViewport.Contains(newer.Center()) || newer.Y < tab.messageViewport.Center().Y || !atEnd {
					t.Errorf("从末尾切走后应继续跟底：%v，到底=%t", newer, atEnd)
				}
			}
			// 1. 首次打开，区分历史中已存在的提问与打开后收到的提问。
			tt.Advance(time.Second)
			if tc.firstOpen != "" {
				const questionText, replyEnd = "另一端发来的提问", "当前回复末行"
				question := fingerMessage(121)
				question.Item.TurnID = "pending"
				question.Item.Message.From = &defs.Address{Kind: defs.IdentityUser}
				question.Item.Message.Content = replaceDraftText(nil, questionText)
				active := defs.TurnID("pending")
				var streaming []runtimeprotocol.StreamingItem
				if tc.firstOpen != "remote" {
					client.items[convA.ID] = append(history, question)
				}
				switch tc.firstOpen {
				case "short", "long", "completed":
					reply := fingerMessage(122)
					reply.Item.TurnID, reply.Item.ModelCallID = "pending", "reply-call"
					text := replyEnd
					if tc.firstOpen == "long" {
						text = strings.Repeat("另一端已经输出了一段很长的内容。\n\n", 25) + text
					}
					reply.Item.Message.Content = replaceDraftText(nil, text)
					if tc.firstOpen == "completed" {
						active = ""
						question.Item.TurnID, reply.Item.TurnID = "previous", "previous"
						client.items[convA.ID] = append(client.items[convA.ID], reply)
					} else {
						streaming = append(streaming, runtimeprotocol.StreamingItem{Item: reply.Item})
					}
				case "remote":
					active = ""
				}
				open(convA, active, streaming...)
				settle()
				if tc.firstOpen == "remote" {
					setRunningTurn(question.Item.TurnID)
					seq := d.serverConnection.foregroundEvents.Load()
					d.handleServerEvent(d.serverConnection, seq, &runtimeclient.ItemsSaved{ConversationID: convA.ID, SessionID: convA.RootSessionID, TurnID: question.Item.TurnID, Items: []runtimeprotocol.LoggedItem{question}})
					settle()
				}
				tab := d.getSelectedSessionTab()
				viewport := tab.messageViewport
				position, found := tt.Find(d.t("message") + string(question.Item.ID))
				capture("settled")
				t.Logf("提问 Y=%.1f，可见=%t，视口=%+v，到底=%t", position.Y, found && viewport.Contains(position.Center()), viewport, tab.messageList.AtEnd())
				if tab.messageList.AtEnd() == (tc.firstOpen == "long") {
					t.Errorf("首次打开后的末尾状态：%t", tab.messageList.AtEnd())
				}
				switch tc.firstOpen {
				case "short", "waiting", "long", "completed":
					if !found || position.Y < viewport.Y || position.Y > viewport.Y+60 {
						t.Errorf("进入后提问应在视口上方：%v", position)
					}
				case "remote":
					if !found || !viewport.Contains(position.Center()) || position.Y < viewport.Y+viewport.H/2 {
						t.Errorf("新到的提问不应留屏：%v", position)
					}
				}
				if tc.newerQuestion {
					if tc.readHistory {
						readBack()
						position, _ = tt.Find(d.t("message") + string(question.Item.ID))
					}
					next := fingerMessage(123)
					next.Item.TurnID = "newer"
					next.Item.Message.From = &defs.Address{Kind: defs.IdentityUser}
					next.Item.Message.Content = replaceDraftText(nil, "另一端发来的新问题")
					setRunningTurn(next.Item.TurnID)
					seq := d.serverConnection.foregroundEvents.Load()
					d.handleServerEvent(d.serverConnection, seq, &runtimeclient.ItemsSaved{ConversationID: convA.ID, SessionID: convA.RootSessionID, TurnID: next.Item.TurnID, Items: []runtimeprotocol.LoggedItem{next}})
					settle()
					pos, ok := tt.Find(d.t("message") + string(next.Item.ID))
					old, oldFound := tt.Find(d.t("message") + string(question.Item.ID))
					atEnd := tab.messageList.AtEnd()
					t.Logf("远端新提问 Y=%.1f，旧提问 Y=%.1f → %.1f，到底=%t", pos.Y, position.Y, old.Y, atEnd)
					if tc.readHistory {
						if !oldFound || math.Abs(float64(old.Y-position.Y)) > 1 || atEnd {
							t.Errorf("收到远端新提问后丢失回看位置：%v → %v，到底=%t", position, old, atEnd)
						}
					} else if !ok || !viewport.Contains(pos.Center()) || pos.Y < viewport.Y+viewport.H/2 || !atEnd {
						t.Errorf("首开留屏后收到的远端新问题不应留屏：%v", pos)
					}
				}
				if tc.remoteWhileAway {
					if tc.readHistory {
						readBack()
					}
					// 流式回复在切出后保存，返回时从历史读到同一条记录。
					client.items[convA.ID] = append(client.items[convA.ID], runtimeprotocol.LoggedItem{Ordinal: 122, Item: streaming[0].Item})
					returnAfterRemoteQuestion(d.t("message") + string(question.Item.ID))
				}
				return
			}
			// 2. 通过输入区发送 OK，接收提交回执与运行轮记录。
			open(convA, "")
			settle()
			d.tasks.Wait()
			win.dispatch()
			tap(d.t("message"))
			tt.Type("OK")
			tap(d.t("send"))
			d.tasks.Wait()
			if len(client.operations) != 1 || <-client.operations != "send:A:OK" {
				t.Fatal("未发送 OK")
			}
			var lateReceipt func()
			if tc.receiptWhileAway {
				select {
				case lateReceipt = <-win.updates:
				default:
					t.Fatal("没有收到发送回执")
				}
			} else {
				win.dispatch()
			}
			tt.Frame()
			m := fingerMessage(121)
			m.Item.ID, m.Item.TurnID = "sent", "pending"
			m.Item.Message.From = &defs.Address{Kind: defs.IdentityUser}
			m.Item.Message.Content = replaceDraftText(nil, "OK")
			seq := d.serverConnection.foregroundEvents.Load()
			if !tc.newerQuestion {
				setRunningTurn("pending")
				d.handleServerEvent(d.serverConnection, seq, &runtimeclient.ItemsSaved{ConversationID: convA.ID, SessionID: convA.RootSessionID, TurnID: "pending", Items: []runtimeprotocol.LoggedItem{m}})
			}
			client.items[convA.ID] = append(history, m)
			settle()
			d.tasks.Wait()
			win.dispatch()
			tt.Advance(9 * time.Second)
			question, ok := tt.Find("OK")
			if !tc.newerQuestion && (!ok || question.Y > 230) {
				t.Fatalf("发送后未将 OK 置顶：%v %v", question, tt.Texts())
			}
			if tc.readHistory {
				readBack()
				question, ok = tt.Find("OK")
				if !ok || question.Y < 320 {
					t.Fatalf("没有上翻到更早的内容：%v %v", question, tt.Texts())
				}
			}
			questionLabel := d.t("message") + string(m.Item.ID)
			bubble, found := tt.Find(questionLabel)
			if !tc.newerQuestion && !found {
				t.Fatal(tt.Texts())
			}
			capture("before")
			if tc.remoteWhileAway {
				returnAfterRemoteQuestion(questionLabel)
				return
			}
			if tc.steer {
				// 在同一运行轮内提交插话，按回执和消息事件更新列表。
				tab := d.getSelectedSessionTab()
				const text = "本机发来的插话"
				tab.composer.draft.Content = replaceDraftText(nil, text)
				d.submitDraft(tab, draftKey{ConversationID: convA.ID}, session.SessionInputModeSteer)
				d.tasks.Wait()
				if len(client.operations) != 1 || <-client.operations != "steer:A:"+text {
					t.Fatal("未提交插话")
				}
				win.dispatch()
				next := fingerMessage(122)
				next.Item.ID, next.Item.TurnID = "steered", m.Item.TurnID
				next.Item.Message.From = m.Item.Message.From
				next.Item.Message.Content = replaceDraftText(nil, text)
				d.handleServerEvent(d.serverConnection, seq, &runtimeclient.ItemsSaved{ConversationID: convA.ID, SessionID: convA.RootSessionID, TurnID: next.Item.TurnID, Items: []runtimeprotocol.LoggedItem{next}})
				settle()
				old, oldFound := tt.Find(questionLabel)
				pos, ok := tt.Find(d.t("message") + string(next.Item.ID))
				atEnd := tab.messageList.AtEnd()
				t.Logf("本机插话 Y=%.1f，旧提问 Y=%.1f → %.1f，到底=%t", pos.Y, bubble.Y, old.Y, atEnd)
				if tc.readHistory {
					if !oldFound || math.Abs(float64(old.Y-bubble.Y)) > 1 || atEnd {
						t.Errorf("插话后丢失回看位置：%v → %v，到底=%t", bubble, old, atEnd)
					}
				} else if !ok || pos.Y < tab.messageViewport.Y || pos.Y > tab.messageViewport.Y+60 || !atEnd {
					t.Errorf("在底部插话后应为新提问留屏：%v，到底=%t", pos, atEnd)
				}
				return
			}
			// 3. 切到另一对话，在收到回填后检查首帧和稳定后的位置。
			open(convB, "")
			settle()
			if lateReceipt != nil {
				lateReceipt()
				d.tasks.Wait()
				win.dispatch()
				settle()
			}
			if tc.newerQuestion {
				latest := fingerMessage(122)
				latest.Item.TurnID = "newer"
				latest.Item.Message.From = &defs.Address{Kind: defs.IdentityUser}
				latest.Item.Message.Content = replaceDraftText(nil, "另一端发来的新问题")
				client.items[convA.ID] = append(client.items[convA.ID], latest)
				open(convA, "newer")
				settle()
				old, visible := tt.Find("OK")
				newer, found := tt.Find("另一端发来的新问题")
				if !visible || !found || old.Y < 350 || newer.Y <= old.Y {
					t.Fatalf("晚到的回执把旧提问误放到顶部：旧 %v，新 %v", old, newer)
				}
				return
			}
			if tc.longReply || tc.shiftTail {
				reply := fingerMessage(122)
				reply.Item.TurnID, reply.Item.ModelCallID = "pending", "reply-call"
				if tc.longReply {
					reply.Item.Message.Content = replaceDraftText(nil, strings.Repeat("本轮较长的回复已在切出期间到达。\n\n", 25)+"本轮长回复末行")
				}
				client.items[convA.ID] = append(client.items[convA.ID], reply)
			}
			open(convA, "pending")
			if tc.shiftTail && d.getSelectedSessionTab().itemCursor != 73 {
				t.Fatalf("返回页未随新增记录移动：%d", d.getSelectedSessionTab().itemCursor)
			}
			for _, stage := range []string{"first", "settled"} {
				capture(stage)
				tab := d.getSelectedSessionTab()
				if tc.longReply {
					if !tab.messageList.AtEnd() {
						t.Errorf("%s：没有跟到长回复末尾", stage)
					}
					if end, ok := tt.Find("本轮长回复末行"); stage == "settled" && (!ok || !tab.messageViewport.Contains(end.Center())) {
						t.Errorf("长回复末行没有显示：%v", end)
					}
				} else {
					after, found := tt.Find(questionLabel)
					waiting, waitFound := tt.Find("仍在等待模型响应")
					t.Logf("%s：OK 气泡 %v → %v，等待 %v，viewport %v", stage, bubble, after, waiting, tab.messageViewport)
					tolerance := 4.0
					if stage == "first" && after.H == 0 {
						// 侧栏退场期间文字框还没有尺寸，但位置已经属于恢复后的消息行。
						tolerance = 16
					}
					if !found || math.Abs(float64(after.Y-bubble.Y)) > tolerance || stage == "settled" && (!waitFound || waiting.Y <= after.Y) {
						t.Errorf("%s：没有恢复阅读位置：%v", stage, tt.Texts())
					}
				}
				if stage == "first" {
					tt.Advance(9 * time.Second)
					settle()
				}
			}
		})
	}
}

// TestWorkLocationPopoverShadow 检查新对话的工作位置表单只在浮出后绘制预设阴影。
func TestWorkLocationPopoverShadow(t *testing.T) {
	ui.TakeTurn(t)
	for _, preset := range []struct {
		style  string
		shadow bool
	}{{"workbench", false}, {"sharp", false}, {"floating", true}} {
		t.Run(preset.style, func(t *testing.T) {
			theme, _ := kit.BuildTheme(preset.style, "one", false)
			for _, show := range []bool{true, false} {
				d := testDesktop()
				d.newWorkLocationOpen.Set(show)
				tester := ui.NewTester(func() {
					kit.ApplyTheme(theme)
					ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(32), s.Justify(s.End), s.Background(theme.Colors.Panel)).Children(func() {
						composer := ui.Row().Style(s.Height(48))
						composer.Children(func() {
							kit.Button("Work location")
							d.newConversationWorkLocation(composer)
						})
					})
				}, 780, 420)
				field, found := tester.Find(d.t("executor"))
				if found != show {
					t.Fatalf("work location executor visible=%t, want %t", found, show)
				}
				if !show {
					continue
				}
				frame := tester.Image()
				x, y := int(field.X)-33, int(field.Y+field.H/2)
				if near, far := frame.RGBAAt(x, y), frame.RGBAAt(x-32, y); (near != far) != preset.shadow {
					t.Fatalf("work location shadow=%t near form: %v vs %v, field=%v", preset.shadow, near, far, field)
				}
			}
		})
	}
}

// TestModelPickerSearch 检查模型搜索仅在弹层内出现，并可按服务或显示名选择真实值。
func TestModelPickerSearch(t *testing.T) {
	ui.TakeTurn(t)
	// 1. 从真实工作台打开搜索，保留筛选后的模型值而不是显示名。
	for _, query := range []string{"second/model", "Second model"} {
		t.Run(query, func(t *testing.T) {
			d := testDesktop()
			d.getSelectedSessionTab().models.Models = []*defs.ModelDefinition{{Ref: defs.ModelRef{ProviderID: "first", ModelID: "model"}, DisplayName: "First model"}, {Ref: defs.ModelRef{ProviderID: "second", ModelID: "model"}, DisplayName: "Second model"}}
			tester := ui.NewTester(d.view, 1280, 820)
			if tester.HasText("筛选服务 / 模型") {
				t.Fatal("model search is permanently occupying the composer")
			}
			if err := tester.Click("模型"); err != nil {
				t.Fatal(err)
			}
			if err := tester.Click("筛选服务 / 模型"); err != nil {
				t.Fatal(err)
			}
			tester.Type(query)
			if err := tester.Click("Second model"); err != nil {
				t.Fatal(err)
			}
			if d.newModel != "second/model" {
				t.Fatalf("model=%q", d.newModel)
			}
		})
	}
}

// TestExternalModelSelection 检查桌面模型控件显示快照和选项通知中的实际模型。
func TestExternalModelSelection(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name, wantLabel string
		updateID        defs.SessionID
	}{
		{"reading session update", "Large model", "s1"},
		{"other session update", "Small model", "s2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.workspace.record.ID = "c1"
			d.getSelectedSessionTab().sessionID = "s1"
			d.getSelectedSessionTab().models.Models = []*defs.ModelDefinition{
				{Ref: defs.ModelRef{ProviderID: "peer", ModelID: "small"}, DisplayName: "Small model"},
				{Ref: defs.ModelRef{ProviderID: "peer", ModelID: "large"}, DisplayName: "Large model"},
			}
			root := runtime.SessionRuntimeInfo{Session: defs.Session{ID: "s1", AgentName: "peer", External: &defs.ExternalSession{}}}
			d.handleClientEvent(d.serverConnection, &runtimeclient.ConversationSynced{ConversationID: "c1", Conversation: defs.Conversation{ID: "c1", RootSessionID: "s1"}, SessionInfos: []runtime.SessionRuntimeInfo{root}})
			d.handleClientEvent(d.serverConnection, &runtimeclient.SessionSynced{ConversationID: "c1", SessionID: "s1", External: true,
				Options: &defs.ExternalOptions{Model: &defs.ExternalOptionGroup{CurrentValue: "small"}}})
			check := func(want string) {
				t.Helper()
				tester := ui.NewTester(d.view, 1280, 820)
				if !tester.HasText(want) {
					t.Errorf("missing %q in model controls: %q", want, tester.Texts())
				}
			}
			check("Small model")
			d.handleClientEvent(d.serverConnection, &runtimeclient.SessionExternalStateChanged{NotificationTarget: runtimeprotocol.NotificationTarget{ConversationID: "c1", SessionID: tc.updateID},
				Options: defs.ExternalOptions{Model: &defs.ExternalOptionGroup{CurrentValue: "large"}}})
			check(tc.wantLabel)
		})
	}
}

// TestSidebarGroups 检查时间侧栏的日期分组、扁平网格和对话状态。
func TestSidebarGroups(t *testing.T) {
	ui.TakeTurn(t)
	now := time.Unix(1_000_000, 0)
	conv := func(id string, ago time.Duration) dao.ConversationListEntry {
		return dao.ConversationListEntry{Conversation: defs.Conversation{ID: defs.ConversationID(id), Title: "title " + id, UpdatedAt: now.Add(-ago).UnixMilli(), ExecutorSettings: defs.ExecutorSettings{WorkspaceDirectories: map[string]string{"local": "/work/openvaala"}}}}
	}
	for _, tt := range []struct {
		name    string
		running []defs.ConversationID
		unread  map[defs.ConversationID]bool
		want    []string
		absent  []string
	}{
		{"groups", nil, nil, []string{"更早", "title old", "openvaala", "1 周前"}, []string{"未读", "运行中"}},
		{"unread", nil, map[defs.ConversationID]bool{"old": true}, []string{"未读"}, []string{"运行中"}},
		{"running", []defs.ConversationID{"old"}, map[defs.ConversationID]bool{"old": true}, []string{"运行中"}, []string{"未读"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.preferences.SidebarView = "time"
			d.timePage = &sidebarConversationPage{loaded: true, entries: []dao.ConversationListEntry{conv("new", time.Minute), conv("old", 10*24*time.Hour)}}
			d.runningConversations = tt.running
			for id := range tt.unread {
				d.unreadConversations[id] = true
			}
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.sidebarView() })
			}, 320, 600)
			tester.SetLocale("zh-Hans")
			for _, want := range append(tt.want, "今天", "title new", "openvaala", "1 分钟前") {
				if !tester.HasText(want) {
					t.Fatalf("missing %q: %q", want, tester.Texts())
				}
			}
			for _, absent := range tt.absent {
				if tester.HasText(absent) {
					t.Fatalf("unexpected %q: %q", absent, tester.Texts())
				}
			}
			row, ok := tester.Find("title old")
			if !ok || row.H != 48 {
				t.Fatalf("time view conversation must be 48 pt high: %+v", row)
			}
			for _, label := range []string{"未读", "运行中"} {
				if icon, shown := tester.Find(label); shown && (icon.X+icon.W/2 != 20 || icon.Y+icon.H/2 != row.Y+14) {
					t.Fatalf("time view %q must be centered in the flat slot: %+v", label, icon)
				}
			}
		})
	}
}

// TestConversationRowStatusSlot 检查状态优先级以及状态变化是否只重画标题左侧。
func TestConversationRowStatusSlot(t *testing.T) {
	ui.TakeTurn(t)
	// 1. 先画普通已读对话，再在同一行切换来源和状态。
	d := testDesktop()
	d.workspace.record.ID = "c1"
	now := time.Now()
	conv := defs.Conversation{ID: "c1", Title: "A conversation", Source: defs.ConversationSourceLocal, UpdatedAt: now.UnixMilli()}
	tester := ui.NewTester(func() {
		d.applyAppearance()
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Dynamic(func() {
				d.sidebarChanged.Get()
				d.conversationRowView(d.serverConnection, func() dao.ConversationListEntry { return dao.ConversationListEntry{Conversation: conv} }, func() time.Time { return now }, false, "")
			})
		})
	}, 320, 80)
	tester.SetLocale("en")
	tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	if action, ok := tester.Find(d.t("conversation.actions")); !ok || action.X+action.W != 316 || action.Y != 4 || action.W != 20 || action.H != 20 {
		t.Fatalf("conversation action must be 20 square with 4pt top and end insets: %+v", action)
	}
	background := tester.Image()
	baseline := image.NewRGBA(background.Bounds())
	copy(baseline.Pix, background.Pix)
	slot := image.Rect(12, 0, 28, baseline.Bounds().Max.Y)
	for y := slot.Min.Y; y < slot.Max.Y; y++ {
		for x := slot.Min.X; x < slot.Max.X; x++ {
			if baseline.RGBAAt(x, y) != baseline.RGBAAt(slot.Max.X, y) {
				t.Fatal("read local conversation painted a status in the leading slot")
			}
		}
	}
	for _, tc := range []struct {
		name            string
		source          defs.ConversationSource
		running, unread bool
		want            string
		size            float32
	}{
		{"running beats unread and world", defs.ConversationSourceWorld, true, true, d.t("running"), 16},
		{"unread beats world", defs.ConversationSourceWorld, false, true, d.t("unread"), 6},
		{"read world", defs.ConversationSourceWorld, false, false, d.t("sidebar.source.world"), 12},
		{"read local", defs.ConversationSourceLocal, false, false, "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conv.Source = tc.source
			d.runningConversations = nil
			if tc.running {
				d.runningConversations = []defs.ConversationID{conv.ID}
			}
			d.unreadConversations[conv.ID] = tc.unread
			d.sidebarChanged.Notify()
			tester.Frame()
			// 2. 只显示优先级最高的标记，且标记位于标题左侧。
			for _, label := range []string{d.t("running"), d.t("unread"), d.t("sidebar.source.world")} {
				bounds, shown := tester.Find(label)
				if shown != (label == tc.want) || shown && (bounds.W != tc.size || bounds.H != tc.size || bounds.X+bounds.W/2 != 20 || bounds.Y+bounds.H/2 != 14) {
					t.Fatalf("status %q: shown=%v, bounds=%+v", label, shown, bounds)
				}
			}
			// 3. 对比绘制结果：标题和行尾不随状态变化。
			frame := tester.Image()
			changed := false
			for y := range frame.Bounds().Dy() {
				for x := range frame.Bounds().Dx() {
					if frame.RGBAAt(x, y) == baseline.RGBAAt(x, y) {
						continue
					}
					if !image.Pt(x, y).In(slot) {
						t.Fatalf("status changed rendering outside the leading slot at (%d, %d)", x, y)
					}
					changed = true
				}
			}
			if changed != (tc.want != "") {
				t.Fatalf("leading slot changed=%v with status %q", changed, tc.want)
			}
		})
	}
}

// TestSidebarConversationTypography 检查扁平行文字起点、字号和选中字重。
func TestSidebarConversationTypography(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name, theme string
		selected    bool
	}{
		{"light unselected", "light", false},
		{"light selected", "light", true},
		{"dark unselected", "dark", false},
		{"dark selected", "dark", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 用时间视图绘制一条对话。
			d := testDesktop()
			d.preferences.Theme, d.preferences.SidebarView = tc.theme, "time"
			conv := defs.Conversation{ID: "c1", Title: "Alignment Sample", UpdatedAt: time.Now().UnixMilli()}
			if tc.selected {
				d.workspace.record.ID = conv.ID
			}
			d.timePage = &sidebarConversationPage{loaded: true, entries: []dao.ConversationListEntry{{Conversation: conv}}}
			var theme kit.Theme
			tester := ui.NewTester(func() {
				d.applyAppearance()
				theme = kit.GetTheme()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(theme.Colors.Panel)).Children(func() { d.sidebarView() })
			}, 380, 160)
			row, ok := tester.Find(conv.Title)
			if !ok || row.H != 48 {
				t.Fatalf("time row must be 48 pt high: %+v", row)
			}
			// 2. 选中与未选中标题均以 14 px、常规字重绘制。
			color := theme.Colors.TextSecondary
			if tc.selected {
				color = theme.Colors.Text
			}
			assertSidebarTextRendering(t, tester.Image(), int(row.Y), 28, 36, conv.Title, theme.Typography.Font, color, 14, 20, 400)
		})
	}
}

// TestConversationHeaderTitle 检查对话标题字形、窄窗口截断提示和右侧菜单对齐。
func TestConversationHeaderTitle(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name, title string
		width       int
		truncated   bool
	}{
		{"普通标题", "Review desktop layout", 720, false},
		{"长标题", "Review the native desktop sidebar and dock layout before shipping the desktop release", 320, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.workspace.record = defs.Conversation{ID: "conversation", RootSessionID: "root", Title: tc.title}
			d.getSelectedSessionTab().sessionID = "root"
			var theme kit.Theme
			tester := ui.NewTester(func() {
				d.applyAppearance()
				theme = kit.GetTheme()
				d.conversationView()
			}, float32(tc.width), float32(360))
			title, shown := tester.Find(tc.title)
			menu, menuShown := tester.Find(d.t("conversation.actions"))
			// 面包屑热区左右各留 8pt，文字使用主题控件内缩。
			if !shown || !menuShown || title.X != 8 || title.Y+title.H/2 != theme.Metrics.TabBarHeight+theme.Metrics.PaneToolbarHeight/2 || menu.Y+menu.H/2 != theme.Metrics.TabBarHeight+theme.Metrics.PaneToolbarHeight/2 || menu.X+menu.W != float32(tc.width-8) || title.X+title.W > menu.X-4 {
				t.Fatalf("标题和菜单应在同一条居中线上，且不互相覆盖：标题 %+v，菜单 %+v", title, menu)
			}
			assertSidebarTextRendering(t, tester.Image(), int(title.Y), int(title.H), int(title.X+theme.ControlInset()), tc.title, theme.Typography.Font, theme.Colors.TextSecondary, 14, 20, 400)
			tester.MoveTo(ui.Point{X: title.X + 10, Y: title.Y + title.H/2})
			tester.Advance(650 * time.Millisecond)
			if full := tester.HasText(tc.title + "\n"); full != tc.truncated || !tester.HasText(d.t("rename.conversation")) {
				t.Fatalf("仅在截断时提示完整标题，截断=%v，提示=%q", tc.truncated, tester.Texts())
			}
		})
	}
}

type renameConversationClient struct {
	runtimeclient.Client
	titles []string
}

func (c *renameConversationClient) SetConversationTitle(_ context.Context, _ defs.ConversationID, title string) error {
	c.titles = append(c.titles, title)
	return nil
}

// TestConversationRenameWhileResizing 验证改变窗口高度时可在原输入框里继续改名。
func TestConversationRenameWhileResizing(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name     string
		from, to float32
		finish   ui.Key
		want     []string
	}{
		{"缩小后提交", 360, 240, ui.KeyEnter, []string{"New title continued"}},
		{"拉高后取消", 240, 360, ui.KeyEscape, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := sessionFooterFixture("root")
			d.preferences.Style = "workbench"
			d.workspace.record.Title = "Original title"
			client := &renameConversationClient{}
			d.client = client
			d.window = &testUpdateWindow{updates: make(chan func(), 16)}
			tt := ui.NewTester(d.view, 320, tc.from)
			defer tt.Close()
			tt.Advance(time.Second)
			title, ok := tt.Find("Original title")
			if !ok {
				t.Fatal("没有可改名的对话标题")
			}
			at := ui.Point{X: title.X + title.W/2, Y: title.Y + title.H/2}
			if tc.from < tc.to {
				tt.PressButton(at, 0, 2)
				tt.ReleaseButton(at, 0)
			} else {
				tt.ClickAt(at)
			}
			tt.Command("selectAll")
			tt.Type("New title")
			tt.Resize(320, tc.to)
			tt.Advance(time.Second)
			tt.Type(" continued")
			d.tasks.Wait()
			if state := tt.TextInputState(); !state.Active || state.Text != "New title continued" || len(client.titles) != 0 {
				t.Fatalf("调整高度打断了改名：输入 %q，提交 %q", state.Text, client.titles)
			}
			tt.Key(0, tc.finish)
			d.tasks.Wait()
			if !slices.Equal(client.titles, tc.want) {
				t.Fatalf("改名提交 %q，期望 %q", client.titles, tc.want)
			}
		})
	}
}

// assertSidebarTextRendering 将实际字形与指定字号和字重的参考字形比较。
func assertSidebarTextRendering(t *testing.T, frame *image.RGBA, top, rowHeight, left int, text, font string, color s.Color, size, lineHeight float32, weight int) {
	t.Helper()
	// 1. 在原位置绘制参考字形，使用实际行背景。
	bg := frame.RGBAAt(left-3, top+rowHeight/2)
	ref := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.RGB(bg.R, bg.G, bg.B)), s.Padding(float32(top), 0, 0, 0)).Children(func() {
			ui.Row().Style(s.Height(float32(rowHeight)), s.Align(s.Center), s.Padding(0, 0, 0, float32(left))).Children(func() {
				ui.Text(text).Style(s.SingleLine(true), s.Font(font), s.FontSize(size), s.FixedLineHeight(lineHeight), s.FontWeight(s.Weight(weight)), s.TextColor(color))
			})
		})
	}, float32(frame.Bounds().Dx()), float32(frame.Bounds().Dy()))
	defer ref.Close()
	want := ref.Image()
	// 2. 比较整行高度的前部字形；空白处允许横贯整行的底边分隔线。
	for y := top; y < top+rowHeight; y++ {
		for x := left - 2; x < left+56; x++ {
			pixel := want.RGBAAt(x, y)
			if pixel == bg && y == top+rowHeight-1 {
				pixel = frame.RGBAAt(left-3, y)
			}
			if frame.RGBAAt(x, y) != pixel {
				t.Fatalf("%q must start at x=%d and render at %.0f px, weight %d, pixel differs at (%d,%d)", text, left, size, weight, x, y)
			}
		}
	}
}

// TestSidebarLoadingHint 检查「加载中…」只在列表还没有内容时出现，刷新和翻页保留旧列表且不插提示行。
func TestSidebarLoadingHint(t *testing.T) {
	ui.TakeTurn(t)
	for _, tt := range []struct {
		name    string
		entries int
		loading bool
		want    bool
	}{
		{"first load", 0, true, true},
		{"refresh keeps the list", 1, true, false},
		{"idle", 1, false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.archived = true
			if tt.loading {
				d.archivedRead = make(chan serverListResult[runtimeclient.ListConversationsResult])
			}
			for range tt.entries {
				d.conversations = append(d.conversations, dao.ConversationListEntry{Conversation: defs.Conversation{ID: "existing", Title: "existing title"}})
			}
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.sidebarView() })
			}, 320, 600)
			tester.SetLocale("zh-Hans")
			if _, visible := tester.Find(d.t("loading")); visible != tt.want {
				t.Fatalf("loading hint = %v, texts %q", !tt.want, tester.Texts())
			}
		})
	}
}

// TestSessionActionsStatus 验证外部绑定和转出通知更新已显示的子会话操作。
func TestSessionActionsStatus(t *testing.T) {
	ui.TakeTurn(t)
	d := testDesktop()
	openIdleConversation(d, "")
	w := d.workspace
	tab := newSessionTab(w, "child", 0)
	w.selectedPane.tabs = append(w.selectedPane.tabs, tab)
	child := defs.Session{ID: tab.sessionID, ParentSessionID: w.record.RootSessionID, ConversationID: w.record.ID, AgentName: "helper"}
	w.sessionInfos = append(w.sessionInfos, runtime.SessionRuntimeInfo{Session: child})
	tester := ui.NewTester(func() { d.applyAppearance(); d.sessionTabActions(tab) }, 600, 400)
	defer tester.Close()
	for _, tc := range []struct {
		name               string
		external, detached bool
	}{{"native", false, false}, {"external", true, false}, {"detached", true, true}, {"native again", false, false}} {
		t.Run(tc.name, func(t *testing.T) {
			record := child
			if tc.external {
				record.External = &defs.ExternalSession{AgentType: defs.AgentTypeACP}
			}
			if tc.detached {
				record.External = w.sessionInfos[1].Session.External
				record.DetachedConversationID = "detached"
			}
			d.handleConversationEvent(d.serverConnection, &runtimeclient.SessionStatusChanged{ConversationID: w.record.ID, Info: runtime.SessionRuntimeInfo{Session: record}})
			tester.Frame()
			if _, found := tester.Find(d.t("detach.session")); found != (tc.external && !tc.detached) {
				t.Fatalf("转出入口状态错误：%v", tester.Texts())
			}
		})
	}
}

// TestChildModelSheetClosesOnDetach 验证子会话转出后关闭已打开的触控模型面板。
func TestChildModelSheetClosesOnDetach(t *testing.T) {
	ui.TakeTurn(t)
	for _, width := range []float32{320, 390} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(true)
			openIdleConversation(d, "")
			w := d.workspace
			tab := newSessionTab(w, "child", 0)
			tab.readingReady = true
			w.selectedPane.tabs = append(w.selectedPane.tabs, tab)
			record := defs.Session{ID: tab.sessionID, ParentSessionID: w.record.RootSessionID, ConversationID: w.record.ID, AgentName: "helper", External: &defs.ExternalSession{AgentType: defs.AgentTypeACP}}
			w.sessionInfos = append(w.sessionInfos, runtime.SessionRuntimeInfo{Session: record})
			tester := ui.NewTester(func() { d.applyAppearance(); d.sessionTabView(tab) }, width, 600)
			defer tester.Close()
			tester.Advance(time.Second)
			if err := tester.Click(d.t("model")); err != nil {
				t.Fatal(err, tester.Texts())
			}
			tester.Advance(time.Second)
			search := d.t("filter.provider.model")
			if !tester.HasText(search) {
				t.Fatal("模型面板没有打开", tester.Texts())
			}
			record.DetachedConversationID = "detached"
			d.handleConversationEvent(d.serverConnection, &runtimeclient.SessionStatusChanged{ConversationID: w.record.ID, Info: runtime.SessionRuntimeInfo{Session: record}})
			tester.Advance(time.Second)
			if tester.HasText(search) || tester.HasText(d.t("model")) {
				t.Fatal("子会话转出后模型面板仍打开", tester.Texts())
			}
		})
	}
}

// TestBuildSidebarRows 检查分组标题只在分组变化处插入，并保持对话顺序。
func TestBuildSidebarRows(t *testing.T) {
	now := time.Date(2026, 10, 31, 15, 0, 0, 0, time.UTC)
	entry := func(id string, ago time.Duration) dao.ConversationListEntry {
		return dao.ConversationListEntry{Conversation: defs.Conversation{ID: defs.ConversationID(id), UpdatedAt: now.Add(-ago).UnixMilli()}}
	}
	for _, tt := range []struct {
		name    string
		entries []dao.ConversationListEntry
		want    []string
	}{
		{"empty", nil, []string{}},
		{"one group", []dao.ConversationListEntry{entry("a", time.Hour), entry("b", 2*time.Hour)}, []string{"group:group.today", "a", "b"}},
		{"all groups", []dao.ConversationListEntry{entry("a", time.Hour), entry("b", 20*time.Hour), entry("c", 3*24*time.Hour), entry("d", 30*24*time.Hour)}, []string{"group:group.today", "a", "group:group.yesterday", "b", "group:group.week", "c", "group:group.earlier", "d"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rows := buildSidebarRows(tt.entries, now)
			got := []string{}
			for _, row := range rows {
				got = append(got, row.Key)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("keys=%v want %v", got, tt.want)
			}
			for index := range got {
				if got[index] != tt.want[index] {
					t.Fatalf("keys=%v want %v", got, tt.want)
				}
			}
		})
	}
}

// TestBuildMarkdownExport 检查导出按角色分节、合并连续同角色消息，工具调用列为列表项。
func TestBuildMarkdownExport(t *testing.T) {
	message := func(id string, user bool, text string) viewItem {
		message := &defs.Message{Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: text}}}}
		if user {
			message.From = &defs.Address{Kind: defs.IdentityUser}
		}
		return viewItem{Item: &defs.Item{ID: defs.ItemID(id), Kind: defs.ItemMessage, Message: message}}
	}
	call := func(name, args string) viewItem {
		return viewItem{Item: &defs.Item{ID: "call-" + defs.ItemID(name), Kind: defs.ItemToolCall, ToolCall: &defs.ToolCall{CallID: name, Name: name, Arguments: args}}}
	}
	for _, tt := range []struct {
		name  string
		items []viewItem
		want  string
	}{
		{"empty", nil, "# T\n"},
		{"conversation", []viewItem{message("1", true, "你好"), call("bash", `{"command":"ls -la"}`), call("read_file", `{"path":"a.go"}`), message("2", false, "完成")}, "# T\n\n## U\n\n你好\n\n## A\n\n- `bash` ls -la\n- `read_file` a.go\n\n完成\n"},
		{"consecutive assistant", []viewItem{message("1", false, "第一段"), message("2", false, "第二段")}, "# T\n\n## A\n\n第一段\n\n第二段\n"},
		{"tool without arguments", []viewItem{call("list_agents", `{}`)}, "# T\n\n## A\n\n- `list_agents`\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			tab := d.getSelectedSessionTab()
			tab.items = tt.items
			if got := d.buildMarkdownExport(tab, "T", "U", "A"); got != tt.want {
				t.Fatalf("markdown=%q want %q", got, tt.want)
			}
		})
	}
}

// TestConversationGrouping 检查侧栏分组按本地日期计算。
func TestConversationGrouping(t *testing.T) {
	now := time.Date(2026, 10, 31, 15, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) int64 { return now.Add(-d).UnixMilli() }
	for _, tt := range []struct {
		name      string
		updatedAt int64
		group     string
	}{
		{"just now", ago(10 * time.Second), "group.today"},
		{"two hours", ago(2 * time.Hour), "group.today"},
		{"earlier today", time.Date(2026, 10, 31, 0, 1, 0, 0, time.UTC).UnixMilli(), "group.today"},
		{"yesterday evening", time.Date(2026, 10, 30, 23, 59, 0, 0, time.UTC).UnixMilli(), "group.yesterday"},
		{"three days", ago(3 * 24 * time.Hour), "group.week"},
		{"six days", ago(6 * 24 * time.Hour), "group.earlier"},
		{"monday at midnight", now.AddDate(0, 0, -5).Truncate(24 * time.Hour).UnixMilli(), "group.week"},
		{"seven days", ago(7 * 24 * time.Hour), "group.earlier"},
		{"two months", ago(60 * 24 * time.Hour), "group.earlier"},
		{"two years", ago(800 * 24 * time.Hour), "group.earlier"},
		{"future clock skew", now.Add(time.Minute).UnixMilli(), "group.today"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := getConversationGroup(tt.updatedAt, now); got != tt.group {
				t.Fatalf("group=%q want %q", got, tt.group)
			}
		})
	}
}

// TestConversationSubtitle 检查第二行说明取默认 Executor 的目录名，缺目录时只显示相对时间。
func TestConversationSubtitle(t *testing.T) {
	ui.TakeTurn(t)
	now := time.Date(2026, 10, 31, 15, 0, 0, 0, time.UTC)
	updated := now.Add(-2 * time.Hour).UnixMilli()
	for _, tt := range []struct {
		name      string
		settings  defs.ExecutorSettings
		directory string
		noTime    bool
	}{
		{"local directory", defs.ExecutorSettings{WorkspaceDirectories: map[string]string{"local": "/home/me/openvaala"}}, "openvaala", false},
		{"default executor", defs.ExecutorSettings{DefaultExecutorID: "remote", WorkspaceDirectories: map[string]string{"local": "/a", "remote": "/srv/app"}}, "app", false},
		{"no directory", defs.ExecutorSettings{}, "", false},
		{"no time", defs.ExecutorSettings{}, "", true},
		{"only directory", defs.ExecutorSettings{WorkspaceDirectories: map[string]string{"local": "/srv/app"}}, "app", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			conv := defs.Conversation{ID: "conversation", Title: "Test conversation", UpdatedAt: updated, ExecutorSettings: tt.settings}
			if tt.noTime {
				conv.UpdatedAt = 0
			}
			d := testDesktop()
			tester := ui.NewTester(func() {
				d.applyAppearance()
				d.conversationRowView(d.serverConnection, func() dao.ConversationListEntry { return dao.ConversationListEntry{Conversation: conv} }, func() time.Time { return now }, false, "")
			}, 320, 80)
			title, found := tester.Find(conv.Title)
			if !found {
				t.Fatalf("missing conversation title: %v", tester.Texts())
			}
			for _, item := range []struct {
				label   string
				visible bool
			}{{"openvaala", tt.directory == "openvaala"}, {"app", tt.directory == "app"}, {"a", false}, {"2 小时前", !tt.noTime}} {
				bounds, found := tester.Find(item.label)
				if found != item.visible || found && bounds.Y <= title.Y {
					t.Errorf("subtitle %q: found=%t, rect=%v, title=%v; want visible on second line=%t", item.label, found, bounds, title, item.visible)
				}
			}
		})
	}
}

// TestConversationComposerStaysAtBottom 验证对话区的卡片与空白正文不改变输入框的底部位置。
func TestConversationComposerStaysAtBottom(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name                                string
		displayed, opening, offline, failed bool
	}{
		{name: "new"},
		{name: "new offline", offline: true},
		{name: "cold loading", opening: true},
		{name: "cold offline", opening: true, offline: true},
		{name: "cold offline with open error", opening: true, offline: true, failed: true},
		{name: "cold open error", opening: true, failed: true},
		{name: "opened", displayed: true},
		{name: "opened offline", displayed: true, offline: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 在同尺寸工作台验证实际渲染的输入位置。
			d := testDesktop()
			if tc.displayed {
				openIdleConversation(d, "")
			}
			if tc.opening {
				d.beginConversationReading(d.serverConnection, "pending", "root", defs.Conversation{ID: "pending", Title: "Selected conversation", RootSessionID: "root"})
				if tc.failed {
					d.handleReadingFailed(d.getSelectedReadingTarget(), fmt.Errorf("read rejected"))
				}
			}
			if tc.offline {
				d.connectionState, d.connectionError = runtimeclient.ConnectionReconnecting, fmt.Errorf("offline")
			}
			view := ui.NewTester(d.view, 1280, 820)
			input, ok := view.Find("消息输入")

			if !ok || input.Y < 600 {
				t.Fatalf("composer is not near the bottom: %+v in %v", input, view.Texts())
			}
		})
	}
}

// TestConversationTooltip 检查侧栏行悬停提示：目录总是显示，标题被截断时第一行补上完整标题。
func TestConversationTooltip(t *testing.T) {
	for _, tt := range []struct {
		name, title, directory string
		truncated              bool
		want                   string
	}{
		{"directory only", "短标题", "/home/me/repo", false, "/home/me/repo"},
		{"truncated title and directory", "很长的标题", "/home/me/repo", true, "很长的标题\n/home/me/repo"},
		{"truncated title without directory", "很长的标题", "", true, "很长的标题"},
		{"nothing to show", "短标题", "", false, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := getConversationTooltip(tt.title, tt.directory, tt.truncated); got != tt.want {
				t.Fatalf("tooltip=%q want %q", got, tt.want)
			}
		})
	}
}

// TestSidebarHeader 检查侧栏标题栏：归档开关改变列表来源和标题，清除按钮只在有搜索词时出现并清空它。
func TestSidebarHeader(t *testing.T) {
	ui.TakeTurn(t)
	t.Run("archive toggle", func(t *testing.T) {
		d, tester := newSidebarTestDesktop("")
		if err := tester.Click("显示归档"); err != nil {
			t.Fatal(err)
		}
		if !d.archived {
			t.Fatal("archived view not selected")
		}
		tester.Frame()
		if !tester.HasText("归档") {
			t.Fatalf("header title is not 归档: %q", tester.Texts())
		}
		if err := tester.Click("返回对话"); err != nil || d.archived {
			t.Fatalf("conversation view not restored: %v", err)
		}
	})
	t.Run("empty search hint", func(t *testing.T) {
		_, tester := newSidebarTestDesktop("")
		if err := tester.Click("搜索对话"); err != nil {
			t.Fatal(err)
		}
		if !tester.HasText("输入关键词搜索对话") {
			t.Fatalf("texts=%v", tester.Texts())
		}
	})
	t.Run("archived empty state", func(t *testing.T) {
		d := testDesktop()
		d.archived = true
		tester := ui.NewTester(d.view, 1280, 820)
		tester.SetLocale("zh-Hans")
		if !tester.HasText("没有归档的对话") {
			t.Fatalf("texts = %q", tester.Texts())
		}
	})
}

// TestConversationTitleEditing 检查标题栏：点击标题进入行内编辑，Esc 取消，Enter 结束；子 Session 显示面包屑而不是可改的标题。
func TestConversationTitleEditing(t *testing.T) {
	ui.TakeTurn(t)
	newReading := func() (*Desktop, *ui.Tester) {
		d := testDesktop()
		d.workspace.record = defs.Conversation{ID: "c1", RootSessionID: "root", Title: "原标题"}
		d.getSelectedSessionTab().sessionID = "root"
		d.getSelectedSessionTab().readingReady = true
		d.preferences.Workspace.Right.Open = false
		d.workspace.sessionInfos = []runtime.SessionRuntimeInfo{
			{Session: defs.Session{ID: "root", ConversationID: "c1", AgentName: "default"}},
			{Session: defs.Session{ID: "child", ConversationID: "c1", ParentSessionID: "root", TaskName: "子任务"}},
		}
		tester := ui.NewTester(d.view, 1280, 820)
		tester.SetLocale("zh-Hans")
		return d, tester
	}
	for _, tt := range []struct {
		name        string
		run         func(*testing.T, *Desktop, *ui.Tester)
		wantEditing bool
	}{
		{"click starts editing", func(t *testing.T, d *Desktop, tester *ui.Tester) {
			if err := tester.Click("原标题"); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"escape cancels", func(t *testing.T, d *Desktop, tester *ui.Tester) {
			_ = tester.Click("原标题")
			tester.Frame()
			tester.Key(0, ui.KeyEscape)
		}, false},
		{"enter ends editing", func(t *testing.T, d *Desktop, tester *ui.Tester) {
			_ = tester.Click("原标题")
			tester.Frame()
			tester.Key(0, ui.KeyEnter)
		}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d, tester := newReading()
			tt.run(t, d, tester)
			if (d.titleEditingID == "c1") != tt.wantEditing {
				t.Fatalf("editing = %q", d.titleEditingID)
			}
		})
	}
	t.Run("child session shows breadcrumbs", func(t *testing.T) {
		d, tester := newReading()
		d.openSessionTab(d.workspace, d.workspace.layout, "child")
		tester = ui.NewTester(func() { d.applyAppearance(); d.sessionCrumbsView(d.getSelectedSessionTab()) }, 640, 100)
		tester.SetLocale("zh-Hans")
		for _, want := range []string{"主 Agent", "子任务"} {
			if !tester.HasText(want) {
				t.Fatalf("missing %q: %q", want, tester.Texts())
			}
		}
		// 手测：多级子 Agent 时每一级祖先都能点，窄窗口里面包屑被截断但当前一级最后可见。
		if err := tester.Click("主 Agent"); err != nil {
			t.Fatal(err)
		}
		if len(d.workspace.layout.tabs) != 2 {
			t.Fatal("selecting the root should preserve the child tab")
		}
		if d.getSelectedSessionTab().sessionID != "root" {
			t.Fatalf("reading session = %q", d.getSelectedSessionTab().sessionID)
		}
	})
}

// TestNewConversationEmptyState 检查新对话的空状态水平居中在对话区；连上服务但没有模型时改成引导，主按钮同样居中，点击打开设置的模型服务页并展开服务目录。
func TestNewConversationEmptyState(t *testing.T) {
	ui.TakeTurn(t)
	for _, tt := range []struct {
		name         string
		width        int
		modelsLoaded bool
		wantTitle    string
	}{
		{"wide window", 1600, true, "想一起完成什么？"},
		{"narrow window", 700, true, "想一起完成什么？"},
		{"models not loaded yet", 1280, false, "想一起完成什么？"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.preferences.Workspace.SidebarOpen = false
			d.preferences.Workspace.Right.Open = false
			d.getSelectedSessionTab().modelsLoaded = tt.modelsLoaded
			d.getSelectedSessionTab().models = runtime.ModelList{Models: []*defs.ModelDefinition{{Ref: defs.ModelRef{ProviderID: "p", ModelID: "m"}}}}
			tester := ui.NewTester(d.view, float32(tt.width), float32(820))
			tester.SetLocale("zh-Hans")
			empty, found := tester.Find(tt.wantTitle)
			if !found || math.Abs(float64(empty.X+empty.W/2)-float64(tt.width)/2) > 1.5 {
				t.Fatalf("empty state %v (found %v) is not centered in a %d wide window", empty, found, tt.width)
			}
		})
	}
	t.Run("onboarding", func(t *testing.T) {
		d := testDesktop()
		d.preferences.Workspace.SidebarOpen = false
		d.preferences.Workspace.Right.Open = false
		d.getSelectedSessionTab().modelsLoaded = true
		tester := ui.NewTester(d.view, 1280, 820)
		tester.SetLocale("zh-Hans")
		onboarding, found := tester.Find("还没有模型服务")
		add, addFound := tester.Find("添加模型服务")
		if !found || !addFound || math.Abs(float64(onboarding.X+onboarding.W/2)-640) > 1.5 || math.Abs(float64(add.X+add.W/2)-640) > 1.5 || add.Y < onboarding.Y+onboarding.H {
			t.Fatalf("onboarding %v (found %v) and button %v (found %v) are not centered", onboarding, found, add, addFound)
		}
		if err := tester.Click("添加模型服务"); err != nil {
			t.Fatal(err)
		}
		if d.page != "providers" || !tester.HasText("从目录填充") || !tester.HasExactText("ID") {
			t.Fatalf("onboarding did not open the provider form: %q", tester.Texts())
		}
	})
}

// TestSendWithoutModel 检查没有模型时发送失败：提示是中文「还没有模型服务」，旁边有同一个「添加模型服务」入口。
func TestSendWithoutModel(t *testing.T) {
	ui.TakeTurn(t)
	d := testDesktop()
	d.getSelectedSessionTab().modelsLoaded = true
	d.getSelectedSessionTab().models = runtime.ModelList{Models: []*defs.ModelDefinition{{Ref: defs.ModelRef{ProviderID: "p", ModelID: "m"}}}}
	d.getSelectedSessionTab().composer.draft = &conversationDraft{Error: d.getErrorMessage(&runtimeclient.ResponseError{Code: -32000, Message: "no model is configured; run openvaala"}), NeedsProvider: true}
	tester := ui.NewTester(d.view, 1280, 820)
	tester.SetLocale("zh-Hans")
	if !tester.HasText("还没有模型服务") {
		t.Fatalf("texts = %q", tester.Texts())
	}
	if err := tester.Click("添加模型服务"); err != nil || d.page != "providers" {
		t.Fatalf("page=%q err=%v", d.page, err)
	}
}

// TestStartNewConversation 检查「新对话」入口：正在看对话时新对话表单照抄它的 Executor 和目录，没有看对话时保持表单；
// 设置草稿未保存时，确认放弃之后走同样的预填。
func TestStartNewConversation(t *testing.T) {
	remote := defs.Conversation{ID: "remote", ExecutorSettings: defs.ExecutorSettings{DefaultExecutorID: "ssh-a", ExecutorIDs: []string{"ssh-a"}, WorkspaceDirectories: map[string]string{"ssh-a": "/srv/app", "local": "/home"}}}
	local := defs.Conversation{ID: "local", ExecutorSettings: defs.ExecutorSettings{WorkspaceDirectories: map[string]string{"local": "/home/app"}}}
	for _, tt := range []struct {
		name                        string
		conversation                defs.Conversation
		isSettingsDirty             bool
		wantExecutor, wantDirectory string
	}{
		{"viewing conversation with default executor", remote, false, "ssh-a", "/srv/app"},
		{"viewing conversation with empty default executor", local, false, "local", "/home/app"},
		{"no conversation keeps the form", defs.Conversation{}, false, "ssh-form", "/form"},
		{"unsaved settings are confirmed first", remote, true, "ssh-a", "/srv/app"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.newExecutor, d.newDirectory = "ssh-form", "/form"
			d.workspace.record = tt.conversation
			d.workspace.record.ID = tt.conversation.ID
			if tt.isSettingsDirty {
				d.providerDraft = providerToDraft(defs.ProviderConfig{ID: "sample", Protocol: "openai_chat"})
				d.providerBaseline = providerToDraft(defs.ProviderConfig{})
			}
			d.startNewConversation()
			if tt.isSettingsDirty {
				if !d.confirmOpen || d.confirm.Kind != "navigate-conversation" || d.newExecutor != "ssh-form" || d.newDirectory != "/form" {
					t.Fatalf("confirm = %+v open=%v form = %q %q", d.confirm, d.confirmOpen, d.newExecutor, d.newDirectory)
				}
				d.submitConfirmation()
			}
			if d.newExecutor != tt.wantExecutor || d.newDirectory != tt.wantDirectory || d.workspace.record.ID != "" {
				t.Fatalf("form = %q %q conversation = %q, want %q %q and a blank conversation", d.newExecutor, d.newDirectory, d.workspace.record.ID, tt.wantExecutor, tt.wantDirectory)
			}
		})
	}
}

// TestDesktopConversationListSource 核对侧栏两种视图发出的来源筛选。
func TestDesktopConversationListSource(t *testing.T) {
	for _, tc := range []struct {
		name, source string
		archived     bool
	}{
		{"local time", "local", false},
		{"archived", "all", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 通过桌面侧栏的分页入口读取视图对应的筛选。
			d := testDesktop()
			d.window = &mygo.Window{}
			client := &conversationListClient{}
			d.client = client
			d.archived = tc.archived
			if tc.archived {
				d.loadArchivedConversations(true)
			} else {
				d.preferences.SidebarView = "time"
				d.scheduleSidebarPages(false, nil, nil)
			}
			d.tasks.Wait()
			if client.request.Archived != tc.archived || client.request.Source != tc.source {
				t.Fatalf("list request = %+v, want archived=%t source=%q", client.request, tc.archived, tc.source)
			}
		})
	}
}

type conversationListClient struct {
	runtimeclient.Client
	request   runtimeclient.ListConversationsRequest
	readCount int
	readErr   error
}

func (c *conversationListClient) ListConversations(_ context.Context, req *runtimeclient.ListConversationsRequest) (runtimeclient.ListConversationsResult, error) {
	// 1. 记录侧栏发送的筛选。
	c.request = *req
	return runtimeclient.ListConversationsResult{}, nil
}

// TestProjectWriteDialogFailure 检查改名、删除 RPC 的错误保留弹窗及具体提示。
func TestProjectWriteDialogFailure(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		lang, kind, want string
		err              error
	}{
		{"zh-CN", "rename-project", "项目名称不能为空", &runtimeclient.ResponseError{Code: -32602, Message: "project name is required"}},
		{"en", "rename-project", "Project name is required", &runtimeclient.ResponseError{Code: -32602, Message: "project name is required"}},
		{"zh-CN", "delete-project", "请先归档对话，再删除项目。", &runtimeclient.ResponseError{Code: -32000, Message: "project still has conversations"}},
		{"en", "delete-project", "Archive conversations before deleting this project.", &runtimeclient.ResponseError{Code: -32000, Message: "project still has conversations"}},
		{"en", "rename-project", "Operation failed: context deadline exceeded", context.DeadlineExceeded},
	} {
		t.Run(tc.lang+"/"+tc.kind+"/"+tc.want, func(t *testing.T) {
			d := testDesktop()
			d.preferences.Language = tc.lang
			location := defs.WorkLocation{ExecutorID: "local", Directory: "/work/a"}
			d.confirmOpen = true
			d.confirm = confirmation{Kind: tc.kind, Server: d.serverConnection, Name: "Project A", Location: location}
			tt := ui.NewTester(d.view, 280, 420)
			title := fmt.Sprintf(d.t("sidebar.project.deleteConfirm"), "Project A")
			tt.Advance(time.Second)
			before, _ := tt.Find(title)
			d.handleProjectWriteResult(d.serverConnection, location, tc.err)
			d.dialogsChanged.Notify()
			tt.Advance(time.Second)
			if !d.confirmOpen || !tt.HasText(tc.want) {
				t.Fatalf("dialog=%v texts=%v", d.confirmOpen, tt.Texts())
			}
			if tc.kind == "delete-project" {
				panel, ok := tt.Find(title)
				message, hasMessage := tt.Find(tc.want)
				confirm, hasConfirm := tt.Find(d.t("delete"))
				// 窄屏以底部面板展示，标题节点只覆盖文字，正文与按钮共享左右内距。
				if !ok || !hasMessage || !hasConfirm || panel.W == 0 || panel.W != before.W || panel.X != before.X || message.X != panel.X || message.X+message.W != confirm.X+confirm.W || message.Y < panel.Y+panel.H || message.Y+message.H > confirm.Y || panel.Y >= before.Y {
					t.Fatalf("delete message must fit above the buttons within the same dialog width: before=%+v panel=%+v message=%+v confirm=%+v", before, panel, message, confirm)
				}
			}
		})
	}
}

// TestConversationSwitchWithLatency 驱动原生工作台和真实 RPC 客户端连续切换对话。
func TestConversationSwitchWithLatency(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name       string
		cutHistory bool
	}{
		{"rapid switch", false},
		{"disconnect during first page", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const oneWay = 300 * time.Millisecond
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var cut atomic.Bool
			endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				socket, err := websocket.Accept(w, r, nil)
				if err != nil {
					return
				}
				defer socket.CloseNow()
				var replies sync.WaitGroup
				defer replies.Wait()
				for {
					var request runtimeprotocol.JSONRPCRequest
					if wsjson.Read(ctx, socket, &request) != nil {
						return
					}
					replies.Go(func() {
						select {
						case <-time.After(2 * oneWay):
						case <-ctx.Done():
							return
						}
						var params runtimeprotocol.SessionParams
						_ = json.Unmarshal(request.Params, &params)
						id := params.ConversationID
						var result any = runtimeprotocol.EmptyResult{}
						switch request.Method {
						case "initialize":
							result = runtimeprotocol.InitializeResult{ProtocolVersion: runtimeprotocol.ProtocolVersion, ServerID: "fixture"}
						case "conversation/open":
							result = runtimeprotocol.ConversationResult{Conversation: defs.Conversation{ID: id, Title: string(id), RootSessionID: "root"}}
						case "conversation/subscribe":
							result = runtimeprotocol.SubscribeConversationResult{Title: string(id)}
						case "session/subscribe":
							result = runtimeprotocol.SubscribeSessionResult{LastSavedOrdinal: 1}
						case "session/items/list":
							if id == "Final" && tc.cutHistory && cut.CompareAndSwap(false, true) {
								_ = socket.CloseNow()
								return
							}
							result = runtimeprotocol.ListItemsResult{Items: []runtimeprotocol.LoggedItem{{Ordinal: 1, Item: &defs.Item{ID: defs.ItemID(id + "-history"), Kind: defs.ItemMessage, Message: &defs.Message{From: &defs.Address{Kind: defs.IdentityUser}, Content: replaceDraftText(nil, string(id)+" history")}}}}}
						}
						_ = wsjson.Write(ctx, socket, runtimeprotocol.JSONRPCMessage{ID: request.ID, Result: result})
					})
				}
			}))
			defer endpoint.Close()
			d := testDesktop()
			d.ctx, d.foregroundCtx = ctx, ctx
			win := &testUpdateWindow{&mygo.Window{}, make(chan func(), 256)}
			d.window = win
			server := d.serverConnection
			opt := runtimeclient.NewClientOpt("ws"+strings.TrimPrefix(endpoint.URL, "http"), "")
			opt.FailRequestsWhenDisconnected = true
			client, err := runtimeclient.NewClient(opt)
			if err != nil {
				t.Fatal(err)
			}
			server.ctx, server.client = ctx, client
			d.client = client
			clientDone := make(chan struct{})
			go func() { defer close(clientDone); _ = client.Run(ctx) }()
			defer func() { cancel(); <-clientDone; d.tasks.Wait() }()
			d.preferences.Language = "en"
			d.preferences.SidebarView = "time"
			view := ui.NewTester(d.view, 1280, 820)
			wait := func(limit time.Duration, check func() bool) bool {
				t.Helper()
				deadline := time.NewTimer(limit)
				defer deadline.Stop()
				tick := time.NewTicker(20 * time.Millisecond)
				defer tick.Stop()
				for {
					select {
					case <-deadline.C:
						return false
					case event := <-client.Events():
						if status, ok := event.(*runtimeclient.ConnectionChanged); ok {
							if status.State != runtimeclient.ConnectionConnecting {
								d.handleClientEvent(server, event)
							}
						} else {
							d.handleServerEvent(server, server.foregroundEvents.Load(), event)
						}
					case <-tick.C:
						win.dispatch()
						view.Frame()
						if check() {
							return true
						}
					}
				}
			}
			server.connectionState = runtimeclient.ConnectionConnecting
			if !wait(3*time.Second, func() bool { return server.connectionState == runtimeclient.ConnectionConnected }) {
				t.Fatal("fixture did not connect")
			}
			open := func(id defs.ConversationID) context.Context {
				d.openConversation(id, "", defs.Conversation{ID: id, Title: string(id), RootSessionID: "root"})
				return d.opening.tab.readingCtx
			}
			open("Displayed")
			if !wait(5*time.Second, func() bool {
				r, found := view.Find("Displayed history")
				return found && r.H > 0
			}) {
				t.Fatal("initial history did not render")
			}
			before, _ := view.Find("Displayed history")
			old := []context.Context{open("Abandoned1")}
			for _, id := range []defs.ConversationID{"Abandoned2", "Abandoned3", "Abandoned4"} {
				wait(410*time.Millisecond, func() bool { return false })
				old = append(old, open(id))
			}
			wait(410*time.Millisecond, func() bool { return false })
			server.timePage = &sidebarConversationPage{entries: []dao.ConversationListEntry{{Conversation: defs.Conversation{ID: "Final", Title: "Final", RootSessionID: "root"}}}, loaded: true}
			d.sidebarChanged.Notify()
			start := time.Now()
			open("Final")
			view.Frame()
			if during, found := view.Find("Displayed history"); !found || before.Y != during.Y || view.HasText(d.t("loading.history")) {
				t.Errorf("切换中旧正文移动或插入了加载行：%+v → %+v，%v", before, during, view.Texts())
			}
			if _, found := view.Find(d.t("conversation.opening")); !found {
				t.Errorf("目标会话缺少侧栏加载反馈：%v", view.Texts())
			}
			if !wait(2*time.Second, func() bool {
				return view.HasText(d.t("loading.history")) && !view.HasText("Displayed history") && view.HasText("Final")
			}) {
				t.Fatalf("slow open did not switch to target and skeleton: %q", view.Texts())
			}
			for _, reading := range old {
				if reading.Err() == nil {
					t.Error("switched-away reading context was not canceled")
				}
			}
			if !wait(8*time.Second, func() bool { return view.HasText("Final history") }) {
				t.Errorf("final history still absent after %s; view: %v", time.Since(start).Round(time.Millisecond), view.Texts())
			} else {
				t.Logf("final history visible after %s", time.Since(start).Round(time.Millisecond))
			}
		})
	}
}

// openingPageClient 用可控的真实分页响应驱动窗口的异步首屏读取。
type openingPageClient struct {
	runtimeclient.Client
	history      <-chan struct{}
	modelErr     error
	modelCalls   atomic.Int32
	modelRelease <-chan struct{}
}

func (c *openingPageClient) OpenConversationSession(_ context.Context, req *runtimeclient.OpenConversationRequest) (defs.Conversation, error) {
	return defs.Conversation{ID: req.ConversationID, RootSessionID: req.SessionID}, nil
}
func (c *openingPageClient) ListItems(ctx context.Context, req *runtimeclient.ListItemsRequest) (runtimeclient.ListItemsResult, error) {
	if c.history != nil {
		select {
		case <-ctx.Done():
			return runtimeclient.ListItemsResult{}, ctx.Err()
		case <-c.history:
		}
	}
	return runtimeclient.ListItemsResult{Items: []runtimeprotocol.LoggedItem{{Ordinal: 1, Item: &defs.Item{ID: defs.ItemID(req.ConversationID + "-saved"), Kind: defs.ItemMessage, Message: &defs.Message{Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: string(req.ConversationID) + " history"}}}}}}}}, nil
}
func (c *openingPageClient) ListModels(ctx context.Context, _ *runtime.ListModelsRequest) (runtime.ModelList, error) {
	if c.modelCalls.Add(1) == 1 && c.modelErr != nil {
		select {
		case <-ctx.Done():
			return runtime.ModelList{}, ctx.Err()
		case <-c.modelRelease:
			return runtime.ModelList{}, c.modelErr
		}
	}
	return runtime.ModelList{}, nil
}

// TestSidebarConversationNavigation 检查手机各会话入口只在接受切换后收起侧栏。
func TestSidebarConversationNavigation(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name         string
		search       bool
		enter        bool
		notification bool
		dirty        bool
		stale        bool
	}{
		{name: "conversation row"},
		{name: "search result", search: true},
		{name: "search Enter", search: true, enter: true},
		{name: "notification", notification: true},
		{name: "dirty settings", dirty: true},
		{name: "expired connection", stale: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(true)
			d.preferences.SidebarView = "time"
			openIdleConversation(d, "")
			server := d.serverConnection
			target := defs.Conversation{ID: "target", RootSessionID: "target-root", Title: "Target conversation", UpdatedAt: 1}
			entry := dao.ConversationListEntry{Conversation: target}
			listed := entry
			if tc.search {
				listed.Conversation.Title = "Sidebar conversation"
			}
			server.timePage = &sidebarConversationPage{loaded: true, entries: []dao.ConversationListEntry{listed}}
			tt := ui.NewTester(d.view, 390, 844)
			defer tt.Close()
			d.preferences.Workspace.ShowSidebar()
			tt.Advance(time.Second)
			if !tt.HasText(listed.Conversation.Title) {
				t.Fatal("侧栏未打开", tt.Texts())
			}
			if tc.search {
				d.conversationSearch = "target"
				d.openSidebarSearch()
				tt.Advance(time.Second)
				server.searchPage = &sidebarConversationPage{loaded: true, entries: []dao.ConversationListEntry{entry}}
				d.sidebarChanged.Notify()
				tt.Frame()
				if !d.sidebarSearchOpen || !tt.HasText(target.Title) {
					t.Fatal("搜索结果未打开", tt.Texts())
				}
			}
			if tc.dirty {
				d.providerDraft = &providerDraft{ID: "unsaved"}
			}
			if tc.stale {
				delete(d.serverConnections, server.profileID)
				d.openSidebarConversation(server, target)
				d.serverConnections[server.profileID] = server
			} else if tc.enter {
				tt.Key(0, ui.KeyEnter)
			} else if tc.notification {
				win := &notificationNavigationWindow{testUpdateWindow{updates: make(chan func(), 4)}}
				d.window = win
				d.handleConversationNotificationClick(server, target)
				win.dispatch()
				defer d.tasks.Wait()
			} else {
				bounds, ok := tt.Find(target.Title)
				if !ok {
					t.Fatal("找不到会话行", tt.Texts())
				}
				tt.FingerDown(bounds.Center())
				tt.FingerUp(bounds.Center())
			}
			if tc.dirty || tc.stale {
				if d.opening != nil || d.confirmOpen != tc.dirty {
					t.Fatal("未拒绝这次切换")
				}
				if tc.dirty {
					d.confirmOpen = false
					d.dialogsChanged.Notify()
				}
			} else {
				if d.opening == nil || d.opening.tab.workspace.record.ID != target.ID {
					t.Fatal("未切换到目标会话", tt.Texts())
				}
				firstPage := make(chan conversationFirstPage, 1)
				firstPage <- conversationFirstPage{}
				d.opening.firstPage = firstPage
				d.showOpeningPage(d.opening)
				if d.workspace.record.ID != target.ID {
					t.Fatal("未提交目标会话")
				}
			}
			tt.Advance(time.Second)
			if _, open := tt.Find(d.t("search.conversations")); open != (tc.dirty || tc.stale) {
				t.Fatalf("侧栏打开=%v，界面=%v", open, tt.Texts())
			}
		})
	}
}

// notificationNavigationWindow 在测试中只把通知的窗口操作留在系统外。
type notificationNavigationWindow struct{ testUpdateWindow }

func (*notificationNavigationWindow) Restore() {}
func (*notificationNavigationWindow) Show()    {}
func (*notificationNavigationWindow) Focus()   {}

// finishTestNavigation 让原生导航用例等待订阅、异步分页和实际的工作台提交帧。
func finishTestNavigation(t *testing.T, d *Desktop) {
	t.Helper()
	if d.opening == nil {
		t.Fatal("navigation did not request a conversation")
	}
	target, conv := d.opening.tab.getReadingTarget(), d.opening.tab.workspace.record
	// 1. 连接无头用例的分页客户端，恢复原先等待连接的打开请求。
	server := target.server
	client, window := server.client, d.window
	win := &testUpdateWindow{Window: &mygo.Window{}, updates: make(chan func(), 64)}
	server.client, d.window = &openingPageClient{Client: &sidebarReleaseClient{}}, win
	defer func() { d.tasks.Wait(); server.client, d.window = client, window }()
	server.connectionState = runtimeclient.ConnectionConnected
	target = d.getSelectedReadingTarget()
	conv.ID = target.ConversationID
	if conv.RootSessionID == "" {
		conv.RootSessionID = target.SessionID
	}
	if conv.RootSessionID == "" {
		conv.RootSessionID = "root"
	}
	sessionID := target.SessionID
	if sessionID == "" {
		sessionID = conv.RootSessionID
	}
	// 2. 同步后等待首屏 RPC 结束，再绘制下一帧。
	d.handleClientEvent(server, &runtimeclient.ConversationSynced{OpenRequest: target.Request, ConversationID: conv.ID, Conversation: conv, SessionInfos: []runtime.SessionRuntimeInfo{{Session: defs.Session{ID: sessionID, AgentName: "default"}}}})
	d.handleClientEvent(server, &runtimeclient.SessionSynced{ConversationID: conv.ID, SessionID: sessionID})
	d.tasks.Wait()
	win.dispatch()
	tester := ui.NewTester(d.view, 1280, 820)
	if d.opening != nil || !tester.HasText(string(conv.ID)+" history") {
		t.Fatalf("first page not visible: %s", tester.Texts())
	}
}

// TestOpeningConversation 检查异步打开、迟到的同目标快照、首屏降级和订阅期间收到的条目。
func TestOpeningConversation(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name                               string
		replace, modelFailure, openFailure bool
	}{
		{name: "history and live updates"}, {name: "only last open commits", replace: true}, {name: "model failure still shows history", modelFailure: true}, {name: "open failure switches title and retries", openFailure: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			openIdleConversation(d, "")
			d.workspace.record.Title = "Displayed A"
			win := &testUpdateWindow{Window: &mygo.Window{}, updates: make(chan func(), 64)}
			d.window = win
			history := make(chan struct{})
			modelRelease := make(chan struct{})
			client := &openingPageClient{history: history, modelRelease: modelRelease}
			d.ctx = t.Context()
			if tc.modelFailure {
				client.modelErr = fmt.Errorf("model catalog unavailable")
			}
			d.client = client
			d.getSelectedSessionTab().readingCtx = t.Context()
			d.preferences.Language = "en"
			tt := ui.NewTester(d.view, 1280, 820)
			defer tt.Close()
			// 1. 点新目标后原对话保留，旧输入不能发送。
			open := func(id defs.ConversationID) readingTarget {
				d.openConversation(id, "root", defs.Conversation{ID: id, Title: "Title " + string(id), RootSessionID: "root"})
				return d.getSelectedReadingTarget()
			}
			synced := func(target readingTarget) {
				d.handleClientEvent(d.serverConnection, &runtimeclient.ConversationSynced{OpenRequest: target.Request, ConversationID: target.ConversationID, Conversation: defs.Conversation{ID: target.ConversationID, RootSessionID: "root", Title: "Title " + string(target.ConversationID)}, SessionInfos: []runtime.SessionRuntimeInfo{{Session: defs.Session{ID: "root", AgentName: "default"}}}})
				d.handleClientEvent(d.serverConnection, &runtimeclient.SessionSynced{ConversationID: target.ConversationID, SessionID: "root"})
			}
			b := open("B")
			tt.Frame()
			if !tt.HasText("Displayed A") || d.isDraftTargetReady(d.getSelectedSessionTab(), draftKey{d.serverID, d.workspace.record.ID}) {
				t.Fatal("old conversation changed or accepted a submission")
			}
			var openingEditor ui.AccessInfo
			if tc.openFailure {
				d.handleReadingFailed(b, fmt.Errorf("offline"))
				tt.Frame()
				if tt.HasText("Displayed A") || !tt.HasText("Title B") || !tt.HasText("Retry") || !strings.Contains(strings.Join(tt.Texts(), "\n"), "offline") {
					t.Fatal(tt.Texts())
				}
				var ok bool
				openingEditor, ok = tt.AccessByRole(ui.RoleTextField, d.t("message"))
				send, sends := tt.AccessByRole(ui.RoleButton, d.t("send"))
				if !ok || !sends || !send.Disabled {
					t.Fatal("打开失败时输入框应保留，发送应禁用")
				}
				if err := tt.Click("Retry"); err != nil {
					t.Fatal(err)
				}
				if editor, ok := tt.AccessByRole(ui.RoleTextField, d.t("message")); !ok || editor.ID != openingEditor.ID || editor.Bounds != openingEditor.Bounds {
					t.Fatalf("重试时输入框变化：%v -> %v", openingEditor, editor)
				}
				b = d.getSelectedReadingTarget()
			}
			synced(b)
			target := b
			if tc.replace {
				target = open("C")
				synced(target)
				target = open("B")
				synced(b)
				if d.opening.conversationSynced {
					t.Fatal("stale B subscription accepted")
				}
				d.handleReadingFailed(b, fmt.Errorf("stale"))
				synced(target)
			}
			// 2. 已落盘的历史与期间收到的同一条流式消息只出现一次，另一个实时条目仍保留。
			for _, id := range []defs.ItemID{defs.ItemID(target.ConversationID + "-saved"), "live"} {
				d.handleClientEvent(d.serverConnection, &runtimeclient.ItemChanged{ConversationID: target.ConversationID, SessionID: "root", Item: &defs.Item{ID: id, Kind: defs.ItemMessage, Message: &defs.Message{Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: string(id)}}}}}})
			}
			tt.Frame()
			// 首次打开仍显示原对话，重试停在目标对话上。
			if tt.HasText("live") || tt.HasText("Displayed A") == tc.openFailure {
				t.Fatal("partial destination became visible")
			}
			close(history)
			select {
			case update := <-win.updates:
				update()
			case <-time.After(time.Second):
				t.Fatal("history did not reach window")
			}
			win.dispatch()
			tt.Advance(time.Second)
			tab := d.getSelectedSessionTab()
			if d.opening != nil || tab.getReadingTarget() != target || len(tab.items) != 2 || tab.items[0].Ordinal != 1 || !tt.HasText("B history") || !tt.HasText("live") || tt.HasText(d.t("loading.history")) {
				t.Fatalf("wrong first page while model listing is independent: %q", tt.Texts())
			}
			if tc.openFailure {
				if editor, ok := tt.AccessByRole(ui.RoleTextField, d.t("message")); !ok || editor.ID != openingEditor.ID || editor.Bounds != openingEditor.Bounds {
					t.Fatalf("首屏完成时输入框变化：%v -> %v", openingEditor, editor)
				}
			}
			close(modelRelease)
			d.tasks.Wait()
			win.dispatch()
			tt.Advance(time.Second)
			if tc.modelFailure {
				if tab.modelError == nil || tt.HasText("model catalog unavailable") || len(d.pendingToasts) != 0 {
					t.Fatalf("model failure escaped dropdown: %q", tt.Texts())
				}
				if err := tt.Click("Model"); err != nil {
					t.Fatal(err)
				}
				tt.Advance(time.Second)
				if !tt.HasText("model catalog unavailable") || !tt.HasText("Retry") || tt.HasText(d.t("no.matching.models")) {
					t.Fatalf("model dropdown did not show retry: %q", tt.Texts())
				}
				if err := tt.Click("Retry"); err != nil {
					t.Fatal(err)
				}
				d.tasks.Wait()
				win.dispatch()
			}
			if !tab.modelsLoaded || tab.modelError != nil {
				t.Fatalf("model catalog did not recover: %v", tab.modelError)
			}
		})
	}
}

// TestConversationOpeningKeepsTitle 检查等待和读取失败时对话标题已经在加载完成后的位置，并且还不能改名或打开菜单。
func TestConversationOpeningKeepsTitle(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name, style string
		width       float32
		mobile      bool
		external    bool
	}{
		{"standard", "workbench", 1100, false, false},
		{"floating", "floating", 1100, false, false},
		{"minimal", "sharp", 1100, false, false},
		{"narrow", "workbench", 450, false, false},
		{"phone", "workbench", 390, true, false},
		{"external", "workbench", 1100, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 从一个已打开的对话进入首屏被挡住的另一个对话。
			d := testDesktop()
			d.ctx = t.Context()
			d.preferences.Language, d.preferences.Style = "en", tc.style
			d.preferences.Workspace.SidebarOpen = false
			d.mobilePlatform = &tc.mobile
			openIdleConversation(d, "")
			d.workspace.record.Title = "Previous conversation"
			win := &testUpdateWindow{Window: &mygo.Window{}, updates: make(chan func(), 64)}
			d.window = win
			history := make(chan struct{})
			d.client = &openingPageClient{history: history}
			tt := ui.NewTester(d.view, tc.width, 680)
			defer tt.Close()
			wait := func(visible func() bool) {
				t.Helper()
				timeout := time.After(3 * time.Second)
				for !visible() {
					select {
					case update := <-win.updates:
						update()
						tt.Frame()
					case <-timeout:
						t.Fatal(tt.Texts())
					}
				}
			}
			const title = "Destination conversation"
			getTitle := func() ui.Rect {
				t.Helper()
				count := 0
				for _, text := range tt.Texts() {
					if text == title {
						count++
					}
				}
				bounds, found := tt.Find(title)
				want := 1
				if tc.mobile {
					if _, actionable := tt.AccessByRole(ui.RoleButton, title); actionable {
						want++ // 标题按钮的辅助名称与可见标题相同。
					}
				}
				if !found || count != want {
					t.Fatalf("title count %d: %q", count, tt.Texts())
				}
				return bounds
			}
			// 点标题和标签栏按钮都不应打开改名框或菜单；手机布局没有这些按钮。
			checkActionsBlocked := func(bounds ui.Rect) {
				t.Helper()
				tt.ClickCount(ui.Point{X: bounds.X + bounds.W/2, Y: bounds.Y + bounds.H/2}, 2)
				_ = tt.Click(d.t("pane.split"))
				_ = tt.Click(d.t("conversation.actions"))
				tt.Frame()
				if d.locationOpen.Peek() || d.titleEditingID != "" || tt.HasText(d.t("pane.split.right")) || tt.HasText(d.t("rename")) {
					t.Fatalf("actions before first page: editing=%q %q", d.titleEditingID, tt.Texts())
				}
			}
			record := defs.Conversation{ID: "destination", RootSessionID: "root", Title: title}
			root := defs.Session{ID: record.RootSessionID, ConversationID: record.ID, AgentName: "default"}
			if tc.external { // 左侧列表已经带着外部 Agent，标题前的品牌图标加载中就要占位。
				root.AgentName, root.External = "codex", &defs.ExternalSession{AgentType: "acp"}
				d.serverConnection.timePage = &sidebarConversationPage{entries: []dao.ConversationListEntry{{Conversation: record, RootSession: root}}}
			}
			d.openConversation(record.ID, record.RootSessionID, record)
			tt.Frame()
			wait(func() bool { return tt.HasText(title) && !tt.HasText("Previous conversation") })
			loading := getTitle()
			checkActionsBlocked(loading)
			// 2. 读取失败后通过正文按钮重试，再交付首屏。
			d.handleReadingFailed(d.getSelectedReadingTarget(), fmt.Errorf("fixture offline"))
			tt.Frame()
			failed := getTitle()
			checkActionsBlocked(failed)
			if err := tt.Click("Retry"); err != nil {
				t.Fatal(err)
			}
			// 重试后直接是本对话的骨架，不闪回上一个对话。
			tt.Frame()
			if getTitle() != failed || tt.HasText("Previous conversation") || !tt.HasText(d.t("loading.history")) {
				t.Fatal("retry left the conversation", tt.Texts())
			}
			target := d.getSelectedReadingTarget()
			d.handleClientEvent(d.serverConnection, &runtimeclient.ConversationSynced{OpenRequest: target.Request, ConversationID: record.ID, Conversation: record, SessionInfos: []runtime.SessionRuntimeInfo{{Session: root}}})
			d.handleClientEvent(d.serverConnection, &runtimeclient.SessionSynced{ConversationID: record.ID, SessionID: record.RootSessionID})
			close(history)
			wait(func() bool { return tt.HasText("destination history") })
			loaded := getTitle()
			t.Logf("title bounds: loading=%v failed=%v loaded=%v", loading, failed, loaded)
			// 宽度里含标题前的品牌图标。
			if !tc.mobile && (loading != loaded || failed != loaded) || tc.mobile && (loading.X != loaded.X || failed.X != loaded.X) {
				t.Fatal("conversation title moved")
			}
			// 3. 首屏就绪后同一个按钮能打开菜单。
			if !tc.mobile {
				if err := tt.Click(d.t("pane.split")); err != nil || !tt.HasText(d.t("pane.split.right")) {
					t.Fatal("split menu after first page", err, tt.Texts())
				}
			}
			d.tasks.Wait()
			win.dispatch()
		})
	}
}

// sessionFooterFixture 分别提供根 Agent 和正在阅读的子 Agent 的模型及用量。
func sessionFooterFixture(kind string) *Desktop {
	d := testDesktop()
	openIdleConversation(d, "")
	d.preferences.Language = "en"
	d.getSelectedSessionTab().modelsLoaded = true
	name := "Atlas"
	ref := defs.ModelRef{ProviderID: "fixture", ModelID: "atlas"}
	d.workspace.sessionInfos[0].Session.AgentName = "main"
	d.workspace.sessionInfos[0].Session.Model = defs.ModelSelection{Ref: ref, ReasoningEffort: "low"}
	info := d.workspace.sessionInfos[0]
	if kind != "root" {
		info.Session.ID = "child"
		info.Session.TaskName = "Review"
		info.Session.AgentName = "reviewer"
		info.Session.Model.ReasoningEffort = "high"
		d.openSessionTab(d.workspace, d.workspace.layout, "child")
	}
	if kind == "running" {
		info.ActiveTurnID = "running-turn"
	}
	if kind == "acp" {
		name = "Nova"
		info.Session.AgentName = "Codex"
		info.Session.External = &defs.ExternalSession{AgentType: defs.AgentTypeACP}
		ref = defs.ModelRef{ProviderID: "Codex", ModelID: "nova"}
		d.getSelectedSessionTab().externalOptions = &defs.ExternalOptions{Model: &defs.ExternalOptionGroup{CurrentValue: "nova"}, Thought: &defs.ExternalOptionGroup{ID: "thinking", Kind: "config", CurrentValue: "deep", Options: []defs.ExternalOptionChoice{{Value: "deep", Label: "Deep"}, {Value: "quick", Label: "Quick"}}}, Mode: &defs.ExternalOptionGroup{ID: "mode", Kind: "mode", Label: "Mode", CurrentValue: "plan", Options: []defs.ExternalOptionChoice{{Value: "plan", Label: "Plan"}, {Value: "edit", Label: "Edit"}}}}
	}
	info.Context = runtime.ContextUsage{Source: runtime.ContextUsageSourceActual, Tokens: 4096, Window: 16384}
	if kind == "root" {
		d.workspace.sessionInfos[0] = info
	} else if kind != "unknown" {
		d.workspace.sessionInfos = append(d.workspace.sessionInfos, info)
	}
	d.workspace.getRootSessionTab().models = runtime.ModelList{Models: []*defs.ModelDefinition{{Ref: ref, DisplayName: name, ReasoningEfforts: []string{"low", "high"}}}}
	return d
}

// TestSessionFooter 检查子会话共享 Agent 和模型控件，但不建立新的发送入口。
func TestSessionFooter(t *testing.T) {
	ui.TakeTurn(t)
	for _, kind := range []string{"idle", "running", "acp", "root", "unknown", "detached"} {
		t.Run(kind, func(t *testing.T) {
			d := sessionFooterFixture(kind)
			if kind == "detached" {
				d.workspace.sessionInfos[1].Session.DetachedConversationID = "new"
			}
			tt := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.conversationView() })
			}, 820, 360)
			child := kind != "root"
			if tt.HasText(d.t("add.files")) == child || tt.HasText(d.t("workspace")) == child || tt.HasText(d.t("send")) == child || tt.HasText(d.t("compact.context")) || tt.HasText(d.t("stop")) {
				t.Fatal(tt.Texts())
			}
			if child {
				for _, label := range []string{"context.usage", "message.input"} {
					if tt.HasText(d.t(label)) {
						t.Fatalf("read-only page contains %s", label)
					}
				}
				return
			}
			if !tt.HasText(d.t("model")) {
				t.Fatal(tt.Texts())
			}
			if err := tt.Click(d.t("model")); err != nil {
				t.Fatal(err)
			}
			pickerMarker := d.t("filter.provider.model")
			if kind == "acp" {
				pickerMarker = "Codex"
			}
			if got := tt.HasText(pickerMarker); got != (kind != "unknown" && kind != "detached") {
				t.Fatalf("model picker opened=%v: %q", got, tt.Texts())
			}
		})
	}
}

// TestComposerModelAndUsage 检查模型记录缺少服务名时的标签和三种上下文读数。
func TestComposerModelAndUsage(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name   string
		source runtime.ContextUsageSource
		window int64
		value  string
	}{{"measured", runtime.ContextUsageSourceActual, 16384, "25%"}, {"tokens only", runtime.ContextUsageSourceActual, 0, "≈4.1K"}, {"unknown", runtime.ContextUsageSourceUnknown, 0, "Unknown context"}} {
		t.Run(tc.name, func(t *testing.T) {
			d := sessionFooterFixture("root")
			d.workspace.sessionInfos[0].Session.Model.Ref = defs.ModelRef{ModelID: "sonnet"}
			d.workspace.sessionInfos[0].Context.Source = tc.source
			d.workspace.sessionInfos[0].Context.Window = int(tc.window)
			tt := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.conversationView() })
			}, 900, 360)
			if !tt.HasText("sonnet") || tt.HasText("/sonnet") || !tt.HasText(tc.value) || !tt.HasText(d.t("context.usage")) {
				t.Fatal(tt.Texts())
			}
		})
	}
}

// TestComposerContextUsageButton 检查用量按钮的常态底色、悬停反馈和详情弹层。
func TestComposerContextUsageButton(t *testing.T) {
	ui.TakeTurn(t)
	for _, tt := range []struct{ style, palette string }{{"workbench", "one"}, {"floating", "crimson"}, {"floating", "neutral"}, {"floating", "catppuccin"}} {
		t.Run(tt.style+"/"+tt.palette, func(t *testing.T) {
			d := sessionFooterFixture("root")
			d.preferences.Style, d.preferences.Palette = tt.style, tt.palette
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.conversationView() })
			}, 900, 360)
			label := d.t("context.usage")
			ring, ok := tester.Find(label)
			if !ok {
				t.Fatal("missing context usage button")
			}
			x, y := int(ring.X), int(ring.Y+ring.H/2)
			background := tester.Image().RGBAAt(x-1, y)
			for _, dx := range []int{0, 2} {
				if got := tester.Image().RGBAAt(x+dx, y); got != background {
					t.Errorf("resting usage button pixel %d = %v, want toolbar background %v", dx, got, background)
				}
			}
			tester.MoveTo(ui.Point{X: ring.X + ring.W/2, Y: float32(y)})
			if tester.Image().RGBAAt(x+2, y) == background {
				t.Error("hover did not paint the context usage button")
			}
			if err := tester.Click(label); err != nil || !tester.HasText(d.t("compact.context")) {
				t.Fatalf("context usage details did not open: %v", err)
			}
		})
	}
}

// TestConversationLoadingPlacement 检查空阅读区的提示居中，翻页进度及重试与第一条消息留出间距。
func TestConversationLoadingPlacement(t *testing.T) {
	ui.TakeTurn(t)
	for _, state := range []string{"first open", "restore", "earlier", "retry"} {
		t.Run(state, func(t *testing.T) {
			d := testDesktop()
			d.preferences.Language = "en"
			openIdleConversation(d, "")
			d.getSelectedSessionTab().historyLoading = true
			label := "Loading history"
			paged := state == "earlier" || state == "retry"
			if paged {
				d.getSelectedSessionTab().itemCursor = 10
				d.getSelectedSessionTab().items = []viewItem{{Item: &defs.Item{ID: "visible", Kind: defs.ItemMessage, ModelCallID: "m", Message: &defs.Message{Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: "Visible message"}}}}}}}
				label = "Loading earlier messages"
			}
			render := func() { d.applyAppearance(); d.conversationView() }
			switch state {
			case "first open":
				d.workspace = newDesktopConversation(readingTarget{server: d.serverConnection}, defs.Conversation{})
				d.opening = &conversationOpening{tab: newDesktopConversation(readingTarget{server: d.serverConnection, ConversationID: "next"}, defs.Conversation{}).getRootSessionTab()}
				d.getSelectedSessionTab().historyLoading = false
				d.preferences.Workspace.SidebarOpen = false
				d.preferences.Workspace.Right.Open = false
				render = d.view
				label = d.t("loading.history")
			case "restore":
				d.getSelectedSessionTab().historyLoading = false
				d.getSelectedSessionTab().historyRestoring = true
				label = d.t("restoring.external.history")
			case "retry":
				d.getSelectedSessionTab().historyLoading = false
				d.getSelectedSessionTab().historyError = fmt.Errorf("page unavailable")
				label = "Retry"
			}
			tt := ui.NewTester(render, 1000, 600)
			r, ok := tt.Find(label)
			if !ok {
				t.Fatal(tt.Texts())
			}
			if !paged {
				maxY := float32(310)
				if state == "first open" {
					maxY = 350
				}
				if x, y := r.X+r.W/2, r.Y+r.H/2; math.Abs(float64(x-500)) > 16 || y < 230 || y > maxY {
					t.Fatalf("loading not centered: %+v", r)
				}
				return
			}
			center := r.X + r.W/2 - 11 // 14pt 转圈与 8pt 间距。
			if state == "retry" {
				reason, ok := tt.Find("Couldn't load earlier messages: page unavailable")
				if !ok {
					t.Fatal(tt.Texts())
				}
				center = (min(reason.X, r.X) + max(reason.X+reason.W, r.X+r.W)) / 2
			}
			first, ok := tt.Find("Visible message")
			if !ok || r.Y+r.H > first.Y-8 || math.Abs(float64(center-(first.X+first.W/2))) > 1 {
				t.Fatalf("status %+v; first message %+v", r, first)
			}
		})
	}
}

type switchAgentClient struct {
	runtimeclient.Client
	requests []runtimeprotocol.SetSessionAgentParams
	selected []runtimeclient.SetSessionModelRequest
	options  []runtimeprotocol.SetSessionOptionParams
	models   []runtime.ListModelsRequest
}

func (c *switchAgentClient) SetSessionAgent(_ context.Context, p *runtimeprotocol.SetSessionAgentParams) (defs.Session, error) {
	c.requests = append(c.requests, *p)
	r := defs.Session{ID: p.SessionID, ConversationID: p.ConversationID, AgentName: p.AgentName}
	if p.AgentName == "remote" {
		r.External = &defs.ExternalSession{AgentType: defs.AgentTypeACP}
	}
	return r, nil
}
func (c *switchAgentClient) ListModels(_ context.Context, p *runtime.ListModelsRequest) (runtime.ModelList, error) {
	c.models = append(c.models, *p)
	return runtime.ModelList{}, nil
}

func (c *switchAgentClient) SetSessionModel(_ context.Context, p *runtimeclient.SetSessionModelRequest) (defs.Session, error) {
	c.selected = append(c.selected, *p)
	return defs.Session{}, nil
}
func (c *switchAgentClient) SetSessionOption(_ context.Context, p *runtimeprotocol.SetSessionOptionParams) error {
	c.options = append(c.options, *p)
	return nil
}

// TestSessionAgentPicker 用真实选择器验证主会话、子会话、运行状态和跨驱动确认。
func TestSessionAgentPicker(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		kind, next string
		cancel     bool
	}{{"root", "writer", false}, {"idle", "writer", false}, {"root", "remote", true}, {"idle", "remote", false}, {"acp", "writer", false}, {"acp", "remote", true}, {"running", "writer", false}, {"root", "Luna", false}, {"idle", "Luna", false}, {"acp", "Luna", false}, {"handoff", "Luna", false}, {"acp", "Luna", true}, {"acp", "Next", false}, {"acp", "remote", false}} {
		t.Run(tc.kind+"-"+tc.next, func(t *testing.T) {
			kind := tc.kind
			if kind == "handoff" {
				kind = "acp"
			}
			d := sessionFooterFixture(kind)
			if tc.kind == "handoff" {
				d.workspace.sessionInfos[1].Session.AgentHandoff = &defs.AgentHandoff{PreviousAgent: "writer", PreviousModel: defs.ModelSelection{Ref: defs.ModelRef{ProviderID: "fixture", ModelID: "atlas"}}}
			}
			tab := d.getSelectedSessionTab()
			tab.readingReady = true
			tab.items = []viewItem{{Ordinal: 1, Item: &defs.Item{Kind: defs.ItemMessage, ID: "old", Message: &defs.Message{}}}}
			if tc.kind == "root" {
				d.workspace.sessionInfos = append(d.workspace.sessionInfos, runtime.SessionRuntimeInfo{Session: defs.Session{ID: "other"}, ActiveTurnID: "busy"})
			}
			d.agents = []runtime.AgentInfo{{Name: "default"}, {Name: "writer"}, {Name: "remote", Type: defs.AgentTypeACP}, {Name: "Codex", Type: defs.AgentTypeACP}}
			tab.models.Models = []*defs.ModelDefinition{{Ref: defs.ModelRef{ProviderID: "fixture", ModelID: "luna"}, DisplayName: "Luna"}, {Ref: defs.ModelRef{ProviderID: "remote", ModelID: "nova"}, DisplayName: "Remote Star"}, {Ref: defs.ModelRef{ProviderID: "Codex", ModelID: "next"}, DisplayName: "Next"}}

			client := &switchAgentClient{}
			d.client = client
			win := &testUpdateWindow{updates: make(chan func(), 16)}
			d.window = win
			tt := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.conversationView() })
				d.confirmationView()
			}, 820, 600)
			defer tt.Close()
			click := func(label string) {
				t.Helper()
				if err := tt.Click(label); err != nil {
					t.Fatal(err, tt.Texts())
				}
				tt.Advance(time.Second)
			}
			if tt.HasText(d.t("session.agent.switch")) {
				t.Fatal("仍有独立 Agent 选择器")
			}
			click(d.t("model"))
			if tc.kind == "running" {
				if !tt.HasExactText("reviewer / fixture") || tt.HasExactText("writer / fixture") || tt.HasExactText("remote") {
					t.Fatal("运行时只应显示当前 Agent 的模型", tt.Texts())
				}
				return
			}
			label := tc.next
			switch {
			case label == "remote":
				label = "Remote Star"
			case label == "writer" || tc.kind == "handoff":
				label = "writer / fixture"
			case label == "Luna" && tc.kind == "root":
				label = "main / fixture"
			case label == "Luna" && tc.kind == "idle":
				label = "reviewer / fixture"
			}
			tt.Type(label)
			tt.Key(0, ui.KeyEnter)
			tt.Advance(time.Second)
			if kind == "acp" && tc.next != "Next" || tc.next == "remote" {
				if !tt.HasText(d.t("session.agent.handoff")) {
					t.Fatal(tt.Texts())
				}
				if tc.cancel {
					tt.Key(0, ui.KeyEscape)
					tt.Advance(time.Second)
				} else {
					tt.Key(0, ui.KeyEnter)
					tt.Advance(time.Second)
				}
			}
			d.tasks.Wait()
			win.dispatch()
			d.tasks.Wait()
			win.dispatch()
			tt.Frame()
			if tc.cancel {
				if len(client.requests) != 0 || len(client.selected) != 0 || len(client.options) != 0 || d.confirmOpen {
					t.Fatal(client.requests)
				}
				return
			}
			want := tc.next
			if tc.next == "Next" {
				if len(client.options) != 1 || client.options[0].Kind != "model" || client.options[0].Value != "next" || len(client.requests) != 0 {
					t.Fatal(client.options, client.requests)
				}
				return
			}
			if tc.next == "Luna" {
				if kind != "acp" {
					if len(client.selected) != 1 || client.selected[0].SessionID != tab.sessionID || client.selected[0].Model.Ref.String() != "fixture/luna" || len(client.requests) != 0 {
						t.Fatal(client.selected, client.requests)
					}
					return
				}
				want = "default"
				if tc.kind == "handoff" {
					want = "writer"
				}
				if len(client.requests) != 1 || client.requests[0].Model.Ref.String() != "fixture/luna" || len(client.selected) != 0 {
					t.Fatal(client.requests, client.selected)
				}
			}
			if tc.next == "writer" && (len(client.requests) != 1 || client.requests[0].Model.Ref.String() != "fixture/luna" || len(client.selected) != 0) {
				t.Fatal(client.requests, client.selected)
			}
			if tc.next == "remote" && (len(client.requests) != 1 || len(client.requests[0].InitialOptions) != 1 || client.requests[0].InitialOptions[0].Value != "nova") {
				t.Fatal(client.requests)
			}
			if len(client.requests) != 1 || client.requests[0].SessionID != tab.sessionID || tab.getSessionInfo().Session.AgentName != want || len(client.models) != 1 || client.models[0].AgentName != want || client.models[0].SessionID != "" || client.models[0].ConversationID != "" || len(tab.items) != 1 || tab.items[0].Item.ID != "old" {
				t.Fatal(client.requests, client.models, tab.getSessionInfo().Session.AgentName, tt.Texts())
			}
		})
	}
}

// TestComposerModelEffort 检查窄屏工具栏显示实际生效的模型和推理强度。
func TestComposerModelEffort(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name, requested, defaultEffort, label string
		efforts                               []string
	}{
		{"explicit", "xhigh", "low", "xhigh", []string{"low", "xhigh"}},
		{"default", "", "low", "low", []string{"low", "high"}},
		{"unsupported", "max", "low", "low", []string{"low", "high"}},
		{"no default", "", "", "", []string{"low", "high"}},
		{"no efforts", "high", "", "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(true)
			d.preferences.Language = "zh-CN"
			d.newEffort = tc.requested
			tab := d.getSelectedSessionTab()
			ref := defs.ModelRef{ProviderID: "fixture", ModelID: "atlas"}
			tab.models = runtime.ModelList{AgentDefaultModel: ref, Models: []*defs.ModelDefinition{{Ref: ref, DisplayName: "Atlas", ReasoningEfforts: tc.efforts, DefaultReasoningEffort: tc.defaultEffort}}}
			tt := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Justify(s.End)).Children(func() { d.composerView(tab, nil) })
			}, 390, 844)
			defer tt.Close()
			tt.Advance(time.Second)
			if !tt.HasExactText("Atlas") || tt.HasExactText("xhigh") != (tc.label == "xhigh") || tt.HasExactText("low") != (tc.label == "low") {
				t.Fatalf("want Atlas + %q, got %s", tc.label, tt.Texts())
			}
		})
	}
}

// TestComposerAutomaticEffort 验证宽屏改回自动时不切换模型。
func TestComposerAutomaticEffort(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name, defaultEffort, label string
		draft, disabled            bool
	}{
		{"draft", "low", "low", true, false},
		{"session", "low", "low", false, false},
		{"no configured default", "", "high", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 以非 Agent 默认模型的显式高档开始。
			d := testDesktop()
			d.preferences.Language = "en"
			model := defs.ModelRef{ProviderID: "fixture", ModelID: "atlas"}
			client := &switchAgentClient{}
			win := &testUpdateWindow{updates: make(chan func(), 4)}
			if tc.draft {
				d.newModel, d.newEffort = model.String(), "high"
			} else {
				openIdleConversation(d, "")
				d.client, d.window = client, win
				d.workspace.sessionInfos[0].Session.Model = defs.ModelSelection{Ref: model, ReasoningEffort: "high"}
			}
			tab := d.getSelectedSessionTab()
			tab.models = runtime.ModelList{
				AgentDefaultModel: defs.ModelRef{ProviderID: "fixture", ModelID: "default"},
				Models:            []*defs.ModelDefinition{{Ref: model, DisplayName: "Atlas", ReasoningEfforts: []string{"low", "high"}, DefaultReasoningEffort: tc.defaultEffort}},
			}
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Justify(s.End)).Children(func() { d.composerView(tab, nil) })
			}, 900, 600)
			defer tester.Close()
			// 2. 打开推理档位下拉，选择自动或检查该项不可用。
			if err := tester.Click(d.t("reasoning.effort")); err != nil {
				t.Fatal(err, tester.Texts())
			}
			choice, found := tester.AccessByRole(ui.RoleListItem, "Automatic")
			if !found || choice.Disabled != tc.disabled {
				t.Fatalf("automatic option: %+v, found=%v", choice, found)
			}
			if !tc.disabled {
				if err := tester.Click("Automatic"); err != nil {
					t.Fatal(err)
				}
			}
			d.tasks.Wait()
			win.dispatch()
			tester.Advance(time.Second)
			if !tester.HasText(tc.label) || !tester.HasText("Atlas") {
				t.Fatalf("want Atlas + %q, got %v", tc.label, tester.Texts())
			}
			if tc.draft && (d.newModel != model.String() || d.newEffort != "") {
				t.Fatalf("draft selection: model=%q, effort=%q", d.newModel, d.newEffort)
			}
			if !tc.draft && !tc.disabled && (len(client.selected) != 1 || client.selected[0].Model != (defs.ModelSelection{Ref: model, ReasoningEffort: "low"})) {
				t.Fatalf("session selection: %+v", client.selected)
			}
		})
	}
}

// TestAgentPickerPhone 在实际输入区检查窄屏布局、外部选项和原生推理设置。
func TestAgentPickerPhone(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name                              string
		external, running, draft, newPage bool
		count                             int
	}{{"native", false, false, false, false, 3}, {"acp", true, false, false, false, 3}, {"stop", true, true, false, false, 4}, {"queue", true, true, true, false, 4}, {"new", false, false, false, true, 4}} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(true)
			d.preferences.Language = "en"
			if !tc.newPage {
				openIdleConversation(d, "")
			}
			tab := d.getSelectedSessionTab()
			client := &switchAgentClient{}
			win := &testUpdateWindow{updates: make(chan func(), 12)}
			d.window = win
			ref := defs.ModelRef{ProviderID: "fixture", ModelID: "atlas"}
			if !tc.newPage {
				d.client = client
				record := &d.workspace.sessionInfos[0].Session
				record.AgentName = "default"
				record.Model.Ref = ref
				if tc.running {
					d.workspace.sessionInfos[0].ActiveTurnID = "busy"
				}
				if tc.draft {
					tab.composer.draft = &conversationDraft{Content: replaceDraftText(nil, "follow up")}
				}
				if tc.external {
					record.External = &defs.ExternalSession{AgentType: defs.AgentTypeACP}
					record.AgentName = "Codex"
					ref.ProviderID = "Codex"
					group := func(id string) *defs.ExternalOptionGroup {
						return &defs.ExternalOptionGroup{ID: id, Label: id, Kind: "config", CurrentValue: "low", Options: []defs.ExternalOptionChoice{{Value: "low", Label: "Low"}, {Value: "high", Label: "High"}}}
					}
					tab.externalOptions = &defs.ExternalOptions{Model: &defs.ExternalOptionGroup{CurrentValue: "atlas"}, Thought: group("Thought"), Mode: group("Permission"), Others: []defs.ExternalOptionGroup{*group("Other")}}
				}
			} else {
				d.newModel = ref.String()
			}
			tab.models.Models = []*defs.ModelDefinition{{Ref: ref, DisplayName: "Atlas Long Model for Deep Research", ReasoningEfforts: []string{"low", "high"}}}
			tt := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Justify(s.End)).Children(func() { d.composerView(tab, nil) })
			}, 390, 844)
			defer tt.Close()
			tt.Advance(time.Second)
			var end float32
			count := 0
			for _, key := range []string{"add.files", "model", "reasoning.effort", "more", "workspace", "context.usage", "queue", "send", "stop"} {
				r, ok := tt.Find(d.t(key))
				if !ok {
					continue
				}
				count++
				t.Log(key, r)
				if key == "more" || key == "reasoning.effort" || key == "workspace" && !tc.newPage || key == "model" && (r.W < 96 || !tc.newPage && !tc.running && r.W <= 138) || r.X < end || r.X+r.W > 390 {
					t.Fatalf("%s: %v end=%v", key, r, end)
				}
				end = r.X + r.W
			}
			if !tc.newPage {
				tc.count++
			}
			if count != tc.count {
				t.Fatal(count, tt.Texts())
			}
			if tc.newPage || tc.running {
				return
			}
			click := func(label string) {
				t.Helper()
				if err := tt.Click(label); err != nil {
					t.Fatal(err, tt.Texts())
				}
				tt.Advance(time.Second)
			}
			click(d.t("model"))
			if !tt.HasText(d.t("filter.provider.model")) {
				t.Fatal(tt.Texts())
			}
			if tc.external {
				click("Permission")
				click("High")
			} else {
				click("high")
			}
			d.tasks.Wait()
			win.dispatch()
			if tc.external {
				if len(client.options) != 1 || client.options[0].ExternalOptionSelection.ID != "Permission" || client.options[0].Value != "high" {
					t.Fatal(client.options, tt.Texts())
				}
			} else if len(client.selected) != 1 || client.selected[0].Model.ReasoningEffort != "high" {
				t.Fatal(client.selected, tt.Texts())
			}
		})
	}
}

// TestDesktopNarrowModelPopover 桌面窄栏的模型菜单应定位在触发器上方，不遮住输入栏。
func TestDesktopNarrowModelPopover(t *testing.T) {
	ui.TakeTurn(t)
	for _, width := range []float32{390, 440} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			d := sessionFooterFixture("root")
			tt := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Justify(s.End)).Children(func() { d.composerView(d.getSelectedSessionTab(), nil) })
			}, width, 700)
			defer tt.Close()
			tt.Advance(time.Second)
			trigger, _ := tt.Find(d.t("model"))
			if err := tt.Click(d.t("model")); err != nil {
				t.Fatal(err)
			}
			tt.Advance(time.Second)
			r, ok := tt.Find("Atlas")
			search, found := tt.Find(d.t("filter.provider.model"))
			if !ok || !found || search.Y >= trigger.Y || r.Y+r.H > trigger.Y {
				t.Fatal(trigger, r, search, tt.Texts())
			}
		})
	}
}

// TestNewConversationPillWidths 短模型名按内容收紧，目录名和其余按钮完整保留。
func TestNewConversationPillWidths(t *testing.T) {
	ui.TakeTurn(t)
	for _, style := range []string{"workbench", "floating"} {
		t.Run(style, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(true)
			d.preferences.Style = style
			d.preferences.Workspace.Right.Open = false
			d.newDirectory = "/work/openvaala-oss"
			tt := ui.NewTester(d.view, 390, 844)
			defer tt.Close()
			tt.SetLocale("zh-Hans")
			tt.Advance(time.Second)
			find := func(label string) ui.Rect {
				t.Helper()
				r, ok := tt.Find(label)
				if !ok || r.W <= 0 {
					t.Fatalf("未找到 %s：%v", label, tt.Texts())
				}
				return r
			}
			model, location := find(d.t("model")), find(d.t("workspace"))
			folder, auto := find("openvaala-oss"), find(d.t("mobile.auto"))
			add := find(d.t("add.files"))
			if model.W >= 96 || model.W < auto.W || add.X+add.W > model.X || model.X+model.W > location.X || location.X+location.W > find(d.t("send")).X {
				t.Fatalf("模型与目录胶囊布局异常：%v %v", model, location)
			}
			// 与同为窄屏且空间充足时的自然宽度比较，避免依赖某个字体的字宽。
			tt.Resize(470, 844)
			tt.Advance(time.Second)
			if full := find("openvaala-oss"); folder.W != full.W {
				t.Fatalf("目录被截断：%v，完整宽度 %v", folder, full)
			}
		})
	}
}

// TestConversationOpeningFocus 桌面端仅在对话页接收首屏时进入消息编辑。
func TestConversationOpeningFocus(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name     string
		settings bool
	}{{"conversation", false}, {"settings", true}} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 从旧对话开始打开新对话，暂停交付首屏。
			d := testDesktop()
			openIdleConversation(d, "")
			tt := ui.NewTester(d.view, 1100, 720)
			defer tt.Close()
			next := defs.Conversation{ID: "next", RootSessionID: "next-root", Title: "下一段对话"}
			d.openSidebarConversation(d.serverConnection, next)
			if d.opening == nil {
				t.Fatal("未开始打开新对话")
			}
			if tc.settings {
				d.navigate("general")
				tt.Frame()
			}
			// 2. 交付新对话首屏；在设置页收到的结果不应在返回后抢焦点。
			firstPage := make(chan conversationFirstPage, 1)
			firstPage <- conversationFirstPage{}
			d.opening.firstPage = firstPage
			d.showOpeningPage(d.opening)
			tt.Frame()
			if tc.settings {
				d.navigate("")
				tt.Frame()
			}
			field, ok := tt.AccessNamed(d.t("message"))
			if !ok || d.workspace.record.ID != next.ID || field.Focused == tc.settings {
				t.Fatalf("对话=%s，输入框可见=%t，聚焦=%t", d.workspace.record.ID, ok, field.Focused)
			}
		})
	}
}

// forkReadingClient 记录实际分叉请求，并让多个点击落在同一个等待区间。
type forkReadingClient struct {
	openingPageClient
	requests chan runtimeclient.ForkConversationRequest
	result   <-chan struct{}
}

func (*forkReadingClient) ListProjects(context.Context, string) ([]runtimeprotocol.Project, error) {
	return nil, nil
}

func (c *forkReadingClient) ForkConversation(ctx context.Context, req *runtimeclient.ForkConversationRequest) (defs.Conversation, error) {
	c.requests <- *req
	select {
	case <-ctx.Done():
		return defs.Conversation{}, ctx.Err()
	case <-c.result:
		return defs.Conversation{ID: "forked", RootSessionID: "new-root", Title: "Forked"}, nil
	}
}

// TestForkConversationWhilePending 验证一个未返回的分叉不会被重复提交。
func TestForkConversationWhilePending(t *testing.T) {
	for _, tc := range []struct {
		name   string
		clicks int
		before defs.TurnID
	}{
		{"conversation menu", 3, ""}, {"turn menu", 2, "turn-2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			ctx, cancel := context.WithCancel(t.Context())
			defer func() { cancel(); d.tasks.Wait() }()
			d.ctx = ctx
			wins := &testUpdateWindow{updates: make(chan func(), 16)}
			d.window = wins
			finish := make(chan struct{})
			client := &forkReadingClient{openingPageClient: openingPageClient{Client: &sidebarReleaseClient{}}, requests: make(chan runtimeclient.ForkConversationRequest, tc.clicks), result: finish}
			d.client = client
			conv := defs.Conversation{ID: "source", RootSessionID: "root", Title: "Source"}
			for range tc.clicks {
				d.forkConversation(d.serverConnection, conv, tc.before)
			}
			close(finish)
			d.tasks.Wait()
			wins.dispatch()
			if len(client.requests) != 1 {
				t.Fatalf("%d fork requests for %d clicks", len(client.requests), tc.clicks)
			}
			if req := <-client.requests; req.ConversationID != conv.ID || req.BeforeTurnID != tc.before {
				t.Fatalf("wrong fork request: %+v", req)
			}
			if got := d.getSelectedReadingTarget().ConversationID; got != "forked" || len(d.pendingToasts) != 1 || d.pendingToasts[0].Kind != kit.ToastSuccess {
				t.Fatalf("did not open forked conversation: %v, notifications=%+v", got, d.pendingToasts)
			}
		})
	}
}

// TestCrossServerOpeningCannotSendPreviousDraft 验证跨服等待和失败时旧输入不能发送，草稿仍保留。
func TestCrossServerOpeningCannotSendPreviousDraft(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name string
		fail bool
	}{{"after loading buffer", false}, {"opening fails", true}} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.ctx = t.Context()
			d.preferences.Language = "en"
			openIdleConversation(d, "")
			d.workspace.record.Title = "Previous server conversation"
			tab := d.workspace.getRootSessionTab()
			tab.composer.draft = &conversationDraft{Content: replaceDraftText(nil, "keep my previous draft")}
			oldClient := &workspaceReadingClient{operations: make(chan string, 16)}
			d.client = oldClient
			win := &testUpdateWindow{updates: make(chan func(), 16)}
			d.window = win
			remote := &serverConnection{profileID: "remote", connectionState: runtimeclient.ConnectionConnecting}
			view := ui.NewTester(d.view, 1280, 820)
			defer view.Close()
			if !view.HasText(d.t("message")) {
				t.Fatal("composer not present before switching")
			}
			conv := defs.Conversation{ID: "other-conversation", RootSessionID: "other-root", Title: "Target server conversation"}
			d.beginConversationReading(remote, conv.ID, conv.RootSessionID, conv)
			want := d.t("loading.history")
			if tc.fail {
				d.handleReadingFailed(d.getSelectedReadingTarget(), fmt.Errorf("target unavailable"))
				want = d.t("retry")
			} else {
				select {
				case update := <-win.updates:
					update()
				case <-time.After(time.Second):
					t.Fatal("first page loading feedback did not arrive")
				}
			}
			view.Advance(time.Second)
			send, hasSend := view.AccessByRole(ui.RoleButton, d.t("send"))
			if !view.HasText(d.t("message")) || !hasSend || !send.Disabled || view.HasText("keep my previous draft") || view.HasText("Previous server conversation") || !view.HasText(conv.Title) || !view.HasText(want) {
				t.Fatalf("incorrect opening view: %q", view.Texts())
			}
			d.submitDraft(tab, draftKey{d.serverID, d.workspace.record.ID}, session.SessionInputModeNormal)
			d.tasks.Wait()
			if len(oldClient.operations) != 0 || draftText(tab.composer.draft.Content) != "keep my previous draft" {
				t.Fatal("opening sent or discarded the old draft")
			}
		})
	}
}

// TestOpeningConversationKeepsDraft 验证切走尚未就绪的对话后，能从原来的光标位置继续编辑。
func TestOpeningConversationKeepsDraft(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name    string
		failure bool
		between []defs.ConversationID
	}{
		{name: "loading", between: []defs.ConversationID{"C"}},
		{name: "failed", failure: true, between: []defs.ConversationID{"C"}},
		{name: "rapid switches", between: []defs.ConversationID{"C", "D"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.ctx = t.Context()
			d.preferences.Language = "en"
			view := ui.NewTester(d.view, 1280, 820)
			defer view.Close()
			open := func(id defs.ConversationID) {
				d.openSidebarConversation(d.serverConnection, defs.Conversation{ID: id, RootSessionID: defs.SessionID(id), Title: "Conversation " + string(id)})
				view.Frame()
				if !view.HasText("Conversation " + string(id)) {
					t.Fatal(view.Texts())
				}
			}
			label := d.t("message")
			editor := func(want string) {
				t.Helper()
				if got, ok := view.AccessByRole(ui.RoleTextField, label); !ok || got.Value != want {
					t.Fatalf("input value = %q, want %q", got.Value, want)
				}
			}
			open("B")
			if tc.failure {
				d.handleReadingFailed(d.getSelectedReadingTarget(), fmt.Errorf("history unavailable"))
				view.Frame()
				if !view.HasText(d.t("retry")) {
					t.Fatal(view.Texts())
				}
			}
			if err := view.Click(label); err != nil {
				t.Fatal(err)
			}
			view.Type("ABCD")
			view.Key(0, ui.KeyLeft)
			view.Key(0, ui.KeyLeft)
			editor("ABCD")
			for _, id := range tc.between {
				open(id)
				editor("")
			}
			open("B")
			editor("ABCD")
			if err := view.Focus(label); err != nil {
				t.Fatal(err)
			}
			view.Type("!")
			editor("AB!CD")
		})
	}
}
