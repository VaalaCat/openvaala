package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	kit "github.com/VaalaCat/mygo-kit"
	mygostyle "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/mygo/ui/editor"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
)

// TestDiffTabSquareCorners 检查 Diff 面板在圆角样式下仍直边拼接。
func TestDiffTabSquareCorners(t *testing.T) {
	ui.TakeTurn(t)
	for _, tt := range []struct{ style, palette string }{{"workbench", "one"}, {"sharp", "one"}, {"floating", "neutral"}} {
		t.Run(tt.style+"/"+tt.palette, func(t *testing.T) {
			theme, _ := kit.BuildTheme(tt.style, tt.palette, false)
			d := testDesktop()
			tab := &diffTab{workspace: d.workspace, loaded: true, state: &editor.DiffState{Old: newFileBuffer("main.go", "old\n"), New: newFileBuffer("main.go", "new\n")}}
			tester := ui.NewTester(func() {
				kit.ApplyTheme(theme)
				ui.Column().Style(mygostyle.Width(mygostyle.Fill), mygostyle.Height(mygostyle.Fill), mygostyle.Padding(16), mygostyle.Background(theme.Colors.Panel)).Children(func() { d.diffTabView(tab) })
			}, 320, 160)
			frame := tester.Image()
			for _, x := range []int{16, 303} {
				if corner, outside := frame.RGBAAt(x, 16), frame.RGBAAt(x, 15); corner == outside {
					t.Fatalf("Diff top corner at x=%d is clipped to the panel background: %v", x, corner)
				}
			}
		})
	}
}

// TestFileBuffers 从不同磁盘格式开始编辑，撤销后不再有未保存内容。
func TestFileBuffers(t *testing.T) {
	ui.TakeTurn(t)
	for _, text := range []string{"", "one\n", "\ufefffirst\r\nsecond", "a\nb\r\nc\r\n"} {
		t.Run(text, func(t *testing.T) {
			f := fileTab{fileDocument: &fileDocument{}}
			f.acceptDisk(runtime.ReadFileResult{Content: text})
			if f.isDirty() || fileText(f.state.Buffer) != text {
				t.Fatal("opened bytes changed")
			}
			f.state.Buffer.Set("draft")
			if !f.isDirty() {
				t.Fatal("draft marked clean")
			}
			f.state.Buffer.Undo()
			if f.isDirty() || fileText(f.state.Buffer) != text {
				t.Fatal("undo lost line endings")
			}
		})
	}
	for _, r := range []runtime.ReadFileResult{{IsBinary: true}, {TooLarge: true}, {Revision: runtime.MissingFileRevision}} {
		f := fileTab{fileDocument: &fileDocument{}}
		f.acceptDisk(r)
		if f.state.Buffer != nil || unavailableFile(r) == "" {
			t.Fatalf("unexpected editor for %+v", r)
		}
	}
}

