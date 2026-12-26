package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/VaalaCat/openvaala/internal/config"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/world"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/skip2/go-qrcode"
	"gopkg.in/yaml.v3"
)

func TestGetWebUIURL(t *testing.T) {
	for _, tt := range []struct {
		name, address, token, want string
	}{
		{name: "loopback", address: "ws://127.0.0.1:8790/api/v1/openvaala", token: "t", want: "http://127.0.0.1:8790/web/v1/#token=t"},
		{name: "wss", address: "wss://ov.example.com/api/v1/openvaala", token: "t", want: "https://ov.example.com/web/v1/#token=t"},
		{name: "query_token", address: "ws://[::1]:8790/api/v1/openvaala?token=a%2Bb#old-fragment", want: "http://[::1]:8790/web/v1/#token=a%2Bb"},
		{name: "override_token", address: "ws://127.0.0.1:8790/api/v1/openvaala?token=abc", token: "a b&c#d", want: "http://127.0.0.1:8790/web/v1/#token=a+b%26c%23d"},
		{name: "unsupported_scheme", address: "http://127.0.0.1:8790"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := GetWebUIURL(tt.address, tt.token)
			if got != tt.want || (err != nil) != (tt.want == "") {
				t.Fatalf("GetWebUIURL() = %q, %v, want %q", got, err, tt.want)
			}
		})
	}
}

