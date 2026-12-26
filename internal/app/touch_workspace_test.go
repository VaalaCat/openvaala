package app

import (
	"testing"

	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/defs"
)

// TestTouchSettingsServerStatus 检查普通设置和有草稿的设置都能打开断连入口。
func TestTouchSettingsServerStatus(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name  string
		draft bool
		width float32
	}{{"regular settings", false, 390}, {"settings with unsaved draft", true, 320}} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.page, d.preferences.Language = "providers", "en"
			d.mobilePlatform = new(true)
			if tc.draft {
				d.providerDraft = providerToDraft(defs.ProviderConfig{ID: "unsaved", BaseURL: "https://example.test"})
			}
			serversOpen := ui.NewSignal(false)
			view := ui.NewTester(func() {
				d.applyAppearance()
				d.touchWorkspaceHeader("", ui.NewSignal(false), ui.NewSignal(false), serversOpen)
			}, tc.width, 820)
			defer view.Close()
			label := d.t("server.switch.menu")
			for _, state := range []runtimeclient.ConnectionState{runtimeclient.ConnectionConnected, runtimeclient.ConnectionReconnecting} {
				d.connectionState = state
				d.connectionChanged.Notify()
				view.Frame()
				if view.HasText(label) != (state == runtimeclient.ConnectionReconnecting) {
					t.Fatalf("wrong server entry for %v: %q", state, view.Texts())
				}
				if tc.draft && (!view.HasText(d.t("save")) || !view.HasText(d.t("revert"))) {
					t.Fatalf("server entry replaced draft actions: %q", view.Texts())
				}
			}
			if err := view.Click(label); err != nil {
				t.Fatal(err)
			}
			if !serversOpen.Peek() {
				t.Fatal("settings status button did not open the server menu")
			}
		})
	}
}
