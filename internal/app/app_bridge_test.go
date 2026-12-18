package app

import (
	"context"
	"encoding/json"
	"github.com/VaalaCat/openvaala/internal/localruntime"
	"net"
	"strings"
	"testing"
	"time"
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
