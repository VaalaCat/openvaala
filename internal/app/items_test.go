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

// TestTouchHistoryBubblePadding 检查触控历史气泡的附件和引用上下各留 12pt，不为空白正文占位。
func TestTouchHistoryBubblePadding(t *testing.T) {
	ui.TakeTurn(t)
	file := &defs.Content{Kind: defs.ContentFile, File: &defs.FileRef{Name: "report.md"}}
	photo := &defs.Content{Kind: defs.ContentImage, Image: &defs.ImageContent{Alt: "photo.png", DataURL: "data:image/png;base64,fixture"}}
	quote := &defs.Content{Kind: defs.ContentReference, Reference: &defs.ReferenceContent{Source: defs.ReferenceSource{Kind: "reply"}, Excerpt: "Quoted text"}}
	for _, tc := range []struct {
		name, label, text string
		parts             []*defs.Content
		height            float32
	}{
		{"file only", "report.md", "", []*defs.Content{file}, 40},
		{"image only", "photo.png", "", []*defs.Content{photo}, 64},
		{"image and file", "photo.png", "", []*defs.Content{photo, file}, 64},
		{"image with spaces", "photo.png", "   ", []*defs.Content{photo}, 64},
		{"quote only", "Quoted text", "", []*defs.Content{quote}, 40},
		{"quote with newline", "Quoted text", " \n ", []*defs.Content{quote}, 40},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(true)
			d.preferences.Style, d.preferences.Palette = "floating", "crimson"
			d.images[imageResourceKey{url: photo.Image.DataURL}] = &imageResource{Source: ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 64, 64)))}
			tab := d.getSelectedSessionTab()
			parts := slices.Clone(tc.parts)
			if tc.text != "" {
				parts = append(parts, &defs.Content{Kind: defs.ContentText, Text: &defs.TextContent{Text: tc.text}})
			}
			tab.items = []viewItem{{Ordinal: 1, Item: &defs.Item{ID: "message", Kind: defs.ItemMessage, Message: &defs.Message{From: &defs.Address{Kind: defs.IdentityUser}, Content: parts}}}}
			var theme kit.Theme
			tester := ui.NewTester(func() {
				d.applyAppearance()
				theme = kit.GetTheme()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(theme.Colors.Canvas)).Children(func() { d.itemsView(tab, nil) })
			}, 390, 300)
			defer tester.Close()
			card, ok := tester.Find(tc.label)
			if !ok || card.H != tc.height {
				t.Fatalf("材料卡片高度：%v，期望 %v；%v", card, tc.height, tester.Texts())
			}
			frame := tester.Image()
			fill := theme.Colors.UserBubble
			bubble := color.RGBA{R: fill.R, G: fill.G, B: fill.B, A: fill.A}
			x := int(card.Center().X)
			above, below := 0, 0
			for y := int(card.Y) - 1; y >= 0 && frame.RGBAAt(x, y) == bubble; y-- {
				above++
			}
			for y := int(card.Y + card.H); y < frame.Bounds().Max.Y && frame.RGBAAt(x, y) == bubble; y++ {
				below++
			}
			if above != 12 || below != 12 {
				t.Errorf("气泡上下留白 = %d/%d，期望 12/12pt", above, below)
			}
			if _, found := tester.AccessNamed(d.t("message") + "message"); found {
				t.Error("无正文的气泡不应包含正文节点")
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
			if gap(buttons[0], buttons[1]) != 8 || gap(buttons[1], buttons[2]) != 8 || gap(buttons[3], buttons[4]) != 8 || buttons[4].X+buttons[4].W != 907 {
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
				if err := tester.Click("1 条消息"); err != nil {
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

// TestReplyFooter 检查轮末操作的显示条件、复制内容和调试入口。
func TestReplyFooter(t *testing.T) {
	ui.TakeTurn(t)
	if err := registerFonts(); err != nil {
		t.Fatal(err)
	}
	text := func(value string) *defs.Content {
		return &defs.Content{Kind: defs.ContentText, Text: &defs.TextContent{Text: value}}
	}
	picture := &defs.Content{Kind: defs.ContentImage, Image: &defs.ImageContent{Alt: "chart.png"}}
	for _, tc := range []struct {
		name, theme            string
		width                  float32
		touch, user, streaming bool
		content                []*defs.Content
		want                   string
	}{
		{"image only", "light", 390, true, false, false, []*defs.Content{picture}, ""},
		{"empty text", "light", 390, true, false, false, []*defs.Content{text(""), text("")}, ""},
		{"user", "light", 390, true, true, false, []*defs.Content{text("Visible user message.")}, ""},
		{"streaming", "light", 390, true, false, true, []*defs.Content{text("Visible streaming answer.")}, ""},
		{"phone-light", "light", 390, true, false, false, []*defs.Content{text(""), text("First paragraph."), picture, text("\n\nSecond paragraph.")}, "First paragraph.\n\nSecond paragraph."},
		{"phone-dark", "dark", 390, true, false, false, []*defs.Content{text("First paragraph.\n\nSecond paragraph.")}, "First paragraph.\n\nSecond paragraph."},
		{"phone-large", "light", 360, true, false, false, []*defs.Content{text("First paragraph.\n\nSecond paragraph.")}, "First paragraph.\n\nSecond paragraph."},
		{"desktop", "light", 1280, false, false, false, []*defs.Content{text("Finished desktop answer.")}, "Finished desktop answer."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = &tc.touch
			d.preferences.Language, d.preferences.Theme = "en", tc.theme
			d.preferences.Workspace.Right.Open = false
			if tc.name == "phone-large" {
				d.preferences.BodyFontSize = 20
			}
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			tab.items = []viewItem{{Ordinal: 1, Streaming: tc.streaming, Item: &defs.Item{ID: "reply", TurnID: "turn", ModelCallID: "call", Kind: defs.ItemMessage,
				Message: &defs.Message{From: &defs.Address{Kind: defs.IdentityAgent}, Content: tc.content},
			}}}
			if tc.user {
				tab.items[0].Item.Message.From.Kind = defs.IdentityUser
				tab.items[0].Item.ModelCallID = ""
			}
			tab.turns["turn"] = defs.Turn{ID: "turn", Status: defs.TurnStatusCompleted, FinalModelCallID: "call", ItemsRange: defs.TurnItemRange{FirstOrdinal: 1, LastOrdinal: 1}}
			tester := ui.NewTester(d.view, tc.width, 660)
			defer tester.Close()
			tester.SetScale(2)
			tester.Advance(time.Second)
			copyLabel := d.t("copy.message")
			if !tc.touch {
				copyLabel = d.t("copy.result")
			}
			button, shown := tester.Find(copyLabel)
			inspect, inspectShown := tester.Find(d.t("inspect"))
			if shown != (tc.want != "") || inspectShown != shown {
				t.Fatalf("footer copy=%v, inspect=%v: %q", shown, inspectShown, tester.Texts())
			}
			if shown {
				copyPoint, inspectPoint := button.Center(), inspect.Center()
				if tc.touch {
					if button.W != inspect.W || button.H != inspect.H || button.Y != inspect.Y || button.X+button.W != inspect.X {
						t.Fatalf("footer touch targets must meet without overlapping: copy=%+v inspect=%+v", button, inspect)
					}
					body, ok := tester.Find("First paragraph.")
					spec := d.getAppearance(false).IconButtonStyle(kit.IconButtonInline)
					if !ok || math.Abs(float64(button.X+(spec.Target-spec.Glyph)/2-body.X)) > .5 || button.H != spec.Target {
						t.Fatalf("copy glyph does not align with answer: copy=%+v body=%+v", button, body)
					}
					img := tester.Image()
					inkEdge := func(rect ui.Rect, right bool) int {
						bg := img.RGBAAt(int(2*(rect.X+rect.W/2)), int(2*(rect.Y+2)))
						for dx := 0; dx < int(2*rect.W); dx++ {
							x := int(2*rect.X) + dx
							if right {
								x = int(2*(rect.X+rect.W)) - 1 - dx
							}
							for y := int(2 * (rect.Y + 4)); y < int(2*(rect.Y+rect.H-4)); y++ {
								if img.RGBAAt(x, y) != bg {
									return x
								}
							}
						}
						t.Fatal("footer icon has no ink", rect)
						return 0
					}
					if gap := float64(inkEdge(inspect, false)-inkEdge(button, true)-1) / 2; gap < 18 || gap > 22 {
						t.Fatalf("visible footer icon gap %.1fpt, want about 20pt", gap)
					}
					copyPoint.X, inspectPoint.X = inspect.X-1, inspect.X+1
					saveD6TrajectoryShot(t, tester, "reply-footer-tight-"+tc.name)
				}
				click := func(point ui.Point) {
					if tc.touch {
						tester.FingerDown(point)
						tester.FingerUp(point)
					} else {
						tester.ClickAt(point)
					}
				}
				click(copyPoint)
				if got := tester.Clipboard(); got != tc.want || tab.inspectedItem != "" {
					t.Fatalf("clipboard=%q, want %q; inspected=%q", got, tc.want, tab.inspectedItem)
				}
				click(inspectPoint)
				tester.Advance(time.Second)
				if tab.inspectedItem != "reply" || d.shownRightPanel != panelDebug || !tester.HasText(d.t("trajectory.in.trajectory")) {
					t.Fatal("debug panel did not open for the reply", tab.inspectedItem, d.shownRightPanel, tester.Texts())
				}
				if tc.name == "phone-light" {
					saveD6TrajectoryShot(t, tester, "reply-footer-tight-debug")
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
			rows, results := buildMessageRows(items, nil, aggregation, false)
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
		{"empty next reply", defs.Item{Kind: defs.ItemMessage, ModelCallID: "last", Message: &defs.Message{}}, false},
		{"next reply with text", defs.Item{Kind: defs.ItemMessage, ModelCallID: "last", Message: &defs.Message{Content: []*defs.Content{{Text: &defs.TextContent{Text: "Next reply"}}}}}, true},
		{"child notice", defs.Item{Kind: defs.ItemMessage, Message: &defs.Message{AgentSender: &defs.AgentSender{Relation: defs.AgentRelationChild}}}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			aggregation := defaultPreferences().ProcessAggregation
			aggregation.ProgressReplies = true
			items := []viewItem{{Streaming: true, Item: &defs.Item{ID: "reply", TurnID: "turn", Kind: defs.ItemMessage, ModelCallID: "first", Message: &defs.Message{Content: []*defs.Content{{Text: &defs.TextContent{Text: "Progress reply"}}}}}}}
			before, _ := buildMessageRows(items, nil, aggregation, false)
			if len(before) != 1 || len(before[0].ProcessGroupIndexes) != 0 {
				t.Fatal("newest reply was grouped before any later model activity")
			}
			tt.next.ID, tt.next.TurnID = "next", "turn"
			items = append(items, viewItem{Item: &tt.next, Streaming: true})
			after, _ := buildMessageRows(items, nil, aggregation, false)
			if len(after) == 0 || (len(after[0].ProcessGroupIndexes) > 0) != tt.groups || before[0].Key != after[0].Key {
				t.Fatalf("reply row changed unexpectedly: before=%+v after=%+v", before, after)
			}
			if tt.next.ModelCallID != "" {
				if tt.groups && (len(after) != 2 || len(after[1].ProcessGroupIndexes) != 0) {
					t.Fatalf("latest reply was swallowed: %+v", after)
				}
				if !tt.groups && len(after) != 1 {
					t.Fatalf("empty reply added a visual row: %+v", after)
				}
			}
		})
	}
}

// TestTrailingEncryptedReasoningRows 检查尾随的不透明思考不会挤入最终正文或计数。
func TestTrailingEncryptedReasoningRows(t *testing.T) {
	for _, tc := range []struct {
		name, turn, call, encrypted string
		status                      defs.ReasoningStatus
		summary, content            []string
		before, user, streaming     bool
		hide                        bool
	}{
		{name: "leading encrypted", turn: "turn", call: "call", encrypted: "opaque", status: defs.ReasoningCompleted, before: true},
		{name: "leading clear", turn: "turn", call: "call", status: defs.ReasoningCompleted, before: true},
		{name: "trailing completed", turn: "turn", call: "call", encrypted: "opaque", status: defs.ReasoningCompleted, hide: true},
		{name: "trailing interrupted whitespace", turn: "turn", call: "call", encrypted: "opaque", status: defs.ReasoningInterrupted, summary: []string{"\n", " "}, content: []string{"\t"}, hide: true},
		{name: "trailing without encrypted", turn: "turn", call: "call", status: defs.ReasoningCompleted},
		{name: "blank encrypted", turn: "turn", call: "call", encrypted: " \n", status: defs.ReasoningCompleted},
		{name: "visible summary", turn: "turn", call: "call", encrypted: "opaque", status: defs.ReasoningCompleted, summary: []string{"Text"}},
		{name: "visible content", turn: "turn", call: "call", encrypted: "opaque", status: defs.ReasoningCompleted, content: []string{"Text"}},
		{name: "different call", turn: "turn", call: "other", encrypted: "opaque", status: defs.ReasoningCompleted},
		{name: "empty call", turn: "turn", encrypted: "opaque", status: defs.ReasoningCompleted},
		{name: "different turn", turn: "next", call: "call", encrypted: "opaque", status: defs.ReasoningCompleted},
		{name: "empty turn", call: "call", encrypted: "opaque", status: defs.ReasoningCompleted},
		{name: "after user only", turn: "turn", call: "call", encrypted: "opaque", status: defs.ReasoningCompleted, user: true},
		{name: "unfinished", turn: "turn", call: "call", encrypted: "opaque"},
		{name: "streaming to completed", turn: "turn", call: "call", encrypted: "opaque", status: defs.ReasoningCompleted, streaming: true, hide: true},
	} {
		for _, progress := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/progress=%t", tc.name, progress), func(t *testing.T) {
				d := testDesktop()
				aggregation := processAggregation{Reasoning: true, ProgressReplies: progress}
				answer := &defs.Item{ID: "answer", Kind: defs.ItemMessage, TurnID: "turn", ModelCallID: "call", Message: &defs.Message{
					Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: "Final answer"}}},
				}}
				if tc.user {
					answer.Message.From = &defs.Address{Kind: defs.IdentityUser}
				}
				reason := &defs.Item{ID: "reason", Kind: defs.ItemReasoning, TurnID: defs.TurnID(tc.turn), ModelCallID: defs.ModelCallID(tc.call), Reasoning: &defs.Reasoning{
					Status: tc.status, Encrypted: tc.encrypted, Summary: tc.summary, Content: tc.content,
				}}
				items := []viewItem{{Item: answer}, {Item: reason}}
				reasonIndex := 1
				if tc.before {
					items[0], items[1] = items[1], items[0]
					reasonIndex = 0
				}
				items[0].Ordinal, items[1].Ordinal = 41, 42
				check := func(hide bool) {
					t.Helper()
					rows, results := buildMessageRows(items, nil, aggregation, false)
					if hide {
						if len(rows) != 1 || rows[0].Key != "answer" || len(rows[0].ProcessGroupIndexes) != 0 || rows[0].Index != 0 {
							t.Fatalf("最终回答不应归组且不应残留思考：%+v", rows)
						}
					} else {
						idx := getMessageRowIndex(rows, items, reasonIndex)
						if idx < 0 {
							t.Fatalf("应保留该思考：%+v", rows)
						}
						if tc.turn != "" {
							summary := d.getProcessSummary(d.getSelectedSessionTab(), rows[idx], items, results)
							if !slices.Contains(summary.Counts, kit.ActivityCount{Icon: kit.IconBrain, Count: 1}) {
								t.Fatalf("应计入一条思考：%+v", summary.Counts)
							}
						}
					}
					if len(items) != 2 || items[reasonIndex].Item != reason || items[reasonIndex].Ordinal != storage.Ordinal(41+reasonIndex) {
						t.Fatal("展示过滤改动了原序列")
					}
				}
				if tc.streaming {
					items[reasonIndex].Streaming = true
					check(false)
					items[reasonIndex].Streaming = false
				}
				check(tc.hide)
			})
		}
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
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.itemView(d.getSelectedSessionTab(), replyRow{}, view, nil, nil, 640, false) })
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
			lastError, nextActivity := find("model_call_error_3"), find("1 条消息")
			if got := nextActivity.Center().Y - lastError.Center().Y; math.Abs(float64(got-48)) > 1 {
				t.Errorf("failure to next activity = %.1fpt, want 48pt", got)
			}
			firstError, question, secondError := find("model_call_error"), find("继续"), find("model_call_error_2")
			if before, after := question.Center().Y-firstError.Center().Y, secondError.Center().Y-question.Center().Y; math.Abs(float64(before-after-16)) > 1 {
				t.Errorf("cross-turn question spacing = %.1fpt in, %.1fpt out; want 16pt more before question", before, after)
			}
			waiting := find("Waiting")
			if got := waiting.Center().Y - nextActivity.Center().Y; math.Abs(float64(got-36)) > 1 {
				t.Errorf("activity to waiting = %.1fpt, want 36pt", got)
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

// TestProcessSummary 检查两种语言的计数、动作和失败提示在收窄消息列后仍可用。
func TestProcessSummary(t *testing.T) {
	ui.TakeTurn(t)
	if err := registerFonts(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		lang, counts, action, failure string
		touch                         bool
		bodySize                      int
	}{
		{"en", "2 tool calls, 1 reasoning step, 1 message", "Read .../root/src/main.go", "A tool call in this group failed", false, 0},
		{"zh-CN", "执行 2 次工具，思考 1 次，1 条消息", "读取 .../root/src/main.go", "此组中有工具调用失败", true, 20},
	} {
		t.Run(tc.lang, func(t *testing.T) {
			d := testDesktop()
			d.preferences.Language = tc.lang
			d.preferences.BodyFontSize = tc.bodySize
			d.mobilePlatform = &tc.touch
			openIdleConversation(d, "t")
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
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(kit.GetTheme().Colors.Canvas)).Children(func() { d.itemsView(d.getSelectedSessionTab(), nil) })
			}, 720, 520)
			defer tt.Close()
			tt.SetPreferences(ui.Preferences{ReduceMotion: true})
			tt.Frame()
			label := tc.counts + " " + tc.action
			if err := tt.Click(label); err != nil {
				t.Fatal(err)
			}
			tt.Advance(time.Second)
			for _, windowWidth := range []float32{720, 390, 240, 720} {
				tt.Resize(windowWidth, 520)
				tt.Frame()
				button, ok := tt.AccessByRole(ui.RoleButton, label)
				if !ok || !button.Expanded || !tt.HasText(tc.failure) {
					t.Fatalf("width %g: lost expanded group or failure: %v", windowWidth, tt.Texts())
				}
				if compact := button.Bounds.W < 560; compact != tt.HasText("×2") || !compact != tt.HasExactText(tc.counts) {
					t.Errorf("width %g: wrong count mode for row %v: %v", windowWidth, button.Bounds, tt.Texts())
				}
			}
			action, path, _ := strings.Cut(tc.action, " ")
			assertToolText(t, d, tt, label, action, path)
		})
	}
}

