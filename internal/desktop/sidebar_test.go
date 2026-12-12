package desktop

import (
	"context"
	"image/color"
	"math"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/dao"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// TestSidebarStatusDotCorners 检查侧栏圆点不随预设变成直角。
func TestSidebarStatusDotCorners(t *testing.T) {
	for _, style := range []string{"workbench", "sharp", "floating"} {
		t.Run(style, func(t *testing.T) {
			theme, _ := kit.BuildTheme(style, "one", false)
			tester := ui.NewTester(func(c *ui.Context) {
				kit.ApplyTheme(c, theme)
				ui.Column(c).Fill().Padding(16).Background(theme.Colors.Panel).Children(func() { sidebarStatusDot(c, theme.Colors.Success, "Available") })
			}, 80, 80)
			dot, found := tester.Find("Available")
			if !found || dot.W != 6 || dot.H != 6 {
				t.Fatalf("missing 6pt status dot: %v", dot)
			}
			assertSurfaceCorner(t, tester, dot, true)
		})
	}
}

// TestSidebarChromeFooter 验证服务器菜单、设置入口及窄窗设置导航可点击。
func TestSidebarChromeFooter(t *testing.T) {
	for _, preset := range []string{"crimson", "neutral", "catppuccin"} {
		for _, width := range []int{680, 1100} {
			t.Run(preset+"/"+strconv.Itoa(width), func(t *testing.T) {
				d := testDesktop()
				d.preferences.Style, d.preferences.Palette = "floating", preset
				const height = 640
				tester := ui.NewTester(d.view, width, height)
				serverLabel := d.t("server.switch.menu") + "  " + d.getServerProfileName(d.serverConnection) + "  " + d.t("connected")
				if width < 900 {
					if _, visible := tester.Find(serverLabel); visible {
						t.Fatal("server trigger visible before opening the sidebar drawer")
					}
					if err := tester.Click(d.t("toggle.sidebar")); err != nil {
						t.Fatal(err)
					}
				}
				server, foundServer := tester.Find(serverLabel)
				settings, foundSettings := tester.Find(d.t("settings"))
				if !foundServer || !foundSettings || server.Y < height-40 || settings.Y < height-40 || server.X+server.W > settings.X || settings.X > 240 {
					t.Fatalf("sidebar footer controls: server=%+v settings=%+v", server, settings)
				}
				if width >= 900 {
					heading, foundHeading := tester.Find(d.t("conversations"))
					if !foundHeading {
						t.Fatal("missing sidebar heading")
					}
					theme, _ := kit.BuildTheme("floating", preset, false)
					bg := theme.Colors.Background
					want := color.RGBA{R: bg.R, G: bg.G, B: bg.B, A: bg.A}
					frame := tester.Image()
					for _, y := range []int{int(heading.Y + heading.H/2), height / 2, int(server.Y + server.H/2)} {
						if got := frame.RGBAAt(16, y); got != want {
							t.Errorf("sidebar at y=%d is not on the window background: got %v, want %v", y, got, want)
						}
					}
				}
				if err := tester.Click(serverLabel); err != nil || !tester.HasText(d.t("server.manage.ellipsis")) {
					t.Fatalf("server menu did not open: %v", err)
				}
				tester.Key(0, ui.KeyEscape)
				if err := tester.Click(d.t("settings")); err != nil || d.page != "general" {
					t.Fatalf("settings page did not open: %v", err)
				}
				if err := tester.Click(d.t("settings.back")); err != nil || d.page != "" {
					t.Fatalf("settings back did not return: %v", err)
				}
				if _, visible := tester.Find(serverLabel); visible != (width >= 900) {
					t.Fatalf("server trigger visible=%v after returning from settings", visible)
				}
			})
		}
	}
}

// newSidebarTestDesktop 准备可键盘选择的搜索结果。
func newSidebarTestDesktop(search string) (*Desktop, *ui.Tester) {
	d := testDesktop()
	d.conversationSearch = search
	if search != "" {
		d.openSidebarSearch()
		d.searchPage = &sidebarConversationPage{loaded: true}
		for _, id := range []defs.ConversationID{"c1", "c2", "c3"} {
			d.searchPage.entries = append(d.searchPage.entries, dao.ConversationListEntry{Conversation: defs.Conversation{ID: id, RootSessionID: defs.SessionID("root-" + id), Title: "对话 " + string(id), UpdatedAt: 100 - int64(id[1])}})
		}
	}
	tester := ui.NewTester(d.view, 1280, 820)
	tester.SetLocale("zh-Hans")
	return d, tester
}

// TestSidebarSearchKeyboard 检查搜索框：Up、Down 移动高亮，Enter 打开高亮的对话，Esc 关闭并保留搜索词。
func TestSidebarSearchKeyboard(t *testing.T) {
	for _, tt := range []struct {
		name          string
		search        string
		keys          []ui.Key
		wantHighlight defs.ConversationID
		wantOpened    defs.ConversationID
		wantSearch    string
	}{
		{"down highlights the first", "对话", []ui.Key{ui.KeyDown}, "c1", "", "对话"},
		{"down twice highlights the second", "对话", []ui.Key{ui.KeyDown, ui.KeyDown}, "c2", "", "对话"},
		{"down stops at the last", "对话", []ui.Key{ui.KeyDown, ui.KeyDown, ui.KeyDown, ui.KeyDown}, "c3", "", "对话"},
		{"up from nothing goes to the last", "对话", []ui.Key{ui.KeyUp}, "c3", "", "对话"},
		{"enter opens the highlighted", "对话", []ui.Key{ui.KeyDown, ui.KeyDown, ui.KeyEnter}, "", "c2", "对话"},
		{"enter without highlight opens the first match", "对话", []ui.Key{ui.KeyEnter}, "", "c1", "对话"},
		{"enter on an empty search does nothing", "", []ui.Key{ui.KeyEnter}, "", "", ""},
		{"escape retains the search", "对话", []ui.Key{ui.KeyEscape}, "", "", "对话"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d, tester := newSidebarTestDesktop(tt.search)
			if tt.search == "" {
				d.runCommand(commandSearch)
			}
			tester.Frame()
			for _, key := range tt.keys {
				tester.Key(0, key)
			}
			if tt.wantOpened != "" {
				finishTestNavigation(t, d)
			}
			if d.sidebarSearchHighlight.ConversationID != tt.wantHighlight || d.getSelectedSessionTab().workspace.record.ID != tt.wantOpened || d.conversationSearch != tt.wantSearch {
				t.Fatalf("highlight=%q opened=%q search=%q", d.sidebarSearchHighlight.ConversationID, d.getSelectedSessionTab().workspace.record.ID, d.conversationSearch)
			}
		})
	}
}