// TestWorkspaceFiles 分屏只移动编辑器；重开布局只保留位置，关闭来源时统一询问。
func TestWorkspaceFiles(t *testing.T) {
	ui.TakeTurn(t)
	for _, direction := range []kit.SplitDirection{kit.SplitColumn, kit.SplitRow} {
		t.Run(string(direction), func(t *testing.T) {
			d := testDesktop()
			w := newDesktopConversation(readingTarget{server: d.serverConnection, ConversationID: "project", SessionID: "root"}, defs.Conversation{RootSessionID: "root"})
			d.displayConversation(w, w.server)
			root := w.selectedPane
			s := newSessionTab(w, "review", 0)
			root.tabs = append(root.tabs, s)
			w.selectTab(root, 1)
			loc := defs.FileLocation{ConversationID: "project", SessionID: "review", ExecutorID: "two", Path: "sub/code.go"}
			d.openWorkspaceFile(w, root, loc, nil)
			f := root.getSelectedTab().(*fileTab)
			f.acceptDisk(runtime.ReadFileResult{Revision: "disk", Content: "original"})
			f.state.Buffer.Set("unsaved draft")
			w.splitTab(f, root, root, direction)
			filePane := w.selectedPane
			d.openWorkspaceFile(w, root, loc, nil)
			if w.selectedPane != filePane || filePane.getSelectedTab() != f || w.lastSessionTab != s {
				t.Fatal("lost editor or panel source")
			}
			change := runtime.GitFileChange{Kind: "renamed", Path: loc.Path, OldPath: "old.go"}
			d.openWorkspaceFile(w, root, loc, &change)
			other := loc
			other.ExecutorID = "one"
			d.openWorkspaceFile(w, root, other, nil)
			if root.getSelectedTab() == f {
				t.Fatal("opened another executor's file")
			}
			layout := w.getSavedLayout()
			data, err := json.Marshal(layout)
			if err != nil || strings.Contains(string(data), "unsaved draft") || !layout.isValid() {
				t.Fatalf("layout=%s %v", data, err)
			}
			restored := newDesktopConversation(readingTarget{server: w.server, ConversationID: "project", SessionID: "root"}, w.record)
			d.restoreLayout(restored, layout)
			for p := range restored.layout.leaves {
				for _, item := range p.tabs {
					if restoredFile, ok := item.(*fileTab); ok && restoredFile.state.Buffer != nil {
						t.Fatal("restored local content")
					}
				}
			}
			d.workspace = restored
			if !d.isUnsavedWorkPresent() {
				t.Fatal("background draft lost")
			}
			d.requestFileClose(w, s)
			if !d.confirmOpen || filePane.getSelectedTab() != f || !f.isDirty() {
				t.Fatal("removed dirty file before confirmation")
			}
			d.confirmOpen = false
			d.requestFileClose(w, s)
			d.submitConfirmation()
			if w.layout != root || len(root.tabs) != 1 || root.tabs[0] != w.getRootSessionTab() {
				t.Fatal("source files not closed together")
			}
		})
	}
}

type fileSaveClient struct {
	runtimeclient.Client
	writes  chan runtime.WriteFileParams
	release chan struct{}
}

func (c *fileSaveClient) WriteFile(ctx context.Context, p *runtime.WriteFileParams) (runtime.WriteFileResult, error) {
	c.writes <- *p
	<-c.release
	return runtime.WriteFileResult{Revision: "saved"}, nil
}

// TestSavingFileKeepsNewEdits 写请求返回时，只把发出去的内容记为基线。
func TestSavingFileKeepsNewEdits(t *testing.T) {
	ui.TakeTurn(t)
	d := testDesktop()
	window := &testUpdateWindow{updates: make(chan func(), 1)}
	d.window = window
	client := &fileSaveClient{writes: make(chan runtime.WriteFileParams, 1), release: make(chan struct{})}
	d.workspace.server.client = client
	f := &fileTab{fileDocument: &fileDocument{}, workspace: d.workspace, location: defs.FileLocation{Path: "file"}}
	f.acceptDisk(runtime.ReadFileResult{Revision: "first", Content: "first"})
	f.state.Buffer.Set("second")
	d.saveFileTab(f, "first")
	p := <-client.writes
	f.state.Buffer.Set("third")
	close(client.release)
	d.tasks.Wait()
	window.dispatch()
	if p.Content != "second" || p.BaseRevision != "first" || f.disk.Revision != "saved" || f.disk.Content != "second" || fileText(f.state.Buffer) != "third" || !f.isDirty() {
		t.Fatal("save replaced later input")
	}
}

