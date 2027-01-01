package app

import (
	"context"
	"github.com/VaalaCat/mygo"
	"github.com/VaalaCat/mygo-kit"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/dao"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"image/color"
	"math"
	"slices"
	"strconv"
	"testing"
	"time"
)

// TestSidebarStatusDotCorners 检查侧栏圆点不随预设变成直角。
func TestSidebarStatusDotCorners(t *testing.T) {
	ui.TakeTurn(t)
	for _, style := range []string{"workbench", "sharp", "floating"} {
		t.Run(style, func(t *testing.T) {
			theme, _ := kit.BuildTheme(style, "one", false)
			tester := ui.NewTester(func() {
				kit.ApplyTheme(theme)
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16), s.Background(theme.Colors.Panel)).Children(func() { sidebarStatusDot(theme.Colors.Success, "Available") })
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
	ui.TakeTurn(t)
	for _, preset := range []string{"crimson", "neutral", "catppuccin"} {
		for _, width := range []int{680, 1100} {
			t.Run(preset+"/"+strconv.Itoa(width), func(t *testing.T) {
				d := testDesktop()
				d.preferences.Style, d.preferences.Palette = "floating", preset
				const height = 640
				tester := ui.NewTester(d.view, float32(width), float32(height))
				tester.Frame()
				serverLabel := d.t("server.switch.menu") + "  " + d.getServerProfileName(d.serverConnection) + "  " + d.t("connected")
				if width < 900 {
					if _, visible := tester.Find(serverLabel); visible {
						t.Fatal("server trigger visible before opening the sidebar drawer")
					}
					if err := tester.Click(d.t("toggle.sidebar")); err != nil {
						t.Fatal(err)
					}
					tester.Advance(time.Second)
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
					bg := theme.Colors.Window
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
				tester.Advance(time.Second)
				if _, visible := tester.Find(serverLabel); visible != (width >= 900) {
					t.Fatalf("server trigger visible=%v after returning from settings", visible)
				}
			})
		}
	}
}

// TestSidebarNewConversation 验证侧栏新建后的抽屉、草稿和输入焦点。
func TestSidebarNewConversation(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name                                string
		width                               float32
		touch, existing, project, doubleTap bool
		draft, directory                    string
	}{
		{name: "phone on new page", width: 390, touch: true},
		{name: "phone with a draft", width: 390, touch: true, draft: "Unsent message"},
		{name: "phone tapping the pen twice", width: 390, touch: true, doubleTap: true},
		{name: "phone leaving a conversation", width: 390, touch: true, existing: true, directory: "/work/thread"},
		{name: "phone project action", width: 390, touch: true, project: true, draft: "Unsent message", directory: "/work/project"},
		{name: "tablet fixed sidebar", width: 1194, touch: true},
		{name: "desktop sidebar drawer", width: 390},
		{name: "desktop fixed sidebar", width: 1194},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.serverID = d.serverConnection.serverID
			d.preferences.Language = "en"
			d.preferences.Workspace.SidebarOpen = true
			d.preferences.Workspace.Right.Open = false
			if tc.touch {
				d.mobilePlatform = new(true)
			}
			if tc.existing {
				openIdleConversation(d, "")
				d.workspace.record.ExecutorSettings = defs.ExecutorSettings{DefaultExecutorID: "local", WorkspaceDirectories: map[string]string{"local": tc.directory}}
			}
			if tc.project {
				d.preferences.SidebarView = "project"
				d.serverConnection.projects = []runtimeprotocol.Project{{Name: "Selected project", ExecutorID: "local", Directory: tc.directory}}
			}
			tester := ui.NewTester(d.view, tc.width, 844)
			defer tester.Close()
			if tc.touch {
				tester.SetInsets(48, 0, 34, 0)
			}
			tester.Advance(time.Second)
			tap := func(label string) {
				t.Helper()
				if tc.touch {
					bounds, ok := tester.Find(label)
					if !ok {
						t.Fatalf("missing %q: %v", label, tester.Texts())
					}
					tester.FingerDown(bounds.Center())
					tester.FingerUp(bounds.Center())
				} else if err := tester.Click(label); err != nil {
					t.Fatal(err)
				}
				tester.Advance(time.Second)
			}
			if tc.draft != "" {
				tap(d.t("message"))
				tester.Type(tc.draft)
				if active, _ := tester.TextInputActive(); !active {
					t.Fatal("typing the draft did not activate text input")
				}
			}
			narrow := tc.width == 390
			if narrow {
				tap(d.t("toggle.sidebar"))
			}
			label := d.t("new.conversation")
			if tc.project {
				label = d.t("sidebar.project.new")
			}
			if tc.doubleTap {
				bounds, ok := tester.Find(label)
				if !ok {
					t.Fatalf("missing %q: %v", label, tester.Texts())
				}
				for range 2 {
					tester.FingerDown(bounds.Center())
					tester.FingerUp(bounds.Center())
				}
				tester.Advance(time.Second)
			} else {
				tap(label)
			}
			_, sidebarVisible := tester.Find(d.t("search.conversations"))
			message, _ := tester.AccessByRole(ui.RoleTextField, d.t("message"))
			keyboard, _ := tester.TextInputActive()
			if sidebarVisible == narrow || message.Focused != !tc.touch || keyboard != !tc.touch {
				t.Errorf("sidebar=%v message focused=%v text input active=%v", sidebarVisible, message.Focused, keyboard)
			}
			if d.workspace.record.ID != "" || d.newDirectory != tc.directory || message.Value != tc.draft {
				t.Fatalf("conversation=%q directory=%q draft=%q; want new conversation, %q, %q", d.workspace.record.ID, d.newDirectory, message.Value, tc.directory, tc.draft)
			}
		})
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
	tester.Frame()
	return d, tester
}

// TestSidebarSearchKeyboard 检查搜索框：Up、Down 移动高亮，Enter 打开高亮的对话，Esc 关闭并保留搜索词。
func TestSidebarSearchKeyboard(t *testing.T) {
	ui.TakeTurn(t)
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

// TestSidebarSearchActionInset 量测搜索结果行高亮底框与末端按钮之间的实际距离。
func TestSidebarSearchActionInset(t *testing.T) {
	ui.TakeTurn(t)
	for _, style := range []string{"workbench", "floating"} {
		t.Run(style, func(t *testing.T) {
			d := testDesktop()
			d.preferences.Style = style
			d.preferences.Theme = "light"
			entry := dao.ConversationListEntry{Conversation: defs.Conversation{ID: "result", Title: "Search result"}}
			tt := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(kit.GetTheme().Colors.Panel)).Children(func() {
					d.conversationRowView(d.serverConnection, func() dao.ConversationListEntry { return entry }, time.Now, false, "Project")
				})
			}, 320, 110)
			defer tt.Close()
			row, ok := tt.AccessByRole(ui.RoleButton, "Search result")
			if !ok {
				t.Fatal(tt.Texts())
			}
			tt.MoveTo(ui.Point{X: 80, Y: row.Bounds.Center().Y})
			tt.Advance(300 * time.Millisecond)
			button, ok := tt.Find(d.t("conversation.actions"))
			if !ok || button.W != 20 || button.H != 20 {
				t.Fatal(button, tt.Texts())
			}
			frame := tt.Image()
			x, y := int(button.X+button.W), int(button.Center().Y)
			background := frame.RGBAAt(x, int(row.Bounds.Y+row.Bounds.H)+1)
			right := x
			for right < frame.Bounds().Max.X && frame.RGBAAt(right, y) != background {
				right++
			}
			top := int(button.Y)
			for top > int(row.Bounds.Y) && frame.RGBAAt(50, top-1) != background {
				top--
			}
			if right-x != 4 || int(button.Y)-top != 4 || button.Center().Y != row.Bounds.Center().Y {
				t.Fatalf("行尾按钮到高亮右缘和上缘 = %d/%dpt，期望 4/4pt；行 %v，按钮 %v", right-x, int(button.Y)-top, row.Bounds, button)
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
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name, executorID, directory, machine string
		remoteProfile                        bool
		want                                 *ui.SVG
	}{
		{"local", defs.LocalExecutorID, "/work/app", "Desktop host", false, kit.IconMonitor},
		{"default", "", "/work/app", "Desktop host", false, kit.IconMonitor},
		{"remote executor", "build-host", "/work/app", "build-host", false, kit.IconServer},
		{"unassigned local", "", "", "Desktop host", false, kit.IconMonitor},
		{"unassigned remote server", "", "", "Remote account", true, kit.IconServer},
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
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					d.sidebarProjectHeader(group, sidebarProjectRowID{server.profileID, group.key()}, func() bool { return true }, nil)
				})
			}, 320, 80)
			machine, ok := tester.Find(tc.machine)
			if !ok || machine.X != 56 {
				t.Fatalf("机器名 %q 应从 x=56 开始：%+v", tc.machine, machine)
			}
			// 2. 对比机器图标的绘制范围和水平中心。
			icons := []struct {
				svg    *ui.SVG
				bounds ui.Rect
			}{
				{tc.want, ui.Rect{X: 36, Y: machine.Y + 2, W: 12, H: 12}},
			}
			want := ui.NewTester(func() {
				d.applyAppearance()
				ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Draw(func(p *ui.Painter, _ ui.Rect) {
					for _, icon := range icons {
						p.Icon(icon.svg, icon.bounds, kit.GetTheme().Colors.TextMetadata)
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

// TestSidebarProjectMetadataWidth 检查路径有剩余宽度，机器名在没有路径时可以完整显示。
func TestSidebarProjectMetadataWidth(t *testing.T) {
	ui.TakeTurn(t)
	const machine = "Local workstation office"
	for _, tc := range []struct {
		name, path string
		wantFull   bool
	}{
		{"短路径", "/work", false},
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
			tester := ui.NewTester(func() {

				d.applyAppearance()
				theme := kit.GetTheme()
				naturalWidth = ui.ShapeText(machine, s.Of(s.Font(theme.Typography.Font), s.FontSize(theme.Typography.CaptionSize), s.FontWeight(400)), 0).Width
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					d.sidebarProjectHeader(group, sidebarProjectRowID{group.server.profileID, group.key()}, func() bool { return true }, nil)
				})
			}, 280, 80)
			tester.Frame()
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

// TestSidebarProjectMetadataDuringConversationSwitch 逐帧检查切换对话时项目元信息的位置。
func TestSidebarProjectMetadataDuringConversationSwitch(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct{ style, machine string }{
		{"workbench", "dev"}, {"floating", "dev workstation with a long display name"},
	} {
		t.Run(tc.style, func(t *testing.T) {
			// 1. 在同一项目里显示两条对话，从第一条切到第二条。
			d := testDesktop()
			d.preferences.Style, d.preferences.SidebarView = tc.style, "directory"
			d.preferences.Workspace.SidebarOpen = true
			d.localServer.Name = tc.machine
			const directory, parent = "/home/coder/code/project", "/home/coder/code"
			project := runtimeprotocol.Project{Name: "Project", ExecutorID: defs.LocalExecutorID, Directory: directory, LatestUpdatedAt: 1}
			d.projects = []runtimeprotocol.Project{project}
			group := sidebarProject{d.serverConnection, project}
			first := defs.Conversation{ID: "first", Title: "First conversation", RootSessionID: "first-root", ExecutorSettings: defs.ExecutorSettings{WorkspaceDirectories: map[string]string{"local": directory}}}
			second := first
			second.ID, second.Title, second.RootSessionID = "second", "Second conversation", "second-root"
			d.projectPages = map[defs.WorkLocation]*sidebarConversationPage{group.location(): {
				loaded: true, entries: []dao.ConversationListEntry{{Conversation: first}, {Conversation: second}},
			}}
			d.workspace = newDesktopConversation(readingTarget{server: d.serverConnection, ConversationID: first.ID, SessionID: first.RootSessionID}, first)
			tester := ui.NewTester(d.view, 1100, 720)
			tester.Frame()
			machine, _ := tester.Find(tc.machine)
			path, _ := tester.Find(parent)
			if machine.W <= 0 || path.W <= 0 {
				t.Fatalf("missing project metadata: machine=%v path=%v", machine, path)
			}
			if err := tester.Click(second.Title); err != nil {
				t.Fatal(err)
			}
			if d.opening == nil {
				t.Fatal("second conversation did not start opening")
			}
			firstRow, _ := tester.Find(first.Title)
			tester.PressButton(firstRow.Center(), 1, 1)
			tester.ReleaseButton(firstRow.Center(), 1)
			if !tester.HasText(d.t("rename")) {
				t.Fatal("first conversation menu did not open")
			}

			// 2. 比较打开中、首屏提交和提交后的项目元信息。
			for frame := range 6 {
				if frame == 2 {
					page := make(chan conversationFirstPage, 1)
					page <- conversationFirstPage{}
					d.opening.firstPage = page
					d.showOpeningPage(d.opening)
					d.navigationChanged.Notify()
					d.workspace.getRootSessionTab().optionsChanged.Notify()
					d.sidebarChanged.Notify()
					d.workspace.getRootSessionTab().optionsChanged.Notify()
					if d.workspace.record.ID != second.ID {
						t.Fatal("second conversation did not open")
					}
				}
				tester.Frame()
				gotMachine, _ := tester.Find(tc.machine)
				gotPath, _ := tester.Find(parent)
				if gotMachine != machine || gotPath != path {
					t.Errorf("frame %d: machine %v→%v, path %v→%v", frame, machine, gotMachine, path, gotPath)
				}
				if !tester.HasText(d.t("rename")) {
					t.Errorf("frame %d: switching conversation closed the other row's menu", frame)
				}
			}
		})
	}
}

// TestSidebarProjectGrid 检查同一侧栏的文字、图标、组距和行尾操作是否共用网格。
func TestSidebarProjectGrid(t *testing.T) {
	ui.TakeTurn(t)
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
					{Conversation: defs.Conversation{ID: "first", Title: "A running conversation", UpdatedAt: time.Unix(1_000_000, 0).Add(-5 * time.Minute).UnixMilli()}},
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
			tester := ui.NewTester(func() {
				d.applyAppearance()
				theme = kit.GetTheme()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(theme.Colors.Panel)).Children(func() { d.sidebarView() })
			}, float32(width), float32(260))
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
				color             s.Color
				size, lineHeight  float32
				weight            int
			}{
				{d.t("conversations"), 0, int(theme.Metrics.TabBarHeight), 12, theme.Colors.Text, 14, 20, 400},
				{"A local project", int(header.Y) + 4, 20, 36, theme.Colors.TextSupporting, 14, 20, 400},
				{"A remote project", int(next.Y) + 4, 20, 36, theme.Colors.TextSupporting, 14, 20, 400},
				{"A running conversation", int(first.Y), 28, 36, theme.Colors.TextSecondary, 14, 20, 400},
				{"A selected conversation", int(second.Y), 28, 36, theme.Colors.Text, 14, 20, 400},
				{d.t("sidebar.showMore"), int(more.Y), 28, 36, theme.Colors.TextSecondary, 12, 16, 400},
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
			tester.MoveTo(ui.Point{X: 100, Y: header.Y + 12})
			tester.Advance(200 * time.Millisecond)
			if !actionsVisible() || add.Y+add.H/2 != header.Y+14 || menu.Y+menu.H/2 != header.Y+14 {
				t.Fatalf("悬停操作应与项目标题同中心：%+v %+v", add, menu)
			}
			tester.ClickAt(ui.Point{X: menu.X + menu.W/2, Y: menu.Y + menu.H/2})
			tester.MoveTo(ui.Point{X: 0, Y: 0})
			if !actionsVisible() {
				t.Fatal("菜单打开时移开指针，不应隐藏组头操作")
			}
			tester.Key(0, ui.KeyEscape)
			tester.MoveTo(ui.Point{X: 100, Y: header.Y + 12})
			frame = tester.Image()
			for _, y := range []int{int(header.Y) + 12, int(header.Y) + 38} {
				if frame.RGBAAt(8, y) != frame.RGBAAt(3, y) {
					t.Fatal("悬停时项目标题和元信息都不应填充底色")
				}
			}
			for _, label := range []string{d.t("new.conversation"), d.t("sidebar.project.actions"), d.t("conversation.actions")} {
				r := bounds(label)
				side, right := float32(20), float32(width-4)
				switch label {
				case d.t("new.conversation"):
					side, right = theme.Metrics.TabActionSize, float32(width-12)
				case d.t("sidebar.project.actions"):
					right = float32(width - 8) // 4pt 组头高亮内缩，再留 4pt。
				}
				if r.W != side || r.H != side || math.Abs(float64(r.X+r.W-right)) > 1 {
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
			tester.MoveTo(ui.Point{X: 100, Y: first.Y + first.H/2})
			firstY := int(first.Y + first.H/2)
			frame = tester.Image()
			if hover := frame.RGBAAt(8, firstY); hover == selected || hover == frame.RGBAAt(3, int(header.Y+14)) || frame.RGBAAt(0, firstY) != hover || frame.RGBAAt(width-1, firstY) != hover {
				t.Fatalf("row hover=%v selected=%v; fill must span the whole row", hover, selected)
			}
			hover := theme.Colors.HoverOverlay.Over(theme.Colors.Panel)
			if got := frame.RGBAAt(8, firstY); math.Abs(float64(got.R)-float64(hover.R)) > 1 || math.Abs(float64(got.G)-float64(hover.G)) > 1 || math.Abs(float64(got.B)-float64(hover.B)) > 1 {
				t.Fatalf("悬停使用正文叠色：实际 %v，预期 %v", got, hover)
			}
			tester.MoveTo(ui.Point{X: 100, Y: float32(secondY)})
			if got := tester.Image().RGBAAt(8, secondY); got != selected {
				t.Fatalf("hover changed selected row fill: %v -> %v", selected, got)
			}
			actionX := width - 12 - 20
			before := tester.Image().RGBAAt(actionX, secondY)
			tester.MoveTo(ui.Point{X: float32(actionX + 14), Y: float32(secondY)})
			frame = tester.Image()
			if fill := frame.RGBAAt(actionX+2, secondY); fill == before || frame.RGBAAt(actionX, secondY) != fill || frame.RGBAAt(8, secondY) != selected {
				t.Fatal("hovered row action must overlay its fill without a separate outline")
			}
			// 5. 只保留折叠组的运行对话，检查组头状态点。
			d.runningConversations = []defs.ConversationID{"remote-running"}
			d.sidebarChanged.Notify()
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
	ui.TakeTurn(t)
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
			tester.Frame()
			retry := "无法读取 Machine，重试"
			warn := "此服务器版本不支持项目，请升级"
			if tester.HasText(retry) == tc.warn || tester.HasText(warn) {
				t.Fatalf("sidebar=%v", tester.Texts())
			}
			if err := tester.Click("侧栏显示设置"); err != nil {
				t.Fatal(err)
			}
			if err := tester.Click(d.t("sidebar.servers")); err != nil {
				t.Fatal(err)
			}
			tester.Advance(time.Second)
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
	ui.TakeTurn(t)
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
			tester := ui.NewTester(func() { d.applyAppearance(); d.sidebarView() }, 320, 600)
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
	ui.TakeTurn(t)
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
			tt := ui.NewTester(func() { d.applyAppearance(); d.sidebarView() }, 300, 600)
			if tt.HasText("Reading row") != tc.want {
				t.Fatalf("sidebar=%v", tt.Texts())
			}
		})
	}
}

// TestSidebarProjectDisclosure 检查展开、收起的中间帧，并在收起后保留阅读中的会话。
func TestSidebarProjectDisclosure(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name         string
		touch, enter bool
	}{
		{"desktop already reading", false, false},
		{"touch already reading", true, false},
		{"desktop enter from new conversation", false, true},
		{"touch enter from new conversation", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = &tc.touch
			server := d.serverConnection
			location := defs.WorkLocation{ExecutorID: "local", Directory: "/work/a"}
			server.projects = []runtimeprotocol.Project{
				{Name: "Project A", ExecutorID: "local", Directory: location.Directory, LatestUpdatedAt: 20},
				{Name: "Project B", ExecutorID: "local", Directory: "/work/b", LatestUpdatedAt: 10},
			}
			reading := defs.Conversation{ID: "reading", Title: "Reading row", RootSessionID: "root", ExecutorSettings: defs.ExecutorSettings{DefaultExecutorID: "local", WorkspaceDirectories: map[string]string{"local": location.Directory}}}
			entries := []dao.ConversationListEntry{{Conversation: reading}, {Conversation: defs.Conversation{ID: "after", Title: "After row"}}}
			if !tc.enter {
				d.workspace.record = reading
				entries = append([]dao.ConversationListEntry{{Conversation: defs.Conversation{ID: "before", Title: "Before row"}}}, entries...)
			}
			server.projectPages = map[defs.WorkLocation]*sidebarConversationPage{location: {
				loaded: true, entries: entries,
			}}
			minute := time.Now()
			tt := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Gap(0)).Children(func() { d.sidebarProjectsView(func() time.Time { return minute }) })
			}, 390, 600)
			defer tt.Close()
			if tc.enter {
				// 1. 从新对话点击项目第一行，提交读取完成的首屏。
				if err := tt.Click(reading.Title); err != nil || d.opening == nil {
					t.Fatalf("打开项目内对话：%v，%v", err, tt.Texts())
				}
				page := make(chan conversationFirstPage, 1)
				page <- conversationFirstPage{}
				d.opening.firstPage = page
				d.showOpeningPage(d.opening)
				tt.Frame()
				if d.workspace.record.ID != reading.ID {
					t.Fatal("首屏未提交")
				}
			}
			y := func(label string) float32 {
				t.Helper()
				bounds, ok := tt.Find(label)
				if !ok {
					t.Fatal("找不到", label, tt.Texts())
				}
				return bounds.Y
			}
			id := func(label string) uint64 {
				for _, node := range tt.AccessAll() {
					if node.Name == label {
						return node.ID
					}
				}
				return 0
			}
			headerID, readingID := id("Project A"), id("Reading row")
			if headerID == 0 || readingID == 0 {
				t.Fatal(tt.Texts())
			}
			openY, readingY := y("Project B"), y("Reading row")
			if err := tt.Click("Project A"); err != nil {
				t.Fatal(err)
			}
			tt.Advance(48 * time.Millisecond)
			closingY := y("Project B")
			tt.Advance(time.Second)
			closedY := y("Project B")
			readingStayed := y("Reading row") == readingY
			if !(closedY < closingY && closingY < openY) || readingStayed != tc.enter || tt.HasText("Before row") || tt.HasText("After row") {
				t.Fatalf("收起过程高度 %v → %v → %v：%v", openY, closingY, closedY, tt.Texts())
			}
			closedReadingID := id("Reading row")
			if err := tt.Click("Project A"); err != nil {
				t.Fatal(err)
			}
			tt.Advance(48 * time.Millisecond)
			openingY := y("Project B")
			tt.Advance(time.Second)
			if !(closedY < openingY && openingY < openY) || y("Project B") != openY || y("Reading row") != readingY || id("Project A") != headerID || id("Reading row") != closedReadingID || !tc.enter && closedReadingID != readingID {
				t.Fatalf("展开过程高度 %v → %v → %v，组头或当前会话被替换：%v", closedY, openingY, y("Project B"), tt.Texts())
			}
			if writes := tt.OwnedWrites(); len(writes) != 0 {
				t.Errorf("侧栏在计算过程中写入信号：%v", writes)
			}
		})
	}
}

