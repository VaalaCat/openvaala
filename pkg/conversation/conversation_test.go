package conversation

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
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
	"github.com/VaalaCat/openvaala/pkg/dao"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/executor"
	"github.com/VaalaCat/openvaala/pkg/hook"
	"github.com/VaalaCat/openvaala/pkg/mcpclient"
	"github.com/VaalaCat/openvaala/pkg/prompt"
	"github.com/VaalaCat/openvaala/pkg/session"
	"github.com/VaalaCat/openvaala/pkg/skill"
	"github.com/VaalaCat/openvaala/pkg/storage"
	storagefile "github.com/VaalaCat/openvaala/pkg/storage/file"
	storagesqlite "github.com/VaalaCat/openvaala/pkg/storage/sqlite"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// conversationBuildDirectory 是本包测试共用的编译目录，TestMain 创建，全部测试结束后删除。
var conversationBuildDirectory string

// TestMain 创建并清理本包测试共用的编译目录。
func TestMain(m *testing.M) {
	// 1. 创建共用编译目录，执行测试，删除目录并返回测试退出码。
	directory, err := os.MkdirTemp("", "openvaala-conversation-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	conversationBuildDirectory = directory
	code := m.Run()
	_ = os.RemoveAll(directory)
	os.Exit(code)
}

// buildFakeMCPServerOnce 在第一次用到时把 pkg/mcpclient 的假 MCP server 编译到 conversationBuildDirectory；
// 测试本身带 -race 时同样带 -race 编译。
var buildFakeMCPServerOnce = sync.OnceValues(func() (string, error) {
	binary := filepath.Join(conversationBuildDirectory, "mcpserver")
	arguments := []string{"build", "-o", binary}
	if info, ok := debug.ReadBuildInfo(); ok && slices.ContainsFunc(info.Settings, func(setting debug.BuildSetting) bool {
		return setting.Key == "-race" && setting.Value == "true"
	}) {
		arguments = append(arguments, "-race")
	}
	command := exec.Command("go", append(arguments, "../mcpclient/testdata/mcpserver")...)
	command.Env = append(os.Environ(), "GOWORK=off")
	if output, err := command.CombinedOutput(); err != nil {
		return "", fmt.Errorf("build fake MCP server: %w\n%s", err, output)
	}
	return binary, nil
})

// buildFakeMCPServer 返回共用的测试 MCP server 程序。
func buildFakeMCPServer(t *testing.T) string {
	t.Helper()
	// 1. 执行共用的单次编译，失败时结束测试。
	binary, err := buildFakeMCPServerOnce()
	if err != nil {
		t.Fatal(err)
	}
	return binary
}

// TestConversationCreateAndGet 检查新对话的保存和重新打开，以及根 Session、对话记录写入失败或根记录缺失时的错误。
func TestConversationCreateAndGet(t *testing.T) {
	// 1. 分别执行正常创建、根 Session 保存失败、对话记录保存失败和根记录被删的场景。
	for _, failure := range []string{"", "root", "conversation", "broken_root"} {
		t.Run(failure, func(t *testing.T) {
			store := openConversationDAO(t)
			mutation := &conversationMutation{
				Mutation: store.mutation,
				fail:     failure,
			}
			opt := &ConversationOpt{
				Query:    store.query,
				Mutation: mutation,
				Definitions: &ConversationDefinitions{
					Agents: []*agent.AgentDefinition{{
						Name: "assistant",
						Model: defs.ModelRef{
							ProviderID: "test",
							ModelID:    "test",
						},
					}},
					Models:    []*defs.ModelDefinition{newTestModel(&llmkit.Target{Model: "test"}, 0)},
					Executors: newTestExecutorProvider(nil),
				},
			}
			// 2. 创建对话，保存失败时检查没返回实例、根失败时也没保存对话记录。
			c, err := CreateConversation(t.Context(), defs.NewConversationID(), "assistant", defs.ModelSelection{}, defs.ExecutorSettings{}, defs.ExecutorSettings{}, opt)
			if failure == "root" || failure == "conversation" {
				if err == nil || c != nil {
					t.Fatal("partial creation succeeded")
				}
				if failure == "root" && mutation.conversationSaved {
					t.Fatal("conversation saved after root failure")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			root, found, err := store.query.GetSession(t.Context(), c.GetID(), c.GetRootSessionID())
			if err != nil || !found || root.ConversationID != c.GetID() {
				t.Fatalf("root=%+v %v", root, err)
			}
			if failure == "broken_root" {
				if err := store.mutation.DeleteSession(t.Context(), c.GetID(), root.ID); err != nil {
					t.Fatal(err)
				}
			}
			// 3. 重新打开，核对根 Session；根记录被删时应返回错误。
			loaded, err := reopenTestConversation(t, c, opt)
			if failure == "broken_root" {
				if err == nil {
					t.Fatal("missing root accepted")
				}
				return
			}
			if err != nil || loaded.GetRootSessionID() != root.ID {
				t.Fatalf("loaded=%v %v", loaded, err)
			}
		})
	}
}

// TestConversationRejectsInvalidConfiguration 检查配置无效时 CreateConversation 返回错误，且没保存根 Session。
func TestConversationRejectsInvalidConfiguration(t *testing.T) {
	// 1. 准备缺失依赖、重复定义和未知根 Agent 的配置。
	tests := []struct {
		kind string
		// wantErr 非空时，错误信息必须包含它。
		wantErr string
	}{
		{kind: "nil_opt"},
		{
			kind:    "executor_without_id",
			wantErr: "execution environment requires an ID",
		},
		{kind: "duplicate_executor"},
		{kind: "no_agents"},
		{
			kind:    "no_models",
			wantErr: "no model is configured",
		},
		{
			kind:    "nil_agent",
			wantErr: "agent definition requires a name",
		},
		{
			kind:    "unnamed_agent",
			wantErr: "agent definition requires a name",
		},
		{kind: "duplicate_agent"},
		{kind: "agent_without_model"},
		{kind: "unknown_root"},
	}
	for _, tt := range tests {
		kind := tt.kind
		t.Run(kind, func(t *testing.T) {
			store := openConversationDAO(t)
			model := newConversationModel(t)
			mutation := &conversationMutation{Mutation: store.mutation}
			opt := conversationOpt(store, model)
			opt.Mutation = mutation
			rootAgentName := "assistant"
			switch kind {
			case "nil_opt":
				opt = nil
			case "executor_without_id":
				opt.Definitions.Executors = newTestExecutorProvider(newTestExecutors(""))
			case "duplicate_executor":
				opt.Definitions.Executors = newTestExecutorProvider(newTestExecutors("local", "local"))
			case "no_agents":
				opt.Definitions.Agents = nil
			case "no_models":
				opt.Definitions.Models = nil
			case "nil_agent":
				opt.Definitions.Agents = []*agent.AgentDefinition{nil}
			case "unnamed_agent":
				opt.Definitions.Agents = append(opt.Definitions.Agents, &agent.AgentDefinition{
					Name:  " ",
					Model: opt.Definitions.Agents[0].Model,
				})
			case "duplicate_agent":
				opt.Definitions.Agents = append(opt.Definitions.Agents, opt.Definitions.Agents[0])
			case "agent_without_model":
				opt.Definitions.Agents = []*agent.AgentDefinition{{Name: "assistant"}}
			case "unknown_root":
				rootAgentName = "missing"
			}
			// 2. 创建对话，检查错误内容以及根 Session 尚未保存。
			c, err := CreateConversation(t.Context(), defs.NewConversationID(), rootAgentName, defs.ModelSelection{}, defs.ExecutorSettings{}, defs.ExecutorSettings{}, opt)
			if err == nil || c != nil || mutation.sessionSaved {
				t.Fatal("invalid configuration started creating persistent records")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("CreateConversation() error = %v, want error containing %q", err, tt.wantErr)
			}
		})
	}
}

// TestConversationRun 检查根 Session 输入、子任务结果通知、子任务失败和对话停止的完整流程。
func TestConversationRun(t *testing.T) {
	t.Parallel()
	// 1. 准备根输入、无效输入、InputID 去重、子任务通知、子任务失败和整体停止场景。
	tests := []struct {
		name string
		run  func(t *testing.T, h *conversationHarness)
	}{
		{
			name: "root_input_events",
			run: func(t *testing.T, h *conversationHarness) {
				id := h.input(t, session.SessionInputModeNormal, "first")
				receiveModelRequest(t, h.model).reply <- modelResponse{text: "answer"}
				finished, completed := h.waitTurnFinished(t, id)
				if finished.Status != defs.TurnStatusCompleted || finished.Err != nil || !slices.Contains(completed, "answer") {
					t.Fatalf("finished=%+v completed=%v", finished, completed)
				}
			},
		},
		{
			name: "invalid_input_rejected",
			run: func(t *testing.T, h *conversationHarness) {
				for _, input := range []*ConversationInput{
					nil,
					{Mode: session.SessionInputModeNormal},
					{
						Mode: "invalid",
						From: &defs.Address{Kind: defs.IdentityUser},
					},
				} {
					if id, err := h.c.HandleInput(t.Context(), input); err == nil || id != "" {
						t.Fatalf("invalid input %+v accepted as %s", input, id)
					}
				}
			},
		},
		{
			name: "delegate_and_summary_visible",
			run: func(t *testing.T, h *conversationHarness) {
				id := h.input(t, session.SessionInputModeNormal, "delegate")
				receiveModelRequest(t, h.model).reply <- spawnResponse("spawn", "review", "check A")
				root, child := receiveRootAndTask(t, h.model, "review")
				childID := decodeSpawnAgentResult(t, root, "spawn")
				root.reply <- modelResponse{text: "delegated"}
				if finished, _ := h.waitTurnFinished(t, id); finished.Status != defs.TurnStatusCompleted {
					t.Fatalf("delegating Turn=%+v", finished)
				}
				child.reply <- modelResponse{text: "child summary result"}
				notified := receiveSessionRequest(t, h.model, h.c.GetRootSessionID())
				if !strings.Contains(requestJSON(notified), "openvaala-subagent-notification") ||
					!strings.Contains(requestJSON(notified), "child summary result") ||
					!strings.Contains(requestJSON(notified), string(childID)) {
					t.Fatalf("root did not read notification: %s", requestJSON(notified))
				}
				notified.reply <- modelResponse{text: "summary for user"}
				finished, completed := h.nextTurnFinished(t)
				if finished.Status != defs.TurnStatusCompleted || slices.Contains(defs.GetItemIDs(finished.InputItems), id) || !slices.Contains(completed, "summary for user") {
					t.Fatalf("summary Turn=%+v completed=%v", finished, completed)
				}
			},
		},
		{
			name: "parent_interrupted_keeps_notification",
			run: func(t *testing.T, h *conversationHarness) {
				id := h.input(t, session.SessionInputModeNormal, "delegate")
				receiveModelRequest(t, h.model).reply <- spawnResponse("spawn", "review", "check A")
				root, child := receiveRootAndTask(t, h.model, "review")
				root.reply <- modelResponse{
					reasoning: "root thinking",
					hold:      true,
				}
				h.waitAgentEvent(t, agent.AgentEventItemStarted, defs.ItemReasoning)
				child.reply <- modelResponse{text: "child result"}
				rootSession, found := h.impl().runningSessions.Load(h.c.GetRootSessionID())
				if !found {
					t.Fatal("root Session is not running")
				}
				steer, err := rootSession.WaitSteer(t.Context())
				if err != nil || len(steer) != 1 || steer[0].Message.SubagentNotification == nil {
					t.Fatalf("notification not attached: %+v %v", steer, err)
				}
				if turnID, err := rootSession.InterruptTurn(t.Context()); err != nil || turnID == "" {
					t.Fatalf("interrupt=%s %v", turnID, err)
				}
				interrupted, _ := h.waitTurnFinished(t, id)
				if interrupted.Status != defs.TurnStatusInterrupted || slices.Contains(defs.GetItemIDs(interrupted.InputItems), steer[0].ID) {
					t.Fatalf("interrupted Turn=%+v", interrupted)
				}
				// 用户中断主 Agent 后通知只排队：下一条用户输入先开一轮，通知在它之后开一轮。
				userID := h.input(t, session.SessionInputModeNormal, "resume after pause")
				userTurn := receiveSessionRequest(t, h.model, h.c.GetRootSessionID())
				if !strings.Contains(requestJSON(userTurn), "resume after pause") || strings.Contains(requestJSON(userTurn), "child result") {
					t.Fatalf("user input did not run before the paused notification: %s", requestJSON(userTurn))
				}
				userTurn.reply <- modelResponse{text: "user first"}
				if finished, _ := h.waitTurnFinished(t, userID); finished.Status != defs.TurnStatusCompleted {
					t.Fatalf("user Turn=%+v", finished)
				}
				next := receiveSessionRequest(t, h.model, h.c.GetRootSessionID())
				if !strings.Contains(requestJSON(next), "openvaala-subagent-notification") || !strings.Contains(requestJSON(next), "child result") {
					t.Fatalf("notification lost after interrupt: %s", requestJSON(next))
				}
				next.reply <- modelResponse{text: "after interrupt"}
				if finished, _ := h.waitTurnFinished(t, steer[0].ID); finished.Status != defs.TurnStatusCompleted {
					t.Fatalf("notification Turn=%+v", finished)
				}
				saved := listSessionItems(t, h.store, h.c.GetID(), h.c.GetRootSessionID())
				if !slices.ContainsFunc(saved, func(item *defs.Item) bool {
					return item.TurnID == interrupted.TurnID && item.Reasoning != nil && item.Reasoning.Status == defs.ReasoningInterrupted
				}) {
					t.Fatal("interrupted reasoning was not persisted")
				}
			},
		},
		{
			name: "duplicate_input_id_runs_once",
			run: func(t *testing.T, h *conversationHarness) {
				input := conversationInput(session.SessionInputModeNormal, "only once")
				input.InputID = "retry-1"
				first, err := h.c.HandleInput(t.Context(), input)
				if err != nil {
					t.Fatal(err)
				}
				second, err := h.c.HandleInput(t.Context(), input)
				if err != nil || second != first {
					t.Fatalf("retry = %s %v, want %s", second, err, first)
				}
				receiveModelRequest(t, h.model).reply <- modelResponse{text: "done"}
				h.waitTurnFinished(t, first)
				requireNoModelRequest(t, h.model)
			},
		},
		{
			name: "child_failure_isolated",
			run: func(t *testing.T, h *conversationHarness) {
				id := h.input(t, session.SessionInputModeNormal, "delegate")
				receiveModelRequest(t, h.model).reply <- spawnResponse("spawn", "review", "check A")
				root, child := receiveRootAndTask(t, h.model, "review")
				root.reply <- modelResponse{text: "delegated"}
				h.waitTurnFinished(t, id)
				child.reply <- modelResponse{status: http.StatusNotFound}
				notified := receiveSessionRequest(t, h.model, h.c.GetRootSessionID())
				if !strings.Contains(requestText(t, notified), `<status>failed</status>`) {
					t.Fatalf("failed notification missing: %s", requestJSON(notified))
				}
				notified.reply <- modelResponse{text: "noted"}
				h.nextTurnFinished(t)
				next := h.input(t, session.SessionInputModeNormal, "still running")
				receiveSessionRequest(t, h.model, h.c.GetRootSessionID()).reply <- modelResponse{text: "yes"}
				if finished, _ := h.waitTurnFinished(t, next); finished.Status != defs.TurnStatusCompleted {
					t.Fatalf("root after child failure=%+v", finished)
				}
			},
		},
		{
			name: "session_not_blocked_by_busy_parent",
			run: func(t *testing.T, h *conversationHarness) {
				h.input(t, session.SessionInputModeNormal, "delegate")
				receiveModelRequest(t, h.model).reply <- spawnResponse("spawn", "review", "first task")
				root, child := receiveRootAndTask(t, h.model, "review")
				childID := decodeSpawnAgentResult(t, root, "spawn")
				root.reply <- modelResponse{
					text: "root busy",
					hold: true,
				}
				if _, err := h.impl().sendMessage(t.Context(), h.record(t, h.c.GetRootSessionID()), &SendMessageParam{
					SessionID: childID,
					Mode:      session.SessionInputModeNormal,
					Message:   "second task",
				}); err != nil {
					t.Fatal(err)
				}
				child.reply <- modelResponse{text: "first done"}
				receiveSessionRequest(t, h.model, childID).reply <- modelResponse{text: "second done"}
				waitCompletedTurns(t, h.store, childID, 2)
				h.stop(t)
				if latest := latestTurn(t, h.store, h.c.GetRootSessionID()); latest.Status != defs.TurnStatusRunning {
					t.Fatalf("busy root after shutdown = %+v", latest)
				}
			},
		},
		{
			name: "stop_waits_all_tasks",
			run: func(t *testing.T, h *conversationHarness) {
				h.input(t, session.SessionInputModeNormal, "delegate")
				receiveModelRequest(t, h.model).reply <- spawnResponse("spawn", "review", "check A")
				root, child := receiveRootAndTask(t, h.model, "review")
				childID := decodeSpawnAgentResult(t, root, "spawn")
				root.reply <- modelResponse{
					text: "root partial",
					hold: true,
				}
				child.reply <- modelResponse{
					text: "child partial",
					hold: true,
				}
				if err := h.stop(t); !errors.Is(err, context.Canceled) {
					t.Fatalf("Run=%v", err)
				}
				for ev := range h.allEvents {
					if routed, ok := ev.(*ConversationSessionEvent); ok {
						if finished, ok := routed.Event.(*session.SessionTurnFinished); ok {
							t.Fatalf("shutdown forwarded terminal event for %s: %+v", routed.SessionID, finished)
						}
					}
				}
				for _, sessionID := range []defs.SessionID{h.c.GetRootSessionID(), childID} {
					if latest := latestTurn(t, h.store, sessionID); latest.Status != defs.TurnStatusRunning {
						t.Fatalf("Session %s latest Turn=%+v", sessionID, latest)
					}
				}
				if _, found := h.impl().runningSessions.Load(childID); found {
					t.Fatal("stopped child is still running")
				}
				if _, err := h.c.HandleInput(t.Context(), conversationInput(session.SessionInputModeNormal, "late")); err == nil {
					t.Fatal("stopped Conversation accepted input")
				}
			},
		},
	}
	// 2. 启动独立对话，执行输入与模型回复，检查事件和保存结果。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := openConversationDAO(t)
			model := newConversationModel(t)
			tt.run(t, startTestConversation(t, store, model, createTestConversation(t, store, model)))
		})
	}
}

// TestConversationRunWithoutSubscriber 检查 Run 的 events 为 nil 时排队输入照常执行。
func TestConversationRunWithoutSubscriber(t *testing.T) {
	// 1. 分别准备单条和多条排队输入。
	for _, tt := range []struct {
		name   string
		inputs int
	}{
		{
			name:   "single_input",
			inputs: 1,
		},
		{
			name:   "queued_inputs",
			inputs: 3,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// 2. 用 nil 事件通道运行对话，提交全部输入并回复模型，等待完成后取消。
			store := openConversationDAO(t)
			model := newConversationModel(t)
			c := createTestConversation(t, store, model)
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan error, 1)
			go func() { done <- c.Run(ctx, nil) }()
			for i := range tt.inputs {
				if _, err := c.HandleInput(t.Context(), conversationInput(session.SessionInputModeNormal, fmt.Sprint("input ", i))); err != nil {
					t.Fatal(err)
				}
			}
			for range tt.inputs {
				receiveModelRequest(t, model).reply <- modelResponse{text: "answer"}
			}
			waitCompletedTurns(t, store, c.GetRootSessionID(), tt.inputs)
			cancel()
			if err := waitRunDone(t, done); !errors.Is(err, context.Canceled) {
				t.Fatalf("Run=%v", err)
			}
		})
	}
}

// TestConversationRunLifecycle 检查 Run 只能调用一次、Run 之前的输入会等待、根 Session 启动失败时 Run 返回错误。
func TestConversationRunLifecycle(t *testing.T) {
	// 1. 列出重复启动、启动前等待和根 Session 修复失败场景。
	for _, tt := range []struct {
		name string
		run  func(t *testing.T, store *conversationStore, model *conversationModel, c Conversation)
	}{
		{
			name: "run_only_once",
			run: func(t *testing.T, store *conversationStore, model *conversationModel, c Conversation) {
				h := startTestConversation(t, store, model, c)
				if err := c.Run(t.Context(), nil); err == nil {
					t.Fatal("second Run accepted")
				}
				h.stop(t)
			},
		},
		{
			name: "input_waits_for_run",
			run: func(t *testing.T, store *conversationStore, model *conversationModel, c Conversation) {
				ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
				defer cancel()
				if _, err := c.HandleInput(ctx, conversationInput(session.SessionInputModeNormal, "early")); !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("input before Run=%v", err)
				}
			},
		},
		{
			name: "root_failure_stops_run",
			run: func(t *testing.T, store *conversationStore, model *conversationModel, c Conversation) {
				opt := conversationOpt(store, model)
				opt.Query = &failingTurnQuery{
					Query:     store.query,
					sessionID: c.GetRootSessionID(),
				}
				loaded, err := reopenTestConversation(t, c, opt)
				if err != nil {
					t.Fatal(err)
				}
				// 同步调用 Run 时没有并发读取方；缓冲容纳根 Session 的启动与停止事件。
				events := make(chan ConversationEvent, 2)
				if err := loaded.Run(t.Context(), events); err == nil || !strings.Contains(err.Error(), "injected latest Turn metadata") {
					t.Fatalf("Run=%v", err)
				}
				var received []ConversationEvent
				for event := range events {
					received = append(received, event)
				}
				if len(received) != 2 {
					t.Fatalf("events=%+v", received)
				}
				if stopped, ok := received[1].(*ConversationSessionStopped); !ok || stopped.Err == nil {
					t.Fatalf("last event=%T %+v", received[1], received[1])
				}
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// 2. 创建独立对话，执行生命周期操作并检查错误和事件。
			store := openConversationDAO(t)
			model := newConversationModel(t)
			tt.run(t, store, model, createTestConversation(t, store, model))
		})
	}
}