// TestProcessCountsFollowGroup 验证同轮两个过程组各自在交棒时换成历史文字。
func TestProcessCountsFollowGroup(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name           string
		width          float32
		touch, reduced bool
	}{
		{"phone", 390, true, false}, {"desktop", 850, false, false}, {"reduced motion", 390, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = &tc.touch
			d.preferences.Language, d.preferences.Theme = "en", "light"
			openIdleConversation(d, "turn")
			tab := d.getSelectedSessionTab()
			tab.turns["turn"] = defs.Turn{ID: "turn", Status: defs.TurnStatusRunning}
			add := func(item defs.Item, streaming bool) {
				ordinal := len(tab.items) + 1
				item.TurnID, item.ID = "turn", defs.ItemID(fmt.Sprint(ordinal))
				tab.items = append(tab.items, viewItem{Item: &item, Ordinal: storage.Ordinal(ordinal), Streaming: streaming})
			}
			for _, name := range []string{"first", "second"} {
				add(defs.Item{Kind: defs.ItemToolCall, ToolCall: &defs.ToolCall{CallID: name, Name: "bash", Arguments: fmt.Sprintf(`{"command":"echo %s"}`, name)}}, false)
				add(defs.Item{Kind: defs.ItemToolResult, ToolResult: &defs.ToolResult{CallID: name}}, false)
			}
			const groupA = "2 tool calls"
			tt := ui.NewTester(d.view, tc.width, 844)
			defer tt.Close()
			tt.SetPreferences(ui.Preferences{ReduceMotion: tc.reduced})
			tt.Advance(time.Second)
			button, ok := tt.AccessByRole(ui.RoleButton, groupA)
			if !ok || tt.HasText("×2") != tc.touch {
				t.Fatalf("active group not in expected format: %v", tt.Texts())
			}
			if tc.touch {
				tt.FingerDown(button.Bounds.Center())
				tt.FingerUp(button.Bounds.Center())
			} else if err := tt.Click(groupA); err != nil {
				t.Fatal(err)
			}
			tt.Advance(time.Second)
			countInk := func() []byte {
				b, ok := tt.AccessByRole(ui.RoleButton, groupA)
				if !ok || !b.Expanded {
					t.Fatalf("group was replaced: %+v", b)
				}
				im := tt.Image()
				x, y := int(b.Bounds.X)+24, int(b.Bounds.Y)
				pixels := make([]byte, 0, 140*int(b.Bounds.H)*4)
				for iy := y; iy < y+int(b.Bounds.H); iy++ {
					off := im.PixOffset(x, iy)
					pixels = append(pixels, im.Pix[off:off+140*4]...)
				}
				return pixels
			}
			before := countInk()
			add(defs.Item{Kind: defs.ItemMessage, ModelCallID: "reply", Message: &defs.Message{}}, true)
			tab.itemsChanged.Notify()
			tt.Advance(time.Second)
			if !bytes.Equal(before, countInk()) {
				t.Fatal("empty streaming reply closed the group")
			}
			message := &defs.Message{Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: "First visible reply"}}}}
			reply := *tab.items[len(tab.items)-1].Item
			reply.Message = message
			tab.items[len(tab.items)-1].Item = &reply
			tab.itemsChanged.Notify()
			tt.Frame()
			tt.Advance(40 * time.Millisecond)
			mid := countInk()
			tt.Advance(220 * time.Millisecond)
			after := countInk()
			if moved := !bytes.Equal(mid, after); moved != (tc.touch && !tc.reduced) || !tt.HasExactText(groupA) || tt.HasText("×2") {
				t.Fatalf("mid-frame motion=%v, counts=%v", moved, tt.Texts())
			}
			add(defs.Item{Kind: defs.ItemReasoning, Reasoning: &defs.Reasoning{Status: defs.ReasoningCompleted, Summary: []string{"Second group"}}}, false)
			tab.itemsChanged.Notify()
			tt.Advance(time.Second)
			if !bytes.Equal(after, countInk()) || tt.HasText("×1") != tc.touch || !tt.HasText("1 reasoning step") {
				t.Fatalf("second group changed first group's count face: %v", tt.Texts())
			}
			tab.turns["turn"] = defs.Turn{ID: "turn", Status: defs.TurnStatusInterrupted}
			tab.activeTurnChanged.Notify()
			tt.Advance(time.Second)
			if tt.HasText("×1") || !tt.HasExactText("1 reasoning step") {
				t.Fatalf("interrupted turn retained an ongoing group: %v", tt.Texts())
			}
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
			// 1. 用真实滚动读到已加载的第一组。
			defer tester.Close()
			tester.Scroll(ui.Point{X: 320, Y: 300}, 0, -99999)
			tester.Advance(time.Second)
			if !tester.HasText("思考 2 次") {
				t.Fatal(tester.Texts())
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
			beforeRows, _ := buildMessageRows(d.getSelectedSessionTab().items, d.getSelectedSessionTab().historyPageSeams, d.preferences.ProcessAggregation, false)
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
			afterRows, _ := buildMessageRows(d.getSelectedSessionTab().items, d.getSelectedSessionTab().historyPageSeams, d.preferences.ProcessAggregation, false)
			after, visible := tester.Find("思考 2 次")
			if !visible || math.Abs(float64(before.Y-after.Y)) > 1 || afterRows[len(older)].Key != beforeRows[0].Key || tester.HasText("first loaded reasoning") == tt.collapse {
				t.Fatalf("group changed at the anchor: before=%+v after=%+v rows=%+v texts=%q", before, after, afterRows[:len(older)+1], tester.Texts())
			}
		})
	}
}

