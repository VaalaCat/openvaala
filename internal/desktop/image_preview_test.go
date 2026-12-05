package desktop

import (
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/egoist/mygo/ui"
)

// TestConversationImagePreview 从真实消息缩略图验证导航、边界和原生绘制。
func TestConversationImagePreview(t *testing.T) {
	if err := registerFonts(); err != nil {
		t.Fatal(err)
	}
	d := testDesktop()
	d.preferences.Language = "en"
	user := &defs.ImageContent{DataURL: "data:image/png;base64,user", Alt: "User attachment"}
	tool := &defs.ImageContent{DataURL: "data:image/png;base64,tool", Alt: "Tool result"}
	const reply = "https://example.test/agent.png"
	for i, source := range []string{user.DataURL, tool.DataURL, reply} {
		bitmap := image.NewRGBA(image.Rect(0, 0, 680, 380))
		ink := []color.RGBA{{43, 97, 123, 255}, {24, 83, 68, 255}, {105, 75, 122, 255}}[i]
		draw.Draw(bitmap, bitmap.Bounds(), image.NewUniform(ink), image.Point{}, draw.Src)
		draw.Draw(bitmap, image.Rect(64, 64, 616, 316), image.NewUniform(color.RGBA{245, 205, 127, 255}), image.Point{}, draw.Src)
		draw.Draw(bitmap, image.Rect(80, 80, 600, 300), image.NewUniform(ink), image.Point{}, draw.Src)
		d.images[source] = &imageResource{Source: ui.NewBitmap(bitmap)}
	}
	d.getSelectedSessionTab().items = []viewItem{
		{Item: &defs.Item{ID: "user", TurnID: "turn", Kind: defs.ItemMessage, Message: &defs.Message{From: &defs.Address{Kind: defs.IdentityUser}, Content: []*defs.Content{{Image: user}}}}},
		{Item: &defs.Item{ID: "tool", TurnID: "turn", Kind: defs.ItemToolCall, ToolCall: &defs.ToolCall{CallID: "read", Name: "read_file"}}},
		{Item: &defs.Item{ID: "reply", TurnID: "turn", ModelCallID: "model", Kind: defs.ItemMessage, Message: &defs.Message{Content: []*defs.Content{{Text: &defs.TextContent{Text: "![Agent reply](" + reply + ")"}}}}}},
		{Item: &defs.Item{ID: "result", TurnID: "turn", Kind: defs.ItemToolResult, ToolResult: &defs.ToolResult{CallID: "read", Images: []*defs.ImageContent{tool}}}},
	}
	tester := ui.NewTester(func(c *ui.Context) {
		d.applyAppearance(c)
		ui.Column(c).Fill().Children(func() { d.itemsView(d.getSelectedSessionTab(), c) })
		d.imagePreviewView(c)
	}, 1080, 800)
	tester.SetLocale("en")
	tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	for _, step := range []struct {
		click, position, title, screenshot string
		key                                ui.Key
	}{
		{click: user.Alt, position: "1 / 3", title: user.Alt, screenshot: "native-first"},
		{key: ui.KeyLeft, position: "1 / 3", title: user.Alt},
		{click: "Next image", position: "2 / 3", title: tool.Alt, screenshot: "native-middle"},
		{key: ui.KeyRight, position: "3 / 3", title: "Agent reply"},
		{key: ui.KeyRight, position: "3 / 3", title: "Agent reply"},
		{click: "Previous image", position: "2 / 3", title: tool.Alt},
	} {
		if step.click != "" {
			if err := tester.Click(step.click); err != nil {
				t.Fatal(err)
			}
		} else {
			tester.Key(0, step.key)
		}
		if !tester.HasText(step.position) || !tester.HasText(step.title) {
			t.Fatalf("expected %q %q, got %q", step.position, step.title, tester.Texts())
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
	if tester.HasText("2 / 3") || !tester.Focused(user.Alt) {
		t.Fatalf("expected viewer closed and focus restored, got %q", tester.Texts())
	}
}