// TestSidebarProjectHeader 检查原生组头拖动、移动菜单、禁删说明和完整路径。
func TestSidebarProjectHeader(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name   string
		action func(*testing.T, *ui.Tester)
		first  string
	}{
		{"drag header", func(t *testing.T, tt *ui.Tester) {
			a, _ := tt.Find("Project A")
			b, _ := tt.Find("Project B")
			tt.Press(ui.Point{X: b.X + 40, Y: b.Y + b.H/2}, 0)
			tt.MoveTo(ui.Point{X: b.X + 48, Y: b.Y + b.H/2})
			tt.MoveTo(ui.Point{X: a.X + 40, Y: a.Y + a.H/2})
			tt.Release(ui.Point{X: a.X + 40, Y: a.Y + a.H/2})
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
			tt.MoveTo(ui.Point{X: b.X + 40, Y: b.Y + 10})
			tt.Advance(700 * time.Millisecond)
			if !tt.HasText("/work/long-parent/b") {
				t.Fatalf("path tooltip not visible: %v", tt.Texts())
			}
			if err := tt.Click("Project B"); err != nil {
				t.Fatal(err)
			}
			tt.Key(ui.Shift, ui.KeyF10)
			item, found := tt.AccessByRole(ui.RoleMenuItem, "Delete")
			if !found || !item.Disabled || tt.HasText("Archive conversations before deleting this project") {
				t.Fatalf("delete reason should not replace the menu title: %+v %v", item, tt.Texts())
			}
			tt.MoveTo(item.Bounds.Center())
			tt.Advance(700 * time.Millisecond)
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
	ui.TakeTurn(t)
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
			tester.Press(ui.Point{X: from.X + 40, Y: from.Y + from.H/2}, 0)
			tester.MoveTo(ui.Point{X: from.X + 48, Y: from.Y + from.H/2})
			tester.MoveTo(ui.Point{X: to.X + 40, Y: to.Y + to.H/2})
			tester.Release(ui.Point{X: to.X + 40, Y: to.Y + to.H/2})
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
	ui.TakeTurn(t)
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
			tester.Frame()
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
			click(d.t("sidebar.views"))
			tester.Advance(time.Second)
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
			d.sidebarChanged.Notify()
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
	ui.TakeTurn(t)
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
		want        s.CursorShape
	}{
		{"project text", "Cursor project", .40, .28, s.CursorPointer},
		{"project chevron", "Cursor project", .05, .28, s.CursorPointer},
		{"project metadata", "Local host", .50, .50, s.CursorPointer},
		{"conversation text", "Cursor conversation", .40, .50, s.CursorPointer},
		{"conversation icon", d.t("running"), .50, .50, s.CursorPointer},
		{"conversation padding", "Cursor conversation", .01, .85, s.CursorPointer},
		{"conversation action", d.t("conversation.actions"), .50, .50, s.CursorPointer},
		{"disabled pagination", d.t("sidebar.showMore"), .16, .50, s.CursorDefault},
		{"search button", d.t("search.conversations"), .50, .50, s.CursorPointer},
		{"static title after leaving", d.t("conversations"), .50, .50, s.CursorDefault},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bounds, ok := tester.Find(tc.label)
			if !ok {
				t.Fatalf("missing %q", tc.label)
			}
			tester.MoveTo(ui.Point{X: bounds.X + tc.x*bounds.W, Y: bounds.Y + tc.y*bounds.H})
			if got := tester.Cursor(); got != tc.want {
				t.Errorf("cursor at %q = %v, want %v", tc.label, got, tc.want)
			}
		})
	}
}

