package desktop

import (
	"bytes"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	kit "github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/egoist/mygo/ui"
)

// TestFilesPanelRowCorners 检查文件树和改动行在滚动视口内的底色与焦点轮廓。
func TestFilesPanelRowCorners(t *testing.T) {
	for _, tt := range []struct {
		style, palette  string
		radius, outside float32
	}{
		{"workbench", "one", 0, 0},
		{"floating", "crimson", 8, 2},
		{"floating", "neutral", 8, 2},
		{"sharp", "one", 0, 0},
		{"floating", "catppuccin", 8, 2},
		{"workbench", "gruvbox", 0, 0},
		{"workbench", "tokyo-night", 0, 0},
	} {
		t.Run(tt.style+"/"+tt.palette, func(t *testing.T) {
			theme, _ := kit.BuildTheme(tt.style, tt.palette, false)
			if theme.Metrics.PanelListRadius != tt.radius {
				t.Fatalf("PanelListRadius=%v, want %v", theme.Metrics.PanelListRadius, tt.radius)
			}
			for _, draw := range []struct {
				name string
				row  func(*ui.Context, bool) ui.Element
			}{
				{"tree", func(c *ui.Context, selected bool) ui.Element {
					return kit.ProjectTreeRow(c, kit.ProjectTreeRowOpt{Title: "main.go", Selected: selected, PanelFocused: true})
				}},
				{"changed", func(c *ui.Context, selected bool) ui.Element {
					return changedFileRow(c, runtime.GitFileChange{Kind: "modified", Path: "main.go"}, selected, true)
				}},
			} {
				for _, state := range []string{"selected", "hovered", "focused"} {
					t.Run(draw.name+"/"+state, func(t *testing.T) {
						tester := ui.NewTester(func(c *ui.Context) {
							kit.ApplyTheme(c, theme)
							kit.ProjectTreeList(c, func() {
								draw.row(c, state != "hovered").Label("file row")
							}).Fill().Background(theme.Colors.Panel)
						}, 320, 80)
						tester.Frame()
						row, found := tester.Find("file row")
						if !found {
							t.Fatal("missing file row")
						}
						switch state {
						case "hovered":
							tester.Move(row.X+row.W/2, row.Y+row.H/2)
						case "focused":
							tester.Key(0, ui.KeyTab)
							if !tester.Focused("file row") {
								t.Fatal("file row did not receive keyboard focus")
							}
						}
						inset := int(tt.outside)
						frame := tester.Image()
						pixel := func(x, y int) ui.Color {
							color := frame.RGBAAt(x, y)
							return ui.RGB(color.R, color.G, color.B)
						}
						x, y := int(row.X), int(row.Y)
						w, h := int(row.W), int(row.H)
						if state == "focused" {
							width := max(inset, 1)
							for i := range width {
								for _, point := range [][2]int{{x + w/2, y + i}, {x + w/2, y + h - 1 - i}, {x + i, y + h/2}, {x + w - 1 - i, y + h/2}} {
									if got := pixel(point[0], point[1]); got != theme.Colors.BorderFocused {
										t.Errorf("focus ring missing at %v: %v", point, got)
									}
								}
							}
							if got := pixel(x+w/2, y+width); got != theme.Colors.Selected {
								t.Errorf("focus ring overlaps selection fill: got %v", got)
							}
							t.Logf("radius %gpt; %dpt focus ring; outside inset %dpt", tt.radius, width, inset)
						} else {
							y += inset
							edge := pixel(x+w/2, y)
							want := theme.Colors.Hover
							if state == "selected" {
								want = theme.Colors.BorderSelected
							}
							corner := pixel(x+inset, y)
							if edge != want || (corner != edge) != (tt.radius > 0) {
								t.Errorf("radius %gpt: corner=%v edge=%v want edge=%v", tt.radius, corner, edge, want)
							}
						}
					})
				}
			}
		})
	}
}

// assertSurfaceCorner 比较表面左上角、上缘和外侧的像素。
func assertSurfaceCorner(t *testing.T, tester *ui.Tester, surface ui.Rect, rounded bool) {
	t.Helper()
	frame := tester.Image()
	x, y := int(surface.X), int(surface.Y)
	middle := x + int(surface.W)/2
	corner, edge, outside := frame.RGBAAt(x, y), frame.RGBAAt(middle, y), frame.RGBAAt(middle, y-1)
	if edge == outside || (corner != edge) != rounded {
		t.Fatalf("surface %v rounded=%t: corner=%v edge=%v outside=%v", surface, rounded, corner, edge, outside)
	}
}

