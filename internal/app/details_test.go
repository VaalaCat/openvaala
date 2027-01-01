package app

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/VaalaCat/mygo"
	"github.com/VaalaCat/mygo-kit"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/session"
	"github.com/VaalaCat/openvaala/pkg/storage"
	"github.com/VaalaCat/openvaala/pkg/utils/syncmap"
)

// panelReadClient 记录各右栏请求，第一次失败，重试后成功。
type panelReadClient struct {
	runtimeclient.Client
	requests syncmap.SyncMap[string, bool]
}

func (c *panelReadClient) read(query string) error {
	if _, loaded := c.requests.LoadOrStore(query, true); !loaded {
		return errors.New(query + " failed")
	}
	return nil
}

func (c *panelReadClient) GetTurns(context.Context, *runtimeclient.GetTurnsRequest) ([]defs.Turn, error) {
	return nil, c.read("visible turns")
}

func (c *panelReadClient) ListTurns(context.Context, *runtimeclient.ListTurnsRequest) (runtimeclient.ListTurnsResult, error) {
	return runtimeclient.ListTurnsResult{}, c.read("turn list")
}

func (c *panelReadClient) GetContextUsage(context.Context, defs.ConversationID, defs.SessionID) (runtime.SessionContextUsage, error) {
	return runtime.SessionContextUsage{}, c.read("context usage")
}

func (c *panelReadClient) GetSessionDetails(context.Context, defs.ConversationID, defs.SessionID) (conversation.SessionDetails, error) {
	return conversation.SessionDetails{}, c.read("session details")
}

// TestPanelReadErrorsRetryIndependently 检查每个上下文页原位显示并重试自己的读取错误。
func TestPanelReadErrorsRetryIndependently(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		page          contextPage
		shown, hidden string
	}{{contextUsagePage, "context usage failed", "session details failed"}, {contextSessionPage, "session details failed", "context usage failed"}} {
		t.Run(tc.shown, func(t *testing.T) {
			d := testDesktop()
			d.ctx, d.preferences.Language = t.Context(), "en"
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			tab.contextPage = tc.page
			win := &testUpdateWindow{updates: make(chan func(), 16)}
			d.window, d.client = win, &panelReadClient{}
			d.loadContext(tab, false)
			d.loadContext(tab, true)
			d.tasks.Wait()
			win.dispatch()
			view := ui.NewTester(func() { d.applyAppearance(); d.contextPanel(tab) }, 520, 640)
			defer view.Close()
			if !view.HasText(tc.shown) || view.HasText(tc.hidden) {
				t.Fatal(view.Texts())
			}
			if err := view.Click(d.t("retry")); err != nil {
				t.Fatal(err)
			}
			d.tasks.Wait()
			win.dispatch()
			view.Frame()
			if view.HasText(tc.shown) || view.HasText(tc.hidden) {
				t.Fatal(view.Texts())
			}
		})
	}
}

// TestAgentPanelListInsets 验证首行紧接标题分隔线，选中行铺满面板宽度。
func TestAgentPanelListInsets(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name     string
		selected defs.SessionID
		wantTop  int
	}{
		{"first row", "root", 36},
		{"last row", "review", 112},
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
			tester := ui.NewTester(func() {
				kit.ApplyTheme(theme)
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(0)).Children(func() {
					kit.Header("Agent", nil)
					d.agentPanel(d.workspace.lastSessionTab)
				})
			}, 330, 184)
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

