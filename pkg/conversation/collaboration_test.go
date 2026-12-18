package conversation

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/VaalaCat/llmkit"
	"github.com/VaalaCat/openvaala/pkg/agent"
	"github.com/VaalaCat/openvaala/pkg/dao"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/session"
	"github.com/VaalaCat/openvaala/pkg/storage"
)

// TestConversationWaitAgent 检查 wait_agent 被子任务结果、用户 steer、Agent 消息唤醒或等到超时时返回的原因和发送方，以及下一次模型请求读到的消息。
func TestConversationWaitAgent(t *testing.T) {
	// 1. 准备子任务通知、用户 steer、Agent 消息和超时场景。
	tests := []struct {
		name string
		run  func(t *testing.T, h *conversationHarness)
	}{
		{name: "unread_before_no_descendants", run: func(t *testing.T, h *conversationHarness) {
			id := h.input(t, session.SessionInputModeNormal, "wait")
			request := receiveModelRequest(t, h.model)
			steer := h.input(t, session.SessionInputModeSteer, "check tests")
			request.reply <- waitResponse("peek", `{"wait_for":"subagent_result","timeout_seconds":1}`)
			next := receiveModelRequest(t, h.model)
			var result WaitAgentResult
			decodeRequestToolResult(t, next, "peek", &result)
			if result.Reason != "user_steer" {
				t.Fatal(result)
			}
			next.reply <- modelResponse{text: "ok"}
			if done, _ := h.waitTurnFinished(t, id); !slices.Contains(defs.GetItemIDs(done.InputItems), steer) {
				t.Fatal(done)
			}
		}},
		{name: "no_running_descendants_ignores_normal", run: func(t *testing.T, h *conversationHarness) {
			h.input(t, session.SessionInputModeNormal, "wait")
			request := receiveModelRequest(t, h.model)
			h.input(t, session.SessionInputModeNormal, "later")
			request.reply <- waitResponse("idle", `{"wait_for":"subagent_result","timeout_seconds":1}`)
			next := receiveModelRequest(t, h.model)
			var result map[string]any
			decodeRequestToolResult(t, next, "idle", &result)
			if result["reason"] != "no_running_subagents" || !strings.Contains(fmt.Sprint(result), "list_agents") {
				t.Fatal(result)
			}
		}},
		{name: "only_grandchild_running", run: func(t *testing.T, h *conversationHarness) {
			root := h.record(t, h.c.GetRootSessionID())
			h.input(t, session.SessionInputModeNormal, "wait")
			request := receiveModelRequest(t, h.model)
			child, err := h.spawnForTest(t, root, spawnCall("root-turn", "child"), &SpawnAgentParam{TaskName: "child", Message: "task"})
			if err != nil {
				t.Fatal(err)
			}
			childRequest := receiveSessionRequest(t, h.model, child)
			grandchild, err := h.spawnForTest(t, h.record(t, child), spawnCall("child-turn", "grandchild"), &SpawnAgentParam{TaskName: "grandchild", Message: "long task"})
			if err != nil {
				t.Fatal(err)
			}
			receiveSessionRequest(t, h.model, grandchild)
			childRequest.reply <- modelResponse{text: "child done"}
			instance, _ := h.impl().runningSessions.Load(root.ID)
			if _, err := instance.WaitSteer(t.Context()); err != nil {
				t.Fatal(err)
			}
			request.reply <- modelResponse{text: "noted"}
			next := receiveSessionRequest(t, h.model, root.ID)
			next.reply <- waitResponse("grand", `{"wait_for":"subagent_result","timeout_seconds":1}`)
			next = receiveSessionRequest(t, h.model, root.ID)
			var result WaitAgentResult
			decodeRequestToolResult(t, next, "grand", &result)
			if result.Reason != "timeout" {
				t.Fatal(result)
			}
		}},
		{name: "no_parameters_still_waits", run: func(t *testing.T, h *conversationHarness) {
			h.input(t, session.SessionInputModeNormal, "wait")
			receiveModelRequest(t, h.model).reply <- waitResponse("default", `{}`)
			h.input(t, session.SessionInputModeSteer, "wake")
			next := receiveModelRequest(t, h.model)
			var result WaitAgentResult
			decodeRequestToolResult(t, next, "default", &result)
			if result.Reason != "user_steer" {
				t.Fatal(result)
			}
		}},
		{
			name: "wait_agent_woken_by_subagent_result",
			run: func(t *testing.T, h *conversationHarness) {
				id := h.input(t, session.SessionInputModeNormal, "delegate")
				receiveModelRequest(t, h.model).reply <- spawnResponse("spawn", "review", "check A")
				root, child := receiveRootAndTask(t, h.model, "review")
				childID := decodeSpawnAgentResult(t, root, "spawn")
				root.reply <- waitResponse("wait", `{"timeout_seconds":60}`)
				child.reply <- modelResponse{text: "child result"}
				next := receiveSessionRequest(t, h.model, h.c.GetRootSessionID())
				var waited WaitAgentResult
				decodeRequestToolResult(t, next, "wait", &waited)
				if waited.Reason != waitReasonSubagentResult || !slices.Equal(waited.From, []defs.SessionID{childID}) {
					t.Fatalf("wait=%+v", waited)
				}
				if !strings.Contains(requestJSON(next), "openvaala-subagent-notification") || !strings.Contains(requestJSON(next), "child result") {
					t.Fatalf("notification not in next request: %s", requestJSON(next))
				}
				next.reply <- modelResponse{text: "done"}
				if finished, _ := h.waitTurnFinished(t, id); finished.Status != defs.TurnStatusCompleted || len(finished.InputItems) != 2 {
					t.Fatalf("finished=%+v", finished)
				}
			},
		},
		{
			name: "wait_agent_woken_by_user_steer",
			run: func(t *testing.T, h *conversationHarness) {
				id := h.input(t, session.SessionInputModeNormal, "wait for me")
				receiveModelRequest(t, h.model).reply <- waitResponse("wait", `{"timeout_seconds":60}`)
				steer := h.input(t, session.SessionInputModeSteer, "extra requirement")
				next := receiveSessionRequest(t, h.model, h.c.GetRootSessionID())
				var waited WaitAgentResult
				decodeRequestToolResult(t, next, "wait", &waited)
				if waited.Reason != waitReasonUserSteer || len(waited.From) != 0 || !strings.Contains(requestJSON(next), "extra requirement") {
					t.Fatalf("wait=%+v request=%s", waited, requestJSON(next))
				}
				next.reply <- modelResponse{text: "ok"}
				if finished, _ := h.waitTurnFinished(t, id); !slices.Contains(defs.GetItemIDs(finished.InputItems), steer) {
					t.Fatalf("steer not read by waiting Turn: %+v", finished)
				}
			},
		},
		{
			name: "wait_agent_woken_by_agent_message",
			run: func(t *testing.T, h *conversationHarness) {
				id := h.input(t, session.SessionInputModeNormal, "delegate")
				receiveModelRequest(t, h.model).reply <- spawnResponse("spawn", "review", "check A")
				root, child := receiveRootAndTask(t, h.model, "review")
				childID := decodeSpawnAgentResult(t, root, "spawn")
				if text := requestText(t, child); !strings.Contains(text, `<hint>这条消息来自上级 Agent，不是用户。`) || !strings.Contains(text, `</hint>\ncheck A`) {
					t.Fatalf("task message lacks ancestor hint: %s", text)
				}
				root.reply <- waitResponse("wait", `{"timeout_seconds":60}`)
				child.reply <- modelResponse{calls: []llmkit.ToolCall{{
					ID:        "report",
					Name:      "send_message",
					Arguments: fmt.Sprintf(`{"session_id":%q,"message":"progress report","mode":"steer"}`, h.c.GetRootSessionID()),
				}}}
				next := receiveSessionRequest(t, h.model, h.c.GetRootSessionID())
				var waited WaitAgentResult
				decodeRequestToolResult(t, next, "wait", &waited)
				if waited.Reason != waitReasonAgentMessage || !slices.Equal(waited.From, []defs.SessionID{childID}) {
					t.Fatalf("wait=%+v", waited)
				}
				wantSender := `<session_id>` + string(childID) + `</session_id>\n<task_name>review</task_name>\n<hint>这条消息来自你的子 Agent，不是用户。`
				if text := requestText(t, next); !strings.Contains(text, wantSender) || !strings.Contains(text, `</hint>\nprogress report`) {
					t.Fatalf("agent message lacks child sender: %s", text)
				}
				next.reply <- modelResponse{text: "done"}
				// 子任务随后结束并通知根 Session，通知可能并入同一 Turn，期间的模型请求一律回复 ack。
				h.ackUntilTurnFinished(t, id)
			},
		},
		{
			name: "wait_agent_timeout",
			run: func(t *testing.T, h *conversationHarness) {
				id := h.input(t, session.SessionInputModeNormal, "wait briefly")
				receiveModelRequest(t, h.model).reply <- waitResponse("wait", `{"timeout_seconds":1}`)
				next := receiveSessionRequest(t, h.model, h.c.GetRootSessionID())
				var waited WaitAgentResult
				decodeRequestToolResult(t, next, "wait", &waited)
				if waited.Reason != waitReasonTimeout || len(waited.From) != 0 {
					t.Fatalf("wait=%+v", waited)
				}
				next.reply <- modelResponse{text: "done"}
				h.waitTurnFinished(t, id)
			},
		},
	}
	// 2. 每个场景启动独立对话执行检查。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := openConversationDAO(t)
			model := newConversationModel(t)
			tt.run(t, startTestConversation(t, store, model, createTestConversation(t, store, model)))
		})
	}
}

