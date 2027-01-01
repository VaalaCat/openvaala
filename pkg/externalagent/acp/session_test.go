package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/VaalaCat/openvaala/pkg/agent"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/executor"
	"github.com/VaalaCat/openvaala/pkg/externalagent"
	"github.com/VaalaCat/openvaala/pkg/mcpclient"
	"github.com/VaalaCat/openvaala/pkg/prompt"
	"github.com/VaalaCat/openvaala/pkg/workspace"
	sdk "github.com/coder/acp-go-sdk"
)

type live struct {
	externalagent.ExternalAgentSession
	events chan externalagent.ExternalSessionEvent
	done   chan error
	cancel context.CancelFunc
}

func open(t *testing.T, p externalagent.ExternalAgentProvider, req externalagent.ExternalSessionOpenRequest) *live {
	t.Helper()
	s := p.OpenSession(req)
	ctx, cancel := context.WithCancel(t.Context())
	l := &live{s, make(chan externalagent.ExternalSessionEvent, 512), make(chan error, 1), cancel}
	go func() { l.done <- s.Run(ctx, l.events); close(l.done) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-l.done:
		case <-time.After(5 * time.Second):
			t.Error("process did not stop")
		}
	})
	return l
}
func event[T externalagent.ExternalSessionEvent](t *testing.T, l *live) T {
	t.Helper()
	for {
		select {
		case e := <-l.events:
			if v, ok := e.(T); ok {
				return v
			}
		case err := <-l.done:
			t.Fatalf("driver stopped: %v", err)
		case <-time.After(10 * time.Second):
			t.Fatal("missing driver event")
		}
	}
}

type launchCommandWorkspace struct {
	workspace.Workspace
	command string
}

func (w *launchCommandWorkspace) StartProcess(ctx context.Context, req *workspace.ProcessRequest) (workspace.Process, error) {
	w.command = req.Command
	return w.Workspace.StartProcess(ctx, req)
}

func TestACPTransport(t *testing.T) {
	cases := []struct {
		name                           string
		load, http, localMCP, filtered bool
	}{
		{name: "new", http: true, localMCP: true},
		{name: "load", load: true, http: true, localMCP: true},
		{name: "no http new", localMCP: true},
		{name: "no http load", load: true, localMCP: true},
		{name: "no local endpoint", http: true},
		{name: "filtered new", filtered: true},
		{name: "filtered load", load: true, filtered: true},
		{name: "missing executable"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t, fmt.Sprintf("-http=%t", tc.http))
			stdio := &mcpclient.ServerDefinition{ID: "files", Type: mcpclient.ServerTransportStdio, Command: "fixture-command", Args: []string{"a b"}, Env: map[string]string{"F": "V"}, Required: true}
			if tc.filtered {
				stdio.ToolNames = []string{"one"}
			}
			work := &launchCommandWorkspace{Workspace: f.ws}
			req := externalagent.ExternalSessionOpenRequest{
				Workspace: work, Cwd: f.dir, ExecutorID: "test-executor",
				LaunchEnv:      map[string]string{"OPENVAALA_SESSION_ID": "host-id", "TEST_OVERLAY": "launch", "OPENVAALA_TOKEN": "fixture-session-token"},
				InitialOptions: []defs.ExternalOptionSelection{{Kind: "model", Value: "large"}},
				MCPServers:     []*mcpclient.ServerDefinition{stdio, {ID: "http-service", Type: mcpclient.ServerTransportHTTP, URL: "http://localhost/optional", Headers: map[string]string{"X-A": "B"}}},
			}
			if tc.localMCP {
				req.LocalMCPURL = "http://localhost/mcp"
			}
			method := "session/new"
			if tc.load {
				method = "session/load"
				req.Binding = &defs.ExternalSession{Cwd: f.dir, SessionID: "old", ExecutorID: "test-executor", AgentType: defs.AgentTypeACP}
			}
			if tc.name == "missing executable" {
				l := open(t, NewACPAgentProvider(defs.ACPCommand{Command: "/missing/acp"}), req)
				if err := <-l.done; err == nil || !strings.Contains(err.Error(), "missing") {
					t.Fatalf("missing command exit: %v", err)
				}
				return
			}
			l := open(t, f.provider, req)
			ready := event[*externalagent.ExternalSessionReadyEvent](t, l)
			calls := f.calls(t, method)
			if len(calls) != 1 {
				t.Fatal(calls)
			}
			var sent struct {
				McpServers []struct {
					Name, Command, URL string
					Args               []string
					Env, Headers       []struct{ Name, Value string }
				}
			}
			if err := json.Unmarshal(calls[0].Params, &sent); err != nil {
				t.Fatal(err)
			}
			var wireNames []string
			for _, server := range sent.McpServers {
				wireNames = append(wireNames, server.Name)
				switch server.Name {
				case "files":
					if server.Command != "fixture-command" || !slices.Equal(server.Args, []string{"a b"}) || len(server.Env) != 1 || server.Env[0].Name != "F" || server.Env[0].Value != "V" {
						t.Fatal(server)
					}
				case "http-service":
					if server.URL != "http://localhost/optional" || len(server.Headers) != 1 || server.Headers[0].Name != "X-A" || server.Headers[0].Value != "B" {
						t.Fatal(server)
					}
				case "openvaala":
					if tc.http {
						if server.URL != req.LocalMCPURL || len(server.Headers) != 1 || server.Headers[0].Name != "Authorization" || server.Headers[0].Value != "Bearer fixture-session-token" {
							t.Fatal("local HTTP MCP connection parameters")
						}
					} else if server.Command != "openvaala" || !slices.Equal(server.Args, []string{"mcp-bridge"}) ||
						len(server.Env) != 2 ||
						server.Env[0].Name != "OPENVAALA_MCP_URL" || server.Env[0].Value != req.LocalMCPURL ||
						server.Env[1].Name != "OPENVAALA_TOKEN" || server.Env[1].Value != req.LaunchEnv["OPENVAALA_TOKEN"] {
						t.Fatal("local stdio MCP connection parameters")
					}
				}
			}
			want := []string{"files"}
			if tc.http {
				want = append(want, "http-service")
			}
			if tc.localMCP {
				want = append(want, "openvaala")
			}
			if !slices.Equal(wireNames, ready.MCPServers) || !slices.Equal(wireNames, want) {
				t.Fatalf("wire %v, Ready %v, want %v", wireNames, ready.MCPServers, want)
			}
			if (len(f.calls(t, "session/set_config_option")) == 0) != tc.load {
				t.Fatal("initial options on wrong path")
			}
			if strings.Contains(work.command, req.LaunchEnv["OPENVAALA_TOKEN"]) {
				t.Fatal("session token in process arguments")
			}
			env := f.calls(t, "started")
			if len(env) != 1 || !bytes.Contains(env[0].Params, []byte(`"fixtureToken":true`)) || !bytes.Contains(env[0].Params, []byte("host-id")) || !bytes.Contains(env[0].Params, []byte("launch")) || !bytes.Contains(env[0].Params, []byte(f.dir+":"+os.Getenv("PATH"))) {
				t.Fatal("environment overlay")
			}
		})
	}
}

func TestACPModeOptions(t *testing.T) {
	for _, tc := range []struct {
		name, kind, id, method string
		args                   []string
	}{
		{name: "legacy modes", kind: "mode", id: "mode", method: "session/set_mode"},
		{name: "config mode", kind: "config", id: "workflow", method: "session/set_config_option", args: []string{"-config-mode"}},
		{name: "both reports", kind: "config", id: "workflow", method: "session/set_config_option", args: []string{"-config-mode", "-legacy-mode"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t, tc.args...)
			l := open(t, f.provider, externalagent.ExternalSessionOpenRequest{Workspace: f.ws, Cwd: f.dir})
			ready := event[*externalagent.ExternalSessionReadyEvent](t, l)
			if mode := ready.Options.Mode; mode == nil || mode.Kind != tc.kind || mode.ID != tc.id || mode.CurrentValue != "plan" {
				t.Errorf("mode = %+v, want %s:%s=plan", mode, tc.kind, tc.id)
			}
			if len(ready.Options.Others) != 1 || ready.Options.Others[0].ID != "secondary" {
				t.Errorf("other options = %+v, want only secondary", ready.Options.Others)
			}
			if _, err := l.SetOption(t.Context(), defs.ExternalOptionSelection{Kind: "mode", Value: "code"}); err != nil {
				t.Fatal(err)
			}
			updated := event[*externalagent.ExternalOptionsUpdatedEvent](t, l)
			if mode := updated.Options.Mode; mode == nil || mode.CurrentValue != "code" {
				t.Errorf("updated mode = %+v, want code", mode)
			}
			for _, method := range []string{"session/set_mode", "session/set_config_option"} {
				calls := f.calls(t, method)
				if len(calls) != 0 && method != tc.method || len(calls) != 1 && method == tc.method {
					t.Errorf("%s calls = %+v, want one %s call", method, calls, tc.method)
				}
			}
		})
	}
}

