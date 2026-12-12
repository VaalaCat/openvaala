package desktop

import (
	"context"
	"fmt"
	"image/color"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/session"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// TestAgentPanelListInsets 验证首行紧接标题分隔线，选中行铺满面板宽度。
func TestAgentPanelListInsets(t *testing.T) {
	for _, tc := range []struct {
		name     string
		selected defs.SessionID
		wantTop  int
	}{
		{"first row", "root", 36},
		{"last row", "review", 84},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.workspace.record = defs.Conversation{ID: "chat", RootSessionID: "root"}
			d.getSelectedSessionTab().sessionID = tc.selected
			d.workspace.sessionInfos = []runtime.SessionRuntimeInfo{
				{Session: defs.Session{ID: "root", TaskName: "Main Agent"}},
				{Session: defs.Session{ID: "review", ParentSessionID: "root", TaskName: "Review"}},
			}
			theme := kit.OneLight()
			tester := ui.NewTester(func(c *ui.Context) {
				kit.ApplyTheme(c, theme)
				ui.Column(c).Fill().Gap(0).Children(func() {
					kit.Header(c, "Agent", nil)
					d.agentPanel(c, d.workspace.lastSessionTab)
				})
			}, 330, 150)
			tester.SetScale(2)
			img := tester.Image()
			fill := theme.Colors.Selected
			selected := color.RGBA{R: fill.R, G: fill.G, B: fill.B, A: fill.A}
			first, last := -1, -1
			for y := range img.Bounds().Dy() {
				if img.RGBAAt(360, y) == selected {
					if first < 0 {
						first = y
					}
					last = y
				}
			}
			if first != tc.wantTop*2 || last-first+1 != 48*2 {
				t.Fatalf("2× 选中底色 y=%d..%d，期望 %d..%d", first, last, tc.wantTop*2, (tc.wantTop+48)*2-1)
			}
			if img.RGBAAt(0, first) != selected || img.RGBAAt(659, first) != selected {
				t.Fatal("Agent 行选中底色应为直角，左右铺满整行")
			}
		})
	}
}

// TestAgentTreeOrder 检查父节点后立即排列其后代，不混入其他分支。
func TestAgentTreeOrder(t *testing.T) {
	// 1. 输入刻意按 ID 交错，结果由真实父关系决定。
	for _, tt := range []struct {
		name  string
		infos []runtime.SessionRuntimeInfo
		want  []defs.SessionID
	}{{"interleaved", []runtime.SessionRuntimeInfo{{Session: defs.Session{ID: "A"}}, {Session: defs.Session{ID: "B"}}, {Session: defs.Session{ID: "C", ParentSessionID: "A"}}, {Session: defs.Session{ID: "D", ParentSessionID: "C"}}}, []defs.SessionID{"A", "C", "D", "B"}}, {"parent absent", []runtime.SessionRuntimeInfo{{Session: defs.Session{ID: "child", ParentSessionID: "missing"}}}, []defs.SessionID{"child"}}} {
		t.Run(tt.name, func(t *testing.T) {
			got := []defs.SessionID{}
			for _, info := range orderedSessionInfos(tt.infos) {
				got = append(got, info.Session.ID)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("order=%v", got)
			}
		})
	}
}

