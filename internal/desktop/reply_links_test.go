package desktop

import (
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"testing"
)

// TestReplyFileLinks 检查回复的文件入口保留原轮次位置；缺根与跨根都不给入口。
func TestReplyFileLinks(t *testing.T) {
	for _, tt := range []struct {
		name, raw, path string
		acp             bool
		line, col, last int
	}{
		{"relative", "src/a.go#L12", "src/a.go", false, 12, 0, 0},
		{"line column", "source.go:12:3", "source.go", false, 12, 3, 0},
		{"uri", "file:///repo/a%20b.go#L12", "a b.go", false, 12, 0, 0},
		{"range", "src/a.go#L12-L20", "src/a.go", false, 12, 0, 20},
		{"no extension", "Makefile", "Makefile", false, 0, 0, 0},
		{"escape", "%2e%2e/x", "", false, 0, 0, 0},
		{"remote file host", "file://remote/repo/a.go", "", false, 0, 0, 0},
		{"external URL", "https://example.org/a.go", "", false, 0, 0, 0},
		{"dir", "src/", "", false, 0, 0, 0},
		{"acp absolute", "/acp/src.go:12", "src.go", true, 12, 0, 0},
		{"acp relative", "src/a.go", "", true, 0, 0, 0},
		{"acp sibling", "/acp-other/a.go", "", true, 0, 0, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			w := newDesktopConversation(readingTarget{ConversationID: "c", SessionID: "root", server: d.serverConnection}, defs.Conversation{RootSessionID: "root", ExecutorSettings: defs.ExecutorSettings{WorkspaceDirectories: map[string]string{"remote": "/repo"}}})
			tab := newSessionTab(w, "child", 0)
			w.sessionInfos = []runtime.SessionRuntimeInfo{{Session: defs.Session{ID: "child"}}}
			if tt.acp {
				w.sessionInfos[0].Session.External = &defs.ExternalSession{ExecutorID: "remote", Cwd: "/acp"}
			}
			tab.turns["t"] = defs.Turn{ConversationID: "c", SessionID: "child", Executors: []defs.TurnExecutor{{ID: "remote", WorkspaceDirectory: "/repo"}}}
			got := tab.getReplyFileLink("t", tt.raw)
			if got.location.Path != tt.path || got.location.Path != "" && (got.location.ExecutorID != "remote" || got.line != tt.line || got.column != tt.col || got.lastLine != tt.last) {
				t.Fatalf("%q: %+v", tt.raw, got)
			}
			if !tt.acp {
				if moved := tab.getReplyFileLink("unknown", tt.raw); moved.location.Path != "" {
					t.Fatalf("unknown turn: %+v", moved)
				}
			}
		})
	}
}
