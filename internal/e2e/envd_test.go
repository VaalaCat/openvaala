//go:build linux || darwin

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/VaalaCat/openvaala/internal/envdlink"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/skill"
	worldpeer "github.com/VaalaCat/openvaala/pkg/world/peer"
	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestEnvdConnect 从真实进程连接 serve，执行命令，交互并验证令牌撤销。
func TestEnvdConnect(t *testing.T) {
	binary := buildOpenVaala(t)
	envd := filepath.Join(t.TempDir(), "openvaala-envd")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", envd, "../../cmd/openvaala-envd")
	output, err := build.CombinedOutput()
	require.NoError(t, err, "%s", output)
	alias := filepath.Join(t.TempDir(), "openvaala-envd")
	require.NoError(t, os.Symlink(binary, alias))
	for _, tc := range []struct {
		name, binary string
		relay        bool
	}{{"websocket", envd, false}, {"relay", envd, true}, {"main_alias", alias, false}} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 创建没有机器资料的 Executor，使用 serve 分配的令牌拨号。
			var fixture *conversationManagementFixture
			var remoteURL string
			if tc.relay {
				remote := startRemoteRuntime(t)
				fixture, remoteURL = remote.node, remote.link
			} else {
				fixture = newConversationManagementFixture(t, binary)
			}
			machineCtx, stopMachine := context.WithCancel(t.Context())
			defer stopMachine()
			ctx, cancelSetup := context.WithTimeout(t.Context(), e2eTimeout)
			defer cancelSetup()
			control := fixture.control
			root := t.TempDir()
			const id = "reverse"
			_, err := control.SetExecutor(ctx, defs.ExecutorConfig{ID: id, Kind: defs.ExecutorKindEnvd, Description: "envd test machine", WorkspaceDirectory: root, Envd: &defs.EnvdExecutorConfig{OfflineWait: "200ms"}})
			require.NoError(t, err)
			list, err := control.ListExecutors(ctx)
			require.NoError(t, err)
			require.True(t, slices.ContainsFunc(list, func(e conversation.ExecutorDetails) bool { return e.ID == id && e.Status == defs.EnvdNeverConnected }))
			server, err := getE2EServerConnection(getE2EServerConnectionPath(fixture.config))
			require.NoError(t, err)
			serverURL := server.URL
			if tc.relay {
				serverURL = remoteURL
			}
			commands, err := control.GetExecutorConnectCommands(ctx, id, serverURL)
			require.NoError(t, err)
			link, err := url.Parse(commands.Link)
			require.NoError(t, err)
			fragment, err := url.ParseQuery(link.Fragment)
			require.NoError(t, err)
			machineToken := fragment.Get("token")
			require.Len(t, machineToken, 64)
			var disconnect func() func()
			var cutRead atomic.Bool
			readCut := make(chan func(), 1)
			var mcpConfig string
			var pageURL, browserParent string
			testBrowser := false
			if tc.name == "websocket" {
				proxy, cut := newEnvdTestProxy(t, link, func(frame []byte, cut func() func()) {
					if bytes.Contains(frame, []byte(`"method":"read_file"`)) && bytes.Contains(frame, []byte("AGENTS.md")) && cutRead.CompareAndSwap(true, false) {
						readCut <- cut()
					}
				})
				link.Host = proxy
				disconnect = cut
				mcp := buildFakeMCPServer(t)
				launcher := filepath.Join(root, "envdprobe")
				script := fmt.Sprintf("#!/bin/sh\nprintf 'start\n' >> %q\nexec %q \"$@\"\n", filepath.Join(root, "mcp-starts"), mcp)
				require.NoError(t, os.WriteFile(launcher, []byte(script), 0700))
				mcpConfig = fmt.Sprintf("id: envdprobe\ntype: stdio\ncommand: %q\nexecutors: [%s]\n", launcher, id)
				fixture.writeConfigFiles(t, map[string]string{
					"agents/direct-mcp.yaml":     strings.Replace(directMCPAgentFile, "name: assistant", "name: direct-mcp", 1),
					"mcp_servers/envdprobe.yaml": mcpConfig,
				})
				_, err = control.ReloadConfig(ctx)
				require.NoError(t, err)
				if browser, browserErr := exec.LookPath("agent-browser"); browserErr == nil {
					testBrowser = true
					pageURL, browserParent = prepareEnvdBrowser(t, root, browser)
				}
			}
			process := exec.CommandContext(machineCtx, tc.binary, "envd", "connect", link.String(), "--envd-config", filepath.Join(t.TempDir(), "envd.yaml"))
			if testBrowser {
				process.Env = append(os.Environ(), "PATH="+root+string(os.PathListSeparator)+os.Getenv("PATH"))
			}
			var diagnostic e2eOutput
			process.Stderr = &diagnostic
			require.NoError(t, process.Start())
			done := make(chan error, 1)
			go func(process *exec.Cmd, done chan error) { done <- process.Wait(); close(done) }(process, done)
			defer func() { stopMachine(); <-done }()
			require.Eventually(t, func() bool {
				list, err = control.ListExecutors(ctx)
				return err == nil && slices.ContainsFunc(list, func(e conversation.ExecutorDetails) bool { return e.ID == id && e.Status == defs.EnvdOnline })
			}, 4*time.Second, 20*time.Millisecond, "%s", diagnostic.String())

			// 2. 运行命令、重载配置、检查文件及不存在的工作目录，再打开 PTY。
			command := &runtime.ExecutorExecRequest{ExecutorID: id, Command: "sh", Args: []string{"-c", "printf begin; touch running; sleep 0.5; printf end; printf 'hello envd\n' > check.txt"}}
			result := make(chan runtime.ExecutorExecResult, 1)
			execErr := make(chan error, 1)
			go func() { r, err := control.Exec(ctx, command); result <- r; execErr <- err }()
			require.Eventually(t, func() bool { _, err := os.Stat(filepath.Join(root, "running")); return err == nil }, time.Second, 10*time.Millisecond)
			_, err = control.ReloadConfig(ctx)
			require.NoError(t, err)
			require.NoError(t, <-execErr)
			require.Equal(t, "beginend", (<-result).Stdout)
			record, err := control.CreateConversation(ctx, &runtimeclient.CreateConversationRequest{
				AgentName: "assistant", ExecutorSettings: defs.ExecutorSettings{DefaultExecutorID: id},
			})
			require.NoError(t, err)
			if tc.name == "websocket" {
				t.Run("attachments", func(t *testing.T) {
					ctx, cancel := context.WithTimeout(t.Context(), e2eTimeout)
					defer cancel()
					data := []byte("envd attachment data")
					result, err := control.UploadAttachmentChunk(ctx, &runtimeprotocol.UploadAttachmentChunkParams{ConversationID: record.ID, ExecutorID: id, UploadID: "d8274f18-872c-4a02-854b-37c1ec353426", FileName: "note.txt", MimeType: "text/plain", Data: data, Final: true})
					require.NoError(t, err)
					require.NotNil(t, result.Attachment)
					got, err := os.ReadFile(result.Attachment.Path)
					require.NoError(t, err)
					require.Equal(t, data, got)
					t.Cleanup(func() { _ = os.Remove(result.Attachment.Path) })
				})
			}
			location := defs.FileLocation{ConversationID: record.ID, SessionID: record.RootSessionID, ExecutorID: id, Path: "check.txt"}
			file, err := control.ReadFile(ctx, &runtime.ReadFileParams{Location: location})
			require.NoError(t, err)
			require.Equal(t, "hello envd\n", file.Content)
			_, err = control.WriteFile(ctx, &runtime.WriteFileParams{Location: location, Content: "hello envd changed\n", BaseRevision: file.Revision})
			require.NoError(t, err)
			for _, tool := range []struct{ name, pattern, want string }{
				{"glob", `{"pattern":"*.txt","limit":10}`, `"check.txt"`},
				{"grep", `{"pattern":"envd changed","limit":10}`, "hello envd changed"},
			} {
				result, err := control.CallExecutorTool(ctx, &runtimeprotocol.CallExecutorToolParams{
					CollaborationSource: runtimeprotocol.CollaborationSource{ConversationID: record.ID, SourceSessionID: record.RootSessionID},
					Name:                tool.name, Arguments: json.RawMessage(tool.pattern),
				})
				require.NoError(t, err)
				require.Nil(t, result.Error)
				require.Contains(t, string(result.Content), tool.want)
			}
			command = &runtime.ExecutorExecRequest{ExecutorID: id, Cwd: filepath.Join(root, "missing"), Command: "true"}
			_, err = control.Exec(ctx, command)
			require.Error(t, err)
			terminal, err := control.OpenTerminal(ctx, &runtimeclient.TerminalOpenRequest{ExecutorID: id, Directory: root})
			require.NoError(t, err)
			require.NoError(t, control.SendTerminalInput(ctx, terminal.TerminalID, []byte("cat check.txt\n")))
			require.Eventually(t, func() bool {
				capture, err := control.CaptureTerminal(ctx, &runtimeprotocol.TerminalCaptureParams{TerminalParams: runtimeprotocol.TerminalParams{TerminalID: terminal.TerminalID}})
				return err == nil && strings.Contains(capture.Text, "hello envd")
			}, 2*time.Second, 20*time.Millisecond)
			cancelSetup()
			if disconnect != nil {
				t.Run("offline_file_requests_do_not_block_conversation", func(t *testing.T) {
					ctx, cancel := context.WithTimeout(t.Context(), e2eTimeout)
					defer cancel()
					// 1. 用另一个本机会话和已准备好的远程工作区模拟文件面板。
					local, err := control.CreateConversation(ctx, &runtimeclient.CreateConversationRequest{AgentName: "assistant", ExecutorSettings: defs.ExecutorSettings{DefaultExecutorID: defs.LocalExecutorID}})
					require.NoError(t, err)
					remoteObserver := openRuntimeObserver(t, fixture.config, record.ID)
					defer remoteObserver.stop()
					localObserver := openRuntimeObserver(t, fixture.config, local.ID)
					defer localObserver.stop()
					_, err = control.SetExecutor(ctx, defs.ExecutorConfig{ID: id, Kind: defs.ExecutorKindEnvd, Description: "envd test machine", WorkspaceDirectory: root, Envd: &defs.EnvdExecutorConfig{OfflineWait: "30s"}})
					require.NoError(t, err)
					defer func() {
						_, err := control.SetExecutor(ctx, defs.ExecutorConfig{ID: id, Kind: defs.ExecutorKindEnvd, Description: "envd test machine", WorkspaceDirectory: root, Envd: &defs.EnvdExecutorConfig{OfflineWait: "200ms"}})
						require.NoError(t, err)
					}()
					resume := disconnect()
					defer func() { resume(); waitEnvdStatus(t, ctx, control, id, defs.EnvdOnline) }()
					waitEnvdStatus(t, ctx, control, id, defs.EnvdOffline)
					// 2. 一条客户端连接连续发文件、Git、本机会话请求；用 ID 识别各自回复。
					var dialer worldpeer.PeerDialer
					conn, _, err := dialer.DialRPC(ctx, server.URL, server.Token, nil)
					require.NoError(t, err)
					defer conn.Close()
					send := func(requestID int, method string, params any) {
						t.Helper()
						body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": requestID, "method": method, "params": params})
						require.NoError(t, err)
						require.NoError(t, conn.WriteMessage(ctx, body))
					}
					read := func() runtimeprotocol.JSONRPCMessage {
						t.Helper()
						readCtx, cancelRead := context.WithTimeout(ctx, 3*time.Second)
						defer cancelRead()
						body, err := conn.ReadMessage(readCtx)
						require.NoError(t, err)
						var response runtimeprotocol.JSONRPCMessage
						require.NoError(t, json.Unmarshal(body, &response))
						return response
					}
					send(1, "initialize", runtimeprotocol.InitializeParams{ProtocolVersion: runtimeprotocol.ProtocolVersion})
					require.Nil(t, read().Error)
					rootLocation := location
					rootLocation.Path = ""
					send(2, "file/list", runtime.ListFilesParams{Location: rootLocation})
					send(3, "git/status", runtime.GitStatusParams{Location: rootLocation})
					send(4, "conversation/read", runtimeprotocol.ConversationParams{ConversationID: local.ID})
					for index, conversationID := range []defs.ConversationID{record.ID, local.ID} {
						send(5+index, "conversation/submitInput", runtimeprotocol.SubmitInputParams{ConversationID: conversationID, Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: "while files are offline"}}}})
					}
					// 3. 只检查回复顺序：文件与 Git 请求仍在等待远程机器时，对话请求先返回。
					seen := make(map[string]bool)
					for range 3 {
						response := read()
						id := string(response.ID)
						require.Contains(t, []string{"4", "5", "6"}, id)
						require.Nil(t, response.Error)
						seen[id] = true
					}
					require.Len(t, seen, 3)
					resume()
					for range 2 {
						fixture.model.next(t).reply <- e2eModelReply{text: "done"}
					}
					readTurnFinished(t, remoteObserver, defs.TurnStatusCompleted)
					readTurnFinished(t, localObserver, defs.TurnStatusCompleted)
				})
				observer := openRuntimeObserver(t, fixture.config, record.ID)
				if testBrowser {
					t.Run("browser", func(t *testing.T) {
						ctx, cancel := context.WithTimeout(t.Context(), e2eTimeout)
						defer cancel()
						testEnvdBrowser(t, ctx, fixture, record.ID, id, root, pageURL, browserParent, process.Process.Pid, disconnect)
					})
				} else {
					t.Log("agent-browser unavailable; browser check skipped")
				}
				t.Run("mcp_reconnect", func(t *testing.T) {
					ctx, cancel := context.WithTimeout(t.Context(), e2eTimeout)
					defer cancel()
					callTool := func(name, args string) *defs.ToolResult {
						t.Helper()
						result, err := control.CallExecutorTool(ctx, &runtimeprotocol.CallExecutorToolParams{
							CollaborationSource: runtimeprotocol.CollaborationSource{ConversationID: record.ID, SourceSessionID: record.RootSessionID},
							Name:                name, Arguments: json.RawMessage(args),
						})
						require.NoError(t, err)
						return &result
					}
					pid := callEnvdMCPPID(t, fixture, observer)
					if goruntime.GOOS == "linux" {
						stat, err := os.ReadFile(fmt.Sprintf("/proc/%s/stat", pid))
						require.NoError(t, err)
						_, tail, _ := strings.Cut(string(stat), ") ")
						require.Equal(t, strconv.Itoa(process.Process.Pid), strings.Fields(tail)[1])
					}
					statusClient, stopStatus := newE2ERuntimeClient(t, fixture.config)
					defer stopStatus()
					status, err := statusClient.SubscribeExecutorStatus(ctx, id)
					require.NoError(t, err)
					require.Equal(t, defs.EnvdOnline, status)
					started := callTool("bash", `{"command":"stty -echo; printf 'before\\n'; IFS= read -r line; printf '%s\\n' \"$line\"","interactive":true,"wait_seconds":0}`)
					require.Nil(t, started.Error)
					var command struct {
						ID string `json:"command_id"`
					}
					require.NoError(t, json.Unmarshal(started.Content, &command))
					require.NotEmpty(t, command.ID)
					readArgs := fmt.Sprintf(`{"command_id":%q,"wait_seconds":0}`, command.ID)
					inputArgs := func(chars string) string { return fmt.Sprintf(`{"command_id":%q,"chars":%q}`, command.ID, chars) }
					// 一整窗输入已到 envd，但程序读完首字节就停，剩余写入不能提前确认。
					var blocked struct {
						ID string `json:"command_id"`
					}
					blockedStart := callTool("bash", `{"command":"stty raw -echo; dd bs=1 count=1 of=/dev/null 2>/dev/null; touch stdin-full; while :; do sleep 1; done","interactive":true,"wait_seconds":0}`)
					require.Nil(t, blockedStart.Error)
					require.NoError(t, json.Unmarshal(blockedStart.Content, &blocked))
					type stdinReply struct {
						result defs.ToolResult
						err    error
					}
					written := make(chan stdinReply, 1)
					go func() {
						result, err := control.CallExecutorTool(ctx, &runtimeprotocol.CallExecutorToolParams{
							CollaborationSource: runtimeprotocol.CollaborationSource{ConversationID: record.ID, SourceSessionID: record.RootSessionID},
							Name:                "write_stdin", Arguments: json.RawMessage(fmt.Sprintf(`{"command_id":%q,"chars":%q}`, blocked.ID, strings.Repeat("x", 1<<20))),
						})
						written <- stdinReply{result, err}
					}()
					require.Eventually(t, func() bool { _, err := os.Stat(filepath.Join(root, "stdin-full")); return err == nil }, 2*time.Second, 10*time.Millisecond)
					resume := disconnect()
					defer resume()
					waitStatus := func(want defs.EnvdStatus) {
						deadline := time.NewTimer(4 * time.Second)
						defer deadline.Stop()
						for {
							select {
							case event := <-statusClient.Events():
								if update, ok := event.(*runtimeclient.ExecutorStatusChanged); ok && update.ExecutorID == id && update.Status == want {
									return
								}
							case <-deadline.C:
								t.Fatalf("missing envd status notification: %s", want)
							}
						}
					}
					waitStatus(defs.EnvdOffline)
					full := <-written
					require.NoError(t, full.err)
					require.Equal(t, &defs.ToolError{Code: "outcome_unknown", Message: "reverse disconnected and no result arrived within 200ms. The operation may or may not have run."}, full.result.Error)
					stopArgs := fmt.Sprintf(`{"command_id":%q}`, blocked.ID)
					stopped := callTool("stop_command", stopArgs)
					require.Equal(t, &defs.ToolError{Code: "executor_offline", Message: "reverse is offline (waited 200ms). The stop request will be sent after it reconnects."}, stopped.Error)
					stopCtx, cancelStop := context.WithTimeout(ctx, time.Second)
					defer cancelStop()
					again, err := control.CallExecutorTool(stopCtx, &runtimeprotocol.CallExecutorToolParams{
						CollaborationSource: runtimeprotocol.CollaborationSource{ConversationID: record.ID, SourceSessionID: record.RootSessionID},
						Name:                "stop_command", Arguments: json.RawMessage(stopArgs),
					})
					require.NoError(t, err, "second stop must not wait for the machine to reconnect")
					require.Equal(t, stopped.Error, again.Error)
					input := callTool("write_stdin", inputArgs("not-sent\n"))
					require.Equal(t, &defs.ToolError{Code: "executor_offline", Message: "reverse is offline (waited 200ms). The operation was not sent."}, input.Error)
					page := callTool("read_command_output", readArgs)
					require.Nil(t, page.Error)
					require.Contains(t, string(page.Content), `"status":"disconnected"`)
					require.Contains(t, string(page.Content), `"exit_code":null`)
					require.Equal(t, "reverse is disconnected and reconnecting. This is the state before the disconnect; the command may still be running or may have finished. Missed output will be available after reconnecting.", page.Notice)
					t.Logf("offline command: %s; notice: %s", page.Content, page.Notice)
					file := callTool("read_file", `{"path":"check.txt"}`)
					require.Equal(t, &defs.ToolError{Code: "executor_offline", Message: "reverse is offline (waited 200ms). The operation was not sent."}, file.Error)
					t.Logf("offline operation: %+v", file.Error)
					// 新对话不等机器；重连后同一对话重新读取项目规则和 Skill。
					skillDir := filepath.Join(root, ".agents", "skills", "reconnect-probe")
					require.NoError(t, os.MkdirAll(skillDir, 0700))
					require.NoError(t, os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: reconnect-probe\ndescription: Project skill after envd reconnect\n---\nTest skill.\n"), 0600))
					require.NoError(t, os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte("Project rule after envd reconnect\n"), 0600))
					openedAt := time.Now()
					fresh, err := control.CreateConversation(ctx, &runtimeclient.CreateConversationRequest{AgentName: "direct-mcp", ExecutorSettings: defs.ExecutorSettings{DefaultExecutorID: id}})
					require.NoError(t, err)
					watcher := openRuntimeObserver(t, fixture.config, fresh.ID)
					defer watcher.stop()
					request, _ := fixture.runTurn(t, watcher, "Reply with the machine offline", e2eModelReply{text: "done"})
					require.Less(t, time.Since(openedAt), time.Second)
					requestJSON, err := json.Marshal(request.body)
					require.NoError(t, err)
					require.NotContains(t, string(requestJSON), "Project skill after envd reconnect")
					require.NotContains(t, string(requestJSON), "Project rule after envd reconnect")
					require.NotContains(t, getModelToolNames(request.body), "mcp__envdprobe__pid")
					resume()
					waitStatus(defs.EnvdOnline)
					stopped = callTool("read_command_output", fmt.Sprintf(`{"command_id":%q,"wait_seconds":2}`, blocked.ID))
					require.Nil(t, stopped.Error)
					require.Contains(t, string(stopped.Content), `"status":"exited"`)
					require.Contains(t, string(stopped.Content), `"stop_reason":"stopped"`)
					input = callTool("write_stdin", inputArgs("after\n"))
					require.Nil(t, input.Error)
					require.Contains(t, string(input.Content), `"written_bytes":6`)
					require.Eventually(t, func() bool {
						page = callTool("read_command_output", readArgs)
						return page.Error == nil && strings.Contains(string(page.Content), `"status":"exited"`)
					}, time.Second, 20*time.Millisecond)
					require.Empty(t, page.Notice)
					require.Contains(t, string(page.Content), `"output":"before\r\nafter\r\n"`)
					t.Logf("resumed command: %s", page.Content)
					require.Equal(t, pid, callEnvdMCPPID(t, fixture, observer))
					require.Eventually(t, func() bool {
						skills, err := control.GetSkills(ctx, &runtimeclient.GetSkillsRequest{ConversationID: fresh.ID})
						return err == nil && slices.ContainsFunc(skills, func(s skill.SkillInfo) bool { return s.Name == "reconnect-probe" })
					}, 2*time.Second, 20*time.Millisecond)
					request, _ = fixture.runTurn(t, watcher, "Reply after the machine reconnects", e2eModelReply{text: "done"})
					requestJSON, err = json.Marshal(request.body)
					require.NoError(t, err)
					require.Contains(t, string(requestJSON), "Project skill after envd reconnect")
					require.Contains(t, string(requestJSON), "Project rule after envd reconnect")
					require.Contains(t, getModelToolNames(request.body), "mcp__envdprobe__pid")
					watcher.stop()
					require.NoError(t, control.DeleteConversation(ctx, &runtimeclient.DeleteConversationRequest{ConversationID: fresh.ID}))
					require.NoError(t, os.RemoveAll(filepath.Join(root, ".agents")))
					require.NoError(t, os.Remove(filepath.Join(root, "AGENTS.md")))
				})
				t.Run("mcp_call_across_disconnect", func(t *testing.T) {
					for _, restart := range []bool{false, true} {
						name := "late_reply"
						if restart {
							name = "restart"
						}
						t.Run(name, func(t *testing.T) {
							ctx, cancel := context.WithTimeout(t.Context(), e2eTimeout)
							defer cancel()
							if restart {
								_, err := control.SetExecutor(ctx, defs.ExecutorConfig{ID: id, Kind: defs.ExecutorKindEnvd, Description: "envd test machine", WorkspaceDirectory: root, Envd: &defs.EnvdExecutorConfig{OfflineWait: "2s"}})
								require.NoError(t, err)
							}
							started, release, finished := filepath.Join(root, name+"-started"), filepath.Join(root, name+"-release"), filepath.Join(root, name+"-finished")
							observer.startTurn(t, "Call the remote MCP tool")
							first := fixture.model.next(t)
							first.reply <- e2eModelReply{tool: "mcp__envdprobe__slow", arguments: fmt.Sprintf(`{"started":%q,"release":%q,"finished":%q}`, started, release, finished)}
							waitForFile := func(path string) {
								t.Helper()
								require.Eventually(t, func() bool { _, err := os.Stat(path); return err == nil }, 2*time.Second, 10*time.Millisecond)
							}
							waitForFile(started)
							resume := disconnect()
							defer resume()
							if restart {
								require.NoError(t, process.Process.Signal(syscall.SIGTERM))
								<-done
								resume()
								process = exec.CommandContext(machineCtx, tc.binary, "envd", "connect", link.String(), "--envd-config", filepath.Join(t.TempDir(), "envd.yaml"))
								process.Stderr = &diagnostic
								require.NoError(t, process.Start())
								restarted, exited := process, make(chan error, 1)
								done = exited
								go func() { exited <- restarted.Wait(); close(exited) }()
							}
							second := fixture.model.next(t)
							result := getModelToolResult(t, second.body)
							second.reply <- e2eModelReply{text: "done"}
							readTurnFinished(t, observer, defs.TurnStatusCompleted)
							want := "reverse disconnected and no result arrived within 200ms. The operation may or may not have run."
							if restart {
								want = "openvaala-envd on reverse restarted before a result arrived. The operation may or may not have run."
							} else {
								require.NoError(t, os.WriteFile(release, nil, 0600))
								waitForFile(finished)
								resume()
							}
							waitEnvdStatus(t, ctx, control, id, defs.EnvdOnline)
							if restart {
								terminal, err = control.OpenTerminal(ctx, &runtimeclient.TerminalOpenRequest{ExecutorID: id, Directory: root})
								require.NoError(t, err)
							}
							// 迟来的结果不能被交给下一次不同的 MCP 工具调用。
							require.NotEmpty(t, callEnvdMCPPID(t, fixture, observer))
							require.Equal(t, &defs.ToolError{Code: "outcome_unknown", Message: want}, result.Error)
						})
					}
				})
				t.Run("mcp_revocation", func(t *testing.T) {
					ctx, cancel := context.WithTimeout(t.Context(), e2eTimeout)
					defer cancel()
					marker := filepath.Join(root, "mcp-starts")
					before, err := os.ReadFile(marker)
					require.NoError(t, err)
					config := defs.ExecutorConfig{ID: id, Kind: defs.ExecutorKindEnvd, Description: "envd test machine", WorkspaceDirectory: root}
					revoked := config
					revoked.Capabilities = []defs.ExecutorCapability{defs.ExecutorCapabilityFile}
					_, err = control.SetExecutor(ctx, revoked)
					require.NoError(t, err)
					defer func() { _, err := control.SetExecutor(ctx, config); require.NoError(t, err) }()
					fresh, err := control.CreateConversation(ctx, &runtimeclient.CreateConversationRequest{AgentName: "assistant", ExecutorSettings: defs.ExecutorSettings{DefaultExecutorID: id}})
					require.NoError(t, err)
					watcher := openRuntimeObserver(t, fixture.config, fresh.ID)
					defer watcher.stop()
					watcher.startTurn(t, "Try the revoked MCP tool")
					fixture.model.next(t).reply <- e2eModelReply{tool: "mcp__envdprobe__pid", arguments: `{}`}
					request := fixture.model.next(t)
					result := getModelToolResult(t, request.body)
					require.NotNil(t, result.Error)
					require.Equal(t, "tool_not_found", result.Error.Code)
					request.reply <- e2eModelReply{text: "done"}
					readTurnFinished(t, watcher, defs.TurnStatusCompleted)
					after, err := os.ReadFile(marker)
					require.NoError(t, err)
					require.Equal(t, before, after)
				})
				observer.stop()
				t.Run("offline_mcp_reload", func(t *testing.T) {
					ctx, cancel := context.WithTimeout(t.Context(), e2eTimeout)
					defer cancel()
					fixture.writeConfigFiles(t, map[string]string{"mcp_servers/envdprobe.yaml": mcpConfig + "required: true\n"})
					_, err := control.ReloadConfig(ctx)
					require.NoError(t, err)
					watcher := openRuntimeObserver(t, fixture.config, record.ID)
					defer watcher.stop()
					pid := callEnvdMCPPID(t, fixture, watcher)
					resume := disconnect()
					defer resume()
					waitEnvdStatus(t, ctx, control, id, defs.EnvdOffline)
					t.Run("required_tools", func(t *testing.T) {
						watcher.startTurn(t, "Required MCP is offline")
						readTurnFinished(t, watcher, defs.TurnStatusFailed)
					})
					require.NoError(t, os.Remove(filepath.Join(filepath.Dir(fixture.config), "mcp_servers", "envdprobe.yaml")))
					reloadCtx, cancelReload := context.WithTimeout(ctx, time.Second)
					defer cancelReload()
					_, err = control.ReloadConfig(reloadCtx)
					require.NoError(t, err)
					resume()
					waitEnvdStatus(t, ctx, control, id, defs.EnvdOnline)
					require.Eventually(t, func() bool {
						return exec.CommandContext(ctx, "kill", "-0", pid).Run() != nil
					}, 2*time.Second, 20*time.Millisecond, "old MCP process %s did not exit", pid)
				})
				t.Run("disconnect_reading_agents_instructions", func(t *testing.T) {
					ctx, cancel := context.WithTimeout(t.Context(), e2eTimeout)
					defer cancel()
					// 以 2 秒离线等待区分普通文件请求和立即放弃的自动读取。
					_, err := control.SetExecutor(ctx, defs.ExecutorConfig{ID: id, Kind: defs.ExecutorKindEnvd, Description: "envd test machine", WorkspaceDirectory: root, Envd: &defs.EnvdExecutorConfig{OfflineWait: "2s"}})
					require.NoError(t, err)
					watcher := openRuntimeObserver(t, fixture.config, record.ID)
					defer watcher.stop()
					cutRead.Store(true)
					defer cutRead.Store(false)
					watcher.startTurn(t, "Reply even if reading the machine instructions disconnects")
					var resume func()
					select {
					case resume = <-readCut:
						defer resume()
					case <-time.After(time.Second):
						t.Fatal("did not observe an AGENTS.md read")
					}
					select {
					case request := <-fixture.model.requests:
						request.reply <- e2eModelReply{text: "done"}
					case <-time.After(time.Second):
						t.Fatal("model still waiting for the disconnected AGENTS.md read")
					}
					readTurnFinished(t, watcher, defs.TurnStatusCompleted)
					resume()
					waitEnvdStatus(t, ctx, control, id, defs.EnvdOnline)
				})
			}
			if disconnect != nil {
				t.Run("update_with_open_conversation", func(t *testing.T) {
					observer := openRuntimeObserver(t, fixture.config, record.ID)
					defer observer.stop()
					for _, offline := range []bool{false, true} {
						t.Run(map[bool]string{false: "online", true: "offline"}[offline], func(t *testing.T) {
							ctx, cancel := context.WithTimeout(t.Context(), e2eTimeout)
							defer cancel()
							update := defs.ExecutorConfig{ID: id, Kind: defs.ExecutorKindEnvd, Description: "envd updated", WorkspaceDirectory: root, Envd: &defs.EnvdExecutorConfig{OfflineKeep: "45m"}}
							if offline {
								resume := disconnect()
								defer resume()
								require.Eventually(t, func() bool {
									entries, err := control.ListExecutors(ctx)
									return err == nil && slices.ContainsFunc(entries, func(e conversation.ExecutorDetails) bool { return e.ID == id && e.Status == defs.EnvdOffline })
								}, 4*time.Second, 10*time.Millisecond)
								update.Description = "envd updated while offline"
								update.Envd = nil
							}
							saveCtx, stopSave := context.WithTimeout(ctx, time.Second)
							defer stopSave()
							result := make(chan error, 1)
							go func() { _, err := control.SetExecutor(saveCtx, update); result <- err }()
							if !offline {
								for range 3 {
									read, err := observer.client.ReadFile(ctx, &runtime.ReadFileParams{Location: location})
									require.NoError(t, err)
									require.Equal(t, "hello envd changed\n", read.Content)
								}
							}
							require.NoError(t, <-result)
						})
					}
					ctx, cancel := context.WithTimeout(t.Context(), e2eTimeout)
					defer cancel()
					require.Eventually(t, func() bool {
						entries, err := control.ListExecutors(ctx)
						return err == nil && slices.ContainsFunc(entries, func(e conversation.ExecutorDetails) bool { return e.ID == id && e.Status == defs.EnvdOnline })
					}, 4*time.Second, 20*time.Millisecond)
				})
			}
			if tc.name == "websocket" {
				t.Run("file_only", func(t *testing.T) {
					ctx, cancel := context.WithTimeout(t.Context(), e2eTimeout)
					defer cancel()
					_, err := control.SetExecutor(ctx, defs.ExecutorConfig{ID: id, Kind: defs.ExecutorKindEnvd, Description: "envd test machine", WorkspaceDirectory: root, Capabilities: []defs.ExecutorCapability{defs.ExecutorCapabilityFile}})
					require.NoError(t, err)
					// 文件专用执行器接受配置根内的对话工作目录，而不是用请求替换配置根。
					_, err = control.CreateConversation(ctx, &runtimeclient.CreateConversationRequest{AgentName: "assistant", ExecutorSettings: defs.ExecutorSettings{DefaultExecutorID: id, WorkspaceDirectories: map[string]string{id: t.TempDir()}}})
					require.ErrorContains(t, err, "outside the workspace root")
				})
			}
			// 3. 清空权限后拒绝新操作，不结束已有终端。
			ctx, cancelFinal := context.WithTimeout(t.Context(), e2eTimeout)
			defer cancelFinal()
			_, err = control.SetExecutor(ctx, defs.ExecutorConfig{ID: id, Kind: defs.ExecutorKindEnvd, Description: "envd test machine", WorkspaceDirectory: root, Capabilities: []defs.ExecutorCapability{}})
			require.NoError(t, err)
			_, err = control.Exec(ctx, &runtime.ExecutorExecRequest{ExecutorID: id, Command: "true"})
			require.Error(t, err)
			_, err = control.ReadFile(ctx, &runtime.ReadFileParams{Location: location})
			require.Error(t, err)
			_, err = control.OpenTerminal(ctx, &runtimeclient.TerminalOpenRequest{ExecutorID: id, Directory: root})
			require.Error(t, err)
			require.NoError(t, control.SendTerminalInput(ctx, terminal.TerminalID, []byte("printf 'terminal-%s\\n' 43\n")))
			require.EventuallyWithT(t, func(c *assert.CollectT) {
				capture, err := control.CaptureTerminal(ctx, &runtimeprotocol.TerminalCaptureParams{TerminalParams: runtimeprotocol.TerminalParams{TerminalID: terminal.TerminalID}})
				require.NoError(c, err)
				require.Contains(c, capture.Text, "terminal-43")
			}, 2*time.Second, 20*time.Millisecond)

			// 4. 直连和 World 都不能把机器令牌当作客户端令牌。
			var target *worldpeer.RemoteAccessTarget
			if tc.relay {
				parsed, err := worldpeer.ParseRemoteAccessURL(link.String())
				require.NoError(t, err)
				target = &parsed
			}
			var dialer worldpeer.PeerDialer
			conn, _, err := dialer.DialRPC(ctx, server.URL, machineToken, target)
			require.NoError(t, err)
			if target != nil {
				require.NoError(t, worldpeer.WriteRPCToken(ctx, conn, machineToken))
				require.NoError(t, worldpeer.ReadRPCAuthentication(ctx, conn))
			}
			require.NoError(t, conn.WriteMessage(ctx, []byte(`{"jsonrpc":"2.0","id":1,"method":"conversation/list","params":{}}`)))
			authCtx, stop := context.WithTimeout(ctx, time.Second)
			defer stop()
			payload, err := conn.ReadMessage(authCtx)
			conn.Close()
			if err == nil {
				var rejected envdlink.HelloReply
				require.NoError(t, json.Unmarshal(payload, &rejected))
				require.NotNil(t, rejected.Error)
				require.NotContains(t, string(payload), machineToken)
				require.NotContains(t, string(payload), link.String())
			} else {
				require.NoError(t, authCtx.Err(), "machine RPC connection did not close")
			}

			// 有些子测试单独运行时不会重载 MCP 配置；删除机器前统一移除它。
			if tc.name == "websocket" {
				if err := os.Remove(filepath.Join(filepath.Dir(fixture.config), "mcp_servers", "envdprobe.yaml")); !os.IsNotExist(err) {
					require.NoError(t, err)
				}
			}
			_, err = control.DeleteExecutor(ctx, id)
			require.NoError(t, err)
			select {
			case err := <-done:
				require.NoError(t, err)
				require.Contains(t, diagnostic.String(), "this machine was removed from serve")
				require.NotContains(t, diagnostic.String(), machineToken)
				require.NotContains(t, diagnostic.String(), link.String())
			case <-ctx.Done():
				t.Fatalf("envd did not exit: %s", diagnostic.String())
			}
		})
	}
}