// TestAgentTreeBackgroundDisclosure 检查展开和收起只改变后台 Agent 的可见高度。
func TestAgentTreeBackgroundDisclosure(t *testing.T) {
	for _, tt := range []struct {
		name    string
		reduced bool
	}{{"默认动画", false}, {"减少动画", true}} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.preferences.Language = "en"
			d.workspace.record = defs.Conversation{ID: "chat", RootSessionID: "root"}
			tab := d.getSelectedSessionTab()
			tab.sessionID = "root"
			d.workspace.sessionInfos = []runtime.SessionRuntimeInfo{
				{Session: defs.Session{ConversationID: "chat", ID: "root", TaskName: "Main Agent"}},
				{Session: defs.Session{ConversationID: "chat", ID: "worker", ParentSessionID: "root", TaskName: "Background worker", Background: true}, Usage: defs.TokenUsage{Input: 51, Output: 12}},
				{Session: defs.Session{ConversationID: "chat", ID: "reviewer", ParentSessionID: "root", TaskName: "Foreground reviewer"}},
			}
			const toggle = "Background agents (1)"
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).FillWidth().Gap(0).Children(func() {
					d.agentsTreeView(c, tab)
					ui.Box(c).Height(12).Label("After agent tree")
				})
			}, 420, 220)
			tester.SetPreferences(ui.Preferences{ReduceMotion: tt.reduced})
			find := func(label string) ui.Rect {
				t.Helper()
				r, ok := tester.Find(label)
				if !ok {
					t.Fatalf("%q 不可见", label)
				}
				return r
			}
			foreground := find("Foreground reviewer")
			header := find(toggle)
			closed := find("After agent tree")
			if tester.HasText("Background worker") {
				t.Fatal("后台 Agent 应默认收起")
			}
			var workerRow ui.Rect
			for _, opening := range []bool{true, false} {
				if err := tester.Click(toggle); err != nil {
					t.Fatal(err)
				}
				if !tt.reduced {
					tester.Advance(50 * time.Millisecond)
				}
				part := find("After agent tree")
				fullY := closed.Y + 48
				wantY := closed.Y
				if opening {
					wantY = fullY
				}
				if tt.reduced && part.Y != wantY || !tt.reduced && (part.Y <= closed.Y || part.Y >= fullY) {
					t.Fatalf("后台 Agent 高度: 终点 Y=%v，中途 Y=%v，基准 Y=%v", wantY, part.Y, closed.Y)
				}
				if row := find("Foreground reviewer"); row.X != foreground.X || row.W != foreground.W || row.H != foreground.H {
					t.Fatal("后台动画改变了前台 Agent 的尺寸")
				}
				if row := find(toggle); row.Y-header.Y != part.Y-closed.Y {
					t.Fatal("后台开关应紧跟在会话列表末尾")
				}
				if !opening && !tt.reduced {
					tester.ClickAt(workerRow.X+workerRow.W/2, workerRow.Y+1)
					if d.getSelectedSessionTab().sessionID != "root" {
						t.Fatal("收起中的后台行仍然能切换会话")
					}
				}
				tester.Advance(time.Second)
				if after := find("After agent tree"); after.Y != wantY {
					t.Fatalf("最终 Y=%v，期望 %v", after.Y, wantY)
				}
				if opening {
					if worker := find("Background worker"); worker.X != foreground.X || !tester.HasText("↑51 ↓12") {
						t.Fatalf("后台行未保留同级缩进和用量：%v，前台 %v", worker, foreground)
					}
					workerRow = find("Session worker")
					if err := tester.Click("Session worker"); err != nil {
						t.Fatal(err)
					}
					if d.getSelectedSessionTab().sessionID != "worker" {
						t.Fatal("展开后点击后台行没有打开对应会话")
					}
					if err := tester.Click("Session root"); err != nil {
						t.Fatal(err)
					}
				} else if tester.HasText("Background worker") {
					t.Fatal("动画结束后仍显示后台 Agent")
				}
			}
		})
	}
}

// TestAgentTreeBackgroundOrder 检查展开后台会话时，前后台父子会话仍按树的顺序显示。
func TestAgentTreeBackgroundOrder(t *testing.T) {
	for _, tt := range []struct {
		name string
		open bool
		want []string
	}{
		{"收起", false, []string{"Session root", "Session d", "Session b", "Background agents (3)"}},
		{"展开", true, []string{"Session root", "Session a", "Session c", "Session d", "Session e", "Session b", "Background agents (3)"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.preferences.Language = "en"
			d.workspace.record = defs.Conversation{ID: "chat", RootSessionID: "root"}
			tab := d.getSelectedSessionTab()
			tab.sessionID = "root"
			d.workspace.sessionInfos = []runtime.SessionRuntimeInfo{
				{Session: defs.Session{ID: "root"}},
				{Session: defs.Session{ID: "b", ParentSessionID: "root"}},
				{Session: defs.Session{ID: "a", ParentSessionID: "root", Background: true}},
				{Session: defs.Session{ID: "c", ParentSessionID: "a", Background: true}},
				{Session: defs.Session{ID: "d", ParentSessionID: "a"}},
				{Session: defs.Session{ID: "e", ParentSessionID: "d", Background: true}},
			}
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).FillWidth().Gap(0).Children(func() { d.agentsTreeView(c, tab) })
			}, 420, 370)
			if tt.open {
				if err := tester.Click("Background agents (3)"); err != nil {
					t.Fatal(err)
				}
				tester.Advance(time.Second)
			}
			for i, label := range tt.want {
				wantHeight := float32(48)
				if i == len(tt.want)-1 {
					wantHeight = 28
				}
				row, ok := tester.Find(label)
				if !ok || row.Y != float32(i*48) || row.H != wantHeight {
					t.Fatalf("第 %d 行应为 %q，实际位置=%v，已显示=%t", i+1, label, row, ok)
				}
			}
		})
	}
}

