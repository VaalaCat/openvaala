package app

import (
	"context"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/stretchr/testify/require"
)

type envdSettingsClient struct {
	runtimeclient.Client
	config defs.ExecutorConfig
}

func (c *envdSettingsClient) ListExecutorConfigs(context.Context) (runtimeprotocol.ListExecutorConfigsResult, error) {
	return runtimeprotocol.ListExecutorConfigsResult{Executors: []defs.ExecutorConfig{c.config}}, nil
}

func (*envdSettingsClient) SubscribeExecutorStatus(context.Context, string) (defs.EnvdStatus, error) {
	return defs.EnvdOnline, nil
}

func (*envdSettingsClient) ListExecutors(context.Context) ([]conversation.ExecutorDetails, error) {
	return []conversation.ExecutorDetails{{ID: "home", Kind: defs.ExecutorKindEnvd, Status: defs.EnvdOnline}}, nil
}

// TestThisComputerSettingsLayout 检查不同宽度的 Executor 页是否完整显示开关说明。
func TestThisComputerSettingsLayout(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		language string
		width    int
	}{
		{"zh-CN", 1280}, {"zh-CN", 390}, {"en", 1280}, {"en", 390},
	} {
		t.Run(fmt.Sprintf("%s-%d", tc.language, tc.width), func(t *testing.T) {
			d := testDesktop()
			d.profileID = "work"
			d.preferences.Language = tc.language
			d.preferences.Workspace.Right.Open = false
			d.serverConnection.profileID = d.profileID
			profile := remoteServer{ID: d.profileID, Name: "Studio", URL: "wss://studio.example"}
			d.preferences.RemoteServers = []remoteServer{profile}
			config := defs.ExecutorConfig{ID: "workstation", Kind: defs.ExecutorKindEnvd}
			d.executorConfigs = []defs.ExecutorConfig{config}
			d.client = &envdSettingsClient{config: config}
			// 使用窗口提供的状态，不在 Tester 里查询操作系统登录项。
			tester := ui.NewTester(func() {
				d.themed(func() { d.thisComputerSettingsView(ThisComputerState{ExecutorID: config.ID, Enabled: true}) })
			}, float32(tc.width), 320)
			defer tester.Close()
			tester.SetLocale(tc.language)
			var switches []ui.Rect
			for _, label := range []string{d.t("executor.envd.connect.this"), d.t("executor.envd.login")} {
				control, ok := tester.AccessByRole(ui.RoleSwitch, label)
				require.True(t, ok, label)
				switches = append(switches, control.Bounds)
			}
			require.Equal(t, switches[0].X, switches[1].X)
			for _, hint := range []string{fmt.Sprintf(d.t("executor.envd.connect.this.hint"), profile.Name), d.t("executor.envd.login.hint")} {
				bounds, ok := tester.Find(hint)
				require.True(t, ok, hint)
				require.LessOrEqual(t, bounds.X+bounds.W, switches[0].X)
			}
			if dir := os.Getenv("OPENVAALA_THIS_COMPUTER_CAPTURE"); dir != "" {
				file, err := os.Create(filepath.Join(dir, fmt.Sprintf("this-computer-%s-%d.png", tc.language, tc.width)))
				require.NoError(t, err)
				require.NoError(t, png.Encode(file, tester.Image()))
				require.NoError(t, file.Close())
			}
		})
	}
}

func TestBackgroundExecutorOnlineKeepsForegroundCommandsOpen(t *testing.T) {
	d := testDesktop()
	front := d.serverConnection
	back := &serverConnection{profileID: "other", executors: []conversation.ExecutorDetails{{ID: "home", Kind: defs.ExecutorKindEnvd, Status: defs.EnvdOffline}}}
	d.serverConnections[back.profileID] = back
	d.executorDraft = &executorDraft{EditingID: "home", Kind: defs.ExecutorKindEnvd}
	d.envdCommandsOpen.Set(true)
	d.handleExecutorStatus(back, "home", defs.EnvdOnline)
	if back.executors[0].Status != defs.EnvdOnline || !d.envdCommandsOpen.Peek() {
		t.Fatal("background status was lost or dismissed the foreground connection commands")
	}
	front.executors = []conversation.ExecutorDetails{{ID: "home", Kind: defs.ExecutorKindEnvd, Status: defs.EnvdOffline}}
	d.handleExecutorStatus(front, "home", defs.EnvdOnline)
	if !d.envdCommandsOpen.Peek() {
		t.Fatal("the foreground machine came online and dismissed its commands")
	}
}

