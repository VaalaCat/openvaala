package e2e

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"io"
	mathrand "math/rand"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/VaalaCat/go-desktop/desktop"
	gosession "github.com/VaalaCat/go-desktop/protocol/session"
	"github.com/VaalaCat/llmkit"
	"github.com/VaalaCat/openvaala/internal/config"
	"github.com/VaalaCat/openvaala/internal/modelcatalog"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/internal/vnctest"
	"github.com/VaalaCat/openvaala/pkg/agent"
	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/dao"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/executor"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/runtimeserver"
	"github.com/VaalaCat/openvaala/pkg/sessiontoken"
	"github.com/VaalaCat/openvaala/pkg/storage/sqlite"
	"github.com/VaalaCat/openvaala/pkg/world"
	worldpeer "github.com/VaalaCat/openvaala/pkg/world/peer"
	"github.com/VaalaCat/openvaala/pkg/worldprotocol"
	"github.com/VaalaCat/openvaala/pkg/worldserver"
	"github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

const (
	federationDomain = "world.example"
	federationToken  = "federation-e2e"
	federationAPI    = "/api/v1/world"
	federationWait   = 10 * time.Second
)

func TestWorldFederation(t *testing.T) {
	t.Parallel()
	for _, scenario := range []struct {
		name string
		run  func(*testing.T, *federationServer)
	}{
		{"relay_chain", testFederationRelayChain},
		{"same_owner_control", testFederationSameOwnerControl},
		{"different_owner_message_only", testFederationDifferentOwnerControl},
		{"hop_limit", testFederationHopLimit},
		{"offline_delivery_and_cancel", testFederationOffline},
		{"reconnect_status_query", testFederationReconnect},
		{"direct_during_control_outage", testFederationDirect},
		{"revoke_node", func(t *testing.T, f *federationServer) { testFederationRevocation(t, f, false) }},
		{"revoke_owner", func(t *testing.T, f *federationServer) { testFederationRevocation(t, f, true) }},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			t.Parallel()
			f := newFederationServer(t, "domain")
			scenario.run(t, f)
		})
	}
}

func testFederationSameOwnerControl(t *testing.T, f *federationServer) {
	// 1. 启动同 owner 两节点，CLI 查到对端的模型和本地对话。
	a := f.node(t, "alice", "team", "", false)
	b := f.node(t, "bob", "team", "", false)
	a.start(t)
	b.start(t)
	a.waitPeer(t, "bob", true)
	b.waitPeer(t, "alice", true)
	local := b.submit(t, "local working conversation")
	b.model.next(t).answer("local answer")
	b.assertTurns(t, local, 1)
	local, err := b.client.GetConversation(t.Context(), local.ID)
	if err != nil {
		t.Fatal(err)
	}
	env := []string{"OPENVAALA_TOKEN=" + federationToken}
	inspect := federationCLIResult[world.InspectNodeResult](t, a, env, "inspect", "bob", "--agent", "assistant", "--search", "local working")
	if len(inspect.Agents) != 1 || inspect.Agents[0].Name != "assistant" || inspect.AgentDefaultModel.String() != "test/test" ||
		inspect.DefaultCwd == "" || !slices.ContainsFunc(inspect.Models, func(m *defs.ModelDefinition) bool { return m.Ref.String() == "test/alternate" }) ||
		len(inspect.Conversations) != 1 || inspect.Conversations[0].ConversationID != local.ID {
		t.Fatalf("inspect = %+v", inspect)
	}

	// 2. 用指定模型和 cwd 派活，远端执行工具并产生两页以上的过程历史。
	cwd := t.TempDir()
	sent := federationCLIResult[world.WorldMessage](t, a, env, "send", "bob", "remote assignment", "--model", "test/alternate", "--cwd", cwd)
	call := b.model.next(t)
	if call.model != "alternate" {
		t.Fatalf("model = %q", call.model)
	}
	call.callTool(t, "list_executors", "{}")
	b.model.next(t).answer("assignment completed")
	a.waitOutbox(t, sent.MessageID, world.WorldMessageStatusReplied)
	assignment := b.inbound(t, "remote assignment")
	if assignment.Source != defs.ConversationSourceWorld || assignment.ExecutorSettings.GetConversationDirectory() != cwd {
		t.Fatalf("assignment = %+v", assignment)
	}
	for _, tc := range []struct {
		source            string
		archived, visible bool
	}{{"", false, false}, {"world", false, true}, {"all", true, true}} {
		if tc.archived {
			if _, err := b.client.SetConversationArchived(t.Context(), &runtimeclient.SetConversationArchivedRequest{ConversationID: assignment.ID, Archived: true}); err != nil {
				t.Fatal(err)
			}
		}
		page, err := b.client.ListConversations(t.Context(), &runtimeclient.ListConversationsRequest{Source: tc.source, Archived: tc.archived, SearchTerm: assignment.Title})
		if err != nil || slices.ContainsFunc(page.Conversations, func(entry dao.ConversationListEntry) bool { return entry.Conversation.ID == assignment.ID }) != tc.visible {
			t.Fatalf("source %q archived=%t: %+v, %v", tc.source, tc.archived, page, err)
		}
	}
	var cursor uint64
	var sawCall, sawResult bool
	for pageIndex := range 20 {
		args := []string{"read", "bob", "--conversation", string(assignment.ID), "--limit", "2"}
		if cursor != 0 {
			args = append(args, "--cursor", strconv.FormatUint(cursor, 10))
		}
		page := federationCLIResult[world.ReadConversationResult](t, a, env, args...)
		if page.ConversationID != assignment.ID || page.SessionID != assignment.RootSessionID || len(page.Sessions) != 1 || page.Cwd != cwd ||
			len(page.Items) == 0 || len(page.Items) > 2 || pageIndex == 0 && page.NextCursor == 0 {
			t.Fatalf("history page = %+v", page)
		}
		for i, item := range page.Items {
			if i > 0 && page.Items[i-1].Ordinal >= item.Ordinal {
				t.Fatalf("history items out of order: %+v", page.Items)
			}
			sawCall = sawCall || item.Item.Kind == defs.ItemToolCall && item.Item.ToolCall.Name == "list_executors"
			sawResult = sawResult || item.Item.Kind == defs.ItemToolResult
		}
		if page.NextCursor == 0 {
			break
		}
		if page.NextCursor == cursor {
			t.Fatalf("read cursor did not advance: %d", cursor)
		}
		cursor = page.NextCursor
	}
	if !sawCall || !sawResult {
		t.Fatal("remote history is missing the tool call or result")
	}

	// 3. 接管本地对话，保留原来的标题和来源，再中断这次长任务。
	adopted := federationCLIResult[world.WorldMessage](t, a, env, "send", "bob", "adopt this conversation", "--conversation", string(local.ID))
	b.model.next(t)
	latest, err := b.client.GetConversation(t.Context(), local.ID)
	if err != nil || latest.Title != local.Title || latest.Source != local.Source {
		t.Fatalf("local conversation changed: before=%+v after=%+v err=%v", local, latest, err)
	}
	interrupted := federationCLIResult[world.InterruptSessionResult](t, a, env, "interrupt", "--thread", adopted.ThreadID)
	if interrupted.Status != "cancel_requested" || interrupted.TurnID == "" || interrupted.SessionID != local.RootSessionID {
		t.Fatalf("interrupt = %+v", interrupted)
	}
	a.waitOutbox(t, adopted.MessageID, world.WorldMessageStatusFailed)
	turns, err := b.client.ListTurns(t.Context(), &runtimeclient.ListTurnsRequest{ConversationID: local.ID, SessionID: local.RootSessionID})
	if err != nil || !slices.ContainsFunc(turns.Turns, func(turn defs.Turn) bool {
		return turn.ID == interrupted.TurnID && turn.Status == defs.TurnStatusInterrupted
	}) {
		t.Fatalf("interrupted Turn = %+v, %v", turns, err)
	}

	// 4. 用子 Session 的环境和令牌运行 CLI，回信唤醒该子 Session，并仅写入它的日志。
	source := a.submit(t, "delegate a task")
	parentCall := a.model.next(t)
	notifyParent := false
	child, err := a.client.SpawnSession(t.Context(), &runtimeprotocol.SpawnSessionParams{
		CollaborationSource: runtimeprotocol.CollaborationSource{ConversationID: source.ID, SourceSessionID: source.RootSessionID},
		SpawnAgentParam:     conversation.SpawnAgentParam{TaskName: "helper", Message: "wait for Bob", NotifyOnFinish: &notifyParent},
	})
	if err != nil {
		t.Fatal(err)
	}
	a.model.next(t).callTool(t, "wait_agent", `{"timeout_seconds":20}`)
	childEnv := []string{
		"OPENVAALA_TOKEN=" + sessiontoken.Issue(federationToken, source.ID, child.SessionID),
		"OPENVAALA_CONVERSATION_ID=" + string(source.ID),
		"OPENVAALA_SESSION_ID=" + string(child.SessionID),
	}
	childSent := federationCLIResult[world.WorldMessage](t, a, childEnv, "send", "bob", "reply to the child")
	if childSent.SourceSessionID != string(child.SessionID) || childSent.ConversationID != string(source.ID) {
		t.Fatalf("child send = %+v", childSent)
	}
	b.model.next(t).answer("for the child only")
	a.waitOutbox(t, childSent.MessageID, world.WorldMessageStatusReplied)
	resumed := a.model.next(t)
	var wake conversation.WaitAgentResult
	toolResult := resumed.toolResult(t)
	if toolResult.Error != nil || json.Unmarshal(toolResult.Content, &wake) != nil || wake.Reason != "agent_message" ||
		!slices.Equal(wake.From, []defs.SessionID{"bob@" + federationDomain}) {
		t.Fatalf("wait_agent = %+v (%s)", wake, toolResult.Content)
	}
	resumed.answer("child received the reply")
	parentCall.answer("delegated")
	for _, tc := range []struct {
		id       defs.SessionID
		hasReply bool
	}{{child.SessionID, true}, {source.RootSessionID, false}} {
		federationEventually(t, "reply history "+string(tc.id), func() bool {
			history, err := a.client.ListItems(t.Context(), &runtimeclient.ListItemsRequest{ConversationID: source.ID, SessionID: tc.id, Limit: 100})
			if err != nil {
				t.Fatal(err)
			}
			hasReply := slices.ContainsFunc(history.Items, func(item runtimeprotocol.LoggedItem) bool {
				message := item.Item.Message
				return message != nil && message.From != nil && message.From.Kind == defs.IdentityAgent && message.From.ID == "bob@"+federationDomain &&
					slices.ContainsFunc(message.Content, func(content *defs.Content) bool {
						return content.Text != nil && strings.Contains(content.Text.Text, "[回信]") && strings.Contains(content.Text.Text, "for the child only")
					})
			})
			return len(history.Items) > 0 && hasReply == tc.hasReply
		})
	}
	read := federationCLIResult[world.ReadConversationResult](t, a, childEnv, "read", "--thread", childSent.ThreadID)
	if read.Title != "reply to the child" || read.ConversationID == "" {
		t.Fatalf("thread history = %+v", read)
	}
}

func testFederationDifferentOwnerControl(t *testing.T, f *federationServer) {
	// 1. 给不同 owner 的节点只授予发信权限。
	a := f.node(t, "alice", "team-a", "", false)
	b := f.node(t, "bob", "team-b", "", false)
	federationHTTP(t, http.MethodPut, f.url+"/world/v1/admin/acl", nil, []worldprotocol.ACLRule{
		{From: []string{"*"}, To: []string{"*"}, Action: "allow", Capabilities: []string{worldprotocol.ACLCapabilityMessage}},
	}, http.StatusNoContent)
	a.start(t)
	b.start(t)
	a.waitPeer(t, "bob", true)
	b.waitPeer(t, "alice", true)
	env := []string{"OPENVAALA_TOKEN=" + federationToken}
	ordinary := federationCLIResult[world.WorldMessage](t, a, env, "send", "bob", "ordinary message")
	b.model.next(t).answer("ordinary reply")
	a.waitOutbox(t, ordinary.MessageID, world.WorldMessageStatusReplied)
	conv := b.inbound(t, "ordinary message")

	// 2. 派活参数和同步控制均返回明确的权限错误。
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"send", []string{"send", "bob", "denied", "--model", "test/test"}},
		{"inspect", []string{"inspect", "bob"}},
		{"read", []string{"read", "bob", "--conversation", string(conv.ID)}},
		{"interrupt", []string{"interrupt", "bob", "--conversation", string(conv.ID)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, err := runFederationCLI(t, a, env, tc.args...)
			if err == nil || !strings.Contains(body, "world_control_not_allowed") {
				t.Fatalf("command output = %q, error = %v", body, err)
			}
		})
	}
	b.model.assertCalls(t, 1)
}

// runFederationCLI 用临时 HOME 运行命令，经真实 Runtime 连接访问节点。
func runFederationCLI(t *testing.T, node *federationNode, env []string, args ...string) (string, error) {
	t.Helper()
	// 1. 每次调用使用明确的节点地址和令牌。
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, buildOpenVaala(t), append(append([]string{"world", "--json"}, args...), "--url", "ws"+strings.TrimPrefix(node.url, "http")+"/api/v1/openvaala")...)
	command.Dir = t.TempDir()
	command.Env = append(getE2EEnvironment(command.Dir), env...)
	body, err := command.CombinedOutput()
	return string(body), err
}

func federationCLIResult[T any](t *testing.T, node *federationNode, env []string, args ...string) T {
	t.Helper()
	// 1. 解码 CLI 的 JSON 输出，保留失败时的命令输出。
	output, err := runFederationCLI(t, node, env, args...)
	if err != nil {
		t.Fatalf("world %s: %v: %s", args[0], err, output)
	}
	var result T
	if err := json.Unmarshal([]byte(output), &result); err != nil {
		t.Fatalf("world %s JSON: %v: %s", args[0], err, output)
	}
	return result
}

func testFederationRelayChain(t *testing.T, f *federationServer) {
	// 三台节点都不公布直连地址，经控制面中转发信和回信。
	a := f.node(t, "alice", "team", "", false)
	b := f.node(t, "bob", "team", "", false)
	c := f.node(t, "carol", "team", "", false)
	for _, n := range []*federationNode{a, b, c} {
		n.start(t)
	}
	a.waitPeer(t, "bob", true)
	b.waitPeer(t, "carol", true)

	source := a.submit(t, "ask Bob")
	a.model.next(t).send(t, "bob", "ask Carol for the answer", true)
	b.model.next(t).send(t, "carol", "what is the answer?", true)
	c.model.next(t).answer("answer from Carol")
	b.model.next(t).result(t, world.WorldMessageStatusReplied, "answer from Carol").answer("Bob relays the answer from Carol")
	a.model.next(t).result(t, world.WorldMessageStatusReplied, "Bob relays the answer from Carol").answer("received the final reply")

	a.assertTurns(t, source, 1)
	b.assertTurns(t, b.inbound(t, "ask Carol for the answer"), 1)
	c.assertTurns(t, c.inbound(t, "what is the answer?"), 1)
	b.assertOutbox(t, "carol", world.WorldMessageStatusReplied, "answer from Carol", 4)
	a.assertOutbox(t, "bob", world.WorldMessageStatusReplied, "Bob relays the answer from Carol", 5)
	a.model.assertCalls(t, 2)
	b.model.assertCalls(t, 2)
	c.model.assertCalls(t, 1)
}

func testFederationHopLimit(t *testing.T, f *federationServer) {
	a := f.node(t, "alice", "team", "", false)
	b := f.node(t, "bob", "team", "", false)
	a.start(t)
	b.start(t)
	a.waitPeer(t, "bob", true)
	b.waitPeer(t, "alice", true)

	// 两台节点交替转发，各轮等待远端结果，逐跳消耗来信的预算。
	initial := a.send(t, "bob", "relay hop 5", "")
	sender, receiver := b, a
	var forwarding []*federationNode
	for hops := 5; hops > 1; hops-- {
		sender.model.next(t).send(t, receiver.name, fmt.Sprintf("relay hop %d", hops-1), true)
		forwarding = append(forwarding, sender)
		sender, receiver = receiver, sender
	}
	sender.model.next(t).send(t, receiver.name, "must not arrive", true)
	failed := sender.model.next(t)
	if result := failed.toolResult(t); result.Error == nil || result.Error.Code != "world_hop_limit_exceeded" {
		t.Fatalf("exhausted hop limit returned %+v", result)
	}
	const reply = "stopped at hop limit"
	failed.answer(reply)
	for _, n := range slices.Backward(forwarding) {
		n.model.next(t).result(t, world.WorldMessageStatusReplied, reply).answer(reply)
	}
	if got := a.waitOutbox(t, initial.MessageID, world.WorldMessageStatusReplied); got.ReplyBody != reply {
		t.Fatalf("reply from final hop = %+v", got)
	}
	sender.assertTurns(t, sender.inbound(t, "relay hop 1"), 1)
	for _, n := range []*federationNode{a, b} {
		for _, outboundMessage := range n.outbox(t) {
			if outboundMessage.Kind == "message" && outboundMessage.Body != fmt.Sprintf("relay hop %d", outboundMessage.HopLimit) {
				t.Fatalf("%s sent a message with an unexpected hop limit: %+v", n.name, outboundMessage)
			}
		}
	}
}

