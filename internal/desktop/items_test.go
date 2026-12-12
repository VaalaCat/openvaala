package desktop

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	kit "github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/openvaala/internal/cli"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/agent"
	"github.com/VaalaCat/openvaala/pkg/dao"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/storage"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// TestUserMessageAppearance 检查短消息和长消息在各主题中的位置、背景和折叠。
func TestUserMessageAppearance(t *testing.T) {
	for _, tt := range []struct {
		style, palette  string
		bubble, rounded bool
	}{
		{"workbench", "one", false, true},
		{"sharp", "one", false, false},
		{"floating", "crimson", true, true},
		{"floating", "neutral", true, true},
		{"floating", "catppuccin", true, true},
	} {
		t.Run(tt.style+"/"+tt.palette, func(t *testing.T) {
			for _, tc := range []struct {
				name, message string
				window, pane  int
				bubbleWidth   int
				foldOne       bool
			}{
				{"short", "OK", 390, 390, 0, false},
				{"wraps earlier in bubble", strings.Repeat("wrap ", 32), 390, 390, 279, false},
				{"narrow split pane", strings.Repeat("follow the whole conversation ", 14), 900, 400, 287, true},
				{"wide pane", strings.Repeat("follow the whole conversation ", 25), 1000, 1000, 620, true},
			} {
				t.Run(tc.name, func(t *testing.T) {
					// 1. 绘制真正的消息列表并测量背景的跨度、正文和按钮位置。
					theme, _ := kit.BuildTheme(tt.style, tt.palette, false)
					d := testDesktop()
					d.workspace.record.RootSessionID = "root"
					tab := d.getSelectedSessionTab()
					tab.sessionID = "root"
					tab.items = []viewItem{{Ordinal: 1, Item: &defs.Item{ID: "message", TurnID: "turn", Kind: defs.ItemMessage,
						Message: &defs.Message{From: &defs.Address{Kind: defs.IdentityUser}, Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: tc.message}}}},
					}}}
					tester := ui.NewTester(func(c *ui.Context) {
						kit.ApplyTheme(c, theme)
						ui.Column(c).Width(float32(tc.pane)).FillHeight().Background(theme.Colors.Editor).Children(func() {
							d.itemsView(tab, c)
						})
					}, tc.window, 360)
					if tc.pane != tc.window {
						tester.Frame()
					}
					body, found := tester.Find(tc.message)
					copyAction, canCopy := tester.Find("复制消息")
					forkAction, canFork := tester.Find("从这里分叉")
					if !found || !canCopy || !canFork {
						t.Fatalf("missing message or actions: %q", tester.Texts())
					}
					_, folded := tester.Find("展开")
					if wantFold := tc.foldOne || tt.bubble && tc.bubbleWidth > 0; folded != wantFold {
						t.Fatalf("expand button visible = %t, want %t (body %v)", folded, wantFold, body)
					}
					columnWidth := min(tc.pane-32, 800)
					columnLeft := (tc.pane - columnWidth) / 2
					columnRight := columnLeft + columnWidth
					if !tt.bubble {
						if math.Abs(float64(body.X)-float64(columnLeft+9)) > 1 || copyAction.X >= float32(columnLeft+24) {
							t.Fatalf("card should keep left-aligned body and actions: body=%v copy=%v", body, copyAction)
						}
						assertSurfaceCorner(t, tester, ui.Rect{X: float32(columnLeft), Y: body.Y - 9, W: float32(columnWidth)}, tt.rounded)
						return
					}

					// 2. 气泡右缘贴齐消息列，短气泡比下方操作行更窄，长气泡占满宽度上限。
					img := tester.Image()
					inset := theme.Colors.InsetControl
					fill := color.RGBA{R: inset.R, G: inset.G, B: inset.B, A: inset.A}
					y := int(body.Y) - 1
					left, right := columnLeft, columnRight
					for left < columnRight && img.RGBAAt(left, y) != fill {
						left++
					}
					for right > left && img.RGBAAt(right-1, y) != fill {
						right--
					}
					if left >= right || right < columnRight-1 || forkAction.X+forkAction.W < float32(columnRight-1) || copyAction.Y <= body.Y+body.H-1 {
						t.Fatalf("bubble [%d,%d), body=%v copy=%v fork=%v should end at column right %d", left, right, body, copyAction, forkAction, columnRight)
					}
					if tc.bubbleWidth == 0 && float32(left) <= copyAction.X || tc.bubbleWidth != 0 && math.Abs(float64((right-left)-tc.bubbleWidth)) > 2 {
						t.Fatalf("bubble [%d,%d) not sized to its content (long width=%d, copy=%v)", left, right, tc.bubbleWidth, copyAction)
					}
					assertSurfaceCorner(t, tester, ui.Rect{X: float32(left), Y: body.Y - 8, W: float32(right - left)}, tt.rounded)
				})
			}
		})
	}
}

// TestUserMessageBubbleMaterials 检查没有正文时气泡仍能展示引用和附件。
func TestUserMessageBubbleMaterials(t *testing.T) {
	for _, tc := range []struct {
		label string
		part  *defs.Content
	}{
		{"Quoted text", &defs.Content{Kind: defs.ContentReference, Reference: &defs.ReferenceContent{Source: defs.ReferenceSource{Kind: "reply"}, Excerpt: "Quoted text"}}},
		{"report.md", &defs.Content{File: &defs.FileRef{Name: "report.md"}}},
	} {
		t.Run(tc.label, func(t *testing.T) {
			// 1. 用单独一个材料发送消息，检查材料没有被窄气泡裁掉。
			d := testDesktop()
			d.preferences.Style, d.preferences.Palette = "floating", "crimson"
			tab := d.getSelectedSessionTab()
			tab.items = []viewItem{{Ordinal: 1, Item: &defs.Item{ID: "message", Kind: defs.ItemMessage,
				Message: &defs.Message{From: &defs.Address{Kind: defs.IdentityUser}, Content: []*defs.Content{tc.part}},
			}}}
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Children(func() { d.itemsView(tab, c) })
			}, 390, 260)
			bounds, found := tester.Find(tc.label)
			if !found || bounds.W <= 0 || bounds.X+bounds.W > 374 {
				t.Fatalf("material %q not visible within the message column: %v", tc.label, bounds)
			}
		})
	}
}

// TestMarkdownNativeRendering 验证原生 Markdown 的代码复制、任务列表与表格。
func TestMarkdownNativeRendering(t *testing.T) {
	// 1. 使用真实字体与渲染器，不检查源码或依赖内部样式。
	if err := registerFonts(); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct{ name, text, want string }{{"code", "# 中文 Heading\n\n```go\nfmt.Println(\"hello\")\n```", "hello"}, {"tasks", "- [x] 完成\n- [ ] pending", "pending"}, {"table", "|Name|Value|\n|-|-|\n|模型|256K|", "256K"}} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Padding(16).Selectable().Children(func() { d.markdownView(d.getSelectedSessionTab(), c, "", tt.text, false) })
			}, 640, 480)
			if !tester.HasText(tt.want) {
				t.Fatalf("missing %q: %q", tt.want, tester.Texts())
			}
			if tt.name == "code" {
				r, ok := tester.Find("Copy code")
				if !ok {
					t.Fatal("missing code block")
				}
				tester.Move(r.X-4, r.Y+r.H/2)
				tester.Frame()
				if err := tester.Click("Copy code"); err != nil {
					t.Fatal(err)
				}
				if tester.Clipboard() != "fmt.Println(\"hello\")\n" {
					t.Fatalf("clipboard=%q", tester.Clipboard())
				}
			}
			if dir := os.Getenv("OPENVAALA_DESKTOP_TEST_CAPTURE"); dir != "" {
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
				file, err := os.Create(filepath.Join(dir, tt.name+".png"))
				if err != nil {
					t.Fatal(err)
				}
				defer file.Close()
				if err := png.Encode(file, tester.Image()); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

// TestUserMessageFold 检查四行裁切、自动换行、首帧准确折叠及展开收起的中间帧高度。
func TestUserMessageFold(t *testing.T) {
	// 1. 在真实消息滚动区比较文本可见区域，不用文本查找判断裁切。
	for _, tt := range []struct {
		name                  string
		text                  string
		fold                  bool
		theme, style, palette string
		width                 int
	}{
		{"four lines", strings.Repeat("MMMMMMMM\n", 3) + "MMMMMMMM", false, "light", "workbench", "one", 640},
		{"six lines", strings.Repeat("MMMMMMMM\n", 5) + "MMMMMMMM", true, "light", "workbench", "one", 640},
		{"dark six lines", strings.Repeat("MMMMMMMM\n", 5) + "MMMMMMMM", true, "dark", "workbench", "one", 640},
		{"stone light six lines", strings.Repeat("MMMMMMMM\n", 5) + "MMMMMMMM", true, "light", "workbench", "stone", 640},
		{"stone dark six lines", strings.Repeat("MMMMMMMM\n", 5) + "MMMMMMMM", true, "dark", "workbench", "stone", 640},
		{"wrapped text", strings.Repeat("长消息自动换行", 25), true, "light", "workbench", "one", 390},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.preferences.Theme, d.preferences.Style, d.preferences.Palette = tt.theme, tt.style, tt.palette
			d.getSelectedSessionTab().items = []viewItem{{Ordinal: 1, Item: &defs.Item{ID: "user", Kind: defs.ItemMessage, Message: &defs.Message{From: &defs.Address{Kind: defs.IdentityUser}, Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: tt.text}}}}}}}
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Children(func() { d.itemsView(d.getSelectedSessionTab(), c) })
			}, tt.width, 900)
			bounds := func() ui.Rect {
				t.Helper()
				r, found := tester.Find(tt.text)
				if !found {
					t.Fatal("message missing")
				}
				return r
			}
			// 首帧即应准确呈现四行高度与展开入口，无需等额外一帧补算。
			firstFrame := bounds()
			if math.Abs(float64(firstFrame.H-96)) > 1 {
				t.Fatalf("first frame preview height=%v want 96", firstFrame.H)
			}
			if _, found := tester.Find("展开"); found != tt.fold {
				t.Fatalf("first frame expand=%v want=%v", found, tt.fold)
			}
			tester.Frame()
			collapsed := bounds()
			if math.Abs(float64(collapsed.H-96)) > 1 {
				t.Fatalf("preview height=%v want 96", collapsed.H)
			}
			if _, found := tester.Find("展开"); found != tt.fold {
				t.Fatalf("expand=%v want=%v", found, tt.fold)
			}
			if !tt.fold {
				return
			}
			// 2. 比较第四行的实际像素对比度，展开后渐隐消失；卡片底色从文本左侧内边距取样。
			lineInk := func() float64 {
				r := bounds()
				img := tester.Image()
				background := img.RGBAAt(int(r.X)-4, int(r.Y)+4)
				var ink float64
				for y := int(r.Y) + 72; y < int(r.Y)+96; y++ {
					for x := int(r.X); x < int(r.X+r.W)-2; x++ {
						pixel := img.RGBAAt(x, y)
						ink += math.Abs(float64(pixel.R)-float64(background.R)) + math.Abs(float64(pixel.G)-float64(background.G)) + math.Abs(float64(pixel.B)-float64(background.B))
					}
				}
				return ink
			}
			previewInk := lineInk()
			if err := tester.Click("展开"); err != nil {
				t.Fatal(err)
			}
			tester.Advance(70 * time.Millisecond)
			opening := bounds().H
			tester.Advance(300 * time.Millisecond)
			expanded := bounds().H
			if !(opening > collapsed.H && opening < expanded) {
				t.Fatalf("opening heights=%v/%v/%v", collapsed.H, opening, expanded)
			}
			if fullInk := lineInk(); previewInk <= 0 || previewInk >= fullInk*0.9 {
				t.Fatalf("preview did not fade: ink=%v expanded=%v", previewInk, fullInk)
			}
			if err := tester.Click("收起"); err != nil {
				t.Fatal(err)
			}
			tester.Advance(50 * time.Millisecond)
			closing := bounds().H
			tester.Advance(300 * time.Millisecond)
			if !(closing > collapsed.H && closing < expanded) {
				t.Fatalf("closing heights=%v/%v/%v", collapsed.H, closing, expanded)
			}
			if math.Abs(float64(bounds().H-collapsed.H)) > 1 {
				t.Fatalf("collapsed height=%v", bounds().H)
			}
			// 3. 渐隐区域仍可拖选；复制消息始终取得完整原文。
			r := bounds()
			tester.Press(r.X+1, r.Y+10)
			tester.Move(r.X+r.W-1, r.Y+85)
			tester.Release(r.X+r.W-1, r.Y+85)
			tester.Command("copy")
			if tester.Clipboard() == "" {
				t.Fatal("preview selection did not copy text")
			}
			if err := tester.Click("复制消息"); err != nil {
				t.Fatal(err)
			}
			if tester.Clipboard() != tt.text {
				t.Fatalf("message copy was truncated: %q", tester.Clipboard())
			}
		})
	}
}