// TestConversationSendMessage 检查 send_message 用 normal 时另开一轮，用 steer 时并进目标的活动 Turn。
func TestConversationSendMessage(t *testing.T) {
	// 1. 分别使用 normal 和 steer 向执行中的子 Session 发消息。
	for _, tt := range []struct {
		name      string
		mode      session.SessionInputMode
		wantTurns int
	}{
		{
			name:      "normal_queues_own_turn",
			mode:      session.SessionInputModeNormal,
			wantTurns: 2,
		},
		{
			name:      "steer_joins_active_turn",
			mode:      session.SessionInputModeSteer,
			wantTurns: 1,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store := openConversationDAO(t)
			model := newConversationModel(t)
			h := startTestConversation(t, store, model, createTestConversation(t, store, model))
			root := h.record(t, h.c.GetRootSessionID())
			child, err := h.spawnForTest(t, root, spawnCall("root-turn", "a"), &SpawnAgentParam{
				TaskName: "review",
				Message:  "first",
			})
			if err != nil {
				t.Fatal(err)
			}
			first := receiveSessionRequest(t, model, child)
			if _, err := h.impl().sendMessage(t.Context(), root, &SendMessageParam{
				SessionID: child,
				Mode:      tt.mode,
				Message:   "second",
			}); err != nil {
				t.Fatal(err)
			}
			// 2. 结束首个请求，检查第二条消息被哪个 Turn 读入、一共几轮。
			first.reply <- modelResponse{text: "first done"}
			next := receiveSessionRequest(t, model, child)
			if !strings.Contains(requestJSON(next), "second") {
				t.Fatal("target missed message")
			}
			next.reply <- modelResponse{text: "second done"}
			turns := waitCompletedTurns(t, store, child, tt.wantTurns)
			for _, item := range listSessionItems(t, store, h.c.GetID(), child) {
				if itemText(item) == "second" && item.TurnID != turns[len(turns)-1].ID {
					t.Fatalf("message read by Turn %s, want %s", item.TurnID, turns[len(turns)-1].ID)
				}
			}
		})
	}
}

