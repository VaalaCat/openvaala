package app

import (
	"strconv"
	"strings"
	"testing"
	"time"

	kit "github.com/VaalaCat/mygo-kit"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
)

// TestReferenceChipCornersAndPopover 检查引用芯片、评论输入框及打开预览后的阴影。
func TestReferenceChipCornersAndPopover(t *testing.T) {
	ui.TakeTurn(t)
	for _, tt := range []struct {
		style, palette string
		rounded        bool
		shadow         bool
	}{{"workbench", "one", true, false}, {"sharp", "one", false, false}, {"floating", "neutral", true, true}} {
		t.Run(tt.style+"/"+tt.palette, func(t *testing.T) {
			const excerpt = "Review part of this reply."
			theme, _ := kit.BuildTheme(tt.style, tt.palette, false)
			d := testDesktop()
			part := &defs.Content{Kind: defs.ContentReference, Reference: &defs.ReferenceContent{Source: defs.ReferenceSource{Kind: "reply"}, Excerpt: excerpt}}
			draft := &conversationDraft{Content: []*defs.Content{part}}
			tester := ui.NewTester(func() {
				kit.ApplyTheme(theme)
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(32), s.Justify(s.End), s.Background(theme.Colors.Panel)).Children(func() {
					d.referenceChip(d.getSelectedSessionTab(), part, draft)
				})
			}, 480, 280)
			if chip, ok := tester.Find("Review part of t…"); !ok || chip.H != 40 {
				t.Fatal(chip)
			}
			if err := tester.Click("Review part of t…"); err != nil {
				t.Fatal(err)
			}
			tester.Advance(time.Second)
			comment, found := tester.Find(d.t("reference.comment"))
			if !found || !tester.HasText(excerpt) {
				t.Fatal("missing reference preview or comment")
			}
			if comment.W <= 0 || comment.X < 0 || comment.X+comment.W > 480 {
				t.Fatal(comment)
			}
		})
	}
}

// TestReplyReferenceWhitespace 只有卡片标题折叠空白；展开后的摘录保留原文。
func TestReplyReferenceWhitespace(t *testing.T) {
	ui.TakeTurn(t)
	const excerpt = "Select    these words for the review."
	const title = "Select these wor…"
	d := testDesktop()
	part := &defs.Content{Kind: defs.ContentReference, Reference: &defs.ReferenceContent{Source: defs.ReferenceSource{Kind: "reply"}, Excerpt: excerpt}}
	draft := &conversationDraft{Content: []*defs.Content{part}}
	view := ui.NewTester(func() {
		d.applyAppearance()
		d.referenceChip(d.getSelectedSessionTab(), part, draft)
	}, 500, 200)
	if err := view.Click(title); err != nil {
		t.Fatal(err)
	}
	if _, found := view.Find(excerpt); !found {
		t.Fatalf("missing original excerpt: %q", view.Texts())
	}
}

// TestFileReferenceRanges 从未保存的真实编辑器缓冲区提取整行及来源，而不是按屏幕折行切字符串。
func TestFileReferenceRanges(t *testing.T) {
	for _, tt := range []struct {
		name        string
		a, z        int
		excerpt     string
		first, last int
	}{{"ends at next line", 1, 4, "foo", 1, 1}, {"reverse", 9, 2, "foo\n中文", 1, 2}, {"no selection", 0, 0, "", 0, 0}} {
		t.Run(tt.name, func(t *testing.T) {
			f := fileTab{fileDocument: &fileDocument{}, location: defs.FileLocation{ConversationID: "c", SessionID: "child", Path: "a #.go"}}
			f.acceptDisk(runtime.ReadFileResult{Content: "foo\n中文\n", ExecutorID: "remote", Cwd: "/repo"})
			f.state.Select(tt.a, tt.z)
			loc := f.location
			loc.ExecutorID = f.disk.ExecutorID
			refs := fileReferences(loc, f.disk.Cwd, "worktree", selectedBufferRanges(f.state.Buffer, f.state.Selections()))
			if tt.first == 0 {
				if len(refs) != 0 {
					t.Fatal(refs)
				}
				return
			}
			if len(refs) != 1 || refs[0].Excerpt != tt.excerpt || refs[0].Source.StartLine != tt.first || refs[0].Source.EndLine != tt.last || !strings.Contains(refs[0].Source.URI, "a%20%23.go#L") || refs[0].Source.Location.SessionID != "child" || refs[0].Source.Location.ExecutorID != "remote" {
				t.Fatalf("%+v", refs)
			}
		})
	}
}