// TestUserMessageFoldVirtualList 检查消息离开虚拟视口后恢复展开选择和实际高度。
func TestUserMessageFoldVirtualList(t *testing.T) {
	// 1. 展开或收起首条消息，滚动到末尾让首条移出视口，再滚回首条。
	for _, expanded := range []bool{false, true} {
		t.Run(fmt.Sprint(expanded), func(t *testing.T) {
			d := testDesktop()
			text := strings.Repeat("用户正文\n", 5) + "最后一行"
			for index := range 80 {
				value := fmt.Sprintf("following row %d", index)
				if index == 0 {
					value = text
				}
				d.getSelectedSessionTab().items = append(d.getSelectedSessionTab().items, viewItem{Ordinal: storage.Ordinal(index + 1), Item: &defs.Item{ID: defs.ItemID(fmt.Sprint(index)), Kind: defs.ItemMessage, Message: &defs.Message{From: &defs.Address{Kind: defs.IdentityUser}, Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: value}}}}}})
			}
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Children(func() { d.itemsView(d.getSelectedSessionTab(), c) })
			}, 640, 480)
			d.getSelectedSessionTab().messageList.ScrollTo(0, ui.Start)
			tester.Frame()
			if expanded {
				if err := tester.Click("展开"); err != nil {
					t.Fatal(err)
				}
				tester.Advance(300 * time.Millisecond)
			}
			before, found := tester.Find(text)
			if !found {
				t.Fatal("first message missing")
			}
			d.getSelectedSessionTab().messageList.ScrollTo(79, ui.End)
			tester.Frame()
			if err := tester.Click("following row 79"); err != nil {
				t.Fatal(err)
			}
			tester.Frame()
			if _, found := tester.Find(text); found {
				t.Fatal("first message did not leave the virtual viewport")
			}
			d.getSelectedSessionTab().messageList.ScrollTo(0, ui.Start)
			tester.Frame()
			after, found := tester.Find(text)
			if !found || math.Abs(float64(before.H-after.H)) > 1 {
				t.Fatalf("restored height before=%+v after=%+v found=%v", before, after, found)
			}
		})
	}
}

// TestMarkdownImageSource 验证 Markdown 图片的地址解析和文件来源。
func TestMarkdownImageSource(t *testing.T) {
	for _, tc := range []struct {
		source, path string
		supported    bool
	}{
		{"data:image/png;base64,AAAA", "", true}, {"https://example.com/a.png?size=2", "", true},
		{"http://example.com/a.png", "", true}, {"/tmp/overview.png", "/tmp/overview.png", true},
		{"./output/preview%20one.png", "output/preview one.png", true}, {"preview.png", "preview.png", true},
		{"file:///tmp/chart%23one.png", "/tmp/chart#one.png", true}, {"file://localhost/tmp/图.png", "/tmp/图.png", true},
		{"ftp://example.com/a.png", "", false}, {"file://another-host/tmp/a.png", "", false},
		{"file:relative.png", "", false}, {"//example.com/a.png", "", false}, {"foo%00.png", "", false},
	} {
		t.Run(tc.source, func(t *testing.T) {
			d := testDesktop()
			d.workspace.record = defs.Conversation{ID: "conversation", RootSessionID: "root"}
			tab := d.getSelectedSessionTab()
			tab.sessionID = "root"
			key, err := getImageResourceKey(tab, tc.source)
			if (err == nil) != tc.supported || key.location.Path != tc.path {
				t.Fatalf("image source = %+v, %v", key, err)
			}
			if !tc.supported {
				res := d.getImageResource(tab, tc.source, "")
				if res.Error == "" || res.Retry != nil {
					t.Fatal("unsupported source must not be retried")
				}
			}
			if tc.path != "" && (key.server != d.serverConnection || key.location.ConversationID != "conversation" || key.location.SessionID != "root") {
				t.Fatalf("local image is not bound to its conversation and session: %+v", key)
			}
		})
	}
}

// TestLoadImageHeaders 检查网络图片下载带上 http.headers，并允许跳到别的域名。
func TestLoadImageHeaders(t *testing.T) {
	// 1. 图片服务记录收到的 header；跳转用例让第一个服务重定向到另一个端口的服务。
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name     string
		redirect bool
	}{{"direct", false}, {"cross_origin_redirect", true}} {
		t.Run(tt.name, func(t *testing.T) {
			received := make(chan http.Header, 1)
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				received <- r.Header.Clone()
				w.Write(picture.Bytes())
			}))
			defer target.Close()
			url := target.URL
			if tt.redirect {
				front := httptest.NewServer(http.RedirectHandler(target.URL, http.StatusFound))
				defer front.Close()
				url = front.URL
			}
			// 2. 经 NewDesktop 建立下载客户端，再加载图片。
			d, err := NewDesktop(&DesktopOpt{RuntimeServerStart: cli.RuntimeServerStartOpt{Executable: "openvaala"}, HTTPHeaders: map[string]string{"X-Team": "infra"}})
			if err != nil {
				t.Fatal(err)
			}
			d.ctx = t.Context()
			d.window = &mygo.Window{}
			key := imageResourceKey{url: url}
			d.images = map[imageResourceKey]*imageResource{key: {}}
			d.loadImage(key)
			d.tasks.Wait()
			select {
			case header := <-received:
				if header.Get("X-Team") != "infra" {
					t.Fatalf("headers = %v", header)
				}
			default:
				t.Fatal("image server was not reached")
			}
		})
	}
}