// TestProcessHistoryCountsStable 检查补页时，同一历史组的计数不退场再入场。
func TestProcessHistoryCountsStable(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name  string
		width float32
		touch bool
	}{{"390pt touch", 390, true}, {"760pt desktop", 760, false}} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.preferences.Language = "en"
			d.mobilePlatform = &tc.touch
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			target := tab.getReadingTarget()
			// 1. 准备真实分页结果：每组工具次数不同，且有更晚的消息留在视口外。
			page := func(start, end int) runtimeclient.ListItemsResult {
				var page runtimeclient.ListItemsResult
				for k := start; k <= end; k++ {
					turn := defs.TurnID(fmt.Sprint(k))
					tab.turns[turn] = defs.Turn{ID: turn, Status: defs.TurnStatusCompleted}
					ordinal := storage.Ordinal(k * 100)
					add := func(item defs.Item) {
						ordinal++
						item.TurnID, item.ID = turn, defs.ItemID(fmt.Sprint(ordinal))
						page.Items = append(page.Items, runtimeprotocol.LoggedItem{Ordinal: ordinal, Item: &item})
					}
					message := func(text string, from defs.IdentityKind) *defs.Message {
						return &defs.Message{From: &defs.Address{Kind: from}, Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: text}}}}
					}
					add(defs.Item{Kind: defs.ItemMessage, Message: message("Review the file", defs.IdentityUser)})
					for i := range k {
						callID := fmt.Sprintf("%d-%d", k, i)
						add(defs.Item{Kind: defs.ItemToolCall, ToolCall: &defs.ToolCall{Name: "read_file", CallID: callID}})
						add(defs.Item{Kind: defs.ItemToolResult, ToolResult: &defs.ToolResult{CallID: callID}})
					}
					add(defs.Item{Kind: defs.ItemReasoning, Reasoning: &defs.Reasoning{Summary: []string{"Check output"}}})
					add(defs.Item{Kind: defs.ItemMessage, Message: message("Done", defs.IdentityAgent)})
					add(defs.Item{Kind: defs.ItemMessage, ModelCallID: defs.ModelCallID(turn), Message: message("Review complete", defs.IdentityAgent)})
				}
				return page
			}
			latest := page(3, 10)
			latest.NextCursor = 301
			d.handleHistoryPage(tab, target, latest, nil)
			tt := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(kit.GetTheme().Colors.Canvas)).Children(func() { d.itemsView(tab, nil) })
			}, tc.width, 1050)
			defer tt.Close()
			tt.Advance(time.Second)
			tab.messageList.ScrollTo(0, s.Start)
			tt.Advance(time.Second)

			// 2. 只取组头内计数区域，不把首图标或整行位移算作计数翻滚。
			labels := []string{"3 tool calls, 1 reasoning step, 1 message", "4 tool calls, 1 reasoning step, 1 message", "5 tool calls, 1 reasoning step, 1 message"}
			counts := func(label string) []byte {
				t.Helper()
				button, ok := tt.AccessByRole(ui.RoleButton, label)
				if !ok || button.Bounds.Empty() {
					t.Fatalf("missing visible group %q", label)
				}
				frame, box := tt.Image(), button.Bounds
				x, y := int(box.X)+24, int(box.Y+.5)
				crop := image.Rect(x, y, x+216, y+int(box.H+.5))
				if !crop.In(frame.Bounds()) {
					t.Fatalf("group %q outside viewport: %v", label, box)
				}
				var pixels []byte
				for y := crop.Min.Y; y < crop.Max.Y; y++ {
					offset := frame.PixOffset(crop.Min.X, y)
					pixels = append(pixels, frame.Pix[offset:offset+crop.Dx()*4]...)
				}
				return pixels
			}
			before := make([][]byte, len(labels))
			for i, label := range labels {
				before[i] = counts(label)
			}
			d.handleHistoryPage(tab, target, page(1, 2), nil)
			tt.Frame()
			for _, delay := range []time.Duration{48 * time.Millisecond, 96 * time.Millisecond, 96 * time.Millisecond} {
				tt.Advance(delay)
				for i, label := range labels {
					if !bytes.Equal(before[i], counts(label)) {
						t.Errorf("loading older history rolled the unchanged count: %q", label)
					}
				}
			}

			// 3. 真正移除组时，不能拿旧行内容兜底。
			tab.items = slices.DeleteFunc(tab.items, func(v viewItem) bool { return v.Item.TurnID == "3" })
			tab.itemsChanged.Notify()
			tt.Frame()
			if _, ok := tt.AccessByRole(ui.RoleButton, labels[0]); ok {
				t.Fatalf("removed history group is still present: %q", labels[0])
			}
		})
	}
}

// TestRealtimeItemFade 检查实时追加只在首次出现时淡入，历史与减少动态效果模式不播放。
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
			if animated, want := !bytes.Equal(before, after), tt.live && !tt.osReduceMotion; animated != want {
				t.Fatalf("animation = %v, want %v (live=%v, reduced motion=%v)", animated, want, tt.live, tt.osReduceMotion)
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
			if tt.resend {
				// 连接状态测试使用可重发的完整轮次。
				input := fingerMessage(1)
				input.Item.TurnID = "turn"
				input.Item.Message.From = &defs.Address{Kind: defs.IdentityUser}
				tt.items = append([]viewItem{{Item: input.Item}}, tt.items...)
				tt.rows++
			}
			for index := range tt.items {
				tt.items[index].Ordinal = storage.Ordinal(index + 1)
			}
			d.getSelectedSessionTab().items = tt.items
			if rows, _ := buildMessageRows(d.getSelectedSessionTab().items, nil, d.preferences.ProcessAggregation, false); len(rows) != tt.rows {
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
			if tt.resend {
				for _, state := range []runtimeclient.ConnectionState{runtimeclient.ConnectionReconnecting, runtimeclient.ConnectionConnected} {
					d.connectionState = state
					d.connectionChanged.Notify()
					tester.Frame()
					button, found := tester.AccessByRole(ui.RoleButton, d.t("resend"))
					if !found || button.Disabled != (state != runtimeclient.ConnectionConnected) {
						t.Fatalf("模型错误重试未随连接更新：%+v，state=%v", button, state)
					}
				}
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

// TestConversationProcessDensity 检查工具、来信、独立活动和中断共用过程行节奏。
func TestConversationProcessDensity(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name          string
		touch         bool
		density       int
		width, height float32
	}{
		{"desktop dense", false, -1, 900, 28}, {"desktop", false, 0, 900, 32}, {"desktop roomy", false, 1, 900, 36},
		{"phone dense", true, -1, 390, 30}, {"phone", true, 0, 390, 36}, {"phone roomy", true, 1, 390, 42},
	} {
		for _, grouped := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/grouped=%v", tc.name, grouped), func(t *testing.T) {
				d := testDesktop()
				d.mobilePlatform = &tc.touch
				d.preferences.Language, d.preferences.Theme = "en", "light"
				d.preferences.RowDensity = tc.density
				d.preferences.ProcessAggregation.Tools = grouped
				d.preferences.ProcessAggregation.SubagentMessages = grouped
				openIdleConversation(d, "turn")
				tab := d.getSelectedSessionTab()
				tab.turns["turn"] = defs.Turn{ID: "turn", Status: defs.TurnStatusRunning}
				add := func(item defs.Item) {
					ordinal := len(tab.items) + 1
					item.ID, item.TurnID = defs.ItemID(fmt.Sprint(ordinal)), "turn"
					tab.items = append(tab.items, viewItem{Ordinal: storage.Ordinal(ordinal), Item: &item})
				}
				tool := func(command string) {
					add(defs.Item{Kind: defs.ItemToolCall, ToolCall: &defs.ToolCall{CallID: command, Name: "bash", Arguments: fmt.Sprintf(`{"command":%q}`, command)}})
					add(defs.Item{Kind: defs.ItemToolResult, ToolResult: &defs.ToolResult{CallID: command}})
				}
				mail := func(sender, text string, completed bool) {
					m := &defs.Message{From: &defs.Address{Kind: defs.IdentityAgent, ID: sender}}
					if text != "" {
						m.Content = []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: text}}}
					}
					if completed {
						m.SubagentNotification = &defs.SubagentNotification{Status: defs.TurnStatusCompleted}
					}
					add(defs.Item{Kind: defs.ItemMessage, Message: m})
				}
				tool("echo begin")
				mail("worker-a", "Progress preview", false)
				mail("worker-b", "", true)
				tool("echo end")
				add(defs.Item{Kind: defs.ItemToolResult, ToolResult: &defs.ToolResult{CallID: "earlier"}})
				add(defs.Item{Kind: defs.ItemContextSummary, ContextSummary: &defs.ContextSummary{Text: "Compacted body"}})
				tt := ui.NewTester(d.view, tc.width, 844)
				defer tt.Close()
				tt.Advance(time.Second)
				if grouped {
					if err := tt.Click("2 tool calls, 2 messages"); err != nil {
						t.Fatal(err)
					}
					tt.Advance(time.Second)
				}
				find := func(label string) ui.Rect {
					t.Helper()
					b, ok := tt.Find(label)
					if !ok || b.H == 0 {
						t.Fatalf("missing %q: %v", label, tt.Texts())
					}
					return b
				}
				first, last := find("Run echo begin"), find("Run echo end")
				preview := find("Progress preview")
				var actions []ui.Rect
				for _, action := range tt.AccessAll() {
					if action.Name == "Inspect" && first.Y <= action.Bounds.Center().Y && action.Bounds.Center().Y < last.Y+last.H {
						actions = append(actions, action.Bounds)
					}
				}
				if len(actions) != 4 {
					t.Fatalf("mixed Inspect targets: %v", actions)
				}
				mailA := actions[1].Center().Y - tc.height/2
				mailB := actions[2].Center().Y - tc.height/2
				t.Logf("begin=%v mail=%v preview=%v notification=%v end=%v", first, actions[1], preview, actions[2], last)
				if mailA != first.Y+first.H || preview.Y != mailA+tc.height || mailB != preview.Y+preview.H+4 || last.Y != mailB+tc.height {
					t.Errorf("expected gaps 0/0/4/0, got %g/%g/%g/%g", mailA-first.Y-first.H, preview.Y-mailA-tc.height, mailB-preview.Y-preview.H, last.Y-mailB-tc.height)
				}
				for i, box := range actions {
					if tc.touch && (box.W != 44 || box.H != tc.height) {
						t.Errorf("Inspect target %d = %v, want 44×%g", i, box, tc.height)
					}
					if i > 0 && actions[i-1].Y+actions[i-1].H > box.Y {
						t.Errorf("Inspect hitboxes overlap: %v", actions)
					}
				}
				if !grouped {
					result, summary := find(d.t("tool.result.earlier")), find(d.t("context.compressed"))
					if result.Y != last.Y+last.H || summary.Y != result.Y+result.H || result.H != tc.height || summary.H != tc.height {
						t.Errorf("standalone notices not compact: %v %v %v", last, result, summary)
					}
					tab.turns["turn"] = defs.Turn{ID: "turn", Status: defs.TurnStatusInterrupted}
					tab.activeTurnChanged.Notify()
					tt.Advance(time.Second)
					summary = find(d.t("context.compressed"))
					cut := find(d.t("turn.interrupted"))
					if cut.Y != summary.Y+summary.H || cut.H != tc.height {
						t.Errorf("synthesized interruption not compact: %v %v", summary, cut)
					}
				}
				// 相邻来信的 Inspect 均可从各自点击区边缘进入，不会命中前后条目。
				for _, hit := range []struct {
					sender, id string
				}{{"worker-a", "3"}, {"worker-b", "4"}} {
					link := find("Session " + hit.sender)
					var box ui.Rect
					for _, action := range tt.AccessAll() {
						if action.Name == "Inspect" && math.Abs(float64(action.Bounds.Center().Y-link.Center().Y)) < 1 {
							box = action.Bounds
							break
						}
					}
					if box.H == 0 {
						t.Fatalf("missing Inspect alongside %s: %v", hit.sender, link)
					}
					p := ui.Point{X: box.Center().X, Y: box.Y + 1}
					if tc.touch {
						tt.FingerDown(p)
						tt.FingerUp(p)
					} else {
						tt.MoveTo(p)
						tt.Advance(time.Second)
						tt.ClickAt(p)
					}
					if tab.inspectedItem != hit.id {
						t.Fatalf("Inspect picked %q, want %q", tab.inspectedItem, hit.id)
					}
					d.preferences.Workspace.TogglePanel(&d.preferences.Workspace.Right, panelDebug)
					tt.Advance(time.Second)
				}
			})
		}
	}
}