// TestConversationEnvironments 检查执行环境装配失败时不保存记录、父子 Session 共用一个 MCP 进程、Run 返回后连接断开。
func TestConversationEnvironments(t *testing.T) {
	// 1. 列出装配失败、父子共用执行环境和 Run 返回后停止连接的场景。
	tests := []struct {
		name string
		run  func(t *testing.T, store *conversationStore, model *conversationModel, opt *ConversationOpt, pidPath string)
	}{
		{
			name: "create_conversation_environment_error_saves_nothing",
			run: func(t *testing.T, store *conversationStore, _ *conversationModel, opt *ConversationOpt, pidPath string) {
				mutation := &conversationMutation{Mutation: store.mutation}
				opt.Mutation = mutation
				// 默认 Executor 的根目录不存在，装配失败。
				missing := newLocalTestExecutor(t, "local")
				missing.GetDefinition().WorkspaceDirectory = filepath.Join(t.TempDir(), "missing")
				opt.Definitions.Executors = newTestExecutorProvider([]executor.Executor{missing})
				c, err := CreateConversation(t.Context(), defs.NewConversationID(), "assistant", defs.ModelSelection{}, defs.ExecutorSettings{}, defs.ExecutorSettings{}, opt)
				if err == nil || c != nil {
					t.Fatalf("CreateConversation() = %v, %v; want an environment error", c, err)
				}
				if mutation.sessionSaved || mutation.conversationSaved {
					t.Fatalf("records saved: session %v, conversation %v; want none", mutation.sessionSaved, mutation.conversationSaved)
				}
				page, err := store.query.ListConversations(t.Context(), dao.ListConversationsRequest{Limit: 100})
				if err != nil || len(page.Items) != 0 {
					t.Fatalf("ListConversations() = %+v, %v; want no conversation", page.Items, err)
				}
				if _, err := os.Stat(pidPath); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("fake server was started: %v", err)
				}
			},
		},
		{
			name: "root_and_child_share_environments",
			run: func(t *testing.T, store *conversationStore, model *conversationModel, opt *ConversationOpt, pidPath string) {
				c, err := CreateConversation(t.Context(), defs.NewConversationID(), "assistant", defs.ModelSelection{}, defs.ExecutorSettings{}, defs.ExecutorSettings{}, opt)
				if err != nil {
					t.Fatal(err)
				}
				h := startTestConversation(t, store, model, c)
				details, err := c.GetSessionDetails(t.Context(), c.GetRootSessionID())
				if err != nil || len(details.Executors) != 1 {
					t.Fatalf("executors = %+v, %v; want local only", details.Executors, err)
				}
				h.input(t, session.SessionInputModeNormal, "delegate")
				receiveModelRequest(t, model).reply <- spawnResponse("spawn", "review", "check A")
				root, child := receiveRootAndTask(t, model, "review")
				root.reply <- modelResponse{calls: []llmkit.ToolCall{{
					ID:        "root-pid",
					Name:      "mcp__fake__pid",
					Arguments: `{}`,
				}}}
				child.reply <- modelResponse{calls: []llmkit.ToolCall{{
					ID:        "child-pid",
					Name:      "mcp__fake__pid",
					Arguments: `{}`,
				}}}
				// 两边下一次请求带回各自调用的结果，先到哪个不定。
				serverPIDs := make(map[string]string)
				for range 2 {
					request := receiveModelRequest(t, model)
					callID := "child-pid"
					if strings.Contains(requestJSON(request), `"tool_call_id":"root-pid"`) {
						callID = "root-pid"
					}
					var serverPID string
					decodeRequestToolResult(t, request, callID, &serverPID)
					serverPIDs[callID] = serverPID
					request.reply <- modelResponse{text: "done"}
				}
				want := strconv.Itoa(readFakeMCPServerPID(t, pidPath))
				if serverPIDs["root-pid"] != want || serverPIDs["child-pid"] != want {
					t.Fatalf("server PIDs = %v, want both sessions served by the one process %s", serverPIDs, want)
				}
			},
		},
		{
			name: "environments_stop_after_sessions",
			run: func(t *testing.T, store *conversationStore, model *conversationModel, opt *ConversationOpt, pidPath string) {
				c, err := CreateConversation(t.Context(), defs.NewConversationID(), "assistant", defs.ModelSelection{}, defs.ExecutorSettings{}, defs.ExecutorSettings{}, opt)
				if err != nil {
					t.Fatal(err)
				}
				h := startTestConversation(t, store, model, c)
				waitMCPServerConnected(t, c, "local", "fake")
				serverPID := readFakeMCPServerPID(t, pidPath)
				h.stop(t)
				for _, info := range c.GetMCPServers() {
					if info.State == mcpclient.ConnectionStateConnected {
						t.Fatalf("MCP server %s is still connected after Run returned", info.ServerID)
					}
				}
				if testprocess.IsAlive(serverPID) {
					t.Fatalf("fake server process %d is still running after Run returned", serverPID)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// 2. 配置 local 和测试 MCP server，执行用例并核对记录、进程和连接状态。
			store, model := openConversationDAO(t), newConversationModel(t)
			opt := conversationOpt(store, model)
			pidPath := filepath.Join(t.TempDir(), "fake.pid")
			server := newFakeMCPServerDefinition(t, "fake", "local")
			server.Args = []string{"-pidfile", pidPath}
			opt.Definitions.Executors = newTestExecutorProvider([]executor.Executor{newLocalTestExecutor(t, "local")})
			opt.Definitions.MCPServers = []*mcpclient.ServerDefinition{server}
			tt.run(t, store, model, opt, pidPath)
		})
	}
}

// TestConversationReconfigure 检查运行中替换 Executor 设置或定义：根 Session 重启、客户端 MCP 保留、并发替换都生效、Run 不退出。
func TestConversationReconfigure(t *testing.T) {
	// 1. 准备配置变更场景；getRootExecutorIDs 返回根 Session 详情里的 Executor ID。
	getRootExecutorIDs := func(t *testing.T, h *conversationHarness) []string {
		t.Helper()
		details, err := h.c.GetSessionDetails(t.Context(), h.c.GetRootSessionID())
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, executor := range details.Executors {
			ids = append(ids, executor.ID)
		}
		return ids
	}
	tests := []struct {
		name string
		// run 的 newDefinitions 每次返回一份新的测试定义，带着这个用例的两个 Executor。
		run func(t *testing.T, h *conversationHarness, newDefinitions func() *ConversationDefinitions)
	}{
		{
			name: "set_executor_settings_in_place",
			run: func(t *testing.T, h *conversationHarness, newDefinitions func() *ConversationDefinitions) {
				localDirectory := h.impl().config.Load().executors[0].GetDefinition().WorkspaceDirectory
				settings, err := h.c.SetExecutorSettings(t.Context(), defs.ExecutorSettings{ExecutorIDs: []string{"other"}})
				if err != nil {
					t.Fatalf("SetExecutorSettings() error = %v", err)
				}
				if want := (defs.ExecutorSettings{
					ExecutorIDs:          []string{"other"},
					WorkspaceDirectories: map[string]string{"local": localDirectory},
				}); !reflect.DeepEqual(settings, want) {
					t.Fatalf("SetExecutorSettings() = %+v, want %+v with the local directory filled", settings, want)
				}
				event, seen := h.waitEvent(t, func(event ConversationEvent) bool {
					_, ok := event.(*ConversationReconfigured)
					return ok
				})
				if got := event.(*ConversationReconfigured).ExecutorSettings; !reflect.DeepEqual(got, settings) {
					t.Fatalf("ConversationReconfigured.ExecutorSettings = %+v, want %+v", got, settings)
				}
				// 第一个是 Run 启动根 Session 时的 started，之后是换配置时的 stopped、started。
				if got, want := getRootLifecycle(h.c.GetRootSessionID(), seen), []string{"started", "stopped", "started"}; !slices.Equal(got, want) {
					t.Fatalf("root lifecycle before ConversationReconfigured = %v, want %v", got, want)
				}
				if got := getRootExecutorIDs(t, h); !slices.Equal(got, []string{"other"}) {
					t.Fatalf("root executors = %v, want [other]", got)
				}
				select {
				case err := <-h.done:
					t.Fatalf("Run returned after reconfiguring: %v", err)
				case <-time.After(50 * time.Millisecond):
				}
			},
		},
		{
			name: "set_definitions_rescans_skills",
			run: func(t *testing.T, h *conversationHarness, newDefinitions func() *ConversationDefinitions) {
				definitions := newDefinitions()
				definitions.Skills = []*skill.Skill{{
					Name:        "added",
					Description: "新加的技能",
					Path:        "/skills/added/SKILL.md",
				}}
				if _, err := h.c.SetDefinitions(t.Context(), definitions); err != nil {
					t.Fatalf("SetDefinitions() error = %v", err)
				}
				skills := getRootSkills(t, h.c)
				if !slices.ContainsFunc(skills, func(info *skill.Skill) bool { return info.Name == "added" }) {
					t.Fatalf("GetSessionSkills() = %+v, want added", skills)
				}
			},
		},
		{
			name: "set_definitions_rejects_missing_agent",
			run: func(t *testing.T, h *conversationHarness, newDefinitions func() *ConversationDefinitions) {
				before, err := h.c.GetSessionDetails(t.Context(), h.c.GetRootSessionID())
				if err != nil {
					t.Fatal(err)
				}
				definitions := newDefinitions()
				definitions.Agents = definitions.Agents[1:]
				_, err = h.c.SetDefinitions(t.Context(), definitions)
				if want := `uses agent "assistant", which is not configured`; err == nil || !strings.Contains(err.Error(), want) {
					t.Fatalf("SetDefinitions() error = %v, want error containing %q", err, want)
				}
				after, err := h.c.GetSessionDetails(t.Context(), h.c.GetRootSessionID())
				if err != nil || !reflect.DeepEqual(after, before) {
					t.Fatalf("root details after rejection = %+v, %v; want unchanged %+v", after, err, before)
				}
				requireNoEvent(t, h, func(event ConversationEvent) bool {
					_, ok := event.(*ConversationReconfigured)
					return ok
				})
			},
		},
		{
			name: "client_mcp_survives_reconfigure",
			run: func(t *testing.T, h *conversationHarness, newDefinitions func() *ConversationDefinitions) {
				if err := h.c.SetClientExecutor(t.Context(), ClientExecutorRegistration{
					ConnectionID: "client-1",
					ExecutorID:   "desktop",
					Servers:      []ClientMCPServer{{ID: "echo", Transport: pingMCPTransport{}}},
				}); err != nil {
					t.Fatalf("SetClientExecutor() error = %v", err)
				}
				if _, err := h.c.SetDefinitions(t.Context(), newDefinitions()); err != nil {
					t.Fatalf("SetDefinitions() error = %v", err)
				}
				if !slices.ContainsFunc(h.c.GetMCPServers(), func(info MCPServerInfo) bool {
					return info.ExecutorID == "desktop" && info.ServerID == "echo"
				}) {
					t.Fatalf("MCP servers after reconfigure = %+v, want the client server echo", h.c.GetMCPServers())
				}
				id := h.input(t, session.SessionInputModeNormal, "ping")
				request := receiveModelRequest(t, h.model)
				if names := requestToolNames(request); !slices.Contains(names, "mcp__echo__ping") {
					t.Fatalf("model tools = %v, want mcp__echo__ping", names)
				}
				request.reply <- modelResponse{text: "pong"}
				h.waitTurnFinished(t, id)
			},
		},
		{
			name: "concurrent_changes_both_apply",
			run: func(t *testing.T, h *conversationHarness, newDefinitions func() *ConversationDefinitions) {
				definitions := newDefinitions()
				definitions.Models = append(definitions.Models, newTestModel(&llmkit.Target{
					Protocol: llmkit.ProtocolOpenAIChat,
					BaseURL:  h.model.server.URL,
					Model:    "extra",
				}, 0))
				errs := make(chan error, 2)
				go func() {
					_, err := h.c.SetExecutorSettings(t.Context(), defs.ExecutorSettings{ExecutorIDs: []string{"other"}})
					errs <- err
				}()
				go func() { _, err := h.c.SetDefinitions(t.Context(), definitions); errs <- err }()
				for range 2 {
					select {
					case err := <-errs:
						if err != nil {
							t.Fatalf("concurrent change error = %v", err)
						}
					case <-time.After(5 * time.Second):
						t.Fatal("concurrent changes did not return")
					}
				}
				if got := getRootExecutorIDs(t, h); !slices.Equal(got, []string{"other"}) {
					t.Fatalf("root executors = %v, want [other]", got)
				}
				extra := defs.ModelSelection{Ref: defs.ModelRef{
					ProviderID: "test",
					ModelID:    "extra",
				}}
				if _, err := h.c.SetSessionModel(t.Context(), h.c.GetRootSessionID(), extra); err != nil {
					t.Fatalf("SetSessionModel(test/extra) error = %v", err)
				}
			},
		},
		{
			name: "input_after_reconfigure_reaches_new_root",
			run: func(t *testing.T, h *conversationHarness, newDefinitions func() *ConversationDefinitions) {
				definitions := newDefinitions()
				definitions.Agents[0].Instructions = "NEW_INSTRUCTIONS"
				if _, err := h.c.SetDefinitions(t.Context(), definitions); err != nil {
					t.Fatalf("SetDefinitions() error = %v", err)
				}
				id := h.input(t, session.SessionInputModeNormal, "after reconfigure")
				request := receiveModelRequest(t, h.model)
				if !strings.Contains(requestText(t, request), "NEW_INSTRUCTIONS") {
					t.Fatalf("system instructions do not carry the new definition: %s", requestText(t, request))
				}
				request.reply <- modelResponse{text: "done"}
				if finished, _ := h.waitTurnFinished(t, id); finished.Status != defs.TurnStatusCompleted {
					t.Fatalf("Turn after reconfigure = %+v, want completed", finished)
				}
			},
		},
		{
			// 换定义校验之后才建出的子 Session 可能用着新定义里没有的 Agent：启动它、查它的详情都返回普通错误，对话照常运行。
			name: "unconfigured_child_agent_returns_error",
			run: func(t *testing.T, h *conversationHarness, _ func() *ConversationDefinitions) {
				rootID := h.c.GetRootSessionID()
				childID := saveUsageAgent(t, h.store, h.c.GetID(), rootID, "retired", nil)
				child, found, err := h.store.query.GetSession(t.Context(), h.c.GetID(), childID)
				if err != nil || !found {
					t.Fatalf("GetSession(child) = %v, %v", found, err)
				}
				h.impl().sessionRecords.Store(childID, child)
				want := `uses agent "retired", which is not configured`
				for _, param := range []*SendMessageParam{
					{
						SessionID: childID,
						Mode:      session.SessionInputModeNormal,
						Message:   "start",
					},
					{
						SessionID: childID,
						Mode:      session.SessionInputModeNormal,
						Message:   "switch model",
						Model:     "test/other",
					},
				} {
					if _, err := h.impl().sendMessage(t.Context(), h.record(t, rootID), param); err == nil || !strings.Contains(err.Error(), want) {
						t.Fatalf("sendMessage(%+v) error = %v, want error containing %q", param, err, want)
					}
				}
				if _, err := h.c.GetSessionDetails(t.Context(), childID); err == nil || !strings.Contains(err.Error(), want) {
					t.Fatalf("GetSessionDetails(child) error = %v, want error containing %q", err, want)
				}
				if infos, err := h.c.ListSessionInfos(t.Context()); err != nil || len(infos) != 2 {
					t.Fatalf("ListSessionInfos() = %+v, %v; want root and child", infos, err)
				}
				id := h.input(t, session.SessionInputModeNormal, "still running")
				receiveSessionRequest(t, h.model, rootID).reply <- modelResponse{text: "yes"}
				if finished, _ := h.waitTurnFinished(t, id); finished.Status != defs.TurnStatusCompleted {
					t.Fatalf("root Turn = %+v, want completed", finished)
				}
			},
		},
		{
			name: "run_returns_after_reconfigure",
			run: func(t *testing.T, h *conversationHarness, newDefinitions func() *ConversationDefinitions) {
				if _, err := h.c.SetDefinitions(t.Context(), newDefinitions()); err != nil {
					t.Fatalf("SetDefinitions() error = %v", err)
				}
				if err := h.stop(t); !errors.Is(err, context.Canceled) {
					t.Fatalf("Run() = %v, want context.Canceled", err)
				}
				for range h.allEvents {
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// 2. 用 local 和 virtual 两个执行环境启动对话，执行设置、定义或并发变更。
			store, model := openConversationDAO(t), newConversationModel(t)
			executors := append([]executor.Executor{newLocalTestExecutor(t, "local")}, newTestExecutors("other")...)
			newDefinitions := func() *ConversationDefinitions {
				definitions := conversationDefinitions(model)
				definitions.Executors = newTestExecutorProvider(executors)
				return definitions
			}
			opt := conversationOpt(store, model)
			opt.Definitions = newDefinitions()
			c, err := CreateConversation(t.Context(), defs.NewConversationID(), "assistant", defs.ModelSelection{}, defs.ExecutorSettings{}, defs.ExecutorSettings{}, opt)
			if err != nil {
				t.Fatal(err)
			}
			tt.run(t, startTestConversation(t, store, model, c), newDefinitions)
		})
	}
}

// TestConversationDeferredConfig 检查任务、输入和上下文处理完后自动应用配置，以及待用配置的替换和释放。
func TestConversationDeferredConfig(t *testing.T) {
	t.Parallel()
	const configApplyInterval = 25 * time.Millisecond
	// 1. 各场景都使用可观察关闭次数的工作区和受控模型。
	for _, scenario := range []string{
		"busy_turn", "queued_inputs", "pending_context", "paused_agent_message", "busy_child",
		"latest_pending", "failed_prepare_keeps_pending", "workspace_failure_keeps_pending",
		"executor_settings_keep_pending_definitions", "stop_closes_pending", "status_timeout",
	} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			store, model := openConversationDAO(t), newConversationModel(t)
			recorded := newRecordingExecutor("local", defs.ExecutorKindVirtual, nil)
			newDefinitions := func(instructions string) *ConversationDefinitions {
				definitions := conversationDefinitions(model)
				definitions.Executors = newTestExecutorProvider([]executor.Executor{recorded})
				definitions.Agents[0].Instructions = instructions
				return definitions
			}
			opt := conversationOpt(store, model)
			opt.configApplyInterval = configApplyInterval
			opt.Definitions = newDefinitions("OLD_INSTRUCTIONS")
			c, err := CreateConversation(t.Context(), defs.NewConversationID(), "assistant", defs.ModelSelection{}, defs.ExecutorSettings{}, defs.ExecutorSettings{}, opt)
			if err != nil {
				t.Fatal(err)
			}
			h := startTestConversation(t, store, model, c)
			rootID := c.GetRootSessionID()
			var first, queued defs.ItemID
			var request modelRequest
			var queried *deferredStatusSession
			switch scenario {
			case "pending_context":
				input := conversationInput(session.SessionInputModeNormal, "CONTEXT_TO_KEEP")
				if err := c.AppendContextItems(t.Context(), []*defs.Item{{
					ID: defs.NewItemID(), Kind: defs.ItemMessage,
					Message: &defs.Message{From: input.From, Content: input.Content},
				}}); err != nil {
					t.Fatal(err)
				}
			case "status_timeout":
				root, _ := h.impl().runningSessions.Load(rootID)
				queried = &deferredStatusSession{Session: root}
				queried.block.Store(true)
				h.impl().runningSessions.Store(rootID, queried)
			case "busy_child":
				childID := saveUsageAgent(t, store, c.GetID(), rootID, "assistant", nil)
				record, _, err := store.query.GetSession(t.Context(), c.GetID(), childID)
				if err != nil {
					t.Fatal(err)
				}
				h.impl().sessionRecords.Store(childID, record)
				if _, err := h.impl().sendMessage(t.Context(), h.record(t, rootID), &SendMessageParam{
					SessionID: childID, Mode: session.SessionInputModeNormal, Message: "child work",
				}); err != nil {
					t.Fatal(err)
				}
				request = receiveModelRequest(t, model)
			default:
				first = h.input(t, session.SessionInputModeNormal, "old work")
				request = receiveModelRequest(t, model)
				if scenario == "queued_inputs" {
					queued = h.input(t, session.SessionInputModeNormal, "queued work")
				}
				if scenario == "paused_agent_message" {
					if _, err := c.InterruptTurn(t.Context()); err != nil {
						t.Fatal(err)
					}
					h.waitTurnFinished(t, first)
					root, _ := h.impl().runningSessions.Load(rootID)
					if _, err := root.HandleInput(t.Context(), &session.SessionInput{
						Mode: session.SessionInputModeNormal,
						Item: newAgentMessage(defs.Session{ID: "sender", AgentName: "assistant"}, rootID, defs.AgentRelationChild, "PAUSED_MESSAGE"),
					}); err != nil {
						t.Fatal(err)
					}
				}
			}
			// 2. 配置接收后仍使用旧定义，旧工作区不能提前关闭。
			isPending, err := c.SetDefinitions(t.Context(), newDefinitions("NEW_INSTRUCTIONS"))
			if err != nil || !isPending {
				t.Fatalf("SetDefinitions() = %v, %v; want pending", isPending, err)
			}
			if got := recorded.openedWorkspaces[0].closeCount.Load(); got != 0 {
				t.Fatalf("old workspace closed %d times while pending", got)
			}
			wantInstructions := "NEW_INSTRUCTIONS"
			switch scenario {
			case "latest_pending":
				wantInstructions = "LATEST_INSTRUCTIONS"
				if pending, err := c.SetDefinitions(t.Context(), newDefinitions(wantInstructions)); err != nil || !pending {
					t.Fatalf("second SetDefinitions() = %v, %v", pending, err)
				}
				if got := recorded.openedWorkspaces[1].closeCount.Load(); got != 1 {
					t.Fatalf("replaced pending workspace close count = %d", got)
				}
			case "failed_prepare_keeps_pending", "workspace_failure_keeps_pending":
				invalid := newDefinitions("INVALID_INSTRUCTIONS")
				if scenario == "failed_prepare_keeps_pending" {
					invalid.Agents = invalid.Agents[1:]
				} else {
					recorded.newWorkspaceErr = errors.New("workspace unavailable")
				}
				if _, err := c.SetDefinitions(t.Context(), invalid); err == nil {
					t.Fatal("invalid configuration accepted")
				}
				recorded.newWorkspaceErr = nil
			case "stop_closes_pending":
				h.stop(t)
				recorded.requireClosedOnce(t, 2)
				return
			}
			// 3. 至少经过一次定时检查仍没有切换，解除对应的忙碌条件。
			time.Sleep(2 * configApplyInterval)
			requireNoEvent(t, h, func(event ConversationEvent) bool { _, ok := event.(*ConversationReconfigured); return ok })
			switch scenario {
			case "status_timeout":
				queried.block.Store(false)
				h.impl().runningSessions.Store(rootID, queried.Session)
			case "pending_context", "paused_agent_message":
				first = h.input(t, session.SessionInputModeNormal, "consume queued context")
				request = receiveModelRequest(t, model)
				if scenario == "pending_context" && !strings.Contains(requestText(t, request), "CONTEXT_TO_KEEP") {
					t.Fatal("pending context did not reach model")
				}
				request.reply <- modelResponse{text: "done"}
				h.waitTurnFinished(t, first)
				if scenario == "paused_agent_message" {
					agentRequest := receiveModelRequest(t, model)
					if !strings.Contains(requestText(t, agentRequest), "PAUSED_MESSAGE") {
						t.Fatal("paused message did not reach model")
					}
					agentRequest.reply <- modelResponse{text: "message handled"}
				}
			case "busy_child":
				request.reply <- modelResponse{text: "child done"}
				receiveModelRequest(t, model).reply <- modelResponse{text: "parent received"}
			default:
				request.reply <- modelResponse{text: "old work completed"}
				if finished, _ := h.waitTurnFinished(t, first); finished.Status != defs.TurnStatusCompleted {
					t.Fatalf("old Turn = %v", finished.Status)
				}
				if queued != "" {
					next := receiveModelRequest(t, model)
					if !strings.Contains(requestText(t, next), "OLD_INSTRUCTIONS") {
						t.Fatal("queued work changed configuration before it completed")
					}
					next.reply <- modelResponse{text: "queued done"}
					h.waitTurnFinished(t, queued)
				}
				if scenario == "executor_settings_keep_pending_definitions" {
					if _, err := c.SetExecutorSettings(t.Context(), defs.ExecutorSettings{WorkspaceDirectories: map[string]string{"local": "/workspace/local/changed"}}); err != nil {
						t.Fatal(err)
					}
					if got := c.GetExecutorSettings().WorkspaceDirectories["local"]; got != "/workspace/local/changed" {
						t.Fatalf("workspace = %q", got)
					}
				}
			}
			// 4. 不再 reload，等待自动切换并用真实模型请求验证新定义；关闭时每份工作区只释放一次。
			h.waitEvent(t, func(event ConversationEvent) bool { _, ok := event.(*ConversationReconfigured); return ok })
			input := h.input(t, session.SessionInputModeNormal, "after reload")
			next := receiveModelRequest(t, model)
			if !strings.Contains(requestText(t, next), wantInstructions) {
				t.Fatalf("new model request missing %s", wantInstructions)
			}
			next.reply <- modelResponse{text: "done"}
			h.waitTurnFinished(t, input)
			h.stop(t)
			recorded.requireClosedOnce(t, len(recorded.openedWorkspaces))
		})
	}
}

// deferredStatusSession 在状态查询中模拟依赖超时，其余调用使用真实 Session。
type deferredStatusSession struct {
	session.Session
	block atomic.Bool
}

// GetStatus 在 block 为 true 时等待请求取消，否则查询真实 Session。
func (s *deferredStatusSession) GetStatus(ctx context.Context) (session.SessionStatus, error) {
	// 1. 模拟未回复的状态请求。
	if s.block.Load() {
		<-ctx.Done()
		return session.SessionStatus{}, ctx.Err()
	}
	return s.Session.GetStatus(ctx)
}