// TestSidebarConversationMetadata 检查标题、目录和时间在时间视图与目录视图的位置。
func TestSidebarConversationMetadata(t *testing.T) {
	ui.TakeTurn(t)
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
			tester := ui.NewTester(func() {

				d.applyAppearance()
				theme := kit.GetTheme()
				titleWidth = ui.ShapeText(title, s.Of(s.Font(theme.Typography.Font), s.FontSize(theme.Typography.BodySize)), 0).Width
				timeWidth = ui.ShapeText(timestamp, s.Of(s.Font(theme.Typography.Font), s.FontSize(theme.Typography.CaptionSize)), 0).Width
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					d.conversationRowView(d.serverConnection, func() dao.ConversationListEntry { return dao.ConversationListEntry{Conversation: conv} }, func() time.Time { return now }, tc.project, "")
				})
			}, float32(tc.width), float32(80))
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
			tester.MoveTo(ui.Point{X: 40, Y: 14})
			action, ok := tester.Find(d.t("conversation.actions"))
			if !ok || action.X < 36+titleWidth || action.Y+action.H >= stamp.Y || tester.Click(d.t("conversation.actions")) != nil || !tester.HasText(d.t("archive")) {
				t.Fatalf("time view action obstructs the title or did not open the menu: %v, %q", action, tester.Texts())
			}
		})
	}
}

