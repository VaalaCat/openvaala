package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/executor"
	"github.com/VaalaCat/openvaala/pkg/workspace"
	gobash "github.com/mark3labs/go-bash"
	"github.com/stretchr/testify/require"
)

type codeModeToolExecutor struct {
	executor.ToolExecutor
	call func(context.Context, *defs.Item) *executor.ExecutionFinishedEvent
}

func (e codeModeToolExecutor) CallCodeModeTool(ctx context.Context, call *defs.Item) *executor.ExecutionFinishedEvent {
	return e.call(ctx, call)
}

func (e codeModeToolExecutor) SearchCodeModeTools(_ string, limit int) []*defs.ToolDefinition {
	if limit == 0 {
		return nil
	}
	return []*defs.ToolDefinition{{
		Name:        "mcp__my-server__read",
		Description: "read a document",
		InputSchema: json.RawMessage(`{"type":"object"}`),
	}}
}

func codeModeTestResult(call *defs.Item, content string) *executor.ExecutionFinishedEvent {
	return &executor.ExecutionFinishedEvent{Result: &defs.ToolResult{
		CallID:  call.ToolCall.CallID,
		Content: json.RawMessage(content),
	}}
}

func TestCodeModeShellCommands(t *testing.T) {
	ctx := t.Context()
	outerCall := &defs.Item{
		TurnID:      "script-turn",
		ModelCallID: "script-model-call",
	}
	execution := newCodeModeExecution(codeModeToolExecutor{call: func(_ context.Context, call *defs.Item) *executor.ExecutionFinishedEvent {
		if call.TurnID != outerCall.TurnID || call.ModelCallID != outerCall.ModelCallID || call.ToolCall.CallID == "" {
			t.Errorf("unexpected call identity: %+v", call)
		}
		switch call.ToolCall.Name {
		case "read_file":
			return codeModeTestResult(call, `{"content":"1: hello"}`)
		case "mcp__my-server__read":
			return codeModeTestResult(call, `"{\"a\":1}"`)
		case "plain":
			return codeModeTestResult(call, `"hello"`)
		case "info":
			return codeModeTestResult(call, `"[INFO] done"`)
		case "echo":
			return codeModeTestResult(call, call.ToolCall.Arguments)
		case "blocked":
			result := codeModeTestResult(call, "null")
			result.Result.Error = &defs.ToolError{
				Code:    defs.ToolErrorHookStopped,
				Message: "turn stopped by hook: do not continue",
			}
			result.HookRuns = []*defs.HookRun{{
				Status:     defs.HookRunStopped,
				StopReason: "do not continue",
			}}
			return result
		}
		result := codeModeTestResult(call, "null")
		result.Result.Error = &defs.ToolError{Code: "bad", Message: "test error"}
		return result
	}}, outerCall)
	for _, tt := range []struct {
		name    string
		command string
		stdout  string
		stderr  string
		code    int
	}{
		{"js search and bracket syntax", `const found = await tools.search("read"); return [found[0], (await tools[found[0].name]({path:"a.txt"})).a]`, `[{"name":"mcp__my-server__read","description":"read a document","inputSchema":{"type":"object"}},1]` + "\n", "", 0},
		{"js search limit", `return await tools.search("read", 0)`, "[]\n", "", 0},
		{"js output and text conversion", `console.log(await tools.plain({})); console.error(await tools.info({})); console.log({hello: 1}); return undefined`, "hello\n{\"hello\":1}\n", "[INFO] done", 0},
		{"js catch", `try { await tools.fail({}) } catch (e) { return [e instanceof Error, e.message] }`, "[true,\"[bad] test error\"]\n", "", 0},
		{"js uncaught", "console.log('before');\nawait tools.fail({})", "before\n", "[bad] test error\n\tat", 1},
		{"js wrong arguments", `await tools.echo([])`, "", "工具参数必须是 JSON 对象", 1},
		{"js uncaught hook stop", `await tools.blocked()`, "", "[hook_stopped] turn stopped by hook: do not continue", 1},
		{"js catches hook stop and continues", `try { await tools.blocked() } catch (e) { console.log(e.message) } return await tools.plain()`, "[hook_stopped] turn stopped by hook: do not continue\nhello\n", "", 0},
		{"js missing await", `tools.plain({}); return "ok"`, "ok\n", "有 1 个工具调用没有等待完成，已取消，请加 await", 0},
		{"js stalled promise", `await new Promise(() => {})`, "", "Promise 无法完成", 1},
		{"js source maps disabled", "return 'ok'\n//# sourceMappingURL=/etc/hostname", "ok\n", "", 0},
		{"bash search", `tools search github issue | jq -c '.[0].inputSchema'`, "{\"type\":\"object\"}\n", "", 0},
		{"bash JSON pipe", `tools read_file '{"executor":"local","path":"go.mod"}' | jq -r .content`, "1: hello\n", "", 0},
		{"bash stdin", "tools echo - <<'EOF'\n{\"title\":\"it's broken\"}\nEOF", "{\"title\":\"it's broken\"}\n", "", 0},
		{"bash no args", "tools echo", "{}\n", "", 0},
		{"bash help", "tools --help", "tools search 关键词；tools <工具名> '<JSON>'；参数用 - 时从 stdin 读取\n", "", 0},
		{"bash wrong arguments", `tools echo '[]'`, "", "工具参数必须是 JSON 对象", 1},
		{"js stdin", "js-exec <<'EOF'\nreturn 'via stdin'\nEOF", "via stdin\n", "", 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			line := tt.command
			if strings.HasPrefix(tt.name, "js ") && tt.name != "js stdin" {
				line = "js-exec " + workspace.QuoteShellWord(line)
			}
			shell, err := gobash.New(gobash.BashOptions{CustomCommands: execution.getCommands()})
			require.NoError(t, err)
			result, err := shell.Exec(ctx, line, gobash.ExecOptions{Stdout: &stdout, Stderr: &stderr})
			require.NoError(t, err)
			require.Equal(t, tt.code, result.ExitCode)
			require.Equal(t, tt.stdout, stdout.String())
			if tt.stderr == "" {
				require.Empty(t, stderr.String())
			} else {
				require.Contains(t, stderr.String(), tt.stderr)
			}
			if tt.name == "js uncaught" {
				require.Contains(t, stderr.String(), "js-exec:2:")
			}
		})
	}
}