func testFederationOffline(t *testing.T, f *federationServer) {
	a := f.node(t, "alice", "team", "", false)
	b := f.node(t, "bob", "team", "", false)
	a.start(t)
	a.waitPeer(t, "bob", false)

	source := a.submit(t, "send while Bob is offline")
	a.model.next(t).send(t, "bob", "deliver when online", true)
	a.model.next(t).result(t, world.WorldMessageStatusPendingOffline, "").answer("queued")
	a.assertTurns(t, source, 1)
	queued := a.assertOutbox(t, "bob", world.WorldMessageStatusPendingOffline, "", 5)

	cancelled := a.send(t, "bob", "cancel before Bob starts", "")
	if cancelled.Status != world.WorldMessageStatusPendingOffline {
		t.Fatalf("message to cancel = %+v", cancelled)
	}
	cancelled, err := a.client.CancelWorldMessage(t.Context(), cancelled.MessageID)
	if err != nil {
		t.Fatal(err)
	}
	if cancelled.Status != world.WorldMessageStatusCancelled {
		t.Fatalf("cancelled = %+v", cancelled)
	}

	b.start(t)
	b.model.next(t).answer("Bob is back")
	replied := a.waitOutbox(t, queued.MessageID, world.WorldMessageStatusReplied)
	if replied.ReplyBody != "Bob is back" {
		t.Fatalf("queued message = %+v", replied)
	}
	notification := a.model.next(t)
	notification.userInputContains(t, "[回信] bob@"+federationDomain+"\nBob is back")
	notification.answer("received")
	a.assertTurns(t, source, 2)
	b.assertTurns(t, b.inbound(t, "deliver when online"), 1)
	a.waitOutbox(t, cancelled.MessageID, world.WorldMessageStatusCancelled)
	b.model.assertCalls(t, 1)
}

func testFederationReconnect(t *testing.T, f *federationServer) {
	proxy, ackDropped := observePairDisconnect(t, f.url)
	a := f.node(t, "alice", "team", "", false)
	b := f.node(t, "bob", "team", proxy, false)
	a.start(t)
	b.start(t)
	a.waitPeer(t, "bob", true)

	sent := a.send(t, "bob", "complete with the link down", "")
	inbound := b.model.next(t)
	select {
	case <-ackDropped:
	case <-time.After(federationWait):
		t.Fatal("did not observe the first encrypted ACK")
	}
	f.stop()
	a.waitConnected(t, false)
	b.waitConnected(t, false)
	a.waitOutbox(t, sent.MessageID, world.WorldMessageStatusUnknown)

	inbound.answer("Bob's persisted reply")
	var reply world.WorldMessage
	federationEventually(t, "Bob's reply queued while disconnected", func() bool {
		for _, outboundMessage := range b.outbox(t) {
			if outboundMessage.Kind == "reply" && outboundMessage.InReplyTo == sent.MessageID && outboundMessage.Status == world.WorldMessageStatusPendingOffline {
				reply = outboundMessage
				return true
			}
		}
		return false
	})

	// 控制面恢复后核对原消息并收取已落盘的回信。
	if err := a.client.SubscribeWorld(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.start(t)
	got := readFederationOutboxUpdate(t, a.updates, sent.MessageID)
	if got.Status != world.WorldMessageStatusReplied || got.ReplyBody != reply.Body || got.ReplyBody != "Bob's persisted reply" {
		t.Fatalf("reconciled message = %+v, queued reply = %+v", got, reply)
	}
	b.assertTurns(t, b.inbound(t, "complete with the link down"), 1)
	b.model.assertCalls(t, 1)
}

func testFederationDirect(t *testing.T, f *federationServer) {
	a := f.node(t, "alice", "team", "", true)
	b := f.node(t, "bob", "team", "", true)
	a.start(t)
	b.start(t)
	a.waitPeer(t, "bob", true)
	b.waitPeer(t, "alice", true)
	first := a.send(t, "bob", "establish direct channel", "")
	b.model.next(t).answer("direct reply")
	a.waitOutbox(t, first.MessageID, world.WorldMessageStatusReplied)

	f.stop()
	a.waitConnected(t, false)
	b.waitConnected(t, false)
	second := a.send(t, "bob", "continued without WorldServer", first.ThreadID)
	b.model.next(t).answer("reply during outage")
	if got := a.waitOutbox(t, second.MessageID, world.WorldMessageStatusReplied); got.ReplyBody != "reply during outage" {
		t.Fatalf("direct reply during outage = %+v", got)
	}
	b.assertTurns(t, b.inbound(t, "establish direct channel"), 2)
	b.model.assertCalls(t, 2)

	f.start(t)
	a.waitConnected(t, true)
	b.waitConnected(t, true)
	f.register(t, filepath.Join(t.TempDir(), "identity"), "carol", "team")
	for _, n := range []*federationNode{a, b} {
		n.waitPeer(t, "carol", false)
	}
}

func testFederationRevocation(t *testing.T, f *federationServer, owner bool) {
	federationHTTP(t, http.MethodPut, f.url+"/world/v1/admin/acl", nil, []worldprotocol.ACLRule{
		{From: []string{"owner:team"}, To: []string{"owner:shared"}, Action: "allow"},
		{From: []string{"owner:shared"}, To: []string{"owner:team"}, Action: "allow"},
	}, http.StatusNoContent)
	a := f.node(t, "alice", "team", "", true)
	b := f.node(t, "bob", "shared", "", true)
	a.start(t)
	b.start(t)
	a.waitPeer(t, "bob", true)
	b.waitPeer(t, "alice", true)
	revoked := []*federationNode{b}
	if owner {
		c := f.node(t, "carol", "shared", "", false)
		c.start(t)
		a.waitPeer(t, "carol", true)
		c.waitPeer(t, "alice", true)
		revoked = append(revoked, c)
	}

	initial := a.send(t, "bob", "open direct channel before revocation", "")
	b.model.next(t).answer("received")
	a.waitOutbox(t, initial.MessageID, world.WorldMessageStatusReplied)

	path := "/nodes/" + b.identity.NodeID + "/revoke"
	if owner {
		path = "/owners/shared/revoke"
	}
	federationHTTP(t, http.MethodPost, f.url+"/world/v1/admin"+path, nil, nil, http.StatusNoContent)
	for _, n := range revoked {
		n.waitConnected(t, false)
		federationEventually(t, n.name+" removed from Alice's directory", func() bool {
			_, found := a.peer(t, n.name)
			return !found
		})
		for _, pair := range [][2]*federationNode{{a, n}, {n, a}} {
			_, err := pair[0].client.SendWorldMessage(t.Context(), world.SendMessageRequest{To: pair[1].name, Message: "must be rejected"})
			var result *runtimeclient.ResponseError
			if !errors.As(err, &result) || result.Data == nil {
				t.Fatalf("send to revoked peer: %v", err)
			}
			code := "world_peer_not_found"
			if pair[0] == n {
				code = "world_node_revoked"
			}
			if result.Data.Code != code {
				t.Fatalf("%s → %s after revocation: %+v", pair[0].name, pair[1].name, result)
			}
		}
	}
}

type federationServer struct {
	relayMode string
	url       string
	dbPath    string
	handler   atomic.Pointer[gin.Engine]
	stop      func()
}

func newFederationServer(t *testing.T, relayMode string) *federationServer {
	t.Helper()
	f := &federationServer{relayMode: relayMode, dbPath: filepath.Join(t.TempDir(), "control", "world.db")}
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.handler.Load().ServeHTTP(w, r)
	}))
	t.Cleanup(endpoint.Close)
	f.url = endpoint.URL
	f.start(t)
	return f
}

func (f *federationServer) start(t *testing.T) {
	t.Helper()
	opt := worldserver.NewWorldServerOpt(federationDomain, f.dbPath, federationToken)
	opt.RelayMode = f.relayMode
	opt.LocalRelayURL = f.url
	server, err := worldserver.NewWorldServer(opt)
	if err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	server.RegisterRoutes(router)
	f.handler.Store(router)
	f.stop = runFederationService(t, "WorldServer", server.Run)
	federationEventually(t, "WorldServer health", func() bool {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.url+"/world/v1/healthz", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return false
		}
		resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	})
}

func (f *federationServer) register(t *testing.T, dir, name, owner string) worldpeer.NodeIdentity {
	t.Helper()
	identity, err := worldpeer.LoadOrCreateIdentity(filepath.Join(dir, "identity.json"))
	if err != nil {
		t.Fatal(err)
	}
	token := federationJSON[worldprotocol.CreateJoinTokenResponse](t, http.MethodPost, f.url+"/world/v1/admin/tokens",
		worldprotocol.CreateJoinTokenRequest{Owner: owner, ExpiresAt: time.Now().Add(time.Hour).UnixMilli()}, http.StatusCreated)
	req := worldprotocol.RegisterNodeRequest{NodeName: name, JoinToken: token.Token, SignPublic: identity.SignPublic, BoxPublic: identity.BoxPublic}
	req.Signature, err = identity.Sign(worldprotocol.RegisterSignBytes(req))
	if err != nil {
		t.Fatal(err)
	}
	federationHTTP(t, http.MethodPost, f.url+"/world/v1/nodes/register", nil, req, http.StatusCreated)
	return identity
}

type federationNode struct {
	name     string
	url      string
	identity worldpeer.NodeIdentity
	model    *federationModel
	node     world.WorldNode
	rt       runtime.Runtime
	client   runtimeclient.Client
	updates  chan world.NodeNotification
}

func (f *federationServer) node(t *testing.T, name, owner, controlURL string, direct bool, relays ...string) *federationNode {
	t.Helper()
	dir := t.TempDir()
	identity := f.register(t, filepath.Join(dir, "identity"), name, owner)
	worldDB, err := sqlite.OpenDatabase(sqlite.NewDatabaseOpt(filepath.Join(dir, "world.db"), world.WorldNamespaces()...))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { worldDB.Close() })
	rtDB, err := sqlite.OpenDatabase(sqlite.NewDatabaseOpt(filepath.Join(dir, "runtime.db"), dao.RecordNamespaces()...))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { rtDB.Close() })
	router := gin.New()
	httpServer := httptest.NewUnstartedServer(router)
	t.Cleanup(httpServer.Close)
	baseURL := "http://" + httpServer.Listener.Addr().String()
	if controlURL == "" {
		controlURL = f.url
	}
	nodeOpt := world.NewWorldNodeOpt(worldDB.Record(), identity, name, federationDomain, controlURL)
	nodeOpt.Relays = relays
	nodeOpt.AdvertiseTargets = []worldprotocol.AdvertisedTarget{{Name: "assistant", Visibility: "domain"}}
	nodeOpt.DefaultTarget = "assistant"
	nodeOpt.DefaultWait = time.Minute
	if direct {
		nodeOpt.DirectURLs = []string{baseURL}
	}
	node, err := world.NewWorldNode(nodeOpt)
	if err != nil {
		t.Fatal(err)
	}
	model := &federationModel{requests: make(chan federationModelCall, 8)}
	ref := defs.ModelRef{ProviderID: "test", ModelID: "test"}
	rt, err := runtime.NewRuntime(runtime.NewRuntimeOpt(rtDB.Record(), rtDB.Log(), worldDB.Log(), &runtime.Definitions{
		Agents: []*agent.AgentDefinition{{Name: "assistant", Model: ref}},
		Models: []*defs.ModelDefinition{
			{Ref: ref, Target: &llmkit.Target{Protocol: llmkit.ProtocolOpenAIChat, Model: "test", BaseURL: "http://127.0.0.1:1"}},
			{Ref: defs.ModelRef{ProviderID: "test", ModelID: "alternate"}, Target: &llmkit.Target{Protocol: llmkit.ProtocolOpenAIChat, Model: "alternate", BaseURL: "http://127.0.0.1:1"}},
		},
		Executors: executor.NewConfigExecutorProvider([]executor.Executor{
			executor.NewLocalExecutor(&defs.ExecutorDefinition{ID: defs.LocalExecutorID, Kind: defs.ExecutorKindLocal, WorkspaceDirectory: dir}),
		}),
		ExtraTools: node,
	}).WithModelClient(model))
	if err != nil {
		t.Fatal(err)
	}
	serverOpt := runtimeserver.NewRuntimeServerOpt(rt, federationToken)
	serverOpt.WorldNode = node
	serverOpt.Configuration = config.NewConfigFiles(&config.LoadConfigOpt{Home: dir})
	serverOpt.ModelCatalog, err = modelcatalog.NewCatalog(modelcatalog.NewCatalogOpt(filepath.Join(dir, "models.json")))
	if err != nil {
		t.Fatal(err)
	}
	server, err := runtimeserver.NewRuntimeServer(serverOpt)
	if err != nil {
		t.Fatal(err)
	}
	server.RegisterRoutes(router)
	world.RegisterDirectRoutes(router, node, nil)
	httpServer.Start()

	runFederationService(t, name+" Runtime", rt.Run)
	runFederationService(t, name+" RuntimeServer", server.Run)
	client, err := runtimeclient.NewClient(runtimeclient.NewClientOpt("ws"+strings.TrimPrefix(baseURL, "http")+"/api/v1/openvaala", federationToken))
	if err != nil {
		t.Fatal(err)
	}
	updates := make(chan world.NodeNotification, 32)
	runFederationService(t, name+" Runtime client", func(ctx context.Context) error {
		done := make(chan struct{})
		go func() {
			defer close(done)
			for event := range client.Events() {
				if update, ok := event.(*runtimeclient.WorldMessageUpdated); ok {
					updates <- update.Notification
				}
			}
		}()
		err := client.Run(ctx)
		<-done
		return err
	})
	return &federationNode{name: name, url: baseURL, identity: identity, model: model, node: node, rt: rt, client: client, updates: updates}
}

func (n *federationNode) start(t *testing.T) {
	t.Helper()
	runFederationService(t, n.name+" WorldNode", func(ctx context.Context) error { return n.node.Run(ctx, world.NewRuntimeHost(n.rt), nil) })
	n.waitConnected(t, true)
}

func (n *federationNode) submit(t *testing.T, text string) defs.Conversation {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), federationWait)
	defer cancel()
	conv, err := n.client.CreateConversation(ctx, &runtimeclient.CreateConversationRequest{AgentName: "assistant"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = n.client.SubmitInput(ctx, &runtimeclient.SubmitInputRequest{
		ConversationID: conv.ID,
		Content:        []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: text}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return conv
}

func (n *federationNode) inbound(t *testing.T, title string) defs.Conversation {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), federationWait)
	defer cancel()
	result, err := n.client.ListConversations(ctx, &runtimeclient.ListConversationsRequest{SearchTerm: title, Source: "world"})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Conversations) != 1 || result.Conversations[0].Conversation.Title != title {
		t.Fatalf("%s: want one inbound conversation %q, got %+v", n.name, title, result)
	}
	return result.Conversations[0].Conversation
}

func (n *federationNode) assertTurns(t *testing.T, conv defs.Conversation, count int) {
	t.Helper()
	federationEventually(t, fmt.Sprintf("%s: %d completed turns in %q", n.name, count, conv.Title), func() bool {
		ctx, cancel := context.WithTimeout(t.Context(), federationWait)
		defer cancel()
		result, err := n.client.ListTurns(ctx, &runtimeclient.ListTurnsRequest{ConversationID: conv.ID, SessionID: conv.RootSessionID})
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Turns) > count {
			t.Fatalf("%s: expected %d turns, got %+v", n.name, count, result.Turns)
		}
		for _, turn := range result.Turns {
			if turn.Status != defs.TurnStatusCompleted {
				return false
			}
		}
		return len(result.Turns) == count
	})
}

