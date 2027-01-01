package app

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/VaalaCat/mygo"
	"github.com/VaalaCat/mygo-kit"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/mygo/ui/editor"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/storage"
)

// tabSubscriptionClient 记录桌面实际归还的会话订阅。
type tabSubscriptionClient struct {
	historyPageClient
	closed []defs.SessionID
}

// TestPaneSplitMenu 验证标签组菜单把本组所选页放到右侧或下方。
func TestPaneSplitMenu(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name, action     string
		vertical, single bool
	}{
		{"right", "pane.split.right", false, false},
		{"single-right", "pane.split.right", false, true},
		{"down", "pane.split.down", true, false},
		{"single-down", "pane.split.down", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			openIdleConversation(d, "")
			label := "review"
			if tc.single {
				d.executors = []conversation.ExecutorDetails{{ID: "remote", Capabilities: []defs.ExecutorCapability{defs.ExecutorCapabilityTerminal}}}
				d.workspace.record.ExecutorSettings = defs.ExecutorSettings{DefaultExecutorID: "remote", WorkspaceDirectories: map[string]string{"remote": "/work/docs"}}
				label = "docs"
			} else {
				d.openSessionTab(d.workspace, d.workspace.layout, "review")
			}
			tester := ui.NewTester(func() {
				kit.ApplyTheme(kit.OneLight())
				d.conversationView()
			}, 1100, 700)
			for _, label := range []string{d.t("pane.split"), d.t(tc.action)} {
				if err := tester.Click(label); err != nil {
					t.Fatal(err)
				}
			}
			tester.Frame()
			if tc.single {
				term := d.getSelectedTerminal()
				if term == nil || term.directory != "/work/docs" || term.executorID != "remote" {
					t.Fatal("新组没有对话工作位置的终端")
				}
				defer term.state.Close()
			}
			root, rootOK := tester.Find(d.t("root.session"))
			review, reviewOK := tester.Find(label)
			if !rootOK || !reviewOK || tc.vertical && review.Y <= root.Y || !tc.vertical && review.X <= root.X {
				t.Fatalf("分屏位置不对：主标签 %v 子标签 %v", root, review)
			}
		})
	}
}

// TestPaneTabDrag 用指针拖动可见的标题，验证各组的标签顺序和独立选中项。
func TestPaneTabDrag(t *testing.T) {
	ui.TakeTurn(t)
	const width, height = 1100, 700
	for _, tc := range []struct {
		name, from, to       string
		preSplit             bool
		wantGroups, wantTabs string
	}{
		{"move left", "scan", "review", false, "root,scan,review", "scan"},
		{"move right to bar end", "review", "tail", false, "root,scan,review", "review"},
		{"drop on right edge", "root", "right", false, "review,scan|root", "scan|root"},
		{"drop on bottom edge", "review", "bottom", false, "root,scan|review", "scan|review"},
		{"move across groups", "scan", "review", true, "root|scan,review", "root|scan"},
		{"collapse source", "review", "scan", true, "root,review,scan", "review"},
		{"only tab cannot split itself", "review", "right", true, "root,scan|review", "scan|review"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 给要拖动的页放入足以滚动的历史；预先分屏的场景把 review 放在右侧。
			d := testDesktop()
			openIdleConversation(d, "")
			conversation, pane := d.workspace, d.workspace.layout
			d.openSessionTab(conversation, pane, "review")
			d.openSessionTab(conversation, pane, "scan")
			source := conversation.getSessionTab(conversation.record.ID, defs.SessionID(tc.from))
			for i := range 60 {
				label := fmt.Sprintf("history row %d", i)
				source.items = append(source.items, viewItem{Ordinal: storage.Ordinal(i + 1), Item: &defs.Item{ID: defs.ItemID(label), Kind: defs.ItemMessage, Message: &defs.Message{From: &defs.Address{Kind: defs.IdentityUser}, Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: label}}}}}})
			}
			if tc.preSplit {
				conversation.splitTab(conversation.getSessionTab(conversation.record.ID, "review"), pane, pane, kit.SplitRow)
			}
			tester := ui.NewTester(func() {
				d.applyAppearance()
				d.conversationView()
			}, width, height)
			tester.Advance(time.Second)
			title := func(id string) string {
				if id == "root" {
					return d.t("root.session")
				}
				return id
			}
			// 2. 跨组时先滚到历史中间，拖放后仍应显示同一条历史。
			const anchor = "history row 25"
			if tc.name == "move across groups" {
				source.messageList.ScrollTo(25, s.Start)
				tester.Frame()
				if !tester.HasText(anchor) || source.messageList.AtEnd() {
					t.Fatalf("拖动前未滚到历史中间：%v", tester.Texts())
				}
			}
			from, ok := tester.Find(title(tc.from))
			if !ok {
				t.Fatalf("找不到来源标签：%v", tester.Texts())
			}
			x, y := float32(width-10), float32(height/2)
			switch tc.to {
			case "right":
			case "bottom":
				x, y = width/3, height-10
			case "tail":
				x, y = width/2, from.Y+from.H/2
			default:
				to, ok := tester.Find(title(tc.to))
				if !ok {
					t.Fatalf("找不到目标标签：%v", tester.Texts())
				}
				x, y = to.X+to.W/2, to.Y+to.H/2
			}
			tester.Press(ui.Point{X: from.X + from.W/2, Y: from.Y + from.H/2}, 0)
			tester.MoveTo(ui.Point{X: x, Y: y})
			tester.Release(ui.Point{X: x, Y: y})
			tester.Frame()
			// 3. 树中保留原来的标签；拖走的主会话仍只有标题，没有关闭按钮。
			var groups, selected []string
			for group := range conversation.layout.leaves {
				var tabs []string
				for _, item := range group.tabs {
					tabs = append(tabs, string(item.(*sessionTab).sessionID))
				}
				groups, selected = append(groups, strings.Join(tabs, ",")), append(selected, tabs[group.selectedTabIndex])
			}
			if strings.Join(groups, "|") != tc.wantGroups || strings.Join(selected, "|") != tc.wantTabs {
				t.Fatalf("分组 %v，选中 %v；预期 %s / %s", groups, selected, tc.wantGroups, tc.wantTabs)
			}
			if conversation.getSessionTab(conversation.record.ID, source.sessionID) != source {
				t.Fatal("拖放替换了会话标签")
			}
			if tc.name == "move across groups" && (!tester.HasText(anchor) || source.messageList.AtEnd()) {
				t.Fatalf("跨组后阅读位置丢失：%v", tester.Texts())
			}
			if tc.from == "root" {
				if conversation.getRootSessionTab() != source {
					t.Fatal("移动后未找到主会话")
				}
				tester.ClickAt(ui.Point{X: width/2 + 40, Y: from.Y + from.H/2})
				tester.Key(0, ui.KeyTab)
				if !tester.Focused(d.t("pane.new")) {
					t.Fatal("主标签之后应直接聚焦本组菜单，没有关闭按钮")
				}
			}
		})
	}
}