// waitEnvdStatus 等待服务端确认测试执行器的在线状态。
func waitEnvdStatus(t *testing.T, ctx context.Context, client runtimeclient.Client, id string, want defs.EnvdStatus) {
	t.Helper()
	require.Eventually(t, func() bool {
		entries, err := client.ListExecutors(ctx)
		return err == nil && slices.ContainsFunc(entries, func(e conversation.ExecutorDetails) bool { return e.ID == id && e.Status == want })
	}, 4*time.Second, 20*time.Millisecond, "missing machine status %s", want)
}

// newEnvdTestProxy 转发这台机器的 WebSocket，可以暂时拒绝重连。
func newEnvdTestProxy(t *testing.T, target *url.URL, beforeForward ...func([]byte, func() func())) (string, func() func()) {
	t.Helper()
	var mu sync.Mutex
	activeCancel := make(map[uint64]context.CancelFunc)
	var sequence uint64
	var blocked bool
	upstreamURL := *target
	upstreamURL.Fragment = ""
	cut := func() func() {
		mu.Lock()
		blocked = true
		for _, cancel := range activeCancel {
			cancel()
		}
		mu.Unlock()
		return sync.OnceFunc(func() { mu.Lock(); blocked = false; mu.Unlock() })
	}
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		if blocked {
			mu.Unlock()
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		ctx, cancel := context.WithCancel(r.Context())
		sequence++
		id := sequence
		activeCancel[id] = cancel
		mu.Unlock()
		defer func() { cancel(); mu.Lock(); delete(activeCancel, id); mu.Unlock() }()
		upstream, response, err := websocket.Dial(ctx, upstreamURL.String(), &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": r.Header.Values("Authorization")}})
		if err != nil {
			if response != nil {
				w.WriteHeader(response.StatusCode)
			} else {
				w.WriteHeader(http.StatusBadGateway)
			}
			return
		}
		defer upstream.CloseNow()
		downstream, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer downstream.CloseNow()
		var tasks sync.WaitGroup
		for _, direction := range [][2]*websocket.Conn{{upstream, downstream}, {downstream, upstream}} {
			direction[0].SetReadLimit(1 << 20)
			tasks.Go(func() {
				defer cancel()
				for {
					kind, body, err := direction[0].Read(ctx)
					if err != nil {
						return
					}
					if direction[0] == upstream && len(beforeForward) != 0 {
						beforeForward[0](body, cut)
					}
					if direction[1].Write(ctx, kind, body) != nil {
						return
					}
				}
			})
		}
		tasks.Wait()
	}))
	t.Cleanup(proxy.Close)
	return strings.TrimPrefix(proxy.URL, "http://"), cut
}