func (n *federationNode) waitConnected(t *testing.T, connected bool) {
	t.Helper()
	federationEventually(t, fmt.Sprintf("%s connected=%v", n.name, connected), func() bool {
		result, err := n.client.GetWorldStatus(t.Context())
		return err == nil && result.Connected == connected
	})
}

func (n *federationNode) peer(t *testing.T, name string) (world.WorldPeer, bool) {
	t.Helper()
	result, err := n.client.ListWorldPeers(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, peer := range result.Peers {
		if peer.NodeName == name {
			return peer, true
		}
	}
	return world.WorldPeer{}, false
}

func (n *federationNode) waitPeer(t *testing.T, peer string, online bool) {
	t.Helper()
	federationEventually(t, fmt.Sprintf("%s sees %s online=%v", n.name, peer, online), func() bool {
		got, ok := n.peer(t, peer)
		return ok && got.Online == online && (!online || len(got.Targets) > 0)
	})
}

func (n *federationNode) send(t *testing.T, to, message, thread string) world.WorldMessage {
	t.Helper()
	result, err := n.client.SendWorldMessage(t.Context(), world.SendMessageRequest{To: to, Message: message, ThreadID: thread})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func (n *federationNode) outbox(t *testing.T) []world.WorldMessage {
	t.Helper()
	page, err := n.client.ListWorldMessages(t.Context(), world.ListMessagesParams{Direction: "outbound"})
	if err != nil {
		t.Fatal(err)
	}
	return page.Items
}

func (n *federationNode) waitOutbox(t *testing.T, id string, status world.WorldMessageStatus) world.WorldMessage {
	t.Helper()
	var last world.WorldMessage
	t.Cleanup(func() {
		if last.Status != status && t.Failed() {
			t.Logf("%s outbox %s last observed: %+v", n.name, id, last)
		}
	})
	federationEventually(t, fmt.Sprintf("%s outbox %s = %s", n.name, id, status), func() bool {
		for _, outboundMessage := range n.outbox(t) {
			if outboundMessage.MessageID == id {
				last = outboundMessage
				return outboundMessage.Status == status
			}
		}
		return false
	})
	return last
}

// readFederationOutboxUpdate 读取第一条对应的更新，以区分状态核对与进入 sending 的重投。
func readFederationOutboxUpdate(t *testing.T, updates <-chan world.NodeNotification, id string) world.WorldMessage {
	t.Helper()
	deadline := time.After(federationWait)
	for {
		select {
		case event := <-updates:
			if event.Event != "message_updated" {
				continue
			}
			var message world.WorldMessage
			if err := json.Unmarshal(event.Data, &message); err != nil {
				t.Fatal(err)
			}
			if message.MessageID == id {
				return message
			}
		case <-deadline:
			t.Fatalf("did not receive an outbox update for %s", id)
		}
	}
}

func (n *federationNode) assertOutbox(t *testing.T, to string, status world.WorldMessageStatus, reply string, hops int) world.WorldMessage {
	t.Helper()
	var messages []world.WorldMessage
	for _, outboundMessage := range n.outbox(t) {
		if outboundMessage.Kind == "message" && outboundMessage.PeerAddr == to+"@"+federationDomain {
			messages = append(messages, outboundMessage)
		}
	}
	if len(messages) != 1 || messages[0].Status != status || messages[0].ReplyBody != reply || messages[0].HopLimit != hops {
		t.Fatalf("%s → %s: want one message (%s, %q, %d hops), got %+v", n.name, to, status, reply, hops, messages)
	}
	return messages[0]
}

func runFederationService(t *testing.T, name string, run func(context.Context) error) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx) }()
	stop := sync.OnceFunc(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil && !errors.Is(err, context.Canceled) {
				t.Errorf("%s: %v", name, err)
			}
		case <-time.After(federationWait):
			t.Errorf("%s did not stop", name)
		}
	})
	t.Cleanup(stop)
	return stop
}

func federationEventually(t *testing.T, description string, check func() bool) {
	t.Helper()
	timeout := time.NewTimer(federationWait)
	defer timeout.Stop()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for !check() {
		select {
		case <-ticker.C:
		case <-timeout.C:
			t.Fatalf("timed out waiting for %s", description)
		}
	}
}

func federationHTTP(t *testing.T, method, endpoint string, headers http.Header, body any, want int) (http.Header, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(data)
	}
	ctx, cancel := context.WithTimeout(t.Context(), federationWait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, endpoint, reader)
	if err != nil {
		t.Fatal(err)
	}
	if headers == nil {
		req.Header.Set("Authorization", "Bearer "+federationToken)
	} else {
		req.Header = headers
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != want {
		t.Fatalf("%s %s: got HTTP %d, want %d: %s", method, endpoint, resp.StatusCode, want, data)
	}
	return resp.Header, data
}

func federationJSON[T any](t *testing.T, method, endpoint string, body any, want int) T {
	t.Helper()
	_, data := federationHTTP(t, method, endpoint, nil, body, want)
	var result T
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatalf("%s %s: %v: %s", method, endpoint, err, data)
	}
	return result
}

// federationModel 把每次推理交给场景放行，真实 Agent 负责执行工具及继续模型调用。
type federationModel struct {
	calls    atomic.Int32
	requests chan federationModelCall
}

type federationModelCall struct {
	request llmkit.Request
	model   string
	reply   chan llmkit.Event
}

func (m *federationModel) Call(ctx context.Context, req llmkit.Request, target llmkit.Target, _ llmkit.CallOptions) (<-chan llmkit.Event, error) {
	m.calls.Add(1)
	call := federationModelCall{request: req, model: target.Model, reply: make(chan llmkit.Event, 2)}
	select {
	case m.requests <- call:
		return call.reply, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (m *federationModel) next(t *testing.T) federationModelCall {
	t.Helper()
	select {
	case call := <-m.requests:
		return call
	case <-time.After(federationWait):
		t.Fatalf("timed out waiting for model call after %d calls", m.calls.Load())
		return federationModelCall{}
	}
}

func (m *federationModel) assertCalls(t *testing.T, want int32) {
	t.Helper()
	if got := m.calls.Load(); got != want {
		t.Fatalf("model calls = %d, want %d", got, want)
	}
}

func (c federationModelCall) send(t *testing.T, to, text string, wait bool) {
	t.Helper()
	// 1. 调用模型收到的 World 发信工具。
	c.callTool(t, "send_world_message", fmt.Sprintf(`{"to":%q,"message":%q,"wait":%t}`, to, text, wait))
}

func (c federationModelCall) callTool(t *testing.T, name, args string) {
	t.Helper()
	// 1. 通过模型事件调用该轮已注册的真实工具。
	if !slices.ContainsFunc(c.request.Tools, func(tool llmkit.Tool) bool { return tool.Name == name }) {
		t.Fatalf("Agent did not receive the %s tool", name)
	}
	c.finish(llmkit.Event{Type: llmkit.EventToolCallEnd, ToolCall: &llmkit.StreamingToolCall{
		CallID: string(defs.NewItemID()), Name: name, Arguments: args,
	}}, "tool_calls")
}

func (c federationModelCall) answer(text string) {
	c.finish(llmkit.Event{Type: llmkit.EventContentDelta, Delta: &llmkit.DeltaPayload{Text: text}}, "stop")
}

func (c federationModelCall) finish(event llmkit.Event, reason string) {
	c.reply <- event
	c.reply <- llmkit.Event{Type: llmkit.EventDone, FinishReason: reason}
	close(c.reply)
}

func (c federationModelCall) result(t *testing.T, status world.WorldMessageStatus, reply string) federationModelCall {
	t.Helper()
	result := c.toolResult(t)
	var output struct {
		MessageID string `json:"message_id"`
		Status    world.WorldMessageStatus
		Reply     string
	}
	if result.Error != nil {
		t.Fatalf("send_world_message failed: %+v", result.Error)
	}
	if err := json.Unmarshal(result.Content, &output); err != nil {
		t.Fatalf("send_world_message returned %s: %v", result.Content, err)
	}
	if output.MessageID == "" || output.Status != status || output.Reply != reply {
		t.Fatalf("send_world_message returned %+v, want a message ID, %s, %q", output, status, reply)
	}
	return c
}

func (c federationModelCall) toolResult(t *testing.T) defs.ToolResult {
	t.Helper()
	for _, message := range slices.Backward(c.request.Messages) {
		if message.Role == llmkit.RoleTool {
			var result defs.ToolResult
			if err := result.FromLLMKit(&message); err != nil {
				t.Fatalf("decode send_world_message result: %v", err)
			}
			return result
		}
	}
	t.Fatal("model did not receive a tool result")
	return defs.ToolResult{}
}

func (c federationModelCall) userInputContains(t *testing.T, text string) {
	t.Helper()
	for _, message := range c.request.Messages {
		if message.Role == llmkit.RoleUser && slices.ContainsFunc(message.Content, func(block llmkit.ContentBlock) bool {
			return strings.Contains(block.Text, text)
		}) {
			return
		}
	}
	t.Fatalf("model did not receive user message containing %q", text)
}

// observePairDisconnect 在响应节点的 accept 连接中丢弃首个密文回执。
func observePairDisconnect(t *testing.T, base string) (string, <-chan struct{}) {
	t.Helper()
	dropped := make(chan struct{})
	var first atomic.Bool
	upstreamURL, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(upstreamURL)
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/world/v1/relay/accept" || !first.CompareAndSwap(false, true) {
			proxy.ServeHTTP(w, r)
			return
		}
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		upstream, _, err := websocket.Dial(ctx, base+r.URL.RequestURI(), nil)
		if err != nil {
			http.Error(w, err.Error(), 502)
			return
		}
		defer upstream.CloseNow()
		node, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer node.CloseNow()
		upstream.SetReadLimit(worldprotocol.ChannelFrameLimit)
		node.SetReadLimit(worldprotocol.ChannelFrameLimit)
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer cancel()
			for {
				kind, frame, err := upstream.Read(ctx)
				if err != nil || node.Write(ctx, kind, frame) != nil {
					return
				}
			}
		}()
		defer func() { cancel(); <-done }()
		for index := 0; ; index++ {
			kind, frame, err := node.Read(ctx)
			if err != nil || kind != websocket.MessageBinary {
				return
			}
			if index == 1 {
				close(dropped)
				continue
			}
			if upstream.Write(ctx, kind, frame) != nil {
				return
			}
		}
	}))
	t.Cleanup(endpoint.Close)
	return endpoint.URL, dropped
}

func TestWorldSettingsRestart(t *testing.T) {
	f := newConversationManagementFixture(t, buildOpenVaala(t))
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	path := getE2EServerConnectionPath(f.config)
	conn, err := getE2EServerConnection(path)
	if err != nil {
		t.Fatal(err)
	}
	base := strings.TrimSuffix(strings.Replace(conn.URL, "ws:", "http:", 1), "/api/v1/openvaala")
	var invite string
	for _, step := range []struct {
		name, domain  string
		join, enabled bool
	}{
		{"host", "team", false, false}, {"join", "team", true, true}, {"rename", "team2", false, false},
	} {
		t.Run(step.name, func(t *testing.T) {
			got, err := f.control.GetWorldSettings(ctx)
			if err != nil {
				t.Fatal(err)
			}
			params := runtimeprotocol.SetWorldParams{Settings: got.Settings}
			params.Settings.Server.Enabled = true
			params.Settings.Server.Domain = step.domain
			params.Settings.Relays = []string{base + "/"}
			params.Settings.WebURL = base
			params.Settings.RelayMode = "domain"
			if step.join {
				var issued worldprotocol.CreateJoinTokenResponse
				wire := openExternalWire(t, f.config)
				// serve 的健康检查不会等待 World 控制面的数据库。入网码列表和创建使用同一个数据库入口。
				federationEventually(t, "World admin database accepts requests", func() bool {
					return wire.response(t, wire.request(t, "world/admin/listTokens", nil)).Error == nil
				})
				wire.call(t, "world/admin/createToken", worldprotocol.CreateJoinTokenRequest{
					Owner: "settings", ExpiresAt: time.Now().Add(time.Hour).UnixMilli(),
				}, &issued)
				if issued.Token == "" {
					t.Fatal("missing invite token")
				}
				invite = issued.Token
				params.Join = &runtimeprotocol.WorldJoinParams{InviteCode: invite}
			}
			before, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			result, err := f.control.SetWorldSettings(ctx, params)
			if err != nil || !result.Restarting {
				t.Fatalf("set: %+v %v", result, err)
			}
			next := f.serve.waitServeHealthy(t, path, before, http.DefaultClient, 25*time.Millisecond)
			if next != conn {
				t.Fatal("serve connection address or token changed")
			}
			got, err = f.control.GetWorldSettings(ctx)
			if err != nil || got.Running.NodeEnabled != step.enabled || !got.Running.ServerEnabled || got.Settings.Server.Domain != step.domain {
				t.Fatalf("after restart: %+v %v", got, err)
			}
			if got.Settings.RelayMode != "domain" || !slices.Equal(got.Settings.Relays, params.Settings.Relays) || got.Settings.WebURL != base {
				t.Fatalf("relay settings after restart: %+v", got.Settings)
			}
			if step.join {
				federationEventually(t, "self registered node connected", func() bool {
					status, err := f.control.GetWorldStatus(ctx)
					return err == nil && status.Connected
				})
			}
			if step.name == "rename" {
				bak, _ := filepath.Glob(filepath.Join(filepath.Dir(f.config), ".local/share/openvaala/worldserver.bak-team-*/world.db"))
				if len(bak) != 1 || got.Settings.Node.Enabled || got.Settings.Node.Domain != "team" {
					t.Fatalf("archive %v, node %+v", bak, got.Settings.Node)
				}
			}
		})
		if t.Failed() {
			return
		}
	}
}

