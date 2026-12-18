package acp

import (
	"encoding/json"
	"testing"

	sdk "github.com/coder/acp-go-sdk"
)

// TestNormalizeACPToolCallNames 检查工具名和标题里的前缀只会从已知工具剥离。
func TestNormalizeACPToolCallNames(t *testing.T) {
	for _, tt := range []struct{ name, title, want string }{
		{title: "MCP Tool send_message", want: "send_message"},
		{name: "MCP Tool wait_agent", title: "Waiting", want: "wait_agent"},
		{title: "openvaala:bash", want: "bash"},
		{title: "openvaala: bash", want: "bash"},
		{title: "MCP Tool github_search", want: "MCP Tool github_search"},
		{name: "openvaala:custom_tool", want: "openvaala:custom_tool"},
	} {
		t.Run(tt.want+"/"+tt.title, func(t *testing.T) {
			call := &protocolToolCall{name: tt.name, title: tt.title, input: "input", rawOutput: "output"}
			name, input, output := normalizeACPToolCall(call, sdk.ToolCallStatusCompleted, nil)
			if name != tt.want || input != call.input || output != call.rawOutput {
				t.Fatalf("normalized call = (%q, %v, %v), want (%q, %v, %v)", name, input, output, tt.want, call.input, call.rawOutput)
			}
		})
	}
}

func TestMergeParamOverwrite(t *testing.T) {
	req := sdk.NewSessionRequest{Cwd: "/main", McpServers: []sdk.McpServer{}, Meta: map[string]any{"keep": true}}
	const method = "session/new"
	base := map[string]map[string]any{method: {"_meta": map[string]any{"options": map[string]any{"keep": true, "save": true}}, "cwd": "/other", "additionalDirectories": []string{"/one", "/two"}}}
	side := map[string]map[string]any{method: {"_meta": map[string]any{"options": map[string]any{"save": false}}, "additionalDirectories": []string{"/side"}, "unknown": true}}
	for _, tc := range []struct {
		name   string
		layers []map[string]map[string]any
		want   string
	}{
		{"different method", []map[string]map[string]any{{"session/load": {"cwd": "/wrong"}}}, `{"_meta":{"keep":true},"cwd":"/main","mcpServers":[]}`},
		{"nested object and scalar", []map[string]map[string]any{base}, `{"_meta":{"keep":true,"options":{"keep":true,"save":true}},"additionalDirectories":["/one","/two"],"cwd":"/other","mcpServers":[]}`},
		{"second layer replaces array and drops unknown field", []map[string]map[string]any{base, side}, `{"_meta":{"keep":true,"options":{"keep":true,"save":false}},"additionalDirectories":["/side"],"cwd":"/other","mcpServers":[]}`},
		{"base unchanged", []map[string]map[string]any{base}, `{"_meta":{"keep":true,"options":{"keep":true,"save":true}},"additionalDirectories":["/one","/two"],"cwd":"/other","mcpServers":[]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := mergeParamOverwrite(req, method, tc.layers...)
			if err != nil {
				t.Fatal(err)
			}
			b, err := json.Marshal(got)
			if err != nil || string(b) != tc.want {
				t.Fatalf("request = %s, err %v, want %s", b, err, tc.want)
			}
		})
	}
}