// TestConversationSendMessageModel 检查 send_message 带模型或强度时替换后代的选择并用于下一次请求，失败时记录不变。
func TestConversationSendMessageModel(t *testing.T) {
	// 1. 列出换模型、换强度、模型不在目录里、模型格式错误和子 Agent 改父方模型的情况。
	goneModelRef := defs.ModelRef{
		ProviderID: "test",
		ModelID:    "gone",
	}
	const notDescendantErr = "send_message can only change the model of a descendant agent"
	tests := []struct {
		name             string
		historical       bool   // 目标是否为没在运行的历史后代？否则是刚派出、首个请求还在进行的子 Agent
		agentTypeChanged bool   // 重开时历史后代的 Agent 是否由原生改为 ACP？
		spawnModel       string // 派子 Agent 时的 model
		spawnEffort      string // 派子 Agent 时的 reasoning_effort
		currentRemoved   bool   // 是否把目标当前的模型改成目录里没有的？
		fromChild        bool   // 是否由子 Agent 给直接父方发送？
		model            string
		effort           string
		wantErr          string
		wantSelection    defs.ModelSelection // 成功后目标 Session 记录里的选择，也是它下一次请求实际使用的选择
		wantUpstream     string
	}{
		{
			name:  "descendant_model_replaced",
			model: "test/other",
			wantSelection: defs.ModelSelection{
				Ref:             otherModelRef,
				ReasoningEffort: "low",
			},
			wantUpstream: "other-upstream",
		},
		{
			name:   "descendant_model_and_effort_replaced",
			model:  "test/other",
			effort: "high",
			wantSelection: defs.ModelSelection{
				Ref:             otherModelRef,
				ReasoningEffort: "high",
			},
			wantUpstream: "other-upstream",
		},
		{
			name:        "descendant_effort_only_keeps_model",
			spawnModel:  "test/other",
			spawnEffort: "low",
			effort:      "high",
			wantSelection: defs.ModelSelection{
				Ref:             otherModelRef,
				ReasoningEffort: "high",
			},
			wantUpstream: "other-upstream",
		},
		{
			name:       "idle_descendant_starts_on_new_model",
			historical: true,
			model:      "test/other",
			effort:     "high",
			wantSelection: defs.ModelSelection{
				Ref:             otherModelRef,
				ReasoningEffort: "high",
			},
			wantUpstream: "other-upstream",
		},
		{
			name:    "effort_unsupported_by_current_model",
			effort:  "high",
			wantErr: `does not support reasoning effort "high"`,
		},
		{
			name:    "model_not_configured",
			model:   "test/gone",
			wantErr: "model test/gone is not configured",
		},
		{
			name:             "reopened_descendant_agent_type_changed",
			historical:       true,
			agentTypeChanged: true,
			model:            "test/other",
			wantErr:          "agent worker type changed from native to acp",
		},
		{
			name:    "model_malformed",
			model:   "nope",
			wantErr: "provider_id/model_id",
		},
		{
			name:           "effort_only_when_current_model_removed",
			currentRemoved: true,
			effort:         "high",
			wantErr:        "model test/gone is not configured",
		},
		{
			name:      "child_cannot_change_parent_model",
			fromChild: true,
			model:     "test/other",
			wantErr:   notDescendantErr,
		},
		{
			name:      "child_cannot_change_parent_effort",
			fromChild: true,
			effort:    "high",
			wantErr:   notDescendantErr,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// 2. 准备历史或运行中的后代，按参数向目标发送消息。
			store, model := openConversationDAO(t), newConversationModel(t)
			created := createTestConversation(t, store, model)
			opt := conversationOpt(store, model)
			var historical defs.SessionID
			if tt.historical {
				historical = saveHistoricalAgent(t, store, created.GetID(), created.GetRootSessionID(), "historical", nil)
			}
			if tt.agentTypeChanged {
				saved, found, err := store.query.GetSession(t.Context(), created.GetID(), historical)
				if err != nil || !found {
					t.Fatalf("stored Session found = %t, error = %v", found, err)
				}
				saved.AgentName = "worker"
				saved.Model.Ref = opt.Definitions.Agents[1].Model
				if err := store.mutation.SetSession(t.Context(), saved); err != nil {
					t.Fatal(err)
				}
				opt.Definitions.Agents[1] = &agent.AgentDefinition{
					Name: "worker", Type: defs.AgentTypeACP, ACP: &defs.ACPCommand{Command: "fakeacp"},
				}
			}
			c, err := reopenTestConversation(t, created, opt)
			if err != nil {
				t.Fatal(err)
			}
			h := startTestConversation(t, store, model, c)
			root := h.record(t, c.GetRootSessionID())
			child := historical
			var first modelRequest
			if !tt.historical {
				if child, err = h.spawnForTest(t, root, spawnCall("root-turn", "a"), &SpawnAgentParam{
					TaskName:        "review",
					Message:         "first",
					Model:           tt.spawnModel,
					ReasoningEffort: tt.spawnEffort,
				}); err != nil {
					t.Fatal(err)
				}
				first = receiveSessionRequest(t, model, child)
			}
			if tt.currentRemoved {
				removed := h.record(t, child)
				removed.Model = defs.ModelSelection{Ref: goneModelRef}
				h.impl().sessionRecords.Store(child, removed)
			}
			before := h.record(t, child)
			source, target := root, child
			if tt.fromChild {
				source, target = before, root.ID
			}
			_, err = c.SendMessage(t.Context(), source.ID, &SendMessageParam{
				SessionID:       target,
				Mode:            session.SessionInputModeNormal,
				Message:         "second",
				Model:           tt.model,
				ReasoningEffort: tt.effort,
			})
			// 3. 失败时检查记录不变，成功时检查内存和持久化的模型选择。
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("sendMessage() = %v, want error containing %q", err, tt.wantErr)
				}
				if tt.historical {
					stored, found, err := store.query.GetSession(t.Context(), c.GetID(), child)
					if err != nil || !found || stored.Model != before.Model {
						t.Fatalf("stored model = %+v, found = %t, error = %v; want %+v", stored.Model, found, err, before.Model)
					}
				}
				if !defs.IsSameSession(h.record(t, child), before) || !defs.IsSameSession(h.record(t, root.ID), root) {
					t.Fatalf("failed send changed Session records: child %+v, before %+v", h.record(t, child), before)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := h.record(t, child).Model; got != tt.wantSelection {
				t.Fatalf("child model = %+v, want %+v", got, tt.wantSelection)
			}
			stored, found, err := store.query.GetSession(t.Context(), c.GetID(), child)
			if err != nil || !found || stored.Model != tt.wantSelection {
				t.Fatalf("stored child = %+v, %v, %v; want model %+v", stored, found, err, tt.wantSelection)
			}
			// 4. 结束旧模型的请求，检查目标下一次请求用新模型并带着消息。
			if first.reply != nil {
				first.reply <- modelResponse{text: "first done"}
			}
			next := receiveSessionRequest(t, model, child)
			if effort, _ := next.body["reasoning_effort"].(string); next.body["model"] != tt.wantUpstream || effort != tt.wantSelection.ReasoningEffort || !strings.Contains(requestJSON(next), "second") {
				t.Fatalf("next request = %s, want model %s effort %q", requestJSON(next), tt.wantUpstream, tt.wantSelection.ReasoningEffort)
			}
		})
	}
}