func TestWorldRPCMigration(t *testing.T) {
	directory := newFederationServer(t, "domain")
	model := newE2EModel(t)
	f := &conversationManagementFixture{
		binary: buildOpenVaala(t),
		config: writeE2EConfig(t, model.server.URL),
		model:  model,
	}
	const adminToken = "migration-test-admin"
	settings, _, err := config.LoadConfigSettings(&config.LoadConfigOpt{Home: filepath.Dir(f.config), Path: f.config})
	if err != nil {
		t.Fatal(err)
	}
	direct := "http://" + settings.Server.Listen
	directory.register(t, filepath.Join(config.GetDataDirectory(filepath.Dir(f.config)), "world"), "alice", "team")
	directory.register(t, filepath.Join(t.TempDir(), "world"), "bob", "team")
	appendE2EConfig(t, f.config, fmt.Sprintf(`
world:
  node:
    enabled: true
    name: alice
    domain: %s
    server_url: %q
    direct_urls: [%q]
    default_target: assistant
  server:
    enabled: true
    domain: migration.test
    admin_token: %s
`, federationDomain, directory.url, direct, adminToken))
	f.startServe(t)
	conn, err := getE2EServerConnection(getE2EServerConnectionPath(f.config))
	if err != nil {
		t.Fatal(err)
	}
	base := strings.TrimSuffix(strings.Replace(conn.URL, "ws://", "http://", 1), "/api/v1/openvaala")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	for _, route := range []struct{ method, path string }{
		{"GET", "/status"}, {"GET", "/peers"}, {"POST", "/messages"}, {"GET", "/messages"},
		{"DELETE", "/messages/id"}, {"POST", "/forward"}, {"GET", "/threads"}, {"GET", "/events"},
		{"GET", "/admin/nodes"}, {"POST", "/admin/nodes/id/revoke"}, {"POST", "/admin/owners/team/revoke"},
		{"GET", "/admin/tokens"}, {"POST", "/admin/tokens"}, {"DELETE", "/admin/tokens/id"},
		{"GET", "/admin/acl"}, {"PUT", "/admin/acl"},
	} {
		t.Run(route.method+route.path, func(t *testing.T) {
			for _, method := range []string{route.method, http.MethodOptions} {
				federationHTTP(t, method, base+federationAPI+route.path, http.Header{
					"Authorization":                 {"Bearer " + conn.Token},
					"Origin":                        {"https://client.example"},
					"Access-Control-Request-Method": {route.method},
				}, nil, http.StatusNotFound)
			}
		})
	}
	wire := openExternalWire(t, f.config)
	federationEventually(t, "co-hosted WorldServer ready", func() bool {
		response := wire.response(t, wire.request(t, "world/admin/getACL", nil))
		return response.Error == nil
	})
	federationHTTP(t, http.MethodGet, base+"/world/v1/admin/nodes", http.Header{}, nil, http.StatusUnauthorized)
	federationHTTP(t, http.MethodGet, base+"/world/v1/admin/nodes", http.Header{"Authorization": {"Bearer " + conn.Token}}, nil, http.StatusUnauthorized)
	federationHTTP(t, http.MethodGet, base+"/world/v1/admin/nodes", http.Header{"Authorization": {"Bearer " + adminToken}}, nil, http.StatusOK)
	_, resp, err := websocket.Dial(ctx, conn.URL, &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + adminToken}}})
	if err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("Runtime accepted control-plane token: %v, %v", resp, err)
	}

	client := f.control
	federationEventually(t, "World status connected", func() bool {
		status, err := client.GetWorldStatus(ctx)
		return err == nil && status.Enabled && status.AdminEnabled && status.Connected
	})
	peers, err := client.ListWorldPeers(ctx)
	if err != nil || len(peers.Peers) != 1 || peers.Peers[0].NodeName != "bob" {
		t.Fatalf("peers: %+v, %v", peers, err)
	}
	if err := client.SubscribeWorld(ctx); err != nil {
		t.Fatal(err)
	}
	sent, err := client.SendWorldMessage(ctx, world.SendMessageRequest{To: "bob", Message: "manual"})
	if err != nil || sent.Status != world.WorldMessageStatusPendingOffline {
		t.Fatalf("send: %+v, %v", sent, err)
	}
	if err := client.UnsubscribeWorld(ctx); err != nil {
		t.Fatal(err)
	}

	conversation, err := client.CreateConversation(ctx, &runtimeclient.CreateConversationRequest{AgentName: "assistant"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.SubmitInput(ctx, &runtimeclient.SubmitInputRequest{
		ConversationID: conversation.ID,
		Content:        []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: "question"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	model.next(t).reply <- e2eModelReply{text: "answer"}
	f.waitTurnsCompleted(t, conversation.ID, conversation.RootSessionID, 1)
	history, err := client.ListItems(ctx, &runtimeclient.ListItemsRequest{
		ConversationID: conversation.ID, SessionID: conversation.RootSessionID,
	})
	if err != nil {
		t.Fatal(err)
	}
	var selected []defs.ItemID
	for _, item := range history.Items {
		if item.Item.Kind == defs.ItemMessage {
			selected = append(selected, item.Item.ID)
		}
	}
	if len(selected) != 2 {
		t.Fatalf("expected user and assistant messages, got %v", selected)
	}
	slices.Reverse(selected)
	forwarded, err := client.ForwardWorldConversation(ctx, world.ForwardRequest{
		ConversationID: conversation.ID, To: "bob", ItemIDs: selected, Note: "note",
	})
	if err != nil || forwarded.Body != `question

answer

note` {
		t.Fatalf("forward: %+v, %v", forwarded, err)
	}
	limit := 1
	params := world.ListMessagesParams{Limit: &limit, PeerAddresses: []string{sent.PeerAddr, sent.PeerAddr}}
	page, err := client.ListWorldMessages(ctx, params)
	if err != nil || len(page.Items) != 1 || page.Items[0].MessageID != forwarded.MessageID || page.NextCursor.ID == "" {
		t.Fatalf("first message page: %+v, %v", page, err)
	}
	params.CursorID = &page.NextCursor.ID
	page, err = client.ListWorldMessages(ctx, params)
	if err != nil || len(page.Items) != 1 || page.Items[0].MessageID != sent.MessageID || page.NextCursor.ID != "" {
		t.Fatalf("second message page: %+v, %v", page, err)
	}
	threadPage, err := client.ListWorldThreads(ctx, world.ListThreadsParams{ConversationID: string(conversation.ID), Limit: &limit})
	if err != nil || threadPage.Items == nil {
		t.Fatalf("threads: %+v, %v", threadPage, err)
	}
	cancelled, err := client.CancelWorldMessage(ctx, sent.MessageID)
	if err != nil || cancelled.Status != world.WorldMessageStatusCancelled {
		t.Fatalf("cancel: %+v, %v", cancelled, err)
	}
	_, err = client.CancelWorldMessage(ctx, sent.MessageID)
	var response *runtimeclient.ResponseError
	if !errors.As(err, &response) || response.Data == nil || response.Data.Code != "world_outbox_not_cancellable" ||
		response.Message != fmt.Sprintf("message %q can only be cancelled while pending_offline", sent.MessageID) {
		t.Fatalf("second cancel: %v", err)
	}

	rules := []worldprotocol.ACLRule{{Priority: 1, From: []string{"*"}, To: []string{"*"}, Action: "allow"}}
	wire.call(t, "world/admin/replaceACL", rules, nil)
	var gotRules []worldprotocol.ACLRule
	wire.call(t, "world/admin/getACL", nil, &gotRules)
	if len(gotRules) != 1 || gotRules[0].Action != "allow" {
		t.Fatalf("ACL: %+v", gotRules)
	}
	var invite worldprotocol.CreateJoinTokenResponse
	wire.call(t, "world/admin/createToken", worldprotocol.CreateJoinTokenRequest{
		Owner: "team", Reusable: true, ExpiresAt: time.Now().Add(time.Hour).UnixMilli(),
	}, &invite)
	if invite.Token == "" {
		t.Fatalf("issue invite: %+v", invite)
	}
	nodes := make([]worldprotocol.RegisterNodeResponse, 0, 2)
	for _, name := range []string{"office", "lab"} {
		id, err := worldpeer.LoadOrCreateIdentity(filepath.Join(t.TempDir(), "world", "identity.json"))
		if err != nil {
			t.Fatal(err)
		}
		req := worldprotocol.RegisterNodeRequest{NodeName: name, JoinToken: invite.Token, SignPublic: id.SignPublic, BoxPublic: id.BoxPublic}
		req.Signature, err = id.Sign(worldprotocol.RegisterSignBytes(req))
		if err != nil {
			t.Fatal(err)
		}
		nodes = append(nodes, federationJSON[worldprotocol.RegisterNodeResponse](t, http.MethodPost, base+"/world/v1/nodes/register", req, http.StatusCreated))
	}
	wire.call(t, "world/admin/revokeToken", runtimeprotocol.WorldTokenParams{ID: invite.ID}, nil)
	var tokens []worldprotocol.JoinTokenInfo
	wire.call(t, "world/admin/listTokens", nil, &tokens)
	if len(tokens) != 1 || tokens[0].ID != invite.ID || tokens[0].UsedCount != 2 || tokens[0].RevokedAt == 0 {
		t.Fatalf("tokens: %+v", tokens)
	}
	wire.call(t, "world/admin/revokeNode", runtimeprotocol.WorldNodeParams{NodeID: nodes[0].NodeID}, nil)
	wire.call(t, "world/admin/revokeOwner", runtimeprotocol.WorldOwnerParams{Owner: "team"}, nil)
	var list []worldprotocol.AdminNode
	wire.call(t, "world/admin/listNodes", nil, &list)
	if len(list) != 2 || slices.ContainsFunc(list, func(node worldprotocol.AdminNode) bool { return node.RevokedAt == 0 }) {
		t.Fatalf("nodes: %+v", list)
	}
	// 同服管理 RPC 导入调用域，分别由直连和同服 relay 查询活动成员。
	caller, err := worldpeer.LoadOrCreateIdentity(filepath.Join(t.TempDir(), "caller", "domain.json"))
	if err != nil {
		t.Fatal(err)
	}
	declared := worldprotocol.PeerDomain{Domain: "caller.test", PublicKey: caller.SignPublic, Entries: worldprotocol.PeerEntries{DirectURLs: []string{base}}}
	raw, _ := json.Marshal(declared)
	var added worldprotocol.PeerDomain
	wire.call(t, "world/admin/addDomain", worldprotocol.AddDomainRequest{Card: declared.Domain + "#" + base64.RawURLEncoding.EncodeToString(raw)}, &added)
	if added.Domain != declared.Domain {
		t.Fatal(added)
	}
	var domains worldprotocol.ListDomainsResult
	wire.call(t, "world/admin/listDomains", nil, &domains)
	if len(domains.Domains) != 1 {
		t.Fatal(domains)
	}
	_, encoded, _ := strings.Cut(domains.SelfCard, "#")
	data, err := base64.RawURLEncoding.DecodeString(encoded)
	var self worldprotocol.PeerDomain
	if err != nil || json.Unmarshal(data, &self) != nil || !slices.Equal(self.Entries.DirectURLs, []string{direct}) || !slices.Equal(self.Entries.Relays, []string{direct}) {
		t.Fatalf("self card: %+v %v", self, err)
	}
	channel, _, err := new(worldpeer.PeerDialer).DialPeer(ctx, worldpeer.RemoteAccessTarget{Name: self.Domain, PublicKey: self.PublicKey, Entries: self.Entries}, &caller, worldpeer.ChannelPurposeDomain)
	if err != nil {
		t.Fatal(err)
	}
	trust, _ := json.Marshal(worldprotocol.DomainTrustMessage{Op: "trust_response", Domain: declared.Domain, Decision: "accepted"})
	if err = channel.WriteMessage(ctx, trust); err != nil {
		t.Fatal(err)
	}
	if _, err = channel.ReadMessage(ctx); err != nil {
		t.Fatal(err)
	}
	channel.Close()
	for _, entries := range []worldprotocol.PeerEntries{{DirectURLs: self.Entries.DirectURLs}, {Relays: self.Entries.Relays}} {
		ch, _, err := new(worldpeer.PeerDialer).DialPeer(ctx, worldpeer.RemoteAccessTarget{Name: self.Domain, PublicKey: self.PublicKey, Entries: entries}, &caller, worldpeer.ChannelPurposeDomain)
		if err != nil {
			t.Fatal(err)
		}
		if err = ch.WriteMessage(ctx, []byte(`{"op":"lookup","node":"office"}`)); err != nil {
			t.Fatal(err)
		}
		data, err = ch.ReadMessage(ctx)
		ch.Close()
		var result map[string]any
		if err != nil || json.Unmarshal(data, &result) != nil || result["code"] != "world_peer_not_found" || result["error"] != `world peer "office@migration.test" is not in directory` {
			t.Fatalf("revoked member: %s, %v", data, err)
		}
	}
	wire.call(t, "world/admin/deleteDomain", runtimeprotocol.WorldDomainParams{Domain: declared.Domain}, nil)
	wire.call(t, "world/admin/listDomains", nil, &domains)
	if len(domains.Domains) != 0 {
		t.Fatal(domains)
	}

}

func TestWorldDialRoutes(t *testing.T) {
	t.Parallel()
	binary := buildOpenVaala(t)
	const address = "bob@" + federationDomain
	for _, tc := range []struct {
		name                         string
		direct, stopHome, stopPublic bool
	}{
		{"direct", true, false, false},
		{"home relay", false, false, false},
		{"second relay", false, true, false},
		{"all unavailable", false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			homeAddress := getFreeAddress(t)
			homeURL := "http://" + homeAddress
			homeConfig := writeE2EConfigWithoutModels(t)
			appendE2EConfig(t, homeConfig, fmt.Sprintf("\nworld:\n  server: {enabled: true, domain: %s, admin_token: %s}\n", federationDomain, federationToken))
			home, _ := startE2EProcess(t, binary, homeConfig, []string{"world", "serve", "--listen", homeAddress}, false)
			federationEventually(t, "home relay", func() bool {
				resp, err := http.Get(homeURL + "/world/v1/healthz")
				if err != nil {
					return false
				}
				resp.Body.Close()
				return resp.StatusCode == 200
			})

			publicConfig := writeE2EConfigWithoutModels(t)
			appendE2EConfig(t, publicConfig, "\nworld: {relay_mode: public}\n")
			public, _ := startE2EServe(t, binary, publicConfig)
			publicConn, err := getE2EServerConnection(getE2EServerConnectionPath(publicConfig))
			if err != nil {
				t.Fatal(err)
			}
			publicURL := strings.TrimSuffix(publicConn.URL, "/api/v1/openvaala")
			upstream, _ := url.Parse(homeURL)
			observed := httptest.NewServer(httputil.NewSingleHostReverseProxy(upstream))
			t.Cleanup(observed.Close)
			directory := &federationServer{url: observed.URL}
			sender := directory.register(t, filepath.Join(t.TempDir(), "identity"), "alice", "team")
			b := &conversationManagementFixture{binary: binary, config: writeE2EConfig(t, "http://127.0.0.1:1")}
			cfg, _, err := config.LoadConfigSettings(&config.LoadConfigOpt{Home: filepath.Dir(b.config), Path: b.config})
			if err != nil {
				t.Fatal(err)
			}
			direct := "http://" + cfg.Server.Listen
			identity := directory.register(t, filepath.Join(cfg.GetDataDirectory(), "world"), "bob", "team")
			directURLs := "[]"
			if tc.direct {
				directURLs = fmt.Sprintf("[%q]", direct)
			}
			appendE2EConfig(t, b.config, fmt.Sprintf("\nworld:\n  relays: [%q]\n  node: {enabled: true, name: bob, domain: %s, server_url: %q, direct_urls: %s}\n", publicURL, federationDomain, observed.URL, directURLs))
			b.startServe(t)
			t.Cleanup(b.stopControl)
			entries := worldprotocol.PeerEntries{Relays: []string{observed.URL, publicURL}}
			if tc.direct {
				entries.DirectURLs = []string{direct}
			}
			federationEventually(t, "node attachments", func() bool {
				status, err := b.control.GetWorldStatus(t.Context())
				return err == nil && status.Connected && len(status.RelayAttachments) == 2 && status.RelayAttachments[0].Connected && status.RelayAttachments[1].Connected
			})
			if tc.stopHome {
				home.stop(t)
			}
			if tc.stopPublic {
				public.stop(t)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			channel, route, err := new(worldpeer.PeerDialer).DialPeer(ctx, worldpeer.RemoteAccessTarget{Name: address, PublicKey: identity.SignPublic, Entries: entries}, &sender, worldpeer.ChannelPurposeWorld)
			if tc.stopPublic {
				if world.ErrorCode(err) != "world_target_unreachable" || !strings.Contains(err.Error(), observed.URL) || !strings.Contains(err.Error(), publicURL) {
					t.Fatal(err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer channel.Close()
			switch {
			case tc.direct:
				if route != (worldpeer.PeerRoute{URL: direct}) {
					t.Fatalf("route = %+v, want direct %s", route, direct)
				}
			case tc.stopHome:
				if route.RelayEntry != publicURL {
					t.Fatalf("route = %+v, want available public relay %s", route, publicURL)
				}
			default:
				if !slices.Contains(entries.Relays, route.RelayEntry) {
					t.Fatalf("route = %+v, want one of the discovered relays", route)
				}
			}
			query := map[string]any{"kind": "status_query", "message_id": "query", "in_reply_to": "absent", "thread_id": "example", "from": world.Address{Node: "alice", Domain: federationDomain}, "to": world.Address{Node: "bob", Domain: federationDomain}}
			body, err := json.Marshal(query)
			if err != nil {
				t.Fatal(err)
			}
			if tc.direct || tc.stopHome {
				body = append(body, bytes.Repeat([]byte(" "), (16<<20)-len(body))...)
			}
			if err = channel.WriteMessage(ctx, body); err != nil {
				t.Fatal(err)
			}
			reply, err := channel.ReadMessage(ctx)
			var ack struct{ Status string }
			if err != nil || json.Unmarshal(reply, &ack) != nil || ack.Status != "not_found" {
				t.Fatalf("reply %s, %v", reply, err)
			}
		})
	}
}

func TestWorldControlPlaneRelayStatus(t *testing.T) {
	binary := buildOpenVaala(t)
	publicConfig := writeE2EConfigWithoutModels(t)
	appendE2EConfig(t, publicConfig, "\nworld: {relay_mode: public}\n")
	public, _ := startE2EServe(t, binary, publicConfig)
	conn, err := getE2EServerConnection(getE2EServerConnectionPath(publicConfig))
	if err != nil {
		t.Fatal(err)
	}
	relay := strings.TrimSuffix(conn.URL, "/api/v1/openvaala")
	domain := &conversationManagementFixture{binary: binary, config: writeE2EConfigWithoutModels(t)}
	appendE2EConfig(t, domain.config, fmt.Sprintf("\nworld: {server: {enabled: true, domain: home.test}, relays: [%q]}\n", relay))
	domain.startServe(t)
	t.Cleanup(domain.stopControl)
	for _, connected := range []bool{true, false} {
		if !connected {
			public.stop(t)
		}
		federationEventually(t, fmt.Sprintf("domain attachment connected=%t", connected), func() bool {
			status, err := domain.control.GetWorldStatus(t.Context())
			return err == nil && status.AdminEnabled && !status.Enabled && slices.Equal(status.RelayAttachments, []world.RelayStatus{{URL: relay, Connected: connected}})
		})
	}
}

// TestWorldCrossDomainDelivery 用两个独立域、三个节点和公共 relay 验证双向身份和断线恢复。
func TestWorldCrossDomainDelivery(t *testing.T) {
	t.Parallel()
	binary := buildOpenVaala(t)
	relayConfig := writeE2EConfigWithoutModels(t)
	relayAddr := getFreeAddress(t)
	startE2EProcess(t, binary, relayConfig, []string{"world", "serve", "--listen", relayAddr, "--relay-mode", "public"}, false)
	relayURL := "http://" + relayAddr
	entries := worldprotocol.PeerEntries{Relays: []string{relayURL}}

	type domainProcess struct {
		config, addr, base, card string
		process                  *e2eProcess
	}
	startDomain := func(d *domainProcess) {
		t.Helper()
		d.process, _ = startE2EProcess(t, binary, d.config, []string{"world", "serve", "--listen", d.addr}, false)
		federationEventually(t, "domain health", func() bool {
			resp, err := http.Get(d.base + "/world/v1/healthz")
			if err != nil {
				return false
			}
			defer resp.Body.Close()
			return resp.StatusCode == 200
		})
	}
	domain := func(name string) *domainProcess {
		t.Helper()
		d := &domainProcess{config: writeE2EConfigWithoutModels(t), addr: getFreeAddress(t)}
		d.base = "http://" + d.addr
		appendE2EConfig(t, d.config, fmt.Sprintf("\nworld:\n  relay_mode: off\n  relays: [%q]\n  server: {enabled: true, domain: %s, admin_token: %s}\n", relayURL, name, federationToken))
		startDomain(d)
		result := federationJSON[worldprotocol.ListDomainsResult](t, "GET", d.base+"/world/v1/admin/domains", nil, 200)
		if !strings.HasPrefix(result.SelfCard, name+"#") {
			t.Fatal(result)
		}
		d.card = result.SelfCard
		return d
	}
	home, bobDomain := domain("home"), domain("bob.org")
	model := newE2EModel(t)
	var turns atomic.Int32
	modelCtx, stopModel := context.WithCancel(t.Context())
	defer stopModel()
	go func() {
		for {
			select {
			case <-modelCtx.Done():
				return
			case req := <-model.requests:
				turns.Add(1)
				req.reply <- e2eModelReply{text: "received"}
			}
		}
	}()
	node := func(d *domainProcess, name, domain, defaultTarget string) (*conversationManagementFixture, worldpeer.NodeIdentity) {
		t.Helper()
		f := &conversationManagementFixture{binary: binary, config: writeE2EConfig(t, model.server.URL)}
		cfg, _, err := config.LoadConfigSettings(&config.LoadConfigOpt{Home: filepath.Dir(f.config), Path: f.config})
		if err != nil {
			t.Fatal(err)
		}
		base := &federationServer{url: d.base}
		id := base.register(t, filepath.Join(cfg.GetDataDirectory(), "world"), name, "team")
		if err := os.WriteFile(filepath.Join(filepath.Dir(f.config), "agents", "public.yaml"), []byte("name: public\ninstructions: Reply.\nmodel: {provider: local, model: default}\n"), 0600); err != nil {
			t.Fatal(err)
		}
		appendE2EConfig(t, f.config, fmt.Sprintf(`
world:
  relays: [%q]
  node:
    enabled: true
    name: %s
    domain: %s
    server_url: %q
    default_target: %s
    advertise_targets: [{name: assistant, visibility: domain}, {name: public, visibility: public}]
`, relayURL, name, domain, d.base, defaultTarget))
		f.startServe(t)
		t.Cleanup(func() { f.stopControl() })
		return f, id
	}
	waitNode := func(f *conversationManagementFixture, connected bool) {
		t.Helper()
		federationEventually(t, "node control and public relay", func() bool {
			st, err := f.control.GetWorldStatus(t.Context())
			return err == nil && st.Connected == connected && len(st.RelayAttachments) == 2 && st.RelayAttachments[1].Connected
		})
	}
	importCard := func(d *domainProcess, card string) worldprotocol.PeerDomain {
		return federationJSON[worldprotocol.PeerDomain](t, "POST", d.base+"/world/v1/admin/domains", worldprotocol.AddDomainRequest{Card: card}, 201)
	}
	bobCard := importCard(home, bobDomain.card)
	alice, aliceID := node(home, "alice", "home", "assistant")
	waitNode(alice, true)
	send := func(f *conversationManagementFixture, to, body string) world.WorldMessage {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		msg, err := f.control.SendWorldMessage(ctx, world.SendMessageRequest{To: to, Message: body, Wait: true})
		if err != nil {
			t.Fatal(err)
		}
		return msg
	}
	domainsPath := "/world/v1/admin/domains"
	state := func(d *domainProcess, want string) {
		t.Helper()
		federationEventually(t, want, func() bool {
			res := federationJSON[worldprotocol.ListDomainsResult](t, "GET", d.base+domainsPath, nil, 200)
			return len(res.Domains) == 1 && res.Domains[0].Status == want
		})
	}
	denied := func() {
		t.Helper()
		_, err := alice.control.SendWorldMessage(t.Context(), world.SendMessageRequest{To: "bob@bob.org/public", Message: "not connected"})
		var rpc *runtimeclient.ResponseError
		if !errors.As(err, &rpc) || rpc.Data.Code != "world_domain_not_trusted" {
			t.Fatalf("send: %v", err)
		}
	}
	state(home, worldprotocol.DomainPendingOutbound)
	denied()
	state(bobDomain, worldprotocol.DomainPendingInbound)
	// 决定送达前发起域离线；重启和本地拒发均保留待确认，重新建域通道时取回已保存的拒绝。
	home.process.stop(t)
	federationHTTP(t, "POST", bobDomain.base+domainsPath+"/home/reject", nil, nil, 204)
	startDomain(home)
	waitNode(alice, true)
	denied()
	state(home, worldprotocol.DomainPendingOutbound)
	federationHTTP(t, "POST", home.base+domainsPath, nil, worldprotocol.AddDomainRequest{Card: bobDomain.card}, 200)
	state(home, worldprotocol.DomainRejected)
	denied()
	clear := func() {
		federationHTTP(t, "DELETE", home.base+domainsPath+"/bob.org", nil, nil, 204)
		federationHTTP(t, "DELETE", bobDomain.base+domainsPath+"/home", nil, nil, 204)
	}
	clear()
	importCard(home, bobDomain.card)
	state(bobDomain, worldprotocol.DomainPendingInbound)
	other := bobCard
	other.PublicKey = aliceID.SignPublic
	raw, _ := json.Marshal(other)
	conflict := federationJSON[map[string]string](t, "POST", home.base+domainsPath, worldprotocol.AddDomainRequest{Card: other.Domain + "#" + base64.RawURLEncoding.EncodeToString(raw)}, 409)
	if conflict["code"] != "world_domain_name_taken" {
		t.Fatal(conflict)
	}
	home.process.stop(t)
	federationHTTP(t, "POST", bobDomain.base+domainsPath+"/home/accept", nil, nil, 204)
	startDomain(home)
	state(home, worldprotocol.DomainPendingOutbound)
	state(bobDomain, worldprotocol.DomainMutual)
	cold, _ := node(home, "cold", "home", "assistant")
	bob, bobID := node(bobDomain, "bob", "bob.org", "public")
	for _, n := range []*conversationManagementFixture{alice, cold, bob} {
		waitNode(n, true)
	}
	// 已接受的对端发起查人，同一通道先补回接受决定，再返回查人结果。
	if msg := send(bob, "missing@home", "lookup"); msg.ErrorCode != "world_peer_not_found" {
		t.Fatal(msg)
	}
	state(home, worldprotocol.DomainMutual)
	for _, path := range []string{"/api/v1/openvaala", "/world/v1/connect", "/world/v1/admin/nodes"} {
		federationHTTP(t, http.MethodGet, relayURL+path, nil, nil, http.StatusNotFound)
	}

	for _, tc := range []struct{ name, to, code, text string }{
		{"explicit private", "bob@bob.org/assistant", "world_target_not_public", `target "assistant" does not accept messages from other domains`},
		{"unknown destination", "missing@bob.org/public", "world_peer_not_found", `world peer "missing@bob.org" is not in directory`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			msg := send(cold, tc.to, tc.name)
			if msg.Status != world.WorldMessageStatusFailed || msg.ErrorCode != tc.code || msg.ErrorText != tc.text {
				t.Fatal(msg)
			}
		})
	}
	for _, tc := range []struct {
		name string
		id   *worldpeer.NodeIdentity
	}{
		{"member domain query", &aliceID}, {"anonymous domain query", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.id == nil {
				// 直接向域控制面发送 v3 匿名 domain hello，等对端关闭连接。
				ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
				defer cancel()
				endpoint := bobDomain.base + "/world/v1/direct?purpose=domain&target=" + base64.RawURLEncoding.EncodeToString(bobCard.PublicKey)
				socket, _, err := websocket.Dial(ctx, endpoint, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer socket.CloseNow()
				ephemeral, err := ecdh.X25519().GenerateKey(rand.Reader)
				if err != nil {
					t.Fatal(err)
				}
				channelID := make([]byte, 16)
				rand.Read(channelID)
				hello := slices.Concat([]byte{3, 3, 0}, channelID, bobCard.PublicKey, ephemeral.PublicKey().Bytes())
				if err = socket.Write(ctx, websocket.MessageBinary, hello); err != nil {
					t.Fatal(err)
				}
				if _, data, err := socket.Read(ctx); err == nil || ctx.Err() != nil {
					t.Fatalf("anonymous domain hello: response %x, error %v", data, err)
				}
				return
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			channel, _, err := new(worldpeer.PeerDialer).DialPeer(ctx, worldpeer.RemoteAccessTarget{Name: "bob.org", PublicKey: bobCard.PublicKey, Entries: entries}, tc.id, worldpeer.ChannelPurposeDomain)
			if err != nil {
				t.Fatal(err)
			}
			defer channel.Close()
			if err = channel.WriteMessage(ctx, []byte(`{"op":"lookup","node":"bob"}`)); err != nil {
				t.Fatal(err)
			}
			if data, err := channel.ReadMessage(ctx); err == nil || ctx.Err() != nil {
				t.Fatalf("unexpected domain response %s, %v", data, err)
			}
		})
	}
	sibling := (&federationServer{url: bobDomain.base}).register(t, filepath.Join(t.TempDir(), "identity"), "sibling", "outsider")
	federationHTTP(t, "PUT", bobDomain.base+"/world/v1/admin/acl", nil, []worldprotocol.ACLRule{{From: []string{"node:sibling"}, To: []string{"node:bob"}, Action: "deny"}}, 204)
	for _, tc := range []struct {
		from       world.Address
		id         worldpeer.NodeIdentity
		code, text string
	}{
		{world.Address{Node: "alice", Domain: "third.test"}, aliceID, "world_domain_not_trusted", `domain "third.test" is not trusted`},
		{world.Address{Node: "sibling", Domain: "bob.org"}, sibling, "world_sender_not_allowed", `sender "sibling@bob.org" is not allowed to message this node`},
		{world.Address{Node: "alice", Domain: "home"}, sibling, "world_identity_unverified", `cannot verify "alice@home": its domain control plane is unreachable`},
	} {
		t.Run(tc.code, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			ch, _, err := new(worldpeer.PeerDialer).DialPeer(ctx, worldpeer.RemoteAccessTarget{Name: "bob@bob.org", PublicKey: bobID.SignPublic, Entries: entries}, &tc.id, worldpeer.ChannelPurposeWorld)
			if err != nil {
				t.Fatal(err)
			}
			defer ch.Close()
			data, _ := json.Marshal(map[string]any{"kind": "message", "message_id": "denied", "thread_id": "denied", "from": tc.from, "to": world.Address{Node: "bob", Domain: "bob.org", Target: "public"}, "hop_limit": 1, "body": "blocked"})
			if err = ch.WriteMessage(ctx, data); err != nil {
				t.Fatal(err)
			}
			data, err = ch.ReadMessage(ctx)
			var ack map[string]any
			if err != nil || json.Unmarshal(data, &ack) != nil || ack["error_code"] != tc.code || ack["body"] != tc.text {
				t.Fatalf("ack %s, %v", data, err)
			}
		})
	}
	// 重启收件节点清空它的缓存，两个发件节点继续保留自己的进程。
	bob.stopServe(t)
	bob.startServe(t)
	waitNode(bob, true)
	if msg := send(alice, "bob@bob.org/public", "warm"); msg.Status != world.WorldMessageStatusReplied || msg.ReplyBody != "received" {
		t.Fatal(msg)
	}
	home.process.stop(t)
	waitNode(alice, false)
	waitNode(cold, false)
	pending := send(cold, "bob@bob.org/public", "after recovery")
	if pending.Status != world.WorldMessageStatusPendingOffline || pending.ErrorCode != "world_identity_unverified" || pending.ErrorText != `cannot verify "cold@home": its domain control plane is unreachable` {
		t.Fatal(pending)
	}
	if msg := send(alice, "bob@bob.org/public", "both cached"); msg.Status != world.WorldMessageStatusReplied || msg.ReplyBody != "received" {
		t.Fatal(msg)
	}
	if turns.Load() != 2 {
		t.Fatalf("model turns before recovery: %d", turns.Load())
	}
	startDomain(home)
	waitNode(cold, true)
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	for {
		page, err := cold.control.ListWorldMessages(ctx, world.ListMessagesParams{Direction: "outbound"})
		if err != nil {
			t.Fatal(err)
		}
		if slices.ContainsFunc(page.Items, func(m world.WorldMessage) bool {
			return m.MessageID == pending.MessageID && m.Status == world.WorldMessageStatusReplied && m.ReplyBody == "received" && m.ErrorCode == ""
		}) {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("recovery: %+v", page)
		case <-time.After(100 * time.Millisecond):
		}
	}
	if turns.Load() != 3 {
		t.Fatalf("model turns after recovery: %d", turns.Load())
	}

	t.Run("manual return in the original thread", func(t *testing.T) {
		initial := send(alice, "bob@bob.org", "question for Bob")
		if initial.Status != world.WorldMessageStatusReplied || initial.ReplyBody != "received" {
			t.Fatal(initial)
		}
		manual, err := bob.control.SendWorldMessage(t.Context(), world.SendMessageRequest{
			To: "alice@home", ThreadID: initial.ThreadID, Message: "manual return from Bob", Wait: true,
		})
		if err != nil || manual.Status != world.WorldMessageStatusReplied {
			t.Fatalf("manual return: %+v, %v", manual, err)
		}
		page, err := alice.control.ListWorldMessages(t.Context(), world.ListMessagesParams{ThreadID: initial.ThreadID, Direction: "inbound", Kind: "message"})
		if err != nil || len(page.Items) != 1 || page.Items[0].MessageID != manual.MessageID || page.Items[0].Body != manual.Body {
			t.Fatalf("Alice's inbox: %+v, %v", page, err)
		}
		if msg := send(bob, "alice@home", "new topic"); msg.Status != world.WorldMessageStatusFailed || msg.ErrorCode != "world_target_not_public" || msg.ErrorText != `target "assistant" does not accept messages from other domains` {
			t.Fatal(msg)
		}
	})
	send(alice, "cold@home", "local contact")
	peers, err := alice.control.ListWorldPeers(t.Context())
	if err != nil || len(peers.Recent) != 1 || !strings.HasPrefix(peers.Recent[0].Address, "bob@bob.org") {
		t.Fatal(peers, err)
	}
	clear()
	importCard(home, bobDomain.card)
	federationHTTP(t, "POST", bobDomain.base+domainsPath, nil, worldprotocol.AddDomainRequest{Card: home.card}, 200)
	state(home, worldprotocol.DomainMutual)
	state(bobDomain, worldprotocol.DomainMutual)
	carol, id := node(home, "carol", "home", "assistant")
	waitNode(carol, true)
	federationHTTP(t, "POST", home.base+"/world/v1/admin/nodes/"+id.NodeID+"/revoke", nil, nil, 204)
	revoked := func() {
		federationEventually(t, "revoked node", func() bool {
			status, err := carol.control.GetWorldStatus(t.Context())
			return err == nil && status.Revoked
		})
	}
	revoked()
	carol.stopServe(t)
	carol.startServe(t)
	revoked()

}

// remoteRuntimeFixture 在独立进程运行节点和公共 relay，观察配对 WebSocket 的二进制帧。
type remoteRuntimeFixture struct {
	node                    *conversationManagementFixture
	link, directLink, token string
	captureMu               sync.Mutex
	sent, received          bytes.Buffer
	cutNext                 atomic.Bool
	cutNextReply            atomic.Bool
}

func startRemoteRuntime(t *testing.T) *remoteRuntimeFixture {
	t.Setenv("SHELL", "/bin/sh")
	t.Helper()
	f := &remoteRuntimeFixture{}
	binary := buildOpenVaala(t)
	home := newFederationServer(t, "domain")
	cfg := writeE2EConfigWithoutModels(t)
	appendE2EConfig(t, cfg, "\nworld: {relay_mode: public, server: {domain: relay.test}}\n")
	// 1. 由 World 子进程绑定临时端口，读取实际监听地址。
	var stdout e2eOutput
	command := exec.Command(binary, "--config-file", cfg, "world", "--json", "serve", "--listen", "127.0.0.1:0")
	command.Dir = filepath.Dir(cfg)
	command.Env = getE2EEnvironment(command.Dir)
	command.Stdout = &stdout
	relay := &e2eProcess{command: command, stderr: &e2eOutput{}}
	relay.start(t, nil)
	t.Cleanup(func() { relay.stop(t) })
	var listening struct {
		Listen string `json:"listen"`
	}
	require.Eventually(t, func() bool {
		return json.Unmarshal([]byte(stdout.String()), &listening) == nil && listening.Listen != ""
	}, e2eTimeout, 20*time.Millisecond, "World did not publish its listen address")
	addr := listening.Listen
	upstream, _ := url.Parse("http://" + addr)
	proxy := httputil.NewSingleHostReverseProxy(upstream)
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/world/v1/relay/dial" {
			proxy.ServeHTTP(w, r)
			return
		}
		to, _, err := websocket.Dial(r.Context(), "ws://"+addr+r.URL.RequestURI(), nil)
		if err != nil {
			http.Error(w, "unavailable", 503)
			return
		}
		defer to.CloseNow()
		from, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer from.CloseNow()
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		var tasks sync.WaitGroup
		for _, direction := range []struct {
			src, dst *websocket.Conn
			data     *bytes.Buffer
		}{{from, to, &f.sent}, {to, from, &f.received}} {
			direction.src.SetReadLimit(worldprotocol.ChannelFrameLimit)
			tasks.Go(func() {
				defer cancel()
				for {
					kind, data, err := direction.src.Read(ctx)
					if err != nil {
						return
					}
					if kind != websocket.MessageBinary {
						t.Error("non-binary relay payload")
						return
					}
					f.captureMu.Lock()
					direction.data.Write(data)
					f.captureMu.Unlock()
					if direction.src == from && f.cutNext.Swap(false) || direction.src == to && f.cutNextReply.Swap(false) {
						return
					}
					if direction.dst.Write(ctx, kind, data) != nil {
						return
					}
				}
			})
		}
		tasks.Wait()
	}))
	t.Cleanup(endpoint.Close)
	model := newE2EModel(t)
	b := &conversationManagementFixture{binary: binary, config: writeE2EConfig(t, model.server.URL), model: model}
	settings, _, err := config.LoadConfigSettings(&config.LoadConfigOpt{Home: filepath.Dir(b.config), Path: b.config})
	if err != nil {
		t.Fatal(err)
	}
	home.register(t, filepath.Join(settings.GetDataDirectory(), "world"), "bob", "team")
	page := httptest.NewServer(http.RedirectHandler(upstream.String()+"/web/v1/", http.StatusFound))
	t.Cleanup(page.Close)
	appendE2EConfig(t, b.config, fmt.Sprintf("\nworld:\n  remote_access: {enabled: true}\n  web_url: %q\n  relays: [%q]\n  node: {enabled: true, name: bob, domain: %s, server_url: %q}\n", page.URL, endpoint.URL, federationDomain, home.url))
	b.startServe(t)
	t.Cleanup(b.stopControl)
	federationEventually(t, "public attachment", func() bool {
		status, err := b.control.GetWorldStatus(t.Context())
		f.link = status.RemoteAccessURL
		return err == nil && f.link != "" && len(status.RelayAttachments) == 2 && status.RelayAttachments[1].Connected
	})
	home.stop()
	page.Close()
	if response, err := http.Get(f.link); err == nil {
		response.Body.Close()
		t.Fatal("Web page still reachable after its listener stopped")
	}
	conn, err := getE2EServerConnection(getE2EServerConnectionPath(b.config))
	if err != nil {
		t.Fatal(err)
	}
	target, err := worldpeer.ParseRemoteAccessURL(f.link)
	if err != nil {
		t.Fatal(err)
	}
	target.Entries = worldprotocol.PeerEntries{DirectURLs: []string{strings.TrimSuffix(conn.URL, "/api/v1/openvaala")}}
	f.directLink, err = worldpeer.FormatRemoteAccessURL(page.URL, target)
	if err != nil {
		t.Fatal(err)
	}
	f.node, f.token = b, conn.Token
	return f
}

func (f *remoteRuntimeFixture) connect(t *testing.T, link, token string) (runtimeclient.Client, worldpeer.PeerRoute) {
	t.Helper()
	client, err := runtimeclient.NewClient(runtimeclient.NewClientOpt(link, token))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- client.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	return client, waitWorldConnection(t, client)
}

func waitWorldConnection(t *testing.T, client runtimeclient.Client) worldpeer.PeerRoute {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), e2eTimeout)
	defer cancel()
	for {
		select {
		case event, ok := <-client.Events():
			if !ok {
				t.Fatal("client stopped")
			}
			if e, ok := event.(*runtimeclient.ConnectionChanged); ok {
				if e.State == runtimeclient.ConnectionConnected {
					return e.WorldRoute
				}
				if e.WorldRoute != (worldpeer.PeerRoute{}) {
					t.Fatalf("route shown while %s: %+v", e.State, e.WorldRoute)
				}
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func remoteTerminalOutput(t *testing.T, client runtimeclient.Client, id, marker string) (string, uint64) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), e2eTimeout)
	defer cancel()
	var text strings.Builder
	for {
		select {
		case event := <-client.Events():
			if out, ok := event.(*runtimeclient.TerminalOutput); ok && out.TerminalID == id {
				text.Write(out.Data)
				if strings.Contains(text.String(), marker) {
					return text.String(), out.NextCursor
				}
			}
		case <-ctx.Done():
			t.Fatalf("missing %q in %q", marker, text.String())
		}
	}
}