func TestACPReplayAttachmentSuffix(t *testing.T) {
	file := defs.FileRef{Name: "sample.txt", Path: "/sample.txt", Size: 12}
	markup := prompt.FormatAttachment(file)
	for _, tc := range []struct {
		name          string
		tail          string
		wantFirstKind defs.ContentKind
	}{
		{"file on both sides of an inline image", markup, defs.ContentFile},
		{"later body ends the suffix", "more text\n\n" + markup, defs.ContentText},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "history")
			data, err := json.Marshal([]sdk.ContentBlock{
				sdk.TextBlock(markup), sdk.ImageBlock("YQ==", "image/png"),
				sdk.TextBlock(tc.tail), sdk.TextBlock("\n\n" + prompt.FormatSessionInfo(defs.Session{ID: "old"})),
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			f := setup(t, "-history-file", path)
			l := open(t, f.provider, externalagent.ExternalSessionOpenRequest{Workspace: f.ws, Cwd: f.dir, Binding: &defs.ExternalSession{SessionID: "old", Cwd: f.dir}})
			parts := event[*externalagent.ExternalAgentStreamEvent](t, l).Event.Item.Message.Content
			if len(parts) < 3 || parts[0].Kind != tc.wantFirstKind || parts[1].Image == nil || parts[len(parts)-1].File == nil || *parts[len(parts)-1].File != file {
				t.Fatalf("replayed content = %+v", parts)
			}
			if tc.wantFirstKind == defs.ContentText && (len(parts) != 4 || parts[0].Text.Text != markup || parts[2].Text.Text != "more text") {
				t.Fatalf("body changed during replay: %+v", parts)
			}
		})
	}
}

