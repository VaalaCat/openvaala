package app

import (
	"bytes"
	"context"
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

	"github.com/VaalaCat/mygo"
	kit "github.com/VaalaCat/mygo-kit"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/agent"
	"github.com/VaalaCat/openvaala/pkg/dao"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/storage"
)

// TestUserMessageAppearance 检查短消息和长消息在各主题中的位置、背景和折叠。
func TestUserMessageAppearance(t *testing.T) {
	ui.TakeTurn(t)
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
					tester := ui.NewTester(func() {
						kit.ApplyTheme(theme)
						ui.Column().Style(s.Width(float32(tc.pane)), s.Height(s.Fill), s.Background(theme.Colors.Canvas)).Children(func() {
							d.itemsView(tab, nil)
						})
					}, float32(tc.window), 360)
					if tc.pane != tc.window {
						tester.Frame()
					}
					body, found := tester.Find(tc.message)
					copyAction, canCopy := tester.Find("复制消息")
					forkAction, canFork := tester.Find("从这里分叉")
					if !found || !canCopy || !canFork {
						t.Fatalf("missing message or actions: %q", tester.Texts())
					}
					_, folded := tester.Find("Expand")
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
					inset := theme.Colors.UserBubble
					fill := color.RGBA{R: inset.R, G: inset.G, B: inset.B, A: inset.A}
					y := int(body.Y) - 1
					left, right := columnLeft, columnRight
					for left < columnRight && img.RGBAAt(left, y) != fill {
						left++
					}
					for right > left && img.RGBAAt(right-1, y) != fill {
						right--
					}
					if left >= right || right < columnRight-1 || forkAction.X+forkAction.W < float32(columnRight-1) || copyAction.Y <= body.Y+min(body.H, 4*theme.Typography.ProseLineHeight)-1 {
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
	ui.TakeTurn(t)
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
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.itemsView(tab, nil) })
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
	ui.TakeTurn(t)
	// 1. 使用真实字体与渲染器，不检查源码或依赖内部样式。
	if err := registerFonts(); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct{ name, text, want string }{{"code", "# 中文 Heading\n\n```go\nfmt.Println(\"hello\")\n```", "hello"}, {"tasks", "- [x] 完成\n- [ ] pending", "pending"}, {"table", "|Name|Value|\n|-|-|\n|模型|256K|", "256K"}} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16)).Selectable().Children(func() { d.markdownView(d.getSelectedSessionTab(), "", tt.text, false) })
			}, 640, 480)
			if !tester.HasText(tt.want) {
				t.Fatalf("missing %q: %q", tt.want, tester.Texts())
			}
			if tt.name == "code" {
				r, ok := tester.Find("Copy code")
				if !ok {
					t.Fatal("missing code block")
				}
				tester.MoveTo(ui.Point{X: r.X - 4, Y: r.Y + r.H/2})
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
	ui.TakeTurn(t)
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
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.itemsView(d.getSelectedSessionTab(), nil) })
			}, float32(tt.width), 900)
			bounds := func() ui.Rect {
				t.Helper()
				r, found := tester.Find(tt.text)
				if !found {
					t.Fatal("message missing")
				}
				if box, ok := tester.Find(d.t("message") + "user"); ok {
					r.H = box.H
				}
				return r
			}
			// 首帧即应准确呈现四行高度与展开入口，无需等额外一帧补算。
			firstFrame := bounds()
			if math.Abs(float64(firstFrame.H-96)) > 1 {
				t.Fatalf("first frame preview height=%v want 96", firstFrame.H)
			}
			if _, found := tester.Find("Expand"); found != tt.fold {
				t.Fatalf("first frame expand=%v want=%v", found, tt.fold)
			}
			tester.Frame()
			collapsed := bounds()
			if math.Abs(float64(collapsed.H-96)) > 1 {
				t.Fatalf("preview height=%v want 96", collapsed.H)
			}
			if _, found := tester.Find("Expand"); found != tt.fold {
				t.Fatalf("expand=%v want=%v", found, tt.fold)
			}
			if !tt.fold {
				return
			}
			// 2. 折叠按钮应覆盖第四行右端。
			arrow, _ := tester.Find("Expand")
			if arrow.Center().Y < collapsed.Y+72 || arrow.Center().Y > collapsed.Y+96 {
				t.Fatal(arrow, collapsed)
			}
			if err := tester.Click("Expand"); err != nil {
				t.Fatal(err)
			}
			tester.Advance(70 * time.Millisecond)
			opening := bounds().H
			tester.Advance(300 * time.Millisecond)
			expanded := bounds().H
			if !(opening > collapsed.H && opening < expanded) {
				t.Fatalf("opening heights=%v/%v/%v", collapsed.H, opening, expanded)
			}
			if err := tester.Click("Collapse"); err != nil {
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
			tester.Press(ui.Point{X: r.X + 1, Y: r.Y + 10}, 0)
			tester.MoveTo(ui.Point{X: r.X + r.W - 1, Y: r.Y + 85})
			tester.Release(ui.Point{X: r.X + r.W - 1, Y: r.Y + 85})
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
	ui.TakeTurn(t)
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
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.itemsView(d.getSelectedSessionTab(), nil) })
			}, 640, 480)
			d.getSelectedSessionTab().messageList.ScrollTo(0, s.Start)
			tester.Advance(time.Second)
			if expanded {
				if err := tester.Click("Expand"); err != nil {
					t.Fatal(err)
				}
				tester.Advance(300 * time.Millisecond)
			}
			before, found := tester.Find(text)
			if !found {
				t.Fatal("first message missing")
			}
			d.getSelectedSessionTab().messageList.ScrollTo(79, s.End)
			tester.Frame()
			if err := tester.Click("following row 79"); err != nil {
				t.Fatal(err)
			}
			tester.Frame()
			if _, found := tester.Find(text); found {
				t.Fatal("first message did not leave the virtual viewport")
			}
			d.getSelectedSessionTab().messageList.ScrollTo(0, s.Start)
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
			d, err := NewDesktop(&DesktopOpt{RuntimeServerStart: RuntimeServerStartOpt{Executable: "openvaala"}, HTTPHeaders: map[string]string{"X-Team": "infra"}})
			if err != nil {
				t.Fatal(err)
			}
			d.ctx = t.Context()
			d.window = &mygo.Window{}
			d.images = make(map[imageResourceKey]*imageResource)
			d.getImageResource(d.getSelectedSessionTab(), url, "")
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
	ui.TakeTurn(t)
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
			var trigger ui.Element
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					if tc.markdown {
						d.markdownView(d.getSelectedSessionTab(), "", "!["+tc.thumbnail+"]("+tc.source+")", false)
					} else if tc.attachment {
						d.attachmentStrip(d.getSelectedSessionTab(), []*defs.Content{attachment})
					} else {
						row := ui.Row().Style(s.Align(s.Start))
						trigger = row
						row.Children(func() {
							d.messageImageStrip(d.getSelectedSessionTab(), func() []*defs.ImageContent { return []*defs.ImageContent{attachment.Image} })
						})
					}
				})
				d.imagePreviewView()
			}, 960, 600)
			tester.SetLocale("en")
			tester.SetPreferences(ui.Preferences{ReduceMotion: true})
			if tc.thumbnail != "" {
				if err := tester.Click(tc.thumbnail); err != nil {
					t.Fatal(err)
				}
			} else {
				tester.ClickAt(ui.Point{X: trigger.Bounds().X + 20, Y: trigger.Bounds().Y + 20})
			}
			// 2. 确认标题文本与五个按钮共用一行，缩放百分比反映实际图片大小。
			if !slices.Contains(tester.Texts(), tc.title) || !tester.HasText("81%") {
				t.Fatalf("viewer with title %q and fit percentage is missing: %q", tc.title, tester.Texts())
			}
			labels := []string{"Fit to window", "Original size", "Zoom out", "Zoom in", "Close"}
			buttons := make([]ui.Rect, len(labels))
			for i, label := range labels {
				r, found := tester.Find(label)
				if !found || r.Y != 50 || r.H != 28 || (i >= 2 && r.W != 28) {
					t.Fatalf("button %q = %+v", label, r)
				}
				buttons[i] = r
			}
			gap := func(a, b ui.Rect) float32 { return b.X - a.X - a.W }
			if gap(buttons[0], buttons[1]) != 8 || gap(buttons[1], buttons[2]) != 8 || gap(buttons[3], buttons[4]) != 8 || buttons[4].X+buttons[4].W != 899 {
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
			if !tester.HasText("81%") {
				t.Fatal(tester.Texts())
			}
			tester.Resize(640, 480)
			if !tester.HasText("53%") {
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
	ui.TakeTurn(t)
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
			d.getSelectedSessionTab().mergeStreamingItem(draft, 0)
			if kind == "interrupted" {
				d.handleClientEvent(d.serverConnection, &runtimeclient.ItemChanged{ConversationID: "conversation", SessionID: "session", TurnID: "turn", ItemIndex: 0, Type: agent.AgentEventItemInterrupted})
			} else {
				d.handleClientEvent(d.serverConnection, &runtimeclient.SessionSynced{ConversationID: "conversation", SessionID: "session"})
			}
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.itemsView(d.getSelectedSessionTab(), nil) })
			}, 640, 480)
			if tester.HasText("removed fragment") || !tester.HasText("saved message") {
				t.Fatalf("texts=%q", tester.Texts())
			}
		})
	}
}

// TestToolDisclosure 检查过程和工具分别展开，调试结果按 CallID 关联。
func TestToolDisclosure(t *testing.T) {
	ui.TakeTurn(t)
	// 1. 通过原生点击读取完整工具内容，不以调用方顺序猜配对。
	for _, name := range []string{"bash", "read_file", "apply_patch", "spawn_agent", "send_message", "wait_agent", "interrupt_agent", "list_agents", "read_session_history", "read_command_output", "write_stdin", "stop_command", "list_commands"} {
		t.Run(name, func(t *testing.T) {
			d := testDesktop()
			args := `{"command":"echo native","path":"README.md","patch":"*** Begin Patch\n*** Add File: a\n+line\n*** End Patch","message":"task message"}`
			result := &defs.ToolResult{CallID: "call", Content: json.RawMessage(`{"output":"native output","content":"1: file content","status":"exited","exit_code":0}`)}
			view := viewItem{Item: &defs.Item{ID: "call-item", TurnID: "turn", Kind: defs.ItemToolCall, ToolCall: &defs.ToolCall{CallID: "call", Name: name, Arguments: args, Status: defs.ToolCallReady}}}
			d.getSelectedSessionTab().itemExpanded["tool-call"] = true
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.toolView(d.getSelectedSessionTab(), view.Item.ToolCall, result, view) })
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
	ui.TakeTurn(t)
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
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.itemsView(d.getSelectedSessionTab(), nil) })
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