func TestWorldRemoteRuntimeAccess(t *testing.T) {
	f := startRemoteRuntime(t)
	ctx, cancel := context.WithTimeout(t.Context(), e2eTimeout)
	defer cancel()
	_, direct := f.connect(t, f.directLink, f.token)
	target, err := worldpeer.ParseRemoteAccessURL(f.directLink)
	if err != nil {
		t.Fatal(err)
	}
	if direct != (worldpeer.PeerRoute{URL: target.Entries.DirectURLs[0]}) {
		t.Fatalf("direct route: %+v", direct)
	}
	operator, relay := f.connect(t, f.link, f.token)
	if relay.URL == "" || relay.RelayEntry == "" {
		t.Fatalf("relay route: %+v", relay)
	}
	record, err := operator.CreateConversation(ctx, &runtimeclient.CreateConversationRequest{AgentName: "assistant"})
	if err != nil {
		t.Fatal(err)
	}
	observer := runtimeObserver{client: operator, conversation: record}
	observer.startTurn(t, "hello from World")
	f.node.model.next(t).reply <- e2eModelReply{text: "world reply"}
	federationEventually(t, "remote model reply", func() bool {
		items, _ := json.Marshal(listRestartItems(t, operator, record))
		return bytes.Contains(items, []byte("world reply"))
	})
	opened, err := operator.OpenTerminal(ctx, &runtimeclient.TerminalOpenRequest{ConversationID: record.ID})
	if err != nil {
		t.Fatal(err)
	}
	marker := fmt.Sprintf("marker-%x", time.Now().UnixNano())
	if err = operator.WriteTerminal(opened.TerminalID, []byte("echo marker-'"+strings.TrimPrefix(marker, "marker-")+"'\n")); err != nil {
		t.Fatal(err)
	}
	remoteTerminalOutput(t, operator, opened.TerminalID, marker+"\r\n")
	legacyLink, _, _ := strings.Cut(f.link, "&token=")
	bad, err := runtimeclient.NewClient(runtimeclient.NewClientOpt(legacyLink, "invalid"))
	if err != nil {
		t.Fatal(err)
	}
	if err = bad.Run(ctx); !errors.Is(err, worldpeer.ErrUnauthorized) || err.Error() != "unauthorized" {
		t.Fatalf("bad token: %v", err)
	}
	cmd := exec.CommandContext(ctx, f.node.binary, "--config-file", f.node.config, "world", "status", "--url", legacyLink)
	cmd.Env = append(getE2EEnvironment(filepath.Dir(f.node.config)), "OPENVAALA_TOKEN=invalid")
	if output, err := cmd.CombinedOutput(); err == nil || !bytes.Contains(output, []byte("unauthorized")) {
		t.Fatalf("CLI token rejection: %s (%v)", output, err)
	}
	scoped, _ := f.connect(t, legacyLink, sessiontoken.Issue(f.token, record.ID, record.RootSessionID))
	result, err := scoped.ListSessions(ctx, &runtimeclient.ListSessionsRequest{ConversationID: record.ID})
	if err != nil {
		t.Fatalf("session/list: %+v %v", result, err)
	}
	other, err := operator.CreateConversation(ctx, &runtimeclient.CreateConversationRequest{AgentName: "assistant"})
	if err != nil {
		t.Fatal(err)
	}
	for _, call := range []func() error{func() error { _, err := scoped.GetWorldSettings(ctx); return err }, func() error {
		_, err := scoped.ListSessions(ctx, &runtimeclient.ListSessionsRequest{ConversationID: other.ID})
		return err
	}} {
		if err := call(); err == nil || !(strings.Contains(err.Error(), "permission denied") || strings.Contains(err.Error(), "require operator token")) {
			t.Fatalf("scope error: %v", err)
		}
	}
	f.captureMu.Lock()
	defer f.captureMu.Unlock()
	for _, captured := range []*bytes.Buffer{&f.sent, &f.received} {
		if captured.Len() == 0 || bytes.Contains(captured.Bytes(), []byte(marker)) || bytes.Contains(captured.Bytes(), []byte(f.token)) {
			t.Fatal("unexpected relay traffic")
		}
	}
}