// TestSidebarProjectPaging 核对展开页按项目发送 5/20 条且不串游标。
func TestSidebarProjectPaging(t *testing.T) {
	for _, tc := range []struct {
		name     string
		loc      defs.WorkLocation
		expanded bool
	}{
		{"expanded project", defs.WorkLocation{ExecutorID: "local", Directory: "/work/a"}, true},
		{"collapsed project", defs.WorkLocation{ExecutorID: "ssh", Directory: "/work/a"}, false},
		{"unassigned", defs.WorkLocation{}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.window = &mygo.Window{}
			client := &conversationListClient{}
			d.client = client
			project := runtimeprotocol.Project{ExecutorID: tc.loc.ExecutorID, Directory: tc.loc.Directory, LatestUpdatedAt: 25, HasConversations: true}
			group := sidebarProject{d.serverConnection, project}
			d.projects = []runtimeprotocol.Project{project}
			d.preferences.ProjectExpanded = map[string]bool{group.key(): tc.expanded}
			d.scheduleSidebarPages(false, nil, nil)
			d.tasks.Wait()
			if !tc.expanded {
				if client.request.Limit != 0 {
					t.Fatalf("collapsed group fetched %+v", client.request)
				}
				return
			}
			if got := client.request; got.Limit != 5 || got.Project == nil || *got.Project != tc.loc || got.Source != "local" {
				t.Fatalf("first page=%+v", got)
			}
			page := d.projectPages[tc.loc]
			cursor := dao.RecordCursor[defs.ConversationID]{ID: "project-cursor"}
			d.handleSidebarPage(d.serverConnection, page, page.request, client.request, true, runtimeclient.ListConversationsResult{NextCursor: cursor}, nil)
			d.loadSidebarProjectPage(group, false)
			d.tasks.Wait()
			if got := client.request; got.Limit != 20 || got.Cursor != cursor || *got.Project != tc.loc {
				t.Fatalf("next page=%+v", got)
			}
		})
	}
}

// TestSidebarProjectMachineIcon 检查项目机器名左侧绘制的 Executor 图标。
func TestSidebarProjectMachineIcon(t *testing.T) {
	for _, tc := range []struct {
		name, executorID, directory, machine string
		remoteProfile                        bool
		want                                 *ui.SVG
	}{
		{"local", defs.LocalExecutorID, "/work/app", "Desktop host", false, iconMonitor},
		{"default", "", "/work/app", "Desktop host", false, iconMonitor},
		{"remote executor", "build-host", "/work/app", "build-host", false, iconServer},
		{"unassigned local", "", "", "Desktop host", false, iconMonitor},
		{"unassigned remote server", "", "", "Remote account", true, iconServer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 绘制真实组头并找到机器名的位置。
			d := testDesktop()
			d.localServer.Name = "Desktop host"
			server := d.serverConnection
			if tc.remoteProfile {
				server = &serverConnection{profileID: "remote", name: "Remote account"}
			}
			group := sidebarProject{server, runtimeprotocol.Project{ExecutorID: tc.executorID, Directory: tc.directory}}
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Children(func() {
					d.sidebarProjectHeader(c, group, sidebarProjectRowID{server.profileID, group.key()}, true, nil)
				})
			}, 320, 80)
			machine, ok := tester.Find(tc.machine)
			if !ok || machine.X != 56 {
				t.Fatalf("机器名 %q 应从 x=56 开始：%+v", tc.machine, machine)
			}

			// 2. 对比两档图标的绘制范围和水平中心。
			project, ok := tester.Find(d.sidebarProjectName(group))
			if !ok {
				t.Fatal("project heading is missing")
			}
			icons := []struct {
				svg    *ui.SVG
				bounds ui.Rect
			}{
				{kit.IconChevronDown, ui.Rect{X: 12, Y: project.Y + 6, W: 16, H: 16}},
				{tc.want, ui.Rect{X: 36, Y: machine.Y + 2, W: 12, H: 12}},
			}
			want := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Box(c).Fill().Draw(func(p *ui.Painter, _ ui.Rect) {
					for _, icon := range icons {
						p.Icon(icon.svg, icon.bounds, kit.GetTheme(c).Colors.TextMetadata)
					}
				})
			}, 320, 80).Image()
			got := tester.Image()
			for _, icon := range icons {
				r := icon.bounds
				for y := int(r.Y); y < int(r.Y+r.H); y++ {
					for x := int(r.X); x < int(r.X+r.W); x++ {
						if got.RGBAAt(x, y) != want.RGBAAt(x, y) {
							t.Fatalf("%q 的组头图标在 (%d, %d) 与参考图不同", tc.machine, x, y)
						}
					}
				}
			}
		})
	}
}