// TestAgentMailWrappedFold 检查来信折叠预览、长文和图片的展开位置。
func TestAgentMailWrappedFold(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name, text, detail string
		photo              bool
	}{
		{"short mail", "简短进度同步", "", false},
		{"wrapped single line", strings.Repeat("这是自动换行后超过四行的子代理来信正文内容。", 6) + "结尾标记", "结尾标记", false},
		{"image with no preview text", "", "report.png", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.preferences.ProcessAggregation.SubagentMessages = false
			tab := d.getSelectedSessionTab()
			var content []*defs.Content
			if tc.text != "" {
				content = append(content, &defs.Content{Kind: defs.ContentText, Text: &defs.TextContent{Text: tc.text}})
			}
			if tc.photo {
				const source = "data:image/png;base64,fixture"
				d.images[imageResourceKey{url: source}] = &imageResource{Source: ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 104, 56)))}
				content = append(content, &defs.Content{Kind: defs.ContentImage, Image: &defs.ImageContent{DataURL: source, Alt: tc.detail}})
			}
			tab.items = []viewItem{{
				Ordinal: 1,
				Item: &defs.Item{
					ID:     "mail",
					Kind:   defs.ItemMessage,
					TurnID: "turn",
					Message: &defs.Message{
						From:    &defs.Address{Kind: defs.IdentityAgent, ID: "worker-1"},
						Content: content,
					},
				},
			}, {
				Ordinal: 2,
				Item:    &defs.Item{ID: "next", Kind: defs.ItemContextSummary, TurnID: "turn", ContextSummary: &defs.ContextSummary{Text: "Summary"}},
			}}
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.itemsView(tab, nil) })
			}, 420, 600)
			defer tester.Close()
			tester.Advance(time.Second)
			if tc.detail != "" {
				heading, ok := tester.Find("来自")
				next, nextOK := tester.Find(d.t("context.compressed"))
				if !ok || !nextOK {
					t.Fatalf("missing heading or next notice: %v", tester.Texts())
				}
				if tc.photo && next.Y != heading.Y+heading.H {
					t.Fatalf("image-only mail reserved empty preview space: %v → %v", heading, next)
				}
				var preview ui.Rect
				if !tc.photo {
					preview, ok = tester.Find(tc.text)
					if !ok || preview.Y != heading.Y+heading.H || next.Y != preview.Y+preview.H+4 {
						t.Fatalf("collapsed mail geometry: heading=%v preview=%v next=%v", heading, preview, next)
					}
				}
				if err := tester.Click("来自"); err != nil {
					t.Fatal(err)
				}
				tester.Advance(time.Second)
				if !tab.itemExpanded["mail"] {
					t.Fatal("agent mail did not expand")
				}
				label := tc.detail
				if !tc.photo {
					label = tc.text
				}
				body, ok := tester.Find(label)
				next, _ = tester.Find(d.t("context.compressed"))
				if !ok || body.Y != heading.Y+heading.H || next.Y != body.Y+body.H+4 {
					t.Fatalf("expanded mail geometry: heading=%v body=%v next=%v texts=%q", heading, body, next, tester.Texts())
				}
				if !tc.photo && (body.X != preview.X || body.H <= preview.H) {
					t.Fatalf("preview and expanded body alignment: %v → %v", preview, body)
				}
				t.Logf("heading=%v preview=%v expanded=%v next=%v", heading, preview, body, next)
			} else {
				_ = tester.Click("来自")
				if tab.itemExpanded["mail"] {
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
			rows, results := buildMessageRows(items, nil, processAggregation{Reasoning: true, Tools: true}, false)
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
			wantAnchor := bounds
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
		tt := ui.NewTester(func() {
			d.applyAppearance()
			d.itemView(d.getSelectedSessionTab(), replyRow{}, view, nil, nil, 390, false)
		}, 390, 140)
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

// TestPullEarlierMessages 下拉时有阻尼和可见的进度图标，上一页到达后接在短页原内容的上方。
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
			// 3. 短页顶对齐：读到的上一页占原首行位置；未读取时原行不动。
			first := "entry 10"
			if tc.request {
				first = "entry 09"
			}
			top, ok := tt.Find(first)
			if !ok || math.Abs(float64(top.Y-before.Y)) > 1 || tt.HasText("entry 09") != tc.request {
				t.Fatalf("短页首行位置：%v → %v，%v", before, top, tt.Texts())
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
				for _, n := range tt.AccessAll() {
					if n.Name == "Waiting" {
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

// TestFirstOutputClearsWaitingTail 检查慢提示在首条有效输出出现时没有像素残影。
func TestFirstOutputClearsWaitingTail(t *testing.T) {
	ui.TakeTurn(t)
	for _, kind := range []defs.ItemKind{defs.ItemReasoning, defs.ItemToolCall, defs.ItemMessage} {
		t.Run(string(kind), func(t *testing.T) {
			d := testDesktop()
			d.preferences.Language, d.preferences.Theme = "en", "light"
			d.preferences.ProcessAggregation.ProgressReplies = true
			openIdleConversation(d, "turn")
			tab := d.getSelectedSessionTab()
			question := fingerMessage(1)
			question.Item.TurnID = "turn"
			question.Item.Message.From = &defs.Address{Kind: defs.IdentityUser}
			tab.mergeSavedItems([]runtimeprotocol.LoggedItem{question}, false)
			tt := ui.NewTester(func() {
				d.applyAppearance()
				theme := kit.GetTheme()
				theme.Colors.TextMetadata = s.Hex("#cc0033")
				kit.ApplyTheme(theme)
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(theme.Colors.Canvas)).Children(func() { d.itemsView(tab, nil) })
			}, 620, 400)
			defer tt.Close()
			tt.Advance(8300 * time.Millisecond)
			slow, ok := tt.Find(d.t("turn.slow"))
			if !ok {
				t.Fatal(tt.Texts())
			}
			// 1. 标记慢提示所在区域的墨迹，避开下一行靠左的短标题。
			hintInk := func() int {
				frame := tt.Image()
				var pixels int
				for y := int(slow.Y); y < int(slow.Y+slow.H); y++ {
					for x := int(slow.X + slow.W/2); x < int(slow.X+slow.W); x++ {
						c := frame.RGBAAt(x, y)
						if int(c.R)-int(c.G) > 4 {
							pixels++
						}
					}
				}
				return pixels
			}
			if hintInk() == 0 {
				t.Fatal("慢提示区域没有可核对的墨迹", slow)
			}
			dot := func() (uint64, ui.Rect) {
				for _, node := range tt.AccessAll() {
					if node.Name == "Waiting" {
						bounds, _ := tt.Find("Waiting")
						return node.ID, bounds
					}
				}
				return 0, ui.Rect{}
			}
			event := runtimeclient.ItemChanged{ConversationID: "conversation", SessionID: "root", TurnID: "turn", ItemIndex: 1, Type: agent.AgentEventItemStarted}
			item := &defs.Item{ID: "output", TurnID: "turn", Kind: kind}
			want := ""
			switch kind {
			case defs.ItemReasoning:
				item.Reasoning = &defs.Reasoning{}
				want = "1 reasoning step"
			case defs.ItemToolCall:
				item.ToolCall = &defs.ToolCall{CallID: "capture", Name: "bash"}
				want = "1 tool call"
			case defs.ItemMessage:
				item.ModelCallID = "model"
				item.Message = &defs.Message{Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{}}}}
				want = "First token"
			}
			event.Item = item
			waitingID, waitingBounds := dot()
			d.handleClientEvent(d.serverConnection, &event)
			if kind == defs.ItemMessage {
				// 2. 空占位已进入业务状态，首段到达前每一帧仍是同一个等待圆点。
				for frame := range 8 {
					tt.Frame()
					id, bounds := dot()
					if label, found := tt.Find(d.t("turn.slow")); waitingID == 0 || id != waitingID || bounds != waitingBounds || !found || label != slow {
						t.Fatalf("空回复第 %d 帧移动或替换等待提示：%d %v → %d %v；%v", frame, waitingID, waitingBounds, id, bounds, tt.Texts())
					}
				}
				event.Type, event.Item, event.Delta = agent.AgentEventItemDelta, nil, &agent.AgentItemDelta{Text: want}
				d.handleClientEvent(d.serverConnection, &event)
			}
			// 3. 首条内容抵达后，旧提示不会再被绘制。
			for frame := range 8 {
				tt.Frame()
				if pixels := hintInk(); pixels != 0 {
					t.Errorf("输出第 %d 帧仍有 %d 个旧提示像素", frame, pixels)
				}
			}
			if !tt.HasText(want) || tt.HasExactText("Waiting") || tt.HasText(d.t("turn.slow")) {
				t.Fatal(tt.Texts())
			}
		})
	}
}

// TestTurnStatusKeepsMessageRows 检查开始与终态通知不会重建用户卡片或移动已有正文。
func TestTurnStatusKeepsMessageRows(t *testing.T) {
	ui.TakeTurn(t)
	for _, touch := range []bool{false, true} {
		for _, status := range []defs.TurnStatus{defs.TurnStatusCompleted, defs.TurnStatusInterrupted, defs.TurnStatusFailed} {
			t.Run(fmt.Sprintf("touch=%t/%s", touch, status), func(t *testing.T) {
				d := testDesktop()
				d.mobilePlatform = &touch
				d.preferences.Language, d.preferences.Style = "en", "floating"
				openIdleConversation(d, "")
				tab := d.getSelectedSessionTab()
				question, reply := fingerMessage(1), fingerMessage(2)
				question.Item.TurnID, reply.Item.TurnID, reply.Item.ModelCallID = "turn", "turn", "model"
				question.Item.Message.From = &defs.Address{Kind: defs.IdentityUser}
				reply.Item.Message.From = nil
				tab.mergeSavedItems([]runtimeprotocol.LoggedItem{question, reply}, false)
				tt := ui.NewTester(func() { d.applyAppearance(); d.itemsView(tab, nil) }, 390, 420)
				defer tt.Close()
				tt.Advance(time.Second)
				label := d.t("message") + string(question.Item.ID)
				cardID := func() uint64 {
					for _, node := range tt.AccessAll() {
						if node.Name == label {
							return node.ID
						}
					}
					return 0
				}
				body := reply.Item.Message.Content[0].Text.Text
				before, found := tt.Find(body)
				initialID := cardID()
				if !found || initialID == 0 {
					t.Fatal(tt.Texts())
				}
				check := func(stage string, interrupted bool) {
					t.Helper()
					var interruptY float32
					for frame := range 12 {
						tt.Frame()
						if r, found := tt.Find(body); cardID() != initialID || !found || r.Y != before.Y {
							t.Fatalf("%s 第 %d 帧：卡片 %d → %d，正文 Y %v → %v", stage, frame, initialID, cardID(), before.Y, r.Y)
						}
						if interrupted {
							r, found := tt.Find(d.t("turn.interrupted"))
							if !found || frame != 0 && r.Y != interruptY {
								t.Fatalf("中断提示第 %d 帧跳动：%v → %v；%v", frame, interruptY, r.Y, tt.Texts())
							}
							interruptY = r.Y
						}
					}
				}
				info := tab.getSessionInfo()
				info.ActiveTurnID = "turn"
				d.handleClientEvent(d.serverConnection, &runtimeclient.SessionStatusChanged{ConversationID: "conversation", Info: info})
				check("开始", false)
				d.handleClientEvent(d.serverConnection, &runtimeclient.TurnFinished{ConversationID: "conversation", SessionID: "root", TurnID: "turn", Status: status})
				check("终态", status == defs.TurnStatusInterrupted)
			})
		}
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
				for _, n := range tt.AccessAll() {
					if n.Name == "First block" {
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
	for _, tc := range []struct {
		name         string
		touch, table bool
	}{{"desktop paragraphs", false, false}, {"touch paragraphs", true, false}, {"desktop table", false, true}, {"touch table", true, true}} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = &tc.touch
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			m := fingerMessage(1)
			m.Item.TurnID = "reply"
			m.Item.ModelCallID = "model"
			const first, last, neighbor = "Target excerpt near the end", "Second target paragraph", "Unrelated paragraph"
			excerpt := first + "\n\n" + last
			source := excerpt
			if tc.table {
				excerpt = first + "\n" + last
				source = "| Entry |\n| --- |\n| " + first + " |\n| " + last + " |"
			}
			ref := &defs.ReferenceContent{Source: defs.ReferenceSource{Kind: "reply", ConversationID: tab.workspace.record.ID, SessionID: tab.sessionID, ItemID: m.Item.ID}, Excerpt: excerpt}
			m.Item.Message.Content[0].Text.Text = strings.Repeat("A long paragraph before the target\n\n", 50) + neighbor + "\n\n" + source + "\n\n" + strings.Repeat("Afterwards\n\n", 6)
			tab.mergeSavedItems([]runtimeprotocol.LoggedItem{m}, false)
			tt := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.sessionTabView(tab) })
			}, 390, 600)
			defer tt.Close()
			tt.Advance(time.Second)
			nodeID := func() uint64 {
				for _, node := range tt.AccessAll() {
					if node.Name == first {
						return node.ID
					}
				}
				return 0
			}
			for range 2 {
				tab.messageList.ScrollTo(0, s.Start)
				tt.Frame()
				d.openReferenceSource(tab, ref)
				for range 12 {
					tt.Advance(25 * time.Millisecond)
				}
				r, ok := tt.Find(first)
				end, endOK := tt.Find(last)
				other, otherOK := tt.Find(neighbor)
				input, _ := tt.Find(d.t("message"))
				if !ok || !endOK || !otherOK || other.Y < 0 || r.Y < 0 || end.Y <= r.Y || end.Y+end.H > input.Y || tab.replyJump.Peek() != nil {
					t.Fatal(r, input, tab.replyJump.Peek())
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

// TestTurnRetryColumn 检查真实操作整体右对齐，追加中断后只保留一个重试入口。
func TestTurnRetryColumn(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name                  string
		touch                 bool
		density               int
		width, height, target float32
	}{
		{"desktop dense", false, -1, 900, 28, 20}, {"desktop", false, 0, 900, 32, 20}, {"desktop roomy", false, 1, 900, 36, 20},
		{"phone dense", true, -1, 390, 30, 44}, {"phone", true, 0, 390, 36, 44}, {"phone roomy narrow", true, 1, 260, 42, 44},
	} {
		for _, explicit := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/explicit=%t", tc.name, explicit), func(t *testing.T) {
				d := testDesktop()
				d.mobilePlatform = &tc.touch
				d.preferences.Language, d.preferences.Theme = "en", "light"
				d.preferences.RowDensity = tc.density
				openIdleConversation(d, "")
				tab := d.getSelectedSessionTab()
				tab.turns["turn"] = defs.Turn{ID: "turn", Status: defs.TurnStatusFailed}
				input := fingerMessage(1)
				input.Item.TurnID = "turn"
				input.Item.Message.From = &defs.Address{Kind: defs.IdentityUser}
				tab.mergeSavedItems([]runtimeprotocol.LoggedItem{input, {Ordinal: 2, Item: &defs.Item{ID: "error", TurnID: "turn", Kind: defs.ItemModelError, ModelError: &defs.ModelError{Message: "Network timed out"}}}}, false)
				tt := ui.NewTester(d.view, tc.width, 720)
				defer tt.Close()
				tt.Advance(time.Second)
				button := func(label string) ui.Rect {
					t.Helper()
					b, ok := tt.AccessByRole(ui.RoleButton, label)
					if !ok {
						t.Fatalf("missing %q: %v", label, tt.Texts())
					}
					return b.Bounds
				}
				errorRow, ok := tt.Find(d.t("model.error.title"))
				if !ok {
					t.Fatal(tt.Texts())
				}
				inspect := func(row ui.Rect) ui.Rect {
					for _, n := range tt.AccessAll() {
						if n.Role == ui.RoleButton && n.Name == d.t("inspect") && n.Bounds.Center().Y == row.Center().Y {
							return n.Bounds
						}
					}
					return ui.Rect{}
				}
				before := button(d.t("resend"))
				debug := inspect(errorRow)
				if before.W != tc.target || before.Y < errorRow.Y || before.Y+before.H > errorRow.Y+tc.height || before.X+before.W+4 != debug.X || errorRow.X+errorRow.W > before.X {
					t.Fatalf("failure operation layout: heading=%v retry=%v inspect=%v", errorRow, before, debug)
				}
				if err := tt.Click(d.t("model.error.title")); err != nil {
					t.Fatal(err)
				}
				tt.Advance(time.Second)
				if !tt.HasText("Network timed out") {
					t.Fatal(tt.Texts())
				}
				if explicit {
					tab.mergeSavedItems([]runtimeprotocol.LoggedItem{{Ordinal: 3, Item: &defs.Item{ID: "stop", TurnID: "turn", Kind: defs.ItemTurnInterrupted}}}, false)
				}
				tab.turns["turn"] = defs.Turn{ID: "turn", Status: defs.TurnStatusInterrupted}
				tab.activeTurnChanged.Notify()
				tt.Advance(time.Second)
				if tc.touch {
					// 手机在抽屉里保留错误详情，关闭后回到正文检查重试入口。
					if !tt.HasText(d.t("process.open.details")) || !tt.HasText("Network timed out") {
						t.Fatalf("interruption lost the error detail: %v", tt.Texts())
					}
					tt.Key(0, ui.KeyEscape)
					tt.Advance(time.Second)
				}
				after := button(d.t("retry"))
				stopRow, found := tt.Find(d.t("turn.interrupted"))
				stopDebug := inspect(stopRow)
				t.Logf("failure=%v retry=%v Inspect=%v; interruption=%v retry=%v Inspect=%v", errorRow, before, debug, stopRow, after, stopDebug)
				if !found || after.W != before.W || after.H != before.H || after.Center().Y != stopRow.Center().Y || stopRow.X+stopRow.W+4 != after.X {
					t.Errorf("interruption title and retry hitbox are not adjacent")
				}
				if explicit {
					if after.X != before.X || stopDebug.X != debug.X || stopDebug.W != debug.W {
						t.Error("retry and Inspect did not stay in the two rightmost columns")
					}
				} else if after.X != debug.X || after.W != debug.W || stopDebug.W != 0 {
					t.Error("retry without Inspect did not use the rightmost column")
				}
				if _, found := tt.AccessByRole(ui.RoleButton, d.t("resend")); found || (!tc.touch && !tt.HasText("Network timed out")) {
					t.Errorf("interruption did not take over retry or lost the error detail: %v", tt.Texts())
				}
				client := &composerCompactClient{}
				d.client = client
				updates := make(chan func(), 4)
				d.window = &testUpdateWindow{updates: updates}
				if tc.touch {
					p := ui.Point{X: after.Center().X, Y: after.Y + 1}
					tt.FingerDown(p)
					tt.FingerUp(p)
				} else {
					if err := tt.Focus(d.t("retry")); err != nil {
						t.Fatal(err)
					}
					tt.Key(0, ui.KeyEnter)
				}
				d.tasks.Wait()
				if client.submitted != draftText(input.Item.Message.Content) || len(updates) != 1 {
					t.Fatalf("expected original input once, got %q / %d submissions", client.submitted, len(updates))
				}
				if explicit {
					p := stopDebug.Center()
					if tc.touch {
						tt.FingerDown(p)
						tt.FingerUp(p)
					} else {
						tt.MoveTo(p)
						tt.Frame()
						tt.ClickAt(p)
					}
					if tab.inspectedItem != "stop" || len(updates) != 1 {
						t.Fatalf("Inspect picked %q or submitted another retry", tab.inspectedItem)
					}
				}
			})
		}
	}
}