// TestSidebarTimeRowRefresh 检查时间、名称和标记变化时，保留同一对话按钮和打开的菜单。
func TestSidebarTimeRowRefresh(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name, before, after string
		advance             time.Duration
		update              func(*Desktop, *defs.Conversation)
	}{
		{"minute", "just now", "1m ago", time.Minute, nil},
		{"midnight", "Today", "Yesterday", time.Minute, nil},
		{"server name", "Server before", "Server after", 0, func(d *Desktop, _ *defs.Conversation) {
			d.localServer.Name = "Server after"
			d.connectionChanged.Notify()
		}},
		{"title", "Before title", "After title", 0, func(d *Desktop, conv *defs.Conversation) { conv.Title = "After title"; d.sidebarChanged.Notify() }},
		{"running", "Unread", "Running", 0, func(d *Desktop, conv *defs.Conversation) {
			d.runningConversations = []defs.ConversationID{conv.ID}
			d.sidebarChanged.Notify()
		}},
		{"unread", "Running", "Unread", 0, func(d *Desktop, _ *defs.Conversation) { d.runningConversations = nil; d.sidebarChanged.Notify() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.preferences.Language, d.preferences.SidebarView = "en", "time"
			d.preferences.Workspace.SidebarOpen = true
			d.localServer.Name = "Server before"
			d.preferences.RemoteServers = []remoteServer{{ID: "peer", Name: "Peer"}}
			id := defs.ConversationID("refresh")
			initial := time.Unix(1_000_000, 0).In(time.Local)
			wait := time.Duration(0)
			if tc.name == "midnight" {
				midnight := time.Date(initial.Year(), initial.Month(), initial.Day()+1, 0, 0, 0, 0, time.Local)
				wait = midnight.Add(-30 * time.Second).Sub(initial)
			}
			d.timePage = &sidebarConversationPage{loaded: true, entries: []dao.ConversationListEntry{{Conversation: defs.Conversation{ID: id, Title: "Before title", UpdatedAt: initial.Add(wait).Truncate(time.Minute).UnixMilli()}}}}
			d.unreadConversations = map[defs.ConversationID]bool{id: tc.name == "unread" || tc.name == "running"}
			if tc.name == "unread" {
				d.runningConversations = []defs.ConversationID{id}
			}
			show := ui.NewSignal(wait == 0)
			tester := ui.NewTester(func() { ui.Show(show, d.view) }, 1120, 700)
			if wait != 0 {
				tester.Advance(wait)
				show.Set(true)
			}
			tester.Frame()
			rowID := func(title string) uint64 {
				for _, node := range tester.AccessAll() {
					if node.Role == ui.RoleButton && node.Name == title {
						return node.ID
					}
				}
				return 0
			}
			beforeID := rowID("Before title")
			if beforeID == 0 || !tester.HasText(tc.before) {
				t.Fatalf("initial row=%d, missing %q: %v", beforeID, tc.before, tester.Texts())
			}
			row, _ := tester.Find("Before title")
			tester.PressButton(row.Center(), 1, 1)
			tester.ReleaseButton(row.Center(), 1)
			if !tester.HasText(d.t("rename")) {
				t.Fatal("menu did not open")
			}
			if tc.update != nil {
				tc.update(d, &d.timePage.entries[0].Conversation)
			}
			tester.Advance(tc.advance)
			title := d.timePage.entries[0].Conversation.Title
			if afterID := rowID(title); beforeID != afterID {
				t.Errorf("row replaced: %d → %d", beforeID, afterID)
			}
			if !tester.HasText(tc.after) || tester.HasText(tc.before) {
				t.Errorf("want %q instead of %q: %v", tc.after, tc.before, tester.Texts())
			}
			if !tester.HasText(d.t("rename")) {
				t.Error("menu closed during row update")
			}
		})
	}
}