// TestConversationDeferredConfigNewAgent 检查等待期间新建子 Session 后，候选配置仍覆盖全部实际使用的 Agent。
func TestConversationDeferredConfigNewAgent(t *testing.T) {
	t.Parallel()
	// 1. 分别保留和删除等待期间才使用的 worker Agent。
	for _, removeWorker := range []bool{false, true} {
		t.Run(strconv.FormatBool(removeWorker), func(t *testing.T) {
			store, model := openConversationDAO(t), newConversationModel(t)
			recorded := newRecordingExecutor("local", defs.ExecutorKindVirtual, nil)
			opt := conversationOpt(store, model)
			opt.Definitions.Executors = newTestExecutorProvider([]executor.Executor{recorded})
			c, err := CreateConversation(t.Context(), defs.NewConversationID(), "assistant", defs.ModelSelection{}, defs.ExecutorSettings{}, defs.ExecutorSettings{}, opt)
			if err != nil {
				t.Fatal(err)
			}
			h := startTestConversation(t, store, model, c)
			input := h.input(t, session.SessionInputModeNormal, "delegate later")
			request := receiveModelRequest(t, model)
			candidate := conversationDefinitions(model)
			candidate.Executors = opt.Definitions.Executors
			candidate.Agents[0].Instructions = "NEW_INSTRUCTIONS"
			if removeWorker {
				candidate.Agents = candidate.Agents[:1]
			}
			if pending, err := c.SetDefinitions(t.Context(), candidate); err != nil || !pending {
				t.Fatalf("reload = %v, %v", pending, err)
			}
			// 2. pending 已接收后，原轮通过真实工具创建 worker 并让父子任务正常结束。
			request.reply <- modelResponse{calls: []llmkit.ToolCall{{ID: "spawn-late", Name: "spawn_agent", Arguments: `{"task_name":"late-worker","message":"finish this","agent_name":"worker"}`}}}
			root, child := receiveRootAndTask(t, model, "late-worker")
			root.reply <- modelResponse{text: "delegated"}
			h.waitTurnFinished(t, input)
			child.reply <- modelResponse{text: "child finished"}
			receiveSessionRequest(t, model, c.GetRootSessionID()).reply <- modelResponse{text: "received"}
			// 3. 子 Session 被候选遗漏时，只关闭候选；仍有该 Agent 时正常重建。
			deadline := time.Now().Add(5 * time.Second)
			for recorded.openedWorkspaces[0].closeCount.Load() == 0 && recorded.openedWorkspaces[1].closeCount.Load() == 0 {
				if time.Now().After(deadline) {
					t.Fatal("pending configuration was neither applied nor rejected")
				}
				time.Sleep(10 * time.Millisecond)
			}
			if removeWorker {
				if recorded.openedWorkspaces[0].closeCount.Load() != 0 || recorded.openedWorkspaces[1].closeCount.Load() != 1 {
					t.Fatal("candidate missing the newly spawned Agent replaced the working configuration")
				}
				for _, record := range h.impl().sessionRecords.Values() {
					if record.AgentName == "worker" {
						if _, err := c.GetSessionDetails(t.Context(), record.ID); err != nil {
							t.Fatalf("late worker no longer usable: %v", err)
						}
					}
				}
			} else {
				h.waitEvent(t, func(event ConversationEvent) bool { _, ok := event.(*ConversationReconfigured); return ok })
			}
			h.stop(t)
			recorded.requireClosedOnce(t, 2)
		})
	}
}

// TestConversationReconfigureStartFailure 检查直接应用和延迟应用时，新根 Session 启动失败都会停止对话。
func TestConversationReconfigureStartFailure(t *testing.T) {
	// 1. 两条入口共用相同的重建失败和清理规则。
	for _, deferred := range []bool{false, true} {
		t.Run(strconv.FormatBool(deferred), func(t *testing.T) {
			store, model := openConversationDAO(t), newConversationModel(t)
			query := &reconfigureFailingQuery{Query: store.query}
			recorded := newRecordingExecutor("local", defs.ExecutorKindVirtual, nil)
			opt := conversationOpt(store, model)
			opt.Query = query
			opt.Definitions.Executors = newTestExecutorProvider([]executor.Executor{recorded})
			c, err := CreateConversation(t.Context(), defs.NewConversationID(), "assistant", defs.ModelSelection{}, defs.ExecutorSettings{}, defs.ExecutorSettings{}, opt)
			if err != nil {
				t.Fatal(err)
			}
			h := startTestConversation(t, store, model, c)
			if deferred {
				id := h.input(t, session.SessionInputModeNormal, "work")
				request := receiveModelRequest(t, model)
				if pending, err := c.SetDefinitions(t.Context(), opt.Definitions); err != nil || !pending {
					t.Fatalf("reload = %v, %v", pending, err)
				}
				request.reply <- modelResponse{text: "done"}
				h.waitTurnFinished(t, id)
			}
			// 2. 原轮结束后，仅阻止新根读取启动所需的最后日志序号。
			query.fail.Store(true)
			if !deferred {
				if _, err := c.SetDefinitions(t.Context(), opt.Definitions); err == nil {
					t.Fatal("expected startup failure")
				}
			}
			select {
			case err := <-h.done:
				h.ended, h.runErr = true, err
				if err == nil || !strings.Contains(err.Error(), "reconfigure query failed") {
					t.Fatalf("Run() = %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("conversation did not stop after startup failed")
			}
			recorded.requireClosedOnce(t, 2)
		})
	}
}

// reconfigureFailingQuery 在启用 fail 后拒绝读取日志页，其余查询仍使用真实 DAO。
type reconfigureFailingQuery struct {
	dao.Query
	fail atomic.Bool
}

// ListItems 在重建测试启用故障时返回读取错误。
func (q *reconfigureFailingQuery) ListItems(ctx context.Context, request dao.ListItemsRequest) (storage.Page[dao.LoggedItem, storage.Ordinal], error) {
	// 1. 开启故障时拒绝，其他请求走真实日志查询。
	if q.fail.Load() {
		return storage.Page[dao.LoggedItem, storage.Ordinal]{}, errors.New("reconfigure query failed")
	}
	return q.Query.ListItems(ctx, request)
}

// getRootLifecycle 按事件顺序列出根 Session 的启动和停止。
func getRootLifecycle(rootID defs.SessionID, events []ConversationEvent) []string {
	// 1. 按事件顺序提取根 Session 的 started 和 stopped。
	var lifecycle []string
	for _, event := range events {
		switch event := event.(type) {
		case *ConversationSessionStarted:
			if event.Session.ID == rootID {
				lifecycle = append(lifecycle, "started")
			}
		case *ConversationSessionStopped:
			if event.SessionID == rootID {
				lifecycle = append(lifecycle, "stopped")
			}
		}
	}
	return lifecycle
}

// requireNoEvent 检查 50 毫秒内没有匹配的对话事件。
func requireNoEvent(t *testing.T, h *conversationHarness, match func(ConversationEvent) bool) {
	t.Helper()
	// 1. 50 毫秒内持续读取事件，读到匹配的事件时结束测试。
	timeout := time.After(50 * time.Millisecond)
	for {
		select {
		case event := <-h.allEvents:
			if match(event) {
				t.Fatalf("unexpected event %T %+v", event, event)
			}
		case <-timeout:
			return
		}
	}
}

// pingMCPTransport 每次 Connect 启动一个提供 ping 工具的进程内 MCP server。
type pingMCPTransport struct {
	response string
}

// Connect 创建带 ping 工具的进程内 MCP 连接。
func (transport pingMCPTransport) Connect(ctx context.Context) (mcp.Connection, error) {
	// 1. 创建只返回 pong 的 ping 工具，通过进程内传输连接 server 和 client。
	server := mcp.NewServer(&mcp.Implementation{
		Name:    "ping",
		Version: "1.0.0",
	}, nil)
	server.AddTool(&mcp.Tool{
		Name:        "ping",
		InputSchema: json.RawMessage(`{"type":"object"}`),
	},
		func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: cmp.Or(transport.response, "pong")}}}, nil
		})
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	if _, err := server.Connect(ctx, serverTransport, nil); err != nil {
		return nil, err
	}
	return clientTransport.Connect(ctx)
}

// TestConversationClientExecutorChanges 检查首轮和后续轮的动态环境通知以及 Session 生命周期。
func TestConversationClientExecutorChanges(t *testing.T) {
	for _, tt := range []struct {
		name          string
		firstTurnOpen bool
		wantPrevious  int
	}{
		{name: "connected_before_first_turn"},
		{name: "connected_during_first_turn", firstTurnOpen: true, wantPrevious: 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store, model := openConversationDAO(t), newConversationModel(t)
			opt := conversationOpt(store, model)
			opt.Definitions.Executors = newTestExecutorProvider(newTestExecutors("local"))
			c, err := CreateConversation(t.Context(), defs.NewConversationID(), "assistant", defs.ModelSelection{}, defs.ExecutorSettings{}, defs.ExecutorSettings{}, opt)
			if err != nil {
				t.Fatal(err)
			}
			h := startTestConversation(t, store, model, c)
			h.waitEvent(t, func(event ConversationEvent) bool {
				_, started := event.(*ConversationSessionStarted)
				return started
			})
			var system string
			finishTurn := func(id defs.ItemID, req modelRequest, wantTool bool) {
				t.Helper()
				message := req.body["messages"].([]any)[0].(map[string]any)
				got := message["content"].(string)
				if message["role"] != "system" || !strings.Contains(got, "- local（默认）") || strings.Contains(got, "workstation") {
					t.Fatalf("unexpected system message: %+v", message)
				}
				if system != "" && got != system {
					t.Fatalf("system changed from %q to %q", system, got)
				}
				system = got
				if gotTool := slices.Contains(requestToolNames(req), "mcp__desk__ping"); gotTool != wantTool {
					t.Fatalf("request tools = %v, want client tool: %v", requestToolNames(req), wantTool)
				}
				req.reply <- modelResponse{text: "done"}
				if finished, _ := h.waitTurnFinished(t, id); finished.Err != nil {
					t.Fatal(finished.Err)
				}
			}
			var firstID defs.ItemID
			var firstRequest modelRequest
			if tt.firstTurnOpen {
				firstID = h.input(t, session.SessionInputModeNormal, "first")
				firstRequest = receiveModelRequest(t, model)
			}
			registration := ClientExecutorRegistration{
				ConnectionID: "ws-1",
				ExecutorID:   "workstation",
				Description:  "Work laptop",
				Servers:      []ClientMCPServer{{ID: "desk", Transport: pingMCPTransport{}}},
			}
			if err := c.SetClientExecutor(t.Context(), registration); err != nil {
				t.Fatal(err)
			}
			waitMCPServerConnected(t, c, registration.ExecutorID, "desk")
			if tt.firstTurnOpen {
				finishTurn(firstID, firstRequest, false)
			}
			addedInput := h.input(t, session.SessionInputModeNormal, "connected")
			finishTurn(addedInput, receiveModelRequest(t, model), true)

			details, err := c.GetSessionDetails(t.Context(), c.GetRootSessionID())
			if err != nil || len(details.Executors) != 1 || details.Executors[0].ID != "local" || !slices.ContainsFunc(details.Tools, func(tool defs.ToolDefinition) bool { return tool.Name == "mcp__desk__ping" }) {
				t.Fatalf("Session details = %+v, %v", details, err)
			}
			registration.Servers = nil
			if err := c.SetClientExecutor(t.Context(), registration); err != nil {
				t.Fatal(err)
			}
			removedInput := h.input(t, session.SessionInputModeNormal, "disconnected")
			finishTurn(removedInput, receiveModelRequest(t, model), false)

			var changes []*defs.ExecutorsChange
			var nextInputIDs []defs.ItemID
			items := listSessionItems(t, store, c.GetID(), c.GetRootSessionID())
			for index, item := range items {
				if item.Kind == defs.ItemExecutorsChange {
					changes = append(changes, item.ExecutorsChange)
					if index+1 < len(items) {
						nextInputIDs = append(nextInputIDs, items[index+1].ID)
					}
				}
			}
			if !slices.Equal(nextInputIDs, []defs.ItemID{addedInput, removedInput}) || len(changes) != 2 {
				t.Fatalf("executor notifications = %+v; following items = %v", changes, nextInputIDs)
			}
			want := []defs.TurnExecutor{{ID: registration.ExecutorID, Description: registration.Description, IsDynamic: true}}
			if got := changes[0].GetDetails().Added; !slices.Equal(got, want) || len(changes[0].PreviousExecutors) != tt.wantPrevious {
				t.Fatalf("addition = %+v; previous = %+v", got, changes[0].PreviousExecutors)
			}
			if got := changes[1].GetDetails().Removed; !slices.Equal(got, want) {
				t.Fatalf("removal = %+v", got)
			}
			requireNoEvent(t, h, func(event ConversationEvent) bool {
				switch event.(type) {
				case *ConversationSessionStarted, *ConversationSessionStopped:
					return true
				}
				return false
			})
		})
	}
}

// TestConversationClientExecutorRegistration 检查无效登记的错误回传和稳定配置接管同名环境。
func TestConversationClientExecutorRegistration(t *testing.T) {
	for _, tt := range []struct {
		name         string
		executorID   string
		connectionID string
		serverID     string
		wantError    string
	}{
		{name: "static_collision", executorID: "local", connectionID: "ws-2", serverID: "desk", wantError: "conflicts with a static environment"},
		{name: "reserved_id", executorID: defs.MemoryExecutorID, connectionID: "ws-2", serverID: "desk", wantError: "reserved"},
		{name: "missing_executor_id", connectionID: "ws-2", serverID: "desk", wantError: "requires an executor ID"},
		{name: "missing_connection_id", executorID: "workstation", serverID: "desk", wantError: "requires an executor ID"},
		{name: "invalid_replacement", executorID: "workstation", connectionID: "ws-2", wantError: "create client MCP server"},
		{name: "static_takes_priority"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store, model := openConversationDAO(t), newConversationModel(t)
			opt := conversationOpt(store, model)
			opt.Definitions.Executors = newTestExecutorProvider(newTestExecutors("local"))
			c, err := CreateConversation(t.Context(), defs.NewConversationID(), "assistant", defs.ModelSelection{}, defs.ExecutorSettings{}, defs.ExecutorSettings{}, opt)
			if err != nil {
				t.Fatal(err)
			}
			startTestConversation(t, store, model, c)
			var transport mcp.Transport = pingMCPTransport{}
			pidPath := filepath.Join(t.TempDir(), "client.pid")
			if tt.wantError == "" {
				transport = &commandTransport{command: buildFakeMCPServer(t), arguments: []string{"-pidfile", pidPath}}
			}
			if err := c.SetClientExecutor(t.Context(), ClientExecutorRegistration{
				ConnectionID: "ws-1",
				ExecutorID:   "workstation",
				Servers:      []ClientMCPServer{{ID: "desk", Transport: transport}},
			}); err != nil {
				t.Fatal(err)
			}
			waitMCPServerConnected(t, c, "workstation", "desk")
			if tt.wantError != "" {
				err := c.SetClientExecutor(t.Context(), ClientExecutorRegistration{
					ConnectionID: tt.connectionID,
					ExecutorID:   tt.executorID,
					Servers:      []ClientMCPServer{{ID: tt.serverID, Transport: pingMCPTransport{}}},
				})
				if err == nil || !strings.Contains(err.Error(), tt.wantError) {
					t.Fatalf("SetClientExecutor() = %v, want %q", err, tt.wantError)
				}
				servers := c.GetMCPServers()
				if len(servers) != 1 || servers[0].ExecutorID != "workstation" || servers[0].ServerID != "desk" || servers[0].State != mcpclient.ConnectionStateConnected {
					t.Fatalf("MCP servers after rejected registration = %+v", servers)
				}
				return
			}

			pid := readFakeMCPServerPID(t, pidPath)
			next := conversationDefinitions(model)
			next.Executors = newTestExecutorProvider(newTestExecutors("local", "workstation"))
			pending, err := c.SetDefinitions(t.Context(), next)
			if err != nil || pending {
				t.Fatalf("SetDefinitions() = %t, %v", pending, err)
			}
			details, err := c.GetSessionDetails(t.Context(), c.GetRootSessionID())
			if err != nil || len(details.Executors) != 2 || details.Executors[1].ID != "workstation" || details.Executors[1].Kind != defs.ExecutorKindVirtual {
				t.Fatalf("Session details after reconfigure = %+v, %v", details, err)
			}
			if servers := c.GetMCPServers(); len(servers) != 0 {
				t.Fatalf("MCP servers after static takeover = %+v", servers)
			}
			deadline := time.Now().Add(5 * time.Second)
			for testprocess.IsAlive(pid) {
				if time.Now().After(deadline) {
					t.Fatalf("evicted MCP server process %d is still running", pid)
				}
				time.Sleep(10 * time.Millisecond)
			}
		})
	}
}