// TestModelErrorResendAfterInputPage 检查重新发送在读到原输入后才可用。
func TestModelErrorResendAfterInputPage(t *testing.T) {
	ui.TakeTurn(t)
	for _, touch := range []bool{false, true} {
		t.Run(fmt.Sprintf("touch=%t", touch), func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = &touch
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			tab.readingReady, tab.itemCursor = true, 2
			tab.turns["turn"] = defs.Turn{ID: "turn", Status: defs.TurnStatusFailed, ItemsRange: defs.TurnItemRange{FirstOrdinal: 1, LastOrdinal: 2}}
			tab.mergeSavedItems([]runtimeprotocol.LoggedItem{{Ordinal: 2, Item: &defs.Item{
				ID: "error", TurnID: "turn", Kind: defs.ItemModelError, ModelError: &defs.ModelError{Code: "rate_limit"},
			}}}, false)
			tester := ui.NewTester(func() { d.applyAppearance(); d.itemsView(tab, nil) }, 390, 460)
			defer tester.Close()
			check := func(disabled bool) {
				t.Helper()
				heading, found := tester.Find(d.t("model.error.title"))
				if !found {
					t.Fatal(tester.Texts())
				}
				tester.MoveTo(heading.Center())
				button, found := tester.AccessByRole(ui.RoleButton, d.t("resend"))
				if !found || button.Disabled != disabled {
					t.Fatalf("重新发送可见=%t、禁用=%t，期望禁用=%t：%v", found, button.Disabled, disabled, tester.Texts())
				}
			}
			check(true)
			input := fingerMessage(1)
			input.Item.TurnID = "turn"
			input.Item.Message.From = &defs.Address{Kind: defs.IdentityUser}
			d.handleHistoryPage(tab, tab.getReadingTarget(), runtimeclient.ListItemsResult{Items: []runtimeprotocol.LoggedItem{input}}, nil)
			tester.Frame()
			check(false)
		})
	}
}