// TestACPReplayReferences 从连续回放分片和文件资源恢复各类引用。
func TestACPReplayReferences(t *testing.T) {
	browser := &defs.ReferenceContent{Source: defs.ReferenceSource{Kind: "browser_element", URI: "https://example.org/", BrowserElement: &defs.BrowserElementLocation{ExecutorID: "local", SessionName: "dev", Selector: "button", Component: "Page > Save"}}, Excerpt: "hello\n</reference>\ncomment: still text", Comment: "ok"}
	legacy := `<reference kind="reply" conversation_id="c" session_id="s" item_id="i"><excerpt>&amp;</excerpt></reference>`
	inlineMail := prompt.FormatAgentMessage(&defs.Message{
		From:        &defs.Address{Kind: defs.IdentityAgent, ID: string(defs.NewSessionID())},
		AgentSender: &defs.AgentSender{Relation: defs.AgentRelationChild},
	})
	file := &defs.ReferenceContent{Source: defs.ReferenceSource{Kind: "file", URI: "file:///a#L1", Ref: "worktree", StartLine: 1, EndLine: 1, Location: &defs.FileLocation{Path: "a"}}}
	resource := func(uri, text string) sdk.ContentBlock {
		return sdk.ResourceBlock(sdk.EmbeddedResourceResource{TextResourceContents: &sdk.TextResourceContents{Uri: uri, Text: text}})
	}
	for _, tc := range []struct {
		name   string
		blocks []sdk.ContentBlock
		want   []string
	}{
		{"mixed", []sdk.ContentBlock{sdk.TextBlock("before<ref"), sdk.TextBlock(browser.ToText()[4:] + legacy), sdk.ImageBlock("YQ==", "image/png"), sdk.TextBlock("after")}, []string{"before", browser.ToText(), "&", "image", "after"}},
		{"same URI", []sdk.ContentBlock{resource(file.Source.URI, "one"), sdk.TextBlock(file.ToText() + file.ToText()), resource(file.Source.URI, "two")}, []string{"one", "two"}},
		{"unrelated resource", []sdk.ContentBlock{resource(browser.Source.URI, "keep"), sdk.TextBlock(browser.ToText())}, []string{browser.Source.URI + "\nkeep", browser.ToText()}},
		{"unclosed", []sdk.ContentBlock{sdk.TextBlock("<reference>\nkind: file\n" + browser.ToText())}, []string{"<reference>\nkind: file\n", browser.ToText()}},
		{"invalid", []sdk.ContentBlock{sdk.TextBlock("<reference>\ninvalid\n</reference>")}, []string{"<reference>\ninvalid\n</reference>"}},
		{"collaboration markup immediately after a reference stays inline", []sdk.ContentBlock{sdk.TextBlock(legacy + inlineMail)}, []string{"&", inlineMail}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 以一条真实 ACP 回放消息的分片顺序送入通知。
			events := make(chan externalagent.ExternalSessionEvent, len(tc.blocks)+1)
			session := &acpAgentSession{ctx: t.Context(), events: events, replaying: true}
			id := "reference-input"
			for _, block := range tc.blocks {
				update := sdk.SessionUpdate{UserMessageChunk: &sdk.SessionUpdateUserMessageChunk{SessionUpdate: "user_message_chunk", MessageId: &id, Content: block}}
				if err := session.SessionUpdate(t.Context(), sdk.SessionNotification{Update: update}); err != nil {
					t.Fatal(err)
				}
			}
			session.flushChunk(defs.ReasoningCompleted)
			// 2. 核对还原后的引用、图片及未消费的正文顺序。
			if len(events) != 1 {
				t.Fatalf("got %d events", len(events))
			}
			var got []string
			for _, part := range (<-events).(*externalagent.ExternalAgentStreamEvent).Event.Item.Message.Content {
				switch {
				case part.Reference != nil && part.Reference.Source.Kind == "browser_element":
					got = append(got, part.Reference.ToText())
				case part.Reference != nil:
					got = append(got, part.Reference.Excerpt)
				case part.Image != nil:
					got = append(got, "image")
				default:
					got = append(got, part.Text.Text)
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestACPReplayMessage(t *testing.T) {
	senderID, sourceTurn := defs.NewSessionID(), defs.NewTurnID()
	const body = "message body"
	notification := defs.SubagentNotification{SourceTurnID: sourceTurn, Status: defs.TurnStatusCompleted}
	childSender := defs.AgentSender{TaskName: "review", Relation: defs.AgentRelationChild}
	notificationSender := defs.AgentSender{Relation: defs.AgentRelationChild}
	mail := &defs.Message{
		From:        &defs.Address{Kind: defs.IdentityAgent, ID: string(senderID)},
		AgentSender: &childSender,
		Content:     []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: body}}},
	}
	agentMessage := prompt.FormatAgentMessage(mail)
	unclosedMessage := strings.TrimSuffix(agentMessage, "\n</openvaala-agent-message>")
	const reference = `<reference kind="reply" conversation_id="c" session_id="s" item_id="i"><excerpt>example</excerpt></reference>`
	const bodyWithReference = "An example:\n\n" + reference
	mail.Content[0].Text.Text = bodyWithReference
	messageWithReference := prompt.FormatAgentMessage(mail)
	siblingSender := defs.AgentSender{TaskName: "review", Relation: defs.AgentRelationSibling}
	mail.AgentSender = &siblingSender
	mail.Content[0].Text.Text = body
	siblingMessage := prompt.FormatAgentMessage(mail)
	userExample := "For example: " + agentMessage
	fencedExample := "For example:\n\n```xml\n\n" + agentMessage + "\n\n```"
	tildeExample := "~~~~xml\n~~~\n\n" + agentMessage + "\n\n~~~~"
	const nestedAgentBody = "Agent example:\n\n<openvaala-agent-message>\nexample\n</openvaala-agent-message>\n\nAgent example ends."
	const nestedNotificationBody = "Notification example:\n\n<openvaala-subagent-notification>\nexample\n</openvaala-subagent-notification>\n\nNotification example ends."
	mail.AgentSender = &childSender
	mail.Content[0].Text.Text = nestedAgentBody
	nestedAgentMessage := prompt.FormatAgentMessage(mail)
	nestedCompleted := prompt.FormatSubagentNotification(senderID, notification, []string{nestedNotificationBody})
	invalidMessage := strings.Replace(agentMessage, string(senderID), "invalid-session-id", 1)
	type replayMessage struct {
		body         string
		sender       *defs.AgentSender
		notification *defs.SubagentNotification
	}
	completed := prompt.FormatSubagentNotification(senderID, notification, []string{body})
	secondNotification := defs.SubagentNotification{SourceTurnID: defs.NewTurnID(), Status: defs.TurnStatusCompleted}
	secondCompleted := prompt.FormatSubagentNotification(senderID, secondNotification, []string{"another result"})
	sessionInfo := prompt.FormatSessionInfo(defs.Session{ID: defs.NewSessionID()})
	for _, test := range []struct {
		name   string
		chunks []string
		want   []replayMessage
	}{
		{"completion", []string{completed[:3], completed[3:]}, []replayMessage{{body, &notificationSender, &notification}}},
		{"sibling message", []string{siblingMessage}, []replayMessage{{body, &siblingSender, nil}}},
		{"agent message", []string{agentMessage[:3], agentMessage[3:]}, []replayMessage{{body, &childSender, nil}}},
		{"claude batch of agent messages", []string{agentMessage, "\n\n" + completed, "\n\n" + secondCompleted},
			[]replayMessage{{body, &childSender, nil}, {body, &notificationSender, &notification}, {"another result", &notificationSender, &secondNotification}}},
		{"user question with completions and agent message", []string{"现在什么进展\n\n" + completed + "\n\n" + secondCompleted + "\n\n" + agentMessage},
			[]replayMessage{{body: "现在什么进展"}, {body, &notificationSender, &notification}, {"another result", &notificationSender, &secondNotification}, {body, &childSender, nil}}},
		{"user with session info", []string{body, "\n\n" + sessionInfo}, []replayMessage{{body: body}}},
		{"mixed input with a session info suffix", []string{body + "\n\n" + completed + "\n\n" + sessionInfo},
			[]replayMessage{{body: body}, {body, &notificationSender, &notification}}},
		{"session info in user text is not an input", []string{sessionInfo + "\n\n" + body + "\n\n" + completed},
			[]replayMessage{{body: sessionInfo + "\n\n" + body}, {body, &notificationSender, &notification}}},
		{"user quotes agent markup", []string{userExample}, []replayMessage{{body: userExample}}},
		{"user quotes agent markup in a fenced code block", []string{fencedExample, "\n\n" + completed},
			[]replayMessage{{body: fencedExample}, {body, &notificationSender, &notification}}},
		{"user quotes agent markup in a tilde fence", []string{tildeExample}, []replayMessage{{body: tildeExample}}},
		{"plain text before and after a completion", []string{"before\n\n" + completed, "\n\nafter"},
			[]replayMessage{{body: "before"}, {body, &notificationSender, &notification}, {body: "after"}}},
		{"escaped closing tags in collaboration bodies", []string{"before\n\n" + nestedAgentMessage + "\n\n" + nestedCompleted},
			[]replayMessage{{body: "before"}, {nestedAgentBody, &childSender, nil}, {nestedNotificationBody, &notificationSender, &notification}}},
		{"invalid collaboration block remains user text", []string{"before\n\n" + invalidMessage + "\n\n" + completed},
			[]replayMessage{{body: "before\n\n" + invalidMessage}, {body, &notificationSender, &notification}}},
		{"agent body preserves a literal reference", []string{"before\n\n" + messageWithReference},
			[]replayMessage{{body: "before"}, {bodyWithReference, &childSender, nil}}},
		{"unclosed collaboration block cannot borrow the next closing tag", []string{unclosedMessage, "\n\n" + siblingMessage},
			[]replayMessage{{body: unclosedMessage}, {body, &siblingSender, nil}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			events := make(chan externalagent.ExternalSessionEvent, len(test.chunks)+len(test.want))
			session := &acpAgentSession{ctx: t.Context(), events: events, replaying: true}
			// 1. 从同一条回放输入的 ACP 通知重组消息。
			messageID := "replay-input"
			for _, text := range test.chunks {
				notification := sdk.SessionNotification{Update: sdk.SessionUpdate{UserMessageChunk: &sdk.SessionUpdateUserMessageChunk{
					SessionUpdate: "user_message_chunk", MessageId: &messageID, Content: sdk.TextBlock(text),
				}}}
				if err := session.SessionUpdate(t.Context(), notification); err != nil {
					t.Fatal(err)
				}
			}
			session.flushChunk(defs.ReasoningCompleted)
			if len(events) != len(test.want) {
				t.Fatalf("got %d events, want %d complete messages", len(events), len(test.want))
			}
			ids := make(map[defs.ItemID]bool)
			for index, want := range test.want {
				event := (<-events).(*externalagent.ExternalAgentStreamEvent).Event
				if event.ItemIndex != index || ids[event.Item.ID] {
					t.Fatalf("unexpected item index or repeated ID: %d, %s", event.ItemIndex, event.Item.ID)
				}
				ids[event.Item.ID] = true
				message := event.Item.Message
				if len(message.Content) != 1 || message.Content[0].Text == nil || message.Content[0].Text.Text != want.body {
					t.Fatalf("unexpected replay message at index %d: %+v", index, message)
				}
				if want.sender == nil {
					if message.From.Kind != defs.IdentityUser || message.AgentSender != nil || message.SubagentNotification != nil {
						t.Fatalf("user message = %+v", message)
					}
					continue
				}
				if message.From.Kind != defs.IdentityAgent || message.From.ID != string(senderID) ||
					!reflect.DeepEqual(message.AgentSender, want.sender) ||
					!reflect.DeepEqual(message.SubagentNotification, want.notification) {
					t.Fatalf("agent message = %+v", message)
				}
			}
		})
	}
}

// TestACPReplayMixedPromptContent 检查同批交付的用户内容和 Agent 来信的回放归属。
func TestACPReplayMixedPromptContent(t *testing.T) {
	const question, notice, image = "What is in this screenshot?", "Review is ready", "data:image/png;base64,iVBORw0KGgo="
	user := &defs.Message{From: &defs.Address{Kind: defs.IdentityUser}, Content: []*defs.Content{
		{Kind: defs.ContentText, Text: &defs.TextContent{Text: question}},
		{Kind: defs.ContentImage, Image: &defs.ImageContent{DataURL: image}},
	}}
	mail := &defs.Message{From: &defs.Address{Kind: defs.IdentityAgent, ID: string(defs.NewSessionID())},
		AgentSender: &defs.AgentSender{Relation: defs.AgentRelationChild, TaskName: "review"},
		Content:     []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: notice}}}}
	userWithFile := &defs.Message{From: user.From, Content: []*defs.Content{
		user.Content[0], {Kind: defs.ContentFile, File: &defs.FileRef{Name: "sample.txt", Path: "/sample.txt", Size: 12}},
	}}
	const resourceURI = "file:///sample.txt#L1"
	resourceBody := "Example:\n\n" + prompt.FormatAgentMessage(mail)
	userWithResource := &defs.Message{From: user.From, Content: []*defs.Content{
		user.Content[0], {Kind: defs.ContentText, Text: &defs.TextContent{Text: resourceURI + "\n" + resourceBody}},
	}}
	fileReference := &defs.ReferenceContent{Source: defs.ReferenceSource{
		Kind: "file", URI: resourceURI, Ref: "worktree", StartLine: 1, EndLine: 1, Location: &defs.FileLocation{Path: "sample.txt"},
	}}
	userWithReference := &defs.Message{From: user.From, Content: []*defs.Content{
		{Kind: defs.ContentReference, Reference: &defs.ReferenceContent{Source: fileReference.Source, Excerpt: "file excerpt"}}, user.Content[1],
	}}
	userWithFenceInReference := &defs.Message{From: user.From, Content: []*defs.Content{
		{Kind: defs.ContentReference, Reference: &defs.ReferenceContent{Source: fileReference.Source, Excerpt: "Code excerpt:\n```go\npackage sample"}},
	}}
	userWithInlineReference := &defs.Message{From: user.From, Content: []*defs.Content{
		user.Content[0], {Kind: defs.ContentReference, Reference: &defs.ReferenceContent{Source: defs.ReferenceSource{
			Kind: "reply", ConversationID: defs.NewConversationID(), SessionID: defs.NewSessionID(), ItemID: defs.NewItemID(),
		}, Excerpt: "```go\npackage sample"}},
	}}
	userWithConsecutiveReferences := &defs.Message{From: user.From, Content: []*defs.Content{
		user.Content[0], userWithReference.Content[0], userWithInlineReference.Content[1],
	}}
	quotedCompletion := prompt.FormatSubagentNotification(defs.NewSessionID(), defs.SubagentNotification{
		SourceTurnID: defs.NewTurnID(), Status: defs.TurnStatusCompleted,
	}, []string{"example result"})
	mailWithQuotedCompletion := &defs.Message{From: mail.From, AgentSender: mail.AgentSender, Content: []*defs.Content{
		{Kind: defs.ContentText, Text: &defs.TextContent{Text: "Example notification:\n\n" + quotedCompletion + "\n\nEnd of example."}},
	}}
	for _, tt := range []struct {
		name     string
		messages []*defs.Message
		blocks   []sdk.ContentBlock
	}{
		{"user before mail", []*defs.Message{user, mail}, nil},
		{"mail before user", []*defs.Message{mail, user}, nil},
		{"image between question and mail", []*defs.Message{user, mail}, []sdk.ContentBlock{
			sdk.TextBlock(question), sdk.ImageBlock("iVBORw0KGgo=", "image/png"), sdk.TextBlock("\n\n" + prompt.FormatAgentMessage(mail)),
		}},
		{"user file before mail", []*defs.Message{userWithFile, mail}, nil},
		{"resource contents are not collaboration markup", []*defs.Message{userWithResource, mail}, []sdk.ContentBlock{
			sdk.TextBlock(question), sdk.ResourceBlock(sdk.EmbeddedResourceResource{TextResourceContents: &sdk.TextResourceContents{Uri: resourceURI, Text: resourceBody}}),
			sdk.TextBlock("\n\n" + prompt.FormatAgentMessage(mail)),
		}},
		{"user file reference claims its resource after mail and image", []*defs.Message{userWithReference, mail}, []sdk.ContentBlock{
			sdk.TextBlock(fileReference.ToText() + "\n\n" + prompt.FormatAgentMessage(mail)), sdk.ImageBlock("iVBORw0KGgo=", "image/png"),
			sdk.ResourceBlock(sdk.EmbeddedResourceResource{TextResourceContents: &sdk.TextResourceContents{Uri: resourceURI, Text: "file excerpt"}}),
		}},
		{"mail quotes a complete notification", []*defs.Message{user, mailWithQuotedCompletion}, nil},
		{"open code fence in user reference does not hide mail", []*defs.Message{userWithFenceInReference, mail}, nil},
		{"open code fence in reference joined to user text does not hide mail", []*defs.Message{userWithInlineReference, mail}, nil},
		{"open code fence in second consecutive reference does not hide mail", []*defs.Message{userWithConsecutiveReferences, mail}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// 1. 编码同批输入，再把外部 Agent 回放的分片作为一条消息读回。
			events := make(chan externalagent.ExternalSessionEvent, len(tt.messages)+max(2, len(tt.blocks)))
			s := &acpAgentSession{ctx: t.Context(), replaying: true, events: events, connection: &acpConnection{
				capabilities: sdk.AgentCapabilities{PromptCapabilities: sdk.PromptCapabilities{Image: true}},
			}}
			blocks := tt.blocks
			if blocks == nil {
				var input []*defs.Item
				for _, message := range tt.messages {
					input = append(input, &defs.Item{Kind: defs.ItemMessage, Message: message})
				}
				packed, err := externalagent.PrepareExternalPrompt(input, "", nil)
				if err != nil {
					t.Fatal(err)
				}
				blocks, err = s.promptBlocks(t.Context(), packed)
				if err != nil {
					t.Fatal(err)
				}
			}
			for _, block := range blocks {
				s.handleChunk("user", "mixed", block)
			}
			s.flushChunk(defs.ReasoningCompleted)
			// 2. 按正文顺序还原两条消息，附件和资源留在用户消息中。
			if len(events) != len(tt.messages) {
				t.Fatalf("got %d replay events, want %d", len(events), len(tt.messages))
			}
			for i, want := range tt.messages {
				got := (<-events).(*externalagent.ExternalAgentStreamEvent).Event.Item.Message
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("message %d = %+v, want %+v", i, got, want)
				}
			}
		})
	}
}