// TestTabletSidebarTitle 验证窄侧栏仍能显示完整标题，两个高频操作保留触控热区。
func TestTabletSidebarTitle(t *testing.T) {
	ui.TakeTurn(t)
	for _, lang := range []string{"en", "zh-CN"} {
		t.Run(lang, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(true)
			d.preferences.Language = lang
			d.preferences.Style = "floating"
			d.preferences.Workspace.SidebarWidth = 224
			openIdleConversation(d, "")
			tt := ui.NewTester(d.view, 1194, 834)
			defer tt.Close()
			tt.Frame()
			theme := d.getAppearance(false)
			label := d.t("conversations")
			width := ui.ShapeText(label, s.Of(s.Font(theme.Typography.Font), s.FontSize(theme.Typography.BodySize)), 0).Width
			title, ok := tt.Find(label)
			search, _ := tt.Find(d.t("search.conversations"))
			if !ok || title.W < width || title.X+title.W > search.X || search.W < 36 {
				t.Fatalf("title=%v need=%v search=%v", title, width, search)
			}
		})
	}
}

// TestTouchConversationMenu 验证未选中条目的操作可直接点按且不切换对话。
func TestTouchConversationMenu(t *testing.T) {
	ui.TakeTurn(t)
	for _, width := range []float32{260, 320} {
		for _, project := range []bool{true, false} {
			d := testDesktop()
			d.mobilePlatform = new(true)
			entry := dao.ConversationListEntry{Conversation: defs.Conversation{ID: "other", Title: "项目导航与列表交互 Review extended title", UpdatedAt: time.Now().UnixMilli()}}
			tt := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill)).Children(func() {
					d.conversationRowView(d.serverConnection, func() dao.ConversationListEntry { return entry }, time.Now, project, "")
				})
			}, width, 440)
			row, _ := tt.Find(entry.Conversation.Title)
			action, _ := tt.Find(d.t("conversation.actions"))
			if row.H < 44 || !project && row.H != 56 || action.H < 44 || action.Y < row.Y || action.Y+action.H > row.Y+row.H {
				t.Fatal(width, row, action)
			}
			if err := tt.Click(d.t("conversation.actions")); err != nil || !tt.HasText(d.t("rename")) || d.opening != nil {
				t.Fatal(err, tt.Texts())
			}
			tt.Close()
		}
	}
}