// TestSidebarProjectMetadataWidth 检查短路径旁的机器名能用满可用空间，长路径仍有可见宽度。
func TestSidebarProjectMetadataWidth(t *testing.T) {
	const machine = "Local workstation office"
	for _, tc := range []struct {
		name, path string
		wantFull   bool
	}{
		{"短路径", "/work", true},
		{"长路径", "/opt/very-long-team-name/shared/projects/release-environment", false},
		{"无路径", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.localServer.Name = machine
			directory := ""
			if tc.path != "" {
				directory = tc.path + "/project"
			}
			group := sidebarProject{d.serverConnection, runtimeprotocol.Project{Name: "Project", Directory: directory}}
			var naturalWidth float32
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				theme := kit.GetTheme(c)
				naturalWidth, _ = c.MeasureText(0, ui.Span{Text: machine, Font: theme.Typography.Font, Size: theme.Typography.CaptionSize, Weight: 400})
				ui.Column(c).Fill().Children(func() {
					d.sidebarProjectHeader(c, group, sidebarProjectRowID{group.server.profileID, group.key()}, true, nil)
				})
			}, 280, 80)
			heading, ok := tester.Find(machine)
			if !ok || (heading.W+1 >= naturalWidth) != tc.wantFull {
				t.Fatalf("机器标签范围 %+v，自然宽度 %.1f，应完整显示：%v", heading, naturalWidth, tc.wantFull)
			}
			if tc.path != "" {
				path, ok := tester.Find(tc.path)
				if !ok || path.X != heading.X+heading.W+8 || path.W < 24 || path.X+path.W != 268 {
					t.Fatalf("父路径应使用机器名右侧的可用宽度：机器名 %+v，路径 %+v", heading, path)
				}
			}
		})
	}
}