// TestEnvdEditorKeepsDraftAfterReconnect 检查重连后订阅补读状态时保留未保存的原文。
func TestEnvdEditorKeepsDraftAfterReconnect(t *testing.T) {
	for _, savedStatus := range []defs.EnvdStatus{defs.EnvdNeverConnected, defs.EnvdOffline} {
		t.Run(string(savedStatus), func(t *testing.T) {
			d := testDesktop()
			server := d.serverConnection
			w := &testUpdateWindow{updates: make(chan func(), 8)}
			d.window = w
			d.page = "executors"
			cfg := defs.ExecutorConfig{ID: "home", Kind: defs.ExecutorKindEnvd, Description: "saved"}
			server.executors = []conversation.ExecutorDetails{{ID: cfg.ID, Kind: cfg.Kind, Status: savedStatus}}
			d.executorBaseline = executorToDraft(cfg)
			d.executorDraft = cloneExecutorDraft(d.executorBaseline)
			d.executorDraft.Description = "unsaved"
			d.envdCommandsOpen.Set(true)
			server.client = &envdSettingsClient{config: cfg}
			d.loadExecutorConfigs()
			d.syncExecutorStatusSubscriptions(server)
			for range 4 {
				d.tasks.Wait()
				w.dispatch()
			}
			if d.getEnvdStatus(cfg.ID) != defs.EnvdOnline || !d.envdCommandsOpen.Peek() {
				t.Fatal("editor did not receive the machine's online state")
			}
			if d.executorDraft.Description != "unsaved" || !d.isExecutorDirty() {
				t.Fatal("reconnect replaced the unsaved draft")
			}
		})
	}
}

// TestExecutorSettingsNavigation 从列表逐级返回，既有改动须经确认。
func TestExecutorSettingsNavigation(t *testing.T) {
	for _, tc := range []struct {
		name         string
		touch, dirty bool
	}{
		{"desktop", false, false}, {"desktop dirty", false, true}, {"phone back", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.page = "executors"
			d.preferences.Language = "en"
			d.preferences.Workspace.Right.Open = false
			d.mobilePlatform = &tc.touch
			cfg := defs.ExecutorConfig{ID: "home-pc", Kind: defs.ExecutorKindEnvd, Description: "test machine"}
			d.executorConfigs = []defs.ExecutorConfig{cfg}
			d.client = &envdSettingsClient{config: cfg}
			ui.TakeTurn(t)
			w := float32(1280)
			if tc.touch {
				w = 390
			}
			tt := ui.NewTester(d.view, w, 900)
			defer tt.Close()
			tt.SetLocale("en")
			click := func(label string) {
				t.Helper()
				if err := tt.Click(label); err != nil {
					t.Fatal(err)
				}
				tt.Frame()
			}
			click(cfg.ID)
			if _, ok := tt.AccessByRole(ui.RoleTextField, "ID"); ok {
				t.Fatal("saved executor must not show an ID field")
			}
			if tt.HasText(d.t("revert")) {
				t.Fatal("clean editor shows revert")
			}
			if tc.dirty {
				field, ok := tt.AccessByRole(ui.RoleTextField, d.t("executor.description"))
				if !ok {
					t.Fatal(tt.Texts())
				}
				tt.ClickAt(field.Bounds.Center())
				tt.Type(" edited")
				if !tt.HasText(d.t("revert")) || !d.isExecutorDirty() {
					t.Fatal("typing did not mark draft dirty")
				}
			}
			click(d.t("executor.envd.commands"))
			tt.Key(0, ui.KeyBack)
			tt.Frame()
			if !tt.HasText(d.t("executor.section.basic")) || d.envdCommandsOpen.Peek() {
				t.Fatalf("back did not restore editor: %v", tt.Texts())
			}
			tt.Key(0, ui.KeyBack)
			tt.Frame()
			if tc.dirty {
				if !d.confirmOpen || !tt.HasText(d.t("discard.unsaved.changes")) {
					t.Fatal("back discarded uncommitted changes")
				}
				tt.Advance(time.Second)
				click(d.t("discard"))
			}
			if d.executorDraft != nil || !tt.HasText(d.t("executor.section.machines")) {
				t.Fatalf("back did not restore list: %v", tt.Texts())
			}
		})
	}
}