// TestTouchReplyCopy 检查仅有文本的回复才显示复制操作，点击后按原顺序复制全部文字。
func TestTouchReplyCopy(t *testing.T) {
	ui.TakeTurn(t)
	text := func(value string) *defs.Content {
		return &defs.Content{Kind: defs.ContentText, Text: &defs.TextContent{Text: value}}
	}
	picture := &defs.Content{Kind: defs.ContentImage, Image: &defs.ImageContent{Alt: "chart.png"}}
	for _, tc := range []struct {
		name    string
		content []*defs.Content
		want    string
	}{
		{"image only", []*defs.Content{picture}, ""},
		{"empty text", []*defs.Content{text(""), text("")}, ""},
		{"multiple parts", []*defs.Content{text(""), text("First paragraph."), picture, text("\n\nSecond paragraph.")}, "First paragraph.\n\nSecond paragraph."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(true)
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			tab.items = []viewItem{{Ordinal: 1, Item: &defs.Item{ID: "reply", TurnID: "turn", ModelCallID: "call", Kind: defs.ItemMessage,
				Message: &defs.Message{From: &defs.Address{Kind: defs.IdentityAgent}, Content: tc.content},
			}}}
			tab.turns["turn"] = defs.Turn{ID: "turn", Status: defs.TurnStatusCompleted, FinalModelCallID: "call", ItemsRange: defs.TurnItemRange{FirstOrdinal: 1, LastOrdinal: 1}}
			tester := ui.NewTester(func() { d.applyAppearance(); d.itemsView(tab, nil) }, 390, 460)
			defer tester.Close()
			tester.Advance(time.Second)
			button, shown := tester.Find(d.t("copy.message"))
			if shown != (tc.want != "") {
				t.Fatalf("copy button visible=%v: %q", shown, tester.Texts())
			}
			if shown {
				tester.FingerDown(button.Center())
				tester.FingerUp(button.Center())
				if got := tester.Clipboard(); got != tc.want {
					t.Fatalf("clipboard=%q, want %q", got, tc.want)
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
	ui.TakeTurn(t)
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
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.itemView(d.getSelectedSessionTab(), replyRow{}, view, nil, nil, 640) })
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
	ui.TakeTurn(t)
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
			tt := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.itemsView(d.getSelectedSessionTab(), nil) })
			}, 640, 480)
			tt.Frame()
			d.tasks.Wait()
			if len(client.requests) != 0 {
				t.Fatalf("layout requested history: %v", client.requests)
			}
			// 2. 到顶手势只读取一页，之后的滚动不能重复已有请求。
			if tc.key != 0 {
				tt.ClickAt(ui.Point{X: 320, Y: 280})
				tt.Key(0, tc.key)
			} else {
				tt.Wheel(ui.Point{X: 320, Y: 280}, 0, -1, false, 0)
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
				tt.Scroll(ui.Point{X: 320, Y: 280}, 0, -1)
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
			tt.Scroll(ui.Point{X: 320, Y: 280}, 0, -1)
			d.tasks.Wait()
			if len(client.requests) != 1 {
				t.Fatalf("same gesture burst: %v", client.requests)
			}
			tt.Advance(time.Second)
			tt.Scroll(ui.Point{X: 320, Y: 280}, 0, -1)
			d.tasks.Wait()
			if len(client.requests) != 2 || client.requests[1].Cursor != 7 {
				t.Fatalf("next gesture: %v", client.requests)
			}
		})
	}
}

// TestHistoryPrependReading 检查变高消息顶部追加历史后可见消息的像素位置不跳。
func TestHistoryPrependReading(t *testing.T) {
	ui.TakeTurn(t)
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
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.itemsView(d.getSelectedSessionTab(), nil) })
			}, 640, 700)
			d.getSelectedSessionTab().messageList.ScrollTo(20, s.Start)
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
			d.getSelectedSessionTab().itemsChanged.Notify()
			tester.Frame()
			after, ok := tester.Find("history-row-31")
			if !ok || math.Abs(float64(before.Y-after.Y)) > 1 {
				t.Fatalf("anchor moved: before=%+v after=%+v present=%v", before, after, ok)
			}
		})
	}
}

// TestTurnTailSpacing 验证失败历史没有空尾栏，保留新提问分隔和正在等待的尾栏。
func TestTurnTailSpacing(t *testing.T) {
	ui.TakeTurn(t)
	if err := registerFonts(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		history bool
	}{
		{"live", false},
		{"displayed history", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(true)
			d.preferences.Language, d.preferences.Style, d.preferences.Theme = "zh-CN", "floating", "dark"
			d.preferences.Palette = "neutral"
			openIdleConversation(d, "waiting")
			tab := d.getSelectedSessionTab()
			add := func(item *defs.Item) {
				item.ID = defs.ItemID(fmt.Sprintf("item-%d", len(tab.items)+1))
				tab.items = append(tab.items, viewItem{Item: item, Ordinal: storage.Ordinal(len(tab.items) + 1)})
			}
			agentMessage := func(turn defs.TurnID) {
				add(&defs.Item{Kind: defs.ItemMessage, TurnID: turn, Message: &defs.Message{
					AgentSender: &defs.AgentSender{Relation: defs.AgentRelationChild},
					Content:     []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: "检查已经完成。"}}},
				}})
			}
			failure := func(turn defs.TurnID, code string) {
				tab.turns[turn] = defs.Turn{ID: turn, Status: defs.TurnStatusFailed}
				add(&defs.Item{Kind: defs.ItemModelError, TurnID: turn, ModelError: &defs.ModelError{Code: code, Message: "模型调用失败。"}})
			}
			agentMessage("first")
			agentMessage("first")
			failure("first", "model_call_error")
			add(&defs.Item{Kind: defs.ItemMessage, TurnID: "second", Message: &defs.Message{
				From: &defs.Address{Kind: defs.IdentityUser}, Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: "继续"}}},
			}})
			failure("second", "model_call_error_2")
			agentMessage("third")
			agentMessage("third")
			failure("third", "model_call_error_3")
			agentMessage("waiting")
			if tc.history {
				tab.displayedHistory = slices.Clone(tab.items)
			}
			tester := ui.NewTester(d.view, 1272.0/3.5, 800)
			defer tester.Close()
			tester.SetScale(3.5)
			tester.SetInsets(48, 0, 34, 0)
			tester.Advance(time.Second)
			tester.Advance(time.Second)
			find := func(label string) ui.Rect {
				t.Helper()
				r, ok := tester.Find(label)
				if !ok {
					t.Fatalf("missing %q: %q", label, tester.Texts())
				}
				return r
			}
			lastError, nextActivity := find("model_call_error_3"), find("1 条 Agent 消息")
			if got := nextActivity.Center().Y - lastError.Center().Y; math.Abs(float64(got-48)) > 1 {
				t.Errorf("failure to next activity = %.1fpt, want 48pt", got)
			}
			firstError, question, secondError := find("model_call_error"), find("继续"), find("model_call_error_2")
			if before, after := question.Center().Y-firstError.Center().Y, secondError.Center().Y-question.Center().Y; math.Abs(float64(before-after-16)) > 1 {
				t.Errorf("cross-turn question spacing = %.1fpt in, %.1fpt out; want 16pt more before question", before, after)
			}
			waiting := find("Waiting")
			if got := waiting.Center().Y - nextActivity.Center().Y; math.Abs(float64(got-48)) > 1 {
				t.Errorf("activity to waiting = %.1fpt, want 48pt", got)
			}
		})
	}
}

// TestTurnTailSlowResponse 检查慢响应提示只在同一轮连续等待八秒后出现。
func TestTurnTailSlowResponse(t *testing.T) {
	ui.TakeTurn(t)
	for _, test := range []struct {
		name     string
		switchTo defs.TurnID
		stop     bool
	}{
		{name: "八秒后显示"},
		{name: "换轮后重新计时", switchTo: "next"},
		{name: "结束后取消", stop: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := testDesktop()
			openIdleConversation(d, "first")
			tab := d.getSelectedSessionTab()
			tester := ui.NewTester(func() { d.applyAppearance(); d.itemsView(tab, nil) }, 620, 420)
			defer tester.Close()
			slowLabel := d.t("turn.slow")
			checkSlow := func(want bool) {
				t.Helper()
				if got := tester.HasText(slowLabel); got != want {
					t.Fatalf("慢响应提示可见=%v，期望 %v：%q", got, want, tester.Texts())
				}
			}
			tester.Advance(3 * time.Second)
			checkSlow(false)
			if test.stop || test.switchTo != "" {
				info := tab.getSessionInfo()
				info.ActiveTurnID = test.switchTo
				d.handleClientEvent(d.serverConnection, &runtimeclient.SessionStatusChanged{ConversationID: tab.workspace.record.ID, Info: info})
				tester.Frame()
			}
			tester.Advance(4750 * time.Millisecond)
			checkSlow(false)
			tester.Advance(300 * time.Millisecond)
			checkSlow(!test.stop && test.switchTo == "")
			if test.stop || test.switchTo != "" {
				tester.Advance(2700 * time.Millisecond)
				checkSlow(false)
				tester.Advance(300 * time.Millisecond)
				checkSlow(test.switchTo != "")
			}
		})
	}
}

// TestConversationTurnProgress 检查阅读中的 Turn 始终显示运行提示，并随终态立即消失。
func TestConversationTurnProgress(t *testing.T) {
	ui.TakeTurn(t)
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
			tester := ui.NewTester(func() { d.applyAppearance(); d.conversationView() }, 960, 440)
			tester.SetPreferences(ui.Preferences{ReduceMotion: true})
			check := func(stage string, want bool) ui.Rect {
				t.Helper()
				tester.Advance(time.Second)
				bounds, shown := tester.Find("Waiting")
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
			check("执行工具", false)
			if !tester.HasText(tc.processLabel) {
				t.Fatal(tester.Texts())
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
			check("流式正文", false)
			if !tester.HasText("The reply is streaming.") {
				t.Fatal(tester.Texts())
			}
			// 内容订阅的终态可能先于 Session 状态更新，仍在同一帧撤掉提示。
			d.handleClientEvent(d.serverConnection, &runtimeclient.TurnFinished{ConversationID: d.workspace.record.ID, SessionID: "root", TurnID: "turn", Status: tc.turnEnd})
			check("终态已到，Session 快照尚未清掉活动 Turn", false)
			if shown := tester.HasText(d.t("turn.interrupted")); shown != (tc.turnEnd == defs.TurnStatusInterrupted) {
				t.Errorf("中断后的轮末提示可见=%v：%q", shown, tester.Texts())
			}
			if !tester.HasText("The reply is streaming.") || d.getSelectedSessionTab().turns["turn"].Status != tc.turnEnd {
				t.Fatalf("自主轮结束后应保留正文和终态：%q，%+v", tester.Texts(), d.getSelectedSessionTab().turns["turn"])
			}
		})
	}
}

// TestProcessSummary 检查同一组在两种语言的计数顺序、动作和失败提示。
func TestProcessSummary(t *testing.T) {
	ui.TakeTurn(t)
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
			tt := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.itemsView(d.getSelectedSessionTab(), nil) })
			}, 720, 180)
			tt.SetPreferences(ui.Preferences{ReduceMotion: true})
			tt.Frame()
			if err := tt.Click(tc.counts); err != nil {
				t.Fatal(err)
			}
			tt.Advance(time.Second)
			if _, ok := tt.AccessNamed(tc.action); !ok || !tt.HasText(tc.counts) || !tt.HasText(tc.failure) {
				t.Fatal(tt.Texts())
			}
			action, path, _ := strings.Cut(tc.action, " ")
			assertToolText(t, d, tt, tc.action, action, path)
		})
	}
}

