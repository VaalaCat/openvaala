package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/VaalaCat/mygo"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/config"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	worldpeer "github.com/VaalaCat/openvaala/pkg/world/peer"
	"github.com/VaalaCat/openvaala/pkg/worldprotocol"
)

type worldSettingsTestClient struct {
	runtimeclient.Client
	files *config.ConfigFiles
}

type worldSaveReplyClient struct {
	runtimeclient.Client
	err error
}

func (c *worldSaveReplyClient) SetWorldSettings(_ context.Context, _ runtimeprotocol.SetWorldParams) (runtimeprotocol.SetWorldResult, error) {
	return runtimeprotocol.SetWorldResult{Restarting: c.err == nil}, c.err
}

func TestWorldSaveReplyAfterNavigation(t *testing.T) {
	failure := errors.New("World write failed")
	for _, tc := range []struct {
		name                  string
		join                  bool
		err                   error
		leave                 func(*Desktop)
		wantInline, wantToast bool
	}{
		{name: "failure on the World page", err: failure, wantInline: true},
		{name: "failed save after leaving", err: failure, leave: func(d *Desktop) { d.navigate("general") }, wantToast: true},
		{name: "failed join after switching servers", join: true, err: failure, leave: func(d *Desktop) { d.installForegroundServer(&serverConnection{profileID: "other"}) }, wantToast: true},
		{name: "successful save after leaving", leave: func(d *Desktop) { d.navigate("general") }},
		{name: "failure after closing the App", err: failure, leave: func(d *Desktop) { d.closed = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.page = "world"
			w := &testUpdateWindow{updates: make(chan func(), 8)}
			d.window = w
			d.client = &worldSaveReplyClient{err: tc.err}
			d.worldDraft.WebURL, d.worldInviteCode = "https://submitted.test", "submitted code"
			d.saveWorldSettings(tc.join)
			d.tasks.Wait()
			if tc.leave != nil {
				tc.leave(d)
			}
			draft, invite, saved, saving := d.worldDraft.WebURL, d.worldInviteCode, d.worldSaved, d.worldSaving
			w.dispatch()
			if (d.worldError == failure) != tc.wantInline || d.worldRestarting || d.worldSaving != (d.closed && saving) {
				t.Fatalf("inline error=%v, saving=%t, restarting=%t", d.worldError, d.worldSaving, d.worldRestarting)
			}
			if d.worldDraft.WebURL != draft || d.worldInviteCode != invite || d.worldSaved != saved {
				t.Fatal("the reply changed the draft, saved settings, or invite code")
			}
			if tc.wantToast {
				if len(d.pendingToasts) != 1 || d.pendingToasts[0].Description != failure.Error() {
					t.Fatalf("want exactly one failure toast, got %+v", d.pendingToasts)
				}
			} else if len(d.pendingToasts) != 0 {
				t.Fatalf("unexpected toasts: %+v", d.pendingToasts)
			}
		})
	}
}

func (c *worldSettingsTestClient) SetWorldSettings(_ context.Context, p runtimeprotocol.SetWorldParams) (runtimeprotocol.SetWorldResult, error) {
	update, err := c.files.PrepareWorldSettings(p.Settings, false)
	if err == nil {
		err = c.files.SaveWorldSettings(update, nil, "")
	}
	return runtimeprotocol.SetWorldResult{Restarting: err == nil}, err
}