// TestWorldRemoteAccessLargeTransfers 验证 relay 断线续传和大历史页的压缩往返。
func TestWorldRemoteAccessLargeTransfers(t *testing.T) {
	for _, tc := range []struct {
		name   string
		upload bool
	}{
		{"attachment resumes after losing a chunk reply", true},
		{"large history page is compressed", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := startRemoteRuntime(t)
			client, route := f.connect(t, f.link, "")
			if route.RelayEntry == "" {
				t.Fatalf("expected a relay route: %+v", route)
			}
			ctx, cancel := context.WithTimeout(t.Context(), e2eTimeout)
			defer cancel()
			record, err := client.CreateConversation(ctx, &runtimeclient.CreateConversationRequest{AgentName: "assistant"})
			if err != nil {
				t.Fatal(err)
			}
			if tc.upload {
				// 1. 服务端成功落盘第二片后，代理在返回回执时切断。
				data := bytes.Repeat([]byte("relay attachment\n"), 70000)
				const chunkSize = 512 << 10
				params := runtimeprotocol.UploadAttachmentChunkParams{
					ConversationID: record.ID,
					ExecutorID:     defs.LocalExecutorID,
					UploadID:       uuid.NewString(),
					FileName:       "relay.txt",
					MimeType:       "text/plain",
				}
				for offset := int64(0); offset < int64(len(data)); {
					end := min(offset+chunkSize, int64(len(data)))
					params.Offset, params.Data, params.Final = offset, data[offset:end], end == int64(len(data))
					if offset == chunkSize {
						f.cutNextReply.Store(true)
					}
					result, err := client.UploadAttachmentChunk(ctx, &params)
					if err != nil || result.ReceivedSize != end {
						t.Fatalf("upload at %d: %+v, %v", offset, result, err)
					}
					if params.Final {
						if result.Attachment == nil {
							t.Fatal("missing final attachment")
						}
						got, err := os.ReadFile(result.Attachment.Path)
						if err != nil || !bytes.Equal(got, data) {
							t.Fatalf("attachment data after resume: size=%d, err=%v", len(got), err)
						}
					}
					offset = result.ReceivedSize
				}
				if f.cutNextReply.Load() {
					t.Fatal("proxy did not drop a reply")
				}
				return
			}
			// 2. 将一条大回复存入历史，并对比下一页的线上密文体积。
			observer := runtimeObserver{client: client, conversation: record}
			observer.startTurn(t, "request large history")
			answer := strings.Repeat("World transport compresses this history. ", 1024)
			f.node.model.next(t).reply <- e2eModelReply{text: answer}
			f.node.waitTurnsCompleted(t, record.ID, record.RootSessionID, 1)
			f.captureMu.Lock()
			before := f.received.Len()
			f.captureMu.Unlock()
			items, err := json.Marshal(listRestartItems(t, client, record))
			if err != nil || !bytes.Contains(items, []byte(answer)) {
				t.Fatalf("large history is incomplete: bytes=%d, %v", len(items), err)
			}
			f.captureMu.Lock()
			wireBytes := f.received.Len() - before
			f.captureMu.Unlock()
			if wireBytes < 1 || wireBytes >= 16<<10 {
				t.Fatalf("compressed history wire size = %d", wireBytes)
			}
		})
	}
}