// TestTouchDisplayMenu 从侧栏标题打开分组选择，当前视图、来源与可见服务器均打勾。
func TestTouchDisplayMenu(t *testing.T) {
	ui.TakeTurn(t)
	for _, view := range []string{"directory", "time"} {
		t.Run(view, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(true)
			d.preferences.SidebarView = view
			d.preferences.ProjectManualOrder = []string{"project"}
			d.preferences.RemoteServers = []remoteServer{{ID: "other", Name: "工作室", URL: "wss://other.example"}}
			d.preferences.HiddenServers = []string{"other"}
			tt := ui.NewTester(func() { d.applyAppearance(); d.touchSidebarHeader() }, 390, 844)
			defer tt.Close()
			r, _ := tt.Find(d.t("conversations"))
			tt.FingerDown(r.Center())
			tt.FingerUp(r.Center())
			tt.Advance(time.Second)
			for _, key := range []string{"sidebar.views", "sidebar.sources", "sidebar.servers", "archive.show"} {
				if !tt.HasText(d.t(key)) {
					t.Fatal(tt.Texts())
				}
			}
			tap := func(key string) {
				t.Helper()
				r, ok := tt.Find(d.t(key))
				if !ok {
					t.Fatal(key, tt.Texts())
				}
				tt.FingerDown(r.Center())
				tt.FingerUp(r.Center())
				tt.Advance(time.Second)
			}
			// 1. 同一菜单中连续切换视图、来源，再恢复排序。
			for _, filter := range []struct {
				group   string
				choices []string
			}{
				{"sidebar.views", []string{"sidebar.view.time", "sidebar.view.directory"}},
				{"sidebar.sources", []string{"sidebar.source.local", "sidebar.source.world", "sidebar.source.all"}},
			} {
				tap(filter.group)
				for _, choice := range filter.choices {
					item, ok := tt.AccessByRole(ui.RoleMenuItem, d.t(choice))
					if !ok {
						t.Fatal(choice, tt.Texts())
					}
					tt.FingerDown(item.Bounds.Center())
					tt.FingerUp(item.Bounds.Center())
					tt.Advance(time.Second)
					if n, ok := tt.AccessByRole(ui.RoleMenuItem, d.t(choice)); !ok || !n.Checked {
						t.Fatal(choice, tt.Texts())
					}
				}
				tt.Key(0, ui.KeyEscape)
				tt.Advance(time.Second)
			}
			tap("sidebar.order.reset")
			if n, ok := tt.AccessNamed(d.t("sidebar.order.reset")); !ok || !n.Disabled || len(d.preferences.ProjectManualOrder) != 0 {
				t.Fatal(tt.Texts())
			}
			// 2. 归档和服务器可见性继续在原菜单内调整。
			tap("archive.show")
			if n, ok := tt.AccessNamed(d.t("archive.show")); !ok || !n.Checked || !d.archived {
				t.Fatal(tt.Texts())
			}
			tap("sidebar.servers")
			for _, checked := range []bool{true, false} {
				r, ok := tt.Find("工作室")
				if !ok {
					t.Fatal(tt.Texts())
				}
				tt.FingerDown(r.Center())
				tt.FingerUp(r.Center())
				tt.Advance(time.Second)
				n, ok := tt.AccessNamed("工作室")
				if !ok || n.Checked != checked {
					t.Fatal(checked, n, tt.Texts())
				}
			}
			if n, ok := tt.AccessNamed(d.t("server.local")); !ok || !n.Disabled || !tt.HasText(d.t("server.keepOne")) {
				t.Fatal(n, tt.Texts())
			}
		})
	}
}