// TestDiffTabReferences 从左右正文拖选代码，确认引用回到来源草稿。
func TestDiffTabReferences(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name, ref, path, excerpt string
		x                        float32
		contextMenu              bool
	}{
		{"old", "HEAD", "old.go", "previous value\nunchanged", 60, false},
		{"new", "worktree", "main.go", "updated value\nunchanged", 560, false},
		{"context menu", "HEAD", "old.go", "previous value\nunchanged", 60, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 打开重命名文件，从首行拖到下一行。
			d := testDesktop()
			openIdleConversation(d, "")
			w := d.workspace
			tab := &diffTab{workspace: w, loaded: true, cwd: "/repo", location: defs.FileLocation{ConversationID: "conversation", SessionID: "root", ExecutorID: "local", Path: "main.go"}, change: runtime.GitFileChange{Kind: "renamed", OldPath: "old.go"}, state: &editor.DiffState{LineSelection: true, Old: newFileBuffer("old.go", "previous value\nunchanged"), New: newFileBuffer("main.go", "updated value\nunchanged")}}
			tt := ui.NewTester(func() { d.applyAppearance(); d.diffTabView(tab) }, 1000, 260)
			tt.Press(ui.Point{X: tc.x, Y: 10}, 0)
			tt.MoveTo(ui.Point{X: tc.x + 36, Y: 30})
			if tt.HasText(d.t("reference.fileComment")) {
				t.Fatal("comment shown during selection")
			}
			tt.Release(ui.Point{X: tc.x + 36, Y: 30})
			// 2. 释放后移开鼠标，评论按钮仍停在释放位置。
			tt.MoveTo(ui.Point{X: 750, Y: 220})
			button, ok := tt.Find(d.t("reference.fileComment"))
			if !ok || button.X < tc.x+36 || button.X > tc.x+56 || button.Y < 30 || button.Y > 50 {
				t.Fatalf("comment: %v %v %v", button, ok, tt.Texts())
			}
			if tc.contextMenu {
				tt.RightClickAt(ui.Point{X: tc.x + 12, Y: 10})
				if err := tt.ChooseMenuItem(d.t("reference.fileComment")); err != nil {
					t.Fatal(err)
				}
			} else if err := tt.Click(d.t("reference.fileComment")); err != nil {
				t.Fatal(err)
			}
			if err := tt.Click(d.t("reference.confirm")); err != nil {
				t.Fatal(err)
			}
			// 3. 检查草稿里的真实版本、路径和行号。
			draft := w.getRootSessionTab().composer.draft
			if draft == nil || len(draft.Content) != 1 {
				t.Fatalf("draft: %+v", draft)
			}
			ref := draft.Content[0].Reference
			if ref.Source.Ref != tc.ref || ref.Source.Location.Path != tc.path || ref.Source.StartLine != 1 || ref.Source.EndLine != 2 || ref.Excerpt != tc.excerpt {
				t.Fatalf("reference: %+v", ref)
			}
		})
	}
}