// TestACPReplaySystemInfo 检查回放还原独立的宿主事件并保留混入正文的系统标签。
func TestACPReplaySystemInfo(t *testing.T) {
	child := defs.Session{ID: defs.NewSessionID(), AgentName: "reviewer", TaskName: "review"}
	target := defs.Conversation{ID: defs.NewConversationID(), RootSessionID: defs.NewSessionID()}
	notice := prompt.FormatDetachedAgentNotice(child, target)
	detached := prompt.FormatAgentMessage(&defs.Message{
		From:        &defs.Address{Kind: defs.IdentityAgent, ID: string(child.ID)},
		AgentSender: &defs.AgentSender{DetachedConversationID: target.ID, DetachedSessionID: target.RootSessionID},
		Content:     []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: notice}}},
	})
	const literal = "<openvaala-system-info>\nuser-authored text\n</openvaala-system-info>"
	quoted := "For example:\n\n" + detached
	for _, tt := range []struct {
		name, text string
		check      func(*defs.Item) bool
	}{
		{"hook", prompt.FormatHookRun(defs.HookRun{Event: defs.HookEventStop, SourcePath: "hooks.json", AdditionalContext: "check the test"}), func(item *defs.Item) bool {
			return item.HookRun != nil && item.HookRun.Event == defs.HookEventStop && item.HookRun.SourcePath == "hooks.json" && item.HookRun.AdditionalContext == "check the test"
		}},
		{"detached agent", detached, func(item *defs.Item) bool {
			return item.Message != nil && item.Message.From.ID == string(child.ID) && item.Message.AgentSender.DetachedConversationID == target.ID && item.Message.AgentSender.DetachedSessionID == target.RootSessionID && item.Message.Content[0].Text.Text == notice
		}},
		{"literal", literal, func(item *defs.Item) bool {
			return item.Message != nil && item.Message.From.Kind == defs.IdentityUser && item.Message.Content[0].Text.Text == literal
		}},
		{"quoted", quoted, func(item *defs.Item) bool {
			return item.Message != nil && item.Message.From.Kind == defs.IdentityUser && item.Message.Content[0].Text.Text == quoted
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			events := make(chan externalagent.ExternalSessionEvent, 1)
			session := &acpAgentSession{ctx: t.Context(), events: events, replaying: true}
			session.handleChunk("user", "input", sdk.TextBlock(tt.text))
			session.flushChunk(defs.ReasoningCompleted)
			if len(events) != 1 {
				t.Fatalf("got %d replay events", len(events))
			}
			if item := (<-events).(*externalagent.ExternalAgentStreamEvent).Event.Item; !tt.check(item) {
				t.Fatalf("unexpected replay item: %+v", item)
			}
		})
	}
}