func TestWorldDesktopRemoteAccess(t *testing.T) {
	for _, tc := range []struct {
		server              bool
		initial, mode, want string
	}{
		{true, "off", "domain", "domain"},
		{true, "domain", "off", "off"},
		{true, "domain", "public", "public"},
		{false, "off", "domain", "off"},
		{false, "public", "off", "off"},
		{false, "off", "public", "public"},
	} {
		t.Run(fmt.Sprintf("server_%t_%s_to_%s", tc.server, tc.initial, tc.mode), func(t *testing.T) {
			home := t.TempDir()
			path := filepath.Join(home, "config.yaml")
			if err := os.WriteFile(path, []byte(fmt.Sprintf("world: {relay_mode: %s, server: {enabled: %t, domain: home.test, admin_token: example}}", tc.initial, tc.server)), 0600); err != nil {
				t.Fatal(err)
			}
			files := config.NewConfigFiles(&config.LoadConfigOpt{Path: path, Home: home})
			saved, err := files.GetWorldSettings()
			if err != nil {
				t.Fatal(err)
			}
			d := testDesktop()
			d.window = &mygo.Window{}
			d.preferences.Language = "zh-CN"
			d.client = &worldSettingsTestClient{files: files}
			d.page = "world"
			d.worldSaved = &runtimeprotocol.GetWorldResult{Settings: saved, Running: runtimeprotocol.WorldRunning{ServerEnabled: tc.server}}
			d.resetWorldDraft()
			ui.TakeTurn(t)
			tester := ui.NewTester(d.view, 1280, 1450)
			tester.SetLocale("zh-Hans")
			tester.Frame()
			if err := tester.Click(d.t("world.mode_" + tc.initial)); err != nil {
				t.Fatal(err)
			}
			for _, mode := range []string{"off", "domain", "public"} {
				if !tester.HasText(d.t("world.mode_" + mode)) {
					t.Fatalf("missing mode %s", mode)
				}
			}
			if err := tester.Click(d.t("world.mode_" + tc.mode)); err != nil {
				t.Fatal(err)
			}
			if tc.want != tc.initial {
				if err := tester.Click(d.t("world.save")); err != nil {
					t.Fatal(err)
				}
				if !tester.HasText(d.t("world.confirm")) {
					t.Fatal("missing restart confirmation")
				}
				tester.Key(0, ui.KeyEnter)
				d.tasks.Wait()
			} else if button, ok := tester.AccessByRole(ui.RoleButton, d.t("world.save")); !ok || !button.Disabled || tester.HasText(d.t("revert")) {
				t.Fatal("clean World draft should offer only disabled Save and restart")
			}
			got, err := files.GetWorldSettings()
			if err != nil || got.RelayMode != tc.want {
				t.Fatalf("saved relay mode = %q, want %q: %v", got.RelayMode, tc.want, err)
			}
		})
	}
}

// TestWorldTargetEditor 检查通告目标与 World 主页面共用草稿。
func TestWorldTargetEditor(t *testing.T) {
	for _, create := range []bool{false, true} {
		t.Run(fmt.Sprintf("new=%t", create), func(t *testing.T) {
			d := testDesktop()
			d.page = "world"
			d.agents = []runtime.AgentInfo{{Name: "default"}, {Name: "review"}}
			d.worldSaved = &runtimeprotocol.GetWorldResult{}
			d.worldSaved.Settings.Node.ServerURL = "https://world.example.test"
			d.worldSaved.Settings.Node.AdvertiseTargets = []worldprotocol.AdvertisedTarget{{Name: "review", Visibility: "domain", Description: "Review changes"}}
			d.resetWorldDraft()
			ui.TakeTurn(t)
			tt := ui.NewTester(d.view, 1280, 1200)
			defer tt.Close()
			label := "review"
			if create {
				label = d.t("world.target.add")
			}
			if err := tt.Click(label); err != nil {
				t.Fatal(err)
			}
			field, ok := tt.AccessByRole(ui.RoleTextField, d.t("world.description"))
			if !ok {
				t.Fatal(tt.Texts())
			}
			tt.ClickAt(field.Bounds.Center())
			tt.Key(ui.Cmd, ui.KeyA)
			tt.Type("Edited target")
			tt.Frame()
			if !tt.HasText(d.t("world.save")) {
				t.Fatal("shared save action missing")
			}
			tt.Key(0, ui.KeyBack)
			tt.Frame()
			if d.confirmOpen || !tt.HasExactText("Edited target") {
				t.Fatal("target edit not visible in parent draft")
			}
			if err := tt.Click(d.t("revert")); err != nil {
				t.Fatal(err)
			}
			if tt.HasExactText("Edited target") || !tt.HasExactText("Review changes") {
				t.Fatal("revert did not restore advertised target list")
			}
		})
	}
}

func TestWorldRemoteServerProfile(t *testing.T) {
	link, err := worldpeer.FormatRemoteAccessURL("", worldpeer.RemoteAccessTarget{Node: "b", Domain: "home", PublicKey: make([]byte, 32), Entries: worldprotocol.PeerEntries{Relays: []string{"https://relay.test"}}})
	if err != nil {
		t.Fatal(err)
	}
	d := testDesktop()
	d.preferencesPath = filepath.Join(t.TempDir(), "preferences.json")
	d.serverForm.URL, d.serverForm.Token = link, "secret"
	d.saveServerForm(false)
	d.preferences.RemoteServers = nil
	if err := d.loadPreferences(); err != nil {
		t.Fatal(err)
	}
	want := remoteServer{ID: "remote-1", URL: link, Token: "secret"}
	if len(d.preferences.RemoteServers) != 1 || d.preferences.RemoteServers[0] != want {
		t.Fatalf("saved servers: %+v", d.preferences.RemoteServers)
	}
	if name, address := getServerDisplay(want); name != "relay.test" || address != "b@home" {
		t.Fatalf("server display = %q, %q", name, address)
	}

}

