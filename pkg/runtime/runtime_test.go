package runtime_test

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	goruntime "runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/VaalaCat/llmkit"
	"github.com/VaalaCat/openvaala/internal/testprocess"
	"github.com/VaalaCat/openvaala/pkg/agent"
	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/dao"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/executor"
	"github.com/VaalaCat/openvaala/pkg/hook"
	"github.com/VaalaCat/openvaala/pkg/mcpclient"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/session"
	"github.com/VaalaCat/openvaala/pkg/skill"
	"github.com/VaalaCat/openvaala/pkg/storage"
	storagefile "github.com/VaalaCat/openvaala/pkg/storage/file"
	storagesqlite "github.com/VaalaCat/openvaala/pkg/storage/sqlite"
	"github.com/VaalaCat/openvaala/pkg/telemetry/telemetrytest"
	"github.com/VaalaCat/openvaala/pkg/terminal"
	"github.com/VaalaCat/openvaala/pkg/utils/syncmap"
	"github.com/VaalaCat/openvaala/pkg/workspace"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/crypto/ssh"
)

// runtimeBuildDirectory 是本包测试共用的编译目录，TestMain 创建，全部测试结束后删除。
var runtimeBuildDirectory string

// TestMain 管理本包测试使用的共享编译目录。
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == "--openvaala-test-exec" {
		if err := os.WriteFile("exec-started", nil, 0600); err != nil {
			os.Exit(1)
		}
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if _, err := os.Stat("exec-release"); err == nil {
				fmt.Print("finished")
				os.Exit(0)
			}
		}
		os.Exit(1)
	}
	if os.Getenv("OPENVAALA_TEST_BROWSER") == "1" && !slices.Contains(os.Args[1:], "-test.run=^$") {
		os.Exit(runBrowserCLIFixture(os.Args[1:]))
	}
	// 1. 创建临时编译目录并保存路径。
	directory, err := os.MkdirTemp("", "openvaala-runtime-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	runtimeBuildDirectory = directory
	// 2. 运行本包测试，删除目录后返回测试退出码。
	code := m.Run()
	_ = os.RemoveAll(directory)
	os.Exit(code)
}

// buildFakeMCPServerOnce 在第一次用到时把 pkg/mcpclient 的假 MCP server 编译到 runtimeBuildDirectory；
// 测试本身带 -race 时同样带 -race 编译。
var buildFakeMCPServerOnce = sync.OnceValues(func() (string, error) {
	// 1. 取得包根目录和输出路径，测试带 -race 时也以 -race 编译假 MCP server。
	binary := filepath.Join(runtimeBuildDirectory, "mcpserver")
	if goruntime.GOOS == "windows" {
		binary += ".exe"
	}
	arguments := []string{"build", "-o", binary}
	if isRaceEnabled() {
		arguments = append(arguments, "-race")
	}
	command := exec.Command("go", append(arguments, "../mcpclient/testdata/mcpserver")...)
	command.Env = append(os.Environ(), "GOWORK=off")
	if output, err := command.CombinedOutput(); err != nil {
		return "", fmt.Errorf("build fake MCP server: %w\n%s", err, output)
	}
	return binary, nil
})

// buildFakeMCPServer 取得本包共享的假 MCP server 二进制。
func buildFakeMCPServer(t *testing.T) string {
	t.Helper()
	// 1. 调用只编译一次的构造，编译失败则结束测试。
	binary, err := buildFakeMCPServerOnce()
	if err != nil {
		t.Fatal(err)
	}
	return binary
}

// isRaceEnabled 测试二进制是否带 -race 编译？
func isRaceEnabled() bool {
	// 1. 读取编译信息，检查 -race 是否为 true。
	info, ok := debug.ReadBuildInfo()
	return ok && slices.ContainsFunc(info.Settings, func(setting debug.BuildSetting) bool {
		return setting.Key == "-race" && setting.Value == "true"
	})
}

// injectedModelClient 把模型请求转给测试服务并统计宿主客户端的调用。
type injectedModelClient struct {
	client llmkit.Client
	url    string
	calls  atomic.Int64
	fail   atomic.Bool
}

// Call 使用宿主指定的模型服务发送请求。
func (c *injectedModelClient) Call(ctx context.Context, request llmkit.Request, target llmkit.Target, options llmkit.CallOptions) (<-chan llmkit.Event, error) {
	// 1. 记录调用并替换目标地址。
	c.calls.Add(1)
	if c.fail.Load() {
		return nil, errors.New("host model unavailable")
	}
	target.BaseURL = c.url
	return c.client.Call(ctx, request, target, options)
}

// TestRuntimeModelClient 检查新建、恢复、分叉和压缩都使用宿主客户端。
func TestRuntimeModelClient(t *testing.T) {
	t.Parallel()
	// 1. 各场景仅通过注入客户端才能访问受控模型服务。
	for _, name := range []string{"create", "ephemeral", "reopen", "fork", "ephemeral_fork", "empty_fork", "compact", "auto_compact", "subagent"} {
		t.Run(name, func(t *testing.T) {
			store, model := openRuntimeStore(t), newRuntimeModel(t)
			client := &injectedModelClient{client: llmkit.NewClient(llmkit.ClientOptions{}), url: model.server.URL}
			opt := newTestRuntimeOpt(store, model).WithModelClient(client)
			for _, definition := range opt.Definitions.Models {
				definition.Target.BaseURL = "http://127.0.0.1:1"
			}
			if name == "auto_compact" {
				opt.Definitions.Models[0].ContextWindow = 1000
			}
			h := startTestRuntimeWithOpt(t, store, model, opt)
			conv, err := h.rt.CreateConversation(t.Context(), &runtime.CreateConversationRequest{AgentName: "assistant", Ephemeral: name == "ephemeral"})
			if err != nil {
				t.Fatal(err)
			}
			watcher := h.subscribeSession(t, conv.ID, conv.RootSessionID)
			input := "hello"
			reply := "first"
			if name == "auto_compact" {
				input = strings.Repeat("large history ", 2000)
				reply = strings.Repeat("retained reply ", 500)
			}
			first := h.runRootTurn(t, conv, watcher, input, runtimeModelResponse{chunks: []string{reply}})
			switch name {
			case "reopen":
				h.stop(t)
				h = startTestRuntimeWithOpt(t, store, model, opt)
				conv, err = h.rt.OpenConversation(t.Context(), &runtime.OpenConversationRequest{ConversationID: conv.ID})
			case "fork", "ephemeral_fork", "empty_fork":
				request := &runtime.ForkConversationRequest{ConversationID: conv.ID, Ephemeral: name == "ephemeral_fork"}
				if name == "empty_fork" {
					request.BeforeTurnID = first
				}
				conv, err = h.rt.ForkConversation(t.Context(), request)
			}
			if err != nil {
				t.Fatal(err)
			}
			watcher = h.subscribeSession(t, conv.ID, conv.RootSessionID)
			if name == "subagent" {
				h.submit(t, conv.ID, "delegate", "")
				model.receive(t).reply <- runtimeModelResponse{calls: []llmkit.ToolCall{{ID: "spawn", Name: "spawn_agent", Arguments: `{"task_name":"review","message":"check"}`}}}
				root, child := model.receiveRootAndTask(t, "review")
				root.reply <- runtimeModelResponse{chunks: []string{"delegated"}}
				collectUntil(t, watcher.Events, isTurnFinished)
				child.reply <- runtimeModelResponse{chunks: []string{"reviewed"}}
				model.receive(t).reply <- runtimeModelResponse{chunks: []string{"summary"}}
				collectUntil(t, watcher.Events, isTurnFinished)
				if got := client.calls.Load(); got != 5 {
					t.Fatalf("host calls = %d, want 5", got)
				}
				return
			}
			if name == "auto_compact" {
				h.submit(t, conv.ID, "continue", "")
				request := model.receive(t)
				if request.body["tool_choice"] != "none" {
					t.Fatal("expected automatic summary request")
				}
				request.reply <- runtimeModelResponse{chunks: []string{"summary"}}
				model.receive(t).reply <- runtimeModelResponse{chunks: []string{"second"}}
				collectUntil(t, watcher.Events, isTurnFinished)
				if got := client.calls.Load(); got != 3 {
					t.Fatalf("host calls = %d, want 3", got)
				}
				return
			}
			h.runRootTurn(t, conv, watcher, "continue", runtimeModelResponse{chunks: []string{"second"}})
			if name == "compact" {
				turnID := h.compactContextWhenIdle(t, conv.ID)
				model.receive(t).reply <- runtimeModelResponse{chunks: []string{"summary"}}
				h.waitTurnStatus(t, conv.RootSessionID, turnID, defs.TurnStatusCompleted)
			}
			want := int64(2)
			if name == "compact" {
				want++
			}
			if got := client.calls.Load(); got != want {
				t.Fatalf("host calls = %d, want %d", got, want)
			}
		})
	}
}

// TestRuntimeCloseConversation 检查显式关闭的忙检查、历史保留与临时数据丢弃。
func TestRuntimeCloseConversation(t *testing.T) {
	// 1. 通过公开请求建立空闲、运行和排队场景。
	for _, name := range []string{"saved", "unsaved", "ephemeral", "missing", "turn", "context", "agent_input", "command", "terminal"} {
		t.Run(name, func(t *testing.T) {
			store, model := openRuntimeStore(t), newRuntimeModel(t)
			h := startTestRuntimeWithOpt(t, store, model, newExecutorRuntimeOpt(store, model, newLocalExecutor(t, "local")))
			conv, err := h.rt.CreateConversation(t.Context(), &runtime.CreateConversationRequest{AgentName: "assistant", Ephemeral: name == "ephemeral"})
			if err != nil {
				t.Fatal(err)
			}
			watcher := h.subscribeSession(t, conv.ID, conv.RootSessionID)
			var opened *runtime.OpenedTerminal
			switch name {
			case "saved", "terminal":
				h.runRootTurn(t, conv, watcher, "hello", runtimeModelResponse{chunks: []string{"saved reply"}})
				if name == "terminal" {
					opened, err = h.rt.OpenTerminal(t.Context(), &runtime.OpenTerminalRequest{ConversationID: conv.ID, Rows: 24, Cols: 80})
					if err != nil {
						t.Fatal(err)
					}
				}
			case "turn", "agent_input":
				h.submit(t, conv.ID, "run", "")
				model.receive(t)
				if name == "agent_input" {
					if _, err := h.rt.InterruptTurn(t.Context(), &runtime.InterruptTurnRequest{ConversationID: conv.ID}); err != nil {
						t.Fatal(err)
					}
					collectUntil(t, watcher.Events, isTurnFinished)
					request := newSubmitInputRequest(conv.ID, "queued agent message", "")
					request.From = &defs.Address{Kind: defs.IdentityAgent, ID: "other-agent"}
					if _, err := h.rt.SubmitInput(t.Context(), request); err != nil {
						t.Fatal(err)
					}
				}
			case "context":
				h.appendContextItems(t, conv.ID, newClientInstructionItem("pending context"))
			case "command":
				result := h.runCommandToolRound(t, conv, watcher, "background", "bash", runtimeSleepToolArgs(30, 0, false))
				if result.Status != "running" {
					t.Fatalf("command = %+v", result)
				}
			case "missing":
				conv.ID = defs.NewConversationID()
			}
			// 2. 忙时拒绝并保留实例；后台命令同时阻止删除。
			err = h.rt.CloseConversation(t.Context(), &runtime.CloseConversationRequest{ConversationID: conv.ID})
			busy := name == "turn" || name == "agent_input" || name == "context" || name == "command"
			if busy {
				if !errors.Is(err, session.ErrSessionBusy) {
					t.Fatalf("close = %v, want busy", err)
				}
				isOpen, err := h.rt.IsConversationOpen(t.Context(), &runtime.GetConversationRequest{ConversationID: conv.ID})
				if err != nil || !isOpen {
					t.Fatalf("open = %v, %v", isOpen, err)
				}
				if name == "command" {
					if err := h.rt.DeleteConversation(t.Context(), &runtime.DeleteConversationRequest{ConversationID: conv.ID}); !errors.Is(err, session.ErrSessionBusy) {
						t.Fatalf("delete = %v", err)
					}
				}
				if name == "context" || name == "agent_input" {
					h.submit(t, conv.ID, "continue", "")
					request := model.receive(t)
					if name == "agent_input" {
						// 用户输入优先处理，排队的 Agent 消息随后单独开始一轮。
						request.reply <- runtimeModelResponse{chunks: []string{"user done"}}
						request = model.receive(t)
					}
					body, _ := json.Marshal(request.body)
					want := "pending context"
					if name == "agent_input" {
						want = "queued agent message"
					}
					if !strings.Contains(string(body), want) {
						t.Fatalf("input lost: %s", body)
					}
					request.reply <- runtimeModelResponse{chunks: []string{"done"}}
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := h.rt.CloseConversation(t.Context(), &runtime.CloseConversationRequest{ConversationID: conv.ID}); err != nil {
				t.Fatal(err)
			}
			isOpen, err := h.rt.IsConversationOpen(t.Context(), &runtime.GetConversationRequest{ConversationID: conv.ID})
			if err != nil || isOpen {
				t.Fatalf("open = %v, %v", isOpen, err)
			}
			// 3. 已保存对话可重开；临时对话和未输入对话不能恢复。
			_, err = h.rt.OpenConversation(t.Context(), &runtime.OpenConversationRequest{ConversationID: conv.ID})
			if name == "saved" || name == "terminal" {
				if err != nil {
					t.Fatal(err)
				}
				if items := h.listRootItems(t, conv); len(items) < 2 {
					t.Fatalf("history = %v", items)
				}
			} else if !errors.Is(err, runtime.ErrConversationNotFound) {
				t.Fatalf("reopen = %v", err)
			}
			if opened != nil && opened.Terminal.GetInfo().Status != terminal.TerminalStatusRunning {
				t.Fatal("independent terminal stopped")
			}
		})
	}
}

// isolatedTestExecutor 为测试对话提供独立主目录并记录资源释放。
type isolatedTestExecutor struct {
	definition defs.ExecutorDefinition
	closed     atomic.Int64
	useLocal   bool
}

// GetDefinition 返回测试执行环境的定义。
func (e *isolatedTestExecutor) GetDefinition() *defs.ExecutorDefinition { return &e.definition }

// NewWorkspace 打开根目录和主目录相同的测试工作区。
func (e *isolatedTestExecutor) NewWorkspace(_ context.Context, request *executor.NewWorkspaceRequest) (workspace.Workspace, error) {
	// 1. 创建真实文件工作区并记录关闭通知。
	w, err := workspace.NewLocalWorkspace(workspace.NewLocalWorkspaceOpt(request.RootDirectory))
	if err != nil || e.useLocal {
		return w, err
	}
	return &isolatedTestWorkspace{Workspace: w, closed: &e.closed}, nil
}

type isolatedTestWorkspace struct {
	workspace.Workspace
	closed *atomic.Int64
}

// GetHomeDirectory 返回本测试工作区的独立主目录。
func (w *isolatedTestWorkspace) GetHomeDirectory(context.Context) (string, error) {
	return w.GetRootDirectory(), nil
}

// Close 记录释放次数并关闭真实工作区。
func (w *isolatedTestWorkspace) Close() error {
	w.closed.Add(1)
	return w.Workspace.Close()
}

// TestRuntimeHookWorkspaceIsolation 检查同名 Executor 的脚本及插件在各工作区分别拷贝。
func TestRuntimeHookWorkspaceIsolation(t *testing.T) {
	// Windows 用真实本机工作区，串行切换 USERPROFILE 指定每个缓存目录。
	if goruntime.GOOS != "windows" {
		t.Parallel()
	}
	// 1. 编译报告自身路径的 Hook，用同一份可执行文件检查两类缓存。
	name := "hook path"
	if goruntime.GOOS == "windows" {
		name += ".exe"
	}
	executable := filepath.Join(t.TempDir(), name)
	if output, err := exec.Command("go", "build", "-o", executable, "./testdata/hookpath").CombinedOutput(); err != nil {
		t.Fatalf("build hook path fixture: %v\n%s", err, output)
	}
	data, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	for _, plugin := range []bool{false, true} {
		t.Run(fmt.Sprintf("plugin=%v", plugin), func(t *testing.T) {
			store, model := openRuntimeStore(t), newRuntimeModel(t)
			source := t.TempDir()
			script := filepath.Join(source, name)
			if err := os.WriteFile(script, data, 0700); err != nil {
				t.Fatal(err)
			}
			definition := &hook.HookDefinition{Key: "path", Event: defs.HookEventUserPromptSubmit, ScriptPath: script, Timeout: 5 * time.Second}
			if plugin {
				definition.Plugin = &defs.Plugin{Name: "test-plugin", Directory: source}
				definition.Args = append(definition.Args, "plugin")
			}
			useLocal := goruntime.GOOS == "windows"
			first := &isolatedTestExecutor{definition: defs.ExecutorDefinition{ID: "sandbox", Kind: "test", WorkspaceDirectory: t.TempDir()}, useLocal: useLocal}
			second := &isolatedTestExecutor{definition: defs.ExecutorDefinition{ID: "sandbox", Kind: "test", WorkspaceDirectory: t.TempDir()}, useLocal: useLocal}
			opt := newTestRuntimeOpt(store, model)
			opt.Definitions.Hooks = []*hook.HookDefinition{definition}
			opt.Definitions.Executors = &recordingExecutorProvider{newExecutors: func(id defs.ConversationID) []executor.Executor {
				if id == "first" {
					return []executor.Executor{first}
				}
				return []executor.Executor{second}
			}}
			h := startTestRuntimeWithOpt(t, store, model, opt)
			for _, tt := range []struct {
				id          defs.ConversationID
				environment *isolatedTestExecutor
			}{{"first", first}, {"second", second}} {
				if goruntime.GOOS == "windows" {
					t.Setenv("USERPROFILE", tt.environment.definition.WorkspaceDirectory)
				}
				conv, err := h.rt.CreateConversation(t.Context(), &runtime.CreateConversationRequest{ConversationID: tt.id, AgentName: "assistant"})
				if err != nil {
					t.Fatal(err)
				}
				for _, stage := range []string{"initial", "reuse", "reopen", "reload"} {
					if stage == "reopen" {
						if err := h.rt.CloseConversation(t.Context(), &runtime.CloseConversationRequest{ConversationID: conv.ID}); err != nil {
							t.Fatal(err)
						}
						if goruntime.GOOS != "windows" && tt.environment.closed.Load() == 0 {
							t.Fatal("workspace not released")
						}
						if err := os.RemoveAll(filepath.Join(tt.environment.definition.WorkspaceDirectory, ".cache")); err != nil {
							t.Fatal(err)
						}
						if _, err := h.rt.OpenConversation(t.Context(), &runtime.OpenConversationRequest{ConversationID: conv.ID}); err != nil {
							t.Fatal(err)
						}
					}
					if stage == "reload" {
						if err := os.RemoveAll(filepath.Join(tt.environment.definition.WorkspaceDirectory, ".cache")); err != nil {
							t.Fatal(err)
						}
						h.setDefinitionsRequest(t, opt.Definitions)
					}
					watcher := h.subscribeSession(t, conv.ID, conv.RootSessionID)
					h.submit(t, conv.ID, stage, "")
					request := model.receive(t)
					messages := request.body["messages"].([]any)
					want := "hook executable: " + filepath.Join(tt.environment.definition.WorkspaceDirectory, ".cache", "openvaala") + string(filepath.Separator)
					if !slices.ContainsFunc(messages, func(value any) bool {
						return strings.Contains(fmt.Sprint(value.(map[string]any)["content"]), want)
					}) {
						t.Fatalf("%s/%s hook path not in its own cache: %v", tt.id, stage, messages)
					}
					request.reply <- runtimeModelResponse{chunks: []string{"done"}}
					collectUntil(t, watcher.Events, isTurnFinished)
				}
			}
		})
	}
}

// TestRuntimeEmbeddedSkills 检查宿主工作区的 Skill 正文与共享 Skill，并验证重载重读。
func TestRuntimeEmbeddedSkills(t *testing.T) {
	t.Parallel()
	// 1. 准备两个隔离工作区和一份共享 Skill。
	store, model := openRuntimeStore(t), newRuntimeModel(t)
	sharedDirectory := t.TempDir()
	writeRuntimeTestSkill(t, sharedDirectory, "shared")
	sharedWorkspace, err := workspace.NewLocalWorkspace(workspace.NewLocalWorkspaceOpt(sharedDirectory))
	if err != nil {
		t.Fatal(err)
	}
	defer sharedWorkspace.Close()
	shared, err := skill.LoadSkills(t.Context(), []skill.SkillDirectory{{Workspace: sharedWorkspace, ExecutorID: "sandbox", Path: sharedDirectory, Strict: true}})
	if err != nil {
		t.Fatal(err)
	}
	environments := map[defs.ConversationID]*isolatedTestExecutor{}
	for _, id := range []defs.ConversationID{"alpha", "beta"} {
		directory := t.TempDir()
		writeRuntimeTestSkill(t, filepath.Join(directory, ".agents", "skills"), string(id))
		environments[id] = &isolatedTestExecutor{definition: defs.ExecutorDefinition{ID: "sandbox", Kind: "test", WorkspaceDirectory: directory}}
	}
	opt := newTestRuntimeOpt(store, model)
	opt.Definitions.Skills = shared
	opt.Definitions.Executors = &recordingExecutorProvider{newExecutors: func(id defs.ConversationID) []executor.Executor { return []executor.Executor{environments[id]} }}
	h := startTestRuntimeWithOpt(t, store, model, opt)
	// 2. 两个对话各自读取独有正文，共享正文仍可用。
	for _, id := range []defs.ConversationID{"alpha", "beta"} {
		t.Run(string(id), func(t *testing.T) {
			conv, err := h.rt.CreateConversation(t.Context(), &runtime.CreateConversationRequest{ConversationID: id, AgentName: "assistant"})
			if err != nil {
				t.Fatal(err)
			}
			for _, stage := range []string{"initial", "reloaded"} {
				if stage == "reloaded" {
					path := filepath.Join(environments[id].definition.WorkspaceDirectory, ".agents", "skills", string(id), "SKILL.md")
					if err := os.WriteFile(path, []byte(fmt.Sprintf("---\nname: %s\ndescription: revised\n---\nupdated-body-%s", id, id)), 0600); err != nil {
						t.Fatal(err)
					}
					h.setDefinitionsRequest(t, opt.Definitions)
				}
				infos, err := h.rt.GetSkills(t.Context(), &runtime.GetSkillsRequest{ConversationID: id})
				if err != nil {
					t.Fatal(err)
				}
				var names []string
				for _, info := range infos {
					names = append(names, info.Name)
				}
				if !slices.Equal(names, []string{string(id), "openvaala", "shared"}) {
					t.Fatalf("skills = %v", names)
				}
				watcher := h.subscribeSession(t, conv.ID, conv.RootSessionID)
				h.submit(t, id, "/skill:"+string(id)+" /skill:shared", "")
				request := model.receive(t)
				payload, _ := json.Marshal(request.body["messages"])
				want := string(id) + " 技能"
				if stage == "reloaded" {
					want = "updated-body-" + string(id)
				}
				if !strings.Contains(string(payload), want) || !strings.Contains(string(payload), "shared 技能") {
					t.Fatalf("missing skill body: %s", payload)
				}
				request.reply <- runtimeModelResponse{chunks: []string{"done"}}
				collectUntil(t, watcher.Events, isTurnFinished)
			}
		})
	}
}

// embeddedMCPTransport 在测试进程内提供 ping 工具，或模拟连接不可用。
type embeddedMCPTransport struct{ unavailable bool }

// Connect 建立进程内工具连接。
func (transport embeddedMCPTransport) Connect(ctx context.Context) (mcp.Connection, error) {
	// 1. 按场景拒绝连接或注册 ping 工具。
	if transport.unavailable {
		return nil, errors.New("host tool unavailable")
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "host", Version: "1"}, nil)
	server.AddTool(&mcp.Tool{Name: "ping", InputSchema: json.RawMessage(`{"type":"object"}`)}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "pong"}}}, nil
	})
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	if _, err := server.Connect(ctx, serverTransport, nil); err != nil {
		return nil, err
	}
	return clientTransport.Connect(ctx)
}

// TestRuntimeEmbeddedMCP 检查进程内工具、重开重新登记和异步连接失败。
func TestRuntimeEmbeddedMCP(t *testing.T) {
	// 1. 每个场景先打开对话，按登记状态检查模型工具表。
	for _, name := range []string{"connected", "reopen_without_registration", "reopen_registered", "unavailable"} {
		t.Run(name, func(t *testing.T) {
			store, model := openRuntimeStore(t), newRuntimeModel(t)
			h := startTestRuntime(t, store, model)
			conv := h.create(t)
			watcher := h.subscribeSession(t, conv.ID, conv.RootSessionID)
			register := &runtime.SetClientExecutorRequest{
				ConversationID: conv.ID,
				ConnectionID:   "host-connection",
				ExecutorID:     "host",
				Servers:        []conversation.ClientMCPServer{{ID: "host", Transport: embeddedMCPTransport{unavailable: name == "unavailable"}}},
			}
			if err := h.rt.SetClientExecutor(t.Context(), register); err != nil {
				t.Fatal(err)
			}
			if strings.HasPrefix(name, "reopen") {
				h.runRootTurn(t, conv, watcher, "save", runtimeModelResponse{chunks: []string{"saved"}})
				if err := h.rt.CloseConversation(t.Context(), &runtime.CloseConversationRequest{ConversationID: conv.ID}); err != nil {
					t.Fatal(err)
				}
				if _, err := h.rt.OpenConversation(t.Context(), &runtime.OpenConversationRequest{ConversationID: conv.ID}); err != nil {
					t.Fatal(err)
				}
				if name == "reopen_registered" {
					if err := h.rt.SetClientExecutor(t.Context(), register); err != nil {
						t.Fatal(err)
					}
				}
				watcher = h.subscribeSession(t, conv.ID, conv.RootSessionID)
			}
			h.submit(t, conv.ID, "ping", "")
			request := model.receive(t)
			tools, _ := json.Marshal(request.body["tools"])
			want := name == "connected" || name == "reopen_registered"
			if strings.Contains(string(tools), "mcp__host__ping") != want {
				t.Fatalf("tools = %s, want host=%v", tools, want)
			}
			if want {
				request.reply <- runtimeModelResponse{calls: []llmkit.ToolCall{{ID: "ping", Name: "mcp__host__ping", Arguments: "{}"}}}
				request = model.receive(t)
				messages, _ := json.Marshal(request.body["messages"])
				if !strings.Contains(string(messages), "pong") {
					t.Fatalf("missing tool response: %s", messages)
				}
			}
			request.reply <- runtimeModelResponse{chunks: []string{"done"}}
			collectUntil(t, watcher.Events, isTurnFinished)
		})
	}
}

// TestRuntimeEmbeddedStorage 检查宿主提供的记录库与日志库保存结果并由新 Runtime 恢复。
func TestRuntimeEmbeddedStorage(t *testing.T) {
	// 1. 使用外部构造的 SQLite 记录库和文件日志库，分别验证结束与中断。
	for _, outcome := range []string{"completed", "interrupted", "failed"} {
		t.Run(outcome, func(t *testing.T) {
			store, model := openRuntimeStore(t), newRuntimeModel(t)
			client := &injectedModelClient{client: llmkit.NewClient(llmkit.ClientOptions{}), url: model.server.URL}
			opt := newTestRuntimeOpt(store, model).WithModelClient(client)
			h := startTestRuntimeWithOpt(t, store, model, opt)
			conv := h.create(t)
			watcher := h.subscribeSession(t, conv.ID, conv.RootSessionID)
			h.runRootTurn(t, conv, watcher, "first", runtimeModelResponse{chunks: []string{"saved"}, usage: &runtimeModelUsage{input: 20, output: 10}})
			wantStatus := defs.TurnStatusCompleted
			if outcome == "interrupted" {
				h.submit(t, conv.ID, "interrupt", "")
				model.receive(t)
				if _, err := h.rt.InterruptTurn(t.Context(), &runtime.InterruptTurnRequest{ConversationID: conv.ID}); err != nil {
					t.Fatal(err)
				}
				collectUntil(t, watcher.Events, isTurnFinished)
				wantStatus = defs.TurnStatusInterrupted
			}
			if outcome == "failed" {
				client.fail.Store(true)
				h.submit(t, conv.ID, "fail", "")
				collectUntil(t, watcher.Events, isTurnFinished)
				wantStatus = defs.TurnStatusFailed
			}
			// 2. 宿主等待整个 Runtime 返回后，复用仍打开的外部存储。
			h.stop(t)
			h = startTestRuntime(t, store, model)
			if _, err := h.rt.OpenConversation(t.Context(), &runtime.OpenConversationRequest{ConversationID: conv.ID}); err != nil {
				t.Fatal(err)
			}
			turns, err := h.rt.ListTurns(t.Context(), &runtime.ListTurnsRequest{ConversationID: conv.ID, SessionID: conv.RootSessionID, Order: storage.Order{Direction: storage.DirectionDesc}, Limit: 10})
			if err != nil {
				t.Fatal(err)
			}
			if len(turns.Items) == 0 || turns.Items[0].Status != wantStatus {
				t.Fatalf("turns = %+v", turns.Items)
			}
			if outcome == "failed" && !strings.Contains(turns.Items[0].Error, "host model unavailable") {
				t.Fatalf("failure not saved: %+v", turns.Items[0])
			}
			infos := h.subscribeConversation(t, conv.ID)
			if len(infos.Sessions) != 1 || infos.Sessions[0].Usage.Input != 20 || infos.Sessions[0].Usage.Output != 10 {
				t.Fatalf("usage after restart = %+v", infos.Sessions)
			}
			if len(h.listRootItems(t, conv)) < 2 {
				t.Fatal("history lost")
			}
			h.stop(t)
		})
	}
}

// TestNewRuntime 检查 Runtime 必需依赖和空闲时长校验。
func TestNewRuntime(t *testing.T) {
	// 1. 创建共享存储、测试模型及待校验配置。
	store := openRuntimeStore(t)
	valid := newTestRuntimeOpt(store, newRuntimeModel(t))
	tests := []struct {
		name    string
		opt     *runtime.RuntimeOpt
		wantErr bool
	}{
		{
			name:    "nil_options",
			opt:     nil,
			wantErr: true,
		},
		{
			name:    "missing_records",
			opt:     runtime.NewRuntimeOpt(nil, store.opt.Logs, store.opt.ProjectLogs, valid.Definitions),
			wantErr: true,
		},
		{
			name:    "missing_logs",
			opt:     runtime.NewRuntimeOpt(store.opt.Records, nil, store.opt.ProjectLogs, valid.Definitions),
			wantErr: true,
		},
		{
			name:    "missing_project_logs",
			opt:     runtime.NewRuntimeOpt(store.opt.Records, store.opt.Logs, nil, valid.Definitions),
			wantErr: true,
		},
		{
			name:    "missing_definitions",
			opt:     runtime.NewRuntimeOpt(store.opt.Records, store.opt.Logs, store.opt.ProjectLogs, nil),
			wantErr: true,
		},
		{
			name:    "missing_agents",
			opt:     runtime.NewRuntimeOpt(store.opt.Records, store.opt.Logs, store.opt.ProjectLogs, &runtime.Definitions{Models: valid.Definitions.Models}),
			wantErr: true,
		},
		{
			name: "no_models",
			opt:  runtime.NewRuntimeOpt(store.opt.Records, store.opt.Logs, store.opt.ProjectLogs, &runtime.Definitions{Agents: valid.Definitions.Agents}),
		},
		{
			name:    "zero_unsaved_idle_timeout",
			opt:     newTestRuntimeOpt(store, newRuntimeModel(t)).WithUnsavedConversationIdleTimeout(0),
			wantErr: true,
		},
		{
			name: "valid",
			opt:  valid,
		},
	}
	// 2. 逐项创建 Runtime，检查缺失依赖、无效空闲时长报错及有效配置创建成功。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := runtime.NewRuntime(tt.opt); (err != nil) != tt.wantErr {
				t.Fatalf("NewRuntime() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

// TestRuntime 检查多对话输入、中断、重启和并发打开。
func TestRuntime(t *testing.T) {
	// 1. 列出多对话输入、中断、重启和并发打开的测试场景。
	tests := []struct {
		name string
		run  func(t *testing.T, h *runtimeHarness)
	}{
		{
			name: "create_and_submit",
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				itemID := h.submit(t, conv.ID, "你好", "")
				h.model.receive(t).reply <- runtimeModelResponse{chunks: []string{"你好！"}}
				logged := h.waitLog(t, conv.ID, conv.RootSessionID, 2)
				if logged[0].Item.ID != itemID || logged[1].Item.Kind != defs.ItemMessage {
					t.Fatalf("log = %+v", logged)
				}
			},
		},
		{
			name: "concurrent_conversations_do_not_block",
			run: func(t *testing.T, h *runtimeHarness) {
				held, quick := h.create(t), h.create(t)
				h.submit(t, held.ID, "慢任务", "")
				h.model.receive(t).reply <- runtimeModelResponse{
					chunks:  []string{"处理中"},
					release: make(chan struct{}),
				}
				h.submit(t, quick.ID, "快任务", "")
				h.model.receive(t).reply <- runtimeModelResponse{chunks: []string{"完成"}}
				h.waitLog(t, quick.ID, quick.RootSessionID, 2)
			},
		},
		{
			name: "duplicate_input_id_runs_once",
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				first := h.submit(t, conv.ID, "只执行一次", "retry-1")
				second := h.submit(t, conv.ID, "只执行一次", "retry-1")
				if first != second {
					t.Fatalf("retry ItemID = %s, want %s", second, first)
				}
				h.model.receive(t).reply <- runtimeModelResponse{chunks: []string{"好"}}
				h.waitLog(t, conv.ID, conv.RootSessionID, 2)
				h.model.requireNoRequest(t)
			},
		},
		{
			name: "interrupt_active_turn",
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				request := &runtime.InterruptTurnRequest{ConversationID: conv.ID}
				if turnID, err := h.rt.InterruptTurn(t.Context(), request); err != nil || turnID != "" {
					t.Fatalf("idle InterruptTurn() = %q, %v", turnID, err)
				}
				h.submit(t, conv.ID, "长任务", "")
				h.model.receive(t).reply <- runtimeModelResponse{
					chunks:  []string{"处理中"},
					release: make(chan struct{}),
				}
				turnID, err := h.rt.InterruptTurn(t.Context(), request)
				if err != nil || turnID == "" {
					t.Fatalf("InterruptTurn() = %q, %v", turnID, err)
				}
				h.waitTurnStatus(t, conv.RootSessionID, turnID, defs.TurnStatusInterrupted)
			},
		},
		{
			name: "missing_conversation_rejected",
			run: func(t *testing.T, h *runtimeHarness) {
				if _, err := h.rt.SubmitInput(t.Context(), newSubmitInputRequest(defs.NewConversationID(), "找不到", "")); err == nil {
					t.Fatal("SubmitInput() to a missing Conversation error = nil")
				}
				conv := h.create(t)
				h.submit(t, conv.ID, "仍可使用", "")
				h.model.receive(t).reply <- runtimeModelResponse{chunks: []string{"好"}}
				h.waitLog(t, conv.ID, conv.RootSessionID, 2)
			},
		},
		{
			name: "run_waits_conversations",
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				h.submit(t, conv.ID, "长任务", "")
				h.model.receive(t).reply <- runtimeModelResponse{
					chunks:  []string{"处理中"},
					release: make(chan struct{}),
				}
				if err := h.stop(t); !errors.Is(err, context.Canceled) {
					t.Fatalf("Run() = %v, want context.Canceled", err)
				}
				page, err := h.store.query.ListTurns(t.Context(), dao.ListTurnsRequest{
					SessionID: conv.RootSessionID,
					Order:     storage.Order{Direction: storage.DirectionDesc},
					Limit:     1,
				})
				if err != nil || len(page.Items) != 1 || page.Items[0].Status != defs.TurnStatusRunning {
					t.Fatalf("latest Turn = %+v, %v; want unfinished after service shutdown", page.Items, err)
				}
				if _, err := h.rt.SubmitInput(t.Context(), newSubmitInputRequest(conv.ID, "停止后", "")); !errors.Is(err, runtime.ErrRuntimeStopped) {
					t.Fatalf("SubmitInput() after stop = %v, want ErrRuntimeStopped", err)
				}
			},
		},
		{
			name: "load_existing_conversation_after_restart",
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				// 第一条输入才把新对话写进共用库，重启后才能打开。
				h.completeRound(t, conv, "开始", 2)
				h.stop(t)
				restarted := startTestRuntime(t, h.store, h.model)
				if _, err := restarted.rt.OpenConversation(t.Context(), &runtime.OpenConversationRequest{ConversationID: conv.ID}); err != nil {
					t.Fatal(err)
				}
				restarted.submit(t, conv.ID, "继续", "")
				restarted.model.receive(t).reply <- runtimeModelResponse{chunks: []string{"继续好"}}
				restarted.waitLog(t, conv.ID, conv.RootSessionID, 4)
			},
		},
		{
			// 冷打开只读记录：打开前后记录的最后写入时间不变。
			name: "cold_open_does_not_write_record",
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				h.completeRound(t, conv, "开始", 2)
				h.stop(t)
				restarted := startTestRuntime(t, h.store, h.model)
				before, err := restarted.rt.GetConversation(t.Context(), &runtime.GetConversationRequest{ConversationID: conv.ID})
				if err != nil {
					t.Fatal(err)
				}
				// 时间戳精确到毫秒：等到下一毫秒，打开时若写了记录，最后写入时间一定会变。
				for time.Now().UnixMilli() <= before.UpdatedAt {
					time.Sleep(time.Millisecond)
				}
				if _, err := restarted.rt.OpenConversation(t.Context(), &runtime.OpenConversationRequest{ConversationID: conv.ID}); err != nil {
					t.Fatal(err)
				}
				after, err := restarted.rt.GetConversation(t.Context(), &runtime.GetConversationRequest{ConversationID: conv.ID})
				if err != nil || after.UpdatedAt != before.UpdatedAt {
					t.Fatalf("UpdatedAt after open = %d, %v; want %d", after.UpdatedAt, err, before.UpdatedAt)
				}
			},
		},
		{
			// 对话记录的默认 Executor 是不回 SSH 握手的远端：打开它在调用方 goroutine 里卡到 ctx 截止后失败，期间别的对话照常收输入。
			name: "open_with_unresponsive_ssh_does_not_block_runtime",
			run: func(t *testing.T, h *runtimeHarness) {
				h.stop(t)
				// remote 先是本机目录：建好、保存一个默认 Executor 为 remote 的对话，再在 remote 换成不回握手的远端后重启。
				local := newLocalExecutor(t, defs.LocalExecutorID)
				first := startTestRuntimeWithOpt(t, h.store, h.model, newExecutorRuntimeOpt(h.store, h.model, local, newLocalExecutor(t, "remote")))
				stuck, err := first.rt.CreateConversation(t.Context(), &runtime.CreateConversationRequest{
					AgentName:        "assistant",
					ExecutorSettings: defs.ExecutorSettings{DefaultExecutorID: "remote"},
				})
				if err != nil {
					t.Fatal(err)
				}
				first.completeRound(t, stuck, "保存", 2)
				first.stop(t)
				listener := newUnresponsiveSSHExecutor(t, "remote")
				restarted := startTestRuntimeWithOpt(t, h.store, h.model, newExecutorRuntimeOpt(h.store, h.model, local, listener.executor))
				other := restarted.create(t)
				openCtx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
				defer cancel()
				opened := make(chan error, 1)
				go func() {
					_, err := restarted.rt.OpenConversation(openCtx, &runtime.OpenConversationRequest{ConversationID: stuck.ID})
					opened <- err
				}()
				listener.waitAccepted(t)
				submitted := make(chan error, 1)
				go func() {
					_, err := restarted.rt.SubmitInput(t.Context(), newSubmitInputRequest(other.ID, "别等它", ""))
					submitted <- err
				}()
				select {
				case err := <-submitted:
					if err != nil {
						t.Fatalf("SubmitInput() while another conversation opens = %v", err)
					}
				case <-time.After(2 * time.Second):
					t.Fatal("SubmitInput() was blocked by the conversation that is opening")
				}
				restarted.model.receive(t).reply <- runtimeModelResponse{chunks: []string{"好"}}
				select {
				case err := <-opened:
					if err == nil {
						t.Fatal("OpenConversation() with an unresponsive default executor succeeded")
					}
				case <-time.After(5 * time.Second):
					t.Fatal("OpenConversation() did not return after its ctx ended")
				}
				if isOpen, err := restarted.rt.IsConversationOpen(t.Context(), &runtime.GetConversationRequest{ConversationID: stuck.ID}); err != nil || isOpen {
					t.Fatalf("IsConversationOpen() = %v, %v; want false", isOpen, err)
				}
			},
		},
		{
			// 对话已在运行时再打开它：直接返回运行中的记录，不装配也不访问默认 Executor；本机目录被删掉后照样成功。
			name: "open_running_does_not_touch_default_executor",
			run: func(t *testing.T, h *runtimeHarness) {
				h.stop(t)
				running := startTestRuntimeWithOpt(t, h.store, h.model, newExecutorRuntimeOpt(h.store, h.model, newLocalExecutor(t, defs.LocalExecutorID)))
				directory := t.TempDir()
				conv, err := running.rt.CreateConversation(t.Context(), &runtime.CreateConversationRequest{
					AgentName:        "assistant",
					ExecutorSettings: defs.ExecutorSettings{WorkspaceDirectories: map[string]string{defs.LocalExecutorID: directory}},
				})
				if err != nil {
					t.Fatal(err)
				}
				if err := os.RemoveAll(directory); err != nil {
					t.Fatal(err)
				}
				opened, err := running.rt.OpenConversation(t.Context(), &runtime.OpenConversationRequest{ConversationID: conv.ID})
				if err != nil || opened.ID != conv.ID || !reflect.DeepEqual(opened.ExecutorSettings, conv.ExecutorSettings) {
					t.Fatalf("OpenConversation() on the running conversation = %+v, %v; want its record %+v", opened, err, conv)
				}
			},
		},
		{
			// 两个调用方同时打开同一个对话：都成功，拿到同一个对话，运行表里只有一个实例。
			name: "concurrent_open_returns_same_conversation",
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				h.completeRound(t, conv, "开始", 2)
				h.stop(t)
				restarted := startTestRuntime(t, h.store, h.model)
				type openResult struct {
					record defs.Conversation
					err    error
				}
				results := make(chan openResult, 2)
				var opens sync.WaitGroup
				for range 2 {
					opens.Go(func() {
						record, err := restarted.rt.OpenConversation(t.Context(), &runtime.OpenConversationRequest{ConversationID: conv.ID})
						results <- openResult{
							record: record,
							err:    err,
						}
					})
				}
				opens.Wait()
				close(results)
				for result := range results {
					if result.err != nil || result.record.ID != conv.ID {
						t.Fatalf("OpenConversation() = %+v, %v; want %s", result.record, result.err, conv.ID)
					}
				}
				if isOpen, err := restarted.rt.IsConversationOpen(t.Context(), &runtime.GetConversationRequest{ConversationID: conv.ID}); err != nil || !isOpen {
					t.Fatalf("IsConversationOpen() = %v, %v; want true", isOpen, err)
				}
				if statuses := restarted.subscribeConversation(t, conv.ID); len(statuses.Sessions) != 1 {
					t.Fatalf("subscribed Sessions = %+v, want only the root", statuses.Sessions)
				}
				restarted.submit(t, conv.ID, "继续", "")
				restarted.model.receive(t).reply <- runtimeModelResponse{chunks: []string{"好"}}
				restarted.waitLog(t, conv.ID, conv.RootSessionID, 4)
				restarted.model.requireNoRequest(t)
			},
		},
	}
	// 2. 启动独立 Runtime，提交和中断输入，检查多对话请求、去重、重启历史及并发打开结果。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.run(t, startTestRuntime(t, openRuntimeStore(t), newRuntimeModel(t)))
		})
	}
}

// TestRuntimeSetConversationTitle 检查手动标题按 Unicode 字符截取。
func TestRuntimeSetConversationTitle(t *testing.T) {
	// 1. 列出手动标题按 Unicode 字符截取的测试场景。
	tests := []struct {
		name  string
		title string
		want  string
	}{
		{
			name:  "empty",
			title: "",
			want:  "",
		},
		{
			name:  "short",
			title: "修复登录",
			want:  "修复登录",
		},
		{
			name:  "at_limit",
			title: strings.Repeat("a", 256),
			want:  strings.Repeat("a", 256),
		},
		{
			name:  "long_ascii",
			title: strings.Repeat("a", 10000),
			want:  strings.Repeat("a", 256),
		},
		{
			name:  "long_chinese",
			title: strings.Repeat("标题", 200),
			want:  strings.Repeat("标题", 128),
		},
		{
			name:  "emoji_at_boundary",
			title: strings.Repeat("中", 255) + "😀末尾",
			want:  strings.Repeat("中", 255) + "😀",
		},
	}
	// 2. 逐项新建对话并说完一轮，保存标题后检查存储里的标题按 256 个 Unicode 字符截取。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := startTestRuntime(t, openRuntimeStore(t), newRuntimeModel(t))
			conv := h.create(t)
			h.submit(t, conv.ID, "你好", "")
			h.model.receive(t).reply <- runtimeModelResponse{chunks: []string{"你好"}}
			h.waitLog(t, conv.ID, conv.RootSessionID, 2)
			if err := h.rt.SetConversationTitle(t.Context(), &runtime.SetConversationTitleRequest{
				ConversationID: conv.ID,
				Title:          tt.title,
			}); err != nil {
				t.Fatal(err)
			}
			record, found, err := h.store.query.GetConversation(t.Context(), conv.ID)
			if err != nil || !found || record.Title != tt.want {
				t.Fatalf("saved title = %q, %v; want %q", record.Title, err, tt.want)
			}
		})
	}
}

// TestRuntimeSubmitInputTarget 检查首次保存、定向投递、去重和下一轮选模。
func TestRuntimeSubmitInputTarget(t *testing.T) {
	for _, tt := range []struct {
		name, model, effort string
		source              defs.ConversationSource
		initialModel        defs.ModelRef
		wantModel           string
		target              string
	}{
		{name: "default_root", wantModel: "test"},
		{name: "world_root", source: defs.ConversationSourceWorld, model: "test/b", effort: "high", wantModel: "model-b"},
		{name: "effort_only", initialModel: defs.ModelRef{ProviderID: "test", ModelID: "b"}, effort: "high", wantModel: "model-b"},
		{name: "child", source: defs.ConversationSourceLocal, target: "child", model: "test/b", effort: "high", wantModel: "model-b"},
		{name: "missing", target: "missing"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// 1. 创建尚未进入共享库的对话，子会话场景先完成一轮派活。
			ctx := t.Context()
			h := startTestRuntime(t, openRuntimeStore(t), newRuntimeModel(t))
			record, err := h.rt.CreateConversation(ctx, &runtime.CreateConversationRequest{
				AgentName: "assistant",
				Source:    tt.source,
				Model:     defs.ModelSelection{Ref: tt.initialModel},
			})
			if err != nil || record.Source != tt.source {
				t.Fatalf("CreateConversation() = %+v, %v, want source %q", record, err, tt.source)
			}
			if _, found, err := h.store.query.GetConversation(ctx, record.ID); err != nil || found {
				t.Fatalf("shared GetConversation() before input = %t, %v", found, err)
			}
			request := newSubmitInputRequest(record.ID, "targeted input", "targeted-input-id")
			request.Model, request.ReasoningEffort = tt.model, tt.effort
			target := record.RootSessionID
			switch tt.target {
			case "child":
				h.submit(t, record.ID, "delegate", "")
				h.model.receive(t).reply <- runtimeModelResponse{calls: []llmkit.ToolCall{{
					ID: "spawn", Name: "spawn_agent",
					Arguments: `{"task_name":"review","message":"first child turn","notify_on_finish":false}`,
				}}}
				root, child := h.model.receiveRootAndTask(t, "review")
				target = h.getChildSessionID(t, record)
				request.SessionID = target
				watcher := h.subscribeSession(t, record.ID, target)
				root.reply <- runtimeModelResponse{chunks: []string{"delegated"}}
				child.reply <- runtimeModelResponse{chunks: []string{"ready for follow-up"}}
				collectUntil(t, watcher.Events, isTurnFinished)
				request.From = &defs.Address{Kind: defs.IdentityAgent, ID: "peer@example"}
			case "missing":
				request.SessionID = "missing"
			}

			// 2. 检查输入进入指定会话，重试返回相同 ItemID。
			id, err := h.rt.SubmitInput(ctx, request)
			if tt.target == "missing" {
				if !errors.Is(err, runtime.ErrSessionNotFound) || !strings.Contains(err.Error(), string(request.SessionID)) {
					t.Fatalf("SubmitInput() = %v, want missing Session error", err)
				}
				return
			}
			if err != nil || id == "" {
				t.Fatalf("SubmitInput() = %q, %v", id, err)
			}
			modelRequest := h.model.receive(t)
			if again, err := h.rt.SubmitInput(ctx, request); err != nil || again != id {
				t.Fatalf("repeated SubmitInput() = %q, %v, want %q", again, err, id)
			}
			if modelRequest.body["model"] != tt.wantModel || !strings.Contains(fmt.Sprint(modelRequest.body["messages"]), "targeted input") {
				t.Fatalf("model request = %+v, want %q and submitted input", modelRequest.body, tt.wantModel)
			}
			modelRequest.reply <- runtimeModelResponse{chunks: []string{"received"}}

			// 3. 检查共享库保留来源以及目标 Session 的输入和模型选择。
			stored, found, err := h.store.query.GetConversation(ctx, record.ID)
			if err != nil || !found || stored.Source != tt.source {
				t.Fatalf("saved Conversation = %+v, %v, want source %q", stored, err, tt.source)
			}
			items := h.waitLog(t, record.ID, target, 2)
			if !slices.ContainsFunc(items, func(item dao.LoggedItem) bool {
				return item.Item.ID == id && item.Item.Message != nil && item.Item.Message.From.Kind == request.From.Kind &&
					item.Item.Message.To.ID == string(target)
			}) {
				t.Fatalf("target Session %s is missing input %s: %+v", target, id, items)
			}
			if tt.model != "" || tt.effort != "" {
				saved, err := h.rt.GetSession(ctx, record.ID, target)
				wantRef := cmp.Or(tt.model, tt.initialModel.String())
				if err != nil || saved.Model.Ref.String() != wantRef || saved.Model.ReasoningEffort != tt.effort {
					t.Fatalf("saved model = %+v, %v", saved.Model, err)
				}
			}
		})
	}
}

// TestRuntimeAutomaticConversationTitle 检查用户正文自动命名和已有标题保留。
func TestRuntimeAutomaticConversationTitle(t *testing.T) {
	t.Parallel()
	// 1. 列出用户正文自动命名和已有标题保留的测试场景。
	text := func(value string) *defs.Content {
		return &defs.Content{
			Kind: defs.ContentText,
			Text: &defs.TextContent{Text: value},
		}
	}
	contextText := text("ATTACHED_DOCUMENT")
	contextText.Text.IsContext = true
	tests := []struct {
		name    string
		content []*defs.Content
		from    defs.IdentityKind
		preset  string
		mode    session.SessionInputMode
		want    string
		wantErr bool
	}{
		{
			name:    "first_nonempty_line",
			content: []*defs.Content{text(" \n\t 修复\t 登录  \n详细描述")},
			want:    "修复 登录",
		},
		{
			name:    "unicode_limit",
			content: []*defs.Content{text(strings.Repeat("中😀", 25))},
			want:    strings.Repeat("中😀", 20),
		},
		{
			name:    "skip_attached_material",
			content: []*defs.Content{contextText, text("用户正文")},
			want:    "用户正文",
		},
		{
			name:    "context_only",
			content: []*defs.Content{contextText},
		},
		{
			name: "image_only",
			content: []*defs.Content{{
				Kind:  defs.ContentImage,
				Image: &defs.ImageContent{DataURL: "data:image/png;base64,aGVsbG8="},
			}},
		},
		{
			name:    "agent_message",
			content: []*defs.Content{text("内部通知")},
			from:    defs.IdentityAgent,
		},
		{
			name:    "existing_title",
			content: []*defs.Content{text("用户请求")},
			preset:  "手动标题",
			want:    "手动标题",
		},
		{
			name:    "rejected_input",
			content: []*defs.Content{text("不能命名")},
			mode:    "invalid",
			wantErr: true,
		},
	}
	// 2. 提交各类内容，检查只用正文首个非空行命名、不覆盖已有标题及失败输入不命名。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := startTestRuntime(t, openRuntimeStore(t), newRuntimeModel(t))
			conv := h.create(t)
			if tt.preset != "" {
				if err := h.rt.SetConversationTitle(t.Context(), &runtime.SetConversationTitleRequest{
					ConversationID: conv.ID,
					Title:          tt.preset,
				}); err != nil {
					t.Fatal(err)
				}
			}
			watcher := h.subscribeConversation(t, conv.ID)
			request := newSubmitInputRequest(conv.ID, "", "")
			request.Content = tt.content
			if tt.from != "" {
				request.From.Kind = tt.from
			}
			if tt.mode != "" {
				request.Mode = tt.mode
			}
			_, err := h.rt.SubmitInput(t.Context(), request)
			if (err != nil) != tt.wantErr {
				t.Fatalf("SubmitInput = %v, want error %v", err, tt.wantErr)
			}
			if !tt.wantErr {
				h.model.receive(t).reply <- runtimeModelResponse{chunks: []string{"好"}}
				collectUntil(t, watcher.Events, isTurnCompletedInfo)
			}
			record, err := h.rt.GetConversation(t.Context(), &runtime.GetConversationRequest{ConversationID: conv.ID})
			if err != nil || record.Title != tt.want {
				t.Fatalf("title = %q, %v; want %q", record.Title, err, tt.want)
			}
			// 没有原始文本时，下一条有效用户文本仍可命名；已有标题则始终保留。
			h.submit(t, conv.ID, "后续用户正文", "")
			h.model.receive(t).reply <- runtimeModelResponse{chunks: []string{"好"}}
			want := tt.want
			if want == "" {
				want = "后续用户正文"
			}
			record, err = h.rt.GetConversation(t.Context(), &runtime.GetConversationRequest{ConversationID: conv.ID})
			if err != nil || record.Title != want {
				t.Fatalf("later title = %q, %v; want %q", record.Title, err, want)
			}
		})
	}
}

// TestRuntimeConversationTitleOutput 检查各查询入口的标题截取且不改原存储。
func TestRuntimeConversationTitleOutput(t *testing.T) {
	t.Parallel()
	// 1. 列出标题长短不同的测试场景。
	tests := []struct {
		name  string
		title string
		want  string
	}{
		{
			name:  "short",
			title: "周报",
			want:  "周报",
		},
		{
			name:  "long_chinese",
			title: strings.Repeat("标题", 200),
			want:  strings.Repeat("标题", 128),
		},
		{
			name:  "emoji_at_boundary",
			title: strings.Repeat("中", 255) + "😀末尾",
			want:  strings.Repeat("中", 255) + "😀",
		},
	}
	// 2. 写入超长标题并重启，检查各查询入口截取标题且原存储不变。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store, model := openRuntimeStore(t), newRuntimeModel(t)
			first := startTestRuntime(t, store, model)
			conv := first.create(t)
			first.completeRound(t, conv, "你好", 2)
			first.stop(t)
			// 停掉 Runtime 后写入超长标题，再重启从各入口读取。
			conv.Title = tt.title
			if err := store.mutation.SetConversation(t.Context(), conv); err != nil {
				t.Fatal(err)
			}
			h := startTestRuntime(t, store, model)
			read, err := h.rt.GetConversation(t.Context(), &runtime.GetConversationRequest{ConversationID: conv.ID})
			if err != nil || read.Title != tt.want {
				t.Fatalf("read title = %q, %v; want %q", read.Title, err, tt.want)
			}
			page, err := h.rt.ListConversations(t.Context(), &dao.ListConversationsRequest{
				Order: storage.Order{
					By:        storage.OrderByUpdatedAt,
					Direction: storage.DirectionDesc,
				},
				Limit: 10,
			})
			if err != nil || len(page.Items) != 1 || page.Items[0].Conversation.Title != tt.want {
				t.Fatalf("listed conversations = %+v, %v; want title %q", page.Items, err, tt.want)
			}
			opened, err := h.rt.OpenConversation(t.Context(), &runtime.OpenConversationRequest{ConversationID: conv.ID})
			if err != nil || opened.Title != tt.want {
				t.Fatalf("opened title = %q, %v; want %q", opened.Title, err, tt.want)
			}
			details, err := h.rt.GetSessionDetails(t.Context(), &runtime.GetSessionDetailsRequest{
				ConversationID: conv.ID,
				SessionID:      conv.RootSessionID,
			})
			if err != nil || details.Title != tt.want {
				t.Fatalf("session details title = %q, %v; want %q", details.Title, err, tt.want)
			}
			stored, found, err := h.store.query.GetConversation(t.Context(), conv.ID)
			if err != nil || !found || stored.Title != tt.title {
				t.Fatalf("stored title changed after queries: %q, %v; want %q", stored.Title, err, tt.title)
			}
		})
	}
}

// TestRuntimeQueries 检查对话、Session 和日志的公开查询。
func TestRuntimeQueries(t *testing.T) {
	// 1. 列出对话、Session 和日志的公开查询的测试场景。
	tests := []struct {
		name string
		run  func(t *testing.T, h *runtimeHarness)
	}{
		{
			name: "title_saved",
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				if err := h.rt.SetConversationTitle(t.Context(), &runtime.SetConversationTitleRequest{
					ConversationID: conv.ID,
					Title:          "周报",
				}); err != nil {
					t.Fatal(err)
				}
				record, err := h.rt.GetConversation(t.Context(), &runtime.GetConversationRequest{ConversationID: conv.ID})
				if err != nil || record.Title != "周报" || record.RootSessionID != conv.RootSessionID {
					t.Fatalf("GetConversation() = %+v, %v", record, err)
				}
			},
		},
		{
			name: "missing_conversation",
			run: func(t *testing.T, h *runtimeHarness) {
				if _, err := h.rt.GetConversation(t.Context(), &runtime.GetConversationRequest{ConversationID: defs.NewConversationID()}); err == nil {
					t.Fatal("GetConversation() of a missing Conversation error = nil")
				}
			},
		},
		{
			name: "list_conversations_and_sessions",
			run: func(t *testing.T, h *runtimeHarness) {
				first, second := h.create(t), h.create(t)
				// 第一条输入之后才进对话列表。
				h.completeRound(t, first, "一", 2)
				h.completeRound(t, second, "二", 2)
				conversations, err := h.rt.ListConversations(t.Context(), &dao.ListConversationsRequest{
					Order: storage.Order{Direction: storage.DirectionAsc},
					Limit: 10,
				})
				if err != nil || len(conversations.Items) != 2 {
					t.Fatalf("ListConversations() = %+v, %v", conversations, err)
				}
				sessions, err := h.rt.ListSessions(t.Context(), &dao.ListSessionsRequest{
					ConversationID: first.ID,
					Order:          storage.Order{Direction: storage.DirectionAsc},
					Limit:          10,
				})
				if err != nil || len(sessions.Items) != 1 || sessions.Items[0].ID != first.RootSessionID {
					t.Fatalf("ListSessions() = %+v, %v", sessions, err)
				}
			},
		},
		{
			name: "get_session_by_id",
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				h.submit(t, conv.ID, "委派", "")
				h.model.receive(t).reply <- runtimeModelResponse{calls: []llmkit.ToolCall{{
					ID:        "spawn",
					Name:      "spawn_agent",
					Arguments: `{"task_name":"review","message":"check"}`,
				}}}
				h.model.receiveRootAndTask(t, "review")
				childID := h.getChildSessionID(t, conv)
				// 等子 Session 的第一条日志（分叉截取点）写下，再只凭 SessionID 查。
				h.waitLog(t, conv.ID, childID, 1)
				record, err := h.rt.GetSessionByID(t.Context(), &runtime.GetSessionByIDRequest{SessionID: childID})
				if err != nil || record.ID != childID || record.ConversationID != conv.ID || record.ParentSessionID != conv.RootSessionID || record.TaskName != "review" {
					t.Fatalf("GetSessionByID(child) = %+v, %v, want the review Session of %s", record, err, conv.ID)
				}
			},
		},
		{
			name: "get_session_by_id_missing",
			run: func(t *testing.T, h *runtimeHarness) {
				if _, err := h.rt.GetSessionByID(t.Context(), &runtime.GetSessionByIDRequest{SessionID: defs.NewSessionID()}); !errors.Is(err, runtime.ErrSessionNotFound) {
					t.Fatalf("GetSessionByID(missing) error = %v, want %v", err, runtime.ErrSessionNotFound)
				}
			},
		},
		{
			name: "list_items_rejects_foreign_session",
			run: func(t *testing.T, h *runtimeHarness) {
				a, b := h.create(t), h.create(t)
				request := &runtime.ListItemsRequest{
					ConversationID: a.ID,
					SessionID:      b.RootSessionID,
					Order:          storage.DirectionAsc,
					Limit:          10,
				}
				if _, err := h.rt.ListItems(t.Context(), request); err == nil {
					t.Fatal("ListItems() of a foreign Session error = nil")
				}
			},
		},
	}
	// 2. 每个场景用独立 Runtime 运行，检查对话、Session 和日志的查询结果与未知对象错误。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.run(t, startTestRuntime(t, openRuntimeStore(t), newRuntimeModel(t)))
		})
	}
}

// TestRuntimeSessionDetails 检查 Session 已加载配置和模型选择。
func TestRuntimeSessionDetails(t *testing.T) {
	t.Parallel()
	// 1. 列出 Session 已加载配置和模型选择的测试场景。
	tests := []struct {
		name string
		run  func(t *testing.T, h *runtimeHarness)
	}{
		{
			// 标题取自对话事件循环里的最新记录，不取 Conversation 构造时的那份。
			name: "title_from_saved_record",
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				if err := h.rt.SetConversationTitle(t.Context(), &runtime.SetConversationTitleRequest{
					ConversationID: conv.ID,
					Title:          "周报",
				}); err != nil {
					t.Fatal(err)
				}
				details, err := h.rt.GetSessionDetails(t.Context(), &runtime.GetSessionDetailsRequest{
					ConversationID: conv.ID,
					SessionID:      conv.RootSessionID,
				})
				if err != nil {
					t.Fatal(err)
				}
				if details.Title != "周报" || details.ConversationID != conv.ID || details.Session.ID != conv.RootSessionID ||
					details.Model.Ref != testModelRef || details.CompactModel.Ref != testModelRef {
					t.Fatalf("details = %+v", details)
				}
				if !slices.ContainsFunc(details.Tools, func(tool defs.ToolDefinition) bool { return tool.Name == "spawn_agent" }) {
					t.Fatalf("Tools = %v, want the collaboration tools", details.Tools)
				}
			},
		},
		{
			// 建对话请求里的模型选择交给 Conversation 校验并保存到根 Session。
			name: "create_with_model_selection",
			run: func(t *testing.T, h *runtimeHarness) {
				if _, err := h.rt.CreateConversation(t.Context(), &runtime.CreateConversationRequest{
					AgentName: "assistant",
					Model: defs.ModelSelection{Ref: defs.ModelRef{
						ProviderID: "test",
						ModelID:    "gone",
					}},
				}); err == nil || !strings.Contains(err.Error(), "test/gone") {
					t.Fatalf("CreateConversation(unknown model) error = %v, want one naming test/gone", err)
				}
				conv, err := h.rt.CreateConversation(t.Context(), &runtime.CreateConversationRequest{
					AgentName: "assistant",
					Model:     defs.ModelSelection{Ref: testModelRef},
				})
				if err != nil {
					t.Fatal(err)
				}
				details, err := h.rt.GetSessionDetails(t.Context(), &runtime.GetSessionDetailsRequest{
					ConversationID: conv.ID,
					SessionID:      conv.RootSessionID,
				})
				if err != nil || details.Session.Model != (defs.ModelSelection{Ref: testModelRef}) {
					t.Fatalf("details model = %+v, %v; want %+v", details.Session.Model, err, defs.ModelSelection{Ref: testModelRef})
				}
			},
		},
		{
			name: "unknown_session",
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				if _, err := h.rt.GetSessionDetails(t.Context(), &runtime.GetSessionDetailsRequest{
					ConversationID: conv.ID,
					SessionID:      defs.NewSessionID(),
				}); err == nil {
					t.Fatal("GetSessionDetails() of an unknown Session error = nil")
				}
			},
		},
		{
			name: "unknown_conversation",
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				if _, err := h.rt.GetSessionDetails(t.Context(), &runtime.GetSessionDetailsRequest{
					ConversationID: defs.NewConversationID(),
					SessionID:      conv.RootSessionID,
				}); err == nil {
					t.Fatal("GetSessionDetails() of an unknown Conversation error = nil")
				}
			},
		},
	}
	// 2. 每个场景用独立 Runtime 运行，检查标题、模型、工具列表和未知对象错误。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := startTestRuntime(t, openRuntimeStore(t), newRuntimeModel(t))
			tt.run(t, h)
			// 检查配置查询没有引发模型请求。
			h.model.requireNoRequest(t)
		})
	}
}

// TestRuntimeListModels 检查模型公开字段及 Agent 默认模型。
func TestRuntimeListModels(t *testing.T) {
	// 1. 列出模型公开字段及 Agent 默认模型的测试场景。
	h := startTestRuntime(t, openRuntimeStore(t), newRuntimeModel(t))
	tests := []struct {
		name        string
		agentName   string
		wantDefault defs.ModelRef
		wantErr     string
	}{
		{
			name:      "with_agent_default",
			agentName: "assistant",
			wantDefault: defs.ModelRef{
				ProviderID: "test",
				ModelID:    "test",
			},
		},
		{name: "without_agent"},
		{
			name:      "unknown_agent",
			agentName: "missing",
			wantErr:   `agent "missing" is not configured`,
		},
	}
	// 2. 查询模型目录，检查公开字段、Agent 默认模型和未知 Agent 错误，不返回连接凭证。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			list, err := h.rt.ListModels(t.Context(), &runtime.ListModelsRequest{AgentName: tt.agentName})
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("ListModels() = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || list.AgentDefaultModel != tt.wantDefault || len(list.Models) != 2 {
				t.Fatalf("ListModels() = %+v, %v", list, err)
			}
			for _, model := range list.Models {
				if model.Target != nil {
					t.Fatalf("model %s exposes its target", model.Ref)
				}
			}
		})
	}
}

// TestRuntimeSetDefinitions 检查定义替换、空闲对话更新和忙碌对话保留。
func TestRuntimeSetDefinitions(t *testing.T) {
	// 1. 准备待新增的模型和不同运行状态下的定义替换场景。
	addedModelRef := defs.ModelRef{
		ProviderID: "added",
		ModelID:    "c",
	}
	bModelRef := defs.ModelRef{
		ProviderID: "test",
		ModelID:    "b",
	}
	// newModel 返回指向受控模型的模型定义，upstream 是请求体里的上游模型名。
	newModel := func(h *runtimeHarness, ref defs.ModelRef, upstream string) *defs.ModelDefinition {
		return &defs.ModelDefinition{
			Ref: ref,
			Target: &llmkit.Target{
				Protocol: llmkit.ProtocolOpenAIChat,
				BaseURL:  h.model.server.URL,
				Model:    upstream,
			},
		}
	}
	// requireModelRequest 要求下一次模型请求用上游模型 upstream，回复后等到根 Session 日志至少有 wantLogCount 条。
	requireModelRequest := func(t *testing.T, h *runtimeHarness, conv defs.Conversation, upstream string, wantLogCount int) {
		t.Helper()
		request := h.model.receive(t)
		if request.body["model"] != upstream {
			t.Fatalf("model request uses %v, want %q", request.body["model"], upstream)
		}
		request.reply <- runtimeModelResponse{chunks: []string{"好"}}
		h.waitLog(t, conv.ID, conv.RootSessionID, wantLogCount)
	}
	// newReloadedDefinitions 返回测试 Agent 和模型目录，加上 executors 和共用的 skills，和 reload 重新读出的整份定义一样。
	newReloadedDefinitions := func(h *runtimeHarness, executors []executor.Executor, skills ...*skill.Skill) *runtime.Definitions {
		definitions := newTestRuntimeOpt(h.store, h.model).Definitions
		definitions.Executors, definitions.Skills = executor.NewConfigExecutorProvider(executors), skills
		return definitions
	}
	tests := []struct {
		name string
		// withoutModels Runtime 启动时是否没有模型？没有时 assistant 的默认模型是零值，和没配模型时的内置 default Agent 一样。
		withoutModels bool
		// executors 不为 nil 时返回 Runtime 启动时的 Executor。
		executors func(t *testing.T) []executor.Executor
		run       func(t *testing.T, h *runtimeHarness)
	}{
		{
			name:          "no_models_until_one_is_added",
			withoutModels: true,
			run: func(t *testing.T, h *runtimeHarness) {
				if _, err := h.rt.CreateConversation(t.Context(), &runtime.CreateConversationRequest{AgentName: "assistant"}); !errors.Is(err, conversation.ErrNoModelConfigured) {
					t.Fatalf("CreateConversation() error = %v, want %v", err, conversation.ErrNoModelConfigured)
				}
				h.setDefinitions(t, testModelRef, newModel(h, testModelRef, "test"))
				conv := h.create(t)
				h.submit(t, conv.ID, "你好", "")
				requireModelRequest(t, h, conv, "test", 2)
			},
		},
		{
			name: "added_model_reaches_idle_conversations",
			run: func(t *testing.T, h *runtimeHarness) {
				saved := h.create(t)
				statuses := h.subscribeConversation(t, saved.ID)
				h.completeRound(t, saved, "保存", 2)
				collectUntil(t, statuses.Events, isTurnCompletedInfo)
				unsaved := h.create(t)
				result := h.setDefinitions(t, testModelRef, newModel(h, testModelRef, "test"), newModel(h, addedModelRef, "model-c"))
				if len(result.PendingConversationIDs) != 0 {
					t.Fatalf("PendingConversationIDs = %v, want none", result.PendingConversationIDs)
				}
				// 对话原地换上新定义，reload 之前的订阅随之关闭。
				waitEventsClosed(t, statuses.Events)
				list, err := h.rt.ListModels(t.Context(), &runtime.ListModelsRequest{})
				if err != nil || !slices.ContainsFunc(list.Models, func(model *defs.ModelDefinition) bool { return model.Ref == addedModelRef }) {
					t.Fatalf("ListModels() = %+v, %v; want %s listed", list.Models, err, addedModelRef)
				}
				for _, conv := range []defs.Conversation{saved, unsaved} {
					request := &runtime.SetSessionModelRequest{
						ConversationID: conv.ID,
						SessionID:      conv.RootSessionID,
						Model:          defs.ModelSelection{Ref: addedModelRef},
					}
					if _, err := h.rt.SetSessionModel(t.Context(), request); err != nil {
						t.Fatalf("SetSessionModel(%s) of Conversation %s = %v", addedModelRef, conv.ID, err)
					}
				}
				// 没保存的对话换定义后仍用它的内存库：第一条输入照常保存并发给新模型。
				h.submit(t, unsaved.ID, "用新模型", "")
				requireModelRequest(t, h, unsaved, "model-c", 2)
			},
		},
		{
			name: "running_conversation_applies_when_idle",
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				statuses := h.subscribeConversation(t, conv.ID)
				h.submit(t, conv.ID, "长任务", "")
				request := h.model.receive(t)
				collectUntil(t, statuses.Events, func(info runtime.SessionRuntimeInfo) bool { return info.State == session.SessionStateRunning })
				result := h.setDefinitions(t, testModelRef, newModel(h, testModelRef, "test"), newModel(h, addedModelRef, "model-c"))
				if !reflect.DeepEqual(result.PendingConversationIDs, []defs.ConversationID{conv.ID}) {
					t.Fatalf("PendingConversationIDs = %v, want [%s]", result.PendingConversationIDs, conv.ID)
				}
				// 旧轮照常结束，随后订阅因自动应用配置关闭；无需再次 reload 就能选新模型。
				request.reply <- runtimeModelResponse{chunks: []string{"完成"}}
				collectUntil(t, statuses.Events, isTurnCompletedInfo)
				waitEventsClosed(t, statuses.Events)
				if _, err := h.rt.SetSessionModel(t.Context(), &runtime.SetSessionModelRequest{
					ConversationID: conv.ID,
					SessionID:      conv.RootSessionID,
					Model:          defs.ModelSelection{Ref: addedModelRef},
				}); err != nil {
					t.Fatalf("select automatically applied model: %v", err)
				}
				h.submit(t, conv.ID, "新模型", "")
				requireModelRequest(t, h, conv, "model-c", 5)
			},
		},
		{
			// 只有后台命令在运行时，reload 暂存配置，保留命令，命令结束后自动切换。
			name:      "reload_defers_conversation_with_command",
			executors: newLocalExecutors,
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				watcher := h.subscribeSession(t, conv.ID, conv.RootSessionID)
				started := h.runCommandToolRound(t, conv, watcher, "call-bash", "bash", runtimeSleepToolArgs(30, 0, false))
				if started.ToolError != nil || started.Status != "running" {
					t.Fatalf("bash result = %+v, want a running command", started)
				}
				result := h.setDefinitions(t, testModelRef, newModel(h, testModelRef, "test"), newModel(h, addedModelRef, "model-c"))
				if !slices.Equal(result.PendingConversationIDs, []defs.ConversationID{conv.ID}) {
					t.Fatalf("PendingConversationIDs = %v, want [%s]", result.PendingConversationIDs, conv.ID)
				}
				// 没有换定义：旧订阅仍在，命令还在跑。
				read := h.runCommandToolRound(t, conv, watcher, "call-read", "read_command_output", `{"command_id":"`+started.CommandID+`","wait_seconds":0}`)
				if read.ToolError != nil || read.Status != "running" {
					t.Fatalf("read_command_output result = %+v, want the command still running", read)
				}
				stopped := h.runCommandToolRound(t, conv, watcher, "call-stop", "stop_command", `{"command_id":"`+started.CommandID+`"}`)
				if stopped.ToolError != nil || stopped.Status != "exited" {
					t.Fatalf("stop_command result = %+v", stopped)
				}
				waitEventsClosed(t, watcher.Events)
				if _, err := h.rt.SetSessionModel(t.Context(), &runtime.SetSessionModelRequest{
					ConversationID: conv.ID,
					SessionID:      conv.RootSessionID,
					Model:          defs.ModelSelection{Ref: addedModelRef},
				}); err != nil {
					t.Fatalf("select model after command stopped: %v", err)
				}
			},
		},
		{
			name: "removed_model_rejects_input",
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				h.setDefinitions(t, bModelRef, newModel(h, bModelRef, "model-b"))
				_, err := h.rt.SubmitInput(t.Context(), newSubmitInputRequest(conv.ID, "还用旧模型", ""))
				if want := "model test/test is not configured; choose another model"; err == nil || err.Error() != want {
					t.Fatalf("SubmitInput() error = %v, want %q", err, want)
				}
			},
		},
		{
			name: "no_models_rejects_opening_a_stopped_conversation",
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				// 第一条输入才把新对话写进共用库，重启后才能打开。
				h.completeRound(t, conv, "保存", 2)
				h.stop(t)
				restarted := startTestRuntime(t, h.store, h.model)
				restarted.setDefinitions(t, defs.ModelRef{})
				_, err := restarted.rt.OpenConversation(t.Context(), &runtime.OpenConversationRequest{ConversationID: conv.ID})
				if !errors.Is(err, conversation.ErrNoModelConfigured) {
					t.Fatalf("OpenConversation() error = %v, want %v", err, conversation.ErrNoModelConfigured)
				}
			},
		},
		{
			// 新目录里没有 Agent 的默认模型，对话换定义失败：按旧目录继续运行，订阅不关。
			name: "reload_failure_keeps_previous",
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				statuses := h.subscribeConversation(t, conv.ID)
				result := h.setDefinitions(t, testModelRef, newModel(h, addedModelRef, "model-c"))
				if len(result.PendingConversationIDs) != 0 {
					t.Fatalf("PendingConversationIDs = %v, want none", result.PendingConversationIDs)
				}
				h.submit(t, conv.ID, "旧目录", "")
				requireModelRequest(t, h, conv, "test", 2)
				collectUntil(t, statuses.Events, isTurnCompletedInfo)
			},
		},
		{
			// 空闲对话原地换上新定义：同一个实例一直登记着，订阅以 ErrConversationReconfigured 关闭，下一轮用新的系统指令。
			name: "reconfigures_idle_conversation_in_place",
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				statuses := h.subscribeConversation(t, conv.ID)
				// 换定义期间一直查对话是否打开，记下有没有查到没打开的时候。
				stopWatching := make(chan struct{})
				watched := make(chan bool, 1)
				go func() {
					alwaysOpen := true
					for {
						select {
						case <-stopWatching:
							watched <- alwaysOpen
							return
						case <-t.Context().Done():
							return
						default:
						}
						isOpen, err := h.rt.IsConversationOpen(t.Context(), &runtime.GetConversationRequest{ConversationID: conv.ID})
						alwaysOpen = alwaysOpen && err == nil && isOpen
					}
				}()
				result := h.setDefinitionsRequest(t, &runtime.Definitions{
					Agents: []*agent.AgentDefinition{{
						Name:         "assistant",
						Description:  "主 Agent",
						Instructions: "NEW_INSTRUCTIONS",
						Model:        testModelRef,
					}},
					Models: []*defs.ModelDefinition{newModel(h, testModelRef, "test")},
				})
				waitEventsClosed(t, statuses.Events)
				close(stopWatching)
				if !<-watched {
					t.Fatal("IsConversationOpen() reported the conversation closed while it was reconfigured")
				}
				if len(result.PendingConversationIDs) != 0 {
					t.Fatalf("PendingConversationIDs = %v, want none", result.PendingConversationIDs)
				}
				if reason := statuses.GetCloseReason(); !errors.Is(reason, runtime.ErrConversationReconfigured) {
					t.Fatalf("subscription close reason = %v, want %v", reason, runtime.ErrConversationReconfigured)
				}
				h.submit(t, conv.ID, "新指令", "")
				request := h.model.receive(t)
				if !strings.Contains(fmt.Sprint(request.body["messages"]), "NEW_INSTRUCTIONS") {
					t.Fatalf("system instructions do not carry the new definition: %v", request.body["messages"])
				}
				request.reply <- runtimeModelResponse{chunks: []string{"好"}}
				h.waitLog(t, conv.ID, conv.RootSessionID, 2)
			},
		},
		{
			// reload 加一个 virtual Executor 和一个共用 skill：已打开的空闲对话不用重新打开就有它们。
			name:      "reload_applies_new_executor_and_skill",
			executors: newLocalExecutors,
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				statuses := h.subscribeConversation(t, conv.ID)
				extra := newVirtualExecutor("extra", "新加的", "/workspace")
				added := &skill.Skill{
					Name:        "added",
					Description: "新加的技能",
					Path:        "/skills/added/SKILL.md",
				}
				h.setDefinitionsRequest(t, newReloadedDefinitions(h, append(newLocalExecutors(t), extra), added))
				waitEventsClosed(t, statuses.Events)
				if reason := statuses.GetCloseReason(); !errors.Is(reason, runtime.ErrConversationReconfigured) {
					t.Fatalf("subscription close reason = %v, want %v", reason, runtime.ErrConversationReconfigured)
				}
				details, err := h.rt.GetSessionDetails(t.Context(), &runtime.GetSessionDetailsRequest{
					ConversationID: conv.ID,
					SessionID:      conv.RootSessionID,
				})
				if err != nil || !slices.ContainsFunc(details.Executors, func(executor conversation.ExecutorDetails) bool { return executor.ID == "extra" }) {
					t.Fatalf("session executors = %+v, %v; want extra", details.Executors, err)
				}
				skills, err := h.rt.GetSkills(t.Context(), &runtime.GetSkillsRequest{ConversationID: conv.ID})
				if err != nil || !slices.ContainsFunc(skills, func(info skill.SkillInfo) bool { return info.Name == "added" }) {
					t.Fatalf("GetSkills() = %+v, %v; want added", skills, err)
				}
			},
		},
		{
			// 对话 A 的默认 Executor 在 reload 后变成不回 SSH 握手的远端：A 在自己的 goroutine 里卡到 ctx 截止，换定义失败、保留原配置；
			// 卡住期间对话 B 换完定义、照常收输入，新建对话也不受影响。
			name: "reload_does_not_block_other_conversations",
			executors: func(t *testing.T) []executor.Executor {
				return append(newLocalExecutors(t), newLocalExecutor(t, "remote"))
			},
			run: func(t *testing.T, h *runtimeHarness) {
				stuck, err := h.rt.CreateConversation(t.Context(), &runtime.CreateConversationRequest{
					AgentName:        "assistant",
					ExecutorSettings: defs.ExecutorSettings{DefaultExecutorID: "remote"},
				})
				if err != nil {
					t.Fatal(err)
				}
				other := h.create(t)
				otherStatuses := h.subscribeConversation(t, other.ID)
				listener := newUnresponsiveSSHExecutor(t, "remote")
				reloadCtx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
				defer cancel()
				reloaded := make(chan error, 1)
				go func() {
					_, err := h.rt.SetDefinitions(reloadCtx, newReloadedDefinitions(h, append(newLocalExecutors(t), listener.executor)))
					reloaded <- err
				}()
				listener.waitAccepted(t)
				start := time.Now()
				waitEventsClosed(t, otherStatuses.Events)
				h.submit(t, other.ID, "别等它", "")
				if _, err := h.rt.CreateConversation(t.Context(), &runtime.CreateConversationRequest{AgentName: "assistant"}); err != nil {
					t.Fatalf("CreateConversation() during the reload = %v", err)
				}
				if elapsed := time.Since(start); elapsed > 2*time.Second {
					t.Fatalf("other conversation and CreateConversation took %v during the reload, want within 2s", elapsed)
				}
				h.model.receive(t).reply <- runtimeModelResponse{chunks: []string{"好"}}
				select {
				case err := <-reloaded:
					if err != nil {
						t.Fatalf("SetDefinitions() = %v", err)
					}
				case <-time.After(10 * time.Second):
					t.Fatal("SetDefinitions did not return after the stuck conversation's ctx ended")
				}
				details, err := h.rt.GetSessionDetails(t.Context(), &runtime.GetSessionDetailsRequest{
					ConversationID: stuck.ID,
					SessionID:      stuck.RootSessionID,
				})
				if err != nil || len(details.Executors) == 0 || details.Executors[0].ID != "remote" || details.Executors[0].WorkspaceDirectory == "/project" {
					t.Fatalf("stuck conversation executors = %+v, %v; want the previous local remote kept", details.Executors, err)
				}
			},
		},
		{
			name:      "without_executors_stays_without_executors_after_reload",
			executors: newLocalExecutors,
			run: func(t *testing.T, h *runtimeHarness) {
				conv, err := h.rt.CreateConversation(t.Context(), &runtime.CreateConversationRequest{
					AgentName:        "assistant",
					WithoutExecutors: true,
				})
				if err != nil {
					t.Fatal(err)
				}
				statuses := h.subscribeConversation(t, conv.ID)
				extra := newVirtualExecutor("extra", "新加的", "/workspace")
				h.setDefinitionsRequest(t, newReloadedDefinitions(h, append(newLocalExecutors(t), extra)))
				waitEventsClosed(t, statuses.Events)
				details, err := h.rt.GetSessionDetails(t.Context(), &runtime.GetSessionDetailsRequest{
					ConversationID: conv.ID,
					SessionID:      conv.RootSessionID,
				})
				if err != nil || len(details.Executors) != 0 {
					t.Fatalf("without-executors executors = %+v, %v; want none", details.Executors, err)
				}
			},
		},
	}
	// 2. 在各运行状态替换定义，检查空闲对话新配置、忙碌对话列表、失败保留及实例继续运行。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store, model := openRuntimeStore(t), newRuntimeModel(t)
			opt := newTestRuntimeOpt(store, model)
			if tt.withoutModels {
				opt.Definitions.Agents[0].Model, opt.Definitions.Models = defs.ModelRef{}, nil
			}
			if tt.executors != nil {
				opt.Definitions.Executors = executor.NewConfigExecutorProvider(tt.executors(t))
			}
			tt.run(t, startTestRuntimeWithOpt(t, store, model, opt))
		})
	}
}

// setDefinitions 更新测试 Agent 的默认模型和模型目录。
func (h *runtimeHarness) setDefinitions(t *testing.T, agentModel defs.ModelRef, models ...*defs.ModelDefinition) runtime.SetDefinitionsResult {
	t.Helper()
	// 1. 创建只有 assistant 和指定模型目录的定义并提交。
	return h.setDefinitionsRequest(t, &runtime.Definitions{
		Agents: []*agent.AgentDefinition{{
			Name:         "assistant",
			Description:  "主 Agent",
			Instructions: "Test assistant",
			Model:        agentModel,
		}},
		Models: models,
	})
}

// setDefinitionsRequest 提交定义替换并检查结果。
func (h *runtimeHarness) setDefinitionsRequest(t *testing.T, request *runtime.Definitions) runtime.SetDefinitionsResult {
	t.Helper()
	// 1. 启动定义替换任务并收集结果。
	type setResult struct {
		result runtime.SetDefinitionsResult
		err    error
	}
	done := make(chan setResult, 1)
	go func() {
		result, err := h.rt.SetDefinitions(t.Context(), request)
		done <- setResult{
			result: result,
			err:    err,
		}
	}()
	// 2. 等待最多 5 秒，返回结果，超时或业务失败时结束测试。
	select {
	case set := <-done:
		if set.err != nil {
			t.Fatalf("SetDefinitions() error = %v", set.err)
		}
		return set.result
	case <-time.After(5 * time.Second):
		t.Fatal("SetDefinitions did not return within 5 seconds")
		return runtime.SetDefinitionsResult{}
	}
}

// TestRuntimeMCPServers 检查执行环境 MCP 的启动、换配置和退出。
func TestRuntimeMCPServers(t *testing.T) {
	// 1. 编译假 MCP server，列出连接启动、工具调用、换配置和进程退出场景。
	binary := buildFakeMCPServer(t)
	connectedFake := []mcpServerState{{
		executorID: defs.LocalExecutorID,
		serverID:   "fake",
		state:      mcpclient.ConnectionStateConnected,
	}}
	tests := []struct {
		name string
		// unsavedIdleTimeout 非零时替换没保存的对话没人用后的丢弃等待时长。
		unsavedIdleTimeout time.Duration
		run                func(t *testing.T, f *mcpRuntimeFixture)
	}{
		{
			// remote 绑定的 ssh-dev 不在对话中，unused 未被 Agent 使用；两者均不建立连接或启动进程。
			name: "used_servers_connect_without_input",
			run: func(t *testing.T, f *mcpRuntimeFixture) {
				f.waitMCPServers(t, connectedFake)
				if pid := f.waitPID(t, "fake", 0); !testprocess.IsAlive(pid) {
					t.Fatalf("fake server process %d is not running", pid)
				}
				for _, name := range []string{"unused", "remote"} {
					if _, err := os.Stat(f.getPIDPath(name)); !errors.Is(err, os.ErrNotExist) {
						t.Fatalf("%s server was started: %v", name, err)
					}
				}
			},
		},
		{
			// 没有 ssh-dev 的 remote 不影响这一轮：模型看得到 fake 的工具、看不到 remote 的，调用 fake 的 echo 照常拿到结果。
			name: "turn_uses_fake_without_remote",
			run: func(t *testing.T, f *mcpRuntimeFixture) {
				conv := f.conversation
				watcher := f.h.subscribeSession(t, conv.ID, conv.RootSessionID)
				f.h.submit(t, conv.ID, "调用 echo", "")
				request := f.model.receive(t)
				toolNames := getRequestToolNames(request.body)
				if !slices.Contains(toolNames, "mcp__fake__echo") || slices.ContainsFunc(toolNames, func(name string) bool {
					return strings.HasPrefix(name, "mcp__remote__") || strings.HasPrefix(name, "mcp__unused__")
				}) {
					t.Fatalf("model tools = %v, want fake tools only", toolNames)
				}
				request.reply <- runtimeModelResponse{calls: []llmkit.ToolCall{{
					ID:        "echo",
					Name:      "mcp__fake__echo",
					Arguments: `{"text":"MCP_ECHO_OK"}`,
				}}}
				next := f.model.receive(t)
				if !strings.Contains(fmt.Sprint(next.body), "MCP_ECHO_OK") {
					t.Fatalf("echo result missing from the next model request: %v", next.body)
				}
				next.reply <- runtimeModelResponse{chunks: []string{"好"}}
				events := collectUntil(t, watcher.Events, isTurnFinished)
				if finished := getSessionEvent(events[len(events)-1]).(*session.SessionTurnFinished); finished.Status != defs.TurnStatusCompleted {
					t.Fatalf("Turn = %+v, want completed", finished)
				}
			},
		},
		{
			// 只换模型目录时 fake 的定义不变，对话照样换配置：旧执行环境停止，旧进程结束；新执行环境起新进程，重新连上。
			name: "model_change_restarts_process",
			run: func(t *testing.T, f *mcpRuntimeFixture) {
				f.waitMCPServers(t, connectedFake)
				pid := f.waitPID(t, "fake", 0)
				statuses := f.h.subscribeConversation(t, f.conversation.ID)
				added := &defs.ModelDefinition{
					Ref: defs.ModelRef{
						ProviderID: "added",
						ModelID:    "c",
					},
					Target: &llmkit.Target{
						Protocol: llmkit.ProtocolOpenAIChat,
						BaseURL:  f.model.server.URL,
						Model:    "model-c",
					},
				}
				if result := f.h.setDefinitionsRequest(t, f.newDefinitions("fake", added)); len(result.PendingConversationIDs) != 0 {
					t.Fatalf("PendingConversationIDs = %v, want none", result.PendingConversationIDs)
				}
				// 订阅关闭，说明对话已经换上新配置。
				waitEventsClosed(t, statuses.Events)
				waitProcessExited(t, pid)
				newPID := f.waitPID(t, "fake", pid)
				f.waitMCPServers(t, connectedFake)
				if !testprocess.IsAlive(newPID) {
					t.Fatalf("fake server process %d of the reconfigured conversation is not running", newPID)
				}
			},
		},
		{
			// fake 的 Args 变了：对话换配置，旧进程结束、按新定义起新进程；extra 没分到 MCP server，仍然没有。
			name: "changed_args_replace_process",
			run: func(t *testing.T, f *mcpRuntimeFixture) {
				f.waitMCPServers(t, connectedFake)
				oldPID := f.waitPID(t, "fake", 0)
				if result := f.h.setDefinitionsRequest(t, f.newDefinitions("fake-2")); len(result.PendingConversationIDs) != 0 {
					t.Fatalf("PendingConversationIDs = %v, want none", result.PendingConversationIDs)
				}
				newPID := f.waitPID(t, "fake-2", 0)
				waitProcessExited(t, oldPID)
				f.waitMCPServers(t, connectedFake)
				if newPID == oldPID || !testprocess.IsAlive(newPID) {
					t.Fatalf("fake server process after reload = %d (alive %v), want a new running process", newPID, testprocess.IsAlive(newPID))
				}
			},
		},
		{
			// 正在跑的对话暂存配置：列进 PendingConversationIDs，等待期间执行环境和进程不动，新定义的进程不启动。
			name: "busy_conversation_keeps_process",
			run: func(t *testing.T, f *mcpRuntimeFixture) {
				conv := f.conversation
				f.waitMCPServers(t, connectedFake)
				pid := f.waitPID(t, "fake", 0)
				statuses := f.h.subscribeConversation(t, conv.ID)
				f.h.submit(t, conv.ID, "长任务", "")
				request := f.model.receive(t)
				collectUntil(t, statuses.Events, func(info runtime.SessionRuntimeInfo) bool { return info.State == session.SessionStateRunning })
				result := f.h.setDefinitionsRequest(t, f.newDefinitions("fake-2"))
				if !slices.Equal(result.PendingConversationIDs, []defs.ConversationID{conv.ID}) {
					t.Fatalf("PendingConversationIDs = %v, want [%s]", result.PendingConversationIDs, conv.ID)
				}
				request.reply <- runtimeModelResponse{chunks: []string{"完成"}}
				collectUntil(t, statuses.Events, isTurnCompletedInfo)
				if got := f.waitPID(t, "fake", 0); got != pid || !testprocess.IsAlive(pid) {
					t.Fatalf("fake server process = %d (alive %v), want %d kept", got, testprocess.IsAlive(pid), pid)
				}
				if _, err := os.Stat(f.getPIDPath("fake-2")); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("server with the new definition was started for a busy conversation: %v", err)
				}
				f.waitMCPServers(t, connectedFake)
			},
		},
		{
			// 换 Executor 设置：新执行环境起新进程，旧执行环境停掉、旧进程结束。
			name: "executor_settings_change_stops_old_process",
			run: func(t *testing.T, f *mcpRuntimeFixture) {
				f.waitMCPServers(t, connectedFake)
				oldPID := f.waitPID(t, "fake", 0)
				request := &runtime.SetConversationExecutorSettingsRequest{ConversationID: f.conversation.ID}
				if _, err := f.h.setExecutorSettings(t, request); err != nil {
					t.Fatalf("SetConversationExecutorSettings() error = %v", err)
				}
				newPID := f.waitPID(t, "fake", oldPID)
				waitProcessExited(t, oldPID)
				f.waitMCPServers(t, connectedFake)
				if !testprocess.IsAlive(newPID) {
					t.Fatalf("fake server process %d of the new environments is not running", newPID)
				}
			},
		},
		{
			// 没保存的对话没人用后到时丢弃，对话最终结束：它的执行环境停掉，进程结束。
			name:               "discarded_conversation_stops_process",
			unsavedIdleTimeout: 100 * time.Millisecond,
			run: func(t *testing.T, f *mcpRuntimeFixture) {
				subscriptionCtx, unsubscribe := context.WithCancel(t.Context())
				if _, err := f.h.rt.SubscribeConversation(subscriptionCtx, &runtime.SubscribeConversationRequest{ConversationID: f.conversation.ID}); err != nil {
					t.Fatal(err)
				}
				f.waitMCPServers(t, connectedFake)
				pid := f.waitPID(t, "fake", 0)
				unsubscribe()
				waitConversationDiscarded(t, f.h, f.conversation.ID)
				waitProcessExited(t, pid)
			},
		},
		{
			// Runtime 退出时等对话和它的执行环境停完，进程随之结束。
			name: "runtime_exit_stops_process",
			run: func(t *testing.T, f *mcpRuntimeFixture) {
				f.waitMCPServers(t, connectedFake)
				pid := f.waitPID(t, "fake", 0)
				if err := f.h.stop(t); !errors.Is(err, context.Canceled) {
					t.Fatalf("Runtime.Run() = %v, want context.Canceled", err)
				}
				waitProcessExited(t, pid)
			},
		},
		{
			// 冷打开：重启后按记录里的设置打开已保存的对话，同样不等输入就连上。
			name: "cold_open_starts_process",
			run: func(t *testing.T, f *mcpRuntimeFixture) {
				f.h.completeRound(t, f.conversation, "保存", 2)
				oldPID := f.waitPID(t, "fake", 0)
				f.h.stop(t)
				waitProcessExited(t, oldPID)
				f.h = startTestRuntimeWithOpt(t, f.store, f.model, runtime.NewRuntimeOpt(f.store.opt.Records, f.store.opt.Logs, f.store.opt.ProjectLogs, f.newDefinitions("fake")))
				request := &runtime.OpenConversationRequest{ConversationID: f.conversation.ID}
				if _, err := f.h.rt.OpenConversation(t.Context(), request); err != nil {
					t.Fatal(err)
				}
				f.waitMCPServers(t, connectedFake)
				if pid := f.waitPID(t, "fake", oldPID); !testprocess.IsAlive(pid) {
					t.Fatalf("fake server process %d is not running after the cold open", pid)
				}
			},
		},
		{
			// 一次 GetMCPServers 同时返回执行环境的 MCP server（ExecutorID 是环境 ID）和客户端登记的 server（ExecutorID 是 client），环境在前。
			name: "environment_and_client_servers_listed_together",
			run: func(t *testing.T, f *mcpRuntimeFixture) {
				f.waitMCPServers(t, connectedFake)
				f.setClientExecutor(t, "c1", f.newClientServer(clientFakeServerID, "client"))
				f.waitMCPServers(t, []mcpServerState{connectedFake[0], {
					executorID: "c1",
					serverID:   clientFakeServerID,
					state:      mcpclient.ConnectionStateConnected,
				}})
			},
		},
		{
			name: "conversation_not_open",
			run: func(t *testing.T, f *mcpRuntimeFixture) {
				_, err := f.h.rt.GetMCPServers(t.Context(), &runtime.GetConversationRequest{ConversationID: defs.NewConversationID()})
				if !errors.Is(err, runtime.ErrConversationNotOpen) {
					t.Fatalf("GetMCPServers() error = %v, want %v", err, runtime.ErrConversationNotOpen)
				}
			},
		},
	}
	// 2. 运行执行环境 MCP 场景，检查连接状态、工具名、换配置前后的进程及对话退出清理。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store, model := openRuntimeStore(t), newRuntimeModel(t)
			f := &mcpRuntimeFixture{
				store:        store,
				model:        model,
				binary:       binary,
				pidDirectory: t.TempDir(),
				executors:    newMCPTestExecutors(t),
			}
			opt := runtime.NewRuntimeOpt(store.opt.Records, store.opt.Logs, store.opt.ProjectLogs, f.newDefinitions("fake"))
			if tt.unsavedIdleTimeout != 0 {
				opt.WithUnsavedConversationIdleTimeout(tt.unsavedIdleTimeout)
			}
			f.h = startTestRuntimeWithOpt(t, store, model, opt)
			conv, err := f.h.rt.CreateConversation(t.Context(), &runtime.CreateConversationRequest{AgentName: "assistant"})
			if err != nil {
				t.Fatal(err)
			}
			f.conversation = conv
			tt.run(t, f)
		})
	}
}

// mcpRuntimeFixture 是 MCP 测试一个用例的 Runtime 和对话。
type mcpRuntimeFixture struct {
	store        *runtimeStore
	model        *runtimeModel
	h            *runtimeHarness
	conversation defs.Conversation
	// binary 是编译好的假 MCP server。
	binary string
	// pidDirectory 是各 MCP server 启动时写进程号文件的目录。
	pidDirectory string
	// executors 是本机 Executor local 和 extra，各用自己的临时目录。
	executors []executor.Executor
}

// mcpServerState 是 GetMCPServers 一项里测试关心的部分。
type mcpServerState struct {
	executorID string
	serverID   string
	state      mcpclient.ConnectionState
}

// newDefinitions 创建测试 Agent、模型和执行环境 MCP 定义。
func (f *mcpRuntimeFixture) newDefinitions(fakePIDName string, extraModels ...*defs.ModelDefinition) *runtime.Definitions {
	// 1. 使用 local 和 extra，追加模型，Agent 只用 fake 和 remote；fake 绑定 local，unused 绑定两环境，remote 绑定 ssh-dev。
	definitions := newTestRuntimeOpt(f.store, f.model).Definitions
	definitions.Executors = executor.NewConfigExecutorProvider(f.executors)
	definitions.Agents[0].MCPServerIDs = defs.OptionalStringList{"fake", "remote"}
	definitions.Models = append(definitions.Models, extraModels...)
	definitions.MCPServers = []*mcpclient.ServerDefinition{
		f.newServerDefinition("fake", []string{defs.LocalExecutorID}, fakePIDName),
		f.newServerDefinition("unused", []string{defs.LocalExecutorID, "extra"}, "unused"),
		f.newServerDefinition("remote", []string{"ssh-dev"}, "remote"),
	}
	return definitions
}

// newServerDefinition 创建写出进程号的 stdio 假 MCP server 定义。
func (f *mcpRuntimeFixture) newServerDefinition(id string, executorIDs []string, pidName string) *mcpclient.ServerDefinition {
	// 1. 填入 Executor、启动命令、进程号文件和超时。
	return &mcpclient.ServerDefinition{
		ID:             id,
		Type:           mcpclient.ServerTransportStdio,
		Command:        f.binary,
		Args:           []string{"-pidfile", f.getPIDPath(pidName)},
		Env:            map[string]string{"GORACE": strings.TrimSpace(os.Getenv("GORACE") + " atexit_sleep_ms=0")},
		ExecutorIDs:    executorIDs,
		StartupTimeout: 5 * time.Second,
		ToolTimeout:    30 * time.Second,
	}
}

// newMCPTestExecutors 创建各有独立目录的 local 和 extra Executor。
func newMCPTestExecutors(t *testing.T) []executor.Executor {
	t.Helper()
	// 1. 返回两个本机 Executor。
	return []executor.Executor{newLocalExecutor(t, defs.LocalExecutorID), newLocalExecutor(t, "extra")}
}

// getPIDPath 返回假 MCP server 的进程号文件路径。
func (f *mcpRuntimeFixture) getPIDPath(name string) string {
	// 1. 在夹具目录中拼接名称和 .pid 后缀。
	return filepath.Join(f.pidDirectory, name+".pid")
}

// waitPID 等待进程号文件出现且不等于前一次进程号。
func (f *mcpRuntimeFixture) waitPID(t *testing.T, name string, previous int) int {
	t.Helper()
	// 1. 在 5 秒内轮询文件并解析新进程号，超时则结束测试。
	deadline := time.Now().Add(5 * time.Second)
	for {
		content, err := os.ReadFile(f.getPIDPath(name))
		if value, complete := strings.CutSuffix(string(content), "\n"); err == nil && complete {
			if pid, err := strconv.Atoi(value); err == nil && pid != previous {
				return pid
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s server did not write a new process ID (previous %d): %q, %v", name, previous, content, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// getMCPServerStates 读取测试关心的 MCP 连接状态。
func (f *mcpRuntimeFixture) getMCPServerStates(t *testing.T) []mcpServerState {
	t.Helper()
	// 1. 查询对话的 MCP 连接。
	servers, err := f.h.rt.GetMCPServers(t.Context(), &runtime.GetConversationRequest{ConversationID: f.conversation.ID})
	if err != nil {
		t.Fatalf("GetMCPServers() error = %v", err)
	}
	// 2. 提取 Executor、server ID 和状态后返回。
	states := make([]mcpServerState, 0, len(servers))
	for _, server := range servers {
		states = append(states, mcpServerState{
			executorID: server.ExecutorID,
			serverID:   server.ServerID,
			state:      server.State,
		})
	}
	return states
}

// waitMCPServers 等待对话 MCP 连接状态与预期相同。
func (f *mcpRuntimeFixture) waitMCPServers(t *testing.T, want []mcpServerState) {
	t.Helper()
	// 1. 在 5 秒内轮询连接状态，不匹配则继续等待。
	deadline := time.Now().Add(5 * time.Second)
	for {
		got := f.getMCPServerStates(t)
		if slices.Equal(got, want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("MCP servers = %+v, want %+v", got, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// waitProcessExited 等待指定进程结束。
func waitProcessExited(t *testing.T, pid int) {
	t.Helper()
	// 1. 在 5 秒内轮询进程，不再存在时返回，超时则结束测试。
	deadline := time.Now().Add(5 * time.Second)
	for testprocess.IsAlive(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("server process %d is still running", pid)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// commandTransport 保存假 MCP server 命令，每次 Connect 使用新的 exec.Cmd 和命令传输。
type commandTransport struct {
	command   string
	arguments []string
}

// Connect 启动新的假 MCP server 命令并建立连接。
func (t *commandTransport) Connect(ctx context.Context) (mcp.Connection, error) {
	// 1. 本次创建独立 exec.Cmd，交给 MCP 命令传输建立连接。
	command := exec.Command(t.command, t.arguments...)
	command.Env = append(command.Environ(), "GORACE="+strings.TrimSpace(os.Getenv("GORACE")+" atexit_sleep_ms=0"))
	return (&mcp.CommandTransport{Command: command}).Connect(ctx)
}

// clientFakeServerID 是客户端登记的假 MCP server 的 ID，模型看到的工具名是 mcp__clientfake__<原名>。
const clientFakeServerID = "clientfake"

// newClientServer 创建客户端登记的假 MCP server。
func (f *mcpRuntimeFixture) newClientServer(id, pidName string) conversation.ClientMCPServer {
	// 1. 填入 ID 和命令传输，启动时写出指定进程号文件。
	return conversation.ClientMCPServer{
		ID: id,
		Transport: &commandTransport{
			command:   f.binary,
			arguments: []string{"-pidfile", f.getPIDPath(pidName)},
		},
	}
}

// setClientExecutor 以指定客户端 ID 替换对话的 MCP 登记。
func (f *mcpRuntimeFixture) setClientExecutor(t *testing.T, executorID string, servers ...conversation.ClientMCPServer) {
	t.Helper()
	// 1. 提交全部 server，失败则结束测试。
	request := &runtime.SetClientExecutorRequest{
		ConversationID: f.conversation.ID,
		ConnectionID:   "ws-" + executorID,
		ExecutorID:     executorID,
		Servers:        servers,
	}
	if err := f.h.rt.SetClientExecutor(t.Context(), request); err != nil {
		t.Fatalf("SetClientExecutor() error = %v", err)
	}
}

// getClientStates 返回 MCP 列表中属于客户端的条目。
func (f *mcpRuntimeFixture) getClientStates(t *testing.T) []mcpServerState {
	t.Helper()
	// 1. 只保留测试里登记的两个客户端执行环境。
	return slices.DeleteFunc(f.getMCPServerStates(t), func(state mcpServerState) bool { return state.executorID != "c1" && state.executorID != "c2" })
}

// waitClientServers 等待客户端 MCP 连接状态匹配预期。
func (f *mcpRuntimeFixture) waitClientServers(t *testing.T, want ...mcpServerState) {
	t.Helper()
	// 1. 在 5 秒内轮询客户端条目，超时则结束测试。
	deadline := time.Now().Add(5 * time.Second)
	for {
		got := f.getClientStates(t)
		if slices.Equal(got, want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("client MCP servers = %+v, want %+v", got, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// runClientTurn 运行一轮可选 MCP 工具调用，返回工具名和后续请求。
func (f *mcpRuntimeFixture) runClientTurn(t *testing.T, watcher *runtime.SessionSubscription, calls ...llmkit.ToolCall) (toolNames []string, nextRequestBody string) {
	t.Helper()
	// 1. 提交输入，取出首次模型请求中的工具名。
	conv := f.conversation
	f.h.submit(t, conv.ID, "这一轮", "")
	request := f.model.receive(t)
	toolNames = getRequestToolNames(request.body)
	// 2. 指定工具调用时先回复调用，再取出带工具结果的后续请求。
	if len(calls) > 0 {
		request.reply <- runtimeModelResponse{calls: calls}
		request = f.model.receive(t)
		nextRequestBody = fmt.Sprint(request.body)
	}
	// 3. 发送最终回复，等待本轮成功结束后返回请求信息。
	request.reply <- runtimeModelResponse{chunks: []string{"好"}}
	events := collectUntil(t, watcher.Events, isTurnFinished)
	if finished := getSessionEvent(events[len(events)-1]).(*session.SessionTurnFinished); finished.Status != defs.TurnStatusCompleted {
		t.Fatalf("Turn = %+v, want completed", finished)
	}
	return toolNames, nextRequestBody
}

// hasClientFakeTools 工具列表中是否包含客户端假 server 的 echo？
func hasClientFakeTools(toolNames []string) bool {
	// 1. 查找带客户端 server 前缀的 echo 工具名。
	return slices.Contains(toolNames, "mcp__"+clientFakeServerID+"__echo")
}

// TestRuntimeClientExecutors 检查客户端 MCP 登记、工具使用和进程收尾。
func TestRuntimeClientExecutors(t *testing.T) {
	// 1. 编译假 MCP server，列出客户端登记替换、工具调用和进程退出场景。
	binary := buildFakeMCPServer(t)
	connectedClient := mcpServerState{
		executorID: "c1",
		serverID:   clientFakeServerID,
		state:      mcpclient.ConnectionStateConnected,
	}
	tests := []struct {
		name string
		// agentMCPServerIDs 是 Agent 的 mcp_servers，nil 表示省略。
		agentMCPServerIDs defs.OptionalStringList
		// unsavedIdleTimeout 非零时替换没保存的对话没人用后的丢弃等待时长。
		unsavedIdleTimeout time.Duration
		run                func(t *testing.T, f *mcpRuntimeFixture)
	}{
		{
			// 登记不换对话配置：登记前建的订阅一直开着，登记前后的 Turn 都由它读到；下一轮有客户端的工具并能调用。
			name: "registration_reaches_next_turn_without_rebuild",
			run: func(t *testing.T, f *mcpRuntimeFixture) {
				watcher := f.h.subscribeSession(t, f.conversation.ID, f.conversation.RootSessionID)
				if toolNames, _ := f.runClientTurn(t, watcher); hasClientFakeTools(toolNames) {
					t.Fatalf("model tools before registration = %v, want no client tools", toolNames)
				}
				f.setClientExecutor(t, "c1", f.newClientServer(clientFakeServerID, "client"))
				f.waitClientServers(t, connectedClient)
				call := llmkit.ToolCall{
					ID:        "echo",
					Name:      "mcp__" + clientFakeServerID + "__echo",
					Arguments: `{"text":"CLIENT_ECHO_OK"}`,
				}
				toolNames, next := f.runClientTurn(t, watcher, call)
				if !hasClientFakeTools(toolNames) {
					t.Fatalf("model tools after registration = %v, want the client server's tools", toolNames)
				}
				if !strings.Contains(next, "CLIENT_ECHO_OK") {
					t.Fatalf("echo result missing from the next model request: %s", next)
				}
			},
		},
		{
			name: "empty_registration_removes_tools_and_stops_process",
			run: func(t *testing.T, f *mcpRuntimeFixture) {
				watcher := f.h.subscribeSession(t, f.conversation.ID, f.conversation.RootSessionID)
				f.setClientExecutor(t, "c1", f.newClientServer(clientFakeServerID, "client"))
				f.waitClientServers(t, connectedClient)
				pid := f.waitPID(t, "client", 0)
				if toolNames, _ := f.runClientTurn(t, watcher); !hasClientFakeTools(toolNames) {
					t.Fatalf("model tools = %v, want the client server's tools", toolNames)
				}
				f.setClientExecutor(t, "c1")
				waitProcessExited(t, pid)
				f.waitClientServers(t)
				if toolNames, _ := f.runClientTurn(t, watcher); hasClientFakeTools(toolNames) {
					t.Fatalf("model tools after removal = %v, want no client tools", toolNames)
				}
			},
		},
		{
			// 同一条客户端连接再登记一次：旧连接的进程结束，新进程起来，工具仍在。
			name: "replacing_registration_swaps_process",
			run: func(t *testing.T, f *mcpRuntimeFixture) {
				watcher := f.h.subscribeSession(t, f.conversation.ID, f.conversation.RootSessionID)
				f.setClientExecutor(t, "c1", f.newClientServer(clientFakeServerID, "client-1"))
				f.waitClientServers(t, connectedClient)
				oldPID := f.waitPID(t, "client-1", 0)
				f.setClientExecutor(t, "c1", f.newClientServer(clientFakeServerID, "client-2"))
				newPID := f.waitPID(t, "client-2", 0)
				waitProcessExited(t, oldPID)
				f.waitClientServers(t, connectedClient)
				if !testprocess.IsAlive(newPID) {
					t.Fatalf("new client server process %d is not running", newPID)
				}
				if toolNames, _ := f.runClientTurn(t, watcher); !hasClientFakeTools(toolNames) {
					t.Fatalf("model tools = %v, want the client server's tools", toolNames)
				}
			},
		},
		{
			// 两条客户端连接各自登记，互不影响：移除一条只停它的进程。
			name: "clients_register_independently",
			run: func(t *testing.T, f *mcpRuntimeFixture) {
				f.setClientExecutor(t, "c1", f.newClientServer("first", "first"))
				f.setClientExecutor(t, "c2", f.newClientServer("second", "second"))
				first, second := f.waitPID(t, "first", 0), f.waitPID(t, "second", 0)
				f.waitClientServers(t,
					mcpServerState{
						executorID: "c1",
						serverID:   "first",
						state:      mcpclient.ConnectionStateConnected,
					},
					mcpServerState{
						executorID: "c2",
						serverID:   "second",
						state:      mcpclient.ConnectionStateConnected,
					})
				f.setClientExecutor(t, "c1")
				waitProcessExited(t, first)
				f.waitClientServers(t, mcpServerState{
					executorID: "c2",
					serverID:   "second",
					state:      mcpclient.ConnectionStateConnected,
				})
				if !testprocess.IsAlive(second) {
					t.Fatalf("process %d of the other client was stopped", second)
				}
			},
		},
		{
			// Agent 写了 mcp_servers 时只认配置里的 id：客户端的连接仍然登记并可见，但模型没有它的工具。
			name:              "agent_mcp_servers_excludes_client_tools",
			agentMCPServerIDs: defs.OptionalStringList{"configured"},
			run: func(t *testing.T, f *mcpRuntimeFixture) {
				watcher := f.h.subscribeSession(t, f.conversation.ID, f.conversation.RootSessionID)
				f.setClientExecutor(t, "c1", f.newClientServer(clientFakeServerID, "client"))
				f.waitClientServers(t, connectedClient)
				if toolNames, _ := f.runClientTurn(t, watcher); hasClientFakeTools(toolNames) {
					t.Fatalf("model tools = %v, want no client tools when the agent lists mcp_servers", toolNames)
				}
			},
		},
		{
			// reload 原地换配置：旧订阅关闭，客户端登记和进程不动，下一轮仍有客户端的工具。
			name: "reload_keeps_registration_and_process",
			run: func(t *testing.T, f *mcpRuntimeFixture) {
				f.setClientExecutor(t, "c1", f.newClientServer(clientFakeServerID, "client"))
				f.waitClientServers(t, connectedClient)
				pid := f.waitPID(t, "client", 0)
				statuses := f.h.subscribeConversation(t, f.conversation.ID)
				added := &defs.ModelDefinition{
					Ref: defs.ModelRef{
						ProviderID: "added",
						ModelID:    "c",
					},
					Target: &llmkit.Target{
						Protocol: llmkit.ProtocolOpenAIChat,
						BaseURL:  f.model.server.URL,
						Model:    "model-c",
					},
				}
				definitions := newTestRuntimeOpt(f.store, f.model).Definitions
				definitions.Models = append(definitions.Models, added)
				f.h.setDefinitionsRequest(t, definitions)
				waitEventsClosed(t, statuses.Events)
				if got := f.getClientStates(t); !slices.Equal(got, []mcpServerState{connectedClient}) {
					t.Fatalf("client MCP servers right after reload = %+v, want %+v without reconnecting", got, connectedClient)
				}
				if !testprocess.IsAlive(pid) {
					t.Fatalf("client server process %d was stopped by the reload", pid)
				}
				watcher := f.h.subscribeSession(t, f.conversation.ID, f.conversation.RootSessionID)
				if toolNames, _ := f.runClientTurn(t, watcher); !hasClientFakeTools(toolNames) {
					t.Fatalf("model tools after reload = %v, want the client server's tools", toolNames)
				}
			},
		},
		{
			name: "executor_settings_change_keeps_registration_and_process",
			run: func(t *testing.T, f *mcpRuntimeFixture) {
				f.setClientExecutor(t, "c1", f.newClientServer(clientFakeServerID, "client"))
				f.waitClientServers(t, connectedClient)
				pid := f.waitPID(t, "client", 0)
				statuses := f.h.subscribeConversation(t, f.conversation.ID)
				request := &runtime.SetConversationExecutorSettingsRequest{ConversationID: f.conversation.ID}
				if _, err := f.h.setExecutorSettings(t, request); err != nil {
					t.Fatalf("SetConversationExecutorSettings() error = %v", err)
				}
				waitEventsClosed(t, statuses.Events)
				if got := f.getClientStates(t); !slices.Equal(got, []mcpServerState{connectedClient}) {
					t.Fatalf("client MCP servers after the settings change = %+v, want %+v", got, connectedClient)
				}
				if !testprocess.IsAlive(pid) {
					t.Fatalf("client server process %d was stopped by the settings change", pid)
				}
				watcher := f.h.subscribeSession(t, f.conversation.ID, f.conversation.RootSessionID)
				if toolNames, _ := f.runClientTurn(t, watcher); !hasClientFakeTools(toolNames) {
					t.Fatalf("model tools after the settings change = %v, want the client server's tools", toolNames)
				}
			},
		},
		{
			// 没保存的对话没人用后到时丢弃，对话最终结束：客户端登记的进程结束。
			name:               "discarded_conversation_stops_client_process",
			unsavedIdleTimeout: 100 * time.Millisecond,
			run: func(t *testing.T, f *mcpRuntimeFixture) {
				subscriptionCtx, unsubscribe := context.WithCancel(t.Context())
				if _, err := f.h.rt.SubscribeConversation(subscriptionCtx, &runtime.SubscribeConversationRequest{ConversationID: f.conversation.ID}); err != nil {
					t.Fatal(err)
				}
				f.setClientExecutor(t, "c1", f.newClientServer(clientFakeServerID, "client"))
				f.waitClientServers(t, connectedClient)
				pid := f.waitPID(t, "client", 0)
				unsubscribe()
				waitConversationDiscarded(t, f.h, f.conversation.ID)
				waitProcessExited(t, pid)
			},
		},
		{
			name: "runtime_exit_stops_client_process",
			run: func(t *testing.T, f *mcpRuntimeFixture) {
				f.setClientExecutor(t, "c1", f.newClientServer(clientFakeServerID, "client"))
				f.waitClientServers(t, connectedClient)
				pid := f.waitPID(t, "client", 0)
				if err := f.h.stop(t); !errors.Is(err, context.Canceled) {
					t.Fatalf("Runtime.Run() = %v, want context.Canceled", err)
				}
				waitProcessExited(t, pid)
			},
		},
		{
			name: "conversation_not_open",
			run: func(t *testing.T, f *mcpRuntimeFixture) {
				request := &runtime.SetClientExecutorRequest{
					ConversationID: defs.NewConversationID(),
					ConnectionID:   "ws-c1",
					ExecutorID:     "c1",
					Servers:        []conversation.ClientMCPServer{f.newClientServer(clientFakeServerID, "client")},
				}
				if err := f.h.rt.SetClientExecutor(t.Context(), request); !errors.Is(err, runtime.ErrConversationNotOpen) {
					t.Fatalf("SetClientExecutor() error = %v, want %v", err, runtime.ErrConversationNotOpen)
				}
				if _, err := os.Stat(f.getPIDPath("client")); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("client server was started for a conversation that is not open: %v", err)
				}
			},
		},
		{
			// 登记里有建不出连接的 server（没有 ID）：报错，这条客户端连接之前的登记原样保留，不启动新进程。
			name: "invalid_server_changes_nothing",
			run: func(t *testing.T, f *mcpRuntimeFixture) {
				f.setClientExecutor(t, "c1", f.newClientServer(clientFakeServerID, "client-1"))
				f.waitClientServers(t, connectedClient)
				pid := f.waitPID(t, "client-1", 0)
				request := &runtime.SetClientExecutorRequest{
					ConversationID: f.conversation.ID,
					ConnectionID:   "ws-c1",
					ExecutorID:     "c1",
					Servers:        []conversation.ClientMCPServer{f.newClientServer("other", "client-2"), f.newClientServer("", "client-3")},
				}
				if err := f.h.rt.SetClientExecutor(t.Context(), request); err == nil {
					t.Fatal("SetClientExecutor() error = nil, want an error for the server without an ID")
				}
				f.waitClientServers(t, connectedClient)
				if !testprocess.IsAlive(pid) {
					t.Fatalf("previous client server process %d was stopped by a rejected registration", pid)
				}
				for _, name := range []string{"client-2", "client-3"} {
					if _, err := os.Stat(f.getPIDPath(name)); !errors.Is(err, os.ErrNotExist) {
						t.Fatalf("server %s was started by a rejected registration: %v", name, err)
					}
				}
			},
		},
	}
	// 2. 登记、替换和移除客户端 server，检查下一轮工具、客户端独立性、配置更新保留及进程退出。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store, model := openRuntimeStore(t), newRuntimeModel(t)
			f := &mcpRuntimeFixture{
				store:        store,
				model:        model,
				binary:       binary,
				pidDirectory: t.TempDir(),
				executors:    newMCPTestExecutors(t),
			}
			opt := newTestRuntimeOpt(store, model)
			opt.Definitions.Agents[0].MCPServerIDs = tt.agentMCPServerIDs
			opt.Definitions.Executors = executor.NewConfigExecutorProvider(f.executors)
			if tt.unsavedIdleTimeout != 0 {
				opt.WithUnsavedConversationIdleTimeout(tt.unsavedIdleTimeout)
			}
			f.h = startTestRuntimeWithOpt(t, store, model, opt)
			conv, err := f.h.rt.CreateConversation(t.Context(), &runtime.CreateConversationRequest{AgentName: "assistant"})
			if err != nil {
				t.Fatal(err)
			}
			f.conversation = conv
			tt.run(t, f)
		})
	}
}

// getRequestToolNames 从模型请求提取全部工具名。
func getRequestToolNames(body map[string]any) []string {
	// 1. 按请求顺序读取 tools 中的 function.name。
	var names []string
	tools, _ := body["tools"].([]any)
	for _, value := range tools {
		names = append(names, value.(map[string]any)["function"].(map[string]any)["name"].(string))
	}
	return names
}

// TestRuntimeTelemetry 检查主任务委派与结果汇总的遥测。
func TestRuntimeTelemetry(t *testing.T) {
	// 1. 创建内存遥测和 Runtime。
	p := telemetrytest.NewPipeline(t)
	store, model := openRuntimeStore(t), newRuntimeModel(t)
	opt := newTestRuntimeOpt(store, model)
	opt.Telemetry = p.Telemetry
	h := startTestRuntimeWithOpt(t, store, model, opt)

	// 2. 启动根任务并让它委派子任务。
	conv := h.create(t)
	h.submit(t, conv.ID, "请委派一个审查任务", "")
	h.model.receive(t).reply <- runtimeModelResponse{
		calls: []llmkit.ToolCall{{
			ID:        "spawn",
			Name:      "spawn_agent",
			Arguments: `{"task_name":"review","message":"检查登录模块"}`,
		}},
		usage: &runtimeModelUsage{
			input:  100,
			output: 10,
		},
	}
	root, child := h.model.receiveRootAndTask(t, "review")
	root.reply <- runtimeModelResponse{
		chunks: []string{"已委派"},
		usage: &runtimeModelUsage{
			input:  150,
			output: 20,
		},
	}
	// 3. 等待根 Session 第一轮结束，再让子任务完成；子任务结果作为新输入开启根 Session 的第二轮，回复汇总。
	p.WaitEndedSpans(t, "invoke_agent assistant", 1)
	child.reply <- runtimeModelResponse{
		chunks: []string{"子任务完成"},
		usage: &runtimeModelUsage{
			input:  80,
			output: 5,
		},
	}
	h.model.receive(t).reply <- runtimeModelResponse{
		chunks: []string{"已汇总"},
		usage: &runtimeModelUsage{
			input:  200,
			output: 30,
		},
	}

	// 4. 等待三个 Turn 和对应工具、模型 span 结束，读取最终指标与日志；chat 和 tool 的 span、指标与日志先于所属 Turn span 写完。
	turnSpans := p.WaitEndedSpans(t, "invoke_agent assistant", 3)
	spawnSpan := p.WaitEndedSpans(t, "execute_tool spawn_agent", 1)[0]
	chatSpans := p.WaitEndedSpans(t, "chat test", 4)
	childID := h.getChildSessionID(t, conv)
	rootTurns := filterSpans(turnSpans, "openvaala.session.id", string(conv.RootSessionID))
	childTurns := filterSpans(turnSpans, "openvaala.session.id", string(childID))
	if len(rootTurns) != 2 || len(childTurns) != 1 {
		t.Fatalf("root turns = %d, child turns = %d; want 2 and 1", len(rootTurns), len(childTurns))
	}

	// 5. 准备父子 span、用量、日志内容和活跃对话数断言。
	tests := []struct {
		name  string
		check func(t *testing.T)
	}{
		{
			name: "child_turn_under_spawn_tool",
			check: func(t *testing.T) {
				if spawnSpan.Parent().SpanID() != rootTurns[0].SpanContext().SpanID() {
					t.Fatalf("spawn_agent parent = %s, want first root turn", spawnSpan.Parent().SpanID())
				}
				if childTurns[0].Parent().SpanID() != spawnSpan.SpanContext().SpanID() ||
					childTurns[0].SpanContext().TraceID() != rootTurns[0].SpanContext().TraceID() {
					t.Fatal("child turn is not in the root trace under spawn_agent")
				}
			},
		},
		{
			name: "chat_spans_under_turns",
			check: func(t *testing.T) {
				turnSpanIDs := make(map[trace.SpanID]bool)
				for _, span := range turnSpans {
					turnSpanIDs[span.SpanContext().SpanID()] = true
				}
				for _, span := range chatSpans {
					if !turnSpanIDs[span.Parent().SpanID()] || telemetrytest.GetSpanAttribute(span, "openvaala.model_call.id") == "" {
						t.Fatalf("chat span %v is not under a turn or lacks a model call ID", span.Attributes())
					}
				}
			},
		},
		{
			name: "token_usage_sums",
			check: func(t *testing.T) {
				input := p.GetMetricSum(t, "gen_ai.client.inference.usage.input_tokens")
				output := p.GetMetricSum(t, "gen_ai.client.inference.usage.output_tokens")
				if input != 530 || output != 65 {
					t.Fatalf("tokens = %v input, %v output; want 530 and 65", input, output)
				}
			},
		},
		{
			name: "log_identity",
			check: func(t *testing.T) {
				for _, record := range p.WaitLogRecords(t, "turn finished", 3) {
					if record["gen_ai.conversation.id"] != string(conv.ID) || record["openvaala.session.id"] == nil || record["openvaala.turn.id"] == nil {
						t.Fatalf("turn finished log lacks identity: %v", record)
					}
				}
				for _, record := range p.WaitLogRecords(t, "model call finished", 4) {
					if record["openvaala.model_call.id"] == nil || record["gen_ai.conversation.id"] != string(conv.ID) {
						t.Fatalf("model call log lacks identity: %v", record)
					}
				}
				tools := p.GetLogRecords(t, "tool call finished")
				if len(tools) != 1 || tools[0]["gen_ai.tool.call.id"] != "spawn" {
					t.Fatalf("tool call logs = %v", tools)
				}
			},
		},
		{
			name: "conversation_started_log",
			check: func(t *testing.T) {
				records := p.GetLogRecords(t, "conversation started")
				if len(records) != 1 || records[0]["gen_ai.conversation.id"] != string(conv.ID) {
					t.Fatalf("conversation started logs = %v", records)
				}
			},
		},
		{
			name: "logs_have_no_prompt_content",
			check: func(t *testing.T) {
				for _, text := range []string{"请委派一个审查任务", "检查登录模块", "子任务完成", "已汇总"} {
					if strings.Contains(p.GetLogText(), text) {
						t.Fatalf("logs contain %q", text)
					}
				}
			},
		},
		{
			name: "spans_carry_conversation_content",
			check: func(t *testing.T) {
				if !strings.Contains(telemetrytest.GetSpanAttribute(rootTurns[0], "gen_ai.input.messages"), "请委派一个审查任务") ||
					!strings.Contains(telemetrytest.GetSpanAttribute(rootTurns[0], "gen_ai.output.messages"), "已委派") {
					t.Fatalf("root turn content = %v", rootTurns[0].Attributes())
				}
				if !strings.Contains(telemetrytest.GetSpanAttribute(spawnSpan, "gen_ai.tool.call.arguments"), "检查登录模块") {
					t.Fatalf("spawn_agent arguments = %q", telemetrytest.GetSpanAttribute(spawnSpan, "gen_ai.tool.call.arguments"))
				}
				if !hasSpanAttributeText(chatSpans, "gen_ai.input.messages", "检查登录模块") {
					t.Error("no chat span carries the child task message in gen_ai.input.messages")
				}
				if !hasSpanAttributeText(chatSpans, "gen_ai.output.messages", "已汇总") {
					t.Error("no chat span carries the model reply in gen_ai.output.messages")
				}
			},
		},
		{
			name: "turn_summary_and_steps",
			check: func(t *testing.T) {
				root := rootTurns[0]
				if telemetrytest.GetSpanAttribute(root, "openvaala.turn.step_count") != "2" ||
					telemetrytest.GetSpanAttribute(root, "openvaala.turn.tool_calls") != "1" ||
					telemetrytest.GetSpanAttribute(root, "gen_ai.usage.input_tokens") != "250" ||
					telemetrytest.GetSpanAttribute(spawnSpan, "openvaala.turn.step") != "1" {
					t.Fatalf("root turn = %v, spawn = %v", root.Attributes(), spawnSpan.Attributes())
				}
			},
		},
		{
			name: "active_conversation_gauge",
			check: func(t *testing.T) {
				if got := p.GetMetricSum(t, "openvaala.conversation.active"); got != 1 {
					t.Fatalf("active conversations = %v, want 1", got)
				}
			},
		},
	}
	// 6. 逐个核对遥测，再停止 Runtime 检查对话计数归零。
	for _, tt := range tests {
		t.Run(tt.name, tt.check)
	}

	// 停止 Runtime 后：运行中对话数回到 0，对话以正常停止（INFO）收尾。
	t.Run("stop_releases_conversation", func(t *testing.T) {
		h.stop(t)
		if got := p.GetMetricSum(t, "openvaala.conversation.active"); got != 0 {
			t.Fatalf("active conversations after stop = %v, want 0", got)
		}
		stopped := p.GetLogRecords(t, "conversation stopped")
		if len(stopped) != 1 || stopped[0]["level"] != "INFO" || stopped[0]["gen_ai.conversation.id"] != string(conv.ID) {
			t.Fatalf("conversation stopped logs = %v", stopped)
		}
	})
}

// hasSpanAttributeText 是否有 span 的指定属性包含目标文本？
func hasSpanAttributeText(spans []sdktrace.ReadOnlySpan, key, text string) bool {
	// 1. 逐个读取属性并匹配文本。
	return slices.ContainsFunc(spans, func(span sdktrace.ReadOnlySpan) bool {
		return strings.Contains(telemetrytest.GetSpanAttribute(span, key), text)
	})
}

// filterSpans 返回指定属性等于目标文本的 span。
func filterSpans(spans []sdktrace.ReadOnlySpan, key, value string) []sdktrace.ReadOnlySpan {
	// 1. 按原顺序筛选匹配的 span。
	var found []sdktrace.ReadOnlySpan
	for _, span := range spans {
		if telemetrytest.GetSpanAttribute(span, key) == value {
			found = append(found, span)
		}
	}
	return found
}

// ── Runtime 测试夹具 ──

// runtimeStore 是一份测试用的共用存储：SQLite 记录库、文件日志和用它们建的 DAO。
type runtimeStore struct {
	// root 是数据目录：包含 conversations/ 和 projects/。
	root     string
	opt      *dao.DAOOpt
	query    dao.Query
	mutation dao.Mutation
}

// openRuntimeStore 创建测试独立的记录库、对话日志和 DAO。
func openRuntimeStore(t *testing.T) *runtimeStore {
	t.Helper()
	// 1. 创建数据目录和内存 SQLite 记录库，登记测试后的关闭操作。
	root := t.TempDir()
	database, err := storagesqlite.OpenDatabase(storagesqlite.NewMemoryDatabaseOpt(dao.RecordNamespaces()...))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	// 2. 创建文件日志存储，再构造 DAO 并返回夹具。
	logs, err := storagefile.NewLogStorage(storagefile.NewLogStorageOpt(filepath.Join(root, "conversations")))
	if err != nil {
		t.Fatal(err)
	}
	projectLogs, err := storagefile.NewLogStorage(storagefile.NewLogStorageOpt(filepath.Join(root, "projects")))
	if err != nil {
		t.Fatal(err)
	}
	opt := dao.NewDAOOpt(database.Record(), logs, projectLogs)
	query, mutation, err := dao.NewDAO(opt)
	if err != nil {
		t.Fatal(err)
	}
	return &runtimeStore{
		root:     root,
		opt:      opt,
		query:    query,
		mutation: mutation,
	}
}

// testModelRef 是测试 Runtime 模型目录中第一个模型的引用，也是 Agent 的默认模型；目录中另有可切换的 test/b。
var testModelRef = defs.ModelRef{
	ProviderID: "test",
	ModelID:    "test",
}

// newTestRuntimeOpt 创建 assistant 与两个受控模型的测试配置。
func newTestRuntimeOpt(store *runtimeStore, model *runtimeModel) *runtime.RuntimeOpt {
	// 1. 设置默认 test/test 和可切换的 test/b 模型。
	return runtime.NewRuntimeOpt(store.opt.Records, store.opt.Logs, store.opt.ProjectLogs, &runtime.Definitions{
		Agents: []*agent.AgentDefinition{{
			Name:         "assistant",
			Description:  "主 Agent",
			Instructions: "Test assistant",
			Model:        testModelRef,
		}},
		Models: []*defs.ModelDefinition{
			{
				Ref: testModelRef,
				Target: &llmkit.Target{
					Protocol: llmkit.ProtocolOpenAIChat,
					BaseURL:  model.server.URL,
					Model:    "test",
				},
			},
			{
				Ref: defs.ModelRef{
					ProviderID: "test",
					ModelID:    "b",
				},
				Target: &llmkit.Target{
					Protocol: llmkit.ProtocolOpenAIChat,
					BaseURL:  model.server.URL,
					Model:    "model-b",
				},
				ContextWindow:          64000,
				ReasoningEfforts:       []string{"low", "high"},
				DefaultReasoningEffort: "low",
			},
		},
	})
}

// runtimeModelRequest 是受控模型收到的一次请求：body 是解析后的请求体，测试往 reply 写回复。
type runtimeModelRequest struct {
	body  map[string]any
	reply chan runtimeModelResponse
}

// runtimeModelResponse 是受控模型的一次回复。
type runtimeModelResponse struct {
	// reasoning 非空时先作为推理增量写出。
	reasoning string
	// chunks 依次作为文本增量写出。
	chunks []string
	// release 非 nil 时写出第一段文本后等它关闭，让回复停在"生成到一半"。
	release <-chan struct{}
	// calls 是文本之后写出的工具调用。
	calls []llmkit.ToolCall
	// usage 非 nil 时在结束块之后写出 token 用量。
	usage *runtimeModelUsage
}

// runtimeModelUsage 是受控模型在流末尾上报的 token 用量。
type runtimeModelUsage struct {
	input  int
	output int
}

// runtimeModel 是测试逐次控制回复的流式模型服务：每个请求放进 requests，等测试回复。
type runtimeModel struct {
	server   *httptest.Server
	requests chan runtimeModelRequest
}

// newRuntimeModel 启动由测试逐次控制回复的流式模型服务。
func newRuntimeModel(t *testing.T) *runtimeModel {
	t.Helper()
	// 1. 创建请求队列和 HTTP 服务。
	model := &runtimeModel{requests: make(chan runtimeModelRequest, 128)}
	model.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 1. 解析并交出模型请求，等待测试回复或请求取消。
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		request := runtimeModelRequest{
			body:  body,
			reply: make(chan runtimeModelResponse, 1),
		}
		model.requests <- request
		var response runtimeModelResponse
		select {
		case response = <-request.reply:
		case <-r.Context().Done():
			return
		}
		// 2. 依次写出推理、文本、工具调用、结束块和可选用量。
		w.Header().Set("Content-Type", "text/event-stream")
		if response.reasoning != "" {
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"reasoning_content\":%q}}]}\n\n", response.reasoning)
		}
		for index, chunk := range response.chunks {
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", chunk)
			if index == 0 && response.release != nil {
				w.(http.Flusher).Flush()
				select {
				case <-response.release:
				case <-r.Context().Done():
					return
				}
			}
		}
		for index, call := range response.calls {
			fmt.Fprintf(w,
				"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":%d,\"id\":%q,\"type\":\"function\",\"function\":{\"name\":%q,\"arguments\":%q}}]}}]}\n\n",
				index, call.ID, call.Name, call.Arguments,
			)
		}
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		if response.usage != nil {
			fmt.Fprintf(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":%d,\"completion_tokens\":%d,\"total_tokens\":%d}}\n\n",
				response.usage.input, response.usage.output, response.usage.input+response.usage.output)
		}
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	// 2. 登记模型服务关闭操作并返回夹具。
	t.Cleanup(model.server.Close)
	return model
}

// receive 等待模型的下一次请求。
func (m *runtimeModel) receive(t *testing.T) runtimeModelRequest {
	t.Helper()
	// 1. 最多等待 5 秒，返回请求，超时则结束测试。
	select {
	case request := <-m.requests:
		return request
	case <-time.After(5 * time.Second):
		t.Fatal("model request did not arrive")
		return runtimeModelRequest{}
	}
}

// requireNoRequest 检查短暂等待内没有新的模型请求。
func (m *runtimeModel) requireNoRequest(t *testing.T) {
	t.Helper()
	// 1. 等待 100 毫秒，收到意外请求则结束测试。
	select {
	case request := <-m.requests:
		t.Fatalf("unexpected model request: %v", request.body)
	case <-time.After(100 * time.Millisecond):
	}
}

// runtimeHarness 是一个在后台运行的测试 Runtime，带上它的存储、受控模型和 Run 的结束结果。
type runtimeHarness struct {
	store  *runtimeStore
	model  *runtimeModel
	rt     runtime.Runtime
	cancel context.CancelFunc
	// done 收 Run 的返回值；runErr 是第一次 stop 读到的返回值。
	done   chan error
	runErr error
	// ended stop 是否已经等到 Run 返回？
	ended bool
}

// startTestRuntime 使用默认测试配置启动 Runtime。
func startTestRuntime(t *testing.T, store *runtimeStore, model *runtimeModel) *runtimeHarness {
	t.Helper()
	// 1. 创建默认配置并交给启动夹具。
	return startTestRuntimeWithOpt(t, store, model, newTestRuntimeOpt(store, model))
}

// startTestRuntimeWithOpt 按指定配置启动 Runtime 并登记测试收尾。
func startTestRuntimeWithOpt(t *testing.T, store *runtimeStore, model *runtimeModel, opt *runtime.RuntimeOpt) *runtimeHarness {
	t.Helper()
	// 1. 创建 Runtime，失败则结束测试。
	rt, err := runtime.NewRuntime(opt)
	if err != nil {
		t.Fatal(err)
	}
	// 2. 创建运行上下文和夹具，启动 Run，测试结束时取消并等待。
	ctx, cancel := context.WithCancel(t.Context())
	h := &runtimeHarness{
		store:  store,
		model:  model,
		rt:     rt,
		cancel: cancel,
		done:   make(chan error, 1),
	}
	go func() { h.done <- rt.Run(ctx) }()
	t.Cleanup(func() { h.stop(t) })
	return h
}

// stop 停止测试 Runtime 并等待结束。
func (h *runtimeHarness) stop(t *testing.T) error {
	t.Helper()
	// 1. 首次调用取消并等待最多 10 秒，记录结束状态和返回错误；重复调用返回首次结果。
	if !h.ended {
		h.cancel()
		select {
		case h.runErr = <-h.done:
		case <-time.After(10 * time.Second):
			t.Fatal("Runtime.Run did not return")
		}
		h.ended = true
	}
	return h.runErr
}

// create 创建 assistant 对话并检查成功。
func (h *runtimeHarness) create(t *testing.T) defs.Conversation {
	t.Helper()
	// 1. 请求创建对话，失败则结束测试，成功返回记录。
	record, err := h.rt.CreateConversation(t.Context(), &runtime.CreateConversationRequest{AgentName: "assistant"})
	if err != nil {
		t.Fatal(err)
	}
	return record
}

// submit 向指定对话提交用户文本并返回输入 ItemID。
func (h *runtimeHarness) submit(t *testing.T, conversationID defs.ConversationID, text string, inputID defs.InputID) defs.ItemID {
	t.Helper()
	// 1. 提交普通模式输入，检查无错误且 ItemID 非空。
	itemID, err := h.rt.SubmitInput(t.Context(), newSubmitInputRequest(conversationID, text, inputID))
	if err != nil || itemID == "" {
		t.Fatalf("SubmitInput() = %q, %v", itemID, err)
	}
	return itemID
}

// newSubmitInputRequest 创建普通模式的用户文本输入。
func newSubmitInputRequest(conversationID defs.ConversationID, text string, inputID defs.InputID) *runtime.SubmitInputRequest {
	// 1. 填入对话、InputID、用户地址和文本正文。
	return &runtime.SubmitInputRequest{
		ConversationID: conversationID,
		InputID:        inputID,
		Mode:           session.SessionInputModeNormal,
		From: &defs.Address{
			Kind: defs.IdentityUser,
			ID:   "user",
		},
		Content: []*defs.Content{{
			Kind: defs.ContentText,
			Text: &defs.TextContent{Text: text},
		}},
	}
}

// waitLog 等待 Session 日志达到指定条数。
func (h *runtimeHarness) waitLog(t *testing.T, conversationID defs.ConversationID, sessionID defs.SessionID, count int) []dao.LoggedItem {
	t.Helper()
	// 1. 在 5 秒内按正序读取最多 100 条日志，达到条数后返回。
	deadline := time.Now().Add(5 * time.Second)
	for {
		page, err := h.rt.ListItems(t.Context(), &runtime.ListItemsRequest{
			ConversationID: conversationID,
			SessionID:      sessionID,
			Order:          storage.DirectionAsc,
			Limit:          100,
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Items) >= count {
			return page.Items
		}
		if time.Now().After(deadline) {
			t.Fatalf("log has %d items, want %d", len(page.Items), count)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// waitTurnStatus 等待指定 Turn 到达目标状态。
func (h *runtimeHarness) waitTurnStatus(t *testing.T, sessionID defs.SessionID, turnID defs.TurnID, status defs.TurnStatus) {
	t.Helper()
	// 1. 在 5 秒内轮询 Turn 记录，未到目标状态则继续等待。
	deadline := time.Now().Add(5 * time.Second)
	for {
		record, found, err := h.store.query.GetTurn(t.Context(), sessionID, turnID)
		if err != nil {
			t.Fatal(err)
		}
		if found && record.Status == status {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("Turn %s = %+v, want status %q", turnID, record, status)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRuntimeReloadDisabledSkills(t *testing.T) {
	// 1. 打开三个对话，保留其中一个正在运行的 Turn。
	store, model := openRuntimeStore(t), newRuntimeModel(t)
	executors := newLocalExecutors(t)
	writeRuntimeTestSkill(t, filepath.Join(executors[0].GetDefinition().WorkspaceDirectory, ".agents", "skills"), "review")
	opt := newExecutorRuntimeOpt(store, model, executors...)
	removedAgent := opt.Definitions.Agents[0].Clone()
	removedAgent.Name = "removed"
	opt.Definitions.Agents = append(opt.Definitions.Agents, removedAgent)
	h := startTestRuntimeWithOpt(t, store, model, opt)
	idle, busy := h.create(t), h.create(t)
	failed, err := h.rt.CreateConversation(t.Context(), &runtime.CreateConversationRequest{AgentName: removedAgent.Name})
	if err != nil {
		t.Fatal(err)
	}
	statuses := h.subscribeConversation(t, busy.ID)
	h.submit(t, busy.ID, "hold", "")
	request := model.receive(t)
	collectUntil(t, statuses.Events, func(info runtime.SessionRuntimeInfo) bool { return info.State == session.SessionStateRunning })

	// 2. 禁用 Skill 并移除一个对话的 Agent，检查只暂缓忙碌对话。
	definitions := *opt.Definitions
	definitions.Agents = definitions.Agents[:1]
	definitions.DisabledSkillNames = []string{"review"}
	result := h.setDefinitionsRequest(t, &definitions)
	if !slices.Equal(result.PendingConversationIDs, []defs.ConversationID{busy.ID}) {
		t.Fatalf("pending conversations = %v, want [%s]", result.PendingConversationIDs, busy.ID)
	}
	created := h.create(t)
	assertDirectory := func(t *testing.T, id defs.ConversationID, savedDisabled, appliedDisabled bool) {
		t.Helper()
		catalog, err := h.rt.GetSkills(t.Context(), &runtime.GetSkillsRequest{ConversationID: id, Query: "review", IncludeDisabled: true})
		if err != nil {
			t.Fatal(err)
		}
		if len(catalog) != 1 || catalog[0].Name != "review" || catalog[0].Disabled != savedDisabled {
			t.Fatalf("conversation %s full catalog = %v, want review with saved disabled=%v", id, catalog, savedDisabled)
		}
		catalog, err = h.rt.GetSkills(t.Context(), &runtime.GetSkillsRequest{ConversationID: id, Query: "review"})
		if err != nil {
			t.Fatal(err)
		}
		body, err := h.rt.GetSkill(t.Context(), &runtime.GetSkillsRequest{ConversationID: id, IncludeDisabled: true}, "review", "")
		if appliedDisabled {
			if len(catalog) != 0 {
				t.Fatalf("conversation %s enabled catalog = %v, want no review", id, catalog)
			}
			if err == nil || err.Error() != `skill "review" is not available` {
				t.Fatalf("GetSkill with IncludeDisabled = %v, want unavailable", err)
			}
			return
		}
		if len(catalog) != 1 || catalog[0].Name != "review" || catalog[0].Disabled {
			t.Fatalf("conversation %s enabled catalog = %v, want enabled review", id, catalog)
		}
		if err != nil || !strings.Contains(body, "name: review") {
			t.Fatalf("GetSkill with IncludeDisabled = %q, %v, want review content", body, err)
		}
	}
	for _, tc := range []struct {
		name            string
		id              defs.ConversationID
		appliedDisabled bool
	}{
		{"new", created.ID, true}, {"idle", idle.ID, true}, {"busy", busy.ID, false}, {"failed", failed.ID, false},
	} {
		t.Run(tc.name, func(t *testing.T) { assertDirectory(t, tc.id, true, tc.appliedDisabled) })
	}

	// 3. 忙碌时撤销禁用并重新禁用；全量目录随保存更新，执行目录不变。
	for _, tc := range []struct {
		name               string
		disabledSkillNames []string
	}{
		{"undo_while_busy", nil},
		{"disable_again_while_busy", []string{"review"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			definitions.DisabledSkillNames = tc.disabledSkillNames
			result := h.setDefinitionsRequest(t, &definitions)
			if !slices.Equal(result.PendingConversationIDs, []defs.ConversationID{busy.ID}) {
				t.Fatalf("pending conversations = %v, want [%s]", result.PendingConversationIDs, busy.ID)
			}
			assertDirectory(t, busy.ID, len(tc.disabledSkillNames) != 0, false)
		})
	}

	// 4. 结束旧 Turn 后，等待忙碌对话自动应用最后保存的目录。
	request.reply <- runtimeModelResponse{chunks: []string{"完成"}}
	collectUntil(t, statuses.Events, isTurnCompletedInfo)
	waitEventsClosed(t, statuses.Events)
	assertDirectory(t, busy.ID, true, true)
}

// TestRuntimeGetSkills 检查对话和草稿 Agent 的 Skill 筛选。
func TestRuntimeGetSkills(t *testing.T) {
	// 1. 分别测试草稿、运行中和重启后对话的 Skill 目录。
	for _, tt := range []struct {
		name string
		// conversation 是否先建对话再按对话查？running 时对话有 Turn 在跑，reopen 时重启 Runtime 后再打开，unknown 时查不存在的 Agent。
		conversation, running, reopen, unknown bool
		// projectSkill 草稿请求的 local 目录下是否有项目 skill proj？有时 assistant 也点名它。
		projectSkill bool
		wantNames    []string
	}{
		{
			name:      "draft",
			wantNames: []string{"openvaala", "review"},
		},
		{
			name:         "persisted_conversation",
			conversation: true,
			wantNames:    []string{"openvaala", "review"},
		},
		{
			name:         "running_conversation",
			conversation: true,
			running:      true,
			wantNames:    []string{"openvaala", "review"},
		},
		{
			name:         "reopened_runtime",
			conversation: true,
			reopen:       true,
			wantNames:    []string{"openvaala", "review"},
		},
		{
			name:    "unknown_agent",
			unknown: true,
		},
		{
			name:         "draft_scans_project_directory",
			projectSkill: true,
			wantNames:    []string{"openvaala", "proj", "review"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store, model := openRuntimeStore(t), newRuntimeModel(t)
			opt := newExecutorRuntimeOpt(store, model, newLocalExecutors(t)...)
			opt.Definitions.Skills = []*skill.Skill{{
				Name:        "review",
				Description: "Review code",
				Path:        "/skills/review/SKILL.md",
				Executor:    "local",
			}, {Name: "tests"}}
			opt.Definitions.Agents[0].SkillNames = []string{"review"}
			request := &runtime.GetSkillsRequest{AgentName: "assistant"}
			if tt.projectSkill {
				project := t.TempDir()
				writeRuntimeTestSkill(t, filepath.Join(project, ".agents", "skills"), "proj")
				opt.Definitions.Agents[0].SkillNames = []string{"review", "proj"}
				request.ExecutorSettings = defs.ExecutorSettings{WorkspaceDirectories: map[string]string{defs.LocalExecutorID: project}}
			}
			h := startTestRuntimeWithOpt(t, store, model, opt)
			if tt.conversation {
				record := h.create(t)
				request.ConversationID = record.ID
				request.AgentName = "ignored"
				if tt.running {
					h.submit(t, record.ID, "hold", "")
					model.receive(t)
				}
				if tt.reopen {
					// 第一条输入才把新对话写进共用库，重启后才能打开。
					h.completeRound(t, record, "保存", 2)
					if err := h.stop(t); !errors.Is(err, context.Canceled) {
						t.Fatal(err)
					}
					h = startTestRuntimeWithOpt(t, store, model, opt)
					if _, err := h.rt.OpenConversation(t.Context(), &runtime.OpenConversationRequest{ConversationID: record.ID}); err != nil {
						t.Fatal(err)
					}
				}
			}
			if tt.unknown {
				request.AgentName = "unknown"
			}
			got, err := h.rt.GetSkills(t.Context(), request)
			if tt.unknown {
				if err == nil {
					t.Fatal("unknown agent accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, info := range got {
				names = append(names, info.Name)
			}
			if !slices.Equal(names, tt.wantNames) || got[len(got)-1].Executor != "local" || got[len(got)-1].Path != "/skills/review/SKILL.md" {
				t.Fatalf("skills = %+v, want %v with review from the shared skills", got, tt.wantNames)
			}
			model.requireNoRequest(t)
		})
	}
}

// writeRuntimeTestSkill 在指定目录写入一份测试 Skill。
func writeRuntimeTestSkill(t *testing.T, directory, name string) {
	t.Helper()
	// 1. 创建 Skill 目录，写入名称和说明的 SKILL.md。
	path := filepath.Join(directory, name, "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("---\nname: "+name+"\ndescription: "+name+" 技能\n---\n"), 0600); err != nil {
		t.Fatal(err)
	}
}

// TestRuntimeListAgents 检查初始和 reload 后的 Agent 列表：顺序、说明、默认模型，且不含系统指令。
func TestRuntimeListAgents(t *testing.T) {
	// 1. 列出初始定义和 reload 换掉 Agent 的测试场景。
	tests := []struct {
		name   string
		reload bool
		want   []runtime.AgentInfo
	}{
		{
			name: "initial_definitions",
			want: []runtime.AgentInfo{{Name: "assistant", Type: defs.AgentTypeNative, Description: "主 Agent", DefaultModel: defs.ModelRef{ProviderID: "test", ModelID: "test"}}},
		},
		{
			name:   "reload_replaces_agents_and_omits_unset_model",
			reload: true,
			want: []runtime.AgentInfo{
				{Name: "assistant", Type: defs.AgentTypeNative, Description: "主 Agent", DefaultModel: defs.ModelRef{ProviderID: "test", ModelID: "test"}},
				{Name: "reviewer", Type: defs.AgentTypeNative},
			},
		},
	}
	// 2. 查询后与预期逐项比较。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store, model := openRuntimeStore(t), newRuntimeModel(t)
			h := startTestRuntimeWithOpt(t, store, model, newTestRuntimeOpt(store, model))
			if tt.reload {
				definitions := newTestRuntimeOpt(store, model).Definitions
				definitions.Agents = append(definitions.Agents, &agent.AgentDefinition{Name: "reviewer", Instructions: "secret"})
				h.setDefinitionsRequest(t, definitions)
			}
			got, err := h.rt.ListAgents(t.Context())
			if err != nil || !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("ListAgents() = %+v, %v; want %+v", got, err, tt.want)
			}
		})
	}
}

// buildFakeACPOnce 编译本包共用的 ACP 测试程序。
var buildFakeACPOnce = sync.OnceValues(func() (string, error) {
	// 1. 将可执行文件保留到整个包运行结束。
	peer := filepath.Join(runtimeBuildDirectory, "fakeacp")
	if goruntime.GOOS == "windows" {
		peer += ".exe"
	}
	if output, err := exec.Command("go", "build", "-o", peer, "../../internal/e2e/fakeacp").CombinedOutput(); err != nil {
		return "", fmt.Errorf("build fakeacp: %w: %s", err, output)
	}
	return peer, nil
})

// externalRuntimeDefinitions 用真实 stdio 测试进程覆盖无原生模型时的创建和恢复。
func externalRuntimeDefinitions(t *testing.T) *runtime.Definitions {
	t.Helper()
	// 1. 复用 ACP 程序，各用例仍启动自己的子进程。
	peer, err := buildFakeACPOnce()
	if err != nil {
		t.Fatal(err)
	}
	return &runtime.Definitions{Executors: executor.NewConfigExecutorProvider([]executor.Executor{newLocalExecutor(t, defs.LocalExecutorID)}), Agents: []*agent.AgentDefinition{
		{Name: "default"}, {Name: "codex-acp", Type: defs.AgentTypeACP, ACP: &defs.ACPCommand{Command: peer}},
	}}
}

// TestExternalAgentListType 检查 Agent 列表公开执行类型，并按实际选择的 Agent 校验本机模型。
func TestExternalAgentListType(t *testing.T) {
	store := openRuntimeStore(t)
	definitions := externalRuntimeDefinitions(t)
	opt := runtime.NewRuntimeOpt(store.opt.Records, store.opt.Logs, store.opt.ProjectLogs, definitions)
	opt.DataDirectory = t.TempDir()
	h := startTestRuntimeWithOpt(t, store, nil, opt)
	agents, err := h.rt.ListAgents(t.Context())
	if want := []runtime.AgentInfo{{Name: "default", Type: defs.AgentTypeNative}, {Name: "codex-acp", Type: defs.AgentTypeACP, Icon: "codex"}}; err != nil || !slices.Equal(agents, want) {
		t.Fatalf("ListAgents() = %+v, %v; want %+v", agents, err, want)
	}
	for _, tt := range []struct {
		agentName string
		wantError error
	}{
		{agentName: "default", wantError: conversation.ErrNoModelConfigured},
		{agentName: "codex-acp"},
	} {
		t.Run(tt.agentName, func(t *testing.T) {
			record, err := h.rt.CreateConversation(t.Context(), &runtime.CreateConversationRequest{AgentName: tt.agentName})
			if !errors.Is(err, tt.wantError) {
				t.Fatalf("CreateConversation() error = %v, want %v", err, tt.wantError)
			}
			if tt.wantError != nil {
				return
			}
			page, err := h.rt.ListSessions(t.Context(), &dao.ListSessionsRequest{ConversationID: record.ID, Limit: 1})
			if err != nil || len(page.Items) != 1 || page.Items[0].ID != record.RootSessionID ||
				page.Items[0].AgentName != tt.agentName || page.Items[0].Model != (defs.ModelSelection{}) {
				t.Fatalf("ListSessions() = %+v, %v; want a root Session for %s without native model", page, err, tt.agentName)
			}
		})
	}
}

// TestExternalAgentColdOpenAndFork 检查重开和分叉零本机模型的对话时，使用来源根 Agent 的执行类型。
func TestExternalAgentColdOpenAndFork(t *testing.T) {
	for _, tt := range []struct {
		name      string
		wantError error
	}{
		{name: "default", wantError: conversation.ErrNoModelConfigured},
		{name: "codex-acp"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store := openRuntimeStore(t)
			definitions := externalRuntimeDefinitions(t)
			root := defs.Session{ID: defs.NewSessionID(), ConversationID: defs.NewConversationID(), AgentName: tt.name}
			if tt.name == "codex-acp" {
				root.External = &defs.ExternalSession{AgentType: defs.AgentTypeACP, ExecutorID: defs.LocalExecutorID, Cwd: t.TempDir(), SessionID: "fake-session"}
			}
			if err := store.mutation.SetSession(t.Context(), root); err != nil {
				t.Fatal(err)
			}
			if tt.wantError == nil {
				child := defs.Session{
					ID: defs.NewSessionID(), ConversationID: root.ConversationID, AgentName: "default",
					ParentSessionID: root.ID, ParentTurnID: defs.NewTurnID(), ParentCallID: "spawn",
				}
				if err := store.mutation.SetSession(t.Context(), child); err != nil {
					t.Fatal(err)
				}
			}
			if err := store.mutation.SetConversation(t.Context(), defs.Conversation{ID: root.ConversationID, RootSessionID: root.ID}); err != nil {
				t.Fatal(err)
			}
			opt := runtime.NewRuntimeOpt(store.opt.Records, store.opt.Logs, store.opt.ProjectLogs, definitions)
			opt.DataDirectory = t.TempDir()
			h := startTestRuntimeWithOpt(t, store, nil, opt)
			if _, err := h.rt.OpenConversation(t.Context(), &runtime.OpenConversationRequest{ConversationID: root.ConversationID}); !errors.Is(err, tt.wantError) {
				t.Fatalf("OpenConversation() error = %v, want %v", err, tt.wantError)
			}
			forked, err := h.rt.ForkConversation(t.Context(), &runtime.ForkConversationRequest{ConversationID: root.ConversationID})
			if !errors.Is(err, tt.wantError) {
				t.Fatalf("ForkConversation() error = %v, want %v", err, tt.wantError)
			}
			if tt.wantError == nil {
				page, err := h.rt.ListSessions(t.Context(), &dao.ListSessionsRequest{ConversationID: forked.ID, Limit: 1})
				if err != nil || len(page.Items) != 1 || page.Items[0].AgentName != tt.name {
					t.Fatalf("ListSessions() = %+v, %v; want a forked Session for %s", page, err, tt.name)
				}
			}
		})
	}
}

// TestRuntimeListExecutors 检查初始和 reload 后的 Executor 目录。
func TestRuntimeListExecutors(t *testing.T) {
	// 1. 列出初始定义和 reload 换掉 Executor 的测试场景。
	tests := []struct {
		name   string
		reload bool
	}{
		{name: "initial_definitions"},
		{
			name:   "reload_replaces_executors",
			reload: true,
		},
	}
	// 2. 查询初始和替换后的目录，检查顺序、说明和默认工作目录，不连接远端 Executor。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store, model := openRuntimeStore(t), newRuntimeModel(t)
			local := newLocalExecutor(t, defs.LocalExecutorID)
			builtin := newVirtualExecutor("openvaala", "内置", "/workspace")
			remote := executor.NewSSHExecutor(executor.NewSSHExecutorOpt(&defs.ExecutorDefinition{
				ID:                 "remote",
				Kind:               defs.ExecutorKindSSH,
				Description:        "离线",
				WorkspaceDirectory: "/project",
			}, "test@127.0.0.1:1", ""))
			h := startTestRuntimeWithOpt(t, store, model, newExecutorRuntimeOpt(store, model, local, builtin, remote))
			localStyle := defs.PathStylePOSIX
			if os.PathSeparator == '\\' {
				localStyle = defs.PathStyleWindows
			}
			want := []conversation.ExecutorDetails{
				{
					ID:                 defs.LocalExecutorID,
					Kind:               defs.ExecutorKindLocal,
					Description:        local.GetDefinition().Description,
					WorkspaceDirectory: local.GetDefinition().WorkspaceDirectory,
					PathStyle:          localStyle,
					Capabilities:       []defs.ExecutorCapability{defs.ExecutorCapabilityFile, defs.ExecutorCapabilityCommand, defs.ExecutorCapabilityTerminal, defs.ExecutorCapabilityBrowser, defs.ExecutorCapabilityDesktop},
				},
				{
					ID:                 "openvaala",
					Kind:               defs.ExecutorKindVirtual,
					Description:        "内置",
					WorkspaceDirectory: "/workspace",
					PathStyle:          defs.PathStylePOSIX,
					Capabilities:       []defs.ExecutorCapability{defs.ExecutorCapabilityFile, defs.ExecutorCapabilityCommand},
				},
				{
					ID:                 "remote",
					Kind:               defs.ExecutorKindSSH,
					Description:        "离线",
					WorkspaceDirectory: "/project",
					PathStyle:          defs.PathStylePOSIX,
					Capabilities:       []defs.ExecutorCapability{defs.ExecutorCapabilityFile, defs.ExecutorCapabilityCommand, defs.ExecutorCapabilityTerminal, defs.ExecutorCapabilityBrowser, defs.ExecutorCapabilityDesktop},
				},
			}
			if tt.reload {
				extra := newVirtualExecutor("extra", "新加的", "/scratch")
				definitions := newTestRuntimeOpt(store, model).Definitions
				definitions.Executors = executor.NewConfigExecutorProvider([]executor.Executor{local, builtin, extra})
				h.setDefinitionsRequest(t, definitions)
				want[2] = conversation.ExecutorDetails{
					ID:                 "extra",
					Kind:               defs.ExecutorKindVirtual,
					Description:        "新加的",
					WorkspaceDirectory: "/scratch",
					PathStyle:          defs.PathStylePOSIX,
					Capabilities:       []defs.ExecutorCapability{defs.ExecutorCapabilityFile, defs.ExecutorCapabilityCommand},
				}
			}
			got, err := h.rt.ListExecutors(t.Context())
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("ListExecutors() = %+v, %v; want %+v", got, err, want)
			}
		})
	}
}

// TestRuntimeListExecutorsDesktop 检查 Executor 列表只告诉能否打开桌面，不带 VNC 密码。
func TestRuntimeListExecutorsDesktop(t *testing.T) {
	// 1. 列出配了和没配 desktop 的场景。
	tests := []struct {
		name    string
		desktop *defs.DesktopConfig
		want    bool
	}{
		{name: "configured", desktop: &defs.DesktopConfig{VNCAddress: "127.0.0.1:5900", VNCPassword: "vnc-secret"}, want: true},
		{name: "not_configured", want: true},
	}
	// 2. 查询列表，检查桌面能力和编码后的 JSON。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store, model := openRuntimeStore(t), newRuntimeModel(t)
			local := newLocalExecutor(t, defs.LocalExecutorID)
			local.GetDefinition().Desktop = tt.desktop
			h := startTestRuntimeWithOpt(t, store, model, newExecutorRuntimeOpt(store, model, local))
			got, err := h.rt.ListExecutors(t.Context())
			if err != nil || len(got) != 1 || slices.Contains(got[0].Capabilities, defs.ExecutorCapabilityDesktop) != tt.want {
				t.Fatalf("ListExecutors() = %+v, %v; want desktop available %v", got, err, tt.want)
			}
			encoded, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(encoded), "vnc") {
				t.Fatalf("executor list JSON = %s, want no VNC settings", encoded)
			}
		})
	}
}

// TestRuntimeExecutorProvider 检查 Runtime 经 ExecutorProvider 取 Executor：按对话取列表、nil 时没有 Executor、出错时请求失败、终端带上所属对话、memory 不能开终端和选目录。
func TestRuntimeExecutorProvider(t *testing.T) {
	// 1. 列出各场景。
	tests := []struct {
		name string
		run  func(t *testing.T, store *runtimeStore, model *runtimeModel)
	}{
		{
			name: "conversations_get_their_own_executors",
			run: func(t *testing.T, store *runtimeStore, model *runtimeModel) {
				opt := newTestRuntimeOpt(store, model)
				opt.Definitions.Executors = &recordingExecutorProvider{newExecutors: func(conversationID defs.ConversationID) []executor.Executor {
					return []executor.Executor{newVirtualExecutor("own", string(conversationID), "/workspace")}
				}}
				h := startTestRuntimeWithOpt(t, store, model, opt)
				for _, conv := range []defs.Conversation{h.create(t), h.create(t)} {
					details, err := h.rt.GetSessionDetails(t.Context(), &runtime.GetSessionDetailsRequest{ConversationID: conv.ID, SessionID: conv.RootSessionID})
					if err != nil || len(details.Executors) != 1 || details.Executors[0].Description != string(conv.ID) {
						t.Fatalf("session executors = %+v, %v; want the executor built for %s", details.Executors, err, conv.ID)
					}
				}
			},
		},
		{
			name: "nil_provider_has_no_executors",
			run: func(t *testing.T, store *runtimeStore, model *runtimeModel) {
				h := startTestRuntime(t, store, model)
				h.completeRound(t, h.create(t), "你好", 2)
				if executors, err := h.rt.ListExecutors(t.Context()); err != nil || len(executors) != 0 {
					t.Fatalf("ListExecutors() = %+v, %v; want none", executors, err)
				}
				if _, err := h.rt.OpenTerminal(t.Context(), &runtime.OpenTerminalRequest{}); !errors.Is(err, conversation.ErrInvalidExecutorSettings) {
					t.Fatalf("OpenTerminal() error = %v, want %v", err, conversation.ErrInvalidExecutorSettings)
				}
			},
		},
		{
			name: "provider_error_fails_create_and_open",
			run: func(t *testing.T, store *runtimeStore, model *runtimeModel) {
				saved := startTestRuntimeWithOpt(t, store, model, newExecutorRuntimeOpt(store, model, newLocalExecutors(t)...))
				conv := saved.create(t)
				saved.completeRound(t, conv, "保存", 2)
				saved.stop(t)
				wantErr := errors.New("executors unavailable")
				provider := &recordingExecutorProvider{getErr: wantErr}
				opt := newTestRuntimeOpt(store, model)
				opt.Definitions.Executors = provider
				h := startTestRuntimeWithOpt(t, store, model, opt)
				if _, err := h.rt.OpenConversation(t.Context(), &runtime.OpenConversationRequest{ConversationID: conv.ID}); !errors.Is(err, wantErr) {
					t.Fatalf("OpenConversation() error = %v, want %v", err, wantErr)
				}
				if _, err := h.rt.CreateConversation(t.Context(), &runtime.CreateConversationRequest{AgentName: "assistant"}); !errors.Is(err, wantErr) {
					t.Fatalf("CreateConversation() error = %v, want %v", err, wantErr)
				}
				conversationIDs := provider.conversationIDs.Keys()
				if len(conversationIDs) != 2 || !slices.Contains(conversationIDs, conv.ID) {
					t.Fatalf("provider conversation IDs = %v, want %s and the new conversation", conversationIDs, conv.ID)
				}
				for _, conversationID := range conversationIDs {
					isOpen, err := h.rt.IsConversationOpen(t.Context(), &runtime.GetConversationRequest{ConversationID: conversationID})
					if err != nil || isOpen {
						t.Fatalf("IsConversationOpen(%s) = %v, %v; want false", conversationID, isOpen, err)
					}
				}
			},
		},
		{
			name: "reload_error_keeps_old_config",
			run: func(t *testing.T, store *runtimeStore, model *runtimeModel) {
				opt := newExecutorRuntimeOpt(store, model, newLocalExecutors(t)...)
				h := startTestRuntimeWithOpt(t, store, model, opt)
				conv := h.create(t)
				reloaded := *opt.Definitions
				reloaded.Executors = &recordingExecutorProvider{getErr: errors.New("executors unavailable")}
				if _, err := h.rt.SetDefinitions(t.Context(), &reloaded); err != nil {
					t.Fatalf("SetDefinitions() = %v, want success", err)
				}
				details, err := h.rt.GetSessionDetails(t.Context(), &runtime.GetSessionDetailsRequest{ConversationID: conv.ID, SessionID: conv.RootSessionID})
				if err != nil || len(details.Executors) != 1 || details.Executors[0].ID != defs.LocalExecutorID {
					t.Fatalf("session executors = %+v, %v; want the previous local kept", details.Executors, err)
				}
				h.completeRound(t, conv, "还能用", 2)
			},
		},
		{
			name: "terminal_passes_conversation_id",
			run: func(t *testing.T, store *runtimeStore, model *runtimeModel) {
				t.Setenv("SHELL", "/bin/bash")
				local := newLocalExecutor(t, defs.LocalExecutorID)
				provider := &recordingExecutorProvider{newExecutors: func(defs.ConversationID) []executor.Executor { return []executor.Executor{local} }}
				opt := newTestRuntimeOpt(store, model)
				opt.Definitions.Executors = provider
				h := startTestRuntimeWithOpt(t, store, model, opt)
				conversationID := h.create(t).ID
				provider.conversationIDs.Delete(conversationID)
				if _, err := h.rt.OpenTerminal(t.Context(), &runtime.OpenTerminalRequest{ConversationID: conversationID, Rows: 24, Cols: 80}); err != nil {
					t.Fatal(err)
				}
				if got := provider.conversationIDs.Keys(); !slices.Equal(got, []defs.ConversationID{conversationID}) {
					t.Fatalf("provider conversation IDs = %v, want %s", got, conversationID)
				}
			},
		},
		{
			name: "memory_rejected_for_terminal_and_directory",
			run: func(t *testing.T, store *runtimeStore, model *runtimeModel) {
				memory := executor.NewMemoryExecutor(executor.NewMemoryExecutorOpt(&defs.ExecutorDefinition{ID: defs.MemoryExecutorID, Kind: defs.ExecutorKindMemory}, t.TempDir()))
				h := startTestRuntimeWithOpt(t, store, model, newExecutorRuntimeOpt(store, model, newLocalExecutor(t, defs.LocalExecutorID), memory))
				for name, call := range map[string]func() error{
					"open_terminal": func() error {
						_, err := h.rt.OpenTerminal(t.Context(), &runtime.OpenTerminalRequest{ExecutorID: defs.MemoryExecutorID})
						return err
					},
					"open_terminal_in_directory": func() error {
						_, err := h.rt.OpenTerminal(t.Context(), &runtime.OpenTerminalRequest{ExecutorID: defs.MemoryExecutorID, Directory: "/"})
						return err
					},
					"resolve_directory": func() error {
						_, err := h.rt.ResolveWorkspaceDirectory(t.Context(), &runtime.ResolveWorkspaceDirectoryRequest{ExecutorID: defs.MemoryExecutorID, Directory: "/"})
						return err
					},
					"list_directories": func() error {
						_, err := h.rt.GetWorkspaceDirectories(t.Context(), &runtime.GetWorkspaceDirectoriesRequest{ExecutorID: defs.MemoryExecutorID, Directory: "/"})
						return err
					},
				} {
					const want = "invalid executor settings: memory executor has no workspace directory"
					if err := call(); !errors.Is(err, conversation.ErrInvalidExecutorSettings) || err.Error() != want {
						t.Fatalf("%s error = %v, want %q", name, err, want)
					}
				}
			},
		},
	}
	// 2. 每个场景用独立的存储和模型。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.run(t, openRuntimeStore(t), newRuntimeModel(t))
		})
	}
}

// TestRuntimeOpenLegacyConversation 检查缺少 Executor 设置的记录在打开时补齐但不回写。
func TestRuntimeOpenLegacyConversation(t *testing.T) {
	// 1. 列出缺少 Executor 设置的记录在打开时补齐但不回写的测试场景。
	tests := []struct {
		name     string
		settings defs.ExecutorSettings
	}{
		{name: "zero_settings"},
		{
			name:     "settings_without_local_directory",
			settings: defs.ExecutorSettings{ExecutorIDs: []string{defs.LocalExecutorID}},
		},
	}
	// 2. 写入缺少 Executor 设置的记录后冷打开，检查补齐 local 目录但不回写存储。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store, model := openRuntimeStore(t), newRuntimeModel(t)
			local := newLocalExecutor(t, defs.LocalExecutorID)
			opt := newExecutorRuntimeOpt(store, model, local)
			h := startTestRuntimeWithOpt(t, store, model, opt)
			legacy := h.create(t)
			// 第一条输入才把新对话写进共用库，重启后才能打开。
			h.completeRound(t, legacy, "保存", 2)
			h.stop(t)
			record, _, err := store.query.GetConversation(t.Context(), legacy.ID)
			if err != nil {
				t.Fatal(err)
			}
			record.ExecutorSettings = tt.settings
			if err := store.mutation.SetConversation(t.Context(), record); err != nil {
				t.Fatal(err)
			}
			restarted := startTestRuntimeWithOpt(t, store, model, opt)
			if _, err := restarted.rt.OpenConversation(t.Context(), &runtime.OpenConversationRequest{ConversationID: legacy.ID}); err != nil {
				t.Fatal(err)
			}
			details, err := restarted.rt.GetSessionDetails(t.Context(), &runtime.GetSessionDetailsRequest{
				ConversationID: legacy.ID,
				SessionID:      legacy.RootSessionID,
			})
			if localDirectory := local.GetDefinition().WorkspaceDirectory; err != nil || len(details.Executors) != 1 || details.Executors[0].WorkspaceDirectory != localDirectory {
				t.Fatalf("session executors = %+v, %v; want local at %s", details.Executors, err, localDirectory)
			}
			saved, err := restarted.rt.GetConversation(t.Context(), &runtime.GetConversationRequest{ConversationID: legacy.ID})
			if err != nil || !reflect.DeepEqual(saved.ExecutorSettings, tt.settings) {
				t.Fatalf("saved settings = %+v, %v; want %+v unchanged", saved.ExecutorSettings, err, tt.settings)
			}
		})
	}
}

// TestRuntimeIsConversationOpen 检查新建和不存在对话的打开状态。
func TestRuntimeIsConversationOpen(t *testing.T) {
	// 1. 列出新建和不存在对话的打开状态的测试场景。
	tests := []struct {
		name string
		// conversationID 返回要查询的对话：刚新建的，或者根本不存在的。
		conversationID func(t *testing.T, h *runtimeHarness) defs.ConversationID
		want           bool
	}{
		{
			name:           "created",
			conversationID: func(t *testing.T, h *runtimeHarness) defs.ConversationID { return h.create(t).ID },
			want:           true,
		},
		{
			name:           "missing",
			conversationID: func(*testing.T, *runtimeHarness) defs.ConversationID { return defs.NewConversationID() },
		},
	}
	// 2. 分别查询已创建和不存在对话，检查打开标志和错误结果。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := startTestRuntime(t, openRuntimeStore(t), newRuntimeModel(t))
			got, err := h.rt.IsConversationOpen(t.Context(), &runtime.GetConversationRequest{ConversationID: tt.conversationID(t, h)})
			if err != nil || got != tt.want {
				t.Fatalf("IsConversationOpen() = %v, %v; want %v", got, err, tt.want)
			}
		})
	}
}

// TestRuntimeSetConversationExecutorSettings 检查改 Executor 设置后对话原地换环境、失败保留原设置、后台命令停止。
func TestRuntimeSetConversationExecutorSettings(t *testing.T) {
	// 1. 准备设置夹具和断言，列出换环境、忙碌、失败保留和后台命令停止的测试场景。
	type settingsFixture struct {
		conversation defs.Conversation
		// previous 是新建对话时的设置。
		previous defs.ExecutorSettings
		// request 是改成 second 为默认、local 目录不变的请求。
		request *runtime.SetConversationExecutorSettingsRequest
		// opt 是启动 Runtime 用的配置。
		opt *runtime.RuntimeOpt
	}
	// requireSavedSettings 要求已保存的记录带 want。
	requireSavedSettings := func(t *testing.T, h *runtimeHarness, conversationID defs.ConversationID, want defs.ExecutorSettings) {
		t.Helper()
		saved, err := h.rt.GetConversation(t.Context(), &runtime.GetConversationRequest{ConversationID: conversationID})
		if err != nil || !reflect.DeepEqual(saved.ExecutorSettings, want) {
			t.Fatalf("saved executor settings = %+v, %v; want %+v", saved.ExecutorSettings, err, want)
		}
	}
	// requireDefaultExecutor 要求运行中对话的根 Session 以 want 为默认 Executor。
	requireDefaultExecutor := func(t *testing.T, h *runtimeHarness, conv defs.Conversation, want string) {
		t.Helper()
		details, err := h.rt.GetSessionDetails(t.Context(), &runtime.GetSessionDetailsRequest{
			ConversationID: conv.ID,
			SessionID:      conv.RootSessionID,
		})
		if err != nil || len(details.Executors) == 0 || details.Executors[0].ID != want {
			t.Fatalf("session executors = %+v, %v; want %q first", details.Executors, err, want)
		}
	}
	tests := []struct {
		name string
		run  func(t *testing.T, h *runtimeHarness, fixture settingsFixture)
	}{
		{
			name: "idle_reconfigures_in_place",
			run: func(t *testing.T, h *runtimeHarness, fixture settingsFixture) {
				conv := fixture.conversation
				statuses := h.subscribeConversation(t, conv.ID)
				record, err := h.setExecutorSettings(t, fixture.request)
				if err != nil || !reflect.DeepEqual(record.ExecutorSettings, fixture.request.ExecutorSettings) {
					t.Fatalf("SetConversationExecutorSettings() = %+v, %v; want settings %+v", record.ExecutorSettings, err, fixture.request.ExecutorSettings)
				}
				waitEventsClosed(t, statuses.Events)
				if reason := statuses.GetCloseReason(); !errors.Is(reason, runtime.ErrConversationReconfigured) {
					t.Fatalf("old subscription close reason = %v, want %v", reason, runtime.ErrConversationReconfigured)
				}
				requireSavedSettings(t, h, conv.ID, fixture.request.ExecutorSettings)
				requireDefaultExecutor(t, h, conv, "second")
				watcher := h.subscribeSession(t, conv.ID, conv.RootSessionID)
				h.submit(t, conv.ID, "换了位置之后", "")
				h.model.receive(t).reply <- runtimeModelResponse{chunks: []string{"好"}}
				events := collectUntil(t, watcher.Events, isTurnFinished)
				if finished := getSessionEvent(events[len(events)-1]).(*session.SessionTurnFinished); finished.Status != defs.TurnStatusCompleted {
					t.Fatalf("Turn after reconfiguring = %+v, want completed", finished)
				}
			},
		},
		{
			name: "busy_changes_nothing",
			run: func(t *testing.T, h *runtimeHarness, fixture settingsFixture) {
				conv := fixture.conversation
				statuses := h.subscribeConversation(t, conv.ID)
				h.submit(t, conv.ID, "长任务", "")
				request := h.model.receive(t)
				collectUntil(t, statuses.Events, func(info runtime.SessionRuntimeInfo) bool { return info.State == session.SessionStateRunning })
				if _, err := h.setExecutorSettings(t, fixture.request); !errors.Is(err, session.ErrSessionBusy) {
					t.Fatalf("SetConversationExecutorSettings() error = %v, want %v", err, session.ErrSessionBusy)
				}
				requireSavedSettings(t, h, conv.ID, fixture.previous)
				// 旧订阅仍在：这一轮的结束照常推送过来。
				request.reply <- runtimeModelResponse{chunks: []string{"完成"}}
				collectUntil(t, statuses.Events, isTurnCompletedInfo)
				requireDefaultExecutor(t, h, conv, defs.LocalExecutorID)
			},
		},
		{
			// 只有后台命令在跑时照常换环境：旧的 Session 停下时停掉它的命令，新的根 Session 从空的命令集合开始，旧编号失效。
			name: "settings_change_stops_commands",
			run: func(t *testing.T, h *runtimeHarness, fixture settingsFixture) {
				conv := fixture.conversation
				watcher := h.subscribeSession(t, conv.ID, conv.RootSessionID)
				started := h.runCommandToolRound(t, conv, watcher, "call-bash", "bash", runtimeSleepToolArgs(30, 3, true))
				pid, err := strconv.Atoi(strings.TrimSpace(started.Output))
				if started.ToolError != nil || started.Status != "running" || err != nil {
					t.Fatalf("bash result = %+v, want a running command that printed its process ID", started)
				}
				if _, err := h.setExecutorSettings(t, fixture.request); err != nil {
					t.Fatalf("SetConversationExecutorSettings() error = %v", err)
				}
				// 换环境时已停下 Session 并等到它的命令结束。
				if testprocess.IsAlive(pid) {
					t.Fatalf("command process %d is still running after reconfiguring", pid)
				}
				// 新环境的默认 Executor 换成了 second，命令是在 local 上启动的，按 local 查。
				watcher = h.subscribeSession(t, conv.ID, conv.RootSessionID)
				listed := h.runCommandToolRound(t, conv, watcher, "call-list", "list_commands", `{"executor":"local"}`)
				if listed.ToolError != nil || len(listed.Commands) != 0 {
					t.Fatalf("list_commands result = %+v, want no commands", listed)
				}
				read := h.runCommandToolRound(t, conv, watcher, "call-read", "read_command_output", `{"command_id":"`+started.CommandID+`","executor":"local","wait_seconds":0}`)
				if read.ToolError == nil || read.ToolError.Code != "command_not_found" {
					t.Fatalf("read_command_output result = %+v, want command_not_found", read)
				}
			},
		},
		{
			name: "settings_change_closed_conversation_opens_with_new_settings",
			run: func(t *testing.T, h *runtimeHarness, fixture settingsFixture) {
				// 第一条输入才把新对话写进共用库，重启后才能打开。
				h.completeRound(t, fixture.conversation, "保存", 2)
				h.stop(t)
				restarted := startTestRuntimeWithOpt(t, h.store, h.model, fixture.opt)
				record, err := restarted.setExecutorSettings(t, fixture.request)
				if err != nil || !reflect.DeepEqual(record.ExecutorSettings, fixture.request.ExecutorSettings) {
					t.Fatalf("SetConversationExecutorSettings() = %+v, %v; want settings %+v", record.ExecutorSettings, err, fixture.request.ExecutorSettings)
				}
				isOpen, err := restarted.rt.IsConversationOpen(t.Context(), &runtime.GetConversationRequest{ConversationID: fixture.conversation.ID})
				if err != nil || !isOpen {
					t.Fatalf("IsConversationOpen() = %v, %v; want true", isOpen, err)
				}
				requireSavedSettings(t, restarted, fixture.conversation.ID, fixture.request.ExecutorSettings)
				requireDefaultExecutor(t, restarted, fixture.conversation, "second")
			},
		},
		{
			// 新的默认 Executor 根目录不存在：装配失败，什么都不改。
			name: "invalid_settings_keep_previous",
			run: func(t *testing.T, h *runtimeHarness, fixture settingsFixture) {
				conv := fixture.conversation
				statuses := h.subscribeConversation(t, conv.ID)
				fixture.request.ExecutorSettings.WorkspaceDirectories["second"] = filepath.Join(t.TempDir(), "missing")
				_, err := h.setExecutorSettings(t, fixture.request)
				if want := `executor "second": `; err == nil || !strings.HasPrefix(err.Error(), want) {
					t.Fatalf("SetConversationExecutorSettings() error = %v, want one starting with %q", err, want)
				}
				requireSavedSettings(t, h, conv.ID, fixture.previous)
				requireDefaultExecutor(t, h, conv, defs.LocalExecutorID)
				// 对话按原来的环境继续运行，旧订阅也没关：提交的输入照常完成。
				h.submit(t, conv.ID, "还在原来的位置", "")
				h.model.receive(t).reply <- runtimeModelResponse{chunks: []string{"好"}}
				collectUntil(t, statuses.Events, isTurnCompletedInfo)
			},
		},
		{
			// 客户端登记的 MCP 不随环境换掉：改设置之后 GetMCPServers 仍列出它。
			name: "client_mcp_kept",
			run: func(t *testing.T, h *runtimeHarness, fixture settingsFixture) {
				conv := fixture.conversation
				server := conversation.ClientMCPServer{
					ID:        clientFakeServerID,
					Transport: &commandTransport{command: buildFakeMCPServer(t)},
				}
				request := &runtime.SetClientExecutorRequest{
					ConversationID: conv.ID,
					ConnectionID:   "ws-c1",
					ExecutorID:     "c1",
					Servers:        []conversation.ClientMCPServer{server},
				}
				if err := h.rt.SetClientExecutor(t.Context(), request); err != nil {
					t.Fatalf("SetClientExecutor() error = %v", err)
				}
				if _, err := h.setExecutorSettings(t, fixture.request); err != nil {
					t.Fatalf("SetConversationExecutorSettings() error = %v", err)
				}
				servers, err := h.rt.GetMCPServers(t.Context(), &runtime.GetConversationRequest{ConversationID: conv.ID})
				if err != nil || !slices.ContainsFunc(servers, func(info conversation.MCPServerInfo) bool {
					return info.ExecutorID == "c1" && info.ServerID == clientFakeServerID
				}) {
					t.Fatalf("GetMCPServers() = %+v, %v; want the client server %s", servers, err, clientFakeServerID)
				}
			},
		},
	}
	// 2. 建好 local 和 second 两个 Executor 和对话，按场景改设置，检查默认 Executor、订阅关闭、失败时原设置保留及后台命令停止。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store, model := openRuntimeStore(t), newRuntimeModel(t)
			local, second := newLocalExecutor(t, defs.LocalExecutorID), newLocalExecutor(t, "second")
			opt := newExecutorRuntimeOpt(store, model, local, second)
			// Agent 名为 default，点名共用 skill deploy。
			opt.Definitions.Agents[0].Name = "default"
			opt.Definitions.Agents[0].SkillNames = []string{"deploy"}
			opt.Definitions.Skills = []*skill.Skill{{
				Name:        "deploy",
				Description: "部署",
				Path:        "/skills/deploy/SKILL.md",
				Executor:    defs.LocalExecutorID,
			}}
			h := startTestRuntimeWithOpt(t, store, model, opt)
			previous := defs.ExecutorSettings{WorkspaceDirectories: map[string]string{defs.LocalExecutorID: local.GetDefinition().WorkspaceDirectory}}
			conv, err := h.rt.CreateConversation(t.Context(), &runtime.CreateConversationRequest{
				AgentName:        "default",
				ExecutorSettings: previous,
			})
			if err != nil {
				t.Fatal(err)
			}
			tt.run(t, h, settingsFixture{
				conversation: conv,
				previous:     previous,
				opt:          opt,
				request: &runtime.SetConversationExecutorSettingsRequest{
					ConversationID: conv.ID,
					ExecutorSettings: defs.ExecutorSettings{
						DefaultExecutorID:    "second",
						WorkspaceDirectories: map[string]string{defs.LocalExecutorID: local.GetDefinition().WorkspaceDirectory, "second": second.GetDefinition().WorkspaceDirectory},
					},
				},
			})
		})
	}
}

// setExecutorSettings 提交 Executor 设置变更并等待结果。
func (h *runtimeHarness) setExecutorSettings(t *testing.T, request *runtime.SetConversationExecutorSettingsRequest) (defs.Conversation, error) {
	t.Helper()
	// 1. 启动设置变更任务，将记录和错误写入结果通道。
	type setResult struct {
		record defs.Conversation
		err    error
	}
	done := make(chan setResult, 1)
	go func() {
		record, err := h.rt.SetConversationExecutorSettings(t.Context(), request)
		done <- setResult{
			record: record,
			err:    err,
		}
	}()
	// 2. 等待最多 5 秒，超时则结束测试。
	select {
	case result := <-done:
		return result.record, result.err
	case <-time.After(5 * time.Second):
		t.Fatal("SetConversationExecutorSettings did not return within 5 seconds")
		return defs.Conversation{}, nil
	}
}

// TestRuntimeRunningConversations 检查全局运行集合、主子 Turn 和订阅关闭。
func TestRuntimeRunningConversations(t *testing.T) {
	// 1. 通过真实 Runtime 入口运行各场景。
	for _, scenario := range []string{"root", "multiple", "child", "background_command", "cancel", "runtime_stop", "conversation_exit", "subscribe_while_finishing"} {
		t.Run(scenario, func(t *testing.T) {
			store, model := openRuntimeStore(t), newRuntimeModel(t)
			if scenario == "conversation_exit" {
				store.opt.Logs = &unsettledTurnLogs{LogStorage: store.opt.Logs}
			}
			h := startTestRuntimeWithOpt(t, store, model, newExecutorRuntimeOpt(store, model, newLocalExecutor(t, defs.LocalExecutorID)))
			conv := h.create(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			subscription, err := h.rt.SubscribeRunningConversations(ctx)
			if err != nil || subscription.Initial.ConversationIDs == nil || len(subscription.Initial.ConversationIDs) != 0 {
				t.Fatalf("initial = %+v, %v", subscription, err)
			}
			if scenario == "cancel" || scenario == "runtime_stop" {
				want := context.Canceled
				if scenario == "cancel" {
					cancel()
				} else {
					h.stop(t)
					want = runtime.ErrRuntimeStopped
				}
				waitEventsClosed(t, subscription.Events)
				if !errors.Is(subscription.GetCloseReason(), want) {
					t.Fatalf("close reason = %v, want %v", subscription.GetCloseReason(), want)
				}
				return
			}
			// 2. 后台命令仍让 IsIdle 返回 false，但完整运行集合不包含它。
			if scenario == "background_command" {
				watcher := h.subscribeSession(t, conv.ID, conv.RootSessionID)
				result := h.runCommandToolRound(t, conv, watcher, "background", "bash", runtimeSleepToolArgs(60, 0, false))
				if result.Status != "running" {
					t.Fatalf("background command = %+v", result)
				}
				waitRunningConversations(t, subscription.Events, nil)
				late, err := h.rt.SubscribeRunningConversations(ctx)
				if err != nil || len(late.Initial.ConversationIDs) != 0 {
					t.Fatalf("background initial = %+v, %v", late, err)
				}
				if idle, err := h.rt.IsIdle(t.Context()); err != nil || idle {
					t.Fatalf("IsIdle = %v, %v; want background command busy", idle, err)
				}
				return
			}
			// 3. 主 Turn 开始后集合包含对话，主结束而子 Turn 运行时仍包含。
			watcher := h.subscribeSession(t, conv.ID, conv.RootSessionID)
			h.submit(t, conv.ID, "运行", "")
			request := model.receive(t)
			waitRunningConversations(t, subscription.Events, []defs.ConversationID{conv.ID})
			if scenario == "multiple" {
				other := h.create(t)
				h.submit(t, other.ID, "第二个对话", "")
				otherRequest := model.receive(t)
				waitRunningConversations(t, subscription.Events, []defs.ConversationID{conv.ID, other.ID})
				request.reply <- runtimeModelResponse{chunks: []string{"结束"}}
				collectUntil(t, watcher.Events, isTurnFinished)
				waitRunningConversations(t, subscription.Events, []defs.ConversationID{other.ID})
				otherRequest.reply <- runtimeModelResponse{chunks: []string{"结束"}}
				waitRunningConversations(t, subscription.Events, nil)
				return
			}
			if scenario == "child" {
				request.reply <- runtimeModelResponse{calls: []llmkit.ToolCall{{ID: "spawn", Name: "spawn_agent", Arguments: `{"task_name":"review","message":"check"}`}}}
				root, child := model.receiveRootAndTask(t, "review")
				root.reply <- runtimeModelResponse{chunks: []string{"主任务结束"}}
				collectUntil(t, watcher.Events, isTurnFinished)
				select {
				case running := <-subscription.Events:
					t.Fatalf("root finish changed running set while child runs: %+v", running)
				case <-time.After(50 * time.Millisecond):
				}
				late, err := h.rt.SubscribeRunningConversations(ctx)
				if err != nil || !slices.Equal(late.Initial.ConversationIDs, []defs.ConversationID{conv.ID}) {
					t.Fatalf("child running = %+v, %v", late, err)
				}
				child.reply <- runtimeModelResponse{chunks: []string{"子任务结束"}}
				model.receive(t).reply <- runtimeModelResponse{chunks: []string{"汇总"}}
			} else {
				request.reply <- runtimeModelResponse{chunks: []string{"结束"}}
			}
			if scenario == "conversation_exit" {
				waitEventsClosed(t, watcher.Events)
				waitRunningConversations(t, subscription.Events, nil)
				late, err := h.rt.SubscribeRunningConversations(ctx)
				if err != nil || len(late.Initial.ConversationIDs) != 0 {
					t.Fatalf("stopped conversation initial = %+v, %v", late, err)
				}
				return
			}
			// 4. 完成期间登记的新订阅最终也收敛到空集合。
			if scenario == "subscribe_while_finishing" {
				late, err := h.rt.SubscribeRunningConversations(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if len(late.Initial.ConversationIDs) != 0 {
					waitRunningConversations(t, late.Events, nil)
				}
			}
			collectUntil(t, watcher.Events, isTurnFinished)
			waitRunningConversations(t, subscription.Events, nil)
		})
	}
}

// waitRunningConversations 等待完整运行集合与预期成员一致。
func waitRunningConversations(t *testing.T, events <-chan runtime.RunningConversations, want []defs.ConversationID) {
	t.Helper()
	// 1. 读取到预期集合或超时。
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for {
		select {
		case running, open := <-events:
			if !open {
				t.Fatal("running subscription closed")
			}
			if slices.Equal(running.ConversationIDs, want) {
				return
			}
		case <-timer.C:
			t.Fatalf("running set did not become %v", want)
		}
	}
}

// TestRuntimeRunningConversationsScanCancellation 检查初始与后续读取取消时不返回假空集合。
func TestRuntimeRunningConversationsScanCancellation(t *testing.T) {
	// 1. 分别在首次读取和已建立订阅后的重读期间取消上下文。
	for _, phase := range []string{"initial", "update"} {
		t.Run(phase, func(t *testing.T) {
			store, model := openRuntimeStore(t), newRuntimeModel(t)
			logs := &runningScanBlockingLogs{LogStorage: store.opt.Logs, entered: make(chan struct{}, 1), release: make(chan struct{})}
			store.opt.Logs = logs
			h := startTestRuntime(t, store, model)
			defer close(logs.release)
			conv, other := h.create(t), h.create(t)
			var subscription *runtime.RunningConversationsSubscription
			if phase == "update" {
				var err error
				subscription, err = h.rt.SubscribeRunningConversations(t.Context())
				if err != nil {
					t.Fatal(err)
				}
			}
			h.submit(t, conv.ID, "运行", "")
			model.receive(t)
			if phase == "update" {
				waitRunningConversations(t, subscription.Events, []defs.ConversationID{conv.ID})
			}
			if err := h.rt.SetConversationTitle(t.Context(), &runtime.SetConversationTitleRequest{ConversationID: conv.ID}); err != nil {
				t.Fatal(err)
			}
			// 2. 让一个已运行对话的事件循环停在真实标题写入中。
			logs.path = storage.StreamPath(conv.ID)
			logs.block.Store(true)
			titleDone := make(chan error, 1)
			go func() {
				_, err := h.rt.SubmitInput(t.Context(), newSubmitInputRequest(conv.ID, "阻塞", ""))
				titleDone <- err
			}()
			t.Cleanup(func() {
				select {
				case <-titleDone:
				case <-time.After(5 * time.Second):
					t.Error("input did not finish")
				}
			})
			select {
			case <-logs.entered:
			case <-time.After(5 * time.Second):
				t.Fatal("title write did not block")
			}
			if phase == "initial" {
				ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
				defer cancel()
				initial, err := h.rt.SubscribeRunningConversations(ctx)
				if !errors.Is(err, context.DeadlineExceeded) || initial != nil {
					t.Fatalf("canceled initial = %+v, %v", initial, err)
				}
			} else {
				// 3. 另一个对话开始 Turn，触发完整集合重读，再取消 Runtime。
				h.submit(t, other.ID, "另一个任务", "")
				model.receive(t)
				h.cancel()
				for events := subscription.Events; events != nil; {
					select {
					case running, open := <-events:
						if !open {
							events = nil
						} else if len(running.ConversationIDs) == 0 {
							t.Fatal("canceled scan published a false empty set")
						}
					case <-time.After(5 * time.Second):
						t.Fatal("running subscription did not close")
					}
				}
				if subscription.GetCloseReason() == nil {
					t.Fatal("canceled update did not close subscription")
				}
			}
		})
	}
}

// runningScanBlockingLogs 在测试要求时暂停 metadata 写入，直到测试放行或上下文结束。
type runningScanBlockingLogs struct {
	storage.LogStorage
	block   atomic.Bool
	path    storage.StreamPath
	entered chan struct{}
	release chan struct{}
}

// Append 在开启暂停后通知测试，再等待放行。
func (l *runningScanBlockingLogs) Append(ctx context.Context, path storage.StreamPath, streamID storage.StreamID, payloads ...json.RawMessage) ([]storage.LogEntryInfo, error) {
	// 1. 暂停 metadata，其他日志照常追加。
	if l.block.Load() && path == l.path && streamID == dao.MetadataStreamID {
		select {
		case l.entered <- struct{}{}:
		default:
		}
		select {
		case <-l.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return l.LogStorage.Append(ctx, path, streamID, payloads...)
}

// TestRuntimeIsIdle 检查根 Turn、子 Turn 和后台命令的忙闲状态。
func TestRuntimeIsIdle(t *testing.T) {
	// 1. 准备空闲查询断言，列出根任务、子任务和后台命令场景。
	requireIdle := func(t *testing.T, h *runtimeHarness, want bool) {
		t.Helper()
		got, err := h.rt.IsIdle(t.Context())
		if err != nil || got != want {
			t.Fatalf("IsIdle() = %v, %v, want %v", got, err, want)
		}
	}
	tests := []struct {
		name string
		run  func(t *testing.T, h *runtimeHarness)
	}{
		{
			name: "no_open_conversations",
			run: func(t *testing.T, h *runtimeHarness) {
				requireIdle(t, h, true)
			},
		},
		{
			name: "root_turn_running",
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				infos := h.subscribeConversation(t, conv.ID)
				requireIdle(t, h, true)
				h.submit(t, conv.ID, "hold", "")
				request := h.model.receive(t)
				collectUntil(t, infos.Events, func(info runtime.SessionRuntimeInfo) bool { return info.State == session.SessionStateRunning })
				requireIdle(t, h, false)
				request.reply <- runtimeModelResponse{chunks: []string{"done"}}
				collectUntil(t, infos.Events, isTurnCompletedInfo)
				requireIdle(t, h, true)
			},
		},
		{
			// 根 Session 已空闲时，只要子 Agent 的 Session 还在执行 Turn 就不是空闲。
			name: "child_turn_running",
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				infos := h.subscribeConversation(t, conv.ID)
				rootWatcher := h.subscribeSession(t, conv.ID, conv.RootSessionID)
				h.submit(t, conv.ID, "委派", "")
				h.model.receive(t).reply <- runtimeModelResponse{calls: []llmkit.ToolCall{{
					ID:        "spawn",
					Name:      "spawn_agent",
					Arguments: `{"task_name":"review","message":"check"}`,
				}}}
				root, child := h.model.receiveRootAndTask(t, "review")
				root.reply <- runtimeModelResponse{chunks: []string{"已委派"}}
				collectUntil(t, rootWatcher.Events, isTurnFinished)
				collectUntil(t, infos.Events, func(info runtime.SessionRuntimeInfo) bool {
					return info.Session.ParentSessionID == conv.RootSessionID && info.State == session.SessionStateRunning
				})
				requireIdle(t, h, false)
				child.reply <- runtimeModelResponse{chunks: []string{"子任务完成"}}
				collectUntil(t, infos.Events, func(info runtime.SessionRuntimeInfo) bool {
					return info.Session.ParentSessionID == conv.RootSessionID && isTurnCompletedInfo(info)
				})
				// 子任务结果作为通知触发根 Session 的下一轮，这一轮结束后才空闲。
				h.model.receive(t).reply <- runtimeModelResponse{chunks: []string{"已汇总"}}
				collectUntil(t, rootWatcher.Events, isTurnFinished)
				requireIdle(t, h, true)
			},
		},
		{
			// Turn 已结束、Session 运行阶段回到 idle，只要后台命令还在跑就不是空闲；命令停下后恢复空闲。
			name: "background_command_blocks_idle",
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				infos := h.subscribeConversation(t, conv.ID)
				watcher := h.subscribeSession(t, conv.ID, conv.RootSessionID)
				started := h.runCommandToolRound(t, conv, watcher, "call-bash", "bash", runtimeSleepToolArgs(30, 0, false))
				if started.ToolError != nil || started.Status != "running" || started.CommandID == "" {
					t.Fatalf("bash result = %+v, want a running command", started)
				}
				collectUntil(t, infos.Events, isTurnCompletedInfo)
				requireIdle(t, h, false)
				stopped := h.runCommandToolRound(t, conv, watcher, "call-stop", "stop_command", `{"command_id":"`+started.CommandID+`"}`)
				if stopped.ToolError != nil || stopped.StopReason != "stopped" {
					t.Fatalf("stop_command result = %+v, want stopped", stopped)
				}
				requireIdle(t, h, true)
			},
		},
		{
			name: "runtime_stopped",
			run: func(t *testing.T, h *runtimeHarness) {
				h.stop(t)
				if _, err := h.rt.IsIdle(t.Context()); !errors.Is(err, runtime.ErrRuntimeStopped) {
					t.Fatalf("IsIdle() error = %v, want %v", err, runtime.ErrRuntimeStopped)
				}
			},
		},
	}
	// 2. 运行根 Turn、子 Turn 和后台命令，检查各阶段的 IsIdle 结果。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store, model := openRuntimeStore(t), newRuntimeModel(t)
			tt.run(t, startTestRuntimeWithOpt(t, store, model, newExecutorRuntimeOpt(store, model, newLocalExecutors(t)...)))
		})
	}
}

// newLocalExecutor 创建以临时目录为工作目录的本机 Executor。
func newLocalExecutor(t *testing.T, id string) executor.Executor {
	t.Helper()
	// 1. 将 HOME 设为临时目录，并填入指定 ID、说明和独立工作目录。
	t.Setenv("HOME", t.TempDir())
	return executor.NewLocalExecutor(&defs.ExecutorDefinition{
		ID:                 id,
		Kind:               defs.ExecutorKindLocal,
		Description:        id + " 测试环境",
		WorkspaceDirectory: t.TempDir(),
	})
}

// newLocalExecutors 创建只包含 local 的测试 Executor 列表。
func newLocalExecutors(t *testing.T) []executor.Executor {
	t.Helper()
	// 1. 创建 local 并放入列表。
	return []executor.Executor{newLocalExecutor(t, defs.LocalExecutorID)}
}

// newVirtualExecutor 创建指定 ID、说明和根目录的 virtual Executor。
func newVirtualExecutor(id, description, directory string) executor.Executor {
	// 1. 用没有预置文件的定义创建 Executor。
	return executor.NewVirtualExecutor(executor.NewVirtualExecutorOpt(&defs.ExecutorDefinition{
		ID:                 id,
		Kind:               defs.ExecutorKindVirtual,
		Description:        description,
		WorkspaceDirectory: directory,
	}, nil))
}

// newExecutorRuntimeOpt 创建带指定 Executor 的测试配置。
func newExecutorRuntimeOpt(store *runtimeStore, model *runtimeModel, executors ...executor.Executor) *runtime.RuntimeOpt {
	// 1. 创建默认配置，把 Executor 列表包成 ExecutorProvider。
	opt := newTestRuntimeOpt(store, model)
	opt.Definitions.Executors = executor.NewConfigExecutorProvider(executors)
	return opt
}

// recordingExecutorProvider 是测试用 ExecutorProvider：记下收到的对话 ID；getErr 不为空时返回它，否则用 newExecutors 建列表。
type recordingExecutorProvider struct {
	newExecutors    func(conversationID defs.ConversationID) []executor.Executor
	getErr          error
	conversationIDs syncmap.SyncMap[defs.ConversationID, struct{}]
}

// GetExecutors 记下对话 ID，返回 getErr 或这个对话的列表。
func (p *recordingExecutorProvider) GetExecutors(_ context.Context, conversationID defs.ConversationID) ([]executor.Executor, error) {
	// 1. 保存对话 ID，按设置返回错误或列表。
	p.conversationIDs.Store(conversationID, struct{}{})
	if p.getErr != nil {
		return nil, p.getErr
	}
	return p.newExecutors(conversationID), nil
}

// unresponsiveSSHListener 是只接受 TCP 连接、从不回 SSH 握手的监听。
type unresponsiveSSHListener struct {
	// executor 是指向它的 SSH Executor，带一把临时私钥。
	executor executor.Executor
	// accepted 在第一次接受连接时关闭。
	accepted chan struct{}
}

// newUnresponsiveSSHExecutor 创建接受 TCP 但不回复 SSH 握手的测试 Executor。
func newUnresponsiveSSHExecutor(t *testing.T, id string) *unresponsiveSSHListener {
	t.Helper()
	// 1. 禁用 SSH agent，生成临时私钥并写入文件。
	t.Setenv("SSH_AUTH_SOCK", "")
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(key, "")
	if err != nil {
		t.Fatal(err)
	}
	identityFile := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(identityFile, pem.EncodeToMemory(block), 0600); err != nil {
		t.Fatal(err)
	}
	// 2. 监听本机端口，创建指向该地址的 SSH Executor。
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l := &unresponsiveSSHListener{
		executor: executor.NewSSHExecutor(executor.NewSSHExecutorOpt(&defs.ExecutorDefinition{
			ID:                 id,
			Kind:               defs.ExecutorKindSSH,
			Description:        id + " 测试环境",
			WorkspaceDirectory: "/project",
		}, "test@"+listener.Addr().String(), identityFile)),
		accepted: make(chan struct{}),
	}
	// 3. 启动接收任务，登记连接，首次接受时关闭 accepted。
	var connections syncmap.SyncMap[net.Conn, struct{}]
	var acceptOnce sync.Once
	var tasks sync.WaitGroup
	tasks.Go(func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			connections.Store(connection, struct{}{})
			acceptOnce.Do(func() { close(l.accepted) })
		}
	})
	// 4. 测试结束时关闭监听、等待接收任务并关闭全部连接。
	t.Cleanup(func() {
		_ = listener.Close()
		tasks.Wait()
		connections.Range(func(connection net.Conn, _ struct{}) bool {
			_ = connection.Close()
			return true
		})
	})
	return l
}

// waitAccepted 等待测试监听接受第一条连接。
func (l *unresponsiveSSHListener) waitAccepted(t *testing.T) {
	t.Helper()
	// 1. 最多等待 5 秒，超时则结束测试。
	select {
	case <-l.accepted:
	case <-time.After(5 * time.Second):
		t.Fatal("unresponsive SSH listener accepted no connection")
	}
}

// runtimeCommandResult 是命令工具结果里测试关心的字段。
type runtimeCommandResult struct {
	CommandID  string `json:"command_id"`
	Status     string `json:"status"`
	StopReason string `json:"stop_reason"`
	Output     string `json:"output"`
	Commands   []struct {
		CommandID string `json:"command_id"`
	} `json:"commands"`
	// ToolError 是这次工具调用的错误。
	ToolError *defs.ToolError `json:"-"`
}

// runCommandToolRound 运行一轮命令工具调用并读取保存后的工具结果。
func (h *runtimeHarness) runCommandToolRound(t *testing.T, conv defs.Conversation, watcher *runtime.SessionSubscription, callID, name, arguments string) runtimeCommandResult {
	t.Helper()
	// 1. 提交输入，让模型调用指定工具，再回复最终文本。
	h.submit(t, conv.ID, "run "+name, "")
	h.model.receive(t).reply <- runtimeModelResponse{calls: []llmkit.ToolCall{{
		ID:        callID,
		Name:      name,
		Arguments: arguments,
	}}}
	h.model.receive(t).reply <- runtimeModelResponse{chunks: []string{"done"}}
	// 2. 读到 Turn 结束，在保存事件中按 CallID 查找结果并解析，未找到则结束测试。
	for _, event := range collectUntil(t, watcher.Events, isTurnFinished) {
		saved, ok := getSessionEvent(event).(*session.SessionItemsSaved)
		if !ok {
			continue
		}
		for _, logged := range saved.Items {
			if logged.Item.Kind != defs.ItemToolResult || logged.Item.ToolResult.CallID != callID {
				continue
			}
			var result runtimeCommandResult
			if err := json.Unmarshal(logged.Item.ToolResult.Content, &result); err != nil {
				t.Fatalf("%s result %s: %v", name, logged.Item.ToolResult.Content, err)
			}
			result.ToolError = logged.Item.ToolResult.Error
			return result
		}
	}
	t.Fatalf("no saved result for %s", callID)
	return runtimeCommandResult{}
}

// completeRound 提交用户文本并完成一轮模型回复。
func (h *runtimeHarness) completeRound(t *testing.T, conv defs.Conversation, text string, wantLogCount int) defs.ItemID {
	t.Helper()
	// 1. 提交输入、回复测试文本，等待根日志达到指定条数，返回输入 ItemID。
	itemID := h.submit(t, conv.ID, text, "")
	h.model.receive(t).reply <- runtimeModelResponse{chunks: []string{"回复：" + text}}
	h.waitLog(t, conv.ID, conv.RootSessionID, wantLogCount)
	return itemID
}

// compactContextWhenIdle 等待根 Session 空闲后启动手动压缩。
func (h *runtimeHarness) compactContextWhenIdle(t *testing.T, conversationID defs.ConversationID) defs.TurnID {
	t.Helper()
	// 1. 在 5 秒内重试 ErrSessionBusy；成功返回压缩 TurnID，其余错误或超时结束测试。
	deadline := time.Now().Add(5 * time.Second)
	for {
		turnID, err := h.rt.CompactContext(t.Context(), &runtime.CompactContextRequest{ConversationID: conversationID})
		if err == nil && turnID != "" {
			return turnID
		}
		if !errors.Is(err, session.ErrSessionBusy) || time.Now().After(deadline) {
			t.Fatalf("CompactContext() = %q, %v", turnID, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestRuntimeCompactContext 检查手动压缩的摘要、用量和后续历史。
func TestRuntimeCompactContext(t *testing.T) {
	// 1. 列出手动压缩的摘要、用量和后续历史的测试场景。
	tests := []struct {
		name string
		run  func(t *testing.T, h *runtimeHarness)
	}{
		{
			name: "two_rounds_summarize_history_and_next_turn_writes_no_changes",
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				infos := h.subscribeConversation(t, conv.ID)
				h.completeRound(t, conv, "第一轮", 2)
				secondID := h.completeRound(t, conv, "第二轮", 4)
				turnID := h.compactContextWhenIdle(t, conv.ID)
				summaryRequest := h.model.receive(t)
				if summaryRequest.body["tool_choice"] != "none" {
					t.Fatalf("summary request = %v, want tools disabled", summaryRequest.body)
				}
				summaryRequest.reply <- runtimeModelResponse{chunks: []string{"摘要内容"}}
				h.waitTurnStatus(t, conv.RootSessionID, turnID, defs.TurnStatusCompleted)

				logged := h.waitLog(t, conv.ID, conv.RootSessionID, 5)
				if len(logged) != 5 || logged[4].Item.Kind != defs.ItemContextSummary {
					t.Fatalf("log after compaction = %+v, want one new context summary", logged)
				}
				summary := logged[4].Item
				// 最近一组模型输出（第二轮回复）留在原文里，摘要覆盖到它之前的最后一条原始 Item。
				if summary.TurnID != turnID || summary.ContextSummary.Text != "摘要内容" || summary.ContextSummary.CoveredThroughItemID != secondID {
					t.Fatalf("summary = %+v %+v, want Turn %s covering %s", summary, summary.ContextSummary, turnID, secondID)
				}

				// 压缩的 Turn 不调用普通模型，由它自己按压缩后的上下文补发测量：占用是这次新测量，
				// 只含摘要和保留的第二轮回复，不是压缩前的测量加上之后保存的 Item，摘要和被压缩的原文都不重复计入。
				compacted := getLastInfo(collectUntil(t, infos.Events, func(info runtime.SessionRuntimeInfo) bool {
					return info.LastTurnID == turnID && isTurnCompletedInfo(info)
				}))
				usage, err := h.rt.GetSessionContextUsage(t.Context(), &runtime.GetSessionContextUsageRequest{
					ConversationID: conv.ID,
					SessionID:      conv.RootSessionID,
				})
				if err != nil {
					t.Fatal(err)
				}
				var itemIDs []defs.ItemID
				itemTokens := 0
				for _, item := range usage.Items {
					itemIDs = append(itemIDs, item.ItemID)
					itemTokens += item.Tokens
				}
				if wantIDs := []defs.ItemID{summary.ID, logged[3].Item.ID}; !slices.Equal(itemIDs, wantIDs) {
					t.Fatalf("context items after compaction = %v, want the summary and the retained reply %v", itemIDs, wantIDs)
				}
				if want := usage.SystemTokens + usage.ToolTokens + itemTokens; usage.NextRequest.Tokens != want || compacted.Context.Tokens != want {
					t.Fatalf("next request tokens = %d, info tokens = %d, want the fresh measurement %d", usage.NextRequest.Tokens, compacted.Context.Tokens, want)
				}

				h.submit(t, conv.ID, "第三轮", "")
				request := h.model.receive(t)
				payload, _ := json.Marshal(request.body["messages"])
				if !strings.Contains(string(payload), "摘要内容") || strings.Contains(string(payload), "第一轮") || !strings.Contains(string(payload), "第三轮") {
					t.Fatalf("next turn messages = %s", payload)
				}
				request.reply <- runtimeModelResponse{chunks: []string{"三"}}
				logged = h.waitLog(t, conv.ID, conv.RootSessionID, 7)
				for _, entry := range logged[5:] {
					if entry.Item.Kind != defs.ItemMessage {
						t.Fatalf("next turn wrote %q, want only messages", entry.Item.Kind)
					}
				}
			},
		},
		{
			name: "short_conversation_summarizes_through_last_item",
			run: func(t *testing.T, h *runtimeHarness) {
				// 模型 b 的窗口足够大，一轮对话全部落在保留部分里，手动压缩仍把全部历史压成摘要。
				conv, err := h.rt.CreateConversation(t.Context(), &runtime.CreateConversationRequest{
					AgentName: "assistant",
					Model: defs.ModelSelection{Ref: defs.ModelRef{
						ProviderID: "test",
						ModelID:    "b",
					}},
				})
				if err != nil {
					t.Fatal(err)
				}
				h.completeRound(t, conv, "只有一轮", 2)
				turnID := h.compactContextWhenIdle(t, conv.ID)
				h.model.receive(t).reply <- runtimeModelResponse{chunks: []string{"短摘要"}}
				h.waitTurnStatus(t, conv.RootSessionID, turnID, defs.TurnStatusCompleted)
				logged := h.waitLog(t, conv.ID, conv.RootSessionID, 3)
				summary := logged[2].Item
				if summary.Kind != defs.ItemContextSummary || summary.ContextSummary.CoveredThroughItemID != logged[1].Item.ID {
					t.Fatalf("summary = %+v, want covering the last original item %s", summary, logged[1].Item.ID)
				}
			},
		},
		{
			name: "busy_root_session",
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				h.submit(t, conv.ID, "长任务", "")
				h.model.receive(t).reply <- runtimeModelResponse{
					chunks:  []string{"处理中"},
					release: make(chan struct{}),
				}
				turnID, err := h.rt.CompactContext(t.Context(), &runtime.CompactContextRequest{ConversationID: conv.ID})
				if !errors.Is(err, session.ErrSessionBusy) || turnID != "" {
					t.Fatalf("CompactContext() = %q, %v; want ErrSessionBusy", turnID, err)
				}
			},
		},
		{
			name: "missing_conversation_rejected",
			run: func(t *testing.T, h *runtimeHarness) {
				if _, err := h.rt.CompactContext(t.Context(), &runtime.CompactContextRequest{ConversationID: defs.NewConversationID()}); err == nil {
					t.Fatal("CompactContext() of a missing Conversation error = nil")
				}
			},
		},
	}
	// 2. 在空闲或忙碌时请求压缩，检查错误、摘要 Turn、用量和后续模型历史。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.run(t, startTestRuntime(t, openRuntimeStore(t), newRuntimeModel(t)))
		})
	}
}

// TestRuntimeTaskWorkflow 检查 Runtime 的并行工具、执行中断、自动压缩及重开后的 Turn。
func TestRuntimeTaskWorkflow(t *testing.T) {
	// 1. 列出每轮的模型调用和保存顺序。
	const (
		answer           = "最终答复"
		oldInput         = "历史原文"
		summaryText      = "历史摘要"
		firstFile        = "first.txt"
		secondFile       = "second.txt"
		conversationCall = defs.ModelCallPurposeConversation
		compactionCall   = defs.ModelCallPurposeCompaction
	)
	tests := []struct {
		name              string
		files             []string
		interrupt         bool
		overBudget        bool
		summaryTarget     string
		wantCalls         []defs.ModelCallPurpose
		wantSavedKinds    []defs.ItemKind
		wantResultCallIDs []string
		wantStatus        defs.TurnStatus
	}{
		{
			name:              "parallel_tools_then_generate_and_reopen",
			files:             []string{firstFile, secondFile},
			wantCalls:         []defs.ModelCallPurpose{conversationCall, conversationCall},
			wantSavedKinds:    []defs.ItemKind{defs.ItemMessage, defs.ItemMessage, defs.ItemToolCall, defs.ItemToolCall, defs.ItemToolResult, defs.ItemToolResult, defs.ItemMessage},
			wantResultCallIDs: []string{secondFile, firstFile},
			wantStatus:        defs.TurnStatusCompleted,
		},
		{
			name:              "interrupt_during_tool_execution",
			files:             []string{firstFile},
			interrupt:         true,
			wantCalls:         []defs.ModelCallPurpose{conversationCall},
			wantSavedKinds:    []defs.ItemKind{defs.ItemMessage, defs.ItemToolCall, defs.ItemToolResult, defs.ItemTurnInterrupted},
			wantResultCallIDs: []string{firstFile},
			wantStatus:        defs.TurnStatusInterrupted,
		},
		{
			name:           "compact_then_generate",
			overBudget:     true,
			summaryTarget:  "test",
			wantCalls:      []defs.ModelCallPurpose{compactionCall, conversationCall},
			wantSavedKinds: []defs.ItemKind{defs.ItemMessage, defs.ItemContextSummary, defs.ItemMessage},
			wantStatus:     defs.TurnStatusCompleted,
		},
		{
			name:           "compact_with_distinct_model",
			overBudget:     true,
			summaryTarget:  "model-b",
			wantCalls:      []defs.ModelCallPurpose{compactionCall, conversationCall},
			wantSavedKinds: []defs.ItemKind{defs.ItemMessage, defs.ItemContextSummary, defs.ItemMessage},
			wantStatus:     defs.TurnStatusCompleted,
		},
		{
			name:           "over_budget_without_compaction_source",
			overBudget:     true,
			wantCalls:      []defs.ModelCallPurpose{conversationCall},
			wantSavedKinds: []defs.ItemKind{defs.ItemMessage, defs.ItemMessage},
			wantStatus:     defs.TurnStatusCompleted,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// 1. 配置真实 HTTP 模型和可暂停文件读取的虚拟 Executor。
			store, model := openRuntimeStore(t), newRuntimeModel(t)
			opt := newTestRuntimeOpt(store, model)
			input := "开始任务"
			if tt.overBudget {
				opt.Definitions.Models[0].ContextWindow = 2_048
				input = strings.Repeat(" recent", 2_400)
				if tt.summaryTarget == "model-b" || tt.summaryTarget == "" {
					opt.Definitions.Agents[0].CompactModel = opt.Definitions.Models[1].Ref
				}
			}
			const root = "/workflow"
			reads := make(map[string]*runtimeTaskFileRead)
			var toolCalls []llmkit.ToolCall
			if len(tt.files) > 0 {
				files := make(map[string][]byte)
				for _, name := range tt.files {
					path := path.Join(root, name)
					files[path] = []byte("file contents: " + name)
					reads[path] = &runtimeTaskFileRead{
						entered: make(chan struct{}),
						release: make(chan struct{}),
						exited:  make(chan struct{}),
					}
					toolCalls = append(toolCalls, llmkit.ToolCall{ID: name, Name: "read_file", Arguments: fmt.Sprintf(`{"path":%q}`, name)})
				}
				virtual := executor.NewVirtualExecutor(executor.NewVirtualExecutorOpt(&defs.ExecutorDefinition{
					ID: "workflow", Kind: defs.ExecutorKindVirtual, WorkspaceDirectory: root,
				}, files))
				opt.Definitions.Executors = executor.NewConfigExecutorProvider([]executor.Executor{&runtimeTaskExecutor{Executor: virtual, reads: reads}})
			}
			h := startTestRuntimeWithOpt(t, store, model, opt)
			conv := h.create(t)
			watcher := h.subscribeSession(t, conv.ID, conv.RootSessionID)
			var historyEnd defs.ItemID
			if tt.summaryTarget != "" {
				h.runRootTurn(t, conv, watcher, oldInput, runtimeModelResponse{chunks: []string{"旧回答"}})
				items := h.listRootItems(t, conv)
				historyEnd = items[len(items)-1].Item.ID
			}

			// 2. 提交输入；需要压缩时先回复摘要，检查普通生成改用摘要。
			inputID := h.submit(t, conv.ID, input, "")
			if tt.summaryTarget != "" {
				request := model.receive(t)
				if request.body["model"] != tt.summaryTarget || request.body["tool_choice"] != "none" ||
					!slices.Contains(getRequestUserTexts(request.body), oldInput) {
					t.Fatalf("summary request = %v, want %q with history and tools disabled", request.body, tt.summaryTarget)
				}
				request.reply <- runtimeModelResponse{chunks: []string{summaryText}}
			}
			request := model.receive(t)
			if request.body["model"] != "test" || request.body["tool_choice"] == "none" {
				t.Fatalf("generation request model = %v, tool_choice = %v", request.body["model"], request.body["tool_choice"])
			}
			if userText := strings.Join(getRequestUserTexts(request.body), "\n"); !strings.Contains(userText, input) ||
				strings.Contains(userText, oldInput) || strings.Contains(userText, summaryText) != (tt.summaryTarget != "") {
				t.Fatal("generation request did not use the expected input and summary")
			}

			// 3. 观察流式首段；工具开始后，中断阻塞读取或先放行第二个工具。
			var events []conversation.ConversationEvent
			var interruptedTurnID defs.TurnID
			if len(toolCalls) > 0 {
				response := runtimeModelResponse{calls: toolCalls}
				if !tt.interrupt {
					streamRelease := make(chan struct{})
					response.chunks, response.release = []string{"先读取文件"}, streamRelease
					request.reply <- response
					events = collectUntil(t, watcher.Events, isMessageDelta)
					delta := getSessionEvent(events[len(events)-1]).(*session.SessionAgentEvent).Event.Delta
					if delta.Text != "先读取文件" {
						t.Fatalf("first stream text = %q, want the pre-tool message", delta.Text)
					}
					close(streamRelease)
				} else {
					request.reply <- response
				}
				for _, name := range tt.files {
					select {
					case <-reads[path.Join(root, name)].entered:
					case <-time.After(5 * time.Second):
						t.Fatalf("tool reading %s did not start", name)
					}
				}
				if tt.interrupt {
					var err error
					interruptedTurnID, err = h.rt.InterruptTurn(t.Context(), &runtime.InterruptTurnRequest{ConversationID: conv.ID})
					if err != nil || interruptedTurnID == "" {
						t.Fatalf("InterruptTurn() = %q, %v", interruptedTurnID, err)
					}
				} else {
					close(reads[path.Join(root, secondFile)].release)
					events = append(events, collectUntil(t, watcher.Events, func(event conversation.ConversationEvent) bool {
						sessionEvent, ok := getSessionEvent(event).(*session.SessionAgentEvent)
						if !ok || sessionEvent.Event.Type != agent.AgentEventItemCompleted {
							return false
						}
						item := sessionEvent.Event.Item
						return item.Kind == defs.ItemToolResult && item.ToolResult.CallID == secondFile
					})...)
					select {
					case early := <-model.requests:
						t.Fatalf("model called with the first tool still blocked: %v", early.body)
					default:
					}
					close(reads[path.Join(root, firstFile)].release)
					request = model.receive(t)
					if request.body["model"] != "test" {
						t.Fatalf("model after tools = %v, want test", request.body["model"])
					}
					var resultIDs []string
					for _, value := range request.body["messages"].([]any) {
						message := value.(map[string]any)
						if message["role"] == "tool" {
							id, _ := message["tool_call_id"].(string)
							if id == "" || !strings.Contains(fmt.Sprint(message["content"]), "file contents: "+id) {
								t.Fatalf("model received a mismatched tool result: %v", message)
							}
							resultIDs = append(resultIDs, id)
						}
					}
					slices.Sort(resultIDs)
					if !slices.Equal(resultIDs, tt.files) {
						t.Fatalf("model received tool results %v, want %v", resultIDs, tt.files)
					}
				}
			}
			if !tt.interrupt {
				request.reply <- runtimeModelResponse{chunks: []string{answer}}
			}

			// 4. 从订阅读取模型调用、工具结果和终态，与日志顺序及保存的 Turn 对照。
			events = append(events, collectUntil(t, watcher.Events, isTurnFinished)...)
			finished := getSessionEvent(events[len(events)-1]).(*session.SessionTurnFinished)
			if finished.Status != tt.wantStatus || !slices.Equal(defs.GetItemIDs(finished.InputItems), []defs.ItemID{inputID}) {
				t.Fatalf("finished Turn = %+v, want %s for input %s", finished, tt.wantStatus, inputID)
			}
			if tt.interrupt {
				if finished.TurnID != interruptedTurnID {
					t.Fatalf("finished Turn %s, want interrupted Turn %s", finished.TurnID, interruptedTurnID)
				}
				select {
				case <-reads[path.Join(root, firstFile)].exited:
				default:
					t.Fatal("Turn finished before the tool exited")
				}
			}
			var modelCalls []defs.ModelCallPurpose
			var resultCallIDs []string
			var savedEvents []dao.LoggedItem
			var overBudget bool
			for _, event := range events {
				switch event := getSessionEvent(event).(type) {
				case *session.SessionItemsSaved:
					savedEvents = append(savedEvents, event.Items...)
				case *session.SessionAgentEvent:
					switch event.Event.Type {
					case agent.AgentEventModelCallFinished:
						modelCalls = append(modelCalls, event.Event.ModelCall.Purpose)
					case agent.AgentEventContextMeasured:
						measurement := event.Event.Measurement
						overBudget = overBudget || (measurement.Window > 0 && measurement.RequestTokens >= measurement.ThresholdTokens)
					case agent.AgentEventItemCompleted, agent.AgentEventItemInterrupted:
						if item := event.Event.Item; item != nil && item.Kind == defs.ItemToolResult {
							resultCallIDs = append(resultCallIDs, item.ToolResult.CallID)
						}
					}
				}
			}
			if !slices.Equal(modelCalls, tt.wantCalls) || overBudget != tt.overBudget {
				t.Fatalf("model calls = %v, over budget = %v; want %v, %v", modelCalls, overBudget, tt.wantCalls, tt.overBudget)
			}
			if !slices.Equal(resultCallIDs, tt.wantResultCallIDs) {
				t.Fatalf("terminal tool events = %v, want %v", resultCallIDs, tt.wantResultCallIDs)
			}
			var savedKinds []defs.ItemKind
			var savedCallIDs, savedResultIDs []string
			turnItems := slices.DeleteFunc(h.listRootItems(t, conv), func(logged dao.LoggedItem) bool {
				return logged.Item.TurnID != finished.TurnID
			})
			if !slices.EqualFunc(savedEvents, turnItems, func(event, log dao.LoggedItem) bool {
				return event.Ordinal == log.Ordinal && event.Item.ID == log.Item.ID && event.Item.Kind == log.Item.Kind
			}) {
				t.Fatalf("saved items from subscription do not match the %d logged Turn items: %v", len(turnItems), savedEvents)
			}
			for _, logged := range turnItems {
				item := logged.Item
				savedKinds = append(savedKinds, item.Kind)
				switch item.Kind {
				case defs.ItemToolCall:
					savedCallIDs = append(savedCallIDs, item.ToolCall.CallID)
				case defs.ItemToolResult:
					result := item.ToolResult
					savedResultIDs = append(savedResultIDs, result.CallID)
					if tt.interrupt {
						if result.Error == nil || !strings.Contains(result.Error.Message, context.Canceled.Error()) {
							t.Fatalf("saved tool result = %+v, want cancellation", result)
						}
					} else if result.Error != nil || !strings.Contains(string(result.Content), "file contents: "+result.CallID) {
						t.Fatalf("saved tool result = %+v, want the matching file contents", result)
					}
				case defs.ItemContextSummary:
					if item.ContextSummary.Text != summaryText || item.ContextSummary.CoveredThroughItemID != historyEnd {
						t.Fatalf("saved summary = %+v, want %q covering through %s", item.ContextSummary, summaryText, historyEnd)
					}
				}
			}
			if !slices.Equal(savedKinds, tt.wantSavedKinds) || !slices.Equal(savedCallIDs, tt.files) || !slices.Equal(savedResultIDs, tt.wantResultCallIDs) {
				t.Fatalf("saved kinds/calls/results = %v/%v/%v, want %v/%v/%v", savedKinds, savedCallIDs, savedResultIDs, tt.wantSavedKinds, tt.files, tt.wantResultCallIDs)
			}
			if !tt.interrupt && (messageText(turnItems[len(turnItems)-1].Item) != answer || messageText(savedEvents[len(savedEvents)-1].Item) != answer) {
				t.Fatal("final answer missing from the Session log or subscription")
			}
			turn, found, err := store.query.GetTurn(t.Context(), conv.RootSessionID, finished.TurnID)
			if err != nil || !found || turn.Status != tt.wantStatus {
				t.Fatalf("saved Turn = %+v, found %v, error %v; want %s", turn, found, err, tt.wantStatus)
			}
			t.Logf("model calls=%v, summary target=%q, saved kinds=%v, tool results=%v, Turn=%s", modelCalls, tt.summaryTarget, savedKinds, resultCallIDs, finished.Status)

			// 5. 跨 Runtime 重开工具轮，检查原 Turn 仍完成且没有新轮或模型请求。
			h.stop(t)
			if len(toolCalls) == 2 {
				h = startTestRuntimeWithOpt(t, store, model, opt)
				if _, err := h.rt.OpenConversation(t.Context(), &runtime.OpenConversationRequest{ConversationID: conv.ID}); err != nil {
					t.Fatal(err)
				}
				infos := h.subscribeConversation(t, conv.ID)
				isReopenedTurnCompleted := func(info runtime.SessionRuntimeInfo) bool {
					return info.Session.ID == conv.RootSessionID && info.LastTurnID == finished.TurnID && isTurnCompletedInfo(info)
				}
				if !slices.ContainsFunc(infos.Sessions, isReopenedTurnCompleted) {
					collectUntil(t, infos.Events, isReopenedTurnCompleted)
				}
				if ids := h.listRootTurnIDs(t, conv); !slices.Equal(ids, []defs.TurnID{finished.TurnID}) {
					t.Fatalf("reopened Turn IDs = %v, want only %s", ids, finished.TurnID)
				}
				h.waitTurnStatus(t, conv.RootSessionID, finished.TurnID, defs.TurnStatusCompleted)
				h.stop(t)
			}
			select {
			case extra := <-model.requests:
				t.Fatalf("unexpected additional model request: %v", extra.body)
			default:
			}
		})
	}
}

// runtimeTaskExecutor 给真实 read_file 工具提供可暂停的虚拟工作区。
type runtimeTaskExecutor struct {
	executor.Executor
	reads map[string]*runtimeTaskFileRead
}

// NewWorkspace 创建虚拟工作区并接入受控的文件读取。
func (e *runtimeTaskExecutor) NewWorkspace(ctx context.Context, request *executor.NewWorkspaceRequest) (workspace.Workspace, error) {
	// 1. 打开工作区，返回带受控读取的工作区。
	work, err := e.Executor.NewWorkspace(ctx, request)
	if err != nil {
		return nil, err
	}
	return &runtimeTaskWorkspace{Workspace: work, reads: e.reads}, nil
}

type runtimeTaskFileRead struct {
	entered chan struct{}
	release chan struct{}
	exited  chan struct{}
}

type runtimeTaskWorkspace struct {
	workspace.Workspace
	reads map[string]*runtimeTaskFileRead
}

// OpenFileReader 在指定路径收到放行或取消后结束等待。
func (w *runtimeTaskWorkspace) OpenFileReader(ctx context.Context, path string) (io.ReadCloser, error) {
	// 1. 暂停指定文件的读取，其余文件按常规打开。
	if read := w.reads[path]; read != nil {
		close(read.entered)
		defer close(read.exited)
		select {
		case <-read.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return w.Workspace.OpenFileReader(ctx, path)
}

// TestRuntimeAppendContextItems 检查注入的 Item 暂存到下一个非压缩 Turn，写在本轮输入之前。
func TestRuntimeAppendContextItems(t *testing.T) {
	t.Parallel()
	// 1. 列出写入顺序、活动 Turn 期间注入、有效消息、无效 Item、压缩 Turn、Session 停止和对话没打开七种场景。
	tests := []struct {
		name string
		run  func(t *testing.T, h *runtimeHarness)
	}{
		{
			name: "written before next input",
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				instruction := newClientInstructionItem("请用英文回答")
				h.appendContextItems(t, conv.ID, instruction)
				h.submit(t, conv.ID, "你好", "")
				request := h.model.receive(t)
				if texts := getRequestUserTexts(request.body); len(texts) != 2 || !strings.HasPrefix(texts[0], "客户端指令") || !strings.Contains(texts[0], "请用英文回答") || texts[1] != "你好" {
					t.Fatalf("model user messages = %q, want the client instruction before the input", texts)
				}
				request.reply <- runtimeModelResponse{chunks: []string{"好"}}
				logged := h.waitLog(t, conv.ID, conv.RootSessionID, 3)
				if logged[0].Item.ID != instruction.ID || logged[0].Item.Kind != defs.ItemClientInstruction || logged[1].Item.Kind != defs.ItemMessage {
					t.Fatalf("log = %+v, want the client instruction then the input", logged)
				}
				if logged[0].Item.TurnID == "" || logged[0].Item.TurnID != logged[1].Item.TurnID {
					t.Fatalf("Turn IDs = %q and %q, want the same non-empty Turn", logged[0].Item.TurnID, logged[1].Item.TurnID)
				}
			},
		},
		{
			name: "while turn active goes to next turn",
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				h.submit(t, conv.ID, "第一轮", "")
				release := make(chan struct{})
				h.model.receive(t).reply <- runtimeModelResponse{chunks: []string{"处理", "中"}, release: release}
				instruction := newClientInstructionItem("下一轮才看到")
				h.appendContextItems(t, conv.ID, instruction)
				close(release)
				h.waitLog(t, conv.ID, conv.RootSessionID, 2)

				h.submit(t, conv.ID, "第二轮", "")
				request := h.model.receive(t)
				if texts := getRequestUserTexts(request.body); len(texts) != 3 || !strings.HasPrefix(texts[1], "客户端指令") || texts[2] != "第二轮" {
					t.Fatalf("second Turn user messages = %q, want the client instruction before the second input", texts)
				}
				request.reply <- runtimeModelResponse{chunks: []string{"好"}}
				logged := h.waitLog(t, conv.ID, conv.RootSessionID, 5)
				if logged[2].Item.ID != instruction.ID || logged[3].Item.Kind != defs.ItemMessage {
					t.Fatalf("log = %+v, want the client instruction as the first item of the second Turn", logged)
				}
				if logged[1].Item.TurnID == logged[2].Item.TurnID || logged[2].Item.TurnID != logged[3].Item.TurnID {
					t.Fatalf("Turn IDs = %q, %q, %q; want the client instruction in the second Turn only", logged[1].Item.TurnID, logged[2].Item.TurnID, logged[3].Item.TurnID)
				}
			},
		},
		{
			name: "valid message accepted",
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				note := &defs.Item{
					ID:   defs.NewItemID(),
					Kind: defs.ItemMessage,
					Message: &defs.Message{
						From:    &defs.Address{Kind: defs.IdentityUser},
						Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: "补充说明"}}},
					},
				}
				h.appendContextItems(t, conv.ID, note)
				h.submit(t, conv.ID, "你好", "")
				request := h.model.receive(t)
				if texts := getRequestUserTexts(request.body); len(texts) != 2 || texts[0] != "补充说明" || texts[1] != "你好" {
					t.Fatalf("model user messages = %q, want the injected message before the input", texts)
				}
				request.reply <- runtimeModelResponse{chunks: []string{"好"}}
				logged := h.waitLog(t, conv.ID, conv.RootSessionID, 3)
				if logged[0].Item.ID != note.ID || logged[0].Item.TurnID == "" || logged[0].Item.TurnID != logged[1].Item.TurnID {
					t.Fatalf("log = %+v, want the injected message first in the same Turn as the input", logged)
				}
			},
		},
		{
			name: "invalid item rejected",
			run: func(t *testing.T, h *runtimeHarness) {
				withResult := newClientInstructionItem("带模型调用结果")
				withResult.ModelCallResult = defs.ModelCallResultReply
				withUsage := newClientInstructionItem("带模型调用用量")
				withUsage.ModelCallUsage = &defs.TurnContextUsage{ModelCallID: defs.NewModelCallID(), InputThroughItemID: defs.NewItemID()}
				invalid := []struct {
					name  string
					items []*defs.Item
				}{
					{name: "client instruction with model call result", items: []*defs.Item{withResult}},
					{name: "client instruction with model call usage", items: []*defs.Item{withUsage}},
					{
						name:  "missing payload",
						items: []*defs.Item{{ID: defs.NewItemID(), Kind: defs.ItemClientInstruction}},
					},
					{
						name: "turn already assigned",
						items: []*defs.Item{{
							ID:                defs.NewItemID(),
							TurnID:            defs.NewTurnID(),
							Kind:              defs.ItemClientInstruction,
							ClientInstruction: &defs.ClientInstruction{Text: "已有 Turn"},
						}},
					},
					{
						name:  "message without payload",
						items: []*defs.Item{{ID: defs.NewItemID(), Kind: defs.ItemMessage}},
					},
					{
						name: "message without sender",
						items: []*defs.Item{{
							ID:      defs.NewItemID(),
							Kind:    defs.ItemMessage,
							Message: &defs.Message{Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: "没有发送方"}}}},
						}},
					},
					{
						name: "tool call needs a model call",
						items: []*defs.Item{{
							ID:       defs.NewItemID(),
							Kind:     defs.ItemToolCall,
							ToolCall: &defs.ToolCall{CallID: "call-1", Name: "bash", Arguments: "{}"},
						}},
					},
					{
						name:  "unknown kind",
						items: []*defs.Item{{ID: defs.NewItemID(), Kind: "mystery"}},
					},
					{
						name:  "whole batch rejected",
						items: []*defs.Item{newClientInstructionItem("有效"), {ID: defs.NewItemID(), Kind: defs.ItemClientInstruction}},
					},
				}
				for _, tt := range invalid {
					t.Run(tt.name, func(t *testing.T) {
						conv := h.create(t)
						if err := h.rt.AppendContextItems(t.Context(), &runtime.AppendContextItemsRequest{ConversationID: conv.ID, Items: tt.items}); err == nil {
							t.Fatal("AppendContextItems() error = nil, want the invalid item rejected")
						}
						if logged := h.listRootItems(t, conv); len(logged) != 0 {
							t.Fatalf("log after rejection = %+v, want empty", logged)
						}
						h.submit(t, conv.ID, "你好", "")
						request := h.model.receive(t)
						if texts := getRequestUserTexts(request.body); len(texts) != 1 || texts[0] != "你好" {
							t.Fatalf("model user messages = %q, want only the input", texts)
						}
						request.reply <- runtimeModelResponse{chunks: []string{"好"}}
						logged := h.waitLog(t, conv.ID, conv.RootSessionID, 2)
						h.waitConversationTurnStatus(t, conv, logged[0].Item.TurnID, defs.TurnStatusCompleted)
						for _, entry := range logged {
							if slices.ContainsFunc(tt.items, func(item *defs.Item) bool { return item.ID == entry.Item.ID }) {
								t.Fatalf("log has the rejected item %+v, want none", entry.Item)
							}
						}
					})
				}
			},
		},
		{
			name: "compact turn skips pending items",
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				h.completeRound(t, conv, "第一轮", 2)
				h.completeRound(t, conv, "第二轮", 4)
				instruction := newClientInstructionItem("压缩之后才写入")
				h.appendContextItems(t, conv.ID, instruction)
				compactTurnID := h.compactContextWhenIdle(t, conv.ID)
				summaryRequest := h.model.receive(t)
				if payload, _ := json.Marshal(summaryRequest.body["messages"]); strings.Contains(string(payload), "客户端指令") {
					t.Fatalf("compaction messages = %s, want no client instruction", payload)
				}
				summaryRequest.reply <- runtimeModelResponse{chunks: []string{"摘要内容"}}
				h.waitTurnStatus(t, conv.RootSessionID, compactTurnID, defs.TurnStatusCompleted)

				h.submit(t, conv.ID, "第三轮", "")
				request := h.model.receive(t)
				if texts := getRequestUserTexts(request.body); len(texts) < 2 || !strings.HasPrefix(texts[len(texts)-2], "客户端指令") || texts[len(texts)-1] != "第三轮" {
					t.Fatalf("third Turn user messages = %q, want the client instruction before the input", texts)
				}
				request.reply <- runtimeModelResponse{chunks: []string{"好"}}
				var instructionTurnIDs []defs.TurnID
				for _, entry := range h.waitLog(t, conv.ID, conv.RootSessionID, 8) {
					if entry.Item.Kind == defs.ItemClientInstruction {
						instructionTurnIDs = append(instructionTurnIDs, entry.Item.TurnID)
					}
				}
				if len(instructionTurnIDs) != 1 || instructionTurnIDs[0] == compactTurnID {
					t.Fatalf("client instruction Turns = %v, want one outside the compaction Turn %s", instructionTurnIDs, compactTurnID)
				}
			},
		},
		{
			name: "dropped when session stops",
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				h.completeRound(t, conv, "开始", 2)
				h.appendContextItems(t, conv.ID, newClientInstructionItem("不会保存"))
				h.stop(t)

				restarted := startTestRuntime(t, h.store, h.model)
				if _, err := restarted.rt.OpenConversation(t.Context(), &runtime.OpenConversationRequest{ConversationID: conv.ID}); err != nil {
					t.Fatal(err)
				}
				restarted.submit(t, conv.ID, "继续", "")
				request := restarted.model.receive(t)
				for _, text := range getRequestUserTexts(request.body) {
					if strings.HasPrefix(text, "客户端指令") {
						t.Fatalf("restarted Turn messages include the dropped client instruction %q", text)
					}
				}
				request.reply <- runtimeModelResponse{chunks: []string{"继续好"}}
				for _, entry := range restarted.waitLog(t, conv.ID, conv.RootSessionID, 4) {
					if entry.Item.Kind == defs.ItemClientInstruction {
						t.Fatalf("log has a client instruction %+v, want it dropped", entry.Item)
					}
				}
			},
		},
		{
			name: "conversation not open",
			run: func(t *testing.T, h *runtimeHarness) {
				err := h.rt.AppendContextItems(t.Context(), &runtime.AppendContextItemsRequest{
					ConversationID: defs.NewConversationID(),
					Items:          []*defs.Item{newClientInstructionItem("没人收")},
				})
				if !errors.Is(err, runtime.ErrConversationNotOpen) {
					t.Fatalf("AppendContextItems() = %v, want ErrConversationNotOpen", err)
				}
			},
		},
	}
	// 2. 每个场景用独立的 Runtime，检查注入后的模型请求、Item 日志和错误。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.run(t, startTestRuntime(t, openRuntimeStore(t), newRuntimeModel(t)))
		})
	}
}

// newClientInstructionItem 创建一条还没分配 TurnID 的客户端指令 Item。
func newClientInstructionItem(text string) *defs.Item {
	// 1. 生成 Item ID，种类和载荷都是客户端指令。
	return &defs.Item{
		ID:                defs.NewItemID(),
		Kind:              defs.ItemClientInstruction,
		ClientInstruction: &defs.ClientInstruction{Text: text},
	}
}

// appendContextItems 向指定对话注入 Item 并检查成功。
func (h *runtimeHarness) appendContextItems(t *testing.T, conversationID defs.ConversationID, items ...*defs.Item) {
	t.Helper()
	// 1. 请求注入，失败则结束测试。
	if err := h.rt.AppendContextItems(t.Context(), &runtime.AppendContextItemsRequest{ConversationID: conversationID, Items: items}); err != nil {
		t.Fatalf("AppendContextItems() = %v", err)
	}
}

// getRequestUserTexts 按请求顺序提取模型请求里每条 user 消息的文本。
func getRequestUserTexts(body map[string]any) []string {
	// 1. 只读 user 消息，content 是字符串时直接取，是分段时拼接各段文本。
	var texts []string
	messages, _ := body["messages"].([]any)
	for _, value := range messages {
		message := value.(map[string]any)
		if message["role"] != "user" {
			continue
		}
		switch content := message["content"].(type) {
		case string:
			texts = append(texts, content)
		case []any:
			var text strings.Builder
			for _, part := range content {
				segment, _ := part.(map[string]any)["text"].(string)
				text.WriteString(segment)
			}
			texts = append(texts, text.String())
		}
	}
	return texts
}

// TestRuntimeListTurns 检查 Turn 分页、批量查询和必需参数。
func TestRuntimeListTurns(t *testing.T) {
	// 1. 列出 Turn 分页、批量查询和必需参数的测试场景。
	tests := []struct {
		name string
		run  func(t *testing.T, h *runtimeHarness)
	}{
		{
			name: "pages_in_descending_creation_order",
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				for round, text := range []string{"一", "二", "三"} {
					h.completeRound(t, conv, text, 2*(round+1))
				}
				order := storage.Order{Direction: storage.DirectionDesc}
				first, err := h.rt.ListTurns(t.Context(), &runtime.ListTurnsRequest{
					ConversationID: conv.ID,
					SessionID:      conv.RootSessionID,
					Order:          order,
					Limit:          2,
				})
				if err != nil || len(first.Items) != 2 || first.Next == (dao.RecordCursor[defs.TurnID]{}) {
					t.Fatalf("first page = %+v, %v; want two Turns and a next cursor", first, err)
				}
				second, err := h.rt.ListTurns(t.Context(), &runtime.ListTurnsRequest{
					ConversationID: conv.ID,
					SessionID:      conv.RootSessionID,
					Order:          order,
					Cursor:         first.Next,
					Limit:          2,
				})
				if err != nil || len(second.Items) != 1 || second.Next != (dao.RecordCursor[defs.TurnID]{}) {
					t.Fatalf("second page = %+v, %v; want one Turn and no next cursor", second, err)
				}
				turns := append(first.Items, second.Items...)
				for index, turn := range turns {
					if turn.SessionID != conv.RootSessionID {
						t.Fatalf("Turn %d = %+v, want root Session %s", index, turn, conv.RootSessionID)
					}
					if index > 0 && turns[index-1].ID <= turn.ID {
						t.Fatalf("Turn IDs %s then %s are not in descending order", turns[index-1].ID, turn.ID)
					}
				}
			},
		},
		{
			name: "lists_without_opening_conversation",
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				h.completeRound(t, conv, "一轮", 2)
				h.stop(t)
				restarted := startTestRuntime(t, h.store, h.model)
				if open, err := restarted.rt.IsConversationOpen(t.Context(), &runtime.GetConversationRequest{ConversationID: conv.ID}); err != nil || open {
					t.Fatalf("IsConversationOpen() = %v, %v, want false", open, err)
				}
				page, err := restarted.rt.ListTurns(t.Context(), &runtime.ListTurnsRequest{
					ConversationID: conv.ID,
					SessionID:      conv.RootSessionID,
					Order:          storage.Order{Direction: storage.DirectionAsc},
					Limit:          10,
				})
				if err != nil || len(page.Items) != 1 || page.Items[0].SessionID != conv.RootSessionID {
					t.Fatalf("ListTurns() = %+v, %v; want the root Session's Turn", page, err)
				}
			},
		},
		{
			name: "gets_turns_in_request_order_without_opening_conversation",
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				for round, text := range []string{"一", "二", "三"} {
					h.completeRound(t, conv, text, 2*(round+1))
				}
				h.stop(t)
				restarted := startTestRuntime(t, h.store, h.model)
				page, err := restarted.rt.ListTurns(t.Context(), &runtime.ListTurnsRequest{
					ConversationID: conv.ID,
					SessionID:      conv.RootSessionID,
					Order:          storage.Order{Direction: storage.DirectionAsc},
					Limit:          10,
				})
				if err != nil || len(page.Items) != 3 {
					t.Fatalf("ListTurns() = %+v, %v; want three Turns", page, err)
				}
				first, third := page.Items[0], page.Items[2]
				got, err := restarted.rt.GetTurns(t.Context(), &runtime.GetTurnsRequest{
					ConversationID: conv.ID,
					SessionID:      conv.RootSessionID,
					TurnIDs:        []defs.TurnID{third.ID, "missing", first.ID},
				})
				if err != nil || len(got) != 2 || got[0].ID != third.ID || got[1].ID != first.ID {
					t.Fatalf("GetTurns() = %+v, %v; want the third then the first Turn", got, err)
				}
			},
		},
		{
			name: "requires_conversation_id",
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				if _, err := h.rt.ListTurns(t.Context(), &runtime.ListTurnsRequest{
					SessionID: conv.RootSessionID,
					Limit:     10,
				}); err == nil {
					t.Fatal("ListTurns() without a conversation ID error = nil")
				}
				if _, err := h.rt.GetTurns(t.Context(), &runtime.GetTurnsRequest{
					SessionID: conv.RootSessionID,
					TurnIDs:   []defs.TurnID{"t1"},
				}); err == nil {
					t.Fatal("GetTurns() without a conversation ID error = nil")
				}
			},
		},
	}
	// 2. 运行多轮对话，检查 Turn 双向分页、批量 ID 顺序及必需参数错误。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.run(t, startTestRuntime(t, openRuntimeStore(t), newRuntimeModel(t)))
		})
	}
}

// TestRuntimeUnsavedConversation 检查普通新对话的保存和临时对话的保留与丢弃。
func TestRuntimeUnsavedConversation(t *testing.T) {
	// 1. 设置短空闲时长，准备普通和临时对话的使用场景。
	const idleTimeout = 200 * time.Millisecond
	requireAlive := func(t *testing.T, h *runtimeHarness, id defs.ConversationID) {
		t.Helper()
		if _, err := h.rt.GetConversation(t.Context(), &runtime.GetConversationRequest{ConversationID: id}); err != nil {
			t.Fatalf("GetConversation() = %v; want the unsaved conversation kept", err)
		}
	}
	// requireSaved 要求共用库里有（isSaved）或没有对话的记录、根 Session 记录和 metadata Stream，对话列表里也相应有或没有它。
	requireSaved := func(t *testing.T, h *runtimeHarness, conv defs.Conversation, isSaved bool) {
		t.Helper()
		page, err := h.rt.ListConversations(t.Context(), &dao.ListConversationsRequest{
			Order: storage.Order{Direction: storage.DirectionAsc},
			Limit: 10,
		})
		if err != nil || slices.ContainsFunc(page.Items, func(entry dao.ConversationListEntry) bool { return entry.Conversation.ID == conv.ID }) != isSaved {
			t.Fatalf("ListConversations() = %+v, %v; want listed = %v", page.Items, err, isSaved)
		}
		if _, found, err := h.store.query.GetConversation(t.Context(), conv.ID); err != nil || found != isSaved {
			t.Fatalf("shared GetConversation() found = %v, %v; want %v", found, err, isSaved)
		}
		if _, found, err := h.store.query.GetSession(t.Context(), conv.ID, conv.RootSessionID); err != nil || found != isSaved {
			t.Fatalf("shared GetSession(root) found = %v, %v; want %v", found, err, isSaved)
		}
		paths, err := h.store.opt.Logs.GetStreamPaths(t.Context(), dao.MetadataStreamID)
		if err != nil || slices.Contains(paths, storage.StreamPath(conv.ID)) != isSaved {
			t.Fatalf("shared metadata paths = %v, %v; want contains %s = %v", paths, err, conv.ID, isSaved)
		}
	}
	tests := []struct {
		name string
		// ephemeral 是否建临时对话？否则建普通对话。
		ephemeral bool
		// idleTimeout 是没保存的对话的丢弃等待时长。
		idleTimeout time.Duration
		// isSubscribed 是否建好就订阅运行信息？订阅期间保留对话。
		isSubscribed bool
		run          func(t *testing.T, h *runtimeHarness, conv defs.Conversation, statuses *runtime.ConversationSubscription, unsubscribe context.CancelFunc)
	}{
		{
			name:         "stored_apart_from_shared_dao",
			ephemeral:    true,
			idleTimeout:  idleTimeout,
			isSubscribed: true,
			run: func(t *testing.T, h *runtimeHarness, conv defs.Conversation, statuses *runtime.ConversationSubscription, _ context.CancelFunc) {
				h.submit(t, conv.ID, "起个标题", "")
				h.model.receive(t).reply <- runtimeModelResponse{chunks: []string{`{"title":"修复登录"}`}}
				collectUntil(t, statuses.Events, isTurnCompletedInfo)
				page, err := h.rt.ListConversations(t.Context(), &dao.ListConversationsRequest{
					Order: storage.Order{Direction: storage.DirectionAsc},
					Limit: 10,
				})
				if err != nil || slices.ContainsFunc(page.Items, func(entry dao.ConversationListEntry) bool { return entry.Conversation.ID == conv.ID }) {
					t.Fatalf("ListConversations() = %+v, %v; want no ephemeral conversation", page.Items, err)
				}
				requireAlive(t, h, conv.ID)
				h.waitLog(t, conv.ID, conv.RootSessionID, 2)
				if _, found, err := h.store.query.GetConversation(t.Context(), conv.ID); err != nil || found {
					t.Fatalf("shared GetConversation() found = %v, %v; want not found", found, err)
				}
				shared, err := h.store.query.ListItems(t.Context(), dao.ListItemsRequest{
					ConversationID: conv.ID,
					SessionID:      conv.RootSessionID,
					Order:          storage.DirectionAsc,
					Limit:          10,
				})
				if err != nil || len(shared.Items) != 0 {
					t.Fatalf("shared ListItems() = %+v, %v; want an empty root Session log", shared.Items, err)
				}
			},
		},
		{
			name:         "kept_while_subscribed",
			ephemeral:    true,
			idleTimeout:  idleTimeout,
			isSubscribed: true,
			run: func(t *testing.T, h *runtimeHarness, conv defs.Conversation, _ *runtime.ConversationSubscription, unsubscribe context.CancelFunc) {
				time.Sleep(5 * idleTimeout)
				requireAlive(t, h, conv.ID)
				unsubscribe()
				waitConversationDiscarded(t, h, conv.ID)
			},
		},
		{
			name:         "kept_while_session_subscribed",
			ephemeral:    true,
			idleTimeout:  idleTimeout,
			isSubscribed: true,
			run: func(t *testing.T, h *runtimeHarness, conv defs.Conversation, _ *runtime.ConversationSubscription, unsubscribe context.CancelFunc) {
				sessionCtx, unsubscribeSession := context.WithCancel(t.Context())
				defer unsubscribeSession()
				if _, err := h.rt.SubscribeSession(sessionCtx, &runtime.SubscribeSessionRequest{
					ConversationID: conv.ID,
					SessionID:      conv.RootSessionID,
				}); err != nil {
					t.Fatal(err)
				}
				unsubscribe()
				time.Sleep(5 * idleTimeout)
				requireAlive(t, h, conv.ID)
				unsubscribeSession()
				waitConversationDiscarded(t, h, conv.ID)
			},
		},
		{
			// 标题 Turn 超过空闲时长仍在运行，没有订阅者时也保留对话。
			name:         "kept_while_turn_running",
			ephemeral:    true,
			idleTimeout:  idleTimeout,
			isSubscribed: true,
			run: func(t *testing.T, h *runtimeHarness, conv defs.Conversation, statuses *runtime.ConversationSubscription, unsubscribe context.CancelFunc) {
				release := make(chan struct{})
				h.submit(t, conv.ID, "慢慢起标题", "")
				h.model.receive(t).reply <- runtimeModelResponse{
					chunks:  []string{`{"title":`, `"慢"}`},
					release: release,
				}
				collectUntil(t, statuses.Events, func(info runtime.SessionRuntimeInfo) bool { return info.State == session.SessionStateRunning })
				unsubscribe()
				time.Sleep(5 * idleTimeout)
				requireAlive(t, h, conv.ID)
				close(release)
				waitConversationDiscarded(t, h, conv.ID)
			},
		},
		{
			name:         "new_conversation_is_not_saved_before_input",
			idleTimeout:  idleTimeout,
			isSubscribed: true,
			run: func(t *testing.T, h *runtimeHarness, conv defs.Conversation, _ *runtime.ConversationSubscription, _ context.CancelFunc) {
				requireSaved(t, h, conv, false)
				if _, err := os.Stat(filepath.Join(h.store.root, "conversations", string(conv.ID))); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("conversation directory stat error = %v, want not exist", err)
				}
				h.subscribeSession(t, conv.ID, conv.RootSessionID)
				if _, err := h.rt.GetSessionDetails(t.Context(), &runtime.GetSessionDetailsRequest{
					ConversationID: conv.ID,
					SessionID:      conv.RootSessionID,
				}); err != nil {
					t.Fatal(err)
				}
				requireAlive(t, h, conv.ID)
			},
		},
		{
			// 设置更新后旧订阅关闭，本例使用较长空闲时长再提交输入。
			name:        "first_input_saves_settings_made_before_it",
			idleTimeout: 5 * time.Second,
			run: func(t *testing.T, h *runtimeHarness, conv defs.Conversation, _ *runtime.ConversationSubscription, _ context.CancelFunc) {
				model := defs.ModelSelection{
					Ref: defs.ModelRef{
						ProviderID: "test",
						ModelID:    "b",
					},
					ReasoningEffort: "high",
				}
				if _, err := h.rt.SetSessionModel(t.Context(), &runtime.SetSessionModelRequest{
					ConversationID: conv.ID,
					SessionID:      conv.RootSessionID,
					Model:          model,
				}); err != nil {
					t.Fatal(err)
				}
				if err := h.rt.SetConversationTitle(t.Context(), &runtime.SetConversationTitleRequest{
					ConversationID: conv.ID,
					Title:          "先起的标题",
				}); err != nil {
					t.Fatal(err)
				}
				settings := defs.ExecutorSettings{
					DefaultExecutorID:    "second",
					WorkspaceDirectories: map[string]string{"second": t.TempDir()},
				}
				applied, err := h.setExecutorSettings(t, &runtime.SetConversationExecutorSettingsRequest{
					ConversationID:   conv.ID,
					ExecutorSettings: settings,
				})
				if err != nil {
					t.Fatal(err)
				}
				// 换上的设置补上了 local 目录。
				settings = applied.ExecutorSettings
				requireSaved(t, h, conv, false)
				h.submit(t, conv.ID, "第一句", "")
				requireSaved(t, h, conv, true)
				request := h.model.receive(t)
				if request.body["model"] != "model-b" {
					t.Fatalf("first request model = %v, want model-b", request.body["model"])
				}
				request.reply <- runtimeModelResponse{chunks: []string{"好"}}
				h.waitLog(t, conv.ID, conv.RootSessionID, 2)
				saved, _, err := h.store.query.GetConversation(t.Context(), conv.ID)
				if err != nil || saved.Title != "先起的标题" || !reflect.DeepEqual(saved.ExecutorSettings, settings) {
					t.Fatalf("shared Conversation = %+v, %v; want the title and settings set before the first input", saved, err)
				}
				root, _, err := h.store.query.GetSession(t.Context(), conv.ID, conv.RootSessionID)
				if err != nil || root.Model != model {
					t.Fatalf("shared root Session model = %+v, %v; want %+v", root.Model, err, model)
				}
			},
		},
		{
			name:         "compact_as_first_action_saves_it",
			idleTimeout:  idleTimeout,
			isSubscribed: true,
			run: func(t *testing.T, h *runtimeHarness, conv defs.Conversation, _ *runtime.ConversationSubscription, _ context.CancelFunc) {
				turnID, err := h.rt.CompactContext(t.Context(), &runtime.CompactContextRequest{ConversationID: conv.ID})
				if err != nil || turnID == "" {
					t.Fatalf("CompactContext() = %q, %v", turnID, err)
				}
				requireSaved(t, h, conv, true)
				h.waitTurnStatus(t, conv.RootSessionID, turnID, defs.TurnStatusCompleted)
			},
		},
		{
			name:        "unused_conversation_is_discarded",
			idleTimeout: 50 * time.Millisecond,
			run: func(t *testing.T, h *runtimeHarness, conv defs.Conversation, _ *runtime.ConversationSubscription, _ context.CancelFunc) {
				waitConversationDiscarded(t, h, conv.ID)
				requireSaved(t, h, conv, false)
			},
		},
	}
	// 2. 创建普通或临时对话，检查首条输入和压缩前后的保存、列表可见性及空闲丢弃。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store, model := openRuntimeStore(t), newRuntimeModel(t)
			opt := newExecutorRuntimeOpt(store, model, newLocalExecutor(t, defs.LocalExecutorID), newLocalExecutor(t, "second"))
			h := startTestRuntimeWithOpt(t, store, model, opt.WithUnsavedConversationIdleTimeout(tt.idleTimeout))
			conv, err := h.rt.CreateConversation(t.Context(), &runtime.CreateConversationRequest{
				AgentName: "assistant",
				Ephemeral: tt.ephemeral,
			})
			if err != nil {
				t.Fatal(err)
			}
			subscriptionCtx, unsubscribe := context.WithCancel(t.Context())
			defer unsubscribe()
			var statuses *runtime.ConversationSubscription
			if tt.isSubscribed {
				if statuses, err = h.rt.SubscribeConversation(subscriptionCtx, &runtime.SubscribeConversationRequest{ConversationID: conv.ID}); err != nil {
					t.Fatal(err)
				}
			}
			tt.run(t, h, conv, statuses, unsubscribe)
		})
	}
}

// waitConversationDiscarded 等待未保存对话被丢弃。
func waitConversationDiscarded(t *testing.T, h *runtimeHarness, id defs.ConversationID) {
	t.Helper()
	// 1. 在 5 秒内轮询到 ErrConversationNotFound，超时则结束测试。
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, err := h.rt.GetConversation(t.Context(), &runtime.GetConversationRequest{ConversationID: id})
		if errors.Is(err, runtime.ErrConversationNotFound) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("GetConversation() error = %v, want ErrConversationNotFound", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestRuntimeCreateConversationFlags 检查 Ephemeral 只决定存在哪里，WithoutExecutors 只决定有没有 Executor 工具。
func TestRuntimeCreateConversationFlags(t *testing.T) {
	// 1. 列出两个开关的四种组合：是否进对话列表看 ListConversations，有没有 Executor 工具看模型收到的请求里有没有 bash。
	tests := []struct {
		name             string
		ephemeral        bool
		withoutExecutors bool
		// wantListed 发出第一条输入后，对话是否在对话列表里？
		wantListed bool
		// wantExecutorTools 模型收到的请求里是否带 Executor 的 bash 工具？
		wantExecutorTools bool
	}{
		{
			name:              "neither",
			wantListed:        true,
			wantExecutorTools: true,
		},
		{
			name:              "ephemeral only",
			ephemeral:         true,
			wantExecutorTools: true,
		},
		{
			name:             "without executors only",
			withoutExecutors: true,
			wantListed:       true,
		},
		{
			name:             "both",
			ephemeral:        true,
			withoutExecutors: true,
		},
	}
	// 2. 按各组合创建对话并发出第一条输入，检查对话列表和模型请求里的工具。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store, model := openRuntimeStore(t), newRuntimeModel(t)
			h := startTestRuntimeWithOpt(t, store, model, newExecutorRuntimeOpt(store, model, newLocalExecutors(t)...))
			conv, err := h.rt.CreateConversation(t.Context(), &runtime.CreateConversationRequest{
				AgentName:        "assistant",
				Ephemeral:        tt.ephemeral,
				WithoutExecutors: tt.withoutExecutors,
			})
			if err != nil {
				t.Fatal(err)
			}
			h.submit(t, conv.ID, "你好", "")
			request := h.model.receive(t)
			toolNames := getRequestToolNames(request.body)
			if got := slices.Contains(toolNames, "bash"); got != tt.wantExecutorTools {
				t.Fatalf("model tools = %v, want bash = %v", toolNames, tt.wantExecutorTools)
			}
			request.reply <- runtimeModelResponse{chunks: []string{"好"}}
			if got := h.isConversationListed(t, conv.ID, false); got != tt.wantListed {
				t.Fatalf("conversation listed = %v, want %v", got, tt.wantListed)
			}
		})
	}
}

// waitConversationTurnStatus 等待指定对话的 Turn 到达目标状态，已保存和临时对话都能读。
func (h *runtimeHarness) waitConversationTurnStatus(t *testing.T, conv defs.Conversation, turnID defs.TurnID, status defs.TurnStatus) {
	t.Helper()
	// 1. 在 5 秒内经 Runtime 轮询 Turn 记录，未到目标状态则继续等待。
	deadline := time.Now().Add(5 * time.Second)
	for {
		turns, err := h.rt.GetTurns(t.Context(), &runtime.GetTurnsRequest{
			ConversationID: conv.ID,
			SessionID:      conv.RootSessionID,
			TurnIDs:        []defs.TurnID{turnID},
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(turns) == 1 && turns[0].Status == status {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("Turn %s = %+v, want status %q", turnID, turns, status)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestRuntimeEphemeralFork 检查临时分叉只存在内存里、照常装配 Executor、复制已保存的内容并在没人用时被丢弃。
func TestRuntimeEphemeralFork(t *testing.T) {
	// 1. 列出来源停在工具调用上、没人用时丢弃、截取点之前没有轮次、来源已压缩四种场景。
	tests := []struct {
		name string
		// idleTimeout 非 0 时作为没保存的对话的丢弃等待时长。
		idleTimeout time.Duration
		run         func(t *testing.T, h *runtimeHarness)
	}{
		{
			name: "ephemeral fork",
			run: func(t *testing.T, h *runtimeHarness) {
				// 来源第 1 轮跑完，第 2 轮停在一个会阻塞的命令工具调用上。
				source := h.create(t)
				watcher := h.subscribeSession(t, source.ID, source.RootSessionID)
				firstTurn := h.runRootTurn(t, source, watcher, "第一轮", runtimeModelResponse{chunks: []string{"回复一"}})
				h.submit(t, source.ID, "第二轮", "")
				h.model.receive(t).reply <- runtimeModelResponse{calls: []llmkit.ToolCall{{
					ID:        "call-block",
					Name:      "bash",
					Arguments: runtimeSleepToolArgs(30, 30, false),
				}}}
				logged := h.waitLog(t, source.ID, source.RootSessionID, 4)
				if logged[3].Item.Kind != defs.ItemToolCall {
					t.Fatalf("source item 4 = %+v, want the pending tool call", logged[3].Item)
				}
				turnIDs := h.listRootTurnIDs(t, source)
				if len(turnIDs) != 2 || turnIDs[0] != firstTurn {
					t.Fatalf("source Turns = %v, want 2 starting with %s", turnIDs, firstTurn)
				}
				secondTurn := turnIDs[1]

				// 临时分叉不进对话列表，也不写共享库，但有 Executor 工具。
				forked, err := h.rt.ForkConversation(t.Context(), &runtime.ForkConversationRequest{
					ConversationID: source.ID,
					Ephemeral:      true,
				})
				if err != nil || forked.ID == source.ID || forked.ForkedFromID != source.ID {
					t.Fatalf("ForkConversation() = %+v, %v; want a new conversation forked from %s", forked, err, source.ID)
				}
				if h.isConversationListed(t, forked.ID, false) || h.isConversationListed(t, forked.ID, true) {
					t.Fatal("ephemeral fork is listed")
				}
				if _, found, err := h.store.query.GetConversation(t.Context(), forked.ID); err != nil || found {
					t.Fatalf("shared GetConversation(fork) found = %v, %v; want not found", found, err)
				}
				details, err := h.rt.GetSessionDetails(t.Context(), &runtime.GetSessionDetailsRequest{
					ConversationID: forked.ID,
					SessionID:      forked.RootSessionID,
				})
				if err != nil || len(details.Executors) == 0 || !slices.ContainsFunc(details.Tools, func(tool defs.ToolDefinition) bool { return tool.Name == "bash" }) {
					t.Fatalf("fork details executors = %+v, tools = %v, %v; want the Executor tools", details.Executors, details.Tools, err)
				}

				// 分叉只保留第 2 轮已保存的部分，不产生旧轮的模型请求，也不停止来源轮。
				h.waitConversationTurnStatus(t, forked, secondTurn, defs.TurnStatusInterrupted)
				h.model.requireNoRequest(t)
				h.waitTurnStatus(t, source.RootSessionID, secondTurn, defs.TurnStatusRunning)

				// 给分叉输入后这一轮正常完成，没有结果的工具调用带 missing_output。
				forkWatcher := h.subscribeSession(t, forked.ID, forked.RootSessionID)
				h.submit(t, forked.ID, "继续", "")
				request := h.model.receive(t)
				if payload, _ := json.Marshal(request.body["messages"]); !strings.Contains(string(payload), "call-block") || !strings.Contains(string(payload), "missing_output") {
					t.Fatalf("fork request messages = %s, want the pending call-block with missing_output", payload)
				}
				request.reply <- runtimeModelResponse{chunks: []string{"好"}}
				events := collectUntil(t, forkWatcher.Events, isTurnFinished)
				if finished := getSessionEvent(events[len(events)-1]).(*session.SessionTurnFinished); finished.Status != defs.TurnStatusCompleted {
					t.Fatalf("fork Turn = %+v, want completed", finished)
				}
				h.waitTurnStatus(t, source.RootSessionID, secondTurn, defs.TurnStatusRunning)
			},
		},
		{
			name:        "ephemeral fork discarded after idle",
			idleTimeout: 50 * time.Millisecond,
			run: func(t *testing.T, h *runtimeHarness) {
				source := h.create(t)
				h.subscribeSession(t, source.ID, source.RootSessionID)
				h.completeRound(t, source, "第一轮", 2)
				forked, err := h.rt.ForkConversation(t.Context(), &runtime.ForkConversationRequest{
					ConversationID: source.ID,
					Ephemeral:      true,
				})
				if err != nil {
					t.Fatal(err)
				}
				subscriptionCtx, unsubscribe := context.WithCancel(t.Context())
				defer unsubscribe()
				if _, err := h.rt.SubscribeConversation(subscriptionCtx, &runtime.SubscribeConversationRequest{ConversationID: forked.ID}); err != nil {
					t.Fatal(err)
				}
				unsubscribe()
				waitConversationDiscarded(t, h, forked.ID)
				if _, err := h.rt.GetConversation(t.Context(), &runtime.GetConversationRequest{ConversationID: source.ID}); err != nil {
					t.Fatalf("GetConversation(source) = %v; want the source kept", err)
				}
			},
		},
		{
			// 截取点之前没有轮次：沿用来源的 Agent 新建对话，仍是临时的，照常装配 Executor。
			name: "ephemeral fork before the first turn",
			run: func(t *testing.T, h *runtimeHarness) {
				source := h.create(t)
				watcher := h.subscribeSession(t, source.ID, source.RootSessionID)
				first := h.runRootTurn(t, source, watcher, "第一轮", runtimeModelResponse{chunks: []string{"回复一"}})
				forked, err := h.rt.ForkConversation(t.Context(), &runtime.ForkConversationRequest{
					ConversationID: source.ID,
					BeforeTurnID:   first,
					Ephemeral:      true,
				})
				if err != nil || forked.ID == source.ID || forked.ForkedFromID != source.ID {
					t.Fatalf("ForkConversation() = %+v, %v; want a new conversation", forked, err)
				}
				details, err := h.rt.GetSessionDetails(t.Context(), &runtime.GetSessionDetailsRequest{
					ConversationID: forked.ID,
					SessionID:      forked.RootSessionID,
				})
				if err != nil || !slices.ContainsFunc(details.Tools, func(tool defs.ToolDefinition) bool { return tool.Name == "bash" }) {
					t.Fatalf("fork tools = %v, %v; want the Executor tools", details.Tools, err)
				}
				h.submit(t, forked.ID, "新问题", "")
				h.model.receive(t).reply <- runtimeModelResponse{chunks: []string{"好"}}
				h.waitLog(t, forked.ID, forked.RootSessionID, 2)
				if h.isConversationListed(t, forked.ID, false) {
					t.Fatal("ephemeral fork is listed after its first input")
				}
			},
		},
		{
			// 来源压缩过：分叉只复制摘要覆盖的最后一条 Item 起的内容，更早的历史留在共享库的来源里，模型上下文用不到它。
			name: "ephemeral fork of a compacted source",
			run: func(t *testing.T, h *runtimeHarness) {
				source := h.create(t)
				h.completeRound(t, source, "第一轮", 2)
				h.completeRound(t, source, "第二轮", 4)
				compactTurn := h.compactContextWhenIdle(t, source.ID)
				h.model.receive(t).reply <- runtimeModelResponse{chunks: []string{"摘要内容"}}
				h.waitTurnStatus(t, source.RootSessionID, compactTurn, defs.TurnStatusCompleted)
				h.waitLog(t, source.ID, source.RootSessionID, 5)
				h.completeRound(t, source, "第三轮", 7)

				forked, err := h.rt.ForkConversation(t.Context(), &runtime.ForkConversationRequest{
					ConversationID: source.ID,
					Ephemeral:      true,
				})
				if err != nil || h.isConversationListed(t, forked.ID, false) {
					t.Fatalf("ForkConversation() = %+v, %v; want an unlisted conversation", forked, err)
				}
				// 分叉的 Item 从摘要覆盖的最后一条（序号 3）起，它前面的 2 条留在来源里。
				if items := h.listRootItems(t, forked); len(items) == 0 || items[0].Ordinal != 3 {
					t.Fatalf("fork items = %+v, want starting at ordinal 3", items)
				}
				forkWatcher := h.subscribeSession(t, forked.ID, forked.RootSessionID)
				h.submit(t, forked.ID, "第四轮", "")
				request := h.model.receive(t)
				payload, _ := json.Marshal(request.body["messages"])
				if !strings.Contains(string(payload), "摘要内容") || !strings.Contains(string(payload), "第四轮") || strings.Contains(string(payload), "第一轮") {
					t.Fatalf("fork request messages = %s, want the summary and the new input without the summarized history", payload)
				}
				request.reply <- runtimeModelResponse{chunks: []string{"好"}}
				events := collectUntil(t, forkWatcher.Events, isTurnFinished)
				if finished := getSessionEvent(events[len(events)-1]).(*session.SessionTurnFinished); finished.Status != defs.TurnStatusCompleted {
					t.Fatalf("fork Turn = %+v, want completed", finished)
				}
			},
		},
	}
	// 2. 创建带 local Executor 的 Runtime，逐个场景执行分叉并检查。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store, model := openRuntimeStore(t), newRuntimeModel(t)
			opt := newExecutorRuntimeOpt(store, model, newLocalExecutors(t)...)
			if tt.idleTimeout != 0 {
				opt.WithUnsavedConversationIdleTimeout(tt.idleTimeout)
			}
			tt.run(t, startTestRuntimeWithOpt(t, store, model, opt))
		})
	}
}

// TestRuntimeConversationManagement 检查分叉、归档、删除和来源删除后的续聊。
func TestRuntimeConversationManagement(t *testing.T) {
	t.Parallel()
	// 1. 准备分叉时换用的模型 b，列出分叉、归档和删除场景。
	modelB := defs.ModelSelection{
		Ref: defs.ModelRef{
			ProviderID: "test",
			ModelID:    "b",
		},
		ReasoningEffort: "high",
	}
	tests := []struct {
		name string
		run  func(t *testing.T, h *runtimeHarness)
	}{
		{
			name: "fork_and_open",
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				watcher := h.subscribeSession(t, conv.ID, conv.RootSessionID)
				h.runRootTurn(t, conv, watcher, "第一轮", runtimeModelResponse{chunks: []string{"回复一"}})
				h.runRootTurn(t, conv, watcher, "第二轮", runtimeModelResponse{chunks: []string{"回复二"}})
				forked, err := h.rt.ForkConversation(t.Context(), &runtime.ForkConversationRequest{ConversationID: conv.ID})
				if err != nil || forked.ID == conv.ID || forked.ForkedFromID != conv.ID || forked.MessageCount != 4 {
					t.Fatalf("ForkConversation() = %+v, %v; want a new open conversation forked from %s with 4 messages", forked, err, conv.ID)
				}
				if isOpen, err := h.rt.IsConversationOpen(t.Context(), &runtime.GetConversationRequest{ConversationID: forked.ID}); err != nil || !isOpen {
					t.Fatalf("IsConversationOpen(forked) = %v, %v; want true", isOpen, err)
				}
				if !h.isConversationListed(t, forked.ID, false) {
					t.Fatal("forked conversation is not listed")
				}
				source, copied := h.listRootItems(t, conv), h.listRootItems(t, forked)
				if !slices.EqualFunc(source, copied, func(a, b dao.LoggedItem) bool { return a.Ordinal == b.Ordinal && a.Item.ID == b.Item.ID }) {
					t.Fatalf("forked items = %+v, want the source items %+v", copied, source)
				}
				h.submit(t, forked.ID, "第三轮", "")
				request := h.model.receive(t)
				payload, _ := json.Marshal(request.body["messages"])
				for _, text := range []string{"第一轮", "回复一", "第二轮", "回复二", "第三轮"} {
					if !strings.Contains(string(payload), text) {
						t.Fatalf("forked request messages = %s, want %q", payload, text)
					}
				}
				request.reply <- runtimeModelResponse{chunks: []string{"回复三"}}
				h.waitLog(t, forked.ID, forked.RootSessionID, 6)
			},
		},
		{
			// 来源第 3 轮还在跑：在它之前分叉不受影响，来源这一轮之后照常完成。
			name: "fork_before_running_turn",
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				watcher := h.subscribeSession(t, conv.ID, conv.RootSessionID)
				first := h.runRootTurn(t, conv, watcher, "第一轮", runtimeModelResponse{chunks: []string{"回复一"}})
				second := h.runRootTurn(t, conv, watcher, "第二轮", runtimeModelResponse{chunks: []string{"回复二"}})
				h.submit(t, conv.ID, "第三轮", "")
				held := h.model.receive(t)
				turnIDs := h.listRootTurnIDs(t, conv)
				if len(turnIDs) != 3 {
					t.Fatalf("source Turns = %v, want 3", turnIDs)
				}
				third := turnIDs[2]
				forked, err := h.rt.ForkConversation(t.Context(), &runtime.ForkConversationRequest{
					ConversationID: conv.ID,
					BeforeTurnID:   third,
				})
				if err != nil {
					t.Fatal(err)
				}
				if got := h.listRootTurnIDs(t, forked); !slices.Equal(got, []defs.TurnID{first, second}) {
					t.Fatalf("forked Turns = %v, want %v", got, []defs.TurnID{first, second})
				}
				items := h.listRootItems(t, forked)
				if len(items) != 4 || slices.ContainsFunc(items, func(logged dao.LoggedItem) bool { return logged.Item.TurnID == third }) {
					t.Fatalf("forked items = %+v, want the 4 items of the first two Turns", items)
				}
				held.reply <- runtimeModelResponse{chunks: []string{"回复三"}}
				h.waitTurnStatus(t, conv.RootSessionID, third, defs.TurnStatusCompleted)
			},
		},
		{
			name: "fork_first_turn",
			run: func(t *testing.T, h *runtimeHarness) {
				conv, err := h.rt.CreateConversation(t.Context(), &runtime.CreateConversationRequest{
					AgentName: "assistant",
					Model:     modelB,
				})
				if err != nil {
					t.Fatal(err)
				}
				watcher := h.subscribeSession(t, conv.ID, conv.RootSessionID)
				first := h.runRootTurn(t, conv, watcher, "第一轮", runtimeModelResponse{chunks: []string{"回复一"}})
				forked, err := h.rt.ForkConversation(t.Context(), &runtime.ForkConversationRequest{
					ConversationID: conv.ID,
					BeforeTurnID:   first,
				})
				if err != nil || forked.ID == conv.ID || forked.ForkedFromID != conv.ID {
					t.Fatalf("ForkConversation() = %+v, %v; want a new conversation", forked, err)
				}
				if isOpen, err := h.rt.IsConversationOpen(t.Context(), &runtime.GetConversationRequest{ConversationID: forked.ID}); err != nil || !isOpen {
					t.Fatalf("IsConversationOpen(forked) = %v, %v; want true", isOpen, err)
				}
				if h.isConversationListed(t, forked.ID, false) {
					t.Fatal("conversation forked before the first Turn is listed, want unsaved")
				}
				sourceRoot, _, err := h.store.query.GetSession(t.Context(), conv.ID, conv.RootSessionID)
				if err != nil {
					t.Fatal(err)
				}
				sessions, err := h.rt.ListSessions(t.Context(), &dao.ListSessionsRequest{
					ConversationID: forked.ID,
					Order:          storage.Order{Direction: storage.DirectionAsc},
					Limit:          10,
				})
				if err != nil || len(sessions.Items) != 1 {
					t.Fatalf("forked Sessions = %+v, %v; want only the root", sessions.Items, err)
				}
				if root := sessions.Items[0]; root.AgentName != sourceRoot.AgentName || root.Model != modelB || sourceRoot.Model != modelB {
					t.Fatalf("forked root = %+v, source root = %+v; want the same agent and model %+v", root, sourceRoot, modelB)
				}
			},
		},
		{
			name: "fork_model_change",
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				watcher := h.subscribeSession(t, conv.ID, conv.RootSessionID)
				h.runRootTurn(t, conv, watcher, "第一轮", runtimeModelResponse{
					reasoning: "旧模型的推理",
					chunks:    []string{"回复一"},
				})
				forked, err := h.rt.ForkConversation(t.Context(), &runtime.ForkConversationRequest{
					ConversationID: conv.ID,
					Model:          modelB,
				})
				if err != nil {
					t.Fatal(err)
				}
				h.submit(t, forked.ID, "换模型之后", "")
				request := h.model.receive(t)
				payload, _ := json.Marshal(request.body["messages"])
				if request.body["model"] != "model-b" || strings.Contains(string(payload), "旧模型的推理") ||
					!strings.Contains(string(payload), "回复一") || !strings.Contains(string(payload), "换模型之后") {
					t.Fatalf("forked request model = %v, messages = %s; want model-b with the history but without the old reasoning", request.body["model"], payload)
				}
				items := h.listRootItems(t, forked)
				index := slices.IndexFunc(items, func(logged dao.LoggedItem) bool { return logged.Item.Kind == defs.ItemModelChange })
				if want := (defs.ModelChange{
					PreviousModel: testModelRef,
					Model:         modelB.Ref,
				}); index < 0 || *items[index].Item.ModelChange != want {
					t.Fatalf("forked items = %+v, want a model change %+v", items, want)
				}
				request.reply <- runtimeModelResponse{chunks: []string{"好"}}
			},
		},
		{
			name: "archive",
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				h.completeRound(t, conv, "第一轮", 2)
				requireConversation(t, h, conv.ID, func(record defs.Conversation) bool { return record.MessageCount == 2 })
				// 重启后对话没在运行，归档直接保存。
				h.stop(t)
				h = startTestRuntime(t, h.store, h.model)
				archived, err := h.rt.SetConversationArchived(t.Context(), &runtime.SetConversationArchivedRequest{
					ConversationID: conv.ID,
					Archived:       true,
				})
				if err != nil || archived.ArchivedAt == 0 || archived.MessageCount != 2 {
					t.Fatalf("SetConversationArchived(true) = %+v, %v; want archived with 2 messages", archived, err)
				}
				h.requireListed(t, conv.ID, true)
				lines := h.countMetadataLines(t, conv.ID)
				again, err := h.rt.SetConversationArchived(t.Context(), &runtime.SetConversationArchivedRequest{
					ConversationID: conv.ID,
					Archived:       true,
				})
				if err != nil || again.ArchivedAt != archived.ArchivedAt {
					t.Fatalf("SetConversationArchived(true) again = %+v, %v; want ArchivedAt %d unchanged", again, err, archived.ArchivedAt)
				}
				if got := h.countMetadataLines(t, conv.ID); got != lines {
					t.Fatalf("metadata lines after archiving twice = %d, want %d", got, lines)
				}
				if _, err := h.rt.OpenConversation(t.Context(), &runtime.OpenConversationRequest{ConversationID: conv.ID}); err != nil {
					t.Fatal(err)
				}
				watcher := h.subscribeSession(t, conv.ID, conv.RootSessionID)
				h.runRootTurn(t, conv, watcher, "归档之后", runtimeModelResponse{chunks: []string{"照常回复"}})
				requireConversation(t, h, conv.ID, func(record defs.Conversation) bool {
					return record.MessageCount == 4 && record.ArchivedAt == archived.ArchivedAt
				})
				h.requireListed(t, conv.ID, true)
				// 对话打开着时取消归档由它自己的事件循环保存。
				restored, err := h.rt.SetConversationArchived(t.Context(), &runtime.SetConversationArchivedRequest{ConversationID: conv.ID})
				if err != nil || restored.ArchivedAt != 0 || restored.MessageCount != 4 {
					t.Fatalf("SetConversationArchived(false) = %+v, %v; want unarchived with 4 messages", restored, err)
				}
				h.requireListed(t, conv.ID, false)
			},
		},
		{
			// 打开着的对话保存记录后，内存里的最后写入时间跟着刷新：归档回复和再次打开返回的记录都不是登记时的旧值。
			name: "archive_open_conversation_refreshes_updated_at",
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				h.completeRound(t, conv, "第一轮", 2)
				h.stop(t)
				h = startTestRuntime(t, h.store, h.model)
				opened, err := h.rt.OpenConversation(t.Context(), &runtime.OpenConversationRequest{ConversationID: conv.ID})
				if err != nil {
					t.Fatal(err)
				}
				// 时间戳精确到毫秒：等到下一毫秒，保存后的最后写入时间一定晚于登记时读到的。
				for time.Now().UnixMilli() <= opened.UpdatedAt {
					time.Sleep(time.Millisecond)
				}
				archived, err := h.rt.SetConversationArchived(t.Context(), &runtime.SetConversationArchivedRequest{
					ConversationID: conv.ID,
					Archived:       true,
				})
				if err != nil {
					t.Fatal(err)
				}
				saved, err := h.rt.GetConversation(t.Context(), &runtime.GetConversationRequest{ConversationID: conv.ID})
				if err != nil {
					t.Fatal(err)
				}
				if archived.UpdatedAt <= opened.UpdatedAt || archived.UpdatedAt < saved.UpdatedAt {
					t.Fatalf("archived UpdatedAt = %d; want after the opened %d and not before the stored %d", archived.UpdatedAt, opened.UpdatedAt, saved.UpdatedAt)
				}
				again, err := h.rt.OpenConversation(t.Context(), &runtime.OpenConversationRequest{ConversationID: conv.ID})
				if err != nil || again.UpdatedAt != archived.UpdatedAt {
					t.Fatalf("OpenConversation() on the open conversation = %+v, %v; want UpdatedAt %d", again, err, archived.UpdatedAt)
				}
			},
		},
		{
			// 归档和这一轮结束时的消息计数都由对话自己的事件循环读改写，互不覆盖。
			name: "archive_while_running",
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				watcher := h.subscribeSession(t, conv.ID, conv.RootSessionID)
				h.runRootTurn(t, conv, watcher, "第一轮", runtimeModelResponse{chunks: []string{"回复一"}})
				h.submit(t, conv.ID, "第二轮", "")
				held := h.model.receive(t)
				archived, err := h.rt.SetConversationArchived(t.Context(), &runtime.SetConversationArchivedRequest{
					ConversationID: conv.ID,
					Archived:       true,
				})
				if err != nil || archived.ArchivedAt == 0 || archived.MessageCount != 2 {
					t.Fatalf("SetConversationArchived(true) = %+v, %v; want archived with 2 messages", archived, err)
				}
				held.reply <- runtimeModelResponse{chunks: []string{"回复二"}}
				collectUntil(t, watcher.Events, isTurnFinished)
				saved, err := h.rt.GetConversation(t.Context(), &runtime.GetConversationRequest{ConversationID: conv.ID})
				if err != nil || saved.ArchivedAt != archived.ArchivedAt || saved.MessageCount != 4 {
					t.Fatalf("Conversation after the Turn = %+v, %v; want ArchivedAt %d and 4 messages", saved, err, archived.ArchivedAt)
				}
				h.requireListed(t, conv.ID, true)
			},
		},
		{
			name: "delete_busy",
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				statuses := h.subscribeConversation(t, conv.ID)
				h.submit(t, conv.ID, "长任务", "")
				held := h.model.receive(t)
				collectUntil(t, statuses.Events, func(info runtime.SessionRuntimeInfo) bool { return info.State == session.SessionStateRunning })
				if err := h.rt.DeleteConversation(t.Context(), &runtime.DeleteConversationRequest{ConversationID: conv.ID}); !errors.Is(err, session.ErrSessionBusy) {
					t.Fatalf("DeleteConversation() error = %v, want %v", err, session.ErrSessionBusy)
				}
				if _, err := h.rt.GetConversation(t.Context(), &runtime.GetConversationRequest{ConversationID: conv.ID}); err != nil {
					t.Fatalf("GetConversation() after a busy delete = %v, want the conversation kept", err)
				}
				// 实例和订阅都没动：这一轮照常完成。
				held.reply <- runtimeModelResponse{chunks: []string{"完成"}}
				collectUntil(t, statuses.Events, isTurnCompletedInfo)
			},
		},
		{
			name: "delete_while_subscribed",
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				watcher := h.subscribeSession(t, conv.ID, conv.RootSessionID)
				h.runRootTurn(t, conv, watcher, "第一轮", runtimeModelResponse{chunks: []string{"回复一"}})
				if err := h.rt.DeleteConversation(t.Context(), &runtime.DeleteConversationRequest{ConversationID: conv.ID}); err != nil {
					t.Fatal(err)
				}
				waitEventsClosed(t, watcher.Events)
				if reason := watcher.GetCloseReason(); reason == nil || !strings.Contains(reason.Error(), "has stopped") {
					t.Fatalf("subscription close reason = %v, want the conversation stopped", reason)
				}
				if _, err := h.rt.OpenConversation(t.Context(), &runtime.OpenConversationRequest{ConversationID: conv.ID}); !errors.Is(err, runtime.ErrConversationNotFound) {
					t.Fatalf("OpenConversation() after delete error = %v, want %v", err, runtime.ErrConversationNotFound)
				}
				if _, err := os.Stat(filepath.Join(h.store.root, "conversations", string(conv.ID))); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("conversation directory stat error = %v, want not exist", err)
				}
				if h.isConversationListed(t, conv.ID, false) {
					t.Fatal("deleted conversation is still listed")
				}
			},
		},
		{
			// 来源压缩过，分叉只复制摘要之后的部分；删掉来源后分叉出的对话照常打开和继续，历史从复制的部分开始。
			name: "delete_source_keeps_fork",
			run: func(t *testing.T, h *runtimeHarness) {
				conv := h.create(t)
				watcher := h.subscribeSession(t, conv.ID, conv.RootSessionID)
				h.runRootTurn(t, conv, watcher, "第一轮", runtimeModelResponse{chunks: []string{"回复一"}})
				h.runRootTurn(t, conv, watcher, "第二轮", runtimeModelResponse{chunks: []string{"回复二"}})
				h.compactContextWhenIdle(t, conv.ID)
				h.model.receive(t).reply <- runtimeModelResponse{chunks: []string{"摘要内容"}}
				collectUntil(t, watcher.Events, isTurnFinished)
				h.runRootTurn(t, conv, watcher, "第三轮", runtimeModelResponse{chunks: []string{"回复三"}})
				forked, err := h.rt.ForkConversation(t.Context(), &runtime.ForkConversationRequest{ConversationID: conv.ID})
				if err != nil {
					t.Fatal(err)
				}
				marker := h.readFirstLogItem(t, forked)
				if marker.Kind != defs.ItemSessionFork || marker.SessionFork.SourceConversationID != conv.ID {
					t.Fatalf("forked first log line = %+v, want a fork marker pointing at %s", marker, conv.ID)
				}
				if err := h.rt.DeleteConversation(t.Context(), &runtime.DeleteConversationRequest{ConversationID: conv.ID}); err != nil {
					t.Fatal(err)
				}
				// 重启后从存储打开，不沿用删除前的运行实例。
				h.stop(t)
				h = startTestRuntime(t, h.store, h.model)
				if _, err := h.rt.OpenConversation(t.Context(), &runtime.OpenConversationRequest{ConversationID: forked.ID}); err != nil {
					t.Fatal(err)
				}
				if items := h.listRootItems(t, forked); len(items) == 0 || int64(items[0].Ordinal) != marker.SessionFork.SourceEndOrdinal {
					t.Fatalf("forked items after deleting the source = %+v, want starting at %d", items, marker.SessionFork.SourceEndOrdinal)
				}
				forkedWatcher := h.subscribeSession(t, forked.ID, forked.RootSessionID)
				h.submit(t, forked.ID, "删除来源之后", "")
				request := h.model.receive(t)
				payload, _ := json.Marshal(request.body["messages"])
				if !strings.Contains(string(payload), "摘要内容") || !strings.Contains(string(payload), "删除来源之后") {
					t.Fatalf("forked request messages = %s, want the summary and the new input", payload)
				}
				request.reply <- runtimeModelResponse{chunks: []string{"好"}}
				collectUntil(t, forkedWatcher.Events, isTurnFinished)
			},
		},
		{
			name: "fork_before_first_child_turn",
			run: func(t *testing.T, h *runtimeHarness) {
				ctx := t.Context()
				source := h.create(t)
				watcher := h.subscribeSession(t, source.ID, source.RootSessionID)
				parentTurnID := h.runRootTurn(t, source, watcher, "父会话", runtimeModelResponse{chunks: []string{"回复"}})
				childSessionID, childTurnID := defs.NewSessionID(), defs.NewTurnID()
				if err := h.store.mutation.SetSession(ctx, defs.Session{
					ID: childSessionID, ConversationID: source.ID, AgentName: "assistant",
					ParentSessionID: source.RootSessionID, ParentTurnID: parentTurnID, ParentCallID: "spawn",
				}); err != nil {
					t.Fatal(err)
				}
				if _, err := h.store.mutation.AppendItems(ctx, source.ID, childSessionID,
					&defs.Item{ID: defs.NewItemID(), Kind: defs.ItemSessionFork, SessionFork: &defs.SessionFork{SourceSessionID: source.RootSessionID}},
					&defs.Item{ID: defs.NewItemID(), Kind: defs.ItemMessage, TurnID: childTurnID, Message: &defs.Message{}},
				); err != nil {
					t.Fatal(err)
				}
				if err := h.store.mutation.SetTurn(ctx, defs.Turn{
					ID: childTurnID, ConversationID: source.ID, SessionID: childSessionID,
					Status: defs.TurnStatusCompleted, ItemsRange: defs.TurnItemRange{FirstOrdinal: 2, LastOrdinal: 2},
				}); err != nil {
					t.Fatal(err)
				}
				forked, err := h.rt.ForkConversation(ctx, &runtime.ForkConversationRequest{
					ConversationID: source.ID, SourceSessionID: childSessionID, BeforeTurnID: childTurnID,
				})
				if err != nil || forked.ForkedFromID != source.ID {
					t.Fatalf("ForkConversation() = %+v, %v", forked, err)
				}
				if items := h.listRootItems(t, forked); len(items) != 0 || h.isConversationListed(t, forked.ID, false) {
					t.Fatalf("forked Items = %+v; want an unsaved conversation without history", items)
				}
			},
		},

		{
			// 还没保存的新对话和临时对话不在共用库里，分叉、归档、删除都按对话不存在处理，实例不受影响。
			name: "unsaved_conversations_rejected",
			run: func(t *testing.T, h *runtimeHarness) {
				for _, isEphemeral := range []bool{false, true} {
					conv, err := h.rt.CreateConversation(t.Context(), &runtime.CreateConversationRequest{
						AgentName: "assistant",
						Ephemeral: isEphemeral,
					})
					if err != nil {
						t.Fatal(err)
					}
					if _, err := h.rt.ForkConversation(t.Context(), &runtime.ForkConversationRequest{ConversationID: conv.ID}); !errors.Is(err, runtime.ErrConversationNotFound) {
						t.Fatalf("ForkConversation(ephemeral=%v) error = %v, want %v", isEphemeral, err, runtime.ErrConversationNotFound)
					}
					if _, err := h.rt.SetConversationArchived(t.Context(), &runtime.SetConversationArchivedRequest{
						ConversationID: conv.ID,
						Archived:       true,
					}); !errors.Is(err, runtime.ErrConversationNotFound) {
						t.Fatalf("SetConversationArchived(ephemeral=%v) error = %v, want %v", isEphemeral, err, runtime.ErrConversationNotFound)
					}
					if err := h.rt.DeleteConversation(t.Context(), &runtime.DeleteConversationRequest{ConversationID: conv.ID}); !errors.Is(err, runtime.ErrConversationNotFound) {
						t.Fatalf("DeleteConversation(ephemeral=%v) error = %v, want %v", isEphemeral, err, runtime.ErrConversationNotFound)
					}
					if isOpen, err := h.rt.IsConversationOpen(t.Context(), &runtime.GetConversationRequest{ConversationID: conv.ID}); err != nil || !isOpen {
						t.Fatalf("IsConversationOpen(ephemeral=%v) = %v, %v; want still open", isEphemeral, isOpen, err)
					}
					if h.isConversationListed(t, conv.ID, true) {
						t.Fatalf("unsaved conversation (ephemeral=%v) is in the archived list", isEphemeral)
					}
				}
			},
		},
	}
	// 2. 执行分叉、模型切换、归档和删除，检查复制历史、持久记录、订阅关闭及来源删除后的续聊。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.run(t, startTestRuntime(t, openRuntimeStore(t), newRuntimeModel(t)))
		})
	}
}

// runRootTurn 运行一轮输入和指定回复，等待结束后返回 TurnID。
func (h *runtimeHarness) runRootTurn(t *testing.T, conv defs.Conversation, watcher *runtime.SessionSubscription, text string, response runtimeModelResponse) defs.TurnID {
	t.Helper()
	// 1. 提交输入并让模型按指定内容回复。
	h.submit(t, conv.ID, text, "")
	h.model.receive(t).reply <- response
	// 2. 等待根 Session 的 Turn 结束；此时终态和消息数已保存，返回 TurnID。
	events := collectUntil(t, watcher.Events, isTurnFinished)
	return getSessionEvent(events[len(events)-1]).(*session.SessionTurnFinished).TurnID
}

// listRootItems 正序读取根 Session 的一页日志。
func (h *runtimeHarness) listRootItems(t *testing.T, conv defs.Conversation) []dao.LoggedItem {
	t.Helper()
	// 1. 正序查询根 Session 最多 100 条日志，失败时结束测试，成功时返回本页 Item。
	page, err := h.rt.ListItems(t.Context(), &runtime.ListItemsRequest{
		ConversationID: conv.ID,
		SessionID:      conv.RootSessionID,
		Order:          storage.DirectionAsc,
		Limit:          100,
	})
	if err != nil {
		t.Fatal(err)
	}
	return page.Items
}

// listRootTurnIDs 按开始顺序返回根 Session 的 TurnID。
func (h *runtimeHarness) listRootTurnIDs(t *testing.T, conv defs.Conversation) []defs.TurnID {
	t.Helper()
	// 1. 按正序查询最多 100 条 Turn。
	page, err := h.rt.ListTurns(t.Context(), &runtime.ListTurnsRequest{
		ConversationID: conv.ID,
		SessionID:      conv.RootSessionID,
		Order:          storage.Order{Direction: storage.DirectionAsc},
		Limit:          100,
	})
	if err != nil {
		t.Fatal(err)
	}
	// 2. 提取各条 Turn 的 ID。
	turnIDs := make([]defs.TurnID, 0, len(page.Items))
	for _, turn := range page.Items {
		turnIDs = append(turnIDs, turn.ID)
	}
	return turnIDs
}

// isConversationListed 指定对话是否在对应归档状态的列表中？
func (h *runtimeHarness) isConversationListed(t *testing.T, id defs.ConversationID, archived bool) bool {
	t.Helper()
	// 1. 读取指定归档状态的前 100 条对话并查找 ID。
	page, err := h.rt.ListConversations(t.Context(), &dao.ListConversationsRequest{
		Order:    storage.Order{Direction: storage.DirectionAsc},
		Limit:    100,
		Archived: archived,
	})
	if err != nil {
		t.Fatal(err)
	}
	return slices.ContainsFunc(page.Items, func(entry dao.ConversationListEntry) bool { return entry.Conversation.ID == id })
}

// requireListed 检查对话只出现在指定归档状态的列表中。
func (h *runtimeHarness) requireListed(t *testing.T, id defs.ConversationID, archived bool) {
	t.Helper()
	// 1. 分别查询指定状态和相反状态，不符合则结束测试。
	if !h.isConversationListed(t, id, archived) || h.isConversationListed(t, id, !archived) {
		t.Fatalf("conversation %s listed as archived = %v, %v; want only archived = %v",
			id, h.isConversationListed(t, id, true), h.isConversationListed(t, id, false), archived)
	}
}

// countMetadataLines 返回对话 metadata.jsonl 的行数。
func (h *runtimeHarness) countMetadataLines(t *testing.T, id defs.ConversationID) int {
	t.Helper()
	// 1. 读取 metadata 文件并统计换行符。
	data, err := os.ReadFile(filepath.Join(h.store.root, "conversations", string(id), "metadata.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(data), "\n")
}

// readFirstLogItem 直接读取根日志首行，包含 DAO 隐藏的分叉标记。
func (h *runtimeHarness) readFirstLogItem(t *testing.T, conv defs.Conversation) *defs.Item {
	t.Helper()
	// 1. 从日志存储读取首条记录。
	page, err := h.store.opt.Logs.List(t.Context(), storage.ListLogEntriesRequest{
		Path:     storage.StreamPath(conv.ID),
		StreamID: storage.StreamID(conv.RootSessionID),
		Order:    storage.DirectionAsc,
		Limit:    1,
	})
	if err != nil || len(page.Items) == 0 {
		t.Fatalf("first log line = %+v, %v", page.Items, err)
	}
	// 2. 解析 Item 并返回，读取或解析失败则结束测试。
	var item defs.Item
	if err := json.Unmarshal(page.Items[0].Payload, &item); err != nil {
		t.Fatal(err)
	}
	return &item
}

// terminalFixture 是 TestRuntimeTerminals 每个场景的运行环境：带 local Executor 的测试 Runtime 和一个终端订阅。
type terminalFixture struct {
	h            *runtimeHarness
	executor     executor.Executor
	subscription *runtime.TerminalsSubscription
}

// TestRuntimeTerminals 检查 Runtime 持有的交互终端：登记所属对话、发布完整列表、影响空闲判断、随对话删除和 Run 结束。
func TestRuntimeTerminals(t *testing.T) {
	// 1. 列出打开、退出、空闲、删除对话、取消打开、查询、订阅关闭和 Run 结束场景。
	tests := []struct {
		name string
		run  func(t *testing.T, f *terminalFixture)
	}{
		{
			name: "browser_session",
			run: func(t *testing.T, f *terminalFixture) {
				// 1. 分别为对话和通用终端启动独立的登录 shell。
				conv := f.h.create(t)
				for _, id := range []defs.ConversationID{conv.ID, ""} {
					environment := []string{"SHELL=/bin/bash", "HOME=" + t.TempDir(), "PATH=/usr/bin:/bin"}
					command := `printf 'browser=<%s>\n' "$AGENT_BROWSER_SESSION"` + "\n"
					if goruntime.GOOS == "windows" {
						environment = os.Environ()
						command = `Write-Output ('browser=' + '<' + $env:AGENT_BROWSER_SESSION + '>')` + "\r"
					}
					opened, err := f.h.rt.OpenTerminal(t.Context(), &runtime.OpenTerminalRequest{ConversationID: id, Environment: environment})
					if err != nil {
						t.Fatal(err)
					}
					// 2. 读取展开后的环境变量，排除输入回显。
					if _, err := opened.Terminal.WriteInput(t.Context(), command); err != nil {
						t.Fatal(err)
					}
					want := "browser=<" + id.GetBrowserSessionName() + ">"
					var text string
					var cursor uint64
					for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline) && !strings.Contains(text, want); {
						output, err := opened.Terminal.ReadOutput(t.Context(), cursor, 200*time.Millisecond)
						if err != nil {
							t.Fatal(err)
						}
						text += output.Text
						cursor = output.NextCursor
					}
					if !strings.Contains(text, want) {
						t.Fatalf("terminal output = %q, want %q", text, want)
					}
				}
			},
		}, {
			name: "open_is_listed_with_conversation",
			run: func(t *testing.T, f *terminalFixture) {
				if f.subscription.Initial == nil || len(f.subscription.Initial) != 0 {
					t.Fatalf("initial terminals = %#v, want an empty list", f.subscription.Initial)
				}
				conv := f.h.create(t)
				withConversation := f.open(t, conv.ID)
				withoutConversation := f.open(t, "")
				info := withConversation.Terminal.GetInfo()
				if withConversation.ExecutorID != defs.LocalExecutorID || withConversation.Directory != f.executor.GetDefinition().WorkspaceDirectory ||
					info.EnvironmentID != defs.LocalExecutorID || info.Directory != f.executor.GetDefinition().WorkspaceDirectory || info.Rows != 30 || info.Cols != 100 {
					t.Fatalf("opened = %+v, info = %+v; want the local executor, its directory and a 30x100 terminal", withConversation, info)
				}
				ids := []string{info.ID, withoutConversation.Terminal.GetInfo().ID}
				listed := waitRunningTerminals(t, f.subscription.Events, ids)
				if listed[0].ConversationID != conv.ID || listed[1].ConversationID != "" ||
					listed[0].Info.Status != terminal.TerminalStatusRunning || listed[1].Info.Status != terminal.TerminalStatusRunning {
					t.Fatalf("listed terminals = %+v, want running terminals of %q and of no conversation", listed, conv.ID)
				}
				late, err := f.h.rt.SubscribeTerminals(t.Context())
				if err != nil || !slices.Equal(getRunningTerminalIDs(late.Initial), ids) || late.Initial[0].ConversationID != conv.ID {
					t.Fatalf("late subscription = %+v, %v; want the same two terminals", late, err)
				}
			},
		},
		{
			name: "open_and_exit_publish_full_list",
			run: func(t *testing.T, f *terminalFixture) {
				first := f.open(t, "")
				firstID := first.Terminal.GetInfo().ID
				waitRunningTerminals(t, f.subscription.Events, []string{firstID})
				second := f.open(t, "")
				secondID := second.Terminal.GetInfo().ID
				waitRunningTerminals(t, f.subscription.Events, []string{firstID, secondID})
				if _, err := first.Terminal.WriteInput(t.Context(), terminalTestInput("exit")); err != nil {
					t.Fatal(err)
				}
				waitRunningTerminals(t, f.subscription.Events, []string{secondID})
			},
		},
		{
			name: "is_idle_counts_terminals",
			run: func(t *testing.T, f *terminalFixture) {
				requireIdle := func(want bool) {
					t.Helper()
					if got, err := f.h.rt.IsIdle(t.Context()); err != nil || got != want {
						t.Fatalf("IsIdle() = %v, %v, want %v", got, err, want)
					}
				}
				requireIdle(true)
				opened := f.open(t, "")
				requireIdle(false)
				if _, err := opened.Terminal.Stop(t.Context()); err != nil {
					t.Fatal(err)
				}
				requireIdle(true)
			},
		},
		{
			name: "deferred_reload_keeps_interactive_terminal",
			run: func(t *testing.T, f *terminalFixture) {
				conv := f.h.create(t)
				statuses := f.h.subscribeConversation(t, conv.ID)
				opened := f.open(t, conv.ID)
				f.h.submit(t, conv.ID, "work during reload", "")
				request := f.h.model.receive(t)
				definitions := newTestRuntimeOpt(f.h.store, f.h.model).Definitions
				definitions.Executors = executor.NewConfigExecutorProvider([]executor.Executor{f.executor})
				result := f.h.setDefinitionsRequest(t, definitions)
				if !slices.Equal(result.PendingConversationIDs, []defs.ConversationID{conv.ID}) {
					t.Fatalf("pending = %v", result.PendingConversationIDs)
				}
				request.reply <- runtimeModelResponse{chunks: []string{"completed"}}
				collectUntil(t, statuses.Events, isTurnCompletedInfo)
				waitEventsClosed(t, statuses.Events)
				if info := opened.Terminal.GetInfo(); info.Status != terminal.TerminalStatusRunning {
					t.Fatalf("interactive terminal after reload = %+v", info)
				}
				if _, err := opened.Terminal.WriteInput(t.Context(), terminalTestInput("echo still-running")); err != nil {
					t.Fatalf("write after reload: %v", err)
				}
			},
		},
		{
			name: "delete_conversation_stops_terminals",
			run: func(t *testing.T, f *terminalFixture) {
				deleted, kept := f.createSavedConversation(t), f.createSavedConversation(t)
				deletedTerminal, keptTerminal := f.open(t, deleted.ID), f.open(t, kept.ID)
				keptID := keptTerminal.Terminal.GetInfo().ID
				waitRunningTerminals(t, f.subscription.Events, []string{deletedTerminal.Terminal.GetInfo().ID, keptID})
				if err := f.h.rt.DeleteConversation(t.Context(), &runtime.DeleteConversationRequest{ConversationID: deleted.ID}); err != nil {
					t.Fatal(err)
				}
				listed := waitRunningTerminals(t, f.subscription.Events, []string{keptID})
				if listed[0].ConversationID != kept.ID {
					t.Fatalf("listed terminals = %+v, want only the terminal of %q", listed, kept.ID)
				}
				if info := deletedTerminal.Terminal.GetInfo(); info.Status == terminal.TerminalStatusRunning || info.StopReason != terminal.TerminalStoppedByRequest {
					t.Fatalf("deleted conversation terminal = %+v, want stopped", info)
				}
				if info := keptTerminal.Terminal.GetInfo(); info.Status != terminal.TerminalStatusRunning {
					t.Fatalf("other conversation terminal = %+v, want still running", info)
				}
			},
		},
		{
			name: "cancelled_open_registers_and_delete_stops_late_open",
			run: func(t *testing.T, f *terminalFixture) {
				conv := f.createSavedConversation(t)
				startup := make(chan chan struct{})
				definitions := newTestRuntimeOpt(f.h.store, f.h.model).Definitions
				definitions.Executors = executor.NewConfigExecutorProvider([]executor.Executor{&gatedTerminalExecutor{f.executor, t.Context(), startup}})
				f.h.setDefinitionsRequest(t, definitions)
				type openResult struct {
					opened *runtime.OpenedTerminal
					err    error
				}
				start := func(ctx context.Context) (<-chan openResult, chan struct{}) {
					result := make(chan openResult, 1)
					go func() {
						opened, err := f.h.rt.OpenTerminal(ctx, &runtime.OpenTerminalRequest{ConversationID: conv.ID})
						result <- openResult{opened, err}
					}()
					select {
					case resume := <-startup:
						return result, resume
					case result := <-result:
						t.Fatalf("OpenTerminal returned before startup: %v", result.err)
					case <-time.After(5 * time.Second):
						t.Fatal("terminal startup was not reached")
					}
					return nil, nil
				}
				// 1. 调用方取消后仍登记已接收的终端，且列表带对话 ID。
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				result, resume := start(ctx)
				cancel()
				if got := <-result; !errors.Is(got.err, context.Canceled) {
					t.Fatalf("OpenTerminal() = %+v, want canceled", got)
				}
				close(resume)
				listed := collectUntil(t, f.subscription.Events, func(list []runtime.RunningTerminal) bool { return len(list) == 1 })
				running := listed[len(listed)-1][0]
				if running.ConversationID != conv.ID {
					t.Fatalf("terminal = %+v, want conversation %q", running, conv.ID)
				}
				// 2. 第二个终端在删除后才完成启动，打开失败，两个终端都停止。
				result, resume = start(t.Context())
				if err := f.h.rt.DeleteConversation(t.Context(), &runtime.DeleteConversationRequest{ConversationID: conv.ID}); err != nil {
					t.Fatal(err)
				}
				waitRunningTerminals(t, f.subscription.Events, []string{})
				close(resume)
				if got := <-result; !errors.Is(got.err, runtime.ErrConversationNotFound) || got.opened != nil {
					t.Fatalf("late OpenTerminal() = %+v, want conversation not found", got)
				}
				if idle, err := f.h.rt.IsIdle(t.Context()); err != nil || !idle {
					t.Fatalf("IsIdle() = %v, %v, want true after both terminals stop", idle, err)
				}
			},
		},
		{
			name: "get_unknown_terminal",
			run: func(t *testing.T, f *terminalFixture) {
				if _, err := f.h.rt.GetTerminal(t.Context(), "cmd_missing"); !errors.Is(err, terminal.ErrTerminalNotFound) {
					t.Fatalf("GetTerminal(unknown) error = %v, want %v", err, terminal.ErrTerminalNotFound)
				}
			},
		},
		{
			name: "get_finished_terminal",
			run: func(t *testing.T, f *terminalFixture) {
				opened := f.open(t, "")
				id := opened.Terminal.GetInfo().ID
				if got, err := f.h.rt.GetTerminal(t.Context(), id); err != nil || got.GetInfo().ID != id {
					t.Fatalf("GetTerminal(running) = %v, %v, want terminal %s", got, err, id)
				}
				if _, err := opened.Terminal.Stop(t.Context()); err != nil {
					t.Fatal(err)
				}
				if got, err := f.h.rt.GetTerminal(t.Context(), id); err != nil || got.GetInfo().Status == terminal.TerminalStatusRunning {
					t.Fatalf("GetTerminal(finished) = %v, %v, want the finished terminal", got, err)
				}
			},
		},
		{
			name: "open_rejects_unknown_executor",
			run: func(t *testing.T, f *terminalFixture) {
				_, err := f.h.rt.OpenTerminal(t.Context(), &runtime.OpenTerminalRequest{ExecutorID: "gone"})
				if !errors.Is(err, conversation.ErrInvalidExecutorSettings) {
					t.Fatalf("OpenTerminal(unknown executor) error = %v, want %v", err, conversation.ErrInvalidExecutorSettings)
				}
			},
		},
		{
			name: "subscription_close_reasons",
			run: func(t *testing.T, f *terminalFixture) {
				ctx, cancel := context.WithCancel(t.Context())
				cancelled, err := f.h.rt.SubscribeTerminals(ctx)
				if err != nil {
					t.Fatal(err)
				}
				cancel()
				waitEventsClosed(t, cancelled.Events)
				if reason := cancelled.GetCloseReason(); !errors.Is(reason, context.Canceled) {
					t.Fatalf("close reason after cancel = %v, want %v", reason, context.Canceled)
				}
				f.h.stop(t)
				waitEventsClosed(t, f.subscription.Events)
				if reason := f.subscription.GetCloseReason(); !errors.Is(reason, runtime.ErrRuntimeStopped) {
					t.Fatalf("close reason after stop = %v, want %v", reason, runtime.ErrRuntimeStopped)
				}
				if _, err := f.h.rt.SubscribeTerminals(t.Context()); !errors.Is(err, runtime.ErrRuntimeStopped) {
					t.Fatalf("SubscribeTerminals() after stop error = %v, want %v", err, runtime.ErrRuntimeStopped)
				}
				if _, err := f.h.rt.OpenTerminal(t.Context(), &runtime.OpenTerminalRequest{}); !errors.Is(err, runtime.ErrRuntimeStopped) {
					t.Fatalf("OpenTerminal() after stop error = %v, want %v", err, runtime.ErrRuntimeStopped)
				}
			},
		},
		{
			name: "run_waits_for_terminals",
			run: func(t *testing.T, f *terminalFixture) {
				opened := f.open(t, "")
				shellPID := readShellPID(t, opened.Terminal)
				if err := f.h.stop(t); !errors.Is(err, context.Canceled) {
					t.Fatalf("Run() error = %v, want %v", err, context.Canceled)
				}
				if info := opened.Terminal.GetInfo(); info.Status == terminal.TerminalStatusRunning || info.StopReason != terminal.TerminalStoppedByManager {
					t.Fatalf("terminal after Run = %+v, want stopped by the manager", info)
				}
				if testprocess.IsAlive(shellPID) {
					t.Fatalf("shell process %d is still alive after Run returned", shellPID)
				}
			},
		},
	}
	// 2. 每个场景用独立的 Runtime 和 local Executor，订阅终端后运行。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("SHELL", "/bin/bash")
			store, model := openRuntimeStore(t), newRuntimeModel(t)
			local := newLocalExecutor(t, defs.LocalExecutorID)
			h := startTestRuntimeWithOpt(t, store, model, newExecutorRuntimeOpt(store, model, local))
			subscription, err := h.rt.SubscribeTerminals(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			tt.run(t, &terminalFixture{h: h, executor: local, subscription: subscription})
		})
	}
}

// gatedTerminalExecutor 把终端启动暂停到测试明确放行。
type gatedTerminalExecutor struct {
	executor.Executor
	ctx     context.Context
	startup chan chan struct{}
}

// NewWorkspace 打开真实工作区，并让测试控制进程何时启动。
func (e *gatedTerminalExecutor) NewWorkspace(ctx context.Context, request *executor.NewWorkspaceRequest) (workspace.Workspace, error) {
	w, err := e.Executor.NewWorkspace(ctx, request)
	if err != nil {
		return nil, err
	}
	return &gatedTerminalWorkspace{w, e.ctx, e.startup}, nil
}

// gatedTerminalWorkspace 在启动真实进程前等待测试放行。
type gatedTerminalWorkspace struct {
	workspace.Workspace
	ctx     context.Context
	startup chan chan struct{}
}

// StartProcess 通知测试已到达启动步骤，放行后启动进程；测试退出时取消等待。
func (w *gatedTerminalWorkspace) StartProcess(ctx context.Context, request *workspace.ProcessRequest) (workspace.Process, error) {
	resume := make(chan struct{})
	select {
	case w.startup <- resume:
	case <-w.ctx.Done():
		return nil, w.ctx.Err()
	}
	select {
	case <-resume:
	case <-w.ctx.Done():
		return nil, w.ctx.Err()
	}
	return w.Workspace.StartProcess(ctx, request)
}

// open 在 local Executor 上打开一个 30x100 的终端，所属对话为空时不指定对话。
func (f *terminalFixture) open(t *testing.T, conversationID defs.ConversationID) *runtime.OpenedTerminal {
	t.Helper()
	// 1. 请求打开终端，失败则结束测试。
	opened, err := f.h.rt.OpenTerminal(t.Context(), &runtime.OpenTerminalRequest{ConversationID: conversationID, Rows: 30, Cols: 100})
	if err != nil {
		t.Fatal(err)
	}
	return opened
}

// createSavedConversation 创建对话并跑完第一轮，让它保存进共用库、可以被删除。
func (f *terminalFixture) createSavedConversation(t *testing.T) defs.Conversation {
	t.Helper()
	// 1. 创建对话，提交一条输入并等回复结束。
	conv := f.h.create(t)
	watcher := f.h.subscribeSession(t, conv.ID, conv.RootSessionID)
	f.h.runRootTurn(t, conv, watcher, "保存对话", runtimeModelResponse{chunks: []string{"好的"}})
	return conv
}

// getRunningTerminalIDs 按列表顺序取出终端编号。
func getRunningTerminalIDs(running []runtime.RunningTerminal) []string {
	// 1. 逐个取出 Info 里的编号，空列表得到空切片。
	ids := make([]string, 0, len(running))
	for _, item := range running {
		ids = append(ids, item.Info.ID)
	}
	return ids
}

// waitRunningTerminals 等待完整的运行中终端列表与预期编号一致，返回这份列表。
func waitRunningTerminals(t *testing.T, events <-chan []runtime.RunningTerminal, want []string) []runtime.RunningTerminal {
	t.Helper()
	// 1. 读取到预期列表或超时。
	listed := collectUntil(t, events, func(running []runtime.RunningTerminal) bool {
		return slices.Equal(getRunningTerminalIDs(running), want)
	})
	return listed[len(listed)-1]
}

// runtimeSleepToolArgs 构造运行一段时间的本机命令，可在等待前报告进程号。
func runtimeSleepToolArgs(seconds, waitSeconds int, printPID bool) string {
	// 1. 用平台 Shell 等待，报告进程号时不派生额外的进程。
	command := fmt.Sprintf("sleep %d", seconds)
	if printPID {
		command = "echo $$; exec " + command
	}
	if goruntime.GOOS == "windows" {
		command = fmt.Sprintf("Start-Sleep -Seconds %d", seconds)
		if printPID {
			command = "Write-Output $PID; " + command
		}
	}
	return fmt.Sprintf(`{"command":%q,"wait_seconds":%d}`, command, waitSeconds)
}

// terminalTestInput 添加目标终端的回车键。
func terminalTestInput(line string) string {
	if goruntime.GOOS == "windows" {
		return line + "\r"
	}
	return line + "\n"
}

// readShellPID 让终端里的 shell 打印自己的进程号并读出来。
func readShellPID(t *testing.T, command terminal.Terminal) int {
	t.Helper()
	// 1. 写入打印命令，轮询输出直到出现进程号；命令行回显里的 $$ 不匹配。
	line := "echo shell_pid=$$"
	if goruntime.GOOS == "windows" {
		line = `Write-Output ('shell_pid=' + $PID)`
	}
	if _, err := command.WriteInput(t.Context(), terminalTestInput(line)); err != nil {
		t.Fatal(err)
	}
	pattern := regexp.MustCompile(`shell_pid=(\d+)`)
	var text string
	var cursor uint64
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		output, err := command.ReadOutput(t.Context(), cursor, 200*time.Millisecond)
		if err != nil {
			t.Fatal(err)
		}
		text += output.Text
		cursor = output.NextCursor
		if match := pattern.FindStringSubmatch(text); match != nil {
			shellPID, err := strconv.Atoi(match[1])
			if err != nil {
				t.Fatal(err)
			}
			return shellPID
		}
	}
	t.Fatalf("shell did not print its pid, output = %q", text)
	return 0
}

// TestRuntimeCallerConversationID 检查调用方指定的对话 ID 用于新建和分叉的对话，并最先交给 ExecutorProvider。
func TestRuntimeCallerConversationID(t *testing.T) {
	// 1. 列出新建、分叉、没有轮次可复制的分叉和 Provider 收到的 ID 场景。
	tests := []struct {
		name string
		run  func(t *testing.T, h *runtimeHarness, provider *recordingExecutorProvider)
	}{
		{
			name: "create_uses_given_id",
			run: func(t *testing.T, h *runtimeHarness, _ *recordingExecutorProvider) {
				const id = defs.ConversationID("caller-create")
				conv, err := h.rt.CreateConversation(t.Context(), &runtime.CreateConversationRequest{ConversationID: id, AgentName: "assistant"})
				if err != nil || conv.ID != id {
					t.Fatalf("CreateConversation() = %+v, %v; want ID %s", conv, err, id)
				}
			},
		},
		{
			name: "create_generates_id_when_empty",
			run: func(t *testing.T, h *runtimeHarness, _ *recordingExecutorProvider) {
				first, second := h.create(t), h.create(t)
				if first.ID == "" || second.ID == "" || first.ID == second.ID {
					t.Fatalf("generated IDs = %q, %q; want two distinct non-empty IDs", first.ID, second.ID)
				}
			},
		},
		{
			name: "fork_uses_given_id",
			run: func(t *testing.T, h *runtimeHarness, _ *recordingExecutorProvider) {
				const id = defs.ConversationID("caller-fork")
				source := h.create(t)
				h.completeRound(t, source, "你好", 2)
				forked, err := h.rt.ForkConversation(t.Context(), &runtime.ForkConversationRequest{ConversationID: source.ID, ForkedConversationID: id})
				if err != nil || forked.ID != id || forked.ForkedFromID != source.ID {
					t.Fatalf("ForkConversation() = %+v, %v; want ID %s forked from %s", forked, err, id, source.ID)
				}
			},
		},
		{
			name: "fork_without_turns_uses_given_id",
			run: func(t *testing.T, h *runtimeHarness, _ *recordingExecutorProvider) {
				const id = defs.ConversationID("caller-fork-empty")
				source := h.create(t)
				watcher := h.subscribeSession(t, source.ID, source.RootSessionID)
				first := h.runRootTurn(t, source, watcher, "第一轮", runtimeModelResponse{chunks: []string{"回复一"}})
				forked, err := h.rt.ForkConversation(t.Context(), &runtime.ForkConversationRequest{ConversationID: source.ID, BeforeTurnID: first, ForkedConversationID: id})
				if err != nil || forked.ID != id {
					t.Fatalf("ForkConversation() = %+v, %v; want ID %s", forked, err, id)
				}
			},
		},
		{
			name: "provider_sees_given_id",
			run: func(t *testing.T, h *runtimeHarness, provider *recordingExecutorProvider) {
				const id = defs.ConversationID("caller-provider")
				if _, err := h.rt.CreateConversation(t.Context(), &runtime.CreateConversationRequest{ConversationID: id, AgentName: "assistant"}); err != nil {
					t.Fatal(err)
				}
				if got := provider.conversationIDs.Keys(); !slices.Equal(got, []defs.ConversationID{id}) {
					t.Fatalf("provider conversation IDs = %v, want %s", got, id)
				}
			},
		},
	}
	// 2. 每个场景用带记录型 Provider 的 Runtime 执行。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store, model := openRuntimeStore(t), newRuntimeModel(t)
			provider := &recordingExecutorProvider{newExecutors: func(defs.ConversationID) []executor.Executor { return nil }}
			opt := newTestRuntimeOpt(store, model)
			opt.Definitions.Executors = provider
			tt.run(t, startTestRuntimeWithOpt(t, store, model, opt), provider)
		})
	}
}

// savedIdleFixture 是一个已保存、没有订阅者的对话，以及它的订阅和 Runtime。
type savedIdleFixture struct {
	h    *runtimeHarness
	conv defs.Conversation
	// unsubscribe 一次取消对话和根 Session 的订阅。
	unsubscribe context.CancelFunc
	infos       *runtime.ConversationSubscription
	watcher     *runtime.SessionSubscription
}

// subscribe 重新登记对话和根 Session 订阅，之后用 unsubscribe 取消。
func (f *savedIdleFixture) subscribe(t *testing.T) {
	t.Helper()
	// 1. 用同一个可取消的 ctx 登记两个订阅。
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	infos, err := f.h.rt.SubscribeConversation(ctx, &runtime.SubscribeConversationRequest{ConversationID: f.conv.ID})
	if err != nil {
		t.Fatal(err)
	}
	watcher, err := f.h.rt.SubscribeSession(ctx, &runtime.SubscribeSessionRequest{ConversationID: f.conv.ID, SessionID: f.conv.RootSessionID})
	if err != nil {
		t.Fatal(err)
	}
	f.unsubscribe, f.infos, f.watcher = cancel, infos, watcher
}

// isOpen 对话是否有运行实例？
func (f *savedIdleFixture) isOpen(t *testing.T) bool {
	t.Helper()
	// 1. 查询运行表。
	isOpen, err := f.h.rt.IsConversationOpen(t.Context(), &runtime.GetConversationRequest{ConversationID: f.conv.ID})
	if err != nil {
		t.Fatal(err)
	}
	return isOpen
}

// waitClosed 等待对话的运行实例退出。
func (f *savedIdleFixture) waitClosed(t *testing.T) {
	t.Helper()
	// 1. 在 5 秒内轮询运行表，超时则结束测试。
	deadline := time.Now().Add(5 * time.Second)
	for f.isOpen(t) {
		if time.Now().After(deadline) {
			t.Fatal("conversation is still open after the saved idle timeout")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// requireStaysOpen 等过几倍空闲时长后检查对话仍然打开。
func (f *savedIdleFixture) requireStaysOpen(t *testing.T, idleTimeout time.Duration) {
	t.Helper()
	// 1. 没有可等待的事件，只能等过几个空闲时长再看。
	time.Sleep(5 * idleTimeout)
	if !f.isOpen(t) {
		t.Fatal("conversation was stopped, want it to stay open")
	}
}

// TestRuntimeSavedConversationIdleStop 检查已保存对话空闲到时只停止运行实例，有人使用时保持打开。
func TestRuntimeSavedConversationIdleStop(t *testing.T) {
	// 1. 列出各种使用状态下到期后的表现。
	const idleTimeout = 50 * time.Millisecond
	tests := []struct {
		name string
		// ephemeral 为 true 时建临时对话，它的丢弃时长也用 idleTimeout。
		ephemeral bool
		// executors 非 nil 时替换默认的 local 列表。
		executors func(t *testing.T) []executor.Executor
		// request 是创建对话时附带的 Executor 选择。
		request     runtime.CreateConversationRequest
		idleTimeout time.Duration
		run         func(t *testing.T, f *savedIdleFixture)
	}{
		{
			name:        "without_executors_stays_open",
			idleTimeout: idleTimeout,
			request:     runtime.CreateConversationRequest{WithoutExecutors: true},
			run: func(t *testing.T, f *savedIdleFixture) {
				f.unsubscribe()
				f.requireStaysOpen(t, idleTimeout)
			},
		},
		{
			name:        "virtual_default_executor_stays_open",
			idleTimeout: idleTimeout,
			executors: func(t *testing.T) []executor.Executor {
				return append(newLocalExecutors(t), newVirtualExecutor("sandbox", "沙箱", "/workspace"))
			},
			request: runtime.CreateConversationRequest{ExecutorSettings: defs.ExecutorSettings{DefaultExecutorID: "sandbox"}},
			run: func(t *testing.T, f *savedIdleFixture) {
				f.unsubscribe()
				f.requireStaysOpen(t, idleTimeout)
			},
		},
		{
			name:        "local_default_with_builtin_virtual_still_stops",
			idleTimeout: idleTimeout,
			executors: func(t *testing.T) []executor.Executor {
				return append(newLocalExecutors(t), newVirtualExecutor("openvaala", "内置沙箱", "/workspace"))
			},
			run: func(t *testing.T, f *savedIdleFixture) {
				f.unsubscribe()
				f.waitClosed(t)
			},
		},
		{
			name:        "stops_after_idle_timeout",
			idleTimeout: idleTimeout,
			run: func(t *testing.T, f *savedIdleFixture) {
				f.unsubscribe()
				f.waitClosed(t)
				got, err := f.h.rt.GetConversation(t.Context(), &runtime.GetConversationRequest{ConversationID: f.conv.ID})
				if err != nil || got.ID != f.conv.ID {
					t.Fatalf("GetConversation() = %+v, %v; want the saved record", got, err)
				}
				page, err := f.h.rt.ListItems(t.Context(), &runtime.ListItemsRequest{ConversationID: f.conv.ID, SessionID: f.conv.RootSessionID, Limit: 10})
				if err != nil || len(page.Items) != 2 {
					t.Fatalf("ListItems() = %d items, %v; want the two items of the first turn", len(page.Items), err)
				}
			},
		},
		{
			name:        "reopen_continues_conversation",
			idleTimeout: idleTimeout,
			run: func(t *testing.T, f *savedIdleFixture) {
				f.unsubscribe()
				f.waitClosed(t)
				if _, err := f.h.rt.OpenConversation(t.Context(), &runtime.OpenConversationRequest{ConversationID: f.conv.ID}); err != nil {
					t.Fatal(err)
				}
				f.subscribe(t)
				f.h.runRootTurn(t, f.conv, f.watcher, "继续", runtimeModelResponse{chunks: []string{"接着"}})
			},
		},
		{
			name:        "subscriber_keeps_conversation_open",
			idleTimeout: idleTimeout,
			run: func(t *testing.T, f *savedIdleFixture) {
				f.requireStaysOpen(t, idleTimeout)
			},
		},
		{
			name:        "running_turn_keeps_conversation_open",
			idleTimeout: idleTimeout,
			run: func(t *testing.T, f *savedIdleFixture) {
				f.h.submit(t, f.conv.ID, "慢慢想", "")
				request := f.h.model.receive(t)
				collectUntil(t, f.infos.Events, func(info runtime.SessionRuntimeInfo) bool { return info.State == session.SessionStateRunning })
				f.unsubscribe()
				f.requireStaysOpen(t, idleTimeout)
				request.reply <- runtimeModelResponse{chunks: []string{"想好了"}}
				f.waitClosed(t)
			},
		},
		{
			name:        "running_subagent_keeps_conversation_open",
			idleTimeout: idleTimeout,
			run: func(t *testing.T, f *savedIdleFixture) {
				f.h.submit(t, f.conv.ID, "委派", "")
				f.h.model.receive(t).reply <- runtimeModelResponse{calls: []llmkit.ToolCall{{
					ID:        "spawn",
					Name:      "spawn_agent",
					Arguments: `{"task_name":"review","message":"check"}`,
				}}}
				root, child := f.h.model.receiveRootAndTask(t, "review")
				root.reply <- runtimeModelResponse{chunks: []string{"已委派"}}
				collectUntil(t, f.watcher.Events, isTurnFinished)
				collectUntil(t, f.infos.Events, func(info runtime.SessionRuntimeInfo) bool {
					return info.Session.ParentSessionID == f.conv.RootSessionID && info.State == session.SessionStateRunning
				})
				f.unsubscribe()
				f.requireStaysOpen(t, idleTimeout)
				// 子任务向根会话汇报期间保持订阅，收到汇总完成后再检查空闲退出。
				f.subscribe(t)
				child.reply <- runtimeModelResponse{chunks: []string{"子任务完成"}}
				f.h.model.receive(t).reply <- runtimeModelResponse{chunks: []string{"已汇总"}}
				collectUntil(t, f.watcher.Events, isTurnFinished)
				f.unsubscribe()
				f.waitClosed(t)
			},
		},
		{
			name:        "background_command_keeps_conversation_open",
			idleTimeout: idleTimeout,
			run: func(t *testing.T, f *savedIdleFixture) {
				started := f.h.runCommandToolRound(t, f.conv, f.watcher, "call-bash", "bash", runtimeSleepToolArgs(1, 0, false))
				if started.ToolError != nil || started.Status != "running" || started.CommandID == "" {
					t.Fatalf("bash result = %+v, want a running command", started)
				}
				// 全程不重新订阅：命令还在跑时到期不停，命令结束后到期自己停。
				f.unsubscribe()
				f.requireStaysOpen(t, idleTimeout)
				f.waitClosed(t)
			},
		},
		{
			name:        "executor_exec_defers_reload_and_idle_stop",
			idleTimeout: idleTimeout,
			run: func(t *testing.T, f *savedIdleFixture) {
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				root := f.conv.ExecutorSettings.GetConversationDirectory()
				started := filepath.Join(root, "exec-started")
				executable, err := os.Executable()
				if err != nil {
					t.Fatal(err)
				}
				done := make(chan error, 1)
				go func() {
					result, err := f.h.rt.Exec(ctx, &runtime.ExecutorExecRequest{
						ConversationID: f.conv.ID, ExecutorID: defs.LocalExecutorID, Command: executable,
						Args: []string{"--openvaala-test-exec"},
					})
					if err == nil && (result.ExitCode != 0 || result.Stdout != "finished") {
						err = fmt.Errorf("unexpected command result: %+v", result)
					}
					done <- err
				}()
				for {
					if _, err := os.Stat(started); err == nil {
						break
					}
					select {
					case err := <-done:
						t.Fatalf("exec exited before recording startup: %v", err)
					case <-ctx.Done():
						t.Fatal(ctx.Err())
					case <-time.After(10 * time.Millisecond):
					}
				}
				idle, err := f.h.rt.IsIdle(ctx)
				if err != nil || idle {
					t.Fatalf("IsIdle = %t, %v while executor/exec runs", idle, err)
				}
				definitions := newTestRuntimeOpt(f.h.store, f.h.model).Definitions
				reload, err := f.h.rt.SetDefinitions(ctx, definitions)
				if err != nil || !slices.Equal(reload.PendingConversationIDs, []defs.ConversationID{f.conv.ID}) {
					t.Errorf("SetDefinitions = %+v, %v while executor/exec runs", reload, err)
				}
				f.unsubscribe()
				f.requireStaysOpen(t, idleTimeout)
				if err := os.WriteFile(filepath.Join(root, "exec-release"), nil, 0600); err != nil {
					t.Fatal(err)
				}
				if err := <-done; err != nil {
					t.Fatal(err)
				}
				f.waitClosed(t)
			},
		},
		{
			name:        "unsaved_conversation_discards_despite_background_command",
			ephemeral:   true,
			idleTimeout: idleTimeout,
			run: func(t *testing.T, f *savedIdleFixture) {
				started := f.h.runCommandToolRound(t, f.conv, f.watcher, "call-bash", "bash", runtimeSleepToolArgs(30, 0, false))
				if started.ToolError != nil || started.Status != "running" {
					t.Fatalf("bash result = %+v, want a running command", started)
				}
				f.unsubscribe()
				waitConversationDiscarded(t, f.h, f.conv.ID)
			},
		},
		{
			name: "zero_timeout_never_stops",
			run: func(t *testing.T, f *savedIdleFixture) {
				f.unsubscribe()
				f.requireStaysOpen(t, idleTimeout)
			},
		},
		{
			name:        "reopen_right_after_idle_stop",
			idleTimeout: idleTimeout,
			run: func(t *testing.T, f *savedIdleFixture) {
				f.unsubscribe()
				f.waitClosed(t)
				if _, err := f.h.rt.OpenConversation(t.Context(), &runtime.OpenConversationRequest{ConversationID: f.conv.ID}); err != nil {
					t.Fatal(err)
				}
				f.subscribe(t)
				f.requireStaysOpen(t, idleTimeout)
			},
		},
		{
			name:        "running_terminal_keeps_running",
			idleTimeout: idleTimeout,
			run: func(t *testing.T, f *savedIdleFixture) {
				opened, err := f.h.rt.OpenTerminal(t.Context(), &runtime.OpenTerminalRequest{ConversationID: f.conv.ID, Rows: 30, Cols: 100})
				if err != nil {
					t.Fatal(err)
				}
				f.unsubscribe()
				f.waitClosed(t)
				if info := opened.Terminal.GetInfo(); info.Status != terminal.TerminalStatusRunning {
					t.Fatalf("terminal after the conversation stopped = %+v, want running", info)
				}
			},
		},
	}
	// 2. 每个场景用独立的 Runtime，先跑完第一轮让对话保存，再交给场景。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("SHELL", "/bin/bash")
			store, model := openRuntimeStore(t), newRuntimeModel(t)
			executors := newLocalExecutors(t)
			if tt.executors != nil {
				executors = tt.executors(t)
			}
			opt := newExecutorRuntimeOpt(store, model, executors...).WithSavedConversationIdleTimeout(tt.idleTimeout)
			if tt.ephemeral {
				opt.WithUnsavedConversationIdleTimeout(tt.idleTimeout)
			}
			f := &savedIdleFixture{h: startTestRuntimeWithOpt(t, store, model, opt)}
			request := tt.request
			request.AgentName, request.Ephemeral = "assistant", tt.ephemeral
			conv, err := f.h.rt.CreateConversation(t.Context(), &request)
			if err != nil {
				t.Fatal(err)
			}
			f.conv = conv
			f.subscribe(t)
			f.h.runRootTurn(t, f.conv, f.watcher, "保存对话", runtimeModelResponse{chunks: []string{"好的"}})
			tt.run(t, f)
		})
	}
}

// TestRuntimeMaxSteps 检查 Agent 定义的 max_steps 经 Session 和 Turn 生效：最后一步禁用工具，模型总结则 Turn 完成，仍请求工具则 Turn 失败且历史完整。
func TestRuntimeMaxSteps(t *testing.T) {
	// 1. 列出第 2 步模型是否遵守禁用工具。
	tests := []struct {
		name string
		// isToolChoiceIgnored 为 true 时第 2 步模型仍返回工具调用。
		isToolChoiceIgnored bool
		wantStatus          defs.TurnStatus
	}{
		{name: "summary_turn_completes", wantStatus: defs.TurnStatusCompleted},
		{name: "ignored_tool_choice_fails_turn", isToolChoiceIgnored: true, wantStatus: defs.TurnStatusFailed},
	}
	// 2. 每个场景用独立的 Runtime，Agent 最多调用 2 次模型。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("SHELL", "/bin/bash")
			store, model := openRuntimeStore(t), newRuntimeModel(t)
			opt := newExecutorRuntimeOpt(store, model, newLocalExecutors(t)...)
			opt.Definitions.Agents[0].MaxSteps = 2
			h := startTestRuntimeWithOpt(t, store, model, opt)
			conv := h.create(t)
			watcher, err := h.rt.SubscribeSession(t.Context(), &runtime.SubscribeSessionRequest{ConversationID: conv.ID, SessionID: conv.RootSessionID})
			if err != nil {
				t.Fatal(err)
			}
			toolCall := func(callID string) runtimeModelResponse {
				return runtimeModelResponse{calls: []llmkit.ToolCall{{ID: callID, Name: "bash", Arguments: `{"command":"echo hi"}`}}}
			}
			// 3. 第 1 步正常请求工具，第 2 步禁用工具。
			h.submit(t, conv.ID, "干活", "")
			first := h.model.receive(t)
			if first.body["tool_choice"] == "none" {
				t.Fatalf("first request = %v, want tools enabled", first.body)
			}
			first.reply <- toolCall("c1")
			second := h.model.receive(t)
			if second.body["tool_choice"] != "none" {
				t.Fatalf("second request = %v, want tools disabled", second.body)
			}
			if tt.isToolChoiceIgnored {
				second.reply <- toolCall("c2")
			} else {
				second.reply <- runtimeModelResponse{chunks: []string{"做了一部分"}}
			}
			events := collectUntil(t, watcher.Events, isTurnFinished)
			finished := getSessionEvent(events[len(events)-1]).(*session.SessionTurnFinished)
			if finished.Status != tt.wantStatus {
				t.Fatalf("turn status = %q, want %q", finished.Status, tt.wantStatus)
			}
			// 4. 保存的历史里每个 ToolCall 都有 ToolResult。
			results := map[string]bool{}
			for _, logged := range h.listRootItems(t, conv) {
				if logged.Item.Kind == defs.ItemToolResult {
					results[logged.Item.ToolResult.CallID] = true
				}
			}
			for _, logged := range h.listRootItems(t, conv) {
				if logged.Item.Kind == defs.ItemToolCall && !results[logged.Item.ToolCall.CallID] {
					t.Fatalf("tool call %s has no tool result", logged.Item.ToolCall.CallID)
				}
			}
			// 5. 下一轮能正常完成。
			next := h.runRootTurn(t, conv, watcher, "继续", runtimeModelResponse{chunks: []string{"接着做"}})
			h.waitTurnStatus(t, conv.RootSessionID, next, defs.TurnStatusCompleted)
		})
	}
}

// TestRuntimeReopenUnfinishedTurns 检查重开持久对话时根轮和未完成的原生子轮一起恢复，临时对话不能重开。
func TestRuntimeReopenUnfinishedTurns(t *testing.T) {
	for _, ephemeral := range []bool{false, true} {
		t.Run(fmt.Sprintf("ephemeral_%t", ephemeral), func(t *testing.T) {
			// 1. 根轮派出子任务，两轮都在等模型回复时停止 Runtime。
			ctx := t.Context()
			store, model := openRuntimeStore(t), newRuntimeModel(t)
			h := startTestRuntime(t, store, model)
			conv, err := h.rt.CreateConversation(ctx, &runtime.CreateConversationRequest{AgentName: "assistant", Ephemeral: ephemeral})
			if err != nil {
				t.Fatal(err)
			}
			h.submit(t, conv.ID, "delegate", "")
			model.receive(t).reply <- runtimeModelResponse{calls: []llmkit.ToolCall{{ID: "spawn", Name: "spawn_agent", Arguments: `{"task_name":"review","message":"original child work"}`}}}
			model.receiveRootAndTask(t, "review")
			var childID defs.SessionID
			var original *defs.Turn
			if !ephemeral {
				childID = h.getChildSessionID(t, conv)
				original, err = store.query.GetLatestLoggedTurn(ctx, conv.ID, childID)
				if err != nil || original == nil || original.Status != defs.TurnStatusRunning {
					t.Fatalf("child = %+v, %v", original, err)
				}
			}
			h.stop(t)
			// 2. 新 Runtime 在打开对话之前不请求模型，临时对话已随进程退出而丢弃。
			h = startTestRuntime(t, store, model)
			model.requireNoRequest(t)
			_, err = h.rt.OpenConversation(ctx, &runtime.OpenConversationRequest{ConversationID: conv.ID})
			if ephemeral {
				if !errors.Is(err, runtime.ErrConversationNotFound) {
					t.Fatalf("open ephemeral: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			// 3. 只打开持久对话，不另发消息；子任务完成原轮并把结果交给根轮。
			root, child := model.receiveRootAndTask(t, "review")
			root.reply <- runtimeModelResponse{calls: []llmkit.ToolCall{{ID: "wait", Name: "wait_agent", Arguments: `{"wait_for":"subagent_result"}`}}}
			child.reply <- runtimeModelResponse{chunks: []string{"reviewed"}}
			next := model.receive(t)
			if !strings.Contains(fmt.Sprint(next.body["messages"]), "reviewed") {
				t.Fatal(next.body["messages"])
			}
			next.reply <- runtimeModelResponse{chunks: []string{"done"}}
			h.waitTurnStatus(t, childID, original.ID, defs.TurnStatusCompleted)
		})
	}
}

// TestRuntimeForkAcrossAgents 检查原生和 ACP Agent 间分叉的历史、模型和初始选项。
func TestRuntimeForkAcrossAgents(t *testing.T) {
	// 1. 准备一个原生模型目录和两个用真实 stdio 连接的 ACP Agent 定义。
	externalDefinitions := externalRuntimeDefinitions(t)
	for _, tt := range []struct {
		name             string
		sourceExternal   bool
		targetExternal   bool
		inferTarget      bool
		ephemeral        bool
		beforeFirst      bool
		compacted        bool
		defaultAgentName string
		wantError        string
	}{
		{name: "native_to_native"},
		{name: "native_to_native_before_first", beforeFirst: true},
		{name: "native_to_acp", targetExternal: true, inferTarget: true, compacted: true},
		{name: "acp_to_native", sourceExternal: true},
		{name: "acp_with_native_model", sourceExternal: true, inferTarget: true, defaultAgentName: "assistant"},
		{name: "acp_with_native_model_and_external_default", sourceExternal: true, inferTarget: true, defaultAgentName: "codex-acp",
			wantError: `default agent "codex-acp" is external, specify agent_name to select a native agent`},
		{name: "acp_to_ephemeral_native", sourceExternal: true, ephemeral: true},
		{name: "acp_to_acp", sourceExternal: true, targetExternal: true},
		{name: "native_to_ephemeral_acp", targetExternal: true, ephemeral: true, wantError: "agent acp-target does not support temporary sessions"},
		{name: "unknown_agent", wantError: `unknown agent "missing"`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			store, model := openRuntimeStore(t), newRuntimeModel(t)
			opt := newTestRuntimeOpt(store, model)
			opt.DataDirectory = t.TempDir()
			opt.Definitions.Executors = externalDefinitions.Executors
			promptFile := filepath.Join(t.TempDir(), "prompt.json")
			auditFile := filepath.Join(t.TempDir(), "acp.jsonl")
			sourceACP := externalDefinitions.Agents[1]
			opt.Definitions.WithDefaultAgentName(tt.defaultAgentName)
			targetModel := opt.Definitions.Models[1].Ref
			opt.Definitions.Agents = append(opt.Definitions.Agents, sourceACP, &agent.AgentDefinition{
				Name:  "native-target",
				Model: targetModel,
			}, &agent.AgentDefinition{
				Name: "acp-target",
				Type: defs.AgentTypeACP,
				ACP: &defs.ACPCommand{
					Command: sourceACP.ACP.Command,
					Args:    []string{"--history-file", promptFile, "--config-mode", "--record", auditFile},
				},
			})
			h := startTestRuntimeWithOpt(t, store, model, opt)

			// 2. 创建并关闭来源会话；原生来源保存一轮，ACP 来源冷开时回放内置示例历史。
			sourceName, inheritedText := "assistant", "分叉前的问题"
			if tt.sourceExternal {
				sourceName, inheritedText = sourceACP.Name, "hello world"
			}
			source, err := h.rt.CreateConversation(ctx, &runtime.CreateConversationRequest{AgentName: sourceName})
			if err != nil {
				t.Fatal(err)
			}
			var firstTurnID defs.TurnID
			if !tt.sourceExternal {
				watcher := h.subscribeSession(t, source.ID, source.RootSessionID)
				firstTurnID = h.runRootTurn(t, source, watcher, inheritedText, runtimeModelResponse{chunks: []string{"分叉前的回复"}})
			}
			if err := h.rt.CloseConversation(ctx, &runtime.CloseConversationRequest{ConversationID: source.ID}); err != nil {
				t.Fatal(err)
			}

			if tt.compacted {
				coveredItemID := h.listRootItems(t, source)[0].Item.ID
				inheritedText = "压缩摘要"
				if _, err := store.mutation.AppendItems(ctx, source.ID, source.RootSessionID, &defs.Item{
					ID: defs.NewItemID(), Kind: defs.ItemContextSummary, TurnID: firstTurnID, ModelCallID: defs.NewModelCallID(),
					ContextSummary: &defs.ContextSummary{CoveredThroughItemID: coveredItemID, Text: inheritedText},
				}); err != nil {
					t.Fatal(err)
				}
			}

			// 3. 分叉并检查目标根 Session；原生来源维持关闭。
			targetName := "native-target"
			request := &runtime.ForkConversationRequest{
				ConversationID: source.ID,
				AgentName:      targetName,
				Ephemeral:      tt.ephemeral,
			}
			if tt.targetExternal {
				targetName = "acp-target"
				request.AgentName = targetName
				if tt.inferTarget {
					request.AgentName = ""
				}
				request.Model = defs.ModelSelection{Ref: defs.ModelRef{
					ProviderID: targetName,
					ModelID:    "large",
				}}
				request.InitialOptions = []defs.ExternalOptionSelection{{
					Kind:  "mode",
					ID:    "workflow",
					Value: "code",
				}}
			} else if tt.inferTarget {
				targetName = tt.defaultAgentName
				request.AgentName = ""
				request.Model.Ref = targetModel
				if _, err := h.rt.CreateConversation(ctx, &runtime.CreateConversationRequest{Model: request.Model}); err == nil ||
					!strings.HasPrefix(err.Error(), `agent "" is not configured.`) {
					t.Fatalf("CreateConversation() without an agent = %v; want the missing agent error", err)
				}
			}
			if tt.beforeFirst {
				request.BeforeTurnID = firstTurnID
			}
			if tt.name == "unknown_agent" {
				request.AgentName = "missing"
			}
			forked, err := h.rt.ForkConversation(ctx, request)
			if tt.wantError != "" {
				if err == nil || err.Error() != tt.wantError {
					t.Fatalf("ForkConversation() error = %v; want %q", err, tt.wantError)
				}
				return
			}
			if err != nil || forked.ForkedFromID != source.ID {
				t.Fatalf("ForkConversation() = %+v, %v", forked, err)
			}
			root, err := h.rt.GetSession(ctx, forked.ID, forked.RootSessionID)
			if err != nil || root.AgentName != targetName || (root.External != nil) != tt.targetExternal {
				t.Fatalf("fork root = %+v, %v; want %s", root, err, targetName)
			}
			if !tt.sourceExternal {
				if open, err := h.rt.IsConversationOpen(ctx, &runtime.GetConversationRequest{ConversationID: source.ID}); err != nil || open {
					t.Fatalf("native source open = %v, %v; want false", open, err)
				}
			}

			// 4. 检查 ACP 初始选项及首轮摘要，或原生目标的模型和保存历史。
			if tt.targetExternal {
				instance, err := h.rt.GetCollaborationConversation(ctx, forked.ID)
				if err != nil {
					t.Fatal(err)
				}
				options, err := instance.GetExternalOptions(ctx, root.ID)
				if err != nil || options.Mode == nil || options.Mode.CurrentValue != "code" || options.Model == nil || options.Model.CurrentValue != "large" {
					t.Fatalf("fork ACP options = %+v, %v; want mode code and model large", options, err)
				}
				audit, err := os.ReadFile(auditFile)
				if err != nil || !strings.Contains(string(audit), `"method":"session/set_config_option","params":{"configId":"workflow"`) {
					t.Fatalf("ACP audit = %s, %v; want session/set_config_option for workflow", audit, err)
				}
				watcher := h.subscribeSession(t, forked.ID, root.ID)
				h.submit(t, forked.ID, "分叉后继续", "")
				collectUntil(t, watcher.Events, isTurnFinished)
				data, err := os.ReadFile(promptFile)
				var blocks []struct{ Text string }
				if err != nil || json.Unmarshal(data, &blocks) != nil || len(blocks) == 0 ||
					!strings.HasPrefix(blocks[0].Text, "<openvaala-chat-history-summary>") ||
					!strings.HasSuffix(blocks[0].Text, "</openvaala-chat-history-summary>") || !strings.Contains(blocks[0].Text, inheritedText) {
					t.Fatalf("ACP prompt = %s, %v; want wrapped history containing %q", data, err, inheritedText)
				}
				if tt.compacted && !strings.Contains(blocks[0].Text, "分叉前的回复") {
					t.Fatalf("ACP prompt = %q; want the reply outside the compaction boundary", blocks[0].Text)
				}
				return
			}
			if root.Model.Ref != targetModel {
				t.Fatalf("fork model = %s; want %s", root.Model.Ref, targetModel)
			}
			items := h.listRootItems(t, forked)
			if tt.beforeFirst {
				if len(items) != 0 || len(h.listRootTurnIDs(t, forked)) != 0 || h.isConversationListed(t, forked.ID, false) {
					t.Fatalf("fork before the first Turn = %+v; want an unsaved conversation without history", items)
				}
				return
			}
			if !tt.sourceExternal {
				sourceItems := h.listRootItems(t, source)
				if !slices.EqualFunc(sourceItems, items, func(a, b dao.LoggedItem) bool { return a.Item.ID == b.Item.ID }) ||
					!slices.Equal(h.listRootTurnIDs(t, source), h.listRootTurnIDs(t, forked)) {
					t.Fatal("native fork did not copy the source Items and Turns")
				}
				return
			}
			if len(items) == 0 || items[0].Item.Kind != defs.ItemContextSummary ||
				!strings.Contains(items[0].Item.ContextSummary.Text, inheritedText) || strings.Contains(items[0].Item.ContextSummary.Text, "<openvaala-chat-history-summary>") {
				t.Fatalf("fork history = %+v; want one plain-text context summary", items)
			}
			_, saved, err := store.query.GetConversation(ctx, forked.ID)
			if err != nil || saved == tt.ephemeral {
				t.Fatalf("fork in shared storage = %v, %v; ephemeral = %v", saved, err, tt.ephemeral)
			}

			// 5. 持久分叉重启 Runtime 后重开；两种存储中的摘要均进入首轮模型请求。
			if !tt.ephemeral {
				if err := h.stop(t); err != nil && !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
				h = startTestRuntimeWithOpt(t, store, model, opt)
				if _, err := h.rt.OpenConversation(ctx, &runtime.OpenConversationRequest{ConversationID: forked.ID}); err != nil {
					t.Fatal(err)
				}
			}
			h.submit(t, forked.ID, "分叉后继续", "")
			modelRequest := model.receive(t)
			messages, _ := json.Marshal(modelRequest.body["messages"])
			modelRequest.reply <- runtimeModelResponse{chunks: []string{"分叉后的回复"}}
			if !strings.Contains(string(messages), inheritedText) {
				t.Fatalf("native model messages lack fork history %q: %s", inheritedText, messages)
			}
		})
	}
}

// TestRuntimeProjectsOnConversationSave 检查只有写入共享库的新位置才创建项目。
func TestRuntimeProjectsOnConversationSave(t *testing.T) {
	for _, tt := range []struct {
		name       string
		operation  string
		source     defs.ConversationSource
		ephemeral  bool
		wantTarget bool
	}{
		{name: "new_local", operation: "submit", wantTarget: true},
		{name: "new_world", operation: "submit", source: defs.ConversationSourceWorld, wantTarget: true},
		{name: "ephemeral", operation: "submit", ephemeral: true},
		{name: "draft_settings", operation: "draft_settings"},
		{name: "fork_with_history", operation: "fork", wantTarget: true},
		{name: "running_settings", operation: "running_settings", wantTarget: true},
		{name: "closed_settings", operation: "closed_settings", wantTarget: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// 1. 两个工作位置均使用本机 Executor，草稿不出现在项目列表。
			store, model := openRuntimeStore(t), newRuntimeModel(t)
			h := startTestRuntimeWithOpt(t, store, model, newExecutorRuntimeOpt(store, model, newLocalExecutor(t, "local")))
			ctx := t.Context()
			originalDir, targetDir := t.TempDir(), t.TempDir()
			initialDir := originalDir
			if tt.operation == "submit" {
				initialDir = targetDir
			}
			conv, err := h.rt.CreateConversation(ctx, &runtime.CreateConversationRequest{
				AgentName:        "assistant",
				Source:           tt.source,
				Ephemeral:        tt.ephemeral,
				ExecutorSettings: defs.ExecutorSettings{WorkspaceDirectories: map[string]string{"local": initialDir}},
			})
			if err != nil {
				t.Fatal(err)
			}
			if projects, err := h.rt.ListProjects(ctx, "all"); err != nil || len(projects) != 0 {
				t.Fatalf("draft projects = %+v, %v", projects, err)
			}
			if tt.operation != "draft_settings" {
				sub := h.subscribeSession(t, conv.ID, conv.RootSessionID)
				h.submit(t, conv.ID, "留一轮历史", "")
				model.receive(t).reply <- runtimeModelResponse{chunks: []string{"好"}}
				collectUntil(t, sub.Events, isTurnFinished)
			}
			// 2. 已保存的分叉或位置调整会建项目；只调草稿设置不会建。
			settings := defs.ExecutorSettings{WorkspaceDirectories: map[string]string{"local": targetDir}}
			if tt.operation == "fork" {
				if _, err := h.rt.ForkConversation(ctx, &runtime.ForkConversationRequest{
					ConversationID:   conv.ID,
					ExecutorSettings: settings,
				}); err != nil {
					t.Fatal(err)
				}
			} else if tt.operation != "submit" {
				if tt.operation == "closed_settings" {
					if err := h.rt.CloseConversation(ctx, &runtime.CloseConversationRequest{ConversationID: conv.ID}); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := h.setExecutorSettings(t, &runtime.SetConversationExecutorSettingsRequest{
					ConversationID:   conv.ID,
					ExecutorSettings: settings,
				}); err != nil {
					t.Fatal(err)
				}
			}
			projects, err := h.rt.ListProjects(ctx, "all")
			if err != nil {
				t.Fatal(err)
			}
			if found := slices.ContainsFunc(projects, func(project dao.Project) bool {
				return project.Directory == targetDir && project.ExecutorID == "local" && project.LatestUpdatedAt > 0
			}); found != tt.wantTarget {
				t.Fatalf("projects = %+v, want an active project for %s: %v", projects, targetDir, tt.wantTarget)
			}
			if !tt.wantTarget && len(projects) != 0 {
				t.Fatalf("projects = %+v, want none", projects)
			}
		})
	}
}

// TestRuntimeProjectOnUnarchive 检查取消归档会重建已删除的项目。
func TestRuntimeProjectOnUnarchive(t *testing.T) {
	for _, tt := range []struct {
		name               string
		closeBeforeRestore bool
	}{
		{name: "open"},
		{name: "closed", closeBeforeRestore: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store, model := openRuntimeStore(t), newRuntimeModel(t)
			h := startTestRuntimeWithOpt(t, store, model, newExecutorRuntimeOpt(store, model, newLocalExecutor(t, "local")))
			ctx := t.Context()
			location := defs.WorkLocation{ExecutorID: "local", Directory: t.TempDir()}
			conversation, err := h.rt.CreateConversation(ctx, &runtime.CreateConversationRequest{
				AgentName:        "assistant",
				ExecutorSettings: defs.ExecutorSettings{WorkspaceDirectories: map[string]string{"local": location.Directory}},
			})
			if err != nil {
				t.Fatal(err)
			}
			sub := h.subscribeSession(t, conversation.ID, conversation.RootSessionID)
			h.submit(t, conversation.ID, "留一轮历史", "")
			model.receive(t).reply <- runtimeModelResponse{chunks: []string{"好"}}
			collectUntil(t, sub.Events, isTurnFinished)
			if _, err := h.rt.SetConversationArchived(ctx, &runtime.SetConversationArchivedRequest{ConversationID: conversation.ID, Archived: true}); err != nil {
				t.Fatal(err)
			}
			if err := h.rt.DeleteProject(ctx, location); err != nil {
				t.Fatal(err)
			}
			if projects, err := h.rt.ListProjects(ctx, "all"); err != nil || len(projects) != 0 {
				t.Fatalf("after deleting project = %+v, %v", projects, err)
			}
			if tt.closeBeforeRestore {
				if err := h.rt.CloseConversation(ctx, &runtime.CloseConversationRequest{ConversationID: conversation.ID}); err != nil {
					t.Fatal(err)
				}
			}
			if restored, err := h.rt.SetConversationArchived(ctx, &runtime.SetConversationArchivedRequest{ConversationID: conversation.ID}); err != nil || restored.ArchivedAt != 0 {
				t.Fatalf("unarchive = %+v, %v", restored, err)
			}
			if projects, err := h.rt.ListProjects(ctx, "all"); err != nil || len(projects) != 1 || projects[0].Directory != location.Directory || !projects[0].HasConversations {
				t.Fatalf("after unarchive = %+v, %v", projects, err)
			}
		})
	}
}

// TestRuntimeProjectSaveErrorKeepsConversation 检查项目日志写失败不会撤销首次保存的对话。
func TestRuntimeProjectSaveErrorKeepsConversation(t *testing.T) {
	for _, source := range []defs.ConversationSource{defs.ConversationSourceLocal, defs.ConversationSourceWorld} {
		t.Run(string(source), func(t *testing.T) {
			store, model := openRuntimeStore(t), newRuntimeModel(t)
			opt := newExecutorRuntimeOpt(store, model, newLocalExecutor(t, "local"))
			writeErr := errors.New("project log unavailable")
			opt.ProjectLogs = &unwritableProjectLog{err: writeErr}
			h := startTestRuntimeWithOpt(t, store, model, opt)
			ctx := t.Context()
			conversation, err := h.rt.CreateConversation(ctx, &runtime.CreateConversationRequest{
				AgentName: "assistant",
				Source:    source,
			})
			if err != nil {
				t.Fatal(err)
			}
			_, err = h.rt.SubmitInput(ctx, newSubmitInputRequest(conversation.ID, "保存到项目", ""))
			if !errors.Is(err, writeErr) {
				t.Fatalf("SubmitInput() = %v, want %v", err, writeErr)
			}
			page, err := h.rt.ListConversations(ctx, &dao.ListConversationsRequest{
				Source: "all",
				Limit:  10,
			})
			if err != nil || len(page.Items) != 1 || page.Items[0].Conversation.ID != conversation.ID {
				t.Fatalf("ListConversations() = %+v, %v, want saved conversation %s", page, err, conversation.ID)
			}
		})
	}
}

// unwritableProjectLog 只注入项目日志的写入错误，不替换对话存储。
type unwritableProjectLog struct {
	storage.LogStorage
	err error
}

func (l *unwritableProjectLog) Append(context.Context, storage.StreamPath, storage.StreamID, ...json.RawMessage) ([]storage.LogEntryInfo, error) {
	return nil, l.err
}

// TestSetSessionAgent 验证切换期间的历史来源、零轮反悔和首次输入的交接。
func TestSetSessionAgent(t *testing.T) {
	external := externalRuntimeDefinitions(t)
	for _, tc := range []struct {
		name                           string
		fromExternal, toExternal, undo bool
	}{{"native-native", false, false, false}, {"native-acp", false, true, false}, {"acp-native", true, false, false}, {"acp-acp", true, true, false}, {"rollback-undo", true, false, true}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			store, model := openRuntimeStore(t), newRuntimeModel(t)
			opt := newTestRuntimeOpt(store, model)
			opt.DataDirectory = t.TempDir()
			opt.Definitions.Executors = external.Executors
			a := external.Agents[1]
			file := filepath.Join(t.TempDir(), "history.json")
			if err := os.WriteFile(file, []byte("[]"), 0600); err != nil {
				t.Fatal(err)
			}
			opt.Definitions.Agents = append(opt.Definitions.Agents, a, &agent.AgentDefinition{Name: "other", Model: opt.Definitions.Models[1].Ref}, &agent.AgentDefinition{Name: "other-acp", Type: defs.AgentTypeACP, ACP: &defs.ACPCommand{Command: a.ACP.Command, Args: []string{"--history-file", file}}}, &agent.AgentDefinition{Name: "broken-acp", Type: defs.AgentTypeACP, ACP: &defs.ACPCommand{Command: filepath.Join(t.TempDir(), "missing")}})
			h := startTestRuntimeWithOpt(t, store, model, opt)
			source := "assistant"
			if tc.fromExternal {
				source = a.Name
			}
			dest := "other"
			if tc.toExternal {
				dest = "other-acp"
			}
			conv, err := h.rt.CreateConversation(ctx, &runtime.CreateConversationRequest{AgentName: source})
			if err != nil {
				t.Fatal(err)
			}
			if !tc.fromExternal {
				h.runRootTurn(t, conv, h.subscribeSession(t, conv.ID, conv.RootSessionID), "before switch", runtimeModelResponse{chunks: []string{"old answer"}})
			} else {
				if err = h.rt.CloseConversation(ctx, &runtime.CloseConversationRequest{ConversationID: conv.ID}); err != nil {
					t.Fatal(err)
				}
			}
			old := h.listRootItems(t, conv)
			before, err := h.rt.GetSession(ctx, conv.ID, conv.RootSessionID)
			if err != nil {
				t.Fatal(err)
			}
			set := func(name string) (defs.Session, error) {
				return h.rt.SetSessionAgent(ctx, &runtime.SetSessionAgentRequest{ConversationID: conv.ID, SessionID: conv.RootSessionID, AgentName: name})
			}
			changed, err := set(dest)
			if err != nil || changed.AgentName != dest || changed.ID != before.ID || changed.AgentHandoff == nil || changed.AgentHandoff.PreviousAgent != source {
				t.Fatalf("switch=%+v, %v", changed, err)
			}
			if got := h.listRootItems(t, conv); len(got) != len(old) {
				t.Fatalf("pending items %d, want %d", len(got), len(old))
			}
			if !tc.undo && (tc.fromExternal || tc.toExternal) {
				if err := h.rt.CloseConversation(ctx, &runtime.CloseConversationRequest{ConversationID: conv.ID}); err != nil {
					t.Fatal(err)
				}
				if _, err := h.rt.OpenConversation(ctx, &runtime.OpenConversationRequest{ConversationID: conv.ID}); err != nil {
					t.Fatal(err)
				}
				if got := h.listRootItems(t, conv); len(got) != len(old) {
					t.Fatalf("cold pending items %d, want %d", len(got), len(old))
				}
			}
			watcher := h.subscribeSession(t, conv.ID, conv.RootSessionID)
			if watcher.HistorySource != before.GetHistorySource() {
				t.Fatalf("source %s, want %s", watcher.HistorySource, before.GetHistorySource())
			}
			if tc.undo {
				if _, err = set("broken-acp"); err == nil {
					t.Fatal("missing driver accepted")
				}
				back, err := h.rt.GetSession(ctx, conv.ID, conv.RootSessionID)
				if err != nil || back.AgentName != dest || back.AgentHandoff == nil || back.AgentHandoff.PreviousAgent != source {
					t.Fatalf("rollback=%+v %v", back, err)
				}
				restored, err := set(source)
				if err != nil || restored.AgentHandoff != nil || restored.External == nil || restored.External.SessionID != before.External.SessionID {
					t.Fatalf("undo=%+v %v", restored, err)
				}
				return
			}
			h.submit(t, conv.ID, "after switch", "")
			if !tc.toExternal {
				call := model.receive(t)
				body, _ := json.Marshal(call.body["messages"])
				call.reply <- runtimeModelResponse{chunks: []string{"new answer"}}
				if !strings.Contains(string(body), "openvaala-agent-change-event") {
					t.Fatalf("missing agent change %s", body)
				}
			}
			deadline := time.Now().Add(10 * time.Second)
			for {
				after, err := h.rt.GetSession(ctx, conv.ID, conv.RootSessionID)
				if err != nil {
					t.Fatal(err)
				}
				if after.AgentHandoff == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("still pending")
				}
				time.Sleep(time.Millisecond * 10)
			}
			rows := h.listRootItems(t, conv)
			index := slices.IndexFunc(rows, func(row dao.LoggedItem) bool { return row.Item.Kind == defs.ItemAgentChange })
			if index < 0 || rows[index].Item.AgentChange.PreviousAgent != source || rows[index].Item.AgentChange.Agent != dest {
				t.Fatalf("change missing: %+v", rows)
			}
			if tc.fromExternal && !tc.toExternal && !rows[index].Item.IsAgentHandoff() {
				t.Fatal("missing cross-agent summary")
			}
			if tc.toExternal || tc.fromExternal {
				select {
				case <-time.After(5 * time.Second):
					t.Fatal("old subscription still open")
				case _, ok := <-watcher.Events:
					if ok {
						for range watcher.Events {
						}
					}
				}
				refreshed := h.subscribeSession(t, conv.ID, conv.RootSessionID)
				if refreshed.HistorySource == watcher.HistorySource {
					t.Fatal("reused history source")
				}
			}
			instance, err := h.rt.GetCollaborationConversation(ctx, conv.ID)
			if err != nil {
				t.Fatal(err)
			}
			for {
				busy, err := instance.IsBusy(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if !busy {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("turn did not finish")
				}
				time.Sleep(5 * time.Millisecond)
			}
			if tc.toExternal {
				data, err := os.ReadFile(file)
				if err != nil || !strings.Contains(string(data), "openvaala-agent-handoff") {
					t.Fatalf("ACP prompt: %s, %v", data, err)
				}
				if err := h.rt.CloseConversation(ctx, &runtime.CloseConversationRequest{ConversationID: conv.ID}); err != nil {
					t.Fatal(err)
				}
				// 模拟 ACP 已保存首轮，宿主尚未清除前任的退出窗口。
				if err := store.mutation.SetSession(ctx, changed); err != nil {
					t.Fatal(err)
				}
				if _, err := h.rt.OpenConversation(ctx, &runtime.OpenConversationRequest{ConversationID: conv.ID}); err != nil {
					t.Fatal(err)
				}
				for {
					saved, err := h.rt.GetSession(ctx, conv.ID, conv.RootSessionID)
					if err != nil {
						t.Fatal(err)
					}
					if saved.AgentHandoff == nil {
						break
					}
					if time.Now().After(deadline) {
						t.Fatal("replayed handoff not settled")
					}
					time.Sleep(5 * time.Millisecond)
				}
				replay := h.listRootItems(t, conv)
				count := 0
				for _, row := range replay {
					if row.Item.Kind == defs.ItemAgentChange {
						count++
					}
					if data, _ := json.Marshal(row.Item.Message); strings.Contains(string(data), "openvaala-agent-handoff") {
						t.Fatal("raw history leaked")
					}
				}
				if count != 1 {
					t.Fatalf("replay changes=%d rows=%d", count, len(replay))
				}
				// 旧原生日志仍可展示，但重新接管的原生模型只读最后一次跨端交接。
				if !tc.fromExternal {
					if _, err := set("other"); err != nil {
						t.Fatal(err)
					}
					h.submit(t, conv.ID, "back to native", "")
					call := model.receive(t)
					body, _ := json.Marshal(call.body["messages"])
					call.reply <- runtimeModelResponse{chunks: []string{"back"}}
					if strings.Contains(string(body), "before switch") || !strings.Contains(string(body), "after switch") {
						t.Fatalf("cross-back messages: %s", body)
					}
					history := h.listRootItems(t, conv)
					if history[0].Item.ID != old[0].Item.ID || !slices.ContainsFunc(history, func(row dao.LoggedItem) bool { return row.Item.IsAgentHandoff() }) {
						t.Fatalf("missing native prefix or new context: %+v", history)
					}
				}
			}
		})
	}
}

// TestSetAgentDuringChildTurn 让新 ACP 等在 session/new，期间子任务完成、用户继续发消息。
func TestSetAgentDuringChildTurn(t *testing.T) {
	for _, user := range []bool{false, true} {
		t.Run(fmt.Sprint(user), func(t *testing.T) {
			ctx := t.Context()
			store, model := openRuntimeStore(t), newRuntimeModel(t)
			opt := newTestRuntimeOpt(store, model)
			opt.DataDirectory = t.TempDir()
			ext := externalRuntimeDefinitions(t)
			opt.Definitions.Executors = ext.Executors
			dir := t.TempDir()
			gate, audit, file := filepath.Join(dir, "gate"), filepath.Join(dir, "audit"), filepath.Join(dir, "history")
			opt.Definitions.Agents = append(opt.Definitions.Agents, &agent.AgentDefinition{Name: "incoming", Type: defs.AgentTypeACP, ACP: &defs.ACPCommand{Command: ext.Agents[1].ACP.Command, Args: []string{"--new-gate", gate, "--record", audit, "--history-file", file}}})
			h := startTestRuntimeWithOpt(t, store, model, opt)
			conv, err := h.rt.CreateConversation(ctx, &runtime.CreateConversationRequest{AgentName: "assistant"})
			if err != nil {
				t.Fatal(err)
			}
			sub := h.subscribeSession(t, conv.ID, conv.RootSessionID)
			h.submit(t, conv.ID, "delegate", "")
			model.receive(t).reply <- runtimeModelResponse{calls: []llmkit.ToolCall{{ID: "spawn", Name: "spawn_agent", Arguments: `{"task_name":"review","message":"original child work"}`}}}
			root, child := model.receiveRootAndTask(t, "review")
			childID := h.getChildSessionID(t, conv)
			if _, err := h.rt.SetSessionAgent(ctx, &runtime.SetSessionAgentRequest{ConversationID: conv.ID, SessionID: childID, AgentName: "incoming"}); !errors.Is(err, session.ErrSessionBusy) {
				t.Fatalf("busy child: %v", err)
			}
			root.reply <- runtimeModelResponse{chunks: []string{"waiting"}}
			collectUntil(t, sub.Events, isTurnFinished)
			done := make(chan error, 1)
			go func() {
				_, err := h.rt.SetSessionAgent(ctx, &runtime.SetSessionAgentRequest{ConversationID: conv.ID, SessionID: conv.RootSessionID, AgentName: "incoming"})
				done <- err
			}()
			deadline := time.Now().Add(10 * time.Second)
			for {
				data, _ := os.ReadFile(audit)
				if strings.Contains(string(data), "session/new") {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("driver not started: %s", data)
				}
				time.Sleep(time.Millisecond * 5)
			}
			child.reply <- runtimeModelResponse{chunks: []string{"team-report"}}
			if user {
				h.submit(t, conv.ID, "user-during-change", "")
			}
			for {
				cp, err := store.query.GetSessionCheckpoint(ctx, conv.ID, conv.RootSessionID)
				if err != nil {
					t.Fatal(err)
				}
				if cp != nil && len(cp.PendingAgentMessages) > 0 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("missing notification %+v", cp)
				}
				time.Sleep(time.Millisecond * 5)
			}
			if err := os.WriteFile(gate, nil, 0600); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			for {
				data, _ := os.ReadFile(file)
				if strings.Contains(string(data), "team-report") && strings.Contains(string(data), "openvaala-agent-handoff") && (!user || strings.Contains(string(data), "user-during-change")) {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("missing queued input: %s", data)
				}
				time.Sleep(time.Millisecond * 5)
			}
			if changed, err := h.rt.SetSessionAgent(ctx, &runtime.SetSessionAgentRequest{ConversationID: conv.ID, SessionID: childID, AgentName: "incoming"}); err != nil || changed.ParentSessionID != conv.RootSessionID || changed.ID != childID {
				t.Fatalf("child switch %+v, %v", changed, err)
			}
		})
	}
}

type blockedDefinitionsExecutorProvider struct {
	delegate         executor.ExecutorProvider
	entered, release chan struct{}
	once             sync.Once
}

func (w *blockedDefinitionsExecutorProvider) GetExecutors(ctx context.Context, cid defs.ConversationID) ([]executor.Executor, error) {
	if cid != "" {
		w.once.Do(func() { close(w.entered); <-w.release })
	}
	return w.delegate.GetExecutors(ctx, cid)
}
func TestRuntimeOutOfOrderDefinitions(t *testing.T) {
	store, model := openRuntimeStore(t), newRuntimeModel(t)
	h := startTestRuntime(t, store, model)
	conv := h.create(t)
	instance, err := h.rt.GetCollaborationConversation(t.Context(), conv.ID)
	require.NoError(t, err)
	dir := t.TempDir()
	defsFor := func(desc string) *runtime.Definitions {
		d := newTestRuntimeOpt(store, model).Definitions
		d.Executors = executor.NewConfigExecutorProvider([]executor.Executor{executor.NewLocalExecutor(&defs.ExecutorDefinition{ID: "local", Kind: defs.ExecutorKindLocal, Description: desc, WorkspaceDirectory: dir})})
		return d
	}
	old := defsFor("old")
	barrier := &blockedDefinitionsExecutorProvider{delegate: old.Executors, entered: make(chan struct{}), release: make(chan struct{})}
	old.Executors = barrier
	published, err := h.rt.PublishDefinitions(t.Context(), old)
	require.NoError(t, err)
	done := make(chan struct{})
	go func() { published.Apply(t.Context()); close(done) }()
	<-barrier.entered
	_, err = h.rt.SetDefinitions(t.Context(), defsFor("new"))
	require.NoError(t, err)
	details, _ := instance.GetExecutorDetails()
	require.Equal(t, "new", details[0].Description)
	close(barrier.release)
	<-done
	details, _ = instance.GetExecutorDetails()
	require.Equal(t, "new", details[0].Description)
}