// TestImagePreviewToolbar 检查鼠标、键盘与工具栏对齐，并验证每个入口都保留正确的图片名。
func TestImagePreviewToolbar(t *testing.T) {
	for _, tc := range []struct {
		name, source, thumbnail, title string
		markdown, attachment, escape   bool
	}{
		{"markdown alt", "https://example.test/screenshot.png", "Build results", "Build results", true, false, false},
		{"attachment filename", "data:image/png;base64,fixture", "report.png", "report.png", false, true, true},
		{"URL filename", "https://example.test/run%202.png?width=10", "", "run 2.png", false, false, true},
		{"no name", "data:image/png;base64,fixture", "", "Image preview", false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 从真实图片入口打开，使用缓存位图，不发网络请求。
			d := testDesktop()
			d.preferences.Language = "en"
			d.images[imageResourceKey{url: tc.source}] = &imageResource{Source: ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 1040, 560)))}
			attachment := &defs.Content{Image: &defs.ImageContent{DataURL: tc.source, Alt: tc.thumbnail}}
			var trigger ui.Rect
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Children(func() {
					if tc.markdown {
						d.markdownView(d.getSelectedSessionTab(), c, "", "!["+tc.thumbnail+"]("+tc.source+")", false)
					} else if tc.attachment {
						d.attachmentStrip(d.getSelectedSessionTab(), c, []*defs.Content{attachment}, nil)
					} else {
						row := ui.Row(c).AlignItems(ui.Start)
						trigger = row.Bounds()
						row.Children(func() { d.imageView(d.getSelectedSessionTab(), c, attachment.Image, 100) })
					}
				})
				d.imagePreviewView(c)
			}, 960, 600)
			tester.SetLocale("en")
			tester.SetPreferences(ui.Preferences{ReduceMotion: true})
			if tc.thumbnail != "" {
				if err := tester.Click(tc.thumbnail); err != nil {
					t.Fatal(err)
				}
			} else {
				tester.ClickAt(trigger.X+20, trigger.Y+20)
			}
			// 2. 确认标题文本与五个按钮共用一行，缩放百分比反映实际图片大小。
			if !slices.Contains(tester.Texts(), tc.title) || !tester.HasText("85%") {
				t.Fatalf("viewer with title %q and fit percentage is missing: %q", tc.title, tester.Texts())
			}
			labels := []string{"Fit to window", "Original size", "Zoom out", "Zoom in", "Close"}
			buttons := make([]ui.Rect, len(labels))
			for i, label := range labels {
				r, found := tester.Find(label)
				if !found || r.Y != 29 || r.H != 28 || (i >= 2 && r.W != 28) {
					t.Fatalf("button %q = %+v", label, r)
				}
				buttons[i] = r
			}
			gap := func(a, b ui.Rect) float32 { return b.X - a.X - a.W }
			if gap(buttons[0], buttons[1]) != 4 || gap(buttons[1], buttons[2]) != 8 || gap(buttons[3], buttons[4]) != 8 || buttons[4].X+buttons[4].W != 923 {
				t.Fatalf("toolbar buttons=%+v", buttons)
			}
			if err := tester.Click("Original size"); err != nil {
				t.Fatal(err)
			}
			if !tester.HasText("100%") {
				t.Fatal(tester.Texts())
			}
			if err := tester.Click("Zoom in"); err != nil {
				t.Fatal(err)
			}
			if !tester.HasText("125%") {
				t.Fatal(tester.Texts())
			}
			// 3. 焦点按视觉顺序移动；切回适应窗口并关闭后按钮消失。
			tester.Key(0, ui.KeyTab)
			if !tester.Focused("Close") {
				t.Fatal("zoom in should tab to Close")
			}
			if err := tester.Click("Fit to window"); err != nil {
				t.Fatal(err)
			}
			if !tester.HasText("85%") {
				t.Fatal(tester.Texts())
			}
			tester.SetSize(640, 480)
			if !tester.HasText("54%") {
				t.Fatalf("fit did not follow the resized window: %q", tester.Texts())
			}
			if tc.escape {
				tester.Key(0, ui.KeyEscape)
			} else if err := tester.Click("Close"); err != nil {
				t.Fatal(err)
			}
			if tester.HasText("Zoom in") {
				t.Fatal("viewer is still open")
			}
		})
	}
}

// TestItemSynchronization 检查中断片段及重连快照通过可见正文更新。
func TestItemSynchronization(t *testing.T) {
	// 1. 保存条目始终保留，已撤回的生成片段不再展示。
	for _, kind := range []string{"interrupted", "resynced"} {
		t.Run(kind, func(t *testing.T) {
			d := testDesktop()
			d.workspace.record.ID = "conversation"
			d.getSelectedSessionTab().sessionID = "session"
			saved := &defs.Item{ID: "saved", Kind: defs.ItemMessage, TurnID: "turn", ModelCallID: "model-call", Message: &defs.Message{Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: "saved message"}}}}}
			draft := saved.Clone()
			draft.ID = "draft"
			draft.Message.Content[0].Text.Text = "removed fragment"
			d.getSelectedSessionTab().mergeSavedItems([]runtimeprotocol.LoggedItem{{Ordinal: 1, Item: saved}}, false)
			d.getSelectedSessionTab().mergeStreamingItem(draft, 0, false)
			if kind == "interrupted" {
				d.handleClientEvent(d.serverConnection, &runtimeclient.ItemChanged{ConversationID: "conversation", SessionID: "session", TurnID: "turn", ItemIndex: 0, Type: agent.AgentEventItemInterrupted})
			} else {
				d.handleClientEvent(d.serverConnection, &runtimeclient.SessionSynced{ConversationID: "conversation", SessionID: "session"})
			}
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Children(func() { d.itemsView(d.getSelectedSessionTab(), c) })
			}, 640, 480)
			if tester.HasText("removed fragment") || !tester.HasText("saved message") {
				t.Fatalf("texts=%q", tester.Texts())
			}
		})
	}
}

// TestToolDisclosure 检查过程和工具分别展开，调试结果按 CallID 关联。
func TestToolDisclosure(t *testing.T) {
	// 1. 通过原生点击读取完整工具内容，不以调用方顺序猜配对。
	for _, name := range []string{"bash", "read_file", "apply_patch", "spawn_agent", "send_message", "wait_agent", "interrupt_agent", "list_agents", "read_session_history", "read_command_output", "write_stdin", "stop_command", "list_commands"} {
		t.Run(name, func(t *testing.T) {
			d := testDesktop()
			args := `{"command":"echo native","path":"README.md","patch":"*** Begin Patch\n*** Add File: a\n+line\n*** End Patch","message":"task message"}`
			result := &defs.ToolResult{CallID: "call", Content: json.RawMessage(`{"output":"native output","content":"1: file content","status":"exited","exit_code":0}`)}
			view := viewItem{Item: &defs.Item{ID: "call-item", TurnID: "turn", Kind: defs.ItemToolCall, ToolCall: &defs.ToolCall{CallID: "call", Name: name, Arguments: args, Status: defs.ToolCallReady}}}
			d.getSelectedSessionTab().itemExpanded["tool-call"] = true
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Children(func() { d.toolView(d.getSelectedSessionTab(), c, view.Item.ToolCall, result, view) })
			}, 640, 800)
			tester.Advance(300 * time.Millisecond)
			if !tester.HasText(d.t("process.actions." + name)) {
				t.Fatalf("missing tool: %q", tester.Texts())
			}
		})
	}
}

// TestFinalReplyPresentation 检查中途回复按开关显示，复制只包含真正最终正文。
func TestFinalReplyPresentation(t *testing.T) {
	// 1. 同一 Turn 两次模型回复，缺页时不能冒充最终结果。
	for _, tt := range []struct {
		name                string
		complete, aggregate bool
	}{
		{"partial", false, false}, {"complete", true, false}, {"complete grouped", true, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.preferences.ProcessAggregation.ProgressReplies = tt.aggregate
			first := &defs.Item{ID: "first", TurnID: "turn", ModelCallID: "intermediate", Kind: defs.ItemMessage, Message: &defs.Message{Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: "intermediate text"}}}}}
			last := first.Clone()
			last.ID = "final"
			last.ModelCallID = "final-call"
			last.Message.Content[0].Text.Text = "final text"
			d.getSelectedSessionTab().items = []viewItem{{Item: first, Ordinal: 1}, {Item: last, Ordinal: 2}}
			lastOrdinal := uint64(3)
			if tt.complete {
				lastOrdinal = 2
			}
			d.getSelectedSessionTab().turns["turn"] = defs.Turn{ID: "turn", Status: defs.TurnStatusCompleted, FinalModelCallID: "final-call", ItemsRange: defs.TurnItemRange{FirstOrdinal: 1, LastOrdinal: lastOrdinal}}
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Children(func() { d.itemsView(d.getSelectedSessionTab(), c) })
			}, 640, 480)
			if tester.HasText("复制结果") != tt.complete {
				t.Fatalf("copy eligibility: %q", tester.Texts())
			}
			if !tester.HasText("final text") || tester.HasText("intermediate text") == tt.aggregate {
				t.Fatalf("unexpected replies: %q", tester.Texts())
			}
			if tt.complete {
				if err := tester.Click("复制结果"); err != nil {
					t.Fatal(err)
				}
				if tester.Clipboard() != "final text" {
					t.Fatalf("copy=%q", tester.Clipboard())
				}
			}
			if tt.aggregate {
				if err := tester.Click("1 条 Agent 消息"); err != nil {
					t.Fatal(err)
				}
				tester.Advance(250 * time.Millisecond)
				if !tester.HasText("intermediate text") {
					t.Fatal("intermediate reply unavailable")
				}
			}
		})
	}
}

