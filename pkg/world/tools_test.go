package world

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/executor"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	worldpeer "github.com/VaalaCat/openvaala/pkg/world/peer"
	"github.com/VaalaCat/openvaala/pkg/worldprotocol"
	"github.com/coder/websocket"
)

func TestWorldToolDescriptions(t *testing.T) {
	// 1. 从实际工具表读取各字段的说明及默认值。
	tools, err := (&worldNodeImpl{}).GetTools(t.Context(), "source")
	if err != nil {
		t.Fatal(err)
	}
	definitions := make(map[string]*defs.ToolDefinition)
	for _, tool := range tools {
		definition := tool.GetDefinition()
		definitions[definition.Name] = definition
	}
	for _, tc := range []struct {
		tool               string
		fields             []string
		field, description string
	}{
		{"send_world_message", []string{"to", "message", "thread_id", "subject", "wait", "conversation_id", "session_id", "mode", "model", "reasoning_effort", "cwd", "initial_options"}, "wait", "是否在本轮等待远端回复，默认 true；设为 false 立即返回，后续用 get_world_message 查状态"},
		{"get_world_message", []string{"message_id", "thread_id"}, "message_id", "单条消息 ID（来自 send_world_message）；与 thread_id 至少填一个，同时传入时优先"},
		{"inspect_world_peer", []string{"to", "agent_name", "search", "cwd", "limit"}, "agent_name", "可选；指定要查询默认模型的 Agent 名称（不筛选返回的 Agent 列表）"},
		{"read_world_conversation", []string{"thread_id", "to", "conversation_id", "session_id", "cursor", "limit"}, "thread_id", "定位方式 1：本对话与远端通信产生的 thread_id（自动定位该线程绑定的远端会话，session_id 不生效）"},
		{"interrupt_world_session", []string{"thread_id", "to", "conversation_id", "session_id"}, "thread_id", "定位方式 1：本对话与远端通信产生的 thread_id（中断该线程绑定的远端会话，session_id 不生效）"},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			schema := decodeWorld[struct {
				Properties map[string]struct {
					Description string
					Default     any
				}
			}](t, definitions[tc.tool].InputSchema)
			for _, field := range tc.fields {
				if strings.TrimSpace(schema.Properties[field].Description) == "" {
					t.Errorf("missing description for %s", field)
				}
			}
			if got := schema.Properties[tc.field].Description; got != tc.description {
				t.Errorf("%s description = %q, want %q", tc.field, got, tc.description)
			}
			if tc.tool == "send_world_message" && schema.Properties["wait"].Default != true {
				t.Error("wait does not default to true")
			}
		})
	}
}

func testWorldCall(name string, args any) *defs.Item {
	// 1. 使用 Agent 交给工具的标准 Item。
	payload, _ := json.Marshal(args)
	return &defs.Item{Kind: defs.ItemToolCall, ToolCall: &defs.ToolCall{CallID: "test-call", Name: name, Arguments: string(payload)}}
}

