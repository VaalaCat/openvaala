package desktop

import (
	"embed"
	"time"

	"github.com/VaalaCat/mygo-kit"
	"github.com/egoist/mygo/ui"
)

//go:embed fonts/NotoSerif.ttf fonts/NotoSerif-OFL.txt
var fonts embed.FS

const (
	defaultStyle      = "workbench"
	defaultPalette    = "one"
	sidebarRowHeight  = 48 // 侧栏对话行：标题与说明两行
	itemFadeDuration  = 160 * time.Millisecond
	panelFadeDuration = 120 * time.Millisecond
	// conversationColumnWidth 是消息列与输入框内容的最大宽度，在中间区水平居中。
	conversationColumnWidth = 800
	// settingInputWidth 是设置行右侧输入框的宽度。
	settingInputWidth = 280
)

// registerFonts 注册 Zed 界面与代码字体，以及可选的 Noto Serif 正文字体。
func registerFonts() error {
	// 1. 先注册组件库内置的 IBM Plex Sans 与 Lilex。
	if err := kit.RegisterFonts(); err != nil {
		return err
	}
	// 2. 再注册设置里可选的衬线正文字体。
	data, err := fonts.ReadFile("fonts/NotoSerif.ttf")
	if err != nil {
		return err
	}
	return ui.RegisterFont(data, "Noto Serif")
}

// applyAppearance 将桌面外观偏好映射到通用工作台主题。
func (d *Desktop) applyAppearance(c *ui.Context) {
	// 1. 从本帧的系统主题和用户设置确定明暗。
	dark := c.Theme().Dark
	if d.preferences.Theme != "system" {
		dark = d.preferences.Theme == "dark"
	}
	// 2. 组合外观样式和配色，叠加正文字体并应用到窗口。
	t, found := kit.BuildTheme(d.preferences.Style, d.preferences.Palette, dark)
	if !found {
		t, _ = kit.BuildTheme(defaultStyle, defaultPalette, dark)
	}
	if d.preferences.BodyFont != "" {
		t.Typography.Font = d.preferences.BodyFont
	}
	kit.ApplyTheme(c, t)
	t.TextRole(c.Root(), kit.TextUI)
}