// TestSidebarProjectGrid 检查同一侧栏的文字、图标、组距和行尾操作是否共用网格。
func TestSidebarProjectGrid(t *testing.T) {
	for _, width := range []int{280, 380} {
		t.Run(strconv.Itoa(width), func(t *testing.T) {
			// 1. 绘制展开的本机项目和折叠的远端项目。
			d := testDesktop()
			d.preferences.Language = "en"
			d.preferences.Theme = "light"
			d.localServer.Name = "Local host"
			d.projects = []runtimeprotocol.Project{
				{Name: "A local project", ExecutorID: defs.LocalExecutorID, Directory: "/work/local", LatestUpdatedAt: 2},
				{Name: "A remote project", ExecutorID: "build-server", Directory: "/work/remote", LatestUpdatedAt: 1},
			}
			local, remote := (sidebarProject{d.serverConnection, d.projects[0]}), (sidebarProject{d.serverConnection, d.projects[1]})
			d.preferences.ProjectExpanded = map[string]bool{remote.key(): false}
			d.projectPages = map[defs.WorkLocation]*sidebarConversationPage{local.location(): {
				loaded: true,
				next:   dao.RecordCursor[defs.ConversationID]{ID: "second"},
				entries: []dao.ConversationListEntry{
					{Conversation: defs.Conversation{ID: "first", Title: "A running conversation", UpdatedAt: time.Now().Add(-5 * time.Minute).UnixMilli()}},
					{Conversation: defs.Conversation{ID: "second", Title: "A selected conversation"}},
				},
			}}
			d.runningConversations = []defs.ConversationID{"first", "remote-running"}
			d.runningLocations = map[defs.ConversationID]*runningSidebarConversation{
				"remote-running": {conversation: defs.Conversation{ID: "remote-running", ExecutorSettings: defs.ExecutorSettings{
					DefaultExecutorID: "build-server", WorkspaceDirectories: map[string]string{"build-server": "/work/remote"},
				}}},
			}
			d.workspace.record.ID = "second"
			d.workspace.record = d.projectPages[local.location()].entries[1].Conversation
			d.workspace.record.ExecutorSettings = defs.ExecutorSettings{DefaultExecutorID: defs.LocalExecutorID, WorkspaceDirectories: map[string]string{defs.LocalExecutorID: local.location().Directory}}
			var theme kit.Theme
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				theme = kit.GetTheme(c)
				ui.Column(c).Fill().Background(theme.Colors.Panel).Children(func() { d.sidebarView(c) })
			}, width, 260)
			tester.SetPreferences(ui.Preferences{ReduceMotion: true})
			bounds := func(label string) ui.Rect {
				t.Helper()
				r, ok := tester.Find(label)
				if !ok {
					t.Fatalf("missing %q in sidebar", label)
				}
				return r
			}
			header := bounds("A local project")
			first := bounds("A running conversation")
			second := bounds("A selected conversation")
			more := bounds(d.t("sidebar.showMore"))
			next := bounds("A remote project")
			status := bounds(d.t("running"))
			caption := bounds("Local host")

			// 2. 对比组内外留白和图标、文字的基准线。
			if header.Y != theme.Metrics.TabBarHeight || first.H != 28 || second.H != 28 || more.H != 28 || first.Y != header.Y+header.H || second.Y != first.Y+first.H || more.Y != second.Y+second.H || next.Y != more.Y+more.H+8 {
				t.Fatalf("wrong vertical rhythm: header=%+v first=%+v second=%+v more=%+v next=%+v", header, first, second, more, next)
			}
			if header.H != 44 || caption.Y != header.Y+24 || caption.H != 16 || first.Y-(caption.Y+caption.H) != 4 || caption.X != 56 || status.X != 12 || status.W != 16 || status.X+status.W/2 != 20 || status.Y+status.H/2 != first.Y+first.H/2 {
				t.Fatalf("wrong leading alignment: header=%+v machine=%+v status=%+v", header, caption, status)
			}
			if stamp := bounds("5m ago"); stamp.X+stamp.W != float32(width-12) {
				t.Fatalf("relative time must end at the right grid line: %+v", stamp)
			}
			heading := bounds(d.t("conversations"))
			if heading.X != 12 {
				t.Fatalf("sidebar heading must start at x=12: %+v", heading)
			}
			frame := tester.Image()
			font := theme.Typography.Font
			for _, text := range []struct {
				label             string
				top, height, left int
				color             ui.Color
				size, lineHeight  float32
				weight            int
			}{
				{d.t("conversations"), 0, int(theme.Metrics.TabBarHeight) - 1, 12, theme.Colors.Text, 14, 20, 400},
				{"A local project", int(header.Y) + 4, 20, 36, theme.Colors.TextSupporting, 14, 20, 400},
				{"A remote project", int(next.Y) + 4, 20, 36, theme.Colors.TextSupporting, 14, 20, 400},
				{"A running conversation", int(first.Y), 28, 36, theme.Colors.Muted, 14, 20, 400},
				{"A selected conversation", int(second.Y), 28, 36, theme.Colors.Text, 14, 20, 400},
				{d.t("sidebar.showMore"), int(more.Y), 28, 36, theme.Colors.Muted, 12, 16, 400},
			} {
				assertSidebarTextRendering(t, frame, text.top, text.height, text.left, text.label, font, text.color, text.size, text.lineHeight, text.weight)
			}

			// 3. 当前项目的按钮默认隐藏；悬停时在标题线上显示，菜单打开时移开指针也不隐藏。
			add, menu := bounds(d.t("sidebar.project.new")), bounds(d.t("sidebar.project.actions"))
			actionsVisible := func() bool {
				frame := tester.Image()
				return frame.RGBAAt(int(add.X+add.W/2), int(add.Y+add.H/2)) != frame.RGBAAt(4, int(add.Y+add.H/2))
			}
			if actionsVisible() {
				t.Fatal("未悬停时，当前对话所属项目不应显示组头操作")
			}
			tester.Move(100, header.Y+12)
			if !actionsVisible() || add.Y+add.H/2 != header.Y+14 || menu.Y+menu.H/2 != header.Y+14 {
				t.Fatalf("悬停操作应与项目标题同中心：%+v %+v", add, menu)
			}
			tester.ClickAt(menu.X+menu.W/2, menu.Y+menu.H/2)
			tester.Move(0, 0)
			if !actionsVisible() {
				t.Fatal("菜单打开时移开指针，不应隐藏组头操作")
			}
			tester.Key(0, ui.KeyEscape)
			tester.Move(100, header.Y+12)
			frame = tester.Image()
			for _, y := range []int{int(header.Y) + 12, int(header.Y) + 38} {
				if frame.RGBAAt(8, y) != frame.RGBAAt(3, y) {
					t.Fatal("悬停时项目标题和元信息都不应填充底色")
				}
			}
			for _, label := range []string{d.t("new.conversation"), d.t("sidebar.project.actions"), d.t("conversation.actions")} {
				r := bounds(label)
				side := float32(20)
				if label == d.t("new.conversation") {
					side = theme.Metrics.TabActionSize
				}
				if r.W != side || r.H != side || math.Abs(float64(r.X+r.W-float32(width-12))) > 1 {
					t.Errorf("%q must be %.0f square at right grid line: %+v", label, side, r)
				}
			}
			if add, menu := bounds(d.t("sidebar.project.new")), bounds(d.t("sidebar.project.actions")); menu.X-(add.X+add.W) != 4 {
				t.Fatalf("project actions must be 4 px apart: add=%+v menu=%+v", add, menu)
			}
			// 4. 悬停色与选中色分开，行尾操作在选中色上有一层悬停填色。
			secondY := int(second.Y + second.H/2)
			frame = tester.Image()
			selected := frame.RGBAAt(8, secondY)
			if y := int(second.Y); frame.RGBAAt(0, y) != selected || frame.RGBAAt(width-1, y) != selected || frame.RGBAAt(0, y-1) == selected {
				t.Fatal("选中底色应为直角，左右铺满整行")
			}
			tester.Move(100, first.Y+first.H/2)
			firstY := int(first.Y + first.H/2)
			frame = tester.Image()
			if hover := frame.RGBAAt(8, firstY); hover == selected || hover == frame.RGBAAt(3, int(header.Y+14)) || frame.RGBAAt(0, firstY) != hover || frame.RGBAAt(width-1, firstY) != hover {
				t.Fatalf("row hover=%v selected=%v; fill must span the whole row", hover, selected)
			}
			hover := theme.Colors.HoverOverlay.Over(theme.Colors.Panel)
			if got := frame.RGBAAt(8, firstY); math.Abs(float64(got.R)-float64(hover.R)) > 1 || math.Abs(float64(got.G)-float64(hover.G)) > 1 || math.Abs(float64(got.B)-float64(hover.B)) > 1 {
				t.Fatalf("悬停使用正文叠色：实际 %v，预期 %v", got, hover)
			}
			tester.Move(100, float32(secondY))
			if got := tester.Image().RGBAAt(8, secondY); got != selected {
				t.Fatalf("hover changed selected row fill: %v -> %v", selected, got)
			}
			actionX := width - 12 - 20
			before := tester.Image().RGBAAt(actionX, secondY)
			tester.Move(float32(actionX+14), float32(secondY))
			frame = tester.Image()
			if fill := frame.RGBAAt(actionX+2, secondY); fill == before || frame.RGBAAt(actionX, secondY) != fill || frame.RGBAAt(8, secondY) != selected {
				t.Fatal("hovered row action must overlay its fill without a separate outline")
			}
			// 5. 只保留折叠组的运行对话，检查组头状态点。
			d.runningConversations = []defs.ConversationID{"remote-running"}
			tester.Frame()
			if dot := bounds(d.t("running")); dot.W != 6 || dot.H != 6 || dot.Y+dot.H/2 != next.Y+14 {
				t.Fatalf("closed project running marker must be a centered 6 px dot: %+v", dot)
			}
		})
	}
}