func (c *tabSubscriptionClient) CloseConversationSession(_ context.Context, _ defs.ConversationID, id defs.SessionID) error {
	c.closed = append(c.closed, id)
	return nil
}

// TestCloseSessionTab 检查重复打开不重订阅、主标签不可关闭，子页只归还自己的订阅。
func TestCloseSessionTab(t *testing.T) {
	for _, tc := range []struct {
		selected defs.SessionID
		split    bool
	}{{"root", false}, {"review", true}} {
		t.Run(string(tc.selected), func(t *testing.T) {
			d := testDesktop()
			openIdleConversation(d, "")
			client := &tabSubscriptionClient{historyPageClient: historyPageClient{opened: make(chan runtimeclient.OpenConversationRequest, 3)}}
			d.client = client
			d.window = &mygo.Window{}
			pane := d.workspace.layout
			root := d.getSelectedSessionTab()
			d.openSessionTab(d.workspace, pane, "review")
			review := d.getSelectedSessionTab()
			if tc.split {
				d.workspace.splitTab(review, pane, pane, kit.SplitRow)
			}
			d.openSessionTab(d.workspace, pane, "review")
			d.openSessionTab(d.workspace, pane, tc.selected)
			d.tasks.Wait()
			d.closeSessionTab(root)
			d.closeSessionTab(review)
			d.tasks.Wait()
			if len(client.opened) != 1 || (<-client.opened).SessionID != "review" || !slices.Equal(client.closed, []defs.SessionID{"review"}) || d.getSelectedSessionTab() != root || d.workspace.layout != pane {
				t.Fatalf("关闭后订阅不对：%v", client.closed)
			}
		})
	}
}

// TestPaneMessageActions 检查另一组正在查看时，正文操作使用点击所在的会话。
func TestPaneMessageActions(t *testing.T) {
	ui.TakeTurn(t)
	for _, action := range []string{"inspect", "open session"} {
		t.Run(action, func(t *testing.T) {
			d := testDesktop()
			openIdleConversation(d, "")
			workspace, left := d.workspace, d.workspace.layout
			root := workspace.getRootSessionTab()
			root.items = []viewItem{{Item: &defs.Item{ID: "origin-message", Kind: defs.ItemSessionFork, SessionFork: &defs.SessionFork{SourceSessionID: "unopened"}}, Ordinal: 1}}
			workspace.sessionInfos = append(workspace.sessionInfos, runtime.SessionRuntimeInfo{Session: defs.Session{ID: "unopened", ConversationID: workspace.record.ID, TaskName: "unopened"}})
			d.openSessionTab(workspace, left, "review")
			review := d.getSelectedSessionTab()
			workspace.splitTab(review, left, left, kit.SplitRow)
			right := workspace.layout.second
			tester := ui.NewTester(d.view, 1440, 760)
			tester.Advance(time.Second)
			label := d.t("inspect")
			if action == "open session" {
				label = "Session unopened"
			}
			if err := tester.Click(label); err != nil {
				t.Fatal(err)
			}
			tester.Frame()
			if workspace.selectedPane != left || right.getSelectedTab() != review {
				t.Fatal("左侧正文操作改变了右侧标签或留在右组")
			}
			if action == "inspect" {
				if root.inspectedItem != "origin-message" || review.inspectedItem != "" || d.shownRightPanel != panelDebug {
					t.Fatal("右栏未打开源消息")
				}
			} else if tab, ok := left.getSelectedTab().(*sessionTab); !ok || tab.sessionID != "unopened" {
				t.Fatal("新标签未加到来源组")
			}
		})
	}
}

// TestClosePaneKeepsSiblingSplit 从三组中关闭唯一的左侧会话，右侧上下组仍显示原页。
func TestClosePaneKeepsSiblingSplit(t *testing.T) {
	ui.TakeTurn(t)
	for _, selected := range []string{"left", "bottom"} {
		t.Run(selected, func(t *testing.T) {
			d := testDesktop()
			openIdleConversation(d, "")
			workspace, left := d.workspace, d.workspace.layout
			root := workspace.getRootSessionTab()
			d.openSessionTab(workspace, left, "left")
			closing := d.getSelectedSessionTab()
			workspace.splitTab(root, left, left, kit.SplitRow)
			right := workspace.layout.second
			d.openSessionTab(workspace, right, "bottom")
			bottom := d.getSelectedSessionTab()
			workspace.splitTab(bottom, right, right, kit.SplitColumn)
			if selected == "left" {
				workspace.selectTab(left, 0)
			}
			putMessage := func(tab *sessionTab, text string) {
				tab.historyLoading = false
				tab.items = []viewItem{{Ordinal: 1, Item: &defs.Item{ID: defs.ItemID(text), Kind: defs.ItemMessage, Message: &defs.Message{Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: text}}}}}}}
			}
			putMessage(root, "top group content")
			putMessage(bottom, "bottom group content")
			d.closeSessionTab(closing)
			tester := ui.NewTester(d.view, 1440, 760)
			top, topOK := tester.Find("top group content")
			lower, lowerOK := tester.Find("bottom group content")
			if !topOK || !lowerOK || lower.Y <= top.Y || tester.HasText("left") {
				t.Fatalf("收拢后两组未显示原页：%v", tester.Texts())
			}
		})
	}
}

