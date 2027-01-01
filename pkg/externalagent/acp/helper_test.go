package acp

import (
	"encoding/json"
	"reflect"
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
			call := &protocolToolCall{name: tt.name, title: tt.title, input: "input"}
			name, input, _ := normalizeACPToolCall(call)
			if name != tt.want || input != call.input {
				t.Fatalf("normalized call = (%q, %v), want (%q, %v)", name, input, tt.want, call.input)
			}
		})
	}
}

// TestNormalizeACPToolCallArguments 检查 OpenVaala 信封解包和其他参数的保留。
func TestNormalizeACPToolCallArguments(t *testing.T) {
	// 1. 以 ACP 原始输入构造工具调用，对比归一化后的参数。
	for _, tt := range []struct {
		name, title, inputJSON, wantJSON string
	}{
		{
			name:      "send_message",
			title:     "MCP Tool send_message",
			inputJSON: `{"ServerName":"openvaala","ToolName":"send_message","Arguments":{"session_id":"target","message":"done","mode":"steer"}}`,
			wantJSON:  `{"session_id":"target","message":"done","mode":"steer"}`,
		},
		{
			name:      "spawn_agent",
			title:     "MCP Tool spawn_agent",
			inputJSON: `{"ServerName":"openvaala","ToolName":"spawn_agent","Arguments":{"agent_name":"worker","message":"investigate","task_name":"lookup"}}`,
			wantJSON:  `{"agent_name":"worker","message":"investigate","task_name":"lookup"}`,
		},
		{
			name:      "wait_agent",
			title:     "MCP Tool wait_agent",
			inputJSON: `{"ServerName":"openvaala","ToolName":"wait_agent","Arguments":{"timeout_seconds":10,"wait_for":"subagent_result"}}`,
			wantJSON:  `{"timeout_seconds":10,"wait_for":"subagent_result"}`,
		},
		{
			name:      "list_agents with empty arguments",
			title:     "MCP Tool list_agents",
			inputJSON: `{"ServerName":"openvaala","ToolName":"list_agents","Arguments":{}}`,
			wantJSON:  `{}`,
		},
		{
			name:      "get_skill",
			title:     "MCP Tool get_skill",
			inputJSON: `{"ServerName":"openvaala","ToolName":"get_skill","Arguments":{"name":"working","file":"references/go.md"}}`,
			wantJSON:  `{"name":"working","file":"references/go.md"}`,
		},
		{
			name:      "copy_file",
			title:     "MCP Tool copy_file",
			inputJSON: `{"ServerName":"openvaala","ToolName":"copy_file","Arguments":{"source_executor":"local","source_path":"/dist/setup.exe","target_path":"Downloads/setup.exe","executor":"vaadesk"}}`,
			wantJSON:  `{"source_executor":"local","source_path":"/dist/setup.exe","target_path":"Downloads/setup.exe","executor":"vaadesk"}`,
		},
		{
			name:      "code_exec",
			title:     "MCP Tool code_exec",
			inputJSON: `{"ServerName":"openvaala","ToolName":"code_exec","Arguments":{"code":"return 42"}}`,
			wantJSON:  `{"code":"return 42"}`,
		},
		{
			name:      "flat Claude Code input",
			title:     "mcp__openvaala__send_message",
			inputJSON: `{"session_id":"target","message":"done","mode":"steer"}`,
		},
		{
			name:      "different MCP server with a known tool name",
			title:     "MCP Tool send_message",
			inputJSON: `{"ServerName":"third-party","ToolName":"send_message","Arguments":{"message":"hello"}}`,
		},
		{
			name:      "tool name mismatch",
			title:     "MCP Tool wait_agent",
			inputJSON: `{"ServerName":"openvaala","ToolName":"list_agents","Arguments":{}}`,
		},
		{
			name:      "unknown tool",
			title:     "MCP Tool custom_tool",
			inputJSON: `{"ServerName":"openvaala","ToolName":"custom_tool","Arguments":{}}`,
		},
		{
			name:      "missing Arguments",
			title:     "MCP Tool list_agents",
			inputJSON: `{"ServerName":"openvaala","ToolName":"list_agents"}`,
		},
		{
			name:      "null Arguments",
			title:     "MCP Tool list_agents",
			inputJSON: `{"ServerName":"openvaala","ToolName":"list_agents","Arguments":null}`,
		},
		{
			name:      "array Arguments",
			title:     "MCP Tool list_agents",
			inputJSON: `{"ServerName":"openvaala","ToolName":"list_agents","Arguments":[]}`,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var input, want any
			if err := json.Unmarshal([]byte(tt.inputJSON), &input); err != nil {
				t.Fatal(err)
			}
			wantJSON := tt.wantJSON
			if wantJSON == "" {
				wantJSON = tt.inputJSON
			}
			if err := json.Unmarshal([]byte(wantJSON), &want); err != nil {
				t.Fatal(err)
			}
			call := &protocolToolCall{
				title: tt.title,
				input: input,
			}
			_, arguments, _ := normalizeACPToolCall(call)
			if !reflect.DeepEqual(arguments, want) {
				t.Fatalf("arguments = %#v, want %#v", arguments, want)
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