// TestAgentTreeStateColumn 验证名称使用剩余宽度，长名称省略时仍给状态和用量留出完整空间。
func TestAgentTreeStateColumn(t *testing.T) {
	if err := registerFonts(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		state  session.SessionState
		status defs.TurnStatus
		icon   bool
	}{
		{"running", session.SessionStateRunning, "", true},
		{"done", session.SessionStateIdle, defs.TurnStatusCompleted, true},
		{"failed", session.SessionStateIdle, defs.TurnStatusFailed, true},
		{"idle", session.SessionStateIdle, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 在 280pt 宽的面板中绘制主 Agent 和两条子 Agent。
			d := testDesktop()
			d.preferences.Language = "en"
			d.workspace.record = defs.Conversation{ID: "chat", RootSessionID: "a"}
			d.getSelectedSessionTab().sessionID = "b"
			d.getSelectedSessionTab().readingReady = true
			d.workspace.sessionInfos = []runtime.SessionRuntimeInfo{
				{Session: defs.Session{ID: "a", AgentName: "default", TaskName: "Main Agent", Model: defs.ModelSelection{Ref: defs.ModelRef{ModelID: "sonnet"}}}, Usage: defs.TokenUsage{Input: 1200, Output: 34}},
				{Session: defs.Session{ID: "b", ParentSessionID: "a", AgentName: "default", TaskName: strings.Repeat("desktop-sidebar-density/", 8)}, State: tc.state, LastTurnStatus: tc.status, Usage: defs.TokenUsage{Input: 22100000, Output: 36800}},
				{Session: defs.Session{ID: "c", ParentSessionID: "a", AgentName: "reviewer", TaskName: "review"}},
			}
			var nameWidths [3]float32
			var tokenWidth float32
			const tokens = "↑22.1M ↓36.8K"
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				theme := kit.GetTheme(c)
				tokenWidth, _ = c.MeasureText(0, ui.Span{Text: tokens, Font: theme.Typography.MonoFont, Size: theme.Typography.CaptionSize, Weight: 400, Features: "tnum"})
				for i, info := range d.workspace.sessionInfos {
					nameWidths[i], _ = c.MeasureText(0, ui.Span{Text: info.Session.TaskName, Font: theme.Typography.Font, Size: theme.Typography.BodySize, Weight: 400})
				}
				ui.Column(c).Fill().Children(func() { d.agentPanel(c, d.workspace.lastSessionTab) })
			}, 280, 150)
			tester.SetPreferences(ui.Preferences{ReduceMotion: true})
			// 2. 短名称放得下，长名称需要截断；两条子 Agent 的缩进相同。
			var nameBoxes [3]ui.Rect
			for i, info := range d.workspace.sessionInfos {
				name, found := tester.Find(info.Session.TaskName)
				if !found || name.W <= 0 || (name.W < nameWidths[i]) != (i == 1) {
					t.Errorf("%q name width %.1f, text needs %.1f", info.Session.TaskName, name.W, nameWidths[i])
				}
				nameBoxes[i] = name
			}
			if nameBoxes[1].X-nameBoxes[0].X != 16 || nameBoxes[2].X != nameBoxes[1].X {
				t.Errorf("unexpected tree indentation: %+v", nameBoxes)
			}
			// 3. 有状态时才在名称右侧的 16pt 状态位绘制图标。
			model, found := tester.Find("sonnet")
			rootUsage, hasUsage := tester.Find("↑1.2K ↓34")
			if !found || !hasUsage || model.X != nameBoxes[0].X || model.Y <= nameBoxes[0].Y || model.Y+model.H/2 != rootUsage.Y+rootUsage.H/2 || model.X+model.W >= rootUsage.X || rootUsage.X+rootUsage.W != 280-8 {
				t.Fatalf("model and usage are not aligned beneath the name: name %v, model %v, usage %v", nameBoxes[0], model, rootUsage)
			}
			name := nameBoxes[1]
			token, ok := tester.Find(tokens)
			if !ok || token.W+1 < tokenWidth || token.X+token.W != 280-8 || token.Y < name.Y+name.H {
				t.Fatalf("title %+v, tokens %+v (need %.1f), panel width 280", name, token, tokenWidth)
			}
			x, y := int(name.X+name.W)+4, int(name.Y+name.H/2)-8
			frame := tester.Image()
			background := frame.RGBAAt(x-2, y)
			// 在同一位置按实际字体画参考省略文本，检查名称末尾确实绘制省略号而非直接裁切。
			reference := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				theme := kit.GetTheme(c)
				ui.Column(c).Fill().Background(ui.RGB(background.R, background.G, background.B)).Children(func() {
					theme.TextRole(ui.Text(c, d.workspace.sessionInfos[1].Session.TaskName).SingleLine().Ellipsis("…").Absolute().Top(name.Y).Left(name.X).Width(name.W), kit.TextUI).TextColor(theme.Colors.Text)
				})
			}, 280, 150).Image()
			for px := int(name.X); px < int(name.X+name.W); px++ {
				for py := int(name.Y); py < int(name.Y+name.H); py++ {
					if frame.RGBAAt(px, py) != reference.RGBAAt(px, py) {
						t.Fatalf("ellipsized title differs at %d,%d", px, py)
					}
				}
			}
			hasInk := false
			for dx := range 16 {
				for dy := range 16 {
					hasInk = hasInk || frame.RGBAAt(x+dx, y+dy) != background
				}
			}
			if hasInk != tc.icon {
				t.Fatalf("status slot at (%d,%d) has icon = %t, want %t", x, y, hasInk, tc.icon)
			}
		})
	}
}

