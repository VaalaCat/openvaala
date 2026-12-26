//go:build !windows

package workspace_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/VaalaCat/openvaala/internal/envd/connect"
	"github.com/VaalaCat/openvaala/internal/envdlink"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/workspace"
	"github.com/VaalaCat/openvaala/pkg/world/peer"
	"github.com/coder/websocket"
	"github.com/stretchr/testify/require"
)

// newEnvdWorkspaceFixture 接好真实 envd 请求处理和测试工作区。
func newEnvdWorkspaceFixture(t *testing.T, root string) workspace.Workspace {
	t.Helper()
	// 1. 通过回环 WebSocket 收下 envd 的握手。
	const token = "test-token"
	connections := envdlink.NewEnvdConnections()
	connections.SetEnvdConnections([]envdlink.EnvdConnectionConfig{{ExecutorID: "test", Token: token, OfflineKeep: time.Minute, OfflineWait: time.Second}})
	connection, _ := connections.GetConnection("test")
	machine := make(chan defs.EnvdMachineInfo, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		conn.SetReadLimit(1 << 20)
		_ = connection.Run(r.Context(), peer.WebSocketMessages{Conn: conn}, token, func(ctx context.Context, _ string, info defs.EnvdMachineInfo) error {
			select {
			case machine <- info:
			case <-ctx.Done():
			}
			return ctx.Err()
		})
	}))
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = connect.Run(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), token, nil, io.Discard)
	}()
	t.Cleanup(func() { cancel(); <-done; connections.SetEnvdConnections(nil); server.Close() })
	// 2. 等待机器上报并创建工作区。
	opts := workspace.NewEnvdWorkspaceOpt(root, connection)
	select {
	case opts.Machine = <-machine:
	case <-time.After(3 * time.Second):
		t.Fatal("envd did not connect")
	}
	remote, err := workspace.NewEnvdWorkspace(opts)
	require.NoError(t, err)
	return remote
}

// TestEnvdReadDirectoryEntries 检查服务器只向调用方交付可用的直接子项。
func TestEnvdReadDirectoryEntries(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		valid      bool
	}{
		{"file", `[{"Name":"report.txt"}]`, true},
		{"missing_entry", `[null]`, false},
		{"empty_name", `[{"Name":""}]`, false},
		{"relative_path", `[{"Name":"folder/report.txt"}]`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			opt := workspace.NewEnvdWorkspaceOpt(root, directoryReplyConnection{body: tc.body})
			opt.Machine.PathStyle = defs.PathStylePOSIX
			ws, err := workspace.NewEnvdWorkspace(opt)
			require.NoError(t, err)
			entries, err := ws.ReadDirectory(t.Context(), root)
			if tc.valid {
				require.NoError(t, err)
				require.Len(t, entries, 1)
				require.Equal(t, "report.txt", entries[0].Name)
				return
			}
			require.Error(t, err)
			require.Empty(t, entries)
		})
	}
}

type directoryReplyConnection struct {
	envdlink.EnvdConnection
	body string
}

func (c directoryReplyConnection) GetCapabilities() ([]defs.ExecutorCapability, string) {
	return nil, ""
}
func (c directoryReplyConnection) Call(context.Context, func(envdlink.Link) *envdlink.Request) (*envdlink.Reply, error) {
	return &envdlink.Reply{Body: []byte(c.body)}, nil
}
