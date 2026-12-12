package desktop

import (
	"image"
	"testing"

	kit "github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/egoist/mygo/ui"
)

// TestAttachmentCardCorners 检查图片和文件卡片随样式切换。
func TestAttachmentCardCorners(t *testing.T) {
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
			tester := ui.NewTester(func(c *ui.Context) {
				kit.ApplyTheme(c, theme)
				ui.Row(c).Fill().Padding(16).Gap(8).Background(theme.Colors.Panel).Children(func() {
					for _, part := range parts {
						d.attachmentCard(d.getSelectedSessionTab(), c, part, nil, nil)
					}
				})
			}, 320, 80)
			for _, label := range []string{"Screenshot", "report.md"} {
				bounds, found := tester.Find(label)
				if !found {
					t.Fatalf("missing attachment %q", label)
				}
				assertSurfaceCorner(t, tester, bounds, tt.rounded)
			}
		})
	}
}