// TestAgentPanelLiveUsage 检查用量更新不打断正在旋转的图标和已经按下的列表行。
func TestAgentPanelLiveUsage(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name  string
		touch bool
		width float32
	}{
		{"desktop", false, 330},
		{"phone", true, 390},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 比较同一时刻收到更新与不更新时的 Spinner 像素。
			render := func(update bool) (*image.RGBA, image.Rectangle) {
				d := testDesktop()
				d.mobilePlatform = &tc.touch
				d.preferences.Language = "en"
				openIdleConversation(d, "")
				worker := runtime.SessionRuntimeInfo{
					Session: defs.Session{ID: "worker", ParentSessionID: "root", ConversationID: "conversation", TaskName: "Review"},
					State:   session.SessionStateRunning,
				}
				d.workspace.sessionInfos = append(d.workspace.sessionInfos, worker)
				tt := ui.NewTester(func() { d.applyAppearance(); d.agentPanel(d.workspace.lastSessionTab) }, tc.width, 240)
				defer tt.Close()
				row, ok := tt.Find("Session worker")
				if !ok {
					t.Fatal("找不到运行中的子 Agent 行")
				}
				if tt.HasText("↑0 ↓0") {
					t.Fatal("没有用量时不应显示零 token")
				}
				if tc.touch {
					tt.FingerDown(row.Center())
				} else {
					tt.PressButton(row.Center(), 0, 1)
				}
				tt.Advance(210 * time.Millisecond)
				spinner, ok := tt.Find("Running")
				if !ok {
					t.Fatal("找不到运行图标")
				}
				center := spinner.Center()
				box := image.Rect(int(center.X)-12, int(center.Y)-12, int(center.X)+12, int(center.Y)+12)
				before := tt.Image()
				if update {
					worker.Usage = defs.TokenUsage{Input: 1800, Output: 31}
					d.handleConversationEvent(d.serverConnection, &runtimeclient.SessionStatusChanged{ConversationID: "conversation", Info: worker})
				}
				tt.Frame()
				after := tt.Image()
				if tt.HasText("↑1.8K ↓31") != update {
					t.Errorf("列表用量显示不符：收到用量=%t，文本=%q", update, tt.Texts())
				}
				if !update && reflect.DeepEqual(before.SubImage(box).(*image.RGBA).Pix, after.SubImage(box).(*image.RGBA).Pix) {
					t.Error("参照图标未旋转")
				}
				// 2. 在真实指针／手指事件中释放，按下的行仍应响应。
				if tc.touch {
					tt.FingerUp(row.Center())
				} else {
					tt.ReleaseButton(row.Center(), 0)
				}
				if d.getSelectedSessionTab().sessionID != "worker" {
					t.Error("更新后的按压释放没有打开子 Agent")
				}
				return after, box
			}
			want, box := render(false)
			got, updatedBox := render(true)
			if updatedBox != box {
				t.Fatalf("Spinner 区域改变：%v → %v", box, updatedBox)
			}
			differing := 0
			for y := box.Min.Y; y < box.Max.Y; y++ {
				for x := box.Min.X; x < box.Max.X; x++ {
					if want.RGBAAt(x, y) != got.RGBAAt(x, y) {
						differing++
					}
				}
			}
			if differing != 0 {
				t.Errorf("更新用量后 Spinner 区域 %v 有 %d 个像素偏离同帧参照", box, differing)
			}
		})
	}
}