// TestBrowserReferenceChip 检查草稿评论、只读历史与来源标签。
func TestBrowserReferenceChip(t *testing.T) {
	ui.TakeTurn(t)
	for _, scenario := range []string{"edit", "history", "narrow-history", "mobile-history", "new", "reuse"} {
		t.Run(scenario, func(t *testing.T) {
			// 1. 草稿与历史共用元素卡片。
			d := testDesktop()
			d.mobilePlatform = new(scenario == "mobile-history")
			openIdleConversation(d, "")
			w := d.workspace
			tab := w.getRootSessionTab()
			pane := w.selectedPane
			draft := &conversationDraft{}
			loc := &defs.BrowserElementLocation{ExecutorID: "local", SessionName: "shared", Selector: "main > button#save", Component: "ProjectSettings"}
			ref := &defs.ReferenceContent{Source: defs.ReferenceSource{Kind: "browser_element", URI: "http://localhost/settings", BrowserElement: loc}, Excerpt: "Save changes"}
			history := strings.HasSuffix(scenario, "history")
			if history {
				ref.Comment = "Please review"
			}
			part := &defs.Content{Kind: defs.ContentReference, Reference: ref}
			draft.Content = append(draft.Content, part)
			if scenario == "reuse" {
				w.openBrowser(pane, "local", "shared")
				pane.getSelectedTab().(*browserTab).address.Set("http://localhost/other")
				w.selectTab(pane, 0)
			}
			theme, _ := kit.BuildTheme("floating", "neutral", false, kit.ThemeOptions{Touch: d.isTouchPlatform()})
			width := float32(560)
			if scenario == "narrow-history" {
				width = 430
			}
			tt := ui.NewTester(func() {
				kit.ApplyTheme(theme)
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16), s.Justify(s.End)).Children(func() {
					if history {
						d.referenceChips(tab, draft.Content, nil)
					} else {
						d.referenceChip(tab, draft.Content[0], draft)
					}
				})
			}, width, 360)
			click := func(label string) {
				t.Helper()
				if err := tt.Click(label); err != nil {
					t.Fatal(err)
				}
				tt.Frame()
			}
			click("ProjectSettings「Save changes」")
			// 2. 只允许编辑未发送的评论。
			switch scenario {
			case "history", "narrow-history", "mobile-history":
				tt.Advance(time.Second)
				jump := "reference.jump"
				if scenario == "history" {
					jump = "browser.source"
				}
				if tt.HasText(d.t("reference.comment")) || !tt.HasText("ProjectSettings") || !tt.HasText(ref.Comment) || !tt.HasText(d.t(jump)) {
					t.Fatal(tt.Texts())
				}
			case "new", "reuse":
				click(d.t("browser.source"))
				opened, ok := pane.getSelectedTab().(*browserTab)
				if !ok || len(pane.tabs) != 2 || opened.sessionName != "shared" || scenario == "reuse" && opened.address.Peek() != "http://localhost/other" {
					t.Fatal("浏览器来源跳转错误")
				}
			case "edit":
				click(d.t("reference.comment"))
				tt.Type("右对齐")
				tt.Frame()
				if draft.Content[0].Reference.Comment != "右对齐" {
					t.Fatal("评论未保存")
				}
			}
		})
	}
}