func TestACPToolCallNotifications(t *testing.T) {
	const imageBlock = `{"type":"content","content":{"type":"image","mimeType":"image/png","data":"iVBORw0KGgo="}}`
	const rawImageBlock = `{"type":"image","source":{"type":"base64","media_type":"image/png","data":"iVBORw0KGgo="}}`
	const dataURL = "data:image/png;base64,iVBORw0KGgo="
	const commandWithTerminal = `{"title":"sleep 2","kind":"execute","status":"in_progress","rawInput":{"command":"sleep 2"},"content":[{"type":"terminal","terminalId":"exec-1"}]}`
	for _, tt := range []struct {
		name                string
		start, update, done string
		beforeUpdate        string
		startedName         string
		startedArguments    string
		toolName, arguments string
		result              string
		images              []defs.ImageContent
		failed              bool
		publishAfter        string
	}{
		{
			name:             "Antigravity OpenVaala input is unwrapped on start and update",
			start:            `{"title":"MCP Tool send_message","kind":"other","rawInput":{"ServerName":"openvaala","ToolName":"send_message","Arguments":{"session_id":"target"}}}`,
			update:           `{"status":"in_progress","rawInput":{"ServerName":"openvaala","ToolName":"send_message","Arguments":{"session_id":"target","message":"done","mode":"steer"}}}`,
			done:             `{"status":"completed","rawOutput":{"status":"accepted"}}`,
			startedName:      "send_message",
			startedArguments: `{"session_id":"target"}`,
			toolName:         "send_message",
			arguments:        `{"message":"done","mode":"steer","session_id":"target"}`,
			result:           `{"status":"accepted"}`,
			publishAfter:     "update",
		},
		{
			name:        "OpenVaala send by Claude title",
			start:       `{"title":"openvaala: send_message","kind":"other","rawInput":{"session_id":"target","message":"done","mode":"steer"}}`,
			done:        `{"status":"completed","rawOutput":[{"type":"text","text":"{\"status\":\"accepted\"}"}]}`,
			startedName: "send_message",
			toolName:    "send_message",
			arguments:   `{"message":"done","mode":"steer","session_id":"target"}`,
			result:      `[{"text":"{\"status\":\"accepted\"}","type":"text"}]`,
		},
		{
			name:         "OpenVaala spawn by name in metadata",
			start:        `{"title":"Create worker","kind":"other","_meta":{"claudeCode":{"toolName":"mcp__openvaala__spawn_agent"}}}`,
			update:       `{"rawInput":{"agent_name":"worker","message":"investigate","task_name":"lookup"}}`,
			done:         `{"status":"completed","rawOutput":{"session_id":"worker-session"}}`,
			startedName:  "spawn_agent",
			toolName:     "spawn_agent",
			arguments:    `{"agent_name":"worker","message":"investigate","task_name":"lookup"}`,
			result:       `{"session_id":"worker-session"}`,
			publishAfter: "update",
		},
		{
			name:        "OpenVaala wait by prefixed name",
			start:       `{"title":"mcp__openvaala__wait_agent","rawInput":{"timeout_seconds":10}}`,
			done:        `{"status":"completed","rawOutput":{"reason":"timeout"}}`,
			startedName: "wait_agent",
			toolName:    "wait_agent",
			arguments:   `{"timeout_seconds":10}`,
			result:      `{"reason":"timeout"}`,
		},
		{
			name:        "OpenVaala Bash keeps command arguments and result",
			start:       `{"title":"openvaala: bash","kind":"other","rawInput":{"command":"pwd","wait_seconds":1}}`,
			done:        `{"status":"completed","rawOutput":{"command_id":"cmd-1","output":"/workspace","status":"exited","exit_code":0}}`,
			startedName: "bash",
			toolName:    "bash",
			arguments:   `{"command":"pwd","wait_seconds":1}`,
			result:      `{"command_id":"cmd-1","exit_code":0,"output":"/workspace","status":"exited"}`,
		},
		{
			name:        "OpenVaala Read keeps file arguments and result",
			start:       `{"title":"openvaala: read_file","kind":"other","rawInput":{"path":"notes.txt","limit":1}}`,
			done:        `{"status":"completed","rawOutput":{"content":"1: hello","eof":true}}`,
			startedName: "read_file",
			toolName:    "read_file",
			arguments:   `{"limit":1,"path":"notes.txt"}`,
			result:      `{"content":"1: hello","eof":true}`,
		},
		{
			name:         "Claude Read parameters arrive in an update",
			start:        `{"title":"Read File","kind":"read","status":"pending","_meta":{"claudeCode":{"toolName":"Read"}}}`,
			update:       `{"title":"Read notes.txt (2 - 3)","rawInput":{"file_path":"notes.txt","offset":2,"limit":2}}`,
			done:         `{"status":"completed","rawOutput":"     2\tone\n     3\ttwo"}`,
			startedName:  "Read File",
			toolName:     "read_file",
			arguments:    `{"limit":2,"offset":2,"path":"notes.txt"}`,
			result:       `{"content":"2: one\n3: two","path":"notes.txt"}`,
			publishAfter: "update",
		},
		{
			name:         "Claude in_progress without parameters does not publish the call",
			start:        `{"title":"Bash","kind":"execute","status":"pending","_meta":{"claudeCode":{"toolName":"Bash"}}}`,
			beforeUpdate: `{"status":"in_progress"}`,
			update:       `{"rawInput":{"command":"sleep 8"}}`,
			done:         `{"status":"completed","rawOutput":"done"}`,
			startedName:  "Bash",
			toolName:     "bash",
			arguments:    `{"command":"sleep 8"}`,
			result:       `{"output":"done","status":"exited"}`,
			publishAfter: "update",
		},
		{
			name: "Claude non-streaming empty arguments", start: `{"title":"Check","status":"pending","rawInput":{},"_meta":{"claudeCode":{"toolName":"Check"}}}`,
			done: `{"status":"completed","rawOutput":"done"}`, startedName: "Check", toolName: "Check", arguments: `{}`, result: `"done"`, publishAfter: "start",
		},
		{
			name: "Claude failed read keeps its card", start: `{"title":"Read missing.txt","status":"pending","rawInput":{"file_path":"missing.txt"},"_meta":{"claudeCode":{"toolName":"Read"}}}`,
			done: `{"title":"Missing file","status":"failed","rawOutput":"ENOENT"}`, startedName: "read_file", toolName: "read_file", arguments: `{"path":"missing.txt"}`, result: `"ENOENT"`, failed: true, publishAfter: "start",
		},
		{
			name: "Codex command", start: `{"title":"sleep 8","kind":"execute","status":"in_progress","rawInput":{"command":"sleep 8"}}`,
			done: `{"status":"completed","rawOutput":{"message":"finished"}}`, startedName: "bash", toolName: "bash", arguments: `{"command":"sleep 8"}`, result: `{"output":"{\"message\":\"finished\"}","status":"exited"}`, publishAfter: "start",
		},
		{
			name: "command result skips terminal reference on success", start: commandWithTerminal,
			done: `{"status":"completed"}`, startedName: "bash", toolName: "bash", arguments: `{"command":"sleep 2"}`, result: `{"output":"","status":"exited"}`, publishAfter: "start",
		},
		{
			name: "command result skips terminal reference on failure", start: commandWithTerminal,
			done: `{"status":"failed"}`, startedName: "bash", toolName: "bash", arguments: `{"command":"sleep 2"}`, result: `{"output":"","status":"failed"}`, publishAfter: "start", failed: true,
		},
		{
			name: "command result keeps text next to terminal reference", start: commandWithTerminal,
			done:        `{"status":"completed","content":[{"type":"terminal","terminalId":"exec-1"},{"type":"content","content":{"type":"text","text":"hello"}}]}`,
			startedName: "bash", toolName: "bash", arguments: `{"command":"sleep 2"}`, result: `{"output":"hello","status":"exited"}`, publishAfter: "start",
		},
		{
			name: "command result keeps raw output with terminal reference", start: commandWithTerminal,
			done: `{"status":"completed","rawOutput":{"message":"hello"}}`, startedName: "bash", toolName: "bash", arguments: `{"command":"sleep 2"}`, result: `{"output":"{\"message\":\"hello\"}","status":"exited"}`, publishAfter: "start",
		},
		{
			name: "command collects terminal output chunks", start: commandWithTerminal,
			update:      `{"_meta":{"terminal_output":{"data":"first\r\n"}}}`,
			done:        `{"status":"completed","_meta":{"terminal_output_delta":{"data":"second"}}}`,
			startedName: "bash", toolName: "bash", arguments: `{"command":"sleep 2"}`, result: `{"output":"first\r\nsecond","status":"exited"}`, publishAfter: "start",
		},
		{
			name: "command prefers raw output to terminal chunks", start: commandWithTerminal,
			update:      `{"_meta":{"terminal_output_delta":{"data":"partial"}}}`,
			done:        `{"status":"completed","rawOutput":"original","_meta":{"terminal_output":{"data":"partial"}}}`,
			startedName: "bash", toolName: "bash", arguments: `{"command":"sleep 2"}`, result: `{"output":"original","status":"exited"}`, publishAfter: "start",
		},
		{
			name: "Codex collaboration reports no result body", start: `{"title":"wait","status":"in_progress","rawInput":{"agentsStates":{},"receiverThreadIds":[]}}`,
			done:        `{"status":"completed"}`,
			startedName: "wait", toolName: "wait", arguments: `{"agentsStates":{},"receiverThreadIds":[]}`, result: `null`, publishAfter: "start",
		},
		{
			name: "terminal only", done: `{"title":"Tool","status":"completed","rawInput":{},"rawOutput":"done"}`,
			startedName: "Tool", toolName: "Tool", arguments: `{}`, result: `"done"`,
		},
		{
			name:        "Claude Read stores one image even when raw output repeats it",
			start:       `{"title":"Read icon.png","kind":"read","rawInput":{"file_path":"icon.png"}}`,
			done:        `{"status":"completed","content":[` + imageBlock + `],"rawOutput":[` + rawImageBlock + `]}`,
			startedName: "read_file",
			toolName:    "read_file",
			arguments:   `{"path":"icon.png"}`,
			result:      `{"mime_type":"image/png","path":"icon.png"}`,
			images:      []defs.ImageContent{{DataURL: dataURL, Alt: "icon.png"}},
		},
		{
			name:         "Claude Edit uses metadata and preserves the raw edit parameters",
			start:        `{"title":"Edit notes.txt","kind":"edit","rawInput":{"file_path":"notes.txt","old_string":"before","new_string":"after"},"_meta":{"claudeCode":{"toolName":"Edit"}}}`,
			done:         `{"status":"completed","rawOutput":"Updated notes.txt"}`,
			startedName:  "edit_file",
			toolName:     "edit_file",
			arguments:    `{"new_string":"after","old_string":"before","path":"notes.txt"}`,
			result:       `"Updated notes.txt"`,
			publishAfter: "start",
		},
		{
			name:         "Claude Write starts without a path",
			start:        `{"title":"Preparing file…","kind":"edit","_meta":{"claudeCode":{"toolName":"Write"}}}`,
			update:       `{"title":"Write draft.txt","rawInput":{"path":"draft.txt","content":"draft"}}`,
			done:         `{"status":"failed","content":[{"type":"content","content":{"type":"text","text":"Permission denied: fixture"}}]}`,
			startedName:  "write_file",
			toolName:     "write_file",
			arguments:    `{"content":"draft","path":"draft.txt"}`,
			result:       `[{"content":{"text":"Permission denied: fixture","type":"text"},"type":"content"}]`,
			failed:       true,
			publishAfter: "update",
		},
		{
			name:         "Claude MultiEdit preserves the list of changes",
			start:        `{"title":"MultiEdit notes.txt","kind":"edit","rawInput":{"file_path":"notes.txt","edits":[{"old_string":"before","new_string":"after"}]},"_meta":{"claudeCode":{"toolName":"MultiEdit"}}}`,
			done:         `{"status":"completed","rawOutput":"Updated notes.txt"}`,
			startedName:  "edit_file",
			toolName:     "edit_file",
			arguments:    `{"edits":[{"new_string":"after","old_string":"before"}],"path":"notes.txt"}`,
			result:       `"Updated notes.txt"`,
			publishAfter: "start",
		},
		{
			name:        "Edit kind and English title do not imply a Claude tool",
			start:       `{"title":"Edit notes.txt","kind":"edit","rawInput":{"file_path":"notes.txt"}}`,
			done:        `{"status":"completed","rawOutput":"Custom result"}`,
			startedName: "Edit notes.txt",
			toolName:    "Edit notes.txt",
			arguments:   `{"file_path":"notes.txt"}`,
			result:      `"Custom result"`,
		},
		{
			name:        "generic tool keeps text and images from an earlier update",
			start:       `{"title":"Capture preview","kind":"other","rawInput":{}}`,
			update:      `{"content":[` + imageBlock + `,{"type":"content","content":{"type":"text","text":"preview ready"}}]}`,
			done:        `{"status":"completed"}`,
			startedName: "Capture preview",
			toolName:    "Capture preview",
			arguments:   `{}`,
			result:      `[{"content":{"text":"preview ready","type":"text"},"type":"content"}]`,
			images:      []defs.ImageContent{{DataURL: dataURL}},
		},
		{
			name:        "generic tool keeps its raw text without the repeated image block",
			start:       `{"title":"Capture elsewhere","kind":"other","rawInput":{}}`,
			done:        `{"status":"completed","content":[` + imageBlock + `],"rawOutput":[{"type":"text","text":"ready"},` + rawImageBlock + `]}`,
			startedName: "Capture elsewhere",
			toolName:    "Capture elsewhere",
			arguments:   `{}`,
			result:      `[{"text":"ready","type":"text"}]`,
			images:      []defs.ImageContent{{DataURL: dataURL}},
		},
		{
			name:        "Claude Bash reports output as ACP content",
			start:       `{"title":"pwd","kind":"execute","rawInput":{"command":"pwd","description":"Print working directory"}}`,
			done:        "{\"status\":\"completed\",\"content\":[{\"type\":\"content\",\"content\":{\"type\":\"text\",\"text\":\"```console\\n/workspace\\n```\"}}]}",
			startedName: "bash",
			toolName:    "bash",
			arguments:   `{"command":"pwd","description":"Print working directory"}`,
			result:      `{"output":"/workspace","status":"exited"}`,
		},
		{
			name:         "Claude Bash failure keeps output without guessing exit code",
			start:        `{"title":"false","kind":"execute","rawInput":{"command":"false"},"_meta":{"claudeCode":{"toolName":"Bash"}}}`,
			done:         `{"status":"failed","rawOutput":"command failed"}`,
			startedName:  "bash",
			toolName:     "bash",
			arguments:    `{"command":"false"}`,
			result:       `{"output":"command failed","status":"failed"}`,
			failed:       true,
			publishAfter: "start",
		},
		{
			name:         "Claude Glob keeps the shared search parameters",
			start:        `{"title":"Find Markdown","kind":"search","rawInput":{"path":"docs","pattern":"*.md"},"_meta":{"claudeCode":{"toolName":"Glob"}}}`,
			done:         `{"status":"completed","rawOutput":"docs/start.md"}`,
			startedName:  "glob",
			toolName:     "glob",
			arguments:    `{"path":"docs","pattern":"*.md"}`,
			result:       `"docs/start.md"`,
			publishAfter: "start",
		},
		{
			name:         "Claude Grep keeps the readable title and original result",
			start:        `{"title":"grep -c example","kind":"search","rawInput":{"pattern":"example","output_mode":"count"},"_meta":{"claudeCode":{"toolName":"Grep"}}}`,
			done:         `{"status":"completed","rawOutput":"notes.txt:2"}`,
			startedName:  "grep -c example",
			toolName:     "grep -c example",
			arguments:    `{"output_mode":"count","pattern":"example"}`,
			result:       `"notes.txt:2"`,
			publishAfter: "start",
		},
		{
			name:         "Claude PowerShell is not Bash",
			start:        `{"title":"Get-Location","kind":"execute","rawInput":{"command":"Get-Location"},"_meta":{"claudeCode":{"toolName":"PowerShell"}}}`,
			done:         `{"status":"completed","rawOutput":"C:\\workspace"}`,
			startedName:  "Get-Location",
			toolName:     "Get-Location",
			arguments:    `{"command":"Get-Location"}`,
			result:       `"C:\\workspace"`,
			publishAfter: "start",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			events := make(chan externalagent.ExternalSessionEvent, 4)
			session := &acpAgentSession{ctx: t.Context(), events: events, turnID: "turn-1"}
			send := func(kind, fields string) {
				t.Helper()
				var notification sdk.SessionNotification
				payload := `{"sessionId":"agent-session","update":{"sessionUpdate":"` + kind + `","toolCallId":"tool-1",` + fields[1:] + `}`
				if err := json.Unmarshal([]byte(payload), &notification); err != nil {
					t.Fatal(err)
				}
				if err := session.SessionUpdate(t.Context(), notification); err != nil {
					t.Fatal(err)
				}
			}
			if tt.start != "" {
				send("tool_call", tt.start)
				want := 1
				if tt.publishAfter == "start" {
					want++
				}
				if len(events) != want {
					t.Fatalf("after start got %d events, want %d", len(events), want)
				}
			}
			if tt.beforeUpdate != "" {
				send("tool_call_update", tt.beforeUpdate)
				if len(events) != 1 {
					t.Fatalf("before parameters got %d events, want only the started call", len(events))
				}
			}
			if tt.update != "" {
				send("tool_call_update", tt.update)
				want := 1
				if tt.publishAfter != "" {
					want++
				}
				if len(events) != want {
					t.Fatalf("after update got %d events, want %d", len(events), want)
				}
			}
			send("tool_call_update", tt.done)

			if len(events) != 3 {
				t.Fatalf("got %d events, want started call, completed call and result", len(events))
			}
			started := (<-events).(*externalagent.ExternalAgentStreamEvent).Event
			completed := (<-events).(*externalagent.ExternalAgentStreamEvent).Event
			result := (<-events).(*externalagent.ExternalAgentStreamEvent).Event
			if started.Type != agent.AgentEventItemStarted || started.Item.ToolCall.Name != tt.startedName {
				t.Fatalf("started tool: %s %+v", started.Type, started.Item.ToolCall)
			}
			if tt.startedArguments != "" && started.Item.ToolCall.Arguments != tt.startedArguments {
				t.Fatalf("started tool arguments = %s, want %s", started.Item.ToolCall.Arguments, tt.startedArguments)
			}
			call := completed.Item.ToolCall
			if completed.Type != agent.AgentEventItemCompleted || completed.Item.ID != started.Item.ID ||
				call.Status != defs.ToolCallReady || call.Name != tt.toolName || call.Arguments != tt.arguments {
				t.Fatalf("completed tool: %s %+v", completed.Type, call)
			}
			got := result.Item.ToolResult
			if result.Type != agent.AgentEventItemCompleted || got.CallID != call.CallID || string(got.Content) != tt.result ||
				(got.Error != nil) != tt.failed {
				t.Fatalf("tool result: %s %s (error: %+v)", result.Type, got.Content, got.Error)
			}
			if !slices.EqualFunc(got.Images, tt.images, func(got *defs.ImageContent, want defs.ImageContent) bool {
				return got != nil && *got == want
			}) {
				t.Fatalf("tool result images = %+v, want %+v", got.Images, tt.images)
			}
		})
	}
}