// TestModelErrorResendAfterTurnFinished 检查模型报错后的终态解除重试状态，并保留用户卡片。
func TestModelErrorResendAfterTurnFinished(t *testing.T) {
	ui.TakeTurn(t)
	for _, touch := range []bool{false, true} {
		for _, status := range []defs.TurnStatus{defs.TurnStatusCompleted, defs.TurnStatusFailed, defs.TurnStatusInterrupted} {
			t.Run(fmt.Sprintf("touch=%t/%s", touch, status), func(t *testing.T) {
				d := testDesktop()
				d.mobilePlatform = &touch
				d.preferences.Language = "en"
				openIdleConversation(d, "turn")
				tab := d.getSelectedSessionTab()
				tab.turns["turn"] = defs.Turn{ID: "turn", Status: defs.TurnStatusRunning}
				input := fingerMessage(1)
				input.Item.TurnID = "turn"
				input.Item.Message.From = &defs.Address{Kind: defs.IdentityUser}
				tab.mergeSavedItems([]runtimeprotocol.LoggedItem{input, {Ordinal: 2, Item: &defs.Item{
					ID: "error", TurnID: "turn", Kind: defs.ItemModelError, ModelError: &defs.ModelError{Code: "rate_limit", Message: "Try again later"},
				}}}, false)
				tester := ui.NewTester(func() { d.applyAppearance(); d.itemsView(tab, nil) }, 390, 460)
				defer tester.Close()
				cardID := func() uint64 {
					for _, node := range tester.AccessAll() {
						if node.Name == d.t("message")+string(input.Item.ID) {
							return node.ID
						}
					}
					return 0
				}
				// 1. 等模型重试时，错误摘要带重试次数，操作不可用。
				errorHeading, found := tester.Find(d.t("model.error.title"))
				if !found {
					t.Fatal(tester.Texts())
				}
				tester.MoveTo(errorHeading.Center())
				tester.Advance(time.Second)
				before := cardID()
				resend, found := tester.AccessByRole(ui.RoleButton, d.t("resend"))
				if before == 0 || !found || !resend.Disabled || !tester.HasText("Retry 1") {
					t.Fatalf("未显示重试中的错误：卡片=%d，按钮=%+v；%v", before, resend, tester.Texts())
				}
				// 2. 终态先于 Session 快照到达，错误卡应当立即更新。
				d.handleClientEvent(d.serverConnection, &runtimeclient.TurnFinished{ConversationID: "conversation", SessionID: "root", TurnID: "turn", Status: status})
				retryLabel := d.t("resend")
				if status == defs.TurnStatusInterrupted {
					retryLabel = d.t("retry")
				}
				for frame := range 8 {
					tester.Frame()
					resend, found = tester.AccessByRole(ui.RoleButton, retryLabel)
					if status == defs.TurnStatusInterrupted {
						if _, found := tester.AccessByRole(ui.RoleButton, d.t("resend")); found {
							t.Fatal("中断接管重试后仍保留错误行的按钮")
						}
					}
					if cardID() != before || !found || resend.Disabled || tester.HasText("Retry 1") {
						t.Fatalf("终态第 %d 帧：卡片 %d → %d，按钮=%+v；%v", frame, before, cardID(), resend, tester.Texts())
					}
				}
				// 3. 点击重新发送，核对提交的是本轮原输入。
				client := &composerCompactClient{}
				d.client = client
				d.window = &testUpdateWindow{updates: make(chan func(), 4)}
				if err := tester.Click(retryLabel); err != nil {
					t.Fatal(err)
				}
				d.tasks.Wait()
				if want := draftText(input.Item.Message.Content); client.submitted != want {
					t.Fatalf("重发输入=%q，期望 %q", client.submitted, want)
				}
			})
		}
	}
}

// TestLatestTurnRetryVisibility 检查旧错误或中断退出重发入口，用户卡片仍留在原位。
func TestLatestTurnRetryVisibility(t *testing.T) {
	ui.TakeTurn(t)
	for _, touch := range []bool{false, true} {
		for _, tc := range []struct {
			name                   string
			interrupted, savedItem bool
			sameTurn, unassigned   bool
		}{
			{name: "interrupted tail", interrupted: true},
			{name: "saved interruption", interrupted: true, savedItem: true},
			{name: "error with a new turn"},
			{name: "error with unassigned input", unassigned: true},
			{name: "error followed by a successful retry", sameTurn: true},
		} {
			t.Run(fmt.Sprintf("touch=%t/%s", touch, tc.name), func(t *testing.T) {
				d := testDesktop()
				d.mobilePlatform = &touch
				d.preferences.Language = "en"
				openIdleConversation(d, "turn")
				tab := d.getSelectedSessionTab()
				tab.turns["turn"] = defs.Turn{ID: "turn", Status: defs.TurnStatusRunning}
				input := fingerMessage(1)
				input.Item.TurnID = "turn"
				input.Item.Message.From = &defs.Address{Kind: defs.IdentityUser}
				logs := []runtimeprotocol.LoggedItem{input}
				label, heading := d.t("resend"), d.t("model.error.title")
				status := defs.TurnStatusFailed
				if tc.interrupted {
					status, label, heading = defs.TurnStatusInterrupted, d.t("retry"), d.t("turn.interrupted")
					if tc.savedItem {
						logs = append(logs, runtimeprotocol.LoggedItem{Ordinal: 2, Item: &defs.Item{ID: "interruption", TurnID: "turn", Kind: defs.ItemTurnInterrupted}})
					}
				} else {
					// 错误前的正文不代表这次错误已经恢复。
					prior := fingerMessage(2)
					prior.Item.TurnID, prior.Item.ModelCallID = "turn", "prior"
					logs = append(logs, prior, runtimeprotocol.LoggedItem{Ordinal: 3, Item: &defs.Item{
						ID: "error", TurnID: "turn", Kind: defs.ItemModelError, ModelError: &defs.ModelError{Code: "rate_limit"},
					}})
				}
				tab.mergeSavedItems(logs, false)
				tester := ui.NewTester(func() { d.applyAppearance(); d.itemsView(tab, nil) }, 390, 620)
				defer tester.Close()
				cardID := func() uint64 {
					for _, node := range tester.AccessAll() {
						if node.Name == d.t("message")+string(input.Item.ID) {
							return node.ID
						}
					}
					return 0
				}
				inputID := cardID()
				check := func(shown, disabled bool) {
					t.Helper()
					if box, ok := tester.Find(heading); ok {
						tester.MoveTo(box.Center())
					} else {
						t.Fatal("错误或中断提示不应消失", tester.Texts())
					}
					button, found := tester.AccessByRole(ui.RoleButton, label)
					if found != shown || found && button.Disabled != disabled || inputID == 0 || cardID() != inputID {
						t.Fatalf("%q 可见=%v 禁用=%v，期望 %v/%v；用户卡片 %d → %d；%v", label, found, button.Disabled, shown, disabled, inputID, cardID(), tester.Texts())
					}
				}
				// 1. 本轮结束前禁用重新发送，收到终态后允许重发。
				if !tc.interrupted {
					check(true, true)
				}
				finish := func() {
					d.handleClientEvent(d.serverConnection, &runtimeclient.TurnFinished{ConversationID: "conversation", SessionID: "root", TurnID: "turn", Status: status})
					tester.Frame()
				}
				// 2. 后续有效回复或新输入只收起旧按钮，不移除错误或中断提示。
				if tc.sameTurn {
					event := runtimeclient.ItemChanged{ConversationID: "conversation", SessionID: "root", TurnID: "turn", ItemIndex: 4, Type: agent.AgentEventItemStarted,
						Item: &defs.Item{ID: "reply", TurnID: "turn", ModelCallID: "retry-call", Kind: defs.ItemMessage, Message: &defs.Message{
							Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{}}},
						}},
					}
					d.handleClientEvent(d.serverConnection, &event)
					tester.Frame()
					check(true, true)
					event.Type, event.Item, event.Delta = agent.AgentEventItemDelta, nil, &agent.AgentItemDelta{Text: "Retry succeeded"}
					d.handleClientEvent(d.serverConnection, &event)
					tester.Frame()
					check(false, false)
					status = defs.TurnStatusCompleted
					finish()
				} else {
					finish()
					check(true, false)
					nextInput, nextReply := fingerMessage(4), fingerMessage(5)
					nextInput.Item.Message.From = &defs.Address{Kind: defs.IdentityUser}
					more := []runtimeprotocol.LoggedItem{nextInput}
					if !tc.unassigned {
						nextInput.Item.TurnID, nextReply.Item.TurnID, nextReply.Item.ModelCallID = "next", "next", "next-call"
						more = append(more, nextReply)
					} else {
						nextInput.Item.TurnID = ""
					}
					d.handleClientEvent(d.serverConnection, &runtimeclient.ItemsSaved{ConversationID: "conversation", SessionID: "root", Items: more})
				}
				for range 8 {
					tester.Frame()
					check(false, false)
				}
				if tc.sameTurn && !tester.HasText("Retry succeeded") {
					t.Fatal(tester.Texts())
				}
			})
		}
	}
}