// TestConversationReopenUsesSavedAgent 检查重开对话后子 Session 仍用保存的 Agent，这个 Agent 被删出定义时重开失败。
func TestConversationReopenUsesSavedAgent(t *testing.T) {
	// 1. 分别保留和删除 worker 定义；先创建 worker 子 Session 并停止对话。
	for _, tt := range []struct {
		name         string
		removeWorker bool
	}{
		{name: "child_keeps_worker_model"},
		{
			name:         "missing_saved_agent",
			removeWorker: true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store := openConversationDAO(t)
			model := newConversationModel(t)
			c := createTestConversation(t, store, model)
			h := startTestConversation(t, store, model, c)
			childID, err := h.spawnForTest(t, h.record(t, c.GetRootSessionID()), spawnCall("spawn-turn", "child"), &SpawnAgentParam{
				TaskName:  "survey",
				Message:   "first task",
				AgentName: "worker",
			})
			if err != nil {
				t.Fatal(err)
			}
			receiveSessionRequest(t, model, childID)
			h.stop(t)

			// 2. 保留或删除 worker 定义后重开，检查报错或子 Session 继续用 worker 的模型。
			opt := conversationOpt(store, model)
			if tt.removeWorker {
				opt.Definitions.Agents = opt.Definitions.Agents[:1]
			}
			loaded, err := reopenTestConversation(t, c, opt)
			if tt.removeWorker {
				if err == nil || !strings.Contains(err.Error(), `agent "worker"`) {
					t.Fatalf("GetConversation = %v, want missing worker error", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			loadedHarness := startTestConversation(t, store, model, loaded)
			if _, err := loadedHarness.impl().sendMessage(t.Context(), loadedHarness.record(t, loaded.GetRootSessionID()), &SendMessageParam{
				SessionID: childID,
				Mode:      session.SessionInputModeNormal,
				Message:   "second task",
			}); err != nil {
				t.Fatal(err)
			}
			if request := receiveSessionRequest(t, model, childID); request.body["model"] != "worker-model" {
				t.Fatalf("reopened child model=%v, want worker-model", request.body["model"])
			}
		})
	}
}

// collaborationToolNames 是每个对话的 Session 固定带有的协作工具名，多个测试按它推算期望的工具集合。
var collaborationToolNames = []string{"spawn_agent", "send_message", "interrupt_agent", "list_agents", "read_session_history", "wait_agent", "list_executors"}

// allLocalToolNames 是测试环境 local 使用通用套件时的内置工具名：文件、搜索工具，加上 Session 为有工作区的
// 执行环境建的五个命令工具。
var allLocalToolNames = []string{"read_file", "edit_file", "write_file", "glob", "grep", "bash", "read_command_output", "write_stdin", "stop_command", "list_commands"}

// TestConversationAgentTools 检查根 Agent、子 Agent 和重新打开后的子 Agent 按 ToolNames 拿到的工具。
func TestConversationAgentTools(t *testing.T) {
	// 1. 准备根 Agent、worker 和重新打开 worker 的工具预期。
	for _, tt := range []struct {
		name      string
		agentName string
		reopen    bool
		wantTools []string
	}{
		{
			name:      "root_without_tool_names",
			wantTools: allLocalToolNames,
		},
		{
			name:      "worker_selected_tools",
			agentName: "worker",
			wantTools: []string{"read_file"},
		},
		{
			name:      "reopened_worker_keeps_tools",
			agentName: "worker",
			reopen:    true,
			wantTools: []string{"read_file"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// 2. 配置工具名单并取得目标 Session 的模型请求。
			store := openConversationDAO(t)
			model := newConversationModel(t)
			// local 带文件和命令工具；assistant 不写 ToolNames，worker 只选 read_file。
			opt := conversationOpt(store, model)
			opt.Definitions.Executors = newTestExecutorProvider(newTestExecutors("local"))
			opt.Definitions.Agents[1].ToolNames = []string{"read_file"}
			const modelDescription = "响应快，适合检索和简单修改"
			opt.Definitions.Models[0].Description = modelDescription
			c, err := CreateConversation(t.Context(), defs.NewConversationID(), "assistant", defs.ModelSelection{}, defs.ExecutorSettings{}, defs.ExecutorSettings{}, opt)
			if err != nil {
				t.Fatal(err)
			}
			h := startTestConversation(t, store, model, c)
			id := c.GetRootSessionID()
			var request modelRequest
			if tt.agentName == "" {
				h.input(t, session.SessionInputModeNormal, "list your tools")
				request = receiveSessionRequest(t, model, id)
			} else {
				id, err = h.spawnForTest(t, h.record(t, c.GetRootSessionID()), spawnCall("spawn-turn", "spawn"), &SpawnAgentParam{
					TaskName:  "survey",
					Message:   "read the notes",
					AgentName: tt.agentName,
				})
				if err != nil {
					t.Fatal(err)
				}
				request = receiveSessionRequest(t, model, id)
			}
			if tt.reopen {
				h.stop(t)
				loaded, err := reopenTestConversation(t, c, opt)
				if err != nil {
					t.Fatal(err)
				}
				h = startTestConversation(t, store, model, loaded)
				if _, err := h.impl().sendMessage(t.Context(), h.record(t, loaded.GetRootSessionID()), &SendMessageParam{
					SessionID: id,
					Mode:      session.SessionInputModeNormal,
					Message:   "read again",
				}); err != nil {
					t.Fatal(err)
				}
				request = receiveSessionRequest(t, model, id)
			}
			// 3. 检查模型收到的工具是选中的内置工具加上全部协作工具。
			want := slices.Sorted(slices.Values(append(slices.Clone(tt.wantTools), collaborationToolNames...)))
			if got := slices.Sorted(slices.Values(requestToolNames(request))); !slices.Equal(got, want) {
				t.Fatalf("request tools=%v, want %v", got, want)
			}
			for _, tool := range request.body["tools"].([]any) {
				function := tool.(map[string]any)["function"].(map[string]any)
				if function["name"] == "spawn_agent" && !strings.Contains(function["description"].(string), modelDescription) {
					t.Fatalf("spawn_agent description = %q; want model description %q", function["description"], modelDescription)
				}
			}
		})
	}
}

// TestConversationExtraTools 检查附加工具的模型可见性、执行和重载结果与 Session 详情一致。
func TestConversationExtraTools(t *testing.T) {
	// 1. 分别覆盖未注入、注入后执行和重载后替换的场景。
	for _, tt := range []struct {
		name      string
		toolNames []string
	}{
		{name: "nil_provider", toolNames: []string{""}},
		{name: "provided_tool", toolNames: []string{"conversation_info"}},
		{name: "reload_replaces_tools", toolNames: []string{"old_conversation_info", "new_conversation_info"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store := openConversationDAO(t)
			model := newConversationModel(t)
			opt := conversationOpt(store, model)
			conversationID := defs.NewConversationID()
			var h *conversationHarness
			for index, toolName := range tt.toolNames {
				// 2. 装配配置，只选择 read_file 作为环境工具；后续配置通过 SetDefinitions 生效。
				definitions := conversationDefinitions(model)
				definitions.Executors = newTestExecutorProvider(newTestExecutors("local"))
				definitions.Agents[0].ToolNames = []string{"read_file"}
				var calls atomic.Int32
				if toolName != "" {
					definitions.ExtraTools = conversationToolProviderFunc(func(_ context.Context, id defs.ConversationID) ([]executor.Tool, error) {
						calls.Add(1)
						return []executor.Tool{&conversationExtraTestTool{conversationID: id, definition: defs.ToolDefinition{
							Name: toolName, InputSchema: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"}}}`),
						}}}, nil
					})
				}
				if index == 0 {
					opt.Definitions = definitions
					c, err := CreateConversation(t.Context(), conversationID, "assistant", defs.ModelSelection{}, defs.ExecutorSettings{}, defs.ExecutorSettings{}, opt)
					if err != nil {
						t.Fatal(err)
					}
					h = startTestConversation(t, store, model, c)
				} else if pending, err := h.c.SetDefinitions(t.Context(), definitions); err != nil || pending {
					t.Fatalf("SetDefinitions() = %v, %v; want applied", pending, err)
				}

				// 3. 核对模型与详情所用的工具，调用附加工具并读取它在装配时收到的对话 ID。
				itemID := h.input(t, session.SessionInputModeNormal, "list your tools")
				request := receiveModelRequest(t, model)
				details, err := h.c.GetSessionDetails(t.Context(), h.c.GetRootSessionID())
				if err != nil {
					t.Fatal(err)
				}
				wantTools := append([]string{"read_file"}, collaborationToolNames...)
				if toolName != "" {
					wantTools = append(wantTools, toolName)
				}
				slices.Sort(wantTools)
				if got := slices.Sorted(slices.Values(requestToolNames(request))); !slices.Equal(got, wantTools) {
					t.Fatalf("model tools = %v; want %v", got, wantTools)
				}
				var detailNames []string
				for _, tool := range details.Tools {
					detailNames = append(detailNames, tool.Name)
				}
				if got := slices.Sorted(slices.Values(detailNames)); !slices.Equal(got, wantTools) {
					t.Fatalf("Session details tools = %v; want %v", got, wantTools)
				}
				if toolName != "" {
					for _, value := range request.body["tools"].([]any) {
						function := value.(map[string]any)["function"].(map[string]any)
						if function["name"] == toolName {
							properties := function["parameters"].(map[string]any)["properties"].(map[string]any)
							if _, found := properties["executor"]; found {
								t.Fatalf("%s has an executor parameter", toolName)
							}
						}
					}
					callID := "get-" + toolName
					request.reply <- modelResponse{calls: []llmkit.ToolCall{{ID: callID, Name: toolName, Arguments: `{}`}}}
					request = receiveModelRequest(t, model)
					var got defs.ConversationID
					decodeRequestToolResult(t, request, callID, &got)
					if got != conversationID {
						t.Fatalf("tool received ConversationID %s; want %s", got, conversationID)
					}
				}
				request.reply <- modelResponse{text: "done"}
				if finished, _ := h.waitTurnFinished(t, itemID); finished.Status != defs.TurnStatusCompleted || finished.Err != nil {
					t.Fatalf("Turn finished with %v, %v", finished.Status, finished.Err)
				}
				if toolName != "" && calls.Load() != 1 {
					t.Fatalf("GetTools() called %d times for %s; want 1", calls.Load(), toolName)
				}
			}
		})
	}
}

// TestConversationRejectsInvalidExtraTools 检查重新打开对话时拒绝无效或重名的附加工具。
func TestConversationRejectsInvalidExtraTools(t *testing.T) {
	// 1. 按工具名和 schema 准备装配错误；空工具名表示 provider 返回 nil 工具。
	const schema = `{"type":"object"}`
	for _, tt := range []struct {
		name, toolName, schema, wantError string
		typedNil                          bool
	}{
		{name: "nil_tool", wantError: "tool is missing"},
		{name: "typed_nil_tool", typedNil: true, wantError: "tool is missing"},
		{name: "invalid_schema", toolName: "conversation_info", schema: "{", wantError: "valid JSON input schema"},
		{name: "invalid_schema_type", toolName: "conversation_info", schema: `{"type":"not-a-type"}`, wantError: `tool "conversation_info" schema`},
		{name: "collaboration_conflict", toolName: "spawn_agent", schema: schema, wantError: `duplicate tool "spawn_agent"`},
		{name: "environment_conflict", toolName: "read_file", schema: schema, wantError: `tool "read_file" conflicts with an agent tool`},
		{name: "command_conflict", toolName: "bash", schema: schema, wantError: `tool "bash" conflicts with an agent tool`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store := openConversationDAO(t)
			opt := conversationOpt(store, newConversationModel(t))
			opt.Definitions.Executors = newTestExecutorProvider(newTestExecutors("local"))
			c, err := CreateConversation(t.Context(), defs.NewConversationID(), "assistant", defs.ModelSelection{}, defs.ExecutorSettings{}, defs.ExecutorSettings{}, opt)
			if err != nil {
				t.Fatal(err)
			}
			// 2. 用带附加工具的定义重新打开对话，校验错误在启动 Session 前返回。
			definitions := *opt.Definitions
			definitions.ExtraTools = conversationToolProviderFunc(func(_ context.Context, id defs.ConversationID) ([]executor.Tool, error) {
				var tool executor.Tool
				if tt.typedNil {
					tool = (*conversationExtraTestTool)(nil)
				} else if tt.toolName != "" {
					tool = &conversationExtraTestTool{conversationID: id, definition: defs.ToolDefinition{
						Name: tt.toolName, InputSchema: json.RawMessage(tt.schema),
					}}
				}
				return []executor.Tool{tool}, nil
			})
			opt.Definitions = &definitions
			if loaded, err := reopenTestConversation(t, c, opt); loaded != nil || err == nil || !strings.Contains(err.Error(), tt.wantError) {
				t.Fatalf("reopen Conversation = %v, %v; want error containing %q", loaded, err, tt.wantError)
			}
		})
	}
}

type conversationToolProviderFunc func(context.Context, defs.ConversationID) ([]executor.Tool, error)

func (f conversationToolProviderFunc) GetTools(ctx context.Context, id defs.ConversationID) ([]executor.Tool, error) {
	return f(ctx, id)
}

type conversationExtraTestTool struct {
	conversationID defs.ConversationID
	definition     defs.ToolDefinition
}

func (t *conversationExtraTestTool) GetDefinition() *defs.ToolDefinition {
	return t.definition.Clone()
}

func (t *conversationExtraTestTool) Execute(_ context.Context, call *defs.Item, _ chan<- *executor.ExecutionProgressEvent) *executor.ToolExecutionResult {
	return encodeToolResult(call.ToolCall.CallID, t.conversationID, nil)
}

// TestConversationAgentToolAndSkillNames 检查 Agent 用了未知工具或 Skill 时建对话失败，没有执行环境时不校验这两项。
func TestConversationAgentToolAndSkillNames(t *testing.T) {
	// 1. 准备未知工具、未知 Skill 和没有执行环境的情况。
	for _, tt := range []struct {
		name         string
		hasExecutors bool
		toolNames    []string
		skillNames   []string
		wantErr      string
	}{
		// 用户配置里的 Agent 大多写了工具和 Skill；没有 Executor 的对话照样能建，根 Session 只带协作工具。
		{
			name:       "without_executors_ignores_names",
			toolNames:  []string{"bash"},
			skillNames: []string{"x"},
		},
		{
			name:         "executor_rejects_unknown_tool",
			hasExecutors: true,
			toolNames:    []string{"search"},
			wantErr:      `agent "assistant" uses tool "search", which is not configured`,
		},
		{
			name:         "executor_rejects_unknown_skill",
			hasExecutors: true,
			skillNames:   []string{"x"},
			wantErr:      `agent "assistant" uses skill "x", which is not configured`,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store := openConversationDAO(t)
			model := newConversationModel(t)
			mutation := &conversationMutation{Mutation: store.mutation}
			opt := conversationOpt(store, model)
			opt.Mutation = mutation
			opt.Definitions.Agents[0].ToolNames = tt.toolNames
			opt.Definitions.Agents[0].SkillNames = tt.skillNames
			if tt.hasExecutors {
				opt.Definitions.Executors = newTestExecutorProvider(newTestExecutors("local"))
			}
			// 2. 检查无效名称在保存前报错，无环境时模型只收到协作工具。
			c, err := CreateConversation(t.Context(), defs.NewConversationID(), "assistant", defs.ModelSelection{}, defs.ExecutorSettings{}, defs.ExecutorSettings{}, opt)
			if tt.wantErr != "" {
				if err == nil || err.Error() != tt.wantErr || mutation.sessionSaved {
					t.Fatalf("CreateConversation() error = %v, sessionSaved = %v; want %q before saving", err, mutation.sessionSaved, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			h := startTestConversation(t, store, model, c)
			h.input(t, session.SessionInputModeNormal, "list your tools")
			request := receiveSessionRequest(t, model, c.GetRootSessionID())
			want := slices.Sorted(slices.Values(collaborationToolNames))
			if got := slices.Sorted(slices.Values(requestToolNames(request))); !slices.Equal(got, want) {
				t.Fatalf("request tools=%v, want %v", got, want)
			}
		})
	}
}

// TestConversationAgentSkills 检查不同 Agent 按 SkillNames 拿到的 Skill，以及系统提示里 Skill 说明块的位置和内容。
func TestConversationAgentSkills(t *testing.T) {
	t.Parallel()
	// 1. 准备根 Agent、worker、重开后的 worker 和没有 Skill 的场景。
	for _, tt := range []struct {
		name       string
		agentName  string
		reopen     bool
		noCatalog  bool
		wantSkills []string
	}{
		{
			name:       "root_sees_all_skills",
			wantSkills: []string{"alpha", "beta"},
		},
		{
			name:       "worker_selected_skills",
			agentName:  "worker",
			wantSkills: []string{"beta"},
		},
		{
			name:       "reopened_worker_keeps_skills",
			agentName:  "worker",
			reopen:     true,
			wantSkills: []string{"beta"},
		},
		{
			name:      "empty_catalog_has_no_block",
			noCatalog: true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// 2. 配置 Skill 目录和 Agent 名单，取得目标 Session 的请求。
			store := openConversationDAO(t)
			model := newConversationModel(t)
			// skill 目录有 alpha、beta 两项；assistant 不写 SkillNames，worker 只选 beta。
			opt := conversationOpt(store, model)
			if !tt.noCatalog {
				opt.Definitions.Skills = []*skill.Skill{
					{
						Name:        "alpha",
						Description: "Alpha 技能",
						Path:        "/skills/alpha/SKILL.md",
					},
					{
						Name:        "beta",
						Description: "Beta 技能",
						Path:        "/skills/beta/SKILL.md",
					},
				}
				opt.Definitions.Agents[1].SkillNames = []string{"beta"}
			}
			c, err := CreateConversation(t.Context(), defs.NewConversationID(), "assistant", defs.ModelSelection{}, defs.ExecutorSettings{}, defs.ExecutorSettings{}, opt)
			if err != nil {
				t.Fatal(err)
			}
			h := startTestConversation(t, store, model, c)
			id := c.GetRootSessionID()
			var request modelRequest
			if tt.agentName == "" {
				h.input(t, session.SessionInputModeNormal, "use a skill")
				request = receiveSessionRequest(t, model, id)
			} else {
				id, err = h.spawnForTest(t, h.record(t, c.GetRootSessionID()), spawnCall("spawn-turn", "spawn"), &SpawnAgentParam{
					TaskName:  "survey",
					Message:   "use a skill",
					AgentName: tt.agentName,
				})
				if err != nil {
					t.Fatal(err)
				}
				request = receiveSessionRequest(t, model, id)
			}
			if tt.reopen {
				h.stop(t)
				loaded, err := reopenTestConversation(t, c, opt)
				if err != nil {
					t.Fatal(err)
				}
				h = startTestConversation(t, store, model, loaded)
				if _, err := h.impl().sendMessage(t.Context(), h.record(t, loaded.GetRootSessionID()), &SendMessageParam{
					SessionID: id,
					Mode:      session.SessionInputModeNormal,
					Message:   "use it again",
				}); err != nil {
					t.Fatal(err)
				}
				request = receiveSessionRequest(t, model, id)
			}
			// 3. 核对 Skill 说明块的位置、名字和路径，没有 Skill 时不插入说明块。
			text := requestText(t, request)
			blockStart := strings.Index(text, "<openvaala-skills>")
			if len(tt.wantSkills) == 0 {
				if blockStart >= 0 {
					t.Fatal("empty skill catalog still inserted a skill block")
				}
				return
			}
			instructionsAt := strings.Index(text, "Test ")
			sessionAt := strings.Index(text, "<openvaala-session>")
			if blockStart < 0 || instructionsAt < 0 || !(instructionsAt < blockStart && blockStart < sessionAt) {
				t.Fatalf("skill block position: instructions=%d skills=%d session=%d", instructionsAt, blockStart, sessionAt)
			}
			block := text[blockStart:sessionAt]
			for _, name := range []string{"alpha", "beta"} {
				listed := strings.Contains(block, "- "+name+": ") && strings.Contains(block, "/skills/"+name+"/SKILL.md")
				if listed != slices.Contains(tt.wantSkills, name) {
					t.Fatalf("skill %s listed=%v, want %v in block %q", name, listed, slices.Contains(tt.wantSkills, name), block)
				}
			}
		})
	}
}

// TestConversationSkillToggle 检查切换 Skill 时，忙碌的对话使用旧目录直到该轮结束。
func TestConversationSkillToggle(t *testing.T) {
	for _, busy := range []bool{false, true} {
		t.Run(fmt.Sprintf("busy=%t", busy), func(t *testing.T) {
			store, model := openConversationDAO(t), newConversationModel(t)
			opt := conversationOpt(store, model)
			opt.Definitions.Executors = newTestExecutorProvider([]executor.Executor{
				newRecordingExecutor("local", defs.ExecutorKindVirtual, map[string][]byte{
					"/workspace/local/.agents/skills/pdf/SKILL.md": []byte("---\nname: pdf\ndescription: PDF test skill\n---\nPDF_SKILL_BODY"),
				}),
			})
			opt.Definitions.Agents[0].SkillNames = []string{"pdf"}
			c, err := CreateConversation(t.Context(), defs.NewConversationID(), "assistant", defs.ModelSelection{}, defs.ExecutorSettings{}, defs.ExecutorSettings{}, opt)
			if err != nil {
				t.Fatal(err)
			}
			h := startTestConversation(t, store, model, c)
			var first defs.ItemID
			var request modelRequest
			if busy {
				first = h.input(t, session.SessionInputModeNormal, "hold the old turn")
				request = receiveModelRequest(t, model)
				if !strings.Contains(requestText(t, request), "PDF test skill") {
					t.Fatal("enabled skill missing from the old prompt")
				}
			}
			disabled := *opt.Definitions
			disabled.DisabledSkillNames = []string{"pdf", "openvaala"}
			if pending, err := c.SetDefinitions(t.Context(), &disabled); err != nil || pending != busy {
				t.Fatalf("SetDefinitions() = %t, %v; want pending=%t", pending, err, busy)
			}
			if busy {
				if got := getSkillNames(getRootSkills(t, c)); !slices.Equal(got, []string{"openvaala", "pdf"}) {
					t.Fatalf("busy conversation skills = %v", got)
				}
				request.reply <- modelResponse{text: "old turn done"}
				if finished, _ := h.waitTurnFinished(t, first); finished.Status != defs.TurnStatusCompleted {
					t.Fatalf("old Turn = %v", finished.Status)
				}
			}
			h.waitEvent(t, func(event ConversationEvent) bool { _, ok := event.(*ConversationReconfigured); return ok })
			if got := getRootDetails(t, c).Skills; len(got) != 0 {
				t.Fatalf("disabled Session details list %v", got)
			}
			if got := getRootSkills(t, c); len(got) != 0 {
				t.Fatalf("disabled runtime catalog = %v", got)
			}
			catalog, err := c.GetSessionSkills("", true)
			if err != nil || len(catalog) != 2 || catalog[0].Name != "openvaala" || !catalog[0].Disabled || catalog[1].Name != "pdf" || !catalog[1].Disabled {
				t.Fatalf("management catalog = %v, %v; want disabled openvaala and pdf", catalog, err)
			}
			invalid := *opt.Definitions
			invalid.Agents = slices.Clone(invalid.Agents)
			invalid.Agents[0] = invalid.Agents[0].Clone()
			invalid.Agents[0].SkillNames = []string{"missing"}
			invalid.DisabledSkillNames = []string{"missing"}
			if _, err := c.SetDefinitions(t.Context(), &invalid); err == nil || !strings.Contains(err.Error(), `agent "assistant" uses skill "missing", which is not configured`) {
				t.Fatalf("missing whitelist entry = %v", err)
			}
			if id, err := c.HandleInput(t.Context(), conversationInput(session.SessionInputModeNormal, "/skill:pdf")); id != "" || err == nil || err.Error() != `skill "pdf" is not available for agent "assistant"` {
				t.Fatalf("disabled reference = %q, %v", id, err)
			}
			plain := h.input(t, session.SessionInputModeNormal, "/pdf")
			request = receiveModelRequest(t, model)
			text := requestText(t, request)
			if !strings.Contains(text, "/pdf") || strings.Contains(text, "PDF test skill") || strings.Contains(text, "PDF_SKILL_BODY") {
				t.Fatalf("disabled skill did not reach the model as plain text: %s", text)
			}
			request.reply <- modelResponse{text: "plain turn done"}
			h.waitTurnFinished(t, plain)
			if _, err := c.SetDefinitions(t.Context(), opt.Definitions); err != nil {
				t.Fatal(err)
			}
			h.waitEvent(t, func(event ConversationEvent) bool { _, ok := event.(*ConversationReconfigured); return ok })
			withSkill := h.input(t, session.SessionInputModeNormal, "/skill:pdf")
			request = receiveModelRequest(t, model)
			if !strings.Contains(requestText(t, request), "PDF_SKILL_BODY") {
				t.Fatal("re-enabled skill body missing from model request")
			}
			request.reply <- modelResponse{text: "skill turn done"}
			if finished, _ := h.waitTurnFinished(t, withSkill); finished.Status != defs.TurnStatusCompleted {
				t.Fatalf("re-enabled skill Turn = %v", finished.Status)
			}
		})
	}
}

// TestConversationSystemInstructions 检查 Agent 指令、Skill、Executor 和 Session 说明拼成的完整系统消息。
func TestConversationSystemInstructions(t *testing.T) {
	// 1. 分别准备执行环境、Skill 和主 Agent 指令。
	const rootInstructions = "Coordinate the team.\nReview the results."
	for _, tt := range []struct {
		name             string
		catalogs         bool
		rootInstructions string
		spawnAgent       bool
	}{
		{name: "single_executor"},
		{
			name:     "skills_and_executors",
			catalogs: true,
		},
		{
			name:             "root_instructions_before_skills",
			catalogs:         true,
			rootInstructions: rootInstructions,
		},
		{
			name:             "spawned_agent_does_not_receive_root_instructions",
			rootInstructions: rootInstructions,
			spawnAgent:       true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store, model := openConversationDAO(t), newConversationModel(t)
			opt := conversationOpt(store, model)
			opt.Definitions.Agents[0].Instructions = "Keep 100% <literal>\nnext"
			opt.Definitions.Agents[0].RootInstructions = tt.rootInstructions
			opt.Definitions.Executors = newTestExecutorProvider(newTestExecutors("local"))
			want := "Keep 100% <literal>\nnext"
			if tt.rootInstructions != "" {
				want += "\n" + tt.rootInstructions
			}
			if tt.catalogs {
				opt.Definitions.Skills = []*skill.Skill{{
					Name:        "alpha",
					Description: "Alpha 技能",
					Path:        "/skills/alpha/SKILL.md",
				}}
				opt.Definitions.Executors = newTestExecutorProvider(newTestExecutors("local", "sandbox"))
				want += "\n<openvaala-skills>\n以下 skill 为特定任务提供说明。任务符合某项描述时，先用 read_file 完整读取它的 SKILL.md 再行动（条目带 executor 时，调用 read_file 传入同一 executor）；SKILL.md 中的相对路径以其所在目录为基准。\n- alpha: Alpha 技能\n  path: /skills/alpha/SKILL.md\n</openvaala-skills>"
			}
			want += "\n<openvaala-executors>\nExecutor 是工具实际运行的环境（一台机器或一个虚拟环境），各自有独立的文件系统和命令行：读写文件和运行命令只作用于所选 Executor，不同 Executor 之间的文件互不可见。可在多个 Executor 上运行的工具带有 executor 参数，用它选择执行位置；省略时使用参数说明中的默认 Executor。\n默认 Executor 不提供的多来源工具必须显式指定 executor，单来源工具无需指定。动态接入的客户端环境不在本列表内，可用 list_executors 查看。\n修改文件前，先用 read_file 读取目标文件，收到结果后再修改。回复中引用工作区文件时使用 Markdown 链接，例如 [src/a.go:12](src/a.go#L12)。\n- local（默认）: local 测试环境\n  workspace: /workspace/local\n"
			if tt.catalogs {
				want += "- sandbox: sandbox 测试环境\n  workspace: /workspace/sandbox\n"
			}
			want += "</openvaala-executors>"
			// 2. 启动对话并提交输入，核对模型收到的完整系统消息。
			c, err := CreateConversation(t.Context(), defs.NewConversationID(), "assistant", defs.ModelSelection{}, defs.ExecutorSettings{}, defs.ExecutorSettings{}, opt)
			if err != nil {
				t.Fatal(err)
			}
			h := startTestConversation(t, store, model, c)
			h.input(t, session.SessionInputModeNormal, "hello")
			request := receiveSessionRequest(t, model, c.GetRootSessionID())
			want += "\n<openvaala-session>\nSessionID: " + string(c.GetRootSessionID()) + "\nTaskName: \nParentSessionID: \n</openvaala-session>"
			message := request.body["messages"].([]any)[0].(map[string]any)
			if message["role"] != "system" || message["content"] != want {
				t.Fatalf("system = %#v, want %q", message, want)
			}
			// 3. 派出同名子 Agent，核对子会话只收到通用指令。
			if tt.spawnAgent {
				request.reply <- modelResponse{calls: []llmkit.ToolCall{{
					ID:        "review-call",
					Name:      "spawn_agent",
					Arguments: `{"agent_name":"assistant","task_name":"review","message":"Review this.","notify_on_finish":false}`,
				}}}
				root, spawned := receiveRootAndTask(t, model, "review")
				root.reply <- modelResponse{text: "delegated"}
				spawned.reply <- modelResponse{text: "reviewed"}
				message := spawned.body["messages"].([]any)[0].(map[string]any)
				instructions, _ := message["content"].(string)
				if message["role"] != "system" || !strings.HasPrefix(instructions, "Keep 100% <literal>\nnext\n") || strings.Contains(instructions, tt.rootInstructions) {
					t.Fatalf("spawned system message = %#v", message)
				}
			}
		})
	}
}

// TestConversationExecutorInstructions 检查系统提示里 Executor 说明块的位置，以及多个 Executor 时工具带 executor 参数。
func TestConversationExecutorInstructions(t *testing.T) {
	// 1. 分别配置一个或两个 Executor。
	for _, tt := range []struct {
		name        string
		executorIDs []string
	}{
		{
			name:        "two_executors_listed",
			executorIDs: []string{"local", "sandbox"},
		},
		{
			name:        "single_executor_listed",
			executorIDs: []string{"local"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// 2. 读取模型请求，核对说明块顺序、默认 Executor 和 executor 参数枚举。
			store := openConversationDAO(t)
			model := newConversationModel(t)
			opt := conversationOpt(store, model)
			opt.Definitions.Skills = []*skill.Skill{{
				Name:        "alpha",
				Description: "Alpha 技能",
				Path:        "/skills/alpha/SKILL.md",
			}}
			opt.Definitions.Executors = newTestExecutorProvider(newTestExecutors(tt.executorIDs...))
			c, err := CreateConversation(t.Context(), defs.NewConversationID(), "assistant", defs.ModelSelection{}, defs.ExecutorSettings{}, defs.ExecutorSettings{}, opt)
			if err != nil {
				t.Fatal(err)
			}
			h := startTestConversation(t, store, model, c)
			h.input(t, session.SessionInputModeNormal, "where am I")
			text := requestText(t, receiveSessionRequest(t, model, c.GetRootSessionID()))
			skillsEnd := strings.Index(text, "</openvaala-skills>")
			executorsAt := strings.Index(text, "<openvaala-executors>")
			sessionAt := strings.Index(text, "<openvaala-session>")
			if skillsEnd < 0 || !(skillsEnd < executorsAt && executorsAt < sessionAt) {
				t.Fatalf("executor block position: skills end=%d executors=%d session=%d", skillsEnd, executorsAt, sessionAt)
			}
			if !strings.Contains(text, "- local（默认）: local 测试环境") || !strings.Contains(text, "先用 read_file 读取目标文件，收到结果后再修改") {
				t.Fatalf("executor instructions missing: %s", text)
			}
			if strings.Contains(text, `"executor":`) != (len(tt.executorIDs) > 1) {
				t.Fatalf("executor parameter does not match configured environments: %s", text)
			}
			if len(tt.executorIDs) > 1 && !strings.Contains(text, `"enum":["local","sandbox"]`) {
				t.Fatalf("executor instructions or parameter missing: %s", text)
			}
		})
	}
}

// newMemoryTestExecutors 返回 virtual 的 local、buildbox 和内置的 memory，顺序同加载配置时的 local、memory、自定义 Executor。
func newMemoryTestExecutors(memoryDirectory string) []executor.Executor {
	// 1. local、memory、buildbox 依次排列；memory 没有目录。
	executors := newTestExecutors("local", "buildbox")
	return []executor.Executor{executors[0], newMemoryTestExecutor(memoryDirectory), executors[1]}
}

// newMemoryTestExecutor 创建记忆根目录为 memoryDirectory 的 memory Executor。
func newMemoryTestExecutor(memoryDirectory string) executor.Executor {
	// 1. 用内置的 memory 定义创建 Executor。
	return executor.NewMemoryExecutor(executor.NewMemoryExecutorOpt(&defs.ExecutorDefinition{
		ID:          defs.MemoryExecutorID,
		Kind:        defs.ExecutorKindMemory,
		Description: prompt.MemoryExecutorDescription,
	}, memoryDirectory))
}

// TestConversationMemoryExecutor 检查 memory 环境是否出现由对话的可用 Executor 决定，项目记忆跟着默认 Executor 走。
func TestConversationMemoryExecutor(t *testing.T) {
	t.Parallel()
	// 1. 列出关掉记忆、默认开着、默认 Executor 不是 local 的场景。
	tests := []struct {
		name     string
		settings defs.ExecutorSettings
		// wantProjectDirectory 是项目记忆目录相对记忆根目录的路径；为空表示这个对话没有 memory 环境。
		wantProjectDirectory string
		// wantExecutorEnum 是 executor 参数的取值范围；为空表示只有一个环境，工具没有 executor 参数。
		wantExecutorEnum string
		// wantCommandExecutorEnum 是命令工具 executor 参数的取值范围，不含 memory；为空表示不检查。
		wantCommandExecutorEnum string
		// wantExecutorIDs 是对话详情里的 Executor，按顺序。
		wantExecutorIDs []string
		// hasChildAgent 是否再检查子 Agent 的 Session 也带着 memory？
		hasChildAgent bool
	}{
		{
			name:            "memory_not_in_executor_ids",
			settings:        defs.ExecutorSettings{ExecutorIDs: []string{"local"}},
			wantExecutorIDs: []string{"local"},
		},
		{
			name:                    "empty_executor_ids_enable_memory",
			wantProjectDirectory:    filepath.Join("projects", "local", "-workspace-local"),
			wantExecutorEnum:        `"enum":["local","buildbox","memory"]`,
			wantExecutorIDs:         []string{"local", "buildbox", "memory"},
			hasChildAgent:           true,
			wantCommandExecutorEnum: `"enum":["local","buildbox"]`,
		},
		{
			name:                 "memory_follows_first_available_executor",
			settings:             defs.ExecutorSettings{ExecutorIDs: []string{"memory", "buildbox"}},
			wantProjectDirectory: filepath.Join("projects", "buildbox", "-workspace-buildbox"),
			wantExecutorEnum:     `"enum":["buildbox","memory"]`,
			wantExecutorIDs:      []string{"buildbox", "memory"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// 2. 记忆根目录下放好两份 MEMORY.md，按设置创建对话并发第一条输入。
			store, model := openConversationDAO(t), newConversationModel(t)
			opt := conversationOpt(store, model)
			memoryDirectory := t.TempDir()
			executors := newMemoryTestExecutors(memoryDirectory)
			opt.Definitions.Executors = newTestExecutorProvider(executors)
			writeTestFile(t, filepath.Join(memoryDirectory, "user", "MEMORY.md"), "- 回复用中文")
			if tt.wantProjectDirectory != "" {
				writeTestFile(t, filepath.Join(memoryDirectory, tt.wantProjectDirectory, "MEMORY.md"), "- 测试用 table-driven")
			}
			c, err := CreateConversation(t.Context(), defs.NewConversationID(), "assistant", defs.ModelSelection{}, tt.settings, defs.ExecutorSettings{}, opt)
			if err != nil {
				t.Fatal(err)
			}
			h := startTestConversation(t, store, model, c)
			details, err := c.GetSessionDetails(t.Context(), c.GetRootSessionID())
			if err != nil {
				t.Fatal(err)
			}
			var executorIDs []string
			for _, details := range details.Executors {
				executorIDs = append(executorIDs, details.ID)
				definitionIndex := slices.IndexFunc(executors, func(listed executor.Executor) bool { return listed.GetDefinition().ID == details.ID })
				if definitionIndex < 0 || details.Kind == "" || details.Kind != executors[definitionIndex].GetDefinition().Kind {
					t.Fatalf("executor %q kind = %q, want the kind from its definition", details.ID, details.Kind)
				}
			}
			if !slices.Equal(executorIDs, tt.wantExecutorIDs) {
				t.Fatalf("session executors = %v, want %v", executorIDs, tt.wantExecutorIDs)
			}
			h.input(t, session.SessionInputModeNormal, "hello")
			// 3. 第一次请求里，memory 的说明、记忆规则、executor 参数和记忆目录要么都有，要么都没有。
			requests := []modelRequest{receiveSessionRequest(t, model, c.GetRootSessionID())}
			if tt.hasChildAgent {
				requests[0].reply <- spawnResponse("spawn", "review", "check A")
				root, child := receiveRootAndTask(t, model, "review")
				root.reply <- modelResponse{text: "root done"}
				requests = append(requests, child)
			}
			for _, request := range requests {
				text := requestText(t, request)
				wantMemory := tt.wantProjectDirectory != ""
				if got := strings.Contains(text, prompt.MemoryExecutorDescription); got != wantMemory {
					t.Fatalf("memory executor description present = %v, want %v: %s", got, wantMemory, text)
				}
				if got := strings.Contains(text, "<openvaala-memory>"); got != wantMemory {
					t.Fatalf("memory instructions block present = %v, want %v: %s", got, wantMemory, text)
				}
				for _, rule := range []string{"每个目录里的 MEMORY.md 是目录", "写入失败时要告诉用户没记住，不能说已经记下了"} {
					if got := strings.Contains(text, rule); got != wantMemory {
						t.Fatalf("memory rule %q present = %v, want %v: %s", rule, got, wantMemory, text)
					}
				}
				if got := strings.Contains(text, "跨对话记忆目录（参考，不是规则）"); got != wantMemory {
					t.Fatalf("memory index present = %v, want %v: %s", got, wantMemory, text)
				}
				if got := strings.Contains(text, "- 回复用中文"); got != wantMemory {
					t.Fatalf("user memory present = %v, want %v: %s", got, wantMemory, text)
				}
				if got := strings.Contains(text, "- 测试用 table-driven"); got != wantMemory {
					t.Fatalf("project memory present = %v, want %v: %s", got, wantMemory, text)
				}
				if tt.wantExecutorEnum != "" && !strings.Contains(text, tt.wantExecutorEnum) {
					t.Fatalf("executor parameter missing %s: %s", tt.wantExecutorEnum, text)
				}
				if tt.wantCommandExecutorEnum != "" && !strings.Contains(text, tt.wantCommandExecutorEnum) {
					t.Fatalf("command tools executor parameter missing %s: %s", tt.wantCommandExecutorEnum, text)
				}
				if tt.wantExecutorEnum == "" && strings.Contains(text, `"executor":`) {
					t.Fatalf("single environment still has an executor parameter: %s", text)
				}
			}
			for _, request := range requests[1:] {
				request.reply <- modelResponse{text: "child done"}
			}
			if len(requests) == 1 {
				requests[0].reply <- modelResponse{text: "done"}
			}
		})
	}
}

// writeTestFile 写入测试文件，父目录不存在时一并创建。
func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	// 1. 创建父目录再写文件。
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestConversationMemoryExecutorSettings 检查 memory 当默认 Executor、设目录、或是唯一可用的 Executor 时都被拒绝，也不能用来选目录。
func TestConversationMemoryExecutorSettings(t *testing.T) {
	// 1. 列出三种无效设置，以及对 memory 选目录和列子目录的调用。
	tests := []struct {
		name string
		run  func(t *testing.T) error
	}{
		{
			name: "memory_as_default_executor",
			run:  createMemoryConversation(defs.ExecutorSettings{DefaultExecutorID: defs.MemoryExecutorID}),
		},
		{
			name: "memory_with_workspace_directory",
			run: createMemoryConversation(defs.ExecutorSettings{
				WorkspaceDirectories: map[string]string{defs.MemoryExecutorID: "/memory"},
			}),
		},
		{
			name: "memory_is_the_only_executor",
			run:  createMemoryConversation(defs.ExecutorSettings{ExecutorIDs: []string{defs.MemoryExecutorID}}),
		},
		{
			name: "resolve_workspace_directory",
			run: func(t *testing.T) error {
				_, err := ResolveWorkspaceDirectory(t.Context(), newMemoryTestExecutors(t.TempDir()), defs.MemoryExecutorID, "/", "")
				return err
			},
		},
		{
			name: "list_workspace_directories",
			run: func(t *testing.T) error {
				_, err := GetWorkspaceDirectories(t.Context(), newMemoryTestExecutors(t.TempDir()), defs.MemoryExecutorID, "/", "")
				return err
			},
		},
	}
	// 2. 每项都要返回 ErrInvalidExecutorSettings。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.run(t); !errors.Is(err, ErrInvalidExecutorSettings) {
				t.Fatalf("error = %v, want %v", err, ErrInvalidExecutorSettings)
			}
		})
	}
}

