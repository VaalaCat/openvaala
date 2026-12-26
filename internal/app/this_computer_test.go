package app

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
)

func TestThisComputerDoesNotRestoreAfterStartupAddressChanges(t *testing.T) {
	for _, tc := range []struct {
		id       string
		override bool
	}{
		{"startup-remote", true}, {"config-remote", false},
	} {
		t.Run(tc.id, func(t *testing.T) {
			d := testDesktop()
			d.preferencesPath = filepath.Join(t.TempDir(), "preferences.json")
			d.preferences.ThisComputer = map[string]thisComputerLink{
				tc.id: {ExecutorID: "my-machine", Link: "wss://old.example/api/v1/openvaala#token=machine", Enabled: true},
			}
			d.opt.StartTarget = DesktopStartTarget{URL: "https://new.example", Token: "app", IsOverride: tc.override}
			d.applyStartTarget()
			if d.hasSavedThisComputerConnection() || d.preferences.ThisComputer[tc.id].Link != "" {
				t.Fatal("startup reused the machine authorization for the old address")
			}
		})
	}
}

type thisComputerCommandsClient struct {
	runtimeclient.Client
	requested [2]string
	err       error
}

func (c *thisComputerCommandsClient) GetExecutorConnectCommands(_ context.Context, executorID, url string) (runtimeprotocol.GetExecutorConnectCommandsResult, error) {
	c.requested = [2]string{executorID, url}
	return runtimeprotocol.GetExecutorConnectCommandsResult{}, c.err
}

func TestThisComputerConnectionUsesHostServer(t *testing.T) {
	// 宿主页只能交来档案和 Executor ID，不能提供连接地址。
	type machineBridge interface {
		ConnectThisComputer(context.Context, string, string) error
	}
	if _, ok := any(new(appBridge)).(machineBridge); !ok {
		t.Fatal("app bridge accepts a caller-supplied machine link")
	}
	d := testDesktop()
	w := &testUpdateWindow{updates: make(chan func(), 1)}
	client := &thisComputerCommandsClient{err: errors.New("test server refused commands")}
	d.window = w
	d.serverConnection = &serverConnection{profileID: "remote", url: "wss://configured.test/api/v1/openvaala", client: client}
	var got error
	d.connectThisComputer(t.Context(), "remote", "my-machine", func(err error) { got = err })
	d.tasks.Wait()
	w.dispatch()
	if got != client.err || client.requested != [2]string{"my-machine", d.serverConnection.url} || len(d.preferences.ThisComputer) != 0 {
		t.Fatalf("requested=%v error=%v", client.requested, got)
	}
}

type thisComputerQuitWindow struct {
	testUpdateWindow
	shown bool
}

func (w *thisComputerQuitWindow) Show()  { w.shown = true }
func (w *thisComputerQuitWindow) Focus() {}

func TestTrayQuitKeepsUnsavedWork(t *testing.T) {
	d := testDesktop()
	d.thisComputerHidden = true
	w := new(thisComputerQuitWindow)
	d.window = w
	d.executorDraft = &executorDraft{Kind: defs.ExecutorKindEnvd, ID: "test-machine", Description: "unsaved change"}
	d.quitFromThisComputerTray()
	if !w.shown || !d.confirmExit.Peek() || d.allowClose || d.thisComputerHidden || d.executorDraft.Description != "unsaved change" {
		t.Fatal("tray quit did not restore the draft and ask before quitting")
	}
}

func TestThisComputerDefaults(t *testing.T) {
	for _, tt := range []struct{ hostname, goos, id, description string }{
		{"MacBook-Pro", "darwin", "macbook-pro", "MacBook-Pro（macOS）"},
		{"WORK PC_01.Example", "windows", "workpc_01.example", "WORK PC_01.Example（Windows）"},
		{"电脑", "linux", "this-computer", "电脑（Linux）"},
		{".-work-PC-.", "linux", "work-pc", ".-work-PC-.（Linux）"},
		{"-电脑-..", "linux", "this-computer", "-电脑-..（Linux）"},
		{strings.Repeat("a", 47) + ".suffix", "linux", strings.Repeat("a", 47), strings.Repeat("a", 47) + ".suffix（Linux）"},
	} {
		t.Run(tt.hostname, func(t *testing.T) {
			if id, description := thisComputerDefaults(tt.hostname, tt.goos); id != tt.id || description != tt.description {
				t.Fatalf("defaults = %q, %q", id, description)
			}
		})
	}
}

func TestThisComputerDisconnectKeepsConnectionOnWriteFailure(t *testing.T) {
	d := testDesktop()
	d.preferencesBroken = true
	d.preferencesPath = "unused"
	d.preferences.ThisComputer = map[string]thisComputerLink{"remote": {ExecutorID: "machine", Enabled: true}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	d.thisComputerRuns = map[string]*thisComputerRun{"remote": {cancel: cancel}}
	if err := d.disconnectThisComputer("remote"); err == nil || ctx.Err() != nil || !d.preferences.ThisComputer["remote"].Enabled {
		t.Fatalf("disconnect was not rolled back: %v", err)
	}
}