func TestShouldOpenBrowser(t *testing.T) {
	for _, tt := range []struct {
		name, goos               string
		env                      map[string]string
		noOpen, jsonOutput, want bool
	}{
		{name: "macOS", goos: "darwin", want: true},
		{name: "linux_x11", goos: "linux", env: map[string]string{"DISPLAY": ":0"}, want: true},
		{name: "linux_wayland", goos: "linux", env: map[string]string{"WAYLAND_DISPLAY": "wayland-0"}, want: true},
		{name: "linux_headless", goos: "linux"},
		{name: "ssh_connection", goos: "darwin", env: map[string]string{"SSH_CONNECTION": "1"}},
		{name: "ssh_client", goos: "darwin", env: map[string]string{"SSH_CLIENT": "1"}},
		{name: "ssh_tty", goos: "darwin", env: map[string]string{"SSH_TTY": "1"}},
		{name: "no_open", goos: "darwin", noOpen: true},
		{name: "json", goos: "darwin", jsonOutput: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			getenv := func(key string) string { return tt.env[key] }
			if got := shouldOpenBrowser(tt.goos, getenv, tt.noOpen, tt.jsonOutput); got != tt.want {
				t.Fatalf("shouldOpenBrowser() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestWebNetworkURLs(t *testing.T) {
	page, err := url.Parse("http://127.0.0.1:12345/web/v1/#token=t")
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name  string
		flags net.Flags
		addrs []net.Addr
		want  []string
	}{
		{name: "eth0", flags: net.FlagUp, addrs: []net.Addr{newTestInterfaceAddr(t, "192.168.1.20/24"), &net.IPAddr{IP: net.ParseIP("192.168.1.20")}, newTestInterfaceAddr(t, "169.254.1.5/16"), newTestInterfaceAddr(t, "127.0.0.1/8"), newTestInterfaceAddr(t, "fe80::1/64")}, want: []string{"http://192.168.1.20:12345/web/v1/#token=t"}},
		{name: "wlan0"},
		{name: "lo", flags: net.FlagUp | net.FlagLoopback},
		{name: "Docker0", flags: net.FlagUp},
		{name: "br-1", flags: net.FlagUp},
		{name: "veth1", flags: net.FlagUp},
		{name: "cni0", flags: net.FlagUp},
		{name: "flannel.1", flags: net.FlagUp},
		{name: "kube-ipvs0", flags: net.FlagUp},
		{name: "virbr0", flags: net.FlagUp},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := getWebNetworkURLs(*page, []net.Interface{{Name: tt.name, Flags: tt.flags}}, func(*net.Interface) ([]net.Addr, error) {
				if tt.addrs == nil {
					t.Fatal("filtered interface was queried")
				}
				return tt.addrs, nil
			})
			if !slices.Equal(got, tt.want) {
				t.Fatalf("getWebNetworkURLs() = %v, want %v", got, tt.want)
			}
		})
	}
}

// newTestInterfaceAddr 按 CIDR 写法创建网卡地址，和 net.InterfaceAddrs 一样保留主机 IP 和掩码。
func newTestInterfaceAddr(t *testing.T, cidr string) net.Addr {
	t.Helper()
	// 1. 解析 CIDR，IP 取主机地址，掩码取网段掩码。
	ip, network, err := net.ParseCIDR(cidr)
	if err != nil {
		t.Fatal(err)
	}
	return &net.IPNet{IP: ip, Mask: network.Mask}
}

func TestWriteWebUIResult(t *testing.T) {
	const local = "http://127.0.0.1:8790/web/v1/#token=t"
	const public = "https://public.test/web/v1/#token=t"
	const remote = "https://relay.test/web/v1/#world=encoded&token=t"
	const explicit = "https://explicit.test/web/v1/#token=t"
	const network = "http://192.168.1.20:8790/web/v1/#token=t"
	all := webUIResult{PublicURL: public, RemoteURL: remote, RemoteStatus: "connecting", URL: explicit, LocalURL: local, NetworkURLs: []string{network}}
	for _, tt := range []struct {
		name                  string
		result                webUIResult
		flags                 webCommandFlags
		open                  bool
		want, wantQR, wantErr string
	}{
		{name: "text_order", result: all, want: "Public:  " + public + "\nRemote:  " + remote + " [relay connecting]\nURL:     " + explicit + "\nLocal:   " + local + "\nNetwork: " + network + "\n"},
		{name: "ready", result: webUIResult{RemoteURL: remote, RemoteStatus: "ready"}, want: "Remote:  " + remote + "\n"},
		{name: "local_only", result: webUIResult{RemoteURL: remote, RemoteStatus: "local_only"}, want: "Remote:  " + remote + " [local only]\n"},
		{name: "hint", result: webUIResult{LocalURL: local, isLoopbackListen: true}, want: "Local:   " + local + "\nHint:    only listening on localhost; use ssh -L <port>:127.0.0.1:<port> <host>, enable world.remote_access, or set server.public_url.\n"},
		{name: "wildcard_without_network", result: webUIResult{LocalURL: local}, want: "Local:   " + local + "\nHint:    no reachable network address found; use ssh -L <port>:127.0.0.1:<port> <host>, enable world.remote_access, or set server.public_url.\n"},
		{name: "specific_lan_bind", result: webUIResult{LocalURL: network}, want: "Local:   " + network + "\n"},
		{name: "opened", result: webUIResult{LocalURL: local, isLoopbackListen: true}, open: true, want: "Local:   " + local + "\n"},
		{name: "json", result: webUIResult{RemoteURL: remote, RemoteStatus: "ready", LocalURL: local}, flags: webCommandFlags{jsonOutput: true}, want: "{\"remote_url\":\"https://relay.test/web/v1/#world=encoded\\u0026token=t\",\"remote_status\":\"ready\",\"local_url\":\"" + local + "\"}\n"},
		{name: "qr_public", result: all, flags: webCommandFlags{qr: true}, wantQR: public},
		{name: "qr_remote", result: webUIResult{RemoteURL: remote, URL: explicit, LocalURL: local, NetworkURLs: []string{network}}, flags: webCommandFlags{qr: true}, wantQR: remote},
		{name: "qr_explicit", result: webUIResult{URL: explicit, LocalURL: local, NetworkURLs: []string{network}}, flags: webCommandFlags{qr: true}, wantQR: explicit},
		{name: "qr_network", result: webUIResult{LocalURL: local, NetworkURLs: []string{network, local}}, flags: webCommandFlags{qr: true}, wantQR: network},
		{name: "qr_specific_lan_bind", result: webUIResult{LocalURL: network}, flags: webCommandFlags{qr: true}, wantQR: network},
		{name: "qr_skips_loopback_candidates", result: webUIResult{
			PublicURL: local, RemoteURL: "http://localhost:8790/web/v1/#world=encoded", URL: "http://[::1]:8790/web/v1/", NetworkURLs: []string{local, network},
		}, flags: webCommandFlags{qr: true}, wantQR: network},
		{name: "qr_loopback", result: webUIResult{LocalURL: local}, flags: webCommandFlags{qr: true}, wantErr: "no cross-device URL available for QR code; enable world.remote_access, set server.public_url, or listen on a LAN interface"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var stdout bytes.Buffer
			err := writeWebUIResult(&stdout, tt.result, tt.flags, tt.open)
			if tt.wantErr != "" {
				if err == nil || err.Error() != tt.wantErr || stdout.Len() != 0 {
					t.Fatalf("writeWebUIResult() = %v, stdout = %q", err, stdout.String())
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tt.wantQR != "" {
				qr, err := qrcode.New(tt.wantQR, qrcode.Medium)
				if err != nil || !strings.HasSuffix(stdout.String(), qr.ToSmallString(false)) {
					t.Fatalf("missing QR code for %q: %v", tt.wantQR, err)
				}
			} else if stdout.String() != tt.want {
				t.Fatalf("stdout = %q, want %q", stdout.String(), tt.want)
			}
		})
	}
}

func TestWebCommandExplicitTarget(t *testing.T) {
	setTestCLIHome(t, t.TempDir())
	for _, tt := range []struct {
		name, address, want string
		flags               []string
		wantError           string
	}{
		{name: "ws_url", address: "wss://nonexistent.test/api/v1/openvaala?token=t", flags: []string{"--no-open"}, want: "URL:     https://nonexistent.test/web/v1/#token=t\n"},
		{name: "qr_ipv4_loopback", address: "ws://127.0.0.1:8790", flags: []string{"--qr"}, wantError: "no cross-device URL available for QR code; enable world.remote_access, set server.public_url, or listen on a LAN interface"},
		{name: "qr_ipv6_loopback", address: "ws://[::1]:8790", flags: []string{"--qr"}, wantError: "no cross-device URL available for QR code; enable world.remote_access, set server.public_url, or listen on a LAN interface"},
		{name: "qr_localhost", address: "ws://localhost:8790", flags: []string{"--qr"}, wantError: "no cross-device URL available for QR code; enable world.remote_access, set server.public_url, or listen on a LAN interface"},
		{name: "qr_localhost_with_trailing_dot", address: "ws://localhost.:8790", flags: []string{"--qr"}, wantError: "no cross-device URL available for QR code; enable world.remote_access, set server.public_url, or listen on a LAN interface"},
		{name: "qr_localhost_subdomain", address: "ws://runtime.LOCALHOST:8790", flags: []string{"--qr"}, wantError: "no cross-device URL available for QR code; enable world.remote_access, set server.public_url, or listen on a LAN interface"},
		{name: "conflicting_flags", flags: []string{"--json", "--qr"}, wantError: "--json and --qr cannot be used together"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			cmd := NewCLI(&CLIOpt{Stdout: &stdout, Stderr: &stderr})
			cmd.SetArgs(append([]string{"web", "--url", tt.address}, tt.flags...))
			err := cmd.Execute()
			if tt.wantError != "" {
				if err == nil || err.Error() != tt.wantError {
					t.Fatalf("web error = %v, want %q", err, tt.wantError)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if stdout.String() != tt.want {
				t.Fatalf("stdout = %q, want %q", stdout.String(), tt.want)
			}
		})
	}
}

func TestWebCommandWorldStatus(t *testing.T) {
	const remoteURL = "https://relay.test/web/v1/#world=encoded&token=t"
	for _, tt := range []struct {
		name              string
		status            world.NodeStatus
		rpcError, noReply bool
		want              string
	}{
		{name: "ready", status: world.NodeStatus{RemoteAccessURL: remoteURL, RemoteAccessRelays: []world.RelayStatus{{Connected: true}}}, want: "Remote:  " + remoteURL + "\n"},
		{name: "connecting", status: world.NodeStatus{RemoteAccessURL: remoteURL}, want: "Remote:  " + remoteURL + " [relay connecting]\n"},
		{name: "local_only", status: world.NodeStatus{RemoteAccessURL: remoteURL, RemoteAccessLocalOnly: true, RemoteAccessRelays: []world.RelayStatus{{Connected: true}}}, want: "Remote:  " + remoteURL + " [local only]\n"},
		{name: "disabled"},
		{name: "rpc_error", rpcError: true},
		{name: "timeout", noReply: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// 1. 提供本机连接文件、健康检查和最小的状态 RPC。
			home := t.TempDir()
			setTestCLIHome(t, home)
			t.Setenv("OPENVAALA_URL", "")
			t.Setenv("OPENVAALA_TOKEN", "")
			t.Setenv("OPENVAALA_CLIENT_URL", "")
			t.Setenv("OPENVAALA_SERVER_PUBLIC_URL", "https://public.test/")
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			requested := make(chan struct{}, 2)
			mux := http.NewServeMux()
			mux.HandleFunc("/api/v1/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
			mux.HandleFunc("/api/v1/openvaala", func(w http.ResponseWriter, r *http.Request) {
				conn, err := websocket.Accept(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				defer conn.CloseNow()
				var req struct {
					ID     json.RawMessage
					Method string
				}
				if err := wsjson.Read(ctx, conn, &req); err != nil || req.Method != "initialize" {
					t.Errorf("initialize: %s, %v", req.Method, err)
					return
				}
				resp := map[string]any{"id": req.ID, "result": runtimeprotocol.InitializeResult{ProtocolVersion: runtimeprotocol.ProtocolVersion, ServerID: "test"}}
				if err := wsjson.Write(ctx, conn, resp); err != nil {
					t.Error(err)
					return
				}
				if err := wsjson.Read(ctx, conn, &req); err != nil || req.Method != "world/getStatus" {
					t.Errorf("status: %s, %v", req.Method, err)
					return
				}
				requested <- struct{}{}
				if tt.noReply {
					_, _, _ = conn.Read(ctx)
					return
				}
				resp = map[string]any{"id": req.ID, "result": tt.status}
				if tt.rpcError {
					resp = map[string]any{"id": req.ID, "error": map[string]any{"code": -32601, "message": "method not found"}}
				}
				if err := wsjson.Write(ctx, conn, resp); err != nil {
					t.Error(err)
				}
			})
			server := httptest.NewServer(mux)
			defer server.Close()
			runtimeURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/api/v1/openvaala"
			connection := RuntimeServerConnection{URL: runtimeURL, Token: "t", Listen: "[::]:0"}
			cfg, _, err := config.LoadConfigSettings(&config.LoadConfigOpt{Home: home})
			if err != nil {
				t.Fatal(err)
			}
			path := getRuntimeServerFilePath(cfg)
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			data, err := yaml.Marshal(connection)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}

			// 2. 通过正常命令入口执行，状态失败时仍保留直连入口。
			var stdout, stderr bytes.Buffer
			cmd := NewCLI(&CLIOpt{Stdout: &stdout, Stderr: &stderr})
			cmd.SetArgs([]string{"web", "--no-open"})
			start := time.Now()
			if err := cmd.ExecuteContext(ctx); err != nil {
				t.Fatal(err)
			}
			if tt.noReply && (time.Since(start) < 2*time.Second || ctx.Err() != nil) {
				t.Fatalf("web did not use its own status timeout: elapsed %s, context %v", time.Since(start), ctx.Err())
			}
			if len(requested) != 1 {
				t.Fatalf("received %d world/getStatus calls, want one", len(requested))
			}
			out := stdout.String()
			if !strings.Contains(out, "Public:  https://public.test/web/v1/#token=t\n") ||
				!strings.Contains(out, "Local:   "+server.URL+"/web/v1/#token=t\n") ||
				strings.Contains(out, "Remote:") != (tt.want != "") ||
				!strings.Contains(out, tt.want) {
				t.Fatalf("stdout = %q", out)
			}
			if !strings.Contains(out, "Network:") {
				page, _ := url.Parse(server.URL + "/web/v1/#token=t")
				interfaces, _ := net.Interfaces()
				if len(getWebNetworkURLs(*page, interfaces, (*net.Interface).Addrs)) != 0 {
					t.Fatalf("stdout missing network URLs: %q", out)
				}
			}
		})
	}
}
