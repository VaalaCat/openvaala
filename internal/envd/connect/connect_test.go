package connect

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/require"
)

// TestEnvdConnectDiagnostics 验证握手拒绝不会把连接链接和令牌写进 CLI 输出。
func TestEnvdConnectDiagnostics(t *testing.T) {
	const token = "private-test-machine-token"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		if _, _, err = ws.Read(r.Context()); err != nil {
			return
		}
		encodedLink, _ := json.Marshal("http://" + r.Host + "#token=" + token)
		payload := fmt.Appendf(nil, `{"Error":{"Code":"machine_config","Message":%s}}`, encodedLink)
		_ = ws.Write(r.Context(), websocket.MessageText, payload)
	}))
	defer server.Close()
	link := server.URL + "#token=" + token
	ctx, cancel := context.WithTimeout(t.Context(), 700*time.Millisecond)
	defer cancel()
	command := NewConnectCommand()
	var output bytes.Buffer
	command.SetArgs([]string{"--envd-config", filepath.Join(t.TempDir(), "envd.yaml"), link})
	command.SetErr(&output)
	require.ErrorIs(t, command.ExecuteContext(ctx), context.DeadlineExceeded)
	require.NotEmpty(t, strings.TrimSpace(output.String()))
	require.NotContains(t, output.String(), token)
	require.NotContains(t, output.String(), link)
}