// TestPaneHeaderJunction 检查侧栏、标签栏和各类正文在分屏线两侧的物理像素。
func TestPaneHeaderJunction(t *testing.T) {
	ui.TakeTurn(t)
	for _, scale := range []int{1, 2} {
		for _, tc := range []struct {
			name  string
			index int
		}{{"root", 0}, {"child", 1}, {"terminal", 2}, {"loading", 0}, {"open-error", 0}} {
			t.Run(fmt.Sprintf("%s/%dx", tc.name, scale), func(t *testing.T) {
				// 1. 在真实侧栏旁显示标签组；自定义栏高和首屏未就绪时也必须对齐。
				d := testDesktop()
				if tc.name == "loading" || tc.name == "open-error" {
					d.beginConversationReading(d.serverConnection, "pending", "root", defs.Conversation{ID: "pending", Title: "所选对话", RootSessionID: "root"})
					if tc.name == "open-error" {
						d.handleReadingFailed(d.getSelectedReadingTarget(), fmt.Errorf("open failed"))
					}
				} else {
					openIdleConversation(d, "")
					pane := d.workspace.layout
					d.openSessionTab(d.workspace, pane, "review")
					term := newTerminalTab(d.workspace, "local", "/work/docs")
					t.Cleanup(term.state.Close)
					pane.tabs = append(pane.tabs, term)
					d.workspace.selectTab(pane, tc.index)
				}
				theme := kit.OneLight()
				theme.Colors.Border = s.Hex("#787878")
				theme.Colors.BorderVariant = theme.Colors.Border
				theme.Metrics.TabBarHeight = 40
				ws := kit.WorkspaceState{SidebarOpen: true, SidebarWidth: 260}
				tt := ui.NewTester(func() {
					kit.ApplyTheme(theme)
					kit.Workspace(&ws, kit.WorkspaceOpt{Sidebar: func() { d.sidebarView() }, Center: func() { d.conversationView() }})
				}, 1080, 480)
				tt.SetScale(float32(scale))
				tt.Frame()
				tt.Frame()
				img := tt.Image()
				border := color.RGBA{R: theme.Colors.Border.R, G: theme.Colors.Border.G, B: theme.Colors.Border.B, A: 255}
				split := int(ws.SidebarWidth) * scale
				height := int(theme.Metrics.TabBarHeight) * scale
				// 2. 交点周围逐像素检查：选中页下方断开标签底线，工具栏与正文之间始终有线。
				for _, seam := range []struct {
					y               int
					sidebar, center bool
				}{{height - scale, true, tc.index != 0}, {height + int(theme.Metrics.PaneToolbarHeight)*scale, false, true}} {
					for y := seam.y - 1; y <= seam.y+scale; y++ {
						for x := split - 4; x <= split+4; x++ {
							want := (x >= split && x < split+scale) || (y >= seam.y && y < seam.y+scale && (x < split && seam.sidebar || x > split && seam.center))
							if got := img.RGBAAt(x, y) == border; got != want {
								t.Errorf("(%d,%d) border=%v want %v", x, y, got, want)
								break
							}
						}
					}
				}
			})
		}
	}
}

// TestWorkspacePageHeader 检查普通页、提示态与设置页的第一行在侧栏交点对齐。
func TestWorkspacePageHeader(t *testing.T) {
	ui.TakeTurn(t)
	for _, page := range []string{"draft", "disconnected", "general", "hooks"} {
		t.Run(page, func(t *testing.T) {
			// 1. 使用与工具栏不同的顶栏高度，在实际工作台布局中切换页面。
			d := testDesktop()
			theme := kit.OneLight()
			theme.Colors.Border = s.Hex("#787878")
			theme.Colors.BorderVariant = theme.Colors.Border
			theme.Metrics.TabBarHeight = 40
			theme.Colors.TabBar = s.Hex("#e0dfdd")
			switch page {
			case "disconnected":
				d.clientStopped = true
			case "general", "hooks":
				d.page = page
			}
			ws := kit.WorkspaceState{SidebarOpen: true, SidebarWidth: 260}
			tt := ui.NewTester(func() {
				kit.ApplyTheme(theme)
				kit.Workspace(&ws, kit.WorkspaceOpt{Settings: func() bool { return d.page != "" }, Sidebar: func() { d.sidebarView() }, Center: func() {
					if d.page != "" {
						d.settingsView()
					} else {
						d.conversationView()
					}
				}})
			}, 1080, 480)
			tt.SetScale(2)
			tt.Frame()
			tt.Frame()
			img := tt.Image()
			bar := theme.Colors.TabBar
			if d.page == "" {
				if img.RGBAAt(900, 4) != (color.RGBA{R: bar.R, G: bar.G, B: bar.B, A: bar.A}) {
					t.Error("对话页头没有使用标签栏底色")
				}
			} else {
				// 在设置卡片右侧的留白取样。
				pageFill := img.RGBAAt(2000, 900)
				if img.RGBAAt(900, 4) != pageFill || img.RGBAAt(20, 450) != pageFill {
					t.Error("设置页头、导航和正文未使用同一底色")
				}
			}
			// 标题首个有色像素应落在 16pt 的正文起点附近，不能与左侧同名按钮混淆。
			firstInk := 0
			for x := 522; x < 800 && firstInk == 0; x++ {
				for y := 8; y < 70; y++ {
					if img.RGBAAt(x, y) != img.RGBAAt(900, y) {
						firstInk = x
						break
					}
				}
			}
			wantX := int(2 * (ws.SidebarWidth + theme.Space(4)))
			if firstInk < wantX || firstInk > wantX+4 {
				t.Errorf("标题字形起点=%d，正文左缘=%d", firstInk, wantX)
			}
			b := theme.Colors.Border
			border := color.RGBA{R: b.R, G: b.G, B: b.B, A: b.A}
			x, y := 520, 79
			// 2. 两边的横线都在顶栏内的最后 1pt，只有竖分隔线贯穿上下。
			for dy := -2; dy <= 1; dy++ {
				for dx := -2; dx <= 2; dx++ {
					if got := img.RGBAAt(x+dx, y+dy) == border; got != (dy == 0 || dy == -1 || dx == 0 || dx == 1) {
						t.Fatalf("(%d,%d) border=%v", x+dx, y+dy, got)
					}
				}
			}
		})
	}
}

// TestConversationPaneHeader 验证浮卡和普通工作台的标题、操作与改名。
func TestConversationPaneHeader(t *testing.T) {
	ui.TakeTurn(t)
	for _, style := range []string{"floating", "workbench", "sharp"} {
		t.Run(style, func(t *testing.T) {
			// 1. 打开主会话，检查标题和操作落在同一行还是分行。
			d := testDesktop()
			openIdleConversation(d, "")
			d.workspace.record.Title = "Review desktop layout"
			d.executors = []conversation.ExecutorDetails{{ID: "local", Capabilities: []defs.ExecutorCapability{defs.ExecutorCapabilityTerminal}}}
			theme, _ := kit.BuildTheme(style, "one", false)
			tester := ui.NewTester(func() {
				kit.ApplyTheme(theme)
				d.conversationView()
			}, 840, 520)
			find := func(label string) ui.Rect {
				t.Helper()
				bounds, ok := tester.Find(label)
				if !ok {
					t.Fatalf("找不到 %q：%v", label, tester.Texts())
				}
				return bounds
			}
			midY := func(bounds ui.Rect) float32 { return bounds.Y + bounds.H/2 }
			title := find(d.workspace.record.Title)
			more := find(d.t("conversation.actions"))
			newTab, split := find(d.t("pane.new")), find(d.t("pane.split"))
			floating := style == "floating"
			if midY(title) != midY(more) || midY(newTab) != midY(split) || (midY(newTab) == midY(title)) != floating || tester.HasText(d.t("root.session")) == floating {
				t.Fatalf("标题和操作位置不对：标题=%v 新增=%v 分屏=%v 更多=%v", title, newTab, split, more)
			}
			if !floating {
				return
			}
			if !(title.X < newTab.X && newTab.X < split.X && split.X < more.X && more.X > 770) {
				t.Fatalf("单行标题没有左对齐，或操作没有集中在右侧：%v %v %v %v", title, newTab, split, more)
			}
			// 2. 双击主会话标签进入编辑，取消后从新增菜单打开终端。
			tester.ClickCount(title.Center(), 2)
			tester.Frame()
			editor := find(d.t("rename.conversation"))
			if editor.X != title.X+36 || midY(editor) != midY(title) || find(d.t("pane.new")) != newTab {
				t.Fatalf("改名时标题或新增按钮发生位移：%v %v %v %v", title, editor, newTab, find(d.t("pane.new")))
			}
			tester.Key(0, ui.KeyEscape)
			for _, label := range []string{d.t("pane.new"), d.t("terminal"), d.workspace.record.Title} {
				if err := tester.Click(label); err != nil {
					t.Fatal(err)
				}
			}
			for term := range d.workspace.terminalTabs {
				defer term.state.Close()
			}
			tester.Frame()
			if d.workspace.layout.selectedTabIndex != 0 || len(d.workspace.layout.tabs) != 2 || midY(find(d.workspace.record.Title)) != midY(find(d.t("pane.new"))) {
				t.Fatal("新增标签后主会话标题未保留在标签行")
			}

		})
	}
}

