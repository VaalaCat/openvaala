package app

import (
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	kit "github.com/VaalaCat/mygo-kit"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/pkg/defs"
)

// TestConversationImagePreview 从真实消息缩略图验证导航、边界和原生绘制。
func TestConversationImagePreview(t *testing.T) {
	ui.TakeTurn(t)
	if err := registerFonts(); err != nil {
		t.Fatal(err)
	}
	d := testDesktop()
	d.preferences.Language = "en"
	tab := d.getSelectedSessionTab()
	tab.workspace.record = defs.Conversation{ID: "conversation", RootSessionID: "root"}
	tab.sessionID = "root"
	user := &defs.ImageContent{DataURL: "data:image/png;base64,user", Alt: "User attachment"}
	tool := &defs.ImageContent{DataURL: "data:image/png;base64,tool", Alt: "Tool result"}
	const reply = "./agent.png"
	for i, source := range []string{user.DataURL, tool.DataURL, reply} {
		bitmap := image.NewRGBA(image.Rect(0, 0, 680, 380))
		ink := []color.RGBA{{43, 97, 123, 255}, {24, 83, 68, 255}, {105, 75, 122, 255}}[i]
		draw.Draw(bitmap, bitmap.Bounds(), image.NewUniform(ink), image.Point{}, draw.Src)
		draw.Draw(bitmap, image.Rect(64, 64, 616, 316), image.NewUniform(color.RGBA{245, 205, 127, 255}), image.Point{}, draw.Src)
		draw.Draw(bitmap, image.Rect(80, 80, 600, 300), image.NewUniform(ink), image.Point{}, draw.Src)
		key, err := getImageResourceKey(tab, source)
		if err != nil {
			t.Fatal(err)
		}
		d.images[key] = &imageResource{Source: ui.NewBitmap(bitmap)}
	}
	tab.items = []viewItem{
		{Item: &defs.Item{ID: "user", TurnID: "turn", Kind: defs.ItemMessage, Message: &defs.Message{From: &defs.Address{Kind: defs.IdentityUser}, Content: []*defs.Content{{Image: user}}}}},
		{Item: &defs.Item{ID: "tool", TurnID: "turn", Kind: defs.ItemToolCall, ToolCall: &defs.ToolCall{CallID: "read", Name: "read_file"}}},
		{Item: &defs.Item{ID: "reply", TurnID: "turn", ModelCallID: "model", Kind: defs.ItemMessage, Message: &defs.Message{Content: []*defs.Content{{Text: &defs.TextContent{Text: "![Agent reply](" + reply + ")"}}}}}},
		{Item: &defs.Item{ID: "result", TurnID: "turn", Kind: defs.ItemToolResult, ToolResult: &defs.ToolResult{CallID: "read", Images: []*defs.ImageContent{tool}}}},
	}
	tester := ui.NewTester(func() {
		d.applyAppearance()
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			tab := d.getSelectedSessionTab()
			d.itemsView(tab, nil)
			d.composerView(tab, nil)
		})
		d.imagePreviewView()
	}, 1080, 800)
	tester.SetLocale("en")
	tab.messageList.ScrollTo(0, s.Start)
	tester.Frame()
	tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	for _, step := range []struct {
		click, position, title, screenshot string
		key                                ui.Key
		mode                               int
	}{
		{click: user.Alt, position: "1 / 3", title: user.Alt},
		{click: "Fit to window", position: "1 / 3", title: user.Alt, screenshot: "openvaala-desktop-preview-1"},
		{key: ui.KeyRight, position: "2 / 3", title: tool.Alt, screenshot: "openvaala-desktop-preview-2"},
		{key: ui.KeyLeft, position: "1 / 3", title: user.Alt},
		{key: ui.KeyLeft, position: "1 / 3", title: user.Alt},
		{click: "Next image", position: "2 / 3", title: tool.Alt},
		{click: "Original size", position: "2 / 3", title: tool.Alt, mode: kit.ImageManual},
		{key: ui.KeyRight, position: "3 / 3", title: "Agent reply", mode: kit.ImageManual},
		{key: ui.KeyRight, position: "3 / 3", title: "Agent reply", mode: kit.ImageManual},
		{key: ui.KeyLeft, position: "2 / 3", title: tool.Alt, mode: kit.ImageManual},
		{click: "Previous image", position: "1 / 3", title: user.Alt, mode: kit.ImageManual},
	} {
		if step.click != "" {
			if err := tester.Click(step.click); err != nil {
				t.Fatal(err)
			}
		} else {
			tester.Key(0, step.key)
		}
		if !tester.HasText(step.position) || !tester.HasText(step.title) || d.imagePreviewState.Mode.Peek() != step.mode {
			t.Fatalf("expected %q %q at mode %d, got mode %d and %q", step.position, step.title, step.mode, d.imagePreviewState.Mode.Peek(), tester.Texts())
		}
		if dir := os.Getenv("OPENVAALA_DESKTOP_TEST_CAPTURE"); dir != "" && step.screenshot != "" {
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			file, err := os.Create(filepath.Join(dir, step.screenshot+".png"))
			if err != nil {
				t.Fatal(err)
			}
			err = png.Encode(file, tester.Image())
			_ = file.Close()
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	tester.Key(0, ui.KeyEscape)
	if tester.HasText("1 / 3") || !tester.Focused(user.Alt) {
		t.Fatalf("expected viewer closed and focus restored, got %q", tester.Texts())
	}
	// 2. 关闭弹窗后左右键回到输入框，按光标位置插入文字。
	if err := tester.Click(d.t("message")); err != nil {
		t.Fatal(err)
	}
	tester.Type("ac")
	tester.Key(0, ui.KeyLeft)
	tester.Type("b")
	tester.Key(0, ui.KeyRight)
	tester.Type("d")
	if draft := d.getSelectedSessionTab().composer.draft; draft == nil || draftText(draft.Content) != "abcd" || d.imagePreviewOpen {
		t.Fatalf("arrows did not move the composer cursor: %q", tester.Texts())
	}
}

// TestMobileConversationImageMotion 验证触控预览从真实缩略图飞出，跟手平移并归位。
func TestMobileConversationImageMotion(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name   string
		action func(*ui.Tester, ui.Point, func(string))
	}{
		{"page", func(tt *ui.Tester, at ui.Point, frame func(string)) {
			tt.Touch(1, ui.TouchBegan, at)
			at.X -= 175
			tt.Touch(1, ui.TouchMoved, at)
			frame("page-drag")
			tt.Touch(1, ui.TouchEnded, at)
			tt.Advance(350 * time.Millisecond)
		}},
		{"page-close", func(tt *ui.Tester, at ui.Point, frame func(string)) {
			tt.Touch(1, ui.TouchBegan, at)
			at.X -= 175
			tt.Touch(1, ui.TouchMoved, at)
			tt.Touch(1, ui.TouchEnded, at)
			tt.Key(0, ui.KeyEscape)
			frame("page-drag")
			tt.Advance(260 * time.Millisecond)
			frame("return-next-page")
		}},
		{"tap-during-return", func(tt *ui.Tester, at ui.Point, frame func(string)) {
			tt.Touch(1, ui.TouchBegan, at)
			moved := ui.Point{X: at.X, Y: at.Y + 80}
			tt.Touch(1, ui.TouchMoved, moved)
			tt.Touch(1, ui.TouchCanceled, moved)
			tt.Touch(1, ui.TouchBegan, at)
			tt.Touch(1, ui.TouchEnded, at)
			tt.Advance(450 * time.Millisecond)
			frame("tap-returned")
		}},
		{"fit-during-return", func(tt *ui.Tester, at ui.Point, frame func(string)) {
			tt.Touch(1, ui.TouchBegan, at)
			moved := ui.Point{X: at.X - 72, Y: at.Y}
			tt.Touch(1, ui.TouchMoved, moved)
			tt.Touch(1, ui.TouchCanceled, moved)
			if err := tt.Click("Fit to window"); err != nil {
				t.Error(err)
			}
			tt.Advance(300 * time.Millisecond)
			frame("tap-returned")
		}},
		{"double-tap-during-return", func(tt *ui.Tester, at ui.Point, frame func(string)) {
			tt.Touch(1, ui.TouchBegan, at)
			moved := ui.Point{X: at.X, Y: at.Y + 80}
			tt.Touch(1, ui.TouchMoved, moved)
			tt.Touch(1, ui.TouchCanceled, moved)
			for range 2 {
				tt.Touch(1, ui.TouchBegan, at)
				tt.Touch(1, ui.TouchEnded, at)
			}
			tt.Advance(300 * time.Millisecond)
			frame("double-tap-returned")
		}},
		{"dismiss", func(tt *ui.Tester, at ui.Point, frame func(string)) {
			tt.Touch(1, ui.TouchBegan, at)
			at.Y += 190
			tt.Touch(1, ui.TouchMoved, at)
			frame("dismiss-drag")
			tt.Touch(1, ui.TouchEnded, at)
			tt.Advance(65 * time.Millisecond)
			frame("dismiss-return")
		}},
		{"zoom", func(tt *ui.Tester, at ui.Point, frame func(string)) {
			a, b := ui.Point{X: at.X - 24, Y: at.Y}, ui.Point{X: at.X + 24, Y: at.Y}
			tt.Touch(1, ui.TouchBegan, a)
			tt.Touch(2, ui.TouchBegan, b)
			tt.Touch(1, ui.TouchEnded, a)
			tt.Touch(2, ui.TouchEnded, b)
			tt.Advance(300 * time.Millisecond)
			frame("zoomed")
			tt.Touch(1, ui.TouchBegan, at)
			at.Y += 50
			tt.Touch(1, ui.TouchMoved, at)
			frame("zoom-edge-drag")
			tt.Touch(1, ui.TouchCanceled, at)
			tt.Advance(400 * time.Millisecond)
			frame("zoom-edge-cancel")
		}},
		{"pinch-after-drag", func(tt *ui.Tester, at ui.Point, frame func(string)) {
			tt.Touch(1, ui.TouchBegan, at)
			a, b := ui.Point{X: at.X - 72, Y: at.Y + 50}, ui.Point{X: at.X + 40, Y: at.Y + 50}
			tt.Touch(1, ui.TouchMoved, a)
			tt.Touch(2, ui.TouchBegan, b)
			b.X += 40
			tt.Touch(2, ui.TouchMoved, b)
			tt.Advance(280 * time.Millisecond)
			b.X += 80
			tt.Touch(2, ui.TouchMoved, b)
			tt.Touch(2, ui.TouchEnded, b)
			frame("pinch-zoom")
			a.X += 38
			tt.Touch(1, ui.TouchMoved, a)
			tt.Touch(1, ui.TouchEnded, a)
			frame("pinch-pan")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(true)
			d.preferences.Language = "en"
			if tc.name == "zoom" {
				d.preferences.Theme = "dark"
			}
			tab := d.getSelectedSessionTab()
			images := []*defs.ImageContent{{DataURL: "data:image/png;base64,one", Alt: "First mobile photo"}, {DataURL: "data:image/png;base64,two", Alt: "Second mobile photo"}}
			first, second := color.RGBA{215, 69, 53, 255}, color.RGBA{37, 176, 91, 255}
			for i, photo := range images {
				bitmap := image.NewRGBA(image.Rect(0, 0, 480, 240))
				draw.Draw(bitmap, bitmap.Bounds(), image.NewUniform([]color.RGBA{first, second}[i]), image.Point{}, draw.Src)
				// 非方原图上的白底方形和深色标记可看出裁切与拉伸。
				draw.Draw(bitmap, image.Rect(150, 30, 330, 210), image.NewUniform(color.White), image.Point{}, draw.Src)
				draw.Draw(bitmap, image.Rect(174, 70, 220, 169), image.NewUniform(color.RGBA{26, 37, 49, 255}), image.Point{}, draw.Src)
				draw.Draw(bitmap, image.Rect(235, 68, 303, 94), image.NewUniform(color.RGBA{42, 103, 220, 255}), image.Point{}, draw.Src)
				draw.Draw(bitmap, image.Rect(235, 117, 282, 142), image.NewUniform(color.RGBA{42, 103, 220, 255}), image.Point{}, draw.Src)
				key, err := getImageResourceKey(tab, photo.DataURL)
				if err != nil {
					t.Fatal(err)
				}
				d.images[key] = &imageResource{Source: ui.NewBitmap(bitmap)}
			}
			const width, height = 390, 700
			tab.items = []viewItem{{Item: &defs.Item{ID: "message", Kind: defs.ItemMessage, Message: &defs.Message{From: &defs.Address{Kind: defs.IdentityUser}, Content: []*defs.Content{{Image: images[0]}, {Image: images[1]}}}}}}
			listMount := ui.NewSignal(0)
			tt := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(14), s.Background(s.RGB(240, 240, 240))).Children(func() {
					ui.DynamicOn(listMount.Get, func(int) { d.itemsView(tab, nil) })
				})
				d.imagePreviewView()
			}, width, height)
			defer tt.Close()
			tt.SetLocale("en")
			tab.messageList.ScrollTo(0, s.Start)
			tt.Advance(400 * time.Millisecond)
			thumb, ok := tt.Find(images[0].Alt)
			if !ok || thumb.Empty() {
				t.Fatal("missing thumbnail", thumb, tt.Texts())
			}
			atThumb := image.Pt(int(thumb.Center().X), int(thumb.Center().Y))
			before := tt.Image().RGBAAt(atThumb.X, atThumb.Y)
			capture := func(name string) {
				t.Helper()
				if dir := os.Getenv("OPENVAALA_DESKTOP_TEST_CAPTURE"); dir != "" {
					if err := os.MkdirAll(dir, 0700); err != nil {
						t.Fatal(err)
					}
					file, err := os.Create(filepath.Join(dir, "native-mobile-preview-"+name+".png"))
					if err != nil {
						t.Fatal(err)
					}
					defer file.Close()
					if err = png.Encode(file, tt.Image()); err != nil {
						t.Fatal(err)
					}
				}
			}
			ink := func(c color.RGBA) image.Rectangle {
				frame := tt.Image()
				var bounds image.Rectangle
				for y := 0; y < height; y++ {
					for x := 0; x < width; x++ {
						if frame.RGBAAt(x, y) == c {
							bounds = bounds.Union(image.Rect(x, y, x+1, y+1))
						}
					}
				}
				return bounds
			}
			tt.FingerDown(thumb.Center())
			tt.FingerUp(thumb.Center())
			tt.Advance(75 * time.Millisecond)
			opens := ink(first)
			if opens.Dx() <= int(thumb.W) || opens.Dx() >= width || !d.imagePreviewOpen {
				t.Fatalf("opening is not between thumbnail and fit: %v from %v open=%v: %q", opens, thumb, d.imagePreviewOpen, tt.Texts())
			}
			if tc.name == "page" {
				capture("opening")
			}
			tt.Advance(400 * time.Millisecond)
			fit := ink(first)
			if fit.Dx() < width-3 {
				t.Fatalf("missing fitted image: %v", fit)
			}
			closeButton, ok := tt.AccessByRole(ui.RoleButton, "Close")
			if !ok || closeButton.Bounds.Empty() {
				t.Fatal("missing close action")
			}
			control := tt.Image()
			var contrast bool
			for y := int(closeButton.Bounds.Y); y < int(closeButton.Bounds.Y+closeButton.Bounds.H); y++ {
				for x := int(closeButton.Bounds.X); x < int(closeButton.Bounds.X+closeButton.Bounds.W); x++ {
					contrast = contrast || control.RGBAAt(x, y).R > 220
				}
			}
			if !contrast {
				t.Fatal("close icon is not readable on black")
			}
			capture(tc.name + "-fit")
			if tc.name == "dismiss" {
				// 重建消息列表；新挂载的缩略图应继承该图片的隐藏状态。
				listMount.Set(1)
				tt.Advance(400 * time.Millisecond)
				tab.messageList.ScrollTo(0, s.Start)
				tt.Frame()
			}
			at := ui.Point{X: width / 2, Y: height / 2}
			var beforePan image.Rectangle
			tc.action(tt, at, func(name string) {
				capture(name)
				switch name {
				case "page-drag":
					if a, b := ink(first), ink(second); a.Empty() || b.Empty() || a.Max.X > b.Min.X {
						t.Fatalf("both neighboring pages must move side by side: %v %v", a, b)
					}
				case "dismiss-drag":
					if drag := ink(first); drag.Dx() != fit.Dx() || drag.Min.Y-fit.Min.Y < 160 || tt.Image().RGBAAt(0, 200).R < 70 {
						t.Fatalf("dismiss did not track finger and reveal backdrop: %v from %v", drag, fit)
					}
					if gone := tt.Image().RGBAAt(atThumb.X, atThumb.Y); gone.R != gone.G || gone == before {
						t.Fatalf("thumbnail should be blank during drag: got %v", gone)
					}
				case "dismiss-return":
					if closing := ink(first); !d.imagePreviewOpen || closing.Dx() >= fit.Dx() || closing.Dx() <= int(thumb.W) {
						t.Fatalf("close did not animate from the dragged pose: %v", closing)
					}
				case "zoomed":
					if zoomed := ink(first); zoomed.Dy() < 2*fit.Dy() {
						t.Fatalf("two finger tap did not zoom: %v from %v", zoomed, fit)
					}
				case "zoom-edge-cancel":
					if !d.imagePreviewOpen || tt.Image().RGBAAt(0, 100) != (color.RGBA{A: 255}) {
						t.Fatal("cancel did not restore black backdrop")
					}
				case "tap-returned":
					if ink(first) != fit || !d.imagePreviewOpen || tt.Image().RGBAAt(0, 100) != (color.RGBA{A: 255}) {
						t.Fatal("tap interrupted the spring-back")
					}
				case "double-tap-returned":
					if ink(first).Dy() < 2*fit.Dy() || !d.imagePreviewOpen || tt.Image().RGBAAt(0, 80) != (color.RGBA{A: 255}) {
						t.Fatal("double tap did not zoom and restore the black backdrop")
					}
				case "return-next-page":
					if d.imagePreviewIndex != 1 || !d.imagePreviewOpen || ink(second).Empty() || !ink(first).Empty() {
						t.Fatal("close interrupted the selected incoming page", tt.Texts())
					}
				case "pinch-zoom":
					beforePan = ink(color.RGBA{26, 37, 49, 255})
					if beforePan.Empty() || !tt.HasText("1 / 2") || tt.Image().RGBAAt(0, 100) != (color.RGBA{A: 255}) {
						t.Fatal("pinch should clear the page offset and preserve the selected page")
					}
				case "pinch-pan":
					if afterPan := ink(color.RGBA{26, 37, 49, 255}); afterPan.Empty() || afterPan.Min.X-beforePan.Min.X < 30 || !tt.HasText("1 / 2") {
						t.Fatalf("remaining finger did not pan: %v from %v", afterPan, beforePan)
					}
				}
			})
			if tc.name == "page" && (!tt.HasText("2 / 2") || ink(second).Dx() < width-3) {
				t.Fatal("swipe did not settle on the next photo", tt.Texts())
			}
			if tc.name == "dismiss" {
				tt.Advance(400 * time.Millisecond)
				if d.imagePreviewOpen {
					t.Fatal("preview remained open after return")
				}
				if after := tt.Image().RGBAAt(atThumb.X, atThumb.Y); before != after {
					t.Fatalf("thumbnail not restored: %v want %v", after, before)
				}
				capture("dismiss-restored")
			}
			if tc.name == "page-close" {
				tt.Advance(500 * time.Millisecond)
				if d.imagePreviewOpen {
					t.Fatal("close did not finish after page turn")
				}
			}
		})
	}
}