// TestAgentTreeOrder 检查整组排列、运行次序、创建顺序、后台可见性与搜索祖先。
func TestAgentTreeOrder(t *testing.T) {
	// 1. 同一个三层树在不同状态和显示选项下得到不同的行。
	for _, tt := range []struct {
		name, query, rootName                              string
		created, showBackground, done, fallback, refreshed bool
		limit                                              int
		want                                               string
	}{
		{name: "下级运行时整组移动", limit: 10, want: "root running:2 b a a-child a-deep recent:2 d c"},
		{name: "按轮次开始时间，不随更新时刻换位", refreshed: true, limit: 10, want: "root running:2 b a a-child a-deep recent:2 d c"},
		{name: "无轮次时保留首次观测到的运行顺序", fallback: true, refreshed: true, limit: 10, want: "root running:2 a a-child a-deep b recent:2 d c"},
		{name: "结束后按整个子树的活动时间移到最近", done: true, limit: 10, want: "root running:1 b recent:3 a a-child a-deep d c"},
		{name: "创建时间使用父子优先顺序", created: true, limit: 1, want: "root a a-child a-deep b c d"},
		{name: "后台会话显示后参加分组", showBackground: true, limit: 10, want: "root running:2 b a a-child a-deep recent:3 background d c"},
		{name: "搜索匹配下级保留上级，不受最近组数上限", done: true, query: "ReSeArCh", limit: 0, want: "recent:1 a a-child a-deep"},
		{name: "搜索中文主 Agent 显示名", rootName: "主 Agent", query: "主 agent", want: "root"},
		{name: "搜索英文主 Agent 显示名", rootName: "Main Agent", query: "MAIN AGENT", want: "root"},
		{name: "搜索主 Agent 的底层名", rootName: "主 Agent", query: "default", want: "root"},
		{name: "显示更多按组计数", limit: 1, want: "root running:2 b a a-child a-deep recent:2 d more:1"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			record := func(id, parent defs.SessionID, updated int64) runtime.SessionRuntimeInfo {
				return runtime.SessionRuntimeInfo{Session: defs.Session{ID: id, ParentSessionID: parent, UpdatedAt: updated}}
			}
			infos := []runtime.SessionRuntimeInfo{record("a-deep", "a-child", 900), record("b", "root", 100), record("root", "", 0), record("c", "root", 200), record("d", "root", 600), record("a", "root", 300), record("a-child", "a", 400), record("background", "root", 800)}
			infos[0].Session.Labels = map[string]string{"area": "research"}
			infos[2].Session.AgentName = "default"
			infos[7].Session.Background = true
			infos[0].State, infos[1].State = session.SessionStateRunning, session.SessionStateStopping
			infos[0].ActiveTurnID, infos[1].ActiveTurnID = "00000000-00aa-7000-a000-000000000000", "00000000-00bb-7000-a000-000000000000"
			if tt.fallback {
				infos[0].ActiveTurnID, infos[1].ActiveTurnID = "", ""
			}
			if tt.done {
				infos[0].State = session.SessionStateIdle
			}
			if tt.refreshed {
				infos[0].Session.UpdatedAt = 1_000
			}
			rows, _ := orderedSessionInfos(infos, "root", tt.created, tt.showBackground, tt.query, tt.limit, map[defs.SessionID]int64{"a-deep": 150, "b": 120}, 2_000, tt.rootName)
			var got []string
			for _, row := range rows {
				if row.section != "" {
					got = append(got, fmt.Sprintf("%s:%d", row.section, row.count))
				} else {
					got = append(got, string(row.info.Session.ID))
				}
			}
			if strings.Join(got, " ") != tt.want {
				t.Fatalf("rows=%v, want %s", got, tt.want)
			}
		})
	}
}

// TestAgentTreeDisplayMenu 检查通过显示设置开关后台会话后可以打开该行。
func TestAgentTreeDisplayMenu(t *testing.T) {
	ui.TakeTurn(t)
	for _, touch := range []bool{false, true} {
		t.Run(fmt.Sprint(touch), func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = &touch
			d.preferences.Language = "en"
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			d.workspace.sessionInfos = []runtime.SessionRuntimeInfo{
				{Session: defs.Session{ID: tab.sessionID}},
				{Session: defs.Session{ID: "worker", ConversationID: d.workspace.record.ID, ParentSessionID: tab.sessionID, TaskName: "Background worker", Background: true}, Usage: defs.TokenUsage{Input: 51, Output: 12}},
			}
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					ui.Row().Children(d.agentPanelActions)
					d.agentPanel(tab)
				})
			}, 390, 650)
			defer tester.Close()
			if tester.HasText("Background worker") {
				t.Fatal("后台 Agent 默认可见")
			}
			if err := tester.Click(d.t("sidebar.display")); err != nil {
				t.Fatal(err)
			}
			tester.Advance(time.Second)
			if err := tester.Click(d.t("panel.agent.showBackground")); err != nil {
				t.Fatal(err)
			}
			tester.Advance(time.Second)
			if !tester.HasText("Background worker") || !tester.HasText("↑51 ↓12") {
				t.Fatal(tester.Texts())
			}
			if err := tester.Click("Session worker"); err != nil {
				t.Fatal(err)
			}
			if d.getSelectedSessionTab().sessionID != "worker" {
				t.Fatal("未进入后台会话")
			}
		})
	}
}