// TestFloatingSessionPaneActions 验证浮岛会话分屏后仍可拖回、导航祖先和关闭子会话。
func TestFloatingSessionPaneActions(t *testing.T) {
	ui.TakeTurn(t)
	for _, action := range []string{"drag back", "ancestor", "close"} {
		t.Run(action, func(t *testing.T) {
			// 1. 打开嵌套会话并从分屏菜单将它移到右侧。
			d := testDesktop()
			openIdleConversation(d, "")
			d.workspace.record.Title = "Session layout"
			d.workspace.sessionInfos = append(d.workspace.sessionInfos,
				runtime.SessionRuntimeInfo{Session: defs.Session{ID: "review", ParentSessionID: "root", TaskName: "Review"}},
				runtime.SessionRuntimeInfo{Session: defs.Session{ID: "verify", ParentSessionID: "review", TaskName: "Verify"}},
			)
			originalPane := d.workspace.layout
			verify := d.openSessionTab(d.workspace, originalPane, "verify")
			theme, _ := kit.BuildTheme("floating", "one", false)
			tester := ui.NewTester(func() {
				kit.ApplyTheme(theme)
				d.conversationView()
			}, 1100, 520)
			click := func(label string) {
				t.Helper()
				if err := tester.Click(label); err != nil {
					t.Fatal(err)
				}
			}
			click(d.t("pane.split"))
			click(d.t("pane.split.right"))
			tester.Frame()
			ancestor, ancestorOK := tester.Find("Review")
			child, childOK := tester.Find("Verify")
			closeTab, closeOK := tester.Find(d.t("close"))
			if !ancestorOK || !childOK || !closeOK || ancestor.X <= 550 || ancestor.Y <= child.Y || child.X >= closeTab.X || closeTab.Y+closeTab.H/2 != child.Y+child.H/2 {
				t.Fatalf("分屏后标签关闭按钮或下方面包屑位置不对：%v %v %v", ancestor, child, closeTab)
			}
			// 2. 用指针操作标题或菜单，检查实际受影响的标签组。
			switch action {
			case "drag back":
				root, _ := tester.Find(d.workspace.record.Title)
				tester.Press(ui.Point{X: child.X + child.W/2, Y: child.Y + child.H/2}, 0)
				tester.MoveTo(ui.Point{X: root.X + root.W/2, Y: root.Y + root.H/2})
				tester.Release(ui.Point{X: root.X + root.W/2, Y: root.Y + root.H/2})
				tester.Frame()
				if d.workspace.layout != originalPane || originalPane.getSelectedTab() != verify {
					t.Fatal("子会话未拖回左组")
				}
			case "ancestor":
				click("Review")
				tester.Frame()
				if d.workspace.selectedPane != d.workspace.layout.second || d.getSelectedSessionTab().sessionID != "review" {
					t.Fatal("面包屑没有在本组打开祖先")
				}
			case "close":
				click(d.t("close"))
				tester.Frame()
				if d.workspace.layout != originalPane || tester.HasText("Verify") {
					t.Fatal("关闭会话没有收起右侧分组")
				}
			}
		})
	}
}

// TestDiffChangeNavigation 用快捷键和顶栏按钮跨改动跳转，到头尾时留在原处。
func TestDiffChangeNavigation(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name     string
		side     editor.DiffSide
		keyboard bool
		x        float32
	}{
		{"keyboard/new", editor.DiffNew, true, 570}, {"keyboard/old", editor.DiffOld, true, 70},
		{"toolbar/new", editor.DiffNew, false, 570}, {"toolbar/old", editor.DiffOld, false, 70},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 打开含两处改动的标签。
			d := testDesktop()
			openIdleConversation(d, "")
			w := d.workspace
			common := strings.Repeat("unchanged\n", 20)
			tab := &diffTab{workspace: w, loaded: true, location: defs.FileLocation{Path: "main.go"}, state: &editor.DiffState{Old: newFileBuffer("main.go", "one\n"+common+"two"), New: newFileBuffer("main.go", "first\n"+common+"second")}}
			pane := w.selectedPane
			pane.tabs = append(pane.tabs, tab)
			w.selectTab(pane, len(pane.tabs)-1)
			tt := ui.NewTester(func() { d.applyAppearance(); d.paneView(w, pane); d.handleTabShortcuts() }, 1000, 300)
			for _, version := range []string{"first", "updated"} {
				if version == "updated" {
					tab.state = &editor.DiffState{Old: tab.state.Old, New: newFileBuffer("main.go", "new first\n"+common+"second")}
					d.filesChanged.Notify()
					tt.Frame()
				}
				for _, key := range []string{"files.previousChange", "files.nextChange"} {
					bounds, found := tt.Find(d.t(key))
					if !found || bounds.W != 22 || bounds.H != 22 {
						t.Errorf("%s: %s bounds=%+v, want 22×22", version, key, bounds)
					}
				}
			}
			// 2. 在两处改动之间定位光标，从指定侧向前跳转。
			tt.ClickAt(ui.Point{X: tc.x, Y: 96})
			side := tab.state.ActiveSide()
			if side != tc.side {
				t.Fatalf("side: %v", side)
			}
			tab.state.GoToHunk(0)
			tt.Key(0, ui.KeyDown)
			tt.Key(0, ui.KeyDown)
			d.filesChanged.Notify()
			tt.Frame()
			// 3. 在两个方向各操作两次，检查真实光标行。
			for _, step := range []struct {
				key  string
				mods ui.Modifiers
				line int
			}{{"files.previousChange", ui.Shift, 0}, {"files.nextChange", 0, 21}, {"files.nextChange", 0, 21}, {"files.previousChange", ui.Shift, 0}, {"files.previousChange", ui.Shift, 0}} {
				if tc.keyboard {
					if tc.side == editor.DiffOld {
						tt.Key(step.mods|ui.Cmd, ui.KeyF8)
					} else {
						tt.Key(step.mods, ui.KeyF7)
					}
				} else if err := tt.Click(d.t(step.key)); err != nil {
					t.Fatal(err)
				}
				if got := tab.state.CursorPos().Line; got != step.line {
					t.Fatalf("%s: line %d want %d", step.key, got, step.line)
				}
			}
		})
	}
}

