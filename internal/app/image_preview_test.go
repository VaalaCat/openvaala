package app

import (
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"testing"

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
			d.composerView(tab)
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