// TestCrossServerSearch 检查空词、同 ID、混排和更换查询时的结果。
func TestCrossServerSearch(t *testing.T) {
	for _, tc := range []struct {
		name, query string
		calls       bool
	}{
		{"empty", "", false}, {"spaces", " \t ", false}, {"trimmed", " Shared ", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.window = &mygo.Window{}
			a, b := &conversationListClient{}, &conversationListClient{}
			d.client = a
			remote := &serverConnection{profileID: "b", serverID: "runtime-b", url: "ws://127.0.0.1:1", connectionState: runtimeclient.ConnectionConnected, projectsLoaded: true, client: b, unreadConversations: map[defs.ConversationID]bool{}}
			d.preferences.RemoteServers = []remoteServer{{ID: "b", Name: "Beta", URL: "ws://127.0.0.1:1"}}
			d.serverConnections["b"] = remote
			d.conversationSearch = tc.query
			d.openSidebarSearch()
			d.tasks.Wait()
			if !tc.calls {
				if a.request.Limit != 0 || b.request.Limit != 0 {
					t.Fatal("empty search sent requests")
				}
				return
			}
			if a.request.SearchTerm != "Shared" || b.request.SearchTerm != "Shared" || a.request.Project != nil || b.request.Project != nil {
				t.Fatalf("queries=%+v / %+v", a.request, b.request)
			}
			firstA, firstB := d.searchPage, remote.searchPage
			d.conversationSearch = "Other"
			d.refreshSidebarSearch()
			d.tasks.Wait()
			stale := dao.ConversationListEntry{Conversation: defs.Conversation{ID: "stale", UpdatedAt: 100}}
			d.handleSidebarPage(d.serverConnection, firstA, firstA.request, runtimeclient.ListConversationsRequest{SearchTerm: "Shared"}, true, runtimeclient.ListConversationsResult{Conversations: []dao.ConversationListEntry{stale}}, nil)
			if len(firstA.entries) != 0 || remote.searchPage == firstB {
				t.Fatal("previous search accepted")
			}
			for _, row := range []struct {
				server *serverConnection
				title  string
				at     int64
			}{{d.serverConnection, "Other A", 10}, {remote, "Other B", 20}} {
				next := row.server.searchPage
				d.handleSidebarPage(row.server, next, next.request, a.request, true, runtimeclient.ListConversationsResult{Conversations: []dao.ConversationListEntry{{Conversation: defs.Conversation{ID: "same", Title: row.title, UpdatedAt: row.at}}}}, nil)
			}
			rows := d.getSidebarConversations(true)
			if len(rows) != 2 || rows[0].server != remote || rows[0].entry.Conversation.Title != "Other B" || rows[1].entry.Conversation.ID != "same" {
				t.Fatalf("rows=%+v", rows)
			}
			d.window = nil
			d.client = nil
			remote.client = nil // 选择测试只使用已加载记录。
			if !d.handleSidebarSearchKey(ui.TextKey{Key: ui.KeyEnter}) {
				t.Fatal("selection not handled")
			}
			finishTestNavigation(t, d)
			if d.serverConnection != remote || d.workspace.record.Title != "Other B" || d.sidebarSearchOpen || d.conversationSearch != "Other" {
				t.Fatalf("selected %q, profile=%q search=%q", d.workspace.record.Title, d.profileID, d.conversationSearch)
			}
		})
	}
}

// TestSidebarProjectFallback 核对旧服和普通错误各在正确位置呈现。
func TestSidebarProjectFallback(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		warn bool
	}{
		{"method not found", &runtimeclient.ResponseError{Code: -32601, Message: "method not found"}, true},
		{"normal RPC error", &runtimeclient.ResponseError{Code: -32000, Message: "read error"}, false},
		{"timeout", context.DeadlineExceeded, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.localServer.Name = "Machine"
			d.handleSidebarProjects(d.serverConnection, d.projectsRequest, nil, tc.err)
			tester := ui.NewTester(d.view, 1280, 820)
			retry := "无法读取 Machine，重试"
			warn := "此服务器版本不支持项目，请升级"
			if tester.HasText(retry) == tc.warn || tester.HasText(warn) {
				t.Fatalf("sidebar=%v", tester.Texts())
			}
			if err := tester.Click("侧栏显示设置"); err != nil {
				t.Fatal(err)
			}
			if tester.HasText(warn) != tc.warn {
				t.Fatalf("menu=%v", tester.Texts())
			}
		})
	}
}

// TestRunningSidebarLookup 查询失败后允许后续更新触发补查，未知状态不发完成提示。
func TestRunningSidebarLookup(t *testing.T) {
	d := testDesktop()
	window := &testUpdateWindow{updates: make(chan func(), 1)}
	d.window = window
	client := &conversationListClient{readErr: context.DeadlineExceeded}
	d.client = client
	event := &runtimeclient.RunningConversationsChanged{IsKnown: true, ConversationIDs: []defs.ConversationID{"unknown"}}
	for _, known := range []bool{true, false, true, true} {
		if known {
			d.handleClientEvent(d.serverConnection, event)
		} else {
			d.handleClientEvent(d.serverConnection, &runtimeclient.RunningConversationsChanged{})
		}
		d.tasks.Wait()
		window.dispatch()
	}
	group := sidebarProject{d.serverConnection, runtimeprotocol.Project{ExecutorID: "local", Directory: "/known"}}
	if client.readCount != 3 || d.isSidebarProjectRunning(group) || len(d.unreadConversations) != 0 {
		t.Fatalf("reads=%d unread=%v", client.readCount, d.unreadConversations)
	}
}

// TestSidebarKeepsCachedRowsAfterDisconnect 验证单服务器断线后侧栏仍显示缓存内容。
func TestSidebarKeepsCachedRowsAfterDisconnect(t *testing.T) {
	for _, tc := range []struct {
		view        string
		showProject bool
	}{
		{"directory", true},
		{"time", false},
	} {
		t.Run(tc.view, func(t *testing.T) {
			d := testDesktop()
			d.preferences.SidebarView = tc.view
			location := defs.WorkLocation{ExecutorID: defs.LocalExecutorID, Directory: "/work/cached"}
			server := d.serverConnection
			project := runtimeprotocol.Project{
				Name:            "Cached project",
				ExecutorID:      location.ExecutorID,
				Directory:       location.Directory,
				LatestUpdatedAt: 1,
			}
			server.projects = []runtimeprotocol.Project{project}
			entry := dao.ConversationListEntry{Conversation: defs.Conversation{
				ID:    "cached",
				Title: "Cached conversation",
			}}
			server.projectPages = map[defs.WorkLocation]*sidebarConversationPage{location: {loaded: true, entries: []dao.ConversationListEntry{entry}}}
			server.timePage = &sidebarConversationPage{loaded: true, entries: []dao.ConversationListEntry{entry}}
			d.handleClientEvent(server, &runtimeclient.RunningConversationsChanged{IsKnown: true, ConversationIDs: []defs.ConversationID{entry.Conversation.ID}})
			tester := ui.NewTester(func(c *ui.Context) { d.applyAppearance(c); d.sidebarView(c) }, 320, 600)
			for _, conn := range []runtimeclient.ConnectionState{runtimeclient.ConnectionConnected, runtimeclient.ConnectionReconnecting} {
				if conn == runtimeclient.ConnectionReconnecting {
					d.handleClientEvent(server, &runtimeclient.ConnectionChanged{State: conn, Err: runtimeclient.ErrConnectionLost})
					tester.Frame()
				}
				if !tester.HasText("Cached conversation") || !tester.HasText(d.t("running")) || tester.HasText("Cached project") != tc.showProject {
					t.Fatalf("sidebar while %s: %v", conn, tester.Texts())
				}
			}
		})
	}
}

