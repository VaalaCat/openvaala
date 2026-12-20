package app

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/VaalaCat/openvaala/internal/localruntime"
	"github.com/VaalaCat/openvaala/pkg/world"
	"github.com/VaalaCat/openvaala/pkg/worldprotocol"
)

func TestAppBridgeProfiles(t *testing.T) {
	d := testDesktop()
	d.webviewProxy = newWebviewProxy()
	defer d.webviewProxy.Close()
	if _, err := d.webviewProxy.EnsureRunning(t.Context()); err != nil {
		t.Fatal(err)
	}
	d.preferences.RemoteServers = []remoteServer{{ID: "r", URL: "ws://example.com/api/v1/openvaala", Token: "private"}}
	for _, tc := range []struct{ token, want string }{{"", "private"}, {"replacement", "replacement"}} {
		if err := d.saveAppServers("r", []AppServerInput{{ID: "r", URL: "ws://example.com/api/v1/openvaala", Token: tc.token}}); err != nil {
			t.Fatal(err)
		}
		s := d.appBootstrap()
		b, _ := json.Marshal(s)
		if strings.Contains(string(b), tc.want) || s.ActiveServerID != "r" || !s.Servers[0].IsLocal || d.preferences.RemoteServers[0].Token != tc.want {
			t.Fatal(string(b))
		}
	}
	if _, err := (&appBridge{d: d}).GetBootstrap(t.Context()); err == nil {
		t.Fatal("拒绝非宿主页调用")
	}
}

// TestAppBootstrapServerURLs 检查宿主页收到的地址、公钥和当前档案。
func TestAppBootstrapServerURLs(t *testing.T) {
	// 1. 准备分享链接和宿主页应收到的无令牌地址。
	const token = "private-bridge-test-token"
	const directURL = "wss://direct.example/api/v1/openvaala"
	target := world.RemoteAccessTarget{
		PublicKey: make(ed25519.PublicKey, ed25519.PublicKeySize),
		Entries:   worldprotocol.PeerEntries{DirectURLs: []string{directURL}},
	}
	worldURL, err := world.FormatRemoteAccessURL("https://world.example", target)
	if err != nil {
		t.Fatal(err)
	}
	publicKey := base64.StdEncoding.EncodeToString(target.PublicKey)

	// 2. 保存档案并检查 GetBootstrap 使用的同一份状态。
	for _, tc := range []struct {
		name, input, active, wantURL, wantKey string
	}{
		{"world", worldURL + "&token=" + token, localServerID, worldURL, publicKey},
		{"direct", directURL + "?token=" + token, localServerID, directURL, ""},
		{"selected_world", worldURL + "&token=" + token, "remote", worldURL, publicKey},
		{"world_with_encoded_token_name", worldURL + "&%74oken=" + token, "remote", worldURL, publicKey},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.preferences.UIMode = UIModeWebView
			d.webviewProxy = newWebviewProxy()
			if err := d.saveAppServers(tc.active, []AppServerInput{{ID: "remote", URL: tc.input}}); err != nil {
				t.Fatal(err)
			}
			if d.preferences.RemoteServers[0].Token != token {
				t.Fatal("未保存档案令牌")
			}
			state := d.appBootstrap()
			if state.ActiveServerID != tc.active || state.UIMode != UIModeWebView {
				t.Fatalf("activeServerID = %q, uiMode = %q", state.ActiveServerID, state.UIMode)
			}
			bootstrapJSON, err := json.Marshal(state)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(bootstrapJSON), token) {
				t.Fatal("宿主页状态包含访问令牌")
			}
			index := slices.IndexFunc(state.Servers, func(s AppServer) bool { return s.ID == "remote" })
			if index < 0 {
				t.Fatal("宿主页状态缺少远端档案")
			}
			server := state.Servers[index]
			if server.URL != tc.wantURL || server.PublicKey != tc.wantKey {
				t.Fatalf("URL = %q, publicKey = %q; want %q and %q", server.URL, server.PublicKey, tc.wantURL, tc.wantKey)
			}
		})
	}
}

// TestAppServerProbe 用真实回环服务检查临时凭据、已保存凭据和鉴权失败。
func TestAppServerProbe(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	l, err := localruntime.StartLocalRuntime(ctx, localruntime.LocalRuntimeOpt{ConfigDir: t.TempDir(), DataDir: t.TempDir(), DisableLocalExec: true})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close(context.Background())
	address, token := l.GetEndpoint()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	offline := "ws://" + listener.Addr().String()
	listener.Close()
	d := testDesktop()
	d.preferences.RemoteServers = []remoteServer{{ID: "saved", URL: address, Token: token}}
	d.serverConnections[localServerID].connectedServer = runtimeEndpoint{URL: address, Token: token}
	for _, tc := range []struct {
		name     string
		input    AppServerInput
		ok, auth bool
	}{{"new", AppServerInput{URL: address, Token: token}, true, false}, {"invalid", AppServerInput{ID: "saved", URL: address, Token: "wrong"}, false, true}, {"saved", AppServerInput{ID: "saved", URL: address}, true, false}, {"offline", AppServerInput{URL: offline, Token: "test"}, false, false}, {"local", AppServerInput{ID: localServerID}, true, false}} {
		t.Run(tc.name, func(t *testing.T) {
			input, err := d.appTestTarget(tc.input)
			if err != nil {
				t.Fatal(err)
			}
			r := probeAppServer(ctx, input)
			if r.OK != tc.ok || r.AuthError != tc.auth || (!r.OK && r.Error == "") || strings.Contains(r.Error, token) {
				t.Fatal(r)
			}
		})
	}
	if _, err := (&appBridge{d: d}).TestServer(ctx, AppServerInput{URL: address}); err == nil {
		t.Fatal("没有宿主页的调用应被拒绝")
	}
}