// TestProcessGroupHistoryAndTurnJump 检查翻页保留过程组锚点，跳转优先选轮次输入。
func TestProcessGroupHistoryAndTurnJump(t *testing.T) {
	ui.TakeTurn(t)
	for _, tt := range []struct {
		name     string
		addInput bool
		collapse bool
	}{
		{"jump to loaded process", false, false},
		{"jump to turn input", true, false},
		{"focused collapsed group after one row", false, true},
		{"focused collapsed group after two rows", true, true},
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
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.itemsView(d.getSelectedSessionTab(), nil) })
			}, 640, 600)
			// 1. 输入尚未加载时，跳到已显示的组并展开。
			d.getSelectedSessionTab().turnJumpRequested = "turn"
			d.getSelectedSessionTab().itemsChanged.Notify()
			tester.Frame()
			first, _ := d.getSelectedSessionTab().messageList.Visible()
			if first != 0 || !tester.HasText("思考 2 次") || len(d.pendingToasts) != 0 {
				t.Fatalf("turn jump missed group: first=%d, texts=%q", first, tester.Texts())
			}
			if tt.collapse {
				if err := tester.Focus("思考 2 次"); err != nil {
					t.Fatal(err)
				}
			}
			if err := tester.Click("思考 2 次"); err != nil {
				t.Fatal(err)
			}
			tester.Advance(300 * time.Millisecond)
			secondClick := "思考完成"
			if tt.collapse {
				secondClick = "思考 2 次"
			}
			if err := tester.Click(secondClick); err != nil {
				t.Fatal(err)
			}
			tester.Advance(300 * time.Millisecond)
			beforeRows, _ := buildMessageRows(d.getSelectedSessionTab().items, d.getSelectedSessionTab().historyPageSeams, d.preferences.ProcessAggregation)
			before, visible := tester.Find("思考 2 次")
			if !visible || tester.HasText("first loaded reasoning") == tt.collapse {
				t.Fatalf("unexpected group before history: %q", tester.Texts())
			}
			// 2. 更早的同轮思考不吞掉当前组，组头位置和展开状态不变。
			older := []runtimeprotocol.LoggedItem{reasoning("older reasoning", 2)}
			if tt.addInput {
				older = append(older, runtimeprotocol.LoggedItem{Ordinal: 1, Item: &defs.Item{ID: "input", TurnID: "turn", Kind: defs.ItemMessage, Message: &defs.Message{From: &defs.Address{Kind: defs.IdentityUser}, Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: "turn input"}}}}}})
			}
			d.handleHistoryPage(d.getSelectedSessionTab(), d.getSelectedSessionTab().getReadingTarget(), runtimeclient.ListItemsResult{Items: older}, nil)
			tester.Frame()
			afterRows, _ := buildMessageRows(d.getSelectedSessionTab().items, d.getSelectedSessionTab().historyPageSeams, d.preferences.ProcessAggregation)
			after, visible := tester.Find("思考 2 次")
			if !visible || math.Abs(float64(before.Y-after.Y)) > 1 || afterRows[len(older)].Key != beforeRows[0].Key || tester.HasText("first loaded reasoning") == tt.collapse {
				t.Fatalf("group changed at the anchor: before=%+v after=%+v rows=%+v texts=%q", before, after, afterRows[:len(older)+1], tester.Texts())
			}
			// 3. 再次跳转时，已加载输入优先；没有该输入则到轮次首组。
			d.getSelectedSessionTab().turnJumpRequested = "turn"
			d.getSelectedSessionTab().itemsChanged.Notify()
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
	ui.TakeTurn(t)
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
			// 首次历史挂载不播放动画，已有末行后追加新消息才进场。
			if tt.live {
				d.getSelectedSessionTab().mergeSavedItems([]runtimeprotocol.LoggedItem{fingerMessage(1)}, false)
			}
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.itemsView(d.getSelectedSessionTab(), nil) })
			}, 640, 400)
			tester.SetPreferences(ui.Preferences{ReduceMotion: tt.osReduceMotion})
			item := runtimeprotocol.LoggedItem{Ordinal: 2, Item: &defs.Item{ID: "live", Kind: defs.ItemMessage, Message: &defs.Message{Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: "new native message"}}}}}}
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
	ui.TakeTurn(t)
	// 1. 原生滚动离开底部，再点击产品入口。
	for _, row := range []int{20, 40} {
		t.Run(fmt.Sprint(row), func(t *testing.T) {
			d := testDesktop()
			for index := range 80 {
				d.getSelectedSessionTab().items = append(d.getSelectedSessionTab().items, viewItem{Ordinal: storage.Ordinal(index + 1), Item: &defs.Item{ID: defs.ItemID(fmt.Sprint(index)), Kind: defs.ItemMessage, Message: &defs.Message{Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: fmt.Sprintf("reading row %d", index)}}}}}})
			}
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.itemsView(d.getSelectedSessionTab(), nil) })
			}, 640, 480)
			tester.SetLocale("zh-Hans")
			d.getSelectedSessionTab().messageList.ScrollTo(row, s.Start)
			tester.Frame()
			if err := tester.Click("回到底部"); err != nil {
				t.Fatal(err)
			}
			for range 40 {
				tester.Advance(time.Millisecond * 25)
			}
			if !d.getSelectedSessionTab().messageList.AtEnd() || !tester.HasText("reading row 79") {
				t.Fatal("jump did not reach newest row")
			}
		})
	}
}

// TestMessageSharedSelection 检查跨 Markdown 段及跨消息的真实拖选保留全部正文。
func TestMessageSharedSelection(t *testing.T) {
	ui.TakeTurn(t)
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
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.itemsView(d.getSelectedSessionTab(), nil) })
			}, 700, 600)
			first, ok := tester.Find("first selection paragraph")
			if !ok {
				t.Fatal("first paragraph missing")
			}
			last, ok := tester.Find("last selection paragraph")
			if !ok {
				t.Fatal("last paragraph missing")
			}
			tester.Press(ui.Point{X: first.X + 1, Y: first.Y + first.H/2}, 0)
			tester.MoveTo(ui.Point{X: last.X + last.W - 1, Y: last.Y + last.H/2})
			tester.Release(ui.Point{X: last.X + last.W - 1, Y: last.Y + last.H/2})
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
	ui.TakeTurn(t)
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
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.itemsView(d.getSelectedSessionTab(), nil) })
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
	ui.TakeTurn(t)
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
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.itemsView(d.getSelectedSessionTab(), nil) })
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
	ui.TakeTurn(t)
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
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.itemsView(d.getSelectedSessionTab(), nil) })
			}, 640, 480)
			tester.SetPreferences(ui.Preferences{ReduceMotion: true})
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
	ui.TakeTurn(t)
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
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.itemsView(d.getSelectedSessionTab(), nil) })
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
	ui.TakeTurn(t)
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
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.itemsView(d.getSelectedSessionTab(), nil) })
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
	ui.TakeTurn(t)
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
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.itemsView(d.getSelectedSessionTab(), nil) })
			}, float32(tt.width), 400)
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
	ui.TakeTurn(t)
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
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.itemsView(d.getSelectedSessionTab(), nil) })
			}, float32(tt.width), 700)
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
	ui.TakeTurn(t)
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
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.itemsView(d.getSelectedSessionTab(), nil) })
			}, 900, 760)
			tester.Advance(time.Second)
			if _, found := tester.Find("Expand"); !found {
				t.Fatal("expand button missing on first frame")
			}
			preview, _ := getMessagePreviewText(tt.text, userMessagePreviewHardMaxLines, userMessagePreviewMaxRunes)
			collapsedRect, found := tester.Find(preview)
			if !found {
				t.Fatalf("preview missing: texts=%q", tester.Texts())
			}
			collapsedRect, _ = tester.Find(d.t("message") + "large-user")
			if math.Abs(float64(collapsedRect.H-96)) > 1 {
				t.Fatalf("collapsed preview height=%v want 96", collapsedRect.H)
			}
			// 展开后走固定高度虚拟列表，不把整篇 120KB 塞进单段排版，也不会把卡片撑成数万像素。
			if err := tester.Click("Expand"); err != nil {
				t.Fatal(err)
			}
			if _, found := tester.Find("Collapse"); !found {
				t.Fatal("collapse button missing after expand")
			}
			if !tester.HasText(tt.head) {
				t.Fatalf("expanded virtual reader missing head %q", tt.head)
			}
			collapseRect, _ := tester.Find("Collapse")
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
			if err := tester.Click("Collapse"); err != nil {
				t.Fatal(err)
			}
			tester.Advance(time.Second)
			if _, found := tester.Find("Expand"); !found {
				t.Fatal("expand button missing after collapse")
			}
		})
	}
}

// TestUserMessageContextMaterialFold 检查用户消息里的附带上下文材料独立折叠，不混入正文。
func TestUserMessageContextMaterialFold(t *testing.T) {
	ui.TakeTurn(t)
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
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.itemsView(d.getSelectedSessionTab(), nil) })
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
	ui.TakeTurn(t)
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
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.itemsView(d.getSelectedSessionTab(), nil) })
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

func TestEncryptedReasoningRejectionProcessGroup(t *testing.T) {
	for _, tt := range []struct {
		name          string
		withReasoning bool
	}{{"marker alone", false}, {"marker and reasoning", true}} {
		t.Run(tt.name, func(t *testing.T) {
			desktop := testDesktop()
			items := []viewItem{
				{Item: &defs.Item{ID: "error", TurnID: "turn", Kind: defs.ItemModelError, ModelError: &defs.ModelError{Message: "upstream rejected"}}},
				{Item: &defs.Item{ID: "marker", TurnID: "turn", Kind: defs.ItemEncryptedReasoningRejected}},
			}
			if tt.withReasoning {
				items = append(items, viewItem{Item: &defs.Item{ID: "reasoning", TurnID: "turn", Kind: defs.ItemReasoning, Reasoning: &defs.Reasoning{Summary: []string{"new reasoning"}}}})
			}
			rows, results := buildMessageRows(items, nil, processAggregation{Reasoning: true, Tools: true})
			if len(rows) != 2 || rows[0].Key != "error" || len(rows[0].ProcessGroupIndexes) != 0 || len(rows[1].ProcessGroupIndexes) != len(items)-1 {
				t.Fatalf("recovery rows=%+v", rows)
			}
			summary := desktop.getProcessSummary(desktop.getSelectedSessionTab(), rows[1], items, results)
			if (summary.Title == desktop.t("reasoning.rejected")) == tt.withReasoning {
				t.Fatalf("summary title=%q", summary.Title)
			}
		})
	}
}

