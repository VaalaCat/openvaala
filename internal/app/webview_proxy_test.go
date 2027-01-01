package app

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	worldpeer "github.com/VaalaCat/openvaala/pkg/world/peer"
	"github.com/VaalaCat/openvaala/pkg/worldprotocol"
	"github.com/coder/websocket"
)

func TestWebviewProxy(t *testing.T) {
	ctx := t.Context()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Upgrade") != "" {
			if r.Header.Get("Authorization") != "Bearer stored" {
				w.WriteHeader(401)
				return
			}
			c, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer c.CloseNow()
			for {
				kind, b, err := c.Read(ctx)
				if err != nil {
					return
				}
				if c.Write(ctx, kind, b) != nil {
					return
				}
			}
		}
		b, _ := io.ReadAll(r.Body)
		w.WriteHeader(201)
		io.WriteString(w, r.Method+" "+r.RequestURI+" "+r.Header.Get("Authorization")+" "+string(b))
	}))
	defer upstream.Close()
	p := newWebviewProxy()
	defer p.Close()
	p.setProfiles([]remoteServer{{ID: "r", URL: upstream.URL, Token: "stored"}})
	origin, err := p.EnsureRunning(ctx)
	if err != nil {
		t.Fatal(err)
	}
	base := p.proxyBase("r")
	for _, v := range []struct {
		path, auth, want string
		code             int
	}{{origin + "/_app/bad/r/a", "", "", 403}, {origin + "/_app/r/a", "", "", 403}, {base + "/world/v1/admin/a?q=x", "Bearer admin", "POST /world/v1/admin/a?q=x Bearer admin hi", 201}, {base + "/a?q=x", "", "POST /a?q=x Bearer stored hi", 201}} {
		req, _ := http.NewRequestWithContext(ctx, "POST", v.path, strings.NewReader("hi"))
		if v.auth != "" {
			req.Header.Set("Authorization", v.auth)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != v.code || v.want != "" && string(body) != v.want {
			t.Fatal(res.StatusCode, string(body))
		}
	}
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(base, "http")+"/api/v1/openvaala", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	for _, kind := range []websocket.MessageType{websocket.MessageText, websocket.MessageBinary} {
		b := []byte("hello")
		if kind == websocket.MessageBinary {
			b = []byte{0, 255, 1}
		}
		if err := c.Write(ctx, kind, b); err != nil {
			t.Fatal(err)
		}
		k, got, err := c.Read(ctx)
		if err != nil || k != kind || string(got) != string(b) {
			t.Fatal(err, k, got)
		}
	}
	p.listener.Close()
	next, err := p.EnsureRunning(ctx)
	if err != nil || next == origin {
		t.Fatal(next, err)
	}
}

// proxyWorldFrames 使用真实 WebSocket 验证 World 握手和复用帧。
type proxyWorldFrames struct{ socket *websocket.Conn }

func (f proxyWorldFrames) ReadFrame(ctx context.Context) ([]byte, error) {
	_, data, err := f.socket.Read(ctx)
	return data, err
}
func (f proxyWorldFrames) WriteFrame(ctx context.Context, data []byte) error {
	return f.socket.Write(ctx, websocket.MessageBinary, data)
}
func (f proxyWorldFrames) Close() error { return f.socket.CloseNow() }
func TestWebviewWorldProxy(t *testing.T) {
	identity, err := worldpeer.LoadOrCreateIdentity(filepath.Join(t.TempDir(), "node", "identity"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sock, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer sock.CloseNow()
		peer, err := worldpeer.AcceptSecureChannel(ctx, proxyWorldFrames{sock}, identity)
		if err != nil {
			t.Error(err)
			return
		}
		defer peer.Channel.Close()
		auth, err := peer.Channel.ReadMessage(ctx)
		if err != nil || string(auth) != `{"token":"private"}` {
			t.Error("world auth", err)
			return
		}
		if err := peer.Channel.WriteMessage(ctx, []byte(`{"ok":true}`)); err != nil {
			return
		}
		for range 2 {
			msg, err := peer.Channel.ReadMessage(ctx)
			if err != nil {
				return
			}
			if err := peer.Channel.WriteMessage(ctx, msg); err != nil {
				return
			}
		}
	}))
	defer srv.Close()
	link, err := worldpeer.FormatRemoteAccessURL(srv.URL, worldpeer.RemoteAccessTarget{PublicKey: identity.SignPublic, Entries: worldprotocol.PeerEntries{DirectURLs: []string{srv.URL}}})
	if err != nil {
		t.Fatal(err)
	}
	p := newWebviewProxy()
	defer p.Close()
	p.setProfiles([]remoteServer{{ID: "remote", URL: link, Token: "private"}})
	if _, err := p.EnsureRunning(ctx); err != nil {
		t.Fatal(err)
	}
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(p.proxyBase("remote"), "http")+runtimeServerWSPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	for _, tc := range []struct {
		kind websocket.MessageType
		data []byte
	}{{websocket.MessageText, []byte(`{"id":1}`)}, {websocket.MessageBinary, []byte{runtimeprotocol.MuxVersion, 0, 255}}} {
		if err := c.Write(ctx, tc.kind, tc.data); err != nil {
			t.Fatal(err)
		}
		kind, b, err := c.Read(ctx)
		if err != nil || kind != tc.kind || string(b) != string(tc.data) {
			t.Fatal(kind, b, err)
		}
	}
}

