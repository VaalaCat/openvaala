package runtime_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/executor"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/coder/websocket"
)

// browserFixture 是独立运行的对话与测试 CLI。
type browserFixture struct {
	// runtimeHarness 持有正在运行的对话和停止入口。
	*runtimeHarness
	// id 是测试对话的 ID。
	id defs.ConversationID
	// root 是 CLI 写入调用记录的目录。
	root string
}

// newBrowserFixture 创建带本机和可选其他执行器的对话，限定命令搜索路径。
func newBrowserFixture(t *testing.T, others ...executor.Executor) *browserFixture {
	t.Helper()
	// 1. 用独立本机目录启动 Runtime。
	store, model := openRuntimeStore(t), newRuntimeModel(t)
	local := newLocalExecutor(t, "work")
	root := local.GetDefinition().WorkspaceDirectory
	h := startTestRuntimeWithOpt(t, store, model, newExecutorRuntimeOpt(store, model, append([]executor.Executor{local}, others...)...))
	// 2. 只从测试目录查找 CLI。
	c, err := h.rt.CreateConversation(t.Context(), &runtime.CreateConversationRequest{AgentName: "assistant", Environment: []string{"PATH=" + root}, ExecutorSettings: defs.ExecutorSettings{DefaultExecutorID: "work"}})
	if err != nil {
		t.Fatal(err)
	}
	return &browserFixture{runtimeHarness: h, id: c.ID, root: root}
}