// prepareEnvdBrowser 只给机器进程的浏览器命令配置内网网页和独立的浏览器套接字。
func prepareEnvdBrowser(t *testing.T, root, browser string) (string, string) {
	t.Helper()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "reverse-envd.invalid" || r.URL.Path != "/machine-page" {
			http.NotFound(w, r)
			return
		}
		_, _ = fmt.Fprint(w, "<title>OpenVaala envd private page</title><p>Opened through the machine browser.</p>")
	}))
	t.Cleanup(origin.Close)
	socketDir, err := os.MkdirTemp("", "ov-envd-browser-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(socketDir) })
	trace := filepath.Join(root, "browser-parent")
	script := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$PPID\" > %q\nexport AGENT_BROWSER_SOCKET_DIR=%q AGENT_BROWSER_PROXY=%q AGENT_BROWSER_ALLOWED_DOMAINS=reverse-envd.invalid\nexec %q \"$@\"\n", trace, socketDir, origin.URL, browser)
	require.NoError(t, os.WriteFile(filepath.Join(root, "agent-browser"), []byte(script), 0700))
	return "http://reverse-envd.invalid/machine-page", trace
}

// testEnvdBrowser 从 serve 打开机器浏览器，读到只有该浏览器能访问的网页标题。
func testEnvdBrowser(t *testing.T, ctx context.Context, fixture *conversationManagementFixture, id defs.ConversationID, executorID, root, pageURL, browserParent string, envdPID int, disconnect func() func()) {
	t.Helper()
	control := fixture.control
	name := id.GetBrowserSessionName()
	defer func() {
		_ = control.ControlBrowser(ctx, &runtime.ControlBrowserParams{ConversationID: id, ExecutorID: executorID, SessionName: name, Action: runtime.BrowserActionClose})
	}()
	require.NoError(t, control.ControlBrowser(ctx, &runtime.ControlBrowserParams{ConversationID: id, ExecutorID: executorID, SessionName: name, Action: runtime.BrowserActionOpen, URL: pageURL}))
	result, err := control.Exec(ctx, &runtime.ExecutorExecRequest{ExecutorID: executorID, Cwd: root, Command: "agent-browser", Args: []string{"--session", name, "get", "title"}})
	require.NoError(t, err)
	require.Zero(t, result.ExitCode, "%s", result.Stderr)
	require.Equal(t, "OpenVaala envd private page", strings.TrimSpace(result.Stdout))
	trace, err := os.ReadFile(browserParent)
	require.NoError(t, err)
	require.Equal(t, strconv.Itoa(envdPID), strings.TrimSpace(string(trace)))
	// 由独立连接接入浏览器；这里只读该连接的事件，不与控制连接的后台读者争用。
	client, stopClient := newE2ERuntimeClient(t, fixture.config)
	defer stopClient()
	params := &runtime.AttachBrowserParams{ConversationID: id, ExecutorID: executorID, SessionName: name}
	attached, err := client.AttachBrowser(ctx, params)
	require.NoError(t, err)
	resume := disconnect()
	defer resume()
	deadline := time.NewTimer(time.Second)
	defer deadline.Stop()
waitClose:
	for {
		select {
		case event, ok := <-client.Events():
			require.True(t, ok, "browser RPC connection ended")
			if closed, ok := event.(*runtimeclient.BrowserClosedEvent); ok && closed.AttachmentID == attached.AttachmentID {
				break waitClose
			}
		case <-deadline.C:
			t.Fatal("browser attachment remained open while the machine was offline")
		}
	}
	resume()
	waitEnvdStatus(t, ctx, control, executorID, defs.EnvdOnline)
	reopened, err := client.AttachBrowser(ctx, params)
	require.NoError(t, err)
	require.NotEqual(t, attached.AttachmentID, reopened.AttachmentID)
	require.NoError(t, client.DetachBrowser(ctx, &runtimeprotocol.BrowserDetachParams{AttachmentID: reopened.AttachmentID}))
	// 浏览器撤权后，命令仍可使用，但用户和 Agent 都不能再发起托管浏览器操作。
	config := defs.ExecutorConfig{ID: executorID, Kind: defs.ExecutorKindEnvd, Description: "envd test machine", WorkspaceDirectory: root, Envd: &defs.EnvdExecutorConfig{OfflineWait: "200ms"}}
	defer func() { _, err := control.SetExecutor(ctx, config); require.NoError(t, err) }()
	revoked := config
	revoked.Capabilities = []defs.ExecutorCapability{defs.ExecutorCapabilityCommand, defs.ExecutorCapabilityFile, defs.ExecutorCapabilityTerminal, defs.ExecutorCapabilityDesktop}
	_, err = control.SetExecutor(ctx, revoked)
	require.NoError(t, err)
	require.Error(t, control.ControlBrowser(ctx, &runtime.ControlBrowserParams{ConversationID: id, ExecutorID: executorID, SessionName: name, Action: runtime.BrowserActionOpen, URL: pageURL}))
	_, err = control.Exec(ctx, &runtime.ExecutorExecRequest{ConversationID: id, ExecutorID: executorID, Command: "agent-browser", Args: []string{"--session", name, "get", "title"}})
	require.Error(t, err)
	_, err = control.Exec(ctx, &runtime.ExecutorExecRequest{ConversationID: id, ExecutorID: executorID, Command: "true"})
	require.NoError(t, err)

}