// createMemoryConversation 返回用给定设置创建带 memory Executor 的对话、并交回创建错误的测试函数。
func createMemoryConversation(settings defs.ExecutorSettings) func(t *testing.T) error {
	// 1. 记忆根目录用临时目录，创建对话并返回创建的错误。
	return func(t *testing.T) error {
		store, model := openConversationDAO(t), newConversationModel(t)
		opt := conversationOpt(store, model)
		opt.Definitions.Executors = newTestExecutorProvider(newMemoryTestExecutors(t.TempDir()))
		_, err := CreateConversation(t.Context(), defs.NewConversationID(), "assistant", defs.ModelSelection{}, settings, defs.ExecutorSettings{}, opt)
		return err
	}
}

// TestConversationReopenChildTurns 检查重开后继续未完成的子任务、不重放已完成的子任务。
func TestConversationReopenChildTurns(t *testing.T) {
	t.Parallel()
	// 1. 准备已完成或还有未完成任务的子 Session，停止对话、关闭并重新打开存储。
	for _, tt := range []struct {
		name      string
		completed bool
	}{
		{name: "reopen_with_unfinished_child"},
		{
			name:      "list_agents_after_reopen",
			completed: true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store := openConversationDAOAt(t, t.TempDir())
			model := newConversationModel(t)
			c := createTestConversation(t, store, model)
			h := startTestConversation(t, store, model, c)
			rootRecord := h.record(t, c.GetRootSessionID())
			childID, err := h.spawnForTest(t, rootRecord, spawnCall("spawn-turn", "child"), &SpawnAgentParam{
				TaskName: "review",
				Message:  "saved task",
			})
			if err != nil {
				t.Fatal(err)
			}
			request := receiveSessionRequest(t, model, childID)
			if tt.completed {
				request.reply <- modelResponse{text: "saved final"}
				receiveSessionRequest(t, model, c.GetRootSessionID()).reply <- modelResponse{text: "saved root reply"}
				h.nextTurnFinished(t)
			} else if _, err := h.impl().sendMessage(t.Context(), rootRecord, &SendMessageParam{
				SessionID: childID,
				Mode:      session.SessionInputModeNormal,
				Message:   "queued task",
			}); err != nil {
				t.Fatal(err)
			}
			h.stop(t)
			if err := store.database.Close(); err != nil {
				t.Fatal(err)
			}
			reopened := openConversationDAOAt(t, store.root)
			loaded, err := reopenTestConversation(t, c, conversationOpt(reopened, model))
			if err != nil {
				t.Fatal(err)
			}
			// 2. 对话启动后，未完成的子任务续跑原轮，排队输入不作为本轮开场。
			requireNoModelRequest(t, model)
			loadedHarness := startTestConversation(t, reopened, model, loaded)
			listed, err := loadedHarness.c.ListAgents(t.Context(), loaded.GetRootSessionID(), &ListAgentsParam{})
			agents := listed.Agents
			if err != nil || len(agents) != 1 || agents[0].Session.ID != childID {
				t.Fatalf("restored=%+v %v", agents, err)
			}
			status := agents[0].Status
			if !tt.completed {
				retry := receiveSessionRequest(t, model, childID)
				if status.State != session.SessionStateRunning || status.ActiveTurnID == "" || !strings.Contains(requestJSON(retry), "saved task") || strings.Contains(requestJSON(retry), "queued task") {
					t.Fatalf("restored child=%+v, request=%s", status, requestJSON(retry))
				}
				return
			}
			if status.State != session.SessionStateStopped || status.LastTurnID == "" || status.LastTurnStatus != defs.TurnStatusCompleted {
				t.Fatalf("completed child=%+v", status)
			}
			history, err := loaded.ReadSessionHistory(t.Context(), loaded.GetRootSessionID(), &SessionHistoryParam{
				SessionID: childID,
				Limit:     20,
			})
			if err != nil || len(history.Items) == 0 {
				t.Fatalf("saved history=%+v %v", history, err)
			}
			requireNoModelRequest(t, model)
			// 3. 提交新的根输入，检查正常完成且没有启动历史子 Session。
			id := loadedHarness.input(t, session.SessionInputModeNormal, "new explicit input")
			receiveSessionRequest(t, model, loaded.GetRootSessionID()).reply <- modelResponse{text: "new reply"}
			if finished, _ := loadedHarness.waitTurnFinished(t, id); finished.Status != defs.TurnStatusCompleted {
				t.Fatalf("finished=%+v", finished)
			}
			if _, found := loadedHarness.impl().runningSessions.Load(childID); found {
				t.Fatal("new root input restarted historical child")
			}
		})
	}
}

// conversationHarness 是运行中的测试对话，带着收集好的全部事件和根 Session 事件。
type conversationHarness struct {
	store *conversationStore
	model *conversationModel
	c     Conversation
	// events 是根 Session 的事件，由转发任务从 Run 的全部事件里拆出。
	events chan session.SessionEvent
	// allEvents 是 Run 发出的全部事件。
	allEvents chan ConversationEvent
	// cancel 取消 Run 的 ctx。
	cancel context.CancelFunc
	// done 收 Run 的返回值。
	done chan error
	// runErr 是 stop 第一次等到的 Run 返回值。
	runErr error
	// ended 是否已经调用过 stop？
	ended bool
}

// startTestConversation 启动测试对话，收集全部事件和根 Session 事件，等根 Session 首次启动后返回。
func startTestConversation(t *testing.T, store *conversationStore, model *conversationModel, c Conversation) *conversationHarness {
	t.Helper()
	// 1. 创建运行上下文和带缓冲的事件通道。
	ctx, cancel := context.WithCancel(t.Context())
	h := &conversationHarness{
		store:     store,
		model:     model,
		c:         c,
		events:    make(chan session.SessionEvent, 4096),
		allEvents: make(chan ConversationEvent, 4096),
		cancel:    cancel,
		done:      make(chan error, 1),
	}
	// 2. 启动 Run 和事件转发，分别收集全部事件和根 Session 事件。
	conversationEvents := make(chan ConversationEvent)
	go func() { h.done <- c.Run(ctx, conversationEvents) }()
	go func() {
		for event := range conversationEvents {
			h.allEvents <- event
			if sessionEvent, ok := event.(*ConversationSessionEvent); ok && sessionEvent.SessionID == c.GetRootSessionID() {
				h.events <- sessionEvent.Event
			}
		}
		close(h.allEvents)
		close(h.events)
	}()
	// 3. 登记测试清理，等根 Session 首次启动。
	t.Cleanup(func() { h.stop(t) })
	<-h.impl().rootStarted
	return h
}

// waitEvent 读到匹配的对话事件为止，返回它和之前读到的事件。
func (h *conversationHarness) waitEvent(t *testing.T, match func(ConversationEvent) bool) (ConversationEvent, []ConversationEvent) {
	t.Helper()
	// 1. 五秒内逐条读取全部事件，事件关闭或超时时结束测试。
	var seen []ConversationEvent
	timeout := time.After(5 * time.Second)
	for {
		select {
		case event, open := <-h.allEvents:
			if !open {
				t.Fatalf("events closed before match; seen %d", len(seen))
			}
			if match(event) {
				return event, seen
			}
			seen = append(seen, event)
		case <-timeout:
			t.Fatalf("event did not arrive; seen %d", len(seen))
		}
	}
}

// impl 返回测试对话的实现实例。
func (h *conversationHarness) impl() *conversationImpl {
	// 1. 把 Conversation 转成实现类型。
	return h.c.(*conversationImpl)
}

// stop 取消对话并等待 Run 返回。
func (h *conversationHarness) stop(t *testing.T) error {
	t.Helper()
	// 1. 首次调用取消对话并等待 Run 返回，重复调用返回保存的结果。
	if !h.ended {
		h.cancel()
		h.runErr = waitRunDone(t, h.done)
		h.ended = true
	}
	return h.runErr
}

// record 取得测试对话内存里的 Session 记录。
func (h *conversationHarness) record(t *testing.T, id defs.SessionID) defs.Session {
	t.Helper()
	// 1. 从 sessionRecords 读取指定 Session，找不到时结束测试。
	record, found := h.impl().sessionRecords.Load(id)
	if !found {
		t.Fatalf("Session %s not found", id)
	}
	return record
}

// input 提交用户文本输入，返回接收的 ItemID。
func (h *conversationHarness) input(t *testing.T, mode session.SessionInputMode, text string) defs.ItemID {
	t.Helper()
	// 1. 提交指定模式的用户文本，检查接收成功且 ItemID 非空。
	id, err := h.c.HandleInput(t.Context(), conversationInput(mode, text))
	if err != nil || id == "" {
		t.Fatalf("HandleInput=%s %v", id, err)
	}
	return id
}

// nextTurnFinished 读取根 Session 下一个 Turn 结束事件，并返回期间完成的消息文本。
func (h *conversationHarness) nextTurnFinished(t *testing.T) (*session.SessionTurnFinished, []string) {
	t.Helper()
	// 1. 不指定输入 ID，等下一个根 Turn 结束。
	return h.waitTurnFinished(t, "")
}

// waitTurnFinished 等读入了 itemID 的根 Turn 结束，返回结束事件和期间完成的消息文本。
func (h *conversationHarness) waitTurnFinished(t *testing.T, itemID defs.ItemID) (*session.SessionTurnFinished, []string) {
	t.Helper()
	// 1. 五秒内收集已完成的消息，遇到 InputItems 含 itemID 的 Turn 结束事件时返回；itemID 为空时任一轮都算。
	var completed []string
	timeout := time.After(5 * time.Second)
	for {
		select {
		case event, open := <-h.events:
			if !open {
				t.Fatalf("events closed before Turn of %s finished", itemID)
			}
			switch event := event.(type) {
			case *session.SessionAgentEvent:
				if event.Event.Type == agent.AgentEventItemCompleted && event.Event.Item != nil {
					completed = append(completed, itemText(event.Event.Item))
				}
			case *session.SessionTurnFinished:
				if itemID == "" || slices.Contains(defs.GetItemIDs(event.InputItems), itemID) {
					return event, completed
				}
			}
		case <-timeout:
			t.Fatalf("Turn of %s did not finish", itemID)
		}
	}
}

// ackUntilTurnFinished 一路用 ack 回复模型请求，直到读入了 itemID 的根 Turn 结束。
func (h *conversationHarness) ackUntilTurnFinished(t *testing.T, itemID defs.ItemID) *session.SessionTurnFinished {
	t.Helper()
	// 1. 五秒内用 ack 回复收到的模型请求，等到读入了 itemID 的根 Turn 结束事件时返回，超时结束测试。
	timeout := time.After(5 * time.Second)
	for {
		select {
		case request := <-h.model.requests:
			request.reply <- modelResponse{text: "ack"}
		case event := <-h.events:
			if finished, ok := event.(*session.SessionTurnFinished); ok && slices.Contains(defs.GetItemIDs(finished.InputItems), itemID) {
				return finished
			}
		case <-timeout:
			t.Fatalf("Turn of %s did not finish", itemID)
		}
	}
}

// waitAgentEvent 等根 Session 发出指定类型、指定 Item 种类的 Agent 事件。
func (h *conversationHarness) waitAgentEvent(t *testing.T, eventType agent.AgentEventType, kind defs.ItemKind) {
	t.Helper()
	// 1. 五秒内读取根 Session 事件，直到 Agent 事件类型和 Item 种类都匹配。
	timeout := time.After(5 * time.Second)
	for {
		select {
		case event := <-h.events:
			if agentEvent, ok := event.(*session.SessionAgentEvent); ok && agentEvent.Event.Type == eventType &&
				agentEvent.Event.Item != nil && agentEvent.Event.Item.Kind == kind {
				return
			}
		case <-timeout:
			t.Fatalf("Agent event %s of %s did not arrive", eventType, kind)
		}
	}
}

// waitRunDone 等待对话 Run 返回。
func waitRunDone(t *testing.T, done <-chan error) error {
	t.Helper()
	// 1. 五秒内等 Run 的返回值，超时结束测试。
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("Conversation did not stop")
		return nil
	}
}

// conversationStore 是测试用的 SQLite 记录、文件日志和在它们上面建的 DAO。
type conversationStore struct {
	root     string
	query    dao.Query
	mutation dao.Mutation
	database storagesqlite.Database
	// logs 是 DAO 底下的日志存储，测试直接读日志原始行时用。
	logs storage.LogStorage
}

// openConversationDAO 在临时目录创建对话测试存储。
func openConversationDAO(t *testing.T) *conversationStore {
	t.Helper()
	// 1. 创建内存记录库和独立的文件日志目录。
	return openConversationDAOWithDatabase(t, t.TempDir(), storagesqlite.NewMemoryDatabaseOpt(dao.RecordNamespaces()...))
}

// openConversationDAOAt 打开指定目录下的测试记录和日志存储，登记测试结束时关闭数据库。
func openConversationDAOAt(t *testing.T, root string) *conversationStore {
	t.Helper()
	// 1. 使用可关闭后重开的记录库及日志目录。
	return openConversationDAOWithDatabase(t, root, storagesqlite.NewDatabaseOpt(filepath.Join(root, "records.db"), dao.RecordNamespaces()...))
}

// openConversationDAOWithDatabase 打开记录库和文件日志，再交给 DAO。
func openConversationDAOWithDatabase(t *testing.T, root string, databaseOpt *storagesqlite.DatabaseOpt) *conversationStore {
	t.Helper()
	// 1. 打开记录库和日志，登记关闭操作。
	database, err := storagesqlite.OpenDatabase(databaseOpt)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	logs, err := storagefile.NewLogStorage(storagefile.NewLogStorageOpt(filepath.Join(root, "logs")))
	if err != nil {
		t.Fatal(err)
	}
	q, m, err := dao.NewDAO(dao.NewDAOOpt(database.Record(), logs, database.Log()))
	if err != nil {
		t.Fatal(err)
	}
	return &conversationStore{
		root:     root,
		query:    q,
		mutation: m,
		database: database,
		logs:     logs,
	}
}

// conversationOpt 组装测试对话的依赖：DAO、测试定义和图片大小上限。
func conversationOpt(store *conversationStore, model *conversationModel) *ConversationOpt {
	// 1. 填入 DAO、测试定义和 500 KiB 图片上限。
	return &ConversationOpt{
		Query:         store.query,
		Mutation:      store.mutation,
		Definitions:   conversationDefinitions(model),
		MaxImageBytes: 500 << 10,
	}
}

// reopenTestConversation 按保存的对话记录重新打开测试对话，返回还没启动的实例。
func reopenTestConversation(t *testing.T, c Conversation, opt *ConversationOpt) (Conversation, error) {
	t.Helper()
	// 1. 用 opt.Query 读取对话记录，按记录里的 Executor 设置重新打开。
	record, found, err := opt.Query.GetConversation(t.Context(), c.GetID())
	if err != nil || !found {
		t.Fatalf("GetConversation(%s) = %v, %v", c.GetID(), found, err)
	}
	return GetConversation(t.Context(), record, record.ExecutorSettings, opt)
}

// conversationDefinitions 返回测试用的 Agent 和模型定义，模型都指向受控模型服务。
func conversationDefinitions(model *conversationModel) *ConversationDefinitions {
	// 1. 创建 assistant、worker 两个 Agent 和四个模型定义，填写测试连接、窗口和强度；默认没有 Executor。
	return &ConversationDefinitions{
		Executors: newTestExecutorProvider(nil),
		Agents: []*agent.AgentDefinition{
			{
				Name:         "assistant",
				Description:  "主 Agent",
				Instructions: "Test assistant",
				Model: defs.ModelRef{
					ProviderID: "test",
					ModelID:    "test",
				},
			},
			{
				Name:         "worker",
				Description:  "只读调查",
				Instructions: "Test worker",
				Model: defs.ModelRef{
					ProviderID: "test",
					ModelID:    "worker-model",
				},
			},
		},
		Models: []*defs.ModelDefinition{
			newTestModel(&llmkit.Target{
				Protocol: llmkit.ProtocolOpenAIChat,
				BaseURL:  model.server.URL,
				Model:    "test",
			}, 0),
			newTestModel(&llmkit.Target{
				Protocol: llmkit.ProtocolOpenAIChat,
				BaseURL:  model.server.URL,
				Model:    "worker-model",
			}, 0),
			&defs.ModelDefinition{
				Ref: defs.ModelRef{
					ProviderID: "test",
					ModelID:    "other",
				},
				Target: &llmkit.Target{
					Protocol: llmkit.ProtocolOpenAIChat,
					BaseURL:  model.server.URL,
					Model:    "other-upstream",
				},
				ContextWindow:          64000,
				ReasoningEfforts:       []string{"low", "high"},
				DefaultReasoningEffort: "low",
			},
			&defs.ModelDefinition{
				Ref: defs.ModelRef{
					ProviderID: "test",
					ModelID:    "third",
				},
				Target: &llmkit.Target{
					Protocol: llmkit.ProtocolOpenAIChat,
					BaseURL:  model.server.URL,
					Model:    "third-upstream",
				},
				ReasoningEfforts:       []string{"high", "medium"},
				DefaultReasoningEffort: "medium",
			},
		},
	}
}