func (c *conversationListClient) GetConversation(context.Context, defs.ConversationID) (defs.Conversation, error) {
	c.readCount++
	return defs.Conversation{}, c.readErr
}

// TestSidebarCollapsedReading 只为正确服务器和来源露出当前阅读行。
func TestSidebarCollapsedReading(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		background, archived bool
		source               defs.ConversationSource
		want                 bool
	}{
		{"foreground", false, false, defs.ConversationSourceLocal, true},
		{"same ID on another server", true, false, defs.ConversationSourceLocal, false},
		{"archived", false, true, defs.ConversationSourceLocal, false},
		{"other source", false, false, defs.ConversationSourceWorld, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			location := defs.WorkLocation{ExecutorID: "local", Directory: "/work/a"}
			project := runtimeprotocol.Project{Name: "Project A", ExecutorID: location.ExecutorID, Directory: location.Directory, LatestUpdatedAt: 20}
			server := d.serverConnection
			if tc.background {
				server = &serverConnection{profileID: "b", serverID: "runtime-b", connectionState: runtimeclient.ConnectionConnected}
				d.serverConnections["b"] = server
				d.preferences.RemoteServers = []remoteServer{{ID: "b", Name: "Beta"}}
			}
			server.projects = []runtimeprotocol.Project{project}
			d.preferences.ProjectExpanded = map[string]bool{getSidebarProjectKey(server.serverID, location): false}
			d.workspace.record = defs.Conversation{ID: "same", Title: "Reading row", Source: tc.source, ExecutorSettings: defs.ExecutorSettings{WorkspaceDirectories: map[string]string{"local": location.Directory}}}
			if tc.archived {
				d.workspace.record.ArchivedAt = 1
			}
			d.workspace.record.ID = "same"
			tt := ui.NewTester(func(c *ui.Context) { d.applyAppearance(c); d.sidebarView(c) }, 300, 600)
			if tt.HasText("Reading row") != tc.want {
				t.Fatalf("sidebar=%v", tt.Texts())
			}
		})
	}
}

// TestSidebarProjectHeader 检查原生组头拖动、移动菜单、禁删说明和完整路径。
func TestSidebarProjectHeader(t *testing.T) {
	for _, tc := range []struct {
		name   string
		action func(*testing.T, *ui.Tester)
		first  string
	}{
		{"drag header", func(t *testing.T, tt *ui.Tester) {
			a, _ := tt.Find("Project A")
			b, _ := tt.Find("Project B")
			tt.Press(b.X+40, b.Y+b.H/2)
			tt.Move(b.X+48, b.Y+b.H/2)
			tt.Move(a.X+40, a.Y+a.H/2)
			tt.Release(a.X+40, a.Y+a.H/2)
		}, "Project B"},
		{"keyboard move up", func(t *testing.T, tt *ui.Tester) {
			if err := tt.Click("Project B"); err != nil {
				t.Fatal(err)
			}
			tt.Key(ui.Shift, ui.KeyF10)
			tt.Key(0, ui.KeyDown)
			tt.Key(0, ui.KeyEnter)
		}, "Project B"},
		{"tooltip and blocked delete", func(t *testing.T, tt *ui.Tester) {
			b, _ := tt.Find("Project B")
			tt.Move(b.X+40, b.Y+10)
			tt.Advance(700 * time.Millisecond)
			if !tt.HasText("/work/long-parent/b") {
				t.Fatalf("path tooltip not visible: %v", tt.Texts())
			}
			if err := tt.Click("Project B"); err != nil {
				t.Fatal(err)
			}
			tt.Key(ui.Shift, ui.KeyF10)
			if !tt.HasText("Archive conversations before deleting this project") {
				t.Fatalf("delete reason not visible: %v", tt.Texts())
			}
		}, "Project A"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.preferences.Language = "en"
			d.projects = []runtimeprotocol.Project{{Name: "Project A", ExecutorID: "local", Directory: "/work/long-parent/a", CreatedAt: 20}, {Name: "Project B", ExecutorID: "local", Directory: "/work/long-parent/b", CreatedAt: 10, HasConversations: true}, {}}
			tt := ui.NewTester(d.view, 1280, 820)
			tc.action(t, tt)
			tt.Frame()
			a, hasA := tt.Find("Project A")
			b, hasB := tt.Find("Project B")
			if !hasA || !hasB || (a.Y < b.Y) != (tc.first == "Project A") {
				t.Fatalf("order=(%+v,%+v) texts=%v", a, b, tt.Texts())
			}
		})
	}
}

