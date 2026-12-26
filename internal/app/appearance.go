package app

import (
	"embed"

	"github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/mygo/ui"
)

//go:embed fonts/NotoSerif.ttf fonts/NotoSerif-OFL.txt
var fonts embed.FS

const (
	defaultStyle            = "workbench"
	defaultPalette          = "one"
	sidebarRowHeight        = 48 // 侧栏对话行：标题与说明两行
	desktopTerminalFontSize = 13
	touchTerminalFontSize   = 10
	// conversationColumnWidth 是消息列与输入框内容的最大宽度，在中间区水平居中。
	conversationColumnWidth = 800
	// settingInputWidth 是设置行右侧输入框的宽度。
	settingInputWidth = 280
)

// registerFonts 注册 Zed 界面与代码字体，以及可选的 Noto Serif 正文字体。
func registerFonts() error {
	// 1. 先注册组件库内置的 IBM Plex Sans 与 JetBrains Mono。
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

// themed 订阅桌面外观和系统明暗，切换时重新应用工作台主题。
func (d *Desktop) themed(content func()) {
	// 1. 切回跟随系统时先恢复系统的明暗选择。
	c := ui.Current()
	ui.DynamicOn(func() bool { d.appearanceChanged.Get(); return d.preferences.Theme == "system" }, func(system bool) {
		if system {
			c.SetThemes(nil, nil)
		}
		kit.Themed(func() kit.Theme { d.appearanceChanged.Get(); return d.getAppearance(c.Theme().Dark) }, func() {
			// 2. 保持当前明暗的原生颜色，另一种明暗由系统切换时重新生成。
			t := kit.GetTheme()
			if system {
				if t.Dark {
					c.SetThemes(ui.LightTheme(), c.Theme())
				} else {
					c.SetThemes(c.Theme(), ui.DarkTheme())
				}
			}
			t.TextRole(c.Root(), kit.TextUI)
			content()
		})
	})
}

// getAppearance 将桌面外观偏好映射到通用工作台主题。
func (d *Desktop) getAppearance(dark bool) kit.Theme {
	// 1. 从本帧的系统主题和用户设置确定明暗。
	if d.preferences.Theme != "system" {
		dark = d.preferences.Theme == "dark"
	}
	// 2. 组合外观样式和配色，叠加正文字体并应用到窗口。
	// 平台行为：窗口运行环境决定 Kit 的交互方式。
	touch := d.isTouchPlatform()
	terminal := d.preferences.TerminalFontSize
	if terminal == 0 {
		terminal = desktopTerminalFontSize
		if touch {
			terminal = touchTerminalFontSize
		}
	}
	opt := kit.ThemeOptions{Touch: touch, LineSpacing: d.preferences.LineSpacing, RowDensity: d.preferences.RowDensity, BodySize: float32(d.preferences.BodyFontSize), CodeSize: float32(d.preferences.CodeFontSize), TerminalSize: float32(terminal)}
	t, found := kit.BuildTheme(d.preferences.Style, d.preferences.Palette, dark, opt)
	if !found {
		t, _ = kit.BuildTheme(defaultStyle, defaultPalette, dark, opt)
	}
	if d.preferences.BodyFont != "" {
		t.Typography.Font = d.preferences.BodyFont
	}
	return t
}