func TestWorldRemoteTerminalReconnect(t *testing.T) {
	f := startRemoteRuntime(t)
	client, relay := f.connect(t, f.link, f.token)
	ctx, cancel := context.WithTimeout(t.Context(), e2eTimeout)
	defer cancel()
	directory := t.TempDir()
	opened, err := client.OpenTerminal(ctx, &runtimeclient.TerminalOpenRequest{Directory: directory})
	if err != nil {
		t.Fatal(err)
	}
	id := opened.TerminalID
	if err = client.WriteTerminal(id, []byte("printf 'entry-%d\\n' 1; while [ ! -f resume ]; do sleep 0.05; done; printf 'entry-%d\\n' 2 3\n")); err != nil {
		t.Fatal(err)
	}
	before, cursor := remoteTerminalOutput(t, client, id, "entry-1\r\n")
	f.cutNext.Store(true)
	if _, err = client.GetWorldSettings(ctx); !errors.Is(err, runtimeclient.ErrConnectionLost) {
		t.Fatalf("in-flight request: %v", err)
	}
	if err = os.WriteFile(filepath.Join(directory, "resume"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if reconnected := waitWorldConnection(t, client); reconnected != relay || reconnected.RelayEntry == "" {
		t.Fatalf("reconnected route = %+v, want %+v", reconnected, relay)
	}
	if _, err = client.AttachTerminal(ctx, id, cursor); err != nil {
		t.Fatal(err)
	}
	after, _ := remoteTerminalOutput(t, client, id, "entry-3\r\n")
	for _, line := range []string{"entry-1\r\n", "entry-2\r\n", "entry-3\r\n"} {
		if strings.Count(before+after, line) != 1 {
			t.Fatalf("terminal output: %q", before+after)
		}
	}
}

// federationBinarySocket 让测试直接与指定实例上的目标完成真实握手。
type federationBinarySocket struct{ *websocket.Conn }

func (s federationBinarySocket) ReadFrame(ctx context.Context) ([]byte, error) {
	_, data, err := s.Read(ctx)
	return data, err
}
func (s federationBinarySocket) WriteFrame(ctx context.Context, data []byte) error {
	return s.Write(ctx, websocket.MessageBinary, data)
}
func (s federationBinarySocket) Close() error { return s.CloseNow() }

func TestWorldRelayInstances(t *testing.T) {
	t.Parallel()
	home := newFederationServer(t, "off")
	const count = 3
	servers := make([]*httptest.Server, count)
	instances := make([]string, count)
	stops := make([]func(), count)
	var dials [count]atomic.Int32
	for i := range servers {
		servers[i] = httptest.NewUnstartedServer(nil)
		instances[i] = "ws://" + servers[i].Listener.Addr().String()
	}
	for i, server := range servers {
		router := gin.New()
		relay := worldserver.NewRelay(instances)
		relay.RegisterRoutes(router)
		server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/world/v1/relay/dial" {
				dials[i].Add(1)
			}
			router.ServeHTTP(w, r)
		})
		server.Start()
		t.Cleanup(server.Close)
		stops[i] = runFederationService(t, instances[i], relay.Run)
	}
	// 一个独立入口轮询发现请求，配对必须直达选中的实例。
	var queries atomic.Uint32
	entry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/world/v1/relay/instances" {
			http.NotFound(w, r)
			return
		}
		i := (queries.Add(1) - 1) % count
		upstream, _ := url.Parse(servers[i].URL)
		httputil.NewSingleHostReverseProxy(upstream).ServeHTTP(w, r)
	}))
	t.Cleanup(entry.Close)
	a := home.node(t, "alice", "team", home.url, false, entry.URL)
	b := home.node(t, "bob", "team", home.url, false, entry.URL)
	a.start(t)
	b.start(t)
	a.waitPeer(t, "bob", true)

	order := []int{0, 1, 2}
	score := func(i int) []byte {
		sum := sha256.Sum256(append([]byte("openvaala-relay-hrw/v1\x00"+instances[i]+"\x00"), b.identity.SignPublic...))
		return sum[:]
	}
	slices.SortFunc(order, func(i, j int) int { return bytes.Compare(score(j), score(i)) })
	target := base64.RawURLEncoding.EncodeToString(b.identity.SignPublic)
	for rank, i := range order {
		federationEventually(t, fmt.Sprintf("B attachment at rank %d", rank), func() bool {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			socket, _, err := websocket.Dial(ctx, instances[i]+"/world/v1/relay/dial?target="+target, nil)
			if err != nil {
				return false
			}
			ch, err := worldpeer.DialSecureChannel(ctx, federationBinarySocket{socket}, nil, b.identity.SignPublic, worldpeer.ChannelPurposeRPC)
			if err != nil {
				return rank == 2 && websocket.CloseStatus(err) == 4004
			}
			ch.Close()
			return rank < 2
		})
	}
	for rank, text := range []string{"before outage", "after outage"} {
		if rank == 1 {
			servers[order[0]].Close()
			stops[order[0]]()
		}
		i := order[rank]
		before := dials[i].Load()
		msg := a.send(t, "bob", text, "")
		// 下线与发信可以同时发生，已交给旧通道的信按节点原有的 15 秒周期核对并补投。
		select {
		case call := <-b.model.requests:
			call.answer(text)
		case <-time.After(2*15*time.Second + federationWait):
			t.Fatalf("rank %d: no delivery, outbox=%+v, instance dials=%d", rank, a.outbox(t), dials[i].Load())
		}
		got := a.waitOutbox(t, msg.MessageID, world.WorldMessageStatusReplied)
		if got.ReplyBody != text || dials[i].Load() <= before {
			t.Fatalf("rank %d: reply=%q, dials %d -> %d", rank, got.ReplyBody, before, dials[i].Load())
		}
	}
}

// TestRemoteAccessOnboarding 验证同一身份先独立挂靠，再入域，关闭开关后仍保留节点挂靠。
func TestRemoteAccessOnboarding(t *testing.T) {
	router := gin.New()
	relay := worldserver.NewRelay(nil)
	relay.RegisterRoutes(router)
	var attachments atomic.Int32
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/world/v1/relay/attach" {
			attachments.Add(1)
		}
		router.ServeHTTP(w, r)
	}))
	defer endpoint.Close()
	stop := runFederationService(t, "public", relay.Run)
	defer stop()
	model := newE2EModel(t)
	b := &conversationManagementFixture{binary: buildOpenVaala(t), config: writeE2EConfig(t, model.server.URL), model: model}
	appendE2EConfig(t, b.config, fmt.Sprintf("\nworld:\n  remote_access: {enabled: true, name: studio}\n  relays: [%q]\n", endpoint.URL))
	b.startServe(t)
	defer func() { b.stopServe(t) }()
	var original string
	waitStatus := func(joined bool, expectedAttempts int32) {
		federationEventually(t, "remote access attachment", func() bool {
			status, err := b.control.GetWorldStatus(t.Context())
			if err != nil || status.Enabled != joined || (joined && !status.Connected) || status.RemoteAccessURL == "" || attachments.Load() != expectedAttempts {
				return false
			}
			if !strings.HasPrefix(status.RemoteAccessURL, endpoint.URL+"/web/v1/") {
				return false
			}
			for _, r := range status.RemoteAccessRelays {
				if r.Connected && !r.Implicit {
					if original == "" {
						original = status.RemoteAccessURL
					}
					return true
				}
			}
			return false
		})
	}
	waitStatus(false, 1)
	target, err := worldpeer.ParseRemoteAccessURL(original)
	if err != nil || target.Name != "studio" || target.Domain != "" || target.Token == "" {
		t.Fatal("standalone target", err)
	}
	verifyList := func() {
		c, _ := (&remoteRuntimeFixture{}).connect(t, original, "")
		if _, err := c.ListConversations(t.Context(), &runtimeclient.ListConversationsRequest{}); err != nil {
			t.Fatal(err)
		}
	}
	verifyList()
	home := newFederationServer(t, "domain")
	opt := config.LoadConfigOpt{Home: filepath.Dir(b.config), Path: b.config}
	cfg, _, err := config.LoadConfigSettings(&opt)
	if err != nil {
		t.Fatal(err)
	}
	id := home.register(t, filepath.Join(cfg.GetDataDirectory(), "world"), "studio", "team")
	if !bytes.Equal(id.SignPublic, target.PublicKey) {
		t.Fatal("joining changed the local key")
	}
	files := config.NewConfigFiles(&opt)
	if err := files.SetWorldNodeRegistration("studio", federationDomain, home.url); err != nil {
		t.Fatal(err)
	}
	b.stopServe(t)
	b.startServe(t)
	waitStatus(true, 2)
	verifyList()
	wire := openExternalWire(t, b.config)
	var reset runtimeprotocol.ResetTokenResult
	wire.call(t, "server/resetToken", nil, &reset)
	old, err := runtimeclient.NewClient(runtimeclient.NewClientOpt(original, ""))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := old.Run(ctx); !errors.Is(err, worldpeer.ErrUnauthorized) {
		t.Fatalf("old link: %v", err)
	}
	settings, err := files.GetWorldSettings()
	if err != nil {
		t.Fatal(err)
	}
	settings.RemoteAccess.Enabled = false
	update, err := files.PrepareWorldSettings(settings, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := files.SaveWorldSettings(update, nil, ""); err != nil {
		t.Fatal(err)
	}
	b.stopServe(t)
	b.startServe(t)
	federationEventually(t, "node-only attachment", func() bool {
		s, err := b.control.GetWorldStatus(t.Context())
		return err == nil && s.Enabled && s.RemoteAccessURL == "" && len(s.RelayAttachments) == 2 && s.RelayAttachments[1].Connected && attachments.Load() == 3
	})
	var dialer worldpeer.PeerDialer
	channel, _, err := dialer.DialPeer(t.Context(), target, nil, worldpeer.ChannelPurposeRPC)
	if err == nil {
		defer channel.Close()
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if err := channel.WriteMessage(ctx, []byte(fmt.Sprintf(`{"token":%q}`, reset.Token))); err == nil {
			if _, err := channel.ReadMessage(ctx); err == nil {
				t.Fatal("disabled RPC accepted token")
			}
		}
	}
}

// TestWorldRemoteAccessRelayReplacement 验证经旧 relay 保存新入口后，回传的链接可以在重启后连接。
func TestWorldRemoteAccessRelayReplacement(t *testing.T) {
	// 1. 启动两个公开 relay，Runtime 最初只挂靠旧 relay。
	startRelay := func(name string) (*httptest.Server, func()) {
		router := gin.New()
		relay := worldserver.NewRelay(nil)
		relay.RegisterRoutes(router)
		stop := runFederationService(t, name, relay.Run)
		server := httptest.NewServer(router)
		t.Cleanup(server.Close)
		return server, stop
	}
	oldRelay, stopOld := startRelay("old relay")
	newRelay, _ := startRelay("new relay")
	model := newE2EModel(t)
	f := &conversationManagementFixture{binary: buildOpenVaala(t), config: writeE2EConfig(t, model.server.URL), model: model}
	appendE2EConfig(t, f.config, fmt.Sprintf("\nworld:\n  remote_access: {enabled: true}\n  relays: [%q]\n", oldRelay.URL))
	f.startServe(t)
	t.Cleanup(f.stopControl)
	ctx, cancel := context.WithTimeout(t.Context(), e2eTimeout)
	defer cancel()
	var oldLink string
	federationEventually(t, "old relay attachment", func() bool {
		status, err := f.control.GetWorldStatus(ctx)
		oldLink = status.RemoteAccessURL
		return err == nil && oldLink != "" && len(status.RemoteAccessRelays) == 1 && status.RemoteAccessRelays[0].Connected
	})
	oldTarget, err := worldpeer.ParseRemoteAccessURL(oldLink)
	if err != nil {
		t.Fatal(err)
	}

	// 2. 用旧链接连接并提交替换，检查回包可直接用于新入口。
	remote := &remoteRuntimeFixture{}
	client, _ := remote.connect(t, oldLink, "")
	settings, err := client.GetWorldSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	settings.Settings.Relays = []string{newRelay.URL}
	path := getE2EServerConnectionPath(f.config)
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	result, err := client.SetWorldSettings(ctx, runtimeprotocol.SetWorldParams{Settings: settings.Settings})
	if err != nil || !result.Restarting {
		t.Fatalf("set World settings: %v, restarting = %t", err, result.Restarting)
	}
	next, err := worldpeer.ParseRemoteAccessURL(result.RemoteAccessURL)
	newBase, _ := worldpeer.GetWorldSocketURL(newRelay.URL, "")
	if err != nil || !slices.Equal(next.Entries.Relays, []string{newBase}) ||
		!bytes.Equal(next.PublicKey, oldTarget.PublicKey) || next.Token != oldTarget.Token {
		t.Fatalf("returned remote access link has unexpected identity or relay: %v", err)
	}

	// 3. 停旧 relay，等待同一进程重启及新挂靠，然后用回传链接读取 Runtime。
	stopOld()
	oldRelay.Close()
	f.serve.waitServeHealthy(t, path, before, http.DefaultClient, 25*time.Millisecond)
	federationEventually(t, "new relay attachment", func() bool {
		status, err := f.control.GetWorldStatus(ctx)
		return err == nil && status.RemoteAccessURL == result.RemoteAccessURL &&
			len(status.RemoteAccessRelays) == 1 && status.RemoteAccessRelays[0].Connected
	})
	nextClient, _ := remote.connect(t, result.RemoteAccessURL, "")
	if _, err := nextClient.ListConversations(ctx, &runtimeclient.ListConversationsRequest{}); err != nil {
		t.Fatal(err)
	}
}

// TestWorldRemoteAccessNetworkRecovery 验证 relay 重启和半开连接后，同一客户端能继续对话。
func TestWorldRemoteAccessNetworkRecovery(t *testing.T) {
	for _, scenario := range []struct {
		name     string
		halfOpen bool
	}{
		{"relay_restart", false},
		{"half_open", true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			// 1. 启动公开 relay 和只经 relay 暴露的 Runtime。
			binary := buildOpenVaala(t)
			address, relayConfig := getFreeAddress(t), writeE2EConfigWithoutModels(t)
			appendE2EConfig(t, relayConfig, "\nworld: {relay_mode: public, server: {domain: relay.test}}\n")
			relay, _ := startE2EProcess(t, binary, relayConfig, []string{"world", "serve", "--listen", address}, false)
			relayBase := "http://" + address
			var dropReplies atomic.Bool
			if scenario.halfOpen {
				interval, timeout := runtimeclient.ConnectionPingInterval, runtimeclient.ConnectionPingTimeout
				runtimeclient.ConnectionPingInterval, runtimeclient.ConnectionPingTimeout = 300*time.Millisecond, 300*time.Millisecond
				t.Cleanup(func() { runtimeclient.ConnectionPingInterval, runtimeclient.ConnectionPingTimeout = interval, timeout })
				relayBase = startRelayReplyProxy(t, relayBase, &dropReplies)
			}
			model := newE2EModel(t)
			f := &conversationManagementFixture{binary: binary, config: writeE2EConfig(t, model.server.URL), model: model}
			appendE2EConfig(t, f.config, fmt.Sprintf("\nworld:\n  remote_access: {enabled: true}\n  relays: [%q]\n", relayBase))
			f.startServe(t)
			t.Cleanup(f.stopControl)
			ctx, cancel := context.WithTimeout(t.Context(), e2eTimeout)
			defer cancel()
			var link string
			isAttached := func() bool {
				status, err := f.control.GetWorldStatus(ctx)
				link = status.RemoteAccessURL
				return err == nil && link != "" && len(status.RemoteAccessRelays) == 1 && status.RemoteAccessRelays[0].Connected
			}
			federationEventually(t, "initial relay attachment", isAttached)
			client, route := (&remoteRuntimeFixture{}).connect(t, link, "")
			if route.RelayEntry == "" {
				t.Fatalf("not connected through relay: %+v", route)
			}
			conversation, err := client.CreateConversation(ctx, &runtimeclient.CreateConversationRequest{AgentName: "assistant"})
			if err != nil {
				t.Fatal(err)
			}
			observer := runtimeObserver{client: client, conversation: conversation}
			observer.startTurn(t, "before network loss")
			model.next(t).reply <- e2eModelReply{text: "before reply"}
			f.waitTurnsCompleted(t, conversation.ID, conversation.RootSessionID, 1)

			// 2. 断开客户端线路，等待原客户端自行发现，再恢复中继转发。
			if scenario.halfOpen {
				dropReplies.Store(true)
			} else {
				relay.stop(t)
				federationEventually(t, "lost relay attachment", func() bool { return !isAttached() })
			}
		waitReconnect:
			for {
				select {
				case event, ok := <-client.Events():
					if !ok {
						t.Fatal("client stopped instead of reconnecting")
					}
					if changed, ok := event.(*runtimeclient.ConnectionChanged); ok && changed.State == runtimeclient.ConnectionReconnecting {
						if scenario.halfOpen && !strings.Contains(fmt.Sprint(changed.Err), "heartbeat timed out") {
							t.Fatalf("half-open connection lost for another reason: %v", changed.Err)
						}
						break waitReconnect
					}
				case <-ctx.Done():
					t.Fatal("connection stayed open after network loss", ctx.Err())
				}
			}
			if scenario.halfOpen {
				dropReplies.Store(false)
			} else {
				startE2EProcess(t, binary, relayConfig, []string{"world", "serve", "--listen", address}, false)
				federationEventually(t, "renewed relay attachment", isAttached)
			}
			if restored := waitWorldConnection(t, client); restored != route {
				t.Fatalf("restored route = %+v, want %+v", restored, route)
			}

			// 3. 在原对话收发第二轮，并从恢复的连接读回两轮历史。
			observer.startTurn(t, "after network loss")
			model.next(t).reply <- e2eModelReply{text: "after reply"}
			f.waitTurnsCompleted(t, conversation.ID, conversation.RootSessionID, 2)
			items, _ := json.Marshal(listRestartItems(t, client, conversation))
			if !bytes.Contains(items, []byte("before reply")) || !bytes.Contains(items, []byte("after reply")) {
				t.Fatalf("recovered conversation does not contain both replies: %s", items)
			}
		})
	}
}

// startRelayReplyProxy 丢弃指定期间的 relay 回包，保持原 WebSocket 连接打开。
func startRelayReplyProxy(t *testing.T, base string, dropReplies *atomic.Bool) string {
	t.Helper()
	upstream, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(upstream)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 1. 只拦客户端拨号，Runtime 挂靠和 relay 实例发现照常通过。
		if r.URL.Path != "/world/v1/relay/dial" {
			proxy.ServeHTTP(w, r)
			return
		}
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		toRelay, _, err := websocket.Dial(ctx, "ws://"+upstream.Host+r.URL.RequestURI(), nil)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer toRelay.CloseNow()
		toClient, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer toClient.CloseNow()
		// 2. 双向转发，静默时仍读取 relay 但不写给客户端。
		var tasks sync.WaitGroup
		tasks.Go(func() {
			defer cancel()
			for {
				kind, data, err := toClient.Read(ctx)
				if err != nil || toRelay.Write(ctx, kind, data) != nil {
					return
				}
			}
		})
		for {
			kind, data, err := toRelay.Read(ctx)
			if err != nil || (!dropReplies.Load() && toClient.Write(ctx, kind, data) != nil) {
				break
			}
		}
		cancel()
		tasks.Wait()
	}))
	t.Cleanup(server.Close)
	return server.URL
}

