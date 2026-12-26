package app

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/VaalaCat/openvaala/internal/localruntime"
	worldpeer "github.com/VaalaCat/openvaala/pkg/world/peer"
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

// TestAppServerChangesStopThisComputer 检查同名服务器改地址、删除或仅切换时的本机连接。
func TestAppServerChangesStopThisComputer(t *testing.T) {
	for _, test := range []struct {
		name, url string
		forget    bool
	}{
		{"change address", "ws://new.test/api/v1/openvaala", true},
		{"delete", "", true},
		{"switch only", "ws://old.test/api/v1/openvaala", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := testDesktop()
			d.preferences.RemoteServers = []remoteServer{{ID: "r", URL: "ws://old.test/api/v1/openvaala", Token: "test"}}
			d.preferences.ThisComputer = map[string]thisComputerLink{"r": {ExecutorID: "test-pc", Link: "test-link", Enabled: true}}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			d.thisComputerRuns = map[string]*thisComputerRun{"r": {cancel: cancel}}
			var input []AppServerInput
			if test.url != "" {
				input = []AppServerInput{{ID: "r", URL: test.url, Token: "test"}}
			}
			if err := d.saveAppServers(localServerID, input); err != nil {
				t.Fatal(err)
			}
			_, saved := d.preferences.ThisComputer["r"]
			if (ctx.Err() != nil) != test.forget || saved == test.forget {
				t.Fatalf("canceled=%v saved=%v", ctx.Err() != nil, saved)
			}
		})
	}
}

// TestAppBootstrapServerURLs 检查宿主页收到的地址、公钥和当前档案。
func TestAppBootstrapServerURLs(t *testing.T) {
	// 1. 准备分享链接和宿主页应收到的无令牌地址。
	const token = "private-bridge-test-token"
	const directURL = "wss://direct.example/api/v1/openvaala"
	target := worldpeer.RemoteAccessTarget{
		PublicKey: make(ed25519.PublicKey, ed25519.PublicKeySize),
		Entries:   worldprotocol.PeerEntries{DirectURLs: []string{directURL}},
	}
	worldURL, err := worldpeer.FormatRemoteAccessURL("https://world.example", target)
	if err != nil {
		t.Fatal(err)
	}
	publicKey := base64.StdEncoding.EncodeToString(target.PublicKey)
	_, fragment, _ := strings.Cut(worldURL, "#")
	withToken := "#" + fragment + "&token=" + token

	// 2. 保存档案并检查 GetBootstrap 使用的同一份状态。
	for _, tc := range []struct {
		name, input, active, wantURL, wantKey string
	}{
		{"world", worldURL + "&token=" + token, localServerID, worldURL, publicKey},
		{"direct", directURL + "?token=" + token, localServerID, directURL, ""},
		{"selected_world", worldURL + "&token=" + token, "remote", worldURL, publicKey},
		{"world_with_encoded_token_name", worldURL + "&%74oken=" + token, "remote", worldURL, publicKey},
		{"world_ws", "ws://world.example" + withToken, "remote", strings.Replace(worldURL, "https:", "http:", 1), publicKey},
		{"world_wss", "wss://world.example/path" + withToken, "remote", worldURL, publicKey},
		{"world_host_port", "world.example:30443" + withToken, "remote", strings.Replace(worldURL, "world.example", "world.example:30443", 1), publicKey},
		{"world_userinfo", "https://user:" + token + "@world.example/web/v1/?token=" + token + "#" + fragment + "&%74oken=" + token, "remote", worldURL, publicKey},
		{"world_invalid_origin", "not a page" + withToken, "remote", strings.Replace(worldURL, "world.example", "direct.example", 1), publicKey},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.preferences.UIMode = UIModeWebView
			d.webviewProxy = newWebviewProxy()
			defer d.webviewProxy.Close()
			origin, err := d.webviewProxy.EnsureRunning(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if err := d.saveAppServers(tc.active, []AppServerInput{{ID: "remote", URL: tc.input}}); err != nil {
				t.Fatal(err)
			}
			if d.preferences.RemoteServers[0].Token != token {
				t.Fatal("未保存档案令牌")
			}
			state := d.appBootstrap()
			if local := state.Servers[0]; !local.IsLocal || local.URL != "ws://127.0.0.1/api/v1/openvaala" || !strings.HasPrefix(local.ProxyBase, origin+"/_app/") {
				t.Fatal("本机未启动时也应提供有效地址和回环代理")
			}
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

// TestAppBridgeInvalidProfiles 检查坏档案的保存、修正和删除。
func TestAppBridgeInvalidProfiles(t *testing.T) {
	for _, raw := range []string{"", "ftp://host/#token=private", "ws://[bad", "https://host/#world=broken"} {
		t.Run(raw, func(t *testing.T) {
			// 1. 宿主只公布可公开的字段，坏地址不传凭据。
			d := testDesktop()
			d.webviewProxy = newWebviewProxy()
			d.preferencesPath = filepath.Join(t.TempDir(), "preferences.json")
			bad := remoteServer{ID: "bad", Name: "Bad", URL: raw, Token: "private"}
			d.preferences.RemoteServers = []remoteServer{bad}
			server := d.appBootstrap().Servers[1]
			if server.URL != "" {
				t.Fatal("坏地址不应传给网页")
			}
			// 2. 保存其它档案并重新加载，原档案仍在。
			good := AppServerInput{ID: "good", URL: "ws://good.test"}
			unchanged := AppServerInput{ID: server.ID, Name: server.Name, URL: server.URL}
			if err := d.saveAppServers("good", []AppServerInput{unchanged, good}); err != nil {
				t.Fatal(err)
			}
			if err := d.loadPreferences(); err != nil || len(d.preferences.RemoteServers) != 2 || d.preferences.RemoteServers[0] != bad {
				t.Fatal("坏档案或原密钥丢失", err)
			}
			// 3. 修改地址需要重新验证，删除时不补回。
			unchanged.URL = "ftp://wrong"
			if err := d.saveAppServers("good", []AppServerInput{unchanged, good}); err == nil {
				t.Fatal("错误的新地址被接受")
			}
			unchanged.URL, unchanged.Token = "ws://fixed.test", "new"
			if err := d.saveAppServers("good", []AppServerInput{unchanged, good}); err != nil || d.preferences.RemoteServers[0].Token != "new" {
				t.Fatal("未保存修复后的档案", err)
			}
			if err := d.saveAppServers("good", []AppServerInput{good}); err != nil || len(d.preferences.RemoteServers) != 1 || d.preferences.RemoteServers[0].ID != "good" {
				t.Fatal("未删除目标档案", err)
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
