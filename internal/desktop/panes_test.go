package desktop

import (
	"context"
	"fmt"
	"image/color"
	"slices"
	"strings"
	"testing"

	"github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/storage"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// tabSubscriptionClient 记录桌面实际归还的会话订阅。
type tabSubscriptionClient struct {
	historyPageClient
	closed []defs.SessionID
}

// TestPaneSplitMenu 验证标签组菜单把本组所选页放到右侧或下方。
func TestPaneSplitMenu(t *testing.T) {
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
				d.workspace.record.ExecutorSettings = defs.ExecutorSettings{DefaultExecutorID: "remote", WorkspaceDirectories: map[string]string{"remote": "/work/docs"}}
				label = "docs"
			} else {
				d.openSessionTab(d.workspace, d.workspace.layout, "review")
			}
			tester := ui.NewTester(func(c *ui.Context) {
				kit.ApplyTheme(c, kit.OneLight())
				d.conversationView(c)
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
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				d.conversationView(c)
			}, width, height)
			title := func(id string) string {
				if id == "root" {
					return d.t("root.session")
				}
				return id
			}
			// 2. 跨组时先滚到历史中间，拖放后仍应显示同一条历史。
			const anchor = "history row 25"
			if tc.name == "move across groups" {
				source.messageList.ScrollTo(25, ui.Start)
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
			tester.Press(from.X+from.W/2, from.Y+from.H/2)
			tester.Move(x, y)
			tester.Release(x, y)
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
				tester.ClickAt(width/2+40, from.Y+from.H/2)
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
	for _, scale := range []int{1, 2} {
		for index, name := range []string{"root", "child", "terminal"} {
			t.Run(fmt.Sprintf("%s/%dx", name, scale), func(t *testing.T) {
				// 1. 在真实侧栏旁显示标签组；自定义栏高也必须对齐。
				d := testDesktop()
				openIdleConversation(d, "")
				pane := d.workspace.layout
				d.openSessionTab(d.workspace, pane, "review")
				term := newTerminalTab(d.workspace, "local", "/work/docs")
				defer term.state.Close()
				pane.tabs = append(pane.tabs, term)
				d.workspace.selectTab(pane, index)
				theme := kit.OneLight()
				theme.Metrics.TabBarHeight = 40
				ws := kit.WorkspaceState{SidebarOpen: true, SidebarWidth: 260}
				tt := ui.NewTester(func(c *ui.Context) {
					kit.ApplyTheme(c, theme)
					kit.Workspace(c, &ws, kit.WorkspaceOpt{Sidebar: func() { d.sidebarView(c) }, Center: func() { d.conversationView(c) }})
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
				}{{height - scale, true, index != 0}, {height + int(theme.Metrics.PaneToolbarHeight)*scale, false, true}} {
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
	for _, page := range []string{"draft", "loading", "open-error", "disconnected", "general", "hooks"} {
		t.Run(page, func(t *testing.T) {
			// 1. 使用与工具栏不同的顶栏高度，在实际工作台布局中切换页面。
			d := testDesktop()
			theme := kit.OneLight()
			theme.Metrics.TabBarHeight = 40
			theme.Colors.TabBar = ui.Hex("#e0dfdd")
			switch page {
			case "loading", "open-error":
				d.beginConversationReading(d.serverConnection, "pending", "root", defs.Conversation{ID: "pending", Title: "所选对话", RootSessionID: "root"})
				if page == "open-error" {
					d.handleReadingFailed(d.getSelectedReadingTarget(), fmt.Errorf("open failed"))
				}
			case "disconnected":
				d.clientStopped = true
			case "general", "hooks":
				d.page = page
			}
			ws := kit.WorkspaceState{SidebarOpen: true, SidebarWidth: 260}
			tt := ui.NewTester(func(c *ui.Context) {
				kit.ApplyTheme(c, theme)
				kit.Workspace(c, &ws, kit.WorkspaceOpt{Sidebar: func() { d.sidebarView(c) }, Center: func() {
					if d.page != "" {
						d.settingsView(c)
					} else {
						d.conversationView(c)
					}
				}})
			}, 1080, 480)
			tt.SetScale(2)
			tt.Frame()
			tt.Frame()
			img := tt.Image()
			bar := theme.Colors.TabBar
			if img.RGBAAt(900, 4) != (color.RGBA{R: bar.R, G: bar.G, B: bar.B, A: bar.A}) {
				t.Error("页头没有使用标签栏底色")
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

// TestConversationPaneHeader 验证三种布局的实际标题位置，以及浮岛在新增标签后恢复标签条。
func TestConversationPaneHeader(t *testing.T) {
	for _, style := range []string{"floating", "workbench", "sharp"} {
		t.Run(style, func(t *testing.T) {
			// 1. 打开主会话，检查标题和操作落在同一行还是分行。
			d := testDesktop()
			openIdleConversation(d, "")
			d.workspace.record.Title = "Review desktop layout"
			theme, _ := kit.BuildTheme(style, "one", false)
			tester := ui.NewTester(func(c *ui.Context) {
				kit.ApplyTheme(c, theme)
				d.conversationView(c)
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
			frame := tester.Image()
			panel := theme.Colors.Panel
			for y := 0; y < int(theme.Metrics.TabBarHeight+theme.Metrics.PaneToolbarHeight); y++ {
				if got := frame.RGBAAt(420, y); got != (color.RGBA{R: panel.R, G: panel.G, B: panel.B, A: panel.A}) {
					t.Fatalf("单行标题应与画布同色且无横线：y=%d 像素=%v", y, got)
				}
			}

			// 2. 从新增菜单打开终端，点回主会话，确认现在有可切换的下划线标签。
			for _, label := range []string{d.t("pane.new"), d.t("terminal.new"), d.t("root.session")} {
				if err := tester.Click(label); err != nil {
					t.Fatal(err)
				}
			}
			for term := range d.workspace.terminalTabs {
				defer term.state.Close()
			}
			tester.Frame()
			rootTab := find(d.t("root.session"))
			if midY(find(d.workspace.record.Title)) <= midY(rootTab) {
				t.Fatal("新增标签后标题仍占用标签行")
			}
			frame = tester.Image()
			accent := theme.Colors.Accent
			underlined := false
			for y := int(rootTab.Y + rootTab.H/2); y < int(rootTab.Y+rootTab.H); y++ {
				if frame.RGBAAt(int(rootTab.X+rootTab.W/2), y) == (color.RGBA{R: accent.R, G: accent.G, B: accent.B, A: accent.A}) {
					underlined = true
					break
				}
			}
			if !underlined {
				t.Fatal("选中会话没有下划线")
			}
		})
	}
}

// TestFloatingSessionPaneActions 验证浮岛会话分屏后仍可拖回、导航祖先和关闭子会话。
func TestFloatingSessionPaneActions(t *testing.T) {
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
			tester := ui.NewTester(func(c *ui.Context) {
				kit.ApplyTheme(c, theme)
				d.conversationView(c)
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
			menu, menuOK := tester.Find(d.t("session.actions"))
			if !ancestorOK || !childOK || !menuOK || ancestor.X <= 550 || ancestor.X >= child.X || child.X >= menu.X || menu.Y+menu.H/2 != child.Y+child.H/2 {
				t.Fatalf("分屏后没有在同一行显示面包屑和会话操作：%v %v %v", ancestor, child, menu)
			}
			// 2. 用指针操作标题或菜单，检查实际受影响的标签组。
			switch action {
			case "drag back":
				root, _ := tester.Find(d.workspace.record.Title)
				tester.Press(child.X+child.W/2, child.Y+child.H/2)
				tester.Move(root.X+root.W/2, root.Y+root.H/2)
				tester.Release(root.X+root.W/2, root.Y+root.H/2)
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
				click(d.t("session.actions"))
				click(d.t("close"))
				tester.Frame()
				if d.workspace.layout != originalPane || tester.HasText("Verify") {
					t.Fatal("关闭会话没有收起右侧分组")
				}
			}
		})
	}
}