func TestWorldTools(t *testing.T) {
	for _, tc := range []struct {
		name string
		hops int
	}{
		{"forward to next contact", 3}, {"forward limit", 1}, {"offline enqueue", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. A 投递给 B，取得真实来信线程所绑定的对话。
			f := newTestFederation(t)
			a := f.node(t, "alice", "")
			b := f.node(t, "bob", "")
			c := f.node(t, "carol", "")
			b.start(t)
			b.waitPeer(t, "alice", false)
			var source defs.ConversationID = "outgoing"
			if tc.hops > 0 {
				ch := testDialDirect(t, a, b)
				writeWireMessage(t, ch, wireMessage{Kind: "message", MessageID: "first", ThreadID: "first-thread", From: Address{Node: "alice", Domain: testDomain}, To: Address{Node: "bob", Domain: testDomain}, Body: "forward", HopLimit: tc.hops})
				if got := readWireMessage(t, ch); got.Status != "accepted" {
					t.Fatalf("incoming %+v", got)
				}
				if got := readWireMessage(t, ch); got.Kind != "reply" {
					t.Fatalf("reply %+v", got)
				}
				threadBinding, ok, err := getRecord[ThreadBinding](t.Context(), b.opt.Records, worldThreads, "first-thread")
				if err != nil || !ok {
					t.Fatal(err)
				}
				source = defs.ConversationID(threadBinding.ConversationID)
				c.start(t)
				b.waitPeer(t, "carol", true)
			} else {
				b.waitPeer(t, "carol", false)
			}
			// 2. 通过绑定工具转发到 C，并核对可见联系人与查询结果。
			tools, err := b.node.GetTools(t.Context(), source)
			if err != nil {
				t.Fatal(err)
			}
			byName := map[string]executor.Tool{}
			for _, tool := range tools {
				byName[tool.GetDefinition().Name] = tool
			}
			result := byName["list_world_peers"].Execute(t.Context(), testWorldCall("list_world_peers", struct{}{}), nil)
			if result.Result.Error != nil || len(decodeWorld[struct{ Peers []WorldPeer }](t, result.Result.Content).Peers) != 2 {
				t.Fatalf("list: %+v", result.Result)
			}
			result = byName["send_world_message"].Execute(t.Context(), testWorldCall("send_world_message", map[string]string{"to": "carol", "message": "continue"}), nil)
			if tc.hops == 1 {
				if result.Result.Error == nil || result.Result.Error.Code != "world_hop_limit_exceeded" || c.model.calls.Load() != 0 {
					t.Fatalf("hop: %+v", result.Result)
				}
				return
			}
			if result.Result.Error != nil {
				t.Fatal(result.Result.Error)
			}
			answer := decodeWorld[map[string]string](t, result.Result.Content)
			status := WorldMessageStatusReplied
			if tc.hops == 0 {
				status = WorldMessageStatusPendingOffline
			}
			outboundMessage := b.waitOutbox(t, answer["message_id"], status)
			if answer["status"] != string(status) || (tc.hops > 0 && (outboundMessage.HopLimit != tc.hops-1 || answer["reply"] != "reply-1")) {
				t.Fatalf("forward: %+v, %+v", answer, outboundMessage)
			}
			for _, args := range []map[string]string{{"message_id": outboundMessage.MessageID}, {"thread_id": outboundMessage.ThreadID}} {
				got := byName["get_world_message"].Execute(t.Context(), testWorldCall("get_world_message", args), nil)
				if got.Result.Error != nil {
					t.Fatal(got.Result.Error)
				}
			}
		})
	}
}

func TestWorldGetMessageScope(t *testing.T) {
	node := newTestFederation(t).node(t, "alice", "")
	const conversation = "source"
	const thread = "shared"
	for _, message := range []WorldMessage{
		{MessageID: "own", ThreadID: thread, ConversationID: conversation, Direction: WorldMessageDirectionOutbound, Status: WorldMessageStatusReplied, ReplyBody: "answer"},
		{MessageID: "inbound", ThreadID: thread, ConversationID: conversation, Direction: WorldMessageDirectionInbound, Status: WorldMessageStatusCompleted},
		{MessageID: "other", ThreadID: thread, ConversationID: "other", Direction: WorldMessageDirectionOutbound, Status: WorldMessageStatusReplied},
	} {
		if err := putRecord(t.Context(), node.opt.Records, worldMessages, message.MessageID, 1, message); err != nil {
			t.Fatal(err)
		}
	}
	tools, err := node.node.GetTools(t.Context(), conversation)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, messageID, threadID, errorCode string
	}{
		{"single message", "own", "", ""},
		{"inbound hidden", "inbound", "", "world_message_not_found"},
		{"other conversation hidden", "other", "", "world_message_not_found"},
		{"thread listing", "", thread, ""},
		{"message takes precedence", "own", "unused", ""},
		{"missing lookup", "", "", "invalid_arguments"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := tools[2].Execute(t.Context(), testWorldCall("get_world_message", map[string]string{"message_id": tc.messageID, "thread_id": tc.threadID}), nil).Result
			if tc.errorCode != "" {
				if result.Error == nil || result.Error.Code != tc.errorCode {
					t.Fatalf("result = %+v, want %s", result, tc.errorCode)
				}
				return
			}
			if result.Error != nil {
				t.Fatal(result.Error)
			}
			if tc.messageID == "" {
				messages := decodeWorld[[]WorldMessage](t, result.Content)
				if len(messages) != 1 || messages[0].MessageID != "own" || messages[0].Direction != WorldMessageDirectionOutbound {
					t.Fatalf("thread messages = %+v", messages)
				}
				return
			}
			message := decodeWorld[map[string]string](t, result.Content)
			if message["message_id"] != "own" || message["thread_id"] != thread || message["status"] != "replied" || message["reply"] != "answer" {
				t.Fatalf("message summary = %+v", message)
			}
		})
	}
}