// TestConversationCollaborationScope 检查谁能给谁发消息、中断谁，以及 list_agents 列出的后代和兄弟。
func TestConversationCollaborationScope(t *testing.T) {
	// 1. 创建两个直接子 Session 和一个孙 Session。
	store := openConversationDAO(t)
	model := newConversationModel(t)
	h := startTestConversation(t, store, model, createTestConversation(t, store, model))
	root := h.record(t, h.c.GetRootSessionID())
	a, err := h.spawnForTest(t, root, spawnCall("root-turn", "a"), &SpawnAgentParam{
		TaskName: "A",
		Message:  "task",
	})
	if err != nil {
		t.Fatal(err)
	}
	b, err := h.spawnForTest(t, root, spawnCall("root-turn", "b"), &SpawnAgentParam{
		TaskName: "B",
		Message:  "task",
	})
	if err != nil {
		t.Fatal(err)
	}
	grandchild, err := h.spawnForTest(t, h.record(t, a), spawnCall("a-turn", "c"), &SpawnAgentParam{
		TaskName: "C",
		Message:  "task",
	})
	if err != nil {
		t.Fatal(err)
	}
	// 2. 检查普通消息、插队消息和模型选择的权限。
	for _, tt := range []struct {
		name           string
		source, target defs.SessionID
		mode           session.SessionInputMode
		model, effort  string
		allowed        bool
	}{
		{name: "parent_to_child", source: root.ID, target: a, allowed: true},
		{name: "root_to_grandchild", source: root.ID, target: grandchild, mode: session.SessionInputModeInterrupt, allowed: true},
		{name: "child_to_direct_parent", source: a, target: root.ID, allowed: true},
		{name: "parent_interrupt_denied", source: a, target: root.ID, mode: session.SessionInputModeInterrupt},
		{name: "sibling_normal", source: a, target: b, mode: session.SessionInputModeNormal, allowed: true},
		{name: "sibling_steer", source: b, target: a, mode: session.SessionInputModeSteer, allowed: true},
		{name: "sibling_interrupt", source: a, target: b, mode: session.SessionInputModeInterrupt},
		{name: "sibling_model", source: a, target: b, model: "test/other"},
		{name: "sibling_effort", source: a, target: b, effort: "high"},
		{name: "uncle_to_nephew", source: b, target: grandchild},
		{name: "nephew_to_uncle", source: grandchild, target: b},
		{name: "grandchild_to_root", source: grandchild, target: root.ID},
		{name: "self", source: a, target: a},
		{name: "unknown", source: a, target: "unknown"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := h.c.SendMessage(t.Context(), tt.source, &SendMessageParam{SessionID: tt.target, Message: "hello", Mode: tt.mode, Model: tt.model, ReasoningEffort: tt.effort})
			if tt.allowed && err != nil || !tt.allowed && !errors.Is(err, ErrSendPermissionDenied) {
				t.Fatalf("send=%v, allowed %v", err, tt.allowed)
			}
		})
	}
	// 3. 检查每个来源可见的会话、排序和运行状态。
	for _, tt := range []struct {
		source defs.SessionID
		want   []defs.SessionID
	}{
		{root.ID, []defs.SessionID{a, b, grandchild}},
		{a, []defs.SessionID{b, grandchild}},
		{b, []defs.SessionID{a}},
		{grandchild, nil},
	} {
		listed, err := h.c.ListAgents(t.Context(), tt.source, &ListAgentsParam{})
		if err != nil {
			t.Fatal(err)
		}
		var got []defs.SessionID
		for _, agent := range listed.Agents {
			if agent.Status.State == session.SessionStateStopped {
				t.Fatalf("running agent reported stopped: %+v", agent)
			}
			got = append(got, agent.Session.ID)
		}
		slices.Sort(tt.want)
		if !slices.Equal(got, tt.want) {
			t.Fatalf("list_agents(%s)=%v, want %v", tt.source, got, tt.want)
		}
	}
	// 4. 只有后代允许中断和读取历史。
	for _, tt := range []struct {
		source, target defs.SessionID
		allowed        bool
	}{{root.ID, a, true}, {root.ID, grandchild, true}, {a, b, false}, {a, root.ID, false}, {a, a, false}, {b, grandchild, false}} {
		if _, err := h.c.StopAgent(t.Context(), tt.source, tt.target); (err == nil) != tt.allowed {
			t.Fatalf("stop(%s,%s)=%v", tt.source, tt.target, err)
		}
		if _, err := h.c.ReadSessionHistory(t.Context(), tt.source, &SessionHistoryParam{SessionID: tt.target}); (err == nil) != tt.allowed {
			t.Fatalf("history(%s,%s)=%v", tt.source, tt.target, err)
		}
	}
}