// TestTurnHistoryReading 检查原生 Turn 列表按视口绘制并保留末尾滚动入口。
func TestTurnHistoryReading(t *testing.T) {
	// 1. 多页数量不全量构建，滚动到末尾后可读取最后一轮。
	for _, count := range []int{30, 120} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			d := testDesktop()
			for index := range count {
				turn := defs.Turn{ID: defs.TurnID(fmt.Sprintf("turn-%03d", index)), Status: defs.TurnStatusCompleted, Usage: defs.TokenUsage{Input: index + 1, Output: index + 2}}
				tab := d.getSelectedSessionTab()
				tab.turnIDs = append(tab.turnIDs, turn.ID)
				tab.turns[turn.ID] = turn
			}
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Children(func() { d.turnsView(c, d.workspace.lastSessionTab) })
			}, 340, 600)
			// 序号从最早一轮数起，最后一行是 #1，没有输入摘要时标题是用量。
			last := fmt.Sprintf("#1 %d / %d", count, count+1)
			if tester.HasText(last) {
				t.Fatal("entire turn history constructed outside viewport")
			}
			d.getSelectedSessionTab().turnList.ScrollToEnd()
			tester.Frame()
			if !tester.HasText(last) {
				t.Fatalf("last turn missing: %q", tester.Texts())
			}
		})
	}
}

