package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/storage"
	worldpeer "github.com/VaalaCat/openvaala/pkg/world/peer"
	"github.com/VaalaCat/openvaala/pkg/worldprotocol"
)

// TestSessionLogsTrailingReasoning 检查日志过滤及一条推理正好落在页首时的输出。
func TestSessionLogsTrailingReasoning(t *testing.T) {
	for _, tc := range []struct {
		name           string
		change         func(reply, reasoning *defs.Item)
		reasoningFirst bool
		splitPage      bool
		want           string
	}{
		{name: "trailing signature", want: "1 message answer\n"},
		{name: "split page", splitPage: true, want: "next_cursor=2\n"},
		{name: "GPT first", reasoningFirst: true, want: "1 reasoning \n2 message answer\n"},
		{name: "no encrypted payload", change: func(_, r *defs.Item) { r.Reasoning.Encrypted = " " }, want: "1 message answer\n2 reasoning \n"},
		{name: "whitespace", change: func(_, r *defs.Item) { r.Reasoning.Summary, r.Reasoning.Content = []string{" ", "\t"}, []string{"\n"} }, want: "1 message answer\n"},
		{name: "summary", change: func(_, r *defs.Item) { r.Reasoning.Summary = []string{" thought "} }, want: "1 message answer\n2 reasoning \n"},
		{name: "content", change: func(_, r *defs.Item) { r.Reasoning.Content = []string{" thought "} }, want: "1 message answer\n2 reasoning \n"},
		{name: "different call", change: func(_, r *defs.Item) { r.ModelCallID = "another" }, want: "1 message answer\n2 reasoning \n"},
		{name: "no call", change: func(_, r *defs.Item) { r.ModelCallID = "" }, want: "1 message answer\n2 reasoning \n"},
		{name: "different turn", change: func(_, r *defs.Item) { r.TurnID = "another" }, want: "1 message answer\n2 reasoning \n"},
		{name: "user message", change: func(m, _ *defs.Item) { m.Message.From.Kind = defs.IdentityUser }, want: "1 message answer\n2 reasoning \n"},
		{name: "in progress", change: func(_, r *defs.Item) { r.Reasoning.Status = "" }, want: "1 message answer\n2 reasoning \n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reply, reasoning := newSessionLogReplyAndReasoning()
			if tc.change != nil {
				tc.change(reply, reasoning)
			}
			items := []runtimeprotocol.LoggedItem{{Ordinal: 1, Item: reply}, {Ordinal: 2, Item: reasoning}}
			if tc.reasoningFirst {
				items[0].Item, items[1].Item = items[1].Item, items[0].Item
			}
			client := &sessionLogClient{items: items, pageSize: 2}
			if tc.splitPage {
				client.pageSize = 1
			}
			var output bytes.Buffer
			if err := printSessionLogs(t.Context(), client, &output, runtimeConnection{}, runtimeprotocol.SessionParams{}, 0, 0); err != nil || output.String() != tc.want {
				t.Fatalf("output = %q, want %q; err = %v", output.String(), tc.want, err)
			}
		})
	}
}

// TestAttachSessionTrailingReasoning 检查翻页和实时批次都沿用之前的回复记录。
func TestAttachSessionTrailingReasoning(t *testing.T) {
	for _, tc := range []struct {
		name          string
		snapshotItems int
	}{
		{name: "different history pages", snapshotItems: 2},
		{name: "history to live batch", snapshotItems: 1},
		{name: "different live batches", snapshotItems: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reply, reasoning := newSessionLogReplyAndReasoning()
			items := []runtimeprotocol.LoggedItem{{Ordinal: 1, Item: reply}, {Ordinal: 2, Item: reasoning}}
			events := make(chan runtimeclient.ClientEvent, 3)
			for _, row := range items[tc.snapshotItems:] {
				events <- &runtimeclient.ItemsSaved{SessionID: "session", Items: []runtimeprotocol.LoggedItem{row}}
			}
			events <- &runtimeclient.SessionSubscriptionClosed{SessionID: "session", Reason: "test finished"}
			client := &sessionLogClient{items: items[:tc.snapshotItems], pageSize: 1, events: events}
			var output bytes.Buffer
			err := attachSession(t.Context(), client, &output, runtimeConnection{}, "", runtimeprotocol.SessionParams{SessionID: "session"})
			if err == nil || err.Error() != "session subscription closed: test finished" || output.String() != "1 message answer\n" {
				t.Fatalf("output = %q, err = %v", output.String(), err)
			}
		})
	}
}