// TestMessageRowProcessAggregation 检查四类开关、群组成员顺序与轮次边界。
func TestMessageRowProcessAggregation(t *testing.T) {
	items := []viewItem{
		{Item: &defs.Item{ID: "user", TurnID: "turn", Kind: defs.ItemMessage, Message: &defs.Message{From: &defs.Address{Kind: defs.IdentityUser}}}},
		{Item: &defs.Item{ID: "reasoning", TurnID: "turn", Kind: defs.ItemReasoning}},
		{Item: &defs.Item{ID: "call", TurnID: "turn", Kind: defs.ItemToolCall, ToolCall: &defs.ToolCall{CallID: "call"}}},
		{Item: &defs.Item{ID: "result", TurnID: "turn", Kind: defs.ItemToolResult, ToolResult: &defs.ToolResult{CallID: "call"}}},
		{Item: &defs.Item{ID: "progress", TurnID: "turn", Kind: defs.ItemMessage, ModelCallID: "first", Message: &defs.Message{}}},
		{Item: &defs.Item{ID: "child", TurnID: "turn", Kind: defs.ItemMessage, Message: &defs.Message{AgentSender: &defs.AgentSender{Relation: defs.AgentRelationChild}}}},
		{Item: &defs.Item{ID: "finished", TurnID: "turn", Kind: defs.ItemMessage, Message: &defs.Message{AgentSender: &defs.AgentSender{Relation: defs.AgentRelationChild}, Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: "子 Agent 已完成"}}}}}},
		{Item: &defs.Item{ID: "parent", TurnID: "turn", Kind: defs.ItemMessage, Message: &defs.Message{AgentSender: &defs.AgentSender{Relation: defs.AgentRelationAncestor}}}},
		{Item: &defs.Item{ID: "final", TurnID: "turn", Kind: defs.ItemMessage, ModelCallID: "last", Message: &defs.Message{}}},
		{Item: &defs.Item{ID: "next", TurnID: "next-turn", Kind: defs.ItemReasoning}},
		{Item: &defs.Item{ID: "no-turn", Kind: defs.ItemReasoning}},
	}
	for _, tt := range []struct {
		name    string
		set     func(*processAggregation)
		want    string
		toolRow int
	}{
		{"defaults", nil, "user [reasoning call] progress [child finished] parent final [next] no-turn", 1},
		{"reasoning off", func(a *processAggregation) { a.Reasoning = false }, "user reasoning [call] progress [child finished] parent final next no-turn", 2},
		{"tools off", func(a *processAggregation) { a.Tools = false }, "user [reasoning] call progress [child finished] parent final [next] no-turn", 2},
		{"progress replies on", func(a *processAggregation) { a.ProgressReplies = true }, "user [reasoning call progress child finished] parent final [next] no-turn", 1},
		{"subagent messages off", func(a *processAggregation) { a.SubagentMessages = false }, "user [reasoning call] progress child finished parent final [next] no-turn", 1},
		{"all off", func(a *processAggregation) { *a = processAggregation{} }, "user reasoning call progress child finished parent final next no-turn", 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			aggregation := defaultPreferences().ProcessAggregation
			if tt.set != nil {
				tt.set(&aggregation)
			}
			rows, results := buildMessageRows(items, nil, aggregation)
			var labels []string
			for rowIndex, row := range rows {
				if len(row.ProcessGroupIndexes) == 0 {
					labels = append(labels, string(items[row.Index].Item.ID))
					continue
				}
				var members []string
				for _, index := range row.ProcessGroupIndexes {
					members = append(members, string(items[index].Item.ID))
					if got := getMessageRowIndex(rows, items, index); got != rowIndex {
						t.Fatalf("member %s jumped to row %d, want %d", items[index].Item.ID, got, rowIndex)
					}
				}
				labels = append(labels, "["+strings.Join(members, " ")+"]")
			}
			if got := strings.Join(labels, " "); got != tt.want {
				t.Fatalf("rows %q, want %q", got, tt.want)
			}
			if results["call"] != items[3].Item.ToolResult || getMessageRowIndex(rows, items, 3) != tt.toolRow {
				t.Fatal("tool result not paired and located with its call")
			}
		})
	}
}

// TestLiveProgressReplyAggregation 检查轮次未完成时，只有后续模型动作才会把前一条回复移入过程组。
func TestLiveProgressReplyAggregation(t *testing.T) {
	for _, tt := range []struct {
		name   string
		next   defs.Item
		groups bool
	}{
		{"reasoning", defs.Item{Kind: defs.ItemReasoning}, true},
		{"tool call", defs.Item{Kind: defs.ItemToolCall, ToolCall: &defs.ToolCall{CallID: "call"}}, true},
		{"next reply", defs.Item{Kind: defs.ItemMessage, ModelCallID: "last", Message: &defs.Message{}}, true},
		{"child notice", defs.Item{Kind: defs.ItemMessage, Message: &defs.Message{AgentSender: &defs.AgentSender{Relation: defs.AgentRelationChild}}}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			aggregation := defaultPreferences().ProcessAggregation
			aggregation.ProgressReplies = true
			items := []viewItem{{Streaming: true, Item: &defs.Item{ID: "reply", TurnID: "turn", Kind: defs.ItemMessage, ModelCallID: "first", Message: &defs.Message{}}}}
			before, _ := buildMessageRows(items, nil, aggregation)
			if len(before[0].ProcessGroupIndexes) != 0 {
				t.Fatal("newest reply was grouped before any later model activity")
			}
			tt.next.ID, tt.next.TurnID = "next", "turn"
			items = append(items, viewItem{Item: &tt.next, Streaming: true})
			after, _ := buildMessageRows(items, nil, aggregation)
			if got := len(after[0].ProcessGroupIndexes) > 0; got != tt.groups || before[0].Key != after[0].Key {
				t.Fatalf("reply row changed unexpectedly: before=%+v after=%+v", before, after)
			}
			if tt.next.ModelCallID != "" && (len(after) != 2 || len(after[1].ProcessGroupIndexes) != 0) {
				t.Fatalf("latest reply was swallowed: %+v", after)
			}
		})
	}
}

// TestForkSourceNavigation 检查分叉和子 Agent 来源通过真实原生控件进入正确目标。
func TestForkSourceNavigation(t *testing.T) {
	// 1. 用户分叉进入来源对话；子 Agent 分界进入原父 Session。
	for _, userFork := range []bool{false, true} {
		name := "agent fork"
		if userFork {
			name = "conversation fork"
		}
		t.Run(name, func(t *testing.T) {
			d := testDesktop()
			source := defs.Conversation{ID: "source-conversation", RootSessionID: "source-session", Title: "source title"}
			d.conversations = []dao.ConversationListEntry{{Conversation: source}}
			d.workspace.sessionInfos = []runtime.SessionRuntimeInfo{{Session: defs.Session{ID: source.RootSessionID, ConversationID: source.ID, TaskName: "parent task"}}}
			fork := &defs.SessionFork{SourceSessionID: source.RootSessionID}
			label := "Session source-session"
			if userFork {
				fork.SourceConversationID = source.ID
				fork.SourceEndOrdinal = 2
				label = "来源对话  source-conversation"
			}
			view := viewItem{Item: &defs.Item{ID: "fork", Kind: defs.ItemSessionFork, SessionFork: fork}}
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Children(func() { d.itemView(d.getSelectedSessionTab(), c, view, nil, nil, 640) })
			}, 640, 480)
			if err := tester.Click(label); err != nil {
				t.Fatal(err)
			}
			finishTestNavigation(t, d)
			if d.getSelectedSessionTab().workspace.record.ID != source.ID || d.getSelectedSessionTab().sessionID != source.RootSessionID {
				t.Fatalf("navigation=%+v", d.getSelectedSessionTab().getReadingTarget())
			}
			if d.workspace.record.Title != "source title" {
				t.Fatalf("wrong conversation after navigation: %+v", d.workspace.record)
			}
		})
	}
}

// TestHistoryPagingGesture 用原生输入在短页或页首请求上一页。
func TestHistoryPagingGesture(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cursor storage.Ordinal
		key    ui.Key
		repeat bool
	}{
		{name: "short page wheel", cursor: 8}, {name: "next gesture at same top", cursor: 8, repeat: true}, {name: "no older history"}, {name: "up key", cursor: 8, key: ui.KeyUp}, {name: "page up", cursor: 8, key: ui.KeyPageUp}, {name: "home", cursor: 8, key: ui.KeyHome},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 首屏只有一条消息，等待布局稳定时不会自行翻页。
			d := testDesktop()
			client := &historyPageClient{}
			d.window = &mygo.Window{}
			d.client, d.getSelectedSessionTab().readingCtx, d.getSelectedSessionTab().readingReady = client, t.Context(), true
			d.getSelectedSessionTab().itemCursor = tc.cursor
			row := func(n int) runtimeprotocol.LoggedItem {
				return runtimeprotocol.LoggedItem{Ordinal: storage.Ordinal(n), Item: &defs.Item{ID: defs.ItemID(fmt.Sprint(n)), Kind: defs.ItemMessage, Message: &defs.Message{Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: fmt.Sprintf("history %d", n)}}}}}}
			}
			d.getSelectedSessionTab().mergeSavedItems([]runtimeprotocol.LoggedItem{row(9)}, false)
			tt := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Children(func() { d.itemsView(d.getSelectedSessionTab(), c) })
			}, 640, 480)
			tt.Frame()
			d.tasks.Wait()
			if len(client.requests) != 0 {
				t.Fatalf("layout requested history: %v", client.requests)
			}
			// 2. 到顶手势只读取一页，之后的滚动不能重复已有请求。
			if tc.key != 0 {
				tt.ClickAt(320, 280)
				tt.Key(0, tc.key)
			} else {
				tt.Wheel(320, 280, 0, -1)
			}
			d.tasks.Wait()
			if tc.cursor == 0 {
				if len(client.requests) != 0 {
					t.Fatal(client.requests)
				}
				return
			}
			if len(client.requests) != 1 || client.requests[0].Cursor != tc.cursor {
				t.Fatalf("requests=%v", client.requests)
			}
			// 即使是间隔较久的下一串输入，也不能并发发出第二个请求。
			tt.Advance(time.Second)
			for range 4 {
				tt.Scroll(320, 280, 0, -1)
			}
			d.tasks.Wait()
			if len(client.requests) != 1 {
				t.Fatalf("in-flight requests: %v", client.requests)
			}
			if !tc.repeat {
				return
			}
			// 3. 页返回后同一串触控板事件不追拉；停手后轻滚一次使用新游标。
			d.handleHistoryPage(d.getSelectedSessionTab(), d.getSelectedSessionTab().getReadingTarget(), runtimeclient.ListItemsResult{Items: []runtimeprotocol.LoggedItem{row(8)}, NextCursor: 7}, nil)
			tt.Frame()
			tt.Scroll(320, 280, 0, -1)
			d.tasks.Wait()
			if len(client.requests) != 1 {
				t.Fatalf("same gesture burst: %v", client.requests)
			}
			tt.Advance(time.Second)
			tt.Scroll(320, 280, 0, -1)
			d.tasks.Wait()
			if len(client.requests) != 2 || client.requests[1].Cursor != 7 {
				t.Fatalf("next gesture: %v", client.requests)
			}
		})
	}
}