// TestMessageWebLinks 通过真实 Markdown 点击、修饰键和右键菜单选择网页打开方式。
func TestMessageWebLinks(t *testing.T) {
	ui.TakeTurn(t)
	const address = "https://docs.example.org/quickstart"
	for _, tc := range []struct {
		name, behavior                   string
		alt, remember, menu, unavailable bool
	}{
		{name: "ask", behavior: "ask", remember: true}, {name: "system", behavior: "system"}, {name: "override system", behavior: "system", alt: true}, {name: "override workspace", behavior: "workspace", alt: true}, {name: "context menu", behavior: "workspace", menu: true}, {name: "unavailable", behavior: "workspace", unavailable: true}, {name: "disabled", behavior: "ask", unavailable: true}, {name: "disabled menu", behavior: "ask", menu: true, unavailable: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 真实工作台挂载一条含链接的对话回复。
			d := testDesktop()
			openIdleConversation(d, "")
			d.preferencesPath = filepath.Join(t.TempDir(), "preferences.json")
			d.preferences.LinkOpenBehavior = tc.behavior
			if tc.unavailable {
				d.workspace.record.ExecutorSettings.ExecutorIDs = []string{"memory"}
			}
			tab := d.workspace.lastSessionTab
			tab.items = []viewItem{{Ordinal: 1, Item: &defs.Item{ID: "reply", TurnID: "turn", ModelCallID: "model", Kind: defs.ItemMessage, Message: &defs.Message{Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: "[Quickstart](" + address + ")"}}}}}}}
			tt := ui.NewTester(d.view, 1440, 900)
			defer tt.Close()
			tt.Advance(time.Second)
			r, ok := tt.Find("Quickstart")
			if !ok {
				t.Fatal(tt.Texts())
			}
			at := ui.Point{X: r.X + 5, Y: r.Y + r.H/2}
			// 2. 菜单不受默认方式影响，复制不触发打开。
			if tc.menu {
				tt.RightClickAt(at)
				want := []string{d.t("links.openWorkspace"), d.t("links.openSystem"), d.t("links.copy")}
				if !slices.Equal(tt.Menu(), want) {
					t.Fatalf("menu=%q", tt.Menu())
				}
				if tc.unavailable && tt.ChooseMenuItem(want[0]) == nil {
					t.Fatal("workspace enabled")
				}
				if err := tt.ChooseMenuItem(want[2]); err != nil || tt.Clipboard() != address || len(tt.OpenedURLs()) != 0 {
					t.Fatalf("copy: %v %q", err, tt.Clipboard())
				}
				return
			}
			if tc.alt {
				tt.HoldModifiers(ui.Alt)
			}
			tt.ClickAt(at)
			tt.HoldModifiers(0)
			tt.Frame()
			if tc.unavailable && tc.behavior == "workspace" {
				if err := tt.Click(d.t("links.fallback")); err != nil {
					t.Fatal(err)
				}
			} else if tc.behavior == "ask" || tc.alt {
				if !tt.HasText(address) || !tt.HasText(d.t("links.openWorkspace")) {
					t.Fatal(tt.Texts())
				}
				if tc.unavailable {
					if err := tt.Click(d.t("links.openWorkspace")); err == nil && len(d.workspace.layout.tabs) != 1 {
						t.Fatal("opened unavailable executor")
					}
				}
				if tc.remember {
					if err := tt.Click(d.t("links.remember")); err != nil {
						t.Fatal(err)
					}
				}
				if err := tt.Click(d.t("links.openSystem")); err != nil {
					t.Fatal(err)
				}
			}
			// 3. 仅勾选记住时写入默认设置。
			if !slices.Equal(tt.OpenedURLs(), []string{address}) {
				t.Fatalf("opened=%v", tt.OpenedURLs())
			}
			if tc.remember {
				loaded := testDesktop()
				loaded.preferencesPath = d.preferencesPath
				if err := loaded.loadPreferences(); err != nil || loaded.preferences.LinkOpenBehavior != "system" {
					t.Fatalf("remember=%s %v", loaded.preferences.LinkOpenBehavior, err)
				}
			} else if d.preferences.LinkOpenBehavior != tc.behavior {
				t.Fatal("unexpected preference change")
			}
		})
	}
}

// TestMessageSelectionAction 检查选区按钮与右键菜单捕获同一段正文，并传入各自的锚点。
func TestMessageSelectionAction(t *testing.T) {
	ui.TakeTurn(t)
	for _, test := range []struct {
		name  string
		touch bool
		right bool
	}{
		{name: "desktop button"},
		{name: "touch button", touch: true},
		{name: "desktop context menu", right: true},
		{name: "touch context menu", touch: true, right: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(test.touch)
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			const width, height = 840, 420
			tab.messageViewport = ui.Rect{W: width, H: height}
			const text = "Selected text from an assistant reply"
			var anchor ui.Rect
			var references []*defs.ReferenceContent
			tt := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Padding(24)).Children(func() {
					d.replyMarkdown(tab, replyRow{openComment: func(rect ui.Rect, captured []*defs.ReferenceContent) {
						anchor, references = rect, captured
					}}, "reply", "turn", func() string { return text }, nil)
				})
			}, width, height)
			defer tt.Close()
			bounds, ok := tt.Find(text)
			if !ok {
				t.Fatal(tt.Texts())
			}
			start := ui.Point{X: bounds.X + 1, Y: bounds.Center().Y}
			release := ui.Point{X: bounds.X + bounds.W - 1, Y: start.Y}
			tt.Press(start, 0)
			tt.MoveTo(release)
			tt.Release(release)
			tt.Advance(time.Second)
			label := d.t("reference.add")
			button, ok := tt.Find(label)
			if !ok {
				t.Fatal("选区释放后未显示引用按钮", tt.Texts())
			}
			wantAnchor := ui.Rect{X: release.X, Y: release.Y}
			if test.touch {
				wantAnchor = button
				if test.right {
					wantAnchor = ui.Rect{}
				}
			}
			if test.right {
				tt.RightClickAt(bounds.Center())
				tt.Advance(time.Second)
			}
			if err := tt.Click(label); err != nil {
				t.Fatal(err, tt.Texts())
			}
			if anchor != wantAnchor || len(references) != 1 || references[0].Source.ItemID != "reply" || references[0].Excerpt != text {
				t.Fatalf("锚点=%+v，期望 %+v；引用=%+v", anchor, wantAnchor, references)
			}
		})
	}
}

func TestResponsiveLinkPicker(t *testing.T) {
	ui.TakeTurn(t)
	for _, test := range []struct {
		name          string
		width, resize float32
		sheet         bool
	}{
		{name: "phone", width: 390, sheet: true},
		{name: "narrow to desktop", width: 899, resize: 900, sheet: true},
		{name: "desktop to narrow", width: 900, resize: 899},
		{name: "wide tablet", width: 1194},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := testDesktop()
			openIdleConversation(d, "")
			d.mobilePlatform = new(true)
			const address = "https://docs.example.org/start"
			d.linkPicker.Set(&conversationLink{workspace: d.workspace, address: address, at: ui.Point{X: 50, Y: 100}})
			tt := ui.NewTester(func() { d.applyAppearance(); d.linkPickerView() }, test.width, 844)
			defer tt.Close()
			openSystem := d.t("links.openSystem")
			checkPosition := func(sheet bool) {
				t.Helper()
				tt.Advance(time.Second)
				if r, ok := tt.Find(openSystem); !ok || (r.Y > 500) != sheet {
					t.Fatalf("sheet=%v bounds=%v %v", sheet, r, tt.Texts())
				}
			}
			checkPosition(test.sheet)
			if err := tt.Click(d.t("links.remember")); err != nil {
				t.Fatal(err)
			}
			if !tt.HasText(openSystem) || len(tt.OpenedURLs()) != 0 {
				t.Fatal("仅勾选记住不应关闭面板或打开网页", tt.Texts())
			}
			if test.resize != 0 {
				tt.Resize(test.resize, 844)
				checkPosition(!test.sheet)
			}
			if err := tt.Click(openSystem); err != nil || d.preferences.LinkOpenBehavior != "system" || !slices.Equal(tt.OpenedURLs(), []string{address}) {
				t.Fatal(err, tt.OpenedURLs())
			}
			tt.Advance(time.Second)
			if tt.HasText(openSystem) || d.linkPicker.Peek() != nil {
				t.Fatal("打开网页后面板没有关闭", tt.Texts())
			}
		})
	}
}

func TestTouchMessageActions(t *testing.T) {
	ui.TakeTurn(t)
	for _, user := range []bool{true, false} {
		d := testDesktop()
		d.mobilePlatform = new(true)
		openIdleConversation(d, "")
		tab := d.getSelectedSessionTab()
		const text = "Can you show me the error handling?"
		item := &defs.Item{ID: "u", TurnID: "turn", Kind: defs.ItemMessage, Message: &defs.Message{Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: text}}}}}
		if user {
			item.Message.From = &defs.Address{Kind: defs.IdentityUser}
		} else {
			item.ModelCallID = "call"
		}
		tab.items = []viewItem{{Ordinal: 1, Item: item}}
		tt := ui.NewTester(d.view, 390, 844)
		defer tt.Close()
		tt.Frame()
		if user {
			if tt.HasText(d.t("copy.message")) || tt.HasText(d.t("fork.from.here")) {
				t.Fatal(tt.Texts())
			}
			r, ok := tt.Find(text)
			if !ok || r.W >= 260 {
				t.Fatal("未收紧气泡", r)
			}
			point := ui.Point{X: r.X - 4, Y: r.Y + 12}
			tt.FingerDown(point)
			tt.Advance(time.Second)
			tt.FingerUp(point)
			tt.Advance(time.Second)
		}
		if err := tt.Click(d.t("copy.message")); err != nil || tt.Clipboard() != text {
			t.Fatal(err, tt.Texts(), tt.Clipboard())
		}
	}
}

// TestAgentChangeNotice 交接正文只进入模型上下文，不显示在时间线上。
func TestAgentChangeNotice(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct{ locale, want string }{{"zh-CN", "Agent 从 alpha 换成 beta"}, {"en", "Agent switched from alpha to beta"}} {
		d := testDesktop()
		d.preferences.Language = tc.locale
		summary := "private handoff text"
		view := viewItem{Item: &defs.Item{ID: "change", Kind: defs.ItemAgentChange, AgentChange: &defs.AgentChange{PreviousAgent: "alpha", Agent: "beta", HandoffSummary: &summary}}}
		tt := ui.NewTester(func() { d.applyAppearance(); d.itemView(d.getSelectedSessionTab(), replyRow{}, view, nil, nil, 390) }, 390, 140)
		if !tt.HasText(tc.want) || tt.HasText(summary) {
			t.Fatal(tt.Texts())
		}
		tt.Close()
	}
}

// fingerHistoryClient 返回不带轮次的消息，页面刷新不能依赖轮次回执。
type fingerHistoryClient struct {
	runtimeclient.Client
	requests []runtimeclient.ListItemsRequest
	fail     bool
	pages    map[storage.Ordinal]runtimeclient.ListItemsResult
}