// TestAgentTreeActionInset 检查桌面行尾操作留白与触控点击槽。
func TestAgentTreeActionInset(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name        string
		touch       bool
		side, inset float32
	}{{"desktop", false, 20, 4}, {"touch", true, 44, 12}} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = &tc.touch
			d.preferences.Style = "workbench"
			tab := d.getSelectedSessionTab()
			tab.sessionID = "external"
			info := runtime.SessionRuntimeInfo{Session: defs.Session{ID: "external", TaskName: "External agent"}}
			info.Session.External = new(defs.ExternalSession)
			tt := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill)).Children(func() {
					d.agentTreeRow(tab, func() agentPanelRow { return agentPanelRow{info: info} }, func() bool { return true }, func() string { return "" }, time.Now)
				})
			}, 390, 150)
			defer tt.Close()
			row, foundRow := tt.Find("Session external")
			button, foundButton := tt.Find(d.t("session.actions"))
			if !foundRow || !foundButton || button.W != tc.side || button.H != tc.side || row.X+row.W-button.X-button.W != tc.inset {
				t.Fatalf("会话行 %v，操作按钮 %v；期望按钮边长 %v、右距 %v", row, button, tc.side, tc.inset)
			}
			if !tc.touch && button.Y-row.Y != tc.inset {
				t.Fatalf("桌面按钮上距应与右距一致：%v / %v", row, button)
			}
		})
	}
}