func newSessionLogReplyAndReasoning() (*defs.Item, *defs.Item) {
	reply := &defs.Item{Kind: defs.ItemMessage, TurnID: "turn", ModelCallID: "call",
		Message: &defs.Message{From: &defs.Address{Kind: defs.IdentityAgent}, Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: "answer"}}}}}
	reasoning := &defs.Item{Kind: defs.ItemReasoning, TurnID: "turn", ModelCallID: "call",
		Reasoning: &defs.Reasoning{Status: defs.ReasoningCompleted, Encrypted: "signature"}}
	return reply, reasoning
}

type sessionLogClient struct {
	runtimeclient.Client
	items    []runtimeprotocol.LoggedItem
	pageSize int
	events   <-chan runtimeclient.ClientEvent
}

func (c *sessionLogClient) Events() <-chan runtimeclient.ClientEvent { return c.events }

func (c *sessionLogClient) SubscribeSession(context.Context, *runtimeprotocol.SessionParams) (runtimeprotocol.SubscribeSessionResult, error) {
	return runtimeprotocol.SubscribeSessionResult{LastSavedOrdinal: storage.Ordinal(len(c.items))}, nil
}

func (c *sessionLogClient) ListItems(_ context.Context, request *runtimeclient.ListItemsRequest) (runtimeclient.ListItemsResult, error) {
	var result runtimeclient.ListItemsResult
	desc := request.Order == storage.DirectionDesc
	for index := range c.items {
		if desc {
			index = len(c.items) - index - 1
		}
		row := c.items[index]
		if request.Cursor != 0 && ((desc && row.Ordinal >= request.Cursor) || (!desc && row.Ordinal <= request.Cursor)) {
			continue
		}
		if len(result.Items) >= c.pageSize {
			result.NextCursor = result.Items[len(result.Items)-1].Ordinal
			break
		}
		result.Items = append(result.Items, row)
	}
	return result, nil
}