func (c *fingerHistoryClient) ListItems(_ context.Context, p *runtimeclient.ListItemsRequest) (runtimeclient.ListItemsResult, error) {
	c.requests = append(c.requests, *p)
	if c.fail {
		return runtimeclient.ListItemsResult{}, fmt.Errorf("page unavailable")
	}
	if c.pages != nil {
		return c.pages[p.Cursor], nil
	}
	if p.Cursor == 0 {
		return runtimeclient.ListItemsResult{Items: []runtimeprotocol.LoggedItem{fingerMessage(10)}, NextCursor: 10}, nil
	}
	return runtimeclient.ListItemsResult{Items: []runtimeprotocol.LoggedItem{fingerMessage(9)}}, nil
}
func fingerMessage(n int) runtimeprotocol.LoggedItem {
	return runtimeprotocol.LoggedItem{Ordinal: storage.Ordinal(n), Item: &defs.Item{ID: defs.ItemID(fmt.Sprint(n)), Kind: defs.ItemMessage, Message: &defs.Message{Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: fmt.Sprintf("entry %02d", n)}}}}}}
}

// TestPullEarlierMessages 下拉时有阻尼和可见的进度图标，上一页到达后回到原阅读位置。
func TestPullEarlierMessages(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name          string
		pull          float32
		more, request bool
	}{
		{"partial", 52, true, false},
		{"load", 220, true, true},
		{"no history", 220, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(true)
			d.preferences.Workspace.Right.Open = false
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			tab.readingCtx = t.Context()
			client := &fingerHistoryClient{}
			win := &testUpdateWindow{updates: make(chan func(), 8)}
			d.client, d.window = client, win
			if tc.more {
				tab.itemCursor = 10
			}
			tab.mergeSavedItems([]runtimeprotocol.LoggedItem{fingerMessage(10)}, false)
			tt := ui.NewTester(d.view, 390, 844)
			defer tt.Close()
			tt.SetInsets(40, 0, 24, 0)
			tt.Advance(time.Second)
			// 1. 在不足一屏的历史上轻拉、深拉或翻到最早一页。
			before, ok := tt.Find("entry 10")
			if !ok {
				t.Fatal(tt.Texts())
			}
			idle := tt.Image()
			p := ui.Point{X: 188, Y: 240}
			tt.FingerDown(p)
			p.Y += tc.pull
			tt.FingerMove(p)
			drag, _ := tt.Find("entry 10")
			if tc.more && (drag.Y <= before.Y || drag.Y-before.Y >= tc.pull) {
				t.Fatalf("下拉没有阻尼位移：%.1f → %.1f", before.Y, drag.Y)
			}
			tt.FingerUp(p)
			tt.Advance(time.Second)
			d.tasks.Wait()
			if (len(client.requests) == 1) != tc.request || len(client.requests) > 1 {
				t.Fatal(client.requests)
			}
			// 2. 请求未返回时，转圈应在浮动顶栏下方，不在正文中插入提示行。
			if tc.request {
				waiting := tt.Image()
				changed := 0
				for y := 100; y < 164; y++ {
					for x := 175; x < 215; x++ {
						if idle.RGBAAt(x, y) != waiting.RGBAAt(x, y) {
							changed++
						}
					}
				}
				if changed < 20 || tt.HasText(d.t("loading.earlier.messages")) {
					t.Fatalf("翻页转圈不可见或重复提示：%d %v", changed, tt.Texts())
				}
				win.dispatch()
				tt.Advance(time.Second)
			}
			after, ok := tt.Find("entry 10")
			if !ok || math.Abs(float64(after.Y-before.Y)) > 1 || tt.HasText("entry 09") != tc.request {
				t.Fatalf("翻页后阅读位置变化：%v → %v，%v", before, after, tt.Texts())
			}
		})
	}
}

// TestPullIntoEarlierMessages 在旧页接入后继续下拉，显示更早的消息而不请求下一页。
func TestPullIntoEarlierMessages(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name    string
		release bool
	}{
		{name: "补页时手指仍按着"},
		{name: "补页后连续下拉", release: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(true)
			d.preferences.Style = "floating"
			d.preferences.Workspace.Right.Open = false
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			tab.readingCtx = t.Context()
			tab.itemCursor = 74
			page := runtimeclient.ListItemsResult{NextCursor: 26}
			for i := 26; i < 74; i++ {
				page.Items = append(page.Items, fingerMessage(i))
			}
			client := &fingerHistoryClient{pages: map[storage.Ordinal]runtimeclient.ListItemsResult{74: page}}
			win := &testUpdateWindow{updates: make(chan func(), 8)}
			d.client, d.window = client, win
			for i := 74; i <= 125; i++ {
				tab.mergeSavedItems([]runtimeprotocol.LoggedItem{fingerMessage(i)}, false)
			}
			tt := ui.NewTester(d.view, 384, 844)
			defer tt.Close()
			tt.SetInsets(40, 0, 24, 0)
			tab.messageList.ScrollTo(0, s.Start)
			tt.Advance(time.Second)
			if !tt.HasText("entry 74") {
				t.Fatal(tt.Texts())
			}

			// 1. 在页首下拉发起请求，把回包保留到指定的手势阶段。
			p := ui.Point{X: 190, Y: 255}
			tt.FingerDown(p)
			for range 11 {
				p.Y += 15
				tt.FingerMove(p)
				tt.Advance(16 * time.Millisecond)
			}
			if tc.release {
				tt.FingerUp(p)
				tt.Advance(72 * time.Millisecond)
			}
			d.tasks.Wait()
			if len(client.requests) != 1 || client.requests[0].Cursor != 74 {
				t.Fatal(client.requests)
			}
			before, ok := tt.Find("entry 74")
			win.dispatch()
			tt.Frame()
			if after, found := tt.Find("entry 74"); !ok || !found || math.Abs(float64(after.Y-before.Y)) > 2 {
				t.Errorf("补页时原首行跳动：%v → %v", before, after)
			}

			// 2. 继续向更早方向滚动；连续下拉复用同一个起手位置。
			if tc.release {
				for range 3 {
					p = ui.Point{X: 190, Y: 325}
					tt.FingerDown(p)
					for range 4 {
						p.Y += 20
						tt.FingerMove(p)
						tt.Advance(16 * time.Millisecond)
					}
					tt.FingerUp(p)
					tt.Advance(82 * time.Millisecond)
				}
			} else {
				for range 8 {
					p.Y += 11
					tt.FingerMove(p)
					tt.Advance(16 * time.Millisecond)
				}
				tt.Advance(160 * time.Millisecond)
				tt.FingerUp(p)
			}
			d.tasks.Wait()
			if len(client.requests) != 1 {
				t.Errorf("尚未到新页首时又请求了历史：%v", client.requests)
			}
			if earlier, ok := tt.Find("entry 71"); !ok || !tab.messageViewport.Contains(earlier.Center()) {
				t.Errorf("继续下拉没有显示更早的消息：%v", tt.Texts())
			}
		})
	}
}

// TestFingerHistory 验证触控补页、无轮次回执的刷新与 ACP 原地重订阅。
func TestFingerHistory(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name          string
		n             int
		replace, fail bool
	}{{"long", 15, false, false}, {"short", 1, false, false}, {"retry", 1, false, true}, {"replace", 1, true, false}} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(true)
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			tab.readingCtx = t.Context()
			tab.itemCursor = 10
			client := &fingerHistoryClient{fail: tc.fail}
			win := &testUpdateWindow{updates: make(chan func(), 8)}
			d.client = client
			d.window = win
			for i := range tc.n {
				tab.mergeSavedItems([]runtimeprotocol.LoggedItem{fingerMessage(i + 10)}, false)
			}
			if tc.replace {
				tab.items = []viewItem{{Item: fingerMessage(99).Item, Ordinal: 99}}
			}
			tt := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.itemsView(tab, nil) })
			}, 390, 420)
			defer tt.Close()
			tt.Advance(time.Second)
			if tc.replace {
				d.handleClientEvent(d.serverConnection, &runtimeclient.SessionSyncing{ConversationID: "conversation", SessionID: "root"})
				d.handleClientEvent(d.serverConnection, &runtimeclient.SessionSynced{ConversationID: "conversation", SessionID: "root", External: true, HistoryAction: runtimeclient.HistoryReplace})
				d.tasks.Wait()
				tt.Frame()
				if !tt.HasText("entry 99") {
					t.Fatal("尾页到达之前清空了历史", tt.Texts())
				}
				win.dispatch()
				tt.Advance(time.Second)
				if !tt.HasText("entry 10") || tt.HasText("entry 99") {
					t.Fatal(tt.Texts())
				}
				client.requests = nil
			}
			for range 6 {
				tt.FingerDown(ui.Point{X: 160, Y: 30})
				tt.FingerMove(ui.Point{X: 160, Y: 55})
				tt.FingerMove(ui.Point{X: 160, Y: 380})
				tt.FingerUp(ui.Point{X: 160, Y: 380})
				tt.Advance(time.Second)
				d.tasks.Wait()
				if len(client.requests) > 0 {
					break
				}
			}
			if len(client.requests) != 1 || client.requests[0].Cursor != 10 {
				t.Fatal(client.requests, tt.Texts())
			}
			before, _ := tt.Find("entry 10")
			win.dispatch()
			tt.Frame()
			if tc.n > 1 {
				// 前插不挪动原首行，随后才平滑收回加载图标所在的空间。
				first, ok := tt.Find("entry 10")
				if !ok || math.Abs(float64(first.Y-before.Y)) > 2 {
					t.Fatalf("补页首帧跳动 %v -> %v", before, first)
				}
			}
			tt.Advance(time.Second)
			if tc.fail {
				if !tt.HasText(d.t("retry")) {
					t.Fatal(tt.Texts())
				}
				return
			}
			if tc.n > 1 {
				after, ok := tt.Find("entry 10")
				if !ok || math.Abs(float64(after.Y-16)) > 1 || after.Y >= before.Y {
					t.Fatalf("加载结束后原首行没有回到顶部 %v -> %v", before, after)
				}
				tt.FingerDown(ui.Point{X: 160, Y: 50})
				tt.FingerMove(ui.Point{X: 160, Y: 70})
				tt.FingerMove(ui.Point{X: 160, Y: 300})
				tt.FingerUp(ui.Point{X: 160, Y: 300})
				tt.Advance(time.Second)
			}
			if !tt.HasText("entry 09") {
				t.Fatal(tt.Texts())
			}
		})
	}
}

// TestRunningRowContinuity 同一轮流式更新期间保留运行提示实例。
func TestRunningRowContinuity(t *testing.T) {
	ui.TakeTurn(t)
	for _, mobile := range []bool{true, false} {
		t.Run(fmt.Sprint(mobile), func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = &mobile
			openIdleConversation(d, "busy")
			tab := d.getSelectedSessionTab()
			msg := fingerMessage(10).Item
			msg.TurnID = "earlier"
			msg.ModelCallID = "call"
			tab.mergeStreamingItem(msg, 1)
			tt := ui.NewTester(func() { d.applyAppearance(); d.itemsView(tab, nil) }, 390, 460)
			defer tt.Close()
			id := func() uint64 {
				for _, n := range tt.Access().Nodes {
					if n.Label == "Waiting" {
						return n.ID
					}
				}
				return 0
			}
			// 同一时间步连续更新时，旋转图标的像素应持续变化。
			spinner := func() []byte {
				r, ok := tt.Find("Waiting")
				if !ok {
					t.Fatal(tt.Texts())
				}
				frame := tt.Image()
				var pixels []byte
				for y := int(r.Y); y < int(r.Y+r.H); y++ {
					start := frame.PixOffset(0, y)
					pixels = append(pixels, frame.Pix[start:start+int(r.X+r.W)*4]...)
				}
				return pixels
			}
			tt.Advance(time.Second)
			changes := 0
			last := spinner()
			first := id()
			for range 20 {
				text := "a"
				d.handleClientEvent(d.serverConnection, &runtimeclient.ItemChanged{ConversationID: "conversation", SessionID: "root", TurnID: "earlier", ItemIndex: 1, Delta: &agent.AgentItemDelta{Text: text}})
				tt.Advance(60 * time.Millisecond)
				now := spinner()
				if !bytes.Equal(now, last) {
					changes++
				}
				last = now
				if first == 0 || id() != first {
					t.Fatal(first, id(), tt.Texts())
				}
			}
			if changes < 3 {
				t.Fatal("等待圆点没有持续变化", changes)
			}
		})
	}
}