func TestWorldToolWaitDeadline(t *testing.T) {
	for _, accepted := range []bool{false, true} {
		name := "no ack"
		if accepted {
			name = "accepted"
		}
		t.Run(name, func(t *testing.T) {
			// 1. 对端按场景发送确认，始终保持通道打开。
			sockets := make(chan *websocket.Conn, 1)
			endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				socket, err := websocket.Accept(w, r, nil)
				if err == nil {
					sockets <- socket
				}
			}))
			t.Cleanup(endpoint.Close)
			f := newTestFederation(t)
			a := f.node(t, "alice", "")
			b := f.node(t, "bob", endpoint.URL)
			a.start(t)
			b.start(t)
			a.waitPeer(t, "bob", true)
			tools, err := a.node.GetTools(t.Context(), "source")
			if err != nil {
				t.Fatal(err)
			}
			results := make(chan *executor.ToolExecutionResult, 1)
			go func() {
				results <- tools[1].Execute(t.Context(), testWorldCall("send_world_message", map[string]string{"to": "bob", "message": "test"}), nil)
			}()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			var socket *websocket.Conn
			select {
			case socket = <-sockets:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			acceptedChannel, err := worldpeer.AcceptSecureChannel(ctx, &worldpeer.WebSocketFrames{Conn: socket}, b.opt.Identity)
			ch := acceptedChannel.Channel
			if err != nil {
				t.Fatal(err)
			}
			defer ch.Close()
			msg := readWireMessage(t, ch)
			if accepted {
				writeWireMessage(t, ch, wireMessage{Kind: "ack", MessageID: "ack", ThreadID: msg.ThreadID, From: msg.To, To: msg.From, InReplyTo: msg.MessageID, Status: "accepted", HopLimit: 1})
			}
			// 2. 仅已确认的信可以处于 remote_running。
			want := WorldMessageStatusSending
			if accepted {
				want = WorldMessageStatusRemoteRunning
			}
			select {
			case got := <-results:
				if got.Result.Error != nil || decodeWorld[map[string]string](t, got.Result.Content)["status"] != string(want) {
					t.Fatalf("wait result: %+v", got.Result)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			outboundMessage := a.waitOutbox(t, msg.MessageID, want)
			if !outboundMessage.NotifyConversation {
				t.Fatalf("timeout: %+v", outboundMessage)
			}
		})
	}
}

