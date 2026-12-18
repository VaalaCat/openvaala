package runtimeserver_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/coder/websocket"
)

// TestBrowserRPC 检查同会话不同连接间的隔离、消息顺序和接入收尾。
func TestBrowserRPC(t *testing.T) {
	// 1. 每个场景使用真实 RPC 连接、临时 CLI 和回环串流。
	for _, scenario := range []string{"isolation", "pick", "slow_pick", "detach", "disconnect", "stream_failure", "encoded_limit", "tabs", "control_close"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			peers := make(chan *websocket.Conn, 2)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				peer, err := websocket.Accept(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				peers <- peer
			}))
			defer upstream.Close()
			port := strings.TrimPrefix(upstream.URL, "http://127.0.0.1:")
			dir := t.TempDir()
			script := fmt.Sprintf(`#!/bin/bash
if [[ $1 == session ]]; then echo '{"data":{"sessions":["shared"]}}';
elif [[ $3 == eval ]]; then
  dir=${0%%/*}
  if [[ -e $dir/slow ]]; then echo started >"$dir/started"; exec /bin/sleep 30; fi
  if [[ -e $dir/fail ]]; then echo 'secret' >&2; exit 1; fi
  echo '{"data":{"result":{"url":"https://example.org/","selector":"button","viewport_width":800,"viewport_height":600,"text":"Send"}}}'
elif [[ $3 == tab ]]; then echo "$@" >>"${0%%/*}/tabs";
elif [[ $3 == close ]]; then echo "$2" >>"${0%%/*}/close";
else echo '{"data":{"enabled":true,"port":%s}}'; fi`, port)
			if err := os.WriteFile(filepath.Join(dir, "agent-browser"), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			h := startTestServer(t)
			first := h.dial(t)
			first.initialize(t)
			var result runtimeprotocol.ConversationResult
			first.callResult(t, "conversation/create", runtimeprotocol.CreateConversationParams{AgentName: "assistant", Environment: []string{"PATH=" + dir}}, &result)
			id := result.Conversation.ID
			params := runtime.AttachBrowserParams{ConversationID: id, SessionName: "shared"}
			next := func(client *testClient, method string) clientMessage {
				t.Helper()
				select {
				case message := <-client.notifications:
					if message.Method != method {
						t.Fatalf("notification=%s, want %s", message.Method, method)
					}
					return message
				case <-ctx.Done():
					t.Fatal(ctx.Err())
					return clientMessage{}
				}
			}
			readFrame := func(client *testClient, streamID uint32, seq uint64) clientMessage {
				t.Helper()
				event := next(client, "")
				frame, err := runtimeprotocol.DecodeMuxFrame(event.binary)
				if err != nil || frame.StreamID != streamID {
					t.Fatalf("mux header: stream %d, want %d: %v", frame.StreamID, streamID, err)
				}
				meta, jpeg, err := runtimeprotocol.DecodeBrowserFrame(frame.Payload)
				if err != nil || meta.Seq != seq || string(jpeg) != "\xff\xd8\xff\xd9" {
					t.Fatalf("frame: seq %d, want %d: %v", meta.Seq, seq, err)
				}
				return event
			}
			write := func(peer *websocket.Conn, text string) {
				t.Helper()
				if err := peer.Write(ctx, websocket.MessageText, []byte(text)); err != nil {
					t.Fatal(err)
				}
			}
			writeFrame := func(peer *websocket.Conn, seq int) {
				write(peer, fmt.Sprintf(`{"type":"frame","seq":%d,"metadata":{},"data":"/9j/2Q=="}`, seq))
			}
			attach := func(client *testClient, streamID uint32) (string, *websocket.Conn) {
				t.Helper()
				client.nextID++
				request, err := json.Marshal(map[string]any{"id": client.nextID, "method": "browser/attach", "params": params})
				if err != nil {
					t.Fatal(err)
				}
				client.sendRaw(t, string(request))
				var peer *websocket.Conn
				select {
				case peer = <-peers:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				t.Cleanup(func() { _ = peer.CloseNow() })
				if _, config, err := peer.Read(ctx); err != nil || !strings.Contains(string(config), `"type":"config"`) {
					t.Fatalf("config=%s, %v", config, err)
				}
				writeFrame(peer, 1)
				response := client.nextResponse(t)
				var attached runtimeprotocol.BrowserAttachResult
				if err := json.Unmarshal(response.Result, &attached); err != nil || attached.AttachmentID == "" || attached.StreamID != streamID || strings.Contains(string(response.Result), `"port"`) {
					t.Fatalf("attach response: %s (%v)", response.Result, err)
				}
				if readFrame(client, streamID, 1).sequence <= response.sequence {
					t.Fatal("first frame arrived before attach response")
				}
				return attached.AttachmentID, peer
			}
			// 2. 检查公开列表和接入标识，模拟不同的退出路径。
			list := runtime.ListBrowserSessionsParams{ConversationID: id}
			response := first.callResult(t, "browser/list", list, nil)
			if strings.Contains(string(response.Result), `"port"`) || !strings.Contains(string(response.Result), `"shared"`) {
				t.Fatalf("list=%s", response.Result)
			}
			firstID, peer := attach(first, 1)
			detach := runtimeprotocol.BrowserDetachParams{AttachmentID: firstID}
			switch scenario {
			case "pick", "slow_pick":
				// 3. 只有本连接能在有效接入上拾取，执行期间仍能收发画面。
				pick := runtimeprotocol.BrowserPickParams{AttachmentID: firstID, X: 12, Y: 34}
				second := h.dial(t)
				second.initialize(t)
				if got := second.call(t, "browser/pick", pick).Error; got == nil || got.Code != -32602 || got.Message != "invalid browser attachment" {
					t.Fatalf("foreign attachment: %+v", got)
				}
				if got := first.call(t, "browser/pick", runtimeprotocol.BrowserPickParams{AttachmentID: firstID, X: -1}).Error; got == nil || got.Code != -32602 || got.Message != "invalid browser coordinates" {
					t.Fatalf("invalid coordinates: %+v", got)
				}
				var got runtime.BrowserElementInfo
				first.callResult(t, "browser/pick", pick, &got)
				if got.Text != "Send" || got.Selector != "button" {
					t.Fatalf("pick: %+v", got)
				}
				if scenario == "slow_pick" {
					if err := os.WriteFile(filepath.Join(dir, "slow"), nil, 0600); err != nil {
						t.Fatal(err)
					}
					first.sendRaw(t, fmt.Sprintf(`{"id":91,"method":"browser/pick","params":{"attachment_id":%q,"x":1,"y":2}}`, firstID))
					for {
						if _, err := os.Stat(filepath.Join(dir, "started")); err == nil {
							break
						}
						if ctx.Err() != nil {
							t.Fatal(ctx.Err())
						}
						time.Sleep(10 * time.Millisecond)
					}
				} else {
					if err := os.WriteFile(filepath.Join(dir, "fail"), nil, 0600); err != nil {
						t.Fatal(err)
					}
					if got := first.call(t, "browser/pick", pick).Error; got == nil || got.Code != -32000 || got.Message != "browser command failed" {
						t.Fatalf("failure: %+v", got)
					}
				}
				first.callResult(t, "conversation/read", runtimeprotocol.ConversationParams{ConversationID: id}, nil)
				const ack = `{"type":"ack","seq":1}`
				first.sendNotification(t, "browser/send", runtimeprotocol.BrowserMessageParams{AttachmentID: firstID, Payload: json.RawMessage(ack)})
				writeFrame(peer, 2)
				write(peer, `{"type":"frame_clear"}`)
				writeFrame(peer, 3)
				readFrame(first, 1, 2)
				if got := next(first, "browser/event"); !strings.Contains(string(got.Params), `"type":"frame_clear"`) {
					t.Fatalf("clear: %s", got.Params)
				}
				readFrame(first, 1, 3)
				if scenario == "slow_pick" {
					first.sendRaw(t, fmt.Sprintf(`{"id":92,"method":"browser/detach","params":{"attachment_id":%q}}`, firstID))
					for range 2 {
						response := first.nextResponse(t)
						if (string(response.ID) == "91") != (response.Error != nil) {
							t.Fatalf("detach and pick: %+v", response)
						}
					}
				} else {
					first.callResult(t, "browser/detach", detach, nil)
				}
				if got := first.call(t, "browser/pick", pick).Error; got == nil || got.Code != -32602 {
					t.Fatalf("expired attachment: %+v", got)
				}
			case "isolation":
				second := h.dial(t)
				second.initialize(t)
				secondID, other := attach(first, 2)
				if firstID == secondID {
					t.Fatal("shared attachment ID")
				}
				// 3. 两条流独立释放窗口；跨连接操作和错误方向通知不转发。
				for seq := 2; seq <= 3; seq++ {
					writeFrame(peer, seq)
					readFrame(first, 1, uint64(seq))
					writeFrame(other, seq)
					readFrame(first, 2, uint64(seq))
				}
				writeFrame(other, 4)
				for seq := 4; seq <= 40; seq++ {
					writeFrame(peer, seq)
				}
				write(peer, `{"type":"unknown"}`)
				write(peer, `{"type":"status"}`)
				if got := next(first, "browser/event"); !strings.Contains(string(got.Params), `"type":"status"`) {
					t.Fatalf("slow event=%s", got.Params)
				}
				write(other, `{"type":"status"}`)
				next(first, "browser/event")
				second.sendNotification(t, "browser/send", runtimeprotocol.BrowserMessageParams{AttachmentID: firstID, Payload: json.RawMessage(`{"type":"input_mouse"}`)})
				second.callResult(t, "browser/detach", detach, nil)
				for _, kind := range []string{"command", "input_unknown", "clipboard", "status", "frame", "unknown"} {
					first.sendNotification(t, "browser/send", runtimeprotocol.BrowserMessageParams{AttachmentID: firstID, Payload: json.RawMessage(`{"type":"` + kind + `"}`)})
				}
				first.callResult(t, "conversation/read", runtimeprotocol.ConversationParams{ConversationID: id}, nil)
				for _, pair := range []struct {
					// client 是操作者连接。
					client *testClient
					// attachment 是本连接的接入标识。
					attachment string
					// peer 是对应的上游串流。
					peer     *websocket.Conn
					streamID uint32
					latest   uint64
				}{{first, firstID, peer, 1, 40}, {first, secondID, other, 2, 4}} {
					for _, payload := range []string{`{"type":"ack","seq":1}`, `{"type":"input_read_clipboard"}`} {
						pair.client.sendNotification(t, "browser/send", runtimeprotocol.BrowserMessageParams{AttachmentID: pair.attachment, Payload: json.RawMessage(payload)})
					}
					readFrame(pair.client, pair.streamID, pair.latest)
					if _, data, err := pair.peer.Read(ctx); err != nil || string(data) != `{"type":"input_read_clipboard"}` {
						t.Fatalf("upstream=%s, %v", data, err)
					}
				}
				first.callResult(t, "browser/detach", runtimeprotocol.BrowserDetachParams{AttachmentID: secondID}, nil)
				first.callResult(t, "browser/detach", detach, nil)
			case "tabs":
				// 3. 核对同一浏览器会话的新建、切换和关闭标签页命令。
				for _, control := range []runtime.ControlBrowserParams{{Action: "tab_new"}, {Action: "tab_new", URL: "https://example.org"}, {Action: "tab_select", TabID: "t12"}, {Action: "tab_close", TabID: "t12"}} {
					control.ConversationID = id
					control.SessionName = "shared"
					first.callResult(t, "browser/control", control, nil)
				}
				const want = "--session shared tab new\n--session shared tab new https://example.org\n--session shared tab t12\n--session shared tab close t12\n"
				if data, err := os.ReadFile(filepath.Join(dir, "tabs")); err != nil || string(data) != want {
					t.Fatalf("tab calls=%q, %v", data, err)
				}
				first.callResult(t, "browser/detach", detach, nil)
			case "disconnect":
				_ = first.conn.CloseNow()
			case "detach":
				for range 2 {
					first.callResult(t, "browser/detach", detach, nil)
				}
				first.sendNotification(t, "browser/send", runtimeprotocol.BrowserMessageParams{AttachmentID: firstID, Payload: json.RawMessage(`{"type":"input_mouse"}`)})
				first.callResult(t, "browser/list", list, nil)
				select {
				case unexpected := <-first.notifications:
					t.Fatalf("unexpected: %s", unexpected.Method)
				default:
				}
			default:
				want := "browser stream disconnected"
				switch scenario {
				case "stream_failure":
					_ = peer.CloseNow()
				case "encoded_limit":
					write(peer, `{"type":"frame","seq":2,"metadata":{"extra":"`+strings.Repeat("x", 1<<16)+`"},"data":"/9j/2Q=="}`)
					want = "browser frame too large"
				case "control_close":
					first.callResult(t, "browser/control", runtime.ControlBrowserParams{ConversationID: id, SessionName: "shared", Action: runtime.BrowserActionClose}, nil)
					if data, err := os.ReadFile(filepath.Join(dir, "close")); err != nil || string(data) != "shared\n" {
						t.Fatalf("close calls=%q, %v", data, err)
					}
					_ = peer.Close(websocket.StatusNormalClosure, "closed")
					want = "browser session ended"
				}
				var closed runtimeprotocol.BrowserClosedParams
				if err := json.Unmarshal(next(first, "browser/closed").Params, &closed); err != nil || closed.AttachmentID != firstID || closed.Reason != want {
					t.Fatalf("closed: %+v, %v", closed, err)
				}
				first.callResult(t, "browser/detach", detach, nil)
				first.callResult(t, "browser/list", list, nil)
			}
			// 4. 断开或移除接入后，上游连接随之结束。
			if _, _, err := peer.Read(ctx); err == nil || ctx.Err() != nil {
				t.Fatalf("upstream still connected: %v", err)
			}
		})
	}
}