// TestSidebarTouchMenuFocus 验证长按和操作按钮打开的菜单关闭后不进入消息编辑。
func TestSidebarTouchMenuFocus(t *testing.T) {
	ui.TakeTurn(t)
	for _, action := range []string{"long-press", "button"} {
		t.Run(action, func(t *testing.T) {
			// 1. 从侧栏对话行打开操作菜单。
			d := testDesktop()
			d.mobilePlatform = new(true)
			openIdleConversation(d, "")
			d.preferences.SidebarView = "time"
			d.workspace.record.Title = "主对话"
			d.timePage = &sidebarConversationPage{loaded: true, entries: []dao.ConversationListEntry{{Conversation: d.workspace.record}}}
			tt := ui.NewTester(d.view, 390, 844)
			defer tt.Close()
			tt.SetInsets(40, 0, 24, 0)
			tapTouchControl(t, tt, d.t("toggle.sidebar"))
			if action == "long-press" {
				row, ok := tt.AccessNamed(d.workspace.record.Title)
				if !ok {
					t.Fatal(tt.Texts())
				}
				tt.FingerDown(row.Bounds.Center())
				tt.Advance(time.Second)
				tt.FingerUp(row.Bounds.Center())
				tt.Advance(time.Second)
			} else {
				button, ok := tt.Find(d.t("conversation.actions"))
				if !ok {
					t.Fatal(tt.Texts())
				}
				tt.FingerDown(button.Center())
				tt.FingerUp(button.Center())
				tt.Advance(time.Second)
			}
			if !tt.HasText(d.t("rename")) {
				t.Fatal("未打开操作菜单", tt.Texts())
			}
			// 2. Esc 只关闭菜单，不离开侧栏。
			tt.Key(0, ui.KeyEscape)
			tt.Advance(time.Second)
			if active, _ := tt.TextInputActive(); active || tt.HasText(d.t("rename")) || !tt.HasText(d.t("search.conversations")) {
				t.Fatal("菜单关闭后焦点或侧栏错误", tt.Texts())
			}
		})
	}
}