// newTestModel 创建带连接参数和上下文窗口的测试模型。
func newTestModel(target *llmkit.Target, window int) *defs.ModelDefinition {
	// 1. 用 test/<上游模型名> 作为引用，填入连接和窗口；窗口为 0 时不压缩。
	return &defs.ModelDefinition{
		Ref: defs.ModelRef{
			ProviderID: "test",
			ModelID:    target.Model,
		},
		Target:        target,
		ContextWindow: window,
	}
}

// createTestConversation 创建根 Agent 为 assistant 的测试对话。
func createTestConversation(t *testing.T, store *conversationStore, model *conversationModel) Conversation {
	t.Helper()
	// 1. 用默认模型和空的 Executor 设置创建对话，失败时结束测试。
	c, err := CreateConversation(t.Context(), defs.NewConversationID(), "assistant", defs.ModelSelection{}, defs.ExecutorSettings{}, defs.ExecutorSettings{}, conversationOpt(store, model))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// conversationInput 创建用户文本输入。
func conversationInput(mode session.SessionInputMode, text string) *ConversationInput {
	// 1. 填写输入模式、用户地址和文本内容。
	return &ConversationInput{
		Mode: mode,
		From: &defs.Address{
			Kind: defs.IdentityUser,
			ID:   "user",
		},
		Content: []*defs.Content{
			{
				Kind: defs.ContentText,
				Text: &defs.TextContent{Text: text},
			},
		},
	}
}

// modelRequest 是受控模型服务收到的一次请求，测试往 reply 里写回复。
type modelRequest struct {
	body  map[string]any
	reply chan modelResponse
}

// modelResponse 是测试给受控模型服务的一次回复。
type modelResponse struct {
	// text、reasoning、calls 依次写成文本、推理和工具调用增量。
	text      string
	reasoning string
	calls     []llmkit.ToolCall
	// status 非 0 时直接回这个 HTTP 错误码。
	status int
	// hold 是否写完增量后挂住流，直到请求取消？
	hold bool
}

// conversationModel 是按测试指令回复的模型 HTTP 服务，收到的请求按顺序放进 requests。
type conversationModel struct {
	server   *httptest.Server
	requests chan modelRequest
}

// newConversationModel 启动按测试指令回复的模型 HTTP 服务。
func newConversationModel(t *testing.T) *conversationModel {
	t.Helper()
	// 1. 创建请求队列，启动 HTTP 服务并登记测试结束时关闭。
	model := &conversationModel{requests: make(chan modelRequest, 128)}
	model.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 1. 解码模型请求交给测试，等测试的回复或请求取消。
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		request := modelRequest{
			body:  body,
			reply: make(chan modelResponse, 1),
		}
		model.requests <- request
		var response modelResponse
		select {
		case response = <-request.reply:
		case <-r.Context().Done():
			return
		}
		// 2. 按回复发送错误，或依次写出文本、推理和工具调用增量；hold 时挂住到请求取消，否则写结束标记。
		if response.status != 0 {
			http.Error(w, "injected model error", response.status)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if response.text != "" {
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", response.text)
		}
		if response.reasoning != "" {
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"reasoning_content\":%q}}]}\n\n", response.reasoning)
		}
		for i, call := range response.calls {
			fmt.Fprintf(w,
				"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":%d,\"id\":%q,\"type\":\"function\",\"function\":{\"name\":%q,\"arguments\":%q}}]}}]}\n\n",
				i, call.ID, call.Name, call.Arguments,
			)
		}
		if response.hold {
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		io.WriteString(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(model.server.Close)
	return model
}

// receiveModelRequest 等待并返回下一次模型请求。
func receiveModelRequest(t *testing.T, model *conversationModel) modelRequest {
	t.Helper()
	// 1. 五秒内取得下一次请求，超时结束测试。
	select {
	case request := <-model.requests:
		return request
	case <-time.After(5 * time.Second):
		t.Fatal("model request did not arrive")
		return modelRequest{}
	}
}

// receiveSessionRequest 读取指定 Session 的下一次模型请求。
func receiveSessionRequest(t *testing.T, model *conversationModel, id defs.SessionID) modelRequest {
	t.Helper()
	// 1. 按系统提示里的 Session 身份块筛选请求，其他 Session 的请求一律回复 ack。
	for {
		request := receiveModelRequest(t, model)
		if strings.Contains(requestJSON(request), `\nSessionID: `+string(id)+`\n`) {
			return request
		}
		request.reply <- modelResponse{text: "ack"}
	}
}

// receiveRootAndTask 读取 spawn 之后同时到达的根 Session 请求和子任务首个请求。
func receiveRootAndTask(t *testing.T, model *conversationModel, task string) (root, child modelRequest) {
	t.Helper()
	// 1. 读两个请求，按任务名区分根和子任务，检查两者都到了。
	for range 2 {
		request := receiveModelRequest(t, model)
		if strings.Contains(requestJSON(request), "TaskName: "+task+`\n`) {
			child = request
		} else {
			root = request
		}
	}
	if root.reply == nil || child.reply == nil {
		t.Fatal("missing root or child request")
	}
	return root, child
}

// requireNoModelRequest 检查短时间内没有新模型请求。
func requireNoModelRequest(t *testing.T, model *conversationModel) {
	t.Helper()
	// 1. 观察 50 毫秒，出现模型请求时结束测试。
	select {
	case request := <-model.requests:
		t.Fatalf("unexpected model request: %s", requestJSON(request))
	case <-time.After(50 * time.Millisecond):
	}
}

// spawnResponse 创建模型调用 spawn_agent 的回复。
func spawnResponse(callID, task, message string) modelResponse {
	// 1. 编码任务名和内容，构造 spawn_agent 调用。
	arguments, _ := json.Marshal(SpawnAgentParam{
		TaskName: task,
		Message:  message,
	})
	return modelResponse{calls: []llmkit.ToolCall{{
		ID:        callID,
		Name:      "spawn_agent",
		Arguments: string(arguments),
	}}}
}

// decodeSpawnAgentResult 从 spawn_agent 的结果里取出子 Session ID。
func decodeSpawnAgentResult(t *testing.T, request modelRequest, callID string) defs.SessionID {
	t.Helper()
	// 1. 解码调用结果，检查 Status 为 accepted 且 SessionID 非空。
	var result SpawnAgentResult
	decodeRequestToolResult(t, request, callID, &result)
	if result.SessionID == "" || result.Status != "accepted" {
		t.Fatalf("spawn_agent result=%+v", result)
	}
	return result.SessionID
}

// decodeRequestToolResult 解码模型请求中指定调用的工具结果。
func decodeRequestToolResult(t *testing.T, request modelRequest, callID string, target any) {
	t.Helper()
	// 1. 取得工具结果，检查没有工具错误后解码到 target。
	result := requestToolResult(t, request, callID)
	if result.Error != nil {
		t.Fatalf("tool %s failed: %+v", callID, result.Error)
	}
	if err := json.Unmarshal(result.Content, target); err != nil {
		t.Fatal(err)
	}
}

// requestToolResult 查找模型请求中指定 CallID 的工具结果。
func requestToolResult(t *testing.T, request modelRequest, callID string) defs.ToolResult {
	t.Helper()
	// 1. 遍历请求消息，找到 CallID 后解码工具结果，没找到时结束测试。
	for _, value := range request.body["messages"].([]any) {
		message := value.(map[string]any)
		if message["tool_call_id"] != callID {
			continue
		}
		var result defs.ToolResult
		if err := json.Unmarshal([]byte(message["content"].(string)), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	t.Fatalf("tool result %s missing", callID)
	return defs.ToolResult{}
}

// requestJSON 把模型请求正文编码成 JSON 文本。
func requestJSON(request modelRequest) string {
	// 1. 编码请求正文并转成字符串。
	data, _ := json.Marshal(request.body)
	return string(data)
}

// requestToolNames 返回一次模型请求携带的全部工具名。
func requestToolNames(request modelRequest) []string {
	// 1. 按请求里的工具顺序取出函数名。
	var names []string
	for _, value := range request.body["tools"].([]any) {
		names = append(names, value.(map[string]any)["function"].(map[string]any)["name"].(string))
	}
	return names
}

// newLocalTestExecutor 创建使用临时根目录和 HOME 的 local Executor。
func newLocalTestExecutor(t *testing.T, id string) executor.Executor {
	t.Helper()
	// 1. 把 HOME 设为临时目录，工作区根目录用另一个临时目录。
	t.Setenv("HOME", t.TempDir())
	return executor.NewLocalExecutor(&defs.ExecutorDefinition{
		ID:                 id,
		Kind:               defs.ExecutorKindLocal,
		Description:        id + " 测试环境",
		WorkspaceDirectory: t.TempDir(),
	})
}

// newFakeMCPServerDefinition 创建分配给指定 Executor 的测试 MCP server 定义。
func newFakeMCPServerDefinition(t *testing.T, serverID string, executorIDs ...string) *mcpclient.ServerDefinition {
	t.Helper()
	// 1. 配置 stdio 程序、Executor 名单和超时；serverID 为 hang 时加上不完成握手的参数。
	server := &mcpclient.ServerDefinition{
		ID:             serverID,
		Type:           mcpclient.ServerTransportStdio,
		Command:        buildFakeMCPServer(t),
		Env:            map[string]string{"GORACE": strings.TrimSpace(os.Getenv("GORACE") + " atexit_sleep_ms=0")},
		ExecutorIDs:    executorIDs,
		StartupTimeout: 20 * time.Second,
		ToolTimeout:    30 * time.Second,
	}
	if serverID == "hang" {
		server.Args = []string{"-hang"}
	}
	return server
}

// commandTransport 保存测试 MCP server 的启动命令和参数，每次 Connect 启动一个新进程。
type commandTransport struct {
	command   string
	arguments []string
}

// Connect 启动一个新的测试 MCP server 进程并连上它。
func (t *commandTransport) Connect(ctx context.Context) (mcp.Connection, error) {
	// 1. 用保存的命令和参数创建进程，再建立连接。
	command := exec.Command(t.command, t.arguments...)
	command.Env = append(command.Environ(), "GORACE="+strings.TrimSpace(os.Getenv("GORACE")+" atexit_sleep_ms=0"))
	return (&mcp.CommandTransport{Command: command}).Connect(ctx)
}

// readFakeMCPServerPID 读取测试 MCP server 的进程号。
func readFakeMCPServerPID(t *testing.T, pidPath string) int {
	t.Helper()
	// 1. 读取 PID 文件并解析进程号，失败时结束测试。
	content, err := os.ReadFile(pidPath)
	if err != nil {
		t.Fatal(err)
	}
	value, complete := strings.CutSuffix(string(content), "\n")
	if !complete {
		t.Fatalf("incomplete MCP server PID: %q", content)
	}
	pid, err := strconv.Atoi(value)
	if err != nil {
		t.Fatal(err)
	}
	return pid
}

// registerClientMCPTestServer 为运行中的对话登记客户端测试 MCP server。
func registerClientMCPTestServer(t *testing.T, c Conversation, serverID string) {
	t.Helper()
	// 1. 为客户端 c1 创建测试传输并登记 serverID；serverID 为 hang 时 server 不完成握手。
	transport := &commandTransport{command: buildFakeMCPServer(t)}
	if serverID == "hang" {
		transport.arguments = []string{"-hang"}
	}
	if err := c.SetClientExecutor(t.Context(), ClientExecutorRegistration{
		ConnectionID: "c1",
		ExecutorID:   "desktop",
		Servers:      []ClientMCPServer{{ID: serverID, Transport: transport}},
	}); err != nil {
		t.Fatal(err)
	}
	// 2. 不是 hang 时等连接完成。
	if serverID != "hang" {
		waitMCPServerConnected(t, c, "desktop", serverID)
	}
}

// waitMCPServerConnected 等待指定执行环境的 MCP server 连接完成。
func waitMCPServerConnected(t *testing.T, c Conversation, executorID, serverID string) {
	t.Helper()
	// 1. 五秒内轮询指定 Executor 上这个 server 的连接状态，超时结束测试。
	deadline := time.Now().Add(5 * time.Second)
	for {
		servers := c.GetMCPServers()
		if slices.ContainsFunc(servers, func(info MCPServerInfo) bool {
			return info.ExecutorID == executorID && info.ServerID == serverID && info.State == mcpclient.ConnectionStateConnected
		}) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("MCP server %s on %s did not connect: %+v", serverID, executorID, servers)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// newTestExecutors 按顺序创建指定 ID 的 virtual Executor。
func newTestExecutors(ids ...string) []executor.Executor {
	// 1. 按传入 ID 创建 virtual Executor，根目录为 /workspace/<id>。
	executors := make([]executor.Executor, len(ids))
	for index, id := range ids {
		executors[index] = executor.NewVirtualExecutor(executor.NewVirtualExecutorOpt(&defs.ExecutorDefinition{
			ID:                 id,
			Kind:               defs.ExecutorKindVirtual,
			Description:        id + " 测试环境",
			WorkspaceDirectory: "/workspace/" + id,
		}, nil))
	}
	return executors
}

// newTestExecutorProvider 把 Executor 列表包成 ExecutorProvider。
func newTestExecutorProvider(executors []executor.Executor) executor.ExecutorProvider {
	// 1. 所有对话共用这份列表。
	return executor.NewConfigExecutorProvider(executors)
}

// requestText 把模型请求编码成不转义 HTML 字符的 JSON 文本。
func requestText(t *testing.T, request modelRequest) string {
	t.Helper()
	// 1. 关闭 HTML 转义并编码请求，失败时结束测试。
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(request.body); err != nil {
		t.Fatal(err)
	}
	return encoded.String()
}

// itemText 提取消息中的全部文本内容。
func itemText(item *defs.Item) string {
	// 1. 不是消息时返回空，否则拼接全部文本内容。
	if item.Message == nil {
		return ""
	}
	var text strings.Builder
	for _, content := range item.Message.Content {
		if content != nil && content.Text != nil {
			text.WriteString(content.Text.Text)
		}
	}
	return text.String()
}

// listSessionItems 按时间正序读取 Session 的全部 Item。
func listSessionItems(t *testing.T, store *conversationStore, conversationID defs.ConversationID, id defs.SessionID) []*defs.Item {
	t.Helper()
	// 1. 按时间正序扫描 Item，读取失败时结束测试。
	var items []*defs.Item
	for item, err := range store.query.ScanItems(t.Context(), conversationID, id, storage.DirectionAsc) {
		if err != nil {
			t.Fatal(err)
		}
		items = append(items, item)
	}
	return items
}

// latestTurn 返回 Session 最新一条 Turn 记录。
func latestTurn(t *testing.T, store *conversationStore, id defs.SessionID) defs.Turn {
	t.Helper()
	// 1. 倒序查一条 Turn，没有时结束测试。
	page, err := store.query.ListTurns(t.Context(), dao.ListTurnsRequest{
		SessionID: id,
		Order:     storage.Order{Direction: storage.DirectionDesc},
		Limit:     1,
	})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("latest Turn of %s=%+v %v", id, page, err)
	}
	return page.Items[0]
}

// waitCompletedTurns 等 Session 正好有 count 个 Turn 且都已 completed，返回这些 Turn。
func waitCompletedTurns(t *testing.T, store *conversationStore, id defs.SessionID, count int) []defs.Turn {
	t.Helper()
	// 1. 五秒内轮询全部 Turn，记录数和 completed 数都等于 count 时返回。
	deadline := time.Now().Add(5 * time.Second)
	for {
		page, err := store.query.ListTurns(t.Context(), dao.ListTurnsRequest{
			SessionID: id,
			Order:     storage.Order{Direction: storage.DirectionAsc},
			Limit:     100,
		})
		if err != nil {
			t.Fatal(err)
		}
		completed := 0
		for _, turn := range page.Items {
			if turn.Status == defs.TurnStatusCompleted {
				completed++
			}
		}
		if completed == count && len(page.Items) == count {
			return page.Items
		}
		if time.Now().After(deadline) {
			t.Fatalf("Session %s Turns=%+v, want %d completed", id, page.Items, count)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// conversationMutation 包住真实 DAO 写入，按 fail 注入根 Session 或对话记录的保存错误，并记下写过哪些记录。
type conversationMutation struct {
	dao.Mutation
	// fail 为 root 时保存 Session 失败，为 conversation 时保存对话记录失败。
	fail string
	// conversationSaved 是否保存过对话记录？
	conversationSaved bool
	// sessionSaved 是否保存过 Session 记录？
	sessionSaved bool
}

// SetSession 在 fail 为 root 时返回注入错误，否则记下已保存并交给 DAO。
func (m *conversationMutation) SetSession(ctx context.Context, s defs.Session) error {
	// 1. fail 为 root 时返回错误，否则标记已保存并交给 DAO。
	if m.fail == "root" {
		return errors.New("injected root error")
	}
	m.sessionSaved = true
	return m.Mutation.SetSession(ctx, s)
}

// SetConversation 在 fail 为 conversation 时返回注入错误，否则记下已保存并交给 DAO。
func (m *conversationMutation) SetConversation(ctx context.Context, c defs.Conversation) error {
	// 1. fail 为 conversation 时返回错误，否则标记已保存并交给 DAO。
	if m.fail == "conversation" {
		return errors.New("injected conversation error")
	}
	m.conversationSaved = true
	return m.Mutation.SetConversation(ctx, c)
}

// failingTurnQuery 查询指定 Session 的 Turn 时返回注入错误，这个 Session 启动时修复最近 Turn 就会失败。
type failingTurnQuery struct {
	dao.Query
	sessionID defs.SessionID
}

// GetLatestLoggedTurn 读取目标 Session 的原轮时返回注入错误。
func (q *failingTurnQuery) GetLatestLoggedTurn(ctx context.Context, cid defs.ConversationID, sid defs.SessionID) (*defs.Turn, error) {
	// 1. 只在打开目标 Session 时拒绝读取。
	if sid == q.sessionID {
		return nil, errors.New("injected latest Turn metadata")
	}
	return q.Query.GetLatestLoggedTurn(ctx, cid, sid)
}

// TestValidateSessionTree 检查 validateSessionTree 接受正常父子关系，拒绝父 Session 缺失和根 Session 带父级。
func TestValidateSessionTree(t *testing.T) {
	// 1. 准备正常父子关系、缺失父 Session 和根 Session 带父级的记录。
	conversation := defs.Conversation{
		ID:            "C",
		RootSessionID: "root",
	}
	child := func(parent defs.SessionID) defs.Session {
		return defs.Session{
			ID:              "child",
			ConversationID:  "C",
			ParentSessionID: parent,
			ParentTurnID:    "T",
			ParentCallID:    "call",
		}
	}
	tests := []struct {
		name    string
		records []defs.Session
		wantErr bool
	}{
		{
			name: "valid_tree",
			records: []defs.Session{{
				ID:             "root",
				ConversationID: "C",
			}, child("root")},
		},
		{
			name: "missing_parent",
			records: []defs.Session{{
				ID:             "root",
				ConversationID: "C",
			}, child("lost")},
			wantErr: true,
		},
		{
			name: "root_with_parent",
			records: []defs.Session{{
				ID:              "root",
				ConversationID:  "C",
				ParentSessionID: "child",
			}, child("root")},
			wantErr: true,
		},
	}
	// 2. 校验记录树并核对预期错误。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := validateSessionTree(conversation, tt.records); (err != nil) != tt.wantErr {
				t.Fatalf("validateSessionTree() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

// TestConversationEvents 检查 Session 启动事件先于它的其他事件、子 Session 启动时带 fork 后的日志序号、根 Session 停止事件在最后。
func TestConversationEvents(t *testing.T) {
	// 1. 列出根 Session 启动、子 Session 带日志序号启动和根 Session 停止场景。
	tests := []struct {
		name string
		run  func(t *testing.T, h *conversationHarness)
	}{
		{
			name: "root_started_before_its_events",
			run: func(t *testing.T, h *conversationHarness) {
				rootID := h.c.GetRootSessionID()
				first, _ := h.waitEvent(t, func(ConversationEvent) bool { return true })
				started, ok := first.(*ConversationSessionStarted)
				if !ok || started.Session.ID != rootID || started.LastSavedOrdinal != 0 {
					t.Fatalf("first event = %T %+v", first, first)
				}
				h.input(t, session.SessionInputModeNormal, "hello")
				receiveModelRequest(t, h.model).reply <- modelResponse{text: "hi"}
				h.waitEvent(t, func(event ConversationEvent) bool { return isTurnFinishedOf(event, rootID) })
			},
		},
		{
			name: "child_started_with_fork_ordinal",
			run: func(t *testing.T, h *conversationHarness) {
				h.input(t, session.SessionInputModeNormal, "delegate")
				receiveModelRequest(t, h.model).reply <- spawnResponse("spawn", "review", "check A")
				root, child := receiveRootAndTask(t, h.model, "review")
				childID := decodeSpawnAgentResult(t, root, "spawn")
				root.reply <- modelResponse{text: "delegated"}
				child.reply <- modelResponse{text: "child done"}
				_, seen := h.waitEvent(t, func(event ConversationEvent) bool { return isTurnFinishedOf(event, childID) })
				startedIndex, firstEventIndex := -1, -1
				for index, event := range seen {
					switch event := event.(type) {
					case *ConversationSessionStarted:
						if event.Session.ID == childID {
							startedIndex = index
							if event.LastSavedOrdinal != 1 || event.Session.ParentSessionID != h.c.GetRootSessionID() {
								t.Fatalf("child started = %+v", event)
							}
						}
					case *ConversationSessionEvent:
						if event.SessionID == childID && firstEventIndex == -1 {
							firstEventIndex = index
						}
					}
				}
				if startedIndex == -1 || firstEventIndex == -1 || startedIndex > firstEventIndex {
					t.Fatalf("child started at %d, first child event at %d", startedIndex, firstEventIndex)
				}
			},
		},
		{
			name: "root_only_stopped_is_last",
			run: func(t *testing.T, h *conversationHarness) {
				h.stop(t)
				var last ConversationEvent
				for event := range h.allEvents {
					last = event
				}
				stopped, ok := last.(*ConversationSessionStopped)
				if !ok || stopped.SessionID != h.c.GetRootSessionID() {
					t.Fatalf("last event = %T %+v", last, last)
				}
			},
		},
	}
	// 2. 每个场景启动独立对话执行检查。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := openConversationDAO(t)
			model := newConversationModel(t)
			h := startTestConversation(t, store, model, createTestConversation(t, store, model))
			tt.run(t, h)
		})
	}
}

// isTurnFinishedOf 事件是否为指定 Session 的 Turn 结束通知？
func isTurnFinishedOf(event ConversationEvent, sessionID defs.SessionID) bool {
	// 1. 先看事件属不属于这个 Session，再看内层事件是不是 Turn 结束。
	sessionEvent, ok := event.(*ConversationSessionEvent)
	if !ok || sessionEvent.SessionID != sessionID {
		return false
	}
	_, finished := sessionEvent.Event.(*session.SessionTurnFinished)
	return finished
}

// TestConversationInterruptTurn 检查 InterruptTurn 取消根 Session 的活动 Turn 并返回它的 ID，空闲时返回空。
func TestConversationInterruptTurn(t *testing.T) {
	t.Parallel()
	// 1. 分别准备执行中和空闲的根 Session。
	tests := []struct {
		name       string
		activeTurn bool
	}{
		{
			name:       "active_turn_interrupted",
			activeTurn: true,
		},
		{name: "idle_returns_empty"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := openConversationDAO(t)
			model := newConversationModel(t)
			h := startTestConversation(t, store, model, createTestConversation(t, store, model))
			var id defs.ItemID
			if tt.activeTurn {
				id = h.input(t, session.SessionInputModeNormal, "long task")
				receiveModelRequest(t, h.model).reply <- modelResponse{
					text: "working",
					hold: true,
				}
				h.waitAgentEvent(t, agent.AgentEventItemStarted, defs.ItemMessage)
			}
			// 2. 请求取消，核对返回的 ID 和 interrupted 结果，空闲时应返回空 ID。
			turnID, err := h.c.InterruptTurn(t.Context())
			if err != nil || (turnID != "") != tt.activeTurn {
				t.Fatalf("InterruptTurn() = %q, %v", turnID, err)
			}
			if tt.activeTurn {
				finished, _ := h.waitTurnFinished(t, id)
				if finished.TurnID != turnID || finished.Status != defs.TurnStatusInterrupted {
					t.Fatalf("finished = %+v", finished)
				}
			}
		})
	}
}

// TestConversationListSessionInfosReportsUsageAndWindow 检查 ListSessionInfos 返回各 Session 已保存 Turn 的用量之和与所选模型的上下文窗口。
func TestConversationListSessionInfosReportsUsageAndWindow(t *testing.T) {
	// 1. 准备不同的 Turn 数、用量和 Agent 模型窗口样本。
	first := defs.TokenUsage{
		Input:      100,
		Output:     20,
		CacheRead:  60,
		CacheWrite: 10,
		Reasoning:  5,
	}
	second := defs.TokenUsage{
		Input:     40,
		Output:    8,
		CacheRead: 30,
		Reasoning: 2,
	}
	tests := []struct {
		name       string
		agentName  string
		turns      []defs.TokenUsage
		wantUsage  defs.TokenUsage
		wantWindow int
	}{
		{
			name:       "sums_saved_turn_usage",
			agentName:  "assistant",
			turns:      []defs.TokenUsage{first, second},
			wantUsage:  first.Add(second),
			wantWindow: 8000,
		},
		{
			name:       "turn_without_usage",
			agentName:  "assistant",
			turns:      []defs.TokenUsage{first, {}},
			wantUsage:  first,
			wantWindow: 8000,
		},
		{
			name:       "no_turns",
			agentName:  "assistant",
			wantWindow: 8000,
		},
		{
			name:      "agent_without_context_window",
			agentName: "worker",
			turns:     []defs.TokenUsage{second},
			wantUsage: second,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// 2. 保存子 Session 的历史 Turn 并重开对话，查询后核对根和子 Session 的用量、窗口。
			store := openConversationDAO(t)
			model := newConversationModel(t)
			opt := conversationOpt(store, model)
			opt.Definitions.Models[0].ContextWindow = 8000 // worker-model 的窗口为 0。
			created, err := CreateConversation(t.Context(), defs.NewConversationID(), "assistant", defs.ModelSelection{}, defs.ExecutorSettings{}, defs.ExecutorSettings{}, opt)
			if err != nil {
				t.Fatal(err)
			}
			id := saveUsageAgent(t, store, created.GetID(), created.GetRootSessionID(), tt.agentName, tt.turns)
			c, err := reopenTestConversation(t, created, opt)
			if err != nil {
				t.Fatal(err)
			}

			infos, err := c.ListSessionInfos(t.Context())
			if err != nil || len(infos) != 2 {
				t.Fatalf("ListSessionInfos() = %+v, %v", infos, err)
			}
			if root := infos[slices.IndexFunc(infos, func(info SessionInfo) bool { return info.Session.ID == c.GetRootSessionID() })]; root.Usage != (defs.TokenUsage{}) || root.ContextWindow != 8000 {
				t.Fatalf("root info = %+v", root)
			}
			got := infos[slices.IndexFunc(infos, func(info SessionInfo) bool { return info.Session.ID == id })]
			if got.Usage != tt.wantUsage || got.ContextWindow != tt.wantWindow {
				t.Fatalf("info = usage %+v window %d, want usage %+v window %d", got.Usage, got.ContextWindow, tt.wantUsage, tt.wantWindow)
			}
		})
	}
}

// TestConversationListSessionInfos 检查 ListSessionInfos 按 SessionID 列出根和子 Session，子 Session 带父 Session ID。
func TestConversationListSessionInfos(t *testing.T) {
	// 1. 准备只有根 Session 和带子 Session 的对话。
	tests := []struct {
		name      string
		spawn     bool
		wantCount int
	}{
		{
			name:      "root_only",
			wantCount: 1,
		},
		{
			name:      "root_and_child",
			spawn:     true,
			wantCount: 2,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := openConversationDAO(t)
			model := newConversationModel(t)
			h := startTestConversation(t, store, model, createTestConversation(t, store, model))
			if tt.spawn {
				id := h.input(t, session.SessionInputModeNormal, "delegate")
				receiveModelRequest(t, h.model).reply <- spawnResponse("spawn", "review", "check A")
				root, child := receiveRootAndTask(t, h.model, "review")
				root.reply <- modelResponse{text: "delegated"}
				h.waitTurnFinished(t, id)
				child.reply <- modelResponse{
					text: "child done",
					hold: true,
				}
			}
			// 2. 查询全部 Session，检查数量、根 ID 和子 Session 的父 ID。
			infos, err := h.c.ListSessionInfos(t.Context())
			if err != nil || len(infos) != tt.wantCount || infos[0].Session.ID != h.c.GetRootSessionID() {
				t.Fatalf("ListSessionInfos() = %+v, %v", infos, err)
			}
			if tt.spawn && infos[1].Session.ParentSessionID != h.c.GetRootSessionID() {
				t.Fatalf("child info = %+v", infos[1])
			}
		})
	}
}

// TestConversationGetSessionDetails 检查 GetSessionDetails 返回的模型、Executor、工具和 Skill，以及它不等 MCP 连接、不请求模型。
func TestConversationGetSessionDetails(t *testing.T) {
	localDiskTools := slices.Concat(allLocalToolNames, []string{"copy_file"})
	// 1. 准备模型、工具、Skill、MCP 连接和不在对话里的 Session 的详情预期。
	tests := []struct {
		name          string
		toolNames     []string                // assistant 的 ToolNames
		skillNames    []string                // assistant 的 SkillNames
		mcpServer     string                  // 非空时 local 带一个这个 ID 的假 MCP server；hang 的握手永远不完成，其余是正常的 server
		mcpServerIDs  defs.OptionalStringList // assistant 的 MCPServerIDs
		wantMCPTools  bool                    // 详情里是否应有 fake server 的全部 MCP 工具？
		clientServer  string                  // 非空时客户端 Executor 登记一个这个 ID 的假 MCP server；hang 的握手永远不完成，其余是正常的 server
		wantClientMCP bool                    // 详情里是否应有 client-fake server 的全部 MCP 工具？
		childAgent    string                  // 非空时查询用这个 Agent 保存的子 Session，否则查询根 Session
		selectModel   defs.ModelSelection     // 非零时先把根 Session 切换到这个选择并重新加载对话
		removedModel  bool                    // 是否把根 Session 记录里的模型改成目录里没有的再重新加载对话？
		unknown       bool
		wantModel     string // 模型引用；空表示详情里没有 Model 和 CompactModel
		wantCompact   string // 摘要模型引用
		wantWindow    int
		wantTools     []string
		wantSkills    []string
		wantErrSubstr string
	}{
		{
			name:        "root_selected_tools_and_skills",
			toolNames:   []string{"read_file"},
			skillNames:  []string{"alpha"},
			wantModel:   "test/test",
			wantCompact: "test/compact-model",
			wantWindow:  8000,
			wantTools:   []string{"read_file"},
			wantSkills:  []string{"alpha"},
		},
		{
			name:        "tool_names_select_command_tools_one_by_one",
			toolNames:   []string{"read_file", "bash"},
			wantModel:   "test/test",
			wantCompact: "test/compact-model",
			wantWindow:  8000,
			wantTools:   []string{"read_file", "bash"},
			wantSkills:  []string{"alpha", "beta"},
		},
		{
			name:        "root_without_tool_names_lists_all_executor_tools",
			wantModel:   "test/test",
			wantCompact: "test/compact-model",
			wantWindow:  8000,
			wantTools:   allLocalToolNames,
			wantSkills:  []string{"alpha", "beta"},
		},
		{
			name:        "child_uses_its_own_definition",
			childAgent:  "worker",
			wantModel:   "test/worker-model",
			wantCompact: "test/worker-model",
			wantWindow:  0,
			wantTools:   allLocalToolNames,
			wantSkills:  []string{"alpha", "beta"},
		},
		{
			// 摘要模型窗口（8000）小于所选模型，按 defs.GetCompactModel 退回所选模型。
			name:        "selected_model_replaces_agent_default",
			selectModel: defs.ModelSelection{Ref: otherModelRef},
			wantModel:   "test/other",
			wantCompact: "test/other",
			wantWindow:  64000,
			wantTools:   allLocalToolNames,
			wantSkills:  []string{"alpha", "beta"},
		},
		{
			name:         "removed_model_has_no_model_details",
			removedModel: true,
			wantTools:    allLocalToolNames,
			wantSkills:   []string{"alpha", "beta"},
		},
		{
			name:          "session_outside_conversation",
			unknown:       true,
			wantErrSubstr: "is not in Conversation",
		},
		{
			name:        "hanging_mcp_server_is_not_waited_for",
			mcpServer:   "hang",
			wantModel:   "test/test",
			wantCompact: "test/compact-model",
			wantWindow:  8000,
			wantTools:   localDiskTools,
			wantSkills:  []string{"alpha", "beta"},
		},
		{
			name:         "connected_mcp_server_tools_are_listed_without_mcp_servers",
			mcpServer:    "fake",
			wantMCPTools: true,
			wantModel:    "test/test",
			wantCompact:  "test/compact-model",
			wantWindow:   8000,
			wantTools:    localDiskTools,
			wantSkills:   []string{"alpha", "beta"},
		},
		{
			name:         "empty_mcp_servers_lists_no_mcp_tools",
			mcpServer:    "fake",
			mcpServerIDs: defs.OptionalStringList{},
			wantModel:    "test/test",
			wantCompact:  "test/compact-model",
			wantWindow:   8000,
			wantTools:    localDiskTools,
			wantSkills:   []string{"alpha", "beta"},
		},
		{
			name:         "mcp_servers_lists_only_selected_servers",
			mcpServer:    "fake",
			mcpServerIDs: defs.OptionalStringList{"other"},
			wantModel:    "test/test",
			wantCompact:  "test/compact-model",
			wantWindow:   8000,
			wantTools:    localDiskTools,
			wantSkills:   []string{"alpha", "beta"},
		},
		{
			name:         "mcp_servers_naming_the_server_lists_its_tools",
			mcpServer:    "fake",
			mcpServerIDs: defs.OptionalStringList{"fake"},
			wantMCPTools: true,
			wantModel:    "test/test",
			wantCompact:  "test/compact-model",
			wantWindow:   8000,
			wantTools:    localDiskTools,
			wantSkills:   []string{"alpha", "beta"},
		},
		{
			name:         "tool_names_do_not_filter_mcp_tools",
			mcpServer:    "fake",
			toolNames:    []string{"read_file"},
			wantMCPTools: true,
			wantModel:    "test/test",
			wantCompact:  "test/compact-model",
			wantWindow:   8000,
			wantTools:    []string{"read_file"},
			wantSkills:   []string{"alpha", "beta"},
		},
		{
			name:          "connected_client_mcp_tools_are_listed_without_mcp_servers",
			clientServer:  "client-fake",
			wantClientMCP: true,
			wantModel:     "test/test",
			wantCompact:   "test/compact-model",
			wantWindow:    8000,
			wantTools:     allLocalToolNames,
			wantSkills:    []string{"alpha", "beta"},
		},
		{
			name:         "mcp_servers_list_excludes_client_mcp_tools",
			clientServer: "client-fake",
			mcpServerIDs: defs.OptionalStringList{"client-fake"},
			wantModel:    "test/test",
			wantCompact:  "test/compact-model",
			wantWindow:   8000,
			wantTools:    allLocalToolNames,
			wantSkills:   []string{"alpha", "beta"},
		},
		{
			name:         "empty_mcp_servers_excludes_client_mcp_tools",
			clientServer: "client-fake",
			mcpServerIDs: defs.OptionalStringList{},
			wantModel:    "test/test",
			wantCompact:  "test/compact-model",
			wantWindow:   8000,
			wantTools:    allLocalToolNames,
			wantSkills:   []string{"alpha", "beta"},
		},
		{
			name:         "hanging_client_mcp_server_is_not_waited_for",
			clientServer: "hang",
			wantModel:    "test/test",
			wantCompact:  "test/compact-model",
			wantWindow:   8000,
			wantTools:    allLocalToolNames,
			wantSkills:   []string{"alpha", "beta"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// 2. 配置执行环境、Skill、压缩模型和 Agent 名单，创建对话。
			store := openConversationDAO(t)
			model := newConversationModel(t)
			opt := conversationOpt(store, model)
			localExecutor := newTestExecutors("local")[0]
			if tt.mcpServer != "" {
				localExecutor = newLocalTestExecutor(t, "local")
				opt.Definitions.MCPServers = []*mcpclient.ServerDefinition{newFakeMCPServerDefinition(t, tt.mcpServer, "local")}
			}
			opt.Definitions.Executors = newTestExecutorProvider(append([]executor.Executor{localExecutor}, newTestExecutors("sandbox")...))
			opt.Definitions.Skills = []*skill.Skill{
				{
					Name:        "alpha",
					Description: "Alpha 技能",
					Path:        "/skills/alpha/SKILL.md",
				},
				{
					Name:        "beta",
					Description: "Beta 技能",
					Path:        "/skills/beta/SKILL.md",
				},
			}
			opt.Definitions.Models[0].ContextWindow = 8000 // worker-model 保持 0
			// 配置窗口为 8000 的压缩模型，和默认主模型的窗口一样大。
			compactModel := newTestModel(&llmkit.Target{
				Protocol: llmkit.ProtocolOpenAIChat,
				BaseURL:  model.server.URL,
				Model:    "compact-model",
			}, 8000)
			opt.Definitions.Models = append(opt.Definitions.Models, compactModel)
			opt.Definitions.Agents[0].CompactModel = compactModel.Ref
			opt.Definitions.Agents[0].ToolNames = tt.toolNames
			opt.Definitions.Agents[0].SkillNames = tt.skillNames
			opt.Definitions.Agents[0].MCPServerIDs = tt.mcpServerIDs
			// 握手永远不完成的 server 启动超时 20 秒：打开对话若等它，会远超 10 秒。
			openStart := time.Now()
			created, err := CreateConversation(t.Context(), defs.NewConversationID(), "assistant", defs.ModelSelection{}, defs.ExecutorSettings{}, defs.ExecutorSettings{}, opt)
			if err != nil {
				t.Fatal(err)
			}
			if elapsed := time.Since(openStart); elapsed > 10*time.Second {
				t.Fatalf("CreateConversation() took %v, want it to open without waiting for MCP connections", elapsed)
			}
			// 对话记录带标题，GetSessionDetails 也不填 Title，由 Runtime 以已保存的记录为准填入。
			record, found, err := store.query.GetConversation(t.Context(), created.GetID())
			if err != nil || !found {
				t.Fatalf("GetConversation() = %v, %v", found, err)
			}
			record.Title = "design review"
			if err := store.mutation.SetConversation(t.Context(), record); err != nil {
				t.Fatal(err)
			}
			// 3. 选择查询目标，保存模型选择或缺失模型，再重新打开对话。
			sessionID := created.GetRootSessionID()
			if tt.childAgent != "" {
				sessionID = saveUsageAgent(t, store, created.GetID(), created.GetRootSessionID(), tt.childAgent, nil)
			}
			if tt.unknown {
				sessionID = defs.NewSessionID()
			}
			// 保存模型选择；之后重开对话，读到的是存储填了 UpdatedAt 的 Session 记录。
			if tt.selectModel != (defs.ModelSelection{}) {
				if _, err := created.SetSessionModel(t.Context(), sessionID, tt.selectModel); err != nil {
					t.Fatal(err)
				}
			}
			if tt.removedModel {
				record, found, err := store.query.GetSession(t.Context(), created.GetID(), sessionID)
				if err != nil || !found {
					t.Fatalf("GetSession() = %v, %v", found, err)
				}
				record.Model = defs.ModelSelection{Ref: defs.ModelRef{
					ProviderID: "test",
					ModelID:    "gone",
				}}
				if err := store.mutation.SetSession(t.Context(), record); err != nil {
					t.Fatal(err)
				}
			}
			c, err := reopenTestConversation(t, created, opt)
			if err != nil {
				t.Fatal(err)
			}
			// 执行环境和客户端登记的 MCP 连接随对话运行：先运行对话，再等 server 连上；握手永远不完成的 server 不等。
			if tt.mcpServer != "" || tt.clientServer != "" {
				startTestConversation(t, store, model, c)
			}
			if tt.mcpServer != "" && tt.mcpServer != "hang" {
				waitMCPServerConnected(t, c, "local", tt.mcpServer)
			}
			if tt.clientServer != "" {
				registerClientMCPTestServer(t, c, tt.clientServer)
			}

			// 4. 查询详情，检查耗时、身份、公开模型、Executor、Skill 和工具，且没有模型请求。
			detailsStart := time.Now()
			got, err := c.GetSessionDetails(t.Context(), sessionID)
			if elapsed := time.Since(detailsStart); elapsed > time.Second {
				t.Fatalf("GetSessionDetails() took %v, want it to return without waiting for MCP connections", elapsed)
			}
			if tt.wantErrSubstr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErrSubstr) {
					t.Fatalf("GetSessionDetails() = %+v, %v, want error containing %q", got, err, tt.wantErrSubstr)
				}
				requireNoModelRequest(t, model)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			wantSession, found, err := store.query.GetSession(t.Context(), created.GetID(), sessionID)
			if err != nil || !found {
				t.Fatalf("GetSession() = %v, %v", found, err)
			}
			if got.ConversationID != created.GetID() || got.Title != "" || !defs.IsSameSession(got.Session, wantSession) {
				t.Fatalf("identity = %q %q %+v, want %q %q %+v", got.ConversationID, got.Title, got.Session, created.GetID(), "", wantSession)
			}
			if tt.wantModel == "" {
				if got.Model != nil || got.CompactModel != nil {
					t.Fatalf("model = %+v compact %+v, want none", got.Model, got.CompactModel)
				}
			} else if got.Model.Target != nil || got.CompactModel.Target != nil {
				t.Fatal("session details expose model connection parameters")
			} else if got.Model.Ref.String() != tt.wantModel || got.CompactModel.Ref.String() != tt.wantCompact || got.Model.ContextWindow != tt.wantWindow {
				t.Fatalf("model = %s compact %s window %d, want %s %s %d", got.Model.Ref, got.CompactModel.Ref, got.Model.ContextWindow, tt.wantModel, tt.wantCompact, tt.wantWindow)
			}
			wantExecutors := []ExecutorDetails{
				{
					ID:                 "local",
					Kind:               localExecutor.GetDefinition().Kind,
					Description:        "local 测试环境",
					WorkspaceDirectory: localExecutor.GetDefinition().WorkspaceDirectory,
					PathStyle:          defs.PathStylePOSIX,
					Capabilities:       localExecutor.GetDefinition().Capabilities,
				},
				{
					ID:                 "sandbox",
					Kind:               defs.ExecutorKindVirtual,
					Description:        "sandbox 测试环境",
					WorkspaceDirectory: "/workspace/sandbox",
					PathStyle:          defs.PathStylePOSIX,
					Capabilities:       []defs.ExecutorCapability{defs.ExecutorCapabilityFile, defs.ExecutorCapabilityCommand},
				},
			}
			if !reflect.DeepEqual(got.Executors, wantExecutors) {
				t.Fatalf("executors = %+v, want %+v", got.Executors, wantExecutors)
			}
			if !slices.Equal(got.Skills, tt.wantSkills) {
				t.Fatalf("skills = %v, want %v", got.Skills, tt.wantSkills)
			}
			wantTools := append(slices.Clone(tt.wantTools), collaborationToolNames...)
			if tt.wantMCPTools {
				for _, name := range []string{"echo", "fail", "slow", "image", "big", "structured", "argv", "pid", "change"} {
					wantTools = append(wantTools, "mcp__fake__"+name)
				}
			}
			if tt.wantClientMCP {
				for _, name := range []string{"echo", "fail", "slow", "image", "big", "structured", "argv", "pid", "change"} {
					wantTools = append(wantTools, "mcp__client-fake__"+name)
				}
			}
			wantTools = slices.Sorted(slices.Values(wantTools))
			var detailNames []string
			for _, tool := range got.Tools {
				detailNames = append(detailNames, tool.Name)
				if tool.Description == "" || !json.Valid(tool.InputSchema) {
					t.Fatalf("invalid tool definition: %s", tool.Name)
				}
			}
			if gotTools := slices.Sorted(slices.Values(detailNames)); !slices.Equal(gotTools, wantTools) {
				t.Fatalf("tools = %v, want %v", gotTools, wantTools)
			}
			requireNoModelRequest(t, model)
		})
	}
}

// testModelRef、otherModelRef、thirdModelRef、workerModelRef 是 conversationDefinitions 里四个测试模型的引用。
var (
	testModelRef = defs.ModelRef{
		ProviderID: "test",
		ModelID:    "test",
	}
	otherModelRef = defs.ModelRef{
		ProviderID: "test",
		ModelID:    "other",
	}
	thirdModelRef = defs.ModelRef{
		ProviderID: "test",
		ModelID:    "third",
	}
	workerModelRef = defs.ModelRef{
		ProviderID: "test",
		ModelID:    "worker-model",
	}
)

// failingSessionMutation 让保存 Session 记录失败，其余写入交给 DAO。
type failingSessionMutation struct{ dao.Mutation }

// SetSession 返回注入的 Session 保存错误。
func (failingSessionMutation) SetSession(context.Context, defs.Session) error {
	// 1. 返回 disk full。
	return errors.New("disk full")
}

// TestConversationSetSessionModel 检查 SetSessionModel 的强度选择、失败时内存和持久记录都不变、运行中的 Session 下一轮用新模型。
func TestConversationSetSessionModel(t *testing.T) {
	t.Parallel()
	// 1. 列出强度选择、模型不在目录里和保存失败的情况。
	tests := []struct {
		name     string
		current  defs.ModelSelection // 先切换到这个选择；零值表示保持建对话时的默认
		request  defs.ModelSelection
		failSave bool
		want     defs.ModelSelection
		wantErr  string
	}{
		{
			name: "explicit_effort",
			request: defs.ModelSelection{
				Ref:             otherModelRef,
				ReasoningEffort: "high",
			},
			want: defs.ModelSelection{
				Ref:             otherModelRef,
				ReasoningEffort: "high",
			},
		},
		{
			name:    "default_effort",
			request: defs.ModelSelection{Ref: otherModelRef},
			want: defs.ModelSelection{
				Ref:             otherModelRef,
				ReasoningEffort: "low",
			},
		},
		{
			name: "keep_supported_effort",
			current: defs.ModelSelection{
				Ref:             otherModelRef,
				ReasoningEffort: "high",
			},
			request: defs.ModelSelection{Ref: thirdModelRef},
			want: defs.ModelSelection{
				Ref:             thirdModelRef,
				ReasoningEffort: "high",
			},
		},
		{
			name: "reset_unsupported_effort",
			current: defs.ModelSelection{
				Ref:             otherModelRef,
				ReasoningEffort: "low",
			},
			request: defs.ModelSelection{Ref: thirdModelRef},
			want: defs.ModelSelection{
				Ref:             thirdModelRef,
				ReasoningEffort: "medium",
			},
		},
		{
			name: "model_without_efforts",
			current: defs.ModelSelection{
				Ref:             otherModelRef,
				ReasoningEffort: "high",
			},
			request: defs.ModelSelection{Ref: testModelRef},
			want:    defs.ModelSelection{Ref: testModelRef},
		},
		{
			name: "unsupported_effort",
			request: defs.ModelSelection{
				Ref:             otherModelRef,
				ReasoningEffort: "max",
			},
			wantErr: `does not support reasoning effort "max"`,
		},
		{
			name: "unknown_model",
			request: defs.ModelSelection{Ref: defs.ModelRef{
				ProviderID: "test",
				ModelID:    "gone",
			}},
			wantErr: "test/gone",
		},
		{
			name:    "zero_model",
			request: defs.ModelSelection{},
			wantErr: "is not configured",
		},
		{
			name:     "save_failure_keeps_memory",
			request:  defs.ModelSelection{Ref: otherModelRef},
			failSave: true,
			wantErr:  "disk full",
		},
	}
	// 2. 逐个用例设置原模型并提交新选择，核对返回值、内存和持久记录，失败时检查选择没变。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := openConversationDAO(t)
			c := createTestConversation(t, store, newConversationModel(t))
			impl, rootID := c.(*conversationImpl), c.GetRootSessionID()
			if tt.current != (defs.ModelSelection{}) {
				if _, err := c.SetSessionModel(t.Context(), rootID, tt.current); err != nil {
					t.Fatal(err)
				}
			}
			before, _ := impl.sessionRecords.Load(rootID)
			if tt.failSave {
				impl.opt.Mutation = failingSessionMutation{impl.opt.Mutation}
			}
			got, err := c.SetSessionModel(t.Context(), rootID, tt.request)
			after, _ := impl.sessionRecords.Load(rootID)
			stored, found, queryErr := store.query.GetSession(t.Context(), c.GetID(), rootID)
			if queryErr != nil || !found {
				t.Fatalf("stored root = %v, %v", found, queryErr)
			}
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) || after.Model != before.Model || stored.Model != before.Model {
					t.Fatalf("SetSessionModel() = %+v, %v; memory %+v stored %+v, want unchanged %+v", got.Model, err, after.Model, stored.Model, before.Model)
				}
				return
			}
			if err != nil || got.Model != tt.want || after.Model != tt.want || stored.Model != tt.want {
				t.Fatalf("SetSessionModel() = %+v, %v; memory %+v stored %+v, want %+v", got.Model, err, after.Model, stored.Model, tt.want)
			}
		})
	}
	// 3. 检查不在对话里的 Session 返回错误。
	t.Run("unknown_session", func(t *testing.T) {
		c := createTestConversation(t, openConversationDAO(t), newConversationModel(t))
		if _, err := c.SetSessionModel(t.Context(), defs.NewSessionID(), defs.ModelSelection{Ref: otherModelRef}); err == nil || !strings.Contains(err.Error(), "is not in Conversation") {
			t.Fatalf("SetSessionModel(unknown) = %v", err)
		}
	})
	// 4. 给运行中的 Session 换模型，检查下一轮请求用新模型和强度。
	t.Run("running_session_uses_new_model_next_turn", func(t *testing.T) {
		store, model := openConversationDAO(t), newConversationModel(t)
		c := createTestConversation(t, store, model)
		h := startTestConversation(t, store, model, c)
		if _, err := c.SetSessionModel(t.Context(), c.GetRootSessionID(), defs.ModelSelection{
			Ref:             otherModelRef,
			ReasoningEffort: "high",
		}); err != nil {
			t.Fatal(err)
		}
		h.input(t, session.SessionInputModeNormal, "你好")
		request := receiveSessionRequest(t, model, c.GetRootSessionID())
		if request.body["model"] != "other-upstream" || request.body["reasoning_effort"] != "high" {
			t.Fatalf("request model = %v effort = %v", request.body["model"], request.body["reasoning_effort"])
		}
		request.reply <- modelResponse{text: "好"}
	})
}

