package desktop

import (
	"strings"
	"testing"

	kit "github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/egoist/mygo/ui"
)

// TestReferenceChipCornersAndPopover 检查引用芯片、评论输入框及打开预览后的阴影。
func TestReferenceChipCornersAndPopover(t *testing.T) {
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
			tester := ui.NewTester(func(c *ui.Context) {
				kit.ApplyTheme(c, theme)
				ui.Column(c).Fill().Padding(32).Justify(ui.End).Background(theme.Colors.Panel).Children(func() {
					d.referenceChip(c, d.getSelectedSessionTab(), part, draft)
				})
			}, 480, 280)
			assertSurfaceCorner(t, tester, ui.Rect{X: 32, Y: 208, W: 416}, tt.rounded)
			if err := tester.Click("Review part of t…"); err != nil {
				t.Fatal(err)
			}
			comment, found := tester.Find(d.t("reference.comment"))
			if !found || !tester.HasText(excerpt) {
				t.Fatal("missing reference preview or comment")
			}
			assertSurfaceCorner(t, tester, comment, tt.rounded)
			frame := tester.Image()
			y := int(comment.Y + comment.H/2)
			if near, far := frame.RGBAAt(29, y), frame.RGBAAt(4, y); (near != far) != tt.shadow {
				t.Fatalf("preview shadow=%t: %v vs %v", tt.shadow, near, far)
			}
		})
	}
}

// TestReplyReferenceWhitespace 只有卡片标题折叠空白；展开后的摘录保留原文。
func TestReplyReferenceWhitespace(t *testing.T) {
	const excerpt = "Select    these words for the review."
	const title = "Select these wor…"
	d := testDesktop()
	part := &defs.Content{Kind: defs.ContentReference, Reference: &defs.ReferenceContent{Source: defs.ReferenceSource{Kind: "reply"}, Excerpt: excerpt}}
	draft := &conversationDraft{Content: []*defs.Content{part}}
	view := ui.NewTester(func(c *ui.Context) {
		d.applyAppearance(c)
		d.referenceChip(c, d.getSelectedSessionTab(), part, draft)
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
			f := fileTab{location: defs.FileLocation{ConversationID: "c", SessionID: "child", Path: "a #.go"}}
			f.acceptDisk(runtime.ReadFileResult{Content: "foo\n中文\n", ExecutorID: "remote", Cwd: "/repo"})
			f.state.Select(tt.a, tt.z)
			loc := f.location
			loc.ExecutorID = f.disk.ExecutorID
			refs := fileReferences(loc, f.disk.Cwd, "worktree", selectedFileRanges(&f))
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