// TestTabShortcuts 检查组内按序、按数字选中标签及分屏。
func TestTabShortcuts(t *testing.T) {
	ui.TakeTurn(t)
	digits, prev, next := ui.Alt, ui.KeyPageUp, ui.KeyPageDown
	adjacent := ui.Ctrl
	if ui.Cmd == ui.Super {
		digits, adjacent, prev, next = ui.Ctrl, ui.Cmd|ui.Shift, ui.KeyBracketLeft, ui.KeyBracketRight
	}
	for _, tc := range []struct {
		name string
		mods ui.Modifiers
		key  ui.Key
		want int
	}{
		{"previous", adjacent, prev, 2}, {"next", adjacent, next, 1}, {"last", digits, ui.Key0, 2}, {"second", digits, ui.Key2, 1}, {"missing", digits, ui.Key9, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			openIdleConversation(d, "")
			w := d.workspace
			pane := w.selectedPane
			for _, name := range []string{"a", "b"} {
				d.openWorkspaceFile(w, pane, defs.FileLocation{Path: name}, nil)
			}
			w.selectTab(pane, 0)
			tt := ui.NewTester(d.view, 1100, 680)
			w.getRootSessionTab().composer.composerHandle.Focus()
			tt.Key(tc.mods, tc.key)
			if pane.selectedTabIndex != tc.want {
				t.Fatalf("selected=%d want=%d", pane.selectedTabIndex, tc.want)
			}
		})
	}
}

// TestSplitShortcut 检查单标签分屏的视图、草稿和关闭确认。
func TestSplitShortcut(t *testing.T) {
	ui.TakeTurn(t)
	for _, kind := range []string{"session", "file", "diff", "terminal"} {
		t.Run(kind, func(t *testing.T) {
			// 1. 先把选中项移入右组，再试一次单标签分屏。
			d := testDesktop()
			openIdleConversation(d, "")
			d.executors = []conversation.ExecutorDetails{{ID: "local", Capabilities: []defs.ExecutorCapability{defs.ExecutorCapabilityTerminal}}}
			w := d.workspace
			pane := w.selectedPane
			t.Cleanup(d.closeTerminalStates)
			loc := defs.FileLocation{ConversationID: w.record.ID, SessionID: "root", Path: "file.go"}
			switch kind {
			case "file":
				f := d.openWorkspaceFile(w, pane, loc, nil).(*fileTab)
				f.loaded = true
				f.acceptDisk(runtime.ReadFileResult{Content: "base", Revision: "1"})
				f.buffer.Set("draft")
			case "diff":
				pane.tabs = append(pane.tabs, &diffTab{workspace: w, location: loc, loaded: true, state: &editor.DiffState{Old: newFileBuffer(loc.Path, "a"), New: newFileBuffer(loc.Path, "b")}})
				w.selectTab(pane, 1)
			case "terminal":
				addTerminalTab(d, "shell", terminalExited)
			}
			tt := ui.NewTester(d.view, 1280, 680)
			tt.Key(ui.Cmd, ui.KeyBackslash)
			tt.Frame()
			if kind == "session" {
				if d.getSelectedTerminal() == nil || w.layout.direction != kit.SplitRow {
					t.Fatal("单会话应向右新建终端")
				}
				return
			}
			if w.layout.direction != kit.SplitRow || w.selectedPane != w.layout.second {
				t.Fatal("选中项未向右移动")
			}
			right := w.selectedPane
			original := right.getSelectedTab()
			tt.Key(ui.Cmd, ui.KeyBackslash)
			tt.Frame()
			if kind == "terminal" {
				if right == w.selectedPane || d.getSelectedTerminal() == nil || d.getSelectedTerminal() == original {
					t.Fatal("单终端应向右新建另一个终端")
				}
				return
			}
			// 2. 两个视图独立，关闭最后一份草稿才要求确认。
			view := w.selectedPane.getSelectedTab()
			if view == original || right == w.selectedPane {
				t.Fatal("没有复制视图")
			}
			if kind == "file" {
				f := view.(*fileTab)
				f.state.Buffer.Set("new draft")
				if fileText(original.(*fileTab).state.Buffer) != "new draft" {
					t.Fatal("草稿未共享")
				}
				tt.Key(ui.Cmd, ui.KeyW)
				tt.Frame()
				if d.confirmOpen || len(slices.Collect(w.layout.leaves)) != 2 {
					t.Fatal("关闭副本不应丢弃草稿或询问")
				}
				w.selectTab(right, 0)
				tt.Frame()
				tt.Key(ui.Cmd, ui.KeyW)
				if !d.confirmOpen {
					t.Fatal("关闭最后一个视图应确认")
				}
			}
		})
	}
}