// TestPanelRows 检查 Agent 行的非空闲状态、上下文事实的估算与未知写法，以及 Turn 行的 token 与状态。
func TestPanelRows(t *testing.T) {
	for _, tt := range []struct {
		name  string
		build func(*Desktop)
		view  func(*Desktop, *ui.Context, *sessionTab)
		want  []string
		deny  []string
	}{
		{"agent states", func(d *Desktop) {
			d.workspace.sessionInfos = []runtime.SessionRuntimeInfo{{Session: defs.Session{ID: "a", AgentName: "default"}, State: session.SessionStateIdle}, {Session: defs.Session{ID: "b", AgentName: "worker"}, State: session.SessionStateStopped}}
		}, (*Desktop).agentsTreeView, []string{"已停止", "worker"}, []string{"空闲"}},
		{"estimated and unknown facts", func(d *Desktop) {
			d.getSelectedSessionTab().contextUsage = &runtime.SessionContextUsage{NextRequest: runtime.ContextUsage{Tokens: 1500, Window: 0, Source: runtime.ContextUsageSourceEstimated}}
		}, (*Desktop).contextView, []string{"≈1.5K", "未知"}, nil},
		{"turn tokens", func(d *Desktop) {
			turn := defs.Turn{ID: "turn", Status: defs.TurnStatusFailed, Usage: defs.TokenUsage{Input: 1200, Output: 34}}
			tab := d.getSelectedSessionTab()
			tab.turns[turn.ID] = turn
			tab.turnIDs = []defs.TurnID{turn.ID}
		}, (*Desktop).turnsView, []string{"1.2K / 34"}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			tt.build(d)
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Children(func() { tt.view(d, c, d.workspace.lastSessionTab) })
			}, 360, 600)
			for _, want := range tt.want {
				if !tester.HasText(want) {
					t.Fatalf("missing %q: %q", want, tester.Texts())
				}
			}
			for _, deny := range tt.deny {
				if tester.HasText(deny) {
					t.Fatalf("unexpected %q: %q", deny, tester.Texts())
				}
			}
		})
	}
}

// pagedTurnsClient 首屏返回三十条记录，续页从上次游标继续。
type pagedTurnsClient struct {
	runtimeclient.Client
	remaining int
	rootReads int
}

func (c *pagedTurnsClient) ListTurns(_ context.Context, req *runtimeclient.ListTurnsRequest) (runtimeclient.ListTurnsResult, error) {
	var page runtimeclient.ListTurnsResult
	if req.SessionID != "root" {
		return page, nil
	}
	c.rootReads++
	start, count := 0, 30
	if req.Cursor.ID != "" {
		start, count = 30, c.remaining
	} else {
		page.NextCursor.ID = "30"
	}
	for i := range count {
		page.Turns = append(page.Turns, defs.Turn{ID: defs.TurnID(fmt.Sprint(start + i + 1))})
	}
	return page, nil
}

// TestTurnsAcrossSessionTabs 翻到第 31 条后切换标签，再回来仍保留整个续页；手动刷新才重新从头读取。
func TestTurnsAcrossSessionTabs(t *testing.T) {
	for _, tail := range []int{1, 4} {
		t.Run(fmt.Sprint(30+tail), func(t *testing.T) {
			d := testDesktop()
			openIdleConversation(d, "")
			root := d.getSelectedSessionTab()
			d.openSessionTab(d.workspace, d.workspace.layout, "review")
			d.getSelectedSessionTab().readingReady = true
			d.openSessionTab(d.workspace, d.workspace.layout, "root")
			win := &testUpdateWindow{&mygo.Window{}, make(chan func(), 4)}
			cl := &pagedTurnsClient{remaining: tail}
			d.client = cl
			d.window = win
			d.openPanel(panelTurns)
			settle := func() { d.tasks.Wait(); win.dispatch() }
			tester := ui.NewTester(d.loadShownPanels, 1280, 820)
			settle()
			d.loadTurns(root, false)
			settle()
			d.openSessionTab(d.workspace, d.workspace.layout, "review")
			tester.Frame()
			settle()
			d.openSessionTab(d.workspace, d.workspace.layout, "root")
			tester.Frame()
			settle()
			if len(root.turnIDs) != 30+tail || root.turnIDs[30] != "31" || cl.rootReads != 2 {
				t.Fatalf("切回后 %d 条，根页 RPC %d 次", len(root.turnIDs), cl.rootReads)
			}
			d.loadTurns(root, true)
			settle()
			if len(root.turnIDs) != 30 || cl.rootReads != 3 {
				t.Fatal("手动刷新未重读首屏")
			}
		})
	}
}

// paneDetailClient 记录原生面板查询所用的会话，RPC 来自它所在的服务器。
type paneDetailClient struct {
	runtimeclient.Client
	requests []defs.SessionID
	rpcReads int
}