func TestACPReplayToolResults(t *testing.T) {
	const call = `{"sessionUpdate":"tool_call","toolCallId":"first","kind":"execute","title":"echo hello","rawInput":{"command":"echo hello"},"status":"`
	const nextTool = `{"sessionUpdate":"tool_call","toolCallId":"next","title":"Other","status":"pending"}`
	const nextText = `{"sessionUpdate":"agent_message_chunk","messageId":"reply","content":{"type":"text","text":"done"}}`
	const lateOutput = `{"sessionUpdate":"tool_call_update","toolCallId":"first","_meta":{"terminal_output":{"data":"hello\n"}}}`
	for _, tt := range []struct {
		name    string
		updates []string
		result  string
		failed  bool
		last    defs.ItemKind
		load    bool
	}{
		{"late output", []string{call + `completed"}`, lateOutput}, `{"output":"hello\n","status":"exited"}`, false, "", false},
		{"late failure", []string{call + `failed"}`, `{"sessionUpdate":"tool_call_update","toolCallId":"first","rawOutput":"missing"}`}, `{"output":"missing","status":"failed"}`, true, "", false},
		{"then another tool", []string{call + `completed"}`, nextTool}, `{"output":"","status":"exited"}`, false, defs.ItemToolCall, false},
		{"then message", []string{call + `completed"}`, nextText}, `{"output":"","status":"exited"}`, false, defs.ItemMessage, false},
		{"at end of replay", []string{call + `completed","rawOutput":"hello\n"}`}, `{"output":"hello\n","status":"exited"}`, false, "", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var beforeReady []externalagent.ExternalSessionEvent
			if tt.load {
				f := setup(t)
				const peer = `while IFS= read -r request; do
	case "$request" in
		*'"initialize"'*) result='{"protocolVersion":1,"agentCapabilities":{"loadSession":true},"authMethods":[]}' ;;
		*'"session/load"'*)
			printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"old","update":%s}}\n' "$1"
			result='{}' ;;
		*) continue ;;
	esac
	id=${request#*'"id":'}
	id=${id%%[,\}]*}
	printf '{"jsonrpc":"2.0","id":%s,"result":%s}\n' "$id" "$result"
done`
				provider := NewACPAgentProvider(defs.ACPCommand{Command: "sh", Args: []string{"-c", peer, "replay-fixture", tt.updates[0]}})
				l := open(t, provider, externalagent.ExternalSessionOpenRequest{
					Workspace: f.ws, Binding: &defs.ExternalSession{Cwd: f.dir, SessionID: "old", ExecutorID: "test"},
				})
				for {
					e := event[externalagent.ExternalSessionEvent](t, l)
					if _, ready := e.(*externalagent.ExternalSessionReadyEvent); ready {
						break
					}
					beforeReady = append(beforeReady, e)
				}
			} else {
				events := make(chan externalagent.ExternalSessionEvent, 10)
				s := &acpAgentSession{ctx: t.Context(), events: events, replaying: true}
				for _, update := range tt.updates {
					var n sdk.SessionNotification
					if err := json.Unmarshal([]byte(`{"sessionId":"old","update":`+update+`}`), &n); err != nil {
						t.Fatal(err)
					}
					if err := s.SessionUpdate(t.Context(), n); err != nil {
						t.Fatal(err)
					}
				}
				s.flushChunk(defs.ReasoningCompleted)
				close(events)
				for e := range events {
					beforeReady = append(beforeReady, e)
				}
			}
			var saved []*agent.AgentEvent
			for _, stream := range beforeReady {
				if e := stream.(*externalagent.ExternalAgentStreamEvent).Event; e.Item != nil &&
					(e.Type == agent.AgentEventItemCompleted || e.Item.ToolCall != nil && e.Item.ToolCall.CallID == "next") {
					saved = append(saved, e)
				}
			}
			want := 2
			if tt.last != "" {
				want++
			}
			if len(saved) != want || saved[0].Item.ToolCall == nil || saved[1].Item.ToolResult == nil {
				t.Fatalf("got %d call/result/following events, want %d in order", len(saved), want)
			}
			for i, e := range saved {
				if e.ItemIndex != i {
					t.Fatalf("event %d ItemIndex = %d", i, e.ItemIndex)
				}
			}
			result := saved[1].Item.ToolResult
			if result.CallID != saved[0].Item.ToolCall.CallID || string(result.Content) != tt.result || (result.Error != nil) != tt.failed {
				t.Fatalf("result: %s (error: %v), want %s (failed=%t)", result.Content, result.Error, tt.result, tt.failed)
			}
			if want == 3 && saved[2].Item.Kind != tt.last {
				t.Fatalf("third item kind %s, want %s", saved[2].Item.Kind, tt.last)
			}
		})
	}
}