// callEnvdMCPPID 让 Agent 调用机器上的 MCP 工具，返回其进程号。
func callEnvdMCPPID(t *testing.T, fixture *conversationManagementFixture, observer *runtimeObserver) string {
	t.Helper()
	const tool = "mcp__envdprobe__pid"
	observer.startTurn(t, "Get the remote MCP process ID")
	first := fixture.model.next(t)
	first.reply <- e2eModelReply{tool: tool, arguments: `{}`}
	second := fixture.model.next(t)
	pid := getMCPToolResultText(t, second.body)
	second.reply <- e2eModelReply{text: "done"}
	readTurnFinished(t, observer, defs.TurnStatusCompleted)
	return pid
}

// TestEnvdProcessCleanup 检查 serve 不等离线进程确认，机器重连后旧进程结束。
func TestEnvdProcessCleanup(t *testing.T) {
	for _, scenario := range []string{"workspace_switch", "idle_acp", "serve_shutdown"} {
		t.Run(scenario, func(t *testing.T) {
			// 1. 建立真实机器连接；保留时间和离线等待都明显长于退出时限。
			fixture := newExternalFixture(t)
			ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
			defer cancel()
			root := t.TempDir()
			const id = "cleanup-machine"
			definition := defs.ExecutorConfig{ID: id, Kind: defs.ExecutorKindEnvd, WorkspaceDirectory: root, Description: "cleanup probe", Envd: &defs.EnvdExecutorConfig{OfflineWait: "3s", OfflineKeep: "10s"}}
			_, err := fixture.control.SetExecutor(ctx, definition)
			require.NoError(t, err)
			server, err := getE2EServerConnection(getE2EServerConnectionPath(fixture.config))
			require.NoError(t, err)
			commands, err := fixture.control.GetExecutorConnectCommands(ctx, id, server.URL)
			require.NoError(t, err)
			link, err := url.Parse(commands.Link)
			require.NoError(t, err)
			proxy, cut := newEnvdTestProxy(t, link)
			link.Host = proxy
			machine := exec.CommandContext(ctx, fixture.binary, "envd", "connect", link.String(), "--envd-config", filepath.Join(t.TempDir(), "envd.yaml"))
			require.NoError(t, machine.Start())
			defer func() { cancel(); _ = machine.Wait() }()
			waitEnvdStatus(t, ctx, fixture.control, id, defs.EnvdOnline)
			fixture.settings = defs.ExecutorSettings{DefaultExecutorID: id}
			pidPath := filepath.Join(root, "process.pid")
			command := fmt.Sprintf("echo $$ > %q; exec sleep 60", pidPath)
			var record defs.Conversation
			var execDone chan error
			switch scenario {
			case "idle_acp":
				peer := fixture.peer
				fixture.peer = filepath.Join(root, "record-acp")
				launcher := fmt.Sprintf("#!/bin/sh\necho $$ > %q\nexec %q \"$@\"\n", pidPath, peer)
				require.NoError(t, os.WriteFile(fixture.peer, []byte(launcher), 0700))
				fixture.configure(t)
				record = fixture.create(t, "small")
				observer := openRuntimeObserver(t, fixture.config, record.ID)
				defer observer.stop()
			case "workspace_switch":
				record, err = fixture.control.CreateConversation(ctx, &runtimeclient.CreateConversationRequest{AgentName: "assistant", ExecutorSettings: fixture.settings})
				require.NoError(t, err)
				observer := openRuntimeObserver(t, fixture.config, record.ID)
				defer observer.stop()
				args, err := json.Marshal(map[string]any{"command": command, "wait_seconds": 0})
				require.NoError(t, err)
				result, err := fixture.control.CallExecutorTool(ctx, &runtimeprotocol.CallExecutorToolParams{
					CollaborationSource: runtimeprotocol.CollaborationSource{ConversationID: record.ID, SourceSessionID: record.RootSessionID}, Name: "bash", Arguments: args,
				})
				require.NoError(t, err)
				require.Nil(t, result.Error)
			case "serve_shutdown":
				execDone = make(chan error, 1)
				client := fixture.control
				go func() {
					_, err := client.Exec(ctx, &runtime.ExecutorExecRequest{ExecutorID: id, Command: "sh", Args: []string{"-c", command}})
					execDone <- err
				}()
			}
			var pid int
			require.Eventually(t, func() bool {
				data, err := os.ReadFile(pidPath)
				if err == nil {
					pid, _ = strconv.Atoi(strings.TrimSpace(string(data)))
				}
				return pid > 1 && syscall.Kill(pid, 0) == nil
			}, 2*time.Second, 10*time.Millisecond)

			// 2. 不放行重连，测量关闭并确认旧进程当时仍在机器上。
			resume := cut()
			defer resume()
			waitEnvdStatus(t, ctx, fixture.control, id, defs.EnvdOffline)
			start := time.Now()
			switch scenario {
			case "idle_acp":
				definition.Description = "reload idle ACP while offline"
				_, err = fixture.control.SetExecutor(ctx, definition)
			case "workspace_switch":
				_, err = fixture.control.SetConversationExecutorSettings(ctx, record.ID, defs.ExecutorSettings{DefaultExecutorID: defs.LocalExecutorID})
			case "serve_shutdown":
				fixture.serve.stop(t)
				err = <-execDone
				require.Error(t, err)
				err = nil
			}
			elapsed := time.Since(start)
			t.Logf("offline cleanup completed in %s", elapsed)
			require.NoError(t, err)
			require.Less(t, elapsed, time.Second)
			require.NoError(t, syscall.Kill(pid, 0))
			// 3. 重新接上同一个机器进程，旧命令须从机器上消失。
			if scenario == "serve_shutdown" {
				fixture.startServe(t)
			}
			resume()
			waitEnvdStatus(t, ctx, fixture.control, id, defs.EnvdOnline)
			require.Eventually(t, func() bool { return syscall.Kill(pid, 0) == syscall.ESRCH }, 2*time.Second, 10*time.Millisecond, "old machine process %d still running", pid)
		})
	}
}