// TestReferenceKeyboardContinuity 键盘上移和连续草稿通知不应替换评论编辑器。
func TestReferenceKeyboardContinuity(t *testing.T) {
	ui.TakeTurn(t)
	for _, width := range []float32{390, 430, 840, 1024} {
		t.Run(strconv.Itoa(int(width)), func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(width == 390 || width == 1024)
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			draft := &conversationDraft{Content: []*defs.Content{{Kind: defs.ContentReference, Reference: &defs.ReferenceContent{Excerpt: "引用内容"}}}}
			tab.composer.draft = draft
			tt := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(d.conversationView)
			}, width, 844)
			defer tt.Close()
			tt.Advance(time.Second)
			label := d.t("reference.comment")
			for _, key := range []string{"引用内容", label} {
				if err := tt.Click(key); err != nil {
					t.Fatal(err, tt.Texts())
				}
				tt.Advance(time.Second)
			}
			tt.Type("review")
			for i := range 20 {
				if d.isTouchPlatform() {
					tt.SetInsets(0, 0, float32(i+1)*15, 0)
				} else {
					tt.Resize(width, 844-float32(i+1)*15)
				}
				notifyWorkspaceActivity(d, i)
				tt.Advance(30 * time.Millisecond)
				r, ok := tt.Find(label)
				if !ok || !tt.Focused(label) || r.Y+r.H > 844-float32(i+1)*15 {
					t.Fatal(i, r, tt.Texts())
				}
			}
			tt.Type("ed")
			if d.isTouchPlatform() {
				if draft.Content[len(draft.Content)-1].Reference.Comment != "" {
					t.Fatal("未确认便保存了评论")
				}
				if err := tt.Click(d.t("reference.confirm")); err != nil {
					t.Fatal(err)
				}
				tt.Advance(time.Second)
				if active, _ := tt.TextInputActive(); active || tt.Focused(d.t("message")) {
					t.Fatal("触控确认引用后不应弹出键盘", tt.Texts())
				}
			}
			if draft.Content[len(draft.Content)-1].Reference.Comment != "reviewed" {
				t.Fatal(draft.Content[len(draft.Content)-1].Reference.Comment)
			}
		})
	}
}

// TestReferenceCommentAlignment 检查短评论与确认按钮居中，多行编辑时确认按钮贴底。
func TestReferenceCommentAlignment(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct{ name, text string }{
		{"single line", "Comment"},
		{"three lines", "First line\nSecond line\nThird line"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			state := referenceActionState{comment: tc.text}
			tt := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Children(func() {
					source := ui.Box()
					d.referenceComment(source, &state, 300, true, nil, func() {}, func() {}, nil)
				})
			}, 390, 200)
			defer tt.Close()
			input, foundInput := tt.Find(d.t("reference.comment"))
			button, foundButton := tt.Find(d.t("reference.confirm"))
			if !foundInput || !foundButton {
				t.Fatal(tt.Texts())
			}
			if tc.name == "single line" {
				if input.Center().Y != button.Center().Y {
					t.Fatalf("输入框与确认按钮应垂直居中：%+v / %+v", input, button)
				}
			} else if input.H <= button.H || input.Y+input.H != button.Y+button.H {
				t.Fatalf("确认按钮应与多行输入底边对齐：%+v / %+v", input, button)
			}
		})
	}
}