// TestConversationAgentMessageRelation 检查收件方保存的来信身份。
func TestConversationAgentMessageRelation(t *testing.T) {
	// 1. 打开含两个空闲子任务的对话。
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
	// 2. 每个收件方收到一封信，核对发送者和相对身份。
	for _, tt := range []struct {
		source, target defs.SessionID
		relation       defs.AgentRelation
	}{{root, a, defs.AgentRelationAncestor}, {a, b, defs.AgentRelationSibling}, {b, root, defs.AgentRelationChild}} {
		t.Run(string(tt.relation), func(t *testing.T) {
			id, err := h.c.SendMessage(t.Context(), tt.source, &SendMessageParam{SessionID: tt.target, Message: "hello"})
			if err != nil {
				t.Fatal(err)
			}
			receiveSessionRequest(t, model, tt.target)
			items := listSessionItems(t, store, c.GetID(), tt.target)
			if !slices.ContainsFunc(items, func(item *defs.Item) bool {
				return item.ID == id && item.Message.From.ID == string(tt.source) && item.Message.AgentSender.Relation == tt.relation
			}) {
				t.Fatalf("missing %s message %s from %s", tt.relation, id, tt.source)
			}
		})
	}
}

// TestConversationInterruptAgent 检查 interrupt_agent 取消运行中后代的活动 Turn，对没在运行的后代返回空且不启动它。
func TestConversationInterruptAgent(t *testing.T) {
	// 1. 准备正在运行的后代和没在运行的历史后代。
	for _, tt := range []struct {
		name    string
		running bool
	}{
		{
			name:    "running_target",
			running: true,
		},
		{name: "historical_target"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store := openConversationDAO(t)
			model := newConversationModel(t)
			created := createTestConversation(t, store, model)
			historical := saveHistoricalAgent(t, store, created.GetID(), created.GetRootSessionID(), "historical", nil)
			c, err := reopenTestConversation(t, created, conversationOpt(store, model))
			if err != nil {
				t.Fatal(err)
			}
			h := startTestConversation(t, store, model, c)
			root := h.record(t, c.GetRootSessionID())
			target := historical
			if tt.running {
				if target, err = h.spawnForTest(t, root, spawnCall("root-turn", "a"), &SpawnAgentParam{
					TaskName: "A",
					Message:  "task",
				}); err != nil {
					t.Fatal(err)
				}
				receiveSessionRequest(t, model, target)
			}
			// 2. 取消目标的 Turn，检查运行中的目标保存为 interrupted，历史目标没被启动。
			turnID, err := h.impl().interruptAgent(t.Context(), root, target)
			if err != nil || (turnID != "") != tt.running {
				t.Fatalf("interrupt=%s %v", turnID, err)
			}
			if tt.running {
				receiveSessionRequest(t, model, root.ID).reply <- modelResponse{text: "noted"}
				if finished, _ := h.nextTurnFinished(t); finished.Status != defs.TurnStatusCompleted {
					t.Fatalf("root=%+v", finished)
				}
				if latest := latestTurn(t, store, target); latest.ID != turnID || latest.Status != defs.TurnStatusInterrupted {
					t.Fatalf("target Turn=%+v", latest)
				}
			} else if _, found := h.impl().runningSessions.Load(target); found {
				t.Fatal("interrupt started historical target")
			}
		})
	}
}

