package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/VaalaCat/openvaala/pkg/defs"
)

// TestEncryptedReasoningRejectedRecovery 验证上游拒收后的重发、日志和下一轮历史。
func TestEncryptedReasoningRejectedRecovery(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, rejection string
		fails           bool
	}{
		{"http", "http", false}, {"stream error", "error", false}, {"stream failed", "response.failed", false},
		{"http rejected twice", "http", true}, {"stream rejected twice", "error", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// 1. 启动真实服务，将模型请求和响应逐次交给测试控制。
			type modelRequest struct {
				input []json.RawMessage
				reply chan string
			}
			requests := make(chan modelRequest)
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					Input []json.RawMessage `json:"input"`
				}
				if r.URL.Path != "/responses" || json.NewDecoder(r.Body).Decode(&req) != nil {
					http.Error(w, "unexpected request", 400)
					return
				}
				request := modelRequest{req.Input, make(chan string, 1)}
				select {
				case requests <- request:
				case <-r.Context().Done():
					return
				}
				select {
				case reply := <-request.reply:
					if reply == "http" {
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(http.StatusBadRequest)
						fmt.Fprint(w, `{"error":{"code":"invalid_encrypted_content"}}`)
						return
					}
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, reply)
				case <-r.Context().Done():
				}
			}))
			defer model.Close()
			next := func() modelRequest {
				t.Helper()
				select {
				case req := <-requests:
					return req
				case <-time.After(e2eTimeout):
					t.Fatal("timed out waiting for Responses request")
					return modelRequest{}
				}
			}
			f := &conversationManagementFixture{binary: buildOpenVaala(t), config: writeE2EConfig(t, model.URL)}
			providerPath := filepath.Join(filepath.Dir(f.config), "models", "local.yaml")
			provider, err := os.ReadFile(providerPath)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(providerPath, []byte(strings.Replace(string(provider), "openai_chat", "openai_responses", 1)), 0600); err != nil {
				t.Fatal(err)
			}
			f.startServe(t)
			observer := f.openNewConversation(t)
			conv, session := observer.conversation.ID, observer.conversation.RootSessionID

			// 2. 提交旧思考块和一次工具调用，拒收后确认重发只丢旧思考块。
			observer.startTurn(t, "start-recovery")
			next().reply <- encryptedReasoningResponse("old", "old-ciphertext", "first-call")
			rejected := next()
			for _, text := range []string{"start-recovery", "reply-old", "first-call", "tool-result"} {
				if !slices.ContainsFunc(rejected.input, func(item json.RawMessage) bool { return strings.Contains(string(item), text) }) {
					t.Fatalf("rejected input lacks %q: %s", text, rejected.input)
				}
			}
			ciphertexts := func(input []json.RawMessage) []string {
				var got []string
				for _, raw := range input {
					var item struct {
						Type       string `json:"type"`
						Ciphertext string `json:"encrypted_content"`
					}
					if err := json.Unmarshal(raw, &item); err != nil {
						t.Fatal(err)
					}
					if item.Type == "reasoning" {
						got = append(got, item.Ciphertext)
					}
				}
				return got
			}
			if got := ciphertexts(rejected.input); !slices.Equal(got, []string{"old-ciphertext"}) {
				t.Fatalf("rejected input ciphertexts = %v, input = %s", got, rejected.input)
			}
			var rejection string
			switch tt.rejection {
			case "http":
				rejection = "http"
			case "error":
				rejection = "event: error\ndata: {\"type\":\"error\",\"code\":\"invalid_encrypted_content\",\"message\":\"request rejected\"}\n\n"
			case "response.failed":
				rejection = "event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\",\"error\":{\"code\":\"invalid_encrypted_content\",\"message\":\"request rejected\"}}}\n\n"
			}
			rejected.reply <- rejection
			retry := next()
			kept := slices.DeleteFunc(slices.Clone(rejected.input), func(item json.RawMessage) bool { return strings.Contains(string(item), `"type":"reasoning"`) })
			if !reflect.DeepEqual(retry.input, kept) {
				t.Fatalf("retried input differs: got %s, want %s", retry.input, kept)
			}
			var marked bool
			for _, logged := range f.listItems(t, conv, session) {
				marked = marked || logged.Item.Kind == defs.ItemEncryptedReasoningRejected
			}
			if !marked {
				t.Fatal("retry started before the reset marker was persisted")
			}

			// 3. 连续拒收正常失败；恢复成功只发送标记之后的新思考块。
			status := defs.TurnStatusCompleted
			if tt.fails {
				retry.reply <- rejection
				status = defs.TurnStatusFailed
			} else {
				retry.reply <- encryptedReasoningResponse("new", "new-ciphertext", "second-call")
				after := next()
				if got := ciphertexts(after.input); !slices.Equal(got, []string{"new-ciphertext"}) {
					t.Fatalf("same-turn ciphertexts = %v", got)
				}
				after.reply <- encryptedReasoningResponse("done", "", "")
			}
			turnID := readTurnFinished(t, observer, status)
			var errors, markers, firstResults, reasoning int
			for _, logged := range f.listItems(t, conv, session) {
				item := logged.Item
				if item.TurnID != turnID {
					continue
				}
				switch item.Kind {
				case defs.ItemModelError:
					errors++
				case defs.ItemEncryptedReasoningRejected:
					markers++
					if errors != 1 || item.ModelCallID != "" {
						t.Fatalf("marker did not follow first error: %+v", item)
					}
				case defs.ItemReasoning:
					reasoning++
				case defs.ItemToolResult:
					if item.ToolResult.CallID == "first-call" {
						firstResults++
					}
				}
			}
			if tt.fails {
				if errors != 2 || markers != 1 || firstResults != 1 || reasoning != 1 {
					t.Fatalf("failed turn: errors=%d markers=%d first tool results=%d reasoning=%d", errors, markers, firstResults, reasoning)
				}
				select {
				case request := <-requests:
					t.Fatalf("unexpected third attempt: %s", request.input)
				default:
				}
				return
			}
			if errors != 1 || markers != 1 || firstResults != 1 || reasoning != 2 {
				t.Fatalf("completed turn: errors=%d markers=%d first tool results=%d reasoning=%d", errors, markers, firstResults, reasoning)
			}
			if tt.rejection == "http" {
				observer.stop()
				f.stopServe(t)
				f.startServe(t)
				observer = openRuntimeObserver(t, f.config, conv)
				observer.startTurn(t, "after-restart")
				after := next()
				if got := ciphertexts(after.input); !slices.Equal(got, []string{"new-ciphertext"}) {
					t.Fatalf("next-turn ciphertexts after restart = %v", got)
				}
				after.reply <- encryptedReasoningResponse("restart", "", "")
				readTurnFinished(t, observer, defs.TurnStatusCompleted)
			}
		})
	}
}

// encryptedReasoningResponse 组装 Responses SSE 完成帧和可选的思考、工具调用。
func encryptedReasoningResponse(id, ciphertext, callID string) string {
	// 1. 发送完整的输出项，再发送完成帧。
	outputItem := func(item string) string {
		return "event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"item\":" + item + "}\n\n"
	}
	var stream strings.Builder
	if ciphertext != "" {
		stream.WriteString(outputItem(fmt.Sprintf(`{"type":"reasoning","id":%q,"status":"completed","summary":[{"type":"summary_text","text":"thinking"}],"encrypted_content":%q}`, "rs_"+id, ciphertext)))
	}
	fmt.Fprintf(&stream, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"item_id\":%q,\"delta\":%q}\n\n", "msg_"+id, "reply-"+id)
	if callID != "" {
		stream.WriteString(outputItem(fmt.Sprintf(`{"type":"function_call","id":%q,"call_id":%q,"status":"completed","name":"bash","arguments":%q}`, "fc_"+id, callID, `{"command":"printf tool-result"}`)))
	}
	fmt.Fprintf(&stream, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":%q,\"status\":\"completed\",\"output\":[]}}\n\n", "resp_"+id)
	return stream.String()
}