// installCLI 在工作区安装记录实参和编码配置的测试程序。
func (f *browserFixture) installCLI(t *testing.T, body string) {
	t.Helper()
	// 1. 逐条记录命令，再执行指定响应脚本。
	script := `#!/bin/bash
printf '%s:%s:%s %d' "$AGENT_BROWSER_STREAM_QUALITY" "$AGENT_BROWSER_STREAM_MAX_WIDTH" "$AGENT_BROWSER_STREAM_MAX_HEIGHT" "$#" >>calls
printf ' <%s>' "$@" >>calls
printf '\n' >>calls
` + body
	if err := os.WriteFile(filepath.Join(f.root, "agent-browser"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
}

// getCalls 返回测试程序逐行记录的调用。
func (f *browserFixture) getCalls(t *testing.T) string {
	t.Helper()
	// 1. 未执行过命令时返回空记录。
	data, err := os.ReadFile(filepath.Join(f.root, "calls"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(data)
}

// checkReleased 检查浏览器操作结束后对话命令已注销，普通命令仍可运行。
func (f *browserFixture) checkReleased(t *testing.T) {
	t.Helper()
	// 1. 检查对话借用，再用原工作区执行普通命令。
	c, err := f.rt.GetCollaborationConversation(t.Context(), f.id)
	if err != nil {
		t.Fatal(err)
	}
	if c.IsExecutorCommandRunning() {
		t.Fatal("workspace still borrowed")
	}
	result, err := f.rt.Exec(t.Context(), &runtime.ExecutorExecRequest{ConversationID: f.id, ExecutorID: "work", Command: "echo", Args: []string{"ok"}})
	if err != nil || result.Stdout != "ok\n" || result.ExitCode != 0 {
		t.Fatalf("exec = %+v, %v", result, err)
	}
}

// TestBrowserDiscovery 检查会话发现、异常降级和目标执行器选择。
func TestBrowserDiscovery(t *testing.T) {
	// 1. 在独立工作区模拟 CLI 的不同安装和响应状态。
	for _, tt := range []struct {
		// name 是测试场景。
		name string
		// script 是 CLI 响应。
		script string
		// want 是预期错误。
		want error
	}{
		{"missing", "", runtime.ErrBrowserUnavailable},
		{"permission", "exit 0", runtime.ErrBrowserNotExecutable},
		{"bad_json", "echo '{'", runtime.ErrUnsupportedBrowserResponse},
		{"schema", "echo '{}'", runtime.ErrUnsupportedBrowserResponse},
		{"failure", "echo private >&2; exit 3", runtime.ErrBrowserCommandFailed},
		{"timeout", "exec /bin/sleep 20", runtime.ErrBrowserOperationTimedOut},
		{"status_bad_json", `if [[ $1 == session ]]; then echo '{"data":{"sessions":["ok"]}}'; else echo '{'; fi`, runtime.ErrUnsupportedBrowserResponse},
		{"status_failure", `if [[ $1 == session ]]; then echo '{"data":{"sessions":["ok"]}}'; else exit 3; fi`, runtime.ErrBrowserCommandFailed},
		{"status_timeout", `if [[ $1 == session ]]; then echo '{"data":{"sessions":["ok"]}}'; else exec /bin/sleep 20; fi`, runtime.ErrBrowserOperationTimedOut},
		{"empty", `echo '{"data":{"sessions":[]}}'`, nil},
		{"sessions", `if [[ $1 == session ]]; then printf '{"data":{"sessions":["%s","-skip","gone","custom"]}}' "$AGENT_BROWSER_SESSION"; elif [[ $2 == gone ]]; then echo '{"success":false,"error":"session not found"}'; exit 4; else [[ $2 != "$AGENT_BROWSER_SESSION" ]] || /bin/sleep 0.1; echo '{"data":{"enabled":true,"port":32456,"connected":true,"screencasting":true}}'; fi`, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newBrowserFixture(t)
			if tt.script != "" {
				f.installCLI(t, tt.script)
			}
			if tt.name == "permission" {
				if err := os.Chmod(filepath.Join(f.root, "agent-browser"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			ctx := t.Context()
			if strings.HasSuffix(tt.name, "timeout") {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 300*time.Millisecond)
				defer cancel()
			}
			// 2. 检查列表、默认名称和候选的查询次数。
			result, err := f.rt.ListBrowserSessions(ctx, &runtime.ListBrowserSessionsParams{ConversationID: f.id})
			if !errors.Is(err, tt.want) {
				t.Fatalf("list = %+v, %v; want %v", result, err, tt.want)
			}
			if err == nil {
				if result.ExecutorID != "work" || result.DefaultSessionName != f.id.GetBrowserSessionName() || result.Sessions == nil {
					t.Fatalf("list = %+v", result)
				}
				if tt.name == "empty" && len(result.Sessions) != 0 {
					t.Fatal(result)
				}
				if tt.name == "sessions" {
					want := []runtime.BrowserSessionInfo{{SessionName: result.DefaultSessionName, Enabled: true, Connected: true, Screencasting: true}, {SessionName: "custom", Enabled: true, Connected: true, Screencasting: true}}
					if !slices.Equal(result.Sessions, want) || strings.Count(f.getCalls(t), "\n") != 4 || strings.Contains(f.getCalls(t), "-skip") {
						t.Fatalf("result = %+v, calls = %s", result, f.getCalls(t))
					}
				}
			}
			f.checkReleased(t)
		})
	}
	// 3. 非运行对话和不可用执行器不得回退到默认机器。
	t.Run("executor", func(t *testing.T) {
		remote := executor.NewSSHExecutor(executor.NewSSHExecutorOpt(&defs.ExecutorDefinition{ID: "remote", Kind: defs.ExecutorKindSSH, Description: "test", WorkspaceDirectory: "/tmp"}, "test@127.0.0.1:1", ""))
		f := newBrowserFixture(t, remote, newVirtualExecutor("scratch", "virtual", "/scratch"))
		f.installCLI(t, "exit 1")
		for _, tt := range []struct {
			// id 是要查找的对话。
			id defs.ConversationID
			// executor 是目标执行器。
			executor string
			// want 是查询错误。
			want error
		}{{"short", "", runtime.ErrInvalidBrowserConversationID}, {defs.NewConversationID(), "", runtime.ErrConversationNotOpen}, {f.id, "missing", runtime.ErrInvalidBrowserExecutor}, {f.id, "scratch", runtime.ErrInvalidBrowserExecutor}, {f.id, "remote", runtime.ErrBrowserExecutorUnavailable}} {
			if _, err := f.rt.ListBrowserSessions(t.Context(), &runtime.ListBrowserSessionsParams{ConversationID: tt.id, ExecutorID: tt.executor}); !errors.Is(err, tt.want) {
				t.Fatalf("%s: %v, want %v", tt.executor, err, tt.want)
			}
		}
		if f.getCalls(t) != "" {
			t.Fatal("unexpected local fallback")
		}
		f.checkReleased(t)
	})
}

// TestBrowserControl 检查命令白名单、引用和启动环境。
func TestBrowserControl(t *testing.T) {
	// 1. 非法参数不得启动 CLI。
	f := newBrowserFixture(t)
	f.installCLI(t, "exit 0")
	for _, action := range []runtime.BrowserAction{runtime.BrowserActionTabSelect, runtime.BrowserActionTabClose} {
		for _, tabID := range []string{"", "0", "t0", "t01", "-t1", "t1;id"} {
			if err := f.rt.ControlBrowser(t.Context(), &runtime.ControlBrowserParams{ConversationID: f.id, SessionName: "ok", Action: action, TabID: tabID}); err != runtime.ErrInvalidBrowserTabID {
				t.Fatalf("%s %q: %v", action, tabID, err)
			}
		}
	}
	for _, p := range []runtime.ControlBrowserParams{
		{SessionName: "ok", Action: "tab_new", TabID: "t1"},
		{SessionName: "ok", Action: "tab_new", Width: 390, Height: 844},
		{SessionName: "ok", Action: "tab_new", URL: "javascript:alert(1)"},
		{SessionName: "ok", Action: "tab_close", TabID: "t1", URL: "https://example.org"},
		{SessionName: "ok", Action: "tab_select", TabID: "t1", URL: "https://example.org"},
		{SessionName: "ok", Action: "tab_select", TabID: "t1", Width: 1, Height: 1},
		{SessionName: "ok", Action: "tab_close", TabID: "t1", Width: 1, Height: 1},
		{SessionName: "ok", Action: "back", TabID: "t1"},
		{SessionName: "-option", Action: "back"}, {SessionName: "a b", Action: "back"}, {SessionName: strings.Repeat("x", 65), Action: "back"}, {SessionName: "ok", Action: "unknown"}, {SessionName: "ok", Action: "back", URL: "https://example.org"}, {SessionName: "ok", Action: "viewport", Width: 8193, Height: 1}, {SessionName: "ok", Action: "viewport", Height: 1}, {SessionName: "ok", Action: "reload", Width: 1, Height: 1},
	} {
		p.ConversationID = f.id
		if err := f.rt.ControlBrowser(t.Context(), &p); err == nil {
			t.Fatalf("accepted %+v", p)
		}
	}
	for _, address := range []string{"", "file:///tmp/a", "javascript:alert(1)", "https:///missing", "https://host/\n"} {
		if err := f.rt.ControlBrowser(t.Context(), &runtime.ControlBrowserParams{ConversationID: f.id, SessionName: "ok", Action: "open", URL: address}); err != runtime.ErrInvalidBrowserURL {
			t.Fatalf("%q: %v", address, err)
		}
	}
	for _, config := range []string{`null`, `[]`, `{"type":"ack"}`, `{"maxFps":0}`, `{"maxFps":61}`, `{"maxFps":2.5}`, `{"maxFps":1,"maxFps":3}`, `{"pacing":"auto"}`, `{"pacing":"ack"}`, `{"quality":70}`} {
		if _, err := f.rt.AttachBrowser(t.Context(), &runtime.AttachBrowserParams{ConversationID: f.id, SessionName: "ok", OpenURL: "https://host", Config: json.RawMessage(config)}); err != runtime.ErrInvalidBrowserConfig {
			t.Fatalf("%s: %v", config, err)
		}
	}
	for _, quality := range []int{49, 96} {
		if _, err := f.rt.AttachBrowser(t.Context(), &runtime.AttachBrowserParams{ConversationID: f.id, SessionName: "ok", OpenURL: "https://host", Quality: quality}); err != runtime.ErrInvalidBrowserConfig {
			t.Fatalf("quality %d: %v", quality, err)
		}
	}
	if f.getCalls(t) != "" {
		t.Fatal(f.getCalls(t))
	}
	// 2. 核对有效动作的实参数量、顺序以及编码上限。
	const address = "https://example.org/it's%20here?a=1&b=2"
	for _, tt := range []struct {
		// p 是执行的操作。
		p runtime.ControlBrowserParams
		// line 是预期实参和环境记录。
		line string
	}{
		{runtime.ControlBrowserParams{Action: "open", URL: address}, ":: 4 <--session> <ok> <open> <" + address + ">"},
		{runtime.ControlBrowserParams{Action: "viewport", Width: 390, Height: 844}, ":: 6 <--session> <ok> <set> <viewport> <390> <844>"},
		{runtime.ControlBrowserParams{Action: "back"}, ":: 3 <--session> <ok> <back>"},
		{runtime.ControlBrowserParams{Action: "forward"}, ":: 3 <--session> <ok> <forward>"},
		{runtime.ControlBrowserParams{Action: "reload"}, ":: 3 <--session> <ok> <reload>"},
		{runtime.ControlBrowserParams{Action: "tab_new"}, ":: 4 <--session> <ok> <tab> <new>"},
		{runtime.ControlBrowserParams{Action: "tab_new", URL: address}, ":: 5 <--session> <ok> <tab> <new> <" + address + ">"},
		{runtime.ControlBrowserParams{Action: "tab_select", TabID: "t12"}, ":: 4 <--session> <ok> <tab> <t12>"},
		{runtime.ControlBrowserParams{Action: "tab_close", TabID: "t1"}, ":: 5 <--session> <ok> <tab> <close> <t1>"},
		{runtime.ControlBrowserParams{Action: "close"}, ":: 3 <--session> <ok> <close>"},
	} {
		tt.p.ConversationID = f.id
		tt.p.SessionName = "ok"
		if err := f.rt.ControlBrowser(t.Context(), &tt.p); err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(f.getCalls(t), tt.line+"\n") {
			t.Fatal(f.getCalls(t))
		}
	}
	f.checkReleased(t)
}

// TestBrowserAttachFailures 检查恢复前的存在性、端口与握手校验。
func TestBrowserAttachFailures(t *testing.T) {
	// 1. 用拒绝握手的服务模拟不可用的串流。
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	for _, tt := range []struct {
		// name 是接入场景。
		name string
		// port 是状态返回的端口。
		port int
		// want 是接入错误。
		want error
	}{{"missing", 1, runtime.ErrBrowserSessionNotFound}, {"disabled", 1, runtime.ErrBrowserStreamUnavailable}, {"zero", 0, runtime.ErrBrowserStreamUnavailable}, {"high", 65536, runtime.ErrBrowserStreamUnavailable}, {"handshake", server.Listener.Addr().(*net.TCPAddr).Port, runtime.ErrBrowserStreamUnavailable}} {
		t.Run(tt.name, func(t *testing.T) {
			f := newBrowserFixture(t)
			f.installCLI(t, fmt.Sprintf(`if [[ $1 == session ]]; then echo '{"data":{"sessions":["ok"]}}'; else echo '{"data":{"enabled":%t,"port":%d}}'; fi`, tt.name != "disabled", tt.port))
			name := "ok"
			if tt.name == "missing" {
				name = "gone"
			}
			// 2. 检查接入失败后的命令和借用。
			if _, err := f.rt.AttachBrowser(t.Context(), &runtime.AttachBrowserParams{ConversationID: f.id, SessionName: name}); err != tt.want {
				t.Fatalf("attach = %v", err)
			}
			if calls := f.getCalls(t); strings.Contains(calls, "<open>") || tt.name == "missing" && strings.Contains(calls, "<status>") {
				t.Fatal(calls)
			}
			f.checkReleased(t)
		})
	}
}

// TestBrowserStream 通过回环 WebSocket 检查消息过滤、按帧确认和关闭行为。
func TestBrowserStream(t *testing.T) {
	// 1. 每个接入使用独立的工作区和串流服务。
	for _, scenario := range []string{"flow", "pick", "open", "high_quality", "close_before_run", "overload", "too_large", "cancel", "conversation_stop", "runtime_stop", "disconnect"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			f := newBrowserFixture(t)
			connections := make(chan *websocket.Conn, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.RequestURI() != "/" || r.Header.Values("Origin") != nil || !strings.HasPrefix(r.Host, "127.0.0.1:") {
					t.Errorf("handshake = %s %s %v", r.Host, r.URL, r.Header)
					http.Error(w, "bad handshake", 403)
					return
				}
				conn, err := websocket.Accept(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				connections <- conn
			}))
			defer server.Close()
			f.installCLI(t, fmt.Sprintf(`if [[ $1 == session ]]; then echo '{"data":{"sessions":["ok"]}}'; elif [[ $3 == stream ]]; then echo '{"data":{"enabled":true,"port":%d}}'; fi`, server.Listener.Addr().(*net.TCPAddr).Port))
			p := &runtime.AttachBrowserParams{ConversationID: f.id, SessionName: "ok"}
			config := `{"type":"config","maxFps":30,"pacing":"push"}`
			opening := scenario == "open" || scenario == "high_quality"
			if opening {
				p.OpenURL = "http://localhost:5173/"
				if scenario == "high_quality" {
					p.Quality = 92
				}
				p.Config = json.RawMessage(`{"maxFps":15}`)
				config = `{"type":"config","maxFps":15,"pacing":"push"}`
			}
			a, err := f.rt.AttachBrowser(ctx, p)
			if err != nil {
				t.Fatal(err)
			}
			defer a.Close()
			peer := <-connections
			defer peer.CloseNow()
			calls := f.getCalls(t)
			if strings.Count(calls, "\n") != 2 || strings.Contains(calls, "<open>") != opening {
				t.Fatal(calls)
			}
			if opening {
				want := "85:: "
				if p.Quality != 0 {
					want = "92:: "
				}
				if !strings.HasPrefix(calls, want) {
					t.Fatal(calls)
				}
			}
			if scenario == "close_before_run" {
				_ = a.Close()
				_ = a.Close()
				f.checkReleased(t)
				return
			}
			// 2. 启动串流，检查初始配置和握手后异常。
			runCtx, stop := context.WithCancel(ctx)
			defer stop()
			finished := make(chan error, 1)
			go func() { finished <- a.Run(runCtx) }()
			read := func(want string) {
				t.Helper()
				_, data, err := peer.Read(ctx)
				if err != nil || string(data) != want {
					t.Fatalf("upstream = %s, %v, want %s", data, err, want)
				}
			}
			write := func(data string) {
				t.Helper()
				if err := peer.Write(ctx, websocket.MessageText, []byte(data)); err != nil {
					t.Fatal(err)
				}
			}
			send := func(data string) {
				t.Helper()
				if err := a.Send(ctx, json.RawMessage(data)); err != nil {
					t.Fatal(err)
				}
			}
			nextEvent := func() runtime.BrowserAttachmentEvent {
				t.Helper()
				select {
				case event := <-a.GetEvents():
					return event
				case <-ctx.Done():
					t.Fatal(ctx.Err())
					return nil
				}
			}
			receive := func(want string) {
				t.Helper()
				event, ok := nextEvent().(runtime.BrowserJSONEvent)
				if !ok || string(event.Payload) != want {
					t.Fatalf("event = %+v, want %s", event, want)
				}
			}
			read(config)
			var want error
			switch scenario {
			case "pick":
				// 3. 用同一个已接入会话依次执行拾取，检查脚本参数和短错误。
				script, err := os.ReadFile("browser_pick.js")
				if err != nil {
					t.Fatal(err)
				}
				for _, tc := range []struct {
					name    string
					x, y    int
					command string
					want    error
				}{
					{"negative", -1, 0, "", runtime.ErrInvalidBrowserCoordinates},
					{"outside", 0, 8193, "", runtime.ErrInvalidBrowserCoordinates},
					{"element", 0, 8192, `echo '{"data":{"result":{"url":"https://example.org/","selector":"button","viewport_width":1024,"viewport_height":8192,"rect":{"x":1.5}}}}'`, nil},
					{"subframe", 9, 4, `echo '{"data":{"result":{"error":"subframe"}}}'`, runtime.ErrBrowserInSubframe},
					{"empty", 5, 6, `echo '{"data":{"result":{"error":"not_found"}}}'`, runtime.ErrBrowserElementNotFound},
					{"malformed", 5, 6, `echo '{"data":{}}'`, runtime.ErrUnsupportedBrowserResponse},
					{"failure", 5, 6, "echo secret >&2; exit 1", runtime.ErrBrowserCommandFailed},
					{"timeout", 5, 6, "exec /bin/sleep 30", runtime.ErrBrowserOperationTimedOut},
				} {
					t.Run(tc.name, func(t *testing.T) {
						f.installCLI(t, tc.command)
						before := f.getCalls(t)
						pickCtx := ctx
						if tc.name == "timeout" {
							var cancel context.CancelFunc
							pickCtx, cancel = context.WithTimeout(ctx, 200*time.Millisecond)
							defer cancel()
						}
						got, err := a.PickElement(pickCtx, &runtime.PickBrowserElementParams{X: tc.x, Y: tc.y})
						if err != tc.want {
							t.Fatalf("element=%+v, error=%v, want %v", got, err, tc.want)
						}
						if err == nil && (got.URL != "https://example.org/" || got.Selector != "button" || got.Rect.X != 1.5) {
							t.Fatalf("element=%+v", got)
						}
						extra := strings.TrimPrefix(f.getCalls(t), before)
						if tc.want == runtime.ErrInvalidBrowserCoordinates {
							if extra != "" {
								t.Fatalf("invalid coordinates started command: %s", extra)
							}
							return
						}
						encoded := base64.StdEncoding.EncodeToString(fmt.Appendf(nil, "(%s)(%d,%d)", script, tc.x, tc.y))
						if extra != ":: 6 <--session> <ok> <eval> <-b> <"+encoded+"> <--json>\n" {
							t.Fatal("unexpected CLI arguments")
						}
					})
				}
				_ = a.Close()
			case "too_large":
				_ = peer.Write(ctx, websocket.MessageText, []byte(strings.Repeat("x", (8<<20)+1)))
				want = runtime.ErrBrowserFrameTooLarge
			case "disconnect":
				_ = peer.CloseNow()
				want = runtime.ErrBrowserStreamDisconnected
			case "cancel":
				stop()
				want = runtime.ErrBrowserSessionEnded
			case "runtime_stop":
				_ = f.stop(t)
			case "conversation_stop":
				conversation, err := f.rt.GetCollaborationConversation(ctx, f.id)
				if err != nil {
					t.Fatal(err)
				}
				if !conversation.IsExecutorCommandRunning() {
					t.Fatal("attachment did not borrow workspace")
				}
				if err := f.rt.CloseConversation(ctx, &runtime.CloseConversationRequest{ConversationID: f.id}); err != nil {
					t.Fatal(err)
				}
				if conversation.IsExecutorCommandRunning() {
					t.Fatal("attachment still holds workspace")
				}
				if _, err := f.rt.ListBrowserSessions(ctx, &runtime.ListBrowserSessionsParams{ConversationID: f.id}); err != runtime.ErrConversationNotOpen {
					t.Fatalf("closed conversation: %v", err)
				}
			case "overload":
				write(`{"type":"status"}`)
				for range 10000 {
					err = a.Send(ctx, json.RawMessage(`{"type":"input_keyboard"}`))
					if err != nil {
						break
					}
				}
				if err != runtime.ErrBrowserInputOverloaded {
					t.Fatalf("overload = %v", err)
				}
				want = runtime.ErrBrowserInputOverloaded
			case "flow":
				// 3. 上行排除越权、重复和混淆的类型。
				for _, blocked := range []string{`{"type":"unknown"}`, `{"type":"command"}`, `{"type":"result"}`, `{"type":"console"}`, `{"type":"page_error"}`, `{"type":"input_mouse","type":"status"}`, `{"type":"input_mouse","TYPE":"status"}`, `{"type":"status","Type":"command"}`, `{"type":"status","t\u0079pe":"command"}`, `{"type":"input_mouse"} {}`, `[{"type":"input_mouse"}]`} {
					send(blocked)
				}
				// 4. 下行只转发允许的日志及命令字段。
				write(`{"type":"unknown"}`)
				write(`{"type":"status","type":"error"}`)
				write(`{"type":"status","Type":"command"}`)
				for _, tt := range []struct{ upstream, downstream string }{
					{`{"type":"console","level":"warning","text":"notice"}`, `{"type":"console","level":"warning","text":"notice"}`},
					{`{"type":"page_error","text":"error"}`, `{"type":"page_error","text":"error"}`},
					{`{"type":"command","id":"id","action":"click","timestamp":1,"params":{"secret":1}}`, `{"type":"command","id":"id","action":"click","timestamp":1}`},
					{`{"type":"result","id":"id","action":"click","timestamp":2,"success":false,"duration_ms":1,"data":{"secret":1}}`, `{"type":"result","id":"id","action":"click","timestamp":2,"success":false,"duration_ms":1}`},
				} {
					write(tt.upstream)
					receive(tt.downstream)
				}

				for _, data := range []string{
					`{ "type":"input_mouse", "x":2 }`, `{ "type":"input_keyboard", "x":2 }`, `{ "type":"input_touch", "x":2 }`,
					`{"type":"input_read_clipboard"}`,
					`{"type":"input_read_clipboard","cut":true,"modifiers":4}`,
					`{"type":"input_insert_text","text":"粘贴\n文本"}`,
				} {
					write(data)
					send(data)
					read(data)
				}
				for _, data := range []string{
					`{ "type":"tabs" }`, `{ "type":"url" }`, `{ "type":"error" }`, `{ "type":"status" }`,
					`{"type":"clipboard","text":"复制\n文本"}`,
					`{"type":"clipboard","error":"Clipboard read timed out"}`,
				} {
					send(data)
					write(data)
					receive(data)
				}
				if err := a.Send(ctx, json.RawMessage(`{"type":"config","maxFps":61}`)); err != runtime.ErrInvalidBrowserConfig {
					t.Fatalf("invalid live config: %v", err)
				}
				for _, fps := range []int{15, 60} {
					send(fmt.Sprintf(`{"type":"config","maxFps":%d}`, fps))
					read(fmt.Sprintf(`{"type":"config","maxFps":%d,"pacing":"push"}`, fps))
				}
				// 4. 连发五张图只交付前三张，非累计确认取回最新候选。
				write(`{"type":"frame","seq":0,"data":"!invalid!"}`)
				writeFrame := func(seq int) {
					write(fmt.Sprintf(`{"type":"frame","seq":%d,"metadata":{"deviceWidth":800,"timestamp":1.5},"data":"/9j/2Q=="}`, seq))
				}
				receiveFrame := func(seq uint64) {
					t.Helper()
					event, ok := nextEvent().(runtime.BrowserFrameEvent)
					if !ok || event.Seq != seq || string(event.Metadata) != `{"deviceWidth":800,"timestamp":1.5}` || string(event.JPEG) != "\xff\xd8\xff\xd9" {
						t.Fatalf("frame = %+v, want seq %d and original image", event, seq)
					}
				}
				const status = `{"type":"status"}`
				const ack = `{"type":"ack","seq":2}`
				for seq := 1; seq <= 5; seq++ {
					writeFrame(seq)
				}
				write(status)
				for _, seq := range []uint64{1, 2, 3} {
					receiveFrame(seq)
				}
				receive(status)
				send(ack)
				receiveFrame(5)
				// 5. 旧确认不释放下一帧，清屏后确认也不再交付旧图。
				writeFrame(6)
				write(status)
				receive(status)
				send(ack)
				const marker = `{"type":"input_touch"}`
				send(marker)
				read(marker)
				const clear = `{"type":"frame_clear"}`
				write(clear)
				receive(clear)
				send(`{"type":"ack","seq":1}`)
				send(marker)
				read(marker)
				write(status)
				receive(status)
				_ = a.Close()
			case "open", "high_quality":
				_ = a.Close()
			}
			// 6. 等待接入停止，核对事件流和借用。
			select {
			case err := <-finished:
				if want != nil && !errors.Is(err, want) {
					t.Fatalf("Run = %v, want %v", err, want)
				}
			case <-ctx.Done():
				t.Fatal("Run did not finish")
			}
			if _, ok := <-a.GetEvents(); ok {
				t.Fatal("event stream still open")
			}
			if scenario != "conversation_stop" && scenario != "runtime_stop" {
				f.checkReleased(t)
				if err := f.rt.CloseConversation(ctx, &runtime.CloseConversationRequest{ConversationID: f.id}); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