func TestWorldControlTools(t *testing.T) {
	f := newTestFederation(t)
	a, b := f.node(t, "alice", ""), f.node(t, "bob", "")
	f.node(t, "offline", "")
	bridge := f.node(t, "bridge", "")
	release := make(chan struct{})
	b.model.release = release
	a.start(t)
	b.start(t)
	bridge.startHost(t, &worldBridge{})
	a.waitPeer(t, "bob", true)
	a.waitPeer(t, "offline", false)
	a.waitPeer(t, "bridge", true)

	// 1. 启动本地模型 Turn，控制工具可读取和中断它。
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	record, err := b.rt.CreateConversation(ctx, &runtime.CreateConversationRequest{AgentName: "assistant"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.rt.SubmitInput(ctx, worldInput(record.ID, "opening", "inspect this local conversation")); err != nil {
		t.Fatal(err)
	}
	awaitWorld(t, func() bool { return b.model.calls.Load() == 1 })
	const thread = "control-thread"
	message := WorldMessage{MessageID: "control-message", ThreadID: thread, Kind: "message", Direction: WorldMessageDirectionOutbound, ConversationID: "source", PeerAddr: "bob@" + testDomain}
	if err := putRecord(ctx, a.opt.Records, worldMessages, message.MessageID, 1, message); err != nil {
		t.Fatal(err)
	}
	binding := ThreadBinding{ThreadID: thread, PeerAddr: "alice@" + testDomain, ConversationID: string(record.ID), TargetSessionID: string(record.RootSessionID)}
	if err := putRecord(ctx, b.opt.Records, worldThreads, thread, 1, binding); err != nil {
		t.Fatal(err)
	}
	tools, err := a.node.GetTools(ctx, "source")
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]executor.Tool{}
	for _, tool := range tools {
		byName[tool.GetDefinition().Name] = tool
	}

	for _, tc := range []struct {
		name  string
		tool  string
		args  map[string]any
		code  string
		check func(json.RawMessage)
	}{
		{"inspect", "inspect_world_peer", map[string]any{"to": "bob", "agent_name": "assistant", "search": "inspect this"}, "", func(raw json.RawMessage) {
			got := decodeWorld[InspectNodeResult](t, raw)
			if len(got.Agents) != 2 || got.AgentDefaultModel.String() != "test/test" || len(got.Models) != 2 ||
				len(got.Conversations) != 1 || got.Conversations[0].ConversationID != record.ID || !got.Conversations[0].Running {
				t.Fatalf("inspect = %+v", got)
			}
		}},
		{"read", "read_world_conversation", map[string]any{"to": "bob", "conversation_id": record.ID, "limit": 1}, "", func(raw json.RawMessage) {
			got := decodeWorld[ReadConversationResult](t, raw)
			if got.SessionID != record.RootSessionID || len(got.Sessions) != 1 || !got.Sessions[0].Running || len(got.Items) != 1 {
				t.Fatalf("read = %+v", got)
			}
			if got.NextCursor != 0 {
				older, err := a.node.ReadConversation(ctx, ReadConversationRequest{To: "bob", ConversationID: record.ID, Cursor: got.NextCursor, Limit: 100})
				if err != nil || len(older.Items) == 0 || older.Items[len(older.Items)-1].Ordinal >= got.Items[0].Ordinal {
					t.Fatalf("older page = %+v, %v", older, err)
				}
			}
		}},
		{"read thread ignores session_id", "read_world_conversation", map[string]any{"thread_id": thread, "session_id": "ignored"}, "", func(raw json.RawMessage) {
			if got := decodeWorld[ReadConversationResult](t, raw); got.SessionID != record.RootSessionID {
				t.Fatalf("read thread = %+v", got)
			}
		}},
		{"interrupt thread ignores session_id", "interrupt_world_session", map[string]any{"thread_id": thread, "session_id": "ignored"}, "", func(raw json.RawMessage) {
			got := decodeWorld[InterruptSessionResult](t, raw)
			if got.Status != "cancel_requested" || got.TurnID == "" || got.SessionID != record.RootSessionID {
				t.Fatalf("interrupt = %+v", got)
			}
		}},
		{"missing thread", "read_world_conversation", map[string]any{"thread_id": "missing"}, "world_target_not_found", nil},
		{"missing conversation", "read_world_conversation", map[string]any{"to": "bob", "conversation_id": "missing"}, "world_target_not_found", nil},
		{"missing session", "interrupt_world_session", map[string]any{"to": "bob", "conversation_id": record.ID, "session_id": "missing"}, "world_target_not_found", nil},
		{"offline", "inspect_world_peer", map[string]any{"to": "offline"}, "world_peer_offline", nil},
		{"cross domain", "inspect_world_peer", map[string]any{"to": "bob@remote.test"}, "world_control_not_allowed", nil},
		{"bridge inspect", "inspect_world_peer", map[string]any{"to": "bridge"}, "world_control_unsupported", nil},
		{"bridge read", "read_world_conversation", map[string]any{"to": "bridge", "conversation_id": "bridge-id"}, "world_control_unsupported", nil},
		{"bridge interrupt", "interrupt_world_session", map[string]any{"to": "bridge", "conversation_id": "bridge-id"}, "world_control_unsupported", nil},
		{"bridge send", "send_world_message", map[string]any{"to": "bridge", "message": "choose model", "model": "test/test"}, "", func(raw json.RawMessage) {
			got := decodeWorld[map[string]string](t, raw)
			if got["status"] != "failed" || got["error_code"] != "world_control_unsupported" || got["message_id"] == "" || got["thread_id"] == "" {
				t.Fatalf("bridge send = %+v", got)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tool := byName[tc.tool]
			if tool == nil {
				t.Fatalf("missing tool %s", tc.tool)
			}
			result := tool.Execute(ctx, testWorldCall(tc.tool, tc.args), nil).Result
			if tc.code != "" {
				if result.Error == nil || result.Error.Code != tc.code {
					t.Fatalf("tool error = %+v, want %s", result.Error, tc.code)
				}
				return
			}
			if result.Error != nil {
				t.Fatal(result.Error)
			}
			tc.check(result.Content)
		})
	}

	// 2. 撤掉节点控制授权后，工具直接返回明确错误。
	worldHTTP(t, "PUT", f.url+"/world/v1/admin/acl", []worldprotocol.ACLRule{{
		From: []string{"node:alice"}, To: []string{"node:bob"}, Action: "deny", Capabilities: []string{"control"},
	}}, 204)
	awaitWorld(t, func() bool {
		peers, err := a.node.ListPeers(ctx)
		return err == nil && slices.ContainsFunc(peers.Peers, func(p WorldPeer) bool { return p.NodeName == "bob" && !p.CanControl })
	})
	for _, toolName := range []string{"inspect_world_peer", "send_world_message"} {
		t.Run(toolName+" without permission", func(t *testing.T) {
			result := byName[toolName].Execute(ctx, testWorldCall(toolName, map[string]any{"to": "bob", "model": "test/test", "message": "denied"}), nil).Result
			if result.Error == nil || result.Error.Code != "world_control_not_allowed" {
				t.Fatalf("unauthorized tool = %+v", result)
			}
		})
	}
}