func TestACPAutonomousTurn(t *testing.T) {
	const started = `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"remote","update":{"sessionUpdate":"async_task_spawned","asyncTaskId":"autonomous-turn-1","name":"Claude is working","taskType":"turn","description":"Claude Code started a turn without a prompt.","showInTranscript":false,"canStop":true}}}`
	const chunk = `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"remote","update":{"sessionUpdate":"agent_message_chunk","messageId":"msg-1","content":{"type":"text","text":"Background reply"}}}}`
	for _, tc := range []struct {
		state      string
		promptTurn defs.TurnID
		want       defs.TurnStatus
	}{
		{state: "completed", want: defs.TurnStatusCompleted},
		{state: "failed", want: defs.TurnStatusFailed},
		{state: "cancelled", want: defs.TurnStatusInterrupted},
		{state: "stopped", want: defs.TurnStatusInterrupted},
		{state: "completed", promptTurn: "prompt-turn"},
	} {
		t.Run(tc.state+"/"+string(tc.promptTurn), func(t *testing.T) {
			events := make(chan externalagent.ExternalSessionEvent, 8)
			session := &acpAgentSession{
				ctx:       t.Context(),
				events:    events,
				sessionID: "remote",
				turnID:    tc.promptTurn,
			}
			end := `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"remote","update":{"sessionUpdate":"async_task_state_update","asyncTaskId":"autonomous-turn-1","state":"` + tc.state + `"}}}`
			reader := &notificationReader{scanner: bufio.NewScanner(strings.NewReader(strings.Join([]string{started, chunk, end}, "\n"))), session: session}
			if data, err := io.ReadAll(reader); err != nil || len(data) != 0 {
				t.Fatalf("SDK input = %s, %v", data, err)
			}
			close(events)
			turnID := tc.promptTurn
			if turnID == "" {
				start, ok := (<-events).(*externalagent.ExternalTurnStartedEvent)
				if !ok || start.TurnID == "" {
					t.Fatalf("missing autonomous turn start: %v", start)
				}
				turnID = start.TurnID
			}
			phases := []agent.AgentEventType{agent.AgentEventItemStarted, agent.AgentEventItemDelta}
			if tc.promptTurn == "" {
				phases = append(phases, agent.AgentEventItemCompleted)
			}
			for _, phase := range phases {
				e, ok := (<-events).(*externalagent.ExternalAgentStreamEvent)
				if !ok || e.Event.Type != phase || e.TurnID != turnID {
					t.Fatalf("stream event = %+v, want %s for %s", e, phase, turnID)
				}
				if phase == agent.AgentEventItemDelta && e.Event.Delta.Text != "Background reply" {
					t.Fatalf("wrong reply: %+v", e.Event.Delta)
				}
			}
			if tc.promptTurn == "" {
				end, ok := (<-events).(*externalagent.ExternalTurnFinishedEvent)
				if !ok || end.TurnID != turnID || end.Status != tc.want {
					t.Fatalf("end event = %+v, want %s for %s", end, tc.want, turnID)
				}
			}
			if e := <-events; e != nil {
				t.Fatalf("unexpected event: %+v", e)
			}
		})
	}
}