// TestResidentSidebarPopups 检查预挂的触控侧栏仍可打开菜单、对话框和搜索。
func TestResidentSidebarPopups(t *testing.T) {
	ui.TakeTurn(t)
	for _, mode := range []string{"menu", "rename", "search"} {
		t.Run(mode, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(true)
			d.preferences.SidebarView = "time"
			d.serverConnection.timePage = &sidebarConversationPage{loaded: true, entries: []dao.ConversationListEntry{{Conversation: defs.Conversation{ID: "other", Title: "Resident conversation", UpdatedAt: time.Now().UnixMilli()}}}}
			tt := ui.NewTester(d.view, 390, 844)
			defer tt.Close()
			tt.SetInsets(40, 0, 24, 0)
			tt.Advance(time.Second)
			tap := func(label string) {
				t.Helper()
				bounds, ok := tt.Find(label)
				if !ok {
					t.Fatalf("找不到 %q：%v", label, tt.Texts())
				}
				tt.FingerDown(bounds.Center())
				tt.FingerUp(bounds.Center())
				tt.Advance(time.Second)
			}
			tap(d.t("toggle.sidebar"))
			if mode == "search" {
				tap(d.t("search.conversations"))
				if !d.sidebarSearchOpen {
					t.Fatal("搜索未打开")
				}
			} else {
				tap(d.t("conversation.actions"))
				if !tt.HasText(d.t("rename")) {
					t.Fatal("菜单未显示", tt.Texts())
				}
				if mode == "rename" {
					tap(d.t("rename"))
					if !tt.HasExactText("Cancel") {
						t.Fatal("重命名框未显示", tt.Texts())
					}
				}
			}
			tt.Key(0, ui.KeyEscape)
			tt.Advance(time.Second)
			if d.sidebarSearchOpen || !tt.HasText("Resident conversation") || tt.HasExactText("Cancel") || tt.HasText(d.t("rename")) {
				t.Fatal("关闭弹层时未返回侧栏", tt.Texts())
			}
			tt.Key(0, ui.KeyEscape)
			tt.Advance(time.Second)
			if tt.HasText("Resident conversation") {
				t.Fatal("第二次 Escape 未关闭侧栏")
			}
		})
	}
}