func TestSessionMissingSourceHints(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"wait", []string{"wait"}, `session wait requires a source session or <session-id>; set OPENVAALA_SESSION_ID or pass a session id from "openvaala session ls"`},
		{"spawn with fork", []string{"spawn", "task", "--fork-turns=all"}, "--fork-turns and --notify-on-finish require OPENVAALA_SESSION_ID (a source session); omit them to start a standalone conversation"},
		{"spawn with notification setting", []string{"spawn", "task", "--notify-on-finish=false"}, "--fork-turns and --notify-on-finish require OPENVAALA_SESSION_ID (a source session); omit them to start a standalone conversation"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			t.Setenv("OPENVAALA_SESSION_ID", "")
			t.Setenv("OPENVAALA_URL", newCLICommandRPCServer(t, "", nil, nil))
			if _, err := runCLI(t, "", append([]string{"session"}, tc.args...)...); err == nil || err.Error() != tc.want {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestFinishSubmittedInput(t *testing.T) {
	for _, tc := range []struct {
		name          string
		savedAfter    int
		wantSubscribe bool
		events        []runtimeclient.ClientEvent
	}{
		{name: "already completed", savedAfter: 1},
		{name: "completed while subscribing", savedAfter: 2, wantSubscribe: true},
		{name: "ignore adjacent input", savedAfter: 3, wantSubscribe: true, events: []runtimeclient.ClientEvent{
			&runtimeclient.TurnFinished{SessionID: "session", TurnID: "other", Status: defs.TurnStatusCompleted, InputItemIDs: []defs.ItemID{"other"}},
			&runtimeclient.TurnFinished{SessionID: "session", TurnID: "mine", Status: defs.TurnStatusCompleted, InputItemIDs: []defs.ItemID{"input"}},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			events := make(chan runtimeclient.ClientEvent, len(tc.events))
			for _, event := range tc.events {
				events <- event
			}
			close(events)
			client := &submittedInputClient{savedAfter: tc.savedAfter, events: events}
			var output bytes.Buffer
			err := finishSubmittedInput(t.Context(), client, &output, runtimeprotocol.SessionParams{ConversationID: "chat", SessionID: "session"}, "input", false)
			if err != nil || output.String() != "my final answer\n" || client.subscribed != tc.wantSubscribe {
				t.Fatalf("output=%q, subscribed=%t, err=%v", output.String(), client.subscribed, err)
			}
		})
	}
}

type submittedInputClient struct {
	runtimeclient.Client
	scans, savedAfter int
	subscribed        bool
	events            chan runtimeclient.ClientEvent
}

func (c *submittedInputClient) Events() <-chan runtimeclient.ClientEvent { return c.events }

func (c *submittedInputClient) SubscribeSession(context.Context, *runtimeprotocol.SessionParams) (runtimeprotocol.SubscribeSessionResult, error) {
	c.subscribed = true
	return runtimeprotocol.SubscribeSessionResult{LastSavedOrdinal: 4}, nil
}

func (c *submittedInputClient) ListItems(_ context.Context, request *runtimeclient.ListItemsRequest) (runtimeclient.ListItemsResult, error) {
	if request.Order == "desc" {
		c.scans++
		if c.scans >= c.savedAfter {
			return runtimeclient.ListItemsResult{Items: []runtimeprotocol.LoggedItem{{Ordinal: 1, Item: &defs.Item{ID: "input", TurnID: "mine"}}}}, nil
		}
		return runtimeclient.ListItemsResult{}, nil
	}
	message := func(turn defs.TurnID, model defs.ModelCallID, text string) *defs.Item {
		return &defs.Item{TurnID: turn, ModelCallID: model, Message: &defs.Message{From: &defs.Address{Kind: defs.IdentityAgent}, Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: text}}}}}
	}
	return runtimeclient.ListItemsResult{Items: []runtimeprotocol.LoggedItem{
		{Ordinal: 2, Item: message("mine", "draft", "early answer")},
		{Ordinal: 3, Item: message("mine", "final", "my final answer")},
		{Ordinal: 4, Item: message("other", "other", "adjacent answer")},
	}}, nil
}

func (c *submittedInputClient) GetTurns(_ context.Context, request *runtimeclient.GetTurnsRequest) ([]defs.Turn, error) {
	turn := defs.Turn{ID: request.TurnIDs[0], Status: defs.TurnStatusCompleted, FinalModelCallID: "final", ItemsRange: defs.TurnItemRange{FirstOrdinal: 1, LastOrdinal: 3}}
	return []defs.Turn{turn}, nil
}

func TestWorldSessionPageURL(t *testing.T) {
	link, err := worldpeer.FormatRemoteAccessURL("https://page.test", worldpeer.RemoteAccessTarget{
		Node: "b", Domain: "home.test", PublicKey: make([]byte, 32), Entries: worldprotocol.PeerEntries{Relays: []string{"https://relay.test"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, url, want string }{
		{"world", link, strings.Replace(link, "/web/v1/", "/web/v1/s/server/c/chat/sessions/session", 1)},
		{"websocket", "wss://serve.test/api/v1/openvaala", "https://serve.test/web/v1/s/server/c/chat/sessions/session"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := getSessionPageURL(runtimeConnection{URL: tc.url, Token: "secret"}, "server", runtimeprotocol.SessionParams{ConversationID: "chat", SessionID: "session"})
			if err != nil || got != tc.want {
				t.Fatalf("session page = %q, want %q: %v", got, tc.want, err)
			}
		})
	}
}