func TestWorldTargetRevertKeepsIdentity(t *testing.T) {
	ui.TakeTurn(t)
	d := testDesktop()
	d.page = "world"
	d.worldSaved = &runtimeprotocol.GetWorldResult{}
	d.worldSaved.Settings.Node.ServerURL = "https://world.example.test"
	d.worldSaved.Settings.Node.AdvertiseTargets = []worldprotocol.AdvertisedTarget{{Name: "alpha", Visibility: "domain"}, {Name: "beta", Visibility: "domain"}}
	d.resetWorldDraft()
	tt := ui.NewTester(d.view, 1280, 1300)
	defer tt.Close()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	click("alpha")
	click(d.t("world.remove"))
	click("beta")
	click(d.t("revert"))
	if !tt.HasExactText("beta") || tt.HasExactText("alpha") {
		t.Fatalf("revert changed target: %v", tt.Texts())
	}
}

type worldReadReviewClient struct {
	runtimeclient.Client
	settings config.WorldSettings
}

func (c *worldReadReviewClient) GetWorldSettings(context.Context) (runtimeprotocol.GetWorldResult, error) {
	return runtimeprotocol.GetWorldResult{Settings: c.settings}, nil
}
func (c *worldReadReviewClient) SetWorldSettings(_ context.Context, p runtimeprotocol.SetWorldParams) (runtimeprotocol.SetWorldResult, error) {
	c.settings = p.Settings
	return runtimeprotocol.SetWorldResult{Restarting: true}, nil
}
func TestWorldPendingReadKeepsEdits(t *testing.T) {
	for _, save := range []bool{false, true} {
		t.Run(fmt.Sprint(save), func(t *testing.T) {
			d := testDesktop()
			d.page = "world"
			w := &testUpdateWindow{updates: make(chan func(), 8)}
			d.window = w
			cfg := config.WorldSettings{WebURL: "https://initial.test"}
			c := &worldReadReviewClient{settings: cfg}
			d.client = c
			d.worldSaved = &runtimeprotocol.GetWorldResult{Settings: cfg}
			d.resetWorldDraft()
			if save {
				d.worldDraft.WebURL = "https://submitted.test"
				d.saveWorldSettings(false)
				d.tasks.Wait()
			} else {
				d.loadWorldSettings()
				d.tasks.Wait()
			}
			d.worldDraft.WebURL = "https://later.test"
			w.dispatch()
			if save {
				d.loadWorldSettings()
				d.tasks.Wait()
				w.dispatch()
			}
			if d.worldDraft.WebURL != "https://later.test" || !d.isWorldDirty() {
				t.Fatalf("later edits lost: %+v", d.worldDraft)
			}
		})
	}
}

func TestWorldDraftDoesNotCrossPageOrServer(t *testing.T) {
	for _, tc := range []struct {
		name  string
		leave func(*Desktop)
	}{
		{"page", func(d *Desktop) { d.navigate("general") }},
		{"server", func(d *Desktop) { d.installForegroundServer(&serverConnection{profileID: "other"}) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.page = "world"
			w := &testUpdateWindow{updates: make(chan func(), 8)}
			d.window = w
			d.worldSaved = &runtimeprotocol.GetWorldResult{Settings: config.WorldSettings{WebURL: "https://first.test"}}
			d.resetWorldDraft()
			d.worldInviteCode, d.worldNewRelay, d.worldNewDirectURL = "old invite", "old relay", "old address"
			tc.leave(d)
			d.client = &worldReadReviewClient{settings: config.WorldSettings{WebURL: "https://second.test"}}
			d.navigate("world")
			d.tasks.Wait()
			w.dispatch()
			if d.worldDraft.WebURL != "https://second.test" || d.worldInviteCode != "" || d.worldNewRelay != "" || d.worldNewDirectURL != "" || d.isWorldDirty() {
				t.Fatalf("old World settings survived: %+v, dirty %v", d.worldDraft, d.isWorldDirty())
			}
		})
	}
}
