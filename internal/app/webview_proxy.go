package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	worldpeer "github.com/VaalaCat/openvaala/pkg/world/peer"
	"github.com/VaalaCat/openvaala/www"
	"github.com/coder/websocket"
)

// webviewProxy 只向当前回环页面提供前端文件与已登记服务器的入口。
type webviewProxy struct {
	secret   string
	assets   http.Handler
	index    []byte
	profiles atomic.Pointer[map[string]remoteServer]
	origin   atomic.Value
	mu       sync.Mutex
	listener net.Listener
	server   *http.Server
	cancel   context.CancelFunc
	tasks    sync.WaitGroup
	peers    worldpeer.PeerDialer

	keyboardDesktop *Desktop
}

type webviewKeyboardStream struct {
	stop    context.CancelFunc
	heights chan float32
}

func newWebviewProxy() *webviewProxy {
	p := &webviewProxy{secret: rand.Text()}
	if assets := www.GetAssets(); assets != nil {
		index, err := fs.ReadFile(assets, "index.html")
		if err == nil && bytes.Contains(index, []byte("<head>")) {
			head := `<head><meta name="openvaala-app-host" content="1">`
			if runtime.GOOS == "android" {
				head += `<meta name="openvaala-app-viewport" content="container">`
			}
			p.index = bytes.Replace(index, []byte("<head>"), []byte(head), 1)
			p.assets = http.FileServerFS(assets)
		}
	}
	return p
}

// setProfiles 发布不可变档案，网络请求不读窗口线程的数据。
func (p *webviewProxy) setProfiles(profiles []remoteServer) {
	m := make(map[string]remoteServer, len(profiles))
	for _, v := range profiles {
		m[v.ID] = v
	}
	p.profiles.Store(&m)
}
func (p *webviewProxy) proxyBase(id string) string {
	origin, _ := p.origin.Load().(string)
	return origin + "/_app/" + p.secret + "/" + url.PathEscape(id)
}

// EnsureRunning 首次使用或系统收回监听后，在回环地址创建入口。
func (p *webviewProxy) EnsureRunning(ctx context.Context) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if p.listener != nil {
		conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "tcp", p.listener.Addr().String())
		if err == nil {
			conn.Close()
			return p.origin.Load().(string), nil
		}
	}
	l, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	if p.cancel != nil {
		p.cancel()
		p.server.Close()
	}
	run, cancel := context.WithCancel(ctx)
	p.cancel = cancel
	srv := &http.Server{Handler: p, BaseContext: func(net.Listener) context.Context { return run }, ReadHeaderTimeout: 10 * time.Second}
	p.listener, p.server = l, srv
	origin := "http://" + l.Addr().String()
	p.origin.Store(origin)
	p.tasks.Go(func() { _ = srv.Serve(l) })
	return origin, nil
}
func (p *webviewProxy) Close() {
	p.mu.Lock()
	if p.cancel != nil {
		p.cancel()
		p.server.Close()
		p.listener.Close()
		p.listener = nil
		p.cancel = nil
	}
	p.mu.Unlock()
	p.tasks.Wait()
}
func (p *webviewProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// 1. 禁止其他页面跨源借用有凭据的代理。
	origin, _ := p.origin.Load().(string)
	if "http://"+r.Host != origin || r.Header.Get("Origin") != "" && r.Header.Get("Origin") != origin {
		w.WriteHeader(403)
		return
	}
	w.Header().Set("Referrer-Policy", "no-referrer")
	if r.URL.Path != "/_app" && !strings.HasPrefix(r.URL.Path, "/_app/") {
		if p.assets == nil {
			http.NotFound(w, r)
			return
		}
		// 入口和客户端子路由共用带宿主标记的 HTML。静态文件保持原始字节。
		path := strings.TrimPrefix(r.URL.Path, "/web/v1")
		if path == "/" || path == "/index.html" || strings.HasPrefix(r.URL.Path, "/web/v1/") && !strings.Contains(path, ".") {
			http.ServeContent(w, r, "index.html", time.Time{}, bytes.NewReader(p.index))
			return
		}
		if strings.HasPrefix(r.URL.Path, "/web/v1/") {
			http.StripPrefix("/web/v1", p.assets).ServeHTTP(w, r)
		} else {
			p.assets.ServeHTTP(w, r)
		}
		return
	}
	rest := strings.TrimPrefix(r.URL.EscapedPath(), "/_app/")
	secret, rest, ok := strings.Cut(rest, "/")
	if !ok || subtle.ConstantTimeCompare([]byte(secret), []byte(p.secret)) != 1 {
		w.WriteHeader(403)
		return
	}
	if rest == "/keyboard" && p.keyboardDesktop != nil {
		if r.Method != http.MethodGet || r.Header.Get("Sec-Fetch-Site") != "same-origin" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		p.serveKeyboard(w, r)
		return
	}
	rawID, path, _ := strings.Cut(rest, "/")
	id, err := url.PathUnescape(rawID)
	profiles := p.profiles.Load()
	if err != nil || profiles == nil {
		http.NotFound(w, r)
		return
	}
	profile, ok := (*profiles)[id]
	if !ok {
		http.NotFound(w, r)
		return
	}
	// 2. 地址只取自宿主档案，网页只提供请求路径。
	u, err := url.Parse(profile.URL)
	if err != nil || u.Host == "" || u.User != nil {
		w.WriteHeader(503)
		return
	}
	switch u.Scheme {
	case "ws":
		u.Scheme = "http"
	case "wss":
		u.Scheme = "https"
	case "http", "https":
	default:
		w.WriteHeader(502)
		return
	}
	escaped := "/" + path
	decoded, err := url.PathUnescape(escaped)
	if err != nil {
		w.WriteHeader(400)
		return
	}
	upgrade := strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
	isWorld := strings.HasPrefix(u.Fragment, "world=")
	if isWorld && upgrade && decoded == runtimeServerWSPath {
		p.serveWorld(w, r, profile)
		return
	}
	// 3. ReverseProxy 原样转发升级后的双向字节流；World 的页面入口不是 Runtime，不能收到其访问令牌。
	proxy := httputil.ReverseProxy{FlushInterval: -1, Rewrite: func(q *httputil.ProxyRequest) {
		out := q.Out
		out.URL.Scheme, out.URL.Host = u.Scheme, u.Host
		out.Host = u.Host
		out.URL.Path, out.URL.RawPath = decoded, escaped
		out.URL.RawQuery = r.URL.RawQuery
		out.Header.Del("Referer")
		out.Header.Del("Cookie")
		if !isWorld && profile.Token != "" && (upgrade || out.Header.Get("Authorization") == "") {
			out.Header.Set("Authorization", "Bearer "+profile.Token)
		}
	}, ModifyResponse: func(res *http.Response) error {
		res.Header.Del("Set-Cookie")
		res.Header.Set("Content-Security-Policy", "sandbox; default-src 'none'")
		res.Header.Set("X-Content-Type-Options", "nosniff")
		return nil
	}}
	proxy.ServeHTTP(w, r)
}