// TestRPCConversationOrder 在一条连接上连续修改模型并提交消息。
func TestRPCConversationOrder(t *testing.T) {
	f := newConversationManagementFixture(t, buildOpenVaala(t))
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	f.writeConfigFiles(t, map[string]string{"agents/ordered.yaml": "name: ordered\ninstructions: ordered-agent-marker\nmodel:\n  provider: local\n  model: default\n"})
	_, err := f.control.ReloadConfig(ctx)
	require.NoError(t, err)
	c, err := f.control.CreateConversation(ctx, &runtimeclient.CreateConversationRequest{AgentName: "assistant"})
	require.NoError(t, err)
	observer := openRuntimeObserver(t, f.config, c.ID)
	defer observer.stop()
	w := openExternalWire(t, f.config)
	for i := 0; i < 10; i++ {
		name := []string{"second", "default"}[i%2]
		set := w.request(t, "session/setModel", runtimeprotocol.SetSessionModelParams{ConversationID: c.ID, SessionID: c.RootSessionID, Model: defs.ModelSelection{Ref: defs.ModelRef{ProviderID: "local", ModelID: name}}})
		input := w.request(t, "conversation/submitInput", runtimeprotocol.SubmitInputParams{ConversationID: c.ID, Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: "test"}}}})
		require.Nil(t, w.response(t, set).Error)
		require.Nil(t, w.response(t, input).Error)
		select {
		case req := <-f.model.requests:
			require.Equal(t, name, req.body["model"])
			req.reply <- e2eModelReply{text: "done"}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		readTurnFinished(t, observer, defs.TurnStatusCompleted)
	}
	// 改 Agent 或工作位置后发来的输入也交给新环境。
	settingsDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(settingsDir, "AGENTS.md"), []byte("ordered-workspace-marker\n"), 0600))
	for _, tc := range []struct {
		method string
		params any
		marker string
	}{
		{"session/setAgent", runtimeprotocol.SetSessionAgentParams{ConversationID: c.ID, SessionID: c.RootSessionID, AgentName: "ordered"}, "ordered-agent-marker"},
		{"conversation/setExecutorSettings", runtimeprotocol.SetExecutorSettingsParams{ConversationID: c.ID, ExecutorSettings: defs.ExecutorSettings{DefaultExecutorID: defs.LocalExecutorID, WorkspaceDirectories: map[string]string{defs.LocalExecutorID: settingsDir}}}, "ordered-workspace-marker"},
	} {
		t.Run(tc.method, func(t *testing.T) {
			set := w.request(t, tc.method, tc.params)
			input := w.request(t, "conversation/submitInput", runtimeprotocol.SubmitInputParams{ConversationID: c.ID, Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: "after change"}}}})
			require.Nil(t, w.response(t, set).Error)
			require.Nil(t, w.response(t, input).Error)
			req := f.model.next(t)
			body, err := json.Marshal(req.body)
			require.NoError(t, err)
			req.reply <- e2eModelReply{text: "done"}
			require.Contains(t, string(body), tc.marker)
			f.waitTurnsCompleted(t, c.ID, c.RootSessionID, map[string]int{"session/setAgent": 11, "conversation/setExecutorSettings": 12}[tc.method])
		})
	}
}