// TestConversationReadSessionHistory 检查 read_session_history 分页读后代 fork 之后的历史，游标不能越过 fork，只能读后代。
func TestConversationReadSessionHistory(t *testing.T) {
	// 1. 保存带继承历史和五条本地消息的后代 Session。
	store := openConversationDAO(t)
	model := newConversationModel(t)
	created := createTestConversation(t, store, model)
	var local []*defs.Item
	for i := range 5 {
		local = append(local, historyMessage(defs.ItemID(fmt.Sprint("local-", i)), "T", fmt.Sprint("local ", i)))
	}
	inherited := historyMessage("inherited", "parent-turn", "inherited")
	child := saveHistoricalAgent(t, store, created.GetID(), created.GetRootSessionID(), "child", append([]*defs.Item{inherited}, local...))
	c, err := reopenTestConversation(t, created, conversationOpt(store, model))
	if err != nil {
		t.Fatal(err)
	}
	impl := c.(*conversationImpl)
	root, _ := impl.sessionRecords.Load(c.GetRootSessionID())
	childRecord, _ := impl.sessionRecords.Load(child)
	// 2. 列出最新页、中间页、最后一页、游标指到 fork、非后代和自己的情况。
	for _, tt := range []struct {
		name      string
		source    defs.Session
		target    defs.SessionID
		cursor    storage.Ordinal
		limit     int
		want      []defs.ItemID
		wantNext  bool
		wantError bool
	}{
		{
			name:     "newest_page",
			source:   root,
			target:   child,
			limit:    2,
			want:     []defs.ItemID{"local-3", "local-4"},
			wantNext: true,
		},
		{
			name:     "middle_page",
			source:   root,
			target:   child,
			cursor:   6,
			limit:    2,
			want:     []defs.ItemID{"local-1", "local-2"},
			wantNext: true,
		},
		{
			name:   "last_page_stops_at_fork",
			source: root,
			target: child,
			cursor: 4,
			limit:  20,
			want:   []defs.ItemID{"local-0"},
		},
		{
			name:      "cursor_at_fork",
			source:    root,
			target:    child,
			cursor:    2,
			limit:     20,
			wantError: true,
		},
		{
			name:      "not_descendant",
			source:    childRecord,
			target:    c.GetRootSessionID(),
			limit:     20,
			wantError: true,
		},
		{
			name:      "self",
			source:    root,
			target:    root.ID,
			limit:     20,
			wantError: true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// 3. 读取历史，检查消息按正序、下一页游标和预期错误。
			page, err := impl.ReadSessionHistory(t.Context(), tt.source.ID, &SessionHistoryParam{
				SessionID: tt.target,
				Cursor:    tt.cursor,
				Limit:     tt.limit,
			})
			if (err != nil) != tt.wantError {
				t.Fatalf("page=%+v %v", page, err)
			}
			if tt.wantError {
				return
			}
			var got []defs.ItemID
			for _, logged := range page.Items {
				got = append(got, logged.Item.ID)
			}
			if !slices.Equal(got, tt.want) || (page.Next != 0) != tt.wantNext {
				t.Fatalf("history=%v next=%d, want %v next=%v", got, page.Next, tt.want, tt.wantNext)
			}
		})
	}
}

// TestConversationHistoryToolCall 检查协作历史省略工具调用的厂商数据，原会话仍保留签名。
func TestConversationHistoryToolCall(t *testing.T) {
	// 1. 在后代 Session 保存一次带签名的工具调用。
	store := openConversationDAO(t)
	model := newConversationModel(t)
	created := createTestConversation(t, store, model)
	visible := defs.ToolCall{CallID: "call-1", Name: "read_file", Arguments: `{"path":"a.txt"}`, Status: defs.ToolCallReady}
	signed := visible
	signed.ProviderData = &llmkit.ToolCallProviderData{
		Protocol: "gemini",
		Fields:   map[string]json.RawMessage{"thoughtSignature": json.RawMessage(`"opaque-signature"`)},
	}
	item := &defs.Item{ID: "call", TurnID: "T", Kind: defs.ItemToolCall, ToolCall: signed.Clone()}
	child := saveHistoricalAgent(t, store, created.GetID(), created.GetRootSessionID(), "child", []*defs.Item{
		historyMessage("inherited", "parent-turn", "inherited"), item,
	})
	c, err := reopenTestConversation(t, created, conversationOpt(store, model))
	if err != nil {
		t.Fatal(err)
	}
	// 2. 分别通过历史查询和模型工具读取这条调用。
	page, err := c.ReadSessionHistory(t.Context(), c.GetRootSessionID(), &SessionHistoryParam{SessionID: child})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("history=%+v err=%v", page, err)
	}
	h := startTestConversation(t, store, model, c)
	id := h.input(t, session.SessionInputModeNormal, "history")
	receiveModelRequest(t, model).reply <- modelResponse{calls: []llmkit.ToolCall{{
		ID: "history", Name: "read_session_history", Arguments: fmt.Sprintf(`{"session_id":%q}`, child),
	}}}
	next := receiveModelRequest(t, model)
	result := requestToolResult(t, next, "history")
	next.reply <- modelResponse{text: "done"}
	if finished, _ := h.waitTurnFinished(t, id); finished.Err != nil {
		t.Fatal(finished.Err)
	}
	var history sessionHistoryResult
	if err := json.Unmarshal(result.Content, &history); err != nil || len(history.Items) != 1 {
		t.Fatalf("tool result=%+v err=%v", result, err)
	}
	for _, field := range []string{"provider_data", "thoughtSignature", "opaque-signature"} {
		if strings.Contains(string(result.Content), field) {
			t.Errorf("tool result contains %q: %s", field, result.Content)
		}
	}
	// 3. 对照历史副本、原始 Item 和重新读取的日志。
	saved := listSessionItems(t, store, c.GetID(), child)
	for _, tt := range []struct {
		name string
		got  *defs.ToolCall
		want *defs.ToolCall
	}{
		{"history", page.Items[0].Item.ToolCall, &visible},
		{"tool_json", history.Items[0].ToolCall, &visible},
		{"copy", transformHistoryItem(item).ToolCall, &visible},
		{"source", item.ToolCall, &signed},
		{"saved", saved[len(saved)-1].ToolCall, &signed},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if !reflect.DeepEqual(tt.got, tt.want) {
				t.Fatalf("call=%+v, want %+v", tt.got, tt.want)
			}
		})
	}
}