// TestExecutorSaveDestination 检查远端写入结束后新增与编辑停留的位置。
func TestExecutorSaveDestination(t *testing.T) {
	for _, tc := range []struct {
		name      string
		editingID string
		commands  bool
		later     string
	}{
		{"new machine", "", true, ""}, {"existing machine", "home", false, ""}, {"edits during save", "home", false, "later"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ui.TakeTurn(t)
			d := testDesktop()
			d.page = "executors"
			d.preferences.Language = "en"
			window := &testUpdateWindow{updates: make(chan func(), 16)}
			d.window = window
			cfg := defs.ExecutorConfig{ID: tc.editingID, Kind: defs.ExecutorKindEnvd}
			client := &envdSettingsClient{config: cfg}
			d.client = client
			d.serverConnection.client = client
			d.openExecutor(cfg, tc.editingID)
			if tc.editingID == "" {
				d.executorDraft.ID = "home"
			}
			d.executorDraft.Description = "Updated"
			tt := ui.NewTester(d.view, 1280, 900)
			defer tt.Close()
			tt.SetLocale("en")
			if err := tt.Click(d.t("save")); err != nil {
				t.Fatal(err)
			}
			if tc.later != "" {
				d.executorDraft.Description = tc.later
			}
			for range 4 {
				d.tasks.Wait()
				window.dispatch()
				tt.Frame()
			}
			if tc.later != "" {
				if d.executorDraft.Description != tc.later || d.executorBaseline.Description != "Updated" || !d.isExecutorDirty() {
					t.Fatal("later edit replaced")
				}
				return
			}
			if d.executorDraft == nil || d.executorDraft.EditingID != "home" || d.executorDraft.Description != "Updated" || d.isExecutorDirty() || d.envdCommandsOpen.Peek() != tc.commands {
				t.Fatalf("unexpected state on save: %v", tt.Texts())
			}
			if tc.commands {
				if !tt.HasText("envd connect example") {
					t.Fatalf("commands not loaded: %v", tt.Texts())
				}
				tt.Key(0, ui.KeyBack)
			} else if tt.HasText(d.t("revert")) {
				t.Fatal("saving left a dirty editor")
			}
			if err := tt.Click(d.t("executor.delete")); err != nil {
				t.Fatal(err)
			}
			tt.Advance(time.Second)
			if err := tt.Click(d.t("delete")); err != nil {
				t.Fatal(err)
			}
			for range 4 {
				d.tasks.Wait()
				window.dispatch()
				tt.Frame()
			}
			_, hasMachine := tt.AccessByRole(ui.RoleButton, "home")
			if d.executorDraft != nil || !tt.HasText(d.t("executor.section.machines")) || hasMachine {
				t.Fatalf("delete did not return to the list: %v", tt.Texts())
			}
		})
	}
}

func (c *envdSettingsClient) SetExecutor(_ context.Context, cfg defs.ExecutorConfig) (runtime.SetDefinitionsResult, error) {
	c.config = cfg
	return runtime.SetDefinitionsResult{}, nil
}

func (c *envdSettingsClient) DeleteExecutor(context.Context, string) (runtime.SetDefinitionsResult, error) {
	c.config = defs.ExecutorConfig{}
	return runtime.SetDefinitionsResult{}, nil
}

func (*envdSettingsClient) GetExecutorConnectCommands(context.Context, string, string) (runtimeprotocol.GetExecutorConnectCommandsResult, error) {
	return runtimeprotocol.GetExecutorConnectCommandsResult{Options: []defs.ExecutorConnectOption{{ConnectCommand: "envd connect example"}}}, nil
}