// TestStreamingMarkdownContinuity 追加下一段时不替换正在阅读的首段。
func TestStreamingMarkdownContinuity(t *testing.T) {
	ui.TakeTurn(t)
	for _, touch := range []bool{true, false} {
		t.Run(fmt.Sprint(touch), func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = &touch
			openIdleConversation(d, "busy")
			tab := d.getSelectedSessionTab()
			msg := fingerMessage(10).Item
			msg.TurnID = "busy"
			msg.ModelCallID = "call"
			msg.Message.Content[0].Text.Text = "First block\n\nReply"
			tab.mergeStreamingItem(msg, 1)
			tt := ui.NewTester(func() { d.applyAppearance(); d.itemsView(tab, nil) }, 390, 460)
			defer tt.Close()
			tt.Advance(time.Second)
			id := func() uint64 {
				for _, n := range tt.Access().Nodes {
					if n.Label == "First block" {
						return n.ID
					}
				}
				return 0
			}
			first := id()
			for i := range 20 {
				d.handleClientEvent(d.serverConnection, &runtimeclient.ItemChanged{ConversationID: "conversation", SessionID: "root", TurnID: "busy", ItemIndex: 1, Delta: &agent.AgentItemDelta{Text: "a"}})
				tt.Advance(time.Millisecond * 50)
				if first == 0 || id() != first || !tt.HasText("Reply"+strings.Repeat("a", i+1)) {
					t.Fatal(i, first, id(), tt.Texts())
				}
			}
			// 完成消息、保存和结束轮次是三个独立回执，首段在交接期间保持原节点。
			msg.Message.Content[0].Text.Text += strings.Repeat("a", 20)
			d.handleClientEvent(d.serverConnection, &runtimeclient.ItemChanged{ConversationID: "conversation", SessionID: "root", TurnID: "busy", ItemIndex: 1, Type: agent.AgentEventItemCompleted, Item: msg})
			tt.Advance(time.Second)
			if id() != first || !tt.HasText("Waiting") || tt.HasText(d.t("copy.message")) {
				t.Fatal(first, id(), tt.Texts())
			}
			d.handleClientEvent(d.serverConnection, &runtimeclient.ItemsSaved{ConversationID: "conversation", SessionID: "root", Items: []runtimeprotocol.LoggedItem{{Item: msg, Ordinal: 10}}})
			tt.Frame()
			if id() != first || tt.HasText(d.t("copy.message")) {
				t.Fatal(first, id(), tt.Texts())
			}
			d.handleClientEvent(d.serverConnection, &runtimeclient.TurnFinished{ConversationID: "conversation", SessionID: "root", TurnID: "busy", Status: defs.TurnStatusCompleted})
			tt.Advance(time.Second)
			if id() != first || tt.HasText("Waiting") || touch && !tt.HasText(d.t("copy.message")) {
				t.Fatal(first, id(), tt.Texts())
			}

		})
	}
}

// TestReasoningDuration 仅完整观察到的思考显示耗时，历史记录不推算时长。
func TestReasoningDuration(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		duration time.Duration
		title    string
	}{{0, "思考完成"}, {8 * time.Second, "思考了 8s"}, {75 * time.Second, "思考了 1m 15s"}} {
		t.Run(tc.title, func(t *testing.T) {
			d := testDesktop()
			tab := d.getSelectedSessionTab()
			item := &defs.Item{ID: "r", Kind: defs.ItemReasoning, Reasoning: &defs.Reasoning{Summary: []string{"检查布局"}}}
			if tc.duration > 0 {
				tab.applyItemChange(&runtimeclient.ItemChanged{Type: agent.AgentEventItemStarted, Item: item})
				tab.items[0].reasoningStarted = tab.items[0].reasoningStarted.Add(-tc.duration)
				tab.applyItemChange(&runtimeclient.ItemChanged{Type: agent.AgentEventItemCompleted, Item: item})
			}
			tab.mergeSavedItems([]runtimeprotocol.LoggedItem{{Item: item, Ordinal: 1}}, true)
			tt := ui.NewTester(func() { d.applyAppearance(); d.reasoningLine(tab, func() viewItem { return tab.items[0] }, "r") }, 390, 120)
			defer tt.Close()
			if !tt.HasText(tc.title) {
				t.Fatal(tt.Texts())
			}
		})
	}
}

// TestReplyExcerptReveal 稳定挂载的长回复可反复定位末段，摘录不会落在输入卡后。
func TestReplyExcerptReveal(t *testing.T) {
	ui.TakeTurn(t)
	for _, touch := range []bool{true, false} {
		t.Run(fmt.Sprint(touch), func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = &touch
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			m := fingerMessage(1)
			m.Item.TurnID = "reply"
			m.Item.ModelCallID = "model"
			const first, last, neighbor = "Target excerpt near the end", "Second target paragraph", "Unrelated paragraph"
			const excerpt = first + "\n\n" + last
			m.Item.Message.Content[0].Text.Text = strings.Repeat("A long paragraph before the target\n\n", 50) + neighbor + "\n\n" + excerpt + "\n\n" + strings.Repeat("Afterwards\n\n", 6)
			tab.mergeSavedItems([]runtimeprotocol.LoggedItem{m}, false)
			tt := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.sessionTabView(tab) })
			}, 390, 600)
			defer tt.Close()
			tt.Advance(time.Second)
			nodeID := func() uint64 {
				for _, node := range tt.Access().Nodes {
					if node.Label == first {
						return node.ID
					}
				}
				return 0
			}
			for range 2 {
				tab.messageList.ScrollTo(0, s.Start)
				tt.Frame()
				tab.replyJump = &defs.ReferenceContent{Source: defs.ReferenceSource{Kind: "reply", ItemID: m.Item.ID}, Excerpt: excerpt}
				tab.replyLocated = false
				tab.itemsChanged.Notify()
				for range 12 {
					tt.Advance(25 * time.Millisecond)
				}
				r, ok := tt.Find(first)
				end, endOK := tt.Find(last)
				other, otherOK := tt.Find(neighbor)
				input, _ := tt.Find(d.t("message"))
				if !ok || !endOK || !otherOK || other.Y < 0 || r.Y < 0 || end.Y <= r.Y || end.Y+end.H > input.Y || tab.replyJump != nil {
					t.Fatal(r, input, tab.replyJump)
				}
				id := nodeID()
				before := tt.Image()
				unrelated := before.RGBAAt(int(other.X+8), int(other.Y+2))
				startColor := before.RGBAAt(int(r.X+8), int(r.Y+2))
				endColor := before.RGBAAt(int(end.X+8), int(end.Y+2))
				for range 30 {
					tt.Advance(100 * time.Millisecond)
					if pixel := tt.Image().RGBAAt(int(other.X+8), int(other.Y+2)); pixel != unrelated {
						t.Fatal("非目标段落底色变化", pixel, unrelated)
					}
					if id == 0 || nodeID() != id {
						t.Fatal("高亮过程中替换了阅读器", id, nodeID())
					}
				}
				tt.Frame()
				if after := tt.Image(); after.RGBAAt(int(r.X+8), int(r.Y+2)) == startColor || after.RGBAAt(int(end.X+8), int(end.Y+2)) == endColor {
					t.Fatal("跨段摘录未完整高亮", r, end)
				}
			}
		})
	}
}

// TestPinnedJumpToLatest 回底动画中回复继续增长时仍应贴住最新消息。
func TestPinnedJumpToLatest(t *testing.T) {
	ui.TakeTurn(t)
	for _, touch := range []bool{true, false} {
		t.Run(fmt.Sprint(touch), func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = &touch
			openIdleConversation(d, "busy")
			tab := d.getSelectedSessionTab()
			for i := 1; i <= 35; i++ {
				m := fingerMessage(i)
				tab.mergeSavedItems([]runtimeprotocol.LoggedItem{m}, false)
			}
			tab.pinnedTurn = "2"
			tt := ui.NewTester(func() { d.applyAppearance(); d.itemsView(tab, nil) }, 390, 440)
			defer tt.Close()
			for range 30 {
				tt.Advance(30 * time.Millisecond)
			}
			if err := tt.Click("Jump to latest"); err != nil {
				t.Fatal(err)
			}
			for i := range 8 {
				tt.Advance(16 * time.Millisecond)
				tab.mergeSavedItems([]runtimeprotocol.LoggedItem{fingerMessage(i + 40)}, true)
				tab.itemsChanged.Notify()
			}
			for range 40 {
				tt.Advance(30 * time.Millisecond)
			}
			if !tab.messageList.AtEnd() || !tt.HasText("entry 47") {
				t.Fatal("回底未追到最新消息", tt.Texts())
			}
			tab.mergeSavedItems([]runtimeprotocol.LoggedItem{fingerMessage(48)}, true)
			tab.itemsChanged.Notify()
			tt.Advance(time.Second)
			if !tab.messageList.AtEnd() || !tt.HasText("entry 48") {
				t.Fatal("回底后未继续跟随", tt.Texts())
			}
		})
	}
}