// TestHistoryPrependReading 检查变高消息顶部追加历史后可见消息的像素位置不跳。
func TestHistoryPrependReading(t *testing.T) {
	// 1. 显示中间消息，再按真实 ordinal 合入更早一页。
	for _, multiline := range []bool{false, true} {
		name := "single line"
		if multiline {
			name = "variable height"
		}
		t.Run(name, func(t *testing.T) {
			d := testDesktop()
			makeItem := func(index int) runtimeprotocol.LoggedItem {
				text := fmt.Sprintf("history-row-%d", index)
				if multiline && index%3 == 0 {
					text += "\n\nsecond paragraph\n\nthird paragraph"
				}
				return runtimeprotocol.LoggedItem{Ordinal: storage.Ordinal(index), Item: &defs.Item{ID: defs.ItemID(fmt.Sprint(index)), Kind: defs.ItemMessage, Message: &defs.Message{Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: text}}}}}}
			}
			page := []runtimeprotocol.LoggedItem{}
			for index := 11; index <= 70; index++ {
				page = append(page, makeItem(index))
			}
			d.getSelectedSessionTab().mergeSavedItems(page, false)
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Children(func() { d.itemsView(d.getSelectedSessionTab(), c) })
			}, 640, 700)
			d.getSelectedSessionTab().messageList.ScrollTo(20, ui.Start)
			tester.Frame()
			before, ok := tester.Find("history-row-31")
			if !ok {
				t.Fatal("anchor missing before prepend")
			}
			older := []runtimeprotocol.LoggedItem{}
			for index := 1; index <= 10; index++ {
				older = append(older, makeItem(index))
			}
			d.getSelectedSessionTab().mergeSavedItems(older, false)
			tester.Frame()
			after, ok := tester.Find("history-row-31")
			if !ok || math.Abs(float64(before.Y-after.Y)) > 1 {
				t.Fatalf("anchor moved: before=%+v after=%+v present=%v", before, after, ok)
			}
		})
	}
}

// TestConversationTurnProgress 检查阅读中的 Turn 始终显示运行提示，并随终态立即消失。
func TestConversationTurnProgress(t *testing.T) {
	for _, tc := range []struct {
		name, lang, label, processLabel string
		turnEnd                         defs.TurnStatus
	}{
		{"完成", "en", "Running", "1 tool call", defs.TurnStatusCompleted},
		{"中断", "zh-CN", "运行中", "执行 1 次工具", defs.TurnStatusInterrupted},
		{"失败", "en", "Running", "1 tool call", defs.TurnStatusFailed},
		{"结束但未落盘", "en", "Running", "1 tool call", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.preferences.Language = tc.lang
			d.workspace.record = defs.Conversation{ID: "conversation", Title: "A conversation", RootSessionID: "root"}
			d.getSelectedSessionTab().sessionID = "root"
			d.getSelectedSessionTab().readingReady = true
			info := runtime.SessionRuntimeInfo{Session: defs.Session{ID: "root", ConversationID: d.workspace.record.ID}}
			d.workspace.sessionInfos = []runtime.SessionRuntimeInfo{info}
			tester := ui.NewTester(func(c *ui.Context) { d.applyAppearance(c); d.conversationView(c) }, 960, 440)
			tester.SetPreferences(ui.Preferences{ReduceMotion: true})
			check := func(stage string, want bool) ui.Rect {
				t.Helper()
				tester.Frame()
				bounds, shown := tester.Find(tc.label)
				if shown != want {
					t.Errorf("%s：运行提示可见=%v，预期 %v；%q", stage, shown, want, tester.Texts())
				}
				return bounds
			}
			check("空闲", false)
			info.ActiveTurnID = "turn"
			d.handleClientEvent(d.serverConnection, &runtimeclient.SessionStatusChanged{ConversationID: d.workspace.record.ID, Info: info})
			check("等待首个 token，列表还没有消息", true)
			// 让历史超过一屏，仍应能在列表尾看到提示。
			for i := range 20 {
				id := fmt.Sprintf("Previous message %02d", i)
				d.getSelectedSessionTab().items = append(d.getSelectedSessionTab().items, viewItem{Ordinal: storage.Ordinal(i + 1), Item: &defs.Item{ID: defs.ItemID(id), Kind: defs.ItemMessage, Message: &defs.Message{Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: id}}}}}})
			}
			d.handleClientEvent(d.serverConnection, &runtimeclient.ItemChanged{ConversationID: d.workspace.record.ID, SessionID: "root", TurnID: "turn", Type: agent.AgentEventItemStarted, Item: &defs.Item{ID: "tool", TurnID: "turn", Kind: defs.ItemToolCall, ToolCall: &defs.ToolCall{CallID: "read", Name: "read_file", Arguments: `{"path":"README.md"}`}}})
			progress := check("执行工具", true)
			process, found := tester.Find(tc.processLabel)
			if !found || progress.X != process.X || progress.H != process.H {
				t.Errorf("运行提示与过程标题应同列、同字号：过程标题=%+v，提示=%+v", process, progress)
			}
			reply := &defs.Item{
				ID:          "reply",
				TurnID:      "turn",
				ModelCallID: "model",
				Kind:        defs.ItemMessage,
				Message: &defs.Message{
					From:    &defs.Address{Kind: defs.IdentityAgent},
					Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: "The reply is streaming."}}},
				},
			}
			d.handleClientEvent(d.serverConnection, &runtimeclient.ItemChanged{ConversationID: d.workspace.record.ID, SessionID: "root", TurnID: "turn", ItemIndex: 1, Type: agent.AgentEventItemStarted, Item: reply})
			progress = check("流式正文", true)
			if reply, found := tester.Find("The reply is streaming."); !found || progress.Y < reply.Y+reply.H || progress.X != process.X {
				t.Errorf("运行提示应位于流式正文下方，并与过程标题同列：回复=%+v，过程标题=%+v，提示=%+v", reply, process, progress)
			}
			// 内容订阅的终态可能先于 Session 状态更新，仍在同一帧撤掉提示。
			d.handleClientEvent(d.serverConnection, &runtimeclient.TurnFinished{ConversationID: d.workspace.record.ID, SessionID: "root", TurnID: "turn", Status: tc.turnEnd})
			check("终态已到，Session 快照尚未清掉活动 Turn", false)
			if !tester.HasText("The reply is streaming.") || d.getSelectedSessionTab().turns["turn"].Status != tc.turnEnd {
				t.Fatalf("自主轮结束后应保留正文和终态：%q，%+v", tester.Texts(), d.getSelectedSessionTab().turns["turn"])
			}
		})
	}
}

// TestProcessSummary 检查同一组在两种语言的计数顺序、动作和失败提示。
func TestProcessSummary(t *testing.T) {
	for _, tc := range []struct{ lang, counts, action, failure string }{
		{"en", "2 tool calls, 1 reasoning step, 1 agent message", "Read .../root/src/main.go", "A tool call in this group failed"},
		{"zh-CN", "执行 2 次工具，思考 1 次，1 条 Agent 消息", "读取 .../root/src/main.go", "此组中有工具调用失败"},
	} {
		t.Run(tc.lang, func(t *testing.T) {
			d := testDesktop()
			d.preferences.Language = tc.lang
			d.getSelectedSessionTab().turns["t"] = defs.Turn{Status: defs.TurnStatusRunning}
			for i, item := range []*defs.Item{
				{Kind: defs.ItemReasoning, Reasoning: &defs.Reasoning{}}, {Kind: defs.ItemMessage, Message: &defs.Message{}},
				{Kind: defs.ItemToolCall, ToolCall: &defs.ToolCall{CallID: "failed", Name: "bash"}}, {Kind: defs.ItemToolResult, ToolResult: &defs.ToolResult{CallID: "failed", Error: &defs.ToolError{Message: "failed"}}},
				{Kind: defs.ItemToolCall, ToolCall: &defs.ToolCall{CallID: "read", Name: "read_file", Arguments: `{"path":"/workspace/root/src/main.go"}`, Status: defs.ToolCallReady}},
			} {
				item.TurnID = "t"
				item.ID = defs.ItemID(fmt.Sprint(i))
				d.getSelectedSessionTab().items = append(d.getSelectedSessionTab().items, viewItem{Item: item})
			}
			tt := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Children(func() { d.itemsView(d.getSelectedSessionTab(), c) })
			}, 720, 180)
			if !tt.HasText(tc.counts) || !tt.HasText(tc.action) || !tt.HasText(tc.failure) {
				t.Fatal(tt.Texts())
			}
		})
	}
}