func (c *paneDetailClient) GetContextUsage(_ context.Context, _ defs.ConversationID, id defs.SessionID) (runtime.SessionContextUsage, error) {
	c.requests = append(c.requests, id)
	return runtime.SessionContextUsage{}, nil
}
func (c *paneDetailClient) ListTurns(_ context.Context, request *runtimeclient.ListTurnsRequest) (runtimeclient.ListTurnsResult, error) {
	c.requests = append(c.requests, request.SessionID)
	return runtimeclient.ListTurnsResult{}, nil
}
func (c *paneDetailClient) GetRPCFrames(context.Context) ([]runtimeclient.RPCFrame, error) {
	c.rpcReads++
	return nil, nil
}
func (*paneDetailClient) CloseConversationSession(context.Context, defs.ConversationID, defs.SessionID) error {
	return nil
}

// TestPaneDockFollowsSession 检查点击子页、终端和关闭子页时，详情分别发给子页、子页、根页。
func TestPaneDockFollowsSession(t *testing.T) {
	for _, panel := range []string{panelContext, panelTurns, panelRPC} {
		t.Run(panel, func(t *testing.T) {
			d := testDesktop()
			openIdleConversation(d, "")
			root := d.workspace.getRootSessionTab()
			d.openSessionTab(d.workspace, d.workspace.layout, "review")
			review := d.workspace.lastSessionTab
			review.readingReady, review.historyLoading = true, false
			term := addTerminalTab(d, "term", terminalExited)
			win := &testUpdateWindow{&mygo.Window{}, make(chan func(), 12)}
			client := &paneDetailClient{}
			d.client, d.window = client, win
			tester := ui.NewTester(d.view, 1280, 820)
			click := func(label string) {
				t.Helper()
				if err := tester.Click(label); err != nil {
					t.Fatal(err)
				}
				d.tasks.Wait()
				win.dispatch()
				tester.Frame()
			}
			click("review")
			d.openPanel(panel)
			tester.Frame()
			d.tasks.Wait()
			win.dispatch()
			click(d.getTerminalTitle(term))
			if d.workspace.lastSessionTab != review {
				t.Fatal("终端改变了 Dock 的目标")
			}
			// 关闭后台子页时直接使用标签栏的关闭操作。
			d.closeSessionTab(review)
			tester.Frame()
			d.tasks.Wait()
			win.dispatch()
			if d.workspace.lastSessionTab != root {
				t.Fatal("关闭跟随的子页后未回根")
			}
			if panel == panelRPC {
				if client.rpcReads != 1 || len(client.requests) != 0 {
					t.Fatalf("RPC=%d 会话请求=%v", client.rpcReads, client.requests)
				}
			} else if !reflect.DeepEqual(client.requests, []defs.SessionID{"review", "root"}) {
				t.Fatalf("会话请求=%v", client.requests)
			}
			d.closeTerminalStates()
		})
	}
}

type reloadSessionClient struct{ runtimeclient.Client }

func (*reloadSessionClient) ReloadSession(context.Context, *runtimeprotocol.SessionParams) error {
	return nil
}

// TestReloadKeepsSessionFocus 重载回执不改变用户选择的标签。
func TestReloadKeepsSessionFocus(t *testing.T) {
	for _, selected := range []defs.SessionID{"root", "review"} {
		t.Run(string(selected), func(t *testing.T) {
			d := testDesktop()
			openIdleConversation(d, "")
			d.openSessionTab(d.workspace, d.workspace.layout, "review")
			tab := d.getSelectedSessionTab()
			win := &testUpdateWindow{&mygo.Window{}, make(chan func(), 1)}
			d.client = &reloadSessionClient{}
			d.window = win
			reload, _ := d.externalSessionActions(tab, defs.Session{ID: "review", ConversationID: d.workspace.record.ID, External: &defs.ExternalSession{}})
			reload.OnSelect()
			d.openSessionTab(d.workspace, d.workspace.layout, selected)
			d.tasks.Wait()
			win.dispatch()
			if d.getSelectedSessionTab().sessionID != selected {
				t.Fatal("重载改变了选中标签")
			}
		})
	}
}