// TestReplyCommentContinuity 历史回复的选区被流式刷新替换后，仍可继续输入并确认原文引用。
func TestReplyCommentContinuity(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name  string
		width float32
		touch bool
	}{
		{"phone", 390, true}, {"narrow", 430, false}, {"desktop", 840, false}, {"tablet", 1024, true},
		{"child", 390, true}, {"switch", 390, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(tc.touch)
			openIdleConversation(d, "stream")
			w, root := d.workspace, d.getSelectedSessionTab()
			tab := root
			if tc.name == "child" || tc.name == "switch" {
				tab = newSessionTab(w, "child", 1)
				tab.readingReady = true
				w.selectedPane.tabs = append(w.selectedPane.tabs, tab)
				w.selectTab(w.selectedPane, 1)
			}
			m := fingerMessage(1)
			m.Item.TurnID = "history"
			m.Item.ModelCallID = "call"
			m.Item.Message.From = nil
			const text = "This is the historical assistant reply"
			m.Item.Message.Content[0].Text.Text = text
			live := fingerMessage(2)
			live.Item.TurnID = "stream"
			live.Item.ModelCallID = "other"
			live.Item.Message.From = nil
			tab.items = []viewItem{{Item: m.Item, Ordinal: m.Ordinal}, {Item: live.Item, Streaming: true}}
			d.preferences.Theme = "light"
			tt := ui.NewTester(func() {
				d.themed(func() {
					ui.DynamicOn(func() *desktopConversation { d.navigationChanged.Get(); return d.workspace }, func(*desktopConversation) { d.conversationView() })
				})
			}, tc.width, 844)
			defer tt.Close()
			tt.Advance(time.Second)
			// 旧主题卸载不能清除新阅读区的评论入口。
			d.preferences.Theme = "dark"
			d.appearanceChanged.Notify()
			tt.Frame()
			r, ok := tt.Find(text)
			if !ok {
				t.Fatal(tt.Texts())
			}
			p := ui.Point{X: r.X + 1, Y: r.Center().Y}
			tt.Press(p, 0)
			p.X += 110
			tt.MoveTo(p)
			tt.Release(p)
			tt.Advance(time.Second)
			if err := tt.Click(d.t("reference.add")); err != nil {
				t.Fatal(err, tt.Texts())
			}
			tt.Advance(time.Second)
			label := d.t("reference.comment")
			if !tc.touch {
				// 2. 编辑行宽 300pt，输入左内距恒定，窄窗右侧也保留行内距。
				entry, _ := tt.Find(label)
				confirm, _ := tt.Find(d.t("reference.confirm"))
				rowEnd := entry.X - 12 + 300
				wantInset := float32(0)
				if tc.name == "narrow" {
					wantInset = 12
				}
				if got := rowEnd - (confirm.X + confirm.W); entry.W == 0 || confirm.W == 0 || got != wantInset {
					t.Fatalf("评论编辑行右内距 = %v，期望 %v；输入=%+v，确认=%+v", got, wantInset, entry, confirm)
				}
			}
			if tc.touch && !tt.Focused(label) {
				t.Fatal("添加引用未进入评论编辑")
			}
			if !tt.Focused(label) {
				if err := tt.Click(label); err != nil {
					t.Fatal(err, tt.Texts())
				}
			}
			tt.Type("review")
			for i := range 20 {
				live.Item.Message.Content[0].Text.Text += " a"
				tab.itemsChanged.Notify()
				if !tc.touch {
					tt.Resize(tc.width, 844-float32(i+1)*8)
				}
				tt.Advance(30 * time.Millisecond)
				if !tt.Focused(label) || !tt.HasText(d.t("reference.confirm")) {
					t.Fatal(i, tt.Texts())
				}
			}
			tt.Type("ed")
			if w.selectedPane.getSelectedTab() != tab {
				t.Fatal("编辑时切换了标签")
			}
			if tc.name == "switch" {
				d.workspace = newDesktopConversation(readingTarget{server: w.server, ConversationID: "other", SessionID: "next"}, defs.Conversation{RootSessionID: "next"})
				d.navigationChanged.Notify()
				tt.Frame()
				tt.Advance(time.Second)
				if tt.HasText(label) || w.referenceEdit != nil || root.composer.draft != nil || len(d.workspace.getRootSessionTab().composer.draft.Content) != 0 {
					t.Fatal("切换对话遗留编辑器或写入草稿", tt.Texts())
				}
				return
			}
			if err := tt.Click(d.t("reference.confirm")); err != nil {
				t.Fatal(err)
			}
			tt.Advance(time.Second)
			if active, _ := tt.TextInputActive(); w.selectedPane.getSelectedTab() != root || active == tc.touch || tt.Focused(d.t("message")) == tc.touch {
				t.Fatal("未回到根草稿", tt.Texts())
			}
			draft := root.composer.draft
			ref := draft.Content[len(draft.Content)-1].Reference
			if ref == nil || ref.Comment != "reviewed" || !strings.HasPrefix(ref.Excerpt, "This is") || ref.Source.ItemID != m.Item.ID {
				t.Fatal(ref)
			}
		})
	}
}