// TestProcessGroupHistoryAndTurnJump 检查翻页保留过程组锚点，跳转优先选轮次输入。
func TestProcessGroupHistoryAndTurnJump(t *testing.T) {
	for _, tt := range []struct {
		name     string
		addInput bool
	}{
		{"jump to loaded process", false},
		{"jump to turn input", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.getSelectedSessionTab().readingReady = true
			reasoning := func(id defs.ItemID, ordinal storage.Ordinal) runtimeprotocol.LoggedItem {
				return runtimeprotocol.LoggedItem{Ordinal: ordinal, Item: &defs.Item{ID: id, TurnID: "turn", Kind: defs.ItemReasoning, Reasoning: &defs.Reasoning{Summary: []string{string(id)}}}}
			}
			page := []runtimeprotocol.LoggedItem{reasoning("first loaded reasoning", 3), reasoning("second loaded reasoning", 4)}
			for ordinal := 5; ordinal <= 50; ordinal++ {
				id := fmt.Sprintf("later-%d", ordinal)
				page = append(page, runtimeprotocol.LoggedItem{Ordinal: storage.Ordinal(ordinal), Item: &defs.Item{ID: defs.ItemID(id), Kind: defs.ItemMessage, Message: &defs.Message{Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: id}}}}}})
			}
			d.handleHistoryPage(d.getSelectedSessionTab(), d.getSelectedSessionTab().getReadingTarget(), runtimeclient.ListItemsResult{Items: page, NextCursor: 3}, nil)
			d.getSelectedSessionTab().turns["turn"] = defs.Turn{ID: "turn", ItemsRange: defs.TurnItemRange{FirstOrdinal: 1, LastOrdinal: 4}}
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Children(func() { d.itemsView(d.getSelectedSessionTab(), c) })
			}, 640, 600)
			// 1. 输入尚未加载时，跳到已显示的组并展开。
			d.getSelectedSessionTab().turnJumpRequested = "turn"
			tester.Frame()
			first, _ := d.getSelectedSessionTab().messageList.Visible()
			if first != 0 || !tester.HasText("思考 2 次") || len(d.pendingToasts) != 0 {
				t.Fatalf("turn jump missed group: first=%d, texts=%q", first, tester.Texts())
			}
			if err := tester.Click("思考 2 次"); err != nil {
				t.Fatal(err)
			}
			tester.Advance(300 * time.Millisecond)
			if err := tester.Click("思考完成"); err != nil {
				t.Fatal(err)
			}
			tester.Advance(300 * time.Millisecond)
			beforeRows, _ := buildMessageRows(d.getSelectedSessionTab().items, d.getSelectedSessionTab().historyPageSeams, d.preferences.ProcessAggregation)
			before, visible := tester.Find("思考 2 次")
			if !visible || !tester.HasText("first loaded reasoning") {
				t.Fatalf("missing expanded group: %q", tester.Texts())
			}
			// 2. 更早的同轮思考不吞掉当前组，已展开的组仍在相同位置。
			older := []runtimeprotocol.LoggedItem{reasoning("older reasoning", 2)}
			if tt.addInput {
				older = append(older, runtimeprotocol.LoggedItem{Ordinal: 1, Item: &defs.Item{ID: "input", TurnID: "turn", Kind: defs.ItemMessage, Message: &defs.Message{From: &defs.Address{Kind: defs.IdentityUser}, Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: "turn input"}}}}}})
			}
			d.handleHistoryPage(d.getSelectedSessionTab(), d.getSelectedSessionTab().getReadingTarget(), runtimeclient.ListItemsResult{Items: older}, nil)
			tester.Frame()
			afterRows, _ := buildMessageRows(d.getSelectedSessionTab().items, d.getSelectedSessionTab().historyPageSeams, d.preferences.ProcessAggregation)
			after, visible := tester.Find("思考 2 次")
			if !visible || math.Abs(float64(before.Y-after.Y)) > 1 || afterRows[len(older)].Key != beforeRows[0].Key || !tester.HasText("first loaded reasoning") {
				t.Fatalf("group did not stay expanded at the anchor: before=%+v after=%+v rows=%+v texts=%q", before, after, afterRows[:len(older)+1], tester.Texts())
			}
			// 3. 再次跳转时，已加载输入优先；没有该输入则到轮次首组。
			d.getSelectedSessionTab().turnJumpRequested = "turn"
			tester.Frame()
			first, _ = d.getSelectedSessionTab().messageList.Visible()
			if first != 0 || tester.HasText("turn input") != tt.addInput {
				t.Fatalf("turn jump first=%d texts=%q", first, tester.Texts())
			}
		})
	}
}

// TestRealtimeItemFade 检查真实保存事件只在首次出现淡入，历史不播放。
func TestRealtimeItemFade(t *testing.T) {
	// 1. 对比原生实际像素，不仅检查是否存有计时字段。
	for _, tt := range []struct {
		name           string
		live           bool
		osReduceMotion bool
	}{
		{"live", true, false},
		{"history", false, false},
		{"live with OS motion preference", true, true},
		{"history with OS motion preference", false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.workspace.record.ID = "c"
			d.getSelectedSessionTab().sessionID = "s"
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Children(func() { d.itemsView(d.getSelectedSessionTab(), c) })
			}, 640, 400)
			tester.SetPreferences(ui.Preferences{ReduceMotion: tt.osReduceMotion})
			item := runtimeprotocol.LoggedItem{Ordinal: 1, Item: &defs.Item{ID: "live", Kind: defs.ItemMessage, Message: &defs.Message{Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: "new native message"}}}}}}
			if tt.live {
				d.handleClientEvent(d.serverConnection, &runtimeclient.ItemsSaved{ConversationID: "c", SessionID: "s", Items: []runtimeprotocol.LoggedItem{item}})
			} else {
				d.handleClientEvent(d.serverConnection, &runtimeclient.SessionSynced{ConversationID: "c", SessionID: "s", Items: []runtimeprotocol.LoggedItem{item}})
			}
			tester.Frame()
			before := append([]byte(nil), tester.Image().Pix...)
			tester.Advance(200 * time.Millisecond)
			after := tester.Image().Pix
			if bytes.Equal(before, after) == tt.live {
				t.Fatalf("unexpected animation live=%v", tt.live)
			}
			stable := append([]byte(nil), after...)
			tester.Advance(time.Second)
			if !bytes.Equal(stable, tester.Image().Pix) {
				t.Fatal("item animation replayed")
			}
		})
	}
}

// TestJumpToLatest 检查回底动作到达最新消息并恢复追随。
func TestJumpToLatest(t *testing.T) {
	// 1. 原生滚动离开底部，再点击产品入口。
	for _, row := range []int{20, 40} {
		t.Run(fmt.Sprint(row), func(t *testing.T) {
			d := testDesktop()
			for index := range 80 {
				d.getSelectedSessionTab().items = append(d.getSelectedSessionTab().items, viewItem{Ordinal: storage.Ordinal(index + 1), Item: &defs.Item{ID: defs.ItemID(fmt.Sprint(index)), Kind: defs.ItemMessage, Message: &defs.Message{Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: fmt.Sprintf("reading row %d", index)}}}}}})
			}
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Children(func() { d.itemsView(d.getSelectedSessionTab(), c) })
			}, 640, 480)
			tester.SetLocale("zh-Hans")
			d.getSelectedSessionTab().messageList.ScrollTo(row, ui.Start)
			tester.Frame()
			if err := tester.Click("回到底部"); err != nil {
				t.Fatal(err)
			}
			tester.Advance(200 * time.Millisecond)
			if !d.getSelectedSessionTab().messageList.AtEnd() || !tester.HasText("reading row 79") {
				t.Fatal("jump did not reach newest row")
			}
		})
	}
}

// TestMessageSharedSelection 检查跨 Markdown 段及跨消息的真实拖选保留全部正文。
func TestMessageSharedSelection(t *testing.T) {
	// 1. 用鼠标坐标拖过两块正文，再执行原生复制快捷键。
	for _, separate := range []bool{false, true} {
		name := "paragraphs"
		if separate {
			name = "messages"
		}
		t.Run(name, func(t *testing.T) {
			d := testDesktop()
			texts := []string{"first selection paragraph\n\nlast selection paragraph"}
			if separate {
				texts = []string{"first selection paragraph", "last selection paragraph"}
			}
			for index, text := range texts {
				d.getSelectedSessionTab().items = append(d.getSelectedSessionTab().items, viewItem{Ordinal: storage.Ordinal(index + 1), Item: &defs.Item{ID: defs.ItemID(fmt.Sprint(index)), Kind: defs.ItemMessage, Message: &defs.Message{Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: text}}}}}})
			}
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Children(func() { d.itemsView(d.getSelectedSessionTab(), c) })
			}, 700, 600)
			first, ok := tester.Find("first selection paragraph")
			if !ok {
				t.Fatal("first paragraph missing")
			}
			last, ok := tester.Find("last selection paragraph")
			if !ok {
				t.Fatal("last paragraph missing")
			}
			tester.Press(first.X+1, first.Y+first.H/2)
			tester.Move(last.X+last.W-1, last.Y+last.H/2)
			tester.Release(last.X+last.W-1, last.Y+last.H/2)
			tester.Command("copy")
			copied := tester.Clipboard()
			if !strings.Contains(copied, "first selection paragraph") || !strings.Contains(copied, "last selection paragraph") {
				t.Fatalf("incomplete selection copy %q", copied)
			}
		})
	}
}

// TestSessionLinkDuringListBuild 检查消息内来源链接切换目标时原列表仍能安全完成后续行构建。
func TestSessionLinkDuringListBuild(t *testing.T) {
	// 1. 来源链接在虚拟列表内，后面还保留实际可见消息；不缩减为独立单控件测试。
	for _, sourceKind := range []string{"session fork", "agent tool"} {
		t.Run(sourceKind, func(t *testing.T) {
			d := testDesktop()
			d.workspace.record = defs.Conversation{ID: "conversation", RootSessionID: "root"}
			d.getSelectedSessionTab().sessionID = "root"
			d.openSessionTab(d.workspace, d.workspace.layout, "task")
			seed := func() {
				d.workspace.sessionInfos = []runtime.SessionRuntimeInfo{{Session: defs.Session{ID: "root", ConversationID: "conversation"}}, {Session: defs.Session{ID: "task", ConversationID: "conversation", ParentSessionID: "root"}}}
				source := &defs.Item{ID: "source", Kind: defs.ItemSessionFork, SessionFork: &defs.SessionFork{SourceSessionID: "root"}}
				if sourceKind == "agent tool" {
					source = &defs.Item{ID: "source", Kind: defs.ItemToolCall, ToolCall: &defs.ToolCall{CallID: "spawn", Name: "send_message", Arguments: `{"session_id":"root","message":"navigate"}`, Status: defs.ToolCallReady}}
					d.getSelectedSessionTab().itemExpanded["tool-spawn"] = true
				}
				d.getSelectedSessionTab().items = []viewItem{{Ordinal: 1, Item: source}}
				for index := range 3 {
					d.getSelectedSessionTab().items = append(d.getSelectedSessionTab().items, viewItem{Ordinal: storage.Ordinal(index + 2), Item: &defs.Item{ID: defs.ItemID(fmt.Sprintf("following-%d", index)), Kind: defs.ItemMessage, Message: &defs.Message{Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: fmt.Sprintf("following row %d", index)}}}}}})
				}
			}
			seed()
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Children(func() { d.itemsView(d.getSelectedSessionTab(), c) })
			}, 700, 1600)
			for range 3 {
				if err := tester.Click("Session root"); err != nil {
					t.Fatal(err)
				}
				if len(d.workspace.layout.tabs) != 2 {
					t.Fatal("link should select an existing tab")
				}
				if d.getSelectedSessionTab().sessionID != "root" {
					t.Fatalf("target=%+v", d.getSelectedSessionTab().getReadingTarget())
				}
				d.openSessionTab(d.workspace, d.workspace.layout, "task")
				if len(d.workspace.layout.tabs) != 2 {
					t.Fatal("link should select an existing tab")
				}
				seed()
				tester.Frame()
			}
		})
	}
}

