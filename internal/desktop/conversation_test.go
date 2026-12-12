package desktop

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/dao"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// TestWorkLocationPopoverShadow 检查新对话的工作位置表单只在浮出后绘制预设阴影。
func TestWorkLocationPopoverShadow(t *testing.T) {
	for _, preset := range []struct {
		style  string
		shadow bool
	}{{"workbench", false}, {"sharp", false}, {"floating", true}} {
		t.Run(preset.style, func(t *testing.T) {
			theme, _ := kit.BuildTheme(preset.style, "one", false)
			for _, show := range []bool{true, false} {
				d := testDesktop()
				d.workLocationPopoverOpen = show
				tester := ui.NewTester(func(c *ui.Context) {
					kit.ApplyTheme(c, theme)
					ui.Column(c).Fill().Padding(32).Justify(ui.End).Background(theme.Colors.Panel).Children(func() {
						composer := ui.Row(c).Height(48)
						composer.Children(func() {
							trigger := kit.Button(c, "Work location")
							d.newConversationPopover(c, trigger, composer)
						})
					})
				}, 480, 280)
				field, found := tester.Find(d.t("executor"))
				if found != show {
					t.Fatalf("work location executor visible=%t, want %t", found, show)
				}
				if !show {
					continue
				}
				frame := tester.Image()
				x, y := int(field.X)-8, int(field.Y+field.H/2)
				if near, far := frame.RGBAAt(x, y), frame.RGBAAt(x-32, y); (near != far) != preset.shadow {
					t.Fatalf("work location shadow=%t near form: %v vs %v, field=%v", preset.shadow, near, far, field)
				}
			}
		})
	}
}

// TestModelPickerSearch 检查模型搜索仅在弹层内出现，并可按服务或显示名选择真实值。
func TestModelPickerSearch(t *testing.T) {
	// 1. 从真实工作台打开搜索，保留筛选后的模型值而不是显示名。
	for _, query := range []string{"second/model", "Second model"} {
		t.Run(query, func(t *testing.T) {
			d := testDesktop()
			d.getSelectedSessionTab().composer.models.Models = []*defs.ModelDefinition{{Ref: defs.ModelRef{ProviderID: "first", ModelID: "model"}, DisplayName: "First model"}, {Ref: defs.ModelRef{ProviderID: "second", ModelID: "model"}, DisplayName: "Second model"}}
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
			d.getSelectedSessionTab().composer.models.Models = []*defs.ModelDefinition{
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
	now := time.Now()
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
			tester := ui.NewTester(func(c *ui.Context) { d.applyAppearance(c); ui.Column(c).Fill().Children(func() { d.sidebarView(c) }) }, 320, 600)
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
	// 1. 先画普通已读对话，再在同一行切换来源和状态。
	d := testDesktop()
	d.workspace.record.ID = "c1"
	now := time.Now()
	conv := defs.Conversation{ID: "c1", Title: "A conversation", Source: defs.ConversationSourceLocal, UpdatedAt: now.UnixMilli()}
	tester := ui.NewTester(func(c *ui.Context) {
		d.applyAppearance(c)
		ui.Column(c).Fill().Children(func() {
			d.conversationRowView(c, d.serverConnection, dao.ConversationListEntry{Conversation: conv}, now, false, "")
		})
	}, 320, 80)
	tester.SetLocale("en")
	tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	if action, ok := tester.Find(d.t("conversation.actions")); !ok || math.Abs(float64(action.X+action.W-308)) > 1 || action.W != 20 || action.H != 20 {
		t.Fatalf("conversation action must be 20 square, ending at x=308: %+v", action)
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
		{"read world", defs.ConversationSourceWorld, false, false, d.t("sidebar.source.world"), 14},
		{"read local", defs.ConversationSourceLocal, false, false, "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conv.Source = tc.source
			d.runningConversations = nil
			if tc.running {
				d.runningConversations = []defs.ConversationID{conv.ID}
			}
			d.unreadConversations[conv.ID] = tc.unread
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
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				theme = kit.GetTheme(c)
				ui.Column(c).Fill().Background(theme.Colors.Panel).Children(func() { d.sidebarView(c) })
			}, 380, 160)
			row, ok := tester.Find(conv.Title)
			if !ok || row.H != 48 {
				t.Fatalf("time row must be 48 pt high: %+v", row)
			}
			// 2. 选中与未选中标题均以 14 px、常规字重绘制。
			color := theme.Colors.Muted
			if tc.selected {
				color = theme.Colors.Text
			}
			assertSidebarTextRendering(t, tester.Image(), int(row.Y), 28, 36, conv.Title, theme.Typography.Font, color, 14, 20, 400)
		})
	}
}

// TestConversationHeaderTitle 检查对话标题字形、窄窗口截断提示和右侧菜单对齐。
func TestConversationHeaderTitle(t *testing.T) {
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
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				theme = kit.GetTheme(c)
				d.conversationView(c)
			}, tc.width, 360)
			title, shown := tester.Find(tc.title)
			menu, menuShown := tester.Find(d.t("conversation.actions"))
			// 面包屑热区左右各留 8pt，文字在热区内缩进 4pt。
			if !shown || !menuShown || title.X != 8 || title.Y+title.H/2 != theme.Metrics.TabBarHeight+theme.Metrics.PaneToolbarHeight/2 || menu.Y+menu.H/2 != theme.Metrics.TabBarHeight+theme.Metrics.PaneToolbarHeight/2 || menu.X+menu.W != float32(tc.width-8) || title.X+title.W > menu.X-4 {
				t.Fatalf("标题和菜单应在同一条居中线上，且不互相覆盖：标题 %+v，菜单 %+v", title, menu)
			}
			assertSidebarTextRendering(t, tester.Image(), int(title.Y), int(title.H), 12, tc.title, theme.Typography.Font, theme.Colors.Muted, 14, 20, 400)
			tester.Move(title.X+10, title.Y+title.H/2)
			tester.Advance(650 * time.Millisecond)
			if full := tester.HasText(tc.title + "\n"); full != tc.truncated || !tester.HasText(d.t("rename.conversation")) {
				t.Fatalf("仅在截断时提示完整标题，截断=%v，提示=%q", tc.truncated, tester.Texts())
			}
		})
	}
}