// TestPaneKeyboardFocus 检查从会话和终端切到另一组后，由目标编辑器接收输入和关闭命令。
func TestPaneKeyboardFocus(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct{ source, target string }{{"composer", "file"}, {"composer", "diff"}, {"terminal", "file"}, {"terminal", "diff"}} {
		t.Run(tc.source+"/"+tc.target, func(t *testing.T) {
			// 1. 左组显示输入框或终端，右组显示文件或只读比较。
			d := testDesktop()
			openIdleConversation(d, "")
			w := d.workspace
			left := w.selectedPane
			t.Cleanup(d.closeTerminalStates)
			if tc.source == "terminal" {
				addTerminalTab(d, "shell", terminalExited)
			}
			source := left.getSelectedTab()
			loc := defs.FileLocation{ConversationID: w.record.ID, SessionID: "root", Path: "file.go"}
			var target desktopTab
			if tc.target == "file" {
				f := d.openWorkspaceFile(w, left, loc, nil).(*fileTab)
				f.loaded = true
				f.acceptDisk(runtime.ReadFileResult{Revision: "base", Content: "abc"})
				target = f
			} else {
				target = &diffTab{workspace: w, location: loc, loaded: true, state: &editor.DiffState{Old: newFileBuffer(loc.Path, "abc"), New: newFileBuffer(loc.Path, "def")}}
				left.tabs = append(left.tabs, target)
			}
			w.splitTab(target, left, left, kit.SplitRow)
			right := w.selectedPane
			tt := ui.NewTester(d.view, 1280, 720)
			tt.Frame()
			w.activateTab(left, len(left.tabs)-1)
			tt.Frame()
			tt.Frame()
			if w.selectedPane != left || left.getSelectedTab() != source {
				t.Fatal("原组未选中")
			}
			// 2. macOS 用组号快捷键，其他平台直接执行相同的分屏选择动作。
			if ui.Cmd == ui.Super {
				tt.Key(ui.Cmd, ui.Key2)
			} else {
				w.activateTab(right, 0)
			}
			tt.Frame()
			tt.Frame()
			switch tab := target.(type) {
			case *fileTab:
				tt.Type("x")
				if fileText(tab.buffer) != "xabc" {
					t.Fatalf("文件未收到输入：%q", fileText(tab.buffer))
				}
				tt.Key(ui.Cmd, ui.KeyZ)
			case *diffTab:
				tt.Key(0, ui.KeyRight)
				if tab.state.Cursor() != 1 {
					t.Fatalf("比较视图未移动光标：%d", tab.state.Cursor())
				}
			}
			// 3. 关闭目标组最后一个标签，左侧原标签仍在。
			tt.Key(ui.Cmd, ui.KeyW)
			tt.Frame()
			if w.layout != left || left.getSelectedTab() != source || d.confirmOpen {
				t.Fatalf("关闭目标错误：layout=%p left=%p confirm=%t", w.layout, left, d.confirmOpen)
			}
		})
	}
}

// TestFloatingTitleFont 检查主会话标签字体和截断提示随标题字体设置切换。
func TestFloatingTitleFont(t *testing.T) {
	ui.TakeTurn(t)
	if err := kit.RegisterFonts(); err != nil {
		t.Fatal(err)
	}
	for _, font := range []string{kit.FontSans, kit.FontMono} {
		t.Run(font, func(t *testing.T) {
			// 1. 同一个标题在比例字体下完整可见，在等宽字体下需要截断。
			d := testDesktop()
			openIdleConversation(d, "")
			d.preferences.TitleFont = font
			title := strings.Repeat("i", 28)
			d.workspace.record.Title = title
			theme, _ := kit.BuildTheme("floating", "neutral", false)
			tester := ui.NewTester(func() { kit.ApplyTheme(theme); d.conversationView() }, 720, 320)
			tester.Frame()
			bounds, ok := tester.Find(title)
			if !ok {
				t.Fatal(tester.Texts())
			}
			assertSidebarTextRendering(t, tester.Image(), 10, 20, 36, title, font, theme.Colors.Text, theme.Typography.BodySize, 20, 400)
			// 2. 只有实际截断时，停留后才会额外显示完整标题。
			count := func() int {
				n := 0
				for _, text := range tester.Texts() {
					if text == title {
						n++
					}
				}
				return n
			}
			before := count()
			tester.MoveTo(ui.Point{X: bounds.X + 40, Y: bounds.Y + 12})
			tester.Advance(700 * time.Millisecond)
			if (count() > before) != (font == kit.FontMono) {
				t.Fatalf("标题字体 %s 对应的提示有误：%v", font, tester.Texts())
			}
		})
	}
}

func TestTouchClosePaneTab(t *testing.T) {
	ui.TakeTurn(t)
	for _, dirty := range []bool{true, false} {
		d := testDesktop()
		d.mobilePlatform = new(true)
		openIdleConversation(d, "")
		w := d.workspace
		pane := w.selectedPane
		root := pane.getSelectedTab()
		file := &fileTab{workspace: w, location: defs.FileLocation{ExecutorID: "dev", Path: "/project/main.go"}, fileDocument: &fileDocument{buffer: newFileBuffer("main.go", ""), loaded: true}}
		if dirty {
			file.buffer = newFileBuffer("main.go", "package main")
			file.dirty = true
		}
		pane.tabs = append(pane.tabs, file)
		tt := ui.NewTester(d.view, 390, 844)
		defer tt.Close()
		if err := tt.Click(d.t("mobile.tabs")); err != nil {
			t.Fatal(err)
		}
		tt.Advance(time.Second)
		if !tt.HasText("main.go") || !tt.HasText("@dev") || tt.HasText(d.t("files.unsaved")) != dirty {
			t.Fatal(tt.Texts())
		}
		if err := tt.Click(d.t("close")); err != nil {
			t.Fatal(err, tt.Texts())
		}
		tt.Advance(time.Second)
		if dirty {
			if !d.confirmOpen {
				t.Fatal("未确认关闭未保存文件")
			}
			if err := tt.Click("Cancel"); err != nil {
				t.Fatal(err, tt.Texts())
			}
			tt.Advance(time.Second)
		}
		if d.confirmOpen || !tt.HasExactText(d.t("new.conversation")) || tt.HasText("main.go") != dirty {
			t.Fatal("关闭文件或取消确认后应保留标签列表", tt.Texts())
		}
		if pane.getSelectedTab() != root || dirty != (len(pane.tabs) == 2) {
			t.Fatal("关闭操作错误激活了标签或丢失了修改", tt.Texts())
		}
	}
}

// TestTouchTabSheetCloseFrames 逐帧检查触控标签列表删除文件后保留的标签和新建入口。
func TestTouchTabSheetCloseFrames(t *testing.T) {
	ui.TakeTurn(t)
	files := []string{"first.go", "middle.go", "last.go"}
	for index, name := range files {
		t.Run(name, func(t *testing.T) {
			// 1. 打开三个文件，中间文件为当前页。
			d := testDesktop()
			d.mobilePlatform = new(true)
			openIdleConversation(d, "")
			pane := d.workspace.selectedPane
			for _, file := range files {
				pane.tabs = append(pane.tabs, &fileTab{workspace: d.workspace, location: defs.FileLocation{Path: file}, fileDocument: &fileDocument{buffer: newFileBuffer(file, ""), loaded: true}})
			}
			pane.selectedTabIndex = 2
			tt := ui.NewTester(d.view, 390, 844)
			defer tt.Close()
			tt.SetInsets(40, 0, 24, 0)
			if err := tt.Click(d.t("mobile.tabs")); err != nil {
				t.Fatal(err)
			}
			tt.Advance(time.Second)

			// 2. 关闭指定行，未变化的标签保留节点，抽屉在离场过程中收拢。
			closeButton, _ := tt.Find(d.t("close"))
			row, _ := tt.Find(name)
			point := ui.Point{X: closeButton.Center().X, Y: row.Center().Y}
			watch := files[0]
			if index == 0 {
				watch = files[2]
			}
			rowID := func() uint64 {
				for _, node := range tt.AccessAll() {
					if node.Name == watch && node.Role == ui.RoleButton {
						return node.ID
					}
				}
				return 0
			}
			before := rowID()
			tt.FingerDown(point)
			tt.FingerUp(point)
			for _, elapsed := range []time.Duration{0, 48 * time.Millisecond, 200 * time.Millisecond} {
				tt.Advance(elapsed)
				if after := rowID(); before == 0 || before != after {
					t.Fatalf("关闭 %s 重建了不受影响的标签 %s：%d → %d", name, watch, before, after)
				}
			}
			if tt.HasExactText(name) || len(pane.tabs) != len(files) {
				t.Fatalf("关闭的行未消失：%v", tt.Texts())
			}
		})
	}
}