// TestMobileFileReferences 在文件和差异标签编辑评论，确认后回到主草稿。
func TestMobileFileReferences(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name, revision, path, excerpt string
		x                             float32
	}{
		{"cancel", "", "", "", 0}, {"file", "worktree", "main.go", "first", 0},
		{"old", "HEAD", "old.go", "previous", 20}, {"new", "worktree", "main.go", "updated", 520},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 从文件多选区或差异行号打开悬浮评论卡。
			d := testDesktop()
			d.mobilePlatform = new(true)
			openIdleConversation(d, "")
			w, root := d.workspace, d.getSelectedSessionTab()
			pane := w.selectedPane
			loc := defs.FileLocation{ConversationID: "conversation", SessionID: "root", ExecutorID: "local", Path: "main.go"}
			var source desktopTab
			if tc.x == 0 {
				if tc.name == "file" {
					root.composer.draft = &conversationDraft{Content: []*defs.Content{{Kind: defs.ContentReference, Reference: &defs.ReferenceContent{Source: defs.ReferenceSource{Kind: "file", Location: &loc, StartLine: 1, EndLine: 1}, Excerpt: "first"}}}}
				}
				file := &fileTab{workspace: w, fileDocument: &fileDocument{loaded: true}, location: loc}
				file.acceptDisk(runtime.ReadFileResult{Content: "first\nsecond\nthird", ExecutorID: "local", Cwd: "/repo"})
				source = file
			} else {
				source = &diffTab{workspace: w, loaded: true, cwd: "/repo", location: loc, change: runtime.GitFileChange{Kind: "renamed", OldPath: "old.go"}, state: &editor.DiffState{LineSelection: true, Old: newFileBuffer("old.go", "previous"), New: newFileBuffer("main.go", "updated")}}
			}
			pane.tabs = append(pane.tabs, source)
			w.selectTab(pane, 1)
			tt := ui.NewTester(func() { d.applyAppearance(); d.conversationView() }, 1000, 720)
			defer tt.Close()
			tt.Advance(time.Second)
			switch tab := source.(type) {
			case *fileTab:
				tt.ClickAt(ui.Point{X: 80, Y: 80})
				tab.state.SetSelections(editor.Selection{Anchor: 0, Head: 2}, editor.Selection{Anchor: 13, Head: 15})
				tt.Key(ui.Shift, ui.KeyRight)
			case *diffTab:
				tt.ClickAt(ui.Point{X: tc.x, Y: 720 - float32(tab.state.ViewportHeight()) + 10})
			}
			tt.Advance(time.Second)
			if err := tt.Click(d.t("reference.fileComment")); err != nil {
				t.Fatal(err, tt.Texts())
			}
			tt.Advance(time.Second)
			if pane.getSelectedTab() != source || !tt.Focused(d.t("reference.comment")) {
				t.Fatal("编辑时离开了来源标签", tt.Texts())
			}
			// 2. 取消保留来源标签；空评论连续确认也只追加一批。
			if tc.name == "cancel" {
				tt.Type("discard")
				tt.Key(0, ui.KeyEscape)
				tt.Advance(time.Second)
				if pane.getSelectedTab() != source || root.composer.draft != nil {
					t.Fatal("取消改变了草稿或标签")
				}
				return
			}
			button, ok := tt.Find(d.t("reference.confirm"))
			if !ok {
				t.Fatal(tt.Texts())
			}
			tt.ClickAt(button.Center())
			tt.ClickAt(button.Center())
			tt.Advance(80 * time.Millisecond)
			parts := root.composer.draft.Content
			if tc.name == "file" {
				parts = parts[1:]
			}
			if w.landingPart.Peek() != parts[0] || w.referenceEdit.landingChip.Bounds().Empty() {
				t.Fatal("落点不是第一张新卡")
			}
			tt.Advance(time.Second)
			if active, _ := tt.TextInputActive(); pane.getSelectedTab() != root || active || tt.Focused(d.t("message")) {
				t.Fatal("引用应落回主草稿且不弹键盘", tt.Texts())
			}
			if tc.name == "file" {
				if len(parts) != 2 || parts[1].Reference.Excerpt != "third" || parts[1].Reference.Source.StartLine != 3 {
					t.Fatal(parts)
				}
			} else if len(parts) != 1 {
				t.Fatal(parts)
			}
			ref := parts[0].Reference
			if ref.Comment != "" || ref.Excerpt != tc.excerpt || ref.Source.Ref != tc.revision || ref.Source.Location.Path != tc.path || ref.Source.StartLine != 1 {
				t.Fatal(ref)
			}
		})
	}
}