// TestInterruptedTurnRetry 检查中断提示去重，以及已有提示和兜底的重试状态。
func TestInterruptedTurnRetry(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name                                string
		child, item, truncated, unknownTurn bool
		wantCards, retry                    int
	}{
		{"main with item", false, true, false, false, 1, 1}, {"main fallback", false, false, false, false, 1, 1},
		{"child with item", true, true, false, false, 1, 0}, {"child without item", true, false, false, false, 0, 0},
		{"truncated with item", false, true, true, false, 1, 1}, {"truncated fallback", false, false, true, false, 1, 1},
		{"truncated without turn record", false, true, true, true, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			if tc.child {
				tab = newSessionTab(d.workspace, "child", tab.readingRequest)
				tab.readingReady = true
			}
			message := fingerMessage(52)
			message.Item.TurnID = "interrupted"
			input := fingerMessage(2)
			input.Item.TurnID = message.Item.TurnID
			input.Item.Message.From = &defs.Address{Kind: defs.IdentityUser}
			input.Item.HandedOffInputItemID = input.Item.ID
			turn := defs.Turn{ID: "interrupted", Status: defs.TurnStatusInterrupted}
			logs := []runtimeprotocol.LoggedItem{message}
			opening := []runtimeprotocol.LoggedItem{
				{Ordinal: 1, Item: &defs.Item{ID: "opening context", TurnID: turn.ID, Kind: defs.ItemClientInstruction, ClientInstruction: &defs.ClientInstruction{Text: "Opening context"}}}, input,
			}
			client := &composerCompactClient{}
			if !tc.truncated {
				logs = append(logs, opening...)
			} else {
				if !tc.unknownTurn {
					turn.ItemsRange = defs.TurnItemRange{FirstOrdinal: 1, LastOrdinal: 101}
				}
				tab.itemCursor = message.Ordinal
				steer := fingerMessage(95)
				steer.Item.TurnID = turn.ID
				steer.Item.Message.From = &defs.Address{Kind: defs.IdentityUser}
				steer.Item.HandedOffInputItemID = steer.Item.ID
				logs = append(logs, steer)
				d.client = client
				d.window = &testUpdateWindow{updates: make(chan func(), 8)}
			}
			if tc.item {
				logs = append(logs, runtimeprotocol.LoggedItem{Ordinal: 101, Item: &defs.Item{ID: "interruption", TurnID: turn.ID, Kind: defs.ItemTurnInterrupted}})
			}
			if !tc.unknownTurn {
				tab.turns[turn.ID] = turn
			}
			tab.mergeSavedItems(logs, false)
			tester := ui.NewTester(func() { d.applyAppearance(); d.itemsView(tab, nil) }, 800, 600)
			defer tester.Close()
			for _, state := range []runtimeclient.ConnectionState{runtimeclient.ConnectionConnected, runtimeclient.ConnectionReconnecting, runtimeclient.ConnectionConnected} {
				d.connectionState = state
				d.connectionChanged.Notify()
				tester.Frame()
				cards := 0
				for _, text := range tester.Texts() {
					if text == d.t("turn.interrupted") {
						cards++
					}
				}
				retry, found := tester.AccessByRole(ui.RoleButton, d.t("retry"))
				if cards != tc.wantCards || found != (tc.retry == 1) || found && retry.Disabled != (state != runtimeclient.ConnectionConnected || tc.truncated) {
					t.Fatalf("state=%v, cards=%d, retry=%+v, text=%v", state, cards, retry, tester.Texts())
				}
			}
			if tc.truncated {
				retry, _ := tester.AccessByRole(ui.RoleButton, d.t("retry"))
				tester.ClickAt(retry.Bounds.Center())
				d.tasks.Wait()
				if client.submitted != "" {
					t.Fatalf("原输入未加载时误提交：%q", client.submitted)
				}
				tab.mergeSavedItems(opening, false)
				if tc.unknownTurn {
					tab.itemCursor = 0
				}
				tab.itemsChanged.Notify()
				tester.Frame()
				if retry, found := tester.AccessByRole(ui.RoleButton, d.t("retry")); !found || retry.Disabled {
					t.Fatalf("加载原输入后重试仍不可用：%+v", retry)
				}
				if err := tester.Click(d.t("retry")); err != nil {
					t.Fatal(err)
				}
				d.tasks.Wait()
				if got := client.submitted; got != "entry 02" {
					t.Fatalf("重试提交 = %q，期望轮次原输入", got)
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
				if i == 2 {
					m.Item.TurnID = "busy"
					m.Item.Message.From = &defs.Address{Kind: defs.IdentityUser}
				}
				tab.mergeSavedItems([]runtimeprotocol.LoggedItem{m}, false)
			}
			tab.pinnedTurn, tab.pinRequested = "2", true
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
				m := fingerMessage(i)
				if string(m.Item.ID) == tc.pin {
					m.Item.TurnID = "busy"
					m.Item.Message.From = &defs.Address{Kind: defs.IdentityUser}
				}
				tab.mergeSavedItems([]runtimeprotocol.LoggedItem{m}, false)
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
				if i == 2 {
					m.Item.TurnID = "previous"
					m.Item.Message.From = &defs.Address{Kind: defs.IdentityUser}
				}
				tab.mergeSavedItems([]runtimeprotocol.LoggedItem{m}, false)
			}
			tab.pinnedTurn, tab.pinRequested = "2", true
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

// TestProcessPreviewKey 检查同一动作的参数追加复用预览，动作或阶段变化时切换预览。
func TestProcessPreviewKey(t *testing.T) {
	d := testDesktop()
	openIdleConversation(d, "active")
	tab := d.getSelectedSessionTab()
	for _, tc := range []struct {
		id, args, want string
		status         defs.ToolCallStatus
	}{
		{"first", `{"command":"echo`, "first:arguments", ""},
		{"first", `{"command":"echo hi"}`, "first:arguments", ""},
		{"first", `{"command":"echo hi"}`, "first:running", defs.ToolCallReady},
		{"second", `{"command":"echo hi"}`, "second:running", defs.ToolCallReady},
	} {
		call := &defs.ToolCall{CallID: tc.id, Name: "bash", Arguments: tc.args, Status: tc.status}
		item := &defs.Item{TurnID: "active", ID: defs.ItemID(tc.id), Kind: defs.ItemToolCall, ToolCall: call}
		opt := d.getProcessSummary(tab, messageRow{Index: 0, ProcessGroupIndexes: []int{0}}, []viewItem{{Item: item, Streaming: true}}, nil)
		if opt.PreviewKey != tc.want {
			t.Errorf("预览键 = %q，期望 %q", opt.PreviewKey, tc.want)
		}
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
				counts := "2 tool calls, 1 message"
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
			tester.Advance(860 * time.Millisecond)
			if !tester.HasExactText("Read") {
				t.Fatalf("旧动作在退场结束前消失：%q", tester.Texts())
			}
			tester.Advance(340 * time.Millisecond)
			if _, ok := tester.AccessByRole(ui.RoleButton, "2 tool calls, 1 message"); !ok || tester.HasExactText("Waiting") || tester.HasExactText("Read") {
				t.Fatalf("stale action or waiting while reply is streaming: %q", tester.Texts())
			}
		})
	}
}

// TestProcessGroupImageTransition 检查图片到达、展开和收起时下一行平滑移动。
func TestProcessGroupImageTransition(t *testing.T) {
	ui.TakeTurn(t)
	for _, touch := range []bool{false, true} {
		t.Run(fmt.Sprintf("touch=%t", touch), func(t *testing.T) {
			// 1. 组内有三个工具，后续收到其中一个工具的截图。
			d := testDesktop()
			d.mobilePlatform = &touch
			d.preferences.Language = "en"
			tab := d.getSelectedSessionTab()
			group := messageRow{Index: 0, Key: "image-group", ProcessGroupIndexes: []int{0, 1, 2}}
			for _, id := range []string{"capture", "read", "check"} {
				group.members = append(group.members, viewItem{Item: &defs.Item{
					ID: defs.ItemID(id), Kind: defs.ItemToolCall, ToolCall: &defs.ToolCall{CallID: id, Name: id},
				}})
			}
			const source = "data:image/png;base64,fixture"
			const alt = "Captured screenshot"
			const side = kit.AttachmentThumbnailSize
			ink := color.RGBA{R: 23, G: 85, B: 129, A: 255}
			picture := image.NewRGBA(image.Rect(0, 0, side, side))
			for y := range side {
				for x := range side {
					picture.SetRGBA(x, y, ink)
				}
			}
			d.images[imageResourceKey{url: source}] = &imageResource{Source: ui.NewBitmap(picture)}
			results := ui.NewSignal((*defs.ToolResult)(nil))
			var theme kit.Theme
			tt := ui.NewTester(func() {
				d.applyAppearance()
				theme = kit.GetTheme()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(0), s.Background(theme.Colors.Canvas)).Children(func() {
					d.processGroupView(tab, replyRow{}, func() messageRow { return group }, func() []viewItem { return group.members }, func() map[string]*defs.ToolResult {
						return map[string]*defs.ToolResult{"capture": results.Get()}
					}, func() float32 { return 390 })
					ui.Text("Next message")
				})
			}, 390, 400)
			defer tt.Close()
			const title = "3 tool calls"
			header, found := tt.AccessByRole(ui.RoleButton, title)
			if !found {
				t.Fatal(tt.Texts())
			}
			headerEnd := header.Bounds.Y + header.Bounds.H
			height := func() float32 {
				t.Helper()
				next, ok := tt.Find("Next message")
				if !ok {
					t.Fatal(tt.Texts())
				}
				return next.Y - headerEnd
			}
			if height() != 0 || tt.HasText(alt) {
				t.Fatalf("无图时过程组正文应为 0pt，实际 %v", height())
			}

			// 2. 逐帧检查高度不越过起止值，图片到达时还要出现半透明像素。
			var detailHeight float32
			for _, phase := range []struct {
				name     string
				from, to func() float32
				arriving bool
			}{
				{"image arrives", func() float32 { return 0 }, func() float32 { return side }, true},
				{"open", func() float32 { return side }, func() float32 { return detailHeight }, false},
				{"close", func() float32 { return detailHeight }, func() float32 { return side }, false},
			} {
				if phase.arriving {
					results.Set(&defs.ToolResult{CallID: "capture", Images: []*defs.ImageContent{{DataURL: source, Alt: alt}}})
				} else if err := tt.Click(title); err != nil {
					t.Fatal(err, tt.Texts())
				}
				var heights []float32
				var fading bool
				for range 24 {
					tt.Advance(16 * time.Millisecond)
					h := height()
					heights = append(heights, h)
					if phase.arriving && h > 12 && h < side {
						pixel := tt.Image().RGBAAt(side/2, int(headerEnd)+10)
						fading = fading || pixel.R > ink.R && pixel.R < theme.Colors.Canvas.R
					}
				}
				if phase.name == "open" {
					detailHeight = height()
					if detailHeight <= side {
						t.Fatalf("展开后三条工具详情应高于图片，实际 %v", detailHeight)
					}
				}
				from, to := phase.from(), phase.to()
				previous, middle := from, false
				for _, h := range heights {
					if h < min(from, to)-.1 || h > max(from, to)+.1 || (h-previous)*(to-from) < -.1 {
						t.Fatalf("%s 从 %v 到 %v 的高度跳变：%v", phase.name, from, to, heights)
					}
					middle = middle || h > min(from, to)+.1 && h < max(from, to)-.1
					previous = h
				}
				groupHeader, found := tt.AccessByRole(ui.RoleButton, title)
				if !found || groupHeader.Expanded != (phase.name == "open") || height() != to || !middle || phase.arriving && !fading {
					t.Fatalf("%s：终点=%v 中间帧=%v 淡入=%v；%v", phase.name, height(), middle, fading, tt.Texts())
				}
			}
			if image, ok := tt.Find(alt); !ok || image.H != side {
				t.Fatalf("收起后未恢复截图 %v：%v", image, tt.Texts())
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
				click(fmt.Sprintf(d.t("process.tools_one"), 1) + " " + fmt.Sprintf(d.t("process.preparing"), title))
			}
			openArguments := func() {
				t.Helper()
				// 过程组和成员都可能显示同一动作，只点击成员的展开按钮。
				click(title)
				click(arguments)
			}
			if tc.open {
				openArguments()
			}
			id := func(label string) uint64 {
				for _, node := range tt.AccessAll() {
					if node.Name == label {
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
			if !tt.HasText(d.t("process.open.details")) || !slices.Contains(tt.Texts(), want) {
				t.Fatalf("完整参数未同步到摘要、命令与 JSON：%q", tt.Texts())
			}
			if err := tt.Click(d.t("copy.json")); err != nil || tt.Clipboard() != `{"command":"`+want+`"}` {
				t.Fatalf("复制完整参数：%v，得到 %q", err, tt.Clipboard())
			}
		})
	}
}

// TestToolRowSpacing 检查过程标题高度、相邻间距以及详情和调试入口。
func TestToolRowSpacing(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name          string
		touch, group  bool
		density       int
		width, height float32
	}{
		{"touch group", true, true, 0, 390, 36},
		{"touch standalone", true, false, 0, 390, 36},
		{"touch roomy group", true, true, 1, 390, 42},
		{"touch roomy standalone", true, false, 1, 390, 42},
		{"touch dense group", true, true, -1, 390, 30},
		{"touch dense standalone", true, false, -1, 390, 30},
		{"desktop group", false, true, 0, 850, 32},
		{"desktop standalone", false, false, 0, 850, 32},
		{"desktop roomy group", false, true, 1, 850, 36},
		{"desktop roomy standalone", false, false, 1, 850, 36},
		{"desktop dense group", false, true, -1, 850, 28},
		{"desktop dense standalone", false, false, -1, 850, 28},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = &tc.touch
			d.preferences.Language = "en"
			d.preferences.RowDensity = tc.density
			d.preferences.ProcessAggregation.Tools = tc.group
			d.preferences.ProcessAggregation.Reasoning = tc.group
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			tab.turns["turn"] = defs.Turn{ID: "turn", Status: defs.TurnStatusCompleted}
			add := func(item defs.Item) {
				ordinal := len(tab.items) + 1
				item.ID, item.TurnID = defs.ItemID(fmt.Sprint(ordinal)), "turn"
				tab.items = append(tab.items, viewItem{Ordinal: storage.Ordinal(ordinal), Item: &item})
			}
			message := func(text string, from defs.IdentityKind) *defs.Message {
				return &defs.Message{From: &defs.Address{Kind: from}, Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: text}}}}
			}
			add(defs.Item{Kind: defs.ItemMessage, Message: message("List these folders", defs.IdentityUser)})
			for i, command := range []string{"ls first-folder", "ls second-folder", "ls third-folder"} {
				if i == 2 {
					add(defs.Item{Kind: defs.ItemReasoning, Reasoning: &defs.Reasoning{Status: defs.ReasoningCompleted, Summary: []string{"Checking output"}}})
					add(defs.Item{Kind: defs.ItemReasoning, Reasoning: &defs.Reasoning{Summary: []string{"Still checking"}}})
					tab.items[len(tab.items)-1].Streaming = true
				}
				callID := fmt.Sprint(i)
				add(defs.Item{Kind: defs.ItemToolCall, ToolCall: &defs.ToolCall{CallID: callID, Name: "bash", Arguments: fmt.Sprintf(`{"command":%q}`, command)}})
				add(defs.Item{Kind: defs.ItemToolResult, ToolResult: &defs.ToolResult{CallID: callID}})
			}
			add(defs.Item{Kind: defs.ItemMessage, ModelCallID: "model", Message: message("Done", defs.IdentityAgent)})
			tt := ui.NewTester(d.view, tc.width, 844)
			defer tt.Close()
			tt.Advance(time.Second)
			if tc.group {
				if err := tt.Click("3 tool calls, 2 reasoning steps"); err != nil {
					t.Fatal(err)
				}
				tt.Advance(time.Second)
			}
			find := func(name string) ui.Rect {
				t.Helper()
				b, ok := tt.Find(name)
				if !ok {
					t.Fatalf("missing %q: %v", name, tt.Texts())
				}
				return b
			}
			first := find("Run ls first-folder")
			second := find("Run ls second-folder")
			third := find("Run ls third-folder")
			if first.H != tc.height || second.H != tc.height || third.H != tc.height {
				t.Errorf("tool hit heights are %g/%g/%g, want %g", first.H, second.H, third.H, tc.height)
			}
			if second.Y != first.Y+first.H {
				t.Errorf("tool gap=%g, want 0", second.Y-first.Y-first.H)
			}
			box := find("Thinking complete")
			streaming := find(d.t("reasoning.thinking"))
			if box.H != tc.height || streaming.H != tc.height {
				t.Errorf("thought heights=%g/%g, want %g", box.H, streaming.H, tc.height)
			}
			if box.Y != second.Y+second.H || streaming.Y != box.Y+box.H || third.Y != streaming.Y+streaming.H {
				t.Errorf("mixed gaps=%g/%g/%g, want 0", box.Y-second.Y-second.H, streaming.Y-box.Y-box.H, third.Y-streaming.Y-streaming.H)
			}
			var actions []ui.Rect
			for _, n := range tt.AccessAll() {
				if n.Name == "Inspect" && first.Y <= n.Bounds.Center().Y && n.Bounds.Center().Y < second.Y+second.H {
					actions = append(actions, n.Bounds)
				}
			}
			if len(actions) != 2 || actions[0].Y+actions[0].H > actions[1].Y {
				t.Fatalf("overlapping or missing Inspect targets: %v", actions)
			}
			if tc.touch {
				for _, action := range actions {
					if action.W != 44 || action.H != tc.height {
						t.Errorf("Inspect target=%v, want 44×%g", action, tc.height)
					}
				}
			}
			if tc.density == 0 {
				tap := func(p ui.Point) {
					if tc.touch {
						tt.FingerDown(p)
						tt.FingerUp(p)
					} else {
						tt.ClickAt(p)
					}
					tt.Advance(time.Second)
				}
				tap(ui.Point{X: first.Center().X, Y: first.Y + first.H - 1})
				if (tc.touch && tab.itemExpanded["tool-0"]) || (!tc.touch && !tab.itemExpanded["tool-0"]) || !tt.HasText(d.t("full.arguments")) {
					t.Fatalf("left edge tap did not expand true tool details: %v", tt.Texts())
				}
				if tc.touch {
					tt.Key(0, ui.KeyEscape)
					tt.Advance(time.Second)
					if after := find("Run ls second-folder"); after != second {
						t.Fatalf("关闭后第二行从 %v 移到了 %v", second, after)
					}
				} else {
					tap(find("Run ls first-folder").Center())
				}
				tap(ui.Point{X: box.Center().X, Y: box.Y + 1})
				if !tt.HasText("Checking output") {
					t.Fatalf("upper edge tap did not expand reasoning: %v", tt.Texts())
				}
				if tc.touch {
					tt.Key(0, ui.KeyEscape)
					tt.Advance(time.Second)
				} else {
					tap(find("Thinking complete").Center())
				}
				tap(ui.Point{X: actions[1].Center().X, Y: actions[1].Y + 1})
				if tab.inspectedItem != "4" {
					t.Errorf("right edge tap inspected item %q instead of the second tool", tab.inspectedItem)
				}
			}
		})
	}
}