// TestAgentTreeStateColumn 验证名称使用剩余宽度，长名称省略时仍给状态和用量留出完整空间。
func TestAgentTreeStateColumn(t *testing.T) {
	ui.TakeTurn(t)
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
			d.preferences.AgentCreatedOrder = true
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
			tester := ui.NewTester(func() {
				c := ui.Current()
				d.applyAppearance()
				theme := kit.GetTheme()
				tokenWidth = c.ShapeText(tokens, s.Of(s.Font(theme.Typography.MonoFont), s.FontSize(theme.Typography.CaptionSize), s.FontWeight(400), s.FontFeatures("tnum")), 0).Width
				for i, info := range d.workspace.sessionInfos {
					nameWidths[i] = c.ShapeText(info.Session.TaskName, s.Of(s.Font(theme.Typography.Font), s.FontSize(theme.Typography.BodySize), s.FontWeight(400)), 0).Width
				}
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.agentPanel(d.workspace.lastSessionTab) })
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
			if nameBoxes[1].X != nameBoxes[0].X || nameBoxes[2].X != nameBoxes[1].X {
				t.Errorf("unexpected tree indentation: %+v", nameBoxes)
			}
			// 3. 有状态时才在名称右侧的 16pt 状态位绘制图标。
			model, found := tester.Find("sonnet")
			rootUsage, hasUsage := tester.Find("↑1.2K ↓34")
			if !found || !hasUsage || model.X != nameBoxes[0].X || model.Y <= nameBoxes[0].Y || model.Y+model.H/2 != rootUsage.Y+rootUsage.H/2 || model.X+model.W >= rootUsage.X || rootUsage.X+rootUsage.W != 280-12 {
				t.Fatalf("model and usage are not aligned beneath the name: name %v, model %v, usage %v", nameBoxes[0], model, rootUsage)
			}
			name := nameBoxes[1]
			token, ok := tester.Find(tokens)
			if !ok || token.W+1 < tokenWidth || token.X+token.W != 280-12 || token.Y < name.Y+name.H {
				t.Fatalf("title %+v, tokens %+v (need %.1f), panel width 280", name, token, tokenWidth)
			}
			x, y := int(name.X+name.W)+8, int(name.Y+name.H/2)-8
			frame := tester.Image()
			background := frame.RGBAAt(x-2, y)
			// 在同一位置按实际字体画参考省略文本，检查名称末尾确实绘制省略号而非直接裁切。
			reference := ui.NewTester(func() {
				d.applyAppearance()
				theme := kit.GetTheme()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.RGB(background.R, background.G, background.B))).Children(func() {
					theme.TextRole(ui.Text(d.workspace.sessionInfos[1].Session.TaskName).Style(s.SingleLine(true), s.Ellipsis("…"), s.Position(s.Absolute), s.Top(name.Y), s.Left(name.X), s.Width(name.W)), kit.TextUI).Style(s.TextColor(theme.Colors.Text))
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

// TestPanelRows 检查 Agent 行的非空闲状态、上下文事实的估算与未知写法，以及 Turn 行的 token 与状态。
func TestPanelRows(t *testing.T) {
	ui.TakeTurn(t)
	for _, tt := range []struct {
		name  string
		build func(*Desktop)
		view  func(*Desktop, *sessionTab)
		want  []string
		deny  []string
	}{
		{"agent states", func(d *Desktop) {
			d.workspace.sessionInfos = []runtime.SessionRuntimeInfo{{Session: defs.Session{ID: "a", AgentName: "default"}, State: session.SessionStateIdle}, {Session: defs.Session{ID: "b", AgentName: "worker"}, State: session.SessionStateStopped}}
		}, (*Desktop).agentsTreeView, []string{"已停止", "worker"}, []string{"空闲"}},
		{"estimated and unknown facts", func(d *Desktop) {
			d.getSelectedSessionTab().contextUsage = &runtime.SessionContextUsage{NextRequest: runtime.ContextUsage{Tokens: 1500, Window: 0, Source: runtime.ContextUsageSourceEstimated}}
		}, (*Desktop).contextView, []string{"≈1.5K", "未知"}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			tt.build(d)
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { tt.view(d, d.workspace.lastSessionTab) })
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
	failed    bool
}

func (c *pagedTurnsClient) GetContextUsage(context.Context, defs.ConversationID, defs.SessionID) (runtime.SessionContextUsage, error) {
	return runtime.SessionContextUsage{}, nil
}

func (c *pagedTurnsClient) ListTurns(_ context.Context, req *runtimeclient.ListTurnsRequest) (runtimeclient.ListTurnsResult, error) {
	var page runtimeclient.ListTurnsResult
	if req.SessionID != "root" {
		return page, nil
	}
	c.rootReads++
	if !c.failed {
		c.failed = true
		return page, fmt.Errorf("Could not read turns")
	}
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

// TestTurnsAcrossSessionTabs 翻到第 31 条后切换标签，再回来仍保留整个续页。
func TestTurnsAcrossSessionTabs(t *testing.T) {
	ui.TakeTurn(t)
	for _, tail := range []int{1, 4} {
		t.Run(fmt.Sprint(30+tail), func(t *testing.T) {
			d := testDesktop()
			openIdleConversation(d, "")
			root := d.getSelectedSessionTab()
			d.preferences.Language = "en"
			seedTrajectoryHistory(root, 1)
			root.turnIDs = nil
			root.contextUsage = &runtime.SessionContextUsage{}
			root.sessionDetails = &conversation.SessionDetails{}
			d.openSessionTab(d.workspace, d.workspace.layout, "review")
			d.getSelectedSessionTab().readingReady = true
			d.openSessionTab(d.workspace, d.workspace.layout, "root")
			win := &testUpdateWindow{&mygo.Window{}, make(chan func(), 4)}
			cl := &pagedTurnsClient{remaining: tail}
			d.client = cl
			d.window = win
			settle := func() { d.tasks.Wait(); win.dispatch() }
			tester := ui.NewTester(d.view, 1440, 820)
			defer tester.Close()
			tester.Advance(time.Second)
			d.openPanel(panelContext)
			tester.Advance(time.Second)
			trajectoryClick(t, tester, d.t("trajectory.title"))
			settle()
			tester.Advance(time.Second)
			if cl.rootReads != 1 || !tester.HasText("Could not read turns") {
				t.Fatal(cl.rootReads, tester.Texts())
			}
			trajectoryClick(t, tester, d.t("retry"))
			settle()
			tester.Advance(time.Second)
			settle()
			tester.Advance(time.Second)
			d.openSessionTab(d.workspace, d.workspace.layout, "review")
			tester.Frame()
			settle()
			d.openSessionTab(d.workspace, d.workspace.layout, "root")
			tester.Frame()
			settle()
			if len(root.turnIDs) != 30+tail || root.turnIDs[30] != "31" || cl.rootReads != 3 {
				t.Fatalf("切回后 %d 条，根页 RPC %d 次", len(root.turnIDs), cl.rootReads)
			}
			target := root.getReadingTarget()
			d.handleConversationEvent(d.workspace.server, &runtimeclient.TurnStarted{ConversationID: target.ConversationID, SessionID: target.SessionID, TurnID: "new-turn"})
			item := &defs.Item{ID: "new-user", TurnID: "new-turn", UpdatedAt: 1786506300000, Kind: defs.ItemMessage, Message: &defs.Message{From: &defs.Address{Kind: defs.IdentityUser}, Content: replaceDraftText(nil, "New turn after numbering")}}
			root.mergeSavedItems([]runtimeprotocol.LoggedItem{{Ordinal: storage.Ordinal(len(root.items) + 1), Item: item}}, true)
			root.itemsChanged.Notify()
			tester.Advance(time.Second)
			trajectoryClick(t, tester, "New turn after numbering")
			if !tester.HasText(fmt.Sprintf("Turn %d", 31+tail)) {
				t.Fatal(tester.Texts())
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
	ui.TakeTurn(t)
	for _, panel := range []string{panelContext, panelRPC} {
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

// TestAgentPanelTooltip 检查浮卡列表外距、模型对齐和本地化侧向提示。
func TestAgentPanelTooltip(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct{ language, hint string }{{"zh-CN", "状态：空闲"}, {"en", "Status: Idle"}} {
		t.Run(tc.language, func(t *testing.T) {
			// 1. 在右侧浮卡展示主会话和已完成的子任务。
			d := testDesktop()
			openIdleConversation(d, "")
			d.preferences.Language = tc.language
			d.preferences.Style = "floating"
			d.preferences.Palette = "neutral"
			d.preferences.Workspace.Right = kit.DockState{Open: true, ActivePanel: panelAgent, Size: 320}
			d.workspace.sessionInfos = []runtime.SessionRuntimeInfo{{Session: defs.Session{ID: "root"}}, {Session: defs.Session{ID: "child", ParentSessionID: "root", TaskName: "Review", Model: defs.ModelSelection{Ref: defs.ModelRef{ModelID: "review-model"}}}, State: session.SessionStateIdle, LastTurnStatus: defs.TurnStatusCompleted, Usage: defs.TokenUsage{Input: 1200, Output: 30}}}
			tt := ui.NewTester(d.view, 1200, 640)
			tt.Frame()
			row, _ := tt.Find("Session child")
			name, _ := tt.Find("Review")
			model, _ := tt.Find("review-model")
			if name.X != model.X || model.Y <= name.Y || row.W != 312 {
				t.Fatalf("名称 %v，模型 %v，行 %v", name, model, row)
			}
			// 2. 提示位于行左侧，已显示的用量和原始状态不再重复。
			tt.MoveTo(ui.Point{X: row.X + 40, Y: row.Y + 16})
			tt.Advance(time.Second)
			tip, ok := tt.Find(tc.hint)
			if !ok || tip.X+tip.W >= row.X || tt.HasText("idle  completed") || tt.HasText(d.t("input.tokens")+" 1.2K") {
				t.Fatalf("提示 %v，行 %v，文本 %v", tip, row, tt.Texts())
			}
		})
	}
}

// TestAgentPanelScrollContinuity 进度更新后仍能在列表中读同一行。
func TestAgentPanelScrollContinuity(t *testing.T) {
	ui.TakeTurn(t)
	for _, width := range []float32{330, 420} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			d := testDesktop()
			openIdleConversation(d, "busy")
			d.preferences.AgentCreatedOrder = true
			tab := d.getSelectedSessionTab()
			for i := range 45 {
				d.workspace.sessionInfos = append(d.workspace.sessionInfos, runtime.SessionRuntimeInfo{Session: defs.Session{ID: defs.SessionID(fmt.Sprint(i)), ParentSessionID: "root", TaskName: fmt.Sprintf("worker-%02d", i)}})
			}
			tt := ui.NewTester(func() { d.applyAppearance(); d.agentPanel(tab) }, width, 290)
			defer tt.Close()
			tt.Advance(time.Second)
			first, _ := tt.Find("worker-10")
			tt.Scroll(ui.Point{X: 150, Y: 125}, 0, 300)
			tt.Advance(time.Second)
			before, ok := tt.Find("worker-10")
			if !ok || before.Y >= first.Y {
				t.Fatal(before, first, tt.Texts())
			}
			for i := range 20 {
				notifyWorkspaceActivity(d, i)
				tt.Frame()
				if r, ok := tt.Find("worker-10"); !ok || r != before {
					t.Fatal(i, before, r)
				}
			}
		})
	}
}

// sessionLookupClient 允许按不同顺序交付两个 Session 查询结果。
type sessionLookupClient struct {
	openingPageClient
	first, second <-chan struct{}
	firstError    bool
}

func (c *sessionLookupClient) GetSessionByID(ctx context.Context, id defs.SessionID) (defs.Session, error) {
	finish := c.second
	if id == "first" {
		finish = c.first
	}
	select {
	case <-ctx.Done():
		return defs.Session{}, ctx.Err()
	case <-finish:
	}
	if id == "first" && c.firstError {
		return defs.Session{}, fmt.Errorf("session lookup failed")
	}
	return defs.Session{ID: id, ConversationID: "conversation"}, nil
}

// TestOpenUnknownSessionKeepsLatestSelection 验证旧查询成功或失败都不会修改后点选中的 Session。
func TestOpenUnknownSessionKeepsLatestSelection(t *testing.T) {
	for _, tc := range []struct {
		name       string
		firstError bool
	}{{"late success", false}, {"late error", true}} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			openIdleConversation(d, "")
			d.workspace.record.ID = "conversation"
			d.ctx = t.Context()
			first, second := make(chan struct{}), make(chan struct{})
			win := &testUpdateWindow{updates: make(chan func(), 16)}
			d.window = win
			d.client = &sessionLookupClient{first: first, second: second, firstError: tc.firstError}
			pane := d.workspace.selectedPane
			d.openSession(d.workspace, pane, "first")
			d.openSession(d.workspace, pane, "second")
			close(second)
			select {
			case update := <-win.updates:
				update()
			case <-time.After(time.Second):
				t.Fatal("second lookup did not complete")
			}
			if got := d.workspace.lastSessionTab.sessionID; got != "second" {
				t.Fatalf("selected %s after second lookup", got)
			}
			close(first)
			d.tasks.Wait()
			win.dispatch()
			if got := d.workspace.lastSessionTab.sessionID; got != "second" || len(d.pendingToasts) != 0 {
				t.Fatalf("late reply changed selection or surfaced an error: %s, %+v", got, d.pendingToasts)
			}
		})
	}
}

// 用量面板把详细配置放在独立页签，刷新不会切页。
func TestContextUsageTabs(t *testing.T) {
	ui.TakeTurn(t)
	d := testDesktop()
	d.preferences.Language = "en"
	openIdleConversation(d, "")
	tab := d.getSelectedSessionTab()
	tab.contextUsage = &runtime.SessionContextUsage{Window: 32000, ThresholdTokens: 25600, NextRequest: runtime.ContextUsage{Tokens: 10000, Source: runtime.ContextUsageSourceActual}, SystemTokens: 896, ToolTokens: 6100}
	tab.sessionDetails = &conversation.SessionDetails{Session: defs.Session{AgentName: "fixture-agent"}}
	view := ui.NewTester(func() { d.applyAppearance(); d.contextPanel(tab) }, 360, 640)
	defer view.Close()
	if !view.HasText("31%") || !view.HasText("Tool definitions") || view.HasText("fixture-agent") {
		t.Fatal(view.Texts())
	}
	if err := view.Click(d.t("session.configuration")); err != nil {
		t.Fatal(err)
	}
	tab.contextUsageChanged.Notify()
	view.Frame()
	if !view.HasText("fixture-agent") || view.HasText("31%") {
		t.Fatal(view.Texts())
	}
}
