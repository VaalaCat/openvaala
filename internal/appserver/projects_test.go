package appserver

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
)

// TestProjectCreateServeErrors 检查创建和导入项目时转给 Codex 的 serve 错误。
func TestProjectCreateServeErrors(t *testing.T) {
	// 1. 对比缺少创建方法与目录不合法的 RPC 响应。
	for _, tt := range []struct {
		name, method, serveMessage, wantMessage string
		serveCode, wantCode                     int
	}{
		{
			name: "create_with_old_serve", method: "project/create", serveCode: runtimeprotocol.ErrorCodeMethodNotFound,
			serveMessage: "method not found: project/create", wantCode: -32603,
			wantMessage: "The OpenVaala serve does not support project/create yet; upgrade OpenVaala and restart serve.",
		},
		{
			name: "import_with_old_serve", method: "project/import", serveCode: runtimeprotocol.ErrorCodeMethodNotFound,
			serveMessage: "method not found: project/create", wantCode: -32603,
			wantMessage: "The OpenVaala serve does not support project/create yet; upgrade OpenVaala and restart serve.",
		},
		{
			name: "invalid_directory", method: "project/create", serveCode: runtimeprotocol.ErrorCodeInvalidParams,
			serveMessage: "not a directory: /missing", wantCode: -32602, wantMessage: "not a directory: /missing",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// 1. 发送单根项目请求，核对 Codex 端的错误码与文本。
			client := &projectCreateErrorClient{err: fmt.Errorf("project/create: %w", &runtimeclient.ResponseError{Code: tt.serveCode, Message: tt.serveMessage})}
			connection := &appServerConnection{client: client, isInitialized: true, isLocalServer: true}
			_, err := connection.handleRequest(t.Context(), codexMessage{
				Method: tt.method,
				Params: json.RawMessage(`{"roots":[{"path":"/missing"}]}`),
			})
			if err == nil {
				t.Fatal("project request succeeded, want an error")
			}
			if got := getCodexError(err, ""); got.Code != tt.wantCode || got.Message != tt.wantMessage {
				t.Fatalf("error = %+v, want %d / %q", got, tt.wantCode, tt.wantMessage)
			}
		})
	}
}

// projectCreateErrorClient 返回测试指定的项目创建错误。
type projectCreateErrorClient struct {
	runtimeclient.Client
	err error
}

// CreateProject 模拟 serve 拒绝项目创建请求。
func (c *projectCreateErrorClient) CreateProject(context.Context, defs.WorkLocation) (runtimeprotocol.Project, error) {
	// 1. 返回 serve 的错误，不创建项目。
	return runtimeprotocol.Project{}, c.err
}