// TestProcessDetailsReading 检查手机详情独立于消息行，桌面仍在原位展开。
func TestProcessDetailsReading(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name  string
		touch bool
		width float32
	}{{"desktop", false, 960}, {"mobile", true, 390}} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = &tc.touch
			d.preferences.Language = "en"
			d.preferences.Workspace.Right.Open = false
			d.preferences.ProcessAggregation.Reasoning = false
			openIdleConversation(d, "turn")
			tab := d.getSelectedSessionTab()
			thought := viewItem{Item: &defs.Item{ID: "thought", Kind: defs.ItemReasoning, TurnID: "turn", Reasoning: &defs.Reasoning{Summary: []string{"Reviewing the process"}}}, Streaming: true}
			tab.items = append(tab.items, thought)
			for i := 1; i <= 80; i++ {
				message := fingerMessage(i)
				tab.items = append(tab.items, viewItem{Item: message.Item, Ordinal: message.Ordinal})
			}
			tt := ui.NewTester(d.view, tc.width, 844)
			defer tt.Close()
			tt.Advance(time.Second)
			tab.messageList.ScrollTo(0, s.Start)
			tt.Advance(time.Second)
			before, _ := tt.Find("entry 01")
			if err := tt.Click(d.t("reasoning.thinking")); err != nil {
				t.Fatal(err)
			}
			tt.Advance(time.Second)
			if !tt.HasText("Reviewing the process") {
				t.Fatal(tt.Texts())
			}
			after, _ := tt.Find("entry 01")
			if tc.touch != (before == after) || tt.HasText(d.t("process.open.details")) != tc.touch {
				t.Fatalf("下方消息位置 %v → %v，完整画面 %q", before, after, tt.Texts())
			}
			if !tc.touch {
				return
			}
			// 1. 滚走原行后，详情仍读取正在生成的思考。
			tab.messageList.ScrollToEnd()
			tt.Advance(time.Second)
			if _, visible := tt.Find("entry 01"); visible {
				t.Fatal("滚到末尾后第一行仍可见")
			}
			thought.Item.Reasoning.Summary = []string{"The process is now verified"}
			thought.revision++
			tab.items[0] = thought
			tab.itemsChanged.Notify()
			tt.Advance(time.Second)
			if !tt.HasText("The process is now verified") {
				t.Fatal(tt.Texts())
			}
			first, last := tab.messageList.Visible()
			tt.Key(0, ui.KeyEscape)
			tt.Advance(time.Second)
			if a, b := tab.messageList.Visible(); first != a || last != b || tt.HasText(d.t("process.open.details")) {
				t.Fatalf("关闭前后可见行 %d–%d → %d–%d，画面 %q", first, last, a, b, tt.Texts())
			}
			// 2. 离开并回到会话不恢复已打开的详情。
			tab.messageList.ScrollTo(0, s.Start)
			tt.Advance(time.Second)
			if err := tt.Click(d.t("reasoning.thinking")); err != nil {
				t.Fatal(err)
			}
			workspace := d.workspace
			d.workspace = newDesktopConversation(readingTarget{server: d.serverConnection}, defs.Conversation{})
			d.navigationChanged.Notify()
			tt.Advance(time.Second)
			d.workspace = workspace
			d.navigationChanged.Notify()
			tt.Advance(time.Second)
			if tt.HasText(d.t("process.open.details")) {
				t.Fatal("回到会话后详情自行打开", tt.Texts())
			}
		})
	}
}

// TestProcessDetailsGuide 检查过程组展开后的引导线和缩进，桌面思考正文按原位显示。
func TestProcessDetailsGuide(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name         string
		group, touch bool
	}{
		{"desktop group", true, false}, {"desktop reasoning", false, false},
		{"touch group", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = &tc.touch
			tab := d.getSelectedSessionTab()
			const body = "Reading the requirements"
			view := viewItem{Item: &defs.Item{ID: "reasoning", Kind: defs.ItemReasoning, TurnID: "turn", Reasoning: &defs.Reasoning{Status: defs.ReasoningCompleted, Content: []string{body}}}}
			group := messageRow{Index: 0, Key: "reasoning", ProcessGroupIndexes: []int{0}, members: []viewItem{view}}
			title, child := d.t("reasoning.completed"), body
			if tc.group {
				title, child = fmt.Sprintf(d.t("process.reasoning_one"), 1), title
			}
			const left = 16
			guide := color.RGBA{R: 103, G: 140, B: 160, A: 255}
			var theme kit.Theme
			tt := ui.NewTester(func() {
				d.applyAppearance()
				theme = kit.GetTheme()
				theme.Colors.BorderVariant = s.Hex("#678ca0")
				kit.ApplyTheme(theme)
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12, left), s.Background(theme.Colors.Canvas)).Children(func() {
					if tc.group {
						d.processGroupView(tab, replyRow{}, func() messageRow { return group }, func() []viewItem { return group.members }, func() map[string]*defs.ToolResult { return nil }, func() float32 { return 360 })
						return
					}
					d.reasoningLine(tab, func() viewItem { return view }, "reasoning")
				})
			}, 390, 240)
			defer tt.Close()
			if err := tt.Click(title); err != nil {
				t.Fatal(err, tt.Texts())
			}
			tt.Advance(time.Second)
			detail, ok := tt.Find(child)
			if !ok || detail.Empty() {
				t.Fatal("详情未展开", tt.Texts())
			}
			x, y := int(left+theme.RowIcons().Slot/2), int(detail.Center().Y)
			frame := tt.Image()
			if shown := frame.RGBAAt(x, y) == guide; shown != tc.group {
				t.Errorf("详情引导线可见=%t，期望 %t", shown, tc.group)
			}
			if tc.group && detail.X <= float32(x) || !tc.group && detail.X != left {
				t.Errorf("详情左边=%v，引导线横坐标=%d，外框左边=%d", detail.X, x, left)
			}
			if tc.group {
				header, headerOK := tt.AccessNamed(title)
				member, memberOK := tt.AccessNamed(child)
				if gap := member.Bounds.Y - header.Bounds.Y - header.Bounds.H; !headerOK || !memberOK || gap != theme.Space(2) {
					t.Errorf("组头到首项的留白=%v，期望仅有 Kit 的 %v", gap, theme.Space(2))
				}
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
		rows, results := buildMessageRows(items, nil, processAggregation{Reasoning: true}, false)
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