// TestMessageScrollAfterRemount 切换语言重挂消息区后，保留跟底或回看的位置。
func TestMessageScrollAfterRemount(t *testing.T) {
	ui.TakeTurn(t)
	if err := registerFonts(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name      string
		pin       string
		jumpToEnd bool
		readBack  bool
	}{
		{name: "following-long-reply", pin: "2", jumpToEnd: true},
		{name: "pinned-short-reply", pin: "34"},
		{name: "reading-history", readBack: true},
		{name: "reading-after-jump", pin: "2", jumpToEnd: true, readBack: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 挂载消息区，再按场景回底或回看。
			d := testDesktop()
			d.mobilePlatform = new(true)
			d.preferences.Language = "en"
			d.preferences.Workspace.Right.Open = false
			d.preferences.Style = "floating"
			openIdleConversation(d, "busy")
			tab := d.getSelectedSessionTab()
			for i := 1; i <= 35; i++ {
				tab.mergeSavedItems([]runtimeprotocol.LoggedItem{fingerMessage(i)}, false)
			}
			tab.pinnedTurn = tc.pin
			tt := ui.NewTester(d.view, 390, 844)
			defer tt.Close()
			tt.SetInsets(40, 0, 24, 0)
			settle := func() {
				for range 50 {
					tt.Advance(32 * time.Millisecond)
				}
			}
			settle()
			if tc.jumpToEnd {
				button, ok := tt.Find("Jump to latest")
				if !ok {
					t.Fatal("没有回底按钮")
				}
				tt.FingerDown(button.Center())
				tt.FingerUp(button.Center())
				settle()
				if !tab.messageList.AtEnd() || !tt.HasText("entry 35") {
					t.Fatal("点击后未到底", tt.Texts())
				}
			}
			if tc.readBack {
				tt.Scroll(ui.Point{X: 195, Y: 400}, 0, -350)
				settle()
				if tab.messageList.AtEnd() {
					t.Fatal("回看未离开底部")
				}
			}
			first, _ := tab.messageList.Visible()

			// 2. 用语言切换重挂消息区，再检查阅读位置。
			d.preferences.Language = "zh-CN"
			d.appearanceChanged.Notify()
			settle()
			switch {
			case tc.readBack:
				after, _ := tab.messageList.Visible()
				if after != first || tab.messageList.AtEnd() {
					t.Fatalf("回看位置未保留：首行 %d → %d，到底=%v", first, after, tab.messageList.AtEnd())
				}
			case tc.jumpToEnd:
				if !tab.messageList.AtEnd() || !tt.HasText("entry 35") {
					t.Fatal("重挂后未保留底部", tt.Texts())
				}
			default:
				question, ok := tt.Find("entry 34")
				input, _ := tt.Find(d.t("message"))
				if !ok || question.Y < 100 || question.Y > 150 || input.Y-question.Y-question.H < 500 {
					t.Fatalf("重挂后短回复未保留满屏：问题=%+v，输入=%+v", question, input)
				}
			}
		})
	}
}

// TestNewQuestionAfterJumpToLatest 回底过程中和落底后，新提问都要重新独占一屏。
func TestNewQuestionAfterJumpToLatest(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name           string
		settled, stale bool
	}{{"during", false, false}, {"after", true, false}, {"stale-turn", false, true}} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(true)
			d.preferences.Workspace.Right.Open = false
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			win := &testUpdateWindow{updates: make(chan func(), 16)}
			client := &historyPageClient{Client: &sidebarInvalidationClient{}}
			d.client, d.window = client, win
			defer d.tasks.Wait()
			for i := 1; i <= 45; i++ {
				m := fingerMessage(i)
				tab.mergeSavedItems([]runtimeprotocol.LoggedItem{m}, false)
			}
			tab.pinnedTurn = "2"
			tab.composer.draft = &conversationDraft{Content: replaceDraftText(nil, "New question")}
			tt := ui.NewTester(d.view, 390, 844)
			defer tt.Close()
			tt.SetInsets(40, 0, 24, 0)
			wait := func() {
				for range 36 {
					tt.Advance(30 * time.Millisecond)
				}
			}
			wait()
			tap := func(label string) {
				t.Helper()
				r, ok := tt.Find(label)
				if !ok {
					t.Fatal(label, tt.Texts())
				}
				tt.FingerDown(r.Center())
				tt.FingerUp(r.Center())
			}
			tap("Jump to latest")
			tt.Advance(16 * time.Millisecond)
			if tc.settled {
				wait()
			}
			if tab.messageList.AtEnd() != tc.settled {
				t.Fatal("回底阶段不符", tab.messageList.AtEnd())
			}
			if tc.stale {
				d.workspace.sessionInfos[0].ActiveTurnID = "previous"
				tab.turns["previous"] = defs.Turn{ID: "previous", Status: defs.TurnStatusCompleted}
				tab.activeTurnChanged.Notify()
				tt.Frame()
			}
			tap(d.t("send"))
			d.tasks.Wait()
			win.dispatch()
			if len(client.inputs) != 1 {
				t.Fatal(len(client.inputs))
			}
			m := fingerMessage(46)
			m.Item.ID = "queued"
			m.Item.TurnID = "new"
			m.Item.Message.From = &defs.Address{Kind: defs.IdentityUser}
			m.Item.Message.Content = client.inputs[0].Content
			d.handleClientEvent(d.serverConnection, &runtimeclient.ItemsSaved{ConversationID: "conversation", SessionID: "root", Items: []runtimeprotocol.LoggedItem{m}})
			wait()
			r, ok := tt.Find("New question")
			input, _ := tt.Find(d.t("message"))
			if !ok || r.Y < 100 || r.Y > 150 || input.Y-r.Y-r.H < 500 {
				t.Fatalf("新提问未顶置或预留空白不足，正文=%+v 输入=%+v", r, input)
			}
		})
	}
}

// TestToolWaitingIndicator 工具卡、聚合行和流式正文正在输出时，不重复显示轮尾呼吸点。
func TestToolWaitingIndicator(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name                            string
		expand, group, complete, stream bool
	}{{"expanded", true, false, false, false}, {"collapsed", false, false, false, false}, {"gap", false, false, true, false}, {"stream", false, false, true, true}, {"group-running", false, true, false, false}, {"group-gap", false, true, true, false}} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(true)
			d.preferences.Workspace.Right.Open = false
			d.preferences.ProcessAggregation.Tools = tc.group
			openIdleConversation(d, "turn")
			tab := d.getSelectedSessionTab()
			tab.items = []viewItem{{Item: &defs.Item{ID: "call", TurnID: "turn", Kind: defs.ItemToolCall, ToolCall: &defs.ToolCall{CallID: "test", Name: "bash", Status: defs.ToolCallReady, Arguments: `{"command":"go test ./..."}`}}, Ordinal: 1}}
			tt := ui.NewTester(d.view, 390, 844)
			defer tt.Close()
			tt.SetLocale("en")
			tt.Advance(time.Second)
			if tc.expand {
				if err := tt.Click("执行 go test ./..."); err != nil {
					t.Fatal(err)
				}
				tt.Advance(time.Second)
				if !tt.HasText(d.t("full.arguments")) {
					t.Fatal(tt.Texts())
				}
			}
			if tc.complete {
				tab.items = append(tab.items, viewItem{Item: &defs.Item{ID: "result", TurnID: "turn", Kind: defs.ItemToolResult, ToolResult: &defs.ToolResult{CallID: "test", Content: json.RawMessage(`{"exit_code":0}`)}}, Ordinal: 2})
				if tc.stream {
					reply := fingerMessage(3).Item
					reply.TurnID = "turn"
					reply.ModelCallID = "reply"
					tab.items = append(tab.items, viewItem{Item: reply, Streaming: true})
				}
				tab.itemsChanged.Notify()
				tt.Frame()
				tt.Advance(300 * time.Millisecond)
				if tt.HasText("Waiting") {
					t.Fatal("空档不足 400ms 就出现等待点", tt.Texts())
				}
				tt.Advance(250 * time.Millisecond)
			}
			if tt.HasText("Waiting") != (tc.complete && !tc.stream) {
				t.Fatal("等待点与当前工具或正文状态不符", tt.Texts())
			}
			if !tc.group && tt.HasText("Running") == tc.complete {
				t.Fatal("工具运行状态不符", tt.Texts())
			}
			if tc.stream && !tt.HasText("entry 03") {
				t.Fatal(tt.Texts())
			}
		})
	}
}

// TestShortPinnedReplyScrollsToEnd 检查短回复回底不反向跳动，且提问仍靠上独占一屏。
func TestShortPinnedReplyScrollsToEnd(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name  string
		touch bool
	}{
		{name: "desktop"},
		{name: "touch", touch: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 准备可回看的历史和一轮置顶的短问答。
			d := testDesktop()
			d.mobilePlatform = &tc.touch
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			for i := 1; i <= 32; i++ {
				m := fingerMessage(i)
				switch i {
				case 31:
					m.Item.TurnID = "last"
					m.Item.Message.From = &defs.Address{Kind: defs.IdentityUser}
				case 32:
					m.Item.TurnID = "last"
					m.Item.ModelCallID = "model"
				}
				tab.mergeSavedItems([]runtimeprotocol.LoggedItem{m}, false)
			}
			tab.pinnedTurn = "31"
			tester := ui.NewTester(func() { d.applyAppearance(); d.itemsView(tab, nil) }, 390, 440)
			defer tester.Close()
			tester.Advance(time.Second)
			pinned, ok := tester.Find("entry 31")
			if !ok || pinned.Y > 40 {
				t.Fatal("初始提问未靠上", pinned)
			}

			// 2. 即使末条回复仍完整可见，也能回到本轮开头。
			for _, distance := range []float32{285, 80} {
				tester.Scroll(ui.Point{X: 190, Y: 200}, 0, -distance)
				before, ok := tester.Find("entry 32")
				if !ok || before.Y < 0 || before.Y+before.H > 440 || tab.messageList.AtEnd() {
					t.Fatalf("回底前短回复应仍在视口内且列表未到底：%+v", before)
				}
				if err := tester.Click("Jump to latest"); err != nil {
					t.Fatal(err)
				}
				previousY := before.Y
				for frame := range 60 {
					reply, ok := tester.Find("entry 32")
					if !ok || reply.Y > previousY+2 {
						t.Fatalf("第 %d 帧短回复反向跳动或不可见：上一帧 Y=%.1f，本帧=%+v", frame, previousY, reply)
					}
					previousY = reply.Y
					tester.Advance(16 * time.Millisecond)
				}
				question, ok := tester.Find("entry 31")
				if !ok || !tab.messageList.AtEnd() || math.Abs(float64(question.Y-pinned.Y)) > 1 {
					t.Fatalf("上翻 %.0f 后回底丢失满屏：提问 %+v → %+v", distance, pinned, question)
				}
			}
		})
	}
}