// TestChangedFileSource 打开改动行时使用 git/status 的来源，不等文件树返回。
func TestChangedFileSource(t *testing.T) {
	for _, tc := range []struct {
		name string
		root *fileDirectory
	}{
		{"loading", &fileDirectory{loading: true}},
		{"different executor", &fileDirectory{result: runtime.ListFilesResult{ExecutorID: "tree"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			tab := d.workspace.lastSessionTab
			d.workspace.record.ID, tab.sessionID = "project", "root"
			tab.files.directories = map[string]*fileDirectory{"": tc.root}
			tab.files.status = runtime.GitStatusResult{ExecutorID: "git", Cwd: "/repo", IsRepository: true, Files: []runtime.GitFileChange{{Kind: "modified", Path: "main.go"}}}
			tester := ui.NewTester(func(c *ui.Context) { d.applyAppearance(c); d.filesPanel(c, tab) }, 360, 600)
			if err := tester.Click(d.t("files.changes") + ": main.go"); err != nil {
				t.Fatal(err)
			}
			diff, ok := d.workspace.selectedPane.getSelectedTab().(*diffTab)
			if !ok || diff.location.ExecutorID != "git" || diff.cwd != "/repo" || diff.location.Path != "main.go" {
				t.Fatalf("opened diff: %+v", diff)
			}
		})
	}
}

// TestChangedFileRowStatus 检查改动行的状态位、路径对齐和点击行为。
func TestChangedFileRowStatus(t *testing.T) {
	for _, tc := range []struct{ kind, status string }{
		{"modified", "M"}, {"added", "A"}, {"deleted", "D"}, {"renamed", "R"}, {"untracked", "?"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			const changedPath = "internal/main.go"
			d := testDesktop()
			tab := d.workspace.lastSessionTab
			d.workspace.record.ID, tab.sessionID = "project", "root"
			tab.files.status = runtime.GitStatusResult{IsRepository: true, Files: []runtime.GitFileChange{{Kind: tc.kind, Path: changedPath}}}
			tester := ui.NewTester(func(c *ui.Context) { d.applyAppearance(c); d.filesPanel(c, tab) }, 360, 600)

			// 1. 状态从行首内边距开始，后面只隔一个间距就是路径，行尾没有第二个状态。
			row, hasRow := tester.Find(d.t("files.changes") + ": " + changedPath)
			status, hasStatus := tester.Find(tc.status)
			path, hasPath := tester.Find(changedPath)
			if !hasRow || !hasStatus || !hasPath || status.X != row.X+6 || status.W != 16 || path.X != status.X+status.W+6 {
				t.Fatalf("unexpected row layout: row=%+v, status=%+v, path=%+v", row, status, path)
			}
			marks := 0
			for _, text := range tester.Texts() {
				if text == tc.status {
					marks++
				}
			}
			if marks != 1 {
				t.Fatalf("expected one %q status, got %d", tc.status, marks)
			}

			// 2. 点击状态位也打开并选中对应改动。
			tester.ClickAt(status.X+status.W/2, status.Y+status.H/2)
			diff, ok := d.workspace.selectedPane.getSelectedTab().(*diffTab)
			if !ok || diff.location.Path != changedPath || !tab.files.selectedChange || tab.files.selectedPath != changedPath {
				t.Fatalf("opened diff: %+v; selected change: %t %q", diff, tab.files.selectedChange, tab.files.selectedPath)
			}
		})
	}
}

// TestFilesPanelHorizontalScroll 各列表独立滚动，含缩进的行与改动路径都能滚到末尾。
func TestFilesPanelHorizontalScroll(t *testing.T) {
	for _, theme := range []string{"light", "dark"} {
		t.Run(theme, func(t *testing.T) {
			const name = "native_reference_selection_highlight_at_the_original_location_test.go"
			const dir = "internal/desktop/references"
			d := testDesktop()
			d.preferences.Theme = theme
			tab := d.workspace.lastSessionTab
			d.workspace.record.ID, tab.sessionID = "project", "root"
			tab.files.directories = map[string]*fileDirectory{}
			for _, folder := range []string{"", "internal", "internal/desktop", dir} {
				entry := runtime.FileEntry{Name: name}
				if folder != dir {
					entry = runtime.FileEntry{Name: strings.Split(strings.TrimPrefix(strings.TrimPrefix(dir, folder), "/"), "/")[0], IsDirectory: true}
				}
				tab.files.directories[folder] = &fileDirectory{result: runtime.ListFilesResult{Entries: []runtime.FileEntry{entry}}}
			}
			full := dir + "/" + name
			tab.files.status = runtime.GitStatusResult{IsRepository: true, Files: []runtime.GitFileChange{{Path: full, Kind: "modified"}, {Path: "main.go", Kind: "added"}}}
			tab.files.selectedPath = full
			tt := ui.NewTester(func(c *ui.Context) { d.applyAppearance(c); d.filesPanel(c, tab) }, 300, 300)
			save := func(stage string) {
				if dir := os.Getenv("OPENVAALA_DESKTOP_TEST_CAPTURE"); dir != "" {
					f, err := os.Create(filepath.Join(dir, "files-"+theme+"-"+stage+".png"))
					if err != nil {
						t.Fatal(err)
					}
					defer f.Close()
					if err = png.Encode(f, tt.Image()); err != nil {
						t.Fatal(err)
					}
				}
			}
			save("start")
			for _, label := range []string{name, d.t("files.changes") + ": " + full} {
				before, ok := tt.Find(label)
				if !ok {
					t.Fatal(label)
				}
				y := before.Y + before.H/2
				tt.Move(120, y)
				// 无障碍行框只报告裁剪到视口的部分；比较文字区域，而非行框坐标。
				sample := func() []byte {
					im := tt.Image()
					off := im.PixOffset(30, int(y)-5)
					return append([]byte(nil), im.Pix[off:off+im.Stride*10]...)
				}
				start := sample()
				tt.Scroll(120, y, 2000, 0)
				if bytes.Equal(start, sample()) {
					t.Fatalf("%s did not scroll", label)
				}
				img := tt.Image()
				if a, b := img.RGBAAt(1, int(y)-10), img.RGBAAt(295, int(y)-10); a != b {
					t.Fatalf("row background split: %v != %v", a, b)
				}
			}
			save("end")
		})
	}
}