// TestBrowserRPCErrors 检查参数错误、运行错误和会话令牌的访问限制。
func TestBrowserRPCErrors(t *testing.T) {
	// 1. 创建本机没有 CLI 的测试对话。
	h := startTestServer(t)
	client := h.dial(t)
	client.initialize(t)
	var result runtimeprotocol.ConversationResult
	client.callResult(t, "conversation/create", runtimeprotocol.CreateConversationParams{AgentName: "assistant", Environment: []string{"PATH=" + t.TempDir()}}, &result)
	id := result.Conversation.ID
	// 2. 核对错误码和可展示的错误文本。
	for _, tt := range []struct {
		// method 是调用方法。
		method string
		// params 是请求参数。
		params any
		// code 是预期错误码。
		code int
		// message 是安全错误文本。
		message string
	}{
		{"browser/list", runtime.ListBrowserSessionsParams{}, -32602, "invalid browser conversation ID"},
		{"browser/list", runtime.ListBrowserSessionsParams{ConversationID: id, ExecutorID: "bad"}, -32602, "invalid browser executor"},
		{"browser/attach", runtime.AttachBrowserParams{ConversationID: id, SessionName: "-option"}, -32602, "invalid browser session name"},
		{"browser/attach", runtime.AttachBrowserParams{ConversationID: id, SessionName: "ok", Config: json.RawMessage(`{"maxFps":99}`)}, -32602, "invalid browser config"},
		{"browser/control", runtime.ControlBrowserParams{ConversationID: id, SessionName: "ok", Action: "open", URL: "file:///tmp"}, -32602, "invalid browser URL"},
		{"browser/control", runtime.ControlBrowserParams{ConversationID: id, SessionName: "ok", Action: "viewport"}, -32602, "invalid browser viewport"},
		{"browser/control", runtime.ControlBrowserParams{ConversationID: id, SessionName: "ok", Action: "tab_select", TabID: "t1;id"}, -32602, "invalid browser tab ID"},
		{"browser/control", runtime.ControlBrowserParams{ConversationID: id, SessionName: "ok", Action: "tab_close"}, -32602, "invalid browser tab ID"},
		{"browser/control", runtime.ControlBrowserParams{ConversationID: id, SessionName: "ok", Action: "unknown"}, -32602, "invalid browser action"},
		{"browser/list", runtime.ListBrowserSessionsParams{ConversationID: id}, -32000, "agent-browser is not installed"},
		{"browser/send", runtimeprotocol.BrowserMessageParams{}, -32601, "method not found: browser/send"},
	} {
		if got := client.call(t, tt.method, tt.params).Error; got == nil || got.Code != tt.code || got.Message != tt.message {
			t.Fatalf("%s = %+v, want %d %s", tt.method, got, tt.code, tt.message)
		}
	}
	// 3. 会话令牌不能访问浏览器方法。
	scoped := newSessionRPCClient(t, h, result.Conversation)
	for _, method := range []string{"browser/list", "browser/attach", "browser/control", "browser/detach", "browser/pick"} {
		if got := scoped.call(t, method, runtimeprotocol.ConversationParams{ConversationID: id}).Error; got == nil || !strings.Contains(got.Message, "permission denied") {
			t.Fatalf("session %s = %+v", method, got)
		}
	}
}