// TestDiffReferenceSelectionSwitch 交替使用行号、正文和改动跳转，检查草稿引用的来源。
func TestDiffReferenceSelectionSwitch(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name, ref, path string
		x               float32
		line            int
	}{
		{"keyboard/new", "worktree", "main.go", 500, 1}, {"keyboard/old", "HEAD", "old.go", 0, 1},
		{"jump/new", "worktree", "main.go", 500, 22}, {"jump/old", "HEAD", "old.go", 0, 22},
		{"gutter/new", "worktree", "main.go", 500, 6}, {"gutter/old", "HEAD", "old.go", 0, 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 在另一侧选行号，再在目标侧用键盘选正文或滚动后重新选行号。
			d := testDesktop()
			openIdleConversation(d, "")
			w := d.workspace
			common := strings.Repeat("unchanged\n", 20)
			tab := &diffTab{workspace: w, loaded: true, cwd: "/repo", location: defs.FileLocation{ConversationID: "conversation", SessionID: "root", ExecutorID: "local", Path: "main.go"}, change: runtime.GitFileChange{Kind: "renamed", OldPath: "old.go"}, state: &editor.DiffState{LineSelection: true, ExpandUnchanged: true, Old: newFileBuffer("old.go", "previous value\n"+common+"old"), New: newFileBuffer("main.go", "updated value\n"+common+"new")}}
			tt := ui.NewTester(func() { d.applyAppearance(); d.diffTabView(tab) }, 1000, 240)
			tt.ClickAt(ui.Point{X: 520 - tc.x, Y: 100})
			switch {
			case strings.HasPrefix(tc.name, "gutter"):
				tt.Press(ui.Point{X: 560 - tc.x, Y: 10}, 0)
				tt.MoveTo(ui.Point{X: 595 - tc.x, Y: 30})
				tt.Release(ui.Point{X: 595 - tc.x, Y: 30})
				tt.ClickAt(ui.Point{X: tc.x + 20, Y: 100})
				if !tt.HasText(d.t("reference.fileComment")) {
					t.Fatal("missing comment after switching from text to gutter")
				}
				tt.ClickAt(ui.Point{X: tc.x + 20, Y: 100})
				tt.Scroll(ui.Point{X: tc.x + 90, Y: 100}, 0, 40)
				tt.ClickAt(ui.Point{X: tc.x + 20, Y: 60})
				if r, ok := tt.Find(d.t("reference.fileComment")); !ok || r.Y < 60 || r.Y > 80 {
					t.Fatalf("new click: %+v", r)
				}
			default:
				tt.ClickAt(ui.Point{X: tc.x + 65, Y: 10})
				if strings.HasPrefix(tc.name, "jump") {
					tt.ClickAt(ui.Point{X: tc.x + 20, Y: 100})
					tab.state.GoToHunk(1)
					tt.Frame()
					if tt.HasText(d.t("reference.fileComment")) {
						t.Fatal("stale comment after jump")
					}
				}
				tt.Key(ui.Shift, ui.KeyRight)
			}
			// 2. 按实际评论按钮确认，核对来源和行号。
			if err := tt.Click(d.t("reference.fileComment")); err != nil {
				t.Fatal(err, tt.Texts())
			}
			if err := tt.Click(d.t("reference.confirm")); err != nil {
				t.Fatal(err)
			}
			ref := w.getRootSessionTab().composer.draft.Content[0].Reference
			if ref.Source.Ref != tc.ref || ref.Source.Location.Path != tc.path || ref.Source.StartLine != tc.line || ref.Source.EndLine != tc.line {
				t.Fatalf("reference: %+v", ref)
			}
		})
	}
}

// TestDiffTabRespondsToPaneWidth 在窗口不变时缩窄比较面板，检查单栏和双栏切换。
func TestDiffTabRespondsToPaneWidth(t *testing.T) {
	ui.TakeTurn(t)
	d := testDesktop()
	tab := &diffTab{workspace: d.workspace, loaded: true, state: &editor.DiffState{Old: newFileBuffer("a", "old"), New: newFileBuffer("a", "new")}}
	width := ui.NewSignal[float32](1000)
	tt := ui.NewTester(func() {
		d.applyAppearance()
		ui.Column().Style(mygostyle.Width(width.Get), mygostyle.Height(mygostyle.Fill)).Children(func() { d.diffTabView(tab) })
	}, 1194, 400)
	defer tt.Close()
	for _, tc := range []struct {
		width  float32
		layout editor.DiffLayout
	}{{1000, editor.DiffSplit}, {390, editor.DiffUnified}, {899, editor.DiffUnified}, {900, editor.DiffSplit}} {
		width.Set(tc.width)
		tt.Frame()
		if tab.state.Layout != tc.layout {
			t.Fatalf("width=%v layout=%v", tc.width, tab.state.Layout)
		}
	}
}