// TestConversationCreateWithModel 检查创建对话时根 Session 保存的模型和推理强度，以及无效强度或模型的错误。
func TestConversationCreateWithModel(t *testing.T) {
	// 1. 准备默认模型、指定模型、无效强度和不在目录里的模型。
	tests := []struct {
		name    string
		request defs.ModelSelection
		want    defs.ModelSelection
		wantErr string
	}{
		{
			name: "agent_default",
			want: defs.ModelSelection{Ref: testModelRef},
		},
		{
			name: "explicit_model_and_effort",
			request: defs.ModelSelection{
				Ref:             otherModelRef,
				ReasoningEffort: "high",
			},
			want: defs.ModelSelection{
				Ref:             otherModelRef,
				ReasoningEffort: "high",
			},
		},
		{
			name:    "explicit_model_default_effort",
			request: defs.ModelSelection{Ref: otherModelRef},
			want: defs.ModelSelection{
				Ref:             otherModelRef,
				ReasoningEffort: "low",
			},
		},
		{
			name:    "default_model_with_unsupported_effort",
			request: defs.ModelSelection{ReasoningEffort: "high"},
			wantErr: "does not support reasoning effort",
		},
		{
			name: "unknown_model",
			request: defs.ModelSelection{Ref: defs.ModelRef{
				ProviderID: "test",
				ModelID:    "gone",
			}},
			wantErr: "test/gone",
		},
	}
	// 2. 创建对话，核对错误或根 Session 保存的选择。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store, model := openConversationDAO(t), newConversationModel(t)
			c, err := CreateConversation(t.Context(), defs.NewConversationID(), "assistant", tt.request, defs.ExecutorSettings{}, defs.ExecutorSettings{}, conversationOpt(store, model))
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("CreateConversation() = %v, want error containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			root, found, err := store.query.GetSession(t.Context(), c.GetID(), c.GetRootSessionID())
			if err != nil || !found || root.Model != tt.want {
				t.Fatalf("root = %+v, %v, %v; want model %+v", root, found, err, tt.want)
			}
		})
	}
}