func TestWebviewHostMarker(t *testing.T) {
	p := newWebviewProxy()
	if p.assets == nil {
		t.Skip("未构建内嵌网页")
	}
	p.origin.Store("http://localhost")
	for _, path := range []string{"/", "/web/v1/", "/web/v1/index.html", "/web/v1/s/local", "/web/v1/s/local/c/example"} {
		t.Run(path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			p.ServeHTTP(rec, httptest.NewRequest("GET", "http://localhost"+path, nil))
			body := rec.Body.String()
			if rec.Code != 200 || !strings.Contains(body, `<head><meta name="openvaala-app-host" content="1">`) || rec.Result().ContentLength != int64(len(body)) {
				t.Fatalf("%s %d len=%d", path, rec.Code, len(body))
			}
			if strings.Contains(body, `<meta name="openvaala-app-viewport" content="container">`) != (runtime.GOOS == "android") {
				t.Fatal("内嵌入口的视口标记与平台不符", runtime.GOOS)
			}
		})
	}
}

func TestWebviewKeyboardStream(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	p := newWebviewProxy()
	defer p.Close()
	window := &testUpdateWindow{updates: make(chan func(), 4)}
	d := &Desktop{window: window}
	p.keyboardDesktop = d
	origin, err := p.EnsureRunning(ctx)
	if err != nil {
		t.Fatal(err)
	}
	open := func(ctx context.Context, secret, source, site string) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/_app/"+secret+"//keyboard", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Origin", source)
		req.Header.Set("Sec-Fetch-Site", site)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	for _, tc := range []struct{ name, source, site, secret string }{
		{"cross origin", "https://other.example", "same-origin", p.secret},
		{"cross site", "", "cross-site", p.secret},
		{"unknown source", "", "", p.secret},
		{"wrong token", "", "same-origin", "bad"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := open(ctx, tc.secret, tc.source, tc.site)
			defer res.Body.Close()
			if res.StatusCode != http.StatusForbidden {
				t.Fatalf("未授权请求返回 %d", res.StatusCode)
			}
		})
	}
	applyWindowUpdate := func() {
		t.Helper()
		select {
		case apply := <-window.updates:
			apply()
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	first := open(ctx, p.secret, "", "same-origin")
	defer first.Body.Close()
	applyWindowUpdate()
	firstStream := d.webviewKeyboard.Peek()
	if first.StatusCode != http.StatusOK || firstStream == nil {
		t.Fatal("鉴权通过后未挂载高度流", first.StatusCode)
	}
	second := open(ctx, p.secret, "", "same-origin")
	defer second.Body.Close()
	applyWindowUpdate()
	secondStream := d.webviewKeyboard.Peek()
	if secondStream == nil || secondStream == firstStream {
		t.Fatal("第二条流未接管外框")
	}
	applyWindowUpdate()
	if d.webviewKeyboard.Peek() != secondStream {
		t.Fatal("旧连接结束后必须保留新连接")
	}
	secondStream.heights <- 20.5
	if height, err := bufio.NewReader(second.Body).ReadString('\n'); err != nil || height != "data: 20.5\n" {
		t.Fatalf("收到的键盘高度 = %q, %v", height, err)
	}
	second.Body.Close()
	applyWindowUpdate()
	if d.webviewKeyboard.Peek() != nil {
		t.Fatal("高度流断开后仍保留覆盖布局")
	}
}