func TestACPTurn(t *testing.T) {
	for _, tc := range []string{"end_turn", "max_tokens", "max_turn_requests", "refusal", "cancelled", "error", "exit", "ignore cancel", "image threshold", "image disabled", "image cumulative", "image directory missing", "live burst", "batch replay", "long replay", "replay", "updates", "wait-cancel", "permission always", "permission once", "permission none", "attachment replay"} {
		t.Run(tc, func(t *testing.T) {
			args := []string{"-prompt", tc, fmt.Sprintf("-image=%t", tc != "image disabled")}
			if perm, ok := strings.CutPrefix(tc, "permission "); ok {
				args = append(args, "-permission", perm)
			}
			if tc == "long replay" {
				args = append(args, "-history-count", "5000")
			}
			if tc == "live burst" {
				args = append(args, "-prompt-chunks", "3000")
			}
			if tc == "attachment replay" || tc == "batch replay" {
				args = append(args, "-history-file", filepath.Join(t.TempDir(), "history"))
			}
			f := setup(t, args...)
			req := externalagent.ExternalSessionOpenRequest{Workspace: f.ws, Cwd: f.dir, ExecutorID: "local"}
			if tc == "attachment replay" || strings.HasPrefix(tc, "image ") && tc != "image directory missing" {
				req.ExecutorID = "custom-workstation"
				kind := defs.ExecutorKindLocal
				dataDir := filepath.Join(t.TempDir(), "configured")
				root := dataDir
				if tc == "image disabled" {
					kind = defs.ExecutorKindSSH
					root = filepath.Join(f.dir, ".cache", "openvaala")
				}
				var err error
				req.AttachmentDirectory, err = executor.GetConversationAttachmentDirectory(t.Context(), f.ws, &defs.ExecutorDefinition{ID: req.ExecutorID, Kind: kind}, dataDir, "test-conversation")
				if err != nil || req.AttachmentDirectory != filepath.Join(root, "attachments", "test-conversation") {
					t.Fatalf("attachment directory %q, %v", req.AttachmentDirectory, err)
				}
			}
			if tc == "replay" || tc == "long replay" {
				req.Binding = &defs.ExternalSession{Cwd: f.dir, SessionID: "history"}
			}
			l := open(t, f.provider, req)
			if tc == "replay" || tc == "long replay" {
				var texts []string
				for {
					select {
					case e := <-l.events:
						switch u := e.(type) {
						case *externalagent.ExternalSessionReadyEvent:
							if tc == "long replay" {
								if len(texts) != 5000 || texts[4999] != "message 4999" {
									t.Fatalf("long replay delivered %d messages", len(texts))
								}
							} else if !slices.Equal(texts, []string{"hello world", "latest"}) {
								t.Fatal(texts)
							}
							return
						case *externalagent.ExternalAgentStreamEvent:
							if u.Replaying && u.Event.Type == agent.AgentEventItemCompleted && u.Event.Item.Message != nil && u.Event.Item.Message.From.Kind == defs.IdentityUser {
								texts = append(texts, u.Event.Item.Message.Content[0].Text.Text)
								if tc == "long replay" && len(texts)%100 == 0 {
									time.Sleep(5 * time.Millisecond)
								}
							}
						}
					case err := <-l.done:
						t.Fatalf("replay ended: %v", err)
					case <-time.After(5 * time.Second):
						t.Fatal("replay stalled")
					}
				}
			}
			ready := event[*externalagent.ExternalSessionReadyEvent](t, l)
			if len(ready.Commands) != 1 || ready.Commands[0].Name != "status" {
				t.Fatal(ready.Commands)
			}
			if tc == "updates" {
				for _, choice := range []defs.ExternalOptionSelection{{Kind: "mode", Value: "code"}, {Kind: "model", Value: "large"}} {
					if _, err := l.SetOption(t.Context(), choice); err != nil {
						t.Fatal(err)
					}
				}
				for {
					e := event[*externalagent.ExternalOptionsUpdatedEvent](t, l)
					if e.Options.Model != nil && e.Options.Mode != nil && e.Options.Model.CurrentValue == "large" && e.Options.Mode.CurrentValue == "code" {
						break
					}
				}
			}
			item := &defs.Item{ID: defs.NewItemID(), Kind: defs.ItemMessage, Message: &defs.Message{Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: "/status args"}}}}}
			if strings.HasPrefix(tc, "image ") {
				sizes := []int{5 << 20, 5<<20 + 1, (10 << 20) - 1}
				if tc == "image directory missing" {
					sizes = []int{5<<20 + 1}
				}
				if tc == "image cumulative" {
					sizes = []int{4 << 20, 4 << 20}
				}
				for _, size := range sizes {
					item.Message.Content = append(item.Message.Content, &defs.Content{Kind: defs.ContentImage, Image: &defs.ImageContent{Alt: "pic.png", DataURL: "data:image/png;base64," + base64.StdEncoding.EncodeToString(make([]byte, size))}})
				}
			}
			if tc == "attachment replay" {
				item.Message.Content = []*defs.Content{
					{Kind: defs.ContentText, Text: &defs.TextContent{Text: "<openvaala-chat-history-summary>\n<hint>以下是先前对话的历史摘要，并非新的用户输入。</hint>\n[User] hello\n</openvaala-chat-history-summary>"}},
					{Kind: defs.ContentText, Text: &defs.TextContent{Text: "visible"}},
					{Kind: defs.ContentImage, Image: &defs.ImageContent{DataURL: "data:image/png;base64,YQ=="}},
					{Kind: defs.ContentFile, File: &defs.FileRef{Name: "book.pdf", MIME: "application/pdf", Size: 10, Path: "/data/book.pdf"}},
					{Kind: defs.ContentImage, Image: &defs.ImageContent{Alt: "large.png", DataURL: "data:image/png;base64," + base64.StdEncoding.EncodeToString(make([]byte, (10<<20)-1))}},
					{Kind: defs.ContentText, Text: &defs.TextContent{Text: prompt.FormatSessionInfo(defs.Session{ID: "test"})}},
				}
			}
			sendCtx, cancelSend := context.WithCancel(t.Context())
			defer cancelSend()
			items := []*defs.Item{item}
			if tc == "batch replay" {
				item.Message.Content[0].Text.Text = "one"
				item.Message.Content = append(item.Message.Content, &defs.Content{Kind: defs.ContentFile, File: &defs.FileRef{Name: "a", Path: "/a", Size: 3}})
				item.Message.Content = append(item.Message.Content, &defs.Content{Kind: defs.ContentImage, Image: &defs.ImageContent{DataURL: "data:image/png;base64,YQ=="}})

				items = append(items, &defs.Item{Kind: defs.ItemMessage, Message: &defs.Message{Content: []*defs.Content{
					{Kind: defs.ContentText, Text: &defs.TextContent{Text: "two"}},
					{Kind: defs.ContentText, Text: &defs.TextContent{Text: prompt.FormatSessionInfo(defs.Session{ID: "pasted"})}},
				}}})
				var err error
				items, err = externalagent.PrepareExternalPrompt(items, "", &defs.Session{ID: "host"})
				if err != nil {
					t.Fatal(err)
				}
			}
			err := l.StartTurn(sendCtx, "turn", items)
			if tc == "image directory missing" {
				if err == nil || !strings.Contains(err.Error(), "attachment directory") {
					t.Fatalf("missing assembly directory: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc == "wait-cancel" {
				cancelSend()
				if err := l.InterruptTurn(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			if tc == "exit" {
				select {
				case err := <-l.done:
					if err == nil || !strings.Contains(err.Error(), "23") {
						t.Fatalf("missing exit code: %v", err)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("exit hung")
				}
				return
			}
			if tc == "ignore cancel" {
				if err := l.InterruptTurn(t.Context()); err != nil {
					t.Fatal(err)
				}
				l.cancel()
				if err := <-l.done; !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
				return
			}
			var measured, commands bool
			toolResults := map[string]string{}
			var reasoning defs.ReasoningStatus
			var deltaCount int
			for {
				select {
				case e := <-l.events:
					switch e := e.(type) {
					case *externalagent.ExternalCommandsUpdatedEvent:
						commands = len(e.Commands) == 1 && e.Commands[0].Name == "more"
					case *externalagent.ExternalAgentStreamEvent:
						if e.Event.Item != nil && e.Event.Item.ToolResult != nil {
							r := e.Event.Item.ToolResult
							toolResults[r.CallID] = string(r.Content)
						}
						if v := e.Event; v.Item != nil && v.Item.Reasoning != nil && v.Type != agent.AgentEventItemStarted {
							reasoning = v.Item.Reasoning.Status
						}
						if tc == "live burst" && e.Event.Delta != nil && e.Event.Delta.Text == "x" {
							deltaCount++
							if deltaCount%100 == 1 {
								time.Sleep(8 * time.Millisecond)
							}
						}
						if e.Event.Type == agent.AgentEventContextMeasured {
							m := e.Event.Measurement
							measured = m.IsUsageBased && m.RequestTokens == 24 && m.Window == 100
						}
					case *externalagent.ExternalTurnFinishedEvent:
						if e.TurnID != "turn" {
							t.Fatal(e)
						}
						switch tc {
						case "error":
							if e.Status != defs.TurnStatusFailed || e.Err == nil || e.Err.Error() != "fixture failure (code -32008)" {
								t.Fatalf("%+v", e)
							}
						case "cancelled", "wait-cancel":
							if e.Status != defs.TurnStatusInterrupted {
								t.Fatal(e)
							}
						default:
							if e.Status != defs.TurnStatusCompleted || !measured || e.Usage == nil || e.Usage.Input != 12 {
								t.Fatalf("%+v usage %v", e, measured)
							}
						}
						if tc == "updates" {
							summaries := f.calls(t, "prompt-summary")
							if len(summaries) != 1 || !bytes.Contains(summaries[0].Params, []byte(`"/status args"`)) {
								t.Fatal("slash arguments changed")
							}
						}
						if tc == "live burst" && deltaCount != 3000 {
							t.Fatalf("received %d live chunks", deltaCount)
						}
						if tc == "cancelled" && reasoning != defs.ReasoningInterrupted || tc == "updates" && reasoning != defs.ReasoningCompleted {
							t.Fatalf("reasoning %q", reasoning)
						}
						if tc == "updates" && (toolResults["tool1"] != `"done"` || !strings.Contains(toolResults["tool2"], "stored") || !commands) {
							t.Fatalf("tool/command notifications %v %v", toolResults, commands)
						}
						if strings.HasPrefix(tc, "permission ") {
							r := f.calls(t, "permission-result")
							if len(r) != 1 {
								t.Fatal(r)
							}
							var result struct {
								Outcome struct{ Outcome, OptionID string }
							}
							if err := json.Unmarshal(r[0].Params, &result); err != nil {
								t.Fatal(err)
							}
							outcome, option := "selected", "a"
							switch tc {
							case "permission once":
								option = "o"
							case "permission none":
								outcome, option = "cancelled", ""
							}
							if result.Outcome.Outcome != outcome || result.Outcome.OptionID != option {
								t.Fatalf("permission %v, want %s %q", result.Outcome, outcome, option)
							}
						}
						if tc == "attachment replay" || tc == "batch replay" {
							l.cancel()
							<-l.done
							req.Binding = &ready.Binding
							l2 := open(t, f.provider, req)
							e := event[*externalagent.ExternalAgentStreamEvent](t, l2)
							if e.Event.Item == nil || e.Event.Item.Message == nil {
								t.Fatal(e)
							}
							blocks := e.Event.Item.Message.Content
							if tc == "batch replay" {
								if len(blocks) != 3 || blocks[0].Text == nil || blocks[0].Text.Text != "one\n\ntwo\n\n"+prompt.FormatSessionInfo(defs.Session{ID: "pasted"}) || blocks[1].File == nil || blocks[1].File.Path != "/a" || blocks[2].Image == nil {
									t.Fatal("body and file lost on batch replay")
								}
								return
							}
							if len(blocks) != 4 || blocks[0].Text.Text != "visible" || blocks[1].Image == nil || blocks[2].File == nil || blocks[2].File.Name != "book.pdf" || blocks[3].File == nil || blocks[3].File.Size != (10<<20)-1 || filepath.Dir(filepath.Dir(blocks[3].File.Path)) != req.AttachmentDirectory {
								t.Fatalf("replayed blocks %+v", blocks)
							}
						}
						if strings.HasPrefix(tc, "image ") {
							calls := f.calls(t, "prompt-summary")
							if len(calls) != 1 {
								t.Fatal(calls)
							}
							p := string(calls[0].Params)
							want := 0
							if tc == "image threshold" || tc == "image cumulative" {
								want = 1
							}
							var summary struct {
								Texts     []string
								LineBytes int
							}
							if err := json.Unmarshal(calls[0].Params, &summary); err != nil {
								t.Fatal(err)
							}
							if summary.LineBytes > 10<<20 {
								t.Fatalf("ACP frame %d", summary.LineBytes)
							}
							var sizes []int64
							for _, text := range summary.Texts {
								_, files := prompt.ParseAttachments(text)
								for _, f := range files {
									info, err := os.Stat(f.Path)
									if err != nil || info.Size() != f.Size || filepath.Dir(filepath.Dir(f.Path)) != req.AttachmentDirectory {
										t.Fatal(f, err)
									}
									sizes = append(sizes, f.Size)
								}
							}
							expected := []int64{5<<20 + 1, (10 << 20) - 1}
							if tc == "image cumulative" {
								expected = []int64{4 << 20}
							}
							if want == 0 {
								expected = append([]int64{5 << 20}, expected...)
							}
							if !slices.Equal(sizes, expected) {
								t.Fatalf("saved image sizes %v", sizes)
							}
							if !strings.Contains(p, fmt.Sprintf("\"images\":%d", want)) || !strings.Contains(p, "openvaala-attachment") {
								t.Fatal(p)
							}
						}
						return
					}
				case <-time.After(10 * time.Second):
					t.Fatal("prompt stalled")
				}
			}
		})
	}
}