// TestSidebarSharedRuntimeOrder 验证两个档案指向同一 Runtime 时，任一档案的组头都能调序。
func TestSidebarSharedRuntimeOrder(t *testing.T) {
	for _, tc := range []struct{ name, hidden, source string }{
		{"drag second alias", "", "World Project A"},
		{"drag after hiding World", "world", "Local Project A"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.preferences.Language = "en"
			a := runtimeprotocol.Project{Name: "Local Project A", Directory: "/a", ExecutorID: "local", CreatedAt: 20}
			b := runtimeprotocol.Project{Name: "Project B", Directory: "/b", ExecutorID: "local", CreatedAt: 10}
			worldA := a
			worldA.Name = "World Project A"
			d.projects = []runtimeprotocol.Project{a, b}
			d.preferences.RemoteServers = []remoteServer{{ID: "world", Name: "World"}}
			d.serverConnections["world"] = &serverConnection{profileID: "world", serverID: d.serverID, connectionState: runtimeclient.ConnectionConnected, projects: []runtimeprotocol.Project{worldA}}
			if tc.hidden != "" {
				d.preferences.HiddenServers = []string{tc.hidden}
			}
			keyA, keyB := (sidebarProject{d.serverConnection, a}).key(), (sidebarProject{d.serverConnection, b}).key()
			d.preferences.ProjectManualOrder = []string{keyA, "offline", keyA, keyB}
			tester := ui.NewTester(d.view, 1280, 820)
			from, okA := tester.Find(tc.source)
			to, okB := tester.Find("Project B")
			if !okA || !okB || from.Y >= to.Y {
				t.Fatalf("initial rows: %v", tester.Texts())
			}
			tester.Press(from.X+40, from.Y+from.H/2)
			tester.Move(from.X+48, from.Y+from.H/2)
			tester.Move(to.X+40, to.Y+to.H/2)
			tester.Release(to.X+40, to.Y+to.H/2)
			tester.Frame()
			if want := []string{keyB, "offline", keyA}; !slices.Equal(d.preferences.ProjectManualOrder, want) {
				t.Fatalf("order=%q want %q", d.preferences.ProjectManualOrder, want)
			}
			from, _ = tester.Find(tc.source)
			to, _ = tester.Find("Project B")
			if from.Y <= to.Y {
				t.Fatalf("project row not moved: %v", tester.Texts())
			}
		})
	}
}

// TestSidebarMutationInvalidatesOtherPages 验证写入成功后，未显示的旧页不能写回，打开时读取新数据。
func TestSidebarMutationInvalidatesOtherPages(t *testing.T) {
	a, b := defs.WorkLocation{ExecutorID: "local", Directory: "/a"}, defs.WorkLocation{ExecutorID: "local", Directory: "/b"}
	for _, tc := range []struct {
		name, beforeView, afterView string
		locations                   []defs.WorkLocation
		afterProject                *defs.WorkLocation
		title                       string
	}{
		{"archive before switching to time", "directory", "time", []defs.WorkLocation{a}, nil, ""},
		{"rename before expanding project", "time", "directory", []defs.WorkLocation{a}, &a, "fresh title"},
		{"delete while both normal views are hidden", "archive", "time", []defs.WorkLocation{a}, nil, ""},
		{"move before expanding source project", "time", "directory", []defs.WorkLocation{a, b}, &a, ""},
		{"move before expanding destination project", "time", "directory", []defs.WorkLocation{a, b}, &b, "moved title"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.window = &mygo.Window{}
			d.client = &sidebarInvalidationClient{}
			d.newAgent = ""
			d.preferences.Language = "en"
			d.preferences.SidebarView = tc.beforeView
			d.archived = tc.beforeView == "archive"
			if d.archived {
				d.preferences.SidebarView = "directory"
			}
			d.projects = []runtimeprotocol.Project{{Name: "Project A", Directory: a.Directory, ExecutorID: a.ExecutorID, LatestUpdatedAt: 10}, {Name: "Project B", Directory: b.Directory, ExecutorID: b.ExecutorID, LatestUpdatedAt: 5}}
			d.preferences.ProjectExpanded = map[string]bool{getSidebarProjectKey(d.serverID, a): false, getSidebarProjectKey(d.serverID, b): false}
			old := dao.ConversationListEntry{Conversation: defs.Conversation{ID: "old", Title: "stale title", UpdatedAt: 10}}
			oldPage := func() *sidebarConversationPage {
				return &sidebarConversationPage{entries: []dao.ConversationListEntry{old}, loaded: true, request: 3}
			}
			d.timePage = oldPage()
			d.projectPages = map[defs.WorkLocation]*sidebarConversationPage{a: oldPage(), b: oldPage()}
			stalePage := d.timePage
			if tc.afterProject != nil {
				stalePage = d.projectPages[*tc.afterProject]
			}
			d.refreshSidebarServer(d.serverConnection, tc.locations...)
			d.tasks.Wait()
			if tc.beforeView == "time" && (d.timePage == nil || !d.timePage.loading) {
				t.Fatal("visible time page was not refreshed")
			}
			if !slices.Contains(tc.locations, b) && d.projectPages[b] == nil {
				t.Fatal("unrelated project page was invalidated")
			}
			tester := ui.NewTester(d.view, 1280, 820)
			click := func(label string) {
				t.Helper()
				if err := tester.Click(label); err != nil {
					t.Fatal(err)
				}
			}
			if d.archived {
				if !tester.HasText(d.t("archive.hide")) {
					click(d.t("sidebar.display"))
				}
				click(d.t("archive.hide"))
			}
			click(d.t("sidebar.display"))
			click(d.t("sidebar.view." + tc.afterView))
			if tc.afterProject != nil {
				if *tc.afterProject == a {
					click("Project A")
				} else {
					click("Project B")
				}
			}
			d.tasks.Wait()
			page := d.timePage
			if tc.afterProject != nil {
				page = d.projectPages[*tc.afterProject]
			}
			if page == nil || page == stalePage || !page.loading {
				t.Fatalf("next view reused stale page: %+v", page)
			}
			request := runtimeclient.ListConversationsRequest{Project: tc.afterProject}
			d.handleSidebarPage(d.serverConnection, stalePage, stalePage.request, request, true, runtimeclient.ListConversationsResult{Conversations: []dao.ConversationListEntry{old}}, nil)
			result := runtimeclient.ListConversationsResult{}
			if tc.title != "" {
				result.Conversations = []dao.ConversationListEntry{{Conversation: defs.Conversation{ID: "old", Title: tc.title, UpdatedAt: 20}}}
			}
			d.handleSidebarPage(d.serverConnection, page, page.request, request, true, result, nil)
			tester.Frame()
			if tester.HasText("stale title") || tc.title != "" && !tester.HasText(tc.title) {
				t.Fatalf("sidebar after change: %v", tester.Texts())
			}
		})
	}
}

