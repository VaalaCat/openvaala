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

// TestPanelReadErrorsRetryIndependently 检查重试一项读取时不会清除另一项读取的失败。
func TestPanelReadErrorsRetryIndependently(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		panel, cleared, retained string
	}{
		{panelTurns, "visible turns failed", "turn list failed"},
		{panelContext, "context usage failed", "session details failed"},
	} {
		t.Run(tc.panel, func(t *testing.T) {
			d := testDesktop()
			d.ctx, d.preferences.Language = t.Context(), "en"
			openIdleConversation(d, "")
			tab := d.workspace.getRootSessionTab()
			tab.items = []viewItem{{Item: &defs.Item{ID: "item", TurnID: "turn"}}}
			win := &testUpdateWindow{updates: make(chan func(), 16)}
			d.window, d.client = win, &panelReadClient{}
			if tc.panel == panelTurns {
				d.loadVisibleTurns(tab)
				d.loadTurns(tab, true)
			} else {
				d.loadContext(tab, false)
				d.loadContext(tab, true)
			}
			d.tasks.Wait()
			win.dispatch()
			view := ui.NewTester(func() {
				d.applyAppearance()
				d.panelBody(tab, tc.panel, "", func() {})
			}, 520, 640)
			defer view.Close()
			if !view.HasText(tc.cleared) || !view.HasText(tc.retained) {
				t.Fatalf("independent errors not shown: %q", view.Texts())
			}
			retry := func() {
				t.Helper()
				if err := view.Click(d.t("retry")); err != nil {
					t.Fatal(err)
				}
				d.tasks.Wait()
				win.dispatch()
				view.Frame()
			}
			retry()
			if view.HasText(tc.cleared) || !view.HasText(tc.retained) {
				t.Fatalf("retry affected the wrong query: %q", view.Texts())
			}
			retry()
			if view.HasText(tc.retained) || view.HasText(d.t("retry")) {
				t.Fatalf("second query did not recover: %q", view.Texts())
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
			tester := ui.NewTester(func() {
				kit.ApplyTheme(theme)
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(0)).Children(func() {
					kit.Header("Agent", nil)
					d.agentPanel(d.workspace.lastSessionTab)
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
					Usage:   defs.TokenUsage{Input: 1200, Output: 20},
				}
				d.workspace.sessionInfos = append(d.workspace.sessionInfos, worker)
				tt := ui.NewTester(func() { d.applyAppearance(); d.agentPanel(d.workspace.lastSessionTab) }, tc.width, 240)
				defer tt.Close()
				row, ok := tt.Find("Session worker")
				if !ok {
					t.Fatal("找不到运行中的子 Agent 行")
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
				wantUsage := "↑1.2K ↓20"
				if update {
					worker.Usage = defs.TokenUsage{Input: 1800, Output: 31}
					d.handleConversationEvent(d.serverConnection, &runtimeclient.SessionStatusChanged{ConversationID: "conversation", Info: worker})
					wantUsage = "↑1.8K ↓31"
				}
				tt.Frame()
				after := tt.Image()
				if !tt.HasText(wantUsage) {
					t.Errorf("列表用量未刷新为 %q：%q", wantUsage, tt.Texts())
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
	ui.TakeTurn(t)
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
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Gap(0)).Children(func() {
					d.agentsTreeView(tab)
					ui.Box().Style(s.Height(12)).Label("After agent tree")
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
					tester.ClickAt(ui.Point{X: workerRow.X + workerRow.W/2, Y: workerRow.Y + 1})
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
	ui.TakeTurn(t)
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
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Gap(0)).Children(func() { d.agentsTreeView(tab) })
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
					d.agentTreeRow(tab, func() runtime.SessionRuntimeInfo { return info }, func() bool { return true })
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
			if nameBoxes[1].X-nameBoxes[0].X != 16 || nameBoxes[2].X != nameBoxes[1].X {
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
			x, y := int(name.X+name.W)+4, int(name.Y+name.H/2)-8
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

// TestTurnHistoryReading 检查原生 Turn 列表按视口绘制并保留末尾滚动入口。
func TestTurnHistoryReading(t *testing.T) {
	ui.TakeTurn(t)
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
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.turnsView(d.workspace.lastSessionTab) })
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

// TestTurnHistoryLiveStatus 检查 Turn 行在内容变化时继续旋转，并在结束后替换状态图标。
func TestTurnHistoryLiveStatus(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name   string
		want   string
		update func(*Desktop, *sessionTab)
	}{
		{"token usage", "#1 19 / 6", func(_ *Desktop, tab *sessionTab) {
			turn := tab.turns["turn"]
			turn.Usage = defs.TokenUsage{Input: 19, Output: 6}
			tab.turns[turn.ID] = turn
			tab.itemsChanged.Notify()
		}},
		{"transcript update", "#1 10 / 2", func(d *Desktop, _ *sessionTab) { notifyWorkspaceActivity(d, 1) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 在相同帧读取更新前后的 Spinner 区域。
			render := func(update bool) (*image.RGBA, image.Rectangle) {
				d := testDesktop()
				d.preferences.Language = "en"
				openIdleConversation(d, "turn")
				tab := d.getSelectedSessionTab()
				tab.turnIDs = []defs.TurnID{"turn"}
				tab.turns["turn"] = defs.Turn{ID: "turn", Status: defs.TurnStatusRunning, Usage: defs.TokenUsage{Input: 10, Output: 2}}
				tt := ui.NewTester(func() { d.applyAppearance(); d.turnsPanel(tab) }, 330, 180)
				defer tt.Close()
				tt.Advance(210 * time.Millisecond)
				spinner, ok := tt.Find("Running")
				if !ok {
					t.Fatalf("运行图标不可见：%q", tt.Texts())
				}
				box := image.Rect(int(spinner.X)-2, int(spinner.Y)-2, int(spinner.X+spinner.W)+2, int(spinner.Y+spinner.H)+2)
				if update {
					tc.update(d, tab)
				}
				tt.Frame()
				after := tt.Image()
				if update && !tt.HasText(tc.want) {
					t.Errorf("未显示 %q，实际 %q", tc.want, tt.Texts())
				}
				// 2. 完成后不再显示运行图标。
				turn := tab.turns["turn"]
				turn.Status = defs.TurnStatusCompleted
				tab.turns[turn.ID] = turn
				tab.activeTurnChanged.Notify()
				tt.Frame()
				if _, ok := tt.Find("Running"); ok {
					t.Error("Turn 完成后仍显示运行图标")
				}
				return after, box
			}
			want, box := render(false)
			got, _ := render(true)
			for y := box.Min.Y; y < box.Max.Y; y++ {
				for x := box.Min.X; x < box.Max.X; x++ {
					if want.RGBAAt(x, y) != got.RGBAAt(x, y) {
						t.Fatalf("历史轮次 Spinner 区域 %v 偏离同帧参照，首个像素 (%d,%d)", box, x, y)
					}
				}
			}
		})
	}
}

// TestContextUsagePreservesDisclosure 检查用量刷新不打断会话配置开合。
func TestContextUsagePreservesDisclosure(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name string
		open bool
	}{{"opening", false}, {"closing", true}} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 按住当前配置开关，再交付新的 token 数。
			d := testDesktop()
			d.preferences.Language = "en"
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			tab.contextUsage = &runtime.SessionContextUsage{NextRequest: runtime.ContextUsage{Source: runtime.ContextUsageSourceActual, Tokens: 1000}}
			tab.sessionDetails = &conversation.SessionDetails{Session: defs.Session{AgentName: "fixture-agent"}}
			tab.sessionDetailsOpen = tc.open
			tt := ui.NewTester(func() { d.applyAppearance(); d.contextPanel(tab) }, 330, 520)
			defer tt.Close()
			toggle, ok := tt.Find("Session configuration")
			if !ok || tt.HasText("fixture-agent") != tc.open {
				t.Fatalf("配置开关或初始状态错误：%q", tt.Texts())
			}
			tt.PressButton(toggle.Center(), 0, 1)
			tab.contextUsage = &runtime.SessionContextUsage{NextRequest: runtime.ContextUsage{Source: runtime.ContextUsageSourceActual, Tokens: 2400}}
			tab.contextUsageChanged.Notify()
			tt.Frame()
			// 2. 松开后完成配置开合，新的 token 数仍然可读。
			tt.ReleaseButton(toggle.Center(), 0)
			tt.Advance(time.Second)
			if !tt.HasText("2.4K") || tt.HasText("fixture-agent") == tc.open {
				t.Fatalf("用量或配置状态未更新：%q", tt.Texts())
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
	ui.TakeTurn(t)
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
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Effect(func() { d.navigationChanged.Get(); d.workspace.tabListChanged.Get(); d.loadShownPanels() })
			}, 1280, 820)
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
	ui.TakeTurn(t)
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