// TestRPCFileAndTerminalOrder 连续发送文件和终端请求，不等待中间回复。
func TestRPCFileAndTerminalOrder(t *testing.T) {
	f := newConversationManagementFixture(t, buildOpenVaala(t))
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	root := t.TempDir()
	const id = "ordered-machine"
	def := defs.ExecutorConfig{ID: id, Kind: defs.ExecutorKindEnvd, WorkspaceDirectory: root, Description: "Ordered requests", Envd: &defs.EnvdExecutorConfig{OfflineWait: "200ms", OfflineKeep: "10s"}}
	_, err := f.control.SetExecutor(ctx, def)
	require.NoError(t, err)
	s, err := getE2EServerConnection(getE2EServerConnectionPath(f.config))
	require.NoError(t, err)
	cmds, err := f.control.GetExecutorConnectCommands(ctx, id, s.URL)
	require.NoError(t, err)
	link, err := url.Parse(cmds.Link)
	require.NoError(t, err)
	proxy, cut := newEnvdTestProxy(t, link)
	link.Host = proxy
	p := exec.CommandContext(ctx, buildOpenVaala(t), "envd", "connect", link.String(), "--envd-config", filepath.Join(t.TempDir(), "envd.yaml"))
	require.NoError(t, p.Start())
	defer func() { cancel(); p.Wait() }()
	waitEnvdStatus(t, ctx, f.control, id, defs.EnvdOnline)
	c, err := f.control.CreateConversation(ctx, &runtimeclient.CreateConversationRequest{AgentName: "assistant", ExecutorSettings: defs.ExecutorSettings{DefaultExecutorID: id}})
	require.NoError(t, err)
	observer := openRuntimeObserver(t, f.config, c.ID)
	defer observer.stop()
	w := openExternalWire(t, f.config)
	for _, tc := range []struct{ name, secondPath, readPath string }{
		{"same_path", "key.txt", "key.txt"},
		{"relative_alias", "./key.txt", "././key.txt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			loc := defs.FileLocation{ConversationID: c.ID, SessionID: c.RootSessionID, ExecutorID: id, Path: "key.txt"}
			require.NoError(t, os.WriteFile(filepath.Join(root, loc.Path), []byte("base"), 0600))
			var read runtime.ReadFileResult
			w.call(t, "file/read", runtime.ReadFileParams{Location: loc}, &read)
			first := w.request(t, "file/write", runtime.WriteFileParams{Location: loc, BaseRevision: read.Revision, Content: "aaa"})
			loc.Path = tc.secondPath
			second := w.request(t, "file/write", runtime.WriteFileParams{Location: loc, BaseRevision: read.Revision, Content: "bbb"})
			loc.Path = tc.readPath
			readID := w.request(t, "file/read", runtime.ReadFileParams{Location: loc})
			one, two, rd := w.response(t, first), w.response(t, second), w.response(t, readID)
			require.Nil(t, one.Error)
			require.NotNil(t, two.Error)
			require.Contains(t, two.Error.Message, "file changed")
			require.Nil(t, rd.Error)
			var after runtime.ReadFileResult
			require.NoError(t, json.Unmarshal(rd.Result, &after))
			require.Equal(t, "aaa", after.Content)
		})
	}
	var term runtimeprotocol.TerminalOpenResult
	w.call(t, "terminal/open", runtimeprotocol.TerminalOpenParams{ExecutorID: id, Directory: root}, &term)
	send := func(s string) json.RawMessage {
		return w.request(t, "terminal/input", runtimeprotocol.TerminalInputParams{TerminalID: term.TerminalID, Data: []byte(s)})
	}
	require.Nil(t, w.response(t, send("stty raw -echo; dd of=received bs=1 count=150 2>/dev/null; stty sane\n")).Error)
	require.Eventually(t, func() bool { _, err := os.Stat(filepath.Join(root, "received")); return err == nil }, 2*time.Second, 20*time.Millisecond)
	var expected strings.Builder
	var ids []json.RawMessage
	for i := 0; i < 50; i++ {
		v := fmt.Sprintf("%03d", i)
		expected.WriteString(v)
		ids = append(ids, send(v))
	}
	for _, callid := range ids {
		require.Nil(t, w.response(t, callid).Error)
	}
	require.Eventually(t, func() bool {
		st, err := os.Stat(filepath.Join(root, "received"))
		return err == nil && st.Size() == 150
	}, time.Second, 20*time.Millisecond)
	data, _ := os.ReadFile(filepath.Join(root, "received"))
	require.Equal(t, expected.String(), string(data))
	// 3. 超时停止保留已经收到的输出，离线时排队并在重连后结束原进程。
	for _, tc := range []struct {
		name, executor string
		offline        bool
	}{{"local", defs.LocalExecutorID, false}, {"envd_online", id, false}, {"envd_offline", id, true}} {
		t.Run(tc.name, func(t *testing.T) {
			record, err := f.control.CreateConversation(ctx, &runtimeclient.CreateConversationRequest{AgentName: "assistant", ExecutorSettings: defs.ExecutorSettings{DefaultExecutorID: tc.executor}})
			require.NoError(t, err)
			call := func(name, args string) map[string]any {
				result, err := f.control.CallExecutorTool(ctx, &runtimeprotocol.CallExecutorToolParams{
					CollaborationSource: runtimeprotocol.CollaborationSource{ConversationID: record.ID, SourceSessionID: record.RootSessionID}, Name: name, Arguments: json.RawMessage(args),
				})
				require.NoError(t, err)
				require.Nil(t, result.Error)
				var data map[string]any
				require.NoError(t, json.Unmarshal(result.Content, &data))
				return data
			}
			// 等 stdout 到达后才断开机器。
			command := call("bash", `{"command":"printf before; exec sleep 20","wait_seconds":0,"timeout_seconds":1}`)
			readArgs := fmt.Sprintf(`{"command_id":%q,"wait_seconds":0}`, command["command_id"])
			require.Eventually(t, func() bool { return call("read_command_output", readArgs)["output"] == "before" }, 500*time.Millisecond, 10*time.Millisecond)
			if tc.offline {
				resume := cut()
				defer resume()
				waitEnvdStatus(t, ctx, f.control, id, defs.EnvdOffline)
				// 超时发起的停止应已经排队；主动停止拿到同一次离线应答。
				result := call("read_command_output", readArgs)
				require.Equal(t, "disconnected", result["status"])
				require.Equal(t, "before", result["output"])
				require.Eventually(t, func() bool { return call("read_command_output", readArgs)["stop_reason"] == "timed_out" }, 2*time.Second, 30*time.Millisecond)
				resume()
				waitEnvdStatus(t, ctx, f.control, id, defs.EnvdOnline)
			}
			require.Eventually(t, func() bool {
				result := call("read_command_output", readArgs)
				return result["status"] == "exited" && result["output"] == "before" && result["stop_reason"] == "timed_out"
			}, 2*time.Second, 30*time.Millisecond)
		})
	}
}