// saveHistoricalAgent 保存一个没在运行的子 Session：第一条样本作为继承的历史放在 fork 记录前，其余作为本地历史放在后面。
func saveHistoricalAgent(t *testing.T, store *conversationStore, conversationID defs.ConversationID, parent defs.SessionID, task string, items []*defs.Item) defs.SessionID {
	t.Helper()
	// 1. 创建子 Session 记录，把第一条样本放在 fork 记录前，其余放在后面。
	record := defs.Session{
		ID:              defs.NewSessionID(),
		ConversationID:  conversationID,
		AgentName:       "assistant",
		TaskName:        task,
		ParentSessionID: parent,
		ParentTurnID:    "spawn-turn",
		ParentCallID:    task,
	}
	fork := &defs.Item{
		ID:          defs.NewItemID(),
		Kind:        defs.ItemSessionFork,
		SessionFork: &defs.SessionFork{SourceSessionID: parent},
	}
	batch := []*defs.Item{fork}
	if len(items) > 0 {
		batch = append([]*defs.Item{items[0]}, fork)
		batch = append(batch, items[1:]...)
	}
	// 2. 先写日志，再保存 Session 记录，返回 ID。
	if _, err := store.mutation.AppendItems(t.Context(), conversationID, record.ID, batch...); err != nil {
		t.Fatal(err)
	}
	if err := store.mutation.SetSession(t.Context(), record); err != nil {
		t.Fatal(err)
	}
	return record.ID
}

// saveUsageAgent 保存一个没在运行的子 Session，每份用量各存一个 completed Turn。
func saveUsageAgent(t *testing.T, store *conversationStore, conversationID defs.ConversationID, parent defs.SessionID, agentName string, usages []defs.TokenUsage) defs.SessionID {
	t.Helper()
	// 1. 保存子 Session 记录，再为每份用量保存一个 completed Turn。
	record := defs.Session{
		ID:              defs.NewSessionID(),
		ConversationID:  conversationID,
		AgentName:       agentName,
		TaskName:        agentName,
		ParentSessionID: parent,
		ParentTurnID:    "spawn-turn",
		ParentCallID:    string(defs.NewSessionID()),
	}
	if err := store.mutation.SetSession(t.Context(), record); err != nil {
		t.Fatal(err)
	}
	for _, usage := range usages {
		turn := defs.Turn{
			ID:             defs.NewTurnID(),
			ConversationID: conversationID,
			SessionID:      record.ID,
			Status:         defs.TurnStatusCompleted,
			Usage:          usage,
		}
		if err := store.mutation.SetTurn(t.Context(), turn); err != nil {
			t.Fatal(err)
		}
	}
	return record.ID
}

// waitResponse 创建模型调用 wait_agent 的回复。
func waitResponse(callID, arguments string) modelResponse {
	// 1. 填入 CallID、wait_agent 名称和参数。
	return modelResponse{calls: []llmkit.ToolCall{{
		ID:        callID,
		Name:      "wait_agent",
		Arguments: arguments,
	}}}
}

// TestGetSessionInfosUsesSelectedModelWindow 检查 ContextWindow 取 Session 所选模型的窗口，没选时用 Agent 默认模型，模型不在目录里时为 0。
func TestGetSessionInfosUsesSelectedModelWindow(t *testing.T) {
	// 1. 准备用 Agent 默认模型、选了别的模型、旧记录没有选择和模型已删掉的情况。
	tests := []struct {
		name       string
		selection  defs.ModelSelection
		legacy     bool
		removed    bool // 是否把记录里的模型改成目录里没有的？
		wantWindow int
	}{
		{
			name:       "agent_default",
			wantWindow: 8000,
		},
		{
			name:       "selected_model",
			selection:  defs.ModelSelection{Ref: otherModelRef},
			wantWindow: 64000,
		},
		{
			name:       "legacy_zero_record_uses_agent_default",
			legacy:     true,
			wantWindow: 8000,
		},
		{
			name:    "removed_model_reports_zero_window",
			removed: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// 2. 创建对话并设置 Session 模型，查询信息并核对上下文窗口。
			store, model := openConversationDAO(t), newConversationModel(t)
			opt := conversationOpt(store, model)
			opt.Definitions.Models[0].ContextWindow = 8000 // test/test 的窗口为 8000。
			c, err := CreateConversation(t.Context(), defs.NewConversationID(), "assistant", defs.ModelSelection{}, defs.ExecutorSettings{}, defs.ExecutorSettings{}, opt)
			if err != nil {
				t.Fatal(err)
			}
			impl, rootID := c.(*conversationImpl), c.GetRootSessionID()
			if tt.selection != (defs.ModelSelection{}) {
				if _, err := c.SetSessionModel(t.Context(), rootID, tt.selection); err != nil {
					t.Fatal(err)
				}
			}
			record, _ := impl.sessionRecords.Load(rootID)
			if tt.legacy {
				record.Model = defs.ModelSelection{}
			}
			if tt.removed {
				record.Model = defs.ModelSelection{Ref: defs.ModelRef{
					ProviderID: "test",
					ModelID:    "gone",
				}}
			}
			infos, err := impl.getSessionInfos(t.Context(), []defs.Session{record})
			if err != nil || len(infos) != 1 || infos[0].ContextWindow != tt.wantWindow {
				t.Fatalf("infos = %+v, %v; want window %d", infos, err, tt.wantWindow)
			}
		})
	}
}