// assertSidebarTextRendering 将实际字形与指定字号和字重的参考字形比较。
func assertSidebarTextRendering(t *testing.T, frame *image.RGBA, top, rowHeight, left int, text, font string, color ui.Color, size, lineHeight float32, weight int) {
	t.Helper()
	// 1. 在原位置绘制参考字形，使用实际行背景。
	bg := frame.RGBAAt(left-3, top+rowHeight/2)
	want := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Background(ui.RGB(bg.R, bg.G, bg.B)).Padding(float32(top), 0, 0, 0).Children(func() {
			ui.Row(c).Height(float32(rowHeight)).AlignItems(ui.Center).Padding(0, 0, 0, float32(left)).Children(func() {
				ui.Text(c, text).SingleLine().Font(font).FontSize(size).FixedLineHeight(lineHeight).FontWeight(weight).TextColor(color)
			})
		})
	}, frame.Bounds().Dx(), frame.Bounds().Dy()).Image()
	// 2. 比较文字起点和前部字形，不把同行的后续信息算入。
	for y := top; y < top+rowHeight; y++ {
		for x := left - 2; x < left+56; x++ {
			if frame.RGBAAt(x, y) != want.RGBAAt(x, y) {
				t.Fatalf("%q must start at x=%d and render at %.0f px, weight %d, pixel differs at (%d,%d)", text, left, size, weight, x, y)
			}
		}
	}
}

// TestSidebarLoadingHint 检查「加载中…」只在列表还没有内容时出现，刷新和翻页保留旧列表且不插提示行。
func TestSidebarLoadingHint(t *testing.T) {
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
			tester := ui.NewTester(func(c *ui.Context) { d.applyAppearance(c); ui.Column(c).Fill().Children(func() { d.sidebarView(c) }) }, 320, 600)
			tester.SetLocale("zh-Hans")
			if tester.HasText("加载中…") != tt.want {
				t.Fatalf("loading hint = %v, texts %q", !tt.want, tester.Texts())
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
			if got := buildMarkdownExport("T", "U", "A", tt.items); got != tt.want {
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
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				d.conversationRowView(c, d.serverConnection, dao.ConversationListEntry{Conversation: conv}, now, false, "")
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
		tester = ui.NewTester(func(c *ui.Context) { d.applyAppearance(c); d.sessionCrumbsView(d.getSelectedSessionTab(), c) }, 640, 100)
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
			d.getSelectedSessionTab().composer.modelsLoaded = tt.modelsLoaded
			d.getSelectedSessionTab().composer.models = runtime.ModelList{Models: []*defs.ModelDefinition{{Ref: defs.ModelRef{ProviderID: "p", ModelID: "m"}}}}
			tester := ui.NewTester(d.view, tt.width, 820)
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
		d.getSelectedSessionTab().composer.modelsLoaded = true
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
		if d.page != "providers" || !tester.HasText("从预设填充") || !tester.HasText("Provider ID") {
			t.Fatalf("onboarding did not open the provider form: %q", tester.Texts())
		}
	})
}