// TestProcessGroupActionPreview 检查聚合组按仍在执行的工具切换预览，流式正文只保留忙碌状态。
func TestProcessGroupActionPreview(t *testing.T) {
	ui.TakeTurn(t)
	if err := registerFonts(); err != nil {
		t.Fatal(err)
	}
	for _, width := range []float32{360, 390} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(true)
			d.preferences.Language, d.preferences.Style, d.preferences.Theme = "en", "floating", "dark"
			d.preferences.Palette = "neutral"
			d.preferences.ProcessAggregation.ProgressReplies = true
			openIdleConversation(d, "turn")
			tester := ui.NewTester(d.view, width, 844)
			defer tester.Close()
			tester.SetInsets(48, 0, 34, 0)
			tester.Advance(time.Second)

			// 1. 较早的工具仍在运行时，下一条回复开始输出，较晚的工具先返回。
			updateItem := func(typ agent.AgentEventType, index int, item *defs.Item, delta *agent.AgentItemDelta) {
				d.handleClientEvent(d.serverConnection, &runtimeclient.ItemChanged{
					ConversationID: "conversation", SessionID: "root", TurnID: "turn", Type: typ, ItemIndex: index, Item: item, Delta: delta,
				})
			}
			tool := func(id defs.ItemID, name, args string) *defs.Item {
				return &defs.Item{ID: id, TurnID: "turn", Kind: defs.ItemToolCall, ToolCall: &defs.ToolCall{CallID: string(id), Name: name, Arguments: args, Status: defs.ToolCallReady}}
			}
			result := func(index int, id string, failed bool) {
				value := &defs.ToolResult{CallID: id}
				if failed {
					value.Error = &defs.ToolError{Message: "Command failed"}
				}
				updateItem(agent.AgentEventItemCompleted, index, &defs.Item{ID: defs.ItemID("result-" + id), TurnID: "turn", Kind: defs.ItemToolResult, ToolResult: value}, nil)
			}
			reply := &defs.Item{ID: "reply", TurnID: "turn", Kind: defs.ItemMessage, ModelCallID: "model", Message: &defs.Message{
				Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{}}},
			}}
			updateItem(agent.AgentEventItemCompleted, 1, tool("read", "read_file", `{"path":"alpha.go"}`), nil)
			updateItem(agent.AgentEventItemStarted, 2, reply, nil)
			updateItem(agent.AgentEventItemCompleted, 3, tool("command", "bash", `{"command":"false"}`), nil)
			updateItem(agent.AgentEventItemDelta, 2, nil, &agent.AgentItemDelta{Text: "Checking the results."})
			result(4, "command", true)

			// 2. 浏览多帧和窗口重新进入后，组头仍在实际绘制剩余工具的动作。
			checkPreview := func() {
				t.Helper()
				counts := "2 tool calls, 1 agent message"
				button, found := tester.AccessByRole(ui.RoleButton, counts+" Read alpha.go")
				if !found || button.Bounds.W <= 0 || button.Bounds.H <= 0 {
					t.Fatalf("active tool missing from grouped preview: %q", tester.Texts())
				}
				action, shown := tester.Find("Read")
				if !shown || action.W <= 0 || action.H <= 0 || !button.Bounds.Contains(action.Center()) {
					t.Fatalf("active action is clipped out of the group row: %+v in %+v", action, button.Bounds)
				}
				frame := tester.Image()
				background := frame.RGBAAt(int(action.X), int(button.Bounds.Y)+2)
				var ink int
				for y := int(action.Y); y < int(action.Y+action.H); y++ {
					for x := int(action.X); x < int(action.X+action.W); x++ {
						if frame.RGBAAt(x, y) != background {
							ink++
						}
					}
				}
				if ink < 4 {
					t.Fatalf("active action has no painted text at %+v (pixels=%d)", action, ink)
				}
			}
			for range 3 {
				tester.Advance(32 * time.Millisecond)
				checkPreview()
			}
			tester.SetWindowHidden(true)
			tester.SetWindowHidden(false)
			tester.Advance(time.Second)
			checkPreview()

			// 3. 所有工具结束后没有旧动作；正文仍在输出时不显示等待圆点。
			result(5, "read", false)
			tester.Advance(time.Second)
			if _, ok := tester.AccessByRole(ui.RoleButton, "2 tool calls, 1 agent message"); !ok || tester.HasExactText("Waiting") || tester.HasExactText("Read") {
				t.Fatalf("stale action or waiting while reply is streaming: %q", tester.Texts())
			}
		})
	}
}

// TestStreamingToolContinuity 检查参数增量只更新展示，不重置工具的运行指示和展开状态。
func TestStreamingToolContinuity(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name        string
		group, open bool
	}{
		{"standalone-collapsed", false, false},
		{"standalone-expanded", false, true},
		{"grouped-collapsed", true, false},
		{"grouped-expanded", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 开始一个正在接收参数的工具，按测试场景展开过程组和参数详情。
			d := testDesktop()
			d.mobilePlatform = new(true)
			d.preferences.ProcessAggregation.Tools = tc.group
			openIdleConversation(d, "turn")
			tab := d.getSelectedSessionTab()
			tab.applyItemChange(&runtimeclient.ItemChanged{Type: agent.AgentEventItemStarted, TurnID: "turn", ItemIndex: 1, Item: &defs.Item{
				ID: "call", TurnID: "turn", Kind: defs.ItemToolCall,
				ToolCall: &defs.ToolCall{CallID: "call", Name: "bash", Arguments: `{"command":"streamed`},
			}})
			tt := ui.NewTester(func() { d.applyAppearance(); d.itemsView(tab, nil) }, 390, 580)
			defer tt.Close()
			click := func(label string) {
				t.Helper()
				if err := tt.Click(label); err != nil {
					t.Fatal(err, tt.Texts())
				}
				tt.Advance(time.Second)
			}
			title := d.t("process.actions.bash")
			arguments := d.t("full.arguments")
			if tc.group {
				click(fmt.Sprintf(d.t("process.tools_one"), 1))
			}
			openArguments := func() {
				t.Helper()
				// 过程组和成员都可能显示同一动作，只点击成员的运行图标。
				spinner, ok := tt.Find("Running")
				if !ok {
					t.Fatal("running indicator missing", tt.Texts())
				}
				tt.ClickAt(spinner.Center())
				tt.Advance(time.Second)
				click(arguments)
			}
			if tc.open {
				openArguments()
			}
			id := func(label string) uint64 {
				for _, node := range tt.Access().Nodes {
					if node.Label == label {
						return node.ID
					}
				}
				return 0
			}
			spinnerPixels := func() []byte {
				t.Helper()
				r, ok := tt.Find("Running")
				if !ok || r.W == 0 || r.H == 0 {
					t.Fatal("running indicator missing", tt.Texts())
				}
				frame := tt.Image()
				var pixels []byte
				for y := int(r.Y); y < int(r.Y+r.H); y++ {
					pixels = append(pixels, frame.Pix[frame.PixOffset(int(r.X), y):frame.PixOffset(int(r.X+r.W), y)]...)
				}
				return pixels
			}
			titleID := id(title)
			if titleID == 0 || tt.HasText("streamed") != tc.open {
				t.Fatalf("tool not in the initial running state: title=%d text=%q", titleID, tt.Texts())
			}

			// 2. 逐段追加工具参数；标题和运行图标留在原位，已展开的参数继续显示。
			want := "streamed"
			last, changes := spinnerPixels(), 0
			for _, delta := range []string{"-one", "-two", "-three"} {
				d.handleClientEvent(d.serverConnection, &runtimeclient.ItemChanged{
					Type: agent.AgentEventItemDelta, ConversationID: "conversation", SessionID: "root", TurnID: "turn", ItemIndex: 1,
					Delta: &agent.AgentItemDelta{Arguments: delta},
				})
				tt.Advance(80 * time.Millisecond)
				want += delta
				now := spinnerPixels()
				if !bytes.Equal(now, last) {
					changes++
				}
				last = now
				if got := id(title); got != titleID {
					t.Errorf("after %q: tool title replaced (%d → %d)", delta, titleID, got)
				}
				if tt.HasText(arguments) != tc.open || tt.HasText(want) != tc.open {
					t.Errorf("after %q: disclosure or arguments changed unexpectedly: %q", delta, tt.Texts())
				}
			}
			if changes < 2 {
				t.Error("spinner phase kept restarting during argument updates")
			}
			if !tc.open {
				openArguments()
				if !tt.HasText(want) {
					t.Fatalf("reopened arguments are stale: %q", tt.Texts())
				}
			}
			// 3. 生成最后一个括号后，命令摘要和命令区都应在结果到来前显示。
			d.handleClientEvent(d.serverConnection, &runtimeclient.ItemChanged{
				Type: agent.AgentEventItemDelta, ConversationID: "conversation", SessionID: "root", TurnID: "turn", ItemIndex: 1,
				Delta: &agent.AgentItemDelta{Arguments: `-final"}`},
			})
			tt.Advance(200 * time.Millisecond)
			want += "-final"
			if _, ok := tt.AccessNamed(title + " " + want); !ok || !slices.Contains(tt.Texts(), want) {
				t.Fatalf("完整参数未同步到摘要、命令与 JSON：%q", tt.Texts())
			}
			if err := tt.Click(d.t("copy.json")); err != nil || tt.Clipboard() != `{"command":"`+want+`"}` {
				t.Fatalf("复制完整参数：%v，得到 %q", err, tt.Clipboard())
			}
		})
	}
}

// TestReasoningDisclosure 验证思考项只在有可读正文时允许展开。
func TestReasoningDisclosure(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		key       string
		reasoning defs.Reasoning
		streaming bool
	}{
		{"reasoning.thinking", defs.Reasoning{}, true},
		{"reasoning.completed", defs.Reasoning{Encrypted: "ciphertext", Status: defs.ReasoningCompleted}, false},
		{"reasoning.interrupted", defs.Reasoning{Status: defs.ReasoningInterrupted, Summary: []string{" "}}, false},
	} {
		t.Run(tc.key, func(t *testing.T) {
			d := testDesktop()
			tab := d.getSelectedSessionTab()
			view := ui.NewSignal(viewItem{Item: &defs.Item{ID: "r", Kind: defs.ItemReasoning, Reasoning: &tc.reasoning}, Streaming: tc.streaming})
			tt := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill)).Children(func() { d.reasoningLine(tab, view.Get, "r") })
			}, 390, 240)
			defer tt.Close()
			// 1. 空正文保留标题，但不提供可展开按钮。
			label := d.t(tc.key)
			if node, ok := tt.AccessNamed(label); !ok || node.Role == ui.RoleButton || node.Focusable || tt.Click(label) != nil || tab.itemExpanded["r"] {
				t.Fatal(label, tt.Texts())
			}
			if !tc.streaming {
				return
			}
			// 2. 流式正文到达后允许展开，后续增量保留展开状态。
			for i, body := range []string{"reading notes", "reading notes again"} {
				view.Set(viewItem{Item: &defs.Item{ID: "r", Kind: defs.ItemReasoning, Reasoning: &defs.Reasoning{Content: []string{body}}}, Streaming: true})
				tt.Frame()
				if i == 0 {
					if err := tt.Click(label); err != nil {
						t.Fatal(err, tt.Texts())
					}
				}
				tt.Advance(time.Second)
				if !tt.HasText(body) || !tab.itemExpanded["r"] {
					t.Fatal(tt.Texts())
				}
			}
		})
	}
}

// TestEmptyReasoningGroup 验证全空思考组仍能展开查看各条进度。
func TestEmptyReasoningGroup(t *testing.T) {
	ui.TakeTurn(t)
	for _, n := range []int{1, 2} {
		d := testDesktop()
		tab := d.getSelectedSessionTab()
		var items []viewItem
		for i := range n {
			items = append(items, viewItem{Item: &defs.Item{ID: defs.ItemID(fmt.Sprint(i)), TurnID: "turn", Kind: defs.ItemReasoning, Reasoning: &defs.Reasoning{Encrypted: "ciphertext"}}})
		}
		rows, results := buildMessageRows(items, nil, processAggregation{Reasoning: true})
		row := rows[0]
		row.members = items
		title := d.getProcessSummary(tab, row, items, results).Title
		tt := ui.NewTester(func() {
			d.applyAppearance()
			ui.Column().Style(s.Width(s.Fill)).Children(func() {
				d.processGroupView(tab, replyRow{}, func() messageRow { return row }, func() []viewItem { return items }, func() map[string]*defs.ToolResult { return results }, func() float32 { return 390 })
			})
		}, 390, 240)
		defer tt.Close()
		if err := tt.Click(title); err != nil {
			t.Fatal(err, tt.Texts())
		}
		tt.Advance(time.Second)
		if !tt.HasText(d.t("reasoning.completed")) {
			t.Fatal(tt.Texts())
		}
	}
}