// TestWorldBrowserPreview 在直连和真实 Relay 上验证浏览器接入、重连及断流后的对话。
func TestWorldBrowserPreview(t *testing.T) {
	// 1. 启动支持远程访问的 Runtime，两个入口使用同一套回环服务和 CLI。
	f := startRemoteRuntime(t)
	endpoint, err := getE2EServerConnection(getE2EServerConnectionPath(f.node.config))
	if err != nil {
		t.Fatal(err)
	}
	for _, route := range []string{"direct", "relay"} {
		t.Run(route, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), e2eTimeout)
			defer cancel()
			peers := make(chan *websocket.Conn, 2)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				peer, err := websocket.Accept(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				peers <- peer
			}))
			defer server.Close()
			root := t.TempDir()
			script := fmt.Sprintf(`#!/bin/bash
if [[ $1 == session ]]; then echo '{"data":{"sessions":["shared"]}}';
elif [[ $3 == open ]]; then echo "$4" >>"${0%%/*}/opened";
elif [[ $3 == eval ]]; then echo '{"data":{"result":{"url":"http://localhost:5173/","title":"Settings","selector":"button#save","component":"Settings > Button","text":"Save","rect":{"x":20.5,"y":32,"width":48,"height":24},"viewport_width":1280,"viewport_height":720}}}';
else echo '{"data":{"enabled":true,"port":%s}}'; fi`, strings.TrimPrefix(server.URL, "http://127.0.0.1:"))
			if err := os.WriteFile(filepath.Join(root, "agent-browser"), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			record, err := f.node.control.CreateConversation(ctx, &runtimeclient.CreateConversationRequest{AgentName: "assistant", Environment: []string{"PATH=" + root}})
			if err != nil {
				t.Fatal(err)
			}
			// 2. 首次接入打开页面，重新连接只附着已有会话。
			var previousID string
			for attempt := range 2 {
				var channel worldpeer.SecureChannel
				if route == "relay" {
					target, err := worldpeer.ParseRemoteAccessURL(f.link)
					if err != nil {
						t.Fatal(err)
					}
					conn, path, err := new(worldpeer.PeerDialer).DialPeer(ctx, target, nil, worldpeer.ChannelPurposeRPC)
					if err != nil || path.RelayEntry == "" {
						t.Fatalf("relay = %+v, %v", path, err)
					}
					channel = conn
					if err = channel.WriteMessage(ctx, []byte(fmt.Sprintf(`{"token":%q}`, f.token))); err != nil {
						t.Fatal(err)
					}
					auth, err := channel.ReadMessage(ctx)
					if err != nil || !bytes.Contains(auth, []byte(`"ok":true`)) {
						t.Fatalf("auth: %s, %v", auth, err)
					}
				} else {
					conn, _, err := websocket.Dial(ctx, endpoint.URL, &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + f.token}}})
					if err != nil {
						t.Fatal(err)
					}
					conn.SetReadLimit(32 << 20)
					channel = worldpeer.WebSocketMessages{Conn: conn}
				}
				defer channel.Close()
				send := func(id int, method string, params any) {
					t.Helper()
					request := map[string]any{"method": method, "params": params}
					if id != 0 {
						request["id"] = id
					}
					data, err := json.Marshal(request)
					if err != nil {
						t.Fatal(err)
					}
					if err := channel.WriteMessage(ctx, data); err != nil {
						t.Fatal(err)
					}
				}
				read := func(id int, method string, dst any) {
					t.Helper()
					data, err := channel.ReadMessage(ctx)
					if err != nil {
						t.Fatal(err)
					}
					var msg struct {
						// ID 是请求序号。
						ID int `json:"id"`
						// Method 是服务端通知名称。
						Method string `json:"method"`
						// Result 是响应内容。
						Result json.RawMessage `json:"result"`
						// Params 是通知参数。
						Params json.RawMessage `json:"params"`
						// Error 是协议错误。
						Error *runtimeprotocol.JSONRPCError `json:"error"`
					}
					if err := json.Unmarshal(data, &msg); err != nil || msg.Error != nil || msg.ID != id || msg.Method != method {
						t.Fatalf("id=%d method=%s error=%v decode=%v", msg.ID, msg.Method, msg.Error, err)
					}
					if id != 0 {
						msg.Params = msg.Result
					}
					if dst != nil {
						if err := json.Unmarshal(msg.Params, dst); err != nil {
							t.Fatal(err)
						}
					}
				}
				send(1, "initialize", runtimeprotocol.InitializeParams{ClientInfo: runtimeprotocol.ClientInfo{Name: "browser-e2e"}, ProtocolVersion: runtimeprotocol.ProtocolVersion})
				read(1, "", nil)
				params := runtime.AttachBrowserParams{ConversationID: record.ID, SessionName: "shared"}
				if attempt == 0 {
					params.OpenURL = "http://localhost:5173/"
				}
				send(2, "browser/attach", params)
				var attached runtimeprotocol.BrowserAttachResult
				read(2, "", &attached)
				if attached.AttachmentID == "" || attached.AttachmentID == previousID || attached.StreamID != 1 {
					t.Fatalf("attachment ID = %q", attached.AttachmentID)
				}
				previousID = attached.AttachmentID
				var peer *websocket.Conn
				select {
				case peer = <-peers:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				defer peer.CloseNow()
				if _, config, err := peer.Read(ctx); err != nil || !bytes.Contains(config, []byte(`"type":"config"`)) {
					t.Fatalf("config: %s, %v", config, err)
				}
				// 3. 另一条控制连接不能借用该接入；原连接可以点选同一位置。
				pick := runtimeprotocol.BrowserPickParams{AttachmentID: attached.AttachmentID, X: 31, Y: 42}
				if _, err := f.node.control.PickBrowserElement(ctx, &pick); err != nil {
					var rpcErr *runtimeclient.ResponseError
					if !errors.As(err, &rpcErr) || rpcErr.Code != runtimeprotocol.ErrorCodeInvalidParams || rpcErr.Message != "invalid browser attachment" {
						t.Fatalf("foreign attachment: %v", err)
					}
				} else {
					t.Fatal("another connection picked an element on this attachment")
				}
				send(4, "browser/pick", pick)
				var element runtime.BrowserElementInfo
				read(4, "", &element)
				want := runtime.BrowserElementInfo{
					URL: "http://localhost:5173/", Title: "Settings", Selector: "button#save", Component: "Settings > Button", Text: "Save",
					Rect: runtime.BrowserRect{X: 20.5, Y: 32, Width: 48, Height: 24}, ViewportWidth: 1280, ViewportHeight: 720,
				}
				if element != want {
					t.Fatalf("picked element = %+v, want %+v", element, want)
				}
				// 4. 图片占满窗口时交错提交对话和点击，乱序确认只释放一格。
				jpeg := bytes.Repeat([]byte{0xff, 0xd8, 0xff, 0xd9}, 75<<10)
				writeFrame := func(seq int) {
					t.Helper()
					frame := fmt.Sprintf(`{"type":"frame","seq":%d,"metadata":{"deviceWidth":1280},"data":"%s"}`, seq, base64.StdEncoding.EncodeToString(jpeg))
					if err := peer.Write(ctx, websocket.MessageText, []byte(frame)); err != nil {
						t.Fatal(err)
					}
				}
				readFrame := func(seq uint64) {
					t.Helper()
					data, err := channel.ReadMessage(ctx)
					if err != nil {
						t.Fatal(err)
					}
					muxFrame, err := runtimeprotocol.DecodeMuxFrame(data)
					if err != nil || muxFrame.StreamID != attached.StreamID {
						t.Fatalf("frame stream=%d, want %d: %v", muxFrame.StreamID, attached.StreamID, err)
					}
					meta, gotJPEG, err := runtimeprotocol.DecodeBrowserFrame(muxFrame.Payload)
					if err != nil || meta.Seq != seq || string(meta.Metadata) != `{"deviceWidth":1280}` || !bytes.Equal(gotJPEG, jpeg) {
						t.Fatalf("frame seq=%d, want %d, size=%d: %v", meta.Seq, seq, len(gotJPEG), err)
					}
				}
				for seq := 41; seq <= 43; seq++ {
					writeFrame(seq)
					readFrame(uint64(seq))
				}
				writeFrame(44)
				const click = `{"type":"input_mouse","eventType":"mousePressed","x":31,"y":42}`
				send(0, "browser/send", runtimeprotocol.BrowserMessageParams{AttachmentID: previousID, Payload: json.RawMessage(click)})
				send(5, "conversation/submitInput", runtimeprotocol.SubmitInputParams{ConversationID: record.ID, Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: "browser-stream-concurrent-turn"}}}})
				read(5, "", nil)
				modelRequest := f.node.model.next(t)
				if _, got, err := peer.Read(ctx); err != nil || string(got) != click {
					t.Fatalf("input=%s err=%v", got, err)
				}
				send(0, "browser/send", runtimeprotocol.BrowserMessageParams{AttachmentID: previousID, Payload: json.RawMessage(`{"type":"ack","seq":43}`)})
				readFrame(44)
				modelRequest.reply <- e2eModelReply{text: "conversation stays responsive"}
				if route == "relay" {
					f.captureMu.Lock()
					clear := bytes.Contains(f.sent.Bytes(), []byte("browser-stream-concurrent-turn")) || bytes.Contains(f.received.Bytes(), jpeg[:128])
					f.captureMu.Unlock()
					if clear {
						t.Fatal("relay received plaintext content")
					}
				}

				if attempt == 0 {
					_ = channel.Close()
					if _, _, err := peer.Read(ctx); err == nil || ctx.Err() != nil {
						t.Fatalf("stream not released: %v", err)
					}
					continue
				}
				// 5. 上游断开后，原 RPC 连接还能查询同一对话。
				_ = peer.CloseNow()
				var closed runtimeprotocol.BrowserClosedParams
				read(0, "browser/closed", &closed)
				if closed.AttachmentID != previousID || closed.Reason != "browser stream disconnected" {
					t.Fatalf("closed: %+v", closed)
				}
				send(3, "browser/list", runtime.ListBrowserSessionsParams{ConversationID: record.ID})
				read(3, "", nil)
			}
			opened, err := os.ReadFile(filepath.Join(root, "opened"))
			if err != nil || string(opened) != "http://localhost:5173/\n" {
				t.Fatalf("open calls: %q, %v", opened, err)
			}
			// 6. 在断流后的同一对话完成一次模型调用。
			observer := openRuntimeObserver(t, f.node.config, record.ID)
			defer observer.stop()
			f.node.runTurn(t, observer, "after browser disconnect", e2eModelReply{text: "still working"})
		})
	}
}

// TestWorldDesktopPreview 验证直连和 relay 共用的连接可以同时传输桌面和对话。
func TestWorldDesktopPreview(t *testing.T) {
	f := startRemoteRuntime(t)
	const side = 1024
	for _, route := range []struct {
		name, link string
		relay      bool
	}{{"direct", f.directLink, false}, {"relay", f.link, true}} {
		t.Run(route.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), e2eTimeout)
			defer cancel()
			// 1. 在可复现的高熵画面上打开真实 VNC 和 World 接入。
			vnc := vnctest.NewServer(t, vnctest.ServerOpt{Width: side, Height: side})
			rng := mathrand.New(mathrand.NewSource(18))
			for y := 0; y < side; y += 2 {
				for x := 0; x < side; x += 2 {
					n := rng.Uint32()
					vnc.Fill(image.Rect(x, y, x+2, y+2), color.RGBA{R: byte(n), G: byte(n >> 8), B: byte(n >> 16), A: 255})
				}
			}
			want := color.RGBA{0x28, 0x40, 0x60, 255}
			vnc.Fill(image.Rect(0, 0, 4, 4), want)
			_, err := f.node.control.SetLocalDesktop(ctx, &defs.DesktopConfig{VNCAddress: vnc.Address()})
			require.NoError(t, err)
			client, path := f.connect(t, route.link, f.token)
			require.NotEmpty(t, path.URL)
			require.Equal(t, route.relay, path.RelayEntry != "")
			go func() {
				for range client.Events() {
				}
			}()
			record, err := client.CreateConversation(ctx, &runtimeclient.CreateConversationRequest{AgentName: "assistant"})
			require.NoError(t, err)
			observer := runtimeObserver{client: client, conversation: record}
			lanes, err := client.AttachDesktop(ctx, "local", nil)
			require.NoError(t, err)
			defer lanes.Control.Close()
			counted := &worldDesktopStream{ReadWriteCloser: lanes.Control, firstChunk: make(chan struct{}), resume: make(chan struct{}), ctx: ctx}
			lanes.Control = counted
			peer, err := gosession.ConnectLanes(ctx, lanes.Lanes, gosession.ClientConfig{TrustedStream: true, Requested: gosession.FeatureFrames | gosession.FeatureInput})
			require.NoError(t, err)
			defer peer.Close()
			require.NoError(t, peer.Input(ctx, desktop.Event{Kind: desktop.Key, Keysym: 'a', Down: true}))
			require.NoError(t, peer.Input(ctx, desktop.Event{Kind: desktop.Key, Keysym: 'a'}))
			for _, down := range []bool{true, false} {
				for {
					select {
					case ev := <-vnc.Events():
						if ev.Kind != vnctest.EventKey {
							continue
						}
						require.Equal(t, vnctest.Event{Kind: vnctest.EventKey, Keysym: 'a', IsDown: down}, ev)
					case <-ctx.Done():
						t.Fatal(ctx.Err())
					}
					break
				}
			}
			// 2. 客户端读到首段画面后停在下一次读，普通请求仍在原连接完成。
			pictures := make(chan error, 1)
			var visual gosession.VisualUpdate
			go func() { var err error; visual, err = peer.NextVisual(ctx); pictures <- err }()
			select {
			case <-counted.firstChunk:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			observer.startTurn(t, "while large desktop frame is pending")
			f.node.model.next(t).reply <- e2eModelReply{text: "desktop concurrent reply"}
			federationEventually(t, "并发桌面对话回复", func() bool {
				items, _ := json.Marshal(listRestartItems(t, client, record))
				return bytes.Contains(items, []byte("desktop concurrent reply"))
			})
			close(counted.resume)
			require.NoError(t, <-pictures)
			require.Greater(t, counted.total.Load(), int64(runtimeprotocol.MaxDesktopStreamPayload))
			require.Equal(t, image.Pt(side, side), visual.Size())
			require.Equal(t, gosession.VisualLossless, visual.Mode)
			pixel := visual.Frame.Buffer.Row(1, 1, 1)
			require.Equal(t, want, color.RGBA{R: pixel[2], G: pixel[1], B: pixel[0], A: 255})
			t.Logf("World %s：桌面流 %d bytes", route.name, counted.total.Load())
			// 3. 关闭桌面后仍通过同一 World 连接完成另一轮对话。
			require.NoError(t, peer.Close())
			require.NoError(t, vnc.WaitClosed(ctx))
			observer.startTurn(t, "after desktop detach")
			f.node.model.next(t).reply <- e2eModelReply{text: "reply after desktop detach"}
			federationEventually(t, "桌面分离后的对话回复", func() bool {
				items, _ := json.Marshal(listRestartItems(t, client, record))
				return bytes.Contains(items, []byte("reply after desktop detach"))
			})
		})
	}
}

// worldDesktopStream 在首帧读到一段数据后暂停客户端绘制，并统计实际收到的字节。
type worldDesktopStream struct {
	io.ReadWriteCloser
	ctx                context.Context
	firstChunk, resume chan struct{}
	total              atomic.Int64
}

func (s *worldDesktopStream) Read(p []byte) (int, error) {
	// 1. 首帧读到足量画面后暂停；握手和键盘应答照常通过。
	if s.total.Load() >= 64<<10 {
		select {
		case <-s.resume:
		case <-s.ctx.Done():
			return 0, s.ctx.Err()
		}
	}
	n, err := s.ReadWriteCloser.Read(p)
	previous := s.total.Add(int64(n)) - int64(n)
	if previous < 64<<10 && previous+int64(n) >= 64<<10 {
		close(s.firstChunk)
	}
	return n, err
}