// TestSendWithoutModel 检查没有模型时发送失败：提示是中文「还没有模型服务」，旁边有同一个「添加模型服务」入口。
func TestSendWithoutModel(t *testing.T) {
	d := testDesktop()
	d.getSelectedSessionTab().composer.modelsLoaded = true
	d.getSelectedSessionTab().composer.models = runtime.ModelList{Models: []*defs.ModelDefinition{{Ref: defs.ModelRef{ProviderID: "p", ModelID: "m"}}}}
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
			before, _ := tt.Find(title)
			d.handleProjectWriteResult(d.serverConnection, location, tc.err)
			tt.Frame()
			if !d.confirmOpen || !tt.HasText(tc.want) {
				t.Fatalf("dialog=%v texts=%v", d.confirmOpen, tt.Texts())
			}
			if tc.kind == "delete-project" {
				panel, ok := tt.Find(title)
				message, hasMessage := tt.Find(tc.want)
				confirm, hasConfirm := tt.Find(d.t("delete"))
				theme := kit.OneLight()
				// 错误出现后才插入正文及上下内边距；弹窗宽度不变，文字在按钮上方完整显示。
				bodyPadding := theme.Space(3) + theme.Space(2)
				if !ok || !hasMessage || !hasConfirm || panel.W == 0 || panel.W != before.W ||
					message.X < panel.X || message.X+message.W > panel.X+panel.W || message.Y < panel.Y || message.Y+message.H > confirm.Y ||
					panel.H != before.H+message.H+bodyPadding+1 {
					t.Fatalf("delete message must fit above the buttons within the same dialog width: before=%+v panel=%+v message=%+v confirm=%+v", before, panel, message, confirm)
				}
			}
		})
	}
}

// TestConversationSwitchWithLatency 驱动原生工作台和真实 RPC 客户端连续切换对话。
func TestConversationSwitchWithLatency(t *testing.T) {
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
			if !wait(5*time.Second, func() bool { return view.HasText("Displayed history") }) {
				t.Fatal("initial history did not render")
			}
			old := []context.Context{open("Abandoned1")}
			for _, id := range []defs.ConversationID{"Abandoned2", "Abandoned3", "Abandoned4"} {
				wait(410*time.Millisecond, func() bool { return false })
				old = append(old, open(id))
			}
			wait(410*time.Millisecond, func() bool { return false })
			start := time.Now()
			open("Final")
			view.Frame()
			loading := view.HasText(d.t("loading.history"))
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
			if !loading {
				t.Error("history loading was not visible after switching")
			}
		})
	}
}

// openingPageClient 用可控的真实分页响应驱动窗口的异步首屏读取。
type openingPageClient struct {
	runtimeclient.Client
	history  <-chan struct{}
	modelErr error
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
func (c *openingPageClient) ListModels(context.Context, *runtime.ListModelsRequest) (runtime.ModelList, error) {
	return runtime.ModelList{}, c.modelErr
}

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
	server.client, d.window = &openingPageClient{Client: &sidebarReleaseClient{}}, &mygo.Window{}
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
	tester := ui.NewTester(d.view, 1280, 820)
	if d.opening != nil || !tester.HasText(string(conv.ID)+" history") {
		t.Fatalf("first page not visible: %s", tester.Texts())
	}
}

