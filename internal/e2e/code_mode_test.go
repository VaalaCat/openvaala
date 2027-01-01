package e2e

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/executor"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

func TestCodeModeEndToEnd(t *testing.T) {
	// 1. 准备同一进程中的 MCP server，以及带工具名单和关闭开关的 Agent。
	model := newE2EModel(t)
	fixture := &conversationManagementFixture{
		binary: buildOpenVaala(t),
		config: writeE2EConfig(t, model.server.URL),
		model:  model,
	}
	gateStarted, gateReleased, gateCanceled := make(chan struct{}, 2), make(chan struct{}, 1), make(chan struct{}, 1)
	server := mcp.NewServer(&mcp.Implementation{Name: "code mode test", Version: "1"}, nil)
	mcp.AddTool(server, &mcp.Tool{Name: "lookup", Description: "look up a demo document"}, func(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: `{"summary":"selected text","detail":"INTERNAL_MCP_BODY"}`}}}, nil, nil
	})
	mcp.AddTool(server, &mcp.Tool{Name: "gate", Description: "receive a test signal"}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		gateStarted <- struct{}{}
		select {
		case <-gateReleased:
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "released"}}}, nil, nil
		case <-ctx.Done():
			gateCanceled <- struct{}{}
			return nil, nil, ctx.Err()
		}
	})
	httpServer := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil))
	t.Cleanup(httpServer.Close)
	files := &mcpFixture{config: fixture.config}
	files.writeFile(t, "mcp_servers/script.yaml", "id: script\ntype: http\nurl: "+httpServer.URL+"\nrequired: true\nexecutors: [local]\n")
	files.writeFile(t, "agents/assistant.yaml", "name: assistant\ninstructions: Be concise.\ntools: [read_file, write_file, bash, list_commands, read_command_output]\n")
	files.writeFile(t, "agents/disabled.yaml", "name: disabled\ninstructions: Be concise.\ncode_mode: false\n")
	files.writeFile(t, "hooks/script.yaml", `hooks:
  PreToolUse:
    - matcher: bash
      hooks:
        - type: command
          command: |
            case "$(cat)" in
            *BLOCK_SCRIPT*) echo 'blocked inside script' >&2; exit 2 ;;
            *STOP_SCRIPT*) echo '{"continue":false,"stopReason":"stopped inside script"}' ;;
            esac
`)
	fixture.startServe(t)
	files.control = fixture.control
	lookup := `const [found] = await tools.search("mcp__script__lookup"); return (await tools[found.name]({})).summary`
	for _, tt := range []struct {
		name string
	}{
		{"MCP search and filtered context"},
		{"blocking hook"},
		{"stopping hook"},
		{"background tool calls"},
		{"interrupt code_exec and leave bash running"},
		{"two directory rules"},
		{"disabled code mode"},
		{"history after reopen"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			agentName := "assistant"
			if tt.name == "disabled code mode" {
				agentName = "disabled"
			}
			observer := files.openConversation(t, agentName)
			conversationID, sessionID := observer.conversation.ID, observer.conversation.RootSessionID
			observer.startTurn(t, "Run the tool workflow.")
			first := model.next(t)
			toolNames := getModelToolNames(first.body)
			if agentName == "disabled" {
				require.NotContains(t, toolNames, executor.CodeExecToolName)
				require.Contains(t, toolNames, "mcp__script__lookup")
				first.reply <- e2eModelReply{tool: "mcp__script__lookup", arguments: `{}`}
				second := model.next(t)
				require.Contains(t, string(getModelToolResult(t, second.body).Content), "INTERNAL_MCP_BODY")
				second.reply <- e2eModelReply{text: "done"}
				readTurnFinished(t, observer, defs.TurnStatusCompleted)
				return
			}
			require.Contains(t, toolNames, executor.CodeExecToolName)
			require.NotContains(t, toolNames, "mcp__script__lookup")
			require.NotContains(t, toolNames, "mcp__script__gate")

			switch tt.name {
			case "MCP search and filtered context", "history after reopen":
				first.reply <- codeModeReply(t, lookup, 10)
				result := readCommandToolResult(t, observer)
				require.Equal(t, "selected text\n", result.Output)
				second := model.next(t)
				messages, err := json.Marshal(second.body["messages"])
				require.NoError(t, err)
				require.NotContains(t, string(messages), "INTERNAL_MCP_BODY")
				require.Contains(t, string(getModelToolResult(t, second.body).Content), "selected text")
				second.reply <- e2eModelReply{text: "done"}
				readTurnFinished(t, observer, defs.TurnStatusCompleted)
				if tt.name == "history after reopen" {
					observer.stop()
					fixture.stopServe(t)
					fixture.startServe(t)
					files.control = fixture.control
					observer = openRuntimeObserver(t, fixture.config, conversationID)
				}
				var toolCalls, toolResults int
				for _, logged := range fixture.listItems(t, conversationID, sessionID) {
					if call := logged.Item.ToolCall; call != nil {
						toolCalls++
						require.Equal(t, executor.CodeExecToolName, call.Name)
						require.JSONEq(t, codeModeReply(t, lookup, 10).arguments, call.Arguments)
					}
					if result := logged.Item.ToolResult; result != nil {
						toolResults++
						require.Contains(t, string(result.Content), "selected text")
					}
				}
				require.Equal(t, 1, toolCalls)
				require.Equal(t, 1, toolResults)
			case "blocking hook", "stopping hook":
				marker, reason, wantStatus := "BLOCK_SCRIPT", "blocked inside script", defs.HookRunBlocked
				if tt.name == "stopping hook" {
					marker, reason, wantStatus = "STOP_SCRIPT", "stopped inside script", defs.HookRunStopped
				}
				code := `try { await tools.bash({executor: "local", command: "echo ` + marker + `"}) } catch (e) { console.log(e.message) } return "script finished"`
				if wantStatus == defs.HookRunBlocked {
					code = `
await tools.write_file({executor: "openvaala", path: "/workspace/data.json", content: '{"number":21}'})
const result = await tools.bash({executor: "openvaala", wait_seconds: 5, command: 'jq ".number * 2" /workspace/data.json; flag=BLOCK; tools bash "{\\"executor\\":\\"local\\",\\"command\\":\\"echo ${flag}_SCRIPT\\"}"'})
console.log(result.output)
return "script finished"`
				}
				first.reply <- codeModeReply(t, code, 10)
				result := readCommandToolResult(t, observer)
				require.Equal(t, new(0), result.ExitCode)
				require.Contains(t, result.Output, "script finished\n")
				if wantStatus == defs.HookRunBlocked {
					require.Contains(t, result.Output, "42\n")
					require.Contains(t, result.Output, "[hook_blocked] blocked by PreToolUse hook: "+reason)
					model.next(t).reply <- e2eModelReply{text: "acknowledged block"}
				} else {
					require.Contains(t, result.Output, "[hook_stopped] turn stopped by hook: "+reason)
				}
				readTurnFinished(t, observer, defs.TurnStatusCompleted)
				if wantStatus == defs.HookRunStopped {
					select {
					case <-model.requests:
						t.Fatal("model requested again after the hook stopped the turn")
					default:
					}
				}
				var hookRuns []*defs.HookRun
				var codeExecCallID string
				for _, logged := range fixture.listItems(t, conversationID, sessionID) {
					if call := logged.Item.ToolCall; call != nil && call.Name == executor.CodeExecToolName {
						codeExecCallID = call.CallID
					}
					if run := logged.Item.HookRun; run != nil && run.Event == defs.HookEventPreToolUse {
						hookRuns = append(hookRuns, run)
					}
				}
				require.Len(t, hookRuns, 1)
				require.Equal(t, wantStatus, hookRuns[0].Status)
				require.NotEmpty(t, codeExecCallID)
				require.NotEmpty(t, hookRuns[0].CallID)
				require.NotEqual(t, codeExecCallID, hookRuns[0].CallID)
			case "background tool calls":
				first.reply <- codeModeReply(t, `await tools.mcp__script__gate({}); `+lookup, 1)
				waitCodeModeSignal(t, gateStarted)
				started := readCommandToolResult(t, observer)
				require.Equal(t, "running", started.Status)
				model.next(t).reply <- e2eModelReply{text: "running in background"}
				readTurnFinished(t, observer, defs.TurnStatusCompleted)
				gateReleased <- struct{}{}
				observer.startTurn(t, "Read the background result.")
				model.next(t).reply <- e2eModelReply{tool: "read_command_output", arguments: encodeE2EArguments(t, map[string]any{
					"executor":   "openvaala",
					"command_id": started.CommandID,
				})}
				require.Contains(t, readCommandToolResult(t, observer).Output, "selected text")
				model.next(t).reply <- e2eModelReply{text: "done"}
				readTurnFinished(t, observer, defs.TurnStatusCompleted)
			case "interrupt code_exec and leave bash running":
				first.reply <- codeModeReply(t, `await tools.mcp__script__gate({}); `+lookup, 30)
				waitCodeModeSignal(t, gateStarted)
				_, err := fixture.control.InterruptTurn(t.Context(), conversationID)
				require.NoError(t, err)
				readTurnFinished(t, observer, defs.TurnStatusInterrupted)
				waitCodeModeSignal(t, gateCanceled)
				observer.startTurn(t, "Run a shell command.")
				model.next(t).reply <- e2eModelReply{tool: "bash", arguments: `{"executor":"openvaala","command":"echo shell-started; sleep 30","wait_seconds":30}`}
				waitToolProgress(t, observer, "shell-started")
				_, err = fixture.control.InterruptTurn(t.Context(), conversationID)
				require.NoError(t, err)
				readTurnFinished(t, observer, defs.TurnStatusInterrupted)
				observer.startTurn(t, "Check both commands.")
				model.next(t).reply <- e2eModelReply{tool: "list_commands", arguments: `{"executor":"openvaala"}`}
				commands := readCommandToolResult(t, observer).Commands
				require.Len(t, commands, 2)
				require.Equal(t, "exited", commands[0].Status)
				require.Equal(t, "running", commands[1].Status)
				model.next(t).reply <- e2eModelReply{text: "done"}
				readTurnFinished(t, observer, defs.TurnStatusCompleted)
			case "two directory rules":
				localWorkspace := observer.conversation.ExecutorSettings.WorkspaceDirectories[defs.LocalExecutorID]
				for _, name := range []string{"first", "second"} {
					directory := filepath.Join(localWorkspace, name)
					require.NoError(t, os.Mkdir(directory, 0700))
					require.NoError(t, os.WriteFile(filepath.Join(directory, "AGENTS.md"), []byte("RULE_"+name), 0600))
					require.NoError(t, os.WriteFile(filepath.Join(directory, "note.txt"), []byte("note body"), 0600))
				}
				first.reply <- codeModeReply(t, `for (const dir of ["first", "second", "first"]) await tools.read_file({executor: "local", path: dir + "/note.txt"}); return "read"`, 10)
				next := model.next(t)
				messages := getModelMessageTexts(next.body)
				for _, directory := range []string{"first", "second"} {
					var count int
					for _, message := range messages {
						if strings.Contains(message.text, "RULE_"+directory) {
							require.Contains(t, message.text, "local")
							require.Contains(t, message.text, filepath.Join(localWorkspace, directory, "AGENTS.md"))
							count++
						}
					}
					require.Equal(t, 1, count)
				}
				next.reply <- e2eModelReply{text: "done"}
				readTurnFinished(t, observer, defs.TurnStatusCompleted)
			}
		})
	}
}

func codeModeReply(t *testing.T, code string, waitSeconds int) e2eModelReply {
	t.Helper()
	return e2eModelReply{tool: executor.CodeExecToolName, arguments: encodeE2EArguments(t, map[string]any{
		"code":         code,
		"wait_seconds": waitSeconds,
	})}
}

func waitCodeModeSignal(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(e2eTimeout):
		t.Fatal("timed out waiting for the script tool's MCP request")
	}
}
