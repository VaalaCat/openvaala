package app

import (
	"errors"
	"testing"

	"github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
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
				d.touchWorkspaceHeader(conversationLocationHeader{}, ui.NewSignal(false), ui.NewSignal(false), serversOpen)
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

// TestTouchConversationLocationHeader 检查位置文案、图标和手机标题打开对话设置的行为。
func TestTouchConversationLocationHeader(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name, server, executor, dir, project, label string
		icon                                        *ui.SVG
		loading, draft, subagent                    bool
	}{
		{"local local", "local", "local", "/work/openvaala-oss", "openvaala-oss", "本机", kit.IconMonitor, false, false, false},
		{"local remote", "local", "ssh", "/work/openvaala-oss", "openvaala-oss", "本机 / gpu-box", kit.IconServer, false, false, false},
		{"remote local", "remote", "local", "/work/openvaala-oss", "openvaala-oss", "vaamini", kit.IconServer, false, false, false},
		{"remote remote subagent", "remote", "ssh", "/work/openvaala-oss", "openvaala-oss", "vaamini / gpu-box", kit.IconServer, false, false, true},
		{"no directory", "remote", "local", "", "", "vaamini", kit.IconServer, false, false, false},
		{"loading", "remote", "local", "", "", "vaamini", kit.IconServer, true, false, false},
		{"new conversation", "local", "local", "", "", "", nil, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.preferences.Language, d.mobilePlatform = "zh-CN", new(true)
			server := d.serverConnection
			if tc.server != localServerID {
				server.profileID, server.name = tc.server, "vaamini"
			}
			d.executors = []conversation.ExecutorDetails{{ID: "ssh", Kind: defs.ExecutorKindSSH, Description: "gpu-box"}}
			title := "Review changes"
			if tc.draft {
				title = "OpenVaala"
			} else {
				record := defs.Conversation{ID: "conv", Title: title, RootSessionID: "root", ExecutorSettings: defs.ExecutorSettings{DefaultExecutorID: tc.executor, WorkspaceDirectories: map[string]string{tc.executor: tc.dir}}}
				if tc.loading {
					w := newDesktopConversation(readingTarget{server: server, ConversationID: record.ID, SessionID: record.RootSessionID}, record)
					d.opening = &conversationOpening{tab: w.getRootSessionTab(), showLoading: true}
				} else {
					d.workspace.record = record
					if tc.subagent {
						d.getSelectedSessionTab().sessionID = "subagent"
					}
				}
			}
			location := d.getConversationLocationHeader(d.getVisibleConversation())
			if location != (conversationLocationHeader{project: tc.project, location: tc.label, icon: tc.icon}) {
				t.Fatalf("location = %+v", location)
			}
			view := ui.NewTester(func() {
				d.applyAppearance()
				d.touchWorkspaceHeader(location, ui.NewSignal(false), ui.NewSignal(false), ui.NewSignal(false))
			}, 390, 820)
			defer view.Close()
			if tc.label != "" && !view.HasText(tc.label) {
				t.Fatal(view.Texts())
			}
			button, found := view.AccessByRole(ui.RoleButton, title)
			if found != (!tc.loading && !tc.draft) {
				t.Fatalf("title actionable=%t, texts=%v", found, view.Texts())
			}
			if found {
				view.FingerDown(button.Bounds.Center())
				view.FingerUp(button.Bounds.Center())
				if !d.locationOpen.Peek() || d.locationTitle.Peek() != title {
					t.Fatal("title did not open current conversation settings")
				}
			}
		})
	}
}

// TestTouchConversationLocationWhileOpeningAnotherServer 检查切服时顶栏只使用目标服务器的目录和执行器。
func TestTouchConversationLocationWhileOpeningAnotherServer(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name     string
		failed   bool
		metadata bool
	}{
		{"loading with target metadata", false, true},
		{"failed with target metadata", true, true},
		{"loading without target metadata", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const directory, executor = "/work/repo", "ssh"
			d := testDesktop()
			d.mobilePlatform = new(true)
			d.preferences.Workspace.SidebarOpen = false
			openIdleConversation(d, "")
			d.projects = []runtimeprotocol.Project{{ExecutorID: executor, Directory: directory, Name: "Project A"}}
			d.executors = []conversation.ExecutorDetails{{ID: executor, Kind: defs.ExecutorKindSSH, Description: "Executor A"}}
			server := &serverConnection{profileID: "remote", name: "Server B"}
			project, location := "repo", "Server B / ssh"
			if tc.metadata {
				server.projects = []runtimeprotocol.Project{{ExecutorID: executor, Directory: directory, Name: "Project B"}}
				server.executors = []conversation.ExecutorDetails{{ID: executor, Kind: defs.ExecutorKindSSH, Description: "Executor B"}}
				project, location = "Project B", "Server B / Executor B"
			}
			record := defs.Conversation{ID: "target", Title: "Target conversation", RootSessionID: "target-root", ExecutorSettings: defs.ExecutorSettings{
				DefaultExecutorID: executor, WorkspaceDirectories: map[string]string{executor: directory},
			}}
			workspace := newDesktopConversation(readingTarget{server: server, ConversationID: record.ID, SessionID: record.RootSessionID}, record)
			d.opening = &conversationOpening{tab: workspace.getRootSessionTab(), showLoading: true}
			if tc.failed {
				d.opening.openError = errors.New("cannot open target")
			}
			view := ui.NewTester(d.view, 390, 820)
			defer view.Close()
			if !view.HasExactText(record.Title) || !view.HasExactText(project) || !view.HasExactText(location) || view.HasExactText("Project A") || view.HasText("Executor A") {
				t.Fatalf("want %q and %q from target server: %q", project, location, view.Texts())
			}
		})
	}
}