// TestErrorCallouts 检查模型错误按 Turn 合并成一组并带重新发送操作，中断只给警告条目。
func TestErrorCallouts(t *testing.T) {
	modelError := func(id, message string) viewItem {
		return viewItem{Item: &defs.Item{ID: defs.ItemID(id), TurnID: "turn", Kind: defs.ItemModelError, ModelError: &defs.ModelError{Code: "rate_limit", Message: message}}}
	}
	for _, tt := range []struct {
		name    string
		items   []viewItem
		want    []string
		details []string
		rows    int
		resend  bool
	}{
		{"model error", []viewItem{modelError("error", "upstream timeout")}, []string{"模型调用失败"}, []string{"rate_limit: upstream timeout"}, 1, true},
		{"adjacent errors merge", []viewItem{modelError("first", "first failure"), modelError("second", "second failure")}, []string{"模型调用失败", "×2"}, []string{"first failure", "second failure"}, 1, true},
		{"interrupted", []viewItem{{Item: &defs.Item{ID: "stop", TurnID: "turn", Kind: defs.ItemTurnInterrupted}}}, []string{"这一轮已中断"}, nil, 1, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			for index := range tt.items {
				tt.items[index].Ordinal = storage.Ordinal(index + 1)
			}
			d.getSelectedSessionTab().items = tt.items
			if rows, _ := buildMessageRows(d.getSelectedSessionTab().items, nil, d.preferences.ProcessAggregation); len(rows) != tt.rows {
				t.Fatalf("rows=%d want %d", len(rows), tt.rows)
			}
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Children(func() { d.itemsView(d.getSelectedSessionTab(), c) })
			}, 640, 480)
			for _, want := range tt.want {
				if !tester.HasText(want) {
					t.Fatalf("missing %q: %q", want, tester.Texts())
				}
			}
			for _, detail := range tt.details {
				if tester.HasText(detail) {
					t.Fatalf("detail %q visible while collapsed", detail)
				}
			}
			if _, found := tester.Find("重新发送"); found != tt.resend {
				t.Fatalf("resend action mismatch: %q", tester.Texts())
			}
			if len(tt.details) == 0 {
				return
			}
			if err := tester.Click("模型调用失败"); err != nil {
				t.Fatal(err)
			}
			tester.Advance(300 * time.Millisecond)
			for _, detail := range tt.details {
				if !tester.HasText(detail) {
					t.Fatalf("missing detail %q: %q", detail, tester.Texts())
				}
			}
		})
	}
}

// TestItemActivityTitles 检查各类条目的标题行和用户卡片「从这里重来」的出现条件。
func TestItemActivityTitles(t *testing.T) {
	text := func(value string) []*defs.Content {
		return []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: value}}}
	}
	user := func(ordinal storage.Ordinal) viewItem {
		return viewItem{Ordinal: ordinal, Item: &defs.Item{ID: "user", TurnID: "turn", Kind: defs.ItemMessage, Message: &defs.Message{From: &defs.Address{Kind: defs.IdentityUser}, Content: text("user text")}}}
	}
	for _, tt := range []struct {
		name    string
		item    viewItem
		session defs.SessionID
		want    []string
		fork    bool
	}{
		{"thinking", viewItem{Streaming: true, Item: &defs.Item{ID: "r", Kind: defs.ItemReasoning, Reasoning: &defs.Reasoning{}}}, "root", []string{"思考中"}, false},
		{"thought", viewItem{Item: &defs.Item{ID: "r", Kind: defs.ItemReasoning, Reasoning: &defs.Reasoning{Status: defs.ReasoningCompleted}}}, "root", []string{"思考完成"}, false},
		{"interrupted thought", viewItem{Item: &defs.Item{ID: "r", Kind: defs.ItemReasoning, Reasoning: &defs.Reasoning{Status: defs.ReasoningInterrupted}}}, "root", []string{"思考已中断"}, false},
		{"summary", viewItem{Item: &defs.Item{ID: "s", Kind: defs.ItemContextSummary, ContextSummary: &defs.ContextSummary{Text: "summary"}}}, "root", []string{"上下文已压缩"}, false},
		{"skill", viewItem{Item: &defs.Item{ID: "k", Kind: defs.ItemSkillInstruction, SkillInstruction: &defs.SkillInstruction{Name: "review"}}}, "root", []string{"加载 Skill"}, false},
		{"agents", viewItem{Item: &defs.Item{ID: "a", Kind: defs.ItemAgentsInstruction, AgentsInstruction: &defs.AgentsInstruction{Path: "AGENTS.md"}}}, "root", []string{"加载目录规则"}, false},
		{"client instruction", viewItem{Item: &defs.Item{ID: "c", Kind: defs.ItemClientInstruction, ClientInstruction: &defs.ClientInstruction{Text: "boundary"}}}, "root", []string{"客户端指令"}, false},
		{"hook", viewItem{Item: &defs.Item{ID: "h", Kind: defs.ItemHookRun, HookRun: &defs.HookRun{ID: "run", Status: defs.HookRunBlocked, Event: "pre_tool_use", Handler: "guard.sh"}}}, "root", []string{"Hook 事件", "Blocked"}, false},
		{"model change", viewItem{Item: &defs.Item{ID: "m", Kind: defs.ItemModelChange, ModelChange: &defs.ModelChange{PreviousModel: defs.ModelRef{ProviderID: "p", ModelID: "a"}, Model: defs.ModelRef{ProviderID: "p", ModelID: "b"}}}}, "root", []string{"模型从"}, false},
		{"unknown", viewItem{Item: &defs.Item{ID: "u", Kind: "mystery"}}, "root", []string{"未知类型的记录：mystery"}, false},
		{"saved root user message", user(1), "root", []string{"user text"}, true},
		{"unsaved user message", user(0), "root", []string{"user text"}, false},
		{"sub session user message", user(1), "task", []string{"user text"}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.workspace.record = defs.Conversation{ID: "conversation", RootSessionID: "root"}
			d.getSelectedSessionTab().sessionID = tt.session
			d.getSelectedSessionTab().items = []viewItem{tt.item}
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Children(func() { d.itemsView(d.getSelectedSessionTab(), c) })
			}, 640, 480)
			for _, want := range tt.want {
				if !tester.HasText(want) {
					t.Fatalf("missing %q: %q", want, tester.Texts())
				}
			}
			if _, found := tester.Find("从这里分叉"); found != tt.fork {
				t.Fatalf("fork action=%v texts=%q", found, tester.Texts())
			}
		})
	}
}

// TestExecutorsChangeItem 检查展开后显示 Executor 的目录、说明或 ID。
func TestExecutorsChangeItem(t *testing.T) {
	for _, tt := range []struct {
		name     string
		executor defs.TurnExecutor
		want     string
	}{
		{"directory", defs.TurnExecutor{ID: "local", WorkspaceDirectory: "/workspace", Description: "Server"}, "local: /workspace"},
		{"description", defs.TurnExecutor{ID: "laptop", Description: "Laptop (ACP)", IsDynamic: true}, "laptop: Laptop (ACP)"},
		{"id", defs.TurnExecutor{ID: "tablet", IsDynamic: true}, "tablet"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.getSelectedSessionTab().items = []viewItem{{Ordinal: 1, Item: &defs.Item{
				ID: "executors", TurnID: "turn", Kind: defs.ItemExecutorsChange,
				ExecutorsChange: &defs.ExecutorsChange{
					PreviousExecutors: []defs.TurnExecutor{{ID: "server", WorkspaceDirectory: "/previous"}},
					Executors:         []defs.TurnExecutor{tt.executor},
				},
			}}}
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Children(func() { d.itemsView(d.getSelectedSessionTab(), c) })
			}, 640, 480)
			if err := tester.Click(fmt.Sprintf(d.t("executors.changed.to"), "server", tt.executor.ID)); err != nil {
				t.Fatal(err)
			}
			tester.Advance(300 * time.Millisecond)
			if !slices.Contains(tester.Texts(), tt.want) {
				t.Fatalf("missing detail %q: %q", tt.want, tester.Texts())
			}
		})
	}
}

// TestMemoryIndexItem 检查记忆目录条目：标题行带路径，展开后有「路径@memory」和正文，截断过的多一行提示，不显示成未知类型的记录。
func TestMemoryIndexItem(t *testing.T) {
	for _, tt := range []struct {
		name  string
		index defs.MemoryIndex
		// wantText 是正文按 Markdown 渲染之后的列表项文字。
		wantText string
	}{
		{"complete", defs.MemoryIndex{Path: "user/MEMORY.md", Text: "- 回复用中文"}, "回复用中文"},
		{"truncated", defs.MemoryIndex{Path: "project/MEMORY.md", Text: "- 测试用 table-driven", IsTruncated: true}, "测试用 table-driven"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.getSelectedSessionTab().items = []viewItem{{Ordinal: 1, Item: &defs.Item{ID: "memory", TurnID: "turn", Kind: defs.ItemMemoryIndex, MemoryIndex: &tt.index}}}
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Children(func() { d.itemsView(d.getSelectedSessionTab(), c) })
			}, 640, 480)
			// 折叠时只有标题和路径，正文要点开才有。
			for _, want := range []string{"带上了记忆目录", tt.index.Path} {
				if !tester.HasText(want) {
					t.Fatalf("missing %q: %q", want, tester.Texts())
				}
			}
			if tester.HasText(tt.wantText) {
				t.Fatalf("body visible while collapsed: %q", tester.Texts())
			}
			if err := tester.Click("带上了记忆目录"); err != nil {
				t.Fatal(err)
			}
			tester.Advance(300 * time.Millisecond)
			for _, want := range []string{tt.index.Path + "@memory", tt.wantText} {
				if !tester.HasText(want) {
					t.Fatalf("missing %q after expanding: %q", want, tester.Texts())
				}
			}
			if got := tester.HasText("超过 8 KiB，已截断"); got != tt.index.IsTruncated {
				t.Fatalf("truncated note shown = %v, want %v: %q", got, tt.index.IsTruncated, tester.Texts())
			}
			if slices.ContainsFunc(tester.Texts(), func(text string) bool { return strings.Contains(text, "未知类型") }) {
				t.Fatalf("memory index shown as an unknown record: %q", tester.Texts())
			}
		})
	}
}