// TestConversationCreateChecksSelectedAgentModels 检查创建对话时所选原生 Agent 的模型和目录连接参数。
func TestConversationCreateChecksSelectedAgentModels(t *testing.T) {
	// 1. 准备默认模型不在目录里、压缩模型不在目录里和模型没有连接参数的情况。
	model := &defs.ModelDefinition{
		Ref: defs.ModelRef{
			ProviderID: "test",
			ModelID:    "a",
		},
		Target:        &llmkit.Target{},
		ContextWindow: 1000,
	}
	tests := []struct {
		name, agentName string
		agents          []*agent.AgentDefinition
		models          []*defs.ModelDefinition
		requested       defs.ModelSelection
		wantErr         string
	}{
		{
			name: "valid",
			agents: []*agent.AgentDefinition{{
				Name:  "assistant",
				Model: model.Ref,
			}},
			models: []*defs.ModelDefinition{model},
		},
		{
			name: "missing_default_model",
			agents: []*agent.AgentDefinition{{
				Name: "assistant",
				Model: defs.ModelRef{
					ProviderID: "test",
					ModelID:    "gone",
				},
			}},
			models:  []*defs.ModelDefinition{model},
			wantErr: `agent "assistant" uses model test/gone, which is not configured`,
		},
		{
			name: "missing_compact_model",
			agents: []*agent.AgentDefinition{{
				Name:  "assistant",
				Model: model.Ref,
				CompactModel: defs.ModelRef{
					ProviderID: "test",
					ModelID:    "gone",
				},
			}},
			models:  []*defs.ModelDefinition{model},
			wantErr: `agent "assistant" uses compact model test/gone, which is not configured`,
		},
		{
			name: "explicit_model_with_missing_default",
			agents: []*agent.AgentDefinition{{
				Name:  "assistant",
				Model: defs.ModelRef{ProviderID: "test", ModelID: "gone"},
			}},
			models:    []*defs.ModelDefinition{model},
			requested: defs.ModelSelection{Ref: model.Ref},
			wantErr:   `agent "assistant" uses model test/gone, which is not configured`,
		},
		{
			name:      "acp_with_unselected_native_agent",
			agentName: "codex-acp",
			agents: []*agent.AgentDefinition{
				{Name: "assistant", Model: defs.ModelRef{ProviderID: "test", ModelID: "gone"}},
				{Name: "codex-acp", Type: defs.AgentTypeACP, ACP: &defs.ACPCommand{Command: "codex-acp"}},
			},
		},
		{
			name: "model_without_target",
			agents: []*agent.AgentDefinition{{
				Name:  "assistant",
				Model: model.Ref,
			}},
			models:  []*defs.ModelDefinition{{Ref: model.Ref}},
			wantErr: "connection parameters",
		},
	}
	// 2. 创建对话并核对错误内容；创建成功时重新打开已保存的对话。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := openConversationDAO(t)
			opt := &ConversationOpt{
				Query: store.query, Mutation: store.mutation, WithoutExecutors: true,
				Definitions: &ConversationDefinitions{Agents: tt.agents, Models: tt.models},
			}
			agentName := tt.agentName
			if agentName == "" {
				agentName = "assistant"
			}
			created, err := CreateConversation(t.Context(), defs.NewConversationID(), agentName, tt.requested, defs.ExecutorSettings{}, defs.ExecutorSettings{}, opt)
			if (tt.wantErr == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("CreateConversation() error = %v, want error containing %q", err, tt.wantErr)
			}
			if err == nil {
				if _, err := reopenTestConversation(t, created, opt); err != nil {
					t.Fatalf("reopen Conversation: %v", err)
				}
			}
		})
	}
}

// TestConversationRejectsInvalidAgentExecutionFields 检查 Go 调用方提交的 Agent 定义是否符合执行类型约束。
func TestConversationRejectsInvalidAgentExecutionFields(t *testing.T) {
	command := &defs.ACPCommand{Command: "codex-acp"}
	ref := defs.ModelRef{ProviderID: "test", ModelID: "model"}
	for _, tt := range []struct {
		name       string
		definition agent.AgentDefinition
		wantError  string
	}{
		{name: "missing_command", definition: agent.AgentDefinition{Type: defs.AgentTypeACP}, wantError: "acp.command must not be empty"},
		{name: "blank_command", definition: agent.AgentDefinition{Type: defs.AgentTypeACP, ACP: &defs.ACPCommand{Command: " "}}, wantError: "acp.command must not be empty"},
		{name: "with_model", definition: agent.AgentDefinition{Type: defs.AgentTypeACP, ACP: command, Model: ref}, wantError: "acp agent must not configure model"},
		{name: "with_compact_model", definition: agent.AgentDefinition{Type: defs.AgentTypeACP, ACP: command, CompactModel: ref}, wantError: "acp agent must not configure compact_model"},
		{name: "with_instructions", definition: agent.AgentDefinition{Type: defs.AgentTypeACP, ACP: command, Instructions: "Be concise."}, wantError: "acp agent must not configure instructions"},
		{name: "native_with_acp", definition: agent.AgentDefinition{ACP: command}, wantError: "native agent must not configure acp"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store := openConversationDAO(t)
			tt.definition.Name = "assistant"
			opt := &ConversationOpt{
				Query: store.query, Mutation: store.mutation, WithoutExecutors: true,
				Definitions: &ConversationDefinitions{Agents: []*agent.AgentDefinition{&tt.definition}},
			}
			_, err := CreateConversation(t.Context(), defs.NewConversationID(), "assistant", defs.ModelSelection{}, defs.ExecutorSettings{}, defs.ExecutorSettings{}, opt)
			if err == nil || err.Error() != tt.wantError {
				t.Fatalf("CreateConversation() error = %v, want %q", err, tt.wantError)
			}
		})
	}
}

// TestConversationHookStartSource 检查根 Session 和子 Session 首次启动、重开后各自触发的启动 hook 和来源。
func TestConversationHookStartSource(t *testing.T) {
	// 1. 列出新根、重开根、新子和重开子的启动 hook 预期。
	tests := []struct {
		name string
		// isChild 是否由 spawn_agent 建一个子 Session 来触发 Turn？否则由根 Session 收用户输入触发。
		isChild bool
		// isReopened 是否在第一次触发后停止对话、重开，再触发一次？根 Session 再收一条输入，子 Session 再收一条消息。
		isReopened bool
		wantStarts []string
	}{
		{
			name:       "new_root_session_is_startup",
			wantStarts: []string{"root:SessionStart:startup"},
		},
		{
			name:       "reopened_root_session_with_items_is_resume",
			isReopened: true,
			wantStarts: []string{"root:SessionStart:startup", "root:SessionStart:resume"},
		},
		{
			name:       "spawned_child_session_runs_subagent_start",
			isChild:    true,
			wantStarts: []string{"child:SubagentStart:"},
		},
		{
			name:       "reopened_child_session_does_not_run_again",
			isChild:    true,
			isReopened: true,
			wantStarts: []string{"child:SubagentStart:"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// 2. 配置 hook，触发根或子 Session 的首轮，按场景重开后再提交一次输入。
			store := openConversationDAO(t)
			model := newConversationModel(t)
			hookDirectory := t.TempDir()
			logPath := filepath.Join(hookDirectory, "hooks.jsonl")
			newOpt := func() *ConversationOpt {
				opt := conversationOpt(store, model)
				opt.Definitions.Executors = newTestExecutorProvider([]executor.Executor{executor.NewLocalExecutor(&defs.ExecutorDefinition{
					ID: "local", Kind: defs.ExecutorKindLocal, WorkspaceDirectory: hookDirectory,
				})})
				for _, event := range []defs.HookEventName{defs.HookEventSessionStart, defs.HookEventSubagentStart} {
					matcher, err := hook.NewHookMatcher("")
					if err != nil {
						t.Fatal(err)
					}
					opt.Definitions.Hooks = append(opt.Definitions.Hooks, &hook.HookDefinition{
						Key: string(event), Event: event, Matcher: matcher, Command: "cat >> " + strconv.Quote(logPath), Timeout: 5 * time.Second,
					})
				}
				return opt
			}
			c, err := CreateConversation(t.Context(), defs.NewConversationID(), "assistant", defs.ModelSelection{}, defs.ExecutorSettings{}, defs.ExecutorSettings{}, newOpt())
			if err != nil {
				t.Fatal(err)
			}
			rootID := c.GetRootSessionID()
			h := startTestConversation(t, store, model, c)

			var childID defs.SessionID
			if tt.isChild {
				childID, err = h.spawnForTest(t, h.record(t, rootID), spawnCall("spawn-turn", "child"), &SpawnAgentParam{
					TaskName: "survey",
					Message:  "first task",
				})
				if err != nil {
					t.Fatal(err)
				}
				// 子任务请求先不回复，子 Session 就不会向根 Session 发完成通知。
				receiveSessionRequest(t, model, childID)
			} else {
				itemID := h.input(t, session.SessionInputModeNormal, "第一轮")
				receiveSessionRequest(t, model, rootID).reply <- modelResponse{text: "好"}
				h.waitTurnFinished(t, itemID)
			}
			if tt.isReopened {
				h.stop(t)
				loaded, err := reopenTestConversation(t, c, newOpt())
				if err != nil {
					t.Fatal(err)
				}
				h = startTestConversation(t, store, model, loaded)
				if tt.isChild {
					message := &SendMessageParam{
						SessionID: childID,
						Mode:      session.SessionInputModeNormal,
						Message:   "second task",
					}
					if _, err := h.impl().sendMessage(t.Context(), h.record(t, rootID), message); err != nil {
						t.Fatal(err)
					}
					receiveSessionRequest(t, model, childID)
				} else {
					h.input(t, session.SessionInputModeNormal, "第二轮")
					receiveSessionRequest(t, model, rootID)
				}
			}
			// 3. 核对启动事件和 startup、resume 来源。
			data, err := os.ReadFile(logPath)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
				var event struct {
					Name    string `json:"hook_event_name"`
					AgentID string `json:"agent_id"`
					Source  string `json:"source"`
				}
				if err := json.Unmarshal([]byte(line), &event); err != nil {
					t.Fatal(err)
				}
				role := "root"
				if event.AgentID != "" {
					role = "child"
				}
				got = append(got, fmt.Sprintf("%s:%s:%s", role, event.Name, event.Source))
			}
			if !slices.Equal(got, tt.wantStarts) {
				t.Fatalf("start hooks = %v, want %v", got, tt.wantStarts)
			}
		})
	}
}

// TestTurnNeedReport 检查子 Agent 读入不同来源的输入后是否汇报。
func TestTurnNeedReport(t *testing.T) {
	// 1. 准备同一子任务收到的兄弟、父方及用户消息。
	c := &conversationImpl{rootSessionID: "root"}
	child := defs.Session{ID: "child", ParentSessionID: c.rootSessionID}
	sibling := newAgentMessage(defs.Session{ID: "peer"}, child.ID, defs.AgentRelationSibling, "请核对")
	parent := newAgentMessage(defs.Session{ID: c.rootSessionID}, child.ID, defs.AgentRelationAncestor, "请汇报")
	user := &defs.Item{Kind: defs.ItemMessage, Message: &defs.Message{From: &defs.Address{Kind: defs.IdentityUser}}}
	// 2. 只按本轮实际读入的内容判断。
	for _, tt := range []struct {
		name   string
		inputs []*defs.Item
		want   bool
	}{
		{"empty", nil, true},
		{"only siblings", []*defs.Item{sibling, sibling}, false},
		{"sibling then parent", []*defs.Item{sibling, parent}, true},
		{"parent then sibling", []*defs.Item{parent, sibling}, true},
		{"sibling then user", []*defs.Item{sibling, user}, true},
		{"user", []*defs.Item{user}, true},
		{"unknown", []*defs.Item{sibling, {ID: "blocked"}}, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := c.isTurnNeedReport(child, tt.inputs); got != tt.want {
				t.Fatalf("report=%t, want %t", got, tt.want)
			}
		})
	}
}

// TestConversationRequeuedParentSteer 检查父方补充回队后只有实际处理它的轮次汇报。
func TestConversationRequeuedParentSteer(t *testing.T) {
	// 1. 用兄弟消息唤醒空闲子任务，在模型仍在执行时提交父方补充。
	store := openConversationDAO(t)
	model := newConversationModel(t)
	created := createTestConversation(t, store, model)
	root := created.GetRootSessionID()
	a := saveHistoricalAgent(t, store, created.GetID(), root, "A", nil)
	b := saveHistoricalAgent(t, store, created.GetID(), root, "B", nil)
	c, err := reopenTestConversation(t, created, conversationOpt(store, model))
	if err != nil {
		t.Fatal(err)
	}
	h := startTestConversation(t, store, model, c)
	if _, err := c.SendMessage(t.Context(), a, &SendMessageParam{SessionID: b, Message: "请核对编号"}); err != nil {
		t.Fatal(err)
	}
	receiveModelRequest(t, model).reply <- modelResponse{reasoning: "checking", hold: true}
	steer, err := c.SendMessage(t.Context(), root, &SendMessageParam{SessionID: b, Mode: session.SessionInputModeSteer, Message: "补充父方要求"})
	if err != nil {
		t.Fatal(err)
	}
	child, _ := h.impl().runningSessions.Load(b)
	unread, err := child.GetUnreadSteer(t.Context())
	if err != nil || len(unread) != 1 || unread[0].ID != steer {
		t.Fatalf("unread=%+v, err=%v", unread, err)
	}
	// 2. 中断兄弟开启的轮次，下一轮由未读的父方补充开启。
	interrupted, err := c.StopAgent(t.Context(), root, b)
	if err != nil || interrupted == "" {
		t.Fatalf("interrupt=%s, err=%v", interrupted, err)
	}
	next := receiveModelRequest(t, model)
	if !strings.Contains(requestJSON(next), "补充父方要求") || !strings.Contains(requestJSON(next), "SessionID: "+string(b)) {
		t.Fatalf("unexpected next request: %s", requestJSON(next))
	}
	next.reply <- modelResponse{text: "父方要求已完成"}
	// 3. 核对父方只收到第二轮的完成通知。
	report := receiveModelRequest(t, model)
	if !strings.Contains(requestJSON(report), "父方要求已完成") {
		t.Fatalf("unexpected report: %s", requestJSON(report))
	}
	report.reply <- modelResponse{text: "收到"}
	finished, _ := h.nextTurnFinished(t)
	latest := latestTurn(t, store, b)
	if latest.ID == interrupted || len(finished.InputItems) != 1 || finished.InputItems[0].Message.SubagentNotification.SourceTurnID != latest.ID {
		t.Fatalf("child=%+v, parent=%+v", latest, finished)
	}
}

// takeoverQuery 仅在新任接管收件箱时注入一次读失败。
type takeoverQuery struct {
	dao.Query
	remaining  atomic.Int32
	persistent atomic.Bool
}

func (q *takeoverQuery) GetSessionCheckpoint(ctx context.Context, cid defs.ConversationID, id defs.SessionID) (*defs.SessionCheckpoint, error) {
	if q.persistent.Load() || q.remaining.Add(-1) == 0 {
		return nil, errors.New("inbox read failed")
	}
	return q.Query.GetSessionCheckpoint(ctx, cid, id)
}

// TestAgentTakeoverRecovery 检查加载失败后前任仍能开轮，以及已写入的交接不会在重启后重复。
func TestAgentTakeoverRecovery(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprint(fail), func(t *testing.T) {
			ctx := t.Context()
			store, model := openConversationDAO(t), newConversationModel(t)
			opt := conversationOpt(store, model)
			q := &takeoverQuery{Query: store.query}
			opt.Query = q
			c, err := CreateConversation(ctx, defs.NewConversationID(), "assistant", defs.ModelSelection{}, defs.ExecutorSettings{}, defs.ExecutorSettings{}, opt)
			if err != nil {
				t.Fatal(err)
			}
			h := startTestConversation(t, store, model, c)
			id := c.GetRootSessionID()
			instance, _ := h.impl().runningSessions.Load(id)
			if _, err := instance.GetStatus(ctx); err != nil {
				t.Fatal(err)
			}
			if fail {
				q.remaining.Store(3)
			}
			next, err := c.SetSessionAgent(ctx, &SetSessionAgentRequest{SessionID: id, AgentName: "worker"})
			if fail {
				if err == nil || !strings.Contains(err.Error(), "inbox read failed") || h.record(t, id).AgentName != "assistant" {
					t.Fatalf("rollback: %+v %v", next, err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			// 持有过期的外部记录时，实际原生实例不能被当成外部驱动使用。
			stale := h.record(t, id)
			stale.External = &defs.ExternalSession{SessionID: "old"}
			if _, err := h.impl().getExternalSession(ctx, stale); !errors.Is(err, session.ErrSessionBusy) {
				t.Fatalf("stale binding: %v", err)
			}
			item := h.input(t, session.SessionInputModeNormal, "continue")
			receiveModelRequest(t, model).reply <- modelResponse{text: "ok"}
			h.waitTurnFinished(t, item)
			if fail {
				return
			}
			h.stop(t)
			if err := store.mutation.SetSession(ctx, next); err != nil {
				t.Fatal(err)
			}
			reopened, err := reopenTestConversation(t, c, opt)
			if err != nil {
				t.Fatal(err)
			}
			again := startTestConversation(t, store, model, reopened)
			if again.record(t, id).AgentHandoff != nil {
				t.Fatal("committed handoff still pending")
			}
		})
	}
}

// TestAgentChangeBlockedInput 检查未就绪外部驱动和恢复旧收件箱失败都不会卡住对话。
func TestAgentChangeBlockedInput(t *testing.T) {
	for _, scenario := range []string{"restoring", "persistent-read-failure"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			store, model := openConversationDAO(t), newConversationModel(t)
			opt := conversationOpt(store, model)
			q := &takeoverQuery{Query: store.query}
			opt.Query = q
			c, err := CreateConversation(ctx, defs.NewConversationID(), "assistant", defs.ModelSelection{}, defs.ExecutorSettings{}, defs.ExecutorSettings{}, opt)
			if err != nil {
				t.Fatal(err)
			}
			h := startTestConversation(t, store, model, c)
			id := c.GetRootSessionID()
			old, _ := h.impl().runningSessions.Load(id)
			if _, err := old.GetStatus(ctx); err != nil {
				t.Fatal(err)
			}
			if scenario == "restoring" {
				child := defs.Session{ID: defs.NewSessionID(), ConversationID: c.GetID(), ParentSessionID: id, AgentName: "worker", External: &defs.ExternalSession{AgentType: defs.AgentTypeACP}}
				h.impl().sessionRecords.Store(child.ID, child)
				h.impl().runningSessions.Store(child.ID, &conversationExternalSession{ready: make(chan struct{})})
				defer h.impl().runningSessions.Delete(child.ID)
				_, err = c.SendMessage(ctx, id, &SendMessageParam{SessionID: child.ID, Message: "continue", Model: "worker/large"})
				if !errors.Is(err, session.ErrSessionBusy) {
					t.Fatalf("model change during replay: %v", err)
				}
			} else {
				q.persistent.Store(true)
				_, err = c.SetSessionAgent(ctx, &SetSessionAgentRequest{SessionID: id, AgentName: "worker"})
				if err == nil || strings.Count(err.Error(), "inbox read failed") != 2 {
					t.Fatalf("resume error: %v", err)
				}
				if _, ok := h.impl().runningSessions.Load(id); ok {
					t.Fatal("paused instance remains registered")
				}
				q.persistent.Store(false)
			}
			item := h.input(t, session.SessionInputModeNormal, "continue")
			receiveModelRequest(t, model).reply <- modelResponse{text: "ok"}
			h.waitTurnFinished(t, item)
		})
	}
}

// TestUndoAgentModel 反悔时显式模型应覆盖旧选择，非法选择不改变当前会话。
func TestUndoAgentModel(t *testing.T) {
	for _, tc := range []struct{ model, want string }{{"", "test"}, {"other", "other"}, {"missing", ""}} {
		t.Run(tc.model, func(t *testing.T) {
			ctx := t.Context()
			store, model := openConversationDAO(t), newConversationModel(t)
			opt := conversationOpt(store, model)
			c, err := CreateConversation(ctx, defs.NewConversationID(), "assistant", defs.ModelSelection{}, defs.ExecutorSettings{}, defs.ExecutorSettings{}, opt)
			if err != nil {
				t.Fatal(err)
			}
			h := startTestConversation(t, store, model, c)
			id := c.GetRootSessionID()
			if _, err := c.SetSessionAgent(ctx, &SetSessionAgentRequest{SessionID: id, AgentName: "worker"}); err != nil {
				t.Fatal(err)
			}
			req := &SetSessionAgentRequest{SessionID: id, AgentName: "assistant"}
			if tc.model != "" {
				req.Model.Ref = defs.ModelRef{ProviderID: "test", ModelID: tc.model}
			}
			got, err := c.SetSessionAgent(ctx, req)
			if tc.want == "" {
				if err == nil || h.record(t, id).AgentName != "worker" {
					t.Fatalf("invalid choice: %+v %v", got, err)
				}
				return
			}
			if err != nil || got.Model.Ref.ModelID != tc.want || got.AgentHandoff != nil {
				t.Fatalf("undo: %+v %v", got, err)
			}
		})
	}
}