// serveKeyboard 将最新的遮挡高度推给对话输入框。流断开后恢复窗口让位。
func (p *webviewProxy) serveKeyboard(w http.ResponseWriter, r *http.Request) {
	ctx, stop := context.WithCancel(r.Context())
	defer stop()
	stream := &webviewKeyboardStream{stop: stop, heights: make(chan float32, 1)}
	d := p.keyboardDesktop
	d.window.Update(func() {
		if previous := d.webviewKeyboard.Peek(); previous != nil {
			previous.stop()
		}
		d.webviewKeyboard.Set(stream)
	})
	defer func() {
		d.window.Update(func() {
			if d.webviewKeyboard.Peek() == stream {
				d.webviewKeyboard.Set(nil)
			}
		})
	}()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	response := http.NewResponseController(w)
	if response.Flush() != nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case h := <-stream.heights:
			if _, err := fmt.Fprintf(w, "data: %g\n\n", h); err != nil || response.Flush() != nil {
				return
			}
		}
	}
}

// serveWorld 在 Go 侧完成节点认证，页面仅收发原始 RPC 与复用帧。
func (p *webviewProxy) serveWorld(w http.ResponseWriter, r *http.Request, profile remoteServer) {
	target, err := worldpeer.ParseRemoteAccessURL(profile.URL)
	if err != nil {
		w.WriteHeader(502)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	peer, _, err := p.peers.DialPeer(ctx, target, nil, worldpeer.ChannelPurposeRPC)
	if err != nil {
		w.WriteHeader(502)
		return
	}
	defer peer.Close()
	auth, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	body, _ := json.Marshal(map[string]string{"token": profile.Token})
	if peer.WriteMessage(auth, body) != nil {
		w.WriteHeader(502)
		return
	}
	reply, err := peer.ReadMessage(auth)
	var result struct {
		OK bool `json:"ok"`
	}
	if err != nil || json.Unmarshal(reply, &result) != nil || !result.OK {
		w.WriteHeader(401)
		return
	}
	socket, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer socket.CloseNow()
	socket.SetReadLimit(64 << 20)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer cancel()
		for {
			kind, data, err := socket.Read(ctx)
			if err != nil {
				return
			}
			if kind == websocket.MessageBinary {
				err = peer.WriteMessageRaw(ctx, data)
			} else {
				err = peer.WriteMessage(ctx, data)
			}
			if err != nil {
				return
			}
		}
	}()
	for {
		data, err := peer.ReadMessage(ctx)
		if err != nil {
			break
		}
		kind := websocket.MessageText
		if len(data) > 0 && data[0] == runtimeprotocol.MuxVersion {
			kind = websocket.MessageBinary
		}
		if socket.Write(ctx, kind, data) != nil {
			break
		}
	}
	cancel()
	socket.CloseNow()
	<-done
}
