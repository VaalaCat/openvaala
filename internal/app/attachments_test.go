package app

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"testing"
	"time"

	kit "github.com/VaalaCat/mygo-kit"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/pkg/defs"
)

// TestAttachmentImageLoad 检查首次打开历史消息或恢复草稿时，附件会自动显示解码后的图片。
func TestAttachmentImageLoad(t *testing.T) {
	ui.TakeTurn(t)
	// 1. 使用未放入缓存的纯色图片，直接核对缩略图中心的颜色。
	ink := color.RGBA{27, 183, 97, 255}
	picture := image.NewRGBA(image.Rect(0, 0, 32, 32))
	draw.Draw(picture, picture.Bounds(), image.NewUniform(ink), image.Point{}, draw.Src)
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, picture); err != nil {
		t.Fatal(err)
	}
	source := "data:image/png;base64," + base64.StdEncoding.EncodeToString(encoded.Bytes())
	for _, tc := range []struct {
		name         string
		draft, touch bool
		size         float32
	}{{"message", false, true, kit.AttachmentThumbnailSize}, {"desktop draft", true, false, 40}, {"touch draft", true, true, 56}} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = &tc.touch
			window := &testUpdateWindow{updates: make(chan func(), 1)}
			d.window = window
			tab := d.getSelectedSessionTab()
			parts := []*defs.Content{{Image: &defs.ImageContent{Alt: "photo.png", DataURL: source}}}
			tester := ui.NewTester(func() {
				d.applyAppearance()
				if tc.draft {
					d.attachmentsView(tab, &conversationDraft{Content: parts})
				} else {
					d.attachmentStrip(tab, parts)
				}
			}, 390, 160)
			defer tester.Close()
			// 2. 仅派发图片完成事件，不修改消息或草稿。
			d.tasks.Wait()
			window.dispatch()
			tester.Advance(300 * time.Millisecond)
			r, ok := tester.Find("photo.png")
			if !ok || r.W != tc.size || r.H != tc.size {
				t.Fatalf("thumbnail bounds = %v, found = %v", r, ok)
			}
			if got := tester.Image().RGBAAt(int(r.Center().X), int(r.Center().Y)); got != ink {
				t.Fatalf("thumbnail pixel = %v, want %v", got, ink)
			}
		})
	}
}

// TestAttachmentCardCorners 检查图片和文件卡片随样式切换。
func TestAttachmentCardCorners(t *testing.T) {
	ui.TakeTurn(t)
	for _, tt := range []struct {
		style, palette string
		rounded        bool
	}{{"workbench", "one", true}, {"sharp", "one", false}, {"floating", "neutral", true}} {
		t.Run(tt.style+"/"+tt.palette, func(t *testing.T) {
			theme, _ := kit.BuildTheme(tt.style, tt.palette, false)
			d := testDesktop()
			const thumbnailURL = "https://example.test/thumbnail.png"
			d.images[imageResourceKey{url: thumbnailURL}] = &imageResource{Source: ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 40, 40)))}
			parts := []*defs.Content{{Image: &defs.ImageContent{Alt: "Screenshot", DataURL: thumbnailURL}}, {File: &defs.FileRef{Name: "report.md"}}}
			tester := ui.NewTester(func() {
				kit.ApplyTheme(theme)
				ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16), s.Gap(8), s.Background(theme.Colors.Panel)).Children(func() {
					for _, part := range parts {
						d.attachmentCard(d.getSelectedSessionTab(), part, nil, nil)
					}
				})
			}, 320, 80)
			for _, label := range []string{"Screenshot", "report.md"} {
				bounds, found := tester.Find(label)
				if !found {
					t.Fatalf("missing attachment %q", label)
				}
				want := float32(kit.AttachmentThumbnailSize)
				if label == "report.md" {
					want = 40
				}
				if bounds.H != want {
					t.Fatal(label, bounds)
				}
			}
		})
	}
}