// TestConversationColumn 检查消息列最宽 800 并在中间区居中，窄窗口铺满并保留 16 左右留白。
func TestConversationColumn(t *testing.T) {
	// 1. 同一条消息在不同窗口宽度下，正文左缘随中间区宽度变化。
	for _, tt := range []struct {
		name  string
		width int
		left  float32
	}{
		{"wide window centers", 1600, 0},
		{"narrow window pads", 700, 16},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.workspace.record.ID = "conversation"
			d.getSelectedSessionTab().sessionID = "root"
			d.workspace.record = defs.Conversation{ID: "conversation", RootSessionID: "root"}
			message := &defs.Message{Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: "column body"}}}}
			d.getSelectedSessionTab().items = []viewItem{{Ordinal: 1, Item: &defs.Item{ID: "reply", Kind: defs.ItemMessage, Message: message}}}
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Children(func() { d.itemsView(d.getSelectedSessionTab(), c) })
			}, tt.width, 400)
			rect, ok := tester.Find("column body")
			if !ok {
				t.Fatalf("missing body: %q", tester.Texts())
			}
			want := tt.left
			if want == 0 {
				want = (float32(tt.width) - conversationColumnWidth) / 2
			}
			if math.Abs(float64(rect.X-want)) > 1 {
				t.Fatalf("body x=%v want %v", rect.X, want)
			}
		})
	}
}

// TestUserMessageOverflow 检查超长无空格链接或令牌不会把用户卡片文本或操作按钮撑出消息列。
func TestUserMessageOverflow(t *testing.T) {
	for _, tt := range []struct {
		name  string
		text  string
		width int
	}{
		{"narrow url", "https://example.com/" + strings.Repeat("segment", 60), 390},
		{"wide json token", `{"payload":"` + strings.Repeat("x", 400) + `"}`, 900},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.workspace.record = defs.Conversation{ID: "conversation", RootSessionID: "root"}
			d.getSelectedSessionTab().sessionID = "root"
			d.getSelectedSessionTab().items = []viewItem{{
				Ordinal: 1,
				Item: &defs.Item{
					ID:     "user",
					TurnID: "turn",
					Kind:   defs.ItemMessage,
					Message: &defs.Message{
						From:    &defs.Address{Kind: defs.IdentityUser},
						Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: tt.text}}},
					},
				},
			}}
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Children(func() { d.itemsView(d.getSelectedSessionTab(), c) })
			}, tt.width, 700)
			maxRight := float32(tt.width) - 16
			if float32(tt.width)-32 > conversationColumnWidth {
				maxRight = (float32(tt.width) + conversationColumnWidth) / 2
			}
			bodyRect, found := tester.Find(tt.text)
			if !found {
				t.Fatal("user message text missing")
			}
			if bodyRect.X+bodyRect.W > maxRight+1 {
				t.Fatalf("body overflowed column: rect=%+v maxRight=%v", bodyRect, maxRight)
			}
			for _, action := range []string{"复制消息", "从这里分叉"} {
				actionRect, ok := tester.Find(action)
				if !ok {
					t.Fatalf("action %q missing", action)
				}
				if actionRect.X < 0 || actionRect.X+actionRect.W > maxRight+1 {
					t.Fatalf("action %q overflowed column: rect=%+v maxRight=%v", action, actionRect, maxRight)
				}
			}
		})
	}
}

// TestUserMessageLargePerformanceAndFold 检查超大单条用户消息（多千行或无换行单行）在折叠与展开态都能快速渲染并完整复制。
func TestUserMessageLargePerformanceAndFold(t *testing.T) {
	multiLine := func() string {
		var b strings.Builder
		for i := range 3000 {
			fmt.Fprintf(&b, "line-%04d: %s\n", i, strings.Repeat("payload ", 4))
		}
		return b.String()
	}()
	singleLine := "head-marker-" + strings.Repeat("abcdefghij", 12000) + "-tail-marker"
	for _, tt := range []struct {
		name, text, head, style, palette string
	}{
		{"card three thousand lines", multiLine, "line-0000", "workbench", "one"},
		{"card single 120KB line", singleLine, "head-marker-", "workbench", "one"},
		{"bubble three thousand lines", multiLine, "line-0000", "floating", "neutral"},
		{"bubble single 120KB line", singleLine, "head-marker-", "floating", "neutral"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.preferences.Style, d.preferences.Palette = tt.style, tt.palette
			d.getSelectedSessionTab().items = []viewItem{{
				Ordinal: 1,
				Item: &defs.Item{
					ID:   "large-user",
					Kind: defs.ItemMessage,
					Message: &defs.Message{
						From:    &defs.Address{Kind: defs.IdentityUser},
						Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: tt.text}}},
					},
				},
			}}
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Children(func() { d.itemsView(d.getSelectedSessionTab(), c) })
			}, 900, 760)
			if _, found := tester.Find("展开"); !found {
				t.Fatal("expand button missing on first frame")
			}
			preview, _ := getMessagePreviewText(tt.text, userMessagePreviewHardMaxLines, userMessagePreviewMaxRunes)
			collapsedRect, found := tester.Find(preview)
			if !found {
				t.Fatalf("preview missing: texts=%q", tester.Texts())
			}
			if math.Abs(float64(collapsedRect.H-96)) > 1 {
				t.Fatalf("collapsed preview height=%v want 96", collapsedRect.H)
			}
			// 展开后走固定高度虚拟列表，不把整篇 120KB 塞进单段排版，也不会把卡片撑成数万像素。
			if err := tester.Click("展开"); err != nil {
				t.Fatal(err)
			}
			if _, found := tester.Find("收起"); !found {
				t.Fatal("collapse button missing after expand")
			}
			if !tester.HasText(tt.head) {
				t.Fatalf("expanded virtual reader missing head %q", tt.head)
			}
			collapseRect, _ := tester.Find("收起")
			if collapseRect.Y > 700 {
				t.Fatalf("expanded large card grew unbounded: collapse button at y=%v", collapseRect.Y)
			}
			// 无论折叠还是展开，点击复制消息都拿到完整原文。
			if err := tester.Click("复制消息"); err != nil {
				t.Fatal(err)
			}
			if tester.Clipboard() != tt.text {
				t.Fatalf("copied length=%d want=%d", len(tester.Clipboard()), len(tt.text))
			}
			if err := tester.Click("收起"); err != nil {
				t.Fatal(err)
			}
			if _, found := tester.Find("展开"); !found {
				t.Fatal("expand button missing after collapse")
			}
		})
	}
}

// TestUserMessageContextMaterialFold 检查用户消息里的附带上下文材料独立折叠，不混入正文。
func TestUserMessageContextMaterialFold(t *testing.T) {
	for _, tt := range []struct {
		name     string
		typed    string
		material string
	}{
		{"typed and context", "请检查这段日志", "context-secret-payload-line"},
		{"context only", "", "context-only-payload-line"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			content := []*defs.Content{}
			if tt.typed != "" {
				content = append(content, &defs.Content{Kind: defs.ContentText, Text: &defs.TextContent{Text: tt.typed}})
			}
			content = append(content, &defs.Content{Kind: defs.ContentText, Text: &defs.TextContent{Text: tt.material, IsContext: true}})
			d.getSelectedSessionTab().items = []viewItem{{
				Ordinal: 1,
				Item: &defs.Item{
					ID:      "ctx-user",
					Kind:    defs.ItemMessage,
					Message: &defs.Message{From: &defs.Address{Kind: defs.IdentityUser}, Content: content},
				},
			}}
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Children(func() { d.itemsView(d.getSelectedSessionTab(), c) })
			}, 700, 600)
			if tt.typed != "" && !tester.HasText(tt.typed) {
				t.Fatalf("typed text %q missing", tt.typed)
			}
			if !tester.HasText("附带材料") {
				t.Fatalf("context material disclosure missing: %q", tester.Texts())
			}
			if tester.HasText(tt.material) {
				t.Fatalf("context material visible while collapsed: %q", tester.Texts())
			}
			if err := tester.Click("附带材料"); err != nil {
				t.Fatal(err)
			}
			tester.Advance(300 * time.Millisecond)
			if !tester.HasText(tt.material) {
				t.Fatalf("context material missing after expand: %q", tester.Texts())
			}
		})
	}
}

// TestAgentMailWrappedFold 检查无硬换行但自动换行超过 4 行的 Agent 来信也能展开阅读全文。
func TestAgentMailWrappedFold(t *testing.T) {
	for _, tt := range []struct {
		name       string
		text       string
		expandable bool
	}{
		{"short mail", "简短进度同步", false},
		{"wrapped single line", strings.Repeat("这是自动换行后超过四行的子代理来信正文内容。", 18) + "结尾标记", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.getSelectedSessionTab().items = []viewItem{{
				Ordinal: 1,
				Item: &defs.Item{
					ID:   "mail",
					Kind: defs.ItemMessage,
					Message: &defs.Message{
						From:    &defs.Address{Kind: defs.IdentityAgent, ID: "worker-1"},
						Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: tt.text}}},
					},
				},
			}}
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Children(func() { d.itemsView(d.getSelectedSessionTab(), c) })
			}, 420, 600)
			if tt.expandable {
				if err := tester.Click("来自"); err != nil {
					t.Fatal(err)
				}
				tester.Advance(300 * time.Millisecond)
				if !d.getSelectedSessionTab().itemExpanded["mail"] {
					t.Fatal("wrapped agent mail did not expand")
				}
				if !tester.HasText("结尾标记") {
					t.Fatalf("expanded agent mail missing tail: %q", tester.Texts())
				}
			} else {
				_ = tester.Click("来自")
				if d.getSelectedSessionTab().itemExpanded["mail"] {
					t.Fatal("short agent mail should not expand")
				}
			}
		})
	}
}