// TestOpeningConversation 检查异步打开、迟到的同目标快照、首屏降级和订阅期间收到的条目。
func TestOpeningConversation(t *testing.T) {
	for _, tc := range []struct {
		name                               string
		replace, modelFailure, openFailure bool
	}{
		{name: "history and live updates"}, {name: "only last open commits", replace: true}, {name: "model failure still shows history", modelFailure: true}, {name: "open failure retains previous page", openFailure: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			openIdleConversation(d, "")
			d.workspace.record.Title = "Displayed A"
			d.window = &mygo.Window{}
			history := make(chan struct{})
			client := &openingPageClient{history: history}
			if tc.modelFailure {
				client.modelErr = fmt.Errorf("model catalog unavailable")
			}
			d.client = client
			d.getSelectedSessionTab().readingCtx = t.Context()
			d.preferences.Language = "en"
			tt := ui.NewTester(d.view, 1280, 820)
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
			if tc.openFailure {
				d.handleReadingFailed(b, fmt.Errorf("offline"))
				tt.Frame()
				if !tt.HasText("Displayed A") || !tt.HasText("Retry") {
					t.Fatal(tt.Texts())
				}
				if err := tt.Click("Retry"); err != nil {
					t.Fatal(err)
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
			if tt.HasText("live") || !tt.HasText("Displayed A") {
				t.Fatal("partial destination became visible")
			}
			close(history)
			d.tasks.Wait()
			tt.Frame()
			if d.opening != nil || d.getSelectedSessionTab().getReadingTarget() != target || len(d.getSelectedSessionTab().items) != 2 || d.getSelectedSessionTab().items[0].Ordinal != 1 || !tt.HasText("B history") || !tt.HasText("live") || d.getSelectedSessionTab().composer.modelsLoaded == tc.modelFailure {
				t.Fatalf("wrong committed first page: %s", tt.Texts())
			}
		})
	}
}

// sessionFooterFixture 分别提供根 Agent 和正在阅读的子 Agent 的模型及用量。
func sessionFooterFixture(kind string) *Desktop {
	d := testDesktop()
	openIdleConversation(d, "")
	d.preferences.Language = "en"
	d.getSelectedSessionTab().composer.modelsLoaded = true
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
	d.workspace.getRootSessionTab().composer.models = runtime.ModelList{Models: []*defs.ModelDefinition{{Ref: ref, DisplayName: name, ReasoningEfforts: []string{"low", "high"}}}}
	return d
}

// TestSessionFooter 检查只有主会话能调整输入区的模型和参数。
func TestSessionFooter(t *testing.T) {
	for _, kind := range []string{"idle", "running", "acp", "root", "unknown", "detached"} {
		t.Run(kind, func(t *testing.T) {
			d := sessionFooterFixture(kind)
			if kind == "detached" {
				d.workspace.sessionInfos[1].Session.DetachedConversationID = "new"
			}
			tt := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Children(func() { d.conversationView(c) })
			}, 820, 360)
			child := kind != "root"
			if tt.HasText(d.t("add.files")) == child || tt.HasText(d.t("workspace")) == child || tt.HasText(d.t("send")) == child || tt.HasText(d.t("compact.context")) || tt.HasText(d.t("stop")) {
				t.Fatal(tt.Texts())
			}
			if child {
				for _, label := range []string{"model", "context.usage", "message.input", "more"} {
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
			tt := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Children(func() { d.conversationView(c) })
			}, 900, 360)
			if !tt.HasText("sonnet") || tt.HasText("/sonnet") || !tt.HasText(tc.value) || !tt.HasText(d.t("context.usage")) {
				t.Fatal(tt.Texts())
			}
		})
	}
}

// TestComposerContextUsageButton 检查用量按钮的常态底色、悬停反馈和详情弹层。
func TestComposerContextUsageButton(t *testing.T) {
	for _, tt := range []struct{ style, palette string }{{"workbench", "one"}, {"floating", "crimson"}, {"floating", "neutral"}, {"floating", "catppuccin"}} {
		t.Run(tt.style+"/"+tt.palette, func(t *testing.T) {
			d := sessionFooterFixture("root")
			d.preferences.Style, d.preferences.Palette = tt.style, tt.palette
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Children(func() { d.conversationView(c) })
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
			tester.Move(ring.X+ring.W/2, float32(y))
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
			switch state {
			case "first open":
				d.workspace = newDesktopConversation(readingTarget{server: d.serverConnection}, defs.Conversation{})
				d.opening = &conversationOpening{tab: newDesktopConversation(readingTarget{server: d.serverConnection, ConversationID: "next"}, defs.Conversation{}).getRootSessionTab()}
				d.getSelectedSessionTab().historyLoading = false
			case "restore":
				d.getSelectedSessionTab().historyLoading = false
				d.getSelectedSessionTab().historyRestoring = true
				label = d.t("restoring.external.history")
			case "retry":
				d.getSelectedSessionTab().historyLoading = false
				d.getSelectedSessionTab().historyError = fmt.Errorf("page unavailable")
				label = "Retry"
			}
			tt := ui.NewTester(func(c *ui.Context) { d.applyAppearance(c); d.conversationView(c) }, 1000, 600)
			r, ok := tt.Find(label)
			if !ok {
				t.Fatal(tt.Texts())
			}
			if !paged {
				if x, y := r.X+r.W/2, r.Y+r.H/2; math.Abs(float64(x-500)) > 16 || y < 230 || y > 310 {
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
				center = (reason.X + r.X + r.W) / 2
			}
			first, ok := tt.Find("Visible message")
			if !ok || r.Y+r.H > first.Y-8 || math.Abs(float64(center-(first.X+first.W/2))) > 1 {
				t.Fatalf("status %+v; first message %+v", r, first)
			}
		})
	}
}
