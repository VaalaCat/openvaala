package app

import (
	"testing"

	"github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/mygo/ui"
)

// TestApplyAppearance 检查系统明暗、用户明暗和字体覆盖在真实构建帧中生效。
func TestApplyAppearance(t *testing.T) {
	ui.TakeTurn(t)
	for _, tt := range []struct {
		name, style, palette, mode, font string
		wantStyle, wantPalette           string
		systemDark, wantDark             bool
	}{
		{"One Light", "workbench", "one", "system", "", "workbench", "one", false, false},
		{"One Dark", "workbench", "one", "system", "", "workbench", "one", true, true},
		{"custom font", "floating", "crimson", "light", "Noto Serif", "floating", "crimson", true, false},
		{"forced dark", "sharp", "stone", "dark", "", "sharp", "stone", false, true},
		{"unknown style", "future", "stone", "dark", "", "workbench", "one", false, true},
		{"unknown palette", "floating", "future", "dark", "", "workbench", "one", false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := Desktop{preferences: defaultPreferences()}
			d.preferences.Style, d.preferences.Palette, d.preferences.Theme, d.preferences.BodyFont = tt.style, tt.palette, tt.mode, tt.font
			var applied kit.Theme
			var native ui.Theme
			tester := ui.NewTester(func() {
				c := ui.Current()
				d.themed(func() { applied, native = kit.GetTheme(), *c.Theme() })
			}, 240, 160)
			tester.SetDark(tt.systemDark)
			assertTheme := func(dark bool) {
				t.Helper()
				want, found := kit.BuildTheme(tt.wantStyle, tt.wantPalette, dark, kit.ThemeOptions{TerminalSize: 13})
				if !found {
					t.Fatal("expected theme is missing")
				}
				if tt.font != "" {
					want.Typography.Font = tt.font
				}
				if applied != want || native.Dark != dark || native.Accent != want.Colors.Accent || native.Font != want.Typography.Font {
					t.Fatalf("applied theme: dark=%v accent=%v font=%q; expected dark=%v accent=%v font=%q", applied.Dark, native.Accent, native.Font, dark, want.Colors.Accent, want.Typography.Font)
				}
			}
			// 1. 应用选定的预设与明暗模式。
			assertTheme(tt.wantDark)
			// 2. 在同一窗口切回跟随系统，再模拟系统切换。
			d.preferences.Theme = "system"
			d.appearanceChanged.Notify()
			tester.Frame()
			assertTheme(tt.systemDark)
			tester.SetDark(!tt.systemDark)
			assertTheme(!tt.systemDark)
		})
	}
}

// applyAppearance 为单独测试的控件设置一次初始主题。
func (d *Desktop) applyAppearance() {
	// 1. 控件测试不挂载整个工作台。
	t := d.getAppearance(ui.Current().Theme().Dark)
	kit.ApplyTheme(t)
	t.TextRole(ui.Current().Root(), kit.TextUI)
}
