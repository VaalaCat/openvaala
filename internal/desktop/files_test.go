package desktop

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	kit "github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// TestDiffTabSquareCorners 检查 Diff 面板在圆角样式下仍直边拼接。
func TestDiffTabSquareCorners(t *testing.T) {
	for _, tt := range []struct{ style, palette string }{{"workbench", "one"}, {"sharp", "one"}, {"floating", "neutral"}} {
		t.Run(tt.style+"/"+tt.palette, func(t *testing.T) {
			theme, _ := kit.BuildTheme(tt.style, tt.palette, false)
			d := testDesktop()
			tab := &diffTab{loaded: true, state: &editor.DiffState{Old: newFileBuffer("main.go", "old\n"), New: newFileBuffer("main.go", "new\n")}}
			tester := ui.NewTester(func(c *ui.Context) {
				kit.ApplyTheme(c, theme)
				ui.Column(c).Fill().Padding(16).Background(theme.Colors.Panel).Children(func() { d.diffTabView(c, tab) })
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
	for _, text := range []string{"", "one\n", "\ufefffirst\r\nsecond", "a\nb\r\nc\r\n"} {
		t.Run(text, func(t *testing.T) {
			f := fileTab{}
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
		f := fileTab{}
		f.acceptDisk(r)
		if f.state.Buffer != nil || unavailableFile(r) == "" {
			t.Fatalf("unexpected editor for %+v", r)
		}
	}
}

// TestWorkspaceFiles 分屏只移动编辑器；重开布局只保留位置，关闭来源时统一询问。
func TestWorkspaceFiles(t *testing.T) {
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
	d := testDesktop()
	window := &testUpdateWindow{updates: make(chan func(), 1)}
	d.window = window
	client := &fileSaveClient{writes: make(chan runtime.WriteFileParams, 1), release: make(chan struct{})}
	d.workspace.server.client = client
	f := &fileTab{workspace: d.workspace, location: defs.FileLocation{Path: "file"}}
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