type sidebarInvalidationClient struct{ runtimeclient.Client }

func (*sidebarInvalidationClient) ListProjects(context.Context, string) ([]runtimeprotocol.Project, error) {
	return nil, nil
}
func (*sidebarInvalidationClient) ListConversations(context.Context, *runtimeclient.ListConversationsRequest) (runtimeclient.ListConversationsResult, error) {
	return runtimeclient.ListConversationsResult{}, nil
}

// TestSidebarPointer 检查原生侧栏的控件、文字与非交互区域显示的指针。
func TestSidebarPointer(t *testing.T) {
	d := testDesktop()
	d.preferences.Language = "en"
	d.localServer.Name = "Local host"
	d.projects = []runtimeprotocol.Project{{Name: "Cursor project", ExecutorID: defs.LocalExecutorID, Directory: "/work/cursor", LatestUpdatedAt: 1}}
	project := sidebarProject{d.serverConnection, d.projects[0]}
	d.projectPages = map[defs.WorkLocation]*sidebarConversationPage{project.location(): {
		loaded: true, loading: true, next: dao.RecordCursor[defs.ConversationID]{ID: "next"},
		entries: []dao.ConversationListEntry{{Conversation: defs.Conversation{ID: "cursor", Title: "Cursor conversation"}}},
	}}
	d.runningConversations = []defs.ConversationID{"cursor"}
	tester := ui.NewTester(d.view, 1100, 720)
	tester.Frame()
	for _, tc := range []struct {
		name, label string
		x, y        float32
		want        ui.Cursor
	}{
		{"project text", "Cursor project", .40, .28, ui.CursorPointer},
		{"project chevron", "Cursor project", .05, .28, ui.CursorPointer},
		{"project metadata", "Local host", .50, .50, ui.CursorPointer},
		{"conversation text", "Cursor conversation", .40, .50, ui.CursorPointer},
		{"conversation icon", d.t("running"), .50, .50, ui.CursorPointer},
		{"conversation padding", "Cursor conversation", .01, .85, ui.CursorPointer},
		{"conversation action", d.t("conversation.actions"), .50, .50, ui.CursorPointer},
		{"disabled pagination", d.t("sidebar.showMore"), .16, .50, ui.CursorDefault},
		{"search button", d.t("search.conversations"), .50, .50, ui.CursorPointer},
		{"static title after leaving", d.t("conversations"), .50, .50, ui.CursorDefault},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bounds, ok := tester.Find(tc.label)
			if !ok {
				t.Fatalf("missing %q", tc.label)
			}
			tester.Move(bounds.X+tc.x*bounds.W, bounds.Y+tc.y*bounds.H)
			if got := tester.Cursor(); got != tc.want {
				t.Errorf("cursor at %q = %v, want %v", tc.label, got, tc.want)
			}
		})
	}
}

// TestSidebarConversationMetadata 检查标题、目录和时间在时间视图与目录视图的位置。
func TestSidebarConversationMetadata(t *testing.T) {
	for _, tc := range []struct {
		name, style, workspace, directory string
		width                             int
		project                           bool
	}{
		{"time", "workbench", "/work/openvaala", "openvaala", 280, false},
		{"narrow time", "floating", "/work/openvaala-theme-review-with-a-very-long-name", "openvaala-theme-review-with-a-very-long-name", 240, false},
		{"no directory", "floating", "", "", 240, false},
		{"directory group", "workbench", "/work/openvaala", "", 280, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 绘制一条带工作位置和更新时间的对话。
			d := testDesktop()
			d.preferences.Language, d.preferences.Style = "en", tc.style
			now := time.Date(2026, 10, 31, 15, 0, 0, 0, time.UTC)
			const title, timestamp = "Layout review", "yesterday"
			conv := defs.Conversation{ID: "review", Title: title, UpdatedAt: now.Add(-25 * time.Hour).UnixMilli(), ExecutorSettings: defs.ExecutorSettings{WorkspaceDirectories: map[string]string{"local": tc.workspace}}}
			var titleWidth, timeWidth float32
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				theme := kit.GetTheme(c)
				titleWidth, _ = c.MeasureText(0, ui.Span{Text: title, Font: theme.Typography.Font, Size: theme.Typography.BodySize})
				timeWidth, _ = c.MeasureText(0, ui.Span{Text: timestamp, Font: theme.Typography.Font, Size: theme.Typography.CaptionSize})
				ui.Column(c).Fill().Children(func() {
					d.conversationRowView(c, d.serverConnection, dao.ConversationListEntry{Conversation: conv}, now, tc.project, "")
				})
			}, tc.width, 80)
			// 2. 从实际行位置核对完整时间、目录缩进与菜单热区。
			row, _ := tester.Find(title)
			stamp, ok := tester.Find(timestamp)
			directory, hasDirectory := tester.Find(tc.directory)
			if !ok || stamp.W+1 < timeWidth || math.Abs(float64(stamp.X+stamp.W-float32(tc.width-12))) > 1 {
				t.Fatalf("relative time not right aligned or truncated: %v", stamp)
			}
			if tc.project {
				if row.H != 28 || stamp.Y+stamp.H > row.Y+row.H || tester.HasText("openvaala") {
					t.Fatalf("directory group should show title and time on one line: %v %v %q", row, stamp, tester.Texts())
				}
				return
			}
			if row.H != 48 || stamp.Y < row.Y+28 || tc.directory != "" && (!hasDirectory || directory.X != 36 || directory.Y != stamp.Y || directory.X+directory.W >= stamp.X) {
				t.Fatalf("time view metadata alignment: row %v, directory %v, time %v", row, directory, stamp)
			}
			tester.Move(40, 14)
			action, ok := tester.Find(d.t("conversation.actions"))
			if !ok || action.X < 36+titleWidth || action.Y+action.H >= stamp.Y || tester.Click(d.t("conversation.actions")) != nil || !tester.HasText(d.t("archive")) {
				t.Fatalf("time view action obstructs the title or did not open the menu: %v, %q", action, tester.Texts())
			}
		})
	}
}