// TestPaneBrowserUsesSelectedExecutor 验证菜单按工作位置排序，并打开用户选定的浏览器。
func TestPaneBrowserUsesSelectedExecutor(t *testing.T) {
	for _, executor := range []string{"remote", "workspace"} {
		t.Run(executor, func(t *testing.T) {
			d := testDesktop()
			openIdleConversation(d, "")
			pane := d.workspace.selectedPane
			caps := []defs.ExecutorCapability{defs.ExecutorCapabilityBrowser, defs.ExecutorCapabilityTerminal}
			d.executors = []conversation.ExecutorDetails{{ID: "local", Capabilities: caps}, {ID: executor, Capabilities: caps}, {ID: "unavailable", Capabilities: caps}}
			d.workspace.record.ExecutorSettings.DefaultExecutorID = executor
			d.workspace.record.ExecutorSettings.ExecutorIDs = []string{"local", executor}
			actions := d.getPaneActions(d.workspace, d.getPaneActionKey(d.workspace, pane))
			for _, action := range actions {
				if len(action.Children) != 2 || action.Children[0].Title != executor || action.Children[1].Title != "local" {
					t.Fatalf("%s 的机器列表顺序不正确：%+v", action.Title, action.Children)
				}
			}
			actions[1].Children[1].OnSelect()
			browser, ok := pane.getSelectedTab().(*browserTab)
			if !ok || browser.executorID != "local" {
				t.Fatalf("浏览器未使用选中的执行器 local：%+v", browser)
			}
		})
	}
}

// TestPaneActionCapabilities 检查不同窗口都只显示对话可用执行器支持的入口。
func TestPaneActionCapabilities(t *testing.T) {
	for _, tc := range []struct {
		name      string
		available []string
		caps      []defs.ExecutorCapability
		want      []string
	}{
		{"file-command", nil, []defs.ExecutorCapability{defs.ExecutorCapabilityFile, defs.ExecutorCapabilityCommand}, nil},
		{"browser only", nil, []defs.ExecutorCapability{defs.ExecutorCapabilityBrowser}, []string{"browser.new"}},
		{"browser forbidden", []string{"local"}, []defs.ExecutorCapability{defs.ExecutorCapabilityBrowser}, nil},
		{"terminal only", nil, []defs.ExecutorCapability{defs.ExecutorCapabilityTerminal}, []string{"terminal"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, mobile := range []bool{false, true} {
				d := testDesktop()
				d.mobilePlatform = &mobile
				openIdleConversation(d, "")
				d.workspace.record.ExecutorSettings.ExecutorIDs = tc.available
				d.executors = []conversation.ExecutorDetails{{ID: "local", Capabilities: []defs.ExecutorCapability{defs.ExecutorCapabilityFile}}, {ID: "other", Capabilities: tc.caps}}
				pane := d.workspace.selectedPane
				key := d.getPaneActionKey(d.workspace, pane)
				var got []string
				for _, action := range d.getPaneActions(d.workspace, key) {
					got = append(got, action.Title)
				}
				var want []string
				for _, title := range tc.want {
					want = append(want, d.t(title))
				}
				if !slices.Equal(got, want) {
					t.Fatalf("mobile=%v, actions = %v, want %v", mobile, got, want)
				}
				if slices.Contains(tc.want, "browser.new") {
					d.getPaneActions(d.workspace, key)[0].OnSelect()
					if tab, ok := pane.getSelectedTab().(*browserTab); !ok || tab.executorID != "other" {
						t.Fatal("browser did not open on other")
					}
				}
			}
		})
	}
}

// TestPaneActionsOnExecutorListError 检查首次读取失败后可以点击入口查看错误，且不会误开标签。
func TestPaneActionsOnExecutorListError(t *testing.T) {
	for _, name := range []string{"terminal", "browser.new"} {
		t.Run(name, func(t *testing.T) {
			d := testDesktop()
			openIdleConversation(d, "")
			w := d.workspace
			w.server.executorsError = errors.New("executor list unavailable")
			pane := w.selectedPane
			for _, action := range d.getPaneActions(w, d.getPaneActionKey(w, pane)) {
				if action.Title != d.t(name) {
					continue
				}
				if action.Disabled {
					t.Fatal("读取失败后的入口不可点击")
				}
				action.OnSelect()
				if len(d.pendingToasts) != 1 || len(pane.tabs) != 1 {
					t.Fatal("应提示错误，不应新建标签")
				}
				return
			}
			t.Fatal("读取失败后入口消失")
		})
	}
}

// TestTabletBrowserPaneFocus 仅切换焦点时，两个浏览器各自保留一个可用的地址栏。
func TestTabletBrowserPaneFocus(t *testing.T) {
	ui.TakeTurn(t)
	d := testDesktop()
	d.mobilePlatform = new(true)
	d.preferences.Workspace.Right.Open = false
	d.preferences.Workspace.SidebarOpen = false
	openIdleConversation(d, "")
	w := d.workspace
	left := w.selectedPane
	w.openBrowser(left, "local", "first")
	first := left.getSelectedTab().(*browserTab)
	w.openBrowser(left, "local", "second")
	second := left.getSelectedTab().(*browserTab)
	w.splitTab(second, left, left, kit.SplitRow)
	right := w.layout.second
	w.selectTab(left, slices.Index(left.tabs, desktopTab(first)))
	first.address.Set("https://left.example.org")
	second.address.Set("https://right.example.org")
	tt := ui.NewTester(d.view, 1194, 834)
	defer tt.Close()
	for _, pane := range []*desktopPane{left, right, left} {
		w.selectTab(pane, pane.selectedTabIndex)
		tt.Advance(time.Second)
		tt.Frame()
		back, ok := tt.Find(d.t("browser.back"))
		if !ok || (back.X >= 1194/2) != (pane == left) {
			t.Fatalf("未聚焦浏览器应保留独立工具栏：左栏聚焦=%v，后退按钮=%v", pane == left, back)
		}
		if err := tt.Click(d.t("browser.address")); err != nil {
			t.Fatal(err)
		}
		if first.addressFocused != (pane == left) || second.addressFocused != (pane == right) {
			t.Fatal("导航栏未跟随焦点")
		}
	}
}