func TestCodeModeJavaScriptConcurrency(t *testing.T) {
	for _, tt := range []struct {
		name string
		code string
	}{
		{"parallel", `return await Promise.all([tools.sleep({}), tools.sleep({})])`},
		{"limit", `return (await Promise.all(Array.from({length:30}, () => tools.gated({})))).length`},
		{"failure cancels siblings", `await Promise.all([tools.gated({}), tools.fail({})])`},
		{"interrupt infinite loop", `while(true){}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var inFlight, peak atomic.Int32
			started, release, canceled := make(chan struct{}), make(chan struct{}), make(chan struct{})
			execution := newCodeModeExecution(codeModeToolExecutor{call: func(ctx context.Context, call *defs.Item) *executor.ExecutionFinishedEvent {
				switch call.ToolCall.Name {
				case "sleep":
					time.Sleep(200 * time.Millisecond)
				case "gated":
					count := inFlight.Add(1)
					defer inFlight.Add(-1)
					for prior := peak.Load(); prior < count && !peak.CompareAndSwap(prior, count); prior = peak.Load() {
					}
					if tt.name == "limit" && count == 10 {
						select {
						case <-release:
						default:
							close(release)
						}
					}
					if tt.name == "failure cancels siblings" {
						close(started)
					}
					select {
					case <-release:
					case <-ctx.Done():
						if tt.name == "failure cancels siblings" {
							close(canceled)
						}
					}
				case "fail":
					<-started
					result := codeModeTestResult(call, "null")
					result.Result.Error = &defs.ToolError{Code: "failed", Message: "script test"}
					return result
				}
				return codeModeTestResult(call, "1")
			}}, &defs.Item{})
			shell, err := gobash.New(gobash.BashOptions{CustomCommands: execution.getCommands()})
			require.NoError(t, err)
			timeout := 5 * time.Second
			if tt.name == "interrupt infinite loop" {
				timeout = time.Second
			}
			ctx, cancel := context.WithTimeout(t.Context(), timeout)
			defer cancel()
			startedAt := time.Now()
			var stdout, stderr bytes.Buffer
			result, err := shell.Exec(ctx, "js-exec "+workspace.QuoteShellWord(tt.code), gobash.ExecOptions{Stdout: &stdout, Stderr: &stderr})
			switch tt.name {
			case "parallel":
				require.NoError(t, err)
				require.Zero(t, result.ExitCode)
				require.Equal(t, "[1,1]\n", stdout.String())
				require.Less(t, time.Since(startedAt), 350*time.Millisecond)
			case "limit":
				require.NoError(t, err)
				require.Equal(t, "30\n", stdout.String())
				require.EqualValues(t, 10, peak.Load())
			case "failure cancels siblings":
				require.NoError(t, err)
				require.NoError(t, ctx.Err())
				require.Equal(t, 1, result.ExitCode)
				require.Contains(t, stderr.String(), "[failed] script test")
				select {
				case <-canceled:
				default:
					t.Fatal("script exited before its sibling tool was canceled")
				}
			case "interrupt infinite loop":
				require.ErrorIs(t, ctx.Err(), context.DeadlineExceeded, fmt.Sprintf("result=%+v err=%v", result, err))
				require.Contains(t, stderr.String(), "context deadline exceeded")
			}
		})
	}
}

func TestCodeModeConsoleOutputLimit(t *testing.T) {
	execution := newCodeModeExecution(nil, &defs.Item{})
	shell, err := gobash.New(gobash.BashOptions{
		CustomCommands:  execution.getCommands(),
		ExecutionLimits: &gobash.ExecutionLimits{MaxOutputSize: new(4)},
	})
	require.NoError(t, err)
	var stdout bytes.Buffer
	_, err = shell.Exec(t.Context(), `js-exec 'console.log("123456789")'`, gobash.ExecOptions{Stdout: &stdout})
	require.ErrorContains(t, err, "MaxOutputSize")
	require.Equal(t, "1234", stdout.String())
}