func TestAgentListFilters(t *testing.T) {
	store, model := openConversationDAO(t), newConversationModel(t)
	c := createTestConversation(t, store, model)
	ids := make([]defs.SessionID, 105)
	for i := range ids {
		id := defs.NewSessionID()
		ids[i] = id
		rec := defs.Session{ID: id, ConversationID: c.GetID(), ParentSessionID: c.GetRootSessionID(), ParentTurnID: "turn", AgentName: "assistant", Background: i == 0}
		switch i {
		case 2:
			rec.AgentName = "external"
			rec.External = &defs.ExternalSession{AgentType: defs.AgentTypeACP, Cwd: "/other", ExecutorID: "local", SessionID: "remote"}
		case 3:
			rec.Labels = map[string]string{"team": "ops", "blank": ""}
		}
		if err := store.mutation.SetSession(t.Context(), rec); err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			records := store.database.Record()
			row, found, err := records.Get(t.Context(), dao.SessionNamespace, storage.RecordKey(string(rec.ConversationID)+"/"+string(rec.ID)))
			if err != nil || !found {
				t.Fatalf("stored session: %v %v", found, err)
			}
			row.UpdatedAt = time.Now().Add(-48 * time.Hour).UnixMilli()
			if err := records.Set(t.Context(), dao.SessionNamespace, row); err != nil {
				t.Fatal(err)
			}
		}
	}
	opt := conversationOpt(store, model)
	opt.Definitions.Agents = append(opt.Definitions.Agents, &agent.AgentDefinition{Name: "external", Type: defs.AgentTypeACP, ACP: &defs.ACPCommand{Command: "fakeacp"}})
	reopened, err := reopenTestConversation(t, c, opt)
	if err != nil {
		t.Fatal(err)
	}
	h := startTestConversation(t, store, model, reopened)
	allTime := 0
	for _, tc := range []struct {
		name           string
		filter         ListAgentsParam
		matched, shown int
	}{
		{"defaults", ListAgentsParam{}, 102, 20},
		{"across directories", ListAgentsParam{Cwd: "*"}, 103, 20},
		{"other directory", ListAgentsParam{Cwd: "/other"}, 1, 1},
		{"background", ListAgentsParam{All: true}, 103, 20},
		{"no age limit", ListAgentsParam{SessionID: ids[1], SinceHours: &allTime}, 1, 1},
		{"old hidden", ListAgentsParam{SessionID: ids[1]}, 0, 0},
		{"hard limit", ListAgentsParam{All: true, Cwd: "*", SinceHours: &allTime, Limit: 125}, 105, 100},
		{"match labels", ListAgentsParam{Labels: map[string]string{"team": "ops", "blank": ""}}, 1, 1},
		{"missing label", ListAgentsParam{Labels: map[string]string{"missing": ""}}, 0, 0},
		{"stopped by id", ListAgentsParam{SessionID: ids[3], Statuses: []session.SessionState{session.SessionStateStopped}}, 1, 1},
		{"no active match", ListAgentsParam{SessionID: ids[3], Statuses: []session.SessionState{session.SessionStateRunning}}, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := h.c.ListAgents(t.Context(), c.GetRootSessionID(), &tc.filter)
			if err != nil || result.TotalMatched != tc.matched || len(result.Agents) != tc.shown || result.Truncated != (tc.matched > tc.shown) || result.Hint == "" || result.AppliedFilter.Limit > 100 {
				t.Fatalf("list %+v %v", result, err)
			}
			if tc.name == "defaults" && (result.AppliedFilter.Limit != 20 || *result.AppliedFilter.SinceHours != 24 || result.AppliedFilter.All) {
				t.Fatalf("defaults %+v", result.AppliedFilter)
			}
		})
	}
}

func TestSuppressFinishReport(t *testing.T) {
	for _, setting := range []string{"default", "enabled", "disabled", "silent abnormal exit"} {
		t.Run(setting, func(t *testing.T) {
			notify := setting == "default" || setting == "enabled"
			var notifyParam *bool
			if setting != "default" {
				notifyParam = &notify
			}
			store := openConversationDAO(t)
			model := newConversationModel(t)
			c := createTestConversation(t, store, model)
			if setting == "silent abnormal exit" {
				opt := conversationOpt(store, model)
				opt.Query = &spawnStartupQuery{Query: store.query, root: c.GetRootSessionID()}
				var err error
				c, err = reopenTestConversation(t, c, opt)
				if err != nil {
					t.Fatal(err)
				}
			}
			h := startTestConversation(t, store, model, c)
			root := h.record(t, c.GetRootSessionID())
			spawned, err := h.impl().spawnAgent(t.Context(), root, "parent-turn", "", &SpawnAgentParam{TaskName: "check", Message: "work", NotifyOnFinish: notifyParam})
			if setting == "silent abnormal exit" {
				if err == nil || spawned.SessionID == "" {
					t.Fatalf("child startup: %+v %v", spawned, err)
				}
				h.input(t, session.SessionInputModeNormal, "still here")
				request := receiveSessionRequest(t, model, root.ID)
				body := requestJSON(request)
				if strings.Contains(body, "异常退出") || !strings.Contains(body, "still here") {
					t.Fatal(body)
				}
				return
			}
			if err != nil || spawned.InputItemID == "" {
				t.Fatalf("spawn %+v %v", spawned, err)
			}
			record := h.record(t, spawned.SessionID)
			stored, found, err := store.query.GetSession(t.Context(), root.ConversationID, spawned.SessionID)
			if err != nil || !found || stored.UpdatedAt != record.UpdatedAt {
				t.Fatalf("timestamp %+v, %+v: %v", stored, record, err)
			}
			if record.SuppressFinishReport == notify || record.ParentCallID != "" || record.UpdatedAt == 0 {
				t.Fatalf("metadata %+v", record)
			}
			receiveSessionRequest(t, model, record.ID).reply <- modelResponse{text: "done"}
			waitCompletedTurns(t, store, record.ID, 1)
			if notify {
				if body := requestJSON(receiveSessionRequest(t, model, root.ID)); !strings.Contains(body, "done") {
					t.Fatal(body)
				}
			} else {
				_, err := h.impl().sendMessage(t.Context(), record, &SendMessageParam{SessionID: root.ID, Message: "explicit", Mode: session.SessionInputModeNormal})
				if err != nil {
					t.Fatal(err)
				}
				if body := requestJSON(receiveSessionRequest(t, model, root.ID)); !strings.Contains(body, "explicit") || strings.Contains(body, "subagent_notification") {
					t.Fatal(body)
				}
			}
		})
	}
}