// TestPaneFloatingHeader 只有触屏根对话的正文延伸到顶栏下方，分栏终端仍在工具栏内。
func TestPaneFloatingHeader(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name          string
		width, height float32
	}{{"phone", 390, 844}, {"tablet", 1024, 768}, {"desktop", 860, 540}} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(tc.name != "desktop")
			d.preferences.Theme = "dark"
			d.preferences.Style = "floating"
			d.preferences.Workspace.Right.Open = false
			d.preferences.Workspace.SidebarOpen = false
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			m := fingerMessage(1)
			m.Item.ModelCallID = "model"
			m.Item.Message.Content[0].Text.Text = strings.Repeat("████████████████████████████\n\n", 70)
			tab.items = []viewItem{{Item: m.Item, Ordinal: 1}}
			var term *terminalTab
			if tc.name == "tablet" {
				pane := d.workspace.selectedPane
				term = newTerminalTab(d.workspace, "local", "/work/docs")
				defer term.state.Close()
				term.phase = terminalRunning
				term.isReplaying = true
				pane.tabs = append(pane.tabs, term)
				d.workspace.splitTab(term, pane, pane, kit.SplitRow)
				d.workspace.selectTab(pane, 0)
			}
			tt := ui.NewTester(d.view, tc.width, tc.height)
			defer tt.Close()
			if d.isTouchPlatform() {
				tt.SetInsets(40, 0, 24, 0)
			}
			tt.Advance(time.Second)
			tab.messageList.ScrollTo(0, s.Start)
			tt.Frame()
			if term != nil {
				before := tt.Image()
				term.state.Write([]byte(strings.Repeat("\x1b[42m                                        \x1b[0m\r\n", 40)))
				tt.Advance(time.Second)
				after := tt.Image()
				changed := false
				for y := 40; y < 300; y++ {
					for x := 530; x < 1000; x++ {
						if before.RGBAAt(x, y) != after.RGBAAt(x, y) {
							if y < 96 {
								t.Fatalf("终端越过顶栏：%d,%d", x, y)
							}
							changed = true
						}
					}
				}
				if !changed {
					t.Fatal("未绘制终端内容")
				}
				return
			}
			if tc.name == "desktop" {
				r := tab.messageViewport
				img := tt.Image()
				x, y := int(r.X), int(tc.height)-9
				if img.RGBAAt(x, y) == img.RGBAAt(x+24, y-4) {
					t.Fatal("浮卡外角未裁剪", r, img.RGBAAt(x, y))
				}
				return
			}
			// 避开标题与按钮，比较同一片顶栏在正文滚过前后的像素。
			before := tt.Image()
			p := ui.Point{X: 168, Y: 540}
			tt.FingerDown(p)
			var ink [16]uint8
			for range 24 {
				p.Y -= 3
				tt.FingerMove(p)
				tt.Advance(20 * time.Millisecond)
				img := tt.Image()
				for y := 40; y < 96; y++ {
					for x := 220; x < 282; x++ {
						if y < 80 {
							if img.RGBAAt(x, y) != before.RGBAAt(x, y) {
								t.Fatalf("正文透过顶栏不透明区：%d,%d", x, y)
							}
							continue
						}
						ink[y-80] = max(ink[y-80], img.RGBAAt(x, y).R)
					}
				}
			}
			tt.FingerUp(p)
			if !slices.IsSorted(ink[:]) || ink[0] >= ink[7] || ink[7] >= ink[15] {
				t.Fatalf("顶栏底部 16pt 正文没有逐渐变亮：%v", ink)
			}
		})
	}
}

// TestPaneTouchTabFocus 验证触控切回主标签或重选主标签后，草稿刷新不会弹出键盘。
func TestPaneTouchTabFocus(t *testing.T) {
	ui.TakeTurn(t)
	for _, fromChild := range []bool{false, true} {
		t.Run(fmt.Sprint(fromChild), func(t *testing.T) {
			// 1. 从已选主标签或子会话进入标签列表。
			d := testDesktop()
			d.mobilePlatform = new(true)
			openIdleConversation(d, "")
			w := d.workspace
			w.record.Title = "主对话"
			root := w.getRootSessionTab()
			if fromChild {
				tab := newSessionTab(w, "child", 1)
				tab.readingReady = true
				w.selectedPane.tabs = append(w.selectedPane.tabs, tab)
				w.selectTab(w.selectedPane, 1)
			}
			tt := ui.NewTester(d.view, 390, 844)
			defer tt.Close()
			tt.SetInsets(40, 0, 24, 0)
			tapTouchControl(t, tt, d.t("mobile.tabs"))
			tapTouchControl(t, tt, w.record.Title)
			// 2. 主标签可见，之后的草稿变化也只同步文字。
			if w.selectedPane.getSelectedTab() != root || tt.HasText(d.t("new.conversation")) {
				t.Fatal("未选中主标签", tt.Texts())
			}
			if active, _ := tt.TextInputActive(); active {
				t.Fatal("切换标签后进入编辑")
			}
			root.composer.draft.setText("更新草稿")
			root.composer.draft.draftChanged.Notify()
			tt.Frame()
			if field, ok := tt.AccessNamed(d.t("message")); !ok || field.Focused || field.Value != "更新草稿" {
				t.Fatal("草稿刷新后焦点或内容错误", field)
			}
		})
	}
}

// TestPaneMachineSuffix 检查两个面板的执行器后缀随工作位置变更。
func TestPaneMachineSuffix(t *testing.T) {
	for _, tc := range []struct {
		work, browserSuffix, desktopSuffix string
	}{
		{"local", "", "@remote"},
		{"remote", "@local", ""},
		{"other", "@local", "@remote"},
	} {
		t.Run(tc.work, func(t *testing.T) {
			// 1. 同一对话在两台机器打开浏览器和桌面。
			d := testDesktop()
			openIdleConversation(d, "")
			w, pane := d.workspace, d.workspace.selectedPane
			w.openBrowser(pane, "local", "shared")
			w.openRemoteDesktop(pane, "remote")
			// 2. 更改工作位置后重新读标签标题，不改标签的执行器。
			w.record.ExecutorSettings.DefaultExecutorID = tc.work
			options := d.getPaneTabs(w, pane, false)
			if options[1].TitleSuffix != tc.browserSuffix || options[2].TitleSuffix != tc.desktopSuffix || options[2].Title != d.t("desktop.title") {
				t.Fatalf("浏览器后缀 = %q；桌面 = %q%q", options[1].TitleSuffix, options[2].Title, options[2].TitleSuffix)
			}
		})
	}
}
